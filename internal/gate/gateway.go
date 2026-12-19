package gate

import (
	"agentgate/web"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"gopkg.in/yaml.v3"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Tenant struct {
	ID, Hash            string
	Models, Allow, Deny []string
	RPM, TPM, SSE       int
	Budget, Cost        int64
	Inline              bool
}
type ToolPolicy struct{ RPM, Timeout int }
type Server struct {
	URL string
	SSE bool
}
type Config struct {
	Threshold                float64
	Strategy                 string
	Factor                   float64
	FirstMS, TTL             int
	Flat, QueryKey, FailOpen bool
	Tenants                  []Tenant
	Nodes                    map[string]Endpoint
	Routes                   map[string][][]string
	Servers                  map[string]Server
	Policies                 map[string]ToolPolicy
	Redact                   []string
}
type snapshot struct {
	Config
	tenants  map[string]Tenant
	nodes    map[string]*node
	pools    map[string][]*pool
	rules    []*regexp.Regexp
	revision string
}
type Gateway struct {
	http.Handler
	embeddingURL string
	ctx          context.Context
	pending      chan admission
	admitDone    chan struct{}
	streams      atomic.Int64
	peak         atomic.Int64
	live         atomic.Pointer[snapshot]
	db           *redis.Client
	pg           *pgxpool.Pool
	iam          string
	events       chan Object
	stop         context.CancelFunc
	done         chan struct{}
	local        *miniredis.Miniredis
	admin        string
	update       sync.Mutex
	workers      sync.WaitGroup
	generation   int64
	sessions     sync.Map
	remotes      sync.Map
}

func (g *Gateway) PeakStreams() int64 { return g.peak.Load() }

func validURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil
}
func compile(c Config) (*snapshot, error) {
	if c.Threshold == 0 {
		c.Threshold = .95
	}
	if !(c.Threshold > 0 && c.Threshold <= 1) {
		return nil, fmt.Errorf("invalid semantic threshold")
	}
	if c.Strategy != "prefix_hash" && c.Strategy != "least_conn" && c.Strategy != "round_robin" {
		return nil, fmt.Errorf("unknown strategy")
	}
	if c.Factor == 0 {
		c.Factor = 1.25
	}
	if c.FirstMS == 0 {
		c.FirstMS = 15000
	}
	if c.TTL == 0 {
		c.TTL = 300
	}
	if c.Factor < 1 || c.FirstMS < 1 || c.TTL < 1 || len(c.Routes) == 0 || c.Flat && len(c.Servers) > 1 {
		return nil, fmt.Errorf("invalid limits or namespace")
	}
	s := &snapshot{Config: c, tenants: map[string]Tenant{}, nodes: map[string]*node{}, pools: map[string][]*pool{}, revision: Digest(string(JSON(c)))}
	ids := map[string]bool{}
	for _, t := range c.Tenants {
		if !identifier.MatchString(t.ID) || ids[t.ID] || len(t.Hash) != 64 || s.tenants[t.Hash].ID != "" || min(t.RPM, t.TPM, t.SSE) <= 0 || min(t.Budget, t.Cost) <= 0 {
			return nil, fmt.Errorf("invalid or duplicate tenant")
		}
		ids[t.ID] = true
		s.tenants[t.Hash] = t
		for _, set := range [][]string{t.Models, t.Allow, t.Deny} {
			for _, pattern := range set {
				if _, err := path.Match(pattern, ""); err != nil {
					return nil, err
				}
			}
		}
	}
	for id, n := range c.Nodes {
		if !identifier.MatchString(id) || !validURL(n.URL) || n.Health != "" && !validURL(n.Health) || n.Price < 0 || n.Price > 1000000 || n.KeyEnv != "" && (!strings.HasPrefix(n.KeyEnv, "AG_UPSTREAM_") || os.Getenv(n.KeyEnv) == "") {
			return nil, fmt.Errorf("invalid node or missing credential: %s", id)
		}
		s.nodes[id] = &node{Endpoint: n, name: id}
	}
	for model, tiers := range c.Routes {
		if model == "" || len(tiers) == 0 {
			return nil, fmt.Errorf("empty model route")
		}
		for _, ids := range tiers {
			p, err := makePool(ids, s.nodes)
			if err != nil {
				return nil, err
			}
			s.pools[model] = append(s.pools[model], p)
		}
	}
	for id, v := range c.Servers {
		if !validURL(v.URL) || !identifier.MatchString(id) || strings.Contains(id, "__") {
			return nil, fmt.Errorf("invalid MCP server")
		}
	}
	for _, pattern := range c.Redact {
		rule, e := regexp.Compile(pattern)
		if e != nil {
			return nil, e
		}
		s.rules = append(s.rules, rule)
	}
	return s, nil
}

var identifier = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

func matches(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}
func send(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(JSON(value))
}
func fail(w http.ResponseWriter, code int, msg string) {
	send(w, code, Object{"error": Object{"code": msg, "message": msg, "type": "gateway_error"}})
}
func token(r *http.Request) string {
	v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return v
}
func New(config []byte, admin, addr, dsn string) (*Gateway, error) {
	ctx, stop := context.WithCancel(context.Background())
	g := &Gateway{admin: admin, ctx: ctx, stop: stop, events: make(chan Object, 8192), done: make(chan struct{})}
	g.embeddingURL = os.Getenv("AG_EMBEDDING_URL")
	ready := false
	defer func() {
		if !ready {
			stop()
			if g.pg != nil {
				g.pg.Close()
			}
			if g.db != nil {
				g.db.Close()
			}
			if g.local != nil {
				g.local.Close()
			}
		}
	}()
	var err error
	if addr == "" {
		g.local, err = miniredis.Run()
		if err != nil {
			return nil, err
		}
		addr = g.local.Addr()
	}
	g.db = redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, PoolSize: 32,
		ReadBufferSize: 4096, WriteBufferSize: 4096, DisableIdentity: true,
		// Prevent concurrent Conn warmups racing on go-redis auto negotiation (Redis 7).
		MaintNotificationsConfig: &maintnotifications.Config{Mode: maintnotifications.ModeDisabled}})
	if addr != "" && g.local == nil {
		// Warm connections and install Lua before traffic reaches the hot path.
		warm, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		conns := make([]*redis.Conn, 16)
		var wg sync.WaitGroup
		for i := range conns {
			conns[i] = g.db.Conn()
			wg.Go(func() { conns[i].Ping(warm) })
		}
		wg.Wait()
		for _, conn := range conns {
			conn.Close()
		}
		quota.Load(warm, g.db)
		bulk.Load(warm, g.db)
	}
	if dsn != "" {
		g.pg, err = pgxpool.New(ctx, dsn)
		if err != nil {
			return nil, err
		}
		if _, err = g.pg.Exec(ctx, schema+"\n"+identitySchema); err != nil {
			return nil, err
		}
		if g.local == nil && os.Getenv("AG_IAM_CACHE") == "1" {
			var ns string
			if err = g.pg.QueryRow(ctx, "SELECT namespace::text FROM iam_cache_outbox").Scan(&ns); err != nil {
				return nil, err
			}
			g.iam = "iam:{" + ns + "}:"
		}
		var stored []byte
		if err = g.pg.QueryRow(ctx, "INSERT INTO gateway_config(id,body) VALUES(1,$1) ON CONFLICT(id) DO UPDATE SET id=1 RETURNING body,generation", config).Scan(&stored, &g.generation); err != nil {
			return nil, err
		}
		config = stored
	}
	var c Config
	if err = yaml.Unmarshal(config, &c); err != nil {
		return nil, err
	}
	snap, err := compile(c)
	if err != nil {
		return nil, err
	}
	g.live.Store(snap)
	if g.local == nil {
		g.pending = make(chan admission, 2048)
		g.admitDone = make(chan struct{})
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() { g.admitLoop(ctx) })
		}
		go func() {
			wg.Wait()
			close(g.admitDone)
		}()
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { send(w, 200, Object{"ok": true}) })
	mux.HandleFunc("/admin/config", g.configure)
	for _, path := range []string{"/admin/identity", "/identity/login", "/identity/me", "/identity/logout"} {
		mux.HandleFunc(path, g.identity)
	}
	mux.HandleFunc("/admin/reconciliation", g.reconcileHTTP)
	if g.pg != nil {
		if g.iam != "" {
			g.repairIdentity(ctx)
			g.workers.Go(g.identityWorker)
		}
		g.workers.Go(g.syncConfig)
	}
	g.workers.Go(g.recoverReservations)
	if os.Getenv("AG_UI") != "off" {
		// Static console only; every API call it makes still carries a tenant or admin token.
		mux.Handle("GET /ui/", http.StripPrefix("/ui/", http.FileServerFS(web.FS())))
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ui/", http.StatusFound) })
	}
	for _, route := range []string{"POST /v1/chat/completions", "POST /v1/embeddings", "POST /mcp", "GET /mcp/sse", "POST /mcp/messages"} {
		mux.HandleFunc(route, g.dispatch)
	}
	g.Handler = mux
	go g.auditLoop()
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				if g.local != nil {
					g.local.FastForward(time.Second)
				}
				if now.Unix()%5 == 0 {
					for _, n := range g.live.Load().nodes {
						go n.probe(ctx)
					}
				}
			}
		}
	}()
	ready = true
	return g, nil
}
func (g *Gateway) Close() {
	g.stop()
	g.workers.Wait()
	if g.admitDone != nil {
		<-g.admitDone
	}
	g.remotes.Range(func(_, v any) bool { v.(*remote).close(); return true })
	close(g.events)
	<-g.done
	g.db.Close()
	if g.local != nil {
		g.local.Close()
	}
	if g.pg != nil {
		g.pg.Close()
	}
}
func (g *Gateway) configure(w http.ResponseWriter, r *http.Request) {
	if g.admin == "" || subtle.ConstantTimeCompare([]byte(token(r)), []byte(g.admin)) != 1 {
		fail(w, 401, "unauthorized")
		return
	}
	if r.Method == "GET" {
		send(w, 200, g.live.Load().Config)
		return
	}
	if r.Method != "PUT" {
		fail(w, 405, "use_get_or_put")
		return
	}
	var c Config
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil {
		fail(w, 400, "invalid_config")
		return
	}
	g.update.Lock()
	defer g.update.Unlock()
	snap, e := compile(c)
	if e != nil {
		fail(w, 400, e.Error())
		return
	}
	if g.pg != nil {
		b, _ := yaml.Marshal(c)
		e = g.pg.QueryRow(r.Context(), "UPDATE gateway_config SET body=$1, generation=generation+1 WHERE id=1 AND generation=$2 RETURNING generation", b, g.generation).Scan(&g.generation)
		if errors.Is(e, pgx.ErrNoRows) {
			fail(w, 409, "refresh_config")
			return
		}
		if e != nil {
			fail(w, 503, "config_store")
			return
		}
	}
	g.publish(snap)
	send(w, 200, Object{"updated": true})
}
func (g *Gateway) publish(snap *snapshot) {
	g.live.Store(snap)
	activeRemotes := map[string]bool{}
	for _, t := range snap.Tenants {
		for _, srv := range snap.Servers {
			activeRemotes[t.ID+string(JSON(srv))] = true
		}
	}
	g.remotes.Range(func(k, v any) bool {
		if !activeRemotes[k.(string)] {
			g.remotes.Delete(k)
			v.(*remote).close()
		}
		return true
	})
}

// Poll the durable generation. Unlike a notification alone this also repairs
// missed updates after a disconnected replica reconnects.
func (g *Gateway) syncConfig() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-tick.C:
			if err := g.refreshConfig(); err != nil && g.ctx.Err() == nil {
				slog.Warn("config sync failed; retaining snapshot")
			}
		}
	}
}
func (g *Gateway) refreshConfig() error {
	g.update.Lock()
	defer g.update.Unlock()
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Second)
	defer cancel()
	var version int64
	var data []byte
	err := g.pg.QueryRow(ctx, "SELECT generation,body FROM gateway_config WHERE id=1 AND generation>$1", g.generation).Scan(&version, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var c Config
	if err = yaml.Unmarshal(data, &c); err != nil {
		return err
	}
	snap, err := compile(c)
	if err != nil {
		return err
	}
	g.publish(snap)
	g.generation = version
	return nil
}

var tracer = otel.Tracer("agentgate")

func (g *Gateway) dispatch(w http.ResponseWriter, r *http.Request) {
	ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := tracer.Start(ctx, r.Method+" "+r.URL.Path)
	defer span.End()
	s := g.live.Load()
	_, a := tracer.Start(ctx, "auth.verify_tenant")
	key := token(r)
	if key == "" && s.QueryKey && strings.HasPrefix(r.URL.Path, "/mcp") {
		key = r.URL.Query().Get("api_key")
	}
	t, ok := s.tenants[Digest(key)]
	var actor principal
	if strings.HasPrefix(key, "ags_") {
		actor, t, ok = g.principal(ctx, s, key)
	}
	a.End()
	if !ok || key == "" {
		fail(w, 401, "invalid_api_key")
		return
	}
	id := r.Header.Get("X-Request-Id")
	if !identifier.MatchString(id) {
		id = uuid.NewString()
	}
	w.Header().Set("X-Request-Id", id)
	traceID := span.SpanContext().TraceID().String()
	w.Header().Set("X-Trace-Id", traceID)
	event := Object{"request_id": id, "trace_id": traceID, "tenant_id": t.ID}
	if actor.User != "" {
		event["iam_user"] = actor.User
		event["iam_role"] = actor.Role
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	r = r.WithContext(ctx)
	if strings.HasPrefix(r.URL.Path, "/mcp") {
		g.mcp(w, r, s, t, event)
		return
	}
	g.llm(w, r, s, t, event)
}
func (g *Gateway) audit(e Object) {
	select {
	case g.events <- e:
	default:
		dropped.Inc()
		slog.Warn("audit queue full")
	}
}

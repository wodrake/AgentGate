package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

type remote struct {
	mu      sync.Mutex
	session *mcp.ClientSession
	cancel  context.CancelFunc
	tools   []*mcp.Tool
	expires time.Time
}

func (p *remote) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != nil {
		p.cancel()
		p.session.Close()
		p.session = nil
	}
	p.tools = nil
}
func (p *remote) drop(bad *mcp.ClientSession) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if bad == nil || p.session != bad {
		return
	}
	p.cancel()
	p.session.Close()
	p.session = nil
	p.tools = nil
}
func (g *Gateway) connect(ctx context.Context, srv Server, t Tenant) (*remote, *mcp.ClientSession, error) {
	v, _ := g.remotes.LoadOrStore(t.ID+string(JSON(srv)), new(remote))
	p := v.(*remote)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session == nil {
		var tr mcp.Transport = &mcp.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: client}
		if srv.SSE {
			tr = &mcp.SSEClientTransport{Endpoint: srv.URL, HTTPClient: client}
		}
		c := mcp.NewClient(&mcp.Implementation{Name: "agentgate", Version: "1"}, nil)
		// A legacy SSE GET lives across multiple downstream RPCs. Only
		// the handshake inherits the caller's cancellation deadline.
		lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(ctx, cancel)
		session, e := c.Connect(lifetime, tr, nil)
		if !stop() && e == nil {
			session.Close()
			e = ctx.Err()
		}
		if e != nil {
			cancel()
			return nil, nil, e
		}
		p.cancel = cancel
		p.session = session
	}
	return p, p.session, nil
}
func (p *remote) list(ctx context.Context, c *mcp.ClientSession) ([]*mcp.Tool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tools != nil && time.Now().Before(p.expires) {
		return p.tools, nil
	}
	var tools []*mcp.Tool
	for tool, e := range c.Tools(ctx, nil) {
		if e != nil {
			return nil, e
		}
		tools = append(tools, tool)
	}
	p.tools = tools
	p.expires = time.Now().Add(time.Minute)
	return tools, nil
}

type mailbox struct {
	owner string
	ch    chan []byte
	done  <-chan struct{}
}
type rpc struct {
	Version string `json:"jsonrpc"`
	ID      json.RawMessage
	Method  string
	Params  struct {
		Name, ProtocolVersion string
		Arguments             Object
	}
}

func (g *Gateway) mcp(w http.ResponseWriter, r *http.Request, s *snapshot, t Tenant, event Object) {
	if r.Method == "GET" {
		id := uuid.NewString()
		box := mailbox{t.Hash, make(chan []byte, 32), r.Context().Done()}
		g.sessions.Store(id, box)
		defer g.sessions.Delete(id)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		fmt.Fprintf(w, "event: endpoint\ndata: /mcp/messages?session_id=%s\n\n", id)
		ctrl := http.NewResponseController(w)
		if ctrl.Flush() != nil {
			return
		}
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-box.done:
				return
			case b := <-box.ch:
				fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
			case <-tick.C:
				fmt.Fprint(w, ": ping\n\n")
			}
			if ctrl.Flush() != nil {
				return
			}
		}
	}
	var box mailbox
	if r.URL.Path == "/mcp/messages" {
		v, ok := g.sessions.Load(r.URL.Query().Get("session_id"))
		if !ok || v.(mailbox).owner != t.Hash {
			fail(w, 403, "session_denied")
			return
		}
		box = v.(mailbox)
	}
	var req rpc
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if decoder.Decode(&req) != nil || req.Version != "2.0" {
		send(w, 400, Object{"jsonrpc": "2.0", "id": nil, "error": Object{"code": -32600, "message": "invalid request"}})
		return
	}
	if req.ID == nil {
		w.WriteHeader(202)
		return
	}
	result, code, msg := g.execute(r.Context(), s, t, req, event)
	reply := Object{"jsonrpc": "2.0", "id": req.ID}
	if code != 0 {
		reply["error"] = Object{"code": code, "message": msg}
	} else {
		reply["result"] = result
	}
	if box.ch != nil {
		select {
		case box.ch <- JSON(reply):
			w.WriteHeader(202)
		case <-box.done:
			w.WriteHeader(410)
		default:
			w.WriteHeader(503)
		}
		return
	}
	status := 200
	if code == -32003 {
		status = 403
	}
	if code == -32029 {
		status = 429
	}
	send(w, status, reply)
}
func (t Tenant) permits(name string) bool { return matches(t.Allow, name) && !matches(t.Deny, name) }
func (g *Gateway) execute(ctx context.Context, s *snapshot, t Tenant, req rpc, event Object) (any, int, string) {
	name := req.Params.Name
	policy := s.Policies[name]
	if policy.Timeout <= 0 {
		policy.Timeout = 10
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(policy.Timeout)*time.Second)
	defer cancel()
	switch req.Method {
	case "initialize":
		version := req.Params.ProtocolVersion
		if version == "" {
			version = "2025-03-26"
		}
		return Object{"protocolVersion": version, "capabilities": Object{"tools": Object{}}, "serverInfo": Object{"name": "agentgate", "version": "1.0"}}, 0, ""
	case "ping":
		return Object{}, 0, ""
	case "tools/list":
		tools := []Object{}
		for id, srv := range s.Servers {
			p, c, err := g.connect(ctx, srv, t)
			if err != nil {
				return nil, -32001, "server_unavailable"
			}
			items, err := p.list(ctx, c)
			if err != nil {
				if ctx.Err() == nil {
					p.drop(c)
				}
				return nil, -32001, "list_failed"
			}
			for _, tool := range items {
				full := tool.Name
				if !s.Flat {
					full = id + "__" + full
				}
				if t.permits(full) {
					var entry Object
					json.Unmarshal(JSON(tool), &entry)
					entry["name"] = full
					tools = append(tools, entry)
				}
			}
		}
		return Object{"tools": tools}, 0, ""
	case "tools/call":
	default:
		return nil, -32601, "method_not_found"
	}
	started := time.Now()
	server, original, _ := strings.Cut(name, "__")
	if s.Flat {
		for id := range s.Servers {
			server = id
		}
		original = name
	}
	decision := "ERROR"
	label := "unknown"
	srv, found := s.Servers[server]
	if !found {
		server = "unknown"
	}
	event["kind"] = "mcp"
	event["tool_name"] = s.clean(name, t)
	event["upstream_server"] = server
	event["redacted_args"] = s.clean(req.Params.Arguments, t)
	defer func() {
		duration := time.Since(started).Seconds()
		event["decision"] = decision
		event["latency_ms"] = duration * 1000
		calls.WithLabelValues(t.ID, server, label, decision).Inc()
		latency.WithLabelValues(t.ID, server).Observe(duration)
		g.audit(event)
	}()
	if !found || original == "" || !t.permits(name) {
		decision = "DENIED_RBAC"
		return nil, -32003, "tool_access_denied"
	}
	p, c, err := g.connect(ctx, srv, t)
	if err != nil {
		return nil, -32001, "server_unavailable"
	}
	items, err := p.list(ctx, c)
	if err != nil {
		if ctx.Err() == nil {
			p.drop(c)
		}
		return nil, -32001, "list_failed"
	}
	for _, tool := range items {
		if tool.Name == original {
			label = name
			break
		}
	}
	if label == "unknown" {
		decision = "DENIED_RBAC"
		return nil, -32003, "tool_access_denied"
	}
	if policy.RPM > 0 {
		limits := t
		limits.ID += ":tool:" + Digest(name)
		limits.RPM = policy.RPM
		q := g.ticket(limits, "", false)
		reason, e := q.run(ctx, "reserve", 0, 0)
		if e != nil && !s.FailOpen {
			return nil, -32001, "quota_unavailable"
		}
		if reason != "" {
			decision = "RATE_LIMITED"
			return nil, -32029, "tool_rate_limited"
		}
	}
	res, err := c.CallTool(ctx, &mcp.CallToolParams{Name: original, Arguments: req.Params.Arguments})
	if err != nil {
		if ctx.Err() == nil {
			p.drop(c)
		}
		return nil, -32001, "tool_failed"
	}
	var out any
	dec := json.NewDecoder(strings.NewReader(string(JSON(res))))
	dec.UseNumber()
	if dec.Decode(&out) != nil {
		return nil, -32603, "invalid_result"
	}
	clean := s.clean(out, t)
	preview := string(JSON(clean))
	event["redacted_result_preview"] = preview[:min(len(preview), 4096)]
	if !res.IsError {
		decision = "ALLOWED"
	}
	if t.Inline {
		return clean, 0, ""
	}
	return res, 0, ""
}

var sensitive = regexp.MustCompile("(?i)api[_-]?key|password|secret|authorization|token|底价")
var builtin = []*regexp.Regexp{
	regexp.MustCompile("(?i)bearer +[a-z0-9._~+/=-]+|sk-[A-Za-z0-9_-]+"),
	regexp.MustCompile("[0-9]{17}[0-9Xx]|[0-9]{13,19}"),
	regexp.MustCompile("[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+[.][a-zA-Z]{2,}"),
	regexp.MustCompile("(1[3-9][0-9])[0-9]{4}([0-9]{4})"),
}

func (s *snapshot) clean(v any, t Tenant) any {
	switch x := v.(type) {
	case Object:
		out := Object{}
		for k, val := range x {
			if sensitive.MatchString(k) {
				out[k] = "***"
				pii.WithLabelValues(t.ID, "field").Inc()
			} else {
				out[k] = s.clean(val, t)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = s.clean(val, t)
		}
		return out
	case json.Number:
		if len(x.String()) >= 11 {
			return "***"
		}
	case string:
		// MCP TextContent can carry a serialized JSON document. Preserve its syntax.
		text := strings.TrimSpace(x)
		if (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && json.Valid([]byte(text)) {
			var inner any
			d := json.NewDecoder(strings.NewReader(text))
			d.UseNumber()
			if d.Decode(&inner) == nil {
				return string(JSON(s.clean(inner, t)))
			}
		}
		for i, re := range builtin {
			if re.MatchString(x) {
				pii.WithLabelValues(t.ID, fmt.Sprint(i)).Inc()
				mask := "***"
				if i == 3 {
					mask = "${1}****${2}"
				}
				x = re.ReplaceAllString(x, mask)
			}
		}
		for _, re := range s.rules {
			x = re.ReplaceAllString(x, "***")
		}
		return x
	}
	return v
}

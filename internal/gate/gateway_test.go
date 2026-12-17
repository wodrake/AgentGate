package gate

import (
	"bytes"
	"context"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setup(t *testing.T, urls ...string) *Gateway {
	t.Helper()
	c := Config{Strategy: "prefix_hash", Flat: true, Tenants: []Tenant{{ID: "a", Hash: Digest("key"), Models: []string{"*"}, Allow: []string{"*"}, Deny: []string{"create_*"}, Inline: true, RPM: 120, TPM: 10000, SSE: 2, Budget: 3000, Cost: 50000}}, Routes: map[string][][]string{}, Nodes: map[string]Endpoint{}}
	for i, url := range urls {
		id := fmt.Sprint("n", i)
		c.Nodes[id] = Endpoint{URL: url}
		c.Routes["chat"] = append(c.Routes["chat"], []string{id})
	}
	data, _ := yaml.Marshal(c)
	g, err := New(data, "admin", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g
}
func call(g *Gateway, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer key")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

const chat = "/v1/chat/completions"
const streamBody = `{"model":"chat","stream":true,"temperature":0,"messages":[]}`

func TestSwitchAndReplay(t *testing.T) {
	var runs atomic.Int64
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		runs.Add(1)
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"结果"},"finish_reason":"stop"}],"usage":{"total_tokens":9}}`+"\n\ndata: [DONE]\n\n")
	}))
	defer backup.Close()
	g := setup(t, primary.URL, backup.URL)
	for i, b := range []string{streamBody, strings.Replace(streamBody, "true", "false", 1), streamBody} {
		w := call(g, chat, b)
		if !strings.Contains(w.Body.String(), "结果") || i > 0 && w.Header().Get("X-Cache-Status") != "HIT-EXACT" {
			t.Fatal(w.Code, w.Header(), w.Body)
		}
	}
	if runs.Load() != 1 {
		t.Fatal("unexpected upstream calls")
	}
}
func TestNoReplayAfterCommit(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"partial"}}]}`+"\n\n")
	}))
	defer primary.Close()
	var calls atomic.Int64
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer second.Close()
	g := setup(t, primary.URL, second.URL)
	w := call(g, chat, streamBody)
	if !strings.Contains(w.Body.String(), "stream_interrupted") || calls.Load() != 0 {
		t.Fatal(w.Body)
	}
}
func TestQuotaRace(t *testing.T) {
	for _, reason := range []string{"rpm", "tpm", "sse", "session_budget_exceeded"} {
		t.Run(reason, func(t *testing.T) {
			g := setup(t, "http://localhost")
			tenant := g.live.Load().Tenants[0]
			tenant.SSE = 99
			switch reason {
			case "rpm":
				tenant.RPM = 3
			case "tpm":
				tenant.TPM = 300
			case "sse":
				tenant.SSE = 3
			default:
				tenant.Budget = 300
			}
			var ok atomic.Int64
			var wg sync.WaitGroup
			for range 20 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					q := g.ticket(tenant, "same", true)
					r, e := q.run(t.Context(), "reserve", 100, 0)
					if e != nil {
						t.Error(e)
					} else if r == "" {
						ok.Add(1)
					} else if r != reason {
						t.Error(r)
					}
				}()
			}
			wg.Wait()
			if ok.Load() != 3 {
				t.Fatal(ok.Load())
			}
		})
	}
}
func TestCancelSettles(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"abc"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer upstream.Close()
	g := setup(t, upstream.URL)
	server := httptest.NewServer(g)
	defer server.Close()
	req, _ := http.NewRequest("POST", server.URL+chat, strings.NewReader(streamBody))
	req.Header.Set("Authorization", "Bearer key")
	req.Header.Set("X-Session-Id", "s")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	q := g.ticket(g.live.Load().Tenants[0], "s", true)
	for range 100 {
		used, _ := g.db.HGet(t.Context(), q.keys[2], "tokens").Int64()
		if used > 0 && used < 100 && g.db.ZCard(t.Context(), q.keys[3]).Val() == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("reservation not refunded")
}

type authTransport struct{}

func (authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer key")
	return http.DefaultTransport.RoundTrip(r)
}
func TestMCP(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			for _, name := range []string{"get_price", "create_order"} {
				server.AddTool(&mcp.Tool{Name: name, InputSchema: Object{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "13800006175 a@demo.com sk-private"}}}, nil
				})
			}
			get := func(*http.Request) *mcp.Server { return server }
			var handler http.Handler = mcp.NewStreamableHTTPHandler(get, nil)
			if legacy {
				handler = mcp.NewSSEHandler(get, nil)
			}
			up := httptest.NewServer(handler)
			t.Cleanup(up.Close)
			g := setup(t, up.URL)
			g.live.Load().Servers = map[string]Server{"erp": {URL: up.URL, SSE: legacy}}
			gw := httptest.NewServer(g)
			defer gw.Close()
			hc := &http.Client{Transport: authTransport{}}
			var tr mcp.Transport = &mcp.StreamableClientTransport{Endpoint: gw.URL + "/mcp", HTTPClient: hc}
			if legacy {
				tr = &mcp.SSEClientTransport{Endpoint: gw.URL + "/mcp/sse", HTTPClient: hc}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			c, e := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, tr, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			list, e := c.ListTools(ctx, nil)
			if e != nil || len(list.Tools) != 1 || list.Tools[0].Name != "get_price" {
				t.Fatal(list, e)
			}
			res, e := c.CallTool(ctx, &mcp.CallToolParams{Name: "get_price", Arguments: Object{}})
			if e != nil || !bytes.Contains(JSON(res), []byte("138****6175")) || strings.Contains(string(JSON(res)), "private") {
				t.Fatal(res, e)
			}
			denied := call(g, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_order"}}`)
			if denied.Code != 403 || !strings.Contains(denied.Body.String(), "-32003") {
				t.Fatal(denied.Body)
			}
		})
	}
}
func TestConsole(t *testing.T) {
	g := setup(t, "http://localhost")
	for path, want := range map[string]string{"/ui/": "AgentGate Console", "/ui/app.js": "pollMetrics"} {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/ui/" {
		t.Fatal("root redirect", w.Code)
	}
}
func TestReload(t *testing.T) {
	g := setup(t, "http://localhost")
	c := g.live.Load().Config
	c.Strategy = "least_conn"
	for _, strategy := range []string{"least_conn", "broken"} {
		c.Strategy = strategy
		r := httptest.NewRequest("PUT", "/admin/config", bytes.NewReader(JSON(c)))
		r.Header.Set("Authorization", "Bearer admin")
		g.ServeHTTP(httptest.NewRecorder(), r)
		if g.live.Load().Strategy != "least_conn" {
			t.Fatal("invalid snapshot")
		}
	}
}
func TestMCPTimeoutPreservesSharedSessionAndReloadPrunes(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "get_fast", InputSchema: Object{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "fast"}}}, nil
	})
	server.AddTool(&mcp.Tool{Name: "get_slow", InputSchema: Object{"type": "object"}}, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		select {
		case <-time.After(300 * time.Millisecond):
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "slow"}}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	up := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	t.Cleanup(up.Close)

	g := setup(t, up.URL)
	c := g.live.Load().Config
	c.Servers = map[string]Server{"erp": {URL: up.URL}}
	r := httptest.NewRequest("PUT", "/admin/config", bytes.NewReader(JSON(c)))
	r.Header.Set("Authorization", "Bearer admin")
	g.ServeHTTP(httptest.NewRecorder(), r)

	// Warm shared session.
	if w := call(g, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_fast"}}`); w.Code != 200 || !strings.Contains(w.Body.String(), "fast") {
		t.Fatal(w.Code, w.Body.String())
	}
	var before *mcp.ClientSession
	g.remotes.Range(func(_, v any) bool {
		p := v.(*remote)
		p.mu.Lock()
		before = p.session
		p.mu.Unlock()
		return true
	})
	if before == nil {
		t.Fatal("expected active shared session")
	}

	// Caller timeout on get_slow must not drop the shared session.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	slowReq := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_slow"}}`)).WithContext(ctx)
	slowReq.Header.Set("Authorization", "Bearer key")
	g.ServeHTTP(httptest.NewRecorder(), slowReq)

	var after *mcp.ClientSession
	g.remotes.Range(func(_, v any) bool {
		p := v.(*remote)
		p.mu.Lock()
		after = p.session
		p.mu.Unlock()
		return true
	})
	if after != before {
		t.Fatal("caller timeout dropped shared MCP session")
	}

	// Removing server via hot-reload must prune stale g.remotes entries.
	c.Servers = nil
	r = httptest.NewRequest("PUT", "/admin/config", bytes.NewReader(JSON(c)))
	r.Header.Set("Authorization", "Bearer admin")
	g.ServeHTTP(httptest.NewRecorder(), r)
	count := 0
	g.remotes.Range(func(_, _ any) bool { count++; return true })
	if count != 0 {
		t.Fatalf("stale MCP remotes not pruned: %d", count)
	}
}

package gate

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnchorAndLoad(t *testing.T) {
	body := Object{"model": "chat", "messages": []any{Object{"role": "user", "content": "original"}}}
	key := Prefix(body)
	body["messages"] = append(body["messages"].([]any), Object{"role": "assistant", "content": "next"})
	if Prefix(body) != key {
		t.Fatal("history changed anchor")
	}
	nodes := map[string]*node{"a": {}, "b": {}}
	p, _ := makePool([]string{"a", "b"}, nodes)
	first := p.pick("prefix_hash", key, nil, 1.25)
	first.active.Store(20)
	if p.pick("prefix_hash", key, nil, 1.25) == first {
		t.Fatal("hot node selected")
	}
}
func TestHalfOpen(t *testing.T) {
	n := new(node)
	for range 3 {
		n.report(false)
	}
	if n.available(true) {
		t.Fatal("open breaker admitted traffic")
	}
	n.until = time.Now().Add(-time.Second)
	for range 2 {
		if !n.available(true) || n.available(true) {
			t.Fatal("expected exactly one probe")
		}
		n.report(true)
	}
	if !n.until.IsZero() {
		t.Fatal("breaker failed to recover")
	}
}
func TestHalfOpenCancelDoesNotLockOrRecover(t *testing.T) {
	started := make(chan struct{}, 2)
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	defer srv.Close()
	defer close(stop)
	g := setup(t, srv.URL)
	n := g.live.Load().nodes["n0"]
	for range 3 {
		n.report(false)
	}
	n.mu.Lock()
	n.until = time.Now().Add(-time.Second)
	n.mu.Unlock()

	// Cancel a half-open probe mid-attempt twice: must not recover or wedge testing=true.
	for range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequest("POST", chat, strings.NewReader(streamBody)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer key")
		done := make(chan struct{})
		go func() {
			g.ServeHTTP(httptest.NewRecorder(), req)
			close(done)
		}()
		<-started
		cancel()
		<-done
	}
	n.mu.Lock()
	testingFlag, probes, open := n.testing, n.probes, !n.until.IsZero()
	n.mu.Unlock()
	if testingFlag || probes != 0 || !open {
		t.Fatalf("unexpected half-open state: testing=%v probes=%d open=%v", testingFlag, probes, open)
	}
	if !n.available(false) {
		t.Fatal("half-open node permanently wedged")
	}
}
func TestSlowPreludeFallbackAndClientError(t *testing.T) {
	var code atomic.Int64
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code.Load() != 0 {
			w.WriteHeader(int(code.Load()))
			return
		}
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer first.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[]}\n\ndata: [DONE]\n\n")
	}))
	defer backup.Close()
	g := setup(t, first.URL, backup.URL)
	g.live.Load().FirstMS = 100
	w := call(g, chat, streamBody)
	if w.Header().Get("X-Fallback-Count") != "1" {
		t.Fatal(w.Body)
	}
	code.Store(400)
	if w = call(g, chat, streamBody); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestLeaseExpiryAndReconciliation(t *testing.T) {
	g := setup(t, "http://localhost")
	tenant := g.live.Load().Tenants[0]
	tenant.SSE = 1
	q := g.ticket(tenant, "same", true)
	q.reserved = 500
	q.cost = 500
	if reason, e := q.run(t.Context(), "reserve", 500, 500); e != nil || reason != "" {
		t.Fatal(reason, e)
	}
	q.settle(t.Context(), 42, 84)
	data := g.db.HGetAll(t.Context(), q.keys[2]).Val()
	if data["tokens"] != "42" || data["cost"] != "84" {
		t.Fatal(data)
	}
	q.run(t.Context(), "reserve", 1, 1)
	g.local.FastForward(62 * time.Second)
	next := g.ticket(tenant, "same", true)
	if reason, e := next.run(t.Context(), "reserve", 10, 10); e != nil || reason != "" {
		t.Fatal(reason, e)
	}
}
func TestNestedRedaction(t *testing.T) {
	s := snapshot{}
	v := Object{"api_key": "private", "nested": []any{"13800006175", "12345678901234567X", "4111111111111111", "foo@example.org", "Bearer testsecret", "sk-abcdef"}}
	got := string(JSON(s.clean(v, Tenant{ID: "test"})))
	for _, secret := range []string{"private", "1380000", "12345678", "411111", "foo@", "testsecret", "abcdef"} {
		if strings.Contains(got, secret) {
			t.Fatalf("secret survived: %s", secret)
		}
	}
}

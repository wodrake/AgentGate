package gate

import (
	"bytes"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gopkg.in/yaml.v3"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestCrashReconciliation(t *testing.T) {
	g := setup(t, "http://localhost")
	ctx := t.Context()
	tenant := g.live.Load().Tenants[0]
	for _, sent := range []bool{false, true} {
		q := g.ticket(tenant, "budget", true)
		q.reserved = 100
		q.cost = 200
		if reason, err := q.run(ctx, "reserve", 100, 200); reason != "" || err != nil {
			t.Fatal(reason, err)
		}
		if sent {
			if reason, e := q.run(ctx, "dispatch", 0, 0); reason != "" || e != nil {
				t.Fatal(reason, e)
			}
		}
		g.db.ZAdd(ctx, q.keys[5], redis.Z{Member: q.id, Score: 1})
		p := "ag:{" + tenant.ID + "}:"
		if err := g.sweep(ctx, p); err != nil {
			t.Fatal(err)
		}
		if sent {
			if g.db.HGet(ctx, q.keys[2], "tokens").Val() != "100" {
				t.Fatal("unknown usage refunded")
			}
			for _, want := range []string{"corrected", "closed"} {
				if out, err := g.adjust(ctx, p, q.id, "resolve", 40, 80); err != nil || out != want {
					t.Fatal(out, err)
				}
			}
			q.settle(ctx, 10, 20)
			if g.db.HGet(ctx, q.keys[2], "tokens").Val() != "40" || g.db.HGet(ctx, q.keys[2], "cost").Val() != "80" {
				t.Fatal("duplicate adjustment")
			}
		} else if g.db.HGet(ctx, q.keys[2], "tokens").Val() != "0" {
			t.Fatal("unsubmitted hold retained")
		}
	}
}
func TestEmbeddedJSONMask(t *testing.T) {
	s := &snapshot{}
	out := s.clean(`{"timestamp":1234567890123,"secret":"private"}`, Tenant{}).(string)
	if !json.Valid([]byte(out)) || out != `{"secret":"***","timestamp":"***"}` {
		t.Fatal(out)
	}
}

// AG_TEST_REDIS must be a disposable Redis instance, never a business DB.
func TestRedisRecoveryAfterRestart(t *testing.T) {
	addr := os.Getenv("AG_TEST_REDIS")
	if addr == "" {
		t.Skip("set AG_TEST_REDIS for real Redis")
	}
	template := setup(t, "http://localhost")
	cfg := template.live.Load().Config
	cfg.Tenants[0].ID = "test-" + uuid.NewString()
	data, _ := yaml.Marshal(cfg)
	open := func() *Gateway {
		g, err := New(data, "local", addr, "")
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	a := open()
	ctx := t.Context()
	q := a.ticket(cfg.Tenants[0], "thread", true)
	if why, e := q.run(ctx, "reserve", 120, 240); e != nil || why != "" {
		t.Fatal(why, e)
	}
	if why, e := q.run(ctx, "dispatch", 0, 0); e != nil || why != "" {
		t.Fatal(why, e)
	}
	a.Close() // no settle
	b := open()
	defer b.Close()
	b.db.ZAdd(ctx, q.keys[5], redis.Z{Member: q.id, Score: 1})
	if e := b.sweep(ctx, "ag:{"+q.t.ID+"}:"); e != nil {
		t.Fatal(e)
	}
	for _, result := range []string{"corrected", "closed"} {
		req := httptest.NewRequest("POST", "/admin/reconciliation?tenant="+q.t.ID, bytes.NewReader(JSON(Object{"id": q.id, "tokens": 21, "cost": 42})))
		req.Header.Set("Authorization", "Bearer local")
		w := httptest.NewRecorder()
		b.ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), result) {
			t.Fatal(w.Code, w.Body)
		}
	}
	if b.db.HGet(ctx, q.keys[2], "tokens").Val() != "21" || b.db.HGet(ctx, q.keys[2], "cost").Val() != "42" {
		t.Fatal("incorrect balance")
	}
}

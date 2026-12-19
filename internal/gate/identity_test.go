package gate

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"gopkg.in/yaml.v3"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
)

// Run against a disposable PostgreSQL database. Each run creates a unique user and role.
func TestIdentityLifecycle(t *testing.T) {
	dsn := os.Getenv("AG_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AG_TEST_DATABASE_URL to a disposable database")
	}
	config, err := yaml.Marshal(setup(t, "http://localhost").live.Load().Config)
	if err != nil {
		t.Fatal(err)
	}
	addr := os.Getenv("AG_TEST_REDIS_ADDR")
	if addr != "" {
		t.Setenv("AG_IAM_CACHE", "1")
	}
	g, err := New(config, "admin", addr, dsn)
	if err != nil {
		t.Fatal("could not start test database gateway")
	}
	defer g.Close()
	reader := g
	if addr != "" {
		reader, err = New(config, "admin", addr, dsn)
		if err != nil {
			t.Fatal("reader failed")
		}
		defer reader.Close()
	}
	id := rand.Text()
	post := func(path, key string, body Object, status int) Object {
		t.Helper()
		r := httptest.NewRequest("POST", path, bytes.NewReader(JSON(body)))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-ERP-User", id)
		w := httptest.NewRecorder()
		if path == "/admin/identity" {
			g.ServeHTTP(w, r)
		} else {
			reader.ServeHTTP(w, r)
		}
		if w.Code != status {
			t.Fatalf("%s got %d want %d", path, w.Code, status)
		}
		var out Object
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const admin = "/admin/identity"
	const login = "/identity/login"
	role := Object{"action": "role", "id": id, "tenant": "a", "tools": []string{"create_order"}}
	post(admin, "key", role, 401)
	post(admin, "admin", role, 400)
	role["tools"] = []string{"search"}
	post(admin, "admin", role, 200)
	post(admin, "admin", Object{"action": "create", "id": id, "name": "test", "role": id}, 200)
	issue := Object{"action": "issue", "id": id, "days": 1}
	secret := post(admin, "admin", issue, 200)["secret"].(string)
	session := post(login, secret, nil, 200)["session"].(string)
	check := func(allowed bool) {
		t.Helper()
		_, tenant, ok := reader.principal(t.Context(), reader.live.Load(), session)
		if !ok || tenant.permits("search") != allowed {
			t.Fatal("wrong live permissions")
		}
	}
	check(true)
	ctx := t.Context()
	slot := g.iam + "session:" + Digest(session)
	var before string
	if addr != "" {
		if g.iam == "" || g.db.Exists(ctx, slot).Val() != 1 {
			t.Fatal("session was not cached")
		}
		before = g.db.Get(ctx, g.iam+"gate").Val()
	}
	role["tools"] = []string{}
	post(admin, "admin", role, 200)
	check(false)
	if addr != "" {
		// A delayed fill started before revocation must not overwrite the new view.
		keys := []string{g.iam + "gate", slot, g.iam + "user:" + id, g.iam + "role:" + id, g.iam + "credential:late"}
		n, err := fillIdentity.Run(ctx, g.db, keys, before, "old", "{}", 9999999999999).Int()
		if err != nil || n != 0 {
			t.Fatal("stale fill accepted or script failed")
		}
		// Simulate a crash between fencing and commit. Reads must use PG.
		if err := blockIdentity.Run(ctx, g.db, keys[:2], "!interrupted").Err(); err != nil {
			t.Fatal(err)
		}
		check(false)
		g.repairIdentity(ctx)
		check(false)
		if g.db.Exists(ctx, slot).Val() != 1 {
			t.Fatal("recovery failed")
		}
	}
	if addr != "" {
		// Only count calls begun after the admin HTTP response; in-flight work may finish.
		var wrong atomic.Int64
		for i := range 20 {
			want := i%2 == 0
			role["tools"] = []string{}
			if want {
				role["tools"] = []string{"search"}
			}
			post(admin, "admin", role, 200)
			var wg sync.WaitGroup
			for range 32 {
				wg.Go(func() {
					_, tr, ok := reader.principal(ctx, reader.live.Load(), session)
					if !ok || tr.permits("search") != want {
						wrong.Add(1)
					}
				})
			}
			wg.Wait()
		}
		if wrong.Load() != 0 {
			t.Fatalf("wrong authorizations: %d", wrong.Load())
		}
		t.Log("20 changes, 640 cross-instance checks, 0 mismatches")
	}
	issue["action"] = "rotate"
	replacement := post(admin, "admin", issue, 200)["secret"].(string)
	post(login, secret, nil, 401)
	post("/identity/me", session, nil, 401)
	session = post(login, replacement, nil, 200)["session"].(string)
	var cid string
	if err := g.pg.QueryRow(t.Context(), "select id from iam_credentials where digest=$1", Digest(replacement)).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	other := post(admin, "admin", Object{"action": "issue", "id": id, "days": 1}, 200)["secret"].(string)
	sibling := post(login, other, nil, 200)["session"].(string)
	post(admin, "admin", Object{"action": "revoke", "id": cid}, 200)
	post("/identity/me", session, nil, 401)
	post(login, replacement, nil, 401)
	post("/identity/me", sibling, nil, 200)
	post("/identity/logout", sibling, nil, 200)
	post("/identity/me", sibling, nil, 401)
	sibling = post(login, other, nil, 200)["session"].(string)
	post(admin, "admin", Object{"action": "status", "id": id, "enabled": false}, 200)
	post("/identity/me", sibling, nil, 401)
	post(login, other, nil, 401)
	if addr != "" {
		// Interrupt publication after the PostgreSQL commit. Keep Redis blocked
		// until the reader's recovery worker observes the durable pending record.
		gateKey := g.iam + "gate"
		tx, err := g.pg.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var target string
		if err := tx.QueryRow(ctx, "UPDATE iam_cache_outbox SET pending=true,revision=gen_random_uuid() RETURNING revision::text").Scan(&target); err != nil {
			t.Fatal(err)
		}
		if err := blockIdentity.Run(ctx, g.db, []string{gateKey, slot}, "!"+target).Err(); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		reader.repairIdentity(ctx)
		if g.db.Get(ctx, gateKey).Val() != target {
			t.Fatal("committed change was not published")
		}
		// Remove just the writer's Redis connection. Reads fall back to PG,
		// and a mutation without the fence cannot be acknowledged.
		if err := g.db.Close(); err != nil {
			t.Fatal(err)
		}
		post(admin, "admin", Object{"action": "status", "id": id, "enabled": true}, 503)
		post(login, other, nil, 401)
	}

}

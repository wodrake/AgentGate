package gate

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"gopkg.in/yaml.v3"
	"net/http/httptest"
	"os"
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
	g, err := New(config, "admin", "", dsn)
	if err != nil {
		t.Fatal("could not start test database gateway")
	}
	defer g.Close()
	id := rand.Text()
	post := func(path, key string, body Object, status int) Object {
		t.Helper()
		r := httptest.NewRequest("POST", path, bytes.NewReader(JSON(body)))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("X-ERP-User", id)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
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
		_, tenant, ok := g.principal(t.Context(), g.live.Load(), session)
		if !ok || tenant.permits("search") != allowed {
			t.Fatal("wrong live permissions")
		}
	}
	check(true)
	role["tools"] = []string{}
	post(admin, "admin", role, 200)
	check(false)
	issue["action"] = "rotate"
	replacement := post(admin, "admin", issue, 200)["secret"].(string)
	post(login, secret, nil, 401)
	post("/identity/me", session, nil, 401)
	session = post(login, replacement, nil, 200)["session"].(string)
	var cid string
	if err := g.pg.QueryRow(t.Context(), "select id from iam_credentials where digest=$1", Digest(replacement)).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	post(admin, "admin", Object{"action": "revoke", "id": cid}, 200)
	post("/identity/me", session, nil, 401)
	post(login, replacement, nil, 401)
}

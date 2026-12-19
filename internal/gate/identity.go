package gate

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"strings"
	"time"
)

//go:embed identity.sql
var identitySchema string

type principal struct {
	User   string   `json:"user"`
	Name   string   `json:"name"`
	Role   string   `json:"role"`
	Tenant string   `json:"tenant"`
	Tools  []string `json:"tools"`
}

// Resolve every call, including requests over an existing MCP connection.
func (g *Gateway) principal(ctx context.Context, s *snapshot, key string) (principal, Tenant, bool) {
	var p principal
	if g.pg == nil || !strings.HasPrefix(key, "ags_") {
		return p, Tenant{}, false
	}
	p, ok := g.resolve(ctx, Digest(key))
	if ok {
		for _, t := range s.Tenants {
			if t.ID != p.Tenant {
				continue
			}
			allowed := []string{}
			for _, tool := range p.Tools {
				if t.permits(tool) {
					allowed = append(allowed, tool)
				}
			}
			t.Hash = Digest(key)
			t.Allow = allowed
			p.Tools = allowed
			return p, t, true
		}
	}
	return p, Tenant{}, false
}

func (g *Gateway) identity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if g.pg == nil {
		fail(w, 503, "postgres_required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	s := g.live.Load()
	key := token(r)
	switch r.URL.Path {
	case "/identity/login":
		if r.Method != "POST" || !strings.HasPrefix(key, "agp_") {
			fail(w, 401, "invalid_credential")
			return
		}
		session := "ags_" + rand.Text() + rand.Text()
		tag, err := g.pg.Exec(ctx, `INSERT INTO iam_sessions(digest,credential,expires)
 SELECT $1,c.id,least(c.expires, now()+interval '8 hours') FROM iam_credentials c JOIN iam_users u ON u.id=c.user_id
 WHERE c.digest=$2 AND c.expires>now() AND c.revoked IS NULL AND u.enabled AND u.id=$3`, Digest(session), Digest(key), r.Header.Get("X-ERP-User"))
		if err != nil {
			fail(w, 503, "identity_unavailable")
			return
		}
		if tag.RowsAffected() != 1 {
			fail(w, 401, "invalid_credential")
			return
		}
		p, _, ok := g.principal(ctx, s, session)
		if !ok {
			fail(w, 403, "role_unavailable")
			return
		}
		g.pg.Exec(ctx, "DELETE FROM iam_sessions WHERE expires<=now()")
		send(w, 200, Object{"profile": p, "session": session})
		return
	case "/identity/me":
		p, _, ok := g.principal(ctx, s, key)
		if !ok {
			fail(w, 401, "session_invalid")
			return
		}
		send(w, 200, p)
		return
	case "/identity/logout":
		if r.Method != "POST" {
			fail(w, 405, "method")
			return
		}
		tx, err := g.pg.Begin(ctx)
		if err != nil {
			fail(w, 503, "unavailable")
			return
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, "DELETE FROM iam_sessions WHERE digest=$1", Digest(key)); err != nil || g.commitIdentity(ctx, tx, "session:"+Digest(key)) != nil {
			fail(w, 503, "unavailable")
			return
		}
		send(w, 200, Object{"ok": true})
		return
	}
	if g.admin == "" || subtle.ConstantTimeCompare([]byte(key), []byte(g.admin)) != 1 {
		fail(w, 401, "unauthorized")
		return
	}
	if r.Method == "GET" {
		g.identityState(ctx, w, s)
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "method")
		return
	}
	var in struct {
		Action, ID, Name, Role, Tenant string
		Tools                          []string
		Days                           int
		Enabled                        *bool
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || !identifier.MatchString(in.ID) {
		fail(w, 400, "invalid_input")
		return
	}
	tx, err := g.pg.Begin(ctx)
	if err != nil {
		fail(w, 503, "unavailable")
		return
	}
	defer tx.Rollback(ctx)
	out := Object{"ok": true}
	detail := Object{}
	exec := func(sql string, args ...any) bool {
		tag, e := tx.Exec(ctx, sql, args...)
		return e == nil && tag.RowsAffected() > 0
	}
	valid := false
	switch in.Action {
	case "role":
		for _, t := range s.Tenants {
			if t.ID != in.Tenant {
				continue
			}
			for _, name := range in.Tools {
				if len(name) > 200 || name == "" || strings.ContainsAny(name, "*?[]\\") || !t.permits(name) {
					fail(w, 400, "not_permitted")
					return
				}
			}
			valid = exec(`INSERT INTO iam_roles VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET tenant=excluded.tenant`, in.ID, in.Tenant)
			if _, err = tx.Exec(ctx, "DELETE FROM iam_permissions WHERE role_id=$1", in.ID); err != nil {
				valid = false
			}
			for _, tool := range in.Tools {
				valid = valid && exec("INSERT INTO iam_permissions VALUES($1,$2)", in.ID, tool)
			}
			detail = Object{"tenant": in.Tenant, "tools": in.Tools}
		}
	case "create", "edit":
		in.Name = strings.TrimSpace(in.Name)
		if in.Name == "" || len(in.Name) > 120 || !identifier.MatchString(in.Role) {
			break
		}
		if in.Action == "create" {
			valid = exec("INSERT INTO iam_users(id,display_name) VALUES($1,$2)", in.ID, in.Name)
		} else {
			valid = exec("UPDATE iam_users SET display_name=$2 WHERE id=$1", in.ID, in.Name)
		}
		valid = valid && exec("INSERT INTO iam_user_roles VALUES($1,$2) ON CONFLICT(user_id) DO UPDATE SET role_id=excluded.role_id", in.ID, in.Role)
		detail = Object{"role": in.Role}
	case "status":
		if in.Enabled == nil {
			break
		}
		valid = exec("UPDATE iam_users SET enabled=$2 WHERE id=$1", in.ID, *in.Enabled)
		if !*in.Enabled {
			_, err = tx.Exec(ctx, "DELETE FROM iam_sessions WHERE credential IN (SELECT id FROM iam_credentials WHERE user_id=$1)", in.ID)
			valid = valid && err == nil
		}
		detail = Object{"enabled": *in.Enabled}
	case "issue", "rotate":
		if in.Days < 1 || in.Days > 365 {
			break
		}
		valid = exec("SELECT 1 FROM iam_users WHERE id=$1 AND enabled FOR UPDATE", in.ID)
		if in.Action == "rotate" {
			_, err = tx.Exec(ctx, "UPDATE iam_credentials SET revoked=now() WHERE user_id=$1 AND revoked IS NULL", in.ID)
			valid = valid && err == nil
		}
		id := uuid.NewString()
		plain := "agp_" + rand.Text() + rand.Text()
		valid = valid && exec("INSERT INTO iam_credentials(id,user_id,digest,expires) VALUES($1,$2,$3,now()+$4::int*interval '1 day')", id, in.ID, Digest(plain), in.Days)
		out["secret"] = plain
		detail = Object{"credential": id, "days": in.Days}
	case "revoke":
		valid = exec("UPDATE iam_credentials SET revoked=now() WHERE id=$1 AND revoked IS NULL", in.ID)
	}
	if !valid {
		fail(w, 400, "invalid_or_conflicting_change")
		return
	}
	var scope string
	switch in.Action {
	case "role":
		scope = "role:" + in.ID
	case "edit", "status", "rotate":
		scope = "user:" + in.ID
	case "revoke":
		cid, err := uuid.Parse(in.ID)
		if err != nil {
			fail(w, 400, "invalid_id")
			return
		}
		scope = "credential:" + cid.String()
	}
	if !exec("INSERT INTO iam_audit(actor,action,target,detail) VALUES('admin',$1,$2,$3)", in.Action, in.ID, JSON(detail)) || g.commitIdentity(ctx, tx, scope) != nil {
		fail(w, 503, "save_failed")
		return
	}
	send(w, 200, out)
}

func (g *Gateway) identityState(ctx context.Context, w http.ResponseWriter, s *snapshot) {
	var raw []byte
	err := g.pg.QueryRow(ctx, `SELECT json_build_object(
 'users',(SELECT json_agg(a) FROM (SELECT u.id,u.display_name AS name,u.enabled,b.role_id AS role,
 coalesce(x.tokens,0) AS tokens FROM iam_users u JOIN iam_user_roles b ON u.id=b.user_id
 LEFT JOIN (SELECT body->>'iam_user' uid,sum((body->>'total_tokens')::bigint) tokens FROM gateway_events
 WHERE created_at>=date_trunc('day',now(),'Asia/Shanghai') AND body->>'iam_user' IS NOT NULL GROUP BY 1)x ON x.uid=u.id ORDER BY u.id)a),
 'roles',(SELECT json_agg(a) FROM (SELECT r.*,ARRAY(SELECT tool FROM iam_permissions WHERE role_id=r.id ORDER BY tool) tools FROM iam_roles r ORDER BY id)a),
 'credentials',(SELECT json_agg(a) FROM (SELECT id,user_id,created,expires,revoked FROM iam_credentials ORDER BY created DESC)a),
 'audit',(SELECT json_agg(a) FROM (SELECT * FROM iam_audit ORDER BY id DESC LIMIT 100)a))`).Scan(&raw)
	if err != nil {
		fail(w, 503, "read_failed")
		return
	}
	var out Object
	json.Unmarshal(raw, &out)
	// Raw tool metadata stays server-side. Show only names allowed by tenant policy.
	catalog := map[string][]string{}
	for _, t := range s.Tenants {
		catalog[t.ID] = []string{}
	}
	for id, srv := range s.Servers {
		p, c, e := g.connect(ctx, srv, Tenant{ID: "@catalog"})
		if e != nil {
			out["offline"] = true
			continue
		}
		list, e := p.list(ctx, c)
		if e != nil {
			out["offline"] = true
			continue
		}
		for _, tool := range list {
			name := tool.Name
			if !s.Flat {
				name = id + "__" + name
			}
			for _, t := range s.Tenants {
				if t.permits(name) {
					catalog[t.ID] = append(catalog[t.ID], name)
				}
			}
		}
	}
	out["catalog"] = catalog
	send(w, 200, out)
}

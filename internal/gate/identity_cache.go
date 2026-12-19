package gate

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"time"
)

var iamReads = count("iam_resolution_total", "source")

// Keys share a per-database namespace. A missing version invalidates the
// cached entry, even if individual keys were evicted in different orders.
var readIdentity = redis.NewScript(`
local fence=redis.call('GET',KEYS[1])
if not fence or string.sub(fence,1,1)=='!' then return '' end
local raw=redis.call('GET',KEYS[2])
if not raw then return fence end
local v=cjson.decode(raw)
for i=1,3 do
 if redis.call('GET',v[i])~=v[i+3] then return fence end
end
return v[7]`)

var fillIdentity = redis.NewScript(`
if redis.call('GET',KEYS[1])~=ARGV[1] then return 0 end
local v={}
for i=1,3 do
 local k=KEYS[i+2]
 v[i]=k
 local ver=redis.call('GET',k)
 if not ver then
  ver=ARGV[2]
  redis.call('SET',k,ver,'EX',600)
 end
 v[i+3]=ver
end
v[7]=ARGV[3]
redis.call('SET',KEYS[2],cjson.encode(v),'PXAT',ARGV[4])
return 1`)

var blockIdentity = redis.NewScript(`
redis.call('SET',KEYS[1],ARGV[1])
redis.call('DEL',KEYS[2])
return 1`)

func (g *Gateway) resolve(ctx context.Context, digest string) (principal, bool) {
	var p principal
	var fence string
	prefix := g.iam
	keys := []string{prefix + "gate", prefix + "session:" + digest}
	if prefix != "" {
		raw, err := readIdentity.Run(ctx, g.db, keys).Text()
		if err == nil && len(raw) > 0 {
			if raw[0] == '{' {
				if json.Unmarshal([]byte(raw), &p) == nil {
					iamReads.WithLabelValues("redis").Inc()
					return p, true
				}
			} else {
				fence = raw
			}
		}
	}
	iamReads.WithLabelValues("postgres").Inc()
	var credential string
	var limit time.Time
	err := g.pg.QueryRow(ctx, `SELECT u.id,u.display_name,r.id,r.tenant,
 ARRAY(SELECT tool FROM iam_permissions WHERE role_id=r.id ORDER BY tool),
 c.id::text,least(c.expires,x.expires,now()+interval '60 seconds')
 FROM iam_sessions x JOIN iam_credentials c ON c.id=x.credential
 JOIN iam_users u ON u.id=c.user_id JOIN iam_user_roles b ON b.user_id=u.id
 JOIN iam_roles r ON r.id=b.role_id
 WHERE x.digest=$1 AND x.expires>now() AND c.revoked IS NULL AND c.expires>now() AND u.enabled`, digest).Scan(&p.User, &p.Name, &p.Role, &p.Tenant, &p.Tools, &credential, &limit)
	if err != nil {
		return principal{}, false
	}
	if fence != "" {
		keys = append(keys, prefix+"user:"+p.User, prefix+"role:"+p.Role, prefix+"credential:"+credential)
		fillIdentity.Run(ctx, g.db, keys, fence, uuid.NewString(), JSON(p), limit.UnixMilli())
	}
	return p, true
}

// Serialize control-plane mutations, not reads. Invalidate the affected
// scope BEFORE commit. Blocked readers go to PG, never an old snapshot.
func (g *Gateway) commitIdentity(ctx context.Context, tx pgx.Tx, scope string) error {
	if g.iam == "" || scope == "" {
		return tx.Commit(ctx)
	}
	rev := uuid.NewString()
	if _, err := tx.Exec(ctx, "UPDATE iam_cache_outbox SET revision=$1,pending=true", rev); err != nil {
		return err
	}
	if err := blockIdentity.Run(ctx, g.db, []string{g.iam + "gate", g.iam + scope}, "!"+rev).Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// Failure here is safe. The next worker pass drains the pending record.
	g.repairIdentity(ctx)
	return nil
}

// Also repairs a rollback/crash after the Redis fence but before PG commit.
// Never restore the old fence token after an aborted change.
func (g *Gateway) repairIdentity(ctx context.Context) {
	tx, err := g.pg.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	var pending bool
	var rev string
	if tx.QueryRow(ctx, "SELECT pending,revision::text FROM iam_cache_outbox FOR UPDATE SKIP LOCKED").Scan(&pending, &rev) != nil {
		return
	}
	key := g.iam + "gate"
	old, err := g.db.Get(ctx, key).Result()
	if err != nil && err != redis.Nil {
		return
	}
	if !pending && old == rev {
		return
	}
	if !pending {
		rev = uuid.NewString()
	}
	if _, err = tx.Exec(ctx, "UPDATE iam_cache_outbox SET pending=false,revision=$1", rev); err != nil {
		return
	}
	if g.db.Set(ctx, key, rev, 0).Err() != nil {
		return
	}
	tx.Commit(ctx)
}

func (g *Gateway) identityWorker() {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-tick.C:
			g.repairIdentity(g.ctx)
		}
	}
}

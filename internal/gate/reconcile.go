package gate

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Late repair adjusts only the session. The TPM bucket replenishes in one minute.
var repair = redis.NewScript(`
local id,mode=ARGV[1],ARGV[2]
local now=tonumber(redis.call('TIME')[1])*1000
local state=redis.call('HGET',KEYS[1],'state')
if not state then
 redis.call('ZREM',KEYS[2],id)
 redis.call('ZREM',KEYS[3],id)
 return 'closed'
end
if mode=='sweep' then
 local deadline=redis.call('ZSCORE',KEYS[2],id)
 if not deadline or tonumber(deadline)>now then return 'pending' end
 if state=='sent' then
  redis.call('ZADD',KEYS[3],now,id)
  redis.call('EXPIRE',KEYS[3],86400)
  redis.call('ZREM',KEYS[2],id)
  return 'review'
 end
elseif not redis.call('ZSCORE',KEYS[3],id) then return 'pending' end
local outcome='expired'
if redis.call('HGET',KEYS[1],'session')==KEYS[4] and
 redis.call('HGET',KEYS[1],'epoch')==redis.call('HGET',KEYS[4],'epoch') then
 for i,field in ipairs({'tokens','cost'}) do
  local delta=tonumber(ARGV[i+2])-tonumber(redis.call('HGET',KEYS[1],field))
  redis.call('HINCRBY',KEYS[4],field,delta)
 end
 outcome='corrected'
end
redis.call('ZREM',KEYS[2],id)
redis.call('ZREM',KEYS[3],id)
redis.call('DEL',KEYS[1])
return outcome`)

func (g *Gateway) adjust(ctx context.Context, p, id, op string, tokens, cost int64) (string, error) {
	hold := p + "hold:" + id
	session, err := g.db.HGet(ctx, hold, "session").Result()
	if err != nil && err != redis.Nil {
		return "", err
	}
	if session == "" {
		session = p + "missing"
	}
	return repair.Run(ctx, g.db, []string{hold, p + "due", p + "review", session}, id, op, tokens, cost).Text()
}
func (g *Gateway) sweep(ctx context.Context, p string) error {
	now, e := g.db.Time(ctx).Result()
	if e != nil {
		return e
	}
	ids, e := g.db.ZRangeByScore(ctx, p+"due", &redis.ZRangeBy{Min: "-inf", Max: strconv.FormatInt(now.UnixMilli(), 10), Count: 128}).Result()
	if e != nil {
		return e
	}
	for _, id := range ids {
		outcome, e := g.adjust(ctx, p, id, "sweep", 0, 0)
		if e != nil {
			return e
		}
		if outcome == "review" {
			slog.Warn("provider usage required", "reservation_id", id)
		}
	}
	return nil
}
func (g *Gateway) recoverReservations() {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-tick.C:
			for _, t := range g.live.Load().Tenants {
				if g.sweep(g.ctx, "ag:{"+t.ID+"}:") != nil {
					slog.Warn("reservation sweep failed")
				}
			}
		}
	}
}
func (g *Gateway) reconcileHTTP(w http.ResponseWriter, r *http.Request) {
	if g.admin == "" || subtle.ConstantTimeCompare([]byte(token(r)), []byte(g.admin)) != 1 {
		fail(w, 401, "unauthorized")
		return
	}
	tenant := r.URL.Query().Get("tenant")
	if !identifier.MatchString(tenant) {
		fail(w, 400, "tenant")
		return
	}
	p := "ag:{" + tenant + "}:"
	if r.Method == "GET" {
		ids, e := g.db.ZRange(r.Context(), p+"review", 0, 127).Result()
		if e != nil {
			fail(w, 503, "unavailable")
			return
		}
		rows := []Object{}
		for _, id := range ids {
			row, e := g.db.HGetAll(r.Context(), p+"hold:"+id).Result()
			if e != nil {
				fail(w, 503, "unavailable")
				return
			}
			if len(row) == 0 {
				g.db.ZRem(r.Context(), p+"review", id)
				continue
			}
			rows = append(rows, Object{"id": id, "tokens": row["tokens"], "cost": row["cost"]})
		}
		send(w, 200, rows)
		return
	}
	if r.Method != "POST" {
		fail(w, 405, "method")
		return
	}
	var v struct {
		ID           string
		Tokens, Cost *int64
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || !identifier.MatchString(v.ID) || v.Tokens == nil || v.Cost == nil || *v.Tokens < 0 || *v.Cost < 0 || *v.Tokens > 1e10 || *v.Cost > 1e15 {
		fail(w, 400, "invalid_usage")
		return
	}
	outcome, e := g.adjust(r.Context(), p, v.ID, "resolve", *v.Tokens, *v.Cost)
	if e != nil {
		fail(w, 503, "unavailable")
		return
	}
	slog.Info("budget resolution", "reservation_id", v.ID, "outcome", outcome, "tokens", *v.Tokens, "cost", *v.Cost)
	send(w, 200, Object{"result": outcome})
}

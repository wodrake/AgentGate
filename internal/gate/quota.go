package gate

import (
	"context"
	_ "embed"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"time"
)

//go:embed quota.lua
var script string
var quota = redis.NewScript(script)

type reservation struct {
	pending          chan admission
	closing          <-chan struct{}
	admitDone        <-chan struct{}
	db               *redis.Client
	keys             []string
	id               string
	t                Tenant
	streams, session int
	reserved, cost   int64
}

func (g *Gateway) ticket(t Tenant, session string, stream bool) *reservation {
	prefix := "ag:{" + t.ID + "}:"
	q := &reservation{db: g.db, t: t, id: uuid.NewString(), keys: []string{prefix + "rpm", prefix + "tpm", prefix + "session:" + Digest(session), prefix + "sse"}}
	if stream {
		q.streams = t.SSE
	}
	q.pending = g.pending
	if g.ctx != nil {
		q.closing = g.ctx.Done()
	}
	q.admitDone = g.admitDone
	if session != "" {
		q.keys = append(q.keys, prefix+"hold:"+q.id, prefix+"due", prefix+"review")
		q.session = 1
	}
	return q
}
func (q *reservation) run(ctx context.Context, op string, tokens, cost int64) (string, error) {
	args := []any{op, q.id, time.Now().UnixMilli(), q.t.RPM, q.t.TPM, q.streams, tokens, cost, q.session, q.t.Budget, q.t.Cost}
	if op == "reserve" && q.pending != nil {
		request := admission{q, tokens, args, make(chan *redis.Cmd, 1)}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-q.closing:
			return "", context.Canceled
		case q.pending <- request:
		}
		// Wait for the decision even on client disconnect so the caller can refund,
		// while still unblocking once admitLoop workers have drained on shutdown.
		select {
		case result := <-request.reply:
			return result.Text()
		case <-q.admitDone:
			select {
			case result := <-request.reply:
				return result.Text()
			default:
				return "", context.Canceled
			}
		}
	}
	return quota.Run(ctx, q.db, q.keys, args...).Text()
}
func (q *reservation) renew(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if msg, err := q.run(ctx, "renew", 0, 0); err != nil || msg != "" {
				cancel()
				return
			}
		}
	}
}
func (q *reservation) settle(parent context.Context, actual, cost int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
	defer cancel()
	_, span := tracer.Start(ctx, "quota.reconcile")
	defer span.End()
	// Session adjustments are guarded by a reservation ID. Never retry
	// ambiguous failures for the old untracked, sessionless path.
	for i := 0; i < 3; i++ {
		_, err := q.run(ctx, "settle", actual-q.reserved, cost-q.cost)
		if err == nil {
			return
		}
		if q.session == 0 || ctx.Err() != nil {
			break
		}
		time.Sleep(time.Duration(i+1) * 50 * time.Millisecond)
	}
	slog.Error("quota reconciliation failed", "request", q.id)
}

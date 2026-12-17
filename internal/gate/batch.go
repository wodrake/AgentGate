package gate

import (
	"context"
	_ "embed"
	"errors"
	"github.com/redis/go-redis/v9"
	"time"
)

//go:embed bulk.lua
var bulkScript string
var bulk = redis.NewScript(bulkScript)

func (g *Gateway) reserveGroup(ctx context.Context, batch []admission) bool {
	first := batch[0]
	if len(batch) < 2 || first.ticket.session != 0 {
		return false
	}
	limits := first.ticket.t
	args := []any{limits.RPM, limits.TPM, first.ticket.streams}
	for _, item := range batch {
		q := item.ticket
		if q.t.ID != limits.ID || q.session != 0 || q.t.RPM != limits.RPM || q.t.TPM != limits.TPM || q.streams != first.ticket.streams {
			return false
		}
		args = append(args, q.id, item.amount)
	}
	answers, err := bulk.Run(ctx, g.db, first.ticket.keys, args...).StringSlice()
	if err == nil && len(answers) != len(batch) {
		err = errors.New("incomplete admission results")
	}
	for i, item := range batch {
		cmd := redis.NewCmd(ctx)
		if err != nil {
			cmd.SetErr(err)
		} else {
			cmd.SetVal(answers[i])
		}
		item.reply <- cmd
	}
	return true
}

type admission struct {
	ticket *reservation
	amount int64
	args   []any
	reply  chan *redis.Cmd
}

func (g *Gateway) drainPending() {
	for {
		select {
		case req := <-g.pending:
			cmd := redis.NewCmd(context.Background())
			cmd.SetErr(context.Canceled)
			req.reply <- cmd
		default:
			return
		}
	}
}

// Workers drain only already queued reservations. No batching timer is
// added to isolated requests. Each Lua invocation stays atomic in Redis.
func (g *Gateway) admitLoop(ctx context.Context) {
	for {
		var first admission
		select {
		case <-ctx.Done():
			g.drainPending()
			return
		case first = <-g.pending:
		}
		batch := make([]admission, 1, 64)
		batch[0] = first
	drain:
		for len(batch) < cap(batch) {
			select {
			case req := <-g.pending:
				batch = append(batch, req)
			default:
				break drain
			}
		}
		budget, cancel := context.WithTimeout(ctx, 3*time.Second)
		if g.reserveGroup(budget, batch) {
			cancel()
			continue
		}
		pipe := g.db.Pipeline()
		results := make([]*redis.Cmd, len(batch))
		for i, item := range batch {
			results[i] = quota.EvalSha(budget, pipe, item.ticket.keys, item.args...)
		}
		pipe.Exec(budget)
		for i, item := range batch {
			cmd := results[i]
			// NOSCRIPT means this operation never ran. Network timeouts are ambiguous.
			if redis.HasErrorPrefix(cmd.Err(), "NOSCRIPT") {
				cmd = quota.Run(budget, g.db, item.ticket.keys, item.args...)
			}
			item.reply <- cmd
		}
		cancel()
	}
}

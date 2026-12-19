package gate

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"log/slog"
	"time"
)

func count(name string, labels ...string) *prometheus.CounterVec {
	return promauto.NewCounterVec(prometheus.CounterOpts{Name: "agentgate_" + name, Help: name}, labels)
}
func hist(name string, labels ...string) *prometheus.HistogramVec {
	return promauto.NewHistogramVec(prometheus.HistogramOpts{Name: "agentgate_" + name, Help: name, Buckets: []float64{.00025, .0005, .001, .002, .003, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 15, 60}}, labels)
}

var (
	semanticEvents = count("semantic_cache_total", "result")
	requests       = count("llm_requests_total", "tenant", "model", "status", "cache_status")
	overhead       = hist("gateway_overhead_seconds", "endpoint")
	ttft           = hist("llm_ttft_seconds", "model", "upstream", "route_strategy")
	hits           = count("prefix_cache_hits_total", "model", "route_strategy", "result")
	active         = promauto.NewGaugeVec(prometheus.GaugeOpts{Name: "agentgate_active_sse_connections", Help: "Active streams"}, []string{"tenant"})
	rejects        = count("quota_rejections_total", "tenant", "reason")
	tokens         = count("llm_tokens_total", "tenant", "model", "direction")
	fallback       = count("upstream_fallbacks_total", "model", "from_node", "to_node", "reason")
	calls          = count("mcp_calls_total", "tenant", "server", "tool", "decision")
	pii            = count("mcp_pii_redactions_total", "tenant", "rule")
	latency        = hist("mcp_duration_seconds", "tenant", "server")
	dropped        = promauto.NewCounter(prometheus.CounterOpts{Name: "agentgate_audit_dropped_total", Help: "Dropped audit rows"})
)

const schema = `CREATE TABLE IF NOT EXISTS gateway_config(id int primary key,body bytea not null);
ALTER TABLE gateway_config ADD COLUMN IF NOT EXISTS generation bigint NOT NULL DEFAULT 1;
CREATE TABLE IF NOT EXISTS gateway_events(created_at timestamptz default now(),body jsonb not null);
CREATE INDEX IF NOT EXISTS tenant_time ON gateway_events ((body->>'tenant_id'),created_at DESC);
CREATE OR REPLACE VIEW llm_audit_logs AS SELECT created_at,body FROM gateway_events WHERE body->>'kind'='llm';
CREATE OR REPLACE VIEW mcp_audit_logs AS SELECT created_at,body FROM gateway_events WHERE body->>'kind'='mcp';`

func (g *Gateway) auditLoop() {
	defer close(g.done)
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	var rows [][]any
	flush := func() {
		if len(rows) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if _, err := g.pg.CopyFrom(ctx, pgx.Identifier{"gateway_events"}, []string{"body"}, pgx.CopyFromRows(rows)); err != nil {
			dropped.Add(float64(len(rows)))
			slog.Error("audit batch failed")
		}
		rows = nil
	}
	for {
		select {
		case <-timer.C:
			flush()
		case e, ok := <-g.events:
			if !ok {
				flush()
				return
			}
			if g.pg == nil {
				slog.Debug("audit", "event", e)
				continue
			}
			rows = append(rows, []any{JSON(e)})
			if len(rows) >= 128 {
				flush()
			}
		}
	}
}

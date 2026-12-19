package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func number(v any) int64 {
	switch x := v.(type) {
	case json.Number:
		n, _ := x.Int64()
		return n
	case float64:
		return int64(x)
	}
	return 0
}
func (g *Gateway) llm(w http.ResponseWriter, r *http.Request, s *snapshot, t Tenant, event Object) {
	start := time.Now()
	var body Object
	raw, readErr := readBody(r)
	if readErr != nil {
		fail(w, 400, "invalid_body")
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid_json")
		return
	}
	model, _ := body["model"].(string)
	pools := s.pools[model]
	if len(pools) == 0 || !matches(t.Models, model) {
		fail(w, 403, "model_denied")
		return
	}
	stream, _ := body["stream"].(bool)
	session := r.Header.Get("X-Session-Id")
	embedding := strings.HasSuffix(r.URL.Path, "embeddings")
	if len(session) > 128 || embedding && stream {
		fail(w, 400, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	status := 502
	cache := "BYPASS"
	event["kind"] = "llm"
	event["logical_model"] = model
	event["route_strategy"] = s.Strategy
	event["stream"] = stream
	if session != "" {
		event["session_id"] = Digest(session)
	}
	defer func() {
		event["status_code"] = status
		event["cache_status"] = cache
		event["client_aborted"] = r.Context().Err() != nil
		event["total_latency_ms"] = float64(time.Since(start).Microseconds()) / 1000
		requests.WithLabelValues(t.ID, model, strconv.Itoa(status), cache).Inc()
		g.audit(event)
	}()
	prompt := Estimate(string(raw))
	completion := number(body["max_completion_tokens"])
	if completion == 0 {
		completion = number(body["max_tokens"])
	}
	if completion < 0 {
		status = 400
		fail(w, status, "invalid_max_tokens")
		return
	}
	if completion == 0 {
		completion = 2048
	}
	if embedding {
		completion = 0
	}
	var maxPrice int64
	for _, pool := range pools {
		for _, n := range pool.nodes {
			maxPrice = max(maxPrice, n.Price)
		}
	}
	policy := r.Header.Get("X-Cache-Control")
	temperature, explicit := body["temperature"].(json.Number)
	temp, parseErr := temperature.Float64()
	deterministic := explicit && parseErr == nil && temp == 0
	useCache := (deterministic || r.Header.Get("X-Cache-Policy") == "exact" || policy == "exact" || embedding) &&
		policy != "bypass" && policy != "no-store" && policy != "no-cache" &&
		body["tools"] == nil && body["functions"] == nil && body["logprobs"] == nil && number(body["n"]) <= 1
	var key string
	var cached []byte
	var semantic candidate
	if useCache {
		_, span := tracer.Start(ctx, "cache.l1_lookup")
		normalized := maps.Clone(body)
		delete(normalized, "stream")
		delete(normalized, "stream_options")
		delete(normalized, "user")
		key = "l1:" + t.ID + ":" + Digest(s.revision+r.URL.Path+string(JSON(normalized)))
		cached, _ = g.db.Get(ctx, key).Bytes()
		cache = "MISS"
		if len(cached) > 0 {
			cache = "HIT-EXACT"
		}
		span.End()
	}
	if useCache && len(cached) == 0 && !embedding && g.embeddingURL != "" && r.Header.Get("X-Cache-Policy") == "semantic" {
		semantic, cached = g.semanticLookup(ctx, s, t, body)
		if len(cached) > 0 {
			cache = "HIT-SEMANTIC"
		}
	}
	w.Header().Set("X-Cache-Status", cache)
	q := g.ticket(t, session, stream)
	if session != "" {
		event["reservation_id"] = q.id
	}
	if len(cached) == 0 {
		q.reserved = prompt + min(completion, 2048)
		q.cost = q.reserved * maxPrice
	}
	_, span := tracer.Start(ctx, "quota.reserve")
	admissionStart := time.Now()
	reason, err := q.run(ctx, "reserve", q.reserved, q.cost)
	admissionEnd := time.Now()
	span.End()
	if err != nil && !s.FailOpen {
		status = 503
		fail(w, status, "quota_unavailable")
		return
	}
	if reason != "" {
		status = 429
		rejects.WithLabelValues(t.ID, reason).Inc()
		event["error_code"] = reason
		info := Object{"code": reason, "message": reason, "limit_type": reason, "retry_after_ms": 60000}
		if reason == "session_budget_exceeded" {
			used, _ := g.db.HGetAll(ctx, q.keys[2]).Result()
			info["used"] = used
			info["token_limit"] = t.Budget
			info["cost_limit"] = t.Cost
			delete(info, "retry_after_ms")
		} else {
			w.Header().Set("Retry-After", "60")
		}
		send(w, status, Object{"error": info})
		return
	}
	var x transfer
	var price int64
	if err == nil {
		defer func() {
			q.settle(ctx, x.usage.Total, x.usage.Total*price)
			event["prompt_tokens"] = x.usage.Prompt
			event["completion_tokens"] = x.usage.Output
			event["total_tokens"] = x.usage.Total
			event["cost_micro_usd"] = x.usage.Total * price
			tokens.WithLabelValues(t.ID, model, "prompt").Add(float64(max(0, x.usage.Prompt)))
			tokens.WithLabelValues(t.ID, model, "completion").Add(float64(max(0, x.usage.Output)))
		}()
		if stream {
			go q.renew(ctx, cancel)
		}
	}
	if stream {
		current := g.streams.Add(1)
		defer g.streams.Add(-1)
		for peak := g.peak.Load(); current > peak; peak = g.peak.Load() {
			if g.peak.CompareAndSwap(peak, current) {
				break
			}
		}
		gauge := active.WithLabelValues(t.ID)
		gauge.Inc()
		defer gauge.Dec()
	}
	if len(cached) > 0 {
		status = 200
		opts, _ := body["stream_options"].(Object)
		replay(w, cached, stream, opts["include_usage"] == true)
		return
	}
	// Mark the dispatch boundary before any network attempt. Never
	// automatically refund a hold once the provider may have consumed it.
	if q.session == 1 && err == nil {
		if msg, e := q.run(ctx, "dispatch", 0, 0); e != nil || msg != "" {
			status = 503
			fail(w, status, "reservation_unavailable")
			return
		}
	}
	affinity := session
	if affinity == "" {
		affinity = Prefix(body)
	}
	skip := map[*node]bool{}
	previous := ""
	var waiting time.Duration
	for tries := 0; tries < 3; tries++ {
		_, selectSpan := tracer.Start(ctx, "route.select_node")
		var n *node
		for _, pool := range pools {
			n = pool.pick(s.Strategy, t.ID+":"+affinity, skip, s.Factor)
			if n != nil {
				break
			}
		}
		selectSpan.End()
		if n == nil {
			break
		}
		if ctx.Err() != nil {
			n.release()
			break
		}
		if previous != "" {
			fallback.WithLabelValues(model, previous, n.name, "prelude").Inc()
		}
		skip[n] = true
		n.active.Add(1)
		payload := raw
		if n.Model != "" {
			other := maps.Clone(body)
			other["model"] = n.Model
			payload = JSON(other)
		}
		attemptCtx, attemptSpan := tracer.Start(ctx, "upstream.attempt")
		before := time.Now()
		a, e := attempt(attemptCtx, n, r, payload, stream, s.FirstMS)
		elapsed := time.Since(before)
		waiting += elapsed
		attemptSpan.End()
		if e != nil {
			n.active.Add(-1)
			if ctx.Err() != nil {
				n.release()
			} else {
				n.report(false)
			}
			previous = n.name
			continue
		}
		defer n.active.Add(-1)
		defer a.close()
		status = a.res.StatusCode
		event["upstream_node"] = n.name
		event["fallback_count"] = tries
		if status != 200 {
			n.report(true)
			w.Header().Set("Content-Type", a.res.Header.Get("Content-Type"))
			w.WriteHeader(status)
			io.CopyN(w, a.res.Body, 1<<20)
			return
		}
		price = n.Price
		own := time.Since(start) - waiting
		overhead.WithLabelValues(r.URL.Path).Observe(own.Seconds())
		ttft.WithLabelValues(model, n.name, s.Strategy).Observe(elapsed.Seconds())
		event["ttft_ms"] = elapsed.Seconds() * 1000
		event["gateway_overhead_ms"] = own.Seconds() * 1000
		header := w.Header()
		header.Set("X-Prepare-Us", strconv.FormatInt(admissionStart.Sub(start).Microseconds(), 10))
		header.Set("X-Quota-Us", strconv.FormatInt(admissionEnd.Sub(admissionStart).Microseconds(), 10))
		header.Set("X-Route-Us", strconv.FormatInt((own-admissionEnd.Sub(start)).Microseconds(), 10))
		header.Set("X-Gateway-Us", strconv.FormatInt(own.Microseconds(), 10))
		header.Set("X-Upstream", n.name)
		header.Set("X-Fallback-Count", strconv.Itoa(tries))
		prefix := a.res.Header.Get("X-Mock-Prefix-Cache")
		if prefix == "" {
			prefix = a.res.Header.Get("X-Prefix-Cache")
		}
		header.Set("X-Prefix-Cache", prefix)
		_, relaySpan := tracer.Start(ctx, "stream.relay")
		ok := a.relay(w, &x)
		relaySpan.End()
		if ok {
			n.report(true)
		} else if ctx.Err() != nil {
			n.release()
		} else {
			n.report(false)
		}
		if x.usage.Total <= 0 {
			x.usage.Prompt = prompt
			x.usage.Output = Estimate(x.answer.String())
			x.usage.Total = prompt + x.usage.Output
			event["estimated"] = true
		}
		if x.usage.Details.Cached > 0 {
			prefix = "HIT"
		}
		if prefix == "HIT" || prefix == "MISS" {
			hits.WithLabelValues(model, s.Strategy, strings.ToLower(prefix)).Inc()
			event["prefix_cache_hit"] = prefix == "HIT"
		}
		if !ok {
			event["error_code"] = "interrupted"
			return
		}
		if useCache && (embedding || x.stop && !x.unsafe) && ctx.Err() == nil {
			data := a.first
			if stream {
				data = x.completion()
			}
			if len(data) < 2<<20 {
				g.db.Set(ctx, key, data, time.Duration(s.TTL)*time.Second)
				g.semanticStore(ctx, semantic, data, time.Duration(s.TTL)*time.Second)
			}
		}
		return
	}
	fail(w, status, "upstream_unavailable")
}

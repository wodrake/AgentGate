package mock

import (
	"agentgate/internal/gate"
	"context"
	"encoding/json"
	"fmt"
	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"math/rand/v2"
	"net/http"
	"sync/atomic"
	"time"
)

type Fault struct {
	Code, Seconds, DelayMS, ChunkMS int
	Probability                     float64
	Cut                             bool
	until                           time.Time
}

func LLM() http.Handler {
	cache, _ := lru.New[string, bool](256)
	var fault atomic.Pointer[Fault]
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("POST /_mock/fault", func(w http.ResponseWriter, r *http.Request) {
		var f Fault
		if json.NewDecoder(r.Body).Decode(&f) != nil || f.Code != 0 && (f.Code < 400 || f.Code > 599) {
			w.WriteHeader(400)
			return
		}
		f.until = time.Now().Add(time.Duration(f.Seconds) * time.Second)
		fault.Store(&f)
		cache.Purge()
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /v1/", func(w http.ResponseWriter, r *http.Request) {
		var b gate.Object
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			w.WriteHeader(400)
			return
		}
		f := Fault{}
		if v := fault.Load(); v != nil && time.Now().Before(v.until) && (v.Probability == 0 || rand.Float64() < v.Probability) {
			f = *v
		}
		if f.Code != 0 {
			w.WriteHeader(f.Code)
			return
		}
		prefix := gate.Prefix(b)
		key := gate.Digest(prefix)
		length := prefixTokens(b)
		_, hit := cache.Get(key)
		delay := 260 + int(length*6/100)
		cached := int64(0)
		state := "MISS"
		if hit {
			state = "HIT"
			delay = 20 + rand.IntN(16)
			cached = length
		}
		w.Header().Set("X-Mock-Prefix-Cache", state)
		if f.DelayMS > 0 {
			delay = f.DelayMS
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Duration(delay) * time.Millisecond):
		}
		cache.Add(key, true)
		prompt := gate.Estimate(string(gate.JSON(b)))
		usage := gate.Object{"prompt_tokens": prompt, "completion_tokens": 4, "total_tokens": prompt + 4, "prompt_tokens_details": gate.Object{"cached_tokens": cached}}
		out := gate.Object{"object": "chat.completion", "id": "chatcmpl-demo", "model": b["model"], "created": time.Now().Unix(), "usage": usage}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/embeddings" {
			usage["total_tokens"] = prompt
			usage["completion_tokens"] = 0
			out["object"] = "list"
			out["data"] = []gate.Object{{"object": "embedding", "index": 0, "embedding": []float64{.2, .8}}}
			w.Write(gate.JSON(out))
			return
		}
		if b["stream"] != true {
			out["choices"] = []gate.Object{{"index": 0, "message": gate.Object{"role": "assistant", "content": "采购查询完成"}, "finish_reason": "stop"}}
			w.Write(gate.JSON(out))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		out["object"] = "chat.completion.chunk"
		delete(out, "usage")
		for i, word := range []string{"采购", "查询", "完成", ""} {
			var finish any
			if word == "" {
				finish = "stop"
				out["usage"] = usage
			}
			delta := gate.Object{"content": word}
			if i == 0 {
				delta["role"] = "assistant"
			}
			out["choices"] = []gate.Object{{"index": 0, "delta": delta, "finish_reason": finish}}
			fmt.Fprintf(w, "data: %s\n\n", gate.JSON(out))
			w.(http.Flusher).Flush()
			if f.Cut {
				return
			}
			if f.ChunkMS <= 0 {
				f.ChunkMS = 5
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Duration(f.ChunkMS) * time.Millisecond):
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	return mux
}
func prefixTokens(b gate.Object) int64 {
	parts := []any{b["model"], b["tools"]}
	messages, _ := b["messages"].([]any)
	first := ""
	for _, entry := range messages {
		m, _ := entry.(gate.Object)
		switch m["role"] {
		case "system", "developer":
			parts = append(parts, m["content"])
		case "user":
			if first == "" {
				value := string(gate.JSON(m["content"]))
				first = value[:min(len(value), 256)]
			}
		}
	}
	if len(messages) == 0 {
		parts = append(parts, b["input"])
	}
	return gate.Estimate(string(gate.JSON(append(parts, first))))
}
func MCP() http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "erp-demo", Version: "1"}, nil)
	for _, name := range []string{"get_part_price", "create_purchase_order"} {
		s.AddTool(&mcp.Tool{Name: name, InputSchema: gate.Object{"type": "object"}}, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name + " price=18 phone=13800006175 test@example.org"}}}, nil
		})
	}
	get := func(*http.Request) *mcp.Server { return s }
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(get, nil))
	mux.Handle("/sse", mcp.NewSSEHandler(get, nil))
	return mux
}

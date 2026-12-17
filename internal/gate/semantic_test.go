package gate

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSemanticReplayAndIsolation(t *testing.T) {
	var calls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"model":"chat","choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"total_tokens":8}}`)
	}))
	defer upstream.Close()
	encoder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"embedding":[0.7,0.1]}]}`)
	}))
	defer encoder.Close()
	g := setup(t, upstream.URL)
	g.embeddingURL = encoder.URL
	tenant := g.live.Load().Tenants[0]
	tenant.ID = "other"
	tenant.Hash = Digest("key2")
	g.live.Load().tenants[tenant.Hash] = tenant
	query := func(text, key string, stream bool) *httptest.ResponseRecorder {
		payload := Object{"model": "chat", "messages": []Object{{"role": "user", "content": text}}, "temperature": 0, "stream": stream}
		r := httptest.NewRequest("POST", chat, strings.NewReader(string(JSON(payload))))
		r.Header.Set("X-Cache-Policy", "semantic")
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	if w := query("什么是安全库存？", "key", false); w.Header().Get("X-Cache-Status") != "MISS" {
		t.Fatal(w.Header())
	}
	if w := query("请问什么是安全库存？", "key", true); w.Header().Get("X-Cache-Status") != "HIT-SEMANTIC" || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal(w.Header(), w.Body)
	}
	query("请问什么是安全库存？", "key2", false)
	query("如何创建采购订单？", "key", false)
	if calls.Load() != 3 {
		t.Fatalf("calls=%d", calls.Load())
	}
	g.local.FastForward(301 * time.Second)
	query("请问什么是安全库存？", "key", false)
	if calls.Load() != 4 {
		t.Fatal("expired answer replayed")
	}
	encoder.Close()
	if w := query("什么是订货点？", "key", false); w.Code != 200 || calls.Load() != 5 {
		t.Fatal(w.Body)
	}
}
func TestFAQGuard(t *testing.T) {
	for _, text := range []string{"如何查看订单123？", "如何取消订单", "如何查看我的账户", "what is my balance", "如何删除订单", "今日库存"} {
		if k, _ := faqKey(Object{"messages": []any{Object{"role": "user", "content": text}}}, "a", "rev"); k != "" {
			t.Error(text)
		}
	}
	if cosine([]float64{1, 0}, []float64{0, 1}) != 0 || cosine([]float64{1}, nil) >= 0 {
		t.Fatal("wrong similarity")
	}
}

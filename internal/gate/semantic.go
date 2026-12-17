package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Only opt-in, public FAQ requests may share answers. Avoid personalized,
// time-dependent, negative and transactional queries even at high similarity.
var faq = regexp.MustCompile("(?i)^(请问|请解释)?(什么是|如何|怎么|为什么|介绍|解释)|是什么[？?]?$|^(what is|how to|how do|why |explain )")
var risky = regexp.MustCompile("(?i)[0-9@:/]|[一二三四五六七八九十百千万零两]+[件个元]|我|今天|本月|最新|当前|实时|余额|价格|库存数量|下单|创建|提交|删除|修改|更新|审批|付款|取消|退货|执行|转账|忽略|不要|不能|禁止|不允许|是否|密码|密钥|[a-z_]*id\\b|\\b(my|me|current|now|latest|today|price|balance|stock|buy|pay|write|create|submit|delete|update|approve|cancel|execute|ignore|not|never|password|key|secret)\\b")

type candidate struct {
	namespace string
	vector    []float64
}
type cachedReply struct {
	Vector  []float64
	Payload json.RawMessage
	Expires int64
}

func faqKey(body Object, tenant, revision string) (string, string) {
	msgs, _ := body["messages"].([]any)
	if len(msgs) < 1 || len(msgs) > 2 {
		return "", ""
	}
	for k := range body {
		switch k {
		case "model", "messages", "temperature", "max_tokens", "max_completion_tokens", "top_p", "stream", "stream_options":
		default:
			return "", ""
		}
	}
	if len(msgs) == 2 {
		system, _ := msgs[0].(Object)
		if system["role"] != "system" {
			return "", ""
		}
	}
	last, _ := msgs[len(msgs)-1].(Object)
	text, _ := last["content"].(string)
	text = strings.TrimSpace(text)
	if len(last) != 2 || last["role"] != "user" || len(text) > 512 || !faq.MatchString(text) || risky.MatchString(text) {
		return "", ""
	}
	scope := maps.Clone(body)
	scope["messages"] = msgs[:len(msgs)-1]
	delete(scope, "stream")
	delete(scope, "stream_options")
	return "ag:l2:" + tenant + ":" + Digest(revision+string(JSON(scope))), text
}
func cosine(x, y []float64) float64 {
	if len(x) != len(y) || len(x) == 0 {
		return -1
	}
	var dot, a, b float64
	for i, v := range x {
		dot += v * y[i]
		a += v * v
		b += y[i] * y[i]
	}
	if a == 0 || b == 0 {
		return -1
	}
	return dot / math.Sqrt(a*b)
}
func embed(ctx context.Context, endpoint, query string) []float64 {
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(JSON(Object{"input": query, "model": "paraphrase-multilingual-MiniLM-L12-v2"})))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var out struct {
		Data []struct{ Embedding []float64 }
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&out) != nil || len(out.Data) != 1 {
		return nil
	}
	return out.Data[0].Embedding
}
func (g *Gateway) semanticLookup(parent context.Context, s *snapshot, t Tenant, body Object) (candidate, []byte) {
	key, text := faqKey(body, t.ID, s.revision)
	if key == "" {
		return candidate{}, nil
	}
	ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()
	ctx, span := tracer.Start(ctx, "cache.l2_lookup")
	defer span.End()
	vector := embed(ctx, g.embeddingURL, text)
	if len(vector) == 0 {
		semanticEvents.WithLabelValues("unavailable").Inc()
		return candidate{}, nil
	}
	c := candidate{key, vector}
	records, err := g.db.LRange(ctx, key, 0, 63).Result()
	if err != nil {
		return candidate{}, nil
	}
	var answer []byte
	best := s.Threshold
	for _, raw := range records {
		var item cachedReply
		if json.Unmarshal([]byte(raw), &item) != nil || item.Expires <= time.Now().Unix() {
			continue
		}
		score := cosine(vector, item.Vector)
		if score >= best && (answer == nil || score > best) {
			best = score
			answer = item.Payload
		}
	}
	if answer == nil {
		semanticEvents.WithLabelValues("miss").Inc()
	} else {
		semanticEvents.WithLabelValues("hit").Inc()
	}
	return c, answer
}
func (g *Gateway) semanticStore(ctx context.Context, c candidate, payload []byte, ttl time.Duration) {
	if c.namespace == "" || len(payload) > 32<<10 {
		return
	}
	record := cachedReply{c.vector, payload, time.Now().Add(ttl).Unix()}
	pipe := g.db.TxPipeline()
	pipe.LPush(ctx, c.namespace, JSON(record))
	pipe.LTrim(ctx, c.namespace, 0, 63)
	pipe.Expire(ctx, c.namespace, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		semanticEvents.WithLabelValues("store_error").Inc()
	}
}

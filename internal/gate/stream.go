package gate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go.opentelemetry.io/otel/propagation"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

var client = &http.Client{Transport: &http.Transport{MaxIdleConns: 2048, MaxIdleConnsPerHost: 512, IdleConnTimeout: 90 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func Estimate(s string) int64 {
	var units int64
	for _, c := range s {
		if c < 128 {
			units += 3
		} else {
			units += 8
		}
	}
	return (units + 11) / 12
}

func readBody(r *http.Request) ([]byte, error) {
	if r.ContentLength < 0 {
		return io.ReadAll(r.Body)
	}
	if r.ContentLength > 8<<20 {
		return nil, fmt.Errorf("body too large")
	}
	buf := make([]byte, r.ContentLength)
	_, err := io.ReadFull(r.Body, buf)
	return buf, err
}

type Usage struct {
	Prompt  int64 `json:"prompt_tokens"`
	Output  int64 `json:"completion_tokens"`
	Total   int64 `json:"total_tokens"`
	Details struct {
		Cached int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}
type piece struct {
	ID, Model string
	Created   int64
	Usage     Usage
	Choices   []struct {
		Delta   Object
		Message Object
		Finish  string `json:"finish_reason"`
	}
}
type transfer struct {
	usage        Usage
	answer       strings.Builder
	stop, unsafe bool
	id, model    string
	created      int64
}

func (x *transfer) add(b []byte) bool {
	var p piece
	if json.Unmarshal(b, &p) != nil {
		return false
	}
	if p.Usage.Total > 0 {
		x.usage = p.Usage
	}
	if len(p.Choices) == 0 {
		return true
	}
	x.id = p.ID
	x.model = p.Model
	x.created = p.Created
	c := p.Choices[0]
	delta := c.Delta
	if delta == nil {
		delta = c.Message
	}
	if len(p.Choices) > 1 {
		x.unsafe = true
	}
	for k, v := range delta {
		if v == nil || k == "role" {
			continue
		}
		if k == "content" {
			if str, ok := v.(string); ok {
				x.answer.WriteString(str)
				continue
			}
		}
		x.unsafe = true
		x.answer.Write(JSON(v))
	}
	if c.Finish != "" {
		x.stop = c.Finish == "stop"
	}
	return true
}
func (x *transfer) completion() []byte {
	return JSON(Object{"id": x.id, "object": "chat.completion", "created": x.created, "model": x.model, "choices": []Object{{"index": 0, "message": Object{"role": "assistant", "content": x.answer.String()}, "finish_reason": "stop"}}, "usage": x.usage})
}
func frame(w http.ResponseWriter, b []byte) error {
	if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}
func replay(w http.ResponseWriter, data []byte, stream, include bool) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
		return
	}
	var x transfer
	x.add(data)
	w.Header().Set("Content-Type", "text/event-stream")
	runes := []rune(x.answer.String())
	sendChunk := func(delta Object, finish any) error {
		return frame(w, JSON(Object{"id": x.id, "model": x.model, "created": x.created, "object": "chat.completion.chunk", "choices": []Object{{"index": 0, "delta": delta, "finish_reason": finish}}}))
	}
	sendChunk(Object{"role": "assistant"}, nil)
	for len(runes) > 0 {
		n := min(16, len(runes))
		if sendChunk(Object{"content": string(runes[:n])}, nil) != nil {
			return
		}
		runes = runes[n:]
	}
	sendChunk(Object{}, "stop")
	if include {
		frame(w, JSON(Object{"id": x.id, "model": x.model, "created": x.created, "object": "chat.completion.chunk", "choices": []any{}, "usage": x.usage}))
	}
	frame(w, []byte("[DONE]"))
}
func nextData(scan *bufio.Scanner) ([]byte, error) {
	for scan.Scan() {
		line := scan.Bytes()
		if b, ok := bytes.CutPrefix(line, []byte("data:")); ok && len(bytes.TrimSpace(b)) > 0 {
			return bytes.TrimSpace(b), nil
		}
	}
	return nil, io.ErrUnexpectedEOF
}

type response struct {
	res    *http.Response
	scan   *bufio.Scanner
	first  []byte
	cancel context.CancelFunc
}

func (a *response) close() {
	a.cancel()
	if a.res != nil {
		a.res.Body.Close()
	}
}
func attempt(ctx context.Context, n *node, r *http.Request, body []byte, stream bool, timeout int) (*response, error) {
	ctx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(time.Duration(timeout)*time.Millisecond, cancel)
	defer timer.Stop()
	a := &response{cancel: cancel}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(n.URL, "/")+strings.TrimPrefix(r.URL.Path, "/v1"), bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if n.KeyEnv != "" {
		req.Header.Set("Authorization", "Bearer "+os.Getenv(n.KeyEnv))
	}
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(req.Header))
	a.res, err = client.Do(req)
	if err != nil {
		a.close()
		return nil, err
	}
	code := a.res.StatusCode
	if code == 429 || code >= 500 {
		a.close()
		return nil, fmt.Errorf("http_%d", code)
	}
	if code != 200 {
		return a, nil
	}
	if stream {
		a.scan = bufio.NewScanner(a.res.Body)
		a.scan.Buffer(make([]byte, 4096), 8<<20)
		a.first, err = nextData(a.scan)
	} else {
		a.first, err = io.ReadAll(io.LimitReader(a.res.Body, 32<<20))
	}
	if err != nil || !json.Valid(a.first) || !utf8.Valid(a.first) {
		a.close()
		return nil, fmt.Errorf("invalid prelude")
	}
	var e struct{ Error json.RawMessage }
	if json.Unmarshal(a.first, &e) != nil || len(e.Error) > 0 && string(e.Error) != "null" {
		a.close()
		return nil, fmt.Errorf("upstream error")
	}
	return a, nil
}
func (a *response) relay(w http.ResponseWriter, x *transfer) bool {
	if a.scan == nil {
		w.Header().Set("Content-Type", "application/json")
		x.add(a.first)
		_, err := w.Write(a.first)
		return err == nil
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	for b := a.first; ; {
		if string(b) == "[DONE]" {
			return frame(w, b) == nil
		}
		if !x.add(b) || x.answer.Len() > 32<<20 {
			break
		}
		if frame(w, b) != nil {
			return false
		}
		var err error
		b, err = nextData(a.scan)
		if err != nil {
			break
		}
	}
	frame(w, []byte(`{"error":{"message":"upstream interrupted","code":"stream_interrupted"}}`))
	return false
}

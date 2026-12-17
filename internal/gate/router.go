package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/cespare/xxhash/v2"
	"math"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type Object = map[string]any

func JSON(v any) []byte      { b, _ := json.Marshal(v); return b }
func Digest(s string) string { d := sha256.Sum256([]byte(s)); return hex.EncodeToString(d[:]) }
func hash(s string) uint64   { return xxhash.Sum64String(s) }
func Prefix(body Object) string {
	anchor := xxhash.New()
	anchor.Write(JSON(body["model"]))
	anchor.Write(JSON(body["tools"]))
	messages, _ := body["messages"].([]any)
	var first string
	for _, v := range messages {
		m, _ := v.(Object)
		switch m["role"] {
		case "system", "developer":
			if value, ok := m["content"].(string); ok {
				anchor.WriteString(Digest(value))
			} else {
				anchor.Write(JSON(m["content"]))
			}
		case "user":
			if first == "" {
				s := string(JSON(m["content"]))
				first = s[:min(len(s), 256)]
			}
		}
	}
	if len(messages) == 0 {
		anchor.Write(JSON(body["input"]))
	}
	anchor.WriteString(first)
	return string(anchor.Sum(nil))
}

type Endpoint struct {
	URL, KeyEnv, Model, Health string
	Price                      int64
}
type node struct {
	Endpoint
	name             string
	active           atomic.Int64
	mu               sync.Mutex
	failures, probes int
	until            time.Time
	testing          bool
}

func (n *node) available(claim bool) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.until.IsZero() {
		return true
	}
	if time.Now().Before(n.until) || n.testing {
		return false
	}
	if claim {
		n.testing = true
	}
	return true
}
func (n *node) release() {
	n.mu.Lock()
	n.testing = false
	n.mu.Unlock()
}
func (n *node) report(ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.testing = false
	if ok {
		n.failures = 0
		if !n.until.IsZero() {
			n.probes++
			if n.probes >= 2 {
				n.until = time.Time{}
				n.probes = 0
			}
		}
		return
	}
	n.failures++
	if n.failures >= 3 || !n.until.IsZero() {
		n.until = time.Now().Add(15 * time.Second)
		n.probes = 0
	}
}
func (n *node) probe(ctx context.Context) {
	if n.Health == "" || !n.available(true) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", n.Health, nil)
	if err != nil {
		n.release()
		return
	}
	res, err := client.Do(req)
	if err == nil {
		res.Body.Close()
	}
	n.report(err == nil && res.StatusCode < 400)
}

type slot struct {
	pos uint64
	n   *node
}
type pool struct {
	nodes   []*node
	ring    []slot
	counter atomic.Uint64
}

func makePool(ids []string, nodes map[string]*node) (*pool, error) {
	p := new(pool)
	if len(ids) == 0 {
		return nil, fmt.Errorf("empty tier")
	}
	for _, id := range ids {
		n := nodes[id]
		if n == nil {
			return nil, fmt.Errorf("unknown node %s", id)
		}
		p.nodes = append(p.nodes, n)
		for i := 0; i < 150; i++ {
			p.ring = append(p.ring, slot{hash(fmt.Sprintf("%s#%d", id, i)), n})
		}
	}
	sort.Slice(p.ring, func(i, j int) bool { return p.ring[i].pos < p.ring[j].pos })
	return p, nil
}
func (p *pool) pick(strategy, key string, skip map[*node]bool, factor float64) *node {
	var best *node
	var total, count int64
	for _, n := range p.nodes {
		if skip[n] || !n.available(false) {
			continue
		}
		count++
		total += n.active.Load()
		if best == nil || n.active.Load() < best.active.Load() {
			best = n
		}
	}
	if best == nil {
		return nil
	}
	claim := func(n *node) bool { return !skip[n] && n.available(true) }
	switch strategy {
	case "round_robin":
		start := int(p.counter.Add(1) - 1)
		for i := range p.nodes {
			n := p.nodes[(start+i)%len(p.nodes)]
			if claim(n) {
				return n
			}
		}
	case "prefix_hash":
		limit := max(int64(3), int64(math.Ceil(float64(total+1)/float64(count)*factor)))
		k := hash(key)
		start := sort.Search(len(p.ring), func(i int) bool { return p.ring[i].pos >= k })
		for i := range p.ring {
			n := p.ring[(start+i)%len(p.ring)].n
			if n.active.Load() < limit && claim(n) {
				return n
			}
		}
	}
	if claim(best) {
		return best
	}
	return nil
}

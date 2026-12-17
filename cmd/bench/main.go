// Bench starts an isolated four-node HTTP cluster. No production config is modified.
package main

import (
	"agentgate/internal/gate"
	"agentgate/internal/mock"
	"bytes"
	"flag"
	"fmt"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type sample struct {
	phases                 [3]int
	latency, overhead      float64
	hit, success, switched bool
	node                   string
}

func request(url string, messages []gate.Object, stream bool) sample {
	data := gate.JSON(gate.Object{"model": "chat", "messages": messages, "stream": stream, "max_tokens": 32})
	req, _ := http.NewRequest("POST", url+"/v1/chat/completions", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer demo-reader")
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return sample{}
	}
	defer resp.Body.Close()
	first := make([]byte, 1)
	if _, err = io.ReadFull(resp.Body, first); err != nil {
		return sample{}
	}
	elapsed := time.Since(start)
	tail, e := io.ReadAll(resp.Body)
	h := resp.Header
	us, _ := strconv.Atoi(h.Get("X-Gateway-Us"))
	marker := "[DONE]"
	if !stream {
		marker = "chat.completion"
	}
	var phases [3]int
	for i, key := range []string{"X-Prepare-Us", "X-Quota-Us", "X-Route-Us"} {
		phases[i], _ = strconv.Atoi(h.Get(key))
	}
	return sample{
		phases:  phases,
		latency: float64(elapsed.Microseconds()) / 1000, overhead: float64(us) / 1000,
		hit: h.Get("X-Prefix-Cache") == "HIT", node: h.Get("X-Upstream"),
		success:  e == nil && resp.StatusCode == 200 && bytes.Contains(tail, []byte(marker)),
		switched: h.Get("X-Fallback-Count") != "0",
	}
}
func main() {
	mode := flag.String("mode", "ab", "ab, fault, load (burst), steady (paced SSE) or json")
	sessions := flag.Int("sessions", 60, "independent conversations")
	turns := flag.Int("turns", 8, "turns per conversation")
	concurrency := flag.Int("c", 20, "maximum concurrent requests")
	flag.Parse()
	if *concurrency < 1 || *sessions < 1 || *turns < 1 {
		log.Fatal("positive counts required")
	}
	if *mode == "load" || *mode == "steady" {
		*sessions = *concurrency
		*turns = 1
	}
	for _, strategy := range []string{"round_robin", "prefix_hash"} {
		if *mode != "ab" && strategy == "round_robin" {
			continue
		}
		run(strategy, *mode, *sessions, *turns, *concurrency)
	}
}
func run(strategy, mode string, n, turns, limit int) {
	var c gate.Config
	data, e := os.ReadFile("config.yaml")
	if e != nil {
		log.Fatal(e)
	}
	if e = yaml.Unmarshal(data, &c); e != nil {
		log.Fatal(e)
	}
	c.Tenants[0].ID = uuid.NewString()
	c.Strategy = strategy
	for id := range c.Nodes {
		srv := httptest.NewServer(mock.LLM())
		defer srv.Close()
		c.Nodes[id] = gate.Endpoint{URL: srv.URL + "/v1"}
		fault := mock.Fault{Seconds: 300}
		if mode == "fault" && id == "n1" {
			fault.Code = 503
		}
		if mode == "fault" && id == "n2" {
			fault.Code = 429
		}
		if mode == "load" || mode == "steady" {
			fault.ChunkMS = 500
			if mode == "steady" {
				fault.ChunkMS = 1500
			}
		}
		res, e := http.Post(srv.URL+"/_mock/fault", "application/json", bytes.NewReader(gate.JSON(fault)))
		if e != nil {
			log.Fatal(e)
		}
		res.Body.Close()
	}
	config, _ := yaml.Marshal(c)
	g, e := gate.New(config, "", os.Getenv("REDIS_ADDR"), "")
	if e != nil {
		log.Fatal(e)
	}
	defer g.Close()
	gw := httptest.NewServer(g)
	defer gw.Close()
	results := make(chan sample, n*turns)
	sem := make(chan struct{}, limit)
	rng := rand.New(rand.NewSource(42))
	conversations := make([][]gate.Object, n)
	for i := range conversations {
		conversations[i] = []gate.Object{{"role": "system", "content": strings.Repeat("procurement ", 1200)}, {"role": "user", "content": fmt.Sprintf("compare supplier %d", i)}}
	}
	for turn := 0; turn < turns; turn++ {
		var wg sync.WaitGroup
		for _, i := range rng.Perm(n) {
			if mode == "steady" {
				time.Sleep(3 * time.Millisecond)
			}
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				results <- request(gw.URL, conversations[i], mode != "json")
				conversations[i] = append(conversations[i], gate.Object{"role": "assistant", "content": "采购查询完成"}, gate.Object{"role": "user", "content": fmt.Sprint("quantity ", turn)})
			}()
		}
		wg.Wait()
	}
	close(results)
	var hits, success, fallback int
	var total float64
	var timings, switched []float64
	var phases [3][]int
	nodes := map[string]int{}
	for r := range results {
		if !r.success {
			continue
		}
		success++
		for i, us := range r.phases {
			phases[i] = append(phases[i], us)
		}
		nodes[r.node]++
		if r.hit {
			hits++
		}
		if r.switched {
			fallback++
			switched = append(switched, r.overhead)
		}
		total += r.latency
		timings = append(timings, r.overhead)
	}
	if success == 0 {
		log.Fatal("no successful requests")
	}
	sort.Float64s(timings)
	sort.Float64s(switched)
	report := gate.Object{"mode": mode, "strategy": strategy, "requests": turns * n, "success": success, "nodes": nodes, "hits": hits, "ttft_mean_ms": total / float64(success), "gateway_p99_ms": timings[(success*99-1)/100], "fallback": fallback}
	if fallback > 0 {
		report["fallback_gateway_max_ms"] = switched[fallback-1]
	}
	report["peak_streams"] = g.PeakStreams()
	for i, key := range []string{"prepare", "quota", "route"} {
		sort.Ints(phases[i])
		report[key+"_p99_us"] = phases[i][(success*99-1)/100]
	}
	report["hit_percent"] = 100 * float64(hits) / float64(success)
	fmt.Println(string(gate.JSON(report)))
	if success != n*turns {
		os.Exit(1)
	}
}

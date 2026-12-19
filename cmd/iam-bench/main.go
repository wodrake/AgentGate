// Compare two compiled gateways against a disposable PostgreSQL database.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const base = "http://127.0.0.1:18761"

var admin = rand.Text()
var client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 200, MaxIdleConns: 200}}
var sessions []string

func post(path, auth, user string, data any) map[string]any {
	b, _ := json.Marshal(data)
	r, _ := http.NewRequest("POST", base+path, bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+auth)
	r.Header.Set("X-ERP-User", user)
	res, err := client.Do(r)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	var out map[string]any
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&out) != nil {
		panic(path + " " + res.Status)
	}
	return out
}
func setup() {
	id := rand.Text()
	m := func(v map[string]any) map[string]any { return post("/admin/identity", admin, "", v) }
	m(map[string]any{"action": "role", "id": id, "tenant": "bench", "tools": []string{"part_search", "inventory_warning", "supplier_page", "part_page"}})
	for i := range 64 {
		u := fmt.Sprint(id, i)
		m(map[string]any{"action": "create", "id": u, "name": "bench", "role": id})
		s := m(map[string]any{"action": "issue", "id": u, "days": 1})["secret"].(string)
		sessions = append(sessions, post("/identity/login", s, u, nil)["session"].(string))
	}
}
func resolutions() int {
	resp, err := client.Get(base + "/metrics")
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		panic(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, `agentgate_iam_resolution_total{source="redis"} `); ok {
			f, e := strconv.ParseFloat(v, 64)
			if e != nil {
				panic(e)
			}
			return int(f)
		}
	}
	return 0
}
func run(label, path string, c, n int, report bool) {
	var failures atomic.Int64
	var wg sync.WaitGroup
	durations := make([]int64, n)
	hits := 0
	if report {
		hits = resolutions()
	}
	start := time.Now()
	for worker := range c {
		wg.Go(func() {
			for i := worker; i < n; i += c {
				var r *http.Request
				if path == "/mcp" {
					r, _ = http.NewRequest("POST", base+path, bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
				} else {
					r, _ = http.NewRequest("GET", base+path, nil)
				}
				r.Header.Set("Authorization", "Bearer "+sessions[i%len(sessions)])
				t := time.Now()
				resp, err := client.Do(r)
				if err == nil {
					var b []byte
					b, err = io.ReadAll(resp.Body)
					resp.Body.Close()
					if resp.StatusCode != 200 || bytes.Contains(b, []byte(`"error"`)) {
						err = io.ErrUnexpectedEOF
					}
				}
				durations[i] = time.Since(t).Microseconds()
				if err != nil {
					failures.Add(1)
				}
			}
		})
	}
	wg.Wait()
	elapsed := time.Since(start)
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	if report {
		json.NewEncoder(os.Stdout).Encode(map[string]any{"redis_hits": resolutions() - hits, "build": label, "path": path, "c": c, "n": n, "errors": failures.Load(), "rps": int(float64(n) / elapsed.Seconds()), "p50_us": durations[n/2-1], "p95_us": durations[n*95/100-1], "p99_us": durations[n*99/100-1]})
	}
	if failures.Load() != 0 {
		panic("invalid responses")
	}
}
func trial(label, bin, config string) {
	cmd := exec.Command(bin, "-listen", "127.0.0.1:18761", "-config", config)
	cmd.Env = append(os.Environ(), "AG_ADMIN="+admin, "AG_IAM_CACHE=1", "GOMAXPROCS=8")
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	defer func() { client.CloseIdleConnections(); cmd.Process.Signal(os.Interrupt); cmd.Wait() }()
	for i := 0; ; i++ {
		if i > 100 {
			panic("startup")
		}
		time.Sleep(50 * time.Millisecond)
		resp, err := client.Get(base + "/health")
		if err == nil {
			resp.Body.Close()
			break
		}
	}
	if sessions == nil {
		setup()
	}
	for _, path := range []string{"/identity/me", "/mcp"} {
		for _, c := range []int{16, 96} {
			run(label, path, c, 2048, false)
			run(label, path, c, 20000, true)
		}
	}
}
func main() {
	if len(os.Args) != 3 || os.Getenv("IAM_BENCH_DISPOSABLE") != "yes" || os.Getenv("DATABASE_URL") == "" || os.Getenv("REDIS_ADDR") == "" {
		panic("set IAM_BENCH_DISPOSABLE=yes, DATABASE_URL, REDIS_ADDR; pass old and new gateway binaries")
	}
	f, err := os.CreateTemp("", "iambench")
	if err != nil {
		panic(err)
	}
	defer os.Remove(f.Name())
	fmt.Fprint(f, `{"strategy":"prefix_hash","flat":true,"tenants":[{"id":"bench","hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","models":["*"],"allow":["*"],"rpm":120,"tpm":10000,"sse":2,"cost":10000,"budget":3000}],"nodes":{"n":{"url":"http://127.0.0.1:1"}},"routes":{"chat":[["n"]]}}`)
	f.Close()
	for _, k := range []int{1, 2, 2, 1, 1, 2} {
		trial([]string{"", "before", "after"}[k], os.Args[k], f.Name())
	}
}

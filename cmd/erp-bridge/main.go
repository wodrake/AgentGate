// Run beside a legacy ERP client in its network namespace.
package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"time"
)

func main() {
	key := os.Getenv("AG_ERP_KEY")
	upstream, err := url.Parse(os.Getenv("AG_URL"))
	if key == "" || err != nil || upstream.Host == "" {
		log.Fatal("set AG_URL and AG_ERP_KEY")
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.FlushInterval = -1
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1:19001" || r.Header.Get("Origin") != "" || !(r.Method == "GET" && r.URL.Path == "/mcp/sse" || r.Method == "POST" && r.URL.Path == "/mcp/messages") {
			http.NotFound(w, r)
			return
		}
		r.Header.Set("Authorization", "Bearer "+key)
		proxy.ServeHTTP(w, r)
	})
	srv := http.Server{Addr: "127.0.0.1:19001", Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

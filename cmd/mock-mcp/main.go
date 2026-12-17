package main

import (
	"agentgate/internal/mock"
	"flag"
	"log"
	"net/http"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:9002", "listen address")
	flag.Parse()
	log.Fatal(http.ListenAndServe(*addr, mock.MCP()))
}

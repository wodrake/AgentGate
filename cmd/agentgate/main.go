package main

import (
	"agentgate/internal/gate"
	"context"
	"flag"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	file := flag.String("config", "config.yaml", "bootstrap YAML")
	addr := flag.String("listen", "127.0.0.1:8080", "listen address")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var opts []sdk.TracerProviderOption
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		exporter, e := otlptracehttp.New(ctx)
		if e != nil {
			log.Fatal(e)
		}
		opts = append(opts, sdk.WithBatcher(exporter))
	}
	tp := sdk.NewTracerProvider(opts...)
	otel.SetTracerProvider(tp)
	defer tp.Shutdown(context.Background())
	data, e := os.ReadFile(*file)
	if e != nil {
		log.Fatal(e)
	}
	g, e := gate.New(data, os.Getenv("AG_ADMIN"), os.Getenv("REDIS_ADDR"), os.Getenv("DATABASE_URL"))
	if e != nil {
		log.Fatal(e)
	}
	defer g.Close()
	srv := &http.Server{Addr: *addr, Handler: g, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	shutdownDone := make(chan struct{})
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		close(shutdownDone)
	}()
	log.Println("AgentGate", *addr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
	<-shutdownDone
}

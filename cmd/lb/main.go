// Command lb is the load balancer binary.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os/signal"
	"syscall"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

func main() {
	cfgPath := flag.String("config", "lb.yaml", "path to YAML config")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("lb: %v", err)
	}

	tr := proxy.NewTransport(cfg.Proxy)
	snap, err := proxy.NewSnapshot(cfg.Backends, tr, cfg.Debug)
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	handler := proxy.NewHandler(pool.New(snap), &proxy.RoundRobin{})

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatalf("lb: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("lb listening on %s with %d backends (debug=%v)", ln.Addr(), len(cfg.Backends), cfg.Debug)
	if err := proxy.Serve(ctx, ln, handler, cfg.Proxy.ShutdownTimeout); err != nil {
		log.Fatalf("lb: %v", err)
	}
	tr.CloseIdleConnections()
	log.Print("lb: shut down cleanly")
}

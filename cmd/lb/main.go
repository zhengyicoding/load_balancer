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
	"github.com/zhengyicoding/load_balancer/internal/metrics"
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
	snap, err := proxy.NewSnapshot(cfg.Backends, tr, cfg.Debug, cfg.Routing.VNodes)
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	var sel proxy.Selector = proxy.HashRing{}
	if cfg.Routing.Selector == config.SelectorRoundRobin {
		sel = &proxy.RoundRobin{}
	}
	handler := proxy.NewHandler(pool.New(snap), sel, cfg.Session)

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		log.Fatalf("lb: %v", err)
	}

	mln, err := net.Listen("tcp", cfg.MetricsListen)
	if err != nil {
		log.Fatalf("lb: metrics: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Metrics run on their own listener and mux, off the request path. If either
	// server fails, cancel the other so the process exits instead of half-running.
	merr := make(chan error, 1)
	go func() {
		err := proxy.Serve(ctx, mln, metrics.Mux(), cfg.Proxy.ShutdownTimeout)
		cancel()
		merr <- err
	}()

	log.Printf("lb listening on %s (metrics on %s) with %d backends (selector=%s vnodes=%d debug=%v)",
		ln.Addr(), mln.Addr(), len(cfg.Backends), cfg.Routing.Selector, cfg.Routing.VNodes, cfg.Debug)
	err = proxy.Serve(ctx, ln, handler, cfg.Proxy.ShutdownTimeout)
	cancel()
	if me := <-merr; err == nil {
		err = me
	}
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	tr.CloseIdleConnections()
	log.Print("lb: shut down cleanly")
}

// Command lb is the load balancer binary.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os/signal"
	"syscall"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/health"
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

	reg := metrics.NewRegistry()
	m := metrics.New(reg)

	tr := proxy.NewTransport(cfg.Proxy)
	// The checker needs the pool and the snapshot's handlers need the checker's
	// ReportFailure, so the report func forwards to it once it exists. It is
	// set before the listener opens, so no request ever sees it nil.
	var checker *health.Checker
	snap, err := proxy.NewSnapshot(cfg.Backends, tr, proxy.Options{
		Debug:   cfg.Debug,
		VNodes:  cfg.Routing.VNodes,
		Report:  func(id string) { checker.ReportFailure(id) },
		Metrics: m,
	})
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	p := pool.New(snap)
	checker = health.New(p, cfg.Health)
	m.InitStates(snap)
	checker.OnTransition = m.Transition
	m.RegisterDropped(checker.Dropped)

	var sel proxy.Selector = proxy.HashRing{}
	if cfg.Routing.Selector == config.SelectorRoundRobin {
		sel = &proxy.RoundRobin{}
	}
	handler := proxy.NewHandler(p, sel, cfg.Session, cfg.Retry, m)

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

	// The checker is the only writer of health state and snapshots.
	hdone := make(chan struct{})
	go func() { checker.Run(ctx); close(hdone) }()

	// Metrics and the health status endpoint share the metrics listener, which
	// compose publishes on 127.0.0.1 only.
	mmux := http.NewServeMux()
	mmux.Handle("/metrics", metrics.Handler(reg))
	mmux.Handle("/debug/backends", health.StatusHandler(p))

	// Metrics run on their own listener and mux, off the request path. If either
	// server fails, cancel the other so the process exits instead of half-running.
	merr := make(chan error, 1)
	go func() {
		err := proxy.Serve(ctx, mln, mmux, cfg.Proxy.ShutdownTimeout)
		cancel()
		merr <- err
	}()

	log.Printf("lb listening on %s (metrics on %s) with %d backends (selector=%s vnodes=%d debug=%v probe=%s/%s retry=%v)",
		ln.Addr(), mln.Addr(), len(cfg.Backends), cfg.Routing.Selector, cfg.Routing.VNodes, cfg.Debug,
		cfg.Health.Interval, cfg.Health.Timeout, cfg.Retry.Enabled)
	err = proxy.Serve(ctx, ln, handler, cfg.Proxy.ShutdownTimeout)
	cancel()
	if me := <-merr; err == nil {
		err = me
	}
	<-hdone
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	tr.CloseIdleConnections()
	log.Print("lb: shut down cleanly")
}

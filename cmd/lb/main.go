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
	opts := proxy.Options{
		Debug:   cfg.Debug,
		VNodes:  cfg.Routing.VNodes,
		Report:  func(id string) { checker.ReportFailure(id) },
		Metrics: m,
	}
	// build is the only way snapshots with new membership are made: at
	// startup here, and afterwards by the checker for discovery updates.
	build := func(bs []config.Backend) (*pool.Snapshot, error) { return proxy.NewSnapshot(bs, tr, opts) }
	// Static: the file's backends, all UP. EC2: empty until the first sweep.
	snap, err := build(cfg.Backends)
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	p := pool.New(snap)
	checker = health.New(p, cfg.Health)
	m.InitStates(snap)
	m.SetBackendCount(len(snap.Backends))
	checker.OnTransition = m.Transition
	checker.Build = build
	checker.OnAdd = m.SetState
	checker.OnRemove = m.ForgetBackend
	checker.OnMembership = m.MembershipChanged
	checker.OnRejected = func(error) { m.DiscoveryError(cfg.Discovery.Provider, metrics.ReasonBuild) }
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

	// Discovery only produces membership lists and sends them to the checker.
	runDiscovery, err := newDiscovery(ctx, *cfgPath, cfg, checker, m)
	if err != nil {
		log.Fatalf("lb: discovery: %v", err)
	}
	ddone := make(chan struct{})
	go func() { runDiscovery(ctx); close(ddone) }()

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

	log.Printf("lb listening on %s (metrics on %s) with %d backends (selector=%s vnodes=%d debug=%v probe=%s/%s retry=%v discovery=%s/%s)",
		ln.Addr(), mln.Addr(), len(cfg.Backends), cfg.Routing.Selector, cfg.Routing.VNodes, cfg.Debug,
		cfg.Health.Interval, cfg.Health.Timeout, cfg.Retry.Enabled, cfg.Discovery.Provider, cfg.Discovery.Interval)
	err = proxy.Serve(ctx, ln, handler, cfg.Proxy.ShutdownTimeout)
	cancel()
	if me := <-merr; err == nil {
		err = me
	}
	<-ddone
	<-hdone
	if err != nil {
		log.Fatalf("lb: %v", err)
	}
	tr.CloseIdleConnections()
	log.Print("lb: shut down cleanly")
}

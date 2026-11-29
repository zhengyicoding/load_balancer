package main

import (
	"net/http"
	"net/http/pprof"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/health"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// newMetricsMux is the handler of the metrics listener: /metrics, the health
// status endpoint and, if withPProf, net/http/pprof under /debug/pprof/.
//
// This listener is the operator port. Compose publishes it on host 127.0.0.1
// only, and in AWS its security group admits only the operator's IP. It can't be
// bound to loopback inside the container because Prometheus scrapes it over the
// compose network. pprof lives here, never on the proxy listener.
//
// Importing net/http/pprof also registers its handlers on http.DefaultServeMux.
// Nothing in this binary serves DefaultServeMux, so they are reachable only
// through the explicit routes below.
func newMetricsMux(reg *prometheus.Registry, p *pool.Pool, withPProf bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler(reg))
	mux.Handle("/debug/backends", health.StatusHandler(p))
	if withPProf {
		// Index also serves the named profiles (heap, goroutine, allocs, ...)
		// under /debug/pprof/<name>.
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	return mux
}

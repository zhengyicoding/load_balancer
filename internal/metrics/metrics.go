// Package metrics exposes Prometheus metrics. LB-specific collectors arrive in M5;
// until then only the default registry's Go runtime and process metrics are served.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Handler serves the default Prometheus registry at any path.
func Handler() http.Handler {
	return promhttp.Handler()
}

// Mux returns a handler that serves Handler() at /metrics only.
func Mux() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", Handler())
	return mux
}

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

func TestNewMetricsMux(t *testing.T) {
	snap, err := proxy.NewSnapshot([]config.Backend{{ID: "a", Addr: "a.test:9000"}}, http.DefaultTransport, proxy.Options{VNodes: config.DefaultVNodes})
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(snap)

	tests := []struct {
		name  string
		pprof bool
		path  string
		want  int
	}{
		{"metrics, pprof off", false, "/metrics", http.StatusOK},
		{"backends, pprof off", false, "/debug/backends", http.StatusOK},
		{"pprof index off", false, "/debug/pprof/", http.StatusNotFound},
		{"pprof cmdline off", false, "/debug/pprof/cmdline", http.StatusNotFound},
		{"pprof profile off", false, "/debug/pprof/profile", http.StatusNotFound},
		{"metrics, pprof on", true, "/metrics", http.StatusOK},
		{"backends, pprof on", true, "/debug/backends", http.StatusOK},
		{"pprof index on", true, "/debug/pprof/", http.StatusOK},
		{"pprof named profile on", true, "/debug/pprof/goroutine?debug=1", http.StatusOK},
		{"pprof cmdline on", true, "/debug/pprof/cmdline", http.StatusOK},
		{"pprof symbol on", true, "/debug/pprof/symbol", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := newMetricsMux(metrics.NewRegistry(), p, tt.pprof)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if w.Code != tt.want {
				t.Errorf("GET %s: code %d, want %d", tt.path, w.Code, tt.want)
			}
		})
	}
}

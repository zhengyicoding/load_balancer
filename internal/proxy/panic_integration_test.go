package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/health"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// TestPanicIntegration: 5 backends, a real checker with probes and panic
// threshold 0.5.
//  1. One backend dies (the M4 single kill). 4 of 5 routable: no panic, and
//     its keys move to the next routable backend.
//  2. Three more backends fail their health checks but keep serving (the M8
//     overload cascade: probes fail, the backends are fine). 1 of 5
//     routable: panic. Every key is served, by its own ring owner if that is
//     alive, and the dead backend's keys by the retry on the routable one.
func TestPanicIntegration(t *testing.T) {
	const n, nKeys = 5, 200
	var sick [n]atomic.Bool
	servers := make([]*httptest.Server, n)
	var backends []config.Backend
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("b%d", i)
		i := i
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/healthz" && sick[i].Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id": id})
		}))
		t.Cleanup(srv.Close)
		servers[i] = srv
		backends = append(backends, config.Backend{ID: id, Addr: addr(srv)})
	}

	cfg := config.Default()
	reg := prometheus.NewRegistry()
	m := metrics.New(reg)
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	var checker *health.Checker
	snap, err := proxy.NewSnapshot(backends, tr, proxy.Options{
		VNodes:         cfg.Routing.VNodes,
		Report:         func(id string) { checker.ReportFailure(id) },
		Metrics:        m,
		PanicThreshold: 0.5,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(snap)
	checker = health.New(p, config.Health{Interval: 50 * time.Millisecond, Timeout: 40 * time.Millisecond, Jitter: 0.1, Path: "/healthz", PanicThreshold: 0.5})
	checker.OnPanic = m.Panic
	ctx, cancel := context.WithCancel(context.Background())
	hdone := make(chan struct{})
	go func() { checker.Run(ctx); close(hdone) }()
	t.Cleanup(func() { cancel(); <-hdone })
	lb := httptest.NewServer(proxy.NewHandler(p, proxy.HashRing{}, cfg.Session, cfg.Retry, m))
	t.Cleanup(lb.Close)

	ownerAllUp := map[string]string{}
	for k := 0; k < nKeys; k++ {
		key := fmt.Sprintf("s%03d", k)
		b, _, _ := (proxy.HashRing{}).Select(snap, key)
		ownerAllUp[key] = b.ID
	}
	get := func(key string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, lb.URL+"/", nil)
		req.Header.Set("X-Session-Id", key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("key %s: %v", key, err)
		}
		defer resp.Body.Close()
		var e struct{ ID string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return resp.StatusCode, e.ID
	}
	waitFor := func(what string, cond func(*pool.Snapshot) bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond(p.Load()) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	state := func(s *pool.Snapshot, id string) pool.State {
		for i, b := range s.Backends {
			if b.ID == id {
				return s.Health[i]
			}
		}
		t.Fatalf("no backend %s", id)
		return 0
	}

	// 1. Single kill.
	servers[0].Close()
	waitFor("b0 DOWN", func(s *pool.Snapshot) bool { return state(s, "b0") == pool.Down })
	if s := p.Load(); s.Panic() {
		t.Fatal("single kill of 5 entered panic")
	}
	after := p.Load()
	for key, own := range ownerAllUp {
		code, id := get(key)
		want := own
		if own == "b0" {
			b, _, _ := (proxy.HashRing{}).Select(after, key)
			want = b.ID
		}
		if code != http.StatusOK || id != want {
			t.Fatalf("after single kill, key %s (owner %s): %d from %q, want 200 from %s", key, own, code, id, want)
		}
	}
	if v := metricstest.Value(t, reg, "lb_panic_entries_total"); v != 0 {
		t.Fatalf("lb_panic_entries_total = %v after a single kill, want 0", v)
	}

	// 2. Probes of b1..b3 fail; the backends still serve.
	for i := 1; i <= 3; i++ {
		sick[i].Store(true)
	}
	waitFor("panic with b1..b3 DOWN", func(s *pool.Snapshot) bool {
		return s.Panic() && state(s, "b1") == pool.Down && state(s, "b2") == pool.Down && state(s, "b3") == pool.Down
	})
	for key, own := range ownerAllUp {
		code, id := get(key)
		want := own
		if own == "b0" {
			want = "b4" // dead: dial error, retry on the only routable backend
		}
		if code != http.StatusOK || id != want {
			t.Fatalf("in panic, key %s (owner %s): %d from %q, want 200 from %s", key, own, code, id, want)
		}
	}
	if v := metricstest.Value(t, reg, "lb_panic_mode"); v != 1 {
		t.Errorf("lb_panic_mode = %v, want 1", v)
	}
	if v := metricstest.Value(t, reg, "lb_panic_entries_total"); v != 1 {
		t.Errorf("lb_panic_entries_total = %v, want 1", v)
	}
	if v := metricstest.Value(t, reg, "lb_requests_total", "backend", "none", "code", "503"); v != 0 {
		t.Errorf("503 (no backend) = %v, want 0", v)
	}

	// 3. Probes recover: panic ends.
	for i := 1; i <= 3; i++ {
		sick[i].Store(false)
	}
	waitFor("panic over", func(s *pool.Snapshot) bool { return !s.Panic() })
	if v := metricstest.Value(t, reg, "lb_panic_mode"); v != 0 {
		t.Errorf("lb_panic_mode = %v after recovery, want 0", v)
	}
}

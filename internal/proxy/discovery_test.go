package proxy_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/health"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// TestRemovedBackendFinishesInFlight wires a real Checker with the same Build
// and metrics hooks as cmd/lb. A request is in flight on backend a when a
// membership change removes a and adds b: the request still completes with
// a's response, a's metric series are gone, and b serves traffic only after
// passing its probes.
func TestRemovedBackendFinishesInFlight(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			return
		}
		close(started)
		<-release
		fmt.Fprint(w, "a")
	}))
	t.Cleanup(slow.Close)
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "b")
	}))
	t.Cleanup(fast.Close)

	cfg := config.Default()
	reg := metrics.NewRegistry()
	m := metrics.New(reg)
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	var checker *health.Checker
	build := func(bs []config.Backend) (*pool.Snapshot, error) {
		return proxy.NewSnapshot(bs, tr, proxy.Options{
			VNodes:  cfg.Routing.VNodes,
			Report:  func(id string) { checker.ReportFailure(id) },
			Metrics: m,
		})
	}
	snap, err := build([]config.Backend{{ID: "a", Addr: addr(slow)}})
	if err != nil {
		t.Fatal(err)
	}
	p := pool.New(snap)
	checker = health.New(p, config.Health{Interval: 20 * time.Millisecond, Timeout: 10 * time.Millisecond, Jitter: 0.1, Path: "/healthz"})
	checker.Build = build
	checker.OnTransition = m.Transition
	checker.OnAdd = m.SetState
	checker.OnRemove = m.ForgetBackend
	checker.OnMembership = m.MembershipChanged
	m.InitStates(snap)
	ctx, cancel := context.WithCancel(context.Background())
	hdone := make(chan struct{})
	go func() { checker.Run(ctx); close(hdone) }()
	t.Cleanup(func() { cancel(); <-hdone })

	lb := httptest.NewServer(proxy.NewHandler(p, proxy.HashRing{}, cfg.Session, cfg.Retry, m))
	t.Cleanup(lb.Close)
	hdr := http.Header{"X-Session-Id": {"k1"}}

	type reply struct {
		code int
		body string
	}
	inflight := make(chan reply, 1)
	go func() {
		resp, body := get(t, lb.URL, hdr)
		inflight <- reply{resp.StatusCode, string(body)}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request never reached a")
	}

	next := []config.Backend{{ID: "b", Addr: addr(fast)}}
	if err := checker.SetMembership(ctx, next); err != nil {
		t.Fatal(err)
	}
	// A second (no-op) send returns only after the first was applied.
	if err := checker.SetMembership(ctx, next); err != nil {
		t.Fatal(err)
	}
	cur := p.Load()
	if len(cur.Backends) != 1 || cur.Backends[0].ID != "b" {
		t.Fatalf("snapshot backends = %v, want [b]", cur.Backends)
	}
	if n := metricstest.Count(t, reg, "lb_backend_state", "backend", "a"); n != 0 {
		t.Errorf("a still has %d lb_backend_state series after removal", n)
	}

	close(release)
	select {
	case r := <-inflight:
		if r.code != http.StatusOK || r.body != "a" {
			t.Fatalf("in-flight request on removed backend = %d %q, want 200 \"a\"", r.code, r.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request never completed")
	}
	// The straggler's increment went to a deleted handle and is not exported.
	if n := metricstest.Count(t, reg, "lb_requests_total", "backend", "a"); n != 0 {
		t.Errorf("lb_requests_total has %d series for removed backend a", n)
	}

	deadline := time.Now().Add(5 * time.Second)
	for p.Load().Health[0] != pool.Up {
		if time.Now().After(deadline) {
			t.Fatal("b never became UP")
		}
		time.Sleep(5 * time.Millisecond)
	}
	resp, body := get(t, lb.URL, hdr)
	if resp.StatusCode != http.StatusOK || string(body) != "b" {
		t.Fatalf("after membership change = %d %q, want 200 \"b\"", resp.StatusCode, body)
	}
	if got := metricstest.Value(t, reg, "lb_discovery_backends"); got != 1 {
		t.Errorf("lb_discovery_backends = %v, want 1", got)
	}
}

// TestNewSnapshotEmpty: an empty membership (EC2 before its first non-empty
// sweep) gives a ring-less snapshot that the handler answers with 503.
func TestNewSnapshotEmpty(t *testing.T) {
	cfg := config.Default()
	snap, err := proxy.NewSnapshot(nil, proxy.NewTransport(cfg.Proxy), proxy.Options{VNodes: cfg.Routing.VNodes})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Backends) != 0 || snap.Ring != nil {
		t.Fatalf("snapshot = %+v, want empty with nil ring", snap)
	}
	lb := httptest.NewServer(proxy.NewHandler(pool.New(snap), proxy.HashRing{}, cfg.Session, cfg.Retry, nil))
	t.Cleanup(lb.Close)
	if resp, _ := get(t, lb.URL, nil); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
}

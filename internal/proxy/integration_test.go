package proxy_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// TestIntegrationRoundRobinHitsAllBackends is the M1 acceptance check: three
// in-process backends, config loaded from YAML, requests hit all three.
func TestIntegrationRoundRobinHitsAllBackends(t *testing.T) {
	const nBackends, nRequests = 3, 30

	// Inline handler: each backend reports its own ID in the body.
	var addrs []string
	for i := 1; i <= nBackends; i++ {
		id := fmt.Sprintf("b%d", i)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, id)
		}))
		t.Cleanup(srv.Close)
		addrs = append(addrs, addr(srv))
	}

	yaml := "debug: true\nbackends:\n"
	for i, a := range addrs {
		yaml += fmt.Sprintf("  - {id: b%d, addr: '%s'}\n", i+1, a)
	}
	path := filepath.Join(t.TempDir(), "lb.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	snap, err := proxy.NewSnapshot(cfg.Backends, tr, proxy.Options{Debug: cfg.Debug, VNodes: cfg.Routing.VNodes})
	if err != nil {
		t.Fatal(err)
	}
	lb := httptest.NewServer(proxy.NewHandler(pool.New(snap), &proxy.RoundRobin{}, cfg.Session, cfg.Retry, nil))
	t.Cleanup(lb.Close)

	hits := map[string]int{}
	for i := 0; i < nRequests; i++ {
		resp, body := get(t, lb.URL, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: status %d", i, resp.StatusCode)
		}
		if got := resp.Header.Get("X-Backend-ID"); got != string(body) {
			t.Fatalf("request %d: X-Backend-ID %q != body %q", i, got, body)
		}
		hits[string(body)]++
	}

	if len(hits) != nBackends {
		t.Fatalf("hit %d distinct backends %v, want %d", len(hits), hits, nBackends)
	}
	for id, n := range hits {
		if n != nRequests/nBackends {
			t.Errorf("backend %s got %d requests, want %d", id, n, nRequests/nBackends)
		}
	}
}

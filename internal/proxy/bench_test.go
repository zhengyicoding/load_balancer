package proxy_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// stubRT answers every request without a network: addresses in refuse fail
// with a dial error (as a refused connection would), everything else gets
// status code with a short body. Its own allocations are the same on every
// call, so allocs/op differences in BenchmarkHandler come from the LB.
type stubRT struct {
	refuse map[string]bool
	code   map[string]int // per host; 0 means 200
}

func (s *stubRT) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.refuse[r.URL.Host] {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}
	code := s.code[r.URL.Host]
	if code == 0 {
		code = http.StatusOK
	}
	return &http.Response{
		StatusCode:    code,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{},
		Body:          io.NopCloser(strings.NewReader("ok")),
		ContentLength: 2,
		Request:       r,
	}, nil
}

func benchBackends(n int) []config.Backend {
	bs := make([]config.Backend, n)
	for i := range bs {
		bs[i] = config.Backend{ID: fmt.Sprintf("b%d", i), Addr: fmt.Sprintf("b%d.test:9000", i)}
	}
	return bs
}

// ownerOf returns the ring owner of key with every backend UP.
func ownerOf(tb testing.TB, snap *pool.Snapshot, key string) int {
	tb.Helper()
	b, _, err := (proxy.HashRing{}).Select(snap, key)
	if err != nil {
		tb.Fatal(err)
	}
	for i := range snap.Backends {
		if snap.Backends[i].ID == b.ID {
			return i
		}
	}
	tb.Fatal("owner not in snapshot")
	return -1
}

// BenchmarkHandler measures the full request path: session key, Select,
// ReverseProxy, (stub) upstream, response copy. owner-up is the common case,
// owner-down makes Select walk past a DOWN owner (failover), and retry makes
// the owner's attempt fail with a dial error so a second attempt runs.
func BenchmarkHandler(b *testing.B) {
	const key = "8f14e45fceea167a5a36dedd4bea2543"
	for _, mode := range []string{"owner-up", "owner-down", "retry"} {
		b.Run(mode, func(b *testing.B) {
			backends := benchBackends(5)
			rt := &stubRT{refuse: map[string]bool{}}
			cfg := config.Default()
			snap, err := proxy.NewSnapshot(backends, rt, proxy.Options{VNodes: cfg.Routing.VNodes})
			if err != nil {
				b.Fatal(err)
			}
			owner := ownerOf(b, snap, key)
			switch mode {
			case "owner-down":
				h := make([]pool.State, len(backends))
				h[owner] = pool.Down
				snap = snap.WithHealth(h)
			case "retry":
				rt.refuse[backends[owner].Addr] = true
			}
			h := proxy.NewHandler(pool.New(snap), proxy.HashRing{}, cfg.Session, cfg.Retry, nil)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("Cookie", "LB_SESSION="+key)
			r.Header.Set("X-Request-Id", "bench")
			b.ReportAllocs()
			for b.Loop() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					b.Fatalf("code %d", w.Code)
				}
			}
		})
	}
}

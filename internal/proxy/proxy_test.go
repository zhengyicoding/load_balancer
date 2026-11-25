package proxy_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// echoBackend replies with its id and the headers it received.
func echoBackend(t *testing.T, id string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A misbehaving backend that sets its own X-Request-ID must not duplicate ours.
		w.Header().Set("X-Request-ID", "from-backend")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "headers": r.Header})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func addr(srv *httptest.Server) string { return strings.TrimPrefix(srv.URL, "http://") }

// newLB builds a Handler over the given backend addrs behind an httptest server.
func newLB(t *testing.T, debug bool, addrs ...string) *httptest.Server {
	t.Helper()
	cfg := config.Default()
	for i, a := range addrs {
		cfg.Backends = append(cfg.Backends, config.Backend{ID: "b" + string(rune('1'+i)), Addr: a})
	}
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	snap, err := proxy.NewSnapshot(cfg.Backends, tr, proxy.Options{Debug: debug, VNodes: cfg.Routing.VNodes})
	if err != nil {
		t.Fatal(err)
	}
	lb := httptest.NewServer(proxy.NewHandler(pool.New(snap), &proxy.RoundRobin{}, cfg.Session, cfg.Retry, nil))
	t.Cleanup(lb.Close)
	return lb
}

func get(t *testing.T, url string, hdr http.Header) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestForwardedHeaders(t *testing.T) {
	be := echoBackend(t, "x")
	lb := newLB(t, false, addr(be))

	tests := []struct {
		name    string
		sent    http.Header
		wantXFF string // exact, "" = must be present and not contain spoofed
	}{
		{"no inbound xff", nil, "127.0.0.1"},
		{"spoofed xff overwritten", http.Header{"X-Forwarded-For": {"6.6.6.6"}}, "127.0.0.1"},
		{"spoofed proto overwritten", http.Header{"X-Forwarded-Proto": {"https"}}, "127.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, body := get(t, lb.URL, tt.sent)
			var got struct{ Headers http.Header }
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if v := got.Headers.Get("X-Forwarded-For"); v != tt.wantXFF {
				t.Errorf("X-Forwarded-For = %q, want %q", v, tt.wantXFF)
			}
			if v := got.Headers.Get("X-Forwarded-Proto"); v != "http" {
				t.Errorf("X-Forwarded-Proto = %q, want http", v)
			}
		})
	}
}

func TestRequestID(t *testing.T) {
	be := echoBackend(t, "x")
	lb := newLB(t, false, addr(be))

	tests := []struct {
		name    string
		sent    string
		wantGen bool // expect a generated 32-char hex id
	}{
		{"generated when missing", "", true},
		{"preserved when present", "abc-123", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hdr := http.Header{}
			if tt.sent != "" {
				hdr.Set("X-Request-ID", tt.sent)
			}
			resp, body := get(t, lb.URL, hdr)
			var got struct{ Headers http.Header }
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			upstream := got.Headers.Get("X-Request-ID")
			if vals := resp.Header.Values("X-Request-ID"); len(vals) != 1 || vals[0] != upstream {
				t.Errorf("response X-Request-ID = %v, want exactly [%q]", vals, upstream)
			}
			if tt.wantGen {
				if len(upstream) != 32 {
					t.Errorf("generated id %q, want 32 hex chars", upstream)
				}
			} else if upstream != tt.sent {
				t.Errorf("upstream id = %q, want %q", upstream, tt.sent)
			}
		})
	}
}

func TestBackendIDHeaderOnlyInDebug(t *testing.T) {
	be := echoBackend(t, "x")
	tests := []struct {
		name  string
		debug bool
		want  string
	}{
		{"debug on", true, "b1"},
		{"debug off", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lb := newLB(t, tt.debug, addr(be))
			resp, _ := get(t, lb.URL, nil)
			if got := resp.Header.Get("X-Backend-ID"); got != tt.want {
				t.Errorf("X-Backend-ID = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDeadBackendIs502(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().String()
	_ = ln.Close() // nothing listens here now: connection refused

	lb := newLB(t, false, dead)
	resp, _ := get(t, lb.URL, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", resp.StatusCode)
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Error("502 response missing X-Request-ID")
	}
}

func TestEmptySnapshotIs503(t *testing.T) {
	tests := []struct {
		name string
		snap *pool.Snapshot
	}{
		{"empty snapshot", pool.NewSnapshot(nil, nil)},
		{"nil snapshot", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h := proxy.NewHandler(pool.New(tt.snap), &proxy.RoundRobin{}, config.Session{}, config.Default().Retry, nil)
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503", rec.Code)
			}
		})
	}
}

func TestSnapshotSwapRebuildsHandlers(t *testing.T) {
	a, b := echoBackend(t, "A"), echoBackend(t, "B")
	cfg := config.Default()
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)

	snapA, _ := proxy.NewSnapshot([]config.Backend{{ID: "A", Addr: addr(a)}}, tr, proxy.Options{Debug: true, VNodes: 150})
	snapB, _ := proxy.NewSnapshot([]config.Backend{{ID: "B", Addr: addr(b)}}, tr, proxy.Options{Debug: true, VNodes: 150})
	p := pool.New(snapA)
	lb := httptest.NewServer(proxy.NewHandler(p, &proxy.RoundRobin{}, cfg.Session, cfg.Retry, nil))
	t.Cleanup(lb.Close)

	resp, _ := get(t, lb.URL, nil)
	if got := resp.Header.Get("X-Backend-ID"); got != "A" {
		t.Fatalf("before swap: %q, want A", got)
	}
	p.Store(snapB)
	resp, _ = get(t, lb.URL, nil)
	if got := resp.Header.Get("X-Backend-ID"); got != "B" {
		t.Errorf("after swap: %q, want B", got)
	}
}

func TestServeGracefulDrain(t *testing.T) {
	started := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "done")
	}))
	t.Cleanup(slow.Close)

	cfg := config.Default()
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	snap, _ := proxy.NewSnapshot([]config.Backend{{ID: "s", Addr: addr(slow)}}, tr, proxy.Options{Debug: false, VNodes: 150})
	h := proxy.NewHandler(pool.New(snap), &proxy.RoundRobin{}, cfg.Session, cfg.Retry, nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() { serveErr <- proxy.Serve(ctx, ln, h, 5*time.Second) }()

	type result struct {
		code int
		body string
		err  error
	}
	res := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err != nil {
			res <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		res <- result{code: resp.StatusCode, body: string(b)}
	}()

	<-started
	cancel() // "SIGTERM" while the request is in flight

	r := <-res
	if r.err != nil || r.code != 200 || r.body != "done" {
		t.Errorf("in-flight request = %+v, want 200 \"done\"", r)
	}
	if err := <-serveErr; err != nil {
		t.Errorf("Serve returned %v, want nil", err)
	}
	// After drain the listener is closed.
	if _, err := net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond); err == nil {
		t.Error("listener still accepting after shutdown")
	}
}

func TestRoundRobinSelect(t *testing.T) {
	mk := func(ids ...string) *pool.Snapshot {
		bs := make([]pool.Backend, len(ids))
		for i, id := range ids {
			bs[i] = pool.Backend{ID: id}
		}
		return pool.NewSnapshot(bs, nil)
	}
	tests := []struct {
		name string
		snap *pool.Snapshot
		want []string // "" means ErrNoBackends
	}{
		{"nil", nil, []string{"", ""}},
		{"empty", mk(), []string{""}},
		{"single", mk("a"), []string{"a", "a", "a"}},
		{"three wraps", mk("a", "b", "c"), []string{"a", "b", "c", "a", "b", "c", "a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rr := &proxy.RoundRobin{}
			for i, want := range tt.want {
				b, _, err := rr.Select(tt.snap, "ignored")
				if want == "" {
					if err != proxy.ErrNoBackends {
						t.Fatalf("call %d: err = %v, want ErrNoBackends", i, err)
					}
					continue
				}
				if err != nil || b.ID != want {
					t.Fatalf("call %d: got (%v, %v), want %q", i, b, err, want)
				}
			}
		})
	}
}

func TestRoundRobinConcurrentIsEven(t *testing.T) {
	snap := pool.NewSnapshot([]pool.Backend{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}, nil)
	rr := &proxy.RoundRobin{}
	const goroutines, perG = 8, 1000 // 8000 total, divisible by 4

	var mu sync.Mutex
	counts := map[string]int{}
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := map[string]int{}
			for i := 0; i < perG; i++ {
				b, _, err := rr.Select(snap, "")
				if err != nil {
					t.Error(err)
					return
				}
				local[b.ID]++
			}
			mu.Lock()
			for k, v := range local {
				counts[k] += v
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	for _, id := range []string{"a", "b", "c", "d"} {
		if counts[id] != goroutines*perG/4 {
			t.Errorf("backend %s = %d, want %d", id, counts[id], goroutines*perG/4)
		}
	}
}

package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// countingRT counts LB-level attempts (calls to RoundTrip) per X-Request-Id
// and records which backend each attempt went to. Retries inside
// http.Transport happen below RoundTrip and are part of one attempt.
type countingRT struct {
	rt    http.RoundTripper
	mu    sync.Mutex
	hosts map[string][]string // request id -> backend addrs, in order
}

func (c *countingRT) RoundTrip(r *http.Request) (*http.Response, error) {
	c.mu.Lock()
	id := r.Header.Get("X-Request-Id")
	c.hosts[id] = append(c.hosts[id], r.URL.Host)
	c.mu.Unlock()
	return c.rt.RoundTrip(r)
}

func (c *countingRT) attempts(id string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.hosts[id]...)
}

type reportLog struct {
	mu  sync.Mutex
	ids []string
}

func (l *reportLog) report(id string) {
	l.mu.Lock()
	l.ids = append(l.ids, id)
	l.mu.Unlock()
}

func (l *reportLog) get() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ids...)
}

// closedAddr returns a loopback address with nothing listening (refused).
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := ln.Addr().String()
	ln.Close()
	return a
}

// Addresses the stub dialer fails with a given dial-phase error.
const (
	timeoutAddr = "dial-timeout.test:9000"
	dnsAddr     = "no-such-host.test:9000"
)

type harness struct {
	lb      *httptest.Server
	snap    *pool.Snapshot
	rt      *countingRT
	reports *reportLog
	served  chan struct{} // receives after each LB ServeHTTP returns
}

func newHarness(t *testing.T, backends []config.Backend, retry config.Retry) *harness {
	t.Helper()
	cfg := config.Default()
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	realDial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, a string) (net.Conn, error) {
		switch a {
		case timeoutAddr:
			return nil, &net.OpError{Op: "dial", Net: network, Err: os.ErrDeadlineExceeded}
		case dnsAddr:
			return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "no such host", Name: "no-such-host.test", IsNotFound: true}}
		}
		return realDial(ctx, network, a)
	}
	h := &harness{
		rt:      &countingRT{rt: tr, hosts: map[string][]string{}},
		reports: &reportLog{},
		served:  make(chan struct{}, 100),
	}
	snap, err := proxy.NewSnapshot(backends, h.rt, proxy.Options{Debug: true, VNodes: cfg.Routing.VNodes, Report: h.reports.report})
	if err != nil {
		t.Fatal(err)
	}
	h.snap = snap
	handler := proxy.NewHandler(pool.New(snap), proxy.HashRing{}, cfg.Session, retry, nil)
	h.lb = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		h.served <- struct{}{}
	}))
	t.Cleanup(h.lb.Close)
	return h
}

// keyOwnedBy returns a session key whose ring owner (all backends UP) is id.
func (h *harness) keyOwnedBy(t *testing.T, id string) string {
	t.Helper()
	for i := 0; i < 100000; i++ {
		k := fmt.Sprintf("key-%d", i)
		if b, _, _ := (proxy.HashRing{}).Select(h.snap, k); b.ID == id {
			return k
		}
	}
	t.Fatalf("no key owned by %s", id)
	return ""
}

func (h *harness) do(t *testing.T, method, key, reqID string, body io.Reader) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, h.lb.URL+"/", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Session-Id", key)
	req.Header.Set("X-Request-Id", reqID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	<-h.served
	return resp.StatusCode, resp.Header.Get("X-Backend-Id")
}

func TestRetry(t *testing.T) {
	ok1, ok2 := echoBackend(t, "ok1"), echoBackend(t, "ok2")
	var hijacked atomic.Int64
	resetter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacked.Add(1)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			conn.Close() // request fully read, then the connection dies: bytes were sent
		}
	}))
	t.Cleanup(resetter.Close)
	unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unavailable.Close)

	refused := closedAddr(t)
	byID := map[string]config.Backend{
		"refused":     {ID: "refused", Addr: refused},
		"timeout":     {ID: "timeout", Addr: timeoutAddr},
		"dns":         {ID: "dns", Addr: dnsAddr},
		"reset":       {ID: "reset", Addr: addr(resetter)},
		"unavailable": {ID: "unavailable", Addr: addr(unavailable)},
		"ok1":         {ID: "ok1", Addr: addr(ok1)},
		"ok2":         {ID: "ok2", Addr: addr(ok2)},
	}
	// with returns the named backends; nil in the table means owner + ok1 + ok2,
	// so any retry lands on a healthy backend.
	with := func(ids ...string) []config.Backend {
		var bs []config.Backend
		for _, id := range ids {
			bs = append(bs, byID[id])
		}
		return bs
	}
	dflt := config.Default().Retry
	off := dflt
	off.Enabled = false

	tests := []struct {
		name         string
		backends     []config.Backend
		retry        config.Retry
		owner        string // backend that owns the key
		method       string
		body         string
		wantCode     int
		wantAttempts int
	}{
		{"GET refused retried", nil, dflt, "refused", http.MethodGet, "", 200, 2},
		{"GET dial timeout retried", nil, dflt, "timeout", http.MethodGet, "", 200, 2},
		{"GET dns failure retried", nil, dflt, "dns", http.MethodGet, "", 200, 2},
		{"HEAD refused retried", nil, dflt, "refused", http.MethodHead, "", 200, 2},
		{"PUT no body retried", nil, dflt, "refused", http.MethodPut, "", 200, 2},
		{"DELETE retried", nil, dflt, "refused", http.MethodDelete, "", 200, 2},
		{"POST never retried", nil, dflt, "refused", http.MethodPost, "", 502, 1},
		{"PATCH never retried", nil, dflt, "refused", http.MethodPatch, "", 502, 1},
		{"PUT with body not retried", nil, dflt, "refused", http.MethodPut, "payload", 502, 1},
		{"GET with body not retried", nil, dflt, "refused", http.MethodGet, "payload", 502, 1},
		{"reset after write not retried", nil, dflt, "reset", http.MethodGet, "", 502, 1},
		{"503 passed through, not retried", nil, dflt, "unavailable", http.MethodGet, "", 503, 1},
		{"retry disabled", nil, off, "refused", http.MethodGet, "", 502, 1},
		{"healthy backend: one attempt", nil, dflt, "ok1", http.MethodGet, "", 200, 1},
		{"all dead: exactly one retry", with("refused", "timeout", "dns"), dflt, "refused", http.MethodGet, "", 502, 2},
		{"single dead backend: no candidate", with("refused"), dflt, "refused", http.MethodGet, "", 502, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bs := tt.backends
			if bs == nil {
				bs = with(tt.owner, "ok1", "ok2")
				if tt.owner == "ok1" {
					bs = with("ok1", "ok2")
				}
			}
			h := newHarness(t, bs, tt.retry)
			key := h.keyOwnedBy(t, tt.owner)
			reqID := "req-" + strings.ReplaceAll(tt.name, " ", "-")
			var body io.Reader
			if tt.body != "" {
				body = strings.NewReader(tt.body)
			}
			hijacked.Store(0)
			code, servedBy := h.do(t, tt.method, key, reqID, body)
			if code != tt.wantCode {
				t.Errorf("status = %d, want %d", code, tt.wantCode)
			}
			att := h.rt.attempts(reqID)
			if len(att) != tt.wantAttempts {
				t.Fatalf("attempts = %d %v, want %d", len(att), att, tt.wantAttempts)
			}
			if len(att) == 2 && att[0] == att[1] {
				t.Errorf("retried on the same backend %s", att[0])
			}
			if tt.wantCode == 200 && tt.wantAttempts == 2 {
				// The retry went to the next routable backend clockwise.
				want, err := (proxy.HashRing{}).Retry(h.snap, key, tt.owner)
				if err != nil || servedBy != want.ID {
					t.Errorf("served by %q, want next clockwise %v (%v)", servedBy, want, err)
				}
			}
			if tt.owner == "reset" && hijacked.Load() != 1 {
				t.Errorf("reset backend saw %d requests, want exactly 1", hijacked.Load())
			}
			// Every failed attempt is one passive report for its backend.
			reports := h.reports.get()
			wantReports := tt.wantAttempts // failed attempts
			if tt.wantCode == 200 {
				wantReports--
			}
			if len(reports) != wantReports {
				t.Errorf("passive reports = %v, want %d", reports, wantReports)
			}
			if len(reports) > 0 && reports[0] != tt.owner {
				t.Errorf("first report for %q, want %q", reports[0], tt.owner)
			}
		})
	}
}

func TestClientCancelIsNotAPassiveFailure(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })
	h := newHarness(t, []config.Backend{{ID: "slow", Addr: addr(slow)}}, config.Default().Retry)

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.lb.URL+"/", nil)
	req.Header.Set("X-Request-Id", "cancel-me")
	errc := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		errc <- err
	}()
	// Wait until the attempt reached the backend, then hang up.
	deadline := time.Now().Add(5 * time.Second)
	for len(h.rt.attempts("cancel-me")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("request never reached the transport")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-errc
	select {
	case <-h.served:
	case <-time.After(5 * time.Second):
		t.Fatal("LB handler did not return after client cancel")
	}
	if r := h.reports.get(); len(r) != 0 {
		t.Errorf("client cancel produced passive reports %v", r)
	}
	if n := len(h.rt.attempts("cancel-me")); n != 1 {
		t.Errorf("attempts = %d, want 1", n)
	}
}

// TestRetryKeepsSetCookie: a new session's Set-Cookie survives the retry, and
// the retried request carries the same LB_SESSION upstream.
func TestRetryKeepsSetCookie(t *testing.T) {
	ok := echoBackend(t, "ok")
	h := newHarness(t, []config.Backend{{ID: "refused", Addr: closedAddr(t)}, {ID: "ok", Addr: addr(ok)}}, config.Default().Retry)
	for i := 0; i < 20; i++ {
		resp, err := http.Get(h.lb.URL + "/")
		if err != nil {
			t.Fatal(err)
		}
		var e struct{ Headers http.Header }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		resp.Body.Close()
		<-h.served
		if resp.StatusCode != 200 {
			t.Fatalf("status %d", resp.StatusCode)
		}
		var set string
		for _, c := range resp.Cookies() {
			if c.Name == "LB_SESSION" {
				set = c.Value
			}
		}
		if set == "" || !strings.Contains(strings.Join(e.Headers["Cookie"], ";"), "LB_SESSION="+set) {
			t.Fatalf("Set-Cookie %q not forwarded upstream (upstream Cookie %v)", set, e.Headers["Cookie"])
		}
		if n := len(resp.Header["Set-Cookie"]); n != 1 {
			t.Fatalf("%d Set-Cookie headers, want 1", n)
		}
	}
}

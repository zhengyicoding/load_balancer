package proxy_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// Roles name backends relative to the test key: owner is its ring owner,
// next is the next distinct backend clockwise (where it fails over or
// retries to). none is the LB's own "no backend" label.
const (
	owner = "owner"
	next  = "next"
	none  = metrics.NoBackend
)

// upstreamBehaviour is what the stub upstream does for one backend.
type upstreamBehaviour int

const (
	respond   upstreamBehaviour = iota // reply with the row's code (default 200)
	refuse                             // dial error: connection refused
	reset                              // error after the request was written
	badBody                            // headers OK, body read fails mid-stream
	honourCtx                          // fail with the request context's error if it is done
)

// metricsRT is a stub upstream whose behaviour is set per backend address.
type metricsRT struct {
	mu   sync.Mutex
	do   map[string]upstreamBehaviour
	code map[string]int
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("upstream body broke") }

func (s *metricsRT) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	do, code := s.do[r.URL.Host], s.code[r.URL.Host]
	s.mu.Unlock()
	if code == 0 {
		code = http.StatusOK
	}
	var body io.Reader = strings.NewReader("ok")
	switch do {
	case refuse:
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	case reset:
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	case honourCtx:
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
	case badBody:
		body = errReader{}
	}
	return &http.Response{
		StatusCode: code, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: io.NopCloser(body), ContentLength: -1, Request: r,
	}, nil
}

// reqKey is one lb_requests_total series, by role.
type reqKey struct{ backend, code string }

// TestMetricDefinitions checks every per-request metric definition in
// ARCHITECTURE.md ("Metrics (M5)") against one request, each on a fresh
// registry. Every row also checks sum(lb_requests_total) == 1, so any path
// that counts a request twice (e.g. ModifyResponse returning an error, which
// makes ReverseProxy also call ErrorHandler) fails here.
func TestMetricDefinitions(t *testing.T) {
	tests := []struct {
		name     string
		health   map[string]pool.State // by role; others UP
		behave   map[string]upstreamBehaviour
		code     map[string]int // by role, for respond
		method   string         // default GET
		cancel   bool           // client context cancelled before the request
		wantCode int            // what the client receives

		wantReq      map[reqKey]float64 // exact lb_requests_total series that are non-zero
		wantUpstream map[string]float64 // lb_upstream_duration_seconds_count by role
		wantRetries  float64
		wantFailover float64
		wantReports  int // passive failure reports
	}{
		{
			name: "normal", wantCode: 200,
			wantReq:      map[reqKey]float64{{owner, "200"}: 1},
			wantUpstream: map[string]float64{owner: 1},
		},
		{
			name: "retried after dial error", behave: map[string]upstreamBehaviour{owner: refuse}, wantCode: 200,
			wantReq:      map[reqKey]float64{{next, "200"}: 1},
			wantUpstream: map[string]float64{owner: 1, next: 1},
			wantRetries:  1, wantReports: 1,
		},
		{
			name: "failover: owner DOWN in view", health: map[string]pool.State{owner: pool.Down}, wantCode: 200,
			wantReq:      map[reqKey]float64{{next, "200"}: 1},
			wantUpstream: map[string]float64{next: 1},
			wantFailover: 1,
		},
		{
			name: "failover: owner RECOVERING in view", health: map[string]pool.State{owner: pool.Recovering}, wantCode: 200,
			wantReq:      map[reqKey]float64{{next, "200"}: 1},
			wantUpstream: map[string]float64{next: 1},
			wantFailover: 1,
		},
		{
			name: "SUSPECT owner still serves, no failover", health: map[string]pool.State{owner: pool.Suspect}, wantCode: 200,
			wantReq:      map[reqKey]float64{{owner, "200"}: 1},
			wantUpstream: map[string]float64{owner: 1},
		},
		{
			name: "failover then retry", health: map[string]pool.State{owner: pool.Down},
			behave: map[string]upstreamBehaviour{next: refuse}, wantCode: 200,
			// The retry goes to the third backend clockwise; only totals are checked for it.
			wantUpstream: map[string]float64{next: 1},
			wantRetries:  1, wantFailover: 1, wantReports: 1,
		},
		{
			name: "503 passthrough", code: map[string]int{owner: 503}, wantCode: 503,
			wantReq:      map[reqKey]float64{{owner, "503"}: 1},
			wantUpstream: map[string]float64{owner: 1},
			wantReports:  1,
		},
		{
			// A 502 from the backend goes through ModifyResponse. If
			// ModifyResponse ever returned an error, ErrorHandler would write
			// and count its own 502 too, and this series would be 2.
			name: "502 passthrough counted once", code: map[string]int{owner: 502}, wantCode: 502,
			wantReq:      map[reqKey]float64{{owner, "502"}: 1},
			wantUpstream: map[string]float64{owner: 1},
			wantReports:  1,
		},
		{
			name: "body fails after headers: counted once with the sent code", behave: map[string]upstreamBehaviour{owner: badBody}, wantCode: 200,
			wantReq:      map[reqKey]float64{{owner, "200"}: 1},
			wantUpstream: map[string]float64{owner: 1},
		},
		{
			name: "no routable backend", health: map[string]pool.State{owner: pool.Down, next: pool.Down, "*": pool.Down}, wantCode: 503,
			wantReq:      map[reqKey]float64{{none, "503"}: 1},
			wantUpstream: map[string]float64{},
		},
		{
			name: "retry wanted, no second backend", health: map[string]pool.State{next: pool.Down, "*": pool.Down},
			behave: map[string]upstreamBehaviour{owner: refuse}, wantCode: 502,
			wantReq:      map[reqKey]float64{{owner, "502"}: 1},
			wantUpstream: map[string]float64{owner: 1},
			wantReports:  1,
		},
		{
			name: "dial error, method not retryable", behave: map[string]upstreamBehaviour{owner: refuse}, method: http.MethodPost, wantCode: 502,
			wantReq:      map[reqKey]float64{{owner, "502"}: 1},
			wantUpstream: map[string]float64{owner: 1},
			wantReports:  1,
		},
		{
			name: "reset after write: not retried", behave: map[string]upstreamBehaviour{owner: reset}, wantCode: 502,
			wantReq:      map[reqKey]float64{{owner, "502"}: 1},
			wantUpstream: map[string]float64{owner: 1},
			wantReports:  1,
		},
		{
			name: "unexpected code 418 (slow path)", code: map[string]int{owner: 418}, wantCode: 418,
			wantReq:      map[reqKey]float64{{owner, "418"}: 1},
			wantUpstream: map[string]float64{owner: 1},
		},
		{
			name: "client cancelled", behave: map[string]upstreamBehaviour{owner: honourCtx}, cancel: true, wantCode: 502,
			wantReq:      map[reqKey]float64{{owner, "499"}: 1},
			wantUpstream: map[string]float64{owner: 1},
		},
	}
	const key = "metrics-test-key"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := metrics.New(reg)
			backends := benchBackends(5)
			rt := &metricsRT{do: map[string]upstreamBehaviour{}, code: map[string]int{}}
			reports := &reportLog{}
			cfg := config.Default()
			snap, err := proxy.NewSnapshot(backends, rt, proxy.Options{VNodes: cfg.Routing.VNodes, Report: reports.report, Metrics: m})
			if err != nil {
				t.Fatal(err)
			}

			// Resolve roles with every backend UP.
			o := ownerOf(t, snap, key)
			nb, err := (proxy.HashRing{}).Retry(snap, key, backends[o].ID)
			if err != nil {
				t.Fatal(err)
			}
			id := map[string]string{owner: backends[o].ID, next: nb.ID, none: none}
			addr := map[string]string{}
			for _, b := range backends {
				if b.ID == id[owner] {
					addr[owner] = b.Addr
				}
				if b.ID == id[next] {
					addr[next] = b.Addr
				}
			}

			h := make([]pool.State, len(backends))
			for i, b := range backends {
				role := ""
				switch b.ID {
				case id[owner]:
					role = owner
				case id[next]:
					role = next
				default:
					role = "*"
				}
				h[i] = tt.health[role]
			}
			snap = snap.WithHealth(h)
			for role, b := range tt.behave {
				rt.do[addr[role]] = b
			}
			for role, c := range tt.code {
				rt.code[addr[role]] = c
			}

			handler := proxy.NewHandler(pool.New(snap), proxy.HashRing{}, cfg.Session, cfg.Retry, m)
			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			r := httptest.NewRequest(method, "/", nil)
			r.Header.Set("X-Session-Id", key)
			if tt.cancel {
				ctx, cancel := context.WithCancel(r.Context())
				cancel()
				r = r.WithContext(ctx)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)

			if w.Code != tt.wantCode {
				t.Errorf("client got %d, want %d", w.Code, tt.wantCode)
			}
			if got := metricstest.Sum(t, reg, "lb_requests_total"); got != 1 {
				t.Errorf("sum(lb_requests_total) = %v, want exactly 1 per request", got)
			}
			for k, want := range tt.wantReq {
				if got := metricstest.Value(t, reg, "lb_requests_total", "backend", id[k.backend], "code", k.code); got != want {
					t.Errorf("lb_requests_total{backend=%s(%s),code=%s} = %v, want %v", k.backend, id[k.backend], k.code, got, want)
				}
			}
			var wantAttempts float64
			for role, want := range tt.wantUpstream {
				if got := metricstest.Value(t, reg, "lb_upstream_duration_seconds", "backend", id[role]); got != want {
					t.Errorf("lb_upstream_duration_seconds_count{backend=%s} = %v, want %v", role, got, want)
				}
				wantAttempts += want
			}
			if tt.wantRetries > 0 && tt.wantUpstream[owner]+tt.wantUpstream[next] < 2 {
				wantAttempts++ // the retry went to a backend without a role
			}
			if got := metricstest.Sum(t, reg, "lb_upstream_duration_seconds"); got != wantAttempts {
				t.Errorf("total upstream attempts = %v, want %v", got, wantAttempts)
			}
			if got := metricstest.Value(t, reg, "lb_routing_decision_seconds"); got != 1 {
				t.Errorf("lb_routing_decision_seconds_count = %v, want 1", got)
			}
			if got := metricstest.Value(t, reg, "lb_retries_total"); got != tt.wantRetries {
				t.Errorf("lb_retries_total = %v, want %v", got, tt.wantRetries)
			}
			if got := metricstest.Value(t, reg, "lb_failovers_total"); got != tt.wantFailover {
				t.Errorf("lb_failovers_total = %v, want %v", got, tt.wantFailover)
			}
			if got := len(reports.get()); got != tt.wantReports {
				t.Errorf("passive reports = %d, want %d", got, tt.wantReports)
			}
		})
	}
}

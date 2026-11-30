package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/zhengyicoding/load_balancer/internal/config"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// Header names are in canonical MIME form (X-Request-Id, not X-Request-ID).
// Header.Get/Set canonicalize their key on every call, and a non-canonical
// constant would make that allocate on every request.
const (
	headerRequestID = "X-Request-Id"
	headerBackendID = "X-Backend-Id"
)

// NewTransport builds the single Transport shared by every per-backend proxy.
func NewTransport(c config.Proxy) *http.Transport {
	dialer := &net.Dialer{Timeout: c.DialTimeout, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext:           dialer.DialContext,
		MaxIdleConns:          10 * c.MaxIdleConnsPerHost,
		MaxIdleConnsPerHost:   c.MaxIdleConnsPerHost,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: c.ResponseHeaderTimeout,
		ForceAttemptHTTP2:     false,
	}
}

// Options configures the per-backend proxies built by NewSnapshot.
type Options struct {
	Debug  bool // add X-Backend-ID to responses
	VNodes int  // hash-ring points per backend
	// Report, if non-nil, is called with a backend's ID on every passive
	// failure: a connection-level error (including dial errors) or a
	// 502/503/504 response. It is called on the request path and must not
	// block (health.Checker.ReportFailure never does).
	Report func(id string)
	// Metrics receives each backend's request and upstream metrics. If nil, a
	// private registry is used and nothing is exported.
	Metrics *metrics.Metrics
	// PanicThreshold is health.panic_threshold (M8.5); 0 disables panic mode.
	PanicThreshold float64
}

// discardMetrics returns m, or Metrics on a throwaway registry if m is nil, so
// the request path never checks for nil.
func discardMetrics(m *metrics.Metrics) *metrics.Metrics {
	if m == nil {
		return metrics.New(prometheus.NewRegistry())
	}
	return m
}

// NewSnapshot builds a snapshot whose backends each carry their own
// ReverseProxy, all sharing tr, plus a hash ring with opts.VNodes points per
// backend. This is the only place the ring is built; the request path only
// reads it. Each backend's metric handles are resolved here too, so recording
// a request never looks up a label. Every backend starts UP. An empty list
// gives an empty snapshot with a nil ring.
func NewSnapshot(backends []config.Backend, tr http.RoundTripper, opts Options) (*pool.Snapshot, error) {
	report := opts.Report
	if report == nil {
		report = func(string) {}
	}
	m := discardMetrics(opts.Metrics)
	built := make([]pool.Backend, 0, len(backends))
	ids := make([]string, 0, len(backends))
	for _, cb := range backends {
		target, err := url.Parse("http://" + cb.Addr)
		if err != nil {
			return nil, err
		}
		built = append(built, pool.Backend{
			ID:      cb.ID,
			Addr:    cb.Addr,
			URL:     target,
			Handler: newBackendProxy(cb.ID, target, tr, opts.Debug, report, m.ForBackend(cb.ID)),
		})
		ids = append(ids, cb.ID)
	}
	if len(ids) == 0 {
		// EC2 discovery before its first non-empty sweep: no ring, and every
		// request gets the LB's own 503.
		return pool.NewSnapshot(nil, nil).WithPanicThreshold(opts.PanicThreshold), nil
	}
	ring, err := hashring.New(ids, opts.VNodes)
	if err != nil {
		return nil, err
	}
	return pool.NewSnapshot(built, ring).WithPanicThreshold(opts.PanicThreshold), nil
}

// newBackendProxy builds backend id's ReverseProxy. lb_requests_total is
// recorded in exactly one place per request:
//   - ModifyResponse, for a request that got an upstream response. It always
//     returns nil, so ReverseProxy never also calls ErrorHandler for that
//     response; a non-nil return would count the request a second time (502).
//   - ErrorHandler, when the round trip failed and no retry follows.
//   - Handler.ServeHTTP, for its own 503 (no backend) and the 502 when a retry
//     finds no second backend.
func newBackendProxy(id string, target *url.URL, tr http.RoundTripper, debug bool, report func(string), bm *metrics.Backend) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// Overwrites any client-supplied X-Forwarded-* rather than appending.
			r.SetXForwarded()
		},
		Transport: &timedTransport{rt: tr, obs: bm.Upstream()},
		// Must always return nil; see above.
		ModifyResponse: func(resp *http.Response) error {
			switch resp.StatusCode {
			case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				report(id) // passed through to the client, never retried
			}
			// Set (not Add) so a backend-supplied value can't duplicate ours.
			resp.Header.Set(headerRequestID, resp.Request.Header.Get(headerRequestID))
			if debug {
				resp.Header.Set(headerBackendID, id)
			}
			bm.Request(resp.StatusCode) // the code ReverseProxy now writes
			return nil
		},
		// r is the inbound request. ReverseProxy has written nothing to w when
		// this runs: headers and 1xx are only forwarded once a response starts.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				// The client went away; nothing it will read is written.
				bm.Request(metrics.StatusClientClosed)
			} else {
				report(id)
				if aw, ok := w.(*attemptWriter); ok && aw.retryable && isDialError(err) {
					// Handler retries on another backend; write and count
					// nothing. last lets Handler count the 502 against this
					// backend if no second backend is left.
					aw.retry, aw.last = true, bm
					return
				}
				bm.Request(http.StatusBadGateway)
			}
			w.Header().Set(headerRequestID, r.Header.Get(headerRequestID))
			w.WriteHeader(http.StatusBadGateway)
		},
	}
}

// timedTransport observes lb_upstream_duration_seconds for one backend: from
// RoundTrip start (connection acquisition and dial included) to response
// headers or error. Body streaming is not included. It wraps the shared
// Transport, so connection pooling is unchanged, and allocates nothing.
type timedTransport struct {
	rt  http.RoundTripper
	obs prometheus.Observer
}

func (t *timedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.rt.RoundTrip(r)
	t.obs.Observe(time.Since(start).Seconds())
	return resp, err
}

// isDialError reports whether err happened while dialing the backend: refused,
// dial timeout, DNS failure, unreachable. No connection existed, so no byte of
// the request can have been sent. Errors on an established connection (reset,
// EOF, response-header timeout) are not dial errors.
func isDialError(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// attemptWriter is how Handler and a backend's ErrorHandler talk without a
// context value: Handler passes it as the ResponseWriter, and ErrorHandler sets
// retry instead of writing a 502 when the attempt may be retried.
type attemptWriter struct {
	http.ResponseWriter
	retryable bool             // this attempt may be retried
	retry     bool             // set by ErrorHandler: retry, nothing was written
	last      *metrics.Backend // set with retry: the backend whose attempt failed
}

// Unwrap lets http.ResponseController (used by ReverseProxy to flush and
// hijack) reach the underlying writer.
func (a *attemptWriter) Unwrap() http.ResponseWriter { return a.ResponseWriter }

var attemptWriters = sync.Pool{New: func() any { return new(attemptWriter) }}

// Handler routes each request to a backend chosen by its Selector.
type Handler struct {
	pool    *pool.Pool
	sel     Selector
	sess    config.Session
	retry   config.Retry
	m       *metrics.Metrics
	routing prometheus.Histogram
}

// NewHandler returns a Handler reading backends from p and choosing with sel.
// m receives the routing, retry, failover and no-backend metrics; if nil they
// go to a private registry.
func NewHandler(p *pool.Pool, sel Selector, sess config.Session, retry config.Retry, m *metrics.Metrics) *Handler {
	m = discardMetrics(m)
	return &Handler{pool: p, sel: sel, sess: sess, retry: retry, m: m, routing: m.Routing()}
}

// ServeHTTP extracts the session key, loads the snapshot, selects a routable
// backend, and calls its proxy. If that attempt fails with a dial error and
// the request is retryable, it retries once on the next routable backend.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := requestID(r)
	key := sessionKey(w, r, h.sess.SetCookie)

	snap := h.pool.Load()
	// lb_routing_decision_seconds times Select and nothing else: key
	// extraction and the snapshot load are before the first clock read, and
	// the error check and everything upstream are after the second.
	t0 := time.Now()
	b, failover, err := h.sel.Select(snap, key)
	h.routing.Observe(time.Since(t0).Seconds())
	if err != nil {
		h.m.NoBackendAvailable()
		w.Header().Set(headerRequestID, id)
		http.Error(w, "no backend available", http.StatusServiceUnavailable)
		return
	}
	if failover {
		h.m.Failover()
	}

	aw := attemptWriters.Get().(*attemptWriter)
	*aw = attemptWriter{ResponseWriter: w, retryable: h.retryable(r)}
	b.Handler.ServeHTTP(aw, r)
	if aw.retry {
		// At most one retry: the second attempt is never retryable. Reload so
		// the retry is dispatched on the freshest health view.
		aw.retry, aw.retryable = false, false
		if b2, err := h.sel.Retry(h.pool.Load(), key, b.ID); err == nil {
			h.m.Retry()
			b2.Handler.ServeHTTP(aw, r)
		} else {
			aw.last.Request(http.StatusBadGateway)
			w.Header().Set(headerRequestID, id)
			w.WriteHeader(http.StatusBadGateway)
		}
	}
	*aw = attemptWriter{}
	attemptWriters.Put(aw)
}

// retryable reports whether r may be retried after a dial error: retry is on,
// the method is allowed (idempotent by default), and there is no body. With
// ContentLength 0, ReverseProxy sends no body upstream, so nothing of r is
// consumed by the first attempt. Requests with a body are never retried: the
// Transport closes the body on error, and buffering it is out of scope.
func (h *Handler) retryable(r *http.Request) bool {
	if !h.retry.Enabled || r.ContentLength != 0 {
		return false
	}
	for _, m := range h.retry.Methods {
		if m == r.Method {
			return true
		}
	}
	return false
}

// requestID returns r's X-Request-ID, generating and setting one if it is
// missing. When the header is present it does not allocate.
func requestID(r *http.Request) string {
	if id := r.Header.Get(headerRequestID); id != "" {
		return id
	}
	id := newRequestID()
	r.Header.Set(headerRequestID, id)
	return id
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read does not fail on supported platforms
	return hex.EncodeToString(b[:])
}

// Serve serves h on ln until ctx is cancelled, then stops accepting and drains
// in-flight requests for up to timeout.
func Serve(ctx context.Context, ln net.Listener, h http.Handler, timeout time.Duration) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	sctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
		return err
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

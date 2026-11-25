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

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/hashring"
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
}

// NewSnapshot builds a snapshot whose backends each carry their own
// ReverseProxy, all sharing tr, plus a hash ring with opts.VNodes points per
// backend. This is the only place the ring is built; the request path only
// reads it. Every backend starts UP.
func NewSnapshot(backends []config.Backend, tr http.RoundTripper, opts Options) (*pool.Snapshot, error) {
	report := opts.Report
	if report == nil {
		report = func(string) {}
	}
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
			Handler: newBackendProxy(cb.ID, target, tr, opts.Debug, report),
		})
		ids = append(ids, cb.ID)
	}
	ring, err := hashring.New(ids, opts.VNodes)
	if err != nil {
		return nil, err
	}
	return pool.NewSnapshot(built, ring), nil
}

func newBackendProxy(id string, target *url.URL, tr http.RoundTripper, debug bool, report func(string)) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// Overwrites any client-supplied X-Forwarded-* rather than appending.
			r.SetXForwarded()
		},
		Transport: tr,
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
			return nil
		},
		// r is the inbound request. ReverseProxy has written nothing to w when
		// this runs: headers and 1xx are only forwarded once a response starts.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil { // not the client going away
				report(id)
				if aw, ok := w.(*attemptWriter); ok && aw.retryable && isDialError(err) {
					aw.retry = true // Handler retries on another backend; write nothing
					return
				}
			}
			w.Header().Set(headerRequestID, r.Header.Get(headerRequestID))
			w.WriteHeader(http.StatusBadGateway)
		},
	}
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
	retryable bool // this attempt may be retried
	retry     bool // set by ErrorHandler: retry, nothing was written
}

// Unwrap lets http.ResponseController (used by ReverseProxy to flush and
// hijack) reach the underlying writer.
func (a *attemptWriter) Unwrap() http.ResponseWriter { return a.ResponseWriter }

var attemptWriters = sync.Pool{New: func() any { return new(attemptWriter) }}

// Handler routes each request to a backend chosen by its Selector.
type Handler struct {
	pool  *pool.Pool
	sel   Selector
	sess  config.Session
	retry config.Retry
}

// NewHandler returns a Handler reading backends from p and choosing with sel.
func NewHandler(p *pool.Pool, sel Selector, sess config.Session, retry config.Retry) *Handler {
	return &Handler{pool: p, sel: sel, sess: sess, retry: retry}
}

// ServeHTTP extracts the session key, loads the snapshot, selects a routable
// backend, and calls its proxy. If that attempt fails with a dial error and
// the request is retryable, it retries once on the next routable backend.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := requestID(r)
	key := sessionKey(w, r, h.sess.SetCookie)

	snap := h.pool.Load()
	b, err := h.sel.Select(snap, key)
	if err != nil {
		w.Header().Set(headerRequestID, id)
		http.Error(w, "no backend available", http.StatusServiceUnavailable)
		return
	}

	aw := attemptWriters.Get().(*attemptWriter)
	*aw = attemptWriter{ResponseWriter: w, retryable: h.retryable(r)}
	b.Handler.ServeHTTP(aw, r)
	if aw.retry {
		// At most one retry: the second attempt is never retryable. Reload so
		// the retry is dispatched on the freshest health view.
		aw.retry, aw.retryable = false, false
		if b2, err := h.sel.Retry(h.pool.Load(), key, b.ID); err == nil {
			b2.Handler.ServeHTTP(aw, r)
		} else {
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

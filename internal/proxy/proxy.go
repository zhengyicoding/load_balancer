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

// NewSnapshot builds a snapshot whose backends each carry their own
// ReverseProxy, all sharing tr, plus a hash ring with vnodes points per backend.
// This is the only place the ring is built; the request path only reads it.
// When debug is true, responses get X-Backend-ID.
func NewSnapshot(backends []config.Backend, tr http.RoundTripper, debug bool, vnodes int) (*pool.Snapshot, error) {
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
			Handler: newBackendProxy(cb.ID, target, tr, debug),
		})
		ids = append(ids, cb.ID)
	}
	ring, err := hashring.New(ids, vnodes)
	if err != nil {
		return nil, err
	}
	return pool.NewSnapshot(built, ring), nil
}

func newBackendProxy(id string, target *url.URL, tr http.RoundTripper, debug bool) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// Overwrites any client-supplied X-Forwarded-* rather than appending.
			r.SetXForwarded()
		},
		Transport: tr,
		ModifyResponse: func(resp *http.Response) error {
			// Set (not Add) so a backend-supplied value can't duplicate ours.
			resp.Header.Set(headerRequestID, resp.Request.Header.Get(headerRequestID))
			if debug {
				resp.Header.Set(headerBackendID, id)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			w.Header().Set(headerRequestID, r.Header.Get(headerRequestID))
			w.WriteHeader(http.StatusBadGateway)
		},
	}
}

// Handler routes each request to a backend chosen by its Selector.
type Handler struct {
	pool *pool.Pool
	sel  Selector
	sess config.Session
}

// NewHandler returns a Handler reading backends from p and choosing with sel.
func NewHandler(p *pool.Pool, sel Selector, sess config.Session) *Handler {
	return &Handler{pool: p, sel: sel, sess: sess}
}

// ServeHTTP extracts the session key, loads the snapshot, selects a backend,
// and calls its proxy.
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
	b.Handler.ServeHTTP(w, r)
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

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
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

const (
	headerRequestID = "X-Request-ID"
	headerBackendID = "X-Backend-ID"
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
// ReverseProxy, all sharing tr. When debug is true, responses get X-Backend-ID.
func NewSnapshot(backends []config.Backend, tr http.RoundTripper, debug bool) (*pool.Snapshot, error) {
	built := make([]pool.Backend, 0, len(backends))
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
	}
	return pool.NewSnapshot(built), nil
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
}

// NewHandler returns a Handler reading backends from p and choosing with sel.
func NewHandler(p *pool.Pool, sel Selector) *Handler {
	return &Handler{pool: p, sel: sel}
}

// ServeHTTP loads the snapshot, selects a backend, and calls its proxy.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get(headerRequestID)
	if id == "" {
		id = newRequestID()
		r.Header.Set(headerRequestID, id)
	}

	snap := h.pool.Load()
	b, err := h.sel.Select(snap, "") // session key arrives in M3
	if err != nil {
		w.Header().Set(headerRequestID, id)
		http.Error(w, "no backend available", http.StatusServiceUnavailable)
		return
	}
	b.Handler.ServeHTTP(w, r)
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

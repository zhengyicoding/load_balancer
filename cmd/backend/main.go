// Command backend is the test backend used by integration and failover tests.
//
// It echoes its ID and the session key it received, serves /healthz, and has
// fault toggles under /admin/. It never sends X-Backend-ID; only the LB does,
// in debug mode.
//
// BACKEND_ADMIN=false (or -admin=false) disables the fault toggles: /admin/
// answers 404. The AWS deployment (M9) sets it, because there the backends are
// reachable through a public LB and anyone could otherwise mark them failing.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const maxSlowMS = 60000

func main() {
	id := flag.String("id", os.Getenv("BACKEND_ID"), "backend ID (or BACKEND_ID)")
	addr := flag.String("addr", envOr("BACKEND_ADDR", ":9000"), "listen address (or BACKEND_ADDR)")
	admin := flag.Bool("admin", envOr("BACKEND_ADMIN", "true") != "false", "enable the /admin/ fault toggles (or BACKEND_ADMIN=false to disable)")
	flag.Parse()
	if *id == "" {
		log.Fatal("backend: -id (or BACKEND_ID) is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{Addr: *addr, Handler: newHandler(*id, *admin), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Printf("backend %s listening on %s (admin=%v)", *id, *addr, *admin)

	select {
	case err := <-errc:
		log.Fatal(err)
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// backend holds the fault-injection state.
type backend struct {
	id     string
	failed atomic.Bool
	slowMS atomic.Int64
}

// newHandler builds the backend's HTTP handler. With admin false, every
// /admin/ path answers 404 instead of reaching a fault toggle (or the echo).
func newHandler(id string, admin bool) http.Handler {
	b := &backend{id: id}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", b.slowed(b.healthz))
	if admin {
		mux.HandleFunc("/admin/fail", postOnly(b.fail))
		mux.HandleFunc("/admin/slow", postOnly(b.slow))
		mux.HandleFunc("/admin/recover", postOnly(b.recover))
	} else {
		mux.Handle("/admin/", http.NotFoundHandler())
	}
	mux.HandleFunc("/", b.slowed(b.echo))
	return mux
}

func postOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h(w, r)
	}
}

// slowed applies the /admin/slow delay, abandoning it if the client goes away.
func (b *backend) slowed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ms := b.slowMS.Load(); ms > 0 {
			t := time.NewTimer(time.Duration(ms) * time.Millisecond)
			defer t.Stop()
			select {
			case <-t.C:
			case <-r.Context().Done():
				return
			}
		}
		next(w, r)
	}
}

func (b *backend) healthz(w http.ResponseWriter, _ *http.Request) {
	if b.failed.Load() {
		http.Error(w, "failing", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write([]byte("ok"))
}

func (b *backend) echo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"id":          b.id,
		"session_key": sessionKey(r),
	})
}

func (b *backend) fail(w http.ResponseWriter, _ *http.Request) {
	b.failed.Store(true)
	w.WriteHeader(http.StatusNoContent)
}

func (b *backend) slow(w http.ResponseWriter, r *http.Request) {
	ms, err := strconv.Atoi(r.URL.Query().Get("ms"))
	if err != nil || ms < 0 || ms > maxSlowMS {
		http.Error(w, "ms must be an integer in 0-"+strconv.Itoa(maxSlowMS), http.StatusBadRequest)
		return
	}
	b.slowMS.Store(int64(ms))
	w.WriteHeader(http.StatusNoContent)
}

func (b *backend) recover(w http.ResponseWriter, _ *http.Request) {
	b.failed.Store(false)
	b.slowMS.Store(0)
	w.WriteHeader(http.StatusNoContent)
}

// sessionKey mirrors the LB's priority: LB_SESSION cookie, X-Session-ID header,
// then client IP. Behind the LB, RemoteAddr is the LB itself, so the client IP
// is the first X-Forwarded-For entry; RemoteAddr is only the last resort.
func sessionKey(r *http.Request) string {
	if c, err := r.Cookie("LB_SESSION"); err == nil && c.Value != "" {
		return c.Value
	}
	if v := r.Header.Get("X-Session-ID"); v != "" {
		return v
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if first = strings.TrimSpace(first); first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

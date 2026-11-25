// Package pool holds the backend set as immutable snapshots swapped atomically.
//
// A Snapshot is never mutated after construction. Anything that changes the
// backend set (health in M4, discovery in M6) builds a new Snapshot, including
// fresh per-backend handlers, and stores it with Pool.Store.
package pool

import (
	"net/http"
	"net/url"
	"sync/atomic"
)

// Backend is one upstream. All fields are read-only once in a Snapshot.
type Backend struct {
	ID   string
	Addr string   // host:port
	URL  *url.URL // http://Addr
	// Handler proxies a request to this backend. It is built together with the
	// snapshot so the request path needs no per-request construction or lookup.
	Handler http.Handler
}

// Snapshot is an immutable set of backends.
type Snapshot struct {
	Backends []Backend
}

// NewSnapshot copies backends into a new Snapshot.
func NewSnapshot(backends []Backend) *Snapshot {
	return &Snapshot{Backends: append([]Backend(nil), backends...)}
}

// Pool publishes the current Snapshot lock-free.
type Pool struct {
	cur atomic.Pointer[Snapshot]
}

// New returns a Pool holding s.
func New(s *Snapshot) *Pool {
	p := &Pool{}
	p.cur.Store(s)
	return p
}

// Load returns the current snapshot. Callers must not modify it.
func (p *Pool) Load() *Snapshot { return p.cur.Load() }

// Store atomically replaces the current snapshot.
func (p *Pool) Store(s *Snapshot) { p.cur.Store(s) }

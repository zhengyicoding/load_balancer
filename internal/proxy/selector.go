// Package proxy implements the reverse proxy, backend selection, session key
// extraction and the single retry on dial-phase errors.
package proxy

import (
	"errors"
	"sync/atomic"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// ErrNoBackends is returned by a Selector when no routable backend is left.
var ErrNoBackends = errors.New("no backends available")

// Selector picks a backend from an immutable snapshot, skipping backends that
// are not routable (DOWN or RECOVERING). It is called on its own, separately
// from proxying, so M5 can time it for lb_routing_decision_seconds. key is the
// session key; selectors that don't use affinity ignore it.
type Selector interface {
	Select(snap *pool.Snapshot, key string) (*pool.Backend, error)
	// Retry picks the backend for the single retry after a dial error on the
	// backend called failedID: the next routable backend other than failedID.
	Retry(snap *pool.Snapshot, key, failedID string) (*pool.Backend, error)
}

// RoundRobin cycles through the snapshot's routable backends without locking.
type RoundRobin struct {
	n atomic.Uint64
}

// Select implements Selector. The key is ignored.
func (r *RoundRobin) Select(snap *pool.Snapshot, _ string) (*pool.Backend, error) {
	return pick(snap, r.n.Add(1)-1, "")
}

// Retry implements Selector. It does not advance the rotation, so retries
// don't skew which backend later requests start from.
func (r *RoundRobin) Retry(snap *pool.Snapshot, _, failedID string) (*pool.Backend, error) {
	return pick(snap, r.n.Load(), failedID)
}

// pick returns the first routable backend not called skip, starting at index
// start (mod len) and wrapping.
func pick(snap *pool.Snapshot, start uint64, skip string) (*pool.Backend, error) {
	if snap == nil || snap.NumRoutable() == 0 {
		return nil, ErrNoBackends
	}
	n := uint64(len(snap.Backends))
	for k := uint64(0); k < n; k++ {
		i := (start + k) % n
		if snap.Routable(int(i)) && snap.Backends[i].ID != skip {
			return &snap.Backends[i], nil
		}
	}
	return nil, ErrNoBackends
}

// HashRing routes each key to the first routable owner clockwise of the key's
// point on the snapshot's consistent-hash ring. A key whose owner is routable
// never moves; a key whose owner is not goes to the next routable backend
// clockwise. It holds no state: the ring is built with the snapshot, never here.
type HashRing struct{}

// Select implements Selector.
func (HashRing) Select(snap *pool.Snapshot, key string) (*pool.Backend, error) {
	return walk(snap, key, "")
}

// Retry implements Selector. Select returned the first routable owner
// clockwise, so skipping it yields the next routable backend clockwise after
// it: the same backend the key moves to once failedID is marked DOWN.
func (HashRing) Retry(snap *pool.Snapshot, key, failedID string) (*pool.Backend, error) {
	return walk(snap, key, failedID)
}

// walk returns the first backend clockwise of key's point that is routable and
// not called skip. Next jumps to the next run of points with a different
// owner, so ring.Len() steps cover a full lap and visit every owner.
func walk(snap *pool.Snapshot, key, skip string) (*pool.Backend, error) {
	if snap == nil || snap.Ring == nil || snap.NumRoutable() == 0 {
		return nil, ErrNoBackends
	}
	ring := snap.Ring
	p := ring.Lookup(hashring.Hash(key))
	for n := ring.Len(); n > 0; n-- {
		i := ring.Owner(p)
		if snap.Routable(i) && snap.Backends[i].ID != skip {
			return &snap.Backends[i], nil
		}
		p = ring.Next(p)
	}
	return nil, ErrNoBackends
}

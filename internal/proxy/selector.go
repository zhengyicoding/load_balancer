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
// are not selectable: not routable (DOWN or RECOVERING), unless the snapshot
// is in panic mode, where every admitted backend is selectable (M8.5). It is called on its own, separately
// from proxying, so Handler times it alone for lb_routing_decision_seconds. key is the
// session key; selectors that don't use affinity ignore it.
type Selector interface {
	// Select returns the backend for key. failover reports that the backend
	// the selector would normally pick (the key's ring owner, or the
	// round-robin slot) was not routable and was skipped.
	Select(snap *pool.Snapshot, key string) (b *pool.Backend, failover bool, err error)
	// Retry picks the backend for the single retry after a dial error on the
	// backend called failedID: the next routable backend other than failedID.
	Retry(snap *pool.Snapshot, key, failedID string) (*pool.Backend, error)
}

// RoundRobin cycles through the snapshot's selectable backends without
// locking: the routable ones, or in panic mode every admitted one.
type RoundRobin struct {
	n atomic.Uint64
}

// Select implements Selector. The key is ignored.
func (r *RoundRobin) Select(snap *pool.Snapshot, _ string) (*pool.Backend, bool, error) {
	return pick(snap, r.n.Add(1)-1, "", false)
}

// Retry implements Selector. It does not advance the rotation, so retries
// don't skew which backend later requests start from. It prefers a routable
// backend; in panic mode with none left, any other admitted one.
func (r *RoundRobin) Retry(snap *pool.Snapshot, _, failedID string) (*pool.Backend, error) {
	start := r.n.Load()
	b, _, err := pick(snap, start, failedID, true)
	if err != nil && snap != nil && snap.Panic() {
		b, _, err = pick(snap, start, failedID, false)
	}
	return b, err
}

// usable is the per-backend test of walk and pick: routable, or selectable
// (routable, or admitted in panic mode).
func usable(snap *pool.Snapshot, i int, routableOnly bool) bool {
	if routableOnly {
		return snap.Routable(i)
	}
	return snap.Selectable(i)
}

// pick returns the first backend that is usable that is not called skip,
// starting at index start (mod len) and wrapping. skipped reports that a
// backend failing ok was passed over to get there (a backend skipped for
// being skip is not).
func pick(snap *pool.Snapshot, start uint64, skip string, routableOnly bool) (b *pool.Backend, skipped bool, err error) {
	if snap == nil || snap.NumSelectable() == 0 {
		return nil, false, ErrNoBackends
	}
	n := uint64(len(snap.Backends))
	for k := uint64(0); k < n; k++ {
		i := (start + k) % n
		if !usable(snap, int(i), routableOnly) {
			skipped = true
		} else if snap.Backends[i].ID != skip {
			return &snap.Backends[i], skipped, nil
		}
	}
	return nil, false, ErrNoBackends
}

// HashRing routes each key to the first selectable owner clockwise of the
// key's point on the snapshot's consistent-hash ring. Selectable means
// routable (UP or SUSPECT), or, in panic mode, admitted whatever its health.
// A key whose owner is routable never moves; a key whose owner is not goes to
// the next routable backend clockwise, except in panic mode, where it stays
// on its (admitted) owner. It holds no state: the ring is built with the
// snapshot, never here.
type HashRing struct{}

// Select implements Selector.
func (HashRing) Select(snap *pool.Snapshot, key string) (*pool.Backend, bool, error) {
	return walk(snap, key, "", false)
}

// Retry implements Selector: the next routable backend clockwise other than
// failedID. Outside panic, Select returned the first routable owner, so this
// is the backend the key moves to once failedID is marked DOWN. In panic
// mode the first attempt ignored health; the retry follows it (the dial just
// failed, so health is the best evidence) and falls back to the next admitted
// backend only if no other backend is routable.
func (HashRing) Retry(snap *pool.Snapshot, key, failedID string) (*pool.Backend, error) {
	b, _, err := walk(snap, key, failedID, true)
	if err != nil && snap != nil && snap.Panic() {
		b, _, err = walk(snap, key, failedID, false)
	}
	return b, err
}

// walk returns the first backend clockwise of key's point that is usable
// and that is not called skip. Next jumps to the next run of points with a
// different owner, so ring.Len() steps cover a full lap and visit every
// owner. skipped reports that an unusable backend was passed over (a
// backend skipped for being skip is not).
func walk(snap *pool.Snapshot, key, skip string, routableOnly bool) (b *pool.Backend, skipped bool, err error) {
	if snap == nil || snap.Ring == nil || snap.NumSelectable() == 0 {
		return nil, false, ErrNoBackends
	}
	ring := snap.Ring
	p := ring.Lookup(hashring.Hash(key))
	for n := ring.Len(); n > 0; n-- {
		i := ring.Owner(p)
		if !usable(snap, i, routableOnly) {
			skipped = true
		} else if snap.Backends[i].ID != skip {
			return &snap.Backends[i], skipped, nil
		}
		p = ring.Next(p)
	}
	return nil, false, ErrNoBackends
}

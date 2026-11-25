// Package proxy implements the reverse proxy and backend selection.
//
// Session key extraction lives here too, and retry will in M4.
package proxy

import (
	"errors"
	"sync/atomic"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// ErrNoBackends is returned by a Selector when the snapshot has nothing to pick.
var ErrNoBackends = errors.New("no backends available")

// Selector picks a backend from an immutable snapshot. It is called on its own,
// separately from proxying, so M5 can time it for lb_routing_decision_seconds.
// key is the session key; selectors that don't use affinity ignore it.
type Selector interface {
	Select(snap *pool.Snapshot, key string) (*pool.Backend, error)
}

// RoundRobin cycles through the snapshot's backends without locking.
type RoundRobin struct {
	n atomic.Uint64
}

// Select implements Selector. The key is ignored.
func (r *RoundRobin) Select(snap *pool.Snapshot, _ string) (*pool.Backend, error) {
	if snap == nil || len(snap.Backends) == 0 {
		return nil, ErrNoBackends
	}
	i := (r.n.Add(1) - 1) % uint64(len(snap.Backends))
	return &snap.Backends[i], nil
}

// HashRing routes each key to its owner on the snapshot's consistent-hash ring.
// It holds no state: the ring is built with the snapshot, never here.
type HashRing struct{}

// Select implements Selector.
func (HashRing) Select(snap *pool.Snapshot, key string) (*pool.Backend, error) {
	if snap == nil || len(snap.Backends) == 0 || snap.Ring == nil {
		return nil, ErrNoBackends
	}
	ring := snap.Ring
	return &snap.Backends[ring.Owner(ring.Lookup(hashring.Hash(key)))], nil
}

package hashring

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/cespare/xxhash/v2"
)

// Hash returns the ring position of a session key.
func Hash(key string) uint64 { return xxhash.Sum64String(key) }

// Ring is an immutable consistent-hash ring. Positions returned by Lookup and
// Next are indices into the ring's points; Owner maps a position to the index
// of a backend in the ids slice passed to New.
type Ring struct {
	points []uint64 // sorted ascending, no duplicates
	owners []int32  // owners[p] = backend index of points[p]
	next   []int32  // next[p] = first position clockwise of p with a different owner
	ids    []string
}

// New builds a ring with vnodes points per id. ids must be non-empty and
// unique; their order does not affect which id owns which key.
func New(ids []string, vnodes int) (*Ring, error) {
	return build(ids, vnodes, xxhash.Sum64)
}

type point struct {
	h     uint64
	owner int32
}

func build(ids []string, vnodes int, hash func([]byte) uint64) (*Ring, error) {
	if len(ids) == 0 {
		return nil, errors.New("hashring: no backends")
	}
	if vnodes < 1 {
		return nil, fmt.Errorf("hashring: vnodes must be >= 1, got %d", vnodes)
	}
	if len(ids) > math.MaxInt32 || vnodes > math.MaxInt32/len(ids) {
		return nil, errors.New("hashring: too many points")
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return nil, errors.New("hashring: empty backend id")
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("hashring: duplicate backend id %q", id)
		}
		seen[id] = struct{}{}
	}

	pts := make([]point, 0, len(ids)*vnodes)
	var buf []byte
	for i, id := range ids {
		for v := 0; v < vnodes; v++ {
			buf = append(buf[:0], id...)
			buf = append(buf, 0)
			buf = strconv.AppendInt(buf, int64(v), 10)
			pts = append(pts, point{h: hash(buf), owner: int32(i)})
		}
	}

	// Sort by (hash, id) so that on a collision the smallest id comes first and
	// wins, independent of the order ids were given in.
	slices.SortFunc(pts, func(a, b point) int {
		if a.h != b.h {
			if a.h < b.h {
				return -1
			}
			return 1
		}
		switch ia, ib := ids[a.owner], ids[b.owner]; {
		case ia < ib:
			return -1
		case ia > ib:
			return 1
		}
		return 0
	})
	pts = slices.CompactFunc(pts, func(a, b point) bool { return a.h == b.h })

	r := &Ring{
		points: make([]uint64, len(pts)),
		owners: make([]int32, len(pts)),
		next:   make([]int32, len(pts)),
		ids:    slices.Clone(ids),
	}
	for p, pt := range pts {
		r.points[p] = pt.h
		r.owners[p] = pt.owner
	}
	r.fillNext()
	return r, nil
}

// fillNext computes next[] in one backward pass around the ring. If p's
// successor has a different owner, next[p] is the successor; otherwise p and
// its successor share an owner, so next[p] = next[successor]. Starting the pass
// at a position whose successor differs means every successor is already
// filled in by the time it is needed, including across the wrap past 0.
func (r *Ring) fillNext() {
	n := len(r.points)
	// If no position has a differently owned successor, there is one owner and
	// every position maps to itself.
	start := -1
	for p := 0; p < n; p++ {
		if r.owners[(p+1)%n] != r.owners[p] {
			start = p
			break
		}
	}
	if start < 0 {
		for p := range r.next {
			r.next[p] = int32(p)
		}
		return
	}
	for k := 0; k < n; k++ {
		p := (start - k + n) % n
		succ := (p + 1) % n
		if r.owners[succ] != r.owners[p] {
			r.next[p] = int32(succ)
		} else {
			r.next[p] = r.next[succ]
		}
	}
}

// Lookup returns the position of the first point at or clockwise of h.
func (r *Ring) Lookup(h uint64) int {
	p, _ := slices.BinarySearch(r.points, h)
	if p == len(r.points) {
		return 0
	}
	return p
}

// Owner returns the backend index that owns position p.
func (r *Ring) Owner(p int) int { return int(r.owners[p]) }

// Next returns the first position clockwise of p whose owner differs from
// Owner(p). With a single backend it returns p.
func (r *Ring) Next(p int) int { return int(r.next[p]) }

// ID returns the id of backend index i.
func (r *Ring) ID(i int) string { return r.ids[i] }

// Len returns the number of points on the ring.
func (r *Ring) Len() int { return len(r.points) }

// Backends returns the number of backends on the ring.
func (r *Ring) Backends() int { return len(r.ids) }

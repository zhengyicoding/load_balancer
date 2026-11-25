package hashring

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func ids(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("b%d", i)
	}
	return out
}

// randKeys returns n LB_SESSION-shaped keys (32 hex chars) from a fixed seed.
func randKeys(n int, seed uint64) []string {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%016x%016x", rng.Uint64(), rng.Uint64())
	}
	return out
}

func ownerID(r *Ring, key string) string { return r.ID(r.Owner(r.Lookup(Hash(key)))) }

func TestNewErrors(t *testing.T) {
	tests := []struct {
		name   string
		ids    []string
		vnodes int
	}{
		{"no ids", nil, 150},
		{"zero vnodes", []string{"a"}, 0},
		{"negative vnodes", []string{"a"}, -1},
		{"empty id", []string{"a", ""}, 150},
		{"duplicate id", []string{"a", "b", "a"}, 150},
		{"too many points", []string{"a", "b"}, math.MaxInt32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.ids, tt.vnodes); err == nil {
				t.Fatal("New succeeded, want error")
			}
		})
	}
}

func TestNewShape(t *testing.T) {
	tests := []struct {
		n, vnodes int
	}{{1, 1}, {1, 150}, {5, 150}, {50, 150}, {3, 1000}}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("n=%d/v=%d", tt.n, tt.vnodes), func(t *testing.T) {
			r, err := New(ids(tt.n), tt.vnodes)
			if err != nil {
				t.Fatal(err)
			}
			// Real collisions are ~1e-12 likely at these sizes; none expected.
			if r.Len() != tt.n*tt.vnodes {
				t.Errorf("Len = %d, want %d", r.Len(), tt.n*tt.vnodes)
			}
			if r.Backends() != tt.n {
				t.Errorf("Backends = %d, want %d", r.Backends(), tt.n)
			}
			if !slices.IsSorted(r.points) {
				t.Error("points not sorted")
			}
		})
	}
}

// fakeHash maps each vnode key to a fixed value so tests control the layout.
func fakeHash(m map[string]uint64) func([]byte) uint64 {
	return func(b []byte) uint64 {
		v, ok := m[string(b)]
		if !ok {
			panic("unexpected vnode key " + fmt.Sprintf("%q", b))
		}
		return v
	}
}

func TestLookupWrapAround(t *testing.T) {
	// Points: a@100, b@200, c@300.
	h := fakeHash(map[string]uint64{"a\x000": 100, "b\x000": 200, "c\x000": 300})
	r, err := build([]string{"a", "b", "c"}, 1, h)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		h    uint64
		want string
	}{
		{0, "a"},
		{99, "a"},
		{100, "a"}, // exactly on a point
		{101, "b"},
		{200, "b"},
		{299, "c"},
		{300, "c"},
		{301, "a"}, // past the largest point wraps to the first
		{math.MaxUint64, "a"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.h), func(t *testing.T) {
			if got := r.ID(r.Owner(r.Lookup(tt.h))); got != tt.want {
				t.Errorf("Lookup(%d) owner = %q, want %q", tt.h, got, tt.want)
			}
		})
	}
}

func TestCollisionTiebreak(t *testing.T) {
	// a and b collide at 100; the smaller id must win regardless of order.
	m := map[string]uint64{"a\x000": 100, "b\x000": 100, "c\x000": 200}
	tests := []struct {
		name string
		ids  []string
	}{
		{"abc", []string{"a", "b", "c"}},
		{"cba", []string{"c", "b", "a"}},
		{"bca", []string{"b", "c", "a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := build(tt.ids, 1, fakeHash(m))
			if err != nil {
				t.Fatal(err)
			}
			if r.Len() != 2 {
				t.Fatalf("Len = %d, want 2 (collision dropped)", r.Len())
			}
			if got := r.ID(r.Owner(r.Lookup(50))); got != "a" {
				t.Errorf("collided point owner = %q, want a", got)
			}
		})
	}
	// Removing the winner hands the point to the other id.
	r, err := build([]string{"b", "c"}, 1, fakeHash(m))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.ID(r.Owner(r.Lookup(50))); got != "b" {
		t.Errorf("after removing a, owner = %q, want b", got)
	}
}

func TestOrderIndependent(t *testing.T) {
	base := ids(10)
	shuffled := slices.Clone(base)
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(shuffled), func(i, j int) {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	})
	r1, err := New(base, 150)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := New(shuffled, 150)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range randKeys(10000, 7) {
		if a, b := ownerID(r1, k), ownerID(r2, k); a != b {
			t.Fatalf("key %s: owner %q vs %q depends on id order", k, a, b)
		}
	}
}

func TestNext(t *testing.T) {
	tests := []struct {
		name      string
		n, vnodes int
	}{
		{"single backend", 1, 150},
		{"two backends one vnode", 2, 1},
		{"two backends", 2, 150},
		{"many", 20, 150},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := New(ids(tt.n), tt.vnodes)
			if err != nil {
				t.Fatal(err)
			}
			for p := 0; p < r.Len(); p++ {
				q := r.Next(p)
				if tt.n == 1 {
					if q != p {
						t.Fatalf("Next(%d) = %d, want itself with one backend", p, q)
					}
					continue
				}
				if r.Owner(q) == r.Owner(p) {
					t.Fatalf("Next(%d) = %d has the same owner", p, q)
				}
				// Every position strictly between p and q (clockwise) shares p's owner.
				for s := (p + 1) % r.Len(); s != q; s = (s + 1) % r.Len() {
					if r.Owner(s) != r.Owner(p) {
						t.Fatalf("Next(%d) = %d skipped differently owned position %d", p, q, s)
					}
				}
			}
		})
	}
}

func TestNextVisitsAllBackends(t *testing.T) {
	r, err := New(ids(10), 150)
	if err != nil {
		t.Fatal(err)
	}
	p := r.Lookup(Hash("some-key"))
	seen := map[int]bool{}
	for i := 0; i < r.Len() && len(seen) < r.Backends(); i++ {
		seen[r.Owner(p)] = true
		p = r.Next(p)
	}
	if len(seen) != r.Backends() {
		t.Fatalf("walking Next reached %d backends, want %d", len(seen), r.Backends())
	}
}

func TestSameKeySameBackend(t *testing.T) {
	r, err := New(ids(10), 150)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range randKeys(5, 3) {
		want := ownerID(r, k)
		for i := 0; i < 10000; i++ {
			if got := ownerID(r, k); got != want {
				t.Fatalf("key %s call %d: %q, want %q", k, i, got, want)
			}
		}
	}
}

// TestPropertyMembershipChange is the M3 property test: removing a backend only
// moves keys that were on it, and adding one only moves keys onto it.
func TestPropertyMembershipChange(t *testing.T) {
	keys := randKeys(100000, 42)
	for _, n := range []int{2, 5, 20, 50} {
		for _, vnodes := range []int{1, 150} {
			for seed := uint64(1); seed <= 3; seed++ {
				t.Run(fmt.Sprintf("n=%d/v=%d/seed=%d", n, vnodes, seed), func(t *testing.T) {
					rng := rand.New(rand.NewPCG(seed, uint64(n)))
					all := ids(n)
					before, err := New(all, vnodes)
					if err != nil {
						t.Fatal(err)
					}

					// Remove a random backend.
					x := rng.IntN(n)
					removed := all[x]
					rest := slices.Delete(slices.Clone(all), x, x+1)
					after, err := New(rest, vnodes)
					if err != nil {
						t.Fatal(err)
					}
					for _, k := range keys {
						old, cur := ownerID(before, k), ownerID(after, k)
						if old != removed && old != cur {
							t.Fatalf("remove %s: key %s moved %s -> %s", removed, k, old, cur)
						}
						if cur == removed {
							t.Fatalf("remove %s: key %s still on removed backend", removed, k)
						}
					}

					// Add a new backend at a random index.
					added := fmt.Sprintf("new-%d", seed)
					grown := slices.Insert(slices.Clone(all), rng.IntN(n+1), added)
					after, err = New(grown, vnodes)
					if err != nil {
						t.Fatal(err)
					}
					for _, k := range keys {
						old, cur := ownerID(before, k), ownerID(after, k)
						if cur != old && cur != added {
							t.Fatalf("add %s: key %s moved %s -> %s", added, k, old, cur)
						}
					}
				})
			}
		}
	}
}

func BenchmarkLookup(b *testing.B) {
	keys := randKeys(1<<14, 9)
	for _, n := range []int{5, 10, 20, 50} {
		r, err := New(ids(n), 150) // config default
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			var sink int
			for i := 0; b.Loop(); i++ {
				sink += r.Owner(r.Lookup(Hash(keys[i&(len(keys)-1)])))
			}
			_ = sink
		})
	}
}

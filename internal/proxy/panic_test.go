package proxy

import (
	"fmt"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// owner is the key's ring owner, ignoring health.
func owner(snap *pool.Snapshot, key string) int {
	return snap.Ring.Owner(snap.Ring.Lookup(hashring.Hash(key)))
}

// panicOracle walks the ring one point at a time and returns the first owner
// that passes ok and is not skip, or -1.
func panicOracle(snap *pool.Snapshot, key, skip string, ok func(int) bool) int {
	ring := snap.Ring
	p := ring.Lookup(hashring.Hash(key))
	for n := 0; n < ring.Len(); n++ {
		i := ring.Owner((p + n) % ring.Len())
		if ok(i) && snap.Backends[i].ID != skip {
			return i
		}
	}
	return -1
}

// TestHashRingPanic: in panic, Select returns the key's ring owner whatever
// its health if it is admitted, else the next admitted backend clockwise;
// it never returns an unadmitted one. Outside panic it is the M4 walk.
// Retry prefers the next routable backend and falls back to the next
// admitted one only in panic with no other routable backend.
func TestHashRingPanic(t *testing.T) {
	U, S, D, R := pool.Up, pool.Suspect, pool.Down, pool.Recovering
	base := ringSnapshot(t, 5).WithPanicThreshold(0.5)
	all := []bool{true, true, true, true, true}
	tests := []struct {
		name  string
		h     []pool.State
		adm   []bool
		panic bool
	}{
		{"single kill (4 of 5): no panic", []pool.State{U, D, U, U, U}, all, false},
		{"3 of 5: no panic", []pool.State{D, U, S, D, U}, all, false},
		{"2 of 5: panic", []pool.State{D, U, R, D, S}, all, true},
		{"1 of 5: panic", []pool.State{D, D, R, D, U}, all, true},
		{"0 of 5: panic", []pool.State{D, D, R, D, D}, all, true},
		{"0 of 4 admitted, one unadmitted: panic", []pool.State{D, D, R, D, D}, []bool{true, true, false, true, true}, true},
		{"1 of 2 admitted: no panic", []pool.State{U, D, R, R, R}, []bool{true, true, false, false, false}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := base.WithHealthAdmitted(tt.h, tt.adm)
			if snap.Panic() != tt.panic {
				t.Fatalf("Panic = %v, want %v", snap.Panic(), tt.panic)
			}
			routable := func(i int) bool { return snap.Routable(i) }
			admitted := func(i int) bool { return snap.Admitted(i) }
			first := routable
			if tt.panic {
				first = admitted
			}
			for k := 0; k < 2000; k++ {
				key := fmt.Sprintf("key-%d", k)
				b, failover, err := (HashRing{}).Select(snap, key)
				if err != nil {
					t.Fatal(err)
				}
				i := indexOf(snap, b.ID)
				if want := panicOracle(snap, key, "", first); i != want {
					t.Fatalf("key %q: Select = %s, want %s", key, b.ID, snap.Backends[want].ID)
				}
				if !snap.Admitted(i) {
					t.Fatalf("key %q routed to unadmitted %s", key, b.ID)
				}
				if tt.panic && snap.Admitted(owner(snap, key)) && (i != owner(snap, key) || failover) {
					t.Fatalf("key %q: panic Select = %s (failover %v), want admitted owner %s, no failover",
						key, b.ID, failover, snap.Backends[owner(snap, key)].ID)
				}

				r, err := (HashRing{}).Retry(snap, key, b.ID)
				want := panicOracle(snap, key, b.ID, routable)
				if want < 0 && tt.panic {
					want = panicOracle(snap, key, b.ID, admitted)
				}
				if want < 0 {
					if err != ErrNoBackends {
						t.Fatalf("key %q: Retry = %v, %v; want ErrNoBackends", key, r, err)
					}
					continue
				}
				if err != nil || indexOf(snap, r.ID) != want {
					t.Fatalf("key %q: Retry = %v, %v; want %s", key, r, err, snap.Backends[want].ID)
				}
			}
		})
	}
}

// TestPanicColdStartIs503: with nothing admitted (EC2 cold start: every
// backend RECOVERING, never UP) there is no panic and no backend.
func TestPanicColdStartIs503(t *testing.T) {
	R := pool.Recovering
	snap := ringSnapshot(t, 3).WithPanicThreshold(0.5).
		WithHealthAdmitted([]pool.State{R, R, R}, []bool{false, false, false})
	if snap.Panic() {
		t.Fatal("cold start in panic")
	}
	if _, _, err := (HashRing{}).Select(snap, "k"); err != ErrNoBackends {
		t.Errorf("HashRing.Select err = %v, want ErrNoBackends", err)
	}
	if _, _, err := (&RoundRobin{}).Select(snap, "k"); err != ErrNoBackends {
		t.Errorf("RoundRobin.Select err = %v, want ErrNoBackends", err)
	}
}

// TestPanicThresholdZeroKeepsM4: threshold 0 disables panic, so all-DOWN
// is still the fast 503 (ErrNoBackends).
func TestPanicThresholdZeroKeepsM4(t *testing.T) {
	D := pool.Down
	snap := ringSnapshot(t, 3).WithPanicThreshold(0).WithHealth([]pool.State{D, D, D})
	if snap.Panic() {
		t.Fatal("threshold 0 in panic")
	}
	if _, _, err := (HashRing{}).Select(snap, "k"); err != ErrNoBackends {
		t.Errorf("Select err = %v, want ErrNoBackends", err)
	}
}

// TestRoundRobinPanic: in panic, round robin cycles over every admitted
// backend; Retry prefers a routable one.
func TestRoundRobinPanic(t *testing.T) {
	U, D, R := pool.Up, pool.Down, pool.Recovering
	snap := ringSnapshot(t, 4).WithPanicThreshold(0.5).
		WithHealthAdmitted([]pool.State{D, U, D, R}, []bool{true, true, true, false})
	if !snap.Panic() {
		t.Fatal("1 of 3 admitted routable: not in panic")
	}
	rr := &RoundRobin{}
	seen := map[string]int{}
	for i := 0; i < 30; i++ {
		b, _, err := rr.Select(snap, "")
		if err != nil {
			t.Fatal(err)
		}
		seen[b.ID]++
	}
	if len(seen) != 3 || seen["b3"] != 0 {
		t.Errorf("panic round robin hit %v, want b0, b1, b2 only", seen)
	}
	if b, err := rr.Retry(snap, "", "b0"); err != nil || b.ID != "b1" {
		t.Errorf("Retry after b0 = %v, %v; want routable b1", b, err)
	}
	if b, err := rr.Retry(snap, "", "b1"); err != nil || b.ID == "b3" || b.ID == "b1" {
		t.Errorf("Retry after b1 (no other routable) = %v, %v; want an admitted backend other than b1", b, err)
	}
}

func TestHashRingSelectAllocsPanic(t *testing.T) {
	D := pool.Down
	snap := ringSnapshot(t, 5).WithPanicThreshold(0.5).WithHealth([]pool.State{D, D, D, D, pool.Up})
	if !snap.Panic() {
		t.Fatal("not in panic")
	}
	if n := testing.AllocsPerRun(1000, func() { _, _, _ = (HashRing{}).Select(snap, "some-session-key") }); n != 0 {
		t.Errorf("panic Select allocs = %v, want 0", n)
	}
}

package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// oracle walks the ring one point at a time (not via Next) and returns the
// first owner that is routable and not skip, or -1.
func oracle(snap *pool.Snapshot, key, skip string) int {
	ring := snap.Ring
	p := ring.Lookup(hashring.Hash(key))
	for n := 0; n < ring.Len(); n++ {
		i := ring.Owner((p + n) % ring.Len())
		if snap.Routable(i) && snap.Backends[i].ID != skip {
			return i
		}
	}
	return -1
}

func withHealth(snap *pool.Snapshot, states ...pool.State) *pool.Snapshot {
	return snap.WithHealth(states)
}

func TestHashRingSkipsNonRoutable(t *testing.T) {
	U, S, D, R := pool.Up, pool.Suspect, pool.Down, pool.Recovering
	base := ringSnapshot(t, 4)
	tests := []struct {
		name   string
		health []pool.State
	}{
		{"all up", []pool.State{U, U, U, U}},
		{"suspect is routable", []pool.State{S, S, U, U}},
		{"one down", []pool.State{U, D, U, U}},
		{"one recovering", []pool.State{U, U, R, U}},
		{"only one routable", []pool.State{D, R, D, S}},
		{"three down", []pool.State{D, D, U, D}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := withHealth(base, tt.health...)
			for k := 0; k < 2000; k++ {
				key := fmt.Sprintf("key-%d", k)
				b, _, err := (HashRing{}).Select(snap, key)
				if err != nil {
					t.Fatal(err)
				}
				want := oracle(snap, key, "")
				if b != &snap.Backends[want] {
					t.Fatalf("key %q: Select = %s, oracle = %s", key, b.ID, snap.Backends[want].ID)
				}
				if !snap.Routable(indexOf(snap, b.ID)) {
					t.Fatalf("key %q routed to non-routable %s", key, b.ID)
				}
			}
		})
	}
}

func TestHashRingAllDownIs503(t *testing.T) {
	D, R := pool.Down, pool.Recovering
	snap := withHealth(ringSnapshot(t, 3), D, R, D)
	if _, _, err := (HashRing{}).Select(snap, "k"); err != ErrNoBackends {
		t.Fatalf("Select err = %v, want ErrNoBackends", err)
	}
	if _, err := (HashRing{}).Retry(snap, "k", "b0"); err != ErrNoBackends {
		t.Fatalf("Retry err = %v, want ErrNoBackends", err)
	}
}

func TestHashRingRetry(t *testing.T) {
	U, D := pool.Up, pool.Down
	base := ringSnapshot(t, 5)
	tests := []struct {
		name   string
		health []pool.State
	}{
		{"all up", []pool.State{U, U, U, U, U}},
		{"another down", []pool.State{U, U, D, U, U}},
		{"two down", []pool.State{D, U, D, U, U}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := withHealth(base, tt.health...)
			for k := 0; k < 2000; k++ {
				key := fmt.Sprintf("key-%d", k)
				first, _, err := (HashRing{}).Select(snap, key)
				if err != nil {
					t.Fatal(err)
				}
				second, err := (HashRing{}).Retry(snap, key, first.ID)
				if err != nil {
					t.Fatal(err)
				}
				if second.ID == first.ID {
					t.Fatalf("key %q: Retry returned the failed backend %s", key, first.ID)
				}
				if want := oracle(snap, key, first.ID); second != &snap.Backends[want] {
					t.Fatalf("key %q: Retry = %s, oracle = %s", key, second.ID, snap.Backends[want].ID)
				}
				// Retry agrees with failover: once first is DOWN, Select picks second.
				h := append([]pool.State(nil), snap.Health...)
				for i := range snap.Backends {
					if snap.Backends[i].ID == first.ID {
						h[i] = pool.Down
					}
				}
				after, _, err := (HashRing{}).Select(snap.WithHealth(h), key)
				if err != nil || after.ID != second.ID {
					t.Fatalf("key %q: after failover Select = %v (%v), Retry said %s", key, after, err, second.ID)
				}
			}
		})
	}
}

func TestHashRingRetrySingleBackend(t *testing.T) {
	snap := ringSnapshot(t, 1)
	if _, err := (HashRing{}).Retry(snap, "k", "b0"); err != ErrNoBackends {
		t.Fatalf("err = %v, want ErrNoBackends", err)
	}
}

// TestHashRingAffinityUnderHealthChanges: a key whose owner stays routable
// never moves, whatever happens to other backends.
func TestHashRingAffinityUnderHealthChanges(t *testing.T) {
	const n = 10
	base := ringSnapshot(t, n)
	rng := rand.New(rand.NewPCG(1, 2))
	states := []pool.State{pool.Up, pool.Suspect, pool.Down, pool.Recovering}
	for trial := 0; trial < 200; trial++ {
		h := make([]pool.State, n)
		for i := range h {
			h[i] = states[rng.IntN(len(states))]
		}
		snap := base.WithHealth(h)
		if snap.NumRoutable() == 0 {
			continue
		}
		for k := 0; k < 200; k++ {
			key := fmt.Sprintf("t%d-k%d", trial, k)
			owner, _, _ := (HashRing{}).Select(base, key)
			got, _, err := (HashRing{}).Select(snap, key)
			if err != nil {
				t.Fatal(err)
			}
			idx := indexOf(base, owner.ID)
			if snap.Routable(idx) && got.ID != owner.ID {
				t.Fatalf("trial %d key %q: owner %s is %s but key moved to %s", trial, key, owner.ID, h[idx], got.ID)
			}
		}
	}
}

func indexOf(snap *pool.Snapshot, id string) int {
	for i := range snap.Backends {
		if snap.Backends[i].ID == id {
			return i
		}
	}
	return -1
}

func TestHashRingSelectAllocs(t *testing.T) {
	snap := withHealth(ringSnapshot(t, 5), pool.Up, pool.Down, pool.Up, pool.Recovering, pool.Suspect)
	keys := []string{"a", "b", "c", "d", "e", "f"}
	allocs := testing.AllocsPerRun(1000, func() {
		for _, k := range keys {
			if _, _, err := (HashRing{}).Select(snap, k); err != nil {
				t.Fatal(err)
			}
		}
	})
	if allocs != 0 {
		t.Errorf("Select with backends down allocates %v, want 0", allocs)
	}
}

func TestRoundRobinSkipsNonRoutable(t *testing.T) {
	U, D, R, S := pool.Up, pool.Down, pool.Recovering, pool.Suspect
	base := ringSnapshot(t, 4)
	tests := []struct {
		name   string
		health []pool.State
		want   map[string]bool
	}{
		{"all up", []pool.State{U, U, U, U}, map[string]bool{"b0": true, "b1": true, "b2": true, "b3": true}},
		{"two out", []pool.State{U, D, R, S}, map[string]bool{"b0": true, "b3": true}},
		{"one left", []pool.State{D, D, U, D}, map[string]bool{"b2": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := base.WithHealth(tt.health)
			var rr RoundRobin
			seen := map[string]bool{}
			for i := 0; i < 40; i++ {
				b, _, err := rr.Select(snap, "")
				if err != nil {
					t.Fatal(err)
				}
				if !tt.want[b.ID] {
					t.Fatalf("picked non-routable %s", b.ID)
				}
				seen[b.ID] = true
				r, err := rr.Retry(snap, "", b.ID)
				if len(tt.want) == 1 {
					if err != ErrNoBackends {
						t.Fatalf("Retry with one routable: err = %v, want ErrNoBackends", err)
					}
					continue
				}
				if err != nil || r.ID == b.ID || !tt.want[r.ID] {
					t.Fatalf("Retry after %s = %v, %v", b.ID, r, err)
				}
			}
			if len(seen) != len(tt.want) {
				t.Errorf("saw %v, want all of %v", seen, tt.want)
			}
		})
	}
	if _, _, err := (&RoundRobin{}).Select(base.WithHealth([]pool.State{D, D, D, D}), ""); err != ErrNoBackends {
		t.Errorf("all down: err = %v, want ErrNoBackends", err)
	}
}

func TestIsDialError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"refused", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, true},
		{"dial timeout", &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, true},
		{"dns", &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "backend3", IsNotFound: true}}, true},
		{"unreachable", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}, true},
		{"wrapped dial", fmt.Errorf("proxy: %w", &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}), true},
		{"reset on read", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, false},
		{"broken pipe on write", &net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}, false},
		{"eof", io.EOF, false},
		{"unexpected eof", io.ErrUnexpectedEOF, false},
		{"canceled", context.Canceled, false},
		{"response header timeout", errors.New("net/http: timeout awaiting response headers"), false},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isDialError(tt.err); got != tt.want {
				t.Errorf("isDialError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestRetryable(t *testing.T) {
	on := &Handler{retry: config.Default().Retry}
	off := &Handler{retry: config.Default().Retry}
	off.retry.Enabled = false
	tests := []struct {
		name   string
		h      *Handler
		method string
		body   bool
		want   bool
	}{
		{"GET", on, http.MethodGet, false, true},
		{"HEAD", on, http.MethodHead, false, true},
		{"PUT no body", on, http.MethodPut, false, true},
		{"DELETE", on, http.MethodDelete, false, true},
		{"OPTIONS", on, http.MethodOptions, false, true},
		{"POST", on, http.MethodPost, false, false},
		{"PATCH", on, http.MethodPatch, false, false},
		{"PUT with body", on, http.MethodPut, true, false},
		{"GET with body", on, http.MethodGet, true, false},
		{"disabled", off, http.MethodGet, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := http.NewRequest(tt.method, "http://x/", nil)
			if tt.body {
				r.ContentLength = 3
			}
			if got := tt.h.retryable(r); got != tt.want {
				t.Errorf("retryable = %v, want %v", got, tt.want)
			}
		})
	}
	// Chunked (unknown length) bodies are not retryable either.
	r, _ := http.NewRequest(http.MethodPut, "http://x/", nil)
	r.ContentLength = -1
	if on.retryable(r) {
		t.Error("chunked PUT is retryable")
	}
}

// TestSelectFailoverFlag checks the failover result that lb_failovers_total
// counts: true exactly when the backend the selector would normally pick was
// not routable (DOWN or RECOVERING) and was skipped. SUSPECT is routable, so
// it is never a failover.
func TestSelectFailoverFlag(t *testing.T) {
	U, S, D, R := pool.Up, pool.Suspect, pool.Down, pool.Recovering
	const key = "failover-flag-key"
	base := ringSnapshot(t, 4)
	o := indexOf(base, mustSelect(t, base, key).ID)
	tests := []struct {
		name        string
		ownerState  pool.State
		othersState pool.State
		want        bool
	}{
		{"owner UP", U, U, false},
		{"owner SUSPECT", S, U, false},
		{"owner DOWN", D, U, true},
		{"owner RECOVERING", R, U, true},
		{"owner UP, others DOWN", U, D, false},
	}
	for _, tt := range tests {
		t.Run("hashring/"+tt.name, func(t *testing.T) {
			h := []pool.State{tt.othersState, tt.othersState, tt.othersState, tt.othersState}
			h[o] = tt.ownerState
			b, failover, err := (HashRing{}).Select(base.WithHealth(h), key)
			if err != nil {
				t.Fatal(err)
			}
			if failover != tt.want {
				t.Errorf("failover = %v, want %v (picked %s)", failover, tt.want, b.ID)
			}
		})
		t.Run("roundrobin/"+tt.name, func(t *testing.T) {
			// The first Select starts at index 0: make that the "owner".
			h := []pool.State{tt.othersState, tt.othersState, tt.othersState, tt.othersState}
			h[0] = tt.ownerState
			var rr RoundRobin
			_, failover, err := rr.Select(base.WithHealth(h), "")
			if err != nil {
				t.Fatal(err)
			}
			if failover != tt.want {
				t.Errorf("failover = %v, want %v", failover, tt.want)
			}
		})
	}
	t.Run("no backends is an error, not a failover", func(t *testing.T) {
		_, failover, err := (HashRing{}).Select(base.WithHealth([]pool.State{D, D, D, D}), key)
		if err != ErrNoBackends || failover {
			t.Errorf("got failover=%v err=%v, want false, ErrNoBackends", failover, err)
		}
	})
}

func mustSelect(t *testing.T, snap *pool.Snapshot, key string) *pool.Backend {
	t.Helper()
	b, _, err := (HashRing{}).Select(snap, key)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

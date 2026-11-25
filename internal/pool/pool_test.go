package pool

import (
	"sync"
	"testing"
)

func TestNewSnapshotCopies(t *testing.T) {
	tests := []struct {
		name string
		ids  []string
	}{
		{"empty", nil},
		{"one", []string{"a"}},
		{"three", []string{"a", "b", "c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := make([]Backend, len(tt.ids))
			for i, id := range tt.ids {
				in[i] = Backend{ID: id}
			}
			s := NewSnapshot(in, nil)
			if len(s.Backends) != len(tt.ids) {
				t.Fatalf("len = %d, want %d", len(s.Backends), len(tt.ids))
			}
			for i := range in {
				in[i].ID = "mutated"
			}
			for i, id := range tt.ids {
				if s.Backends[i].ID != id {
					t.Errorf("backend %d = %q, want %q (snapshot aliased input)", i, s.Backends[i].ID, id)
				}
			}
		})
	}
}

func TestPoolLoadStore(t *testing.T) {
	a := NewSnapshot([]Backend{{ID: "a"}}, nil)
	b := NewSnapshot([]Backend{{ID: "b"}, {ID: "c"}}, nil)
	tests := []struct {
		name  string
		store *Snapshot
		want  *Snapshot
	}{
		{"initial", nil, a},
		{"replaced", b, b},
	}
	p := New(a)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.store != nil {
				p.Store(tt.store)
			}
			if got := p.Load(); got != tt.want {
				t.Errorf("Load() = %p, want %p", got, tt.want)
			}
		})
	}
}

func TestPoolConcurrentStoreLoad(t *testing.T) {
	p := New(NewSnapshot([]Backend{{ID: "x"}}, nil))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				p.Store(NewSnapshot([]Backend{{ID: "y"}, {ID: "z"}}, nil))
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				if s := p.Load(); s == nil || len(s.Backends) == 0 {
					t.Error("observed nil or empty snapshot")
					return
				}
			}
		}()
	}
	wg.Wait()
}

type fakeRing struct{}

func (fakeRing) Lookup(uint64) int { return 0 }
func (fakeRing) Owner(int) int     { return 0 }
func (fakeRing) Next(p int) int    { return p }
func (fakeRing) Len() int          { return 1 }

func TestStateStringAndRoutable(t *testing.T) {
	tests := []struct {
		s        State
		name     string
		routable bool
	}{
		{Up, "UP", true},
		{Suspect, "SUSPECT", true},
		{Down, "DOWN", false},
		{Recovering, "RECOVERING", false},
		{State(99), "UNKNOWN", false},
	}
	for _, tt := range tests {
		if got := tt.s.String(); got != tt.name {
			t.Errorf("State(%d).String() = %q, want %q", tt.s, got, tt.name)
		}
		if got := tt.s.Routable(); got != tt.routable {
			t.Errorf("%s.Routable() = %v, want %v", tt.name, got, tt.routable)
		}
	}
}

func TestNewSnapshotAllUp(t *testing.T) {
	s := NewSnapshot([]Backend{{ID: "a"}, {ID: "b"}}, nil)
	if s.NumRoutable() != 2 {
		t.Fatalf("NumRoutable = %d, want 2", s.NumRoutable())
	}
	for i, h := range s.Health {
		if h != Up {
			t.Errorf("Health[%d] = %s, want UP", i, h)
		}
	}
}

func TestWithHealth(t *testing.T) {
	var ring Ring = fakeRing{}
	base := NewSnapshot([]Backend{{ID: "a"}, {ID: "b"}, {ID: "c"}}, ring)
	tests := []struct {
		name     string
		h        []State
		routable []bool
		n        int
	}{
		{"all up", []State{Up, Up, Up}, []bool{true, true, true}, 3},
		{"suspect routable", []State{Suspect, Up, Up}, []bool{true, true, true}, 3},
		{"one down", []State{Up, Down, Up}, []bool{true, false, true}, 2},
		{"recovering not routable", []State{Recovering, Down, Suspect}, []bool{false, false, true}, 1},
		{"none", []State{Down, Down, Recovering}, []bool{false, false, false}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := append([]State(nil), tt.h...)
			s := base.WithHealth(h)
			if s.Ring != base.Ring {
				t.Error("WithHealth built a new Ring")
			}
			if &s.Backends[0] != &base.Backends[0] {
				t.Error("WithHealth copied Backends")
			}
			if s.NumRoutable() != tt.n {
				t.Errorf("NumRoutable = %d, want %d", s.NumRoutable(), tt.n)
			}
			for i, want := range tt.routable {
				if s.Routable(i) != want {
					t.Errorf("Routable(%d) = %v, want %v", i, s.Routable(i), want)
				}
			}
			h[0] = Down // mutate input after the call
			if s.Health[0] != tt.h[0] {
				t.Error("WithHealth aliased its input")
			}
			if base.Health[0] != Up {
				t.Error("WithHealth mutated the base snapshot")
			}
		})
	}
}

func TestWithHealthLengthMismatchPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic on length mismatch")
		}
	}()
	NewSnapshot([]Backend{{ID: "a"}}, nil).WithHealth(nil)
}

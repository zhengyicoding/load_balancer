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

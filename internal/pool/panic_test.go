package pool

import "testing"

// TestPanicMode: the threshold edges at the default 0.5 (5000 bp), plus the
// disabled and maximal thresholds. Exactly at the threshold is not panic.
func TestPanicMode(t *testing.T) {
	tests := []struct {
		name                   string
		routable, admitted, bp int
		want                   bool
	}{
		{"exactly at threshold (2 of 4)", 2, 4, 5000, false},
		{"one above threshold (3 of 5)", 3, 5, 5000, false},
		{"one below threshold (2 of 5)", 2, 5, 5000, true},
		{"one below threshold (1 of 4)", 1, 4, 5000, true},
		{"single kill of 5 (4 of 5)", 4, 5, 5000, false},
		{"zero routable", 0, 5, 5000, true},
		{"all routable", 5, 5, 5000, false},
		{"no admitted backend (cold start)", 0, 0, 5000, false},
		{"threshold 0 disables, zero routable", 0, 5, 0, false},
		{"threshold 1, all routable", 5, 5, 10000, false},
		{"threshold 1, one unroutable", 4, 5, 10000, true},
		{"threshold 0.3 exact (3 of 10)", 3, 10, 3000, false},
		{"threshold 0.3 below (2 of 10)", 2, 10, 3000, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PanicMode(tt.routable, tt.admitted, tt.bp); got != tt.want {
				t.Errorf("PanicMode(%d, %d, %d) = %v, want %v", tt.routable, tt.admitted, tt.bp, got, tt.want)
			}
		})
	}
}

func TestWithPanicThresholdBasisPoints(t *testing.T) {
	tests := []struct {
		t    float64
		want int
	}{{0, 0}, {0.5, 5000}, {0.3, 3000}, {0.1234, 1234}, {1, 10000}}
	base := NewSnapshot([]Backend{{ID: "a"}}, nil)
	for _, tt := range tests {
		if got := base.WithPanicThreshold(tt.t).PanicThresholdBP(); got != tt.want {
			t.Errorf("WithPanicThreshold(%v) = %d bp, want %d", tt.t, got, tt.want)
		}
	}
}

// TestSnapshotPanic: selectable = routable outside panic, admitted in panic;
// the threshold survives WithHealth; R ⊆ A always.
func TestSnapshotPanic(t *testing.T) {
	U, S, D, R := Up, Suspect, Down, Recovering
	bs := []Backend{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}, {ID: "e"}}
	base := NewSnapshot(bs, fakeRing{}).WithPanicThreshold(0.5)
	tests := []struct {
		name       string
		h          []State
		adm        []bool
		panic      bool
		selectable []bool
	}{
		{"all up", []State{U, U, U, U, U}, []bool{true, true, true, true, true}, false,
			[]bool{true, true, true, true, true}},
		{"single kill: 4 of 5", []State{U, D, U, U, U}, []bool{true, true, true, true, true}, false,
			[]bool{true, false, true, true, true}},
		{"3 of 5 routable", []State{U, D, S, D, U}, []bool{true, true, true, true, true}, false,
			[]bool{true, false, true, false, true}},
		{"2 of 5 routable: panic over admitted", []State{U, D, R, D, S}, []bool{true, true, true, true, true}, true,
			[]bool{true, true, true, true, true}},
		{"zero routable: panic", []State{D, D, R, D, D}, []bool{true, true, true, true, true}, true,
			[]bool{true, true, true, true, true}},
		{"panic never selects unadmitted", []State{D, D, R, D, U}, []bool{true, true, false, true, true}, true,
			[]bool{true, true, false, true, true}},
		{"cold start: nothing admitted", []State{R, R, R, R, R}, []bool{false, false, false, false, false}, false,
			[]bool{false, false, false, false, false}},
		{"scale-out: unadmitted not in denominator", []State{U, U, R, R, R}, []bool{true, true, false, false, false}, false,
			[]bool{true, true, false, false, false}},
		{"routable implies admitted", []State{U, U, U, D, D}, []bool{false, false, false, true, true}, false,
			[]bool{true, true, true, false, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := base.WithHealthAdmitted(tt.h, tt.adm)
			if s.Panic() != tt.panic {
				t.Errorf("Panic = %v, want %v", s.Panic(), tt.panic)
			}
			n := 0
			for i, want := range tt.selectable {
				if s.Selectable(i) != want {
					t.Errorf("Selectable(%d) = %v, want %v", i, s.Selectable(i), want)
				}
				if want {
					n++
				}
				if s.Routable(i) && !s.Admitted(i) {
					t.Errorf("backend %d routable but not admitted", i)
				}
			}
			if s.NumSelectable() != n {
				t.Errorf("NumSelectable = %d, want %d", s.NumSelectable(), n)
			}
			if s.PanicThresholdBP() != 5000 {
				t.Errorf("threshold lost: %d bp", s.PanicThresholdBP())
			}
		})
	}
}

// TestNewSnapshotAdmitted: a new snapshot's backends start UP and so admitted
// (static backends).
func TestNewSnapshotAdmitted(t *testing.T) {
	s := NewSnapshot([]Backend{{ID: "a"}, {ID: "b"}}, fakeRing{})
	if s.NumAdmitted() != 2 || !s.Admitted(0) || !s.Admitted(1) {
		t.Errorf("NumAdmitted = %d, want 2 (static backends start admitted)", s.NumAdmitted())
	}
	if s.Panic() {
		t.Error("new snapshot in panic")
	}
}

// TestWithHealthCarriesAdmission: WithHealth keeps admission from the base
// and adds backends that are UP now; it never removes it.
func TestWithHealthCarriesAdmission(t *testing.T) {
	U, D, R := Up, Down, Recovering
	base := NewSnapshot([]Backend{{ID: "a"}, {ID: "b"}, {ID: "c"}}, fakeRing{})
	fresh := base.WithHealthAdmitted([]State{U, R, R}, []bool{true, false, false})
	s := fresh.WithHealth([]State{D, U, R}) // a stays admitted though DOWN, b becomes admitted
	want := []bool{true, true, false}
	for i, w := range want {
		if s.Admitted(i) != w {
			t.Errorf("Admitted(%d) = %v, want %v", i, s.Admitted(i), w)
		}
	}
	if s2 := s.WithHealth([]State{D, D, R}); !s2.Admitted(1) {
		t.Error("WithHealth cleared admission of a backend that went DOWN")
	}
}

func TestWithHealthAdmittedLengthMismatchPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic on admitted length mismatch")
		}
	}()
	NewSnapshot([]Backend{{ID: "a"}}, nil).WithHealthAdmitted([]State{Up}, nil)
}

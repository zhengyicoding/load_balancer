package main

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
)

func TestSpreadOf(t *testing.T) {
	tests := []struct {
		name   string
		counts []int
		want   spread
	}{
		{"single", []int{7}, spread{7, 7, 7, 0}},
		{"even", []int{5, 5, 5, 5}, spread{5, 5, 5, 0}},
		{"uneven", []int{2, 4, 4, 4, 5, 5, 7, 9}, spread{2, 9, 5, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := spreadOf(tt.counts)
			if got.min != tt.want.min || got.max != tt.want.max ||
				math.Abs(got.mean-tt.want.mean) > 1e-9 || math.Abs(got.sdev-tt.want.sdev) > 1e-9 {
				t.Errorf("spreadOf(%v) = %+v, want %+v", tt.counts, got, tt.want)
			}
		})
	}
}

func TestSimulateAdd(t *testing.T) {
	hashes := keyHashes(50000, 1)
	tests := []struct {
		n      int
		wantID string
	}{{5, "b5"}, {20, "b20"}}
	for _, tt := range tests {
		t.Run(tt.wantID, func(t *testing.T) {
			c, err := simulateAdd(hashes, tt.n, 150)
			if err != nil {
				t.Fatal(err)
			}
			if c.changed != tt.wantID {
				t.Errorf("changed = %q, want %q", c.changed, tt.wantID)
			}
			if c.unnecessary != 0 {
				t.Errorf("unnecessary = %d, want 0", c.unnecessary)
			}
			if c.moved == 0 || c.moved >= c.keys {
				t.Errorf("moved = %d of %d, want strictly between", c.moved, c.keys)
			}
			if got := int(math.Round(float64(c.keys) / c.spread.mean)); got != tt.n+1 {
				t.Errorf("spread over %d backends, want %d", got, tt.n+1)
			}
		})
	}
}

func TestSimulateRemoveAll(t *testing.T) {
	hashes := keyHashes(50000, 1)
	for _, n := range []int{2, 5, 20} {
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) {
			ra, err := simulateRemoveAll(hashes, n, 150)
			if err != nil {
				t.Fatal(err)
			}
			if len(ra.runs) != n {
				t.Fatalf("runs = %d, want one per backend (%d)", len(ra.runs), n)
			}
			// Each run removes a distinct backend, in id order.
			for i, c := range ra.runs {
				if want := fmt.Sprintf("b%d", i); c.changed != want {
					t.Errorf("run %d removed %q, want %q", i, c.changed, want)
				}
			}

			// Removing b_i moves exactly the keys b_i owned, so the moved counts
			// over all runs sum to the key count.
			before, err := hashring.New(ids(n), 150)
			if err != nil {
				t.Fatal(err)
			}
			owned := map[string]int{}
			for _, id := range owners(before, hashes) {
				owned[id]++
			}
			sum, maxMoved := 0, 0
			for _, c := range ra.runs {
				if c.moved != owned[c.changed] {
					t.Errorf("removing %s moved %d, but it owned %d", c.changed, c.moved, owned[c.changed])
				}
				if c.unnecessary != 0 {
					t.Errorf("removing %s: unnecessary = %d, want 0", c.changed, c.unnecessary)
				}
				sum += c.moved
				maxMoved = max(maxMoved, c.moved)
			}
			if sum != len(hashes) {
				t.Errorf("sum of moved over runs = %d, want %d", sum, len(hashes))
			}
			if ra.maxMoved.moved != maxMoved {
				t.Errorf("maxMoved = %d, want %d", ra.maxMoved.moved, maxMoved)
			}
			// So the mean moved % is exactly 100/N.
			if want := 100 / float64(n); math.Abs(ra.meanMovedPct-want) > 1e-9 {
				t.Errorf("meanMovedPct = %v, want %v", ra.meanMovedPct, want)
			}
			if ra.meanUnnecPct != 0 || ra.maxUnnec.unnecessary != 0 {
				t.Errorf("unnecessary mean %v max %d, want 0", ra.meanUnnecPct, ra.maxUnnec.unnecessary)
			}
		})
	}
}

func TestRunDeterministic(t *testing.T) {
	var a, b bytes.Buffer
	if err := run(&a, 10000, 50, 3, []int{5, 10}); err != nil {
		t.Fatal(err)
	}
	if err := run(&b, 10000, 50, 3, []int{5, 10}); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() {
		t.Error("same seed produced different output")
	}
	out := a.String()
	for _, want := range []string{"### Add one backend", "| 5 | b5 |", "### Remove one backend", "| 10 | 10 |"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

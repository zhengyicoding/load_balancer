package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
)

// TestPanicMetrics: lb_panic_mode follows the last edge, entries count
// enters only, repeated edges in the same direction are ignored, and
// lb_panic_seconds_total includes the open episode up to the scrape.
func TestPanicMetrics(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	type step struct {
		at      time.Duration // clock, from t0
		on      *bool         // nil: no edge, only scrape
		mode    float64
		entries float64
		seconds float64
	}
	on, off := true, false
	tests := []struct {
		name  string
		steps []step
	}{
		{"never", []step{{0, nil, 0, 0, 0}}},
		{"open episode counts up to the scrape", []step{
			{1 * time.Second, &on, 1, 1, 0},
			{3 * time.Second, nil, 1, 1, 2},
		}},
		{"two episodes", []step{
			{1 * time.Second, &on, 1, 1, 0},
			{4 * time.Second, &off, 0, 1, 3},
			{10 * time.Second, nil, 0, 1, 3},
			{10 * time.Second, &on, 1, 2, 3},
			{10500 * time.Millisecond, &off, 0, 2, 3.5},
		}},
		{"repeated edge ignored", []step{
			{1 * time.Second, &on, 1, 1, 0},
			{2 * time.Second, &on, 1, 1, 1},
			{3 * time.Second, &off, 0, 1, 2},
			{4 * time.Second, &off, 0, 1, 2},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := New(reg)
			now := t0
			m.now = func() time.Time { return now }
			for i, s := range tt.steps {
				now = t0.Add(s.at)
				if s.on != nil {
					m.Panic(*s.on, 0, 0)
				}
				got := [3]float64{
					metricstest.Value(t, reg, "lb_panic_mode"),
					metricstest.Value(t, reg, "lb_panic_entries_total"),
					metricstest.Value(t, reg, "lb_panic_seconds_total"),
				}
				if want := [3]float64{s.mode, s.entries, s.seconds}; got != want {
					t.Errorf("step %d: mode/entries/seconds = %v, want %v", i, got, want)
				}
			}
		})
	}
}

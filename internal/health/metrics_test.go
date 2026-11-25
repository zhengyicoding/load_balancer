package health

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
)

// TestCheckerTransitionMetrics wires OnTransition to metrics.Transition, as
// cmd/lb does, and checks the transition counter and both gauges after each
// event sequence. Each row uses a fresh registry.
func TestCheckerTransitionMetrics(t *testing.T) {
	type tr struct{ from, to string }
	tests := []struct {
		name      string
		events    []Event
		want      map[tr]float64 // non-zero transition series for backend a
		wantUp    float64
		wantState float64
	}{
		{"no events", nil, map[tr]float64{}, 1, 0},
		{"one probe fail", []Event{ProbeFail}, map[tr]float64{{"UP", "SUSPECT"}: 1}, 1, 1},
		{"two probe fails", []Event{ProbeFail, ProbeFail},
			map[tr]float64{{"UP", "SUSPECT"}: 1, {"SUSPECT", "DOWN"}: 1}, 0, 2},
		{"blip and back", []Event{ProbeFail, ProbeOK},
			map[tr]float64{{"UP", "SUSPECT"}: 1, {"SUSPECT", "UP"}: 1}, 1, 0},
		{"three passive", []Event{PassiveFail, PassiveFail, PassiveFail},
			map[tr]float64{{"UP", "SUSPECT"}: 1, {"SUSPECT", "DOWN"}: 1}, 0, 2},
		{"down then first ok", []Event{ProbeFail, ProbeFail, ProbeOK},
			map[tr]float64{{"UP", "SUSPECT"}: 1, {"SUSPECT", "DOWN"}: 1, {"DOWN", "RECOVERING"}: 1}, 0, 3},
		{"full cycle", []Event{ProbeFail, ProbeFail, ProbeOK, ProbeOK, ProbeOK},
			map[tr]float64{{"UP", "SUSPECT"}: 1, {"SUSPECT", "DOWN"}: 1, {"DOWN", "RECOVERING"}: 1, {"RECOVERING", "UP"}: 1}, 1, 0},
		{"recovering fails", []Event{ProbeFail, ProbeFail, ProbeOK, ProbeFail},
			map[tr]float64{{"UP", "SUSPECT"}: 1, {"SUSPECT", "DOWN"}: 1, {"DOWN", "RECOVERING"}: 1, {"RECOVERING", "DOWN"}: 1}, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			reg := prometheus.NewRegistry()
			m := metrics.New(reg)
			p := testPool(t, nil, "a", "b")
			clk := &fakeClock{t: time.Unix(0, 0)}
			c := newTestChecker(t, p, clk)
			m.InitStates(p.Load())
			c.OnTransition = m.Transition
			for _, ev := range tt.events {
				c.handle("a", ev)
				clk.add(100 * time.Millisecond)
			}
			var total float64
			for k, v := range want {
				if got := metricstest.Value(t, reg, "lb_backend_state_transitions_total", "backend", "a", "from", k.from, "to", k.to); got != v {
					t.Errorf("transitions{%s->%s} = %v, want %v", k.from, k.to, got, v)
				}
				total += v
			}
			if got := metricstest.Sum(t, reg, "lb_backend_state_transitions_total"); got != total {
				t.Errorf("sum(transitions) = %v, want %v", got, total)
			}
			if got := metricstest.Value(t, reg, "lb_backend_up", "backend", "a"); got != tt.wantUp {
				t.Errorf("backend_up{a} = %v, want %v", got, tt.wantUp)
			}
			if got := metricstest.Value(t, reg, "lb_backend_state", "backend", "a"); got != tt.wantState {
				t.Errorf("backend_state{a} = %v, want %v", got, tt.wantState)
			}
			// The published snapshot and the gauge agree.
			if got := p.Load().Health[0]; float64(got) != tt.wantState {
				t.Errorf("snapshot state %v, gauge %v", got, tt.wantState)
			}
			// b is untouched.
			if got := metricstest.Value(t, reg, "lb_backend_up", "backend", "b"); got != 1 {
				t.Errorf("backend_up{b} = %v, want 1", got)
			}
		})
	}
}

func TestDroppedMetric(t *testing.T) {
	tests := []struct {
		name    string
		reports int
		want    float64
	}{
		{"under capacity", 10, 0},
		{"exactly full", passiveBuffer, 0},
		{"overflow", passiveBuffer + 5, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := metrics.New(reg)
			c := newTestChecker(t, testPool(t, nil, "a"), &fakeClock{})
			m.RegisterDropped(c.Dropped)
			for i := 0; i < tt.reports; i++ {
				c.ReportFailure("a") // Run is not started, so nothing drains
			}
			if got := metricstest.Value(t, reg, "lb_passive_reports_dropped_total"); got != tt.want {
				t.Errorf("dropped = %v, want %v", got, tt.want)
			}
		})
	}
}

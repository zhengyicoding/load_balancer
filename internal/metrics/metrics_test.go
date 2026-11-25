package metrics

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil/promlint"

	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"

	"github.com/zhengyicoding/load_balancer/internal/pool"
)

func TestMux(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		path     string
		wantCode int
		wantBody []string // substrings
	}{
		{"metrics GET", http.MethodGet, "/metrics", http.StatusOK, []string{"go_goroutines", "lb_routing_decision_seconds_bucket", "lb_requests_total"}},
		{"other path 404", http.MethodGet, "/", http.StatusNotFound, nil},
		{"healthz not served", http.MethodGet, "/healthz", http.StatusNotFound, nil},
	}
	reg := NewRegistry()
	m := New(reg)
	m.ForBackend("b1").Request(200)
	m.Routing().Observe(1e-6)
	h := Mux(reg)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
			if rec.Code != tt.wantCode {
				t.Fatalf("code = %d, want %d", rec.Code, tt.wantCode)
			}
			for _, s := range tt.wantBody {
				if !strings.Contains(rec.Body.String(), s) {
					t.Errorf("body missing %q", s)
				}
			}
		})
	}
}

func TestBuckets(t *testing.T) {
	tests := []struct {
		name string
		got  []float64
		want []float64
	}{
		{"routing 1us..5ms", RoutingBuckets, []float64{
			0.000001, 0.0000025, 0.000005, 0.00001, 0.000025, 0.00005,
			0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005}},
		{"upstream 100us..5s", UpstreamBuckets, []float64{
			0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05,
			0.1, 0.25, 0.5, 1, 2.5, 5}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !slices.Equal(tt.got, tt.want) {
				t.Errorf("buckets = %v, want %v", tt.got, tt.want)
			}
			if !slices.IsSorted(tt.got) {
				t.Errorf("buckets not sorted: %v", tt.got)
			}
		})
	}
}

func TestBackendRequest(t *testing.T) {
	tests := []struct {
		name  string
		codes []int
		want  map[string]float64 // code label -> count for backend b1
	}{
		{"known code", []int{200}, map[string]float64{"200": 1}},
		{"known code twice", []int{503, 503}, map[string]float64{"503": 2}},
		{"client closed", []int{StatusClientClosed}, map[string]float64{"499": 1}},
		{"unexpected code (slow path)", []int{418}, map[string]float64{"418": 1}},
		{"unexpected then known", []int{418, 418, 200}, map[string]float64{"418": 2, "200": 1}},
		{"every known code", knownCodes[:], func() map[string]float64 {
			w := map[string]float64{}
			for _, c := range knownCodes {
				w[strconv.Itoa(c)] = 1
			}
			return w
		}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := New(reg)
			b := m.ForBackend("b1")
			for _, c := range tt.codes {
				b.Request(c)
			}
			for code, want := range tt.want {
				if got := metricstest.Value(t, reg, "lb_requests_total", "backend", "b1", "code", code); got != want {
					t.Errorf("requests{b1,%s} = %v, want %v", code, got, want)
				}
			}
			if sum := metricstest.Sum(t, reg, "lb_requests_total"); sum != float64(len(tt.codes)) {
				t.Errorf("sum(lb_requests_total) = %v, want %v", sum, len(tt.codes))
			}
		})
	}
}

func TestCodeIndexMatchesKnownCodes(t *testing.T) {
	for i, c := range knownCodes {
		if got := codeIndex(c); got != i {
			t.Errorf("codeIndex(%d) = %d, want %d", c, got, i)
		}
	}
	for _, c := range []int{100, 101, 202, 418, 599, 999} {
		if got := codeIndex(c); got != -1 {
			t.Errorf("codeIndex(%d) = %d, want -1", c, got)
		}
	}
}

func TestTransition(t *testing.T) {
	U, S, D, R := pool.Up, pool.Suspect, pool.Down, pool.Recovering
	tests := []struct {
		name      string
		from, to  pool.State
		wantUp    float64
		wantState float64
	}{
		{"UP->SUSPECT", U, S, 1, 1},
		{"SUSPECT->UP", S, U, 1, 0},
		{"SUSPECT->DOWN", S, D, 0, 2},
		{"UP->DOWN", U, D, 0, 2},
		{"DOWN->RECOVERING", D, R, 0, 3},
		{"RECOVERING->UP", R, U, 1, 0},
		{"RECOVERING->DOWN", R, D, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := New(reg)
			m.InitStates(pool.NewSnapshot([]pool.Backend{{ID: "b1"}}, nil).WithHealth([]pool.State{tt.from}))
			m.Transition("b1", tt.from, tt.to)
			if got := metricstest.Value(t, reg, "lb_backend_state_transitions_total", "backend", "b1", "from", tt.from.String(), "to", tt.to.String()); got != 1 {
				t.Errorf("transitions = %v, want 1", got)
			}
			if got := metricstest.Count(t, reg, "lb_backend_state_transitions_total", "", ""); got != 1 {
				t.Errorf("transition series = %d, want 1", got)
			}
			if got := metricstest.Value(t, reg, "lb_backend_up", "backend", "b1"); got != tt.wantUp {
				t.Errorf("backend_up = %v, want %v", got, tt.wantUp)
			}
			if got := metricstest.Value(t, reg, "lb_backend_state", "backend", "b1"); got != tt.wantState {
				t.Errorf("backend_state = %v, want %v", got, tt.wantState)
			}
		})
	}
}

func TestInitStates(t *testing.T) {
	states := []pool.State{pool.Up, pool.Suspect, pool.Down, pool.Recovering}
	wantUp := []float64{1, 1, 0, 0}
	bs := []pool.Backend{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	reg := prometheus.NewRegistry()
	m := New(reg)
	m.InitStates(pool.NewSnapshot(bs, nil).WithHealth(states))
	for i, b := range bs {
		if got := metricstest.Value(t, reg, "lb_backend_up", "backend", b.ID); got != wantUp[i] {
			t.Errorf("%s: backend_up = %v, want %v", b.ID, got, wantUp[i])
		}
		if got := metricstest.Value(t, reg, "lb_backend_state", "backend", b.ID); got != float64(states[i]) {
			t.Errorf("%s: backend_state = %v, want %v", b.ID, got, float64(states[i]))
		}
	}
}

func TestForgetBackend(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := New(reg)
	for _, id := range []string{"a", "b"} {
		b := m.ForBackend(id)
		b.Request(200)
		b.Request(418)
		b.Upstream().Observe(0.001)
		m.SetState(id, pool.Up)
		m.Transition(id, pool.Up, pool.Suspect)
	}
	m.NoBackendAvailable()
	m.ForgetBackend("a")

	tests := []struct {
		name     string
		backend  string
		wantSome bool
	}{
		{"removed backend has no series", "a", false},
		{"other backend keeps its series", "b", true},
		{"none series survives", NoBackend, true},
	}
	names := []string{"lb_requests_total", "lb_upstream_duration_seconds", "lb_backend_up", "lb_backend_state", "lb_backend_state_transitions_total"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, name := range names {
				if tt.backend == NoBackend && name != "lb_requests_total" {
					continue
				}
				n := metricstest.Count(t, reg, name, "backend", tt.backend)
				if (n > 0) != tt.wantSome {
					t.Errorf("%s{backend=%q}: %d series, want some=%v", name, tt.backend, n, tt.wantSome)
				}
			}
		})
	}
}

func TestRegisterDropped(t *testing.T) {
	tests := []struct {
		name string
		v    uint64
	}{{"zero", 0}, {"some", 7}, {"many", 1 << 20}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := New(reg)
			m.RegisterDropped(func() uint64 { return tt.v })
			if got := metricstest.Value(t, reg, "lb_passive_reports_dropped_total"); got != float64(tt.v) {
				t.Errorf("dropped = %v, want %v", got, tt.v)
			}
		})
	}
}

func TestDiscoveryMetrics(t *testing.T) {
	type step func(m *Metrics)
	tests := []struct {
		name    string
		steps   []step
		errors  map[string]float64 // reason -> lb_discovery_errors_total{provider="static"}
		lastOK  float64
		success float64
		changes float64
		count   float64
	}{
		{"ok", []step{func(m *Metrics) { m.DiscoveryOK("static", time.Unix(100, 5e8)) }},
			map[string]float64{}, 1, 100.5, 0, 0},
		{"error after ok keeps success time",
			[]step{
				func(m *Metrics) { m.DiscoveryOK("static", time.Unix(100, 0)) },
				func(m *Metrics) { m.DiscoveryError("static", ReasonParse) },
				func(m *Metrics) { m.DiscoveryError("static", ReasonParse) },
				func(m *Metrics) { m.DiscoveryError("static", ReasonRead) },
			},
			map[string]float64{ReasonParse: 2, ReasonRead: 1}, 0, 100, 0, 0},
		{"recover", []step{
			func(m *Metrics) { m.DiscoveryError("static", ReasonRead) },
			func(m *Metrics) { m.DiscoveryOK("static", time.Unix(7, 0)) },
		}, map[string]float64{ReasonRead: 1}, 1, 7, 0, 0},
		{"membership", []step{
			func(m *Metrics) { m.SetBackendCount(5) },
			func(m *Metrics) { m.MembershipChanged(6) },
			func(m *Metrics) { m.MembershipChanged(5) },
		}, map[string]float64{}, 0, 0, 2, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			m := New(reg)
			for _, s := range tt.steps {
				s(m)
			}
			for reason, want := range tt.errors {
				if got := metricstest.Value(t, reg, "lb_discovery_errors_total", "provider", "static", "reason", reason); got != want {
					t.Errorf("errors{%s} = %v, want %v", reason, got, want)
				}
			}
			if got := metricstest.Sum(t, reg, "lb_discovery_errors_total"); got != sumOf(tt.errors) {
				t.Errorf("errors total = %v, want %v", got, sumOf(tt.errors))
			}
			if got := metricstest.Value(t, reg, "lb_discovery_last_ok", "provider", "static"); got != tt.lastOK {
				t.Errorf("last_ok = %v, want %v", got, tt.lastOK)
			}
			if got := metricstest.Value(t, reg, "lb_discovery_last_success_timestamp_seconds", "provider", "static"); got != tt.success {
				t.Errorf("last_success = %v, want %v", got, tt.success)
			}
			if got := metricstest.Value(t, reg, "lb_discovery_membership_changes_total"); got != tt.changes {
				t.Errorf("changes = %v, want %v", got, tt.changes)
			}
			if got := metricstest.Value(t, reg, "lb_discovery_backends"); got != tt.count {
				t.Errorf("backends = %v, want %v", got, tt.count)
			}
		})
	}
}

func sumOf(m map[string]float64) float64 {
	var s float64
	for _, v := range m {
		s += v
	}
	return s
}

func TestLint(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := New(reg)
	m.RegisterDropped(func() uint64 { return 0 })
	b := m.ForBackend("b1")
	b.Request(200)
	b.Upstream().Observe(0.002)
	m.Transition("b1", pool.Up, pool.Suspect)
	m.Routing().Observe(1e-6)
	m.Retry()
	m.Failover()
	m.DiscoveryError("static", ReasonParse)
	m.DiscoveryOK("static", time.Unix(1, 0))
	m.MembershipChanged(3)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	problems, err := promlint.NewWithMetricFamilies(mfs).Lint()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint: %s: %s", p.Metric, p.Text)
	}
}

// TestRequestPathAllocs checks that everything the request path records is
// allocation-free once the handles are resolved.
func TestRequestPathAllocs(t *testing.T) {
	m := New(prometheus.NewRegistry())
	b := m.ForBackend("b1")
	routing := m.Routing()
	tests := []struct {
		name string
		f    func()
	}{
		{"Request(200)", func() { b.Request(200) }},
		{"Request(503)", func() { b.Request(503) }},
		{"Request(499)", func() { b.Request(StatusClientClosed) }},
		{"routing Observe", func() { t0 := time.Now(); routing.Observe(time.Since(t0).Seconds()) }},
		{"upstream Observe", func() { b.Upstream().Observe(0.003) }},
		{"Retry", m.Retry},
		{"Failover", m.Failover},
		{"NoBackendAvailable", m.NoBackendAvailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if a := testing.AllocsPerRun(1000, tt.f); a != 0 {
				t.Errorf("allocs = %v, want 0", a)
			}
		})
	}
}

// BenchmarkRequestPath is everything the LB records for one ordinary request:
// four clock reads, two histogram observations and one counter increment.
func BenchmarkRequestPath(b *testing.B) {
	m := New(prometheus.NewRegistry())
	bm := m.ForBackend("b1")
	routing, up := m.Routing(), bm.Upstream()
	b.ReportAllocs()
	for b.Loop() {
		t0 := time.Now()
		routing.Observe(time.Since(t0).Seconds())
		t1 := time.Now()
		up.Observe(time.Since(t1).Seconds())
		bm.Request(200)
	}
}

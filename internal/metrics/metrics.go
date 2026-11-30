// Package metrics defines the LB's Prometheus collectors (SPEC.md §4.5) and
// serves them. Everything the request path touches is resolved ahead of time
// (per backend in Backend, per handler in Metrics), so recording a request is
// a few atomic adds and never allocates. Definitions are in ARCHITECTURE.md.
package metrics

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// NoBackend is the backend label used when no backend was chosen (the LB
// answered 503 itself). config rejects it as a backend ID.
const NoBackend = config.ReservedBackendID

// StatusClientClosed is recorded as the code when the client went away before
// a response was delivered (nginx's 499); net/http has no constant for it.
const StatusClientClosed = 499

// RoutingBuckets are the lb_routing_decision_seconds bucket upper bounds:
// 1 µs to 5 ms (SPEC.md §4.5), with 1 ms as an exact boundary.
var RoutingBuckets = []float64{
	1e-6, 2.5e-6, 5e-6,
	10e-6, 25e-6, 50e-6,
	100e-6, 250e-6, 500e-6,
	1e-3, 2.5e-3, 5e-3,
}

// UpstreamBuckets are the lb_upstream_duration_seconds bucket upper bounds:
// 100 µs to 5 s (the default response_header_timeout).
var UpstreamBuckets = []float64{
	100e-6, 250e-6, 500e-6,
	1e-3, 2.5e-3, 5e-3,
	10e-3, 25e-3, 50e-3,
	100e-3, 250e-3, 500e-3,
	1, 2.5, 5,
}

// knownCodes get a pre-resolved counter per backend. Any other code takes the
// slow path in Backend.Request.
var knownCodes = [...]int{200, 201, 204, 206, 301, 302, 304, 400, 401, 403, 404, 429, 499, 500, 502, 503, 504}

// codeIndex returns the index of code in knownCodes, or -1. A switch compiles
// to a jump table or binary search; no map, no allocation.
func codeIndex(code int) int {
	switch code {
	case 200:
		return 0
	case 201:
		return 1
	case 204:
		return 2
	case 206:
		return 3
	case 301:
		return 4
	case 302:
		return 5
	case 304:
		return 6
	case 400:
		return 7
	case 401:
		return 8
	case 403:
		return 9
	case 404:
		return 10
	case 429:
		return 11
	case 499:
		return 12
	case 500:
		return 13
	case 502:
		return 14
	case 503:
		return 15
	case 504:
		return 16
	}
	return -1
}

// Metrics holds every LB collector plus the handles the handler uses on every
// request. Build one per registry with New.
type Metrics struct {
	reg prometheus.Registerer

	requests     *prometheus.CounterVec   // {backend,code}
	upstream     *prometheus.HistogramVec // {backend}
	up           *prometheus.GaugeVec     // {backend}
	state        *prometheus.GaugeVec     // {backend}
	transitions  *prometheus.CounterVec   // {backend,from,to}
	backendVecs  []deletePartialMatcher   // every vector with a backend label
	routing      prometheus.Histogram
	retries      prometheus.Counter
	failovers    prometheus.Counter
	noBackend503 prometheus.Counter // requests_total{backend="none",code="503"}

	discErrors      *prometheus.CounterVec // {provider,reason}
	discLastOK      *prometheus.GaugeVec   // {provider}
	discLastSuccess *prometheus.GaugeVec   // {provider}
	discChanges     prometheus.Counter
	discBackends    prometheus.Gauge

	panicMode    prometheus.Gauge
	panicEntries prometheus.Counter
	panicMu      sync.Mutex
	panicOn      bool
	panicSince   time.Time
	panicTotal   time.Duration
	now          func() time.Time // injected for tests
}

// Discovery failure reasons for lb_discovery_errors_total.
const (
	ReasonRead  = "read"  // static: the file could not be read
	ReasonParse = "parse" // static: YAML decode or validation failed
	ReasonAPI   = "api"   // ec2: DescribeInstances failed or timed out
	ReasonEmpty = "empty" // ec2: the query succeeded but matched no usable instance
	ReasonBuild = "build" // checker: the snapshot for a new membership could not be built
)

type deletePartialMatcher interface {
	DeletePartialMatch(prometheus.Labels) int
}

// New creates the LB collectors and registers them with reg. It panics if
// they are already registered there (as prometheus.MustRegister does).
func New(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		reg: reg,
		now: time.Now,
		panicMode: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "lb_panic_mode",
			Help: "1 while the LB is in panic mode (fewer than health.panic_threshold of the admitted backends routable: routing over every admitted backend, ignoring health), else 0.",
		}),
		panicEntries: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "lb_panic_entries_total",
			Help: "Times the LB entered panic mode.",
		}),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lb_requests_total",
			Help: "Client requests, by the backend that produced the response (none: no backend available) and the status code sent to the client. One per request; a retried request counts once, under the second backend.",
		}, []string{"backend", "code"}),
		upstream: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "lb_upstream_duration_seconds",
			Help:    "Per upstream attempt: time from RoundTrip start (including dial) to response headers or error. Excludes body streaming.",
			Buckets: UpstreamBuckets,
		}, []string{"backend"}),
		up: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "lb_backend_up",
			Help: "1 if the backend is routable (UP or SUSPECT), else 0.",
		}, []string{"backend"}),
		state: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "lb_backend_state",
			Help: "Health state: 0=UP 1=SUSPECT 2=DOWN 3=RECOVERING.",
		}, []string{"backend"}),
		transitions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lb_backend_state_transitions_total",
			Help: "Health state changes.",
		}, []string{"backend", "from", "to"}),
		routing: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "lb_routing_decision_seconds",
			Help:    "Duration of the initial backend selection (ring lookup + walk) only; excludes session-key extraction and upstream time.",
			Buckets: RoutingBuckets,
		}),
		retries: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "lb_retries_total",
			Help: "Second attempts dispatched after a dial-phase error on the first attempt.",
		}),
		failovers: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "lb_failovers_total",
			Help: "Requests whose selection skipped the key's owner because it was not routable (DOWN or RECOVERING).",
		}),
		discErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lb_discovery_errors_total",
			Help: "Discovery polls (or membership updates, reason=build) that were rejected; the last good membership stays in effect. reason: read, parse, api, empty, build.",
		}, []string{"provider", "reason"}),
		discLastOK: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "lb_discovery_last_ok",
			Help: "1 if the provider's latest poll produced a usable membership list, 0 if it was rejected.",
		}, []string{"provider"}),
		discLastSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "lb_discovery_last_success_timestamp_seconds",
			Help: "Unix time of the provider's latest poll that produced a usable membership list.",
		}, []string{"provider"}),
		discChanges: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "lb_discovery_membership_changes_total",
			Help: "Membership changes applied by the health checker (each one a new ring and snapshot).",
		}),
		discBackends: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "lb_discovery_backends",
			Help: "Backends in the current membership, in any health state.",
		}),
	}
	m.backendVecs = []deletePartialMatcher{m.requests, m.upstream, m.up, m.state, m.transitions}
	reg.MustRegister(m.requests, m.upstream, m.up, m.state, m.transitions, m.routing, m.retries, m.failovers,
		m.discErrors, m.discLastOK, m.discLastSuccess, m.discChanges, m.discBackends,
		m.panicMode, m.panicEntries,
		prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: "lb_panic_seconds_total",
			Help: "Total time spent in panic mode, including the current episode up to the scrape.",
		}, m.panicSeconds))
	m.noBackend503 = m.requests.WithLabelValues(NoBackend, "503")
	return m
}

// Panic records entering (on) or leaving panic mode. It has the signature of
// health.Checker.OnPanic and runs on the checker's writer goroutine.
func (m *Metrics) Panic(on bool, _, _ int) {
	m.panicMu.Lock()
	defer m.panicMu.Unlock()
	if on == m.panicOn {
		return
	}
	t := m.now()
	if on {
		m.panicSince = t
		m.panicEntries.Inc()
		m.panicMode.Set(1)
	} else {
		m.panicTotal += t.Sub(m.panicSince)
		m.panicMode.Set(0)
	}
	m.panicOn = on
}

// panicSeconds is lb_panic_seconds_total: closed episodes plus the open one.
func (m *Metrics) panicSeconds() float64 {
	m.panicMu.Lock()
	defer m.panicMu.Unlock()
	d := m.panicTotal
	if m.panicOn {
		d += m.now().Sub(m.panicSince)
	}
	return d.Seconds()
}

// Routing is the lb_routing_decision_seconds histogram.
func (m *Metrics) Routing() prometheus.Histogram { return m.routing }

// Retry counts one dispatched retry.
func (m *Metrics) Retry() { m.retries.Inc() }

// Failover counts one request routed past a non-routable owner.
func (m *Metrics) Failover() { m.failovers.Inc() }

// NoBackendAvailable counts a request the LB answered 503 because no backend
// was routable.
func (m *Metrics) NoBackendAvailable() { m.noBackend503.Inc() }

// RegisterDropped exposes f (health.Checker.Dropped) as
// lb_passive_reports_dropped_total.
func (m *Metrics) RegisterDropped(f func() uint64) {
	m.reg.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "lb_passive_reports_dropped_total",
		Help: "Passive failure reports dropped because the health checker's channel was full.",
	}, func() float64 { return float64(f()) }))
}

// SetState sets backend id's lb_backend_up and lb_backend_state from s.
func (m *Metrics) SetState(id string, s pool.State) {
	up := 0.0
	if s.Routable() {
		up = 1
	}
	m.up.WithLabelValues(id).Set(up)
	m.state.WithLabelValues(id).Set(float64(s))
}

// InitStates sets the gauges of every backend in snap from its health.
func (m *Metrics) InitStates(snap *pool.Snapshot) {
	for i, b := range snap.Backends {
		m.SetState(b.ID, snap.Health[i])
	}
}

// Transition records a health state change. It has the signature of
// health.Checker.OnTransition and runs on the checker's writer goroutine.
func (m *Metrics) Transition(id string, from, to pool.State) {
	m.transitions.WithLabelValues(id, from.String(), to.String()).Inc()
	m.SetState(id, to)
}

// ForgetBackend deletes every series labelled backend=id. Discovery (M6) calls
// it, via the health checker, after a snapshot without id has been stored. A
// request still in flight on the old snapshot may increment a deleted handle;
// that increment is lost, which is harmless.
func (m *Metrics) ForgetBackend(id string) {
	for _, v := range m.backendVecs {
		v.DeletePartialMatch(prometheus.Labels{"backend": id})
	}
}

// DiscoveryError records a rejected discovery poll or membership update.
func (m *Metrics) DiscoveryError(provider, reason string) {
	m.discErrors.WithLabelValues(provider, reason).Inc()
	m.discLastOK.WithLabelValues(provider).Set(0)
}

// DiscoveryOK records a poll that produced a usable membership list at t.
func (m *Metrics) DiscoveryOK(provider string, t time.Time) {
	m.discLastOK.WithLabelValues(provider).Set(1)
	m.discLastSuccess.WithLabelValues(provider).Set(float64(t.UnixNano()) / 1e9)
}

// MembershipChanged records an applied membership change that left n backends.
// It runs on the checker's writer goroutine.
func (m *Metrics) MembershipChanged(n int) {
	m.discChanges.Inc()
	m.discBackends.Set(float64(n))
}

// SetBackendCount sets lb_discovery_backends (at startup).
func (m *Metrics) SetBackendCount(n int) { m.discBackends.Set(float64(n)) }

// Backend holds one backend's pre-resolved request-path handles. It is built
// with the snapshot (proxy.NewSnapshot), never per request.
type Backend struct {
	id       string
	codes    [len(knownCodes)]prometheus.Counter
	upstream prometheus.Observer
	vec      *prometheus.CounterVec // slow path for codes not in knownCodes
}

// ForBackend resolves the handles for backend id. Calling it again for the
// same id returns handles to the same series.
func (m *Metrics) ForBackend(id string) *Backend {
	b := &Backend{id: id, upstream: m.upstream.WithLabelValues(id), vec: m.requests}
	for i, c := range knownCodes {
		b.codes[i] = m.requests.WithLabelValues(id, strconv.Itoa(c))
	}
	return b
}

// Request counts one client request answered with code by this backend. Known
// codes are one atomic add. Other codes resolve their series on each call,
// which allocates; they are rare and bounded (net/http allows 100–999).
func (b *Backend) Request(code int) {
	if i := codeIndex(code); i >= 0 {
		b.codes[i].Inc()
		return
	}
	b.vec.WithLabelValues(b.id, strconv.Itoa(code)).Inc()
}

// Upstream is the backend's lb_upstream_duration_seconds observer.
func (b *Backend) Upstream() prometheus.Observer { return b.upstream }

// Handler serves g in the Prometheus text format at any path.
func Handler(g prometheus.Gatherer) http.Handler {
	return promhttp.HandlerFor(g, promhttp.HandlerOpts{})
}

// Mux returns a handler that serves Handler(g) at /metrics only.
func Mux(g prometheus.Gatherer) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", Handler(g))
	return mux
}

// NewRegistry returns a registry with the Go runtime and process collectors,
// which the default registry would have had.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return reg
}

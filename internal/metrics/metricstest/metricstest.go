// Package metricstest reads metric values out of a Prometheus Gatherer for
// tests. It exists instead of client_golang's prometheus/testutil, which would
// add a new module (github.com/kylelemons/godebug) to go.mod.
package metricstest

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// Value returns the value of the series name{labels} in g: a counter or gauge
// value, or a histogram's sample count. labels are name/value pairs and must
// match the series' labels exactly. A missing series is 0.
func Value(tb testing.TB, g prometheus.Gatherer, name string, labels ...string) float64 {
	tb.Helper()
	v, _ := find(tb, g, name, labels)
	return v
}

// Exists reports whether the series name{labels} is present in g.
func Exists(tb testing.TB, g prometheus.Gatherer, name string, labels ...string) bool {
	tb.Helper()
	_, ok := find(tb, g, name, labels)
	return ok
}

// Sum returns the sum of Value over every series of name in g whose labels
// include the given pairs (none: every series).
func Sum(tb testing.TB, g prometheus.Gatherer, name string, labels ...string) float64 {
	tb.Helper()
	want := pairs(tb, labels)
	var sum float64
	for _, mf := range gather(tb, g) {
		if mf.GetName() != name {
			continue
		}
	series:
		for _, m := range mf.GetMetric() {
			have := map[string]string{}
			for _, lp := range m.GetLabel() {
				have[lp.GetName()] = lp.GetValue()
			}
			for k, v := range want {
				if have[k] != v {
					continue series
				}
			}
			sum += value(m.GetCounter().GetValue(), m.GetGauge().GetValue(), m.GetHistogram().GetSampleCount())
		}
	}
	return sum
}

// Count returns how many series of name in g have label=value (or every
// series of name if label is "").
func Count(tb testing.TB, g prometheus.Gatherer, name, label, value string) int {
	tb.Helper()
	n := 0
	for _, mf := range gather(tb, g) {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if label == "" {
				n++
				continue
			}
			for _, lp := range m.GetLabel() {
				if lp.GetName() == label && lp.GetValue() == value {
					n++
				}
			}
		}
	}
	return n
}

func find(tb testing.TB, g prometheus.Gatherer, name string, labels []string) (float64, bool) {
	tb.Helper()
	want := pairs(tb, labels)
	for _, mf := range gather(tb, g) {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			if len(m.GetLabel()) != len(want) {
				continue
			}
			match := true
			for _, lp := range m.GetLabel() {
				if v, ok := want[lp.GetName()]; !ok || v != lp.GetValue() {
					match = false
					break
				}
			}
			if match {
				return value(m.GetCounter().GetValue(), m.GetGauge().GetValue(), m.GetHistogram().GetSampleCount()), true
			}
		}
	}
	return 0, false
}

// value picks whichever field is set; at most one is non-zero per series.
func value(counter, gauge float64, histCount uint64) float64 {
	return counter + gauge + float64(histCount)
}

func pairs(tb testing.TB, labels []string) map[string]string {
	tb.Helper()
	if len(labels)%2 != 0 {
		tb.Fatalf("metricstest: odd number of label arguments: %q", labels)
	}
	m := make(map[string]string, len(labels)/2)
	for i := 0; i < len(labels); i += 2 {
		m[labels[i]] = labels[i+1]
	}
	return m
}

func gather(tb testing.TB, g prometheus.Gatherer) []*dto.MetricFamily {
	tb.Helper()
	mfs, err := g.Gather()
	if err != nil {
		tb.Fatalf("metricstest: gather: %v", err)
	}
	return mfs
}

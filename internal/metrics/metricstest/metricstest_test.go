package metricstest

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestReaders(t *testing.T) {
	reg := prometheus.NewRegistry()
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "c_total", Help: "h"}, []string{"backend", "code"})
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: "g", Help: "h"})
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "h_seconds", Help: "h"}, []string{"backend"})
	reg.MustRegister(c, g, h)
	c.WithLabelValues("a", "200").Add(2)
	c.WithLabelValues("a", "503").Add(1)
	c.WithLabelValues("b", "200").Add(4)
	g.Set(3)
	h.WithLabelValues("a").Observe(1)
	h.WithLabelValues("a").Observe(2)

	tests := []struct {
		name string
		got  func() float64
		want float64
	}{
		{"counter exact", func() float64 { return Value(t, reg, "c_total", "backend", "a", "code", "200") }, 2},
		{"counter partial labels don't match exactly", func() float64 { return Value(t, reg, "c_total", "backend", "a") }, 0},
		{"missing series", func() float64 { return Value(t, reg, "c_total", "backend", "z", "code", "200") }, 0},
		{"missing metric", func() float64 { return Value(t, reg, "nope") }, 0},
		{"gauge", func() float64 { return Value(t, reg, "g") }, 3},
		{"histogram count", func() float64 { return Value(t, reg, "h_seconds", "backend", "a") }, 2},
		{"sum all", func() float64 { return Sum(t, reg, "c_total") }, 7},
		{"sum by backend", func() float64 { return Sum(t, reg, "c_total", "backend", "a") }, 3},
		{"sum by code", func() float64 { return Sum(t, reg, "c_total", "code", "200") }, 6},
		{"count by backend", func() float64 { return float64(Count(t, reg, "c_total", "backend", "a")) }, 2},
		{"count all", func() float64 { return float64(Count(t, reg, "c_total", "", "")) }, 3},
		{"exists", func() float64 {
			if Exists(t, reg, "c_total", "backend", "b", "code", "200") && !Exists(t, reg, "c_total", "backend", "b", "code", "503") {
				return 1
			}
			return 0
		}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.got(); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

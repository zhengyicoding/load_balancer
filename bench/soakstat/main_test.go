package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFit(t *testing.T) {
	tests := []struct {
		name          string
		xs, ys        []float64
		slope         float64
		ciAboveZero   bool
		ciIncludeZero bool
	}{
		{"exact line", []float64{0, 1, 2, 3}, []float64{1, 3, 5, 7}, 2, true, false},
		{"flat", []float64{0, 1, 2, 3, 4}, []float64{5, 5, 5, 5, 5}, 0, false, true},
		{"noise around flat", []float64{0, 1, 2, 3, 4, 5}, []float64{10, 12, 9, 11, 10, 12}, 3.0 / 17.5, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := fit(tt.xs, tt.ys)
			if math.Abs(f.Slope-tt.slope) > 1e-9 {
				t.Errorf("slope = %v, want %v", f.Slope, tt.slope)
			}
			if got := f.CILow > 0; got != tt.ciAboveZero {
				t.Errorf("CI low %v > 0 = %v, want %v", f.CILow, got, tt.ciAboveZero)
			}
			if got := f.CILow <= 0 && f.CIHigh >= 0; got != tt.ciIncludeZero {
				t.Errorf("CI [%v, %v] includes 0 = %v, want %v", f.CILow, f.CIHigh, got, tt.ciIncludeZero)
			}
		})
	}
	if f := fit([]float64{1, 2}, []float64{1, 2}); !math.IsInf(f.CILow, -1) {
		t.Errorf("2 points: CI low %v, want -Inf (no degrees of freedom)", f.CILow)
	}
}

func TestTCrit95(t *testing.T) {
	tests := []struct {
		df   int
		want float64
	}{{0, math.Inf(1)}, {1, 12.706}, {2, 4.303}, {29, 2.045}, {30, 2.042}, {45, 2.021}, {1000, 1.980}}
	for _, tt := range tests {
		if got := tCrit95(tt.df); got != tt.want {
			t.Errorf("tCrit95(%d) = %v, want %v", tt.df, got, tt.want)
		}
	}
}

// samples builds 61 samples over 1800 s with f(t) as the value of every
// verdict series named in fs (others constant 100).
func samples(fs map[string]func(float64) float64) []Sample {
	var out []Sample
	for k := 0; k <= 60; k++ {
		t := float64(k) * 30
		v := map[string]float64{"lb_panic_entries_total": 0}
		for _, n := range verdictSeries {
			v[n] = 100
			if f, ok := fs[n]; ok {
				v[n] = f(t)
			}
		}
		out = append(out, Sample{T: t, Values: v})
	}
	return out
}

func TestDecide(t *testing.T) {
	const D = 1800.0
	settle := func(t float64) float64 { return 200 - 100*math.Exp(-t/120) } // ramps, then flat
	linear := func(t float64) float64 { return 100 + t/10 }                 // +90 over the second half: r2 ≈ 37%
	slow := func(t float64) float64 { return 100 + t/1000 }                 // +0.9 per half: < 5%
	saw := func(t float64) float64 {                                        // GC sawtooth around a flat level
		if int(t/30)%2 == 0 {
			return 90
		}
		return 110
	}
	ok := Load{N: 9000000, Throughput: 5000}
	tests := []struct {
		name  string
		fs    map[string]func(float64) float64
		load  Load
		panic float64
		want  string
	}{
		{"all flat", nil, ok, 0, Plateau},
		{"heap settles", map[string]func(float64) float64{"go_memstats_heap_inuse_bytes": settle}, ok, 0, Plateau},
		{"heap sawtooth", map[string]func(float64) float64{"go_memstats_heap_inuse_bytes": saw}, ok, 0, Plateau},
		{"heap grows linearly", map[string]func(float64) float64{"go_memstats_heap_inuse_bytes": linear}, ok, 0, Leak},
		{"goroutines grow", map[string]func(float64) float64{"go_goroutines": linear}, ok, 0, Leak},
		{"slow growth below the limit", map[string]func(float64) float64{"go_memstats_heap_inuse_bytes": slow}, ok, 0, Plateau},
		{"only RSS grows", map[string]func(float64) float64{"process_resident_memory_bytes": linear}, ok, 0, Inconclusive},
		{"only fds grow", map[string]func(float64) float64{"process_open_fds": linear}, ok, 0, Inconclusive},
		{"errors", nil, Load{N: 9000000, Errors: 1, Throughput: 5000}, 0, Inconclusive},
		{"throughput short", nil, Load{N: 8000000, Throughput: 4900}, 0, Inconclusive},
		{"panic", nil, ok, 1, Inconclusive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ss := samples(tt.fs)
			r := &Report{Rate: 5000, Duration: D, Samples: ss, Load: tt.load, Panic: tt.panic}
			for _, n := range verdictSeries {
				r.Trends = append(r.Trends, trend(n, ss, D))
			}
			decide(r)
			if r.Verdict != tt.want {
				t.Errorf("verdict = %s (%v), want %s", r.Verdict, r.Reasons, tt.want)
			}
		})
	}
}

func TestReadLoad(t *testing.T) {
	const t0 = int64(1_000_000_000_000)
	var b strings.Builder
	row := func(offMS int64, code int, latMS int64) {
		fmt.Fprintf(&b, "%d,%d,%d,0,33,,,,%d,GET,http://lb:8080/,\n", t0+offMS*1e6, code, latMS*1e6, offMS)
	}
	row(-5, 200, 1)     // before t0: ignored
	row(0, 200, 1)      // bin 0
	row(10_000, 200, 3) // bin 0
	row(29_999, 503, 9) // bin 0, error
	row(30_000, 200, 2) // bin 1
	row(60_000, 200, 1) // at the end: ignored
	l, err := readLoad(strings.NewReader(b.String()), t0, 60, 30)
	if err != nil {
		t.Fatal(err)
	}
	if l.N != 4 || l.Errors != 1 || l.Codes["200"] != 3 || l.Codes["503"] != 1 || len(l.Bins) != 2 {
		t.Fatalf("load = %+v", l)
	}
	if b0 := l.Bins[0]; b0.N != 3 || b0.Errors != 1 || b0.P50 != 3e6 || b0.Max != 9e6 {
		t.Errorf("bin 0 = %+v", b0)
	}
	if l.Throughput != 3.0/60 || l.Achieved != 4.0/60 {
		t.Errorf("throughput %v achieved %v", l.Throughput, l.Achieved)
	}
}

func TestReadSamples(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "metrics"), 0o755); err != nil {
		t.Fatal(err)
	}
	expo := `# HELP go_goroutines x
go_goroutines 42
go_memstats_heap_inuse_bytes 1.048576e+06
go_gc_duration_seconds{quantile="0.5"} 0.0001
go_gc_duration_seconds_count 7
lb_requests_total{backend="b1",code="200"} 5
`
	if err := os.WriteFile(filepath.Join(dir, "metrics", "0000.txt"), []byte(expo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "samples.tsv"), []byte("0\t1700000000.000\t0.000\tmetrics/0000.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := readSamples(dir)
	if err != nil {
		t.Fatal(err)
	}
	v := ss[0].Values
	if len(ss) != 1 || v["go_goroutines"] != 42 || v["go_memstats_heap_inuse_bytes"] != 1<<20 || v["go_gc_duration_seconds_count"] != 7 {
		t.Errorf("samples = %+v", ss)
	}
	if _, ok := v["lb_requests_total"]; ok {
		t.Error("labelled series read as a scalar")
	}
}

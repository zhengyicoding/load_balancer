package main

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func vec(pairs ...string) string {
	var parts []string
	for i := 0; i < len(pairs); i += 2 {
		parts = append(parts, `{"metric":{"le":"`+pairs[i]+`"},"value":[1700000000.0,"`+pairs[i+1]+`"]}`)
	}
	return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(parts, ",") + `]}}`
}

func TestQuantileBucket(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		q       float64
		wantLo  float64
		wantUp  float64
		wantErr string
	}{
		{"all in first bucket", vec("1e-06", "1000", "2.5e-06", "1000", "+Inf", "1000"), 0.99, 0, 1e-6, ""},
		{"exactly at boundary", vec("1e-06", "99", "2.5e-06", "100", "+Inf", "100"), 0.99, 0, 1e-6, ""},
		{"just over boundary", vec("1e-06", "98", "2.5e-06", "100", "+Inf", "100"), 0.99, 1e-6, 2.5e-6, ""},
		{"unsorted input", vec("+Inf", "100", "2.5e-06", "100", "1e-06", "50"), 0.99, 1e-6, 2.5e-6, ""},
		{"tail in +Inf", vec("1e-06", "10", "+Inf", "100"), 0.99, 1e-6, math.Inf(1), ""},
		{"extrapolated non-monotonic", vec("1e-06", "990.2", "2.5e-06", "989.9", "+Inf", "1000"), 0.99, 0, 1e-6, ""},
		{"median", vec("1e-06", "40", "2.5e-06", "60", "+Inf", "100"), 0.5, 1e-6, 2.5e-6, ""},
		{"zero total", vec("1e-06", "0", "+Inf", "0"), 0.99, 0, 0, "total count is 0"},
		{"empty", vec(), 0.99, 0, 0, "empty result"},
		{"no +Inf", vec("1e-06", "1"), 0.99, 0, 0, "no +Inf"},
		{"error status", `{"status":"error","error":"bad query"}`, 0.99, 0, 0, "bad query"},
		{"matrix", `{"status":"success","data":{"resultType":"matrix","result":[]}}`, 0.99, 0, 0, "want vector"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := parse(strings.NewReader(tt.body))
			var v verdict
			if err == nil {
				var bs []sample
				bs, err = buckets(resp)
				if err == nil {
					v, err = quantileBucket(bs, tt.q)
				}
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if v.lower != tt.wantLo || v.upper != tt.wantUp {
				t.Errorf("bucket = (%g, %g], want (%g, %g]", v.lower, v.upper, tt.wantLo, tt.wantUp)
			}
		})
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	fast := write("fast.json", vec("1e-06", "995", "0.0005", "1000", "0.001", "1000", "+Inf", "1000"))
	slow := write("slow.json", vec("0.0005", "900", "0.001", "995", "+Inf", "1000"))
	val := write("val.json", `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000.0,"9.95e-07"]}]}}`)
	two := write("two.json", vec("1e-06", "1", "+Inf", "1"))
	tests := []struct {
		name    string
		cmd     string
		args    []string
		wantOut string
		wantErr error
		anyErr  bool
	}{
		{"bucket passes lt", "bucket", []string{"-file", fast, "-lt", "0.001", "-label", "steady"}, "[steady] p99 falls in the ≤ 1µs bucket (bucket resolution: (0, 1µs])", nil, false},
		{"bucket at 1ms is not < 1ms", "bucket", []string{"-file", slow, "-lt", "0.001"}, "p99 falls in the ≤ 1ms bucket (bucket resolution: (500µs, 1ms])", errThreshold, false},
		{"value is labelled interpolated", "value", []string{"-file", val}, "histogram_quantile returned 9.95e-07 (= 995ns). This is Prometheus' linear interpolation", nil, false},
		{"value wants one sample", "value", []string{"-file", two}, "", nil, true},
		{"unknown command", "nope", []string{"-file", val}, "", nil, true},
		{"missing file", "bucket", []string{"-file", filepath.Join(dir, "missing")}, "", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out strings.Builder
			err := run(tt.cmd, tt.args, &out)
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("err = %v, want %v", err, tt.wantErr)
				}
			case tt.anyErr:
				if err == nil {
					t.Error("want an error")
				}
			case err != nil:
				t.Errorf("err = %v", err)
			}
			if !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("output %q missing %q", out.String(), tt.wantOut)
			}
		})
	}
}

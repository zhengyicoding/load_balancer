package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseResults(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantN    int
		wantHost string
		wantErr  string
	}{
		{"vegeta v12 csv", "1795993236851825632,200,17485500,0,12,,Ym9keQ==,,0,GET,http://lb:8080/,\n", 1, "lb:8080", ""},
		{"error with quotes", `1795993236851825632,0,17485500,0,0,"Get ""http://x/"": refused",,,0,GET,http://x/,` + "\n", 1, "x", ""},
		{"sorted by timestamp", "2,200,1,0,0,,,,1,GET,http://b/,\n1,200,1,0,0,,,,0,GET,http://a/,\n", 2, "a", ""},
		{"too few fields", "1,200,3\n", 0, "", "fields"},
		{"bad latency", "1,200,x,0,0,\n", 0, "", "invalid syntax"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rs, err := parseResults(strings.NewReader(tt.in))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(rs) != tt.wantN || rs[0].Host != tt.wantHost {
				t.Fatalf("got %+v, want %d results, first host %q", rs, tt.wantN, tt.wantHost)
			}
		})
	}
}

func TestNearestRank(t *testing.T) {
	v := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	tests := []struct {
		q    float64
		want int64
	}{{0.5, 5}, {0.99, 10}, {0.1, 1}, {0.11, 2}, {1, 10}, {0, 1}}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.q), func(t *testing.T) {
			if got := nearestRank(v, tt.q); got != tt.want {
				t.Errorf("q=%v: got %d, want %d", tt.q, got, tt.want)
			}
		})
	}
}

// synth makes n requests at rate/s starting at t0, each with latency lat.
func synth(t0 int64, n, rate int, lat time.Duration, code func(i int) int) []Result {
	rs := make([]Result, n)
	for i := range rs {
		rs[i] = Result{TS: t0 + int64(i)*int64(time.Second)/int64(rate), Code: code(i), Latency: int64(lat), Host: "lb:8080"}
	}
	return rs
}

func TestMeasure(t *testing.T) {
	ok := func(int) int { return 200 }
	tests := []struct {
		name        string
		rs          []Result
		warmup, dur time.Duration
		wantN       int
		wantDropped int
		wantErrors  int
		wantRate    float64 // achieved, ±1%
		wantErr     string
	}{
		{"steady 1000 rps", synth(0, 3000, 1000, time.Millisecond, ok), time.Second, 2 * time.Second, 2000, 1000, 0, 1000, ""},
		{"warmup longer than run", synth(0, 100, 1000, time.Millisecond, ok), time.Second, time.Second, 0, 0, 0, 0, "only 0 requests"},
		{"errors counted", synth(0, 2000, 1000, time.Millisecond, func(i int) int {
			if i%100 == 0 {
				return 502
			}
			return 200
		}), 0, 2 * time.Second, 2000, 0, 20, 1000, ""},
		{"generator lagging", synth(0, 1000, 500, time.Millisecond, ok), 0, 2 * time.Second, 1000, 0, 0, 500, ""},
		// Sends stop after 1 s of a 2 s window: the rate is over the window, not the span.
		{"generator stops early", synth(0, 1000, 1000, time.Millisecond, ok), 0, 2 * time.Second, 1000, 0, 0, 500, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, err := measure(tt.rs, tt.rs[0].TS+int64(tt.warmup), tt.dur)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if l.N != tt.wantN || l.WarmupDropped != tt.wantDropped || l.Errors != tt.wantErrors {
				t.Errorf("n=%d dropped=%d errors=%d, want %d %d %d", l.N, l.WarmupDropped, l.Errors, tt.wantN, tt.wantDropped, tt.wantErrors)
			}
			if math.Abs(l.AchievedRate-tt.wantRate) > 0.01*tt.wantRate {
				t.Errorf("achieved %.2f, want ≈ %.0f", l.AchievedRate, tt.wantRate)
			}
			if l.P50 != int64(time.Millisecond) || l.Max != int64(time.Millisecond) {
				t.Errorf("p50=%d max=%d, want 1ms", l.P50, l.Max)
			}
		})
	}
}

const expoStart = `# HELP lb_routing_decision_seconds x
# TYPE lb_routing_decision_seconds histogram
lb_routing_decision_seconds_bucket{le="1e-06"} 100
lb_routing_decision_seconds_bucket{le="2.5e-06"} 110
lb_routing_decision_seconds_bucket{le="+Inf"} 110
lb_routing_decision_seconds_sum 0.0001
lb_routing_decision_seconds_count 110
lb_requests_total{backend="b1",code="200"} 50
lb_requests_total{backend="b2",code="200"} 60
`

const expoEnd = `lb_routing_decision_seconds_bucket{le="1e-06"} 1050
lb_routing_decision_seconds_bucket{le="2.5e-06"} 1105
lb_routing_decision_seconds_bucket{le="+Inf"} 1110
lb_requests_total{backend="b1",code="200"} 550
lb_requests_total{backend="b2",code="200"} 555
lb_requests_total{backend="b2",code="502"} 5
`

func TestHistogramAndCounterDiff(t *testing.T) {
	start, err := parseExposition(strings.NewReader(expoStart))
	if err != nil {
		t.Fatal(err)
	}
	end, err := parseExposition(strings.NewReader(expoEnd))
	if err != nil {
		t.Fatal(err)
	}
	bs, err := histogramDiff(start, end, "lb_routing_decision_seconds")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		q           float64
		upper, frac float64
	}{
		{0.90, 1e-6, 950.0 / 1000},   // 950 of 1000 ≤ 1 µs
		{0.99, 2.5e-6, 995.0 / 1000}, // 995 ≤ 2.5 µs reaches 990
		{0.999, math.Inf(1), 1},      // only +Inf reaches 999
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.q), func(t *testing.T) {
			b, err := quantileBucket(bs, tt.q)
			if err != nil {
				t.Fatal(err)
			}
			if b.Upper != tt.upper || b.Total != 1000 || math.Abs(b.Fraction-tt.frac) > 1e-12 {
				t.Errorf("got %+v, want upper %v fraction %v of 1000", b, tt.upper, tt.frac)
			}
		})
	}
	pb := counterDiff(start, end, "lb_requests_total", "backend")
	if pb["b1"] != 500 || pb["b2"] != 500 {
		t.Errorf("per backend %v, want b1=500 b2=500", pb)
	}
}

func TestParseExpositionErrors(t *testing.T) {
	tests := []struct{ name, in string }{
		{"no value", "foo{a=\"b\"}\n"},
		{"bad label", "foo{a=b} 1\n"},
		{"bad number", "foo 1x\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseExposition(strings.NewReader(tt.in)); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestParseStatsAndCPU(t *testing.T) {
	in := strings.Join([]string{
		`100.0 {"Name":"lb-lb-1","CPUPerc":"150.00%","MemUsage":"20MiB / 7.75GiB"}`,
		`100.0 {"Name":"lb-backend1-1","CPUPerc":"50.00%","MemUsage":"10MiB / 7.75GiB"}`,
		`100.0 {"Name":"lb-backend2-1","CPUPerc":"60.00%","MemUsage":"1.5GiB / 7.75GiB"}`,
		`100.0 {"Name":"lb-vegeta-bench","CPUPerc":"280.00%","MemUsage":"500kB / 7.75GiB"}`,
		`101.0 {"Name":"lb-lb-1","CPUPerc":"290.00%","MemUsage":"22MiB / 7.75GiB"}`,
		`101.0 {"Name":"lb-prometheus-1","CPUPerc":"--","MemUsage":"-- / --"}`,
		`200.0 {"Name":"lb-lb-1","CPUPerc":"10.00%","MemUsage":"22MiB / 7.75GiB"}`, // outside the window
	}, "\n")
	ss, err := parseStats(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	cpus := map[string]string{"lb": "3-5", "backends": "6-8", "vegeta": "0-2", "vm_cpus": "10"}
	got, err := cpuByRole(ss, 99, 150, cpus)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		role                  string
		median, max, cap, mem float64
	}{
		{"lb", 220, 290, 300, 22},
		{"backends", 110, 110, 300, 1536},
		{"vegeta", 280, 280, 300, 500e3 / (1 << 20)},
		{"vm-total", 415, 540, 1000, 0}, // t=100: 150+50+60+280; t=101: 290; cap = 10 VM CPUs
	}
	for _, tt := range tests {
		t.Run(tt.role, func(t *testing.T) {
			c := got[tt.role]
			if c.MedianPct != tt.median || c.MaxPct != tt.max || c.CapPct != tt.cap || math.Abs(c.MaxMemMiB-tt.mem) > 1e-9 {
				t.Errorf("got %+v, want median %v max %v cap %v mem %v", c, tt.median, tt.max, tt.cap, tt.mem)
			}
		})
	}
}

func TestCPUSetSize(t *testing.T) {
	tests := []struct {
		in      string
		want    int
		wantErr bool
	}{{"0-2", 3, false}, {"9", 1, false}, {"0-1,4,6-8", 6, false}, {"3-4", 2, false}, {"2-1", 0, true}, {"x", 0, true}}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := cpusetSize(tt.in)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("got %d, %v; want %d, err=%v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestRole(t *testing.T) {
	tests := map[string]string{
		"lb-lb-1": "lb", "lb-backend3-1": "backends", "lb-prometheus-1": "prometheus",
		"lb-vegeta-bench": "vegeta", "something": "other",
	}
	for in, want := range tests {
		if got := role(in); got != want {
			t.Errorf("role(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassify(t *testing.T) {
	cpu := func(vegeta, lb float64) map[string]RoleCPU {
		return map[string]RoleCPU{
			"vegeta":   {Samples: 5, MaxPct: vegeta, CapPct: 300},
			"lb":       {Samples: 5, MaxPct: lb, CapPct: 300},
			"vm-total": {Samples: 5, MedianPct: 400, MaxPct: 500},
		}
	}
	tests := []struct {
		name      string
		lat       Latency
		cpu       map[string]RoleCPU
		wantFlags string
		wantEvid  string
	}{
		{"clean", Latency{N: 1000, AchievedRate: 1000, Throughput: 999.9}, cpu(50, 50), "", ""},
		{"send rate short", Latency{N: 1000, AchievedRate: 980, Throughput: 980}, cpu(50, 50), FlagGeneratorLimited + "," + FlagNotSustained, "achieved send rate"},
		{"vegeta pegged", Latency{N: 1000, AchievedRate: 1000, Throughput: 1000}, cpu(275, 50), FlagGeneratorLimited, "vegeta CPU max"},
		{"errors, lb pegged", Latency{N: 1000, AchievedRate: 1000, Throughput: 1000, Errors: 3, ErrorRate: 0.003}, cpu(50, 295), FlagNotSustained, "lb CPU max 295.0%"},
		{"throughput short", Latency{N: 1000, AchievedRate: 1000, Throughput: 900}, cpu(50, 50), FlagNotSustained, "throughput 900.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &Row{Meta: Meta{Rate: 1000, CPUSets: map[string]string{"vm_cpus": "10"}}, Latency: tt.lat, CPU: tt.cpu}
			classify(r)
			if got := strings.Join(r.Flags, ","); got != tt.wantFlags {
				t.Errorf("flags %q, want %q", got, tt.wantFlags)
			}
			ev := strings.Join(r.Evidence, "\n")
			if tt.wantEvid == "" && ev != "" || !strings.Contains(ev, tt.wantEvid) {
				t.Errorf("evidence %q, want it to contain %q", ev, tt.wantEvid)
			}
			if tt.wantFlags != "" && !strings.Contains(ev, "VM total CPU") {
				t.Errorf("flagged run without VM total evidence: %q", ev)
			}
		})
	}
}

func TestBucketJSONRoundTrip(t *testing.T) {
	for _, upper := range []float64{2.5e-6, math.Inf(1)} {
		b, err := json.Marshal(Bucket{Q: 0.99, Upper: upper, Total: 1})
		if err != nil {
			t.Fatal(err)
		}
		var got Bucket
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got.Upper != upper {
			t.Errorf("round trip %v -> %s -> %v", upper, b, got.Upper)
		}
	}
}

// TestRunAndSummary runs both commands end to end on a synthetic series: an LB
// run and a direct-rr run at the same rate, so the LB-added line is printed.
func TestRunAndSummary(t *testing.T) {
	series := t.TempDir()
	write := func(dir, name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t0 := int64(1_800_000_000) * int64(time.Second)
	for _, tc := range []struct {
		target string
		lat    time.Duration
		url    string
	}{{"lb", 2 * time.Millisecond, "http://lb:8080/"}, {"direct-rr", 1500 * time.Microsecond, "http://backend1:9000/"}} {
		dir := filepath.Join(series, tc.target)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		meta := Meta{Label: "main", Target: tc.target, Rate: 1000, Rep: 1, WarmupS: 1, DurationS: 2, HostStart: 1_800_000_000 - 0.1,
			Generator: "container", CPUSets: map[string]string{"vegeta": "0-2", "lb": "3-5", "vm_cpus": "10"}}
		b, _ := json.Marshal(meta)
		write(dir, "meta.json", string(b))
		var csv bytes.Buffer
		for i, r := range synth(t0, 3000, 1000, tc.lat, func(int) int { return 200 }) {
			fmt.Fprintf(&csv, "%d,%d,%d,0,2,,,,%d,GET,%s,\n", r.TS, r.Code, r.Latency, i, tc.url)
		}
		write(dir, "results.csv", csv.String())
		write(dir, "stats.txt", `1800000001.5 {"Name":"lb-lb-1","CPUPerc":"40.00%","MemUsage":"20MiB / 7.75GiB"}`+"\n")
		write(dir, "metrics-start.txt", expoStart)
		write(dir, "metrics-end.txt", expoEnd)
		write(dir, "prom-routing.txt", "[x] p99 falls in the ≤ 2.5µs bucket\n")
		var out bytes.Buffer
		if err := run("run", []string{"-dir", dir}, &out); err != nil {
			t.Fatalf("%s: %v", tc.target, err)
		}
		if !strings.Contains(out.String(), " ok\n") {
			t.Errorf("%s: run not ok:\n%s", tc.target, out.String())
		}
	}
	var out bytes.Buffer
	if err := run("summary", []string{"-dir", series}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"p50 +0.500 ms (lb 2.000 − direct 1.500)", "≤2.5µs", "1/1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("summary missing %q:\n%s", want, out.String())
		}
	}
}

func TestLBCounters(t *testing.T) {
	const start = `lb_requests_total{backend="b1",code="200"} 100
lb_requests_total{backend="none",code="503"} 4
lb_backend_state_transitions_total{backend="b1",from="UP",to="SUSPECT"} 1
lb_panic_entries_total 1
lb_panic_seconds_total 2.5
lb_panic_mode 0
lb_retries_total 3
lb_failovers_total 0
lb_passive_reports_dropped_total 0
`
	const end = `lb_requests_total{backend="b1",code="200"} 1100
lb_requests_total{backend="b1",code="502"} 7
lb_requests_total{backend="none",code="503"} 10
lb_backend_state_transitions_total{backend="b1",from="UP",to="SUSPECT"} 3
lb_backend_state_transitions_total{backend="b2",from="SUSPECT",to="DOWN"} 2
lb_panic_entries_total 4
lb_panic_seconds_total 10
lb_panic_mode 1
lb_retries_total 5
lb_failovers_total 9
lb_passive_reports_dropped_total 11
`
	parse := func(s string) []promSample {
		ss, err := parseExposition(strings.NewReader(s))
		if err != nil {
			t.Fatal(err)
		}
		return ss
	}
	c := lbCounters(parse(start), parse(end))
	tests := []struct {
		name      string
		got, want any
	}{
		{"codes", countsText(c.Codes), "200=1000 502=7 503=6"},
		{"no backend", countsText(c.NoBackend), "503=6"},
		{"transitions", transitionsText(c.Transitions), "total 4 b1[UP>SUSPECT=2] b2[SUSPECT>DOWN=2]"},
		{"panic entries", c.PanicEntries, 3.0},
		{"panic seconds", c.PanicSeconds, 7.5},
		{"panic mode end", c.PanicModeEnd, 1.0},
		{"has panic", c.HasPanic, true},
		{"retries", c.Retries, 2.0},
		{"failovers", c.Failovers, 9.0},
		{"dropped", c.PassiveDropped, 11.0},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s = %v, want %v", tt.name, tt.got, tt.want)
		}
	}
	// An M8 LB without the panic metrics.
	if c := lbCounters(nil, parse(`lb_retries_total 1`)); c.HasPanic || countsText(c.Codes) != "none" {
		t.Errorf("pre-M8.5 metrics: HasPanic %v, codes %s", c.HasPanic, countsText(c.Codes))
	}
}

// Command soakstat analyzes a bench/soak.sh run (M8.5): the LB's process
// series sampled from /metrics, latency and errors per time bin from vegeta's
// CSV (streamed on stdin), and the leak verdict.
//
// Verdict rule (fixed before the soak was run; docs/ARCHITECTURE.md):
//   - The samples are split into halves, t ∈ [0, D/2] and [D/2, D] (sharing
//     the midpoint sample). Each series gets an OLS slope per half with a 95%
//     confidence interval (Student t, n−2 degrees of freedom), the ratio
//     slope2/slope1, and r2 = slope2 × (D/2) / median of the second half:
//     the fitted growth over the second half as a share of its level.
//   - A series is "growing" when slope2's CI lower bound is > 0 and r2 > 5%.
//   - INCONCLUSIVE if the run was not sustained (any error, or throughput
//     < 99% of the target) or the LB entered panic mode.
//   - LEAK if heap in use or goroutines are growing.
//   - INCONCLUSIVE if only RSS and/or open fds are growing: those can be the
//     scavenger, fragmentation or connections, which these series can't
//     attribute (the heap diff and heap_idle/released are shown for that).
//   - PLATEAU otherwise: the process settles; no leak at this rate.
//
// The verdict is stated "at <rate> rps": a plateau at one rate does not rule
// out growth at higher concurrency. Growth below 5% of the level per half
// run cannot be flagged (the detection limit).
package main

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Series are the /metrics samples soakstat reads. The first four decide the
// verdict; the rest are context.
var (
	verdictSeries = []string{
		"go_memstats_heap_inuse_bytes",
		"go_goroutines",
		"process_resident_memory_bytes",
		"process_open_fds",
	}
	contextSeries = []string{
		"go_memstats_heap_idle_bytes",
		"go_memstats_heap_released_bytes",
		"go_memstats_heap_objects",
		"go_gc_duration_seconds_count",
		"lb_panic_entries_total",
	}
	// leakSeries are the verdict series whose growth means a leak.
	leakSeries = map[string]bool{"go_memstats_heap_inuse_bytes": true, "go_goroutines": true}
)

const (
	growthLimit = 0.05 // r2 above this, with slope2's CI above 0, is growth
	sustainFrac = 0.99 // throughput below this share of the target: not sustained
)

// Verdicts.
const (
	Plateau      = "PLATEAU"
	Leak         = "LEAK"
	Inconclusive = "INCONCLUSIVE"
)

// Sample is one /metrics scrape: seconds since the start of load, and the
// series values (missing series are absent).
type Sample struct {
	T      float64            `json:"t_s"`
	Values map[string]float64 `json:"values"`
}

// readSamples reads DIR/samples.tsv ("k<TAB>host_unix<TAB>rel_s<TAB>file")
// and each scrape it names.
func readSamples(dir string) ([]Sample, error) {
	f, err := os.Open(filepath.Join(dir, "samples.tsv"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Sample
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Split(strings.TrimSpace(sc.Text()), "\t")
		if len(fs) != 4 {
			return nil, fmt.Errorf("samples.tsv: bad line %q", sc.Text())
		}
		t, err := strconv.ParseFloat(fs[2], 64)
		if err != nil {
			return nil, fmt.Errorf("samples.tsv: %w", err)
		}
		mf, err := os.Open(filepath.Join(dir, fs[3]))
		if err != nil {
			return nil, err
		}
		vals, err := parseScalars(mf)
		mf.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fs[3], err)
		}
		out = append(out, Sample{T: t, Values: vals})
	}
	return out, sc.Err()
}

// parseScalars returns every unlabelled sample in a Prometheus text
// exposition (all the series soakstat uses are unlabelled), plus
// go_gc_duration_seconds_count, which is the summary's count.
func parseScalars(r io.Reader) (map[string]float64, error) {
	out := map[string]float64{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || strings.ContainsRune(line, '{') {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			return nil, fmt.Errorf("bad line %q", line)
		}
		v, err := strconv.ParseFloat(f[1], 64)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", line, err)
		}
		out[f[0]] = v
	}
	return out, sc.Err()
}

// Fit is an OLS line over one half.
type Fit struct {
	N      int     `json:"n"`
	Slope  float64 `json:"slope_per_s"`
	CILow  float64 `json:"ci_low"`
	CIHigh float64 `json:"ci_high"`
	Median float64 `json:"median"`
}

// fit returns the OLS slope of ys over xs with a 95% CI. With fewer than 3
// points the CI is infinite (no degrees of freedom).
func fit(xs, ys []float64) Fit {
	n := len(xs)
	f := Fit{N: n, CILow: math.Inf(-1), CIHigh: math.Inf(1)}
	if n == 0 {
		return f
	}
	f.Median = median(ys)
	if n < 2 {
		return f
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(n)
	my /= float64(n)
	var sxx, sxy float64
	for i := range xs {
		sxx += (xs[i] - mx) * (xs[i] - mx)
		sxy += (xs[i] - mx) * (ys[i] - my)
	}
	if sxx == 0 {
		return f
	}
	f.Slope = sxy / sxx
	if n < 3 {
		return f
	}
	var sse float64
	for i := range xs {
		e := ys[i] - (my + f.Slope*(xs[i]-mx))
		sse += e * e
	}
	se := math.Sqrt(sse / float64(n-2) / sxx)
	t := tCrit95(n - 2)
	f.CILow, f.CIHigh = f.Slope-t*se, f.Slope+t*se
	return f
}

// tCrit95 is the two-sided 95% Student t critical value for df degrees of
// freedom (exact table to 30, then conservative steps).
func tCrit95(df int) float64 {
	table := [...]float64{0, 12.706, 4.303, 3.182, 2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228,
		2.201, 2.179, 2.160, 2.145, 2.131, 2.120, 2.110, 2.101, 2.093, 2.086,
		2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052, 2.048, 2.045, 2.042}
	switch {
	case df <= 0:
		return math.Inf(1)
	case df < len(table):
		return table[df]
	case df < 40:
		return 2.042
	case df < 60:
		return 2.021
	case df < 120:
		return 2.000
	}
	return 1.980
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if n := len(s); n%2 == 1 {
		return s[n/2]
	} else {
		return (s[n/2-1] + s[n/2]) / 2
	}
}

// Trend is one series' halves and the growth test.
type Trend struct {
	Name    string  `json:"name"`
	First   Fit     `json:"first"`
	Second  Fit     `json:"second"`
	Ratio   float64 `json:"slope_ratio"` // slope2 / slope1
	R2      float64 `json:"r2"`          // slope2 × half / median2
	Growing bool    `json:"growing"`
	Missing bool    `json:"missing,omitempty"`
}

func trend(name string, ss []Sample, duration float64) Trend {
	half := duration / 2
	var x1, y1, x2, y2 []float64
	for _, s := range ss {
		v, ok := s.Values[name]
		if !ok {
			continue
		}
		if s.T <= half {
			x1, y1 = append(x1, s.T), append(y1, v)
		}
		if s.T >= half {
			x2, y2 = append(x2, s.T), append(y2, v)
		}
	}
	tr := Trend{Name: name, First: fit(x1, y1), Second: fit(x2, y2)}
	if len(x1)+len(x2) == 0 {
		tr.Missing = true
		return tr
	}
	tr.Ratio = tr.Second.Slope / tr.First.Slope
	if tr.Second.Median != 0 {
		tr.R2 = tr.Second.Slope * half / tr.Second.Median
	}
	tr.Growing = tr.Second.CILow > 0 && tr.R2 > growthLimit
	return tr
}

// Load is the vegeta side of the run.
type Load struct {
	N          int            `json:"n"`
	Errors     int            `json:"errors"`
	Codes      map[string]int `json:"codes"`
	Throughput float64        `json:"throughput"` // successes / duration
	Achieved   float64        `json:"achieved"`   // requests / duration
	Bins       []Bin          `json:"bins"`
}

// Bin is latency and errors of the requests sent in [Start, Start+width).
type Bin struct {
	Start  float64 `json:"start_s"`
	N      int     `json:"n"`
	Errors int     `json:"errors"`
	P50    int64   `json:"p50_ns"`
	P99    int64   `json:"p99_ns"`
	Max    int64   `json:"max_ns"`
}

// readLoad reads vegeta's CSV (timestamp ns, code, latency ns, ...) and bins
// requests by send time relative to t0 (unix ns). Requests outside
// [t0, t0+duration) are ignored.
func readLoad(r io.Reader, t0 int64, duration, width float64) (Load, error) {
	cr := csv.NewReader(bufio.NewReaderSize(r, 1<<20))
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = true
	nb := int(math.Ceil(duration / width))
	lat := make([][]int64, nb)
	errs := make([]int, nb)
	l := Load{Codes: map[string]int{}}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return l, err
		}
		if len(rec) < 3 {
			return l, fmt.Errorf("csv: short record %v", rec)
		}
		ts, err1 := strconv.ParseInt(rec[0], 10, 64)
		code, err2 := strconv.Atoi(rec[1])
		ns, err3 := strconv.ParseInt(rec[2], 10, 64)
		if err := errors.Join(err1, err2, err3); err != nil {
			return l, fmt.Errorf("csv: %w", err)
		}
		rel := float64(ts-t0) / 1e9
		if rel < 0 || rel >= duration {
			continue
		}
		b := int(rel / width)
		l.N++
		l.Codes[strconv.Itoa(code)]++
		if code < 200 || code >= 400 {
			l.Errors++
			errs[b]++
		}
		lat[b] = append(lat[b], ns)
	}
	for b := range lat {
		v := lat[b]
		sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
		bin := Bin{Start: float64(b) * width, N: len(v), Errors: errs[b]}
		if len(v) > 0 {
			bin.P50, bin.P99, bin.Max = rank(v, 0.50), rank(v, 0.99), v[len(v)-1]
		}
		l.Bins = append(l.Bins, bin)
	}
	l.Achieved = float64(l.N) / duration
	l.Throughput = float64(l.N-l.Errors) / duration
	return l, nil
}

// rank is the nearest-rank quantile of sorted v.
func rank(v []int64, q float64) int64 {
	i := int(math.Ceil(q*float64(len(v)))) - 1
	if i < 0 {
		i = 0
	}
	return v[i]
}

// Report is the whole analysis (DIR/verdict.json).
type Report struct {
	Rate     int      `json:"rate"`
	Duration float64  `json:"duration_s"`
	Samples  []Sample `json:"samples"`
	Trends   []Trend  `json:"trends"`
	Context  []Trend  `json:"context"`
	Load     Load     `json:"load"`
	Panic    float64  `json:"panic_entries"`
	Verdict  string   `json:"verdict"`
	Reasons  []string `json:"reasons"`
}

// decide applies the verdict rule (package comment).
func decide(r *Report) {
	if r.Load.Errors > 0 || r.Load.Throughput < sustainFrac*float64(r.Rate) {
		r.Verdict = Inconclusive
		r.Reasons = append(r.Reasons, fmt.Sprintf("not sustained: %d errors, throughput %.1f of %d rps", r.Load.Errors, r.Load.Throughput, r.Rate))
	}
	if r.Panic > 0 {
		r.Verdict = Inconclusive
		r.Reasons = append(r.Reasons, fmt.Sprintf("the LB entered panic mode %.0f times", r.Panic))
	}
	if r.Verdict != "" {
		return
	}
	var leak, other []string
	for _, t := range r.Trends {
		if t.Missing {
			r.Verdict = Inconclusive
			r.Reasons = append(r.Reasons, t.Name+" missing")
			continue
		}
		if !t.Growing {
			continue
		}
		if leakSeries[t.Name] {
			leak = append(leak, t.Name)
		} else {
			other = append(other, t.Name)
		}
	}
	switch {
	case r.Verdict != "":
	case len(leak) > 0:
		r.Verdict = Leak
		r.Reasons = append(r.Reasons, "growing in the second half: "+strings.Join(append(leak, other...), ", "))
	case len(other) > 0:
		r.Verdict = Inconclusive
		r.Reasons = append(r.Reasons, "only "+strings.Join(other, ", ")+" growing in the second half; heap in use and goroutines are not")
	default:
		r.Verdict = Plateau
		r.Reasons = append(r.Reasons, "no verdict series growing in the second half")
	}
}

func write(w io.Writer, r *Report) {
	fmt.Fprintf(w, "soak at %d rps for %.0f s: %d samples, %d requests (%.1f/s sent), %d errors, throughput %.1f/s, codes %v, panic entries %.0f\n\n",
		r.Rate, r.Duration, len(r.Samples), r.Load.N, r.Load.Achieved, r.Load.Errors, r.Load.Throughput, r.Load.Codes, r.Panic)

	fmt.Fprintf(w, "%8s %10s %10s %8s %9s %10s %10s %11s %8s\n", "t(s)", "heapMiB", "rssMiB", "gorout", "fds", "idleMiB", "relMiB", "heapObjs", "GCs")
	mib := func(v float64) float64 { return v / (1 << 20) }
	for _, s := range r.Samples {
		v := s.Values
		fmt.Fprintf(w, "%8.1f %10.2f %10.2f %8.0f %9.0f %10.2f %10.2f %11.0f %8.0f\n", s.T,
			mib(v["go_memstats_heap_inuse_bytes"]), mib(v["process_resident_memory_bytes"]), v["go_goroutines"], v["process_open_fds"],
			mib(v["go_memstats_heap_idle_bytes"]), mib(v["go_memstats_heap_released_bytes"]), v["go_memstats_heap_objects"], v["go_gc_duration_seconds_count"])
	}

	fmt.Fprintf(w, "\nlatency per %.0f s bin (by send time):\n%8s %8s %7s %9s %9s %9s\n", binWidth(r), "start", "n", "errors", "p50ms", "p99ms", "maxms")
	for _, b := range r.Load.Bins {
		fmt.Fprintf(w, "%8.0f %8d %7d %9.3f %9.3f %9.3f\n", b.Start, b.N, b.Errors, float64(b.P50)/1e6, float64(b.P99)/1e6, float64(b.Max)/1e6)
	}

	fmt.Fprintf(w, "\nslopes (per minute; 95%% CI), halves [0, %.0f] and [%.0f, %.0f] s:\n", r.Duration/2, r.Duration/2, r.Duration)
	fmt.Fprintf(w, "%-32s %4s %14s %4s %14s %26s %9s %8s %s\n", "series", "n1", "slope1/min", "n2", "slope2/min", "slope2 CI/min", "s2/s1", "r2", "growing")
	for _, group := range [][]Trend{r.Trends, r.Context} {
		for _, t := range group {
			fmt.Fprintf(w, "%-32s %4d %14.4g %4d %14.4g %12.4g..%-12.4g %9.3g %7.2f%% %v\n", t.Name,
				t.First.N, 60*t.First.Slope, t.Second.N, 60*t.Second.Slope, 60*t.Second.CILow, 60*t.Second.CIHigh, t.Ratio, 100*t.R2, t.Growing)
		}
		fmt.Fprintln(w, "  (context series below are not part of the verdict)")
	}
	fmt.Fprintf(w, "\nVERDICT at %d rps: %s\n", r.Rate, r.Verdict)
	for _, s := range r.Reasons {
		fmt.Fprintf(w, "  %s\n", s)
	}
	fmt.Fprintf(w, "  rule: growing = slope2 CI lower bound > 0 and fitted second-half growth > %.0f%% of its median; LEAK = heap in use or goroutines growing; RSS/fds alone = INCONCLUSIVE\n", 100*growthLimit)
	fmt.Fprintf(w, "  detection limit: growth below %.0f%% of the level per %.0f s cannot be flagged\n", 100*growthLimit, r.Duration/2)
	fmt.Fprintf(w, "  scope: this verdict is at %d rps; a plateau here does not rule out growth at higher concurrency\n", r.Rate)
}

func binWidth(r *Report) float64 {
	if len(r.Load.Bins) > 1 {
		return r.Load.Bins[1].Start - r.Load.Bins[0].Start
	}
	return r.Duration
}

func analyze(dir string, rate int, duration, width float64, t0 int64, csvIn io.Reader) (*Report, error) {
	ss, err := readSamples(dir)
	if err != nil {
		return nil, err
	}
	if len(ss) == 0 {
		return nil, errors.New("no samples")
	}
	r := &Report{Rate: rate, Duration: duration, Samples: ss}
	for _, n := range verdictSeries {
		r.Trends = append(r.Trends, trend(n, ss, duration))
	}
	for _, n := range contextSeries {
		r.Context = append(r.Context, trend(n, ss, duration))
	}
	first, last := ss[0].Values["lb_panic_entries_total"], ss[len(ss)-1].Values["lb_panic_entries_total"]
	r.Panic = last - first
	if r.Load, err = readLoad(csvIn, t0, duration, width); err != nil {
		return nil, err
	}
	decide(r)
	return r, nil
}

func main() {
	dir := flag.String("dir", "", "soak output directory (samples.tsv, metrics/)")
	rate := flag.Int("rate", 0, "target rate (rps)")
	duration := flag.Float64("duration", 0, "load duration (s)")
	width := flag.Float64("bin", 30, "latency bin width (s)")
	t0 := flag.Int64("t0", 0, "start of load (unix ns); vegeta CSV is read from stdin")
	flag.Parse()
	if *dir == "" || *rate <= 0 || *duration <= 0 || *t0 <= 0 {
		fmt.Fprintln(os.Stderr, "usage: vegeta encode --to csv <attack.bin | soakstat -dir DIR -rate R -duration S -t0 UNIX_NS [-bin S]")
		os.Exit(2)
	}
	r, err := analyze(*dir, *rate, *duration, *width, *t0, os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "soakstat:", err)
		os.Exit(1)
	}
	write(os.Stdout, r)
	b, _ := json.MarshalIndent(r, "", "  ")
	if err := os.WriteFile(filepath.Join(*dir, "verdict.json"), b, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "soakstat:", err)
		os.Exit(1)
	}
}

// Command loadstat analyzes the raw output of bench/load.sh (SPEC.md M8).
//
//	loadstat run -dir RUN
//	    RUN holds meta.json, results.csv (vegeta encode --to csv), stats.txt
//	    (docker stats samples) and, for LB runs, metrics-start.txt and
//	    metrics-end.txt (LB /metrics at the start and end of the measured window)
//	    plus prom-routing.txt (bench/promstat output). It drops the warmup by
//	    request timestamp, then writes RUN/row.json and prints one summary line.
//	loadstat summary -dir SERIES
//	    Reads every SERIES/*/row.json and prints the per-run table, the per-cell
//	    median and min–max over repetitions, and the LB-added latency per rate.
//
// Every number comes from the raw files. Latency quantiles are exact
// (nearest-rank over the measured requests). Routing-decision quantiles are
// reported as the histogram bucket they fall in, never interpolated.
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
	"time"
)

// Thresholds for the flags.
const (
	rateTolerance = 0.99 // achieved send rate / throughput must reach this fraction of the target
	peggedFrac    = 0.90 // a role is pegged when its max CPU ≥ this fraction of its cpuset
)

// Flags a run can carry.
const (
	FlagGeneratorLimited = "GENERATOR-LIMITED"
	FlagNotSustained     = "NOT-SUSTAINED"
)

// Meta is written by bench/load.sh before each run.
type Meta struct {
	Label     string  `json:"label"`  // series label: main, host-compare, profile, t3-preview
	Target    string  `json:"target"` // lb | direct-rr | direct-single
	Rate      int     `json:"rate"`
	Rep       int     `json:"rep"`
	WarmupS   float64 `json:"warmup_s"`
	DurationS float64 `json:"duration_s"`
	HostStart float64 `json:"host_start"` // host unix seconds just before vegeta started
	// WindowStart is the host unix time the measured window begins (≈ HostStart
	// + WarmupS, when the first LB /metrics snapshot was taken).
	WindowStart float64           `json:"window_start"`
	Generator   string            `json:"generator"` // container | host
	CPUSets     map[string]string `json:"cpusets"`   // role -> cpuset, e.g. "lb": "3-5"; "vm_cpus": Docker VM NCPU
}

// Result is one vegeta request.
type Result struct {
	TS      int64 // unix ns, when the request was sent
	Code    int
	Latency int64 // ns
	Err     string
	Host    string // URL host (used to count direct-path requests per backend)
}

// parseResults reads `vegeta encode --to csv` output: timestamp, code,
// latency, bytes_out, bytes_in, error, body, attack, seq, method, url, headers.
func parseResults(r io.Reader) ([]Result, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	var out []Result
	for line := 1; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("results line %d: %w", line, err)
		}
		if len(rec) < 6 {
			return nil, fmt.Errorf("results line %d: %d fields, want ≥ 6", line, len(rec))
		}
		ts, err1 := strconv.ParseInt(rec[0], 10, 64)
		code, err2 := strconv.Atoi(rec[1])
		lat, err3 := strconv.ParseInt(rec[2], 10, 64)
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, fmt.Errorf("results line %d: %w", line, err)
		}
		res := Result{TS: ts, Code: code, Latency: lat, Err: rec[5]}
		if len(rec) > 10 {
			res.Host = urlHost(rec[10])
		}
		out = append(out, res)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out, nil
}

func urlHost(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexByte(u, '/'); i >= 0 {
		u = u[:i]
	}
	return u
}

// success is vegeta's definition: a 2xx or 3xx response.
func success(r Result) bool { return r.Code >= 200 && r.Code < 400 }

// nearestRank returns the q-quantile of sorted (ascending) by nearest rank.
func nearestRank(sorted []int64, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	k := int(math.Ceil(q*float64(len(sorted)))) - 1
	if k < 0 {
		k = 0
	}
	return sorted[k]
}

// Latency summarizes the measured requests.
type Latency struct {
	N             int            `json:"n"`
	AchievedRate  float64        `json:"achieved_rate"` // send rate: (n-1) / (last send − first send)
	Throughput    float64        `json:"throughput"`    // successes / (last completion − window start)
	Successes     int            `json:"successes"`
	Errors        int            `json:"errors"`
	ErrorRate     float64        `json:"error_rate"`
	P50           int64          `json:"p50_ns"`
	P99           int64          `json:"p99_ns"`
	Max           int64          `json:"max_ns"`
	Codes         map[string]int `json:"codes"`
	TopErrors     map[string]int `json:"top_errors,omitempty"`
	PerHost       map[string]int `json:"per_host"`
	WindowStart   int64          `json:"window_start_ns"`
	WindowEnd     int64          `json:"window_end_ns"`
	WarmupDropped int            `json:"warmup_dropped"`
}

// measure summarizes the requests sent in [start, start+duration) (unix ns) and
// counts the earlier ones as dropped warmup. Rates are over the full window
// length, not over the span of sends, so a generator that stalls or stops
// early shows up as a low achieved rate.
func measure(rs []Result, start int64, duration time.Duration) (Latency, error) {
	if len(rs) == 0 {
		return Latency{}, errors.New("no results")
	}
	end := start + int64(duration)
	l := Latency{Codes: map[string]int{}, PerHost: map[string]int{}, WindowStart: start, WindowEnd: end}
	var lats []int64
	var lastDone int64
	errs := map[string]int{}
	for _, r := range rs {
		if r.TS < start {
			l.WarmupDropped++
			continue
		}
		if r.TS >= end {
			continue
		}
		l.N++
		if d := r.TS + r.Latency; d > lastDone {
			lastDone = d
		}
		lats = append(lats, r.Latency)
		l.Codes[strconv.Itoa(r.Code)]++
		if r.Host != "" {
			l.PerHost[r.Host]++
		}
		if success(r) {
			l.Successes++
		} else {
			l.Errors++
			e := r.Err
			if e == "" {
				e = "status " + strconv.Itoa(r.Code)
			}
			errs[e]++
		}
	}
	if l.N < 2 {
		return Latency{}, fmt.Errorf("only %d requests in the measured window", l.N)
	}
	// Throughput is vegeta's definition: successes over the window plus the
	// wait for the last in-window response.
	l.AchievedRate = float64(l.N) / duration.Seconds()
	l.Throughput = float64(l.Successes) / (float64(max(lastDone, end)-start) / 1e9)
	l.ErrorRate = float64(l.Errors) / float64(l.N)
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	l.P50, l.P99, l.Max = nearestRank(lats, 0.50), nearestRank(lats, 0.99), lats[len(lats)-1]
	if len(errs) > 0 {
		l.TopErrors = topN(errs, 5)
	}
	return l, nil
}

func topN(m map[string]int, n int) map[string]int {
	type kv struct {
		k string
		v int
	}
	var s []kv
	for k, v := range m {
		s = append(s, kv{k, v})
	}
	sort.Slice(s, func(i, j int) bool { return s[i].v > s[j].v || (s[i].v == s[j].v && s[i].k < s[j].k) })
	out := map[string]int{}
	for i := 0; i < len(s) && i < n; i++ {
		out[s[i].k] = s[i].v
	}
	return out
}

// promSample is one line of Prometheus text exposition: name, labels, value.
type promSample struct {
	name   string
	labels map[string]string
	value  float64
}

// parseExposition reads the Prometheus text format (comments skipped). Label
// values in this LB never contain escaped quotes, commas or braces, so a
// simple split is enough; anything else is an error.
func parseExposition(r io.Reader) ([]promSample, error) {
	var out []promSample
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var s promSample
		rest := line
		if i := strings.IndexByte(line, '{'); i >= 0 {
			j := strings.LastIndexByte(line, '}')
			if j < i {
				return nil, fmt.Errorf("metrics: bad line %q", line)
			}
			s.name = line[:i]
			s.labels = map[string]string{}
			if body := line[i+1 : j]; body != "" {
				for _, kv := range strings.Split(body, ",") {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
						return nil, fmt.Errorf("metrics: bad label %q in %q", kv, line)
					}
					s.labels[k] = v[1 : len(v)-1]
				}
			}
			rest = strings.TrimSpace(line[j+1:])
		} else {
			name, r, ok := strings.Cut(line, " ")
			if !ok {
				return nil, fmt.Errorf("metrics: bad line %q", line)
			}
			s.name, rest = name, strings.TrimSpace(r)
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			return nil, fmt.Errorf("metrics: no value in %q", line)
		}
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			return nil, fmt.Errorf("metrics: %q: %w", line, err)
		}
		s.value = v
		out = append(out, s)
	}
	return out, sc.Err()
}

func readExposition(path string) ([]promSample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseExposition(f)
}

// Bucket is the histogram bucket a quantile falls in: (Lower, Upper].
type Bucket struct {
	Q        float64 `json:"q"`
	Lower    float64 `json:"lower_s"`
	Upper    float64 `json:"upper_s"` // +Inf is encoded as -1 in JSON
	Cum      float64 `json:"cum"`
	Total    float64 `json:"total"`
	Fraction float64 `json:"fraction"`
}

// histogramDiff returns end − start of name's cumulative buckets, sorted by le.
func histogramDiff(start, end []promSample, name string) ([][2]float64, error) {
	get := func(ss []promSample) map[float64]float64 {
		m := map[float64]float64{}
		for _, s := range ss {
			if s.name != name+"_bucket" {
				continue
			}
			le, err := strconv.ParseFloat(s.labels["le"], 64)
			if err == nil {
				m[le] = s.value
			}
		}
		return m
	}
	a, b := get(start), get(end)
	if len(b) == 0 {
		return nil, fmt.Errorf("no %s_bucket samples", name)
	}
	var out [][2]float64
	for le, v := range b {
		out = append(out, [2]float64{le, v - a[le]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	if !math.IsInf(out[len(out)-1][0], 1) {
		return nil, errors.New("no +Inf bucket")
	}
	return out, nil
}

// quantileBucket returns the smallest bucket whose cumulative count reaches q
// of the total (same rule as bench/promstat).
func quantileBucket(bs [][2]float64, q float64) (Bucket, error) {
	total := bs[len(bs)-1][1]
	if total <= 0 {
		return Bucket{}, errors.New("no observations in the window")
	}
	lower := 0.0
	for _, b := range bs {
		if b[1] >= q*total {
			return Bucket{Q: q, Lower: lower, Upper: b[0], Cum: b[1], Total: total, Fraction: b[1] / total}, nil
		}
		lower = b[0]
	}
	return Bucket{}, errors.New("no bucket reached the target")
}

// counterDiff sums end − start of name by one label.
func counterDiff(start, end []promSample, name, by string) map[string]float64 {
	sum := func(ss []promSample, sign float64, m map[string]float64) {
		for _, s := range ss {
			if s.name == name {
				m[s.labels[by]] += sign * s.value
			}
		}
	}
	m := map[string]float64{}
	sum(end, 1, m)
	sum(start, -1, m)
	return m
}

// counterDiffKey sums end − start of name by the given labels, joined by
// spaces in the key (e.g. "b1 UP SUSPECT").
func counterDiffKey(start, end []promSample, name string, by ...string) map[string]float64 {
	key := func(s promSample) string {
		parts := make([]string, len(by))
		for i, l := range by {
			parts[i] = s.labels[l]
		}
		return strings.Join(parts, " ")
	}
	m := map[string]float64{}
	for _, s := range end {
		if s.name == name {
			m[key(s)] += s.value
		}
	}
	for _, s := range start {
		if s.name == name {
			m[key(s)] -= s.value
		}
	}
	for k, v := range m {
		if v == 0 {
			delete(m, k)
		}
	}
	return m
}

// scalar returns the value of an unlabelled sample, and whether it exists.
func scalar(ss []promSample, name string) (float64, bool) {
	for _, s := range ss {
		if s.name == name && len(s.labels) == 0 {
			return s.value, true
		}
	}
	return 0, false
}

// LBCounters are the LB's own counts over the window (M8.5), from the
// /metrics diff: what the LB answered, panic mode, health churn.
type LBCounters struct {
	Codes          map[string]float64 `json:"codes"`         // lb_requests_total by code
	NoBackend      map[string]float64 `json:"no_backend"`    // lb_requests_total{backend="none"} by code
	Transitions    map[string]float64 `json:"transitions"`   // "backend FROM TO" -> count
	PanicEntries   float64            `json:"panic_entries"` // lb_panic_entries_total
	PanicSeconds   float64            `json:"panic_seconds"` // lb_panic_seconds_total
	PanicModeEnd   float64            `json:"panic_mode_end"`
	HasPanic       bool               `json:"has_panic"` // the LB exports lb_panic_* (M8.5+)
	Retries        float64            `json:"retries"`
	Failovers      float64            `json:"failovers"`
	PassiveDropped float64            `json:"passive_dropped"`
}

func lbCounters(start, end []promSample) *LBCounters {
	diff := func(name string) float64 {
		a, _ := scalar(start, name)
		b, _ := scalar(end, name)
		return b - a
	}
	c := &LBCounters{
		Codes:          counterDiffKey(start, end, "lb_requests_total", "code"),
		Transitions:    counterDiffKey(start, end, "lb_backend_state_transitions_total", "backend", "from", "to"),
		NoBackend:      map[string]float64{},
		PanicEntries:   diff("lb_panic_entries_total"),
		PanicSeconds:   diff("lb_panic_seconds_total"),
		Retries:        diff("lb_retries_total"),
		Failovers:      diff("lb_failovers_total"),
		PassiveDropped: diff("lb_passive_reports_dropped_total"),
	}
	for k, v := range counterDiffKey(start, end, "lb_requests_total", "backend", "code") {
		if b, code, _ := strings.Cut(k, " "); b == "none" {
			c.NoBackend[code] = v
		}
	}
	c.PanicModeEnd, c.HasPanic = scalar(end, "lb_panic_mode")
	return c
}

// statSample is one container's docker stats reading.
type statSample struct {
	TS     float64 // host unix seconds
	Name   string
	CPU    float64 // percent of one CPU
	MemMiB float64
}

// parseStats reads lines of "<unix seconds> <docker stats JSON>".
func parseStats(r io.Reader) ([]statSample, error) {
	var out []statSample
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		tsStr, js, ok := strings.Cut(line, " ")
		if !ok {
			return nil, fmt.Errorf("stats: bad line %q", line)
		}
		ts, err := strconv.ParseFloat(tsStr, 64)
		if err != nil {
			return nil, fmt.Errorf("stats: %q: %w", line, err)
		}
		var d struct{ Name, CPUPerc, MemUsage string }
		if err := json.Unmarshal([]byte(js), &d); err != nil {
			return nil, fmt.Errorf("stats: %q: %w", line, err)
		}
		cpu, err := strconv.ParseFloat(strings.TrimSuffix(d.CPUPerc, "%"), 64)
		if err != nil {
			continue // "--" while a container starts or stops
		}
		mem, _ := parseMem(d.MemUsage)
		out = append(out, statSample{TS: ts, Name: d.Name, CPU: cpu, MemMiB: mem})
	}
	return out, sc.Err()
}

// parseMem converts the usage part of "12.3MiB / 7.75GiB" to MiB.
func parseMem(s string) (float64, error) {
	s = strings.TrimSpace(strings.SplitN(s, "/", 2)[0])
	units := []struct {
		suf string
		mul float64
	}{{"KiB", 1.0 / 1024}, {"MiB", 1}, {"GiB", 1024}, {"kB", 1e3 / (1 << 20)}, {"MB", 1e6 / (1 << 20)}, {"GB", 1e9 / (1 << 20)}, {"B", 1.0 / (1 << 20)}}
	for _, u := range units {
		if strings.HasSuffix(s, u.suf) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suf), 64)
			return v * u.mul, err
		}
	}
	return 0, fmt.Errorf("memory %q: unknown unit", s)
}

// role maps a compose container name to the role its cpuset is set for.
func role(name string) string {
	switch {
	case strings.Contains(name, "vegeta"):
		return "vegeta"
	case strings.Contains(name, "backend"):
		return "backends"
	case strings.Contains(name, "prometheus"):
		return "prometheus"
	case strings.HasPrefix(name, "lb-lb-"), name == "lb":
		return "lb"
	}
	return "other"
}

// cpusetSize counts the CPUs in a cpuset string such as "0-2,5".
func cpusetSize(s string) (int, error) {
	n := 0
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return 0, fmt.Errorf("cpuset %q: %w", s, err)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil {
				return 0, fmt.Errorf("cpuset %q: %w", s, err)
			}
		}
		if b < a {
			return 0, fmt.Errorf("cpuset %q: bad range", s)
		}
		n += b - a + 1
	}
	return n, nil
}

// RoleCPU is one role's CPU over the measured window. A role's value at each
// docker stats sample is the sum over its containers (the 6 backends share
// one cpuset).
type RoleCPU struct {
	Samples   int     `json:"samples"`
	MedianPct float64 `json:"median_pct"`
	MaxPct    float64 `json:"max_pct"`
	CapPct    float64 `json:"cap_pct,omitempty"` // 100 × cpuset size; 0 if unpinned
	MaxMemMiB float64 `json:"max_mem_mib"`
}

// cpuByRole aggregates samples with from ≤ TS ≤ to. "vm-total" is the sum over
// every container at each sample.
func cpuByRole(ss []statSample, from, to float64, cpusets map[string]string) (map[string]RoleCPU, error) {
	type key struct {
		ts   float64
		role string
	}
	cpu := map[key]float64{}
	mem := map[string]float64{}
	for _, s := range ss {
		if s.TS < from || s.TS > to {
			continue
		}
		r := role(s.Name)
		cpu[key{s.TS, r}] += s.CPU
		cpu[key{s.TS, "vm-total"}] += s.CPU
		if s.MemMiB > mem[r] {
			mem[r] = s.MemMiB
		}
	}
	series := map[string][]float64{}
	for k, v := range cpu {
		series[k.role] = append(series[k.role], v)
	}
	out := map[string]RoleCPU{}
	for r, vs := range series {
		sort.Float64s(vs)
		rc := RoleCPU{Samples: len(vs), MedianPct: median(vs), MaxPct: vs[len(vs)-1], MaxMemMiB: mem[r]}
		if cs, ok := cpusets[r]; ok && cs != "" {
			n, err := cpusetSize(cs)
			if err != nil {
				return nil, err
			}
			rc.CapPct = 100 * float64(n)
		}
		if n, err := strconv.Atoi(cpusets["vm_cpus"]); r == "vm-total" && err == nil {
			rc.CapPct = 100 * float64(n) // containers only; dockerd and VM processes are not in docker stats
		}
		out[r] = rc
	}
	return out, nil
}

func median(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return math.NaN()
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// Row is one run's analysis (RUN/row.json).
type Row struct {
	Meta       Meta               `json:"meta"`
	Latency    Latency            `json:"latency"`
	Routing    *Bucket            `json:"routing,omitempty"`      // exact, from the /metrics diff
	PromLine   string             `json:"prom_routing,omitempty"` // promstat's verdict line
	PerBackend map[string]float64 `json:"per_backend,omitempty"`  // lb_requests_total diff (lb) or per URL host (direct)
	LB         *LBCounters        `json:"lb,omitempty"`           // lb only: LB-side counts over the window
	CPU        map[string]RoleCPU `json:"cpu"`
	StartSkewS float64            `json:"start_skew_s"` // first vegeta send − host start
	Flags      []string           `json:"flags,omitempty"`
	Evidence   []string           `json:"evidence,omitempty"`
}

// classify sets the flags and evidence. The rules are documented in
// docs/RESULTS.md (M8) and must not change between runs of a series.
func classify(row *Row) {
	target := float64(row.Meta.Rate)
	l := row.Latency
	var pegged []string
	for _, r := range []string{"vegeta", "lb", "backends", "prometheus"} {
		c, ok := row.CPU[r]
		if ok && c.CapPct > 0 && c.MaxPct >= peggedFrac*c.CapPct {
			pegged = append(pegged, fmt.Sprintf("%s CPU max %.1f%% ≥ %.0f%% of its cpuset (%.0f%%)", r, c.MaxPct, 100*peggedFrac, c.CapPct))
		}
	}
	vm := row.CPU["vm-total"]
	gen := false
	if l.AchievedRate < rateTolerance*target {
		gen = true
		row.Evidence = append(row.Evidence, fmt.Sprintf("achieved send rate %.1f < %.0f%% of target %d", l.AchievedRate, 100*rateTolerance, row.Meta.Rate))
	}
	if c, ok := row.CPU["vegeta"]; ok && c.CapPct > 0 && c.MaxPct >= peggedFrac*c.CapPct {
		gen = true
	}
	if gen {
		row.Flags = append(row.Flags, FlagGeneratorLimited)
	}
	if l.Errors > 0 || l.Throughput < rateTolerance*target {
		row.Flags = append(row.Flags, FlagNotSustained)
		if l.Errors > 0 {
			row.Evidence = append(row.Evidence, fmt.Sprintf("%d errors of %d (%.4f%%)", l.Errors, l.N, 100*l.ErrorRate))
		}
		if l.Throughput < rateTolerance*target {
			row.Evidence = append(row.Evidence, fmt.Sprintf("throughput %.1f < %.0f%% of target %d", l.Throughput, 100*rateTolerance, row.Meta.Rate))
		}
	}
	if len(row.Flags) > 0 {
		row.Evidence = append(row.Evidence, pegged...)
		if vm.Samples > 0 {
			row.Evidence = append(row.Evidence, fmt.Sprintf("VM total CPU median %.1f%% / max %.1f%% of %s", vm.MedianPct, vm.MaxPct, vmCapText(row.Meta.CPUSets)))
		}
	}
}

func vmCapText(cpusets map[string]string) string {
	if n, ok := cpusets["vm_cpus"]; ok {
		return n + " VM CPUs × 100%"
	}
	return "the VM"
}

func analyzeRun(dir string) (*Row, error) {
	var row Row
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &row.Meta); err != nil {
		return nil, fmt.Errorf("meta.json: %w", err)
	}
	f, err := os.Open(filepath.Join(dir, "results.csv"))
	if err != nil {
		return nil, err
	}
	rs, err := parseResults(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	if len(rs) == 0 {
		return nil, errors.New("results.csv is empty")
	}
	// The window starts at the host time the script took the first /metrics
	// snapshot (window_start), so the vegeta, CPU and /metrics windows share
	// one boundary. Without it, fall back to first request + warmup.
	start := rs[0].TS + int64(row.Meta.WarmupS*1e9)
	if row.Meta.WindowStart > 0 {
		start = int64(row.Meta.WindowStart * 1e9)
	}
	dur := time.Duration(row.Meta.DurationS * float64(time.Second))
	if row.Latency, err = measure(rs, start, dur); err != nil {
		return nil, err
	}
	row.StartSkewS = float64(rs[0].TS)/1e9 - row.Meta.HostStart

	if sf, err := os.Open(filepath.Join(dir, "stats.txt")); err == nil {
		ss, err := parseStats(sf)
		sf.Close()
		if err != nil {
			return nil, err
		}
		from, to := float64(row.Latency.WindowStart)/1e9, float64(row.Latency.WindowEnd)/1e9
		if row.CPU, err = cpuByRole(ss, from, to, row.Meta.CPUSets); err != nil {
			return nil, err
		}
	}

	if row.Meta.Target == "lb" {
		start, err1 := readExposition(filepath.Join(dir, "metrics-start.txt"))
		end, err2 := readExposition(filepath.Join(dir, "metrics-end.txt"))
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		bs, err := histogramDiff(start, end, "lb_routing_decision_seconds")
		if err != nil {
			return nil, err
		}
		bk, err := quantileBucket(bs, 0.99)
		if err != nil {
			return nil, err
		}
		row.Routing = &bk
		row.PerBackend = counterDiff(start, end, "lb_requests_total", "backend")
		row.LB = lbCounters(start, end)
		if p, err := os.ReadFile(filepath.Join(dir, "prom-routing.txt")); err == nil {
			row.PromLine = strings.TrimSpace(strings.SplitN(string(p), "\n", 2)[0])
		}
	} else {
		row.PerBackend = map[string]float64{}
		for h, n := range row.Latency.PerHost {
			row.PerBackend[strings.TrimSuffix(h, ":9000")] = float64(n)
		}
	}
	classify(&row)
	return &row, nil
}

// MarshalJSON encodes +Inf bucket bounds as -1 (JSON has no infinity).
func (b Bucket) MarshalJSON() ([]byte, error) {
	type plain Bucket
	p := plain(b)
	if math.IsInf(p.Upper, 1) {
		p.Upper = -1
	}
	return json.Marshal(p)
}

// UnmarshalJSON reverses MarshalJSON.
func (b *Bucket) UnmarshalJSON(data []byte) error {
	type plain Bucket
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	if p.Upper == -1 {
		p.Upper = math.Inf(1)
	}
	*b = Bucket(p)
	return nil
}

func fmtSeconds(s float64) string {
	if math.IsInf(s, 1) {
		return "+Inf"
	}
	if s == 0 {
		return "0"
	}
	return time.Duration(math.Round(s * 1e9)).String()
}

func cpuText(c map[string]RoleCPU, r string) string {
	v, ok := c[r]
	if !ok {
		return "-"
	}
	if v.CapPct > 0 {
		return fmt.Sprintf("%.0f/%.0f%%", v.MaxPct, v.CapPct)
	}
	return fmt.Sprintf("%.0f%%", v.MaxPct)
}

func spreadText(pb map[string]float64) string {
	var ks []string
	for k := range pb {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var parts []string
	minV, maxV := math.Inf(1), 0.0
	for _, k := range ks {
		parts = append(parts, fmt.Sprintf("%s=%.0f", k, pb[k]))
		if k == "none" {
			continue
		}
		minV, maxV = math.Min(minV, pb[k]), math.Max(maxV, pb[k])
	}
	s := strings.Join(parts, " ")
	if minV > 0 && !math.IsInf(minV, 1) {
		s += fmt.Sprintf(" (max/min %.3f)", maxV/minV)
	}
	return s
}

func rowLine(r *Row) string {
	l := r.Latency
	rt := "-"
	if r.Routing != nil {
		rt = "≤" + fmtSeconds(r.Routing.Upper)
	}
	flags := "ok"
	if len(r.Flags) > 0 {
		flags = strings.Join(r.Flags, ",")
	}
	return fmt.Sprintf("%-12s %-13s %6d %3d %9.1f %9.1f %9.3f %9.3f %9.3f %8.4f%% %-8s %-10s %-10s %-10s %-8s %s",
		r.Meta.Label, r.Meta.Target, r.Meta.Rate, r.Meta.Rep, l.AchievedRate, l.Throughput,
		float64(l.P50)/1e6, float64(l.P99)/1e6, float64(l.Max)/1e6, 100*l.ErrorRate, rt,
		cpuText(r.CPU, "vegeta"), cpuText(r.CPU, "lb"), cpuText(r.CPU, "backends"), cpuText(r.CPU, "vm-total"), flags)
}

const rowHeader = "label        target          rate rep  achieved  thrupt/s   p50(ms)   p99(ms)   max(ms)    errors routing  vegetaCPU  lbCPU      backendCPU vmCPU    flags"

func writeRunReport(w io.Writer, r *Row) {
	fmt.Fprintln(w, rowHeader)
	fmt.Fprintln(w, rowLine(r))
	l := r.Latency
	fmt.Fprintf(w, "  measured window: %d requests (warmup dropped: %d), codes %v, vegeta start skew vs host %+.3fs\n", l.N, l.WarmupDropped, l.Codes, r.StartSkewS)
	if len(l.TopErrors) > 0 {
		fmt.Fprintf(w, "  top errors: %v\n", l.TopErrors)
	}
	if r.Routing != nil {
		fmt.Fprintf(w, "  routing decision p99 (exact, LB /metrics diff): falls in the ≤ %s bucket (resolution (%s, %s]); %.0f of %.0f (%.4f%%) ≤ %s\n",
			fmtSeconds(r.Routing.Upper), fmtSeconds(r.Routing.Lower), fmtSeconds(r.Routing.Upper), r.Routing.Cum, r.Routing.Total, 100*r.Routing.Fraction, fmtSeconds(r.Routing.Upper))
	}
	if r.PromLine != "" {
		fmt.Fprintf(w, "  routing decision (Prometheus): %s\n", r.PromLine)
	}
	if len(r.PerBackend) > 0 {
		fmt.Fprintf(w, "  per backend: %s\n", spreadText(r.PerBackend))
	}
	if c := r.LB; c != nil {
		fmt.Fprintf(w, "  lb answered: codes %s; no backend (503 by the LB): %s\n", countsText(c.Codes), countsText(c.NoBackend))
		if c.HasPanic {
			fmt.Fprintf(w, "  panic mode: %.3f s in panic over the window, %.0f entries, mode at end %.0f\n", c.PanicSeconds, c.PanicEntries, c.PanicModeEnd)
		}
		fmt.Fprintf(w, "  retries %.0f, failovers %.0f, passive reports dropped %.0f\n", c.Retries, c.Failovers, c.PassiveDropped)
		fmt.Fprintf(w, "  state transitions: %s\n", transitionsText(c.Transitions))
	}
	var roles []string
	for k := range r.CPU {
		roles = append(roles, k)
	}
	sort.Strings(roles)
	for _, k := range roles {
		c := r.CPU[k]
		capTxt := "unpinned"
		if c.CapPct > 0 {
			capTxt = fmt.Sprintf("cap %.0f%%", c.CapPct)
		}
		fmt.Fprintf(w, "  cpu %-10s median %6.1f%% max %6.1f%% (%s, %d samples), mem max %.1f MiB\n", k, c.MedianPct, c.MaxPct, capTxt, c.Samples, c.MaxMemMiB)
	}
	for _, e := range r.Evidence {
		fmt.Fprintf(w, "  evidence: %s\n", e)
	}
}

// countsText formats a count map sorted by key: "200=1000 503=5", or "none".
func countsText(m map[string]float64) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%.0f", k, m[k])
	}
	return strings.Join(parts, " ")
}

// transitionsText groups "backend FROM TO" counts per backend:
// "b1[UP>SUSPECT=2 SUSPECT>DOWN=2] b2[...]", total first.
func transitionsText(m map[string]float64) string {
	if len(m) == 0 {
		return "none"
	}
	per := map[string][]string{}
	total := 0.0
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		f := strings.Fields(k)
		if len(f) != 3 {
			continue
		}
		per[f[0]] = append(per[f[0]], fmt.Sprintf("%s>%s=%.0f", f[1], f[2], m[k]))
		total += m[k]
	}
	bs := make([]string, 0, len(per))
	for b := range per {
		bs = append(bs, b)
	}
	sort.Strings(bs)
	out := []string{fmt.Sprintf("total %.0f", total)}
	for _, b := range bs {
		out = append(out, fmt.Sprintf("%s[%s]", b, strings.Join(per[b], " ")))
	}
	return strings.Join(out, " ")
}

type cellKey struct {
	label, target string
	rate          int
}

func summary(w io.Writer, rows []*Row) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i].Meta, rows[j].Meta
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		if a.Rate != b.Rate {
			return a.Rate < b.Rate
		}
		if a.Target != b.Target {
			return a.Target < b.Target
		}
		return a.Rep < b.Rep
	})
	fmt.Fprintln(w, "## per run (CPU columns: max % over the measured window / cpuset cap)")
	fmt.Fprintln(w, rowHeader)
	for _, r := range rows {
		fmt.Fprintln(w, rowLine(r))
	}

	cells := map[cellKey][]*Row{}
	var keys []cellKey
	for _, r := range rows {
		k := cellKey{r.Meta.Label, r.Meta.Target, r.Meta.Rate}
		if _, ok := cells[k]; !ok {
			keys = append(keys, k)
		}
		cells[k] = append(cells[k], r)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "## per cell: median [min, max] over repetitions; ok = runs without flags")
	fmt.Fprintln(w, "label        target          rate  ok  achieved                       p50 ms                      p99 ms                      max ms                      error %")
	type agg struct {
		p50, p99 float64
		allOK    bool
	}
	aggs := map[cellKey]agg{}
	for _, k := range keys {
		rs := cells[k]
		ok := 0
		var ach, p50, p99, mx, er []float64
		for _, r := range rs {
			if len(r.Flags) == 0 {
				ok++
			}
			ach = append(ach, r.Latency.AchievedRate)
			p50 = append(p50, float64(r.Latency.P50)/1e6)
			p99 = append(p99, float64(r.Latency.P99)/1e6)
			mx = append(mx, float64(r.Latency.Max)/1e6)
			er = append(er, 100*r.Latency.ErrorRate)
		}
		fmt.Fprintf(w, "%-12s %-13s %6d %d/%d  %-30s %-27s %-27s %-27s %s\n", k.label, k.target, k.rate, ok, len(rs),
			mmm(ach, "%.1f"), mmm(p50, "%.3f"), mmm(p99, "%.3f"), mmm(mx, "%.3f"), mmm(er, "%.4f"))
		aggs[k] = agg{p50: medianOf(p50), p99: medianOf(p99), allOK: ok == len(rs)}
	}

	fmt.Fprintln(w)
	fmt.Fprintln(w, "## LB-added latency per rate = median(lb) − median(direct-rr), per percentile")
	fmt.Fprintln(w, "## (a difference of percentiles, not a percentile of per-request differences; computed only when every run in both cells is unflagged)")
	seen := map[[2]any]bool{}
	for _, k := range keys {
		if k.target != "lb" || seen[[2]any{k.label, k.rate}] {
			continue
		}
		seen[[2]any{k.label, k.rate}] = true
		base, ok := aggs[cellKey{k.label, "direct-rr", k.rate}]
		lb := aggs[k]
		switch {
		case !ok:
			fmt.Fprintf(w, "%-12s %6d rps: no direct-rr cell\n", k.label, k.rate)
		case !lb.allOK || !base.allOK:
			fmt.Fprintf(w, "%-12s %6d rps: n/a (flagged runs in lb or direct-rr)\n", k.label, k.rate)
		default:
			fmt.Fprintf(w, "%-12s %6d rps: p50 %+.3f ms (lb %.3f − direct %.3f), p99 %+.3f ms (lb %.3f − direct %.3f)\n",
				k.label, k.rate, lb.p50-base.p50, lb.p50, base.p50, lb.p99-base.p99, lb.p99, base.p99)
		}
	}

	var flagged []*Row
	for _, r := range rows {
		if len(r.Flags) > 0 {
			flagged = append(flagged, r)
		}
	}
	if len(flagged) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "## flagged runs (excluded from LB results; rates were not lowered)")
		for _, r := range flagged {
			fmt.Fprintf(w, "%s %s %d rep %d: %s\n", r.Meta.Label, r.Meta.Target, r.Meta.Rate, r.Meta.Rep, strings.Join(r.Flags, ","))
			for _, e := range r.Evidence {
				fmt.Fprintf(w, "    %s\n", e)
			}
		}
	}
}

func medianOf(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return median(s)
}

// mmm formats "median [min, max]".
func mmm(v []float64, f string) string {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return fmt.Sprintf(f+" ["+f+", "+f+"]", median(s), s[0], s[len(s)-1])
}

func readRows(dir string) ([]*Row, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*", "row.json"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no */row.json under %s", dir)
	}
	var rows []*Row
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var r Row
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		rows = append(rows, &r)
	}
	return rows, nil
}

func run(cmd string, args []string, w io.Writer) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	dir := fs.String("dir", "", "run directory (run) or series directory (summary)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("-dir is required")
	}
	switch cmd {
	case "run":
		row, err := analyzeRun(*dir)
		if err != nil {
			return err
		}
		b, err := json.MarshalIndent(row, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*dir, "row.json"), b, 0o644); err != nil {
			return err
		}
		writeRunReport(w, row)
		return nil
	case "summary":
		rows, err := readRows(*dir)
		if err != nil {
			return err
		}
		summary(w, rows)
		return nil
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: loadstat run|summary -dir DIR")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "loadstat:", err)
		os.Exit(1)
	}
}

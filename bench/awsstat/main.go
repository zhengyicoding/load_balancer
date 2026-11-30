// Command awsstat supports the M9 AWS acceptance scripts in bench/aws/.
//
//	awsstat poll -url URL -interval 1s -out FILE
//	    Polls the LB's /debug/backends until SIGINT/SIGTERM and appends one
//	    line per poll: "<unix_ms>\t<JSON body>" or "<unix_ms>\tERR <message>".
//	    Timestamps are the laptop's clock when the response arrived.
//	awsstat timeline -poll FILE -victim ID -t0 UNIX_MS
//	    Reads a poll file and prints, relative to t0 (the terminate call), when
//	    each backend appeared, changed state and disappeared, plus a summary
//	    for the victim and the replacement(s) (IDs absent from the first poll).
//	awsstat reqs -before FILE -after FILE [-sent N]
//	    Counts the requests the LB handled between two /metrics scrapes
//	    (lb_routing_decision_seconds_count) and breaks lb_requests_total down
//	    by code and backend. With -sent, prints how many requests the LB
//	    handled beyond the ones the script sent (internet scanners, etc.).
//	awsstat rss -dir DIR
//	    Reads DIR/samples.tsv ("k<TAB>unix_ms<TAB>phase<TAB>file") and prints
//	    the LB's RSS next to Go's heap accounting for each sample.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "poll":
		err = cmdPoll(os.Args[2:])
	case "timeline":
		err = cmdTimeline(os.Args[2:])
	case "reqs":
		err = cmdReqs(os.Args[2:])
	case "rss":
		err = cmdRSS(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "awsstat:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: awsstat poll|timeline|reqs|rss [flags] (see package comment)")
	os.Exit(2)
}

// ---- poll ----

func cmdPoll(args []string) error {
	fs := flag.NewFlagSet("poll", flag.ExitOnError)
	url := fs.String("url", "", "/debug/backends URL")
	interval := fs.Duration("interval", time.Second, "poll interval")
	out := fs.String("out", "", "output file (appended)")
	_ = fs.Parse(args)
	if *url == "" || *out == "" {
		return errors.New("poll: -url and -out are required")
	}
	f, err := os.OpenFile(*out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	client := &http.Client{Timeout: *interval}
	t := time.NewTicker(*interval)
	defer t.Stop()
	for {
		line := pollOnce(ctx, client, *url)
		if _, err := f.WriteString(line); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func pollOnce(ctx context.Context, c *http.Client, url string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Sprintf("%d\tERR %v\n", time.Now().UnixMilli(), err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Sprintf("%d\tERR %v\n", time.Now().UnixMilli(), err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	now := time.Now().UnixMilli()
	if err != nil {
		return fmt.Sprintf("%d\tERR %v\n", now, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("%d\tERR status %d\n", now, resp.StatusCode)
	}
	return fmt.Sprintf("%d\t%s\n", now, strings.TrimSpace(string(body)))
}

// ---- timeline ----

// Poll is one /debug/backends observation: backend ID → state.
type Poll struct {
	T      int64 // unix ms
	States map[string]string
}

// parsePolls reads a poll file. Error lines (LB unreachable) are skipped and
// counted; they carry no membership information.
func parsePolls(r io.Reader) (polls []Poll, errLines int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		ts, body, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, 0, fmt.Errorf("poll: bad line %q", line)
		}
		t, err := strconv.ParseInt(ts, 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("poll: bad time in %q", line)
		}
		if strings.HasPrefix(body, "ERR") {
			errLines++
			continue
		}
		var entries []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		}
		if err := json.Unmarshal([]byte(body), &entries); err != nil {
			return nil, 0, fmt.Errorf("poll: %q: %w", line, err)
		}
		p := Poll{T: t, States: make(map[string]string, len(entries))}
		for _, e := range entries {
			p.States[e.ID] = e.State
		}
		polls = append(polls, p)
	}
	return polls, errLines, sc.Err()
}

// Event is a change seen between consecutive polls.
type Event struct {
	T    int64
	ID   string
	From string // "" = not listed (appeared)
	To   string // "" = not listed (removed)
}

// events returns every change between consecutive polls, in time order (and
// by ID within one poll). The first poll is the baseline and yields no events.
func events(polls []Poll) []Event {
	var out []Event
	for i := 1; i < len(polls); i++ {
		prev, cur := polls[i-1].States, polls[i].States
		ids := map[string]bool{}
		for id := range prev {
			ids[id] = true
		}
		for id := range cur {
			ids[id] = true
		}
		sorted := make([]string, 0, len(ids))
		for id := range ids {
			sorted = append(sorted, id)
		}
		sort.Strings(sorted)
		for _, id := range sorted {
			if prev[id] != cur[id] {
				out = append(out, Event{T: polls[i].T, ID: id, From: prev[id], To: cur[id]})
			}
		}
	}
	return out
}

// Summary is the replacement timeline relative to t0, in ms. A value of -1
// means it was not observed. Each time is the first poll that showed it, so
// it is an upper bound with the poll interval as resolution.
type Summary struct {
	VictimNotRoutable int64    // victim first seen DOWN or RECOVERING (or gone)
	VictimRemoved     int64    // victim no longer listed (discovery dropped it)
	Replacements      []string // IDs absent from the first poll
	ReplacementSeen   int64    // first replacement listed (discovered, RECOVERING)
	ReplacementUP     int64    // first replacement UP (admitted)
}

func summarize(polls []Poll, victim string, t0 int64) Summary {
	s := Summary{VictimNotRoutable: -1, VictimRemoved: -1, ReplacementSeen: -1, ReplacementUP: -1}
	if len(polls) == 0 {
		return s
	}
	initial := polls[0].States
	seen := map[string]bool{}
	for _, p := range polls {
		if p.T < t0 {
			continue
		}
		st, listed := p.States[victim]
		if s.VictimNotRoutable < 0 && (!listed || st == "DOWN" || st == "RECOVERING") {
			s.VictimNotRoutable = p.T - t0
		}
		if s.VictimRemoved < 0 && !listed {
			s.VictimRemoved = p.T - t0
		}
		ids := make([]string, 0, len(p.States))
		for id := range p.States {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if _, old := initial[id]; old {
				continue
			}
			if !seen[id] {
				seen[id] = true
				s.Replacements = append(s.Replacements, id)
			}
			if s.ReplacementSeen < 0 {
				s.ReplacementSeen = p.T - t0
			}
			if s.ReplacementUP < 0 && p.States[id] == "UP" {
				s.ReplacementUP = p.T - t0
			}
		}
	}
	return s
}

func cmdTimeline(args []string) error {
	fs := flag.NewFlagSet("timeline", flag.ExitOnError)
	path := fs.String("poll", "", "poll file from awsstat poll")
	victim := fs.String("victim", "", "terminated instance ID")
	t0 := fs.Int64("t0", 0, "terminate time, unix ms")
	_ = fs.Parse(args)
	if *path == "" || *victim == "" || *t0 == 0 {
		return errors.New("timeline: -poll, -victim and -t0 are required")
	}
	f, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer f.Close()
	polls, errLines, err := parsePolls(f)
	if err != nil {
		return err
	}
	if len(polls) == 0 {
		return errors.New("timeline: no successful polls")
	}
	w := os.Stdout
	fmt.Fprintf(w, "polls: %d ok, %d failed; t0 (terminate) = %s\n", len(polls), errLines, fmtMS(*t0))
	fmt.Fprintf(w, "first poll (%s, t0%+.3fs): %s\n", fmtMS(polls[0].T), float64(polls[0].T-*t0)/1000, fmtStates(polls[0].States))
	fmt.Fprintln(w, "\nchanges (time of the first poll that showed them; resolution = poll interval):")
	for _, e := range events(polls) {
		from, to := e.From, e.To
		if from == "" {
			from = "(not listed)"
		}
		if to == "" {
			to = "(not listed)"
		}
		fmt.Fprintf(w, "  %s  t0%+9.3fs  %-20s %s -> %s\n", fmtMS(e.T), float64(e.T-*t0)/1000, e.ID, from, to)
	}
	s := summarize(polls, *victim, *t0)
	fmt.Fprintln(w, "\nsummary (seconds after the terminate call; -1 = not observed):")
	fmt.Fprintf(w, "  victim %s not routable (DOWN/RECOVERING/gone): %s\n", *victim, fmtRel(s.VictimNotRoutable))
	fmt.Fprintf(w, "  victim removed from membership (EC2 discovery): %s\n", fmtRel(s.VictimRemoved))
	fmt.Fprintf(w, "  replacement(s): %s\n", strings.Join(s.Replacements, ", "))
	fmt.Fprintf(w, "  replacement first listed (discovered, RECOVERING): %s\n", fmtRel(s.ReplacementSeen))
	fmt.Fprintf(w, "  replacement first UP (admitted, serving): %s\n", fmtRel(s.ReplacementUP))
	last := polls[len(polls)-1]
	fmt.Fprintf(w, "last poll (%s): %s\n", fmtMS(last.T), fmtStates(last.States))
	return nil
}

func fmtMS(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func fmtRel(ms int64) string {
	if ms < 0 {
		return "-1 (not observed)"
	}
	return fmt.Sprintf("%.3f s", float64(ms)/1000)
}

func fmtStates(m map[string]string) string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id + "=" + m[id]
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// ---- reqs ----

// promSample is one line of Prometheus text exposition.
type promSample struct {
	name   string
	labels map[string]string
	value  float64
}

// parseExposition reads the Prometheus text format (comments skipped). Label
// values in this LB never contain escaped quotes, commas or braces, so a
// simple split is enough; anything else is an error. (Same parser as
// bench/loadstat.)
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

// ReqDiff compares two /metrics scrapes.
//
// Handled is the increase of lb_routing_decision_seconds_count: the LB
// observes it exactly once per request, before any error check (so its own
// 503s count too), and it is unlabelled, so it survives backend removal. It
// is the total used to detect other clients.
//
// The lb_requests_total breakdown covers only series present in the after
// scrape (absent before = 0). A backend removed by discovery has its series
// deleted (metrics.ForgetBackend), so its requests can't be diffed; those
// series are listed in Forgotten with their before value instead of being
// subtracted.
type ReqDiff struct {
	Handled    float64
	HasHandled bool
	Total      float64
	ByCode     map[string]float64
	ByBackend  map[string]float64
	Forgotten  map[string]float64 // backend -> its before total
}

func seriesKey(s promSample) string {
	return s.labels["backend"] + "\x00" + s.labels["code"]
}

func reqDiff(before, after []promSample) ReqDiff {
	d := ReqDiff{ByCode: map[string]float64{}, ByBackend: map[string]float64{}, Forgotten: map[string]float64{}}
	prev := map[string]float64{}
	afterKeys := map[string]bool{}
	var hb, ha float64
	var okb, oka bool
	for _, s := range before {
		switch {
		case s.name == "lb_requests_total":
			prev[seriesKey(s)] = s.value
		case s.name == "lb_routing_decision_seconds_count" && len(s.labels) == 0:
			hb, okb = s.value, true
		}
	}
	for _, s := range after {
		switch {
		case s.name == "lb_requests_total":
			k := seriesKey(s)
			afterKeys[k] = true
			v := s.value - prev[k]
			d.Total += v
			d.ByCode[s.labels["code"]] += v
			d.ByBackend[s.labels["backend"]] += v
		case s.name == "lb_routing_decision_seconds_count" && len(s.labels) == 0:
			ha, oka = s.value, true
		}
	}
	for _, s := range before {
		if s.name == "lb_requests_total" && !afterKeys[seriesKey(s)] {
			d.Forgotten[s.labels["backend"]] += s.value
		}
	}
	if okb && oka {
		d.Handled, d.HasHandled = ha-hb, true
	}
	for _, m := range []map[string]float64{d.ByCode, d.ByBackend} {
		for k, v := range m {
			if v == 0 {
				delete(m, k)
			}
		}
	}
	return d
}

func cmdReqs(args []string) error {
	fs := flag.NewFlagSet("reqs", flag.ExitOnError)
	before := fs.String("before", "", "/metrics scrape before the measurement")
	after := fs.String("after", "", "/metrics scrape after the measurement")
	sent := fs.Int64("sent", -1, "requests the script sent through the LB (-1 = unknown)")
	_ = fs.Parse(args)
	if *before == "" || *after == "" {
		return errors.New("reqs: -before and -after are required")
	}
	b, err := readExposition(*before)
	if err != nil {
		return err
	}
	a, err := readExposition(*after)
	if err != nil {
		return err
	}
	d := reqDiff(b, a)
	w := os.Stdout
	if d.HasHandled {
		fmt.Fprintf(w, "requests handled by the LB (lb_routing_decision_seconds_count delta): %.0f\n", d.Handled)
	} else {
		fmt.Fprintln(w, "requests handled by the LB: lb_routing_decision_seconds_count missing")
	}
	fmt.Fprintf(w, "lb_requests_total delta over series still exported: %.0f\n", d.Total)
	fmt.Fprintf(w, "  by code:    %s\n", fmtCounts(d.ByCode))
	fmt.Fprintf(w, "  by backend: %s\n", fmtCounts(d.ByBackend))
	if len(d.Forgotten) > 0 {
		fmt.Fprintf(w, "  removed backends (series deleted, requests during the run not countable; total before): %s\n", fmtCounts(d.Forgotten))
	}
	if *sent >= 0 && d.HasHandled {
		fmt.Fprintf(w, "  sent by this script: %d; handled beyond that (other clients, e.g. scanners): %.0f\n", *sent, d.Handled-float64(*sent))
	}
	return nil
}

func fmtCounts(m map[string]float64) string {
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

// ---- rss ----

// rssSeries are the unlabelled series the rss table shows, in column order.
var rssSeries = []struct{ name, col string }{
	{"process_resident_memory_bytes", "rss"},
	{"go_memstats_heap_inuse_bytes", "heap_inuse"},
	{"go_memstats_heap_idle_bytes", "heap_idle"},
	{"go_memstats_heap_released_bytes", "heap_released"},
	{"go_memstats_sys_bytes", "go_sys"},
	{"go_goroutines", "goroutines"},
}

// RSSRow is one sample: RSS and Go's accounting, in MiB, plus derived
// columns. Retained = go_sys − heap_released is what Go believes it still
// holds from the OS; RSS above it is memory the OS charges that Go considers
// returned (or non-Go memory).
type RSSRow struct {
	T        int64
	Phase    string
	Values   map[string]float64
	Retained float64
	Excess   float64
}

func rssRow(t int64, phase string, ss []promSample) RSSRow {
	r := RSSRow{T: t, Phase: phase, Values: map[string]float64{}}
	for _, s := range ss {
		if len(s.labels) == 0 {
			r.Values[s.name] = s.value
		}
	}
	r.Retained = r.Values["go_memstats_sys_bytes"] - r.Values["go_memstats_heap_released_bytes"]
	r.Excess = r.Values["process_resident_memory_bytes"] - r.Retained
	return r
}

func cmdRSS(args []string) error {
	fs := flag.NewFlagSet("rss", flag.ExitOnError)
	dir := fs.String("dir", "", "directory with samples.tsv")
	_ = fs.Parse(args)
	if *dir == "" {
		return errors.New("rss: -dir is required")
	}
	f, err := os.Open(filepath.Join(*dir, "samples.tsv"))
	if err != nil {
		return err
	}
	defer f.Close()
	var rows []RSSRow
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Split(strings.TrimSpace(sc.Text()), "\t")
		if len(fs) != 4 {
			return fmt.Errorf("samples.tsv: bad line %q", sc.Text())
		}
		t, err := strconv.ParseInt(fs[1], 10, 64)
		if err != nil {
			return fmt.Errorf("samples.tsv: %w", err)
		}
		ss, err := readExposition(filepath.Join(*dir, fs[3]))
		if err != nil {
			return err
		}
		rows = append(rows, rssRow(t, fs[2], ss))
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(rows) == 0 {
		return errors.New("rss: no samples")
	}
	w := os.Stdout
	fmt.Fprintf(w, "%-24s %8s %-6s", "time (UTC)", "t (s)", "phase")
	for _, c := range rssSeries {
		fmt.Fprintf(w, " %13s", c.col)
	}
	fmt.Fprintf(w, " %13s %13s\n", "go_retained", "rss-retained")
	const mib = 1 << 20
	for _, r := range rows {
		fmt.Fprintf(w, "%-24s %8.1f %-6s", fmtMS(r.T), float64(r.T-rows[0].T)/1000, r.Phase)
		for _, c := range rssSeries {
			if c.col == "goroutines" {
				fmt.Fprintf(w, " %13.0f", r.Values[c.name])
			} else {
				fmt.Fprintf(w, " %13.1f", r.Values[c.name]/mib)
			}
		}
		fmt.Fprintf(w, " %13.1f %13.1f\n", r.Retained/mib, r.Excess/mib)
	}
	fmt.Fprintln(w, "\nMiB except goroutines. go_retained = go_memstats_sys_bytes − heap_released (what Go believes it holds);")
	fmt.Fprintln(w, "rss-retained > 0 is resident memory Go considers returned to the OS (or non-Go memory).")
	return nil
}

// Command discoverystat drives and analyzes bench/discovery.sh runs (M6).
//
//	discoverystat allup -status URL -n 5      exit 0 iff /debug/backends lists exactly n backends, all UP
//	discoverystat apply -src F -dst P -status URL -mode present|absent|unchanged -id b6
//	                    [-interval 10ms -timeout 15s -hold 6s -metrics URL]
//	                                          replace P with F by rename, then poll /debug/backends;
//	                                          prints one JSON line (Apply)
//	discoverystat run -results r.jsonl -add a.json -remove r.json -invalid i.json -restore s.json -id b6 -n 5 -run 1
//	                                          analyze one run (vegeta `encode --to json` output);
//	                                          prints one JSON line (Run)
//	discoverystat summary -runs runs.jsonl -max-appear 3s
//	                                          print every run, median and max of each time, and the
//	                                          verdict; exit 1 if any check fails
//
// All times are taken on the host with one clock: the config write, the
// /debug/backends poll responses, and vegeta's per-request send times.
//
//   - appear: write → first poll response that lists the new backend (in any
//     state, normally RECOVERING). This is when it is in the ring.
//   - up: write → first poll response that shows it UP (routable).
//   - first request: write → send time of the first request answered by it.
//   - gone: write → first poll response without the removed backend.
//
// Poll-based times are upper bounds: the change happened at most one poll
// interval plus one round trip earlier.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: discoverystat allup|apply|run|summary [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "allup":
		err = allUpCmd(os.Args[2:])
	case "apply":
		err = applyCmd(os.Args[2:], os.Stdout)
	case "run":
		err = runCmd(os.Args[2:], os.Stdout)
	case "summary":
		var ok bool
		ok, err = summaryCmd(os.Args[2:], os.Stdout)
		if err == nil && !ok {
			os.Exit(1)
		}
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "discoverystat:", err)
		os.Exit(1)
	}
}

// ---- /debug/backends and /metrics ----

type backendStatus struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

func fetchStatus(url string) ([]backendStatus, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: status %d", url, resp.StatusCode)
	}
	var bs []backendStatus
	return bs, json.NewDecoder(resp.Body).Decode(&bs)
}

func find(bs []backendStatus, id string) (backendStatus, bool) {
	for _, b := range bs {
		if b.ID == id {
			return b, true
		}
	}
	return backendStatus{}, false
}

func allUp(bs []backendStatus, n int) bool {
	if len(bs) != n {
		return false
	}
	for _, b := range bs {
		if b.State != "UP" {
			return false
		}
	}
	return true
}

func allUpCmd(args []string) error {
	fs := flag.NewFlagSet("allup", flag.ExitOnError)
	url := fs.String("status", "", "/debug/backends URL")
	n := fs.Int("n", 0, "expected backend count")
	_ = fs.Parse(args)
	bs, err := fetchStatus(*url)
	if err != nil {
		return err
	}
	if !allUp(bs, *n) {
		return fmt.Errorf("not %d backends all UP: %v", *n, bs)
	}
	return nil
}

// staticParseErrors sums lb_discovery_errors_total{provider="static",reason="parse"}
// in Prometheus text exposition format.
func staticParseErrors(text []byte) (float64, error) {
	var sum float64
	sc := bufio.NewScanner(bytes.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "lb_discovery_errors_total{") ||
			!strings.Contains(line, `provider="static"`) || !strings.Contains(line, `reason="parse"`) {
			continue
		}
		f := strings.Fields(line)
		v, err := strconv.ParseFloat(f[len(f)-1], 64)
		if err != nil {
			return 0, fmt.Errorf("bad metric line %q", line)
		}
		sum += v
	}
	return sum, sc.Err()
}

func fetchParseErrors(url string) (float64, error) {
	resp, err := http.Get(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	return staticParseErrors(b)
}

// ---- apply ----

// Apply is the result of one config write.
type Apply struct {
	Mode     string `json:"mode"`
	ID       string `json:"id"`
	WriteNS  int64  `json:"write_ns"`            // just after the rename
	AppearNS int64  `json:"appear_ns,omitempty"` // present: first poll listing id
	UpNS     int64  `json:"up_ns,omitempty"`     // present: first poll showing id UP
	GoneNS   int64  `json:"gone_ns,omitempty"`   // absent: first poll without id
	// unchanged: every poll during -hold matched the status before the write.
	Unchanged    bool    `json:"unchanged"`
	Polls        int     `json:"polls"`
	ErrorsBefore float64 `json:"parse_errors_before"`
	ErrorsAfter  float64 `json:"parse_errors_after"`
}

// replace atomically replaces dst with src's content: a temp file in dst's
// directory, then rename. The file under dst gets a new inode, as when an
// editor saves.
func replace(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".lb-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

func applyCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("apply", flag.ExitOnError)
	src := fs.String("src", "", "new config content")
	dst := fs.String("dst", "", "config path the LB polls (replaced by rename)")
	status := fs.String("status", "", "/debug/backends URL")
	metricsURL := fs.String("metrics", "", "/metrics URL (unchanged mode: read parse-error counter before and after)")
	mode := fs.String("mode", "", "present | absent | unchanged")
	id := fs.String("id", "", "backend id to watch")
	interval := fs.Duration("interval", 10*time.Millisecond, "poll interval")
	timeout := fs.Duration("timeout", 15*time.Second, "give up after")
	hold := fs.Duration("hold", 6*time.Second, "unchanged: how long the status must stay the same")
	_ = fs.Parse(args)

	out := Apply{Mode: *mode, ID: *id}
	var before []backendStatus
	if *mode == "unchanged" {
		var err error
		if before, err = fetchStatus(*status); err != nil {
			return err
		}
		if *metricsURL != "" {
			if out.ErrorsBefore, err = fetchParseErrors(*metricsURL); err != nil {
				return err
			}
		}
	}
	if err := replace(*src, *dst); err != nil {
		return err
	}
	write := time.Now()
	out.WriteNS = write.UnixNano()
	out.Unchanged = true

	for {
		bs, err := fetchStatus(*status)
		at := time.Now()
		if err != nil {
			return err
		}
		out.Polls++
		b, present := find(bs, *id)
		switch *mode {
		case "present":
			if present && out.AppearNS == 0 {
				out.AppearNS = at.UnixNano()
			}
			if present && b.State == "UP" {
				out.UpNS = at.UnixNano()
				return json.NewEncoder(w).Encode(out)
			}
		case "absent":
			if !present {
				out.GoneNS = at.UnixNano()
				return json.NewEncoder(w).Encode(out)
			}
		case "unchanged":
			if !slices.Equal(bs, before) {
				out.Unchanged = false
			}
			if at.Sub(write) >= *hold {
				if *metricsURL != "" {
					if out.ErrorsAfter, err = fetchParseErrors(*metricsURL); err != nil {
						return err
					}
				}
				return json.NewEncoder(w).Encode(out)
			}
		default:
			return fmt.Errorf("unknown mode %q", *mode)
		}
		if at.Sub(write) > *timeout {
			_ = json.NewEncoder(w).Encode(out)
			return fmt.Errorf("mode %s for %s: timed out after %s", *mode, *id, *timeout)
		}
		time.Sleep(*interval)
	}
}

// ---- run analysis ----

// Result is one line of `vegeta encode --to json`.
type Result struct {
	Timestamp time.Time `json:"timestamp"` // when the request was sent
	Latency   int64     `json:"latency"`   // ns
	Code      int       `json:"code"`
	Error     string    `json:"error"`
	Body      []byte    `json:"body"` // base64 in the JSON
}

func (r Result) failed() bool { return r.Error != "" || r.Code < 200 || r.Code > 299 }

// echo is cmd/backend's response body.
type echo struct {
	ID         string `json:"id"`
	SessionKey string `json:"session_key"`
}

// Phases of a run, by request send time. The transitional phases allow a key
// to be on either its before- or after-owner; the stable ones require one.
const (
	phasePre      = "pre"      // before the add write: N backends
	phaseAdding   = "adding"   // add write → new backend seen UP (+ margin)
	phaseMid      = "mid"      // N+1 backends
	phaseRemoving = "removing" // remove write → seen gone (+ margin)
	phasePost     = "post"     // N backends again; includes the invalid write and the restore
)

var phases = []string{phasePre, phaseAdding, phaseMid, phaseRemoving, phasePost}

// margin is added to poll-observed times before a stable phase begins: a
// request sent just after the poll may have been queued behind older ones.
const margin = 100 * time.Millisecond

// Run is the analysis of one add/remove/invalid cycle.
type Run struct {
	Run            int            `json:"run"`
	ID             string         `json:"id"`
	Requests       int            `json:"requests"`
	Failed         int            `json:"failed"`
	FailedByPhase  map[string]int `json:"failed_by_phase"`
	AppearMS       float64        `json:"appear_ms"`        // add write → listed (in the ring)
	UpMS           float64        `json:"up_ms"`            // add write → UP
	FirstRequestMS float64        `json:"first_request_ms"` // add write → first request it answered (send time); -1 if none
	GoneMS         float64        `json:"gone_ms"`          // remove write → not listed
	LastRequestMS  float64        `json:"last_request_ms"`  // remove write → last request it answered (send time); may be < 0
	Keys           int            `json:"keys"`             // keys seen in both pre and mid
	Moved          int            `json:"moved"`            // keys whose mid owner differs from pre owner
	MovedToNew     int            `json:"moved_to_new"`     // ... and went to the new backend
	Unnecessary    int            `json:"unnecessary"`      // ... and went to another old backend
	MovedPct       float64        `json:"moved_pct"`
	TheoryPct      float64        `json:"theory_pct"`        // 100/(N+1)
	PostKeys       int            `json:"post_keys"`         // keys seen in both pre and post
	PostMismatch   int            `json:"post_mismatch"`     // post owner != pre owner
	InvalidHeld    bool           `json:"invalid_held"`      // status unchanged for the whole hold after the invalid write
	InvalidErrors  float64        `json:"invalid_errors"`    // parse-error counter increase over the hold
	RestoreHeld    bool           `json:"restore_held"`      // status unchanged after restoring the valid file
	Violations     []string       `json:"violations"`        // session-check failures
	Invalid        []string       `json:"invalid,omitempty"` // why the run can't be used
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func ns(t int64) time.Time { return time.Unix(0, t) }

// analyze computes a Run. n is the backend count before the add.
func analyze(results []Result, add, remove, invalid, restore Apply, id string, n, run int) Run {
	out := Run{
		Run: run, ID: id, Requests: len(results), FirstRequestMS: -1,
		FailedByPhase: map[string]int{}, Violations: []string{},
		TheoryPct: 100 / float64(n+1),
	}
	for _, p := range phases {
		out.FailedByPhase[p] = 0
	}
	addAt, upAt := ns(add.WriteNS), ns(add.UpNS)
	removeAt, goneAt := ns(remove.WriteNS), ns(remove.GoneNS)
	out.AppearMS = ms(ns(add.AppearNS).Sub(addAt))
	out.UpMS = ms(upAt.Sub(addAt))
	out.GoneMS = ms(goneAt.Sub(removeAt))
	out.InvalidHeld = invalid.Unchanged
	out.InvalidErrors = invalid.ErrorsAfter - invalid.ErrorsBefore
	out.RestoreHeld = restore.Unchanged

	phaseOf := func(t time.Time) string {
		switch {
		case t.Before(addAt):
			return phasePre
		case t.Before(upAt.Add(margin)):
			return phaseAdding
		case t.Before(removeAt):
			return phaseMid
		case t.Before(goneAt.Add(margin)):
			return phaseRemoving
		}
		return phasePost
	}

	slices.SortStableFunc(results, func(a, b Result) int { return a.Timestamp.Compare(b.Timestamp) })
	seen := map[string]map[string][]string{} // phase -> key -> backends in send order
	for _, p := range phases {
		seen[p] = map[string][]string{}
	}
	var first, last time.Time
	for _, r := range results {
		ph := phaseOf(r.Timestamp)
		if r.failed() {
			out.Failed++
			out.FailedByPhase[ph]++
			continue
		}
		var e echo
		if err := json.Unmarshal(r.Body, &e); err != nil || e.ID == "" || e.SessionKey == "" {
			out.Violations = append(out.Violations, "unparseable body at "+r.Timestamp.Format(time.RFC3339Nano))
			continue
		}
		seen[ph][e.SessionKey] = append(seen[ph][e.SessionKey], e.ID)
		if e.ID == id {
			if first.IsZero() {
				first = r.Timestamp
			}
			last = r.Timestamp
		}
	}
	if !first.IsZero() {
		out.FirstRequestMS = ms(first.Sub(addAt))
		out.LastRequestMS = ms(last.Sub(removeAt))
	}

	// owner returns the single backend a key used in a stable phase.
	owner := func(ph, key string) (string, bool) {
		ids := uniq(seen[ph][key])
		if len(ids) == 0 {
			return "", false
		}
		if len(ids) > 1 {
			out.Violations = append(out.Violations, fmt.Sprintf("%s: %d backends in phase %s %v", key, len(ids), ph, ids))
			return "", false
		}
		return ids[0], true
	}
	keys := make([]string, 0, len(seen[phasePre]))
	for k := range seen[phasePre] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		pre, ok := owner(phasePre, k)
		if !ok {
			continue
		}
		if pre == id {
			out.Violations = append(out.Violations, k+": served by "+id+" before it was added")
			continue
		}
		mid, okMid := owner(phaseMid, k)
		if okMid {
			out.Keys++
			if mid != pre {
				out.Moved++
				if mid == id {
					out.MovedToNew++
				} else {
					out.Unnecessary++
				}
			}
		}
		// Transitional phases: only the before- or after-owner may answer.
		allowed := func(ph string, ids ...string) {
			for _, got := range uniq(seen[ph][k]) {
				if !slices.Contains(ids, got) {
					out.Violations = append(out.Violations, fmt.Sprintf("%s: %s in phase %s (expected one of %v)", k, got, ph, ids))
				}
			}
		}
		after := pre
		if okMid {
			after = mid
		}
		allowed(phaseAdding, pre, after)
		allowed(phaseRemoving, after, pre)
		if post, ok := owner(phasePost, k); ok {
			out.PostKeys++
			if post != pre {
				out.PostMismatch++
			}
		}
	}
	if out.Keys > 0 {
		out.MovedPct = 100 * float64(out.Moved) / float64(out.Keys)
	}

	if out.Requests == 0 {
		out.Invalid = append(out.Invalid, "no requests")
	}
	if out.Keys == 0 {
		out.Invalid = append(out.Invalid, "no key seen both before the add and while the new backend was in")
	}
	if add.AppearNS == 0 || add.UpNS == 0 || remove.GoneNS == 0 {
		out.Invalid = append(out.Invalid, "missing poll times")
	}
	return out
}

func uniq(ids []string) []string {
	var out []string
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func readResults(r io.Reader) ([]Result, error) {
	var out []Result
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var res Result
		if err := json.Unmarshal(sc.Bytes(), &res); err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, sc.Err()
}

func readApply(path string) (Apply, error) {
	var a Apply
	b, err := os.ReadFile(path)
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal(b, &a)
}

func runCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	resultsPath := fs.String("results", "", "vegeta results as JSON lines")
	addPath := fs.String("add", "", "apply output for the add")
	removePath := fs.String("remove", "", "apply output for the removal")
	invalidPath := fs.String("invalid", "", "apply output for the invalid write")
	restorePath := fs.String("restore", "", "apply output for the restore")
	id := fs.String("id", "", "added backend id")
	n := fs.Int("n", 0, "backends before the add")
	run := fs.Int("run", 0, "run number")
	_ = fs.Parse(args)

	f, err := os.Open(*resultsPath)
	if err != nil {
		return err
	}
	defer f.Close()
	results, err := readResults(f)
	if err != nil {
		return err
	}
	var ap [4]Apply
	for i, p := range []string{*addPath, *removePath, *invalidPath, *restorePath} {
		if ap[i], err = readApply(p); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return json.NewEncoder(w).Encode(analyze(results, ap[0], ap[1], ap[2], ap[3], *id, *n, *run))
}

// ---- summary ----

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	sort.Float64s(s)
	if len(s) == 0 {
		return 0
	}
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// summarize writes the per-run table, the aggregates and every failed check.
// It reports whether all checks passed.
func summarize(runs []Run, maxAppear time.Duration, w io.Writer) bool {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if len(runs) == 0 {
		fail("no runs")
	}
	var appear, up, firstReq, gone, lastReq []float64
	var moved, toNew, unnecessary, postKeys, postMismatch, failed, requests int
	fmt.Fprintf(w, "%-4s %9s %9s %9s %9s %9s %7s %13s %6s %7s %7s %8s\n",
		"run", "appear_ms", "up_ms", "first_ms", "gone_ms", "last_ms", "failed", "moved/keys", "unnec", "post!=", "invalid", "restore")
	for _, r := range runs {
		fmt.Fprintf(w, "%-4d %9.1f %9.1f %9.1f %9.1f %9.1f %7d %6d/%-6d %6d %7d %7v %8v\n",
			r.Run, r.AppearMS, r.UpMS, r.FirstRequestMS, r.GoneMS, r.LastRequestMS, r.Failed,
			r.Moved, r.Keys, r.Unnecessary, r.PostMismatch, r.InvalidHeld, r.RestoreHeld)
		appear, up, firstReq, gone, lastReq = append(appear, r.AppearMS), append(up, r.UpMS), append(firstReq, r.FirstRequestMS), append(gone, r.GoneMS), append(lastReq, r.LastRequestMS)
		moved, toNew, unnecessary = moved+r.Moved, toNew+r.MovedToNew, unnecessary+r.Unnecessary
		postKeys, postMismatch, failed, requests = postKeys+r.PostKeys, postMismatch+r.PostMismatch, failed+r.Failed, requests+r.Requests

		for _, why := range r.Invalid {
			fail("run %d invalid: %s", r.Run, why)
		}
		if r.Failed > 0 {
			fail("run %d: %d failed requests %v", r.Run, r.Failed, r.FailedByPhase)
		}
		if time.Duration(r.AppearMS*float64(time.Millisecond)) > maxAppear {
			fail("run %d: appear %.1f ms > %s", r.Run, r.AppearMS, maxAppear)
		}
		if r.FirstRequestMS < 0 {
			fail("run %d: the new backend served no request", r.Run)
		}
		if r.Unnecessary > 0 {
			fail("run %d: %d keys moved between old backends", r.Run, r.Unnecessary)
		}
		if r.PostMismatch > 0 {
			fail("run %d: %d keys did not return to their owner after removal", r.Run, r.PostMismatch)
		}
		if !r.InvalidHeld {
			fail("run %d: membership/health changed after the invalid write", r.Run)
		}
		if r.InvalidErrors <= 0 {
			fail("run %d: parse-error counter did not increase after the invalid write", r.Run)
		}
		if !r.RestoreHeld {
			fail("run %d: status changed after restoring the valid file", r.Run)
		}
		if len(r.Violations) > 0 {
			fail("run %d: %d session violations, first: %s", r.Run, len(r.Violations), r.Violations[0])
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "runs=%d requests=%d failed=%d\n", len(runs), requests, failed)
	for _, row := range []struct {
		name string
		xs   []float64
	}{
		{"(a)  add write -> listed in /debug/backends (in ring)", appear},
		{"(a') add write -> UP (routable)", up},
		{"(b)  add write -> first request served (send time)", firstReq},
		{"     remove write -> gone from /debug/backends", gone},
		{"     remove write -> last request served (send time)", lastReq},
	} {
		fmt.Fprintf(w, "%-55s median %8.1f ms  max %8.1f ms\n", row.name, median(row.xs), slices.Max(append([]float64{-1e18}, row.xs...)))
	}
	theory := 0.0
	if len(runs) > 0 {
		theory = runs[0].TheoryPct
	}
	// Every run uses the same keys on the same ring, so the runs repeat one
	// measurement; report the per-run range, not a pooled percentage.
	lo, hi := 100.0, 0.0
	for _, r := range runs {
		lo, hi = min(lo, r.MovedPct), max(hi, r.MovedPct)
	}
	fmt.Fprintf(w, "keys moved on add, per run: %.2f%%..%.2f%% of keys seen (theory 1/(N+1) = %.2f%%); summed over runs: %d moved, %d to the new backend, %d unnecessary\n",
		lo, hi, theory, moved, toNew, unnecessary)
	fmt.Fprintf(w, "keys back on their original owner after removal: %d/%d (mismatches %d)\n", postKeys-postMismatch, postKeys, postMismatch)
	if len(problems) == 0 {
		fmt.Fprintf(w, "PASS: 0 failed requests; every add listed within %s; no unnecessary moves; invalid write ignored\n", maxAppear)
		return true
	}
	for _, p := range problems {
		fmt.Fprintln(w, "FAIL:", p)
	}
	return false
}

func summaryCmd(args []string, w io.Writer) (bool, error) {
	fs := flag.NewFlagSet("summary", flag.ExitOnError)
	runsPath := fs.String("runs", "", "runs as JSON lines")
	maxAppear := fs.Duration("max-appear", 3*time.Second, "limit for add write -> listed")
	_ = fs.Parse(args)
	b, err := os.ReadFile(*runsPath)
	if err != nil {
		return false, err
	}
	var runs []Run
	dec := json.NewDecoder(bytes.NewReader(b))
	for {
		var r Run
		if err := dec.Decode(&r); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return false, err
		}
		runs = append(runs, r)
	}
	return summarize(runs, *maxAppear, w), nil
}

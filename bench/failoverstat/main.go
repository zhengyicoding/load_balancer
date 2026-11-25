// Command failoverstat analyzes bench/failover.sh runs.
//
//	failoverstat now                     print the current time in unix ns
//	failoverstat allup < status.json     exit 0 iff every backend in /debug/backends is UP
//	failoverstat watch -url URL -id b3 -interval 10ms -timeout 15s
//	                                     poll /debug/backends until backend b3 is DOWN;
//	                                     print the unix ns at which that poll's response arrived
//	failoverstat run -results r.jsonl -kill-ns N -killed b3 -run 1 [-detect-ns N -poll-interval 10ms]
//	                                     analyze one run (vegeta `encode --to json` output);
//	                                     prints one JSON line
//	failoverstat summary -runs runs.jsonl -max 3s [-expect-failures]
//	                                     print every run plus median and max downtime and
//	                                     detection time; exit 1 if any run is invalid, max
//	                                     downtime >= -max, or (with -expect-failures, the
//	                                     retry-off control) any run has no failures
//
// Downtime is measured from vegeta's per-request results: the send time of
// the last failed request minus the kill time (0 if nothing failed). A request
// fails if it got a transport error or a non-2xx status.
//
// Detection time is kill time → arrival of the first /debug/backends response
// showing the killed backend DOWN. It is an upper bound: the transition
// happened at most one poll interval plus one poll round trip earlier.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: failoverstat now|allup|run|summary [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "now":
		fmt.Println(time.Now().UnixNano())
	case "allup":
		var ok bool
		ok, err = allUp(os.Stdin)
		if err == nil && !ok {
			os.Exit(1)
		}
	case "watch":
		err = watchCmd(os.Args[2:], os.Stdout)
	case "run":
		err = runCmd(os.Args[2:], os.Stdout)
	case "summary":
		var ok bool
		ok, err = summaryCmd(os.Args[2:], os.Stdout)
		if err == nil && !ok {
			os.Exit(1)
		}
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "failoverstat:", err)
		os.Exit(2)
	}
}

type backendStatus struct{ ID, State string }

func decodeStatus(r io.Reader) ([]backendStatus, error) {
	var bs []backendStatus
	err := json.NewDecoder(r).Decode(&bs)
	return bs, err
}

// stateOf returns id's state in bs, or "".
func stateOf(bs []backendStatus, id string) string {
	for _, b := range bs {
		if b.ID == id {
			return b.State
		}
	}
	return ""
}

// watch polls url every interval until id is DOWN and returns the time the
// response showing DOWN arrived. Poll errors (e.g. a slow response) are
// skipped, not fatal.
func watch(url, id string, interval, timeout time.Duration, now func() time.Time) (time.Time, error) {
	client := &http.Client{Timeout: time.Second}
	deadline := now().Add(timeout)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if resp, err := client.Get(url); err == nil {
			bs, derr := decodeStatus(resp.Body)
			resp.Body.Close()
			at := now()
			if derr == nil {
				switch stateOf(bs, id) {
				case "DOWN":
					return at, nil
				case "":
					return time.Time{}, fmt.Errorf("backend %q not in status", id)
				}
			}
		}
		if now().After(deadline) {
			return time.Time{}, fmt.Errorf("backend %s not DOWN within %v", id, timeout)
		}
		<-tick.C
	}
}

func watchCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	url := fs.String("url", "http://127.0.0.1:9100/debug/backends", "status endpoint")
	id := fs.String("id", "", "backend to wait for")
	interval := fs.Duration("interval", 10*time.Millisecond, "poll interval")
	timeout := fs.Duration("timeout", 15*time.Second, "give up after")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *id == "" {
		return errors.New("watch: -id is required")
	}
	at, err := watch(*url, *id, *interval, *timeout, time.Now)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, at.UnixNano())
	return err
}

func allUp(r io.Reader) (bool, error) {
	bs, err := decodeStatus(r)
	if err != nil {
		return false, err
	}
	if len(bs) == 0 {
		return false, nil
	}
	for _, b := range bs {
		if b.State != "UP" {
			return false, nil
		}
	}
	return true, nil
}

// Result is one line of `vegeta encode --to json`.
type Result struct {
	Timestamp time.Time `json:"timestamp"` // when the request was sent
	Latency   int64     `json:"latency"`   // ns
	Code      int       `json:"code"`
	Error     string    `json:"error"`
	Body      []byte    `json:"body"` // base64 in the JSON
}

func (r Result) failed() bool { return r.Error != "" || r.Code < 200 || r.Code > 299 }
func (r Result) done() time.Time {
	return r.Timestamp.Add(time.Duration(r.Latency))
}

// echo is cmd/backend's response body.
type echo struct {
	ID         string `json:"id"`
	SessionKey string `json:"session_key"`
}

// Run is the analysis of one failover run.
type Run struct {
	Run              int      `json:"run"`
	Killed           string   `json:"killed"`
	Requests         int      `json:"requests"`
	Failed           int      `json:"failed"`
	FailedBeforeKill int      `json:"failed_before_kill"`
	DowntimeMS       float64  `json:"downtime_ms"`       // last failed send − kill
	LastFailDoneMS   float64  `json:"last_fail_done_ms"` // last failed completion − kill
	DetectionMS      float64  `json:"detection_ms"`      // kill → status shows DOWN (upper bound); -1 if not measured
	PollIntervalMS   float64  `json:"poll_interval_ms"`  // status poll interval for DetectionMS
	Keys             int      `json:"keys"`              // distinct session keys seen
	KeysOnKilled     int      `json:"keys_on_killed"`    // keys owned by the killed backend
	Moved            []string `json:"moved"`             // "key:from->to" for killed keys
	Violations       []string `json:"violations"`        // session-check failures
	Invalid          []string `json:"invalid,omitempty"` // why the run can't be used
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// analyze computes a Run from vegeta results.
//
// Session check, per key, over 2xx responses: requests that completed before
// the kill must all have hit one backend, the key's owner. After that, a key
// owned by the killed backend must show killed* X+ for one surviving X (a few
// requests may still reach the killed backend while `docker kill` lands), and
// any other key must stay on its owner.
func analyze(results []Result, kill time.Time, killed string, run int) Run {
	out := Run{Run: run, Killed: killed, Requests: len(results), DetectionMS: -1, Moved: []string{}, Violations: []string{}}
	slices.SortStableFunc(results, func(a, b Result) int { return a.Timestamp.Compare(b.Timestamp) })

	var lastSend, lastDone time.Duration
	type obs struct{ pre, post []string }
	keys := map[string]*obs{}
	for _, r := range results {
		if r.failed() {
			out.Failed++
			if r.done().Before(kill) {
				out.FailedBeforeKill++
				continue
			}
			lastSend = max(lastSend, r.Timestamp.Sub(kill))
			lastDone = max(lastDone, r.done().Sub(kill))
			continue
		}
		var e echo
		if err := json.Unmarshal(r.Body, &e); err != nil || e.ID == "" || e.SessionKey == "" {
			out.Violations = append(out.Violations, fmt.Sprintf("unparseable body at %s", r.Timestamp.Format(time.RFC3339Nano)))
			continue
		}
		o := keys[e.SessionKey]
		if o == nil {
			o = &obs{}
			keys[e.SessionKey] = o
		}
		if r.done().Before(kill) {
			o.pre = append(o.pre, e.ID)
		} else {
			o.post = append(o.post, e.ID)
		}
	}
	out.DowntimeMS, out.LastFailDoneMS = ms(lastSend), ms(lastDone)
	out.Keys = len(keys)

	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		o := keys[k]
		if len(o.pre) == 0 {
			out.Violations = append(out.Violations, k+": no successful request before the kill")
			continue
		}
		owner := o.pre[0]
		if slices.ContainsFunc(o.pre, func(id string) bool { return id != owner }) {
			out.Violations = append(out.Violations, fmt.Sprintf("%s: %d backends before the kill %v", k, len(uniq(o.pre)), uniq(o.pre)))
			continue
		}
		if owner != killed {
			if moved := uniq(o.post); len(moved) > 1 || (len(moved) == 1 && moved[0] != owner) {
				out.Violations = append(out.Violations, fmt.Sprintf("%s: owner %s is alive but key went to %v", k, owner, moved))
			}
			continue
		}
		out.KeysOnKilled++
		if v := checkMoved(o.post, killed); v != "" {
			out.Violations = append(out.Violations, k+": "+v)
			continue
		}
		out.Moved = append(out.Moved, fmt.Sprintf("%s:%s->%s", k, killed, o.post[len(o.post)-1]))
	}

	if out.Requests == 0 {
		out.Invalid = append(out.Invalid, "no requests")
	}
	if out.FailedBeforeKill > 0 {
		out.Invalid = append(out.Invalid, fmt.Sprintf("%d failures before the kill", out.FailedBeforeKill))
	}
	if out.KeysOnKilled == 0 {
		out.Invalid = append(out.Invalid, "no session key was on the killed backend")
	}
	return out
}

// checkMoved checks that post matches killed* X+ for a single X != killed.
func checkMoved(post []string, killed string) string {
	i := 0
	for i < len(post) && post[i] == killed {
		i++
	}
	if i == len(post) {
		return "never moved off the killed backend"
	}
	x := post[i]
	for _, id := range post[i:] {
		if id != x {
			return fmt.Sprintf("moved to %s, then %s (sequence %v)", x, id, compress(post))
		}
	}
	return ""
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

// compress run-length encodes ids for messages: [a a b] -> [a×2 b×1].
func compress(ids []string) []string {
	var out []string
	for i := 0; i < len(ids); {
		j := i
		for j < len(ids) && ids[j] == ids[i] {
			j++
		}
		out = append(out, fmt.Sprintf("%s×%d", ids[i], j-i))
		i = j
	}
	return out
}

func readResults(r io.Reader) ([]Result, error) {
	var out []Result
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var res Result
		if err := json.Unmarshal([]byte(line), &res); err != nil {
			return nil, fmt.Errorf("line %d: %w", len(out)+1, err)
		}
		out = append(out, res)
	}
	return out, sc.Err()
}

func runCmd(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	path := fs.String("results", "", "vegeta results as JSON lines")
	killNS := fs.Int64("kill-ns", 0, "kill time, unix ns")
	killed := fs.String("killed", "", "ID of the killed backend")
	run := fs.Int("run", 0, "run number")
	detectNS := fs.Int64("detect-ns", 0, "unix ns when status first showed the killed backend DOWN (0: not measured)")
	poll := fs.Duration("poll-interval", 0, "status poll interval used for -detect-ns")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *path == "" || *killNS == 0 || *killed == "" {
		return errors.New("run: -results, -kill-ns and -killed are required")
	}
	f, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer f.Close()
	results, err := readResults(f)
	if err != nil {
		return err
	}
	r := analyze(results, time.Unix(0, *killNS), *killed, *run)
	if *detectNS != 0 {
		r.DetectionMS = ms(time.Unix(0, *detectNS).Sub(time.Unix(0, *killNS)))
		r.PollIntervalMS = ms(*poll)
	} else {
		r.Invalid = append(r.Invalid, "detection time not measured")
	}
	return json.NewEncoder(w).Encode(r)
}

// Summary aggregates runs.
type Summary struct {
	N                 int
	TotalFailed       int
	MedianDowntimeMS  float64 // medians are the mean of the two middle values when N is even
	MaxDowntimeMS     float64
	MaxLastFailDoneMS float64
	MedianDetectionMS float64
	MaxDetectionMS    float64
	OK                bool
	Reasons           []string
}

// median returns the median of xs (mean of the two middle values for even n).
func median(xs []float64) float64 {
	d := slices.Clone(xs)
	sort.Float64s(d)
	n := len(d)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return d[n/2]
	}
	return (d[n/2-1] + d[n/2]) / 2
}

// summarize checks runs against limit. With expectFailures (the retry-off
// negative control) every run must show failed requests and non-zero
// downtime; zero there means the measurement is broken.
func summarize(runs []Run, limit time.Duration, expectFailures bool) Summary {
	s := Summary{N: len(runs), OK: true}
	if len(runs) == 0 {
		s.OK = false
		s.Reasons = append(s.Reasons, "no runs")
		return s
	}
	d := make([]float64, len(runs))
	det := make([]float64, len(runs))
	for i, r := range runs {
		d[i] = r.DowntimeMS
		det[i] = r.DetectionMS
		s.TotalFailed += r.Failed
		s.MaxLastFailDoneMS = max(s.MaxLastFailDoneMS, r.LastFailDoneMS)
		if expectFailures && (r.Failed == 0 || r.DowntimeMS <= 0) {
			s.OK = false
			s.Reasons = append(s.Reasons, fmt.Sprintf("run %d: control expected failures but got failed=%d downtime=%.3f ms (analyzer or setup broken)", r.Run, r.Failed, r.DowntimeMS))
		}
		if len(r.Invalid) > 0 {
			s.OK = false
			s.Reasons = append(s.Reasons, fmt.Sprintf("run %d invalid: %s", r.Run, strings.Join(r.Invalid, "; ")))
		}
		if len(r.Violations) > 0 {
			s.OK = false
			s.Reasons = append(s.Reasons, fmt.Sprintf("run %d session check: %d violations", r.Run, len(r.Violations)))
		}
	}
	s.MedianDowntimeMS, s.MaxDowntimeMS = median(d), slices.Max(d)
	s.MedianDetectionMS, s.MaxDetectionMS = median(det), slices.Max(det)
	if s.MaxDowntimeMS >= ms(limit) {
		s.OK = false
		s.Reasons = append(s.Reasons, fmt.Sprintf("max downtime %.3f ms >= %v", s.MaxDowntimeMS, limit))
	}
	return s
}

func summaryCmd(args []string, w io.Writer) (bool, error) {
	fs := flag.NewFlagSet("summary", flag.ContinueOnError)
	path := fs.String("runs", "", "JSON lines written by `failoverstat run`")
	limit := fs.Duration("max", 3*time.Second, "max downtime allowed")
	expect := fs.Bool("expect-failures", false, "negative control: every run must have failures")
	if err := fs.Parse(args); err != nil {
		return false, err
	}
	f, err := os.Open(*path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var runs []Run
	dec := json.NewDecoder(f)
	for {
		var r Run
		if err := dec.Decode(&r); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return false, err
		}
		runs = append(runs, r)
	}
	fmt.Fprintf(w, "%-4s %-6s %9s %7s %13s %17s %13s %10s %8s\n", "run", "killed", "requests", "failed", "downtime_ms", "last_fail_done_ms", "detection_ms", "keys_moved", "session")
	var polls []float64
	for _, r := range runs {
		sess := "OK"
		if len(r.Violations) > 0 {
			sess = fmt.Sprintf("FAIL(%d)", len(r.Violations))
		}
		if !slices.Contains(polls, r.PollIntervalMS) {
			polls = append(polls, r.PollIntervalMS)
		}
		fmt.Fprintf(w, "%-4d %-6s %9d %7d %13.3f %17.3f %13.3f %10d %8s\n", r.Run, r.Killed, r.Requests, r.Failed, r.DowntimeMS, r.LastFailDoneMS, r.DetectionMS, len(r.Moved), sess)
	}
	s := summarize(runs, *limit, *expect)
	fmt.Fprintf(w, "\nruns=%d  total_failed=%d  median_downtime_ms=%.3f  max_downtime_ms=%.3f  max_last_fail_done_ms=%.3f  limit=%v\n",
		s.N, s.TotalFailed, s.MedianDowntimeMS, s.MaxDowntimeMS, s.MaxLastFailDoneMS, *limit)
	fmt.Fprintf(w, "median_detection_ms=%.3f  max_detection_ms=%.3f  (kill -> first /debug/backends response showing DOWN; poll interval %v ms; upper bound by at most one interval + one poll round trip)\n",
		s.MedianDetectionMS, s.MaxDetectionMS, polls)
	if *expect {
		fmt.Fprintln(w, "mode: negative control (-expect-failures): every run must show failures")
	}
	for _, reason := range s.Reasons {
		fmt.Fprintln(w, "FAIL:", reason)
	}
	if s.OK {
		fmt.Fprintln(w, "PASS")
	}
	return s.OK, nil
}

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var kill = time.Date(2026, 1, 1, 0, 0, 10, 0, time.UTC)

// at builds a result sent at kill+offset with the given latency.
func ok(offset, lat time.Duration, backend, key string) Result {
	body, _ := json.Marshal(echo{ID: backend, SessionKey: key})
	return Result{Timestamp: kill.Add(offset), Latency: int64(lat), Code: 200, Body: body}
}

func fail(offset, lat time.Duration, code int, errMsg string) Result {
	return Result{Timestamp: kill.Add(offset), Latency: int64(lat), Code: code, Error: errMsg}
}

const msec = time.Millisecond

// base has key k1 on b1 (to be killed) and k2 on b2, both before the kill.
func base() []Result {
	return []Result{
		ok(-2000*msec, msec, "b1", "k1"),
		ok(-1500*msec, msec, "b2", "k2"),
		ok(-1000*msec, msec, "b1", "k1"),
		ok(-500*msec, msec, "b2", "k2"),
	}
}

func with(rs ...Result) []Result { return append(base(), rs...) }

func TestAnalyzeDowntime(t *testing.T) {
	tests := []struct {
		name          string
		results       []Result
		wantFailed    int
		wantBefore    int
		wantDowntime  float64
		wantDone      float64
		wantInvalid   bool
		wantViolation bool
	}{
		{"no failures", with(ok(10*msec, msec, "b3", "k1"), ok(20*msec, msec, "b2", "k2")), 0, 0, 0, 0, false, false},
		{"failures after kill", with(
			fail(5*msec, 2*msec, 502, ""),
			fail(300*msec, 10*msec, 0, "connection refused"),
			ok(400*msec, msec, "b3", "k1"),
		), 2, 0, 300, 310, false, false},
		{"in-flight at kill counts, downtime clamps at 0", with(
			fail(-3*msec, 5*msec, 502, ""),
			ok(10*msec, msec, "b3", "k1"),
		), 1, 0, 0, 2, false, false},
		{"latest send defines downtime, not latest completion", with(
			fail(100*msec, 900*msec, 502, ""),
			fail(200*msec, 10*msec, 502, ""),
			ok(300*msec, msec, "b3", "k1"),
		), 2, 0, 200, 1000, false, false},
		{"5xx counts as failure", with(fail(50*msec, msec, 503, ""), ok(60*msec, msec, "b3", "k1")), 1, 0, 50, 51, false, false},
		{"failure before kill invalidates", with(fail(-800*msec, msec, 500, ""), ok(60*msec, msec, "b3", "k1")), 1, 1, 0, 0, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := analyze(tt.results, kill, "b1", 1)
			if r.Failed != tt.wantFailed || r.FailedBeforeKill != tt.wantBefore {
				t.Errorf("failed=%d before=%d, want %d %d", r.Failed, r.FailedBeforeKill, tt.wantFailed, tt.wantBefore)
			}
			if r.DowntimeMS != tt.wantDowntime || r.LastFailDoneMS != tt.wantDone {
				t.Errorf("downtime=%v done=%v, want %v %v", r.DowntimeMS, r.LastFailDoneMS, tt.wantDowntime, tt.wantDone)
			}
			if (len(r.Invalid) > 0) != tt.wantInvalid {
				t.Errorf("invalid = %v, want %v", r.Invalid, tt.wantInvalid)
			}
			if (len(r.Violations) > 0) != tt.wantViolation {
				t.Errorf("violations = %v, want %v", r.Violations, tt.wantViolation)
			}
		})
	}
}

func TestAnalyzeSessions(t *testing.T) {
	tests := []struct {
		name      string
		results   []Result
		violation string // substring; "" means none
		invalid   bool
		moved     int
	}{
		{"dead key moves to one survivor", with(
			ok(10*msec, msec, "b3", "k1"), ok(20*msec, msec, "b3", "k1"), ok(30*msec, msec, "b2", "k2"),
		), "", false, 1},
		{"dead* X+ is fine (kill still landing)", with(
			ok(1*msec, msec, "b1", "k1"), ok(10*msec, msec, "b3", "k1"), ok(20*msec, msec, "b3", "k1"),
		), "", false, 1},
		{"back to dead after moving", with(
			ok(10*msec, msec, "b3", "k1"), ok(20*msec, msec, "b1", "k1"),
		), "then b1", false, 0},
		{"two survivors", with(
			ok(10*msec, msec, "b3", "k1"), ok(20*msec, msec, "b4", "k1"),
		), "then b4", false, 0},
		{"never moved", with(ok(10*msec, msec, "b1", "k1")), "never moved", false, 0},
		{"no post-kill data for dead key", base(), "never moved", false, 0},
		{"unaffected key moves", with(
			ok(10*msec, msec, "b3", "k1"), ok(20*msec, msec, "b3", "k2"),
		), "owner b2 is alive", false, 1},
		{"two backends before kill", with(
			ok(-100*msec, msec, "b3", "k2"), ok(10*msec, msec, "b3", "k1"),
		), "2 backends before the kill", false, 1},
		{"request straddling the kill is post-kill", with(
			ok(-1*msec, 5*msec, "b3", "k1"), ok(10*msec, msec, "b3", "k1"),
		), "", false, 1},
		{"no key on killed backend", []Result{ok(-100*msec, msec, "b2", "k2"), ok(10*msec, msec, "b2", "k2")}, "", true, 0},
		{"unparseable body", with(Result{Timestamp: kill.Add(10 * msec), Code: 200, Body: []byte("nope")}, ok(20*msec, msec, "b3", "k1")), "unparseable", false, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := analyze(tt.results, kill, "b1", 1)
			joined := strings.Join(r.Violations, " | ")
			if tt.violation == "" && len(r.Violations) > 0 {
				t.Errorf("unexpected violations: %s", joined)
			}
			if tt.violation != "" && !strings.Contains(joined, tt.violation) {
				t.Errorf("violations %q do not contain %q", joined, tt.violation)
			}
			if (len(r.Invalid) > 0) != tt.invalid {
				t.Errorf("invalid = %v, want %v", r.Invalid, tt.invalid)
			}
			if len(r.Moved) != tt.moved {
				t.Errorf("moved = %v, want %d", r.Moved, tt.moved)
			}
		})
	}
}

func TestSummarize(t *testing.T) {
	runs := func(ds ...float64) []Run {
		var out []Run
		for i, d := range ds {
			out = append(out, Run{Run: i + 1, DowntimeMS: d, LastFailDoneMS: d + 1})
		}
		return out
	}
	tests := []struct {
		name   string
		runs   []Run
		median float64
		maxD   float64
		ok     bool
	}{
		{"odd", runs(3, 1, 2), 2, 3, true},
		{"even", runs(4, 1, 3, 2), 2.5, 4, true},
		{"at limit fails", runs(100, 3000), 1550, 3000, false},
		{"under limit", runs(100, 2999.9), 1549.95, 2999.9, true},
		{"invalid run fails", append(runs(1), Run{Run: 2, Invalid: []string{"x"}}), 0.5, 1, false},
		{"violation fails", append(runs(1), Run{Run: 2, Violations: []string{"x"}}), 0.5, 1, false},
		{"no runs", nil, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := summarize(tt.runs, 3*time.Second, false)
			if s.MedianDowntimeMS != tt.median || s.MaxDowntimeMS != tt.maxD || s.OK != tt.ok {
				t.Errorf("got median=%v max=%v ok=%v (%v), want %v %v %v", s.MedianDowntimeMS, s.MaxDowntimeMS, s.OK, s.Reasons, tt.median, tt.maxD, tt.ok)
			}
		})
	}
}

func TestAllUp(t *testing.T) {
	tests := []struct {
		in   string
		want bool
		err  bool
	}{
		{`[{"id":"b1","state":"UP"},{"id":"b2","state":"UP"}]`, true, false},
		{`[{"id":"b1","state":"UP"},{"id":"b2","state":"RECOVERING"}]`, false, false},
		{`[{"id":"b1","state":"SUSPECT"}]`, false, false},
		{`[]`, false, false},
		{`nope`, false, true},
	}
	for _, tt := range tests {
		got, err := allUp(strings.NewReader(tt.in))
		if got != tt.want || (err != nil) != tt.err {
			t.Errorf("allUp(%s) = %v, %v; want %v, err=%v", tt.in, got, err, tt.want, tt.err)
		}
	}
}

// TestRunAndSummaryCommands goes through the vegeta JSON encoding (base64
// body, RFC 3339 timestamp, latency in ns) end to end.
func TestRunAndSummaryCommands(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	for _, r := range with(fail(40*msec, msec, 502, ""), ok(50*msec, msec, "b3", "k1")) {
		line, _ := json.Marshal(r)
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if !strings.Contains(buf.String(), `"body":"eyJ`) {
		t.Fatalf("body not base64 encoded: %s", buf.String())
	}
	results := filepath.Join(dir, "r.jsonl")
	if err := os.WriteFile(results, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var runOut bytes.Buffer
	if err := runCmd([]string{"-results", results, "-kill-ns", "1767225610000000000", "-killed", "b1", "-run", "7",
		"-detect-ns", "1767225610012500000", "-poll-interval", "10ms"}, &runOut); err != nil {
		t.Fatal(err)
	}
	var r Run
	if err := json.Unmarshal(runOut.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Run != 7 || r.Failed != 1 || r.DowntimeMS != 40 || r.DetectionMS != 12.5 || r.PollIntervalMS != 10 || len(r.Violations) != 0 || len(r.Invalid) != 0 {
		t.Fatalf("run = %+v", r)
	}
	runs := filepath.Join(dir, "runs.jsonl")
	if err := os.WriteFile(runs, runOut.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var sumOut bytes.Buffer
	okAll, err := summaryCmd([]string{"-runs", runs}, &sumOut)
	if err != nil || !okAll {
		t.Fatalf("summary ok=%v err=%v\n%s", okAll, err, sumOut.String())
	}
	if !strings.Contains(sumOut.String(), "median_downtime_ms=40.000") || !strings.Contains(sumOut.String(), "median_detection_ms=12.500") ||
		!strings.Contains(sumOut.String(), "poll interval [10] ms") || !strings.Contains(sumOut.String(), "PASS") {
		t.Errorf("summary output:\n%s", sumOut.String())
	}
}

func TestRunWithoutDetectionIsInvalid(t *testing.T) {
	dir := t.TempDir()
	line, _ := json.Marshal(ok(-time.Second, msec, "b1", "k1"))
	path := filepath.Join(dir, "r.jsonl")
	if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runCmd([]string{"-results", path, "-kill-ns", "1767225610000000000", "-killed", "b1"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "detection time not measured") {
		t.Errorf("run without -detect-ns not marked invalid: %s", out.String())
	}
}

func TestSummarizeExpectFailures(t *testing.T) {
	good := []Run{{Run: 1, Failed: 5, DowntimeMS: 20}, {Run: 2, Failed: 3, DowntimeMS: 15}}
	if s := summarize(good, 3*time.Second, true); !s.OK || s.TotalFailed != 8 {
		t.Errorf("control with failures: ok=%v total=%d reasons=%v", s.OK, s.TotalFailed, s.Reasons)
	}
	zero := append(good, Run{Run: 3})
	s := summarize(zero, 3*time.Second, true)
	if s.OK || !strings.Contains(strings.Join(s.Reasons, " "), "run 3: control expected failures") {
		t.Errorf("control with a zero run passed: %v", s.Reasons)
	}
	// Without the flag, zero failures is the expected good outcome.
	if s := summarize(zero, 3*time.Second, false); !s.OK {
		t.Errorf("normal mode rejected zero failures: %v", s.Reasons)
	}
	// Detection median/max.
	det := []Run{{DetectionMS: 4}, {DetectionMS: 1}, {DetectionMS: 30}}
	if s := summarize(det, 3*time.Second, false); s.MedianDetectionMS != 4 || s.MaxDetectionMS != 30 {
		t.Errorf("detection median=%v max=%v", s.MedianDetectionMS, s.MaxDetectionMS)
	}
}

func TestWatch(t *testing.T) {
	var polls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		state := "UP"
		if polls.Add(1) >= 4 {
			state = "DOWN"
		}
		fmt.Fprintf(w, `[{"id":"b0","state":"UP"},{"id":"b1","state":%q}]`, state)
	}))
	defer srv.Close()
	at, err := watch(srv.URL, "b1", time.Millisecond, 5*time.Second, time.Now)
	if err != nil || at.IsZero() {
		t.Fatalf("watch = %v, %v", at, err)
	}
	if n := polls.Load(); n != 4 {
		t.Errorf("polled %d times, want 4 (stop at first DOWN)", n)
	}
	if _, err := watch(srv.URL, "nope", time.Millisecond, time.Second, time.Now); err == nil {
		t.Error("unknown backend: want error")
	}
	stuck := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"id":"b1","state":"SUSPECT"}]`)
	}))
	defer stuck.Close()
	if _, err := watch(stuck.URL, "b1", time.Millisecond, 50*time.Millisecond, time.Now); err == nil {
		t.Error("never DOWN: want timeout error")
	}
}

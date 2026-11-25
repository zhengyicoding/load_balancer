package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var base = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func at(sec float64) time.Time { return base.Add(time.Duration(sec * float64(time.Second))) }

func ok(sec float64, key, id string) Result {
	body, _ := json.Marshal(echo{ID: id, SessionKey: key})
	return Result{Timestamp: at(sec), Code: 200, Body: body}
}

func bad(sec float64) Result { return Result{Timestamp: at(sec), Code: 502} }

// The standard timeline: add at 5 s (listed 6.0, UP 7.5), remove at 17 s
// (gone 17.1), invalid at 24 s, restore at 30 s.
func timeline() (add, remove, invalid, restore Apply) {
	add = Apply{WriteNS: at(5).UnixNano(), AppearNS: at(6).UnixNano(), UpNS: at(7.5).UnixNano()}
	remove = Apply{WriteNS: at(17).UnixNano(), GoneNS: at(17.1).UnixNano()}
	invalid = Apply{WriteNS: at(24).UnixNano(), Unchanged: true, ErrorsBefore: 2, ErrorsAfter: 5}
	restore = Apply{WriteNS: at(30).UnixNano(), Unchanged: true}
	return
}

// keyTrace makes requests for key at the given seconds with the given owners.
func keyTrace(key string, owners map[float64]string) []Result {
	var rs []Result
	for s, id := range owners {
		rs = append(rs, ok(s, key, id))
	}
	return rs
}

func TestAnalyze(t *testing.T) {
	add, remove, invalid, restore := timeline()
	stay := func(key, id string) []Result {
		return keyTrace(key, map[float64]string{1: id, 4: id, 6: id, 10: id, 16: id, 17.05: id, 20: id, 26: id})
	}
	moves := func(key, from string) []Result {
		// In the adding window the key is still on its old owner, then b6
		// from 7.5 s until removal, then back.
		return keyTrace(key, map[float64]string{1: from, 4: from, 6: from, 8: "b6", 12: "b6", 16.9: "b6", 17.05: "b6", 18: from, 26: from})
	}
	tests := []struct {
		name    string
		results []Result
		check   func(t *testing.T, r Run)
	}{
		{"clean run", concat(stay("k1", "b1"), stay("k2", "b2"), moves("k3", "b3")), func(t *testing.T, r Run) {
			want := Run{Keys: 3, Moved: 1, MovedToNew: 1, PostKeys: 3}
			if r.Keys != want.Keys || r.Moved != want.Moved || r.MovedToNew != want.MovedToNew || r.Unnecessary != 0 || r.PostKeys != want.PostKeys || r.PostMismatch != 0 {
				t.Errorf("counts = %+v", r)
			}
			if len(r.Violations) != 0 || len(r.Invalid) != 0 || r.Failed != 0 {
				t.Errorf("violations=%v invalid=%v failed=%d", r.Violations, r.Invalid, r.Failed)
			}
			approx(t, "appear", r.AppearMS, 1000)
			approx(t, "up", r.UpMS, 2500)
			approx(t, "first request", r.FirstRequestMS, 3000)
			approx(t, "gone", r.GoneMS, 100)
			approx(t, "last request", r.LastRequestMS, 50)
			approx(t, "moved pct", r.MovedPct, 100.0/3)
			approx(t, "theory", r.TheoryPct, 100.0/6)
			if !r.InvalidHeld || r.InvalidErrors != 3 || !r.RestoreHeld {
				t.Errorf("invalid/restore = %v %v %v", r.InvalidHeld, r.InvalidErrors, r.RestoreHeld)
			}
		}},
		{"failures are bucketed by phase", concat(stay("k1", "b1"), []Result{bad(2), bad(6), bad(6.5), bad(10), bad(17.05), bad(25)}), func(t *testing.T, r Run) {
			want := map[string]int{phasePre: 1, phaseAdding: 2, phaseMid: 1, phaseRemoving: 1, phasePost: 1}
			for p, n := range want {
				if r.FailedByPhase[p] != n {
					t.Errorf("failed[%s] = %d, want %d", p, r.FailedByPhase[p], n)
				}
			}
			if r.Failed != 6 {
				t.Errorf("failed = %d", r.Failed)
			}
		}},
		{"unnecessary move", concat(stay("k1", "b1"), keyTrace("k2", map[float64]string{1: "b2", 10: "b4", 20: "b2"})), func(t *testing.T, r Run) {
			if r.Unnecessary != 1 || r.Moved != 1 || r.MovedToNew != 0 {
				t.Errorf("moved=%d to_new=%d unnecessary=%d", r.Moved, r.MovedToNew, r.Unnecessary)
			}
		}},
		{"key does not return after removal", concat(stay("k1", "b1"), keyTrace("k2", map[float64]string{1: "b2", 10: "b6", 20: "b3"})), func(t *testing.T, r Run) {
			if r.PostMismatch != 1 {
				t.Errorf("post mismatch = %d", r.PostMismatch)
			}
		}},
		{"two owners in a stable phase", concat(stay("k1", "b1"), keyTrace("k2", map[float64]string{1: "b2", 2: "b3"})), func(t *testing.T, r Run) {
			if len(r.Violations) != 1 || !strings.Contains(r.Violations[0], "phase pre") {
				t.Errorf("violations = %v", r.Violations)
			}
		}},
		{"unexpected backend in a transitional phase", concat(stay("k1", "b1"), keyTrace("k2", map[float64]string{1: "b2", 6: "b5", 10: "b2"})), func(t *testing.T, r Run) {
			if len(r.Violations) != 1 || !strings.Contains(r.Violations[0], "phase adding") {
				t.Errorf("violations = %v", r.Violations)
			}
		}},
		{"new backend never served", stay("k1", "b1"), func(t *testing.T, r Run) {
			if r.FirstRequestMS != -1 {
				t.Errorf("first request = %v, want -1", r.FirstRequestMS)
			}
		}},
		{"no requests is invalid", nil, func(t *testing.T, r Run) {
			if len(r.Invalid) == 0 {
				t.Error("want invalid")
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.check(t, analyze(tt.results, add, remove, invalid, restore, "b6", 5, 1))
		})
	}
}

func concat(rs ...[]Result) []Result {
	var out []Result
	for _, r := range rs {
		out = append(out, r...)
	}
	return out
}

func approx(t *testing.T, name string, got, want float64) {
	t.Helper()
	if d := got - want; d > 1e-6 || d < -1e-6 {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestStaticParseErrors(t *testing.T) {
	tests := []struct {
		name string
		text string
		want float64
	}{
		{"absent", "lb_requests_total{backend=\"b1\",code=\"200\"} 5\n", 0},
		{"one", "# HELP x\nlb_discovery_errors_total{provider=\"static\",reason=\"parse\"} 3\n", 3},
		{"ignores other reasons and providers", "lb_discovery_errors_total{provider=\"static\",reason=\"read\"} 7\n" +
			"lb_discovery_errors_total{provider=\"ec2\",reason=\"parse\"} 9\n" +
			"lb_discovery_errors_total{provider=\"static\",reason=\"parse\"} 2\n", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := staticParseErrors([]byte(tt.text))
			if err != nil || got != tt.want {
				t.Errorf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestAllUp(t *testing.T) {
	tests := []struct {
		name string
		bs   []backendStatus
		n    int
		want bool
	}{
		{"all up", []backendStatus{{"b1", "UP"}, {"b2", "UP"}}, 2, true},
		{"one recovering", []backendStatus{{"b1", "UP"}, {"b2", "RECOVERING"}}, 2, false},
		{"extra backend", []backendStatus{{"b1", "UP"}, {"b2", "UP"}}, 1, false},
		{"empty", nil, 0, true},
	}
	for _, tt := range tests {
		if got := allUp(tt.bs, tt.n); got != tt.want {
			t.Errorf("%s: allUp = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMedian(t *testing.T) {
	tests := []struct {
		xs   []float64
		want float64
	}{
		{nil, 0}, {[]float64{3}, 3}, {[]float64{3, 1, 2}, 2}, {[]float64{4, 1, 3, 2}, 2.5},
	}
	for _, tt := range tests {
		if got := median(tt.xs); got != tt.want {
			t.Errorf("median(%v) = %v, want %v", tt.xs, got, tt.want)
		}
	}
}

// TestReplaceNewInode: replace swaps in a new file (new inode), which is what
// a single-file bind mount would miss.
func TestReplaceNewInode(t *testing.T) {
	dir := t.TempDir()
	dst, src := filepath.Join(dir, "lb.yaml"), filepath.Join(dir, "src.yaml")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	inode := func() uint64 {
		fi, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Sys().(*syscall.Stat_t).Ino
	}
	before := inode()
	if err := replace(src, dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "new" {
		t.Errorf("content = %q", got)
	}
	if inode() == before {
		t.Error("replace kept the inode")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".lb-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestSummarize(t *testing.T) {
	good := Run{Run: 1, Requests: 100, AppearMS: 1200, UpMS: 2300, FirstRequestMS: 2310, GoneMS: 900, LastRequestMS: 880,
		Keys: 100, Moved: 17, MovedToNew: 17, PostKeys: 100, TheoryPct: 100.0 / 6,
		InvalidHeld: true, InvalidErrors: 3, RestoreHeld: true, FailedByPhase: map[string]int{}}
	tests := []struct {
		name     string
		mutate   func(r *Run)
		wantPass bool
		wantText string
	}{
		{"pass", func(*Run) {}, true, "PASS"},
		{"failed requests", func(r *Run) { r.Failed = 1; r.FailedByPhase[phaseMid] = 1 }, false, "1 failed requests"},
		{"slow appear", func(r *Run) { r.AppearMS = 3100 }, false, "appear 3100.0 ms > 3s"},
		{"unnecessary", func(r *Run) { r.Unnecessary = 2 }, false, "moved between old backends"},
		{"post mismatch", func(r *Run) { r.PostMismatch = 1 }, false, "did not return"},
		{"invalid not held", func(r *Run) { r.InvalidHeld = false }, false, "after the invalid write"},
		{"counter not bumped", func(r *Run) { r.InvalidErrors = 0 }, false, "parse-error counter"},
		{"restore changed", func(r *Run) { r.RestoreHeld = false }, false, "after restoring"},
		{"never served", func(r *Run) { r.FirstRequestMS = -1 }, false, "served no request"},
		{"violations", func(r *Run) { r.Violations = []string{"k: x"} }, false, "session violations"},
		{"invalid run", func(r *Run) { r.Invalid = []string{"no requests"} }, false, "invalid: no requests"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := good
			r.FailedByPhase = map[string]int{}
			tt.mutate(&r)
			var buf bytes.Buffer
			if got := summarize([]Run{r}, 3*time.Second, &buf); got != tt.wantPass {
				t.Errorf("pass = %v, want %v\n%s", got, tt.wantPass, buf.String())
			}
			if !strings.Contains(buf.String(), tt.wantText) {
				t.Errorf("output lacks %q:\n%s", tt.wantText, buf.String())
			}
		})
	}
}

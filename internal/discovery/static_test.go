package discovery

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
)

// fakeSink records every list it receives.
type fakeSink struct {
	mu   sync.Mutex
	got  [][]config.Backend
	fail error
}

func (f *fakeSink) SetMembership(_ context.Context, bs []config.Backend) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.got = append(f.got, append([]config.Backend(nil), bs...))
	return nil
}

func (f *fakeSink) lists() [][]config.Backend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]config.Backend(nil), f.got...)
}

// logBuf collects log lines.
type logBuf struct {
	mu    sync.Mutex
	lines []string
}

func (l *logBuf) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logBuf) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.lines
	l.lines = nil
	return out
}

const yamlAB = "backends:\n  - {id: a, addr: 'h:1'}\n  - {id: b, addr: 'h:2'}\n"
const yamlABC = "backends:\n  - {id: a, addr: 'h:1'}\n  - {id: b, addr: 'h:2'}\n  - {id: c, addr: 'h:3'}\n"

// writeAtomic replaces path with a new file (new inode), as editors and the
// bench script do.
func writeAtomic(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestStaticPoll(t *testing.T) {
	type action func(t *testing.T, path string)
	write := func(content string) action {
		return func(t *testing.T, path string) { writeAtomic(t, path, content) }
	}
	// inPlaceSameMtime rewrites the file in place and puts its old mtime back,
	// so an mtime-based watcher would miss the change.
	inPlaceSameMtime := func(content string) action {
		return func(t *testing.T, path string) {
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
	}
	touch := func(t *testing.T, path string) {
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(t *testing.T, path string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	nothing := func(*testing.T, string) {}

	type step struct {
		name    string
		do      action
		sent    []config.Backend // nil: nothing sent
		lastOK  float64
		errs    map[string]float64 // cumulative, by reason
		logHave string             // substring of some log line; "" = no log line
	}
	ab := bs("a", "h:1", "b", "h:2")
	abc := bs("a", "h:1", "b", "h:2", "c", "h:3")
	none := map[string]float64{}

	tests := []struct {
		name  string
		steps []step
	}{
		{"first poll sends current list", []step{
			{"initial", nothing, ab, 1, none, ""},
		}},
		{"unchanged content sends nothing", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"same", nothing, nil, 1, none, ""},
			{"touched mtime only", touch, nil, 1, none, ""},
			{"rewritten identical", write(yamlAB), nil, 1, none, ""},
		}},
		{"changes detected by content", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"atomic rename add", write(yamlABC), abc, 1, none, ""},
			{"in place, same mtime", inPlaceSameMtime(yamlAB), ab, 1, none, ""},
		}},
		{"invalid file keeps last good", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"bad yaml", write("backends: [{id: a, addr"), nil, 0, map[string]float64{metrics.ReasonParse: 1}, "keeping last good membership"},
			{"still bad: counted, not re-logged", nothing, nil, 0, map[string]float64{metrics.ReasonParse: 2}, ""},
			{"fixed", write(yamlABC), abc, 1, map[string]float64{metrics.ReasonParse: 2}, "valid again"},
		}},
		{"validation error keeps last good", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"empty backends", write("backends: []\n"), nil, 0, map[string]float64{metrics.ReasonParse: 1}, "at least one backend"},
			{"duplicate id", write("backends:\n  - {id: a, addr: 'h:1'}\n  - {id: a, addr: 'h:2'}\n"), nil, 0, map[string]float64{metrics.ReasonParse: 2}, "duplicate id"},
			{"unknown field", write("bogus: 1\n" + yamlAB), nil, 0, map[string]float64{metrics.ReasonParse: 3}, "bogus"},
			// Differs from the last (invalid) content, so it is resent; the checker
			// sees an unchanged list and stores nothing.
			{"back to the last good content", write(yamlAB), ab, 1, map[string]float64{metrics.ReasonParse: 3}, "valid again"},
		}},
		{"missing file is not zero backends", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"removed", remove, nil, 0, map[string]float64{metrics.ReasonRead: 1}, "keeping last good membership"},
			{"still missing", nothing, nil, 0, map[string]float64{metrics.ReasonRead: 2}, ""},
			{"restored unchanged", write(yamlAB), nil, 1, map[string]float64{metrics.ReasonRead: 2}, "valid again"},
		}},
		{"empty file", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"truncated", write(""), nil, 0, map[string]float64{metrics.ReasonParse: 1}, "at least one backend"},
		}},
		{"non-backend change applies backends and warns", []step{
			{"initial", nothing, ab, 1, none, ""},
			{"vnodes and health", write("routing: {vnodes: 10}\nhealth: {interval: 1s}\n" + yamlABC), abc, 1, none, "routing, health changed; only backends hot-reload"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "lb.yaml")
			writeAtomic(t, path, yamlAB)
			startup, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			reg := prometheus.NewRegistry()
			sink := &fakeSink{}
			s := NewStatic(path, startup, sink, metrics.New(reg))
			logs := &logBuf{}
			s.logf = logs.logf

			for _, st := range tt.steps {
				st.do(t, path)
				before := len(sink.lists())
				sent := s.poll(context.Background())
				lists := sink.lists()
				if sent != (st.sent != nil) || len(lists) != before+btoi(sent) {
					t.Fatalf("%s: sent=%v (lists %d->%d), want sent=%v", st.name, sent, before, len(lists), st.sent != nil)
				}
				if st.sent != nil && !reflect.DeepEqual(lists[len(lists)-1], st.sent) {
					t.Errorf("%s: sent %v, want %v", st.name, lists[len(lists)-1], st.sent)
				}
				if got := metricstest.Value(t, reg, "lb_discovery_last_ok", "provider", "static"); got != st.lastOK {
					t.Errorf("%s: last_ok = %v, want %v", st.name, got, st.lastOK)
				}
				for reason, want := range st.errs {
					if got := metricstest.Value(t, reg, "lb_discovery_errors_total", "provider", "static", "reason", reason); got != want {
						t.Errorf("%s: errors{%s} = %v, want %v", st.name, reason, got, want)
					}
				}
				var total float64
				for _, v := range st.errs {
					total += v
				}
				if got := metricstest.Sum(t, reg, "lb_discovery_errors_total"); got != total {
					t.Errorf("%s: errors total = %v, want %v", st.name, got, total)
				}
				lines := logs.take()
				if st.logHave == "" && len(lines) > 0 {
					t.Errorf("%s: unexpected log %q", st.name, lines)
				}
				if st.logHave != "" && !strings.Contains(strings.Join(lines, "\n"), st.logHave) {
					t.Errorf("%s: log %q lacks %q", st.name, lines, st.logHave)
				}
			}
		})
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestStaticRun: the Run loop picks up a change written after it started.
func TestStaticRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lb.yaml")
	writeAtomic(t, path, yamlAB)
	startup, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	startup.Discovery.Interval = 5 * time.Millisecond
	sink := &fakeSink{}
	s := NewStatic(path, startup, sink, metrics.New(prometheus.NewRegistry()))
	s.logf = func(string, ...any) {}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	waitLists := func(n int) [][]config.Backend {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if l := sink.lists(); len(l) >= n {
				return l
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %d lists", n)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitLists(1)
	writeAtomic(t, path, yamlABC)
	l := waitLists(2)
	if !reflect.DeepEqual(l[1], bs("a", "h:1", "b", "h:2", "c", "h:3")) {
		t.Errorf("second list = %v", l[1])
	}
}

// TestStaticSinkErrorResends: if the sink refuses (shutdown), the content is
// not marked as seen, so it would be sent again.
func TestStaticSinkErrorResends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lb.yaml")
	writeAtomic(t, path, yamlAB)
	startup, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sink := &fakeSink{fail: context.Canceled}
	s := NewStatic(path, startup, sink, metrics.New(prometheus.NewRegistry()))
	s.logf = func(string, ...any) {}
	if s.poll(context.Background()) {
		t.Fatal("poll reported sent with a failing sink")
	}
	sink.fail = nil
	if !s.poll(context.Background()) {
		t.Fatal("content was not resent after the sink recovered")
	}
}

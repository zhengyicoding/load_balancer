package discovery

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
	"github.com/zhengyicoding/load_balancer/internal/metrics/metricstest"
)

// page is one mocked DescribeInstances response, or an error.
type page struct {
	instances []types.Instance
	err       error
	block     bool // wait for ctx to be done, then return its error
}

// mockEC2 serves pages in order: the request with NextToken "" gets page 0,
// and page i's response carries NextToken "t<i+1>" if another page follows.
type mockEC2 struct {
	mu     sync.Mutex
	pages  []page
	inputs []*ec2.DescribeInstancesInput
}

func (m *mockEC2) DescribeInstances(ctx context.Context, in *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
	m.mu.Lock()
	m.inputs = append(m.inputs, in)
	m.mu.Unlock()
	i := 0
	if tok := aws.ToString(in.NextToken); tok != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(tok, "t"))
		if err != nil || n <= 0 || n >= len(m.pages) {
			return nil, errors.New("bad token " + tok)
		}
		i = n
	}
	p := m.pages[i]
	if p.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if p.err != nil {
		return nil, p.err
	}
	out := &ec2.DescribeInstancesOutput{}
	// Spread instances over two reservations to exercise the nested loop.
	half := len(p.instances) / 2
	out.Reservations = []types.Reservation{{Instances: p.instances[:half]}, {Instances: p.instances[half:]}}
	if i+1 < len(m.pages) {
		out.NextToken = aws.String("t" + itoa(i+1))
	}
	return out, nil
}

func itoa(i int) string { return strconv.Itoa(i) }

func inst(id, ip string, state types.InstanceStateName) types.Instance {
	i := types.Instance{State: &types.InstanceState{Name: state}}
	if id != "" {
		i.InstanceId = aws.String(id)
	}
	if ip != "" {
		i.PrivateIpAddress = aws.String(ip)
	}
	return i
}

func running(id, ip string) types.Instance { return inst(id, ip, types.InstanceStateNameRunning) }

func newTestEC2(api DescribeInstancesAPI, sink Sink, reg *prometheus.Registry, logs *logBuf) *EC2 {
	e := NewEC2(api, config.Discovery{
		Provider: config.ProviderEC2,
		Interval: 10 * time.Second,
		EC2:      config.EC2{Region: "us-east-1", Pool: "main", Port: 9000, Timeout: 50 * time.Millisecond},
	}, sink, metrics.New(reg))
	e.logf = logs.logf
	return e
}

func TestEC2Poll(t *testing.T) {
	apiErr := errors.New("UnauthorizedOperation")
	tests := []struct {
		name     string
		pages    []page
		want     []config.Backend // nil: nothing sent
		reason   string           // error reason counted, "" for none
		logHave  string
		maxCalls int
	}{
		{"single page", []page{{instances: []types.Instance{running("i-b", "10.0.0.2"), running("i-a", "10.0.0.1")}}},
			bs("i-a", "10.0.0.1:9000", "i-b", "10.0.0.2:9000"), "", "", 1},
		{"three pages joined and sorted", []page{
			{instances: []types.Instance{running("i-c", "10.0.0.3"), running("i-a", "10.0.0.1")}},
			{instances: []types.Instance{running("i-e", "10.0.0.5")}},
			{instances: []types.Instance{running("i-b", "10.0.0.2"), running("i-d", "10.0.0.4")}},
		}, bs("i-a", "10.0.0.1:9000", "i-b", "10.0.0.2:9000", "i-c", "10.0.0.3:9000", "i-d", "10.0.0.4:9000", "i-e", "10.0.0.5:9000"), "", "", 3},
		{"empty middle page", []page{
			{instances: []types.Instance{running("i-a", "10.0.0.1")}},
			{},
			{instances: []types.Instance{running("i-b", "10.0.0.2")}},
		}, bs("i-a", "10.0.0.1:9000", "i-b", "10.0.0.2:9000"), "", "", 3},
		{"no private ip skipped", []page{{instances: []types.Instance{running("i-a", "10.0.0.1"), running("i-b", "")}}},
			bs("i-a", "10.0.0.1:9000"), "", "skipped 1 running instance", 1},
		{"non-running skipped", []page{{instances: []types.Instance{
			running("i-a", "10.0.0.1"),
			inst("i-b", "10.0.0.2", types.InstanceStateNamePending),
			inst("i-c", "10.0.0.3", types.InstanceStateNameStopping),
			{InstanceId: aws.String("i-d"), PrivateIpAddress: aws.String("10.0.0.4")}, // no state
		}}}, bs("i-a", "10.0.0.1:9000"), "", "", 1},
		{"api error on first page", []page{{err: apiErr}}, nil, metrics.ReasonAPI, "DescribeInstances failed", 1},
		{"api error on a later page", []page{
			{instances: []types.Instance{running("i-a", "10.0.0.1")}},
			{err: apiErr},
		}, nil, metrics.ReasonAPI, "UnauthorizedOperation", 2},
		{"timeout", []page{{block: true}}, nil, metrics.ReasonAPI, "deadline exceeded", 1},
		{"empty result", []page{{}}, nil, metrics.ReasonEmpty, "WARNING: discovery: ec2: lb-pool=main matched no running instances", 1},
		{"only unusable instances is empty", []page{{instances: []types.Instance{running("i-a", ""), inst("i-b", "10.0.0.2", types.InstanceStateNameStopped)}}},
			nil, metrics.ReasonEmpty, "WARNING", 1},
		{"duplicate addr rejected", []page{{instances: []types.Instance{running("i-a", "10.0.0.1"), running("i-b", "10.0.0.1")}}},
			nil, metrics.ReasonAPI, "share addr", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &mockEC2{pages: tt.pages}
			sink := &fakeSink{}
			reg := prometheus.NewRegistry()
			logs := &logBuf{}
			e := newTestEC2(api, sink, reg, logs)

			start := time.Now()
			sent := e.poll(context.Background())
			if el := time.Since(start); el > time.Second {
				t.Errorf("poll took %v; timeout not applied", el)
			}
			lists := sink.lists()
			if sent != (tt.want != nil) || len(lists) != btoi(sent) {
				t.Fatalf("sent=%v lists=%d, want sent=%v", sent, len(lists), tt.want != nil)
			}
			if tt.want != nil && !reflect.DeepEqual(lists[0], tt.want) {
				t.Errorf("sent %v, want %v", lists[0], tt.want)
			}
			if len(api.inputs) != tt.maxCalls {
				t.Errorf("DescribeInstances calls = %d, want %d", len(api.inputs), tt.maxCalls)
			}
			// Every call carries the pool and state filters.
			for i, in := range api.inputs {
				got := map[string][]string{}
				for _, f := range in.Filters {
					got[aws.ToString(f.Name)] = f.Values
				}
				want := map[string][]string{"tag:lb-pool": {"main"}, "instance-state-name": {"running"}}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("call %d filters = %v, want %v", i, got, want)
				}
				if wantTok := map[bool]string{true: "", false: "t" + itoa(i)}[i == 0]; aws.ToString(in.NextToken) != wantTok {
					t.Errorf("call %d NextToken = %q, want %q", i, aws.ToString(in.NextToken), wantTok)
				}
			}
			lastOK := 1.0
			if tt.reason != "" {
				lastOK = 0
				if got := metricstest.Value(t, reg, "lb_discovery_errors_total", "provider", "ec2", "reason", tt.reason); got != 1 {
					t.Errorf("errors{%s} = %v, want 1", tt.reason, got)
				}
			}
			if got := metricstest.Sum(t, reg, "lb_discovery_errors_total"); got != float64(btoi(tt.reason != "")) {
				t.Errorf("errors total = %v", got)
			}
			if got := metricstest.Value(t, reg, "lb_discovery_last_ok", "provider", "ec2"); got != lastOK {
				t.Errorf("last_ok = %v, want %v", got, lastOK)
			}
			lines := strings.Join(logs.take(), "\n")
			if tt.logHave == "" && lines != "" {
				t.Errorf("unexpected log %q", lines)
			}
			if !strings.Contains(lines, tt.logHave) {
				t.Errorf("log %q lacks %q", lines, tt.logHave)
			}
		})
	}
}

// TestEC2KeepsLastGood: after a good sweep, errors and empty results send
// nothing (the checker keeps the last good list), and every empty result is
// logged as a warning.
func TestEC2KeepsLastGood(t *testing.T) {
	good := page{instances: []types.Instance{running("i-a", "10.0.0.1"), running("i-b", "10.0.0.2")}}
	api := &mockEC2{pages: []page{good}}
	sink := &fakeSink{}
	reg := prometheus.NewRegistry()
	logs := &logBuf{}
	e := newTestEC2(api, sink, reg, logs)

	steps := []struct {
		name  string
		page  page
		sent  bool
		warns int
	}{
		{"good", good, true, 0},
		{"empty", page{}, false, 1},
		{"empty again", page{}, false, 1},
		{"api error", page{err: errors.New("Throttling")}, false, 1},
		{"timeout", page{block: true}, false, 1},
		{"good again", good, true, 0},
	}
	for _, st := range steps {
		api.pages = []page{st.page}
		if got := e.poll(context.Background()); got != st.sent {
			t.Errorf("%s: sent = %v, want %v", st.name, got, st.sent)
		}
		warns := 0
		for _, l := range logs.take() {
			if strings.HasPrefix(l, "WARNING:") {
				warns++
			}
		}
		if warns != st.warns {
			t.Errorf("%s: %d warnings, want %d", st.name, warns, st.warns)
		}
	}
	if n := len(sink.lists()); n != 2 {
		t.Errorf("lists sent = %d, want 2 (only the good sweeps)", n)
	}
	for reason, want := range map[string]float64{metrics.ReasonEmpty: 2, metrics.ReasonAPI: 2} {
		if got := metricstest.Value(t, reg, "lb_discovery_errors_total", "provider", "ec2", "reason", reason); got != want {
			t.Errorf("errors{%s} = %v, want %v", reason, got, want)
		}
	}
}

// TestEC2ShutdownIsNotAnError: cancelling the parent context mid-sweep is not
// counted or logged as an API failure.
func TestEC2ShutdownIsNotAnError(t *testing.T) {
	api := &mockEC2{pages: []page{{block: true}}}
	reg := prometheus.NewRegistry()
	logs := &logBuf{}
	e := newTestEC2(api, &fakeSink{}, reg, logs)
	e.timeout = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if e.poll(ctx) {
		t.Fatal("sent during shutdown")
	}
	if got := metricstest.Sum(t, reg, "lb_discovery_errors_total"); got != 0 {
		t.Errorf("errors = %v, want 0", got)
	}
	if l := logs.take(); len(l) != 0 {
		t.Errorf("logged %q", l)
	}
}

// The real client must satisfy the interface the provider uses.
var _ DescribeInstancesAPI = (*ec2.Client)(nil)

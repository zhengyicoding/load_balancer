package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestParsePolls(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		want     []Poll
		wantErrs int
		wantErr  bool
	}{
		{
			name: "ok and error lines",
			in: "1000\t[{\"id\":\"i-a\",\"state\":\"UP\"}]\n" +
				"2000\tERR connection refused\n" +
				"\n" +
				"3000\t[]\n",
			want: []Poll{
				{T: 1000, States: map[string]string{"i-a": "UP"}},
				{T: 3000, States: map[string]string{}},
			},
			wantErrs: 1,
		},
		{name: "no tab", in: "1000 []\n", wantErr: true},
		{name: "bad time", in: "x\t[]\n", wantErr: true},
		{name: "bad json", in: "1000\t[{\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, errs, err := parsePolls(strings.NewReader(tt.in))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if errs != tt.wantErrs || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v (%d errs), want %+v (%d errs)", got, errs, tt.want, tt.wantErrs)
			}
		})
	}
}

// replacementPolls: victim i-b fails, is removed, i-c joins and comes UP.
func replacementPolls() []Poll {
	p := func(t int64, kv ...string) Poll {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return Poll{T: t, States: m}
	}
	return []Poll{
		p(900, "i-a", "UP", "i-b", "UP"),
		p(1000, "i-a", "UP", "i-b", "UP"),
		p(2000, "i-a", "UP", "i-b", "SUSPECT"),
		p(3000, "i-a", "UP", "i-b", "DOWN"),
		p(9000, "i-a", "UP"),
		p(60000, "i-a", "UP", "i-c", "RECOVERING"),
		p(200000, "i-a", "UP", "i-c", "UP"),
	}
}

func TestEvents(t *testing.T) {
	want := []Event{
		{T: 2000, ID: "i-b", From: "UP", To: "SUSPECT"},
		{T: 3000, ID: "i-b", From: "SUSPECT", To: "DOWN"},
		{T: 9000, ID: "i-b", From: "DOWN", To: ""},
		{T: 60000, ID: "i-c", From: "", To: "RECOVERING"},
		{T: 200000, ID: "i-c", From: "RECOVERING", To: "UP"},
	}
	if got := events(replacementPolls()); !reflect.DeepEqual(got, want) {
		t.Errorf("events = %+v\nwant %+v", got, want)
	}
}

func TestSummarize(t *testing.T) {
	tests := []struct {
		name   string
		polls  []Poll
		victim string
		t0     int64
		want   Summary
	}{
		{
			name: "full replacement", polls: replacementPolls(), victim: "i-b", t0: 1000,
			want: Summary{VictimNotRoutable: 2000, VictimRemoved: 8000, Replacements: []string{"i-c"}, ReplacementSeen: 59000, ReplacementUP: 199000},
		},
		{
			name: "polls before t0 ignored", polls: replacementPolls(), victim: "i-b", t0: 2500,
			want: Summary{VictimNotRoutable: 500, VictimRemoved: 6500, Replacements: []string{"i-c"}, ReplacementSeen: 57500, ReplacementUP: 197500},
		},
		{
			name: "nothing observed", polls: replacementPolls()[:2], victim: "i-b", t0: 1000,
			want: Summary{VictimNotRoutable: -1, VictimRemoved: -1, ReplacementSeen: -1, ReplacementUP: -1},
		},
		{
			name: "no polls", victim: "i-b", t0: 1,
			want: Summary{VictimNotRoutable: -1, VictimRemoved: -1, ReplacementSeen: -1, ReplacementUP: -1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := summarize(tt.polls, tt.victim, tt.t0); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("summarize = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestReqDiff(t *testing.T) {
	tests := []struct {
		name   string
		before string
		after  string
		want   ReqDiff
	}{
		{
			name: "new series and unchanged ones",
			before: `# HELP lb_requests_total x
lb_requests_total{backend="i-a",code="200"} 10
lb_requests_total{backend="none",code="503"} 2
lb_routing_decision_seconds_count 12
go_goroutines 7
`,
			after: `lb_requests_total{backend="i-a",code="200"} 25
lb_requests_total{backend="i-b",code="200"} 4
lb_requests_total{backend="i-a",code="404"} 3
lb_requests_total{backend="none",code="503"} 2
lb_routing_decision_seconds_count 34
`,
			want: ReqDiff{
				Handled: 22, HasHandled: true, Total: 22,
				ByCode:    map[string]float64{"200": 19, "404": 3},
				ByBackend: map[string]float64{"i-a": 18, "i-b": 4},
				Forgotten: map[string]float64{},
			},
		},
		{
			// The M9 replace run: the victim's series was deleted when
			// discovery removed it; its before value must not be subtracted.
			name: "removed backend is forgotten, not subtracted",
			before: `lb_requests_total{backend="victim",code="200"} 34
lb_requests_total{backend="victim",code="502"} 0
lb_requests_total{backend="i-a",code="200"} 26
lb_routing_decision_seconds_count 60
`,
			after: `lb_requests_total{backend="i-a",code="200"} 379
lb_requests_total{backend="repl",code="200"} 6
lb_routing_decision_seconds_count 425
`,
			want: ReqDiff{
				Handled: 365, HasHandled: true, Total: 359,
				ByCode:    map[string]float64{"200": 359},
				ByBackend: map[string]float64{"i-a": 353, "repl": 6},
				Forgotten: map[string]float64{"victim": 34},
			},
		},
		{
			name:   "no routing histogram",
			before: `lb_requests_total{backend="i-a",code="200"} 1` + "\n",
			after:  `lb_requests_total{backend="i-a",code="200"} 2` + "\n",
			want: ReqDiff{
				Total:     1,
				ByCode:    map[string]float64{"200": 1},
				ByBackend: map[string]float64{"i-a": 1},
				Forgotten: map[string]float64{},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := parseExposition(strings.NewReader(tt.before))
			if err != nil {
				t.Fatal(err)
			}
			a, err := parseExposition(strings.NewReader(tt.after))
			if err != nil {
				t.Fatal(err)
			}
			if got := reqDiff(b, a); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("reqDiff = %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestParseExpositionErrors(t *testing.T) {
	tests := []struct{ name, in string }{
		{"bad label", `x{a=b} 1`},
		{"no value", `x{a="b"}`},
		{"bad value", `x 1z`},
		{"unclosed", `x}{ 1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := parseExposition(strings.NewReader(tt.in)); err == nil {
				t.Errorf("parseExposition(%q) = nil error", tt.in)
			}
		})
	}
}

func TestRSSRow(t *testing.T) {
	const mib = 1 << 20
	ss, err := parseExposition(strings.NewReader(`process_resident_memory_bytes 400e6
go_memstats_sys_bytes 900e6
go_memstats_heap_released_bytes 850e6
go_goroutines 20
lb_requests_total{backend="i-a",code="200"} 5
`))
	if err != nil {
		t.Fatal(err)
	}
	r := rssRow(1, "idle", ss)
	if r.Retained != 50e6 || r.Excess != 350e6 {
		t.Errorf("retained=%v excess=%v, want 50e6 350e6", r.Retained/mib, r.Excess/mib)
	}
	if _, ok := r.Values["lb_requests_total"]; ok {
		t.Error("labelled series must not be in Values")
	}
	if r.Phase != "idle" || r.Values["go_goroutines"] != 20 {
		t.Errorf("row = %+v", r)
	}
}

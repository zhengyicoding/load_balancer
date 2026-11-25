package discovery

import (
	"reflect"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
)

func bs(pairs ...string) []config.Backend {
	out := make([]config.Backend, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, config.Backend{ID: pairs[i], Addr: pairs[i+1]})
	}
	return out
}

func TestDiff(t *testing.T) {
	tests := []struct {
		name     string
		cur, des []config.Backend
		want     Changes
		empty    bool
	}{
		{"no-op", bs("a", "h:1", "b", "h:2"), bs("a", "h:1", "b", "h:2"), Changes{}, true},
		{"reorder is a no-op", bs("a", "h:1", "b", "h:2"), bs("b", "h:2", "a", "h:1"), Changes{}, true},
		{"both empty", nil, nil, Changes{}, true},
		{"add", bs("a", "h:1"), bs("a", "h:1", "c", "h:3"), Changes{Added: []string{"c"}}, false},
		{"add to empty", nil, bs("b", "h:2", "a", "h:1"), Changes{Added: []string{"a", "b"}}, false},
		{"remove", bs("a", "h:1", "b", "h:2"), bs("a", "h:1"), Changes{Removed: []string{"b"}}, false},
		{"remove all", bs("a", "h:1"), nil, Changes{Removed: []string{"a"}}, false},
		{"addr change", bs("a", "h:1", "b", "h:2"), bs("a", "h:1", "b", "h:9"), Changes{Changed: []string{"b"}}, false},
		{"mixed, sorted", bs("a", "h:1", "b", "h:2", "c", "h:3"), bs("e", "h:5", "c", "h:30", "d", "h:4", "a", "h:1"),
			Changes{Added: []string{"d", "e"}, Removed: []string{"b"}, Changed: []string{"c"}}, false},
		{"swap addrs between ids", bs("a", "h:1", "b", "h:2"), bs("a", "h:2", "b", "h:1"), Changes{Changed: []string{"a", "b"}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Diff(tt.cur, tt.des)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Diff = %+v, want %+v", got, tt.want)
			}
			if got.Empty() != tt.empty {
				t.Errorf("Empty() = %v, want %v", got.Empty(), tt.empty)
			}
		})
	}
}

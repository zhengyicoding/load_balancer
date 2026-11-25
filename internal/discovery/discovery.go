// Package discovery provides the backend-membership providers: a static YAML
// file that is hot-reloaded and an AWS EC2 tag query (SPEC.md §4.4).
//
// Providers only produce desired membership lists and hand them to a Sink,
// which in the LB is health.Checker. They never build or store snapshots: the
// checker is the single writer of pool snapshots, so membership and health
// changes are serialized on one goroutine. A provider that cannot get a
// trustworthy list (read, parse, or API error; an empty EC2 result) sends
// nothing, so the last good membership stays in effect.
package discovery

import (
	"context"
	"sort"

	"github.com/zhengyicoding/load_balancer/internal/config"
)

// Sink receives desired membership lists. SetMembership blocks until the list
// is accepted or ctx is done; the receiver diffs it against the current set,
// so sending an unchanged list is a no-op.
type Sink interface {
	SetMembership(ctx context.Context, backends []config.Backend) error
}

// Changes is the difference between two membership lists, by backend ID.
// Each slice is sorted.
type Changes struct {
	Added   []string // in desired only
	Removed []string // in current only
	Changed []string // in both, with a different addr
}

// Empty reports whether the two lists had the same IDs with the same addrs.
func (c Changes) Empty() bool {
	return len(c.Added) == 0 && len(c.Removed) == 0 && len(c.Changed) == 0
}

// Diff compares the current and desired membership by ID. Order is ignored.
// An ID present in both with a different addr is Changed: the health checker
// treats it as a new backend (fresh RECOVERING state and prober) because what
// it knew about the old address says nothing about the new one.
func Diff(current, desired []config.Backend) Changes {
	cur := make(map[string]string, len(current))
	for _, b := range current {
		cur[b.ID] = b.Addr
	}
	var ch Changes
	seen := make(map[string]struct{}, len(desired))
	for _, b := range desired {
		seen[b.ID] = struct{}{}
		addr, ok := cur[b.ID]
		switch {
		case !ok:
			ch.Added = append(ch.Added, b.ID)
		case addr != b.Addr:
			ch.Changed = append(ch.Changed, b.ID)
		}
	}
	for _, b := range current {
		if _, ok := seen[b.ID]; !ok {
			ch.Removed = append(ch.Removed, b.ID)
		}
	}
	sort.Strings(ch.Added)
	sort.Strings(ch.Removed)
	sort.Strings(ch.Changed)
	return ch
}

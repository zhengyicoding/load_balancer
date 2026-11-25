package discovery

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
)

// Static hot-reloads the backends list of the LB's own config file.
//
// Every Interval it reads the whole file and hashes it. Changes are detected
// by content, never by mtime: mtime can have one-second granularity, can be
// preserved by copy tools, and does not change when a file is replaced by one
// with an older mtime. The file is small, so reading it every poll is cheap.
//
// A file that cannot be read, parsed, or validated never changes membership:
// the last good list stays in effect and the failure is logged and counted.
// In particular a missing or truncated file is never read as zero backends
// (config validation also rejects an empty backends list).
//
// Only backends hot-reload. If any other field differs from the config the
// LB started with, Static logs that a restart is needed and still applies
// the backends.
type Static struct {
	path     string
	interval time.Duration
	startup  *config.Config
	sink     Sink
	m        *metrics.Metrics

	now  func() time.Time
	logf func(format string, args ...any)

	// poll state, one goroutine only
	hash    [sha256.Size]byte
	hashOK  bool // the content with hash was valid
	seen    bool // hash is set
	lastErr string
}

// NewStatic returns a provider for the config file at path, which the LB
// loaded at startup as startup.
func NewStatic(path string, startup *config.Config, sink Sink, m *metrics.Metrics) *Static {
	return &Static{
		path:     path,
		interval: startup.Discovery.Interval,
		startup:  startup,
		sink:     sink,
		m:        m,
		now:      time.Now,
		logf:     log.Printf,
	}
}

// Run polls until ctx is cancelled. The first poll is immediate; it sends
// the current list, which the checker sees as a no-op unless the file changed
// since startup.
func (s *Static) Run(ctx context.Context) {
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		s.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// poll reads the file once. It reports whether a membership list was sent.
func (s *Static) poll(ctx context.Context) bool {
	data, err := os.ReadFile(s.path)
	if err != nil {
		s.fail(metrics.ReasonRead, fmt.Errorf("read %s: %w", s.path, err))
		return false
	}
	h := sha256.Sum256(data)
	if s.seen && h == s.hash {
		// Same content as last time: nothing to send. Restore the gauge if a
		// read error interrupted a valid file.
		if s.hashOK {
			s.ok()
		} else {
			s.m.DiscoveryError(config.ProviderStatic, metrics.ReasonParse)
		}
		return false
	}
	s.hash, s.seen = h, true

	cfg, err := config.Parse(data)
	if err != nil {
		s.hashOK = false
		s.fail(metrics.ReasonParse, fmt.Errorf("%s: %w", s.path, err))
		return false
	}
	s.hashOK = true
	if fields := s.startup.RestartFields(cfg); len(fields) > 0 {
		s.logf("discovery: static: %s: %s changed; only backends hot-reload, restart the LB to apply the rest",
			s.path, strings.Join(fields, ", "))
	}
	if err := s.sink.SetMembership(ctx, cfg.Backends); err != nil {
		// Shutting down. Forget the hash so a later poll would resend.
		s.seen = false
		return false
	}
	s.ok()
	return true
}

func (s *Static) ok() {
	if s.lastErr != "" {
		s.logf("discovery: static: %s is valid again", s.path)
		s.lastErr = ""
	}
	s.m.DiscoveryOK(config.ProviderStatic, s.now())
}

// fail counts every rejected poll but logs only when the error changes, so a
// file left broken does not log every interval.
func (s *Static) fail(reason string, err error) {
	s.m.DiscoveryError(config.ProviderStatic, reason)
	if msg := err.Error(); msg != s.lastErr {
		s.logf("discovery: static: keeping last good membership: %v", err)
		s.lastErr = msg
	}
}

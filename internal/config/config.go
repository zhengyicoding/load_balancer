// Package config loads and validates the YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// Backend is one statically configured upstream.
type Backend struct {
	ID   string `yaml:"id"`
	Addr string `yaml:"addr"` // host:port, no scheme
}

// Proxy holds the tunables for the reverse proxy and its transport.
type Proxy struct {
	DialTimeout           time.Duration `yaml:"dial_timeout"`
	ResponseHeaderTimeout time.Duration `yaml:"response_header_timeout"`
	MaxIdleConnsPerHost   int           `yaml:"max_idle_conns_per_host"`
	ShutdownTimeout       time.Duration `yaml:"shutdown_timeout"`
}

// Selector names accepted in routing.selector.
const (
	SelectorHashRing   = "hashring"
	SelectorRoundRobin = "roundrobin"
)

// Routing chooses how a backend is picked for each request.
type Routing struct {
	Selector string `yaml:"selector"` // hashring (default) | roundrobin
	VNodes   int    `yaml:"vnodes"`   // virtual nodes per backend on the hash ring
}

// Session controls session-key handling.
type Session struct {
	// SetCookie makes the LB issue an LB_SESSION cookie to requests that have
	// neither the cookie nor an X-Session-ID header. When false, such requests
	// are routed by client IP instead.
	SetCookie bool `yaml:"set_cookie"`
}

// Config is the top-level LB configuration.
type Config struct {
	Listen        string    `yaml:"listen"`
	MetricsListen string    `yaml:"metrics_listen"` // Prometheus /metrics listener
	Debug         bool      `yaml:"debug"`          // enables the X-Backend-ID response header
	Proxy         Proxy     `yaml:"proxy"`
	Routing       Routing   `yaml:"routing"`
	Session       Session   `yaml:"session"`
	Backends      []Backend `yaml:"backends"`
}

// Minimum idle connections per host required by SPEC.md §4.1.
const minMaxIdleConnsPerHost = 100

// Bounds for routing.vnodes.
const (
	DefaultVNodes = 150
	maxVNodes     = 10000
)

// Default returns a Config with defaults applied and no backends.
func Default() Config {
	return Config{
		Listen:        ":8080",
		MetricsListen: ":9100",
		Proxy: Proxy{
			DialTimeout:           500 * time.Millisecond,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConnsPerHost:   100,
			ShutdownTimeout:       10 * time.Second,
		},
		Routing: Routing{Selector: SelectorHashRing, VNodes: DefaultVNodes},
		Session: Session{SetCookie: true},
	}
}

// Load reads, decodes (strictly), applies defaults to, and validates the file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return Parse(data)
}

// Parse decodes and validates YAML config bytes. Unknown fields are errors.
func Parse(data []byte) (*Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate reports every problem it finds, joined into one error.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		add("listen %q: %v", c.Listen, err)
	}
	if _, _, err := net.SplitHostPort(c.MetricsListen); err != nil {
		add("metrics_listen %q: %v", c.MetricsListen, err)
	} else if c.MetricsListen == c.Listen {
		add("metrics_listen must differ from listen (%q)", c.Listen)
	}
	if c.Proxy.DialTimeout <= 0 {
		add("proxy.dial_timeout must be > 0")
	}
	if c.Proxy.ResponseHeaderTimeout <= 0 {
		add("proxy.response_header_timeout must be > 0")
	}
	if c.Proxy.ShutdownTimeout <= 0 {
		add("proxy.shutdown_timeout must be > 0")
	}
	if c.Proxy.MaxIdleConnsPerHost < minMaxIdleConnsPerHost {
		add("proxy.max_idle_conns_per_host must be >= %d", minMaxIdleConnsPerHost)
	}
	switch c.Routing.Selector {
	case SelectorHashRing, SelectorRoundRobin:
	default:
		add("routing.selector %q: must be %q or %q", c.Routing.Selector, SelectorHashRing, SelectorRoundRobin)
	}
	if c.Routing.VNodes < 1 || c.Routing.VNodes > maxVNodes {
		add("routing.vnodes must be 1-%d, got %d", maxVNodes, c.Routing.VNodes)
	}

	if len(c.Backends) == 0 {
		add("backends: at least one backend is required")
	}
	ids := make(map[string]struct{}, len(c.Backends))
	addrs := make(map[string]struct{}, len(c.Backends))
	for i, b := range c.Backends {
		if b.ID == "" {
			add("backends[%d]: id is required", i)
		} else if _, dup := ids[b.ID]; dup {
			add("backends[%d]: duplicate id %q", i, b.ID)
		}
		ids[b.ID] = struct{}{}

		if err := validateAddr(b.Addr); err != nil {
			add("backends[%d] addr %q: %v", i, b.Addr, err)
		} else if _, dup := addrs[b.Addr]; dup {
			add("backends[%d]: duplicate addr %q", i, b.Addr)
		}
		addrs[b.Addr] = struct{}{}
	}
	return errors.Join(errs...)
}

func validateAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" {
		return errors.New("host is required")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return errors.New("port must be 1-65535")
	}
	return nil
}

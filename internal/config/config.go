// Package config loads and validates the YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"reflect"
	"strconv"
	"strings"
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

// Health configures active /healthz probes. The state-machine thresholds
// (2 failed probes → DOWN, 3 good probes → UP, 3 passive failures in 5 s →
// DOWN) are fixed by SPEC.md §4.3 and live in package health.
type Health struct {
	Interval time.Duration `yaml:"interval"` // base time between probes of one backend
	Timeout  time.Duration `yaml:"timeout"`  // per-probe timeout, < Interval
	Jitter   float64       `yaml:"jitter"`   // each wait is Interval × (1 ± Jitter), 0 ≤ Jitter < 1
	Path     string        `yaml:"path"`     // probe path, starts with /
	// PanicThreshold (M8.5): when fewer than this share of the admitted
	// backends (those that have been UP since they were added) are routable,
	// the LB routes by the ring over every admitted backend, ignoring
	// health, as Envoy's panic threshold does. 0 disables panic mode.
	PanicThreshold float64 `yaml:"panic_threshold"`
}

// Retry controls the single retry on dial-phase errors.
type Retry struct {
	Enabled bool     `yaml:"enabled"`
	Methods []string `yaml:"methods"` // methods that may be retried; upper case
}

// Discovery provider names accepted in discovery.provider.
const (
	ProviderStatic = "static"
	ProviderEC2    = "ec2"
)

// Default discovery poll intervals (SPEC.md §4.4).
const (
	DefaultStaticInterval = 2 * time.Second
	DefaultEC2Interval    = 10 * time.Second
	DefaultEC2Timeout     = 5 * time.Second
)

// EC2 configures the EC2 tag provider.
type EC2 struct {
	Region  string        `yaml:"region"`
	Pool    string        `yaml:"pool"`    // matches instances tagged lb-pool=<pool>
	Port    int           `yaml:"port"`    // backend port on each instance's private IP
	Timeout time.Duration `yaml:"timeout"` // per DescribeInstances sweep, < interval
}

// Discovery chooses where the backend set comes from. With static, the
// backends list in this file is the membership and is hot-reloaded; with ec2,
// backends must be empty and membership comes from DescribeInstances.
type Discovery struct {
	Provider string        `yaml:"provider"` // static (default) | ec2
	Interval time.Duration `yaml:"interval"` // poll interval; 0 = provider default
	EC2      EC2           `yaml:"ec2"`
}

// Config is the top-level LB configuration.
type Config struct {
	Listen        string `yaml:"listen"`
	MetricsListen string `yaml:"metrics_listen"` // Prometheus /metrics listener
	Debug         bool   `yaml:"debug"`          // enables the X-Backend-ID response header
	// PProf mounts net/http/pprof under /debug/pprof/ on the metrics listener
	// (never the proxy listener). Off by default: a CPU profile costs CPU while
	// it runs, and the endpoints expose internals.
	PProf     bool      `yaml:"pprof"`
	Proxy     Proxy     `yaml:"proxy"`
	Routing   Routing   `yaml:"routing"`
	Session   Session   `yaml:"session"`
	Health    Health    `yaml:"health"`
	Retry     Retry     `yaml:"retry"`
	Discovery Discovery `yaml:"discovery"`
	Backends  []Backend `yaml:"backends"`
}

// Minimum idle connections per host required by SPEC.md §4.1.
const minMaxIdleConnsPerHost = 100

// Bounds for routing.vnodes.
const (
	DefaultVNodes = 150
	maxVNodes     = 10000
)

// Default returns a Config with defaults applied and no backends.
// ReservedBackendID is the backend label lb_requests_total uses for requests
// the LB answered itself because no backend was routable, so no backend may
// have it as its ID.
const ReservedBackendID = "none"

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
		Health: Health{
			Interval: 500 * time.Millisecond,
			Timeout:  300 * time.Millisecond,
			Jitter:   0.1,
			Path:     "/healthz",

			PanicThreshold: 0.5,
		},
		Retry: Retry{
			Enabled: true,
			Methods: []string{"GET", "HEAD", "PUT", "DELETE", "OPTIONS"},
		},
		Discovery: Discovery{
			Provider: ProviderStatic,
			EC2:      EC2{Timeout: DefaultEC2Timeout},
		},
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
	if cfg.Discovery.Interval == 0 {
		switch cfg.Discovery.Provider {
		case ProviderStatic:
			cfg.Discovery.Interval = DefaultStaticInterval
		case ProviderEC2:
			cfg.Discovery.Interval = DefaultEC2Interval
		}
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

	if c.Health.Interval <= 0 {
		add("health.interval must be > 0")
	}
	if c.Health.Timeout <= 0 || c.Health.Timeout >= c.Health.Interval {
		add("health.timeout must be > 0 and < health.interval")
	}
	if c.Health.Jitter < 0 || c.Health.Jitter >= 1 {
		add("health.jitter must be in [0, 1), got %v", c.Health.Jitter)
	}
	if c.Health.PanicThreshold < 0 || c.Health.PanicThreshold > 1 || math.IsNaN(c.Health.PanicThreshold) {
		add("health.panic_threshold must be in [0, 1], got %v", c.Health.PanicThreshold)
	}
	if !strings.HasPrefix(c.Health.Path, "/") {
		add("health.path %q must start with /", c.Health.Path)
	}
	if c.Retry.Enabled && len(c.Retry.Methods) == 0 {
		add("retry.methods must be non-empty when retry.enabled")
	}
	for i, m := range c.Retry.Methods {
		if !validMethod(m) {
			add("retry.methods[%d] %q: must be an upper-case HTTP method token", i, m)
		}
	}

	switch c.Discovery.Provider {
	case ProviderStatic:
		if len(c.Backends) == 0 {
			add("backends: at least one backend is required")
		}
	case ProviderEC2:
		if len(c.Backends) != 0 {
			add("backends must be empty with discovery.provider %q (membership comes from EC2)", ProviderEC2)
		}
		e := c.Discovery.EC2
		if e.Region == "" {
			add("discovery.ec2.region is required")
		}
		if e.Pool == "" {
			add("discovery.ec2.pool is required")
		}
		if e.Port < 1 || e.Port > 65535 {
			add("discovery.ec2.port must be 1-65535, got %d", e.Port)
		}
		if e.Timeout <= 0 || e.Timeout >= c.Discovery.Interval {
			add("discovery.ec2.timeout must be > 0 and < discovery.interval")
		}
	default:
		add("discovery.provider %q: must be %q or %q", c.Discovery.Provider, ProviderStatic, ProviderEC2)
	}
	if c.Discovery.Interval < 0 {
		add("discovery.interval must be > 0")
	}
	ids := make(map[string]struct{}, len(c.Backends))
	addrs := make(map[string]struct{}, len(c.Backends))
	for i, b := range c.Backends {
		if b.ID == "" {
			add("backends[%d]: id is required", i)
		} else if b.ID == ReservedBackendID {
			add("backends[%d]: id %q is reserved (metrics label for requests no backend served)", i, b.ID)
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

// RestartFields returns the yaml names of the top-level fields other than
// backends whose values differ between c and next. Only backends hot-reload;
// a change to any of these needs a restart to take effect.
func (c *Config) RestartFields(next *Config) []string {
	a, b := reflect.ValueOf(*c), reflect.ValueOf(*next)
	t := a.Type()
	var out []string
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if name == "backends" {
			continue
		}
		if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			out = append(out, name)
		}
	}
	return out
}

func validMethod(m string) bool {
	if m == "" {
		return false
	}
	for i := 0; i < len(m); i++ {
		if m[i] < 'A' || m[i] > 'Z' {
			return false
		}
	}
	return true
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

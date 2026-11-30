package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string // substring; "" means success
	}{
		{"minimal valid", "backends:\n  - {id: a, addr: '127.0.0.1:9001'}\n", ""},
		{"full valid", `
listen: ":9090"
debug: true
proxy:
  dial_timeout: 1s
  response_header_timeout: 2s
  max_idle_conns_per_host: 200
  shutdown_timeout: 3s
backends:
  - {id: a, addr: 'localhost:9001'}
  - {id: b, addr: '[::1]:9002'}
`, ""},
		{"dns hostname addr", "backends:\n  - {id: a, addr: 'backend1:9000'}\n", ""},
		{"dotted dns hostname addr", "backends:\n  - {id: a, addr: 'backend-1.internal:9000'}\n", ""},
		{"metrics_listen override", "metrics_listen: '127.0.0.1:9200'\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"bad metrics_listen", "metrics_listen: nope\nbackends:\n  - {id: a, addr: 'h:1'}\n", "metrics_listen"},
		{"pprof on", "pprof: true\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"pprof not bool", "pprof: maybe\nbackends:\n  - {id: a, addr: 'h:1'}\n", "decode config"},
		{"metrics_listen equals listen", "listen: ':8080'\nmetrics_listen: ':8080'\nbackends:\n  - {id: a, addr: 'h:1'}\n", "must differ"},
		{"empty file", "", "at least one backend"},
		{"no backends", "listen: ':8080'\n", "at least one backend"},
		{"unknown field", "bogus: 1\nbackends:\n  - {id: a, addr: 'h:1'}\n", "bogus"},
		{"unknown backend field", "backends:\n  - {id: a, addr: 'h:1', weight: 3}\n", "weight"},
		{"bad duration", "proxy: {dial_timeout: soon}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "decode config"},
		{"bad listen", "listen: nope\nbackends:\n  - {id: a, addr: 'h:1'}\n", "listen"},
		{"zero dial timeout", "proxy: {dial_timeout: 0s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "dial_timeout"},
		{"zero header timeout", "proxy: {response_header_timeout: 0s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "response_header_timeout"},
		{"zero shutdown timeout", "proxy: {shutdown_timeout: 0s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "shutdown_timeout"},
		{"idle conns too low", "proxy: {max_idle_conns_per_host: 99}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "max_idle_conns_per_host"},
		{"missing id", "backends:\n  - {addr: 'h:1'}\n", "id is required"},
		{"duplicate id", "backends:\n  - {id: a, addr: 'h:1'}\n  - {id: a, addr: 'h:2'}\n", "duplicate id"},
		{"reserved id", "backends:\n  - {id: none, addr: 'h:1'}\n", "reserved"},
		{"duplicate addr", "backends:\n  - {id: a, addr: 'h:1'}\n  - {id: b, addr: 'h:1'}\n", "duplicate addr"},
		{"addr no port", "backends:\n  - {id: a, addr: host}\n", "addr"},
		{"addr with scheme", "backends:\n  - {id: a, addr: 'http://h:80'}\n", "addr"},
		{"addr empty host", "backends:\n  - {id: a, addr: ':80'}\n", "host is required"},
		{"addr port zero", "backends:\n  - {id: a, addr: 'h:0'}\n", "port must be"},
		{"addr port too big", "backends:\n  - {id: a, addr: 'h:65536'}\n", "port must be"},
		{"routing roundrobin", "routing: {selector: roundrobin}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"routing full", "routing: {selector: hashring, vnodes: 10000}\nsession: {set_cookie: false}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"bad selector", "routing: {selector: random}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "routing.selector"},
		{"empty selector", "routing: {selector: ''}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "routing.selector"},
		{"vnodes zero", "routing: {vnodes: 0}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "routing.vnodes"},
		{"vnodes too big", "routing: {vnodes: 10001}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "routing.vnodes"},
		{"unknown routing field", "routing: {replicas: 3}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "replicas"},
		{"unknown session field", "session: {ttl: 3}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "ttl"},
		{"health full", "health: {interval: 1s, timeout: 200ms, jitter: 0, path: /hz}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"health zero interval", "health: {interval: 0s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.interval"},
		{"health timeout equals interval", "health: {interval: 300ms, timeout: 300ms}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.timeout"},
		{"health zero timeout", "health: {timeout: 0s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.timeout"},
		{"health negative jitter", "health: {jitter: -0.1}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.jitter"},
		{"health jitter one", "health: {jitter: 1}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.jitter"},
		{"panic threshold zero (off)", "health: {panic_threshold: 0}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"panic threshold one", "health: {panic_threshold: 1}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"panic threshold negative", "health: {panic_threshold: -0.1}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.panic_threshold"},
		{"panic threshold above one", "health: {panic_threshold: 1.01}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.panic_threshold"},
		{"panic threshold NaN", "health: {panic_threshold: .nan}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.panic_threshold"},
		{"health path no slash", "health: {path: healthz}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "health.path"},
		{"unknown health field", "health: {rise: 3}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "rise"},
		{"retry disabled", "retry: {enabled: false}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"retry custom methods", "retry: {methods: [GET, POST]}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"retry empty methods", "retry: {methods: []}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "retry.methods must be non-empty"},
		{"retry disabled empty methods", "retry: {enabled: false, methods: []}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"retry lower-case method", "retry: {methods: [get]}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "retry.methods[0]"},
		{"retry empty method", "retry: {methods: ['']}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "retry.methods[0]"},
		{"addr port not numeric", "backends:\n  - {id: a, addr: 'h:http'}\n", "port must be"},
		{"discovery static explicit", "discovery: {provider: static, interval: 1s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", ""},
		{"discovery bad provider", "discovery: {provider: consul}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "discovery.provider"},
		{"discovery negative interval", "discovery: {interval: -1s}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "discovery.interval"},
		{"discovery static needs backends", "discovery: {provider: static}\n", "at least one backend"},
		{"ec2 valid", "discovery: {provider: ec2, ec2: {region: us-east-1, pool: main, port: 9000}}\n", ""},
		{"ec2 with backends", "discovery: {provider: ec2, ec2: {region: r, pool: p, port: 1}}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "backends must be empty"},
		{"ec2 no region", "discovery: {provider: ec2, ec2: {pool: p, port: 1}}\n", "discovery.ec2.region"},
		{"ec2 no pool", "discovery: {provider: ec2, ec2: {region: r, port: 1}}\n", "discovery.ec2.pool"},
		{"ec2 no port", "discovery: {provider: ec2, ec2: {region: r, pool: p}}\n", "discovery.ec2.port"},
		{"ec2 timeout not below interval", "discovery: {provider: ec2, interval: 5s, ec2: {region: r, pool: p, port: 1}}\n", "discovery.ec2.timeout"},
		{"unknown discovery field", "discovery: {file: x}\nbackends:\n  - {id: a, addr: 'h:1'}\n", "file"},
		{"unknown ec2 field", "discovery: {provider: ec2, ec2: {region: r, pool: p, port: 1, tag: x}}\n", "tag"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tt.yaml))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if cfg == nil {
					t.Fatal("got nil config")
				}
				if cfg.Discovery.Provider == ProviderStatic && len(cfg.Backends) == 0 {
					t.Fatalf("static config without backends: %+v", cfg)
				}
				return
			}
			if err == nil {
				t.Fatalf("want error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseDefaultsAndOverrides(t *testing.T) {
	cfg, err := Parse([]byte("proxy: {shutdown_timeout: 3s}\nbackends:\n  - {id: a, addr: 'h:1'}\n"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		got, want any
	}{
		{"listen default", cfg.Listen, ":8080"},
		{"metrics_listen default", cfg.MetricsListen, ":9100"},
		{"debug default", cfg.Debug, false},
		{"pprof default", cfg.PProf, false},
		{"dial default", cfg.Proxy.DialTimeout, 500 * time.Millisecond},
		{"header default", cfg.Proxy.ResponseHeaderTimeout, 5 * time.Second},
		{"idle default", cfg.Proxy.MaxIdleConnsPerHost, 100},
		{"shutdown override", cfg.Proxy.ShutdownTimeout, 3 * time.Second},
		{"selector default", cfg.Routing.Selector, "hashring"},
		{"vnodes default", cfg.Routing.VNodes, 150},
		{"set_cookie default", cfg.Session.SetCookie, true},
		{"health interval default", cfg.Health.Interval, 500 * time.Millisecond},
		{"health timeout default", cfg.Health.Timeout, 300 * time.Millisecond},
		{"health jitter default", cfg.Health.Jitter, 0.1},
		{"health panic threshold default", cfg.Health.PanicThreshold, 0.5},
		{"health path default", cfg.Health.Path, "/healthz"},
		{"retry enabled default", cfg.Retry.Enabled, true},
		{"retry methods default", strings.Join(cfg.Retry.Methods, ","), "GET,HEAD,PUT,DELETE,OPTIONS"},
		{"discovery provider default", cfg.Discovery.Provider, "static"},
		{"discovery static interval default", cfg.Discovery.Interval, 2 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %v, want %v", tt.got, tt.want)
			}
		})
	}
}

func TestParseEC2Defaults(t *testing.T) {
	tests := []struct {
		name         string
		yaml         string
		wantInterval time.Duration
		wantTimeout  time.Duration
	}{
		{"defaults", "discovery: {provider: ec2, ec2: {region: r, pool: p, port: 9000}}\n", 10 * time.Second, 5 * time.Second},
		{"overrides", "discovery: {provider: ec2, interval: 30s, ec2: {region: r, pool: p, port: 9000, timeout: 20s}}\n", 30 * time.Second, 20 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tt.yaml))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Discovery.Interval != tt.wantInterval || cfg.Discovery.EC2.Timeout != tt.wantTimeout {
				t.Errorf("interval=%v timeout=%v, want %v %v", cfg.Discovery.Interval, cfg.Discovery.EC2.Timeout, tt.wantInterval, tt.wantTimeout)
			}
		})
	}
}

func TestRestartFields(t *testing.T) {
	base := "backends:\n  - {id: a, addr: 'h:1'}\n"
	tests := []struct {
		name string
		next string
		want string
	}{
		{"identical", base, ""},
		{"backends only", "backends:\n  - {id: a, addr: 'h:2'}\n  - {id: b, addr: 'h:3'}\n", ""},
		{"vnodes", "routing: {vnodes: 10}\n" + base, "routing"},
		{"health and retry", "health: {interval: 1s}\nretry: {enabled: false}\n" + base, "health,retry"},
		{"discovery interval", "discovery: {interval: 1s}\n" + base, "discovery"},
		{"debug", "debug: true\n" + base, "debug"},
		{"pprof", "pprof: true\n" + base, "pprof"},
	}
	old, err := Parse([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next, err := Parse([]byte(tt.next))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(old.RestartFields(next), ","); got != tt.want {
				t.Errorf("RestartFields = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseRetryMethodsReplacesDefault(t *testing.T) {
	cfg, err := Parse([]byte("retry: {methods: [GET]}\nbackends:\n  - {id: a, addr: 'h:1'}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.Retry.Methods, ","); got != "GET" {
		t.Errorf("methods = %q, want GET (YAML must replace, not merge, the default)", got)
	}
}

func TestParseReportsAllErrors(t *testing.T) {
	_, err := Parse([]byte("listen: nope\nproxy: {dial_timeout: 0s}\nbackends:\n  - {addr: host}\n"))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"listen", "dial_timeout", "id is required", "addr"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("joined error missing %q: %v", want, err)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.yaml")
	if err := os.WriteFile(good, []byte("backends:\n  - {id: a, addr: 'h:1'}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"ok", good, false},
		{"missing file", filepath.Join(dir, "nope.yaml"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestRetryOffControlMatchesCompose: the failover negative control config must
// differ from the compose config only in retry.enabled, or the control would
// measure something else.
func TestRetryOffControlMatchesCompose(t *testing.T) {
	normal, err := Load(filepath.Join("..", "..", "deploy", "docker", "lb", "lb.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	off, err := Load(filepath.Join("..", "..", "deploy", "docker", "lb", "lb.retry-off.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !normal.Retry.Enabled || off.Retry.Enabled {
		t.Fatalf("retry.enabled: lb.yaml=%v lb.retry-off.yaml=%v, want true/false", normal.Retry.Enabled, off.Retry.Enabled)
	}
	off.Retry.Enabled = true
	if !reflect.DeepEqual(normal, off) {
		t.Errorf("lb.retry-off.yaml differs from lb.yaml beyond retry.enabled:\n%+v\n%+v", normal, off)
	}
}

// TestPanicOffControlMatchesCompose: the M8.5 overload control config must
// differ from the compose config only in health.panic_threshold (0 = off).
func TestPanicOffControlMatchesCompose(t *testing.T) {
	normal, err := Load(filepath.Join("..", "..", "deploy", "docker", "lb", "lb.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	off, err := Load(filepath.Join("..", "..", "deploy", "docker", "lb", "lb.panic-off.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if normal.Health.PanicThreshold != 0.5 || off.Health.PanicThreshold != 0 {
		t.Fatalf("health.panic_threshold: lb.yaml=%v lb.panic-off.yaml=%v, want 0.5/0", normal.Health.PanicThreshold, off.Health.PanicThreshold)
	}
	off.Health.PanicThreshold = normal.Health.PanicThreshold
	if !reflect.DeepEqual(normal, off) {
		t.Errorf("lb.panic-off.yaml differs from lb.yaml beyond health.panic_threshold:\n%+v\n%+v", normal, off)
	}
}

// TestShippedConfigsLoad: every config file in the repo parses and validates.
func TestShippedConfigsLoad(t *testing.T) {
	for _, p := range []string{
		filepath.Join("..", "..", "lb.example.yaml"),
		filepath.Join("..", "..", "deploy", "docker", "lb", "lb.yaml"),
		filepath.Join("..", "..", "deploy", "docker", "lb", "lb.retry-off.yaml"),
		filepath.Join("..", "..", "deploy", "docker", "lb", "lb.panic-off.yaml"),
	} {
		t.Run(filepath.Base(p), func(t *testing.T) {
			cfg, err := Load(p)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Discovery.Provider != ProviderStatic || cfg.Discovery.Interval != DefaultStaticInterval {
				t.Errorf("discovery = %+v, want static every 2s", cfg.Discovery)
			}
		})
	}
}

// TestAWSConfigMatchesCompose: the M9 AWS config must differ from the compose
// config only in membership (EC2 discovery instead of a static list), so the
// AWS deployment runs the same proxy, health, retry and panic settings that
// M4–M8.5 measured.
func TestAWSConfigMatchesCompose(t *testing.T) {
	compose, err := Load(filepath.Join("..", "..", "deploy", "docker", "lb", "lb.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	aws, err := Load(filepath.Join("..", "..", "deploy", "aws", "lb.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := Discovery{
		Provider: ProviderEC2,
		Interval: 10 * time.Second,
		EC2:      EC2{Region: "us-east-2", Pool: "main", Port: 9000, Timeout: 5 * time.Second},
	}
	if !reflect.DeepEqual(aws.Discovery, want) {
		t.Errorf("discovery = %+v, want %+v", aws.Discovery, want)
	}
	if len(aws.Backends) != 0 {
		t.Errorf("backends = %v, want none (membership comes from EC2)", aws.Backends)
	}
	if aws.Health.PanicThreshold != 0.5 {
		t.Errorf("health.panic_threshold = %v, want 0.5", aws.Health.PanicThreshold)
	}
	aws.Discovery = compose.Discovery
	aws.Backends = compose.Backends
	if !reflect.DeepEqual(compose, aws) {
		t.Errorf("deploy/aws/lb.yaml differs from deploy/docker/lb/lb.yaml beyond discovery and backends:\n%+v\n%+v", compose, aws)
	}
}

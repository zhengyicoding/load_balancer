package config

import (
	"os"
	"path/filepath"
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
		{"addr port not numeric", "backends:\n  - {id: a, addr: 'h:http'}\n", "port must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tt.yaml))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if cfg == nil || len(cfg.Backends) == 0 {
					t.Fatalf("got empty config: %+v", cfg)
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
		{"dial default", cfg.Proxy.DialTimeout, 500 * time.Millisecond},
		{"header default", cfg.Proxy.ResponseHeaderTimeout, 5 * time.Second},
		{"idle default", cfg.Proxy.MaxIdleConnsPerHost, 100},
		{"shutdown override", cfg.Proxy.ShutdownTimeout, 3 * time.Second},
		{"selector default", cfg.Routing.Selector, "hashring"},
		{"vnodes default", cfg.Routing.VNodes, 150},
		{"set_cookie default", cfg.Session.SetCookie, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %v, want %v", tt.got, tt.want)
			}
		})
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

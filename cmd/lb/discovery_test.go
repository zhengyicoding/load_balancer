package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
)

type nopSink struct{}

func (nopSink) SetMembership(context.Context, []config.Backend) error { return nil }

// hermeticAWSEnv isolates the AWS SDK from the machine's AWS setup: no
// profile, and empty shared config/credentials files. Without it the ec2 case
// depends on the environment (e.g. AWS_PROFILE naming a profile that exists
// locally but not in CI).
func hermeticAWSEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"config", "credentials"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
}

func TestNewDiscovery(t *testing.T) {
	hermeticAWSEnv(t)
	tests := []struct {
		name    string
		mutate  func(c *config.Config)
		wantErr string
	}{
		{"static", func(c *config.Config) {}, ""},
		// LoadDefaultConfig only reads env and files; it makes no API call.
		{"ec2", func(c *config.Config) {
			c.Discovery = config.Discovery{Provider: config.ProviderEC2, Interval: config.DefaultEC2Interval,
				EC2: config.EC2{Region: "us-east-1", Pool: "main", Port: 9000, Timeout: config.DefaultEC2Timeout}}
		}, ""},
		{"unknown", func(c *config.Config) { c.Discovery.Provider = "consul" }, "unknown provider"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Discovery.Interval = config.DefaultStaticInterval
			tt.mutate(&cfg)
			run, err := newDiscovery(context.Background(), "lb.yaml", &cfg, nopSink{}, metrics.New(prometheus.NewRegistry()))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || run == nil {
				t.Fatalf("run=%v err=%v", run != nil, err)
			}
		})
	}
}

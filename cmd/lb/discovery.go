package main

import (
	"context"
	"fmt"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ec2"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/discovery"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
)

// newDiscovery returns the configured provider's Run loop. The static
// provider re-reads the file the LB was started with.
func newDiscovery(ctx context.Context, path string, cfg *config.Config, sink discovery.Sink, m *metrics.Metrics) (func(context.Context), error) {
	switch cfg.Discovery.Provider {
	case config.ProviderStatic:
		return discovery.NewStatic(path, cfg, sink, m).Run, nil
	case config.ProviderEC2:
		awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Discovery.EC2.Region))
		if err != nil {
			return nil, fmt.Errorf("aws config: %w", err)
		}
		return discovery.NewEC2(ec2.NewFromConfig(awsCfg), cfg.Discovery, sink, m).Run, nil
	}
	return nil, fmt.Errorf("unknown provider %q", cfg.Discovery.Provider)
}

package discovery

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/metrics"
)

// PoolTag is the instance tag key EC2 discovery filters on: lb-pool=<pool>.
const PoolTag = "lb-pool"

// DescribeInstancesAPI is the one EC2 call the provider makes. *ec2.Client
// implements it; tests use a mock. It has the same method set as
// ec2.DescribeInstancesAPIClient, so it can drive the SDK's paginator.
type DescribeInstancesAPI interface {
	DescribeInstances(ctx context.Context, in *ec2.DescribeInstancesInput, opts ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)
}

// EC2 discovers backends from running instances tagged lb-pool=<pool>: each
// instance's ID is the backend ID and its private IP with the configured port
// is the address.
//
// A sweep that fails (API error, or timeout) sends nothing, so the last good
// membership stays in effect. So does a sweep that succeeds but finds no
// usable instance: with an Auto Scaling group whose minimum is above zero, an
// empty answer almost always means a wrong tag, region or IAM policy, or API
// eventual consistency, and applying it would drop every healthy backend at
// once. If the instances really are all gone, the health checker marks the
// stale backends DOWN within about a second, so the LB answers 503 either
// way. Empty results are logged as a warning on every occurrence and counted.
type EC2 struct {
	api      DescribeInstancesAPI
	pool     string
	port     int
	interval time.Duration
	timeout  time.Duration
	sink     Sink
	m        *metrics.Metrics

	now  func() time.Time
	logf func(format string, args ...any)
}

// NewEC2 returns an EC2 provider configured by c.
func NewEC2(api DescribeInstancesAPI, c config.Discovery, sink Sink, m *metrics.Metrics) *EC2 {
	return &EC2{
		api:      api,
		pool:     c.EC2.Pool,
		port:     c.EC2.Port,
		interval: c.Interval,
		timeout:  c.EC2.Timeout,
		sink:     sink,
		m:        m,
		now:      time.Now,
		logf:     log.Printf,
	}
}

// Run sweeps immediately and then every interval until ctx is cancelled.
func (e *EC2) Run(ctx context.Context) {
	t := time.NewTicker(e.interval)
	defer t.Stop()
	for {
		e.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// errEmpty marks a successful sweep that found no usable instance.
var errEmpty = errors.New("no running instances with a private IP")

// poll runs one sweep and reports whether a membership list was sent.
func (e *EC2) poll(ctx context.Context) bool {
	bs, err := e.discover(ctx)
	switch {
	case ctx.Err() != nil:
		return false // shutting down
	case errors.Is(err, errEmpty):
		e.m.DiscoveryError(config.ProviderEC2, metrics.ReasonEmpty)
		e.logf("WARNING: discovery: ec2: %s=%s matched %v; keeping last good membership (check the tag, region and IAM policy)",
			PoolTag, e.pool, err)
		return false
	case err != nil:
		e.m.DiscoveryError(config.ProviderEC2, metrics.ReasonAPI)
		e.logf("WARNING: discovery: ec2: DescribeInstances failed, keeping last good membership: %v", err)
		return false
	}
	if err := e.sink.SetMembership(ctx, bs); err != nil {
		return false
	}
	e.m.DiscoveryOK(config.ProviderEC2, e.now())
	return true
}

// discover lists every page of running pool instances within the timeout and
// returns them sorted by ID.
func (e *EC2) discover(ctx context.Context) ([]config.Backend, error) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	in := &ec2.DescribeInstancesInput{
		Filters: []types.Filter{
			{Name: aws.String("tag:" + PoolTag), Values: []string{e.pool}},
			{Name: aws.String("instance-state-name"), Values: []string{string(types.InstanceStateNameRunning)}},
		},
	}
	pages := ec2.NewDescribeInstancesPaginator(e.api, in)
	byID := map[string]config.Backend{}
	skipped := 0
	for pages.HasMorePages() {
		out, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range out.Reservations {
			for _, inst := range r.Instances {
				id, ip := aws.ToString(inst.InstanceId), aws.ToString(inst.PrivateIpAddress)
				// The filter already asks for running; check again in case a
				// mock or an API change returns more.
				if inst.State == nil || inst.State.Name != types.InstanceStateNameRunning {
					continue
				}
				if id == "" || ip == "" {
					skipped++
					continue
				}
				byID[id] = config.Backend{ID: id, Addr: net.JoinHostPort(ip, strconv.Itoa(e.port))}
			}
		}
	}
	if skipped > 0 {
		e.logf("discovery: ec2: skipped %d running instance(s) without an instance ID or private IP", skipped)
	}
	if len(byID) == 0 {
		return nil, errEmpty
	}
	out := make([]config.Backend, 0, len(byID))
	for _, b := range byID {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if err := validate(out); err != nil {
		return nil, err
	}
	return out, nil
}

// validate rejects lists the ring cannot take: duplicate addresses (two
// instances reporting one IP) or the reserved metrics ID.
func validate(bs []config.Backend) error {
	addrs := make(map[string]string, len(bs))
	for _, b := range bs {
		if b.ID == config.ReservedBackendID {
			return fmt.Errorf("instance id %q is reserved", b.ID)
		}
		if other, dup := addrs[b.Addr]; dup {
			return fmt.Errorf("instances %s and %s share addr %s", other, b.ID, b.Addr)
		}
		addrs[b.Addr] = b.ID
	}
	return nil
}

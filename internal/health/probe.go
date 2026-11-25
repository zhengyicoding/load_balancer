package health

import (
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

// newProbeClient returns the client for active probes. It has its own
// Transport, separate from the proxy's, with keep-alives off so every probe
// dials: a killed backend fails at dial time, which is what we want to see.
func newProbeClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:       (&net.Dialer{Timeout: timeout}).DialContext,
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// jitter returns base scaled by a factor in [1-frac, 1+frac), with r in [0, 1).
func jitter(base time.Duration, frac, r float64) time.Duration {
	return time.Duration(float64(base) * (1 + frac*(2*r-1)))
}

// probeLoop probes url every jittered interval and hands each result to the
// writer. Sending blocks (probes are off the request path), so no result is
// lost; it gives up only when ctx is cancelled.
func (c *Checker) probeLoop(ctx context.Context, id, url string) {
	t := time.NewTimer(jitter(c.cfg.Interval, c.cfg.Jitter, c.rand()))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		ok := probe(ctx, c.client, url)
		select {
		case c.probes <- probeResult{id, ok}:
		case <-ctx.Done():
			return
		}
		t.Reset(jitter(c.cfg.Interval, c.cfg.Jitter, c.rand()))
	}
}

// probe reports whether GET url returns 2xx within the client's timeout.
func probe(ctx context.Context, client *http.Client, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

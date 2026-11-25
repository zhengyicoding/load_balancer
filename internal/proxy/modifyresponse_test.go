package proxy

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zhengyicoding/load_balancer/internal/metrics"
)

// TestModifyResponseNeverErrors pins the invariant lb_requests_total relies
// on: a non-nil ModifyResponse error makes ReverseProxy call ErrorHandler as
// well, which would count the request a second time (as a 502).
func TestModifyResponseNeverErrors(t *testing.T) {
	codes := []int{200, 204, 301, 304, 400, 404, 418, 499, 500, 502, 503, 504, 599}
	for _, debug := range []bool{false, true} {
		m := metrics.New(prometheus.NewRegistry())
		target, _ := url.Parse("http://b1.test:9000")
		rp := newBackendProxy("b1", target, http.DefaultTransport, debug, func(string) {}, m.ForBackend("b1")).(*httputil.ReverseProxy)
		for _, code := range codes {
			resp := &http.Response{StatusCode: code, Header: http.Header{}, Request: httptest.NewRequest(http.MethodGet, "/", nil)}
			if err := rp.ModifyResponse(resp); err != nil {
				t.Errorf("debug=%v code=%d: ModifyResponse returned %v, want nil", debug, code, err)
			}
		}
	}
}

type okRT struct{ resp *http.Response }

func (o okRT) RoundTrip(*http.Request) (*http.Response, error) { return o.resp, nil }

type countObs struct{ n int }

func (c *countObs) Observe(float64) { c.n++ }

// TestTimedTransport checks that the upstream timer observes exactly once per
// RoundTrip, passes the response and error through, and allocates nothing.
func TestTimedTransport(t *testing.T) {
	resp := &http.Response{StatusCode: 200}
	tests := []struct {
		name    string
		rt      http.RoundTripper
		wantErr bool
	}{
		{"response", okRT{resp}, false},
		{"error", errRT{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obs := &countObs{}
			tr := &timedTransport{rt: tt.rt, obs: obs}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			got, err := tr.RoundTrip(r)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != resp {
				t.Error("response not passed through")
			}
			if obs.n != 1 {
				t.Errorf("observations = %d, want 1", obs.n)
			}
			if a := testing.AllocsPerRun(1000, func() { _, _ = tr.RoundTrip(r) }); a != 0 {
				t.Errorf("allocs = %v, want 0", a)
			}
		})
	}
}

type errRT struct{}

var errUpstream = &url.Error{Op: "Get", URL: "http://x", Err: http.ErrHandlerTimeout}

func (errRT) RoundTrip(*http.Request) (*http.Response, error) { return nil, errUpstream }

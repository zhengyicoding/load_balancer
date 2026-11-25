package proxy_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
	"github.com/zhengyicoding/load_balancer/internal/proxy"
)

// newHashLB starts n echo backends behind a debug LB using the HashRing selector.
func newHashLB(t *testing.T, n int, sess config.Session) *httptest.Server {
	t.Helper()
	cfg := config.Default()
	cfg.Session = sess
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("b%d", i)
		cfg.Backends = append(cfg.Backends, config.Backend{ID: id, Addr: addr(echoBackend(t, id))})
	}
	tr := proxy.NewTransport(cfg.Proxy)
	t.Cleanup(tr.CloseIdleConnections)
	snap, err := proxy.NewSnapshot(cfg.Backends, tr, proxy.Options{Debug: true, VNodes: cfg.Routing.VNodes})
	if err != nil {
		t.Fatal(err)
	}
	lb := httptest.NewServer(proxy.NewHandler(pool.New(snap), proxy.HashRing{}, cfg.Session, cfg.Retry, nil))
	t.Cleanup(lb.Close)
	return lb
}

type echoed struct {
	ID      string
	Headers http.Header
}

func getEcho(t *testing.T, url string, hdr http.Header) (*http.Response, echoed) {
	t.Helper()
	resp, body := get(t, url, hdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var e echoed
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatal(err)
	}
	if got := resp.Header.Get("X-Backend-ID"); got != e.ID {
		t.Fatalf("X-Backend-ID %q != body id %q", got, e.ID)
	}
	return resp, e
}

func TestAffinityNewCookie(t *testing.T) {
	lb := newHashLB(t, 5, config.Session{SetCookie: true})

	// First request: no cookie. The LB issues one and routes by it.
	resp, first := getEcho(t, lb.URL, nil)
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "LB_SESSION" {
			session = c
		}
	}
	if session == nil || len(session.Value) != 32 {
		t.Fatalf("first response cookies %v, want a 32-char LB_SESSION", resp.Cookies())
	}
	if !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.Path != "/" || session.Secure {
		t.Errorf("cookie attributes %+v, want HttpOnly, SameSite=Lax, Path=/, not Secure over http", session)
	}
	// The backend saw the same cookie on that first request.
	if got := first.Headers.Get("Cookie"); !strings.Contains(got, "LB_SESSION="+session.Value) {
		t.Errorf("upstream Cookie = %q, want it to carry the new session", got)
	}

	// Later requests carrying the cookie land on the same backend and get no new cookie.
	hdr := http.Header{"Cookie": {"LB_SESSION=" + session.Value}}
	for i := 0; i < 50; i++ {
		resp, e := getEcho(t, lb.URL, hdr)
		if e.ID != first.ID {
			t.Fatalf("request %d with cookie went to %s, first went to %s", i, e.ID, first.ID)
		}
		if sc := resp.Header.Values("Set-Cookie"); len(sc) != 0 {
			t.Fatalf("request %d with cookie got Set-Cookie %v", i, sc)
		}
	}
}

func TestAffinityNewSessionsSpread(t *testing.T) {
	lb := newHashLB(t, 5, config.Session{SetCookie: true})
	hits := map[string]int{}
	for i := 0; i < 200; i++ {
		_, e := getEcho(t, lb.URL, nil)
		hits[e.ID]++
	}
	if len(hits) < 2 {
		t.Fatalf("200 new sessions all hit %v; ring is not spreading keys", hits)
	}
}

func TestAffinityHeaderAndIP(t *testing.T) {
	tests := []struct {
		name      string
		setCookie bool
		hdrs      []http.Header // every request must reach the same backend
	}{
		{
			name:      "x-session-id sticky, no cookie set",
			setCookie: true,
			hdrs: []http.Header{
				{"X-Session-Id": {"user-42"}},
				{"X-Session-Id": {"user-42"}, "X-Forwarded-For": {"1.2.3.4"}},
			},
		},
		{
			name:      "client ip ignores spoofed xff",
			setCookie: false,
			hdrs: []http.Header{
				nil,
				{"X-Forwarded-For": {"6.6.6.6"}},
				{"X-Forwarded-For": {"7.7.7.7, 8.8.8.8"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lb := newHashLB(t, 5, config.Session{SetCookie: tt.setCookie})
			want := ""
			for round := 0; round < 10; round++ {
				for i, h := range tt.hdrs {
					resp, e := getEcho(t, lb.URL, h)
					if want == "" {
						want = e.ID
					}
					if e.ID != want {
						t.Fatalf("round %d request %d went to %s, want %s", round, i, e.ID, want)
					}
					if sc := resp.Header.Values("Set-Cookie"); len(sc) != 0 {
						t.Fatalf("unexpected Set-Cookie %v", sc)
					}
				}
			}
		})
	}
}

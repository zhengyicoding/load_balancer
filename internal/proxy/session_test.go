package proxy

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

func TestCookieValueMatchesStdlib(t *testing.T) {
	tests := []struct {
		name  string
		lines []string // Cookie header lines
		want  string
	}{
		{"none", nil, ""},
		{"only cookie", []string{"LB_SESSION=abc"}, "abc"},
		{"among others", []string{"a=1; LB_SESSION=abc; b=2"}, "abc"},
		{"extra spaces", []string{"  a=1 ;   LB_SESSION=abc  ; b=2"}, "abc"},
		{"second header line", []string{"a=1", "LB_SESSION=abc"}, "abc"},
		{"first of two wins", []string{"LB_SESSION=one; LB_SESSION=two"}, "one"},
		{"prefix name not matched", []string{"LB_SESSIONX=bad; XLB_SESSION=bad"}, ""},
		{"prefix name then real", []string{"LB_SESSIONX=bad; LB_SESSION=good"}, "good"},
		{"empty value", []string{"LB_SESSION="}, ""},
		{"empty first then set", []string{"LB_SESSION=; LB_SESSION=x"}, ""}, // stdlib returns the first
		{"quoted", []string{`LB_SESSION="abc"`}, "abc"},
		{"lone quote invalid", []string{`LB_SESSION="abc`}, ""},
		{"invalid then valid", []string{`LB_SESSION=a\b; LB_SESSION=ok`}, "ok"},
		{"no equals", []string{"LB_SESSION"}, ""},
		{"empty parts", []string{";;LB_SESSION=abc;;"}, "abc"},
		{"space in name", []string{"LB_SESSION =abc"}, "abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			for _, l := range tt.lines {
				h.Add("Cookie", l)
			}
			got := cookieValue(h, sessionCookie)
			if got != tt.want {
				t.Errorf("cookieValue = %q, want %q", got, tt.want)
			}
			std := ""
			if c, err := (&http.Request{Header: h}).Cookie(sessionCookie); err == nil {
				std = c.Value
			}
			if got != std {
				t.Errorf("cookieValue = %q, but http.Request.Cookie = %q", got, std)
			}
		})
	}
}

func TestSessionKey(t *testing.T) {
	tests := []struct {
		name       string
		cookie     string
		header     string
		xff        string
		remote     string
		tls        bool
		setCookie  bool
		want       string // "" = expect a newly generated key
		wantCookie bool   // expect Set-Cookie on the response
		wantSecure bool
	}{
		{name: "cookie wins", cookie: "c1", header: "h1", remote: "10.0.0.1:5", setCookie: true, want: "c1"},
		{name: "header when no cookie", header: "h1", remote: "10.0.0.1:5", setCookie: true, want: "h1"},
		{name: "header, cookies off", header: "h1", remote: "10.0.0.1:5", want: "h1"},
		{name: "new cookie", remote: "10.0.0.1:5", setCookie: true, wantCookie: true},
		{name: "new cookie over tls is secure", remote: "10.0.0.1:5", tls: true, setCookie: true, wantCookie: true, wantSecure: true},
		{name: "ip fallback", remote: "10.0.0.1:5", want: "10.0.0.1"},
		{name: "ip fallback ignores xff", xff: "6.6.6.6", remote: "10.0.0.1:5", want: "10.0.0.1"},
		{name: "ipv6 remote", remote: "[::1]:5", want: "::1"},
		{name: "remote without port", remote: "10.0.0.1", want: "10.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remote
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tt.cookie})
			}
			if tt.header != "" {
				r.Header.Set(headerSessionID, tt.header)
			}
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}
			if tt.tls {
				r.TLS = &tls.ConnectionState{}
			}
			w := httptest.NewRecorder()

			got := sessionKey(w, r, tt.setCookie)

			setCookies := w.Header().Values("Set-Cookie")
			if !tt.wantCookie {
				if got != tt.want {
					t.Errorf("key = %q, want %q", got, tt.want)
				}
				if len(setCookies) != 0 {
					t.Errorf("unexpected Set-Cookie %v", setCookies)
				}
				return
			}
			if len(got) != 32 {
				t.Errorf("generated key %q, want 32 hex chars", got)
			}
			if len(setCookies) != 1 {
				t.Fatalf("Set-Cookie = %v, want exactly one", setCookies)
			}
			sc := setCookies[0]
			wantPrefix := "LB_SESSION=" + got + "; Path=/; HttpOnly; SameSite=Lax"
			if !strings.HasPrefix(sc, wantPrefix) {
				t.Errorf("Set-Cookie = %q, want prefix %q", sc, wantPrefix)
			}
			if secure := strings.HasSuffix(sc, "; Secure"); secure != tt.wantSecure {
				t.Errorf("Set-Cookie %q: Secure = %v, want %v", sc, secure, tt.wantSecure)
			}
			// The upstream request carries the new cookie so the backend sees the same key.
			if c, err := r.Cookie(sessionCookie); err != nil || c.Value != got {
				t.Errorf("upstream cookie = %v, %v; want %q", c, err, got)
			}
			// Parsed by a real client, the cookie round-trips.
			resp := http.Response{Header: w.Header()}
			if cs := resp.Cookies(); len(cs) != 1 || cs[0].Value != got || !cs[0].HttpOnly ||
				cs[0].SameSite != http.SameSiteLaxMode || cs[0].Path != "/" || cs[0].Secure != tt.wantSecure {
				t.Errorf("parsed cookie = %+v", cs)
			}
		})
	}
}

func TestSessionKeyGeneratesDistinctKeys(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		k := sessionKey(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), true)
		if seen[k] {
			t.Fatalf("duplicate generated key %q", k)
		}
		seen[k] = true
	}
}

func ringSnapshot(tb testing.TB, n int) *pool.Snapshot {
	tb.Helper()
	bs := make([]pool.Backend, n)
	ids := make([]string, n)
	for i := range bs {
		ids[i] = fmt.Sprintf("b%d", i)
		bs[i] = pool.Backend{ID: ids[i]}
	}
	ring, err := hashring.New(ids, 150)
	if err != nil {
		tb.Fatal(err)
	}
	return pool.NewSnapshot(bs, ring)
}

func TestHashRingSelect(t *testing.T) {
	tests := []struct {
		name string
		snap *pool.Snapshot
	}{
		{"nil snapshot", nil},
		{"empty", pool.NewSnapshot(nil, nil)},
		{"no ring", pool.NewSnapshot([]pool.Backend{{ID: "a"}}, nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := (HashRing{}).Select(tt.snap, "k"); err != ErrNoBackends {
				t.Errorf("err = %v, want ErrNoBackends", err)
			}
		})
	}
}

// TestHashRingSameKeySameBackend is the M3 acceptance check: the same session
// key goes to the same backend across 10,000 calls.
func TestHashRingSameKeySameBackend(t *testing.T) {
	snap := ringSnapshot(t, 10)
	keys := []string{"8f14e45fceea167a5a36dedd4bea2543", "user-42", "10.0.0.7", ""}
	used := map[string]bool{}
	for _, k := range keys {
		first, _, err := (HashRing{}).Select(snap, k)
		if err != nil {
			t.Fatal(err)
		}
		used[first.ID] = true
		for i := 0; i < 10000; i++ {
			b, _, err := (HashRing{}).Select(snap, k)
			if err != nil || b != first {
				t.Fatalf("key %q call %d: got %v, %v; want %s", k, i, b, err, first.ID)
			}
		}
	}
	// Different keys landing on one backend is possible but would hint at a bug.
	t.Logf("%d keys used %d distinct backends", len(keys), len(used))
}

func BenchmarkSessionKey(b *testing.B) {
	cases := []struct {
		name      string
		setup     func(r *http.Request)
		setCookie bool
	}{
		{"cookie", func(r *http.Request) {
			r.Header.Set("Cookie", "theme=dark; LB_SESSION=8f14e45fceea167a5a36dedd4bea2543; lang=en")
		}, true},
		{"header", func(r *http.Request) { r.Header.Set(headerSessionID, "user-42") }, true},
		{"ip", func(*http.Request) {}, false},
		{"new", func(*http.Request) {}, true},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			c.setup(r)
			w := httptest.NewRecorder()
			b.ReportAllocs()
			var n int
			for b.Loop() {
				n += len(sessionKey(w, r, c.setCookie))
				if c.name == "new" {
					// Undo what the new-cookie path added so each iteration starts clean.
					delete(w.Header(), "Set-Cookie")
					delete(r.Header, "Cookie")
				}
			}
			_ = n
		})
	}
}

// BenchmarkRoute covers the per-request routing work: key extraction from a
// cookie plus HashRing.Select (hash, binary search, owner lookup).
func BenchmarkRoute(b *testing.B) {
	for _, tc := range []struct {
		n    int
		down bool
	}{{5, false}, {50, false}, {5, true}, {50, true}} {
		name := fmt.Sprintf("N=%d", tc.n)
		if tc.down {
			name += "/owner-down"
		}
		b.Run(name, func(b *testing.B) {
			n := tc.n
			snap := ringSnapshot(b, n)
			if tc.down {
				// Mark the cookie's owner DOWN so Select has to walk the ring.
				owner, _, _ := (HashRing{}).Select(snap, "8f14e45fceea167a5a36dedd4bea2543")
				h := make([]pool.State, n)
				h[indexOf(snap, owner.ID)] = pool.Down
				snap = snap.WithHealth(h)
			}
			p := pool.New(snap)
			var sel Selector = HashRing{}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("Cookie", "theme=dark; LB_SESSION=8f14e45fceea167a5a36dedd4bea2543; lang=en")
			w := httptest.NewRecorder()
			b.ReportAllocs()
			for b.Loop() {
				key := sessionKey(w, r, true)
				if _, _, err := sel.Select(p.Load(), key); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestRequestIDHelper(t *testing.T) {
	tests := []struct {
		name    string
		sent    []string // X-Request-ID values on the inbound request
		want    string   // "" = expect a generated 32-char id
		wantLen int
	}{
		{"present", []string{"abc-123"}, "abc-123", 7},
		{"missing", nil, "", 32},
		{"empty value", []string{""}, "", 32},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, v := range tt.sent {
				r.Header.Add("X-Request-ID", v) // non-canonical on purpose; Add canonicalizes
			}
			got := requestID(r)
			if tt.want != "" && got != tt.want {
				t.Errorf("requestID = %q, want %q", got, tt.want)
			}
			if len(got) != tt.wantLen {
				t.Errorf("requestID = %q, want length %d", got, tt.wantLen)
			}
			if v := r.Header.Get("X-Request-ID"); v != got {
				t.Errorf("request header = %q, want %q set for the upstream", v, got)
			}
		})
	}
}

func BenchmarkRequestID(b *testing.B) {
	b.Run("present", func(b *testing.B) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-Request-ID", "8f14e45fceea167a5a36dedd4bea2543")
		b.ReportAllocs()
		var n int
		for b.Loop() {
			n += len(requestID(r))
		}
		_ = n
	})
	b.Run("generated", func(b *testing.B) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		b.ReportAllocs()
		var n int
		for b.Loop() {
			n += len(requestID(r))
			delete(r.Header, headerRequestID)
		}
		_ = n
	})
}

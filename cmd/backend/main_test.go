package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func do(h http.Handler, method, target string, mod func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if mod != nil {
		mod(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSessionKey(t *testing.T) {
	tests := []struct {
		name       string
		cookie     string
		sessionHdr string
		xff        string
		remoteAddr string
		want       string
	}{
		{"cookie wins", "ck", "hdr", "1.1.1.1", "9.9.9.9:1", "ck"},
		{"header beats xff", "", "hdr", "1.1.1.1", "9.9.9.9:1", "hdr"},
		{"xff single", "", "", "1.1.1.1", "9.9.9.9:1", "1.1.1.1"},
		{"xff first of many", "", "", "1.1.1.1, 2.2.2.2, 3.3.3.3", "9.9.9.9:1", "1.1.1.1"},
		{"xff trims spaces", "", "", "  1.1.1.1 ,2.2.2.2", "9.9.9.9:1", "1.1.1.1"},
		{"empty xff falls back to remote", "", "", "", "9.9.9.9:1234", "9.9.9.9"},
		{"blank first xff entry falls back", "", "", " , 2.2.2.2", "9.9.9.9:1234", "9.9.9.9"},
		{"remote without port", "", "", "", "9.9.9.9", "9.9.9.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "LB_SESSION", Value: tt.cookie})
			}
			if tt.sessionHdr != "" {
				r.Header.Set("X-Session-ID", tt.sessionHdr)
			}
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}
			if got := sessionKey(r); got != tt.want {
				t.Errorf("sessionKey = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEchoAndHealthz(t *testing.T) {
	h := newHandler("be-7", true)
	tests := []struct {
		name     string
		target   string
		mod      func(*http.Request)
		wantCode int
		wantID   string
		wantKey  string
	}{
		{"echo with xff", "/", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "4.4.4.4, 5.5.5.5") }, 200, "be-7", "4.4.4.4"},
		{"echo any path", "/some/path", func(r *http.Request) { r.Header.Set("X-Session-ID", "s1") }, 200, "be-7", "s1"},
		{"healthz ok", "/healthz", nil, 200, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(h, http.MethodGet, tt.target, tt.mod)
			if rec.Code != tt.wantCode {
				t.Fatalf("code = %d, want %d", rec.Code, tt.wantCode)
			}
			if rec.Header().Get("X-Backend-ID") != "" {
				t.Error("backend must not send X-Backend-ID")
			}
			if tt.wantID == "" {
				return
			}
			var got map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["id"] != tt.wantID || got["session_key"] != tt.wantKey {
				t.Errorf("body = %v, want id=%q session_key=%q", got, tt.wantID, tt.wantKey)
			}
		})
	}
}

func TestAdminFailRecover(t *testing.T) {
	h := newHandler("x", true)
	steps := []struct {
		name     string
		method   string
		target   string
		wantCode int
	}{
		{"healthy at start", "GET", "/healthz", 200},
		{"fail", "POST", "/admin/fail", 204},
		{"healthz now 500", "GET", "/healthz", 500},
		{"echo unaffected by fail", "GET", "/", 200},
		{"recover", "POST", "/admin/recover", 204},
		{"healthz ok again", "GET", "/healthz", 200},
	}
	for _, s := range steps {
		if got := do(h, s.method, s.target, nil).Code; got != s.wantCode {
			t.Fatalf("%s: code = %d, want %d", s.name, got, s.wantCode)
		}
	}
}

func TestAdminMethodAndValidation(t *testing.T) {
	h := newHandler("x", true)
	tests := []struct {
		name     string
		method   string
		target   string
		wantCode int
	}{
		{"fail wrong method", "GET", "/admin/fail", 405},
		{"slow wrong method", "GET", "/admin/slow?ms=1", 405},
		{"recover wrong method", "PUT", "/admin/recover", 405},
		{"slow missing ms", "POST", "/admin/slow", 400},
		{"slow non-numeric", "POST", "/admin/slow?ms=abc", 400},
		{"slow negative", "POST", "/admin/slow?ms=-1", 400},
		{"slow too large", "POST", "/admin/slow?ms=60001", 400},
		{"slow zero ok", "POST", "/admin/slow?ms=0", 204},
		{"slow max ok", "POST", "/admin/slow?ms=60000", 204},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := do(h, tt.method, tt.target, nil).Code; got != tt.wantCode {
				t.Errorf("code = %d, want %d", got, tt.wantCode)
			}
		})
	}
}

func TestSlowDelaysAndRecoverClears(t *testing.T) {
	h := newHandler("x", true)
	if c := do(h, "POST", "/admin/slow?ms=150", nil).Code; c != 204 {
		t.Fatalf("slow = %d", c)
	}
	for _, path := range []string{"/", "/healthz"} {
		start := time.Now()
		do(h, "GET", path, nil)
		if d := time.Since(start); d < 150*time.Millisecond {
			t.Errorf("%s returned after %v, want >= 150ms", path, d)
		}
	}
	do(h, "POST", "/admin/recover", nil)
	start := time.Now()
	do(h, "GET", "/", nil)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("after recover took %v, want fast", d)
	}
}

// TestAdminDisabled: with admin off (the AWS deployment), no /admin/ path
// reaches a fault toggle or the echo, and health stays unaffected.
func TestAdminDisabled(t *testing.T) {
	h := newHandler("x", false)
	tests := []struct {
		name     string
		method   string
		target   string
		wantCode int
	}{
		{"fail", "POST", "/admin/fail", 404},
		{"slow", "POST", "/admin/slow?ms=1000", 404},
		{"recover", "POST", "/admin/recover", 404},
		{"admin root", "GET", "/admin/", 404},
		{"healthz still ok", "GET", "/healthz", 200},
		{"echo still ok", "GET", "/", 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := do(h, tt.method, tt.target, nil).Code; got != tt.wantCode {
				t.Errorf("%s %s: code = %d, want %d", tt.method, tt.target, got, tt.wantCode)
			}
		})
	}
}

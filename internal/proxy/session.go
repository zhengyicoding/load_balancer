package proxy

import (
	"net"
	"net/http"
	"net/textproto"
	"strings"
)

const (
	sessionCookie = "LB_SESSION"
	// headerSessionID is X-Session-ID in canonical MIME form, so indexing the
	// header map directly skips Header.Get's per-call canonicalization (an alloc).
	headerSessionID = "X-Session-Id"

	cookieAttrs       = "; Path=/; HttpOnly; SameSite=Lax"
	cookieAttrsSecure = cookieAttrs + "; Secure"
)

// sessionKey returns the key r is routed by, in priority order:
//
//  1. the LB_SESSION cookie;
//  2. the X-Session-ID header (no cookie is set, so the header stays in charge);
//  3. if setCookie: a new random LB_SESSION, which is set on the response and
//     added to the upstream request so this request and later ones share a key;
//  4. otherwise the client IP from RemoteAddr. X-Forwarded-For is never used:
//     the client controls it.
//
// Paths 1, 2 and 4 do not allocate.
func sessionKey(w http.ResponseWriter, r *http.Request, setCookie bool) string {
	if v := cookieValue(r.Header, sessionCookie); v != "" {
		return v
	}
	if v := r.Header[headerSessionID]; len(v) > 0 && v[0] != "" {
		return v[0]
	}
	if setCookie {
		v := newRequestID() // 128 random bits, hex-encoded
		attrs := cookieAttrs
		if r.TLS != nil {
			attrs = cookieAttrsSecure
		}
		w.Header().Add("Set-Cookie", sessionCookie+"="+v+attrs)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: v})
		return v
	}
	return clientIP(r.RemoteAddr)
}

// cookieValue returns the value of the first valid cookie called name, with
// the same parsing rules as http.Request.Cookie but without allocating. It
// returns "" if there is no such cookie.
func cookieValue(h http.Header, name string) string {
	for _, line := range h["Cookie"] {
		for len(line) > 0 {
			var part string
			part, line, _ = strings.Cut(line, ";")
			part = textproto.TrimString(part)
			if part == "" {
				continue
			}
			n, v, _ := strings.Cut(part, "=")
			if textproto.TrimString(n) != name {
				continue
			}
			if len(v) > 1 && v[0] == '"' && v[len(v)-1] == '"' {
				v = v[1 : len(v)-1]
			}
			if validCookieValue(v) {
				return v
			}
		}
	}
	return ""
}

// validCookieValue mirrors net/http's validCookieValueByte check.
func validCookieValue(v string) bool {
	for i := 0; i < len(v); i++ {
		if b := v[i]; b < 0x20 || b >= 0x7f || b == '"' || b == ';' || b == '\\' {
			return false
		}
	}
	return true
}

// clientIP strips the port from a RemoteAddr. If it has no port, it is
// returned unchanged.
func clientIP(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}

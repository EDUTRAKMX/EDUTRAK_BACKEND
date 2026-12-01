package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func csrfTarget(hit *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*hit++
		w.WriteHeader(http.StatusNoContent)
	})
}

func csrfRequest(method string, hdr map[string][]string) *http.Request {
	r := httptest.NewRequest(method, "/api/auth/refresh", nil)
	for k, vs := range hdr {
		for _, v := range vs {
			r.Header.Add(k, v)
		}
	}
	return r
}

func TestRequireWebOrigin(t *testing.T) {
	const origin = "https://app.example.edu"
	ok := map[string][]string{"Origin": {origin}, WebClientHeader: {WebClientValue}}
	with := func(k string, v []string) map[string][]string {
		m := map[string][]string{}
		for kk, vv := range ok {
			m[kk] = vv
		}
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
		return m
	}

	tests := []struct {
		name     string
		allowed  []string
		hdr      map[string][]string
		wantCode int
		wantErr  string
	}{
		{"allowed origin and header", []string{origin}, ok, 204, ""},
		{"one of several allowed origins", []string{"https://other.example.edu", origin}, ok, 204, ""},
		{"missing Origin", []string{origin}, with("Origin", nil), 403, "csrf_origin_rejected"},
		{"Origin null", []string{origin}, with("Origin", []string{"null"}), 403, "csrf_origin_rejected"},
		{"unlisted Origin", []string{origin}, with("Origin", []string{"https://evil.example.com"}), 403, "csrf_origin_rejected"},
		{"origin that merely contains the allowed one", []string{origin}, with("Origin", []string{"https://app.example.edu.evil.com"}), 403, "csrf_origin_rejected"},
		{"origin that ends with the allowed one", []string{origin}, with("Origin", []string{"https://evilapp.example.edu"}), 403, "csrf_origin_rejected"},
		{"duplicated Origin", []string{origin}, with("Origin", []string{origin, origin}), 403, "csrf_origin_rejected"},
		{"missing custom header", []string{origin}, with(WebClientHeader, nil), 403, "csrf_header_required"},
		{"wrong custom header value", []string{origin}, with(WebClientHeader, []string{"app"}), 403, "csrf_header_required"},
		{"empty allow-list", nil, ok, 403, "csrf_origin_rejected"},
		// The origin is checked first, so a hostile page cannot learn anything from the header rule.
		{"both wrong reports the origin", []string{origin}, map[string][]string{"Origin": {"null"}}, 403, "csrf_origin_rejected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hit := 0
			w := httptest.NewRecorder()
			RequireWebOrigin(tt.allowed, csrfTarget(&hit)).ServeHTTP(w, csrfRequest("POST", tt.hdr))
			if w.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantCode, w.Body)
			}
			if tt.wantCode == 204 && hit != 1 {
				t.Fatal("handler not reached")
			}
			if tt.wantCode != 204 {
				if hit != 0 {
					t.Fatal("handler reached despite rejection")
				}
				if !strings.Contains(w.Body.String(), tt.wantErr) {
					t.Fatalf("body %q lacks %q", w.Body, tt.wantErr)
				}
			}
		})
	}
}

func TestCORSWithCredentials(t *testing.T) {
	const web, other = "https://app.example.edu", "https://other.example.edu"
	h := CORSWithCredentials([]string{web, other}, []string{web}, JSONFallback(apiMux()))

	get := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/ping", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	t.Run("credentials only for the credentialed origin, and the origin is echoed exactly", func(t *testing.T) {
		w := get(web)
		if w.Header().Get("Access-Control-Allow-Origin") != web || w.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("headers = %v", w.Header())
		}
		w = get(other)
		if w.Header().Get("Access-Control-Allow-Origin") != other || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("a CORS-only origin must not receive credentials: %v", w.Header())
		}
	})
	t.Run("an origin outside the CORS list gets nothing even if it is in the credential list", func(t *testing.T) {
		only := CORSWithCredentials([]string{web}, []string{web, "https://ghost.example.edu"}, JSONFallback(apiMux()))
		r := httptest.NewRequest("GET", "/api/ping", nil)
		r.Header.Set("Origin", "https://ghost.example.edu")
		w := httptest.NewRecorder()
		only.ServeHTTP(w, r)
		if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("headers = %v", w.Header())
		}
	})
	t.Run("wildcard is never produced", func(t *testing.T) {
		for _, o := range []string{web, other, "https://evil.example.com", "null"} {
			if get(o).Header().Get("Access-Control-Allow-Origin") == "*" {
				t.Fatalf("wildcard for %q", o)
			}
		}
	})
	t.Run("preflight allows the custom CSRF header and credentials only for the credentialed origin", func(t *testing.T) {
		pre := func(origin string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("OPTIONS", "/api/auth/refresh", nil)
			r.Header.Set("Origin", origin)
			r.Header.Set("Access-Control-Request-Method", "POST")
			r.Header.Set("Access-Control-Request-Headers", "x-edutrak-client")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w
		}
		w := pre(web)
		if w.Code != 204 || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), WebClientHeader) ||
			w.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatalf("preflight = %d %v", w.Code, w.Header())
		}
		if w := pre(other); w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatal("credentials must not be granted to a CORS-only origin")
		}
		if w := pre("https://evil.example.com"); w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("hostile preflight = %d %v", w.Code, w.Header())
		}
	})
	t.Run("no CORS origins means no CORS headers, whatever the credential list says", func(t *testing.T) {
		same := CORSWithCredentials(nil, []string{web}, JSONFallback(apiMux()))
		r := httptest.NewRequest("GET", "/api/ping", nil)
		r.Header.Set("Origin", web)
		w := httptest.NewRecorder()
		same.ServeHTTP(w, r)
		if len(w.Header().Values("Access-Control-Allow-Origin")) != 0 || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("headers = %v", w.Header())
		}
	})
}

package httpx

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The access log must never contain credentials: not the refresh cookie, not the Authorization header, not
// a token or password that a client puts in the query string, and not what a handler sets in Set-Cookie.
func TestAccessLogNeverRecordsCredentials(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/refresh", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "__Secure-edutrak_refresh", Value: "SECRET-NEW-REFRESH-TOKEN", HttpOnly: true})
		JSON(w, 200, map[string]string{"access_token": "SECRET-ACCESS-JWT"})
	})
	h := Base(log, JSONFallback(mux))

	r := httptest.NewRequest("POST", "/api/auth/refresh?refresh_token=SECRET-QUERY-TOKEN&password=SECRET-PASSWORD", strings.NewReader(`{"password":"SECRET-BODY-PASSWORD"}`))
	r.Header.Set("Cookie", "__Secure-edutrak_refresh=SECRET-COOKIE-TOKEN")
	r.Header.Set("Authorization", "Bearer SECRET-BEARER-TOKEN")
	r.Header.Set("Origin", "https://app.example.edu")
	h.ServeHTTP(httptest.NewRecorder(), r)

	out := buf.String()
	if !strings.Contains(out, "path=/api/auth/refresh") || !strings.Contains(out, "status=200") {
		t.Fatalf("access log is missing its normal fields: %q", out)
	}
	if strings.Contains(out, "SECRET") {
		t.Fatalf("the access log leaked a credential: %q", out)
	}
}

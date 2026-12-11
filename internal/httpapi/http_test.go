package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalRequestRejectsCrossSiteAndDNSRebinding(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/api/health", nil)
	r.RemoteAddr = "127.0.0.1:12345"
	if !LocalRequest(r) {
		t.Fatal("valid loopback request blocked")
	}
	r.Header.Set("Origin", "https://other.example")
	if LocalRequest(r) {
		t.Fatal("cross-site origin allowed")
	}
	r.Header.Del("Origin")
	r.Host = "evil.example"
	if LocalRequest(r) {
		t.Fatal("DNS rebind allowed")
	}
	r.Host = "127.0.0.1:8765"
	r.RemoteAddr = "203.0.113.1:4567"
	if LocalRequest(r) {
		t.Fatal("non-local peer allowed")
	}
}

func TestDecodePatchValidation(t *testing.T) {
	for _, tt := range []struct {
		name, body, mime string
		ok               bool
	}{
		{"object", "{}", "application/json", true},
		{"whitespace", "{\"a\":1} \n\t", "application/json; charset=utf-8", true},
		{"second object", "{} {}", "application/json", false},
		{"second value", "{} false", "application/json", false},
		{"trailing junk", "{} {", "application/json", false},
		{"array", "[]", "application/json", false},
		{"null", "null", "application/json", false},
		{"mime", "{}", "text/plain", false},
		{"size", "{\"x\":\"" + strings.Repeat("a", 65536) + "\"}", "application/json", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPatch, "http://127.0.0.1:8765/api/settings", strings.NewReader(tt.body))
			r.Header.Set("Content-Type", tt.mime)
			_, err := DecodePatch(r)
			if (err == nil) != tt.ok {
				t.Fatalf("error: %v, want valid %t", err, tt.ok)
			}
		})
	}
}

func TestHeadersAndErrorShape(t *testing.T) {
	handler := SecureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { WriteError(w, http.StatusForbidden, "forbidden") }))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/", nil))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"error":"forbidden"`) {
		t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"Cache-Control", "X-Frame-Options", "X-Content-Type-Options", "Content-Security-Policy", "Referrer-Policy"} {
		if w.Header().Get(name) == "" {
			t.Fatalf("missing header %s", name)
		}
	}
}

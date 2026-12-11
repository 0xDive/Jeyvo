package webdav

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestValidateFolderRejectsUnsafeURLs(t *testing.T) {
	invalid := []string{
		"http://example.org/dav", "https://user:pass@example.org/dav",
		"https://example.org/dav?token=secret", "https://example.org/dav#part",
		"https://example.org/dav/../secret", "https://example.org/dav/%2e%2e/secret",
		"https://example.org/dav/%2fetc", "https://example.org/dav\\evil",
		"https://example.org/dav\nInjected: yes",
	}
	for _, value := range invalid {
		if err := ValidateFolder(value); err == nil {
			t.Errorf("accepted unsafe WebDAV base %q", value)
		}
	}
	if err := ValidateFolder("https://example.org/backups/jeyvo"); err != nil {
		t.Fatalf("safe HTTPS URL rejected: %v", err)
	}
}

func TestVerifiedUploadIsIdempotentAndRejectsChangedRemoteObject(t *testing.T) {
	var mu sync.Mutex
	objects := make(map[string][]byte)
	puts := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dav/objects/test" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			raw, ok := objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(raw)
		case http.MethodPut:
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing conditional upload header")
			}
			puts++
			objects[r.URL.Path] = []byte("hello")
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL+"/dav", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := client.SendVerified(context.Background(), "objects/test", []byte("hello")); err != nil {
			t.Fatal(err)
		}
	}
	if puts != 1 {
		t.Fatalf("upload repeated for identical content: %d", puts)
	}
	mu.Lock()
	objects["/dav/objects/test"] = []byte("tampered")
	mu.Unlock()
	if err := client.SendVerified(context.Background(), "objects/test", []byte("hello")); err == nil {
		t.Fatal("accepted conflicting remote object")
	}
	for _, path := range []string{"../private", "objects//secret", "objects/./secret"} {
		if _, _, err := client.Send(context.Background(), http.MethodGet, path, nil); err == nil {
			t.Errorf("accepted unsafe WebDAV child path %q", path)
		}
	}
}

func TestWebDAVDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://not-the-webdav-server.example/secret")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL+"/dav", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	raw, status, err := client.Send(context.Background(), http.MethodGet, "objects/test", nil)
	if err != nil || status != http.StatusFound || !bytes.Equal(raw, nil) {
		t.Fatalf("redirect was not returned verbatim: status=%d body=%q err=%v", status, raw, err)
	}
}

package hlsclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/segments"
)

func TestFetchByteRanges(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		content string
		rangeAt int64
		wantErr error
	}{
		{name: "valid", status: 206, content: "bytes 10-13/24", rangeAt: 10},
		{name: "wrong start", status: 206, content: "bytes 9-12/24", rangeAt: 10, wantErr: segments.ErrCorruptSegment},
		{name: "wrong total", status: 206, content: "bytes 10-13/13", rangeAt: 10, wantErr: segments.ErrCorruptSegment},
		{name: "ignored range", status: 200, rangeAt: 10, wantErr: segments.ErrCorruptSegment},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Range"); got != "bytes=10-13" {
					t.Errorf("incorrect range: %s", got)
				}
				w.Header().Set("Content-Range", tc.content)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "abcd")
			}))
			defer srv.Close()
			data, err := Fetch(context.Background(), srv.Client(), srv.URL, "", &ByteRange{Offset: tc.rangeAt, Length: 4}, 10)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && !bytes.Equal(data, []byte("abcd"))) {
				t.Fatalf("Fetch = %q, %v; expected %v", data, err, tc.wantErr)
			}
		})
	}
}

func TestFetchRejectsInvalidRequestsAndPartialResponses(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "https://user:password@example.com/manifest", "javascript:alert(1)"} {
		if _, err := Fetch(context.Background(), http.DefaultClient, u, "", nil, 20); err == nil {
			t.Fatalf("accepted unsafe URL %q", u)
		}
	}
	for _, br := range []*ByteRange{{Offset: -1, Length: 10}, {Offset: 9, Length: 0}, {Offset: 1<<63 - 10, Length: 20}} {
		if _, err := Fetch(context.Background(), http.DefaultClient, "http://127.0.0.1", "", br, 20); !errors.Is(err, segments.ErrCorruptSegment) {
			t.Fatalf("range %+v: expected segment corruption, got %v", br, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "data")
	}))
	defer server.Close()
	if _, err := Fetch(context.Background(), server.Client(), server.URL, "", nil, 20); !errors.Is(err, segments.ErrCorruptSegment) {
		t.Fatalf("unsolicited 206 must not be accepted: %v", err)
	}
}

func TestFetchSegmentRetriesVerificationBeforeCommitting(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		_, _ = fmt.Fprint(w, "segment", n)
	}))
	defer srv.Close()
	verify := func(raw []byte) ([]byte, error) {
		if string(raw) == "segment1" {
			return nil, fmt.Errorf("%w: truncated", segments.ErrCorruptSegment)
		}
		return raw, nil
	}
	got, retries, err := FetchSegment(context.Background(), srv.Client(), srv.URL, "", nil, verify)
	if err != nil || string(got) != "segment2" || count.Load() != 2 || retries != 1 {
		t.Fatalf("result=%q retries=%d count=%d err=%v", got, retries, count.Load(), err)
	}
}

func TestFetchSegmentDoesNotRetryUnauthorizedOrUnrelatedHTTP2(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   bool
	}{
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
		{http.StatusNotFound, true},
		{http.StatusServiceUnavailable, true},
	} {
		if Retryable(&HTTPError{Code: tc.status}) != tc.want {
			t.Fatalf("unexpected retry classification HTTP %d", tc.status)
		}
	}
	if Retryable(errors.New("http2: bogus frame size")) || Retryable(context.Canceled) {
		t.Fatal("protocol violations and cancellation are not retryable")
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer srv.Close()
	_, retries, err := FetchSegment(context.Background(), srv.Client(), srv.URL, "", nil, nil)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Code != 403 || calls.Load() != 1 || retries != 0 {
		t.Fatalf("unexpected auth retry: %v (%d calls, %d retries)", err, calls.Load(), retries)
	}
}

func TestFetchManifestCancelledBetweenRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		w.WriteHeader(503)
	}))
	defer srv.Close()
	done := make(chan error, 1)
	go func() {
		_, err := FetchManifest(ctx, srv.Client(), srv.URL, "")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("manifest request never reached server")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("FetchManifest returned %v after cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("manifest retry did not honor cancellation")
	}
}

func TestFetchEnforcesResponseLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("a", 1024))
	}))
	defer srv.Close()
	if _, err := Fetch(context.Background(), srv.Client(), srv.URL, "", nil, 128); err == nil {
		t.Fatal("response larger than limit must be rejected")
	}
}

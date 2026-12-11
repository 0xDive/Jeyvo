package hlsclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/segments"
)

// Retryable reports known transient CDN and transport failures, not auth
// errors or an arbitrary HTTP/2 protocol error.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, segments.ErrCorruptSegment) {
		return true
	}
	var status *HTTPError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusNotFound, http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			return true
		default:
			return status.Code >= 500 && status.Code <= 599
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, net.ErrClosed) {
		return true
	}
	// net/http's HTTP/2 transport may return unexported errors which do not
	// implement net.Error. Recognize only connection-draining failures.
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "http2: server sent goaway") ||
		strings.Contains(s, "http2: client connection lost") ||
		(strings.Contains(s, "stream error:") && strings.Contains(s, "refused_stream"))
}

// FetchManifest retries transient failures, but leaves 401/403 untouched so
// the caller can refresh platform-specific signed URLs.
func FetchManifest(ctx context.Context, client *http.Client, rawURL, referer string) ([]byte, error) {
	data, _, err := fetchWithRetry(ctx, client, rawURL, referer, nil, MaxManifestBytes, nil)
	return data, err
}

// FetchSegment retries verified, complete segments only. The callback is
// executed inside the retry loop so a corrupt HTTP 200 is never committed.
// retries counts additional attempts, including when the final attempt fails.
func FetchSegment(ctx context.Context, client *http.Client, rawURL, referer string, br *ByteRange, verify func([]byte) ([]byte, error)) ([]byte, int, error) {
	return fetchWithRetry(ctx, client, rawURL, referer, br, MaxSegmentBytes, verify)
}

func fetchWithRetry(ctx context.Context, client *http.Client, rawURL, referer string, br *ByteRange, limit int64, verify func([]byte) ([]byte, error)) ([]byte, int, error) {
	var last error
	retries := 0
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, retries, err
		}
		if attempt > 0 {
			retries++
		}
		data, err := Fetch(ctx, client, rawURL, referer, br, limit)
		if err == nil && verify != nil {
			data, err = verify(data)
		}
		if err == nil {
			return data, retries, nil
		}
		last = err
		if attempt == 2 || !Retryable(err) {
			break
		}
		if err := pause(ctx, time.Duration(250<<attempt)*time.Millisecond); err != nil {
			return nil, retries, err
		}
	}
	return nil, retries, last
}

func pause(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

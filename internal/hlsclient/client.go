// Package hlsclient implements bounded HTTP access to HLS manifests, media
// segments, byte ranges, and encryption keys. It does not manage recordings,
// persisted checkpoints, or platform-specific stream URLs.
package hlsclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/segments"
)

const (
	MaxManifestBytes int64 = 5 << 20
	MaxSegmentBytes  int64 = 128 << 20
	requestTimeout         = 45 * time.Second
)

type ByteRange struct {
	Length int64
	Offset int64
}

type HTTPError struct{ Code int }

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

// Fetch reads one bounded HTTP resource. A 206 response must match the
// requested byte range exactly, and a request without Range rejects 206.
func Fetch(ctx context.Context, client *http.Client, rawURL, referer string, br *ByteRange, limit int64) ([]byte, error) {
	if err := validateURL(rawURL); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("HLS HTTP client is nil")
	}
	if limit <= 0 {
		return nil, errors.New("HLS response limit must be positive")
	}
	if br != nil && !validRange(br) {
		return nil, fmt.Errorf("%w: invalid HLS byte range", segments.ErrCorruptSegment)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Jeyvo; +local-recording)")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if br != nil {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", br.Offset, br.Offset+br.Length-1))
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, &HTTPError{Code: resp.StatusCode}
	}
	if br == nil && resp.StatusCode == http.StatusPartialContent {
		return nil, fmt.Errorf("%w: unsolicited partial HTTP 206", segments.ErrCorruptSegment)
	}
	if br != nil && resp.StatusCode == http.StatusPartialContent && !ContentRangeMatches(resp.Header.Get("Content-Range"), br) {
		return nil, fmt.Errorf("%w: HLS Content-Range does not match request", segments.ErrCorruptSegment)
	}
	if br != nil && resp.StatusCode != http.StatusPartialContent && br.Offset != 0 {
		return nil, fmt.Errorf("%w: server ignored HLS Range request", segments.ErrCorruptSegment)
	}
	if br != nil && br.Length < limit {
		limit = br.Length
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("HLS response exceeds size limit")
	}
	if br != nil && int64(len(data)) != br.Length {
		return nil, fmt.Errorf("incomplete HLS segment: %d of %d: %w", len(data), br.Length, io.ErrUnexpectedEOF)
	}
	return data, nil
}

func validateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("expected an http:// or https:// URL")
	}
	if len(raw) > 4096 {
		return errors.New("HLS URL is too long")
	}
	return nil
}

func validRange(r *ByteRange) bool {
	const maxInt64 = int64(^uint64(0) >> 1)
	return r != nil && r.Offset >= 0 && r.Length > 0 && r.Offset <= maxInt64-r.Length
}

// ContentRangeMatches enforces inclusive HTTP Content-Range semantics and
// verifies that the declared resource length is consistent with the range.
func ContentRangeMatches(raw string, expected *ByteRange) bool {
	if !validRange(expected) {
		return false
	}
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(raw), "bytes ") {
		return false
	}
	fields := strings.SplitN(strings.TrimSpace(raw[len("bytes "):]), "/", 2)
	if len(fields) != 2 {
		return false
	}
	ends := strings.SplitN(fields[0], "-", 2)
	if len(ends) != 2 {
		return false
	}
	first, errFirst := strconv.ParseInt(strings.TrimSpace(ends[0]), 10, 64)
	last, errLast := strconv.ParseInt(strings.TrimSpace(ends[1]), 10, 64)
	if errFirst != nil || errLast != nil || first != expected.Offset || last != expected.Offset+expected.Length-1 {
		return false
	}
	if fields[1] != "*" {
		total, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || total <= last {
			return false
		}
	}
	return true
}

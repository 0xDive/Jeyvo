package app

import (
	"context"
	"errors"
	"net/http"

	"github.com/0xDive/jeyvo/internal/hlsclient"
)

// The recording layer owns retry metrics and signed-URL refresh policy;
// the independent HTTP client owns retries, ranges, and error classification.
type hlsHTTPError = hlsclient.HTTPError

func isHLSAuthorizationFailure(err error) bool {
	var status *hlsHTTPError
	return errors.As(err, &status) && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden)
}

func retryableSegmentError(err error) bool { return hlsclient.Retryable(err) }

func getSegmentWithRetry(ctx context.Context, client *http.Client, seg Segment, referer string, tracker *segmentContinuity, verify ...func([]byte) ([]byte, error)) ([]byte, error) {
	var check func([]byte) ([]byte, error)
	if len(verify) > 0 {
		check = verify[0]
	}
	data, retries, err := hlsclient.FetchSegment(ctx, client, seg.URL, referer, seg.Range, check)
	if tracker != nil {
		tracker.retries += uint64(retries)
		if err == nil && retries > 0 {
			tracker.recovered++
		}
	}
	return data, err
}

func contentRangeMatches(raw string, expected *ByteRange) bool {
	return hlsclient.ContentRangeMatches(raw, expected)
}

func getManifestWithRetry(ctx context.Context, client *http.Client, rawURL, referer string) ([]byte, error) {
	return hlsclient.FetchManifest(ctx, client, rawURL, referer)
}

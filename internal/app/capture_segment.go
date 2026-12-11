package app

import (
	"context"
	"fmt"
	"net/http"
)

// Canonicalize an authenticated, complete HLS media segment for a single
// container. TS bytes remain untouched; packed AAC loses only its verified
// per-segment ID3 transport clock metadata. A changed container is not
// appended to the previous capture file even if HTTP 200 was returned.
func decodeCaptureSegment(ctx context.Context, client *http.Client, seg Segment, referer string, raw []byte, container string) ([]byte, error) {
	data, _, err := decodeCaptureSegmentWithAudioClock(ctx, client, seg, referer, raw, container)
	return data, err
}

// The audio clock is metadata, not bytes to append to the ADTS source.
// Returning it alongside the successfully validated media ensures retries
// never checkpoint the timestamp of an earlier, corrupted HTTP response.
func decodeCaptureSegmentWithAudioClock(ctx context.Context, client *http.Client, seg Segment, referer string, raw []byte, container string) ([]byte, *uint64, error) {
	data, err := decryptSegment(ctx, client, seg, referer, raw)
	if err != nil {
		return nil, nil, err
	}
	if len(data) == 0 {
		return nil, nil, fmt.Errorf("%w: empty HLS segment", errCorruptSegment)
	}
	if seg.Map != nil {
		if container != "" && container != ".mp4" {
			return nil, nil, fmt.Errorf("%w: HLS container changed to fMP4", errDiscontinuity)
		}
		err := validateFMP4Fragment(data)
		return data, nil, err
	}
	if container == ".mp4" {
		return nil, nil, fmt.Errorf("%w: missing fMP4 map", errDiscontinuity)
	}
	if container == ".aac" && !isADTS(data) && !isPackedAAC(data) {
		return nil, nil, fmt.Errorf("%w: HLS container changed away from AAC", errDiscontinuity)
	}
	if isADTS(data) || isPackedAAC(data) {
		if container != "" && container != ".aac" {
			return nil, nil, fmt.Errorf("%w: HLS container changed to AAC", errDiscontinuity)
		}
		plain, clock, err := stripPackedAAC(data)
		return plain, clock, err
	}
	if container != "" && container != ".ts" {
		return nil, nil, fmt.Errorf("%w: HLS container changed to TS", errDiscontinuity)
	}
	err = validateTransportSegment(data)
	return data, nil, err
}

func isPackedAAC(data []byte) bool {
	return len(data) >= 3 && data[0] == 'I' && data[1] == 'D' && data[2] == '3'
}

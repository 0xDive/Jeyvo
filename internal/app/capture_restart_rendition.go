package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The two renditions may have DIFFERENT HLS media-sequence numbers and
// durations. Verify each against its own media playlist, never reuse the
// video's sequence or pretend that CDN playlist URL equality proves identity.
func verifyRestartRendition(ctx context.Context, client *http.Client, playlistURL, referer, pendingPath string) (segmentCheckpoint, error) {
	var empty segmentCheckpoint
	st, err := os.Lstat(pendingPath)
	if err != nil || !st.Mode().IsRegular() {
		return empty, errors.New("no regular pending source")
	}
	cp, err := loadSegmentCheckpoint(pendingPath)
	if err != nil || cp.Version != 2 || cp.Bytes > st.Size() || cp.LastSegmentBytes <= 0 ||
		cp.LastSegmentBytes > maxSegmentBytes || cp.UpdatedAt.IsZero() ||
		time.Since(cp.UpdatedAt) > 2*time.Minute || time.Until(cp.UpdatedAt) > 30*time.Second {
		return empty, errors.New("no fresh authenticated rendition checkpoint")
	}
	ext := captureSourceExtension(pendingPath)
	if (ext == ".ts" && (cp.Bytes < 188 || cp.Bytes%188 != 0)) || (ext == ".mp4" && cp.InitBytes == 0) || ext == "" {
		return empty, errors.New("invalid checkpoint container/size")
	}
	f, err := os.Open(pendingPath)
	if err != nil {
		return empty, err
	}
	opened, statErr := f.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		f.Close()
		return empty, errors.New("rendition file identity changed")
	}
	err = validateCheckpointTail(f, cp)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return empty, err
	}
	manifest, err := getManifestWithRetry(ctx, client, playlistURL, referer)
	if err != nil {
		return empty, err
	}
	p, err := parsePlaylist(manifest, playlistURL)
	if err != nil || p.Master || p.EndList {
		return empty, errors.New("current live media playlist unavailable")
	}
	for _, seg := range p.Segments {
		if seg.Sequence != cp.Sequence {
			continue
		}
		if seg.TwitchAd || (seg.Discontinuity && cp.TSRewrite == nil) || (seg.Map != nil) != (ext == ".mp4") {
			return empty, errors.New("HLS rendition changed epoch or container")
		}
		if ext == ".mp4" {
			init, err := getBytes(ctx, client, seg.Map.URI, referer, seg.Map.Range, liveDVRMaxInitBytes)
			if err != nil {
				return empty, err
			}
			sha := sha256.Sum256(init)
			if int64(len(init)) != cp.InitBytes || hex.EncodeToString(sha[:]) != cp.InitSHA256 {
				return empty, errors.New("HLS init changed since last checkpoint")
			}
		}
		var cdnAudioClock *uint64
		data, err := getSegmentWithRetry(ctx, client, seg, referer, nil, func(raw []byte) ([]byte, error) {
			decoded, clock, decodeErr := decodeCaptureSegmentWithAudioClock(ctx, client, seg, referer, raw, ext)
			if decodeErr == nil {
				cdnAudioClock = clock
			}
			return decoded, decodeErr
		})
		if err != nil {
			return empty, err
		}
		// ADTS bytes contain no timestamps after ID3 stripping. The hash
		// alone cannot prove that the remote segment belongs to the same
		// 90 kHz audio clock epoch. Match the original PRIV timestamp too.
		if cp.PackedAudioLastClock != nil && (cdnAudioClock == nil || *cdnAudioClock != *cp.PackedAudioLastClock) {
			return empty, errors.New("CDN packed AAC clock differs from confirmed checkpoint")
		}
		if cp.TSRewrite != nil {
			data, err = applyTSRewrite(data, cp.TSRewrite)
			if err != nil {
				return empty, fmt.Errorf("TS rewrite validation: %w", err)
			}
		}
		sha := sha256.Sum256(data)
		if int64(len(data)) != cp.LastSegmentBytes || hex.EncodeToString(sha[:]) != cp.LastSegmentSHA256 {
			return empty, errors.New("CDN rendition differs from confirmed disk segment")
		}
		return cp, nil
	}
	return empty, fmt.Errorf("last rendition segment %d expired from playlist", cp.Sequence)
}

// Validates both independent tracks; only the video checkpoint is returned
// for the primary timeline. Audio restarts from its own checkpoint and cursor.
func verifyRestartPair(ctx context.Context, client *http.Client, info StreamInfo, ch Channel, rec Record) (segmentCheckpoint, error) {
	var empty segmentCheckpoint
	if !info.Live || rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) || len(rec.Files) == 0 ||
		rec.SourceHasSeparateAudio != (info.AudioURL != "") {
		return empty, errors.New("capture rendition layout changed")
	}
	index := len(rec.Files)
	videoPath, err := findPendingCapture(rec.OutputStem, index)
	if err != nil || videoPath == "" || filepath.Clean(rec.Files[index-1].Path) != videoPath || captureSourceExtension(videoPath) == ".aac" {
		return empty, errors.New("last video source is not the expected active part")
	}
	videoCP, err := verifyRestartRendition(ctx, client, info.MediaURL, ch.URL, videoPath)
	if err != nil {
		return empty, fmt.Errorf("video: %w", err)
	}
	if rec.SourceHasSeparateAudio {
		audioPath, err := findPendingCapture(rec.OutputStem+".audio", index)
		if err != nil || audioPath == "" {
			return empty, errors.New("matching pending audio source missing")
		}
		if _, err := verifyRestartRendition(ctx, client, info.AudioURL, ch.URL, audioPath); err != nil {
			return empty, fmt.Errorf("audio: %w", err)
		}
	}
	return videoCP, nil
}

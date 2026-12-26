package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/capturestore"
	"github.com/0xDive/jeyvo/internal/media"
)

var errStalled = errors.New("в HLS не появлялись новые сегменты")
var errDiscontinuity = errors.New("HLS изменил параметры дорожек или discontinuity")
var errHLSSequenceReset = errors.New("HLS источник сбросил последовательность сегментов")

type CaptureResult struct {
	Sources  []Part
	Part     Part
	Ended    bool
	Segments int
	// BoundaryReason identifies the MEDIA reason for sealing a capture part.
	// It is not a file-size limit; 64-bit files can grow beyond 4 GiB.
	BoundaryReason string
	// ResumeReady means a recoverable network interruption preserved the same
	// checkpointed TS path; the manager must not advance the part number.
	ResumeReady bool
	// InitRenewals counts URL/range refreshes that did not change the actual
	// initialization bytes, so they did not needlessly split the recording.
	InitRenewals int
	// HLS discontinuity markers proven to be byte-for-byte compatible TS seams.
	SeamlessDiscontinuities     int
	ReclockedDiscontinuities    int
	FMP4SeamlessDiscontinuities int
	// Publication failures are visible in diagnostics but never stop capture.
	SourcePublicationError string
	// Proven packed-AAC ID3 clock alignment for the final copy-only mux.
	AVSyncVerified     bool
	AVSyncDelayTrack   string
	AVSyncDelaySeconds float64
	AVSyncReason       string
	// The event log must explain *which* HLS segment was lost and why.
	// Descriptors/URLs are deliberately not included; they may be signed.
	MissingHLSDetails []MissingHLSDiagnostic
}

// MissingHLSDiagnostic is emitted when a segment is finally abandoned.
// It never carries a signed URL, key or actual media bytes.
type MissingHLSDiagnostic struct {
	Sequence   uint64
	Polls      int
	Waited     time.Duration
	Advertised bool
	Cause      string
}

// makeRecordStem reserves a readable destination name. Internal IDs are stored in
// the recording history, not exposed in everyday file names.
func makeRecordStem(settings Settings, ch Channel, info StreamInfo, now time.Time, recordID string) (string, error) {
	channelName := strings.TrimSpace(ch.Name)
	if channelName == "" {
		channelName = info.Author
	}
	if channelName == "" {
		channelName = "channel"
	}
	dir := recordingDayFolder(settings.RecordingsDir, channelName, now)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return "", err
	}
	title := strings.TrimSpace(info.Title)
	label := now.Format("2006-01-02_15-04-05") + " - " + safeName(channelName, 45)
	switch strings.ToLower(title) {
	case "", "live", "live stream", "прямой эфир", "стрим", "untitled":
		// Generic platform titles carry no useful information.
	default:
		label += " - " + safeName(title, 70)
	}
	for n := 1; n <= 999; n++ {
		name := label
		if n > 1 {
			name += fmt.Sprintf(" (%d)", n)
		}
		stem := filepath.Join(dir, name)
		if !outputStemInUse(stem) {
			return stem, nil
		}
	}
	return "", fmt.Errorf("слишком много записей с похожими именами: %s", label)
}

// recordingDayFolder is the single authority for output layout. The configured
// directory is a ROOT; channel and date are always appended by the application.
func recordingDayFolder(root, channel string, when time.Time) string {
	return filepath.Join(root, safeName(channel, 60), when.Format("2006-01-02"))
}

func workDirFor(stem string) string {
	return capturestore.WorkDir(stem)
}

func outputStemInUse(stem string) bool {
	if _, err := os.Stat(workDirFor(stem)); err == nil {
		return true
	}
	for _, ext := range []string{".ts", ".mp4", ".mov"} {
		if _, err := os.Stat(stem + ext); err == nil {
			return true
		}
	}
	return false
}

// capturePart downloads HLS segments and appends the original encoded bytes.
// It *does not* encode/transcode. MPEG-TS media produces .ts, CMAF fragments
// produce a fragmented .mp4 (init segment + moof/mdat fragments).
func capturePart(ctx context.Context, client *http.Client, info StreamInfo, ch Channel, settings Settings, stem string, partIndex int, seen map[uint64]bool, onProgress func(Part), onAd func(Segment), tracking ...*segmentContinuity) (result CaptureResult, retErr error) {
	if info.AudioURL != "" {
		return captureSeparatedPart(ctx, client, info, ch, settings, stem, partIndex, seen, onProgress, onAd, tracking...)
	}
	var file *os.File
	var tsSignature string
	var pendingPath, finalPath string
	var currentMap *MapInfo
	var currentInitHash [sha256.Size]byte
	var unsafePart bool
	var lastSeen = time.Now()
	var firstPoll = true
	var sequenceRegressionCount int
	var adBreakPending bool
	// A transient 404/5xx may be specific to one CDN edge. Keep its exact
	// descriptor and try it against refreshed manifests before processing any
	// newer bytes. Bounded retries prevent a permanently expired URL from
	// holding the live recorder hostage.
	var rescue *segmentRescue
	// A CDN can return a slightly older playlist for a few polls. Never
	// append a previously unseen *older* sequence after a newer committed
	// sequence (for example after attaching to an ongoing stream).
	var highestSeen uint64
	var hasSeen bool
	for seq, committed := range seen {
		if committed && (!hasSeen || seq > highestSeen) {
			highestSeen = seq
			hasSeen = true
		}
	}
	advanceSeen := func(seq uint64) {
		if !hasSeen || seq > highestSeen {
			highestSeen = seq
			hasSeen = true
		}
	}
	var lastSpaceCheck time.Time
	var manifestFailureSince time.Time
	var lastURLRefresh time.Time
	var pendingURLRenewal bool
	var liveSourcePublished bool
	var tsRewrite *TSRewriteState
	mediaURL := info.MediaURL
	// A new signed URL can be adopted without closing the existing TS writer.
	// Do not change the audio rendition of a running capture silently.
	refreshURL := func() bool {
		if len(tracking) == 0 || tracking[0] == nil || tracking[0].refreshStream == nil ||
			(!lastURLRefresh.IsZero() && time.Since(lastURLRefresh) < 2*time.Second) {
			return false
		}
		lastURLRefresh = time.Now()
		fresh, err := tracking[0].refreshStream(ctx)
		if err != nil || !fresh.Live || fresh.MediaURL == "" || fresh.AudioURL != info.AudioURL {
			return false
		}
		mediaURL = fresh.MediaURL
		pendingURLRenewal = true
		return true
	}
	pollInterval := 2 * time.Second
	defer func() {
		if file == nil {
			return
		}
		if result.Segments == 0 {
			_ = file.Close()
			// A lone init segment is NOT a recording, and has no recovery checkpoint.
			_ = os.Remove(pendingPath)
			result.Part = Part{}
			return
		}
		if err := file.Sync(); err != nil {
			unsafePart = true
			if retErr == nil {
				retErr = fmt.Errorf("sync HLS файла: %w", err)
			}
			result.Ended = false
		}
		if err := file.Close(); err != nil {
			unsafePart = true
			if retErr == nil {
				retErr = fmt.Errorf("close HLS файла: %w", err)
			}
			result.Ended = false
		}
		// A recoverable network interruption keeps this committed TS open for
		// the next capture attempt. No rename and no new part number.
		// A write/sync error is never interpreted as network recovery.
		result.ResumeReady = !unsafePart && captureSourceExtension(pendingPath) != "" &&
			(retErr != nil && (retryableSegmentError(retErr) || isHLSAuthorizationFailure(retErr) || errors.Is(retErr, errStalled) || (errors.Is(retErr, context.Canceled) && pairedCapturePause(ctx))))
		// Keep untrusted bytes in .part; never publish them as a complete file.
		if !unsafePart && !result.ResumeReady {
			if err := os.Rename(pendingPath, finalPath); err == nil {
				result.Part.Path = finalPath
			} else {
				result.Part.Path = pendingPath
				if retErr == nil {
					retErr = fmt.Errorf("rename HLS файла: %w", err)
				}
				result.Ended = false
			}
		} else {
			result.Part.Path = pendingPath
		}
		result.Part.BoundaryReason = result.BoundaryReason
		if len(tracking) > 0 && tracking[0] != nil {
			t := tracking[0]
			if result.ResumeReady {
				t.fastResumePath, t.fastResumeBytes = pendingPath, result.Part.Bytes
			} else {
				t.fastResumePath, t.fastResumeBytes = "", 0
			}
		}
		if onProgress != nil {
			onProgress(result.Part)
		}
	}()

	// Any previously checkpointed capture container is eligible for safe
	// reopening. A source with no verified V2 checkpoint is never appended.
	if previous, err := findPendingCapture(stem, partIndex); err != nil {
		return result, err
	} else if previous != "" {
		trusted := int64(-1)
		if len(tracking) > 0 && tracking[0] != nil && tracking[0].fastResumePath == previous {
			trusted = tracking[0].fastResumeBytes
		}
		var cp segmentCheckpoint
		file, result.Part, cp, err = resumeCaptureCheckpoint(stem, partIndex, trusted)
		if err != nil {
			return result, fmt.Errorf("cannot safely resume capture: %w", err)
		}
		pendingPath = result.Part.Path
		finalPath = strings.TrimSuffix(pendingPath, ".part")
		result.Segments = cp.Segments
		tsRewrite = cloneTSRewrite(cp.TSRewrite)
		if captureSourceExtension(pendingPath) == ".mp4" {
			// A newly signed EXT-X-MAP URL must be fetched and compared
			// against these authenticated init bytes before writing any media.
			if initDigest, err := hex.DecodeString(cp.InitSHA256); err == nil && len(initDigest) == sha256.Size {
				copy(currentInitHash[:], initDigest)
			}
		}
		if _, pubErr := publishCommittedCaptureSource(stem, partIndex, pendingPath); pubErr == nil {
			liveSourcePublished = true
		} else {
			result.SourcePublicationError = pubErr.Error()
		}
		seen[cp.Sequence] = true
		advanceSeen(cp.Sequence)
		firstPoll = false
		if len(tracking) > 0 && tracking[0] != nil {
			t := tracking[0]
			if !t.started || t.last < cp.Sequence {
				t.started, t.last = true, cp.Sequence
			}
			if t.missing < cp.Missing {
				t.missing = cp.Missing
			}
		}
		if onProgress != nil {
			onProgress(result.Part)
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		bytesManifest, err := getManifestWithRetry(ctx, client, mediaURL, ch.URL)
		if err != nil {
			// Keep the already-open stream file and its checkpoint during
			// short CDN 404/5xx/network failures. Sealing it here used to
			// generate extra parts even though no HLS discontinuity occurred.
			// An expired stream URL still goes back to the manager promptly;
			// do not retry an invalid 401/403 credential indefinitely.
			if file != nil && (retryableSegmentError(err) || isHLSAuthorizationFailure(err)) {
				if manifestFailureSince.IsZero() {
					manifestFailureSince = time.Now()
				}
				stallLimit := time.Duration(settings.StallTimeout) * time.Second
				if stallLimit <= 0 {
					stallLimit = 60 * time.Second
				}
				if isHLSAuthorizationFailure(err) || time.Since(manifestFailureSince) >= 4*time.Second {
					if refreshURL() {
						manifestFailureSince = time.Time{}
						continue
					}
				}
				if !isHLSAuthorizationFailure(err) && time.Since(lastSeen) < stallLimit {
					if !sleepContext(ctx, 750*time.Millisecond) {
						return result, ctx.Err()
					}
					continue
				}
			}
			return result, err
		}
		manifestFailureSince = time.Time{}
		p, err := parsePlaylist(bytesManifest, mediaURL)
		if err != nil {
			return result, err
		}
		if p.Master {
			return result, errors.New("ожидался HLS media playlist")
		}
		// A successful platform probe is not evidence the new URL works.
		// Announce recovery only after the media playlist was really fetched
		// and parsed. A failed renewal must never inflate monitoring counters.
		if pendingURLRenewal {
			pendingURLRenewal = false
			if tracking[0].onURLRenewed != nil {
				tracking[0].onURLRenewed()
			}
		}
		if p.TargetDuration > 0 {
			pollInterval = p.TargetDuration / 2
			if pollInterval < time.Second {
				pollInterval = time.Second
			}
			if pollInterval > 6*time.Second {
				pollInterval = 6 * time.Second
			}
		}
		// Keep the beginning of a short, newly started broadcast.
		if firstPoll && len(seen) == 0 && !p.EndList {
			// The live-edge rule applies only to sliding live playlists.
			// An already-ended EVENT/VOD manifest is a complete archive;
			// trimming it to the last handful of fragments silently loses
			// hours of otherwise available recording data.
			p.Segments = initialLiveWindow(p.Segments)
		}
		firstPoll = false
		// After a platform restart the media sequence may jump from thousands
		// back to zero. Without detecting it, the old `seen` cursor discards
		// every new segment until the capture stalls. Require three successive
		// regressed playlists to distinguish a restart from one stale CDN edge.
		if len(tracking) > 0 && tracking[0] != nil && tracking[0].started && len(p.Segments) > 0 {
			newest := p.Segments[len(p.Segments)-1].Sequence
			if tracking[0].last > newest && tracking[0].last-newest > 6 {
				sequenceRegressionCount++
				if sequenceRegressionCount >= 3 {
					return result, errHLSSequenceReset
				}
				// Do not write speculative old-sequence bytes into the
				// existing TS/fMP4 file while confirming a real reset.
				p.Segments = nil
				p.EndList = false // stale CDN ENDLIST must not terminate capture
			} else {
				sequenceRegressionCount = 0
			}
		}
		// A stale ENDLIST is not proof that the live stream has finished.
		// Keep polling until the manifest catches up or the stall watchdog fires.
		if p.EndList && hasSeen && len(p.Segments) > 0 && p.Segments[len(p.Segments)-1].Sequence < highestSeen {
			p.EndList = false
		}
		segments := p.Segments
		rescueAdvertised := false
		if rescue != nil {
			updated := rescue.segment
			for _, candidate := range p.Segments {
				if candidate.Sequence == rescue.segment.Sequence {
					rescueAdvertised = true
					// Signed URLs can rotate without changing the sequence.
					updated = candidate
					break
				}
			}
			rescue.segment = updated
			segments = append([]Segment{updated}, p.Segments...)
		}
		stalledOnRescue := false
		for _, seg := range segments {
			if seen[seg.Sequence] || (hasSeen && seg.Sequence <= highestSeen) {
				continue
			}
			var counter *segmentContinuity
			if len(tracking) > 0 {
				counter = tracking[0]
			}
			// Ad markers live in the media manifest. Never download or write
			// flagged preroll/midroll segments. Persist the sequence number to
			// avoid accidentally writing the same ad after a playlist reload.
			if settings.TwitchSkipAds && seg.TwitchAd {
				seen[seg.Sequence] = true
				advanceSeen(seg.Sequence)
				if counter != nil {
					counter.observeAd(seg.Sequence)
				}
				if file != nil {
					adBreakPending = true
				}
				lastSeen = time.Now() // the live playlist is progressing during a preroll
				if onAd != nil {
					onAd(seg)
				}
				continue
			}
			// Midroll ads introduce a media timeline gap. Do not concatenate
			// unrelated fMP4 or TS parts across that gap: close the current
			// part and reopen a fresh one on the next iteration.
			if file != nil && adBreakPending {
				result.BoundaryReason = "filtered_ad_gap"
				return result, errDiscontinuity
			}
			// Do not split on the manifest's DISCONTINUITY tag alone.
			// For MPEG-TS, check the actual PSI, packet counters and clocks
			// after the new segment has been downloaded and validated.
			needsSeamValidation := file != nil && seg.Discontinuity
			// After a process restart the previous signed init URL is
			// unavailable. Authenticate the new map against the checkpoint
			// before letting the first media fragment extend this fMP4.
			if file != nil && captureSourceExtension(pendingPath) == ".mp4" && currentMap == nil {
				if seg.Map == nil {
					result.BoundaryReason = "container_changed"
					return result, errDiscontinuity
				}
				freshInit, initErr := getBytes(ctx, client, seg.Map.URI, ch.URL, seg.Map.Range, liveDVRMaxInitBytes)
				if initErr != nil {
					return result, initErr
				}
				cp, cpErr := loadSegmentCheckpoint(pendingPath)
				if cpErr != nil || int64(len(freshInit)) != cp.InitBytes || sha256.Sum256(freshInit) != currentInitHash {
					result.BoundaryReason = "fmp4_init_changed"
					return result, errDiscontinuity
				}
				currentMap = copyHLSMap(seg.Map)
			}
			if file != nil && ((seg.Map == nil) != (currentMap == nil)) {
				result.BoundaryReason = "container_changed"
				return result, errDiscontinuity
			}
			if file != nil && seg.Map != nil && !sameHLSMap(*currentMap, *seg.Map) {
				// EXT-X-MAP URI can rotate when a CDN renews signed URLs.
				// URI inequality is NOT proof of a new codec/configuration.
				// Compare the actual init bytes before deciding to start a
				// second MP4: repeated hourly URL renewal used to create
				// unnecessary multi-gigabyte parts during long streams.
				freshInit, initErr := getBytes(ctx, client, seg.Map.URI, ch.URL, seg.Map.Range, liveDVRMaxInitBytes)
				if initErr != nil {
					return result, fmt.Errorf("повторная загрузка HLS init: %w", initErr)
				}
				if len(freshInit) == 0 {
					return result, errors.New("обновлённый HLS init пуст")
				}
				if sha256.Sum256(freshInit) != currentInitHash {
					result.BoundaryReason = "fmp4_init_changed"
					return result, errDiscontinuity
				}
				currentMap = copyHLSMap(seg.Map)
				result.InitRenewals++
			}
			if seg.Key.Method != "" && seg.Key.Method != "NONE" && seg.Key.Method != "AES-128" {
				return result, fmt.Errorf("неподдерживаемое шифрование: %s", seg.Key.Method)
			}
			if time.Since(lastSpaceCheck) > 10*time.Second {
				if err := requireDiskSpace(filepath.Dir(stem), settings.MinFreeGB, availableDiskSpace); err != nil {
					return result, err
				}
				lastSpaceCheck = time.Now()
			}
			previousRecovered := uint64(0)
			if counter != nil {
				previousRecovered = counter.recovered
			}
			var packedClock *uint64
			data, err := getSegmentWithRetry(ctx, client, seg, ch.URL, counter, func(raw []byte) ([]byte, error) {
				decoded, clock, decodeErr := decodeCaptureSegmentWithAudioClock(ctx, client, seg, ch.URL, raw, captureSourceExtension(pendingPath))
				if decodeErr == nil {
					packedClock = clock
				}
				return decoded, decodeErr
			})
			if err != nil {
				if !retryableSegmentError(err) {
					// Renew an expired segment/key token *in place*. The next
					// manifest poll will use a new descriptor for this sequence.
					if isHLSAuthorizationFailure(err) && refreshURL() {
						rescue = &segmentRescue{segment: seg, since: time.Now()}
						stalledOnRescue = true
						break
					}
					return result, err
				}
				if rescue == nil || rescue.segment.Sequence != seg.Sequence {
					rescue = &segmentRescue{segment: seg, since: time.Now()}
				}
				rescue.polls++
				// A genuinely live playlist may still serve this segment on a
				// different CDN edge. Do not abandon it after just five polls.
				// Use the longer manager recovery window while it is advertised;
				// after it disappears or ENDLIST arrives use the short bounded
				// grace period and accurately record a permanent loss.
				advertised := rescueAdvertised
				for _, candidate := range p.Segments {
					if candidate.Sequence == seg.Sequence {
						advertised = true
						break
					}
				}
				limit, pollsExceeded := segmentRescuePolicy(advertised, p.EndList, settings.MaxUncertain, rescue.polls)
				// An old signed HLS descriptor may keep returning 404 while a
				// freshly probed playlist points to a healthy CDN edge. Retry
				// resolution *without* discarding the pending sequence.
				if rescue.polls >= 2 && rescue.polls%3 == 2 && !p.EndList {
					_ = refreshURL()
				}
				if time.Since(rescue.since) >= limit || pollsExceeded {
					if len(result.MissingHLSDetails) < 16 {
						result.MissingHLSDetails = append(result.MissingHLSDetails, MissingHLSDiagnostic{
							Sequence: seg.Sequence, Polls: rescue.polls, Waited: time.Since(rescue.since),
							Advertised: advertised, Cause: redactDiagnostics(shortError(err)),
						})
					}
					if counter != nil {
						counter.abandon(seg.Sequence)
					}
					seen[seg.Sequence] = true
					advanceSeen(seg.Sequence)
					rescue = nil
					if file != nil {
						result.BoundaryReason = "missing_hls_segment"
						return result, errDiscontinuity
					}
					continue
				}
				stalledOnRescue = true
				break
			}
			if rescue != nil && rescue.segment.Sequence == seg.Sequence {
				if counter != nil && previousRecovered == counter.recovered {
					counter.recovered++
				}
				rescue = nil
			}
			if seg.Map == nil && len(data) > 0 && data[0] == 0x47 {
				if sig := media.TSSegmentSignature(data); sig != "" {
					if file != nil && tsSignature != "" && sig != tsSignature {
						result.BoundaryReason = "ts_codec_change"
						return result, errDiscontinuity
					}
					tsSignature = sig
				}
			}
			// A previously repaired timestamp epoch must use the SAME offset
			// for every subsequent segment, including after a process restart.
			proposedRewrite := cloneTSRewrite(tsRewrite)
			if !needsSeamValidation && proposedRewrite != nil && capturestore.IsTransportStream(pendingPath) {
				data, err = applyTSRewrite(data, proposedRewrite)
				if err != nil {
					return result, fmt.Errorf("TS epoch transform: %w", err)
				}
			}
			joinedSeam, reclockedSeam := false, false
			if needsSeamValidation {
				if capturestore.IsTransportStream(pendingPath) && seg.Map == nil && !adBreakPending {
					offset, seekErr := file.Seek(0, io.SeekCurrent)
					if seekErr != nil {
						return result, seekErr
					}
					previous, seamErr := readCommittedTSSeam(file, pendingPath, offset)
					if seamErr != nil && !errors.Is(seamErr, errTSSeamTooLarge) {
						return result, seamErr
					}
					if seamErr == nil {
						adjusted, transformErr := applyTSRewrite(data, proposedRewrite)
						if transformErr == nil && seamlessTSTransition(previous, adjusted) {
							data, joinedSeam = adjusted, true
						} else {
							adjusted, epoch, okay := planTSReclock(previous, data)
							if okay {
								data, proposedRewrite, joinedSeam, reclockedSeam = adjusted, epoch, true, true
							}
						}
					}
				}
				// fMP4 has independent per-track decode timelines. A redundant
				// manifest discontinuity is safe only when authenticated
				// tfdt/trun clocks line up exactly across every track.
				if !joinedSeam && captureSourceExtension(pendingPath) == ".mp4" && seg.Map != nil {
					offset, seekErr := file.Seek(0, io.SeekCurrent)
					if seekErr != nil {
						return result, seekErr
					}
					previous, seamErr := readCommittedFMP4Seam(file, pendingPath, offset)
					if seamErr == nil && sameFMP4ClockSeam(previous, data) {
						joinedSeam = true
						result.FMP4SeamlessDiscontinuities++
					}
				}
				if !joinedSeam {
					result.BoundaryReason = "hls_discontinuity"
					return result, errDiscontinuity
				}
				seg.Discontinuity = false
			}

			if file == nil {
				ext := ".ts"
				if seg.Map != nil {
					ext = ".mp4"
				} else if len(data) > 2 && data[0] == 0xff && (data[1]&0xf0) == 0xf0 {
					ext = ".aac"
				}
				// HLS TS byte streams almost always start with sync-byte 0x47.
				if seg.Map == nil && ext == ".ts" && data[0] != 0x47 {
					return result, fmt.Errorf("неизвестный HLS контейнер; ожидался MPEG-TS, получен 0x%02x", data[0])
				}
				finalPath = filepath.Join(workDirFor(stem), fmt.Sprintf("part-%04d%s", partIndex, ext))
				pendingPath = finalPath + ".part"
				if err = os.MkdirAll(filepath.Dir(pendingPath), 0750); err != nil {
					return result, err
				}
				file, err = os.OpenFile(pendingPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0640)
				if err != nil {
					return result, err
				}
				result.Part.Path = pendingPath
				if seg.Map != nil {
					init, err := getBytes(ctx, client, seg.Map.URI, ch.URL, seg.Map.Range, liveDVRMaxInitBytes)
					if err != nil {
						return result, err
					}
					if len(init) == 0 {
						return result, errors.New("пустой fMP4 init сегмент")
					}
					if err := capturestore.WriteAll(file, init); err != nil {
						return result, err
					}
					currentMap = copyHLSMap(seg.Map)
					currentInitHash = sha256.Sum256(init)
				}
			}
			// The storage package owns the entire media/checkpoint commit. Never
			// advance the capture cursor until the transaction is durable.
			missing := uint64(0)
			if counter != nil {
				missing = counter.missing
			}
			if counter != nil && counter.started && seg.Sequence > counter.last+1 {
				missing += seg.Sequence - counter.last - 1
			}
			written, previousOffset, rollbackFailed, commitErr := capturestore.AppendSegment(file, pendingPath, captureStorePart(result.Part), data, capturestore.SegmentCommit{
				Duration: seg.Duration, Segments: result.Segments + 1, Sequence: seg.Sequence,
				Missing: missing, Rewrite: proposedRewrite, PackedAudioClock: packedClock,
			})
			if commitErr != nil {
				unsafePart = unsafePart || rollbackFailed
				return result, commitErr
			}
			next := result.Part
			next.Bytes, next.Duration = written.Bytes, written.Duration
			result.Part = next
			tsRewrite = proposedRewrite
			if joinedSeam && captureSourceExtension(pendingPath) == ".ts" {
				if reclockedSeam {
					result.ReclockedDiscontinuities++
				} else {
					result.SeamlessDiscontinuities++
				}
			}
			result.Segments++
			if !liveSourcePublished && (capturestore.IsTransportStream(pendingPath) || captureSourceExtension(pendingPath) == ".mp4" || (strings.HasSuffix(stem, ".audio") && captureSourceExtension(pendingPath) == ".aac")) {
				if _, pubErr := publishCommittedCaptureSource(stem, partIndex, pendingPath); pubErr == nil {
					liveSourcePublished = true
					result.SourcePublicationError = ""
				} else {
					result.SourcePublicationError = pubErr.Error()
				}
			}
			seen[seg.Sequence] = true
			advanceSeen(seg.Sequence)
			if counter != nil {
				skipped := counter.observe(seg.Sequence)
				if counter.onCommitted != nil {
					seg.savedByteOffset = previousOffset
					seg.savedByteLength = int64(len(data))
					counter.onCommitted(seg, partIndex, skipped)
				}
			}
			if len(seen) > 4000 && seg.Sequence > 2000 {
				for seq := range seen {
					if seq < seg.Sequence-2000 {
						delete(seen, seq)
					}
				}
			}
			lastSeen = time.Now()
			if onProgress != nil {
				onProgress(result.Part)
			}
		}
		// Even if ENDLIST is present, a transiently unavailable advertised
		// segment may still reappear on a healthy CDN edge.
		if p.EndList && !stalledOnRescue {
			result.Ended = true
			return result, nil
		}
		if !stalledOnRescue && time.Since(lastSeen) > time.Duration(settings.StallTimeout)*time.Second {
			return result, errStalled
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// Hold a single missing descriptor at the head of the video stream. This is
// deliberately not a background reorder queue: out-of-order segment writes
// would break the media container and corrupt capture/checkpoints.
const (
	maxSegmentRescueAge   = 15 * time.Second
	maxSegmentRescuePolls = 5
	// An advertised final segment can lag behind ENDLIST on a CDN edge.
	// Do not discard it under the same five-poll policy as an expired URI.
	finalSegmentRescueAge = 45 * time.Second
)

// If the media playlist still advertises a segment, it's worth waiting
// longer even after ENDLIST. Once it has disappeared from the playlist,
// its old signed URL is unlikely to remain recoverable, so use a shorter
// grace period rather than freezing the entire live recording.
func segmentRescuePolicy(advertised, endList bool, maxUncertainSeconds, polls int) (time.Duration, bool) {
	if !advertised {
		return maxSegmentRescueAge, polls >= maxSegmentRescuePolls
	}
	if endList {
		return finalSegmentRescueAge, false
	}
	limit := time.Duration(maxUncertainSeconds) * time.Second
	if limit < time.Minute {
		limit = time.Minute
	}
	return limit, false
}

type segmentRescue struct {
	segment Segment
	since   time.Time
	polls   int
}

// sameHLSMap compares both the URL and the optional byte range. The same URI
// with a different range is a DIFFERENT init candidate and must be validated.
func sameHLSMap(a, b MapInfo) bool {
	if a.URI != b.URI || ((a.Range == nil) != (b.Range == nil)) {
		return false
	}
	if a.Range == nil {
		return true
	}
	return *a.Range == *b.Range
}

func copyHLSMap(m *MapInfo) *MapInfo {
	if m == nil {
		return nil
	}
	copy := *m
	if m.Range != nil {
		rng := *m.Range
		copy.Range = &rng
	}
	return &copy
}

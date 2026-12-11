package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

var errSeparatedMissingAudio = errors.New("раздельные HLS дорожки: не удалось сохранить и соединить аудио и видео; оригиналы сохранены")

// captureSeparatedPart records both renditions with native Go HLS downloaders.
// Only the final MP4 mux requires FFmpeg; streams are ALWAYS copied, never
// re-encoded. On failure original video/audio chunks remain on disk.
func captureSeparatedPart(ctx context.Context, client *http.Client, info StreamInfo, ch Channel, settings Settings, stem string, partIndex int, seen map[uint64]bool, onProgress func(Part), onAd func(Segment), tracking ...*segmentContinuity) (CaptureResult, error) {
	if info.AudioURL == "" {
		return CaptureResult{}, errors.New("отсутствует HLS audio playlist")
	}
	var pauseSibling atomic.Bool
	pausable := context.WithValue(ctx, pairedCapturePauseKey{}, &pauseSibling)
	audioCtx, cancelAudio := context.WithCancel(pausable)
	defer cancelAudio()
	type audioOutput struct {
		r   CaptureResult
		err error
	}
	audioDone := make(chan audioOutput, 1)
	audioInfo := info
	audioInfo.MediaURL = info.AudioURL
	audioInfo.AudioURL = ""
	audioInfo.SeparateAudio = false
	audioStem := stem + ".audio"
	audioContinuity := &segmentContinuity{}
	go func() {
		r, err := capturePart(audioCtx, client, audioInfo, ch, settings, audioStem, partIndex, map[uint64]bool{}, func(Part) {}, nil, audioContinuity)
		audioDone <- audioOutput{r, err}
	}()
	videoInfo := info
	videoInfo.AudioURL = ""
	videoInfo.SeparateAudio = false
	result, videoErr := capturePart(ctx, client, videoInfo, ch, settings, stem, partIndex, seen, onProgress, onAd, tracking...)
	var audio audioOutput
	var audioFailure error
	// A finished video playlist does not imply that the audio rendition has
	// delivered its last segment yet. Cancelling audio immediately truncates
	// short streams whose audio CDN is slightly behind the video CDN.
	if videoErr == nil && result.Ended {
		const audioFinishGrace = 45 * time.Second
		timer := time.NewTimer(audioFinishGrace)
		defer timer.Stop()
		select {
		case audio = <-audioDone:
			if audio.err != nil || !audio.r.Ended {
				audioFailure = fmt.Errorf("%w: аудиодорожка завершилась с ошибкой: %v", errSeparatedMissingAudio, audio.err)
			}
		case <-ctx.Done():
			cancelAudio()
			audioFailure = ctx.Err()
		case <-timer.C:
			cancelAudio()
			// Never present a video with unfinished audio as a complete MP4.
			audioFailure = fmt.Errorf("%w: аудиодорожка не завершилась за %s", errSeparatedMissingAudio, audioFinishGrace)
		}
		if audioFailure != nil && audio.r.Part.Path == "" {
			// Wait for the writer to close/rename its partial data. This permits
			// later repair from both saved tracks when an upload has stalled.
			select {
			case audio = <-audioDone:
			case <-time.After(4 * time.Second):
			}
		}
	} else {
		// Only an explicit, checkpointed transport interruption permits the
		// sibling to retain its .part for the same-sequence retry. A normal
		// stop, discontinuity or user cancellation still seals both streams.
		if videoErr != nil && result.ResumeReady && ctx.Err() == nil {
			pauseSibling.Store(true)
		}
		// During a network failure or HLS discontinuity, preserve whatever
		// data both renditions have already delivered, then let the manager
		// retry with a fresh pair of playlists.
		cancelAudio()
		select {
		case audio = <-audioDone:
		case <-time.After(4 * time.Second):
			return result, fmt.Errorf("%w: ожидание остановки аудиодорожки", errSeparatedMissingAudio)
		}
	}
	if result.ResumeReady && !audio.r.ResumeReady {
		// A pair can only be resumed at the same part number when BOTH
		// independent tracks own an authenticated, open checkpoint.
		result.ResumeReady = false
	}
	// Notify the video-only progress handler once more when audio has
	// finished (it will discover the concurrently published source alias).
	if onProgress != nil && result.Part.Path != "" {
		onProgress(result.Part)
	}
	if audio.r.Part.Path != "" {
		result.Sources = append(result.Sources, sourceAudioOriginal(stem, partIndex, audio.r.Part))
	}
	if audioFailure != nil {
		return result, audioFailure
	}
	// Never attempt to mux tracks while video capture is paused or failed.
	// Apart from being incomplete, the audio worker may have been canceled
	// intentionally to keep its own checkpoint for a paired retry.
	if videoErr != nil {
		return result, videoErr
	}
	if result.Part.Path == "" {
		return result, videoErr
	}
	if audio.r.Part.Path == "" || audio.r.Part.Bytes == 0 {
		return result, fmt.Errorf("%w: нет аудиосегментов (%v)", errSeparatedMissingAudio, audio.err)
	}
	originalVideo := result.Part
	final := filepath.Join(workDirFor(stem), fmt.Sprintf("part-%04d-mux.mp4", partIndex))
	var syncInfo captureAVSync
	size, err := muxSeparateTracks(ctx, originalVideo.Path, audio.r.Part.Path, final, &syncInfo)
	if err == nil {
		result.AVSyncVerified = syncInfo.Verified
		result.AVSyncDelayTrack = syncInfo.DelayTrack
		result.AVSyncDelaySeconds = syncInfo.seconds()
		result.AVSyncReason = syncInfo.Reason
	}
	if err != nil {
		return result, fmt.Errorf("%w: %v", errSeparatedMissingAudio, err)
	}
	result.Sources = append(result.Sources, sourceVideoOriginal(stem, partIndex, originalVideo))
	result.Part = Part{Path: final, Bytes: size, Duration: originalVideo.Duration}
	if onProgress != nil {
		onProgress(result.Part)
	}
	return result, videoErr
}
func muxSeparateTracks(ctx context.Context, videoPath, audioPath, target string, syncResult ...*captureAVSync) (int64, error) {
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		return 0, errors.New("для раздельных HLS дорожек нужен FFmpeg (перепаковка без перекодирования)")
	}
	if filepath.Clean(videoPath) == filepath.Clean(audioPath) || filepath.Clean(videoPath) == filepath.Clean(target) || filepath.Clean(audioPath) == filepath.Clean(target) {
		return 0, errors.New("совпадающие пути исходников и результата")
	}
	if filepath.Ext(target) != ".mp4" {
		return 0, errors.New("результат мультиплексирования должен быть MP4")
	}
	if _, err := os.Stat(target); err == nil {
		return 0, errors.New("результат уже существует")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	pending := strings.TrimSuffix(target, ".mp4") + ".pending.mp4"
	if _, err := os.Stat(pending); err == nil {
		return 0, errors.New("есть незавершённая предыдущая обработка")
	}
	defer os.Remove(pending)
	sync := planCaptureAVSync(videoPath, audioPath)
	if len(syncResult) > 0 && syncResult[0] != nil {
		*syncResult[0] = sync
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-fflags", "+genpts"}
	// FFmpeg normalizes each input's own start PTS. Compensate for the
	// relative start on the shared HLS transport clock before copy-muxing.
	// Only positive offsets are used, so neither source loses early frames.
	if sync.Verified && sync.DelayTrack == "video" && sync.DelayTicks > 0 {
		args = append(args, "-itsoffset", fmt.Sprintf("%.6f", sync.seconds()))
	}
	args = append(args, "-i", videoPath)
	if sync.Verified && sync.DelayTrack == "audio" && sync.DelayTicks > 0 {
		args = append(args, "-itsoffset", fmt.Sprintf("%.6f", sync.seconds()))
	}
	args = append(args, "-i", audioPath, "-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy", "-c:a", "copy", "-avoid_negative_ts", "make_zero", "-movflags", "+faststart", "-f", "mp4", pending)
	cmd := backgroundCommandContext(ctx, ffmpeg, args...)
	data, err := cmd.CombinedOutput()
	if err != nil {
		if len(data) > 700 {
			data = data[:700]
		}
		return 0, fmt.Errorf("FFmpeg mux: %v: %s", err, strings.TrimSpace(string(data)))
	}
	if err := mediaverify.Native(pending); err != nil {
		return 0, fmt.Errorf("проверка объединённого MP4: %w", err)
	}
	// FFprobe verifies *both* tracks before the final file is committed.
	probe, err := locateFFprobeForMux(ffmpeg)
	if err != nil {
		return 0, err
	}
	result, err := backgroundCommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", pending).Output()
	if err != nil {
		return 0, fmt.Errorf("проверка дорожек: %w", err)
	}
	contents := string(result)
	if !strings.Contains(contents, "video") || !strings.Contains(contents, "audio") {
		return 0, errors.New("итоговый файл не содержит видео и звук")
	}
	stat, err := os.Stat(pending)
	if err != nil {
		return 0, err
	}
	if err := os.Rename(pending, target); err != nil {
		return 0, err
	}
	return stat.Size(), nil
}

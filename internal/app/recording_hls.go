package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// run owns one capture's resources, commit callbacks and finalization intent.
// It must not block on FFmpeg: post-processing is queued after capture stops.
func (s *hlsCapture) run(ctx context.Context) {
	m := s.manager
	w := s.worker
	ch := s.channel
	info := s.info
	settings := s.settings
	now := time.Now()
	// A crash should not create a second recording while the origin still
	// advertises the exact last TS segment we committed before the restart.
	rec, resumedCP, resumed := m.selectRestartCapture(ctx, ch, info)
	var stem string
	if resumed {
		stem = rec.OutputStem
		now = rec.StartedAt
	} else {
		id := newID()
		rec = Record{SourceHasSeparateAudio: info.AudioURL != "", RecordingsRoot: settings.RecordingsDir, SuppressNotifications: settings.TelegramToken == "" || settings.TelegramChatID == "", ID: id, ChannelID: ch.ID, Name: ch.Name, Title: info.Title, Platform: platform(ch.URL), Status: "recording", StartedAt: now, Files: []Part{}}
		if strings.EqualFold(rec.Platform, "twitch") {
			rec.TwitchLogin = twitchLoginFromChannel(ch)
		}
		var err error
		stem, err = makeRecordStem(settings, ch, info, now, id)
		if err != nil {
			m.setStatus(w, "error", "Не удалось создать папку: "+shortError(err), 0, nil)
			m.logEvent("error", "%s: %v", ch.Name, err)
			return
		}
		rec.OutputStem = stem
	}
	rec.outputStem = stem
	m.beginCapture(w, rec.ID)
	if rec.Platform == "Twitch" {
		// Reserve the sidecar path from the beginning of the session. It is
		// persisted with the Record as soon as the first HLS segment arrives,
		// so a later chat toggle cannot race the video progress writer.
		// No JSONL is created on disk until archiving is actually enabled.
		rec.ChatFile = stem + ".chat.jsonl"
		chatCtx, stopChat := context.WithCancel(ctx)
		chatDone := make(chan struct{})
		// Freeze the ChatFile, start time and source before HLS starts
		// updating rec.Files/Bytes. A goroutine must never capture rec.
		chatRecord, chatSource := rec, ch
		go func(record Record, source Channel) {
			defer close(chatDone)
			m.manageSessionChat(chatCtx, w, record, source)
		}(chatRecord, chatSource)
		defer func() {
			stopChat()
			select {
			case <-chatDone:
			case <-time.After(3 * time.Second):
			}
		}()
	}

	m.setStatus(w, "connecting", "Подключение к трансляции", 0, &now)
	// Keep the original recording bytes untouched. HLS clock events are
	// appended to a separate sidecar only after each successful checkpoint.
	var captureTimeline *captureTimelineWriter
	var timelineErr error
	if resumed {
		captureTimeline, timelineErr = resumeCaptureTimelineWriter(rec, resumedCP)
	} else {
		captureTimeline, timelineErr = newCaptureTimelineWriter(rec)
	}
	if timelineErr != nil {
		m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "timeline_unavailable", "%s: карта HLS недоступна: %v", ch.Name, timelineErr)
	}
	defer func() {
		if err := captureTimeline.close(); err != nil {
			m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "timeline_sync_failed", "%s: не удалось сохранить индекс HLS: %v", ch.Name, err)
		}
		// Don't leave an orphan index for a session that never saved any
		// media segments (e.g. endless preroll followed by disconnect).
		if captureTimeline != nil && captureTimeline.mediaSeconds == 0 {
			_ = os.Remove(captureTimelinePath(rec))
		}
	}()
	seen := map[uint64]bool{}
	continuity := &segmentContinuity{}
	if resumed {
		seen[resumedCP.Sequence] = true
		continuity.started, continuity.last = true, resumedCP.Sequence
		continuity.missing = resumedCP.Missing
		if continuity.missing < rec.MissingSegments {
			continuity.missing = rec.MissingSegments
		}
		continuity.retries = rec.SegmentRetries
		continuity.recovered = rec.RecoveredSegments
	}
	// Renewal is private to this active session: signed HLS credentials can
	// change while the original TS remains open. This path is disabled for
	// separated audio/video until both tracks can renew atomically.
	if info.AudioURL == "" {
		continuity.refreshStream = func(ctx context.Context) (StreamInfo, error) {
			return m.probeChannel(ctx, ch)
		}
		continuity.onURLRenewed = func() {
			rec.Reconnects++
			m.mu.Lock()
			if m.workers[ch.ID] == w {
				r := m.runtimes[ch.ID]
				r.Reconnects++
				r.State = "reconnecting"
				r.Detail = "Адрес HLS обновлён; продолжаем прежний исходный файл"
				r.SpeedBps = 0
				m.runtimes[ch.ID] = r
			}
			m.mu.Unlock()
			m.logDiagnostic("info", "recovery", ch.ID, rec.ID, "hls_url_renewed", "%s: подписанный HLS-адрес обновлён без закрытия исходного файла", ch.Name)
		}
	}
	continuity.onCommitted = func(seg Segment, part int, missing uint64) {
		if err := captureTimeline.recordCommitted(seg, part, missing); err != nil && captureTimeline != nil && !captureTimeline.errorReported {
			captureTimeline.errorReported = true
			m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "timeline_write_failed", "%s: ошибка карты HLS: %v", ch.Name, err)
		}
	}
	partIndex := 1
	if resumed {
		partIndex = len(rec.Files)
	}
	// A single session policy owns the recovery clock, backoff and offline
	// grace period. The Manager remains responsible only for I/O, persistence,
	// runtime status and notifications.
	lifecycle := recorder.NewSession(time.Now(), time.Duration(settings.EndGrace)*time.Second, time.Duration(settings.MaxUncertain)*time.Second)
	events := &captureEvents{manager: m, worker: w, channel: ch, record: &rec, started: now,
		stem: stem, timeline: captureTimeline, continuity: continuity, lifecycle: lifecycle, announced: resumed}
	reason := ""
	resultStatus := "incomplete"
	separateAudioFailed := false
	lastReportedMissing := uint64(0)

	for ctx.Err() == nil {
		currentIndex := partIndex
		result, capErr := capturePart(ctx, m.client, info, ch, settings, stem, partIndex, seen,
			func(part Part) { events.progress(part, currentIndex) }, events.ad, continuity)
		if result.AVSyncVerified {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "paired_audio_clock_verified", "%s: дорожки синхронизированы по MPEG PTS/ID3 (задержка %s %.3f с)", ch.Name, result.AVSyncDelayTrack, result.AVSyncDelaySeconds)
		} else if result.AVSyncReason != "" {
			m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "paired_audio_clock_unverified", "%s: безопасную синхронизацию A/V подтвердить нельзя (%s); исходники сохранены", ch.Name, result.AVSyncReason)
		}
		if result.SourcePublicationError != "" {
			m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "source_publication_failed", "%s: исходник сохранён внутри .jeyvo, но видимый путь создать не удалось: %s", ch.Name, result.SourcePublicationError)
		}
		if result.ReclockedDiscontinuities > 0 {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "hls_reclock_verified", "%s: %d HLS-разрывов безопасно объединены после проверки PAT/PMT, PID, CC, PCR, PTS и DTS", ch.Name, result.ReclockedDiscontinuities)
		}
		if result.SeamlessDiscontinuities > 0 {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "hls_seam_verified", "%s: %d отметок HLS discontinuity не потребовали новой TS-части (PAT/PMT, CC, PCR и PTS/DTS непрерывны)", ch.Name, result.SeamlessDiscontinuities)
		}
		if result.FMP4SeamlessDiscontinuities > 0 {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "hls_fmp4_seam_verified", "%s: %d отметок HLS discontinuity не разделили fMP4: tfdt и суммарные длительности samples непрерывны для каждой дорожки", ch.Name, result.FMP4SeamlessDiscontinuities)
		}
		if result.InitRenewals > 0 {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "hls_init_renewal", "%s: %d обновлений адреса HLS init не потребовали нового файла (содержимое не изменилось)", ch.Name, result.InitRenewals)
		}
		for _, gap := range result.MissingHLSDetails {
			m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "hls_segment_abandoned",
				"%s: безвозвратно недоступен HLS-сегмент #%d после %d проверок за %s (в плейлисте: %t, последняя ошибка: %s)",
				ch.Name, gap.Sequence, gap.Polls, gap.Waited.Round(time.Second), gap.Advertised, gap.Cause)
		}
		if result.BoundaryReason != "" {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "capture_part_boundary", "%s: часть %d завершена из-за %s, размер %s, сегментов %d; ограничение размера файлов не применялось", ch.Name, partIndex, result.BoundaryReason, humanBytes(result.Part.Bytes), result.Segments)
		}
		rec.SegmentRetries = continuity.retries
		rec.RecoveredSegments = continuity.recovered
		m.captureRecoveryCounts(w, continuity.retries, continuity.recovered)
		rec.MissingSegments = continuity.missing
		if rec.MissingSegments > lastReportedMissing {
			lastReportedMissing = rec.MissingSegments
			m.logDiagnostic("warning", "recording", ch.ID, rec.ID, "hls_missing", "%s: обнаружено пропущенных сегментов HLS: %d", ch.Name, rec.MissingSegments)
			m.sendAlert("missing", ch.ID, rec.ID, rec.ID, fmt.Sprintf("⚠️ Jeyvo: %s — пропуски HLS: %d сегментов. Доступные исходники сохранены; проверьте состояние записи и диагностику.", ch.Name, rec.MissingSegments))
		}
		for _, source := range result.Sources {
			if !originalSourceAlreadyRegistered(rec.SourceFiles, source) {
				rec.SourceFiles = append(rec.SourceFiles, source)
			}
		}
		if errors.Is(capErr, errSeparatedMissingAudio) {
			resultStatus = "incomplete"
			separateAudioFailed = true
			m.captureFailure(w, capErr)
			reason = shortError(capErr)
			m.logDiagnostic("error", "recording", ch.ID, rec.ID, classifyCaptureFailure(capErr), "%s: %s", ch.Name, reason)
			break
		}
		if result.Part.Path != "" && !result.ResumeReady {
			partIndex++
		}
		if result.ResumeReady {
			m.logDiagnostic("info", "recovery", ch.ID, rec.ID, "capture_checkpoint_paused", "%s: сетевой сбой, TS сохранён с контрольной точкой; продолжим файл без увеличения номера части", ch.Name)
		}
		if result.Ended {
			resultStatus = "done"
			reason = "HLS #EXT-X-ENDLIST"
			break
		}
		if ctx.Err() != nil {
			resultStatus = "stopped"
			reason = "Запись остановлена пользователем или приложением"
			break
		}
		if errors.Is(capErr, errDiskLow) {
			m.captureFailure(w, capErr)
			resultStatus = "incomplete"
			reason = shortError(capErr)
			m.logDiagnostic("error", "recording", ch.ID, rec.ID, classifyCaptureFailure(capErr), "%s: %s", ch.Name, reason)
			break
		}
		if errors.Is(capErr, errHLSSequenceReset) {
			// A new producer timeline must have a fresh de-duplication cursor.
			// Keep the accumulated missing/retry counters and finished parts.
			// The next capturePart opens a different file, never appending the
			// reset timestamp sequence to the previous container.
			clear(seen)
			continuity.started = false
			continuity.last = 0
			continuity.pendingMissing = 0
			rec.Reconnects++
			m.logDiagnostic("warning", "recovery", ch.ID, rec.ID, "hls_sequence_reset", "%s: HLS источник перезапустил последовательность сегментов, создана новая часть записи", ch.Name)
			m.setStatus(w, "reconnecting", "Сброс HLS последовательности — новый файл", rec.Bytes, &now)
			lifecycle.ResetBackoff()
			continue
		}
		if capErr != nil && !errors.Is(capErr, errDiscontinuity) {
			rec.Reconnects++
			lifecycle.CaptureFailed()
			m.captureFailure(w, capErr)
			m.setStatus(w, "reconnecting", "Обрыв: "+shortError(capErr), rec.Bytes, &now)
			m.logDiagnostic("warning", "recovery", ch.ID, rec.ID, classifyCaptureFailure(capErr), "%s: переподключение, причина: %s", ch.Name, shortError(capErr))
			m.sendAlert("reconnect", ch.ID, rec.ID, rec.ID, fmt.Sprintf("⚠️ Jeyvo: соединение с %s прервано. Пытаемся восстановить запись. Причина: %s", ch.Name, shortError(capErr)))
		}
		if errors.Is(capErr, errDiscontinuity) {
			if result.BoundaryReason == "missing_hls_segment" {
				m.setStatus(w, "reconnecting", "HLS-сегмент недоступен; сохраняем часть и проверяем продолжение эфира", rec.Bytes, &now)
			} else {
				m.setStatus(w, "reconnecting", "Параметры потока изменились. Начинаем новый файл", rec.Bytes, &now)
			}
			lifecycle.ResetBackoff()
			continue
		}
		// A platform stuck on Live=true cannot extend the recovery window.
		if lifecycle.UncertainTooLong(time.Now()) {
			reason = "Не получали новые HLS-сегменты слишком долго; запись неполная"
			resultStatus = "incomplete"
			m.logDiagnostic("error", "recovery", ch.ID, rec.ID, "recovery_exhausted", "%s: %s", ch.Name, reason)
			break
		}
		// A missing segment/playlist is not proof of stream end. Probe again.
		follow, probeErr := m.probeChannel(ctx, ch)
		if ctx.Err() != nil {
			resultStatus = "stopped"
			reason = "Остановка приложения"
			break
		}
		decision := lifecycle.ObserveProbe(time.Now(), probeErr == nil, probeErr == nil && follow.Live)
		switch decision.State {
		case recorder.ProbeLive:
			info.MediaURL = follow.MediaURL
			info.AudioURL = follow.AudioURL
			info.SeparateAudio = follow.SeparateAudio
			// An origin can resume with a different media URL. The capture
			// remains one recording while the next part uses that new URL.
			m.setStatus(w, "reconnecting", "Подключаемся повторно", rec.Bytes, &now)
		case recorder.ProbeEnded:
			resultStatus = "done"
			reason = "Площадка подтвердила завершение эфира"
		case recorder.ProbeOffline:
			m.setStatus(w, "reconnecting", "Проверяем, завершился ли эфир", rec.Bytes, &now)
		case recorder.ProbeUnavailable:
			m.setStatus(w, "reconnecting", "Площадка не отвечает. Пробуем ещё раз", rec.Bytes, &now)
		}
		if decision.State == recorder.ProbeEnded {
			break
		}
		if lifecycle.UncertainTooLong(time.Now()) {
			reason = "Долгое отсутствие данных; нельзя подтвердить конец эфира"
			resultStatus = "incomplete"
			break
		}
		m.scheduleReconnect(w, decision.RetryAfter, decision.RetryStreak)
		if !sleepContext(ctx, decision.RetryAfter) {
			resultStatus = "stopped"
			break
		}
		m.clearReconnectWait(w)
	}
	s.complete(ctx, captureCompletion{record: rec, started: now, announced: events.announced,
		resultStatus: resultStatus, reason: reason, separateAudioFailed: separateAudioFailed})
}

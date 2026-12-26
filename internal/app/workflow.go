package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// processingSettings retains the historical name inside app, while its
// persisted JSON contract and defaults belong to postprocess.
type processingSettings = postprocess.Options

func snapshotProcessing(s Settings) processingSettings {
	return processingSettings{MinFreeGB: s.MinFreeGB, OutputContainer: s.OutputContainer, KeepSourceTS: s.KeepSourceTS, DisableJoinEncode: s.DisableJoinEncode, VideoMode: s.VideoMode, GPUBackend: s.GPUBackend, VerifyMode: s.VerifyMode, EncodeProfile: s.EncodeProfile, HardwareDecode: s.HardwareDecode}
}

func processingRuntime(o processingSettings) Settings {
	o = o.WithDefaults()
	return Settings{MinFreeGB: o.MinFreeGB, OutputContainer: o.OutputContainer, KeepSourceTS: o.KeepSourceTS, DisableJoinEncode: o.DisableJoinEncode, VideoMode: o.VideoMode, GPUBackend: o.GPUBackend, VerifyMode: o.VerifyMode, EncodeProfile: o.EncodeProfile, HardwareDecode: o.HardwareDecode}
}

func finalizeID(id string) string { return "finalize_" + id }

func (m *Manager) enqueueFinalize(rec Record, settings Settings, endState, reason string) error {
	if m.queue == nil {
		return fmt.Errorf("очередь недоступна: %w", m.queueErr)
	}
	encoded, err := json.Marshal(snapshotProcessing(settings))
	if err != nil {
		return err
	}
	_, err = m.queue.Enqueue(jobs.Job{ID: finalizeID(rec.ID), Kind: jobs.Finalize, RecordID: rec.ID, Body: string(encoded), EndState: endState, EndReason: reason})
	return err
}

var errNeedsAttention = errors.New("не удалось собрать файл; требуется повтор обработки")

func (m *Manager) runFinalize(ctx context.Context, j jobs.Job) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var opts processingSettings
	if err := json.Unmarshal([]byte(j.Body), &opts); err != nil {
		return fmt.Errorf("параметры обработки: %w", err)
	}
	// Also honor a larger live reserve and older queue entries without a snapshot.
	opts.MinFreeGB = max(opts.MinFreeGB, m.store.read().Settings.MinFreeGB)
	var rec Record
	found := false
	for _, r := range m.store.read().Recordings {
		if r.ID == j.RecordID {
			rec = r
			found = true
			break
		}
	}
	if !found {
		return errors.New("запись отсутствует в истории")
	}
	if rec.Status == "done" || rec.Status == "stopped" {
		// Processing may have succeeded before a crash that prevented task ACK.
		m.scheduleFill(rec)
		if err := m.enqueueAutoFullVerify(rec, opts); err != nil {
			return err
		}
		if !rec.SuppressNotifications {
			m.sendAlert("end", rec.ChannelID, rec.ID, rec.ID, telegramEnd(rec))
		}
		return nil
	}
	rec.outputStem = rec.OutputStem
	if rec.outputStem == "" && len(rec.Files) > 0 {
		rec.outputStem = inferStemFromPart(rec.Files[0].Path)
	}
	if len(rec.Files) == 0 {
		return errors.New("нет частей для обработки")
	}
	// Retry attempts are new attempts; previously reported media failures
	// must not taint an otherwise successful final file.
	rec.RemuxErrors = nil
	// A crash may happen after the MP4 has been committed to history but
	// before the queue task was acknowledged. The completed MP4 is NOT a
	// source fragment and must never be passed to the fMP4 joiner again.
	if committedFinalOutput(rec) {
		if rec.EndedAt == nil {
			n := time.Now()
			rec.EndedAt = &n
		}
		rec.Status = j.EndState
		if rec.Status == "" {
			rec.Status = "incomplete"
		}
		rec.Reason = j.EndReason
		if err := m.store.updateRecord(rec); err != nil {
			return err
		}
		m.scheduleFill(rec)
		if err := m.enqueueAutoFullVerify(rec, opts); err != nil {
			return err
		}
		if !rec.SuppressNotifications {
			m.sendAlert("end", rec.ChannelID, rec.ID, rec.ID, telegramEnd(rec))
		}
		return nil
	}
	// Progress is ephemeral; the durable job status remains in jobs/ so a
	// process crash never falsely claims a completed video.
	ctx = withFFmpegProgress(ctx, rec.DurationSeconds, func(p Progress) { m.setJobProgress(j.ID, p) })
	defer m.clearJobProgress(j.ID)
	if m.testFinalize != nil {
		m.testFinalize(ctx, &rec, processingRuntime(opts))
	} else if err := m.finalizeRecordingContext(ctx, &rec, processingRuntime(opts)); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if rec.EndedAt == nil {
		n := time.Now()
		rec.EndedAt = &n
	}
	rec.Status = j.EndState
	if rec.Status == "" {
		rec.Status = "incomplete"
	}
	rec.Reason = j.EndReason
	if len(rec.RemuxErrors) > 0 {
		rec.Status = "incomplete"
		rec.Reason = "Файл не удалось собрать; исходные части сохранены"
	}
	if err := m.store.updateRecord(rec); err != nil {
		return err
	}
	if len(rec.RemuxErrors) > 0 {
		// The generic queue error is not actionable. Publish the sanitized
		// assembly reason to the per-record diagnostic journal as well, so
		// a user exporting events.jsonl can diagnose a failed finalization.
		m.logJobDiagnostic("warning", "processing", rec.ID, j.ID, "assembly_error",
			"%s: итоговый файл не собран; причина: %s", rec.Name, rec.RemuxErrors[0])
		m.logEvent("warning", "%s: сохранить один файл не удалось, оригинальные части доступны", rec.Name)
	} else {
		m.logEvent("info", "%s: файл готов (%s)", rec.Name, humanBytes(rec.Bytes))
	}
	// A requested full verification is durable and idempotent; the automatic
	// verifier never decodes the original file while it is still being muxed.
	m.scheduleFill(rec)
	if len(rec.RemuxErrors) == 0 {
		if err := m.enqueueAutoFullVerify(rec, opts); err != nil {
			return err
		}
	}
	// An end notification is queued ONLY after the final file is durable.
	if !rec.SuppressNotifications {
		m.sendAlert("end", rec.ChannelID, rec.ID, rec.ID, telegramEnd(rec))
	}
	if len(rec.RemuxErrors) > 0 {
		return errNeedsAttention
	}
	return nil
}

func (m *Manager) deliverNotifications(ctx context.Context) {
	var warnings retryWarningLimiter
	for ctx.Err() == nil {
		j, ok, err := m.queue.Claim(jobs.Notify, time.Minute)
		if err != nil {
			m.logEvent("error", "Очередь уведомлений: %v", err)
			if !sleepContext(ctx, time.Second) {
				return
			}
			continue
		}
		if !ok {
			if !sleepContext(ctx, 350*time.Millisecond) {
				return
			}
			continue
		}
		settings := m.store.read().Settings
		err = sendTelegram(ctx, m.client, settings, j.Body)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			delay := time.Duration(1<<minInt(j.Attempts, 8)) * time.Second
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
			if e := m.queue.Retry(j.ID, err, delay, 0); e != nil {
				m.logEvent("error", "Очередь Telegram не записана: %v", e)
			}
			if ok, skipped := warnings.changed(time.Now(), shortError(err)); ok {
				m.logDiagnostic("warning", "connection", "", "", "telegram_retry", "Telegram: отправка отложена (%s), повтор через %s. Повторных предупреждений пропущено — %d", shortError(err), delay, skipped)
			}
			continue
		}
		if warnings.lastReason != "" {
			m.logDiagnostic("info", "connection", "", "", "telegram_recovered", "Telegram: доставка уведомлений возобновлена")
			warnings.reset()
		}
		if err = m.queue.Complete(j.ID); err != nil {
			m.logEvent("error", "Подтверждение Telegram: %v", err)
		}
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func inferStemFromPart(path string) string { return postprocess.InferStem(path) }

func committedFinalOutput(rec Record) bool {
	if len(rec.Files) != 1 {
		return false
	}
	part := rec.Files[0]
	return postprocess.CommittedOutput(rec.OutputStem, part.Path, part.Bytes, len(rec.RemuxErrors) > 0)
}

// Flush the outbox briefly after capture workers stop. Root cancellation
// must not silently drop notifications queued right before shutdown.
func (m *Manager) flushNotificationsOnShutdown(timeout time.Duration) {
	if m.queue == nil {
		return
	}
	for _, j := range m.queue.List() {
		if j.Kind == jobs.Notify && j.State == jobs.Running {
			// Requeue is for manual retries and rejects active leases. The
			// delivery worker has stopped, so release its interrupted claim.
			if err := m.queue.Retry(j.ID, context.Canceled, 0, 0); err != nil {
				m.logEvent("error", "Очередь Telegram не записана: %v", err)
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for ctx.Err() == nil {
		j, ok, err := m.queue.Claim(jobs.Notify, time.Minute)
		if err != nil || !ok {
			return
		}
		if err = sendTelegram(ctx, m.client, m.store.read().Settings, j.Body); err != nil {
			_ = m.queue.Retry(j.ID, err, 10*time.Second, 0)
			return
		}
		_ = m.queue.Complete(j.ID)
	}
}

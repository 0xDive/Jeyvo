package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// captureCompletion is the durable disposition of a stopped HLS capture.
// Keeping it separate from the network loop prevents finalization from
// blocking the worker while FFmpeg or another media job runs.
type captureCompletion struct {
	record              Record
	started             time.Time
	announced           bool
	resultStatus        string
	reason              string
	separateAudioFailed bool
}

func (s *hlsCapture) complete(ctx context.Context, c captureCompletion) {
	m := s.manager
	w := s.worker
	ch := s.channel
	settings := s.settings
	rec := c.record
	now := c.started
	announced := c.announced
	resultStatus := c.resultStatus
	reason := c.reason
	separateAudioFailed := c.separateAudioFailed
	if ctx.Err() != nil {
		resultStatus = "stopped"
		reason = "Приложение или канал остановлен"
		if errors.Is(context.Cause(ctx), recorder.ErrScheduledEnd) {
			reason = "Окно расписания завершено"
			m.logDiagnostic("info", "automation", ch.ID, rec.ID, "schedule_end", "%s: закрыто окно расписания, захват остановлен", ch.Name)
		}
	}
	if !announced {
		if resultStatus != "stopped" {
			m.setStatus(w, "error", "Эфир доступен, но не удалось записать сегменты", 0, nil)
			m.logDiagnostic("error", "recording", ch.ID, rec.ID, "no_segments", "%s: эфир доступен, но запись не получила ни одного сегмента", ch.Name)
		}
		return
	}
	if rec.MissingSegments > 0 && resultStatus == "done" {
		resultStatus = "incomplete"
		reason = fmt.Sprintf("Пропущено сегментов HLS: %d", rec.MissingSegments)
	}
	if separateAudioFailed {
		rec.Status = "incomplete"
		rec.Reason = reason
		rec.CaptureEndState = "incomplete"
		ended := time.Now()
		rec.EndedAt = &ended
		_ = m.store.updateRecord(rec)
		m.setStatus(w, "error", reason, rec.Bytes, &now)
		return
	}
	if len(rec.Files) > 0 {
		// The capture worker MUST NOT wait for remuxing or GPU encoding.
		// Persist the finalization intent before returning to polling.
		rec.Status = "finalizing"
		rec.CaptureEndState = resultStatus
		rec.Reason = reason
		end := time.Now()
		rec.EndedAt = &end
		if err := m.store.updateRecord(rec); err != nil {
			m.logEvent("error", "Не сохранить окончание записи %s: %s; исходные части сохранены", rec.Name, shortError(err))
		} else if err := m.enqueueFinalize(rec, settings, resultStatus, reason); err != nil {
			m.logEvent("error", "Не поставить обработку %s в очередь: %s; повторим при следующем запуске", rec.Name, shortError(err))
		} else {
			m.logDiagnostic("info", "recording", ch.ID, rec.ID, "ended", "%s: захват завершён, файл поставлен в очередь обработки (%s)", rec.Name, resultStatus)
		}
	}
	m.setStatus(w, "waiting", "Ожидание следующего эфира", 0, nil)
}

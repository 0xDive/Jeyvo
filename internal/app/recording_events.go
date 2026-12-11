package app

import (
	"fmt"
	"log"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// captureEvents owns per-session progress and advertising state. HLS capture
// invokes its methods synchronously; Record is never shared with the chat
// goroutine (which receives a frozen copy before capture starts).
type captureEvents struct {
	manager       *Manager
	worker        *worker
	channel       Channel
	record        *Record
	started       time.Time
	stem          string
	timeline      *captureTimelineWriter
	continuity    *segmentContinuity
	lifecycle     *recorder.Session
	announced     bool
	lastProgress  time.Time
	adBreakActive bool
}

func (e *captureEvents) progress(part Part, index int) {
	m := e.manager
	w := e.worker
	ch := e.channel
	rec := e.record
	stem := e.stem
	now := e.started
	continuity := e.continuity
	lifecycle := e.lifecycle
	currentIndex := index
	if part.Path == "" {
		return
	}
	idx := currentIndex - 1
	previousBytes := int64(0)
	if idx < len(rec.Files) {
		previousBytes = rec.Files[idx].Bytes
	}
	for len(rec.Files) <= idx {
		rec.Files = append(rec.Files, Part{})
	}
	rec.Files[idx] = part
	// Publish the original TS in the visible - sources directory while
	// the same file is still being written. It remains registered for
	// backup, history, and user-directed deletion.
	if source, ok := verifiedPublishedSource(stem, currentIndex, part); ok {
		found := false
		for i := range rec.SourceFiles {
			if sameFilePath(rec.SourceFiles[i].Path, source.Path) {
				rec.SourceFiles[i] = source
				found = true
				break
			}
		}
		if !found {
			rec.SourceFiles = append(rec.SourceFiles, source)
		}
	}
	// A separate audio HLS rendition is captured by another native
	// Go worker. Publish its committed hard link alongside video while
	// the stream is still live, not only after the final FFmpeg mux.
	if audioSource, ok := currentCommittedAudioSource(stem, currentIndex); ok {
		existing := false
		for i := range rec.SourceFiles {
			if sameFilePath(rec.SourceFiles[i].Path, audioSource.Path) {
				rec.SourceFiles[i] = audioSource
				existing = true
				break
			}
		}
		if !existing {
			rec.SourceFiles = append(rec.SourceFiles, audioSource)
		}
	}
	rec.Bytes = 0
	rec.DurationSeconds = 0
	for _, f := range rec.Files {
		rec.Bytes += f.Bytes
		rec.DurationSeconds += f.Duration
	}
	if part.Bytes > previousBytes {
		m.captureProgress(w, rec.Bytes, continuity.missing)
		m.captureRecoveryCounts(w, continuity.retries, continuity.recovered)
		rec.SegmentRetries = continuity.retries
		rec.RecoveredSegments = continuity.recovered
		restored := lifecycle.SegmentSaved(time.Now())
		e.adBreakActive = false
		m.clearReconnectWait(w)
		if restored {
			m.logDiagnostic("info", "recovery", ch.ID, rec.ID, "capture_restored", "%s: запись возобновлена, сохранён очередной HLS-сегмент", ch.Name)
			m.sendAlert("recovery", ch.ID, rec.ID, rec.ID, fmt.Sprintf("✅ Jeyvo: запись %s восстановлена после обрыва.\nСохранён новый HLS-сегмент.", ch.Name))
		}
	}
	if !e.announced && part.Bytes > 0 {
		e.announced = true
		if err := m.store.addRecord(*rec); err != nil {
			m.logEvent("error", "Ошибка сохранения истории: %v", err)
		}
		m.logDiagnostic("info", "recording", ch.ID, rec.ID, "started", "Начата запись: %s — %s", ch.Name, rec.Title)
		if !rec.SuppressNotifications {
			m.sendAlert("start", ch.ID, rec.ID, rec.ID, telegramStart(*rec))
		}
	}
	if e.announced && (time.Since(e.lastProgress) > 5*time.Second || !stringsHasSuffix(part.Path, ".part")) {
		if err := m.store.updateRecord(*rec); err != nil {
			log.Print(err)
		}
		e.lastProgress = time.Now()
	}
	m.setStatus(w, "recording", "Запись исходного потока", rec.Bytes, &now)
}

func (e *captureEvents) ad(seg Segment) {
	m := e.manager
	w := e.worker
	ch := e.channel
	rec := e.record
	now := e.started
	captureTimeline := e.timeline
	captureTimeline.noteFilteredAd(seg)
	rec.AdsFiltered++
	rec.AdsSeconds += seg.Duration
	preroll := !e.announced
	if !e.adBreakActive {
		if preroll {
			m.logEvent("info", "%s: начальная реклама Twitch. Ожидаем видео", ch.Name)
		} else {
			m.logEvent("info", "%s: реклама Twitch. Рекламные сегменты пропускаются", ch.Name)
		}
		e.adBreakActive = true
	}
	if preroll {
		m.setStatus(w, "ads", "Начальная реклама Twitch. Запись начнётся после неё", rec.Bytes, &now)
	} else {
		m.setStatus(w, "ads", "Рекламная пауза. Ожидаем продолжения эфира", rec.Bytes, &now)
	}
}

package app

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// A restart is provably the *same* live broadcast only while the CDN still
// advertises the last committed media-sequence and serves identical decrypted
// bytes. This deliberately refuses older V1 checkpoints, expired DVR windows,
// changed renditions and unsupported containers instead of corrupting media.
func verifyRestartCapture(ctx context.Context, client *http.Client, info StreamInfo, ch Channel, rec Record) (segmentCheckpoint, error) {
	return verifyRestartPair(ctx, client, info, ch, rec)
}

// No old record is silently merged into a new broadcast when verification
// fails: retain its confirmed sources and queue incomplete finalization.
func (m *Manager) finalizeUnresumedCapture(rec Record, why string) {
	parts := findCapturedParts(rec)
	if len(parts) == 0 {
		rec.Status = "incomplete"
		rec.Reason = why + "; исходный .part сохранён"
		_ = m.store.updateRecord(rec)
		return
	}
	rec.Files = parts
	rec.Bytes = 0
	rec.DurationSeconds = 0
	for _, part := range parts {
		rec.Bytes += part.Bytes
		rec.DurationSeconds += part.Duration
	}
	rec.Status = "finalizing"
	rec.CaptureEndState = "incomplete"
	rec.Reason = why
	if err := m.store.updateRecord(rec); err != nil {
		m.logEvent("warning", "Не удалось сохранить прерванную запись %s: %v", rec.ID, err)
		return
	}
	if err := m.enqueueFinalize(rec, m.store.read().Settings, "incomplete", why); err != nil {
		m.logEvent("warning", "Не поставить прерванную запись %s в очередь: %v", rec.ID, err)
	}
}

func (m *Manager) takePendingResume(channelID string) (Record, bool) {
	m.mu.Lock()
	id, ok := m.pendingResumes[channelID]
	delete(m.pendingResumes, channelID)
	m.mu.Unlock()
	if !ok {
		return Record{}, false
	}
	for _, rec := range m.store.read().Recordings {
		if rec.ID == id && rec.ChannelID == channelID && rec.Status == "interrupted" {
			return rec, true
		}
	}
	return Record{}, false
}

// Time-limited live restart selection. A changed or vanished live playlist
// results in a new recording, while the original is preserved as incomplete.
func (m *Manager) selectRestartCapture(ctx context.Context, ch Channel, info StreamInfo) (Record, segmentCheckpoint, bool) {
	rec, ok := m.takePendingResume(ch.ID)
	if !ok {
		return Record{}, segmentCheckpoint{}, false
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cp, err := verifyRestartCapture(verifyCtx, m.client, info, ch, rec)
	if err != nil {
		m.finalizeUnresumedCapture(rec, "Невозможно достоверно продолжить прежний эфир: "+shortError(err))
		return Record{}, segmentCheckpoint{}, false
	}
	rec.Status = "recording"
	rec.Reason = ""
	rec.CaptureEndState = ""
	rec.Reconnects++
	if err := m.store.updateRecord(rec); err != nil {
		m.finalizeUnresumedCapture(rec, "Ошибка восстановления записи после перезапуска")
		return Record{}, segmentCheckpoint{}, false
	}
	m.logDiagnostic("info", "recovery", ch.ID, rec.ID, "same_file_restart_verified", "%s: после перезапуска подтверждён прежний эфир и прежний TS", ch.Name)
	return rec, cp, true
}

func (m *Manager) armCaptureResume(rec Record) bool {
	state := m.store.read()
	var ch Channel
	found := false
	for _, candidate := range state.Channels {
		if candidate.ID == rec.ChannelID && candidate.Enabled {
			ch, found = candidate, true
			break
		}
	}
	if !found || len(rec.Files) == 0 || rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) {
		return false
	}
	// Quickly reject legacy/expired checkpoints without making a network call.
	path, err := findPendingCapture(rec.OutputStem, len(rec.Files))
	if err != nil || path == "" || filepath.Clean(rec.Files[len(rec.Files)-1].Path) != filepath.Clean(path) {
		return false
	}
	cp, err := loadSegmentCheckpoint(path)
	if err != nil || cp.Version != 2 || time.Since(cp.UpdatedAt) > 2*time.Minute {
		return false
	}
	if rec.SourceHasSeparateAudio {
		other, e := findPendingCapture(rec.OutputStem+".audio", len(rec.Files))
		if e != nil || other == "" {
			return false
		}
		cpAudio, e := loadSegmentCheckpoint(other)
		if e != nil || cpAudio.Version != 2 || time.Since(cpAudio.UpdatedAt) > 2*time.Minute {
			return false
		}
	}
	probeCtx, cancel := context.WithTimeout(m.root, 5*time.Second)
	defer cancel()
	info, err := m.probeChannel(probeCtx, ch)
	if err != nil || !info.Live {
		return false
	}
	if _, err = verifyRestartCapture(probeCtx, m.client, info, ch, rec); err != nil {
		return false
	}
	// This state is only provisional until the worker proves the source again.
	m.mu.Lock()
	if m.pendingResumes == nil {
		m.pendingResumes = make(map[string]string)
	}
	if _, busy := m.pendingResumes[ch.ID]; busy {
		m.mu.Unlock()
		return false
	}
	m.pendingResumes[ch.ID] = rec.ID
	m.mu.Unlock()
	rec.Status = "interrupted"
	rec.Reason = "Проверяем продолжение прежнего прямого эфира"
	if err := m.store.updateRecord(rec); err != nil {
		m.mu.Lock()
		delete(m.pendingResumes, ch.ID)
		m.mu.Unlock()
		return false
	}
	m.logDiagnostic("info", "recovery", ch.ID, rec.ID, "restart_capture_pending", "%s: найден прежний эфир, сохраняем возможность продолжить исходный TS", ch.Name)
	// If the stream ends or the worker cannot start, do not leave the
	// interrupted record pending forever. The old TS is finalized as
	// incomplete after the short, bounded resumption opportunity.
	m.wg.Add(1)
	go func(channelID, recordID string) {
		defer m.wg.Done()
		timer := time.NewTimer(3 * time.Minute)
		defer timer.Stop()
		select {
		case <-m.root.Done():
			return // normal startup recovery will run on the next launch
		case <-timer.C:
		}
		old, ok := m.takePendingResume(channelID)
		if ok && old.ID == recordID {
			m.finalizeUnresumedCapture(old, "Восстановление исходной трансляции после перезапуска не состоялось")
		}
	}(ch.ID, rec.ID)
	return true
}

func isRestartActiveSource(path string) bool {
	return captureSourceExtension(path) != "" && strings.HasSuffix(path, ".part")
}

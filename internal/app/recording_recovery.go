package app

import (
	"github.com/0xDive/jeyvo/internal/capturestore"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// recoverUnfinishedRecords repairs the persisted manifest of closed capture
// chunks; it does not delete anything, recode interrupted bytes or invent a
// successful status. Damaged tails remain accessible for manual inspection.
func (m *Manager) recoverUnfinishedRecords() {
	if m.queue == nil {
		return
	}
	for _, old := range m.store.read().Recordings {
		if old.Status != "interrupted" && old.Status != "recording" && old.Status != "finalizing" {
			continue
		}
		rec := old
		if rec.Status == "recording" && m.armCaptureResume(rec) {
			continue // verified live recording, worker will reopen the same TS
		}
		// Preserve the committed manifest. Some source fragments may still
		// linger in the work directory when shutdown interrupted cleanup.
		// Reopening those fragments would corrupt the completed recording.
		if committedFinalOutput(rec) {
			if err := m.enqueueFinalize(rec, m.store.read().Settings, recoveredEndState(rec), rec.Reason); err != nil {
				m.logEvent("warning", "Не поставить восстановление %s в очередь: %v", rec.ID, err)
			}
			continue
		}
		if rec.OutputStem == "" && len(rec.Files) > 0 {
			rec.OutputStem = inferStemFromPart(rec.Files[0].Path)
		}
		recovered := findCapturedParts(rec)
		if len(recovered) == 0 {
			// A "finalizing" record with no valid source previously stayed
			// stuck indefinitely after a crash. Never pretend a damaged .part
			// is a finished source and never delete it automatically.
			rec.Status = "incomplete"
			rec.Reason = "После сбоя не найдено пригодных частей видео; исходные .part сохранены для диагностики"
			if err := m.store.updateRecord(rec); err != nil {
				m.logEvent("warning", "Не сохранить состояние записи %s: %v", rec.ID, err)
			}
			m.logDiagnostic("warning", "recovery", rec.ChannelID, rec.ID, "recovery_parts_unavailable", "%s: автоматическое восстановление невозможно, части отсутствуют или повреждены", rec.Name)
			continue
		}
		for _, part := range recovered {
			if cp, err := loadSegmentCheckpoint(part.Path); err == nil && cp.Missing > rec.MissingSegments {
				rec.MissingSegments = cp.Missing
			}
		}
		rec.Files = recovered
		rec.Bytes = 0
		rec.DurationSeconds = 0
		for _, f := range recovered {
			rec.Bytes += f.Bytes
			rec.DurationSeconds += f.Duration
		}
		rec.Status = "finalizing"
		if rec.Reason == "" {
			rec.Reason = "Восстановлено после остановки приложения"
		}
		if err := m.store.updateRecord(rec); err != nil {
			m.logEvent("warning", "Не сохранить восстановленную запись: %v", err)
			continue
		}
		state := recoveredEndState(rec)
		err := m.enqueueFinalize(rec, m.store.read().Settings, state, rec.Reason)
		if err != nil {
			m.logEvent("warning", "Не поставить восстановление %s в очередь: %v", rec.ID, err)
		}
	}
}

// findCapturedParts converts the persisted app manifest to a storage-only
// projection. Discovery and filesystem repair live in capturestore.
func findCapturedParts(rec Record) []Part {
	saved := make([]capturestore.Part, 0, len(rec.Files))
	for _, part := range rec.Files {
		saved = append(saved, captureStorePart(part))
	}
	found := capturestore.FindRecoveredParts(rec.OutputStem, saved)
	result := make([]Part, 0, len(found))
	for _, part := range found {
		result = append(result, applicationPart(part))
	}
	return result
}

// recoveredEndState applies the capture outcome recorded before an outage;
// a crash alone does not prove that the live stream finished successfully.
func recoveredEndState(rec Record) string {
	return postprocess.RecoveredEndState(rec.MissingSegments, rec.CaptureEndState, rec.Status, rec.Reason)
}

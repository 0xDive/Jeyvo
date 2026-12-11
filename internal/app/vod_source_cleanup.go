package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

type vodSourceStatus struct {
	Present bool   `json:"present"`
	Bytes   int64  `json:"bytes,omitempty"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

// vodSourceForJob only accepts an original stream registered by the native VOD
// importer for this exact job, under the record's own historical root. A
// caller-supplied path or a second arbitrary SourceFile can never be deleted.
func vodSourceForJob(rec Record, job jobs.Job, settings Settings) (string, os.FileInfo, error) {
	if rec.ID != job.RecordID || rec.ImportSourceURL == "" || rec.ImportVODID == "" || rec.Status != "done" || len(rec.Files) != 1 || len(rec.SourceFiles) != 1 {
		return "", nil, errors.New("Нет завершённого импортированного VOD с одним исходником")
	}
	identity, err := parseVODURL(rec.ImportSourceURL)
	if err != nil || identity.ID != rec.ImportVODID {
		return "", nil, errors.New("Не совпадают идентификаторы импортированного VOD")
	}
	root, err := filepath.Abs(rootForRecord(rec, settings))
	if err != nil {
		return "", nil, err
	}
	source := rec.SourceFiles[0].Path
	dest := rec.Files[0].Path
	expectedDir := filepath.Join(root, "Импорт VOD", identity.Platform)
	allowedSource := source == filepath.Join(expectedDir, ".jeyvo-vod-"+job.ID+".ts") || source == filepath.Join(expectedDir, ".jeyvo-vod-"+job.ID+".mp4")
	expectedDest := filepath.Join(expectedDir, identity.Platform+"-"+identity.ID+"-"+job.ID+".mp4")
	if !allowedSource || filepath.Clean(dest) != filepath.Clean(expectedDest) || filepath.Clean(source) == filepath.Clean(dest) {
		return "", nil, errors.New("Файлы не принадлежат выбранному импорту VOD")
	}
	checkedSource, err := validateDeletePath(source, root)
	if err != nil {
		return "", nil, fmt.Errorf("Исходник недоступен или небезопасен: %w", err)
	}
	if _, err = validateDeletePath(dest, root); err != nil {
		return "", nil, fmt.Errorf("Итоговый MP4 недоступен или небезопасен: %w", err)
	}
	stat, err := os.Lstat(checkedSource)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() < 1 {
		return "", nil, errors.New("Исходник отсутствует или имеет неверный тип")
	}
	if rec.SourceFiles[0].Bytes > 0 && rec.SourceFiles[0].Bytes != stat.Size() {
		return "", nil, errors.New("Размер исходника изменился после импорта")
	}
	return checkedSource, stat, nil
}

func vodSourceCleanupInfo(rec Record, job jobs.Job, settings Settings) vodSourceStatus {
	out := vodSourceStatus{}
	if len(rec.SourceFiles) == 0 {
		return out
	}
	_, stat, err := vodSourceForJob(rec, job, settings)
	if err != nil {
		out.Reason = err.Error()
		return out
	}
	out.Present = true
	out.Bytes = stat.Size()
	if job.State != jobs.Done {
		out.Reason = "Импорт ещё не завершён: повторите задачу, если она остановилась на архиве чата"
		return out
	}
	if err = vodCanDiscardSource(rec); err != nil {
		out.Reason = err.Error()
		return out
	}
	mp4, err := os.Lstat(rec.Files[0].Path)
	if err != nil || !mp4.Mode().IsRegular() || mp4.Size() != rec.Files[0].Bytes || mp4.ModTime().After(rec.Verification.CheckedAt.Add(2*time.Second)) {
		out.Reason = "MP4 изменился после последней проверки: выполните полную проверку заново"
		return out
	}
	if os.SameFile(stat, mp4) {
		out.Reason = "Исходник и MP4 ссылаются на один физический файл"
		return out
	}
	out.Allowed = true
	return out
}

func vodCanDiscardSource(rec Record) error {
	if len(rec.SourceFiles) != 1 {
		return errors.New("Исходник не зарегистрирован")
	}
	if rec.RecoveryPartial || len(rec.RemuxErrors) > 0 {
		return errors.New("Запись неполная или её сборка завершилась с ошибками")
	}
	if rec.Verification.Status != "verified" || !strings.Contains(rec.Verification.Warning, "Полная проверка декодирования FFmpeg пройдена") {
		return errors.New("Сначала выполните полную проверку декодирования MP4 через FFmpeg")
	}
	if rec.Verification.CheckedAt.IsZero() {
		return errors.New("Дата полной проверки отсутствует")
	}
	if rec.Verification.DurationSeconds <= 0 {
		return errors.New("Длительность проверенного MP4 неизвестна")
	}
	// The manifest duration is separately retained in the imported source.
	// Never delete the source when the MP4 is significantly shorter.
	imported := rec.SourceFiles[0].Duration
	verified := rec.Verification.DurationSeconds
	if imported <= 0 || math.Abs(imported-verified) > math.Max(10, imported*0.015) {
		return errors.New("Длительность MP4 не совпадает с архивом исходных сегментов")
	}
	return nil
}

// A destructive request must be explicit and safe even when called directly.
// History is updated BEFORE unlinking, so a crash can at worst leave an
// untracked original on disk instead of silently losing a required source.
func (m *Manager) cleanupVODSource(job jobs.Job) (int64, error) {
	persisted, err := m.queue.Get(job.ID)
	if err != nil || persisted.Kind != jobs.ImportVOD || persisted.RecordID != job.RecordID || persisted.State != jobs.Done {
		return 0, errors.New("Удаление доступно только после завершения существующей задачи импорта")
	}
	var request vodImportRequest
	if json.Unmarshal([]byte(persisted.Body), &request) != nil || !request.Video {
		return 0, errors.New("Неверные параметры сохранённого импорта")
	}
	imported, parseErr := parseVODURL(request.URL)
	if parseErr != nil {
		return 0, errors.New("Импортированный URL недействителен")
	}
	job = persisted
	m.store.actionsMu.Lock()
	defer m.store.actionsMu.Unlock()
	for _, current := range m.queue.List() {
		if current.RecordID != job.RecordID {
			continue
		}
		if current.State == jobs.Pending || current.State == jobs.Running || current.State == jobs.Cancelling {
			return 0, errors.New("Сначала дождитесь завершения всех задач этой записи")
		}
	}
	rec, ok := findRecordByID(m.store.read().Recordings, job.RecordID)
	if !ok {
		return 0, errors.New("Импортированная запись не найдена")
	}
	if rec.ImportVODID != imported.ID || rec.ImportSourceURL != imported.URL {
		return 0, errors.New("Запись не соответствует параметрам задачи импорта")
	}
	path, stat, err := vodSourceForJob(rec, job, m.store.read().Settings)
	if err != nil {
		return 0, err
	}
	if err = vodCanDiscardSource(rec); err != nil {
		return 0, err
	}
	for _, other := range m.store.read().Recordings {
		if other.ID == rec.ID {
			continue
		}
		for _, part := range append(append([]Part(nil), other.Files...), other.SourceFiles...) {
			if filepath.Clean(part.Path) == filepath.Clean(path) {
				return 0, errors.New("Исходник используется ещё одной записью")
			}
		}
	}
	mp4, err := os.Lstat(rec.Files[0].Path)
	if err != nil || !mp4.Mode().IsRegular() || mp4.Size() != rec.Files[0].Bytes {
		return 0, errors.New("Размер готового MP4 изменился: повторите полную проверку")
	}
	if mp4.ModTime().After(rec.Verification.CheckedAt.Add(2 * time.Second)) {
		return 0, errors.New("Готовый MP4 изменился после проверки: выполните её заново")
	}
	if os.SameFile(stat, mp4) {
		return 0, errors.New("Исходник и MP4 ссылаются на один физический файл")
	}
	updated := rec
	updated.SourceFiles = nil
	if err = m.store.updateRecord(updated); err != nil {
		return 0, err
	}
	if err = os.Remove(path); err != nil {
		// Preserve the registration when deletion fails (e.g. file held by
		// another Windows process). Never remove the MP4 or its sidecars.
		if rollbackErr := m.store.updateRecord(rec); rollbackErr != nil {
			return 0, fmt.Errorf("исходник не удалён: %w; восстановить запись в каталоге не удалось: %v", err, rollbackErr)
		}
		return 0, fmt.Errorf("исходник не удалён: %w", err)
	}
	m.logJobDiagnostic("info", "system", rec.ID, job.ID, "vod_source_removed", "Удалён проверенный исходный поток VOD (%s); MP4 сохранён", humanBytes(stat.Size()))
	return stat.Size(), nil
}

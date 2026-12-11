package app

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// RawCaptureSource is a read-only, fixed-size snapshot of a registered source.
// While a recording is running, FileBytes can exceed CommittedBytes because
// the next HTTP segment is not yet fsynced/checkpointed. Only the committed
// prefix may be transferred over the HTTP API.
type RawCaptureSource struct {
	Index          int        `json:"index"`
	Track          string     `json:"track"`
	Path           string     `json:"path"`
	FileName       string     `json:"filename"`
	FileBytes      int64      `json:"file_bytes"`
	CommittedBytes int64      `json:"committed_bytes"`
	Duration       float64    `json:"duration_seconds"`
	Growing        bool       `json:"growing"`
	Available      bool       `json:"available"`
	LastSequence   *uint64    `json:"last_sequence,omitempty"`
	LastCommitted  *time.Time `json:"last_committed_at,omitempty"`
	Error          string     `json:"error,omitempty"`
}

type rawSourceHandle struct {
	status RawCaptureSource
	file   *os.File
}

func registeredTSSources(rec Record) []Part {
	// When already published, prefer the durable, visible source paths. On
	// older recordings the only original might still be in rec.Files.
	var parts []Part
	for _, source := range rec.SourceFiles {
		if captureSourceExtension(source.Path) != "" {
			parts = append(parts, source)
		}
	}
	// Finished movie/TS outputs are available via /video and aren't a second
	// capture source when the original TS is already catalogued.
	if len(parts) > 0 && rec.Status != "recording" && rec.Status != "interrupted" && rec.Status != "finalizing" {
		return parts
	}
	for i, source := range rec.Files {
		if captureSourceExtension(source.Path) == "" {
			continue
		}
		// A finished output MP4 must not be mistaken for a raw fMP4. Only
		// explicitly recorded originals (SourceFiles) or active HLS work
		// parts qualify as source videos.
		if captureSourceExtension(source.Path) == ".mp4" &&
			rec.Status != "recording" && rec.Status != "interrupted" && rec.Status != "finalizing" {
			continue
		}
		if captureSourceExtension(source.Path) == ".mp4" {
			// Only the native HLS fragment path is a source. Muxed parts,
			// processed outputs and unrelated MP4 files are not.
			expected := filepath.Join(workDirFor(rec.OutputStem), fmt.Sprintf("part-%04d.mp4.part", i+1))
			if filepath.Clean(source.Path) != expected && filepath.Clean(source.Path) != strings.TrimSuffix(expected, ".part") {
				continue
			}
		}
		if visible, ok := verifiedPublishedSource(rec.OutputStem, i+1, source); ok {
			source = visible
		}
		already := false
		for _, previous := range parts {
			if sameFilePath(previous.Path, source.Path) {
				already = true
				break
			}
		}
		if !already {
			parts = append(parts, source)
		}
	}
	return parts
}

func openRawCaptureSource(rec Record, settings Settings, part Part, index int) rawSourceHandle {
	result := rawSourceHandle{status: RawCaptureSource{
		Index: index, Path: part.Path, FileName: filepath.Base(part.Path), Duration: part.Duration,
	}}
	result.status.Track = "video"
	if strings.Contains(filepath.Base(part.Path), ".audio.") {
		result.status.Track = "audio"
	}
	root := rootForRecord(rec, settings)
	if root == "" || !filepath.IsAbs(part.Path) || captureSourceExtension(part.Path) == "" {
		result.status.Error = "Файл не зарегистрирован как исходный TS/fMP4"
		return result
	}
	if _, err := validateDeletePath(part.Path, root); err != nil {
		result.status.Error = "Исходник отсутствует или недоступен"
		return result
	}
	f, err := os.Open(part.Path)
	if err != nil {
		result.status.Error = "Не удалось открыть исходник"
		return result
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		result.status.Error = "Исходник перестал быть обычным файлом"
		return result
	}
	result.file = f
	result.status.FileBytes = st.Size()
	result.status.CommittedBytes = st.Size()
	// An active TS or fMP4 source is checkpointed; aliases are the same inode.
	// A published source is a hard link to it and must be treated identically.
	activeSources := append([]Part(nil), rec.Files...)
	if audioPath := activePublishedAudioPath(rec, part.Path); audioPath != "" {
		activeSources = append(activeSources, Part{Path: audioPath})
	}
	for _, active := range activeSources {
		if !strings.HasSuffix(active.Path, ".ts.part") && !strings.HasSuffix(active.Path, ".mp4.part") && !strings.HasSuffix(active.Path, ".aac.part") {
			continue
		}
		original, statErr := os.Lstat(active.Path)
		if statErr != nil || !original.Mode().IsRegular() || !os.SameFile(original, st) {
			continue
		}
		result.status.Growing = rec.Status == "recording" || rec.Status == "interrupted"
		result.status.CommittedBytes = 0 // fail closed until the checkpoint passes
		cp, err := loadSegmentCheckpoint(active.Path)
		if err != nil || cp.Bytes <= 0 || cp.Bytes > st.Size() || cp.Version != 2 ||
			(strings.HasSuffix(active.Path, ".ts.part") && (cp.Bytes < 188 || cp.Bytes%188 != 0)) {
			result.status.Error = "Нет подтверждённой контрольной точки исходника"
			return result
		}
		if strings.HasSuffix(active.Path, ".mp4.part") && cp.InitBytes == 0 {
			result.status.Error = "Нет подтверждённого fMP4 init"
			return result
		}
		if err := validateCheckpointTail(f, cp); err != nil {
			result.status.Error = "Контрольная сумма последнего сегмента не совпадает"
			return result
		}
		seq := cp.Sequence
		when := cp.UpdatedAt
		result.status.LastSequence = &seq
		result.status.LastCommitted = &when
		result.status.CommittedBytes = cp.Bytes
		result.status.Duration = cp.Duration
		result.status.Available = cp.Bytes > 0
		return result
	}
	// An orphan .part file without a matching registered active capture is
	// never downloadable. It may contain an uncommitted crash tail.
	if strings.HasSuffix(part.Path, ".ts.part") || strings.HasSuffix(part.Path, ".mp4.part") || strings.HasSuffix(part.Path, ".aac.part") {
		result.status.CommittedBytes = 0
		result.status.Error = "Незавершённый исходник не подтверждён журналом"
		return result
	}
	// A final TS is no longer modified by the capture worker. It may be a
	// completed primary file or an archived, hardlinked source.
	result.status.Available = result.status.CommittedBytes > 0
	return result
}

// GET /api/recordings/{id}/sources: current source state, no media bytes.
// GET/HEAD /api/recordings/{id}/sources/{1-based index}: fixed checkpointed
// byte prefix with Range support; never follows arbitrary client paths.
func (a *API) handleRecordingSources(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/recordings/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	path := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if len(path) < 2 || len(path) > 3 || path[1] != "sources" {
		return false
	}
	if len(path) == 3 && path[2] == "" {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpapi.WriteError(w, http.StatusMethodNotAllowed, "Метод не поддерживается")
		return true
	}
	id := path[0]
	if id == "" || strings.ContainsAny(id, "\\\x00") {
		httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
		return true
	}
	state := a.store.read()
	var record Record
	found := false
	for _, rec := range state.Recordings {
		if rec.ID == id {
			record, found = rec, true
			break
		}
	}
	if !found {
		httpapi.WriteError(w, http.StatusNotFound, "Запись не найдена")
		return true
	}
	parts := registeredTSSources(record)
	if len(path) == 2 {
		rows := make([]RawCaptureSource, 0, len(parts))
		for i, part := range parts {
			handle := openRawCaptureSource(record, state.Settings, part, i+1)
			rows = append(rows, handle.status)
			if handle.file != nil {
				_ = handle.file.Close()
			}
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"status": record.Status, "sources": rows})
		return true
	}
	index, err := strconv.Atoi(path[2])
	if err != nil || index < 1 || index > len(parts) {
		httpapi.WriteError(w, http.StatusNotFound, "Исходник не найден")
		return true
	}
	selected := openRawCaptureSource(record, state.Settings, parts[index-1], index)
	if selected.file != nil {
		defer selected.file.Close()
	}
	if !selected.status.Available || selected.file == nil {
		httpapi.WriteError(w, http.StatusConflict, "Нет подтверждённых байтов исходной записи")
		return true
	}
	stat, err := selected.file.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() < selected.status.CommittedBytes {
		httpapi.WriteError(w, http.StatusConflict, "Исходный файл изменился во время проверки")
		return true
	}
	// Serves a fixed snapshot even if the file grows after this HTTP response
	// starts. No arbitrary read of a future, uncommitted segment is possible.
	switch captureSourceExtension(selected.status.Path) {
	case ".mp4":
		w.Header().Set("Content-Type", "video/mp4")
	case ".aac":
		w.Header().Set("Content-Type", "audio/aac")
	default:
		w.Header().Set("Content-Type", "video/mp2t")
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", selected.status.FileName))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Jeyvo-Committed-Bytes", strconv.FormatInt(selected.status.CommittedBytes, 10))
	view := io.NewSectionReader(selected.file, 0, selected.status.CommittedBytes)
	http.ServeContent(w, r, selected.status.FileName, time.Time{}, view)
	return true
}

package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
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

func monitorEventFilter(r *http.Request) (MonitorEventFilter, error) {
	q := r.URL.Query()
	f := MonitorEventFilter{Level: strings.ToLower(strings.TrimSpace(q.Get("level"))), Kind: strings.ToLower(strings.TrimSpace(q.Get("kind"))), ChannelID: q.Get("channel_id"), RecordID: q.Get("record_id"), JobID: q.Get("job_id"), Query: strings.TrimSpace(q.Get("q")), Limit: 100}
	if len(f.Query) > 120 || len(f.ChannelID) > 128 || len(f.RecordID) > 128 || len(f.JobID) > 128 {
		return f, errors.New("слишком длинный фильтр")
	}
	if f.Level != "" && f.Level != "info" && f.Level != "warning" && f.Level != "error" {
		return f, errors.New("неверный уровень события")
	}
	if f.Kind != "" && f.Kind != "recording" && f.Kind != "automation" && f.Kind != "connection" && f.Kind != "recovery" && f.Kind != "general" && f.Kind != "processing" && f.Kind != "system" && f.Kind != "ffmpeg" && f.Kind != "ffprobe" {
		return f, errors.New("неверный тип события")
	}
	if value := q.Get("collapse_eventsub_repeats"); value != "" {
		if value != "1" && value != "0" {
			return f, errors.New("неверный параметр collapse_eventsub_repeats")
		}
		f.CollapseEventSubRepeats = value == "1"
	}
	if s := q.Get("limit"); s != "" {
		n, e := strconv.Atoi(s)
		if e != nil || n < 1 || n > 200 {
			return f, errors.New("limit должен быть от 1 до 200")
		}
		f.Limit = n
	}
	if s := q.Get("offset"); s != "" {
		n, e := strconv.Atoi(s)
		if e != nil || n < 0 || n > 100000 {
			return f, errors.New("offset должен быть от 0 до 100000")
		}
		f.Offset = n
	}
	for _, v := range []struct {
		key  string
		dest *time.Time
	}{{"since", &f.Since}, {"until", &f.Until}} {
		if text := q.Get(v.key); text != "" {
			parsed, e := time.Parse(time.RFC3339, text)
			if e != nil {
				return f, fmt.Errorf("неверная дата %s: нужен RFC3339", v.key)
			}
			*v.dest = parsed
		}
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && f.Since.After(f.Until) {
		return f, errors.New("since позже until")
	}
	return f, nil
}

func monitorRange(s string) (time.Duration, error) {
	switch s {
	case "", "1h":
		return time.Hour, nil
	case "15m":
		return 15 * time.Minute, nil
	case "6h":
		return 6 * time.Hour, nil
	case "24h":
		return 24 * time.Hour, nil
	default:
		return 0, errors.New("range: 15m, 1h, 6h или 24h")
	}
}

func (a *API) serveMonitor(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/monitor/snapshot":
		httpapi.WriteJSON(w, 200, a.manager.monitorSnapshot())
	case "/api/monitor/history":
		dur, err := monitorRange(r.URL.Query().Get("range"))
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return
		}
		httpapi.WriteJSON(w, 200, a.manager.telemetry.History(time.Now().Add(-dur), 720))
	case "/api/monitor/events", "/api/monitor/events/export":
		filter, err := monitorEventFilter(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return
		}
		if strings.HasSuffix(r.URL.Path, "/export") {
			filter.CollapseEventSubRepeats = false // raw audit export always contains the full history
			filter.Limit = 50000
			filter.Offset = 0
		}
		result, err := a.manager.diagnostics.List(filter)
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось прочитать журнал событий")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/export") {
			w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
			w.Header().Set("Content-Disposition", "attachment; filename=jeyvo-events.jsonl")
			for i := len(result.Events) - 1; i >= 0; i-- {
				_ = json.NewEncoder(w).Encode(result.Events[i])
			}
			return
		}
		httpapi.WriteJSON(w, 200, result)
	case "/api/monitor/record-report":
		bundle, err := a.recordReport(r.URL.Query().Get("record_id"))
		if errors.Is(err, os.ErrNotExist) {
			httpapi.WriteError(w, 404, "Запись не найдена")
			return
		}
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось создать отчёт записи")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", "attachment; filename=jeyvo-record-diagnostics.zip")
		w.WriteHeader(200)
		_, _ = w.Write(bundle)
	case "/api/monitor/report":
		data, err := a.monitorReport()
		if err != nil {
			httpapi.WriteError(w, 500, "Не удалось создать диагностический архив")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", "attachment; filename=jeyvo-diagnostics.zip")
		w.WriteHeader(200)
		_, _ = w.Write(data)
	default:
		httpapi.WriteError(w, 404, "Не найдено")
	}
}

// The generated bundle intentionally excludes state.json, raw HLS URLs,
// stream files, chat, authorization headers, Telegram tokens and outbox bodies.
func (a *API) monitorReport() ([]byte, error) {
	var body bytes.Buffer
	z := zip.NewWriter(&body)
	put := func(name string, value any) error {
		writer, err := z.Create(name)
		if err != nil {
			return err
		}
		return json.NewEncoder(writer).Encode(value)
	}
	sample := a.manager.metrics.Snapshot(a.manager)
	// These paths are personal and unrelated to diagnosing the recorder.
	delete(sample, "disk_path")
	events, err := a.manager.diagnostics.List(MonitorEventFilter{Limit: 3000})
	if err != nil {
		_ = z.Close()
		return nil, err
	}
	status := a.manager.monitorSnapshot()
	if err = put("summary.json", map[string]any{
		"version": version, "generated_at": time.Now().UTC(), "system": sample, "capture": status,
		"note": "Логи и события автоматически очищены от известных токенов и подписанных URL. Проверьте архив перед передачей третьим лицам.",
	}); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("metrics.json", a.manager.telemetry.History(time.Now().Add(-24*time.Hour), 720)); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("events.json", events); err != nil {
		_ = z.Close()
		return nil, err
	}
	if err = put("recording-status.json", func() any {
		data := a.store.read()
		records := make([]map[string]any, 0, 100)
		for i, rec := range data.Recordings {
			if i >= 100 {
				break
			}
			records = append(records, map[string]any{"id": rec.ID, "channel_id": rec.ChannelID, "status": rec.Status, "capture_end_state": rec.CaptureEndState, "bytes": rec.Bytes, "missing_segments": rec.MissingSegments, "reconnects": rec.Reconnects, "segment_retries": rec.SegmentRetries, "recovered_segments": rec.RecoveredSegments, "started_at": rec.StartedAt, "ended_at": rec.EndedAt, "reason": redactDiagnostics(rec.Reason)})
		}
		return records
	}()); err != nil {
		_ = z.Close()
		return nil, err
	}
	logfile := filepath.Join(filepath.Dir(a.store.file), "app.log")
	tail, err := readDiagnosticLogTail(logfile, 128<<10)
	if err == nil {
		fw, creationErr := z.Create("server.log")
		if creationErr != nil {
			_ = z.Close()
			return nil, creationErr
		}
		if _, err = io.WriteString(fw, sanitizeDiagnosticLog(tail)); err != nil {
			_ = z.Close()
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = z.Close()
		return nil, err
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	return body.Bytes(), nil
}

func readDiagnosticLogTail(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return "", err
	}
	start := stat.Size() - limit
	if start < 0 {
		start = 0
	}
	if _, err = f.Seek(start, io.SeekStart); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", err
	}
	if start > 0 {
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			raw = raw[i+1:]
		}
	}
	return string(raw), nil
}

// Sanitize every individual log line without truncating the entire tail.
func sanitizeDiagnosticLog(tail string) string {
	lines := strings.Split(tail, "\n")
	for i, s := range lines {
		lines[i] = redactDiagnostics(s)
	}
	return strings.Join(lines, "\n")
}

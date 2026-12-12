package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/twitchchat"
)

type RecordingMarker struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	AtSeconds float64   `json:"at_seconds"`
	CreatedAt time.Time `json:"created_at"`
}

// Keep the persisted chat archive's wire shape unchanged.
type TwitchChatMessage = twitchchat.Message
type TwitchChatBadge = twitchchat.Badge
type TwitchNamedEmote = twitchchat.NamedEmote

func markerPath(r Record) string {
	if r.OutputStem == "" {
		return ""
	}
	return r.OutputStem + ".markers.json"
}
func listRecordMarkers(rec Record) ([]RecordingMarker, error) {
	path := markerPath(rec)
	if path == "" {
		return []RecordingMarker{}, nil
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("неверный путь маркеров")
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []RecordingMarker{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("неверный файл маркеров")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []RecordingMarker{}, nil
	}
	if err != nil {
		return nil, err
	}
	var markers []RecordingMarker
	if err = json.Unmarshal(b, &markers); err != nil {
		return nil, err
	}
	if markers == nil {
		markers = []RecordingMarker{}
	}
	return markers, nil
}

// validateMarker is shared by create and edit: never persist NaN or infinity,
// which would otherwise break the atomic JSON document.
func validateMarker(label string, seconds float64) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" || utf8.RuneCountInString(label) > 160 || strings.ContainsRune(label, '\x00') || !utf8.ValidString(label) {
		return "", errors.New("название маркера должно содержать от 1 до 160 символов")
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 7*24*3600 {
		return "", errors.New("некорректное время маркера")
	}
	return label, nil
}

func saveRecordMarkers(rec Record, markers []RecordingMarker) error {
	path := markerPath(rec)
	if path == "" || !filepath.IsAbs(path) {
		return errors.New("у записи отсутствует корректный путь вывода")
	}
	content, err := json.MarshalIndent(markers, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, content, 0600)
}

func addRecordMarker(rec Record, label string, seconds float64) (RecordingMarker, error) {
	label, err := validateMarker(label, seconds)
	if err != nil {
		return RecordingMarker{}, err
	}
	if markerPath(rec) == "" {
		return RecordingMarker{}, errors.New("у записи отсутствует путь вывода")
	}
	old, err := listRecordMarkers(rec)
	if err != nil {
		return RecordingMarker{}, err
	}
	if len(old) >= 5000 {
		return RecordingMarker{}, errors.New("превышен лимит маркеров")
	}
	marker := RecordingMarker{ID: newID(), Label: label, AtSeconds: seconds, CreatedAt: time.Now().UTC()}
	old = append(old, marker)
	if err := saveRecordMarkers(rec, old); err != nil {
		return RecordingMarker{}, err
	}
	return marker, nil
}

func updateRecordMarker(rec Record, id string, label *string, seconds *float64) (RecordingMarker, error) {
	if id == "" {
		return RecordingMarker{}, os.ErrNotExist
	}
	markers, err := listRecordMarkers(rec)
	if err != nil {
		return RecordingMarker{}, err
	}
	for i := range markers {
		if markers[i].ID != id {
			continue
		}
		updated := markers[i]
		if label != nil {
			updated.Label = *label
		}
		if seconds != nil {
			updated.AtSeconds = *seconds
		}
		updated.Label, err = validateMarker(updated.Label, updated.AtSeconds)
		if err != nil {
			return RecordingMarker{}, err
		}
		markers[i] = updated
		if err := saveRecordMarkers(rec, markers); err != nil {
			return RecordingMarker{}, err
		}
		return updated, nil
	}
	return RecordingMarker{}, os.ErrNotExist
}

func deleteRecordMarker(rec Record, id string) error {
	if id == "" {
		return os.ErrNotExist
	}
	markers, err := listRecordMarkers(rec)
	if err != nil {
		return err
	}
	for i := range markers {
		if markers[i].ID != id {
			continue
		}
		// Keep the empty JSON list for consistent backups and safe restores.
		markers = append(markers[:i], markers[i+1:]...)
		return saveRecordMarkers(rec, markers)
	}
	return os.ErrNotExist
}

// Chat offsets are physical JSONL line numbers (not the count of valid messages).
// This is important because a partial/corrupt line must not repeat or skip a
// valid message on the next page. A bounded scan keeps searches responsive.
type ChatPage struct {
	Messages   []TwitchChatMessage `json:"messages"`
	Offset     int                 `json:"offset"`
	Limit      int                 `json:"limit"`
	NextOffset int                 `json:"next_offset"`
	HasMore    bool                `json:"has_more"`
}

func readRecordChatPage(rec Record, offset, limit int, query string) (ChatPage, error) {
	return readFilteredChatPage(rec, offset, limit, query, "")
}

func readFilteredChatPage(rec Record, offset, limit int, query, author string) (ChatPage, error) {
	page := ChatPage{Messages: []TwitchChatMessage{}, Offset: offset, Limit: limit, NextOffset: offset}
	if offset < 0 || offset > 10000000 || limit < 1 || limit > 500 {
		return page, errors.New("неверная страница чата")
	}
	query = strings.ToLower(strings.TrimSpace(query))
	author = strings.TrimSpace(author)
	if utf8.RuneCountInString(query) > 100 || utf8.RuneCountInString(author) > 100 {
		return page, errors.New("слишком длинный поиск")
	}
	if rec.ChatFile == "" {
		return page, nil
	}
	// Never serve a path other than this recording's own sidecar, even if the
	// on-disk history was edited or imported from an older installation.
	if !filepath.IsAbs(rec.ChatFile) || rec.OutputStem == "" || rec.ChatFile != rec.OutputStem+".chat.jsonl" {
		return page, errors.New("неверный путь архива чата")
	}
	// Do not follow a symlink masquerading as a registered sidecar.
	info, err := os.Lstat(rec.ChatFile)
	if errors.Is(err, os.ErrNotExist) {
		return page, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return page, errors.New("неверный файл архива чата")
	}
	file, err := os.Open(rec.ChatFile)
	if err != nil {
		return page, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.Mode().IsRegular() || !os.SameFile(info, stat) {
		return page, errors.New("архив чата недоступен")
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 8192), 1<<20)
	line := 0
	visited := 0
	const maxScan = 50000
	for scanner.Scan() {
		if line < offset {
			line++
			continue
		}
		if (author == "" && len(page.Messages) >= limit) || visited >= maxScan {
			page.HasMore = true
			break
		}
		line++
		visited++
		var msg TwitchChatMessage
		if json.Unmarshal(bytes.TrimSpace(scanner.Bytes()), &msg) != nil {
			continue
		}
		if author != "" && !strings.EqualFold(msg.User, author) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(msg.User+" "+msg.Text), query) {
			continue
		}
		// For sparse author histories only advertise a next page when we
		// find another match or reach the scan budget. Re-read that match.
		if len(page.Messages) == limit {
			page.HasMore = true
			line--
			break
		}
		page.Messages = append(page.Messages, msg)
	}
	if err := scanner.Err(); err != nil {
		return page, err
	}
	page.NextOffset = line
	return page, nil
}

// The original helper remains available to library and regression tests.
func readRecordChat(rec Record, offset, limit int) ([]TwitchChatMessage, error) {
	page, err := readRecordChatPage(rec, offset, limit, "")
	return page.Messages, err
}

func recordSidecars(r Record) []string {
	var out []string
	if r.ChatFile != "" && r.ChatFile == r.OutputStem+".chat.jsonl" {
		out = append(out, r.ChatFile)
	}
	if p := markerPath(r); p != "" {
		out = append(out, p)
	}
	if p := chatEmoteSnapshotPath(r); p != "" {
		out = append(out, p)
	}
	if p := chatSyncPath(r); p != "" {
		out = append(out, p)
	}
	if p := captureTimelinePath(r); p != "" {
		out = append(out, p)
	}
	return out
}
func ensureRecordingFile(path string) error {
	if filepath.IsAbs(path) {
		return nil
	}
	return errors.New("неверный путь аннотации")
}

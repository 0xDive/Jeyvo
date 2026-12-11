package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var dayFolderName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// printRecordingPaths is a read-only diagnosis tool. It never creates output
// directories or modifies the state, and never prints Twitch/Telegram secrets.
func printRecordingPaths(dataDir string, now time.Time, out io.Writer) error {
	raw, err := os.ReadFile(filepath.Join(dataDir, "state.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("чтение настроек: %w", err)
	}
	var state DiskState
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &state); err != nil {
			return fmt.Errorf("чтение настроек: %w", err)
		}
	}
	if strings.TrimSpace(state.Settings.RecordingsDir) == "" {
		state.Settings = defaultSettings(dataDir)
		fmt.Fprintln(out, "Настройки ещё не сохранены; показан путь по умолчанию.")
	}
	root := filepath.Clean(state.Settings.RecordingsDir)
	fmt.Fprintf(out, "Корень записей: %s\n", root)
	fmt.Fprintln(out, "Схема: <корень>/<канал>/<дата>/<название эфира>.mp4")
	lowerRoot := strings.ToLower(filepath.Base(root))
	switch {
	case dayFolderName.MatchString(filepath.Base(root)):
		fmt.Fprintln(out, "ВНИМАНИЕ: корень уже оканчивается датой. Jeyvo добавляет канал и дату повторно. Измените путь в Настройках на общую папку.")
	case strings.HasSuffix(lowerRoot, " - parts") || lowerRoot == ".jeyvo":
		fmt.Fprintln(out, "ВНИМАНИЕ: указан каталог временных частей, а не корень записей. Исправьте папку в Настройках.")
	}
	if len(state.Channels) == 0 {
		fmt.Fprintln(out, "Каналы пока не добавлены.")
	}
	for _, ch := range state.Channels {
		name := strings.TrimSpace(ch.Name)
		if name == "" {
			name = "channel"
		}
		if strings.EqualFold(safeName(name, 60), filepath.Base(root)) {
			fmt.Fprintf(out, "ВНИМАНИЕ: корень совпадает с именем канала %q, оно будет добавлено повторно.\n", name)
		}
		dayDir := recordingDayFolder(root, name, now)
		sampleStem := filepath.Join(dayDir, now.Format("2006-01-02_15-04-05")+" - "+safeName(name, 45))
		fmt.Fprintf(out, "\nКанал: %s\n", name)
		fmt.Fprintf(out, "  Готовые файлы: %s\n", dayDir)
		fmt.Fprintf(out, "  Временные части: %s\n", workDirFor(sampleStem))
		fmt.Fprintf(out, "  Если объединение не удалось: %s\n", sampleStem+" - parts")
	}
	fmt.Fprintln(out, "\nКоманда ничего не изменяла и не переносила.")
	return nil
}

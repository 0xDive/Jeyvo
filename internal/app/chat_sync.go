package app

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/atomicfile"
)

// Chat time is captured relative to the recording start; a media file with
// missing/trimmed leading HLS segments may have a different timeline.
// offset_seconds is added to video.currentTime when looking up chat messages.
// Persist the correction alongside the recording so the same adjustment works
// from another browser or over the protected remote web interface.
type ChatSync struct {
	Version       int `json:"version"`
	OffsetSeconds int `json:"offset_seconds"`
}

const maxChatSyncSeconds = 6 * 3600

func chatSyncPath(rec Record) string {
	if rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) {
		return ""
	}
	return rec.OutputStem + ".chat-sync.json"
}

func readChatSync(rec Record) (ChatSync, error) {
	value := ChatSync{Version: 1}
	path := chatSyncPath(rec)
	if path == "" {
		return value, errors.New("неверный путь записи")
	}
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return value, nil
	}
	if err != nil {
		return value, err
	}
	if !before.Mode().IsRegular() || before.Size() > 4096 {
		return value, errors.New("неверный файл синхронизации")
	}
	file, err := os.Open(path)
	if err != nil {
		return value, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return value, errors.New("файл синхронизации изменился")
	}
	// Bounded decode: arbitrary JSON or untrusted sidecars cannot occupy RAM.
	raw := make([]byte, before.Size())
	if _, err := io.ReadFull(file, raw); err != nil {
		return value, err
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return ChatSync{}, err
	}
	if value.Version != 1 || value.OffsetSeconds < -maxChatSyncSeconds || value.OffsetSeconds > maxChatSyncSeconds {
		return ChatSync{}, errors.New("неверное смещение чата")
	}
	return value, nil
}

func writeChatSync(rec Record, offset int) (ChatSync, error) {
	value := ChatSync{Version: 1, OffsetSeconds: offset}
	path := chatSyncPath(rec)
	if path == "" || offset < -maxChatSyncSeconds || offset > maxChatSyncSeconds {
		return ChatSync{}, errors.New("неверное смещение чата")
	}
	if before, err := os.Lstat(path); err == nil {
		if !before.Mode().IsRegular() {
			return ChatSync{}, errors.New("неверный файл синхронизации")
		}
	} else if !os.IsNotExist(err) {
		return ChatSync{}, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return ChatSync{}, err
	}
	if err := atomicfile.Write(path, raw, 0600); err != nil {
		return ChatSync{}, err
	}
	return value, nil
}

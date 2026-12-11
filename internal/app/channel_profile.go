package app

import (
	"errors"
	"path/filepath"
	"strings"
)

// ChannelProfile contains optional channel-specific overrides. Empty values
// inherit global settings, including records migrated from v4.4 and earlier.
// A nil TelegramEnabled inherits global notification behavior.
type ChannelProfile struct {
	RecordingsDir   string `json:"recordings_dir,omitempty"`
	OutputContainer string `json:"output_container,omitempty"`
	VideoMode       string `json:"video_mode,omitempty"`
	GPUBackend      string `json:"gpu_backend,omitempty"`
	TelegramEnabled *bool  `json:"telegram_enabled,omitempty"`
	ChatEnabled     bool   `json:"chat_enabled,omitempty"`
}

func validateChannelProfile(p ChannelProfile) error {
	if p.RecordingsDir != "" {
		if !filepath.IsAbs(p.RecordingsDir) || strings.ContainsAny(p.RecordingsDir, "\x00\r\n") || len(p.RecordingsDir) > 1024 {
			return errors.New("папка канала должна быть абсолютным корректным путём")
		}
	}
	switch p.OutputContainer {
	case "", "mp4", "mov", "ts":
	default:
		return errors.New("формат канала: mp4, mov или ts")
	}
	switch p.VideoMode {
	case "", VideoCopy, VideoH264, VideoHEVC:
	default:
		return errors.New("обработка канала: copy, h264 или hevc")
	}
	switch p.GPUBackend {
	case "", "auto", "nvenc", "videotoolbox":
	default:
		return errors.New("GPU канала: auto, nvenc или videotoolbox")
	}
	return nil
}

func applyChannelProfile(global Settings, ch Channel) Settings {
	p := ch.Profile
	if p.RecordingsDir != "" {
		global.RecordingsDir = filepath.Clean(p.RecordingsDir)
	}
	if p.OutputContainer != "" {
		global.OutputContainer = p.OutputContainer
	}
	if p.VideoMode != "" {
		global.VideoMode = p.VideoMode
	}
	if p.GPUBackend != "" {
		global.GPUBackend = p.GPUBackend
	}
	if p.TelegramEnabled != nil && !*p.TelegramEnabled {
		global.TelegramToken = ""
		global.TelegramChatID = ""
	}
	return global
}

// RecordingsRoot is fixed at record creation: changing a channel profile must
// not break restore, deletion or verification of an older recording.
func rootForRecord(rec Record, global Settings) string {
	if filepath.IsAbs(rec.RecordingsRoot) {
		return filepath.Clean(rec.RecordingsRoot)
	}
	return global.RecordingsDir
}

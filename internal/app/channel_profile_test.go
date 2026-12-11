package app

import (
	"path/filepath"
	"testing"
)

func TestChannelOverridesAndLegacySettings(t *testing.T) {
	base := Settings{RecordingsDir: filepath.Join(t.TempDir(), "all"), OutputContainer: "mp4", VideoMode: "copy", GPUBackend: "auto", KeepSourceTS: true, TelegramChatID: "123"}
	ch := Channel{Name: "Неля", Quality: "best"}
	unchanged := applyChannelProfile(base, ch)
	if unchanged.RecordingsDir != base.RecordingsDir || unchanged.VideoMode != "copy" || !unchanged.KeepSourceTS {
		t.Fatalf("legacy channel lost defaults: %+v", unchanged)
	}
	off := false
	ch.Profile = ChannelProfile{RecordingsDir: filepath.Join(t.TempDir(), "custom"), OutputContainer: "mov", VideoMode: "hevc", GPUBackend: "nvenc", TelegramEnabled: &off, ChatEnabled: true}
	got := applyChannelProfile(base, ch)
	if got.RecordingsDir != ch.Profile.RecordingsDir || got.OutputContainer != "mov" || got.VideoMode != "hevc" || got.GPUBackend != "nvenc" || got.TelegramChatID != "" {
		t.Fatalf("overrides not applied: %+v", got)
	}
	if base.OutputContainer != "mp4" || base.TelegramChatID != "123" {
		t.Fatal("changed global settings")
	}
}

func TestChannelProfileValidation(t *testing.T) {
	ch := Channel{URL: "https://www.twitch.tv/nelyaray", Name: "Неля", Quality: "best", Enabled: true}
	ch.Profile = ChannelProfile{RecordingsDir: "relative/dir"}
	if err := validateChannel(ch); err == nil {
		t.Fatal("relative directory should be rejected")
	}
	ch.Profile = ChannelProfile{VideoMode: "untrusted-executable"}
	if err := validateChannel(ch); err == nil {
		t.Fatal("unsupported mode should be rejected")
	}
}

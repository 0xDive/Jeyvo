package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/privatefile"
)

func TestJeyvoDefaultDataAndRecordingPaths(t *testing.T) {
	conf, err := userConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := defaultDataDir(), filepath.Join(conf, "Jeyvo"); got != want {
		t.Fatalf("default data directory: got %q, want %q", got, want)
	}
	if media := defaultSettings(t.TempDir()).RecordingsDir; filepath.Base(media) != "Jeyvo_Recordings" {
		t.Fatalf("unexpected default recordings directory: %s", media)
	}
}

func TestJeyvoBackupPassphraseFromEnvironment(t *testing.T) {
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", "jeyvo_backup_password_459")
	if got, err := backupPassphrase(); err != nil || got != "jeyvo_backup_password_459" {
		t.Fatalf("valid passphrase rejected: %q: %v", got, err)
	}
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", "short")
	if _, err := backupPassphrase(); err == nil {
		t.Fatal("expected passphrase length validation")
	}
}

func TestJeyvoLoadsSavedStateAndTwitchLogin(t *testing.T) {
	dir := t.TempDir()
	recordings := filepath.Join(dir, "saved-recordings")
	state := DiskState{Settings: defaultSettings(dir), Channels: []Channel{{ID: "twitch", Name: "stintik", Enabled: true, URL: "https://twitch.tv/stintik"}}}
	state.Settings.RecordingsDir = recordings
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	cred := twitchCredential{Token: strings.Repeat("a", 30), Login: "stintik", UserID: "123"}
	serialized, err := json.Marshal(cred)
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.Write(filepath.Join(dir, "twitch_session.json"), serialized); err != nil {
		t.Fatal(err)
	}
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	loaded := st.read()
	if loaded.Settings.RecordingsDir != recordings || len(loaded.Channels) != 1 || loaded.Channels[0].Name != "stintik" {
		t.Fatalf("saved state changed: %#v", loaded)
	}
	auth, err := newTwitchAuth(dir, &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if status := auth.Status(); !status.Connected || status.Login != "stintik" {
		t.Fatalf("Twitch session not loaded: %+v", status)
	}
	for _, filename := range []string{"state.json", "twitch_session.json"} {
		if _, err := os.Stat(filepath.Join(dir, filename)); err != nil {
			t.Fatal(err)
		}
	}
}

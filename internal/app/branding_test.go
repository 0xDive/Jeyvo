package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/0xDive/jeyvo/internal/instance"
	"github.com/0xDive/jeyvo/internal/privatefile"
)

// A rebrand MUST NOT start in a different empty data dir or invalidate OAuth.
func TestJeyvoReadsLegacyDataAndCredentials(t *testing.T) {
	config, err := os.UserConfigDir()
	if err == nil && defaultDataDir() != filepath.Join(config, "Jeyvo") {
		t.Fatalf("legacy data directory changed: %s", defaultDataDir())
	}
	dir := t.TempDir()
	settings := defaultSettings(dir)
	settings.RecordingsDir = filepath.Join(dir, "Existing Jeyvo Recordings")
	state := DiskState{
		Settings: settings,
		Channels: []Channel{{ID: "existing-channel", Name: "legacy", URL: "https://www.twitch.tv/legacy", Enabled: true}},
	}
	original, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), original, 0600); err != nil {
		t.Fatal(err)
	}

	credential := twitchCredential{Token: "abcdefghijklmnopqrstuvwxyz123456", Login: "legacy", UserID: "1234"}
	twitch, err := json.Marshal(credential)
	if err != nil {
		t.Fatal(err)
	}
	if err = privatefile.Write(filepath.Join(dir, "twitch_session.json"), twitch); err != nil {
		t.Fatal(err)
	}
	event, err := json.Marshal(eventSubToken{ClientID: "abcdefghijklmnop", Access: "legacyaccess", Refresh: "legacyrefresh", User: "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if err = privatefile.Write(filepath.Join(dir, "eventsub.secret"), event); err != nil {
		t.Fatal(err)
	}
	lock, err := instance.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := os.Stat(filepath.Join(dir, ".jeyvo.lock")); err != nil {
		t.Fatal("legacy lock path must be retained", err)
	}

	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	after := st.read()
	if len(after.Channels) != 1 || after.Channels[0].ID != "existing-channel" || after.Settings.RecordingsDir != settings.RecordingsDir {
		t.Fatalf("legacy state lost: %+v %+v", after.Channels, after.Settings)
	}
	a, err := newTwitchAuth(dir, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if a.creds.Token != credential.Token || a.creds.Login != "legacy" {
		t.Fatal("Twitch session lost after rename")
	}
	e, err := newEventSubService(dir, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if e.creds.Refresh != "legacyrefresh" || e.creds.Access != "legacyaccess" {
		t.Fatal("EventSub secret lost after rename")
	}
	saved, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	// newStore may normalize older fields and safely rewrite state.json; data must survive.
	var persisted DiskState
	if err := json.Unmarshal(saved, &persisted); err != nil {
		t.Fatalf("persisted state is unreadable: %v", err)
	}
	if len(persisted.Channels) != 1 || persisted.Channels[0].ID != "existing-channel" || persisted.Settings.RecordingsDir != settings.RecordingsDir {
		t.Fatal("existing channels or recording path changed during rebrand")
	}
	if runtime.GOOS == "windows" {
		t.Log("legacy secrets read using Windows protected file backend")
	}
}

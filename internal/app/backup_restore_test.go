package app

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func createBackupFixture415(t *testing.T) (*Store, []byte) {
	t.Helper()
	st, err := newStore(filepath.Join(t.TempDir(), "metadata"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.createChannelGroup("Обзоры", "")
	if err != nil {
		t.Fatal(err)
	}
	ch := Channel{ID: "stream-1", Name: "One", URL: "https://twitch.tv/streamer?user_private=value", Quality: "best", Enabled: true, GroupID: g.ID,
		Automation: ChannelAutomation{Mode: "window", Timezone: "Europe/Riga", Windows: []CaptureWindow{{Days: []int{1, 2}, Start: "20:00", End: "01:00"}}}}
	if err := st.addChannel(ch); err != nil {
		t.Fatal(err)
	}
	if _, err := st.createChannelView(ChannelView{Name: "Только эта папка", GroupID: g.ID, State: "all", Platform: "all", Enabled: "all", Sort: "name"}); err != nil {
		t.Fatal(err)
	}
	if err := st.change(func(d *DiskState) error {
		d.Settings.TelegramToken = "MY_VERY_SECRET_TG_TOKEN"
		d.Settings.TelegramChatID = "-100100"
		d.Events = append(d.Events, Event{At: time.Now(), Level: "info", Message: "token=SECRET_EVENT_TOKEN"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 125; i++ {
		rec := Record{ID: fmt.Sprintf("rec-%03d", i), Name: "Broadcast", Status: "done", StartedAt: time.Date(2026, 10, 14, 20, 0, i, 0, time.UTC), Bytes: 12345}
		if err := st.addRecord(rec); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if _, err := createBackupZip(&out, snapshotForBackup(st)); err != nil {
		t.Fatal(err)
	}
	return st, out.Bytes()
}

func TestBackupFullHistoryNoTokensAndFreshRestore(t *testing.T) {
	st, data := createBackupFixture415(t)
	parsed, err := parseBackupZip(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.State.Recordings) != 125 || parsed.Manifest.Recordings != 125 || len(parsed.State.Views) != 1 {
		t.Fatal("backup omitted data")
	}
	if bytes.Contains(data, []byte("MY_VERY_SECRET_TG_TOKEN")) || bytes.Contains(data, []byte("SECRET_EVENT_TOKEN")) {
		t.Fatal("sensitive log or Telegram token leaked to ZIP")
	}
	if parsed.State.Settings.TelegramToken != "" {
		t.Fatal("secret in decoded archive")
	}
	if !bytes.Contains(data, []byte("PK")) {
		t.Fatal("not ZIP")
	}
	fresh := filepath.Join(t.TempDir(), "new-install")
	if err := os.MkdirAll(fresh, 0700); err != nil {
		t.Fatal(err)
	}
	if err := restoreBackupToFreshDataDir(fresh, parsed); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newStore(fresh)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.read()
	if len(got.Recordings) != 125 || len(got.Channels) != 1 || len(got.Groups) != 1 || len(got.Views) != 1 {
		t.Fatalf("restore lost history: %d/%d/%d/%d", len(got.Recordings), len(got.Channels), len(got.Groups), len(got.Views))
	}
	if got.Settings.TelegramToken != "" {
		t.Fatal("imported token")
	}
	if got.Channels[0].Automation.Timezone != "Europe/Riga" {
		t.Fatal("schedule missing")
	}
	if err := restoreBackupToFreshDataDir(fresh, parsed); err == nil {
		t.Fatal("overwrote populated data directory")
	}
	if len(st.read().Recordings) != 125 {
		t.Fatal("export changed the source")
	}
}

func TestBackupCorruptionRejection(t *testing.T) {
	_, data := createBackupFixture415(t)
	for _, variant := range [][]byte{nil, []byte("not a ZIP"), data[:len(data)-50], append([]byte(nil), data...)} {
		if len(variant) == len(data) {
			variant[len(variant)-70] ^= 0x20
		}
		if _, err := parseBackupZip(variant); err == nil {
			t.Fatal("corrupt archive accepted")
		}
	}
	if _, err := parseBackupZip(bytes.Repeat([]byte("x"), backupMaxUpload+1)); err == nil {
		t.Fatal("oversized archive accepted")
	}
	b, _ := parseBackupZip(data)
	b.State.Channels[0].GroupID = "missing"
	if err := validatedBackupState(&b.State); err == nil {
		t.Fatal("invalid group ref")
	}
	b.State.Channels[0].GroupID = b.State.Groups[0].ID
	b.State.Settings.TelegramToken = "injected"
	if err := validatedBackupState(&b.State); err == nil {
		t.Fatal("unsafe token")
	}
	// Tampered manifest hash must fail even if ZIP CRCs were reconstructed.
	reader, _ := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, f := range reader.File {
		r, _ := f.Open()
		content, _ := io.ReadAll(r)
		r.Close()
		if f.Name == "metadata.json" {
			content = append(content, []byte(" ")...)
		}
		dst, _ := writer.Create(f.Name)
		_, _ = dst.Write(content)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := parseBackupZip(out.Bytes()); err == nil || !strings.Contains(err.Error(), "контрольная сумма") {
		t.Fatalf("tampered hash accepted: %v", err)
	}
}

func TestBackupAPIPreviewApplySettingsOnly(t *testing.T) {
	_, backup := createBackupFixture415(t)
	dest, _, srv, root := deleteFixture(t)
	existingPaths := createRecording(t, dest, root, "local-record", "done", "kept.mp4")
	if err := dest.change(func(d *DiskState) error {
		d.Settings.TelegramToken = "EXISTING_TOKEN"
		d.Settings.TelegramChatID = "42"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	originalDir := dest.read().Settings.RecordingsDir
	request := func(method, path, mime string, body []byte, origin string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if mime != "" {
			req.Header.Set("Content-Type", mime)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		contents, _ := io.ReadAll(res.Body)
		return res.StatusCode, contents
	}
	if code, _ := request("POST", "/api/backups/preview", "application/zip", backup, "https://evil.example"); code != 403 {
		t.Fatalf("cross-origin preview %d", code)
	}
	code, resp := request("POST", "/api/backups/preview", "application/zip", backup, "")
	if code != 200 {
		t.Fatalf("preview %d %s", code, resp)
	}
	var preview struct {
		Token    string         `json:"token"`
		Manifest backupManifest `json:"manifest"`
	}
	if err := json.Unmarshal(resp, &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Token == "" || preview.Manifest.Recordings != 125 {
		t.Fatal("incomplete preview")
	}
	code, _ = request("POST", "/api/backups/apply", "application/json", []byte(`{"token":"bad"}`), "")
	if code != 400 {
		t.Fatalf("invalid token %d", code)
	}
	code, _ = request("POST", "/api/backups/apply", "application/json", []byte(`{"token":"`+preview.Token+`","scope":"full"}`), "")
	if code != 400 {
		t.Fatalf("unknown scope %d", code)
	}
	code, result := request("POST", "/api/backups/apply", "application/json", []byte(`{"token":"`+preview.Token+`"}`), "")
	if code != 200 {
		t.Fatalf("apply %d %s", code, result)
	}
	code, _ = request("POST", "/api/backups/apply", "application/json", []byte(`{"token":"`+preview.Token+`"}`), "")
	if code != 409 {
		t.Fatalf("replayed token %d", code)
	}
	d := dest.read()
	if len(d.Channels) != 1 || len(d.Groups) != 1 || len(d.Views) != 1 {
		t.Fatalf("lost imported settings %+v", d)
	}
	if len(d.Recordings) != 1 || d.Recordings[0].ID != "local-record" || d.Settings.RecordingsDir != originalDir || d.Settings.TelegramToken != "EXISTING_TOKEN" || d.Settings.TelegramChatID != "42" {
		t.Fatal("live import modified secrets, history or data directory")
	}
	if _, err := os.Stat(existingPaths[0]); err != nil {
		t.Fatalf("video removed: %v", err)
	}
	code, download := request("GET", "/api/backups/export", "", nil, "")
	if code != 200 {
		t.Fatalf("export %d", code)
	}
	b, err := parseBackupZip(download)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.State.Recordings) != 1 || b.State.Settings.TelegramToken != "" {
		t.Fatal("export after settings apply inconsistent")
	}
}

func TestBackupCLIRefusesOverwrite(t *testing.T) {
	st, raw := createBackupFixture415(t)
	_ = st
	f := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(f, raw, 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "restored")
	if err := runBackupCommand(dest, "", f); err != nil {
		t.Fatal(err)
	}
	if err := runBackupCommand(dest, "", f); err == nil {
		t.Fatal("CLI restore overwrote existing state")
	}
	if err := runBackupCommand(dest, filepath.Join(t.TempDir(), "some.zip"), ""); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRejectsLiveImportDuringCapture(t *testing.T) {
	_, backup := createBackupFixture415(t)
	store, manager, server, _ := deleteFixture(t)
	request := func(method, path, mime string, data []byte) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", mime)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body
	}
	status, preview := request("POST", "/api/backups/preview", "application/zip", backup)
	if status != 200 {
		t.Fatalf("preview: %d %s", status, preview)
	}
	var p struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(preview, &p); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.runtimes["active"] = Runtime{State: "recording"}
	manager.mu.Unlock()
	status, body := request("POST", "/api/backups/apply", "application/json", []byte(`{"token":"`+p.Token+`"}`))
	if status != 409 || !bytes.Contains(body, []byte("активные записи")) {
		t.Fatalf("active import allowed: %d %s", status, body)
	}
	if len(store.read().Channels) != 0 {
		t.Fatal("import applied while video capturing")
	}
}

func TestBackupPortableWindowsPaths(t *testing.T) {
	store, backup := createBackupFixture415(t)
	_ = store
	b, err := parseBackupZip(backup)
	if err != nil {
		t.Fatal(err)
	}
	b.State.Settings.RecordingsDir = `C:\Users\User\Jeyvo_Recordings`
	b.State.Channels[0].Profile.RecordingsDir = `D:\Streams`
	if err := validatedBackupState(&b.State); err != nil {
		t.Fatalf("Windows path on Linux rejected: %v", err)
	}
	root := t.TempDir()
	if err := restoreBackupToFreshDataDir(root, b); err != nil {
		t.Fatal(err)
	}
	got, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	wantProfile := ""
	if filepath.IsAbs("D:\\Streams") {
		wantProfile = "D:\\Streams"
	}
	if !filepath.IsAbs(got.read().Settings.RecordingsDir) || got.read().Channels[0].Profile.RecordingsDir != wantProfile {
		t.Fatal("cross-system paths not normalized")
	}
}

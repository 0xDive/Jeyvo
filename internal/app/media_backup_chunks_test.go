package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
	"github.com/0xDive/jeyvo/internal/webui"
)

func mediaFixture418(t *testing.T) (*Store, string, string, []byte) {
	t.Helper()
	parent := t.TempDir()
	dataDir := filepath.Join(parent, "app")
	mediaDir := filepath.Join(parent, "recordings")
	repo := filepath.Join(parent, "external-backups")
	if err := os.MkdirAll(filepath.Join(mediaDir, "channel", "2026-10-16"), 0700); err != nil {
		t.Fatal(err)
	}
	st, err := newStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.change(func(d *DiskState) error {
		d.Settings.RecordingsDir = mediaDir
		d.Settings.TelegramToken = "PRIVATE_MEDIA_BACKUP_BOT_TOKEN"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.addChannel(Channel{ID: "ch-1", Name: "Example", URL: "https://twitch.tv/example", Enabled: false, Quality: "best"}); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(mediaDir, "channel", "2026-10-16", "part.mp4")
	original := bytes.Repeat([]byte("abcdefghijklmnop"), mediaChunkBytes/16+200)
	if err := os.WriteFile(video, original, 0600); err != nil {
		t.Fatal(err)
	}
	stem := strings.TrimSuffix(video, ".mp4")
	chat := stem + ".chat.jsonl"
	if err := os.WriteFile(chat, []byte(`{"user":"viewer","text":"hi"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stem+".markers.json", []byte(`[{"id":"mk","label":"clip","at_seconds":5}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "rec-1", ChannelID: "ch-1", Name: "Example", Status: "done", OutputStem: stem, RecordingsRoot: mediaDir, ChatFile: chat, Files: []Part{{Path: video, Bytes: int64(len(original))}}, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// In-progress recordings must not be included in the snapshot at all.
	activePath := filepath.Join(mediaDir, "channel", "2026-10-16", "active.ts")
	_ = os.WriteFile(activePath, []byte("partial"), 0600)
	if err := st.addRecord(Record{ID: "rec-active", ChannelID: "ch-1", Status: "recording", Files: []Part{{Path: activePath}}, RecordingsRoot: mediaDir}); err != nil {
		t.Fatal(err)
	}
	return st, repo, video, original
}
func TestMediaIncrementalChunksRestoreAndSecrets(t *testing.T) {
	st, repo, video, original := mediaFixture418(t)
	id, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := verifyMediaSnapshot(context.Background(), repo, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Metadata.Recordings) != 1 || first.SkippedRecords != 1 || len(first.Files) != 3 {
		t.Fatalf("wrong catalog: records=%d skipped=%d files=%d", len(first.Metadata.Recordings), first.SkippedRecords, len(first.Files))
	}
	raw, err := os.ReadFile(filepath.Join(repo, "snapshots", id))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("PRIVATE_MEDIA_BACKUP_BOT_TOKEN")) {
		t.Fatal("Telegram secret leaked into media snapshot")
	}
	// A second run reuses every content-addressed blob.
	again, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again == id {
		t.Fatal("snapshot overwritten")
	}
	blobs := 0
	filepath.Walk(filepath.Join(repo, "objects"), func(_ string, info os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		if info.Mode().IsRegular() {
			blobs++
		}
		return nil
	})
	if blobs != len(first.Files[0].Chunks)+2 {
		t.Fatalf("expected shared chunks, saw %d blobs", blobs)
	}
	restoredData := filepath.Join(t.TempDir(), "new-data")
	restoredMedia := filepath.Join(t.TempDir(), "restored-videos")
	if err := restoreMediaSnapshot(context.Background(), repo, id, restoredData, restoredMedia); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newStore(restoredData)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.read()
	if len(got.Recordings) != 1 || len(got.Channels) != 1 || got.Settings.TelegramToken != "" {
		t.Fatalf("incomplete or unsafe restore %+v", got)
	}
	data, err := os.ReadFile(got.Recordings[0].Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, original) || filepath.Clean(got.Recordings[0].Files[0].Path) == filepath.Clean(video) {
		t.Fatal("wrong restored video")
	}
	if _, err := os.Stat(got.Recordings[0].ChatFile); err != nil {
		t.Fatal("chat sidecar missing", err)
	}
	if _, err := os.Stat(markerPath(got.Recordings[0])); err != nil {
		t.Fatal("markers missing", err)
	}
	if err := restoreMediaSnapshot(context.Background(), repo, id, filepath.Join(t.TempDir(), "data"), restoredMedia); err == nil {
		t.Fatal("overwrote previously restored media")
	}
	sourceData, err := os.ReadFile(video)
	if err != nil || !bytes.Equal(sourceData, original) {
		t.Fatal("original changed", err)
	}
}
func TestMediaChangedChunkAndCorruption(t *testing.T) {
	st, repo, video, _ := mediaFixture418(t)
	id, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := readMediaSnapshot(repo, id)
	if err != nil {
		t.Fatal(err)
	}
	// Change a few bytes in the second chunk only; the first chunk is shared.
	f, err := os.OpenFile(video, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("DIFFERENT"), mediaChunkBytes+20); err != nil {
		t.Fatal(err)
	}
	f.Close()
	id2, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := readMediaSnapshot(repo, id2)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Files[0].Chunks[0] != changed.Files[0].Chunks[0] || snapshot.Files[0].Chunks[1] == changed.Files[0].Chunks[1] {
		t.Fatal("deduplication did not reuse unchanged chunk")
	}
	object, _ := mediaObjectPath(repo, changed.Files[0].Chunks[1])
	if err := os.WriteFile(object, []byte("CORRUPTED"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyMediaSnapshot(context.Background(), repo, id2); err == nil {
		t.Fatal("corrupted chunk passed verification")
	}
	dest := filepath.Join(t.TempDir(), "not-created")
	if err := restoreMediaSnapshot(context.Background(), repo, id2, filepath.Join(t.TempDir(), "new-data"), dest); err == nil {
		t.Fatal("corrupted chunk restored")
	}
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial restore became visible")
	}
}
func TestMediaRootValidationAndTraversal(t *testing.T) {
	st, repo, _, _ := mediaFixture418(t)
	state := st.read()
	for _, path := range []string{state.Settings.RecordingsDir, filepath.Join(state.Settings.RecordingsDir, "copies"), filepath.Dir(st.file), filepath.Join(filepath.Dir(st.file), "copies"), "../relative"} {
		if err := validateMediaRepository(path, filepath.Dir(st.file), state); err == nil {
			t.Fatal("unsafe repo accepted", path)
		}
	}
	if err := validateMediaRepository(repo, filepath.Dir(st.file), state); err != nil {
		t.Fatal(err)
	}
	if validMediaRelative("../../exfil.mp4") || validMediaRelative("C:/secret") || validMediaRelative("sub\\file.mp4") || validMediaRelative("/absolute") {
		t.Fatal("traversal accepted")
	}
	if _, err := readMediaSnapshot(repo, "../state.json"); err == nil {
		t.Fatal("invalid ID accepted")
	}
	id, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := readMediaSnapshot(repo, id)
	if err != nil {
		t.Fatal(err)
	}
	s.Files[0].Relative = "../../escape.mp4"
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(repo, "snapshots", id), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readMediaSnapshot(repo, id); err == nil {
		t.Fatal("tampered relative path accepted")
	}
}
func TestMediaSymlinkAndCancel(t *testing.T) {
	st, repo, video, _ := mediaFixture418(t)
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(st.file), "state.json"), video); err != nil {
		t.Skip("symlinks unsupported", err)
	}
	if _, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil); err == nil {
		t.Fatal("symlink source accepted")
	}
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(video, []byte("safe"), 0600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := createMediaSnapshot(ctx, repo, filepath.Dir(st.file), st, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored", err)
	}
}
func TestMediaBackupAPIOriginAndBackground(t *testing.T) {
	st, repo, _, _ := mediaFixture418(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, &http.Client{})
	if m.queueErr != nil {
		t.Fatal(m.queueErr)
	}
	h := newHandler(st, m, m.client, webui.Static())
	req := func(method, path, body, origin string) (int, []byte) {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:8765"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:55112"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	if code, _ := req("POST", "/api/backups/media/run", "{}", "https://evil.example"); code != 403 {
		t.Fatalf("origin bypass %d", code)
	}
	if code, _ := req("PUT", "/api/backups/media", "{\"repository\":\"../x\"}", ""); code != 400 {
		t.Fatalf("relative repo accepted %d", code)
	}
	payload, _ := json.Marshal(map[string]string{"repository": repo})
	if code, body := req("PUT", "/api/backups/media", string(payload), ""); code != 200 {
		t.Fatalf("config %d: %s", code, body)
	}
	if code, body := req("POST", "/api/backups/media/run", "{}", ""); code != 202 {
		t.Fatalf("run %d: %s", code, body)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		s := m.mediaBackups.status()
		if !s.Running {
			if s.LastError != "" {
				t.Fatal(s.LastError)
			}
			if len(s.Snapshots) != 1 {
				t.Fatalf("snapshots: %+v", s)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("media job did not finish")
}

func TestMediaRestoresH265Manifest(t *testing.T) {
	st, repo, video, original := mediaFixture418(t)
	options := transcodeRequest{Encoder: "cpu", CRF: 24}
	folder := transcodeDir(video, options)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(folder, "720.mp4")
	payload := []byte("encoded-variant-720p")
	if err := os.WriteFile(variant, payload, 0600); err != nil {
		t.Fatal(err)
	}
	m := mediaprocess.Manifest{Schema: 1, SourceBytes: int64(len(original)), Encoder: options.Encoder, CRF: options.CRF,
		Variants: map[string]mediaprocess.Variant{"720": {File: "720.mp4", Bytes: int64(len(payload))}}}
	if err := mediaprocess.RebaseManifestSource(&m, video); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(folder, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	id, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	outputDir := filepath.Join(t.TempDir(), "media")
	if err := restoreMediaSnapshot(context.Background(), repo, id, dataDir, outputDir); err != nil {
		t.Fatal(err)
	}
	restored, err := newStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	rec := restored.read().Recordings[0]
	variants, err := trackedRenditionFiles(rec, rec.RecordingsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(variants) != 2 {
		t.Fatalf("variant missing after restore: %v", variants)
	}
	changed, err := mediaprocess.ReadManifest(transcodeDir(rec.Files[0].Path, options))
	if err != nil {
		t.Fatal(err)
	}
	if !mediaprocess.ManifestMatches(changed, rec.Files[0].Path, options.Encoder, options.CRF) {
		t.Fatal("rebased fingerprint invalid")
	}
}

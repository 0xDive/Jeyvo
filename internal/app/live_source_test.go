package app

import (
	"bytes"
	"context"
	"fmt"
	"github.com/0xDive/jeyvo/internal/postprocess"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/webui"
)

func prepareSource4623(t *testing.T) (string, string, []byte) {
	t.Helper()
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "channel", "2026-10-26", "rec")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(media)), Duration: 4}, 1, 42, 0, media); err != nil {
		t.Fatal(err)
	}
	return stem, path, media
}

func TestVisibleSourceIsOneGrowingInode(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	alias, err := publishCommittedCaptureTS(stem, 1, part)
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.Lstat(part)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Lstat(alias)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(first, second) {
		t.Fatal("a duplicated file instead of a hard link")
	}
	if _, err := publishCommittedCaptureTS(stem, 1, part); err != nil {
		t.Fatal("idempotent retry:", err)
	}
	f, err := os.OpenFile(part, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(media)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Sync(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(alias)
	if err != nil || st.Size() != int64(len(media)*2) {
		t.Fatalf("live alias did not grow: %v %v", st, err)
	}
	if _, err := os.Stat(stem + ".ts"); !os.IsNotExist(err) {
		t.Fatal("new unrelated TS appeared")
	}
}

func TestPublicationRejectsForeignOrSymlinkTargets(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	target := publishedCaptureTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("other recording"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := publishCommittedCaptureTS(stem, 1, part); err == nil {
		t.Fatal("overwrote a foreign source")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "other recording" {
		t.Fatal("foreign file touched", err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(target)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Dir(target)); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := publishCommittedCaptureTS(stem, 1, part); err == nil {
		t.Fatal("published to symlink directory")
	}
	if got, err := os.ReadFile(part); err != nil || !bytes.Equal(got, media) {
		t.Fatal("source damaged by failed publication", err)
	}
}

func TestPublishedLiveSourceDownloadsOnlyCommittedBytes(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	visible, err := publishCommittedCaptureTS(stem, 1, part)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash in the middle of another segment. The extra bytes
	// might even look like perfectly valid TS packets, but aren't committed.
	f, err := os.OpenFile(part, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(media); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(stem)))
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.change(func(s *DiskState) error { s.Settings.RecordingsDir = root; return nil }); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "live-source-4623", RecordingsRoot: root, Status: "recording", OutputStem: stem,
		Files:       []Part{{Path: part, Bytes: int64(len(media)), Duration: 4}},
		SourceFiles: []Part{{Path: visible, Bytes: int64(len(media)), Duration: 4}}}
	if err = store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), store, http.DefaultClient)
	srv := httptest.NewServer(newHandler(store, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/recordings/live-source-4623/sources")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(b, []byte(`"available":true`)) || !bytes.Contains(b, []byte(`"growing":true`)) || !bytes.Contains(b, []byte(`"last_sequence":42`)) {
		t.Fatalf("wrong metadata: %d %s", resp.StatusCode, b)
	}
	req, err := http.NewRequest("GET", srv.URL+"/api/recordings/live-source-4623/sources/1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes="+strconv.Itoa(len(media)-12)+"-")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || len(b) != 12 || !bytes.Equal(b, media[len(media)-12:]) || resp.Header.Get("X-Jeyvo-Committed-Bytes") != strconv.Itoa(len(media)) {
		t.Fatalf("served uncommitted bytes: status=%d length=%d headers=%v", resp.StatusCode, len(b), resp.Header)
	}
	req, err = http.NewRequest("GET", srv.URL+"/api/recordings/live-source-4623/sources/1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes="+strconv.Itoa(len(media))+"-")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("uncommitted data was served: %d", resp.StatusCode)
	}
	// Alias is still a physical file that grew; HTTP never trusts the size.
	st, err := os.Stat(visible)
	if err != nil || st.Size() != int64(len(media)*2) {
		t.Fatal(st, err)
	}
	// An unknown ID or a client-supplied filesystem path cannot read media.
	for _, path := range []string{"/api/recordings/none/sources/1", "/api/recordings/live-source-4623/sources/../../no"} {
		req, err := http.NewRequest("GET", srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatalf("arbitrary source opened: %s", path)
		}
	}
}

func TestBrokenLiveCheckpointBlocksHTTPSource(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	pub, err := publishCommittedCaptureTS(stem, 1, part)
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]byte{}, media...)
	bad[len(bad)-10] ^= 0x10
	if err := os.WriteFile(part, bad, 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(stem)))
	rec := Record{OutputStem: stem, RecordingsRoot: root, Status: "recording", Files: []Part{{Path: part}}, SourceFiles: []Part{{Path: pub}}}
	snapshot := openRawCaptureSource(rec, Settings{RecordingsDir: root}, rec.SourceFiles[0], 1)
	if snapshot.file != nil {
		defer snapshot.file.Close()
	}
	if snapshot.status.Available || snapshot.status.CommittedBytes != 0 || !strings.Contains(snapshot.status.Error, "Контрольная сумма") {
		t.Fatalf("tampered source published: %+v", snapshot.status)
	}
}

func TestArchiveSourceReusesLiveHardlink(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	visible, err := publishCommittedCaptureTS(stem, 1, part)
	if err != nil {
		t.Fatal(err)
	}
	final := strings.TrimSuffix(part, ".part")
	if err := os.Rename(part, final); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	published := postprocess.ArchiveSources([]string{final}, stem, func(level, format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) })
	if len(warnings) > 0 || len(published) != 1 || published[0] != visible {
		t.Fatalf("failed to reuse existing source: %+v %v", published, warnings)
	}
	got, err := os.ReadFile(visible)
	if err != nil || !bytes.Equal(got, media) {
		t.Fatal("lost source", err)
	}
	if _, err := os.Stat(final); !os.IsNotExist(err) {
		t.Fatal("hidden source not cleaned")
	}
}

func TestSourceMetadataKeepsExistingFinalTS(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	published, err := publishCommittedCaptureTS(stem, 1, part)
	if err != nil {
		t.Fatal(err)
	}
	// After remux, the original is still offered; output TS is not counted
	// a second time in a list of captured sources.
	final := stem + ".ts"
	if err := os.WriteFile(final, media, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{OutputStem: stem, Status: "done", Files: []Part{{Path: final}}, SourceFiles: []Part{{Path: published}}}
	rows := registeredTSSources(rec)
	if len(rows) != 1 || rows[0].Path != published {
		t.Fatalf("duplicates: %+v", rows)
	}
}

func TestActiveSourceHardlinkDoesNotDoubleDiskAccounting(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	alias, err := publishCommittedCaptureTS(stem, 1, part)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(stem)))
	state := DiskState{Settings: Settings{RecordingsDir: root}, Recordings: []Record{{
		ID: "scan-4623", RecordingsRoot: root, Status: "recording", OutputStem: stem,
		Files: []Part{{Path: part, Bytes: int64(len(media))}}, SourceFiles: []Part{{Path: alias, Bytes: int64(len(media))}},
	}}}
	inventory, err := storageScan(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	if inventory.ManagedBytes != int64(len(media)) || inventory.TotalBytes < int64(len(media)) || inventory.TotalBytes >= int64(len(media)*2) {
		t.Fatalf("hardlink counted more than once: %+v", inventory)
	}
	if inventory.MissingCount != 0 || inventory.FilesScanned < 2 {
		t.Fatalf("incorrect capture inventory: %+v", inventory)
	}
}

func TestNativeCapturePublishesTSWhileRecording(t *testing.T) {
	media := nativeFixture4622(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			_, _ = w.Write(media)
			return
		}
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:101\n#EXTINF:1,\n/101.ts\n#EXTINF:1,\n/102.ts\n#EXT-X-ENDLIST\n"))
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "test")
	var observed int
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/media.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 20}, stem, 1, map[uint64]bool{}, func(part Part) {
		if part.Bytes == 0 || !strings.HasSuffix(part.Path, ".part") {
			return
		}
		visible, err := os.Lstat(publishedCaptureTSPath(stem, 1))
		if err != nil {
			t.Errorf("no live source on progress update: %v", err)
			return
		}
		hidden, err := os.Lstat(part.Path)
		if err != nil || !os.SameFile(visible, hidden) {
			t.Errorf("different source from recorder: %v", err)
			return
		}
		observed++
	}, nil)
	if err != nil || !result.Ended || result.Segments != 2 || observed != 2 {
		t.Fatalf("live capture failed: %+v err=%v callbacks=%d", result, err, observed)
	}
	visible, err := os.Stat(publishedCaptureTSPath(stem, 1))
	if err != nil || visible.Size() != int64(2*len(media)) {
		t.Fatalf("file not exposed after capture: %v %v", visible, err)
	}
	if !strings.HasSuffix(result.Part.Path, ".ts") {
		t.Fatalf("source writer did not finalize TS: %+v", result.Part)
	}
	source, err := os.Stat(result.Part.Path)
	if err != nil || !os.SameFile(visible, source) {
		t.Fatal("source no longer matches final TS", err)
	}
}

func TestVerifiedVisibleTSCanEnterManualCleanupPreview(t *testing.T) {
	store, _, srv, root := deleteFixture(t)
	stem := filepath.Join(root, "streamer", "2026-10-26", "live")
	work := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(work), 0700); err != nil {
		t.Fatal(err)
	}
	media := nativeFixture4622(t)
	if err := os.WriteFile(work, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(work, Part{Bytes: int64(len(media)), Duration: 60}, 1, 17, 0, media); err != nil {
		t.Fatal(err)
	}
	visible, err := publishCommittedCaptureTS(stem, 1, work)
	if err != nil {
		t.Fatal(err)
	}
	// The finished source must not still be a working .ts.part.
	final := strings.TrimSuffix(work, ".part")
	if err := os.Rename(work, final); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	output := stem + ".mp4"
	if err := os.WriteFile(output, []byte("verified output"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(time.Second)
	rec := Record{ID: "visible-source-cleanup-4623", OutputStem: stem, Status: "done", CaptureEndState: "done", DurationSeconds: 60, StartedAt: now.Add(-time.Hour),
		Files:        []Part{{Path: output, Bytes: int64(len("verified output"))}},
		SourceFiles:  []Part{{Path: visible, Bytes: int64(len(media))}},
		Verification: mediaverify.Result{Status: "verified", DurationSeconds: 60, CheckedAt: now, Warning: "Полная проверка декодирования FFmpeg пройдена"}}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	code, payload := requestLibrary44(t, srv.URL, "POST", "/api/integrity/sources/preview", `{"ignore_retention":true}`)
	if code != 200 {
		t.Fatalf("preview status=%d %+v", code, payload)
	}
	breakdown := payload["breakdown"].(map[string]any)
	if breakdown["eligible"] != float64(1) {
		t.Fatalf("published TS cannot be selected for approved cleanup: %+v", payload)
	}
	if _, err := os.Stat(visible); err != nil {
		t.Fatal("preview modified the original", err)
	}
}

func TestPublishedSourceParticipatesInDiskDeletion(t *testing.T) {
	store, _, srv, root := deleteFixture(t)
	stem := filepath.Join(root, "streamer", "2026-10-26", "disk-delete")
	work := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(work), 0700); err != nil {
		t.Fatal(err)
	}
	media := nativeFixture4622(t)
	if err := os.WriteFile(work, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(work, Part{Bytes: int64(len(media)), Duration: 2}, 1, 9, 0, media); err != nil {
		t.Fatal(err)
	}
	alias, err := publishCommittedCaptureTS(stem, 1, work)
	if err != nil {
		t.Fatal(err)
	}
	final := strings.TrimSuffix(work, ".part")
	if err := os.Rename(work, final); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	output := stem + ".mp4"
	if err := os.WriteFile(output, []byte("completed MP4 fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "published-source-delete-4623", Status: "done", OutputStem: stem,
		Files: []Part{{Path: output}}, SourceFiles: []Part{{Path: alias, Bytes: int64(len(media))}}}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	code, payload := requestLibrary44(t, srv.URL, "DELETE", "/api/recordings/published-source-delete-4623", `{"mode":"disk"}`)
	if code != 200 {
		t.Fatalf("disk delete refused registered source: %d %+v", code, payload)
	}
	for _, p := range []string{alias, output} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("registered source remained after disk delete: %s %v", p, err)
		}
	}
}

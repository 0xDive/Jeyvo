package app

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/capturestore"
)

func nativeFixture4622(t *testing.T) []byte {
	t.Helper()
	media, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	return media
}

func TestTransientForbiddenResumeSameTS(t *testing.T) {
	media := nativeFixture4622(t)
	var manifestHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			_, _ = w.Write(media)
			return
		}
		if r.URL.Path == "/expired.m3u8" {
			if manifestHits.Add(1) == 1 {
				_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:50\n#EXTINF:1,\n/50.ts\n"))
				return
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:50\n#EXTINF:1,\n/50.ts\n#EXTINF:1,\n/51.ts\n#EXT-X-ENDLIST\n"))
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "stream")
	seen := map[uint64]bool{}
	tracker := &segmentContinuity{}
	first, err := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/expired.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, seen, nil, nil, tracker)
	if !isHLSAuthorizationFailure(err) || !first.ResumeReady || first.Segments != 1 || !strings.HasSuffix(first.Part.Path, ".ts.part") {
		t.Fatalf("expected paused one-file capture, got %+v: %v", first, err)
	}
	cp, err := loadSegmentCheckpoint(first.Part.Path)
	if err != nil || cp.Version != 2 || cp.LastSegmentSHA256 == "" {
		t.Fatalf("missing strong checkpoint: %+v %v", cp, err)
	}
	// Crash/reconnection can lose the in-memory deduplication map.
	seen = map[uint64]bool{}
	second, err := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/new.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, stem, 1, seen, nil, nil, tracker)
	if err != nil || !second.Ended || second.ResumeReady || second.Segments != 2 || second.Part.Bytes != int64(len(media)*2) {
		t.Fatalf("failed to resume %+v, err=%v", second, err)
	}
	actual, err := os.ReadFile(second.Part.Path)
	if err != nil || !bytes.Equal(actual, append(append([]byte{}, media...), media...)) {
		t.Fatal("output is not exactly two ordered original segments", err)
	}
	if _, err := os.Stat(first.Part.Path); !os.IsNotExist(err) {
		t.Fatalf("unfinished .part remained: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(workDirFor(stem), "part-*.ts"))
	if err != nil || len(files) != 1 {
		t.Fatalf("unexpected part rotation: %v %v", files, err)
	}
}

func TestResumeRemovesOnlyUncommittedCrashTail(t *testing.T) {
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(append([]byte{}, media...), []byte("incomplete-uncommitted")...), 0600); err != nil {
		t.Fatal(err)
	}
	part := Part{Path: path, Bytes: int64(len(media)), Duration: 4}
	if err := saveSegmentCheckpoint(path, part, 1, 42, 0, media); err != nil {
		t.Fatal(err)
	}
	file, read, cp, err := resumeCaptureCheckpoint(stem, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if read.Bytes != int64(len(media)) || cp.Sequence != 42 {
		t.Fatalf("unexpected resume %+v %+v", read, cp)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, media) {
		t.Fatal("committed segment was not preserved", err)
	}
}

func TestResumeRejectsTamperedCommittedBytesWithoutTruncating(t *testing.T) {
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := append(append([]byte{}, media...), []byte("unfinished")...)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(media)), Duration: 2}, 1, 3, 0, media); err != nil {
		t.Fatal(err)
	}
	// Keep sync bytes correct. Only the V2 SHA can detect this mutation.
	original[50] ^= 0x33
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if f, _, _, err := resumeCaptureCheckpoint(stem, 1); err == nil {
		f.Close()
		t.Fatal("corrupted media was accepted")
	}
	actual, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, actual) {
		t.Fatal("unsafe recovery changed unverified data", err)
	}
}

func TestResumeRejectsUncheckpointedOrSymlinkSource(t *testing.T) {
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, media, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := resumeCaptureCheckpoint(stem, 1); err == nil {
		t.Fatal("missing checkpoint was accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "external.ts")
	if err := os.WriteFile(source, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(source, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, _, err := resumeCaptureCheckpoint(stem, 1); !errors.Is(err, os.ErrNotExist) && err == nil {
		t.Fatal("symlink accepted")
	}
}

// An uncommitted crash tail can be perfectly aligned MPEG-TS packets. Such
// bytes must still be discarded, not silently published by structural tests.
func TestCrashRecoveryPrefersCheckpointOverPacketAlignedTail(t *testing.T) {
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(append([]byte{}, media...), media...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(media)), Duration: 3}, 1, 123, 0, media); err != nil {
		t.Fatal(err)
	}
	result, err := capturestore.RecoverPersistedPart(path)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(result)
	if err != nil || !bytes.Equal(actual, media) {
		t.Fatal("valid-looking but uncommitted tail was published", err)
	}
}

func TestCrashRecoveryCannotBypassDamagedCheckpoint(t *testing.T) {
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := append([]byte{}, media...)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(media)), Duration: 3}, 1, 123, 0, media); err != nil {
		t.Fatal(err)
	}
	// Structurally valid TS with a corrupt checkpoint must never be
	// interpreted as a legacy no-checkpoint stream.
	if err := os.WriteFile(checkpointFile(path), []byte(`{"version":999}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := capturestore.RecoverPersistedPart(path); err == nil {
		t.Fatal("damaged checkpoint bypassed")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal("unsafe recovery modified original", err)
	}
}

func TestCrashRecoveryRejectsV2MediaTampering(t *testing.T) {
	media := nativeFixture4622(t)
	stem := filepath.Join(t.TempDir(), "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(media)), Duration: 3}, 1, 123, 0, media); err != nil {
		t.Fatal(err)
	}
	altered := append([]byte{}, media...)
	altered[50] ^= 0x66
	if err := os.WriteFile(path, altered, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := capturestore.RecoverPersistedPart(path); err == nil {
		t.Fatal("tampered payload published")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, altered) {
		t.Fatal("tampering should be preserved for diagnosis", err)
	}
}

func TestRestartReusesRecordingIDAndTSAfterSameSegmentProof(t *testing.T) {
	media := nativeFixture4622(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			_, _ = w.Write(media)
			return
		}
		n := calls.Add(1)
		manifest := "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:44\n#EXTINF:2,\n/44.ts\n"
		if n >= 3 {
			manifest += "#EXTINF:2,\n/45.ts\n#EXT-X-ENDLIST\n"
		}
		_, _ = w.Write([]byte(manifest))
	}))
	defer srv.Close()
	root := t.TempDir()
	store, err := newStore(filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	ch := Channel{ID: "ch", Name: "ch", URL: srv.URL + "/playlist.m3u8", Enabled: true, Quality: "best"}
	if err := store.addChannel(ch); err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(root, "capture")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(append([]byte{}, media...), []byte("CRASH TAIL")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(media)), Duration: 2}, 1, 44, 0, media); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "original-record", ChannelID: ch.ID, Name: "ch", Status: "recording", OutputStem: stem, StartedAt: time.Now(), Files: []Part{{Path: path, Bytes: int64(len(media)), Duration: 2}}, Bytes: int64(len(media)), DurationSeconds: 2}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	info := StreamInfo{Live: true, MediaURL: srv.URL + "/playlist.m3u8"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, store, srv.Client())
	m.testProbe = func(context.Context, Channel) (StreamInfo, error) { return info, nil }
	m.recoverUnfinishedRecords()
	if m.pendingResumes[ch.ID] != rec.ID {
		t.Fatalf("restart was not armed; records=%+v", store.read().Recordings)
	}
	current := store.read().Recordings
	if len(current) != 1 || current[0].Status != "interrupted" {
		t.Fatalf("unexpected candidate state %+v", current)
	}
	w := &worker{channel: ch}
	m.mu.Lock()
	m.workers[ch.ID] = w
	m.runtimes[ch.ID] = Runtime{}
	m.mu.Unlock()
	m.recordSession(ctx, w, info, store.read().Settings, ch)
	current = store.read().Recordings
	if len(current) != 1 || current[0].ID != rec.ID || current[0].Status != "finalizing" {
		t.Fatalf("new session was created instead of continuation: %+v", current)
	}
	if calls.Load() < 3 {
		t.Fatalf("did not exercise restart verification: %d", calls.Load())
	}
	if len(current[0].Files) != 1 || current[0].Files[0].Bytes != int64(len(media)*2) {
		t.Fatalf("source was split: %+v", current[0].Files)
	}
	got, err := os.ReadFile(current[0].Files[0].Path)
	if err != nil || !bytes.Equal(got, append(append([]byte{}, media...), media...)) {
		t.Fatal("same-file restart did not discard crash tail and append next segment", err)
	}
	cancel()
	m.wait()
}

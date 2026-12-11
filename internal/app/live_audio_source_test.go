package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestSeparatedAudioLiveAliasAndSafeHTTP(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "channel", "2026-10-26", "recording")
	media := nativeFixture4622(t)
	audioStem := stem + ".audio"
	audioPart := checkpointTSPath(audioStem, 1)
	if err := os.MkdirAll(filepath.Dir(audioPart), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(audioPart, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(audioPart, Part{Path: audioPart, Bytes: int64(len(media)), Duration: 4}, 1, 45, 0, media); err != nil {
		t.Fatal(err)
	}
	alias, err := publishCommittedCaptureSource(audioStem, 1, audioPart)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(stem+" - sources", "source 01.audio.ts"); alias != want {
		t.Fatalf("wrong audio path %q want %q", alias, want)
	}
	aud, ok := currentCommittedAudioSource(stem, 1)
	if !ok || aud.Path != alias {
		t.Fatalf("audio source not visible %+v ok=%v", aud, ok)
	}
	diskA, _ := os.Stat(audioPart)
	diskB, _ := os.Stat(alias)
	if !os.SameFile(diskA, diskB) {
		t.Fatal("audio duplicated instead of hardlink")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(stem)))
	rec := Record{ID: "audio-live", Status: "recording", RecordingsRoot: root, OutputStem: stem,
		Files:       []Part{{Path: checkpointTSPath(stem, 1), Bytes: int64(len(media))}},
		SourceFiles: []Part{aud}}
	// A video capture creates another independent original; do not conflate
	// its last committed bytes with the separate audio checkpoint.
	videoPart := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(videoPart), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(videoPart, media, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(videoPart, Part{Path: videoPart, Bytes: int64(len(media)), Duration: 4}, 1, 45, 0, media); err != nil {
		t.Fatal(err)
	}
	videoAlias, err := publishCommittedCaptureTS(stem, 1, videoPart)
	if err != nil {
		t.Fatal(err)
	}
	rec.SourceFiles = append(rec.SourceFiles, Part{Path: videoAlias, Bytes: int64(len(media)), Duration: 4})
	handle := openRawCaptureSource(rec, Settings{RecordingsDir: root}, aud, 1)
	if handle.file != nil {
		defer handle.file.Close()
	}
	if !handle.status.Available || !handle.status.Growing || handle.status.Track != "audio" || handle.status.CommittedBytes != int64(len(media)) {
		t.Fatalf("audio API status %+v", handle.status)
	}
	// The raw audio file can contain an uncommitted partial segment; the API
	// must not leak it, even though the public inode is growing.
	f, err := os.OpenFile(audioPart, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("PARTIAL UNCONFIRMED")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.change(func(s *DiskState) error { s.Settings.RecordingsDir = root; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), store, http.DefaultClient)
	srv := httptest.NewServer(newHandler(store, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/recordings/audio-live/sources")
	if err != nil {
		t.Fatal(err)
	}
	listing, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(listing, []byte(`"track":"audio"`)) || !bytes.Contains(listing, []byte(`"track":"video"`)) {
		t.Fatalf("wrong audio/video sources: %d %s", resp.StatusCode, listing)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/recordings/audio-live/sources/1", nil)
	req.Header.Set("Range", "bytes="+strconv.Itoa(len(media)-6)+"-")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !bytes.Equal(b, media[len(media)-6:]) || resp.Header.Get("X-Jeyvo-Committed-Bytes") != strconv.Itoa(len(media)) {
		t.Fatalf("audio exposed uncommitted bytes status %d len %d", resp.StatusCode, len(b))
	}
	if registered := registeredTSSources(rec); len(registered) != 2 {
		t.Fatalf("source dedup failed %+v", registered)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if _, ok := currentCommittedAudioSource(stem, 1); ok {
		t.Fatal("missing alias still reported as published")
	}
}

func TestAudioSourceInvalidPathOrSpoofedInode(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "x")
	rec := Record{OutputStem: stem, Status: "recording"}
	for _, path := range []string{"/tmp/foreign.ts", filepath.Join(stem+" - sources", "source 01.ts"), filepath.Join(stem+" - sources", "source 01.audio.ts.part"), filepath.Join(stem+" - sources", "source 10000.audio.ts")} {
		if candidate := activePublishedAudioPath(rec, path); candidate != "" {
			t.Fatalf("accepted forged path %s: %s", path, candidate)
		}
	}
	valid := publishedCaptureSourcePath(stem+".audio", 1, ".ts")
	if got := activePublishedAudioPath(rec, valid); got != checkpointTSPath(stem+".audio", 1) {
		t.Fatalf("bad source path for audio: %s", got)
	}
	rec.Status = "done"
	if activePublishedAudioPath(rec, valid) != "" {
		t.Fatal("final recording is not an active audio stream")
	}
	if !strings.Contains(fmt.Sprint(valid), ".audio.ts") {
		t.Fatal("test setup")
	}
}

func TestADTSRepairAndCorruptionDetection(t *testing.T) {
	// Valid AAC-LC frame, 7-byte ADTS header and 3 bytes raw payload.
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0x5f, 0xfc, 0xaa, 0xbb, 0xcc}
	path := filepath.Join(t.TempDir(), "sample.aac")
	if err := os.WriteFile(path, append(bytes.Clone(frame), frame...), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = checkADTSPrefix(f, int64(len(frame)*2)); err != nil {
		t.Fatalf("valid ADTS failed %v", err)
	}
	f.Close()
	truncated := frame[:len(frame)-1]
	if err = os.WriteFile(path, truncated, 0600); err != nil {
		t.Fatal(err)
	}
	f, _ = os.Open(path)
	defer f.Close()
	if err = checkADTSPrefix(f, int64(len(truncated))); err == nil {
		t.Fatal("truncated ADTS accepted")
	}
}

func TestNativeADTSRetryRejectsTruncatedHTTP2(t *testing.T) {
	// Two AAC-LC frames with 7-byte ADTS headers, 3 encoded payload bytes.
	frame := []byte{0xff, 0xf1, 0x50, 0x80, 0x01, 0x5f, 0xfc, 0xaa, 0xbb, 0xcc}
	complete := append(bytes.Clone(frame), frame...)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:3\n#EXTINF:1,\n/audio.aac\n#EXT-X-ENDLIST\n")
		case "/audio.aac":
			if hits.Add(1) == 1 {
				w.Write(complete[:len(complete)-1])
			} else {
				w.Write(complete)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "record") + ".audio"
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 8}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !result.Ended || result.Segments != 1 || hits.Load() != 2 {
		t.Fatalf("truncated ADTS not retried: %+v %v hits=%d", result, err, hits.Load())
	}
	data, err := os.ReadFile(result.Part.Path)
	if err != nil || !bytes.Equal(data, complete) {
		t.Fatal("damaged ADTS was saved", err)
	}
	if visible, ok := verifiedPublishedSource(stem, 1, result.Part); !ok || !strings.HasSuffix(visible.Path, ".audio.aac") {
		t.Fatalf("native ADTS not published: %+v %v", visible, ok)
	}
}

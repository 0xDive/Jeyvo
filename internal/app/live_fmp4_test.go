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
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func prepareFMP4Source4624(t *testing.T) (stem, path, alias string, committed []byte) {
	t.Helper()
	init, err := os.ReadFile("testdata/fmp4build/init.mp4")
	if err != nil {
		t.Fatal(err)
	}
	fragment, err := os.ReadFile("testdata/fmp4build/000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	stem = filepath.Join(t.TempDir(), "channel", "2026-10-26", "capture")
	path = filepath.Join(workDirFor(stem), "part-0001.mp4.part")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	committed = append(bytes.Clone(init), fragment...)
	if err := os.WriteFile(path, committed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpoint(path, Part{Bytes: int64(len(committed)), Duration: 1}, 1, 10, 0, fragment); err != nil {
		t.Fatal(err)
	}
	alias, err = publishCommittedCaptureSource(stem, 1, path)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestLiveFMP4HardlinkWithCheckpoint(t *testing.T) {
	stem, path, alias, committed := prepareFMP4Source4624(t)
	if want := publishedCaptureSourcePath(stem, 1, ".mp4"); alias != want {
		t.Fatalf("alias=%q want=%q", alias, want)
	}
	src, _ := os.Stat(path)
	dst, _ := os.Stat(alias)
	if !os.SameFile(src, dst) {
		t.Fatal("fMP4 duplicated rather than linked")
	}
	if _, err := publishCommittedCaptureSource(stem, 1, path); err != nil {
		t.Fatal("not idempotent:", err)
	}
	if _, err := publishCommittedCaptureTS(stem, 1, path); err == nil {
		t.Fatal("TS publication accepted MP4")
	}
	// The incomplete extra fragment is physical but not visible via HTTP.
	if f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0); err != nil {
		t.Fatal(err)
	} else {
		if _, err := f.Write(bytes.Repeat([]byte{0x13}, 1199)); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(stem)))
	rec := Record{ID: "active-fmp4-4624", RecordingsRoot: root, OutputStem: stem, Status: "recording", Files: []Part{{Path: path, Bytes: int64(len(committed))}}, SourceFiles: []Part{{Path: alias, Bytes: int64(len(committed))}}}
	view := openRawCaptureSource(rec, Settings{RecordingsDir: root}, rec.SourceFiles[0], 1)
	if view.file != nil {
		defer view.file.Close()
	}
	if !view.status.Growing || !view.status.Available || view.status.CommittedBytes != int64(len(committed)) || view.status.FileBytes <= view.status.CommittedBytes {
		t.Fatalf("incorrect file progress: %+v", view.status)
	}
	scan, e := storageScan(context.Background(), DiskState{Settings: Settings{RecordingsDir: root}, Recordings: []Record{rec}})
	if e != nil || scan.ManagedBytes != int64(len(committed)+1199) {
		t.Fatalf("duplicate fMP4 storage bytes: %+v err=%v", scan, e)
	}
	st, e := newStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = st.change(func(s *DiskState) error { s.Settings.RecordingsDir = root; return nil }); e != nil {
		t.Fatal(e)
	}
	if e = st.addRecord(rec); e != nil {
		t.Fatal(e)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	response, e := http.Get(srv.URL + "/api/recordings/active-fmp4-4624/sources")
	if e != nil {
		t.Fatal(e)
	}
	payload, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 200 || !bytes.Contains(payload, []byte(`"growing":true`)) || !bytes.Contains(payload, []byte(`"available":true`)) {
		t.Fatalf("source not visible: %d %s", response.StatusCode, payload)
	}
	request, _ := http.NewRequest("GET", srv.URL+"/api/recordings/active-fmp4-4624/sources/1", nil)
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(committed)-17))
	response, e = http.DefaultClient.Do(request)
	if e != nil {
		t.Fatal(e)
	}
	payload, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 206 || response.Header.Get("Content-Type") != "video/mp4" || !bytes.Equal(payload, committed[len(committed)-17:]) {
		t.Fatalf("leaked uncommitted fMP4: %d %v len=%d", response.StatusCode, response.Header, len(payload))
	}
	request, _ = http.NewRequest("GET", srv.URL+"/api/recordings/active-fmp4-4624/sources/1", nil)
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(committed)))
	response, e = http.DefaultClient.Do(request)
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("uncommitted tail leaked: %d", response.StatusCode)
	}
}

func TestFMP4PublicationRejectsForeignAndCorrupt(t *testing.T) {
	stem, path, alias, _ := prepareFMP4Source4624(t)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alias, []byte("foreign video"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := publishCommittedCaptureSource(stem, 1, path); err == nil {
		t.Fatal("foreign file overwritten")
	}
	b, _ := os.ReadFile(alias)
	if string(b) != "foreign video" {
		t.Fatal("foreign file modified")
	}
	os.Remove(alias)
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		t.Fatal(e)
	}
	var original [1]byte
	if _, e = f.ReadAt(original[:], 64); e != nil {
		t.Fatal(e)
	}
	original[0] ^= 0x7f
	if _, e = f.WriteAt(original[:], 64); e != nil {
		t.Fatal(e)
	}
	f.Close()
	if _, err := publishCommittedCaptureSource(stem, 1, path); err == nil {
		t.Fatal("modified fMP4 init was accepted despite checkpoint SHA-256")
	}
}

func TestNativeCapturePublishesFMP4AtFirstFragment(t *testing.T) {
	init, e := os.ReadFile("testdata/fmp4build/init.mp4")
	if e != nil {
		t.Fatal(e)
	}
	frags := map[string][]byte{}
	for i := 0; i < 2; i++ {
		name := fmt.Sprintf("/%03d.m4s", i)
		frags[name], e = os.ReadFile(filepath.Join("testdata/fmp4build", strings.TrimPrefix(name, "/")))
		if e != nil {
			t.Fatal(e)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live.m3u8" {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MEDIA-SEQUENCE:1\n#EXT-X-TARGETDURATION:1\n#EXT-X-MAP:URI=\"/init.mp4\"\n#EXTINF:1,\n/000.m4s\n#EXTINF:1,\n/001.m4s\n#EXT-X-ENDLIST\n")
			return
		}
		if r.URL.Path == "/init.mp4" {
			w.Write(init)
			return
		}
		if data, ok := frags[r.URL.Path]; ok {
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	stem := filepath.Join(t.TempDir(), "stream")
	observed := 0
	res, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 20}, stem, 1, map[uint64]bool{}, func(p Part) {
		if p.Bytes == 0 {
			return
		}
		alias := publishedCaptureSourcePath(stem, 1, ".mp4")
		src, e := os.Lstat(p.Path)
		if e != nil {
			t.Error(e)
			return
		}
		dst, e := os.Lstat(alias)
		if e != nil || !os.SameFile(src, dst) {
			t.Errorf("fMP4 source unavailable during capture: %v", e)
			return
		}
		observed++
	}, nil)
	if err != nil || !res.Ended || res.Segments != 2 || observed < 2 {
		t.Fatalf("capture result=%+v err=%v progress=%d", res, err, observed)
	}
}

func TestProcessedMP4NotMisidentifiedAsOriginal(t *testing.T) {
	root := t.TempDir()
	stem := filepath.Join(root, "channel", "2026-10-26", "capture")
	rec := Record{Status: "done", OutputStem: stem, Files: []Part{{Path: stem + ".mp4"}}}
	if parts := registeredTSSources(rec); len(parts) != 0 {
		t.Fatalf("processed MP4 exposed as original: %+v", parts)
	}
}

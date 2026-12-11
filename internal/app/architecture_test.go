package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitForRecordStatus(t *testing.T, st *Store, id, status string, timeout time.Duration) Record {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, r := range st.read().Recordings {
			if r.ID == id && r.Status == status {
				return r
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("record %s did not become %s: %+v", id, status, st.read().Recordings)
	return Record{}
}

func TestUnfinishedRecordingRecoveredAutomaticallyOnRestart(t *testing.T) {
	stateDir := t.TempDir()
	files := t.TempDir()
	st, err := newStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(files, "2026-10-14 - channel")
	work := workDirFor(stem)
	if err = os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(work, "part-0001.ts")
	if err = os.WriteFile(part, content, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "recover_abc", Name: "channel", Platform: "twitch", Status: "recording", Files: []Part{{Path: part, Bytes: int64(len(content)), Duration: 2}}, Bytes: int64(len(content)), StartedAt: time.Now()}
	if err = st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	st, err = newStore(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, &http.Client{Timeout: time.Second * 3})
	m.recoverUnfinishedRecords()
	m.startBackgroundWorkers()
	defer func() { cancel(); m.wait() }()
	recovered := waitForRecordStatus(t, st, rec.ID, "incomplete", 8*time.Second)
	if len(recovered.Files) != 1 || !strings.HasSuffix(recovered.Files[0].Path, ".mp4") {
		t.Fatalf("automatic recovery failed: %+v", recovered)
	}
	if _, err = os.Stat(recovered.Files[0].Path); err != nil {
		t.Fatal(err)
	}
}

func TestSlowFinalizerDoesNotBlockCapture(t *testing.T) {
	source, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:1\n#EXT-X-TARGETDURATION:1\n#EXTINF:2,\n/1.ts\n#EXT-X-ENDLIST\n")
			return
		}
		if strings.HasSuffix(r.URL.Path, ".ts") {
			_, _ = w.Write(source)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.patchSettings(map[string]json.RawMessage{"recordings_dir": []byte(`"` + filepath.ToSlash(t.TempDir()) + `"`)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, &http.Client{Timeout: 2 * time.Second})
	defer func() { cancel(); m.wait() }()
	// Inject a deliberately slow media processing worker.
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	m.testFinalize = func(_ context.Context, _ *Record, _ Settings) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	defer close(release)
	m.startBackgroundWorkers()
	w := &worker{channel: Channel{ID: "channel", Name: "channel", URL: server.URL + "/live.m3u8", Quality: "best"}}
	info := StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8", Title: "TDD test"}
	exited := make(chan struct{})
	go func() { m.recordSession(ctx, w, info, st.read().Settings); close(exited) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("queued finalizer did not start")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("capture remained blocked by media processing")
	}
	if len(st.read().Recordings) == 0 {
		t.Fatal("capture was never persisted")
	}
}

func TestProbingUsesSameAuthorisedPathForInitialAndReconnect(t *testing.T) {
	st, _ := newStore(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, &http.Client{})
	defer func() { cancel(); m.wait() }()
	var calls atomic.Int32
	m.testProbe = func(context.Context, Channel) (StreamInfo, error) { calls.Add(1); return StreamInfo{Live: true}, nil }
	channel := Channel{URL: "https://twitch.tv/channel"}
	for n := 0; n < 2; n++ {
		_, err := m.probeChannel(ctx, channel)
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("reconnect bypassed configured probe")
	}
}

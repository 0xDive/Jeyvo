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
	"testing"
	"time"
)

func awaitLive4405(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestEditLiveChannelKeepsSingleRecordingAndStartsChat(t *testing.T) {
	media, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	hls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(media)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = fmt.Fprint(w, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-MEDIA-SEQUENCE:100\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n/100.ts\n")
			return
		}
		http.NotFound(w, r)
	}))
	defer hls.Close()
	dir := t.TempDir()
	store, err := newStore(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "recordings")
	if _, err = store.patchSettings(map[string]json.RawMessage{"recordings_dir": json.RawMessage(fmt.Sprintf("%q", output)), "keep_source_ts": json.RawMessage("true")}); err != nil {
		t.Fatal(err)
	}
	original := Channel{ID: "live4405", Name: "First", URL: "https://www.twitch.tv/source4405", Quality: "best", Enabled: true}
	if err = store.addChannel(original); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, store, hls.Client())
	m.testProbe = func(context.Context, Channel) (StreamInfo, error) {
		return StreamInfo{Live: true, Title: "No splits", MediaURL: hls.URL + "/main.m3u8"}, nil
	}
	chatStarted := make(chan string, 4)
	chatEnded := make(chan string, 4)
	m.testChatCapture = func(chatCtx context.Context, rec Record, ch Channel) {
		if ch.URL != original.URL { // the active session keeps its original Twitch login
			chatStarted <- "wrong source"
			return
		}
		f, err := os.OpenFile(rec.ChatFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			chatStarted <- "file error:" + err.Error()
			return
		}
		_, _ = fmt.Fprintf(f, "{\"user\":\"Viewer\",\"text\":\"late chat\",\"at_seconds\":%.3f}\n", time.Since(rec.StartedAt).Seconds())
		_ = f.Close()
		chatStarted <- rec.ID
		<-chatCtx.Done()
		chatEnded <- rec.ID
	}
	m.startBackgroundWorkers()
	m.sync()
	awaitLive4405(t, "first recorded HLS segment", func() bool { return len(store.read().Recordings) == 1 })
	stored := store.read().Recordings[0]
	if stored.ChatFile != stored.OutputStem+".chat.jsonl" {
		t.Fatalf("chat sidecar path not reserved: %+v", stored)
	}
	if _, err := os.Stat(stored.ChatFile); !os.IsNotExist(err) {
		t.Fatalf("disabled chat created file prematurely: %v", err)
	}
	m.mu.RLock()
	originalWorker := m.workers[original.ID]
	m.mu.RUnlock()
	if originalWorker == nil {
		t.Fatal("worker not running")
	}
	patch := func(fields map[string]json.RawMessage) {
		t.Helper()
		if _, err := store.patchChannel(original.ID, fields); err != nil {
			t.Fatal(err)
		}
		m.sync()
		m.mu.RLock()
		current := m.workers[original.ID]
		m.mu.RUnlock()
		if current != originalWorker {
			t.Fatal("editing channel restarted the capture worker")
		}
		if records := store.read().Recordings; len(records) != 1 || records[0].ID != stored.ID {
			t.Fatalf("editing channel split the video: %+v", records)
		}
	}
	patch(map[string]json.RawMessage{"profile": json.RawMessage(`{"chat_enabled":true}`)})
	select {
	case got := <-chatStarted:
		if got != stored.ID {
			t.Fatalf("chat started for %q rather than current record", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("chat did not start while video was active")
	}
	if _, err := os.Stat(stored.ChatFile); err != nil {
		t.Fatalf("chat sidecar not created: %v", err)
	}
	patch(map[string]json.RawMessage{"profile": json.RawMessage(`{"chat_enabled":false}`)})
	select {
	case got := <-chatEnded:
		if got != stored.ID {
			t.Fatal("wrong chat stopped")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("disabling chat did not stop capture")
	}
	// Editing even the source URL must not splice the ongoing old source into
	// a new video; the next stream will use the updated URL and quality.
	patch(map[string]json.RawMessage{"name": json.RawMessage(`"Renamed"`), "url": json.RawMessage(`"https://www.twitch.tv/another4405"`), "quality": json.RawMessage(`"720p"`), "profile": json.RawMessage(`{"chat_enabled":true}`)})
	select {
	case got := <-chatStarted:
		if got != stored.ID {
			t.Fatalf("chat did not resume same record: %s", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("chat did not resume")
	}
	if got := originalWorker.currentChannel(); got.Name != "Renamed" || got.URL != "https://www.twitch.tv/another4405" {
		t.Fatalf("latest config not published: %+v", got)
	}
	records := store.read().Recordings
	if len(records) != 1 || records[0].ID != stored.ID {
		t.Fatalf("edit split live session: %+v", records)
	}
	lines, err := os.ReadFile(stored.ChatFile)
	if err != nil || len(strings.Split(strings.TrimSpace(string(lines)), "\n")) != 2 {
		t.Fatalf("chat append was not resumed: %q, %v", lines, err)
	}
	cancel()
	finished := make(chan struct{})
	go func() { m.wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("worker failed to stop")
	}
}

func TestDisabledChannelStillStopsWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	channel := Channel{ID: "disabled4405", Name: "Stream", URL: "https://www.twitch.tv/disabled4405", Quality: "best", Enabled: false}
	if err = store.addChannel(channel); err != nil {
		t.Fatal(err)
	}
	m := newManager(ctx, store, &http.Client{Timeout: time.Second})
	m.sync()
	m.mu.RLock()
	_, exists := m.workers[channel.ID]
	m.mu.RUnlock()
	if exists {
		t.Fatal("disabled channel was started")
	}
	// No background capture required to validate the stop branch: a worker
	// managed by sync is removed and its context is canceled explicitly.
	workerCtx, stop := context.WithCancel(ctx)
	w := &worker{channel: Channel{ID: channel.ID, Enabled: true}, cancel: stop}
	w.liveConfig()
	m.mu.Lock()
	m.workers[channel.ID] = w
	m.mu.Unlock()
	m.sync()
	select {
	case <-workerCtx.Done():
	default:
		t.Fatal("explicit disable failed to cancel worker")
	}
}

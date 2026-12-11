package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A channel may be edited after probing but before recordSession starts.
// HLS and the stored record must remain bound to the original probe source;
// the new channel URL is only used for a subsequent session.
func TestHLSSessionPreservesProbedChannelSnapshot(t *testing.T) {
	segment, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			_, _ = fmt.Fprint(w, "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:1\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\n/1.ts\n#EXT-X-ENDLIST\n")
		case "/1.ts":
			_, _ = w.Write(segment)
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	var wrongSourceRequests atomic.Int32
	replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrongSourceRequests.Add(1)
		http.Error(w, "wrong source", http.StatusBadGateway)
	}))
	defer replacement.Close()

	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	settings := store.read().Settings
	settings.RecordingsDir = t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m := newManager(ctx, store, origin.Client())
	w := &worker{channel: Channel{ID: "channel", Name: "Edited channel", URL: replacement.URL + "/live.m3u8", Enabled: true}}
	m.workers[w.channel.ID] = w
	beforeEdit := Channel{ID: "channel", Name: "Original channel", URL: origin.URL + "/live.m3u8", Enabled: true}

	m.recordSession(ctx, w, StreamInfo{Live: true, MediaURL: beforeEdit.URL, Title: "Original stream"}, settings, beforeEdit)
	if err := ctx.Err(); err != nil {
		t.Fatalf("capture did not complete before context deadline: %v", err)
	}
	if wrongSourceRequests.Load() != 0 {
		t.Fatal("changed channel unexpectedly redirected the active HLS session")
	}
	recordings := store.read().Recordings
	if len(recordings) != 1 {
		t.Fatalf("expected one recorded session, got %d", len(recordings))
	}
	rec := recordings[0]
	if rec.Name != beforeEdit.Name || rec.Title != "Original stream" || rec.ChannelID != beforeEdit.ID {
		t.Fatalf("record source changed with settings edit: %+v", rec)
	}
	if len(rec.Files) != 1 || rec.Files[0].Bytes == 0 || !filepath.IsAbs(rec.Files[0].Path) {
		t.Fatalf("committed source was not registered: %+v", rec.Files)
	}
	if rec.CaptureEndState != "done" || rec.Status != "finalizing" {
		t.Fatalf("completed capture not submitted for background finalization: %+v", rec)
	}
}

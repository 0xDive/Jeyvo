package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/twitchchat"
)

func TestRecordMarkersPersistAndRejectUnsafeText(t *testing.T) {
	dir := t.TempDir()
	stem := filepath.Join(dir, "stream")
	rec := Record{ID: "record-1", StartedAt: time.Now().Add(-time.Hour), OutputStem: stem}
	if _, err := addRecordMarker(rec, "   ", -1); err == nil {
		t.Fatal("blank marker allowed")
	}
	mk, err := addRecordMarker(rec, "Начало босса", 43.5)
	if err != nil {
		t.Fatal(err)
	}
	if mk.AtSeconds != 43.5 {
		t.Fatal("offset lost")
	}
	markers, err := listRecordMarkers(rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 1 || markers[0].Label != "Начало босса" {
		t.Fatalf("lost markers: %+v", markers)
	}
	if _, err := os.Stat(stem + ".markers.json"); err != nil {
		t.Fatal(err)
	}
}

func TestChatLineParser(t *testing.T) {
	msg, ok := twitchchat.ParsePrivmsg("@id=msg123;display-name=Viewer; tmi-sent-ts=1720000000000 :viewer!viewer@viewer.tmi.twitch.tv PRIVMSG #nelyaray :Hello world", "nelyaray")
	if !ok || msg.Text != "Hello world" || msg.User != "Viewer" || msg.ID != "msg123" {
		t.Fatalf("message: %+v; valid=%v", msg, ok)
	}
	if _, ok := twitchchat.ParsePrivmsg(":nick PRIVMSG #other :Hi", "nelyaray"); ok {
		t.Fatal("other channel accepted")
	}
}

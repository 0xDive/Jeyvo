package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCrashRecoveryDoesNotPublishCorruptPart(t *testing.T) {
	dir := t.TempDir()
	store, err := newStore(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(dir, "Capture")
	path := filepath.Join(workDirFor(stem), "part-0001.ts.part")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte("corrupted-media-not-an-hls-packet")
	if err = os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "damaged-425", Name: "damaged", StartedAt: time.Now(), Status: "finalizing", OutputStem: stem, Files: []Part{{Path: path, Bytes: int64(len(original)), Duration: 10}}}
	if err = store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), store, http.DefaultClient)
	if parts := findCapturedParts(rec); len(parts) != 0 {
		t.Fatalf("unsafe partial input accepted: %+v", parts)
	}
	m.recoverUnfinishedRecords()
	got := store.read().Recordings[0]
	if got.Status != "incomplete" || !strings.Contains(got.Reason, "частей") {
		t.Fatalf("record stuck or mislabeled: %+v", got)
	}
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != string(original) {
		t.Fatal("unverified source was modified or deleted", err)
	}
	if _, err = os.Stat(strings.TrimSuffix(path, ".part")); !os.IsNotExist(err) {
		t.Fatal("corrupt part falsely published", err)
	}
}

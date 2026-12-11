package app

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestFinalizationDropsOnlyOwnedTemporaryAudioVideo(t *testing.T) {
	data := t.TempDir()
	st, err := newStore(filepath.Join(data, "config"))
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(data, "record")
	for _, dir := range []string{workDirFor(stem), workDirFor(stem + ".audio")} {
		if err := os.MkdirAll(dir, 0750); err != nil {
			t.Fatal(err)
		}
	}
	video := filepath.Join(workDirFor(stem), "part-0001.ts")
	audio := filepath.Join(workDirFor(stem+".audio"), "part-0001.aac")
	external := filepath.Join(data, "valuable.ts")
	for _, p := range []string{video, audio, external} {
		if err := os.WriteFile(p, []byte("original"), 0640); err != nil {
			t.Fatal(err)
		}
	}
	rec := Record{ID: "session", OutputStem: stem, SourceFiles: []Part{{Path: video}, {Path: audio}, {Path: external}}}
	manager := newManager(context.Background(), st, http.DefaultClient)
	manager.settleCaptureSources(&rec, stem, false)
	for _, p := range []string{video, audio} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("temporary source not cleared: %s (%v)", p, err)
		}
	}
	if _, err := os.Stat(external); err != nil {
		t.Fatal("unrelated media deleted:", err)
	}
}

func TestSourceRetentionExposesVisibleFilesAndUpdatesHistory(t *testing.T) {
	data := t.TempDir()
	st, err := newStore(filepath.Join(data, "config"))
	if err != nil {
		t.Fatal(err)
	}
	stem := filepath.Join(data, "broadcast")
	path := filepath.Join(workDirFor(stem+".audio"), "part-0001.aac")
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("audio bytes"), 0640); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "session", OutputStem: stem, SourceFiles: []Part{{Path: path}}, Files: []Part{{Path: stem + ".mp4"}}, Status: "done"}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	manager := newManager(context.Background(), st, http.DefaultClient)
	manager.settleCaptureSources(&rec, stem, true)
	archived := filepath.Join(stem+" - sources", "source 01.aac")
	if rec.SourceFiles[0].Path != archived {
		t.Fatalf("source path not updated: %+v", rec.SourceFiles)
	}
	if b, err := os.ReadFile(archived); err != nil || string(b) != "audio bytes" {
		t.Fatalf("archive: %q %v", b, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("hidden original not cleared: %v", err)
	}
	dataNow := st.read()
	if len(dataNow.Recordings) != 1 || dataNow.Recordings[0].SourceFiles[0].Path != archived {
		t.Fatal("source path not persisted")
	}
}

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFinishRemuxAndPreserveOriginal(t *testing.T) {
	for _, tc := range []struct {
		name, ext string
		keep      bool
	}{
		{"mp4_preserve_ts", "mp4", false},
		{"mov_keep_ts", "mov", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := newStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			bytes, err := os.ReadFile("testdata/avc_aac.ts")
			if err != nil {
				t.Fatal(err)
			}
			ts := filepath.Join(dir, "test.ts")
			if err = os.WriteFile(ts, bytes, 0600); err != nil {
				t.Fatal(err)
			}
			rec := Record{ID: newID(), Status: "finalizing", Name: "test", Files: []Part{{Path: ts, Bytes: int64(len(bytes)), Duration: 2}}, Bytes: int64(len(bytes))}
			if err = store.addRecord(rec); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			mgr := newManager(ctx, store, &http.Client{})
			mgr.finalizeParts(&rec, Settings{OutputContainer: tc.ext, KeepSourceTS: tc.keep})
			cancel()
			mgr.wait()
			if len(rec.RemuxErrors) > 0 {
				t.Fatal(rec.RemuxErrors)
			}
			if !strings.HasSuffix(rec.Files[0].Path, "."+tc.ext) {
				t.Fatalf("wrong output: %+v", rec.Files)
			}
			saved := store.read().Recordings[0]
			if saved.Files[0].Path != rec.Files[0].Path || saved.Bytes != rec.Bytes {
				t.Fatal("history was not updated before deleting TS")
			}
			if _, err := os.Stat(rec.Files[0].Path); err != nil {
				t.Fatal(err)
			}
			_, err = os.Stat(ts)
			if err != nil {
				t.Fatal("original TS lost without explicit cleanup", err)
			}
			if len(saved.SourceFiles) != 1 || saved.SourceFiles[0].Path != ts {
				t.Fatal("preserved source missing from catalog", saved.SourceFiles)
			}
		})
	}
}

func TestFailedRemuxKeepsTSAndWarnsTelegram(t *testing.T) {
	dir := t.TempDir()
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := filepath.Join(dir, "corrupted.ts")
	if err := os.WriteFile(ts, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: newID(), Status: "finalizing", Name: "test", Files: []Part{{Path: ts, Bytes: 3}}}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, store, &http.Client{})
	mgr.finalizeParts(&rec, Settings{OutputContainer: "mp4"})
	cancel()
	mgr.wait()
	if len(rec.RemuxErrors) != 1 {
		t.Fatalf("no warning: %+v", rec)
	}
	if rec.Files[0].Path != ts {
		t.Fatal("lost original path")
	}
	if _, err := os.Stat(ts); err != nil {
		t.Fatal(err)
	}
	msg := telegramEnd(rec)
	if !strings.Contains(msg, "⚠️") || !strings.Contains(msg, "TS") {
		t.Fatal("missing remux warning", msg)
	}
}

func TestSettingsOutputFormatAndMigration(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.read().Settings.OutputContainer != "mp4" {
		t.Fatal("MP4 must be default")
	}
	_, err = st.patchSettings(map[string]json.RawMessage{"output_container": []byte(`"mov"`), "keep_source_ts": []byte(`true`)})
	if err != nil {
		t.Fatal(err)
	}
	if !st.read().Settings.KeepSourceTS || st.read().Settings.OutputContainer != "mov" {
		t.Fatal("MOV settings were not persisted")
	}
	_, err = st.patchSettings(map[string]json.RawMessage{"output_container": []byte(`"avi"`)})
	if err == nil {
		t.Fatal("invalid output accepted")
	}
	if st.read().Settings.OutputContainer != "mov" {
		t.Fatal("invalid patch changed state")
	}
	if err = st.change(func(d *DiskState) error { d.Settings.OutputContainer = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	migrated, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if migrated.read().Settings.OutputContainer != "mp4" {
		t.Fatal("2.0 settings were not migrated")
	}
}

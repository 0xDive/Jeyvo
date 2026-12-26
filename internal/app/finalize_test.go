package app

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFinalizeSevenPartsIntoOneFile(t *testing.T) {
	for _, tt := range []struct {
		name, source string
		duration     float64
	}{
		{"ts", "../media/testdata/high_bframes.ts", 2.0},
		{"fmp4", "../media/testdata/fmp4_avc_aac.mp4", 2.0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			folder := t.TempDir()
			settings := defaultSettings(folder)
			settings.RecordingsDir = folder
			settings.OutputContainer = "mp4"
			stem := filepath.Join(folder, "2026-10-13 - test")
			working := workDirFor(stem)
			if err := os.MkdirAll(working, 0700); err != nil {
				t.Fatal(err)
			}
			store, err := newStore(filepath.Join(folder, "state"))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			manager := newManager(ctx, store, &http.Client{})
			defer func() { cancel(); manager.wait() }()
			fixture, err := os.ReadFile(tt.source)
			if err != nil {
				t.Fatal(err)
			}
			ext := filepath.Ext(tt.source)
			rec := Record{ID: newID(), Name: "channel", Title: "Test stream", Status: "finalizing", outputStem: stem}
			for i := 1; i <= 7; i++ {
				path := filepath.Join(working, "part-000"+string(rune('0'+i))+ext)
				if err := os.WriteFile(path, fixture, 0600); err != nil {
					t.Fatal(err)
				}
				rec.Files = append(rec.Files, Part{Path: path, Bytes: int64(len(fixture)), Duration: tt.duration})
				rec.Bytes += int64(len(fixture))
			}
			if err := store.addRecord(rec); err != nil {
				t.Fatal(err)
			}
			manager.finalizeRecording(&rec, settings)
			if len(rec.RemuxErrors) != 0 || len(rec.Files) != 1 {
				t.Fatalf("not merged to one: %+v", rec)
			}
			final := rec.Files[0]
			if final.Path != stem+".mp4" || final.Bytes < 10000 {
				t.Fatalf("wrong output: %+v", final)
			}
			if _, err := os.Stat(final.Path); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 7; i++ {
				if _, err := os.Stat(filepath.Join(working, "part-000"+string(rune('0'+i))+ext)); !os.IsNotExist(err) {
					t.Fatalf("part %d not removed after durable success: %v", i, err)
				}
			}
			saved := store.read().Recordings[0]
			if len(saved.Files) != 1 || saved.Files[0].Path != final.Path {
				t.Fatalf("database not updated: %+v", saved)
			}
			if f, err := exec.LookPath("ffmpeg"); err == nil {
				out, err := exec.Command(f, "-v", "error", "-i", final.Path, "-f", "null", "-").CombinedOutput()
				if err != nil || strings.TrimSpace(string(out)) != "" {
					t.Fatalf("final output has decode errors: %v: %s", err, out)
				}
			}
		})
	}
}

func TestFinalizeBrokenPartKeepsRecoverableChunks(t *testing.T) {
	folder := t.TempDir()
	stem := filepath.Join(folder, "Channel - episode")
	working := workDirFor(stem)
	if err := os.MkdirAll(working, 0700); err != nil {
		t.Fatal(err)
	}
	settings := defaultSettings(folder)
	src, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(working, "part-0001.ts")
	second := filepath.Join(working, "part-0002.ts")
	if err := os.WriteFile(first, src, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := newStore(filepath.Join(folder, "state"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, store, &http.Client{})
	defer func() { cancel(); m.wait() }()
	rec := Record{ID: newID(), outputStem: stem, Name: "Channel", Status: "finalizing", Files: []Part{{Path: first, Bytes: int64(len(src))}, {Path: second, Bytes: 6}}}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	m.finalizeRecording(&rec, settings)
	if len(rec.RemuxErrors) == 0 || len(rec.Files) != 2 {
		t.Fatalf("expected two recoverable chunks: %+v", rec)
	}
	if _, err := os.Stat(stem + ".mp4"); !os.IsNotExist(err) {
		t.Fatal("invalid final MP4 exists")
	}
	for _, part := range rec.Files {
		if _, err := os.Stat(part.Path); err != nil {
			t.Fatalf("chunk lost: %+v %v", part, err)
		}
		if !strings.Contains(part.Path, " - parts") {
			t.Fatalf("chunk not visible: %+v", part)
		}
	}
	if len(store.read().Recordings[0].Files) != 2 {
		t.Fatal("history lost recovery chunks")
	}
}

func TestFinalizeSingleInterruptedTS(t *testing.T) {
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.RecordingsDir = root
	settings.OutputContainer = "mp4"
	settings.DisableJoinEncode = true
	stem := filepath.Join(root, "interrupted")
	dir := workDirFor(stem)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "part-0001.ts")
	size := interruptedTS(t, src)
	store, err := newStore(filepath.Join(root, "state"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	manager := newManager(ctx, store, &http.Client{})
	defer func() { cancel(); manager.wait() }()
	rec := Record{ID: newID(), Name: "channel", Title: "Test", Status: "finalizing", outputStem: stem, MissingSegments: 26, CaptureEndState: "incomplete", Bytes: size, Files: []Part{{Path: src, Bytes: size, Duration: 8}}}
	if err := store.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	manager.finalizeRecording(&rec, settings)
	saved := store.read().Recordings[0]
	if len(saved.Files) != 1 || saved.Files[0].Path != stem+".mp4" || saved.MissingSegments != 26 || saved.Verification.DurationSeconds < 7.9 || saved.Verification.DurationSeconds > 8.3 {
		t.Fatalf("unexpected result: %+v", saved)
	}
}

package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A recording can contain only source TS pieces or several incomplete parts.
// Opening its folder must not be tied to playback's one-final-MP4 rule.
func TestRecordingRevealTargetForMultipartAndSourceOnly(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	sourceDir := filepath.Join(root, "sources")
	if err := os.MkdirAll(sourceDir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(sourceDir, "source 01.ts")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	partDir := filepath.Join(root, "parts")
	if err := os.MkdirAll(partDir, 0700); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(partDir, "part 01.ts")
	second := filepath.Join(partDir, "part 02.ts")
	for _, file := range []string{first, second} {
		if err := os.WriteFile(file, []byte("some video"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.addRecord(Record{ID: "multipart-4644", Status: "incomplete", Files: []Part{{Path: first}, {Path: second}}, SourceFiles: []Part{{Path: source}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "source-only-4644", Status: "recording", SourceFiles: []Part{{Path: source}}}); err != nil {
		t.Fatal(err)
	}
	api := &API{store: st}
	got, err := api.recordingRevealTarget("multipart-4644")
	if err != nil || got != first {
		t.Fatalf("multipart: %q, %v", got, err)
	}
	got, err = api.recordingRevealTarget("source-only-4644")
	if err != nil || got != source {
		t.Fatalf("source only: %q, %v", got, err)
	}
	if _, err = api.recordingFile("multipart-4644"); err == nil {
		t.Fatal("multipart was wrongly considered directly playable")
	}
	for _, id := range []string{"not-found", "../multipart-4644", "/etc/passwd"} {
		if _, err = api.recordingRevealTarget(id); err == nil {
			t.Fatalf("accepted invalid record %q", id)
		}
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	got, err = api.recordingRevealTarget("multipart-4644")
	if err != nil || got != second {
		t.Fatalf("skipped missing first part: %q %v", got, err)
	}
}

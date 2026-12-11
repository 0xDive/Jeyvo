package postprocess

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRepairRenameNeverOverwritesFinishedOutput(t *testing.T) {
	folder := t.TempDir()
	pending := filepath.Join(folder, "pending.mp4")
	finished := filepath.Join(folder, "finished.mp4")
	for path, value := range map[string]string{pending: "new", finished: "existing"} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := PublishRepairRename(pending, finished); err == nil {
		t.Fatal("replaced existing output")
	}
	got, err := os.ReadFile(finished)
	if err != nil || string(got) != "existing" {
		t.Fatalf("existing file was changed: %q %v", got, err)
	}
	got, err = os.ReadFile(pending)
	if err != nil || string(got) != "new" {
		t.Fatalf("pending file was changed: %q %v", got, err)
	}
}

func TestWindowsRepairRenamePublishesNewOutput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("MoveFileExW fallback applies only to Windows")
	}
	folder := t.TempDir()
	pending := filepath.Join(folder, "pending.mp4")
	finished := filepath.Join(folder, "finished.mp4")
	if err := os.WriteFile(pending, []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PublishRepairRename(pending, finished); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(finished)
	if err != nil || string(got) != "video" {
		t.Fatalf("failed to publish: %q %v", got, err)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatalf("pending file still exists: %v", err)
	}
}

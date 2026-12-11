package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrintRecordingPathsReadOnlyAndWarnsAboutRoot(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(t.TempDir(), "Неля", "2026-10-13")
	state := DiskState{Settings: Settings{RecordingsDir: root}, Channels: []Channel{{Name: "Неля", URL: "https://www.twitch.tv/nelyaray"}}}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(dataDir, "state.json")
	if err := os.WriteFile(configFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	if err := printRecordingPaths(dataDir, now, &buf); err != nil {
		t.Fatal(err)
	}
	text := buf.String()
	if !strings.Contains(text, "ВНИМАНИЕ") || !strings.Contains(text, filepath.Join(root, "Неля", "2026-10-14")) {
		t.Fatalf("wrong root diagnostics: %s", text)
	}
	after, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("diagnostics changed state")
	}
	if _, err := os.Stat(filepath.Join(root, "Неля")); !os.IsNotExist(err) {
		t.Fatalf("diagnostics created recording folder: %v", err)
	}
}

func TestRepairSavedTSDifferentProfilesUsesExplicitEncoder(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "Неля - parts")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	clips := []string{"testdata/avc_aac.ts", "testdata/avc_aac.ts", "testdata/high_bframes.ts", "testdata/avc_aac.ts", "testdata/avc_aac.ts", "testdata/high_bframes.ts", "testdata/high_bframes.ts"}
	for i, src := range clips {
		content, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(folder, "часть "+strings.Repeat("0", 1)+string(rune('1'+i))+".ts")
		if err := os.WriteFile(dst, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	inputs, err := findRecoverableTS(folder)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "Неля.mp4")
	if _, _, err := recoverSavedTS(context.Background(), inputs, target, "mp4", "copy"); err == nil {
		t.Fatal("lossless repair should refuse incompatible H.264 parameters")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("lossless failure created invalid result")
	}
	size, encoded, err := recoverSavedTS(context.Background(), inputs, target, "mp4", "libx264")
	if err != nil {
		t.Fatal(err)
	}
	if size < 1024 || !encoded {
		t.Fatalf("expected encoded result: %d, %v", size, encoded)
	}
	decoded, err := exec.Command("ffmpeg", "-v", "error", "-i", target, "-f", "null", "-").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(decoded)) != 0 {
		t.Fatalf("final not decodable: %s (%v)", decoded, err)
	}
	for _, path := range inputs {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("original part was modified or removed: %v", err)
		}
	}
}

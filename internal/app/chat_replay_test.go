package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A recording can contain only five minutes of playable MP4 while the chat
// archive covers a two-hour capture. The API must preserve the original chat
// clock rather than force its timestamps into the shorter media timeline.
func TestChatReplayFirstAndLastPreserveCaptureClock(t *testing.T) {
	dir := t.TempDir()
	rec := Record{ID: "vod-435", OutputStem: filepath.Join(dir, "vod"), DurationSeconds: 8100}
	rec.ChatFile = rec.OutputStem + ".chat.jsonl"
	lines := []string{
		`{"user":"later","at_seconds":8001,"text":"late"}`,
		`{"user":"earlier","at_seconds":7900,"text":"earlier"}`,
		`{"user":"last","at_seconds":8102,"text":"last"}`,
		`{"user":"corrupt","at_seconds":-1,"text":"invalid"}`,
	}
	if err := os.WriteFile(rec.ChatFile, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := recordChatSummary(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Available || got.TotalMessages != 3 || got.FirstMessageSeconds != 7900 || got.LastMessageSeconds != 8102 || got.DurationSeconds != 8102 {
		t.Fatalf("lost capture-relative message clock: %+v", got)
	}
	// Chat windows remain keyed to the original, monotonic-free timeline.
	win, err := recordChatWindow(rec, 8001)
	if err != nil || len(win.Messages) == 0 {
		t.Fatalf("window %+v err %v", win, err)
	}
}

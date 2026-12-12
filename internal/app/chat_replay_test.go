package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChatReplaySeekKeepsSparseHistory(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "chat")
	rec := Record{OutputStem: stem, ChatFile: stem + ".chat.jsonl"}
	var lines strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&lines, "{\"user\":\"viewer\",\"at_seconds\":%d}\n", i*60)
	}
	check := func(minute, first, last int) {
		t.Helper()
		win, err := recordChatWindow(rec, float64(minute*60))
		if err != nil || win.Truncated || len(win.Messages) != last-first+1 {
			t.Fatalf("seek to minute %d: got %d messages, truncated=%t, err=%v", minute, len(win.Messages), win.Truncated, err)
		}
		for i, msg := range win.Messages {
			if want := float64((first + i) * 60); msg.AtSeconds != want {
				t.Fatalf("seek to minute %d: message %d at %v, want %v", minute, i, msg.AtSeconds, want)
			}
		}
	}
	if err := os.WriteFile(rec.ChatFile, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	check(256, 177, 257) // Exactly on a sparse index boundary, plus one prefetched message.
	check(3, 0, 4)
	check(405, 320, 399) // No recent activity.

	// Late writes with older timestamps must not displace the most recent messages.
	lines.WriteString(`{"user":"late","at_seconds":1}` + "\n")
	if err := os.WriteFile(rec.ChatFile, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	check(256, 177, 257)
}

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

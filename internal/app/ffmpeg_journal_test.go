package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestFFmpegJournalDurableStructuredProgressAndRedaction(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("requires FFmpeg")
	}
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	manager := newManager(context.Background(), store, nil)
	job := jobs.Job{ID: "journal433", Kind: jobs.Repair, RecordID: "record433"}
	ctx := manager.withJobMediaDiagnostics(context.Background(), job)
	out := filepath.Join(root, "private_recording_secret.mp4")
	cmd := backgroundCommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-progress", "pipe:1", "-nostats", "-f", "lavfi", "-i", "color=c=blue:s=64x64:r=5:d=2", "-c:v", "mpeg4", "-f", "mp4", "-y", out)
	result, err := runFFmpeg(ctx, cmd)
	if err != nil {
		t.Fatalf("real FFmpeg failed: %v: %s", err, result)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
	page, err := newEventJournal(root).List(MonitorEventFilter{JobID: job.ID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	started, progress, finished := false, false, false
	for _, ev := range page.Events {
		if ev.RecordID != job.RecordID || ev.Kind != "ffmpeg" {
			t.Fatal(ev)
		}
		if strings.Contains(ev.Message, "private_recording_secret.mp4") {
			t.Fatal("file path leaked", ev)
		}
		for _, val := range ev.Details {
			if strings.Contains(val, root) || strings.Contains(val, "private_recording_secret") {
				t.Fatal("detail path leaked", ev)
			}
		}
		switch ev.Code {
		case "start":
			started = true
			if ev.Details["mode"] != "cpu" || ev.Details["video_encoder"] != "mpeg4" {
				t.Fatal("wrong start", ev)
			}
		case "progress":
			progress = true
			if ev.Details["pid"] == "" || ev.Details["frames"] == "" {
				t.Fatal("no process telemetry", ev)
			}
		case "finish":
			finished = true
			if ev.Details["state"] != "success" {
				t.Fatal("wrong exit", ev)
			}
		}
	}
	if !started || !progress || !finished {
		t.Fatalf("incomplete journal: %+v", page)
	}
	search, err := newEventJournal(root).List(MonitorEventFilter{Query: "mpeg4", Limit: 20})
	if err != nil || search.Total < 1 {
		t.Fatalf("missing detail search: %+v %v", search, err)
	}
}

func TestMonitorDetailsAllowlistAndPrivacy(t *testing.T) {
	root := t.TempDir()
	journal := newEventJournal(root)
	err := journal.Append(MonitorEvent{At: time.Now().UTC(), Kind: "ffmpeg", Code: "progress", Message: "running", Details: map[string]string{
		"backend": "nvenc", "video_encoder": "h264_nvenc", "fps": "58.2", "evil_path": "/secret/private", "speed": "https://cdn.example/path?token=SECRET_VALUE", "video_bitrate": strings.Repeat("a", 200),
	}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := newEventJournal(root).List(MonitorEventFilter{Limit: 10})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	details := page.Events[0].Details
	if details["evil_path"] != "" || details["fps"] != "58.2" || strings.Contains(details["speed"], "SECRET_VALUE") || len(details["video_bitrate"]) > 120 {
		t.Fatal(details)
	}
	search, err := journal.List(MonitorEventFilter{Query: "h264_nvenc", Limit: 10})
	if err != nil || search.Total != 1 {
		t.Fatalf("detail search not working: %+v %v", search, err)
	}
}

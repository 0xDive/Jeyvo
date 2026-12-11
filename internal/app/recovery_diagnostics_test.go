package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestFailedAssemblyExplainsCauseInExportedEvents(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.ts")
	if err := os.WriteFile(source, []byte("original source remains here"), 0600); err != nil {
		t.Fatal(err)
	}
	record := Record{ID: "test-4629", ChannelID: "channel-4629", Name: "Макс", Status: "finalizing", Files: []Part{{Path: source, Bytes: 28}}, StartedAt: time.Now(), SuppressNotifications: true}
	manager, store := mkFinalizationTestManager(t, record)
	manager.testFinalize = func(_ context.Context, r *Record, _ Settings) {
		r.RemuxErrors = []string{`FFmpeg: failed to parse moof https://cdn.example/private.m3u8?sig=secret`}
	}
	body, err := json.Marshal(snapshotProcessing(defaultSettings(root)))
	if err != nil {
		t.Fatal(err)
	}
	j := jobs.Job{ID: "finalize_test-4629", RecordID: record.ID, Body: string(body), EndState: "incomplete", EndReason: "missing HLS"}
	err = manager.runFinalize(context.Background(), j)
	if !errors.Is(err, errNeedsAttention) {
		t.Fatalf("expected actionable media issue: %v", err)
	}
	saved := store.read().Recordings[0]
	if saved.Status != "incomplete" || len(saved.RemuxErrors) != 1 {
		t.Fatalf("unrecorded failure: %+v", saved)
	}
	if _, err = os.Stat(source); err != nil {
		t.Fatalf("original source lost: %v", err)
	}
	page, err := manager.diagnostics.List(MonitorEventFilter{RecordID: record.ID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range page.Events {
		if event.Code != "assembly_error" {
			continue
		}
		count++
		if !strings.Contains(event.Message, "failed to parse moof") || strings.Contains(event.Message, "secret") || strings.Contains(event.Message, "private.m3u8") {
			t.Fatalf("unhelpful or unsafe diagnostic: %+v", event)
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one detailed processing event, got %d events=%+v", count, page.Events)
	}
}

func TestRepeatedJournalRedactionKeepsSafeOrigin(t *testing.T) {
	once := redactDiagnostics(`GET https://cdn.example/private?sig=secret: bad moof`)
	twice := redactDiagnostics(once)
	if twice != once || !strings.Contains(twice, "https://cdn.example/[путь_скрыт]") || strings.Contains(twice, "secret") {
		t.Fatalf("redaction not idempotent: %q then %q", once, twice)
	}
}

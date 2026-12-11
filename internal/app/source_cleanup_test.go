package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/mediaverify"
)

// A manual preview may waive only the retention age. It must still require a
// complete verified output, registered originals, and a one-time confirmation.
func TestManualSourceCleanupPreviewKeepsVerificationGuard(t *testing.T) {
	st, _, srv, root := deleteFixture(t)
	now := time.Now().UTC()
	stem := filepath.Join(root, "channel", "2026-10-25", "live-test")
	workdir := workDirFor(stem)
	if err := os.MkdirAll(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	output := stem + ".mp4"
	source := filepath.Join(workdir, "part-0001.mp4")
	if err := os.WriteFile(output, []byte("verified output fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("original source bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	result := mediaverify.Result{Status: "verified", DurationSeconds: 60, Warning: "Полная проверка декодирования FFmpeg пройдена", CheckedAt: now}
	record := Record{ID: "cleanup-manual", Name: "Неля", Status: "done", CaptureEndState: "done", StartedAt: now.Add(-time.Hour), DurationSeconds: 60, OutputStem: stem,
		Files:       []Part{{Path: output, Bytes: int64(len("verified output fixture"))}},
		SourceFiles: []Part{{Path: source, Bytes: int64(len("original source bytes"))}}, Verification: result}
	if err := st.addRecord(record); err != nil {
		t.Fatal(err)
	}
	// Policy default 30 days: normal preview excludes this fresh recording.
	code, ordinary := requestLibrary44(t, srv.URL, "POST", "/api/integrity/sources/preview", `{}`)
	if code != 200 || len(ordinary["items"].([]any)) != 0 {
		t.Fatalf("ordinary preview = %d %#v", code, ordinary)
	}
	if reasons, ok := ordinary["breakdown"].(map[string]any); !ok || reasons["retention"] != float64(1) {
		t.Fatalf("retention exclusion missing: %#v", ordinary["breakdown"])
	}
	code, manual := requestLibrary44(t, srv.URL, "POST", "/api/integrity/sources/preview", `{"ignore_retention":true}`)
	if code != 200 || len(manual["items"].([]any)) != 1 {
		t.Fatalf("manual preview = %d %#v", code, manual)
	}
	if reasons, ok := manual["breakdown"].(map[string]any); !ok || reasons["eligible"] != float64(1) {
		t.Fatalf("manual preview counters missing: %#v", manual["breakdown"])
	}
	// Preview alone cannot delete sources.
	if _, err := os.Stat(source); err != nil {
		t.Fatal("preview removed source", err)
	}
	// A changed output must invalidate a previously generated one-time plan.
	if err := os.WriteFile(output, []byte("changed output"), 0600); err != nil {
		t.Fatal(err)
	}
	code, outcome := requestLibrary44(t, srv.URL, "POST", "/api/integrity/sources/cleanup", `{"token":"`+manual["token"].(string)+`","confirm":true}`)
	if code != 200 && code != 409 {
		t.Fatalf("unexpected cleanup response %d %#v", code, outcome)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal("source removed after output changed", err)
	}
	// Unknown paths and non-boolean overrides rejected.
	for _, bad := range []string{`{"ignore_retention":"yes"}`, `{"ignore_retention":true,"file":"/secret"}`, `{"path":"/secret"}`} {
		if code, _ := requestLibrary44(t, srv.URL, "POST", "/api/integrity/sources/preview", bad); code != 400 {
			t.Fatalf("accepted %s: %d", bad, code)
		}
	}
}

package app

import (
	"os"
	"path/filepath"
	"testing"
)

// The app/storage boundary must not discard the reason a recorder opened a
// new part. That reason is persisted and later used by recovery diagnostics.
func TestRecoveredPartKeepsBoundaryReasonAcrossStorageProjection(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "recording")
	path := filepath.Join(workDirFor(stem), "part-0001.ts")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	media, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, media, 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{OutputStem: stem, Files: []Part{{Path: path, Duration: 5, BoundaryReason: "hls_discontinuity"}}}
	parts := findCapturedParts(rec)
	if len(parts) != 1 || parts[0].Bytes != int64(len(media)) || parts[0].Duration != 5 || parts[0].BoundaryReason != "hls_discontinuity" {
		t.Fatalf("recovery lost capture part metadata: %+v", parts)
	}
}

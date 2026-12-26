package media

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanOriginalTSPreventsChangedSPSInsideOnePart(t *testing.T) {
	a, err := os.ReadFile("testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	healthy := filepath.Join(folder, "healthy.ts")
	if err := os.WriteFile(healthy, a, 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTSCodecStability(context.Background(), []string{healthy}); err != nil {
		t.Fatalf("rejected healthy H264/AAC: %v", err)
	}
	merged := filepath.Join(folder, "codec-switch.ts")
	if err := os.WriteFile(merged, append(a, b...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTSCodecStability(context.Background(), []string{merged}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "sps") {
		t.Fatalf("codec-change in the middle of an otherwise probeable TS must be rejected: %v", err)
	}
	// Neither payload is changed by the scanner.
	cuts, err := FindTSCodecCuts(context.Background(), merged)
	// The second fixture starts with a single SDT packet before its PAT.
	if err != nil || len(cuts) != 1 || cuts[0] != int64(len(a)+188) {
		t.Fatalf("legacy cuts %v want PAT at %d, err=%v", cuts, len(a)+188, err)
	}
	content, err := os.ReadFile(merged)
	if err != nil || len(content) != len(a)+len(b) {
		t.Fatalf("source corrupted: %v", err)
	}
}

func TestScanTSRejectsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckTSCodecStability(ctx, []string{"anything.ts"}); err == nil {
		t.Fatal("accepted cancellation")
	}
}

package postprocess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOptionsPreserveQueuedJSONAndFillLegacyDefaults(t *testing.T) {
	raw := []byte(`{"output_container":"mov","keep_source_ts":true,"verify_mode":"full","hardware_decode":true}`)
	var got Options
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	normalized := got.WithDefaults()
	if normalized.OutputContainer != "mov" || normalized.VideoMode != "copy" || normalized.VerifyMode != "full" || normalized.GPUBackend != "auto" || !normalized.KeepSourceTS || !normalized.HardwareDecode {
		t.Fatalf("processing options lost or changed: %+v", normalized)
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "token") || strings.Contains(string(encoded), "password") {
		t.Fatalf("credentials must never be embedded in media jobs: %s", encoded)
	}
}

func TestCommittedOutputRequiresExactRegularFile(t *testing.T) {
	root := t.TempDir()
	stem := filepath.Join(root, "recording")
	final := stem + ".mp4"
	if err := os.WriteFile(final, []byte("complete"), 0600); err != nil {
		t.Fatal(err)
	}
	if !CommittedOutput(stem, final, 8, false) {
		t.Fatal("verified durable output rejected")
	}
	for name, args := range map[string]struct {
		stem, path string
		size       int64
		remux      bool
	}{
		"wrong size":         {stem, final, 7, false},
		"wrong path":         {stem, stem + ".mp4.part", 8, false},
		"empty stem":         {"", final, 8, false},
		"remux failed":       {stem, final, 8, true},
		"nonexistent":        {stem, stem + ".ts", 8, false},
		"unsupported output": {stem, stem + ".mkv", 8, false},
	} {
		if CommittedOutput(args.stem, args.path, args.size, args.remux) {
			t.Errorf("%s was mistaken for durable output", name)
		}
	}
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "external.mp4")
	if err := os.WriteFile(target, []byte("complete"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, final); err == nil && CommittedOutput(stem, final, 8, false) {
		t.Fatal("symlink must not be treated as committed output")
	}
}

func TestRecoverFinalStateDoesNotInventSuccessfulRecording(t *testing.T) {
	tests := []struct {
		name, capture, status, reason, want string
		missing                             uint64
	}{
		{"explicit complete", "done", "interrupted", "", "done", 0},
		{"explicit stopped", "stopped", "interrupted", "", "stopped", 0},
		{"explicit incomplete", "incomplete", "finalizing", "", "incomplete", 0},
		{"missing takes precedence", "done", "finalizing", "", "incomplete", 2},
		{"known HLS endlist", "", "finalizing", "HLS #EXT-X-ENDLIST", "done", 0},
		{"legacy platform confirmation", "", "finalizing", "Площадка подтвердила завершение эфира", "done", 0},
		{"ambiguous shutdown", "", "interrupted", "", "incomplete", 0},
		{"ambiguous finalize", "", "finalizing", "lost connection", "incomplete", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RecoveredEndState(tt.missing, tt.capture, tt.status, tt.reason); got != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestInferStemSupportsCurrentAndLegacyCaptureLayout(t *testing.T) {
	root := t.TempDir()
	cases := map[string]string{
		filepath.Join(root, ".jeyvo", "live-session", "part-0001.ts"): filepath.Join(root, "live-session"),
		filepath.Join(root, "broadcast - parts", "part-0001.ts"):      filepath.Join(root, "broadcast"),
		filepath.Join(root, "broadcast.mp4"):                          filepath.Join(root, "broadcast"),
	}
	for path, want := range cases {
		if got := InferStem(path); got != want {
			t.Errorf("InferStem(%q) = %q, want %q", path, got, want)
		}
	}
}

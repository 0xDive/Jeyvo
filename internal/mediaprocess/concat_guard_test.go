package mediaprocess

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergePartsRejectsInvalidRequestsWithoutTouchingSources(t *testing.T) {
	root := t.TempDir()
	sources := []string{filepath.Join(root, "source01.mp4"), filepath.Join(root, "source02.mp4")}
	for _, source := range sources {
		if err := os.WriteFile(source, []byte("original bytes must not change"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name, encoder, output, want string
		parts                       []string
	}{
		{"one source", "libx264", filepath.Join(root, "one.mp4"), "не меньше двух", sources[:1]},
		{"unknown encoder", "invalid", filepath.Join(root, "unknown.mp4"), "неподдерживаемый энкодер", sources},
		{"wrong container", "libx264", filepath.Join(root, "invalid.avi"), "должен быть .mp4", sources},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := MergePartsWithFFmpeg(context.Background(), tt.parts, tt.output, tt.encoder)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q, got %v", tt.want, err)
			}
			if _, err := os.Stat(tt.output); !os.IsNotExist(err) {
				t.Fatalf("invalid request created output: %v", err)
			}
			for _, path := range sources {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != "original bytes must not change" {
					t.Fatalf("source changed: %s: %q %v", path, got, err)
				}
			}
		})
	}
}

package mediaverify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyProbeFailureExplainsMissingInit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fragment.mp4")
	if !strings.Contains(copyProbeFailure(path), "отсутствует") {
		t.Fatal("missing source not distinguished")
	}
	if err := os.WriteFile(path, []byte("\x00\x00\x00\x08moof"), 0600); err != nil {
		t.Fatal(err)
	}
	if detail := copyProbeFailure(path); !strings.Contains(detail, "инициализации") || strings.Contains(detail, path) {
		t.Fatal(detail)
	}
}

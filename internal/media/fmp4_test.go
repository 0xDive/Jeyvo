package media

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJoinFragmentedMP4(t *testing.T) {
	src := filepath.Join("testdata", "fmp4_avc_aac.mp4")
	folder := t.TempDir()
	paths := []string{filepath.Join(folder, "chunk-01.mp4"), filepath.Join(folder, "chunk-02.mp4")}
	fixture, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range paths {
		if err := os.WriteFile(part, fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}
	dest := filepath.Join(folder, "stream.mp4")
	size, err := JoinFragmentedMP4(paths, dest)
	if err != nil {
		t.Fatal(err)
	}
	if size <= int64(len(fixture)) || size >= int64(2*len(fixture)) {
		t.Fatalf("unexpected merged size %d vs %d", size, len(fixture))
	}
	b, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(b, []byte("moov")) != 1 {
		t.Fatalf("expected exactly one moov, got %d", bytes.Count(b, []byte("moov")))
	}
	if info, err := inspectFMP4(dest); err != nil || info.fragments < 2 {
		t.Fatalf("invalid merged fmp4 %+v: %v", info, err)
	}
	if _, err := os.Stat(paths[0]); err != nil {
		t.Fatal("original part deleted", err)
	}
	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		data, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", dest).CombinedOutput()
		if err != nil {
			t.Fatalf("ffprobe can't read joined file: %v %s", err, data)
		}
		// Two 2-second clips should form roughly 4s of video, not just the first part.
		if !strings.HasPrefix(strings.TrimSpace(string(data)), "4.") {
			t.Fatalf("joined duration is not about 4s: %s", data)
		}
	}
}

func TestJoinFMP4RejectsIncompatibleOrBrokenParts(t *testing.T) {
	folder := t.TempDir()
	original, err := os.ReadFile("testdata/fmp4_avc_aac.mp4")
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(folder, "1.mp4")
	second := filepath.Join(folder, "2.mp4")
	out := filepath.Join(folder, "out.mp4")
	if err := os.WriteFile(first, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("garbage"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := JoinFragmentedMP4([]string{first, second}, out); err == nil {
		t.Fatal("accepted invalid fMP4")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("created incomplete output")
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatal("deleted source", err)
	}
}

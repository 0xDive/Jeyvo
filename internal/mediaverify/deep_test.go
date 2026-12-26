package mediaverify

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFullDecodeOfH264AAC(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	file := filepath.Join("..", "app", "testdata", "legacy_mp4.mp4")
	if err := VerifyDeep(context.Background(), file); err != nil {
		t.Fatal(err)
	}
}

func TestFullDecodeVariableFrameRate(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	path := filepath.Join(t.TempDir(), "variable.mp4")
	out, err := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=60:duration=3",
		"-vf", "select='lt(t,1)+gte(t,1)*not(mod(n,3))'", "-fps_mode", "vfr", "-c:v", "mpeg4", path).CombinedOutput()
	if err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	if err := VerifyDeep(context.Background(), path); err != nil {
		t.Fatal(err)
	}
}

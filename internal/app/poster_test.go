package app

import (
	"context"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestPosterSizesUseSeparateCaches(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	root := t.TempDir()
	src := filepath.Join(root, "preview.mp4")
	cmd := exec.Command(ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=1600x900:r=1:d=3", "-c:v", "mpeg4", src)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test video: %v: %s", err, output)
	}
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "poster", Status: "done", DurationSeconds: 3, Files: []Part{{Path: src}}}); err != nil {
		t.Fatal(err)
	}
	mgr := newManager(context.Background(), st, http.DefaultClient)
	server := httptest.NewServer(newHandler(st, mgr, http.DefaultClient, webui.Static()))
	defer server.Close()
	for _, tc := range []struct {
		query string
		width int
	}{
		{"", 320}, {"?size=cover", 640}, {"?size=wide", 1280},
		{"?size=other", 320}, {"?size=wide", 1280}, {"?size=cover", 640},
	} {
		response, err := server.Client().Get(server.URL + "/api/recordings/poster/poster" + tc.query)
		if err != nil {
			t.Fatal(err)
		}
		image, err := jpeg.DecodeConfig(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", tc.query, response.StatusCode)
		}
		if err != nil || image.Width != tc.width || image.Height != tc.width*9/16 {
			t.Fatalf("%s: decoded %dx%d, expected width %d: %v", tc.query, image.Width, image.Height, tc.width, err)
		}
	}
}

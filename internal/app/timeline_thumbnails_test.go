package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestThumbnailTimeBinsAndValidation(t *testing.T) {
	for _, tc := range []struct {
		seconds float64
		step    int64
	}{
		{0, 0}, {1, 10}, {3600, 30}, {7200, 60}, {43200, 360},
	} {
		if got := timelineThumbnailStep(tc.seconds); got != tc.step {
			t.Fatalf("duration %f: got %d want %d", tc.seconds, got, tc.step)
		}
	}
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "video.mp4")
	if err := os.WriteFile(src, []byte("not a video"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "known", Status: "done", DurationSeconds: 120, Files: []Part{{Path: src}}}); err != nil {
		t.Fatal(err)
	}
	mgr := newManager(context.Background(), st, http.DefaultClient)
	server := httptest.NewServer(newHandler(st, mgr, http.DefaultClient, webui.Static()))
	defer server.Close()
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/recordings/unknown/thumbnail?at=0", 404},
		{"/api/recordings/known/thumbnail?at=-1", 400},
		{"/api/recordings/known/thumbnail?at=1e7", 400},
		{"/api/recordings/known/thumbnail?at=9999999999999999999", 400},
		{"/api/recordings/known/thumbnail?at=121", 400},
		{"/api/recordings/known/thumbnail?at=1&path=/etc/passwd", 503},
	} {
		res, e := http.Get(server.URL + tc.path)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if tc.path == "/api/recordings/known/thumbnail?at=1&path=/etc/passwd" {
			// FFmpeg is optional in deployment; invalid local media cannot be a JPEG.
			if res.StatusCode != 503 {
				t.Fatalf("unsafe image accepted %d", res.StatusCode)
			}
		} else if res.StatusCode != tc.code {
			t.Fatalf("%s => %d expected %d", tc.path, res.StatusCode, tc.code)
		}
	}
}

func TestThumbnailProducesAndCachesLocalJPEG(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg unavailable")
	}
	root := t.TempDir()
	source := filepath.Join(root, "clip.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=240x136:r=2:d=4", "-c:v", "mpeg4", "-q:v", "5", "-y", source)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("test FFmpeg encoder unavailable: %v %s", err, output)
	}
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.addRecord(Record{ID: "thumb431", Status: "done", DurationSeconds: 4, Files: []Part{{Path: source, Bytes: info.Size()}}}); err != nil {
		t.Fatal(err)
	}
	mgr := newManager(context.Background(), st, http.DefaultClient)
	server := httptest.NewServer(newHandler(st, mgr, http.DefaultClient, webui.Static()))
	defer server.Close()
	url := server.URL + "/api/recordings/thumb431/thumbnail?at=1"
	var first []byte
	for i := 0; i < 2; i++ {
		c := http.Client{Timeout: 20 * time.Second}
		res, e := c.Get(url)
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(res.Body)
		res.Body.Close()
		if e != nil {
			t.Fatal(e)
		}
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "image/jpeg") || !bytes.HasPrefix(b, []byte{0xff, 0xd8}) {
			t.Fatalf("bad thumbnail %d, %s, %d bytes: %s", res.StatusCode, res.Header.Get("Content-Type"), len(b), string(b))
		}
		if i == 0 {
			first = b
		} else if !bytes.Equal(first, b) {
			t.Fatal("cached result differs")
		}
	}
	files := 0
	filepath.WalkDir(filepath.Join(root, "thumbnails"), func(_ string, entry os.DirEntry, _ error) error {
		if entry != nil && !entry.IsDir() {
			files++
		}
		return nil
	})
	if files != 1 {
		t.Fatalf("cache has %d files, expected exactly one", files)
	}
	// A repaired/replaced file should regenerate its preview instead of serving
	// stale frames even if the record ID and path remain the same.
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(source, future, future); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("changed media not regenerated: %d", res.StatusCode)
	}
	files = 0
	filepath.WalkDir(filepath.Join(root, "thumbnails"), func(_ string, entry os.DirEntry, _ error) error {
		if entry != nil && !entry.IsDir() {
			files++
		}
		return nil
	})
	if files != 1 {
		t.Fatalf("stale thumbnail generations leaked: %d", files)
	}
	if runtime.GOOS != "windows" {
		// Reject a registered symlink to a file outside the recording root.
		link := filepath.Join(root, "symlink.mp4")
		if err := os.Symlink(source, link); err == nil {
			if err := st.addRecord(Record{ID: "symlink431", Status: "done", DurationSeconds: 4, Files: []Part{{Path: link}}}); err != nil {
				t.Fatal(err)
			}
			res, err := http.Get(server.URL + "/api/recordings/symlink431/thumbnail?at=1")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 404 {
				t.Fatalf("symlink accepted: %d", res.StatusCode)
			}
		}
	}
}

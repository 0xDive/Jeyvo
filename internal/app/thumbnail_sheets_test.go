package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func TestThumbnailSheetTimeAndVersion(t *testing.T) {
	rec := Record{DurationSeconds: 10800, Files: []Part{{Duration: 900}}}
	if got := thumbnailSheetDuration(rec); got != 900 {
		t.Fatalf("used capture clock: %v", got)
	}
	rec.Verification.DurationSeconds = 300
	if got := thumbnailSheetDuration(rec); got != 300 {
		t.Fatalf("did not prefer actual MP4 duration: %v", got)
	}
}

func TestThumbnailSheetGeneratedAndReused(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg unavailable")
	}
	dir := t.TempDir()
	media := filepath.Join(dir, "short.mp4")
	makeVideo := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=192x108:r=12:d=4", "-c:v", "mpeg4", "-g", "12", "-y", media)
	if out, err := makeVideo.CombinedOutput(); err != nil {
		t.Skipf("Fixture unavailable: %v %s", err, out)
	}
	stat, _ := os.Stat(media)
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.addRecord(Record{ID: "atlas-test", Status: "done", DurationSeconds: 400, Files: []Part{{Path: media, Bytes: stat.Size(), Duration: 4}}}); err != nil {
		t.Fatal(err)
	}
	mgr := newManager(context.Background(), store, http.DefaultClient)
	server := httptest.NewServer(newHandler(store, mgr, http.DefaultClient, webui.Static()))
	defer server.Close()
	var response struct {
		Status   string `json:"status"`
		ImageURL string `json:"image_url"`
		Count    int    `json:"count"`
		Step     int    `json:"step_seconds"`
	}
	ready := false
	for i := 0; i < 35; i++ {
		resp, err := http.Get(server.URL + "/api/recordings/atlas-test/thumbnail-sheet")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status=%d body=%s", resp.StatusCode, body)
		}
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatal(err)
		}
		if response.Status == "ready" {
			ready = true
			break
		}
		if response.Status == "unavailable" {
			t.Fatalf("sheet failed: %s", body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatal("sprite sheet not generated")
	}
	if response.Step != 10 || response.Count != 1 {
		t.Fatalf("wrong playable duration: %#v", response)
	}
	image, err := http.Get(server.URL + response.ImageURL)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(image.Body)
	image.Body.Close()
	if image.StatusCode != 200 || !strings.HasPrefix(image.Header.Get("Content-Type"), "image/jpeg") || len(data) < 64 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatalf("bad atlas response %d bytes=%d", image.StatusCode, len(data))
	}
	statBefore, _ := os.Stat(filepath.Join(dir, "thumbnails"))
	if statBefore == nil {
		t.Fatal("cache was not created")
	}
	again, err := http.Get(server.URL + "/api/recordings/atlas-test/thumbnail-sheet")
	if err != nil {
		t.Fatal(err)
	}
	again.Body.Close()
	if again.StatusCode != 200 {
		t.Fatalf("cached sheet inaccessible: %d", again.StatusCode)
	}
	for _, url := range []string{server.URL + "/api/recordings/unknown/thumbnail-sheet", server.URL + "/api/recordings/unknown/thumbnail-sheet.jpg"} {
		res, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 404 {
			t.Fatalf("unknown record accepted: %d", res.StatusCode)
		}
	}
}

package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func TestNativeVODMuxProgressNeverClaimsComplete(t *testing.T) {
	half := nativeMuxProgress(50, 100, 5*time.Second, 3600)
	if half.Percent < 87.49 || half.Percent > 87.51 || half.ETASeconds < 4.9 || half.Mode != "copy" || half.Speed == "" {
		t.Fatalf("misleading mux progress: %+v", half)
	}
	for _, tc := range []struct {
		done     int64
		min, max float64
	}{{0, 80, 80}, {100, 95, 95}, {200, 95, 95}} {
		value := nativeMuxProgress(tc.done, 100, 3*time.Second, 3600)
		if value.Percent < tc.min || value.Percent > tc.max {
			t.Fatalf("bad percent %+v", value)
		}
	}
	if vodCheckpointInterval(64) != 1 || vodCheckpointInterval(65) != 8 {
		t.Fatal("invalid durable checkpoint batching")
	}
}

func TestNativeVODMuxRetryCleansOnlyItsTemporaryArtifact(t *testing.T) {
	folder := t.TempDir()
	dest := filepath.Join(folder, "video.building.mp4")
	for _, fragmented := range []bool{false, true} {
		suffix := ".remux.part"
		if fragmented {
			suffix = ".joining.part"
		}
		stale := dest + suffix
		if err := os.WriteFile(stale, []byte("incomplete output"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := removeStaleNativeMuxTemp(dest, fragmented); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(stale); !os.IsNotExist(err) {
			t.Fatalf("stale part persisted: %v", err)
		}
		if err := removeStaleNativeMuxTemp(dest, fragmented); err != nil {
			t.Fatal(err)
		}
	}
	original := filepath.Join(folder, "keep.ts")
	if err := os.WriteFile(original, []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := removeStaleNativeMuxTemp(dest, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal("source deleted")
	}
	// A symlink must never be followed or removed under the guise of cleanup.
	if err := os.Symlink(original, dest+".remux.part"); err == nil {
		if err := removeStaleNativeMuxTemp(dest, false); err == nil {
			t.Fatal("accepted symlink")
		}
	}
}

// For long archives Sync+checkpoint is batched, but a normal cancellation
// durably commits completed segments before closing the partial file.
func TestNativeVODBatchCheckpointResumesAfterCancelledFetch(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	client := &http.Client{Transport: nativeVODTestTransport(func(r *http.Request) (*http.Response, error) {
		counts[r.URL.Path]++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(fixture)), Header: make(http.Header)}, nil
	})}
	const total = 65
	p := Playlist{EndList: true}
	for i := 0; i < total; i++ {
		p.Segments = append(p.Segments, Segment{URL: fmt.Sprintf("https://cdn.example.com/%d.ts", i), Duration: 2})
	}
	root := t.TempDir()
	id := vodIdentity{Platform: "twitch", ID: "1234567890", URL: "https://www.twitch.tv/videos/1234567890"}
	job := jobs.Job{ID: "checkpoint65"}
	ctx, cancel := context.WithCancel(context.Background())
	_, _, err = nativeFetchHLS(ctx, client, job, id, "best", "https://cdn.example.com/playlist.m3u8", p, root, 0, func(progress Progress) {
		if progress.Stage == "Сегменты 10/65" {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("cancel not applied")
	}
	saved, err := nativeCheckpointRead(filepath.Join(root, ".jeyvo-vod-"+job.ID+".ts.partial.checkpoint.json"))
	if err != nil || saved.Count != 10 {
		t.Fatalf("cancel did not commit complete segments: %+v %v", saved, err)
	}
	stage, _, err := nativeFetchHLS(context.Background(), client, job, id, "best", "https://cdn.example.com/playlist.m3u8", p, root, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(stage)
	if err != nil || st.Size() != int64(len(fixture)*total) {
		t.Fatalf("lost/duplicate segments: %v", err)
	}
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("/%d.ts", i)
		if counts[name] != 1 {
			t.Fatalf("segment %s fetched %d times", name, counts[name])
		}
	}
}

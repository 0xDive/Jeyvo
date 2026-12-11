package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

type vod461RoundTripFunc func(*http.Request) (*http.Response, error)

func (fn vod461RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestVODInitTokenRotationUsesSameCheckpointAndSingleFile(t *testing.T) {
	srcDir := "testdata/fmp4build"
	init, err := os.ReadFile(filepath.Join(srcDir, "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(filepath.Join(srcDir, "000.m4s"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(srcDir, "001.m4s"))
	if err != nil {
		t.Fatal(err)
	}
	origin := "https://video.example.org"
	client := &http.Client{Transport: vod461RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		data := init
		if strings.Contains(req.URL.Path, "000.m4s") {
			data = first
		}
		if strings.Contains(req.URL.Path, "001.m4s") {
			data = second
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), Request: req}, nil
	})}
	play := Playlist{Segments: []Segment{
		{URL: origin + "/000.m4s", Sequence: 10, Duration: 1, Map: &MapInfo{URI: origin + "/init.mp4?token=1"}},
		{URL: origin + "/001.m4s", Sequence: 11, Duration: 1, Map: &MapInfo{URI: origin + "/init.mp4?token=2"}},
	}}
	folder := t.TempDir()
	stage, _, err := nativeFetchHLS(context.Background(), client, jobs.Job{ID: "init-renewal-461"}, vodIdentity{Platform: "twitch", ID: "123", URL: "https://www.twitch.tv/user"}, "best", origin+"/playlist.m3u8", play, folder, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(stage)
	if err != nil {
		t.Fatal(err)
	}
	expected := append(append(append([]byte(nil), init...), first...), second...)
	if !bytes.Equal(saved, expected) {
		t.Fatalf("VOD source should contain one init only: got %d expected %d", len(saved), len(expected))
	}
	checkpoint, err := nativeCheckpointRead(stage + ".checkpoint.json")
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.Count != 2 || checkpoint.MapHash == "" || !strings.Contains(checkpoint.Map, "token=2") {
		t.Fatalf("wrong persisted checkpoint %+v", checkpoint)
	}
	// Reopened VOD still reads the same committed bytes without touching them.
	stage2, _, err := nativeFetchHLS(context.Background(), client, jobs.Job{ID: "init-renewal-461"}, vodIdentity{Platform: "twitch", ID: "123", URL: "https://www.twitch.tv/user"}, "best", origin+"/playlist.m3u8", play, folder, 0, nil)
	if err != nil || stage2 != stage {
		t.Fatalf("resumption path %q->%q: %v", stage, stage2, err)
	}
	after, err := os.ReadFile(stage2)
	if err != nil || !bytes.Equal(after, expected) {
		t.Fatal("resumption changed the source bytes")
	}
}

func TestVODInitActualChangeRejectsWithoutDeletingSource(t *testing.T) {
	origin := "https://video.example.org"
	init, err := os.ReadFile("testdata/fmp4build/init.mp4")
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile("testdata/fmp4build/000.m4s")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: vod461RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		data := init
		if strings.HasSuffix(req.URL.Path, ".m4s") {
			data = first
		}
		if req.URL.Query().Get("token") == "2" {
			data = append([]byte(nil), init...)
			data[len(data)-1] ^= 1
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), Request: req}, nil
	})}
	play := Playlist{Segments: []Segment{
		{URL: origin + "/000.m4s", Sequence: 1, Duration: 1, Map: &MapInfo{URI: origin + "/init.mp4?token=1"}},
		{URL: origin + "/001.m4s", Sequence: 2, Duration: 1, Map: &MapInfo{URI: origin + "/init.mp4?token=2"}},
	}}
	folder := t.TempDir()
	_, _, err = nativeFetchHLS(context.Background(), client, jobs.Job{ID: "init-changed-461"}, vodIdentity{Platform: "twitch", ID: "456", URL: "https://www.twitch.tv/user"}, "best", origin+"/playlist.m3u8", play, folder, 0, nil)
	if err == nil || !strings.Contains(err.Error(), "init") {
		t.Fatalf("expected init mismatch error: %v", err)
	}
	file := filepath.Join(folder, ".jeyvo-vod-init-changed-461.mp4.partial")
	data, readErr := os.ReadFile(file)
	if readErr != nil || !bytes.Equal(data, append(append([]byte(nil), init...), first...)) {
		t.Fatal("rejected VOD must preserve its original first fragment")
	}
}

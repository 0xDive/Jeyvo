package app

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

type nativeVODTestTransport func(*http.Request) (*http.Response, error)

func (f nativeVODTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func testVODResponse(status int, s string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(s)), Header: make(http.Header)}
}
func TestNativeVODRejectsUntrustedURLs(t *testing.T) {
	for _, item := range []string{"http://twitch.tv/videos/123456", "https://127.0.0.1/videos/123456", "https://twitch.tv.evil.com/videos/123456", "https://www.twitch.tv/videos/123456@evil.com", "https://kick.com/abc/videos/abc", "https://twitch.tv/videos/123456#hash"} {
		if _, err := parseVODURL(item); err == nil {
			t.Errorf("accepted %q", item)
		}
	}
	for _, item := range []string{"https://localhost/play.m3u8", "https://192.168.0.1/a.ts", "http://cdn.example.org/segment.ts", "https://host.local/segment.ts", "https://cdn.example.org:2345/stream.m3u8"} {
		if err := validateNativeMediaURL(item); err == nil {
			t.Errorf("unsafe media accepted: %s", item)
		}
	}
	for _, item := range []string{"https://www.twitch.tv/videos/1234567890", "https://kick.com/streamer/videos/9bb59dcc-638d-41a4-8ee3-f8e5363a4cda"} {
		if _, err := parseVODURL(item); err != nil {
			t.Error(err)
		}
	}
	legacy, _, err := validateVODRequest(vodImportRequest{URL: "https://kick.com/foo/videos/9bb59dcc-638d-41a4-8ee3-f8e5363a4cda", Video: true, Chat: true})
	if err != nil || legacy.Chat {
		t.Fatalf("older video+chat job should become video-only: %+v %v", legacy, err)
	}
	if _, _, err = validateVODRequest(vodImportRequest{URL: "https://www.twitch.tv/videos/1234567890", Chat: true}); err == nil {
		t.Fatal("chat-only VOD request must be rejected")
	}
}
func TestNativeVODQualityNeverUpscales(t *testing.T) {
	vars := []Variant{{URL: "high", Height: 1080, Codecs: "avc1.640"}, {URL: "low", Height: 480, Codecs: "avc1.42"}, {URL: "modern", Height: 1440, Codecs: "av01"}}
	for quality, want := range map[string]string{"best": "high", "720": "low", "480": "low"} {
		got, err := chooseNativeVODVariant(vars, quality)
		if err != nil || got.URL != want {
			t.Fatalf("%s => %+v, %v", quality, got, err)
		}
	}
}
func TestNativeTwitchVODEndToEndWithoutExternalDownloaders(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	calls := []string{}
	transport := nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.Host+req.URL.Path)
		switch req.URL.Host {
		case "gql.twitch.tv":
			b, _ := io.ReadAll(req.Body)
			if bytes.Contains(b, []byte("videoPlaybackAccessToken")) {
				return testVODResponse(200, `{"data":{"videoPlaybackAccessToken":{"value":"abc","signature":"sig"}}}`), nil
			}
			return testVODResponse(200, `{"data":{"video":{"title":"Test archive","createdAt":"2026-10-20T08:00:00Z","owner":{"login":"teststreamer","displayName":"TestStreamer"}}}}`), nil
		case "usher.ttvnw.net":
			return testVODResponse(200, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:2.0,\nhttps://cdn.example.com/seg.ts\n#EXT-X-ENDLIST\n"), nil
		case "cdn.example.com":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(fixture)), Header: make(http.Header)}, nil
		}
		return testVODResponse(404, "not found"), nil
	})
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second}
	dir := t.TempDir()
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	manager := newManager(context.Background(), store, client)
	request := vodImportRequest{URL: "https://www.twitch.tv/videos/1234567890", Video: true, Root: filepath.Join(dir, "videos"), Quality: "best"}
	rec, err := manager.nativeImportVODVideo(context.Background(), jobs.Job{ID: "jobnative", RecordID: "vod_jobnative"}, request, vodIdentity{Platform: "twitch", ID: "1234567890", URL: request.URL})
	if err != nil {
		t.Fatalf("native Twitch VOD: %v; calls=%v", err, calls)
	}
	if rec.Title != "Test archive" || len(rec.Files) != 1 || rec.Verification.Status == "failed" || !strings.HasSuffix(rec.Files[0].Path, ".mp4") {
		t.Fatalf("record=%+v", rec)
	}
	if _, err = os.Stat(rec.Files[0].Path); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(rec.SourceFiles[0].Path); err != nil {
		t.Fatalf("original transport stream missing: %v", err)
	}
	if len(store.read().Recordings) != 1 {
		t.Fatal("import not in library")
	}
}

func TestNativeVODWorksWithNoFFmpeg(t *testing.T) {
	t.Setenv("JEYVO_FFMPEG", filepath.Join(t.TempDir(), "missing-ffmpeg"))
	fixture, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "gql.twitch.tv":
			return testVODResponse(200, `{"data":{"videoPlaybackAccessToken":{"value":"token","signature":"sig"}}}`), nil
		case "usher.ttvnw.net":
			return testVODResponse(200, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2.0,\nhttps://cdn.example.org/0.ts\n#EXT-X-ENDLIST\n"), nil
		case "cdn.example.org":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(fixture)), Header: make(http.Header)}, nil
		}
		return testVODResponse(404, "not found"), nil
	})}
	root := t.TempDir()
	store, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), store, client)
	request := vodImportRequest{URL: "https://www.twitch.tv/videos/1234567890", Quality: "best", Video: true, Root: filepath.Join(root, "videos")}
	rec, err := m.nativeImportVODVideo(context.Background(), jobs.Job{ID: "noffmpeg", RecordID: "vod_noffmpeg"}, request, vodIdentity{Platform: "twitch", ID: "1234567890", URL: request.URL})
	if err != nil {
		t.Fatalf("native import depends on FFmpeg: %v", err)
	}
	if rec.Verification.Status != "basic" {
		t.Fatalf("unverified result is incorrectly marked %s: %+v", rec.Verification.Status, rec.Verification)
	}
}

// Cancel after one durably checkpointed segment and ensure retry never downloads
// that segment again or duplicates its bytes.
func TestNativeVODResumesFromCheckpoint(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		count[req.URL.Path]++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(fixture)), Header: make(http.Header)}, nil
	})}
	url0 := "https://cdn.example.org/0.ts"
	url1 := "https://cdn.example.org/1.ts"
	p := Playlist{EndList: true, Segments: []Segment{{URL: url0, Duration: 2}, {URL: url1, Duration: 2}}}
	folder := t.TempDir()
	id := vodIdentity{Platform: "twitch", ID: "1234567890", URL: "https://www.twitch.tv/videos/1234567890"}
	job := jobs.Job{ID: "resume123"}
	ctx, cancel := context.WithCancel(context.Background())
	_, _, err = nativeFetchHLS(ctx, client, job, id, "best", "https://cdn.example.org/index.m3u8", p, folder, 0, func(progress Progress) {
		if strings.Contains(progress.Stage, "1/2") {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("expected cancellation")
	}
	if count["/0.ts"] != 1 || count["/1.ts"] != 0 {
		t.Fatalf("cancel was not respected at segment boundary: %v", count)
	}
	path, _, err := nativeFetchHLS(context.Background(), client, job, id, "best", "https://cdn.example.org/index.m3u8", p, folder, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if count["/0.ts"] != 1 || count["/1.ts"] != 1 {
		t.Fatalf("redownloaded a checkpointed segment: %v", count)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, append(append([]byte{}, fixture...), fixture...)) {
		t.Fatalf("unexpected media length after resume: %d", len(got))
	}
}

func TestNativeVODBlocksPrivateCDNAddresses(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "::1", "10.0.2.3", "192.168.11.1", "172.16.0.12", "100.64.0.1", "169.254.169.254", "fd00::1"} {
		if nativePublicIP(net.ParseIP(raw)) {
			t.Errorf("private IP permitted: %s", raw)
		}
	}
	for _, raw := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !nativePublicIP(net.ParseIP(raw)) {
			t.Errorf("public IP rejected: %s", raw)
		}
	}
	client := nativeVODClient(&http.Client{})
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.Proxy != nil || transport.DialContext == nil {
		t.Fatal("native transport is not hardened")
	}
}

// A process may crash just after the final MP4 is renamed but before the
// library record is persisted. On retry, adopt the same bytes, never replace.
func TestNativeVODRetryAdoptsPreviouslyPublishedMP4(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "media", "testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "gql.twitch.tv":
			return testVODResponse(200, `{"data":{"videoPlaybackAccessToken":{"value":"abc","signature":"sig"}}}`), nil
		case "usher.ttvnw.net":
			return testVODResponse(200, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2.0,\nhttps://cdn.example.org/0.ts\n#EXT-X-ENDLIST\n"), nil
		case "cdn.example.org":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(fixture)), Header: make(http.Header)}, nil
		}
		return testVODResponse(404, "not found"), nil
	})}
	root := t.TempDir()
	folder := filepath.Join(root, "downloads")
	request := vodImportRequest{URL: "https://www.twitch.tv/videos/1234567890", Video: true, Quality: "best", Root: folder}
	identity := vodIdentity{Platform: "twitch", ID: "1234567890", URL: request.URL}
	job := jobs.Job{ID: "crashretry", RecordID: "vod_crashretry"}
	st1, err := newStore(filepath.Join(root, "data-1"))
	if err != nil {
		t.Fatal(err)
	}
	m1 := newManager(context.Background(), st1, client)
	first, err := m1.nativeImportVODVideo(context.Background(), job, request, identity)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(first.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	st2, err := newStore(filepath.Join(root, "data-2"))
	if err != nil {
		t.Fatal(err)
	}
	m2 := newManager(context.Background(), st2, client)
	second, err := m2.nativeImportVODVideo(context.Background(), job, request, identity)
	if err != nil {
		t.Fatalf("resume from published MP4: %v", err)
	}
	after, err := os.ReadFile(second.Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("published MP4 changed on resume")
	}
	if len(st2.read().Recordings) != 1 {
		t.Fatal("record not adopted into library")
	}
}

func TestNativeKickVODSourceUsesInternalClient(t *testing.T) {
	id := vodIdentity{Platform: "kick", ID: "9bb59dcc-638d-41a4-8ee3-f8e5363a4cda", Channel: "streamer", URL: "https://kick.com/streamer/videos/9bb59dcc-638d-41a4-8ee3-f8e5363a4cda"}
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "kick.com" || req.URL.Path != "/api/v1/video/"+id.ID {
			t.Errorf("unexpected direct Kick request: %s", req.URL.String())
		}
		return testVODResponse(200, `{"source":"https://cdn.kick.example.org/master.m3u8","livestream":{"session_title":"Recorded stream"},"channel":{"slug":"streamer"}}`), nil
	})}
	got, err := nativeKickVODSource(context.Background(), client, id)
	if err != nil || got.Playlist != "https://cdn.kick.example.org/master.m3u8" || got.Title != "Recorded stream" || got.Channel != "streamer" {
		t.Fatalf("Kick VOD metadata: %+v, %v", got, err)
	}
}

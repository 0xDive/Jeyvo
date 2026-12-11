package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Twitch places EXT-X-DATERANGE *after* the related media segment entries in
// some live playlists. Check timestamp extrapolation and the EXTINF fallback.
func TestTwitchAdClassification(t *testing.T) {
	manifest := `#EXTM3U
#EXT-X-MEDIA-SEQUENCE:910
#EXT-X-PROGRAM-DATE-TIME:2026-10-13T10:00:00.000Z
#EXTINF:2.0,live
live0.ts
#EXTINF:2.0,Amazon advertisement
ad1.ts
#EXTINF:2.0,live
ad2.ts
#EXTINF:2.0,live
live3.ts
#EXT-X-DATERANGE:ID="stitched-ad-123",CLASS="twitch-stitched-ad",START-DATE="2026-10-13T10:00:02Z",DURATION=4,X-TRACKING="a,b"
#EXT-X-ENDLIST
`
	p, err := parsePlaylist([]byte(manifest), "https://cdn.example/live.m3u8")
	if err != nil || len(p.Segments) != 4 {
		t.Fatalf("playlist: %+v: %v", p, err)
	}
	for i, want := range []bool{false, true, true, false} {
		if p.Segments[i].TwitchAd != want {
			t.Errorf("segment %d ad = %t, want %t", i, p.Segments[i].TwitchAd, want)
		}
		if p.Segments[i].ProgramDate.IsZero() {
			t.Errorf("segment %d lost PDT", i)
		}
	}
	// A normal daterange (eg metadata for a chapter) is not an ad.
	normal := strings.Replace(manifest, `CLASS="twitch-stitched-ad"`, `CLASS="chapter"`, 1)
	normal = strings.Replace(normal, `ID="stitched-ad-123"`, `ID="chapter-123"`, 1)
	normal = strings.Replace(normal, `Amazon advertisement`, `live`, 1)
	p, err = parsePlaylist([]byte(normal), "https://cdn.example/live.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	for _, seg := range p.Segments {
		if seg.TwitchAd {
			t.Fatalf("false-positive advertisement: %+v", seg)
		}
	}
	// End date is valid when duration is missing; program-date-time can have offsets.
	playlistEndDate := `#EXTM3U
#EXT-X-MEDIA-SEQUENCE:3
#EXT-X-PROGRAM-DATE-TIME:2026-10-13T13:00:00+03:00
#EXTINF:2,
a.ts
#EXTINF:2,
b.ts
#EXT-X-DATERANGE:CLASS="twitch-stitched-ad",START-DATE="2026-10-13T10:00:00Z",END-DATE="2026-10-13T10:00:02Z"
`
	p, err = parsePlaylist([]byte(playlistEndDate), "https://cdn.example/live.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Segments[0].TwitchAd || p.Segments[1].TwitchAd {
		t.Fatalf("incorrect end-date boundary: %+v", p.Segments)
	}
}

// End-to-end simulated Twitch playlist: at first there are only preroll ads,
// then real stream video, then midroll ads, then more real video. Neither ad
// payload is ever downloaded, no empty file is created during the preroll,
// and the gap between content sections causes two separate finished files.
func TestTwitchPrerollAndMidrollAreNotRecorded(t *testing.T) {
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var manifestHits, adDownloads, liveDownloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			if strings.HasPrefix(r.URL.Path, "/ad") {
				adDownloads.Add(1)
			} else {
				liveDownloads.Add(1)
			}
			_, _ = w.Write(fixture)
			return
		}
		if r.URL.Path != "/media.m3u8" {
			http.NotFound(w, r)
			return
		}
		index := int(manifestHits.Add(1))
		// Initial playlist fetch: 2 ads; subsequent fetches reveal real data.
		names := []string{"ad0", "ad1", "live2", "live3", "ad4", "ad5", "live6", "live7"}
		length := 2
		switch {
		case index >= 5:
			length = 8
		case index == 4:
			length = 6
		case index == 3:
			length = 4
		case index == 2:
			length = 3
		}
		var b strings.Builder
		b.WriteString("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:100\n#EXT-X-TARGETDURATION:1\n#EXT-X-PROGRAM-DATE-TIME:2026-10-13T10:00:00Z\n")
		for _, name := range names[:length] {
			b.WriteString("#EXTINF:2,live\n/" + name + ".ts\n")
		}
		// Ad metadata appears *after* the segments, like real Twitch HLS.
		b.WriteString("#EXT-X-DATERANGE:ID=\"stitched-ad-first\",CLASS=\"twitch-stitched-ad\",START-DATE=\"2026-10-13T10:00:00Z\",DURATION=4\n")
		if length >= 6 {
			b.WriteString("#EXT-X-DATERANGE:ID=\"stitched-ad-second\",CLASS=\"twitch-stitched-ad\",START-DATE=\"2026-10-13T10:00:08Z\",DURATION=4\n")
		}
		if length == 8 {
			b.WriteString("#EXT-X-ENDLIST\n")
		}
		_, _ = fmt.Fprint(w, b.String())
	}))
	defer srv.Close()
	settings := defaultSettings(t.TempDir())
	settings.RecordingsDir = t.TempDir()
	ch := Channel{ID: "twitch", URL: "https://www.twitch.tv/streamer", Quality: "best", Name: "streamer"}
	info := StreamInfo{Live: true, Author: "streamer", Title: "Test", MediaURL: srv.URL + "/media.m3u8"}
	stem, err := makeRecordStem(settings, ch, info, time.Now(), newID())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[uint64]bool{}
	var firstPart Part
	var skipped []uint64
	wroteBeforeAdEnded := false
	onProgress := func(p Part) {
		if len(skipped) >= 2 && p.Bytes > 0 && manifestHits.Load() < 2 {
			wroteBeforeAdEnded = true
		}
	}
	onAd := func(seg Segment) {
		skipped = append(skipped, seg.Sequence)
		if manifestHits.Load() == 1 {
			paths, _ := filepath.Glob(stem + "__part*")
			if len(paths) > 0 {
				t.Errorf("preroll created a recording prematurely: %v", paths)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
	defer cancel()
	res, err := capturePart(ctx, srv.Client(), info, ch, settings, stem, 1, seen, onProgress, onAd)
	if err != errDiscontinuity {
		t.Fatalf("expected split after midroll, got %v, %+v", err, res)
	}
	firstPart = res.Part
	if firstPart.Duration != 4 || firstPart.Bytes != int64(2*len(fixture)) {
		t.Fatalf("part 1: %+v", firstPart)
	}
	res2, err := capturePart(ctx, srv.Client(), info, ch, settings, stem, 2, seen, onProgress, onAd)
	if err != nil || !res2.Ended {
		t.Fatalf("part 2: %+v error %v", res2, err)
	}
	if res2.Part.Duration != 4 || res2.Part.Bytes != int64(2*len(fixture)) {
		t.Fatalf("part 2: %+v", res2.Part)
	}
	if len(skipped) != 4 || adDownloads.Load() != 0 || liveDownloads.Load() != 4 || wroteBeforeAdEnded {
		t.Fatalf("filter failed; skipped=%v ad fetches=%d live fetches=%d premature=%t", skipped, adDownloads.Load(), liveDownloads.Load(), wroteBeforeAdEnded)
	}
	for _, part := range []Part{firstPart, res2.Part} {
		data, e := os.ReadFile(part.Path)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(data, append(append([]byte{}, fixture...), fixture...)) {
			t.Fatalf("recording contains other bytes: %s", part.Path)
		}
	}
}

func TestTwitchSkipAdsSettingsMigration(t *testing.T) {
	dir := t.TempDir()
	store, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !store.read().Settings.TwitchSkipAds {
		t.Fatal("default Twitch ad filtering must be on")
	}
	if _, err = store.patchSettings(map[string]json.RawMessage{"twitch_skip_ads": json.RawMessage("false")}); err != nil {
		t.Fatal(err)
	}
	store, err = newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if store.read().Settings.TwitchSkipAds {
		t.Fatal("explicit off was not persisted")
	}
	// Simulate state.json from Jeyvo v3.0.
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte(`"twitch_skip_ads": false,`), []byte(``))
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	store, err = newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !store.read().Settings.TwitchSkipAds {
		t.Fatal("old config wasn't migrated to enabled")
	}
}

// Twitch's enhanced-broadcasting feeds may use fMP4 rather than MPEG-TS.
// Ad filtering must happen *before* fetching .m4s, preserving the init map.
func TestTwitchFMP4PrerollDoesNotReachDisk(t *testing.T) {
	base := "testdata/fmp4build"
	init, err := os.ReadFile(filepath.Join(base, "init.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(filepath.Join(base, "000.m4s"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(base, "001.m4s"))
	if err != nil {
		t.Fatal(err)
	}
	var visits, fetchedAds atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/playlist.m3u8":
			index := visits.Add(1)
			manifest := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-MEDIA-SEQUENCE:50\n#EXT-X-TARGETDURATION:1\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXT-X-PROGRAM-DATE-TIME:2026-10-13T10:00:00Z\n#EXTINF:1,ad\n/ad0.m4s\n#EXTINF:1,ad\n/ad1.m4s\n"
			if index >= 2 {
				manifest += "#EXTINF:1,live\n/000.m4s\n"
			}
			if index >= 3 {
				manifest += "#EXTINF:1,live\n/001.m4s\n#EXT-X-ENDLIST\n"
			}
			manifest += "#EXT-X-DATERANGE:ID=\"stitched-ad-preroll\",CLASS=\"twitch-stitched-ad\",START-DATE=\"2026-10-13T10:00:00Z\",DURATION=2\n"
			fmt.Fprint(w, manifest)
		case "/ad0.m4s", "/ad1.m4s":
			fetchedAds.Add(1)
			_, _ = w.Write(first)
		case "/init.mp4":
			_, _ = w.Write(init)
		case "/000.m4s":
			_, _ = w.Write(first)
		case "/001.m4s":
			_, _ = w.Write(second)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := defaultSettings(t.TempDir())
	ch := Channel{ID: "1", URL: "https://www.twitch.tv/streamer", Name: "streamer", Quality: "best"}
	info := StreamInfo{Live: true, MediaURL: srv.URL + "/playlist.m3u8"}
	stem := filepath.Join(t.TempDir(), "fmp4_adfilter")
	adCount := 0
	onAd := func(Segment) { adCount++ }
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	res, err := capturePart(ctx, srv.Client(), info, ch, settings, stem, 1, map[uint64]bool{}, func(Part) {}, onAd)
	if err != nil || !res.Ended {
		t.Fatalf("fmp4 recording: %+v: %v", res, err)
	}
	if adCount != 2 || fetchedAds.Load() != 0 || res.Part.Duration != 2 {
		t.Fatalf("filtered=%d downloads=%d part=%+v", adCount, fetchedAds.Load(), res.Part)
	}
	saved, err := os.ReadFile(res.Part.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append(append([]byte{}, init...), first...), second...)
	if !bytes.Equal(saved, want) || filepath.Ext(res.Part.Path) != ".mp4" {
		t.Fatal("fMP4 bytes differ from original non-ad media or container wrong")
	}
}

func TestTwitchAdFilteringCanBeExplicitlyDisabled(t *testing.T) {
	fixture, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	var downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".ts") {
			downloads.Add(1)
			_, _ = w.Write(fixture)
			return
		}
		fmt.Fprint(w, `#EXTM3U
#EXT-X-MEDIA-SEQUENCE:10
#EXT-X-TARGETDURATION:1
#EXT-X-PROGRAM-DATE-TIME:2026-10-13T10:00:00Z
#EXTINF:2,ad
/ad0.ts
#EXTINF:2,ad
/ad1.ts
#EXTINF:2,live
/live.ts
#EXT-X-DATERANGE:CLASS="twitch-stitched-ad",START-DATE="2026-10-13T10:00:00Z",DURATION=4
#EXT-X-ENDLIST
`)
	}))
	defer srv.Close()
	s := defaultSettings(t.TempDir())
	s.TwitchSkipAds = false
	res, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL}, Channel{URL: "https://www.twitch.tv/example"}, s, filepath.Join(t.TempDir(), "no_skip"), 1, map[uint64]bool{}, func(Part) {}, nil)
	if err != nil || !res.Ended || downloads.Load() != 3 || res.Segments != 3 {
		t.Fatalf("off should record all: %+v %v downloads=%d", res, err, downloads.Load())
	}
}

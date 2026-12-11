package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveMediaWithSeparateAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			_, _ = w.Write([]byte(`#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aac",NAME="Main",DEFAULT=YES,URI="audio.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=3000000,RESOLUTION=1920x1080,CODECS="avc1.4d402a",AUDIO="aac"
video.m3u8
`))
		case "/video.m3u8", "/audio.m3u8":
			_, _ = w.Write([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\na.ts\n#EXT-X-ENDLIST\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tracks, err := resolveMediaTracks(context.Background(), srv.Client(), srv.URL+"/master.m3u8", "best", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(tracks.VideoURL, "/video.m3u8") || !strings.HasSuffix(tracks.AudioURL, "/audio.m3u8") {
		t.Fatalf("missing separated tracks: %+v", tracks)
	}
}

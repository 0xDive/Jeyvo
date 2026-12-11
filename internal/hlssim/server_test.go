package hlssim

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeterministicAdSequence(t *testing.T) {
	sim := &Server{Mode: Ads, Segment: []byte{0x47}}
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	for i := 0; i < 5; i++ {
		res, err := http.Get(srv.URL + "/live.m3u8")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if i == 4 && (!strings.Contains(string(raw), "twitch-stitched-ad") || !strings.Contains(string(raw), "EXT-X-ENDLIST")) {
			t.Fatalf("bad final manifest %s", raw)
		}
	}
	if sim.Polls() != 5 {
		t.Fatal("non deterministic polls")
	}
}
func TestTransientFailure(t *testing.T) {
	sim := &Server{Mode: Reconnect, Segment: []byte{0x47}}
	srv := httptest.NewServer(sim.Handler())
	defer srv.Close()
	for i, want := range []int{200, 503, 200} {
		resp, err := http.Get(srv.URL + "/live.m3u8")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("poll %d code %d", i, resp.StatusCode)
		}
	}
}

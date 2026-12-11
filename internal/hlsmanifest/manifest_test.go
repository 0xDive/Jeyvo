package hlsmanifest

import (
	"strings"
	"testing"
	"time"
)

func TestParseMasterPrefersAVCWithAudioRendition(t *testing.T) {
	master := `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio-main",URI="audio/index.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=5000000,RESOLUTION=1920x1080,CODECS="hvc1.1.6.L120,mp4a.40.2"
hevc/index.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=3000000,RESOLUTION=1280x720,CODECS="avc1.4D401F,mp4a.40.2",AUDIO="audio-main"
avc/index.m3u8
`
	p, err := Parse([]byte(master), "https://example.org/live/master.m3u8")
	if err != nil || !p.Master || len(p.Variants) != 2 {
		t.Fatalf("parse master: %+v, %v", p, err)
	}
	selected, err := ChooseVariant(p.Variants, "best")
	if err != nil || selected.Height != 720 || selected.URL != "https://example.org/live/avc/index.m3u8" {
		t.Fatalf("AVC variant: %+v, %v", selected, err)
	}
	if p.AudioGroups[selected.AudioGroup] != "https://example.org/live/audio/index.m3u8" {
		t.Fatalf("audio rendition: %+v", p.AudioGroups)
	}
}

func TestParseMediaSequencesRangesAndAds(t *testing.T) {
	manifest := `#EXTM3U
#EXT-X-TARGETDURATION:2
#EXT-X-MEDIA-SEQUENCE:60
#EXT-X-MAP:URI="init.mp4"
#EXT-X-PROGRAM-DATE-TIME:2026-11-09T10:00:00Z
#EXTINF:2,
#EXT-X-BYTERANGE:10@50
file.mp4
#EXTINF:2,
#EXT-X-BYTERANGE:10
file.mp4
#EXT-X-DATERANGE:ID="stitched-ad-1",CLASS="twitch-stitched-ad",START-DATE="2026-11-09T10:00:02Z",DURATION=2
#EXT-X-ENDLIST
`
	p, err := Parse([]byte(manifest), "https://cdn.example/live.m3u8")
	if err != nil || !p.EndList || p.TargetDuration != 2*time.Second || len(p.Segments) != 2 {
		t.Fatalf("media parse: %+v, %v", p, err)
	}
	if p.Segments[0].Range.Offset != 50 || p.Segments[1].Range.Offset != 60 || p.Segments[1].Sequence != 61 {
		t.Fatalf("range/sequence lost: %+v", p.Segments)
	}
	if p.Segments[0].TwitchAd || !p.Segments[1].TwitchAd {
		t.Fatalf("Twitch ad must be classified after the entire playlist: %+v", p.Segments)
	}
}

func TestRejectImplicitByteRangeForDifferentResource(t *testing.T) {
	raw := "#EXTM3U\n#EXTINF:1,\n#EXT-X-BYTERANGE:4@10\na.ts\n#EXTINF:1,\n#EXT-X-BYTERANGE:4\nb.ts\n"
	_, err := Parse([]byte(raw), "https://example.org/live.m3u8")
	if err == nil || !strings.Contains(err.Error(), "EXT-X-BYTERANGE") {
		t.Fatalf("invalid implicit byte range accepted: %v", err)
	}
}

func TestRejectUnsupportedOrInvalidPlaylist(t *testing.T) {
	for _, raw := range []string{"not-a-playlist", "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\n", "#EXTM3U\n#EXT-X-SKIP:SKIPPED-SEGMENTS=not-a-number\n"} {
		if _, err := Parse([]byte(raw), "https://example.org/live.m3u8"); err == nil {
			t.Errorf("accepted invalid playlist %q", raw)
		}
	}
}

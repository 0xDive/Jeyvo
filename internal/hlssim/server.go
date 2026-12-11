// Package hlssim supplies deterministic Twitch-like live HLS for regression
// tests. It never connects to Twitch or records real users.
package hlssim

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

type Mode string

const (
	Clean     Mode = "clean"
	Ads       Mode = "ads"
	Drop      Mode = "gap"
	Reconnect Mode = "reconnect"
	Profiles  Mode = "profiles"
)

type Server struct {
	Mode       Mode
	Segment    []byte
	Alternate  []byte
	mu         sync.Mutex
	polls      int
	downloaded []int
}

func (s *Server) Polls() int { s.mu.Lock(); defer s.mu.Unlock(); return s.polls }
func (s *Server) Downloaded() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.downloaded...)
}
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/live.m3u8" {
			s.mu.Lock()
			s.polls++
			poll := s.polls
			s.mu.Unlock()
			if s.Mode == Reconnect && poll == 2 {
				http.Error(w, "synthetic CDN timeout", http.StatusServiceUnavailable)
				return
			}
			// An early playlist contains two segments. Every poll exposes more,
			// eventually the stream ends. This tests startup, midroll and reconnect.
			upto := poll + 1
			if upto > 6 {
				upto = 6
			}
			start := 100
			if s.Mode == Drop && poll > 1 {
				start = 103
			}
			var b strings.Builder
			fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-PROGRAM-DATE-TIME:2026-10-14T10:00:00Z\n", start)
			for i := start; i < 100+upto; i++ {
				if s.Mode == Profiles && i == 103 {
					b.WriteString("#EXT-X-DISCONTINUITY\n")
				}
				fmt.Fprintf(&b, "#EXTINF:2,\n/seg%d.ts\n", i)
			}
			if s.Mode == Ads {
				b.WriteString("#EXT-X-DATERANGE:ID=\"stitched-ad-1\",CLASS=\"twitch-stitched-ad\",START-DATE=\"2026-10-14T10:00:00Z\",DURATION=4\n")
				if upto >= 5 {
					b.WriteString("#EXT-X-DATERANGE:ID=\"stitched-ad-2\",CLASS=\"twitch-stitched-ad\",START-DATE=\"2026-10-14T10:00:08Z\",DURATION=2\n")
				}
			}
			if upto == 6 {
				b.WriteString("#EXT-X-ENDLIST\n")
			}
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = w.Write([]byte(b.String()))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/seg") && strings.HasSuffix(r.URL.Path, ".ts") {
			seq, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/seg"), ".ts"))
			if err != nil || seq < 100 || seq > 105 {
				http.NotFound(w, r)
				return
			}
			s.mu.Lock()
			s.downloaded = append(s.downloaded, seq)
			s.mu.Unlock()
			bytes := s.Segment
			if s.Mode == Profiles && seq >= 103 && len(s.Alternate) > 0 {
				bytes = s.Alternate
			}
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(bytes)
			return
		}
		http.NotFound(w, r)
	})
}

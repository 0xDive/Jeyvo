// Package hlsmanifest parses and selects RFC 8216 playlists without any
// dependency on recording state, files, or HTTP connections.
package hlsmanifest

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/hlsclient"
)

type Variant struct {
	URL        string
	Bandwidth  int
	Height     int
	FPS        float64
	Codecs     string
	AudioGroup string
}

type ByteRange = hlsclient.ByteRange
type KeyInfo = hlsclient.Key

type MapInfo struct {
	URI   string
	Range *ByteRange
}

type Segment struct {
	URL           string
	Sequence      uint64
	Duration      float64
	Key           KeyInfo
	Map           *MapInfo
	Range         *ByteRange
	Discontinuity bool
	ProgramDate   time.Time
	Title         string
	TwitchAd      bool
}

type Playlist struct {
	Master         bool
	AudioGroups    map[string]string
	Variants       []Variant
	Segments       []Segment
	EndList        bool
	TargetDuration time.Duration
	MediaSequence  uint64
}

func absURL(base, ref string) string {
	b, e1 := url.Parse(base)
	r, e2 := url.Parse(strings.TrimSpace(ref))
	if e1 != nil || e2 != nil {
		return ""
	}
	return b.ResolveReference(r).String()
}

func splitAttrs(s string) map[string]string {
	out := map[string]string{}
	var parts []string
	var b strings.Builder
	inQuote := false
	for _, r := range s {
		if r == '"' {
			inQuote = !inQuote
		}
		if r == ',' && !inQuote {
			parts = append(parts, b.String())
			b.Reset()
		} else {
			b.WriteRune(r)
		}
	}
	parts = append(parts, b.String())
	for _, part := range parts {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		out[strings.ToUpper(strings.TrimSpace(kv[0]))] = strings.Trim(strings.TrimSpace(kv[1]), `"`)
	}
	return out
}

// A Twitch ad daterange is broadcast metadata, not an adblock network trick.
// Segments can be listed before their DATERANGE tag, so classify them only
// after the entire playlist has been parsed.
type twitchAdRange struct {
	start time.Time
	end   time.Time
}

func parseTwitchAdRange(s string) (twitchAdRange, bool) {
	a := splitAttrs(s)
	if !strings.EqualFold(a["CLASS"], "twitch-stitched-ad") && !strings.HasPrefix(strings.ToLower(a["ID"]), "stitched-ad-") {
		return twitchAdRange{}, false
	}
	start, err := time.Parse(time.RFC3339Nano, a["START-DATE"])
	if err != nil {
		return twitchAdRange{}, false
	}
	var end time.Time
	if a["END-DATE"] != "" {
		end, err = time.Parse(time.RFC3339Nano, a["END-DATE"])
		if err != nil {
			return twitchAdRange{}, false
		}
	} else {
		duration, e := strconv.ParseFloat(a["DURATION"], 64)
		if e != nil || duration <= 0 {
			return twitchAdRange{}, false
		}
		end = start.Add(time.Duration(duration * float64(time.Second)))
	}
	if !end.After(start) {
		return twitchAdRange{}, false
	}
	return twitchAdRange{start: start, end: end}, true
}

func isTwitchAd(seg Segment, ranges []twitchAdRange) bool {
	// Streamlink's Twitch plugin also checks the EXTINF title for "Amazon".
	if strings.Contains(strings.ToLower(seg.Title), "amazon") {
		return true
	}
	if seg.ProgramDate.IsZero() {
		return false
	}
	for _, r := range ranges {
		if !seg.ProgramDate.Before(r.start) && seg.ProgramDate.Before(r.end) {
			return true
		}
	}
	return false
}

func parseByteRange(s string, nextOffset int64) (*ByteRange, error) {
	if s == "" {
		return nil, nil
	}
	a := strings.SplitN(s, "@", 2)
	length, err := strconv.ParseInt(a[0], 10, 64)
	if err != nil || length <= 0 {
		return nil, errors.New("неверный EXT-X-BYTERANGE")
	}
	offset := nextOffset
	if len(a) > 1 {
		offset, err = strconv.ParseInt(a[1], 10, 64)
		if err != nil || offset < 0 {
			return nil, errors.New("неверное смещение EXT-X-BYTERANGE")
		}
	}
	return &ByteRange{Length: length, Offset: offset}, nil
}

func Parse(raw []byte, base string) (Playlist, error) {
	var p Playlist
	text := strings.TrimPrefix(string(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})), "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "#EXTM3U" {
		return p, errors.New("ответ не является HLS-плейлистом")
	}
	p.TargetDuration = 5 * time.Second
	p.AudioGroups = map[string]string{}
	var variantAttrs map[string]string
	var key KeyInfo
	var init *MapInfo
	var nextDuration float64
	var nextTitle string
	var programDate time.Time
	var twitchAds []twitchAdRange
	var byterangeSpec string
	var nextOffset int64
	var previousRangeURI string
	var discontinuity bool
	sequence := uint64(0)
	for _, rawLine := range lines[1:] {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA:"):
			attrs := splitAttrs(strings.TrimPrefix(line, "#EXT-X-MEDIA:"))
			if strings.EqualFold(attrs["TYPE"], "AUDIO") && attrs["GROUP-ID"] != "" && attrs["URI"] != "" {
				p.AudioGroups[attrs["GROUP-ID"]] = absURL(base, attrs["URI"])
			}
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			p.Master = true
			variantAttrs = splitAttrs(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"))
		case strings.HasPrefix(line, "#EXT-X-DATERANGE:"):
			if ad, ok := parseTwitchAdRange(strings.TrimPrefix(line, "#EXT-X-DATERANGE:")); ok {
				twitchAds = append(twitchAds, ad)
			}
		case strings.HasPrefix(line, "#EXT-X-PROGRAM-DATE-TIME:"):
			if when, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-PROGRAM-DATE-TIME:"))); err == nil {
				programDate = when
			} else {
				programDate = time.Time{} // don't infer ad placement from invalid metadata
			}
		case strings.HasPrefix(line, "#EXT-X-TARGETDURATION:"):
			if f, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-TARGETDURATION:")), 64); err == nil && f > 0 {
				p.TargetDuration = time.Duration(f * float64(time.Second))
			}
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			seq, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:")), 10, 64)
			if err == nil {
				sequence = seq
				p.MediaSequence = seq
			}
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			attrs := splitAttrs(strings.TrimPrefix(line, "#EXT-X-KEY:"))
			key = KeyInfo{Method: attrs["METHOD"], URI: absURL(base, attrs["URI"]), IV: attrs["IV"]}
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			attrs := splitAttrs(strings.TrimPrefix(line, "#EXT-X-MAP:"))
			r, e := parseByteRange(attrs["BYTERANGE"], 0)
			if e != nil {
				return p, e
			}
			init = &MapInfo{URI: absURL(base, attrs["URI"]), Range: r}
		case strings.HasPrefix(line, "#EXTINF:"):
			s := strings.SplitN(strings.TrimPrefix(line, "#EXTINF:"), ",", 2)
			nextDuration = 0
			nextTitle = ""
			f, e := strconv.ParseFloat(s[0], 64)
			if e == nil && f > 0 {
				nextDuration = f
			}
			if len(s) > 1 {
				nextTitle = strings.TrimSpace(s[1])
			}
		case strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
			byterangeSpec = strings.TrimSpace(strings.TrimPrefix(line, "#EXT-X-BYTERANGE:"))
		case strings.HasPrefix(line, "#EXT-X-SKIP:"):
			attrs := splitAttrs(strings.TrimPrefix(line, "#EXT-X-SKIP:"))
			skipped, err := strconv.ParseUint(attrs["SKIPPED-SEGMENTS"], 10, 64)
			if err != nil || skipped > ^uint64(0)-sequence {
				return p, errors.New("неверное EXT-X-SKIP:SKIPPED-SEGMENTS")
			}
			// A delta playlist starts listed segments after omitted entries.
			sequence += skipped
		case strings.HasPrefix(line, "#EXT-X-DISCONTINUITY"):
			discontinuity = true
			// A discontinuity may reset the encoder/media clock. An HLS PDT
			// inferred from the preceding segment is NOT authoritative beyond
			// this point; wait for a fresh program-date-time tag.
			programDate = time.Time{}
		case line == "#EXT-X-ENDLIST":
			p.EndList = true
		case line == "" || strings.HasPrefix(line, "#"):
			// Ignore metadata, LL-HLS partial chunks: only complete segments are committed.
		default:
			ref := absURL(base, line)
			if ref == "" {
				return p, errors.New("некорректный URL сегмента")
			}
			if variantAttrs != nil {
				bw, _ := strconv.Atoi(variantAttrs["BANDWIDTH"])
				var height int
				if r := strings.Split(variantAttrs["RESOLUTION"], "x"); len(r) == 2 {
					height, _ = strconv.Atoi(r[1])
				}
				fps, _ := strconv.ParseFloat(variantAttrs["FRAME-RATE"], 64)
				p.Variants = append(p.Variants, Variant{URL: ref, Bandwidth: bw, Height: height, FPS: fps, Codecs: variantAttrs["CODECS"], AudioGroup: variantAttrs["AUDIO"]})
				variantAttrs = nil
			} else {
				// RFC 8216: implicit range offsets are only defined when the
				// preceding media range names the very same resource.
				if byterangeSpec != "" && !strings.Contains(byterangeSpec, "@") && previousRangeURI != ref {
					return p, errors.New("EXT-X-BYTERANGE без смещения относится к другому ресурсу")
				}
				br, e := parseByteRange(byterangeSpec, nextOffset)
				if e != nil {
					return p, e
				}
				if br != nil {
					nextOffset = br.Offset + br.Length
					previousRangeURI = ref
				} else {
					nextOffset = 0
					previousRangeURI = ""
				}
				seg := Segment{URL: ref, Duration: nextDuration, Sequence: sequence, Key: key, Map: init, Range: br, Discontinuity: discontinuity, ProgramDate: programDate, Title: nextTitle}
				p.Segments = append(p.Segments, seg)
				sequence++
				if !programDate.IsZero() {
					programDate = programDate.Add(time.Duration(nextDuration * float64(time.Second)))
				}
				nextDuration = 0
				nextTitle = ""
				discontinuity = false
				byterangeSpec = ""
			}
		}
	}
	if p.Master && len(p.Variants) == 0 {
		return p, errors.New("в мастер-плейлисте нет вариантов")
	}
	// The metadata is often placed AFTER the segment list in Twitch media playlists.
	for i := range p.Segments {
		p.Segments[i].TwitchAd = isTwitchAd(p.Segments[i], twitchAds)
	}
	return p, nil
}

func ChooseVariant(vars []Variant, quality string) (Variant, error) {
	if len(vars) == 0 {
		return Variant{}, errors.New("нет вариантов HLS")
	}
	list := append([]Variant(nil), vars...)
	// Prefer native H.264 (avc1/avc3) when variants advertise their codecs.
	hasH264 := false
	for _, v := range list {
		if strings.Contains(strings.ToLower(v.Codecs), "avc1") || strings.Contains(strings.ToLower(v.Codecs), "avc3") {
			hasH264 = true
		}
	}
	if hasH264 {
		var compatible []Variant
		for _, v := range list {
			if strings.Contains(strings.ToLower(v.Codecs), "avc1") || strings.Contains(strings.ToLower(v.Codecs), "avc3") {
				compatible = append(compatible, v)
			}
		}
		list = compatible
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Height != list[j].Height {
			return list[i].Height > list[j].Height
		}
		if list[i].FPS != list[j].FPS {
			return list[i].FPS > list[j].FPS
		}
		return list[i].Bandwidth > list[j].Bandwidth
	})
	for _, wanted := range strings.Split(strings.ToLower(quality), ",") {
		wanted = strings.TrimSpace(wanted)
		if wanted == "best" || wanted == "" {
			return list[0], nil
		}
		if wanted == "worst" {
			return list[len(list)-1], nil
		}
		if wanted == "audio_only" { // Not a video recording: explicitly unsupported.
			continue
		}
		if strings.HasSuffix(wanted, "p") || strings.Contains(wanted, "p") {
			var height int
			var fps int
			if _, e := fmt.Sscanf(wanted, "%dp%d", &height, &fps); e == nil && fps > 0 {
				for _, v := range list {
					if v.Height == height && int(v.FPS+0.5) == fps {
						return v, nil
					}
				}
			} else if _, e := fmt.Sscanf(wanted, "%dp", &height); e == nil {
				for _, v := range list {
					if v.Height == height {
						return v, nil
					}
				}
			}
		}
	}
	return list[0], nil
}

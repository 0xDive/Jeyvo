package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/0xDive/jeyvo/internal/hlsclient"
	"github.com/0xDive/jeyvo/internal/hlsmanifest"
)

const maxManifestBytes = hlsclient.MaxManifestBytes
const maxSegmentBytes = hlsclient.MaxSegmentBytes

type Variant = hlsmanifest.Variant
type ByteRange = hlsclient.ByteRange
type KeyInfo = hlsclient.Key
type MapInfo = hlsmanifest.MapInfo

// Segment is a capture descriptor. The byte offsets only exist after a
// durable checkpoint and are never populated by an untrusted M3U8 playlist.
type Segment struct {
	URL             string
	Sequence        uint64
	Duration        float64
	Key             KeyInfo
	Map             *MapInfo
	Range           *ByteRange
	Discontinuity   bool
	ProgramDate     time.Time
	Title           string
	TwitchAd        bool
	savedByteOffset int64
	savedByteLength int64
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

// Translation intentionally keeps persisted capture offsets out of the
// protocol package. Only authenticated app checkpoints populate them.
func parsePlaylist(raw []byte, base string) (Playlist, error) {
	parsed, err := hlsmanifest.Parse(raw, base)
	result := Playlist{
		Master:         parsed.Master,
		AudioGroups:    parsed.AudioGroups,
		Variants:       parsed.Variants,
		EndList:        parsed.EndList,
		TargetDuration: parsed.TargetDuration,
		MediaSequence:  parsed.MediaSequence,
		Segments:       make([]Segment, len(parsed.Segments)),
	}
	for i, seg := range parsed.Segments {
		result.Segments[i] = Segment{
			URL:           seg.URL,
			Sequence:      seg.Sequence,
			Duration:      seg.Duration,
			Key:           seg.Key,
			Map:           seg.Map,
			Range:         seg.Range,
			Discontinuity: seg.Discontinuity,
			ProgramDate:   seg.ProgramDate,
			Title:         seg.Title,
			TwitchAd:      seg.TwitchAd,
		}
	}
	return result, err
}

func chooseVariant(variants []Variant, quality string) (Variant, error) {
	return hlsmanifest.ChooseVariant(variants, quality)
}

// The recording layer retains a small adapter; HTTP handling lives in hlsclient.
func getBytes(ctx context.Context, client *http.Client, rawURL, referer string, br *ByteRange, limit int64) ([]byte, error) {
	return hlsclient.Fetch(ctx, client, rawURL, referer, br, limit)
}

type ResolvedTracks struct {
	VideoURL string
	AudioURL string
	Playlist Playlist
	Codecs   string
}

// resolveMediaTracks follows nested masters and carries independent audio
// renditions through to the native capture layer. No muxing takes place here.
func resolveMediaTracks(ctx context.Context, client *http.Client, playlistURL, quality, referer string) (ResolvedTracks, error) {
	current := playlistURL
	var chosen Variant
	var audio string
	for depth := 0; depth < 4; depth++ {
		data, err := getManifestWithRetry(ctx, client, current, referer)
		if err != nil {
			return ResolvedTracks{}, err
		}
		p, err := parsePlaylist(data, current)
		if err != nil {
			return ResolvedTracks{}, err
		}
		if !p.Master {
			return ResolvedTracks{VideoURL: current, AudioURL: audio, Playlist: p, Codecs: chosen.Codecs}, nil
		}
		chosen, err = chooseVariant(p.Variants, quality)
		if err != nil {
			return ResolvedTracks{}, err
		}
		if chosen.AudioGroup != "" && p.AudioGroups[chosen.AudioGroup] != "" {
			audio = p.AudioGroups[chosen.AudioGroup]
		}
		current = chosen.URL
	}
	return ResolvedTracks{}, errors.New("слишком глубокая вложенность HLS")
}

// Legacy single-rendition helper: explicitly reject a separated soundtrack.
func resolveMedia(ctx context.Context, client *http.Client, playlistURL, quality, referer string) (string, Playlist, string, error) {
	// Preserve the original contract even if the selected media playlist is
	// temporarily unavailable: the legacy caller must not silently omit audio.
	if data, err := getManifestWithRetry(ctx, client, playlistURL, referer); err == nil {
		if master, err := parsePlaylist(data, playlistURL); err == nil && master.Master {
			if selected, err := chooseVariant(master.Variants, quality); err == nil && selected.AudioGroup != "" && master.AudioGroups[selected.AudioGroup] != "" {
				return "", Playlist{}, "", errors.New("HLS имеет раздельные аудио- и видеодорожки; используйте запись с мультиплексированием")
			}
		}
	}
	t, err := resolveMediaTracks(ctx, client, playlistURL, quality, referer)
	if err != nil {
		return "", Playlist{}, "", err
	}
	if t.AudioURL != "" {
		return "", Playlist{}, "", errors.New("HLS имеет отдельную аудиодорожку; используйте запись с мультиплексированием")
	}
	return t.VideoURL, t.Playlist, t.Codecs, nil
}

func decryptSegment(ctx context.Context, client *http.Client, seg Segment, referer string, data []byte) ([]byte, error) {
	return hlsclient.DecryptSegment(ctx, client, seg.Key, seg.Sequence, referer, data)
}

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xDive/jeyvo/internal/jobs"
)

func vodTSFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "media", "testdata", name+".ts"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestVODRecoverTSParts(t *testing.T) {
	a, b := vodTSFixture(t, "avc_aac"), vodTSFixture(t, "high_bframes")
	for _, tc := range []struct {
		name     string
		second   []byte
		gap, tag bool
	}{
		{"codec", b, false, false}, {"discontinuity", a, false, true}, {"corrupt", a, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bad := 0
			client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/a":
					return testVODResponse(200, string(a)), nil
				case "/bad":
					bad++
					return testVODResponse(200, "broken"), nil
				default:
					return testVODResponse(200, string(tc.second)), nil
				}
			})}
			const cdn = "https://cdn.example.com/"
			p := Playlist{Segments: []Segment{{URL: cdn + "a", Duration: 2}}}
			if tc.gap {
				p.Segments = append(p.Segments, Segment{URL: cdn + "bad", Duration: 2})
			}
			p.Segments = append(p.Segments, Segment{URL: cdn + "b", Duration: 2, Discontinuity: tc.tag})
			ctx := context.Background()
			stage, _, err := nativeFetchHLS(ctx, client, jobs.Job{ID: "recovery"}, vodIdentity{Platform: "twitch", ID: "123"}, "best", cdn, p, root, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			cp, err := nativeCheckpointRead(stage + ".checkpoint.json")
			if err != nil || len(cp.Cuts) != 1 || cp.Cuts[0] != int64(len(a)) || cp.Count != len(p.Segments) {
				t.Fatalf("checkpoint %+v %v", cp, err)
			}
			if tc.gap && (bad != 4 || len(cp.Missing) != 1 || cp.Missing[0] != 2 || cp.MissingSeconds != 2) {
				t.Fatalf("bad retries %d %+v", bad, cp)
			}
			raw, err := os.ReadFile(stage)
			if err != nil || !bytes.Equal(raw, append(a, tc.second...)) {
				t.Fatal("incorrect TS")
			}
			if _, err := locateFFmpeg(); err == nil {
				encoded := false
				output := filepath.Join(root, "joined.mp4")
				part, vr, err := joinVODRanges(ctx, stage, output, cp, Settings{}, nil, func(stage string) { t.Log(stage); encoded = true })
				if err != nil || vr.Status != "verified" || part.Path != output || part.Bytes <= 0 || encoded != (tc.name == "codec") {
					t.Fatalf("single MP4 %+v %+v encoded=%v err=%v", part, vr, encoded, err)
				}
				if tc.name == "codec" {
					_, _, err := joinVODRanges(ctx, stage, filepath.Join(root, "disabled.mp4"), cp, Settings{DisableJoinEncode: true}, nil, func(string) { t.Fatal("unexpected encoding") })
					if !errors.Is(err, errJoinNeedsEncoding) {
						t.Fatalf("expected incompatible codec: %v", err)
					}
				}
			}
			if tc.gap {
				dest := filepath.Join(root, "test.mp4")
				parts, vr, err := assembleVODParts(ctx, stage, dest, cp)
				if err != nil || len(parts) != 2 {
					t.Fatalf("gap parts %+v %v", parts, err)
				}
				store, err := newStore(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				manager := newManager(ctx, store, client)
				rec, err := manager.registerNativeVOD(jobs.Job{ID: "recovery", RecordID: "vod_recovery"}, vodImportRequest{Root: root}, vodIdentity{Platform: "twitch", ID: "123"}, nativeVODSource{Channel: "test"}, stage, dest, 6, parts, vr, cp)
				if err != nil || !rec.RecoveryPartial || rec.MissingSegments != 1 || rec.Bytes != parts[0].Bytes+parts[1].Bytes || rec.CaptureEndState != "incomplete" {
					t.Fatalf("incomplete record %+v %v", rec, err)
				}
			}
			if tc.name != "codec" {
				return
			}
			dest := filepath.Join(root, "test.mp4")
			parts, _, err := assembleVODParts(ctx, stage, dest, cp)
			if err != nil || len(parts) != 2 {
				t.Fatalf("parts %+v %v", parts, err)
			}
			if err := os.Remove(parts[1].Path); err != nil {
				t.Fatal(err)
			}
			resumed, _, err := assembleVODParts(ctx, stage, dest, cp)
			if err != nil || len(resumed) != 2 || resumed[1].Bytes != parts[1].Bytes {
				t.Fatalf("resume %+v %v", resumed, err)
			}
		})
	}
}

func TestLiveSingleMP4AfterCodecChange(t *testing.T) {
	if _, err := locateFFmpeg(); err != nil {
		t.Skip("requires FFmpeg")
	}
	m, rec, stem := prepareIntegrityFixture455(t, 0)
	raw := vodTSFixture(t, "avc_aac")
	path := filepath.Join(workDirFor(stem), "part-0002.ts")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	rec.Files = append(rec.Files, Part{Path: path, Bytes: int64(len(raw)), Duration: 2})
	rec.Bytes += int64(len(raw))
	settings := defaultSettings(filepath.Dir(stem))
	settings.VideoMode = VideoCopy
	settings.OutputContainer = "mp4"
	if err := m.finalizeRecordingContext(context.Background(), rec, settings); err != nil {
		t.Fatal(err)
	}
	if len(rec.Files) != 1 || rec.Files[0].Path != stem+".mp4" || len(rec.SourceFiles) != 2 || rec.Verification.Status != "verified" {
		t.Fatalf("live join: %+v", rec)
	}
}

func TestJoinEncodeSettingSurvivesQueue(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, disabled := range []bool{true, false} {
		value, _ := json.Marshal(disabled)
		public, err := st.patchSettings(map[string]json.RawMessage{"disable_join_encode": value})
		if err != nil || public.DisableJoinEncode != disabled {
			t.Fatalf("public setting %v, %v", public.DisableJoinEncode, err)
		}
		raw, err := json.Marshal(snapshotProcessing(st.read().Settings))
		if err != nil {
			t.Fatal(err)
		}
		var saved processingSettings
		if err := json.Unmarshal(raw, &saved); err != nil || processingRuntime(saved).DisableJoinEncode != disabled {
			t.Fatalf("queue %s, %v", raw, err)
		}
	}
}

func TestTwitchImportCodecSwitchSingleMP4(t *testing.T) {
	if _, err := locateFFmpeg(); err != nil {
		t.Skip("requires FFmpeg")
	}
	a, b := vodTSFixture(t, "avc_aac"), vodTSFixture(t, "high_bframes")
	client := &http.Client{Transport: nativeVODTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "gql.twitch.tv":
			return testVODResponse(200, `{"data":{"videoPlaybackAccessToken":{"value":"token","signature":"sig"}}}`), nil
		case "usher.ttvnw.net":
			return testVODResponse(200, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXTINF:2,\nhttps://cdn.example.org/a.ts\n#EXTINF:2,\nhttps://cdn.example.org/b.ts\n#EXT-X-ENDLIST\n"), nil
		case "cdn.example.org":
			if req.URL.Path == "/a.ts" {
				return testVODResponse(200, string(a)), nil
			}
			return testVODResponse(200, string(b)), nil
		}
		return testVODResponse(404, ""), nil
	})}
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m := newManager(ctx, st, client)
	request := vodImportRequest{URL: "https://www.twitch.tv/videos/1234567890", Video: true, Root: filepath.Join(root, "videos"), Quality: "best"}
	rec, err := m.nativeImportVODVideo(ctx, jobs.Job{ID: "switch", RecordID: "vod_switch"}, request, vodIdentity{Platform: "twitch", ID: "1234567890", URL: request.URL})
	if err != nil || len(rec.Files) != 1 || len(rec.SourceFiles) != 1 || rec.Verification.Status != "verified" {
		t.Fatalf("record %+v, %v", rec, err)
	}
	files, err := filepath.Glob(filepath.Join(filepath.Dir(rec.Files[0].Path), "*.mp4"))
	if err != nil || len(files) != 1 || files[0] != rec.Files[0].Path {
		t.Fatalf("outputs %v, %v", files, err)
	}
}

func TestLiveCodecBoundary(t *testing.T) {
	a, b := vodTSFixture(t, "avc_aac"), vodTSFixture(t, "high_bframes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:2,\n/a.ts\n#EXTINF:2,\n/b.ts\n#EXT-X-ENDLIST\n")
		case "/a.ts":
			w.Write(a)
		default:
			w.Write(b)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	settings := defaultSettings(root)
	settings.MinFreeGB = 0
	seen := map[uint64]bool{}
	tracker := &segmentContinuity{}
	for i, want := range [][]byte{a, b} {
		result, err := capturePart(context.Background(), server.Client(), StreamInfo{Live: true, MediaURL: server.URL + "/live.m3u8"}, Channel{URL: server.URL}, settings, filepath.Join(root, "capture"), i+1, seen, nil, nil, tracker)
		if i == 0 && (!errors.Is(err, errDiscontinuity) || result.BoundaryReason != "ts_codec_change") || i == 1 && err != nil {
			t.Fatalf("part %d %+v %v", i, result, err)
		}
		got, err := os.ReadFile(result.Part.Path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("part %d incorrect: %v", i, err)
		}
	}
}

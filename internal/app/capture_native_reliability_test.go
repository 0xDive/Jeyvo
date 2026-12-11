package app

import (
	"bytes"
	"context"
	"errors"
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

func nativeFixture463(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/valid_mpegts_455.ts")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateTransportSegment(b); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return b
}

func TestNativeManifestCredentialRenewalKeepsSingleTS(t *testing.T) {
	ts := nativeFixture463(t)
	var oldPolls, renewed, refresh atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old.m3u8":
			if oldPolls.Add(1) == 1 {
				fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:1,\n/100.ts\n")
			} else {
				http.Error(w, "token expired", http.StatusForbidden)
			}
		case "/new.m3u8":
			renewed.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:1,\n/100.ts\n#EXTINF:1,\n/101.ts\n#EXT-X-ENDLIST\n")
		case "/100.ts", "/101.ts":
			w.Write(ts)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	stem := filepath.Join(t.TempDir(), "one-live-file")
	tracker := &segmentContinuity{}
	tracker.refreshStream = func(context.Context) (StreamInfo, error) {
		refresh.Add(1)
		return StreamInfo{Live: true, MediaURL: srv.URL + "/new.m3u8"}, nil
	}
	result, err := capturePart(ctx, srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/old.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 15, MaxUncertain: 30}, stem, 1, map[uint64]bool{}, nil, nil, tracker)
	if err != nil || !result.Ended || result.Segments != 2 || result.BoundaryReason != "" {
		t.Fatalf("capture: %+v error=%v", result, err)
	}
	if refresh.Load() != 1 || oldPolls.Load() < 2 || renewed.Load() != 1 {
		t.Fatalf("renew counts: callback=%d old=%d new=%d", refresh.Load(), oldPolls.Load(), renewed.Load())
	}
	got, e := os.ReadFile(result.Part.Path)
	if e != nil || !bytes.Equal(got, append(append([]byte{}, ts...), ts...)) {
		t.Fatalf("saved=%d: %v", len(got), e)
	}
	entries, _ := os.ReadDir(workDirFor(stem))
	var media int
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".ts") {
			media++
		}
	}
	if media != 1 {
		t.Fatalf("expected one TS file, got %d", media)
	}
}

func TestNativeSegmentTokenRenewalDoesNotSplit(t *testing.T) {
	ts := nativeFixture463(t)
	var refresh, forbidden, good atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:1,\n/1.ts\n#EXTINF:1,\n/2.ts?token=expired\n")
		case "/new.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:1,\n/1.ts\n#EXTINF:1,\n/2.ts?token=fresh\n#EXTINF:1,\n/3.ts\n#EXT-X-ENDLIST\n")
		case "/1.ts", "/3.ts":
			w.Write(ts)
		case "/2.ts":
			if r.URL.Query().Get("token") == "fresh" {
				good.Add(1)
				w.Write(ts)
			} else {
				forbidden.Add(1)
				http.Error(w, "expired", 403)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	tracker := &segmentContinuity{}
	tracker.refreshStream = func(context.Context) (StreamInfo, error) {
		refresh.Add(1)
		return StreamInfo{Live: true, MediaURL: srv.URL + "/new.m3u8"}, nil
	}
	res, err := capturePart(ctx, srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/old.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 12}, filepath.Join(t.TempDir(), "stream"), 1, map[uint64]bool{}, nil, nil, tracker)
	if err != nil || !res.Ended || res.Segments != 3 || tracker.missing != 0 || forbidden.Load() != 1 || good.Load() != 1 || refresh.Load() != 1 {
		t.Fatalf("result=%+v err=%v counters=%+v forbidden=%d good=%d refresh=%d", res, err, tracker, forbidden.Load(), good.Load(), refresh.Load())
	}
	if tracker.recovered != 1 {
		t.Fatalf("renewed sequence not marked recovered: %+v", tracker)
	}
}

func TestNativeAdvertisedSegmentIsNotAbandonedAfterFivePolls(t *testing.T) {
	ts := nativeFixture463(t)
	var retries, polls atomic.Int32
	var success atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			polls.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:10\n#EXTINF:1,\n/10.ts\n#EXTINF:1,\n/11.ts\n")
			if success.Load() {
				fmt.Fprint(w, "#EXTINF:1,\n/12.ts\n#EXT-X-ENDLIST\n")
			}
		case "/10.ts", "/12.ts":
			w.Write(ts)
		case "/11.ts":
			if retries.Add(1) < 17 {
				http.Error(w, "cdn processing", 503)
			} else {
				success.Store(true)
				w.Write(ts)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	tracker := &segmentContinuity{}
	res, err := capturePart(ctx, srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 15, MaxUncertain: 65}, filepath.Join(t.TempDir(), "stream"), 1, map[uint64]bool{}, nil, nil, tracker)
	if err != nil || !res.Ended || res.Segments != 3 || tracker.missing != 0 {
		t.Fatalf("res=%+v err=%v, count=%+v", res, err, tracker)
	}
	if polls.Load() < 6 || retries.Load() < 17 {
		t.Fatalf("not tested beyond five polls: polls=%d retries=%d", polls.Load(), retries.Load())
	}
	if b, e := os.ReadFile(res.Part.Path); e != nil || len(b) != 3*len(ts) {
		t.Fatalf("lost bytes: %v %d", e, len(b))
	}
}

func TestNativeStrictPartialResponses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-3/20")
		w.WriteHeader(http.StatusPartialContent)
		w.Write([]byte("ABCD"))
	}))
	defer srv.Close()
	_, err := getBytes(context.Background(), srv.Client(), srv.URL, "", nil, 100)
	if !errors.Is(err, errCorruptSegment) {
		t.Fatalf("unsolicited 206 accepted: %v", err)
	}
	_, err = getBytes(context.Background(), srv.Client(), srv.URL, "", &ByteRange{Offset: 10, Length: 4}, 100)
	if !errors.Is(err, errCorruptSegment) {
		t.Fatalf("bad range accepted: %v", err)
	}
}

func TestNativeHLSDeltaAndRangeParsing(t *testing.T) {
	url := "https://example.org/channel/live.m3u8"
	delta := "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:900\n#EXT-X-SKIP:SKIPPED-SEGMENTS=3\n#EXTINF:1,\n/903.ts\n#EXTINF:1,\n/904.ts\n"
	p, err := parsePlaylist([]byte(delta), url)
	if err != nil || len(p.Segments) != 2 || p.Segments[0].Sequence != 903 || p.Segments[1].Sequence != 904 {
		t.Fatalf("delta=%+v err=%v", p, err)
	}
	good := "#EXTM3U\n#EXT-X-BYTERANGE:4@0\n#EXTINF:1,\n/data.ts\n#EXT-X-BYTERANGE:4\n#EXTINF:1,\n/data.ts\n"
	p, err = parsePlaylist([]byte(good), url)
	if err != nil || len(p.Segments) != 2 || p.Segments[1].Range.Offset != 4 {
		t.Fatalf("byterange=%+v err=%v", p, err)
	}
	bad := strings.Replace(good, "#EXTINF:1,\n/data.ts\n", "#EXTINF:1,\n/other.ts\n", 1)
	if _, err = parsePlaylist([]byte(bad), url); err == nil {
		t.Fatal("cross-resource implicit range accepted")
	}
}

func TestNativeFileWriterUses64BitOffsets(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "sparse-*.ts")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const offset = int64(4)<<30 + 1234
	if err := f.Truncate(offset); err != nil {
		t.Skipf("sparse file unsupported: %v", err)
	}
	if _, err := f.Seek(offset, 0); err != nil {
		t.Fatal(err)
	}
	if err := writeAll(f, []byte("not-a-media-segment")); err != nil {
		t.Fatal(err)
	}
	stat, err := f.Stat()
	if err != nil || stat.Size() != offset+int64(len("not-a-media-segment")) {
		t.Fatalf("4GiB+ append stat=%+v, err=%v", stat, err)
	}
}

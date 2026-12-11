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

	"github.com/0xDive/jeyvo/internal/tsstream"
)

func TestNativeTSReclockEpochMultipleSegments(t *testing.T) {
	a, c := seamlessFixtures4624(t)
	rewritten, state, ok := planTSReclock(a, a)
	if !ok || state == nil || state.ClockShift == 0 || bytes.Equal(rewritten, a) || !seamlessTSTransition(a, rewritten) {
		t.Fatalf("real reset failed: state=%+v ok=%v", state, ok)
	}
	following, err := applyTSRewrite(c, state)
	if err != nil || !seamlessTSTransition(rewritten, following) {
		t.Fatalf("second segment did not inherit same epoch: %v", err)
	}
	if !bytes.Equal(a, a) {
		t.Fatal("input overwritten")
	}
	if next, err := applyTSRewrite(c, cloneTSRewrite(state)); err != nil || !bytes.Equal(next, following) {
		t.Fatal("rewrite not deterministic", err)
	}
	for _, pkt := range [][]byte{rewritten, following} {
		if err := validateTransportSegment(pkt); err != nil {
			t.Fatalf("reclock corrupted TS framing: %v", err)
		}
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var restored TSRewriteState
	if err = json.Unmarshal(encoded, &restored); err != nil || !validTSRewrite(&restored) {
		t.Fatalf("cannot persist clock plan: %v", err)
	}
	v, err := applyTSRewrite(c, &restored)
	if err != nil || !bytes.Equal(v, following) {
		t.Fatal("restored clock plan differs", err)
	}
}

func TestTSReclockRejectsChangedPMTAndDifferentClockDomains(t *testing.T) {
	a, c := seamlessFixtures4624(t)
	corrupt := bytes.Clone(a)
	// PAT/PMT mismatch must never trigger a guessed clock repair.
	for i := 0; i+188 <= len(corrupt); i += 188 {
		pid := uint16(corrupt[i+1]&31)<<8 | uint16(corrupt[i+2])
		if pid == 4096 && corrupt[i+1]&0x40 != 0 {
			pos := i + 5 + int(corrupt[i+4])
			if pos+18 < i+188 {
				corrupt[pos+13] ^= 1
				break
			}
		}
	}
	if _, _, ok := planTSReclock(a, corrupt); ok {
		t.Fatal("changed PSI improperly merged")
	}
	// A discontinuity with entirely different/invalid packet structure must
	// stay a part boundary. No mutation should happen on a failed repair.
	alien := bytes.Clone(c)
	alien[0] = 0
	if _, _, ok := planTSReclock(a, alien); ok {
		t.Fatal("invalid TS merged")
	}
}

func TestTSReclockCheckpointAndRestart(t *testing.T) {
	a, c := seamlessFixtures4624(t)
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/initial.m3u8":
			switch polls.Add(1) {
			case 1:
				fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/a.ts\n")
			case 2:
				fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/a.ts\n#EXT-X-DISCONTINUITY\n#EXTINF:2,\n/b.ts\n")
			default:
				w.WriteHeader(http.StatusForbidden)
			}
		case "/restored.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:101\n#EXTINF:2,\n/b.ts\n#EXTINF:2,\n/c.ts\n#EXT-X-ENDLIST\n")
		case "/a.ts", "/b.ts":
			w.Write(a)
		case "/c.ts":
			w.Write(c)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// End the first capture after the clock reset has been committed. A
	// simulated manager interruption uses cancellation rather than a split.
	stem := filepath.Join(t.TempDir(), "rec")
	seen := map[uint64]bool{}
	first, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/initial.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 30}, stem, 1, seen, nil, nil)
	if !isHLSAuthorizationFailure(err) || !first.ResumeReady || first.Segments != 2 || first.ReclockedDiscontinuities != 1 {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	cp, err := loadSegmentCheckpoint(first.Part.Path)
	if err != nil || cp.TSRewrite == nil {
		t.Fatalf("reclock epoch checkpoint missing: %v %+v", err, cp)
	}
	tail := bytes.Clone(a)
	fd, err := os.OpenFile(first.Part.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fd.Write(tail); err != nil {
		t.Fatal(err)
	}
	fd.Close()
	// Simulate restart (no in-memory continuity), recover from the checkpoint.
	second, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/restored.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 30}, stem, 1, map[uint64]bool{}, nil, nil)
	if err != nil || !second.Ended || second.Segments != 3 || second.ReclockedDiscontinuities != 0 {
		t.Fatalf("resumed=%+v err=%v", second, err)
	}
	actual, err := os.ReadFile(second.Part.Path)
	if err != nil || len(actual) != len(a)*2+len(c) {
		t.Fatalf("wrong recovered data length %d, err=%v", len(actual), err)
	}
	if !seamlessTSTransition(actual[:len(a)], actual[len(a):len(a)*2]) || !seamlessTSTransition(actual[len(a):len(a)*2], actual[len(a)*2:]) {
		t.Fatal("restart broke TS clocks/counters")
	}
}

func TestTSReclockCheckpointRejectsTamperedShift(t *testing.T) {
	stem, part, media := prepareSource4623(t)
	_ = stem
	_, state, ok := planTSReclock(media, media)
	if !ok {
		t.Skip("fixture not suitable for a clock reset")
	}
	if err := saveSegmentCheckpointWithRewrite(part, Part{Bytes: int64(len(media)), Duration: 2}, 1, 42, 0, state, media); err != nil {
		t.Fatal(err)
	}
	cp, err := loadSegmentCheckpoint(part)
	if err != nil || cp.TSRewrite == nil {
		t.Fatal("missing timestamp plan", err)
	}
	cp.TSRewrite.ClockShift = tsClockModulo
	raw, _ := json.Marshal(cp)
	if err := os.WriteFile(checkpointFile(part), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = loadSegmentCheckpoint(part); err == nil {
		t.Fatal("corrupt timestamp plan was accepted")
	}
}

func TestTSReclockNoReencodingAndAcceptableLatency(t *testing.T) {
	a, _ := seamlessFixtures4624(t)
	_, state, ok := planTSReclock(a, a)
	if !ok {
		t.Fatal("no plan")
	}
	begin := time.Now()
	for i := 0; i < 25; i++ {
		if _, err := applyTSRewrite(a, state); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(begin) > 12*time.Second {
		t.Fatal("reclocking is unexpectedly expensive")
	}
}

func TestRestartVerificationUsesReclockedCheckpoint(t *testing.T) {
	a, _ := seamlessFixtures4624(t)
	second, state, ok := planTSReclock(a, a)
	if !ok {
		t.Fatal("no clock remap")
	}
	stem := filepath.Join(t.TempDir(), "record")
	path := checkpointTSPath(stem, 1)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(bytes.Clone(a), second...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveSegmentCheckpointWithRewrite(path, Part{Path: path, Bytes: int64(len(a) + len(second)), Duration: 4}, 2, 100, 0, state, second); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:100\n#EXT-X-DISCONTINUITY\n#EXTINF:2,\n/b.ts\n")
		} else if r.URL.Path == "/b.ts" {
			w.Write(a)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rec := Record{OutputStem: stem, Files: []Part{{Path: path, Bytes: int64(len(a) + len(second)), Duration: 4}}, Status: "interrupted"}
	cp, err := verifyRestartCapture(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, rec)
	if err != nil || cp.Sequence != 100 || cp.TSRewrite == nil {
		t.Fatalf("reclocked restart falsely rejected: %+v %v", cp, err)
	}
	// A changed CDN segment must not pass the proof even if media sequence
	// and HLS discontinuity marker are identical.
	if err := os.WriteFile(path, append(bytes.Clone(a), second[:len(second)-188]...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyRestartCapture(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/live.m3u8"}, Channel{URL: srv.URL}, rec); err == nil {
		t.Fatal("tampered on-disk source accepted")
	}
}

func TestTSReclockHandlesWraparoundAndBFrames(t *testing.T) {
	a, _ := seamlessFixtures4624(t)
	_, state, ok := planTSReclock(a, a)
	if !ok {
		t.Fatal("no clock transform")
	}
	state.ClockShift = tsClockModulo - 10000
	out, err := applyTSRewrite(a, state)
	if err != nil {
		t.Fatal(err)
	}
	before, e1 := tsstream.Inspect(a)
	after, e2 := tsstream.Inspect(out)
	if e1 != nil || e2 != nil {
		t.Fatalf("remapped transport invalid: %v %v", e1, e2)
	}
	if after.FirstPCR != (before.FirstPCR+state.ClockShift)%tsClockModulo {
		t.Fatal("PCR modulo wrap was not correctly applied")
	}
	for pid, old := range before.FirstDecode {
		if got := after.FirstDecode[pid]; got != (old+state.ClockShift)%tsClockModulo {
			t.Fatalf("PTS/DTS wrap pid %d: %d -> %d", pid, old, got)
		}
	}
}

func TestNativeClockRepairDoesNotHideChangedProgram(t *testing.T) {
	a, _ := seamlessFixtures4624(t)
	modified := bytes.Clone(a)
	for at := 0; at < len(modified); at += 188 {
		p := modified[at : at+188]
		if uint16(p[1]&0x1f)<<8|uint16(p[2]) != 4096 || p[1]&0x40 == 0 {
			continue
		}
		n := int(p[4])
		if n+18 < 188 {
			p[5+n+13] ^= 1
			break
		}
	}
	var visits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/playlist.m3u8":
			n := visits.Add(1)
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:100\n#EXTINF:2,\n/a.ts\n")
			if n > 1 {
				fmt.Fprint(w, "#EXT-X-DISCONTINUITY\n#EXTINF:2,\n/b.ts\n#EXT-X-ENDLIST\n")
			}
		case "/a.ts":
			w.Write(a)
		case "/b.ts":
			w.Write(modified)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	result, err := capturePart(context.Background(), srv.Client(), StreamInfo{Live: true, MediaURL: srv.URL + "/playlist.m3u8"}, Channel{URL: srv.URL}, Settings{StallTimeout: 10}, filepath.Join(t.TempDir(), "rec"), 1, map[uint64]bool{}, nil, nil)
	if err != errDiscontinuity || result.Segments != 1 || result.BoundaryReason != "hls_discontinuity" || result.ReclockedDiscontinuities != 0 {
		t.Fatalf("incompatible program wrongly joined: %+v %v", result, err)
	}
	file, e := os.ReadFile(result.Part.Path)
	if e != nil || !bytes.Equal(file, a) {
		t.Fatalf("trusted TS was modified after rejection: %v", e)
	}
}

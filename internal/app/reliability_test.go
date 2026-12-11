package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediadiag"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

func TestPlaylistTransientHTTPRecoversWithoutLosingRecording(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:12\n#EXTINF:2,\nmedia.ts\n")
	}))
	defer srv.Close()
	data, err := getManifestWithRetry(context.Background(), srv.Client(), srv.URL, "")
	if err != nil || !strings.HasPrefix(string(data), "#EXTM3U") || atomic.LoadInt32(&calls) != 3 {
		t.Fatalf("manifest was not recovered: %s %v calls=%d", data, err, calls)
	}
}

func TestPlaylistPermanentForbiddenDoesNotRetry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := getManifestWithRetry(context.Background(), srv.Client(), srv.URL, "")
	if err == nil || calls != 1 {
		t.Fatalf("forbidden retried: %v %d", err, calls)
	}
}

func TestPartialHLSByteRangeCanRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 8-11/20")
		w.WriteHeader(http.StatusPartialContent)
		io.WriteString(w, "AB")
	}))
	defer srv.Close()
	_, err := getBytes(context.Background(), srv.Client(), srv.URL, "", &ByteRange{Length: 4, Offset: 8}, 16)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !retryableSegmentError(err) {
		t.Fatalf("partial response must retry: %v", err)
	}
}

func TestAutomaticFullVerificationIsDurableAndIdempotent(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	media := filepath.Join(root, "capture.mp4")
	if err = os.WriteFile(media, []byte("not required for scheduling"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := Record{ID: "record423", Files: []Part{{Path: media}}, Verification: mediaverify.Result{Status: "verified"}}
	opts := processingSettings{VerifyMode: "full"}
	for i := 0; i < 2; i++ {
		if err := m.enqueueAutoFullVerify(rec, opts); err != nil {
			t.Fatal(err)
		}
	}
	list := m.queue.List()
	if len(list) != 1 || list[0].Kind != jobs.Verify || list[0].ID != "auto_full_record423" || list[0].State != jobs.Pending {
		t.Fatalf("wrong automatic job: %+v", list)
	}
	if _, ok, err := m.queue.ClaimMedia(time.Hour); err != nil || !ok {
		t.Fatalf("verification not serialized with media: %v", err)
	}
	// A process crash must return claimed verification to Pending, not redo
	// the media remux, and not create a duplicate when enqueue runs again.
	recovered, err := jobs.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	check, err := recovered.Get("auto_full_record423")
	if err != nil || check.State != jobs.Pending {
		t.Fatalf("restart lost full verify: %+v %v", check, err)
	}
	m.queue = recovered
	if err := m.enqueueAutoFullVerify(rec, opts); err != nil || len(m.queue.List()) != 1 {
		t.Fatal("duplicate after restart", err)
	}
	if err := m.enqueueAutoFullVerify(rec, processingSettings{VerifyMode: "fast"}); err != nil {
		t.Fatal(err)
	}
}

func TestAutoVerifyRequiresConfirmedMetadata(t *testing.T) {
	st, _ := newStore(t.TempDir())
	m := newManager(context.Background(), st, http.DefaultClient)
	opts := processingSettings{VerifyMode: "full"}
	for _, rec := range []Record{{ID: "empty"}, {ID: "unknown", Files: []Part{{Path: "x.mp4"}}}, {ID: "basic", Files: []Part{{Path: "x.mp4"}}, Verification: mediaverify.Result{Status: "basic"}}} {
		if err := m.enqueueAutoFullVerify(rec, opts); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(m.queue.List()); got != 0 {
		t.Fatalf("scheduled %d unsafe verification jobs", got)
	}
}

func TestFFmpegDiagnosticJournalCorrelatesAndRedacts(t *testing.T) {
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	j := jobs.Job{ID: "job423", RecordID: "rec423"}
	ctx := m.withJobMediaDiagnostics(context.Background(), j)
	// This one deliberately avoids launching external FFmpeg; both tools emit
	// the same structured events and the event journal is what the UI reads.
	fromTool := func(msg string) {
		m.logJobDiagnostic("warning", "processing", j.RecordID, j.ID, "test", "%s", msg)
	}
	fromTool("FFmpeg failed at https://cdn.example/video.ts?token=DO_NOT_STORE")
	_ = ctx
	events, err := m.diagnostics.List(MonitorEventFilter{JobID: j.ID})
	if err != nil || events.Total != 1 {
		t.Fatalf("journal link lost: %+v %v", events, err)
	}
	if strings.Contains(events.Events[0].Message, "DO_NOT_STORE") {
		t.Fatal("journal leaked URL token")
	}
}

func TestAutomaticFullVerificationDecodesAndLogsRealFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("FFprobe not installed")
	}
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	path := "../media/testdata/high_bframes.ts"
	rec := Record{ID: "real_423", Name: "Capture", Status: "done", Files: []Part{{Path: path}}, Verification: mediaverify.Result{Status: "verified"}}
	if err := st.addRecord(rec); err != nil {
		t.Fatal(err)
	}
	if err := m.enqueueAutoFullVerify(rec, processingSettings{VerifyMode: "full"}); err != nil {
		t.Fatal(err)
	}
	job, ok, err := m.queue.ClaimMedia(time.Minute)
	if err != nil || !ok {
		t.Fatal("verify job not claimed", err)
	}
	m.executeMediaJob(context.Background(), job)
	completed, err := m.queue.Get(job.ID)
	if err != nil || completed.State != jobs.Done {
		t.Fatalf("full decode failed: %+v %v", completed, err)
	}
	result := st.read().Recordings[0].Verification
	if result.Status != "verified" || !strings.Contains(result.Warning, "декодирования") {
		t.Fatalf("wrong verification result: %+v", result)
	}
	logs, err := m.diagnostics.List(MonitorEventFilter{RecordID: rec.ID, JobID: job.ID, Kind: "ffmpeg", Limit: 50})
	if err != nil || logs.Total < 2 {
		t.Fatalf("missing correlated FFmpeg output: %+v %v", logs, err)
	}
	foundStart, foundFinish := false, false
	for _, ev := range logs.Events {
		if ev.Code == "start" {
			foundStart = true
		}
		if ev.Code == "finish" {
			foundFinish = true
		}
	}
	if !foundStart || !foundFinish {
		t.Fatalf("missing FFmpeg lifecycle: %+v", logs.Events)
	}
}

func TestFFmpegRedactionBeforeChunkingPreventsTokenLeak(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(context.Background(), st, http.DefaultClient)
	job := jobs.Job{ID: "split_secret", RecordID: "video123"}
	ctx := m.withJobMediaDiagnostics(context.Background(), job)
	// Position the URL across a potential 1100-rune boundary.
	payload := strings.Repeat("x", 1090) + " https://some.host/media?token=DO_NOT_LEAK " + strings.Repeat("-", 1500)
	mediadiag.Finish(ctx, "ffmpeg", time.Now(), payload, false, errors.New("exit status 1"))
	logs, err := m.diagnostics.List(MonitorEventFilter{JobID: job.ID, Limit: 50})
	if err != nil || logs.Total < 3 {
		t.Fatalf("chunks not stored: %+v %v", logs, err)
	}
	for _, entry := range logs.Events {
		if strings.Contains(entry.Message, "DO_NOT_LEAK") || len([]rune(entry.Message)) > 1600 {
			t.Fatalf("unsafe diagnostic chunk: %q", entry.Message)
		}
	}
}

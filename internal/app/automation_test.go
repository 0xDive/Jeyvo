package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
	"github.com/0xDive/jeyvo/internal/webui"
)

// scheduled creates a persisted capture window used by app integration tests.
func scheduled(days []int, start, end string) ChannelAutomation {
	return ChannelAutomation{Mode: "window", Timezone: "Europe/Riga", Windows: []CaptureWindow{{Days: days, Start: start, End: end}}}
}

func TestChannelAutomationAPIAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := newManager(ctx, st, http.DefaultClient)
	defer func() { cancel(); m.wait() }()
	srv := httptest.NewServer(newHandler(st, m, http.DefaultClient, webui.Static()))
	defer srv.Close()
	request := func(method, path, body string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method != "GET" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, data
	}
	if code, _ := request("PATCH", "/api/settings", `{"max_concurrent_captures":33}`); code != 400 {
		t.Fatalf("accepted invalid limit: %d", code)
	}
	if code, data := request("PATCH", "/api/settings", `{"max_concurrent_captures":2}`); code != 200 {
		t.Fatalf("patch settings: %d %s", code, data)
	}
	valid := `{"name":"Demo","url":"https://www.twitch.tv/demo","quality":"best","enabled":false,"automation":{"mode":"window","timezone":"Europe/Riga","priority":8,"pause_after_errors":3,"pause_minutes":5,"windows":[{"days":[1,2,3,4,5],"start":"09:00","end":"23:00"}]}}`
	code, data := request("POST", "/api/channels", valid)
	if code != 201 {
		t.Fatalf("add channel: %d %s", code, data)
	}
	var got struct {
		Channel Channel `json:"channel"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Channel.Automation.Priority != 8 {
		t.Fatalf("automation not accepted: %+v", got)
	}
	if code, _ := request("PATCH", "/api/channels/"+got.Channel.ID, `{"automation":{"mode":"bad"}}`); code != 400 {
		t.Fatal("accepted invalid schedule mode")
	}
	if code, _ := request("PATCH", "/api/channels/"+got.Channel.ID, `{"automation":{"mode":"always","silently_ignored":true}}`); code != 400 {
		t.Fatal("accepted unknown automation key")
	}
	code, data = request("GET", "/api/state", "")
	if code != 200 {
		t.Fatalf("state: %d %s", code, data)
	}
	var state struct {
		Channels []struct {
			ChannelAutomation ChannelAutomation `json:"automation"`
			Status            struct {
				Open bool   `json:"window_open"`
				Zone string `json:"timezone"`
			} `json:"automation_status"`
		} `json:"channels"`
		Limits struct {
			Maximum int `json:"maximum"`
		} `json:"capture_limits"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Channels) != 1 || state.Limits.Maximum != 2 || state.Channels[0].Status.Zone != "Europe/Riga" {
		t.Fatalf("incorrect API response: %+v", state)
	}
	stReload, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored := stReload.read()
	if restored.Settings.MaxConcurrentCaptures != 2 || len(restored.Channels) != 1 || !reflect.DeepEqual(restored.Channels[0].Automation, got.Channel.Automation) {
		t.Fatalf("settings not restored: %+v", restored)
	}
	// Existing channels with no automation payload are backward compatible.
	if !recorder.AllowsAt(ChannelAutomation{}, time.Now()) {
		t.Fatal("legacy schedule disabled")
	}
	req, _ := http.NewRequest("PATCH", srv.URL+"/api/settings", bytes.NewBufferString(`{"max_concurrent_captures":3}`))
	req.Header.Set("Origin", "http://attacker.example")
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatal("foreign origin accepted")
	}
}

// Two simultaneously live channels use exactly one HLS recording slot. Once
// the active channel is canceled, the waiting channel must be admitted.
func TestAutomationLimitsRealHLSAndReleasesOnDisable(t *testing.T) {
	payload, err := os.ReadFile("testdata/avc_aac.ts")
	if err != nil {
		t.Fatal(err)
	}
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".m3u8") {
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:2,\n/seg1.ts\n")
		} else if r.URL.Path == "/seg1.ts" {
			_, _ = w.Write(payload)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer media.Close()
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	patched, _ := json.Marshal(map[string]any{"recordings_dir": root, "min_free_gb": 0, "max_concurrent_captures": 1})
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(patched, &patch); err != nil {
		t.Fatal(err)
	}
	if _, err := st.patchSettings(patch); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		ch := Channel{ID: fmt.Sprintf("live%d", i), Name: fmt.Sprintf("live%d", i), URL: fmt.Sprintf("%s/live%d.m3u8", media.URL, i), Quality: "best", Enabled: true}
		if err := st.addChannel(ch); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, st, media.Client())
	mgr.testProbe = func(_ context.Context, ch Channel) (StreamInfo, error) {
		return StreamInfo{Live: true, Title: "test", MediaURL: ch.URL}, nil
	}
	mgr.sync()
	defer func() { cancel(); mgr.wait() }()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		active, queued := mgr.captureGate.Counts()
		if active == 1 && queued == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	active, queued := mgr.captureGate.Counts()
	if active != 1 || queued != 1 {
		t.Fatalf("concurrency not limited: active=%d queued=%d", active, queued)
	}
	// Cancel the actual slot owner, not whichever worker probed first.
	var current *worker
	for _, w := range mgr.captureGate.Active() {
		current = w
	}
	if current == nil {
		t.Fatal("missing active worker")
	}
	mgr.mu.Lock()
	current.cancel()
	mgr.mu.Unlock()
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		oldStillActive := mgr.captureGate.Contains(current)
		count, _ := mgr.captureGate.Counts()
		if !oldStillActive && count == 1 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	active, queued = mgr.captureGate.Counts()
	t.Fatalf("slot not handed off after stop: active=%d queued=%d", active, queued)
}

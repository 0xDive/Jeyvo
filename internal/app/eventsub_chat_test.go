package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEventSubReadTimeoutHonorsTwitchWelcome(t *testing.T) {
	ten, ninety, tooLarge := 10, 90, 9999
	cases := []struct {
		value          *int
		previous, want time.Duration
	}{
		{nil, 0, 45 * time.Second},
		{&ten, 0, 22 * time.Second},
		{&ninety, 0, 102 * time.Second},
		{nil, 102 * time.Second, 102 * time.Second},
		{&tooLarge, 0, 612 * time.Second},
	}
	for _, tt := range cases {
		if got := eventSubReadTimeout(tt.value, tt.previous); got != tt.want {
			t.Errorf("announced=%v previous=%s: got=%s want=%s", tt.value, tt.previous, got, tt.want)
		}
	}
}

func TestReauthorizingActiveEventSubRestartsSocket(t *testing.T) {
	previousDevice, previousToken := eventSubDeviceURL, eventSubTokenURL
	defer func() { eventSubDeviceURL, eventSubTokenURL = previousDevice, previousToken }()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device":
			_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "new-code", "user_code": "ABCD1234", "verification_uri": "https://www.twitch.tv/activate", "interval": 1, "expires_in": 60})
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "new-access", "refresh_token": "new-refresh", "expires_in": 14400})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	eventSubDeviceURL, eventSubTokenURL = mock.URL+"/device", mock.URL+"/token"
	es, err := newEventSubService(t.TempDir(), mock.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	es.mu.Lock()
	es.liveCancel = cancel
	es.status.Active = true
	es.status.Subscribed = 2
	es.mu.Unlock()
	if _, err = es.Begin(context.Background(), "abcdefghijklmnopqrstuvxy"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for es.credentials().Access != "new-access" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if es.credentials().Access != "new-access" {
		t.Fatal("new device authorization not saved")
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("old websocket not cancelled after new authorization")
	}
	if es.Status().Active {
		t.Fatal("old websocket status leaked into new authorization")
	}
}

func TestIRCJoinAndAuthDetection(t *testing.T) {
	for _, line := range []string{
		":tmi.twitch.tv 366 viewer #stintik :End of /NAMES list",
		"@emote-only=0 :tmi.twitch.tv ROOMSTATE #stintik",
	} {
		if !twitchIRCJoined(line, "stintik") {
			t.Errorf("missed IRC join: %q", line)
		}
	}
	if twitchIRCJoined(":tmi.twitch.tv 366 viewer #another :End of /NAMES list", "stintik") {
		t.Fatal("wrong channel passed IRC join")
	}
	if twitchIRCJoined(":tmi.twitch.tv 366 viewer #stintik_other :End of /NAMES list", "stintik") {
		t.Fatal("IRC joined an unrelated channel with the same prefix")
	}
	if !twitchIRCAuthRejected(":tmi.twitch.tv NOTICE * :login AUTHENTICATION failed") {
		t.Fatal("case-insensitive rejected authentication ignored")
	}
}

func TestIndependentChatStatusLifecycle(t *testing.T) {
	m := &Manager{}
	m.setChatArchiveStatus("channel", "rec", "connecting", "guest", nil)
	m.setChatArchiveStatus("channel", "rec", "connected", "guest", nil)
	m.markChatArchiveMessage("channel", "rec")
	snapshot := m.chatArchiveSnapshot()["channel"]
	if snapshot.State != "connected" || snapshot.Mode != "guest" || snapshot.LastConnected.IsZero() || snapshot.LastMessage.IsZero() {
		t.Fatalf("IRC activity invisible: %+v", snapshot)
	}
	m.setChatArchiveStatus("channel", "rec", "retrying", "", context.DeadlineExceeded)
	snapshot = m.chatArchiveSnapshot()["channel"]
	if snapshot.State != "retrying" || snapshot.Reconnects != 1 || snapshot.LastError == "" {
		t.Fatalf("IRC outage invisible: %+v", snapshot)
	}
	m.setChatArchiveStatus("channel", "newrec", "connecting", "guest", nil)
	m.markChatArchiveMessage("channel", "rec")
	snapshot = m.chatArchiveSnapshot()["channel"]
	if !snapshot.LastMessage.IsZero() || snapshot.RecordID != "newrec" || snapshot.Reconnects != 0 {
		t.Fatalf("old recording polluted new status: %+v", snapshot)
	}
}

func TestTwitchIRCMaintenanceReconnectCommand(t *testing.T) {
	for _, line := range []string{
		":tmi.twitch.tv RECONNECT",
		"@tags=x :tmi.twitch.tv RECONNECT",
	} {
		if got := twitchIRCCommand(line); got != "RECONNECT" {
			t.Fatalf("%q: got command %q", line, got)
		}
	}
	for _, line := range []string{
		"@badges= :viewer!viewer@viewer.tmi.twitch.tv PRIVMSG #stintik :RECONNECT",
		":tmi.twitch.tv NOTICE * :RECONNECT required later",
	} {
		if got := twitchIRCCommand(line); got == "RECONNECT" {
			t.Fatalf("message text misinterpreted as reconnect: %q", line)
		}
	}
}

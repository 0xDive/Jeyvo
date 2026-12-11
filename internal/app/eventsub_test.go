package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEventSubDeviceAuthorizationDoesNotLeakToken(t *testing.T) {
	oldDevice, oldToken := eventSubDeviceURL, eventSubTokenURL
	defer func() { eventSubDeviceURL, eventSubTokenURL = oldDevice, oldToken }()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/device":
			_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "device-secret", "user_code": "WXYZ7890", "verification_uri": "https://www.twitch.tv/activate?device-code=WXYZ7890", "interval": 1, "expires_in": 60})
		case "/token":
			if r.FormValue("device_code") != "device-secret" {
				t.Error("wrong code")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "private-access-token", "refresh_token": "private-refresh-token", "expires_in": 14400})
		}
	}))
	defer mock.Close()
	eventSubDeviceURL = mock.URL + "/device"
	eventSubTokenURL = mock.URL + "/token"
	es, err := newEventSubService(t.TempDir(), mock.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := es.Begin(ctx, "abcdefghijklmnopqrstuvxy")
	if err != nil {
		t.Fatal(err)
	}
	if status.UserCode != "WXYZ7890" || !strings.Contains(status.VerificationURI, "twitch.tv/activate") {
		t.Fatalf("status: %+v", status)
	}
	deadline := time.Now().Add(4 * time.Second)
	for !es.Status().Connected && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	got := es.Status()
	if !got.Connected {
		t.Fatalf("not connected: %+v", got)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "private-access-token") || strings.Contains(string(b), "private-refresh-token") {
		t.Fatal("token leaked through status")
	}
	if !strings.Contains(string(b), "WXYZ7890") && got.UserCode != "" {
		t.Fatal("strange code")
	}
	es2, err := newEventSubService(es.dataDir, mock.Client())
	if err != nil {
		t.Fatal(err)
	}
	if !es2.Status().Connected {
		t.Fatal("secret not persisted")
	}
	if err := es2.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if es2.Status().Connected {
		t.Fatal("still connected")
	}
}

func TestEventSubWakeByUserID(t *testing.T) {
	es := &eventSubService{channelIDs: map[string]string{"123": "channel-1"}}
	if es.channelIDForUser("123") != "channel-1" || es.channelIDForUser("456") != "" {
		t.Fatal("mapping broken")
	}
}

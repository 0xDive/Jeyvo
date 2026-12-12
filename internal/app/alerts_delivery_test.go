package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
)

type telegramAlertTransport func(*http.Request) (*http.Response, error)

func (f telegramAlertTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRuleAlertDeliveredViaExistingQueue(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.patchSettings(map[string]json.RawMessage{
		"telegram_token":     json.RawMessage(`"123456789:test-bot-secret"`),
		"telegram_chat_id":   json.RawMessage(`"100"`),
		"notification_rules": json.RawMessage(`{"recovery":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	delivered := make(chan string, 1)
	client := &http.Client{Transport: telegramAlertTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.telegram.org" || r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Errorf("unexpected Telegram endpoint %s", r.URL)
		}
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Errorf("invalid JSON: %v", err)
		}
		if payload["chat_id"] != "100" {
			t.Errorf("unexpected destination: %v", payload)
		}
		delivered <- payload["text"].(string)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, st, client)
	mgr.sendAlert("recovery", "ch1", "r1", "r1", "Recording recovered")
	done := make(chan struct{})
	go func() { defer close(done); mgr.deliverNotifications(ctx) }()
	select {
	case text := <-delivered:
		if text != "Recording recovered" {
			t.Fatalf("unexpected body %q", text)
		}
	case <-time.After(3 * time.Second):
		cancel()
		<-done
		t.Fatal("message was not delivered")
	}
	deadline := time.Now().Add(time.Second)
	for {
		events := mgr.alerts.snapshot(mgr.queue)
		if len(events) == 1 && events[0].State == string(jobs.Done) {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("delivery not acknowledged: %+v", events)
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestTelegramErrorDoesNotExposeBotToken(t *testing.T) {
	cfg := Settings{TelegramToken: "987654321:VERY_SECRET_BOT_TOKEN", TelegramChatID: "100"}
	client := &http.Client{Transport: telegramAlertTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Status: "403 Forbidden", Body: io.NopCloser(strings.NewReader(`{"description":"987654321:VERY_SECRET_BOT_TOKEN invalid"}`)), Header: make(http.Header)}, nil
	})}
	err := sendTelegram(context.Background(), client, cfg, "hello")
	if err == nil || strings.Contains(err.Error(), cfg.TelegramToken) {
		t.Fatalf("bot token in error: %v", err)
	}
}

func TestShutdownRetriesInterruptedNotification(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.patchSettings(map[string]json.RawMessage{
		"telegram_token":   json.RawMessage(`"test_secret"`),
		"telegram_chat_id": json.RawMessage(`"100"`),
	}); err != nil {
		t.Fatal(err)
	}
	delivered := 0
	client := &http.Client{Transport: telegramAlertTransport(func(r *http.Request) (*http.Response, error) {
		delivered++
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	m := newManager(context.Background(), st, client)
	m.sendAlert("end", "ch1", "r1", "r1", "Recording saved")
	if _, ok, err := m.queue.Claim(jobs.Notify, time.Minute); err != nil || !ok {
		t.Fatalf("claim notification: ok=%v err=%v", ok, err)
	}
	m.flushNotificationsOnShutdown(2 * time.Second)
	events := m.alerts.snapshot(m.queue)
	if delivered != 1 || len(events) != 1 || events[0].State != string(jobs.Done) {
		t.Fatalf("shutdown delivered %d notifications, events: %+v", delivered, events)
	}
}

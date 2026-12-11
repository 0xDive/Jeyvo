package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/webui"
)

func TestAlertRulesUpgradeAndValidation(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := st.read().Settings.NotificationRules
	if !r.Start || !r.End || r.Reconnect || r.Recovery || r.CooldownMinutes != 15 || r.DiskAlertGB != 5 {
		t.Fatalf("unexpected defaults %+v", r)
	}
	if _, err := st.patchSettings(map[string]json.RawMessage{"notification_rules": json.RawMessage(`{"unknown_rule":true}`)}); err == nil {
		t.Fatal("unknown rule accepted")
	}
	if _, err := st.patchSettings(map[string]json.RawMessage{"notification_rules": json.RawMessage(`{"cooldown_minutes":0}`)}); err == nil {
		t.Fatal("invalid cooldown accepted")
	}
	if _, err := st.patchSettings(map[string]json.RawMessage{"notification_rules": json.RawMessage(`{"disk_alert_gb":1025}`)}); err == nil {
		t.Fatal("invalid disk threshold accepted")
	}
	if _, err := st.patchSettings(map[string]json.RawMessage{"notification_rules": json.RawMessage(`{"reconnect":true,"cooldown_minutes":3}`)}); err != nil {
		t.Fatal(err)
	}
	got := st.read().Settings.NotificationRules
	if !got.Reconnect || !got.Start || !got.End || got.CooldownMinutes != 3 {
		t.Fatalf("partial patch lost settings: %+v", got)
	}
	st2, err := newStore(dir)
	if err != nil || st2.read().Settings.NotificationRules != got {
		t.Fatalf("rules lost after restart: %+v %v", st2.read().Settings.NotificationRules, err)
	}
	// Simulate a 4.10 configuration with no notification_rules key.
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]json.RawMessage
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(disk["settings"], &settings); err != nil {
		t.Fatal(err)
	}
	delete(settings, "notification_rules")
	disk["settings"], _ = json.Marshal(settings)
	modified, _ := json.Marshal(disk)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), modified, 0600); err != nil {
		t.Fatal(err)
	}
	st3, err := newStore(dir)
	if err != nil || st3.read().Settings.NotificationRules != defaultNotificationRules() {
		t.Fatalf("upgrade behavior: %+v %v", st3.read().Settings.NotificationRules, err)
	}
}

func TestAlertJournalRestartCooldownAndDiskHysteresis(t *testing.T) {
	dir := t.TempDir()
	q, err := jobs.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 16, 10, 0, 0, 0, time.UTC)
	rules := defaultNotificationRules()
	rules.Reconnect = true
	j := newAlertJournal(dir)
	inserted, err := j.enqueue(q, "reconnect", "ch1", "rec1", "rec1", "SECRET_BODY", rules, now)
	if err != nil || !inserted {
		t.Fatalf("first: %v %t", err, inserted)
	}
	again, err := j.enqueue(q, "reconnect", "ch1", "rec1", "rec1", "SECRET_BODY", rules, now.Add(time.Minute))
	if err != nil || again {
		t.Fatalf("duplicate: %v %t", err, again)
	}
	// Restart must preserve cooldown without loading sensitive body into journal.
	j = newAlertJournal(dir)
	again, err = j.enqueue(q, "reconnect", "ch1", "rec1", "rec1", "SECRET_BODY", rules, now.Add(14*time.Minute))
	if err != nil || again {
		t.Fatalf("restart cooldown: %v %t", err, again)
	}
	again, err = j.enqueue(q, "reconnect", "ch1", "rec1", "rec1", "SECRET_BODY", rules, now.Add(16*time.Minute))
	if err != nil || !again {
		t.Fatalf("new window: %v %t", err, again)
	}
	diskNow := now.Add(32 * time.Minute)
	again, err = j.enqueue(q, "disk", "", "", "/top/secret/disk", "LOW", rules, diskNow)
	if err != nil || !again {
		t.Fatalf("disk open: %v %t", err, again)
	}
	again, err = j.enqueue(q, "disk", "", "", "/top/secret/disk", "LOW", rules, diskNow.Add(2*time.Hour))
	if err != nil || again {
		t.Fatalf("disk repeated without recovery: %v %t", err, again)
	}
	if err = j.diskRecovered("/top/secret/disk"); err != nil {
		t.Fatal(err)
	}
	j = newAlertJournal(dir)
	again, err = j.enqueue(q, "disk", "", "", "/top/secret/disk", "LOW", rules, diskNow.Add(3*time.Hour))
	if err != nil || !again {
		t.Fatalf("disk rearmed: %v %t", err, again)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "alert-state.json"))
	if err != nil || strings.Contains(string(raw), "SECRET_BODY") || strings.Contains(string(raw), "/top/secret/disk") {
		t.Fatalf("journal leaked messages or disk path: %v", err)
	}
	if len(j.snapshot(q)) != 4 {
		t.Fatalf("unexpected history: %+v", j.snapshot(q))
	}
}

func TestAlertAPIExcludesNotificationBodiesAndRejectsForeignOrigin(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.patchSettings(map[string]json.RawMessage{"telegram_token": json.RawMessage(`"111111111:my-secret-token"`), "telegram_chat_id": json.RawMessage(`"1234567"`)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, st, http.DefaultClient)
	defer func() { cancel(); mgr.wait() }()
	mgr.sendAlert("disk", "", "", "hidden/private/path", "PRIVATE_BODY_TOKEN=the-secret-value")
	srv := httptest.NewServer(newHandler(st, mgr, http.DefaultClient, webui.Static()))
	defer srv.Close()
	res, err := srv.Client().Get(srv.URL + "/api/alerts")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("api: %d %v", res.StatusCode, err)
	}
	for _, secret := range []string{"my-secret-token", "PRIVATE_BODY_TOKEN", "hidden/private/path"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("API leaked %s", secret)
		}
	}
	if !strings.Contains(string(raw), `"state":"pending"`) || !strings.Contains(string(raw), `"kind":"disk"`) {
		t.Fatalf("history not exposed: %s", raw)
	}
	request, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/alerts", nil)
	request.Header.Set("Origin", "https://not-local.example")
	rejected, err := srv.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	rejected.Body.Close()
	if rejected.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Origin admitted: %d", rejected.StatusCode)
	}
}

func TestChannelAlertOptOutAndProcessing(t *testing.T) {
	st, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.patchSettings(map[string]json.RawMessage{"telegram_token": json.RawMessage(`"111111111:my-secret-token"`), "telegram_chat_id": json.RawMessage(`"1234567"`), "notification_rules": json.RawMessage(`{"processing":true,"reconnect":true}`)}); err != nil {
		t.Fatal(err)
	}
	off := false
	ch := Channel{ID: "chone", URL: "https://www.twitch.tv/example", Name: "Example", Enabled: true, Quality: "best", Profile: ChannelProfile{TelegramEnabled: &off}}
	if err = st.addChannel(ch); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, st, http.DefaultClient)
	defer func() { cancel(); mgr.wait() }()
	mgr.sendAlert("reconnect", ch.ID, "rec0", "rec0", "Should not be sent")
	if len(mgr.alerts.snapshot(mgr.queue)) != 0 {
		t.Fatal("per-channel opt-out ignored")
	}
	if err = st.addRecord(Record{ID: "rec0", ChannelID: ch.ID, Name: "Channel", Status: "done", SuppressNotifications: true}); err != nil {
		t.Fatal(err)
	}
	mgr.alertProcessing("rec0", true, "")
	if len(mgr.alerts.snapshot(mgr.queue)) != 0 {
		t.Fatal("per-record opt-out ignored")
	}
	on := true
	if _, err = st.patchChannel(ch.ID, map[string]json.RawMessage{"profile": json.RawMessage(`{"telegram_enabled":true}`)}); err != nil {
		t.Fatal(err)
	}
	ch.Profile.TelegramEnabled = &on
	mgr.sendAlert("reconnect", ch.ID, "rec0", "rec0", "network lost")
	if len(mgr.alerts.snapshot(mgr.queue)) != 1 {
		t.Fatal("enabled alerts not queued")
	}
}

func TestDiskAlertChecksThresholdThenRearms(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.patchSettings(map[string]json.RawMessage{
		"telegram_token":     json.RawMessage(`"111111111:my-secret-token"`),
		"telegram_chat_id":   json.RawMessage(`"12345"`),
		"notification_rules": json.RawMessage(`{"disk_low":true,"disk_alert_gb":7}`),
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	mgr := newManager(ctx, st, http.DefaultClient)
	defer func() { cancel(); mgr.wait() }()
	gib := uint64(1 << 30)
	free := uint64(6) * gib
	space := func(string) (uint64, error) { return free, nil }
	mgr.checkDiskAlertsWith(space)
	mgr.checkDiskAlertsWith(space)
	if got := len(mgr.alerts.snapshot(mgr.queue)); got != 1 {
		t.Fatalf("disk alert duplicated: %d", got)
	}
	free = uint64(7)*gib + gib/4 // still within hysteresis, do not rearm
	mgr.checkDiskAlertsWith(space)
	free = uint64(6) * gib
	mgr.checkDiskAlertsWith(space)
	if got := len(mgr.alerts.snapshot(mgr.queue)); got != 1 {
		t.Fatalf("premature re-arm: %d", got)
	}
	free = uint64(8) * gib
	mgr.checkDiskAlertsWith(space)
	free = uint64(6) * gib
	mgr.checkDiskAlertsWith(space)
	if got := len(mgr.alerts.snapshot(mgr.queue)); got != 2 {
		t.Fatalf("did not rearm: %d", got)
	}
}

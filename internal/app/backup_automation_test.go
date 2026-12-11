package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webui"
)

func backupFixture416(t *testing.T) (*Store, *BackupAutomation) {
	t.Helper()
	root := t.TempDir()
	st, err := newStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.addChannel(Channel{ID: "channel-a", Name: "Live", URL: "https://twitch.tv/live", Quality: "best", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		rec := Record{ID: string(rune('a' + i)), Name: "Live", Status: "done", StartedAt: time.Now(), Bytes: int64(i)}
		if err = st.addRecord(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err = st.change(func(d *DiskState) error { d.Settings.TelegramToken = "VERY_PRIVATE_BOT_TOKEN"; return nil }); err != nil {
		t.Fatal(err)
	}
	return st, newBackupAutomation(root)
}

func TestBackupAutomationCreationRetentionAndRehearsal(t *testing.T) {
	st, b := backupFixture416(t)
	p := defaultBackupPolicy()
	p.Keep = 2
	p.Enabled = true
	p.Frequency = "daily"
	p.Hour = 1
	if err := b.updatePolicy(p); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	manual, err := b.createArchive(ctx, st, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.verifyFile(ctx, manual); err != nil {
		t.Fatalf("manual restore rehearsal: %v", err)
	}
	names := map[string]bool{}
	for i := 0; i < 4; i++ {
		name, e := b.createArchive(ctx, st, true)
		if e != nil {
			t.Fatal(e)
		}
		names[name] = true
		time.Sleep(time.Millisecond * 15) // stable order also within one clock second
	}
	list, err := b.list()
	if err != nil {
		t.Fatal(err)
	}
	var autos, manuals int
	for _, item := range list {
		if item.Kind == "auto" {
			autos++
		} else {
			manuals++
		}
		if _, err = b.verifyFile(ctx, item.Name); err != nil {
			t.Fatal(item.Name, err)
		}
		raw, err := os.ReadFile(filepath.Join(b.dir, item.Name))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("VERY_PRIVATE_BOT_TOKEN")) {
			t.Fatal("secret in ZIP")
		}
	}
	if autos != 2 || manuals != 1 {
		t.Fatalf("unexpected generations auto=%d manual=%d", autos, manuals)
	}
	if _, err := os.Stat(filepath.Join(b.dir, manual)); err != nil {
		t.Fatalf("manual archive was pruned: %v", err)
	}
	got := b.snapshot().Policy
	if got != p {
		t.Fatalf("settings lost %+v", got)
	}
	afterRestart := newBackupAutomation(filepath.Dir(b.file))
	if afterRestart.initErr != nil || afterRestart.snapshot().Policy != p {
		t.Fatal("policy not retained across restart")
	}
}

func TestBackupAutomationCalendarAndDurableSlot(t *testing.T) {
	_, b := backupFixture416(t)
	p := defaultBackupPolicy()
	p.Enabled = true
	p.Frequency = "daily"
	p.Hour = 22
	p.Minute = 30
	if err := b.updatePolicy(p); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 16, 22, 40, 0, 0, time.Local)
	if dueBackupSlot(p, now) == "" || dueBackupSlot(p, now.Add(-time.Hour)) != "" {
		t.Fatal("daily slot time wrong")
	}
	if !b.queueScheduled(now) || b.queueScheduled(now) {
		t.Fatal("double schedule")
	}
	reload := newBackupAutomation(filepath.Dir(b.file))
	if reload.initErr != nil || reload.queueScheduled(now) {
		t.Fatal("duplicate run after restart")
	}
	if !reload.queueScheduled(now.AddDate(0, 0, 1)) {
		t.Fatal("new day not scheduled")
	}
	weekly := p
	weekly.Frequency = "weekly"
	weekly.Weekday = int(now.Weekday())
	if dueBackupSlot(weekly, now) == "" || dueBackupSlot(weekly, now.AddDate(0, 0, 1)) != "" {
		t.Fatal("weekly weekday not applied")
	}
	weekly.Enabled = false
	if dueBackupSlot(weekly, now) != "" {
		t.Fatal("disabled schedule fired")
	}
	// Repeated local wall-clock hour on DST fallback remains the SAME date slot.
	riga, err := time.LoadLocation("Europe/Riga")
	if err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 10, 25, 3, 30, 0, 0, riga)
	other := first.Add(time.Hour)
	if first.In(riga).Day() == other.In(riga).Day() && first.In(riga).Hour() == other.In(riga).Hour() && dueBackupSlot(p, first) != dueBackupSlot(p, other) {
		t.Fatal("DST generated duplicate slot")
	}
}

func TestBackupAutomationRejectsCorruptionSymlinksAndUnknownFiles(t *testing.T) {
	st, b := backupFixture416(t)
	name, err := b.createArchive(context.Background(), st, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(b.dir, name))
	raw[len(raw)-30] ^= 0x22
	if err = os.WriteFile(filepath.Join(b.dir, name), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = b.verifyFile(context.Background(), name); err == nil {
		t.Fatal("corrupt archive passed restore rehearsal")
	}
	if _, _, err = b.archiveFile("../../state.json"); err == nil {
		t.Fatal("path traversal")
	}
	if _, _, err = b.archiveFile("auto-BAD.zip"); err == nil {
		t.Fatal("bad name")
	}
	if runtime.GOOS != "windows" {
		symlink := "auto-20261016T121000Z-1234567890abcdef.zip"
		if err = os.Symlink(filepath.Join(b.dir, name), filepath.Join(b.dir, symlink)); err != nil {
			t.Fatal(err)
		}
		if _, _, err = b.archiveFile(symlink); err == nil {
			t.Fatal("symlink followed")
		}
		if err = os.Rename(b.dir, b.dir+"-safe"); err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink(b.dir+"-safe", b.dir); err != nil {
			t.Fatal(err)
		}
		if err = b.ensureDir(); err == nil {
			t.Fatal("redirected backup root accepted")
		}
	}
}

func TestBackupAutomationAPILocalOnlyAndAsyncJob(t *testing.T) {
	st, _ := backupFixture416(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, &http.Client{})
	if m.queueErr != nil || m.backups.initErr != nil {
		t.Fatal(m.queueErr, m.backups.initErr)
	}
	b := m.backups
	completed := make(chan struct{})
	go func() { defer close(completed); m.backups.loop(ctx, m) }()
	defer func() { cancel(); <-completed }()
	handler := newHandler(st, m, m.client, webui.Static())
	do := func(method, path string, body []byte, origin string) (int, []byte) {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:8765"+path, bytes.NewReader(body))
		r.RemoteAddr = "127.0.0.1:55000"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if method == "PUT" || method == "POST" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	if code, _ := do("GET", "/api/backups/automation", nil, "https://evil.example"); code != 403 {
		t.Fatalf("foreign origin %d", code)
	}
	if code, _ := do("PUT", "/api/backups/automation", []byte(`{"enabled":true,"frequency":"hourly","hour":3,"minute":0,"weekday":1,"keep":7}`), ""); code != 400 {
		t.Fatalf("bad frequency %d", code)
	}
	if code, _ := do("PUT", "/api/backups/automation", []byte(`{"enabled":false,"frequency":"daily","hour":3,"minute":0,"weekday":1,"keep":7,"notify_failure":true,"unexpected":5}`), ""); code != 400 {
		t.Fatalf("unknown field %d", code)
	}
	p := defaultBackupPolicy()
	data, _ := json.Marshal(p)
	if code, _ := do("PUT", "/api/backups/automation", data, ""); code != 200 {
		t.Fatalf("valid policy %d", code)
	}
	if code, _ := do("POST", "/api/backups/automation/run", []byte(`{}`), "https://evil.example"); code != 403 {
		t.Fatalf("bad origin %d", code)
	}
	if code, _ := do("POST", "/api/backups/automation/run", []byte(`{}`), ""); code != 202 {
		t.Fatalf("run %d", code)
	}
	if code, _ := do("POST", "/api/backups/automation/run", []byte(`{}`), ""); code != 409 {
		t.Fatalf("concurrent run %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	var archives []BackupArchive
	for time.Now().Before(deadline) {
		archives, _ = b.list()
		running, _ := b.runStatus()
		if len(archives) == 1 && !running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(archives) != 1 {
		t.Fatalf("backup job failed: %+v", b.snapshot().Recent)
	}
	name := archives[0].Name
	if code, body := do("GET", "/api/backups/automation/download?name="+name, nil, ""); code != 200 || !bytes.HasPrefix(body, []byte("PK")) {
		t.Fatalf("download %d", code)
	}
	if code, _ := do("GET", "/api/backups/automation/download?name=../../state.json", nil, ""); code != 404 {
		t.Fatalf("unsafe download %d", code)
	}
	if code, _ := do("POST", "/api/backups/automation/verify", []byte(`{"name":"../../state.json"}`), ""); code != 400 {
		t.Fatalf("unsafe verify %d", code)
	}
	if code, _ := do("POST", "/api/backups/automation/verify", []byte(`{"name":"`+name+`"}`), ""); code != 202 {
		t.Fatalf("verify %d", code)
	}
	for time.Now().Before(deadline.Add(5 * time.Second)) {
		running, _ := b.runStatus()
		if !running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	state := b.snapshot()
	if len(state.Recent) < 2 || !state.Recent[0].Success || state.Recent[0].Action != "verify" {
		t.Fatalf("verify did not complete: %+v", state.Recent)
	}
	cancel()
}

func TestBackupAutomationFailedCreationKeepsPreviousGenerations(t *testing.T) {
	st, b := backupFixture416(t)
	name, err := b.createArchive(context.Background(), st, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.change(func(d *DiskState) error { d.Settings.PollInterval = 0; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = b.createArchive(context.Background(), st, true); err == nil {
		t.Fatal("invalid snapshot unexpectedly accepted")
	}
	if _, err = os.Stat(filepath.Join(b.dir, name)); err != nil {
		t.Fatalf("prior backup lost: %v", err)
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatal("unnecessary incomplete archive left after handled error")
		}
	}
}

func TestBackupAutomationRetryAfterFailureAndInterruptedRun(t *testing.T) {
	_, b := backupFixture416(t)
	p := defaultBackupPolicy()
	p.Enabled = true
	p.Hour = 8
	p.Minute = 0
	if err := b.updatePolicy(p); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 10, 16, 9, 0, 0, 0, time.Local)
	if !b.queueScheduled(t0) {
		t.Fatal("first attempt was not queued")
	}
	<-b.requests // emulate the worker taking the scheduled operation
	b.finish(BackupAttempt{At: t0.UTC(), Action: "scheduled", Error: "temporary failure"})
	if b.queueScheduled(t0.Add(29 * time.Minute)) {
		t.Fatal("immediate retry without cooldown")
	}
	recovered := newBackupAutomation(filepath.Dir(b.file))
	if recovered.initErr != nil {
		t.Fatal(recovered.initErr)
	}
	if !recovered.queueScheduled(t0.Add(31 * time.Minute)) {
		t.Fatal("failed scheduled run not retried after restart")
	}
	// Reboot while the second attempt was marked "running"; do not retry
	// until cooldown has passed, and cap at three attempts for this calendar day.
	recoveredAgain := newBackupAutomation(filepath.Dir(b.file))
	if recoveredAgain.queueScheduled(t0.Add(32 * time.Minute)) {
		t.Fatal("interrupted run immediately retried")
	}
	if !recoveredAgain.queueScheduled(t0.Add(62 * time.Minute)) {
		t.Fatal("interrupted run not retried")
	}
	<-recoveredAgain.requests
	recoveredAgain.finish(BackupAttempt{At: t0.Add(62 * time.Minute).UTC(), Action: "scheduled", Error: "still failed"})
	if recoveredAgain.queueScheduled(t0.Add(95 * time.Minute)) {
		t.Fatal("exceeded three attempts in one slot")
	}
	// The next local date has an independent slot.
	if !recoveredAgain.queueScheduled(t0.AddDate(0, 0, 1)) {
		t.Fatal("next-day attempt blocked")
	}
}

func TestBackupAutomationCorruptPolicyDoesNotResetSilently(t *testing.T) {
	st, b := backupFixture416(t)
	if err := os.WriteFile(b.file, []byte(`{"policy":{"enabled":true,"frequency":"daily","keep":7,"hour":99},"recent":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	broken := newBackupAutomation(filepath.Dir(b.file))
	if broken.initErr == nil {
		t.Fatal("invalid persisted policy silently accepted")
	}
	if _, err := newStore(filepath.Dir(st.file)); err != nil {
		t.Fatalf("corrupt backup schedule affected recording store: %v", err)
	}
}

func TestBackupAutomationRotationOnlyDeletesRegisteredFiles(t *testing.T) {
	st, b := backupFixture416(t)
	p := defaultBackupPolicy()
	p.Keep = 2
	if err := b.updatePolicy(p); err != nil {
		t.Fatal(err)
	}
	manual, err := b.createArchive(context.Background(), st, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(b.dir, manual))
	if err != nil {
		t.Fatal(err)
	}
	// Even a legitimate-looking auto-*.zip filename must NOT be deleted if
	// this installation did not create and register that archive.
	unregistered := "auto-20220101T000000Z-aaaaaaaaaaaaaaaa.zip"
	path := filepath.Join(b.dir, unregistered)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)
	if err = os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err = b.createArchive(context.Background(), st, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatalf("unregistered archive deleted: %v", err)
	}
	got := newBackupAutomation(filepath.Dir(b.file))
	if got.initErr != nil || len(got.snapshot().ManagedAuto) != 2 {
		t.Fatalf("automatic generations not persisted: %+v", got.snapshot())
	}
}

package mediadiag

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTailBoundsLargeErrorOutput(t *testing.T) {
	var tail Tail
	for i := 0; i < 2000; i++ {
		if _, err := tail.Write([]byte(strings.Repeat("a", 1000))); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(tail.String()); got != MaxOutput {
		t.Fatalf("kept %d instead of %d", got, MaxOutput)
	}
	if !tail.Truncated() {
		t.Fatal("lost truncation marker")
	}
	_, _ = tail.Write([]byte("last error"))
	if !strings.HasSuffix(tail.String(), "last error") {
		t.Fatal("lost latest diagnostic")
	}
}
func TestSafeArgsAndBoundedEvents(t *testing.T) {
	events := []Event{}
	ctx := WithSink(context.Background(), func(e Event) { events = append(events, e) })
	secret := "https://stream.example/stream.m3u8?token=SECRET_TOKEN"
	now := Start(ctx, "/usr/bin/ffmpeg", []string{"-nostdin", "-i", secret, "-c:v", "copy", "-f", "mp4", "/secret/password.mp4"})
	Finish(ctx, "/usr/bin/ffmpeg", now, strings.Repeat("error\n", 5000), true, errors.New("exit status 1"))
	if len(events) < 3 {
		t.Fatal("expected correlated tool events")
	}
	for _, ev := range events {
		if len([]rune(ev.Message)) > MaxOutput {
			t.Fatalf("unbounded chunk: %d", len([]rune(ev.Message)))
		}
		if strings.Contains(ev.Message, "SECRET_TOKEN") || strings.Contains(ev.Message, "/secret/password.mp4") {
			t.Fatalf("sensitive command data logged: %q", ev.Message)
		}
	}
	if time.Since(now) > time.Second {
		t.Fatal("unexpected clock")
	}
}

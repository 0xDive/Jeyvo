package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type deviceTransportFunc func(*http.Request) (*http.Response, error)

func (fn deviceTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestEventSubLateDeviceConfirmationNeverRestoresLoggedOutAccount(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	client := &http.Client{Transport: deviceTransportFunc(func(req *http.Request) (*http.Response, error) {
		text := `{"device_code":"private-device-code","user_code":"1234-ABCD","verification_uri":"https://www.twitch.tv/activate","expires_in":60,"interval":1}`
		if strings.HasSuffix(req.URL.Path, "/token") {
			once.Do(func() { close(started) })
			<-release // A slow Twitch response can arrive after Disconnect.
			text = `{"access_token":"old-token","refresh_token":"old-refresh"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(text)), Header: http.Header{}, Request: req}, nil
	})}
	dir := t.TempDir()
	svc, err := newEventSubService(dir, client)
	if err != nil {
		t.Fatal(err)
	}
	// Override real endpoints using the already-tested device flow, but use
	// a locally mocked RoundTripper: this test never contacts Twitch.
	_, err = svc.Begin(context.Background(), "abcdefghijklmnopqrstuvxy")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("device token poll did not begin")
	}
	if err := svc.Disconnect(); err != nil {
		t.Fatal(err)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(svc.file); err == nil {
			t.Fatal("stale token restored after Disconnect")
		}
		if svc.Status().Connected {
			t.Fatal("logout revoked but session reconnected")
		}
		time.Sleep(15 * time.Millisecond)
	}
}

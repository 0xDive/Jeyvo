//go:build browser_smoke

package app

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Optional system test; run with: go test -tags browser_smoke -run TestChromiumCDPIntercept
// It does NOT connect to a live Twitch account or require valid Twitch secrets.
// The page HTML is served entirely by our CDP Fetch.fulfillRequest interception.
func TestChromiumCDPIntercept(t *testing.T) {
	path := os.Getenv("JEYVO_TEST_BROWSER")
	if path == "" {
		t.Skip("set JEYVO_TEST_BROWSER")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	profile, err := os.MkdirTemp("", "jeyvo-chrome-smoke-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(profile)
	cmd := exec.CommandContext(ctx, path, "--headless=new", "--user-data-dir="+profile, "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0", "--disable-extensions", "--no-first-run", "about:blank")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	port, ws, err := waitForChromePage(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(ws)
	if u.Host != "127.0.0.1:"+strconv.Itoa(port) {
		t.Fatalf("unsafe debugger host %s", u.Host)
	}
	conn, reader, err := dialCDP(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	d := &integrityCDP{conn: conn, reader: reader, targetURL: "https://www.twitch.tv/viewername", deadline: time.Now().Add(10 * time.Second)}
	if err = d.call("Page.enable", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if err = d.call("Runtime.enable", map[string]any{}, nil); err != nil {
		t.Fatal(err)
	}
	if err = d.call("Fetch.enable", map[string]any{"patterns": []map[string]string{{"urlPattern": "*", "resourceType": "Document", "requestStage": "Request"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = d.call("Page.navigate", map[string]any{"url": d.targetURL}, nil); err != nil {
		t.Fatal(err)
	}
	if err = d.waitForDocument(); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Result struct {
			Result struct {
				Type  string `json:"type"`
				Value string `json:"value"`
			} `json:"result"`
		} `json:"result"`
	}
	if err = d.call("Runtime.evaluate", map[string]any{"expression": "new Promise(resolve => setTimeout(()=>resolve(document.title),150))", "awaitPromise": true, "returnByValue": true}, &result); err != nil {
		t.Fatal(err)
	}
	if !d.fulfilled {
		t.Fatal("CDP did not replace the Twitch document")
	}
	if !strings.Contains(result.Result.Result.Value, "Twitch Integrity") {
		j, _ := json.Marshal(result)
		t.Fatalf("injected page not visible: %s", j)
	}
	_ = filepath.Separator
}

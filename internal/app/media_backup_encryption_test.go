package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/webdav"
	"github.com/0xDive/jeyvo/internal/webui"
)

func setMediaPass419(t *testing.T) {
	t.Helper()
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", "a very long distinct media passphrase for tests 419")
	t.Setenv("JEYVO_BACKUP_PASSPHRASE_FILE", "")
}
func encryptedFixture419(t *testing.T) (*Store, string, string, []byte, string) {
	t.Helper()
	setMediaPass419(t)
	st, repo, video, original := mediaFixture418(t)
	id, err := createMediaSnapshotWithOptions(context.Background(), repo, filepath.Dir(st.file), st, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	return st, repo, video, original, id
}
func TestMediaEncryptionAndRestore(t *testing.T) {
	st, repo, video, original, id := encryptedFixture419(t)
	snapshot, err := readMediaSnapshot(repo, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Metadata.Recordings) != 1 {
		t.Fatal("expected 1 record")
	}
	raw, err := os.ReadFile(filepath.Join(repo, "snapshots", id))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(mediaManifestMagic)) || bytes.Contains(raw, []byte(filepath.Base(video))) {
		t.Fatal("manifest not encrypted")
	}
	object, _ := mediaObjectPath(repo, snapshot.Files[0].Chunks[0])
	bytesEncrypted, err := os.ReadFile(object)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(bytesEncrypted, []byte(mediaObjectMagic)) || bytes.Equal(bytesEncrypted[:minInt(len(bytesEncrypted), len(original))], original[:minInt(len(bytesEncrypted), len(original))]) {
		t.Fatal("chunk not encrypted")
	}
	if _, err := verifyMediaSnapshot(context.Background(), repo, id); err != nil {
		t.Fatal(err)
	}
	if _, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil); err == nil {
		t.Fatal("allowed switching encryption mode")
	}
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", "wrong secret but long enough")
	if _, err := readMediaSnapshot(repo, id); err == nil {
		t.Fatal("wrong pass allowed")
	}
	setMediaPass419(t)
	newData := filepath.Join(t.TempDir(), "data")
	newMedia := filepath.Join(t.TempDir(), "media")
	if err := restoreMediaSnapshot(context.Background(), repo, id, newData, newMedia); err != nil {
		t.Fatal(err)
	}
	restored, err := newStore(newData)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(restored.read().Recordings[0].Files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, payload) {
		t.Fatal("media restore corrupted")
	}
	corrupted := append([]byte(nil), bytesEncrypted...)
	corrupted[len(corrupted)-1] ^= 1
	if err := os.WriteFile(object, corrupted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyMediaSnapshot(context.Background(), repo, id); err == nil {
		t.Fatal("tampering accepted")
	}
}
func TestMediaPlainRepoDoesNotAcceptEncryption(t *testing.T) {
	st, repo, _, _ := mediaFixture418(t)
	if _, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil); err != nil {
		t.Fatal(err)
	}
	setMediaPass419(t)
	if err := checkMediaRepoMode(repo, true); err == nil {
		t.Fatal("existing repo converted unsafely")
	}
	if _, err := createMediaSnapshotWithOptions(context.Background(), repo, filepath.Dir(st.file), st, nil, true); err == nil {
		t.Fatal("existing repo converted unsafely")
	}
}
func TestMediaGCTicketAndManualSnapshot(t *testing.T) {
	st, repo, video, _ := mediaFixture418(t)
	id, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := newMediaBackups(filepath.Dir(st.file))
	if err := m.updatePolicy(MediaBackupPolicy{Repository: repo, Keep: 2}, st.read()); err != nil {
		t.Fatal(err)
	}
	// Only objects no longer referenced by ANY snapshot can be garbage.
	if err := os.WriteFile(video, []byte("a completely new media chunk"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := readMediaSnapshot(repo, id)
	if err != nil {
		t.Fatal(err)
	}
	oldChunk := first.Files[0].Chunks[0]
	if err := os.Remove(filepath.Join(repo, "snapshots", id)); err != nil {
		t.Fatal(err)
	}
	preview, err := m.previewGarbage()
	if err != nil {
		t.Fatal(err)
	}
	if preview.Files == 0 {
		t.Fatal("orphan objects not found")
	}
	if _, _, err := m.applyGarbage("wrong"); err == nil {
		t.Fatal("invalid ticket accepted")
	}
	if _, _, err := m.applyGarbage(preview.Token); err == nil {
		t.Fatal("ticket reused after rejection")
	}
	preview, err = m.previewGarbage()
	if err != nil {
		t.Fatal(err)
	}
	// Race with another repository modification must invalidate approval.
	newUnreferenced, _ := mediaObjectPath(repo, strings.Repeat("a", 64))
	if err := os.MkdirAll(filepath.Dir(newUnreferenced), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newUnreferenced, []byte("junk"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.applyGarbage(preview.Token); err == nil {
		t.Fatal("mutation after preview accepted")
	}
	if err := os.Remove(newUnreferenced); err != nil {
		t.Fatal(err)
	}
	preview, err = m.previewGarbage()
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := m.applyGarbage(preview.Token)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no garbage deleted")
	}
	path, _ := mediaObjectPath(repo, oldChunk)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan chunk still exists: %v", err)
	}
	if _, err := m.previewGarbage(); err != nil {
		t.Fatal(err)
	}
}
func TestMediaSchedulePersistsAndOnlyRotatesAutomatic(t *testing.T) {
	st, repo, _, _ := mediaFixture418(t)
	manual, err := createMediaSnapshot(context.Background(), repo, filepath.Dir(st.file), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := newMediaBackups(filepath.Dir(st.file))
	if err := m.updatePolicy(MediaBackupPolicy{Repository: repo, Enabled: true, Frequency: "daily", Hour: 3, Keep: 2}, st.read()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 16, 4, 2, 0, 0, time.Local)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.scheduleOnce(ctx, st, now)
	for i := 0; i < 150; i++ {
		m.mu.Lock()
		run := m.running
		count := len(m.schedule.AutoSnapshots)
		m.mu.Unlock()
		if !run && count > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	s := m.status()
	if s.Running || len(s.Attempts) != 1 || s.Attempts[0].Status != "success" {
		t.Fatalf("scheduler state: %+v", s)
	}
	m.scheduleOnce(ctx, st, now)
	if got := len(m.status().Attempts); got != 1 {
		t.Fatalf("duplicate slot, %d attempts", got)
	}
	newer := newMediaBackups(filepath.Dir(st.file))
	if len(newer.schedule.AutoSnapshots) != 1 || len(newer.schedule.Attempts) != 1 {
		t.Fatal("scheduler not persisted")
	}
	if err := newer.recordAutoSnapshotAndRotate(repo, "media-20261018T050000Z-1111111111111111.json", 2); err != nil {
		t.Fatal(err)
	}
	if err := newer.recordAutoSnapshotAndRotate(repo, "media-20261019T050000Z-2222222222222222.json", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, "snapshots", manual)); err != nil {
		t.Fatal("manual snapshot deleted", err)
	}
}
func TestMediaWebDAVHTTPSRoundTrip(t *testing.T) {
	_, repo, _, _, id := encryptedFixture419(t)
	remote := map[string][]byte{}
	var mu sync.Mutex
	uploaded := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dav" {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/dav/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(201)
		case http.MethodPut:
			if _, exists := remote[path]; exists {
				w.WriteHeader(412)
				return
			}
			b, _ := io.ReadAll(io.LimitReader(r.Body, mediaSnapshotLimit+512))
			remote[path] = b
			uploaded++
			w.WriteHeader(201)
		case http.MethodGet:
			b, exists := remote[path]
			if !exists {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(b)
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	url := server.URL + "/dav"
	if _, err := webdav.NewClient("http://invalid.example/dav", nil); err == nil {
		t.Fatal("http not blocked")
	}
	if err := syncMediaWebDAVWithClient(context.Background(), repo, id, url, server.Client()); err != nil {
		t.Fatal(err)
	}
	first := uploaded
	if err := syncMediaWebDAVWithClient(context.Background(), repo, id, url, server.Client()); err != nil {
		t.Fatal(err)
	}
	if uploaded != first {
		t.Fatalf("same objects uploaded again: %d vs %d", uploaded, first)
	}
	fresh := filepath.Join(t.TempDir(), "new-repo")
	if err := fetchMediaWebDAVWithClient(context.Background(), fresh, id, url, server.Client()); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyMediaSnapshot(context.Background(), fresh, id); err != nil {
		t.Fatal(err)
	}
	restoredData := filepath.Join(t.TempDir(), "new-data")
	restoredMedia := filepath.Join(t.TempDir(), "new-media")
	if err := restoreMediaSnapshot(context.Background(), fresh, id, restoredData, restoredMedia); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	for key := range remote {
		if strings.HasPrefix(key, "objects/") {
			remote[key] = []byte("tampered")
			break
		}
	}
	mu.Unlock()
	if err := syncMediaWebDAVWithClient(context.Background(), repo, id, url, server.Client()); err == nil {
		t.Fatal("remote tampering not detected")
	}
}
func TestMediaCryptoSaltUnique(t *testing.T) {
	_, repo, _, _, id := encryptedFixture419(t)
	first, err := os.ReadFile(filepath.Join(repo, "snapshots", id))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := readMediaSnapshot(repo, id)
	if err != nil {
		t.Fatal(err)
	}
	c, err := openMediaCodec(repo, false, false)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := c.EncodeSnapshot(id, []byte(`{"safe":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(encoded[:len(mediaManifestMagic)+12], first[:len(mediaManifestMagic)+12]) {
		t.Fatal("nonce reused")
	}
	if len(snap.Files) == 0 {
		t.Fatal("missing snapshot files")
	}
	sum := sha256.Sum256([]byte("test"))
	if _, err := c.DecodeObject(fmt.Sprintf("%x", sum), []byte("bad")); err == nil {
		t.Fatal("bad AEAD tag accepted")
	}
	// JSON contents are encrypted, not just referenced objects.
	var data map[string]any
	if err := json.Unmarshal(first, &data); err == nil {
		t.Fatal("encrypted manifest parses as JSON")
	}
}

func TestMediaAPIConfigAndGCOrigin(t *testing.T) {
	st, repo, _, _ := mediaFixture418(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, &http.Client{})
	h := newHandler(st, m, m.client, webui.Static())
	call := func(method, path, body, origin string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:8765"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:55667"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, _ := call("POST", "/api/backups/media/gc/preview", "{}", "https://evil.invalid"); code != 403 {
		t.Fatal("foreign origin permitted")
	}
	if code, _ := call("PUT", "/api/backups/media", `{"repository":"/tmp","webdav_url":"http://bad.example"}`, ""); code != 400 {
		t.Fatal("insecure WebDAV accepted")
	}
	policy := MediaBackupPolicy{Repository: repo, Keep: 7, Frequency: "daily", Hour: 3, Minute: 0}
	raw, _ := json.Marshal(policy)
	if code, msg := call("PUT", "/api/backups/media", string(raw), ""); code != 200 {
		t.Fatalf("policy save: %d %s", code, msg)
	}
	if code, msg := call("POST", "/api/backups/media/gc/preview", "{}", ""); code != 409 {
		t.Fatalf("missing repo should reject preview, got %d %s", code, msg)
	}
	if code, _ := call("POST", "/api/backups/media/gc/apply", `{"token":"wrong"}`, ""); code != 409 {
		t.Fatal("unconfirmed GC applied")
	}
}

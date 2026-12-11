package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/0xDive/jeyvo/internal/webdav"
	"github.com/0xDive/jeyvo/internal/webui"
)

const secret417 = "this_is_a_very_long_private_backup_passphrase_417"

func TestPBKDF2KnownSHA256Vector(t *testing.T) {
	got := hex.EncodeToString(pbkdf2Backup("password", []byte("salt"), 1))
	if got != "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b" {
		t.Fatalf("wrong KDF: %s", got)
	}
}

func TestEncryptedBackupRoundTripAndCorruption(t *testing.T) {
	st, old := createBackupFixture415(t)
	_ = st
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", secret417)
	sealed, err := encryptBackupZIP(old, secret417)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("twitch.tv")) || bytes.Contains(sealed, []byte("rec-001")) || bytes.Contains(sealed, []byte("MY_VERY_SECRET_TG_TOKEN")) {
		t.Fatal("unencrypted data leaked")
	}
	b, err := parseAnyBackup(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if b.Manifest.Recordings != 125 || b.Manifest.Channels != 1 {
		t.Fatalf("records missing %+v", b.Manifest)
	}
	duplicate, err := encryptBackupZIP(old, secret417)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(duplicate, sealed) {
		t.Fatal("nonce/salt reused")
	}
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", "this_is_the_wrong_password_417")
	if _, err = parseAnyBackup(sealed); err == nil {
		t.Fatal("wrong password accepted")
	}
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", secret417)
	corrupted := append([]byte(nil), sealed...)
	corrupted[len(corrupted)-1] ^= 1
	if _, err = parseAnyBackup(corrupted); err == nil {
		t.Fatal("corrupt tag accepted")
	}
	corrupted = append([]byte(nil), sealed...)
	corrupted[12] ^= 1
	if _, err = parseAnyBackup(corrupted); err == nil {
		t.Fatal("tampered salt/header accepted")
	}
	corrupted = append([]byte(nil), sealed...)
	corrupted[8] = 255
	if _, err = parseAnyBackup(corrupted); err == nil {
		t.Fatal("tampered PBKDF rounds accepted")
	}
	if _, err = decryptBackupZIP(sealed[:5], secret417); err == nil {
		t.Fatal("truncated archive accepted")
	}
}

func TestEncryptedBackupOfflineRestorationAndNoKeyPersistence(t *testing.T) {
	st, _ := createBackupFixture415(t)
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", secret417)
	src := filepath.Join(t.TempDir(), "backup.jvbak")
	if err := writeBackupFile(src, st); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(backupSealMagic)) {
		t.Fatal("CLI did not seal")
	}
	dest := filepath.Join(t.TempDir(), "restored")
	if err = runBackupCommand(dest, "", src); err != nil {
		t.Fatal(err)
	}
	restored, err := newStore(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.read().Recordings) != 125 {
		t.Fatal("lost history")
	}
	if err = runBackupCommand(dest, "", src); err == nil {
		t.Fatal("unsafe overwrite of previous restore")
	}
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", "invalid_long_password_123456")
	if err = runBackupCommand(filepath.Join(t.TempDir(), "wrong"), "", src); err == nil {
		t.Fatal("restore with wrong key worked")
	}
}

func TestEncryptedAutomationLegacyAndMirror(t *testing.T) {
	st, b := backupFixture416(t)
	mirror := filepath.Join(t.TempDir(), "detached-volume", "jeyvo")
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", secret417)
	policy := defaultBackupPolicy()
	policy.Encrypt = true
	policy.MirrorDirectory = mirror
	policy.Keep = 2
	if err := b.updatePolicy(policy); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		name, err := b.createArchive(context.Background(), st, true)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, ".jvbak") {
			t.Fatal("archive extension", name)
		}
		file, err := os.ReadFile(filepath.Join(b.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		copied, err := os.ReadFile(filepath.Join(mirror, name))
		if err != nil {
			t.Fatal(err)
		}
		if sha256.Sum256(file) != sha256.Sum256(copied) {
			t.Fatal("wrong mirror checksum")
		}
		if _, err = b.verifyFile(context.Background(), name); err != nil {
			t.Fatal(err)
		}
	}
	list, err := b.list()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || !list[0].Encrypted || !list[1].Encrypted {
		t.Fatalf("bad retention: %+v", list)
	}
	entries, err := os.ReadDir(mirror)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("should NOT rotate external backups: %d", len(entries))
	}
	policyRaw, err := os.ReadFile(b.file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(policyRaw, []byte(secret417)) {
		t.Fatal("passphrase saved in JSON")
	}
	reloaded := newBackupAutomation(filepath.Dir(b.file))
	if reloaded.initErr != nil || reloaded.snapshot().Policy.MirrorDirectory != mirror {
		t.Fatal("policy reset", reloaded.initErr)
	}
	// File replacement must not overwrite an existing destination.
	name := list[0].Name
	f, _, err := b.archiveFile(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = mirrorToDirectory(context.Background(), f, name, mirror, filepath.Dir(b.file)); err == nil {
		t.Fatal("existing mirror overwritten")
	}
}

func TestFailedMirrorDoesNotRotatePreviousGenerations(t *testing.T) {
	st, b := backupFixture416(t)
	policy := defaultBackupPolicy()
	policy.Keep = 2
	if err := b.updatePolicy(policy); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := b.createArchive(context.Background(), st, true); err != nil {
			t.Fatal(err)
		}
	}
	// The backup target may vanish between configuration and creation.
	bad := filepath.Join(b.dir, "inside-existing-data")
	b.mu.Lock()
	b.state.Policy.MirrorDirectory = bad
	b.mu.Unlock()
	name, err := b.createArchive(context.Background(), st, true)
	if err == nil || name == "" {
		t.Fatal("missing mirror failure / local copy")
	}
	list, err := b.list()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("old backups rotated on mirror failure: %d", len(list))
	}
	if _, err = os.Stat(filepath.Join(b.dir, name)); err != nil {
		t.Fatalf("new local backup lost: %v", err)
	}
}

func TestBackupMirrorPathAndWebDAVValidation(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"relative/path", root, filepath.Join(root, "subdir")} {
		if err := validMirrorDestination(bad, root); err == nil {
			t.Fatalf("accepted forbidden mirror %q", bad)
		}
	}
	if runtime.GOOS != "windows" {
		parent := filepath.Join(t.TempDir(), "symlink")
		if err := os.Symlink(t.TempDir(), parent); err != nil {
			t.Fatal(err)
		}
		if err := validMirrorDestination(filepath.Join(parent, "backups"), root); err == nil {
			t.Fatal("accepted symlink parent")
		}
	}
	for _, bad := range []string{"http://example.com/dav/", "https://u:p@example.com/dav/", "https://example.com/dav?key=x", "https://example.com/../private/", "ftp://example.com/"} {
		if err := webdav.ValidateFolder(bad); err == nil {
			t.Fatalf("accepted WebDAV URL %s", bad)
		}
	}
	p := defaultBackupPolicy()
	p.WebDAVURL = "https://example.com/dav/"
	if err := validateBackupPolicy(p); err == nil {
		t.Fatal("allowed WebDAV without encryption")
	}
}

func TestBackupEncryptedWebDAVReplicationAndMismatch(t *testing.T) {
	source, err := encryptBackupZIP([]byte("PK-mock-zip-bytes"), secret417)
	if err != nil {
		t.Fatal(err)
	}
	name := "auto-20261016T130001Z-0123456789abcdef.jvbak"
	var mu sync.Mutex
	objects := map[string][]byte{}
	tamper := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "backupbot" || pass != "APP_PASSWORD" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			if _, exists := objects[r.URL.Path]; exists {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			if r.Header.Get("If-None-Match") != "*" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			contents, _ := io.ReadAll(r.Body)
			objects[r.URL.Path] = contents
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			payload, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			if tamper {
				_, _ = w.Write([]byte("corrupted"))
			} else {
				_, _ = w.Write(payload)
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	folder := server.URL + "/dav/jeyvo/"
	// httptest uses a local test CA; the production path always uses normal TLS verification.
	if err := mirrorToWebDAV(context.Background(), source, folder, name, "backupbot", "APP_PASSWORD", server.Client()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]byte(nil), objects["/dav/jeyvo/"+name]...)
	mu.Unlock()
	if !bytes.Equal(got, source) {
		t.Fatal("remote ciphertext different")
	}
	if err := mirrorToWebDAV(context.Background(), source, folder, name, "backupbot", "APP_PASSWORD", server.Client()); err == nil {
		t.Fatal("overwrote WebDAV destination")
	}
	mu.Lock()
	delete(objects, "/dav/jeyvo/"+name)
	tamper = true
	mu.Unlock()
	if err := mirrorToWebDAV(context.Background(), source, folder, name, "backupbot", "APP_PASSWORD", server.Client()); err == nil {
		t.Fatal("WebDAV GET checksum mismatch ignored")
	}
}

func TestBackupSealedPreviewAndDownloadAPI(t *testing.T) {
	st, _ := backupFixture416(t)
	t.Setenv("JEYVO_BACKUP_PASSPHRASE", secret417)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newManager(ctx, st, &http.Client{})
	if m.queueErr != nil {
		t.Fatal(m.queueErr)
	}
	handler := newHandler(st, m, m.client, webui.Static())
	call := func(method, path, mime string, raw []byte, origin string) (int, []byte) {
		req := httptest.NewRequest(method, "http://127.0.0.1:8765"+path, bytes.NewReader(raw))
		req.RemoteAddr = "127.0.0.1:50000"
		if mime != "" {
			req.Header.Set("Content-Type", mime)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code, w.Body.Bytes()
	}
	status, download := call("GET", "/api/backups/export?encrypted=1", "", nil, "")
	if status != 200 || !bytes.HasPrefix(download, []byte(backupSealMagic)) {
		t.Fatalf("encrypted export %d", status)
	}
	status, _ = call("POST", "/api/backups/preview", "application/octet-stream", download, "https://evil.example")
	if status != 403 {
		t.Fatalf("foreign origin allowed: %d", status)
	}
	status, result := call("POST", "/api/backups/preview", "application/octet-stream", download, "")
	if status != 200 || !bytes.Contains(result, []byte("token")) {
		t.Fatalf("encrypted import preview failed %d %s", status, result)
	}
	status, body := call("GET", "/api/backups/automation", "", nil, "")
	if status != 200 {
		t.Fatalf("backup API %d", status)
	}
	var state map[string]any
	if err := json.Unmarshal(body, &state); err != nil {
		t.Fatal(err)
	}
	if state["key_ready"] != true {
		t.Fatal("key_ready missing")
	}
	if bytes.Contains(body, []byte(secret417)) {
		t.Fatal("key in API response")
	}
}

func TestBackupCopyOnDriveWithoutHardlinks(t *testing.T) {
	root := t.TempDir()
	temp := filepath.Join(root, ".ready.part")
	dest := filepath.Join(root, "ready.jvbak")
	if err := os.WriteFile(temp, []byte("encrypted-ciphertext-test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyMirrorWithoutHardlink(temp, dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "encrypted-ciphertext-test" {
		t.Fatal("copy corrupted")
	}
	if err := copyMirrorWithoutHardlink(temp, dest); err == nil {
		t.Fatal("existing copy overwritten")
	}
	got, err = os.ReadFile(dest)
	if err != nil || string(got) != "encrypted-ciphertext-test" {
		t.Fatal("existing copy changed")
	}
}

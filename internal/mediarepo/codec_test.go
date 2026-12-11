package mediarepo

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func passphrase() (string, error) { return "a-long-passphrase-for-the-media-repository", nil }

func TestPlainRepositoryDoesNotRequirePassphrase(t *testing.T) {
	repo := t.TempDir()
	codec, err := Open(repo, false, true, nil)
	if err != nil || codec.Encrypted() {
		t.Fatalf("plain repository: %v", err)
	}
	plain := []byte("plain media")
	digest := fmt.Sprintf("%x", sha256.Sum256(plain))
	encoded, err := codec.EncodeObject(digest, plain)
	if err != nil || !bytes.Equal(encoded, plain) {
		t.Fatal("plain encoding changed bytes", err)
	}
	decoded, err := codec.DecodeObject(digest, encoded)
	if err != nil || !bytes.Equal(decoded, plain) {
		t.Fatal("plain decoding changed bytes", err)
	}
	if err := CheckMode(repo, true); err == nil {
		t.Fatal("allowed conversion of a plain repository to encrypted")
	}
}

func TestEncryptedRepositoryReopensAndAuthenticates(t *testing.T) {
	repo := t.TempDir()
	codec, err := Open(repo, true, true, passphrase)
	if err != nil || !codec.Encrypted() {
		t.Fatalf("encrypted repository: %v", err)
	}
	plain := []byte("test video payload")
	digest := fmt.Sprintf("%x", sha256.Sum256(plain))
	stored, err := codec.EncodeObject(digest, plain)
	if err != nil || !bytes.HasPrefix(stored, []byte(ObjectMagic)) || bytes.Contains(stored, plain) {
		t.Fatal("plaintext leaked", err)
	}
	manifest, err := codec.EncodeSnapshot("abc", []byte(`{"value":true}`))
	if err != nil || !bytes.HasPrefix(manifest, []byte(ManifestMagic)) {
		t.Fatal("invalid encrypted snapshot", err)
	}
	reopened, err := Open(repo, false, false, passphrase)
	if err != nil || !reopened.Encrypted() {
		t.Fatalf("reopen: %v", err)
	}
	recovered, err := reopened.DecodeObject(digest, stored)
	if err != nil || !bytes.Equal(recovered, plain) {
		t.Fatal("recovered object differs", err)
	}
	if _, err := reopened.DecodeSnapshot("wrong", manifest); err == nil {
		t.Fatal("snapshot ID was not authenticated")
	}
	if _, err := reopened.DecodeObject("wrong-digest", stored); err == nil {
		t.Fatal("object digest was not authenticated")
	}
	if _, err := Open(repo, false, false, func() (string, error) { return "a-different-long-secret-password", nil }); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestRepositoryConfigRejectsUnknownFieldsAndSymlinks(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(ConfigPath(repo), []byte(`{"format":"jeyvo-media-repository-1","mode":"plain","unknown":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckMode(repo, false); err == nil {
		t.Fatal("unknown repository config field accepted")
	}
	if err := os.Remove(ConfigPath(repo)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "real.json"), []byte(`{"format":"jeyvo-media-repository-1","mode":"plain"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", ConfigPath(repo)); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	if err := CheckMode(repo, false); err == nil {
		t.Fatal("symlink config accepted")
	}
}

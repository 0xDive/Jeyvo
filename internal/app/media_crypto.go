package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/mediarepo"
)

// The application handles repository location and filesystem safety.
// The on-disk format and AEAD encryption belong to internal/mediarepo.
const (
	mediaRepoConfigFile = mediarepo.ConfigFile
	mediaObjectMagic    = mediarepo.ObjectMagic
	mediaManifestMagic  = mediarepo.ManifestMagic
)

type mediaCodec = mediarepo.Codec

func mediaRepoConfigPath(repo string) string { return mediarepo.ConfigPath(repo) }
func checkMediaRepoMode(repo string, encrypted bool) error {
	return mediarepo.CheckMode(repo, encrypted)
}
func openMediaCodec(repo string, wantEncrypted bool, create bool) (*mediaCodec, error) {
	return mediarepo.Open(repo, wantEncrypted, create, backupPassphrase)
}

func readMediaChunkWithCodec(repo, digest string, c *mediaCodec) ([]byte, error) {
	path, err := mediaObjectPath(repo, digest)
	if err != nil {
		return nil, err
	}
	if err := noSymlinkAncestors(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > mediaChunkBytes+128 {
		return nil, errors.New("некорректный объект хранилища")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, mediaChunkBytes+129))
	if err != nil {
		return nil, err
	}
	return c.DecodeObject(digest, raw)
}
func lockMediaRepository(repo string) (func(), error) {
	if err := noSymlinkAncestors(repo); err != nil {
		return nil, err
	}
	file := filepath.Join(repo, ".jeyvo-writer.lock")
	fd, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("репозиторий занят другой операцией (или остался lock после сбоя): %w", err)
	}
	_, _ = fd.WriteString(fmt.Sprintf("pid=%d\n", os.Getpid()))
	_ = fd.Close()
	return func() { _ = os.Remove(file) }, nil
}
func isMediaWritingFile(path string) bool { return strings.HasPrefix(filepath.Base(path), ".writing-") }

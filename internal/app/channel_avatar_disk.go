package app

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const maxStoredAvatar = 1024 * 1024

// The on-disk cache holds only validated public image bytes. The filename is
// a hash of a validated platform:login cache key, never a user-supplied path.
func (a *channelAvatarCache) storedAvatarPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(a.cacheDir, hex.EncodeToString(sum[:])+".img")
}

func avatarMime(data []byte) string {
	switch mime := http.DetectContentType(data); mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return mime
	default:
		return ""
	}
}

// Read a last-good image even if the provider is now unavailable. Old images
// are revalidated soon but preserved across failed refreshes.
func (a *channelAvatarCache) readStoredAvatar(key string) (avatarValue, bool) {
	if a.cacheDir == "" {
		return avatarValue{}, false
	}
	path := a.storedAvatarPath(key)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxStoredAvatar {
		return avatarValue{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > maxStoredAvatar {
		return avatarValue{}, false
	}
	mime := avatarMime(data)
	if mime == "" {
		return avatarValue{}, false
	}
	until := time.Now().Add(30 * time.Second)
	if age := time.Since(info.ModTime()); age >= 0 && age < 6*time.Hour {
		until = time.Now().Add(6*time.Hour - age)
	}
	return avatarValue{data: data, contentType: mime, until: until}, true
}

func (a *channelAvatarCache) storeAvatar(key string, image avatarValue) {
	if a.cacheDir == "" || len(image.data) == 0 || len(image.data) > maxStoredAvatar || avatarMime(image.data) != image.contentType {
		return
	}
	if err := os.MkdirAll(a.cacheDir, 0700); err != nil {
		return
	}
	// Use a unique temporary file and rename to prevent partial cache entries.
	f, err := os.CreateTemp(a.cacheDir, ".avatar-*")
	if err != nil {
		return
	}
	tempName := f.Name()
	defer os.Remove(tempName)
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return
	}
	_, err = f.Write(image.data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return
	}
	_ = os.Rename(tempName, a.storedAvatarPath(key)) // best-effort cache; original image remains in memory
}

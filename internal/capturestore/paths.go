// Package capturestore owns durable HLS capture files, checkpoints,
// recovery, and read-only publication of committed source inodes.
// It does not know about recording history, HTTP handlers, or Twitch.
package capturestore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Part is the storage-only projection of an application recording part.
type Part struct {
	Path           string
	Bytes          int64
	Duration       float64
	BoundaryReason string
}

// WorkDir is the historical per-record directory. Changing it would break
// resumable recordings, so keep it stable independent of the app package.
func WorkDir(stem string) string {
	return filepath.Join(filepath.Dir(stem), ".jeyvo", filepath.Base(stem))
}

func SourceExtension(path string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSuffix(path, ".part")))
	switch ext {
	case ".ts", ".mp4", ".aac":
		return ext
	}
	return ""
}

func IsTransportStream(path string) bool {
	return strings.HasSuffix(path, ".ts") || strings.HasSuffix(path, ".ts.part")
}

func TSPath(stem string, index int) string {
	return filepath.Join(WorkDir(stem), fmt.Sprintf("part-%04d.ts.part", index))
}

// FindPending refuses ambiguous containers instead of guessing which source
// belongs to an active capture after a crash or rendition change.
func FindPending(stem string, index int) (string, error) {
	if !filepath.IsAbs(stem) || index < 1 || index > 9999 {
		return "", errors.New("invalid capture identity")
	}
	var pending string
	for _, ext := range []string{".ts", ".mp4", ".aac"} {
		path := filepath.Join(WorkDir(stem), fmt.Sprintf("part-%04d%s.part", index, ext))
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !st.Mode().IsRegular() {
			return "", errors.New("unsafe pending capture source")
		}
		if pending != "" {
			return "", errors.New("ambiguous pending capture containers")
		}
		pending = path
	}
	return pending, nil
}

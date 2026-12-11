package capturestore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Published source is another name for the exact same inode, not a copy.
// The format is the actual capture container, never a transcoded output.
func PublishedSourcePath(stem string, partIndex int, ext string) string {
	if strings.HasSuffix(stem, ".audio") {
		// One recording directory, distinct original audio and video tracks.
		// The source is still one hard link to the native capture writer.
		return filepath.Join(strings.TrimSuffix(stem, ".audio")+" - sources", fmt.Sprintf("source %02d.audio%s", partIndex, ext))
	}
	return filepath.Join(stem+" - sources", fmt.Sprintf("source %02d%s", partIndex, ext))
}
func PublishedTSPath(stem string, partIndex int) string {
	return PublishedSourcePath(stem, partIndex, ".ts")
}

// PublishCommittedSource supports MPEG-TS and fMP4. A file becomes
// visible only when a durable V2 segment checkpoint exists, and publication
// errors never stop the recorder or overwrite another recording's source.
func PublishCommittedSource(stem string, partIndex int, pendingPath string) (string, error) {
	ext := SourceExtension(pendingPath)
	if !filepath.IsAbs(stem) || partIndex < 1 || partIndex > 9999 || (ext == "" || (ext == ".aac" && !strings.HasSuffix(stem, ".audio"))) ||
		filepath.Clean(pendingPath) != filepath.Join(WorkDir(stem), fmt.Sprintf("part-%04d%s.part", partIndex, ext)) {
		return "", errors.New("unexpected live source path")
	}
	src, err := os.Lstat(pendingPath)
	if err != nil {
		return "", err
	}
	if !src.Mode().IsRegular() {
		return "", errors.New("capture source must be a regular file")
	}
	checkpoint, err := Load(pendingPath)
	if err != nil {
		return "", err
	}
	if checkpoint.Version != 2 || checkpoint.Bytes <= 0 || checkpoint.Bytes > src.Size() ||
		(ext == ".ts" && (checkpoint.Bytes < 188 || checkpoint.Bytes%188 != 0)) {
		return "", errors.New("source has no valid committed prefix")
	}
	f, err := os.Open(pendingPath)
	if err != nil {
		return "", err
	}
	opened, statErr := f.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(src, opened) {
		f.Close()
		return "", errors.New("capture source changed while opening")
	}
	err = ValidateTail(f, checkpoint)
	if err == nil && ext == ".mp4" {
		if checkpoint.InitBytes == 0 {
			err = errors.New("fMP4 source has no authenticated init checkpoint")
		}
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	target := PublishedSourcePath(stem, partIndex, ext)
	folder := filepath.Dir(target)
	if err = os.MkdirAll(folder, 0750); err != nil {
		return "", err
	}
	dir, err := os.Lstat(folder)
	if err != nil {
		return "", err
	}
	if !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("source publication folder must not be a symlink")
	}
	if dst, e := os.Lstat(target); e == nil {
		if dst.Mode().IsRegular() && os.SameFile(src, dst) {
			return target, nil
		}
		return "", errors.New("visible source path belongs to another file")
	} else if !os.IsNotExist(e) {
		return "", e
	}
	if err = os.Link(pendingPath, target); err != nil {
		if dst, e := os.Lstat(target); e == nil && dst.Mode().IsRegular() && os.SameFile(src, dst) {
			return target, nil
		}
		return "", err
	}
	if h, e := os.Open(folder); e == nil {
		_ = h.Sync()
		_ = h.Close()
	}
	return target, nil
}

// Compatibility function for callers/tests that explicitly operate on TS.
func PublishCommittedTS(stem string, partIndex int, pendingPath string) (string, error) {
	if SourceExtension(pendingPath) != ".ts" {
		return "", errors.New("expected TS source")
	}
	return PublishCommittedSource(stem, partIndex, pendingPath)
}

// IsPublishedSource verifies that the visible file still names the same inode.
func IsPublishedSource(stem string, index int, path string) bool {
	if !filepath.IsAbs(stem) {
		return false
	}
	ext := SourceExtension(path)
	if ext == "" {
		return false
	}
	expected := filepath.Join(WorkDir(stem), fmt.Sprintf("part-%04d%s.part", index, ext))
	if filepath.Clean(path) != expected && filepath.Clean(path) != strings.TrimSuffix(expected, ".part") {
		return false
	}
	src, err := os.Lstat(path)
	if err != nil || !src.Mode().IsRegular() {
		return false
	}
	dest, err := os.Lstat(PublishedSourcePath(stem, index, ext))
	return err == nil && dest.Mode().IsRegular() && os.SameFile(src, dest)
}

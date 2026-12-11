package app

import (
	"fmt"
	"os"
	"path/filepath"
)

// activePublishedAudioPath authorizes an audio .part by its EXACT expected
// alias and work-file identity; paths supplied by an API caller never enter
// this function. The caller additionally verifies the checkpoint and inode.
func activePublishedAudioPath(rec Record, alias string) string {
	if rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) {
		return ""
	}
	if rec.Status != "recording" && rec.Status != "interrupted" && rec.Status != "finalizing" {
		return ""
	}
	name := filepath.Base(alias)
	var n int
	var ext string
	if _, err := fmt.Sscanf(name, "source %d.audio%s", &n, &ext); err != nil || n < 1 || n > 9999 {
		return ""
	}
	if ext != ".ts" && ext != ".mp4" && ext != ".aac" {
		return ""
	}
	stem := rec.OutputStem + ".audio"
	if filepath.Clean(alias) != publishedCaptureSourcePath(stem, n, ext) {
		return ""
	}
	return filepath.Join(workDirFor(stem), fmt.Sprintf("part-%04d%s.part", n, ext))
}

// Only a checkpointed audio capture with an existing, same-inode visible link
// qualifies as a live audio source. No large file is copied or reopened for
// writing, and this method cannot create a new untrusted history entry.
func currentCommittedAudioSource(stem string, partIndex int) (Part, bool) {
	for _, ext := range []string{".ts", ".mp4", ".aac"} {
		path := filepath.Join(workDirFor(stem+".audio"), fmt.Sprintf("part-%04d%s.part", partIndex, ext))
		cp, err := loadSegmentCheckpoint(path)
		if err != nil || cp.Version != 2 || cp.Bytes <= 0 {
			continue
		}
		stat, err := os.Lstat(path)
		if err != nil || !stat.Mode().IsRegular() || cp.Bytes > stat.Size() {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		err = validateCheckpointTail(f, cp)
		_ = f.Close()
		if err != nil {
			continue
		}
		if visible, ok := verifiedPublishedSource(stem+".audio", partIndex, Part{Path: path, Bytes: cp.Bytes, Duration: cp.Duration}); ok {
			return visible, true
		}
	}
	return Part{}, false
}

func sourceAudioOriginal(stem string, partIndex int, part Part) Part {
	if v, ok := verifiedPublishedSource(stem+".audio", partIndex, part); ok {
		return v
	}
	return part
}
func sourceVideoOriginal(stem string, partIndex int, part Part) Part {
	if v, ok := verifiedPublishedSource(stem, partIndex, part); ok {
		return v
	}
	return part
}

func originalSourceAlreadyRegistered(items []Part, item Part) bool {
	for _, existing := range items {
		if sameFilePath(existing.Path, item.Path) {
			return true
		}
		a, ea := os.Lstat(existing.Path)
		b, eb := os.Lstat(item.Path)
		if ea == nil && eb == nil && a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) {
			return true
		}
	}
	return false
}

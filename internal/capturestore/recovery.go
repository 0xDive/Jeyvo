package capturestore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RecoverPersistedPart publishes only a verified, sealed capture file.
// A present checkpoint is authoritative: even an otherwise well-formed media
// stream must never bypass a damaged or outdated checkpoint.
func RecoverPersistedPart(path string) (string, error) {
	if !strings.HasSuffix(path, ".part") {
		return path, nil
	}
	_, err := os.Lstat(CheckpointPath(path))
	if err == nil {
		return RepairTempFile(path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return path, err
	}
	// Older captures predate checkpoints. They may be recovered only if the
	// entire file is structurally complete (not merely a valid prefix).
	return RepairLegacyPart(path)
}

// RepairLegacyPart recovers complete pre-checkpoint TS/fMP4 parts. Its output
// is created without replacing an existing file, including when another
// process creates the final name while the input is being validated.
// No invalid or ambiguous input is truncated or deleted.
func RepairLegacyPart(path string) (string, error) {
	if !strings.HasSuffix(path, ".part") {
		return path, nil
	}
	st, err := os.Lstat(path)
	if err != nil {
		return path, err
	}
	if !st.Mode().IsRegular() {
		return path, errors.New("unsafe legacy capture source")
	}
	target := strings.TrimSuffix(path, ".part")
	if _, err := os.Lstat(target); err == nil {
		return path, errors.New("complete media part already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return path, err
	}
	f, err := os.Open(path)
	if err != nil {
		return path, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		_ = f.Close()
		return path, errors.New("legacy source changed while opening")
	}
	switch strings.ToLower(filepath.Ext(target)) {
	case ".ts":
		err = CheckTSPacketsSized(f, opened.Size())
	case ".mp4":
		err = CheckMP4BoxesSized(f, opened.Size())
	default:
		err = errors.New("unsupported legacy capture format")
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return path, fmt.Errorf("invalid legacy capture: %w", err)
	}
	current, err := os.Lstat(path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(st, current) {
		return path, errors.New("legacy source changed during verification")
	}
	if err := publishRecoveredPart(path, target); err != nil {
		return path, err
	}
	return target, nil
}

// FindRecoveredParts reconciles the persisted list with sealed files in the
// recording's work directory. Damaged .part files remain untouched for manual
// inspection. A corrupted checkpoint is never bypassed by legacy recovery.
func FindRecoveredParts(stem string, listed []Part) []Part {
	found := make(map[string]Part, len(listed))
	add := func(part Part) {
		path := part.Path
		if path == "" {
			return
		}
		st, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && strings.HasSuffix(path, ".part") {
			// A previous recovery may already have sealed the original part.
			path = strings.TrimSuffix(path, ".part")
			st, err = os.Lstat(path)
		}
		if err != nil || !st.Mode().IsRegular() {
			return
		}
		if !strings.HasSuffix(path, ".part") {
			// Both names present is ambiguous (one may belong to another
			// capture). Never silently select a published-looking file.
			if _, err := os.Lstat(path + ".part"); err == nil || !errors.Is(err, os.ErrNotExist) {
				return
			}
		}
		if strings.HasSuffix(path, ".part") {
			path, err = RecoverPersistedPart(path)
			if err != nil {
				return
			}
			st, err = os.Lstat(path)
			if err != nil || !st.Mode().IsRegular() {
				return
			}
		}
		part.Path = path
		part.Bytes = st.Size()
		if cp, err := Load(path); err == nil && cp.Bytes == st.Size() {
			part.Duration = cp.Duration
		}
		found[filepath.Clean(path)] = part
	}

	for _, part := range listed {
		add(part)
	}
	if stem != "" {
		dir := WorkDir(stem)
		// Do not descend through a substituted symlinked work directory.
		if st, err := os.Lstat(dir); err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
			if entries, err := os.ReadDir(dir); err == nil {
				for _, entry := range entries {
					if !capturePartFilename(entry.Name()) {
						continue
					}
					path := filepath.Join(dir, entry.Name())
					name := strings.TrimSuffix(path, ".part")
					if _, ok := found[filepath.Clean(name)]; ok {
						continue
					}
					if _, ok := found[filepath.Clean(path)]; ok {
						continue
					}
					add(Part{Path: path})
				}
			}
		}
	}
	parts := make([]Part, 0, len(found))
	for _, part := range found {
		parts = append(parts, part)
	}
	sort.Slice(parts, func(i, j int) bool {
		first, second := filepath.Base(parts[i].Path), filepath.Base(parts[j].Path)
		if first == second {
			return parts[i].Path < parts[j].Path
		}
		return first < second
	})
	return parts
}

func capturePartFilename(name string) bool {
	basename := strings.TrimSuffix(name, ".part")
	ext := strings.ToLower(filepath.Ext(basename))
	if ext != ".ts" && ext != ".mp4" && ext != ".aac" {
		return false
	}
	stem := strings.TrimSuffix(basename, ext)
	if !strings.HasPrefix(stem, "part-") || len(stem) <= len("part-") {
		return false
	}
	for _, digit := range stem[len("part-"):] {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// publishRecoveredPart uses a no-replace hard link rather than Rename:
// the latter can overwrite another process's finished file on Unix.
// A failed link leaves the original file untouched. Cleanup of the pending
// name is best-effort because the verified final name already exists.
func publishRecoveredPart(pending, target string) error {
	if err := os.Link(pending, target); err != nil {
		return err
	}
	_ = os.Remove(pending)
	return nil
}

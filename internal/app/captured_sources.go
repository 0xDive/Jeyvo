package app

import (
	"fmt"
	"os"
	"path/filepath"
)

// captureSourceOwnedBySession restricts post-finalization cleanup to temporary
// files created by this recording. Historical files from a different recording
// or paths unexpectedly modified on disk are NEVER removed here.
func captureSourceOwnedBySession(path, stem string) bool {
	if stem == "" || !filepath.IsAbs(path) || !filepath.IsAbs(stem) {
		return false
	}
	dir := filepath.Clean(filepath.Dir(path))
	return dir == filepath.Clean(workDirFor(stem)) || dir == filepath.Clean(workDirFor(stem+".audio"))
}

// settleCaptureSources runs ONLY after the finished media has passed validation
// and the new result is durably stored. On error the recorded source paths are
// preserved, so a future repair can still use the original tracks.
func (m *Manager) settleCaptureSources(rec *Record, stem string, keep bool) {
	if len(rec.SourceFiles) == 0 {
		return
	}
	original := append([]Part(nil), rec.SourceFiles...)
	archived := append([]Part(nil), original...)
	type link struct{ old, target string }
	links := []link{}
	for i, p := range original {
		if !captureSourceOwnedBySession(p.Path, stem) {
			continue
		}
		info, err := os.Lstat(p.Path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if !keep {
			continue
		}
		dir := stem + " - sources"
		if err := os.MkdirAll(dir, 0750); err != nil {
			m.logEvent("warning", "Не удалось создать папку исходников: %v", err)
			continue
		}
		ext := filepath.Ext(p.Path)
		if ext == ".part" {
			ext = filepath.Ext(p.Path[:len(p.Path)-len(".part")]) + ".part"
		}
		target := filepath.Join(dir, fmt.Sprintf("source %02d%s", i+1, ext))
		if err := os.Link(p.Path, target); err != nil {
			m.logEvent("warning", "Не удалось сохранить исходник %s: %v", p.Path, err)
			continue
		}
		archived[i].Path = target
		links = append(links, link{p.Path, target})
	}
	if keep && len(links) != 0 {
		rec.SourceFiles = archived
		if err := m.store.updateRecord(*rec); err != nil {
			rec.SourceFiles = original
			for _, l := range links {
				_ = os.Remove(l.target)
			}
			m.logEvent("warning", "Исходные дорожки не перенесены: история не сохранена: %v", err)
			return
		}
	}
	for _, p := range original {
		if !captureSourceOwnedBySession(p.Path, stem) {
			continue
		}
		// If keep is enabled, delete only the source for which a durable
		// visible hardlink has been created and written to history.
		if keep {
			linked := false
			for _, l := range links {
				if l.old == p.Path {
					linked = true
					break
				}
			}
			if !linked {
				continue
			}
		}
		if err := os.Remove(p.Path); err != nil && !os.IsNotExist(err) {
			m.logEvent("warning", "Не удалось убрать временную дорожку %s: %v", p.Path, err)
			continue
		}
		_ = os.Remove(filepath.Dir(p.Path))
	}
}

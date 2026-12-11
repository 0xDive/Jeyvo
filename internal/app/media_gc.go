package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type mediaGCEntry struct {
	Name string
	Size int64
}
type mediaGCTicket struct {
	Token       string
	Repo        string
	Fingerprint string
	Until       time.Time
}
type mediaGCPlan struct {
	Entries     []mediaGCEntry
	Fingerprint string
	Bytes       int64
}
type MediaGCPreview struct {
	Token     string    `json:"token"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
	ExpiresAt time.Time `json:"expires_at"`
}

func mediaGarbageScan(repo string) (mediaGCPlan, error) { return mediaGarbageScanInternal(repo, false) }
func mediaGarbageScanInternal(repo string, haveLock bool) (mediaGCPlan, error) {
	plan := mediaGCPlan{Entries: []mediaGCEntry{}}
	if err := noSymlinkAncestors(repo); err != nil {
		return plan, err
	}
	if !haveLock {
		if _, err := os.Lstat(filepath.Join(repo, ".jeyvo-writer.lock")); err == nil {
			return plan, errors.New("репозиторий занят")
		}
	}
	protected := map[string]bool{}
	snapsDir := filepath.Join(repo, "snapshots")
	snapFiles, err := os.ReadDir(snapsDir)
	if err != nil {
		return plan, err
	}
	hasher := sha256.New()
	if conf, err := os.ReadFile(mediaRepoConfigPath(repo)); err == nil {
		hasher.Write(conf)
	} else if !errors.Is(err, os.ErrNotExist) {
		return plan, err
	}
	for _, entry := range snapFiles {
		name := entry.Name()
		if !mediaSnapshotName.MatchString(name) || !entry.Type().IsRegular() {
			return plan, fmt.Errorf("подозрительный манифест %s", name)
		}
		info, err := entry.Info()
		if err != nil {
			return plan, err
		}
		fmt.Fprintf(hasher, "S:%s:%d:%d\n", name, info.Size(), info.ModTime().UnixNano())
		// ReadMediaSnapshot checks strict JSON, encryption tag, source and root paths.
		snap, err := readMediaSnapshot(repo, name)
		if err != nil {
			return plan, err
		}
		for _, file := range snap.Files {
			for _, digest := range file.Chunks {
				protected[digest] = true
			}
		}
	}
	objects := filepath.Join(repo, "objects")
	err = filepath.WalkDir(objects, func(path string, de fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if path == objects {
			return nil
		}
		rel, e := filepath.Rel(objects, path)
		if e != nil {
			return e
		}
		if de.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("символьная ссылка %s запрещена", rel)
		}
		if de.IsDir() {
			if filepath.Dir(rel) != "." || len(rel) != 2 || !isMediaHexPrefix(rel) {
				return fmt.Errorf("неизвестный каталог блоков %s", rel)
			}
			return nil
		}
		if !de.Type().IsRegular() {
			return fmt.Errorf("необычный объект %s", rel)
		}
		name := de.Name()
		if !mediaDigestName.MatchString(name) || filepath.Dir(rel) != name[:2] || isMediaWritingFile(name) {
			return fmt.Errorf("неизвестный объект %s", rel)
		}
		info, e := de.Info()
		if e != nil {
			return e
		}
		fmt.Fprintf(hasher, "O:%s:%d:%d\n", rel, info.Size(), info.ModTime().UnixNano())
		if !protected[name] {
			plan.Entries = append(plan.Entries, mediaGCEntry{Name: name, Size: info.Size()})
			plan.Bytes += info.Size()
		}
		if len(plan.Entries) > 200000 {
			return errors.New("слишком много неиспользуемых объектов")
		}
		return nil
	})
	if err != nil {
		return plan, err
	}
	sort.Slice(plan.Entries, func(i, j int) bool { return plan.Entries[i].Name < plan.Entries[j].Name })
	plan.Fingerprint = hex.EncodeToString(hasher.Sum(nil))
	return plan, nil
}
func isMediaHexPrefix(p string) bool {
	if len(p) != 2 {
		return false
	}
	for _, c := range p {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
func (m *MediaBackups) previewGarbage() (MediaGCPreview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return MediaGCPreview{}, errors.New("идёт резервирование")
	}
	repo := m.policy.Repository
	if repo == "" {
		return MediaGCPreview{}, errors.New("каталог не настроен")
	}
	plan, err := mediaGarbageScan(repo)
	if err != nil {
		return MediaGCPreview{}, err
	}
	token := newID() + newID()
	m.gcTicket = mediaGCTicket{Token: token, Repo: repo, Fingerprint: plan.Fingerprint, Until: time.Now().Add(2 * time.Minute)}
	return MediaGCPreview{Token: token, Files: len(plan.Entries), Bytes: plan.Bytes, ExpiresAt: m.gcTicket.Until.UTC()}, nil
}
func (m *MediaBackups) applyGarbage(token string) (int, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ticket := m.gcTicket
	m.gcTicket = mediaGCTicket{} // consume even after failed revalidation
	if token == "" || token != ticket.Token || time.Now().After(ticket.Until) {
		return 0, 0, errors.New("подтверждение устарело или уже использовано")
	}
	if m.running || ticket.Repo != m.policy.Repository {
		return 0, 0, errors.New("репозиторий занят или настройки изменились")
	}
	repo := m.policy.Repository
	release, err := lockMediaRepository(repo)
	if err != nil {
		return 0, 0, err
	}
	// Scan while holding the writer lock: ignore OUR lock only.
	_ = release
	scan, err := mediaGarbageScanWithOwnLock(repo)
	if err != nil {
		release()
		return 0, 0, err
	}
	if scan.Fingerprint != ticket.Fingerprint {
		release()
		return 0, 0, errors.New("репозиторий изменился после расчёта очистки")
	}
	var count int
	var total int64
	for _, item := range scan.Entries {
		target, e := mediaObjectPath(repo, item.Name)
		if e != nil {
			release()
			return count, total, e
		}
		info, e := os.Lstat(target)
		if e != nil || !info.Mode().IsRegular() || info.Size() != item.Size {
			release()
			return count, total, errors.New("объект изменился перед удалением")
		}
		if e = os.Remove(target); e != nil {
			release()
			return count, total, e
		}
		count++
		total += item.Size
	}
	release()
	return count, total, nil
}
func mediaGarbageScanWithOwnLock(repo string) (mediaGCPlan, error) {
	// The lock belongs to the current process, so temporarily hide it only from
	// our own scanner's busy check, without releasing filesystem exclusivity.
	return mediaGarbageScanInternal(repo, true)
}

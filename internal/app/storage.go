package app

// Application-specific ownership and retention policy. Filesystem traversal and
// deletion safety live in storageaudit, with no dependency on Manager or Store.
import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaprocess"
	"github.com/0xDive/jeyvo/internal/storageaudit"
)

type StorageFinding = storageaudit.Finding
type StorageInventory = storageaudit.Inventory
type expectedStorageFile = storageaudit.ExpectedFile
type scratchCandidate = storageaudit.ScratchCandidate

type trashCandidate struct {
	ID      string
	Bytes   int64
	Created time.Time
}
type storageCleanupPlan struct {
	Token       string
	Expires     time.Time
	Root        string
	ScratchDays int
	TrashDays   int
	Scratch     []scratchCandidate
	Trash       []trashCandidate
}
type StorageCleanupPreview struct {
	Token        string    `json:"token"`
	ExpiresAt    time.Time `json:"expires_at"`
	ScratchCount int       `json:"scratch_count"`
	TrashCount   int       `json:"trash_count"`
	ApproxBytes  int64     `json:"approx_bytes"`
	Note         string    `json:"note"`
}
type StorageCleanupResult struct {
	ScratchRemoved int      `json:"scratch_removed"`
	TrashRemoved   int      `json:"trash_removed"`
	Errors         []string `json:"errors"`
}

func storageRel(root, file string) (string, bool) { return storageaudit.Relative(root, file) }
func safeStorageParents(root, path string) bool   { return storageaudit.SafeParents(root, path) }

// Existing, correctly attributed H.265 renditions count as managed. The
// manifest is data, never an instruction to follow arbitrary filesystem paths.
func storageExpectedFiles(data DiskState, root string) (map[string]expectedStorageFile, int) {
	expected := make(map[string]expectedStorageFile)
	outside := 0
	for _, rec := range data.Recordings {
		recRoot, _ := filepath.Abs(rootForRecord(rec, data.Settings))
		if filepath.Clean(recRoot) != filepath.Clean(root) {
			outside++
		}
		add := func(file string, size int64, primary bool) {
			if _, ok := storageRel(root, file); !ok {
				return
			}
			cleaned := filepath.Clean(file)
			old := expected[cleaned]
			expected[cleaned] = expectedStorageFile{RecordID: rec.ID, Bytes: size, Primary: primary || old.Primary}
		}
		for _, part := range rec.Files {
			add(part.Path, part.Bytes, true)
		}
		// Retained generated parts belong to the recording even after
		// finalization has replaced Files with a single playable MP4.
		if paths, err := recoveredCopies(root, rec.ID); err == nil {
			for _, p := range paths {
				add(p, 0, false)
			}
		}
		for stem := range bundleStems(rec) {
			if paths, err := generatedParts(root, stem); err == nil {
				for _, p := range paths {
					if filepath.Ext(p) == ".json" {
						continue
					} // checkpoints are metadata, not media bytes
					add(p, 0, false)
				}
			}
		}
		for _, part := range rec.SourceFiles {
			add(part.Path, 0, false)
		}
		if rec.ChatFile != "" {
			add(rec.ChatFile, 0, false)
		}
		for _, p := range recordSidecars(rec) {
			add(p, 0, false)
		}
		if len(rec.Files) != 1 {
			continue
		}
		source := rec.Files[0].Path
		parent := filepath.Dir(source)
		if _, ok := storageRel(root, parent); !ok {
			continue
		}
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		prefix := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source)) + ".h265-"
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasPrefix(entry.Name(), prefix) {
				continue
			}
			folder := filepath.Join(parent, entry.Name())
			// Reject a directory beneath a symlinked parent. These files are
			// not eligible for cleanup anyway, but should not count as owned.
			if !safeStorageParents(root, folder) {
				continue
			}
			mf, err := mediaprocess.ReadManifest(folder)
			if err != nil || mf.Schema != 1 || mf.Source != source || mf.Fingerprint == "" {
				continue
			}
			if filepath.Clean(transcodeDir(source, transcodeRequest{Encoder: mf.Encoder, CRF: mf.CRF})) != filepath.Clean(folder) {
				continue
			}
			add(filepath.Join(folder, "manifest.json"), 0, false)
			for q, variant := range mf.Variants {
				if q != "source" && q != "1080" && q != "720" && q != "480" && q != "360" {
					continue
				}
				if variant.File == q+".mp4" && variant.Bytes >= 0 {
					add(filepath.Join(folder, variant.File), variant.Bytes, true)
				}
			}
		}
	}
	return expected, outside
}

// storageScan resolves persisted recording ownership before asking the
// filesystem-only audit to classify files. API JSON fields stay unchanged.
func storageScan(ctx context.Context, data DiskState) (StorageInventory, error) {
	root, err := filepath.Abs(data.Settings.RecordingsDir)
	if err != nil || data.Settings.RecordingsDir == "" {
		return StorageInventory{}, errors.New("не задана папка записей")
	}
	input := storageaudit.ScanInput{
		Root:             root,
		ReserveBytes:     uint64(data.Settings.MinFreeGB) * 1024 * 1024 * 1024,
		ActiveRecords:    make(map[string]bool),
		SourceAliases:    make(map[string]bool),
		IsRejectedOutput: isRejectedOutput,
		CheckRejectedOutput: func(root, rel string) (int, bool) {
			_, _, sources, err := locateUnverifiedSources(root, rel)
			return len(sources), err == nil
		},
	}
	if free, err := availableDiskSpace(root); err == nil {
		input.FreeAvailable = true
		input.FreeBytes = free
	}
	// Preserve the empty-directory response (no absent-record findings) if
	// the recording root does not exist yet.
	if _, err := os.Lstat(root); err == nil {
		input.Expected, input.OutsideRootRecords = storageExpectedFiles(data, root)
		for _, rec := range data.Recordings {
			if rec.Status == "recording" || rec.Status == "finalizing" {
				input.ActiveRecords[rec.ID] = true
			}
			if len(rec.Files) != 1 || (rec.Status != "done" && rec.Status != "stopped" && rec.Status != "incomplete") {
				continue
			}
			switch rec.Verification.Status {
			case "verified":
				input.Verification.Verified++
			case "basic":
				input.Verification.Basic++
			case "failed":
				input.Verification.Failed++
			default:
				input.Verification.Unchecked++
			}
		}
		// Hard-linked published sources must not double the disk usage.
		// Prove both files are regular and share an inode, inside this root.
		for _, rec := range data.Recordings {
			for _, source := range rec.SourceFiles {
				if _, ok := storageRel(root, source.Path); !ok {
					continue
				}
				src, err := os.Lstat(source.Path)
				if err != nil || !src.Mode().IsRegular() {
					continue
				}
				for _, primary := range rec.Files {
					if _, ok := storageRel(root, primary.Path); !ok {
						continue
					}
					base, err := os.Lstat(primary.Path)
					if err == nil && base.Mode().IsRegular() && os.SameFile(src, base) && !sameFilePath(primary.Path, source.Path) {
						input.SourceAliases[filepath.Clean(source.Path)] = true
						break
					}
				}
			}
		}
	}
	inventory, err := storageaudit.Scan(ctx, input)
	if err == nil {
		markRemovalGroups(&inventory, data)
	}
	return inventory, err
}

func (m *Manager) scanStorage(ctx context.Context) (StorageInventory, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return storageScan(ctx, m.store.read())
}

// The only automatically removable files are expired merge concat lists.
func findOldScratch(ctx context.Context, root string, days int, now time.Time) ([]scratchCandidate, error) {
	return storageaudit.FindOldScratch(ctx, root, days, now)
}

func (m *Manager) storageBusy() bool {
	if m.queue == nil {
		return false
	}
	for _, j := range m.queue.List() {
		if (j.State == jobs.Pending || j.State == jobs.Running || j.State == jobs.Cancelling) && (j.Kind == jobs.Finalize || j.Kind == jobs.Repair || j.Kind == jobs.Transcode) {
			return true
		}
	}
	return false
}
func (m *Manager) previewStorageCleanup(ctx context.Context) (StorageCleanupPreview, error) {
	settings := m.store.read().Settings
	root, err := filepath.Abs(settings.RecordingsDir)
	if err != nil {
		return StorageCleanupPreview{}, err
	}
	plan := storageCleanupPlan{Root: root, Expires: time.Now().Add(5 * time.Minute), ScratchDays: settings.ScratchRetentionDays, TrashDays: settings.TrashRetentionDays}
	if settings.ScratchRetentionDays > 0 && !m.storageBusy() {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		plan.Scratch, err = findOldScratch(ctx, root, settings.ScratchRetentionDays, time.Now())
		cancel()
		if err != nil {
			return StorageCleanupPreview{}, err
		}
	}
	if settings.TrashRetentionDays > 0 {
		for _, t := range m.store.listTrash() {
			if !t.CreatedAt.IsZero() && !t.CreatedAt.After(time.Now().Add(-time.Duration(settings.TrashRetentionDays)*24*time.Hour)) {
				plan.Trash = append(plan.Trash, trashCandidate{ID: t.ID, Bytes: t.Bytes, Created: t.CreatedAt})
			}
		}
	}
	secret := make([]byte, 24)
	if _, err = rand.Read(secret); err != nil {
		return StorageCleanupPreview{}, err
	}
	plan.Token = hex.EncodeToString(secret)
	m.storageMu.Lock()
	m.storagePlan = &plan
	m.storageMu.Unlock()
	preview := StorageCleanupPreview{Token: plan.Token, ExpiresAt: plan.Expires, ScratchCount: len(plan.Scratch), TrashCount: len(plan.Trash), Note: "Очистка затронет только просроченные элементы корзины и служебные concat-списки. Видео и .part останутся на месте."}
	for _, c := range plan.Scratch {
		preview.ApproxBytes += c.Size
	}
	for _, c := range plan.Trash {
		preview.ApproxBytes += c.Bytes
	}
	return preview, nil
}
func removeScratchCandidate(root string, c scratchCandidate, days int, now time.Time) error {
	return storageaudit.RemoveScratchCandidate(root, c, days, now)
}

func (m *Manager) executeStorageCleanup(token string) (StorageCleanupResult, error) {
	m.storageMu.Lock()
	plan := m.storagePlan
	m.storagePlan = nil // one-time authorization, including failed attempts
	m.storageMu.Unlock()
	if plan == nil || token == "" || token != plan.Token || time.Now().After(plan.Expires) {
		return StorageCleanupResult{}, errors.New("план устарел — повторите предварительный просмотр")
	}
	current := m.store.read().Settings
	if filepath.Clean(current.RecordingsDir) != plan.Root || current.ScratchRetentionDays != plan.ScratchDays || current.TrashRetentionDays != plan.TrashDays {
		return StorageCleanupResult{}, errors.New("правила хранения изменились — получите новый план")
	}
	result := StorageCleanupResult{Errors: []string{}}
	// Purging trash has its own crash journal / actionsMu lock. Do not wrap it
	// in a second actionsMu lock or deadlock with the normal Trash API.
	for _, c := range plan.Trash {
		t, err := m.store.loadTrash(c.ID)
		if err == nil && (current.TrashRetentionDays <= 0 || t.CreatedAt.IsZero() || t.CreatedAt.After(time.Now().Add(-time.Duration(current.TrashRetentionDays)*24*time.Hour))) {
			err = errors.New("срок хранения изменился")
		}
		if err == nil {
			err = m.store.purgeTrash(c.ID)
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Корзина %s: %v", c.ID, err))
		} else {
			result.TrashRemoved++
		}
	}
	if len(plan.Scratch) > 0 && m.storageBusy() {
		result.Errors = append(result.Errors, "Очередь обработки активна — очистка служебных списков пропущена")
	} else {
		m.store.actionsMu.Lock()
		for _, c := range plan.Scratch {
			if err := removeScratchCandidate(plan.Root, c, current.ScratchRetentionDays, time.Now()); err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Служебный список %s: %v", filepath.Base(c.Path), err))
			} else {
				result.ScratchRemoved++
			}
		}
		m.store.actionsMu.Unlock()
	}
	if result.TrashRemoved > 0 || result.ScratchRemoved > 0 {
		m.logDiagnostic("info", "system", "", "", "storage_cleanup", "Очистка хранилища: корзина %d, служебные списки %d", result.TrashRemoved, result.ScratchRemoved)
	}
	return result, nil
}
func (m *Manager) sweepOldScratch(ctx context.Context) (int, error) {
	settings := m.store.read().Settings
	if settings.ScratchRetentionDays <= 0 || m.storageBusy() {
		return 0, nil
	}
	root, err := filepath.Abs(settings.RecordingsDir)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	files, err := findOldScratch(ctx, root, settings.ScratchRetentionDays, time.Now())
	if err != nil {
		return 0, err
	} // do not remove anything after a partial scan
	count := 0
	m.store.actionsMu.Lock()
	defer m.store.actionsMu.Unlock()
	if m.storageBusy() {
		return 0, nil
	}
	for _, c := range files {
		if err := removeScratchCandidate(root, c, settings.ScratchRetentionDays, time.Now()); err != nil && !os.IsNotExist(err) {
			return count, err
		}
		count++
	}
	return count, nil
}

// Batch verification reuses the existing durable media queue. It never
// decodes video in the HTTP handler, and explicitly caps each request to 20.
func (a *API) queueStorageVerifications(mode string, limit int) (int, int, error) {
	if mode != "fast" && mode != "full" {
		return 0, 0, errors.New("проверка: fast или full")
	}
	if limit < 1 || limit > 20 {
		return 0, 0, errors.New("проверка: от 1 до 20 записей")
	}
	if a.manager.queue == nil {
		return 0, 0, errors.New("очередь проверки недоступна")
	}
	rows := a.store.read().Recordings
	scheduled := 0
	skipped := 0
	for _, rec := range rows {
		if rec.Verification.Status != "" || len(rec.Files) != 1 || (rec.Status != "done" && rec.Status != "stopped" && rec.Status != "incomplete") {
			continue
		}
		if err := a.queueVerification(rec.ID, mode); err != nil {
			skipped++
			continue
		}
		scheduled++
		if scheduled >= limit {
			break
		}
	}
	return scheduled, skipped, nil
}

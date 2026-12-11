package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/webdav"
)

// Automated backups are deliberately restricted to <data-dir>/backups.
// Backups contain *metadata*, never video, chat, tokens, or Twitch sessions.
// This policy is local to the installation, not included in portable exports.
type BackupPolicy struct {
	Enabled         bool   `json:"enabled"`
	Frequency       string `json:"frequency"` // daily / weekly
	Hour            int    `json:"hour"`      // local server time, 0-23
	Minute          int    `json:"minute"`    // 0-59
	Weekday         int    `json:"weekday"`   // Sunday=0 ... Saturday=6
	Keep            int    `json:"keep"`      // automatic generations, 2-30
	NotifyFailure   bool   `json:"notify_failure"`
	Encrypt         bool   `json:"encrypt"`
	MirrorDirectory string `json:"mirror_directory,omitempty"`
	WebDAVURL       string `json:"webdav_url,omitempty"`
}

type BackupAttempt struct {
	At       time.Time `json:"at"`
	Action   string    `json:"action"` // manual / scheduled / verify
	Archive  string    `json:"archive,omitempty"`
	Success  bool      `json:"success"`
	Error    string    `json:"error,omitempty"`
	Replicas string    `json:"replicas,omitempty"`
}

type backupPersisted struct {
	Policy         BackupPolicy    `json:"policy"`
	LastSlot       string          `json:"last_slot,omitempty"`
	LastSlotStatus string          `json:"last_slot_status,omitempty"`
	LastAttempt    *time.Time      `json:"last_attempt,omitempty"`
	SlotAttempts   int             `json:"slot_attempts,omitempty"`
	LastSuccess    *time.Time      `json:"last_success,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	Recent         []BackupAttempt `json:"recent"`
	ManagedAuto    []string        `json:"managed_auto,omitempty"`
}

type BackupArchive struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	Encrypted bool      `json:"encrypted"`
}

type backupRequest struct {
	action  string
	archive string
}

type BackupAutomation struct {
	mu           sync.Mutex
	file         string
	dir          string
	state        backupPersisted
	busy         bool
	action       string
	requests     chan backupRequest
	initErr      error
	lastReplicas string
}

var backupArchiveName = regexp.MustCompile(`^(auto|manual)-[0-9]{8}T[0-9]{6}Z-[a-f0-9]{16}\.(zip|jvbak)$`)

func defaultBackupPolicy() BackupPolicy {
	return BackupPolicy{Frequency: "daily", Hour: 3, Minute: 0, Weekday: 1, Keep: 7, NotifyFailure: true}
}

func validateBackupPolicy(p BackupPolicy) error {
	if p.Frequency != "daily" && p.Frequency != "weekly" {
		return errors.New("частота: daily или weekly")
	}
	if p.Hour < 0 || p.Hour > 23 || p.Minute < 0 || p.Minute > 59 {
		return errors.New("время должно быть 00:00–23:59")
	}
	if p.Weekday < 0 || p.Weekday > 6 {
		return errors.New("день недели должен быть 0–6")
	}
	if p.Keep < 2 || p.Keep > 30 {
		return errors.New("храните от 2 до 30 автоматических копий")
	}
	if p.MirrorDirectory != "" && (!filepath.IsAbs(p.MirrorDirectory) || len(p.MirrorDirectory) > 4096 || strings.ContainsAny(p.MirrorDirectory, "\x00\r\n")) {
		return errors.New("для второго диска нужен абсолютный путь")
	}
	if p.WebDAVURL != "" {
		if err := webdav.ValidateFolder(p.WebDAVURL); err != nil {
			return err
		}
		if !p.Encrypt {
			return errors.New("для WebDAV обязательно шифрование резервных копий")
		}
	}
	return nil
}

func newBackupAutomation(dataDir string) *BackupAutomation {
	b := &BackupAutomation{file: filepath.Join(dataDir, "backup-automation.json"), dir: filepath.Join(dataDir, "backups"), requests: make(chan backupRequest, 1)}
	b.state.Policy = defaultBackupPolicy()
	b.state.Recent = []BackupAttempt{}
	raw, err := os.ReadFile(b.file)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		b.initErr = err
	default:
		var state backupPersisted
		if err = strictBackupJSON(raw, &state); err != nil {
			b.initErr = fmt.Errorf("настройки резервных копий повреждены: %w", err)
		} else if err = validateBackupPolicy(state.Policy); err != nil {
			b.initErr = err
		} else {
			b.state = state
		}
	}
	if b.state.Recent == nil {
		b.state.Recent = []BackupAttempt{}
	}
	return b
}

func (b *BackupAutomation) saveLocked() error {
	raw, err := json.MarshalIndent(b.state, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(b.file, raw, 0600)
}

func (b *BackupAutomation) updatePolicy(p BackupPolicy) error {
	if err := validateBackupPolicy(p); err != nil {
		return err
	}
	if p.MirrorDirectory != "" {
		if err := validMirrorDestination(p.MirrorDirectory, filepath.Dir(b.file)); err != nil {
			return err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	old := b.state.Policy
	b.state.Policy = p
	if err := b.saveLocked(); err != nil {
		b.state.Policy = old
		return err
	}
	return nil
}

// A local-calendar slot is claimed durably BEFORE starting, preventing a reboot
// after a failed attempt from spamming the same backup and Telegram alert.
func dueBackupSlot(p BackupPolicy, now time.Time) string {
	if !p.Enabled || now.Hour()*60+now.Minute() < p.Hour*60+p.Minute {
		return ""
	}
	if p.Frequency == "weekly" && int(now.Weekday()) != p.Weekday {
		return ""
	}
	return fmt.Sprintf("%s:%04d-%02d-%02d", p.Frequency, now.Year(), int(now.Month()), now.Day())
}

// A failed or interrupted slot can retry twice, never more often than once
// per 30 minutes. Repeated local clock times (DST fallback) have one slot key.
func (b *BackupAutomation) queueScheduled(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	slot := dueBackupSlot(b.state.Policy, now.In(time.Local))
	if b.busy || slot == "" {
		return false
	}
	previous := b.state
	if slot != b.state.LastSlot {
		b.state.LastSlot = slot
		b.state.SlotAttempts = 0
		b.state.LastSlotStatus = ""
		b.state.LastAttempt = nil
	}
	if b.state.LastSlotStatus == "success" || b.state.SlotAttempts >= 3 ||
		(b.state.LastAttempt != nil && now.Before(b.state.LastAttempt.Add(30*time.Minute))) {
		b.state = previous
		return false
	}
	stamp := now.UTC()
	b.state.LastAttempt = &stamp
	b.state.SlotAttempts++
	b.state.LastSlotStatus = "running"
	if err := b.saveLocked(); err != nil {
		b.state = previous
		return false
	}
	b.busy = true
	b.action = "scheduled"
	b.requests <- backupRequest{action: "scheduled"}
	return true
}

func (b *BackupAutomation) enqueue(action, name string) error {
	if action != "manual" && action != "verify" {
		return errors.New("неизвестное действие")
	}
	if action == "verify" && !backupArchiveName.MatchString(name) {
		return errors.New("некорректное имя архива")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy {
		return errors.New("операция резервного копирования уже выполняется")
	}
	b.busy = true
	b.action = action
	b.requests <- backupRequest{action: action, archive: name}
	return nil
}

func (b *BackupAutomation) snapshot() backupPersisted {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.state
	out.Recent = append([]BackupAttempt{}, out.Recent...)
	return out
}

func (b *BackupAutomation) runStatus() (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.busy, b.action
}

func (b *BackupAutomation) finish(attempt BackupAttempt) {
	b.mu.Lock()
	defer b.mu.Unlock()
	attempt.Error = redactDiagnostics(attempt.Error)
	if len(attempt.Error) > 400 {
		attempt.Error = attempt.Error[:400]
	}
	if attempt.Action == "scheduled" {
		if attempt.Success {
			b.state.LastSlotStatus = "success"
		} else {
			b.state.LastSlotStatus = "failed"
		}
	}
	if attempt.Success {
		t := attempt.At
		b.state.LastSuccess = &t
		b.state.LastError = ""
	} else {
		b.state.LastError = attempt.Error
	}
	b.state.Recent = append([]BackupAttempt{attempt}, b.state.Recent...)
	if len(b.state.Recent) > 30 {
		b.state.Recent = b.state.Recent[:30]
	}
	b.busy = false
	b.action = ""
	if err := b.saveLocked(); err != nil {
		b.state.LastError = "Не удалось сохранить журнал резервирования"
	}
}

// Missing backup directory is valid before the first run. Never follow a
// symlink used to redirect our backup root outside the data directory.
func (b *BackupAutomation) ensureDir() error {
	s, err := os.Lstat(b.dir)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.Mkdir(b.dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		s, err = os.Lstat(b.dir)
	}
	if err != nil {
		return err
	}
	if !s.IsDir() || s.Mode()&os.ModeSymlink != 0 {
		return errors.New("папка резервных копий не является обычным каталогом")
	}
	return nil
}

func (b *BackupAutomation) archiveFile(name string) (*os.File, os.FileInfo, error) {
	if !backupArchiveName.MatchString(name) {
		return nil, nil, errors.New("недопустимое имя архива")
	}
	if err := b.ensureDir(); err != nil {
		return nil, nil, err
	}
	full := filepath.Join(b.dir, name)
	before, err := os.Lstat(full)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > backupMaxSealed {
		return nil, nil, errors.New("архив не является обычным ZIP допустимого размера")
	}
	file, err := os.Open(full)
	if err != nil {
		return nil, nil, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, errors.New("архив изменился или подменён")
	}
	return file, opened, nil
}

func (b *BackupAutomation) list() ([]BackupArchive, error) {
	if err := b.ensureDir(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return nil, err
	}
	list := make([]BackupArchive, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !backupArchiveName.MatchString(name) || !entry.Type().IsRegular() {
			continue
		}
		info, e := entry.Info()
		if e != nil || !info.Mode().IsRegular() || info.Size() > backupMaxSealed || info.Size() <= 0 {
			continue
		}
		kind := "manual"
		if strings.HasPrefix(name, "auto-") {
			kind = "auto"
		}
		list = append(list, BackupArchive{Name: name, Size: info.Size(), At: info.ModTime(), Kind: kind, Encrypted: strings.HasSuffix(name, ".jvbak")})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].At.Equal(list[j].At) {
			return list[i].Name > list[j].Name
		}
		return list[i].At.After(list[j].At)
	})
	if list == nil {
		list = []BackupArchive{}
	}
	return list, nil
}

func (b *BackupAutomation) verifyFile(ctx context.Context, name string) (backupManifest, error) {
	f, _, err := b.archiveFile(name)
	if err != nil {
		return backupManifest{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, backupMaxSealed+1))
	if err != nil {
		return backupManifest{}, err
	}
	if err = ctx.Err(); err != nil {
		return backupManifest{}, err
	}
	parsed, err := parseAnyBackup(raw)
	if err != nil {
		return backupManifest{}, err
	}
	// Restore rehearsal into a new *empty* directory, never the user's state.
	// This verifies that all record documents can be rebuilt, not just the ZIP CRC.
	temp, err := os.MkdirTemp(b.dir, ".verify-")
	if err != nil {
		return backupManifest{}, err
	}
	defer os.RemoveAll(temp)
	if err = restoreBackupToFreshDataDir(temp, parsed); err != nil {
		return backupManifest{}, fmt.Errorf("пробное восстановление: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return backupManifest{}, err
	}
	restored, err := newStore(temp)
	if err != nil {
		return backupManifest{}, fmt.Errorf("чтение восстановленных данных: %w", err)
	}
	got := restored.read()
	if len(got.Recordings) != parsed.Manifest.Recordings || len(got.Channels) != parsed.Manifest.Channels || len(got.Groups) != parsed.Manifest.Groups || len(got.Views) != parsed.Manifest.Views {
		return backupManifest{}, errors.New("при пробном восстановлении потеряна часть данных")
	}
	return parsed.Manifest, nil
}

func (b *BackupAutomation) createArchive(ctx context.Context, store *Store, automatic bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := b.ensureDir(); err != nil {
		return "", err
	}
	b.mu.Lock()
	policy := b.state.Policy
	b.mu.Unlock()
	// Resolve the secret before touching the filesystem. The passphrase is
	// never placed in policy JSON, diagnostics, an API response, or ZIP.
	var pass string
	if policy.Encrypt {
		var err error
		pass, err = backupPassphrase()
		if err != nil {
			return "", err
		}
	}
	prefix := "manual"
	if automatic {
		prefix = "auto"
	}
	extension := "zip"
	if policy.Encrypt {
		extension = "jvbak"
	}
	name := fmt.Sprintf("%s-%s-%s.%s", prefix, time.Now().UTC().Format("20060102T150405Z"), newID(), extension)
	// Build inside memory: an encrypted backup must never leave plaintext
	// metadata in a .part file even if the machine crashes mid-creation.
	var plain bytes.Buffer
	_, err := createBackupZip(&plain, snapshotForBackup(store))
	if err != nil {
		return "", err
	}
	raw := plain.Bytes()
	if err = ctx.Err(); err != nil {
		return "", err
	}
	parsed, err := parseBackupZip(raw)
	if err != nil {
		return "", err
	}
	// Rehearse the *plaintext* metadata into an empty isolated directory.
	verifyDir, err := os.MkdirTemp(b.dir, ".verify-")
	if err != nil {
		return "", err
	}
	func() {
		defer os.RemoveAll(verifyDir)
		err = restoreBackupToFreshDataDir(verifyDir, parsed)
		if err != nil {
			return
		}
		var reloaded *Store
		reloaded, err = newStore(verifyDir)
		if err == nil {
			got := reloaded.read()
			if len(got.Recordings) != parsed.Manifest.Recordings || len(got.Channels) != parsed.Manifest.Channels || len(got.Groups) != parsed.Manifest.Groups || len(got.Views) != parsed.Manifest.Views {
				err = errors.New("пробное восстановление не совпало с архивом")
			}
		}
	}()
	if err != nil {
		return "", err
	}
	if policy.Encrypt {
		sealed, e := encryptBackupZIP(raw, pass)
		if e != nil {
			return "", e
		}
		check, e := parseAnyBackup(sealed)
		if e != nil {
			return "", e
		}
		if check.Manifest.StateSHA256 != parsed.Manifest.StateSHA256 {
			return "", errors.New("зашифрованный архив не прошёл проверку")
		}
		// The plaintext buffer is no longer needed; overwrite it before
		// publishing the ciphertext.
		for i := range raw {
			raw[i] = 0
		}
		raw = sealed
	}
	tempPath := filepath.Join(b.dir, ".writing-"+newID()+".part")
	file, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer os.Remove(tempPath)
	_, err = file.Write(raw)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = os.Rename(tempPath, filepath.Join(b.dir, name)); err != nil {
		return "", err
	}
	if automatic {
		b.mu.Lock()
		b.state.ManagedAuto = append(b.state.ManagedAuto, name)
		err = b.saveLocked()
		if err != nil {
			b.state.ManagedAuto = b.state.ManagedAuto[:len(b.state.ManagedAuto)-1]
		}
		b.mu.Unlock()
		if err != nil {
			return name, fmt.Errorf("архив создан, но запись реестра не удалась: %w", err)
		}
	}
	// Do not prune any old generation until the second location has been
	// independently verified by SHA-256. On error the local copy survives.
	replicas, err := mirrorArchive(ctx, b, policy, name, &http.Client{Timeout: 2 * time.Minute})
	b.mu.Lock()
	b.lastReplicas = replicas
	b.mu.Unlock()
	if err != nil {
		return name, err
	}
	if automatic {
		if err = b.pruneAuto(policy.Keep); err != nil {
			return name, fmt.Errorf("архив создан, но ротация не завершилась: %w", err)
		}
	}
	return name, nil
}

// Only our generated auto-*.zip files are removed; manual archives, unexpected
// files, symlinks, interrupted .part files and media are never rotated.
func (b *BackupAutomation) pruneAuto(keep int) error {
	b.mu.Lock()
	registered := append([]string(nil), b.state.ManagedAuto...)
	b.mu.Unlock()
	type entry struct {
		name string
		at   time.Time
	}
	listed := make([]entry, 0, len(registered))
	seen := make(map[string]bool)
	for _, name := range registered {
		if seen[name] || !strings.HasPrefix(name, "auto-") || !backupArchiveName.MatchString(name) {
			continue
		}
		seen[name] = true
		f, info, err := b.archiveFile(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} // user removed this generation
		if err != nil {
			return err
		} // do NOT prune a replaced or symlinked archive
		_ = f.Close()
		listed = append(listed, entry{name: name, at: info.ModTime()})
	}
	sort.Slice(listed, func(i, j int) bool {
		if listed[i].at.Equal(listed[j].at) {
			return listed[i].name > listed[j].name
		}
		return listed[i].at.After(listed[j].at)
	})
	retained := make([]string, 0, keep)
	for index, item := range listed {
		if index < keep {
			retained = append(retained, item.name)
			continue
		}
		if err := os.Remove(filepath.Join(b.dir, item.name)); err != nil {
			return err
		}
	}
	// Do not overwrite a concurrently edited policy. Only replace the managed
	// archive registry; new manual creation is serialized in the same worker.
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state.ManagedAuto = retained
	return b.saveLocked()
}

func (b *BackupAutomation) loop(ctx context.Context, m *Manager) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	b.queueScheduled(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.queueScheduled(time.Now())
		case req := <-b.requests:
			result := BackupAttempt{At: time.Now().UTC(), Action: req.action, Archive: req.archive}
			var err error
			switch req.action {
			case "manual", "scheduled":
				result.Archive, err = b.createArchive(ctx, m.store, req.action == "scheduled")
			case "verify":
				_, err = b.verifyFile(ctx, req.archive)
			default:
				err = errors.New("неизвестная операция")
			}
			if req.action == "manual" || req.action == "scheduled" {
				b.mu.Lock()
				result.Replicas = b.lastReplicas
				b.lastReplicas = ""
				b.mu.Unlock()
			}
			result.Success = err == nil
			if err != nil {
				result.Error = err.Error()
			}
			b.finish(result)
			if err != nil {
				m.logDiagnostic("error", "backup", "", "", "backup_failed", "Резервное копирование (%s): %v", req.action, err)
				if req.action == "scheduled" && b.snapshot().Policy.NotifyFailure {
					m.sendAlert("backup_failure", "", "", "scheduled-backup", "⚠️ Jeyvo: автоматическая резервная копия не создана или не прошла проверку. Откройте Настройки → Резервные копии для диагностики.")
				}
			} else {
				m.logDiagnostic("info", "backup", "", "", "backup_ok", "Резервная копия: %s (%s)", req.action, result.Archive)
			}
		}
	}
}

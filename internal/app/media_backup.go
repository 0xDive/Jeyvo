package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/mediarepo"
)

// Media archives live outside the app data directory and recording roots.
// 4.19 supports either a legacy clear repository or encrypted objects and manifests.
// Chunks are content-addressed and immutable; snapshots are published last.
// Incomplete runs may leave unreferenced blobs but never publish a partial snapshot.
const mediaChunkBytes = mediarepo.MaxChunkBytes
const mediaSnapshotLimit = mediarepo.MaxSnapshotBytes
const mediaSnapshotSchema = 1

var mediaSnapshotName = regexp.MustCompile(`^media-[0-9]{8}T[0-9]{6}Z-[a-f0-9]{16}\.json$`)
var mediaDigestName = regexp.MustCompile(`^[a-f0-9]{64}$`)

type MediaBackupPolicy struct {
	Repository string `json:"repository"`
	Enabled    bool   `json:"enabled"`
	Frequency  string `json:"frequency"`
	Hour       int    `json:"hour"`
	Minute     int    `json:"minute"`
	Weekday    int    `json:"weekday"`
	Keep       int    `json:"keep"`
	Encrypt    bool   `json:"encrypt"`
	WebDAVURL  string `json:"webdav_url"`
}
type MediaBackupRoot struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}
type MediaBackupFile struct {
	RecordID string   `json:"record_id"`
	Source   string   `json:"source"`
	RootID   string   `json:"root_id"`
	Relative string   `json:"relative"` // forward slashes; never absolute or ..
	Size     int64    `json:"size"`
	SHA256   string   `json:"sha256"`
	Chunks   []string `json:"chunks"`
}
type MediaBackupSnapshot struct {
	Format         string            `json:"format"`
	Schema         int               `json:"schema"`
	ID             string            `json:"id"`
	CreatedAt      time.Time         `json:"created_at"`
	ChunkBytes     int               `json:"chunk_bytes"`
	Roots          []MediaBackupRoot `json:"roots"`
	Files          []MediaBackupFile `json:"files"`
	Metadata       DiskState         `json:"metadata"`
	SkippedRecords int               `json:"skipped_records"`
	TotalBytes     int64             `json:"total_bytes"`
}
type MediaSnapshotSummary struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	Files      int       `json:"files"`
	Records    int       `json:"records"`
	TotalBytes int64     `json:"total_bytes"`
	Skipped    int       `json:"skipped"`
}
type MediaBackupStatus struct {
	KeyReady     bool                   `json:"key_ready"`
	GCEnabled    bool                   `json:"gc_enabled"`
	Attempts     []MediaBackupAttempt   `json:"attempts"`
	Policy       MediaBackupPolicy      `json:"policy"`
	Running      bool                   `json:"running"`
	Phase        string                 `json:"phase"`
	FilesDone    int                    `json:"files_done"`
	BytesDone    int64                  `json:"bytes_done"`
	LastError    string                 `json:"last_error,omitempty"`
	LastSuccess  *time.Time             `json:"last_success,omitempty"`
	LastSnapshot string                 `json:"last_snapshot,omitempty"`
	Snapshots    []MediaSnapshotSummary `json:"snapshots"`
}
type MediaBackups struct {
	scheduleFile  string
	schedule      MediaScheduleState
	gcTicket      mediaGCTicket
	mu            sync.Mutex
	file, dataDir string
	policy        MediaBackupPolicy
	running       bool
	phase         string
	filesDone     int
	bytesDone     int64
	lastError     string
	lastSuccess   *time.Time
	lastSnapshot  string
}

func newMediaBackups(dataDir string) *MediaBackups {
	m := &MediaBackups{file: filepath.Join(dataDir, "media-backup-policy.json"), scheduleFile: filepath.Join(dataDir, "media-backup-schedule.json"), dataDir: dataDir}
	raw, err := os.ReadFile(m.file)
	if err == nil {
		if e := strictBackupJSON(raw, &m.policy); e != nil {
			m.lastError = "Повреждена настройка медиарезервирования: " + e.Error()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		m.lastError = err.Error()
	}
	if m.policy.Keep == 0 {
		m.policy.Keep = 7
	}
	if m.policy.Frequency == "" {
		m.policy.Frequency = "daily"
	}
	m.loadSchedule()
	return m
}
func (m *MediaBackups) updatePolicy(p MediaBackupPolicy, state DiskState) error {
	if err := validateMediaRepository(p.Repository, filepath.Dir(m.file), state); err != nil {
		return err
	}
	if err := validateMediaPolicy(p); err != nil {
		return err
	}
	if p.Encrypt && !backupKeyReady() {
		return errors.New("ключ шифрования медиатеки не настроен")
	}
	if err := checkMediaRepoMode(p.Repository, p.Encrypt); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return errors.New("резервирование уже выполняется")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err = atomicfile.Write(m.file, raw, 0600); err != nil {
		return err
	}
	m.policy = p
	m.lastError = ""
	return nil
}
func (m *MediaBackups) status() MediaBackupStatus {
	m.mu.Lock()
	s := MediaBackupStatus{KeyReady: backupKeyReady(), GCEnabled: !m.running, Attempts: append([]MediaBackupAttempt(nil), m.schedule.Attempts...), Policy: m.policy, Running: m.running, Phase: m.phase, FilesDone: m.filesDone, BytesDone: m.bytesDone, LastError: m.lastError, LastSuccess: m.lastSuccess, LastSnapshot: m.lastSnapshot, Snapshots: []MediaSnapshotSummary{}}
	m.mu.Unlock()
	if s.Policy.Repository != "" {
		found, err := listMediaSnapshots(s.Policy.Repository)
		if err != nil {
			s.LastError = "Чтение копий: " + err.Error()
		} else {
			s.Snapshots = found
		}
	}
	return s
}
func (m *MediaBackups) launch(ctx context.Context, store *Store, verify string) error {
	return m.launchMode(ctx, store, verify, false, "")
}
func (m *MediaBackups) launchMode(ctx context.Context, store *Store, verify string, automated bool, slot string) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("уже выполняется резервирование или проверка")
	}
	repo := m.policy.Repository
	policy := m.policy
	if repo == "" {
		m.mu.Unlock()
		return errors.New("сначала настройте каталог на другом диске")
	}
	if err := validateMediaRepository(repo, m.dataDir, store.read()); err != nil {
		m.mu.Unlock()
		return err
	}
	m.running, m.filesDone, m.bytesDone = true, 0, 0
	if verify != "" {
		m.phase = "verify"
	} else {
		m.phase = "backup"
	}
	m.lastError = ""
	m.mu.Unlock()
	go func() {
		update := func(size int64) { m.mu.Lock(); m.filesDone++; m.bytesDone += size; m.mu.Unlock() }
		var id string
		var err error
		if verify == "" {
			id, err = createMediaSnapshotWithOptions(ctx, repo, m.dataDir, store, update, policy.Encrypt)
			if err == nil && policy.WebDAVURL != "" {
				err = syncMediaWebDAV(ctx, repo, id, policy.WebDAVURL)
			}
			if err == nil && automated {
				err = m.recordAutoSnapshotAndRotate(repo, id, policy.Keep)
			}
		} else {
			id = verify
			_, err = verifyMediaSnapshot(ctx, repo, verify)
		}
		m.mu.Lock()
		m.running = false
		m.phase = ""
		if err != nil {
			m.lastError = redactDiagnostics(err.Error())
		} else {
			now := time.Now().UTC()
			m.lastSuccess = &now
			m.lastSnapshot = id
		}
		m.mu.Unlock()
		if automated {
			m.finishSchedule(slot, id, err)
		}
	}()
	return nil
}
func mediaWithin(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && (rel == "." || (rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}
func noSymlinkAncestors(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for p := abs; ; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("путь содержит символическую ссылку: %s", p)
			}
			if p == abs && !info.IsDir() {
				return errors.New("путь должен быть каталогом")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if parent := filepath.Dir(p); parent == p {
			break
		}
	}
	return nil
}
func validateMediaRepository(repo, dataDir string, state DiskState) error {
	if repo == "" || !filepath.IsAbs(repo) || len(repo) > 4096 || strings.ContainsAny(repo, "\x00\r\n") {
		return errors.New("укажите абсолютный путь к отдельному каталогу медиакопий")
	}
	repo = filepath.Clean(repo)
	if filepath.Dir(repo) == repo {
		return errors.New("нельзя использовать корень диска")
	}
	if err := noSymlinkAncestors(repo); err != nil {
		return err
	}
	dataDir, _ = filepath.Abs(dataDir)
	if mediaWithin(repo, dataDir) || mediaWithin(dataDir, repo) {
		return errors.New("каталог копий должен находиться вне каталога данных")
	}
	roots := map[string]bool{}
	for _, rec := range state.Recordings {
		roots[rootForRecord(rec, state.Settings)] = true
	}
	roots[state.Settings.RecordingsDir] = true
	for _, ch := range state.Channels {
		if ch.Profile.RecordingsDir != "" {
			roots[ch.Profile.RecordingsDir] = true
		}
	}
	for root := range roots {
		if !filepath.IsAbs(root) {
			continue
		}
		root = filepath.Clean(root)
		if mediaWithin(repo, root) || mediaWithin(root, repo) {
			return errors.New("каталог копий пересекается с папкой записей")
		}
	}
	return nil
}
func mediaRepoDirs(repo string) error {
	if err := noSymlinkAncestors(repo); err != nil {
		return err
	}
	for _, dir := range []string{repo, filepath.Join(repo, "objects"), filepath.Join(repo, "snapshots")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := noSymlinkAncestors(dir); err != nil {
			return err
		}
	}
	return nil
}
func mediaObjectPath(repo, digest string) (string, error) {
	if !mediaDigestName.MatchString(digest) {
		return "", errors.New("неверный SHA-256 блока")
	}
	return filepath.Join(repo, "objects", digest[:2], digest), nil
}

func storeMediaChunkWithCodec(repo string, data []byte, codec *mediaCodec) (string, error) {
	hash := sha256.Sum256(data)
	digest := hex.EncodeToString(hash[:])
	target, _ := mediaObjectPath(repo, digest)
	if info, e := os.Lstat(target); e == nil {
		if !info.Mode().IsRegular() {
			return "", errors.New("объект хранилища подменён")
		}
		f, err := os.Open(target)
		if err != nil {
			return "", err
		}
		info, e = f.Stat()
		if e == nil && info.Mode().IsRegular() && info.Size() <= mediaChunkBytes+128 {
			raw, e := io.ReadAll(f)
			if e == nil {
				var clear []byte
				clear, e = codec.DecodeObject(digest, raw)
				if e == nil && len(clear) == len(data) {
					f.Close()
					return digest, nil
				}
			}
		}
		f.Close()
		return "", errors.New("существующий блок повреждён: " + digest)
	} else if !errors.Is(e, os.ErrNotExist) {
		return "", e
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	if err := noSymlinkAncestors(parent); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(parent, ".writing-")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	encoded, err := codec.EncodeObject(digest, data)
	if err != nil {
		temp.Close()
		return "", err
	}
	if err = temp.Chmod(0600); err == nil {
		_, err = temp.Write(encoded)
	}
	if err == nil {
		err = temp.Sync()
	}
	if e := temp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat(target); err == nil {
		return "", errors.New("блок появился одновременно с записью")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return digest, os.Rename(temp.Name(), target)
}
func validMediaRelative(rel string) bool {
	if rel == "" || strings.ContainsAny(rel, "\\\x00:") || strings.HasPrefix(rel, "/") {
		return false
	}
	// Valid on any host, including Windows. No platform-specific absolute path.
	for _, p := range strings.Split(rel, "/") {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return true
}
func mediaCandidate(path, root string, optional bool) (string, string, error) {
	if path == "" {
		if optional {
			return "", "", nil
		}
		return "", "", errors.New("нет пути основного файла")
	}
	full, err := validateDeletePath(path, root)
	if optional && errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(root, full)
	if err != nil {
		return "", "", err
	}
	rel = filepath.ToSlash(rel)
	if !validMediaRelative(rel) {
		return "", "", errors.New("неверный относительный путь")
	}
	return full, rel, nil
}
func snapshotMediaFile(ctx context.Context, repo, full, rel, rootID, recordID string, codec *mediaCodec) (MediaBackupFile, error) {
	result := MediaBackupFile{RecordID: recordID, Source: full, RootID: rootID, Relative: rel, Chunks: []string{}}
	file, err := os.Open(full)
	if err != nil {
		return result, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return result, err
	}
	if !before.Mode().IsRegular() {
		return result, errors.New("не обычный файл")
	}
	buf := make([]byte, mediaChunkBytes)
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		n, e := io.ReadFull(file, buf)
		if e != nil && !errors.Is(e, io.EOF) && !errors.Is(e, io.ErrUnexpectedEOF) {
			return result, e
		}
		if n > 0 {
			if _, err := h.Write(buf[:n]); err != nil {
				return result, err
			}
			chunk, err := storeMediaChunkWithCodec(repo, buf[:n], codec)
			if err != nil {
				return result, err
			}
			result.Chunks = append(result.Chunks, chunk)
			result.Size += int64(n)
		}
		if e != nil {
			break
		}
	}
	after, err := os.Stat(full)
	if err != nil {
		return result, err
	}
	if !after.Mode().IsRegular() || before.Size() != result.Size || after.Size() != result.Size || !before.ModTime().Equal(after.ModTime()) || !os.SameFile(before, after) {
		return result, errors.New("файл изменился во время копирования: " + filepath.Base(full))
	}
	result.SHA256 = hex.EncodeToString(h.Sum(nil))
	return result, nil
}
func createMediaSnapshot(ctx context.Context, repo, dataDir string, store *Store, progress func(int64)) (string, error) {
	return createMediaSnapshotWithOptions(ctx, repo, dataDir, store, progress, false)
}
func createMediaSnapshotWithOptions(ctx context.Context, repo, dataDir string, store *Store, progress func(int64), encrypted bool) (string, error) {
	source := snapshotForBackup(store)
	if err := validateMediaRepository(repo, dataDir, source); err != nil {
		return "", err
	}
	if err := mediaRepoDirs(repo); err != nil {
		return "", err
	}
	release, err := lockMediaRepository(repo)
	if err != nil {
		return "", err
	}
	defer release()
	codec, err := openMediaCodec(repo, encrypted, true)
	if err != nil {
		return "", err
	}
	if err := validatedBackupState(&source); err != nil {
		return "", err
	}
	id := "media-" + time.Now().UTC().Format("20060102T150405Z") + "-" + newID() + ".json"
	result := MediaBackupSnapshot{Format: "jeyvo-media-incremental", Schema: mediaSnapshotSchema, ID: id, CreatedAt: time.Now().UTC(), ChunkBytes: mediaChunkBytes, Roots: []MediaBackupRoot{}, Files: []MediaBackupFile{}}
	roots := map[string]string{}
	seen := map[string]bool{}
	included := []Record{}
	for _, rec := range source.Recordings {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if rec.Status == "recording" || rec.Status == "finalizing" || len(rec.Files) == 0 {
			result.SkippedRecords++
			continue
		}
		root := rootForRecord(rec, source.Settings)
		if !filepath.IsAbs(root) {
			result.SkippedRecords++
			continue
		}
		root = filepath.Clean(root)
		if _, err := os.Stat(root); err != nil {
			result.SkippedRecords++
			continue
		}
		// No symlinked recording roots, even if the actual file is regular.
		if err := noSymlinkAncestors(root); err != nil {
			return "", err
		}
		type candidate struct {
			path     string
			optional bool
		}
		candidates := make([]candidate, 0, len(rec.Files)+len(rec.SourceFiles)+5)
		for _, f := range rec.Files {
			candidates = append(candidates, candidate{f.Path, false})
		}
		for _, f := range rec.SourceFiles {
			candidates = append(candidates, candidate{f.Path, true})
		}
		for _, p := range recordSidecars(rec) {
			candidates = append(candidates, candidate{p, true})
		}
		variants, err := trackedRenditionFiles(rec, root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("варианты %s: %w", rec.ID, err)
		}
		for _, p := range variants {
			candidates = append(candidates, candidate{p, false})
		}
		type resolved struct{ full, rel string }
		batch := []resolved{}
		localSeen := map[string]bool{}
		skip := false
		for _, c := range candidates {
			full, rel, e := mediaCandidate(c.path, root, c.optional)
			if e != nil {
				if !c.optional && errors.Is(e, os.ErrNotExist) {
					skip = true
					break
				}
				return "", fmt.Errorf("файл %s: %w", rec.ID, e)
			}
			if full != "" && !localSeen[full] {
				batch = append(batch, resolved{full, rel})
				localSeen[full] = true
			}
		}
		if skip {
			result.SkippedRecords++
			continue
		}
		rootID, found := roots[root]
		if !found {
			rootID = fmt.Sprintf("root-%04d", len(roots)+1)
			roots[root] = rootID
			result.Roots = append(result.Roots, MediaBackupRoot{ID: rootID, Source: root})
		}
		for _, c := range batch {
			key := rootID + "/" + c.rel
			if seen[key] {
				continue
			}
			f, e := snapshotMediaFile(ctx, repo, c.full, c.rel, rootID, rec.ID, codec)
			if e != nil {
				return "", fmt.Errorf("копирование %s: %w", filepath.Base(c.full), e)
			}
			result.Files = append(result.Files, f)
			result.TotalBytes += f.Size
			seen[key] = true
			if progress != nil {
				progress(f.Size)
			}
		}
		included = append(included, rec)
	}
	source.Recordings = included
	result.Metadata = source
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	if len(raw) > mediaSnapshotLimit {
		return "", errors.New("манифест медиатеки превышает 128 МиБ")
	}
	raw, err = codec.EncodeSnapshot(id, raw)
	if err != nil {
		return "", err
	}
	// Publish only after every source file was copied and checked for mutation.
	if err := atomicfile.Write(filepath.Join(repo, "snapshots", id), raw, 0600); err != nil {
		return "", err
	}
	return id, nil
}
func readMediaSnapshot(repo, id string) (MediaBackupSnapshot, error) {
	codec, err := openMediaCodec(repo, false, false)
	if err != nil {
		return MediaBackupSnapshot{}, err
	}
	return readMediaSnapshotWithCodec(repo, id, codec)
}
func readMediaSnapshotWithCodec(repo, id string, codec *mediaCodec) (MediaBackupSnapshot, error) {
	var s MediaBackupSnapshot
	if !mediaSnapshotName.MatchString(id) {
		return s, errors.New("неверное имя снимка")
	}
	path := filepath.Join(repo, "snapshots", id)
	if err := noSymlinkAncestors(filepath.Dir(path)); err != nil {
		return s, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return s, err
	}
	if !info.Mode().IsRegular() || info.Size() > mediaSnapshotLimit+128 {
		return s, errors.New("неверный тип или размер снимка")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	clear, err := codec.DecodeSnapshot(id, raw)
	if err != nil {
		return s, err
	}
	if err := strictBackupJSON(clear, &s); err != nil {
		return s, err
	}
	if s.Format != "jeyvo-media-incremental" || s.Schema != mediaSnapshotSchema || s.ID != id || s.ChunkBytes != mediaChunkBytes || s.CreatedAt.IsZero() {
		return s, errors.New("неподдерживаемый снимок")
	}
	if len(s.Files) > 300000 || len(s.Roots) > 10000 || len(s.Metadata.Recordings) > 150000 {
		return s, errors.New("слишком большой снимок")
	}
	if err := validatedBackupState(&s.Metadata); err != nil {
		return s, err
	}
	roots := map[string]bool{}
	for _, r := range s.Roots {
		if r.ID == "" || roots[r.ID] || !portableAbsoluteBackupPath(r.Source) {
			return s, errors.New("повтор/ошибка исходного корня")
		}
		roots[r.ID] = true
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range s.Files {
		if !roots[f.RootID] || f.Source == "" || !validMediaRelative(f.Relative) || f.Size < 0 || !mediaDigestName.MatchString(f.SHA256) {
			return s, errors.New("неверный файл в снимке")
		}
		key := f.RootID + "/" + f.Relative
		if seen[key] {
			return s, errors.New("повтор пути в снимке")
		}
		seen[key] = true
		expected := int((f.Size + int64(mediaChunkBytes) - 1) / int64(mediaChunkBytes))
		if len(f.Chunks) != expected {
			return s, errors.New("неверное количество блоков")
		}
		for _, h := range f.Chunks {
			if !mediaDigestName.MatchString(h) {
				return s, errors.New("неверный хеш блока")
			}
		}
		total += f.Size
		if total < 0 {
			return s, errors.New("переполнение размера")
		}
	}
	if total != s.TotalBytes {
		return s, errors.New("размер снимка не совпадает")
	}
	return s, nil
}
func verifyMediaSnapshot(ctx context.Context, repo, id string) (MediaBackupSnapshot, error) {
	codec, err := openMediaCodec(repo, false, false)
	if err != nil {
		return MediaBackupSnapshot{}, err
	}
	s, err := readMediaSnapshotWithCodec(repo, id, codec)
	if err != nil {
		return s, err
	}
	for _, f := range s.Files {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		fileHash := sha256.New()
		var total int64
		for j, digest := range f.Chunks {
			block, err := readMediaChunkWithCodec(repo, digest, codec)
			if err != nil {
				return s, err
			}
			want := mediaChunkBytes
			if j == len(f.Chunks)-1 {
				want = int(f.Size - int64(j)*int64(mediaChunkBytes))
			}
			if len(block) != want {
				return s, fmt.Errorf("размер блока %s изменился", digest)
			}
			if _, err := fileHash.Write(block); err != nil {
				return s, err
			}
			total += int64(len(block))
		}
		if total != f.Size || hex.EncodeToString(fileHash.Sum(nil)) != f.SHA256 {
			return s, errors.New("повреждён файл записи: " + f.Relative)
		}
	}
	return s, nil
}
func listMediaSnapshots(repo string) ([]MediaSnapshotSummary, error) {
	codec, err := openMediaCodec(repo, false, false)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(filepath.Join(repo, "snapshots"))
	if errors.Is(err, os.ErrNotExist) {
		return []MediaSnapshotSummary{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("каталог снимков подменён")
	}
	entries, err := os.ReadDir(filepath.Join(repo, "snapshots"))
	if err != nil {
		return nil, err
	}
	out := []MediaSnapshotSummary{}
	for _, e := range entries {
		if !mediaSnapshotName.MatchString(e.Name()) {
			continue
		}
		s, err := readMediaSnapshotWithCodec(repo, e.Name(), codec)
		if err != nil {
			return nil, err
		}
		out = append(out, MediaSnapshotSummary{ID: s.ID, CreatedAt: s.CreatedAt, Files: len(s.Files), Records: len(s.Metadata.Recordings), TotalBytes: s.TotalBytes, Skipped: s.SkippedRecords})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

package app

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
)

// Backups are portable metadata snapshots. Media, per-video chat/markers,
// credentials, jobs, trash and diagnostic logs are intentionally excluded.
// Format v1 has exactly two entries so extraction never accepts filesystem
// paths from an untrusted archive.
const (
	backupSchema    = 1
	backupMaxUpload = 80 << 20
	backupMaxState  = 64 << 20
)

type backupManifest struct {
	Format              string    `json:"format"`
	Schema              int       `json:"schema"`
	CreatedAt           time.Time `json:"created_at"`
	AppVersion          string    `json:"app_version"`
	StateSHA256         string    `json:"state_sha256"`
	StateBytes          int       `json:"state_bytes"`
	Channels            int       `json:"channels"`
	Groups              int       `json:"groups"`
	Views               int       `json:"views"`
	Recordings          int       `json:"recordings"`
	IncludesMedia       bool      `json:"includes_media"`
	IncludesCredentials bool      `json:"includes_credentials"`
}

type portableBackup struct {
	Manifest backupManifest
	State    DiskState
}

func validatedBackupState(d *DiskState) error {
	if d.Settings.TelegramToken != "" {
		return errors.New("архив не должен содержать секрет Telegram")
	}
	s := d.Settings
	if s.RecordingsDir == "" || !portableAbsoluteBackupPath(s.RecordingsDir) || len(s.RecordingsDir) > 4096 || strings.ContainsAny(s.RecordingsDir, "\x00\r\n") ||
		(s.OutputContainer != "mp4" && s.OutputContainer != "mov" && s.OutputContainer != "ts") ||
		(s.VideoMode != "copy" && s.VideoMode != "h264" && s.VideoMode != "hevc") ||
		(s.VerifyMode != "fast" && s.VerifyMode != "full" && s.VerifyMode != "smart") ||
		(s.GPUBackend != "auto" && s.GPUBackend != "nvenc" && s.GPUBackend != "videotoolbox") ||
		!validEncodeProfile(s.EncodeProfile) ||
		(s.VideoMode != "copy" && s.OutputContainer == "ts") ||
		s.PollInterval < 5 || s.PollInterval > 300 ||
		s.EndGrace < 10 || s.EndGrace > 1800 ||
		s.StallTimeout < 15 || s.StallTimeout > 1800 ||
		s.MaxUncertain < 30 || s.MaxUncertain > 7200 ||
		s.MaxConcurrentCaptures < 0 || s.MaxConcurrentCaptures > 32 ||
		s.MinFreeGB < 0 || s.MinFreeGB > 1024 ||
		s.TrashRetentionDays < 0 || s.TrashRetentionDays > 365 ||
		s.ScratchRetentionDays < 0 || s.ScratchRetentionDays > 365 ||
		len(s.TelegramChatID) > 120 {
		return errors.New("настройки резервной копии не проходят проверку")
	}
	if err := validateNotificationRules(s.NotificationRules); err != nil {
		return err
	}
	if len(d.Channels) > 10000 || len(d.Views) > 200 || len(d.Recordings) > 150000 || len(d.Events) > 250 {
		return errors.New("слишком много записей, каналов или представлений")
	}
	if err := validateGroupTree(d.Groups); err != nil {
		return fmt.Errorf("папки: %w", err)
	}
	groupIDs := map[string]bool{}
	for _, g := range d.Groups {
		if groupIDs[g.ID] || len(g.ID) > 128 {
			return errors.New("повтор или неверный ID папки")
		}
		groupIDs[g.ID] = true
	}
	channelIDs, urls := map[string]bool{}, map[string]bool{}
	for _, ch := range d.Channels {
		if ch.ID == "" || len(ch.ID) > 128 || channelIDs[ch.ID] || urls[ch.URL] {
			return errors.New("повтор или пустой ID/URL канала")
		}
		channelIDs[ch.ID], urls[ch.URL] = true, true
		if ch.Profile.RecordingsDir != "" && !portableAbsoluteBackupPath(ch.Profile.RecordingsDir) {
			return errors.New("относительная папка канала")
		}
		check := ch
		if !filepath.IsAbs(check.Profile.RecordingsDir) {
			check.Profile.RecordingsDir = ""
		} // validated on source OS
		if err := validateChannel(check); err != nil {
			return fmt.Errorf("канал: %w", err)
		}
		if err := validateChannelGroupID(d.Groups, ch.GroupID); err != nil {
			return err
		}
	}
	viewIDs := map[string]bool{}
	for _, v := range d.Views {
		if v.ID == "" || len(v.ID) > 128 || viewIDs[v.ID] {
			return errors.New("повтор или пустой ID представления")
		}
		viewIDs[v.ID] = true
		if err := validateChannelView(v, d.Groups); err != nil {
			return err
		}
	}
	recIDs := map[string]bool{}
	for _, r := range d.Recordings {
		if r.ID == "" || len(r.ID) > 250 || recIDs[r.ID] {
			return errors.New("повтор или пустой ID записи")
		}
		recIDs[r.ID] = true
	}
	return nil
}

func snapshotForBackup(store *Store) DiskState {
	snapshot := store.read() // Full history, not just state.json's 100-record cache.
	snapshot.Settings.TelegramToken = ""
	// Access must be consciously enabled on each machine. Never include the
	// public hostname or activate remote access from a restored backup.
	snapshot.Settings.RemoteAccessMode = "local"
	snapshot.Settings.RemoteAccessOrigin = ""
	snapshot.Settings.RemoteTailscaleIP = ""
	for i := range snapshot.Events {
		snapshot.Events[i].Message = redactDiagnostics(snapshot.Events[i].Message)
	}
	for i := range snapshot.Recordings {
		r := &snapshot.Recordings[i]
		r.Reason = redactDiagnostics(r.Reason)
		r.Verification.Warning = redactDiagnostics(r.Verification.Warning)
		for j := range r.RemuxErrors {
			r.RemuxErrors[j] = redactDiagnostics(r.RemuxErrors[j])
		}
	}
	return snapshot
}

func createBackupZip(w io.Writer, snapshot DiskState) (backupManifest, error) {
	snapshot.Settings.TelegramToken = ""
	if err := validatedBackupState(&snapshot); err != nil {
		return backupManifest{}, err
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return backupManifest{}, err
	}
	if len(raw) > backupMaxState {
		return backupManifest{}, errors.New("метаданные превышают лимит резервного архива (64 МиБ)")
	}
	digest := sha256.Sum256(raw)
	manifest := backupManifest{Format: "jeyvo-metadata", Schema: backupSchema, CreatedAt: time.Now().UTC(), AppVersion: version,
		StateSHA256: hex.EncodeToString(digest[:]), StateBytes: len(raw), Channels: len(snapshot.Channels), Groups: len(snapshot.Groups),
		Views: len(snapshot.Views), Recordings: len(snapshot.Recordings)}
	mb, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return backupManifest{}, err
	}
	zw := zip.NewWriter(w)
	for _, item := range []struct {
		name string
		data []byte
	}{{"manifest.json", mb}, {"metadata.json", raw}} {
		f, e := zw.Create(item.name)
		if e != nil {
			_ = zw.Close()
			return backupManifest{}, e
		}
		if _, e = f.Write(item.data); e != nil {
			_ = zw.Close()
			return backupManifest{}, e
		}
	}
	if err := zw.Close(); err != nil {
		return backupManifest{}, err
	}
	return manifest, nil
}

func parseBackupZip(raw []byte) (portableBackup, error) {
	var result portableBackup
	if len(raw) == 0 || len(raw) > backupMaxUpload {
		return result, errors.New("размер ZIP должен быть от 1 байта до 80 МиБ")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return result, fmt.Errorf("повреждённый ZIP: %w", err)
	}
	if len(zr.File) != 2 {
		return result, errors.New("неверная структура ZIP")
	}
	entries := map[string][]byte{}
	for _, f := range zr.File {
		limit := uint64(backupMaxState)
		if f.Name == "manifest.json" {
			limit = 8192
		}
		if f.Name != "manifest.json" && f.Name != "metadata.json" {
			return result, errors.New("недопустимое имя в архиве")
		}
		if _, exists := entries[f.Name]; exists || !f.Mode().IsRegular() || f.UncompressedSize64 > limit {
			return result, errors.New("неверный тип, повтор или размер файла ZIP")
		}
		reader, e := f.Open()
		if e != nil {
			return result, e
		}
		b, e := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
		closeErr := reader.Close()
		if e != nil {
			return result, e
		}
		if closeErr != nil {
			return result, closeErr
		}
		if uint64(len(b)) > limit || uint64(len(b)) != f.UncompressedSize64 {
			return result, errors.New("несовпадение размера ZIP")
		}
		entries[f.Name] = b
	}
	if entries["manifest.json"] == nil || entries["metadata.json"] == nil {
		return result, errors.New("не хватает файлов архива")
	}
	if err := strictBackupJSON(entries["manifest.json"], &result.Manifest); err != nil {
		return result, fmt.Errorf("manifest.json: %w", err)
	}
	m := result.Manifest
	if m.Format != "jeyvo-metadata" || m.Schema != backupSchema || m.IncludesMedia || m.IncludesCredentials || m.CreatedAt.IsZero() {
		return result, errors.New("неподдерживаемый формат резервной копии")
	}
	digest := sha256.Sum256(entries["metadata.json"])
	if m.StateBytes != len(entries["metadata.json"]) || !strings.EqualFold(m.StateSHA256, hex.EncodeToString(digest[:])) {
		return result, errors.New("контрольная сумма или размер метаданных не совпадают")
	}
	if err := strictBackupJSON(entries["metadata.json"], &result.State); err != nil {
		return result, fmt.Errorf("metadata.json: %w", err)
	}
	if err := validatedBackupState(&result.State); err != nil {
		return result, err
	}
	if m.Channels != len(result.State.Channels) || m.Groups != len(result.State.Groups) || m.Views != len(result.State.Views) || m.Recordings != len(result.State.Recordings) {
		return result, errors.New("счётчики манифеста не совпадают")
	}
	return result, nil
}

func strictBackupJSON(raw []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("лишние данные JSON")
	}
	return nil
}

// Live restoration updates only configuration. Existing recordings, Telegram
// token, alerts history, local media paths and jobs are never overwritten.
func (s *Store) restoreBackupSettings(data DiskState) error {
	if err := validatedBackupState(&data); err != nil {
		return err
	}
	return s.change(func(current *DiskState) error {
		incoming := data.Settings
		incoming.RecordingsDir = current.Settings.RecordingsDir
		for i := range data.Channels {
			if !filepath.IsAbs(data.Channels[i].Profile.RecordingsDir) {
				data.Channels[i].Profile.RecordingsDir = ""
			}
		}
		incoming.TelegramToken = current.Settings.TelegramToken
		incoming.TelegramChatID = current.Settings.TelegramChatID
		incoming.RemoteAccessMode = current.Settings.RemoteAccessMode
		incoming.RemoteAccessOrigin = current.Settings.RemoteAccessOrigin
		incoming.RemoteAccessPort = current.Settings.RemoteAccessPort
		incoming.RemoteTailscaleIP = current.Settings.RemoteTailscaleIP
		current.Settings = incoming
		current.Channels = append([]Channel{}, data.Channels...)
		current.Groups = append([]ChannelGroup{}, data.Groups...)
		current.Views = append([]ChannelView{}, data.Views...)
		return nil
	})
}

// Full restore is OFFLINE ONLY. To avoid clobbering existing histories, it
// requires a fresh empty data directory, with the process lock already held.
func restoreBackupToFreshDataDir(dataDir string, b portableBackup) error {
	if err := validatedBackupState(&b.State); err != nil {
		return err
	}
	statePath := filepath.Join(dataDir, "state.json")
	historyPath := filepath.Join(dataDir, "history")
	for _, p := range []string{statePath, historyPath, filepath.Join(dataDir, "telegram.secret")} {
		if _, err := os.Lstat(p); err == nil {
			return errors.New("папка данных уже содержит состояние/историю/секрет; укажите новую пустую папку")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	stage, err := os.MkdirTemp(dataDir, ".backup-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	histStage := filepath.Join(stage, "history")
	if err := os.Mkdir(histStage, 0700); err != nil {
		return err
	}
	snapshot := b.State
	snapshot.Settings.TelegramToken = ""
	snapshot.Settings.RemoteAccessMode = "local"
	snapshot.Settings.RemoteAccessOrigin = ""
	snapshot.Settings.RemoteTailscaleIP = ""
	// Paths from another OS cannot be used literally on this host. Preserve
	// metadata while falling back to the new installation defaults.
	if !filepath.IsAbs(snapshot.Settings.RecordingsDir) {
		snapshot.Settings.RecordingsDir = defaultSettings(dataDir).RecordingsDir
	}
	for i := range snapshot.Channels {
		if !filepath.IsAbs(snapshot.Channels[i].Profile.RecordingsDir) {
			snapshot.Channels[i].Profile.RecordingsDir = ""
		}
	}
	// Rebuild per-record documents so the whole archive history survives a
	// subsequent newStore load (state.json caches only recent records).
	sort.Slice(snapshot.Recordings, func(i, j int) bool { return snapshot.Recordings[i].StartedAt.After(snapshot.Recordings[j].StartedAt) })
	for _, rec := range snapshot.Recordings {
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := atomicfile.Write(filepath.Join(histStage, historyFileName(rec.ID)), raw, 0600); err != nil {
			return err
		}
	}
	if len(snapshot.Recordings) > 100 {
		snapshot.Recordings = snapshot.Recordings[:100]
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(stage, "state.json"), raw, 0600); err != nil {
		return err
	}
	if err := os.Rename(histStage, historyPath); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(stage, "state.json"), statePath); err != nil {
		_ = os.RemoveAll(historyPath) // do not leave a falsely complete installation
		return err
	}
	return nil
}

// Standalone backup creation/restore share the exact format with HTTP API.
func writeBackupFile(path string, st *Store) error {
	if _, err := os.Lstat(path); err == nil {
		return errors.New("файл резервной копии уже существует")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	encrypted := strings.HasSuffix(strings.ToLower(path), ".jvbak")
	var pass string
	if encrypted {
		var err error
		pass, err = backupPassphrase()
		if err != nil {
			return err
		}
	}
	var plain bytes.Buffer
	if _, err := createBackupZip(&plain, snapshotForBackup(st)); err != nil {
		return err
	}
	contents := plain.Bytes()
	if encrypted {
		sealed, err := encryptBackupZIP(contents, pass)
		for i := range contents {
			contents[i] = 0
		}
		if err != nil {
			return err
		}
		contents = sealed
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err = out.Write(contents); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err = out.Sync(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// Cross-platform backups accept common absolute paths from Windows or Unix.
// On restore, paths not native to the receiving OS are reset to defaults.
func portableAbsoluteBackupPath(p string) bool {
	if p == "" || len(p) > 4096 || strings.ContainsAny(p, "\x00\r\n") {
		return false
	}
	if filepath.IsAbs(p) {
		return true
	}
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, `\\`) && len(strings.TrimLeft(p, `\`)) > 2
}

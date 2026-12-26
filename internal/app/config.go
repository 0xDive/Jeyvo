package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/mediaverify"
	"github.com/0xDive/jeyvo/internal/privatefile"
	"github.com/0xDive/jeyvo/internal/recorder"
)

type Channel struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	URL        string            `json:"url"`
	Quality    string            `json:"quality"`
	GroupID    string            `json:"group_id,omitempty"`
	Enabled    bool              `json:"enabled"`
	Profile    ChannelProfile    `json:"profile,omitempty"`
	Automation ChannelAutomation `json:"automation,omitempty"`
}

type Settings struct {
	RemoteAccessMode      string            `json:"remote_access_mode,omitempty"`   // local (default), proxy, tailscale
	RemoteAccessOrigin    string            `json:"remote_access_origin,omitempty"` // exact public HTTPS origin of tunnel
	RemoteAccessPort      int               `json:"remote_access_port,omitempty"`   // secondary protected listener; default 8766
	RemoteTailscaleIP     string            `json:"remote_tailscale_ip,omitempty"`  // optionally pin 100.64/10 address
	RecordingsDir         string            `json:"recordings_dir"`
	OutputContainer       string            `json:"output_container"` // mp4 (default), mov, ts
	KeepSourceTS          bool              `json:"keep_source_ts"`
	DisableJoinEncode     bool              `json:"disable_join_encode,omitempty"`
	AutoFillVOD           bool              `json:"auto_fill_vod"`
	TwitchSkipAds         bool              `json:"twitch_skip_ads"` // skip flagged Twitch preroll/midroll segments
	VideoMode             string            `json:"video_mode"`
	VerifyMode            string            `json:"verify_mode"`     // smart (default), fast, full
	GPUBackend            string            `json:"gpu_backend"`     // auto, nvenc, videotoolbox
	EncodeProfile         string            `json:"encode_profile"`  // fast, balanced, quality
	HardwareDecode        bool              `json:"hardware_decode"` // opt-in: decoder acceleration does not imply zero-copy pipeline
	PollInterval          int               `json:"poll_interval"`
	MaxConcurrentCaptures int               `json:"max_concurrent_captures"`
	EndGrace              int               `json:"end_grace"`
	StallTimeout          int               `json:"stall_timeout"`
	MaxUncertain          int               `json:"max_uncertain"`
	MinFreeGB             int               `json:"min_free_gb"`
	TrashRetentionDays    int               `json:"trash_retention_days"`
	ScratchRetentionDays  int               `json:"scratch_retention_days"`
	TelegramToken         string            `json:"telegram_token"`
	TelegramChatID        string            `json:"telegram_chat_id"`
	NotificationRules     NotificationRules `json:"notification_rules"`
}

type PublicSettings struct {
	RemoteAccessMode      string            `json:"remote_access_mode"`
	RemoteAccessOrigin    string            `json:"remote_access_origin"`
	RemoteAccessPort      int               `json:"remote_access_port"`
	RemoteTailscaleIP     string            `json:"remote_tailscale_ip"`
	RemoteAccessKeySet    bool              `json:"remote_access_key_set"`
	RecordingsDir         string            `json:"recordings_dir"`
	OutputContainer       string            `json:"output_container"`
	KeepSourceTS          bool              `json:"keep_source_ts"`
	DisableJoinEncode     bool              `json:"disable_join_encode,omitempty"`
	AutoFillVOD           bool              `json:"auto_fill_vod"`
	TwitchSkipAds         bool              `json:"twitch_skip_ads"`
	VideoMode             string            `json:"video_mode"`
	VerifyMode            string            `json:"verify_mode"`
	GPUBackend            string            `json:"gpu_backend"`
	EncodeProfile         string            `json:"encode_profile"`
	HardwareDecode        bool              `json:"hardware_decode"`
	PollInterval          int               `json:"poll_interval"`
	MaxConcurrentCaptures int               `json:"max_concurrent_captures"`
	EndGrace              int               `json:"end_grace"`
	StallTimeout          int               `json:"stall_timeout"`
	MaxUncertain          int               `json:"max_uncertain"`
	MinFreeGB             int               `json:"min_free_gb"`
	TrashRetentionDays    int               `json:"trash_retention_days"`
	ScratchRetentionDays  int               `json:"scratch_retention_days"`
	TelegramChatID        string            `json:"telegram_chat_id"`
	TelegramTokenSaved    bool              `json:"telegram_token_saved"`
	TelegramConnected     bool              `json:"telegram_connected"`
	NotificationRules     NotificationRules `json:"notification_rules"`
}

func publicSettings(s Settings) PublicSettings {
	return PublicSettings{
		RemoteAccessMode: remoteMode(s), RemoteAccessOrigin: s.RemoteAccessOrigin, RemoteAccessPort: remotePort(s), RemoteTailscaleIP: s.RemoteTailscaleIP,
		RecordingsDir: s.RecordingsDir, OutputContainer: s.OutputContainer, KeepSourceTS: s.KeepSourceTS, DisableJoinEncode: s.DisableJoinEncode, AutoFillVOD: s.AutoFillVOD, TwitchSkipAds: s.TwitchSkipAds, VideoMode: s.VideoMode, VerifyMode: s.VerifyMode, GPUBackend: s.GPUBackend, EncodeProfile: normalizedEncodeProfile(s.EncodeProfile), HardwareDecode: s.HardwareDecode,
		PollInterval: s.PollInterval, MaxConcurrentCaptures: s.MaxConcurrentCaptures, EndGrace: s.EndGrace, StallTimeout: s.StallTimeout,
		MaxUncertain: s.MaxUncertain, MinFreeGB: s.MinFreeGB, TrashRetentionDays: s.TrashRetentionDays, ScratchRetentionDays: s.ScratchRetentionDays, TelegramChatID: s.TelegramChatID,
		TelegramTokenSaved: s.TelegramToken != "", TelegramConnected: s.TelegramToken != "" && s.TelegramChatID != "", NotificationRules: s.NotificationRules,
	}
}

type Part struct {
	Path     string  `json:"path"`
	Bytes    int64   `json:"bytes"`
	Duration float64 `json:"duration_seconds"`
	// Why capture sealed this source file. Empty for finished/end-of-stream.
	BoundaryReason string `json:"boundary_reason,omitempty"`
}

type Record struct {
	DismissedIssue         string             `json:"dismissed_issue,omitempty"`
	RecordingsRoot         string             `json:"recordings_root,omitempty"` // Root in force when the record was started.
	ChatFile               string             `json:"chat_file,omitempty"`
	SourceHasSeparateAudio bool               `json:"source_has_separate_audio,omitempty"`
	TwitchLogin            string             `json:"twitch_login,omitempty"`
	SuppressNotifications  bool               `json:"suppress_notifications,omitempty"`
	Verification           mediaverify.Result `json:"verification,omitempty"`
	outputStem             string             `json:"-"`
	OutputStem             string             `json:"output_stem,omitempty"`
	ID                     string             `json:"id"`
	ChannelID              string             `json:"channel_id"`
	Name                   string             `json:"name"`
	Title                  string             `json:"title"`
	Platform               string             `json:"platform"`
	Status                 string             `json:"status"`
	CaptureEndState        string             `json:"capture_end_state,omitempty"` // intended outcome persisted before finalization
	Reason                 string             `json:"reason,omitempty"`
	RemuxErrors            []string           `json:"remux_errors,omitempty"`
	AdsFiltered            int                `json:"ads_filtered_segments,omitempty"`
	AdsSeconds             float64            `json:"ads_filtered_seconds,omitempty"`
	MissingSegments        uint64             `json:"missing_segments,omitempty"`
	Reconnects             int                `json:"reconnects,omitempty"`
	SegmentRetries         uint64             `json:"segment_retries,omitempty"`
	RecoveredSegments      uint64             `json:"recovered_segments,omitempty"`
	StartedAt              time.Time          `json:"started_at"`
	EndedAt                *time.Time         `json:"ended_at,omitempty"`
	DurationSeconds        float64            `json:"duration_seconds"`
	Bytes                  int64              `json:"bytes"`
	Files                  []Part             `json:"files"`
	SourceFiles            []Part             `json:"source_files,omitempty"`
	RecoveryPartial        bool               `json:"recovery_partial,omitempty"`
	ImportSourceURL        string             `json:"import_source_url,omitempty"`
	ImportVODID            string             `json:"import_vod_id,omitempty"`
	ImportChannelLogin     string             `json:"import_channel_login,omitempty"`   // Stable platform slug, not the display name.
	ImportBroadcastKnown   *bool              `json:"import_broadcast_known,omitempty"` // nil: legacy archive; false: imported without platform time.
	ImportChatStatus       string             `json:"import_chat_status,omitempty"`
	ImportChatError        string             `json:"import_chat_error,omitempty"`
}

type Event struct {
	At      time.Time `json:"at"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

type DiskState struct {
	Settings   Settings       `json:"settings"`
	Channels   []Channel      `json:"channels"`
	Groups     []ChannelGroup `json:"channel_groups"`
	Views      []ChannelView  `json:"channel_views"`
	Recordings []Record       `json:"recordings"`
	Events     []Event        `json:"events"`
}

type Store struct {
	remoteKeyFile string
	remoteKeyHash [32]byte
	remoteKeySet  bool
	accessRuntime remoteWebRuntime
	accessAudit   remoteAccessActivity
	mu            sync.RWMutex
	actionsMu     sync.Mutex
	file          string
	historyDir    string
	secretFile    string
	data          DiskState
}

func defaultSettings(dataDir string) Settings {
	home, err := os.UserHomeDir()
	if err != nil {
		home = dataDir
	}
	return Settings{RemoteAccessMode: "local", RemoteAccessPort: 8766, RecordingsDir: filepath.Join(home, "Jeyvo_Recordings"), OutputContainer: "mp4", TwitchSkipAds: true, VideoMode: "copy", VerifyMode: "smart", GPUBackend: "auto", EncodeProfile: EncodeBalanced, PollInterval: 15, EndGrace: 40, StallTimeout: 60, MaxUncertain: 600, MinFreeGB: 2, NotificationRules: defaultNotificationRules()}
}

func newStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	st := &Store{file: filepath.Join(dataDir, "state.json"), historyDir: filepath.Join(dataDir, "history"), secretFile: filepath.Join(dataDir, "telegram.secret"), remoteKeyFile: filepath.Join(dataDir, "remote_access.secret")}
	raw, err := os.ReadFile(st.file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &st.data); err != nil {
			return nil, fmt.Errorf("не удалось прочитать %s: %w", st.file, err)
		}
	}
	// v4 moves bot credentials out of state.json. On Windows the secret
	// document is also encrypted using the current user's DPAPI key.
	if secret, e := privatefile.Read(st.secretFile); e == nil {
		st.data.Settings.TelegramToken = string(secret)
	} else if errors.Is(e, os.ErrNotExist) && st.data.Settings.TelegramToken != "" {
		if err := privatefile.Write(st.secretFile, []byte(st.data.Settings.TelegramToken)); err != nil {
			return nil, err
		}
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return nil, fmt.Errorf("telegram secret: %w", e)
	}
	// The remote key is never part of state.json or the portable backup.
	// privatefile encrypts it with DPAPI on Windows and uses 0600 on Unix.
	if rawKey, e := privatefile.Read(st.remoteKeyFile); e == nil {
		if len(rawKey) != sha256.Size {
			return nil, errors.New("повреждён файл ключа удалённого доступа")
		}
		copy(st.remoteKeyHash[:], rawKey)
		st.remoteKeySet = true
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, fmt.Errorf("ключ удалённого доступа: %w", e)
	}
	if st.data.Settings.PollInterval == 0 {
		st.data.Settings = defaultSettings(dataDir)
	}
	if st.data.Settings.RemoteAccessMode == "" {
		st.data.Settings.RemoteAccessMode = "local"
	}
	if st.data.Settings.RemoteAccessPort == 0 {
		st.data.Settings.RemoteAccessPort = 8766
	}
	if err := validateRemoteSettings(st.data.Settings); err != nil {
		// Never expose an old/malformed remote setting on startup.
		st.data.Settings.RemoteAccessMode = "local"
	}
	// Existing 2.0 configuration files did not contain OutputContainer.
	if st.data.Settings.OutputContainer == "" {
		st.data.Settings.OutputContainer = "mp4"
	}
	if st.data.Settings.VideoMode == "" {
		st.data.Settings.VideoMode = "copy"
	}
	if st.data.Settings.VerifyMode == "" {
		st.data.Settings.VerifyMode = "fast"
	}
	if st.data.Settings.GPUBackend == "" {
		st.data.Settings.GPUBackend = "auto"
	}
	st.data.Settings.EncodeProfile = normalizedEncodeProfile(st.data.Settings.EncodeProfile)
	// v3.0 files lack this field. Preserve an explicitly disabled value on reload.
	var previous struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &previous) == nil {
		if _, exists := previous.Settings["twitch_skip_ads"]; !exists {
			st.data.Settings.TwitchSkipAds = true
		}
		if _, exists := previous.Settings["min_free_gb"]; !exists {
			st.data.Settings.MinFreeGB = 2
		}
		if _, exists := previous.Settings["notification_rules"]; !exists {
			st.data.Settings.NotificationRules = defaultNotificationRules()
		}
	}
	if st.data.Channels == nil {
		st.data.Channels = []Channel{}
	}
	if st.data.Groups == nil {
		st.data.Groups = []ChannelGroup{}
	}
	if st.data.Views == nil {
		st.data.Views = []ChannelView{}
	}
	if st.data.Recordings == nil {
		st.data.Recordings = []Record{}
	}
	if err := st.loadHistory(); err != nil {
		return nil, err
	}
	if err := st.recoverDeletions(); err != nil {
		return nil, fmt.Errorf("восстановление удаления файлов: %w", err)
	}
	if err := st.recoverTrash(); err != nil {
		return nil, fmt.Errorf("восстановление корзины: %w", err)
	}

	if st.data.Events == nil {
		st.data.Events = []Event{}
	}
	// An unclean shutdown should never leave a misleading "recording" status.
	for i := range st.data.Recordings {
		r := &st.data.Recordings[i]
		if r.Status == "recording" {
			r.Status = "interrupted"
			r.Reason = "Процесс был завершён без остановки записи"
			n := time.Now()
			r.EndedAt = &n
		}
	}
	if err := st.persistLocked(); err != nil {
		return nil, err
	}
	return st, nil
}

func (s *Store) persistLocked() error {
	snapshot := s.data
	snapshot.Settings.TelegramToken = ""
	// state.json remains a backward-compatible *recent* snapshot; the
	// complete history lives in atomic per-record documents.
	if len(snapshot.Recordings) > 100 {
		snapshot.Recordings = snapshot.Recordings[:100]
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.file, data, 0600)
}

func historyFileName(id string) string {
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:]) + ".json"
}
func (s *Store) saveRecordLocked(rec Record) error {
	if rec.ID == "" {
		return errors.New("recording id is missing")
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(s.historyDir, historyFileName(rec.ID)), data, 0600)
}
func (s *Store) loadHistory() error {
	if err := os.MkdirAll(s.historyDir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.historyDir)
	if err != nil {
		return err
	}
	found := make(map[string]Record, len(s.data.Recordings))
	for _, rec := range s.data.Recordings {
		if rec.ID != "" {
			found[rec.ID] = rec
		}
	}
	// On first upgrade migrate old state.json before reducing its snapshot.
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.historyDir, entry.Name()))
		if err != nil {
			return err
		}
		var rec Record
		if err = json.Unmarshal(raw, &rec); err != nil {
			return fmt.Errorf("history file %s: %w", entry.Name(), err)
		}
		if rec.ID == "" || historyFileName(rec.ID) != entry.Name() {
			return fmt.Errorf("invalid history filename %s", entry.Name())
		}
		found[rec.ID] = rec
	}
	for id, rec := range found {
		if _, err := os.Stat(filepath.Join(s.historyDir, historyFileName(id))); errors.Is(err, os.ErrNotExist) {
			if err = s.saveRecordLocked(rec); err != nil {
				return fmt.Errorf("migrating old recording %s: %w", id, err)
			}
		} else if err != nil {
			return err
		}
	}
	s.data.Recordings = s.data.Recordings[:0]
	for _, rec := range found {
		s.data.Recordings = append(s.data.Recordings, rec)
	}
	sort.Slice(s.data.Recordings, func(i, j int) bool {
		a, b := s.data.Recordings[i], s.data.Recordings[j]
		if a.StartedAt.Equal(b.StartedAt) {
			return a.ID > b.ID
		}
		return a.StartedAt.After(b.StartedAt)
	})
	return nil
}
func (s *Store) recordsPage(limit, offset int, query, status string) ([]Record, int) {
	return s.recordsPageFiltered(limit, offset, query, status, "", "")
}

// Filters run on the complete history, not on a single loaded page.
func (s *Store) recordsPageFiltered(limit, offset int, query, status, channel, verification string) ([]Record, int) {
	if limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	query = strings.ToLower(strings.TrimSpace(query))
	channel = strings.ToLower(strings.TrimSpace(channel))
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := 0
	result := make([]Record, 0, limit)
	for _, r := range s.data.Recordings {
		if status != "" && r.Status != status {
			continue
		}
		if channel != "" && !strings.Contains(strings.ToLower(r.Name), channel) && !strings.EqualFold(r.ChannelID, channel) {
			continue
		}
		if verification != "" && r.Verification.Status != verification {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(r.Name+" "+r.Title+" "+r.Platform), query) {
			continue
		}
		if total >= offset && len(result) < limit {
			result = append(result, r)
		}
		total++
	}
	// Return a detached copy; the next capture progress must not mutate it.
	raw, _ := json.Marshal(result)
	var cloned []Record
	_ = json.Unmarshal(raw, &cloned)
	return cloned, total
}

func (s *Store) read() DiskState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	// Isolate nested slices from concurrent writes via copying through JSON.
	b, _ := json.Marshal(s.data)
	var d DiskState
	_ = json.Unmarshal(b, &d)
	return d
}

func (s *Store) change(fn func(*DiskState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// On persistence failure restore the previous in-memory state.
	b, _ := json.Marshal(s.data)
	if err := fn(&s.data); err != nil {
		// Unmarshal into a fresh value: decoding over a previously modified
		// struct can retain fields omitted by `omitempty`, breaking rollback.
		var restored DiskState
		_ = json.Unmarshal(b, &restored)
		s.data = restored
		return err
	}
	var previous DiskState
	_ = json.Unmarshal(b, &previous)
	secretsChanged := previous.Settings.TelegramToken != s.data.Settings.TelegramToken
	if secretsChanged {
		if err := privatefile.Write(s.secretFile, []byte(s.data.Settings.TelegramToken)); err != nil {
			s.data = previous
			return err
		}
	}
	if err := s.persistLocked(); err != nil {
		if secretsChanged {
			_ = privatefile.Write(s.secretFile, []byte(previous.Settings.TelegramToken))
		}
		s.data = previous
		return err
	}
	return nil
}

func (s *Store) appendEvent(level, msg string) {
	_ = s.change(func(d *DiskState) error {
		d.Events = append([]Event{{time.Now(), level, msg}}, d.Events...)
		if len(d.Events) > 250 {
			d.Events = d.Events[:250]
		}
		return nil
	})
}

// cloneRecord detaches mutable collection buffers and optional pointers from
// the capture worker before a record enters the store. A struct assignment
// alone keeps the SourceFiles backing array shared with the live recorder,
// allowing writes outside s.mu to race with state snapshots and persistence.
func cloneRecord(r Record) Record {
	stored := r
	stored.Files = append([]Part(nil), r.Files...)
	stored.SourceFiles = append([]Part(nil), r.SourceFiles...)
	stored.RemuxErrors = append([]string(nil), r.RemuxErrors...)
	if r.EndedAt != nil {
		end := *r.EndedAt
		stored.EndedAt = &end
	}
	if r.ImportBroadcastKnown != nil {
		known := *r.ImportBroadcastKnown
		stored.ImportBroadcastKnown = &known
	}
	return stored
}

func (s *Store) addRecord(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, old := range s.data.Recordings {
		if old.ID == r.ID {
			return errors.New("record id already exists")
		}
	}
	stored := cloneRecord(r)
	if err := s.saveRecordLocked(stored); err != nil {
		return err
	}
	s.data.Recordings = append([]Record{stored}, s.data.Recordings...)
	return nil
}

func (s *Store) updateRecord(r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Recordings {
		if s.data.Recordings[i].ID == r.ID {
			stored := cloneRecord(r)
			// Persist the history path BEFORE source chunks are ever removed.
			if err := s.saveRecordLocked(stored); err != nil {
				return err
			}
			s.data.Recordings[i] = stored
			return nil
		}
	}
	return errors.New("запись удалена из истории")
}

func (s *Store) addChannel(ch Channel) error {
	return s.change(func(d *DiskState) error {
		if err := validateChannelGroupID(d.Groups, ch.GroupID); err != nil {
			return err
		}
		for _, existing := range d.Channels {
			if existing.URL == ch.URL {
				return errors.New("этот канал уже добавлен")
			}
		}
		d.Channels = append(d.Channels, ch)
		return nil
	})
}

func validateChannel(ch Channel) error {
	if err := validateInputURL(ch.URL); err != nil {
		return err
	}
	if len([]rune(ch.Name)) > 100 {
		return errors.New("длинное название")
	}
	if ch.Quality == "" {
		return errors.New("выберите качество")
	}
	if err := validateChannelProfile(ch.Profile); err != nil {
		return err
	}
	if err := recorder.Validate(ch.Automation); err != nil {
		return err
	}
	if len(ch.Quality) > 100 {
		return errors.New("слишком длинная настройка качества")
	}
	return nil
}

func (s *Store) patchChannel(id string, patch map[string]json.RawMessage) (Channel, error) {
	var updated Channel
	err := s.change(func(d *DiskState) error {
		for i := range d.Channels {
			if d.Channels[i].ID == id {
				old := d.Channels[i]
				ch := old
				for k, v := range patch {
					var e error
					switch k {
					case "name":
						e = json.Unmarshal(v, &ch.Name)
					case "url":
						e = json.Unmarshal(v, &ch.URL)
					case "quality":
						e = json.Unmarshal(v, &ch.Quality)
					case "group_id":
						e = json.Unmarshal(v, &ch.GroupID)
					case "enabled":
						e = json.Unmarshal(v, &ch.Enabled)
					case "profile":
						e = json.Unmarshal(v, &ch.Profile)
					case "automation":
						e = recorder.Decode(v, &ch.Automation)
					default:
						return fmt.Errorf("неизвестное поле %q", k)
					}
					if e != nil {
						return fmt.Errorf("некорректное поле %q", k)
					}
				}
				ch.URL = strings.TrimSpace(ch.URL)
				ch.Name = strings.TrimSpace(ch.Name)
				if ch.Name == "" {
					ch.Name = guessName(ch.URL)
				}
				if err := validateChannel(ch); err != nil {
					return err
				}
				if err := validateChannelGroupID(d.Groups, ch.GroupID); err != nil {
					return err
				}
				for _, other := range d.Channels {
					if other.ID != id && other.URL == ch.URL {
						return errors.New("ссылка уже добавлена")
					}
				}
				d.Channels[i] = ch
				updated = ch
				return nil
			}
		}
		return errors.New("канал не найден")
	})
	return updated, err
}

func (s *Store) deleteChannel(id string) error {
	return s.change(func(d *DiskState) error {
		for i, ch := range d.Channels {
			if ch.ID == id {
				d.Channels = append(d.Channels[:i], d.Channels[i+1:]...)
				return nil
			}
		}
		return errors.New("канал не найден")
	})
}

func guessName(raw string) string {
	p := strings.Split(strings.TrimRight(raw, "/"), "/")
	name := p[len(p)-1]
	if strings.Contains(name, "?") {
		name = strings.Split(name, "?")[0]
	}
	if name == "" {
		name = platform(raw)
	}
	return safeName(name, 100)
}

func (s *Store) patchSettings(patch map[string]json.RawMessage) (PublicSettings, error) {
	var result PublicSettings
	err := s.change(func(d *DiskState) error {
		next := d.Settings
		for k, v := range patch {
			var e error
			switch k {
			case "remote_access_mode":
				e = json.Unmarshal(v, &next.RemoteAccessMode)
			case "remote_access_origin":
				e = json.Unmarshal(v, &next.RemoteAccessOrigin)
			case "remote_access_port":
				e = json.Unmarshal(v, &next.RemoteAccessPort)
			case "remote_tailscale_ip":
				e = json.Unmarshal(v, &next.RemoteTailscaleIP)
			case "recordings_dir":
				e = json.Unmarshal(v, &next.RecordingsDir)
			case "output_container":
				e = json.Unmarshal(v, &next.OutputContainer)
			case "disable_join_encode":
				e = json.Unmarshal(v, &next.DisableJoinEncode)
			case "keep_source_ts":
				e = json.Unmarshal(v, &next.KeepSourceTS)
			case "auto_fill_vod":
				e = json.Unmarshal(v, &next.AutoFillVOD)
			case "twitch_skip_ads":
				e = json.Unmarshal(v, &next.TwitchSkipAds)
			case "video_mode":
				e = json.Unmarshal(v, &next.VideoMode)
			case "verify_mode":
				e = json.Unmarshal(v, &next.VerifyMode)
			case "gpu_backend":
				e = json.Unmarshal(v, &next.GPUBackend)
			case "encode_profile":
				e = json.Unmarshal(v, &next.EncodeProfile)
			case "hardware_decode":
				e = json.Unmarshal(v, &next.HardwareDecode)
			case "poll_interval":
				e = json.Unmarshal(v, &next.PollInterval)
			case "max_concurrent_captures":
				e = json.Unmarshal(v, &next.MaxConcurrentCaptures)
			case "end_grace":
				e = json.Unmarshal(v, &next.EndGrace)
			case "stall_timeout":
				e = json.Unmarshal(v, &next.StallTimeout)
			case "max_uncertain":
				e = json.Unmarshal(v, &next.MaxUncertain)
			case "min_free_gb":
				e = json.Unmarshal(v, &next.MinFreeGB)
			case "trash_retention_days":
				e = json.Unmarshal(v, &next.TrashRetentionDays)
			case "scratch_retention_days":
				e = json.Unmarshal(v, &next.ScratchRetentionDays)
			case "telegram_token":
				e = json.Unmarshal(v, &next.TelegramToken)
			case "telegram_chat_id":
				e = json.Unmarshal(v, &next.TelegramChatID)
			case "notification_rules":
				dec := json.NewDecoder(bytes.NewReader(v))
				dec.DisallowUnknownFields()
				e = dec.Decode(&next.NotificationRules)
			case "telegram_clear_token":
				var clear bool
				e = json.Unmarshal(v, &clear)
				if clear {
					next.TelegramToken = ""
				}
			default:
				return fmt.Errorf("неизвестное поле %q", k)
			}
			if e != nil {
				return fmt.Errorf("некорректное поле %q", k)
			}
		}
		if err := validateRemoteSettings(next); err != nil {
			return err
		}
		if remoteMode(next) != "local" && !s.remoteKeySet {
			return errors.New("для удалённого доступа сначала создайте ключ")
		}
		if next.OutputContainer != "mp4" && next.OutputContainer != "mov" && next.OutputContainer != "ts" {
			return errors.New("формат после записи должен быть mp4, mov или ts")
		}
		if next.VerifyMode != "fast" && next.VerifyMode != "full" && next.VerifyMode != "smart" {
			return errors.New("проверка видео: fast или full")
		}
		if next.VideoMode != "copy" && next.VideoMode != "h264" && next.VideoMode != "hevc" {
			return errors.New("обработка видео: copy, h264 или hevc")
		}
		if !validEncodeProfile(next.EncodeProfile) {
			return errors.New("профиль кодирования: fast, balanced или quality")
		}
		if next.GPUBackend != "auto" && next.GPUBackend != "nvenc" && next.GPUBackend != "videotoolbox" {
			return errors.New("GPU: auto, nvenc или videotoolbox")
		}
		if next.VideoMode != "copy" && next.OutputContainer == "ts" {
			return errors.New("для обработки на GPU выберите MP4 или MOV")
		}
		next.RecordingsDir = strings.TrimSpace(next.RecordingsDir)
		if next.RecordingsDir == "" || !filepath.IsAbs(next.RecordingsDir) {
			return errors.New("укажите абсолютный путь к папке записей")
		}
		if next.PollInterval < 5 || next.PollInterval > 300 || next.EndGrace < 10 || next.EndGrace > 1800 || next.StallTimeout < 15 || next.StallTimeout > 1800 || next.MaxUncertain < 30 || next.MaxUncertain > 7200 {
			return errors.New("интервалы вне допустимого диапазона")
		}
		if next.MaxConcurrentCaptures < 0 || next.MaxConcurrentCaptures > 32 {
			return errors.New("одновременно допускается 0 (без ограничений) или 1–32 захвата")
		}
		if next.MinFreeGB < 0 || next.MinFreeGB > 1024 {
			return errors.New("резерв диска должен быть от 0 до 1024 ГиБ")
		}
		if next.TrashRetentionDays < 0 || next.TrashRetentionDays > 365 {
			return errors.New("срок хранения корзины должен быть 0–365 дней")
		}
		if next.ScratchRetentionDays < 0 || next.ScratchRetentionDays > 365 {
			return errors.New("срок хранения служебных списков должен быть 0–365 дней")
		}
		if err := validateNotificationRules(next.NotificationRules); err != nil {
			return err
		}
		if len(next.TelegramToken) > 300 || len(next.TelegramChatID) > 120 {
			return errors.New("неверный формат Telegram")
		}
		if reflect.DeepEqual(next, d.Settings) {
			result = publicSettings(next)
			return nil
		}
		d.Settings = next
		result = publicSettings(next)
		return nil
	})
	return result, err
}

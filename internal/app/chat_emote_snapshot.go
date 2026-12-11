package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/chatemotes"
)

// Snapshots make archived chat replay independent of later changes to a
// streamer's current 7TV/BTTV/FFZ emote sets. No credentials or remote URLs
// are recorded, only validated provider IDs and names.
type chatEmoteSnapshot struct {
	Version     int         `json:"version"`
	TwitchLogin string      `json:"twitch_login"`
	CapturedAt  time.Time   `json:"captured_at"`
	UpdatedAt   time.Time   `json:"updated_at,omitempty"`
	Emotes      []ChatEmote `json:"emotes"`
}

func chatEmoteSnapshotPath(rec Record) string {
	if rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) || rec.ChatFile != rec.OutputStem+".chat.jsonl" {
		return ""
	}
	return rec.OutputStem + ".emotes.json"
}

func saveChatEmoteSnapshot(rec Record, catalog ChatEmoteCatalog) error {
	path := chatEmoteSnapshotPath(rec)
	if path == "" || !chatemotes.ValidTwitchLogin(catalog.TwitchLogin) || (rec.TwitchLogin != "" && !strings.EqualFold(rec.TwitchLogin, catalog.TwitchLogin)) {
		return errors.New("invalid recording or Twitch login for emotes")
	}
	// Never persist an empty/failed lookup over an existing working snapshot.
	if len(catalog.Emotes) == 0 {
		return errors.New("empty emote catalog")
	}
	emotes := make([]ChatEmote, 0, len(catalog.Emotes))
	for _, e := range catalog.Emotes {
		if chatemotes.ValidEmote(e.Provider, e.ID) && e.Code != "" && len(e.Code) <= 100 && chatemotes.ValidCodeUTF8(e.Code) && (e.Scope == "channel" || e.Scope == "global") {
			emotes = append(emotes, e)
		}
	}
	if len(emotes) == 0 {
		return errors.New("no usable emotes")
	}
	now := time.Now().UTC()
	captured := now
	if previous, err := loadChatEmoteSnapshot(rec); err == nil && strings.EqualFold(previous.TwitchLogin, catalog.TwitchLogin) {
		captured = previous.CapturedAt
		merged := withRecordEmoteSnapshot(ChatEmoteCatalog{Emotes: emotes, Providers: map[string]bool{}, GlobalCounts: map[string]int{}, ChannelCounts: map[string]int{}, ChannelStatus: map[string]string{}}, previous)
		emotes = merged.Emotes
	}
	snapshot := chatEmoteSnapshot{Version: 1, TwitchLogin: catalog.TwitchLogin, CapturedAt: captured, UpdatedAt: now, Emotes: emotes}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("emote snapshot too large")
	}
	return atomicfile.Write(path, raw, 0600)
}

func loadChatEmoteSnapshot(rec Record) (chatEmoteSnapshot, error) {
	var snapshot chatEmoteSnapshot
	path := chatEmoteSnapshotPath(rec)
	if path == "" {
		return snapshot, os.ErrNotExist
	}
	info, err := os.Lstat(path)
	if err != nil {
		return snapshot, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return snapshot, errors.New("unsafe emote snapshot")
	}
	file, err := os.Open(path)
	if err != nil {
		return snapshot, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return snapshot, errors.New("emote snapshot changed")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return snapshot, errors.New("invalid emote snapshot size")
	}
	if err = json.Unmarshal(raw, &snapshot); err != nil {
		return chatEmoteSnapshot{}, err
	}
	if snapshot.Version != 1 || !chatemotes.ValidTwitchLogin(snapshot.TwitchLogin) || (rec.TwitchLogin != "" && !strings.EqualFold(rec.TwitchLogin, snapshot.TwitchLogin)) || len(snapshot.Emotes) > 4500 {
		return chatEmoteSnapshot{}, errors.New("invalid emote snapshot metadata")
	}
	filtered := make([]ChatEmote, 0, len(snapshot.Emotes))
	for _, e := range snapshot.Emotes {
		if chatemotes.ValidEmote(e.Provider, e.ID) && e.Code != "" && len(e.Code) <= 100 && chatemotes.ValidCodeUTF8(e.Code) && (e.Scope == "channel" || e.Scope == "global") {
			filtered = append(filtered, e)
		}
	}
	snapshot.Emotes = filtered
	return snapshot, nil
}

// Archived codes override today's codes of the same name. An old set may
// still have emotes that have since been removed from the channel.
func withRecordEmoteSnapshot(catalog ChatEmoteCatalog, snapshot chatEmoteSnapshot) ChatEmoteCatalog {
	if len(snapshot.Emotes) == 0 {
		return catalog
	}
	catalog.Snapshot = true
	catalog.Note = "Смайлики сохранены при записи эфира; дополнительно доступны актуальные наборы канала. Изменения во время эфира могут не учитываться."
	if catalog.TwitchLogin == "" {
		catalog.TwitchLogin = snapshot.TwitchLogin
	}
	seen := make(map[string]int, len(catalog.Emotes)+len(snapshot.Emotes))
	archivedCount := make(map[string]int)
	for i, e := range catalog.Emotes {
		seen[e.Code] = i
	}
	for _, e := range snapshot.Emotes {
		if index, ok := seen[e.Code]; ok {
			catalog.Emotes[index] = e
		} else if len(catalog.Emotes) < 4500 {
			seen[e.Code] = len(catalog.Emotes)
			catalog.Emotes = append(catalog.Emotes, e)
		}
		catalog.Providers[e.Provider] = true
		if e.Scope == "channel" {
			archivedCount[e.Provider]++
		}
	}
	for provider, total := range archivedCount {
		if catalog.ChannelStatus[provider] != "loaded" {
			catalog.ChannelStatus[provider] = "snapshot"
			catalog.ChannelCounts[provider] = total
		}
	}
	return catalog
}

func (m *Manager) captureChatEmotes(ctx context.Context, rec Record) {
	if rec.TwitchLogin == "" || chatEmoteSnapshotPath(rec) == "" {
		return
	}
	service := chatemotes.NewService(m.client, twitchGQL, twitchClientID)
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		requestCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		catalog := service.Catalog(requestCtx, rec.TwitchLogin)
		cancel()
		// Never interrupt HLS or chat capture if a provider is down.
		if len(catalog.Emotes) > 0 {
			if err := saveChatEmoteSnapshot(rec, catalog); err != nil {
				m.logDiagnostic("warning", "recording", rec.ChannelID, rec.ID, "emote_snapshot", "Смайлики: не удалось сохранить набор: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			service.Refresh(rec.TwitchLogin)
		}
	}
}

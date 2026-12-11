package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/chatbadges"
	"github.com/0xDive/jeyvo/internal/chatemotes"
	"github.com/0xDive/jeyvo/internal/httpapi"
)

// API aliases retain the existing JSON response contract.
type chatBadgeAsset = chatbadges.Asset
type chatBadgeCatalog = chatbadges.Catalog

// badgeHelixData is the OAuth boundary. No token, header or HLS URL is
// exposed to the catalog service, which only processes the official JSON.
func (s *eventSubService) badgeHelixData(ctx context.Context, path string) ([]byte, error) {
	if s == nil {
		return nil, errors.New("Twitch OAuth не подключён")
	}
	creds := s.credentials()
	if creds.ReauthorizationRequired {
		return nil, errEventSubReauthorizationRequired
	}
	if creds.Access == "" || !twitchClientIDPattern.MatchString(creds.ClientID) {
		return nil, errors.New("Twitch OAuth не подключён")
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	resp, err := s.helix(ctx, creds, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("Twitch Helix badges: HTTP " + strconv.Itoa(resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(raw) > 2<<20 {
		return nil, errors.New("Twitch Helix badge catalog too large")
	}
	return raw, nil
}

func (a *API) handleChatBadgeCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/recordings/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "badges" {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	records := a.store.read()
	var found *Record
	for i := range records.Recordings {
		if records.Recordings[i].ID == parts[0] {
			found = &records.Recordings[i]
			break
		}
	}
	if found == nil {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	if !strings.EqualFold(found.Platform, "twitch") && found.Platform != "" {
		httpapi.WriteJSON(w, 200, chatBadgeCatalog{Badges: []chatBadgeAsset{}})
		return
	}
	login := strings.ToLower(strings.TrimSpace(found.TwitchLogin))
	if !chatemotes.ValidTwitchLogin(login) {
		login = ""
	}
	if login == "" {
		for _, ch := range records.Channels {
			if ch.ID == found.ChannelID {
				login = twitchLoginFromChannel(ch)
				break
			}
		}
	}
	if login == "" && chatemotes.ValidTwitchLogin(strings.ToLower(found.Name)) {
		login = strings.ToLower(found.Name)
	}
	id := ""
	if login != "" && a.manager != nil && a.manager.eventsub != nil {
		creds := a.manager.eventsub.credentials()
		if creds.Access != "" && !creds.ReauthorizationRequired {
			lookupCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			resolved, err := a.manager.eventsub.twitchUserID(lookupCtx, creds, login)
			cancel()
			if err == nil && chatemotes.ValidTwitchID(resolved) {
				id = resolved
			}
		}
	}
	if id == "" && login != "" && a.emotes != nil {
		id = a.emotes.ResolveTwitchID(r.Context(), login)
	}
	if a.badges == nil {
		httpapi.WriteJSON(w, 200, chatBadgeCatalog{Badges: []chatBadgeAsset{}})
		return
	}
	httpapi.WriteJSON(w, 200, a.badges.Catalog(r.Context(), login, id))
}

// Only a strictly validated Twitch asset ID is accepted; no user-chosen host,
// path, redirect or SVG is ever fetched. CSP stays img-src 'self'.
func (a *API) serveChatBadgeImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/badges/")
	if !chatbadges.ValidAssetID(id) {
		httpapi.WriteError(w, 404, "Значок не найден")
		return
	}
	// Once an official Twitch badge was successfully displayed, keep its
	// validated image bytes locally. Restarts or CDN outages must not replace
	// the real badge with plain text.
	cachedPath := ""
	if a.store != nil {
		cachedPath = filepath.Join(filepath.Dir(a.store.file), "chat-badges", "images", strings.ToLower(id)+".img")
		if data, err := os.ReadFile(cachedPath); err == nil && len(data) <= 256<<10 && len(data) > 0 {
			mime := http.DetectContentType(data)
			if mime == "image/png" || mime == "image/webp" || mime == "image/gif" || mime == "image/jpeg" {
				w.Header().Set("Content-Type", mime)
				w.Header().Set("Cache-Control", "private, max-age=21600")
				w.Header().Set("Content-Length", strconv.FormatInt(int64(len(data)), 10))
				if r.Method != http.MethodHead {
					_, _ = w.Write(data)
				}
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://static-cdn.jtvnw.net/badges/v1/"+id+"/2", nil)
	if err != nil {
		httpapi.WriteError(w, 404, "Значок не найден")
		return
	}
	if a.client == nil {
		httpapi.WriteError(w, 502, "Twitch CDN недоступен")
		return
	}
	client := *a.client
	client.Timeout = 7 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		httpapi.WriteError(w, 502, "Twitch CDN недоступен")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > 256<<10 {
		httpapi.WriteError(w, 404, "Значок не найден")
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (256<<10)+1))
	if err != nil || len(data) == 0 || len(data) > 256<<10 {
		httpapi.WriteError(w, 404, "Значок не найден")
		return
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/webp" && mime != "image/gif" && mime != "image/jpeg" {
		httpapi.WriteError(w, 404, "Неподдерживаемый значок")
		return
	}
	if cachedPath != "" && os.MkdirAll(filepath.Dir(cachedPath), 0700) == nil {
		if file, err := os.CreateTemp(filepath.Dir(cachedPath), ".badge-*.img"); err == nil {
			tmp := file.Name()
			if file.Chmod(0600) == nil {
				if _, err = file.Write(data); err == nil {
					_ = file.Close()
					if os.Rename(tmp, cachedPath) != nil {
						_ = os.Remove(cachedPath)
						_ = os.Rename(tmp, cachedPath)
					}
				} else {
					_ = file.Close()
				}
			} else {
				_ = file.Close()
			}
			_ = os.Remove(tmp)
		}
	}
	w.Header().Set("Cache-Control", "private, max-age=21600")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(data)), 10))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

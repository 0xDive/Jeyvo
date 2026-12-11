package app

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/chatemotes"
	"github.com/0xDive/jeyvo/internal/httpapi"
)

// HTTP/recording-facing aliases preserve the API's JSON contract while the
// provider catalog itself belongs to the independent chatemotes package.
type ChatEmote = chatemotes.Emote
type ChatEmoteCatalog = chatemotes.Catalog

func (a *API) handleChatEmoteCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/recordings/"), "/")
	if len(parts) != 2 || parts[1] != "emotes" || parts[0] == "" {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	d := a.store.read()
	var rec *Record
	for i := range d.Recordings {
		if d.Recordings[i].ID == parts[0] {
			rec = &d.Recordings[i]
			break
		}
	}
	if rec == nil {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return
	}
	if !strings.EqualFold(rec.Platform, "twitch") && !strings.EqualFold(rec.Platform, "") {
		httpapi.WriteJSON(w, 200, ChatEmoteCatalog{Emotes: []ChatEmote{}, Providers: map[string]bool{}, Note: "Смайлики 7TV/BTTV/FFZ поддерживаются для Twitch-чата."})
		return
	}
	login := strings.ToLower(strings.TrimSpace(rec.TwitchLogin))
	if !chatemotes.ValidTwitchLogin(login) {
		login = ""
	}
	if login == "" {
		for _, ch := range d.Channels {
			if ch.ID == rec.ChannelID {
				login = twitchLoginFromChannel(ch)
				break
			}
		}
	}
	snapshot, snapshotErr := loadChatEmoteSnapshot(*rec)
	if login == "" && snapshotErr == nil {
		login = snapshot.TwitchLogin
	}
	if login == "" && chatemotes.ValidTwitchLogin(strings.ToLower(rec.Name)) {
		login = strings.ToLower(rec.Name)
	}
	if r.URL.Query().Get("refresh") == "1" {
		a.emotes.Refresh(login)
	}
	catalog := a.emotes.Catalog(r.Context(), login)
	if snapshotErr == nil {
		catalog = withRecordEmoteSnapshot(catalog, snapshot)
	}
	httpapi.WriteJSON(w, 200, catalog)
}

func (a *API) serveChatEmoteImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/emotes/"), "/")
	if len(parts) != 2 {
		httpapi.WriteError(w, 404, "Смайлик не найден")
		return
	}
	url, ok := chatemotes.ImageURL(parts[0], parts[1])
	if !ok {
		httpapi.WriteError(w, 404, "Смайлик не найден")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		httpapi.WriteError(w, 404, "Смайлик не найден")
		return
	}
	client := *a.client
	client.Timeout = 7 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		httpapi.WriteError(w, 502, "CDN смайликов недоступен")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > 512<<10 {
		httpapi.WriteError(w, 404, "Смайлик не найден")
		return
	}
	image, err := io.ReadAll(io.LimitReader(resp.Body, (512<<10)+1))
	if err != nil || len(image) == 0 || len(image) > 512<<10 {
		httpapi.WriteError(w, 404, "Смайлик слишком большой")
		return
	}
	mime := http.DetectContentType(image)
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		httpapi.WriteError(w, 404, "Неподдерживаемый формат смайлика")
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=21600")
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(image)), 10))
	if r.Method != http.MethodHead {
		_, _ = w.Write(image)
	}
}

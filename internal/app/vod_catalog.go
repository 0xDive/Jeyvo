package app

// Twitch VOD discovery, deduplicated multi-import. All media continues through
// the existing durable native ImportVOD queue; this handler only selects jobs.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/jobs"
)

var catalogLoginPattern = regexp.MustCompile(`^[A-Za-z0-9_]{3,25}$`)
var catalogVODPattern = regexp.MustCompile(`^[0-9]{6,18}$`)

type catalogVOD struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	Duration  int       `json:"duration_seconds"`
	URL       string    `json:"url"`
	Thumbnail string    `json:"thumbnail"`
	Imported  bool      `json:"imported"`
	Queued    bool      `json:"queued"`
	RecordID  string    `json:"record_id,omitempty"`
}

// Query public Twitch GraphQL metadata; unsupported/hidden VODs are not faked.
func fetchTwitchCatalog(ctx context.Context, client *http.Client, login string) ([]catalogVOD, error) {
	if !catalogLoginPattern.MatchString(login) {
		return nil, errors.New("Ник Twitch: от 3 до 25 латинских букв, цифр или подчёркиваний")
	}
	const query = `query JeyvoChannelVideos($login:String!) { user(login:$login) { displayName videos(first:50, type:ARCHIVE, sort:TIME) { edges { node { id title createdAt lengthSeconds previewThumbnailURL(width:320,height:180) } } } } }`
	payload, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"login": login}})
	obj, err := loadJSON(ctx, client, "POST", twitchGQL, "https://www.twitch.tv/"+login, payload, map[string]string{"Client-Id": twitchClientID})
	if err != nil {
		return nil, fmt.Errorf("Twitch не ответил: %w", err)
	}
	var parsed struct {
		Data struct {
			User *struct {
				Videos *struct {
					Edges []struct {
						Node struct {
							ID        string `json:"id"`
							Title     string `json:"title"`
							CreatedAt string `json:"createdAt"`
							Length    int    `json:"lengthSeconds"`
							Thumbnail string `json:"previewThumbnailURL"`
						} `json:"node"`
					} `json:"edges"`
				} `json:"videos"`
			} `json:"user"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	raw, _ := json.Marshal(obj)
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Errors) > 0 {
		return nil, errors.New("Twitch не разрешил получить список архивов этого канала")
	}
	if parsed.Data.User == nil {
		return nil, errors.New("Канал Twitch не найден или VOD недоступны")
	}
	rows := []catalogVOD{}
	if parsed.Data.User.Videos == nil {
		return rows, nil
	}
	seen := map[string]bool{}
	for _, edge := range parsed.Data.User.Videos.Edges {
		v := edge.Node
		if !catalogVODPattern.MatchString(v.ID) || seen[v.ID] {
			continue
		}
		seen[v.ID] = true
		date, _ := time.Parse(time.RFC3339Nano, v.CreatedAt)
		if v.Length < 0 || v.Length > 7*24*3600 {
			v.Length = 0
		}
		rows = append(rows, catalogVOD{ID: v.ID, Title: v.Title, CreatedAt: date, Duration: v.Length, URL: "https://www.twitch.tv/videos/" + v.ID, Thumbnail: validatedCatalogThumbnail(v.Thumbnail)})
	}
	return rows, nil
}

// Only known Twitch thumbnail CDNs are ever returned as image URLs. The static
// HTML CSP is extended to these exact HTTPS domains; never accept other hosts.
func parseCatalogThumbnailURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return "", errors.New("invalid thumbnail")
	}
	switch strings.ToLower(u.Hostname()) {
	case "static-cdn.jtvnw.net", "vod-secure.twitch.tv", "vod-metro.twitch.tv", "vod-pop-secure.twitch.tv":
		return u.String(), nil
	}
	return "", errors.New("unknown thumbnail host")
}

func validatedCatalogThumbnail(raw string) string {
	if len(raw) > 2048 || !strings.HasPrefix(raw, "https://") {
		return ""
	}
	u, err := parseCatalogThumbnailURL(raw)
	if err != nil || u == "" {
		return ""
	}
	return u
}

func (a *API) catalogImportedSet() (map[string]string, map[string]bool) {
	done := map[string]string{}
	pending := map[string]bool{}
	for _, rec := range a.store.read().Recordings {
		if strings.EqualFold(rec.Platform, "twitch") && catalogVODPattern.MatchString(rec.ImportVODID) {
			done[rec.ImportVODID] = rec.ID
		}
	}
	if a.manager.queue != nil {
		for _, j := range a.manager.queue.List() {
			if j.Kind != jobs.ImportVOD || j.State == jobs.Failed {
				continue
			}
			var body vodImportRequest
			if json.Unmarshal([]byte(j.Body), &body) != nil {
				continue
			}
			id, err := parseVODURL(body.URL)
			if err == nil && id.Platform == "twitch" && (j.State == jobs.Pending || j.State == jobs.Running || j.State == jobs.Cancelling) {
				pending[id.ID] = true
			}
		}
	}
	return done, pending
}

func (a *API) enqueueCatalogVODs(ids []string, quality string) (map[string]any, error) {
	if a.manager.queue == nil {
		return nil, errors.New("Очередь обработки недоступна")
	}
	if quality != "best" && quality != "1080" && quality != "720" && quality != "480" {
		return nil, errors.New("Неверное качество")
	}
	if len(ids) < 1 || len(ids) > 50 {
		return nil, errors.New("Выберите от 1 до 50 VOD")
	}
	// A single lock protects both duplicate discovery and queue insertion.
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	done, pending := a.catalogImportedSet()
	seen := map[string]bool{}
	queued := 0
	skipped := []string{}
	jobsAdded := []string{}
	root := a.store.read().Settings.RecordingsDir
	for _, id := range ids {
		if !catalogVODPattern.MatchString(id) {
			return nil, errors.New("Некорректный ID VOD")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if done[id] != "" || pending[id] {
			skipped = append(skipped, id)
			continue
		}
		request := vodImportRequest{URL: "https://www.twitch.tv/videos/" + id, Quality: quality, Video: true, Root: root}
		if _, _, err := validateVODRequest(request); err != nil {
			return nil, err
		}
		idJob := newID()
		body, _ := json.Marshal(request)
		recordID := "vod_" + idJob
		ok, err := a.manager.queue.Enqueue(jobs.Job{ID: idJob, Kind: jobs.ImportVOD, RecordID: recordID, Body: string(body), Priority: -3})
		if err != nil || !ok {
			return nil, fmt.Errorf("Не удалось добавить VOD %s: %v", id, err)
		}
		queued++
		jobsAdded = append(jobsAdded, idJob)
		pending[id] = true
	}
	sort.Strings(skipped)
	return map[string]any{"queued": queued, "skipped": skipped, "jobs": jobsAdded}, nil
}

func (a *API) handleVODCatalog(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api/vod-catalog":
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		login := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("login")))
		if !catalogLoginPattern.MatchString(login) {
			httpapi.WriteError(w, 400, "Введите корректный ник Twitch")
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		rows, err := fetchTwitchCatalog(ctx, a.client, login)
		if err != nil {
			httpapi.WriteError(w, 502, err.Error())
			return true
		}
		done, pending := a.catalogImportedSet()
		for i := range rows {
			rows[i].RecordID = done[rows[i].ID]
			rows[i].Imported = rows[i].RecordID != ""
			rows[i].Queued = pending[rows[i].ID]
		}
		httpapi.WriteJSON(w, 200, map[string]any{"channel": login, "vods": rows})
		return true
	case "/api/vod-catalog/queue":
		if r.Method != http.MethodPost {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		body, err := httpapi.DecodePatch(r)
		if err != nil {
			httpapi.WriteError(w, 400, err.Error())
			return true
		}
		if len(body) != 2 {
			httpapi.WriteError(w, 400, "Передайте ids и quality")
			return true
		}
		var ids []string
		var quality string
		if json.Unmarshal(body["ids"], &ids) != nil || json.Unmarshal(body["quality"], &quality) != nil {
			httpapi.WriteError(w, 400, "Неверный список VOD")
			return true
		}
		result, err := a.enqueueCatalogVODs(ids, quality)
		if err != nil {
			httpapi.WriteError(w, 409, err.Error())
			return true
		}
		httpapi.WriteJSON(w, 202, result)
		return true
	}
	return false
}

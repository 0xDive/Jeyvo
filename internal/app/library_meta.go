package app

// Personal local media organization does not rename, move or merge capture files.
// Folder names, favorite flags and tags live in a small private sidecar.
import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/httpapi"
)

type libraryMeta struct {
	Favorite bool     `json:"favorite"`
	Folder   string   `json:"folder,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

func validateMeta(m libraryMeta) error {
	if len([]rune(m.Folder)) > 60 || strings.ContainsAny(m.Folder, "\r\n\x00<>\\") || strings.Contains(m.Folder, "..") {
		return errors.New("Папка: не более 60 символов, без специальных путей")
	}
	if len(m.Tags) > 10 {
		return errors.New("До 10 тегов")
	}
	seen := map[string]bool{}
	for _, tag := range m.Tags {
		if strings.TrimSpace(tag) != tag || len([]rune(tag)) < 1 || len([]rune(tag)) > 24 || strings.ContainsAny(tag, "\r\n\x00<>") || seen[strings.ToLower(tag)] {
			return errors.New("Теги: 1–24 символа, без повторов")
		}
		seen[strings.ToLower(tag)] = true
	}
	return nil
}
func (a *API) readLibraryMeta() map[string]libraryMeta {
	result := map[string]libraryMeta{}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(a.store.file), "media-library-meta.json"))
	if err != nil || len(raw) > 3<<20 || json.Unmarshal(raw, &result) != nil {
		return map[string]libraryMeta{}
	}
	return result
}
func (a *API) handleLibraryMeta(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/api/library-meta" && !strings.HasPrefix(r.URL.Path, "/api/library-meta/") {
		return false
	}
	if r.URL.Path == "/api/library-meta/browse" {
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		get := r.URL.Query().Get
		limit, _ := strconv.Atoi(get("limit"))
		offset, _ := strconv.Atoi(get("offset"))
		if limit <= 0 {
			limit = 50
		}
		if limit > 200 {
			limit = 200
		}
		if offset < 0 {
			offset = 0
		}
		q := strings.ToLower(strings.TrimSpace(get("q")))
		streamer := strings.ToLower(strings.TrimSpace(get("channel")))
		tag := strings.ToLower(strings.TrimSpace(get("tag")))
		folder := strings.TrimSpace(get("folder"))
		favorite := get("favorite") == "1"
		metadata := a.readLibraryMeta()
		page := make([]Record, 0, limit)
		total := 0
		for _, rec := range a.store.read().Recordings {
			m := metadata[rec.ID]
			if favorite && !m.Favorite || folder != "" && m.Folder != folder {
				continue
			}
			if tag != "" {
				found := false
				for _, v := range m.Tags {
					if strings.Contains(strings.ToLower(v), tag) {
						found = true
						break
					}
				}
				if !found {
					continue
				}
			}
			if st := get("status"); st != "" && rec.Status != st {
				continue
			}
			if v := get("verified"); v != "" && rec.Verification.Status != v {
				continue
			}
			if streamer != "" && !strings.Contains(strings.ToLower(rec.Name), streamer) && !strings.EqualFold(rec.ChannelID, streamer) {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(rec.Name+" "+rec.Title+" "+rec.Platform), q) {
				continue
			}
			if total >= offset && len(page) < limit {
				page = append(page, rec)
			}
			total++
		}
		httpapi.WriteJSON(w, 200, map[string]any{"records": page, "total": total, "limit": limit, "offset": offset})
		return true
	}
	if r.URL.Path == "/api/library-meta" {
		if r.Method != http.MethodGet {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return true
		}
		known := map[string]bool{}
		for _, rec := range a.store.read().Recordings {
			known[rec.ID] = true
		}
		saved := a.readLibraryMeta()
		items := map[string]libraryMeta{}
		favorites := []string{}
		recentFavorites := []map[string]string{}
		folders := map[string]int{}
		for id, entry := range saved {
			if !known[id] {
				continue
			}
			items[id] = entry
			if entry.Favorite {
				favorites = append(favorites, id)
			}
			if entry.Folder != "" {
				folders[entry.Folder]++
			}
		}
		sort.Strings(favorites)
		// DiskState.Recordings is already sorted newest-first; a compact
		// descriptor avoids issuing a network request for each shelf item.
		for _, rec := range a.store.read().Recordings {
			if !items[rec.ID].Favorite {
				continue
			}
			recentFavorites = append(recentFavorites, map[string]string{"id": rec.ID, "name": rec.Name, "title": rec.Title})
			if len(recentFavorites) >= 20 {
				break
			}
		}
		httpapi.WriteJSON(w, 200, map[string]any{"items": items, "favorites": favorites, "folders": folders, "recent_favorites": recentFavorites})
		return true
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/library-meta/")
	if !validSearchID(id) {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	if _, ok := findRecordByID(a.store.read().Recordings, id); !ok {
		httpapi.WriteError(w, 404, "Запись не найдена")
		return true
	}
	if r.Method != http.MethodPut {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	body, err := httpapi.DecodePatch(r)
	if err != nil || len(body) != 3 {
		httpapi.WriteError(w, 400, "Укажите favorite, folder и tags")
		return true
	}
	var item libraryMeta
	payload, _ := json.Marshal(body)
	if json.Unmarshal(payload, &item) != nil || validateMeta(item) != nil {
		httpapi.WriteError(w, 400, "Неверное избранное, папка или теги")
		return true
	}
	a.store.actionsMu.Lock()
	defer a.store.actionsMu.Unlock()
	saved := a.readLibraryMeta()
	if len(saved) > 100000 {
		httpapi.WriteError(w, 409, "Слишком много записей в каталоге")
		return true
	}
	if !item.Favorite && item.Folder == "" && len(item.Tags) == 0 {
		delete(saved, id)
	} else {
		saved[id] = item
	}
	raw, _ := json.Marshal(saved)
	if err = atomicfile.Write(filepath.Join(filepath.Dir(a.store.file), "media-library-meta.json"), raw, 0600); err != nil {
		httpapi.WriteError(w, 503, "Не удалось записать метки")
		return true
	}
	httpapi.WriteJSON(w, 200, map[string]any{"record_id": id, "item": item})
	return true
}

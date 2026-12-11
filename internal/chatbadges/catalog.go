package chatbadges

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/chatemotes"
)

// Twitch badge artwork is served by the application's same-origin proxy.
// The client receives only a validated Twitch asset ID, never an upstream URL.
// Badge sets are channel-specific when possible, with global fallbacks.
type Asset struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	ImageID string `json:"image_id"`
	Title   string `json:"title"`
	Scope   string `json:"scope"`
}

type Catalog struct {
	Badges      []Asset `json:"badges"`
	TwitchLogin string  `json:"twitch_login,omitempty"`
	Note        string  `json:"note,omitempty"`
}

type badgeCacheEntry struct {
	Until time.Time
	Value Catalog
}

type Service struct {
	mu         sync.Mutex
	client     *http.Client
	entries    map[string]badgeCacheEntry
	cacheDir   string       // Last-good public artwork metadata survives app restarts.
	helixFetch HelixFetcher // Injected OAuth boundary; never sent to the browser.
}

// HelixFetcher authenticates a request and returns bounded official Helix JSON.
// It must not expose credentials, headers, or tokens to callers.
type HelixFetcher func(context.Context, string) ([]byte, error)

// NewService owns a private, last-good badge cache. Optional Helix access is
// injected by the application; this package knows nothing about OAuth state.
func NewService(client *http.Client, cacheDir string, fetch HelixFetcher) *Service {
	if client == nil {
		client = http.DefaultClient
	}
	return &Service{client: client, entries: make(map[string]badgeCacheEntry), cacheDir: cacheDir, helixFetch: fetch}
}

// Only public Twitch badge UUIDs and titles are cached, never OAuth tokens.
// A failed upstream fetch can reuse the last verified catalog while offline.
func (s *Service) diskCachePath(key string) string {
	if s.cacheDir == "" {
		return ""
	}
	hash := sha256.Sum256([]byte(key))
	return filepath.Join(s.cacheDir, hex.EncodeToString(hash[:])+".json")
}
func (s *Service) readDiskCatalog(key string) Catalog {
	path := s.diskCachePath(key)
	if path == "" {
		return Catalog{}
	}
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > 512<<10 {
		return Catalog{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Catalog{}
	}
	var saved struct {
		Badges []Asset `json:"badges"`
	}
	if json.Unmarshal(raw, &saved) != nil {
		return Catalog{}
	}
	result := Catalog{Badges: make([]Asset, 0, len(saved.Badges))}
	for _, item := range saved.Badges {
		if badgeName.MatchString(item.Name) && badgeVersion.MatchString(item.Version) && badgeUUID.MatchString(item.ImageID) && len(item.Title) <= 90 && (item.Scope == "global" || item.Scope == "channel") {
			result.Badges = append(result.Badges, item)
		}
	}
	return result
}
func (s *Service) saveDiskCatalog(key string, items []Asset) {
	path := s.diskCachePath(key)
	if path == "" || len(items) == 0 {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return
	}
	raw, err := json.Marshal(map[string]any{"badges": items})
	if err != nil || len(raw) > 512<<10 {
		return
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".badges-*.json")
	if err != nil {
		return
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err = file.Chmod(0600); err != nil {
		file.Close()
		return
	}
	if _, err = file.Write(raw); err != nil {
		file.Close()
		return
	}
	if err = file.Close(); err != nil {
		return
	}
	// Replacing the private derived cache is safe (including on Windows).
	if os.Rename(temp, path) != nil {
		_ = os.Remove(path)
		_ = os.Rename(temp, path)
	}
}

var badgeUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var badgeName = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
var badgeVersion = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,24}$`)

func ParseBadgeID(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() != "static-cdn.jtvnw.net" || parsed.Port() != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return ""
	}
	fields := strings.Split(parsed.EscapedPath(), "/")
	if len(fields) != 5 || fields[0] != "" || fields[1] != "badges" || fields[2] != "v1" || (fields[4] != "1" && fields[4] != "2" && fields[4] != "3") || !badgeUUID.MatchString(fields[3]) {
		return ""
	}
	return strings.ToLower(fields[3])
}

// Twitch publishes badge sets with version-specific image_url_2x entries.
func ParsePublicSets(input []byte, scope string) ([]Asset, error) {
	var data struct {
		BadgeSets map[string]struct {
			Versions map[string]struct {
				ImageURL string `json:"image_url_2x"`
				Title    string `json:"title"`
			} `json:"versions"`
		} `json:"badge_sets"`
	}
	if err := json.Unmarshal(input, &data); err != nil {
		return nil, err
	}
	if data.BadgeSets == nil {
		return nil, errors.New("unexpected Twitch public badge response")
	}
	result := make([]Asset, 0)
	for set, record := range data.BadgeSets {
		if !badgeName.MatchString(set) {
			continue
		}
		for version, badge := range record.Versions {
			if !badgeVersion.MatchString(version) {
				continue
			}
			id := ParseBadgeID(badge.ImageURL)
			if id == "" {
				continue
			}
			title := badge.Title
			if len(title) > 90 {
				title = title[:90]
			}
			result = append(result, Asset{Name: set, Version: version, ImageID: id, Title: title, Scope: scope})
			if len(result) >= 800 {
				break
			}
		}
		if len(result) >= 800 {
			break
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].Version < result[j].Version
	})
	return result, nil
}

func (s *Service) load(ctx context.Context, upstream string, scope string) ([]Asset, error) {
	if s == nil || s.client == nil {
		return nil, errors.New("badge HTTP client unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		return nil, err
	}
	client := *s.client
	client.Timeout = 6 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("badge endpoint unavailable")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(body) > (2<<20) {
		return nil, errors.New("badge catalog too large")
	}
	return ParsePublicSets(body, scope)
}

// Helix is Twitch's supported badge API. The earlier anonymous
// badges.twitch.tv catalog is only a fallback, since it may be unavailable.
// Every returned image must still point to Twitch's restricted badge CDN.
func ParseHelixSets(input []byte, scope string) ([]Asset, error) {
	var data struct {
		Data []struct {
			SetID    string `json:"set_id"`
			Versions []struct {
				ID       string `json:"id"`
				ImageURL string `json:"image_url_2x"`
				Title    string `json:"title"`
			} `json:"versions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(input, &data); err != nil {
		return nil, err
	}
	// A missing data field is not a successful response from Helix.
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil || fields["data"] == nil {
		return nil, errors.New("unexpected Twitch Helix badge response")
	}
	result := make([]Asset, 0)
	for _, set := range data.Data {
		if !badgeName.MatchString(set.SetID) {
			continue
		}
		for _, version := range set.Versions {
			if !badgeVersion.MatchString(version.ID) {
				continue
			}
			id := ParseBadgeID(version.ImageURL)
			if id == "" {
				continue
			}
			title := version.Title
			if len(title) > 90 {
				title = title[:90]
			}
			result = append(result, Asset{Name: set.SetID, Version: version.ID, ImageID: id, Title: title, Scope: scope})
			if len(result) == 800 {
				break
			}
		}
		if len(result) == 800 {
			break
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].Version < result[j].Version
	})
	return result, nil
}

func (s *Service) loadHelix(ctx context.Context, path, scope string) ([]Asset, error) {
	if s.helixFetch == nil {
		return nil, errors.New("Twitch OAuth не подключён")
	}
	raw, err := s.helixFetch(ctx, path)
	if err != nil {
		return nil, err
	}
	return ParseHelixSets(raw, scope)
}

func (s *Service) loadPreferred(ctx context.Context, helixPath, publicURL, scope string) ([]Asset, error) {
	if s.helixFetch != nil {
		if assets, err := s.loadHelix(ctx, helixPath, scope); err == nil {
			return assets, nil
		}
	}
	// A stale/expired OAuth session must not prevent using any previously
	// public badges that are still available from Twitch itself.
	return s.load(ctx, publicURL, scope)
}

func (s *Service) Catalog(ctx context.Context, login, id string) Catalog {
	if !chatemotes.ValidTwitchLogin(login) {
		login = ""
	}
	if !chatemotes.ValidTwitchID(id) {
		id = ""
	}
	key := login + "/" + id
	s.mu.Lock()
	if cached, ok := s.entries[key]; ok && time.Now().Before(cached.Until) {
		value := cached.Value
		s.mu.Unlock()
		return value
	}
	s.mu.Unlock()
	out := Catalog{Badges: []Asset{}, TwitchLogin: login}
	// Load both official badge catalogs concurrently so chat artwork does not
	// wait for one external service request to finish before issuing another.
	type badgeResult struct {
		assets []Asset
		err    error
	}
	globalReady := make(chan badgeResult, 1)
	channelReady := make(chan badgeResult, 1)
	go func() {
		assets, err := s.loadPreferred(ctx, "/chat/badges/global", "https://badges.twitch.tv/v1/badges/global/display?language=en", "global")
		globalReady <- badgeResult{assets, err}
	}()
	if id != "" {
		go func() {
			assets, err := s.loadPreferred(ctx, "/chat/badges?broadcaster_id="+id, "https://badges.twitch.tv/v1/badges/channels/"+id+"/display?language=en", "channel")
			channelReady <- badgeResult{assets, err}
		}()
	}
	globalResult := <-globalReady
	channelResult := badgeResult{}
	if id != "" {
		channelResult = <-channelReady
	}
	global, errGlobal := globalResult.assets, globalResult.err
	channel, errChannel := channelResult.assets, channelResult.err
	// Override only exact name/version matches; some channel badges exist only
	// on that channel (e.g. subscriber/founder), others are global.
	merged := map[string]Asset{}
	for _, b := range global {
		merged[b.Name+"/"+b.Version] = b
	}
	for _, b := range channel {
		merged[b.Name+"/"+b.Version] = b
	}
	// Twitch can retire event badges even though archived messages still refer
	// to them. Merge validated last-good artwork metadata EVERY time, not only
	// during outages; live Twitch metadata always takes precedence.
	for _, b := range s.readDiskCatalog(key).Badges {
		if _, ok := merged[b.Name+"/"+b.Version]; !ok {
			merged[b.Name+"/"+b.Version] = b
		}
	}
	for _, b := range merged {
		out.Badges = append(out.Badges, b)
	}
	sort.Slice(out.Badges, func(i, j int) bool {
		if out.Badges[i].Name == out.Badges[j].Name {
			return out.Badges[i].Version < out.Badges[j].Version
		}
		return out.Badges[i].Name < out.Badges[j].Name
	})
	ttl := 30 * time.Minute
	if errGlobal != nil || (id != "" && errChannel != nil) {
		ttl = 2 * time.Minute
		out.Note = "Не все официальные бейджи Twitch доступны. Проверь сеть и подключение Twitch EventSub; неподтверждённые изображения не показываются."
	}
	if id == "" && login != "" {
		if out.Note != "" {
			out.Note += " "
		}
		out.Note += "Не определён Twitch ID канала: уникальные значки подписчиков могут отсутствовать."
	}
	if errGlobal == nil && (id == "" || errChannel == nil) && len(out.Badges) > 0 {
		s.saveDiskCatalog(key, out.Badges)
	}
	s.mu.Lock()
	if len(s.entries) > 90 {
		s.entries = make(map[string]badgeCacheEntry)
	}
	s.entries[key] = badgeCacheEntry{Until: time.Now().Add(ttl), Value: out}
	s.mu.Unlock()
	return out
}

// ValidAssetID limits artwork access to canonical Twitch badge UUIDs.
func ValidAssetID(id string) bool { return badgeUUID.MatchString(id) }

// ValidNameVersion accepts only safe Twitch IRC badge name/version pairs.
func ValidNameVersion(name, version string) bool {
	return badgeName.MatchString(name) && badgeVersion.MatchString(version)
}

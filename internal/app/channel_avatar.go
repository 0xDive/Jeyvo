package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

// channelAvatarCache downloads images only from explicitly trusted Twitch/Kick CDNs.
// It never exposes OAuth credentials or an arbitrary user-provided image URL.
// Successful images are cached in memory for six hours; negative lookups
// for 30 seconds. The browser also caches valid responses. A previous image
// is retained on short outages without depending on EventSub OAuth.
type channelAvatarCache struct {
	mu       sync.Mutex
	values   map[string]avatarValue
	pending  map[string]chan struct{}
	client   *http.Client
	eventsub *eventSubService
	auth     *TwitchAuth
	cacheDir string // optional persistent cache of verified public image bytes
}

type avatarValue struct {
	data        []byte
	contentType string
	until       time.Time
}

var defaultAvatar = []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="96" height="96" viewBox="0 0 96 96"><rect width="96" height="96" rx="20" fill="#323847"/><circle cx="48" cy="38" r="16" fill="#8e95aa"/><path d="M17 83c3-19 16-28 31-28s28 9 31 28" fill="#8e95aa"/></svg>`)

func newChannelAvatarCache(client *http.Client, eventsub *eventSubService) *channelAvatarCache {
	return &channelAvatarCache{client: client, eventsub: eventsub, values: make(map[string]avatarValue), pending: make(map[string]chan struct{})}
}

func avatarFallback() avatarValue {
	return avatarValue{data: defaultAvatar, contentType: "image/svg+xml; charset=utf-8", until: time.Now().Add(30 * time.Second)}
}

func (a *channelAvatarCache) get(ctx context.Context, login string) avatarValue {
	return a.getPlatform(ctx, "twitch", login)
}

func (a *channelAvatarCache) getPlatform(ctx context.Context, platform, login string) avatarValue {
	key := platform + ":" + login
	if a == nil || a.client == nil {
		return avatarFallback()
	}
	// The recording engine already uses Twitch's public GQL frontend for
	// anonymous playback. Avatar loading must not depend on EventSub OAuth.
	var creds eventSubToken
	if a.eventsub != nil {
		creds = a.eventsub.credentials()
	}
	for {
		a.mu.Lock()
		if _, ok := a.values[key]; !ok {
			if saved, ok := a.readStoredAvatar(key); ok {
				a.values[key] = saved
			}
		}
		if cached, ok := a.values[key]; ok && time.Now().Before(cached.until) {
			a.mu.Unlock()
			return cached
		}
		if pending, ok := a.pending[key]; ok {
			a.mu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return avatarFallback()
			}
		}
		done := make(chan struct{})
		a.pending[key] = done
		a.mu.Unlock()

		result := a.fetchPlatform(ctx, platform, login, creds)
		fresh := result.contentType != "image/svg+xml; charset=utf-8"
		a.mu.Lock()
		// A temporary Twitch outage must not replace a good profile image
		// with the generic icon during periodic cache refreshes.
		if result.contentType == "image/svg+xml; charset=utf-8" {
			if old, ok := a.values[key]; ok && old.contentType != result.contentType {
				old.until = time.Now().Add(30 * time.Minute)
				result = old
			}
		}
		if len(a.values) > 1000 { // bounded memory, including failed lookups
			for name, cached := range a.values {
				if time.Now().After(cached.until) {
					delete(a.values, name)
				}
			}
			if len(a.values) > 1000 {
				a.values = make(map[string]avatarValue)
			}
		}
		a.values[key] = result
		if fresh {
			// Keep last-good images for restarts and temporary CDN/API failures.
			// Public avatar files only; OAuth tokens are never written to this cache.
			a.storeAvatar(key, result)
		}
		delete(a.pending, key)
		close(done)
		a.mu.Unlock()
		return result
	}
}

func (a *channelAvatarCache) fetch(parent context.Context, login string, creds eventSubToken) avatarValue {
	return a.fetchPlatform(parent, "twitch", login, creds)
}

func (a *channelAvatarCache) fetchPlatform(parent context.Context, platform, login string, creds eventSubToken) avatarValue {
	fallback := avatarFallback()
	ctx, cancel := context.WithTimeout(parent, 7*time.Second)
	defer cancel()
	// Official Helix remains the first choice when the EventSub account is
	// connected. If not, use the same anonymous GQL endpoint Jeyvo
	// already uses to resolve live streams. A rejected token may be refreshed
	// by Helix without blocking avatar retrieval if the refresh fails.
	var rawURL string
	if platform == "kick" {
		rawURL = a.kickProfileImage(ctx, login)
	}
	if platform == "twitch" && a.eventsub != nil && creds.Access != "" && creds.ClientID != "" &&
		a.eventsub.Status().AuthState != "restored" && a.eventsub.Status().Error == "" {
		// Don't stall the image on a stale restored OAuth token: EventSub's own
		// event loop validates/rotates it. Leave time for public GQL fallback.
		helixCtx, cancelHelix := context.WithTimeout(ctx, 3*time.Second)
		response, err := a.eventsub.helix(helixCtx, creds, http.MethodGet, "/users?login="+url.QueryEscape(login), nil)
		cancelHelix()
		if err == nil {
			if response.StatusCode == http.StatusOK {
				var result struct {
					Data []struct {
						Login           string `json:"login"`
						ProfileImageURL string `json:"profile_image_url"`
					} `json:"data"`
				}
				if json.NewDecoder(io.LimitReader(response.Body, 32*1024)).Decode(&result) == nil &&
					len(result.Data) > 0 && strings.EqualFold(result.Data[0].Login, login) {
					rawURL = result.Data[0].ProfileImageURL
				}
			}
			_ = response.Body.Close()
		}
	}
	if rawURL == "" && platform == "twitch" && a.auth != nil && a.auth.token() != "" {
		// The browser session is an alternative *authenticated* Twitch account
		// connection. Its first-party OAuth and matching Client-ID can call
		// Helix without requiring a separate EventSub device login.
		rawURL = a.browserSessionProfileImage(ctx, login)
	}
	if rawURL == "" && platform == "twitch" {
		rawURL = a.publicProfileImage(ctx, login)
	}
	imageURL, err := url.Parse(rawURL)
	if err != nil || !allowedAvatarURL(platform, imageURL) {
		return fallback
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fallback
	}
	// Disallow redirects to another host, including after an otherwise safe URL.
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	imageResponse, err := client.Do(request)
	if err != nil {
		return fallback
	}
	defer imageResponse.Body.Close()
	if imageResponse.StatusCode != http.StatusOK || imageResponse.ContentLength > 1024*1024 {
		return fallback
	}
	image, err := io.ReadAll(io.LimitReader(imageResponse.Body, 1024*1024+1))
	if err != nil || len(image) == 0 || len(image) > 1024*1024 {
		return fallback
	}
	detected := http.DetectContentType(image)
	switch detected {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return avatarValue{data: image, contentType: detected, until: time.Now().Add(6 * time.Hour)}
	default:
		return fallback
	}
}

// browserSessionProfileImage reads a public profile through official Helix
// with the locally connected Twitch website session. The credential is never
// sent to the avatar CDN or the browser.
func (a *channelAvatarCache) browserSessionProfileImage(ctx context.Context, login string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, eventSubHelixURL+"/users?login="+url.QueryEscape(login), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+a.auth.token())
	req.Header.Set("Client-Id", twitchClientID)
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var result struct {
		Data []struct {
			Login string `json:"login"`
			Image string `json:"profile_image_url"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 32*1024)).Decode(&result) != nil || len(result.Data) == 0 || !strings.EqualFold(result.Data[0].Login, login) {
		return ""
	}
	return result.Data[0].Image
}

// publicProfileImage asks Twitch's public website GraphQL (already used
// for Jeyvo's anonymous HLS playback), never a third-party avatar proxy.
// This endpoint is unofficial, so unexpected responses simply use fallback.
func (a *channelAvatarCache) publicProfileImage(ctx context.Context, login string) string {
	query := `query JeyvoAvatar($login: String!) { user(login: $login) { login profileImageURL(width: 300) } }`
	body, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"login": login}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, twitchGQL, bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("Client-Id", twitchClientID)
	req.Header.Set("Content-Type", "application/json")
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var data struct {
		Data struct {
			User *struct {
				Login string `json:"login"`
				Image string `json:"profileImageURL"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32*1024)).Decode(&data); err != nil || data.Data.User == nil || !strings.EqualFold(data.Data.User.Login, login) {
		return ""
	}
	return data.Data.User.Image
}

// kickSlugFromChannel derives a bounded slug from a persisted Kick URL. User
// input can never supply a hostname or arbitrary URL to the avatar downloader.
var kickSlugPattern = regexp.MustCompile(`^[a-z0-9_]{2,40}$`)

func kickSlugFromChannel(ch Channel) string {
	if platform(ch.URL) != "Kick" {
		return ""
	}
	u, err := url.Parse(ch.URL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	slug := strings.ToLower(parts[0])
	if !kickSlugPattern.MatchString(slug) {
		return ""
	}
	return slug
}

// Never follow cross-origin redirects or fetch an image from an untrusted
// host, even if a channel profile supplies a malicious image URL (SSRF).
func allowedAvatarURL(platform string, u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.Port() != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if platform == "twitch" {
		return host == "static-cdn.jtvnw.net" && strings.HasPrefix(u.Path, "/jtv_user_pictures/")
	}
	if platform != "kick" {
		return false
	}
	switch host {
	case "d2egosedh0nm8l.cloudfront.net", "dbxmjjzl5pc1g.cloudfront.net", "files.kick.com", "images.kick.com":
		return strings.HasPrefix(u.Path, "/images/") || strings.HasPrefix(u.Path, "/uploads/")
	default:
		return false
	}
}

// The public website endpoint already used to discover Kick HLS playlists
// contains user.profilepic. Kick may challenge anonymous requests with
// Cloudflare; on failure we keep the last good avatar (or the fallback).
func (a *channelAvatarCache) kickProfileImage(ctx context.Context, slug string) string {
	if !kickSlugPattern.MatchString(slug) {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, kickAPI+url.PathEscape(slug), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", "https://kick.com/")
	client := *a.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		User struct {
			ProfilePic     string `json:"profilepic"`
			ProfileThumb   string `json:"profile_thumb"`
			ProfilePicture string `json:"profile_picture"`
		} `json:"user"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 128*1024)).Decode(&payload) != nil {
		return ""
	}
	for _, candidate := range []string{payload.User.ProfilePic, payload.User.ProfileThumb, payload.User.ProfilePicture} {
		if parsed, err := url.Parse(candidate); err == nil && allowedAvatarURL("kick", parsed) {
			return candidate
		}
	}
	return ""
}

func (a *API) serveChannelAvatar(w http.ResponseWriter, r *http.Request) {
	// Match IDs to our persisted channels instead of allowing arbitrary login
	// lookups against the Twitch API from a browser URL.
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/channels/"), "/avatar")
	if id == "" || strings.Contains(id, "/") {
		httpapi.WriteError(w, 404, "Канал не найден")
		return
	}
	var login, provider string
	for _, ch := range a.store.read().Channels {
		if ch.ID == id {
			if login = twitchLoginFromChannel(ch); login != "" {
				provider = "twitch"
			} else if login = kickSlugFromChannel(ch); login != "" {
				provider = "kick"
			}
			break
		}
	}
	if login == "" {
		httpapi.WriteError(w, 404, "Аватар канала недоступен")
		return
	}
	image := a.avatars.getPlatform(r.Context(), provider, login)
	lifetime := int(time.Until(image.until).Seconds())
	if lifetime < 30 {
		lifetime = 30
	}
	w.Header().Set("Content-Type", image.contentType)
	if image.contentType == "image/svg+xml; charset=utf-8" {
		// Do not retain placeholders across Twitch OAuth changes or restarts.
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "private, max-age="+strconv.Itoa(lifetime))
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(image.data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(image.data)
	}
}

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

type StreamInfo struct {
	Live          bool
	PlaylistURL   string
	MediaURL      string
	Title         string
	Author        string
	Codec         string
	SeparateAudio bool
	AudioURL      string
}

var errOffline = errors.New("канал не в эфире")

func probe(ctx context.Context, client *http.Client, ch Channel) (StreamInfo, error) {
	return probeWithAuth(ctx, client, ch, nil)
}

func probeWithAuth(ctx context.Context, client *http.Client, ch Channel, auth *TwitchAuth) (StreamInfo, error) {
	var info StreamInfo
	if err := validateInputURL(ch.URL); err != nil {
		return info, err
	}
	kind := platform(ch.URL)
	switch kind {
	case "Twitch":
		info, err := twitchResolveWithAuth(ctx, client, ch.URL, auth)
		if err != nil {
			return info, err
		}
		info, err = finalizeStream(ctx, client, ch, info)
		if err == nil && info.Live {
			title, author := twitchMetadata(ctx, client, ch.URL, info.Author)
			if title != "" {
				info.Title = title
			}
			if author != "" {
				info.Author = author
			}
		}
		return info, err
	case "Kick":
		info, err := kickResolve(ctx, client, ch.URL)
		if err != nil {
			return info, err
		}
		return finalizeStream(ctx, client, ch, info)
	case "YouTube":
		info, err := youtubeResolve(ctx, client, ch.URL)
		if err != nil {
			return info, err
		}
		return finalizeStream(ctx, client, ch, info)
	default:
		// HLS URLs need not end in .m3u8: signed CDN URLs often have no extension.
		info = StreamInfo{Live: true, PlaylistURL: ch.URL, Title: "Прямой эфир", Author: ch.Name}
		return finalizeStream(ctx, client, ch, info)
	}
}

func finalizeStream(ctx context.Context, client *http.Client, ch Channel, info StreamInfo) (StreamInfo, error) {
	if !info.Live {
		return info, nil
	}
	if info.Title == "" {
		info.Title = "Прямой эфир"
	}
	if info.Author == "" {
		info.Author = ch.Name
	}
	tracks, err := resolveMediaTracks(ctx, client, info.PlaylistURL, ch.Quality, ch.URL)
	p := tracks.Playlist
	if err != nil {
		if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 410") {
			return StreamInfo{Live: false, Title: info.Title, Author: info.Author}, nil
		}
		return StreamInfo{}, fmt.Errorf("HLS (%s): %w", platform(ch.URL), err)
	}
	if p.EndList {
		return StreamInfo{Live: false, Title: info.Title, Author: info.Author}, nil
	}
	info.MediaURL = tracks.VideoURL
	info.AudioURL = tracks.AudioURL
	info.SeparateAudio = tracks.AudioURL != ""
	info.Codec = tracks.Codecs
	info.Live = true
	return info, nil
}

func loadJSON(ctx context.Context, client *http.Client, method, endpoint, referer string, body []byte, extra map[string]string) (map[string]json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, errOffline
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("API HTTP %d (возможно, площадка изменила доступ или требует авторизацию)", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var parsed map[string]json.RawMessage
	if err = json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("некорректный JSON API: %w", err)
	}
	return parsed, nil
}

// Unofficial Twitch frontend API. If Twitch changes this endpoint, an explicit error is emitted.
var twitchGQL = "https://gql.twitch.tv/gql"

var errTwitchIntegrityNeeded = errors.New("Twitch отклонил playback token")

func twitchNeedsIntegrity(err error) bool {
	if err == nil || errors.Is(err, errOffline) {
		return false
	}
	return errors.Is(err, errTwitchIntegrityNeeded) || strings.Contains(err.Error(), "API HTTP 400") || strings.Contains(err.Error(), "API HTTP 403")
}

const twitchClientID = "kimne78kx3ncx6brgo4mv6wki5h1ko"
const twitchPlaybackHash = "ed230aa1e33e07eebb8928504583da78a5173989fadfb1ac94be06a04f3cdbe9"

const twitchPlaybackQuery = `query PlaybackAccessToken_Template($login: String!, $isLive: Boolean!, $vodID: ID!, $isVod: Boolean!, $playerType: String!) { streamPlaybackAccessToken(channelName: $login, params: {platform: "web", playerBackend: "mediaplayer", playerType: $playerType}) @include(if: $isLive) { value signature __typename } videoPlaybackAccessToken(id: $vodID, params: {platform: "web", playerBackend: "mediaplayer", playerType: $playerType}) @include(if: $isVod) { value signature __typename }}`

func twitchResolve(ctx context.Context, client *http.Client, raw string) (StreamInfo, error) {
	return twitchResolveWithAuth(ctx, client, raw, nil)
}

func twitchResolveWithAuth(ctx context.Context, client *http.Client, raw string, auth *TwitchAuth) (StreamInfo, error) {
	u, _ := url.Parse(raw)
	slug := strings.ToLower(strings.Trim(strings.Split(strings.Trim(u.Path, "/"), "/")[0], " "))
	if slug == "" || slug == "directory" || slug == "videos" {
		return StreamInfo{}, errors.New("нужна ссылка на канал Twitch")
	}
	headers := map[string]string{"Client-Id": twitchClientID}
	sessionToken := ""
	if auth != nil {
		sessionToken = auth.token()
		if sessionToken != "" {
			headers["Authorization"] = "OAuth " + sessionToken
		}
		if ci, ok := auth.integrityHeaders(); ok {
			for key, value := range ci {
				headers[key] = value
			}
		}
	}
	value, signature, err := getTwitchPlaybackToken(ctx, client, raw, slug, headers)
	// Twitch may demand Client-Integrity for its private playback endpoint.
	// When needed, let Chromium execute Twitch's own script, cache its response,
	// then retry playback ONCE.  A temporary network failure never launches it.
	if err != nil && auth != nil && twitchNeedsIntegrity(err) {
		if headers["Client-Integrity"] != "" {
			auth.invalidateIntegrity()
		}
		if auth.refreshIntegrity(ctx, slug, false) == nil {
			if ci, ok := auth.integrityHeaders(); ok {
				for key, val := range ci {
					headers[key] = val
				}
				value, signature, err = getTwitchPlaybackToken(ctx, client, raw, slug, headers)
			}
		}
	}
	if err != nil && sessionToken != "" {
		// Never lose a public stream just because account authentication or
		// Client-Integrity wasn't accepted. The HLS ad filter stays active.
		auth.setPlayback(false, "Авторизованный поток недоступен. Используется обычная запись с фильтрацией рекламы.")
		delete(headers, "Authorization")
		delete(headers, "Client-Integrity")
		delete(headers, "Device-Id")
		value, signature, err = getTwitchPlaybackToken(ctx, client, raw, slug, headers)
	} else if err == nil && sessionToken != "" && auth != nil {
		auth.setPlayback(true, "")
	}
	if errors.Is(err, errOffline) {
		return StreamInfo{Live: false, Author: slug}, nil
	}
	if err != nil {
		return StreamInfo{}, err
	}
	uri := url.URL{Scheme: "https", Host: "usher.ttvnw.net", Path: "/api/v2/channel/hls/" + slug + ".m3u8"}
	q := uri.Query()
	q.Set("sig", signature)
	q.Set("token", value)
	q.Set("allow_source", "true")
	q.Set("allow_audio_only", "false")
	q.Set("platform", "web")
	q.Set("supported_codecs", "h264")
	q.Set("playlist_include_framerate", "true")
	q.Set("p", newID()[:7])
	uri.RawQuery = q.Encode()
	return StreamInfo{Live: true, PlaylistURL: uri.String(), Author: slug, Title: "Прямой эфир"}, nil
}

// Prefer the currently maintained persisted query used by Streamlink; Twitch
// can change its private API without notice. The historical full GraphQL query
// remains a compatibility fallback for older endpoint behavior.
func getTwitchPlaybackToken(ctx context.Context, client *http.Client, referer, slug string, headers map[string]string) (string, string, error) {
	requests := []map[string]any{
		{"operationName": "PlaybackAccessToken", "extensions": map[string]any{"persistedQuery": map[string]any{"version": 1, "sha256Hash": twitchPlaybackHash}},
			"variables": map[string]any{"isLive": true, "login": slug, "isVod": false, "vodID": "", "playerType": "embed", "platform": "site"}},
		{"operationName": "PlaybackAccessToken_Template", "query": twitchPlaybackQuery,
			"variables": map[string]any{"isLive": true, "login": slug, "isVod": false, "vodID": "", "playerType": "site"}},
	}
	var lastErr error
	for _, request := range requests {
		body, _ := json.Marshal(request)
		obj, err := loadJSON(ctx, client, "POST", twitchGQL, referer, body, headers)
		if err != nil {
			lastErr = err
			continue
		}
		if len(obj["errors"]) > 0 {
			lastErr = errTwitchIntegrityNeeded
			continue
		}
		var response struct {
			Data struct {
				Stream struct {
					Value     string `json:"value"`
					Signature string `json:"signature"`
				} `json:"streamPlaybackAccessToken"`
			} `json:"data"`
		}
		raw, _ := json.Marshal(obj)
		if json.Unmarshal(raw, &response) == nil && response.Data.Stream.Value != "" && response.Data.Stream.Signature != "" {
			return response.Data.Stream.Value, response.Data.Stream.Signature, nil
		}
		// Explicit null means an offline stream. Do not launch Chromium for
		// every channel check just because the compatibility query fails.
		var playbackData map[string]json.RawMessage
		if json.Unmarshal(obj["data"], &playbackData) == nil {
			if tokenField, exists := playbackData["streamPlaybackAccessToken"]; exists && bytes.Equal(bytes.TrimSpace(tokenField), []byte("null")) {
				return "", "", errOffline
			}
		}
		lastErr = errOffline
	}
	if lastErr == nil {
		lastErr = errors.New("Twitch не ответил на запрос трансляции")
	}
	return "", "", lastErr
}

var kickAPI = "https://kick.com/api/v2/channels/"

func kickResolve(ctx context.Context, client *http.Client, raw string) (StreamInfo, error) {
	u, _ := url.Parse(raw)
	slug := strings.Trim(strings.Split(strings.Trim(u.Path, "/"), "/")[0], " ")
	if slug == "" {
		return StreamInfo{}, errors.New("нужна ссылка на канал Kick")
	}
	obj, err := loadJSON(ctx, client, "GET", kickAPI+url.PathEscape(slug), raw, nil, nil)
	if err != nil {
		if errors.Is(err, errOffline) {
			return StreamInfo{Live: false}, nil
		}
		return StreamInfo{}, err
	}
	var payload struct {
		Playback   string `json:"playback_url"`
		Livestream *struct {
			Title string      `json:"session_title"`
			ID    json.Number `json:"id"`
		} `json:"livestream"`
		User struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	rawObj, _ := json.Marshal(obj)
	if err = json.Unmarshal(rawObj, &payload); err != nil {
		return StreamInfo{}, err
	}
	if payload.Livestream == nil {
		return StreamInfo{Live: false}, nil
	}
	if payload.Playback == "" {
		return StreamInfo{}, errors.New("Kick сообщает об эфире, но не передал playback_url")
	}
	return StreamInfo{Live: true, PlaylistURL: payload.Playback, Title: payload.Livestream.Title, Author: firstNonempty(payload.User.Username, slug)}, nil
}

// Best-effort title from Twitch's public GraphQL frontend endpoint.
func twitchMetadata(ctx context.Context, client *http.Client, raw, slug string) (string, string) {
	query := `query JeyvoMetadata($login: String!) { user(login: $login) { displayName stream { title } } }`
	req := map[string]any{"query": query, "variables": map[string]any{"login": slug}}
	rawBody, _ := json.Marshal(req)
	obj, err := loadJSON(ctx, client, "POST", twitchGQL, raw, rawBody, map[string]string{"Client-Id": twitchClientID})
	if err != nil {
		return "", ""
	}
	var data struct {
		User *struct {
			DisplayName string `json:"displayName"`
			Stream      *struct {
				Title string `json:"title"`
			} `json:"stream"`
		} `json:"user"`
	}
	if json.Unmarshal(obj["data"], &data) != nil || data.User == nil {
		return "", ""
	}
	title := ""
	if data.User.Stream != nil {
		title = data.User.Stream.Title
	}
	return title, data.User.DisplayName
}

func firstNonempty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

var youtubeWatchBase = "https://www.youtube.com"
var jsonStringHLS = regexp.MustCompile(`"hlsManifestUrl"\s*:\s*("(?:\\.|[^"\\])*")`)
var jsonStringTitle = regexp.MustCompile(`<meta\s+property="og:title"\s+content="([^"]*)"`)
var youtubeIDPattern = regexp.MustCompile(`(?i)(?:"videoId"\s*:\s*"|[?&]v=|/live/|youtu\.be/)([a-zA-Z0-9_-]{11})`)

func fetchHTML(ctx context.Context, client *http.Client, rawURL string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("YouTube HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", "", err
	}
	return string(data), resp.Request.URL.String(), nil
}

func youtubeResolve(ctx context.Context, client *http.Client, raw string) (StreamInfo, error) {
	u, _ := url.Parse(raw)
	// /@handle/live redirects to the active video; /watch?v=... stays on the video.
	watch := raw
	if u.Hostname() == "youtu.be" {
		watch = youtubeWatchBase + "/watch?v=" + strings.Trim(u.Path, "/")
	}
	page, finalURL, err := fetchHTML(ctx, client, watch)
	if err != nil {
		return StreamInfo{}, err
	}
	title := "Прямой эфир"
	if m := jsonStringTitle.FindStringSubmatch(page); len(m) > 1 {
		title = html.UnescapeString(m[1])
	}
	if match := jsonStringHLS.FindStringSubmatch(page); len(match) > 1 {
		var hls string
		if err = json.Unmarshal([]byte(match[1]), &hls); err == nil && hls != "" {
			return StreamInfo{Live: true, PlaylistURL: hls, Title: title, Author: guessName(raw)}, nil
		}
	}
	// Some channel /live pages don't redirect, but embed the active video ID in HTML.
	if !strings.Contains(finalURL, "watch?v=") && strings.Contains(page, `"isLiveNow":true`) {
		if m := youtubeIDPattern.FindStringSubmatch(page); len(m) > 1 {
			second := youtubeWatchBase + "/watch?v=" + m[1]
			if second != watch {
				p, _, e := fetchHTML(ctx, client, second)
				if e == nil {
					if match := jsonStringHLS.FindStringSubmatch(p); len(match) > 1 {
						var hls string
						if json.Unmarshal([]byte(match[1]), &hls) == nil && hls != "" {
							return StreamInfo{Live: true, PlaylistURL: hls, Title: title, Author: guessName(raw)}, nil
						}
					}
				}
			}
		}
	}
	if strings.Contains(page, `"isLiveNow":true`) || strings.Contains(page, `"isLive":true`) {
		return StreamInfo{}, errors.New("YouTube показывает эфир, но не отдаёт HLS-ссылку без авторизации. Используйте прямой .m3u8 URL")
	}
	return StreamInfo{Live: false}, nil
}

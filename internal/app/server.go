package app

import (
	"context"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/chatbadges"
	"github.com/0xDive/jeyvo/internal/chatemotes"
	"github.com/0xDive/jeyvo/internal/httpapi"
	"github.com/0xDive/jeyvo/internal/updater"
)

type API struct {
	updates              *updater.Service
	remote               bool
	store                *Store
	manager              *Manager
	client               *http.Client
	auth                 *TwitchAuth
	static               http.Handler
	hardware             *videoCapabilitiesCache
	avatars              *channelAvatarCache
	emotes               *chatemotes.Service
	badges               *chatbadges.Service
	backupMu             sync.Mutex
	backupPending        *pendingBackup
	playbackCache        playbackInfoCache
	thumbnailSheetMu     sync.Mutex
	thumbnailSheetActive map[string]bool
	thumbnailSheetFailed map[string]time.Time
	searchService        searchService
	cleanupState         sourceCleanupState
	dvrCache             dvrCache
	historyDups          historyDuplicateScanner
	playbackIssueMu      sync.Mutex
	playbackIssues       map[string]time.Time
}

// Encoder metadata is persisted and only rescanned on explicit refresh or a
// change to the FFmpeg executable.
func (a *API) videoCapabilities(force bool) VideoCapabilities {
	return a.hardware.get(context.Background(), force)
}

func newHandler(store *Store, m *Manager, client *http.Client, fsys fs.FS) http.Handler {
	return newHandlerWithPolicy(store, m, client, fsys, nil)
}

func newRemoteHandler(store *Store, m *Manager, client *http.Client, fsys fs.FS, policy remoteWebPolicy) http.Handler {
	return newHandlerWithPolicy(store, m, client, fsys, &policy)
}

func newHandlerWithPolicy(store *Store, m *Manager, client *http.Client, fsys fs.FS, remote *remoteWebPolicy) http.Handler {
	avatarCache := newChannelAvatarCache(client, m.eventsub)
	avatarCache.auth = m.auth
	avatarCache.cacheDir = filepath.Join(filepath.Dir(store.file), "avatars")
	a := &API{store: store, remote: remote != nil, manager: m, client: client, auth: m.auth, hardware: m.hardware, avatars: avatarCache, emotes: chatemotes.NewService(client, twitchGQL, twitchClientID), badges: chatbadges.NewService(client, filepath.Join(filepath.Dir(store.file), "chat-badges"), m.eventsub.badgeHelixData), static: http.FileServer(http.FS(fsys))}
	if remote == nil {
		a.updates = updater.New(filepath.Dir(store.file), version)
		if m != nil && m.root != nil {
			go a.updates.AutoCheck(m.root)
		}
	}
	return httpapi.SecureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if remote != nil {
			// A dedicated endpoint never grants loopback access without a key,
			// even if Cloudflare/Tailscale rewrites Host to localhost.
			if !remote.authorize(w, r, store) {
				return
			}
			if r.URL.Path == "/api/twitch/extension/complete" {
				httpapi.WriteError(w, http.StatusNotFound, "Маршрут недоступен")
				return
			}
		} else {
			if r.URL.Path == "/api/twitch/extension/complete" {
				a.handleExtension(w, r)
				return
			}
			if !httpapi.LocalRequest(r) {
				httpapi.WriteError(w, http.StatusForbidden, "Панель доступна только локально")
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			a.handle(w, r)
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			httpapi.WriteError(w, 405, "Метод не поддерживается")
			return
		}
		a.static.ServeHTTP(w, r)
	}))
}

func (a *API) state() any {
	d := a.store.read()
	rt := a.manager.statuses()
	var channels []any
	for _, ch := range d.Channels {
		st, ok := rt[ch.ID]
		if !ok {
			st = Runtime{State: "waiting", Detail: "Ожидание"}
		}
		channels = append(channels, map[string]any{"id": ch.ID, "name": ch.Name, "url": ch.URL, "quality": ch.Quality, "group_id": ch.GroupID, "enabled": ch.Enabled, "profile": ch.Profile, "automation": ch.Automation, "automation_status": a.manager.automationStatus(ch, time.Now()), "runtime": st})
	}
	if channels == nil {
		channels = []any{}
	}
	records := d.Recordings
	if len(records) > 40 {
		records = records[:40]
	}
	events := d.Events
	if len(events) > 50 {
		events = events[:50]
	}
	// Old state.json event records may predate diagnostic redaction.
	cleanEvents := make([]Event, len(events))
	copy(cleanEvents, events)
	for i := range cleanEvents {
		cleanEvents[i].Message = redactDiagnostics(cleanEvents[i].Message)
	}
	events = cleanEvents
	var total int64
	for _, r := range d.Recordings {
		total += r.Bytes
	}
	twitch := TwitchSessionStatus{Playback: "anonymous", Browser: "idle"}
	if a.auth != nil {
		twitch = a.auth.Status()
	}
	return map[string]any{"version": version, "twitch": twitch, "eventsub": func() EventSubStatus {
		if a.manager.eventsub != nil {
			return a.manager.eventsub.Status()
		}
		return EventSubStatus{}
	}(), "chat_archives": a.manager.chatArchiveSnapshot(), "channels": channels, "channel_groups": d.Groups, "channel_views": d.Views, "recordings": records, "events": events, "settings": a.store.remoteSettings(), "web_access": a.store.remoteAccessStatus(), "capture_limits": func() map[string]int {
		active, queued := a.manager.captureGate.Counts()
		return map[string]int{"active": active, "queued": queued, "maximum": d.Settings.MaxConcurrentCaptures}
	}(), "totals": map[string]any{"count": len(d.Recordings), "bytes": total}, "health": map[string]any{"native_hls": true, "single_binary": true, "transcoding": false, "native_ts_remux": true, "gpu_optional": true}}
}

func (a *API) handle(w http.ResponseWriter, r *http.Request) {
	// Keep specialised routes before the generic recording paths. Several
	// collections deliberately have more specific endpoints below /api/recordings.
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/api/channels/") && strings.HasSuffix(r.URL.Path, "/avatar") {
		a.serveChannelAvatar(w, r)
		return
	}
	if httpapi.Dispatch(w, r,
		a.routeUpdates,
		a.handleRecordingSources,
		a.handleVODCatalog, a.handleVODImports, a.handleGlobalSearch,
		a.handleSafeSources, a.handleQualityMap, a.handleMoments,
		a.handleStorageForecast, a.handleDVR, a.handleClips, a.handleLibraryMeta,
		a.handleRecoveryWorkbench, a.handleIntegrityCenter, a.handleStreamerHistory,
		a.handleChannelHub, a.handleBackups,
		a.routeEventSub, a.routeMonitoring, a.routeRecordings, a.routeJobs,
		a.routeTwitch, a.routeChannels, a.routeSettings,
	) {
		return
	}
	httpapi.WriteError(w, http.StatusNotFound, "Адрес не найден")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

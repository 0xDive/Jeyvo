package app

// Streamer history is a read-only view over persisted records. A shared VOD ID
// identifies the same platform archive; a temporal overlap is only a hint.
// Full-media SHA-256 matches are accepted exclusively from an explicit scan,
// and file validity is rechecked before those matches are exposed.

import (
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/httpapi"
)

type HistoryCopy struct {
	RecordID          string    `json:"record_id"`
	Status            string    `json:"status"`
	MissingSegments   uint64    `json:"missing_segments"`
	RecoveredSegments uint64    `json:"recovered_segments"`
	SourceCount       int       `json:"source_count"`
	CanPlay           bool      `json:"can_play"`
	Kind              string    `json:"kind"` // captured or vod
	Title             string    `json:"title"`
	StartedAt         time.Time `json:"started_at"`
	Duration          float64   `json:"duration_seconds"`
	Bytes             int64     `json:"bytes"`
	Verification      string    `json:"verification"`
	HasChat           bool      `json:"has_chat"`
	VODID             string    `json:"vod_id,omitempty"`
	ExactMatch        bool      `json:"exact_match,omitempty"` // full SHA-256 of distinct media files
	ApproximateTime   bool      `json:"approximate_time,omitempty"`
}

type HistorySession struct {
	ID          string        `json:"id"`
	Streamer    string        `json:"streamer"`
	StreamerKey string        `json:"streamer_key"`
	Platform    string        `json:"platform"`
	StartedAt   time.Time     `json:"started_at"`
	Title       string        `json:"title"`
	Match       string        `json:"match"` // independent, same_vod, possible_overlap, exact_file
	Copies      []HistoryCopy `json:"copies"`
}

type HistoryStreamer struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Sessions int    `json:"sessions"`
	Copies   int    `json:"copies"`
}

type HistoryResponse struct {
	Streamers          []HistoryStreamer `json:"streamers"`
	Sessions           []HistorySession  `json:"sessions"`
	TotalSessions      int               `json:"total_sessions"`
	AvailableSessions  int               `json:"available_sessions"`
	TotalCopies        int               `json:"total_copies"`
	ExactSessions      int               `json:"exact_sessions"`
	PossibleSessions   int               `json:"possible_sessions"`
	Offset             int               `json:"offset"`
	Limit              int               `json:"limit"`
	HasPossibleMatches bool              `json:"has_possible_matches"`
}

type historyOptions struct {
	Search, Streamer, Source, Match string
	Days                            int
	Now                             time.Time
	Fingerprints                    map[string]string // validated full-media hashes by record ID
}

func canonicalLogin(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" || len(raw) > 60 {
		return ""
	}
	for _, r := range raw {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return ""
		}
	}
	return raw
}

func historyStreamerKey(r Record, channels map[string]Channel) (string, string, string) {
	platform := strings.ToLower(strings.TrimSpace(r.Platform))
	if platform == "" {
		platform = "other"
	}
	login := canonicalLogin(r.ImportChannelLogin)
	if login == "" {
		login = canonicalLogin(r.TwitchLogin)
	}
	if login == "" && platform == "kick" && r.ImportSourceURL != "" {
		if u, err := url.Parse(r.ImportSourceURL); err == nil && (u.Hostname() == "kick.com" || u.Hostname() == "www.kick.com") {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) > 0 {
				login = canonicalLogin(parts[0])
			}
		}
	}
	if ch, ok := channels[r.ChannelID]; ok {
		if u, err := url.Parse(ch.URL); err == nil {
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			channelPlatform := ""
			switch host {
			case "twitch.tv", "m.twitch.tv":
				channelPlatform = "twitch"
			case "kick.com":
				channelPlatform = "kick"
			}
			if channelPlatform != "" && (platform == "other" || platform == channelPlatform) {
				platform = channelPlatform
				if login == "" {
					parts := strings.Split(strings.Trim(u.Path, "/"), "/")
					if len(parts) > 0 && parts[0] != "videos" {
						login = canonicalLogin(parts[0])
					}
				}
			}
		}
	}
	if login == "" && r.ImportVODID != "" &&
		(strings.EqualFold(strings.TrimSpace(r.Name), "Twitch") ||
			strings.EqualFold(strings.TrimSpace(r.Name), "Kick") || strings.TrimSpace(r.Name) == "") {
		// VOD metadata can be unavailable during platform API outages. A
		// placeholder ("Twitch") is not a broadcaster's actual login: give
		// such imports separate identities instead of mixing all creators.
		login = "unresolved-vod-" + canonicalLogin(r.ImportVODID)
	}
	if login == "" {
		login = canonicalLogin(r.Name) // Legacy display names are a weaker fallback.
	}
	if login == "" && r.ChannelID != "" {
		login = "local-" + r.ChannelID
	}
	if login == "" {
		login = "unknown-" + r.ID
	}
	label := strings.TrimSpace(r.Name)
	if label == "" {
		label = login
	}
	return platform + ":" + login, label, platform
}

func historyInterval(r Record) (time.Time, time.Time, bool) {
	// Importers without platform broadcast timestamps use their *download* time;
	// that must never be treated as evidence of a simultaneous livestream.
	if r.ImportVODID != "" && r.ImportBroadcastKnown != nil && !*r.ImportBroadcastKnown {
		return time.Time{}, time.Time{}, false
	}
	if r.StartedAt.IsZero() || r.DurationSeconds <= 0 || r.DurationSeconds > 7*24*3600 {
		return time.Time{}, time.Time{}, false
	}
	duration := time.Duration(r.DurationSeconds * float64(time.Second))
	return r.StartedAt, r.StartedAt.Add(duration), true
}

func possibleSameStream(a, b Record) bool {
	if a.ID == b.ID {
		return false
	}
	if a.ImportVODID != "" && b.ImportVODID != "" {
		// Different known VOD IDs are NOT duplicates just because a clock overlaps.
		return a.ImportVODID == b.ImportVODID && strings.EqualFold(a.Platform, b.Platform)
	}
	startA, endA, okA := historyInterval(a)
	startB, endB, okB := historyInterval(b)
	if !okA || !okB || startA.Sub(startB) > 12*time.Hour || startB.Sub(startA) > 12*time.Hour {
		return false
	}
	start := startA
	if startB.After(start) {
		start = startB
	}
	end := endA
	if endB.Before(end) {
		end = endB
	}
	overlap := end.Sub(start)
	if overlap <= 0 {
		return false
	}
	shorter := endA.Sub(startA)
	if d := endB.Sub(startB); d < shorter {
		shorter = d
	}
	return overlap >= 90*time.Second && overlap >= shorter/2
}

// The history never labels a missing, symlinked or still-growing media file
// as playable. The playback endpoint performs its own authorization too.
func historyPlayableVideo(rec Record) bool {
	if len(rec.Files) != 1 || (rec.Status != "done" && rec.Status != "incomplete" && rec.Status != "stopped") {
		return false
	}
	path := rec.Files[0].Path
	lower := strings.ToLower(path)
	if !strings.HasSuffix(lower, ".mp4") && !strings.HasSuffix(lower, ".mov") {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func savedChatExists(rec Record) bool {
	if rec.ChatFile == "" {
		return false
	}
	st, err := os.Lstat(rec.ChatFile)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func buildStreamerHistory(data DiskState, search string) HistoryResponse {
	return buildStreamerHistoryWithOptions(data, historyOptions{Search: search})
}

func buildStreamerHistoryWithOptions(data DiskState, options historyOptions) HistoryResponse {
	answer := HistoryResponse{Streamers: []HistoryStreamer{}, Sessions: []HistorySession{}}
	channelByID := make(map[string]Channel, len(data.Channels))
	for _, ch := range data.Channels {
		channelByID[ch.ID] = ch
	}
	type grouped struct {
		rec                 Record
		key, name, platform string
	}
	rows := make([]grouped, 0, len(data.Recordings))
	for _, rec := range data.Recordings {
		key, name, platform := historyStreamerKey(rec, channelByID)
		rows = append(rows, grouped{rec, key, name, platform})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].rec.StartedAt.Equal(rows[j].rec.StartedAt) {
			return rows[i].rec.ID < rows[j].rec.ID
		}
		return rows[i].rec.StartedAt.Before(rows[j].rec.StartedAt)
	})

	// Union groups rather than a greedy, single-session assignment: an archive
	// can be linked by VOD ID to one copy and by exact bytes to a third copy.
	parent := make([]int, len(rows))
	vodIDs := make([]map[string]bool, len(rows))
	for i, row := range rows {
		parent[i] = i
		vodIDs[i] = make(map[string]bool)
		if row.rec.ImportVODID != "" {
			vodIDs[i][row.rec.ImportVODID] = true
		}
	}
	var root func(int) int
	root = func(i int) int {
		if parent[i] != i {
			parent[i] = root(parent[i])
		}
		return parent[i]
	}
	join := func(a, b int, verified bool) {
		a, b = root(a), root(b)
		if a == b {
			return
		}
		if !verified && len(vodIDs[a]) > 0 && len(vodIDs[b]) > 0 {
			compatible := false
			for id := range vodIDs[a] {
				if vodIDs[b][id] {
					compatible = true
					break
				}
			}
			if !compatible || len(vodIDs[a]) > 1 || len(vodIDs[b]) > 1 {
				return
			}
		}
		if b < a {
			a, b = b, a
		}
		parent[b] = a
		for id := range vodIDs[b] {
			vodIDs[a][id] = true
		}
	}
	seenVOD := map[string]int{}
	seenDigest := map[string]int{}
	recent := map[string][]int{}
	for i, row := range rows {
		if row.rec.ImportVODID != "" {
			k := row.key + "\x00" + row.rec.ImportVODID
			if prev, ok := seenVOD[k]; ok {
				join(prev, i, true)
			}
			seenVOD[k] = i
		}
		if digest := options.Fingerprints[row.rec.ID]; digest != "" {
			k := row.key + "\x00" + digest
			if prev, ok := seenDigest[k]; ok {
				join(prev, i, true)
			}
			seenDigest[k] = i
		}
		// Bounded recent-list scan, never O(n^2) across old broadcasts.
		indices := recent[row.key]
		for j := len(indices) - 1; j >= 0 && len(indices)-j <= 128; j-- {
			prev := indices[j]
			if !row.rec.StartedAt.IsZero() && !rows[prev].rec.StartedAt.IsZero() && row.rec.StartedAt.Sub(rows[prev].rec.StartedAt) > 12*time.Hour {
				break
			}
			if possibleSameStream(rows[prev].rec, row.rec) {
				join(prev, i, false)
			}
		}
		recent[row.key] = append(indices, i)
	}

	groups := map[int][]int{}
	keys := make([]int, 0)
	for i := range rows {
		r := root(i)
		if _, found := groups[r]; !found {
			keys = append(keys, r)
		}
		groups[r] = append(groups[r], i)
	}
	sort.Ints(keys)
	all := make([]HistorySession, 0, len(keys))
	for _, groupKey := range keys {
		members := groups[groupKey]
		first := rows[members[0]]
		s := HistorySession{ID: "history_" + first.rec.ID, Streamer: first.name, StreamerKey: first.key, Platform: first.platform, StartedAt: first.rec.StartedAt, Title: first.rec.Title, Match: "independent", Copies: make([]HistoryCopy, 0, len(members))}
		allDigest, allVOD := "", ""
		exactCounts := map[string]int{}
		for j, index := range members {
			row := rows[index]
			if !row.rec.StartedAt.IsZero() && (s.StartedAt.IsZero() || row.rec.StartedAt.Before(s.StartedAt)) {
				s.StartedAt = row.rec.StartedAt
			}
			if j == 0 {
				allDigest = options.Fingerprints[row.rec.ID]
				allVOD = row.rec.ImportVODID
			}
			if row.rec.ImportVODID == "" || row.rec.ImportVODID != allVOD {
				allVOD = ""
			}
			if options.Fingerprints[row.rec.ID] == "" || options.Fingerprints[row.rec.ID] != allDigest {
				allDigest = ""
			}
			if digest := options.Fingerprints[row.rec.ID]; digest != "" {
				exactCounts[digest]++
			}
			kind := "captured"
			if row.rec.ImportVODID != "" {
				kind = "vod"
			}
			s.Copies = append(s.Copies, HistoryCopy{
				RecordID: row.rec.ID, Kind: kind, Title: row.rec.Title, StartedAt: row.rec.StartedAt,
				Duration: row.rec.DurationSeconds, Bytes: row.rec.Bytes, Verification: row.rec.Verification.Status,
				Status: row.rec.Status, MissingSegments: row.rec.MissingSegments, RecoveredSegments: row.rec.RecoveredSegments,
				SourceCount: len(row.rec.Files) + len(row.rec.SourceFiles),
				CanPlay:     historyPlayableVideo(row.rec),
				HasChat:     savedChatExists(row.rec), VODID: row.rec.ImportVODID,
				ApproximateTime: row.rec.ImportVODID != "" && row.rec.ImportBroadcastKnown != nil && !*row.rec.ImportBroadcastKnown,
			})
		}
		if len(members) > 1 {
			switch {
			case allDigest != "":
				s.Match = "exact_file"
			case allVOD != "":
				s.Match = "same_vod"
			default:
				s.Match = "possible_overlap"
			}
		}
		for j, index := range members {
			if digest := options.Fingerprints[rows[index].rec.ID]; digest != "" && exactCounts[digest] >= 2 {
				s.Copies[j].ExactMatch = true
			}
		}
		all = append(all, s)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].StartedAt.Equal(all[j].StartedAt) {
			return all[i].ID < all[j].ID
		}
		return all[i].StartedAt.After(all[j].StartedAt)
	})
	q := strings.ToLower(strings.TrimSpace(options.Search))
	cutoff := time.Time{}
	if options.Days > 0 {
		now := options.Now
		if now.IsZero() {
			now = time.Now().UTC()
		}
		cutoff = now.AddDate(0, 0, -options.Days)
	}
	// Streamer navigation counts reflect search/filters, but are not restricted
	// by the currently selected streamer. Paging is applied afterwards.
	streamers := map[string]*HistoryStreamer{}
	for _, s := range all {
		if !cutoff.IsZero() && s.StartedAt.Before(cutoff) {
			continue
		}
		captured, vod := false, false
		for _, c := range s.Copies {
			captured = captured || c.Kind == "captured"
			vod = vod || c.Kind == "vod"
		}
		switch options.Source {
		case "captured":
			if !captured {
				continue
			}
		case "vod":
			if !vod {
				continue
			}
		case "mixed":
			if !vod || !captured {
				continue
			}
		}
		if options.Match != "" && options.Match != "all" && options.Match != s.Match {
			continue
		}
		if q != "" {
			match := strings.Contains(strings.ToLower(s.Streamer+" "+s.StreamerKey+" "+s.Platform+" "+s.Title), q)
			for _, c := range s.Copies {
				if strings.Contains(strings.ToLower(c.Title+" "+c.RecordID+" "+c.VODID), q) {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		item := streamers[s.StreamerKey]
		if item == nil {
			item = &HistoryStreamer{Key: s.StreamerKey, Name: s.Streamer, Platform: s.Platform}
			streamers[s.StreamerKey] = item
		}
		item.Sessions++
		item.Copies += len(s.Copies)
		answer.AvailableSessions++
		if options.Streamer != "" && options.Streamer != s.StreamerKey {
			continue
		}
		answer.Sessions = append(answer.Sessions, s)
		answer.TotalCopies += len(s.Copies)
		if s.Match == "exact_file" {
			answer.ExactSessions++
		}
		if s.Match == "possible_overlap" {
			answer.PossibleSessions++
			answer.HasPossibleMatches = true
		}
	}
	for _, row := range streamers {
		answer.Streamers = append(answer.Streamers, *row)
	}
	sort.Slice(answer.Streamers, func(i, j int) bool {
		if answer.Streamers[i].Sessions != answer.Streamers[j].Sessions {
			return answer.Streamers[i].Sessions > answer.Streamers[j].Sessions
		}
		return answer.Streamers[i].Key < answer.Streamers[j].Key
	})
	answer.TotalSessions = len(answer.Sessions)
	return answer
}

func (a *API) handleStreamerHistory(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/streamer-history/duplicates" {
		return a.handleHistoryDuplicates(w, r)
	}
	if r.URL.Path != "/api/streamer-history" {
		return false
	}
	if r.Method != http.MethodGet {
		httpapi.WriteError(w, 405, "Метод не поддерживается")
		return true
	}
	q := r.URL.Query()
	search, streamer := q.Get("q"), q.Get("streamer")
	if len(search) > 120 || len(streamer) > 128 {
		httpapi.WriteError(w, 400, "Слишком длинный поиск или имя стримера")
		return true
	}
	limit, err := boundedQueryInt(q.Get("limit"), 50, 1, 200)
	if err != nil {
		httpapi.WriteError(w, 400, "Неверный лимит истории")
		return true
	}
	offset, err := boundedQueryInt(q.Get("offset"), 0, 0, 1000000)
	if err != nil {
		httpapi.WriteError(w, 400, "Неверная страница истории")
		return true
	}
	days, err := boundedQueryInt(q.Get("days"), 0, 0, 3650)
	if err != nil || (days != 0 && days != 7 && days != 30 && days != 90 && days != 365) {
		httpapi.WriteError(w, 400, "Период: все, 7, 30, 90 или 365 дней")
		return true
	}
	source, match := q.Get("source"), q.Get("match")
	switch source {
	case "", "all", "captured", "vod", "mixed":
	default:
		httpapi.WriteError(w, 400, "Неверный фильтр источника")
		return true
	}
	switch match {
	case "", "all", "independent", "possible_overlap", "same_vod", "exact_file":
	default:
		httpapi.WriteError(w, 400, "Неверный тип совпадения")
		return true
	}
	data := a.store.read()
	fingerprints := a.historyDups.validFingerprints(data.Recordings)
	answer := buildStreamerHistoryWithOptions(data, historyOptions{Search: search, Streamer: streamer, Source: source, Match: match, Days: days, Fingerprints: fingerprints})
	answer.Offset, answer.Limit = offset, limit
	if offset >= answer.TotalSessions {
		answer.Sessions = []HistorySession{}
	} else {
		end := offset + limit
		if end > answer.TotalSessions {
			end = answer.TotalSessions
		}
		answer.Sessions = answer.Sessions[offset:end]
	}
	httpapi.WriteJSON(w, 200, answer)
	return true
}

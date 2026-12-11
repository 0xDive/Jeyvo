package chatemotes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Emote sources and CDNs are intentionally fixed. Jeyvo never accepts
// a user-provided image URL, preventing SSRF and keeping the web panel's
// restrictive same-origin Content-Security-Policy intact.
type Emote struct {
	Code     string `json:"code"`
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Scope    string `json:"scope"`
}
type Catalog struct {
	Emotes        []Emote           `json:"emotes"`
	Providers     map[string]bool   `json:"providers"`
	Note          string            `json:"note"`
	TwitchLogin   string            `json:"twitch_login,omitempty"`
	IDResolved    bool              `json:"twitch_id_resolved"`
	GlobalCounts  map[string]int    `json:"global_counts"`
	ChannelCounts map[string]int    `json:"channel_counts"`
	ChannelStatus map[string]string `json:"channel_status"`
	Snapshot      bool              `json:"snapshot,omitempty"`
}
type cachedChatEmotes struct {
	Value Catalog
	Until time.Time
}
type Service struct {
	mu       sync.Mutex
	data     map[string]cachedChatEmotes
	manual   map[string]time.Time
	client   *http.Client
	gqlURL   string
	clientID string
}

// NewService accepts the Twitch GQL endpoint and public client ID from the
// application's configuration. The provider implementation has no dependency
// on runtime state or globals from the app package.
func NewService(client *http.Client, gqlURL, clientID string) *Service {
	if client == nil {
		client = http.DefaultClient
	}
	return &Service{data: make(map[string]cachedChatEmotes), manual: make(map[string]time.Time), client: client, gqlURL: gqlURL, clientID: clientID}
}

var errEmoteNotFound = errors.New("emote set not found")
var twitchLoginPattern = regexp.MustCompile(`^[a-z0-9_]{2,40}$`)
var twitchNumericPattern = regexp.MustCompile(`^[0-9]{1,24}$`)
var emoteHexPattern = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)

// 7TV serves both its legacy 24-hex IDs and newer Crockford-base32 ULIDs.
var sevenTVULIDPattern = regexp.MustCompile(`(?i)^[0-9A-HJKMNP-TV-Z]{26}$`)
var emoteNumberPattern = regexp.MustCompile(`^[0-9]{1,16}$`)

func ValidEmote(provider, id string) bool {
	switch provider {
	case "7tv":
		return emoteHexPattern.MatchString(id) || sevenTVULIDPattern.MatchString(id)
	case "bttv":
		return emoteHexPattern.MatchString(id)
	case "ffz", "twitch":
		return emoteNumberPattern.MatchString(id)
	default:
		return false
	}
}
func ImageURL(provider, id string) (string, bool) {
	if !ValidEmote(provider, id) {
		return "", false
	}
	switch provider {
	case "7tv":
		return "https://cdn.7tv.app/emote/" + id + "/2x.webp", true
	case "bttv":
		return "https://cdn.betterttv.net/emote/" + id + "/2x", true
	case "ffz":
		return "https://cdn.frankerfacez.com/emoticon/" + id + "/2", true
	case "twitch":
		return "https://static-cdn.jtvnw.net/emoticons/v2/" + id + "/default/dark/2.0", true
	}
	return "", false
}
func (s *Service) fetchJSON(ctx context.Context, url string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := *s.client
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errEmoteNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return errors.New("HTTP not OK")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 3<<20)).Decode(dst)
}
func addEmote(dst *[]Emote, provider, code, id, scope string) {
	if !ValidEmote(provider, id) || code == "" || len(code) > 100 || !ValidCodeUTF8(code) {
		return
	}
	*dst = append(*dst, Emote{Code: code, ID: id, Provider: provider, Scope: scope})
}
func ValidCodeUTF8(code string) bool {
	if !utf8.ValidString(code) {
		return false
	}
	for _, r := range code {
		if r == '\x00' || r == '<' || r == '>' {
			return false
		}
	}
	return true
}
func ParseBTTV(src []byte, scope string, dst *[]Emote) error {
	var list []struct {
		ID   string `json:"id"`
		Code string `json:"code"`
	}
	if err := json.Unmarshal(src, &list); err != nil {
		return err
	}
	for _, item := range list {
		addEmote(dst, "bttv", item.Code, item.ID, scope)
	}
	return nil
}
func readBTTVChannel(src []byte, dst *[]Emote) error {
	var data struct {
		Channel []json.RawMessage `json:"channelEmotes"`
		Shared  []json.RawMessage `json:"sharedEmotes"`
	}
	if err := json.Unmarshal(src, &data); err != nil {
		return err
	}
	for _, raw := range append(data.Channel, data.Shared...) {
		var em struct {
			ID   string `json:"id"`
			Code string `json:"code"`
		}
		if json.Unmarshal(raw, &em) == nil {
			addEmote(dst, "bttv", em.Code, em.ID, "channel")
		}
	}
	return nil
}
func ParseSevenTV(src []byte, scope string, dst *[]Emote) error {
	var data struct {
		Emotes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Data struct {
				Name string `json:"name"`
			} `json:"data"`
		} `json:"emotes"`
		EmoteSet *struct {
			Emotes []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Data struct {
					Name string `json:"name"`
				} `json:"data"`
			} `json:"emotes"`
		} `json:"emote_set"`
	}
	if err := json.Unmarshal(src, &data); err != nil {
		return err
	}
	if data.Emotes == nil && data.EmoteSet == nil {
		return errors.New("invalid 7TV emote set")
	}
	for _, item := range data.Emotes {
		name := item.Name
		if name == "" {
			name = item.Data.Name
		}
		addEmote(dst, "7tv", name, item.ID, scope)
	}
	if data.EmoteSet != nil {
		for _, item := range data.EmoteSet.Emotes {
			name := item.Name
			if name == "" {
				name = item.Data.Name
			}
			addEmote(dst, "7tv", name, item.ID, scope)
		}
	}
	return nil
}
func readFFZSet(raw json.RawMessage, scope string, dst *[]Emote) {
	var value struct {
		Emotes []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"emoticons"`
	}
	if json.Unmarshal(raw, &value) != nil {
		return
	}
	for _, em := range value.Emotes {
		if em.ID > 0 {
			addEmote(dst, "ffz", em.Name, formatEmoteID(em.ID), scope)
		}
	}
}
func formatEmoteID(id int64) string { return strconv.FormatInt(id, 10) }

func ParseFFZGlobal(src []byte, dst *[]Emote) error {
	var data struct {
		DefaultSets []int                      `json:"default_sets"`
		Sets        map[string]json.RawMessage `json:"sets"`
	}
	if err := json.Unmarshal(src, &data); err != nil {
		return err
	}
	for _, id := range data.DefaultSets {
		readFFZSet(data.Sets[formatEmoteID(int64(id))], "global", dst)
	}
	return nil
}
func readFFZRoom(src []byte, dst *[]Emote) string {
	var data struct {
		Room struct {
			TwitchID json.Number `json:"twitch_id"`
		} `json:"room"`
		Sets map[string]json.RawMessage `json:"sets"`
	}
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.UseNumber()
	if dec.Decode(&data) != nil {
		return ""
	}
	for _, set := range data.Sets {
		readFFZSet(set, "channel", dst)
	}
	id := data.Room.TwitchID.String()
	if twitchNumericPattern.MatchString(id) {
		return id
	}
	return ""
}

// The user ID lookup is necessary for 7TV/BTTV channel-specific sets when the
// FFZ room does not exist. Public Twitch GQL is a fallback, not a dependency.
func (s *Service) publicTwitchID(ctx context.Context, login string) string {
	body, _ := json.Marshal(map[string]any{"query": `query JeyvoEmotes($login:String!) { user(login:$login) { id login } }`, "variables": map[string]string{"login": login}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.gqlURL, bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("Client-Id", s.clientID)
	req.Header.Set("Content-Type", "application/json")
	client := *s.client
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var out struct {
		Data struct {
			User *struct {
				ID    string `json:"id"`
				Login string `json:"login"`
			} `json:"user"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&out) == nil && out.Data.User != nil && strings.EqualFold(out.Data.User.Login, login) && twitchNumericPattern.MatchString(out.Data.User.ID) {
		return out.Data.User.ID
	}
	return ""
}

// Some streamers do not have an FFZ room, and Twitch's unauthenticated GQL
// can be unavailable. Resolve their numeric Twitch ID by login with a public
// Twitch lookup fallback. No OAuth token is ever sent to these services.
func (s *Service) publicIVRID(ctx context.Context, login string) string {
	if !twitchLoginPattern.MatchString(login) {
		return ""
	}
	var user struct {
		ID    string `json:"id"`
		Login string `json:"login"`
	}
	if err := s.fetchJSON(ctx, "https://api.ivr.fi/v2/twitch/user/"+url.PathEscape(login), &user); err != nil {
		return ""
	}
	if user.Login != "" && !strings.EqualFold(user.Login, login) {
		return ""
	}
	if twitchNumericPattern.MatchString(user.ID) {
		return user.ID
	}
	return ""
}

func (s *Service) ResolveTwitchID(ctx context.Context, login string) string {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	result := make(chan string, 2)
	go func() { result <- s.publicTwitchID(ctx, login) }()
	go func() { result <- s.publicIVRID(ctx, login) }()
	for i := 0; i < 2; i++ {
		select {
		case id := <-result:
			if twitchNumericPattern.MatchString(id) {
				return id
			}
		case <-ctx.Done():
			return ""
		}
	}
	return ""
}

// 7TV migrated its API to api.7tv.app. Keep the legacy origin as a fallback
// for installations where either endpoint is unreachable.
func (s *Service) fetchSevenTV(ctx context.Context, path string, dst *json.RawMessage) error {
	err := s.fetchJSON(ctx, "https://api.7tv.app/v3/"+path, dst)
	if err == nil {
		var probe []Emote
		if ParseSevenTV(*dst, "global", &probe) == nil {
			return nil
		}
	}
	return s.fetchJSON(ctx, "https://7tv.io/v3/"+path, dst)
}

// Manual refresh is rate-limited, so opening many tabs cannot overwhelm the
// providers or bypass the normal cache indefinitely.
func (s *Service) Refresh(login string) bool {
	login = strings.ToLower(strings.TrimSpace(login))
	if !twitchLoginPattern.MatchString(login) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.manual[login]) < 20*time.Second {
		return false
	}
	if len(s.manual) > 60 {
		s.manual = make(map[string]time.Time)
	}
	s.manual[login] = time.Now()
	delete(s.data, login)
	return true
}

func (s *Service) Catalog(ctx context.Context, login string) Catalog {
	login = strings.ToLower(strings.TrimSpace(login))
	if !twitchLoginPattern.MatchString(login) {
		login = ""
	}
	s.mu.Lock()
	if cached, ok := s.data[login]; ok && time.Now().Before(cached.Until) {
		s.mu.Unlock()
		return cached.Value
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 17*time.Second)
	defer cancel()
	type result struct {
		provider string
		emotes   []Emote
		id       string
		ok       bool
		missing  bool
		scope    string
	}
	fetch := func(provider, endpoint string, parser func([]byte, *[]Emote) (string, error), sevenTV bool) result {
		var raw json.RawMessage
		var err error
		if sevenTV {
			err = s.fetchSevenTV(ctx, endpoint, &raw)
		} else {
			err = s.fetchJSON(ctx, endpoint, &raw)
		}
		r := result{provider: provider, scope: "global"}
		if strings.Contains(endpoint, "/room/") || strings.Contains(endpoint, "users/twitch/") {
			r.scope = "channel"
		}
		if err != nil {
			// A missing channel emote set is different from a failed provider;
			// callers can distinguish this from a network timeout.
			r.missing = errors.Is(err, errEmoteNotFound)
			return r
		}
		r.id, err = parser(raw, &r.emotes)
		r.ok = err == nil
		return r
	}
	parseBTTVGlobal := func(raw []byte, dst *[]Emote) (string, error) { return "", ParseBTTV(raw, "global", dst) }
	parse7TVGlobal := func(raw []byte, dst *[]Emote) (string, error) { return "", ParseSevenTV(raw, "global", dst) }
	parseFFZGlobal := func(raw []byte, dst *[]Emote) (string, error) { return "", ParseFFZGlobal(raw, dst) }
	parseFFZChannel := func(raw []byte, dst *[]Emote) (string, error) {
		var source json.RawMessage
		if err := json.Unmarshal(raw, &source); err != nil {
			return "", err
		}
		return readFFZRoom(raw, dst), nil
	}
	catalog := Catalog{
		Emotes: []Emote{}, Providers: map[string]bool{},
		TwitchLogin: login, GlobalCounts: map[string]int{}, ChannelCounts: map[string]int{}, ChannelStatus: map[string]string{},
		Note: "Актуальные наборы смайликов Twitch-канала; исторические изменения доступны только для записей с сохранённым снимком.",
	}
	initial := make(chan result, 4)
	var wg sync.WaitGroup
	run := func(provider, url string, parser func([]byte, *[]Emote) (string, error), seven bool) {
		wg.Add(1)
		go func() { defer wg.Done(); initial <- fetch(provider, url, parser, seven) }()
	}
	run("bttv", "https://api.betterttv.net/3/cached/emotes/global", parseBTTVGlobal, false)
	run("7tv", "emote-sets/global", parse7TVGlobal, true)
	run("ffz", "https://api.frankerfacez.com/v1/set/global", parseFFZGlobal, false)
	if login != "" {
		run("ffz", "https://api.frankerfacez.com/v1/room/"+login, parseFFZChannel, false)
	}
	go func() { wg.Wait(); close(initial) }()
	twitchID := ""
	for r := range initial {
		if r.ok {
			catalog.Providers[r.provider] = true
			if r.scope == "global" {
				catalog.GlobalCounts[r.provider] += len(r.emotes)
			} else {
				catalog.ChannelCounts[r.provider] = len(r.emotes)
				if len(r.emotes) > 0 {
					catalog.ChannelStatus[r.provider] = "loaded"
				} else {
					catalog.ChannelStatus[r.provider] = "empty"
				}
			}
		} else if r.scope == "channel" {
			if r.missing {
				catalog.ChannelStatus[r.provider] = "none"
			} else {
				catalog.ChannelStatus[r.provider] = "unavailable"
			}
		}
		catalog.Emotes = append(catalog.Emotes, r.emotes...)
		if r.id != "" {
			twitchID = r.id
		}
	}
	if login != "" {
		if _, ok := catalog.ChannelStatus["ffz"]; !ok {
			catalog.ChannelStatus["ffz"] = "unavailable"
		}
	}
	if twitchID == "" && login != "" {
		twitchID = s.ResolveTwitchID(ctx, login)
	}
	catalog.IDResolved = twitchID != ""
	if twitchID != "" {
		channel := make(chan result, 2)
		var chWG sync.WaitGroup
		send := func(provider, url string, parser func([]byte, *[]Emote) (string, error), seven bool) {
			chWG.Add(1)
			go func() { defer chWG.Done(); channel <- fetch(provider, url, parser, seven) }()
		}
		send("bttv", "https://api.betterttv.net/3/cached/users/twitch/"+twitchID, func(raw []byte, dst *[]Emote) (string, error) { return "", readBTTVChannel(raw, dst) }, false)
		send("7tv", "users/twitch/"+twitchID, func(raw []byte, dst *[]Emote) (string, error) { return "", ParseSevenTV(raw, "channel", dst) }, true)
		go func() { chWG.Wait(); close(channel) }()
		for r := range channel {
			if r.ok {
				catalog.Providers[r.provider] = true
				catalog.ChannelCounts[r.provider] = len(r.emotes)
				if len(r.emotes) > 0 {
					catalog.ChannelStatus[r.provider] = "loaded"
				} else {
					catalog.ChannelStatus[r.provider] = "empty"
				}
				catalog.Emotes = append(catalog.Emotes, r.emotes...)
			} else if r.missing {
				catalog.ChannelStatus[r.provider] = "none"
			} else {
				catalog.ChannelStatus[r.provider] = "unavailable"
			}
		}
	} else if login != "" {
		catalog.ChannelStatus["7tv"] = "unresolved"
		catalog.ChannelStatus["bttv"] = "unresolved"
	}
	sort.SliceStable(catalog.Emotes, func(i, j int) bool {
		if catalog.Emotes[i].Scope != catalog.Emotes[j].Scope {
			return catalog.Emotes[i].Scope == "global"
		}
		if catalog.Emotes[i].Code != catalog.Emotes[j].Code {
			return catalog.Emotes[i].Code < catalog.Emotes[j].Code
		}
		order := map[string]int{"ffz": 0, "bttv": 1, "7tv": 2}
		return order[catalog.Emotes[i].Provider] < order[catalog.Emotes[j].Provider]
	})
	if len(catalog.Emotes) > 4500 {
		catalog.Emotes = catalog.Emotes[:4500]
	}
	ttl := 25 * time.Minute
	if login != "" && (catalog.ChannelStatus["7tv"] == "unavailable" || catalog.ChannelStatus["bttv"] == "unavailable" || catalog.ChannelStatus["7tv"] == "unresolved") {
		ttl = 90 * time.Second
	}
	if len(catalog.Emotes) == 0 {
		ttl = 90 * time.Second
	}
	s.mu.Lock()
	if len(s.data) > 40 {
		s.data = make(map[string]cachedChatEmotes)
	}
	s.data[login] = cachedChatEmotes{Value: catalog, Until: time.Now().Add(ttl)}
	s.mu.Unlock()
	return catalog
}

// ValidTwitchLogin and ValidTwitchID define the safe identity grammar shared
// by chat-emote and Twitch-badge lookups.
func ValidTwitchLogin(login string) bool { return twitchLoginPattern.MatchString(login) }
func ValidTwitchID(id string) bool       { return twitchNumericPattern.MatchString(id) }

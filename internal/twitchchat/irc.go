// Package twitchchat parses bounded Twitch IRC messages and presentation tags.
// It does not perform network requests or write data to disk.
package twitchchat

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xDive/jeyvo/internal/chatbadges"
)

type Message struct {
	ID        string    `json:"id,omitempty"`
	User      string    `json:"user"`
	Text      string    `json:"text"`
	Timestamp time.Time `json:"timestamp"`
	AtSeconds float64   `json:"at_seconds"`
	// Optional IRC presentation tags captured at message time. Archives from
	// older Jeyvo releases remain readable and simply lack these fields.
	Color  string  `json:"color,omitempty"`
	Badges []Badge `json:"badges,omitempty"`
	// Built-in Twitch emotes are stored as IDs and displayed locally via the
	// same restricted image proxy as 7TV, BTTV and FFZ. Old archives remain
	// readable because this field is optional.
	TwitchEmotes []NamedEmote `json:"twitch_emotes,omitempty"`
	// Twitch IRC reply metadata is optional and safe for legacy JSONL archives.
	ReplyToID   string `json:"reply_to_id,omitempty"`
	ReplyToUser string `json:"reply_to_user,omitempty"`
	ReplyToText string `json:"reply_to_text,omitempty"`
}

type Badge struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Preserve Twitch's original nickname color only when it is a strict hex
// triplet, never a CSS expression or arbitrary untrusted inline style.
func ValidNicknameColor(input string) string {
	if len(input) != 7 || input[0] != '#' {
		return ""
	}
	for _, ch := range input[1:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return ""
		}
	}
	return strings.ToUpper(input)
}

// Preserve all syntactically safe Twitch badge identifiers instead of dropping
// future / channel-specific badge sets. The viewer only loads artwork from an
// official server-validated Twitch badge catalog and image proxy; tag text is
// never treated as HTML or an asset URL.
func ParseBadges(input string) []Badge {
	if len(input) > 1024 {
		return nil
	}
	var badges []Badge
	seen := make(map[string]bool)
	for _, item := range strings.Split(input, ",") {
		name, version, ok := strings.Cut(item, "/")
		if !ok || seen[name] || !chatbadges.ValidNameVersion(name, version) {
			continue
		}
		seen[name] = true
		badges = append(badges, Badge{Name: name, Version: version})
		if len(badges) == 12 {
			break
		}
	}
	return badges
}

// The IRC wire format escapes spaces and semicolons in tag values. Decode
// bounded reply fragments without interpreting them as HTML or commands.
func UnescapeIRCTag(raw string, limit int) string {
	if len(raw) > limit*3 || limit <= 0 {
		return ""
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			out.WriteByte(raw[i])
			continue
		}
		i++
		switch raw[i] {
		case 's':
			out.WriteByte(' ')
		case ':':
			out.WriteByte(';')
		case 'r', 'n':
			out.WriteByte(' ')
		case '\\':
			out.WriteByte('\\')
		default:
			out.WriteByte(raw[i])
		}
	}
	value := strings.TrimSpace(out.String())
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit {
		return ""
	}
	return value
}

type NamedEmote struct {
	Code string `json:"code"`
	ID   string `json:"id"`
}

// ParsePrivmsg accepts only messages from the requested channel.
// Twitch IRC tags are stored as structured JSON, never executed as HTML.
func ParsePrivmsg(raw, slug string) (Message, bool) {
	var msg Message
	s := strings.TrimSpace(raw)
	tags := map[string]string{}
	if strings.HasPrefix(s, "@") {
		sp := strings.Index(s, " :")
		if sp < 0 {
			sp = strings.IndexByte(s, ' ')
		}
		if sp < 0 {
			return msg, false
		}
		for _, part := range strings.Split(s[1:sp], ";") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) == 2 {
				tags[kv[0]] = kv[1]
			}
		}
		s = strings.TrimSpace(s[sp+1:])
	}
	marker := " PRIVMSG #" + strings.ToLower(slug) + " :"
	idx := strings.Index(strings.ToLower(s), strings.ToLower(marker))
	if idx < 0 {
		return msg, false
	}
	if !strings.HasPrefix(s, ":") {
		return msg, false
	}
	sender := strings.TrimPrefix(strings.Fields(s)[0], ":")
	if p := strings.IndexByte(sender, '!'); p >= 0 {
		sender = sender[:p]
	}
	username := tags["display-name"]
	if username == "" {
		username = sender
	}
	content := s[idx+len(marker):]
	if username == "" || content == "" || utf8.RuneCountInString(content) > 3000 {
		return msg, false
	}
	when := time.Now().UTC()
	if stamp := tags["tmi-sent-ts"]; stamp != "" {
		var ms int64
		if _, err := fmt.Sscan(stamp, &ms); err == nil && ms > 100000000000 {
			when = time.UnixMilli(ms).UTC()
		}
	}
	msg = Message{ID: tags["id"], User: username, Text: content, Timestamp: when,
		Color: ValidNicknameColor(tags["color"]), Badges: ParseBadges(tags["badges"]),
		TwitchEmotes: ParseEmoteTag(tags["emotes"], content)}
	if reply := tags["reply-parent-msg-id"]; len(reply) > 0 && len(reply) <= 128 {
		msg.ReplyToID = reply
		msg.ReplyToUser = UnescapeIRCTag(tags["reply-parent-display-name"], 80)
		msg.ReplyToText = UnescapeIRCTag(tags["reply-parent-msg-body"], 240)
	}
	return msg, true
}

// Twitch emote tag offsets are UTF-16 positions. Resolve them while recording
// so replay rendering can use the canonical Twitch CDN ID without guessing.
func ParseEmoteTag(tag, message string) []NamedEmote {
	if tag == "" || len(tag) > 4096 {
		return nil
	}
	units := []uint16{}
	for _, r := range message {
		if r > 0xffff {
			units = append(units, 0xd800, 0xdc00)
		} else {
			units = append(units, uint16(r))
		}
	}
	seen := map[string]bool{}
	var out []NamedEmote
	for _, group := range strings.Split(tag, "/") {
		parts := strings.SplitN(group, ":", 2)
		if len(parts) != 2 || len(parts[0]) > 24 || parts[0] == "" {
			continue
		}
		for _, r := range parts[0] {
			if r < '0' || r > '9' {
				parts[0] = ""
				break
			}
		}
		if parts[0] == "" {
			continue
		}
		for _, span := range strings.Split(parts[1], ",") {
			pair := strings.SplitN(span, "-", 2)
			if len(pair) != 2 {
				continue
			}
			start, e1 := strconv.Atoi(pair[0])
			end, e2 := strconv.Atoi(pair[1])
			if e1 != nil || e2 != nil || start < 0 || end < start || end >= len(units) {
				continue
			}
			code := string(runesFromUTF16(units[start : end+1]))
			if code == "" || seen[code] {
				continue
			}
			seen[code] = true
			out = append(out, NamedEmote{Code: code, ID: parts[0]})
			break
		}
	}
	return out
}

func runesFromUTF16(units []uint16) []rune {
	out := make([]rune, 0, len(units))
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xd800 && u <= 0xdbff && i+1 < len(units) && units[i+1] >= 0xdc00 && units[i+1] <= 0xdfff {
			v := units[i+1]
			out = append(out, rune(0x10000+(uint32(u-0xd800)<<10)+uint32(v-0xdc00)))
			i++
		} else {
			out = append(out, rune(u))
		}
	}
	return out
}

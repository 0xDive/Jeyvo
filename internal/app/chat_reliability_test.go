package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/twitchchat"
)

type scriptedIRC struct {
	sent   []string
	frames []string
	done   func()
}

func (s *scriptedIRC) WriteText(line string) error {
	s.sent = append(s.sent, line)
	return nil
}
func (s *scriptedIRC) Close() error { return nil }
func (s *scriptedIRC) ReadWithIdleTimeout(ctx context.Context, _ time.Duration) ([]byte, error) {
	if len(s.frames) == 0 {
		s.done()
		return nil, ctx.Err()
	}
	frame := s.frames[0]
	s.frames = s.frames[1:]
	return []byte(frame), nil
}

func TestChatGuestArchivesWithoutEventSub(t *testing.T) {
	valid := &eventSubService{creds: eventSubToken{Access: "test-token", User: "Viewer"}}
	for _, tc := range []struct {
		name     string
		service  *eventSubService
		fallback bool
	}{
		{"no service", nil, false},
		{"expired", &eventSubService{creds: eventSubToken{Access: "old", User: "Viewer", ExpiresAt: time.Now().Add(-time.Hour)}}, false},
		{"revoked", &eventSubService{creds: eventSubToken{Access: "old", User: "Viewer", ReauthorizationRequired: true}}, false},
		{"healthy account still starts as guest", valid, false},
		{"explicit guest rejection", valid, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{eventsub: tc.service}
			if !tc.fallback && tc.service != valid {
				if _, ok := m.ircAccount(); ok {
					t.Fatal("unavailable account offered for fallback")
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			rec := Record{ID: "rec", StartedAt: time.UnixMilli(1700000000000), ChatFile: filepath.Join(t.TempDir(), "chat.jsonl")}
			ch := Channel{ID: "chan", URL: "https://www.twitch.tv/example", Profile: ChannelProfile{ChatEnabled: true}}
			const message = "@id=abc;tmi-sent-ts=1700000001250;display-name=Test;color=#AABBCC :test!u@host PRIVMSG #example :Login authentication failed\r\n"
			var connections []*scriptedIRC
			var active ChatArchiveStatus
			m.recordChatWithDial(ctx, rec, ch, func(context.Context) (ircSocket, error) {
				ws := &scriptedIRC{done: func() {
					active = m.chatArchiveSnapshot()[ch.ID]
					cancel()
				}}
				if len(connections) == 0 && tc.fallback {
					ws.frames = []string{":tmi.twitch.tv NOTICE * :Login authentication failed\r\n"}
				} else {
					ws.frames = []string{"PING :tmi.twitch.tv\r\n:tmi.twitch.tv 366 viewer #example :End of /NAMES list\r\n", message + message}
				}
				connections = append(connections, ws)
				return ws, nil
			})
			if len(connections) == 0 {
				t.Fatal("no attempt to join IRC")
			}
			guest := strings.Join(connections[0].sent, "")
			if !regexp.MustCompile("^CAP REQ :twitch.tv/tags twitch.tv/commands\\r\\nNICK justinfan[0-9]+\\r\\nJOIN #example\\r\\n").MatchString(guest) || strings.Contains(guest, "PASS") {
				t.Fatal("guest must request metadata, join without a password and never send OAuth")
			}
			mode := "guest"
			if tc.fallback {
				mode = "oauth"
				if len(connections) != 2 || !strings.Contains(strings.Join(connections[1].sent, ""), "PASS oauth:test-token\r\nNICK viewer\r\n") {
					t.Fatal("missing account fallback")
				}
			} else if len(connections) != 1 {
				t.Fatal("unexpected fallback")
			}
			if active.Mode != mode || active.State != "connected" || active.LastMessage.IsZero() {
				t.Fatalf("bad live state %+v", active)
			}
			if !strings.Contains(strings.Join(connections[len(connections)-1].sent, ""), "PONG :tmi.twitch.tv\r\n") {
				t.Fatal("missing PONG")
			}
			if m.chatArchiveSnapshot()[ch.ID].State != "stopped" {
				t.Fatal("chat still active after cancellation")
			}
			data, err := os.ReadFile(rec.ChatFile)
			if err != nil {
				t.Fatal(err)
			}
			var msg TwitchChatMessage
			if err := json.Unmarshal(data, &msg); err != nil || msg.ID != "abc" || msg.User != "Test" || msg.Color != "#AABBCC" || msg.AtSeconds != 1.25 {
				t.Fatalf("expected one timestamped message, got %s (%v)", data, err)
			}
		})
	}
}

func TestChatDisabledOrCanceledSkipsIRC(t *testing.T) {
	m := &Manager{}
	ctx, cancel := context.WithCancel(context.Background())
	ch := Channel{ID: "chan", URL: "https://www.twitch.tv/example"}
	rec := Record{ChatFile: filepath.Join(t.TempDir(), "chat.jsonl")}
	dial := func(context.Context) (ircSocket, error) { t.Fatal("unexpected connection"); return nil, nil }
	m.recordChatWithDial(ctx, rec, ch, dial)
	cancel()
	ch.Profile.ChatEnabled = true
	m.recordChatWithDial(ctx, rec, ch, dial)
	if _, err := os.Stat(rec.ChatFile); !os.IsNotExist(err) {
		t.Fatal("unexpected chat file")
	}
}

func TestTwitchIRCMessageBadgesColorsAndCompatibility(t *testing.T) {
	raw := "@id=a1;display-name=Viewer;color=#aBc123;badges=moderator/1,vip/1,subscriber/12,evil/1,moderator/2;emotes=25:0-4 :viewer!u@h PRIVMSG #stintik :Kappa hello"
	msg, ok := twitchchat.ParsePrivmsg(raw, "stintik")
	if !ok || msg.Color != "#ABC123" || len(msg.Badges) != 4 || msg.Badges[0].Name != "moderator" || msg.Badges[2].Version != "12" {
		t.Fatalf("Twitch metadata missing or invalid: %+v, %t", msg, ok)
	}
	if len(msg.TwitchEmotes) != 1 || msg.TwitchEmotes[0].ID != "25" {
		t.Fatalf("Twitch emote changed: %+v", msg.TwitchEmotes)
	}
	encoded, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var restored TwitchChatMessage
	if err = json.Unmarshal(encoded, &restored); err != nil || !reflect.DeepEqual(restored.Badges, msg.Badges) || restored.Color != msg.Color {
		t.Fatalf("JSON roundtrip: %+v err=%v", restored, err)
	}
	var legacy TwitchChatMessage
	if err = json.Unmarshal([]byte(`{"user":"Someone","text":"Pog","at_seconds":2}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.User != "Someone" || legacy.Color != "" || len(legacy.Badges) != 0 {
		t.Fatalf("old archive incompatible: %+v", legacy)
	}
	for _, invalid := range []string{"red", "#abc", "#GGGGGG", "#12345; color:red", "#12345678"} {
		if twitchchat.ValidNicknameColor(invalid) != "" {
			t.Fatalf("unsafe CSS color: %q", invalid)
		}
	}
	badges := twitchchat.ParseBadges("vip/<svg>,moderator/1,subscriber/9999,foo/9")
	if len(badges) != 3 || badges[0].Name != "moderator" || badges[2].Name != "foo" {
		t.Fatalf("unsafe badge accepted: %+v", badges)
	}
	if b := twitchchat.ParseBadges(strings.Repeat("a", 513)); len(b) != 0 {
		t.Fatal("unbounded Twitch tags accepted")
	}
}

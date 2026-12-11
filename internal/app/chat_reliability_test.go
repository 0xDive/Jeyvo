package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/0xDive/jeyvo/internal/twitchchat"
)

func TestChatOAuthTemporarilyMissingRecoversDuringCapture(t *testing.T) {
	ctx := context.Background()
	attempts := 0
	var waits []time.Duration
	warns := 0
	creds, ok := waitForChatCredentials(ctx,
		func(context.Context) (eventSubToken, error) {
			attempts++
			if attempts < 4 {
				return eventSubToken{}, errors.New("temporary Twitch issue")
			}
			return eventSubToken{Access: "new-access", User: "recorder"}, nil
		},
		func(_ context.Context, d time.Duration) bool {
			waits = append(waits, d)
			return true
		},
		func(err error, _ time.Duration) {
			if err == nil {
				t.Fatal("nil warning")
			}
			warns++
		},
	)
	if !ok || creds.Access != "new-access" || attempts != 4 {
		t.Fatalf("temporary error stopped chat capture: %+v %t after %d", creds, ok, attempts)
	}
	if !reflect.DeepEqual(waits, []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}) || warns != 1 {
		t.Fatalf("backoff=%v warning count=%d", waits, warns)
	}
	if chatRetryDelay(1000000) != time.Minute || chatRetryDelay(0) != 5*time.Second {
		t.Fatal("unbounded or invalid retry delay")
	}
}

func TestChatOAuthWaitIsCancellable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempts := 0
	_, ok := waitForChatCredentials(ctx,
		func(context.Context) (eventSubToken, error) {
			attempts++
			return eventSubToken{}, errors.New("not authorized")
		},
		func(context.Context, time.Duration) bool {
			cancel()
			return false
		},
		func(error, time.Duration) {},
	)
	if ok || attempts != 1 {
		t.Fatalf("recording cancellation ignored: ok=%v attempts=%d", ok, attempts)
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

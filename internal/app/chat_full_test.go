package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/0xDive/jeyvo/internal/twitchchat"
)

func TestTwitchAllBadgesAndReplyArchive(t *testing.T) {
	raw := "@id=child;display-name=Viewer;color=#aBcDEF;badges=moderator/1,animated-milestone/7,subscriber/36,bits/1000,channel-owner/1;reply-parent-msg-id=parent-id;reply-parent-display-name=Some\\sUser;reply-parent-msg-body=Hello\\sworld\\:\\stest " +
		":viewer!user@host PRIVMSG #stintik :I agree :)"
	msg, ok := twitchchat.ParsePrivmsg(raw, "stintik")
	if !ok {
		t.Fatal("message rejected")
	}
	if msg.Color != "#ABCDEF" || len(msg.Badges) != 5 || msg.Badges[1].Name != "animated-milestone" {
		t.Fatalf("badges lost: %#v", msg)
	}
	if msg.ReplyToID != "parent-id" || msg.ReplyToUser != "Some User" || msg.ReplyToText != "Hello world; test" {
		t.Fatalf("reply metadata lost: %#v", msg)
	}
	b, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var restored TwitchChatMessage
	if err := json.Unmarshal(b, &restored); err != nil || restored.ReplyToUser != "Some User" {
		t.Fatalf("roundtrip: %v %#v", err, restored)
	}
	for _, unsafe := range []string{"foo/<svg>", "<svg>/1", "foo/bar@evil", "foo/1;onclick=alert(1)"} {
		if got := twitchchat.ParseBadges(unsafe); len(got) != 0 {
			t.Fatalf("unsafe badge %q: %#v", unsafe, got)
		}
	}
	parts := make([]string, 20)
	for i := range parts {
		parts[i] = "badge_" + string(rune('a'+i)) + "/1"
	}
	if got := twitchchat.ParseBadges(strings.Join(parts, ",")); len(got) != 12 {
		t.Fatalf("badge count unbounded: %d", len(got))
	}
}

package twitchchat

import "testing"

func TestPrivmsgUsesRequestedChannelAndEscapesReplyTags(t *testing.T) {
	raw := `@display-name=Viewer;color=#ab12Cd;badges=moderator/1;reply-parent-msg-id=abc;reply-parent-display-name=Other;reply-parent-msg-body=Hello\sworld :viewer!viewer@localhost PRIVMSG #channel :Kappa`
	msg, ok := ParsePrivmsg(raw, "channel")
	if !ok || msg.User != "Viewer" || msg.Text != "Kappa" || msg.Color != "#AB12CD" || msg.ReplyToText != "Hello world" || len(msg.Badges) != 1 {
		t.Fatalf("incorrect IRC parsing: %+v, %v", msg, ok)
	}
	if _, ok := ParsePrivmsg(raw, "other"); ok {
		t.Fatal("cross-channel IRC message accepted")
	}
	if ValidNicknameColor("url(javascript:evil)") != "" {
		t.Fatal("unsafe chat color accepted")
	}
	if got := ParseBadges("vip/<svg>,moderator/1,moderator/2"); len(got) != 1 || got[0].Version != "1" {
		t.Fatalf("unsafe or duplicate badge accepted: %+v", got)
	}
}

func TestTwitchEmoteTagRejectsOutOfBoundsOffsets(t *testing.T) {
	if got := ParseEmoteTag("25:999-1000", "Hi"); len(got) != 0 {
		t.Fatalf("invalid Twitch emote offsets accepted: %+v", got)
	}
	if got := ParseEmoteTag("25:0-4", "Kappa"); len(got) != 1 || got[0].Code != "Kappa" {
		t.Fatalf("valid UTF-16 emote offsets rejected: %+v", got)
	}
}

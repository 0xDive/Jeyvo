package app

import (
	"testing"
	"time"
)

func TestPairingIsOneTimeAndExpires(t *testing.T) {
	a := &TwitchAuth{}
	code, err := a.NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) < 40 {
		t.Fatal("weak pairing code")
	}
	if !a.ConsumePairingCode(code) {
		t.Fatal("fresh code rejected")
	}
	if a.ConsumePairingCode(code) {
		t.Fatal("pairing code replayed")
	}
	code, err = a.NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.pairUntil = time.Now().Add(-time.Second)
	a.mu.Unlock()
	if a.ConsumePairingCode(code) {
		t.Fatal("expired pairing code accepted")
	}
}
func TestPairingBadCodeDoesNotLeak(t *testing.T) {
	a := &TwitchAuth{}
	code, err := a.NewPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	if a.ConsumePairingCode("not-the-code") {
		t.Fatal("bad pairing accepted")
	}
	if !a.ConsumePairingCode(code) {
		t.Fatal("legitimate pairing blocked")
	}
}

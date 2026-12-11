package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTelegramSecretIsNotStoredInPublicStateJSON(t *testing.T) {
	dir := t.TempDir()
	st, err := newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.patchSettings(map[string]json.RawMessage{"telegram_token": []byte(`"123456789:secret-examples"`)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-examples") {
		t.Fatal("telegram bot token leaked into state.json")
	}
	st, err = newStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.read().Settings.TelegramToken, "secret-examples") {
		t.Fatal("bot token lost after restart")
	}
}

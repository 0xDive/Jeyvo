package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

func newID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf[:])
}

var illegalName = regexp.MustCompile(`[<>:"/\\|?*]`)

func safeName(s string, max int) string {
	s = illegalName.ReplaceAllString(strings.TrimSpace(s), "_")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '_'
		}
		return r
	}, s)
	s = strings.Trim(s, " .")
	var runes []rune
	for _, r := range s {
		if len(runes) >= max {
			break
		}
		runes = append(runes, r)
	}
	s = strings.Trim(string(runes), " .")
	if s == "" {
		s = "stream"
	}
	prefix := strings.ToUpper(strings.Split(s, ".")[0])
	switch prefix {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		s = "_" + s
	}
	return s
}

func humanBytes(n int64) string {
	v := float64(n)
	i := 0
	for v >= 1024 && i < 4 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", v, []string{"Б", "КиБ", "МиБ", "ГиБ", "ТиБ"}[i])
}

func humanTime(t time.Duration) string {
	if t < 0 {
		t = 0
	}
	n := int64(t.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", n/3600, n/60%60, n%60)
}

func validateInputURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("нужна ссылка http:// или https://")
	}
	if len(raw) > 4096 {
		return errors.New("слишком длинная ссылка")
	}
	return nil
}

func platform(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "HLS"
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch host {
	case "twitch.tv", "m.twitch.tv":
		return "Twitch"
	case "kick.com":
		return "Kick"
	case "youtube.com", "m.youtube.com", "youtu.be":
		return "YouTube"
	default:
		return "HLS"
	}
}

func defaultDataDir() string {
	dir, err := userConfigDir()
	if err != nil {
		return "./jeyvo-data"
	}
	return filepath.Join(dir, "Jeyvo")
}

// A wrapper to keep OS-specific paths in one place.
func userConfigDir() (string, error) {
	// os.UserConfigDir is available in Go >= 1.13.
	return os.UserConfigDir()
}

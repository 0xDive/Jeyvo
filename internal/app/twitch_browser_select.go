package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// A Twitch login browser is opened with an isolated, disposable profile.
// Gecko uses W3C WebDriver BiDi; Chromium uses CDP. Neither needs Python.
type twitchLoginBrowser struct {
	Name       string
	Engine     string
	Executable string
}

func supportedTwitchBrowser(name string) bool {
	switch name {
	case "auto", "zen", "firefox", "chrome", "edge", "chromium":
		return true
	default:
		return false
	}
}

func loginBrowserCandidates(name string) []string {
	var list []string
	home := os.Getenv("HOME")
	switch runtime.GOOS {
	case "windows":
		local, pf, pf86 := os.Getenv("LOCALAPPDATA"), os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMFILES(X86)")
		switch name {
		case "zen":
			list = []string{filepath.Join(local, "Zen Browser", "zen.exe"), filepath.Join(local, "Programs", "Zen Browser", "zen.exe"), filepath.Join(pf, "Zen Browser", "zen.exe"), filepath.Join(pf86, "Zen Browser", "zen.exe"), "zen.exe"}
		case "firefox":
			list = []string{filepath.Join(pf, "Mozilla Firefox", "firefox.exe"), filepath.Join(pf86, "Mozilla Firefox", "firefox.exe"), "firefox.exe"}
		case "chrome":
			list = []string{filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"), filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"), filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"), "chrome.exe"}
		case "edge":
			list = []string{filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"), filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"), "msedge.exe"}
		case "chromium":
			list = []string{"chromium.exe"}
		}
	case "darwin":
		switch name {
		case "zen":
			list = []string{"/Applications/Zen Browser.app/Contents/MacOS/zen", "/Applications/Zen Browser.app/Contents/MacOS/Zen Browser", filepath.Join(home, "Applications/Zen Browser.app/Contents/MacOS/zen"), "zen"}
		case "firefox":
			list = []string{"/Applications/Firefox.app/Contents/MacOS/firefox", filepath.Join(home, "Applications/Firefox.app/Contents/MacOS/firefox"), "firefox"}
		case "chrome":
			list = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "google-chrome"}
		case "edge":
			list = []string{"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
		case "chromium":
			list = []string{"chromium"}
		}
	default:
		switch name {
		case "zen":
			list = []string{"zen", "zen-browser", filepath.Join(home, ".local", "bin", "zen"), "/opt/zen/zen"}
		case "firefox":
			list = []string{"firefox", "firefox-esr"}
		case "chrome":
			list = []string{"google-chrome", "google-chrome-stable"}
		case "edge":
			list = []string{"microsoft-edge", "microsoft-edge-stable"}
		case "chromium":
			list = []string{"chromium", "chromium-browser"}
		}
	}
	return list
}

func findTwitchLoginBrowser(requested string) (twitchLoginBrowser, error) {
	if requested == "" {
		requested = "auto"
	}
	if !supportedTwitchBrowser(requested) {
		return twitchLoginBrowser{}, errors.New("неподдерживаемый браузер для Twitch")
	}
	if requested == "auto" {
		// Preserve existing configurable browser overrides. The engine can be
		// supplied for nonstandard executable names (e.g. a local Zen build).
		custom := os.Getenv("JEYVO_LOGIN_BROWSER")
		if custom == "" {
			custom = os.Getenv("JEYVO_BROWSER")
		} // legacy override
		if custom != "" {
			p, err := exec.LookPath(custom)
			if err != nil {
				return twitchLoginBrowser{}, errors.New("не найден браузер из переменной JEYVO_LOGIN_BROWSER")
			}
			engine := "chromium"
			lower := strings.ToLower(filepath.Base(p))
			if strings.Contains(lower, "zen") || strings.Contains(lower, "firefox") {
				engine = "gecko"
			}
			e := os.Getenv("JEYVO_LOGIN_BROWSER_ENGINE")
			if e == "" {
				e = os.Getenv("JEYVO_BROWSER_ENGINE")
			}
			if e != "" {
				if e != "gecko" && e != "chromium" {
					return twitchLoginBrowser{}, errors.New("JEYVO_BROWSER_ENGINE: ожидалось gecko или chromium")
				}
				engine = e
			}
			return twitchLoginBrowser{Name: "custom", Engine: engine, Executable: p}, nil
		}
		// Zen is checked first as requested. No access to its everyday profile.
		for _, name := range []string{"zen", "firefox", "chrome", "edge", "chromium"} {
			if found, err := findTwitchLoginBrowser(name); err == nil {
				return found, nil
			}
		}
		return twitchLoginBrowser{}, errors.New("не найден Zen, Firefox, Chrome, Edge или Chromium")
	}
	engine := "chromium"
	if requested == "zen" || requested == "firefox" {
		engine = "gecko"
	}
	for _, candidate := range loginBrowserCandidates(requested) {
		if candidate == "" {
			continue
		}
		if p, err := exec.LookPath(candidate); err == nil {
			return twitchLoginBrowser{Name: requested, Engine: engine, Executable: p}, nil
		}
	}
	return twitchLoginBrowser{}, errors.New("браузер " + requested + " не найден; выберите другой в настройках Twitch")
}

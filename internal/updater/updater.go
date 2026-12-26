// Package updater checks trusted Jeyvo GitHub Releases, selects the matching
// platform and FFmpeg edition, and stages packages only after SHA-256 validation.
// It never executes downloaded code in the HTTP request that fetched it.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
)

const (
	repository = "0xDive/jeyvo"
	latestAPI  = "https://api.github.com/repos/" + repository + "/releases/latest"
	maxAsset   = int64(2 * 1024 * 1024 * 1024)
)

var semver = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)$`)
var checksumLine = regexp.MustCompile(`(?m)^([0-9a-f]{64})  (Jeyvo-[A-Za-z0-9_.-]+)$`)

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}
type release struct {
	Tag        string  `json:"tag_name"`
	URL        string  `json:"html_url"`
	Body       string  `json:"body"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Assets     []Asset `json:"assets"`
}

// Status has no filesystem paths or attacker-controlled HTML. Its ReleaseURL
// is validated against the pinned official repository before it is exposed.
type Status struct {
	Changes       string    `json:"changes,omitempty"`
	Current       string    `json:"current"`
	Latest        string    `json:"latest,omitempty"`
	Edition       string    `json:"edition"`
	Platform      string    `json:"platform"`
	InstallMethod string    `json:"install_method"`
	State         string    `json:"state"`
	Asset         string    `json:"asset,omitempty"`
	ReleaseURL    string    `json:"release_url,omitempty"`
	Downloaded    int64     `json:"downloaded"`
	Total         int64     `json:"total"`
	CheckedAt     time.Time `json:"checked_at,omitempty"`
	Error         string    `json:"error,omitempty"`
	AutoCheck     bool      `json:"auto_check"`
	AutoDownload  bool      `json:"auto_download"`
}

type Service struct {
	mu      sync.Mutex
	state   Status
	client  *http.Client
	apiURL  string
	dataDir string
	asset   Asset
	hash    string
	staged  string
	busy    bool
}

func ParseVersion(value string) ([3]uint64, bool) {
	match := semver.FindStringSubmatch(value)
	var numbers [3]uint64
	if match == nil {
		return numbers, false
	}
	for i := range numbers {
		n, err := strconv.ParseUint(match[i+1], 10, 64)
		if err != nil {
			return numbers, false
		}
		numbers[i] = n
	}
	return numbers, true
}
func Newer(candidate, current string) bool {
	next, ok1 := ParseVersion(candidate)
	old, ok2 := ParseVersion(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if next[i] != old[i] {
			return next[i] > old[i]
		}
	}
	return false
}

func trustedHost(host string) bool {
	switch strings.ToLower(host) {
	case "github.com", "api.github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	}
	return false
}
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !trustedHost(u.Hostname()) {
		return errors.New("отклонён недоверенный адрес загрузки")
	}
	return nil
}
func secureClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 6 {
			return errors.New("слишком много перенаправлений")
		}
		return checkURL(req.URL.String())
	}}
}
func DetectEdition() string {
	path, err := os.Executable()
	if err != nil {
		return "system"
	}
	base := filepath.Dir(path)
	if contents, err := os.ReadFile(filepath.Join(base, "EDITION.txt")); err == nil {
		if edition := strings.TrimSpace(string(contents)); edition == "system" || edition == "bundled" {
			return edition
		}
	}
	tool := "ffmpeg"
	probe := "ffprobe"
	if runtime.GOOS == "windows" {
		tool += ".exe"
		probe += ".exe"
	}
	if _, e := os.Stat(filepath.Join(base, tool)); e == nil {
		if _, e := os.Stat(filepath.Join(base, probe)); e == nil {
			return "bundled"
		}
	}
	return "system"
}

func DetectMethod() string {
	path, err := os.Executable()
	if err != nil {
		return "manual"
	}
	clean, _ := filepath.Abs(path)
	switch runtime.GOOS {
	case "windows":
		installed := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Jeyvo", "Jeyvo.exe")
		if strings.EqualFold(clean, installed) {
			return "windows-installer"
		}
	case "linux":
		if os.Getenv("APPIMAGE") != "" {
			return "appimage"
		}
		home, _ := os.UserHomeDir()
		if clean == filepath.Join(home, ".local", "share", "jeyvo", "app", "jeyvo") {
			return "systemd"
		}
	case "darwin":
		if strings.HasPrefix(clean, "/Applications/Jeyvo.app/Contents/") {
			return "macos-installer"
		}
	}
	return "manual"
}

func PackageName(version, edition, method, goos, arch string) string {
	if edition != "system" && edition != "bundled" {
		return ""
	}
	prefix := "Jeyvo-" + version + "-"
	switch goos {
	case "windows":
		if arch != "amd64" {
			return ""
		}
		if method == "windows-installer" {
			return prefix + "windows-amd64-" + edition + "-Setup.exe"
		}
		return prefix + "windows-amd64-" + edition + ".zip"
	case "linux":
		if arch != "amd64" && arch != "arm64" {
			return ""
		}
		if method == "appimage" {
			return prefix + "linux-" + arch + "-" + edition + ".AppImage"
		}
		return prefix + "linux-" + arch + "-" + edition + ".zip"
	case "darwin":
		if method == "macos-installer" {
			return prefix + "macos-universal-" + edition + "-Setup.pkg"
		}
		return prefix + "macos-universal-" + edition + ".zip"
	}
	return ""
}

type preferences struct {
	AutoDownload bool `json:"auto_download"`
}

func (s *Service) SetAutoDownload(enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return errors.New("дождитесь завершения текущей операции обновления")
	}
	raw, err := json.Marshal(preferences{AutoDownload: enabled})
	if err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(s.dataDir, "updates", "preferences.json"), raw, 0600); err != nil {
		return err
	}
	s.state.AutoDownload = enabled
	return nil
}

func New(dataDir, version string) *Service {
	method := DetectMethod()
	state := Status{Current: version, Edition: DetectEdition(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		InstallMethod: method, State: "idle", AutoCheck: true}
	if raw, err := os.ReadFile(filepath.Join(dataDir, "updates", "preferences.json")); err == nil {
		var prefs preferences
		if json.Unmarshal(raw, &prefs) == nil {
			state.AutoDownload = prefs.AutoDownload
		}
	}
	return &Service{state: state, dataDir: dataDir, client: secureClient(), apiURL: latestAPI}
}
func (s *Service) Snapshot() Status { s.mu.Lock(); defer s.mu.Unlock(); return s.state }

func (s *Service) start(state string) error {
	if s.busy {
		return errors.New("операция обновления уже выполняется")
	}
	s.busy = true
	s.state.Error = ""
	s.state.State = state
	return nil
}
func (s *Service) done(err error, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	if err != nil {
		s.state.State = "error"
		s.state.Error = err.Error()
	} else {
		s.state.State = state
	}
}

func readChecksums(body string) map[string]string {
	marker := "<summary>SHA-256 checksums</summary>"
	start := strings.Index(body, marker)
	if start < 0 || strings.Count(body, marker) != 1 {
		return nil
	}
	tail := body[start+len(marker):]
	end := strings.Index(tail, "</details>")
	if end < 0 {
		return nil
	}
	sums := make(map[string]string)
	for _, match := range checksumLine.FindAllStringSubmatch(tail[:end], -1) {
		if _, exists := sums[match[2]]; exists {
			return nil
		}
		sums[match[2]] = match[1]
	}
	return sums
}

func officialURL(raw, suffix string) bool {
	const prefix = "https://github.com/"
	return len(raw) == len(prefix)+len(repository)+len(suffix) && strings.HasPrefix(raw, prefix) && strings.EqualFold(raw[len(prefix):len(prefix)+len(repository)], repository) && strings.HasSuffix(raw, suffix)
}

func releaseChanges(body string) string {
	_, tail, ok := strings.Cut(body, "## What's Changed")
	if !ok {
		return ""
	}
	notes, _, _ := strings.Cut(tail, "## SHA-256")
	runes := []rune(strings.TrimSpace(notes))
	return string(runes[:min(3000, len(runes))])
}

func chooseAsset(r release, current, edition, method, goos, arch string) (Asset, string, error) {
	if r.Draft || r.Prerelease || !Newer(r.Tag, current) {
		return Asset{}, "", errors.New("подходящая новая стабильная версия отсутствует")
	}
	if !officialURL(r.URL, "/releases/tag/"+r.Tag) {
		return Asset{}, "", errors.New("неверный URL релиза")
	}
	expected := PackageName(strings.TrimPrefix(r.Tag, "v"), edition, method, goos, arch)
	if expected == "" {
		return Asset{}, "", errors.New("платформа не поддерживается")
	}
	checksums := readChecksums(r.Body)
	digest, ok := checksums[expected]
	if !ok {
		return Asset{}, "", errors.New("в релизе нет SHA-256 для нужного пакета")
	}
	matches := 0
	var selected Asset
	for _, a := range r.Assets {
		if a.Name == expected {
			matches++
			selected = a
		}
	}
	if matches != 1 || selected.Size < 128 || selected.Size > maxAsset {
		return Asset{}, "", errors.New("требуемый пакет отсутствует или имеет недопустимый размер")
	}
	canonical := "/releases/download/" + r.Tag + "/" + expected
	if !officialURL(selected.URL, canonical) || checkURL(selected.URL) != nil {
		return Asset{}, "", errors.New("недоверенный адрес пакета")
	}
	if selected.Digest != "" && selected.Digest != "sha256:"+digest {
		return Asset{}, "", errors.New("GitHub SHA-256 не совпадает с описанием релиза")
	}
	return selected, digest, nil
}

func (s *Service) Check(ctx context.Context) (err error) {
	s.mu.Lock()
	if e := s.start("checking"); e != nil {
		s.mu.Unlock()
		return e
	}
	s.mu.Unlock()
	final := "idle"
	defer func() { s.done(err, final) }()
	request, e := http.NewRequestWithContext(ctx, http.MethodGet, s.apiURL, nil)
	if e != nil {
		return e
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "Jeyvo-updater")
	response, e := s.client.Do(request)
	if e != nil {
		return fmt.Errorf("GitHub недоступен: %w", e)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fmt.Errorf("GitHub Releases: HTTP %d", response.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(response.Body, 2*1024*1024+1))
	if e != nil {
		return e
	}
	if len(body) > 2*1024*1024 {
		return errors.New("ответ GitHub слишком большой")
	}
	var r release
	if e = json.Unmarshal(body, &r); e != nil {
		return errors.New("неверный формат данных GitHub")
	}
	s.mu.Lock()
	current, edition, method, platform := s.state.Current, s.state.Edition, s.state.InstallMethod, s.state.Platform
	s.mu.Unlock()
	asset, hash, e := chooseAsset(r, current, edition, method, strings.Split(platform, "/")[0], strings.Split(platform, "/")[1])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.CheckedAt = time.Now().UTC()
	s.state.Changes = ""
	if e != nil {
		if !Newer(r.Tag, current) && ParseTagValid(r.Tag) && !r.Draft && !r.Prerelease && officialURL(r.URL, "/releases/tag/"+r.Tag) {
			// An up-to-date or ahead-of-release build is normal, not an error.
			s.asset, s.hash, s.staged = Asset{}, "", ""
			s.state.Latest, s.state.Asset, s.state.ReleaseURL = strings.TrimPrefix(r.Tag, "v"), "", r.URL
			s.state.Downloaded, s.state.Total = 0, 0
			final = "current"
			return nil
		}
		return e
	}
	if s.asset.Name != asset.Name || s.hash != hash {
		s.staged = ""
	}
	s.state.Changes = releaseChanges(r.Body)
	s.asset, s.hash = asset, hash
	s.state.Latest = strings.TrimPrefix(r.Tag, "v")
	s.state.Asset, s.state.ReleaseURL, s.state.Total = asset.Name, r.URL, asset.Size
	if s.staged != "" {
		final = "ready"
	} else {
		final = "available"
		s.state.Downloaded = 0
	}
	return nil
}
func ParseTagValid(tag string) bool { _, ok := ParseVersion(tag); return ok }

func (s *Service) Download(ctx context.Context) (err error) {
	s.mu.Lock()
	if s.asset.Name == "" {
		s.mu.Unlock()
		return errors.New("сначала проверьте наличие обновлений")
	}
	if e := s.start("downloading"); e != nil {
		s.mu.Unlock()
		return e
	}
	asset, digest := s.asset, s.hash
	s.state.Downloaded = 0
	s.mu.Unlock()
	defer func() { s.done(err, "ready") }()
	folder := filepath.Join(s.dataDir, "updates", "v"+s.Snapshot().Latest)
	if e := os.MkdirAll(folder, 0700); e != nil {
		return e
	}
	if e := os.Chmod(folder, 0700); e != nil {
		return e
	}
	destination := filepath.Join(folder, asset.Name)
	if st, e := os.Lstat(destination); e == nil && st.Mode().IsRegular() && st.Size() == asset.Size {
		if hash, e := fileHash(destination); e == nil && hash == digest {
			s.mu.Lock()
			s.staged = destination
			s.state.Downloaded = asset.Size
			s.mu.Unlock()
			return nil
		}
	}
	temp, e := os.CreateTemp(folder, ".package-*")
	if e != nil {
		return e
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if e = temp.Chmod(0600); e != nil {
		return e
	}
	request, e := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if e != nil {
		return e
	}
	request.Header.Set("User-Agent", "Jeyvo-updater")
	response, e := s.client.Do(request)
	if e != nil {
		return e
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fmt.Errorf("загрузка пакета: HTTP %d", response.StatusCode)
	}
	h := sha256.New()
	buf := make([]byte, 128*1024)
	var size int64
	for {
		n, readErr := response.Body.Read(buf)
		if n > 0 {
			size += int64(n)
			if size > asset.Size || size > maxAsset {
				return errors.New("размер скачанного пакета превышает ожидаемый")
			}
			if _, e = temp.Write(buf[:n]); e != nil {
				return e
			}
			h.Write(buf[:n])
			s.mu.Lock()
			s.state.Downloaded = size
			s.mu.Unlock()
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if size != asset.Size || hex.EncodeToString(h.Sum(nil)) != digest {
		return errors.New("контрольная сумма SHA-256 скачанного файла не совпадает")
	}
	if e = temp.Sync(); e != nil {
		return e
	}
	if e = temp.Close(); e != nil {
		return e
	}
	if runtime.GOOS == "windows" {
		if e = os.Remove(destination); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	if e = os.Rename(temp.Name(), destination); e != nil {
		return e
	}
	s.mu.Lock()
	s.staged = destination
	s.mu.Unlock()
	return nil
}

func fileHash(filename string) (string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func (s *Service) VerifiedPackage() (path, method, digest string, err error) {
	return s.VerifiedPackageFor("")
}

// VerifiedPackageFor binds a delayed install to the release the user approved.
func (s *Service) VerifiedPackageFor(expected string) (path, method, digest string, err error) {
	s.mu.Lock()
	if expected != "" && expected != s.state.Latest+"|"+s.state.Asset {
		s.mu.Unlock()
		return "", "", "", errors.New("пакет обновления изменился, подтвердите установку заново")
	}
	if s.busy {
		s.mu.Unlock()
		return "", "", "", errors.New("обновление ещё выполняется")
	}
	path, method, digest = s.staged, s.state.InstallMethod, s.hash
	if s.state.State != "ready" || path == "" {
		s.mu.Unlock()
		return "", "", "", errors.New("обновление не загружено")
	}
	s.mu.Unlock()
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() {
		return "", "", "", errors.New("не найден проверенный пакет")
	}
	hash, e := fileHash(path)
	if e != nil || hash != digest {
		return "", "", "", errors.New("пакет изменён после загрузки; повторите скачивание")
	}
	return path, method, digest, nil
}

// AutoCheck only performs network metadata lookup. Upgrades are never
// silently installed over a live capture or FFmpeg operation.
func (s *Service) AutoCheck(ctx context.Context) {
	if !ParseTagValid(s.Snapshot().Current) {
		return
	}
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			check, cancel := context.WithTimeout(ctx, 25*time.Second)
			if s.Check(check) == nil {
				snapshot := s.Snapshot()
				if snapshot.State == "available" && snapshot.AutoDownload {
					download, end := context.WithTimeout(ctx, 35*time.Minute)
					_ = s.Download(download)
					end()
				}
			}
			cancel()
			timer.Reset(8 * time.Hour)
		}
	}
}

// SetState is only used once the trusted native installer has been launched.
func (s *Service) SetState(state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.State = state
	s.state.Error = ""
}

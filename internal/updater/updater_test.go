package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func respond(status int, content []byte) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(content)), Header: make(http.Header)}
}

func TestVersionComparison(t *testing.T) {
	for _, tc := range []struct {
		latest, current string
		newer           bool
	}{
		{"v5.0.0", "4.99.99", true}, {"v4.65.1", "4.65.0", true},
		{"v4.65.0", "4.65.0", false}, {"v4.64.9", "4.65.0", false},
		{"v4.65.0-rc1", "4.64.9", false}, {"v1.0.0", "dev", false},
		{"vX.Y.Z", "1.0.0", false}, {"v999999999999999999999999999999999", "1.0.0", false},
	} {
		if got := Newer(tc.latest, tc.current); got != tc.newer {
			t.Errorf("Newer(%q,%q) = %v", tc.latest, tc.current, got)
		}
	}
}
func TestPackageSelection(t *testing.T) {
	for _, tc := range []struct{ goos, arch, method, expected string }{
		{"windows", "amd64", "windows-installer", "windows-amd64-bundled-Setup.exe"},
		{"windows", "amd64", "manual", "windows-amd64-bundled.zip"},
		{"linux", "amd64", "appimage", "linux-amd64-bundled.AppImage"},
		{"linux", "arm64", "systemd", "linux-arm64-bundled.zip"},
		{"darwin", "arm64", "macos-installer", "macos-universal-bundled-Setup.pkg"},
		{"darwin", "amd64", "manual", "macos-universal-bundled.zip"},
	} {
		got := PackageName("4.65.0", "bundled", tc.method, tc.goos, tc.arch)
		if got != "Jeyvo-4.65.0-"+tc.expected {
			t.Errorf("got %s for %+v", got, tc)
		}
	}
	if got := PackageName("4.65.0", "evil", "appimage", "linux", "amd64"); got != "" {
		t.Error(got)
	}
	if got := PackageName("4.65.0", "system", "windows-installer", "windows", "arm64"); got != "" {
		t.Error(got)
	}
}
func makeRelease(version, method, osName, arch, edition string, content []byte) (release, string) {
	name := PackageName(version, edition, method, osName, arch)
	checksum := sha256.Sum256(content)
	digest := hex.EncodeToString(checksum[:])
	tag := "v" + version
	return release{
		Tag: tag, URL: "https://github.com/" + repository + "/releases/tag/" + tag,
		Body:   "## SHA-256\n<details>\n<summary>SHA-256 checksums</summary>\n\n```text\n" + digest + "  " + name + "\n```\n\n</details>\n",
		Assets: []Asset{{Name: name, URL: "https://github.com/" + repository + "/releases/download/" + tag + "/" + name, Size: int64(len(content)), Digest: "sha256:" + digest}},
	}, digest
}
func TestReleaseRequiresTrustedAssetsAndHashes(t *testing.T) {
	contents := bytes.Repeat([]byte("Jeyvo"), 100)
	original, digest := makeRelease("5.1.0", "appimage", "linux", "arm64", "system", contents)
	asset, got, err := chooseAsset(original, "5.0.0", "system", "appimage", "linux", "arm64")
	if err != nil || got != digest || !strings.HasSuffix(asset.Name, "-system.AppImage") {
		t.Fatalf("%+v %v", asset, err)
	}
	for _, mutate := range []struct {
		name   string
		change func(*release)
	}{
		{"wrong asset domain", func(r *release) { r.Assets[0].URL = "https://evil.example/download" }},
		{"missing published hash", func(r *release) { r.Body = "missing SHA-256 block" }},
		{"mismatching GitHub digest", func(r *release) { r.Assets[0].Digest = "sha256:" + strings.Repeat("f", 64) }},
		{"different edition", func(r *release) { r.Assets[0].Name = strings.Replace(r.Assets[0].Name, "-system.", "-bundled.", 1) }},
		{"duplicate asset", func(r *release) { r.Assets = append(r.Assets, r.Assets[0]) }},
		{"prerelease", func(r *release) { r.Prerelease = true }},
		{"invalid source release", func(r *release) { r.URL = "https://example.org/release" }},
	} {
		t.Run(mutate.name, func(t *testing.T) {
			r := original
			r.Assets = append([]Asset(nil), r.Assets...)
			mutate.change(&r)
			if _, _, e := chooseAsset(r, "5.0.0", "system", "appimage", "linux", "arm64"); e == nil {
				t.Fatal("accepted invalid release")
			}
		})
	}
}
func TestDownloadIsHashedAndNeverExecutesPackage(t *testing.T) {
	data := bytes.Repeat([]byte("official release payload"), 80)
	rel, _ := makeRelease("2.0.0", "appimage", "linux", "amd64", "bundled", data)
	response, _ := json.Marshal(rel)
	bad := false
	service := &Service{state: Status{Current: "1.0.0", Edition: "bundled", InstallMethod: "appimage", Platform: "linux/amd64", State: "idle"}, dataDir: t.TempDir(), apiURL: latestAPI}
	service.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == latestAPI {
			return respond(200, response), nil
		}
		if r.URL.String() == rel.Assets[0].URL {
			if bad {
				return respond(200, append([]byte("evil"), data[4:]...)), nil
			}
			return respond(200, data), nil
		}
		t.Errorf("unexpected network URL: %s", r.URL)
		return respond(404, nil), nil
	})}
	if err := service.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := service.Snapshot(); st.State != "available" || st.Latest != "2.0.0" {
		t.Fatalf("%+v", st)
	}
	if err := service.Download(context.Background()); err != nil {
		t.Fatal(err)
	}
	staged, method, _, err := service.VerifiedPackage()
	if err != nil || method != "appimage" {
		t.Fatalf("%s %v", method, err)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatal(err)
	}
	if snap := service.Snapshot(); snap.State != "ready" || snap.Downloaded != int64(len(data)) {
		t.Fatalf("unexpected downloaded state: %+v", snap)
	}
	// Reopening a local staged package never trusts the filename alone.
	if err := os.WriteFile(staged, bytes.Repeat([]byte("h"), len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := service.VerifiedPackage(); err == nil {
		t.Fatal("staged tampering accepted")
	}
	bad = true
	if err := service.Download(context.Background()); err == nil {
		t.Fatal("mismatching sha256 was accepted")
	}
	if service.Snapshot().State != "error" {
		t.Error("error state missing")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(staged), ".package-*")); err == nil {
		t.Error("temporary download left behind")
	}
}
func TestMetadataRejectsOldAndMalformedVersions(t *testing.T) {
	r, _ := makeRelease("1.0.0", "manual", runtime.GOOS, runtime.GOARCH, "system", bytes.Repeat([]byte("a"), 256))
	if _, _, err := chooseAsset(r, "1.0.0", "system", "manual", runtime.GOOS, runtime.GOARCH); err == nil {
		t.Fatal("current release wrongly available")
	}
	r.Tag = "../../etc/passwd"
	if _, _, err := chooseAsset(r, "0.1.0", "system", "manual", runtime.GOOS, runtime.GOARCH); err == nil {
		t.Fatal("bad tag accepted")
	}
}

func TestAutoDownloadPreferencesPersistAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	s := New(dir, "1.0.0")
	if s.Snapshot().AutoDownload {
		t.Fatal("auto-download must start off")
	}
	if err := s.SetAutoDownload(true); err != nil {
		t.Fatal(err)
	}
	if !New(dir, "1.0.0").Snapshot().AutoDownload {
		t.Fatal("didn't restore auto-download preference")
	}
	if err := s.SetAutoDownload(false); err != nil {
		t.Fatal(err)
	}
	if New(dir, "1.0.0").Snapshot().AutoDownload {
		t.Fatal("didn't persist disabled setting")
	}
	info, err := os.Stat(filepath.Join(dir, "updates", "preferences.json"))
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("unsafe settings permissions: %v %v", info, err)
	}
}

func TestOfficialRepositoryCaseAndNotes(t *testing.T) {
	r, _ := makeRelease("5.1.0", "appimage", "linux", "arm64", "system", bytes.Repeat([]byte("Jeyvo"), 100))
	r.URL = strings.Replace(r.URL, repository, "0xDive/Jeyvo", 1)
	r.Assets[0].URL = strings.Replace(r.Assets[0].URL, repository, "0xDive/Jeyvo", 1)
	if _, _, err := chooseAsset(r, "5.0.0", "system", "appimage", "linux", "arm64"); err != nil {
		t.Fatal(err)
	}
	r.URL = strings.Replace(r.URL, "/tag/", "/TAG/", 1)
	if _, _, err := chooseAsset(r, "5.0.0", "system", "appimage", "linux", "arm64"); err == nil {
		t.Fatal("accepted wrong release path")
	}
	if got := releaseChanges("## What's Changed\nИсправления\n" + r.Body); got != "Исправления" {
		t.Fatal(got)
	}
}

func TestDelayedUpdateRequiresApprovedPackage(t *testing.T) {
	s := &Service{state: Status{State: "ready", Latest: "1.3.1", Asset: "new.exe"}}
	if _, _, _, err := s.VerifiedPackageFor("1.3.0|old.exe"); err == nil || !strings.Contains(err.Error(), "изменился") {
		t.Fatalf("unexpected result: %v", err)
	}
}

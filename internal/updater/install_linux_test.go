//go:build linux

package updater

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeServiceArchive(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	p := filepath.Join(root, "release.zip")
	f, e := os.Create(p)
	if e != nil {
		t.Fatal(e)
	}
	zipFile := zip.NewWriter(f)
	var sums strings.Builder
	for n, v := range files {
		w, e := zipFile.Create(n)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(v)); e != nil {
			t.Fatal(e)
		}
		sum := sha256.Sum256([]byte(v))
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), n)
	}
	w, _ := zipFile.Create("SHA256SUMS")
	w.Write([]byte(sums.String()))
	if e := zipFile.Close(); e != nil {
		t.Fatal(e)
	}
	if e := f.Close(); e != nil {
		t.Fatal(e)
	}
	return p
}
func sampleServiceFiles(edition string) map[string]string {
	files := map[string]string{"jeyvo": "fake executable", "EDITION.txt": edition + "\n", "install.sh": "#!/bin/sh\nexit 0\n", "jeyvo.service": "unit"}
	if edition == "bundled" {
		files["ffmpeg"] = "fake ffmpeg"
		files["ffprobe"] = "fake ffprobe"
	}
	return files
}
func TestSystemdZipIsVerifiedBeforeExecutingInstaller(t *testing.T) {
	packagePath := makeServiceArchive(t, sampleServiceFiles("bundled"))
	root, err := unpackServiceUpdate(packagePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if b, err := os.ReadFile(filepath.Join(root, "EDITION.txt")); err != nil || string(b) != "bundled\n" {
		t.Fatalf("edition: %q %v", b, err)
	}
	for _, m := range []struct {
		name   string
		change func(map[string]string)
	}{
		{"missing tool", func(a map[string]string) { delete(a, "ffprobe") }},
		{"bad edition", func(a map[string]string) { a["EDITION.txt"] = "neither" }},
		{"extra path", func(a map[string]string) { a["../evil"] = "malware" }},
		{"overwrite installer", func(a map[string]string) { a["install.sh"] = "broken"; delete(a, "jeyvo") }},
	} {
		t.Run(m.name, func(t *testing.T) {
			files := sampleServiceFiles("bundled")
			m.change(files)
			if root, err := unpackServiceUpdate(makeServiceArchive(t, files)); err == nil {
				os.RemoveAll(root)
				t.Fatal("accepted malformed archive")
			}
		})
	}
}
func TestSystemdLauncherUsesDetachedTransientService(t *testing.T) {
	dir := t.TempDir()
	tool := filepath.Join(dir, "systemd-run")
	capture := filepath.Join(dir, "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"" + capture + "\"\n"
	if err := os.WriteFile(tool, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	pkg := makeServiceArchive(t, sampleServiceFiles("system"))
	stop, err := Launch(pkg, "systemd", strings.Repeat("a", 64))
	if err != nil || stop {
		t.Fatalf("Launch = %v %v", stop, err)
	}
	b, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "--user --collect --unit=jeyvo-update-") || !strings.Contains(text, "/bin/bash") || !strings.Contains(text, "/install.sh") {
		t.Fatalf("wrong service launcher: %s", text)
	}
}
func TestAppImageUpdaterWaitsAndKeepsPreviousBinary(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Jeyvo.AppImage")
	next := filepath.Join(dir, "new.AppImage")
	result := filepath.Join(dir, "was-restarted")
	if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	newBytes := []byte("#!/bin/sh\nprintf 'updated' > '" + result + "'\n")
	if err := os.WriteFile(next, newBytes, 0755); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(newBytes)
	script, err := appimageHelper.ReadFile("appimage_apply.sh")
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, "helper.sh")
	os.WriteFile(helper, script, 0755)
	parent := exec.Command("sleep", "1")
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	// The script must not update while that process is still running.
	cmd := exec.Command("/bin/sh", helper, next, target, hex.EncodeToString(h[:]), fmt.Sprint(parent.Process.Pid))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got, _ := os.ReadFile(target); string(got) == string(newBytes) {
		t.Fatal("updater did not wait for parent")
	}
	parent.Wait()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	select {
	case err := <-wait:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("updater did not exit")
	}
	old, err := os.ReadFile(target + ".jeyvo-previous")
	if err != nil || !strings.Contains(string(old), "exit 0") {
		t.Fatalf("previous version missing %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != string(newBytes) {
		t.Fatal("updated binary was not placed")
	}
	// The helper starts the replacement with nohup in the background.
	// Its exit does not guarantee that the marker has been written yet.
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(result)
		if err == nil && string(b) == "updated" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart failed: %q %v", b, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

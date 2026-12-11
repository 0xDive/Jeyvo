//go:build linux

package updater

import (
	"archive/zip"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed appimage_apply.sh
var appimageHelper embed.FS

func Launch(packageFile, method, hash string) (bool, error) {
	switch method {
	case "systemd":
		stage, err := unpackServiceUpdate(packageFile)
		if err != nil {
			return false, err
		}
		name := fmt.Sprintf("jeyvo-update-%d", time.Now().UnixNano())
		cmd := exec.Command("systemd-run", "--user", "--collect", "--unit="+name,
			"/bin/bash", filepath.Join(stage, "install.sh"))
		if output, err := cmd.CombinedOutput(); err != nil {
			return false, fmt.Errorf("не удалось запустить установщик systemd: %s: %w", strings.TrimSpace(string(output)), err)
		}
		// The transient service stops/restarts jeyvo.service independently.
		return false, nil
	case "appimage":
		target := os.Getenv("APPIMAGE")
		if !filepath.IsAbs(target) {
			return false, errors.New("APPIMAGE не содержит абсолютный путь")
		}
		info, err := os.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			return false, errors.New("AppImage не является обычным файлом")
		}
		dir := filepath.Dir(target)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return false, errors.New("каталог AppImage недоступен")
		}
		content, err := appimageHelper.ReadFile("appimage_apply.sh")
		if err != nil {
			return false, err
		}
		helper := filepath.Join(filepath.Dir(packageFile), ".appimage-apply.sh")
		if err := os.WriteFile(helper, content, 0700); err != nil {
			return false, err
		}
		cmd := exec.Command("/bin/sh", helper, packageFile, target, hash, strconv.Itoa(os.Getpid()))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
		if err := cmd.Start(); err != nil {
			return false, err
		}
		if err := cmd.Process.Release(); err != nil {
			return false, err
		}
		return true, nil // stop server after responding to the browser
	default:
		return false, errors.New("portable ZIP: обновите файлы вручную или установите Jeyvo как службу systemd")
	}
}

func unpackServiceUpdate(packageFile string) (string, error) {
	archive, err := zip.OpenReader(packageFile)
	if err != nil {
		return "", err
	}
	defer archive.Close()
	allowed := map[string]bool{"jeyvo": true, "EDITION.txt": true, "ffmpeg": true, "ffprobe": true,
		"install.sh": true, "uninstall.sh": true, "jeyvo.service": true, "INSTALL_FFMPEG.txt": true,
		"THIRD_PARTY_FFMPEG_LICENSE.txt": true, "THIRD_PARTY_FFMPEG_SOURCE.txt": true, "SHA256SUMS": true}
	stage, err := os.MkdirTemp(filepath.Dir(packageFile), ".install-*")
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			os.RemoveAll(stage)
		}
	}()
	names := map[string]bool{}
	for _, entry := range archive.File {
		if !allowed[entry.Name] || names[entry.Name] || !entry.Mode().IsRegular() || entry.UncompressedSize64 > uint64(maxAsset) {
			return "", errors.New("архив содержит недопустимые файлы")
		}
		names[entry.Name] = true
		in, err := entry.Open()
		if err != nil {
			return "", err
		}
		dest, err := os.OpenFile(filepath.Join(stage, entry.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			in.Close()
			return "", err
		}
		n, err := io.CopyN(dest, in, int64(entry.UncompressedSize64)+1)
		in.Close()
		closeErr := dest.Close()
		if err != io.EOF && err != nil {
			return "", err
		}
		if closeErr != nil || n != int64(entry.UncompressedSize64) {
			return "", errors.New("неверный размер распакованного файла")
		}
		if entry.Name == "jeyvo" || entry.Name == "install.sh" || entry.Name == "uninstall.sh" || entry.Name == "ffmpeg" || entry.Name == "ffprobe" {
			if err := os.Chmod(filepath.Join(stage, entry.Name), 0700); err != nil {
				return "", err
			}
		}
	}
	for _, required := range []string{"jeyvo", "install.sh", "jeyvo.service", "SHA256SUMS", "EDITION.txt"} {
		if !names[required] {
			return "", fmt.Errorf("в архиве отсутствует %s", required)
		}
	}
	raw, err := os.ReadFile(filepath.Join(stage, "SHA256SUMS"))
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	listed := map[string]bool{}
	for _, line := range lines {
		parts := strings.SplitN(strings.TrimSuffix(line, "\r"), "  ", 2)
		if len(parts) != 2 || len(parts[0]) != 64 || !names[parts[1]] || parts[1] == "SHA256SUMS" || listed[parts[1]] {
			return "", errors.New("некорректные внутренние контрольные суммы")
		}
		actual, err := fileHash(filepath.Join(stage, parts[1]))
		if err != nil || actual != parts[0] {
			return "", errors.New("контрольные суммы внутри ZIP не совпадают")
		}
		listed[parts[1]] = true
	}
	if len(listed)+1 != len(names) {
		return "", errors.New("не все файлы ZIP покрыты SHA-256")
	}
	edition, err := os.ReadFile(filepath.Join(stage, "EDITION.txt"))
	if err != nil {
		return "", err
	}
	isBundled := strings.TrimSpace(string(edition)) == "bundled"
	if !isBundled && strings.TrimSpace(string(edition)) != "system" {
		return "", errors.New("неверная редакция FFmpeg")
	}
	if isBundled != (names["ffmpeg"] && names["ffprobe"]) || names["ffmpeg"] != names["ffprobe"] {
		return "", errors.New("повреждён комплект FFmpeg")
	}
	cleanup = false
	return stage, nil
}

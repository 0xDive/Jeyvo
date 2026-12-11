// Package ffmpeg discovers external media helpers without invoking a shell.
// The Jeyvo executable remains standalone; conversion requires FFmpeg/FFprobe.
package ffmpeg

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Find locates FFmpeg, preferring an explicit override or the executable's
// adjacent portable bundle before the system PATH. An invalid override fails
// closed rather than silently executing a different binary.
func Find() (string, error) {
	return find("ffmpeg", "JEYVO_FFMPEG", "")
}

// FindProbe locates FFprobe and prefers the one distributed with FFmpeg.
func FindProbe() (string, error) { return FindProbeFor("") }

// FindProbeFor also checks next to a specific FFmpeg executable. This keeps
// the version of the probe aligned with the selected video engine.
func FindProbeFor(ffmpegPath string) (string, error) {
	if strings.TrimSpace(ffmpegPath) == "" {
		found, err := Find()
		if err == nil {
			ffmpegPath = found
		}
	}
	return find("ffprobe", "JEYVO_FFPROBE", ffmpegPath)
}

func find(tool, envName, adjacentTo string) (string, error) {
	binaryName := tool
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	if custom := strings.TrimSpace(os.Getenv(envName)); custom != "" {
		// Explicit paths are not arbitrary shell expressions or PATH entries.
		found, err := usable(custom)
		if err != nil {
			return "", fmt.Errorf("%s: %w", envName, err)
		}
		return found, nil
	}
	if adjacentTo != "" {
		dir := filepath.Dir(adjacentTo)
		for _, candidate := range []string{
			filepath.Join(dir, binaryName),
			filepath.Join(dir, tool+"-"+runtime.GOOS+"-"+runtime.GOARCH),
		} {
			if path, err := usable(candidate); err == nil {
				return path, nil
			}
		}
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		candidates := []string{
			filepath.Join(dir, binaryName),
			filepath.Join(dir, "ffmpeg", binaryName),
			filepath.Join(dir, "bin", binaryName),
			filepath.Join(dir, tool+"-"+runtime.GOOS+"-"+runtime.GOARCH),
		}
		if runtime.GOOS == "darwin" {
			// A native .app wrapper keeps the Go executable under Resources.
			candidates = append(candidates, filepath.Join(dir, "..", "Resources", binaryName))
		}
		for _, candidate := range candidates {
			if path, err := usable(candidate); err == nil {
				return path, nil
			}
		}
	}
	if found, err := exec.LookPath(binaryName); err == nil {
		return found, nil
	}
	return "", fmt.Errorf("%s не найден: положите %s рядом с Jeyvo, установите пакет FFmpeg или задайте %s", tool, binaryName, envName)
}

func usable(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("путь %q недоступен: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q не является обычным файлом", path)
	}
	if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
		return "", fmt.Errorf("%q не является исполняемым", path)
	}
	full, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return full, nil
}

// Source describes how a helper is configured for diagnostics. It does not
// attempt to infer license or hardware capabilities from its file name.
func Source(path, override string) string {
	if path == "" {
		return "missing"
	}
	if os.Getenv(override) != "" {
		return "custom"
	}
	if exe, err := os.Executable(); err == nil {
		root := filepath.Dir(exe)
		rel, err := filepath.Rel(root, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return "bundled"
		}
	}
	return "system"
}

var ErrToolsMissing = errors.New("FFmpeg/FFprobe недоступны")

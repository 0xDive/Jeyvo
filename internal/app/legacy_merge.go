package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// mergeLegacyMP4 is an optional migration tool for v3.4 recordings which were
// already individually remuxed to standalone MP4 files. The native HLS
// recorder does not need FFmpeg: only this legacy migration uses concat/copy.
// It never deletes sources or re-encodes video.
func mergeLegacyMP4(ctx context.Context, sources []string, target string) (int64, error) {
	if len(sources) < 2 {
		return 0, errors.New("укажите не меньше двух старых MP4 частей")
	}
	ext := strings.ToLower(filepath.Ext(target))
	if ext != ".mp4" && ext != ".mov" {
		return 0, errors.New("итоговый файл должен иметь расширение .mp4 или .mov")
	}
	if _, err := os.Stat(target); err == nil {
		return 0, errors.New("итоговый файл уже существует, замена запрещена")
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	ffmpeg, err := locateFFmpeg()
	if err != nil {
		return 0, errors.New("для объединения старых MP4 нужен FFmpeg (запись новых эфиров работает без него)")
	}
	probe, err := locateFFprobeForMux(ffmpeg)
	if err != nil {
		return 0, errors.New("для проверки старых MP4 файлов нужен FFprobe")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	var expected []byte
	list := bytes.NewBufferString("ffconcat version 1.0\n")
	for _, source := range sources {
		abs, err := filepath.Abs(source)
		if err != nil {
			return 0, err
		}
		if strings.ContainsAny(abs, "\r\n\x00") {
			return 0, errors.New("переносы строк в пути к видео не поддерживаются")
		}
		if filepath.Clean(abs) == filepath.Clean(target) {
			return 0, errors.New("исходник совпадает с результатом")
		}
		if ext := strings.ToLower(filepath.Ext(abs)); ext != ".mp4" && ext != ".mov" {
			return 0, fmt.Errorf("не MP4/MOV файл: %s", filepath.Base(abs))
		}
		stat, err := os.Stat(abs)
		if err != nil || stat.IsDir() || stat.Size() < 1024 {
			return 0, fmt.Errorf("не удалось открыть старую часть %s", abs)
		}
		// Do not trust FFmpeg's concat/copy to reject a resolution change:
		// it can silently produce an incompatible single-track MP4.
		out, err := backgroundCommandContext(ctx, probe, "-v", "error", "-show_data", "-show_entries", "stream=codec_type,codec_name,codec_tag_string,width,height,sample_rate,channels,extradata", "-of", "json", abs).Output()
		if err != nil {
			return 0, fmt.Errorf("FFprobe не смог прочитать %s: %w", filepath.Base(abs), err)
		}
		var streamInfo struct {
			Streams []map[string]any `json:"streams"`
		}
		if err := json.Unmarshal(out, &streamInfo); err != nil || len(streamInfo.Streams) == 0 {
			return 0, fmt.Errorf("неверные медиадорожки %s", filepath.Base(abs))
		}
		// JSON object order does not matter. Match codec details + extradata.
		canonical, _ := json.Marshal(streamInfo.Streams)
		if len(expected) == 0 {
			expected = canonical
		} else {
			var a, b any
			_ = json.Unmarshal(expected, &a)
			_ = json.Unmarshal(canonical, &b)
			if !reflect.DeepEqual(a, b) {
				return 0, fmt.Errorf("%s: параметры кодеков отличаются, объединение без перекодирования небезопасно. Используйте --merge-encoder h264_nvenc (NVIDIA), h264_videotoolbox (macOS) или libx264", filepath.Base(abs))
			}
		}
		// The concat demuxer uses a shell-like escaping syntax, not shell
		// execution. Absolute slash-form paths are accepted on Windows too.
		quoted := strings.ReplaceAll(filepath.ToSlash(abs), "'", "'\\''")
		fmt.Fprintf(list, "file '%s'\n", quoted)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0750); err != nil {
		return 0, err
	}
	manifest, err := os.CreateTemp(filepath.Dir(target), ".jeyvo-concat-*.txt")
	if err != nil {
		return 0, err
	}
	defer os.Remove(manifest.Name())
	if err := manifest.Chmod(0600); err != nil {
		manifest.Close()
		return 0, err
	}
	if _, err = manifest.Write(list.Bytes()); err != nil {
		manifest.Close()
		return 0, err
	}
	if err := manifest.Close(); err != nil {
		return 0, err
	}
	tmp := strings.TrimSuffix(target, ext) + ".joining" + ext
	if fileExists(tmp) {
		return 0, fmt.Errorf("временный файл уже существует: %s", tmp)
	}
	defer os.Remove(tmp)
	container := strings.TrimPrefix(ext, ".")
	cmd := backgroundCommandContext(ctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-f", "concat", "-safe", "0", "-i", manifest.Name(), "-map", "0", "-c", "copy", "-movflags", "+faststart", "-avoid_negative_ts", "make_zero", "-f", container, tmp)
	out, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if len(message) > 320 {
			message = message[len(message)-320:]
		}
		return 0, fmt.Errorf("FFmpeg не смог объединить старые MP4: %w: %s", err, message)
	}
	stat, err := os.Stat(tmp)
	if err != nil || stat.Size() < 1024 {
		return 0, errors.New("FFmpeg вернул пустой итоговый файл")
	}
	if out, err := backgroundCommandContext(ctx, probe, "-v", "error", "-show_entries", "format=duration", "-of", "json", tmp).CombinedOutput(); err != nil || !bytes.Contains(out, []byte("duration")) {
		return 0, errors.New("проверка итогового MP4 через FFprobe не пройдена")
	}
	if err := os.Rename(tmp, target); err != nil {
		return 0, err
	}
	return stat.Size(), nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

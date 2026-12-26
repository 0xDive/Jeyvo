package mediaverify

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/mediadiag"
)

// VerifyDeep must decode every audio/video packet. Never use a successful
// FFprobe metadata/seek check as proof that the whole movie is playable.
func VerifyDeep(ctx context.Context, path string) error { return verifyDeep(ctx, path, nil) }

func VerifyDeepWithProgress(ctx context.Context, path string, onTime func(float64)) error {
	return verifyDeep(ctx, path, onTime)
}

type decodeKey struct{}
type decodedFiles struct {
	sync.Mutex
	files map[string]os.FileInfo
}

func WithDecodeCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, decodeKey{}, &decodedFiles{files: make(map[string]os.FileInfo)})
}
func sameMovie(a, b os.FileInfo) bool {
	return a != nil && b != nil && a.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
func DecodeVerified(ctx context.Context, path string) bool {
	cache, _ := ctx.Value(decodeKey{}).(*decodedFiles)
	if cache == nil {
		return false
	}
	st, _ := os.Lstat(path)
	cache.Lock()
	defer cache.Unlock()
	return sameMovie(cache.files[path], st)
}
func verifyDeep(ctx context.Context, path string, onTime func(float64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cache, _ := ctx.Value(decodeKey{}).(*decodedFiles)
	if cache == nil {
		return runDeep(ctx, path, onTime)
	}
	if DecodeVerified(ctx, path) {
		return nil
	}
	before, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if err = runDeep(ctx, path, onTime); err != nil {
		return err
	}
	after, err := os.Lstat(path)
	if err != nil || !sameMovie(before, after) {
		return errors.New("файл изменился во время проверки")
	}
	cache.Lock()
	cache.files[path] = after
	cache.Unlock()
	return nil
}
func runDeep(ctx context.Context, path string, onTime func(float64)) error {
	binary, err := ffmpeg.Find()
	if err != nil {
		return errors.New("для полной проверки требуется FFmpeg")
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Hour)
	defer cancel()
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-xerror", "-err_detect", "explode"}
	if onTime != nil {
		args = append(args, "-progress", "pipe:1", "-nostats")
	}
	// A VFR recording can switch between 30 and 60 fps. The null muxer's
	// default encoder clock can round distinct frames to the same DTS.
	// Keep every decoded frame and use a fine clock for the verification sink.
	if n := ffmpeg.ResourceLimits(ctx).Threads; n > 0 {
		args = append(args, "-threads:v", strconv.Itoa(n))
	}
	args = append(args, "-i", path, "-map", "0:v:0", "-map", "0:a?",
		"-fps_mode:v", "passthrough", "-enc_time_base:v", "1:1000000", "-f", "null", "-")
	cmd := exec.CommandContext(ctx, binary, args...)
	hideCommandWindow(cmd)
	var output string
	if onTime == nil {
		output, err = mediadiag.RunCombined(ctx, cmd)
	} else {
		output, err = runDecodeWithProgress(ctx, cmd, onTime)
	}
	if err != nil {
		msg := strings.TrimSpace(output)
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("ошибка декодирования: %w: %s", err, msg)
	}
	if msg := strings.TrimSpace(output); msg != "" {
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("FFmpeg сообщил ошибки декодирования: %s", msg)
	}
	return nil
}

func runDecodeWithProgress(ctx context.Context, cmd *exec.Cmd, onTime func(float64)) (string, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	var stderr mediadiag.Tail
	cmd.Stderr = &stderr
	cmd.WaitDelay = 4 * time.Second
	start := mediadiag.Start(ctx, cmd.Path, cmd.Args[1:])
	if err := cmd.Start(); err != nil {
		mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], start, "", false, err)
		return "", err
	}
	var last float64
	var lastEmit time.Time
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1024), 64*1024)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok || (key != "out_time_us" && key != "out_time_ms") {
			continue
		}
		micros, e := strconv.ParseInt(value, 10, 64)
		if e != nil || micros <= 0 {
			continue
		}
		seconds := float64(micros) / 1e6
		if seconds <= last || (time.Since(lastEmit) < 500*time.Millisecond && last > 0) {
			continue
		}
		last, lastEmit = seconds, time.Now()
		onTime(seconds)
	}
	readErr := scanner.Err()
	waitErr := cmd.Wait()
	if waitErr == nil && readErr != nil {
		waitErr = readErr
	}
	mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], start, stderr.String(), stderr.Truncated(), waitErr)
	return stderr.String(), waitErr
}

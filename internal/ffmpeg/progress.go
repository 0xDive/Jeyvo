package ffmpeg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/mediadiag"
)

type Progress struct {
	Seconds         float64   `json:"seconds"`
	DurationSeconds float64   `json:"duration_seconds,omitempty"`
	ETASeconds      float64   `json:"eta_seconds,omitempty"`
	Stage           string    `json:"stage,omitempty"`
	ElapsedSeconds  float64   `json:"elapsed_seconds,omitempty"`
	Variant         string    `json:"variant,omitempty"`
	Percent         float64   `json:"percent"`
	Speed           string    `json:"speed"`
	Bytes           int64     `json:"bytes"`
	TotalBytes      int64     `json:"total_bytes,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	Mode            string    `json:"mode,omitempty"`
	Backend         string    `json:"backend,omitempty"`
	Encoder         string    `json:"encoder,omitempty"`
	HardwareDecode  string    `json:"hw_decode,omitempty"`
	FPS             float64   `json:"fps,omitempty"`
	Frames          int64     `json:"frames,omitempty"`
	Bitrate         string    `json:"bitrate,omitempty"`
	Dropped         int64     `json:"dropped,omitempty"`
	Duplicated      int64     `json:"duplicated,omitempty"`
	PID             int       `json:"pid,omitempty"`
}

// A copy mux can keep writing for hours after the input MPEG-TS clock jumps.
// The duration limit is deliberately opt-in: video conversion and recovery
// tasks may legitimately have a different output clock from their source.
type ffmpegTimelineGuardKey struct{}

var ErrTimelineExceeded = errors.New("временная шкала FFmpeg вышла за длительность сохранённых HLS-сегментов")

func WithTimelineGuard(ctx context.Context, expectedSeconds float64) context.Context {
	if expectedSeconds <= 0 || math.IsNaN(expectedSeconds) || math.IsInf(expectedSeconds, 0) {
		return ctx
	}
	return context.WithValue(ctx, ffmpegTimelineGuardKey{}, expectedSeconds)
}

func TimelineViolation(ctx context.Context, kv map[string]string) error {
	expected, ok := ctx.Value(ffmpegTimelineGuardKey{}).(float64)
	if !ok || expected <= 0 {
		return nil
	}
	p := ParseProgress(kv, 0)
	if math.IsNaN(p.Seconds) || math.IsInf(p.Seconds, 0) {
		return fmt.Errorf("%w: некорректный out_time", ErrTimelineExceeded)
	}
	// Match the eventual FFprobe tolerance and allow at least two minutes
	// for rough HLS EXTINF metadata. No legitimate 8-hour capture can
	// become 35 hours while merely copying packets into an MP4 container.
	limit := expected + math.Max(120, expected*0.15)
	if p.Seconds > limit {
		return fmt.Errorf("%w: FFmpeg %.0f с при ожидаемых %.0f с (предел %.0f с); исходники сохранены", ErrTimelineExceeded, p.Seconds, expected, limit)
	}
	return nil
}

type progressContextKey struct{}
type Sink struct {
	Total  float64
	Report func(Progress)
}

func WithProgress(ctx context.Context, total float64, cb func(Progress)) context.Context {
	return context.WithValue(ctx, progressContextKey{}, Sink{Total: total, Report: cb})
}
func Reporter(ctx context.Context) (Sink, bool) {
	p, ok := ctx.Value(progressContextKey{}).(Sink)
	return p, ok && p.Report != nil
}
func ParseProgress(kv map[string]string, total float64) Progress {
	p := Progress{Speed: kv["speed"], UpdatedAt: time.Now().UTC()}
	p.Frames, _ = strconv.ParseInt(kv["frame"], 10, 64)
	p.Dropped, _ = strconv.ParseInt(kv["drop_frames"], 10, 64)
	p.Duplicated, _ = strconv.ParseInt(kv["dup_frames"], 10, 64)
	p.FPS, _ = strconv.ParseFloat(kv["fps"], 64)
	p.Bitrate = kv["bitrate"]
	if raw := kv["out_time_us"]; raw != "" {
		n, _ := strconv.ParseFloat(raw, 64)
		p.Seconds = n / 1e6
	} else if raw := kv["out_time_ms"]; raw != "" {
		n, _ := strconv.ParseFloat(raw, 64)
		p.Seconds = n / 1e6
	} else if raw := kv["out_time"]; raw != "" {
		parts := strings.Split(raw, ":")
		if len(parts) == 3 {
			h, _ := strconv.ParseFloat(parts[0], 64)
			m, _ := strconv.ParseFloat(parts[1], 64)
			s, _ := strconv.ParseFloat(parts[2], 64)
			p.Seconds = h*3600 + m*60 + s
		}
	}
	if v, err := strconv.ParseInt(kv["total_size"], 10, 64); err == nil {
		p.Bytes = v
	}
	if total > 0 {
		p.DurationSeconds = total
		p.Percent = math.Max(0, math.Min(99.9, 100*p.Seconds/total))
		if speed, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(p.Speed), "x"), 64); err == nil && speed > 0.05 && speed < 1000 && p.Seconds > 0 && p.Seconds < total && !math.IsInf(speed, 0) && !math.IsNaN(speed) {
			p.ETASeconds = math.Min(604800, (total-p.Seconds)/speed)
		}
	}
	return p
}
func EmitProgress(ctx context.Context, kv map[string]string, args ...map[string]string) {
	if sink, ok := Reporter(ctx); ok {
		p := ParseProgress(kv, sink.Total)
		if len(args) > 0 {
			p.Stage = "Кодирование и объединение"
			if args[0]["mode"] == "copy" {
				p.Stage = "Копирование потоков"
			}
			p.Mode = args[0]["mode"]
			p.Backend = args[0]["backend"]
			p.Encoder = args[0]["video_encoder"]
			p.HardwareDecode = args[0]["hw_decode"]
			p.PID, _ = strconv.Atoi(args[0]["pid"])
		}
		sink.Report(p)
	}
}

// Run keeps stdout separate from stderr and publishes structured progress
// without running a shell or storing potentially sensitive FFmpeg output in logs.
type resourceKey struct{}
type Resources struct {
	CheckSpace func(string) error
	Threads    int
}

var ErrDiskReserve = errors.New("недостаточно свободного места для обработки")

func WithResources(ctx context.Context, v Resources) context.Context {
	return context.WithValue(ctx, resourceKey{}, v)
}
func ResourceLimits(ctx context.Context) Resources {
	v, _ := ctx.Value(resourceKey{}).(Resources)
	return v
}

func Run(ctx context.Context, cmd *exec.Cmd) (string, error) {
	limits := ResourceLimits(ctx)
	output := cmd.Args[len(cmd.Args)-1]
	check := func() error {
		if limits.CheckSpace != nil && filepath.IsAbs(output) {
			if err := limits.CheckSpace(filepath.Dir(output)); err != nil {
				return fmt.Errorf("%w: %w", ErrDiskReserve, err)
			}
		}
		return nil
	}
	if err := check(); err != nil {
		return "", err
	}
	if limits.Threads > 0 && slices.Contains(cmd.Args, "libx264") {
		cmd.Args = slices.Insert(cmd.Args, len(cmd.Args)-1, "-threads:v", strconv.Itoa(limits.Threads))
	}

	started := mediadiag.Start(ctx, cmd.Path, cmd.Args[1:])
	var stderr mediadiag.Tail
	cmd.Stderr = &stderr
	_, hasProgress := Reporter(ctx)
	diagnosticsEnabled := mediadiag.HasSink(ctx)
	_, hasTimelineGuard := ctx.Value(ffmpegTimelineGuardKey{}).(float64)
	if !hasProgress && !diagnosticsEnabled && !hasTimelineGuard && limits.CheckSpace == nil {
		// FFmpeg is not expected to emit media to stdout; discard progress
		// text instead of accumulating it, especially on hours-long files.
		cmd.Stdout = io.Discard
		err := cmd.Run()
		mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], started, stderr.String(), stderr.Truncated(), err)
		return stderr.String(), err
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], started, "", false, err)
		return "", err
	}
	if err = cmd.Start(); err != nil {
		mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], started, "", false, err)
		return "", err
	}
	meta := mediadiag.DescribeFFmpegArgs(cmd.Path, cmd.Args[1:])
	if cmd.Process != nil {
		meta["pid"] = strconv.Itoa(cmd.Process.Pid)
	}
	lastSpace := started
	lastDiagnostic := time.Time{}
	var timelineErr error
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 1024), 256*1024)
	kv := map[string]string{}
	for scanner.Scan() {
		line := scanner.Text()
		pos := strings.IndexByte(line, '=')
		if pos < 1 {
			continue
		}
		kv[line[:pos]] = line[pos+1:]
		if line[:pos] == "progress" {
			if time.Since(lastSpace) > 2*time.Second {
				lastSpace = time.Now()
				if timelineErr = check(); timelineErr != nil {
					_ = cmd.Process.Kill()
					break
				}
			}
			if timelineErr = TimelineViolation(ctx, kv); timelineErr != nil {
				// Cancel the runaway *output* before it fills the disk, without
				// touching original HLS chunks or another FFmpeg job.
				_ = cmd.Process.Kill()
				break
			}
			if hasProgress {
				EmitProgress(ctx, kv, meta)
			}
			now := time.Now()
			if diagnosticsEnabled && (lastDiagnostic.IsZero() || now.Sub(lastDiagnostic) >= 15*time.Second || kv["progress"] == "end") {
				mediadiagEvent := mediadiag.FFmpegProgress(cmd.Path, cmd.Args[1:], kv, now.Sub(started), cmd.Process.Pid)
				if sink, ok := Reporter(ctx); ok && sink.Total > 0 {
					p := ParseProgress(kv, sink.Total)
					mediadiagEvent.Details["total_seconds"] = fmt.Sprintf("%.1f", sink.Total)
					mediadiagEvent.Details["percent"] = fmt.Sprintf("%.1f", p.Percent)
					if p.ETASeconds > 0 {
						mediadiagEvent.Details["eta_seconds"] = fmt.Sprintf("%.0f", p.ETASeconds)
					}
				}
				mediadiag.Emit(ctx, mediadiagEvent)
				lastDiagnostic = now
			}
			kv = map[string]string{}
		}
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()
	if timelineErr != nil {
		waitErr = timelineErr
	} else if waitErr == nil && hasTimelineGuard {
		// FFmpeg frequently returns exit 0 after writing an invalid MP4.
		// Mark the *process* diagnostic as failed, not just the enclosing job.
		if reason := FatalCopyMuxWarning(stderr.String()); reason != "" {
			waitErr = CopyWarningError(reason)
		}
	}
	if scanErr != nil && waitErr == nil {
		waitErr = fmt.Errorf("FFmpeg progress: %w", scanErr)
	}
	mediadiag.FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], started, stderr.String(), stderr.Truncated(), waitErr)
	return stderr.String(), waitErr
}

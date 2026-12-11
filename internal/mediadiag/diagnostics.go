// Package mediadiag carries a bounded, opt-in diagnostic sink through media
// subprocess contexts. It is independent of app state and never exposes
// paths, signed URLs, tokens or environment variables in command summaries.
package mediadiag

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const MaxOutput = 12 << 10 // at most 12 KiB from each FFmpeg/FFprobe process

type Event struct {
	Tool    string
	Stage   string
	Message string
	Failed  bool
	Details map[string]string
}

type contextKey struct{}

func WithSink(ctx context.Context, sink func(Event)) context.Context {
	return context.WithValue(ctx, contextKey{}, sink)
}
func emit(ctx context.Context, ev Event) {
	if sink, ok := ctx.Value(contextKey{}).(func(Event)); ok && sink != nil {
		sink(ev)
	}
}

// Tail implements io.Writer while retaining only the latest MaxOutput bytes.
// FFmpeg can print gigabytes of diagnostics on a broken source; never buffer
// that output unboundedly in RAM or in the event journal.
type Tail struct {
	data    []byte
	clipped bool
}

func (t *Tail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= MaxOutput {
		t.clipped = t.clipped || len(t.data) > 0 || n > MaxOutput
		t.data = append(t.data[:0], p[n-MaxOutput:]...)
	} else if len(t.data)+n <= MaxOutput {
		t.data = append(t.data, p...)
	} else {
		t.clipped = true
		skip := len(t.data) + n - MaxOutput
		copy(t.data, t.data[skip:])
		t.data = t.data[:len(t.data)-skip]
		t.data = append(t.data, p...)
	}
	return n, nil
}
func (t *Tail) String() string  { return string(t.data) }
func (t *Tail) Truncated() bool { return t.clipped }

// Start records only a safe summary of the operation, never -i arguments or
// full command lines. The return value must be given to Finish.
// Emit publishes a caller-built bounded diagnostic event to the opt-in sink.
// FFmpegProgress only includes allowlisted, validated measurements.
func Emit(ctx context.Context, ev Event) { emit(ctx, ev) }

func HasSink(ctx context.Context) bool {
	sink, ok := ctx.Value(contextKey{}).(func(Event))
	return ok && sink != nil
}

func Start(ctx context.Context, tool string, args []string) time.Time {
	meta := DescribeFFmpegArgs(tool, args)
	label := processingLabel(meta)
	if meta["engine"] == "FFprobe" {
		emit(ctx, Event{Tool: tool, Stage: "start", Message: "Запуск FFprobe · " + label, Details: meta})
	} else {
		emit(ctx, Event{Tool: tool, Stage: "start", Message: fmt.Sprintf("Запуск FFmpeg · %s · входов: %s · контейнер: %s", label, meta["inputs"], formatContainer(meta["container"])), Details: meta})
	}
	return time.Now()
}

func formatContainer(value string) string {
	if value == "" {
		return "определяется FFmpeg"
	}
	return strings.ToUpper(value)
}

func Finish(ctx context.Context, tool string, since time.Time, output string, clipped bool, err error) {
	FinishWithArgs(ctx, tool, nil, since, output, clipped, err)
}

// FinishWithArgs retains the safe encoder/container classification in the
// completed event as well as at launch, so history can be read independently.
func FinishWithArgs(ctx context.Context, tool string, args []string, since time.Time, output string, clipped bool, err error) {
	stage, summary := "finish", "успешно"
	if err != nil {
		stage, summary = "failure", "ошибка: "+err.Error()
	}
	details := DescribeFFmpegArgs(tool, args)
	details["elapsed_ms"] = strconv.FormatInt(time.Since(since).Milliseconds(), 10)
	details["state"] = "success"
	if err != nil {
		details["state"] = "failure"
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			details["exit_code"] = strconv.Itoa(exit.ExitCode())
		}
	}
	prefix := ""
	if len(args) > 0 {
		prefix = processingLabel(details) + " · "
	}
	emit(ctx, Event{Tool: tool, Stage: stage, Failed: err != nil, Message: fmt.Sprintf("%s%s · время: %s", prefix, summary, time.Since(since).Round(time.Millisecond)), Details: details})
	if output == "" {
		return
	}
	// Defend even against callers bypassing Tail: never emit >12 KiB.
	if len(output) > MaxOutput {
		output = output[len(output)-MaxOutput:]
		clipped = true
	}
	if clipped {
		emit(ctx, Event{Tool: tool, Stage: "output", Failed: err != nil, Message: "вывод ограничен последними 12 КиБ", Details: details})
	}
	// Send one bounded (<=12 KiB) message to the sink. The app MUST redact
	// URLs/tokens on the *whole* message before dividing it into JSONL rows;
	// otherwise secrets spanning a chunk boundary could be leaked.
	output = strings.TrimSpace(output)
	if output != "" {
		emit(ctx, Event{Tool: tool, Stage: "output", Failed: err != nil, Message: output, Details: details})
	}
}

// RunCombined safely captures stdout and stderr for tools whose output is
// diagnostic-only (such as FFmpeg full decode). Do not use for FFprobe JSON.
func RunCombined(ctx context.Context, cmd *exec.Cmd) (string, error) {
	start := Start(ctx, cmd.Path, cmd.Args[1:])
	var output Tail
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	FinishWithArgs(ctx, cmd.Path, cmd.Args[1:], start, output.String(), output.Truncated(), err)
	return output.String(), err
}

// Package mediacli runs standalone media processing without initializing the
// recorder, web server, database, tray, or background job queue. It is invoked
// by the single Jeyvo executable's `media` subcommand.
package mediacli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

// Run returns an exit code, so callers can relay meaningful failures to their
// shell and the parent Jeyvo transcode worker.
func Run(args []string, version string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("Jeyvo media", flag.ContinueOnError)
	flags.SetOutput(stderr)
	input := flags.String("input", "", "Исходный TS, MP4 или MOV")
	output := flags.String("output-dir", "", "Папка готовых вариантов H.265")
	qualities := flags.String("qualities", "source,720,480", "Список: source,1080,720,480,360")
	encoder := flags.String("encoder", "libx265", "libx265, hevc_nvenc, hevc_videotoolbox")
	crf := flags.Int("crf", 27, "CRF/CQ 18-34; меньше = выше качество и больше файл")
	threads := flags.Int("threads", 2, "Число потоков CPU (1-16)")
	jsonProgress := flags.Bool("json-progress", false, "JSONL-события прогресса в stdout")
	showVersion := flags.Bool("version", false, "Версия утилиты")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Использование: Jeyvo media --input FILE --output-dir DIR [параметры]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(flags.Args()) != 0 {
		fmt.Fprintln(stderr, "Ошибка: неожиданные аргументы:", strings.Join(flags.Args(), " "))
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "Jeyvo Media", version)
		return 0
	}
	opts := mediaprocess.Options{
		Input: *input, OutputDir: *output, Qualities: strings.Split(*qualities, ","),
		Encoder: *encoder, CRF: *crf, Threads: *threads,
	}
	if err := mediaprocess.Validate(opts); err != nil {
		fmt.Fprintln(stderr, "Ошибка параметров:", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var mu sync.Mutex
	emit := func(event mediaprocess.Event) {
		mu.Lock()
		defer mu.Unlock()
		if *jsonProgress {
			_ = json.NewEncoder(stdout).Encode(event)
		} else if event.Event != "progress" {
			fmt.Fprintf(stdout, "%s %s %s\n", event.Event, event.Variant, event.Message)
		}
	}
	if err := mediaprocess.Run(ctx, opts, emit); err != nil {
		fmt.Fprintln(stderr, "Ошибка обработки:", err)
		return 1
	}
	return 0
}

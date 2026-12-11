// jeyvo-media is a standalone executable. It has no dependency on a
// running Jeyvo server, bot, queue or web interface.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

var version = "dev"

func main() {
	input := flag.String("input", "", "Исходный TS, MP4 или MOV")
	output := flag.String("output-dir", "", "Папка готовых вариантов H.265")
	qualities := flag.String("qualities", "source,720,480", "Список: source,1080,720,480,360")
	encoder := flag.String("encoder", "libx265", "libx265, hevc_nvenc, hevc_videotoolbox")
	crf := flag.Int("crf", 27, "CRF/CQ 18-34; меньше = выше качество и больше файл")
	threads := flag.Int("threads", 2, "Число потоков CPU (1-16)")
	jsonProgress := flag.Bool("json-progress", false, "JSONL-события прогресса в stdout")
	showVersion := flag.Bool("version", false, "Версия утилиты")
	flag.Parse()
	if *showVersion {
		fmt.Println("Jeyvo Media", version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var mu sync.Mutex
	emit := func(event mediaprocess.Event) {
		mu.Lock()
		defer mu.Unlock()
		if *jsonProgress {
			_ = json.NewEncoder(os.Stdout).Encode(event)
		} else if event.Event != "progress" {
			fmt.Fprintf(os.Stdout, "%s %s %s\n", event.Event, event.Variant, event.Message)
		}
	}
	o := mediaprocess.Options{Input: *input, OutputDir: *output, Qualities: strings.Split(*qualities, ","), Encoder: *encoder, CRF: *crf, Threads: *threads}
	if err := mediaprocess.Run(ctx, o, emit); err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка обработки:", err)
		os.Exit(1)
	}
}

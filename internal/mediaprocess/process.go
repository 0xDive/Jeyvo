// Package mediaprocess is the standalone transcoding engine. It does not import
// the recorder, its HTTP API, settings store or task queue. Jeyvo media
// exposes it as an independent subcommand of the unified executable.
package mediaprocess

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/instance"
)

type Options struct {
	Input     string   `json:"input"`
	OutputDir string   `json:"output_dir"`
	Qualities []string `json:"qualities"`
	Encoder   string   `json:"encoder"`
	CRF       int      `json:"crf"`
	Threads   int      `json:"threads"`
}
type Event struct {
	Event   string  `json:"event"`
	Variant string  `json:"variant,omitempty"`
	Percent float64 `json:"percent,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	Speed   string  `json:"speed,omitempty"`
	Bytes   int64   `json:"bytes,omitempty"`
	Message string  `json:"message,omitempty"`
}
type Variant struct {
	File        string    `json:"file"`
	Bytes       int64     `json:"bytes"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	CompletedAt time.Time `json:"completed_at"`
}
type Manifest struct {
	Schema      int                `json:"schema"`
	Fingerprint string             `json:"fingerprint"`
	Source      string             `json:"source"`
	SourceBytes int64              `json:"source_bytes"`
	Encoder     string             `json:"encoder"`
	CRF         int                `json:"crf"`
	Width       int                `json:"source_width"`
	Height      int                `json:"source_height"`
	Variants    map[string]Variant `json:"variants"`
}
type mediaInfo struct {
	Streams []struct {
		CodecName string `json:"codec_name"`
		CodecType string `json:"codec_type"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Duration  string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func (m mediaInfo) dimensions() (int, int) {
	for _, s := range m.Streams {
		if s.CodecType == "video" {
			return s.Width, s.Height
		}
	}
	return 0, 0
}
func (m mediaInfo) seconds() float64 {
	if n, _ := strconv.ParseFloat(m.Format.Duration, 64); n > 0 {
		return n
	}
	for _, s := range m.Streams {
		if s.CodecType == "video" {
			n, _ := strconv.ParseFloat(s.Duration, 64)
			return n
		}
	}
	return 0
}
func (m mediaInfo) hasHEVC() bool {
	for _, s := range m.Streams {
		if s.CodecType == "video" {
			return s.CodecName == "hevc"
		}
	}
	return false
}

var supported = map[string]int{"source": 0, "1080": 1080, "720": 720, "480": 480, "360": 360}
var encoders = map[string]bool{"libx265": true, "hevc_nvenc": true, "hevc_videotoolbox": true}

func Validate(o Options) error {
	if strings.TrimSpace(o.Input) == "" || strings.TrimSpace(o.OutputDir) == "" {
		return errors.New("укажите входной файл и папку результата")
	}
	if !encoders[o.Encoder] {
		return fmt.Errorf("неподдерживаемый H.265 encoder: %s", o.Encoder)
	}
	if o.CRF < 18 || o.CRF > 34 {
		return errors.New("качество CRF/CQ должно быть от 18 до 34")
	}
	if o.Threads < 1 || o.Threads > 16 {
		return errors.New("потоки CPU: от 1 до 16")
	}
	if len(o.Qualities) < 1 || len(o.Qualities) > 5 {
		return errors.New("выберите от 1 до 5 вариантов качества")
	}
	seen := map[string]bool{}
	for _, q := range o.Qualities {
		if _, ok := supported[q]; !ok {
			return fmt.Errorf("неподдерживаемое качество: %s", q)
		}
		if seen[q] {
			return errors.New("повторяющееся качество")
		}
		seen[q] = true
	}
	return nil
}
func tool(name, _ string) (string, error) {
	switch name {
	case "ffmpeg":
		return ffmpeg.Find()
	case "ffprobe":
		return ffmpeg.FindProbe()
	default:
		return "", fmt.Errorf("unsupported media tool %q", name)
	}
}
func probe(ctx context.Context, path string) (mediaInfo, error) {
	binary, err := tool("ffprobe", "JEYVO_FFPROBE")
	if err != nil {
		return mediaInfo{}, fmt.Errorf("FFprobe не найден: %w", err)
	}
	limited, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(limited, binary, "-v", "error", "-show_entries", "stream=codec_type,codec_name,width,height,duration:format=duration", "-of", "json", path)
	hideMediaCommandWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		return mediaInfo{}, fmt.Errorf("FFprobe не смог проверить видео: %w", err)
	}
	var info mediaInfo
	if err = json.Unmarshal(output, &info); err != nil {
		return info, err
	}
	w, h := info.dimensions()
	if w < 2 || h < 2 {
		return info, errors.New("во входном файле нет видеодорожки")
	}
	return info, nil
}
func fingerprint(source string, fi os.FileInfo, o Options) string {
	payload := fmt.Sprintf("schema=1|path=%s|size=%d|mtime=%d|enc=%s|crf=%d|audio=aac160|pixel=yuv420p", source, fi.Size(), fi.ModTime().UnixNano(), o.Encoder, o.CRF)
	hash := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(hash[:])
}

// RebaseManifestSource updates source identity after an offline restore to a
// new machine. This does not change the rendered video bytes.
func RebaseManifestSource(m *Manifest, source string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || m.Schema != 1 || info.Size() != m.SourceBytes {
		return errors.New("restored H.265 source does not match the manifest")
	}
	m.Source = source
	m.Fingerprint = fingerprint(source, info, Options{Encoder: m.Encoder, CRF: m.CRF})
	return nil
}
func readManifest(path string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}
func saveManifest(path string, m Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, 0600)
}
func ensureRegular(p string) (os.FileInfo, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("необычный файл или ссылка: %s", p)
	}
	return fi, nil
}
func checkOutput(ctx context.Context, path string, srcSeconds float64) (Variant, error) {
	st, err := ensureRegular(path)
	if err != nil {
		return Variant{}, err
	}
	if st.Size() < 1024 {
		return Variant{}, errors.New("видеофайл слишком мал")
	}
	info, err := probe(ctx, path)
	if err != nil {
		return Variant{}, err
	}
	if !info.hasHEVC() {
		return Variant{}, errors.New("кодек выходного файла не H.265")
	}
	if srcSeconds > 0 && info.seconds() < srcSeconds*0.94 {
		return Variant{}, errors.New("недостаточная длительность перекодированного видео")
	}
	w, h := info.dimensions()
	return Variant{File: filepath.Base(path), Bytes: st.Size(), Width: w, Height: h, CompletedAt: time.Now().UTC()}, nil
}

// Bound the stderr collected from FFmpeg without blocking its pipe.
type tailBuffer struct{ data []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n >= 8192 {
		t.data = append([]byte(nil), p[n-8192:]...)
	} else {
		t.data = append(t.data, p...)
		if len(t.data) > 8192 {
			t.data = append([]byte(nil), t.data[len(t.data)-8192:]...)
		}
	}
	return n, nil
}
func scaleFilter(height int) string {
	return fmt.Sprintf("scale=-2:trunc(min(ih\\,%d)/2)*2:flags=lanczos", height)
}
func ffmpegArgs(o Options, quality, input, output string) []string {
	args := []string{"-hide_banner", "-nostdin", "-n", "-loglevel", "error", "-progress", "pipe:1", "-nostats", "-threads", strconv.Itoa(o.Threads), "-i", input, "-map", "0:v:0", "-map", "0:a?", "-sn", "-dn"}
	if height := supported[quality]; height > 0 {
		args = append(args, "-vf", scaleFilter(height))
	}
	args = append(args, "-c:v", o.Encoder)
	switch o.Encoder {
	case "libx265":
		args = append(args, "-preset", "medium", "-crf", strconv.Itoa(o.CRF), "-threads", strconv.Itoa(o.Threads), "-x265-params", fmt.Sprintf("pools=%d:frame-threads=1:log-level=error", o.Threads))
	case "hevc_nvenc":
		args = append(args, "-preset", "p5", "-rc", "vbr", "-cq", strconv.Itoa(o.CRF), "-b:v", "0")
	case "hevc_videotoolbox":
		// VideoToolbox uses a target bitrate rather than x265 CRF.
		// Vary the bitrate when the user adjusts the quality slider.
		base := map[string]int{"source": 8000000, "1080": 6000000, "720": 3000000, "480": 1500000, "360": 800000}[quality]
		bitrate := int(math.Round(float64(base) * math.Pow(2, float64(27-o.CRF)/6)))
		args = append(args, "-allow_sw", "0", "-b:v", strconv.Itoa(bitrate))
	}
	args = append(args, "-pix_fmt", "yuv420p", "-tag:v", "hvc1", "-c:a", "aac", "-b:a", "160k", "-movflags", "+faststart", "-f", "mp4", output)
	return args
}
func transcode(ctx context.Context, binary string, o Options, q, output string, duration float64, done, total int, emit func(Event)) error {
	cmd := exec.CommandContext(ctx, binary, ffmpegArgs(o, q, o.Input, output)...)
	hideMediaCommandWindow(cmd)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr tailBuffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(make([]byte, 512), 128*1024)
	kv := map[string]string{}
	for scanner.Scan() {
		line := scanner.Text()
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		kv[k] = v
		if k == "progress" {
			seconds, _ := strconv.ParseFloat(kv["out_time_us"], 64)
			if seconds == 0 {
				seconds, _ = strconv.ParseFloat(kv["out_time_ms"], 64)
			}
			seconds /= 1e6
			pct := float64(done) * 100 / float64(total)
			if duration > 0 {
				fraction := seconds / duration
				if fraction < 0 {
					fraction = 0
				}
				if fraction > 0.999 {
					fraction = 0.999
				}
				pct += (fraction * 100 / float64(total))
			}
			emit(Event{Event: "progress", Variant: q, Percent: pct, Seconds: seconds, Speed: kv["speed"]})
			kv = map[string]string{}
		}
	}
	scanErr := scanner.Err()
	waitErr := cmd.Wait()
	if scanErr != nil {
		return fmt.Errorf("чтение прогресса FFmpeg: %w", scanErr)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		return fmt.Errorf("FFmpeg: %w: %s", waitErr, strings.TrimSpace(string(stderr.data)))
	}
	return nil
}

// Run safely resumes only finished and verified renditions. The original input
// is never renamed, rewritten or deleted, even on cancellation and errors.
func Run(ctx context.Context, opts Options, emit func(Event)) error {
	if err := Validate(opts); err != nil {
		return err
	}
	if emit == nil {
		emit = func(Event) {}
	}
	input, err := filepath.Abs(opts.Input)
	if err != nil {
		return err
	}
	outputDir, err := filepath.Abs(opts.OutputDir)
	if err != nil {
		return err
	}
	if fi, err := ensureRegular(input); err != nil {
		return fmt.Errorf("входное видео: %w", err)
	} else if fi.Size() == 0 {
		return errors.New("входной файл пуст")
	}
	ffmpeg, err := tool("ffmpeg", "JEYVO_FFMPEG")
	if err != nil {
		return fmt.Errorf("FFmpeg не найден: %w", err)
	}
	source, err := probe(ctx, input)
	if err != nil {
		return err
	}
	width, height := source.dimensions()
	st, err := os.Stat(input)
	if err != nil {
		return err
	}
	fp := fingerprint(input, st, opts)
	if err = os.MkdirAll(outputDir, 0750); err != nil {
		return err
	}
	if st, e := os.Lstat(outputDir); e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("папка результата не является безопасным каталогом")
	}
	if _, err = filepath.EvalSymlinks(outputDir); err != nil {
		return fmt.Errorf("недоступная папка результата: %w", err)
	}
	lock, lockErr := instance.Acquire(outputDir)
	if lockErr != nil {
		return fmt.Errorf("папка результатов уже обрабатывается: %w", lockErr)
	}
	defer lock.Close()
	manifestPath := filepath.Join(outputDir, "manifest.json")
	manifest, err := readManifest(manifestPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("манифест повреждён: %w", err)
	}
	if err == nil && (manifest.Schema != 1 || manifest.Fingerprint != fp) {
		return errors.New("в этой папке уже есть результаты другого исходника или настроек; выберите другую папку")
	}
	if errors.Is(err, os.ErrNotExist) {
		manifest = Manifest{Schema: 1, Fingerprint: fp, Source: input, SourceBytes: st.Size(), Encoder: opts.Encoder, CRF: opts.CRF, Width: width, Height: height, Variants: map[string]Variant{}}
	}
	if manifest.Variants == nil {
		manifest.Variants = map[string]Variant{}
	}
	if err = saveManifest(manifestPath, manifest); err != nil {
		return err
	}
	selected := make([]string, 0, len(opts.Qualities))
	for _, q := range opts.Qualities {
		if supported[q] > height {
			emit(Event{Event: "skipped", Variant: q, Message: "исходное разрешение ниже выбранного; увеличение не выполняется"})
			continue
		}
		selected = append(selected, q)
	}
	if len(selected) == 0 {
		return errors.New("все выбранные качества выше исходного разрешения")
	}
	count := 0
	for _, q := range selected {
		if err := ctx.Err(); err != nil {
			return err
		}
		file := q + ".mp4"
		out := filepath.Join(outputDir, file)
		tmp := filepath.Join(outputDir, q+".partial.mp4")
		if _, err := os.Lstat(out); err == nil {
			// A crash can happen between the atomic rename and writing the
			// manifest. Verify and adopt that completed file, never overwrite.

			variant, e := checkOutput(ctx, out, source.seconds())
			if e != nil {
				return fmt.Errorf("ранее готовый %s повреждён: %w", file, e)
			}
			manifest.Variants[q] = variant
			if err := saveManifest(manifestPath, manifest); err != nil {
				return err
			}
			count++
			emit(Event{Event: "completed", Variant: q, Percent: float64(count) * 100 / float64(len(selected)), Bytes: variant.Bytes, Message: "готовый вариант проверен, пропускаем"})
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := os.Lstat(tmp); err == nil {
			if _, e := ensureRegular(tmp); e != nil {
				return e
			}
			if e := os.Remove(tmp); e != nil {
				return e
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		emit(Event{Event: "started", Variant: q, Percent: float64(count) * 100 / float64(len(selected))})
		if err := transcode(ctx, ffmpeg, opts, q, tmp, source.seconds(), count, len(selected), emit); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
		verified, err := checkOutput(ctx, tmp, source.seconds())
		if err != nil {
			return fmt.Errorf("%s: проверка H.265: %w", q, err)
		}
		if err = os.Rename(tmp, out); err != nil {
			return err
		}
		verified.File = file
		manifest.Variants[q] = verified
		if err = saveManifest(manifestPath, manifest); err != nil {
			return fmt.Errorf("сохранение манифеста: %w", err)
		}
		count++
		emit(Event{Event: "completed", Variant: q, Percent: float64(count) * 100 / float64(len(selected)), Bytes: verified.Bytes})
	}
	emit(Event{Event: "finished", Percent: 100, Message: fmt.Sprintf("готово вариантов: %d", count)})
	return nil
}

// Read manifest for a recording without leaking or trusting arbitrary output paths.
func ReadManifest(dir string) (Manifest, error) {
	return readManifest(filepath.Join(dir, "manifest.json"))
}

// ManifestMatches confirms a rendition directory belongs to the CURRENT
// source file and encoder settings, not an older recording at the same path.
func ManifestMatches(m Manifest, source string, encoder string, crf int) bool {
	fi, err := os.Stat(source)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return m.Schema == 1 && m.Source == source && m.SourceBytes == fi.Size() && m.Encoder == encoder && m.CRF == crf && m.Fingerprint == fingerprint(source, fi, Options{Encoder: encoder, CRF: crf})
}

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/media"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

type nativeVODSource struct {
	Playlist string
	Title    string
	Channel  string
	Login    string // Stable platform slug from VOD metadata.
	Started  time.Time
}

// VOD media URLs are supplied by a platform, not by the user. Reject unsafe
// URL forms before following any playlist reference, init segment, or AES key.
func validateNativeMediaURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return errors.New("HLS требует безопасную HTTPS-ссылку")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".localhost") || host == "localhost" {
		return errors.New("Небезопасный HLS адрес")
	}
	if ip := net.ParseIP(host); ip != nil {
		return errors.New("IP-адреса не принимаются как HLS CDN")
	}
	if len(raw) > 4096 {
		return errors.New("Слишком длинная HLS ссылка")
	}
	return nil
}

func nativePublicIP(ip net.IP) bool {
	// IsGlobalUnicast alone accepts RFC1918 and CGNAT, which must never be
	// contacted through a URL returned by an untrusted platform playlist.
	_, carrierNAT, _ := net.ParseCIDR("100.64.0.0/10")
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !carrierNAT.Contains(ip)
}

func nativeVODDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	var tried bool
	for _, resolved := range ips {
		if !nativePublicIP(resolved.IP) {
			continue
		}
		tried = true
		conn, e := (&net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, net.JoinHostPort(resolved.IP.String(), port))
		if e == nil {
			return conn, nil
		}
		lastErr = e
	}
	if !tried {
		return nil, errors.New("HLS CDN возвращает запрещённый локальный/внутренний IP-адрес")
	}
	return nil, lastErr
}

func nativeVODClient(base *http.Client) *http.Client {
	// Use the existing network client (honors proxy settings and test transport)
	// but never follow a redirect to private or non-HTTPS origins.
	c := *base
	// For normal HTTP transports, resolve/dial only public IPs. Validate at
	// actual connection time, not merely before DNS resolution (rebinding).
	// A custom in-process RoundTripper is preserved for hermetic Go tests.
	if c.Transport == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.DialTLSContext = nil
		transport.DialContext = nativeVODDial
		c.Transport = transport
	} else if transport, ok := c.Transport.(*http.Transport); ok {
		clone := transport.Clone()
		clone.Proxy = nil
		clone.DialTLSContext = nil
		clone.DialContext = nativeVODDial
		c.Transport = clone
	}
	previous := base.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 7 {
			return errors.New("Слишком много HLS перенаправлений")
		}
		if err := validateNativeMediaURL(req.URL.String()); err != nil {
			return err
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &c
}

func nativeTwitchVODSource(ctx context.Context, client *http.Client, id vodIdentity) (nativeVODSource, error) {
	headers := map[string]string{"Client-Id": twitchClientID}
	body, _ := json.Marshal(map[string]any{"operationName": "PlaybackAccessToken_Template", "query": twitchPlaybackQuery, "variables": map[string]any{"isLive": false, "login": "", "isVod": true, "vodID": id.ID, "playerType": "site"}})
	obj, err := loadJSON(ctx, client, "POST", twitchGQL, id.URL, body, headers)
	if err != nil {
		return nativeVODSource{}, fmt.Errorf("Twitch VOD token: %w", err)
	}
	if len(obj["errors"]) > 0 {
		return nativeVODSource{}, errors.New("Twitch ограничил доступ к VOD (приватный, удалённый или запрещённый для просмотра)")
	}
	var result struct {
		Data struct {
			Token *struct {
				Value     string `json:"value"`
				Signature string `json:"signature"`
			} `json:"videoPlaybackAccessToken"`
		} `json:"data"`
	}
	raw, _ := json.Marshal(obj)
	if json.Unmarshal(raw, &result) != nil || result.Data.Token == nil || result.Data.Token.Value == "" || result.Data.Token.Signature == "" {
		return nativeVODSource{}, errors.New("Twitch не предоставил доступ к этому архиву")
	}
	uri := url.URL{Scheme: "https", Host: "usher.ttvnw.net", Path: "/vod/" + id.ID + ".m3u8"}
	params := uri.Query()
	params.Set("sig", result.Data.Token.Signature)
	params.Set("token", result.Data.Token.Value)
	params.Set("allow_source", "true")
	params.Set("allow_audio_only", "false")
	params.Set("supported_codecs", "h264")
	params.Set("playlist_include_framerate", "true")
	uri.RawQuery = params.Encode()
	source := nativeVODSource{Playlist: uri.String(), Title: "Twitch VOD " + id.ID, Channel: "Twitch"}
	query := `query JeyvoVOD($id: ID!) { video(id:$id) { title lengthSeconds createdAt owner { login displayName } } }`
	b, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"id": id.ID}})
	if metadata, e := loadJSON(ctx, client, "POST", twitchGQL, id.URL, b, headers); e == nil {
		var o struct {
			Data struct {
				Video *struct {
					Title     string `json:"title"`
					CreatedAt string `json:"createdAt"`
					Owner     *struct {
						Login   string `json:"login"`
						Display string `json:"displayName"`
					} `json:"owner"`
				} `json:"video"`
			} `json:"data"`
		}
		raw, _ = json.Marshal(metadata)
		if json.Unmarshal(raw, &o) == nil && o.Data.Video != nil {
			if o.Data.Video.Title != "" {
				source.Title = o.Data.Video.Title
			}
			if o.Data.Video.Owner != nil {
				source.Channel = firstNonempty(firstNonempty(o.Data.Video.Owner.Display, o.Data.Video.Owner.Login), source.Channel)
				source.Login = canonicalLogin(o.Data.Video.Owner.Login)
			}
			if t, e := time.Parse(time.RFC3339Nano, o.Data.Video.CreatedAt); e == nil {
				source.Started = t
			}
		}
	}
	return source, nil
}
func nativeKickVODSource(ctx context.Context, client *http.Client, id vodIdentity) (nativeVODSource, error) {
	// The Kick website exposes the same VOD source URL used by its own viewer.
	// This is unofficial and may change; no Cloudflare circumvention is attempted.
	endpoint := "https://kick.com/api/v1/video/" + id.ID
	obj, err := loadJSON(ctx, client, "GET", endpoint, id.URL, nil, nil)
	if err != nil {
		return nativeVODSource{}, fmt.Errorf("Kick VOD: %w", err)
	}
	var data struct {
		Source     string `json:"source"`
		CreatedAt  string `json:"created_at"`
		Livestream struct {
			Title string `json:"session_title"`
			Slug  string `json:"slug"`
		} `json:"livestream"`
		Channel struct {
			Slug string `json:"slug"`
		} `json:"channel"`
	}
	raw, _ := json.Marshal(obj)
	if json.Unmarshal(raw, &data) != nil || data.Source == "" {
		return nativeVODSource{}, errors.New("Kick не предоставил ссылку на архив")
	}
	if err = validateNativeMediaURL(data.Source); err != nil {
		return nativeVODSource{}, err
	}
	name := firstNonempty(firstNonempty(data.Livestream.Title, data.Livestream.Slug), "Kick VOD "+id.ID)
	source := nativeVODSource{Playlist: data.Source, Title: name, Channel: firstNonempty(data.Channel.Slug, id.Channel), Login: canonicalLogin(firstNonempty(data.Channel.Slug, id.Channel))}
	if t, e := time.Parse(time.RFC3339Nano, data.CreatedAt); e == nil {
		source.Started = t
	}
	return source, nil
}

func chooseNativeVODVariant(vars []Variant, quality string) (Variant, error) {
	if len(vars) == 0 {
		return Variant{}, errors.New("В HLS отсутствуют варианты качества")
	}
	variants := append([]Variant(nil), vars...)
	sort.SliceStable(variants, func(i, j int) bool {
		if variants[i].Height != variants[j].Height {
			return variants[i].Height > variants[j].Height
		}
		return variants[i].Bandwidth > variants[j].Bandwidth
	})
	maxHeight := 0
	if quality != "best" {
		maxHeight, _ = strconv.Atoi(quality)
	}
	for _, v := range variants {
		// The native MP4 muxer supports H.264, not arbitrary AV1/HEVC VOD tracks.
		codecs := strings.ToLower(v.Codecs)
		if codecs != "" && !strings.Contains(codecs, "avc1") && !strings.Contains(codecs, "avc3") {
			continue
		}
		if maxHeight == 0 || (v.Height > 0 && v.Height <= maxHeight) {
			return v, nil
		}
	}
	return Variant{}, errors.New("Не найден вариант H.264 в выбранном разрешении")
}

var errVODUnfinished = errors.New("VOD пока не завершён: отсутствует EXT-X-ENDLIST")

func nativeResolveVODPlaylist(ctx context.Context, client *http.Client, source nativeVODSource, quality, referer string) (string, Playlist, error) {
	target := source.Playlist
	for i := 0; i < 4; i++ {
		if err := validateNativeMediaURL(target); err != nil {
			return "", Playlist{}, err
		}
		bytes, err := getManifestWithRetry(ctx, client, target, referer)
		if err != nil {
			return "", Playlist{}, err
		}
		p, err := parsePlaylist(bytes, target)
		if err != nil {
			return "", Playlist{}, err
		}
		if !p.Master {
			if len(p.Segments) == 0 {
				return "", Playlist{}, errors.New("Архив HLS пуст")
			}
			if !p.EndList {
				return "", Playlist{}, errVODUnfinished
			}
			if len(p.Segments) > 130000 {
				return "", Playlist{}, errors.New("Архив превышает ограничение на количество сегментов")
			}
			return target, p, nil
		}
		variant, e := chooseNativeVODVariant(p.Variants, quality)
		if e != nil {
			return "", Playlist{}, e
		}
		if variant.AudioGroup != "" && p.AudioGroups[variant.AudioGroup] != "" {
			return "", Playlist{}, errors.New("Архив использует раздельные аудио- и видеодорожки; импорт без потери звука в этом режиме пока недоступен")
		}
		target = variant.URL
	}
	return "", Playlist{}, errors.New("Слишком глубокая вложенность HLS")
}

type vodSegmentCheckpoint struct {
	Signature      string     `json:"signature,omitempty"`
	Cuts           []int64    `json:"cuts,omitempty"`
	Missing        []int      `json:"missing,omitempty"`
	MissingSeconds float64    `json:"missing_seconds,omitempty"`
	Platform       string     `json:"platform"`
	VOD            string     `json:"vod"`
	Quality        string     `json:"quality"`
	Count          int        `json:"count"`
	Bytes          int64      `json:"bytes"`
	Format         string     `json:"format"`
	Map            string     `json:"map,omitempty"`
	MapRange       *ByteRange `json:"map_range,omitempty"`
	// A digest lets an expired CDN init URL be renewed without treating
	// identical fMP4 initialization bytes as a codec discontinuity.
	MapHash string `json:"map_sha256,omitempty"`
}

// Large VODs may contain thousands of HLS segments. A Sync after every
// segment can dominate download time on Windows and network drives. The
// checkpoint always follows a Sync, so a crash only re-fetches the small
// uncommitted tail (at most seven segments). Short downloads preserve the
// historical per-segment checkpoint behavior.
func vodCheckpointInterval(totalSegments int) int {
	if totalSegments > 64 {
		return 8
	}
	return 1
}

func nativeCheckpointRead(path string) (vodSegmentCheckpoint, error) {
	var saved vodSegmentCheckpoint
	b, e := os.ReadFile(path)
	if e != nil {
		return saved, e
	}
	if len(b) > 8<<20 {
		return saved, errors.New("Повреждён контрольный файл")
	}
	e = json.Unmarshal(b, &saved)
	return saved, e
}
func nativeCheckpointWrite(path string, value vodSegmentCheckpoint) error {
	raw, e := json.Marshal(value)
	if e != nil {
		return e
	}
	temp := path + ".tmp"
	if e = os.WriteFile(temp, raw, 0600); e != nil {
		return e
	}
	return os.Rename(temp, path)
}
func nativeFetchHLS(ctx context.Context, client *http.Client, job jobs.Job, id vodIdentity, quality, playlistURL string, p Playlist, folder string, minFreeGB int, progress func(Progress)) (string, float64, error) {
	// Download sequentially to preserve TS time continuity. A committed count +
	// byte offset lets a crashed task discard a torn tail and resume exactly at
	// the next segment; stored URLs are never reused after token expiry.
	var duration float64
	for _, seg := range p.Segments {
		if seg.Duration > 0 && seg.Duration < 1000 {
			duration += seg.Duration
		}
	}
	format := "ts"
	if p.Segments[0].Map != nil {
		format = "mp4"
	}
	stage := filepath.Join(folder, ".jeyvo-vod-"+job.ID+"."+format+".partial")
	checkpointPath := stage + ".checkpoint.json"
	saved := vodSegmentCheckpoint{Platform: id.Platform, VOD: id.ID, Quality: quality, Format: format}
	if old, e := nativeCheckpointRead(checkpointPath); e == nil {
		if old.Platform != id.Platform || old.VOD != id.ID || old.Quality != quality || old.Format != format || old.Count < 0 || old.Count > len(p.Segments) || old.Bytes < 0 {
			return "", duration, errors.New("Контрольный файл другого VOD — повторная загрузка отменена")
		}
		saved = old
		if saved.Bytes == 0 && len(saved.Missing) > 0 {
			saved.Count = 0
			saved.Missing = nil
			saved.MissingSeconds = 0
		}
	}
	// A prior run may already have moved the complete stream into a stable
	// .ts/.mp4 source before crashing during remux/verification.
	complete := strings.TrimSuffix(stage, ".partial")
	if saved.Count == len(p.Segments) && saved.Count > 0 {
		if st, e := os.Lstat(complete); e == nil && st.Mode().IsRegular() && st.Size() == saved.Bytes {
			return complete, duration, nil
		}
	}
	f, e := os.OpenFile(stage, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return "", duration, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return "", duration, e
	}
	if st.Size() < saved.Bytes {
		return "", duration, errors.New("Частично скачанный файл меньше контрольной точки")
	}
	if e = f.Truncate(saved.Bytes); e != nil {
		return "", duration, e
	}
	if _, e = f.Seek(saved.Bytes, 0); e != nil {
		return "", duration, e
	}
	start := time.Now()
	currentMap := saved.Map
	lastCommitted := saved.Count
	checkpoint := func() error {
		if saved.Count == lastCommitted {
			return nil
		}
		if err := f.Sync(); err != nil {
			return err
		}
		if err := nativeCheckpointWrite(checkpointPath, saved); err != nil {
			return err
		}
		lastCommitted = saved.Count
		return nil
	}
	// On cancellation or an upstream failure, persist each complete segment
	// still in the pending checkpoint group before closing the file. A sudden
	// crash can lose only the noncommitted group, never corrupt the checkpoint.
	defer func() { _ = checkpoint() }()
	checkpointEvery := vodCheckpointInterval(len(p.Segments))
	startCount := saved.Count
	for i := saved.Count; i < len(p.Segments); i++ {
		if err := ctx.Err(); err != nil {
			return "", duration, err
		}
		// Respect the disk reserve configured for live recording. Checking
		// periodically avoids filling the volume during a multi-hour VOD import.
		if i == saved.Count || i%16 == 0 {
			if err := requireDiskSpace(folder, minFreeGB, availableDiskSpace); err != nil {
				return "", duration, err
			}
		}
		seg := p.Segments[i]
		if format == "ts" && seg.Map != nil || format == "mp4" && seg.Map == nil {
			return "", duration, errors.New("Тип сегментов изменился в ходе VOD")
		}
		if seg.Key.Method != "" && seg.Key.Method != "NONE" && seg.Key.Method != "AES-128" {
			return "", duration, errors.New("Защищённый DRM HLS не поддерживается")
		}
		for _, uri := range []string{seg.URL, seg.Key.URI} {
			if uri != "" {
				if e := validateNativeMediaURL(uri); e != nil {
					return "", duration, e
				}
			}
		}
		if seg.Map != nil {
			if e := validateNativeMediaURL(seg.Map.URI); e != nil {
				return "", duration, e
			}
		}
		if seg.Map != nil && (currentMap == "" || !sameHLSMap(MapInfo{URI: currentMap, Range: saved.MapRange}, *seg.Map)) {
			init, initErr := getBytes(ctx, client, seg.Map.URI, id.URL, seg.Map.Range, liveDVRMaxInitBytes)
			if initErr != nil {
				return "", duration, initErr
			}
			if len(init) == 0 {
				return "", duration, errors.New("Пустой fMP4 init")
			}
			fingerprint := sha256.Sum256(init)
			fingerprintText := hex.EncodeToString(fingerprint[:])
			if currentMap != "" {
				// Old checkpoints without a digest cannot prove identity: do
				// not reinterpret pre-upgrade downloads based on URL alone.
				if saved.MapHash == "" || saved.MapHash != fingerprintText {
					return "", duration, errors.New("У VOD изменились данные fMP4 init (или их нельзя проверить по старому checkpoint); требуется раздельная сборка")
				}
			} else {
				if err := writeAll(f, init); err != nil {
					return "", duration, err
				}
				saved.Bytes += int64(len(init))
				saved.MapHash = fingerprintText
			}
			currentMap = seg.Map.URI
			saved.MapRange = copyHLSMap(seg.Map).Range
		}
		var data []byte
		var unavailable bool
		for attempt := range 4 {
			data, e = getSegmentWithRetry(ctx, client, seg, id.URL, nil)
			var status *hlsHTTPError
			unavailable = errors.Is(e, io.ErrUnexpectedEOF) || (errors.As(e, &status) && (status.Code == http.StatusNotFound || status.Code == http.StatusGone))
			if e == nil {
				data, e = decryptSegment(ctx, client, seg, id.URL, data)
			}
			if e == nil && len(data) == 0 {
				e = fmt.Errorf("%w: пустой видеосегмент", errCorruptSegment)
			}
			if e == nil && format == "ts" {
				e = validateTransportSegment(data)
			}
			if e == nil {
				break
			}
			if attempt == 3 || ctx.Err() != nil {
				if ctx.Err() == nil && id.Platform == "twitch" && format == "ts" && (unavailable || errors.Is(e, errCorruptSegment)) {
					break
				}
				return "", duration, fmt.Errorf("Сегмент %d/%d: %w", i+1, len(p.Segments), e)
			}
			if !sleepContext(ctx, time.Duration(attempt+1)*time.Second) {
				return "", duration, ctx.Err()
			}
		}
		if e != nil {
			// Never commit a completely empty archive. Keep the final segment
			// retryable on resume if none of its predecessors were readable.
			if saved.Bytes == 0 && i == len(p.Segments)-1 {
				return "", duration, fmt.Errorf("нет доступных сегментов VOD: %w", e)
			}
			saved.Missing = append(saved.Missing, i+1)
			if seg.Duration > 0 && seg.Duration < 1000 {
				saved.MissingSeconds += seg.Duration
			}
			saved.Count = i + 1
			if err := checkpoint(); err != nil {
				return "", duration, err
			}
			continue
		}
		var signature string
		if format == "ts" {
			signature = media.TSSegmentSignature(data)
		}
		if n, e := f.Write(data); e != nil || n != len(data) {
			return "", duration, fmt.Errorf("Запись HLS: %w", firstWriteError(e, n, len(data)))
		}
		if format == "ts" {
			gap := len(saved.Missing) > 0 && saved.Missing[len(saved.Missing)-1] == i
			changed := signature != "" && saved.Signature != "" && signature != saved.Signature
			if saved.Bytes > 0 && (gap || seg.Discontinuity || changed) {
				saved.Cuts = append(saved.Cuts, saved.Bytes)
				saved.Signature = ""
			}
			if signature != "" {
				saved.Signature = signature
			}
		}
		saved.Count = i + 1
		saved.Bytes += int64(len(data))
		saved.Map = currentMap
		if saved.Count%checkpointEvery == 0 || saved.Count == len(p.Segments) {
			if e = checkpoint(); e != nil {
				return "", duration, e
			}
		}
		if progress != nil {
			elapsed := time.Since(start).Seconds()
			processed := float64(i+1) / float64(len(p.Segments))
			eta := float64(0)
			// A resumed VOD has already committed earlier segments. ETA must use
			// only segments transferred by the current process, not their total.
			transferred := i + 1 - startCount
			if transferred > 0 && elapsed > 0 {
				eta = elapsed / float64(transferred) * float64(len(p.Segments)-i-1)
			}
			progress(Progress{Variant: "Загрузка VOD (Go)", Stage: fmt.Sprintf("Сегменты %d/%d", i+1, len(p.Segments)), Percent: math.Min(80, processed*80), Bytes: saved.Bytes, DurationSeconds: duration, ETASeconds: eta, UpdatedAt: time.Now().UTC()})
		}
	}
	if err := checkpoint(); err != nil {
		return "", duration, err
	}
	return stage, duration, nil
}

// Never make optional FFmpeg/FFprobe a prerequisite for *downloading*. Mark
// results as basic if real frame seeks could not be tested.
func verifyNativeImportedMP4(ctx context.Context, path string) (mediaverify.Result, error) {
	vr, err := mediaverify.Verify(ctx, path, 0)
	if err != nil || vr.Status == "failed" {
		if ctx.Err() != nil {
			return vr, ctx.Err()
		}
		// A broken/slow optional FFprobe must not turn a successfully muxed
		// native MP4 into a failed DOWNLOAD. Recheck the native MP4 boxes and
		// retain a BASIC result requiring an explicit later frame check.
		if structureErr := mediaverify.Native(path); structureErr != nil {
			return vr, fmt.Errorf("Структура собранного MP4: %w", structureErr)
		}
		vr = mediaverify.Result{Status: "basic", CheckedAt: time.Now().UTC(), Warning: "Проверена структура MP4; внешняя проверка метаданных/кадров недоступна или завершилась ошибкой"}
	}
	if vr.Status == "verified" {
		if vr.SeekChecks, err = mediaverify.VerifySeek(ctx, path, vr.DurationSeconds); err != nil {
			if errors.Is(err, mediaverify.ErrSeekCheckUnavailable) {
				vr.Status = "basic"
				vr.Warning = "MP4 проверен по контейнеру и метаданным; проверка кадров не выполнялась (FFmpeg не установлен)"
			} else {
				return vr, fmt.Errorf("MP4 не прошёл проверку перемотки: %w", err)
			}
		} else {
			vr.Warning = "Проверены структура MP4, метаданные и контрольные перемотки"
		}
	}
	// QuickTime compatibility is NOT established by MP4 boxes or FFprobe
	// metadata. When FFmpeg is available, prove all frames decode and the
	// resulting H.264/AAC stream has a common Apple playback envelope.
	if _, findErr := locateFFmpeg(); findErr == nil {
		if vr.Status != "verified" {
			return vr, errors.New("VOD без полной проверки кадров нельзя считать готовым при доступном FFmpeg")
		}
		if err := mediaverify.VerifyDeep(ctx, path); err != nil {
			return vr, fmt.Errorf("VOD повреждён при декодировании: %w (исходник сохранён)", err)
		}
		if err := mediaverify.VerifyAppleCodecEnvelope(ctx, path); err != nil {
			return vr, fmt.Errorf("VOD несовместим с типичным профилем QuickTime: %w", err)
		}
		vr.DeepVerified = true
		vr.Warning = "Полное декодирование FFmpeg и профиль H.264/AAC для QuickTime проверены; воспроизведение на Mac требует проверки на устройстве"
	} else {
		vr.Status = "basic"
		vr.Warning = "FFmpeg отсутствует: контейнер проверен частично; совместимость с QuickTime и целостность всех кадров НЕ подтверждены"
	}
	return vr, nil
}

func firstWriteError(err error, n, expected int) error {
	if err != nil {
		return err
	}
	if n != expected {
		return errors.New("неполная запись на диск")
	}
	return errors.New("ошибка записи")
}

// Interrupted native muxes leave their temporary output behind if the
// process crashes before the muxer's deferred cleanup runs. Only remove the
// known temp file for this exact job; never touch a published MP4 or source.
func removeStaleNativeMuxTemp(stageDest string, fragmented bool) error {
	suffix := ".remux.part"
	if fragmented {
		suffix = ".joining.part"
	}
	path := stageDest + suffix
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errors.New("Временный файл сборки имеет небезопасный тип")
	}
	return os.Remove(path)
}

// Source bytes, not FFmpeg's nonexistent FPS, measure the native remux pass.
// Percentages reserve time for container publication, optional verification
// and chat import; remux progress can never claim 100% before those steps.
func nativeMuxProgress(done, total int64, elapsed time.Duration, videoSeconds float64) Progress {
	if done < 0 {
		done = 0
	}
	if total < 0 {
		total = 0
	}
	if done > total {
		done = total
	}
	fraction := 0.0
	if total > 0 {
		fraction = float64(done) / float64(total)
	}
	seconds := elapsed.Seconds()
	var speed string
	var eta float64
	if seconds > 0 && done > 0 {
		megabytesPerSecond := float64(done) / seconds / (1024 * 1024)
		speed = fmt.Sprintf("%.1f МиБ/с", megabytesPerSecond)
		if fraction < 1 {
			eta = math.Min(7*24*3600, seconds*(float64(total-done)/float64(done)))
		}
	}
	return Progress{Variant: "Сборка MP4 (Go)", Stage: fmt.Sprintf("Пересборка контейнера: %.0f%% исходника", 100*fraction),
		Percent: 80 + fraction*15, Bytes: done, DurationSeconds: videoSeconds,
		ElapsedSeconds: seconds, ETASeconds: eta, Speed: speed, Mode: "copy", UpdatedAt: time.Now().UTC()}
}

func (m *Manager) nativeImportVODVideo(ctx context.Context, job jobs.Job, request vodImportRequest, id vodIdentity) (Record, error) {
	if err := ensureNativeDir(request.Root); err != nil {
		return Record{}, err
	}
	folder := filepath.Join(request.Root, "Импорт VOD", id.Platform)
	if err := ensureNativeDir(folder); err != nil {
		return Record{}, err
	}
	c := nativeVODClient(m.client)
	m.setJobProgress(job.ID, Progress{Variant: "Импорт VOD (Go)", Stage: "Получение доступа к архиву", UpdatedAt: time.Now().UTC()})
	var source nativeVODSource
	var err error
	if id.Platform == "twitch" {
		source, err = nativeTwitchVODSource(ctx, c, id)
	} else {
		source, err = nativeKickVODSource(ctx, c, id)
	}
	if err != nil {
		return Record{}, err
	}
	mediaURL, playlist, err := nativeResolveVODPlaylist(ctx, c, source, request.Quality, id.URL)
	if err != nil {
		return Record{}, err
	}
	_ = mediaURL // The parsed media segments already carry absolute, validated URLs.
	dest := filepath.Join(folder, id.Platform+"-"+id.ID+"-"+job.ID+".mp4")
	stageDest := dest + ".building.mp4"
	stage := ""
	manifestDuration := float64(0)
	// If the process crashed after publishing MP4 but before storing its record,
	// do not download again. Recover the finished MP4 alongside its retained
	// original source and register it after checking the native container.
	if stat, e := os.Lstat(dest); e == nil {
		if !stat.Mode().IsRegular() {
			return Record{}, errors.New("Конечный файл импорта имеет небезопасный тип")
		}
		format := "ts"
		if playlist.Segments[0].Map != nil {
			format = "mp4"
		}
		stage = filepath.Join(folder, ".jeyvo-vod-"+job.ID+"."+format)
		if original, e := os.Lstat(stage); e != nil || !original.Mode().IsRegular() {
			return Record{}, errors.New("Для восстановления опубликованного MP4 не найден сохранённый исходник")
		}
		for _, seg := range playlist.Segments {
			if seg.Duration > 0 && seg.Duration < 1000 {
				manifestDuration += seg.Duration
			}
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return Record{}, e
	} else {
		stage, manifestDuration, err = nativeFetchHLS(ctx, c, job, id, request.Quality, mediaURL, playlist, folder, m.store.read().Settings.MinFreeGB, func(p Progress) { m.setJobProgress(job.ID, p) })
		if err != nil {
			return Record{}, err
		}
	}
	// Finish downloading before the file is ever advertised. The original TS
	// or fMP4 is retained even if remux or process recovery fails.
	if strings.HasSuffix(stage, ".partial") {
		src := strings.TrimSuffix(stage, ".partial")
		if _, e := os.Lstat(src); e == nil {
			return Record{}, errors.New("Существующий исходник импорта нельзя перезаписать")
		} else if !errors.Is(e, os.ErrNotExist) {
			return Record{}, e
		}
		if err = os.Rename(stage, src); err != nil {
			return Record{}, err
		}
		stage = src
	}
	cp, cpErr := nativeCheckpointRead(stage + ".partial.checkpoint.json")
	if cpErr != nil && !errors.Is(cpErr, os.ErrNotExist) {
		return Record{}, cpErr
	}
	if cp.Format == "ts" && cp.Signature == "" && len(cp.Cuts) == 0 && cp.Bytes > 0 {
		cuts, scanErr := media.FindTSCodecCuts(ctx, stage)
		if scanErr == nil && len(cuts) > 0 {
			cp.Cuts = cuts
			if err := nativeCheckpointWrite(stage+".partial.checkpoint.json", cp); err != nil {
				return Record{}, err
			}
		}
		if ctx.Err() != nil {
			return Record{}, ctx.Err()
		}
	}
	if _, destErr := os.Lstat(dest); len(cp.Cuts) > 0 && os.IsNotExist(destErr) {
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_join", "Сборка %d частей в один MP4", len(cp.Cuts)+1)
		m.setJobProgress(job.ID, Progress{Variant: "Импорт VOD", Stage: "Сборка частей в один MP4", Percent: 85, UpdatedAt: time.Now().UTC()})
		part, verified, joinErr := joinVODRanges(ctx, stage, dest, cp, m.store.read().Settings, m.hardware, func(stage string) {
			m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_join_encode", "%s", stage)
			m.setJobProgress(job.ID, Progress{Variant: "Импорт VOD", Stage: stage, Percent: 88, UpdatedAt: time.Now().UTC()})
		})
		if joinErr == nil {
			return m.registerNativeVOD(job, request, id, source, stage, dest, manifestDuration, []Part{part}, verified, cp)
		}
		if ctx.Err() != nil {
			return Record{}, ctx.Err()
		}
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "vod_split", "Единый MP4 не собран, сохраняем части отдельно. %s", redactDiagnostics(joinErr.Error()))
		files, vr, err := assembleVODParts(ctx, stage, dest, cp)
		if err != nil {
			return Record{}, err
		}
		return m.registerNativeVOD(job, request, id, source, stage, dest, manifestDuration, files, vr, cp)
	}
	// A previous run might have crashed between publishing the finished MP4
	// and adding it to the library. Adopt only this job's existing regular file;
	// NEVER overwrite it or force users to download the entire VOD again.
	assembled := stageDest
	if stat, e := os.Lstat(dest); e == nil {
		if !stat.Mode().IsRegular() {
			return Record{}, errors.New("Существующий конечный файл имеет небезопасный тип")
		}
		assembled = dest
	} else if !errors.Is(e, os.ErrNotExist) {
		return Record{}, e
	} else if stat, e := os.Lstat(stageDest); e == nil {
		if !stat.Mode().IsRegular() {
			return Record{}, errors.New("Существующий временный MP4 имеет небезопасный тип")
		}
		// This can be a complete file left just before verification on crash.
	} else if errors.Is(e, os.ErrNotExist) {
		startedMux := time.Now()
		lastJournalUpdate := startedMux
		if err := removeStaleNativeMuxTemp(stageDest, !strings.HasSuffix(stage, ".ts")); err != nil {
			return Record{}, err
		}
		m.setJobProgress(job.ID, nativeMuxProgress(0, 1, 0, manifestDuration))
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_mux_started", "Сборка MP4: стандартный FFmpeg при наличии, без перекодирования; резервный Go muxer только без FFmpeg")
		reportMux := func(done, total int64) {
			progress := nativeMuxProgress(done, total, time.Since(startedMux), manifestDuration)
			m.setJobProgress(job.ID, progress)
			if time.Since(lastJournalUpdate) >= 30*time.Second {
				lastJournalUpdate = time.Now()
				m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_mux_progress", "Сборка MP4: %.1f%% исходных байт, прочитано %.1f МиБ, скорость %s, осталось примерно %.0f сек", (progress.Percent-80)/15*100, float64(done)/(1024*1024), progress.Speed, progress.ETASeconds)
			}
		}
		// A standards-based FFmpeg MP4 muxer is the preferred compatibility
		// path, including for VOD. When FFmpeg is installed but rejects the
		// source, NEVER fall back to the own muxer: that could advertise a
		// software-decodable movie that crashes QuickTime. Keep the TS/fMP4.
		if _, available := locateFFmpeg(); available == nil {
			m.setJobProgress(job.ID, Progress{Variant: "Импорт VOD", Stage: "Совместимый MP4 через FFmpeg", Percent: 85, DurationSeconds: manifestDuration, UpdatedAt: time.Now().UTC()})
			_, err = remuxWithFFmpegCopy(ctx, []string{stage}, stageDest, "mp4")
			if err != nil {
				return Record{}, fmt.Errorf("Сборка VOD остановлена, исходный HLS сохранён: %w", err)
			}
		} else {
			// Keep the existing no-FFmpeg download capability. Such files
			// MUST remain BASIC/unverified, not QuickTime-certified.
			m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "vod_ffmpeg_missing", "FFmpeg недоступен: собственный muxer, совместимость с QuickTime НЕ проверена")
			if strings.HasSuffix(stage, ".ts") {
				_, err = remuxTSInputsProgress(ctx, []string{stage}, stageDest, "mp4", reportMux)
			} else {
				_, err = joinFragmentedMP4Progress(ctx, []string{stage}, stageDest, reportMux)
			}
			if err != nil {
				return Record{}, fmt.Errorf("Собственный MP4 muxer: %w; исходные сегменты сохранены", err)
			}
		}
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_mux_done", "Сборка MP4 завершена за %.1f секунд (без перекодирования)", time.Since(startedMux).Seconds())
	} else {
		return Record{}, e
	}
	m.setJobProgress(job.ID, Progress{Variant: "Импорт VOD (Go)", Stage: "Проверка собранного MP4", Percent: 96, DurationSeconds: manifestDuration, UpdatedAt: time.Now().UTC()})
	m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_verify_started", "Проверка MP4 после сборки началась")
	vr, err := verifyNativeImportedMP4(ctx, assembled)
	if err != nil {
		return Record{}, err
	}
	if assembled != dest {
		// Refuse a last-moment collision before publishing the final artifact.
		if _, e := os.Lstat(dest); e == nil {
			return Record{}, errors.New("Конечный MP4 уже существует; перезапись запрещена")
		} else if !errors.Is(e, os.ErrNotExist) {
			return Record{}, e
		}
		if err = os.Rename(stageDest, dest); err != nil {
			return Record{}, err
		}
	}
	st, err := os.Stat(dest)
	if err != nil {
		return Record{}, err
	}
	return m.registerNativeVOD(job, request, id, source, stage, dest, manifestDuration, []Part{{Path: dest, Bytes: st.Size(), Duration: vr.DurationSeconds}}, vr, cp)
}

func (m *Manager) registerNativeVOD(job jobs.Job, request vodImportRequest, id vodIdentity, source nativeVODSource, stage, dest string, manifestDuration float64, files []Part, vr mediaverify.Result, cp vodSegmentCheckpoint) (Record, error) {
	broadcastKnown := !source.Started.IsZero()
	started := source.Started
	if started.IsZero() {
		started = time.Now().UTC()
	}
	dur := vr.DurationSeconds
	if dur <= 0 {
		dur = max(0, manifestDuration-cp.MissingSeconds)
	}
	ended := started.Add(time.Duration(dur * float64(time.Second)))
	stem := strings.TrimSuffix(dest, ".mp4")
	stageInfo, _ := os.Stat(stage)
	originalBytes := int64(0)
	if stageInfo != nil {
		originalBytes = stageInfo.Size()
	}
	rec := Record{ID: job.RecordID, RecordingsRoot: request.Root, Name: safeName(source.Channel, 56), Title: source.Title, Platform: id.Platform, Status: "done", Reason: "Импортирован из HLS VOD", StartedAt: started, EndedAt: &ended, DurationSeconds: dur, Files: files, SourceFiles: []Part{{Path: stage, Bytes: originalBytes, Duration: manifestDuration}}, OutputStem: stem, ChatFile: stem + ".chat.jsonl", Verification: vr, ImportSourceURL: id.URL, ImportVODID: id.ID, ImportChannelLogin: source.Login, ImportBroadcastKnown: &broadcastKnown, ImportChatStatus: "not_requested"}
	for _, part := range files {
		rec.Bytes += part.Bytes
	}
	if len(files) > 1 {
		rec.Reason = fmt.Sprintf("Импорт VOD разделён на %d частей из-за разрывов или смены кодека", len(files))
	} else {
		rec.Files[0].Duration = dur
	}
	if len(cp.Missing) > 0 {
		rec.MissingSegments = uint64(len(cp.Missing))
		rec.RecoveryPartial = true
		rec.CaptureEndState = "incomplete"
		rec.Reason += fmt.Sprintf(". Пропущено сегментов: %d", len(cp.Missing))
		if cp.MissingSeconds > 0 {
			rec.Reason += fmt.Sprintf(" (%.1f с по плейлисту)", cp.MissingSeconds)
		}
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "vod_segments_missing", "%s. Первые номера: %v", rec.Reason, cp.Missing[:min(20, len(cp.Missing))])
	}
	if err := m.store.addRecord(rec); err != nil {
		return Record{}, err
	}
	// Only delete checkpoint; keep original downloaded stream in SourceFiles so
	// the local MP4 can be reconstructed if it fails months later.
	_ = os.Remove(strings.TrimSuffix(stage, ".partial") + ".partial.checkpoint.json")
	m.logJobDiagnostic("info", "processing", rec.ID, job.ID, "vod_video_done", "%s VOD %s сохранён собственным Go HLS/MP4 загрузчиком", id.Platform, id.ID)
	return rec, nil
}

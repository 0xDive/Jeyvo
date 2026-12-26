package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/postprocess"
)

// A repair uses committed byte ranges, never a guess based on a missing count.
type fillGap struct {
	before, after captureTimelineSegment
	start, end    time.Time
}

func (g fillGap) seconds() float64 { return g.end.Sub(g.start).Seconds() }

func fillIndex(rec Record, root string) ([]captureTimelineSegment, []fillGap, error) {
	path, err := validateDeletePath(captureTimelinePath(rec), root)
	if err != nil {
		return nil, nil, fmt.Errorf("нет доступной карты HLS: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > captureTimelineMaxBytes {
		return nil, nil, errors.New("неверный индекс захвата")
	}
	scanner := bufio.NewScanner(io.LimitReader(f, st.Size()))
	var entries []captureTimelineSegment
	var gaps []fillGap
	var missing uint64
	var offset int64
	part := 1
	var duration float64
	for scanner.Scan() {
		var e captureTimelineSegment
		if len(entries) >= captureTimelineMaxSegments || json.Unmarshal(scanner.Bytes(), &e) != nil || !validTimelineSegment(e) || e.Container != "ts" {
			return nil, nil, errors.New("требуется карта сегментов MPEG-TS")
		}
		if len(entries) > 0 && e.Part == part+1 {
			part++
			offset = 0
		}
		if e.Part != part || e.ByteOffset != offset || e.ByteLength <= 0 || e.ByteLength > maxSegmentBytes || e.ByteLength%188 != 0 || math.Abs(e.MediaStart-duration) > .05 {
			return nil, nil, errors.New("границы сегментов TS не совпадают с картой захвата")
		}
		if e.Missing > 0 {
			if len(entries) == 0 || e.FilteredAds != 0 || e.ProgramDate == nil || entries[len(entries)-1].ProgramDate == nil {
				return nil, nil, errors.New("нет надёжных границ пропуска или рядом вырезана реклама")
			}
			prev := entries[len(entries)-1]
			g := fillGap{prev, e, prev.ProgramDate.Add(time.Duration(prev.Duration * 1e9)), *e.ProgramDate}
			if g.seconds() < .25 || g.seconds() > 1800 || len(gaps) >= 64 {
				return nil, nil, errors.New("неоднозначный или слишком большой пропуск")
			}
			gaps = append(gaps, g)
			missing += e.Missing
		}
		entries = append(entries, e)
		offset += e.ByteLength
		duration += e.Duration
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	if len(gaps) == 0 || missing != rec.MissingSegments {
		return nil, nil, errors.New("журнал HLS не подтверждает все пропуски")
	}
	return entries, gaps, nil
}

func twitchArchive(input string) (vodIdentity, error) {
	input = strings.TrimSpace(input)
	if twitchVODPath.MatchString("/videos/" + input) {
		input = "https://www.twitch.tv/videos/" + input
	}
	id, err := parseVODURL(input)
	if err != nil || id.Platform != "twitch" {
		return vodIdentity{}, errors.New("укажите номер или ссылку Twitch VOD")
	}
	return id, nil
}

var errArchivePending = errors.New("завершённый VOD за время пропуска не найден, повторите позже или укажите ссылку")

func (m *Manager) scheduleFill(rec Record) {
	if rec.MissingSegments == 0 || !strings.EqualFold(rec.Platform, "twitch") || rec.TwitchLogin == "" || rec.ImportVODID != "" {
		return
	}
	settings := m.store.read().Settings
	if !settings.AutoFillVOD || m.queue == nil {
		return
	}
	if _, err := fillSources(rec, rootForRecord(rec, settings)); err != nil {
		return
	}
	body, _ := json.Marshal(map[string]any{"encoder": "auto", "vod": "auto", "profile": settings.EncodeProfile, "hardware_decode": settings.HardwareDecode})
	_, err := m.queue.Enqueue(jobs.Job{ID: "fill_" + rec.ID, RecordID: rec.ID, Kind: jobs.Repair, Body: string(body), Due: time.Now().Add(2 * time.Minute)})
	if err != nil {
		m.logEvent("warning", "Не удалось поставить восстановление из VOD в очередь: %s", shortError(err))
	}
}

func findArchive(ctx context.Context, c *http.Client, login string, g fillGap) (vodIdentity, error) {
	query := "query ArchiveForGap($login:String!){user(login:$login){videos(first:30,type:ARCHIVE){edges{node{id createdAt lengthSeconds}}}}}"
	body, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]string{"login": login}})
	obj, err := loadJSON(ctx, c, "POST", twitchGQL, "https://www.twitch.tv/"+login, body, map[string]string{"Client-Id": twitchClientID})
	if err != nil {
		return vodIdentity{}, errors.New("поиск VOD недоступен, укажите ссылку вручную")
	}
	var data struct {
		Data struct {
			User struct {
				Videos struct {
					Edges []struct {
						Node struct {
							ID            string
							CreatedAt     time.Time
							LengthSeconds int
						}
					}
				}
			}
		}
	}
	raw, _ := json.Marshal(obj)
	if json.Unmarshal(raw, &data) == nil {
		for _, edge := range data.Data.User.Videos.Edges {
			n := edge.Node
			if !g.start.Before(n.CreatedAt) && !g.end.After(n.CreatedAt.Add(time.Duration(n.LengthSeconds)*time.Second)) {
				return twitchArchive(n.ID)
			}
		}
	}
	return vodIdentity{}, errArchivePending
}

func fillSources(rec Record, root string) ([]string, error) {
	// SourceFiles is the preserved capture. Files may also contain a working
	// copy or a remux of the same capture.
	parts := rec.SourceFiles
	if len(parts) == 0 {
		parts = rec.Files
	}
	var paths []string
	for _, p := range parts {
		if !strings.EqualFold(filepath.Ext(p.Path), ".ts") {
			continue
		}
		safe, err := validateDeletePath(p.Path, root)
		if err != nil {
			return nil, err
		}
		paths = append(paths, safe)
	}
	if len(paths) == 0 || len(paths) > 128 {
		return nil, errors.New("для восстановления требуется от 1 до 128 сохранённых TS-частей эфира")
	}
	return paths, nil
}

// Preserve complete parts in place. Only a gap inside a part requires
// materializing byte ranges in the private working directory.
func spliceVOD(ctx context.Context, files []*os.File, info []os.FileInfo, gaps []fillGap, patches []string, dir string) ([]string, error) {
	var paths []string
	gap := 0
	for i, file := range files {
		var from int64
		addRange := func(end int64) error {
			if end == from {
				return nil
			}
			path := file.Name()
			if from != 0 || end != info[i].Size() {
				path = filepath.Join(dir, fmt.Sprintf("part-%d-%d.ts", i, from))
				if err := writeVODRange(ctx, file, from, end, path); err != nil {
					return err
				}
			}
			paths = append(paths, path)
			from = end
			return nil
		}
		for gap < len(gaps) && gaps[gap].after.Part == i+1 {
			if err := addRange(gaps[gap].after.ByteOffset); err != nil {
				return nil, err
			}
			paths = append(paths, patches[gap])
			gap++
		}
		if err := addRange(info[i].Size()); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

func (m *Manager) fillFromVOD(ctx context.Context, job jobs.Job, rec Record, settings Settings, input string) error {
	if !strings.EqualFold(rec.Platform, "twitch") || rec.ImportVODID != "" || rec.MissingSegments == 0 || rec.TwitchLogin == "" {
		return errors.New("нужна запись Twitch с пропусками и известным каналом")
	}
	root := rootForRecord(rec, settings)
	src, err := fillSources(rec, root)
	if err != nil {
		return err
	}
	entries, gaps, err := fillIndex(rec, root)
	if err != nil {
		return err
	}
	last := entries[len(entries)-1]
	if last.Part != len(src) {
		return errors.New("число исходных TS не соответствует журналу HLS")
	}
	sizes := make([]int64, len(src))
	for _, e := range entries {
		sizes[e.Part-1] = e.ByteOffset + e.ByteLength
	}
	files := make([]*os.File, len(src))
	info := make([]os.FileInfo, len(src))
	required := append([]string(nil), src...)
	for i, path := range src {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer file.Close()
		st, err := file.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() != sizes[i] {
			return fmt.Errorf("исходный TS №%d не соответствует журналу HLS", i+1)
		}
		files[i], info[i] = file, st
		for _, g := range gaps {
			if g.after.Part == i+1 && g.after.ByteOffset > 0 {
				required = append(required, path)
				break
			}
		}
	}
	if _, err = locateFFmpeg(); err != nil {
		return err
	}
	client := nativeVODClient(m.client)
	defer client.CloseIdleConnections()
	login := canonicalLogin(rec.TwitchLogin)
	var id vodIdentity
	if input == "auto" {
		id, err = findArchive(ctx, client, login, gaps[0])
	} else {
		id, err = twitchArchive(input)
	}
	if err != nil {
		return err
	}
	stem := rec.OutputStem + " - VOD " + id.ID
	if _, err := os.Lstat(stem + ".mp4"); err == nil {
		return errors.New("восстановленная копия уже существует")
	} else if !os.IsNotExist(err) {
		return err
	}
	vod, err := nativeTwitchVODSource(ctx, client, id)
	if err != nil {
		return err
	}
	if vod.Login == "" || vod.Login != login {
		return errors.New("не удалось подтвердить совпадение канала VOD и записи")
	}
	_, playlist, err := nativeResolveVODPlaylist(ctx, client, vod, "best", id.URL)
	if input == "auto" && errors.Is(err, errVODUnfinished) {
		return errors.Join(errArchivePending, err)
	}
	if err != nil {
		return err
	}
	parent := filepath.Dir(rec.OutputStem)
	if err = assertNoSymlinkDirectory(parent); err != nil {
		return err
	}
	// Reserve room for both the split source and the finished movie.
	if err = ensureRemuxFreeSpace(required, rec.OutputStem, settings.MinFreeGB); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, ".jeyvo-fill-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	patches := make([]string, len(gaps))
	expected := last.MediaStart + last.Duration
	for i, g := range gaps {
		if err := ctx.Err(); err != nil {
			return err
		}
		m.setJobProgress(job.ID, Progress{Variant: "Восстановление из VOD", Stage: fmt.Sprintf("Пропуск %d из %d · %.1f с", i+1, len(gaps), g.seconds()), UpdatedAt: time.Now().UTC()})
		patch, err := fetchGap(ctx, client, id, vod, playlist, g, files, dir, i, settings)
		if err != nil {
			return fmt.Errorf("пропуск на %.1f с: %w", g.after.MediaStart, err)
		}
		patches[i] = patch
		expected += g.seconds()
	}
	// Check every gap before spending disk bandwidth on the long capture.
	paths, err := spliceVOD(ctx, files, info, gaps, patches, dir)
	if err != nil {
		return err
	}
	out := filepath.Join(dir, "result.mp4")
	if err = ensureRemuxFreeSpace(paths, out, settings.MinFreeGB); err != nil {
		return err
	}
	size, err := remuxWithFFmpegCopy(withFFmpegTimelineGuard(ctx, expected), paths, out, "mp4")
	if errors.Is(err, errJoinNeedsEncoding) && !settings.DisableJoinEncode && ctx.Err() == nil {
		size, err = encodeJoinedMP4(ctx, paths, out, settings, m.hardware, repairDecision(ctx))
	}
	if err != nil {
		return err
	}
	vr, err := verifyNativeImportedMP4(ctx, out)
	if err != nil {
		return err
	}
	if !vr.FullyDecoded() || math.Abs(vr.DurationSeconds-expected) > max(.5, float64(len(gaps))*.12) {
		return errors.New("длительность после вставки не соответствует журналу, результат отклонён")
	}
	for i, path := range src {
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(info[i], after) || info[i].Size() != after.Size() || !info[i].ModTime().Equal(after.ModTime()) {
			return errors.New("исходный файл изменился")
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	result := Record{
		ID: newID(), Name: rec.Name, Title: rec.Title + " · восстановлено из VOD",
		ChannelID: rec.ChannelID, TwitchLogin: login, Platform: rec.Platform,
		StartedAt: rec.StartedAt, EndedAt: rec.EndedAt, OutputStem: stem, RecordingsRoot: root,
		Status: "done", CaptureEndState: rec.CaptureEndState, Verification: vr,
		Bytes: size, DurationSeconds: vr.DurationSeconds, RecoveredSegments: rec.MissingSegments,
		Reason: fmt.Sprintf("Twitch VOD %s · устранено разрывов — %d (%.1f с). Исходная запись сохранена", id.ID, len(gaps), expected-last.MediaStart-last.Duration),
		Files:  []Part{{Path: stem + ".mp4", Bytes: size, Duration: vr.DurationSeconds}},
	}
	if rec.CaptureEndState == "incomplete" && rec.Reason == fmt.Sprintf("Пропущено сегментов HLS: %d", rec.MissingSegments) {
		result.CaptureEndState = "done"
	} else if rec.CaptureEndState == "incomplete" || rec.CaptureEndState == "stopped" {
		result.Status = "incomplete"
		result.Reason += ". Полнота начала и конца эфира не подтверждена"
	}
	// Derived material must never share files with the original's cleanup lifecycle.
	if err = publishFilled(ctx, m.store, rec, &result, entries, gaps, out); err != nil {
		return err
	}
	m.logJobDiagnostic("info", "processing", rec.ID, job.ID, "vod_gaps_filled", "%s", result.Reason)
	return nil
}

func publishFilled(ctx context.Context, store *Store, original Record, result *Record, entries []captureTimelineSegment, gaps []fillGap, out string) (err error) {
	var created []string
	defer func() {
		if err != nil {
			for _, p := range created {
				_ = os.Remove(p)
			}
		}
	}()
	dest := result.Files[0].Path
	if err = os.Link(out, dest); err != nil {
		if err = postprocess.PublishRepairRename(out, dest); err != nil {
			return err
		}
	}
	created = append(created, dest)
	index := captureTimelinePath(*result)
	f, err := os.OpenFile(index, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	created = append(created, index)
	enc := json.NewEncoder(f)
	var added float64
	i := 0
	for _, e := range entries {
		if e.Missing > 0 {
			g := gaps[i]
			i++
			err = enc.Encode(captureTimelineSegment{Version: 1, Part: 1, MediaStart: e.MediaStart + added, Duration: g.seconds(), ProgramDate: &g.start})
			if err != nil {
				break
			}
			added += g.seconds()
		}
		e.Part = 1
		e.MediaStart += added
		e.Missing = 0
		e.ByteLength = 0
		e.ByteOffset = 0
		e.Container = ""
		if err = enc.Encode(e); err != nil {
			break
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if original.ChatFile != "" {
		chat, info, openErr := openRegisteredChat(original)
		if openErr == nil {
			defer chat.Close()
			result.ChatFile = result.OutputStem + ".chat.jsonl"
			dst, e := os.OpenFile(result.ChatFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return e
			}
			created = append(created, result.ChatFile)
			_, e = io.CopyN(dst, chat, info.Size())
			if err = errors.Join(e, dst.Close()); err != nil {
				return err
			}
		} else if !os.IsNotExist(openErr) {
			return openErr
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return store.addRecord(*result)
}

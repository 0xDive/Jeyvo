package app

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

const chatIndexStride = 128

// Chat replay only reads a recording's registered JSONL sidecar. The sparse
// in-memory index avoids rescanning large chats for each video seek. It never
// writes index data into the recording directory.
type chatOffset struct {
	Second float64
	Byte   int64
}
type chatReplayIndex struct {
	Size    int64
	ModTime time.Time
	Total   int
	Last    float64
	First   float64
	Minutes map[int]int
	Offsets []chatOffset
	Ordered bool
}
type ChatActivityPoint struct {
	AtSeconds int `json:"at_seconds"`
	Messages  int `json:"messages"`
}
type ChatReplaySummary struct {
	Available           bool                `json:"available"`
	TotalMessages       int                 `json:"total_messages"`
	BucketSeconds       int                 `json:"bucket_seconds"`
	DurationSeconds     float64             `json:"duration_seconds"`
	LastMessageSeconds  float64             `json:"last_message_seconds,omitempty"`
	FirstMessageSeconds float64             `json:"first_message_seconds"`
	PeakMessages        int                 `json:"peak_messages"`
	PeakAtSeconds       int                 `json:"peak_at_seconds"`
	Activity            []ChatActivityPoint `json:"activity"`
}
type ChatReplayWindow struct {
	Messages  []TwitchChatMessage `json:"messages"`
	AtSeconds float64             `json:"at_seconds"`
	Truncated bool                `json:"truncated"`
}

var replayIndexes = struct {
	sync.Mutex
	items map[string]chatReplayIndex
}{items: make(map[string]chatReplayIndex)}

func openRegisteredChat(rec Record) (*os.File, os.FileInfo, error) {
	if rec.OutputStem == "" || !filepath.IsAbs(rec.OutputStem) || rec.ChatFile == "" || rec.ChatFile != rec.OutputStem+".chat.jsonl" {
		return nil, nil, errors.New("недоступный архив чата")
	}
	info, err := os.Lstat(rec.ChatFile)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("неверный архив чата")
	}
	file, err := os.Open(rec.ChatFile)
	if err != nil {
		return nil, nil, err
	}
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		file.Close()
		return nil, nil, errors.New("архив чата изменился")
	}
	return file, openedInfo, nil
}

func (idx chatReplayIndex) unchanged(info os.FileInfo) bool {
	return idx.Size == info.Size() && idx.ModTime.Equal(info.ModTime())
}

// buildChatReplayIndex expects the caller to own the file descriptor. An
// incomplete JSON line is ignored. Index timestamps are monotonic only when
// the source JSONL is monotonic; out-of-order archives still work by falling
// back to a full bounded scan for replay windows.
func buildChatReplayIndex(file *os.File, info os.FileInfo) (chatReplayIndex, error) {
	idx := chatReplayIndex{Size: info.Size(), ModTime: info.ModTime(), Minutes: make(map[int]int), Ordered: true}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return idx, err
	}
	reader := bufio.NewReaderSize(file, 128*1024)
	var position int64
	var previous float64
	var validCount int
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) == 0 && err == io.EOF {
			break
		}
		start := position
		position += int64(len(line))
		if len(line) < 65536 && (err == nil || line[len(line)-1] == '\n') {
			var msg TwitchChatMessage
			if json.Unmarshal(line, &msg) == nil && msg.User != "" && finiteChatSecond(msg.AtSeconds) {
				second := msg.AtSeconds
				if validCount > 0 && second < previous {
					idx.Ordered = false
				}
				if validCount%chatIndexStride == 0 {
					idx.Offsets = append(idx.Offsets, chatOffset{Second: second, Byte: start})
				}
				previous = second
				if validCount == 0 || second < idx.First {
					idx.First = second
				}
				if second > idx.Last {
					idx.Last = second
				}
				minute := int(math.Floor(second / 60))
				if minute < 7*24*60 {
					idx.Minutes[minute]++
				}
				validCount++
			}
		}
		if err != nil {
			if err != io.EOF {
				return idx, err
			}
			break
		}
	}
	idx.Total = validCount
	return idx, nil
}

func finiteChatSecond(second float64) bool {
	return !math.IsNaN(second) && !math.IsInf(second, 0) && second >= 0 && second <= 7*24*3600
}

func loadChatReplayIndex(rec Record) (chatReplayIndex, error) {
	file, info, err := openRegisteredChat(rec)
	if errors.Is(err, os.ErrNotExist) {
		return chatReplayIndex{Minutes: map[int]int{}, Ordered: true}, nil
	}
	if err != nil {
		return chatReplayIndex{}, err
	}
	defer file.Close()
	replayIndexes.Lock()
	if current, ok := replayIndexes.items[rec.ChatFile]; ok && current.unchanged(info) {
		replayIndexes.Unlock()
		return current, nil
	}
	replayIndexes.Unlock()
	idx, err := buildChatReplayIndex(file, info)
	if err != nil {
		return idx, err
	}
	replayIndexes.Lock()
	if len(replayIndexes.items) >= 30 {
		replayIndexes.items = make(map[string]chatReplayIndex)
	}
	replayIndexes.items[rec.ChatFile] = idx
	replayIndexes.Unlock()
	return idx, nil
}

func recordChatSummary(rec Record) (ChatReplaySummary, error) {
	idx, err := loadChatReplayIndex(rec)
	if err != nil {
		return ChatReplaySummary{}, err
	}
	summary := ChatReplaySummary{Available: idx.Total > 0, TotalMessages: idx.Total, DurationSeconds: math.Max(rec.DurationSeconds, idx.Last), LastMessageSeconds: idx.Last, FirstMessageSeconds: idx.First, Activity: []ChatActivityPoint{}, BucketSeconds: 60}
	if !summary.Available {
		return summary, nil
	}
	// No more than 240 bins for multi-day videos. Each bin represents a real
	// time interval, not an invented or normalized viewer count.
	summary.BucketSeconds = int(math.Ceil(summary.DurationSeconds/(240*60))) * 60
	if summary.BucketSeconds < 60 {
		summary.BucketSeconds = 60
	}
	buckets := make(map[int]int)
	for minute, count := range idx.Minutes {
		buckets[minute*60/summary.BucketSeconds] += count
	}
	keys := make([]int, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		point := ChatActivityPoint{AtSeconds: k * summary.BucketSeconds, Messages: buckets[k]}
		summary.Activity = append(summary.Activity, point)
		if point.Messages > summary.PeakMessages {
			summary.PeakMessages = point.Messages
			summary.PeakAtSeconds = point.AtSeconds
		}
	}
	return summary, nil
}

func recordChatWindow(rec Record, atSeconds float64) (ChatReplayWindow, error) {
	result := ChatReplayWindow{AtSeconds: atSeconds, Messages: []TwitchChatMessage{}}
	if !finiteChatSecond(atSeconds) {
		return result, errors.New("некорректный таймкод")
	}
	idx, err := loadChatReplayIndex(rec)
	if err != nil {
		return result, err
	}
	if idx.Total == 0 {
		return result, nil
	}
	f, _, err := openRegisteredChat(rec)
	if err != nil {
		return result, err
	}
	defer f.Close()
	const historyCount, futureCount, futureSeconds = 80, 60, 90.0
	end := atSeconds + futureSeconds
	if idx.Ordered && len(idx.Offsets) > 1 {
		// A quiet chat may need many minutes of history. Include enough full
		// blocks before the block containing the seek target, regardless of age.
		const historyBlocks = (historyCount + chatIndexStride - 1) / chatIndexStride
		next := sort.Search(len(idx.Offsets), func(i int) bool { return idx.Offsets[i].Second > atSeconds })
		pos := max(0, next-1-historyBlocks)
		if _, err := f.Seek(idx.Offsets[pos].Byte, io.SeekStart); err != nil {
			return result, err
		}
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 8192), 64*1024)
	past := make([]TwitchChatMessage, 0, historyCount)
	future := make([]TwitchChatMessage, 0, futureCount)
	const maxScanned = 100000
	scanned := 0
	for scanner.Scan() {
		scanned++
		if scanned > maxScanned {
			result.Truncated = true
			break
		}
		var msg TwitchChatMessage
		if json.Unmarshal(scanner.Bytes(), &msg) != nil || msg.User == "" || !finiteChatSecond(msg.AtSeconds) {
			continue
		}
		if msg.AtSeconds > end {
			if idx.Ordered {
				break
			}
			continue
		}
		if msg.AtSeconds <= atSeconds {
			// Keep the newest messages by timestamp even for unordered archives.
			pos := len(past)
			if !idx.Ordered {
				pos = sort.Search(len(past), func(i int) bool { return past[i].AtSeconds > msg.AtSeconds })
			}
			past = slices.Insert(past, pos, msg)
			if len(past) > historyCount {
				past = past[1:]
			}
		} else if len(future) < futureCount {
			future = append(future, msg)
			if idx.Ordered && len(future) == futureCount {
				break
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return result, err
	}
	if !idx.Ordered {
		sort.SliceStable(future, func(i, j int) bool { return future[i].AtSeconds < future[j].AtSeconds })
	}
	result.Messages = append(past, future...)
	return result, nil
}

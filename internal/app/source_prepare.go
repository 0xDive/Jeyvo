package app

// Non-destructive rescue of checkpointed MPEG-TS parts. A recovery job never
// truncates, renames or removes the source .part or its .recovery metadata.
// We copy only the proven committed prefix into a separate, journalled source
// file before making it eligible for the existing FFmpeg recovery queue.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/capturestore"
	"github.com/0xDive/jeyvo/internal/jobs"
)

func mergeSourceProvenance(before, current []Part) []Part {
	merged := make([]Part, 0, len(before)+len(current))
	seen := make(map[string]bool)
	for _, part := range append(append([]Part(nil), before...), current...) {
		if part.Path != "" && !seen[part.Path] {
			merged = append(merged, part)
			seen[part.Path] = true
		}
	}
	return merged
}

// This is the one heavy-media worker that prepares sources. The original
// incomplete .part remains available even after user deletes a repaired MP4.
func (m *Manager) prepareRecoverySources(ctx context.Context, job jobs.Job) error {
	if !validSearchID(job.RecordID) {
		return errors.New("invalid record id")
	}
	state := m.store.read()
	rec, ok := findRecordByID(state.Recordings, job.RecordID)
	if !ok {
		return os.ErrNotExist
	}
	if rec.Status == "recording" || rec.Status == "finalizing" || rec.Status == "interrupted" || rec.SourceHasSeparateAudio {
		return errors.New("record is active or uses separate audio; cannot automatically prepare source")
	}
	root, err := filepath.Abs(rootForRecord(rec, state.Settings))
	if err != nil {
		return err
	}
	// When restarted after committing the new part paths, the job resumes
	// by enqueueing a repair without another copy.
	missingParts := false
	for _, part := range rec.Files {
		if strings.HasSuffix(part.Path, ".part") {
			missingParts = true
			break
		}
	}
	if missingParts {
		if len(rec.Files) == 0 || len(rec.Files) > 256 {
			return errors.New("unsupported number of source parts")
		}
		candidate := recoveryCandidate(rec, state.Settings, false)
		if !candidate.CanPrepare {
			return errors.New(candidate.Explanation)
		}
		stagedDir := filepath.Join(root, "Jeyvo recovered - "+rec.ID)
		if err = os.Mkdir(stagedDir, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		dirInfo, err := os.Lstat(stagedDir)
		if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
			return errors.New("unsafe recovery directory")
		}
		var bytesRequired uint64
		var stableBytes uint64
		cps := make(map[int]segmentCheckpoint)
		for i, part := range rec.Files {
			if !strings.HasSuffix(part.Path, ".part") {
				path, e := validateDeletePath(part.Path, root)
				if e != nil {
					return e
				}
				if !strings.EqualFold(filepath.Ext(path), ".ts") {
					return errors.New("mixed source formats cannot be prepared automatically")
				}
				st, e := os.Lstat(path)
				if e != nil {
					return e
				}
				if st.Size() < 0 || stableBytes > ^uint64(0)-uint64(st.Size()) {
					return errors.New("source size overflow")
				}
				stableBytes += uint64(st.Size())
				continue
			}
			if captureSourceExtension(part.Path) != ".ts" {
				return errors.New("automatic preparation supports TS only")
			}
			cp, e := loadSegmentCheckpoint(part.Path)
			if e != nil {
				return e
			}
			if cp.Version != 2 || cp.Bytes <= 0 {
				return errors.New("missing verified V2 checkpoint")
			}
			cps[i] = cp
			if uint64(cp.Bytes) > ^uint64(0)-bytesRequired {
				return errors.New("source size overflow")
			}
			bytesRequired += uint64(cp.Bytes)
		}
		free, e := availableDiskSpace(stagedDir)
		if e != nil {
			return e
		}
		reserve := uint64(maxInt(0, state.Settings.MinFreeGB)) << 30
		// The operation creates both a non-destructive staged TS *and* a new
		// MP4. Reserve both outputs before committing any source pointers.
		if stableBytes > ^uint64(0)-reserve || bytesRequired > (^uint64(0)-reserve-stableBytes)/2 || (bytesRequired*2+stableBytes+reserve) > free {
			return fmt.Errorf("insufficient free space for separate TS copy and subsequent MP4: TS %.2f GiB, existing parts %.2f GiB, free %.2f GiB", float64(bytesRequired)/(1<<30), float64(stableBytes)/(1<<30), float64(free)/(1<<30))
		}
		updated := append([]Part(nil), rec.Files...)
		copiedBytes := int64(0)
		lastReported := int64(-32 << 20)
		started := time.Now()
		for i, part := range rec.Files {
			if !strings.HasSuffix(part.Path, ".part") {
				path, e := validateDeletePath(part.Path, root)
				if e != nil {
					return e
				}
				if !strings.EqualFold(filepath.Ext(path), ".ts") {
					return errors.New("mixed source formats cannot be prepared automatically")
				}
				continue
			}
			cp := cps[i]
			dest := filepath.Join(stagedDir, fmt.Sprintf("source-%03d.ts", i+1))
			stage := fmt.Sprintf("Подготовка TS %d из %d", i+1, len(rec.Files))
			writeProgress := func(partBytes int64) {
				total := copiedBytes + partBytes
				if total-lastReported < (32<<20) && uint64(total) != bytesRequired {
					return
				}
				lastReported = total
				elapsed := time.Since(started).Seconds()
				p := Progress{Stage: stage, Variant: "Подтверждённая копия исходника", Mode: "native", Bytes: total, TotalBytes: int64(bytesRequired), UpdatedAt: time.Now().UTC()}
				if bytesRequired > 0 {
					p.Percent = 100 * float64(total) / float64(bytesRequired)
				}
				if elapsed > 0.5 {
					p.Speed = fmt.Sprintf("%.1f МиБ/с", float64(total)/(1<<20)/elapsed)
				}
				m.setJobProgress(job.ID, p)
			}
			writeProgress(0)
			if err = capturePartSafe(part.Path, root); err != nil {
				return err
			}
			if _, statErr := os.Lstat(dest); statErr == nil {
				if _, err = validateDeletePath(dest, root); err != nil {
					return err
				}
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return statErr
			}
			if err = capturestore.PrepareVerifiedTS(ctx, part.Path, dest, cp, writeProgress); err != nil {
				return err
			}
			copiedBytes += cp.Bytes
			writeProgress(0)
			if _, err = validateDeletePath(dest, root); err != nil {
				return err
			}
			updated[i] = Part{Path: dest, Bytes: cp.Bytes, Duration: cp.Duration, BoundaryReason: part.BoundaryReason}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Prevent a concurrent user deletion from being silently overwritten
		// after a potentially multi-gigabyte source copy.
		m.store.actionsMu.Lock()
		fresh, freshOK := findRecordByID(m.store.read().Recordings, rec.ID)
		if !freshOK || len(fresh.Files) != len(rec.Files) || fresh.Status != rec.Status {
			m.store.actionsMu.Unlock()
			return errors.New("record changed during recovery preparation")
		}
		for i := range rec.Files {
			if fresh.Files[i].Path != rec.Files[i].Path {
				m.store.actionsMu.Unlock()
				return errors.New("record sources changed during recovery preparation")
			}
		}
		rec.SourceFiles = mergeSourceProvenance(rec.SourceFiles, rec.Files)
		rec.Files = updated
		rec.Reason = strings.TrimSpace(rec.Reason + "; подтверждённые части подготовлены без изменения оригиналов")
		err = m.store.updateRecord(rec)
		m.store.actionsMu.Unlock()
		if err != nil {
			return err
		}
	} else {
		hasOriginal := false
		for _, part := range rec.SourceFiles {
			if strings.HasSuffix(part.Path, ".part") {
				hasOriginal = true
				break
			}
		}
		if !hasOriginal {
			return errors.New("record has no salvage origin; refusing unexpected repeated prepare")
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A process crash can occur after enqueue and before completing this job.
	// Existing pending repair wins and duplicates are never queued.
	for _, other := range m.queue.List() {
		if other.RecordID == rec.ID && other.ID != job.ID && other.Kind == jobs.Repair && (other.State == jobs.Pending || other.State == jobs.Paused || other.State == jobs.Running || other.State == jobs.Done) {
			return nil
		}
	}
	followID, err := uniqueMediaJobID("repair")
	if err != nil {
		return err
	}
	_, err = m.queue.Enqueue(jobs.Job{ID: followID, Kind: jobs.Repair, RecordID: rec.ID, Body: `{"encoder":"copy","profile":"balanced"}`})
	if err == nil {
		m.logJobDiagnostic("info", "processing", rec.ID, job.ID, "source_prepared", "Исходный .part сохранён; подтверждённые TS подготовлены, пересборка в очереди")
	}
	return err
}

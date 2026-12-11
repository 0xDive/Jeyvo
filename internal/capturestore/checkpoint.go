package capturestore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	mediasegments "github.com/0xDive/jeyvo/internal/segments"
	"github.com/0xDive/jeyvo/internal/tsstream"
)

// Segment checkpoints do not contain URL, OAuth, chat or notification data.
// They live within the private per-record work folder and are never served
// through the media API.
type Checkpoint struct {
	Version   int       `json:"version"`
	File      string    `json:"file"`
	Bytes     int64     `json:"bytes"`
	Duration  float64   `json:"duration"`
	Segments  int       `json:"segments"`
	Sequence  uint64    `json:"sequence"`
	Missing   uint64    `json:"missing"`
	UpdatedAt time.Time `json:"updated_at"`
	// V2 adds an end-to-end digest of the last successfully committed media
	// fragment. A byte-aligned TS prefix is not necessarily the right stream.
	LastSegmentBytes  int64  `json:"last_segment_bytes,omitempty"`
	LastSegmentSHA256 string `json:"last_segment_sha256,omitempty"`
	// Native fMP4 has an initialization prefix preceding the first media
	// fragment. Both the prefix and final committed fragment must be authentic.
	InitBytes  int64                  `json:"init_bytes,omitempty"`
	InitSHA256 string                 `json:"init_sha256,omitempty"`
	TSRewrite  *tsstream.RewriteState `json:"ts_rewrite,omitempty"`
	// Packed HLS AAC ID3 timestamps use a shared 90 kHz (33-bit) media
	// clock. The first committed clock is retained across all subsequent
	// fragments and process restarts, even though ID3 is stripped from ADTS.
	PackedAudioFirstClock *uint64 `json:"packed_aac_first_clock_90khz,omitempty"`
	PackedAudioLastClock  *uint64 `json:"packed_aac_last_clock_90khz,omitempty"`
}

func CheckpointPath(partPath string) string {
	base := strings.TrimSuffix(filepath.Base(partPath), ".part")
	return filepath.Join(filepath.Dir(partPath), ".recovery", base+".json")
}

// Save persists a checkpoint only after its media bytes have been flushed by
// the caller. The on-disk JSON layout remains compatible with earlier Jeyvo.
func Save(partPath string, part Part, segments int, sequence uint64, missing uint64, rewrite *tsstream.RewriteState, packedClock *uint64, segmentData ...[]byte) error {
	if packedClock != nil && (*packedClock >= tsstream.ClockModulo || !(strings.HasSuffix(partPath, ".aac.part") || strings.HasSuffix(partPath, ".aac"))) {
		return errors.New("invalid packed AAC clock/container")
	}
	if !tsstream.ValidRewrite(rewrite) {
		return errors.New("invalid TS rewrite checkpoint state")
	}
	path := CheckpointPath(partPath)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Never follow a user-inserted recovery-directory symlink when saving
	// private checkpoint metadata.
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("unsafe capture checkpoint directory")
	}
	cp := Checkpoint{TSRewrite: tsstream.CloneRewrite(rewrite), Version: 1, File: strings.TrimSuffix(filepath.Base(partPath), ".part"), Bytes: part.Bytes, Duration: part.Duration, Segments: segments, Sequence: sequence, Missing: missing, UpdatedAt: time.Now().UTC()}
	if strings.HasSuffix(partPath, ".aac.part") || strings.HasSuffix(partPath, ".aac") {
		if segments > 1 {
			prior, err := Load(partPath)
			if err != nil || prior.Version != 2 || prior.Segments != segments-1 || prior.Bytes != part.Bytes-int64(len(firstSegmentBytes(segmentData))) {
				return errors.New("previous AAC clock checkpoint is missing or inconsistent")
			}
			// The first clock may not be invented from a later fragment: it
			// must represent the first ADTS sample in this file.
			cp.PackedAudioFirstClock = prior.PackedAudioFirstClock
			cp.PackedAudioLastClock = prior.PackedAudioLastClock
			if prior.PackedAudioLastClock != nil && packedClock == nil {
				return errors.New("packed AAC clock disappeared mid-recording")
			}
		} else if packedClock != nil {
			first := *packedClock
			cp.PackedAudioFirstClock = &first
		}
		if packedClock != nil && cp.PackedAudioFirstClock != nil {
			last := *packedClock
			cp.PackedAudioLastClock = &last
		}
	}
	if len(segmentData) > 0 && len(segmentData[0]) > 0 {
		cp.Version = 2
		cp.LastSegmentBytes = int64(len(segmentData[0]))
		sha := sha256.Sum256(segmentData[0])
		cp.LastSegmentSHA256 = hex.EncodeToString(sha[:])
	}
	if strings.HasSuffix(partPath, ".mp4.part") && cp.Version == 2 {
		f, err := os.Open(partPath)
		if err != nil {
			return err
		}
		initLength := cp.Bytes - cp.LastSegmentBytes // exact initial EXT-X-MAP boundary
		if segments > 1 {
			prior, loadErr := Load(partPath)
			if loadErr != nil || prior.Version != 2 || prior.Bytes != cp.Bytes-cp.LastSegmentBytes {
				f.Close()
				return errors.New("previous fMP4 checkpoint is missing or inconsistent")
			}
			if err := ValidateTail(f, prior); err != nil {
				f.Close()
				return fmt.Errorf("previous fMP4 fragment no longer matches checkpoint: %w", err)
			}
			if prior.InitBytes == 0 {
				f.Close()
				return errors.New("older fMP4 checkpoint has no authenticated init; refusing unsafe append")
			}
			initLength = prior.InitBytes
		}
		cp.InitBytes, cp.InitSHA256, err = mediasegments.AuthenticatedFMP4Init(f, cp.Bytes, initLength)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return fmt.Errorf("fMP4 initialization integrity: %w", err)
		}
	}

	data, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	// Reuse the platform-specific durable replace operation. In particular,
	// Windows must replace an existing checkpoint rather than leave the old
	// cursor in place when a new HLS segment has been committed.
	return atomicfile.Write(path, data, 0600)
}

func firstSegmentBytes(parts [][]byte) []byte {
	if len(parts) == 0 {
		return nil
	}
	return parts[0]
}

func Load(partPath string) (Checkpoint, error) {
	path := CheckpointPath(partPath)
	if dir, err := os.Lstat(filepath.Dir(path)); err != nil || !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 {
		return Checkpoint{}, errors.New("unsafe capture checkpoint directory")
	}
	st, err := os.Lstat(path)
	if err != nil {
		return Checkpoint{}, err
	}
	if !st.Mode().IsRegular() || st.Size() > 4096 {
		return Checkpoint{}, errors.New("invalid checkpoint file")
	}
	f, err := os.Open(path)
	if err != nil {
		return Checkpoint{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		return Checkpoint{}, errors.New("capture checkpoint changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return Checkpoint{}, err
	}
	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return cp, err
	}
	if (cp.Version != 1 && cp.Version != 2) || cp.File != strings.TrimSuffix(filepath.Base(partPath), ".part") || cp.Bytes <= 0 || cp.Segments < 1 || cp.Duration < 0 {
		return cp, errors.New("checkpoint mismatch")
	}
	if !tsstream.ValidRewrite(cp.TSRewrite) || (cp.TSRewrite != nil && (cp.Version != 2 || !(strings.HasSuffix(partPath, ".ts.part") || strings.HasSuffix(partPath, ".ts")))) {
		return cp, errors.New("invalid checkpoint clock epoch")
	}
	if cp.PackedAudioFirstClock != nil || cp.PackedAudioLastClock != nil {
		if cp.Version != 2 || !strings.HasSuffix(partPath, ".aac.part") && !strings.HasSuffix(partPath, ".aac") ||
			cp.PackedAudioFirstClock == nil || cp.PackedAudioLastClock == nil ||
			*cp.PackedAudioFirstClock >= tsstream.ClockModulo || *cp.PackedAudioLastClock >= tsstream.ClockModulo ||
			(cp.Segments == 1 && *cp.PackedAudioFirstClock != *cp.PackedAudioLastClock) {
			return cp, errors.New("invalid checkpoint packed AAC clock")
		}
	}
	if cp.Version == 2 {
		sha, err := hex.DecodeString(cp.LastSegmentSHA256)
		if err != nil || len(sha) != sha256.Size || cp.LastSegmentBytes <= 0 || cp.LastSegmentBytes > cp.Bytes {
			return cp, errors.New("invalid checkpoint segment digest")
		}
		if cp.InitBytes != 0 || cp.InitSHA256 != "" {
			initHash, e := hex.DecodeString(cp.InitSHA256)
			if e != nil || len(initHash) != sha256.Size || cp.InitBytes < 8 || cp.InitBytes > mediasegments.MaxFMP4InitBytes || cp.InitBytes > cp.Bytes-cp.LastSegmentBytes {
				return cp, errors.New("invalid fMP4 init checkpoint")
			}
		}
	}
	return cp, nil
}

// A checkpoint is durable metadata, not evidence that the disk preserved
// unmodified media bytes. V2 validates the last completed segment as well.
func ValidateTail(f *os.File, cp Checkpoint) error {
	if cp.Version != 2 {
		return nil // legacy metadata had no hash; TS framing is still checked
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, cp.Bytes-cp.LastSegmentBytes, cp.LastSegmentBytes)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != cp.LastSegmentSHA256 {
		return errors.New("capture checkpoint segment checksum mismatch")
	}
	if cp.InitBytes > 0 {
		initHash := sha256.New()
		if _, err := io.Copy(initHash, io.NewSectionReader(f, 0, cp.InitBytes)); err != nil {
			return err
		}
		if hex.EncodeToString(initHash.Sum(nil)) != cp.InitSHA256 {
			return errors.New("fMP4 init checkpoint checksum mismatch")
		}
	}
	return nil
}

// Prefer nondestructive validation of a complete .part file. Only when it
// fails may a previously synced and structurally valid prefix be truncated.
// An invalid/missing checkpoint never authorizes modifying source bytes.
func RepairTempFile(path string) (string, error) {
	if !strings.HasSuffix(path, ".part") {
		return path, nil
	}
	st, err := os.Lstat(path)
	if err != nil {
		return path, err
	}
	if !st.Mode().IsRegular() {
		return path, errors.New("not a regular media file")
	}
	cp, err := Load(path)
	if err != nil {
		return path, err
	}
	if cp.Bytes > st.Size() || cp.Bytes < 1 {
		return path, errors.New("checkpoint is outside media bounds")
	}
	base := strings.TrimSuffix(path, ".part")
	if _, err := os.Lstat(base); err == nil {
		return path, errors.New("complete media part already exists")
	} else if !os.IsNotExist(err) {
		return path, err
	}

	// Validate and truncate the SAME file descriptor. Otherwise another
	// process could replace the path between validation and opening for write.
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return path, err
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		_ = f.Close()
		return path, errors.New("capture source changed while opening")
	}
	if err = checkCapturePrefixOpen(f, SourceExtension(path), cp.Bytes); err != nil {
		_ = f.Close()
		return path, fmt.Errorf("checkpoint prefix invalid: %w", err)
	}
	if err = ValidateTail(f, cp); err != nil {
		_ = f.Close()
		return path, err
	}
	// Check the path once more before truncation and publication. Untrusted bytes
	// must never become the completed media if the name changes under us.
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, current) {
		_ = f.Close()
		return path, errors.New("capture source changed during verification")
	}
	if err = f.Truncate(cp.Bytes); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return path, err
	}
	if err = publishRecoveredPart(path, base); err != nil {
		return path, err
	}
	return base, nil
}

func CheckMediaPrefix(path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	switch strings.ToLower(filepath.Ext(strings.TrimSuffix(path, ".part"))) {
	case ".ts":
		return CheckTSPacketsSized(f, size)
	case ".mp4":
		return CheckMP4BoxesSized(f, size)
	case ".aac":
		return mediasegments.CheckADTSPrefix(f, size)
	default:
		return errors.New("checkpoint media type unsupported")
	}
}

func CleanupCheckpoints(workStem string) {
	dir := WorkDir(workStem)
	// These files are generated by us, and must not follow user-added links.
	for _, name := range []string{filepath.Join(dir, ".recovery"), filepath.Join(WorkDir(workStem+".audio"), ".recovery")} {
		// ReadDir would follow a symlink and could delete unrelated JSON in
		// its target. Never descend into a substituted recovery directory.
		st, err := os.Lstat(name)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		list, err := os.ReadDir(name)
		if err != nil {
			continue
		}
		for _, entry := range list {
			if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".json") {
				_ = os.Remove(filepath.Join(name, entry.Name()))
			}
		}
		_ = os.Remove(name)
	}
}

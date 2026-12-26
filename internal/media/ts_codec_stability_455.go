package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var (
	errSPSChange = errors.New("SPS H.264 изменился в пределах части TS")
	errPPSChange = errors.New("PPS H.264 изменился в пределах части TS")
	errAACChange = errors.New("изменение параметров AAC в TS")
)

type tsBoundaryScan struct {
	gaps     *TSGapScan
	pat, cut int64
	pes      map[uint16]int64
}

func (r *nativeRemuxer) processScannedPES(pid uint16, buf []byte) error {
	err := r.processPES(pid, buf)
	if r.scan != nil && (errors.Is(err, errSPSChange) || errors.Is(err, errPPSChange) || errors.Is(err, errAACChange)) {
		// PES is flushed on the NEXT payload start, possibly after a newer PAT.
		r.scan.cut = r.scan.pes[pid]
	}
	return err
}

// FindTSCodecCuts proposes restart points for legacy archives. Each range
// must still pass independent muxing and verification before publication.
func FindTSCodecCuts(ctx context.Context, path string) ([]int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var cuts []int64
	var start int64
	for {
		scan := tsBoundaryScan{pes: make(map[uint16]int64)}
		r := nativeRemuxer{checkOnly: true, scan: &scan, streams: make(map[uint16]byte), pending: make(map[uint16][]byte), psi: make(map[uint16][]byte)}
		err = r.decodeTS(contextReader{ctx, f})
		if err == nil {
			return cuts, nil
		}
		if scan.cut <= 0 {
			return nil, err
		}
		start += scan.cut
		if _, err = f.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
		cuts = append(cuts, start)
	}
}

// TSSegmentSignature compares independently readable HLS segments. A segment
// may depend on the preceding PES, so an inconclusive scan is not evidence
// of damage. The full preflight remains authoritative.
func TSSegmentSignature(data []byte) string {
	r := nativeRemuxer{checkOnly: true, streams: make(map[uint16]byte), pending: make(map[uint16][]byte), psi: make(map[uint16][]byte)}
	if r.decodeTS(bytes.NewReader(data)) != nil || r.video == nil || len(r.video.sps) == 0 || len(r.video.pps) == 0 {
		return ""
	}
	var asc [2]byte
	if r.audio != nil {
		asc = r.audio.asc
	}
	return fmt.Sprintf("%x:%x:%x", sha256.Sum256(r.video.sps), sha256.Sum256(r.video.pps), asc)
}

// CheckTSCodecStability parses the full original MPEG-TS payloads, rather than
// just FFprobe's first stream header. FFmpeg's concat demuxer can accept
// mid-stream SPS/PPS changes and put them into an avc1 MP4 sample entry which
// describes only the *initial* decoder configuration. Software decoders may
// recover while stricter hardware decoders (including some Apple devices)
// show green blocks. Reject the lossless MP4 path in this situation.
//
// No video is transcoded or written, and TS source files are never modified.
func CheckTSCodecStability(ctx context.Context, paths []string) error {
	return CheckTSWithGaps(ctx, paths, nil)
}

func CheckTSWithGaps(ctx context.Context, paths []string, gaps *TSGapScan) error {
	if len(paths) == 0 {
		return errors.New("нет исходных TS частей")
	}
	parser := &nativeRemuxer{checkOnly: true, streams: make(map[uint16]byte), pending: make(map[uint16][]byte), psi: make(map[uint16][]byte)}
	if gaps != nil && len(paths) == 1 {
		parser.scan = &tsBoundaryScan{pes: make(map[uint16]int64), gaps: gaps}
	}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.EqualFold(filepath.Ext(path), ".ts") {
			return fmt.Errorf("ожидается TS: %s", filepath.Base(path))
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		decodeErr := parser.decodeTS(contextReader{ctx, input})
		closeErr := input.Close()
		if decodeErr != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), decodeErr)
		}
		if closeErr != nil {
			return closeErr
		}
		clear(parser.pending)
		// The next TS may have fresh PSI. Keep stream signatures and codec
		// configuration across chunks to detect parameter-set changes.
		clear(parser.psi)
	}
	if parser.video == nil || len(parser.video.sps) == 0 || len(parser.video.pps) == 0 {
		return errors.New("H.264 SPS/PPS отсутствуют, совместимый MP4 без перекодирования не гарантирован")
	}
	if len(parser.unsupportedAudio) > 0 {
		return fmt.Errorf("неподдерживаемые аудиодорожки TS: %x", parser.unsupportedAudio)
	}
	return nil
}

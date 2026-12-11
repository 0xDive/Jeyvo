package segments

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

const MaxFMP4InitBytes int64 = 16 << 20

// The first media append starts precisely after EXT-X-MAP bytes. Use that
// recorded offset, not a guessed boundary based on 'moof': valid CMAF media
// can begin with styp, sidx, prft or emsg. Authenticate the entire init with
// SHA-256 and verify its complete top-level ftyp/moov box framing.
func AuthenticatedFMP4Init(f *os.File, total, initLength int64) (int64, string, error) {
	if initLength < 16 || initLength > MaxFMP4InitBytes || initLength > total {
		return 0, "", errors.New("invalid fMP4 init boundary")
	}
	at := int64(0)
	var haveMOOV bool
	for at < initLength {
		var h [16]byte
		if initLength-at < 8 {
			return 0, "", errors.New("truncated fMP4 init box")
		}
		if _, err := f.ReadAt(h[:8], at); err != nil {
			return 0, "", err
		}
		size := uint64(binary.BigEndian.Uint32(h[:4]))
		typ := string(h[4:8])
		header := uint64(8)
		if size == 1 {
			if initLength-at < 16 {
				return 0, "", errors.New("truncated extended MP4 box")
			}
			if _, err := f.ReadAt(h[8:], at+8); err != nil {
				return 0, "", err
			}
			size = binary.BigEndian.Uint64(h[8:])
			header = 16
		}
		if size < header || size > uint64(initLength-at) {
			return 0, "", fmt.Errorf("invalid fMP4 init box %s", typ)
		}
		if at == 0 && typ != "ftyp" {
			return 0, "", errors.New("fMP4 init must begin with ftyp")
		}
		if typ == "moov" {
			haveMOOV = true
		}
		if typ == "moof" || typ == "mdat" {
			return 0, "", errors.New("media data inside fMP4 initialization")
		}
		at += int64(size)
	}
	if !haveMOOV {
		return 0, "", errors.New("fMP4 init lacks moov")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(f, 0, initLength)); err != nil {
		return 0, "", err
	}
	return initLength, hex.EncodeToString(hash.Sum(nil)), nil
}

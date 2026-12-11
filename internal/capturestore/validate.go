package capturestore

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
)

func CheckTSPacketsSized(f *os.File, size int64) error {
	if size < 188 || size%188 != 0 {
		return errors.New("incomplete MPEG-TS packet")
	}
	// Read whole packet-aligned blocks rather than 16 million one-packet
	// syscalls for a 3 GiB recording. Scan the entire committed prefix.
	const packetSize = 188
	const packetsPerBlock = 4096
	buf := make([]byte, packetSize*packetsPerBlock)
	for offset := int64(0); offset < size; {
		chunk := size - offset
		if chunk > int64(len(buf)) {
			chunk = int64(len(buf))
		}
		if _, err := io.ReadFull(f, buf[:int(chunk)]); err != nil {
			return err
		}
		for at := 0; at < int(chunk); at += packetSize {
			if buf[at] != 0x47 {
				return errors.New("invalid MPEG-TS sync byte")
			}
		}
		offset += chunk
	}
	return nil
}
func CheckMP4BoxesSized(f *os.File, size int64) error {
	offset := int64(0)
	haveHeader, haveMedia := false, false
	for offset < size {
		var h [16]byte
		if _, err := f.ReadAt(h[:8], offset); err != nil {
			return err
		}
		n := int64(binary.BigEndian.Uint32(h[:4]))
		header := int64(8)
		typ := string(h[4:8])
		if n == 1 {
			if _, err := f.ReadAt(h[8:16], offset+8); err != nil {
				return err
			}
			n = int64(binary.BigEndian.Uint64(h[8:16]))
			header = 16
		}
		if n == 0 {
			n = size - offset
		}
		if n < header || n > size-offset {
			return errors.New("truncated MP4 box")
		}
		if typ == "ftyp" || typ == "moov" {
			haveHeader = true
		}
		if typ == "mdat" {
			haveMedia = true
		}
		offset += n
	}
	if !haveHeader || !haveMedia {
		return errors.New("incomplete fragmented MP4")
	}
	return nil
}

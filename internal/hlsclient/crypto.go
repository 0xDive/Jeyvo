package hlsclient

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Key describes the HLS EXT-X-KEY values needed to decrypt one segment.
type Key struct {
	Method string
	URI    string
	IV     string
}

// DecryptSegment supports HLS AES-128 CBC with RFC 8216 PKCS#7 padding.
// Protected formats such as SAMPLE-AES are explicitly unsupported.
func DecryptSegment(ctx context.Context, client *http.Client, keyInfo Key, sequence uint64, referer string, data []byte) ([]byte, error) {
	if keyInfo.Method == "" || keyInfo.Method == "NONE" {
		return data, nil
	}
	if keyInfo.Method != "AES-128" {
		return nil, fmt.Errorf("unsupported protected HLS method %s", keyInfo.Method)
	}
	if keyInfo.URI == "" {
		return nil, errors.New("encrypted HLS segment has no key URI")
	}
	key, err := Fetch(ctx, client, keyInfo.URI, referer, nil, 32)
	if err != nil {
		return nil, fmt.Errorf("HLS key: %w", err)
	}
	if len(key) != aes.BlockSize {
		return nil, errors.New("incorrect AES-128 HLS key length")
	}
	if len(data)%aes.BlockSize != 0 {
		return nil, errors.New("encrypted HLS fragment has an invalid block length")
	}
	var iv [aes.BlockSize]byte
	if keyInfo.IV != "" {
		s := strings.TrimPrefix(strings.ToLower(keyInfo.IV), "0x")
		if len(s)%2 != 0 {
			s = "0" + s
		}
		raw, e := hex.DecodeString(s)
		if e != nil || len(raw) > aes.BlockSize {
			return nil, errors.New("invalid HLS initialization vector")
		}
		copy(iv[aes.BlockSize-len(raw):], raw)
	} else {
		binary.BigEndian.PutUint64(iv[8:], sequence)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(dst, data)
	if len(dst) == 0 {
		return nil, errors.New("empty encrypted HLS segment")
	}
	pad := int(dst[len(dst)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(dst) {
		return nil, errors.New("invalid HLS PKCS#7 padding")
	}
	for _, b := range dst[len(dst)-pad:] {
		if int(b) != pad {
			return nil, errors.New("invalid HLS PKCS#7 padding")
		}
	}
	return dst[:len(dst)-pad], nil
}

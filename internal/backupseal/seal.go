// Package backupseal implements Jeyvo's authenticated, password-protected
// backup envelope. It is independent of the application and storage layers.
package backupseal

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
)

// The JVBAK v1 on-disk format is:
// magic[8] | iterations[4, big-endian] | salt[16] | nonce[12] |
// AES-256-GCM ciphertext and tag, with the entire header as associated data.
// These constants are part of a persistent file format, not a release version.
const (
	Magic      = "JVBAK17\x00"
	HeaderSize = 8 + 4 + 16 + 12
	Rounds     = 600000
	Overhead   = HeaderSize + 16
)

// DeriveKey implements PBKDF2-HMAC-SHA256 with a 32-byte key (one block),
// allowing CGO-free builds without an external Go dependency. Callers must
// use a positive iteration count and erase the resulting key after use.
func DeriveKey(pass string, salt []byte, rounds int) []byte {
	seed := make([]byte, len(salt)+4)
	copy(seed, salt)
	binary.BigEndian.PutUint32(seed[len(salt):], 1)
	mac := hmac.New(sha256.New, []byte(pass))
	_, _ = mac.Write(seed)
	u := mac.Sum(nil)
	key := append([]byte(nil), u...)
	for i := 1; i < rounds; i++ {
		mac.Reset()
		_, _ = mac.Write(u)
		u = mac.Sum(u[:0])
		for j := range key {
			key[j] ^= u[j]
		}
	}
	return key
}

// Seal encrypts a backup ZIP. maxPlain limits both memory use and the
// resulting archive size, independent of the caller's source of input.
func Seal(plain []byte, pass string, maxPlain int) ([]byte, error) {
	if len(plain) == 0 || len(plain) > maxPlain {
		return nil, errors.New("слишком большой ZIP для шифрования")
	}
	if len(pass) < 16 || len(pass) > 1024 {
		return nil, errors.New("пароль резервной копии слишком короткий или длинный")
	}
	header := make([]byte, HeaderSize)
	copy(header, Magic)
	binary.BigEndian.PutUint32(header[8:12], Rounds)
	if _, err := io.ReadFull(rand.Reader, header[12:]); err != nil {
		return nil, err
	}
	key := DeriveKey(pass, header[12:28], Rounds)
	defer wipe(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(header, header[28:40], plain, header), nil
}

// Open decrypts an authenticated envelope and refuses different KDF
// parameters so an untrusted file cannot increase resource consumption.
func Open(sealed []byte, pass string, maxPlain int) ([]byte, error) {
	if len(sealed) < Overhead || len(sealed) > maxPlain+Overhead {
		return nil, errors.New("размер зашифрованного архива недопустим")
	}
	if !bytes.Equal(sealed[:8], []byte(Magic)) {
		return nil, errors.New("неизвестный формат шифрования")
	}
	rounds := binary.BigEndian.Uint32(sealed[8:12])
	if rounds != Rounds {
		return nil, errors.New("неподдерживаемые параметры шифрования")
	}
	if len(pass) < 16 {
		return nil, errors.New("ключ для расшифровки не настроен")
	}
	key := DeriveKey(pass, sealed[12:28], int(rounds))
	defer wipe(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, sealed[28:40], sealed[HeaderSize:], sealed[:HeaderSize])
	if err != nil {
		return nil, errors.New("неверный ключ или повреждённый зашифрованный архив")
	}
	if len(plain) > maxPlain {
		return nil, errors.New("ZIP превышает лимит после расшифровки")
	}
	return plain, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

package hlsclient

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAES128SequenceIVAndPadding(t *testing.T) {
	const seq = uint64(43)
	key := []byte("0123456789abcdef")
	clear := []byte("one valid media fragment")
	pad := aes.BlockSize - len(clear)%aes.BlockSize
	padded := append(append([]byte(nil), clear...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	var iv [aes.BlockSize]byte
	binary.BigEndian.PutUint64(iv[8:], seq)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(encrypted, padded)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(key)
	}))
	defer srv.Close()
	got, err := DecryptSegment(context.Background(), srv.Client(), Key{Method: "AES-128", URI: srv.URL}, seq, "", encrypted)
	if err != nil || !bytes.Equal(got, clear) {
		t.Fatalf("AES-128 decrypted %q, err %v", got, err)
	}
	if _, err := DecryptSegment(context.Background(), srv.Client(), Key{Method: "AES-128", URI: srv.URL}, seq, "", encrypted[:len(encrypted)-1]); err == nil {
		t.Fatal("accepted truncated ciphertext")
	}
	if _, err := DecryptSegment(context.Background(), srv.Client(), Key{Method: "AES-128", URI: srv.URL, IV: "0xzz"}, seq, "", encrypted); err == nil {
		t.Fatal("accepted invalid IV")
	}
	if _, err := DecryptSegment(context.Background(), srv.Client(), Key{Method: "SAMPLE-AES"}, seq, "", encrypted); err == nil {
		t.Fatal("unsupported encryption must not be silently accepted")
	}
}

package backupseal

import (
	"bytes"
	"encoding/hex"
	"testing"
)

const testPassword = "a-strong-password-long-enough-for-backups"

func TestDeriveKeyPBKDF2SHA256(t *testing.T) {
	got := hex.EncodeToString(DeriveKey("password", []byte("salt"), 1))
	const expected = "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"
	if got != expected {
		t.Fatalf("PBKDF2 vector: %q", got)
	}
}

func TestEnvelopeRoundTripAndTampering(t *testing.T) {
	original := []byte("PK\x03\x04 a small test archive")
	sealed, err := Seal(original, testPassword, len(original))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(sealed, []byte(Magic)) || bytes.Contains(sealed, original) {
		t.Fatal("encrypted backup lacks magic or contains plaintext")
	}
	plain, err := Open(sealed, testPassword, len(original))
	if err != nil || !bytes.Equal(plain, original) {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := Open(sealed, "wrong-password-long-enough", len(original)); err == nil {
		t.Fatal("wrong password accepted")
	}
	for _, offset := range []int{8, 12, len(sealed) - 1} {
		tampered := append([]byte(nil), sealed...)
		tampered[offset] ^= 1
		if _, err := Open(tampered, testPassword, len(original)); err == nil {
			t.Fatalf("tampering accepted at byte %d", offset)
		}
	}
	if _, err := Open(sealed[:10], testPassword, len(original)); err == nil {
		t.Fatal("truncated envelope accepted")
	}
	if _, err := Open(sealed, testPassword, len(original)-1); err == nil {
		t.Fatal("oversized envelope accepted")
	}
}

package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/0xDive/jeyvo/internal/backupseal"
)

// Keep the persistent JVBAK constants and application entry points stable.
// Cryptographic primitives live in backupseal; app owns configuration and ZIP
// validation, not key derivation or envelope parsing.
const (
	backupSealMagic    = backupseal.Magic
	backupSealHeader   = backupseal.HeaderSize
	backupPBKDF2Rounds = backupseal.Rounds
	backupMaxSealed    = backupMaxUpload + backupseal.Overhead
)

func backupPassphrase() (string, error) {
	pass := os.Getenv("JEYVO_BACKUP_PASSPHRASE")
	if pass == "" {
		if keyfile := os.Getenv("JEYVO_BACKUP_PASSPHRASE_FILE"); keyfile != "" {
			info, err := os.Lstat(keyfile)
			if err != nil {
				return "", errors.New("не удалось прочитать файл ключа")
			}
			if !info.Mode().IsRegular() || info.Size() < 16 || info.Size() > 4096 ||
				(runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
				return "", errors.New("файл ключа должен быть обычным файлом с правами 0600")
			}
			raw, err := os.ReadFile(keyfile)
			if err != nil {
				return "", errors.New("не удалось прочитать файл ключа")
			}
			pass = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		}
	}
	if len(pass) < 16 || len(pass) > 1024 || strings.ContainsAny(pass, "\x00\r\n") {
		return "", errors.New("для шифрования укажите JEYVO_BACKUP_PASSPHRASE (не менее 16 символов) или защищённый JEYVO_BACKUP_PASSPHRASE_FILE")
	}
	return pass, nil
}

func pbkdf2Backup(pass string, salt []byte, rounds int) []byte {
	return backupseal.DeriveKey(pass, salt, rounds)
}

func encryptBackupZIP(zip []byte, pass string) ([]byte, error) {
	return backupseal.Seal(zip, pass, backupMaxUpload)
}

func decryptBackupZIP(raw []byte, pass string) ([]byte, error) {
	return backupseal.Open(raw, pass, backupMaxUpload)
}

func parseAnyBackup(raw []byte) (portableBackup, error) {
	if bytes.HasPrefix(raw, []byte(backupSealMagic)) {
		pass, err := backupPassphrase()
		if err != nil {
			return portableBackup{}, err
		}
		clear, err := decryptBackupZIP(raw, pass)
		if err != nil {
			return portableBackup{}, err
		}
		return parseBackupZip(clear)
	}
	if bytes.HasPrefix(raw, []byte("PK")) {
		return parseBackupZip(raw)
	}
	return portableBackup{}, fmt.Errorf("неизвестный формат резервной копии (нужен ZIP или JVBAK)")
}

// Only a boolean is exposed to the web UI, never a key or a password fragment.
func backupKeyReady() bool { _, err := backupPassphrase(); return err == nil }

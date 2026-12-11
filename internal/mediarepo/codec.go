// Package mediarepo manages the immutable format and encryption of media
// backup objects and manifests, independently of HTTP and recording state.
package mediarepo

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/atomicfile"
	"github.com/0xDive/jeyvo/internal/backupseal"
)

// The media repository format is stable across application releases.
const (
	ConfigFile       = ".jeyvo-media-repo.json"
	ObjectMagic      = "JVOBJ19\x00"
	ManifestMagic    = "JVMAN19\x00"
	MaxChunkBytes    = 4 << 20
	MaxSnapshotBytes = 128 << 20
)

func decodeStrictJSON(raw []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("лишние данные JSON")
	}
	return nil
}

type mediaRepoConfig struct {
	Format string `json:"format"`
	Mode   string `json:"mode"`
	Salt   string `json:"salt,omitempty"`
	Check  string `json:"check,omitempty"`
}
type Codec struct {
	encrypted bool
	aead      cipher.AEAD
}

func ConfigPath(repo string) string { return filepath.Join(repo, ConfigFile) }

func readMediaRepoConfiguration(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, errors.New("файл формата медиатеки подменён")
	}
	return os.ReadFile(path)
}

func repoHasMediaFiles(repo string) (bool, error) {
	for _, folder := range []string{"objects", "snapshots"} {
		entries, err := os.ReadDir(filepath.Join(repo, folder))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if len(entries) > 0 {
			return true, nil
		}
	}
	return false, nil
}
func CheckMode(repo string, encrypted bool) error {
	if repo == "" {
		return errors.New("каталог медиакопий не настроен")
	}
	p := ConfigPath(repo)
	data, err := readMediaRepoConfiguration(p)
	if errors.Is(err, os.ErrNotExist) {
		if encrypted {
			used, e := repoHasMediaFiles(repo)
			if e != nil {
				return e
			}
			if used {
				return errors.New("существующий открытый репозиторий нельзя включить в шифрование; создайте новую папку")
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	var conf mediaRepoConfig
	if err := decodeStrictJSON(data, &conf); err != nil {
		return err
	}
	if conf.Format != "jeyvo-media-repository-1" {
		return errors.New("неизвестный формат репозитория")
	}
	if encrypted != (conf.Mode == "encrypted") {
		return errors.New("режим шифрования репозитория нельзя менять")
	}
	if conf.Mode != "encrypted" && conf.Mode != "plain" {
		return errors.New("режим репозитория недопустим")
	}
	return nil
}
func Open(repo string, wantEncrypted bool, create bool, passphrase func() (string, error)) (*Codec, error) {
	if passphrase == nil && wantEncrypted {
		return nil, errors.New("не настроено получение ключа шифрования")
	}
	p := ConfigPath(repo)
	data, err := readMediaRepoConfiguration(p)
	if errors.Is(err, os.ErrNotExist) {
		if !create {
			return &Codec{}, nil
		}
		if err := CheckMode(repo, wantEncrypted); err != nil {
			return nil, err
		}
		conf := mediaRepoConfig{Format: "jeyvo-media-repository-1", Mode: "plain"}
		if wantEncrypted {
			conf.Mode = "encrypted"
			pass, e := passphrase()
			if e != nil {
				return nil, e
			}
			salt := make([]byte, 16)
			if _, e = rand.Read(salt); e != nil {
				return nil, e
			}
			key := backupseal.DeriveKey(pass, salt, backupseal.Rounds)
			defer zeroMediaKey(key)
			block, e := aes.NewCipher(key)
			if e != nil {
				return nil, e
			}
			aead, e := cipher.NewGCM(block)
			if e != nil {
				return nil, e
			}
			nonce := make([]byte, aead.NonceSize())
			if _, e = rand.Read(nonce); e != nil {
				return nil, e
			}
			check := append(nonce, aead.Seal(nil, nonce, []byte("jeyvo-media-repository"), []byte(conf.Format))...)
			conf.Salt = base64.StdEncoding.EncodeToString(salt)
			conf.Check = base64.StdEncoding.EncodeToString(check)
		}
		raw, e := json.Marshal(conf)
		if e != nil {
			return nil, e
		}
		if err := atomicfile.Write(p, raw, 0600); err != nil {
			return nil, err
		}
		data = raw
	} else if err != nil {
		return nil, err
	}
	var conf mediaRepoConfig
	if err := decodeStrictJSON(data, &conf); err != nil {
		return nil, err
	}
	if conf.Format != "jeyvo-media-repository-1" {
		return nil, errors.New("неподдерживаемый формат репозитория")
	}
	if conf.Mode == "plain" {
		if wantEncrypted {
			return nil, errors.New("нельзя шифровать существующий открытый репозиторий")
		}
		return &Codec{}, nil
	}
	if conf.Mode != "encrypted" {
		return nil, errors.New("неверный режим шифрования")
	}
	if create && !wantEncrypted {
		return nil, errors.New("нельзя записывать открытые блоки в зашифрованный репозиторий")
	}
	if passphrase == nil {
		return nil, errors.New("не настроено получение ключа шифрования")
	}
	pass, err := passphrase()
	if err != nil {
		return nil, err
	}
	salt, e := base64.StdEncoding.DecodeString(conf.Salt)
	if e != nil || len(salt) != 16 {
		return nil, errors.New("неверная соль шифрования")
	}
	check, e := base64.StdEncoding.DecodeString(conf.Check)
	if e != nil || len(check) != 12+len("jeyvo-media-repository")+16 {
		return nil, errors.New("неверный проверочный блок")
	}
	key := backupseal.DeriveKey(pass, salt, backupseal.Rounds)
	defer zeroMediaKey(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	expected, err := aead.Open(nil, check[:12], check[12:], []byte(conf.Format))
	if err != nil || !bytes.Equal(expected, []byte("jeyvo-media-repository")) {
		return nil, errors.New("неверный ключ медиатеки или повреждена конфигурация")
	}
	return &Codec{encrypted: true, aead: aead}, nil
}
func zeroMediaKey(key []byte) {
	for i := range key {
		key[i] = 0
	}
}

// Encrypted reports whether this repository uses authenticated encryption.
func (c *Codec) Encrypted() bool { return c.encrypted }

func (c *Codec) seal(magic, aad string, raw []byte) ([]byte, error) {
	if !c.encrypted {
		return raw, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	dst := make([]byte, 0, len(magic)+len(nonce)+len(raw)+c.aead.Overhead())
	dst = append(dst, magic...)
	dst = append(dst, nonce...)
	return c.aead.Seal(dst, nonce, raw, []byte(aad)), nil
}
func (c *Codec) open(magic, aad string, raw []byte) ([]byte, error) {
	if !c.encrypted {
		if bytes.HasPrefix(raw, []byte(ObjectMagic)) || bytes.HasPrefix(raw, []byte(ManifestMagic)) {
			return nil, errors.New("неподходящий режим шифрования")
		}
		return raw, nil
	}
	if len(raw) < len(magic)+c.aead.NonceSize()+c.aead.Overhead() || !bytes.Equal(raw[:len(magic)], []byte(magic)) {
		return nil, errors.New("неверный формат зашифрованного блока")
	}
	nonce := raw[len(magic) : len(magic)+c.aead.NonceSize()]
	clear, err := c.aead.Open(nil, nonce, raw[len(magic)+c.aead.NonceSize():], []byte(aad))
	if err != nil {
		return nil, errors.New("неверный ключ или нарушена целостность медиакопии")
	}
	return clear, nil
}
func (c *Codec) EncodeObject(digest string, raw []byte) ([]byte, error) {
	return c.seal(ObjectMagic, "object:"+digest, raw)
}
func (c *Codec) DecodeObject(digest string, raw []byte) ([]byte, error) {
	out, err := c.open(ObjectMagic, "object:"+digest, raw)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxChunkBytes {
		return nil, errors.New("слишком большой блок медиатеки")
	}
	h := sha256.Sum256(out)
	if hex.EncodeToString(h[:]) != digest {
		return nil, fmt.Errorf("повреждён блок: %s", digest)
	}
	return out, nil
}
func (c *Codec) EncodeSnapshot(id string, raw []byte) ([]byte, error) {
	return c.seal(ManifestMagic, "snapshot:"+id, raw)
}
func (c *Codec) DecodeSnapshot(id string, raw []byte) ([]byte, error) {
	out, err := c.open(ManifestMagic, "snapshot:"+id, raw)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxSnapshotBytes {
		return nil, errors.New("слишком большой манифест")
	}
	return out, nil
}

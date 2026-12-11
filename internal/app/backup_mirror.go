package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/webdav"
)

func validMirrorDestination(target, dataDir string) error {
	if target == "" {
		return nil
	}
	if !filepath.IsAbs(target) || len(target) > 4096 || strings.ContainsAny(target, "\x00\r\n") {
		return errors.New("укажите абсолютный путь к каталогу на другом диске")
	}
	target = filepath.Clean(target)
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(dataDir, target)
	if err != nil {
		return err
	}
	if relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))) {
		return errors.New("второй каталог должен находиться вне папки данных")
	}
	// Refuse symlinks at all existing path components (including parents).
	current := filepath.VolumeName(target) + string(filepath.Separator)
	rest := strings.TrimPrefix(strings.TrimPrefix(target, filepath.VolumeName(target)), string(filepath.Separator))
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, e := os.Lstat(current)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("путь второй копии содержит ссылку или не-каталог")
		}
	}
	return nil
}

func safeMirrorFolder(target, base string) error {
	if err := validMirrorDestination(target, base); err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0700); err != nil {
		return err
	}
	return validMirrorDestination(target, base)
}

// Some removable filesystems (exFAT/FAT and some SMB mounts) do not support
// hard links. Fall back to O_EXCL on the final name: never overwrite anything.
// If the machine crashes during this fallback an incomplete *remote* file may
// remain; authenticated recovery rejects it, and older copies are untouched.
func copyMirrorWithoutHardlink(tempPath, dest string) (err error) {
	source, e := os.Open(tempPath)
	if e != nil {
		return e
	}
	defer source.Close()
	target, e := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	done := false
	defer func() {
		if !done {
			os.Remove(dest)
		}
	}()
	_, err = io.Copy(target, source)
	if err == nil {
		err = target.Sync()
	}
	if closeErr := target.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	done = true
	return nil
}

func mirrorToDirectory(ctx context.Context, src *os.File, name, target, base string) error {
	if !backupArchiveName.MatchString(name) {
		return errors.New("неверное имя резервной копии")
	}
	if err := safeMirrorFolder(target, base); err != nil {
		return err
	}
	temp, err := os.CreateTemp(target, ".jeyvo-replica-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err = temp.Chmod(0600); err != nil {
		return err
	}
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(temp, digest), io.LimitReader(src, backupMaxSealed+1))
	if err != nil {
		return err
	}
	if size <= 0 || size > backupMaxSealed {
		return errors.New("недопустимый размер копии")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	// Link to publish without replacing an existing file; the temp and final
	// are in the SAME target filesystem (including SMB mounts).
	dest := filepath.Join(target, name)
	if err = os.Link(temp.Name(), dest); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("вторая копия с этим именем уже существует: %w", err)
		}
		if err = copyMirrorWithoutHardlink(temp.Name(), dest); err != nil {
			return fmt.Errorf("создание второй копии без перезаписи: %w", err)
		}
	}
	before, err := os.Lstat(dest)
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Size() != size {
		return errors.New("вторая копия подменена или имеет другой размер")
	}
	read, err := os.Open(dest)
	if err != nil {
		return err
	}
	defer read.Close()
	check := sha256.New()
	n, err := io.Copy(check, io.LimitReader(read, backupMaxSealed+1))
	if err != nil || n != size || !bytes.Equal(digest.Sum(nil), check.Sum(nil)) {
		return errors.New("SHA-256 второй копии не совпадает")
	}
	return ctx.Err()
}

func webDAVArchiveURL(folder, name string) (string, error) {
	if !backupArchiveName.MatchString(name) {
		return "", errors.New("недопустимое имя архива")
	}
	if err := webdav.ValidateFolder(folder); err != nil {
		return "", err
	}
	return strings.TrimRight(folder, "/") + "/" + name, nil
}

func webdavSend(ctx context.Context, client *http.Client, endpoint string, method string, data []byte, user, pass string) (*http.Response, error) {
	var reader io.Reader
	if data != nil {
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("If-None-Match", "*")
	}
	return client.Do(req)
}

func mirrorToWebDAV(ctx context.Context, source []byte, folder, name, user, pass string, client *http.Client) error {
	address, err := webDAVArchiveURL(folder, name)
	if err != nil {
		return err
	}
	if len(source) == 0 || len(source) > backupMaxSealed {
		return errors.New("недопустимый размер архивной копии")
	}
	// The client MUST reject all redirects, including same-host redirections:
	// secrets and ciphertext may not follow an unexpected Location.
	httpClient := *client
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	if httpClient.Timeout == 0 {
		httpClient.Timeout = 2 * time.Minute
	}
	resp, err := webdavSend(ctx, &httpClient, address, http.MethodPut, source, user, pass)
	if err != nil {
		return errors.New("WebDAV PUT: ошибка соединения")
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("WebDAV PUT: HTTP %d", resp.StatusCode)
	}
	// Read it back. A successful PUT alone does not prove the remote archive
	// was durably stored or retained without corruption.
	get, err := webdavSend(ctx, &httpClient, address, http.MethodGet, nil, user, pass)
	if err != nil {
		return errors.New("WebDAV GET: ошибка соединения")
	}
	defer get.Body.Close()
	if get.StatusCode != http.StatusOK {
		return fmt.Errorf("WebDAV GET: HTTP %d", get.StatusCode)
	}
	remote, err := io.ReadAll(io.LimitReader(get.Body, int64(backupMaxSealed)+1))
	if err != nil || len(remote) != len(source) || sha256.Sum256(remote) != sha256.Sum256(source) {
		return errors.New("WebDAV: загруженный архив не совпадает с копией по SHA-256")
	}
	return ctx.Err()
}

func mirrorArchive(ctx context.Context, b *BackupAutomation, p BackupPolicy, name string, client *http.Client) (string, error) {
	if p.MirrorDirectory == "" && p.WebDAVURL == "" {
		return "локально", nil
	}
	f, _, err := b.archiveFile(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	status := []string{"локально"}
	if p.MirrorDirectory != "" {
		if err = mirrorToDirectory(ctx, f, name, p.MirrorDirectory, filepath.Dir(b.file)); err != nil {
			return strings.Join(status, ", "), fmt.Errorf("копия на другой диск: %w", err)
		}
		status = append(status, "другой диск")
	}
	if p.WebDAVURL != "" {
		if !p.Encrypt {
			return strings.Join(status, ", "), errors.New("WebDAV требует включённого шифрования")
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return strings.Join(status, ", "), err
		}
		payload, err := io.ReadAll(io.LimitReader(f, backupMaxSealed+1))
		if err != nil || len(payload) > backupMaxSealed {
			return strings.Join(status, ", "), errors.New("не удалось прочитать зашифрованный архив")
		}
		if !bytes.HasPrefix(payload, []byte(backupSealMagic)) {
			return strings.Join(status, ", "), errors.New("WebDAV запрещает незашифрованный архив")
		}
		user := os.Getenv("JEYVO_BACKUP_WEBDAV_USER")
		pass := os.Getenv("JEYVO_BACKUP_WEBDAV_PASSWORD")
		if user == "" || pass == "" {
			return strings.Join(status, ", "), errors.New("для WebDAV нужны JEYVO_BACKUP_WEBDAV_USER и JEYVO_BACKUP_WEBDAV_PASSWORD")
		}
		if err = mirrorToWebDAV(ctx, payload, p.WebDAVURL, name, user, pass, client); err != nil {
			return strings.Join(status, ", "), err
		}
		status = append(status, "WebDAV (SHA-256 проверен)")
	}
	return strings.Join(status, ", "), nil
}

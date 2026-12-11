package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"github.com/0xDive/jeyvo/internal/webdav"
)

func mediaDAVReferenced(repo, id string) ([]string, error) {
	snap, err := readMediaSnapshot(repo, id)
	if err != nil {
		return nil, err
	}
	unique := map[string]bool{}
	for _, file := range snap.Files {
		for _, digest := range file.Chunks {
			unique[digest] = true
		}
	}
	names := make([]string, 0, len(unique))
	for digest := range unique {
		names = append(names, digest)
	}
	// Stable ordering enables resumption after a partial transfer.
	sort.Strings(names)
	return names, nil
}
func syncMediaWebDAV(ctx context.Context, repo, id, folder string) error {
	return syncMediaWebDAVWithClient(ctx, repo, id, folder, nil)
}
func syncMediaWebDAVWithClient(ctx context.Context, repo, id, folder string, client *http.Client) error {
	if !mediaSnapshotName.MatchString(id) {
		return errors.New("неверный ID снимка")
	}
	codec, err := openMediaCodec(repo, false, false)
	if err != nil {
		return err
	}
	if !codec.Encrypted() {
		return errors.New("WebDAV для медиатеки требует зашифрованный репозиторий")
	}
	if _, err = verifyMediaSnapshot(ctx, repo, id); err != nil {
		return err
	}
	d, err := webdav.NewClient(folder, client)
	if err != nil {
		return err
	}
	conf, err := os.ReadFile(mediaRepoConfigPath(repo))
	if err != nil {
		return err
	}
	if err = d.SendVerified(ctx, mediaRepoConfigFile, conf); err != nil {
		return err
	}
	if err = d.Mkdir(ctx, "objects"); err != nil {
		return err
	}
	if err = d.Mkdir(ctx, "snapshots"); err != nil {
		return err
	}
	names, err := mediaDAVReferenced(repo, id)
	if err != nil {
		return err
	}
	dirs := map[string]bool{}
	for _, digest := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !dirs[digest[:2]] {
			if err = d.Mkdir(ctx, "objects/"+digest[:2]); err != nil {
				return err
			}
			dirs[digest[:2]] = true
		}
		path, _ := mediaObjectPath(repo, digest)
		if e := noSymlinkAncestors(filepath.Dir(path)); e != nil {
			return e
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if err = d.SendVerified(ctx, "objects/"+digest[:2]+"/"+digest, raw); err != nil {
			return err
		}
	}
	manifest, err := os.ReadFile(filepath.Join(repo, "snapshots", id))
	if err != nil {
		return err
	}
	// Commit the snapshot manifest LAST, only after every referenced block exists.
	return d.SendVerified(ctx, "snapshots/"+id, manifest)
}
func fetchMediaWebDAV(ctx context.Context, repo, id, folder string) error {
	return fetchMediaWebDAVWithClient(ctx, repo, id, folder, nil)
}
func fetchMediaWebDAVWithClient(ctx context.Context, repo, id, folder string, client *http.Client) error {
	if !filepath.IsAbs(repo) || !mediaSnapshotName.MatchString(id) {
		return errors.New("нужны абсолютный путь и корректный ID снимка")
	}
	if err := noSymlinkAncestors(filepath.Dir(repo)); err != nil {
		return err
	}
	if _, err := os.Lstat(repo); err == nil {
		return errors.New("целевой репозиторий уже существует")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	d, err := webdav.NewClient(folder, client)
	if err != nil {
		return err
	}
	config, code, err := d.Send(ctx, http.MethodGet, mediaRepoConfigFile, nil)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("WebDAV конфигурация: HTTP %d", code)
	}
	manifest, code, err := d.Send(ctx, http.MethodGet, "snapshots/"+id, nil)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("WebDAV манифест: HTTP %d", code)
	}
	if err := os.MkdirAll(filepath.Dir(repo), 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(repo), ".media-webdav-fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := mediaRepoDirs(stage); err != nil {
		return err
	}
	if err := os.WriteFile(mediaRepoConfigPath(stage), config, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "snapshots", id), manifest, 0600); err != nil {
		return err
	}
	names, err := mediaDAVReferenced(stage, id)
	if err != nil {
		return err
	}
	codec, err := openMediaCodec(stage, false, false)
	if err != nil {
		return err
	}
	for _, digest := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, status, err := d.Send(ctx, http.MethodGet, "objects/"+digest[:2]+"/"+digest, nil)
		if err != nil {
			return err
		}
		if status != 200 {
			return fmt.Errorf("WebDAV блок %s: HTTP %d", digest, status)
		}
		if _, err := codec.DecodeObject(digest, raw); err != nil {
			return err
		}
		path, _ := mediaObjectPath(stage, digest)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			return err
		}
	}
	if _, err := verifyMediaSnapshot(ctx, stage, id); err != nil {
		return err
	}
	if _, err := os.Lstat(repo); err == nil {
		return errors.New("папка назначения появилась во время загрузки")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(stage, repo)
}

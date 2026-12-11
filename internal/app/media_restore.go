package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

// Restore to a NEW media directory and NEW application data directory.
// All referenced chunks are validated BEFORE creating any output files;
// originals, old installations and repository objects are never modified.
func restoreMediaSnapshot(ctx context.Context, repo, id, dataDir, outputDir string) error {
	if !filepath.IsAbs(repo) || !filepath.IsAbs(dataDir) || !filepath.IsAbs(outputDir) {
		return errors.New("нужны абсолютные пути к хранилищу, данным и целевой медиатеке")
	}
	repo = filepath.Clean(repo)
	dataDir = filepath.Clean(dataDir)
	outputDir = filepath.Clean(outputDir)
	if mediaWithin(outputDir, repo) || mediaWithin(repo, outputDir) || mediaWithin(dataDir, repo) || mediaWithin(repo, dataDir) || mediaWithin(outputDir, dataDir) || mediaWithin(dataDir, outputDir) {
		return errors.New("каталоги восстановления и резервного хранилища должны быть раздельными")
	}
	if err := noSymlinkAncestors(repo); err != nil {
		return err
	}
	if err := noSymlinkAncestors(filepath.Dir(outputDir)); err != nil {
		return err
	}
	if err := noSymlinkAncestors(dataDir); err != nil {
		return err
	}
	if _, err := os.Lstat(outputDir); err == nil {
		return errors.New("целевая папка видео уже существует")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, p := range []string{filepath.Join(dataDir, "state.json"), filepath.Join(dataDir, "history"), filepath.Join(dataDir, "telegram.secret")} {
		if _, err := os.Lstat(p); err == nil {
			return errors.New("целевая папка данных не пуста")
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	codec, err := openMediaCodec(repo, false, false)
	if err != nil {
		return err
	}
	snapshot, err := verifyMediaSnapshot(ctx, repo, id)
	if err != nil {
		return fmt.Errorf("снимок не прошёл полную проверку: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(outputDir), 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(outputDir), ".jeyvo-media-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	rootPaths := map[string]string{}
	originalRoots := map[string]string{}
	for _, root := range snapshot.Roots {
		rootPaths[root.ID] = filepath.Join(outputDir, root.ID)
		originalRoots[root.Source] = root.ID
	}
	mapping := map[string]string{}
	for _, entry := range snapshot.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Relative path has already been validated by readMediaSnapshot.
		relative := filepath.FromSlash(entry.Relative)
		staging := filepath.Join(stage, entry.RootID, relative)
		final := filepath.Join(outputDir, entry.RootID, relative)
		if err := os.MkdirAll(filepath.Dir(staging), 0700); err != nil {
			return err
		}
		file, err := os.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		hash := sha256.New()
		var written int64
		for i, digest := range entry.Chunks {
			if err := ctx.Err(); err != nil {
				file.Close()
				return err
			}
			block, e := readMediaChunkWithCodec(repo, digest, codec)
			if e != nil {
				file.Close()
				return e
			}
			size := int64(mediaChunkBytes)
			if i == len(entry.Chunks)-1 {
				size = entry.Size - int64(i)*mediaChunkBytes
			}
			if int64(len(block)) != size {
				file.Close()
				return errors.New("неверный размер блока")
			}
			n, e := io.MultiWriter(file, hash).Write(block)
			if e != nil || int64(n) != size {
				file.Close()
				return errors.New("не удалось восстановить блок")
			}
			written += int64(n)
		}
		if err := file.Sync(); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		if written != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
			return errors.New("восстановленный файл не совпадает с архивом")
		}
		mapping[entry.Source] = final
	}
	state := snapshot.Metadata
	for i := range state.Recordings {
		rec := &state.Recordings[i]
		oldRoot := rootForRecord(*rec, state.Settings)
		rootID := originalRoots[oldRoot]
		if rootID == "" && rec.RecordingsRoot != "" {
			rootID = originalRoots[rec.RecordingsRoot]
		}
		if rootID == "" {
			return fmt.Errorf("не найден корень записи %s", rec.ID)
		}
		rec.RecordingsRoot = rootPaths[rootID]
		var files []Part
		for _, part := range rec.Files {
			final := mapping[part.Path]
			if final == "" {
				return fmt.Errorf("основной файл %s отсутствует в копии", rec.ID)
			}
			part.Path = final
			files = append(files, part)
		}
		rec.Files = files
		sources := []Part{}
		for _, part := range rec.SourceFiles {
			if final := mapping[part.Path]; final != "" {
				part.Path = final
				sources = append(sources, part)
			}
		}
		rec.SourceFiles = sources
		if rec.OutputStem != "" {
			rel, err := filepath.Rel(oldRoot, rec.OutputStem)
			if err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				rec.OutputStem = filepath.Join(rootPaths[rootID], rel)
			} else {
				rec.OutputStem = strings.TrimSuffix(rec.Files[0].Path, filepath.Ext(rec.Files[0].Path))
			}
		}
		if rec.ChatFile != "" {
			rec.ChatFile = mapping[rec.ChatFile]
		}
	}
	state.Settings.RecordingsDir = outputDir
	for i := range state.Channels {
		state.Channels[i].Profile.RecordingsDir = ""
	} // avoid stale absolute roots on new machine
	if err := os.Rename(stage, outputDir); err != nil {
		return err
	}
	// The output directory did not exist before the rename. Roll back our
	// own published tree if metadata rebasing or application restore fails.
	completed := false
	defer func() {
		if !completed {
			_ = os.RemoveAll(outputDir)
		}
	}()
	// Rendition manifests contain a source ABSOLUTE path by design. Rebind
	// only the source field after verifying the archived bytes; never edit blobs.
	for _, entry := range snapshot.Files {
		if !strings.HasSuffix(entry.Relative, "/manifest.json") && entry.Relative != "manifest.json" {
			continue
		}
		staging := filepath.Join(outputDir, entry.RootID, filepath.FromSlash(entry.Relative))
		raw, err := os.ReadFile(staging)
		if err != nil {
			return err
		}
		var manifest mediaprocess.Manifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			continue
		} // unrelated JSON
		if source := mapping[manifest.Source]; source != "" {
			if err := mediaprocess.RebaseManifestSource(&manifest, source); err != nil {
				return err
			}
			updated, err := json.MarshalIndent(manifest, "", "  ")
			if err != nil {
				return err
			}
			if err := os.WriteFile(staging, updated, 0600); err != nil {
				return err
			}
		}
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		_ = os.RemoveAll(outputDir)
		return err
	}
	if err := restoreBackupToFreshDataDir(dataDir, portableBackup{State: state}); err != nil {
		return err
	}
	completed = true
	return nil
}

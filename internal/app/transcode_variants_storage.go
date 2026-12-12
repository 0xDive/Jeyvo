package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/mediaprocess"
)

// Files produced by Jeyvo media are tracked when the original recording
// is moved into trash or permanently deleted. Only files backed by a matching
// manifest can be moved; no globbing through unrelated directories.
func trackedRenditionFiles(rec Record, root string) ([]string, error) {
	if len(rec.Files) != 1 {
		return nil, nil
	}
	source := rec.Files[0].Path
	parent := filepath.Dir(source)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source)) + ".h265-"
	var tracked []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, errors.New("папка H.265 содержит символическую ссылку")
		}
		if !entry.IsDir() {
			continue
		}
		folder := filepath.Join(parent, entry.Name())
		manifest, err := mediaprocess.ReadManifest(folder)
		if os.IsNotExist(err) {
			continue
		} // no completed renditions to track
		if err != nil {
			return nil, fmt.Errorf("ошибка манифеста вариантов %s: %w", entry.Name(), err)
		}
		settings := transcodeRequest{Encoder: manifest.Encoder, CRF: manifest.CRF}
		if manifest.Schema != 1 || manifest.Source != source || manifest.Fingerprint == "" || filepath.Clean(transcodeDir(source, settings)) != filepath.Clean(folder) {
			continue // refuse to adopt files from another source
		}
		for quality, v := range manifest.Variants {
			if quality != "source" && quality != "1080" && quality != "720" && quality != "480" && quality != "360" {
				continue
			}
			if v.File != quality+".mp4" {
				return nil, errors.New("манифест H.265 содержит неподдерживаемый файл")
			}
			file, err := validateDeletePath(filepath.Join(folder, v.File), root)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("вариант H.265 %s: %w", quality, err)
			}
			stat, err := os.Stat(file)
			if err != nil {
				return nil, err
			}
			if stat.Size() != v.Bytes {
				return nil, errors.New("вариант H.265 повреждён; удаление записи остановлено")
			}
			tracked = append(tracked, file)
		}
		mf, err := validateDeletePath(filepath.Join(folder, "manifest.json"), root)
		if err != nil {
			return nil, err
		}
		tracked = append(tracked, mf)
	}
	return tracked, nil
}

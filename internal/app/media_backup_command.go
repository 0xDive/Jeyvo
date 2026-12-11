package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/0xDive/jeyvo/internal/instance"
)

func runMediaBackupCommand(dataDir, backupRepo, restoreRepo, snapshotID, outputDir string, encrypt bool, fetchURL string) error {
	if !filepath.IsAbs(dataDir) {
		var err error
		dataDir, err = filepath.Abs(dataDir)
		if err != nil {
			return err
		}
	}
	lock, err := instance.Acquire(dataDir)
	if err != nil {
		return fmt.Errorf("папка данных должна быть остановлена: %w", err)
	}
	defer lock.Close()
	if backupRepo != "" {
		if restoreRepo != "" || outputDir != "" || (snapshotID != "" && fetchURL == "") {
			return errors.New("--media-backup несовместим с параметрами восстановления")
		}
		if fetchURL != "" {
			if snapshotID == "" {
				return errors.New("--media-fetch-webdav требует --media-snapshot")
			}
			return fetchMediaWebDAV(context.Background(), backupRepo, snapshotID, fetchURL)
		}
		store, err := newStore(dataDir)
		if err != nil {
			return err
		}
		id, err := createMediaSnapshotWithOptions(context.Background(), backupRepo, dataDir, store, nil, encrypt)
		if err != nil {
			return err
		}
		fmt.Printf("Инкрементальная копия медиатеки: %s (репозиторий %s)\n", id, backupRepo)
		return nil
	}
	if encrypt || fetchURL != "" {
		return errors.New("шифрование или WebDAV-загрузка требует --media-backup")
	}
	if restoreRepo == "" || snapshotID == "" || outputDir == "" {
		return errors.New("для восстановления нужны --media-restore, --media-snapshot и --media-output")
	}
	if err := restoreMediaSnapshot(context.Background(), restoreRepo, snapshotID, dataDir, outputDir); err != nil {
		return err
	}
	fmt.Printf("Медиатека и история восстановлены: %s; данные: %s\n", outputDir, dataDir)
	return nil
}

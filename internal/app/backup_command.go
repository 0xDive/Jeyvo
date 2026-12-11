package app

import (
	"fmt"
	"io"
	"os"

	"github.com/0xDive/jeyvo/internal/instance"
)

func runBackupCommand(dataDir, exportPath, restorePath string) error {
	lock, err := instance.Acquire(dataDir)
	if err != nil {
		return fmt.Errorf("для резервной копии нужна остановленная папка данных: %w", err)
	}
	defer lock.Close()
	if exportPath != "" {
		st, err := newStore(dataDir)
		if err != nil {
			return err
		}
		if err = writeBackupFile(exportPath, st); err != nil {
			return err
		}
		fmt.Printf("Резервная копия создана: %s (метаданные без файлов видео и токенов)\n", exportPath)
		return nil
	}
	input, err := os.Open(restorePath)
	if err != nil {
		return err
	}
	defer input.Close()
	stat, err := input.Stat()
	if err != nil {
		return err
	}
	if stat.Size() > backupMaxSealed {
		return fmt.Errorf("ZIP превышает %d МиБ", backupMaxUpload>>20)
	}
	raw, err := io.ReadAll(io.LimitReader(input, backupMaxSealed+1))
	if err != nil {
		return err
	}
	b, err := parseAnyBackup(raw)
	if err != nil {
		return err
	}
	if err := restoreBackupToFreshDataDir(dataDir, b); err != nil {
		return err
	}
	fmt.Printf("Восстановлены %d каналов, %d записей в %s. Видео и авторизацию нужно подключить отдельно.\n", b.Manifest.Channels, b.Manifest.Recordings, dataDir)
	return nil
}

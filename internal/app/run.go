package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/instance"
	"github.com/0xDive/jeyvo/internal/logging"
	"github.com/0xDive/jeyvo/internal/mediaprocess"
	"github.com/0xDive/jeyvo/internal/webui"
)

var version = "dev"

func Run(v string) {
	version = v
	dataDir := flag.String("data-dir", defaultDataDir(), "Папка состояния и истории")
	port := flag.Int("port", 8765, "Порт локальной панели на 127.0.0.1 (удалённый доступ задаётся отдельно в настройках)")
	showVersion := flag.Bool("version", false, "Версия приложения")
	checkDeps := flag.Bool("check-deps", false, "Проверить FFmpeg и FFprobe, показать выбранные исполняемые файлы")
	backupExport := flag.String("backup-export", "", "Экспорт метаданных и полной истории в новый ZIP (без видео и токенов)")
	backupRestore := flag.String("backup-restore", "", "Восстановить ZIP в НОВУЮ пустую папку --data-dir (сервер должен быть остановлен)")
	mediaBackup := flag.String("media-backup", "", "Создать инкрементальный снимок медиатеки во внешнем каталоге")
	mediaRestore := flag.String("media-restore", "", "Восстановить медиатеку из внешнего каталога")
	mediaSnapshot := flag.String("media-snapshot", "", "ID снимка для --media-restore")
	mediaOutput := flag.String("media-output", "", "НОВАЯ папка для восстановленных видео")
	mediaEncrypt := flag.Bool("media-encrypt", false, "Создать зашифрованный инкрементальный репозиторий медиатеки")
	mediaFetchWebDAV := flag.String("media-fetch-webdav", "", "Скачать снимок с WebDAV по HTTPS в новый репозиторий --media-backup")
	showPaths := flag.Bool("paths", false, "Показать корень записей и фактические папки для каждого канала (без изменений файлов)")
	tray := flag.Bool("tray", defaultTray(), "Показывать значок в системном трее (Windows)")
	remuxFile := flag.String("remux", "", "Однократно перепаковать ранее записанный TS")
	remuxFormat := flag.String("to", "mp4", "Контейнер для --remux и --repair-ts: mp4 или mov")
	repairMP4 := flag.String("repair-mp4", "", "Папка с пронумерованными MP4-частями (часть 01.mp4 и т. д.)")
	repairFolder := flag.String("repair-ts", "", "Папка сохранённых TS-частей из неудачной записи")
	mergeExisting := flag.Bool("merge-existing", false, "Объединить старые отдельные MP4 части")
	mergeEncoder := flag.String("merge-encoder", "copy", "Для --merge-existing/--repair-ts/--repair-mp4: copy; libx264; h264_nvenc; hevc_nvenc; h264_videotoolbox; hevc_videotoolbox")
	mergeOutput := flag.String("output", "", "Итоговый файл для --repair-ts или --merge-existing")
	console := flag.Bool("console", false, "Консольный режим сервера: без трея, с выводом логов")
	flag.Parse()
	if *console {
		*tray = false
	}
	if *showVersion {
		fmt.Println("Jeyvo", version)
		return
	}
	if *checkDeps {
		fmt.Println("Jeyvo: проверка зависимостей видео")
		if err := ffmpeg.Check(context.Background(), os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if (*backupExport != "" && *backupRestore != "") || ((*backupExport != "" || *backupRestore != "") && (*mediaBackup != "" || *mediaRestore != "")) || (*mediaBackup != "" && *mediaRestore != "") {
		log.Fatal("--backup-export и --backup-restore несовместимы")
	}
	if *backupExport != "" || *backupRestore != "" {
		if err := runBackupCommand(*dataDir, *backupExport, *backupRestore); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *mediaBackup != "" || *mediaRestore != "" || *mediaEncrypt || *mediaFetchWebDAV != "" {
		if err := runMediaBackupCommand(*dataDir, *mediaBackup, *mediaRestore, *mediaSnapshot, *mediaOutput, *mediaEncrypt, *mediaFetchWebDAV); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *showPaths {
		if err := printRecordingPaths(*dataDir, time.Now(), os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *mergeExisting {
		if *mergeOutput == "" {
			log.Fatal("укажите --output result.mp4 и список файлов part01.mp4 part02.mp4 ...")
		}
		var (
			bytes int64
			err   error
		)
		if *mergeEncoder == "copy" {
			bytes, err = mergeLegacyMP4(context.Background(), flag.Args(), *mergeOutput)
		} else {
			bytes, err = mediaprocess.MergePartsWithFFmpeg(context.Background(), flag.Args(), *mergeOutput, *mergeEncoder)
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Готовый файл: %s (%s); исходные части не удалены.\n", *mergeOutput, humanBytes(bytes))
		return
	}
	if *repairMP4 != "" {
		if *repairFolder != "" || *remuxFile != "" || *mergeExisting || len(flag.Args()) != 0 {
			log.Fatal("--repair-mp4 нельзя объединять с другими режимами обработки")
		}
		paths, err := findRecoverableMP4(*repairMP4)
		if err != nil {
			log.Fatal(err)
		}
		target := *mergeOutput
		if target == "" {
			stem := filepath.Clean(*repairMP4)
			if !strings.HasSuffix(stem, " - parts") {
				log.Fatal("укажите --output для папки, имя которой не заканчивается на ' - parts'")
			}
			target = strings.TrimSuffix(stem, " - parts") + ".mp4"
		}
		if ext := strings.ToLower(filepath.Ext(target)); ext != ".mp4" && ext != ".mov" {
			log.Fatal("--output должен быть .mp4 или .mov")
		}
		size, encoded, err := recoverSavedMP4(context.Background(), paths, target, *mergeEncoder)
		if err != nil {
			log.Fatalf("MP4-части сохранены, восстановление не удалось: %v", err)
		}
		kind := "без перекодирования"
		if encoded {
			kind = "с перекодированием (" + *mergeEncoder + ")"
		}
		fmt.Printf("Готовый файл %s: %s (%s), частей: %d.\nОригиналы сохранены.\n", kind, target, humanBytes(size), len(paths))
		return
	}
	if *repairFolder != "" {
		if *remuxFile != "" || *mergeExisting || *repairMP4 != "" || len(flag.Args()) != 0 {
			log.Fatal("--repair-ts нельзя объединять с другими операциями")
		}
		if *remuxFormat != "mp4" && *remuxFormat != "mov" {
			log.Fatal("--to: mp4 или mov")
		}
		paths, err := findRecoverableTS(*repairFolder)
		if err != nil {
			log.Fatal(err)
		}
		target := *mergeOutput
		if target == "" {
			base := strings.TrimSuffix(filepath.Clean(*repairFolder), " - parts")
			target = base + "." + *remuxFormat
		}
		if !strings.EqualFold(filepath.Ext(target), "."+*remuxFormat) {
			log.Fatal("расширение --output должно совпадать с --to")
		}
		bytes, encoded, err := recoverSavedTS(context.Background(), paths, target, *remuxFormat, *mergeEncoder)
		if err != nil {
			log.Fatalf("исходные части сохранены, объединение не удалось: %v", err)
		}
		if encoded {
			fmt.Printf("Готовый файл с перекодированием (%s): %s (%s), частей: %d.\nИсходные TS-файлы сохранены.\n", *mergeEncoder, target, humanBytes(bytes), len(paths))
		} else {
			fmt.Printf("Готовый файл без перекодирования: %s (%s), частей: %d.\nИсходные TS-файлы сохранены.\n", target, humanBytes(bytes), len(paths))
		}
		return
	}
	if *remuxFile != "" {
		if !strings.HasSuffix(strings.ToLower(*remuxFile), ".ts") {
			log.Fatal("для --remux укажите готовый .ts файл")
		}
		if *remuxFormat != "mp4" && *remuxFormat != "mov" {
			log.Fatal("--to: mp4 или mov")
		}
		target := strings.TrimSuffix(*remuxFile, filepath.Ext(*remuxFile)) + "." + *remuxFormat
		size, err := remuxTS(*remuxFile, target, *remuxFormat)
		if err != nil {
			log.Fatalf("TS сохранён: %v", err)
		}
		fmt.Printf("Готово без перекодирования: %s (%s)\nИсходный TS сохранён.\n", target, humanBytes(size))
		return
	}
	if *port < 1 || *port > 65535 {
		log.Fatal("неверный порт")
	}
	// Must lock BEFORE loading/migrating state or reopening in-flight jobs.
	exclusive, err := instance.Acquire(*dataDir)
	if err != nil {
		log.Fatalf("Jeyvo уже работает с этой папкой данных: %v", err)
	}
	defer exclusive.Close()
	st, err := newStore(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	if err = os.MkdirAll(*dataDir, 0700); err != nil {
		log.Fatal(err)
	}
	logfile, err := logging.NewRotatingLog(*dataDir)
	if err != nil {
		log.Fatal(err)
	}
	defer logfile.Close()
	if *tray {
		// Windows GUI apps have no valid console stdout. Never lose file logs.
		log.SetOutput(logfile)
	} else {
		log.SetOutput(io.MultiWriter(os.Stdout, logfile))
	}
	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(*port))
	if err != nil {
		log.Fatalf("порт %d занят или недоступен: %v", *port, err)
	}
	defer listener.Close()
	client := &http.Client{Timeout: 45 * time.Second}
	m := newManager(rootCtx, st, client)
	m.requestStop = stop
	if m.backups.initErr != nil {
		log.Printf("[warning] Расписание резервных копий недоступно: %v; захват видео продолжится", m.backups.initErr)
	}
	if m.queueErr != nil {
		log.Fatalf("Не удалось открыть очередь задач: %v", m.queueErr)
	}
	m.auth, err = newTwitchAuth(*dataDir, client)
	if err != nil {
		log.Fatal(err)
	}
	defer m.auth.CancelLogin()
	m.eventsub, err = newEventSubService(*dataDir, client)
	if err != nil {
		log.Fatal(err)
	}
	go m.eventsub.Run(rootCtx, m)
	go m.auth.RunValidator(rootCtx)
	m.recoverUnfinishedRecords()
	m.startBackgroundWorkers()
	m.sync()
	sub := webui.Static()
	// An extra listener is mandatory for remote access. Never publish the
	// unauthenticated 127.0.0.1 listener via Cloudflare or Tailscale Serve.
	st.setRemoteRuntime(remoteWebRuntime{Mode: "local"})
	configured := st.read().Settings
	if remoteMode(configured) != "local" {
		if !st.hasRemoteAccessKey() {
			st.setRemoteRuntime(remoteWebRuntime{Mode: "local", Error: "Нет ключа удалённого доступа"})
		} else if policy, addr, setupErr := configuredRemoteWebPolicy(configured, *port); setupErr != nil {
			st.setRemoteRuntime(remoteWebRuntime{Mode: "local", Error: setupErr.Error()})
			log.Printf("Удалённый доступ не запущен: %v", setupErr)
		} else if remoteListener, listenErr := net.Listen("tcp", addr); listenErr != nil {
			st.setRemoteRuntime(remoteWebRuntime{Mode: "local", Error: "Не удалось открыть защищённый порт"})
			log.Printf("Не удалось открыть удалённый порт %s: %v", addr, listenErr)
		} else {
			st.setRemoteRuntime(remoteWebRuntime{Mode: policy.mode, Address: addr, Port: policy.port, Origin: policy.origin, IP: configured.RemoteTailscaleIP})
			remoteServer := &http.Server{Addr: addr, Handler: newRemoteHandler(st, m, client, sub, policy), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second}
			defer remoteListener.Close()
			go func() {
				if err := remoteServer.Serve(remoteListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Printf("Удалённый HTTP: %v", err)
				}
			}()
			go func() {
				<-rootCtx.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = remoteServer.Shutdown(ctx)
			}()
			log.Printf("Защищённая удалённая панель %s слушает %s; вход только по ключу", policy.mode, addr)
		}
	}
	server := &http.Server{Addr: "127.0.0.1:" + strconv.Itoa(*port), Handler: newHandler(st, m, client, sub), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		<-rootCtx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	log.Printf("Jeyvo %s запущен на http://127.0.0.1:%d | данные: %s", version, *port, *dataDir)
	if *tray {
		serveErrors := make(chan error, 1)
		go func() { serveErrors <- server.Serve(listener) }()
		if trayErr := runTray(stop, "http://127.0.0.1:"+strconv.Itoa(*port), st.read().Settings.RecordingsDir); trayErr != nil {
			log.Printf("Tray: %v", trayErr)
			stop()
		}
		err = <-serveErrors
	} else {
		err = server.Serve(listener)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("Ошибка HTTP: %v", err)
	}
	stop()
	m.wait()
	log.Print("Остановлен")
}

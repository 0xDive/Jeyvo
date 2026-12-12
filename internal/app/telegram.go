package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

var telegramAPI = "https://api.telegram.org"

func sendTelegram(ctx context.Context, client *http.Client, config Settings, text string) error {
	if config.TelegramToken == "" || config.TelegramChatID == "" {
		return errors.New("Telegram не настроен")
	}
	body, _ := json.Marshal(map[string]any{"chat_id": config.TelegramChatID, "text": text, "disable_web_page_preview": true})
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", telegramAPI+"/bot"+config.TelegramToken+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("Telegram не ответил вовремя")
		}
		return fmt.Errorf("Telegram connection error: %s", strings.ReplaceAll(err.Error(), config.TelegramToken, "***"))
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1200))
	if resp.StatusCode != 200 {
		// Avoid ever including the bot token in error strings.
		var obj struct {
			Description string `json:"description"`
		}
		_ = json.Unmarshal(data, &obj)
		if obj.Description == "" {
			obj.Description = resp.Status
		}
		return fmt.Errorf("Telegram: %s", strings.ReplaceAll(obj.Description, config.TelegramToken, "***"))
	}
	return nil
}

func telegramStart(r Record) string {
	return fmt.Sprintf("🔴 Началась запись\nКанал: %s (%s)\nТрансляция: %s\nНачало: %s", r.Name, r.Platform, r.Title, r.StartedAt.Format("02.01.2006 15:04"))
}

func telegramEnd(r Record) string {
	head := "✅ Запись сохранена"
	if len(r.RemuxErrors) > 0 {
		head = "⚠️ Не удалось собрать запись в один файл"
	}
	if r.Status == "stopped" {
		head = "⏹ Запись остановлена"
	}
	if r.Status == "incomplete" {
		head = "⚠️ Запись прервана"
	}
	message := fmt.Sprintf("%s\nКанал: %s (%s)\nТрансляция: %s\nДлительность: %s\nРазмер: %s", head, r.Name, r.Platform, r.Title, humanTime(time.Duration(r.DurationSeconds*float64(time.Second))), humanBytes(r.Bytes))
	if len(r.Files) == 1 {
		message += "\nФайл: " + filepath.Base(r.Files[0].Path)
	} else if len(r.Files) > 1 {
		message += fmt.Sprintf("\nЧастей: %d", len(r.Files))
		folder := filepath.Dir(r.Files[0].Path)
		sameFolder := true
		for _, p := range r.Files[1:] {
			if filepath.Dir(p.Path) != folder {
				sameFolder = false
				break
			}
		}
		if sameFolder {
			message += "\nПапка: " + folder
		} else {
			for i, p := range r.Files {
				if i >= 3 {
					message += "\n…"
					break
				}
				message += "\n• " + filepath.Base(p.Path)
			}
		}
	}
	if r.MissingSegments > 0 {
		message += fmt.Sprintf("\nПотери HLS: %d сегментов", r.MissingSegments)
	}
	if r.AdsFiltered > 0 {
		message += fmt.Sprintf("\nРеклама Twitch: %s пропущено (%d сегментов)", humanTime(time.Duration(r.AdsSeconds*float64(time.Second))), r.AdsFiltered)
	}
	if len(r.RemuxErrors) > 0 {
		message += "\nИсходные TS/fMP4 сохранены. Причина указана в журнале."
	}
	return message
}

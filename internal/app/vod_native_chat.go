package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"time"

	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/twitchchat"
)

const nativeTwitchCommentsHash = "b70a3591ff0f4e0313d126c6a1502d79a1c02baebb288227c582044aa76adf6a"

var twitchVODEmoteID = regexp.MustCompile(`^[0-9]{1,16}$`)

type twitchVODChatPage struct {
	Data struct {
		Video *struct {
			Comments *struct {
				Edges []struct {
					Cursor string `json:"cursor"`
					Node   struct {
						ID        string  `json:"id"`
						Offset    float64 `json:"contentOffsetSeconds"`
						CreatedAt string  `json:"createdAt"`
						Commenter *struct {
							DisplayName string `json:"displayName"`
							Login       string `json:"login"`
						} `json:"commenter"`
						Message struct {
							Body      string `json:"body"`
							UserColor string `json:"userColor"`
							Badges    []struct {
								ID       string `json:"id"`
								Version  string `json:"version"`
								LegacyID string `json:"_id"`
							} `json:"userBadges"`
							Fragments []struct {
								Text  string `json:"text"`
								Emote *struct {
									ID       string `json:"emoticonID"`
									LegacyID string `json:"emoticon_id"`
								} `json:"emote"`
							} `json:"fragments"`
						} `json:"message"`
					} `json:"node"`
				} `json:"edges"`
				PageInfo struct {
					HasNextPage bool `json:"hasNextPage"`
				} `json:"pageInfo"`
			} `json:"comments"`
		} `json:"video"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

func nativeChatRequest(ctx context.Context, c *http.Client, vodID, cursor string) (twitchVODChatPage, error) {
	variables := map[string]any{"videoID": vodID}
	if cursor == "" {
		variables["contentOffsetSeconds"] = 0
	} else {
		variables["cursor"] = cursor
	}
	request := []map[string]any{{"operationName": "VideoCommentsByOffsetOrCursor", "variables": variables, "extensions": map[string]any{"persistedQuery": map[string]any{"version": 1, "sha256Hash": nativeTwitchCommentsHash}}}}
	raw, _ := json.Marshal(request)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, twitchGQL, bytes.NewReader(raw))
	if err != nil {
		return twitchVODChatPage{}, err
	}
	req.Header.Set("Client-ID", twitchClientID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://www.twitch.tv/videos/"+vodID)
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Jeyvo)")
	resp, err := c.Do(req)
	if err != nil {
		return twitchVODChatPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return twitchVODChatPage{}, fmt.Errorf("Twitch чат: HTTP %d", resp.StatusCode)
	}
	var results []twitchVODChatPage
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&results); err != nil {
		return twitchVODChatPage{}, fmt.Errorf("Twitch чат: JSON %w", err)
	}
	if len(results) != 1 {
		return twitchVODChatPage{}, errors.New("Twitch вернул неожиданный ответ чата")
	}
	result := results[0]
	if len(result.Errors) > 0 {
		// Never include raw GraphQL errors in diagnostics; they may echo request data.
		return twitchVODChatPage{}, errors.New("Twitch отклонил запрос VOD-чата: возможно, архив удалён или API изменился")
	}
	if result.Data.Video == nil || result.Data.Video.Comments == nil {
		return twitchVODChatPage{}, errors.New("Архив чата отсутствует или Twitch не даёт к нему доступ")
	}
	return result, nil
}
func nativeVODCommentToMessage(n struct {
	ID        string  `json:"id"`
	Offset    float64 `json:"contentOffsetSeconds"`
	CreatedAt string  `json:"createdAt"`
	Commenter *struct {
		DisplayName string `json:"displayName"`
		Login       string `json:"login"`
	} `json:"commenter"`
	Message struct {
		Body      string `json:"body"`
		UserColor string `json:"userColor"`
		Badges    []struct {
			ID       string `json:"id"`
			Version  string `json:"version"`
			LegacyID string `json:"_id"`
		} `json:"userBadges"`
		Fragments []struct {
			Text  string `json:"text"`
			Emote *struct {
				ID       string `json:"emoticonID"`
				LegacyID string `json:"emoticon_id"`
			} `json:"emote"`
		} `json:"fragments"`
	} `json:"message"`
}) (TwitchChatMessage, bool) {
	if n.Commenter == nil || math.IsNaN(n.Offset) || math.IsInf(n.Offset, 0) || n.Offset < 0 || n.Offset > 7*24*3600 {
		return TwitchChatMessage{}, false
	}
	username := firstNonempty(n.Commenter.DisplayName, n.Commenter.Login)
	if username == "" || len([]rune(username)) > 90 {
		return TwitchChatMessage{}, false
	}
	body := n.Message.Body
	if body == "" {
		for _, f := range n.Message.Fragments {
			body += f.Text
			if len(body) > 8192 {
				break
			}
		}
	}
	if body == "" {
		return TwitchChatMessage{}, false
	}
	if len([]rune(body)) > 4096 {
		body = string([]rune(body)[:4096])
	}
	msg := TwitchChatMessage{ID: n.ID, User: username, Text: body, AtSeconds: n.Offset, Color: twitchchat.ValidNicknameColor(n.Message.UserColor)}
	if t, err := time.Parse(time.RFC3339Nano, n.CreatedAt); err == nil {
		msg.Timestamp = t
	}
	for _, badge := range n.Message.Badges {
		name := firstNonempty(badge.ID, badge.LegacyID)
		if b := twitchchat.ParseBadges(name + "/" + badge.Version); len(b) > 0 && len(msg.Badges) < 6 {
			msg.Badges = append(msg.Badges, b[0])
		}
	}
	for _, part := range n.Message.Fragments {
		if part.Emote == nil || len(msg.TwitchEmotes) >= 30 {
			continue
		}
		code := part.Text
		id := firstNonempty(part.Emote.ID, part.Emote.LegacyID)
		if twitchVODEmoteID.MatchString(id) && code != "" && len(code) < 120 {
			msg.TwitchEmotes = append(msg.TwitchEmotes, TwitchNamedEmote{Code: code, ID: id})
		}
	}
	return msg, true
}

type nativeChatCheckpoint struct {
	VOD    string `json:"vod"`
	Cursor string `json:"cursor"`
	Count  int    `json:"count"`
	Bytes  int64  `json:"bytes"`
	Pages  int    `json:"pages"`
}

func (m *Manager) nativeImportTwitchChat(ctx context.Context, job jobs.Job, id vodIdentity, rec Record) error {
	if id.Platform != "twitch" {
		return errors.New("Только Twitch предоставляет поддерживаемый архив чата")
	}
	out := rec.OutputStem + ".chat.jsonl"
	if st, err := os.Lstat(out); err == nil {
		if st.Mode().IsRegular() {
			return errors.New("Чат уже сохранён — файл не будет перезаписан")
		}
		return errors.New("Небезопасный путь чата")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := rec.OutputStem + ".chat.jsonl.download"
	checkpoint := dir + ".checkpoint.json"
	state := nativeChatCheckpoint{VOD: id.ID}
	if b, e := os.ReadFile(checkpoint); e == nil {
		if len(b) > 4096 || json.Unmarshal(b, &state) != nil || state.VOD != id.ID || state.Pages < 0 || state.Pages > 50000 || state.Bytes < 0 || len(state.Cursor) > 4096 {
			return errors.New("Повреждён файл возобновления Twitch-чата")
		}
	}
	f, err := os.OpenFile(dir, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	stat, e := f.Stat()
	if e != nil {
		return e
	}
	if stat.Size() < state.Bytes {
		return errors.New("Неполный файл чата короче контрольной точки")
	}
	if err = f.Truncate(state.Bytes); err != nil {
		return err
	}
	if _, err = f.Seek(state.Bytes, 0); err != nil {
		return err
	}
	c := nativeVODClient(m.client)
	previous := state.Cursor
	for page := state.Pages; page < 50000; page++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var response twitchVODChatPage
		var err error
		for attempt := 0; attempt < 4; attempt++ {
			response, err = nativeChatRequest(ctx, c, id.ID, state.Cursor)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt == 3 {
				return fmt.Errorf("Twitch чат: страница %d: %w", page+1, err)
			}
			if !sleepContext(ctx, time.Duration(attempt+1)*time.Second) {
				return ctx.Err()
			}
		}
		comments := response.Data.Video.Comments
		if comments.PageInfo.HasNextPage && len(comments.Edges) == 0 {
			return errors.New("Twitch вернул пустую страницу с курсором продолжения")
		}
		for _, edge := range comments.Edges {
			msg, ok := nativeVODCommentToMessage(edge.Node)
			if !ok {
				continue
			}
			raw, err := json.Marshal(msg)
			if err != nil {
				return err
			}
			if state.Bytes+int64(len(raw)+1) > 2<<30 {
				return errors.New("Чат больше 2 ГиБ; файл сохранён для возобновления")
			}
			n, err := f.Write(append(raw, '\n'))
			if err != nil {
				return err
			}
			if n != len(raw)+1 {
				return io.ErrShortWrite
			}
			state.Bytes += int64(n)
			state.Count++
		}
		state.Pages = page + 1
		if len(comments.Edges) > 0 {
			state.Cursor = comments.Edges[len(comments.Edges)-1].Cursor
		}
		if comments.PageInfo.HasNextPage && (state.Cursor == "" || state.Cursor == previous) {
			return errors.New("Twitch вернул повторяющийся курсор страницы чата")
		}
		if err = f.Sync(); err != nil {
			return err
		}
		raw, _ := json.Marshal(state)
		tmp := checkpoint + ".next"
		err = os.WriteFile(tmp, raw, 0600)
		if err == nil {
			err = os.Rename(tmp, checkpoint)
		}
		if err != nil {
			return err
		}
		previous = state.Cursor
		m.setJobProgress(job.ID, Progress{Variant: "Twitch чат (Go)", Stage: fmt.Sprintf("Страниц: %d · сообщений: %d", state.Pages, state.Count), Bytes: state.Bytes, UpdatedAt: time.Now().UTC()})
		if !comments.PageInfo.HasNextPage {
			if err = f.Close(); err != nil {
				return err
			}
			if _, err = os.Lstat(out); err == nil {
				return errors.New("Чат появился во время импорта; перезапись запрещена")
			}
			if err = os.Rename(dir, out); err != nil {
				return err
			}
			_ = os.Remove(checkpoint)
			m.logJobDiagnostic("info", "processing", rec.ID, job.ID, "vod_chat_count", "Импортировано %d Twitch сообщений", state.Count)
			return nil
		}
		if !sleepContext(ctx, 80*time.Millisecond) {
			return ctx.Err()
		}
	}
	return errors.New("Twitch вернул слишком много страниц чата")
}

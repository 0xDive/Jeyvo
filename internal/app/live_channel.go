package app

import (
	"context"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// The worker's channel field is immutable once the worker starts: its ID is
// used throughout capture accounting. Configuration updates are published
// separately so an edited channel does not cancel an active recording.
func (w *worker) liveConfig() *recorder.LiveConfig[Channel] {
	w.liveOnce.Do(func() { w.live = recorder.NewLiveConfig(w.channel) })
	return w.live
}

func (w *worker) currentChannel() Channel {
	return w.liveConfig().Current()
}

func (w *worker) publishChannel(ch Channel) {
	w.liveConfig().Update(ch)
}

// Chat capture is a separate lifecycle within the video session. Enabling
// chat halfway through a live recording starts appending to the same JSONL;
// disabling chat stops IRC without closing or splitting the HLS capture.
// The session's immutable source/login is deliberately retained if someone
// edits the channel URL while the original VOD is still being recorded.
func (m *Manager) manageSessionChat(ctx context.Context, w *worker, rec Record, source Channel) {
	if rec.ChatFile == "" || (m.eventsub == nil && m.testChatCapture == nil) {
		return
	}
	var cancelChat context.CancelFunc
	var chatDone chan struct{} // non-nil until the previous writer has exited
	var interruptedByUser bool
	var retryAt time.Time
	failures := 0
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	defer func() {
		if cancelChat != nil {
			cancelChat()
		}
		if chatDone != nil {
			select {
			case <-chatDone:
			case <-time.After(2 * time.Second):
			}
		}
	}()

	for ctx.Err() == nil {
		enabled := w.currentChannel().Profile.ChatEnabled
		if !enabled && cancelChat != nil {
			// Do not start another IRC writer until this one has closed.
			// Stopping chat must never cancel the video capture context.
			cancelChat()
			cancelChat = nil
			interruptedByUser = true
			m.logDiagnostic("info", "recording", rec.ChannelID, rec.ID, "chat_capture_stopped", "Чат %s: архивирование выключено; видеозапись продолжается", rec.Name)
		}
		if enabled && chatDone == nil && (retryAt.IsZero() || !time.Now().Before(retryAt)) {
			chatCtx, stop := context.WithCancel(ctx)
			cancelChat = stop
			completed := make(chan struct{})
			chatDone = completed
			ch := source
			ch.Profile.ChatEnabled = true
			go func() {
				defer close(completed)
				if m.testChatCapture != nil {
					m.testChatCapture(chatCtx, rec, ch)
				} else {
					m.recordChat(chatCtx, rec, ch)
				}
			}()
			if m.testChatCapture == nil {
				go m.captureChatEmotes(chatCtx, rec)
			}
			interruptedByUser = false
			m.logDiagnostic("info", "recording", rec.ChannelID, rec.ID, "chat_capture_started", "Чат %s: архивирование включено для текущей записи", rec.Name)
		}
		select {
		case <-ctx.Done():
			return
		case <-w.liveConfig().Changes():
		case <-poll.C:
		case <-chatDone:
			// A terminated IRC worker must be fully reaped before a restart.
			// Reconnect errors normally retry inside recordChat; a fatal
			// failure gets bounded backoff here instead of a tight loop.
			if cancelChat != nil {
				cancelChat()
			}
			cancelChat = nil
			chatDone = nil
			if interruptedByUser {
				m.setChatArchiveStatus(rec.ChannelID, rec.ID, "disabled", nil)
				failures = 0
				retryAt = time.Time{}
			} else {
				failures++
				retryAt = time.Now().Add(chatRetryDelay(failures))
			}
		}
	}
}

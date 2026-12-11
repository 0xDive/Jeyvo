package app

import (
	"context"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// Maintain the persisted JSON schema while the schedule implementation lives
// independently of the application manager.
type CaptureWindow = recorder.Window
type ChannelAutomation = recorder.Automation

func newCaptureGate() *recorder.Gate[*worker] {
	return recorder.NewGate(func(w *worker) int { return w.currentChannel().Automation.Priority })
}

func (m *Manager) acquireCaptureSlot(ctx context.Context, w *worker) bool {
	queuedLogged := false
	for ctx.Err() == nil {
		if !recorder.AllowsAt(w.currentChannel().Automation, time.Now()) {
			m.captureGate.Release(w)
			return false
		}
		limit := m.store.read().Settings.MaxConcurrentCaptures
		if ok, changed := m.captureGate.TryAcquire(w, limit); ok {
			return true
		} else {
			if !queuedLogged {
				queuedLogged = true
				m.logDiagnostic("info", "automation", w.channel.ID, "", "capture_queued", "%s: эфир обнаружен, запись ожидает свободного слота", w.channel.Name)
			}
			m.setStatus(w, "queued", "Эфир идёт · ожидание свободного слота записи", 0, nil)
			timer := time.NewTimer(5 * time.Second)
			select {
			case <-ctx.Done():
			case <-w.liveConfig().Wakes():
			case <-changed:
			case <-timer.C:
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	m.captureGate.Release(w)
	return false
}

func (m *Manager) automationStatus(ch Channel, now time.Time) map[string]any {
	open := recorder.AllowsAt(ch.Automation, now)
	loc, _ := recorder.Location(ch.Automation)
	timezone := "local"
	if loc != nil {
		timezone = loc.String()
	}
	return map[string]any{"window_open": open, "timezone": timezone, "next_change_at": recorder.NextTransition(ch.Automation, now)}
}

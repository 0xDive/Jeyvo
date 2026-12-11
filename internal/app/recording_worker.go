package app

import (
	"context"
	"fmt"
	"time"

	"github.com/0xDive/jeyvo/internal/recorder"
)

// runWorker coordinates polling and sessions; the published channel state and
// interruptible waits are owned by recorder.LiveConfig, not Manager.
func (m *Manager) runWorker(ctx context.Context, w *worker) {
	defer m.captureGate.Release(w)
	lastProbeFailure := ""
	probeFailures := 0
	for ctx.Err() == nil {
		ch := w.currentChannel()
		settings := applyChannelProfile(m.store.read().Settings, ch)
		if !recorder.AllowsAt(ch.Automation, time.Now()) {
			next := recorder.NextTransition(ch.Automation, time.Now())
			detail := "Запись разрешена только в заданные часы"
			if next != nil {
				detail = "Следующее окно: " + next.In(time.Local).Format("02.01 15:04")
			}
			m.setStatus(w, "scheduled", detail, 0, nil)
			if !w.liveConfig().Wait(ctx, 5*time.Second) {
				break
			}
			continue
		}
		m.setStatus(w, "checking", "Проверка эфира", 0, nil)
		info, err := m.probeChannel(ctx, ch)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			probeFailures++
			if probeFailures == 3 {
				m.sendAlert("probe_error", ch.ID, "", ch.ID, fmt.Sprintf("⚠️ Jeyvo: канал %s недоступен после 3 проверок. Проверьте журнал диагностики.", ch.Name))
			}
			m.setStatus(w, "error", redactDiagnostics(shortError(err)), 0, nil)
			m.probeFailure(w, err)
			if lastProbeFailure != shortError(err) {
				m.logDiagnostic("warning", "connection", ch.ID, "", classifyCaptureFailure(err), "%s: ошибка проверки эфира: %s", ch.Name, shortError(err))
				lastProbeFailure = shortError(err)
			}
			if ch.Automation.PauseAfterErrors > 0 && probeFailures >= ch.Automation.PauseAfterErrors {
				until := time.Now().Add(time.Duration(ch.Automation.PauseMinutes) * time.Minute)
				m.setStatus(w, "cooldown", "Пауза после ошибок до "+until.Format("15:04"), 0, nil)
				m.logDiagnostic("warning", "automation", ch.ID, "", "probe_cooldown", "%s: пауза на %d мин после %d ошибок проверки эфира", ch.Name, ch.Automation.PauseMinutes, probeFailures)
				m.setCooldownUntil(w, until)
				// A manual 'check now' can explicitly interrupt this cooldown.
				if !w.liveConfig().WaitUntil(ctx, until) {
					break
				}
				m.clearReconnectWait(w)
				probeFailures = 0
			} else if !w.liveConfig().Wait(ctx, time.Duration(maxInt(settings.PollInterval, 1))*time.Second) {
				break
			}
			continue
		}
		lastProbeFailure = ""
		probeFailures = 0
		if !info.Live {
			m.setStatus(w, "offline", "Не в эфире", 0, nil)
			if !w.liveConfig().Wait(ctx, time.Duration(maxInt(settings.PollInterval, 1))*time.Second) {
				break
			}
			continue
		}
		m.mu.RLock()
		lock := m.recordLocks[ch.ID]
		m.mu.RUnlock()
		lock.Lock()
		if ctx.Err() == nil && m.acquireCaptureSlot(ctx, w) {
			if ctx.Err() == nil && recorder.AllowsAt(ch.Automation, time.Now()) {
				sessionCtx, stopSchedule := recorder.CaptureContext(ctx, ch.Automation)
				m.recordSession(sessionCtx, w, info, settings, ch)
				stopSchedule()
			}
			m.captureGate.Release(w)
		}
		lock.Unlock()
		if ctx.Err() != nil {
			break
		}
		// Prevent a tight loop if the platform continues advertising a non-recordable stream.
		if !w.liveConfig().Wait(ctx, time.Duration(maxInt(settings.PollInterval, 1))*time.Second) {
			break
		}
	}
	// A canceled worker must not overwrite status of its newly restarted replacement.
}

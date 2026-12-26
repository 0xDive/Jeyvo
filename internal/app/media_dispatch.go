package app

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/0xDive/jeyvo/internal/ffmpeg"
	"github.com/0xDive/jeyvo/internal/jobs"
	"github.com/0xDive/jeyvo/internal/mediaverify"
)

// processMediaJobs is the only consumer of CPU/disk-intensive operations.
// Work stays Pending until this dispatcher is ready to execute it.
func (m *Manager) processMediaJobs(ctx context.Context) {
	if err := (jobs.Dispatcher{
		Queue:   m.queue,
		Execute: m.executeMediaJob,
		OnError: func(err error) { m.logEvent("error", "Очередь видео: %v", err) },
	}).Run(ctx); err != nil {
		m.logEvent("error", "Очередь видео недоступна: %v", err)
	}
}

// The queue lifecycle is deliberately independent of the recorder: only
// execution, error policy and user-facing events remain in this package.
func (m *Manager) executeMediaJob(ctx context.Context, job jobs.Job) {
	result := (jobs.Processor{
		Queue:      m.queue,
		Registry:   m.jobRegistry,
		Execute:    m.runMediaJob,
		Retry:      mediaRetryPolicy,
		OnFinished: func(j jobs.Job) { m.clearJobProgress(j.ID) },
	}).Process(ctx, job)
	switch result.Outcome {
	case jobs.OutcomeCancelled:
		if job.Kind == jobs.Finalize {
			m.markCancelledFinalization(job.RecordID)
		}
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "cancelled", "Обработка %s: остановлена пользователем", job.RecordID)
	case jobs.OutcomeInterrupted:
		// Shutdown is not a failed conversion. Queue.Open recovers the lease.
		return
	case jobs.OutcomeFailed:
		m.reportMediaJobFailure(job, result.Err)
	case jobs.OutcomeCompleted:
		m.reportMediaJobSuccess(job)
	case jobs.OutcomeTransitionError:
		m.logEvent("error", "Не удалось подтвердить состояние задачи %s: %v", job.ID, result.TransitionErr)
	}
}

func mediaRetryPolicy(job jobs.Job, err error) (time.Duration, int) {
	if job.Kind == jobs.Repair && errors.Is(err, errArchivePending) && strings.HasPrefix(job.ID, "fill_") {
		return 5 * time.Minute, 4
	}
	if job.Kind == jobs.Finalize {
		if errors.Is(err, errNeedsAttention) {
			return 0, job.Attempts // explicit retry after a media assembly problem
		}
		return time.Duration(1<<minInt(job.Attempts, 7)) * time.Second, 5
	}
	// All other media operations require explicit retry after an error.
	return 0, job.Attempts
}

func (m *Manager) runMediaJob(ctx context.Context, job jobs.Job) error {
	ctx = m.withJobMediaDiagnostics(ctx, job)
	ctx = mediaverify.WithDecodeCache(ctx)
	reserve := m.store.read().Settings.MinFreeGB
	limits := ffmpeg.Resources{}
	if job.Kind == jobs.Finalize {
		var opts processingSettings
		if json.Unmarshal([]byte(job.Body), &opts) == nil {
			reserve = max(reserve, opts.MinFreeGB)
		}
	}
	if reserve > 0 {
		limits.CheckSpace = func(path string) error { return requireDiskSpace(path, reserve, availableDiskSpace) }
	}
	if active, queued := m.captureGate.Counts(); active+queued > 0 {
		limits.Threads = max(1, runtime.GOMAXPROCS(0)/2)
	}
	ctx = ffmpeg.WithResources(ctx, limits)
	switch job.Kind {
	case jobs.Finalize:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "started", "Обработка записи %s: задача запущена", job.RecordID)
		return m.runFinalize(ctx, job)
	case jobs.Repair:
		return m.repairRecord(ctx, job)
	case jobs.PrepareSources:
		return m.prepareRecoverySources(ctx, job)
	case jobs.Transcode:
		return m.runTranscode(ctx, job)
	case jobs.ImportVOD:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_import_started", "Импорт VOD запущен: задача выполняется собственным Go загрузчиком")
		return m.runVODImport(ctx, job)
	case jobs.QualityMap:
		return m.createQualityMap(ctx, job)
	case jobs.Clip:
		return m.runClip(ctx, job)
	case jobs.Verify:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "verify_started", "Проверка записи %s: задача запущена", job.RecordID)
		return m.verifyRecording(ctx, job)
	default:
		return errors.New("неподдерживаемый тип задачи")
	}
}

func (m *Manager) reportMediaJobFailure(job jobs.Job, err error) {
	switch job.Kind {
	case jobs.Finalize:
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "failed", "Обработка %s: %s", job.RecordID, shortError(err))
		if errors.Is(err, errNeedsAttention) || job.Attempts >= 5 {
			m.alertProcessing(job.RecordID, false, shortError(err))
		}
	case jobs.ImportVOD:
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "vod_import_failed", "Импорт VOD не завершён: %s", redactDiagnostics(err.Error()))
	case jobs.Transcode:
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "transcode_failed", "H.265: ошибка перекодирования: %v", shortError(err))
		m.alertProcessing(job.RecordID, false, "H.265: "+shortError(err))
	case jobs.PrepareSources:
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "source_prepare_failed", "Подготовка исходников %s: %v", job.RecordID, shortError(err))
	case jobs.Repair:
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "repair_failed", "Восстановление %s: %v", job.RecordID, redactDiagnostics(err.Error()))
	case jobs.Verify:
		m.logJobDiagnostic("warning", "processing", job.RecordID, job.ID, "verify_failed", "Проверка видео: %s", shortError(err))
	}
}

func (m *Manager) reportMediaJobSuccess(job jobs.Job) {
	switch job.Kind {
	case jobs.Finalize:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "finished", "Обработка %s: задача завершена", job.RecordID)
		m.alertProcessing(job.RecordID, true, "")
	case jobs.ImportVOD:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "vod_import_done", "Импорт VOD завершён")
	case jobs.Transcode:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "transcode_done", "H.265: варианты качества готовы")
		m.alertProcessing(job.RecordID, true, "H.265: версии качества готовы")
	case jobs.PrepareSources:
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "source_prepared", "Подтверждённые источники подготовлены; поставлена безопасная сборка")
	case jobs.Verify:
		_, _ = m.queue.ResolveRecordFailures(job.RecordID, "verified", jobs.Verify, jobs.Repair, jobs.Finalize)
		m.logJobDiagnostic("info", "processing", job.RecordID, job.ID, "verify_done", "Полная проверка записи %s завершена", job.RecordID)
	}
}

// A cancelled finalizer must not leave a recording permanently marked as
// "finalizing". Never overwrite a committed output or change original parts.
func (m *Manager) markCancelledFinalization(id string) {
	for _, rec := range m.store.read().Recordings {
		if rec.ID != id || rec.Status != "finalizing" {
			continue
		}
		rec.Status = "incomplete"
		rec.Reason = "Сборка остановлена пользователем; исходные части сохранены"
		if err := m.store.updateRecord(rec); err != nil {
			m.logEvent("warning", "Не удалось обновить статус отменённой обработки: %v", err)
		}
		return
	}
}

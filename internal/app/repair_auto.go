package app

import (
	"context"
	"fmt"

	"github.com/0xDive/jeyvo/internal/mediadiag"
)

// Auto never silently chooses CPU re-encoding. The copy attempt has its own
// safety gates; fallback GPU encoding uses the independently decoded parts.
func automaticRepairGPU(ctx context.Context) (string, error) {
	caps := probeVideoCapabilities(ctx)
	backend, err := chooseGPU(Settings{VideoMode: VideoH264, GPUBackend: "auto"}, caps)
	if err != nil {
		return "", fmt.Errorf("безопасное копирование не удалось, а аппаратное H.264 недоступно: %w (можно выбрать CPU вручную)", err)
	}
	return configuredGPUEncoder(Settings{VideoMode: VideoH264}, backend)
}

// Record only the decision, not the original FFprobe error: errors sometimes
// contain local file paths that should not appear in exported diagnostics.
func reportAutomaticRepairChoice(ctx context.Context, backend string) {
	mediadiag.Emit(ctx, mediadiag.Event{
		Tool: "ffmpeg", Stage: "decision",
		Message: "Безопасное объединение без перекодирования отклонено; восстановление переключено на аппаратное H.264 кодирование",
		Details: map[string]string{"mode": "gpu", "video_encoder": backend},
	})
}

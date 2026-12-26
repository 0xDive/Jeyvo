// Package postprocess contains durable finalization decisions that can be
// evaluated without a Manager, encoder, queue, or HTTP server.
package postprocess

import (
	"os"
	"path/filepath"
	"strings"
)

// Options is the persisted processing-job snapshot, intentionally excluding
// account credentials and live application settings. Field names and JSON tags
// are part of the existing on-disk queue format.
type Options struct {
	MinFreeGB         int    `json:"min_free_gb,omitempty"`
	OutputContainer   string `json:"output_container"`
	KeepSourceTS      bool   `json:"keep_source_ts"`
	DisableJoinEncode bool   `json:"disable_join_encode,omitempty"`
	VideoMode         string `json:"video_mode"`
	GPUBackend        string `json:"gpu_backend"`
	EncodeProfile     string `json:"encode_profile,omitempty"`
	HardwareDecode    bool   `json:"hardware_decode,omitempty"`
	VerifyMode        string `json:"verify_mode"`
}

// WithDefaults applies the historical decoding defaults, including when
// loading jobs created by an older Jeyvo release.
func (o Options) WithDefaults() Options {
	if o.OutputContainer == "" {
		o.OutputContainer = "mp4"
	}
	if o.VideoMode == "" {
		o.VideoMode = "copy"
	}
	if o.GPUBackend == "" {
		o.GPUBackend = "auto"
	}
	if o.VerifyMode == "" {
		o.VerifyMode = "fast"
	}
	return o
}

// InferStem reconstructs an output stem from either the current .jeyvo work
// directory layout or the older " - parts" layout.
func InferStem(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(filepath.Dir(dir)) == ".jeyvo" {
		return filepath.Join(filepath.Dir(filepath.Dir(dir)), filepath.Base(dir))
	}
	if strings.HasSuffix(dir, " - parts") {
		return strings.TrimSuffix(dir, " - parts")
	}
	return strings.TrimSuffix(path, filepath.Ext(path))
}

// CommittedOutput identifies the narrow crash window between committing a
// final output to disk and acknowledging its job. A partial, stale, relocated
// or symlinked output must never be treated as a finished recording.
func CommittedOutput(stem, path string, size int64, hasRemuxErrors bool) bool {
	if stem == "" || size <= 0 || hasRemuxErrors {
		return false
	}
	allowed := false
	for _, ext := range []string{".mp4", ".mov", ".ts"} {
		if filepath.Clean(path) == filepath.Clean(stem+ext) {
			allowed = true
			break
		}
	}
	if !allowed {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == size
}

// RecoveredEndState preserves verified capture outcomes, but never guesses a
// successful stream completion after a crash when the outcome is ambiguous.
func RecoveredEndState(missingSegments uint64, captureEndState, status, reason string) string {
	if missingSegments > 0 {
		return "incomplete"
	}
	switch captureEndState {
	case "done", "stopped", "incomplete":
		return captureEndState
	}
	if status != "finalizing" {
		return "incomplete"
	}
	if reason == "HLS #EXT-X-ENDLIST" || strings.Contains(reason, "Площадка подтвердила завершение эфира") {
		return "done"
	}
	return "incomplete"
}

package app

import (
	"os"

	"github.com/0xDive/jeyvo/internal/capturestore"
)

// This small boundary translates application Part fields to the storage
// representation. Capture metadata and its JSON format belong to capturestore.
type segmentCheckpoint = capturestore.Checkpoint

func checkpointFile(path string) string { return capturestore.CheckpointPath(path) }

func captureStorePart(part Part) capturestore.Part {
	return capturestore.Part{Path: part.Path, Bytes: part.Bytes, Duration: part.Duration, BoundaryReason: part.BoundaryReason}
}
func applicationPart(part capturestore.Part) Part {
	return Part{Path: part.Path, Bytes: part.Bytes, Duration: part.Duration, BoundaryReason: part.BoundaryReason}
}
func saveSegmentCheckpoint(path string, part Part, n int, sequence uint64, missing uint64, data ...[]byte) error {
	return saveSegmentCheckpointWithAudioClock(path, part, n, sequence, missing, nil, nil, data...)
}
func saveSegmentCheckpointWithRewrite(path string, part Part, n int, sequence uint64, missing uint64, rewrite *TSRewriteState, data ...[]byte) error {
	return saveSegmentCheckpointWithAudioClock(path, part, n, sequence, missing, rewrite, nil, data...)
}
func saveSegmentCheckpointWithAudioClock(path string, part Part, n int, sequence uint64, missing uint64, rewrite *TSRewriteState, clock *uint64, data ...[]byte) error {
	return capturestore.Save(path, captureStorePart(part), n, sequence, missing, rewrite, clock, data...)
}
func loadSegmentCheckpoint(path string) (segmentCheckpoint, error) { return capturestore.Load(path) }
func validateCheckpointTail(f *os.File, cp segmentCheckpoint) error {
	return capturestore.ValidateTail(f, cp)
}
func repairCheckpointTempFile(path string) (string, error) { return capturestore.RepairTempFile(path) }

func cleanupRecoveryCheckpoints(stem string) { capturestore.CleanupCheckpoints(stem) }
func findPendingCapture(stem string, index int) (string, error) {
	return capturestore.FindPending(stem, index)
}
func checkpointTSPath(stem string, index int) string { return capturestore.TSPath(stem, index) }
func resumeCaptureCheckpoint(stem string, index int, trustedBytes ...int64) (*os.File, Part, segmentCheckpoint, error) {
	f, part, cp, err := capturestore.Resume(stem, index, trustedBytes...)
	return f, applicationPart(part), cp, err
}

// Kept as an application-local adapter for VOD's native file writer.
func writeAll(file *os.File, data []byte) error { return capturestore.WriteAll(file, data) }

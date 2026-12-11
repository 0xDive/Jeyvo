package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/0xDive/jeyvo/internal/capturestore"
)

// sealCheckpointedPart adapts capturestore's verified file handoff to the
// application's richer Part, preserving the boundary reason and record API.
func sealCheckpointedPart(stem string, index int, part Part) (Part, error) {
	sealed, err := capturestore.Seal(stem, index, captureStorePart(part))
	if err != nil {
		return part, err
	}
	part.Path, part.Bytes, part.Duration = sealed.Path, sealed.Bytes, sealed.Duration
	return part, nil
}

// prepareCaptureForFinalization is deliberately run in the background finalize
// job, not the live capture thread. It is safe to repeat after an interrupted
// finalization, and never changes an existing, completed source part.
func prepareCaptureForFinalization(ctx context.Context, rec *Record) error {
	stem := rec.OutputStem
	if stem == "" {
		stem = rec.outputStem
	}
	for i, original := range rec.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		wasPending := strings.HasSuffix(original.Path, ".part")
		if !wasPending {
			continue
		}
		part, err := sealCheckpointedPart(stem, i+1, original)
		if err != nil {
			return err
		}
		rec.Files[i] = part

		if !rec.SourceHasSeparateAudio {
			continue
		}
		// A separated HLS rendition has TWO independently committed files.
		// Sealing video alone is not enough to claim a completed MP4. Close
		// and verify the audio source first, then mux only in this worker.
		audioStem := stem + ".audio"
		audioPending, err := findPendingCapture(audioStem, i+1)
		if err != nil {
			return fmt.Errorf("аудиодорожка части %d: %w", i+1, err)
		}
		if audioPending == "" {
			return fmt.Errorf("часть %d: отсутствует ожидаемая контрольная точка аудиодорожки; видео сохранено отдельно", i+1)
		}
		audioPart, err := sealCheckpointedPart(audioStem, i+1, Part{Path: audioPending})
		if err != nil {
			return fmt.Errorf("аудиодорожка части %d: %w", i+1, err)
		}
		joined := filepath.Join(workDirFor(stem), fmt.Sprintf("part-%04d-mux.mp4", i+1))
		size, err := muxSeparateTracks(ctx, part.Path, audioPart.Path, joined)
		if err != nil {
			return fmt.Errorf("раздельные дорожки части %d сохранены, но не объединены: %w", i+1, err)
		}
		rec.Files[i] = Part{Path: joined, Bytes: size, Duration: part.Duration, BoundaryReason: part.BoundaryReason}
		if source, ok := verifiedPublishedSource(stem, i+1, part); ok && !originalSourceAlreadyRegistered(rec.SourceFiles, source) {
			rec.SourceFiles = append(rec.SourceFiles, source)
		}
		if source, ok := verifiedPublishedSource(audioStem, i+1, audioPart); ok && !originalSourceAlreadyRegistered(rec.SourceFiles, source) {
			rec.SourceFiles = append(rec.SourceFiles, source)
		}
	}
	// A defensive final check. A partial suffix is NEVER a source for a mux.
	for _, part := range rec.Files {
		if strings.HasSuffix(part.Path, ".part") {
			return errors.New("осталась незавершённая часть без подтверждённой контрольной точки")
		}
	}
	rec.Bytes, rec.DurationSeconds = 0, 0
	for _, part := range rec.Files {
		rec.Bytes += part.Bytes
		rec.DurationSeconds += part.Duration
	}
	return nil
}

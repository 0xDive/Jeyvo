package app

import (
	"context"
	"sync/atomic"
)

type pairedCapturePauseKey struct{}

// A transient video failure may intentionally cancel its sibling audio
// downloader. Only this explicit coordinator flag permits saving the sibling
// checkpoint as resumable; normal application/user cancellation seals media.
func pairedCapturePause(ctx context.Context) bool {
	flag, _ := ctx.Value(pairedCapturePauseKey{}).(*atomic.Bool)
	return flag != nil && flag.Load()
}

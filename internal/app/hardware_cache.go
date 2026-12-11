package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/0xDive/jeyvo/internal/atomicfile"
)

// videoCapabilitiesCache remembers the FFmpeg encoder list across Jeyvo
// restarts. A normal settings page request never starts FFmpeg when the cached
// executable is unchanged. Explicit refresh and changes to the FFmpeg binary
// trigger another scan. The actual encoder/driver is still validated by FFmpeg
// when a recording is encoded, because an encoder being listed is not a GPU
// availability guarantee.
type videoCapabilitiesCache struct {
	mu     sync.Mutex
	path   string
	loaded bool
	saved  cachedVideoCapabilities
}

const videoCapabilitiesCacheSchema = 1

type cachedVideoCapabilities struct {
	Schema            int               `json:"schema"`
	FFmpegFingerprint string            `json:"ffmpeg_fingerprint"`
	CheckedAt         time.Time         `json:"checked_at"`
	Capabilities      VideoCapabilities `json:"capabilities"`
}

func newVideoCapabilitiesCache(dataDir string) *videoCapabilitiesCache {
	return &videoCapabilitiesCache{path: filepath.Join(dataDir, "hardware-cache.json")}
}

// Do not execute FFmpeg here; only check the executable's on-disk metadata.
// A changed path, binary size or modification time invalidates the cache.
// Device/driver changes without an FFmpeg change are handled by manual refresh
// or an error during actual encoding (not by launching a process on page load).
func ffmpegFingerprint() string {
	path, err := locateFFmpeg()
	if err != nil {
		// PATH can change while FFmpeg is absent. Include the explicit FFmpeg
		// override to make a new configuration invalidating as well.
		return fmt.Sprintf("%s|missing|%s|%s", runtime.GOOS, os.Getenv("JEYVO_FFMPEG"), os.Getenv("PATH"))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Sprintf("%s|not-stat-able|%s", runtime.GOOS, abs)
	}
	return fmt.Sprintf("%s|%s|%d|%d", runtime.GOOS, abs, info.Size(), info.ModTime().UnixNano())
}

func (c *videoCapabilitiesCache) load() {
	if c.loaded {
		return
	}
	c.loaded = true
	raw, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var cache cachedVideoCapabilities
	if json.Unmarshal(raw, &cache) != nil || cache.Schema != videoCapabilitiesCacheSchema {
		return
	}
	c.saved = cache
}

func (c *videoCapabilitiesCache) get(ctx context.Context, force bool) VideoCapabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.load()
	fingerprint := ffmpegFingerprint()
	if !force && c.saved.Schema == videoCapabilitiesCacheSchema && c.saved.FFmpegFingerprint == fingerprint {
		return c.saved.Capabilities
	}

	// Scan only when first needed or explicitly requested, or when FFmpeg
	// changes. No periodic expiry means no surprise CMD flash from a timer.
	capabilities := probeVideoCapabilities(ctx)
	c.saved = cachedVideoCapabilities{
		Schema:            videoCapabilitiesCacheSchema,
		FFmpegFingerprint: fingerprint,
		CheckedAt:         time.Now(),
		Capabilities:      capabilities,
	}
	// Failed cache writes should not break a recording or settings page.
	// The next request in the same process still uses the memory copy.
	_ = c.persist()
	return capabilities
}

func (c *videoCapabilitiesCache) persist() error {
	data, err := json.MarshalIndent(c.saved, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(c.path, data, 0600)
}

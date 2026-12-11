package media

import (
	"io"
	"time"
)

// ByteProgress reports completed input bytes for native remux operations.
// The callback is synchronous and must be short; nil disables reporting.
type ByteProgress func(done, total int64)

type countingProgressReader struct {
	source   io.Reader
	done     *int64
	total    int64
	callback ByteProgress
	last     time.Time
}

func (r *countingProgressReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	*r.done += int64(n)
	if r.callback != nil && (time.Since(r.last) >= 500*time.Millisecond || *r.done >= r.total) {
		r.callback(*r.done, r.total)
		r.last = time.Now()
	}
	return n, err
}

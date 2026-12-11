package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Rotating logs prevent a persistent service from filling the entire drive.
// Rotates 8 MiB, retains four backups. Standard log uses Writer safely.
type RotatingLog struct {
	mu   sync.Mutex
	base string
	f    *os.File
	size int64
}

func NewRotatingLog(dataDir string) (*RotatingLog, error) {
	base := filepath.Join(dataDir, "app.log")
	f, err := os.OpenFile(base, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &RotatingLog{base: base, f: f, size: st.Size()}, nil
}

func (l *RotatingLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size+int64(len(b)) > 8<<20 {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *RotatingLog) rotate() error {
	if err := l.f.Close(); err != nil {
		return err
	}
	_ = os.Remove(fmt.Sprintf("%s.%d", l.base, 4))
	for i := 3; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", l.base, i)
		dst := fmt.Sprintf("%s.%d", l.base, i+1)
		_ = os.Rename(src, dst)
	}
	_ = os.Rename(l.base, l.base+".1")
	f, err := os.OpenFile(l.base, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	l.f = f
	l.size = 0
	return nil
}

func (l *RotatingLog) Close() error { l.mu.Lock(); defer l.mu.Unlock(); return l.f.Close() }

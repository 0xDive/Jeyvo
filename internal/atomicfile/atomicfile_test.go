package atomicfile

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestReplaceNeverLosesOldFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	if err := Write(p, []byte(`{"generation":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Write(p, []byte(`{"generation":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil || string(raw) != `{"generation":2}` {
		t.Fatalf("bad replacement: %q %v", raw, err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("private state readable by other users")
	}
}

func TestConcurrentWritesKeepCompleteContents(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file.json")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload := []byte{'a' + byte(i)}
			for j := 0; j < 10; j++ {
				if err := Write(p, payload, 0600); err != nil {
					t.Error(err)
				}
			}
		}(i)
	}
	wg.Wait()
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) != 1 {
		t.Fatalf("incomplete file: %q %v", raw, err)
	}
}

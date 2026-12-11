package media

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeMuxByteProgressAcrossTS(t *testing.T) {
	root := t.TempDir()
	fixture, err := os.ReadFile(filepath.Join("testdata", "avc_aac.ts"))
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(root, "one.ts"), filepath.Join(root, "two.ts")}
	for _, path := range paths {
		if err := os.WriteFile(path, fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}
	total := int64(len(fixture) * len(paths))
	count, last, callbacks := int64(-1), int64(-1), 0
	dest := filepath.Join(root, "joined.mp4")
	_, err = RemuxTSInputsProgressContext(context.Background(), paths, dest, "mp4", func(done, size int64) {
		if done < count || size != total || done > size {
			t.Fatalf("bad progress %d/%d (previous %d)", done, size, count)
		}
		count, last = done, size
		callbacks++
	})
	if err != nil {
		t.Fatal(err)
	}
	if callbacks < 2 || count != total || last != total {
		t.Fatalf("progress stalled: %d callbacks %d/%d", callbacks, count, last)
	}
	if st, err := os.Stat(dest); err != nil || st.Size() == 0 {
		t.Fatalf("result missing: %v", err)
	}
}

func TestNativeMuxByteProgressAcrossFMP4(t *testing.T) {
	root := t.TempDir()
	fixture, err := os.ReadFile(filepath.Join("testdata", "fmp4_avc_aac.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(root, "one.mp4"), filepath.Join(root, "two.mp4")}
	for _, path := range paths {
		if err := os.WriteFile(path, fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}
	total := int64(len(fixture) * len(paths) * 2)
	count, callbacks := int64(-1), 0
	_, err = JoinFragmentedMP4ProgressContext(context.Background(), paths, filepath.Join(root, "joined.mp4"), func(done, size int64) {
		if done < count || size != total || done > size {
			t.Fatalf("bad progress %d/%d after %d", done, size, count)
		}
		count = done
		callbacks++
	})
	if err != nil {
		t.Fatal(err)
	}
	if callbacks < 3 || count != total {
		t.Fatalf("incomplete progress %d callbacks %d/%d", callbacks, count, total)
	}
}

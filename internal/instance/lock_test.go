package instance

import "testing"

func TestOnlyOneServerMayOwnDataDirectory(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := Acquire(dir); err == nil {
		_ = second.Close()
		t.Fatal("another server acquired the same state directory")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Acquire(dir)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	_ = reopened.Close()
}

package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Regression for the storage composition meter: its categories must account
// for the scanned bytes, and "files scanned" must not include directories.
func TestStorageCompositionCountsFilesNotDirectories(t *testing.T) {
	_, manager, _, root := deleteFixture(t)
	one := filepath.Join(root, "Канал", "2026-10-16", "record.mp4")
	two := filepath.Join(root, "Канал", "2026-10-16", "note.json")
	if err := os.MkdirAll(filepath.Dir(one), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(one, make([]byte, 26), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(two, make([]byte, 74), 0600); err != nil {
		t.Fatal(err)
	}
	inventory, err := manager.scanStorage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if inventory.FilesScanned != 2 {
		t.Fatalf("expected two files, not directories: got %d", inventory.FilesScanned)
	}
	if inventory.UntrackedBytes != 26 || inventory.OtherBytes != 74 || inventory.TotalBytes != 100 {
		t.Fatalf("composition does not match files: %+v", inventory)
	}
	sum := inventory.ManagedBytes + inventory.TrashBytes + inventory.DeletingBytes +
		inventory.UntrackedBytes + inventory.RecoverableBytes + inventory.ScratchBytes + inventory.OtherBytes
	if sum != inventory.TotalBytes {
		t.Fatalf("meter categories sum %d differs from total %d", sum, inventory.TotalBytes)
	}
	if inventory.Partial {
		t.Fatal("small inventory unexpectedly partial")
	}
}

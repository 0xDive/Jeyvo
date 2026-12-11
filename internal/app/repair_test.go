package app

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFindRecoverableTS(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "2026-10-13 - stream - parts")
	if err := os.MkdirAll(folder, 0750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"часть 10.ts", "часть 1.ts", "часть 3.ts"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("not empty"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := findRecoverableTS(folder); err == nil {
		t.Fatal("missing 2nd chunk should be reported")
	}
	if err := os.Rename(filepath.Join(folder, "часть 10.ts"), filepath.Join(folder, "часть 02.ts")); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(folder, "часть 1.ts"), filepath.Join(folder, "часть 02.ts"), filepath.Join(folder, "часть 3.ts")}
	got, err := findRecoverableTS(folder)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected parts %v, err %v", got, err)
	}
}

func TestRepairTSOutputsOneMP4AndKeepsSourceFiles(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "stream - parts")
	if err := os.MkdirAll(folder, 0750); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("../media/testdata/high_bframes.ts")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 7; i++ {
		name := filepath.Join(folder, "часть 0"+string(rune('0'+i))+".ts")
		if err := os.WriteFile(name, fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := findRecoverableTS(folder)
	if err != nil || len(parts) != 7 {
		t.Fatalf("parts %v, err %v", parts, err)
	}
	target := filepath.Join(filepath.Dir(folder), "recovered.mp4")
	if _, err := remuxTSInputs(parts, target, "mp4"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		if _, err := os.Stat(part); err != nil {
			t.Fatalf("original chunk lost: %v", err)
		}
	}
}

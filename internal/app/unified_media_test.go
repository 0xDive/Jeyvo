package app

import (
	"os"
	"reflect"
	"testing"
)

func TestMediaWorkerReusesCurrentExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	actual, err := mediaBinary()
	if err != nil || actual != exe {
		t.Fatalf("expected self-executable %q: got %q, %v", exe, actual, err)
	}
	t.Setenv("JEYVO_MEDIA_BIN", "/path/that/does/not/exist")
	got, err := mediaBinary()
	if err != nil || got != exe {
		t.Fatalf("legacy media binary dependency unexpectedly used: %q %v", got, err)
	}
}

func TestMediaChildCommandDoesNotStartRecorder(t *testing.T) {
	q := transcodeRequest{Encoder: "libx265", Qualities: []string{"source", "720"}, CRF: 27, Threads: 2}
	got := mediaCommandArgs("input.mp4", "renders", q)
	want := []string{"media", "--input", "input.mp4", "--output-dir", "renders", "--encoder", "libx265", "--qualities", "source,720", "--crf", "27", "--threads", "2", "--json-progress"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("child args: got %v want %v", got, want)
	}
}

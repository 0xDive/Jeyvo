package app

import (
	"testing"
	"time"
)

// A live recorder continues to mutate progress and source file lists after
// persistence. Store records must never alias those mutable buffers.
func TestStoreRecordIsDetachedFromCaptureWorker(t *testing.T) {
	store, err := newStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ended := time.Now().UTC().Truncate(time.Second)
	expectedEnd := ended
	known := true
	record := Record{
		ID:                   "isolation-test",
		Files:                []Part{{Path: "capture.ts", Bytes: 188}},
		SourceFiles:          []Part{{Path: "source.ts", Bytes: 188}},
		RemuxErrors:          []string{"initial"},
		EndedAt:              &ended,
		ImportBroadcastKnown: &known,
	}
	assertSnapshot := func(wantBytes int64) {
		t.Helper()
		got := store.read().Recordings
		if len(got) != 1 || len(got[0].Files) != 1 || len(got[0].SourceFiles) != 1 {
			t.Fatalf("unexpected stored record: %+v", got)
		}
		if got[0].Files[0].Bytes != wantBytes || got[0].SourceFiles[0].Bytes != wantBytes ||
			got[0].RemuxErrors[0] != "initial" || got[0].EndedAt.Unix() != expectedEnd.Unix() || !*got[0].ImportBroadcastKnown {
			t.Fatalf("store retained references to the producer's record: %+v", got[0])
		}
	}
	if err := store.addRecord(record); err != nil {
		t.Fatal(err)
	}
	record.Files[0].Bytes = 999
	record.SourceFiles[0].Bytes = 999
	record.RemuxErrors[0] = "modified"
	*record.EndedAt = expectedEnd.Add(3 * time.Hour)
	*record.ImportBroadcastKnown = false
	assertSnapshot(188)

	// An update has the same ownership requirement as the first insert.
	record.Files[0].Bytes = 300
	record.SourceFiles[0].Bytes = 300
	record.RemuxErrors[0] = "initial"
	*record.EndedAt = expectedEnd
	*record.ImportBroadcastKnown = true
	if err := store.updateRecord(record); err != nil {
		t.Fatal(err)
	}
	record.Files[0].Bytes = 999
	record.SourceFiles[0].Bytes = 999
	*record.EndedAt = expectedEnd.Add(3 * time.Hour)
	*record.ImportBroadcastKnown = false
	assertSnapshot(300)
}

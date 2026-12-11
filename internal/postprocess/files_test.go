package postprocess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConcatenateKeepsOriginalsAndNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	first, second := filepath.Join(root, "part-0001.ts"), filepath.Join(root, "part-0002.ts")
	if err := os.WriteFile(first, []byte("segment one"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("segment two"), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "final.ts")
	n, err := Concatenate(context.Background(), []string{first, second}, target)
	if err != nil || n != int64(len("segment onesegment two")) {
		t.Fatalf("concat failed: %d, %v", n, err)
	}
	merged, err := os.ReadFile(target)
	if err != nil || string(merged) != "segment onesegment two" {
		t.Fatalf("unexpected concat content: %q %v", merged, err)
	}
	for _, source := range []string{first, second} {
		if _, err := os.Stat(source); err != nil {
			t.Fatalf("original source removed: %v", err)
		}
	}
	if _, err := Concatenate(context.Background(), []string{first, second}, target); err == nil {
		t.Fatal("preexisting final output was accepted")
	}
	merged, _ = os.ReadFile(target)
	if string(merged) != "segment onesegment two" {
		t.Fatal("preexisting final output was modified")
	}
	if _, err := os.Lstat(target + ".joining.part"); !os.IsNotExist(err) {
		t.Fatalf("temporary concatenation file leaked: %v", err)
	}
}

func TestConcatenateRejectsSamePathAndSymlinkInput(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "part.ts")
	if err := os.WriteFile(source, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Concatenate(context.Background(), []string{source}, source); err == nil {
		t.Fatal("an original was used as output")
	}
	symlink := filepath.Join(root, "alias.ts")
	if err := os.Symlink(source, symlink); err == nil {
		if _, err := Concatenate(context.Background(), []string{symlink}, filepath.Join(root, "merged.ts")); err == nil {
			t.Fatal("symbolic link accepted as verified input")
		}
	}
}

type errorAfterCalls struct {
	calls, limit int
}

func (*errorAfterCalls) Deadline() (time.Time, bool) { return time.Time{}, false }
func (*errorAfterCalls) Done() <-chan struct{}       { return nil }
func (*errorAfterCalls) Value(any) any               { return nil }
func (c *errorAfterCalls) Err() error {
	c.calls++
	if c.calls >= c.limit {
		return context.Canceled
	}
	return nil
}

func TestConcatenateCancellationLeavesNoOutput(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first.ts")
	if err := os.WriteFile(first, []byte(strings.Repeat("A", 3<<20)), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "finished.ts")
	ctx := &errorAfterCalls{limit: 5}
	if _, err := Concatenate(ctx, []string{first}, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation after staging began, got %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("canceled work published output: %v", err)
	}
	if _, err := os.Lstat(target + ".joining.part"); !os.IsNotExist(err) {
		t.Fatalf("canceled work left staged data: %v", err)
	}
}

func TestArchiveSourcesAlreadyPublishedAndForeignCollision(t *testing.T) {
	root := t.TempDir()
	stem := filepath.Join(root, "recording")
	folder := stem + " - sources"
	if err := os.MkdirAll(folder, 0750); err != nil {
		t.Fatal(err)
	}
	final := filepath.Join(folder, "source 01.ts")
	if err := os.WriteFile(final, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	got := ArchiveSources([]string{final}, stem, nil)
	if len(got) != 1 || got[0] != final {
		t.Fatalf("already published source moved: %+v", got)
	}
	if content, err := os.ReadFile(final); err != nil || string(content) != "original" {
		t.Fatalf("idempotent publication deleted source: %q %v", content, err)
	}
	foreign := filepath.Join(root, "working.ts")
	if err := os.WriteFile(foreign, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	got = ArchiveSources([]string{foreign}, stem, nil)
	if got[0] != foreign {
		t.Fatalf("foreign collision replaced source path: %+v", got)
	}
	if content, _ := os.ReadFile(final); string(content) != "original" {
		t.Fatalf("foreign file overwritten: %s", content)
	}
	if content, _ := os.ReadFile(foreign); string(content) != "different" {
		t.Fatalf("source overwritten: %s", content)
	}
}

func TestArchiveSourcesRefusesSymbolicLink(t *testing.T) {
	root := t.TempDir()
	stem := filepath.Join(root, "recording")
	foreign := filepath.Join(root, "foreign.ts")
	if err := os.WriteFile(foreign, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "source.ts")
	if err := os.Symlink(foreign, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	result := ArchiveSources([]string{link}, stem, nil)
	if result[0] != link {
		t.Fatal("symlink was published as source")
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("rejected source removed")
	}
}

func TestRecoveryStageRollbackCommitAndIdempotence(t *testing.T) {
	root := t.TempDir()
	stem := filepath.Join(root, "recording")
	work := filepath.Join(root, "working")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(work, "part-0001.ts")
	if err := os.WriteFile(source, []byte("original TS"), 0600); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(work, "part-0002.ts.part")
	if err := os.WriteFile(partial, []byte("not committed"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := StageRecovery(stem, []string{source, partial}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Complete || len(p.Created) != 1 || p.Paths[1] != partial {
		t.Fatalf("unexpected stage: %+v", p)
	}
	if _, err := os.Stat(p.Paths[0]); err != nil {
		t.Fatalf("published link absent: %v", err)
	}
	p.Rollback()
	if _, err := os.Lstat(p.Paths[0]); !os.IsNotExist(err) {
		t.Fatalf("rollback retained new link: %v", err)
	}
	if content, _ := os.ReadFile(source); string(content) != "original TS" {
		t.Fatal("rollback damaged source")
	}
	p, err = StageRecovery(stem, []string{source}, nil)
	if err != nil || !p.Complete || len(p.Created) != 1 {
		t.Fatalf("second stage: %+v %v", p, err)
	}
	// Simulates a durable history transaction by calling Commit only after
	// the resulting path has been recorded.
	p.Commit(nil)
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatal("committed old link was not removed")
	}
	q, err := StageRecovery(stem, []string{p.Paths[0]}, nil)
	if err != nil || len(q.Created) != 0 || !q.Complete || q.Paths[0] != p.Paths[0] {
		t.Fatalf("idempotent recovery failed: %+v %v", q, err)
	}
	q.Commit(nil)
	if _, err := os.Stat(p.Paths[0]); err != nil {
		t.Fatalf("committed source was removed: %v", err)
	}
	if _, err := os.Stat(partial); err != nil {
		t.Fatal("checkpointed partial was removed")
	}
}

func TestRecoveryRollbackNeverDeletesFileReplacedAfterStaging(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "working.ts")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := StageRecovery(filepath.Join(root, "show"), []string{source}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.Created[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Created[0], []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	p.Rollback()
	if content, _ := os.ReadFile(p.Created[0]); string(content) != "foreign" {
		t.Fatal("rollback removed an unrelated file")
	}
}

func TestPublicationRejectsSymlinkedDestinationDirectory(t *testing.T) {
	root := t.TempDir()
	stem := filepath.Join(root, "recording")
	foreign := t.TempDir()
	if err := os.Symlink(foreign, stem+" - parts"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	source := filepath.Join(root, "working.ts")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := StageRecovery(stem, []string{source}, nil); err == nil {
		t.Fatal("symlinked recovery directory accepted")
	}
	if err := os.Symlink(foreign, stem+" - sources"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if result := ArchiveSources([]string{source}, stem, nil); result[0] != source {
		t.Fatal("symlinked source directory accepted")
	}
	if _, err := os.Stat(filepath.Join(foreign, "source 01.ts")); !os.IsNotExist(err) {
		t.Fatalf("wrote outside recording directory: %v", err)
	}
}

// hookContext runs a filesystem operation inside the last pre-commit context
// check, allowing a deterministic test of a competing publisher.
type hookContext struct {
	context.Context
	hook func()
}

func (h *hookContext) Err() error {
	h.hook()
	return h.Context.Err()
}

func TestConcatenateDoesNotReplaceOutputCreatedDuringCopy(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "part.ts")
	target := filepath.Join(root, "final.ts")
	stage := target + ".joining.part"
	if err := os.WriteFile(source, []byte("source bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	publishedElsewhere := false
	ctx := &hookContext{Context: context.Background()}
	ctx.hook = func() {
		if publishedElsewhere {
			return
		}
		info, err := os.Stat(stage)
		if err != nil || info.Size() != int64(len("source bytes")) {
			return
		}
		// Called after the full data transfer but before Concatenate tries to
		// publish the stage file. An os.Rename would overwrite this file.
		if err := os.WriteFile(target, []byte("another worker"), 0600); err != nil {
			t.Fatal(err)
		}
		publishedElsewhere = true
	}
	if _, err := Concatenate(ctx, []string{source}, target); err == nil {
		t.Fatal("concurrent publisher should win without being overwritten")
	}
	if !publishedElsewhere {
		t.Fatal("concurrent publication was not injected")
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "another worker" {
		t.Fatalf("published file overwritten: %q, %v", content, err)
	}
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatalf("staged file was not cleaned: %v", err)
	}
}

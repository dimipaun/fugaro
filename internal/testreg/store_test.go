package testreg

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

const (
	bucket      = "runs-bucket"
	registryKey = "cache2/repo/_tests/registry.json"
)

func gcsStore(t *testing.T) (*gcpfake.GCS, BucketStore) {
	g := gcpfake.NewGCS(t)
	return g, BucketStore{Bucket: g.Bucket(t, bucket), Slug: "repo"}
}

func record(t *testing.T, s BucketStore, run string, files ...FileResult) {
	t.Helper()
	res := RunResult{Run: run, At: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), PR: 7,
		Changed: []string{"a.go"}, Files: files,
		Selection: &Selection{Loop: []Pick{{Path: "a_test.go"}}, End: []Pick{{Path: "a_test.go"}, {Path: "b_test.go"}}}}
	if err := s.Record(context.Background(), res); err != nil {
		t.Fatal(err)
	}
}

func pendingKeys(t *testing.T, s BucketStore) []string {
	t.Helper()
	keys, err := s.list(context.Background(), s.pendingPrefix())
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// Two folds read one generation: the loser starts over and nothing is lost.
func TestFoldConcurrent(t *testing.T) {
	ctx := context.Background()
	_, s := gcsStore(t)
	record(t, s, "r0", FileResult{Path: "a_test.go", Seconds: 1})
	if _, err := s.Fold(ctx, nil); err != nil {
		t.Fatal(err)
	}
	record(t, s, "r1", FileResult{Path: "a_test.go", Seconds: 2})
	calls := 0
	reg, err := s.Fold(ctx, func(r *Registry) {
		calls++
		if calls > 1 {
			return
		}
		// Between this fold's read and its write, another run records and folds.
		record(t, s, "r2", FileResult{Path: "b_test.go", Seconds: 3})
		if _, err := s.Fold(ctx, func(r *Registry) { r.Ingested = append(r.Ingested, 2) }); err != nil {
			t.Error(err)
		}
		r.Ingested = append(r.Ingested, 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("edit ran %d times, want 2", calls)
	}
	if reg.Files["a_test.go"].Runs != 2 || reg.Files["b_test.go"].Runs != 1 || len(reg.Folded) != 3 {
		t.Errorf("lost data: %+v", reg)
	}
	// The first attempt's edit was thrown away with its write.
	if !reflect.DeepEqual(reg.Ingested, []int64{2}) {
		t.Errorf("Ingested = %v", reg.Ingested)
	}
	if keys := pendingKeys(t, s); len(keys) != 0 {
		t.Errorf("pending left: %v", keys)
	}

	var wg sync.WaitGroup
	for i := range 4 {
		run := fmt.Sprintf("c%d", i)
		record(t, s, run, FileResult{Path: "c_test.go"})
		wg.Go(func() {
			if _, err := s.Fold(ctx, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if reg, err = s.Load(ctx); err != nil || reg.Files["c_test.go"].Runs != 4 {
		t.Errorf("c_test.go counted %d times, %v", reg.Files["c_test.go"].Runs, err)
	}
}

func TestFoldIdempotent(t *testing.T) {
	ctx := context.Background()
	g, s := gcsStore(t)
	record(t, s, "r1", FileResult{Path: "a_test.go", Seconds: 2, Failed: true, Flaky: true})
	// The write lands and the delete is refused, so the pending file stays.
	g.DenyWrites(bucket, s.pendingPrefix())
	first, err := s.Fold(ctx, nil)
	if !errors.Is(err, blobx.ErrForbidden) || len(pendingKeys(t, s)) != 1 {
		t.Fatalf("delete failure: err %v", err)
	}
	again, err := s.Fold(ctx, nil)
	if !errors.Is(err, blobx.ErrForbidden) || !reflect.DeepEqual(again, first) {
		t.Fatalf("refold changed the registry (%v): %+v", err, again)
	}
	want := Entry{Runs: 1, Failures: 1, Flaky: 1, FlakyMarks: []bool{true}, Durations: []float64{2},
		LastFailure: &Failure{At: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Changed: []string{"a.go"}}}
	if got := first.Files["a_test.go"]; !reflect.DeepEqual(got, want) {
		t.Errorf("entry = %+v", got)
	}
	if got := first.Selected[7]; !reflect.DeepEqual(got, []string{"a_test.go", "b_test.go"}) {
		t.Errorf("Selected = %v", got)
	}
}

// A counted run's file that is still there is deleted, not counted again.
func TestFoldDeletesACountedPendingFile(t *testing.T) {
	ctx := context.Background()
	_, s := gcsStore(t)
	for range 2 {
		record(t, s, "r1", FileResult{Path: "a_test.go"})
		reg, err := s.Fold(ctx, nil)
		if err != nil || reg.Files["a_test.go"].Runs != 1 || len(pendingKeys(t, s)) != 0 {
			t.Fatalf("reg %+v, err %v", reg, err)
		}
	}
}

// A pending file outlives any write that fails.
func TestFoldKeepsPendingWhenTheWriteFails(t *testing.T) {
	g, s := gcsStore(t)
	record(t, s, "r1", FileResult{Path: "a_test.go"})
	g.FailObjectWrites(bucket, registryKey, 1)
	if _, err := s.Fold(context.Background(), nil); err == nil {
		t.Fatal("no error")
	}
	if len(pendingKeys(t, s)) != 1 {
		t.Error("pending deleted without a write")
	}
}

func TestFoldSkipsABadPendingFile(t *testing.T) {
	g, s := gcsStore(t)
	g.Put(bucket, s.pendingPrefix()+"bad.json", []byte("{"))
	record(t, s, "r1", FileResult{Path: "a_test.go"})
	reg, err := s.Fold(context.Background(), nil)
	if err == nil || reg.Files["a_test.go"].Runs != 1 || len(pendingKeys(t, s)) != 1 {
		t.Errorf("reg %+v, err %v", reg, err)
	}
}

func TestFoldForbiddenIsNotAnEmptyRegistry(t *testing.T) {
	ctx := context.Background()
	g, s := gcsStore(t)
	g.Put(bucket, registryKey, []byte(`{"ingested":[9]}`))
	g.FailObjectGetsAfter(bucket, registryKey, 0)
	if _, err := s.Fold(ctx, nil); !errors.Is(err, blobx.ErrForbidden) {
		t.Fatalf("Fold = %v", err)
	}
	if _, err := s.Load(ctx); !errors.Is(err, blobx.ErrForbidden) {
		t.Fatalf("Load = %v", err)
	}
	if n := g.ObjectWrites(bucket, registryKey); n != 0 {
		t.Errorf("registry written %d times", n)
	}
}

// A downscoped token may answer 403 for an object that is not there.
func TestFoldCreatesARegistryMissingAs403(t *testing.T) {
	g, s := gcsStore(t)
	g.AnswerMissingAs403(bucket, s.prefix())
	record(t, s, "r1", FileResult{Path: "a_test.go"})
	reg, err := s.Fold(context.Background(), nil)
	if err != nil || reg.Files["a_test.go"].Runs != 1 {
		t.Errorf("reg %+v, err %v", reg, err)
	}
}

func TestFoldBounds(t *testing.T) {
	_, s := gcsStore(t)
	reg, err := s.Fold(context.Background(), func(r *Registry) {
		for i := range maxFolded + 5 {
			r.Folded = append(r.Folded, fmt.Sprint(i))
			r.Ingested = append(r.Ingested, int64(maxFolded+5-i))
		}
		r.Selected = map[int][]string{1: make([]string, maxSelected), 2: {"a_test.go"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Folded) != maxFolded || reg.Folded[0] != "5" || len(reg.Ingested) != maxIngested || reg.Ingested[0] != 6 {
		t.Errorf("Folded %d, Ingested %d", len(reg.Folded), len(reg.Ingested))
	}
	if len(reg.Selected) != 1 || reg.Selected[2] == nil {
		t.Errorf("Selected has %d PRs", len(reg.Selected))
	}
}

// Off GCS the replace compares contents, past the 1 MiB a plain read takes.
func TestFoldLargeRegistryWithoutGenerations(t *testing.T) {
	ctx := context.Background()
	s := BucketStore{Bucket: blobx.Wrap(memblob.OpenBucket(nil)), Slug: "repo"}
	var files []FileResult
	for i := range 2 * blobx.MaxReadBytes / 1000 {
		files = append(files, FileResult{Path: fmt.Sprintf("%01000d", i)})
	}
	for i := range 2 {
		record(t, s, fmt.Sprint("r", i), files...)
		reg, err := s.Fold(ctx, nil)
		if err != nil || reg.Files[files[0].Path].Runs != i+1 {
			t.Fatalf("fold %d: %v", i, err)
		}
	}
	if len(pendingKeys(t, s)) != 0 {
		t.Error("pending left")
	}
}

// Every failed file holds the run's changed list, which must not outgrow the
// registry's cap and stop every later fold.
func TestFoldBoundsChanged(t *testing.T) {
	ctx := context.Background()
	_, s := gcsStore(t)
	res := RunResult{Run: "r1", At: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}
	for i := range 1000 {
		res.Changed = append(res.Changed, fmt.Sprintf("internal/some/package/changed_source_%04d.go", i))
	}
	for i := range 2000 {
		res.Files = append(res.Files, FileResult{Path: fmt.Sprintf("f%04d_test.go", i), Failed: true})
	}
	if err := s.Record(ctx, res); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fold(ctx, nil); err != nil {
		t.Fatal(err)
	}
	later := RunResult{Run: "r2", At: res.At.Add(time.Hour), Changed: []string{"a.go"},
		Files: []FileResult{{Path: "z_test.go", Failed: true}}}
	if err := s.Record(ctx, later); err != nil {
		t.Fatal(err)
	}
	reg, err := s.Fold(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for path, e := range reg.Files {
		if e.LastFailure == nil || e.LastFailure.At.IsZero() {
			t.Fatalf("%s lost its failure time", path)
		}
		total += len(e.LastFailure.Changed)
	}
	if total == 0 || total > maxChanged || len(reg.Files["z_test.go"].LastFailure.Changed) != 1 {
		t.Errorf("%d changed paths held", total)
	}
}

// With no registry yet, the loser of the first write starts over too.
func TestFoldConcurrentFirstWrite(t *testing.T) {
	ctx := context.Background()
	_, s := gcsStore(t)
	record(t, s, "r1", FileResult{Path: "a_test.go"})
	calls := 0
	reg, err := s.Fold(ctx, func(*Registry) {
		if calls++; calls > 1 {
			return
		}
		record(t, s, "r2", FileResult{Path: "b_test.go"})
		if _, err := s.Fold(ctx, nil); err != nil {
			t.Error(err)
		}
	})
	if err != nil || calls != 2 || reg.Files["a_test.go"].Runs != 1 || reg.Files["b_test.go"].Runs != 1 {
		t.Errorf("calls %d, reg %+v, err %v", calls, reg, err)
	}
}

func TestFoldBatchLimit(t *testing.T) {
	ctx := context.Background()
	_, s := gcsStore(t)
	for i := range maxFoldBatch + 1 {
		record(t, s, fmt.Sprintf("r%04d", i), FileResult{Path: "a_test.go"})
	}
	for _, want := range []struct{ runs, left int }{{maxFoldBatch, 1}, {maxFoldBatch + 1, 0}} {
		reg, err := s.Fold(ctx, nil)
		if err != nil || reg.Files["a_test.go"].Runs != want.runs || len(pendingKeys(t, s)) != want.left {
			t.Fatalf("want %+v: runs %d, %v", want, reg.Files["a_test.go"].Runs, err)
		}
	}
}

// Pending files are written by agents: neither a key nor a path may carry
// control characters into a log or the registry.
func TestFoldUntrustedNames(t *testing.T) {
	ctx := context.Background()
	_, s := gcsStore(t)
	record(t, s, "r1", FileResult{Path: "a\x1b[2J_test.go"}, FileResult{Path: strings.Repeat("x", maxPath+1)}, FileResult{Path: "a_test.go"})
	if err := s.Bucket.Put(ctx, s.pendingPrefix()+"r2\x1b[2J.json", []byte("{"), "application/json"); err != nil {
		t.Fatal(err)
	}
	reg, err := s.Fold(ctx, nil)
	if err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("err = %q", err)
	}
	if len(reg.Files) != 1 || reg.Files["a_test.go"].Runs != 1 {
		t.Errorf("files = %v", reg.Files)
	}
}

// Deleted files are kept up to a cap, and the least seen go first; a file of
// the checkout always stays.
func TestPrune(t *testing.T) {
	root := checkout(t, "here_test.go")
	reg := Registry{Files: map[string]Entry{"here_test.go": {}, "seen_test.go": {Runs: 9}}, Dirs: map[string]Summary{".": {}}}
	for i := range maxGone + 5 {
		reg.Files[fmt.Sprintf("gone/%d_test.go", i)] = Entry{Runs: 1}
		reg.Dirs[fmt.Sprint("gone", i)] = Summary{}
	}
	Prune(&reg, root)
	if _, ok := reg.Files["here_test.go"]; !ok || len(reg.Files) != maxGone+1 || reg.Files["seen_test.go"].Runs != 9 {
		t.Errorf("%d files left", len(reg.Files))
	}
	if len(reg.Dirs) != 1 {
		t.Errorf("%d directories left", len(reg.Dirs))
	}
}

func TestResultMissingAs403(t *testing.T) {
	ctx := context.Background()
	g, s := gcsStore(t)
	g.AnswerMissingAs403(bucket, "runs/")
	if res, err := s.Result(ctx, "r1"); res != nil || err != nil {
		t.Errorf("missing: %+v, %v", res, err)
	}
	record(t, s, "r1", FileResult{Path: "a_test.go"})
	if res, err := s.Result(ctx, "r1"); err != nil || len(res.Files) != 1 {
		t.Errorf("present: %+v, %v", res, err)
	}
}

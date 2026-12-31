package cli

//fugaro:labels watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/watch"
)

// putQueued writes task.json and launch.json for slug/run, launched at.
func putQueued(t *testing.T, put func(key string, data []byte), slug, run string, at time.Time) {
	t.Helper()
	putQueuedJob(t, put, slug, run, "j", at)
}

// putQueuedJob is putQueued with the job its launch.json names chosen by the
// caller: the finished-cache test reads a row's job through the policy index,
// so its launch.json has to carry a name the policy computes.
func putQueuedJob(t *testing.T, put func(key string, data []byte), slug, run, job string, at time.Time) {
	t.Helper()
	launch, err := json.Marshal(map[string]any{
		"version": 1, "run_id": run, "backend": "cloud-run", "job": job,
		"execution": "projects/p/locations/r/jobs/j/executions/e-" + run, "launched_at": at.UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	put("runs/"+slug+"/"+run+"/task.json", []byte(`{"version":1,"run_id":"`+run+`","repo":"acme/app","ref":"main","task":"do it","overrides":{}}`))
	put("runs/"+slug+"/"+run+"/launch.json", launch)
}

// putFinished writes task.json and a terminal result.json for slug/run,
// finished at finishedAt.
func putFinished(t *testing.T, put func(key string, data []byte), slug, run, status string, finishedAt time.Time) {
	t.Helper()
	result, err := json.Marshal(map[string]any{
		"version": 1, "run_id": run, "repo": "acme/app", "status": status, "outcome": "none",
		"started_at": finishedAt.Add(-time.Minute).UTC(), "finished_at": finishedAt.UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	put("runs/"+slug+"/"+run+"/task.json", []byte(`{"version":1,"run_id":"`+run+`","repo":"acme/app","ref":"main","task":"do it","overrides":{}}`))
	put("runs/"+slug+"/"+run+"/result.json", result)
}

// putFinishedWithJob is putFinished plus the launch.json whose job the scan
// reports beside the row (a finished run keeps its launch.json: it is written
// at launch and never removed).
func putFinishedWithJob(t *testing.T, put func(key string, data []byte), slug, run, status string, finishedAt time.Time, job string) {
	t.Helper()
	putFinished(t, put, slug, run, status, finishedAt)
	launch, err := json.Marshal(map[string]any{
		"version": 1, "run_id": run, "backend": "cloud-run", "job": job,
		"execution": "projects/p/locations/r/jobs/" + job + "/executions/e-" + run, "launched_at": finishedAt.Add(-time.Minute).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	put("runs/"+slug+"/"+run+"/launch.json", launch)
}

// openedScanner is a scanner whose bucket is already open on b.
func openedScanner(b *blob.Bucket) *queuedScanner {
	lc := &localcfg.Config{}
	sc := newQueuedScanner(lc, "")
	sc.env = &cloudEnv{lc: lc, bucket: &blobx.Bucket{Bucket: b}}
	return sc
}

func queuedRunIDs(rows []watch.QueuedRun) []string {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.Slug+"/"+r.Run)
	}
	slices.Sort(ids)
	return ids
}

// A scan costs one listing of the repositories plus one small listing per
// repository, however many runs each repository has ever had: 60
// repositories with 5000 old runs each cost 61 list calls, and the runs
// launched within the lookback are still found.
func TestQueuedScanListCallsIndependentOfHistory(t *testing.T) {
	const repos, history = 60, 5000
	g := gcpfake.NewGCS(t)
	put := func(key string, data []byte) { g.Put("runs", key, data) }
	now := time.Now().UTC()
	old := now.Add(-400 * 24 * time.Hour)
	for r := range repos {
		slug := fmt.Sprintf("acme-r%02d", r)
		for i := range history {
			put("runs/"+slug+"/"+old.Add(time.Duration(i)*time.Hour).Format("20060102-150405")+"-0000/task.json", []byte("{}"))
		}
	}
	recent := now.Add(-2 * time.Minute)
	putQueued(t, put, "acme-r00", recent.Format("20060102-150405")+"-aaaa", recent)
	putQueued(t, put, "acme-r59", recent.Format("20060102-150405")+"-bbbb", recent)

	sc := openedScanner(g.Bucket(t, "runs").Bucket)
	before := g.ListCalls()
	rows, _, note, err := sc.scan(context.Background())
	if err != nil || note != "" {
		t.Fatalf("scan: %v, note %q", err, note)
	}
	if got := len(queuedRunIDs(rows)); got != 2 {
		t.Fatalf("want the 2 recent runs queued, got %v", queuedRunIDs(rows))
	}
	if n := g.ListCalls() - before; n != 1+repos {
		t.Fatalf("one scan made %d list calls, want %d (one per repository plus the repository listing)", n, 1+repos)
	}
}

// One repository that hangs past its own deadline is left out and counted
// in the note; the others are read in parallel and still show.
func TestQueuedScanHungRepoKeepsOthers(t *testing.T) {
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	put := func(key string, data []byte) {
		if err := b.WriteAll(ctx, key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-time.Minute)
	id := at.UTC().Format("20060102-150405")
	putQueued(t, put, "acme-a", id+"-aaaa", at)
	putQueued(t, put, "acme-hung", id+"-bbbb", at)
	putQueued(t, put, "acme-c", id+"-cccc", at)

	sc := openedScanner(b)
	sc.repoTimeout = 200 * time.Millisecond
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) {
		return []string{"acme-a", "acme-hung", "acme-c"}, nil
	}
	var hung, overlapped atomic.Bool
	sc.listIDs = func(ctx context.Context, b *blob.Bucket, slug string, since time.Time) ([]string, error) {
		if slug == "acme-hung" {
			hung.Store(true)
			defer hung.Store(false)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(3 * time.Second): // only if the deadline did not cut it off
				return nil, errors.New("hung listing was not cut off")
			}
		}
		if slug == "acme-c" {
			deadline := time.Now().Add(time.Second) // give the hung one time to start
			for !hung.Load() && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			overlapped.Store(hung.Load())
		}
		return runstore.ListRunIDs(ctx, b, slug, since)
	}
	start := time.Now()
	rows, _, note, err := sc.scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !overlapped.Load() {
		t.Fatal("repositories were not read in parallel: acme-c waited for acme-hung")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("the scan took %s: the hung repository's deadline did not hold", took)
	}
	if got := queuedRunIDs(rows); !slices.Equal(got, []string{"acme-a/" + id + "-aaaa", "acme-c/" + id + "-cccc"}) {
		t.Fatalf("rows = %v", got)
	}
	if !strings.Contains(note, "1 of 3 repositories not read (acme-hung: the runs bucket did not answer within 200ms)") {
		t.Fatalf("note = %q", note)
	}
}

// A repository whose listing fails is left out and counted; the rows of
// the others are kept, never discarded with it.
func TestQueuedScanRepoErrorKeepsPartialResults(t *testing.T) {
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	put := func(key string, data []byte) {
		if err := b.WriteAll(ctx, key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-time.Minute)
	id := at.UTC().Format("20060102-150405") + "-aaaa"
	putQueued(t, put, "acme-a", id, at)

	sc := openedScanner(b)
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-a", "acme-broken"}, nil }
	sc.listIDs = func(ctx context.Context, b *blob.Bucket, slug string, since time.Time) ([]string, error) {
		if slug == "acme-broken" {
			return nil, errors.New("boom\x1b[2J")
		}
		return runstore.ListRunIDs(ctx, b, slug, since)
	}
	rows, _, note, err := sc.scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := queuedRunIDs(rows); !slices.Equal(got, []string{"acme-a/" + id}) {
		t.Fatalf("rows = %v", got)
	}
	if !strings.Contains(note, "1 of 2 repositories not read (acme-broken: boom") || strings.Contains(note, "\x1b") {
		t.Fatalf("note = %q", note)
	}
}

// The queued source polls once a minute, with a little jitter, well apart
// from the live view's 15 s ticks.
func TestQueuedPollCadence(t *testing.T) {
	if queuedPollEvery != 60*time.Second || queuedPollJitter <= 0 || queuedPollJitter > 10*time.Second {
		t.Fatalf("poll every %s + up to %s", queuedPollEvery, queuedPollJitter)
	}
	seen := map[time.Duration]bool{}
	for range 200 {
		d := queuedNextPoll()
		if d < queuedPollEvery || d >= queuedPollEvery+queuedPollJitter {
			t.Fatalf("next poll in %s", d)
		}
		seen[d] = true
	}
	if len(seen) < 2 {
		t.Fatal("no jitter")
	}
}

// A bucket that fails to open is opened again only after a backoff that
// doubles up to queuedOpenBackoffMax, not on every poll; each scan in
// between fails at once with the open's error.
func TestQueuedScanOpenBackoff(t *testing.T) {
	clock := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	var opens atomic.Int32
	sc := newQueuedScanner(&localcfg.Config{}, "")
	sc.now = func() time.Time { return clock }
	sc.open = func(context.Context, *localcfg.Config) (*blobx.Bucket, error) {
		opens.Add(1)
		return nil, errors.New("no credentials")
	}
	var at []int
	for poll := range 21 { // one poll a minute for 20 minutes
		before := opens.Load()
		_, _, _, err := sc.scan(context.Background())
		if err == nil || !strings.Contains(err.Error(), "no credentials") {
			t.Fatalf("poll %d: err = %v", poll, err)
		}
		if opens.Load() > before {
			at = append(at, poll)
		}
		clock = clock.Add(time.Minute)
	}
	// Opens at 0, then after 1, 2, 4, 5 (capped), 5 minutes.
	if want := []int{0, 1, 3, 7, 12, 17}; !slices.Equal(at, want) {
		t.Fatalf("opened at minutes %v, want %v", at, want)
	}
}

// Quitting while the bucket open is blocked returns at once, and leaves no
// goroutine behind once the open ends: whether the open honours its
// context or ignores it until it finishes on its own.
func TestQueuedSourceQuitWhileOpenBlocked(t *testing.T) {
	for _, honours := range []bool{true, false} {
		t.Run(fmt.Sprintf("honoursCtx=%v", honours), func(t *testing.T) {
			base := runtime.NumGoroutine()
			release := make(chan struct{})
			started := make(chan struct{})
			sc := newQueuedScanner(&localcfg.Config{}, "")
			sc.open = func(ctx context.Context, _ *localcfg.Config) (*blobx.Bucket, error) {
				close(started)
				if honours {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				<-release
				return nil, errors.New("too late")
			}
			ctx, cancel := context.WithCancel(context.Background())
			qs := runQueuedSource(ctx, sc, false)
			<-started
			cancel()
			done := make(chan struct{})
			go func() { qs.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("Wait blocked on the open")
			}
			close(release)
			deadline := time.Now().Add(5 * time.Second)
			for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if n := runtime.NumGoroutine(); n > base {
				t.Fatalf("%d goroutines left behind", n-base)
			}
		})
	}
}

// scanWith60 is a scanner over one repository with 60 queued runs, each
// read delayed by delay (honouring the deadline), and the number of reads
// that completed.
func scanWith60(t *testing.T, delay, repoTimeout time.Duration) (sc *queuedScanner, reads *atomic.Int32) {
	t.Helper()
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	put := func(key string, data []byte) {
		if err := b.WriteAll(ctx, key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-time.Minute)
	for i := range 60 {
		putQueued(t, put, "acme-big", at.UTC().Format("20060102-150405")+fmt.Sprintf("-%04x", i), at)
	}
	sc = openedScanner(b)
	sc.repoTimeout = repoTimeout
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-big"}, nil }
	reads = new(atomic.Int32)
	sc.readRun = func(ctx context.Context, env *cloudEnv, slug, id string, w scanWindow, now time.Time) (scanResult, error) {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return scanResult{}, ctx.Err()
		}
		reads.Add(1)
		return scanRun(ctx, env, slug, id, w, now)
	}
	return sc, reads
}

// A repository with many queued runs is read with bounded concurrency:
// 60 reads of 50ms take 3s one after the other, past the 2s deadline, yet
// all 60 rows show, with no note.
func TestQueuedScanReadsRunsConcurrently(t *testing.T) {
	sc, _ := scanWith60(t, 50*time.Millisecond, 2*time.Second)
	rows, _, note, err := sc.scan(context.Background())
	if err != nil || note != "" {
		t.Fatalf("scan: %v, note %q", err, note)
	}
	if len(rows) != 60 {
		t.Fatalf("%d rows, want 60 (sequential reading would hit the deadline)", len(rows))
	}
}

// When even the concurrent reads outlast the deadline, the rows already
// read are kept and the note counts the runs not read.
func TestQueuedScanDeadlineKeepsRowsReadSoFar(t *testing.T) {
	sc, reads := scanWith60(t, 100*time.Millisecond, 350*time.Millisecond)
	rows, _, note, err := sc.scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || len(rows) >= 60 {
		t.Fatalf("%d rows: want some, not all", len(rows))
	}
	if int(reads.Load()) != len(rows) {
		t.Fatalf("%d reads finished, %d rows", reads.Load(), len(rows))
	}
	want := fmt.Sprintf("acme-big: %d of 60 runs not read (the runs bucket did not answer within 350ms)", 60-len(rows))
	if !strings.Contains(note, want) || strings.Contains(note, "repositories not read") {
		t.Fatalf("note = %q, want it to contain %q", note, want)
	}
}

// The lookback and the mint margin: a run minted 25 minutes ago shows; one
// minted 33 minutes ago but launched 28 minutes ago (inside the margin)
// shows; one minted 40 minutes ago is outside the listing and does not.
func TestQueuedScanLookbackAndMargin(t *testing.T) {
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	put := func(key string, data []byte) {
		if err := b.WriteAll(ctx, key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	id := func(ago time.Duration, suffix string) string {
		return now.Add(-ago).UTC().Format("20060102-150405") + "-" + suffix
	}
	recent, margin, old := id(25*time.Minute, "aaaa"), id(33*time.Minute, "bbbb"), id(40*time.Minute, "cccc")
	putQueued(t, put, "acme-a", recent, now.Add(-25*time.Minute))
	putQueued(t, put, "acme-a", margin, now.Add(-28*time.Minute))
	putQueued(t, put, "acme-a", old, now.Add(-28*time.Minute))
	sc := openedScanner(b)
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-a"}, nil }
	rows, _, note, err := sc.scan(ctx)
	if err != nil || note != "" {
		t.Fatalf("scan: %v, note %q", err, note)
	}
	want := []string{"acme-a/" + recent, "acme-a/" + margin}
	slices.Sort(want)
	if got := queuedRunIDs(rows); !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}

// A run whose result.json exists, minted an hour ago (well past the queued
// margin, but inside the scanner's wider finished lookback), comes back in
// the scan's finished list with its PR URL and outcome, and never in its
// queued list.
func TestScannerReturnsFinishedRuns(t *testing.T) {
	ctx := context.Background()
	f := newCloudFixture(t)
	id := time.Now().UTC().Add(-time.Hour).Format("20060102-150405") + "-aaaa"
	seedRun(t, f, id, "", "someone@example.com", false)
	finishedAt := time.Now().Add(-45 * time.Minute)
	writeRecord(t, f, id, &runstore.Record{
		Version: 1, RunID: id, Repo: "acme/app", Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR:         &runstore.PRRef{Number: 7, URL: "https://github.com/acme/app/pull/7"},
		StartedAt:  time.Now().Add(-time.Hour),
		FinishedAt: &finishedAt,
	})

	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	sc := openedScanner(b)
	queued, finished, note, err := sc.scan(ctx)
	if err != nil || note != "" {
		t.Fatalf("scan: %v, note %q", err, note)
	}
	if len(queued) != 0 {
		t.Fatalf("a finished run must not also show queued: %v", queued)
	}
	if len(finished) != 1 {
		t.Fatalf("finished = %+v, want 1 row", finished)
	}
	got := finished[0]
	if got.Run != id || got.Status != "succeeded" || got.Outcome != "ready" ||
		got.PRURL != "https://github.com/acme/app/pull/7" || got.PRNumber != 7 {
		t.Fatalf("finished[0] = %+v", got)
	}
}

// A finished run's result.json never changes once it is no longer running,
// so a second poll must not re-read it; a still-running (queued) run has
// no record yet and so is read again every poll.
func TestScanCachesFinishedRunsAcrossPolls(t *testing.T) {
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	put := func(key string, data []byte) {
		if err := b.WriteAll(ctx, key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	finished := time.Now().UTC().Add(-time.Hour).Format("20060102-150405") + "-aaaa"
	putFinished(t, put, "acme-a", finished, "succeeded", time.Now().Add(-45*time.Minute))
	running := time.Now().UTC().Add(-time.Minute).Format("20060102-150405") + "-bbbb"
	putQueued(t, put, "acme-a", running, time.Now().Add(-time.Minute))

	sc := openedScanner(b)
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-a"}, nil }
	var reads atomic.Int32
	sc.readRun = func(ctx context.Context, env *cloudEnv, slug, id string, w scanWindow, now time.Time) (scanResult, error) {
		reads.Add(1)
		return scanRun(ctx, env, slug, id, w, now)
	}

	_, fin1, note, err := sc.scan(ctx)
	if err != nil || note != "" {
		t.Fatalf("scan 1: %v, note %q", err, note)
	}
	if len(fin1) != 1 {
		t.Fatalf("scan 1: finished = %+v, want 1", fin1)
	}
	if got := reads.Load(); got != 2 {
		t.Fatalf("scan 1: %d reads, want 2 (the finished run and the running one)", got)
	}

	queued2, fin2, note, err := sc.scan(ctx)
	if err != nil || note != "" {
		t.Fatalf("scan 2: %v, note %q", err, note)
	}
	if len(fin2) != 1 || len(queued2) != 1 {
		t.Fatalf("scan 2: finished = %+v, queued = %+v", fin2, queued2)
	}
	if got := reads.Load(); got != 3 {
		t.Fatalf("after scan 2: %d reads, want 3 (only the running run re-read, the finished one cached)", got)
	}
}

// A cached finished run keeps the job its launch.json names. The row is cached
// so a later poll does not re-read it, and the job has to travel with it: the
// scan's facts map is rebuilt from each scan's own results (scanRepo), and it is
// what a frame stamps from (watch.MergeFacts), so a cache hit that served the
// row alone would leave the run's `job`, `profile`, `provider` and `account`
// out of its finished[] entry on every poll after the first — the loss
// JSONFinished's comment forbids for exactly this reader.
//
// Mutation (run, restore): serve the row alone on a hit again
// (`scanResult{IsFinished: true, Finished: c.row}`), or cache the row without
// `res.Facts` — the second poll finds no job for the run and the loop
// below fails on it; the first poll, which reads the run, still passes.
func TestScanKeepsTheJobOfACachedFinishedRun(t *testing.T) {
	b := memblob.OpenBucket(nil)
	ctx := context.Background()
	put := func(key string, data []byte) {
		if err := b.WriteAll(ctx, key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	const job = "fugaro-p-standard-github-04522f006502"
	finished := time.Now().UTC().Add(-time.Hour).Format("20060102-150405") + "-aaaa"
	putFinishedWithJob(t, put, "acme-a", finished, "succeeded", time.Now().Add(-45*time.Minute), job)

	sc := openedScanner(b)
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-a"}, nil }
	var reads atomic.Int32
	sc.readRun = func(ctx context.Context, env *cloudEnv, slug, id string, w scanWindow, now time.Time) (scanResult, error) {
		reads.Add(1)
		return scanRun(ctx, env, slug, id, w, now)
	}
	key := watch.RunKeyOf("acme-a", finished)
	for _, poll := range []string{"the poll that read the run", "the poll served from the finished cache"} {
		if _, _, _, err := sc.scan(ctx); err != nil {
			t.Fatalf("%s: %v", poll, err)
		}
		ref, ok := sc.Facts()[key]
		if !ok || ref.Job != job {
			t.Fatalf("%s: facts[%+v] = %+v (present %v), want the job %q of %s's launch.json: a run's facts are not re-read with its cached row, so they have to be served with it",
				poll, key, ref, ok, job, finished)
		}
	}
	// And the second poll really was a cache hit: one read, for the first.
	if got := reads.Load(); got != 1 {
		t.Fatalf("%d reads over two polls, want 1: a finished run is read once and cached", got)
	}
}

// The finished cache is bounded: an entry aged out of finishedLookback is
// dropped, not kept forever.
func TestPruneFinishedCacheDropsStaleEntries(t *testing.T) {
	sc := newQueuedScanner(&localcfg.Config{}, "")
	now := time.Now()
	sc.cacheFinished("acme-a/old", cachedFinishedRun{row: watch.FinishedRun{FinishedAt: now.Add(-finishedLookback - time.Minute)}})
	sc.cacheFinished("acme-a/new", cachedFinishedRun{row: watch.FinishedRun{FinishedAt: now.Add(-time.Hour)}})
	sc.pruneFinishedCache(now.Add(-finishedLookback))
	if _, ok := sc.cachedFinished("acme-a/old"); ok {
		t.Fatal("an entry older than the lookback must be pruned")
	}
	if _, ok := sc.cachedFinished("acme-a/new"); !ok {
		t.Fatal("an entry within the lookback must survive pruning")
	}
}

// A finished run keeps its job on every poll after the one that read it.
//
// A reader follows a run from runs[] into finished[] and must not lose the job
// it ran on (the contract JSONFinished's own comment states, watch/json.go):
// watch.MergeFacts stamps a row's job from the scan's facts map, which the scan
// rebuilds from the runs it *read*. The finished cache exists so a later scan
// does not re-read an object it has already read — and a cache hit rebuilt the row as {IsFinished, Finished} with
// no Facts, so the scan that first saw a run finish yielded a row with its job
// and every scan afterwards yielded the same row with the job gone, for
// the whole 24h finishedLookback (this round's high finding). The row is
// user-visible while it happens: watch.go treats a change to the facts map as a
// dirty frame, so the job chip disappears on the next frame and stays gone.
//
// Mutation (run, restored): cache the entry without its job (the cache hit
// rebuilding the scanResult with no Facts) — scan 2's finished row is left
// unstamped and this fails there, with scan 1 still green.
func TestFinishedCacheKeepsTheJob(t *testing.T) {
	ctx := context.Background()
	g := gcpfake.NewGCS(t)
	put := func(key string, data []byte) { g.Put("runs", key, data) }
	at := time.Now().Add(-time.Minute)
	id := at.UTC().Format("20060102-150405") + "-aaaa"

	// The published policy the scan resolves a job through.
	pol := &projectpolicy.Policy{Version: projectpolicy.Version, JobShapes: map[string]projectpolicy.JobShape{
		"pmain": {JobShape: config.JobShape{}},
	}}
	job := gcp.ProfileJobName("pmain", config.DefaultCatalogEntry)
	putQueuedJob(t, put, "acme-a", id, job, at)
	putFinished(t, put, "acme-a", id, "succeeded", at.Add(time.Second))

	sc := openedScanner(g.Bucket(t, "runs").Bucket)
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-a"}, nil }
	sc.index = &projectJobIndex{p: pol}

	stamped := func(scan int, fin []watch.FinishedRun) string {
		t.Helper()
		if len(fin) != 1 {
			t.Fatalf("scan %d: finished = %+v, want the one finished run", scan, fin)
		}
		// The two steps a frame makes of the scan's rows, in watch.go's own
		// order (MergeFinished, then MergeFacts).
		v := watch.MergeFinished(watch.View{}, watch.Config{}, fin, time.Now())
		v = watch.MergeFacts(v, sc.Facts())
		row := v.Repos[0].Finished[0]
		return row.Job
	}
	want := job
	_, fin1, _, err := sc.scan(ctx)
	if err != nil {
		t.Fatalf("scan 1: %v", err)
	}
	if got := stamped(1, fin1); got != want {
		t.Fatalf("scan 1: the finished row's job = %q, want %q: the scan read launch.json and the policy resolves its name", got, want)
	}
	_, fin2, _, err := sc.scan(ctx)
	if err != nil {
		t.Fatalf("scan 2: %v", err)
	}
	if got := stamped(2, fin2); got != want {
		t.Fatalf("scan 2: the finished row's job = %q, want %q: a cached finished row must carry what the read one carried, or every poll after the first drops a finished run's job (watch.MergeFacts, the contract JSONFinished states)", got, want)
	}
}

// A record whose status is still "running" is never reported finished: its
// live row (from /agents) covers it.
func TestFinishedResultExcludesRunningRecord(t *testing.T) {
	now := time.Now()
	// StartedAt is recent (well inside the lookback) so only the running
	// check, not the age check, can explain an excluded result.
	in := runview.Input{Slug: "acme-a", RunID: "x", Record: &runstore.Record{
		Status: runstore.StatusRunning, StartedAt: now.Add(-time.Minute),
	}}
	got := finishedResult(in, now.Add(-finishedLookback), now)
	if got.IsFinished {
		t.Fatalf("a running record must not be reported finished: %+v", got)
	}
}

// A record that finished before the scanner's lookback is excluded, not
// just aged: it should never surface even if it were still listed.
func TestFinishedResultExcludesOlderThanLookback(t *testing.T) {
	now := time.Now()
	finishedAt := now.Add(-finishedLookback - time.Minute)
	in := runview.Input{Slug: "acme-a", RunID: "x", Record: &runstore.Record{
		Status: runstore.StatusSucceeded, FinishedAt: &finishedAt,
	}}
	if got := finishedResult(in, now.Add(-finishedLookback), now); got.IsFinished {
		t.Fatalf("a record finished before the lookback must be excluded: %+v", got)
	}
}

// A record with no FinishedAt (written before the field existed) falls
// back to StartedAt rather than being misdated as "just now".
func TestFinishedResultFallsBackToStartedAt(t *testing.T) {
	now := time.Now()
	started := now.Add(-time.Hour)
	in := runview.Input{Slug: "acme-a", RunID: "x", Record: &runstore.Record{
		Status: runstore.StatusSucceeded, StartedAt: started,
	}}
	got := finishedResult(in, now.Add(-finishedLookback), now)
	if !got.IsFinished || !got.Finished.FinishedAt.Equal(started) {
		t.Fatalf("want FinishedAt to fall back to StartedAt %v, got %+v", started, got)
	}
}

// runTitle stops at the task prompt's first line: a second line (a
// fuller description) never leaks into the one-line title.
func TestFinishedTitleStopsAtFirstLine(t *testing.T) {
	got := runTitle(&task.Spec{Task: "first line\nsecond line"})
	if got != "first line" {
		t.Fatalf("title = %q, want just the first line", got)
	}
}

// runTitle lists a run by its own job title when fugaro run --title gave
// it one: the row is the title the launcher stored, not the brief's first
// line, which a shared preamble makes identical across every run of it.
//
// Mutation (read the task's first line instead of Spec.TitleLine): the row
// shows "Read CLAUDE.md and the plan first." and this test fails.
func TestFinishedTitlePrefersTheStoredTitle(t *testing.T) {
	got := runTitle(&task.Spec{
		Task:  "Read CLAUDE.md and the plan first.\n\nThen fix the flaky test.",
		Title: "Ship the flaky-test fix",
	})
	if got != "Ship the flaky-test fix" {
		t.Fatalf("title = %q, want the run's own title", got)
	}
}

// runTitle clips a long first line to 80 runes, like the runner's own
// registry entry title.
func TestFinishedTitleClipsAt80Runes(t *testing.T) {
	long := strings.Repeat("x", 90)
	got := runTitle(&task.Spec{Task: long})
	if got != long[:80] {
		t.Fatalf("title = %q (%d runes), want the first 80", got, len([]rune(got)))
	}
}

// putTaskBy writes slug/run's task.json as by launched it.
func putTaskBy(t *testing.T, put func(key string, data []byte), slug, run, by string) {
	t.Helper()
	put("runs/"+slug+"/"+run+"/task.json", []byte(`{"version":1,"run_id":"`+run+`","repo":"acme/app","ref":"main","task":"do it","overrides":{},"requested_by":"`+by+`"}`))
}

// mineScanner is a scanner over one repository of an in-memory bucket, for
// sam@example.com, counting the runs it reads.
func mineScanner(t *testing.T) (sc *queuedScanner, put func(string, []byte), reads *atomic.Int32) {
	t.Helper()
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { b.Close() })
	put = func(key string, data []byte) {
		if err := b.WriteAll(context.Background(), key, data, nil); err != nil {
			t.Fatal(err)
		}
	}
	reads = new(atomic.Int32)
	sc = openedScanner(b)
	sc.mine = []string{"sam@example.com"}
	sc.slugs = func(context.Context, *cloudEnv) ([]string, error) { return []string{"acme-a"}, nil }
	sc.readRun = func(ctx context.Context, env *cloudEnv, slug, id string, w scanWindow, now time.Time) (scanResult, error) {
		reads.Add(1)
		return scanRun(ctx, env, slug, id, w, now)
	}
	return sc, put, reads
}

func mintedAgo(d time.Duration, suffix string) string {
	return time.Now().UTC().Add(-d).Format("20060102-150405") + "-" + suffix
}

// TestScanStopsAtAnotherPersonsTask: nothing after another person's task.json
// is read — their corrupt launch.json would be a note — and a later scan does
// not read the run at all. The person's own run is read each time.
func TestScanStopsAtAnotherPersonsTask(t *testing.T) {
	sc, put, reads := mineScanner(t)
	alex, sam := mintedAgo(time.Minute, "aaaa"), mintedAgo(time.Minute, "bbbb")
	putTaskBy(t, put, "acme-a", alex, "alex@example.com")
	put("runs/acme-a/"+alex+"/launch.json", []byte("{not json"))
	putQueued(t, put, "acme-a", sam, time.Now().Add(-time.Minute))
	putTaskBy(t, put, "acme-a", sam, "Sam@example.com")

	for scan, want := range []int32{2, 3} {
		queued, finished, note, err := sc.scan(t.Context())
		if err != nil || note != "" {
			t.Fatalf("scan %d: %v, note %q", scan, err, note)
		}
		if got := queuedRunIDs(queued); !slices.Equal(got, []string{"acme-a/" + sam}) || len(finished) != 0 {
			t.Fatalf("scan %d: queued %v, finished %v", scan, got, finished)
		}
		if got := reads.Load(); got != want {
			t.Fatalf("scan %d: %d reads in all, want %d", scan, got, want)
		}
	}
}

// TestScanReadsATaskThatNamesNobody: a run nobody is named on, by its task or
// for want of a readable one, reads the same for a person as for everyone.
func TestScanReadsATaskThatNamesNobody(t *testing.T) {
	sc, put, _ := mineScanner(t)
	anon, corrupt, absent := mintedAgo(time.Minute, "aaaa"), mintedAgo(time.Minute, "bbbb"), mintedAgo(time.Minute, "cccc")
	putQueued(t, put, "acme-a", anon, time.Now().Add(-time.Minute))
	putQueued(t, put, "acme-a", corrupt, time.Now().Add(-time.Minute))
	put("runs/acme-a/"+corrupt+"/task.json", []byte("{not json"))
	launch := `{"version":1,"run_id":"` + absent + `","backend":"cloud-run","job":"j","execution":"e","launched_at":"` + time.Now().UTC().Format(time.RFC3339) + `"}`
	put("runs/acme-a/"+absent+"/launch.json", []byte(launch))

	mine, _, mineNote, err := sc.scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sc.mine = nil
	all, _, allNote, err := sc.scan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 || !slices.Equal(queuedRunIDs(mine), queuedRunIDs(all)) || mineNote != allNote {
		t.Fatalf("mine %v (%q), everyone %v (%q)", queuedRunIDs(mine), mineNote, queuedRunIDs(all), allNote)
	}
}

func TestScanEveryoneReadsWhatWasSkipped(t *testing.T) {
	sc, put, _ := mineScanner(t)
	alex := mintedAgo(time.Hour, "aaaa")
	putFinished(t, put, "acme-a", alex, "succeeded", time.Now().Add(-45*time.Minute))
	putTaskBy(t, put, "acme-a", alex, "alex@example.com")
	if _, finished, _, err := sc.scan(t.Context()); err != nil || len(finished) != 0 {
		t.Fatalf("a mine scan returned %v (%v)", finished, err)
	}
	sc.mine = nil
	_, finished, _, err := sc.scan(t.Context())
	if err != nil || len(finished) != 1 || finished[0].Run != alex || finished[0].RequestedBy != "alex@example.com" {
		t.Fatalf("an everyone scan returned %+v (%v)", finished, err)
	}
}

// TestSetEveryoneLoadsUntilAFullScan: a scan that began as the person's own
// does not count as everyone's, however late it lands, and the one that does
// starts at once rather than at the next poll.
func TestSetEveryoneLoadsUntilAFullScan(t *testing.T) {
	old := queuedNextPoll
	queuedNextPoll = func() time.Duration { return time.Hour }
	t.Cleanup(func() { queuedNextPoll = old })

	sc, put, _ := mineScanner(t)
	alex := mintedAgo(time.Minute, "aaaa")
	putQueued(t, put, "acme-a", alex, time.Now().Add(-time.Minute))
	putTaskBy(t, put, "acme-a", alex, "alex@example.com")
	started, release := make(chan struct{}, 2), make(chan struct{})
	slugs := sc.slugs
	sc.slugs = func(ctx context.Context, env *cloudEnv) ([]string, error) {
		started <- struct{}{}
		<-release
		return slugs(ctx, env)
	}
	ctx, cancel := context.WithCancel(t.Context())
	qs := runQueuedSource(ctx, sc, false)
	defer qs.Wait()
	defer cancel()

	<-started
	if qs.Loading() {
		t.Fatal("loading before everyone was asked for")
	}
	qs.SetEveryone(true)
	release <- struct{}{} // the person's own scan lands
	<-started             // the full one has begun
	if !qs.Loading() {
		t.Fatal("the person's own scan was taken for everyone's")
	}
	release <- struct{}{}
	for deadline := time.Now().Add(10 * time.Second); qs.Loading(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still loading after a full scan")
		}
	}
	if rows, _, _ := qs.Get(); len(rows) != 1 {
		t.Fatalf("rows = %+v, want alex's", rows)
	}
}

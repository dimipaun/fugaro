package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// cacheYAML is the fixture config with one cache entry under HOME.
const cacheYAML = `version: 1
project: aurora
git: { provider: github, base_branch: main }
agent: { auth: api-key, review_rounds: 1 }
workflows:
  app:
    commands:
      build: sh build.sh
      test: sh test.sh
      reports: ["build/test-results/*.xml"]
    cache:
      - { key: [README.md], paths: ["~/.fugaro-test-cache"] }
    secrets:
      - { name: fixture-fails, env: FIXTURE_FAILS_FILE }
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// cacheObjectAt is where the archive of cacheYAML's entry lives for a key file
// holding readme, in the period that holds at.
func cacheObjectAt(t *testing.T, root, base, readme string, at time.Time) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0o644); err != nil {
		t.Fatal(err)
	}
	e := cacheEntry(t, cacheYAML)
	period, tc := cache.Period(e.RolloverOrDefault(), at), runner.ToolchainHash(config.Image{})
	key, _, err := cache.KeyOfPeriod(context.Background(), dir, e, base, tc, period, nil)
	if err != nil {
		t.Fatal(err)
	}
	return (&cache.Store{Slug: repoSlug, Workflow: "app", Root: root, Entry: cache.EntryOf(e, base, tc, period)}).Object(key)
}

func withBucket(h *harness) *blobx.Bucket {
	b := blobx.Wrap(h.bucket)
	h.deps.Bucket = b
	return b
}

// cacheEntry is the first cache entry of the app workflow in yaml.
func cacheEntry(t *testing.T, yaml string) config.CacheEntry {
	t.Helper()
	cfg, problems := config.Parse([]byte(yaml))
	if len(problems) > 0 {
		t.Fatalf("parsing the fixture config: %v", problems)
	}
	return cfg.Workflows["app"].Cache[0]
}

func fakePR(n int, branch string, draft bool) fake.PRState {
	return fake.PRState{PR: gitprov.PR{Number: n, URL: "https://example.invalid/pr/1", Draft: draft}, Spec: gitprov.PRSpec{Branch: branch}}
}

func TestLockHeldDuringRunThenReleased(t *testing.T) {
	h := newHarness(t, "", nil)
	b := withBucket(h)
	key := lock.Key(repoSlug, "fugaro/"+runID)
	held := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if ok, _ := b.Exists(ctx, key); !ok {
			t.Error("the branch lock is not held during implement")
		}
		return implement("feature")(t, ctx, req)
	}
	rec, err := h.run(t, held, review("ship", 0))
	if err != nil || rec.Stage != "writeback" || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if ok, _ := b.Exists(context.Background(), key); ok {
		t.Fatal("the lock survives the run")
	}
}

func TestBranchBusyIsInfraError(t *testing.T) {
	h := newHarness(t, "", nil)
	b := withBucket(h)
	key := lock.Key(repoSlug, "fugaro/"+runID)
	if _, err := lock.Acquire(context.Background(), b, key, lock.Holder{RunID: "20260101-000000-ffff", ExpiresAt: time.Now().Add(time.Hour)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec, err := h.run(t) // no agent steps may run
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "branch busy") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if ok, _ := b.Exists(context.Background(), key); !ok {
		t.Fatal("a busy run released someone else's lock")
	}
}

// TestForgedRecordNeverTakesOverALiveLock is the security-review test:
// Acquire trusts only the lock object's own ExpiresAt, never a runs/
// record. A launcher can write any run's result.json (bucket-iam.md §10,
// L3) even under the 0.7.0 hardening, which only closes locks/ itself; if
// Acquire read it, a forged "succeeded" record over a live run's lock
// would let a launcher start a second run on the same branch while the
// first is still pushing. Every record shape here — forged terminal,
// genuinely running, or missing entirely — must leave a live lock busy.
func TestForgedRecordNeverTakesOverALiveLock(t *testing.T) {
	const holder = "20260101-000000-ffff"
	cases := []struct {
		name string
		rec  *runstore.Record // nil: no record at all, forged or otherwise
	}{
		{"forged terminal record (succeeded)", &runstore.Record{Version: 1, RunID: holder, Repo: "acme/app", Status: runstore.StatusSucceeded,
			Stage: "writeback", Outcome: runstore.OutcomeReady, StartedAt: time.Now().Add(-2 * time.Hour)}},
		{"forged terminal record (failed)", &runstore.Record{Version: 1, RunID: holder, Repo: "acme/app", Status: runstore.StatusFailed,
			Stage: "implement", Outcome: runstore.OutcomeDraft, StartedAt: time.Now().Add(-2 * time.Hour)}},
		{"genuinely running record", &runstore.Record{Version: 1, RunID: holder, Repo: "acme/app", Status: runstore.StatusRunning,
			Stage: "implement", Outcome: runstore.OutcomeNone, StartedAt: time.Now().Add(-2 * time.Hour)}},
		{"no record at all", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, "", nil)
			b := withBucket(h)
			key := lock.Key(repoSlug, "fugaro/"+runID)
			if c.rec != nil {
				if err := runstore.Open(h.bucket, repoSlug, holder).WriteRecord(context.Background(), c.rec); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := lock.Acquire(context.Background(), b, key, lock.Holder{RunID: holder, ExpiresAt: time.Now().Add(time.Hour)}, time.Now()); err != nil {
				t.Fatal(err)
			}
			rec, err := h.run(t) // no agent steps may run: the lock must refuse the run before any
			if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "branch busy") {
				t.Fatalf("rec = %+v, err = %v, want infra_error: branch busy", rec, err)
			}
			if ok, _ := b.Exists(context.Background(), key); !ok {
				t.Fatal("a refused run took over the live lock")
			}
		})
	}
}

// TestSelfReleaseMarkerLetsAFollowUpAcquireAtOnce: a run that finishes
// normally marks its own lock releasing (ExpiresAt = now) before Release
// deletes it, so even if Release itself never ran (a kill right after),
// Acquire already sees it as expired — the same test as an ordinary
// expired lock, needing no new field. Here Release does run (a normal
// exit), so the lock is gone entirely; a follow-up's Acquire needs no
// wait either way.
func TestSelfReleaseMarkerLetsAFollowUpAcquireAtOnce(t *testing.T) {
	h := newHarness(t, "", nil)
	b := withBucket(h)
	key := lock.Key(repoSlug, "fugaro/"+runID)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if ok, _ := b.Exists(context.Background(), key); ok {
		t.Fatal("the lock survives a normal run")
	}
	// A follow-up on the same branch acquires at once: nothing to wait for.
	l, err := lock.Acquire(context.Background(), b, key, lock.Holder{RunID: "20260101-000000-ffff", ExpiresAt: time.Now().Add(time.Hour)}, time.Now())
	if err != nil {
		t.Fatalf("a follow-up's Acquire right after = %v", err)
	}
	if err := l.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestSelfReleaseMarkerSurvivesAMissingRelease: writeback marks the lock
// releasing before the delete; if the delete itself never happens (the
// container is killed right after, as releaseLockFails below simulates by
// making the delete itself fail), the marked lock is already expired, so
// a follow-up's Acquire needs no wait — the fix for the main real case
// (an OOM, SIGBUS, cancel --hard, or a node loss killing the container
// mid-stage): it used to leave the record "running" and the lock live for
// up to the task timeout.
func TestSelfReleaseMarkerSurvivesAMissingRelease(t *testing.T) {
	h := newHarness(t, "", nil)
	b := withBucket(h)
	key := lock.Key(repoSlug, "fugaro/"+runID)
	// As if the container died between MarkReleasing and the delete: the
	// delete itself fails, without touching the real object.
	runner.SetLockRelease(t, func(*lock.Lock, context.Context) error {
		return errors.New("forced: release failed")
	})
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	// The delete failed (forced), so the marked-releasing lock is still there.
	data, _, err := b.Read(context.Background(), key)
	if err != nil {
		t.Fatalf("the lock is gone despite the forced release failure: %v", err)
	}
	var held lock.Holder
	if json.Unmarshal(data, &held) != nil || !held.ExpiresAt.After(time.Time{}) || !time.Now().After(held.ExpiresAt.Add(-time.Second)) {
		t.Fatalf("the lock was not marked releasing: %+v", held)
	}
	// A follow-up needs no wait: the marked lock already reads as expired.
	l, err := lock.Acquire(context.Background(), b, key, lock.Holder{RunID: "20260101-000000-ffff", ExpiresAt: time.Now().Add(time.Hour)}, time.Now())
	if err != nil {
		t.Fatalf("a follow-up's Acquire over the marked lock = %v", err)
	}
	if err := l.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestLockMarkerFailureDoesNotFailTheRun: MarkReleasing itself failing
// (simulated: the lock changed from underneath between Acquire and
// writeback) must not fail the run — only Release, whose own tolerance of
// a changed lock is unaffected, decides whether the lock is held after.
func TestLockMarkerFailureDoesNotFailTheRun(t *testing.T) {
	h := newHarness(t, "", nil)
	b := withBucket(h)
	runner.SetMarkLockReleasing(t, func(*lock.Lock, context.Context, time.Time) error {
		return errors.New("forced: marking failed")
	})
	var logs bytes.Buffer
	h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a failed marking must not fail the run: rec = %+v, err = %v", rec, err)
	}
	if !strings.Contains(logs.String(), "marking the branch lock as releasing failed") {
		t.Fatalf("no warning logged for the failed marking:\n%s", logs.String())
	}
	key := lock.Key(repoSlug, "fugaro/"+runID)
	if ok, _ := b.Exists(context.Background(), key); ok {
		t.Fatal("the lock survives despite Release, which does not depend on marking")
	}
}

// The executions these tests are about, named from the fixture's own job: the
// profile job the fixture's published policy places a run on (J5d-a,
// fixtureProfileJob). They were hand-written names until the runner learned to
// place the job its execution reports (plan task 3.3), and a per-repository
// name until J5d-a: a name the policy does not compute is a halt, so a fixture
// that spelled one by hand would stop every test that boots a run through it.
var (
	execJob1 = fixtureProfileJob()
	exec1    = "projects/proj-1234/locations/us-east5/jobs/" + execJob1 + "/executions/" + execJob1 + "-aaaaa"
	exec2    = "projects/proj-1234/locations/us-east5/jobs/" + execJob1 + "/executions/" + execJob1 + "-bbbbb"
	// exec1 as the API may spell it, with the project number.
	exec1ByNumber = "projects/123456789/locations/us-east5/jobs/" + execJob1 + "/executions/" + execJob1 + "-aaaaa"
)

func TestDuplicateExecutionWritesNothing(t *testing.T) {
	h := jobHarness(t, nil)
	withBucket(h.harness)
	first := &runstore.Record{Version: 1, RunID: runID, Repo: "acme/app", Execution: exec1, Status: runstore.StatusRunning, Stage: "implement", Outcome: runstore.OutcomeNone}
	if err := h.store.WriteRecord(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	h.deps.Execution = exec2
	_, err := h.run(t)
	if !errors.Is(err, runner.ErrDuplicateExecution) {
		t.Fatalf("err = %v", err)
	}
	stored, _ := h.store.ReadRecord(context.Background())
	if stored.Execution != exec1 || stored.Status != runstore.StatusRunning || stored.Stage != "implement" {
		t.Fatalf("the duplicate overwrote result.json: %+v", stored)
	}
	if len(h.provider.State.PRs) != 0 {
		t.Fatal("the duplicate opened a PR")
	}
}

func TestSameExecutionSpelledDifferentlyIsNotADuplicate(t *testing.T) {
	h := jobHarness(t, nil)
	withBucket(h.harness)
	// A record whose execution came back from the API with the project number.
	prev := &runstore.Record{Version: 1, RunID: runID, Repo: "acme/app", Execution: exec1ByNumber, Status: runstore.StatusRunning, Stage: "bootstrap", Outcome: runstore.OutcomeNone}
	_ = h.store.WriteRecord(context.Background(), prev)
	h.deps.Execution = exec1
	if rec, err := h.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestDuplicateExecutionLosesLock covers the defensive path: the first
// execution's record is gone but its lock is held. The duplicate has
// created its own first record by then; it must not go further, mark the
// run infra_error, or release the other execution's lock.
func TestDuplicateExecutionLosesLock(t *testing.T) {
	h := jobHarness(t, nil)
	b := withBucket(h.harness)
	key := lock.Key(repoSlug, "fugaro/"+runID)
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if _, err := lock.Acquire(context.Background(), b, key, lock.Holder{RunID: runID, Execution: exec1, ExpiresAt: expires}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.deps.Execution = exec2
	_, err := h.run(t)
	if !errors.Is(err, runner.ErrDuplicateExecution) {
		t.Fatalf("err = %v", err)
	}
	// The duplicate hands the record it created to the lock's holder, so
	// every view follows the owner.
	stored, _ := h.store.ReadRecord(context.Background())
	if stored.Status != runstore.StatusRunning || stored.Execution != exec1 || stored.Stage != "bootstrap" ||
		stored.Deadline == nil || !stored.Deadline.Equal(expires) {
		t.Fatalf("the duplicate's record = %+v, want it running in bootstrap, naming %s until %s", stored, exec1, expires)
	}
	if ok, _ := b.Exists(context.Background(), key); !ok {
		t.Fatal("the duplicate released the first execution's lock")
	}
	// Its budget session ends with Run: a heartbeat still beating would keep
	// writing the owner's registry entry, and in a test reach whatever server
	// next takes the closed database's port.
	// The entry and the outcome are the owner's: the duplicate writes neither.
	if h.budget.DB.Value(budget.PathAgent(repoSlug, runID)) == nil {
		t.Fatal("the duplicate deleted the run's registry entry")
	}
	for _, q := range h.budget.DB.Requests() {
		if bytes.Contains(q.Body, []byte("outcomes/")) {
			t.Fatalf("the duplicate wrote the run's outcome: %s", q.Body)
		}
	}
	// One beat to settle: a PATCH sent just before the cancel may land late.
	time.Sleep(bkHeartbeatEvery)
	before := len(h.budget.DB.Requests())
	time.Sleep(5 * bkHeartbeatEvery)
	if after := len(h.budget.DB.Requests()); after != before {
		t.Fatalf("the duplicate's budget session made %d database requests after Run returned", after-before)
	}
}

// TestOwnLockIsAdopted covers a retried create (or a restarted
// execution) that finds the lock this very execution already holds,
// spelled with the project number: it is ours, not a busy branch, and it
// is released at the end.
func TestOwnLockIsAdopted(t *testing.T) {
	h := jobHarness(t, nil)
	b := withBucket(h.harness)
	key := lock.Key(repoSlug, "fugaro/"+runID)
	if _, err := lock.Acquire(context.Background(), b, key, lock.Holder{RunID: runID, Execution: exec1ByNumber, ExpiresAt: time.Now().Add(time.Hour)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.deps.Execution = exec1
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if ok, _ := b.Exists(context.Background(), key); ok {
		t.Fatal("the adopted lock survives the run")
	}
}

func TestRecordsExecutionAndDeadline(t *testing.T) {
	h := jobHarness(t, nil)
	h.deps.Execution = exec1
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Execution != exec1 {
		t.Fatalf("rec.Execution = %q, err = %v", rec.Execution, err)
	}
	// The fixture's finalize_reserve is 30s, stored for cancel's grace floor.
	if d, ok := rec.FinalizeReserve(); !ok || d != 30*time.Second {
		t.Fatalf("finalize reserve = %v, %v", d, ok)
	}
	// The fixture's total is 5m: deadline = started_at + 5m + 3m.
	if rec.Deadline == nil || !rec.Deadline.Equal(rec.StartedAt.Add(8*time.Minute)) {
		t.Fatalf("deadline = %v, started %v", rec.Deadline, rec.StartedAt)
	}
}

func TestCancelledRunSkipsCacheWriteback(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	b := withBucket(h)
	home := envValue(h.deps.Env, "HOME")
	cancelAfterFilling := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		_ = os.MkdirAll(filepath.Join(home, ".fugaro-test-cache"), 0o755)
		_ = os.WriteFile(filepath.Join(home, ".fugaro-test-cache", "pkg.tgz"), []byte("deps"), 0o644)
		_ = h.store.RequestCancel(context.Background())
		return blockUntilDone(t, ctx, req)
	}
	rec, err := h.run(t, cancelAfterFilling)
	if err != nil || rec.Status != runstore.StatusCancelled {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	it := b.List(&blob.ListOptions{Prefix: "cache/"})
	if obj, err := it.Next(context.Background()); err == nil {
		t.Fatalf("a cancelled run wrote a cache: %s", obj.Key)
	}
	if ok, _ := b.Exists(context.Background(), lock.Key(repoSlug, "fugaro/"+runID)); ok {
		t.Fatal("a cancelled run kept its lock")
	}
}

func TestCachesRestoredAndWrittenBack(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	b := withBucket(h)
	h.deps.BaseImage = "base@sha256:abc"
	home := envValue(h.deps.Env, "HOME")
	cacheDir := filepath.Join(home, ".fugaro-test-cache")
	fill := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, "pkg.tgz"), []byte("deps"), 0o644); err != nil {
			t.Fatal(err)
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := h.run(t, fill, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	it := b.List(nil)
	var archives int
	for obj, err := it.Next(context.Background()); err == nil; obj, err = it.Next(context.Background()) {
		if strings.HasPrefix(obj.Key, "cache/"+repoSlug+"/app/") && strings.HasSuffix(obj.Key, ".tar.zst") {
			archives++
		}
	}
	if archives != 1 {
		t.Fatalf("%d cache archives written, want 1", archives)
	}

	// A second run on the same bucket restores the cache before implement.
	if err := os.RemoveAll(cacheDir); err != nil {
		t.Fatal(err)
	}
	const run2 = "20260926-231530-bcde"
	spec := &task.Spec{Version: 1, RunID: run2, Repo: "acme/app", Ref: "main", Task: "Again"}
	h.taskWithLayer(spec)
	h.deps.Store = runstore.Open(h.bucket, repoSlug, run2)
	if err := h.deps.Store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	restored := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if data, err := os.ReadFile(filepath.Join(cacheDir, "pkg.tgz")); err != nil || string(data) != "deps" {
			t.Errorf("cache not restored before implement: %q, %v", data, err)
		}
		return implement("again")(t, ctx, req)
	}
	h.agent.calls = nil
	if _, err := h.run(t, restored, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
}

// implicitBaseCacheYAML is cacheYAML's workflow with no base: (the implicit
// Fugaro base) and no cache: entries, so restoreCaches falls to
// config.DefaultCache.
const implicitBaseCacheYAML = `version: 1
project: aurora
git: { provider: github, base_branch: main }
agent: { auth: api-key, review_rounds: 1 }
workflows:
  app:
    commands:
      build: sh build.sh
      test: sh test.sh
      reports: ["build/test-results/*.xml"]
    secrets:
      - { name: fixture-fails, env: FIXTURE_FAILS_FILE }
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// A workflow with no cache: entries gets the default npm cache
// config.DefaultCache detects from the checkout, not no cache at all: every
// workflow builds on the one Fugaro base (config.DefaultCache no longer
// takes a base argument to gate on).
//
// Mutation (run, restore): in restoreCaches, change `if len(entries) == 0`
// to `if false`, so a workflow with no cache: entries never falls back to
// config.DefaultCache, and this test fails: no cache archive is written.
func TestDefaultCacheOnTheImplicitBaseKind(t *testing.T) {
	h := newHarnessFiles(t, implicitBaseCacheYAML, nil, map[string]string{"package.json": "{}", "package-lock.json": "{}"})
	b := withBucket(h)
	home := envValue(h.deps.Env, "HOME")
	cacheDir := filepath.Join(home, ".npm")
	fill := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, "pkg.tgz"), []byte("deps"), 0o644); err != nil {
			t.Fatal(err)
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := h.run(t, fill, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	it := b.List(nil)
	var archives int
	for obj, err := it.Next(context.Background()); err == nil; obj, err = it.Next(context.Background()) {
		if strings.HasPrefix(obj.Key, "cache/"+repoSlug+"/app/") && strings.HasSuffix(obj.Key, ".tar.zst") {
			archives++
		}
	}
	if archives != 1 {
		t.Fatalf("%d cache archives written, want 1 (the default npm cache)", archives)
	}
}

func TestCorruptCacheDoesNotFailTheRun(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	b := withBucket(h)
	clk := newClock()
	h.deps.Now = clk.Now
	// Plant garbage under the exact key bootstrap will compute: no
	// FUGARO_BASE_IMAGE keys as "unpinned", and the fixture has no image:
	// settings.
	obj := cacheObjectAt(t, "", "unpinned", h.files["README.md"], clk.Now())
	_ = b.WriteAll(context.Background(), obj, []byte("garbage"), nil)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	// The restore met the garbage (and deleted it as a bad archive)
	// rather than missing a differently computed key.
	if data, err := b.ReadAll(context.Background(), obj); err == nil && string(data) == "garbage" {
		t.Fatal("the planted archive was never read: bootstrap computed a different key")
	}
}

func TestToolchainHashIsStable(t *testing.T) {
	img := config.Image{Node: "24.19.0", Apt: []string{"libvips-dev", "fonts-liberation"}, Setup: []string{"a", "b"}}
	same := config.Image{Node: "24.19.0", Apt: []string{"libvips-dev", "fonts-liberation"}, Setup: []string{"a", "b"}}
	if runner.ToolchainHash(img) != runner.ToolchainHash(same) {
		t.Fatal("equal image settings hash differently")
	}
	if got := runner.ToolchainHash(config.Image{}); got != runner.ToolchainHash(config.Image{}) || got == "" {
		t.Fatalf("empty image settings hash = %q", got)
	}
	if runner.ToolchainHash(config.Image{Apt: []string{}, Setup: []string{}}) != runner.ToolchainHash(config.Image{}) {
		t.Error("empty and absent apt/setup lists hash differently")
	}
	for name, other := range map[string]config.Image{
		"node":        {Node: "24.20.0", Apt: img.Apt, Setup: img.Setup},
		"jdk":         {Node: img.Node, JDK: "21", Apt: img.Apt, Setup: img.Setup},
		"apt":         {Node: img.Node, Apt: []string{"libvips-dev"}, Setup: img.Setup},
		"setup order": {Node: img.Node, Apt: img.Apt, Setup: []string{"b", "a"}},
		"field shift": {Node: img.Node, Apt: img.Apt, Setup: []string{"ab"}},
	} {
		if runner.ToolchainHash(other) == runner.ToolchainHash(img) {
			t.Errorf("%s: a changed toolchain keeps its hash", name)
		}
	}
	if runner.ToolchainHash(config.Image{Apt: []string{"b", "a"}}) != runner.ToolchainHash(config.Image{Apt: []string{"a", "b"}}) {
		t.Error("the order of apt packages changes the hash")
	}
	// A pinned value for a fixed input: the hash must not drift between
	// versions, or every cache would go cold.
	const want = "625ade30036547d627fc6eb96eade1697865c8075fa0897d2d36dd35bda0e1de"
	if got := runner.ToolchainHash(config.Image{Node: "24"}); got != want {
		t.Fatalf("ToolchainHash(node 24) = %s, want %s", got, want)
	}
}

func TestAgentReadiedPRIsReturnedToDraft(t *testing.T) {
	h := newHarness(t, "", nil)
	h.fails(t, "beta")
	readyItself := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		// The agent opens and readies its own PR (gh pr create && gh pr ready).
		h.provider.State.PRs = append(h.provider.State.PRs, fakePR(1, "fugaro/"+runID, false))
		return res, err
	}
	rec, err := h.run(t, readyItself, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeDraft {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if pr := onlyPR(t, h.provider); !pr.Draft {
		t.Fatal("finalize left the agent's ready PR ready on a failing run")
	}
}

// TestUnpinnedBaseWarnsButRuns covers a --local build (a tag) and a
// repository Dockerfile (no FUGARO_BASE_IMAGE): the run warns that its
// caches are keyed on an unpinned base and carries on; a digest does not warn.
func TestUnpinnedBaseWarnsButRuns(t *testing.T) {
	for base, wantWarn := range map[string]bool{"": true, "fugaro/web-node:dev": true, "reg/web-node@sha256:abc": false} {
		t.Run(base, func(t *testing.T) {
			h := newHarness(t, cacheYAML, nil)
			withBucket(h)
			h.deps.BaseImage = base
			var logs bytes.Buffer
			h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
			rec, err := h.run(t, implement("feature"), review("ship", 0))
			if err != nil || rec.Status != runstore.StatusSucceeded {
				t.Fatalf("rec = %+v, err = %v", rec, err)
			}
			if got := strings.Count(logs.String(), "not pinned by digest"); got != map[bool]int{true: 1, false: 0}[wantWarn] {
				t.Fatalf("%d unpinned warnings, want warn=%v:\n%s", got, wantWarn, logs.String())
			}
		})
	}
}

// TestLockReleasedAfterPostLockBootstrapFailure: a bootstrap error after
// the lock (here git.provider disagreeing with --provider) still releases it.
func TestLockReleasedAfterPostLockBootstrapFailure(t *testing.T) {
	h := newHarness(t, "", nil)
	b := withBucket(h)
	h.deps.ProviderKind = "bitbucket" // the fixture's git.provider is github
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "git.provider") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if ok, _ := b.Exists(context.Background(), lock.Key(repoSlug, "fugaro/"+runID)); ok {
		t.Fatal("a failed bootstrap kept the branch lock")
	}
}

// TestWritebackRekeysFromFinalTree: the agent changed the key file, so the
// dependencies it installed are written under the new key, not the one
// bootstrap restored from.
func TestWritebackRekeysFromFinalTree(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	b := withBucket(h)
	clk := newClock()
	h.deps.Now = clk.Now
	h.deps.BaseImage = "base@sha256:abc"
	home := envValue(h.deps.Env, "HOME")
	const newReadme = "a new lockfile\n"
	bump := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		_ = os.MkdirAll(filepath.Join(home, ".fugaro-test-cache"), 0o755)
		_ = os.WriteFile(filepath.Join(home, ".fugaro-test-cache", "pkg.tgz"), []byte("deps"), 0o644)
		if err := os.WriteFile(filepath.Join(req.Dir, "README.md"), []byte(newReadme), 0o644); err != nil {
			t.Fatal(err)
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := h.run(t, bump, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	keyFor := func(readme string) string {
		return cacheObjectAt(t, "", "base@sha256:abc", readme, clk.Now())
	}
	if ok, _ := b.Exists(context.Background(), keyFor(newReadme)); !ok {
		t.Fatal("no archive under the final tree's key")
	}
	if ok, _ := b.Exists(context.Background(), keyFor(h.files["README.md"])); ok {
		t.Fatal("the archive was written under the key bootstrap started from")
	}
}

// cache2YAML declares two caches, so a restore timeout has a later entry.
var cache2YAML = strings.Replace(cacheYAML,
	`      - { key: [README.md], paths: ["~/.fugaro-test-cache"] }`,
	"      - { key: [README.md], paths: [\"~/.fugaro-test-cache\"] }\n      - { key: [README.md], paths: [\"~/.fugaro-test-cache2\"] }", 1)

// TestRestoreTimeoutLoggedOnce: the restore the bound interrupts is
// logged with its object; later entries are only counted as skipped.
func TestRestoreTimeoutLoggedOnce(t *testing.T) {
	if cache2YAML == cacheYAML {
		t.Fatal("cache2YAML did not add an entry")
	}
	runner.SetRestoreBound(t, 50*time.Millisecond)
	runner.SetSlowRestore(t)
	out := runLogged(t, cache2YAML)
	if n := strings.Count(out, "cache restore timed out"); n != 1 || !strings.Contains(out, "object=cache/"+repoSlug+"/app/") {
		t.Fatalf("%d timeout warnings, want 1 naming the object:\n%s", n, out)
	}
	if !strings.Contains(out, "restore time bound was reached") || !strings.Contains(out, "entries=1") {
		t.Fatalf("the later entry was not counted as skipped:\n%s", out)
	}
}

// TestRestoreBoundPassedBeforeAnEntryStarts: an entry that never started
// before the bound passed was not slow, so it is counted, never named.
func TestRestoreBoundPassedBeforeAnEntryStarts(t *testing.T) {
	runner.SetRestoreBound(t, time.Nanosecond)
	out := runLogged(t, cache2YAML)
	if strings.Contains(out, "cache restore timed out") {
		t.Fatalf("an entry that never started was named as timed out:\n%s", out)
	}
	if !strings.Contains(out, "restore time bound was reached") || !strings.Contains(out, "entries=2") {
		t.Fatalf("the entries were not counted as skipped:\n%s", out)
	}
}

// runLogged runs a ready scenario with cfg and returns its text log.
func runLogged(t *testing.T, cfg string) string {
	t.Helper()
	h := newHarness(t, cfg, nil)
	withBucket(h)
	var logs bytes.Buffer
	h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	return logs.String()
}

// fillCache is an agent step that puts a file in the test cache, and changes
// the key file when readme is not empty.
func fillCache(h *harness, readme string) step {
	home := envValue(h.deps.Env, "HOME")
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		dir := filepath.Join(home, ".fugaro-test-cache")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pkg.tgz"), []byte("deps"), 0o644); err != nil {
			t.Fatal(err)
		}
		if readme != "" {
			if err := os.WriteFile(filepath.Join(req.Dir, "README.md"), []byte(readme), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return implement("feature")(t, ctx, req)
	}
}

// secondRun readies h for a second run on the same bucket, with the cache
// directory gone.
func secondRun(t *testing.T, h *harness) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(envValue(h.deps.Env, "HOME"), ".fugaro-test-cache")); err != nil {
		t.Fatal(err)
	}
	const run2 = "20260926-231530-bcde"
	spec := &task.Spec{Version: 1, RunID: run2, Repo: "acme/app", Ref: "main", Task: "Again"}
	h.taskWithLayer(spec)
	h.deps.Store = runstore.Open(h.bucket, repoSlug, run2)
	if err := h.deps.Store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	h.agent.calls = nil
}

// TestRestoreCachesFallsBack: a run whose key files changed misses its exact
// key and starts from the entry's latest archive.
//
// Mutation (run, restore): in restoreCaches, drop the restoreFallback case;
// the second run starts cold and this test fails.
func TestRestoreCachesFallsBack(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	withBucket(h)
	h.deps.CacheRoot = "cache2/"
	h.deps.Now = newClock().Now
	var logs bytes.Buffer
	h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	// The first run changes the key file, so its archive is not the second
	// run's exact key.
	if _, err := h.run(t, fillCache(h, "a new lockfile\n"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	secondRun(t, h)
	cacheFile := filepath.Join(envValue(h.deps.Env, "HOME"), ".fugaro-test-cache", "pkg.tgz")
	restored := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if data, err := os.ReadFile(cacheFile); err != nil || string(data) != "deps" {
			t.Errorf("fallback not restored before implement: %q, %v", data, err)
		}
		return implement("again")(t, ctx, req)
	}
	if _, err := h.run(t, restored, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "cache restored from fallback") {
		t.Fatalf("no fallback line:\n%s", logs.String())
	}
}

// TestRestoreCachesWithoutNewKeys: an entry with neither new key hits its
// exact key as before, under its entry name, and never falls back.
func TestRestoreCachesWithoutNewKeys(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	b := withBucket(h)
	h.deps.CacheRoot = "cache2/"
	h.deps.BaseImage = "base@sha256:abc"
	clk := newClock()
	h.deps.Now = clk.Now
	var logs bytes.Buffer
	h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	if _, err := h.run(t, fillCache(h, ""), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	obj := cacheObjectAt(t, "cache2/", "base@sha256:abc", h.files["README.md"], clk.Now())
	if ok, _ := b.Exists(context.Background(), obj); !ok {
		t.Fatalf("no archive at %s", obj)
	}
	secondRun(t, h)
	if _, err := h.run(t, implement("again"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `msg="cache restored"`) || strings.Contains(logs.String(), "fallback") {
		t.Fatalf("want an exact hit and no fallback:\n%s", logs.String())
	}
}

// TestWritebackKeepsTheRestorePeriod: a run that crosses into the next month
// writes under the month it restored in, so a rollover is never defeated.
//
// Mutation (run, restore): in writeback, take the period from the clock again
// (cache.Period(..., r.d.Now())); the archive moves to the new month and this
// test fails.
func TestWritebackKeepsTheRestorePeriod(t *testing.T) {
	h := newHarness(t, cacheYAML, nil)
	b := withBucket(h)
	h.deps.BaseImage = "base@sha256:abc"
	now := time.Now().UTC()
	clk := &testClock{t: time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Second)}
	h.deps.Now = clk.Now
	start := clk.Now()
	crossMonth := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		clk.advance(2 * time.Second)
		return fillCache(h, "")(t, ctx, req)
	}
	if _, err := h.run(t, crossMonth, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.Exists(context.Background(), cacheObjectAt(t, "", "base@sha256:abc", h.files["README.md"], start)); !ok {
		t.Fatal("no archive under the period the run restored in")
	}
	if ok, _ := b.Exists(context.Background(), cacheObjectAt(t, "", "base@sha256:abc", h.files["README.md"], clk.Now())); ok {
		t.Fatal("the archive moved to the period the run ended in")
	}
}

// TestReviewRunNeverFallsBack: a review run lists nothing and restores nothing.
func TestReviewRunNeverFallsBack(t *testing.T) {
	lists := runner.CountRestoreNewestCalls(t)
	h := newHarness(t, cacheYAML, reviewTaskSpec("reviewonly", reviewOnlyYAML, 7))
	withBucket(h)
	h.deps.CacheRoot = "cache2/"
	pushReviewBranch(t, h, "feature", func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"README.md": "a different lockfile, from the fork\n"})
	})
	addPR(h, 7, "feature", "")
	if _, err := h.run(t, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if *lists != 0 {
		t.Fatalf("a review run listed the cache %d times", *lists)
	}
}

// TestNoRouteNeverLists: where the bucket opened on the job's own account a
// miss is a miss, with one info line.
func TestNoRouteNeverLists(t *testing.T) {
	lists := runner.CountRestoreNewestCalls(t)
	var logs bytes.Buffer
	h := newHarness(t, cache2YAML, nil)
	withBucket(h)
	h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if *lists != 0 {
		t.Fatalf("listed the cache %d times with no route", *lists)
	}
	if n := strings.Count(logs.String(), "cache fallback skipped"); n != 1 {
		t.Fatalf("%d skip lines, want 1:\n%s", n, logs.String())
	}
}

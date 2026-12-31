package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// These tests are the catalog build lease (UP2, D3465): two of the operator's
// machines reaching one project's catalog, which no lock on either machine can
// cover. The rig is two machines over one project — one state bucket the
// leases live in and one runs bucket the entries' build records land in, both
// opened by each machine — and the fixture is the stage's own rebuild, driven
// directly rather than through two whole `fugaro update` runs, which would
// fight over this machine's own locks and this process's own log file before
// they ever reached an entry.

// catalogLeaseRig is what two machines share: the buckets, the fake Cloud
// Build they ask about a holder's build, and the stage harness their nested
// commands are built on.
type catalogLeaseRig struct {
	t       *testing.T
	engine  *initEngine
	out     *syncBuf
	builder *fakeBuilder
	// leaseDir and recordDir are the two buckets' directories: a file://
	// bucket is one gocloud bucket per open, over shared bytes, which is what
	// two machines need — writes one makes are what the other reads, and the
	// close at the end of one run does not take the other's bucket with it.
	leaseDir, recordDir string
}

func newCatalogLeaseRig(t *testing.T) *catalogLeaseRig {
	t.Helper()
	r := &catalogLeaseRig{t: t, builder: useFakeBuilder(t), leaseDir: t.TempDir(), recordDir: t.TempDir()}
	prevLease, prevRecords := openCatalogLeaseBucket, openRecordBucket
	openCatalogLeaseBucket = func(ctx context.Context, _ *localcfg.Config) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+r.leaseDir)
	}
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+r.recordDir)
	}
	prevPoll, prevLine := catalogLeasePoll, catalogLeaseLine
	catalogLeasePoll, catalogLeaseLine = 5*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() {
		openCatalogLeaseBucket, openRecordBucket = prevLease, prevRecords
		catalogLeasePoll, catalogLeaseLine = prevPoll, prevLine
	})
	r.engine, r.out = stageEngine(t, "", nil)
	return r
}

// machine is one update's view of the stage: two of them are two machines.
func (r *catalogLeaseRig) machine() *imagesStage { return &imagesStage{e: r.engine} }

// store is the state bucket as this test reads it, which is what a person
// would read to see who holds an entry.
func (r *catalogLeaseRig) store() imagecheck.LeaseStore {
	r.t.Helper()
	b, err := blobx.Open(r.t.Context(), "file://"+r.leaseDir)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = b.Close() })
	return b
}

// leaseKey is one entry's lease key, which the test names when it reads the
// bucket itself.
func leaseKey(t *testing.T, entry string) string {
	t.Helper()
	key, err := imagecheck.LeaseKey(entry)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// writeRecord writes the entry's build record as the build's own record step
// does: the state the catalog check and the next update read.
func (r *catalogLeaseRig) writeRecord(entry string, b catalogBuild) {
	r.t.Helper()
	key, err := gcp.CatalogLegacyRecordKey("acme-app", entry)
	if err != nil {
		r.t.Fatal(err)
	}
	data, err := json.Marshal(catalogRecordState(entry, b))
	if err != nil {
		r.t.Fatal(err)
	}
	bucket, err := blobx.Open(r.t.Context(), "file://"+r.recordDir)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = bucket.Close() }()
	if err := bucket.Put(r.t.Context(), key, data, "application/json"); err != nil {
		r.t.Fatal(err)
	}
}

// build submits one entry's rebuild as `fugaro update` does, and blocks until
// the test lets it finish: a build takes a while, and this is how a test
// holds a machine inside one. It names its Cloud Build in the entry's lease
// exactly where the real nested build does — between the submission and the
// wait (image_build_catalog.go) — so a test that reads the lease of a machine
// which is building sees what a person would.
func (r *catalogLeaseRig) build(release <-chan struct{}, submissions *[]string, mu *sync.Mutex) {
	prev := catalogRebuild
	catalogRebuild = func(_ *cobra.Command, entry string, o imageBuildOptions) error {
		mu.Lock()
		*submissions = append(*submissions, entry)
		n := len(*submissions)
		mu.Unlock()
		if o.submitted != nil {
			o.submitted(fmt.Sprintf("b%04d", n))
		}
		<-release
		r.writeRecord(entry, thisReleaseBuild())
		return nil
	}
	r.t.Cleanup(func() { catalogRebuild = prev })
}

// catalogLeaseEntries is the set the stage rebuilds here: the checkout's own
// entry, in the state a record behind this release's base image leaves it.
func catalogLeaseEntries() []catalogStaleEntry {
	return []catalogStaleEntry{{
		entry: config.Entry{Name: serverEntry},
		repo:  infra.CatalogCheckRepoSpec{Repo: "acme/app", Slug: "acme-app"},
	}}
}

// serverEntry is the entry every test here rebuilds.
const serverEntry = "server"

// waitUntil fails the test when cond is not true within a few seconds, naming
// what it was waiting for: every wait here is a machine waiting on another,
// and a test that waited forever would report the timeout rather than the
// missing line.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Two updates of one project build one entry once (D3465). The second reaches
// the entry while the first is building it, and waits for that build rather
// than submitting a second one — the case no lock on either machine covers,
// and the one that pays twice for the same image.
func TestTwoUpdatersBuildOnce(t *testing.T) {
	r := newCatalogLeaseRig(t)
	a, b := r.machine(), r.machine()
	entries := catalogLeaseEntries()
	r.writeRecord(serverEntry, releaseBehindBuild())
	release := make(chan struct{})
	var mu sync.Mutex
	var submissions []string
	r.build(release, &submissions, &mu)

	var wg sync.WaitGroup
	var resA, resB []catalogBuildResult
	wg.Add(1)
	go func() {
		defer wg.Done()
		resA = a.rebuildCatalog(t.Context(), entries)
	}()
	// The second update reaches the entry once the first is inside its build:
	// this is the overlap the lease is about, and a bare race between two
	// goroutines would only sometimes give it.
	waitUntil(t, "the first update to submit its build", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(submissions) == 1
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		resB = b.rebuildCatalog(t.Context(), entries)
	}()
	// The second update is either waiting on the entry's lease or — the state
	// this test exists to rule out — submitting a second build of the same
	// entry beside the first.
	waitUntil(t, "the second update to wait for the first's build or submit one of its own", func() bool {
		if strings.Contains(r.out.String(), "another update is building it") {
			return true
		}
		mu.Lock()
		defer mu.Unlock()
		return len(submissions) > 1
	})
	close(release)
	wg.Wait()

	mu.Lock()
	got := len(submissions)
	mu.Unlock()
	if got != 1 {
		t.Errorf("two updates of one project submitted %d catalog build(s), want one: the entry's lease is what makes the second wait (D3465)", got)
	}
	if len(resA) != 1 || resA[0].err != nil || resA[0].rebuiltElsewhere {
		t.Errorf("the update that held the lease came to %+v, want its own rebuild", resA)
	}
	if len(resB) != 1 || resB[0].err != nil || !resB[0].rebuiltElsewhere {
		t.Errorf("the update that waited came to %+v, want the entry left to the build it waited for", resB)
	}
	if _, ok, err := imagecheck.ReadLease(t.Context(), r.store(), leaseKey(t, serverEntry)); err != nil || ok {
		t.Errorf("the entry's lease stands after both updates finished: ok %v err %v", ok, err)
	}
}

// What a run that left an entry to another update's build tells the person:
// one line per entry, and the stage's own line carrying the count — the
// report the waiting run's outcome is made of (catalogOutcome, UP2).
func TestAnotherUpdatesBuildIsReported(t *testing.T) {
	var out syncBuf
	parts := reportCatalogBuilds(&out, nil, []string{"server"})
	if want := "  server: rebuilt by another update's build; this run left it to that run\n"; !strings.Contains(out.String(), want) {
		t.Errorf("the report does not say %q:\n%s", want, out.String())
	}
	if want := "  rebuilt by another update: 1 catalog image(s)\n"; !strings.Contains(out.String(), want) {
		t.Errorf("the report does not say %q:\n%s", want, out.String())
	}
	if want := "1 catalog image(s) rebuilt by another update (server)"; strings.Join(parts, "; ") != want {
		t.Errorf("the stage's own line reads %q, want %q", strings.Join(parts, "; "), want)
	}
}

// An entry this run must wait for is waited for: while another machine's
// update builds it, this run says so — and says it again while it waits — and
// submits nothing. It ends on the entry's own build record, which the holder's
// build writes, rather than on a claim about the build (D3465).
func TestEagerEntryWaitsOnHolder(t *testing.T) {
	r := newCatalogLeaseRig(t)
	entries := catalogLeaseEntries()
	r.writeRecord(serverEntry, releaseBehindBuild())
	// Another machine's update holds the entry's lease and its build is out.
	store := r.store()
	held, err := imagecheck.TakeLease(t.Context(), store, imagecheck.NewLease(serverEntry, "the other machine", time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.NameBuild(t.Context(), store, "b-other"); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var mu sync.Mutex
	var submissions []string
	r.build(release, &submissions, &mu)

	done := make(chan []catalogBuildResult, 1)
	go func() { done <- r.machine().rebuildCatalog(t.Context(), entries) }()
	waitUntil(t, "the run to say it is waiting on the other update's build", func() bool {
		return strings.Contains(r.out.String(), "another update is building it (Cloud Build b-other)")
	})
	// The holder's build lands: its record step writes the entry's record.
	r.writeRecord(serverEntry, thisReleaseBuild())
	res := <-done

	mu.Lock()
	got := len(submissions)
	mu.Unlock()
	if got != 0 {
		t.Errorf("the run submitted %d rebuild(s) of an entry another update was building", got)
	}
	if len(res) != 1 || res[0].err != nil || !res[0].rebuiltElsewhere {
		t.Errorf("the run came to %+v, want the entry left to the build it waited for", res)
	}
	after, ok, err := imagecheck.ReadLease(t.Context(), store, leaseKey(t, serverEntry))
	if err != nil {
		t.Fatal(err)
	}
	if !ok || after.Lease.Holder != "the other machine" {
		t.Errorf("the waiting run wrote or deleted a lease that is not its own: %+v ok %v", after.Lease, ok)
	}
}

// TestLandedHolderBuildTakenOver: an update that stopped before it collected its
// build leaves a lease naming a build that landed. A later release finds the
// entry stale again and builds it, instead of waiting out the lease.
func TestLandedHolderBuildTakenOver(t *testing.T) {
	r := newCatalogLeaseRig(t)
	r.writeRecord(serverEntry, releaseBehindBuild())
	held, err := imagecheck.TakeLease(t.Context(), r.store(), imagecheck.NewLease(serverEntry, "the other machine", time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.NameBuild(t.Context(), r.store(), "b-other"); err != nil {
		t.Fatal(err)
	}
	r.builder.statuses = map[string]string{"b-other": "SUCCESS"}
	release := make(chan struct{})
	close(release)
	var mu sync.Mutex
	var submissions []string
	r.build(release, &submissions, &mu)

	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	res := r.machine().rebuildCatalog(ctx, catalogLeaseEntries())
	if ctx.Err() != nil {
		t.Error("the run waited on a build that had landed")
	}
	if len(submissions) != 1 || len(res) != 1 || res[0].err != nil || res[0].rebuiltElsewhere {
		t.Errorf("%d builds submitted and the run came to %+v, want its own rebuild", len(submissions), res)
	}
}

// A lease whose holder's build ended in a failure does not stop the entry: the
// run takes the lease over at the generation it read — naming its own build in
// it — and rebuilds the entry, then releases the lease it holds (D3465).
func TestFailedHolderBuildTakenOver(t *testing.T) {
	r := newCatalogLeaseRig(t)
	entries := catalogLeaseEntries()
	r.writeRecord(serverEntry, releaseBehindBuild())
	store := r.store()
	held, err := imagecheck.TakeLease(t.Context(), store, imagecheck.NewLease(serverEntry, "the other machine", time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.NameBuild(t.Context(), store, "b-other"); err != nil {
		t.Fatal(err)
	}
	r.builder.failBuild("b-other")
	release := make(chan struct{})
	var mu sync.Mutex
	var submissions []string
	r.build(release, &submissions, &mu)

	done := make(chan []catalogBuildResult, 1)
	go func() { done <- r.machine().rebuildCatalog(t.Context(), entries) }()
	waitUntil(t, "the run to submit the rebuild of the failed holder's entry", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(submissions) == 1
	})
	// The run names its build in the lease after it submits it, so the count of
	// submissions can reach 1 a moment before the lease says so.
	waitUntil(t, "the run to name its build in the lease it took over", func() bool {
		l, ok, err := imagecheck.ReadLease(t.Context(), store, leaseKey(t, serverEntry))
		return err == nil && ok && l.Lease.BuildID != "" && l.Lease.BuildID != "b-other"
	})
	mine, ok, err := imagecheck.ReadLease(t.Context(), store, leaseKey(t, serverEntry))
	if err != nil || !ok {
		t.Fatalf("the run built the entry under no lease of its own: ok %v err %v", ok, err)
	}
	if mine.Lease.Holder == "the other machine" {
		t.Errorf("the run built under the failed holder's lease: %+v", mine.Lease)
	}
	if mine.Lease.BuildID == "" || mine.Lease.BuildID == "b-other" {
		t.Errorf("the taken-over lease names %q, want the build this run submitted", mine.Lease.BuildID)
	}
	close(release)
	res := <-done

	mu.Lock()
	got := len(submissions)
	mu.Unlock()
	if got != 1 {
		t.Errorf("the run submitted %d rebuild(s), want one", got)
	}
	if len(res) != 1 || res[0].err != nil || res[0].rebuiltElsewhere {
		t.Errorf("the run came to %+v, want its own rebuild", res)
	}
	if _, ok, err := imagecheck.ReadLease(t.Context(), store, leaseKey(t, serverEntry)); err != nil || ok {
		t.Errorf("the lease its own build ended under stands: ok %v err %v", ok, err)
	}
}

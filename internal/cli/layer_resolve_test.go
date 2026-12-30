package cli

//fugaro:labels layer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

var layerNow = time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)

// Review Focus 1: no fresh window, so a publish is seen at once.
func TestFindLayerReadsTheBucketEveryTime(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	first, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow)
	if err != nil || first.Layer == nil || first.Layer.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("first = %+v, %v", first, err)
	}
	v2 := strings.Replace(testProjectLayer, "model: claude-sonnet-5-5,", "review_rounds: 2, model: claude-sonnet-5-5,", 1)
	writeBucketFile(t, f, config.ReposKey, v2)
	second, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(time.Minute))
	if err != nil || second.Layer.SHA256 != config.LayerSum([]byte(v2)) || second.Note != "" {
		t.Fatalf("second = %+v, %v", second, err)
	}
}

// TestProjectLayerOfAnchorsOnTheConfig: the seam a moved command reads the
// repo settings through is findLayer under the selected config's own anchor (the
// anchor `fugaro config repos` builds when it runs outside a checkout), so a
// caller gets the bucket's own object with no note, the line that says what
// stood in when the read fell back, and an error rather than "no layer" for an
// object this build cannot use.
func TestProjectLayerOfAnchorsOnTheConfig(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	layer, note, err := ProjectReposOf(context.Background(), lc)
	if err != nil || layer == nil || note != "" || layer.SHA256 != config.LayerSum([]byte(testProjectLayer)) {
		t.Fatalf("ProjectReposOf = %+v, %q, %v", layer, note, err)
	}
	// A config naming no project has no anchor to read a layer under, and the
	// caller is told that rather than being handed another project's layer.
	none, noneNote, err := ProjectReposOf(context.Background(), &localcfg.Config{})
	if err != nil || none != nil || !strings.Contains(noneNote, "names no project") {
		t.Fatalf("unanchored = %+v, %q, %v", none, noneNote, err)
	}
	// A bucket that cannot be reached hands back the copy the read above left on
	// this machine, with the line that says so and how old that copy is: the
	// line is what a caller prints beside the figures it decides.
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	layer, note, err = ProjectReposOf(context.Background(), lc)
	if err != nil || layer == nil || !strings.Contains(note, "using the cached repo settings") || !strings.Contains(note, "old") {
		t.Fatalf("unreachable = %+v, %q, %v", layer, note, err)
	}
	layerRead = read
	writeBucketFile(t, f, config.ReposKey, "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates: [1]\n")
	if _, _, err := ProjectReposOf(context.Background(), lc); err == nil || !strings.Contains(err.Error(), "is invalid") {
		t.Fatalf("an invalid published layer = %v, want the read's own refusal", err)
	}
}

func TestFindLayerCacheOnlyWhenUnreachable(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(3*24*time.Hour))
	if err != nil || got.Layer == nil || !strings.Contains(got.Note, "using the cached repo settings of aurora, 3 days old") {
		t.Fatalf("unreachable: %+v, %v", got, err)
	}
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(8*24*time.Hour)); err == nil {
		t.Fatal("an 8-day-old cache stood in")
	}
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &googleapi.Error{Code: 403, Message: "forbidden"}
	}
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "no access") {
		t.Fatalf("a 403 fell back to the cache: %v", err)
	}
}

// TestFindLayerCacheOnlyWhenBucketCannotBeOpened is
// TestFindLayerCacheOnlyWhenUnreachable's unreachable case, but for a
// bucket that fails to open at all (no route, refused connection): the
// cache stands in exactly as when it opens but the read fails (decision
// L13 does not distinguish the two).
func TestFindLayerCacheOnlyWhenBucketCannotBeOpened(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(3*24*time.Hour))
	if err != nil || got.Layer == nil || !strings.Contains(got.Note, "using the cached repo settings of aurora, 3 days old") {
		t.Fatalf("unreachable to open: %+v, %v", got, err)
	}
}

// Production risk: findLayer must not hang when the bucket client retries
// a flaky or offline network forever; layerBucketTimeout bounds both the
// open and the read, and a timeout is isUnreachable's own
// context.DeadlineExceeded case, so it falls back to the cache exactly as
// a dial failure or a 5xx would.
//
// Mutation (run, restore): drop the `context.WithTimeout` wrap around the
// layerRead call in findLayer (pass ctx straight through), and this test
// hangs until the outer test timeout kills the whole run, instead of
// returning within layerBucketTimeout.
func TestFindLayerTimesOutAndFallsBackToTheCache(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	oldTimeout := layerBucketTimeout
	layerBucketTimeout = 20 * time.Millisecond
	t.Cleanup(func() { layerBucketTimeout = oldTimeout })
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(ctx context.Context, b *blobx.Bucket) ([]byte, int64, error) {
		<-ctx.Done() // a client stuck retrying a dead connection
		return nil, 0, ctx.Err()
	}
	start := time.Now()
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(time.Hour))
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("findLayer took %s; layerBucketTimeout did not bound the read", d)
	}
	if err != nil || got.Layer == nil || !strings.Contains(got.Note, "unreachable") {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// The bucket opener must receive findLayer's own incoming context, never a
// context.WithTimeout derived from it and cancelled before findLayer
// returns: gocloud's gcsblob driver loads default credentials once per
// process (a sync.Once in lazyCredsOpener) using the FIRST open's context,
// and oauth2 keeps that context for every later token refresh. A cancelled
// one there would make every later open and read in the whole process fail
// with "context canceled" once this call's timeout passed — proven by
// reverting the fix (wrapping the open in context.WithTimeout again) below.
// Opening itself does no network I/O, so there is nothing to time-bound
// here; TestFindLayerTimesOutAndFallsBackToTheCache covers the read, which
// is where a flaky network can actually hang.
//
// This exercises the real blobx.Open (a file:// bucket, never gs://) so a
// spy only wraps it to capture the context it receives, rather than
// replacing it outright.
func TestFindLayerOpensWithTheIncomingContextNeverACancelledOne(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	var openCtx context.Context
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		openCtx = ctx
		return open(ctx, url)
	}
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	if openCtx == nil {
		t.Fatal("layerBucketOpener was never called")
	}
	if err := openCtx.Err(); err != nil {
		t.Fatalf("the context the bucket opener received is already done after findLayer returned (%v): a timeout wrapped around Open would poison every later GCS token refresh in the process", err)
	}
}

// Review Focus 4.
func TestFindLayerRefusesAnInvalidObject(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, layerWithDefaults("  followup: { trusted: ['1'] }\n"))
	_, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), fileEnv(t, f).lc, layerOptions{}, layerNow)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro/project-repos.yaml is invalid") ||
		!strings.Contains(err.Error(), "followup.trusted may only be set in: repo") {
		t.Fatalf("err = %v", err)
	}
}

// TestFindLayerScopeRefusalNamesUpgrade: a layer carrying a key this release
// scopes out is refused with both fixes — republish a valid one, or upgrade
// Fugaro, which is the fix when a newer release wrote the key (D4030).
func TestFindLayerScopeRefusalNamesUpgrade(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, layerWithDefaults("  followup: { trusted: ['1'] }\n"))
	_, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), fileEnv(t, f).lc, layerOptions{}, layerNow)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "upgrade Fugaro") {
		t.Fatalf("err = %v", err)
	}
}

func TestFindLayerAbsentIsNone(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), fileEnv(t, f).lc, layerOptions{}, layerNow)
	if err != nil || got.Layer != nil || got.Unknown {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// Review Focus 5: no gcp_project:, no layer, no bucket read.
func TestUnanchoredCheckoutIgnoresTheLayer(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	reads := 0
	layerRead = func(ctx context.Context, b *blobx.Bucket) ([]byte, int64, error) { reads++; return read(ctx, b) }
	got, err := findLayer(context.Background(), os.Getenv, []byte("version: 1\nproject: aurora\n"), fileEnv(t, f).lc, layerOptions{}, layerNow)
	if err != nil || got.Layer != nil || reads != 0 {
		t.Fatalf("got %+v, %v, %d reads", got, err, reads)
	}
}

func TestResolveFugaroYAMLMinimal(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	rf, err := resolveFugaroYAML(context.Background(), []byte(minimalAnchored), fileEnv(t, f).lc, layerOptions{})
	if err != nil || len(rf.Problems) > 0 {
		t.Fatalf("%v %v", err, rf.Problems)
	}
	if rf.Cfg.Workflows[config.ImplicitWorkflow].Commands.Test != "sh test.sh" || rf.Res.SourceOf("workflows.default.commands.test") != "template svc" {
		t.Fatalf("resolved %+v", rf.Cfg.Workflows)
	}
}

func TestResolveFugaroYAMLOfflineWithoutCache(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	rf, err := resolveFugaroYAML(context.Background(), []byte(minimalAnchored), fileEnv(t, f).lc, layerOptions{Offline: true})
	if err != nil || !rf.Layer.Unknown || len(rf.Problems) == 0 || !strings.Contains(rf.Problems[len(rf.Problems)-1].Message, "--project-layer") {
		t.Fatalf("%v %+v", err, rf)
	}
}

// (a) An object over the size limit is always an error, in strict and in
// lenient mode: it is present and published, never "no layer", and never
// silently swallowed the way an unreadable bucket is in lenient mode.
func TestFindLayerOversizedObjectIsAlwaysAnError(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, fmt.Errorf("%s: %w (70000 bytes, the cap is %d)", config.ReposKey, blobx.ErrTooLarge, config.ReposMaxBytes)
	}
	for _, lenient := range []bool{false, true} {
		got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Lenient: lenient}, layerNow)
		if err == nil || got.Unknown || got.Layer != nil || !strings.Contains(err.Error(), "over the") {
			t.Fatalf("lenient=%v: got %+v, %v", lenient, got, err)
		}
	}
}

// (b) ErrNotExist (the layer was retired or never published) drops a stale
// cache entry: a repository must not keep resolving against a layer the
// project withdrew.
func TestFindLayerAbsentDropsStaleCache(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	if _, ok := localcfg.LoadReposCache(os.Getenv, "aurora"); !ok {
		t.Fatal("expected a cache entry after the first read")
	}
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) { return nil, 0, blobx.ErrNotExist }
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(time.Minute))
	if err != nil || got.Layer != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, ok := localcfg.LoadReposCache(os.Getenv, "aurora"); ok {
		t.Fatal("a stale cache entry survived the layer going absent")
	}
}

// (c) A forged or otherwise invalid published object deletes the cache
// entry: the next command must not keep offering a cache of a layer that
// no longer validates.
func TestFindLayerInvalidObjectDropsTheCache(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, config.ReposKey, layerWithDefaults("  followup: { trusted: ['1'] }\n"))
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow.Add(time.Minute)); err == nil {
		t.Fatal("a forged object was accepted")
	}
	if _, ok := localcfg.LoadReposCache(os.Getenv, "aurora"); ok {
		t.Fatal("the cache survived an invalid published object")
	}
}

// (d) and message (3): a corrupt local cache entry fails closed (never
// silently treated as no layer or as the published object) and is
// deleted; the error blames the local cache specifically, not the
// operator, and tells the caller to rerun.
func TestFindLayerCorruptCacheFailsClosed(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	lc := fileEnv(t, f).lc
	if err := localcfg.SaveReposCache(os.Getenv, "aurora", localcfg.SharedCacheEntry{
		GCPProject: "proj-1234", Bucket: "fugaro-runs-proj-1234", CheckedAt: layerNow,
		YAML: layerWithDefaults("  followup: { trusted: ['1'] }\n"),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Offline: true}, layerNow.Add(time.Minute))
	switch {
	case err == nil || got.Layer != nil:
		t.Fatalf("got %+v, %v", got, err)
	case !strings.Contains(err.Error(), "local cache"):
		t.Fatalf("does not blame the local cache: %v", err)
	case strings.Contains(err.Error(), "ask an operator"):
		t.Fatalf("blames an operator for a local cache problem: %v", err)
	}
	if _, ok := localcfg.LoadReposCache(os.Getenv, "aurora"); ok {
		t.Fatal("the corrupt cache entry survived")
	}
}

// (e) The cache is refused, offline, when it belongs to another
// installation: a different GCP project, or a different bucket.
func TestFindLayerOfflineRefusesACacheOfAnotherInstallation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry localcfg.SharedCacheEntry
	}{
		{"a different GCP project", localcfg.SharedCacheEntry{GCPProject: "proj-9999", Bucket: "fugaro-runs-proj-1234", CheckedAt: layerNow, YAML: testProjectLayer}},
		{"a different bucket", localcfg.SharedCacheEntry{GCPProject: "proj-1234", Bucket: "fugaro-runs-other", CheckedAt: layerNow, YAML: testProjectLayer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			isolateCache(t)
			publishedLayer(t, f, "")
			lc := fileEnv(t, f).lc
			if err := localcfg.SaveReposCache(os.Getenv, "aurora", tc.entry); err != nil {
				t.Fatal(err)
			}
			got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Offline: true}, layerNow.Add(time.Minute))
			if err != nil || !got.Unknown || got.Layer != nil || !strings.Contains(got.Note, "no repo settings of aurora is cached") {
				t.Fatalf("%s: got %+v, %v", tc.name, got, err)
			}
		})
	}
}

// (f) Lenient with no project config selected forces cache-only and never
// opens the bucket at all (not merely "never reads" it).
func TestFindLayerLenientNoConfigNeverOpensTheBucket(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	opens := 0
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) { opens++; return open(ctx, url) }
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{Lenient: true}, layerNow)
	if err != nil || !got.Unknown || got.Layer != nil || opens != 0 {
		t.Fatalf("got %+v, %v, %d opens", got, err, opens)
	}
}

// (g) Lenient with a config selected and an unreadable bucket (not a
// network-unreachable one, which the cache would cover) leaves the layer
// unknown with a note; it never fails the command the way strict mode
// would.
func TestFindLayerLenientWithConfigUnreadableBucketDoesNotFail(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &googleapi.Error{Code: 500, Message: "server error"}
	}
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Lenient: true}, layerNow)
	if err != nil || !got.Unknown || got.Layer != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// findLayer must never open a gs:// bucket this installation's own
// endpoints say is a fake (sharedcfg.go's own bucket reads already refuse
// this the same way): skipGSOnFakeEndpoints is off for every other test in
// this package (main_test.go), since they reach buckets through seams
// while carrying fake endpoints, so this test turns it back on, as the
// tests of the skip itself in sharedcfg_test.go and init_fugaroyaml_test.go
// do, to exercise the guard rather than the seam.
//
// Mutation (run, restore): delete the `if lc != nil &&
// fakeEndpointsOnGS(lc, bucketURL)` block from findLayer, and this test
// fails: layerBucketOpener is never overridden here, so it would call the
// real blobx.Open with a gs:// URL (main_test.go's TestMain would panic
// the whole run, which is the point: this guard is what keeps that panic
// from ever firing for a config like this one).
func TestFindLayerSkipsAFakeEndpointGSBucket(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := *fileEnv(t, f).lc
	lc.Bucket = "" // as a real installation's config would be: BucketURL() falls back to gs://<runs_bucket>
	old := skipGSOnFakeEndpoints
	skipGSOnFakeEndpoints = true
	t.Cleanup(func() { skipGSOnFakeEndpoints = old })

	lenient, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), &lc, layerOptions{Lenient: true}, layerNow)
	if err != nil || !lenient.Unknown || lenient.Layer != nil || !strings.Contains(lenient.Note, "fake") {
		t.Fatalf("lenient: got %+v, %v", lenient, err)
	}
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), &lc, layerOptions{}, layerNow); err == nil || !strings.Contains(err.Error(), "fake") {
		t.Fatalf("strict: %v", err)
	}
}

// The fake-endpoint branch itself falls back to a fresh cache exactly like
// an unreachable bucket does (decision L13), not just "not checked":
// TestFindLayerSkipsAFakeEndpointGSBucket never primes a cache, so its
// `ours` is always false and never exercises the `if ours { return
// fromCache(...) }` line inside that branch.
//
// Mutation (run, restore): delete the `if ours { return
// fromCache(unreachableNote) }` two lines from the fake-endpoint branch in
// findLayer (falling straight through to unread), and this test fails: the
// cached layer disappears and the note stops mentioning "unreachable".
func TestFindLayerFakeEndpointFallsBackToAFreshCache(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := *fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), &lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	lc.Bucket = "" // as a real installation's config would be: BucketURL() falls back to gs://<runs_bucket>
	old := skipGSOnFakeEndpoints
	skipGSOnFakeEndpoints = true
	t.Cleanup(func() { skipGSOnFakeEndpoints = old })
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), &lc, layerOptions{}, layerNow.Add(time.Minute))
	if err != nil || got.Layer == nil || got.Layer.SHA256 != config.LayerSum([]byte(testProjectLayer)) || !strings.Contains(got.Note, "unreachable") {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// (h) A runs bucket that is not the default name gets no layer, with a
// note, rather than reading another installation's bucket.
func TestFindLayerNonDefaultBucketNameGetsNoLayer(t *testing.T) {
	f := newCloudFixture(t) // runs_bucket: unused-bucket, not the default name
	isolateCache(t)
	lc := fileEnv(t, f).lc
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow)
	if err != nil || got.Layer != nil || !strings.Contains(got.Note, "needs the default runs bucket name") {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// Messages (1) and (2): the offline note says "--offline:" only when the
// user actually passed --offline, never when a lenient command forced it
// because no project config is selected.
func TestFindLayerOfflineNoteOnlySaysOfflineWhenPassed(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	if _, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow); err != nil {
		t.Fatal(err)
	}
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Offline: true}, layerNow.Add(time.Hour))
	if err != nil || !strings.HasPrefix(got.Note, "--offline:") {
		t.Fatalf("explicit --offline: got %+v, %v", got, err)
	}
	got, err = findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{Lenient: true}, layerNow.Add(time.Hour))
	if err != nil || strings.Contains(got.Note, "--offline") {
		t.Fatalf("forced by lenient with no config selected: got %+v, %v", got, err)
	}
}

// Message (2): the "no repo settings is cached" note gives its own true
// reason in each of its three cases, never the same sentence for all.
func TestFindLayerOfflineNoteNamesItsTrueReason(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	lc := fileEnv(t, f).lc

	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{Lenient: true}, layerNow)
	if err != nil || !strings.Contains(got.Note, "no project config is selected and no repo settings of aurora is cached") {
		t.Fatalf("no config selected, nothing cached: got %+v, %v", got, err)
	}

	got, err = findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Offline: true}, layerNow)
	if err != nil || strings.Contains(got.Note, "no project config is selected") || !strings.Contains(got.Note, "no repo settings of aurora is cached") {
		t.Fatalf("--offline with a config selected: got %+v, %v", got, err)
	}

	if err := localcfg.SaveReposCache(os.Getenv, "aurora", localcfg.SharedCacheEntry{
		GCPProject: "proj-1234", Bucket: "fugaro-runs-proj-1234", CheckedAt: layerNow, YAML: testProjectLayer,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{Offline: true}, layerNow.Add(8*24*time.Hour))
	if err != nil || strings.Contains(got.Note, "no repo settings of aurora is cached") || !strings.Contains(got.Note, "days old, over the 7-day offline limit") {
		t.Fatalf("a stale cache: got %+v, %v", got, err)
	}
}

// Message (4): a bucket open failure that is not an unreachable network
// (here, access denied) carries the repo settings' context and the
// bucket, and reads as "no access" through bucketErrFor, not a generic
// remote failure.
func TestFindLayerOpenFailureGoesThroughBucketErrFor(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	lc := fileEnv(t, f).lc
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, &googleapi.Error{Code: 403, Message: "forbidden"}
	}
	_, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow)
	if err == nil || !strings.Contains(err.Error(), "no access") || !strings.Contains(err.Error(), "the repo settings of aurora") {
		t.Fatalf("err = %v", err)
	}
}

// Message (5): a selected project config whose own name differs from the
// repository's project: never has its bucket substituted (findLayer, line
// ~120), but that alone does not guarantee isolation if some other caller
// of config.Resolve (the runner, against a different ref) is handed a
// mismatched repository and layer; config.Resolve's own anchor check
// refuses that pairing regardless.
func TestResolveRefusesALayerOfAnotherProject(t *testing.T) {
	layer, ps := config.ParseProjectRepos([]byte(testProjectLayer), config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if len(ps) > 0 {
		t.Fatalf("test layer: %v", ps)
	}
	_, _, ps = config.Resolve([]byte("version: 1\nproject: other\ngcp_project: proj-1234\n"), layer)
	if len(ps) == 0 || !strings.Contains(ps[0].Message, "aurora") {
		t.Fatalf("Resolve did not refuse a mismatched project: %v", ps)
	}
}

// o.Data (Cloud Build, the check job: a layer already read and checked)
// never touches the bucket, succeeds on a valid layer and fails, naming
// Where, on an invalid one.
func TestFindLayerFromData(t *testing.T) {
	opens := 0
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) { opens++; return open(ctx, url) }

	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{Data: []byte(testProjectLayer), Where: "the pinned copy"}, layerNow)
	if err != nil || got.Layer == nil || got.Where != "the pinned copy" || opens != 0 {
		t.Fatalf("got %+v, %v, %d opens", got, err, opens)
	}

	_, err = findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil,
		layerOptions{Data: []byte(layerWithDefaults("  followup: { trusted: ['1'] }\n")), Where: "the pinned copy"}, layerNow)
	if err == nil || !strings.Contains(err.Error(), "the pinned copy is invalid") {
		t.Fatalf("err = %v", err)
	}
	if opens != 0 {
		t.Fatalf("%d opens", opens)
	}
}

// o.File (--project-layer FILE) never touches the bucket, succeeds on a
// valid file, fails naming the path on an invalid one, and surfaces
// readReposFile's own errors (here, a missing file) as a user error.
func TestFindLayerFromFile(t *testing.T) {
	opens := 0
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) { opens++; return open(ctx, url) }

	dir := t.TempDir()
	path := filepath.Join(dir, "layer.yaml")
	if err := os.WriteFile(path, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{File: path}, layerNow)
	if err != nil || got.Layer == nil || got.Where != path {
		t.Fatalf("got %+v, %v", got, err)
	}

	if err := os.WriteFile(path, []byte(layerWithDefaults("  followup: { trusted: ['1'] }\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{File: path}, layerNow)
	if err == nil || !strings.Contains(err.Error(), path+" is invalid") {
		t.Fatalf("invalid file: err = %v", err)
	}

	missing := filepath.Join(dir, "missing.yaml")
	_, err = findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{File: missing}, layerNow)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("missing file: err = %v", err)
	}
	if opens != 0 {
		t.Fatalf("%d opens", opens)
	}
}

// o.NoBucket (the daily check job, whose account cannot read fugaro/)
// without Data means none applies, and the bucket is never opened.
func TestFindLayerNoBucketIsNone(t *testing.T) {
	opens := 0
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) { opens++; return open(ctx, url) }
	got, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), nil, layerOptions{NoBucket: true}, layerNow)
	if err != nil || got.Layer != nil || got.Unknown || opens != 0 {
		t.Fatalf("got %+v, %v, %d opens", got, err, opens)
	}
}

// readReposFile's own error paths: a missing file; a non-regular file
// (a directory, a FIFO, a symlink to each and to a regular file); and one
// over the size limit. A regular file within the limit is read whole. This
// is now config.ReadRegular, the one reader of an untrusted path in this
// codebase (readFugaroYAML, its other caller, has the identical table in
// TestReadFugaroYAMLRefusesWhatIsNotARegularFile); this test exists to
// pin that readReposFile is really that reader, not a reader of its own
// that could drift from it (as it once did: the previous readReposFile
// opened the path directly, following a symlink to any file the user
// could read).
//
// Mutation (run, restore): revert readReposFile to open the path directly
// (os.OpenFile without O_NOFOLLOW, as it did before), and the "symlink to
// a regular file" and "symlink to a directory" cases below fail (the
// symlink is read or its target's own error shows through, not "symbolic
// link").
func TestReadLayerFile(t *testing.T) {
	dir := t.TempDir()

	if _, err := readReposFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("a missing file was read")
	}

	ok := filepath.Join(dir, "ok.yaml")
	if err := os.WriteFile(ok, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readReposFile(ok)
	if err != nil || string(data) != testProjectLayer {
		t.Fatalf("regular file: got %q, %v", data, err)
	}

	sub := filepath.Join(dir, "subdir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.yaml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	okLink := filepath.Join(dir, "ok-link.yaml")
	if err := os.Symlink(ok, okLink); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(dir, "dir-link.yaml")
	if err := os.Symlink(sub, dirLink); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(big, make([]byte, config.ReposMaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct{ path, want string }{
		"directory":              {sub, "not a regular file"},
		"fifo":                   {fifo, "not a regular file"},
		"symlink to a file":      {okLink, "symbolic link"},
		"symlink to a directory": {dirLink, "symbolic link"},
		"too big":                {big, "larger than"},
	} {
		t.Run(name, func(t *testing.T) {
			// A FIFO with no writer must refuse at once (config.ReadRegular
			// rejects it from the Lstat alone, before any open): proven with
			// a deadline, not trusted from the implementation.
			done := make(chan struct{})
			var b []byte
			var err error
			go func() {
				defer close(done)
				b, err = readReposFile(tc.path)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("readReposFile blocked")
			}
			if err == nil || len(b) != 0 {
				t.Fatalf("read %d bytes, err %v", len(b), err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// parseCheckoutFugaroYAML converts a findLayer/resolveFugaroYAML error
// (here, an invalid published object, which is always an error, even in
// the lenient mode parseCheckoutFugaroYAML always uses) into a single
// Problem naming "repo settings", with a nil Cfg.
func TestParseCheckoutFugaroYAMLConvertsAnErrorToAProblem(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, layerWithDefaults("  followup: { trusted: ['1'] }\n"))
	cfg, ps := parseCheckoutFugaroYAML(context.Background(), []byte(minimalAnchored), fileEnv(t, f).lc)
	if cfg != nil {
		t.Fatalf("cfg = %+v, want nil", cfg)
	}
	if len(ps) != 1 || ps[0].Path != "repo settings" || !strings.Contains(ps[0].Message, "is invalid") {
		t.Fatalf("ps = %+v", ps)
	}
}

// While the move is owed an old object that cannot be read is never "no layer":
// a launch would go on without the project's floors.
func TestFindLayerOldObjectUnreadableIsNeverNoLayer(t *testing.T) {
	for name, arrange := range map[string]func(t *testing.T, f *cloudFixture){
		"oversized": func(t *testing.T, f *cloudFixture) {
			writeBucketFile(t, f, legacyReposKey, strings.Repeat("a: 1\n", config.ReposMaxBytes/4))
		},
		"unreadable": func(t *testing.T, f *cloudFixture) {
			writeBucketFile(t, f, legacyReposKey, testProjectLayer)
			p := filepath.Join(f.dir, "runs", filepath.FromSlash(legacyReposKey))
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			isolateCache(t)
			publishedLayer(t, f, "")
			arrange(t, f)
			lc := fileEnv(t, f).lc
			fl, err := findLayer(context.Background(), os.Getenv, []byte(minimalAnchored), lc, layerOptions{}, layerNow)
			if err == nil && fl.Layer == nil {
				t.Fatal("resolved as no layer with the old object unreadable")
			}
		})
	}
}

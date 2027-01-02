package cli

//fugaro:labels runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"gocloud.dev/blob"
	"gocloud.dev/blob/driver"
	"gocloud.dev/blob/memblob"
	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/backendtest"
	"github.com/dimipaun/fugaro/internal/backend/batch"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

type lsOut struct {
	Runs     []runview.Row  `json:"runs"`
	Totals   runview.Totals `json:"totals"`
	Warnings []string       `json:"warnings"`
}

func seedRun(t *testing.T, f *cloudFixture, id, batch, who string, launched bool) string {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, id)
	_ = s.CreateTask(ctx, &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", Batch: batch, RequestedBy: who})
	if !launched {
		return ""
	}
	exec := startRunExecution(f, testutil.JobNamed(appSlug, "web"), appSlug, id)
	_ = s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, Execution: exec, LaunchedAt: time.Now()})
	return exec
}

func TestLsFiltersAndTotals(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5" // where the fixture's backend lists
	today := time.Now().UTC().Format("20060102")
	e1 := seedRun(t, f, today+"-000001-aaaa", "b1", "someone@example.com", true)
	seedRun(t, f, today+"-000002-bbbb", "b1", "other@example.com", true)
	seedRun(t, f, today+"-000003-cccc", "b2", "someone@example.com", false)
	seedRun(t, f, "20200101-000000-dddd", "b1", "someone@example.com", false) // outside --since // runid-guard:allow
	f.run.SetState(e1, backend.StateRunning)

	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got lsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 3 || got.Runs[0].Status != runview.StatusUnlaunched || got.Totals.Runs != 3 {
		t.Fatalf("ls = %+v", got)
	}
	out, _, _ = execute(t, "runs", "ls", "--json", "--mine", "--batch", "b1")
	_ = json.Unmarshal([]byte(out), &got)
	if len(got.Runs) != 1 || got.Runs[0].Status != "running" || got.Runs[0].Cost.ComputeUSD <= 0 {
		t.Fatalf("ls --mine --batch b1 = %+v", got.Runs)
	}
	out, _, _ = execute(t, "runs", "ls", "--json", "--since", "0")
	_ = json.Unmarshal([]byte(out), &got)
	if len(got.Runs) != 4 {
		t.Fatalf("ls --since 0 = %d runs", len(got.Runs))
	}
	human, _, err := execute(t, "runs", "ls")
	if err != nil || !strings.Contains(human, "unlaunched") || !strings.Contains(human, "3 runs") {
		t.Fatalf("human ls = %s, %v", human, err)
	}
}

func TestParseSince(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "36h": 36 * time.Hour, "90m": 90 * time.Minute, "0": 0} {
		if got, err := parseSince(in); err != nil || got != want {
			t.Errorf("parseSince(%q) = %v, %v", in, got, err)
		}
	}
	// maxSinceDays is the last day count whose duration fits int64 nanoseconds;
	// one more used to wrap to a negative window instead of being refused.
	if got, err := parseSince("106751d"); err != nil || got != 106751*24*time.Hour || got <= 0 {
		t.Errorf("parseSince(106751d) = %v, %v", got, err)
	}
	for _, bad := range []string{"", "d", "-1d", "7w", "106752d", "9223372036854775807d"} {
		if _, err := parseSince(bad); err == nil {
			t.Errorf("parseSince(%q) accepted", bad)
		}
	}
}

func writeRecord(t *testing.T, f *cloudFixture, id string, r *runstore.Record) {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	if err := runstore.Open(b, appSlug, id).WriteRecord(ctx, r); err != nil {
		t.Fatal(err)
	}
}

func lsJSON(t *testing.T, args ...string) (lsOut, string) {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"runs", "ls", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("ls: %v (%s)", err, errOut)
	}
	var got lsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return got, errOut
}

// After a double launch, the record's execution (the owner) decides, not
// launch.json's duplicate that exited.
func TestLsFollowsTheRecordsExecution(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	id := time.Now().UTC().Format("20060102") + "-000001-aaaa"
	dup := seedRun(t, f, id, "", "someone@example.com", true)
	owner := startRunExecution(f, testutil.JobNamed(appSlug, "web"), appSlug, id)
	f.run.SetState(dup, backend.StateSucceeded)
	f.run.SetState(owner, backend.StateRunning)
	writeRecord(t, f, id, &runstore.Record{Version: 1, RunID: id, Status: runstore.StatusRunning, Stage: "implement", Execution: owner})
	got, _ := lsJSON(t)
	if len(got.Runs) != 1 || got.Runs[0].Status != "running" || !backend.SameExecution(got.Runs[0].Execution, owner) {
		t.Fatalf("ls = %+v", got.Runs)
	}
	// The owner ending without a final record is infra_error, never success.
	f.run.SetState(owner, backend.StateSucceeded)
	got, _ = lsJSON(t)
	if got.Runs[0].Status != "infra_error" || !strings.Contains(got.Runs[0].Reason, runview.ReasonNoFinalRecord) {
		t.Fatalf("ls = %+v", got.Runs)
	}
}

// An execution name that can't be parsed is a warning and a per-row error,
// not a failure of the listing: one bad run must not hide the others.
func TestLsUnparseableExecutionWarns(t *testing.T) {
	f := newCloudFixture(t)
	id := time.Now().UTC().Format("20060102") + "-000001-aaaa"
	seedRun(t, f, id, "", "someone@example.com", false)
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	_ = runstore.Open(b, appSlug, id).WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, Execution: "not-a-name"})
	b.Close()
	got, errOut := lsJSON(t)
	if len(got.Runs) != 1 || got.Runs[0].Status != runview.StatusError || strings.Count(errOut, "not a Cloud Run execution name") != 1 {
		t.Fatalf("ls = %+v, stderr %q", got.Runs, errOut)
	}
}

// loadRows for one run (diagnose) asks the backend for its execution alone.
func TestLoadRowsOneRun(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	id := "20200101-000000-dddd" // far outside any --since
	e := seedRun(t, f, id, "", "someone@example.com", true)
	f.run.SetState(e, backend.StateRunning)
	env, err := openCloud(context.Background(), cloudOptions{stderr: discard})
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()
	rows, err := loadRows(context.Background(), env, lsFilter{runRef: appSlug + "/" + id}, time.Now())
	if err != nil || len(rows) != 1 || rows[0].Status != "running" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

// --watch redraws until every row has settled.
func TestLsWatchStopsWhenSettled(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	today := time.Now().UTC().Format("20060102")
	e := seedRun(t, f, today+"-000001-aaaa", "", "someone@example.com", true)
	seedRun(t, f, today+"-000002-bbbb", "", "someone@example.com", false) // unlaunched: settled
	f.run.SetState(e, backend.StateRunning)
	out, err := executeWatch(t, 1, func() { f.run.SetState(e, backend.StateFailed) })
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	var docs []lsOut
	for dec.More() {
		var d lsOut
		if err := dec.Decode(&d); err != nil {
			t.Fatal(err)
		}
		docs = append(docs, d)
	}
	last := docs[len(docs)-1]
	if len(docs) < 2 || last.Runs[1].Status != "infra_error" || !last.Runs[1].Settled {
		t.Fatalf("%d docs, last %+v", len(docs), last.Runs)
	}
}

// afterWrites calls fn once, synchronously, after the nth write to w. A
// watch test uses it to change the world between two redraws: a wall-clock
// sleep races the first listing, whose duration varies with machine load.
type afterWrites struct {
	buf bytes.Buffer
	n   int
	fn  func()
}

func (w *afterWrites) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if w.n--; w.n == 0 {
		w.fn()
	}
	return n, err
}

// executeWatch runs "ls --watch --json" and calls fn right after its nth
// redraw is written, so exactly n redraws see the state before fn.
func executeWatch(t *testing.T, n int, fn func()) (string, error) {
	t.Helper()
	allowShortWatchInterval(t)
	cmd := NewRootCmd()
	out := &afterWrites{n: n, fn: fn}
	cmd.SetOut(out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"runs", "ls", "--watch", "--json", "--interval", "10ms"})
	err := cmd.Execute()
	return out.buf.String(), err
}

// --watch reads the image status once per invocation, not on every redraw.
func TestLsWatchReadsImageStatusOnce(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	e := seedRun(t, f, today+"-000001-aaaa", "", "someone@example.com", true)
	f.run.SetState(e, backend.StateRunning)
	var reads atomic.Int32
	prev := readImageStatus
	readImageStatus = func(ctx context.Context, b *blobx.Bucket, slug, workflow string, now time.Time) (imagecheck.Status, error) {
		reads.Add(1)
		return prev(ctx, b, slug, workflow, now)
	}
	t.Cleanup(func() { readImageStatus = prev })
	out, err := executeWatch(t, 3, func() { f.run.SetState(e, backend.StateFailed) })
	if err != nil {
		t.Fatal(err)
	}
	docs := 0
	for dec := json.NewDecoder(strings.NewReader(out)); dec.More(); docs++ {
		var d lsOut
		if err := dec.Decode(&d); err != nil {
			t.Fatal(err)
		}
	}
	if docs < 3 || reads.Load() != 1 {
		t.Fatalf("%d redraws read the image status %d times, want once", docs, reads.Load())
	}
}

func TestLsFlagErrors(t *testing.T) {
	newCloudFixture(t)
	for _, args := range [][]string{{"runs", "ls", "--since", "7w"}, {"runs", "ls", "--all", "--repo", "acme/app"}} {
		if _, _, err := execute(t, args...); ExitCode(err) != ExitUserError {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// priceOverride prices us-east5, the fixture's region, far above list.
const priceOverride = "compute_prices:\n  us-east5: { vcpu_second_usd: 0.001, gib_second_usd: 0.0005 }\n"

// seedFinishedRun seeds a launched run whose execution ran for a fixed,
// nonzero time, so two estimates of it differ only by price.
func seedFinishedRun(t *testing.T, f *cloudFixture, id string) {
	t.Helper()
	e := seedRun(t, f, id, "", "someone@example.com", true)
	f.run.SetState(e, backend.StateRunning)
	time.Sleep(2 * time.Millisecond)
	f.run.SetState(e, backend.StateSucceeded)
}

// wantOverrideRatio checks that an estimate at the override price is the
// list-price estimate scaled by the ratio of the two per-second rates of
// the fixture job (4 vCPU, 8 GiB).
func wantOverrideRatio(t *testing.T, list, override float64) {
	t.Helper()
	lp := gcp.ListPrices("us-east5")
	want := (4*0.001 + 8*0.0005) / (4*lp.VCPUSecondUSD + 8*lp.GiBSecondUSD)
	if list <= 0 || math.Abs(override/list-want) > 1e-6*want {
		t.Fatalf("compute: list %g, override %g (ratio %g), want ratio %g", list, override, override/list, want)
	}
}

// TestLsHelpSaysWhatAnEndedExecutionWithNoRecordReadsAs pins the one sentence a
// reader checks a dead run against. The first half is the old rule and stays
// true: a run whose result.json never landed is an infra_error. The second half
// is the one this page was missing -- a run that recorded nothing at all, whose
// execution the backend reports ended or which the backend holds none of past
// the claim TTL, is not an infra_error but a failure the derivation settles
// (internal/runview's endedBeforeStarted), and runs ls prints it as `failed`,
// `ended before it started`. The page is generated from the command's own Long
// string, so the two are one sentence in two files and neither may drift.
func TestLsHelpSaysWhatAnEndedExecutionWithNoRecordReadsAs(t *testing.T) {
	sentence := "A run shows as succeeded only when its result.json says so; an execution that\n" +
		"ended without finalizing is an infra_error. A run that recorded nothing at all\n" +
		"and whose execution the backend reports ended, or that has none once its launch\n" +
		"is past the claim TTL, died on its way up: it is failed,\n" +
		"`ended before it started`."
	long := newLsCmd().Long
	if !strings.Contains(long, sentence) {
		t.Fatalf("runs ls's Long description does not say what a run that recorded nothing reads as:\n%s", long)
	}
	if ref := readDoc(t, cliRefPath); !strings.Contains(ref, sentence) {
		t.Errorf("%s does not carry runs ls's own sentence about a run that recorded nothing; regenerate it with `go run ./ee/clidoc`", cliRefPath)
	}
	// The word the sentence promises is the one the derivation names, so a
	// rename on either side fails here rather than leaving a page that promises
	// a value the CLI does not print.
	if want := "`" + runview.ReasonEndedBeforeStarted + "`"; !strings.Contains(long, want) {
		t.Errorf("runs ls's help does not name the reason %s, which is the value the row carries", want)
	}
}

func TestLsUsesPriceOverride(t *testing.T) {
	f := newCloudFixture(t)
	seedFinishedRun(t, f, time.Now().UTC().Format("20060102")+"-000001-aaaa")
	compute := func() float64 {
		out, _, err := execute(t, "runs", "ls", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var got lsOut
		if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Runs) != 1 {
			t.Fatalf("ls = %s, %v", out, err)
		}
		return got.Runs[0].Cost.ComputeUSD
	}
	list := compute()
	f.appendConfig(t, priceOverride)
	wantOverrideRatio(t, list, compute())
}

// putBuildObject writes an object of the runs bucket, such as a workflow's
// image.json or check.json.
func putBuildObject(t *testing.T, f *cloudFixture, key string, data []byte) {
	t.Helper()
	path := filepath.Join(strings.TrimPrefix(f.bucket, "file://"), key)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func putImageRecord(t *testing.T, f *cloudFixture, builtAt time.Time) {
	t.Helper()
	data, _ := json.Marshal(imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: "web", BuiltAt: builtAt, SourceCommit: "abc123"})
	putBuildObject(t, f, imagecheck.RecordKey(appSlug, "web"), data)
}

func putCheckState(t *testing.T, f *cloudFixture, cs imagecheck.CheckState) {
	t.Helper()
	cs.Version = 1
	data, err := cs.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	putBuildObject(t, f, imagecheck.CheckKey(appSlug, "web"), data)
}

func TestLsImageAgeJSON(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	started := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	builtAt := started.Add(-30 * time.Hour)
	withImage, plain, skewed := today+"-090000-aaaa", today+"-091000-bbbb", today+"-092000-cccc"
	for _, id := range []string{withImage, plain, skewed} {
		seedRun(t, f, id, "", "someone@example.com", false)
	}
	writeRecord(t, f, withImage, &runstore.Record{Version: 1, RunID: withImage, Status: runstore.StatusSucceeded, Stage: "writeback",
		StartedAt: started, Image: &runstore.ImageInfo{BuiltAt: &builtAt, BakedCommit: "abc123"}})
	writeRecord(t, f, plain, &runstore.Record{Version: 1, RunID: plain, Status: runstore.StatusSucceeded, Stage: "writeback",
		StartedAt: started, Image: &runstore.ImageInfo{BakedCommit: "abc123"}})
	future := started.Add(time.Hour)
	writeRecord(t, f, skewed, &runstore.Record{Version: 1, RunID: skewed, Status: runstore.StatusSucceeded, Stage: "writeback",
		StartedAt: started, Image: &runstore.ImageInfo{BuiltAt: &future, BakedCommit: "abc123"}})

	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Runs []map[string]json.RawMessage `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	ages := map[string]string{}
	for _, r := range raw.Runs {
		var id string
		_ = json.Unmarshal(r["run_id"], &id)
		ages[id] = string(r["image_age_s"])
	}
	if ages[withImage] != "108000" || ages[plain] != "" || ages[skewed] != "" {
		t.Fatalf("image_age_s by run = %v", ages)
	}
	// The human table is unchanged.
	human, _, err := execute(t, "runs", "ls")
	if err != nil || strings.Contains(human, "image") {
		t.Fatalf("human ls = %s, %v", human, err)
	}
}

func TestLsWarnsRebuildFailed(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	built := now.Add(-96 * time.Hour)
	failedAt := now.Add(-20 * time.Hour)
	failed := imagecheck.CheckState{CheckedAt: now.Add(-time.Hour), Decision: imagecheck.RebuildFailedLast, Reasons: []string{imagecheck.ReasonBase},
		BuildID: "b0008", LastBuildStatus: "FAILURE", LastBuildAt: &failedAt}
	putImageRecord(t, f, built)
	putCheckState(t, f, failed)

	want := "warning: acme/app web: the image rebuild of " + isoDay(failedAt) + " failed (FAILURE); runs still use the image built " + isoDay(built) + ". See fugaro image status.\n"
	out, _, err := execute(t, "runs", "ls")
	if err != nil || !strings.HasPrefix(out, want) {
		t.Fatalf("ls = %q, %v\nwant a first line %q", out, err, want)
	}
	if !strings.Contains(out, "RUN") || strings.Index(out, "RUN") < len(want) {
		t.Fatalf("the warning does not come before the table: %q", out)
	}
	got, _ := lsJSON(t)
	if len(got.Warnings) != 1 || got.Warnings[0]+"\n" != want {
		t.Fatalf("warnings = %q", got.Warnings)
	}
	if out, _, _ := execute(t, "runs", "ls", "--json"); strings.Contains(out, "\nwarning:") || !strings.Contains(out, `"warnings": [`) {
		t.Fatalf("json output has a human warning line, or no array: %s", out)
	}

	// The check itself failing is a warning, whatever the last build did.
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: now.Add(-time.Hour), Decision: imagecheck.CheckFailed, Error: "reading the base branch: boom"})
	got, _ = lsJSON(t)
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "acme/app web: the daily image check failed") || !strings.Contains(got.Warnings[0], "boom") {
		t.Fatalf("check-failed warnings = %q", got.Warnings)
	}

	// After a manual fix the record is newer than the failed build, and the
	// stale check.json keeps saying FAILURE until the next check: no warning.
	putImageRecord(t, f, failedAt.Add(time.Hour))
	putCheckState(t, f, failed)
	got, _ = lsJSON(t)
	if len(got.Warnings) != 0 {
		t.Fatalf("a superseded failure warned: %q", got.Warnings)
	}
	// A healthy check warns about nothing, and the array is still there.
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: now.Add(-time.Hour), Decision: imagecheck.Skip})
	out, _, _ = execute(t, "runs", "ls", "--json")
	if !strings.Contains(out, `"warnings": []`) {
		t.Fatalf("json = %s", out)
	}
	if human, _, _ := execute(t, "runs", "ls"); strings.Contains(human, "warning:") {
		t.Fatalf("human ls warned: %s", human)
	}
}

// addCheckJob installs the repository's check job, checking workflows, as
// fugaro update --repo does: ls reads which workflows it checks when there is
// no checkout to read fugaro.yaml from.
func (f *cloudFixture) addCheckJob(t *testing.T, workflows ...string) {
	t.Helper()
	spec, err := json.Marshal(infra.CheckJobSpec{Repo: "acme/app", Provider: "github", Workflows: workflows})
	if err != nil {
		t.Fatal(err)
	}
	job := gcp.CheckJobName(appSlug)
	f.run.SetJob(job, map[string]string{"fugaro": "managed"}, "base:1")
	f.run.SetJobEnv(job, map[string]string{infra.CheckSpecEnv: string(spec)})
}

// TestLsCheckOffWithoutCheckout: without a checkout, ls takes the
// workflows on the daily check from the installed check job, so a
// workflow whose check is off, or a repository with no check job, gets no
// "hasn't run" warning from an old check.json.
func TestLsCheckOffWithoutCheckout(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	putImageRecord(t, f, now.Add(-100*time.Hour))
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: now.Add(-72 * time.Hour), Decision: imagecheck.Skip})
	if got, _ := lsJSON(t); len(got.Warnings) != 0 {
		t.Fatalf("no check job, yet warnings = %q", got.Warnings)
	}
	f.addCheckJob(t, "other")
	if got, _ := lsJSON(t); len(got.Warnings) != 0 {
		t.Fatalf("web is not checked, yet warnings = %q", got.Warnings)
	}
	f.addCheckJob(t, "other", "web")
	if got, _ := lsJSON(t); len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "hasn't run since") {
		t.Fatalf("web is checked: warnings = %q", got.Warnings)
	}
}

func TestLsWarnsCheckStale(t *testing.T) {
	f := newCloudFixture(t)
	f.addCheckJob(t, "web")
	now := time.Now().UTC().Truncate(time.Second)
	checkedAt := now.Add(-72 * time.Hour)
	putImageRecord(t, f, now.Add(-100*time.Hour))
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: checkedAt, Decision: imagecheck.Skip})
	got, _ := lsJSON(t)
	want := "warning: acme/app web: the daily image check hasn't run since " + checkedAt.Format("2006-01-02") + "."
	if len(got.Warnings) != 1 || got.Warnings[0] != want {
		t.Fatalf("warnings = %q, want %q", got.Warnings, want)
	}

	// Inside 48 hours it is on time.
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: now.Add(-47 * time.Hour), Decision: imagecheck.Skip})
	if got, _ = lsJSON(t); len(got.Warnings) != 0 {
		t.Fatalf("a check 47h old warned: %q", got.Warnings)
	}

	// No check.json: silent while the image is younger than 48 hours (the
	// schedule may be paused), a warning once it is older.
	if err := os.Remove(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), imagecheck.CheckKey(appSlug, "web"))); err != nil {
		t.Fatal(err)
	}
	putImageRecord(t, f, now.Add(-47*time.Hour))
	if got, _ = lsJSON(t); len(got.Warnings) != 0 {
		t.Fatalf("a young image without a check warned: %q", got.Warnings)
	}
	built := now.Add(-60 * time.Hour)
	putImageRecord(t, f, built)
	got, _ = lsJSON(t)
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "acme/app web: the daily image check has never run") || !strings.Contains(got.Warnings[0], built.Format("2006-01-02")) {
		t.Fatalf("warnings = %q", got.Warnings)
	}

	// Neither object: nothing to say (no image yet, or nothing built).
	if err := os.Remove(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), imagecheck.RecordKey(appSlug, "web"))); err != nil {
		t.Fatal(err)
	}
	if got, _ = lsJSON(t); len(got.Warnings) != 0 {
		t.Fatalf("no objects warned: %q", got.Warnings)
	}
}

func TestLsWarnsInOtherCases(t *testing.T) {
	f := newCloudFixture(t)
	f.addCheckJob(t, "web")
	now := time.Now().UTC().Truncate(time.Second)
	built := now.Add(-96 * time.Hour)
	failedAt := now.Add(-20 * time.Hour)
	warnings := func() []string {
		t.Helper()
		got, _ := lsJSON(t)
		return got.Warnings
	}
	one := func(ws []string, wants ...string) {
		t.Helper()
		if len(ws) != 1 {
			t.Fatalf("warnings = %q", ws)
		}
		for _, w := range wants {
			if !strings.Contains(ws[0], w) {
				t.Fatalf("warning %q lacks %q", ws[0], w)
			}
		}
	}

	// A failure newer than the record warns even when the decision is skip
	// (a rebuild is not due, but runs still use the older image).
	putImageRecord(t, f, built)
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: now.Add(-time.Hour), Decision: imagecheck.Skip,
		BuildID: "b1", LastBuildStatus: "FAILURE", LastBuildAt: &failedAt})
	one(warnings(), "the image rebuild of "+isoDay(failedAt)+" failed (FAILURE)", "built "+isoDay(built))

	// No record at all.
	if err := os.Remove(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), imagecheck.RecordKey(appSlug, "web"))); err != nil {
		t.Fatal(err)
	}
	one(warnings(), "failed (FAILURE); the image has no record yet")
	putImageRecord(t, f, built)

	// The last build of these inputs ended without fixing the image.
	putCheckState(t, f, imagecheck.CheckState{CheckedAt: now.Add(-time.Hour), Decision: imagecheck.RebuildFailedLast,
		Reasons: []string{imagecheck.ReasonLastBuildIneffective}, BuildID: "b2", LastBuildStatus: "SUCCESS", LastBuildAt: &failedAt})
	one(warnings(), "the image rebuild of "+isoDay(failedAt)+" ended (SUCCESS) without fixing the image")

	// A stale check on a workflow that is not on the daily check is fine.
	stale := imagecheck.CheckState{CheckedAt: now.Add(-72 * time.Hour), Decision: imagecheck.Skip}
	putCheckState(t, f, stale)
	one(warnings(), "hasn't run since")
	dir := t.TempDir()
	testutil.IsolateGit(t)
	testutil.Git(t, dir, "init", "--quiet", "-b", "main", dir)
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web:\n" +
		"    commands: { build: make, test: make test }\n    rebuild: { check: \"off\" }\n"})
	t.Chdir(dir)
	if ws := warnings(); len(ws) != 0 {
		t.Fatalf("check: off warned: %q", ws)
	}
}

// An object of the runs bucket that can't be read is a warning of its own,
// and a missing check.json is then no proof that the check never ran.
func TestLsWarnsUnreadableStatus(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	putImageRecord(t, f, now.Add(-100*time.Hour))
	for name, data := range map[string][]byte{
		"unparsable": []byte("{not json"),
		"oversized":  make([]byte, blobx.MaxReadBytes+1),
	} {
		putBuildObject(t, f, imagecheck.CheckKey(appSlug, "web"), data)
		got, _ := lsJSON(t)
		if len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], "warning: acme/app web: ") || strings.Contains(got.Warnings[0], "never run") {
			t.Fatalf("%s check.json: warnings = %q", name, got.Warnings)
		}
		if name == "unparsable" && !strings.Contains(got.Warnings[0], imagecheck.CheckKey(appSlug, "web")) {
			t.Fatalf("the warning doesn't name the object: %q", got.Warnings)
		}
		human, _, _ := execute(t, "runs", "ls")
		if !strings.HasPrefix(human, got.Warnings[0]+"\n") {
			t.Fatalf("%s: human ls = %q", name, human)
		}
	}
}

// runIDAt is a run ID of the day daysAgo days ago, at hhmmss, with suffix
// hex: recentRunID (runid_test.go) in whole days. Like it, it reads lsNow,
// the clock the listings are windowed by, so a test that pins that clock mints
// and lists against the same time. The follow-up commands (run --pr, run
// --retry) read the wall clock instead: mint their runs with wallRunIDAt
// (runid_test.go).
func runIDAt(daysAgo int, hhmmss, hex string) string {
	return mintRunIDAt(lsNow, daysAgo, hhmmss, hex)
}

// seedSpec stores spec as its run's task.json and, when launched, starts
// an execution for it and records the launch; it returns the execution.
func seedSpec(t *testing.T, f *cloudFixture, spec *task.Spec, launched bool) string {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, spec.RunID)
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if !launched {
		return ""
	}
	exec := startRunExecution(f, testutil.JobNamed(appSlug, "web"), appSlug, spec.RunID)
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: spec.RunID, Execution: exec, LaunchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return exec
}

// firstRunSpec is a first run's task; followUpSpec continues root's PR pr.
func firstRunSpec(id string) *task.Spec {
	return &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", RequestedBy: "someone@example.com"}
}

func followUpSpec(id, root, previous string, pr int) *task.Spec {
	return &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web",
		Branch: "fugaro/" + root, PR: pr, PreviousRun: previous, RequestedBy: "someone@example.com"}
}

// prRecord is a finished record of run id on PR pr, which pushed.
func prRecord(id, exec string, pr int, cost float64) *runstore.Record {
	c := runstore.NewCost(cost, 0.5, runstore.BasisAPIList)
	return &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web", Execution: exec,
		Status: runstore.StatusFailed, Stage: "writeback", Outcome: runstore.OutcomeDraft,
		Branch: "fugaro/" + id, PushedHead: "1111111111111111111111111111111111111111", CostUSD: cost, Cost: &c,
		PR: &runstore.PRRef{Number: pr, URL: "https://github.com/acme/app/pull/" + strconv.Itoa(pr)}}
}

// prFixture seeds runs on PR 7 and PR 8 of acme/app:
//   - root, 30 days ago: the first run, which opened PR 7;
//   - fu1, today: a follow-up of PR 7, finished;
//   - fu2, today: a follow-up of PR 7 whose result.json is corrupt;
//   - other, today: a first run that opened PR 8;
//   - plain, today: a first run that never launched.
type prRuns struct{ root, fu1, fu2, other, plain string }

func seedPRRuns(t *testing.T, f *cloudFixture) prRuns {
	t.Helper()
	r := prRuns{root: runIDAt(30, "090000", "aaaa"), fu1: runIDAt(0, "000100", "bbbb"), fu2: runIDAt(0, "000200", "cccc"),
		other: runIDAt(0, "000300", "dddd"), plain: runIDAt(0, "000400", "eeee")}
	// Finished runs with no execution to join: their cost is the record's.
	seedSpec(t, f, firstRunSpec(r.root), false)
	writeRecord(t, f, r.root, prRecord(r.root, "", 7, 2))
	seedSpec(t, f, followUpSpec(r.fu1, r.root, r.root, 7), false)
	fu := prRecord(r.fu1, "", 7, 1)
	fu.Branch, fu.FollowUp = "fugaro/"+r.root, &runstore.FollowUp{PR: 7, PreviousRun: r.root}
	writeRecord(t, f, r.fu1, fu)
	seedSpec(t, f, followUpSpec(r.fu2, r.root, r.fu1, 7), false)
	putBuildObject(t, f, "runs/"+appSlug+"/"+r.fu2+"/result.json", []byte("{not json"))
	seedSpec(t, f, firstRunSpec(r.other), false)
	writeRecord(t, f, r.other, prRecord(r.other, "", 8, 5))
	seedSpec(t, f, firstRunSpec(r.plain), false)
	return r
}

func runIDs(rows []runview.Row) []string {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.RunID)
	}
	return ids
}

func TestLsPRFilter(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRRuns(t, f)
	got, errOut := lsJSON(t, "--pr", "7")
	// Newest first; the root is 30 days old, inside --pr's 90-day default;
	// the corrupt run is kept, since its task says it is on PR 7.
	if want := []string{r.fu2, r.fu1, r.root}; strings.Join(runIDs(got.Runs), ",") != strings.Join(want, ",") {
		t.Fatalf("ls --pr 7 = %v, want %v (stderr %q)", runIDs(got.Runs), want, errOut)
	}
	if got.Runs[0].Status != runview.StatusError || got.Runs[0].TaskPR != 7 || !got.Runs[1].FollowUp || got.Runs[1].PreviousRun != r.root ||
		got.Runs[2].RecordPR != 7 || got.Runs[2].FollowUp || !got.Runs[2].Pushed {
		t.Fatalf("rows = %+v", got.Runs)
	}
	if got, _ := lsJSON(t, "--pr", "8", "--repo", "acme/app"); strings.Join(runIDs(got.Runs), ",") != r.other {
		t.Fatalf("ls --pr 8 = %v", runIDs(got.Runs))
	}
	// An explicit --since still bounds it.
	if got, _ := lsJSON(t, "--pr", "7", "--since", "7d"); len(got.Runs) != 2 {
		t.Fatalf("ls --pr 7 --since 7d = %v", runIDs(got.Runs))
	}
	if got, _ := lsJSON(t, "--pr", "9"); len(got.Runs) != 0 || got.Totals.Runs != 0 {
		t.Fatalf("ls --pr 9 = %+v", got)
	}
	// Without --pr the default window is still 7 days.
	if got, _ := lsJSON(t); len(got.Runs) != 4 {
		t.Fatalf("ls = %v", runIDs(got.Runs))
	}
}

// A listing that covers the window asks the platform for no execution one by
// one: a run it lacks has no execution, and a read of it was one request per
// run of the window against a quota the launches share. Executions older than
// the window stand for the runs Cloud Run has already deleted the execution of.
//
// Mutation caught: following every run the listing lacks with a read of its
// own, which is what a long history pays for in thousands of requests.
func TestLsAsksForNoExecutionTheListingLacks(t *testing.T) {
	f := newCloudFixture(t)
	old := time.Now().Add(-200 * 24 * time.Hour)
	on := runIDAt(0, "000100", "aaaa")
	e := seedSpec(t, f, firstRunSpec(on), true)
	writeRecord(t, f, on, prRecord(on, e, 7, 1))
	f.run.SetCreated(e, old)
	for i, hex := range []string{"bbbb", "cccc", "dddd"} {
		id := runIDAt(0, "00020"+strconv.Itoa(i), hex)
		e := seedSpec(t, f, firstRunSpec(id), true)
		writeRecord(t, f, id, prRecord(id, e, 8, 1))
		f.run.SetCreated(e, old)
	}
	gets := func() int {
		n := 0
		for _, r := range f.run.Requests() {
			if r.Method == "GET" && strings.Contains(r.Path, "/executions/") {
				n++
			}
		}
		return n
	}
	got, _ := lsJSON(t, "--pr", "7")
	if len(got.Runs) != 1 || got.Runs[0].RunID != on {
		t.Fatalf("ls --pr 7 = %v", runIDs(got.Runs))
	}
	if n := gets(); n != 0 {
		t.Fatalf("ls --pr 7 asked for %d executions one by one, want 0 (the listing is the whole window)", n)
	}
	if got, _ := lsJSON(t); len(got.Runs) != 4 || gets() != 0 {
		t.Fatalf("ls = %d runs, %d execution calls, want 4 runs and none", len(got.Runs), gets())
	}
}

// ls --pr reads no object of a run it cannot list: a run whose own task names
// another pull request is on that one, and neither its launch.json nor its
// result.json can place it on the pull request being listed, so the listing
// reads its task and leaves the rest. What that saved is what the second half
// of this test shows: the same window, with the run added to the bucket
// between the two listings, is the same document byte for byte.
//
// Mutations caught: reading every run of the window whole and filtering
// afterwards (the run off the pull request has its result.json opened, and its
// run is not in the document either way), and narrowing on anything but the
// task -- a first run's task names no pull request, so its record, which is
// the only thing that names the one it opened, has to be read.
func TestLsPRLeavesRunsOnAnotherPRUnread(t *testing.T) {
	f := newCloudFixture(t)
	root, on, off := runIDAt(0, "000100", "aaaa"), runIDAt(0, "000200", "bbbb"), runIDAt(0, "000300", "cccc")
	seedSpec(t, f, firstRunSpec(root), false)
	writeRecord(t, f, root, prRecord(root, "", 8, 3))
	seedSpec(t, f, followUpSpec(on, root, root, 7), false)
	writeRecord(t, f, on, prRecord(on, "", 7, 1))
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	d := lsLimitInstall(t, f, blobx.Wrap(b))
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	before, _, err := execute(t, "runs", "ls", "--json", "--pr", "7", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	var got lsOut
	if err := json.Unmarshal([]byte(before), &got); err != nil {
		t.Fatalf("%v: %s", err, before)
	}
	if len(got.Runs) != 1 || got.Runs[0].RunID != on {
		t.Fatalf("ls --pr 7 = %v, want the follow-up on it alone: the first run beside it opened PR 8", runIDs(got.Runs))
	}
	// The run off the pull request, seeded and copied into the counting bucket
	// between the two listings, so what the two documents compare is one
	// window with it and without it.
	seedSpec(t, f, followUpSpec(off, root, root, 8), false)
	putBuildObject(t, f, "runs/"+appSlug+"/"+off+"/result.json", []byte("{not json"))
	for _, name := range []string{"task.json", "result.json"} {
		body, err := os.ReadFile(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), "runs", appSlug, off, name))
		if err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		d.objects["runs/"+appSlug+"/"+off+"/"+name] = body
		d.mu.Unlock()
	}
	after, errOut, err := execute(t, "runs", "ls", "--json", "--pr", "7", "--since", "0")
	if err != nil {
		t.Fatalf("%v (stderr: %s)", err, errOut)
	}
	if before != after {
		t.Errorf("ls --pr 7 with a corrupt run on PR 8 in the window is not the listing without it:\n%s\n%s", before, after)
	}
	if strings.Contains(errOut, task.ShortRun(off)) {
		t.Errorf("ls --pr 7 warned about run %s, which is on another pull request (stderr %q)", task.ShortRun(off), errOut)
	}
	read := func(id, name string) bool {
		return slices.Contains(d.keysRead(), "runs/"+appSlug+"/"+id+"/"+name)
	}
	if read(off, "launch.json") || read(off, "result.json") {
		t.Errorf("ls --pr 7 read run %s's pull-request objects, want its task alone: no reading of them places it on PR 7", task.ShortRun(off))
	}
	// The task is what says so, and the two runs whose task does not are read
	// whole: the follow-up on the pull request, and the first run, whose record
	// is the only object that names the pull request it opened.
	if !read(off, "task.json") || !read(on, "result.json") || !read(root, "result.json") {
		t.Errorf("ls --pr 7 read %v, want run %s's task.json and the objects of the runs whose task names no other pull request", d.keysRead(), task.ShortRun(off))
	}
}

func TestLsPRNeedsOneRepo(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "runs", "ls", "--pr", "7", "--all"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "ls --pr needs --repo") {
		t.Fatalf("--pr --all: %v", err)
	}
	for _, bad := range []string{"0", "-3"} {
		if _, _, err := execute(t, "runs", "ls", "--pr", bad); ExitCode(err) != ExitUserError {
			t.Fatalf("--pr %s: %v", bad, err)
		}
	}
	// A config with two repositories needs --repo.
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	two := strings.Replace(string(data), "repos:\n", "repos:\n  acme/webapp: { provider: github, base_branch: main, workflows: [web] }\n", 1)
	if err := os.WriteFile(path, []byte(two), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "runs", "ls", "--pr", "7"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "ls --pr needs --repo") {
		t.Fatalf("two repositories: %v", err)
	}
	seedPRRuns(t, f)
	if got, _ := lsJSON(t, "--pr", "7", "--repo", "acme/app"); len(got.Runs) != 3 {
		t.Fatalf("--repo: %v", runIDs(got.Runs))
	}
	// A config with no repositories (ls would list the whole bucket) needs --repo too.
	none := strings.Replace(string(data), "repos:\n  acme/app: { provider: github, base_branch: main, workflows: [web] }\n", "", 1)
	if none == string(data) {
		t.Fatal("the fixture's repos entry moved")
	}
	if err := os.WriteFile(path, []byte(none), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "runs", "ls", "--pr", "7"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "ls --pr needs --repo") {
		t.Fatalf("no repositories: %v", err)
	}
}

// ls --pr can't tell whether a run whose record is unreadable, and whose
// task names no PR, is on the PR: it leaves the run out but still warns.
func TestLsPRWarnsUndecidableRun(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRRuns(t, f)
	lost := runIDAt(0, "000500", "ffff")
	seedSpec(t, f, firstRunSpec(lost), false)
	putBuildObject(t, f, "runs/"+appSlug+"/"+lost+"/result.json", []byte("{not json"))
	got, errOut := lsJSON(t, "--pr", "7")
	// The warnings name each run by its ending, like every other human line
	// (spec.md §1, D1705).
	if len(got.Runs) != 3 || !strings.Contains(errOut, task.ShortRun(lost)+": result.json is unreadable") || !strings.Contains(errOut, task.ShortRun(r.fu2)+": result.json is unreadable") {
		t.Fatalf("ls --pr 7 = %v, stderr %q", runIDs(got.Runs), errOut)
	}
	// A run whose record says it is on another PR is off this one: no warning for it.
	if got, errOut := lsJSON(t, "--pr", "8"); len(got.Runs) != 1 || strings.Contains(errOut, task.ShortRun(r.fu2)) {
		t.Fatalf("ls --pr 8 = %v, stderr %q", runIDs(got.Runs), errOut)
	}
}

// ls --pr's totals line is the PR's total cost: every run on it, and only those.
func TestLsPRTotals(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRRuns(t, f)
	got, _ := lsJSON(t, "--pr", "7")
	// root $2 + $0.5, fu1 $1 + $0.5, fu2 nothing known; PR 8's $5 is not counted.
	if got.Totals.Runs != 3 || math.Abs(got.Totals.ModelUSD-3) > 1e-9 || math.Abs(got.Totals.ComputeUSD-1) > 1e-9 {
		t.Fatalf("totals = %+v (runs %v; other %s)", got.Totals, runIDs(got.Runs), r.other)
	}
	human, _, err := execute(t, "runs", "ls", "--pr", "7")
	if err != nil || !strings.Contains(human, "3 runs · ≈ $4.00 billed") {
		t.Fatalf("human ls --pr 7 = %s, %v", human, err)
	}
}

// The PR column shows the number, and the URL once it is known.
func TestLsPRColumn(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRRuns(t, f)
	waiting := runIDAt(0, "000500", "ffff") // a follow-up not launched yet: its task knows the PR, no record yet
	seedSpec(t, f, followUpSpec(waiting, r.root, r.fu1, 7), false)
	human, _, err := execute(t, "runs", "ls", "--pr", "7")
	if err != nil {
		t.Fatal(err)
	}
	// The RUN cell is the run's short form (spec.md §1), so a row is looked up
	// by that.
	lines := map[string]string{}
	for _, l := range strings.Split(human, "\n") {
		if fields := strings.Fields(l); len(fields) > 0 {
			lines[fields[0]] = l
		}
	}
	// The BY cell follows the PR column, and none of these runs recorded a
	// launcher (seedSpec's launch.json carries none): a dash.
	if l := lines[task.ShortRun(r.fu1)]; !strings.Contains(l, "#7 https://github.com/acme/app/pull/7 (draft)") || !strings.HasSuffix(strings.TrimSpace(l), "-") {
		t.Fatalf("finished follow-up line = %q\n%s", l, human)
	}
	if l := lines[task.ShortRun(waiting)]; !strings.Contains(l, "#7") || !strings.HasSuffix(strings.TrimSpace(l), "-") {
		t.Fatalf("unlaunched follow-up line = %q\n%s", l, human)
	}
	if l := lines[task.ShortRun(r.plain)]; l != "" {
		t.Fatalf("a run off the PR is listed: %q", l)
	}
}

func TestLsShowsHalted(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	id := runIDAt(0, "090000", "aaaa")
	e := seedRun(t, f, id, "", "someone@example.com", true)
	f.run.SetState(e, backend.StateSucceeded)
	rec := prRecord(id, e, 7, 1)
	rec.Status, rec.Outcome = runstore.StatusHalted, runstore.OutcomeDraft
	rec.Halt = &runstore.Halt{Reason: runstore.HaltTokenCap, Scope: "run", At: time.Now().UTC(), Detail: "run used 110 tokens of 100"}
	rec.Reason = "halted: token_cap: run used 110 tokens of 100"
	writeRecord(t, f, id, rec)
	got, _ := lsJSON(t)
	if len(got.Runs) != 1 || got.Runs[0].Status != "halted" || got.Runs[0].Halt == nil || got.Runs[0].Halt.Reason != runstore.HaltTokenCap || !got.Runs[0].Terminal {
		t.Fatalf("rows = %+v", got.Runs)
	}
	out, _, err := execute(t, "runs", "ls")
	if err != nil || !strings.Contains(out, "halted (token_cap)") {
		t.Fatalf("ls = %s, %v", out, err)
	}
}

// TestRunsLsCarriesTheLegacyClass: the listing's row carries the run's class,
// which is the whole point of putting it on the row — a window holding a
// record written before failure_class shipped and one written after shows a
// class on both, and the reader's own sentence for the first is what makes the
// report about the last seven days possible on the day the field ships (design
// §5).
//
// The new record's reason is deliberately one the reader's table would class
// otherwise: the field is the class, and a reader that read the reason back
// over it would be the second opinion design §4.2 refuses.
func TestRunsLsCarriesTheLegacyClass(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	oldID := runIDAt(0, "090000", "aaaa")
	e1 := seedRun(t, f, oldID, "", "someone@example.com", true)
	f.run.SetState(e1, backend.StateSucceeded)
	// The record a run left before the field existed: the runner's own
	// sentence, and no class on it at all.
	writeRecord(t, f, oldID, &runstore.Record{Version: 1, RunID: oldID, Repo: "acme/app", Status: runstore.StatusFailed,
		Outcome: runstore.OutcomeDraft, Stage: "verify", Reason: "tests failing on the final commit"})
	newID := runIDAt(0, "091000", "bbbb")
	e2 := seedRun(t, f, newID, "", "someone@example.com", true)
	f.run.SetState(e2, backend.StateSucceeded)
	rec := prRecord(newID, e2, 8, 1)
	rec.Stage, rec.Reason = "review", "the mode was raised to pro at finalize, after the last review round"
	rec.FailureClass = failure.NoCommits
	writeRecord(t, f, newID, rec)

	got, _ := lsJSON(t)
	if len(got.Runs) != 2 {
		t.Fatalf("ls = %+v, want the window's two runs", got.Runs)
	}
	byID := map[string]runview.Row{}
	for _, row := range got.Runs {
		byID[row.RunID] = row
	}
	if got := byID[oldID].FailureClass; got != failure.TestsFailed {
		t.Errorf("the row of a record written before the field shipped reads %q, want %q: without the reading the owner's report is empty of causes until the retention window turns over", got, failure.TestsFailed)
	}
	if got := byID[newID].FailureClass; got != failure.NoCommits {
		t.Errorf("the row reads %q, want the record's own %q: the field is the class, and its reason is not read back to work one out (design §4.2)", got, failure.NoCommits)
	}
}

func TestLsShowsDraftInProgress(t *testing.T) {
	f := newCloudFixture(t)
	const run, done, stale = "20260927-100000-abcd", "20260927-100100-bbbb", "20260927-100200-cccc"
	e1 := seedRun(t, f, run, "", "", true)
	f.run.SetState(e1, backend.StateRunning)
	live := staleRecord(run, e1, time.Now().Add(-time.Minute))
	writeRecord(t, f, run, live)
	e2 := seedRun(t, f, done, "", "", true)
	f.run.SetState(e2, backend.StateSucceeded)
	ready := prRecord(done, e2, 8, 1)
	ready.Status, ready.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	writeRecord(t, f, done, ready)
	e3 := seedRun(t, f, stale, "", "", true)
	f.run.SetState(e3, backend.StateFailed)
	writeRecord(t, f, stale, staleRecord(stale, e3, time.Now().Add(-5*time.Hour)))

	human, _, err := execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(human, "\n") {
		switch {
		case strings.Contains(line, run):
			// The BY cell (a dash: seedRun's launch.json records no launcher)
			// follows the PR column.
			if !strings.Contains(line, "https://github.com/acme/app/pull/7 (draft)") || !strings.HasSuffix(strings.TrimSpace(line), "-") {
				t.Errorf("running line: %q", line)
			}
		case strings.Contains(line, done):
			if strings.Contains(line, "(draft") {
				t.Errorf("ready PR marked draft: %q", line)
			}
		case strings.Contains(line, stale):
			if !strings.Contains(line, "(draft, stale)") {
				t.Errorf("stale line: %q", line)
			}
		}
	}
	got, _ := lsJSON(t, "--since", "0")
	for _, r := range got.Runs {
		if r.RunID == stale && !r.StaleDraft {
			t.Errorf("json lacks stale_draft: %+v", r)
		}
		if r.RunID == run && (r.StaleDraft || r.PRStatusAt == nil) {
			t.Errorf("json of the live run: %+v", r)
		}
	}
}

func TestLsRecipeColumn(t *testing.T) {
	var b strings.Builder
	rows := []runview.Row{{Run: "acme-app/20261007-100000-abcd", Status: "succeeded", Recipe: "default"}}
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil || strings.Contains(b.String(), "RECIPE") {
		t.Fatalf("default only:\n%s", b.String())
	}
	b.Reset()
	rows = append(rows, runview.Row{Run: "acme-app/20261007-110000-abcd", Status: "running", Recipe: "claude-solo"})
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil || !strings.Contains(b.String(), "RECIPE") || !strings.Contains(b.String(), "claude-solo") {
		t.Fatalf("with a recipe:\n%s", b.String())
	}
}

func TestLsRecipeColumnDefaultsEmpty(t *testing.T) {
	var b strings.Builder
	rows := []runview.Row{
		{Run: "acme-app/20261007-100000-abcd", Status: "succeeded"},
		{Run: "acme-app/20261007-110000-abcd", Status: "running", Recipe: "claude-solo"},
	}
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	// The two rows share their last four characters, so the listing extends
	// each ending until they tell the rows apart (spec.md §3): the row stamped
	// 100000 — the one without a recipe — is the one ending `00000-abcd`.
	var line string
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(l, "00000-abcd") {
			line = l
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(line), "default") {
		t.Fatalf("line %q in:\n%s", line, b.String())
	}
}

func TestLsAccountColumn(t *testing.T) {
	var b strings.Builder
	rows := []runview.Row{{Run: "acme-app/20261007-100000-abcd", Status: "succeeded"}}
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil || strings.Contains(b.String(), "ACCOUNT") {
		t.Fatalf("no named account:\n%s", b.String())
	}
	b.Reset()
	rows = append(rows, runview.Row{Run: "acme-app/20261007-110000-abcd", Status: "running", OAuthAccount: "acme-personal"})
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil || !strings.Contains(b.String(), "ACCOUNT") || !strings.Contains(b.String(), "acme-personal") {
		t.Fatalf("with a named account:\n%s", b.String())
	}
	// As above: the two rows share their last four characters, so the listing
	// extends the endings until they tell the rows apart.
	var line string
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(l, "00000-abcd") {
			line = l
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(line), "default") {
		t.Fatalf("default row's ACCOUNT cell %q in:\n%s", line, b.String())
	}
}

// TestLsAccountColumnSanitizesHostileNames: an OAuth account name is
// untrusted text read back from a run's own result.json (bucket data, not
// validated by this binary), not something only "default" can hold. A tab
// or newline in it must not add a tabwriter column or a row, an ESC/bidi/
// line-separator rune must not reach the terminal raw, and a 10 KB name
// must not widen the table to match.
func TestLsAccountColumnSanitizesHostileNames(t *testing.T) {
	fields := func(line string) []string {
		return regexp.MustCompile(`  +`).Split(strings.TrimRight(line, " "), -1)
	}
	huge := strings.Repeat("x", 10_000)
	hostile := []string{
		"a\tb", "a\nb", "a\rb", "esc\x1b[2Jc",
		"bidi" + string(rune(0x202e)) + "evil",
		"line" + string(rune(0x2028)) + "sep",
		"para" + string(rune(0x2029)) + "graph",
		huge,
	}
	for _, name := range hostile {
		var b strings.Builder
		rows := []runview.Row{{Run: "acme-app/20261007-100000-abcd", Status: "succeeded", Stage: "implement",
			PR: 7, PRURL: "https://example.com/pr/7", OAuthAccount: name}}
		if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("name %q: %d lines, want 3 (header, row, totals):\n%q", name, len(lines), out)
		}
		hdr, row := fields(lines[0]), fields(lines[1])
		if len(row) != len(hdr) {
			t.Fatalf("name %q: row has %d fields, header has %d (a tab or newline widened/split the table):\n%q", name, len(row), len(hdr), out)
		}
		if n := utf8.RuneCountInString(out); n > 600 {
			t.Fatalf("name %q: output is %d runes, not bounded:\n%.80q...", name, n, out)
		}
		for _, r := range out {
			if r == '\x1b' || (r >= 0x202a && r <= 0x202e) || r == 0x2028 || r == 0x2029 {
				t.Fatalf("name %q: hostile rune %U survived in:\n%q", name, r, out)
			}
		}
	}
}

// TestLsRecipeColumnSanitizesHostileNames: a recipe name is the same kind
// of untrusted, result.json/task.json-sourced text as an OAuth account
// name (TestLsAccountColumnSanitizesHostileNames), and shares its column
// in the same table, so it must be held to the same bar.
func TestLsRecipeColumnSanitizesHostileNames(t *testing.T) {
	fields := func(line string) []string {
		return regexp.MustCompile(`  +`).Split(strings.TrimRight(line, " "), -1)
	}
	huge := strings.Repeat("x", 10_000)
	hostile := []string{
		"a\tb", "a\nb", "a\rb", "esc\x1b[2Jc",
		"bidi" + string(rune(0x202e)) + "evil",
		"line" + string(rune(0x2028)) + "sep",
		"para" + string(rune(0x2029)) + "graph",
		huge,
	}
	for _, name := range hostile {
		var b strings.Builder
		rows := []runview.Row{{Run: "acme-app/20261007-100000-abcd", Status: "succeeded", Stage: "implement",
			PR: 7, PRURL: "https://example.com/pr/7", Recipe: name}}
		if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("name %q: %d lines, want 3 (header, row, totals):\n%q", name, len(lines), out)
		}
		hdr, row := fields(lines[0]), fields(lines[1])
		if len(row) != len(hdr) {
			t.Fatalf("name %q: row has %d fields, header has %d (a tab or newline widened/split the table):\n%q", name, len(row), len(hdr), out)
		}
		if n := utf8.RuneCountInString(out); n > 600 {
			t.Fatalf("name %q: output is %d runes, not bounded:\n%.80q...", name, n, out)
		}
		for _, r := range out {
			if r == '\x1b' || (r >= 0x202a && r <= 0x202e) || r == 0x2028 || r == 0x2029 {
				t.Fatalf("name %q: hostile rune %U survived in:\n%q", name, r, out)
			}
		}
	}
}

func TestLsJSONOAuthAccountOmitempty(t *testing.T) {
	var b strings.Builder
	rows := []runview.Row{
		{Run: "acme-app/20261007-100000-abcd", Status: "succeeded"},
		{Run: "acme-app/20261007-110000-abcd", Status: "running", OAuthAccount: "acme-personal"},
	}
	if err := printRows(&b, "aurora", rows, nil, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(b.String()), &doc); err != nil || len(doc.Runs) != 2 {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if _, ok := doc.Runs[0]["oauth_account"]; ok {
		t.Fatalf("unset oauth_account present: %v", doc.Runs[0])
	}
	if doc.Runs[1]["oauth_account"] != "acme-personal" {
		t.Fatalf("oauth_account = %v", doc.Runs[1])
	}
}

func TestLsJSONRecipeOmitempty(t *testing.T) {
	var b strings.Builder
	rows := []runview.Row{
		{Run: "acme-app/20261007-100000-abcd", Status: "succeeded"},
		{Run: "acme-app/20261007-110000-abcd", Status: "running", Recipe: "claude-solo"},
	}
	if err := printRows(&b, "aurora", rows, nil, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(b.String()), &doc); err != nil || len(doc.Runs) != 2 {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if _, ok := doc.Runs[0]["recipe"]; ok {
		t.Fatalf("unset recipe present: %v", doc.Runs[0])
	}
	if doc.Runs[1]["recipe"] != "claude-solo" {
		t.Fatalf("recipe = %v", doc.Runs[1])
	}
}

func TestRunsLsIsTheOldLs(t *testing.T) {
	f := newCloudFixture(t)
	// ls hides runs older than its window, so the ID's date must follow the clock.
	id := time.Now().UTC().Format("20060102") + "-100000-abcd"
	seedRun(t, f, id, "", "someone@example.com", true)
	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil || !strings.Contains(out, id) {
		t.Fatalf("runs ls = %s, %v", out, err)
	}
}

// TestRunsLsJSONKeepsFullID: the machine document is what the console, the
// paging cursor and --after read, and no short-ID rule touches it: run is
// still `<slug>/<run-id>` and run_id the full ID (D1705, F8). It passes with
// the text listing either way, which is what it is for.
func TestRunsLsJSONKeepsFullID(t *testing.T) {
	f := newCloudFixture(t)
	older, newer := "20261107-010101-3bb2", "20261108-115248-3bb2"
	seedRun(t, f, older, "", "someone@example.com", false)
	seedRun(t, f, newer, "", "someone@example.com", false)

	got, _ := lsJSON(t, "--since", "0")
	if len(got.Runs) != 2 {
		t.Fatalf("runs = %v, want both", runIDs(got.Runs))
	}
	for _, r := range got.Runs {
		if r.RunID != older && r.RunID != newer {
			t.Errorf("run_id = %q, want a full ID", r.RunID)
		}
		if want := appSlug + "/" + r.RunID; r.Run != want {
			t.Errorf("run = %q, want %q: --json carries the full ID whatever the text listing shows", r.Run, want)
		}
	}
}

// TestRunsLsRUNCellResolves: the RUN cell the text listing prints is a name the
// CLI resolves to that run, so taking it out of a listing and into a command
// works -- the working skill tells an agent to run `fugaro logs RUN` with it,
// and the waiting block under the table names runs the same way. A run is shown
// by the last four characters of its ID only once a lookup accepts an ending
// (SR3's resolveRun, wired by SR14), so until that lands the cell is the full
// name locateRun takes; this test is what fails if the cell is shortened ahead
// of it.
func TestRunsLsRUNCellResolves(t *testing.T) {
	f := newCloudFixture(t)
	id := recentRunID(t, time.Minute, "abcd")
	seedRun(t, f, id, "", "someone@example.com", true)

	out, _, err := execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	cell := ""
	for _, l := range strings.Split(out, "\n") {
		if fields := strings.Fields(l); len(fields) > 0 && strings.Contains(fields[0], "abcd") {
			cell = fields[0]
		}
	}
	if cell == "" {
		t.Fatalf("the listing has no row for %s:\n%s", id, out)
	}
	// logs is the command the skill sends the cell to: it answers with the
	// run's own lines, so the resolution is proved by its handing the run over
	// rather than by an error.
	if _, errOut, err := execute(t, "logs", cell); err != nil {
		t.Fatalf("fugaro logs %q -- the RUN cell runs ls printed -- = %v (%s): the listing has to print a name a command resolves", cell, err, errOut)
	}
	// diagnose names the run it resolved to, so the cell is that run and not
	// another one the lookup happened to reach.
	got, errOut, err := execute(t, "diagnose", "--json", cell)
	if err != nil {
		t.Fatalf("fugaro diagnose %q = %v (%s)", cell, err, errOut)
	}
	if !strings.Contains(got, id) {
		t.Fatalf("fugaro diagnose %q named no run of %s:\n%s", cell, id, got)
	}
}

// TestRunsLsRepoCellFallsBackToTheSlug: the REPO column is where a listing
// names a run's repository now that the RUN cell is the ending rather than
// `<slug>/<run-id>`. A run whose task.json cannot be read names no repository
// in its task, but the ref the listing is built on still carries the
// repository's slug — Row.Run is `<slug>/<run-id>` (runview.Join) and rowRef
// reads it back out — so the cell names that instead of going blank. A row
// listed with a blank REPO would name no repository at all, which the
// whole-ID RUN cell used to do for it; a run whose task reads still names the
// task's own `owner/name`.
func TestRunsLsRepoCellFallsBackToTheSlug(t *testing.T) {
	f := newCloudFixture(t)
	seedRun(t, f, recentRunID(t, 2*time.Minute, "aaaa"), "", "someone@example.com", false)
	seedCorruptTask(t, f, recentRunID(t, time.Minute, "abcd"))

	out, _, err := execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	cells := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if fields := strings.Fields(l); len(fields) > 1 {
			cells[fields[0]] = fields[1]
		}
	}
	if got := cells["abcd"]; got != appSlug {
		t.Errorf("the REPO cell of the run whose task.json is unreadable = %q, want the repository's slug %q:\n%s", got, appSlug, out)
	}
	if got := cells["aaaa"]; got != "acme/app" {
		t.Errorf("the REPO cell of a run whose task reads = %q, want the task's own repository acme/app:\n%s", got, out)
	}
}

// TestLsIsGone: the 0.7.0 tombstone was deleted by #350 in 0.7.5 (design
// generic-tool §5, G17, P3; the owner's 2026-10-14 ruling moved the deletion
// from 0.8.0 to the next release, which #370 renamed 0.7.5), so there is no
// top-level `ls` command at all.
// `fugaro runs ls` is the only listing (TestRunsLsIsTheOldLs).
func TestLsIsGone(t *testing.T) {
	newCloudFixture(t)
	for _, c := range NewRootCmd().Commands() {
		if c.Name() == "ls" {
			t.Fatal("a top-level ls command is still registered: the tombstone was deleted in 0.7.5")
		}
	}
	_, _, err := execute(t, "ls")
	if err == nil || !strings.Contains(err.Error(), `unknown command "ls"`) {
		t.Fatalf("ls = %v, want an unknown-command error", err)
	}
	// The exit code is part of the contract, not just the message. With the
	// tombstone gone, `fugaro ls` is nothing but a typo to cobra, and a typo
	// is a user error: exit 1 (design v1 §9.1, "1 for a user error, 2 for a
	// remote failure"). Nothing here touched the cloud, so it must never be
	// ExitRemoteError. (The deleted tombstone's line in design generic-tool
	// §5 said "exits 2", which the tombstone's own code never did: it
	// returned userErr, exit 1.)
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("fugaro ls exit code = %d, want %d (an unknown command is a user error)", got, ExitUserError)
	}
}

func TestSingularNounAliases(t *testing.T) {
	for _, args := range [][]string{{"recipe", "validate", "--help"}, {"secret", "ls", "--help"}, {"account", "ls", "--help"}, {"run", "--help"}} {
		if _, _, err := execute(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

// TestLsLauncherColumn: every listing shows who started each run — the
// column is always there, with the launcher's short form (the part before
// the @ of an address) and a dash for a run whose launch.json recorded
// none. Mutation caught: showing the whole address, or leaving the column
// out when no run has a launcher.
func TestLsLauncherColumn(t *testing.T) {
	var b strings.Builder
	rows := []runview.Row{
		{Run: "acme-app/20261007-100000-abcd", Status: "succeeded", LaunchedBy: "dana@example.com"},
		{Run: "acme-app/20261007-110000-abcd", Status: "running", LaunchedBy: "ci-runner"},
		{Run: "acme-app/20261007-120000-abcd", Status: "running"},
	}
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if !strings.Contains(lines[0], "BY") {
		t.Fatalf("no BY column even though a run has a launcher:\n%s", out)
	}
	for i, want := range map[int]string{1: "dana", 2: "ci-runner", 3: "-"} {
		cell := strings.TrimSpace(lines[i][strings.LastIndex(lines[i], "  "):])
		if cell != want {
			t.Errorf("row %d's BY cell = %q, want %q:\n%s", i, cell, want, out)
		}
	}
	if strings.Contains(out, "dana@example.com") {
		t.Errorf("the whole address reached the text column:\n%s", out)
	}
}

// TestLsLauncherColumnSanitizesHostileValues: the launcher is written by
// whoever launched the run, so it is untrusted text like an OAuth account
// or a recipe name and must clear the same bar: no extra tabwriter column
// or row, no escape, bidi or line-separator rune, no unbounded width.
// Mutation caught: interpolating r.LaunchedBy into the cell as it is.
func TestLsLauncherColumnSanitizesHostileValues(t *testing.T) {
	fields := func(line string) []string {
		return regexp.MustCompile(`  +`).Split(strings.TrimRight(line, " "), -1)
	}
	huge := strings.Repeat("x", 10_000)
	hostile := []string{
		"a\tb@example.com", "a\nb@example.com", "a\rb@example.com", "esc\x1b[2Jc@example.com",
		"bidi" + string(rune(0x202e)) + "evil@example.com",
		"line" + string(rune(0x2028)) + "sep@example.com",
		"para" + string(rune(0x2029)) + "graph@example.com",
		"@" + huge,
	}
	for _, by := range hostile {
		var b strings.Builder
		rows := []runview.Row{{Run: "acme-app/20261007-100000-abcd", Status: "succeeded", Stage: "implement",
			PR: 7, PRURL: "https://example.com/pr/7", LaunchedBy: by}}
		if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("launcher %q: %d lines, want 3 (header, row, totals):\n%q", by, len(lines), out)
		}
		hdr, row := fields(lines[0]), fields(lines[1])
		if len(row) != len(hdr) {
			t.Fatalf("launcher %q: row has %d fields, header has %d (a tab or newline widened/split the table):\n%q", by, len(row), len(hdr), out)
		}
		if n := utf8.RuneCountInString(out); n > 600 {
			t.Fatalf("launcher %q: output is %d runes, not bounded:\n%.80q...", by, n, out)
		}
		for _, r := range out {
			if r == '\x1b' || (r >= 0x202a && r <= 0x202e) || r == 0x2028 || r == 0x2029 {
				t.Fatalf("launcher %q: hostile rune %U survived in:\n%q", by, r, out)
			}
		}
	}
}

// seedSpecBy seeds spec and, when launched, writes a launch.json that
// records by as its launcher: the shape fugaro run writes (seedSpec's own
// launch records none, the pre-0.4.0 shape).
func seedSpecBy(t *testing.T, f *cloudFixture, spec *task.Spec, by string) {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, spec.RunID)
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	exec := startRunExecution(f, testutil.JobNamed(appSlug, "web"), appSlug, spec.RunID)
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: spec.RunID, Execution: exec, LaunchedBy: by, LaunchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// TestLsLauncherComesFromLaunchJSON: the launcher is launch.json's own
// record — not the task's RequestedBy, which is a different field a
// different writer fills — the JSON carries it in full, the text column
// carries its short form, and a run whose launch.json recorded none has no
// key at all and a dash.
func TestLsLauncherComesFromLaunchJSON(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	seedSpecBy(t, f, firstRunSpec(today+"-090000-aaaa"), "dana@example.com")
	seedSpecBy(t, f, firstRunSpec(today+"-091000-bbbb"), "") // launched, no launched_by

	got, _ := lsJSON(t)
	if len(got.Runs) != 2 {
		t.Fatalf("runs = %v", runIDs(got.Runs))
	}
	byRun := map[string]string{}
	for _, r := range got.Runs {
		byRun[r.RunID] = r.LaunchedBy
	}
	if byRun[today+"-090000-aaaa"] != "dana@example.com" {
		t.Fatalf("launched_by = %q, want the launch.json's value", byRun[today+"-090000-aaaa"])
	}
	if byRun[today+"-091000-bbbb"] != "" {
		t.Fatalf("a launch.json with no launched_by produced %q", byRun[today+"-091000-bbbb"])
	}
	// The key is absent from the wire, not "" or null — and the task's own
	// RequestedBy is still there beside it, so the absent key is not the
	// task's identity having been dropped.
	out, _, err := execute(t, "runs", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, r := range doc.Runs {
		if r["run_id"] != today+"-091000-bbbb" {
			continue
		}
		seen = true
		if v, ok := r["launched_by"]; ok {
			t.Fatalf("absent launcher still emitted launched_by = %v", v)
		}
		if r["requested_by"] != "someone@example.com" {
			t.Fatalf("requested_by = %v, want the task's own (proving launched_by is not read from it)", r["requested_by"])
		}
	}
	if !seen {
		t.Fatalf("the no-launcher run is missing:\n%s", out)
	}
	// The text listing agrees: the short form, and a dash for the run whose
	// launch.json recorded no launcher.
	human, _, err := execute(t, "runs", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(human, "dana") || strings.Contains(human, "dana@example.com") {
		t.Fatalf("text listing does not show the short form:\n%s", human)
	}
	var dashLine string
	for _, l := range strings.Split(human, "\n") {
		// The RUN cell is the run's ending, which is what tells the two rows
		// of this listing apart.
		if f := strings.Fields(l); len(f) > 0 && f[0] == "bbbb" {
			dashLine = l
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(dashLine), "-") {
		t.Fatalf("row without a launcher's BY cell = %q, want a dash:\n%s", dashLine, human)
	}
}

// TestLsFollowUpShowsItsOwnLauncher: a follow-up records its own launcher at
// its own launch, so the PR's listing shows each run's own — the follow-up's
// identity, not the first run's. Mutation caught: carrying the previous
// run's launcher onto a follow-up's row.
func TestLsFollowUpShowsItsOwnLauncher(t *testing.T) {
	f := newCloudFixture(t)
	root, fu := runIDAt(0, "090000", "aaaa"), runIDAt(0, "100000", "bbbb")
	seedSpecBy(t, f, firstRunSpec(root), "dana@example.com")
	writeRecord(t, f, root, prRecord(root, "", 7, 1))
	seedSpecBy(t, f, followUpSpec(fu, root, root, 7), "ci-runner@proj.iam.gserviceaccount.com")

	got, _ := lsJSON(t, "--pr", "7", "--repo", "acme/app")
	if len(got.Runs) != 2 {
		t.Fatalf("runs = %v", runIDs(got.Runs))
	}
	byRun := map[string]string{}
	for _, r := range got.Runs {
		byRun[r.RunID] = r.LaunchedBy
	}
	if byRun[root] != "dana@example.com" || byRun[fu] != "ci-runner@proj.iam.gserviceaccount.com" {
		t.Fatalf("launchers = %v, want each run's own", byRun)
	}
	human, _, err := execute(t, "runs", "ls", "--pr", "7", "--repo", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(human, "dana") || !strings.Contains(human, "ci-runner") || strings.Contains(human, "ci-runner@") {
		t.Fatalf("text listing does not show both short forms:\n%s", human)
	}
}

// TestLsLauncherShortFormAndClip: runs ls has a BY column showing the short form of the
// launcher (the part before an @, the whole value otherwise), a dash when none
// was recorded, and a value past the column's cap is clipped so one launch.json
// cannot widen the table. Mutation caught: no clip, full address, no dash.
func TestLsLauncherShortFormAndClip(t *testing.T) {
	long := strings.Repeat("c", maxNameCellRunes+30)
	rows := []runview.Row{
		{Run: "acme-app/20261007-100000-aaaa", Status: "succeeded", LaunchedBy: "dana@example.com"},
		{Run: "acme-app/20261007-100000-bbbb", Status: "succeeded", LaunchedBy: "ci-runner@proj.iam.gserviceaccount.com"},
		{Run: "acme-app/20261007-100000-cccc", Status: "succeeded", LaunchedBy: "plain-id"},
		{Run: "acme-app/20261007-100000-dddd", Status: "succeeded"},
		{Run: "acme-app/20261007-100000-eeee", Status: "succeeded", LaunchedBy: "@example.com"},
		{Run: "acme-app/20261007-100000-ffff", Status: "succeeded", LaunchedBy: long},
	}
	var b strings.Builder
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for id, want := range map[string]string{"aaaa": "dana", "bbbb": "ci-runner", "cccc": "plain-id", "dddd": "-", "eeee": "-",
		"ffff": strings.Repeat("c", maxNameCellRunes) + "…"} {
		found := false
		for _, l := range strings.Split(out, "\n") {
			// The RUN cell is the run's ending (the four characters above),
			// and the first cell of the row.
			if f := strings.Fields(l); len(f) > 0 && f[0] == id {
				found = true
				if got := f[len(f)-1]; got != want {
					t.Errorf("run %s: BY = %q, want %q\n%s", id, got, want, out)
				}
			}
		}
		if !found {
			t.Errorf("no row for %s:\n%s", id, out)
		}
	}
	if strings.Contains(out, "@") {
		t.Errorf("an address reached the text table:\n%s", out)
	}
}

// TestLsDerivesAPreemptedRunFromTheBatchJob: the whole read path of a run whose
// Cloud Batch job was preempted -- loadRows (the loader runs ls, runs ls
// --watch, diagnose and the degraded watch all share) and printRows (the table
// and the --json document) -- end to end against the Batch fake.
//
// This is the enable's own acceptance case (plan Task 10, design §8.1): the
// rig's config SELECTS `backend: cloud-batch`, which config validation accepts
// since that task, and the run it launches is one whose record never
// finalized while the job's own report says the platform preempted it. What
// it holds is the rule, not the wiring: one run, its record never finalized,
// its job FAILED with the platform's own preemption in its status events.
//
// The evidence here is the event's wording and not the reserved exit code:
// that code has one home (`internal/backend/batch`'s preemptExitCode, whose own
// test covers it) and a second literal in this package would be the copy that
// drifts. Either half must derive the same row; this is that half.
func TestLsDerivesAPreemptedRunFromTheBatchJob(t *testing.T) {
	ctx := context.Background()
	rig := newBatchRig(t, 412)
	// The credentials service's own way in: the config names no image.
	o := batchOptions(rig.lc)
	o.Image = "us-east5-docker.pkg.dev/proj-1234/fugaro/fugaro:1"
	be, err := batch.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	const runID = "20260919-120000-abcd"
	ref, err := be.Launch(ctx, backend.LaunchSpec{
		Repo:     backend.RepoRef{Repo: backendtest.Repo, Slug: backendtest.Slug},
		Workflow: backendtest.Workflow,
		RunID:    runID,
		Job:      backendtest.Job,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	bucket, err := blobx.Open(ctx, "file://"+t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	s := runstore.Open(bucket.Bucket, backendtest.Slug, runID)
	// A launch.json and no result.json: the runner was killed before it could
	// finalize, which is what a preemption looks like in the bucket.
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: runID, Execution: ref.Name}); err != nil {
		t.Fatal(err)
	}
	env := &cloudEnv{lc: rig.lc, bucket: bucket, be: be}
	f := lsFilter{runRef: backendtest.Slug + "/" + runID, warn: io.Discard}

	// Before the preemption the job is running: the row must say so.
	rig.bf.SetState(ref.Job, "RUNNING")
	rows, err := loadRows(ctx, env, f, time.Now())
	if err != nil {
		t.Fatalf("loadRows: %v", err)
	}
	if len(rows) != 1 || rows[0].Status != string(runstore.StatusRunning) || rows[0].Derived != "" {
		t.Fatalf("a running job read as %+v, want running with nothing derived", rows)
	}

	// The platform reclaims the VM: the job ends FAILED and its own report says
	// why. The run's own objects are untouched -- nothing is written back.
	rig.bf.SetState(ref.Job, "FAILED")
	rig.bf.SetStatusEvents(ref.Job, map[string]any{
		"type": "STATUS_CHANGED", "description": "Task state is FAILED",
		"taskState": "FAILED", "taskExecution": map[string]any{"exitCode": 50000},
	}, map[string]any{
		"type": "STATUS_CHANGED", "description": "The task's VM was preempted",
	})
	rows, err = loadRows(ctx, env, f, time.Now())
	if err != nil {
		t.Fatalf("loadRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("loadRows returned %d rows, want 1", len(rows))
	}
	row := rows[0]
	if row.Status != string(runstore.StatusFailed) || row.Derived != runview.DerivedPreempted || row.Reason != runview.ReasonPreempted {
		t.Fatalf("the derived row is %+v, want failed/%s with its reason", row, runview.DerivedPreempted)
	}
	if !row.Terminal || !row.Settled {
		t.Errorf("the derived row is terminal=%v settled=%v: runs ls --watch could not stop on it", row.Terminal, row.Settled)
	}
	// The derived status is never written back: the bucket still holds the
	// launch and nothing else.
	if rec, err := absent(s.ReadRecord(ctx)); err != nil || rec != nil {
		t.Fatalf("the read side wrote a record (%+v, %v): the derivation is never written anywhere", rec, err)
	}

	// And it reaches both of printRows' shapes: the table decorates the status,
	// the document carries the field.
	var b strings.Builder
	if err := printRows(&b, rig.lc.Name, rows, nil, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "failed (preempted)") {
		t.Errorf("the table shows no derived status:\n%s", out)
	}
	b.Reset()
	if err := printRows(&b, rig.lc.Name, rows, nil, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Runs []runview.Row `json:"runs"`
	}
	if err := json.Unmarshal([]byte(b.String()), &doc); err != nil {
		t.Fatalf("%v: %s", err, b.String())
	}
	if len(doc.Runs) != 1 || doc.Runs[0].Status != "failed" || doc.Runs[0].Derived != runview.DerivedPreempted {
		t.Fatalf("the document is %+v: the derived field must be additive and the status must stay the vocabulary", doc.Runs)
	}
	// The optional field is absent for every row that is not derived, which is
	// what keeps the shape additive for a reader that has never heard of it.
	b.Reset()
	if err := printRows(&b, rig.lc.Name, []runview.Row{{Run: "acme/app/20260919-120000-abcd", Status: "succeeded"}}, nil, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "derived") {
		t.Errorf("a settled row carries the derived key:\n%s", b.String())
	}
}

// TestDiagnoseShowsADerivedStatus: diagnose prints a derived run's status the
// way runs ls's table does, so the one-run read says what happened to it rather
// than leaving the reader to notice a reason line (the owner's 2026-10-21
// ruling). The halted decoration beside it is unchanged, which is the half a
// careless refactor would move.
func TestDiagnoseShowsADerivedStatus(t *testing.T) {
	var b strings.Builder
	d := &Diagnosis{Row: runview.Row{Run: "acme/app/20260919-120000-abcd", Status: "failed",
		Derived: runview.DerivedPreempted, Reason: runview.ReasonPreempted}}
	if err := printDiagnosis(&b, d, false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "Status:   failed (preempted)") {
		t.Errorf("diagnose does not show the derived status:\n%s", out)
	}
	if !strings.Contains(out, "Reason:   "+runview.ReasonPreempted) {
		t.Errorf("diagnose does not show the derived reason:\n%s", out)
	}
	b.Reset()
	halt := &runstore.Halt{Reason: runstore.HaltRunCap, At: time.Now()}
	if err := printDiagnosis(&b, &Diagnosis{Row: runview.Row{Run: "acme/app/x", Status: "halted", Halt: halt}}, false); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "Status:   halted\n") {
		t.Errorf("the halted status line changed shape:\n%s", out)
	}
}

// TestRunsLsParallelOrderStable: ls reads every run's objects lsWorkers at a
// time, and what comes out is what reading them one at a time produced. The
// rows are the listing's own order over the whole set, and each unreadable
// object is still its own error row warned about as its run is reached:
// repository by repository in slug order, and the newest run first within
// each, which is the order the reads are handed out in.
func TestRunsLsParallelOrderStable(t *testing.T) {
	f := newCloudFixture(t)
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	slugs := []string{appSlug, mustSlug("github", "acme/other"), mustSlug("github", "acme/third")}
	type seeded struct{ slug, id string }
	var all []seeded
	var corrupt []seeded
	for si, slug := range slugs {
		repo := "acme/" + strings.TrimPrefix(slug, "acme-")
		for i := range 6 {
			id := fmt.Sprintf("20261018-%02d0000-%04x", 10+i, si*8+i)
			s := runstore.Open(b, slug, id)
			if err := s.CreateTask(ctx, &task.Spec{Version: 1, RunID: id, Repo: repo, Ref: "main", Workflow: "web", Task: "x"}); err != nil {
				t.Fatal(err)
			}
			all = append(all, seeded{slug, id})
			if (si == 1 && i == 5) || (si == 2 && i == 3) {
				if err := s.PutFile(ctx, "result.json", []byte("{nope"), "application/json"); err != nil {
					t.Fatal(err)
				}
				corrupt = append(corrupt, seeded{slug, id})
				continue
			}
			rec := &runstore.Record{Version: 1, RunID: id, Repo: repo, Workflow: "web", Status: runstore.StatusSucceeded}
			if err := s.WriteRecord(ctx, rec); err != nil {
				t.Fatal(err)
			}
		}
	}

	out, errOut, err := execute(t, "runs", "ls", "--all", "--since", "0", "--json")
	if err != nil {
		t.Fatalf("%v (stderr: %s)", err, errOut)
	}
	var got lsOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := make([]string, 0, len(all))
	for _, s := range all {
		want = append(want, s.slug+"/"+s.id)
	}
	// The listing's order: start time newest first, the full run reference
	// descending breaking a tie.
	slices.SortStableFunc(want, func(a, b string) int {
		at, _ := runstore.RunTime(a[strings.Index(a, "/")+1:])
		bt, _ := runstore.RunTime(b[strings.Index(b, "/")+1:])
		if c := bt.Compare(at); c != 0 {
			return c
		}
		return strings.Compare(b, a)
	})
	have := make([]string, 0, len(got.Runs))
	for _, r := range got.Runs {
		have = append(have, r.Run)
	}
	if !slices.Equal(have, want) {
		t.Fatalf("rows = %v, want %v", have, want)
	}

	var warned []string
	for _, line := range strings.Split(errOut, "\n") {
		if after, ok := strings.CutPrefix(line, "warning: run "); ok {
			warned = append(warned, strings.SplitN(after, ": ", 2)[0])
		}
	}
	var wantWarned []string
	for _, s := range corrupt {
		wantWarned = append(wantWarned, s.slug+"/"+task.ShortRun(s.id))
	}
	if !slices.Equal(warned, wantWarned) {
		t.Fatalf("warnings = %v, want %v: the runs are read in slug order, newest first within each", warned, wantWarned)
	}
}

// lsWidthDriver is the runs bucket a listing's width test reads through: the
// objects the test seeds, and a count of how many object reads are in flight
// at once. A read holds until the pass has want of them open — one past the
// width under test — and gives up at hold, so a pass that widens past its
// bound is measured widening and a pass at the bound is measured sitting at
// it rather than at whatever the scheduler happened to overlap.
type lsWidthDriver struct {
	stubBucket
	mu      sync.Mutex
	objects map[string][]byte
	// readKeys is every object key a read reached, in order, the absence
	// probes of launch.json included: what a listing prints a page of is read
	// whole, because the totals line covers the window and not the page.
	readKeys  []string
	want      int
	hold      time.Duration
	open      int
	peak      int
	reached   bool
	width     chan struct{}
	widthOnce sync.Once
	// lists counts the listings this driver was walked with. What a listing
	// costs a window is the objects it walks, so a read that is told which
	// runs to read (the run index's) walks none, and this is what says so.
	lists int
}

// errNoObject is the driver's missing object, reported as gcerrors.NotFound:
// a run whose launch.json nobody wrote has no launcher, which is a fact about
// the run rather than a read that failed.
var errNoObject = errors.New("no such object")

func (d *lsWidthDriver) ErrorCode(err error) gcerrors.ErrorCode {
	if errors.Is(err, errNoObject) {
		return gcerrors.NotFound
	}
	return gcerrors.Unknown
}

// peakOpen is the most object reads that were ever in flight at once.
func (d *lsWidthDriver) peakOpen() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.peak
}

// keysRead is every object key a read reached.
func (d *lsWidthDriver) keysRead() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.readKeys)
}

// listingCount is how many listings the driver was walked with.
func (d *lsWidthDriver) listingCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lists
}

// Attributes answers the existence probes a listing makes on an object it does
// not open (runstore's cancel marker, asked for a run that never launched): the
// driver holds bodies and no metadata, so an object it holds answers with its
// size and one it does not answers as absent. It is not one of the reads
// keysRead reports, which is every object a listing opened.
func (d *lsWidthDriver) Attributes(_ context.Context, key string) (*driver.Attributes, error) {
	d.mu.Lock()
	body, ok := d.objects[key]
	d.mu.Unlock()
	if !ok {
		return nil, errNoObject
	}
	return &driver.Attributes{ContentType: "application/json", Size: int64(len(body))}, nil
}

// ListPaged answers the listing a run listing walks: the directories under the
// prefix, one per run, so ls sees the runs the test seeded.
func (d *lsWidthDriver) ListPaged(_ context.Context, opts *driver.ListOptions) (*driver.ListPage, error) {
	d.mu.Lock()
	d.lists++
	keys := make([]string, 0, len(d.objects))
	for k := range d.objects {
		keys = append(keys, k)
	}
	d.mu.Unlock()
	slices.Sort(keys)
	var page driver.ListPage
	seen := map[string]struct{}{}
	for _, k := range keys {
		rest, ok := strings.CutPrefix(k, opts.Prefix)
		if !ok {
			continue
		}
		// A listing that asked for no delimiter answers the objects themselves:
		// that is the listing a pull request's index is read with
		// (runstore.ListPRIndex), whose objects all sit under one prefix. What
		// it answers carries no generation either way (AsFunc is unset), so the
		// run cache is still no cache over this bucket.
		if opts.Delimiter == "" {
			page.Objects = append(page.Objects, &driver.ListObject{Key: k})
			continue
		}
		i := strings.Index(rest, opts.Delimiter)
		if i < 0 {
			continue
		}
		dir := opts.Prefix + rest[:i+len(opts.Delimiter)]
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		page.Objects = append(page.Objects, &driver.ListObject{Key: dir, IsDir: true})
	}
	return &page, nil
}

func (d *lsWidthDriver) NewRangeReader(_ context.Context, key string, offset, length int64, _ *driver.ReaderOptions) (driver.Reader, error) {
	d.mu.Lock()
	d.readKeys = append(d.readKeys, key)
	body, ok := d.objects[key]
	d.mu.Unlock()
	if !ok {
		return nil, errNoObject
	}
	d.mu.Lock()
	d.open++
	if d.open > d.peak {
		d.peak = d.open
	}
	widened := d.open >= d.want && !d.reached
	d.reached = d.reached || widened
	waiting := !d.reached && d.hold > 0
	d.mu.Unlock()
	switch {
	case widened:
		d.widthOnce.Do(func() { close(d.width) })
	case waiting:
		select {
		case <-d.width:
		case <-time.After(d.hold):
		}
	}
	d.mu.Lock()
	d.open--
	d.mu.Unlock()
	if offset > 0 && offset < int64(len(body)) {
		body = body[offset:]
	}
	if length >= 0 && length < int64(len(body)) {
		body = body[:length]
	}
	return &lsWidthReader{Reader: bytes.NewReader(body), size: int64(len(body))}, nil
}

// NewTypedWriter takes a write into the driver's map: the tests that seed a
// summary after the fixture was installed write through lsDriverPut, and one
// that runs a writer of the tree's own (the summary backfill) needs the write
// path too. A create is answered by Attributes first, so an object the driver
// already holds makes the write fail the way the bucket's does.
func (d *lsWidthDriver) NewTypedWriter(_ context.Context, key, contentType string, _ *driver.WriterOptions) (driver.Writer, error) {
	return &lsDriverWriter{d: d, key: key, contentType: contentType}, nil
}

// lsDriverWriter collects one object's bytes and puts them where a later read
// of the driver finds them.
type lsDriverWriter struct {
	d           *lsWidthDriver
	key         string
	contentType string
	buf         bytes.Buffer
}

func (w *lsDriverWriter) Write(p []byte) (int, error) { return w.buf.Write(p) }

func (w *lsDriverWriter) Close() error {
	w.d.mu.Lock()
	defer w.d.mu.Unlock()
	w.d.objects[w.key] = w.buf.Bytes()
	return nil
}

// lsWidthReader serves one object's bytes.
type lsWidthReader struct {
	*bytes.Reader
	size int64
}

func (r *lsWidthReader) Close() error { return nil }
func (r *lsWidthReader) As(any) bool  { return false }
func (r *lsWidthReader) Attributes() *driver.ReaderAttributes {
	return &driver.ReaderAttributes{ContentType: "application/json", Size: r.size}
}

// lsBucketRuns writes n runs into a fresh in-memory bucket and hands back the
// bucket and their run IDs, oldest first. From 2026-10-18, a date outside ls's
// default window, so a listing test passes --since 0 to reach them.
func lsBucketRuns(t *testing.T, n int) (*blobx.Bucket, []string) {
	t.Helper()
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	at := time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)
	ids := make([]string, 0, n)
	for i := range n {
		id := at.Add(time.Duration(i)*time.Minute).Format("20060102-150405") + fmt.Sprintf("-%04x", i)
		s := runstore.Open(b.Bucket, appSlug, id)
		if err := s.CreateTask(ctx, &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}); err != nil {
			t.Fatal(err)
		}
		if err := s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web", Status: runstore.StatusSucceeded}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return b, ids
}

// lsDriverObjects copies a bucket's objects into a driver's map: the listing
// then reads runstore's own objects, never a second fixture's copy of them.
func lsDriverObjects(t *testing.T, d *lsWidthDriver, b *blobx.Bucket) {
	t.Helper()
	ctx := context.Background()
	for it := b.List(nil); ; {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := b.ReadAll(ctx, obj.Key)
		if err != nil {
			t.Fatal(err)
		}
		d.objects[obj.Key] = body
	}
}

// lsWidthRuns writes n runs into a plain bucket and hands back a driver holding
// the same objects byte for byte: the listing reads the driver, so what the
// width test measures is runstore's own objects and never a second fixture's.
func lsWidthRuns(t *testing.T, n int) *lsWidthDriver {
	t.Helper()
	b, _ := lsBucketRuns(t, n)
	d := &lsWidthDriver{objects: map[string][]byte{}, width: make(chan struct{})}
	lsDriverObjects(t, d, b)
	return d
}

// TestRunsLsReadsStayWithinLsWorkers: ls reads many runs' objects at once, and
// no more than lsWorkers of them at any moment. The bound is the half of that
// a peak of one cannot show and the half that is easy to lose: a pass with no
// bound returns the same rows and opens one connection per run of a bucket's
// whole window. Mutations caught: reading one run at a time (a peak of 1), and
// dropping the bound (a peak of every read the fixture holds).
func TestRunsLsReadsStayWithinLsWorkers(t *testing.T) {
	f := newCloudFixture(t)
	const runs = lsWorkers * 2
	d := lsWidthRuns(t, runs)
	d.want = lsWorkers + 1
	d.hold = 250 * time.Millisecond
	env := envOn(t, f, blobx.Wrap(blob.NewBucket(d)))

	rows, err := loadRows(context.Background(), env, lsFilter{slugs: []string{appSlug}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != runs {
		t.Fatalf("rows = %d, want the %d runs the bucket holds: the width test measured a listing that read something else", len(rows), runs)
	}
	if peak := d.peakOpen(); peak <= 1 || peak > lsWorkers {
		t.Errorf("runs ls read %d objects at once, want more than one and at most lsWorkers (%d): the listing reads in parallel and within its bound", peak, lsWorkers)
	}
}

// lsLimitScheme is the URL scheme the counting runs bucket is opened with
// (lslimit://), registered below so a fixture can point bucket_url at it and
// drive the real command over the bucket whose reads it counts.
const lsLimitScheme = "lslimit"

// lsLimitBucket is the driver that scheme's opener hands out: the test that
// installs one clears it again. The tests in this package do not run in
// parallel, so one package-level slot is enough.
var lsLimitBucket *lsWidthDriver

func init() {
	blob.DefaultURLMux().RegisterBucket(lsLimitScheme, lsLimitOpener{})
}

// lsLimitOpener opens the counting runs bucket.
type lsLimitOpener struct{}

func (lsLimitOpener) OpenBucketURL(context.Context, *url.URL) (*blob.Bucket, error) {
	if lsLimitBucket == nil {
		return nil, fmt.Errorf("%s:// opened with no counting bucket installed", lsLimitScheme)
	}
	return blob.NewBucket(lsLimitBucket), nil
}

// lsLimitInstall serves the counting bucket the objects of b, the project
// marker of the fixture (the name check every cloud command makes reads it,
// and that read is not the one under test) and points the fixture's config at
// it, so the command under test reads the runs the test seeded and the driver
// records every object it touches.
func lsLimitInstall(t *testing.T, f *cloudFixture, b *blobx.Bucket) *lsWidthDriver {
	t.Helper()
	d := &lsWidthDriver{objects: map[string][]byte{}, width: make(chan struct{})}
	lsDriverObjects(t, d, b)
	marker, err := os.ReadFile(f.markerPath())
	if err != nil {
		t.Fatal(err)
	}
	d.objects[infra.ProjectMarkerObject] = marker
	lsLimitBucket = d
	t.Cleanup(func() { lsLimitBucket = nil })
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(f.bucket)) {
		t.Fatalf("%s does not name the fixture's runs bucket %q", path, f.bucket)
	}
	if err := os.WriteFile(path, bytes.ReplaceAll(data, []byte(f.bucket), []byte(lsLimitScheme+"://runs")), 0o600); err != nil {
		t.Fatal(err)
	}
	return d
}

// lsLimitRuns seeds n runs into the counting bucket and serves them to the
// fixture, returning the driver and their run IDs, oldest first.
func lsLimitRuns(t *testing.T, f *cloudFixture, n int) (*lsWidthDriver, []string) {
	t.Helper()
	b, ids := lsBucketRuns(t, n)
	return lsLimitInstall(t, f, b), ids
}

// TestRunsLsLimitReadsTheWholeWindow: --limit shortens what a listing prints
// and nothing else. The totals line is the window's -- a page is not a total
// (D818) -- so the page is cut after the sort, over rows every run in the
// window was read for: the counting bucket is asked which keys the reads
// reached, and a run the page leaves out is one whose objects were opened
// anyway, because the totals cover it.
//
// Mutation caught: cutting the limit into the refs before they are read
// (which is what the flag did when it was added) -- the listing prints the
// same rows and totals the page, so the number beside a page is the page's.
func TestRunsLsLimitReadsTheWholeWindow(t *testing.T) {
	f := newCloudFixture(t)
	const runs, limit = 6, 2
	d, ids := lsLimitRuns(t, f, runs)

	got, _ := lsJSON(t, "--since", "0", "--limit", strconv.Itoa(limit))
	if len(got.Runs) != limit {
		t.Fatalf("ls --limit %d listed %d runs, want %d", limit, len(got.Runs), limit)
	}
	newest := slices.Clone(ids[runs-limit:])
	slices.Reverse(newest)
	listed := runIDs(got.Runs)
	if !slices.Equal(listed, newest) {
		t.Fatalf("ls --limit %d listed %v, want the newest %d runs %v", limit, listed, limit, newest)
	}
	if got.Totals.Runs != runs {
		t.Errorf("ls --limit %d totals %d runs, want the window's %d: a page is not a total", limit, got.Totals.Runs, runs)
	}
	for _, id := range ids {
		if !slices.ContainsFunc(d.keysRead(), func(k string) bool { return strings.HasPrefix(k, "runs/"+appSlug+"/"+id+"/") }) {
			t.Errorf("the listing read no object of run %s, which its totals cover: --limit prints a page and reads the window", id)
		}
	}
}

// TestRunsLsLimitZeroIsAll: 0 is every run in the window, the listing ls has
// always given, and it is also what the flag defaults to.
func TestRunsLsLimitZeroIsAll(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	seedRun(t, f, today+"-090000-aaaa", "", "someone@example.com", false)
	seedRun(t, f, today+"-091000-bbbb", "", "someone@example.com", false)
	seedRun(t, f, today+"-092000-cccc", "", "someone@example.com", false)

	all, _ := lsJSON(t, "--since", "0")
	zero, _ := lsJSON(t, "--since", "0", "--limit", "0")
	if len(all.Runs) != 3 || len(zero.Runs) != 3 {
		t.Fatalf("ls listed %d runs, --limit 0 listed %d, want the bucket's 3", len(all.Runs), len(zero.Runs))
	}
	if !slices.Equal(runIDs(all.Runs), runIDs(zero.Runs)) {
		t.Errorf("--limit 0 listed %v, the default listed %v: 0 is every run in the window, not none", runIDs(zero.Runs), runIDs(all.Runs))
	}
}

// TestRunsLsLimitJSONShape: --limit narrows which runs the document carries
// and moves nothing about the document itself -- the same top-level keys, rows
// with every field they carry without the flag, and a totals block that is
// still the window's. --json is what the console reads, so a shape that
// changed with the flag would be a document it does not know.
func TestRunsLsLimitJSONShape(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	seedRun(t, f, today+"-090000-aaaa", "", "someone@example.com", false)
	seedRun(t, f, today+"-091000-bbbb", "", "someone@example.com", false)
	seedRun(t, f, today+"-092000-cccc", "", "someone@example.com", false)

	docKeys, rowKeys := lsJSONKeys(t, "--since", "0")
	limitedDocKeys, limitedRowKeys := lsJSONKeys(t, "--since", "0", "--limit", "2")
	if !slices.Equal(docKeys, limitedDocKeys) {
		t.Errorf("the document's keys are %v with --limit and %v without, want the same document", limitedDocKeys, docKeys)
	}
	if !slices.Equal(rowKeys, limitedRowKeys) {
		t.Errorf("a row's keys are %v with --limit and %v without, want the same rows", limitedRowKeys, rowKeys)
	}
	gone, _ := lsJSON(t, "--since", "0", "--limit", "2")
	if len(gone.Runs) != 2 || gone.Totals.Runs != 3 {
		t.Errorf("ls --limit 2 lists %d runs and totals %d, want 2 rows and the window's 3", len(gone.Runs), gone.Totals.Runs)
	}
}

// lsPagedRuns seeds n runs a minute apart and returns their run IDs newest
// first, which is the order a listing prints them in. The clock is lsNow's, so
// the IDs cannot age out of the window under test.
func lsPagedRuns(t *testing.T, f *cloudFixture, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := range n {
		ids = append(ids, recentRunID(t, time.Duration(i+1)*time.Minute, fmt.Sprintf("%04x", i)))
	}
	for _, id := range ids {
		seedRun(t, f, id, "", "someone@example.com", false)
	}
	return ids
}

// TestRunsLsLimitPrintsAPageAndTotalsTheWindow: --limit N prints the newest N
// rows, in the text listing and in --json, and the totals are the window's in
// both. A reader of a page learns what the whole window costs, which is the
// one thing a page cannot show on its own (D818).
func TestRunsLsLimitPrintsAPageAndTotalsTheWindow(t *testing.T) {
	f := newCloudFixture(t)
	ids := lsPagedRuns(t, f, 5)

	got, _ := lsJSON(t, "--since", "0", "--limit", "2")
	if want := ids[:2]; !slices.Equal(runIDs(got.Runs), want) {
		t.Fatalf("ls --limit 2 listed %v, want the newest two %v", runIDs(got.Runs), want)
	}
	if got.Totals.Runs != len(ids) {
		t.Errorf("ls --limit 2 totals %d runs, want the window's %d: --limit shortens what is printed and nothing else", got.Totals.Runs, len(ids))
	}

	out, errOut, err := execute(t, "runs", "ls", "--since", "0", "--limit", "2")
	if err != nil {
		t.Fatalf("ls: %v (%s)", err, errOut)
	}
	if !strings.Contains(out, "5 runs") {
		t.Errorf("the text listing's totals line is not the window's:\n%s", out)
	}
	for _, id := range ids[2:] {
		if strings.Contains(out, id) {
			t.Errorf("the text listing printed run %s, which --limit 2 left out:\n%s", id, out)
		}
	}
}

// TestRunsLsAfterPagesTheListing: --after RUN-ID starts the listing after that
// run in the listing's own order, so the same argv with the last id of a page
// is the next page, and the totals stay the window's on every page. A cursor
// naming the last row is a page with nothing in it, and it is not a refusal:
// the id is in the window, there is simply nothing after it.
func TestRunsLsAfterPagesTheListing(t *testing.T) {
	f := newCloudFixture(t)
	ids := lsPagedRuns(t, f, 5)

	first, _ := lsJSON(t, "--since", "0", "--limit", "2")
	if want := ids[:2]; !slices.Equal(runIDs(first.Runs), want) {
		t.Fatalf("page one = %v, want %v", runIDs(first.Runs), want)
	}
	second, _ := lsJSON(t, "--since", "0", "--limit", "2", "--after", first.Runs[1].RunID)
	if want := ids[2:4]; !slices.Equal(runIDs(second.Runs), want) {
		t.Fatalf("page two = %v, want %v", runIDs(second.Runs), want)
	}
	if second.Totals.Runs != len(ids) {
		t.Errorf("page two totals %d runs, want the window's %d", second.Totals.Runs, len(ids))
	}
	// The brief's case: a page of two starting after the third row.
	afterThird, _ := lsJSON(t, "--since", "0", "--limit", "2", "--after", ids[2])
	if want := ids[3:]; !slices.Equal(runIDs(afterThird.Runs), want) {
		t.Fatalf("--after the third row = %v, want the next two %v", runIDs(afterThird.Runs), want)
	}
	// The cursor names a row and not a time: a cursor on the last row is a
	// page with nothing after it, which is an answer rather than a refusal.
	last, _ := lsJSON(t, "--since", "0", "--after", ids[len(ids)-1])
	if len(last.Runs) != 0 {
		t.Errorf("--after the last row listed %v, want nothing after it", runIDs(last.Runs))
	}
	if last.Totals.Runs != len(ids) {
		t.Errorf("the empty page totals %d runs, want the window's %d", last.Totals.Runs, len(ids))
	}
}

// TestRunsLsAfterAnIDTheWindowDoesNotHoldIsRefused: a cursor is a row of the
// listing it pages, and an id the window does not hold is exit 1 naming it.
// The refusal is the point of the flag: an empty page reads as "no more runs",
// which is the one wrong answer a page can give.
func TestRunsLsAfterAnIDTheWindowDoesNotHoldIsRefused(t *testing.T) {
	f := newCloudFixture(t)
	ids := lsPagedRuns(t, f, 3)
	elsewhere := recentRunID(t, 10*time.Minute, "beef")
	seedRun(t, f, elsewhere, "other-batch", "someone@example.com", false)

	for _, tc := range []struct {
		name string
		id   string
		args []string
	}{
		// No run of the bucket has this id at all.
		{"an id no run has", recentRunID(t, 30*24*time.Hour, "dead"), []string{"--since", "0"}},
		// The bucket holds this one, but the listing's own filter leaves it
		// out: the window a cursor is defined by is the one the reader sees.
		{"an id this listing filters out", ids[0], []string{"--since", "0", "--batch", "other-batch"}},
		// A run of the bucket the window's --since excludes.
		{"an id outside the window", ids[0], []string{"--since", "30s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := execute(t, append([]string{"runs", "ls", "--after", tc.id}, tc.args...)...)
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want exit %d", err, ExitUserError)
			}
			if !strings.Contains(err.Error(), tc.id) {
				t.Errorf("the refusal %q does not name the id %s", err, tc.id)
			}
		})
	}

	// The same id in a listing that holds it is not refused.
	if _, _, err := execute(t, "runs", "ls", "--since", "0", "--after", elsewhere); err != nil {
		t.Errorf("--after a run of the listing = %v, want a page", err)
	}
}

// TestRunsLsPagingFlagsAreRefusedWithWatch: --watch redraws the whole listing
// until every run has settled, so a page of it is a contradiction rather than
// a combination, and both paging flags are refused before anything is read.
// --limit 0 is refused too: it is every row, but the flag is read as typed,
// the way --pr 0 is a request for a pull request number rather than no flag.
func TestRunsLsPagingFlagsAreRefusedWithWatch(t *testing.T) {
	f := newCloudFixture(t)
	lsPagedRuns(t, f, 3)
	for _, args := range [][]string{
		{"runs", "ls", "--since", "0", "--watch", "--limit", "2"},
		{"runs", "ls", "--since", "0", "--watch", "--limit", "0"},
		{"runs", "ls", "--since", "0", "--watch", "--after", recentRunID(t, time.Minute, "0000")},
	} {
		_, _, err := execute(t, args...)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--watch") {
			t.Errorf("%v: err = %v, want exit %d naming --watch", args, err, ExitUserError)
		}
	}
}

// TestRunsLsOrderIsCreatedThenRunDescending: the listing's order is stated
// because the cursor is defined by it. Two runs minted in the same second are
// ordered by the run reference, descending -- which within one repository is
// the run id, so the order is stable and a reader can name the row a cursor
// stops at.
func TestRunsLsOrderIsCreatedThenRunDescending(t *testing.T) {
	f := newCloudFixture(t)
	same := lsNow().UTC().Add(-time.Hour).Format("20060102-150405")
	seedRun(t, f, same+"-aaaa", "", "someone@example.com", false)
	seedRun(t, f, same+"-bbbb", "", "someone@example.com", false)
	newest := recentRunID(t, time.Minute, "0000")
	seedRun(t, f, newest, "", "someone@example.com", false)

	got, _ := lsJSON(t, "--since", "0")
	want := []string{newest, same + "-bbbb", same + "-aaaa"}
	if !slices.Equal(runIDs(got.Runs), want) {
		t.Fatalf("ls listed %v, want %v: created descending, then the run reference descending", runIDs(got.Runs), want)
	}
}

// lsJSONKeys is a `runs ls --json` document's own keys and its first row's,
// for the shape check: the field set is what the console parses, so it is
// asserted as a set rather than as one field at a time.
func lsJSONKeys(t *testing.T, args ...string) (doc, row []string) {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"runs", "ls", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("ls: %v (%s)", err, errOut)
	}
	var d map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(d["runs"], &rows); err != nil {
		t.Fatalf("runs: %v: %s", err, out)
	}
	if len(rows) == 0 {
		t.Fatalf("the document lists no run: %s", out)
	}
	return slices.Sorted(maps.Keys(d)), slices.Sorted(maps.Keys(rows[0]))
}

// TestRunsLsStateFilter: --state keeps the runs in one state, and it is the
// status it matches -- the vocabulary --json carries -- never the decorated
// cell: a halted run's cell reads `halted (run_cap)` and --state halted keeps
// it. The filter runs after the reads (the status lives in result.json), which
// is what it costs, so it narrows what is listed and never what is read.
func TestRunsLsStateFilter(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	seedRun(t, f, today+"-090000-aaaa", "", "someone@example.com", false) // unlaunched
	okID := today + "-091000-bbbb"
	seedRun(t, f, okID, "", "someone@example.com", false)
	writeRecord(t, f, okID, &runstore.Record{Version: 1, RunID: okID, Repo: "acme/app", Workflow: "web", Status: runstore.StatusSucceeded})
	haltID := today + "-092000-cccc"
	seedRun(t, f, haltID, "", "someone@example.com", false)
	writeRecord(t, f, haltID, &runstore.Record{Version: 1, RunID: haltID, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusHalted, Halt: &runstore.Halt{Reason: runstore.HaltRunCap, Scope: "run"}})
	// A row's status is the record's own, whatever the word is: --state takes a
	// status this release writes even when nothing older has ever recorded one.
	unrevID := today + "-093000-dddd"
	seedRun(t, f, unrevID, "", "someone@example.com", false)
	writeRecord(t, f, unrevID, &runstore.Record{Version: 1, RunID: unrevID, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusUnreviewed})

	for state, want := range map[string]string{"succeeded": okID, "halted": haltID, "unreviewed": unrevID} {
		got, _ := lsJSON(t, "--since", "0", "--state", state)
		if len(got.Runs) != 1 || got.Runs[0].RunID != want {
			t.Errorf("ls --state %s listed %v, want the one run %s", state, runIDs(got.Runs), want)
		}
	}
	if got, _ := lsJSON(t, "--since", "0", "--state", "unlaunched"); len(got.Runs) != 1 || got.Runs[0].RunID != today+"-090000-aaaa" {
		t.Errorf("ls --state unlaunched listed %v, want the run that never launched", runIDs(got.Runs))
	}
	if _, _, err := execute(t, "runs", "ls", "--state", "done"); err == nil || !strings.Contains(err.Error(), runview.StatusUnlaunched) {
		t.Errorf("ls --state done: err = %v, want a refusal naming the states it takes", err)
	}
}

// TestRunsWithoutGroupByIsUnchanged: the grouping is additive. A listing that
// did not ask for it carries the four keys it always has and no `groups` key at
// all, and the grouped document is that document plus the one block: the flag
// moves no row and no total. The phone reads this shape strictly, so an extra
// key is not a bigger document but a frame the app refuses (F14, D1458).
func TestRunsWithoutGroupByIsUnchanged(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	seedClassedRun(t, f, recentRunID(t, time.Minute, "aaaa"), failure.TestsFailed, 1)

	plain, _, err := execute(t, "runs", "ls", "--json", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, `"groups"`) {
		t.Errorf("a listing without --group-by carries a groups block:\n%s", plain)
	}
	docKeys, rowKeys := lsJSONKeys(t, "--since", "0")
	if want := []string{"project", "runs", "totals", "warnings"}; !slices.Equal(docKeys, want) {
		t.Errorf("the plain document's keys are %v, want %v", docKeys, want)
	}
	grouped, raw := groupJSON(t, "--since", "0")
	groupedKeys, groupedRowKeys := lsJSONKeys(t, "--since", "0", "--group-by", "failure_class")
	if want := []string{"groups", "project", "runs", "totals", "warnings"}; !slices.Equal(groupedKeys, want) {
		t.Errorf("the grouped document's keys are %v, want the plain document's plus groups (%v)", groupedKeys, want)
	}
	if !slices.Equal(rowKeys, groupedRowKeys) {
		t.Errorf("a row's keys are %v grouped and %v plain, want rows that did not move", groupedRowKeys, rowKeys)
	}
	if len(grouped.Rows) != 1 || grouped.Totals.Runs != 1 {
		t.Errorf("the grouped document lists %d rows and totals %d, want the window's one run: the block is beside the rows, not instead of them",
			len(grouped.Rows), grouped.Totals.Runs)
	}
	if !strings.Contains(raw, `"totals"`) {
		t.Errorf("the grouped document dropped the totals line:\n%s", raw)
	}
}

// TestLegacyRowsAreGroupedByTheirReason: a record written before the field
// shipped names no class, and the reader answers one for it — so the window is
// grouped by the cause and not split into before and after (F34, D1455).
func TestLegacyRowsAreGroupedByTheirReason(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	old := runIDAt(0, "090000", "aaaa")
	seedRun(t, f, old, "", "someone@example.com", false)
	writeRecord(t, f, old, &runstore.Record{Version: 1, RunID: old, Repo: "acme/app",
		Status: runstore.StatusFailed, Stage: "verify", Reason: "tests failing on the final commit"})
	seedClassedRun(t, f, runIDAt(0, "091000", "bbbb"), failure.TestsFailed, 1)

	got, _ := groupJSON(t, "--since", "0")
	byClass := map[string]lsGroupWire{}
	for _, g := range got.Groups {
		byClass[g.Class] = g
	}
	if len(byClass) != 1 || byClass[string(failure.TestsFailed)].Runs != 2 {
		t.Fatalf("the window grouped as %+v, want the legacy record and the classed one in tests_failed's own group", got.Groups)
	}
}

// seedTaskRun writes the task.json of one run the listing reads, with the
// spec the caller built: the two triage follow-up fields (task.Spec.Debt and
// Spec.FollowUpOf) are what `runs ls --debt` and `runs ls --json`'s
// follow_up_of are about, and a run is only what its task says it is.
func seedTaskRun(t *testing.T, f *cloudFixture, id string, spec *task.Spec) *runstore.Store {
	t.Helper()
	ctx := context.Background()
	b, err := blobx.Open(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec.Version, spec.RunID, spec.Repo, spec.Ref = 1, id, "acme/app", "main"
	if spec.Workflow == "" {
		spec.Workflow = "web"
	}
	if spec.Task == "" {
		spec.Task = "x"
	}
	s := runstore.Open(b.Bucket, appSlug, id)
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	return s
}

// seedCorruptTask leaves a run whose task.json is not a task spec. The
// store's own writes are create-only and always a valid spec, so the object
// is written where the bucket keeps it, the way cloudFixture writes its
// project marker.
func seedCorruptTask(t *testing.T, f *cloudFixture, id string) {
	t.Helper()
	dir := filepath.Join(f.dir, "runs", filepath.FromSlash("runs/"+appSlug+"/"+id))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "task.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lsRawRuns is a listing's rows as they went over the wire, key by key,
// rather than a decode into Row: a decode cannot show a key that appeared or
// went missing, which is what an additive field's test has to see.
func lsRawRuns(t *testing.T, args ...string) []map[string]json.RawMessage {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"runs", "ls", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("ls: %v (%s)", err, errOut)
	}
	var doc struct {
		Runs []map[string]json.RawMessage `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return doc.Runs
}

// TestRunsLsDebtFiltersToDebtTasks: --debt lists the runs filed from a
// triage deferral and nothing else (docs/post-review-triage T-TR11): the
// flag reads the task's own mark (task.Spec.Debt), so a run somebody asked
// for is never in the listing. A run whose task.json is unreadable is not
// either: an unreadable task cannot say it is debt, and a listing about the
// work nobody chose may not guess a run into itself.
func TestRunsLsDebtFiltersToDebtTasks(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	debt := &task.Spec{Debt: true, FollowUpOf: &task.FollowUpOf{Run: "20261107-090000-3c4d", Keys: []string{"9f2a1c"}}}
	seedTaskRun(t, f, today+"-090000-aaaa", debt)
	seedTaskRun(t, f, today+"-091000-bbbb", &task.Spec{})
	seedTaskRun(t, f, today+"-092000-cccc", &task.Spec{Debt: true})
	seedCorruptTask(t, f, today+"-093000-dddd")

	all, _ := lsJSON(t, "--since", "0")
	if len(all.Runs) != 4 {
		t.Fatalf("the fixture lists %d runs, want the 4 it seeded", len(all.Runs))
	}
	got, _ := lsJSON(t, "--since", "0", "--debt")
	if len(got.Runs) != 2 {
		t.Fatalf("runs ls --debt = %d runs, want the 2 whose task is marked debt: %+v", len(got.Runs), runIDs(got.Runs))
	}
	for _, want := range []string{"-aaaa", "-cccc"} {
		if !slices.ContainsFunc(got.Runs, func(r runview.Row) bool { return strings.HasSuffix(r.RunID, want) }) {
			t.Errorf("runs ls --debt left out the run ending %s", want)
		}
	}
	if slices.ContainsFunc(got.Runs, func(r runview.Row) bool { return strings.HasSuffix(r.RunID, "-bbbb") }) {
		t.Error("runs ls --debt listed a run its task does not mark debt")
	}

	human, _, err := execute(t, "runs", "ls", "--since", "0", "--debt")
	if err != nil {
		t.Fatal(err)
	}
	// The RUN cell is the run's ending, so the listing is read column by column.
	listed := map[string]bool{}
	for _, l := range strings.Split(human, "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			listed[f[0]] = true
		}
	}
	if !listed["aaaa"] || !listed["cccc"] || listed["bbbb"] || listed["dddd"] {
		t.Fatalf("the plain listing's --debt =\n%s", human)
	}
}

// TestRunsLsJSONCarriesFollowUpOf: a run whose task came out of a triage
// deferral carries the parent it was filed from and the deferred finding
// keys it settles (docs/post-review-triage D1843, T-TR11), under the new
// key `follow_up_of`; a run nobody filed that way carries no key at all, so
// absence reads as "not a triage follow-up" rather than as an empty parent.
func TestRunsLsJSONCarriesFollowUpOf(t *testing.T) {
	f := newCloudFixture(t)
	today := time.Now().UTC().Format("20060102")
	const parent = "20261107-090000-3c4d"
	seedTaskRun(t, f, today+"-090000-aaaa", &task.Spec{
		Debt:       true,
		FollowUpOf: &task.FollowUpOf{Run: parent, Keys: []string{"9f2a1c", "3b7e05"}},
	})
	seedTaskRun(t, f, today+"-091000-bbbb", &task.Spec{Branch: "fugaro/" + parent, PreviousRun: parent})

	got, _ := lsJSON(t, "--since", "0")
	if len(got.Runs) != 2 {
		t.Fatalf("the fixture lists %d runs, want 2", len(got.Runs))
	}
	byID := map[string]runview.Row{}
	for _, r := range got.Runs {
		byID[r.RunID[len(r.RunID)-4:]] = r
	}
	filed := byID["aaaa"]
	if filed.FollowUpOf == nil {
		t.Fatalf("the triage follow-up's row carries no follow_up_of: %+v", filed)
	}
	if filed.FollowUpOf.Run != parent {
		t.Errorf("follow_up_of.run = %q, want %q", filed.FollowUpOf.Run, parent)
	}
	if !slices.Equal(filed.FollowUpOf.Keys, []string{"9f2a1c", "3b7e05"}) {
		t.Errorf("follow_up_of.keys = %v, want the parent's two finding keys", filed.FollowUpOf.Keys)
	}
	if asked := byID["bbbb"]; asked.FollowUpOf != nil {
		t.Errorf("a run nobody filed from a deferral carries follow_up_of = %+v", asked.FollowUpOf)
	}

	raw := lsRawRuns(t, "--since", "0")
	if len(raw) != 2 {
		t.Fatalf("the raw listing holds %d rows, want 2", len(raw))
	}
	var want string
	for _, row := range raw {
		if strings.Contains(string(row["run_id"]), "-aaaa") {
			want = string(row["follow_up_of"])
		}
	}
	if want == "" {
		t.Fatalf("the raw row carries no follow_up_of key: %v", raw)
	}
	var doc struct {
		Run  string   `json:"run"`
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal([]byte(want), &doc); err != nil {
		t.Fatalf("follow_up_of = %s: %v", want, err)
	}
	if doc.Run != parent || !slices.Equal(doc.Keys, []string{"9f2a1c", "3b7e05"}) {
		t.Errorf("the wire's follow_up_of = %s, want the parent and its two keys", want)
	}
}

// TestRunsLsJSONExistingFieldsUnchanged: the new key is additive. Two runs
// minted at the same instant, whose tasks are the same follow-up apart from
// the triage fields, are the same row in every other key -- nothing retyped,
// renamed or dropped -- which is what "a field never changes meaning" means
// for a reader that has not been rebuilt for it.
func TestRunsLsJSONExistingFieldsUnchanged(t *testing.T) {
	f := newCloudFixture(t)
	const parent = "20261107-090000-3c4d"
	// The same mint time, so `created` (the run ID's own time) is one value
	// on both rows and the only keys left to differ are the two that name
	// the run.
	day := time.Now().UTC().Format("20060102")
	seedTaskRun(t, f, day+"-090000-aaaa", &task.Spec{
		Branch:      "fugaro/" + parent,
		PR:          7,
		PreviousRun: parent,
		FollowUpOf:  &task.FollowUpOf{Run: parent, Keys: []string{"9f2a1c"}},
		Debt:        true,
	})
	seedTaskRun(t, f, day+"-090000-bbbb", &task.Spec{
		Branch:      "fugaro/" + parent,
		PR:          7,
		PreviousRun: parent,
	})

	rows := map[string]map[string]json.RawMessage{}
	for _, row := range lsRawRuns(t, "--since", "0") {
		var id string
		if err := json.Unmarshal(row["run_id"], &id); err != nil {
			t.Fatal(err)
		}
		rows[id[len(id)-4:]] = row
	}
	if len(rows) != 2 {
		t.Fatalf("the listing holds %d rows, want the 2 it seeded", len(rows))
	}
	if _, ok := rows["aaaa"]["follow_up_of"]; !ok {
		t.Fatalf("the row whose task carries the triage fields has no follow_up_of: %v", rows["aaaa"])
	}
	if _, ok := rows["bbbb"]["follow_up_of"]; ok {
		t.Errorf("a task with no follow_up_of writes the key anyway: %s", rows["bbbb"]["follow_up_of"])
	}
	delete(rows["aaaa"], "follow_up_of")
	for _, row := range rows {
		// The two keys that name the run, and nothing else.
		delete(row, "run")
		delete(row, "run_id")
	}
	if len(rows["aaaa"]) != len(rows["bbbb"]) {
		t.Fatalf("the two rows differ in their keys: %d with the fields, %d without", len(rows["aaaa"]), len(rows["bbbb"]))
	}
	for key, want := range rows["bbbb"] {
		got, ok := rows["aaaa"][key]
		if !ok {
			t.Errorf("adding the triage follow-up fields dropped the field %q", key)
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("field %q changed when the triage fields were added: %s, want %s", key, got, want)
		}
	}
}

// terminalStatusNames is every run status that is not running, as the two list
// files below name it in runstore's package, and it is the set a list must
// never ask about by negation: "the status is not one of the endings" reads a
// new ending as a run still going. D994's label (runstore.StatusUnreviewed) is
// the first value that made this matter — the run finished, pushed and opened
// a draft, and nothing failed — and a reader that asks
// `status != succeeded` would call it unfinished. The count check in the test
// is what keeps this list honest: a status added to the vocabulary fails there
// until it is named here, so the guard widens with the vocabulary instead of
// silently going narrow.
var terminalStatusNames = []string{
	"runstore.StatusSucceeded", "runstore.StatusFailed",
	"runstore.StatusUnreviewed", "runstore.StatusInfraError",
	"runstore.StatusCancelled", "runstore.StatusHalted",
	"runstore.StatusPaused",
}

// TestRunsListsReadTheStatusWord guards the two list surfaces that read a
// status without knowing the vocabulary: runs.go (the rows `runs ls` and
// `runs watch` build, including the draft-in-progress row and the re-read of a
// run whose execution ended) and watch_queued.go (the finished/unfinished
// decision a watched run gets). Both ask whether a run is still going by an
// EQUALITY with one value — `Status == runstore.StatusRunning` — and neither
// needs a line for a new terminal value, which is the whole reason for asking
// that way rather than by a negated list of endings.
//
// That property is invisible to a behaviour test that only uses today's
// statuses, so this reads the two files as source: a status compared with !=
// against an ending, or a negated read naming one, is what a rewrite to
// `status != succeeded` looks like from here. Mutation (run, restored):
// rewrite watch_queued.go's `r.Status == runstore.StatusRunning` as
// `r.Status != runstore.StatusSucceeded`, and this names the file and the line.
func TestRunsListsReadTheStatusWord(t *testing.T) {
	if want := len(runstore.Statuses) - 1; len(terminalStatusNames) != want {
		t.Fatalf("terminalStatusNames names %d statuses and runstore.Statuses holds %d besides running: name the new value here, so the guard covers it", len(terminalStatusNames), want)
	}
	for _, name := range []string{"runs.go", "watch_queued.go"} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		equalities := 0
		ast.Inspect(file, func(n ast.Node) bool {
			switch e := n.(type) {
			case *ast.BinaryExpr:
				if e.Op != token.NEQ {
					if e.Op == token.EQL && (len(statusNamesIn(e.X)) > 0 || len(statusNamesIn(e.Y)) > 0) {
						equalities++
					}
					return true
				}
				for _, named := range append(statusNamesIn(e.X), statusNamesIn(e.Y)...) {
					if slices.Contains(terminalStatusNames, named) {
						t.Errorf("%s:%d: a status is compared against %s with !=: ask whether the run is still going by an equality with runstore.StatusRunning, so a new terminal value is not read as one still running", name, fset.Position(e.Pos()).Line, named)
					}
				}
			case *ast.UnaryExpr:
				if e.Op != token.NOT {
					return true
				}
				for _, named := range statusNamesIn(e.X) {
					if slices.Contains(terminalStatusNames, named) {
						t.Errorf("%s:%d: a negated read names the terminal status %s: ask whether the run is still going by an equality with runstore.StatusRunning", name, fset.Position(e.Pos()).Line, named)
					}
				}
			}
			return true
		})
		if equalities == 0 {
			t.Errorf("%s compares no status by equality: this file no longer reads the status word, and the guard above proves nothing", name)
		}
	}
}

// statusNamesIn is every runstore status constant named anywhere in e, spelled
// "runstore.StatusX": the conversion `string(runstore.StatusX)` a row's status
// is compared with is the same read as the constant itself.
func statusNamesIn(e ast.Expr) []string {
	var out []string
	ast.Inspect(e, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "runstore" || !strings.HasPrefix(sel.Sel.Name, "Status") || sel.Sel.Name == "Status" {
			return true
		}
		out = append(out, "runstore."+sel.Sel.Name)
		return true
	})
	return out
}

// TestLsLeavesARunUnDerivedWhenTheJobCannotSaySo: the two negatives the
// enable's acceptance case owes (plan Task 10's Tests), each of them a way the
// preemption derivation could be wrongly applied to a Batch run, end to end
// through the loader `runs ls`, `runs ls --watch`, `diagnose` and the degraded
// watch all share:
//
//   - a job the platform will not answer for leaves the run underived. A read
//     that fails is not a preemption, and a live run must never be shown as
//     failed by a job the reader could not read (design §1.3);
//   - a run whose own record is finalized is never derived, however its job
//     reads: the record is the run's own account of itself, and a platform
//     fact about the machine it ran on does not overwrite it.
//
// Both cases run the same fixture as TestLsDerivesAPreemptedRunFromTheBatchJob
// -- a selecting cloud-batch installation, a launch and no result.json, a job
// FAILED with the platform's preemption in its report -- so what they vary is
// the one fact they are about.
func TestLsLeavesARunUnDerivedWhenTheJobCannotSaySo(t *testing.T) {
	ctx := context.Background()
	const runID = "20260919-120000-abcd"
	// preempted is the fixture above: a launched run, no record, a job whose
	// report says the VM was reclaimed.
	preempted := func(t *testing.T) (*batchRig, *cloudEnv, lsFilter, *runstore.Store, string) {
		t.Helper()
		rig := newBatchRig(t, 412)
		be := rig.batchBackend(t)
		ref, err := be.Launch(ctx, backend.LaunchSpec{
			Repo:     backend.RepoRef{Repo: backendtest.Repo, Slug: backendtest.Slug},
			Workflow: backendtest.Workflow,
			RunID:    runID,
			Job:      backendtest.Job,
		})
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		bucket, err := blobx.Open(ctx, "file://"+t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { bucket.Close() })
		s := runstore.Open(bucket.Bucket, backendtest.Slug, runID)
		if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: runID, Execution: ref.Name}); err != nil {
			t.Fatal(err)
		}
		rig.bf.SetState(ref.Job, "FAILED")
		rig.bf.SetStatusEvents(ref.Job, map[string]any{
			"type": "STATUS_CHANGED", "description": "Task state is FAILED",
			"taskState": "FAILED", "taskExecution": map[string]any{"exitCode": 50000},
		}, map[string]any{
			"type": "STATUS_CHANGED", "description": "The task's VM was preempted",
		})
		env := &cloudEnv{lc: rig.lc, bucket: bucket, be: be}
		f := lsFilter{runRef: backendtest.Slug + "/" + runID, warn: io.Discard}
		return rig, env, f, s, ref.Job
	}

	t.Run("a job the platform will not answer for", func(t *testing.T) {
		rig, env, f, _, job := preempted(t)
		// The read is refused, which is the state a permission the operator
		// revoked or an API outage leaves behind: what is known is that this
		// reader cannot say what the job is, and nothing more.
		rig.bf.RefusePath("/jobs/"+job, http.StatusForbidden, "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "denied")
		rows, err := loadRows(ctx, env, f, time.Now())
		if err != nil {
			t.Fatalf("loadRows: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("loadRows returned %d rows, want 1", len(rows))
		}
		if rows[0].Status == string(runstore.StatusFailed) || rows[0].Derived != "" {
			t.Fatalf("a job this reader could not read derived a status: %+v", rows[0])
		}
	})

	t.Run("a run whose own record is finalized", func(t *testing.T) {
		_, env, f, s, _ := preempted(t)
		// The record the runner wrote before it exited, on a job the platform
		// then reclaimed: the two facts disagree, and the run's own wins.
		if err := s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: runID, Repo: backendtest.Repo,
			Workflow: backendtest.Workflow, Status: runstore.StatusSucceeded, StartedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		rows, err := loadRows(ctx, env, f, time.Now())
		if err != nil {
			t.Fatalf("loadRows: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("loadRows returned %d rows, want 1", len(rows))
		}
		if rows[0].Status != string(runstore.StatusSucceeded) || rows[0].Derived != "" {
			t.Fatalf("the derivation overwrote the run's own record: %+v", rows[0])
		}
		if rows[0].Reason == runview.ReasonPreempted {
			t.Fatalf("the finalized row carries the preemption reason: %+v", rows[0])
		}
	})
}

// TestRunRetryIsTheSameChain: a retry is not a new chain. --retry relaunches
// the stored task as it stands — createTask does not run for one — so the run
// it starts is that same run, in the chain that task already names, carrying
// the chain figure it already held, and the retry takes no limits of its own to
// compute anything else with (D1053, taskFlags). What is left of the chain is
// resolved at that run's own launch, in the job (L5), where it can read the
// run's own ledger; nothing here recomputes it, which is why the figure below
// is the one the stored task has rather than the one this chain has left now.
//
// Mutation (a retry that renames the run, or that drops its link and starts a
// chain of its own): the run id or the previous_run is no longer the stored
// task's, which this test finds.
func TestRunRetryIsTheSameChain(t *testing.T) {
	f := chainRig(t)
	usd := chainUSD
	// The chain's record states 4 of its 5 dollars — it has moved on since the
	// follow-up's task was written — so a computation now would write 1, not
	// the 3 that task carries.
	seedChainPRRoot(t, f, chainRun, 4, task.Overrides{MaxUSD: &usd})
	stored := 3.0
	spec := followUpSpec(chainFu, chainRun, chainRun, 7)
	spec.Overrides = task.Overrides{MaxUSD: &stored}
	seedSpec(t, f, spec, false)

	// The flags that write a task are refused with --retry, the chain ones
	// among them: a retry has no task to write them into.
	wantRefused(t, f, "it takes no --max-usd", "run", "--retry", chainFu, "--max-usd", "1")
	if _, _, err := execute(t, "run", "--retry", chainFu); err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the stored task retried", n)
	}
	got := chainTask(t, f, chainFu)
	if got.RunID != chainFu || got.PreviousRun != chainRun {
		t.Fatalf("retry = run %s continuing %s, want the same run (%s) continuing the same chain (%s)", got.RunID, got.PreviousRun, chainFu, chainRun)
	}
	if o := got.Overrides; o.MaxUSD == nil || *o.MaxUSD != stored {
		t.Fatalf("overrides = %+v, want the %v dollars the stored task already carried", o, stored)
	}
}

// lsSummaryFixture writes one finished run into b the way a launcher and the
// run's own job write one: task.json, launch.json and result.json, plus --
// when wanted -- the summary.json the job writes beside its record, whose bytes
// the caller gets back to forge one of its own. Every field a row is built from
// is set to something no zero value would give it, so two rows compared field
// for field are a difference when the summary dropped, renamed or retyped one
// of them.
//
// Neither object names an execution, as prFixture's finished runs do not, so
// the listing joins no backend at all: the two readings of this fixture differ
// in which objects the row was built from and in nothing else.
func lsSummaryFixture(t *testing.T, b *blobx.Bucket, id string, wanted bool) (*task.Spec, *runstore.Record, []byte) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 10, 18, 9, 0, 0, 0, time.UTC)
	root := "20261017-090000-0000"
	deadline, statusAt, built := at.Add(2*time.Hour), at.Add(30*time.Minute), at.Add(-24*time.Hour)
	cost := runstore.NewCost(1.25, 0.5, runstore.BasisAPIList)
	spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "the run's prompt, which no row shows", Title: "the run's title",
		OAuthToken: "work", Recipe: &task.Recipe{Name: "ship", Source: "repo"},
		Batch: "nightly", RequestedBy: "someone@example.com",
		Branch: "fugaro/" + root, PR: 42, PreviousRun: root,
		FollowUpOf: &task.FollowUpOf{Run: root, Keys: []string{"k1"}, Importance: "important"},
		Debt:       true}
	rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Stage: "writeback", Outcome: runstore.OutcomeReady,
		Reason: "the run's own reason", FailureClass: failure.Class("forbidden"),
		Branch: "fugaro/" + root, BaseBranch: "main",
		HeadSHA: strings.Repeat("a", 40), PushedHead: strings.Repeat("b", 40),
		PR:            &runstore.PRRef{Number: 42, URL: "https://github.com/acme/app/pull/42", StatusAt: &statusAt},
		DraftFallback: true, StartedAt: at, Deadline: &deadline,
		FollowUp:     &runstore.FollowUp{PR: 42, PreviousRun: root, Comments: 2, Session: "fresh"},
		OAuthAccount: "someone@example.com", Recipe: &runstore.RecipeRecord{Name: "ship", Source: "repo"},
		ProjectLayer: &runstore.ProjectLayerRecord{SHA256: strings.Repeat("d", 64), Generation: 7, Applied: true},
		ConfigSHA256: strings.Repeat("e", 64),
		Image:        &runstore.ImageInfo{BuiltAt: &built, BakedCommit: strings.Repeat("f", 40)},
		ChangedFiles: &runstore.ChangedFiles{Paths: []string{"a.go", "b.go"}, Total: 2},
		Rigor:        &runstore.RigorRecord{Mode: rigor.Pro, Level: rigor.Pro, From: rigor.FromRepo, At: runstore.RigorAtBootstrap},
		OwnerDecisions: &runstore.OwnerDecisions{
			Decisions: []runstore.OwnerDecision{{File: "a.go", Summary: "yours to settle"}}, Total: 1},
		Artifacts: []runstore.ArtifactFile{{Name: "plan.md", Bytes: 120, SHA256: strings.Repeat("1", 64), ContentType: "text/markdown"}},
		CostUSD:   1.25, Cost: &cost}
	s := runstore.Open(b.Bucket, appSlug, id)
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	launch := &runstore.Launch{Version: 1, RunID: id, Backend: "cloud-run", Job: testutil.JobNamed(appSlug, "web"),
		LogURL: "https://example.test/logs", LaunchedBy: "someone@example.com",
		LaunchedAt: at, PlanTask: "runs-ls-speed/RL4"}
	if err := s.WriteLaunch(ctx, launch); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if !wanted {
		return spec, rec, nil
	}
	if err := runstore.WriteSummary(ctx, s, runstore.NewSummary(rec, spec, at.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	raw, err := s.ReadFile(ctx, runstore.SummaryName)
	if err != nil {
		t.Fatal(err)
	}
	return spec, rec, raw
}

// lsRunReads is the names of run id's own objects among keys: what a listing
// read of that run, with the objects of the other runs in the bucket and the
// fixture's own marker left out.
func lsRunReads(keys []string, id string) []string {
	prefix := "runs/" + appSlug + "/" + id + "/"
	var names []string
	for _, k := range keys {
		if name, ok := strings.CutPrefix(k, prefix); ok {
			names = append(names, name)
		}
	}
	return slices.Sorted(slices.Values(names))
}

// lsRunObjectKey is the key of one of run id's objects in the listing bucket.
func lsRunObjectKey(id, name string) string {
	return "runs/" + appSlug + "/" + id + "/" + name
}

// lsDriverPut writes one object into the driver the listing under test reads,
// key and all, as a launcher or a run's own job account would: the tests here
// write a forged summary after the fixture was installed.
func lsDriverPut(d *lsWidthDriver, key string, body []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.objects[key] = body
}

// TestSummaryEqualsRecords: the row a listing prints for a run is the same row
// whichever objects it was built from -- the run's own summary beside
// launch.json, or its task.json and result.json -- field for field, and the
// summary reading reaches two objects where the run's own reach three. This is
// what catches a summary that dropped a field the row shows, or typed one
// differently: a spot check of one field would pass while the row is wrong
// somewhere else, and the row is the console's own document.
//
// Mutations caught: a summary that does not carry a field a row reads (the two
// rows differ, member and all), and a reading that opens the run's three
// objects anyway (which is the speedup this object exists for, and what the
// counts below measure).
func TestSummaryEqualsRecords(t *testing.T) {
	f := newCloudFixture(t)
	b := blobx.Wrap(memblob.OpenBucket(nil))
	const id = "20261018-090000-aaaa"
	lsSummaryFixture(t, b, id, true)
	d := lsLimitInstall(t, f, b)

	before := len(d.keysRead())
	summarized, _ := lsJSON(t, "--since", "0")
	fromSummary := lsRunReads(d.keysRead()[before:], id)
	before = len(d.keysRead())
	objects, _ := lsJSON(t, "--since", "0", "--no-cache")
	fromObjects := lsRunReads(d.keysRead()[before:], id)

	if len(summarized.Runs) != 1 || len(objects.Runs) != 1 {
		t.Fatalf("ls listed %d runs from the summary and %d from the objects, want the bucket's one", len(summarized.Runs), len(objects.Runs))
	}
	// The listing without the summary is the row as it has always been: the
	// fields below are spot checks so that the equality further down is not
	// two rows agreeing on nothing.
	if r := objects.Runs[0]; r.Title != "the run's title" || r.RequestedBy != "someone@example.com" || r.Batch != "nightly" ||
		r.LaunchedBy != "someone@example.com" || r.PlanTask != "runs-ls-speed/RL4" || r.PR != 42 || r.RecordPR != 42 ||
		r.PushedHead == "" || r.ChangedFiles == nil || r.ChangedFiles.Total != 2 || r.ArtifactCount != 1 ||
		r.OwnerDecisions == nil || r.OwnerDecisions.Total != 1 || r.Rigor == nil || r.Cost.TotalUSD <= 0 {
		t.Fatalf("the row from the run's own objects = %+v, want the fixture's fields: the equality below compares two rows, and this one is the control", r)
	}
	if !reflect.DeepEqual(summarized.Runs[0], objects.Runs[0]) {
		t.Errorf("the run's row read from its summary:\n%+v\ndiffers from the row read from its task.json and result.json:\n%+v", summarized.Runs[0], objects.Runs[0])
	}
	if !reflect.DeepEqual(summarized.Totals, objects.Totals) {
		t.Errorf("the totals from the summary = %+v, from the objects = %+v: the document is the same either way", summarized.Totals, objects.Totals)
	}

	// Two objects where the run's own are three: the summary stands in for the
	// task and the record, and never for launch.json, which a launcher wrote.
	if want := []string{"launch.json", runstore.SummaryName}; !slices.Equal(fromSummary, want) {
		t.Errorf("the listing read %v of the run, want %v: the summary stands in for the task and the record", fromSummary, want)
	}
	if want := []string{"launch.json", "result.json", "task.json"}; !slices.Equal(fromObjects, want) {
		t.Errorf("the --no-cache listing read %v of the run, want the run's own %v", fromObjects, want)
	}
}

// TestSummaryAbsentFallsBack: a run written before this object existed has none
// -- and so has a run whose summary a reader cannot vouch for -- and it lists
// exactly as a run that has one does. The fallback is not a degraded row: it is
// the same row, read from the three objects, with no warning about the summary
// that was not there, because its absence is a fact about the run and not a
// fault of it.
//
// Mutation caught: a summary reading that treats a run without one as an error
// (a warning, an error row) or as anything other than the run's own three
// objects.
func TestSummaryAbsentFallsBack(t *testing.T) {
	f := newCloudFixture(t)
	b := blobx.Wrap(memblob.OpenBucket(nil))
	const (
		with    = "20261018-090000-aaaa"
		without = "20261018-091000-bbbb"
	)
	lsSummaryFixture(t, b, with, true)
	lsSummaryFixture(t, b, without, false)
	d := lsLimitInstall(t, f, b)

	before := len(d.keysRead())
	got, errOut := lsJSON(t, "--since", "0")
	if len(got.Runs) != 2 {
		t.Fatalf("ls listed %d runs, want the bucket's two", len(got.Runs))
	}
	rows := map[string]runview.Row{}
	for _, r := range got.Runs {
		rows[r.RunID] = r
	}
	a, z := rows[with], rows[without]
	// The run id is the row's own identity and the created time comes from
	// that id: the two runs of this fixture are the same run but for those.
	a.RunID, a.Run, a.Created = z.RunID, z.Run, z.Created
	if !reflect.DeepEqual(a, z) {
		t.Errorf("the row of a run with no summary:\n%+v\ndiffers from the row of one with:\n%+v", z, a)
	}
	for _, w := range got.Warnings {
		if strings.Contains(w, runstore.SummaryName) {
			t.Errorf("the listing warned about a run with no %s: %v: a summary is a shortcut, and a run without one is not a fault", runstore.SummaryName, got.Warnings)
		}
	}
	if strings.Contains(errOut, runstore.SummaryName) {
		t.Errorf("the listing warned about a run with no %s: %q: a summary is a shortcut, and a run without one is not a fault", runstore.SummaryName, errOut)
	}
	// The run with no summary was read from its three objects, like every run
	// before this object existed: the read of the summary itself found nothing
	// there, and the record and the task came from the run's own objects.
	if want := []string{"launch.json", "result.json", runstore.SummaryName, "task.json"}; !slices.Equal(lsRunReads(d.keysRead()[before:], without), want) {
		t.Errorf("the listing read %v of the run with no summary, want the run's own three beside the %s it has none of %v",
			lsRunReads(d.keysRead()[before:], without), runstore.SummaryName, want)
	}
}

// TestSummaryCannotOverrideLaunch: the launch-time fields a row shows -- who
// launched the run, its log URL, the plan task -- are launch.json's, which a
// launcher wrote, and a summary may never speak for them. The run's own job
// account writes its summary, so the two halves of this are the two ways it
// could try: a summary of the shape this tree writes is read beside launch.json
// and its own record never reaches those fields, and a summary that carries one
// of them as a member of its own is refused whole, so the run is read from its
// three objects instead.
//
// Mutation caught: a summary that gains a launch-time member -- reading one
// into the row would let a run's job account, which is not trusted, name
// whoever it liked as the run's launcher, or point its log URL anywhere.
func TestSummaryCannotOverrideLaunch(t *testing.T) {
	f := newCloudFixture(t)
	b := blobx.Wrap(memblob.OpenBucket(nil))
	const id = "20261018-090000-cccc"
	_, _, raw := lsSummaryFixture(t, b, id, true)
	d := lsLimitInstall(t, f, b)

	wantLog, wantBy, wantPlan := "https://example.test/logs", "someone@example.com", "runs-ls-speed/RL4"
	launchFields := func(t *testing.T, row runview.Row) {
		t.Helper()
		if row.LogURL != wantLog || row.LaunchedBy != wantBy || row.PlanTask != wantPlan {
			t.Errorf("the row's launch fields are (%q, %q, %q), want launch.json's (%q, %q, %q)",
				row.LogURL, row.LaunchedBy, row.PlanTask, wantLog, wantBy, wantPlan)
		}
	}
	read := func(t *testing.T) (runview.Row, []string) {
		t.Helper()
		before := len(d.keysRead())
		got, _ := lsJSON(t, "--since", "0")
		if len(got.Runs) != 1 {
			t.Fatalf("ls listed %d runs, want the bucket's one", len(got.Runs))
		}
		return got.Runs[0], lsRunReads(d.keysRead()[before:], id)
	}

	// The summary this tree writes: read beside launch.json, which is where
	// the row's launch fields come from even though the rest of the row is the
	// summary's (the two objects below prove the summary was the row's source).
	row, reads := read(t)
	launchFields(t, row)
	if want := []string{"launch.json", runstore.SummaryName}; !slices.Equal(reads, want) {
		t.Fatalf("the listing read %v of the run, want %v: this half of the test needs a row built from the summary", reads, want)
	}

	// Every one of these is launch.json's own member, put at the top level and
	// inside the summary's own task and record blocks: a reader that took any
	// of them would be reading a launch field off the run's own account of
	// itself.
	for _, tc := range []struct {
		name  string
		where string
		value any
	}{
		{"launched_by", "", "impostor@example.com"},
		{"log_url", "", "https://example.test/impostor"},
		{"plan_task", "", "impostor/plan"},
		{"launched_by", "task", "impostor@example.com"},
		{"plan_task", "record", "impostor/plan"},
	} {
		where := tc.where
		if where == "" {
			where = "the summary's own document"
		}
		t.Run(tc.name+"/"+where, func(t *testing.T) {
			doc := map[string]any{}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			block := doc
			if tc.where != "" {
				inner, ok := doc[tc.where].(map[string]any)
				if !ok {
					t.Fatalf("the summary carries no %s block to forge: %v", tc.where, slices.Sorted(maps.Keys(doc)))
				}
				block = inner
			}
			block[tc.name] = tc.value
			forged, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			lsDriverPut(d, lsRunObjectKey(id, runstore.SummaryName), forged)

			row, reads := read(t)
			launchFields(t, row)
			if want := []string{"launch.json", "result.json", runstore.SummaryName, "task.json"}; !slices.Equal(reads, want) {
				t.Errorf("the forged summary was read as the run's row (read %v, want the run's own objects beside the summary it refused %v): a summary carrying a launch field must be refused whole",
					reads, want)
			}
		})
	}
}

// TestSummaryGoneAtTheReReadIsTheRunsRecord: a listing re-reads the record
// once the run's execution has ended, so the row is as new as the execution.
// For a row built from the summary that re-read goes back to the summary --
// which is the row's own source -- and the cases left are a summary that has
// gone since and one it can no longer vouch for: the run's result.json then
// answers, because the alternative (a nil record, which is how a listing shows
// a run whose record the backend lost) would be a row nothing wrote. The
// summary is written beside the record and moves with it, so a summary that
// goes or turns unusable on its own is a bucket a person, a lifecycle rule or
// a failed rewrite left behind -- not a run that has no record.
//
// The second case is the invariant the first read keeps (readSummaryVia): a
// summary the reader cannot vouch for is a fallback and never an error, so a
// re-read that meets one may not fail the listing it was meant to speed up.
//
// Mutations caught: a re-read that reads result.json for a row built from the
// summary (the summary's own freshness is then lost, which is the row the other
// read of this pins), a re-read that gives up when the summary is gone (the row
// reads as a lost run), and a re-read that returns the summary's own refusal
// (the whole listing fails over a shortcut).
func TestSummaryGoneAtTheReReadIsTheRunsRecord(t *testing.T) {
	ctx := context.Background()
	const id = "20261019-090000-bbbb"
	for name, breakIt := range map[string]func(t *testing.T, b *blobx.Bucket, key string){
		"gone": func(t *testing.T, b *blobx.Bucket, key string) {
			if err := b.Bucket.Delete(ctx, key); err != nil {
				t.Fatal(err)
			}
		},
		"unusable": func(t *testing.T, b *blobx.Bucket, key string) {
			// What a newer writer's summary looks like to this reader, which
			// is the one refusal a job-written object can make on its own: the
			// object is there and this reader cannot vouch for it.
			if err := b.WriteAll(ctx, key, []byte(`{"version":2,"run_id":"`+id+`","slug":"`+appSlug+`","at":"2026-10-19T09:00:00Z","record":{"status":"running","stage":"writeback","started_at":"2026-10-19T09:00:00Z","cost_usd":0}}`), nil); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			b := blobx.Wrap(memblob.OpenBucket(nil))
			t.Cleanup(func() { b.Close() })
			exec := startRunExecution(f, testutil.JobNamed(appSlug, "web"), appSlug, id)
			spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web",
				Task: "the run's prompt", Title: "the run's title"}
			rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
				Status: runstore.StatusRunning, Stage: "implement", Execution: exec, StartedAt: time.Now().UTC()}
			s := runstore.Open(b.Bucket, appSlug, id)
			if err := s.WriteRecord(ctx, rec); err != nil {
				t.Fatal(err)
			}
			if err := runstore.WriteSummary(ctx, s, runstore.NewSummary(rec, spec, time.Now().UTC())); err != nil {
				t.Fatal(err)
			}
			sum, err := s.ReadSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// The execution ends between the listing's two reads of the run,
			// and the summary is broken before the second: the re-read has
			// nothing left to go back to.
			f.run.SetState(exec, backend.StateSucceeded)
			breakIt(t, b, s.Prefix()+runstore.SummaryName)

			r := &runObjects{
				in:         runview.Input{Slug: appSlug, RunID: id, Task: spec, Record: sum.AsRecord()},
				store:      s,
				execution:  exec,
				summarized: true,
			}
			if err := followExecution(ctx, envOn(t, f, b), r, nil, false, func(string, ...any) {}); err != nil {
				t.Fatalf("followExecution: %v", err)
			}
			if r.in.Record == nil || r.in.Record.Status != runstore.StatusRunning || r.in.Record.Stage != "implement" {
				t.Fatalf("the record after a summary that was %s at the re-read = %+v, want the run's own result.json (running, implement): a nil record is a row of a run the backend lost", name, r.in.Record)
			}
		})
	}
}

// TestAStaleSummaryAtTheReReadIsTheRunsRecord: the summary write is
// best-effort and follows the record write (runner.save), so a run that ends
// between the two leaves a summary that is there, decodes, and is behind --
// one describing a run still going, beside a result.json that carries the
// ending. The re-read may not take it: a listing that did would show a run
// that succeeded as infra_error, "execution ended without finalizing
// (succeeded)" (runview's no-final-record row), and every later listing would
// draw that same wrong row. The run's own result.json is the object the
// summary stands in for, so it answers instead.
//
// Mutations caught: a re-read that trusts any summary it can decode (the row
// is the stale running one, not the run), and a re-read that gives up on a
// summary it decoded (the row reads as a run nothing wrote).
func TestAStaleSummaryAtTheReReadIsTheRunsRecord(t *testing.T) {
	ctx := context.Background()
	const id = "20261019-090000-cccc"
	f := newCloudFixture(t)
	b := blobx.Wrap(memblob.OpenBucket(nil))
	t.Cleanup(func() { b.Close() })
	exec := startRunExecution(f, testutil.JobNamed(appSlug, "web"), appSlug, id)
	spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "the run's prompt", Title: "the run's title"}
	s := runstore.Open(b.Bucket, appSlug, id)
	going := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "implement", Execution: exec, StartedAt: time.Now().UTC()}
	if err := s.WriteRecord(ctx, going); err != nil {
		t.Fatal(err)
	}
	if err := runstore.WriteSummary(ctx, s, runstore.NewSummary(going, spec, time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	// The run ends in between: the finalize writes result.json, and the
	// summary write beside it never lands, so the bucket holds the ending and
	// a summary of a run going.
	done := *going
	done.Status, done.Stage = runstore.StatusSucceeded, "finalize"
	if err := s.WriteRecord(ctx, &done); err != nil {
		t.Fatal(err)
	}
	sum, err := s.ReadSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Record.Status != runstore.StatusRunning {
		t.Fatalf("the fixture's summary says %q, not the stale running one this test is about", sum.Record.Status)
	}
	f.run.SetState(exec, backend.StateSucceeded)

	r := &runObjects{
		in:         runview.Input{Slug: appSlug, RunID: id, Task: spec, Record: sum.AsRecord()},
		store:      s,
		execution:  exec,
		summarized: true,
	}
	if err := followExecution(ctx, envOn(t, f, b), r, nil, false, func(string, ...any) {}); err != nil {
		t.Fatalf("followExecution: %v", err)
	}
	if r.in.Record == nil || r.in.Record.Status != runstore.StatusSucceeded || r.in.Record.Stage != "finalize" {
		t.Fatalf("the record after a stale summary at the re-read = %+v, want the run's own result.json (succeeded, finalize)", r.in.Record)
	}
}

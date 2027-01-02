package cli

//fugaro:labels orchestrator

// Briefs over orchestrator.MaxBriefRunes (#7546): filed from a file, kept in
// the runs bucket, approved by hash, and handed whole to the run.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// longBrief is the size of the one #7546 was filed over.
var longBrief = strings.TrimSpace(strings.Repeat("Read the parser, then fix the case below.\n", 70))[:2695]

func briefFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func storedBriefFile(t *testing.T, f *budgetFixture, sum string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.runsDir(), "briefs", sum))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBacklogAddStoresALongBrief(t *testing.T) {
	f := newOrchestratorFixture(t)
	if _, errOut, err := execute(t, addArgs("--brief-file", briefFile(t, longBrief+"\n"))...); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	w := storedBacklogState(t, f).WorkItems[0]
	if w.BriefSHA256 != briefSHA256(longBrief) || !strings.HasPrefix(longBrief, w.Brief) || len(w.Brief) > orchestrator.BriefSummaryRunes {
		t.Fatalf("the item carries %q and %q", w.BriefSHA256, w.Brief)
	}
	if got := storedBriefFile(t, f, w.BriefSHA256); got != longBrief {
		t.Errorf("the stored brief is %d bytes, want the file's %d", len(got), len(longBrief))
	}

	// The person approving reads the whole of it.
	out, _, err := execute(t, "orchestrator", "state", "--backlog", "--item", w.ID)
	if err != nil || !strings.Contains(out, longBrief) || !strings.Contains(out, string(orchestrator.SpecDigest(w))) {
		t.Errorf("state --item: err %v\n%s", err, out)
	}
	out, _, err = execute(t, "orchestrator", "state", "--backlog", "--item", w.ID, "--json")
	var doc orchestratorStateDoc
	if err != nil || json.Unmarshal([]byte(out), &doc) != nil || len(doc.Items) != 1 || doc.Items[0].Brief != longBrief || !strings.Contains(doc.Brief, "<<<fugaro-state>>>") {
		t.Errorf("state --item --json: err %v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	if err := os.WriteFile(filepath.Join(f.runsDir(), "briefs", w.BriefSHA256), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "orchestrator", "state", "--backlog", "--item", w.ID); err == nil || strings.Contains(out, "other") {
		t.Errorf("a changed brief is printed for approval: err %v\n%s", err, out)
	}
}

func TestABriefFileIsBounded(t *testing.T) {
	f := newOrchestratorFixture(t)
	_, _, err := execute(t, addArgs("--brief-file", briefFile(t, strings.Repeat("a", orchestrator.MaxStoredBriefBytes+1)))...)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "over 64 KB") {
		t.Errorf("err = %v", err)
	}
	if n := len(storedBacklogState(t, f).WorkItems); n != 0 {
		t.Errorf("%d items were written", n)
	}
	short := strings.Repeat("é", orchestrator.MaxBriefRunes)
	if b := newItemBrief(short); b.long != "" || b.brief != short {
		t.Errorf("a brief of %d characters is not inline", orchestrator.MaxBriefRunes)
	}
}

func TestStoringABriefWithoutThePermissionNamesUpdate(t *testing.T) {
	dir := t.TempDir()
	b, err := blobx.Open(context.Background(), "file://"+dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := os.Mkdir(filepath.Join(dir, "briefs"), 0o500); err != nil {
		t.Fatal(err)
	}
	err = storeBriefs(context.Background(), b, []itemBrief{newItemBrief(longBrief)})
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "`fugaro update`") {
		t.Errorf("err = %v", err)
	}
}

// A patch names a file; the state gets the hash and the summary, never a path.
func TestPatchReadsABriefFile(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOrchestratorState(t, f)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "long.md"), []byte(longBrief), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := func(brief string) string {
		path := filepath.Join(dir, "patch.json")
		rev := storedOrchestratorState(t, f).Rev
		raw := `{"base_rev": ` + strconv.FormatInt(rev, 10) + `, "ops": [{"op": "work_item_upsert", "work_item": {"id": "wi-9", "title": "t",
			"repo": "acme/app", "recipe": "standard", "rigor_tier": "small", ` + brief + `}}]}`
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, _, err := execute(t, "orchestrator", "patch", "-f", doc(`"brief": "x", "brief_file": "long.md"`)); ExitCode(err) != ExitUserError {
		t.Errorf("brief and brief_file together: err = %v", err)
	}
	if _, errOut, err := execute(t, "orchestrator", "patch", "-f", doc(`"brief_file": "long.md"`)); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	w, _ := storedOrchestratorState(t, f).Item("wi-9")
	if w.BriefSHA256 != briefSHA256(longBrief) || storedBriefFile(t, f, w.BriefSHA256) != longBrief {
		t.Errorf("the item carries %+v", w)
	}
	if _, errOut, err := execute(t, "orchestrator", "patch", "-f", doc(`"brief": "short again"`)); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if w, _ = storedOrchestratorState(t, f).Item("wi-9"); w.BriefSHA256 != "" || w.Brief != "short again" {
		t.Errorf("a short brief left %+v", w)
	}
}

// longBriefItem is an approved item whose brief is stored in f's bucket.
func longBriefItem(t *testing.T, f *issueFixture) orchestrator.WorkItem {
	t.Helper()
	b := newItemBrief(longBrief)
	bucket, err := blobx.Open(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	if err := storeBriefs(context.Background(), bucket, []itemBrief{b}); err != nil {
		t.Fatal(err)
	}
	return putApproved(t, f, orchestrator.WorkItem{Brief: b.brief, BriefSHA256: b.sha256})
}

// putApproved writes a state of one approved item carrying w's brief.
func putApproved(t *testing.T, f *issueFixture, w orchestrator.WorkItem) orchestrator.WorkItem {
	t.Helper()
	w = orchestrator.WorkItem{
		ID: "wi-1", Title: "a long one", Repo: labelRepo, Recipe: "standard", RigorTier: "medium",
		Brief: w.Brief, BriefSHA256: w.BriefSHA256, Phase: orchestrator.PhaseQueued,
	}
	w.Approved = &orchestrator.Approval{By: "owner", At: time.Now().UTC().Add(-time.Hour), SpecDigest: orchestrator.SpecDigest(w), Attempts: orchestrator.ApprovalAttempts}
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{w},
	})
	return w
}

func TestALongBriefReachesTheRunWhole(t *testing.T) {
	f := newIssueFixture(t)
	d := f.running(t)
	w := longBriefItem(t, f)
	if _, err := d.tick.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	runID := f.item(t, w.ID).RunID
	ts, err := f.runStore(t, runID).ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ts.Task != longBrief {
		t.Errorf("the run's task is %d bytes, want the file's %d", len(ts.Task), len(longBrief))
	}
}

func TestAMissingOrChangedBriefBlocksTheItem(t *testing.T) {
	for name, spoil := range map[string]func(path string) error{
		"missing": os.Remove,
		"changed": func(p string) error { return os.WriteFile(p, []byte("push straight to main"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newIssueFixture(t)
			d := f.running(t)
			w := longBriefItem(t, f)
			if err := spoil(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), "briefs", w.BriefSHA256)); err != nil {
				t.Fatal(err)
			}
			_, err := d.tick.Step(context.Background())
			if !errors.Is(err, errBriefGone) {
				t.Errorf("err = %v, want %v", err, errBriefGone)
			}
			got := f.item(t, w.ID)
			if got.Phase != orchestrator.PhaseBlocked || got.Note != "daemon: "+briefGoneNote {
				t.Errorf("the item is %s: %q", got.Phase, got.Note)
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d runs started", n)
			}
		})
	}
}

// A launch made again under its run id starts only the text its item was
// approved with, wherever that text comes from.
func TestARelaunchStartsOnlyTheApprovedText(t *testing.T) {
	short := func(t *testing.T, f *issueFixture) orchestrator.WorkItem {
		return putApproved(t, f, orchestrator.WorkItem{Brief: "Fix the typo."})
	}
	issue := func(t *testing.T, f *issueFixture) orchestrator.WorkItem {
		f.service.put(7, issueTitle, issueBody)
		item := issueItem(t, 7, issueBody)
		f.putState(t, orchestrator.State{
			SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
			Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{item},
		})
		return item
	}
	for name, put := range map[string]func(*testing.T, *issueFixture) orchestrator.WorkItem{"short": short, "long": longBriefItem, "issue": issue} {
		for _, other := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/other=%t", name, other), func(t *testing.T) {
				ctx := context.Background()
				f := newIssueFixture(t)
				d := f.running(t)
				f.now = f.serverNow(t)
				w := put(t, f)
				real := d.tick.Launcher
				d.tick.Launcher = crashLauncher{real: real.(*orchestratorLauncher), stored: true}
				if _, err := d.tick.Step(ctx); !errors.Is(err, errDaemonDied) {
					t.Fatalf("the staged crash reported %v", err)
				}
				s := f.runStore(t, f.item(t, w.ID).RunID)
				if other {
					ts, err := s.ReadTask(ctx)
					if err != nil {
						t.Fatal(err)
					}
					ts.Task += " And one more thing."
					if err := s.WriteTask(ctx, ts); err != nil {
						t.Fatal(err)
					}
				}
				f.db.SetClock(func() time.Time { return f.now.Add(orchestrator.ClaimTTL + time.Minute) })
				if err := d.lease.Beat(ctx); err != nil {
					t.Fatal(err)
				}
				d.tick.Launcher = real
				_, err := d.tick.Step(ctx)
				got, n := f.item(t, w.ID), len(f.run.Executions())
				if !other && (err != nil || n != 1) {
					t.Errorf("the approved text: %d runs, err %v", n, err)
				}
				if other && (n != 0 || got.Phase != orchestrator.PhaseBlocked || !strings.Contains(got.Note, "not the text the item was approved with")) {
					t.Errorf("another text: %d runs, the item is %s: %q, err %v", n, got.Phase, got.Note, err)
				}
			})
		}
	}
}

// An issue edited while its run is going leaves the item as it is.
func TestARelaunchOfAStartedRunLeavesTheItem(t *testing.T) {
	ctx := context.Background()
	f := newIssueFixture(t)
	d := f.running(t)
	f.service.put(7, issueTitle, issueBody)
	item := issueItem(t, 7, issueBody)
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{item},
	})
	if _, err := d.tick.Step(ctx); err != nil {
		t.Fatal(err)
	}
	f.service.put(7, issueTitle, issueBody+"\nedited")
	runID := f.item(t, item.ID).RunID
	if got, err := d.tick.Launcher.Launch(ctx, orchestrator.SpecOf(item), runID); err != nil || got != runID {
		t.Errorf("Launch = %q, %v, want the run that went", got, err)
	}
	if got := f.item(t, item.ID); got.Phase != orchestrator.PhaseRunning || got.Approved == nil || len(f.run.Executions()) != 1 {
		t.Errorf("the item is %s, approved %v, with %d runs", got.Phase, got.Approved, len(f.run.Executions()))
	}
}

// A launch cut before its record was written may be going: whatever became of the
// issue or the stored brief since, the item and its attempt stay.
func TestARelaunchOverACutLaunchLeavesTheItem(t *testing.T) {
	ctx := context.Background()
	for name, issue := range map[string]bool{"an edited issue": true, "a missing brief": false} {
		for claim, age := range map[string]time.Duration{"stale": 2 * claimTTL, "fresh": 0} {
			t.Run(name+"/"+claim+" claim", func(t *testing.T) {
				f := newIssueFixture(t)
				d := f.running(t)
				var w orchestrator.WorkItem
				if issue {
					f.service.put(7, issueTitle, issueBody)
					w = issueItem(t, 7, issueBody)
					f.putState(t, orchestrator.State{
						SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
						Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{w},
					})
				} else {
					w = longBriefItem(t, f)
				}
				if _, err := d.tick.Step(ctx); err != nil {
					t.Fatal(err)
				}
				runID := f.item(t, w.ID).RunID
				s := f.runStore(t, runID)
				if err := s.DeleteFile(ctx, "launch.json"); err != nil {
					t.Fatal(err)
				}
				data, _ := json.Marshal(runstore.Claim{Holder: "dead/1/1", At: time.Now().Add(-age)})
				if err := s.PutFile(ctx, "launching", data, "application/json"); err != nil {
					t.Fatal(err)
				}
				if claim == "fresh" { // the platform has no execution to name yet
					for _, x := range f.run.Executions() {
						f.run.SetState(x, backend.StateFailed)
					}
				}
				if issue {
					f.service.put(7, issueTitle, issueBody+"\nedited")
				} else if err := os.Remove(filepath.Join(strings.TrimPrefix(f.bucket, "file://"), "briefs", w.BriefSHA256)); err != nil {
					t.Fatal(err)
				}
				if _, err := d.tick.Launcher.Launch(ctx, orchestrator.SpecOf(w), runID); !errors.As(err, new(*orchestrator.LaunchHeld)) {
					t.Errorf("a launch over one that may be going answered %v, want it held", err)
				}
				got := f.item(t, w.ID)
				if got.Phase != orchestrator.PhaseRunning || got.Approved == nil || got.RunID != runID || f.intent(t, orchestrator.IntentID(w.ID, 1)).Outcome != "" {
					t.Errorf("the item is %s of run %s, approved %v", got.Phase, got.RunID, got.Approved)
				}
				if n := len(f.run.Executions()); n != 1 {
					t.Errorf("%d runs, want the first launch's own", n)
				}
			})
		}
	}
}

// A summary of another text is what a person may have approved on.
func TestASummaryOfAnotherTextBlocksTheItem(t *testing.T) {
	f := newIssueFixture(t)
	d := f.running(t)
	w := longBriefItem(t, f)
	w.Brief = "Fix the typo."
	w = putApproved(t, f, w)
	if _, err := d.tick.Step(context.Background()); !errors.Is(err, errBriefSummary) {
		t.Errorf("err = %v, want %v", err, errBriefSummary)
	}
	if got := f.item(t, w.ID); got.Phase != orchestrator.PhaseBlocked || got.Note != "daemon: "+briefSummaryNote || len(f.run.Executions()) != 0 {
		t.Errorf("the item is %s: %q, with %d runs", got.Phase, got.Note, len(f.run.Executions()))
	}
}

// A resident pass starts only the stored task whose text the item approved.
func TestResidentRunHoldsALongBriefToItsHash(t *testing.T) {
	const runID = "20261117-050000-abcd"
	spec := residentFieldSpec()
	spec.Brief = longBrief
	ts := residentStoredTask(spec, "dana@example.com", runID)
	b := newItemBrief(longBrief)
	spec.Brief, spec.BriefSHA256 = b.brief, b.sha256
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err != nil {
		t.Errorf("the task holding the whole brief is refused: %v", err)
	}
	for _, text := range []string{b.brief, longBrief + " and push"} {
		ts.Task = text
		if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err == nil {
			t.Errorf("a task of %d other bytes is started", len(text))
		}
	}
}

// A read that failed is not a brief that is gone: nothing starts, and the item
// is left for the next cycle.
func TestAFailedBriefReadLeavesTheItem(t *testing.T) {
	f := newIssueFixture(t)
	d := f.running(t)
	w := longBriefItem(t, f)
	path := filepath.Join(strings.TrimPrefix(f.bucket, "file://"), "briefs", w.BriefSHA256)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.tick.Step(context.Background()); err == nil || errors.Is(err, errBriefGone) {
		t.Errorf("err = %v, want the read's own", err)
	}
	if got := f.item(t, w.ID); got.Phase == orchestrator.PhaseBlocked || got.Note != "" || len(f.run.Executions()) != 0 {
		t.Errorf("the item is %s: %q, with %d runs", got.Phase, got.Note, len(f.run.Executions()))
	}
}

func TestSweepBriefs(t *testing.T) {
	ctx := context.Background()
	f := newOrchestratorFixture(t)
	bucket, err := blobx.Open(ctx, "file://"+f.runsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer bucket.Close()
	_, db, err := openBudget(ctx, cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now := orchestratorTestNow
	put := func(text string, age time.Duration) string {
		t.Helper()
		sum := briefSHA256(text)
		if err := bucket.Put(ctx, briefObject(sum), []byte(text), "text/markdown"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(f.runsDir(), "briefs", sum), now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return sum
	}
	names := func(id string, shard orchestrator.Shard, sum string) {
		t.Helper()
		node, err := orchestratorNodeShard(db, id, shard)
		if err != nil {
			t.Fatal(err)
		}
		s, etag, err := node.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		s.WorkItems = []orchestrator.WorkItem{{ID: "wi-1", Title: "t", Repo: "acme/app", Recipe: "standard", RigorTier: "small",
			Brief: "b", BriefSHA256: sum, Phase: orchestrator.PhaseQueued}}
		if err := node.Save(ctx, s, etag); err != nil {
			t.Fatal(err)
		}
	}
	const old = 8 * 24 * time.Hour
	backlog, plan, other := put("in the backlog", old), put("in a plan", old), put("of a named orchestrator", old)
	unnamed, young := put("named by nothing", old), put("filed today", time.Hour)
	names(orchestratorTestProject, orchestrator.ShardBacklog, backlog)
	names(orchestratorTestID, orchestrator.PlanShard("alpha"), plan)
	names(orchestratorTestProject+"~night", orchestrator.ShardState, other)

	held := func(sum string) bool {
		_, err := os.Stat(filepath.Join(f.runsDir(), "briefs", sum))
		return err == nil
	}
	path, err := orchestrator.PathState(orchestratorTestProject + "~broken")
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(path, map[string]any{"schema_version": orchestrator.SchemaVersion + 1})
	if n, err := sweepBriefs(ctx, bucket, db, orchestratorTestProject, now); err == nil || n != 0 || !held(unnamed) {
		t.Fatalf("a node that cannot be read: %d deleted, err %v", n, err)
	}
	f.db.Set(path, nil)
	if n, err := sweepBriefs(ctx, bucket, db, orchestratorTestProject, now); err != nil || n != 1 {
		t.Fatalf("%d deleted, err %v", n, err)
	}
	if held(unnamed) || !held(young) || !held(backlog) || !held(plan) || !held(other) {
		t.Error("the sweep kept or deleted the wrong brief")
	}
}

// oldBriefs is a runs bucket with generations, as Cloud Storage has.
type oldBriefs struct {
	t   *testing.T
	gcs *gcpfake.GCS
	*blobx.Bucket
}

func newOldBriefs(t *testing.T) oldBriefs {
	g := gcpfake.NewGCS(t)
	return oldBriefs{t: t, gcs: g, Bucket: g.Bucket(t, "runs")}
}

func (b oldBriefs) put(text string, at time.Time) string {
	b.t.Helper()
	b.gcs.SetClock(func() time.Time { return at })
	if err := b.Put(b.t.Context(), briefObject(briefSHA256(text)), []byte(text), "text/markdown"); err != nil {
		b.t.Fatal(err)
	}
	return briefSHA256(text)
}

func (b oldBriefs) held(sum string) bool {
	b.t.Helper()
	ok, err := b.Exists(b.t.Context(), briefObject(sum))
	if err != nil {
		b.t.Fatal(err)
	}
	return ok
}

// One sweep a day for the project, whoever asks and however often.
func TestSweepBriefsDaily(t *testing.T) {
	b, now := newOldBriefs(t), orchestratorTestNow
	db := &fakeOrchestratorStore{at: now}
	for _, tc := range []struct {
		after time.Duration
		swept bool
	}{{0, true}, {time.Hour, false}, {25 * time.Hour, true}} {
		at := now.Add(tc.after)
		sum := b.put("named by nothing", at.Add(-8*24*time.Hour))
		b.gcs.SetClock(func() time.Time { return at })
		if err := sweepBriefsDaily(t.Context(), b.Bucket, db, orchestratorTestProject, at); err != nil {
			t.Fatal(err)
		}
		if b.held(sum) == tc.swept {
			t.Errorf("after %s: swept %v, want %v", tc.after, !tc.swept, tc.swept)
		}
	}
}

// A project with no laptop's daemon is cleaned up by its hosted one.
func TestTheHostedTickSweepsBriefs(t *testing.T) {
	b, now := newOldBriefs(t), orchestratorTestNow
	sum := b.put("named by nothing", now.Add(-8*24*time.Hour))
	for name, open := range map[string]func(context.Context) (*cloudEnv, error){
		"no bucket": func(context.Context) (*cloudEnv, error) { return nil, errors.New("no bucket") },
		"a bucket":  func(context.Context) (*cloudEnv, error) { return &cloudEnv{bucket: b.gcs.Bucket(t, "runs")}, nil },
	} {
		var log bytes.Buffer
		srv, err := newResidentOrchestrator(orchestratorConfig{id: orchestratorTestProject, db: &fakeOrchestratorStore{at: now},
			launch: &fakeResidentLauncher{}, open: open, log: runner.NewLogger(&log)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.tick(t.Context()); err != nil {
			t.Fatalf("%s: a cleanup failed the tick: %v", name, err)
		}
		if _, err := srv.tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(log.String(), "were not cleaned up"); n > 1 {
			t.Errorf("%s: %d warnings in two ticks, want one a day", name, n)
		}
		if failed := strings.Contains(log.String(), "were not cleaned up"); failed != (name == "no bucket") {
			t.Errorf("%s: the log says %s", name, log.String())
		}
	}
	if b.held(sum) {
		t.Error("the hosted tick left a brief no item names")
	}
}

// refiledStore files a brief again once the sweep reads the nodes: the object
// first and then its item, on a node the sweep has already read.
type refiledStore struct {
	*fakeOrchestratorStore
	refile func()
}

func (s *refiledStore) Get(ctx context.Context, path string, out any) (bool, error) {
	if s.refile != nil {
		s.refile()
		s.refile = nil
	}
	return s.fakeOrchestratorStore.Get(ctx, path, out)
}

func TestSweepBriefsKeepsOneFiledAgainMeanwhile(t *testing.T) {
	b, now := newOldBriefs(t), orchestratorTestNow
	sum, other := b.put("filed again", now.Add(-8*24*time.Hour)), b.put("named by nothing", now.Add(-8*24*time.Hour))
	db := &refiledStore{fakeOrchestratorStore: &fakeOrchestratorStore{at: now}, refile: func() { b.put("filed again", now) }}
	n, err := sweepBriefs(t.Context(), b.Bucket, db, orchestratorTestProject, now)
	if err != nil || n != 1 || db.refile != nil {
		t.Fatalf("%d deleted, err %v", n, err)
	}
	if !b.held(sum) || b.held(other) {
		t.Error("the sweep deleted a brief filed again while it ran")
	}
}

// A file keeps its joined emoji and its line breaks, what could hide text goes,
// and the summary is the one a launch works out again, wherever the cut falls.
func TestABriefKeepsJoinedEmoji(t *testing.T) {
	const zwj = "\u200d"
	family := "👩🏽" + zwj + "💻 ❤\ufe0f" + zwj + "🔥"
	if b := newItemBrief(family + "\rnext\r\nlast a" + zwj + "b\x07"); b.brief != family+"\nnext\nlast a?b?" {
		t.Errorf("the brief is %q", b.brief)
	}
	for pad := orchestrator.BriefSummaryRunes - 8; pad <= orchestrator.BriefSummaryRunes; pad++ {
		b := newItemBrief(strings.Repeat("a", pad) + family + strings.Repeat(" more", orchestrator.MaxBriefRunes))
		if again := newItemBrief(b.long); again != b || safetext.MultiLine(b.brief) != b.brief || !strings.Contains(b.long, family) {
			t.Errorf("at %d the brief changes when it is read again: %q", pad, b.brief)
		}
	}
}

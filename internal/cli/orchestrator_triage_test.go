package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// What the daemon and `fugaro runs watch` read of a run: its record and its own
// findings file, and its pull request and checks through the host.

const (
	triageRunID    = "20261108-090000-abcd"
	triageHeadSHA  = "0b0c1d2e3f405162738495a6b7c8d9e0f1234567"
	triagePRNumber = 7
	// triageAge is how long the attempt has been going: past the ladder's
	// ceiling for every mode (12h for pro, the default), which is what makes
	// the run one the rule is read about at all.
	triageAge = 13 * time.Hour
)

// triageFixture is a daemon whose triage acts through a fake host and the
// fixture's own runs bucket, with one run recorded at the head the host shows.
type triageFixture struct {
	*daemonFixture
	d      *orchestratorDaemon
	out    *strings.Builder
	prov   *fake.Provider
	triage *orchestratorTriage
}

// newTriageFixture builds that daemon with the checks the host reports at the
// run's head: green for the run the rule may act on, and another answer for
// the tests about a host that says something else.
func newTriageFixture(t *testing.T, checks []gitprov.CheckRun) *triageFixture {
	t.Helper()
	f := newDaemonFixture(t)
	// The server's clock is the fixture's, so a triage line is stamped with the
	// same instant the seeded node is and the age the rule judges is exact.
	f.db.SetClock(func() time.Time { return orchestratorTestNow })
	d, out := f.running(t, "")
	prov := &fake.Provider{
		Repo: "acme/app", SelfID: "fugaro",
		State: fake.State{
			PRs: []fake.PRState{{
				PR:    gitprov.PR{Number: triagePRNumber, URL: "https://example.invalid/acme/app/pull/7"},
				Spec:  gitprov.PRSpec{Branch: "fugaro/" + triageRunID, Base: "main"},
				State: gitprov.PROpen,
				Head:  triageHeadSHA,
			}},
			Checks: map[string][]gitprov.CheckRun{triageHeadSHA: checks},
		},
	}
	tf := &triageFixture{daemonFixture: f, d: d, out: out, prov: prov}
	tf.triage = &orchestratorTriage{
		bucket: d.env.bucket.Bucket, db: d.db, id: d.id, env: d.env,
		open: gitprov.Static(prov), warn: out,
		opened: map[string]gitprov.Provider{}, warned: map[string]bool{},
	}
	d.tick.Judge = orchestrator.JudgeSeams{}
	// The run the node records is one the platform reports as going: the fold
	// and the plan have nothing to do with it.
	d.tick.Runs = startedRuns{}
	tf.seed(t, triageAge, nil)
	tf.writeTask(t)
	tf.writeRecord(t, triageRecord())
	return tf
}

// green is the one check a host reports at a commit it calls passed.
func green() []gitprov.CheckRun {
	return []gitprov.CheckRun{{Status: "completed", Conclusion: "success"}}
}

// startedRuns is the run view of runs that are going: every id it is asked
// about is reported started, unfinished and inside its own limit, so nothing in
// the fold, the plan or the sweep acts on it.
type startedRuns struct{}

func (startedRuns) Runs(_ context.Context, runIDs []string) ([]orchestrator.RunReport, error) {
	out := make([]orchestrator.RunReport, 0, len(runIDs))
	for _, id := range runIDs {
		out = append(out, orchestrator.RunReport{RunID: id, Started: true, Deadline: orchestratorTestNow.Add(time.Hour)})
	}
	return out, nil
}

// seed is the node the daemon reads: one item running under the run this test
// recorded, with the attempt and the approval that launched it.
func (f *triageFixture) seed(t *testing.T, age time.Duration, mutate func(*orchestrator.State)) {
	t.Helper()
	at := orchestratorTestNow.Add(-age)
	w := orchestrator.WorkItem{
		ID: "wi-1", Title: "land the sweep", Repo: "acme/app", Recipe: "standard",
		RigorTier: "medium", Brief: "Move the sweep to the daemon.",
		Phase: orchestrator.PhaseRunning, RunID: triageRunID, Attempts: 1,
	}
	digest := orchestrator.SpecDigest(w)
	w.Approved = &orchestrator.Approval{By: "owner", At: at, SpecDigest: digest, Attempts: orchestrator.ApprovalAttempts}
	s := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		AgentID:       orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal:      "keep the repository's pull requests moving without a person watching",
		WorkItems: []orchestrator.WorkItem{w},
		Intents: []orchestrator.Intent{{
			ID: orchestrator.IntentID(w.ID, 1), RunID: triageRunID,
			SpecDigest: digest, ApprovalAt: at, At: at,
		}},
	}
	if mutate != nil {
		mutate(&s)
	}
	f.putState(t, s)
}

// triageRecord is the run as the runner finalized it: over, with the pull
// request it opened at the head it pushed and a diff wholly inside the routine
// allowlist.
func triageRecord() *runstore.Record {
	return &runstore.Record{
		Version: 1, RunID: triageRunID, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Stage: "finalize",
		HeadSHA: triageHeadSHA, PushedHead: triageHeadSHA,
		PR:           &runstore.PRRef{Number: triagePRNumber, URL: "https://example.invalid/acme/app/pull/7"},
		ChangedFiles: &runstore.ChangedFiles{Paths: []string{"docs/design/sweep.md"}, Total: 1},
	}
}

// writeTask puts the run's task in the run's own store. The daemon finds a run
// by the task its launcher wrote, so a fixture with a record and no task is a
// run no seam here can reach at all.
func (f *triageFixture) writeTask(t *testing.T) {
	t.Helper()
	f.writeTaskRepo(t, "acme/app")
}

// writeTaskRepo is that task for a repository a test names: the launcher writes
// this file, so a test about which repository a run is asked about writes it.
func (f *triageFixture) writeTaskRepo(t *testing.T, repo string) {
	t.Helper()
	doc := `{"version":1,"run_id":"` + triageRunID + `","repo":"` + repo + `"}`
	f.putFile(t, "task.json", doc)
}

// writeRecord puts one record in the run's own store.
func (f *triageFixture) writeRecord(t *testing.T, rec *runstore.Record) {
	t.Helper()
	if err := f.store(t).WriteRecord(context.Background(), rec); err != nil {
		t.Fatalf("writing the run's record: %v", err)
	}
}

// putRecord replaces the record at the run's own store.
func (f *triageFixture) putRecord(t *testing.T, rec *runstore.Record) {
	t.Helper()
	f.writeRecord(t, rec)
}

// store is the run's own storage, which is where its record, its findings and
// its cancel marker live.
func (f *triageFixture) store(t *testing.T) *runstore.Store {
	t.Helper()
	return runstore.Open(f.d.env.bucket.Bucket, appSlug, triageRunID)
}

// findings writes the runner's findings artifact into the run's own prefix.
func (f *triageFixture) findings(t *testing.T, findings ...string) {
	t.Helper()
	f.putFile(t, triageFindingsObject, `{"version":1,"run":"`+triageRunID+`","findings":[`+strings.Join(findings, ",")+`]}`)
}

// putFile writes one object into the run's own prefix, verbatim: the body a
// test hands over is the body a reader gets.
func (f *triageFixture) putFile(t *testing.T, name, body string) {
	t.Helper()
	if err := f.store(t).PutFile(context.Background(), name, []byte(body), "application/json"); err != nil {
		t.Fatalf("writing %s into the run's storage: %v", name, err)
	}
}

// step runs one real cycle of the fixture's daemon.
func (f *triageFixture) step(t *testing.T) orchestrator.Report {
	t.Helper()
	rep, err := f.d.tick.Step(context.Background())
	if err != nil {
		t.Fatalf("the cycle ended as %v", err)
	}
	return rep
}

// audit is the project's audit log as it stands.
func (f *triageFixture) audit(t *testing.T) map[string]orchestrator.Entry {
	t.Helper()
	path, err := orchestrator.PathAudit(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]orchestrator.Entry
	if _, err := f.d.db.Get(context.Background(), path, &raw); err != nil {
		t.Fatalf("reading the audit log: %v", err)
	}
	return raw
}

// merges is every merge the host was asked for.
func (f *triageFixture) merges(t *testing.T) []fake.Call {
	t.Helper()
	return f.calls(t, "Merge")
}

// calls is every call the host was asked for under one operation.
func (f *triageFixture) calls(t *testing.T, op string) []fake.Call {
	t.Helper()
	var out []fake.Call
	for _, c := range f.prov.Snapshot().Calls {
		if c.Op == op {
			out = append(out, c)
		}
	}
	return out
}

// cancelRequested reports whether the runner would stop: the marker in the
// run's own store, which is the object `fugaro cancel` writes.
func (f *triageFixture) cancelRequested(t *testing.T) bool {
	t.Helper()
	ok, err := f.store(t).CancelRequested(context.Background())
	if err != nil {
		t.Fatalf("reading the run's cancel marker: %v", err)
	}
	return ok
}

// items is the node's work list, keyed by id.
func (f *triageFixture) items(t *testing.T) map[string]orchestrator.WorkItem {
	t.Helper()
	out := map[string]orchestrator.WorkItem{}
	for _, w := range f.state(t).WorkItems {
		out[w.ID] = w
	}
	return out
}

// filed is every item the node carries that the seed did not: what an outcome
// filed for a person to approve.
func (f *triageFixture) filed(t *testing.T) []orchestrator.WorkItem {
	t.Helper()
	var out []orchestrator.WorkItem
	for id, w := range f.items(t) {
		if id != "wi-1" {
			out = append(out, w)
		}
	}
	return out
}

// input is the reading of the fixture's run, over the daemon's own provider.
func (f *triageFixture) input(t *testing.T) orchestrator.TriageInput {
	t.Helper()
	store := f.store(t)
	rec, err := store.ReadRecord(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	prov, err := f.triage.provider(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	in, err := GatherTriageInput(context.Background(), store, prov, rec)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// TestTriageReadsCIThroughTheProvider: the CI the rule judges is the host's
// answer about the commit the pull request is at, read through the provider,
// and the rule never invents one. A commit the host says passed is green, a
// commit it says failed is not, and a commit it reports nothing about is not
// green either — an empty answer is an answer the rule cannot read.
func TestTriageReadsCIThroughTheProvider(t *testing.T) {
	checks := green()
	f := newTriageFixture(t, checks)
	f.findings(t)

	in := f.input(t)
	if in.CI != gitprov.CIGreen {
		t.Fatalf("the read reports CI %s for a commit the host reports green", in.CI)
	}
	if in.PR == nil || in.PR.HeadSHA != triageHeadSHA || in.PR.Number != triagePRNumber {
		t.Fatalf("the read reports the pull request as %+v, want #%d at %s", in.PR, triagePRNumber, triageHeadSHA)
	}
	if in.Findings.Read != orchestrator.FindingsReadable {
		t.Fatalf("the read reports the findings as %q, want readable", in.Findings.Read)
	}

	// The same run, judged where the host reports a check that failed and where
	// it reports none at all: neither is green.
	for _, tc := range []struct {
		name   string
		checks []gitprov.CheckRun
	}{
		{name: "a check the host says failed", checks: []gitprov.CheckRun{{Status: "completed", Conclusion: "failure"}}},
		{name: "a check that has not finished", checks: []gitprov.CheckRun{{Status: "in_progress", Conclusion: ""}}},
		{name: "no check at all", checks: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newTriageFixture(t, tc.checks)
			g.findings(t)
			if in := g.input(t); in.CI == gitprov.CIGreen {
				t.Fatalf("the read reports CI green for %s", tc.name)
			}
		})
	}
}

// TestTriageFailsClosedWithoutACIAnswer: a checks read the host refuses is
// unknown, never green.
func TestTriageFailsClosedWithoutACIAnswer(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "the host holds no checks permission", err: gitprov.ErrChecksPermission},
		{name: "the host cannot report checks at all", err: gitprov.ErrChecksUnsupported},
		{name: "the read failed", err: errors.New("the host answered 500")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTriageFixture(t, green())
			f.findings(t)
			f.triage.open = gitprov.Static(refusingChecks{Provider: f.prov, err: tc.err})

			if in := f.input(t); in.CI != gitprov.CIUnknown {
				t.Fatalf("a refused checks read reports CI %s, want unknown", in.CI)
			}
		})
	}
}

// refusingChecks is the host as a test makes it refuse the checks read: the
// fake's answers for everything else, and the error a provider answers with
// when it cannot say what a commit's checks were.
type refusingChecks struct {
	gitprov.Provider
	err error
}

func (r refusingChecks) Checks(context.Context, int, string) ([]gitprov.CheckRun, error) {
	return nil, r.err
}

// TestTriageFailsClosedOnAnUnattributableFindingsFile: a findings file that is
// not this run's — another run's id on it, a version this release was not
// taught, or a body that is not the artifact at all — is nobody's evidence
// about this run, so it reads as its own unreadable input.
func TestTriageFailsClosedOnAnUnattributableFindingsFile(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{name: "another run's findings", body: `{"version":1,"run":"20261101-090000-ffff","findings":[{"severity":"low","path":"docs/design/x.md","key":"k1"}]}`},
		{name: "a version this release was not taught", body: `{"version":2,"run":"` + triageRunID + `","findings":[]}`},
		{name: "a body that is not the artifact", body: `{"findings": `},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTriageFixture(t, green())
			f.putFile(t, triageFindingsObject, tc.body)
			if in := f.input(t); in.Findings.Read != orchestrator.FindingsUnattributable {
				t.Fatalf("the read reports the findings as %q, want unattributable", in.Findings.Read)
			}
		})
	}
}

// TestTriageReadsTheFindingsFileFromTheRunsArtifactNotTheCheckout: the
// findings are the runner's finalize artifact in the run's own storage, and a
// file of that name anywhere near the daemon's working directory is not
// evidence.
func TestTriageReadsTheFindingsFileFromTheRunsArtifactNotTheCheckout(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	// The file that would escalate this run, where a checkout would put it.
	checkout := `{"version":1,"run":"` + triageRunID + `","findings":[{"severity":"critical","path":"internal/creds/store.go","key":"k1"}]}`
	if err := os.WriteFile(filepath.Join(dir, triageFindingsObject), []byte(checkout), 0o600); err != nil {
		t.Fatal(err)
	}

	f := newTriageFixture(t, green())
	in := f.input(t)
	if in.Findings.Read != orchestrator.FindingsAbsent {
		t.Fatalf("the read reports the findings as %q, and the run wrote none in its own storage", in.Findings.Read)
	}
}

// TestTriageReadsTheArtifactTheRunnerWrites (BF1, U10): the file the runner
// leaves under the run's own prefix at finalize is the file this daemon's
// reader takes — written by internal/runner's own writer and read back through
// the seam the daemon reads — so the rule's third input is a read run rather
// than the findings_absent every long run used to be.
//
// The severities are the review's own words, carried through unmapped: the two
// vocabularies are not one (a review writes blocker, high, medium, low and nit;
// the rule knows critical, high, medium and low), and a word the rule does not
// know is refused rather than read as low. That disagreement is reported in the
// pull request and not settled here, on either side.
func TestTriageReadsTheArtifactTheRunnerWrites(t *testing.T) {
	f := newTriageFixture(t, green())
	findings := []runner.Finding{{
		Severity: "medium", Class: "maintainability", File: "docs/design/sweep.md",
		Summary: "a stale sentence", Likelihood: 2, Impact: 2, FixCost: 1,
	}}
	if err := runner.WriteFindings(context.Background(), f.store(t), triageRunID, findings); err != nil {
		t.Fatalf("writing the run's findings: %v", err)
	}
	in := f.input(t)
	if in.Findings.Read != orchestrator.FindingsReadable {
		t.Fatalf("the read reports the runner's artifact as %q, want readable", in.Findings.Read)
	}
	if len(in.Findings.List) != 1 {
		t.Fatalf("the read reports %d findings, want the runner's one", len(in.Findings.List))
	}
	got := in.Findings.List[0]
	if got.Severity != orchestrator.Severity(findings[0].Severity) || got.Path != findings[0].File || got.Key == "" {
		t.Fatalf("the read reports the finding as %+v, want the severity, path and key the runner wrote", got)
	}
	// The rule reads it end to end: this run is over, routine and green, so an
	// artifact it can read with no critical finding on it is the merge gate's
	// evidence — the outcome that was unreachable while nothing wrote the file.
	if out := triageOf(t, f.input(t)); out.Kind != orchestrator.MergeAsIs {
		t.Fatalf("the rule reads the runner's artifact as %s, want %s", out.Kind, orchestrator.MergeAsIs)
	}

	// A severity the review writes and the rule does not know reads as an
	// unreadable input, never as a clean one: the artifact is readable, and the
	// word in it is the input the rule names.
	g := newTriageFixture(t, green())
	if err := runner.WriteFindings(context.Background(), g.store(t), triageRunID, []runner.Finding{{
		Severity: "blocker", File: "docs/design/sweep.md", Summary: "the worst word a review writes",
	}}); err != nil {
		t.Fatalf("writing the run's findings: %v", err)
	}
	gin := g.input(t)
	if gin.Findings.Read != orchestrator.FindingsReadable {
		t.Fatalf("the read reports the runner's artifact as %q, want readable", gin.Findings.Read)
	}
	if out := triageOf(t, gin); out.Kind != orchestrator.RecommendOnly || out.Unreadable != orchestrator.InputFindings {
		t.Fatalf("a severity the rule does not know reads as %s/%s, want %s/%s",
			out.Kind, out.Unreadable, orchestrator.RecommendOnly, orchestrator.InputFindings)
	}
}

// triageOf is the rule over one gathered reading of the fixture's run.
func triageOf(t *testing.T, in orchestrator.TriageInput) orchestrator.TriageOutcome {
	t.Helper()
	in.Elapsed, in.Threshold = triageAge, orchestrator.TriageAfter(rigor.Default)
	in.Record = triageRecord()
	return orchestrator.Triage(in)
}

package initflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// fake is a stage with no cloud behind it: it logs every call into the
// shared log, so a test reads the order and the absence of calls.
type fake struct {
	name   string
	log    *[]string
	status Status
	// statusAfter, when set, is what Check says once Apply has run.
	applied   bool
	applyErr  error
	verifyErr error
	unchanged bool // Apply finds nothing to do
	// onApply, when set, runs inside Apply, before it returns: what the run's
	// own writer holds at the moment this stage starts its work, which is
	// where a stage that takes minutes is watched from.
	onApply func()
	// outLeft is the step Apply leaves for the user: a stage that applied
	// what this session may do and left the rest (Outcome.Left).
	outLeft *Left
	// outDetail is what Apply says about itself, "applied" (or "No changes")
	// when it is unset: a success line, which is never taken as the reason of
	// the step beside it (such a step carries a reason only where the stage
	// set one itself).
	outDetail   string
	outWarned   bool
	left        Left
	missing     []string
	planSummary string
	planEmpty   bool
	gotEnv      *Env
	planEnv     *Env
}

func (f *fake) Name() string { return f.name }

// logMu guards the shared log the fakes write: the loop runs every ready stage
// of a wave at once (D3475), so two of them append to it at the same time.
var logMu sync.Mutex

func (f *fake) rec(what string) {
	logMu.Lock()
	defer logMu.Unlock()
	*f.log = append(*f.log, what+" "+f.name)
}
func (f *fake) Check(context.Context) (Status, error) {
	f.rec("check")
	if f.status.State == "" {
		return Status{State: Todo}, nil
	}
	return f.status, nil
}
func (f *fake) Plan(_ context.Context, env Env) (Plan, error) {
	f.rec("plan")
	f.planEnv = &env
	return Plan{Detail: f.planSummary, NothingToDo: f.planEmpty}, nil
}
func (f *fake) Apply(_ context.Context, env Env) (Outcome, error) {
	f.rec("apply")
	f.gotEnv = &env
	if f.onApply != nil {
		f.onApply()
	}
	if f.applyErr != nil {
		return Outcome{}, f.applyErr
	}
	f.applied = true
	detail := f.outDetail
	if detail == "" {
		detail = "applied"
		if f.unchanged {
			detail = "No changes"
		}
	}
	return Outcome{Changed: !f.unchanged, Detail: detail, Left: f.outLeft, Warned: f.outWarned}, nil
}
func (f *fake) Verify(context.Context) error { f.rec("verify"); return f.verifyErr }
func (f *fake) Left() Left {
	if f.left.Text != "" {
		return f.left
	}
	return Left{Stage: f.name, Kind: LeftPrompt, Text: "run fugaro update in your terminal"}
}
func (f *fake) Missing() []string { return f.missing }

func fakes(log *[]string, names ...string) []Stage {
	var out []Stage
	for _, n := range names {
		out = append(out, &fake{name: n, log: log})
	}
	return out
}

func yesOpts() Options {
	return Options{Yes: true, Terminal: true, Out: &bytes.Buffer{}}
}

func count(log []string, prefix string) int {
	n := 0
	for _, l := range log {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func states(r *Result) map[string]State {
	m := map[string]State{}
	for _, s := range r.Stages {
		m[s.Name] = s.State
	}
	return m
}

// outputLines is a view's non-empty lines: every line of it is one of the
// run's own, so an empty one is a bug and not a line.
func outputLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// reporterTo builds the reporter a run's steps print through, over the same
// writer the loop's own lines go to: the CLI points the two at one terminal,
// and these tests read one view. Colour is off and the writer is not a
// terminal, so nothing a rule would not draw reaches a buffer.
func reporterTo(out *bytes.Buffer, o report.Options) *report.Reporter {
	o.Out, o.NoColor = out, true
	return report.New(o)
}

// marks are the reporter's own markers, read from a reporter rather than
// copied: the tests below assert the loop's lines carry them, so a change to
// a mark stays a change in one place.
type marks struct{ done, unchanged, skipped, failed, left, waiting string }

func reporterMarks(t *testing.T) marks {
	t.Helper()
	probe := func(end func(*report.Step)) string {
		var b bytes.Buffer
		r := report.New(report.Options{Out: &b, NoColor: true})
		end(r.Step("probe"))
		return strings.Fields(strings.TrimSpace(b.String()))[0]
	}
	var w bytes.Buffer
	report.New(report.Options{Out: &w, NoColor: true}).Waits([]string{"probe"}, "x")
	return marks{
		done:      probe(func(s *report.Step) { s.Done("") }),
		unchanged: probe(func(s *report.Step) { s.Unchanged("") }),
		skipped:   probe(func(s *report.Step) { s.Skipped("") }),
		failed:    probe(func(s *report.Step) { s.Failed(errors.New("x"), nil) }),
		left:      probe(func(s *report.Step) { s.Left("") }),
		waiting:   strings.Fields(strings.TrimSpace(w.String()))[0],
	}
}

// steps is the run's own account in a view: the lines the reporter drew,
// which are the ones a marker starts. The plan view above them is the review
// screen and is not a step.
func (m marks) steps(view string) []string {
	var out []string
	for _, l := range outputLines(view) {
		if m.isStep(l) {
			out = append(out, l)
		}
	}
	return out
}

func (m marks) isStep(line string) bool {
	for _, mark := range []string{m.done, m.unchanged, m.skipped, m.failed, m.left, m.waiting} {
		if strings.HasPrefix(line, mark+" ") {
			return true
		}
	}
	return false
}

// line is the step line a stage's own result was printed on, or "" when the
// view has none. The stage is matched by the plain-words name its step line
// carries (DisplayName), which is what a person reads there, and whole, so a
// stage is never found by another one's prefix (installation-2 is not
// installation).
func (m marks) line(view, stage string) string {
	for _, l := range m.steps(view) {
		for _, mark := range []string{m.done, m.unchanged, m.skipped, m.failed, m.left, m.waiting} {
			rest, ok := strings.CutPrefix(l, mark+" "+DisplayName(stage))
			if ok && (rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, ":")) {
				return l
			}
		}
	}
	return ""
}

func TestStageOrderMatchesDependencies(t *testing.T) {
	names := Names()
	// Ten stages of the installation's own plus the deployed security rules
	// generation (init_rules_stage.go), the published policy node's migration
	// in place (init_policy_migrate.go), the workspace's own project's root —
	// the account and the one grant a workspace's own service reaches its
	// database with (workspace_create.go, W3) — the workspace record the
	// owner's `fugaro update` publishes (update_workspace.go / D1292), the
	// credential route a MEMBER's own update publishes per repository
	// (update_route.go, WS9/D2973), the
	// project layer and its one local file (init_layer_stage.go), the L8
	// migration of the repositories' own values into the project
	// (update_lift.go, docs/repo-override-rulings M2), the
	// checkout's own steps inside fugaro update (init_checkout_upgrade.go), the credentials service's image moving onto this release's after the policy migration (init_stages.go's newCredentialsStage), the
	// owner's own cache-price keys renamed in place (update_model_prices.go, SA4.2),
	// the login unit that runs the orchestrator daemon (init_orchestrator_stage.go,
	// O9), the copy of the installation's model keys into the credentials
	// service's bundle (update_keys.go, KS12), the legacy repo-to-image member
	// leaving the node once that service is this release's
	// (repo_images_retire.go, U1c), the required-CLI stamp raised
	// once the installation has converged (update_version_stamp.go, D3260/R1)
	// the compute backend's provisioning, and the catalog rebuild after it,
	// which a failed rebuild leaves as the only step not done.
	if len(names) != 32 {
		t.Fatalf("the design has thirty-two stages, got %v", names)
	}
	pos := map[string]int{}
	for i, n := range names {
		pos[n] = i
	}
	for _, n := range names {
		for _, d := range Needs(n) {
			p, ok := pos[d]
			if !ok || p >= pos[n] {
				t.Errorf("%s needs %s, which does not come before it", n, d)
			}
		}
	}
	// The order the dogfooding run found by hand.
	want := []string{Preflight, Project, Services, ReposMove, Installation, Firebase, Images, CatalogSubmit, Installation2, Secrets, Plugin, Repository, Rules, ModelPrices, EnginesMove, Policy, CredentialsService, CredentialsCopy, Reread, ImageMapRetire, OrchestratorGrant, VersionStamp, WorkspaceProject, Workspace, CredentialsRoute, Lift, Layer, Checkout, Unit, Compute, CatalogImages, EffortPublish}
	if !slices.Equal(names, want) {
		t.Errorf("order = %v, want %v", names, want)
	}
	// The layer is published before the checkout's images are refreshed off
	// it: the ordering test above only says the entry precedes its stage, and
	// this says the checkout stage actually carries it.
	if !slices.Contains(Needs(Checkout), Layer) {
		t.Errorf("the checkout stage does not need %s: %v; its cloud step builds this checkout's images off the project layer", Layer, Needs(Checkout))
	}
}

func TestValidateOrdersAndRejects(t *testing.T) {
	var log []string
	shuffled := fakes(&log, Secrets, Installation, Preflight)
	got, err := Validate(shuffled)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range got {
		names = append(names, s.Name())
	}
	if !slices.Equal(names, []string{Preflight, Installation, Secrets}) {
		t.Errorf("not in canonical order: %v", names)
	}
	if _, err := Validate(fakes(&log, "nonsense")); err == nil {
		t.Error("an unknown stage was accepted")
	}
	if _, err := Validate(fakes(&log, Preflight, Preflight)); err == nil {
		t.Error("a stage registered twice was accepted")
	}
}

func TestConvergeFromNothing(t *testing.T) {
	// No state, no config, nothing done: every stage applies once, in the
	// design's order, each verified before the next starts.
	var log []string
	stages := fakes(&log, Repository, Secrets, Installation2, Images, Firebase, Installation, Preflight)
	res, err := Run(context.Background(), stages, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	var applies []string
	for _, l := range log {
		if strings.HasPrefix(l, "apply ") {
			applies = append(applies, strings.TrimPrefix(l, "apply "))
		}
	}
	want := []string{Preflight, Installation, Firebase, Images, Installation2, Secrets, Repository}
	// Secrets is not covered by --yes: with a terminal it is applied with
	// Yes false, and the stage itself prompts.
	if !slices.Equal(applies, want) {
		t.Errorf("applied %v, want %v", applies, want)
	}
	for i, l := range log {
		if strings.HasPrefix(l, "apply ") && (i+1 >= len(log) || log[i+1] != "verify "+strings.TrimPrefix(l, "apply ")) {
			t.Errorf("%s is not followed by its verify: %v", l, log)
		}
	}
	if res.ExitCode() != 0 {
		t.Errorf("exit %d", res.ExitCode())
	}
	for _, s := range res.Stages {
		if s.State != Changed {
			t.Errorf("%s is %s", s.Name, s.State)
		}
	}
}

func TestRerunPlansNothing(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	for _, s := range stages {
		s.(*fake).status = Status{State: Done}
	}
	res, err := Run(context.Background(), stages, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	if n := count(log, "apply") + count(log, "plan") + count(log, "verify"); n != 0 {
		t.Errorf("a rerun with nothing to do did work: %v", log)
	}
	if res.ExitCode() != 0 {
		t.Errorf("exit %d", res.ExitCode())
	}
	for _, s := range res.Stages {
		if s.State != Done {
			t.Errorf("%s is %s, want done", s.Name, s.State)
		}
	}
}

func TestRerunReportsNoChangesPerStage(t *testing.T) {
	// A stage whose check cannot tell (it plans when applied) applies, finds
	// nothing, and is reported done with "No changes", exit 0.
	var log []string
	stages := fakes(&log, Preflight, Installation)
	stages[1].(*fake).unchanged = true
	res, err := Run(context.Background(), stages, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	got := res.Stages[1]
	if got.State != Done || got.Detail != "No changes" {
		t.Errorf("installation = %+v", got)
	}
	if res.ExitCode() != 0 {
		t.Errorf("exit %d", res.ExitCode())
	}
}

func TestStageFailureStopsLoop(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase, Images)
	stages[1].(*fake).applyErr = &StageError{Err: errors.New("terraform apply: quota exceeded\nDetails: {...}"), Fix: "raise the quota, then rerun fugaro update"}
	res, err := Run(context.Background(), stages, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode() != 2 {
		t.Errorf("exit %d, want 2", res.ExitCode())
	}
	if res.Failed == nil || res.Failed.Stage != Installation || res.Failed.Fix != "raise the quota, then rerun fugaro update" {
		t.Fatalf("failed = %+v", res.Failed)
	}
	if strings.Contains(res.Failed.Error, "\n") {
		t.Errorf("the error is not one line: %q", res.Failed.Error)
	}
	for _, l := range log {
		if strings.HasSuffix(l, " "+Firebase) && !strings.HasPrefix(l, "check") || strings.HasSuffix(l, " "+Images) && !strings.HasPrefix(l, "check") {
			t.Errorf("a stage after the failure ran: %v", log)
		}
	}
	st := states(res)
	if st[Installation] != Failed || st[Firebase] != Blocked || st[Images] != Blocked {
		t.Errorf("states %v", st)
	}
}

func TestVerifyFailureFailsStageAndStopsLoop(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[1].(*fake).verifyErr = errors.New("the bucket is not there")
	res, _ := Run(context.Background(), stages, yesOpts())
	if res.ExitCode() != 2 || res.Failed.Stage != Installation {
		t.Fatalf("%+v", res)
	}
	if count(log, "apply "+Firebase) != 0 {
		t.Error("the next stage ran before its predecessor verified")
	}
}

func TestResumeAfterFailedStage(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[1].(*fake).applyErr = errors.New("boom")
	res, _ := Run(context.Background(), stages, yesOpts())
	if res.ExitCode() != 2 {
		t.Fatalf("exit %d", res.ExitCode())
	}
	// The user fixes it and reruns: what was done is done, the rest runs.
	log = nil
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).applyErr = nil
	res, _ = Run(context.Background(), stages, yesOpts())
	if res.ExitCode() != 0 {
		t.Fatalf("exit %d: %+v", res.ExitCode(), res.Failed)
	}
	if count(log, "apply "+Preflight) != 0 || count(log, "apply "+Installation) != 1 || count(log, "apply "+Firebase) != 1 {
		t.Errorf("resume did the wrong work: %v", log)
	}
}

func TestBlockedOnUserStopsWithLeftForYou(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Secrets, Repository)
	stages[2].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Secrets, Kind: LeftPrompt, Text: "run fugaro update in your terminal: github-app-key, claude-oauth-token (hidden prompts)"}}
	res, _ := Run(context.Background(), stages, yesOpts())
	if len(res.Left) != 1 || res.Left[0].Stage != Secrets || res.Left[0].Kind != LeftPrompt {
		t.Fatalf("left = %+v", res.Left)
	}
	if st := states(res); st[Secrets] != NeedsYou || st[Repository] != Blocked || st[Installation] != Changed {
		t.Errorf("states %v", st)
	}
	if count(log, "apply "+Repository) != 0 {
		t.Error("the stage after needs-you ran")
	}
	if res.ExitCode() != 1 {
		t.Errorf("exit %d: an incomplete converge must not look finished to a script", res.ExitCode())
	}
}

func TestNoApplyWithoutConfirmation(t *testing.T) {
	// Not a terminal, no --yes, not --non-interactive: nothing is applied,
	// and the refusal names the way out.
	var log []string
	stages := fakes(&log, Preflight, Installation)
	_, err := Run(context.Background(), stages, Options{Out: &bytes.Buffer{}})
	var nt *NoTerminalError
	if !errors.As(err, &nt) {
		t.Fatalf("err = %v", err)
	}
	if nt.Stage != Preflight && nt.Stage != Installation {
		t.Errorf("stage %q", nt.Stage)
	}
	if !strings.Contains(err.Error(), "terminal") || strings.Contains(err.Error(), "\n") {
		t.Errorf("message %q", err)
	}
	if count(log, "apply") != 0 {
		t.Errorf("applied without a confirmation: %v", log)
	}
}

func TestNoTerminalRefusesToPrompt(t *testing.T) {
	// With a terminal nothing is refused; without one the stage is never
	// given the chance to prompt.
	var log []string
	f := &fake{name: Installation, log: &log}
	_, err := Run(context.Background(), []Stage{f}, Options{Out: &bytes.Buffer{}, Terminal: false})
	if err == nil || f.gotEnv != nil {
		t.Fatalf("err=%v env=%v", err, f.gotEnv)
	}
	f2 := &fake{name: Installation, log: &log}
	if _, err := Run(context.Background(), []Stage{f2}, Options{Out: &bytes.Buffer{}, Terminal: true}); err != nil {
		t.Fatal(err)
	}
	if f2.gotEnv == nil || !f2.gotEnv.Interactive || f2.gotEnv.Yes {
		t.Errorf("env %+v: a terminal run lets the stage prompt, and --yes was not given", f2.gotEnv)
	}
}

func TestNonInteractiveWithoutYesIsPlanOnly(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation)
	res, err := Run(context.Background(), stages, Options{NonInteractive: true, Terminal: true, Out: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	if count(log, "apply") != 0 || !res.PlanOnly || res.Note == "" {
		t.Errorf("apply without --yes under --non-interactive: log=%v planOnly=%v note=%q", log, res.PlanOnly, res.Note)
	}
	if res.ExitCode() != 0 {
		t.Errorf("exit %d", res.ExitCode())
	}
}

func TestNonInteractiveNeverPrompts(t *testing.T) {
	var log []string
	f := &fake{name: Installation, log: &log}
	opts := Options{NonInteractive: true, Yes: true, Terminal: true, Out: &bytes.Buffer{}}
	if _, err := Run(context.Background(), []Stage{f}, opts); err != nil {
		t.Fatal(err)
	}
	if f.gotEnv == nil || f.gotEnv.Interactive {
		t.Errorf("env %+v: --non-interactive must tell the stage it may not prompt", f.gotEnv)
	}
}

func TestNonInteractiveListsAllMissingFlags(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[1].(*fake).missing = []string{"--gcp-project (the GCP project ID)", "--region"}
	stages[2].(*fake).missing = []string{"--firebase-project (the Firebase project)"}
	_, err := Run(context.Background(), stages, Options{NonInteractive: true, Yes: true, Out: &bytes.Buffer{}})
	var mi *MissingInputsError
	if !errors.As(err, &mi) {
		t.Fatalf("err = %v", err)
	}
	if len(mi.Flags) != 3 {
		t.Errorf("flags %v", mi.Flags)
	}
	for _, f := range []string{"--gcp-project", "--region", "--firebase-project"} {
		if !strings.Contains(err.Error(), f) {
			t.Errorf("%q missing from %q", f, err)
		}
	}
	if len(log) != 0 {
		t.Errorf("a stage ran before the missing flags were reported: %v", log)
	}
	// Interactive runs do not refuse: the stages prompt for their inputs.
	if _, err := Run(context.Background(), stages, Options{Yes: true, Terminal: true, Out: &bytes.Buffer{}}); err != nil {
		t.Errorf("interactive: %v", err)
	}
}

func TestPlanOnlyChangesNothing(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).planSummary = "14 to create, 0 to change, 0 to delete"
	opts := yesOpts()
	opts.PlanOnly = true
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	if count(log, "apply") != 0 || count(log, "verify") != 0 {
		t.Errorf("--plan-only changed something: %v", log)
	}
	// Only the stage that can be planned now is planned; the one after it
	// says it plans after.
	if count(log, "plan "+Installation) != 1 || count(log, "plan "+Firebase) != 0 {
		t.Errorf("plans: %v", log)
	}
	if res.Stages[1].Detail != "14 to create, 0 to change, 0 to delete" || res.Stages[1].State != Todo {
		t.Errorf("installation %+v", res.Stages[1])
	}
	if res.Stages[2].State != Todo || res.Stages[2].After != Installation {
		t.Errorf("firebase %+v", res.Stages[2])
	}
	if res.ExitCode() != 0 || !res.PlanOnly {
		t.Errorf("exit %d planonly %v", res.ExitCode(), res.PlanOnly)
	}
}

func TestYesDoesNotCoverCreateOrBilling(t *testing.T) {
	// The project stage (creation, billing) and the secrets stage are never
	// given --yes: in a terminal they are applied with Yes false so they
	// prompt; without one they are never applied, they are left for you.
	for _, name := range []string{Project, Secrets} {
		var log []string
		f := &fake{name: name, log: &log, left: Left{Stage: name, Kind: LeftCommand, Text: "fugaro setup --create-project --gcp-project ID"}}
		opts := Options{Yes: true, Terminal: true, Out: &bytes.Buffer{}}
		if _, err := Run(context.Background(), []Stage{f}, opts); err != nil {
			t.Fatal(err)
		}
		if f.gotEnv == nil || f.gotEnv.Yes {
			t.Errorf("%s: --yes reached the stage: %+v", name, f.gotEnv)
		}

		log = nil
		f = &fake{name: name, log: &log, left: Left{Stage: name, Kind: LeftCommand, Text: "fugaro setup --create-project --gcp-project ID"}}
		opts = Options{Yes: true, NonInteractive: true, Terminal: true, Out: &bytes.Buffer{}}
		res, err := Run(context.Background(), []Stage{f}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if f.gotEnv != nil || count(log, "apply") != 0 {
			t.Errorf("%s: applied under --yes --non-interactive: %v", name, log)
		}
		if len(res.Left) != 1 || res.Left[0].Stage != name || res.ExitCode() != 1 {
			t.Errorf("%s: left %+v exit %d", name, res.Left, res.ExitCode())
		}

		// No terminal at all, --yes given: still never applied.
		log = nil
		f = &fake{name: name, log: &log}
		res, err = Run(context.Background(), []Stage{f}, Options{Yes: true, Out: &bytes.Buffer{}})
		if err != nil {
			t.Fatal(err)
		}
		if f.gotEnv != nil || len(res.Left) != 1 {
			t.Errorf("%s: no terminal: env %v left %v", name, f.gotEnv, res.Left)
		}
	}
	// A stage --yes does cover gets it.
	var log []string
	f := &fake{name: Installation, log: &log}
	Run(context.Background(), []Stage{f}, yesOpts())
	if f.gotEnv == nil || !f.gotEnv.Yes {
		t.Errorf("installation did not get --yes: %+v", f.gotEnv)
	}
}

func TestStageDecliningIsNotAFailure(t *testing.T) {
	// A stage that asks and is not answered (the typed name was wrong) stops
	// the loop with what to do, and the rest is blocked.
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[1].(*fake).applyErr = &NeedsYouError{Left: Left{Stage: Installation, Kind: LeftPrompt, Text: "rerun fugaro setup and type the project's name"}}
	res, _ := Run(context.Background(), stages, yesOpts())
	if res.Failed != nil || res.ExitCode() != 1 || len(res.Left) != 1 {
		t.Errorf("%+v exit %d", res, res.ExitCode())
	}
	if states(res)[Firebase] != Blocked {
		t.Error("firebase ran or is not blocked")
	}
}

func TestPredecessorNeedsYouBlocksApply(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation)
	stages[0].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Preflight, Kind: LeftCommand, Text: "unset GOOGLE_PROJECT"}}
	opts := yesOpts()
	Run(context.Background(), stages, opts)
	if count(log, "apply") != 0 || count(log, "check "+Installation) > 1 {
		t.Errorf("%v", log)
	}
}

func TestSkippedPredecessorDoesNotBlock(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Firebase, Repository)
	stages[1].(*fake).status = Status{State: Skipped, Detail: "no --firebase-project given"}
	stages[2].(*fake).status = Status{State: Skipped, Detail: "no fugaro.yaml on the default branch"}
	res, _ := Run(context.Background(), stages, yesOpts())
	if res.ExitCode() != 0 || states(res)[Repository] != Skipped {
		t.Errorf("%+v", res)
	}
}

func TestOutputsContainNoSecretValues(t *testing.T) {
	const secret = "s3cr3t-value-XYZ"
	var log []string
	stages := fakes(&log, Preflight, Installation, Secrets)
	stages[1].(*fake).applyErr = fmt.Errorf("apply failed using token %s\nmore", secret)
	var out bytes.Buffer
	opts := Options{Yes: true, Terminal: true, Out: &out, Redact: []string{secret}}
	res, _ := Run(context.Background(), stages, opts)
	js, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), secret) || strings.Contains(string(js), secret) || strings.Contains(res.Failed.Error, secret) {
		t.Errorf("a secret value reached the output:\n%s\n%s", out.String(), js)
	}
}

func TestProgramNameIsRedacted(t *testing.T) {
	// The caller's Program reaches the header, both fix texts, the human
	// account and --json, so it goes through the same redaction every other
	// line does: a value the process holds is not printed because a caller
	// put it in the name of the program.
	const secret = "s3cr3t-in-program"
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight)
	stages[0].(*fake).applyErr = errors.New("boom")
	res, err := Run(context.Background(), stages, Options{Yes: true, Terminal: true, Out: &out,
		Program: "fugaro run " + secret, Project: "aurora", Redact: []string{secret}})
	if err != nil {
		t.Fatal(err)
	}
	js, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), secret) || strings.Contains(string(js), secret) || strings.Contains(res.Failed.Fix, secret) {
		t.Errorf("a held value reached the output through Program:\n%s\n%s", out.String(), js)
	}
	if !strings.Contains(out.String(), "fugaro run [redacted]") {
		t.Errorf("the program name was dropped rather than redacted:\n%s", out.String())
	}
}

func TestLeftTextIsOneLine(t *testing.T) {
	var log []string
	stages := fakes(&log, Secrets)
	stages[0].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Secrets, Kind: LeftCommand, Text: "fugaro secrets set a \\\n  --file x\nsecond"}}
	res, _ := Run(context.Background(), stages, yesOpts())
	if strings.ContainsAny(res.Left[0].Text, "\n\\") {
		t.Errorf("left text %q", res.Left[0].Text)
	}
}

// TestALeftForYouStepAlwaysSaysWhy: a step left for the person by a stage that
// stopped at its check prints the reason it was not done on the line under it,
// and a stage that names only the command it leaves gets one from the check's
// own detail (Left.Why, filled at the loop's single choke point).
//
// The catalog step is what made this a rule rather than a courtesy: the owner's
// 0.26.0 update ended on "run fugaro image build go, then fugaro update again"
// with the run's own refusal of that entry's definition nowhere in the step.
// The stage's detail is what the reader acts on, and the line the stage printed
// in flight is gone from the log and from --json — the two views a reader who
// was not at the terminal has.
//
// The reason is not printed twice: a stage whose detail IS the step's own line
// — the input phase's wizard answers a stop with its question as both
// (wizardStage.Check) — leaves a step that carries none. The step a stage
// leaves after applying work is the other half of the rule, and
// TestAnAppliedStagesSuccessLineIsNotAStepsWhy is where it is pinned.
func TestALeftForYouStepAlwaysSaysWhy(t *testing.T) {
	const reason = "server: NOT rebuilt: the catalog entry server: line 31 of its Dockerfile asks for a secret; remove it"
	for _, tc := range []struct {
		name string
		// left is the step the stage hands back, without a reason of its own in
		// the first case and with one in the second.
		left Left
		// detail is the stage's own line: the reason in the first two cases, and
		// the step's own sentence in the third.
		detail string
		// want is the reason the step carries, "" for the step that has none.
		want string
	}{
		{"the stage's own detail", Left{Kind: LeftCommand, Text: "fugaro image build server"}, reason, reason},
		{"the step's own reason", Left{Kind: LeftCommand, Text: "fugaro image build server", Why: "the lease had no room"}, reason, "the lease had no room"},
		{"a detail that is the step's own line", Left{Kind: LeftCommand, Text: "pass --gcp-project"}, "pass --gcp-project", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			var out bytes.Buffer
			f := &fake{name: Images, log: &log, status: Status{State: NeedsYou, Detail: tc.detail, Left: &tc.left}}
			res, err := Run(context.Background(), []Stage{f}, Options{Out: &out, Yes: true})
			if err != nil || res.ExitCode() != 1 || len(res.Left) != 1 {
				t.Fatalf("err %v exit %d res %+v", err, res.ExitCode(), res)
			}
			if got := res.Left[0].Why; got != tc.want {
				t.Errorf("the step's reason is %q, want %q", got, tc.want)
			}
			lines := strings.Split(out.String(), "\n")
			i := slices.IndexFunc(lines, func(l string) bool {
				return strings.HasPrefix(l, "left for you ("+Images+", "+string(LeftCommand)+"): ")
			})
			if i < 0 {
				t.Fatalf("the run printed no step for the person:\n%s", out.String())
			}
			if tc.want == "" {
				// Nothing to print under it, and above all not the step's own
				// line a second time.
				if dup := lines[i] + "\n    " + tc.left.Text; strings.Contains(out.String(), dup) {
					t.Errorf("the step's own line is printed twice:\n%s", out.String())
				}
				return
			}
			if i+1 >= len(lines) || strings.TrimSpace(lines[i+1]) != tc.want {
				t.Errorf("the reason is not the line under the step, want %q:\n%s", tc.want, out.String())
			}
		})
	}
}

// TestAnAppliedStagesSuccessLineIsNotAStepsWhy: a stage that applied work and
// also left a step for the person says a success line in its detail — "No
// changes", "applied", the version it installed — and a success line is not
// why the step was left.
//
// The checkout stage in a coding agent's session and the plugin stage's pin
// step are the two that do this, and before this the run printed that line
// under the step as its reason and --json carried it as `why`: a reader was
// told the checkout stage's "No changes" was why a step about the plugin's
// pin was theirs. Such a step carries a reason only where the stage sets one
// itself, which is what the images stage's catalog half does
// (TestUpdateNamesTheStaleCatalogImageOfAnotherCheckout).
func TestAnAppliedStagesSuccessLineIsNotAStepsWhy(t *testing.T) {
	for _, detail := range []string{"applied", "No changes", "installed v0.26.0 for this machine"} {
		t.Run(detail, func(t *testing.T) {
			var log []string
			var out bytes.Buffer
			left := Left{Kind: LeftCommand, Text: "fugaro image build server"}
			f := &fake{name: Images, log: &log, outDetail: detail, outLeft: &left}
			res, err := Run(context.Background(), []Stage{f}, Options{Out: &out, Yes: true})
			if err != nil || res.ExitCode() != 1 || len(res.Left) != 1 {
				t.Fatalf("err %v exit %d res %+v", err, res.ExitCode(), res)
			}
			if got := res.Left[0].Why; got != "" {
				t.Errorf("the step's reason is %q, want none: %q is the stage's success line", got, detail)
			}
			if block := "left for you (" + Images + ", " + string(LeftCommand) + "): " + left.Text + "\n    " + detail; strings.Contains(out.String(), block) {
				t.Errorf("the stage's success line is printed as the step's reason:\n%s", out.String())
			}
		})
	}
}

func TestJSONIsStable(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Secrets)
	stages[0].(*fake).status = Status{State: Done}
	stages[2].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Secrets, Kind: LeftPrompt, Text: "run fugaro update in your terminal"}}
	opts := yesOpts()
	opts.Project, opts.GCPProject, opts.Region = "aurora", "aurora-prod", "us-east5"
	// A still clock: the stage durations are the test's to set, and a zero
	// duration is dropped (DurationMS, omitempty) so the document is the one
	// it always was.
	opts.Now = func() time.Time { return time.Unix(0, 0) }
	res, _ := Run(context.Background(), stages, opts)
	got, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "project": "aurora",
  "gcp_project": "aurora-prod",
  "region": "us-east5",
  "plan_only": false,
  "stages": [
    {
      "name": "preflight",
      "state": "done"
    },
    {
      "name": "installation",
      "state": "changed",
      "detail": "applied"
    },
    {
      "name": "secrets",
      "state": "needs-you"
    }
  ],
  "left_for_you": [
    {
      "stage": "secrets",
      "kind": "prompt",
      "text": "run fugaro update in your terminal"
    }
  ]
}
`
	if string(got) != want {
		t.Errorf("json:\n%s\nwant:\n%s", got, want)
	}
	// left_for_you is an array even when empty.
	log = nil
	res, _ = Run(context.Background(), fakes(&log, Preflight), yesOpts())
	js, _ := res.JSON()
	var m map[string]any
	if err := json.Unmarshal(js, &m); err != nil {
		t.Fatal(err)
	}
	if l, ok := m["left_for_you"].([]any); !ok || len(l) != 0 {
		t.Errorf("left_for_you = %v", m["left_for_you"])
	}
}

// TestStageDurationIsMeasured: a stage's turn is timed and the result carries
// how long it took as duration_ms, so a reader of --json can see which stage
// the run spent its time on. The clock is the test's, so the figure is the
// test's to set rather than the machine's.
func TestStageDurationIsMeasured(t *testing.T) {
	var log []string
	base := time.Unix(0, 0)
	var mu sync.Mutex
	calls := 0
	opts := yesOpts()
	opts.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return base.Add(time.Duration(calls) * 2 * time.Second)
	}
	res, err := Run(context.Background(), fakes(&log, Installation), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stages) != 1 || res.Stages[0].DurationMS != 2000 {
		t.Fatalf("stages = %+v, want one carrying duration_ms 2000", res.Stages)
	}
	js, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), `"duration_ms": 2000`) {
		t.Errorf("json carries no duration_ms:\n%s", js)
	}
}

func TestPlanViewIsHonestAboutDependents(t *testing.T) {
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).planSummary = "14 to create"
	opts := Options{PlanOnly: true, Out: &out, Project: "aurora", GCPProject: "aurora-prod", Region: "us-east5"}
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"fugaro: project aurora (GCP aurora-prod, us-east5)", "done", "will do", "installation", "14 to create", "after installation"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q not in the view:\n%s", want, out.String())
		}
	}
}

func TestLoopNamesTheCallerProgram(t *testing.T) {
	// The loop is behind both front doors and cannot know which one is
	// running (O2): the view's header, the result line and both fix texts
	// name the caller's Program, and the loop names no command of its own.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	stages[1].(*fake).applyErr = errors.New("terraform apply: quota exceeded")
	opts := Options{Yes: true, Terminal: true, Out: &out, Program: "fugaro update",
		Project: "aurora", GCPProject: "aurora-prod", Region: "us-east5"}
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "fugaro update: project aurora (GCP aurora-prod, us-east5)") {
		t.Errorf("the view does not name the caller's program:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "fugaro update: result") {
		t.Errorf("the result line does not name the caller's program:\n%s", out.String())
	}
	if res.Failed == nil || res.Failed.Fix != "fix what the error says and rerun fugaro update: it resumes at "+Installation {
		t.Errorf("the failure's fix does not name the caller's program: %+v", res.Failed)
	}
	// A cancelled run is a failure as well, and its fix names it too.
	out.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = Run(ctx, fakes(&log, Preflight), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil || res.Failed.Fix != "rerun fugaro update: it resumes at "+Preflight {
		t.Errorf("the cancelled run's fix does not name the caller's program: %+v", res.Failed)
	}
}

func TestLoopDefaultProgramIsUnchanged(t *testing.T) {
	// A caller that names no program gets the program alone: the loop must
	// not invent a verb it cannot know (O2), and a caller that forgets the
	// field is not silently given the wrong one.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight)
	stages[0].(*fake).applyErr = errors.New("boom")
	res, err := Run(context.Background(), stages, Options{Yes: true, Terminal: true, Out: &out,
		Project: "aurora", GCPProject: "aurora-prod", Region: "us-east5"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"fugaro: project aurora (GCP aurora-prod, us-east5)", "fugaro: result"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q not in the default program's view:\n%s", want, out.String())
		}
	}
	if res.Failed == nil || res.Failed.Fix != "fix what the error says and rerun fugaro: it resumes at "+Preflight {
		t.Errorf("the default program's failure fix: %+v", res.Failed)
	}
}

func TestCheckErrorFailsStage(t *testing.T) {
	var log []string
	f := &fake{name: Preflight, log: &log}
	g := &checkErr{fake: f}
	res, _ := Run(context.Background(), []Stage{g, &fake{name: Installation, log: &log}}, yesOpts())
	if res.ExitCode() != 2 || res.Failed.Stage != Preflight || count(log, "apply") != 0 {
		t.Errorf("%+v %v", res.Failed, log)
	}
}

type checkErr struct{ *fake }

func (c *checkErr) Check(context.Context) (Status, error) { return Status{}, errors.New("cannot read") }

type selfConfirming struct{ *fake }

func (selfConfirming) SelfConfirming() {}

func TestSelfConfirmingStageRefusesItself(t *testing.T) {
	// An engine that shows its plan and refuses without a terminal is let
	// run (so the plan is shown); the loop does not confirm for it.
	var log []string
	f := selfConfirming{&fake{name: Installation, log: &log}}
	if _, err := Run(context.Background(), []Stage{f}, Options{Out: &bytes.Buffer{}}); err != nil {
		t.Fatal(err)
	}
	if f.gotEnv == nil || f.gotEnv.Yes || f.gotEnv.Interactive {
		t.Errorf("env %+v", f.gotEnv)
	}
	// A stage --yes does not cover cannot use this: never run without a terminal.
	g := selfConfirming{&fake{name: Secrets, log: &log}}
	res, _ := Run(context.Background(), []Stage{g}, Options{Out: &bytes.Buffer{}})
	if g.gotEnv != nil || len(res.Left) != 1 {
		t.Errorf("secrets ran without a terminal: %+v", g.gotEnv)
	}
}

func TestPlanOnlyEmptyPlanIsDone(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).planEmpty = true
	opts := yesOpts()
	opts.PlanOnly = true
	res, _ := Run(context.Background(), stages, opts)
	if res.Stages[1].State != Done || res.Stages[1].Detail != "No changes" {
		t.Errorf("installation %+v", res.Stages[1])
	}
	// Nothing waits for it: the next stage is the one planned.
	if count(log, "plan "+Firebase) != 1 || res.Stages[2].After != "" {
		t.Errorf("firebase %+v, log %v", res.Stages[2], log)
	}
}

func TestValidateRejectsNilStage(t *testing.T) {
	if _, err := Validate([]Stage{nil}); err == nil {
		t.Error("a nil stage was accepted")
	}
}

func TestPanickingStageFailsInsteadOfCrashing(t *testing.T) {
	var log []string
	f := &panicky{fake: &fake{name: Installation, log: &log}}
	res, err := Run(context.Background(), []Stage{f, &fake{name: Firebase, log: &log}}, yesOpts())
	if err != nil || res.Failed == nil || res.Failed.Stage != Installation || !strings.Contains(res.Failed.Error, "panicked") {
		t.Fatalf("%v %+v", err, res.Failed)
	}
	if count(log, "apply "+Firebase) != 0 {
		t.Error("the stage after a panic ran")
	}
}

type panicky struct{ *fake }

func (panicky) Apply(context.Context, Env) (Outcome, error) { panic("boom") }

func TestCheckMayNotReturnChangedFailedOrUnknown(t *testing.T) {
	for _, st := range []State{Changed, Failed, "", "weird"} {
		var log []string
		f := &fake{name: Installation, log: &log}
		g := &stateStage{fake: f, st: st}
		res, err := Run(context.Background(), []Stage{g}, yesOpts())
		if err != nil || res.Failed == nil || !strings.Contains(res.Failed.Error, "Check returned the state") || count(log, "apply") != 0 {
			t.Errorf("state %q: %v %+v %v", st, err, res.Failed, log)
		}
	}
}

type stateStage struct {
	*fake
	st State
}

func (s *stateStage) Check(context.Context) (Status, error) { return Status{State: s.st}, nil }

func TestCancelledContextStopsWithAClearResult(t *testing.T) {
	var log []string
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, fakes(&log, Preflight, Installation), yesOpts())
	if err != nil || res.Failed == nil || !strings.Contains(res.Failed.Error, "cancelled") || count(log, "apply") != 0 {
		t.Fatalf("%v %+v %v", err, res.Failed, log)
	}
}

func TestBlockedStageHoldsBackLaterPlans(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).status = Status{State: Blocked, Detail: "waits for the API"}
	opts := yesOpts()
	opts.PlanOnly = true
	res, _ := Run(context.Background(), stages, opts)
	if count(log, "plan") != 0 || res.Stages[2].After != Installation {
		t.Errorf("planned past a blocked stage: %v %+v", log, res.Stages[2])
	}
}

func TestNoTerminalComesWithThePartialResult(t *testing.T) {
	var log []string
	res, err := Run(context.Background(), fakes(&log, Preflight), Options{Out: &bytes.Buffer{}})
	var nt *NoTerminalError
	if !errors.As(err, &nt) || res == nil || len(res.Stages) != 0 && res.Failed != nil {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestOneLineStripsEscapesAndBlankLead(t *testing.T) {
	got := oneLine("\n\n  \x1b]0;pwned\x07oops \x1b[31mred\x1b[0m\x9b\nsecond")
	if strings.ContainsAny(got, "\x1b\x07\x9b\n") || !strings.HasPrefix(got, "]0;pwnedoops") {
		t.Errorf("%q", got)
	}
	if got := oneLine("\n\nreal line\nnext"); got != "real line" {
		t.Errorf("%q", got)
	}
}

func TestCauseIsRedactedButKeepsItsType(t *testing.T) {
	const secret = "tok-123"
	var log []string
	f := &fake{name: Installation, log: &log, applyErr: &StageError{Err: errors.New("bad " + secret)}}
	res, _ := Run(context.Background(), []Stage{f}, Options{Yes: true, Terminal: true, Out: &bytes.Buffer{}, Redact: []string{secret}})
	if strings.Contains(res.Cause.Error(), secret) {
		t.Errorf("the cause carries the secret: %v", res.Cause)
	}
	var se *StageError
	if !errors.As(res.Cause, &se) {
		t.Error("the cause lost its type")
	}
}

// The conditions of a run, as the matrix names them.
type mode struct {
	name string
	opts Options
}

func modes() []mode {
	out := func() io.Writer { return &bytes.Buffer{} }
	return []mode{
		{"a run that carries its own answer", Options{Yes: true, Terminal: true, Out: out()}},
		{"a run that never prompts", Options{NonInteractive: true, Terminal: true, Out: out()}},
		{"a run that never prompts and carries its own answer", Options{NonInteractive: true, Yes: true, Terminal: true, Out: out()}},
		{"--json", Options{JSON: true, Terminal: true, Out: out()}},
		{"--json, a run that carries its own answer", Options{JSON: true, Yes: true, Terminal: true, Out: out()}},
		{"no terminal", Options{Out: out()}},
		{"no terminal, a run that carries its own answer", Options{Yes: true, Out: out()}},
		{"agent env", Options{Terminal: true, Agent: "CLAUDECODE", Out: out()}},
		{"agent env, a run that carries its own answer", Options{Yes: true, Terminal: true, Agent: "CLAUDECODE", Out: out()}},
		{"agent env, a run that carries its own answer and never prompts", Options{Yes: true, NonInteractive: true, Terminal: true, Agent: "CLAUDECODE", Out: out()}},
		{"terminal", Options{Terminal: true, Out: out()}},
	}
}

// selfStage is an engine-like stage: it is let run without a terminal and
// refuses itself unless it carries its own answer or may prompt.
type selfStage struct {
	*fake
	refused bool
}

func (*selfStage) SelfConfirming() {}
func (s *selfStage) Apply(ctx context.Context, env Env) (Outcome, error) {
	if !env.Yes && !env.Interactive {
		s.refused = true
		return Outcome{}, errors.New("needs a terminal or --yes")
	}
	return s.fake.Apply(ctx, env)
}

// TestApplyMatrix: every stage in every mode, and what could apply. The
// truth the help and docs/gcp-setup.md state: --yes covers every stage but the
// project, billing and the secrets; --non-interactive alone only plans; a
// coding agent's environment applies nothing at all, whatever flags it passes.
func TestApplyMatrix(t *testing.T) {
	for _, name := range Names() {
		for _, m := range modes() {
			t.Run(name+"/"+m.name, func(t *testing.T) {
				var log []string
				f := &selfStage{fake: &fake{name: name, log: &log}}
				var st Stage = f
				if !YesCovers(name) {
					st = f.fake // never self-confirming: a stage --yes does not cover
				}
				res, _ := Run(context.Background(), []Stage{st}, m.opts)
				applied := count(log, "apply") > 0
				var want bool
				switch {
				case m.opts.Agent != "":
					want = false
				case !YesCovers(name):
					// A typed confirmation at a real terminal: never --yes (the
					// stage is told it was not given), --non-interactive, --json or a pipe.
					want = m.opts.Terminal && !m.opts.NonInteractive && !m.opts.JSON
				case m.opts.Yes:
					want = true
				case m.opts.NonInteractive:
					want = false // only plans
				default:
					want = m.opts.Terminal // typed at the terminal, else refused
				}
				if applied != want {
					t.Fatalf("applied=%v want %v (log %v, result %+v)", applied, want, log, res)
				}
				if m.opts.Agent != "" {
					if res == nil || res.ExitCode() == 0 && !m.opts.PlanOnly {
						t.Fatalf("an agent's run applied nothing and reported success: %+v", res)
					}
					for _, lf := range res.Left {
						if strings.Contains(lf.Text, "--yes") || slices.ContainsFunc(lf.Commands, func(c string) bool { return strings.Contains(c, "--yes") }) {
							t.Errorf("an agent session was told to pass --yes: %+v", lf)
						}
					}
				}
			})
		}
	}
}

func TestAgentEnvLeavesTheOneLineTypedRoute(t *testing.T) {
	var log []string
	f := &fake{name: Installation, log: &log}
	res, err := Run(context.Background(), []Stage{f}, Options{Yes: true, Terminal: true, Agent: "CLAUDECODE", Out: &bytes.Buffer{}})
	if err != nil {
		t.Fatal(err)
	}
	if count(log, "apply") != 0 || len(res.Left) != 1 || res.ExitCode() != 1 {
		t.Fatalf("log %v left %+v exit %d", log, res.Left, res.ExitCode())
	}
	var detail string
	for _, s := range res.Stages {
		if s.Name == Installation {
			detail = s.Detail
		}
	}
	for _, want := range []string{"your own terminal window", "not through a coding agent", "CLAUDECODE"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail %q lacks %q", detail, want)
		}
	}
}

func TestAgentEnvStillPlans(t *testing.T) {
	var log []string
	f := &fake{name: Installation, log: &log, planSummary: "2 to create"}
	res, err := Run(context.Background(), []Stage{f}, Options{PlanOnly: true, Terminal: true, Agent: "CLAUDECODE", Out: &bytes.Buffer{}})
	if err != nil || count(log, "apply") != 0 || count(log, "plan") != 1 || res.ExitCode() != 0 {
		t.Fatalf("err %v log %v exit %d", err, log, res.ExitCode())
	}
}

func TestAgentEnvAnEmptyEnginePlanIsDone(t *testing.T) {
	// A converged installation is "No changes" for an agent too: the stage
	// plans (read-only) and finds nothing to apply.
	var log []string
	f := &selfStage{fake: &fake{name: Installation, log: &log, planEmpty: true}}
	res, err := Run(context.Background(), []Stage{f}, Options{Yes: true, Terminal: true, Agent: "CLAUDECODE", Out: &bytes.Buffer{}})
	if err != nil || count(log, "apply") != 0 || res.ExitCode() != 0 {
		t.Fatalf("err %v log %v res %+v", err, log, res)
	}
	if states(res)[Installation] != Done {
		t.Errorf("states %v", states(res))
	}
}

// localStage is a stage whose writes are all on this machine (LocalUnderAgent).
type localStage struct{ *fake }

func (*localStage) LocalUnderAgent() {}

// A LocalUnderAgent stage is the one thing that applies in a coding agent's
// session: its own writes are local, so the marker does not stop them, and the
// refusal of what reaches outside stays the stage's (an AgentError from it is
// the same needs-you).
func TestLocalUnderAgentStageAppliesInAnAgentSession(t *testing.T) {
	var log []string
	f := &localStage{fake: &fake{name: Installation, log: &log}}
	opts := Options{Yes: true, Terminal: true, Agent: "CLAUDECODE", Out: &bytes.Buffer{}}
	res, err := Run(context.Background(), []Stage{f}, opts)
	if err != nil || res.Failed != nil {
		t.Fatalf("err %v res %+v", err, res)
	}
	if count(log, "apply") != 1 || states(res)[Installation] != Changed {
		t.Errorf("it did not apply: log %v states %v", log, states(res))
	}

	// A refusal from inside it (its cloud half) is needs-you, not a failure,
	// and nothing else runs.
	var log2 []string
	g := &localStage{fake: &fake{name: Installation, log: &log2, applyErr: &AgentError{Marker: "CLAUDECODE"}}}
	res, err = Run(context.Background(), []Stage{g}, opts)
	if err != nil || res.Failed != nil || len(res.Left) != 1 || res.ExitCode() != 1 {
		t.Fatalf("err %v res %+v", err, res)
	}
	if !strings.Contains(res.Stages[0].Detail, "coding agent") {
		t.Errorf("the refusal's own words are missing: %+v", res.Stages[0])
	}

	// The same stage without a marker takes the ordinary path.
	var log3 []string
	h := &localStage{fake: &fake{name: Installation, log: &log3}}
	res, err = Run(context.Background(), []Stage{h}, yesOpts())
	if err != nil || count(log3, "apply") != 1 {
		t.Fatalf("err %v log %v", err, log3)
	}
}

func TestAgentErrorFromAStageIsNeedsYou(t *testing.T) {
	// A refusal inside an engine (its confirmation) is the same needs-you.
	var log []string
	f := &fake{name: Installation, log: &log, applyErr: &AgentError{Marker: "CURSOR_AGENT"}}
	res, err := Run(context.Background(), []Stage{f}, Options{Yes: true, Terminal: true, Out: &bytes.Buffer{}})
	if err != nil || res.Failed != nil || len(res.Left) != 1 {
		t.Fatalf("err %v res %+v", err, res)
	}
}

// What a step the managed gate did not admit leaves the user is decided by
// WHAT refused it (GateRefusal), and the three answers are three sentences
// about three different situations. A plan the gate's own rules would not
// admit is nobody's to type past, so the stage's Left — which asks this reader
// to type the project's name at a prompt that does not come, in a run already
// stopped in the gate's sentence — is the one thing it must not print (the
// deadlock CV1 is about: every new repository of the project blocked behind a
// confirmation nobody can answer). A step the gate never reached a verdict on
// says so rather than blaming a cover that read nothing. And a step no plan
// gate judges at all (D1026) is the OWNER's own to run: that one keeps
// the stage's Left, because "the one command the owner runs themselves" is
// what spec §4.3 requires of a refusal and the whole of what an agent's report
// to its owner is for.
//
// Both sessions the gate is asked in are driven, because they are two paths to
// the same Left: a coding agent's session (agentStage) and the owner's own
// terminal (the ruling of 2026-11-01). The control beside them is the other
// half of the rule — a step that is genuinely the user's (a NeedsYouError with
// a prompt) keeps the stage's own text, its kind and its command, so a change
// that turned every left into a refusal fails here too.
func TestARefusedStepIsNeverTheStagesOwnPrompt(t *testing.T) {
	const reason = `the managed gate did not admit this step: nothing is written here (D1012) — refused by cover: module.installation.google_storage_bucket_iam_member.catalog_check_records["acme-app-1"]`
	gate := func(string) bool { return true }
	// The stage hands over the two things a refusal has to sort between: a
	// prompt, which asks the reader for a confirmation the gate has already
	// replaced, and a command, which is the owner's own to run.
	promptLeft := Left{Kind: LeftPrompt, Text: "type the project's name to apply", Commands: []string{"fugaro update"}}
	commandLeft := Left{Kind: LeftCommand, Text: "fugaro update"}
	shared := []string{reason, "Nothing here is yours to type or to run"}
	shapes := []struct {
		what    string
		refusal GateRefusal
		left    Left
		// wantKind is the kind of the left-for-you the refusal leaves, and
		// wantText the refusal's own words when it has any ("" is the stage's
		// Left, verbatim).
		wantKind LeftKind
		wantText []string
		// notText is what this shape must not say: a claim that does not hold
		// for it, or the confirmation the gate makes impossible.
		notText []string
	}{
		{
			what: "a plan the gate's own rules would not admit", refusal: GateRefusedPlan, left: promptLeft,
			wantKind: LeftRefused,
			wantText: append([]string{"managed gate refused this step", "fixed in Fugaro"}, shared...),
			// No prompt to type, and no command either: the fix is a release,
			// not anything this reader runs (CV1's deadlock was the prompt).
			notText: []string{"type the project's name", "fugaro update"},
		},
		{
			what: "a step no plan gate may judge", refusal: GateRefusedUnjudged, left: commandLeft,
			wantKind: LeftCommand,
			wantText: []string{"fugaro update"},
			// The D1026 refusal is NOT a plan outside the cover (it refused
			// the step, not the document), and it must not be told to file an
			// issue: the owner runs this one themselves (spec §4.3), which is
			// the whole of what an agent's report to them is for.
			notText: []string{"fixed in Fugaro", "Nothing here is yours to type"},
		},
		{
			what: "a step the gate never judged", refusal: GateRefusedUnread, left: promptLeft,
			wantKind: LeftRefused,
			wantText: append([]string{"did not judge this step", "failure of the run rather than of your plan"}, shared...),
			// No verdict was reached, so blaming the cover — and the issue
			// that would send somebody to file — would be false.
			notText: []string{"type the project's name", "fugaro update", "fixed in Fugaro"},
		},
	}
	for _, session := range []struct {
		name string
		opts func(*Options)
	}{
		{"a coding agent's session", func(o *Options) { o.Agent = "CLAUDECODE"; o.Yes = true }},
		{"the owner's own terminal", func(o *Options) { o.Terminal = true }},
	} {
		for _, sh := range shapes {
			t.Run(session.name+" — "+sh.what, func(t *testing.T) {
				var log []string
				var out bytes.Buffer
				f := &fake{name: Installation, log: &log, left: sh.left,
					applyErr: &GatedError{Reason: reason, Err: errors.New(reason), Refusal: sh.refusal}}
				o := Options{Out: &out, ManagedGate: gate}
				session.opts(&o)
				res, err := Run(context.Background(), []Stage{f}, o)
				if err != nil || res.Failed != nil {
					t.Fatalf("err %v res %+v", err, res)
				}
				if len(res.Left) != 1 {
					t.Fatalf("the refused step left %d left-for-you, want one: %+v", len(res.Left), res.Left)
				}
				lf := res.Left[0]
				if lf.Kind != sh.wantKind {
					t.Errorf("the refusal left a %q, want %q (%+v)", lf.Kind, sh.wantKind, lf)
				}
				for _, want := range sh.wantText {
					if !strings.Contains(lf.Text, want) {
						t.Errorf("the refusal does not say %q: %q", want, lf.Text)
					}
				}
				for _, bad := range sh.notText {
					if strings.Contains(lf.Text, bad) {
						t.Errorf("the refusal says %q, which is not true of this one or cannot help: %q", bad, lf.Text)
					}
				}
				// A refusal that prints no command is a kind of its own, so
				// the line itself says nothing is expected here; and every
				// other shape keeps the command that finishes the step.
				want := "left for you (" + Installation + ", " + string(sh.wantKind) + "): "
				if !strings.Contains(out.String(), want) {
					t.Errorf("the printed block is not %q:\n%s", want, out.String())
				}
				if strings.Contains(out.String(), "left for you ("+Installation+", prompt)") {
					t.Errorf("the refused step printed the stage's own prompt:\n%s", out.String())
				}
				if sh.refusal != GateRefusedUnjudged {
					if cmds := lf.PrintedCommands(); len(cmds) != 0 {
						t.Errorf("the refused step printed the commands %q: no command helps, so listing one is the same mistake as the prompt", cmds)
					}
				}
				if n := count(log, "apply"); n == 0 {
					t.Error("the stage never reached its apply, so nothing here was judged")
				}
			})
		}

		// The control: the same gate, a step that IS the user's — no refusal
		// at all, and the stage's own text, kind and command, untouched.
		t.Run(session.name+" — a step that is the user's keeps its own text", func(t *testing.T) {
			prompt := Left{Kind: LeftPrompt, Text: "type the project's name at the review to apply all of its steps", Commands: []string{"fugaro update"}}
			var log []string
			var out bytes.Buffer
			f := &fake{name: Installation, log: &log, left: prompt, applyErr: &NeedsYouError{Left: prompt}}
			o := Options{Out: &out, ManagedGate: gate}
			session.opts(&o)
			res, err := Run(context.Background(), []Stage{f}, o)
			if err != nil || res.Failed != nil || len(res.Left) != 1 {
				t.Fatalf("err %v res %+v", err, res)
			}
			lf := res.Left[0]
			if lf.Kind != LeftPrompt || lf.Text != prompt.Text {
				t.Errorf("a step left to the user was rewritten to %+v, want the stage's own %+v", lf, prompt)
			}
			if cmds := lf.PrintedCommands(); len(cmds) != 1 || cmds[0] != "fugaro update" {
				t.Errorf("the user's own step lost the command that finishes it: %q", cmds)
			}
			if !strings.Contains(out.String(), "left for you ("+Installation+", prompt): "+prompt.Text) {
				t.Errorf("the printed block is not the stage's own prompt:\n%s", out.String())
			}
		})
	}
}

// TestARefusalBlockIsThreeShortLines: what a refusal prints is the block and
// not the paragraph behind it — what was refused, why in a clause and what to
// do, one line each — and none of it is Terraform's: the reason carries the
// rule's address and no line of the block may show it, because the address is
// in the log the step's own line names and the terminal names the thing in
// Fugaro's words (the owner's feedback of 2026-11-09). The whole sentence
// stays Left.Text, which is what a tool and the log read.
func TestARefusalBlockIsThreeShortLines(t *testing.T) {
	const address = "module.installation.google_storage_bucket_iam_member.runs_outsider[\"user:a@example.com\"]"
	const reason = "the managed gate did not admit this step: a managed project applies the steps this gate judged and no others (D1012) — refused by cover: " + address + " — grants a member the review does not list"
	block := func(t *testing.T, ge *GatedError) []string {
		t.Helper()
		var log []string
		var out bytes.Buffer
		f := &fake{name: Installation, log: &log, applyErr: ge}
		o := Options{Out: &out, ManagedGate: func(string) bool { return true }, Yes: true, Agent: "CLAUDECODE"}
		res, err := Run(context.Background(), []Stage{f}, o)
		if err != nil || res.Failed != nil || len(res.Left) != 1 {
			t.Fatalf("err %v res %+v", err, res)
		}
		lf := res.Left[0]
		if !strings.Contains(lf.Text, address) {
			t.Errorf("the refusal's own text is not the whole sentence: %q", lf.Text)
		}
		lines := strings.Split(out.String(), "\n")
		head := "left for you (" + Installation + ", " + string(LeftRefused) + "): "
		for i, line := range lines {
			if !strings.HasPrefix(line, head) {
				continue
			}
			got := []string{line}
			for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], "    "); j++ {
				got = append(got, strings.TrimSpace(lines[j]))
			}
			return got
		}
		t.Fatalf("the refusal printed no block:\n%s", out.String())
		return nil
	}

	plan := block(t, &GatedError{Reason: reason, Err: errors.New(reason), Refusal: GateRefusedPlan,
		Reasons: []string{"cover: grants a member the review does not list"}})
	if len(plan) != 3 {
		t.Errorf("the refusal's block is %d lines, want three at most: %q", len(plan), plan)
	}
	joined := strings.Join(plan, "\n")
	for _, want := range []string{"refused this step and nothing was written", "refused by cover: grants a member the review does not list", "a person files an issue with this line"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the block does not say %q: %q", want, plan)
		}
	}
	for _, line := range plan {
		if strings.Contains(line, "module.") || strings.Contains(line, "google_") {
			t.Errorf("the block prints Terraform's own address: %q", line)
		}
		if n := len([]rune(line)); n > 100 {
			t.Errorf("the block's line is %d characters long, which is the paragraph it replaced: %q", n, line)
		}
	}

	// The unjudged refusal is the other answer and says so: no plan is blamed
	// and no issue is filed for a run that failed.
	unjudged := block(t, &GatedError{Reason: reason, Err: errors.New(reason), Refusal: GateRefusedUnread})
	joined = strings.Join(unjudged, "\n")
	if !strings.Contains(joined, "did not judge this step") || !strings.Contains(joined, "not of your plan") {
		t.Errorf("the unjudged refusal is not the run's own failure: %q", unjudged)
	}
	if strings.Contains(joined, "files an issue") {
		t.Errorf("a step the gate never judged sends the reader to file an issue: %q", unjudged)
	}
}

func TestNoTerminalErrorSaysATerminalAndNeverAFlag(t *testing.T) {
	plain := (&NoTerminalError{Stage: "installation"}).Error()
	if !strings.Contains(plain, "needs a real terminal") || strings.Contains(plain, "--") {
		t.Errorf("%q: without an agent the refusal names the terminal the step needs, and no flag", plain)
	}
	agent := (&NoTerminalError{Stage: "installation", Agent: "CLAUDECODE"}).Error()
	if strings.Contains(agent, "needs a real terminal") || !strings.Contains(agent, "coding agent") {
		t.Errorf("%q", agent)
	}
}

// CanConfirmRun is the run's own one confirmation — the step the run announces
// and then applies, at the person's own answer — and it is the whole rule of
// who may give a money-or-permanent one: a person at a real terminal, and a
// coding agent's session, a pipe, --json and a run that never prompts never.
// There is no class to pick a permissive answer from any more (T12), so the
// rule is one predicate and the caller's own questions (--ask, --plan-only) are
// read where they belong.
func TestCanConfirmRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		cond Conditions
		want bool
	}{
		{"a person at a real terminal", Conditions{Terminal: true}, true},
		{"--json", Conditions{Terminal: true, JSON: true}, false},
		{"no terminal", Conditions{}, false},
		{"a run that carries its own answer", Conditions{Terminal: true, Yes: true}, false},
		{"a run that never prompts", Conditions{Terminal: true, NonInteractive: true}, false},
		{"a coding agent's session", Conditions{Terminal: true, Agent: "CLAUDECODE"}, false},
		{"a coding agent's session, no terminal", Conditions{Agent: "AI_AGENT"}, false},
	} {
		if got := CanConfirmRun(tc.cond); got != tc.want {
			t.Errorf("%s: CanConfirmRun = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The refusal for a coding agent's session is text an agent reads: it carries
// no recipe for getting past the check, except the IDE extension's marker, for
// the person whose own terminal it is.
func TestAgentRefusalHint(t *testing.T) {
	for _, m := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_REMOTE", "CURSOR_AGENT", "AI_AGENT", IDEMarker} {
		msg := AgentRefusal(m)
		if !strings.Contains(msg, m+" is set") || strings.Contains(msg, "--yes") {
			t.Errorf("%s: %q", m, msg)
		}
		if got := strings.Contains(msg, "unset"); got != (m == IDEMarker) {
			t.Errorf("%s: the unset hint is for %s only: %q", m, IDEMarker, msg)
		}
	}
	if msg := AgentRefusal(IDEMarker); !strings.Contains(msg, "if this is your own IDE terminal") {
		t.Errorf("not worded for the person: %q", msg)
	}
	if msg := (&NoTerminalError{Stage: "x", Agent: "CLAUDECODE"}).Error(); strings.Contains(msg, "unset") {
		t.Errorf("%q", msg)
	}
}

// A plan-only run never hands --yes to a stage's plan: it must not create
// what the plan needs (the state bucket, an API) on the flag's word.
func TestPlanOnlyNeverPassesYes(t *testing.T) {
	var log []string
	f := &fake{name: Installation, log: &log}
	if _, err := Run(context.Background(), []Stage{f}, Options{Yes: true, PlanOnly: true, Terminal: true, Out: &bytes.Buffer{}}); err != nil {
		t.Fatal(err)
	}
	if f.planEnv == nil || f.planEnv.Yes || count(log, "apply") != 0 {
		t.Fatalf("plan env %+v, log %v", f.planEnv, log)
	}
}

// The run's one confirmation covers the ordinary stages and nothing that is
// money, permanent, a secret or someone else's repository.
func TestRunCovers(t *testing.T) {
	want := map[string]bool{Installation: true, Firebase: true, Images: true, Installation2: true, Repository: true, Rules: true, CredentialsService: true}
	for _, name := range Names() {
		if got := RunCovers(name); got != want[name] {
			t.Errorf("RunCovers(%s) = %v, want %v", name, got, want[name])
		}
		if RunCovers(name) && !YesCovers(name) {
			t.Errorf("%s: the run confirmation covers a stage --yes does not", name)
		}
	}
	for _, never := range []string{Project, Secrets, Plugin, Preflight, "unknown"} {
		if RunCovers(never) {
			t.Errorf("RunCovers(%s) is true", never)
		}
	}
}

// A stage's own fix text is as untrusted as its error: the process may hold a
// value the stage does not know it holds, and the fix is printed in the human
// account ("stopped at <stage>; fix: …") and carried in --json's failed.fix,
// so a secret in it reaches a terminal and a CI log unless fail() redacts it.
func TestStageFixTextIsRedacted(t *testing.T) {
	const secret = "s3cr3t-in-a-fix"
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight)
	stages[0].(*fake).applyErr = &StageError{
		Err: errors.New("the state bucket is not there"),
		Fix: "run gcloud auth with " + secret + " unset, then rerun",
	}
	res, err := Run(context.Background(), stages, Options{Yes: true, Terminal: true, Out: &out, Redact: []string{secret}})
	if err != nil {
		t.Fatal(err)
	}
	js, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil {
		t.Fatalf("the stage did not fail: %+v", res)
	}
	if strings.Contains(out.String(), secret) || strings.Contains(string(js), secret) || strings.Contains(res.Failed.Fix, secret) {
		t.Errorf("a held value reached the output through a stage's fix:\n%s\n%s", out.String(), js)
	}
	if want := "fix: run gcloud auth with [redacted] unset, then rerun"; !strings.Contains(out.String(), want) {
		t.Errorf("%q is not in the account:\n%s", want, out.String())
	}
}

// --yes covers the stages the canonical order declares and nothing else. A
// name no slot declares — a typo, a stage a later task registers before its
// slot lands, a name from another version of this package — is refused, so the
// mistake falls in the direction that asks rather than the one that confirms.
func TestYesCoversOnlyDeclaredStages(t *testing.T) {
	for _, name := range []string{"", "unknown", "install", "installation ", "installation2x", "Installation"} {
		if YesCovers(name) {
			t.Errorf("YesCovers(%q) is true: --yes may not reach a name the order does not declare", name)
		}
		if RunCovers(name) {
			t.Errorf("RunCovers(%q) is true", name)
		}
	}
	for _, name := range []string{Preflight, Installation, Services, Repository} {
		if !YesCovers(name) {
			t.Errorf("YesCovers(%s) is false: the order declares it and it is not noYes", name)
		}
	}
}

// Over every mode the loop can be run in: the one confirmation is taken by a
// person at a real terminal and by nothing else. It is the rule the run reads
// when it decides whether its own announced step is answered, so a mode that
// reached it without a person — a pipe, --json, a coding agent's session, a run
// that carries an answer of its own, a run that never prompts — is a
// confirmation nobody gave. The rows are the loop's own options rather than a
// table written here: a run whose options say nobody can answer, and whose
// predicate answered true anyway, would be the whole bug this test is for.
func TestCanConfirmRunMatrix(t *testing.T) {
	for _, m := range modes() {
		t.Run(m.name, func(t *testing.T) {
			c := Conditions{Yes: m.opts.Yes && !m.opts.PlanOnly, NonInteractive: m.opts.NonInteractive, JSON: m.opts.JSON, Terminal: m.opts.Terminal, Agent: m.opts.Agent}
			want := c.Terminal && !c.Yes && !c.NonInteractive && !c.JSON && c.Agent == ""
			if got := CanConfirmRun(c); got != want {
				t.Errorf("CanConfirmRun(%+v) = %v, want %v", c, got, want)
			}
		})
	}
}

func TestOnPreviewSeesTheStagesOfAnApplyingRunOnly(t *testing.T) {
	for _, planOnly := range []bool{false, true} {
		var log []string
		var seen []StageResult
		f := &selfStage{fake: &fake{name: Installation, log: &log}}
		_, err := Run(context.Background(), []Stage{f}, Options{Yes: true, PlanOnly: planOnly, Terminal: true, Out: &bytes.Buffer{},
			OnPreview: func(rs []StageResult) { seen = rs }})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(seen) == 1 && seen[0].Name == Installation && seen[0].State == Todo; got == planOnly {
			t.Errorf("plan-only %v: preview seen %+v", planOnly, seen)
		}
	}
}

// A caller rendering the run is handed the run and not the review screen: an
// applying run's preview records the stage a failed check stopped at, and the
// execution pass behind it resets the result and records that stage again, so
// OnStage must fire once per stage — and a stage's line must not arrive before
// the step line for it, which is what a line drawn from the throwaway preview
// does (it is recorded before converge has reached its first step).
//
// The failure is a check's, because that is the one a preview reaches: a stage
// whose Apply fails is never applied twice.
func TestOnStageFiresOncePerStageWhenAPreviewCheckFails(t *testing.T) {
	for _, planOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("plan-only=%v", planOnly), func(t *testing.T) {
			var log []string
			var lines []string   // the two hooks in one order, as a caller sees them
			var stepped []string // every step line, so a stage line's step can be placed
			stages := []Stage{
				&checkErr{fake: &fake{name: Preflight, log: &log}},
				&fake{name: Installation, log: &log},
			}
			res, err := Run(context.Background(), stages, Options{
				Yes: true, PlanOnly: planOnly, Terminal: true, Out: &bytes.Buffer{},
				OnStep: func(stage string) { lines = append(lines, "step "+stage); stepped = append(stepped, stage) },
				OnStage: func(r StageResult) {
					lines = append(lines, "stage "+r.Name+" "+string(r.State))
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.Failed == nil || res.Failed.Stage != Preflight {
				t.Fatalf("the run did not stop at the failing check: %+v", res.Failed)
			}
			// What the hooks were handed is the run's own account: the same
			// stages, in the same order, with the same states, once each.
			var got []string
			for _, ln := range lines {
				if strings.HasPrefix(ln, "stage ") {
					got = append(got, strings.TrimPrefix(ln, "stage "))
				}
			}
			var want []string
			for _, s := range res.Stages {
				want = append(want, s.Name+" "+string(s.State))
			}
			if !slices.Equal(got, want) {
				t.Errorf("OnStage was handed %v, the run's own stages are %v (the lines were %v)", got, want, lines)
			}
			twice := map[string]int{}
			for _, ln := range got {
				twice[strings.Fields(ln)[0]]++
			}
			for name, n := range twice {
				if n != 1 {
					t.Errorf("OnStage was handed %s %d times, want once: a preview that stops at a check is not the run's account", name, n)
				}
			}
			// And a stage's line comes after the step line for it, never before:
			// in an applying run the throwaway preview's row would be the first
			// line of them all, ahead of any step.
			if !planOnly && len(lines) > 0 && strings.HasPrefix(lines[0], "stage ") {
				t.Errorf("the first line is a stage's, before the run reached any step: %v", lines)
			}
			for i, ln := range lines {
				if !strings.HasPrefix(ln, "stage ") {
					continue
				}
				name := strings.Fields(ln)[1]
				if !slices.Contains(stepped, name) {
					continue // a plan-only run has no step lines, and says so
				}
				// The step for this stage is somewhere ahead of its line.
				first := slices.Index(lines, "step "+name)
				if first > i {
					t.Errorf("the line for %s comes before its step: %v", name, lines)
				}
			}
		})
	}
}

// TestBillingPauseLetsLocalStagesFinish: a stage that pauses for billing
// (BillingPausedError) is not a failure and does not stop the run: it is
// recorded as billing-pending with its Left, every later stage that needs
// billing is waiting-for-billing (never applied, never an error), and a stage
// that needs none (the plugin wiring, a local file) still applies. The result
// is a step left for you (exit 1, the left-for-you convention), and --json
// carries the two stable statuses.
func TestBillingPauseLetsLocalStagesFinish(t *testing.T) {
	var log []string
	st := fakes(&log, Preflight, Project, Installation, Images, Secrets, Plugin, Repository)
	pause := Left{Kind: LeftCommand, Text: "billing is not linked yet", Commands: []string{"gcloud billing projects link p --billing-account=<billing-account-id>"}}
	st[1].(*fake).applyErr = &BillingPausedError{Left: pause, Detail: "created; billing pending"}
	st[0].(*fake).status = Status{State: Done}
	res, err := Run(context.Background(), st, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]State{}
	for _, s := range res.Stages {
		got[s.Name] = s.State
	}
	want := map[string]State{Preflight: Done, Project: BillingPending, Installation: WaitingForBilling, Images: WaitingForBilling,
		Secrets: WaitingForBilling, Plugin: Changed, Repository: WaitingForBilling}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: %q, want %q (all: %+v)", name, got[name], w, res.Stages)
		}
	}
	for _, name := range []string{Installation, Images, Secrets, Repository} {
		if slices.Contains(log, "apply "+name) {
			t.Errorf("%s was applied while billing is pending", name)
		}
	}
	if res.Failed != nil || res.ExitCode() != 1 || len(res.Left) != 1 || res.Left[0].Stage != Project || len(res.Left[0].Commands) != 1 {
		t.Errorf("failed %+v, exit %d, left %+v", res.Failed, res.ExitCode(), res.Left)
	}
	b, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"billing-pending"`, `"waiting-for-billing"`} {
		if !strings.Contains(string(b), s) {
			t.Errorf("--json lacks the status %s:\n%s", s, b)
		}
	}
}

// TestPlanViewPausedForBillingHoldsOnlyWhatNeedsBilling: the billing pause is
// converge's `paused`, not its stops — the stages that need no billing run on
// (NeedsBilling excludes the plugin and the checkout) — so the plan view may
// not say they wait for the paused project, and --plan-only has to plan them.
// What does wait for it is the stages that need billing, the same wait the run
// reports as waiting-for-billing. The reading moved unnoticed once (#1836's
// review): preview set its waiting stage for BillingPending as well, and no
// test said either way.
func TestPlanViewPausedForBillingHoldsOnlyWhatNeedsBilling(t *testing.T) {
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Project, Plugin, Repository)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).status = Status{State: BillingPending, Detail: "created; billing pending",
		Left: &Left{Stage: Project, Kind: LeftCommand, Text: "link a billing account"}}
	stages[2].(*fake).planSummary = "3 to write"
	stages[3].(*fake).planSummary = "1 to onboard"
	opts := yesOpts()
	opts.PlanOnly, opts.Out = true, &out
	opts.Project, opts.GCPProject, opts.Region = "aurora", "aurora-prod", "us-east5"
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	lineOf := func(stage string) string { return planLine(got, stage) }
	if l := lineOf(Plugin); l == "" || strings.Contains(l, Project) {
		t.Errorf("the plan view has the plugin waiting for the billing-pending %s, which converge runs it past: %q\n%s", Project, l, got)
	}
	if !strings.Contains(got, "3 to write") {
		t.Errorf("--plan-only did not plan the stage that needs no billing:\n%s", got)
	}
	if l := lineOf(Repository); !strings.Contains(l, Project) || strings.Contains(l, "1 to onboard") {
		t.Errorf("the stage that needs billing is %q, want it waiting for the billing-pending %s and not planned:\n%s", l, Project, got)
	}
}

// TestPlanViewWaitsForAStageWithSomethingToDo: the plan view stops waiting for
// a stage only when that stage is a stop this one's row runs past
// (RunsPastStop) — a stop the run is not going to clear by applying anything.
// A stage with something to do is one this run applies, and the checkout, the
// one row with a tolerance, waits for a repository that is merely will-do like
// every stage behind the repository does. Read the tolerance alone (without
// asking whether the stage waited for is a stop at all), --plan-only plans the
// checkout's own steps ahead of the repository and layer stages the run
// applies first.
func TestPlanViewWaitsForAStageWithSomethingToDo(t *testing.T) {
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Repository, Layer, Checkout)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).planSummary = "1 to onboard"
	stages[2].(*fake).planSummary = "1 to publish"
	stages[3].(*fake).planSummary = "2 to write"
	opts := yesOpts()
	opts.PlanOnly, opts.Out = true, &out
	opts.Project, opts.GCPProject, opts.Region = "aurora", "aurora-prod", "us-east5"
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if l := planLine(got, Repository); !strings.Contains(l, "1 to onboard") {
		t.Errorf("--plan-only did not plan the %s stage, the first with something to do: %q\n%s", Repository, l, got)
	}
	if l := planLine(got, Layer); !strings.Contains(l, Repository) || strings.Contains(l, "1 to publish") {
		t.Errorf("the %s stage is %q, want it waiting for the %s stage the run applies first:\n%s", Layer, l, Repository, got)
	}
	// The checkout is the row with the tolerance, and it tolerates a stop: a
	// stage with something to do is not one, and its own steps wait for it.
	if l := planLine(got, Checkout); !strings.Contains(l, Repository) || strings.Contains(l, "2 to write") {
		t.Errorf("--plan-only planned the checkout ahead of the %s stage, which the run applies first: %q\n%s", Repository, l, got)
	}
}

// planLine is the plan view's line for one stage, "" when the view has none:
// the line whose own fields name the stage.
func planLine(view, stage string) string {
	for _, l := range outputLines(view) {
		if slices.Contains(strings.Fields(l), stage) {
			return l
		}
	}
	return ""
}

// convergeStages is a run with one stage already done, one to apply, one the
// user still owes and one that waits for it: the four states a default view
// has to tell apart, in the canonical order the loop runs them in.
func convergeStages(log *[]string) []Stage {
	st := fakes(log, Preflight, Installation, Secrets, Repository)
	st[0].(*fake).status = Status{State: Done}
	st[2].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Secrets, Kind: LeftPrompt, Text: "run fugaro update in your terminal"}}
	return st
}

func TestLoopDefaultViewIsOneLinePerStage(t *testing.T) {
	// The run's account is one line per stage and one closing line: the
	// status words and the "result" header belong to the plan view and go with
	// it, and nothing but the reporter's own lines carries a result. The run of
	// stages that wait behind the one the user owes is one line, so the four
	// stages of this run are four lines -- three results and the wait.
	var log []string
	var out bytes.Buffer
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), convergeStages(&log), opts); err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	got := m.steps(out.String())
	if len(got) != 4 {
		t.Fatalf("the account is %d step lines, want the stages that printed one and the one line the stages behind them share:\n%s", len(got), out.String())
	}
	for i, name := range []string{Preflight, Installation, Secrets} {
		if !strings.Contains(got[i], DisplayName(name)) {
			t.Errorf("step %d is %q, want the stage %s:\n%s", i, got[i], name, out.String())
		}
	}
	// A stage that changed nothing carries the unchanged mark and the one that
	// applied carries the tick (D3474): the two are what a repeat update is
	// read for, and one mark for both says the run did the work over.
	if !strings.HasPrefix(got[0], m.unchanged) || !strings.HasPrefix(got[1], m.done) {
		t.Errorf("a done stage and a changed one do not carry their own marks:\n%s", out.String())
	}
	if !strings.HasPrefix(got[2], m.left) {
		t.Errorf("the stage the user owes does not carry the left-for-you marker:\n%s", out.String())
	}
	if !strings.HasPrefix(got[3], m.waiting) {
		t.Errorf("a stage that never ran does not carry the waiting marker:\n%s", out.String())
	}
	// The stage behind the one the user owes is not a line of its own: the
	// steps a run never reached are one line, counting them and naming what
	// they wait for (the brief's item 6, and the owner's layout of 2026-11-22).
	if !strings.Contains(got[3], "1 step not run") || !strings.Contains(got[3], DisplayName(Secrets)) || strings.Contains(got[3], DisplayName(Repository)) {
		t.Errorf("the steps the run never reached are %q, want one line counting them and naming what they wait for, and not the stages:\n%s", got[3], out.String())
	}
	if strings.Contains(strings.Join(got, "\n"), "[") || strings.Contains(out.String(), ": result") {
		t.Errorf("the plan view's words are in the run's account:\n%s", out.String())
	}
	lines := outputLines(out.String())
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Left for you in ") || !strings.Contains(last, ", 4 steps (") {
		t.Errorf("the account does not end in the run's closing line: %q\n%s", last, out.String())
	}
}

// TestAStepLineIsOnScreenBeforeTheNextStageRuns: a stage's line prints when
// that stage ends, not in one block at the end of the run. The stage that
// takes minutes — a Terraform apply, an image build — is the case that
// matters: a terminal that has said nothing since the stage before it looks
// like a hang, and a person who interrupts an apply over it leaves Terraform a
// lock and a half-written state behind, which `fugaro update` then has to
// repair.
func TestAStepLineIsOnScreenBeforeTheNextStageRuns(t *testing.T) {
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	m := reporterMarks(t)
	stages[1].(*fake).onApply = func() {
		if line := m.line(out.String(), Preflight); line == "" {
			t.Errorf("the second stage's work started with the first stage's line not on the screen:\n%q", out.String())
		}
		if line := m.line(out.String(), Installation); line != "" {
			t.Errorf("the second stage has a result on the screen before it ran: %q\n%q", line, out.String())
		}
	}
	stages[1].(*fake).applyErr = errors.New("the apply failed")
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	// The stage's own failure is on the screen with it: the run does not wait
	// for the end of a three-minute apply to say it stopped.
	if line := m.line(out.String(), Installation); !strings.HasPrefix(line, m.failed+" "+DisplayName(Installation)) {
		t.Errorf("the failing stage's line is %q, want the failure marker:\n%s", line, out.String())
	}
}

func TestLoopLeftForYouIsNotATick(t *testing.T) {
	// A stage left for the user is never a green tick (G3), and what to run
	// stays on the screen under it.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Secrets)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).status = Status{State: NeedsYou, Left: &Left{Stage: Secrets, Kind: LeftPrompt,
		Text: "run fugaro update in your terminal", Commands: []string{"fugaro secrets set github-app-key"}}}
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	line := m.line(out.String(), Secrets)
	if !strings.HasPrefix(line, m.left+" "+DisplayName(Secrets)) {
		t.Errorf("the stage the user owes is %q, want the reporter's left-for-you marker:\n%s", line, out.String())
	}
	if strings.HasPrefix(line, m.done) {
		t.Errorf("a stage left for the user printed the tick:\n%s", out.String())
	}
	for _, want := range []string{
		"left for you (secrets, prompt): run fugaro update in your terminal",
		"    fugaro secrets set github-app-key",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the left-for-you block lost %q:\n%s", want, out.String())
		}
	}
	if o := opts.Report.Summary(); o.State != report.Left {
		t.Errorf("the run reported %v, want Left: a step left for the user is exit 1, never a done", o.State)
	}
	if res.ExitCode() != 1 {
		t.Errorf("exit %d, want 1", res.ExitCode())
	}
}

func TestLoopFailureShowsContextAndFix(t *testing.T) {
	// A failure shows the stage, the error, the lines of context under it and
	// the fix — on the screen, because a coding agent's session often cannot
	// read the log (G8) — and the closing line says the run failed.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[1].(*fake).applyErr = &StageError{
		Err: errors.New("\nterraform apply exited 1: Error: quota exceeded\n  on main.tf line 3\n  with google_project_service.this"),
		Fix: "raise the quota, then rerun fugaro update",
	}
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	got := out.String()
	line := m.line(got, Installation)
	if line != m.failed+" "+DisplayName(Installation) {
		t.Errorf("the failed stage is %q, want the reporter's cross and the stage alone, with the error on the line under it:\n%s", line, got)
	}
	for _, want := range []string{
		// The stage's own sentence first: the step that stopped the run is
		// the one thing its reader has to read in full.
		"Error: terraform apply exited 1: Error: quota exceeded",
		"on main.tf line 3",
		"with google_project_service.this",
		// Then what to do about it, which is the way out the stage itself
		// gave, and not a second sentence beside it (endStep).
		"raise the quota, then rerun fugaro update",
		// And the command that picks the run up where it stopped, as the
		// closing line — a stopped run says it once.
		"Failed in 0.0s. Rerun " + defaultProgram + " to resume at " + DisplayName(Installation) + ".",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the failure block lost %q:\n%s", want, got)
		}
	}
	if lines := outputLines(got); !strings.HasPrefix(lines[len(lines)-1], "Failed in ") {
		t.Errorf("the account does not end in a failed run's closing line:\n%s", got)
	}
	// The error starts with a blank line, which oneLine trims: the message is
	// the first line that is not blank, and it prints once, not twice.
	if n := strings.Count(got, "quota exceeded"); n != 1 {
		t.Errorf("the message printed %d times, want once:\n%s", n, got)
	}
	if res.Failed == nil || strings.Contains(res.Failed.Error, "\n") {
		t.Errorf("the result's error is not one line: %+v", res.Failed)
	}
}

func TestLoopFailureOnAGoogleOutageSaysTheLoginIsFine(t *testing.T) {
	api := func(code int) error { return &googleapi.Error{Code: code, Message: "backend"} }
	db := func(code int) error { return &rtdb.Error{Op: "GET", Path: "budget", Status: code} }
	for cause, want := range map[error]bool{
		api(503): true, api(429): false, api(403): false,
		db(503): true, db(429): false, db(403): false, db(0): false,
	} {
		var log []string
		var out bytes.Buffer
		stages := fakes(&log, Preflight, Installation, Firebase)
		stages[1].(*fake).applyErr = fmt.Errorf("reading it: %w", cause)
		opts := yesOpts()
		opts.Out = &out
		opts.Report = reporterTo(&out, report.Options{})
		if _, err := Run(context.Background(), stages, opts); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out.String(), "Google's service is unavailable and your login is fine: run "+defaultProgram+" again"); got != want {
			t.Errorf("%v: said so = %v, want %v:\n%s", cause, got, want, out.String())
		}
	}
}

func TestLoopFailureContextIsRedacted(t *testing.T) {
	// The failure block prints the error's lines under the message (G8), so
	// they go through the same redaction every other printed line does: a
	// value the process holds is not on the screen because the stage put it
	// in a line of context, and --json never carried it.
	const secret = "s3cr3t-in-context"
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	stages[1].(*fake).applyErr = errors.New("apply failed\nDetails: token=" + secret + " rejected\nretry later")
	opts := yesOpts()
	opts.Out = &out
	opts.Redact = []string{secret}
	opts.Report = reporterTo(&out, report.Options{})
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Contains(got, secret) {
		t.Errorf("a held value reached the screen through the failure context:\n%s", got)
	}
	if !strings.Contains(got, "Details: token=[redacted] rejected") || !strings.Contains(got, "retry later") {
		t.Errorf("the failure block did not print the error's context, redacted:\n%s", got)
	}
	js, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), secret) {
		t.Errorf("a held value reached --json:\n%s", js)
	}
}

func TestLoopAStageThatLeftSomethingIsNotATick(t *testing.T) {
	// A stage that applied what this session may do and left the rest for the
	// user (Outcome.Left) is not a tick: the result carries the left-for-you
	// entry and the run exits 1, so the step and the closing line say so (G3).
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Checkout)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).outLeft = &Left{Stage: Checkout, Kind: LeftCommand,
		Text: "run fugaro update's cloud half in your terminal"}
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	got := out.String()
	line := m.line(got, Checkout)
	if !strings.HasPrefix(line, m.left+" "+DisplayName(Checkout)) {
		t.Errorf("the stage that left something is %q, want the left-for-you marker:\n%s", line, got)
	}
	if strings.HasPrefix(line, m.done) {
		t.Errorf("a stage with a step left for the user printed the tick:\n%s", got)
	}
	if !strings.Contains(got, "left for you (checkout, command): run fugaro update's cloud half in your terminal") {
		t.Errorf("the left-for-you block is missing:\n%s", got)
	}
	if res.ExitCode() != 1 {
		t.Errorf("exit %d, want 1: the run has something only the user can do", res.ExitCode())
	}
	if o := opts.Report.Summary(); o.State != report.Left {
		t.Errorf("the run reported %v, want Left", o.State)
	}
	if lines := outputLines(got); !strings.HasPrefix(lines[len(lines)-1], "Left for you in ") {
		t.Errorf("the account does not end in a left-for-you closing line:\n%s", got)
	}
}

func TestLoopRefusalPrintsNoClosingLine(t *testing.T) {
	// A refusal is the caller's error, not the account's outcome: the stages
	// that ran print their lines, and there is no closing line, because
	// "Done in ..." under a run that refused is the one thing it must not say.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation)
	stages[0].(*fake).status = Status{State: Done}
	opts := Options{Out: &out}
	opts.Report = reporterTo(&out, report.Options{})
	res, err := Run(context.Background(), stages, opts)
	var refuse *NoTerminalError
	if !errors.As(err, &refuse) {
		t.Fatalf("err is %v, want the refusal of %s", err, Installation)
	}
	got := out.String()
	m := reporterMarks(t)
	if steps := m.steps(got); len(steps) != 1 || !strings.Contains(steps[0], DisplayName(Preflight)) {
		t.Errorf("the account is %q, want the one stage that ran:\n%s", steps, got)
	}
	for _, closing := range []string{"Done in ", "Failed in ", "Left for you in "} {
		if strings.Contains(got, closing) {
			t.Errorf("a refused run printed %q:\n%s", closing, got)
		}
	}
	if res == nil || len(res.Stages) != 1 {
		t.Errorf("result %+v, want the partial account of the stage that ran: the caller still has it to print", res)
	}
}

func TestLoopVerboseStreamsEverything(t *testing.T) {
	// --verbose is today's behaviour: the run's own output — the Terraform
	// stream the caller wires to Reporter.Stream — reaches the terminal, and
	// the account keeps every line. The default view streams nothing: it is
	// one line per step.
	for _, verbose := range []bool{false, true} {
		var log []string
		var out bytes.Buffer
		opts := yesOpts()
		opts.Out = &out
		rep := reporterTo(&out, report.Options{Verbose: verbose})
		opts.Report = rep
		if _, err := fmt.Fprint(rep.Stream(), "terraform: creating...\n"); err != nil {
			t.Fatal(err)
		}
		if _, err := Run(context.Background(), convergeStages(&log), opts); err != nil {
			t.Fatal(err)
		}
		m := reporterMarks(t)
		if got := m.steps(out.String()); len(got) != 4 {
			t.Errorf("--verbose %v: the account is %d step lines, want one per stage:\n%s", verbose, len(got), out.String())
		}
		lines := outputLines(out.String())
		if last := lines[len(lines)-1]; !strings.HasPrefix(last, "Left for you in ") {
			t.Errorf("--verbose %v: the account does not end in the closing line: %q", verbose, last)
		}
		if !strings.Contains(out.String(), "left for you (secrets, prompt): run fugaro update in your terminal") {
			t.Errorf("--verbose %v: the left-for-you block is missing:\n%s", verbose, out.String())
		}
		streamed := strings.Contains(out.String(), "terraform: creating...")
		if streamed != verbose {
			t.Errorf("--verbose %v: the run's own output streamed=%v, want %v:\n%s", verbose, streamed, verbose, out.String())
		}
	}
}

func TestLoopPlanOnlyViewUnchanged(t *testing.T) {
	// The plan view is not a run: it keeps its one line per stage -- a status
	// as the reporter's mark and coloured word, the stage's name, and a short
	// reason -- and it reports no step, so a reporter adds no closing line to
	// it.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Installation, Firebase)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).planSummary = "14 to create"
	opts := yesOpts()
	opts.PlanOnly, opts.Out = true, &out
	opts.Project, opts.GCPProject, opts.Region = "aurora", "aurora-prod", "us-east5"
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	want := `fugaro: project aurora (GCP aurora-prod, us-east5)
  ✔ done         preflight
  ○ will do      installation     14 to create
  ○ will do      firebase         after installation
`
	if out.String() != want {
		t.Errorf("the plan view changed:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestLoopNoReporterPrintsThePlainAccount(t *testing.T) {
	// A nil reporter is the loop's own account, with no colour and no escape
	// codes: every caller that has not moved onto the reporter prints the
	// same lines, plain. One word moved with the gating rule (RunsPastStop,
	// #1836): the plan view's "after X" names the stage that gates the line
	// rather than the first one that is not done, so repository reads "after
	// secrets" here -- the stage this run stops at, which the account below
	// then says in full ("waits for secrets").
	var log []string
	var out bytes.Buffer
	opts := yesOpts()
	opts.Out = &out
	opts.Project, opts.GCPProject, opts.Region = "aurora", "aurora-prod", "us-east5"
	if _, err := Run(context.Background(), convergeStages(&log), opts); err != nil {
		t.Fatal(err)
	}
	want := `fugaro: project aurora (GCP aurora-prod, us-east5)
  ✔ done         preflight
  ○ will do      installation
  ! left for you secrets
  ○ will do      repository       after secrets
fugaro: result
fugaro: project aurora (GCP aurora-prod, us-east5)
  ✔ done         preflight
  ✔ changed      installation     applied
  ! left for you secrets
  ↳ waiting      repository       waits for secrets
left for you (secrets, prompt): run fugaro update in your terminal
`
	if out.String() != want {
		t.Errorf("the account without a reporter changed:\n%s\nwant:\n%s", out.String(), want)
	}
}

// A stage whose writes are all on this machine is not blocked by a stage that
// stopped ahead of it (D954, U8): the plugin stage runs although images waits
// for you, its own line says which stop it ran past, and every stage after it
// still waits for that stop. The marker is about what the stage reads — a
// stage that reads no cloud is not the one a stopped cloud stage leaves in an
// unknown state — which is why it runs past a needs-you stop and would run
// past any other.
func TestMachineLocalStageRunsPastAStop(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Images, Plugin, Repository)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).status = Status{State: NeedsYou, Detail: "the images need a credential only you have"}
	res, err := Run(context.Background(), stages, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	if st := states(res); st[Images] != NeedsYou || st[Plugin] != Changed || st[Repository] != Blocked {
		t.Fatalf("states %v, want images %s, plugin %s (the marker runs past the stop) and repository %s", st, NeedsYou, Changed, Blocked)
	}
	var line, after string
	for _, r := range res.Stages {
		switch r.Name {
		case Plugin:
			line = r.Detail
		case Repository:
			after = r.Detail
		}
	}
	if want := "machine-local: ran although " + Images + " waits for you"; !strings.HasPrefix(line, want) {
		t.Errorf("the stage that ran past the stop reads %q, want %q first", line, want)
	}
	if after != "waits for "+Images {
		t.Errorf("the stage behind it reads %q, want it still waiting for %s", after, Images)
	}
	if res.ExitCode() != 1 {
		t.Errorf("exit %d, want 1: the run still has a stage left for the user", res.ExitCode())
	}
}

func TestLoopBillingStagesAreNotTicks(t *testing.T) {
	// Billing pending is the user's to resolve and waiting for billing is a
	// stage that cannot run until they do: neither is a green tick, a stage
	// that needs no billing applies as it always did, and the stages that wait
	// for the account print one line between them rather than one each.
	var log []string
	var out bytes.Buffer
	stages := fakes(&log, Preflight, Project, Installation, Images, Secrets, Plugin, Repository)
	stages[0].(*fake).status = Status{State: Done}
	stages[1].(*fake).applyErr = &BillingPausedError{
		Left:   Left{Kind: LeftCommand, Text: "billing is not linked yet", Commands: []string{"gcloud billing projects link p --billing-account=<billing-account-id>"}},
		Detail: "created; billing pending",
	}
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	got := out.String()
	// Eight stages, four lines: the three that ran print their own, and every
	// stage behind the billing account — the ones before the stage that ran
	// anyway included — is the one line the run never reached.
	steps := m.steps(got)
	if len(steps) != 4 {
		t.Fatalf("the account is %d step lines, want the stages that ran and one line for everything the billing account stopped:\n%s", len(steps), got)
	}
	for _, stage := range []string{Preflight, Project, Plugin} {
		line := m.line(got, stage)
		if !strings.Contains(line, DisplayName(stage)) {
			t.Errorf("no line for %s:\n%s", stage, got)
		}
	}
	if line := m.line(got, Project); !strings.HasPrefix(line, m.left+" "+DisplayName(Project)) {
		t.Errorf("%s is %q, want the reporter's left-for-you marker:\n%s", Project, line, got)
	}
	if line := m.line(got, Preflight); !strings.HasPrefix(line, m.unchanged+" "+DisplayName(Preflight)) {
		t.Errorf("%s is %q, want the unchanged mark (it ran and changed nothing):\n%s", Preflight, line, got)
	}
	if line := m.line(got, Plugin); !strings.HasPrefix(line, m.done+" "+DisplayName(Plugin)) {
		t.Errorf("the stage that needs no billing is %q, want the tick:\n%s", line, got)
	}
	// The stages behind the billing account are one line, not four, and the
	// stage that ran although the run was stopped is above it.
	want := m.waiting + " 4 steps not run (they need the billing account)"
	if !slices.Contains(outputLines(got), want) {
		t.Errorf("the billing waits are not one line %q:\n%s", want, got)
	}
	if l := m.line(got, Repository); l != "" {
		t.Errorf("%s is %q, want no line of its own: it is one of the steps the billing account stopped:\n%s", Repository, l, got)
	}
	if !strings.Contains(got, "left for you (project, command): billing is not linked yet") {
		t.Errorf("the left-for-you block is missing:\n%s", got)
	}
	if lines := outputLines(got); !strings.HasPrefix(lines[len(lines)-1], "Left for you in ") {
		t.Errorf("the account does not end in a left-for-you closing line:\n%s", got)
	}
}

// logSink is a run's log in a test: the file a reader goes back to for the
// whole of a run (report.Sink).
type logSink struct{ bytes.Buffer }

func (s *logSink) Path() string { return "test.log" }
func (s *logSink) Close() error { return nil }

// TestStageDisplayNames: a stage's step line names the work in plain words,
// and the stage's own ID stays where the run records it — the log a reader
// goes back to, and the result --json and --events carry (D3435, F21, spec
// §4). What a person watching reads is the plain words on both lines of the
// step: the line in flight and the result that replaces it. The two lines the
// steps are read beside name a stage the same way: the one the stages behind a
// stop wait for, and the closing line's "resume at".
func TestStageDisplayNames(t *testing.T) {
	seen := map[string]string{}
	for _, name := range Names() {
		plain := DisplayName(name)
		if plain == "" || plain == name {
			t.Errorf("the stage %s has no plain-words name: its step line prints the ID (D3435)", name)
			continue
		}
		if other, dup := seen[plain]; dup {
			t.Errorf("%s and %s both print %q: a reader cannot tell the two steps apart", other, name, plain)
		}
		seen[plain] = name
	}

	var log []string
	var out bytes.Buffer
	var sink logSink
	stages := fakes(&log, Preflight, Installation, Secrets)
	stages[1].(*fake).applyErr = errors.New("the apply failed")
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{Sink: &sink})
	res, err := Run(context.Background(), stages, opts)
	if err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	logStep := func(stage string) string {
		for _, l := range outputLines(sink.String()) {
			if strings.HasPrefix(l, m.done+" "+stage) || strings.HasPrefix(l, m.failed+" "+stage) {
				return l
			}
		}
		return ""
	}
	for _, stage := range []string{Preflight, Installation} {
		if line := m.line(out.String(), stage); line == "" {
			t.Errorf("the run printed no step line for %s under its plain-words name %q:\n%s", stage, DisplayName(stage), out.String())
		} else if strings.Contains(line, stage) {
			t.Errorf("the step line %q names the stage by its ID, want %q", line, DisplayName(stage))
		}
		if l := logStep(stage); !strings.Contains(l, stage) {
			t.Errorf("the log's step line for %s is %q, want the stage's own ID in it: the log is what a reader greps afterwards:\n%s", stage, l, sink.String())
		}
	}
	if got := res.Stages[1].Name; got != Installation {
		t.Errorf("the result names the failed stage %q, want its ID %q: --json and --events are the ID's", got, Installation)
	}
	if f := res.Failed; f == nil || f.Stage != Installation {
		t.Errorf("the failure is %+v, want it named by the stage's ID %q", f, Installation)
	}

	// The waiting line and the closing line are read under those step lines, so
	// they name the stage the same way the screen does — and the log, which is
	// what a reader greps afterwards, keeps the ID on both.
	for _, want := range []struct{ screen, log, what string }{
		{"1 step not run (it needs " + DisplayName(Installation) + ")", "1 step not run (it needs " + Installation + ")", "the stages behind the stop"},
		{"to resume at " + DisplayName(Installation) + ".", "to resume at " + Installation + ".", "the closing line"},
	} {
		if !strings.Contains(out.String(), want.screen) {
			t.Errorf("%s does not name the stage in plain words %q:\n%s", want.what, want.screen, out.String())
		}
		if !strings.Contains(sink.String(), want.log) {
			t.Errorf("%s does not keep the stage's own ID %q in the log:\n%s", want.what, want.log, sink.String())
		}
	}
}

// TestUnchangedHasItsOwnMark: a stage that changed nothing and one that
// changed something are drawn differently (D3474). The tick is the step that
// did some work; a repeat update is read for the ones that did not, and one
// mark for both makes a run that converged look like a run that rebuilt the
// installation. The three ends a step can have here — changed, done with no
// changes, skipped — are three marks.
func TestUnchangedHasItsOwnMark(t *testing.T) {
	var log []string
	var out bytes.Buffer
	opts := yesOpts()
	opts.Out = &out
	opts.Report = reporterTo(&out, report.Options{})
	// Preflight is itself done; Installation applies; Secrets the user owes;
	// Repository is a separate run below.
	stages := fakes(&log, Preflight, Installation)
	stages[0].(*fake).status = Status{State: Done}
	if _, err := Run(context.Background(), stages, opts); err != nil {
		t.Fatal(err)
	}
	m := reporterMarks(t)
	done, unchanged := m.line(out.String(), Preflight), m.line(out.String(), Installation)
	if done == "" || unchanged == "" {
		t.Fatalf("the run printed no line for one of the two stages:\n%s", out.String())
	}
	if !strings.HasPrefix(done, m.unchanged+" ") {
		t.Errorf("the stage that changed nothing is %q, want the unchanged mark %q", done, m.unchanged)
	}
	if !strings.HasPrefix(unchanged, m.done+" ") {
		t.Errorf("the stage that applied is %q, want the tick %q", unchanged, m.done)
	}
	if m.done == m.unchanged {
		t.Errorf("changed and unchanged are drawn with the same mark %q, so a person cannot tell them apart", m.done)
	}

	// And a stage skipped for its own reason keeps the third mark, distinct
	// from both.
	st := fakes(&log, Repository)
	st[0].(*fake).status = Status{State: Skipped, Detail: "unchanged: nothing it plans with has moved"}
	var skipped bytes.Buffer
	sopts := yesOpts()
	sopts.Out = &skipped
	sopts.Report = reporterTo(&skipped, report.Options{})
	if _, err := Run(context.Background(), st, sopts); err != nil {
		t.Fatal(err)
	}
	line := m.line(skipped.String(), Repository)
	if !strings.HasPrefix(line, m.skipped+" ") {
		t.Errorf("the skipped stage is %q, want the skipped mark %q", line, m.skipped)
	}
	if m.skipped == m.unchanged || m.skipped == m.done {
		t.Errorf("the three ends of a step are not three marks: done=%q unchanged=%q skipped=%q", m.done, m.unchanged, m.skipped)
	}
}

// TestStageGateStopsAtTheStageBoundary: StageGate is the run's own "may I
// still do this", asked before each stage's check. A refusal fails that stage
// there — its check, its plan and its apply never run, and neither does
// anything after it — and the refusal is the stage's own error, word for word,
// so the run ends in the line the caller wrote rather than in a generic one
// (UP1b, D3478). A nil gate is every other caller and is what every test above
// this one runs with.
func TestStageGateStopsAtTheStageBoundary(t *testing.T) {
	var log []string
	stages := fakes(&log, Preflight, Installation, Firebase, Images)
	refusal := errors.New("another fugaro update on builder-9 (pid 5150) took over the update lease of project p; this run stopped there")
	o := yesOpts()
	var asked []string
	o.StageGate = func(_ context.Context, stage string) error {
		asked = append(asked, stage)
		if stage == Firebase {
			return refusal
		}
		return nil
	}
	res, err := Run(context.Background(), stages, o)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{Preflight, Installation, Firebase}; !slices.Equal(asked, want) {
		t.Errorf("the gate was asked about %v, want %v: once per stage the run reached", asked, want)
	}
	// Nothing of the refused stage ran, and nothing after it: the preview pass
	// above checked every stage (it changes nothing and reaches no gate), and
	// from the moment the converge starts — its `check preflight`, the second
	// one — the refused stage's check, plan, apply and verify are all absent.
	converge := 0
	for i, l := range log {
		if l == "check "+Preflight {
			converge = i
		}
	}
	for _, l := range log[converge:] {
		if strings.HasSuffix(l, " "+Firebase) || strings.HasSuffix(l, " "+Images) {
			t.Errorf("the run went on past the refusal: %s", l)
		}
	}
	if res.Failed == nil || res.Failed.Stage != Firebase || res.Failed.Error != refusal.Error() {
		t.Errorf("the run failed with %+v, want %s's own refusal", res.Failed, Firebase)
	}
	if !errors.Is(res.Cause, refusal) {
		t.Errorf("the cause is %v, want the gate's refusal", res.Cause)
	}
	if got := states(res); got[Firebase] != Failed || got[Images] != Blocked {
		t.Errorf("the stages after the refusal are %v, want %s failed and %s blocked", got, Firebase, Images)
	}
	if res.ExitCode() != 2 {
		t.Errorf("exit %d, want 2", res.ExitCode())
	}
}

// holding is a stage that holds a repository while it works: it keeps a
// Ledger, so the line a held repository shows and the set the loop reads are
// built through the same Hold (D3644).
type holding struct {
	*fake
	*Ledger
}

// heldReader is a stage that reads the repositories the run held before it
// (Held): the loop hands it the set when it reaches the stage.
type heldReader struct {
	*fake
	held []string
}

func (s *heldReader) Held(held []string) { s.held = held }

// TestAHeldRepositoryDoesNotBlockLaterStages: a stage that stopped over a
// repository it held stops only that repository — every later stage runs and
// is told the held set (Held), so it leaves the held repository alone (D3644)
// — where a stage that stopped over anything else still blocks them.
func TestAHeldRepositoryDoesNotBlockLaterStages(t *testing.T) {
	var log []string
	ledger := &Ledger{}
	ledger.Hold("acme/app", "the job listing answered 403")
	repo := &holding{fake: &fake{name: Repository, log: &log, status: Status{State: NeedsYou, Detail: "acme/app is on another branch"}}, Ledger: ledger}
	// Rules is the stage right behind the repository stage and tolerates no
	// stop of it (RunsPastStop): only the held-repository exception lets it run.
	later := &heldReader{fake: &fake{name: Rules, log: &log}}
	res, err := Run(context.Background(), []Stage{repo, later}, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got := states(res)[Rules]; got != Changed {
		t.Errorf("the stage behind the held repository is %s, want changed: a held repository blocks only itself", got)
	}
	if len(later.held) != 1 || later.held[0] != "acme/app" {
		t.Errorf("the later stage was handed %v, want [acme/app]: it reads the held set to leave the repository alone", later.held)
	}
	if got := states(res)[Repository]; got != NeedsYou {
		t.Errorf("the holding stage is %s, want needs you: the repository is held and the stage says so", got)
	}
}

// TestAHeldRepositoryStillFailsTheUpdate: a run that held a repository has not
// converged — every later stage ran and the repository was left as it was —
// and the exit status stays non-zero, so a script does not read the update as
// done (D3644).
func TestAHeldRepositoryStillFailsTheUpdate(t *testing.T) {
	var log []string
	ledger := &Ledger{}
	ledger.Hold("acme/app", "the job listing answered 403")
	s := &holding{fake: &fake{name: Repository, log: &log}, Ledger: ledger}
	res, err := Run(context.Background(), []Stage{s}, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got := res.ExitCode(); got == 0 {
		t.Errorf("the run exited 0, want non-zero: a held repository is a step the owner still owes")
	}
}

// TestAHeldRepositoryThatAlsoFailsStillBlocksLaterStages: only the stop a
// stage's own check leaves over held repositories alone is not a stop
// (heldStop, heldOnly). A stage that held a repository and then failed, or
// blocked, for a reason of its own is the stop it always was, and every later
// stage waits behind it — the held lines on its result exempt nothing.
func TestAHeldRepositoryThatAlsoFailsStillBlocksLaterStages(t *testing.T) {
	for _, tc := range []struct {
		name string
		mk   func(*fake)
	}{
		{"fails", func(f *fake) { f.applyErr = errors.New("the bucket is gone") }},
		{"blocks", func(f *fake) { f.status = Status{State: Blocked, Detail: "waits for the account"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log []string
			ledger := &Ledger{}
			ledger.Hold("acme/app", "the job listing answered 403")
			f := &fake{name: Repository, log: &log}
			tc.mk(f)
			repo := &holding{fake: f, Ledger: ledger}
			later := &heldReader{fake: &fake{name: Rules, log: &log}}
			res, err := Run(context.Background(), []Stage{repo, later}, yesOpts())
			if err != nil {
				t.Fatal(err)
			}
			if got := states(res)[Rules]; got != Blocked {
				t.Errorf("the stage behind one that held a repository and %s is %s, want blocked: a held repository does not exempt a stop of the stage's own", tc.name, got)
			}
			if slices.Contains(log, "apply "+Rules) {
				t.Errorf("the later stage applied behind one that held a repository and %s: a held repository does not exempt a stop of the stage's own\nlog: %v", tc.name, log)
			}
		})
	}
}

// TestAHeldRepositoryDoesNotBlockWhenTheStageNeedsYouAtApply: a stage that
// holds a repository while it applies and then returns its needs-you error is
// the same stop as one whose check says so: it holds only itself (D3644).
func TestAHeldRepositoryDoesNotBlockWhenTheStageNeedsYouAtApply(t *testing.T) {
	var log []string
	ledger := &Ledger{}
	ledger.Hold("acme/app", "the job listing answered 403")
	f := &fake{name: Repository, log: &log, applyErr: &NeedsYouError{Left: Left{Stage: Repository, Kind: LeftPrompt, Text: "acme/app needs you"}}}
	repo := &holding{fake: f, Ledger: ledger}
	later := &heldReader{fake: &fake{name: Rules, log: &log}}
	res, err := Run(context.Background(), []Stage{repo, later}, yesOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got := states(res)[Rules]; got != Changed {
		t.Errorf("the stage behind the held repository is %s, want changed", got)
	}
}

// screenStage records what is on the screen while its check runs.
type screenStage struct {
	*fake
	out  *bytes.Buffer
	seen *string
	err  error
}

func (s screenStage) Check(ctx context.Context) (Status, error) {
	if *s.seen == "" {
		*s.seen = s.out.String()
	}
	if s.err != nil {
		return Status{}, s.err
	}
	return s.fake.Check(ctx)
}

func previewing(t *testing.T, checkErr error) (seen, all string, hooks int) {
	t.Helper()
	var out bytes.Buffer
	var log []string
	o := yesOpts()
	o.Out = &out
	o.Report = report.New(report.Options{Out: &out, IsTerminal: func(io.Writer) bool { return true },
		Getenv: func(string) string { return "" }})
	o.OnChecking = func() { hooks++ }
	_, _ = Run(context.Background(), []Stage{screenStage{fake: &fake{name: Images, log: &log, status: Status{State: Done}}, out: &out, seen: &seen, err: checkErr}}, o)
	// The line's erase is the last thing done to it.
	all = out.String()
	return seen, all, hooks
}

func TestPreviewNamesTheStageItChecks(t *testing.T) {
	seen, all, hooks := previewing(t, nil)
	want := "Checking: " + DisplayName(Images)
	if !strings.Contains(seen, want) || hooks != 1 {
		t.Fatalf("during the check the screen is %q and OnChecking ran %d times, want %q and 1", seen, hooks, want)
	}
	if rest := all[strings.LastIndex(all, want):]; !strings.Contains(rest, "\x1b[K") {
		t.Errorf("the line is never taken down: %q", rest)
	}
}

func TestPreviewEndsItsLineOnAFailedCheck(t *testing.T) {
	seen, all, _ := previewing(t, errors.New("boom"))
	want := "Checking: " + DisplayName(Images)
	if !strings.Contains(seen, want) {
		t.Fatalf("no line during the check: %q", seen)
	}
	if rest := all[strings.LastIndex(all, want):]; !strings.Contains(rest, "\x1b[K") {
		t.Errorf("the line outlives a failed check: %q", rest)
	}
}

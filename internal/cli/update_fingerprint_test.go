package cli

//fugaro:labels update

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// NU2's own tests: a Terraform root whose inputs did not move since the last
// update is not planned at all (D3464), and the installation root is the root
// every stage of an update enters (D3477).

// installationRun is the lightest run that reaches the installation root: the
// environment check and the installation stage, over a rig whose state bucket
// holds the installation. It is the fixture for the skip itself, with no other
// stage of the converge to write between two entries.
func installationRun(t *testing.T, r *initRig, o *initOptions) (*initEngine, *initflow.Result, error) {
	t.Helper()
	e := rigEngine(t, r, o)
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
	return e, res, err
}

// TestRootMovedInputEqualBytesIsNoMove: within one run the embedded tree, the
// release and the terraform binary cannot change, so an equal tfvars digest
// means no input moved and the root must not be replanned. A digest that did
// move is the tfvars a stage between wrote, named as the file it is (D3477).
func TestRootMovedInputEqualBytesIsNoMove(t *testing.T) {
	r := &initRun{}
	vars := []byte(`{"project":"aurora"}`)
	r.noteRootTFVars("installation", vars)
	if got := r.rootMovedInput("installation", vars); got != "" {
		t.Errorf("an unchanged digest reads as a move: %q", got)
	}
	if got := r.rootMovedInput("installation", []byte(`{"project":"other"}`)); got != infra.VarsFile {
		t.Errorf("a changed digest reads as %q, want %s", got, infra.VarsFile)
	}
}

// storedRootFingerprint is the installation root's record in the state bucket as
// the run left it, and whether there is one at all.
func storedRootFingerprint(t *testing.T, r *initRig) (infra.Fingerprint, time.Time, bool) {
	t.Helper()
	c := retireClients(t, r)
	fp, updated, ok, err := infra.NewFingerprintStore(c.Storage, initStateBucket).Read(t.Context(), infra.StatePrefixInstallation)
	if err != nil {
		t.Fatalf("reading the installation root's fingerprint: %v", err)
	}
	return fp, updated, ok
}

// installationResult is the installation stage's own line in a run's report.
func installationResult(t *testing.T, res *initflow.Result) initflow.StageResult {
	t.Helper()
	for _, s := range res.Stages {
		if s.Name == initflow.Installation {
			return s
		}
	}
	t.Fatalf("the run reports no %s stage: %+v", initflow.Installation, res.Stages)
	return initflow.StageResult{}
}

// TestSecondRunSkipsEveryRoot is the acceptance end to end for the skip: a
// second update of an installation nothing moved on neither initialises nor
// plans the installation root, reads its outputs from the record instead, and
// says so in the stage's own line rather than "No changes" — a plan that really
// ran.
func TestSecondRunSkipsEveryRoot(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	if _, _, err := installationRun(t, r, &initOptions{yes: true}); err != nil {
		t.Fatalf("the first run was refused: %v", err)
	}
	fp, _, ok := storedRootFingerprint(t, r)
	if !ok {
		t.Fatal("the first run stored no fingerprint: a root that applied cleanly records what it applied")
	}
	initBefore := len(tfRan(t, r, "installation", "init"))
	planBefore := len(tfRan(t, r, "installation", "plan"))
	outBefore := len(tfRan(t, r, "installation", "output"))

	_, res, err := installationRun(t, r, &initOptions{yes: true})
	if err != nil {
		t.Fatalf("the second run was refused: %v", err)
	}
	if got := len(tfRan(t, r, "installation", "init")) - initBefore; got != 0 {
		t.Errorf("the second run initialised the installation root %d times; want none: a root whose inputs did not move needs no provider download", got)
	}
	if got := len(tfRan(t, r, "installation", "plan")) - planBefore; got != 0 {
		t.Errorf("the second run planned the installation root %d times; want none", got)
	}
	if got := len(tfRan(t, r, "installation", "output")) - outBefore; got != 0 {
		t.Errorf("the second run read the installation root's outputs %d times; want none: the record the first run left carries them", got)
	}
	s := installationResult(t, res)
	if s.State != initflow.Done || !strings.Contains(s.Detail, "unchanged") {
		t.Errorf("the installation stage reports %s %q; want done and a line saying the root was unchanged", s.State, s.Detail)
	}
	if after, _, _ := storedRootFingerprint(t, r); after.Hash != fp.Hash {
		t.Errorf("the second run rewrote the fingerprint (%s -> %s); want the one the first run stored", fp.Hash, after.Hash)
	}
}

// TestSkippedRootServesCachedOutputs is the same skip from the other side: the
// stage that skipped serves the outputs the record holds, so a Terraform that
// can no longer answer `output` at all does not fail the run.
func TestSkippedRootServesCachedOutputs(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	e, _, err := installationRun(t, r, &initOptions{yes: true})
	if err != nil {
		t.Fatalf("the first run was refused: %v", err)
	}
	first := e.r.res.Outputs
	if first == nil {
		t.Fatal("the first run carried no installation outputs")
	}
	// The record is the only source left: a run that asked Terraform for them
	// would now fail.
	r.script["output"] = map[string]any{"exit": 1}
	r.save(t)
	outBefore := len(tfRan(t, r, "installation", "output"))
	if _, _, err := installationRun(t, r, &initOptions{yes: true}); err != nil {
		t.Fatalf("the skipped run was refused: %v", err)
	}
	if got := len(tfRan(t, r, "installation", "output")) - outBefore; got != 0 {
		t.Errorf("the skipped run read the outputs %d times; want none", got)
	}
	if got := e.r.res.Outputs; got == nil || !reflect.DeepEqual(*got, *first) {
		t.Errorf("the skipped run carried %+v; want the outputs the record holds (%+v)", got, first)
	}
}

// TestAPreviewOfASkippedRootWritesNoConfig: a preview that finds the root
// unchanged ends as one that planned it does.
func TestAPreviewOfASkippedRootWritesNoConfig(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	e, _, err := installationRun(t, r, &initOptions{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{false, true} {
		again, _, err := installationRun(t, r, &initOptions{yes: true, planOnly: preview, admins: e.spec.Operators, adminsChanged: true})
		if err != nil {
			t.Fatal(err)
		}
		if !again.r.rootSkipped || again.r.listsWritten == preview {
			t.Errorf("preview %v: skipped %v, wrote the config %v", preview, again.r.rootSkipped, again.r.listsWritten)
		}
	}
}

// TestStaleFingerprintPlans: a record older than the window is not an answer,
// so the root is planned as it always was.
func TestStaleFingerprintPlans(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	if _, _, err := installationRun(t, r, &initOptions{yes: true}); err != nil {
		t.Fatalf("the first run was refused: %v", err)
	}
	aged := rootFingerprints
	rootFingerprints = func(c *infra.Clients, bucket string) infra.FingerprintStore {
		return agedFingerprintStore{infra.NewFingerprintStore(c.Storage, bucket), infra.FingerprintMaxAge + time.Hour}
	}
	t.Cleanup(func() { rootFingerprints = aged })
	before := len(tfRan(t, r, "installation", "plan"))
	if _, _, err := installationRun(t, r, &initOptions{yes: true}); err != nil {
		t.Fatalf("the run over a stale record was refused: %v", err)
	}
	if got := len(tfRan(t, r, "installation", "plan")) - before; got == 0 {
		t.Errorf("a record %s old was trusted; want the root planned again", infra.FingerprintMaxAge+time.Hour)
	}
}

// agedFingerprintStore answers every read with an Updated age older (or newer)
// than the record's own: the window is the one rule a test cannot reach through
// the store, which writes the time it read.
type agedFingerprintStore struct {
	infra.FingerprintStore
	age time.Duration
}

func (s agedFingerprintStore) Read(ctx context.Context, root string) (infra.Fingerprint, time.Time, bool, error) {
	fp, _, ok, err := s.FingerprintStore.Read(ctx, root)
	return fp, time.Now().Add(-s.age), ok, err
}

// TestPlanOnlyWritesNoFingerprint: --plan-only changes nothing outside this
// machine, and a record is exactly that — a claim about what an apply did.
func TestPlanOnlyWritesNoFingerprint(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	_, res, err := installationRun(t, r, &initOptions{planOnly: true})
	if err != nil {
		t.Fatalf("the plan-only run was refused: %v", err)
	}
	if len(tfRan(t, r, "installation", "plan")) == 0 {
		t.Fatalf("the plan-only run planned nothing; want the plan it is for\n%+v", res.Stages)
	}
	if _, _, ok := storedRootFingerprint(t, r); ok {
		t.Error("the plan-only run stored a fingerprint; want none: nothing was applied")
	}
}

// TestDeferredChangeWritesNoFingerprint: a run that leaves a change for a later
// update records nothing about this root. A record written here would make the
// next run skip the installation root before the step that finishes the
// retirement is reached, and the retirement would never converge.
func TestDeferredChangeWritesNoFingerprint(t *testing.T) {
	r, _, kept := retireJobsRig(t)
	registerInstallation(t, r.initRig)
	fakeTerminal(t)
	if out, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the first update was refused: %v\n%s\n%s", err, out, errOut)
	}
	// The first update settled the root, so a record exists; the second must
	// leave it as it was.
	before, _, hadBefore := storedRootFingerprint(t, r.initRig)
	enrolLanded(t)
	// A profile job the config no longer declares, with a run on it: the one
	// retirement an update leaves for a later one (J5a).
	gone := gcp.ProfileJobName("legacy", "base")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: gone, Profile: true, Labels: profileJobStateLabels("legacy", "base")})}
	r.run.AddJob(gone, "2", "8Gi")
	r.run.SetJob(gone, profileJobStateLabels("legacy", "base"), "image")
	writePrevVars(t, r, map[string]any{infra.ProfileJobsKey: map[string]any{
		gone: map[string]any{"profile": "legacy", "entry": "base", "job": gone},
	}})
	r.save(t)
	r.run.Start(gone)

	// An input of the root moves too, or the record of the first update covers it.
	out, errOut, err := executeStdin(t, "aurora\n", "update", "--alert-email", "ops@example.com")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update that left the job in place was refused: %v\n%s", err, s)
	}
	if !strings.Contains(out, "left for a later update") {
		t.Fatalf("the run retired nothing it needed to leave; this fixture is not the deferred state:\n%s", s)
	}
	if after, _, ok := storedRootFingerprint(t, r.initRig); ok && (!hadBefore || after.Hash != before.Hash) {
		t.Error("the run stored a fingerprint over a change it left for a later update; want none: the next run would skip past the retirement")
	}
}

// TestAgentSessionWritesNoFingerprint: a coding agent's session makes no cloud
// write, and a record is one — the next run, in the owner's own terminal, has
// to plan the root itself.
func TestAgentSessionWritesNoFingerprint(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := installationRun(t, r, &initOptions{yes: true}); err != nil {
		t.Fatalf("the agent's run was refused: %v", err)
	}
	if _, _, ok := storedRootFingerprint(t, r); ok {
		t.Error("an agent's session stored a fingerprint; want none: the record is a cloud write")
	}
}

// TestNoFingerprintPlansAsBefore: an installation that has never recorded one
// plans exactly as it did before this change, and the clean apply is what
// records the first.
func TestNoFingerprintPlansAsBefore(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	if _, _, ok := storedRootFingerprint(t, r); ok {
		t.Fatal("the rig starts with a stored fingerprint; want the state of an installation that has never had one")
	}
	_, res, err := installationRun(t, r, &initOptions{yes: true})
	if err != nil {
		t.Fatalf("the run was refused: %v", err)
	}
	if got := len(tfRan(t, r, "installation", "plan")); got != 1 {
		t.Errorf("the run planned the installation root %d times; want 1, as it always did", got)
	}
	s := installationResult(t, res)
	if s.State != initflow.Changed {
		t.Errorf("the installation stage reports %s %q; want the apply this run made", s.State, s.Detail)
	}
	if _, _, ok := storedRootFingerprint(t, r); !ok {
		t.Error("the clean apply stored no fingerprint; want the record the next run skips on")
	}
}

// TestInstallationRootPlannedOnce: the update door enters the installation root
// once per stage that needs it (the installation stage, the policy stage, the
// credentials-service stage), and each entry plans it only when an input moved
// since the plan before it — so the number of plans is one, plus one per input a
// stage moved, and never a plan without a move (D3464, D3477). A regression that
// plans the root again on the same inputs is what this pins.
func TestInstallationRootPlannedOnce(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	plans := len(tfRan(t, r.initRig, "installation", "plan"))
	moved := strings.Count(out, "moved since this run planned it")
	// The outputs already carry the service's URL, so the audience rides the
	// first plan rather than one of its own (D4443).
	if plans == 0 {
		t.Fatal("the update planned the installation root not at all")
	}
	if plans != moved+1 {
		t.Errorf("the update planned the installation root %d times and named a moved input %d times; want one plan per input state — one, plus one for each move a stage made (D3477, D4443)\n%s", plans, moved, out)
	}
}

// TestConvergedRootIsNotPlannedAgain: a step between two entries of one run can
// write the installation root's tfvars back with the bytes the entry before it
// already planned — a writer whose change is nothing — and the second entry has
// no input of its own to plan. It serves the first plan's outputs and the root
// is not planned again: the replan a stage like that used to force is the churn
// item 3 of the brief is about. A store that never answers a record makes the
// second entry decide on its own bytes alone, which is the rule under test.
func TestConvergedRootIsNotPlannedAgain(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	real := rootFingerprints
	rootFingerprints = func(*infra.Clients, string) infra.FingerprintStore { return noStoredFingerprint{} }
	t.Cleanup(func() { rootFingerprints = real })

	e := rigEngine(t, r, &initOptions{yes: true})
	for i := 1; i <= 2; i++ {
		stages := []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}
		if _, err := initflow.Run(t.Context(), stages, e.options()); err != nil {
			t.Fatalf("entry %d was refused: %v", i, err)
		}
	}
	if got := len(tfRan(t, r, "installation", "plan")); got != 1 {
		t.Errorf("the run planned the installation root %d times; want 1: the second entry was handed the bytes the first one planned and had nothing to find", got)
	}
	if out := e.r.w.(*syncBuf).String(); strings.Contains(out, "moved since this run planned it") {
		t.Errorf("the second entry read its own unchanged tfvars as a move:\n%s", out)
	}
}

// TestStageThatMovesTheTFVarsForcesThePlan is the reuse's other half, and the
// half that may not regress into skipping an apply: the first plan's outputs
// are served again only while the bytes are the ones that plan was made from.
// A step between the two entries that writes a DIFFERENT document — the
// credentials-service stage's own write of an image, the orchestrator's block,
// any of them — is a real input moving, and the second entry has to plan it.
// Without this the reuse would answer for a root the run really has to
// converge, which is the silent skip the moved == "" fence exists to prevent.
func TestStageThatMovesTheTFVarsForcesThePlan(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	real := rootFingerprints
	rootFingerprints = func(*infra.Clients, string) infra.FingerprintStore { return noStoredFingerprint{} }
	t.Cleanup(func() { rootFingerprints = real })

	e := rigEngine(t, r, &initOptions{yes: true})
	entry := func() {
		t.Helper()
		stages := []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}
		if _, err := initflow.Run(t.Context(), stages, e.options()); err != nil {
			t.Fatalf("the entry was refused: %v", err)
		}
	}
	entry()
	// The step between them writes the hop's block into the root's tfvars: a
	// document the first plan never saw, of the shape every one of the four
	// writers above leaves behind.
	now, err := e.wd.Vars()
	if err != nil {
		t.Fatalf("reading the installation's tfvars: %v", err)
	}
	next, err := infra.SetVoiceService(now, infra.VoiceServiceSpec{
		AccountID: "aurora-voice", Service: "aurora-voice",
		Image: "eu.gcr.io/aurora/fugaro-voice:" + convergeRelease,
	})
	if err != nil {
		t.Fatalf("writing the hop's block: %v", err)
	}
	if err := e.wd.WriteVars(next); err != nil {
		t.Fatalf("writing the installation's tfvars: %v", err)
	}
	entry()
	if got := len(tfRan(t, r, "installation", "plan")); got != 2 {
		t.Errorf("the run planned the installation root %d times; want 2: the second entry was handed a document the first plan was not made from", got)
	}
	if out := e.r.w.(*syncBuf).String(); !strings.Contains(out, "moved since this run planned it") {
		t.Errorf("the second entry replanned without naming the input that moved:\n%s", out)
	}
}

// TestRootPlannedAgainIsNotServedFromBeforeTheApply: what a converged plan left
// for a root is served only for the bytes that plan was made from, and never
// once the root has been planned again. Three entries: the first plans a
// document and finds nothing, so its outputs are saved; a step writes a
// different document and the second entry plans and APPLIES it; the third is
// handed those same bytes again. Serving the first plan's outputs there would
// skip a plan and the apply under it, and hand the steps after outputs from
// before the installation converged — an orchestrator block that apply never
// landed among them (orchestratorApplied). Three plans, not two.
func TestRootPlannedAgainIsNotServedFromBeforeTheApply(t *testing.T) {
	r := newInitRig(t)
	r.installationState(t)
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	real := rootFingerprints
	rootFingerprints = func(*infra.Clients, string) infra.FingerprintStore { return noStoredFingerprint{} }
	t.Cleanup(func() { rootFingerprints = real })

	e := rigEngine(t, r, &initOptions{yes: true})
	entry := func(i int) {
		t.Helper()
		stages := []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}
		if _, err := initflow.Run(t.Context(), stages, e.options()); err != nil {
			t.Fatalf("entry %d was refused: %v", i, err)
		}
	}
	entry(1)
	// The step between them writes a document the first plan was not made from:
	// a change with work to do, so the second entry applies it.
	now, err := e.wd.Vars()
	if err != nil {
		t.Fatalf("reading the installation's tfvars: %v", err)
	}
	next, err := infra.SetVoiceService(now, infra.VoiceServiceSpec{
		AccountID: "aurora-voice", Service: "aurora-voice",
		Image: "eu.gcr.io/aurora/fugaro-voice:" + convergeRelease,
	})
	if err != nil {
		t.Fatalf("writing the hop's block: %v", err)
	}
	if err := e.wd.WriteVars(next); err != nil {
		t.Fatalf("writing the installation's tfvars: %v", err)
	}
	r.script["plan"] = map[string]any{"exit": 2}
	r.save(t)
	entry(2)
	entry(3)
	if got := len(tfRan(t, r, "installation", "plan")); got != 3 {
		t.Errorf("the run planned the installation root %d times; want 3: the second entry applied a change, so the third may not read the first plan's outputs", got)
	}
}

// noStoredFingerprint is a store with no record ever: the entry after the first
// plan has only its own bytes to go on.
type noStoredFingerprint struct{}

func (noStoredFingerprint) Read(context.Context, string) (infra.Fingerprint, time.Time, bool, error) {
	return infra.Fingerprint{}, time.Time{}, false, nil
}

func (noStoredFingerprint) Write(context.Context, infra.Fingerprint) error { return nil }

// TestInstallationRootReplanNamesInput is the productive half of the same rule:
// the stages after the installation stage write the installation root's tfvars
// (the credentials service's entry, the orchestrator's block), and a plan made
// after one of those writes must say which input moved rather than replanning
// silently.
func TestInstallationRootReplanNamesInput(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	plans := len(tfRan(t, r.initRig, "installation", "plan"))
	if plans < 2 {
		t.Fatalf("the update planned the installation root %d times; want the plan each later stage's own write forces", plans)
	}
	want := fmt.Sprintf("the installation root's %s moved since this run planned it: planning it once more", infra.VarsFile)
	if !strings.Contains(out, want) {
		t.Errorf("the update replanned the installation root without naming the input that moved; want a line reading %q\n%s", want, out)
	}
}

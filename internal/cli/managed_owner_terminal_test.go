package cli

//fugaro:labels managed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// managed_owner_terminal_test.go is the owner's ruling of 2026-11-06 as the
// no-prompt policy leaves it (T7, docs/no-prompt-policy): a person at a real
// terminal is asked nothing at a confirmation — no step of these is answered by
// a name typed under the banner, data loss and secret values included, and
// --ask is the one flag that puts a question back — and a step nobody is at the
// terminal for is left for the user, unless the run's own cover announced it:
// the gate's read answers for that one in a pipe too (check 292).
//
// Each test below is one of the ruling's cases, and each is run in the worlds
// that have to be told apart — the same run with a coding agent's marker in the
// environment, the same run on a project that is NOT managed, and the same run
// with nobody at the terminal at all (stdin a pipe, managed marks and no
// --yes) — because what a step that still needs a confirmation gets is about
// WHO is at the terminal and never about what the gate admitted; a step the
// run's own cover announced is the one exception, and the gate's read answers
// for it in a pipe exactly as it does at the owner's terminal (check 292). The
// mutations the file exists to catch are the tempting ones: reading "a terminal"
// as "the owner" (a coding agent's session has a terminal too, and the marker
// read in PersonAtTheTerminal is the whole of what keeps an agent out of these
// writes), reading the ruling as one about the project rather than about the
// session (a project that is not managed prints the gate's own sentence
// nowhere), dropping the terminal itself out of the predicate — a pipe carries
// no marker, so a run nobody is at reads exactly like the owner's own, and an
// arm that asked only the marker would write there — and taking the covered
// branch's answer away from a session nobody is at, which is check 292 itself.
//
// The rigs are managed_money_steps_test.go's managedTerminalUpdate (the gate
// read once, beside the loop, in the owner's own session, and the same rig with
// stdin a pipe), its no-terminal sibling below, and updateRig's own helpers;
// the data-loss case is asserted through the very call the --forget rollback
// makes, because what a destructive step is handed is that call and not a
// step's.

// managedUpdateNoTerminal is managedTerminalUpdate's rig in the world a person
// is not in: the same managed marks, the same one read beside the loop, and
// stdin a pipe instead of a fake terminal, so the gate stands in for the run
// and PersonAtTheTerminal is false for the half of it that is not about the
// marker. No --yes is passed: a flag is what a run nobody is at must not be
// able to lean on, and this rig is what says so.
func managedUpdateNoTerminal(t *testing.T) (*initRig, *initEngine, *syncBuf) {
	t.Helper()
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	noAgentSession(t)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	out := atNoTerminal(e)
	e.gateRun(t.Context())
	if !e.r.gateStandsIn() {
		t.Fatalf("the rig's gate did not stand in for the run:\n%s", out)
	}
	return r, e, out
}

// TestManagedOwnerTerminalOrdinaryStepWithNobodyAtTheTerminal is the other half
// of the owner's own sentence, and the half a reader of it gets wrong: the
// ruling is about a PERSON at the terminal, so a step that still needs the run's
// confirmation reads there exactly as it did — a pipe cannot type and nothing
// is read. Both steps are asserted, because the arm is drawn at the plan's cover
// and the two arrive at it differently:
//
//   - the covered one is a step the review's cover announced, and a session
//     nobody is at takes it the way the owner's own terminal does (check 292,
//     the owner's, 2026-11-26): the gate's own read stands in for the run there
//     too, so the step proceeds with nothing typed and reads the gate's
//     sentence. It is not a way past the read — a project whose marks did not
//     answer, --ask, --json and --non-interactive keep the confirmation, and
//     the gate's own verdict on the plan's document is asked before any of
//     this — and it is what makes a managed project's update converge in a
//     session no person is at rather than leave every covered step with a
//     confirmation nobody can give.
//   - the one outside the review keeps the note and the confirmation: a plan the
//     review did not announce is exactly the plan that may delete, replace or
//     remove an IAM grant, and the gate has no verdict for it either (the
//     refusal is why the step never reaches a confirmation at all,
//     TestManagedOwnerTerminalRefusedPlanIsNotApplied).
func TestManagedOwnerTerminalOrdinaryStepWithNobodyAtTheTerminal(t *testing.T) {
	for _, tc := range []struct {
		name       string
		what       string
		notCovered string
		proceeds   bool
	}{
		{"covered", "writes the Terraform state bucket (cents a month)", "", true},
		{"outside the review", "applies the plan as shown", "the plan is outside what the review announced (a destroy of one resource)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e, out := managedUpdateNoTerminal(t)
			e.r.review = &runReview{state: reviewTaken}

			ok, err := e.r.askOrdinary(tc.what, tc.notCovered)
			if err != nil {
				t.Fatalf("a run nobody is at was refused with an error rather than asked: %v\n%s", err, out)
			}
			if ok != tc.proceeds {
				t.Fatalf("askOrdinary with nobody at the terminal = %v, want %v:\n%s", ok, tc.proceeds, out)
			}
			if tc.notCovered == "" {
				if !strings.Contains(out.String(), initflow.GateOrdinary()) {
					t.Errorf("the step the run announced does not say what covers it with nobody at the terminal:\n%s", out)
				}
				if strings.Contains(out.String(), "⚠ CONFIRM") {
					t.Errorf("a step nothing is asked about printed the confirmation banner:\n%s", out)
				}
			} else {
				// update applies it as a terminal does, after the banner.
				if !strings.Contains(out.String(), "⚠ CONFIRM (project "+initProjectName+", GCP project "+initProject+"): "+tc.what) {
					t.Errorf("a run nobody is at was not shown the step:\n%s", out)
				}
				if !strings.Contains(out.String(), tc.notCovered+"; it is shown and then applied\n") {
					t.Errorf("the step's own note was not printed:\n%s", out)
				}
				if strings.Contains(out.String(), initflow.GateOrdinary()) {
					t.Errorf("a step the review did not announce read the sentence of the ones it did:\n%s", out)
				}
			}
			if strings.Contains(out.String(), initflow.OwnerProceeded()) {
				t.Errorf("a run nobody is at read the sentence written for the owner's own terminal:\n%s", out)
			}
			if strings.Contains(out.String(), "confirmed by --yes") {
				t.Errorf("a run nobody is at was told a flag it did not pass confirmed the step:\n%s", out)
			}
		})
	}
}

// TestManagedOwnerTerminalRunCoversNeedsTheGateWhereNobodyIsAt is the pipe
// branch's own boundary (init_review.go's runCovers, check 292), and the check
// no other case here draws: a session nobody is at takes the run's one
// confirmation the way the owner's own terminal does only where the gate's read
// stands in for the run — a project Fugaro owns. "Nobody is at the session" is
// not an answer by itself: a pipe carries no marker, so it reads exactly like
// the owner's own terminal, and a project that is not managed has no mark that
// answered and no gate to stand in. The covered step of such a run reaches its
// own confirmation — the banner, and nothing typed — exactly as it does at the
// owner's terminal, and a run that quietly covered it would be applying a
// converge's steps on the strength of a pipe alone.
//
// The control is the same pipe on the rig's managed marks: the gate stands in,
// the cover is taken, and the two worlds differ by nothing but the read. The
// mutation it catches is the tempting one of dropping gateStandsIn() from the
// branch — reading "nobody at the session" as sufficient on its own — which
// leaves the managed world green and covers every step of a project that is not
// managed.
func TestManagedOwnerTerminalRunCoversNeedsTheGateWhereNobodyIsAt(t *testing.T) {
	const step = "writes the Terraform state bucket (cents a month)"
	for _, tc := range []struct {
		name    string
		managed bool
		want    bool
	}{
		{"a managed project: the gate's read answers for the pipe", true, true},
		{"not managed: the pipe has no answer to give", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e, out, _ := managedTerminalUpdate(t, tc.managed, false)
			e.r.review = &runReview{state: reviewTaken}

			covered, err := e.r.runCovers()
			if err != nil {
				t.Fatalf("runCovers with nobody at the session answered an error: %v\n%s", err, out)
			}
			if covered != tc.want {
				t.Fatalf("runCovers with nobody at the session = %v, want %v:\n%s", covered, tc.want, out)
			}

			ok, err := e.r.askOrdinary(step, "")
			if err != nil {
				t.Fatalf("the step with nobody at the session was refused with an error: %v\n%s", err, out)
			}
			// update applies what a terminal applies with nothing typed, so the
			// step proceeds either way; only the cover's sentence differs.
			if !ok {
				t.Fatalf("the ordinary step of an update with nobody at the session was not applied:\n%s", out)
			}
			if tc.want {
				if !strings.Contains(out.String(), initflow.GateOrdinary()) {
					t.Errorf("the covered step with nobody at the session does not say what covers it:\n%s", out)
				}
			} else {
				if !strings.Contains(out.String(), "⚠ CONFIRM (project "+initProjectName+", GCP project "+initProject+"): "+step) {
					t.Errorf("the step of a project that is not managed was not asked its own confirmation:\n%s", out)
				}
				if strings.Contains(out.String(), initflow.GateOrdinary()) {
					t.Errorf("a step no gate judged read the sentence of the ones it did:\n%s", out)
				}
			}
			if strings.Contains(out.String(), "confirmed by --yes") {
				t.Errorf("a run nobody is at was told a flag it did not pass confirmed the step:\n%s", out)
			}
		})
	}
}

// TestManagedOwnerTerminalOrdinaryStepTypesNothing: the ordinary steps of the
// converge — the state bucket, the Viewer-read removal — are the ones the run's
// one confirmation used to cover, and on a managed project the owner types
// nothing for them either. The step goes through runCovers' covered branch, as
// it does in a converge, and what is printed for it is the gate's own verdict
// (initflow.GateOrdinary), the sentence the gate's announced steps print where
// their confirmation would have been.
//
// The review here is the converge's own — taken, which is the state the step
// meets in production (init_stages.go sets r.review before any stage runs), not
// the rig's default of none. On the rig alone the step would read
// OwnerProceeded's sentence, the one for a run whose confirmation cannot be
// taken at all (TestManagedOwnerTerminalWithYesReadsNoFlag, the arm's own
// case), which no converge reaches for a step the review's cover admitted.
//
// The assertion about the question is the empty stdin: the rig's terminal has
// nothing to read, so a step that asked would read no answer and report false,
// and `ok` being true is the step having proceeded with nothing typed.
func TestManagedOwnerTerminalOrdinaryStepTypesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		what string
	}{
		{"the state bucket", "writes the Terraform state bucket (cents a month)"},
		{"the Viewer-read removal", "removes project Viewers' read access to the runs bucket"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e, out, _ := managedTerminalUpdate(t, true, true)
			e.r.review = &runReview{state: reviewTaken}

			ok, err := e.r.askOrdinary(tc.what, "")
			if err != nil {
				t.Fatalf("a managed project's own terminal was refused: %v\n%s", err, out)
			}
			if !ok {
				t.Fatalf("the step was not confirmed with nothing typed:\n%s", out)
			}
			if !strings.Contains(out.String(), initflow.GateOrdinary()) {
				t.Errorf("the step does not say why nothing is typed:\n%s", out)
			}
			if strings.Contains(out.String(), initflow.OwnerProceeded()) {
				t.Errorf("a step the review's cover admitted read the sentence of the arm for a step it did not:\n%s", out)
			}
			for _, no := range []string{"Type " + initProjectName, "confirmed by --yes"} {
				if strings.Contains(out.String(), no) {
					t.Errorf("a managed project's own terminal read %q:\n%s", no, out)
				}
			}
		})
	}
}

// TestManagedOwnerTerminalPlanOutsideTheReviewKeepsTheOwnersTerminal is the
// boundary of the sentence above: what is not the run's is a step the run's one
// confirmation would have covered. A plan the review did not announce is the
// plan that may delete, replace or remove an IAM grant — tf.Cover's own
// refusal, the same cover the managed gate judges the step by — so the note
// saying so is printed in both worlds and no arm may quietly treat it as
// covered. At a person's terminal it proceeds, with nothing typed and nothing
// read (T7: the name is gone, --ask is the flag that puts the question back),
// and the one thing the two worlds differ by is the gate's own sentence, which
// is written for a managed project and for nothing else.
//
// The mutation it catches is an arm that answers for a step the review did not
// cover and prints no note — an unannounced plan applying itself as though the
// cover had admitted it.
func TestManagedOwnerTerminalPlanOutsideTheReviewKeepsTheOwnersTerminal(t *testing.T) {
	const notCovered = "the plan is outside what the review announced (a destroy of one resource)"
	for _, tc := range []struct {
		name    string
		managed bool
	}{
		{"managed", true},
		{"not managed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e, out, spy := managedTerminalUpdate(t, tc.managed, true)
			// The note is printed only for a step of a run whose review had
			// already been taken (init_review.go's askOrdinary), which is the
			// state this rig's run is in after its review.
			e.r.review = &runReview{state: reviewTaken}

			ok, err := e.r.askOrdinary("applies the plan as shown", notCovered)
			if err != nil {
				t.Fatalf("the step was refused at a person's own terminal: %v\n%s", err, out)
			}
			if !ok {
				t.Fatalf("the step was left where a person at the terminal can answer it:\n%s", out)
			}
			if spy.read {
				t.Errorf("the run read its own input: nothing is typed at a confirmation any more:\n%s", out)
			}
			if !strings.Contains(out.String(), notCovered+"; it is shown and then applied, and where nobody is at the terminal the run leaves it to you") {
				t.Errorf("the step does not say what the run's confirmation did not cover:\n%s", out)
			}
			if strings.Contains(out.String(), "Type "+initProjectName) {
				t.Errorf("the step was still asked for the project's name:\n%s", out)
			}
			if got := strings.Contains(out.String(), initflow.OwnerProceeded()); got != tc.managed {
				t.Errorf("the managed sentence printed=%v in a project managed=%v:\n%s", got, tc.managed, out)
			}
		})
	}
}

// TestManagedOwnerTerminalOrdinaryStepAdmitsAnAgentSession is the other half of
// the same case, and it is the mutation a "person at a terminal" read as "a
// terminal" would make in the other direction: a coding agent's session is at a
// terminal too, and the marker is the whole of what keeps it out of the OWNER'S
// SENTENCE — the step itself proceeds, because on a managed project the gate
// stands in for the ordinary steps in that session exactly as it does at the
// owner's own terminal (D3425: an agent's update reaches every stage, and the
// images stage is one of them). What the session reads is the sentence written
// for its own case (initflow.AgentProceeded), nothing is typed, and the step's
// banner is never shown: a step no confirmation is asked for may not read as
// one.
//
// The two controls are the other worlds the same read has to be told apart in,
// and each keeps the whole of the refusal: a project whose marks do not answer
// (there is no verdict to read, so the marker is the only fact left), and a step
// the run's confirmation did not cover (the plan that may delete, replace or
// remove an IAM grant is not one the gate stands in for).
func TestManagedOwnerTerminalOrdinaryStepAdmitsAnAgentSession(t *testing.T) {
	agentSessionIn := func(t *testing.T, managed bool) (*initEngine, *syncBuf) {
		t.Helper()
		// After the rig and not before: the rig clears every marker for the
		// worlds that are a person's or nobody's (noAgentSession).
		_, e, out, _ := managedTerminalUpdate(t, managed, true)
		t.Setenv(agentMarkers[0], "1")
		return e, out
	}

	t.Run("a managed project", func(t *testing.T) {
		e, out := agentSessionIn(t, true)
		ok, err := e.r.askOrdinary("writes the Terraform state bucket (cents a month)", "")
		if err != nil || !ok {
			t.Fatalf("a coding agent's session on a managed project got (%v, %v), want the step the gate stands in for:\n%s", ok, err, out)
		}
		if !strings.Contains(out.String(), initflow.AgentProceeded(agentMarkers[0])) {
			t.Errorf("the session does not read the sentence for its own case:\n%s", out)
		}
		for _, owner := range []string{initflow.OwnerProceeded(), initflow.GateOrdinary()} {
			if strings.Contains(out.String(), owner) {
				t.Errorf("a coding agent's session read the line meant for the owner at a terminal:\n%s", out)
			}
		}
		if strings.Contains(out.String(), "⚠ CONFIRM") {
			t.Errorf("a coding agent's session was shown the step's banner, which asks a question nobody put:\n%s", out)
		}
	})

	t.Run("a project whose marks do not answer", func(t *testing.T) {
		e, out := agentSessionIn(t, false)
		ok, err := e.r.askOrdinary("writes the Terraform state bucket (cents a month)", "")
		var refused *initflow.AgentError
		if ok || !errors.As(err, &refused) {
			t.Fatalf("a coding agent's session on a project that is not managed got (%v, %v), want the agent's own refusal:\n%s", ok, err, out)
		}
	})

	t.Run("a step the run's confirmation did not cover", func(t *testing.T) {
		e, out := agentSessionIn(t, true)
		const notCovered = "the plan is outside what the review announced (a destroy of one resource)"
		ok, err := e.r.askOrdinary("applies the plan as shown", notCovered)
		var refused *initflow.AgentError
		if ok || !errors.As(err, &refused) {
			t.Fatalf("a coding agent's session got (%v, %v) for a plan the run did not cover, want the agent's own refusal:\n%s", ok, err, out)
		}
	})
}

// TestManagedOwnerTerminalUnmanagedKeepsTheOwnersTerminal: what a project's
// marks did not answer changes nothing about the person in front of it. The
// same empty terminal, the same step, and the same answer — the step proceeds
// with nothing typed and nothing read, exactly as in a managed project — and
// the one thing a project that is not managed does not print is the gate's own
// sentence, which is written for a project the gate stands in for.
func TestManagedOwnerTerminalUnmanagedKeepsTheOwnersTerminal(t *testing.T) {
	_, e, out, spy := managedTerminalUpdate(t, false, true)

	ok, err := e.r.askOrdinary("writes the Terraform state bucket (cents a month)", "")
	if err != nil {
		t.Fatalf("a project that is not managed was refused at a person's terminal: %v\n%s", err, out)
	}
	if !ok {
		t.Fatalf("a project that is not managed left a step a person at the terminal can answer:\n%s", out)
	}
	if spy.read {
		t.Errorf("the run read its own input: nothing is typed at a confirmation any more:\n%s", out)
	}
	if strings.Contains(out.String(), "Type "+initProjectName) {
		t.Errorf("a project that is not managed was still asked for the project's name:\n%s", out)
	}
	if strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("a project that is not managed read the managed sentence:\n%s", out)
	}
}

// TestManagedOwnerTerminalInstallationFlagKeepsTheOwnersTerminal is the
// boundary every arm in this file is drawn at, and it is the one a reader of
// the ruling gets wrong: the exception is decided under the gate's own READ, so
// a run whose own arguments shape the installation has nothing to act on. Such
// a run is refused the gate before any mark is read (shapesTheInstallation),
// gateRun returns without one, r.gate stays nil and gateStandsIn() is false —
// so an ordinary step of that run is the person's own at the terminal, with
// nothing typed and nothing read (T7), on a managed project exactly as on any
// other, and the sentence the shaped run does not print is the gate's, which it
// never read a mark for.
//
// The flags are what the live checks use: `fugaro update --firebase-project` is
// the command whose database step check 82 writes down, and it is an
// installation flag, so the step is the owner's own there and the operator
// reading the check is looking at the step it names. The rig asserts the reason
// and not only the outcome — the gate is nil, so no arm anywhere could have
// answered for this step — and the control is the same step on the same rig
// without the flag, which is TestManagedOwnerTerminalOrdinaryStepTypesNothing.
//
// The mutation it catches is an owner arm drawn at the door rather than at the
// read — `initflow.PersonAtTheTerminal(r.conditions())` alone, or beside a
// condition a shaped run satisfies: it would take a step of a run the gate
// never judged, which is the one direction a shaped run's confirmations must
// not move.
func TestManagedOwnerTerminalInstallationFlagKeepsTheOwnersTerminal(t *testing.T) {
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	noAgentSession(t)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, firebase: "proj-1234"})
	out := atTerminal(t, e, "")
	spy := &readSpy{Reader: strings.NewReader("")}
	e.r.cmd.SetIn(spy)
	e.gateRun(t.Context())
	if e.r.gateable() {
		t.Fatalf("the rig's run is gateable, so it is not the case this test is about:\n%s", out)
	}
	if e.r.gate != nil {
		t.Fatalf("a run that shapes the installation read the managed marks:\n%s", out)
	}
	if e.r.gateStandsIn() {
		t.Fatalf("the gate stands in for a run that never read it:\n%s", out)
	}

	ok, err := e.r.askOrdinary("writes the database as listed, and then the local config", "")
	if err != nil {
		t.Fatalf("the step was refused at a person's own terminal: %v\n%s", err, out)
	}
	if !ok {
		t.Fatalf("a shaped run left a step a person at the terminal can answer:\n%s", out)
	}
	if spy.read {
		t.Errorf("the run read its own input: nothing is typed at a confirmation any more:\n%s", out)
	}
	if strings.Contains(out.String(), "Type "+initProjectName) {
		t.Errorf("the step was still asked for the project's name:\n%s", out)
	}
	if strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("a run that read no mark printed the managed sentence:\n%s", out)
	}
}

// TestManagedOwnerTerminalWithYesReadsNoFlag is the ruling's third item: the
// banner on a plain managed update names no flag, because the run needed none.
// The same step with --yes reads the managed sentence and not "confirmed by
// --yes" — the flag is not asked for and does not decide (initflow's
// PersonAtTheTerminal deliberately ignores it), so an owner who passed it is told
// what actually decided the step rather than that a flag they did not need did.
//
// This is also the OwnerProceeded arm's own case: with the flag the run's one
// confirmation cannot be taken (initflow.CanConfirmRun is false where
// PersonAtTheTerminal is true, and --yes is the only condition they differ on),
// so a converge reaches that arm here and nowhere else. A step the review's
// cover did admit keeps the gate's verdict instead, which
// TestManagedOwnerTerminalOrdinaryStepTypesNothing pins.
func TestManagedOwnerTerminalWithYesReadsNoFlag(t *testing.T) {
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	noAgentSession(t)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, yes: true})
	out := atTerminal(t, e, "")
	e.gateRun(t.Context())
	if !e.r.gateStandsIn() {
		t.Fatalf("the rig's gate did not stand in for the run:\n%s", out)
	}

	ok, err := e.r.askOrdinary("writes the Terraform state bucket (cents a month)", "")
	if err != nil || !ok {
		t.Fatalf("the step was not confirmed with nothing typed (%v, %v):\n%s", ok, err, out)
	}
	if !strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("the step does not say why nothing is typed:\n%s", out)
	}
	if strings.Contains(out.String(), "confirmed by --yes") {
		t.Errorf("a managed project's own terminal was told a flag confirmed a step it did not need:\n%s", out)
	}
}

// TestManagedOwnerTerminalAnchorWritesWithoutAsking: the fugaro.yaml anchor's
// write is one of the steps a person meets during `fugaro update`, and it goes
// the way every confirmation does — the diff is still printed, the file is
// written, and nothing is typed and nothing is read (T7: the y/N it used to
// take is gone, and --ask is the flag that puts the question back). It is
// written at a person's terminal in a project that is not managed too, and the
// one thing the two worlds differ by is the gate's own sentence: the managed
// project prints it, and a project that is not managed prints none.
//
// The control is the same call with a coding agent's marker in the environment:
// the write's own confirmation is confirmNow, so the marker refuses it before
// anything is read, exactly as it does at every other step of the run.
func TestManagedOwnerTerminalAnchorWritesWithoutAsking(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
		agent   bool
	}{
		{"managed", true, false},
		{"managed, an agent's session", true, true},
		{"not managed", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e, out, spy := managedTerminalUpdate(t, tc.managed, true)
			if tc.agent {
				t.Setenv(agentMarkers[0], "1")
			}
			path := filepath.Join(t.TempDir(), "fugaro.yaml")
			old := []byte("name: aurora\n")
			if err := os.WriteFile(path, old, 0o600); err != nil {
				t.Fatal(err)
			}
			a := &anchorEdit{path: path, id: initProject, old: old,
				out: []byte("name: aurora\ngcp_project: " + initProject + "\n"), changed: true}

			written, err := e.r.writeAnchor(a, initflow.Env{Interactive: true}, false)
			got, rerr := os.ReadFile(path)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if tc.agent {
				var refused *initflow.AgentError
				if !errors.As(err, &refused) {
					t.Fatalf("a coding agent's session got (%v, %v), want the agent's own refusal:\n%s", written, err, out)
				}
				if written || string(got) != string(old) {
					t.Errorf("the line was written in a coding agent's session:\n%s", out)
				}
				if strings.Contains(out.String(), initflow.OwnerProceeded()) {
					t.Errorf("a coding agent's session read the owner's own sentence:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("the anchor's write failed at a person's own terminal: %v\n%s", err, out)
			}
			if !written || string(got) != string(a.out) {
				t.Errorf("a person's own terminal did not write the line (written %v):\n%s", written, out)
			}
			if spy.read {
				t.Errorf("the write read its own input: nothing is typed at a confirmation any more:\n%s", out)
			}
			for _, no := range []string{"[y/N]", "Type " + initProjectName, "confirmed by --yes"} {
				if strings.Contains(out.String(), no) {
					t.Errorf("a person's own terminal read %q:\n%s", no, out)
				}
			}
			if got := strings.Contains(out.String(), initflow.OwnerProceeded()); got != tc.managed {
				t.Errorf("the managed sentence printed=%v in a project managed=%v:\n%s", got, tc.managed, out)
			}
		})
	}
}

// TestManagedOwnerTerminalAnchorWritesNothingWithNobodyAtTheTerminal is the
// anchor's other half: the same line, the same managed project, and stdin a
// pipe. The arm is the owner's own terminal's, so a run nobody is at writes
// nothing and is handed the line to add instead — the diff is printed either
// way, and the write the ruling makes for the owner is not one a pipe gets.
// Nothing needs a marker to be refused here: with no terminal, writeAnchor's
// own default arm leaves the file alone, which is the behaviour an arm that
// asked only about the marker would have replaced.
func TestManagedOwnerTerminalAnchorWritesNothingWithNobodyAtTheTerminal(t *testing.T) {
	_, e, out := managedUpdateNoTerminal(t)
	path := filepath.Join(t.TempDir(), "fugaro.yaml")
	old := []byte("name: aurora\n")
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &anchorEdit{path: path, id: initProject, old: old,
		out: []byte("name: aurora\ngcp_project: " + initProject + "\n"), changed: true}

	written, err := e.r.writeAnchor(a, initflow.Env{}, false)
	if err != nil {
		t.Fatalf("the anchor's write failed: %v\n%s", err, out)
	}
	if written {
		t.Errorf("the line was written with nobody at the terminal:\n%s", out)
	}
	got, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != string(old) {
		t.Errorf("the file changed with nobody at the terminal:\n%s", got)
	}
	if !strings.Contains(out.String(), "to let teammates use this installation without setup, add this line to "+path) {
		t.Errorf("a run nobody is at was not handed the line to add:\n%s", out)
	}
	if strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("a run nobody is at read the sentence written for the owner's own terminal:\n%s", out)
	}
}

// TestManagedOwnerTerminalLayerWritesWithoutAsking: the project layer stage's
// three writes — seeding the local file from the published layer, publishing
// the file, and D854's re-seed — are the stage's own confirmations, and a
// person at a managed project's terminal types nothing for any of them. What
// they read instead is the plan the stage printed above (the file, the object,
// the generation, and the backup a re-seed leaves) and OwnerProceeded's
// sentence: a layer publish rewrites a document every repository resolves
// against, but it loses no data — the write is conditional on the generation
// the run read, and a re-seed keeps the file it replaces beside it — and takes
// no secret value, which is the whole of what the ruling leaves asked.
//
// The control is the same seed on a project that is not managed: the same
// empty terminal seeds the same file, and the only thing that differs is the
// sentence — the gate's own is not printed for a project the marks did not
// answer "managed" for. Nothing is typed there either (T7,
// docs/no-prompt-policy: the project's name this used to ask for is gone), and
// the banner above is the whole of what the person reads.
func TestManagedOwnerTerminalLayerWritesWithoutAsking(t *testing.T) {
	t.Run("managed", func(t *testing.T) {
		r := newLayerRig(t, testProjectLayer)
		r.managedRuns(t, initProjectName, initProject)
		isolateGateCredentials(t)
		noAgentSession(t)
		fakeTerminal(t)

		out, errOut, err := executeStdin(t, "", "update")
		if err != nil {
			t.Fatalf("a managed project's own terminal did not seed the layer: %v\n%s%s", err, out, errOut)
		}
		data, rerr := os.ReadFile(localLayerPath(t))
		if rerr != nil {
			t.Fatalf("the local layer file was not seeded with nothing typed: %v\n%s%s", rerr, out, errOut)
		}
		if string(data) != layerAfterUpdate(t, testProjectLayer) {
			t.Errorf("the local layer file is not the published layer:\n%s", data)
		}
		if all := out + errOut; !strings.Contains(all, initflow.OwnerProceeded()) {
			t.Errorf("the seed does not say why nothing is typed:\n%s", all)
		}
		if all := out + errOut; strings.Contains(all, "Type "+initProjectName) {
			t.Errorf("a managed project's own terminal was asked for the project's name:\n%s", all)
		}
	})

	t.Run("not managed", func(t *testing.T) {
		r := newLayerRig(t, testProjectLayer)
		noAgentSession(t)
		e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
		out := atTerminal(t, e, "")
		e.r.cmd.SetOut(out) // confirmWrite writes through the command, not through r.w

		if _, err := newLayerStage(e).Apply(t.Context(), initflow.Env{Interactive: true}); err != nil {
			t.Fatalf("a project that is not managed refused a person at its own terminal: %v\n%s", err, out)
		}
		data, rerr := os.ReadFile(localLayerPath(t))
		if rerr != nil {
			t.Fatalf("a project that is not managed did not seed the layer with nothing typed: %v\n%s", rerr, out)
		}
		if string(data) != testProjectLayer {
			t.Errorf("the local layer file is not the published layer:\n%s", data)
		}
		if strings.Contains(out.String(), "Type "+initProjectName) || strings.Contains(out.String(), "to confirm") {
			t.Errorf("a project that is not managed was asked to type something:\n%s", out)
		}
		if strings.Contains(out.String(), initflow.OwnerProceeded()) {
			t.Errorf("a project that is not managed read the managed sentence:\n%s", out)
		}
	})
}

// TestManagedOwnerTerminalLayerPublishReadsTheDiffBeforeTheNote: the publish is
// the one of the stage's three writes that replaces the document every
// repository of the project resolves against, and at a managed owner's terminal
// it is the one the owner is asked nothing for — so the diff above the sentence
// is the whole of what they read in place of the typed name, and it has to be
// above it. publishRepos prints what it replaces and asks the caller's
// confirmation after it, which is the policy stage's own order (m.print before
// policyMigrationConfirm); a note that arrives first is an agreement to a
// publish the owner never read.
//
// Mutation (run, restore): move publishRepos's confirm call above the block
// that prints the replacement, or drop the call — the note then stands before
// the diff, or nothing asks at all, and this test fails.
func TestManagedOwnerTerminalLayerPublishReadsTheDiffBeforeTheNote(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	noAgentSession(t)
	fakeTerminal(t)
	recordLayer(t, localEdit, "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a managed project's own terminal did not publish the layer: %v\n%s%s", err, out, errOut)
	}
	if got, ok := layerObject(t, r); !ok || got != layerAfterUpdate(t, localEdit) {
		t.Fatalf("the local layer file was not published: %q %v\n%s%s", got, ok, out, errOut)
	}
	all := out + errOut
	diff := strings.Index(all, "replacing the repo settings")
	note := strings.Index(all, initflow.OwnerProceeded())
	if diff < 0 {
		t.Fatalf("the publish does not show what it replaces:\n%s", all)
	}
	if note < 0 {
		t.Fatalf("the publish does not say why nothing is typed:\n%s", all)
	}
	if diff > note {
		t.Errorf("the note stands above the diff it is about, so the owner agrees to a publish they have not read:\n%s", all)
	}
	if strings.Contains(all, "Type "+initProjectName) {
		t.Errorf("a managed project's own terminal was asked for the project's name:\n%s", all)
	}
}

// TestManagedOwnerTerminalLayerRefusesAnAgentSession is the layer stage's own
// half of the same case, driven at its own call: a coding agent's session
// writes nothing there and reads no sentence of the owner's, and the
// confirmation it meets is the refusal every session nobody can answer from
// meets (confirmStageWrite: no question is put to it, and the sentence names
// what reaches the step from where it is). The gate is read
// first, so the arm is reachable at all — readUpdateGate answers the marks
// whoever is sitting there, and only PersonAtTheTerminal's marker is what
// keeps the session out. Apply refuses a marker on its own before any of this
// (the loop's agentStage does the same), so the arm itself is asked directly:
// the marker read inside PersonAtTheTerminal is the whole of what stands
// between an agent's session and a write the gate stands in for.
func TestManagedOwnerTerminalLayerRefusesAnAgentSession(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	noAgentSession(t)
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	out := atTerminal(t, e, "")
	e.r.cmd.SetOut(out)
	e.gateRun(t.Context())
	if !e.r.gateStandsIn() {
		t.Fatalf("the rig's gate did not stand in for the run:\n%s", out)
	}
	// The marker goes in after the read, as in every other test here: it is
	// what a run's session is, and the gate's read is not a second one.
	t.Setenv(agentMarkers[0], "1")

	// A config with the rig's own project name is all the arm reads (the name
	// is what confirmStageWrite prints in its banner).
	if err := newLayerStage(e).confirmWrite(&localcfg.Config{Name: initProjectName}, initflow.Env{Interactive: true}, layerSeedWhat); err == nil {
		t.Fatalf("a coding agent's session on a managed project confirmed the layer's write:\n%s", out)
	}
	if _, err := newLayerStage(e).Apply(t.Context(), initflow.Env{Interactive: true}); err == nil {
		t.Fatalf("a coding agent's session on a managed project seeded the layer with nothing typed:\n%s", out)
	}
	if _, rerr := os.Stat(localLayerPath(t)); !errors.Is(rerr, os.ErrNotExist) {
		t.Errorf("the local layer file was seeded in a coding agent's session: %v", rerr)
	}
	if strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("a coding agent's session read the owner's own sentence:\n%s", out)
	}
}

// TestManagedOwnerTerminalLayerSeedsWithNobodyAtTheTerminal: a pipe carries no
// marker, and the seed is this machine's own file, so it is written with one
// line (D4846) and never with the owner's own sentence.
func TestManagedOwnerTerminalLayerSeedsWithNobodyAtTheTerminal(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	noAgentSession(t)
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	out := atNoTerminal(e)
	e.r.cmd.SetOut(out)
	e.gateRun(t.Context())
	if !e.r.gateStandsIn() {
		t.Fatalf("the rig's gate did not stand in for the run:\n%s", out)
	}

	if _, err := newLayerStage(e).Apply(t.Context(), initflow.Env{}); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if _, rerr := os.Stat(localLayerPath(t)); rerr != nil {
		t.Errorf("the local layer file was not seeded: %v", rerr)
	}
	if strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("a run nobody is at read the sentence written for the owner's own terminal:\n%s", out)
	}
}

// TestManagedOwnerTerminalUnverifiedFirebaseKeepsTheOwnersTerminal is that
// boundary at the one production call site that reaches it without a Terraform
// plan: the database write carries no document for the gate to judge, and its
// own notCovered is firebaseReason — a Firebase project this run cannot prove
// is Fugaro's (init_firebase.go's deployDatabase). Nothing judged that write,
// so it is the step's own: the note says why, and at a person's own terminal it
// proceeds with nothing typed and nothing read (T7), reading the gate's
// sentence where the typed name used to be.
func TestManagedOwnerTerminalUnverifiedFirebaseKeepsTheOwnersTerminal(t *testing.T) {
	_, e, out, spy := managedTerminalUpdate(t, true, true)
	e.r.review = &runReview{state: reviewTaken, firebase: func(context.Context) (bool, string) {
		return false, "another project than " + initProject + ", with no Fugaro mark"
	}}
	notCovered := e.r.firebaseReason()
	if notCovered == "" {
		t.Fatalf("the rig's Firebase project is covered, so it is not the case this test is about:\n%s", out)
	}

	ok, err := e.r.askOrdinary("writes the database as listed, and then the local config", notCovered)
	if err != nil {
		t.Fatalf("the database write was refused at a person's own terminal: %v\n%s", err, out)
	}
	if !ok {
		t.Fatalf("a database write no rule judged was left where a person at the terminal can answer it:\n%s", out)
	}
	if spy.read {
		t.Errorf("the run read its own input: nothing is typed at a confirmation any more:\n%s", out)
	}
	if !strings.Contains(out.String(), notCovered+"; it is shown and then applied, and where nobody is at the terminal the run leaves it to you") {
		t.Errorf("the write does not say why it is not covered by the run:\n%s", out)
	}
	if strings.Contains(out.String(), "Type "+initProjectName) {
		t.Errorf("the database write was still asked for the project's name:\n%s", out)
	}
	if !strings.Contains(out.String(), initflow.OwnerProceeded()) {
		t.Errorf("the write does not say why nothing is typed:\n%s", out)
	}
}

// TestManagedOwnerTerminalRefusedPlanIsNotApplied is the same boundary driven
// through the whole command instead of one call: the owner's own terminal, a
// managed project, and a plan the gate refuses on D1549's half — an
// authoritative IAM resource, both created and removed, which is not a document
// Fugaro's own tree writes (the modules grant per member, and a binding is the
// whole policy of its object). Nothing is applied, no OwnerProceeded sentence
// is printed, and the run stops on the gate's own refusal, which is what the
// owner reads: the refusal is the gate's error (managed_gate.go's admit), so
// the step never reaches a confirmation at all, and an arm that answered for
// any plan at all would be applying one the gate refused.
//
// The fixtures are D1549's kind and not the grants this test used to carry:
// since T9 a grant to a member the review did not list is a content finding the
// gate records and warns about rather than refuses
// (TestUpdateManagedOutOfTableGrantAppliesAndIsRecorded), so a plan of those is
// applied and cannot witness the boundary this test exists for. A grant REMOVED
// is no better an arm since DG1a: its class decides it, before either table is
// read (D3427).
func TestManagedOwnerTerminalRefusedPlanIsNotApplied(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan planChange
	}{
		{"an authoritative grant created", change("module.installation.google_storage_bucket_iam_binding.runs", "create")},
		{"an authoritative grant removed", change("module.installation.google_storage_bucket_iam_binding.state", "delete")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := updateRig(t)
			r.managedRuns(t, initProjectName, initProject)
			isolateGateCredentials(t)
			noAgentSession(t)
			fakeTerminal(t)
			updating(t, r)
			r.setPlan(t, tc.plan)

			out, err := updateRun(t, r, "update")
			if err == nil {
				t.Fatalf("a plan the gate refused applied itself:\n%s", out)
			}
			if !strings.Contains(out, "the managed gate did not admit this step") {
				t.Errorf("the run did not stop on the gate's own refusal:\n%s", out)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("a plan the gate refused was applied %d time(s):\n%s", n, out)
			}
			if strings.Contains(out, initflow.OwnerProceeded()) {
				t.Errorf("a plan the gate refused read the sentence written for the steps it admitted:\n%s", out)
			}
		})
	}
}

// TestManagedOwnerTerminalDataLossKeepsTheOwnersTerminal is the case the ruling
// of 2026-11-06 was written around, and it is asserted through the call the
// --forget rollback makes: deleting the log isolation and removing the
// installation from Terraform's state are data loss. Nothing is typed for them
// either (T7, docs/no-prompt-policy: a prompt is a bug, and the y/N --ask puts
// back is the one question left): a person at the terminal is the confirmation
// and the step proceeds having read the banner. With nobody at the terminal it
// is refused instead — that refusal is the whole of what keeps a pipe out of a
// destructive rollback, since a pipe carries no marker — and neither answer
// reads the run's stdin.
//
// The mutation it catches is an arm that confirmed a destructive step for a
// session nobody is at, which is the one direction this file must not move.
func TestManagedOwnerTerminalDataLossKeepsTheOwnersTerminal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
	}{
		{"a person at the terminal", true},
		{"nobody at the terminal", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e, out, spy := managedTerminalUpdate(t, true, tc.terminal)
			e.r.o.forget = true

			err := e.r.confirm("rollback step 1 of 2: applies 0 to add, 0 to change, 3 to destroy: deletes the log isolation (the _Default exclusion, the sink, the view and its grants, the log bucket) and turns registry cleanup off",
				"nothing was applied or forgotten")
			if spy.read {
				t.Errorf("the run read its own input: nothing is typed at a confirmation any more:\n%s", out)
			}
			if strings.Contains(out.String(), "Type "+initProjectName) {
				t.Errorf("the destructive step was still asked for the project's name:\n%s", out)
			}
			if !tc.terminal {
				if err == nil {
					t.Fatalf("a destructive step was confirmed with nobody at the terminal:\n%s", out)
				}
				if !strings.Contains(err.Error(), "nothing was applied or forgotten") {
					t.Errorf("the refusal does not name what it left undone: %v\n%s", err, out)
				}
				if strings.Contains(out.String(), initflow.OwnerProceeded()) {
					t.Errorf("a run nobody is at read the owner's own sentence:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("the destructive step was refused at a person's own terminal: %v\n%s", err, out)
			}
			if !strings.Contains(out.String(), initflow.OwnerProceeded()) {
				t.Errorf("the destructive step does not say why nothing is typed:\n%s", out)
			}
		})
	}
}

// TestManagedOwnerTerminalOrdinaryStepSaysWillDo: a step that no confirmation
// is asked for does not print the banner a question is shown under. The
// managed gate prints its own sentence two lines below — "this project is
// managed, so this step takes no confirmation" — and a ⚠ CONFIRM banner above
// it says the opposite (the owner's feedback of 2026-11-10). What the step
// prints instead is the converge's own word for work nobody is asked about:
// the one its plan view's status uses.
func TestManagedOwnerTerminalOrdinaryStepSaysWillDo(t *testing.T) {
	_, e, out, _ := managedTerminalUpdate(t, true, true)
	e.r.review = &runReview{state: reviewTaken}

	const what = "pins 1 base image(s) to this release's image at the digest its cosign signature was verified for"
	ok, err := e.r.askOrdinary(what, "")
	if err != nil || !ok {
		t.Fatalf("a managed project's own terminal was not let through with nothing typed: %v\n%s", err, out)
	}
	if strings.Contains(out.String(), "⚠ CONFIRM") {
		t.Errorf("a step nothing is asked about printed the confirmation banner:\n%s", out)
	}
	if !strings.Contains(out.String(), "will do (project "+initProjectName+", GCP project "+initProject+"): "+what) {
		t.Errorf("the step does not say in the run's own words what it will do:\n%s", out)
	}
}

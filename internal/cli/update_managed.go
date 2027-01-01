package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_managed.go is `fugaro update` under the managed gate (M1, D1016):
// the door the HARD RULE makes the whole upgrade, which is the door the agent
// must be able to run, and the largest surface in the managed set.
//
// What is here and what is not. The gate itself is internal/managed (D1021,
// M0): Converge, the class rule, the digest. The four things every command in
// the set makes around its own write are internal/cli/managed_gate.go (M6):
// read the two marks per command, ask the ownership question first, re-read
// the marks immediately before the write, and write the audit record for an
// admission and for a refusal alike. What is left — and all that is here — is
// this command's own document and this command's own rules: which stages the
// gate may open, which plan is the document of a step, and the class that
// step's confirmation is.
//
// Why the gate is asked at the STEP and not at the stage (D1022). A stage of
// this run is an engine, and an engine plans, shows, judges and applies one
// saved plan per step — the installation root is fused once and then again
// with the Firebase outputs. The judged document and the applied one have to
// be the same artifact, so the gate is consulted where the plan is in hand,
// between the show and the apply, and the digest it carries is of the bytes
// terraform printed for exactly that plan (tf.TF.ShowJSON). A gate at the
// stage would judge a plan the loop's own preview made and apply whatever the
// step then planned, which is the swap D1022 exists to make impossible.
//
// Why the loop has to know at all. In a coding agent's session nothing is
// applied (initflow.AgentRefusal), so a gate consulted only inside the engine
// would never be reached: the loop is the caller that decides whether a stage
// runs at all, and Options.ManagedGate is how this command tells it that the
// project is managed and this stage is one the gate judges. The stage's own
// steps then judge the documents, and a step the gate refuses comes back as a
// GatedError: the session reads what about the document the gate would not
// admit, in the gate's own sentence, and the step is the user's.
//
// What the gate can never do here. It can only narrow. The two stages it never
// opens keep today's refusal exactly (gateNeverStages): preflight changes
// nothing, and the secrets stage is a value only a person types, so neither has
// a document the gate could read. A step no plan gate may judge is refused by
// the Converge itself, whatever the plan looked like (D1026), and a step the
// gate does not admit falls back to its own confirmation, which in a coding
// agent's session is the refusal it always was.

// gateNeverStages are the stages of a managed run's door the gate never opens
// (D1016, spec §4.2; the never-list D3425 leaves standing). Every other stage
// of the door is one it opens: D3425's rule is that an agent's `update` in a
// managed project reaches every stage — Compute and the retirement beside the
// Terraform roots — so what refuses a step is that step's own judgement, its
// gateStep where it has one and its own confirmation where it has not, and
// never the loop's own refusal for the session.
//
// The two stages here are excluded for what the gate would have to read, not
// for the session's sake: preflight is the environment check and its Apply
// changes nothing at all (init_stages.go), and the secrets stage's whole
// subject is a value only a person types, so there is no document for a verdict
// to be about (spec §3.2). Both answer with their own check before the loop
// reaches them — an answer this set states on purpose rather than leaving to
// what their checks happen to return.
//
// What each admitted stage's own judgement is varies, and that is the gate's
// design rather than an inconsistency: a Terraform stage's step hands the saved
// plan to admit; the rules, policy, workspace, credentials-service and
// version-stamp stages judge the document they are about to write (the
// generation this binary carries, the policy node, the workspace node, the
// service's own plan, the required-CLI stamp); and the stages with no document
// at all — images, the layer, the checkout's own steps, Compute — answer with
// their own confirmations, exactly as they do for a person. What the gate may
// never admit anywhere is a step classed money or permanent (D1026): those stay
// the owner's word whatever a mark says, and each such step's own fence is what
// keeps them (an added member, a widening publish, an irreplaceable delete).
var gateNeverStages = map[string]bool{
	initflow.Preflight: true,
	initflow.Secrets:   true,
}

// initGate is this run's use of the gate: M6's helper, and the one read of the
// two marks the whole run makes.
//
// One read and not one per stage, because the helper's own contract is one
// readManagedGate per command followed by an admit per judged document, and
// because the marks of a project that is being revoked mid-run are re-read
// there (D1024) — where the write is, which is the interval that matters. A
// run that never read has a nil gate (gateUnderway, managedStage): not
// managed, which is every step's confirmation kept exactly as it is today.
type initGate struct {
	g managedGate
	// managed is what the read answered: both marks there, which is the only
	// answer that lets a stage through to the loop. A read that answered "not
	// managed" is this value false, and the two are the same answer to every
	// caller — which is why nothing here counts the reads: the answer cannot
	// change within a run's own read of it, and a re-read before a write is the
	// helper's, not this struct's.
	managed bool
	// readErr is why the read did not answer at all, and it is kept apart from
	// managed on purpose (D2218, amended): "the read failed" and "the project
	// is not managed" are two different facts, and a caller that conflated them
	// would either stop a run over an outage or admit the gate on a project
	// nobody proved is managed. The gate itself reads managed alone — false
	// either way, so no stage of a run whose read failed is admitted — and the
	// one caller that reads this is the head of the engine
	// (requireManagedInstallation, update_selfflag.go), which takes the path a
	// project that is not managed took before this plan: a warning, and the run
	// goes on.
	readErr error
}

// underway is whether this run's gate is open now: the marks were read, they
// said the project is managed, and no admit since has found that it is not.
//
// The second half is asked of the helper (managedGate.revoked) rather than
// copied into managed at each call of admit, because a revocation is detected
// in one place — the helper's own second read, immediately before a write
// (D1024) — and every reader of this answer has to close at the same instant:
// the run's one confirmation, the plugin wiring's y/N, the two IAM removals,
// and the admission of whatever stage comes next. A copy taken at the three
// call sites of this package's gateSteps is a copy the fourth one would not
// take, and the run would be back to applying a step under the gate's sentence
// for a project the last read said is not managed.
func (g *initGate) underway() bool { return g != nil && g.managed && !g.g.revoked }

// factVersion is the version of the creation fact this run's own read of the
// marks answered with, and 0 where it answered none (no object there, an object
// that is not this project's marker, or a read that did not answer at all). Its
// caller asks it of the read itself (initRun.gateRead) and not of the gate: the
// head of every run that converges an installation reads the marks for its own
// stop, and that read answers the same version a run whose door has a gate
// reads (D1015).
//
// It is exported to the converge's steps and not to the plan: what it is for is
// a step that reads the object ITSELF deciding, before its own read, whether
// there is anything there for it to do (update_marker_version.go). A step that
// judged by it what to write would be judging by a fact read at the head of a
// run, which is exactly what D1015 refuses — this is a version the run already
// paid for, used to skip a read and never to stand in for one.
func (g *initGate) factVersion() int {
	if g == nil {
		return 0
	}
	return g.g.marks.Version
}

// gateRun reads the managed project's marks for this run, once, before the
// loop's first stage (update_managed.go's one read per command, D1015).
//
// It is called by the converge beside gateEarly and not lazily by the first
// stage that needs the answer, because the answer is needed by steps that are
// not stages at all: the run's one confirmation (init_review.go's runCovers)
// and the plugin wiring's y/N are reached by a run whose gated stages all have
// nothing to do, and a read made by the first gated stage that applies would
// never happen there.
//
// The read is not made for a run that cannot act on the answer. --plan-only
// applies nothing by its own definition, and a shaped run's own arguments are
// what the gate must never judge, so both pay for no read at all — the same
// property their stages keep, and the reason the plan-only review's closing
// line is written to be true either way (init_review.go).
//
// --ask is decided here, once, right after the read and before the loop: the
// line the flag prints, or the refusal that stops the run. It is the flag's
// only entry point on this door, so there is one place to read what it does
// (managed_ask.go holds the rule and the reasons). A run the gate never covers
// gets its own line instead of a read: --ask has no confirmation to restore in
// a run that applies nothing the gate stands in for, and saying so is truer
// than reading marks to announce that nothing changed.
func (e *initEngine) gateRun(ctx context.Context) error {
	r := e.r
	if r.o.ask && !r.gateable() {
		fmt.Fprintln(r.w, initflow.AskNoGate())
		return nil
	}
	if r.gate == nil && r.gateable() {
		r.gate = readUpdateGate(e, r)
	}
	// The refusal is the user's to read and the run's to stop: it is returned
	// whole (a user error, exit 1), and nothing after it runs — no stage, no
	// write, no record.
	//
	// update is the one door whose --ask turns value entry on (D3347, R18), so a
	// project the marks did not answer "managed" for is not answered with
	// AskUnmanaged's no-op there. Its own line, AskValues, is not this one's
	// either: whether a value is missing and a checkout can be asked about is the
	// secrets stage's fact, and the stage prints the line where it asks
	// (initsecrets.go's sayValues). `fugaro apply` runs the same gate but keeps
	// the flag's plain meaning, so it passes values false.
	return askDecide(r.w, askFlags{ask: r.o.ask, values: r.o.doorName() == updateDoor.name}, r.gateUnderway(), r.conditions())
}

// gateable is whether this door has a gate for this run at all. The two doors
// that converge an installation as it is have one: `fugaro update`, which runs
// the whole stage list, and `fugaro apply`, which runs the steps a management
// command saved for later (docs/composite-commands, D1571). A chain's steps are
// the same stages under the same gate, so a managed project's owner and a
// coding agent's session reach them exactly as they reach update's — and the
// refusal a project that is not managed keeps is that project's own answer, not
// this door's.
//
// A run whose own arguments shape the installation rather than converge it as
// it is (shapesTheInstallation) keeps today's confirmations whole and pays for
// no read: what the gate would judge is a document that argument just wrote,
// which is the one thing it must never do. --plan-only is the same answer for
// the same kind of reason: it applies nothing, so there is nothing for the
// marks to decide.
func (r *initRun) gateable() bool {
	if r.o.planOnly || r.shapesTheInstallation() {
		return false
	}
	return r.o.door == updateDoor.name || r.o.door == applyName
}

// managedStage is initflow.Options.ManagedGate: whether the stage named runs
// under the gate in this session (D1016). The loop asks it in a coding agent's
// session and for the owner at their own terminal, and everything that is not
// a yes is today's refusal — an unreadable mark, a project that is not
// managed, a project whose marks a step's admit has since found gone
// (initGate.underway: the stages after that one are a project that is not
// managed's, and they keep the coding agent's refusal the whole time), one of
// the two stages no gate may open (gateNeverStages), and a run whose own
// arguments shape the installation rather than converge it as it is.
//
// Every other stage is a yes, which is what makes an agent's `update` reach
// every stage of the run (D3425): the loop hands it to the stage, and the
// stage's own steps judge what it writes.
func (e *initEngine) managedStage(name string) bool {
	r := e.r
	// --plan-only applies nothing by its own definition, and the loop asks this
	// before it has looked at the flag: a gate that opened a stage under it
	// would be the one way a plan-only run writes. The flag is asked FIRST,
	// beside the door, so no stage is ever handed to the loop's apply path by
	// a run that may not apply.
	if gateNeverStages[name] || r.o.planOnly || !r.gateable() {
		return false
	}
	if r.gate == nil {
		// The converge reads this once for the whole run (gateRun). This is
		// the same read for a caller that reached a stage without it — the
		// helpers of a test, or an engine that drives the loop itself.
		r.gate = readUpdateGate(e, r)
	}
	return r.gate.underway()
}

// shapesTheInstallation reports whether this run's own arguments shape the
// installation instead of converging it as it is: the installation flags that
// decide what the installation IS or who may act on it
// (initOptions.shapingFlags, and the table docs/ground-rules/agent-flags.md
// holds), the state bucket, the region and the GitHub App ID. The owner's
// delete list is not one of them any more, because no argument writes it
// (D3431): the list stays the owner's own object in the project, and D1011's
// rule below it is unchanged.
//
// Such a run is refused the gate and keeps today's coding-agent refusal, whole
// and unmoved, and the reason is the same one §3.2 gives for the flags
// themselves. --operator, --admin and --budget-admin are the members the
// run's own review lists (accessLists reads them from this run's options into
// the cover's Listed), so a gate asked with one of them would be judging a
// plan against the list that argument just wrote: a plan granting that member
// a role is exactly what §4.1's rules 4 and 5 refuse — an added member — and
// the flag would walk around both by making the addition covered. --budget
// with --billing-account sets the cover's Billing the same way, while
// --replace-image, --expect-digest, --alert-email, --base and the bucket and
// project flags change what the installation IS, which is no converge of a
// document. The state bucket is the same answer (the installation is the
// state it names), and the region and the App ID are the repository work's own
// inputs.
//
// The flags this run takes that only mean something for the installation but do
// NOT shape it are asked no further question than any other flag's: a person
// reading the plan is what decides them. They are three — --registry-cleanup
// and --scheduler-region, which D3425 lifts by name because neither changes
// what the installation is, and --publish-config, which writes the project
// layer and leaves the installation as it is (D3425 as amended; O3). Every
// other installation flag keeps the refusal, and the table in
// docs/ground-rules/agent-flags.md is the exact list of both sides.
//
// It is asked beside the door, before any mark is read, so a session that
// shaped the installation pays for nothing and learns nothing: M6's read is
// not made, no verdict exists, and no record is written — the same property
// --plan-only has, and for the same reason.
func (r *initRun) shapesTheInstallation() bool {
	return len(r.o.shapingFlags()) > 0 || r.o.stateBucket != "" ||
		r.o.cloud.region != "" || r.o.githubAppID != ""
}

// readUpdateGate reads the two marks for this run, once, through M6's helper:
// the marks per command (D1015), and the ownership question before anything is
// judged (D1017).
//
// The budget database is left out of the environment (managedGateEnv.db): the
// question it asks is about the installation's own Realtime Database, and the
// steps this gate judges touch no database at all — the roots it plans are
// Terraform's and the stages that do reach the database (rules, policy) ask
// the question themselves, where the database is in hand, exactly as they do
// today. Every failure here is the zero gate: the marks could not be read, so
// this program cannot prove the project is managed, and an unproven project
// keeps every confirmation it has. The failure itself is kept (initGate.readErr)
// rather than swallowed, so the one caller that has to tell "not managed" from
// "could not read" can (D2218, amended).
//
// The read is memoized on the run (initRun.gateRead): the head of every run
// that converges an installation reads the marks for its own stop
// (requireManagedInstallation), and this gate is that same read rather than a
// second one (D1015 — one read per command).
func readUpdateGate(e *initEngine, r *initRun) *initGate {
	// A gate that was returned at all is a gate that was read: the callers ask
	// r.gate == nil for "this run never read", so every path out of here hands
	// back the struct, with managed left false where the marks said nothing.
	if r.gateRead != nil {
		return r.gateRead
	}
	g := &initGate{}
	r.gateRead = g
	ctx := r.ctx()
	// The environment check first, and for the reason preflightStage is the
	// first stage of every converge: a run whose environment is not this
	// project's is refused by the check, and the marks are not read with a
	// credential that check refuses. The failure is kept as the read's
	// (initGate.readErr): the callers that warn and go on see the outage, and
	// the run's own first stage reports the environment's problem.
	if err := e.environment(); err != nil {
		g.readErr = err
		return g
	}
	// The clients alone, and not setup's whole readiness: this read is made
	// BEFORE the run has decided to do anything, and a run whose project turns
	// out not to be managed must not have paid for the gate in any way a
	// reader could notice — the environment check prints the local config's
	// warnings, and an unmanaged installation has never printed them in a
	// coding agent's session. The clients themselves are the run's, kept for
	// the engines that follow.
	c := e.c
	if c == nil {
		var err error
		if c, err = newInitClients(ctx, e.lc); err != nil {
			g.readErr = err
			return g
		}
		e.c = c
	}
	env := managedGateEnv{lc: e.lc, s: c.Storage, crm: c.CRM}
	facts := managedGateFacts{
		// The door that ran, which is what the record's command field names: an
		// `apply` that recorded itself as an update would tell an owner reading
		// the audit afterwards that a command ran which did not (D1014).
		Subcommand: r.o.doorName(),
		// The session's own arguments as the process has them: what a reader
		// of the record sees is the command line that ran, and this command
		// takes no secret on one.
		Argv:        os.Args[1:],
		Declined:    "nothing was applied",
		AgentMarker: agentMarker(os.Getenv, r.stdinTerminal()),
	}
	gate, err := readManagedGate(ctx, env, facts)
	if err != nil {
		g.readErr = err
		return g
	}
	g.g, g.managed = gate, gate.managed
	return g
}

// gateUnderway is whether this run has the managed gate open: the marks were
// read and they say the project is managed, and no step's admit has since found
// the marks gone (initGate.underway — a project revoked mid-run is a project
// whose confirmations come back at once). It is what a step asks when what it
// needs is not a verdict about its own document but the fact that this run is a
// managed project's — the run's one confirmation (init_review.go), the plugin
// wiring's y/N (init_plugin_stage.go), and the two IAM removals below.
//
// It is not a permission of its own: a step that writes a document the gate
// judges goes through gateStep, and gateUnderway says nothing about any
// document. What it does say is that a prompt this project's owner asked not to
// see (the ruling of 2026-11-01) is replaced here — which is why every caller
// of it is a step whose confirmation the gate does not judge, and never a step
// the gate refused.
func (r *initRun) gateUnderway() bool { return r.gate.underway() }

// gateRestores is whether --ask has a confirmation to put back in this run: the
// marks were read and they answered "managed", at whichever of the two doors
// made that read — `update`'s own gate (r.gate, gateUnderway) or the read
// `fugaro image refresh` makes for itself (r.refresh: openRefreshManaged answers
// non-nil exactly where the marks said managed, and that command's askDecide is
// given this same fact). It is the flag's own rule and not a permission of its
// own: --ask restores the question a managed project's gate replaces, and in a
// project whose marks did not answer "managed" there is no such question, so the
// flag moves nothing and says so (initflow.AskDecision's AskUnmanaged, and the
// line gateRun prints) — which is why initRun.confirmNow asks only here.
func (r *initRun) gateRestores() bool { return r.gateUnderway() || r.refresh != nil }

// asksBack is --ask where the flag has a question to put back, which is the one
// read confirmNow asks its own question on (gateRestores). A project whose
// marks did not answer "managed" has no question for the flag to restore, and
// the flag's own help says so: it is a no-op there, with a sentence
// (AskDecision's AskUnmanaged).
func (r *initRun) asksBack() bool { return r.o.ask && r.gateRestores() }

// restoreAsk is c with --ask answered by the run's own rule (asksBack), the
// form the confirmations shared between stages take (confirmStageWrite): the
// flag as given puts its question to every session that passed it, and
// Conditions.Ask read whole is read twice — as the question to ask, and as the
// owner's own arm of PersonAtTheTerminal, where it takes the person at the
// terminal out of a confirmation the flag has nothing to restore for. The
// managed read is the caller's own fact about the run: initRun.asksBack at the
// run, and policyMigrationConfirm's `managed` at a door that holds no initRun.
func restoreAsk(c initflow.Conditions, ask bool) initflow.Conditions {
	c.Ask = ask
	return c
}

// gateStandsIn is whether the gate stands in for the confirmations it does NOT
// judge document by document — the run's one confirmation (init_review.go's
// runCovers and the ordinary steps it covers), the plugin wiring's y/N
// (init_plugin_stage.go) and the lines the review prints about them. It is
// gateUnderway with --ask struck out, and it is the whole of what the flag does
// to this door beyond its own line: the steps whose documents the gate judges
// ask the same question through initflow.GateStandsIn (gateStep), which
// Conditions.Ask answers false to, and the gate's own read, admit and record
// are untouched either way.
//
// A run with no gate is not this case (r.gate == nil), and neither is one whose
// marks said the project is not managed: both keep every confirmation they
// have, exactly as they did before the managed case existed.
func (r *initRun) gateStandsIn() bool { return r.gateUnderway() && !r.o.ask }

// updateNobodyAt is `fugaro update` with no terminal, which applies what a
// terminal applies with nothing typed. Only update reads it: setup, init and
// image refresh keep their no-terminal refusal.
func (r *initRun) updateNobodyAt() bool {
	return r.o.door == updateDoor.name && !r.o.planOnly && !r.o.forget && initflow.NobodyIsAtTheSession(r.conditions())
}

// gateAdmits is GateStandsIn, plus the update that nobody is at, for a plan the
// gate admitted: GateStandsIn itself stays the terminal's. doc is the plan's
// JSON, nil for a step with none. A grant to a member the review did not
// announce is only a gate warning, so it stops here and falls to confirmPlanned.
func (r *initRun) gateAdmits(m initflow.Managed, doc []byte) bool {
	return initflow.GateStandsIn(r.conditions(), m) ||
		(r.updateNobodyAt() && m.Removes() && !r.unannouncedIn(doc))
}

// unannouncedIn fails closed: a plan that does not parse counts as granting.
func (r *initRun) unannouncedIn(doc []byte) bool {
	if doc == nil {
		return false
	}
	var plan tf.Plan
	if err := json.Unmarshal(doc, &plan); err != nil {
		return true
	}
	if r.accessHeldUnreadable && len(r.grantsUnshown(&plan)) > 0 {
		return true
	}
	return len(r.grantsNotAnnounced(&plan)) > 0
}

// gateLeavesTheIAMCall is whether the one write of these stages that the gate
// has no document for is left to the owner rather than made here: removing
// project Viewers' read access to the state bucket and to the runs bucket is a
// Storage IAM call of its own (infra.RemoveProjectViewers), so D1016's gate — a
// verdict about a document a session may be admitted to — has nothing to judge
// for it, and a session the gate admitted to a plan is not admitted to the call
// beside it.
//
// True only in a coding agent's session, and the terminal is the whole of the
// difference: the owner at their own terminal in a managed project gets no
// prompt for it either (runCovers, the gate's own read of the marks), so the
// call is made there with the line the ordinary path prints, exactly as the
// owner's own run has always made it. Leaving it for an owner who is already
// looking at the screen would be a prompt by another name.
func (r *initRun) gateLeavesTheIAMCall() bool {
	return r.gateUnderway() && agentMarker(os.Getenv, r.stdinTerminal()) != ""
}

// gateProceeded is the line a gate-admitted step prints where its confirmation
// would have been: the agent's own sentence in a coding agent's session, and
// nothing in the owner's own terminal, where the step's record is the whole of
// what is read (gateSentence).
func (r *initRun) gateProceeded() string {
	return gateSentence(agentMarker(os.Getenv, r.stdinTerminal()))
}

// gateSentence is the same choice for a caller that holds the marker rather
// than the run: the settings write's reader is a surface of its own (it is
// handed initflow.Conditions, not an initRun), and a second copy of the rule
// here would be the copy that drifts. Only a coding agent's session reads a
// sentence here: the owner's own terminal reads the step's own record and
// nothing else, because a step that needs no answer may not read as a question
// — the sentence saying which verdict stood in for the confirmation is what
// made it read as one (the owner's run of 2026-11-27/28, and initflow's
// GateProceeded, which no surface prints any more).
func gateSentence(marker string) string {
	if marker != "" {
		return initflow.AgentProceeded(marker)
	}
	return ""
}

// gateNote prints the gate's own sentence under the step it decided, and prints
// nothing where there is none: the one place that decides what a step whose
// confirmation the verdict replaced is read as (gateSentence above).
func gateNote(w io.Writer, sentence string) {
	if sentence != "" {
		fmt.Fprintf(w, "  %s\n", sentence)
	}
}

// gateContentWarning is the line a gated step prints above the rules the gate
// recorded and did not refuse on (D1545). It is the whole of what a reader has
// to understand to read the lines under it — that the plan applies anyway, and
// that the tables are a tripwire rather than a fence — and it names no flag,
// no variable and no mark, because a rule that fired is something to read and
// not something to reach past. It says nothing about the step's confirmation:
// whether the verdict replaces it is decided after this line and elsewhere.
const gateContentWarning = "the gate recorded the rules below and did not refuse this plan on them: they are this step's audit record"

// gateNamesAnIAMCall is the one sentence such a step leaves behind: what is
// still there, why nothing removed it here, and the door the owner's own run
// goes through. It is a warning and not a stop, because the step it stands for
// is a removal of access that Fugaro's own plan does not carry, and a run that
// stopped here would leave the installation half-converged over an IAM call
// the owner's next run makes anyway.
func (r *initRun) gateNamesAnIAMCall(bucket string) string {
	return fmt.Sprintf("project Viewers can still read %s: removing it is an IAM call no plan covers; run %s in your own terminal", bucket, r.o.doorProgram())
}

// gateStep judges one Terraform step's saved plan, and answers whether the
// gate admitted it: true means the step writes under the gate, and false means
// it keeps its own guard and its own confirmation, which is what every step of
// every other run does.
//
// It is called between the show of the plan and the step's own apply, with the
// cover the step's confirmation would have used, so the gate's question and
// the review's are one question. A gated step does NOT run its ordinary guard
// or its ordinary confirmation: the gate is the guard (it runs tf.GuardEntries
// inside managed.Gate, with the owner's list and no session-supplied address)
// and the gate's verdict is the confirmation, which is the whole of D1016. A
// step it does not admit is not refused here — false sends it back to its own
// guard and confirmation, where a session that may not confirm anything is
// refused exactly as it was before this file existed.
//
// AllowDelete is empty, and that is the reading of "tf.Guard with the owner's
// list" this command lands on. Three things say so. The list the owner writes
// with fugaro allow-delete approves deletes in the project's agent-authored
// root, which is what fugaro managed apply applies, and nothing the embedded
// roots plan (managed.DeleteAdvice states it, and initManagedDeleteAdvice says
// the same to a person): a gated step of this run that read it would approve
// removals of Fugaro's own resources the owner never meant to approve there.
// The list is never an argument of a command in the set (D1011, reconciliation
// F6), so an address from a command line is refused rather than honoured —
// and it is refused by the emptiness here rather than by a sentence, because
// nothing this gate admits may read as "pass an address and it will pass". And
// the gate can only narrow: an empty list refuses every delete and every
// replace in these roots (managed.Spec's own rule), which is a subset of what
// D74 requires, never a widening of it.
//
// So an installation whose upgrade deletes something is the owner's to run,
// with the flag they have always passed and the confirmations they have always
// been asked.
//
// upgrade is the one thing the gate is told and the owner's list is not: the
// replaces this binary's own upgrade makes of a grant an earlier release wrote,
// as infra.LauncherGrantUpgrade matched them out of this plan
// (managed.Spec.Upgrade). A launcher's condition is ForceNew, so every
// installation that has not been re-applied since it last changed plans one
// replace per launcher who is not an operator, and a gate that refused it would
// make `fugaro update` two steps — the flag the refusal names, on the owner's
// own terminal — which is the one thing CLAUDE.md's rule about that command
// forbids. It is the installation root's own and no other step's: the
// runs_launcher grants live in that module, and every other call site passes
// nil.
//
// identity is the other half of the same fact (LM20, F25): the removals this
// binary's own update makes out of the plan it is judging — the minter rows
// infra.IdentityAllowDelete names when the launcher-does-not-mint switch is off,
// the catalog build identity's per-repository secret accessors
// infra.BuildIdentityAccessorAllowDelete names once IS8 (D3330) takes the
// resource away, and the catalog's per-repository records grants D3812 declares
// once for the project — infra.BuildIdentityRecordsRowsAllowDelete for the build
// identity's rows and infra.CatalogCheckRecordsRowsAllowDelete for the check
// job's — which the gate admits as this binary's own removals beside the
// upgrade's replaces and the record below names apart from them. Either list may
// be empty and the other not; the two are one argument because the gate's
// question is the same about both. It is the CALLER's to match out of the plan
// and never this function's: both plans are the installation root's, so the
// Firebase root — whose own plan drops a member's row for a reason that is not
// the switch — passes nil here, and LM14 gives that root's guard the list at its
// level (F32).
func (r *initRun) gateStep(ctx context.Context, t *tf.TF, imports []tf.ImportKey, cover managedmode.Cover, upgrade, identity, retired []string) (bool, error) {
	g := r.gate
	if g == nil || !g.managed {
		return false, nil
	}
	// --plan-only writes nothing, so there is nothing for the gate to admit:
	// the run keeps its own plan-only path, which applies nothing either way.
	if r.o.planOnly {
		return false, nil
	}
	// The file is read twice: here for the document whose bytes are digested
	// and recorded, and again inside the gate below, which parses the same path
	// (tf.TF.Show is tf.TF.ShowJSON plus parsePlan). Two reads of one immutable
	// saved plan, with nothing planning or applying between them, are one
	// artifact — which is what D1022 requires of them. Handing the gate the
	// document read here instead would mean a seam in managed.Spec for a plan
	// the caller already holds, and that is M0's gate, not a swap this step
	// leaves open.
	doc, err := t.ShowJSON(ctx, infra.PlanFile)
	if err != nil {
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: err, Refusal: initflow.GateRefusedUnread}
	}
	own := slices.Concat(upgrade, identity, retired)
	var plan tf.Plan
	if err := json.Unmarshal(doc, &plan); err != nil {
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: err, Refusal: initflow.GateRefusedUnread}
	}
	judged := tf.WithoutRemovals(&plan, own)
	people, err := r.removedPeople(ctx, judged)
	if err != nil {
		return true, &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: initflow.GateRefusedUnread}
	}
	// InFlight stays empty: the gate would refuse the removal it names rather than
	// defer the root, as the guard does.
	facts := tf.RemovalFacts{People: people}
	verdict, err := managedmode.Gate(ctx, infra.PlanFile, managedmode.Spec{
		Project: r.projectName, GCPProject: r.gcpProject,
		Cover: cover, Imports: imports, TF: t, Upgrade: own, Removal: facts,
	})
	if err != nil {
		// A plan terraform cannot read is never admitted (managed.Gate's own
		// rule, and M1's fail-closed shape): the step stops, and it stops in
		// the gate's words, because a session that read its own refusal here
		// would be told to hand the step to someone else rather than what
		// about the plan could not be read.
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: err, Refusal: initflow.GateRefusedUnread}
	}
	// A plan that would retire a project job is refused whatever the verdict
	// said, and this is the one rule of it that D1545's split does not reach:
	// the module protects that job from deletion and nothing lifts it, so an
	// apply removes the launchers' grants and then fails, leaving the job
	// unlaunchable (infra.RefuseProjectJobDeletes, called beside the guard at
	// init.go's own guard).
	//
	// It is asked HERE because the verdict is what decides whether that guard
	// runs at all: a step the gate admits skips it (`if !gated`), and D1551
	// classifies google_cloud_run_v2_job as not data-bearing, so the replace a
	// profile's removal plans is a warning the gate now admits — the rule would
	// otherwise be lost with the refusal that used to carry it. The plan is
	// parsed from the same bytes the gate judged, so the two read one document.
	//
	// This is reported in the task's pull request: D1551 decides the delete
	// rule by TYPE and no type tells the project module's job from any other
	// Cloud Run job, while this rule reads the ADDRESS. Keeping it refused is
	// this change's decision, taken because the alternative is an apply that
	// always fails.
	if retire := projectJobRefusal(doc); retire != "" {
		verdict.OK = false
		verdict.Refusals = append(verdict.Refusals, managedmode.Refusal{Gate: retireGate, Why: retire})
	}
	// The gate's three answers are built from the verdict and never beside it
	// (managed.Converge's own rule): a rule that fired and did not refuse goes
	// to the Converge's warnings, so the record says which rules they were and
	// the step still applies (D1545). A REFUSED plan carries them too when the
	// gate raised them beside the rules that stopped it
	// (ConvergeRefusedWithWarnings): the record of a refusal names both, so an
	// owner reads what the gate saw about the rest of the plan and not only what
	// refused it (the ruling of 2026-11-11). The lines are managed.RuleLines',
	// the same rendering the record of an apply uses, so a finding reads the
	// same way wherever it is filed.
	warnings := managedmode.RuleLines(verdict.Warnings)
	admitted := admittedRules(upgrade, identity, retired, len(warnings) > 0)
	if len(people) > 0 {
		admitted = append(admitted, "the people whose grants the plan removes are recorded as removed at "+PathRemoved+" (D3454): "+safetext.FieldListLine(unrecordedPeople(judged, nil)))
	}
	var conv managedmode.Converge
	switch {
	case !verdict.OK:
		conv = managedmode.ConvergeRefusedWithWarnings(doc, managedmode.RuleLines(verdict.Refusals), warnings)
	case len(warnings) == 0:
		conv = managedmode.ConvergeAdmitted(doc, admitted)
	default:
		conv = managedmode.ConvergeWarned(doc, admitted, warnings)
	}
	m, err := g.g.admit(ctx, conv)
	if err != nil {
		if gateRefusalOf(err) == initflow.GateRefusedPlan && !slices.ContainsFunc(verdict.Refusals, func(ref managedmode.Refusal) bool { return ref.Gate != guardGate }) {
			if one, command := r.unrecordedRefusal(ctx, judged, facts); one != nil {
				return true, &initflow.GatedError{Reason: one.Error(), Err: err, Refusal: initflow.GateRefusedDelete,
					Owner: initflow.Left{Kind: initflow.LeftCommand, Text: one.Error(), Commands: []string{command, r.o.doorProgram() + r.projectWords()}}}
			}
		}
		return true, r.gateRefused(err, verdict)
	}
	if len(warnings) > 0 {
		// The tripwire's own line, and it is printed whether or not the
		// verdict goes on to replace this step's confirmation: a rule that
		// fired is something the reader of this screen has to be able to see,
		// and D1545's whole accepted price is that the tables warn instead of
		// refusing — a warning nobody reads is a refusal that was removed.
		fmt.Fprintf(r.screen(), "  %s\n", gateContentWarning)
		for _, w := range warnings {
			fmt.Fprintf(r.screen(), "    %s\n", w)
		}
	}
	// D55's one rule, asked with this run's conditions — a coding agent's
	// session or the owner's own terminal, which is the whole of who may
	// reach this code — and the verdict M6's helper just built: a gate that
	// admitted this document replaces the confirmation for this step, and
	// anything else keeps it.
	if !r.gateAdmits(m, doc) {
		return false, nil
	}
	gateNote(r.w, r.gateProceeded())
	return true, nil
}

// gateRulesStep judges the security rules generation the stage is about to
// deploy, and answers whether the gate admitted it: the rules stage's own
// version of gateStep, for the one stage of this command whose document is not
// a Terraform plan.
//
// The document is the generation this binary carries (spec §4.2: "it is a
// document the binary carries, so the plan IS the generation"), and the digest
// D1022 records is of exactly those bytes. The two questions that make it a
// verdict are the ones the step has already asked of the database by the time
// this is called — that the database is this installation's (budgetDBUnadopted,
// D1017) and that the deployed generation is one this binary's own may replace
// (rulesStageState) — and a stage whose state is neither of those has skipped
// before reaching here. What this adds is what the rules stage never had: the
// step is judged and the verdict is recorded, so an owner can read afterwards
// which generation an agent's session deployed and under which ownership.
//
// A generation that cannot be produced is the one failure this call has of its
// own: rules.Generate failing means the document the gate would judge does not
// exist, and a step with no document is refused rather than applied (the same
// direction managed.Gate's unreadable plan falls in).
func (s *rulesStage) gateStep(ctx context.Context) (bool, error) {
	r := s.e.r
	if !r.gateUnderway() {
		return false, nil
	}
	doc, err := rules.Generate()
	if err != nil {
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: err, Refusal: initflow.GateRefusedUnread}
	}
	m, err := r.gate.g.admit(ctx, managedmode.ConvergeAdmitted(doc, rulesAdmittedRules))
	if err != nil {
		return true, &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: gateRefusalOf(err)}
	}
	if !r.gateAdmits(m, nil) {
		return false, nil
	}
	gateNote(r.w, r.gateProceeded())
	return true, nil
}

// rulesAdmittedRules is what the record says admitted the rules step: the two
// questions the stage answered before its write, in the order it asked them.
// The generation is named by the constant and not by a message, because what an
// owner checks afterwards is which generation landed, and that is the number
// this binary carries.
var rulesAdmittedRules = []string{
	fmt.Sprintf("the rules document is this binary's own generation %d (projectpolicy.RulesVersion)", projectpolicy.RulesVersion),
	"the database is this installation's: budgetDBUnadopted admitted it (D1017), and the deployed generation is one this binary's own may be deployed over",
}

// gateStep judges the policy node this stage is about to publish, and answers
// whether the gate admitted it: the policy stage's version of gateStep, for the
// one step of this command that rewrites what every run of the project is
// admitted by (M1's rule: "the policy stage against budgetDBUnadopted first
// (D1017) and the D854 generation after").
//
// The document is m.payload — the bytes the stage's conditional write puts at
// the shared path, read once and confirmed against, so the document the gate
// judged and the document that lands are the same bytes (the ETag the write is
// conditional on is the read the diff was made from). The two questions the
// record names are the two the stage's own read answered before this call:
// budgetDBUnadopted first (the database is this installation's, and a database
// the predicate refuses is a stage that has already skipped), and the D854
// generation after (this machine's file is not behind the published node, which
// is the state in which publishing from here would replace a newer node with an
// older file).
//
// The class is the step's own and not this function's choice: a publish that
// loosens a ceiling takes the Typed class (D846), which D1026 never admits, so
// nothing is recorded for it and the write waits on the tail's own
// confirmation (policyMigrationConfirm) — a note on a managed project at the
// owner's own terminal (the ruling of 2026-11-06), and the refusal below in a
// coding agent's session (D1552). The helper decides the class from the step,
// and this call passes the class it read rather than the one it would have
// preferred.
//
// The two branches that write no node are not judged at all, and the reason is
// the one above: D854's bare re-seed and the generation-record step write this
// machine's file and nothing the gate could read.
func (s *policyMigrateStage) gateStep(ctx context.Context, m *policyMigration) (bool, error) {
	r := s.e.r
	if !r.gateUnderway() || !m.writesNode() {
		return false, nil
	}
	doc := m.payload()
	if len(doc) == 0 {
		// A node write with no bytes to write is the stage's own contract
		// broken, and it is refused rather than published: an empty document is
		// the one thing this gate must never hand to a write.
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: errors.New("the policy node this step would publish is empty"), Refusal: initflow.GateRefusedUnread}
	}
	rules := policyAdmittedRules(m.behind)
	conv := managedmode.ConvergeAdmitted(doc, rules)
	if len(m.loosening()) > 0 {
		// A publish that loosens a ceiling, sets an account-choice key, adds or
		// rewrites a craft grant or writes the project's first node is a step
		// no plan gate judges,
		// whatever the document looks like (D1026): the record decides who is
		// admitted to the project, so nothing here stands in for the owner's
		// own word and nothing is recorded for it.
		conv = managedmode.ConvergeUnjudged(doc, rules)
	}
	mg, err := r.gate.g.admit(ctx, conv)
	if err != nil {
		return true, &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: gateRefusalOf(err)}
	}
	marker := agentMarker(os.Getenv, s.e.r.stdinTerminal())
	if !initflow.GateStandsIn(r.conditions(), mg) {
		// The publish that widens the node is the owner's own step, and the
		// fence on it is the session's rather than its class's (D1552): a
		// loosening is what refuses here — m.loosening() is the node's
		// ceilings, its account-choice members, its craft grants (a credential,
		// a pool or an access this publish adds) and its first publish, the
		// widens this stage has — and the marker is what asks it, so the fence
		// keeps refusing a coding agent's session when the class system goes
		// (D1552's own reason for the fence being this one and not Typed). The
		// class stays beside it for everything else: it is what D1026 keeps out
		// of a plan gate's reach, and a step this gate admits is one the rules
		// above admitted, so what the sentence below names is the class rule
		// and no rule that passed.
		//
		// The sentence is the coding agent's alone, and the person at a real
		// terminal on a managed project is not asked for the typed name (the
		// owner's ruling of 2026-11-06, policyMigrationConfirm), so the tail
		// writes on a note with the diff above it — what this loosens is read
		// there, in the members that changed, rather than in a sentence worded
		// for a confirmation nobody is asked for. What it leaves the owner is
		// the command they run themselves (Left, below): this refusal is about
		// the step and not about the plan, so the step is theirs.
		//
		// Every other not-admitted answer keeps the caller's refusal, because
		// the gate has no sentence for it: a mark revoked between the two reads
		// is a project that is not managed at this moment, and a fallback
		// inventory is not a verdict about this document either.
		if len(m.loosening()) > 0 && marker != "" {
			refused := conv.Refuse()
			return true, &initflow.GatedError{Reason: refused.Error(), Err: refused, Refusal: initflow.GateRefusedUnjudged}
		}
		return false, nil
	}
	gateNote(r.w, r.gateProceeded())
	return true, nil
}

// policyAdmittedRules is what the record says admitted the policy step: the two
// questions the stage asked before its write, in the order it asked them
// (D1017's ownership first, D854's generation after), and what the node is.
// Neither the document's own content nor a value in it is named here — the
// record's digest is what an owner checks the node against.
func policyAdmittedRules(behind bool) []string {
	second := fmt.Sprintf("this machine's config is not behind the published node (D854), which is the state in which publishing writes version %d over a node this binary's own may write", projectpolicy.Version)
	if behind {
		second = "this machine's config is behind the published node (D854), so the write is the node as read with this machine's merges and migrations"
	}
	return []string{"the database is this installation's: budgetDBUnadopted admitted it (D1017)", second}
}

// gateStep judges the document the workspace stage is about to publish, and
// answers whether the gate admitted it: the workspace stage's version of the
// policy stage's gateStep, for the second stage of this command whose document
// is the database node it writes rather than a plan.
//
// The document is the one this step's write puts: the record's bytes (p.body),
// built once and confirmed against, so the document the gate judged and the
// document that lands are the same bytes (the ETag the write is conditional on
// is the read the diff was made from) — or, on the run whose record already
// carries what this installation declares, the credentials node's bytes
// (p.creds.body), which is the only document that run writes. Both are one
// declaration of one stage, and "the record is already right and the node is
// what this run writes" is the ordinary case: every workspace owner upgrading
// from the release that published the record, and every later change to the
// pool alone, has a run whose whole write is the node. Judging the absent
// record there would refuse that run, and the workspace's own service would
// have nothing to resolve a caller by. The two questions are the ones the stage
// answered before it built the document: the database is this installation's
// (budgetDBUnadopted, D1017) and the node in play is one this binary's own may
// write over — workspaceAdmittedRules for the record, and
// workspaceCredentialsAdmittedRules for the run whose document is the
// credentials node, which has a version of its own.
//
// A publish that ADMITS something is initflow.Typed, the class D846 gives the
// policy stage's raised ceiling and the one D1026 refuses whatever a plan gate
// said: the record decides who is in the group, so a member this stage adds —
// and the whole membership, on a workspace that has no published record yet —
// may only be the owner's own word and never a mark's. A first publish is that
// step for the policy stage's reason (M3): the document is chosen where none
// was, and a session that edited `workspace_members` in the YAML by hand would
// otherwise publish the group's whole membership behind a mark. Every other
// publish — a plain rewrite, a migration, a removal — is the ordinary step the
// gate may stand in for, which is what the workspaces design says of this write
// ("it runs under the gate `update` already opens", §6; reconciliation F32
// names it the cloud write of the two that the gate ADMITS).
//
// The widening's refusal is read off p.allWidens() and the session's own marker
// (D1555): the confirmation's own list, which is the record's widening and the
// credentials node's pool — a pool-only write puts credentials in the
// workspace's callers' reach, so it is a step no plan gate judges exactly as a
// member is (allWidens states the class from the other side). A fence read off a
// class the same release deletes would have left the group unfenced. What a
// widening therefore still is is a step the gate never admits and a coding
// agent's session never writes.
func (s *workspaceStage) gateStep(ctx context.Context, p *workspacePublication) (bool, error) {
	r := s.e.r
	if !r.gateUnderway() {
		return false, nil
	}
	// The document is the one this step's write puts: the record when it has
	// bytes to write, and the credentials node otherwise — the run whose record
	// already carries what this installation declares writes that node and
	// nothing else, which is this stage's ordinary case (the comment above).
	doc, rules := p.body, workspaceAdmittedRules
	if len(doc) == 0 && p.creds != nil {
		doc, rules = p.creds.body, workspaceCredentialsAdmittedRules
	}
	if len(doc) == 0 {
		// A step with no bytes to write at all is the stage's own contract
		// broken, and it is refused rather than published: an empty document is
		// the one thing this gate must never hand to a write.
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: errors.New("the workspace document this step would publish is empty: it writes neither the record nor the credentials node"), Refusal: initflow.GateRefusedUnread}
	}
	conv := managedmode.ConvergeAdmitted(doc, rules)
	if len(p.allWidens()) > 0 {
		// The record decides who is in the group, so a publish that admits a
		// member — the whole membership on a workspace that has no published
		// record yet included — is a step no plan gate judges, whatever the
		// document looks like (D1026): nothing stands in for the owner's own
		// word and nothing is recorded for it. The pool is that rule's other
		// half: what it puts in a caller's reach is the workspace's own money,
		// and allWidens reads both because one run's write admits both at once.
		conv = managedmode.ConvergeUnjudged(doc, rules)
	}
	mg, err := r.gate.g.admit(ctx, conv)
	if err != nil {
		return true, &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: gateRefusalOf(err)}
	}
	marker := agentMarker(os.Getenv, s.e.r.stdinTerminal())
	if !initflow.GateStandsIn(r.conditions(), mg) {
		// The publish that admits something to the group is the owner's own
		// step, and the fence on it is the session's (D1555, the same fence as
		// D1552's): a widening is what refuses here — p.allWidens() is every
		// write that puts more in the group, the record's own list (the first
		// record, which chooses the whole of it, included) and the pool the
		// credentials node puts in a caller's reach — and the marker is what
		// asks it, which is what keeps refusing a coding agent's session now the
		// class system is gone (D1555's own reason for the fence being this
		// one). What D1026 keeps out of a plan gate's reach is the step itself:
		// a widening is one no plan gate may judge, so the sentence below names
		// that rule and no rule that passed.
		//
		// The sentence is the coding agent's alone, and the person at a real
		// terminal on a managed project is not asked for the typed name (the
		// owner's ruling of 2026-11-06, workspacePublication.confirm), so the
		// widening writes there on a note with the diff above it — what this
		// admits is read in the added lines rather than in a sentence worded
		// for a confirmation nobody is asked for. What it leaves the owner is
		// the command they run themselves (Left, below): this refusal is about
		// the step and not about the plan, so the step is theirs.
		//
		// Every other not-admitted answer keeps the caller's refusal, because
		// the gate has no sentence for it: a mark revoked between the two reads
		// is a project that is not managed at this moment, and a fallback
		// inventory is not a verdict about this document either.
		if len(p.allWidens()) > 0 && marker != "" {
			refused := conv.Refuse()
			return true, &initflow.GatedError{Reason: refused.Error(), Err: refused, Refusal: initflow.GateRefusedUnjudged}
		}
		return false, nil
	}
	gateNote(r.w, r.gateProceeded())
	return true, nil
}

// workspaceAdmittedRules is what the record says admitted the workspace step:
// the two questions the stage answered before its write, in the order it asked
// them — the database is this installation's (D1017), and the node in play is
// one this binary's own may write over (a first publish, where there is no node
// to replace, or a node at the version this binary writes and the migration
// carries). Neither the document's content nor a member it names is here: the
// record's digest is what an owner checks the node against, and a record that
// listed the group would be a second copy of the thing the node exists to be.
var workspaceAdmittedRules = []string{
	"the database is this installation's: budgetDBUnadopted admitted it (D1017)",
	fmt.Sprintf("the published node is one this binary's own may write over: there is none, or it is at version %d (or at a version the migration carries to it in place)", projectpolicy.WorkspaceVersion),
}

// workspaceCredentialsAdmittedRules is the same record for the run whose whole
// write is the credentials node (gateStep's second document): the stage's two
// questions are the same two — the database is this installation's, and the node
// in play is one this binary's own may write over — and only the version the
// second one names differs, because that document has a version of its own and
// the record's is not being written at all. Recording the record's version there
// would put a rule in the audit record that no question of that run asked.
var workspaceCredentialsAdmittedRules = []string{
	"the database is this installation's: budgetDBUnadopted admitted it (D1017)",
	fmt.Sprintf("the published credentials node is one this binary's own may write over: there is none, or it is at version %d (or at a version the migration carries to it in place)", projectpolicy.WorkspaceCredentialsVersion),
}

// gateStep judges the document the required-CLI stage is about to write, and
// answers whether the gate admitted it: the stamp stage's version of the policy
// and workspace stages' gateStep, for the third stage of this command whose
// document is the database node it writes rather than a plan.
//
// The document is p.payload() — the exact bytes the stage's one conditional PUT
// puts at config/policy/required_cli, built once and handed to the write as
// well, under the ETag the stage's own read took, so the document the gate
// judged and the document that lands are the same bytes (D1022). The two
// questions the record names are the two the stage answered before this call:
// budgetDBUnadopted first (the database is this installation's, and a database
// the predicate refuses is a stage that has already skipped), and the node
// itself after (there is none, or it names a release below this binary's — a
// stamp never falls, D3262, so a node at or above this release is a stage that
// never reaches here at all).
//
// The class is the ordinary one and there is no unjudged half: a raise only ever
// adds to the fence, so the document is ConvergeAdmitted and the helper's own
// rules are the whole verdict. What a session may not decide is who is admitted
// to the project, and this node admits nobody — it is the release every member
// is required to run, which is the same fact for every member.
func (s *versionStampStage) gateStep(ctx context.Context, p *versionStampPlan, doc []byte) (bool, error) {
	r := s.e.r
	if !r.gateUnderway() {
		return false, nil
	}
	if len(doc) == 0 {
		// A step with no bytes to write is the stage's own contract broken, and
		// it is refused rather than written: an empty document is the one thing
		// this gate must never hand to a write.
		return true, &initflow.GatedError{Reason: gateUnreadable, Err: errors.New("the required-CLI document this step would write is empty"), Refusal: initflow.GateRefusedUnread}
	}
	m, err := r.gate.g.admit(ctx, managedmode.ConvergeAdmitted(doc, versionStampAdmittedRules(p.ver)))
	if err != nil {
		return true, &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: gateRefusalOf(err)}
	}
	if !initflow.GateStandsIn(r.conditions(), m) {
		return false, nil
	}
	gateNote(r.w, r.gateProceeded())
	return true, nil
}

// versionStampAdmittedRules is what the record says admitted the stamp step: the
// two questions the stage answered before its write, in the order it asked them
// — the database is this installation's (D1017's ownership, F22's first
// predicate), and the node in play is one this binary's own may raise. The
// release is named, and it is the whole point of the rule: what the step does is
// require THIS binary's own version of every member of the project, so an owner
// reading the record afterwards is told which release a session made the
// project require. The document's digest is what the node is checked against;
// the values in it are not repeated here.
func versionStampAdmittedRules(ver string) []string {
	return []string{
		"the database is this installation's: budgetDBUnadopted admitted it (D1017)",
		fmt.Sprintf("the node in play is one this binary's own may raise: there is none, or it names a release below fugaro %s", ver),
	}
}

// gateApplied records the step the gate admitted, AFTER the step's own write
// (D1014): an apply that cannot leave a trail fails the command, which is what
// a record that is a control rather than a courtesy means. A run with no gate,
// or one whose step the gate did not admit, records nothing — the record is
// the gate's, and a record about a write that never happened is worse than no
// record at all.
func (r *initRun) gateApplied(ctx context.Context) error {
	if r.gate == nil {
		return nil
	}
	if err := r.gate.g.recorded(ctx); err != nil {
		return initErr(err)
	}
	return nil
}

// applyAndRecord applies the saved plan the step was judged for and records
// the admission — the same record gateApplied writes after a successful apply,
// written for a failed one as well.
//
// A failed apply is not an apply that applied nothing, and the failure the
// retry absorbs is the clearest case of it: a propagation error means terraform
// created the resource the refused grant names before it stopped, so the plan
// the gate admitted has landed in the project whether or not the command
// returned zero. The retry then plans and judges a NEW document, and the
// admission of the old one would be replaced before anything recorded it: the
// trail D1014 requires would carry the digest of a plan that did not land, and
// none of the plan that did. A record that cannot be written is the command's
// own failure here too, and it stops the retry with it: the trail is what the
// retry must not carry on without.
//
// A step the gate did not admit has nothing to record, which is what
// recorded() answers with no document.
func (r *initRun) applyAndRecord(ctx context.Context, t *tf.TF) error {
	r.reachedApply = true
	if err := t.Apply(ctx, infra.PlanFile); err != nil {
		if rerr := r.gateApplied(ctx); rerr != nil {
			return rerr
		}
		return remote(err)
	}
	return r.gateApplied(ctx)
}

// gateUnreadable is the sentence a step reads when the document the gate was
// to judge could not be produced or read at all: terraform's own error follows
// it, and what it must not do is read as "nothing was refused". It names no
// flag and no marker, the way every sentence this gate writes does not. It says
// document rather than plan because one step of this command judges a plan and
// two judge a document the binary or the database holds, and the sentence a
// session reads must not name a shape the step never had.
const gateUnreadable = "the managed gate did not admit this step: the document it was to judge could not be produced, and a document nobody could read is never applied here (D1012)"

// retireGate is the name the record gives the one rule asked beside the verdict
// and never by it (retireRefusal): the record's rules are what an owner reads
// back, and this one has to be told apart from the guard's and the cover's —
// what it refuses is not a judgement about what the plan contains, and no
// delete list and no cover table can clear it.
const retireGate = "retire"

// guardGate is internal/managed's own name for its removal rule.
const guardGate = "guard"

// projectJobRefusal is infra's project-job rule as the gate asks it, "" when the
// plan does not carry one: a plan that deletes or replaces the Cloud Run job of
// a project module refuses, and it is D1549's kind of rule rather than D1545's.
//
// Why the gate asks it at all. The rule lives in the step's own guard
// (init.go's guard, which asks it before tf.Guard), and a step the gate ADMITS
// never reaches that guard — the admission is what replaces the step's decision
// — so a rule nobody asked beside the verdict is a rule D1545 switched off
// without meaning to: D1551 classifies google_cloud_run_v2_job as not
// data-bearing, which makes the replace a removed profile plans a warning, and
// a warning is not a refusal. Nothing about this rule is content: the plan
// cannot be applied, so there is no question for the owner to answer.
//
// The bytes are the document the gate itself judged, and a document this
// binary cannot parse is the gate's own failure rather than this one's: it
// never reaches here (managed.Gate refuses it first), and answering "" keeps
// this rule from claiming a verdict about bytes nobody read.
func projectJobRefusal(doc []byte) string {
	var plan tf.Plan
	if err := json.Unmarshal(doc, &plan); err != nil {
		return ""
	}
	if err := infra.RefuseProjectJobDeletes(&plan); err != nil {
		return err.Error()
	}
	return ""
}

// gateRefused is the GatedError of a step this gate did not admit, from the
// error M6's admit answered with, the plan's own bytes, the verdict they were
// judged by, and the cover and the imports the gate asked them with.
//
// It is one function rather than a struct literal at the call site because the
// shape of the refusal is a decision about this command's own document: what
// the gate refused leaves the person reading it the rules' own reasons
// (refusedReasons) when the gate reached a verdict, and says the read failed
// rather than blaming a cover that read nothing when it did not (gateRefusalOf).
//
// No refusal here leaves a command; the one that does, a person's grant nobody
// recorded removing, is gateStep's own (unrecordedRefusal). A removal the
// owner's flag admitted was
// theirs to approve (D1012's delete-left), and DG2 took the flag away: a
// removal is judged by what it deletes (D3430), a recreatable one needs no
// approval and an irreplaceable one is refused whatever a person approves, so
// there is no command left to offer.
func (r *initRun) gateRefused(err error, verdict managedmode.Verdict) *initflow.GatedError {
	refusal := gateRefusalOf(err)
	if refusal != initflow.GateRefusedPlan {
		return &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: refusal}
	}
	return &initflow.GatedError{Reason: err.Error(), Err: err, Refusal: refusal, Reasons: refusedReasons(verdict)}
}

// gateRefusalOf is what a step's refusal leaves the person who reads it, read
// off the error the gate answered with: a verdict against the document
// (managed.ErrNotConverged, whether the cover, the cost list or a write's own
// record failed beside it) or a failure with no verdict at all — a plan
// terraform could not print, a mark that could not be read a second time
// immediately before the write.
//
// The two are different LEFTS and not two spellings of one: a plan the rules
// would not admit is nobody's to type past (initflow.GateRefusedPlan), while a
// step the gate never judged says so rather than blaming a cover that read
// nothing (GateRefusedUnread). It is decided here rather than in the loop
// because only this side of the seam can match on managed's own sentinel, and
// a guess would put a wrong sentence — "a person files an issue", or "the plan
// is fine, the run failed" — in front of the owner.
func gateRefusalOf(err error) initflow.GateRefusal {
	if errors.Is(err, managedmode.ErrNotConverged) {
		return initflow.GateRefusedPlan
	}
	return initflow.GateRefusedUnread
}

// admittedRules is what the record says admitted the plan: the rules Gate ran,
// in the order it ran them (internal/managed/plan.go), each one true of the
// plan the record digests. A record that said only "admitted" would be one an
// owner cannot check against the plan they kept, and these are what makes an
// admission mean something — the plan removes nothing of the owner's own, every
// change is one the review's own cover announced, and no cost-bearing attribute
// is blocked.
//
// upgrade is the replaces this binary's own upgrade makes, as the step matched
// them out of this plan (infra.LauncherGrantUpgrade), and it is the reason the
// sentences are the plan's own facts rather than one fixed list: on a plan that
// carries one, the guard DID admit a replace and the cover DID NOT read the
// change whole. A record that repeated the empty case's sentences there would
// be an admission record stating two things false about the very plan it
// digests — and an owner reading it back cannot check a rule against the plan
// unless the rule says what the gate did. The empty case is the three sentences
// every record this program wrote before the issues grant holds, unchanged.
//
// identity is the other half of the same fact (LM20): the rows this binary's
// own update removes — the minter rows this update's switch turns off, as
// infra.IdentityAllowDelete named them out of the plan, and the catalog's
// per-repository records grants D3812 takes away, as the lists named in the
// caller's identity argument did — which the step passes to the gate as
// Spec.Upgrade's addresses beside the launcher upgrade's replaces. A plan
// that carries one DID have a delete the guard admitted, so the guard's own
// sentence above is false of it as well
// — the lists are read together for that sentence and named apart in the
// rules, because a minter row's delete is not a replace of a grant and the
// sentence that says it was would be one the owner cannot check.
//
// warned is true when the verdict recorded CONTENT rules and did not refuse on
// them (D1545: managed.Converge.Warned). Two of the three sentences above are
// false of such a plan and are written as what the gate did instead: the guard
// DID admit every removal of a type D1551's classification does not protect,
// and the cost list is not asked to refuse a blocked attribute at all. A record
// may not carry a rule that is false of the plan it digests — a rule an owner
// cannot check against the plan is worse than no rule — so this parameter is
// the verdict's own answer and never a caller's preference, and the rules that
// fired are the record's warnings beside it.
func admittedRules(upgrade, identity, retired []string, warned bool) []string {
	own := len(upgrade) > 0 || len(identity) > 0 || len(retired) > 0
	guard := "the guard refused no delete and no replace, so the plan removes nothing of fugaro's own (the owner's delete list admits no removal in the embedded roots)"
	cover := "the cover of the embedded roots admitted every change in the plan"
	costs := "the cost list blocked no attribute of the plan"
	if own {
		guard = "the guard refused no delete and no replace this binary's own upgrade does not make, so the plan removes nothing of fugaro's own (the owner's delete list admits no removal in the embedded roots)"
	}
	if len(upgrade) > 0 {
		cover = "the cover of the embedded roots admitted every change in the plan, each of the upgrade's replaces asked as the create it makes (its removal half is this binary's own, and no rule of the cover read it)"
	}
	if warned {
		// The same two facts with the half D1551 and D1545 took out of them:
		// what the guard did not refuse is what the classification does not
		// protect, and the cover's integrity rules are the ones that still
		// refuse.
		guard = "the guard refused no delete and no replace, so the plan removes nothing of fugaro's own that D1551's classification protects (the owner's delete list admits no removal in the embedded roots)"
		cover = "the cover of the embedded roots refused no change of this plan that its integrity rules judge — the changes it did not announce did not refuse it, and they are this record's warnings (D1545)"
		costs = "the cost list refused no attribute of the plan — a blocked attribute did not refuse it, and it is one of this record's warnings (D1545)"
		if own {
			guard = "the guard refused no delete and no replace this binary's own upgrade does not make, so the plan removes nothing of fugaro's own that D1551's classification protects (the owner's delete list admits no removal in the embedded roots)"
		}
		if len(upgrade) > 0 {
			cover = "the cover of the embedded roots refused no change of this plan that its integrity rules judge, each of the upgrade's replaces asked as the create it makes (its removal half is this binary's own, and no rule of the cover read it) — the changes it did not announce did not refuse it, and they are this record's warnings (D1545)"
		}
	}
	rules := []string{guard, cover, costs}
	if len(upgrade) > 0 {
		rules = append(rules, "the replaces this binary's own upgrade makes were matched out of this plan, both halves of each change compared before it was named (infra.LauncherGrantUpgrade): "+safetext.FieldListLine(upgrade))
	}
	if len(identity) > 0 {
		rules = append(rules, "the rows this binary's own update removes were named out of this plan (infra.IdentityAllowDelete's minter rows, infra.BuildIdentityAccessorAllowDelete's catalog build identity accessors, infra.BuildIdentityRecordsRowsAllowDelete's and infra.CatalogCheckRecordsRowsAllowDelete's per-repository records grants, infra.PromotionAllowDelete's bucket rows of an operator made an admin): "+safetext.FieldListLine(identity))
	}
	if len(retired) > 0 {
		rules = append(rules, "the addresses of the project jobs this run retired are its own removals: the instances left Terraform's state before this plan, the jobs themselves were deleted through the Cloud Run API (a job with a run in flight is never destroyed), and what is left here is what they owned beside them (infra.ProjectJobRetirements): "+safetext.FieldListLine(retired))
	}
	return rules
}

// refusedReasons is the same verdict as the short lines a person reads: each
// rule's own words and the half of the gate that wrote them, with the
// address left out. The address is Terraform's and not Fugaro's, it is what a
// rule was read at rather than what was refused, and it is in the log beside
// the sentence the refusal's line shortened (the owner's feedback of
// 2026-11-09) — so what the terminal names is the thing ("cover: a member the
// review did not list") and never a module path or a resource type.
func refusedReasons(v managedmode.Verdict) []string {
	reasons := make([]string, 0, len(v.Refusals))
	for _, ref := range v.Refusals {
		reason := ref.Why
		if ref.Gate != "" {
			reason = ref.Gate + ": " + ref.Why
		}
		reasons = append(reasons, reason)
	}
	return reasons
}

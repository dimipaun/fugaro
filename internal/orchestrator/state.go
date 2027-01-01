// Package orchestrator is the stateless orchestrator's state: one JSON
// document per orchestrator id, under `orchestrator/<id>/state` in the
// project's Realtime Database, plus the typed patch that changes it and the
// rules that decide whether that patch may.
//
// Nothing here reads a clock, a network or a model of its own: a state is a
// value, Apply is a pure function of it, of a patch and of the actor that
// sent the patch, and every stamp is the server time the caller read
// (rtdb.ServerNow) rather than the caller's own. That is what lets the whole
// money path — who may spend an approval, how many attempts one approval
// covers, which phase may follow which — be tested without a cloud, and it is
// what makes the node the only place the daemon's decisions live: a daemon
// that restarts re-reads it and carries on.
//
// The state is written by the daemon alone (O2's rules close the subtree to
// every token writer; a person's own credential is what writes it, D1241) but
// it is read by people, sessions and the decision agent, so every string in
// it is untrusted by the time anything prints one: free text is cleaned and
// capped on the way in (internal/safetext), and every surface that prints it
// fences it as data — Summarize here, and O5's, O10's and O12's briefs.
package orchestrator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/tier"
)

// SchemaVersion is the newest state schema this release writes, once `fugaro
// update` has raised it (RaisedPath); HeldSchemaVersion until then. A node
// carrying an older one is raised before it is used; one carrying a newer one
// is refused, because this release cannot know what a later one meant by it.
//
// It goes up whenever a field is added, and not only whenever one changes
// meaning: this document is closed — the schema says so, and the decoder
// refuses a field it does not model — so an older reader meets a field it
// cannot see as an unknown one rather than as an addition it may ignore, and
// the version is what tells it to stop instead (F20 of docs/outer-loop-
// escalation, where the ladder's ledger bought the same bump, and E12 of the
// same plan, where the block's repo and run id did).
const SchemaVersion = 10

// HeldSchemaVersion is what is written until `fugaro update` has deployed a
// credentials service that reads SchemaVersion: the one before it refuses a
// field it does not know, and with it every launch of the daemon.
const HeldSchemaVersion = 9

// ApprovalAttempts is what a plan starts by itself under one approval: the
// attempt the person approved and at most one automatic retry of that same spec
// (the owner's ruling of 2026-11-04). The task's limit is WorkItem.RunsLeft's;
// an approval that stored none covers these two runs and no more.
const ApprovalAttempts = 2

// RetentionWindow is the longest window any spawn cap counts over — the
// per-day cap. An intent younger than it is never evicted, because the caps
// are derived from the committed intents (O6) and an eviction would raise the
// allowance a cycle has left.
const RetentionWindow = 24 * time.Hour

// TerminalGrace is how long a terminal item is kept after its last attempt
// before the aging rule (agedOut) may take it out of the live work list: long
// enough that a person reading the node sees a failure they can re-open, short
// enough that a long tail of abandoned items does not fill the node. An item
// the document keeps no attempt of is older than anything it still records, so
// the grace has already run for it.
const TerminalGrace = 24 * time.Hour

// TerminalRetention is how long a terminal item is kept once the grace has
// run, however it is protected by history: a standing approval the daemon has
// not spent, and the ladder's ledger, hold the item while the item is young and
// let it go after this, but for an approved retry (awaitsRetry). Days and not
// weeks, because the work list is what the node is for and a tail of abandoned work — a launch a day, each item carrying
// its brief — is what fills the node with nothing a compaction may drop.
//
// A node over its target does not wait for it: the shrink step reads the grace
// of the item's last move of any kind instead (agedOutForRoom), so the room its
// next write needs comes out of the oldest item nothing else holds rather than
// out of three days of the node refusing that write.
//
// What it never bounds is what something is still doing: an open question about
// the item, a run that has not reported, and a dependency that still names it
// (agedOut) hold it for as long as they stand, and a non-terminal item is not
// the aging rule's to take at all. The outcome is not lost with the item: the
// compaction records it, one audit line per aged item (CompactReport.Aged).
const TerminalRetention = 72 * time.Hour

// ReviewIdle is how long a review item sits with nothing moving it before a
// node over its target may drop it. It is far past the window adoption lists
// runs in, so a dropped item's run cannot come back as new work.
const ReviewIdle = 7 * 24 * time.Hour

// RoleOrchestrator and RoleCoordinator are the two loops that keep a state
// node: the orchestrator drives work items to merged pull requests, the
// coordinator does the same for a project-wide goal. They share this shape
// and differ in their recipe and their caps, so the role is a name in the
// document rather than a second schema.
const (
	RoleOrchestrator = "orchestrator"
	RoleCoordinator  = "coordinator"
)

// The node's bounds. They are the client-side half of D1241: the rules refuse
// a token writer outright, so a document that exists was written by the
// person's own credential — which IAM lets past the rules — and this is where
// its shape and its size are checked. The size target is about eight thousand
// tokens of JSON; Retain is what brings a grown state back inside it. The cap
// exists because the decision agent's brief carries the node.
const (
	MaxStateBytes = 32 << 10
	// MaxStoredBriefBytes bounds a brief kept outside the node (BriefSHA256).
	MaxStoredBriefBytes = 64 << 10

	MaxWorkItems = 100
	MaxDecisions = 100
	MaxFacts     = 64
	MaxIntents   = 64
	MaxArchived  = 64
	MaxDependsOn = 32
	MaxFootprint = 64

	// MaxEscalationTransitions bounds the ladder's ledger on one item. The
	// transitions are append-only, so the bound is what keeps the ledger from
	// growing without end on an item the ladder keeps acting on: the rungs it
	// may enter are a handful (D2042's list is six runs at most), and this is
	// the ceiling a bug cannot walk past.
	MaxEscalationTransitions = 16
	// MaxOuterAttempts bounds the ladder runs one item may spend, counted
	// apart from ApprovalAttempts (D2042, G15).
	MaxOuterAttempts = 16

	MaxGoalRunes      = 600
	MaxTitleRunes     = 200
	MaxBriefRunes     = 2000
	BriefSummaryRunes = 300 // a launch holds a summary to it: another value blocks the items approved under this one
	MaxNoteRunes      = 600
	MaxFactKeyRunes   = 64
	MaxFactValueRunes = 300
	MaxQuestionRunes  = 600
	MaxAnswerRunes    = 600
	MaxOutcomeRunes   = 80
	MaxActorNameRunes = 100
	MaxFootprintRunes = 200
)

// Phase is where a work item stands. It is the item's own vocabulary and not
// the run record's `status` or `stage`: the run that carries an item reports
// its own state in its own record, and the daemon folds that record into this
// one, so a name shared between the two would be read as the wrong one
// (TestWorkItemFieldsAreNotTheRunRecordsFields).
type Phase string

// The phases, in the order the spec's table moves through them.
const (
	PhaseQueued  Phase = "queued"
	PhaseRunning Phase = "running"
	// PhaseReview is an item whose run succeeded and whose work is not in the
	// base branch yet: what unlocks a dependent is the pull request merging,
	// not the run reporting success (D2705). An item whose run left a pull
	// request waits here, one whose run left none is done at once, and a pull
	// request closed unmerged fails it — so `done` means merged, and a
	// dependent never starts on work that was only proposed.
	PhaseReview    Phase = "review"
	PhaseDone      Phase = "done"
	PhaseFailed    Phase = "failed"
	PhaseBlocked   Phase = "blocked"
	PhaseCancelled Phase = "cancelled"
)

// Phases is the whole vocabulary, and it is closed: a document carrying
// anything else is refused rather than read as an unknown phase.
var Phases = []Phase{PhaseQueued, PhaseRunning, PhaseReview, PhaseDone, PhaseFailed, PhaseBlocked, PhaseCancelled}

// Known reports whether p is one of the seven phases.
func (p Phase) Known() bool {
	for _, q := range Phases {
		if p == q {
			return true
		}
	}
	return false
}

// Done reports whether p is a phase a work item never leaves, but for a cancelled
// one whose pull request turns out to have merged (CanMove).
func (p Phase) Done() bool { return p == PhaseDone || p == PhaseCancelled }

// terminal reports whether p is a phase a run has stopped in: done, cancelled
// or failed. It is Done widened by the one phase that stops without finishing —
// a failed item is work nothing is doing any more, so it is what the aging rule
// (agedOut) may take, while Done is the narrower rule an explicit archive
// answers to (archivable, D1241).
//
// Blocked is deliberately not terminal: a blocked item is one something is
// waiting on — a dependency, a person's answer, a pull request — so it is the
// one stopped phase aging may never take.
func (p Phase) terminal() bool {
	return p == PhaseDone || p == PhaseCancelled || p == PhaseFailed
}

// active reports whether p is a phase a run may still be moving through.
func (p Phase) active() bool {
	return p == PhaseQueued || p == PhaseRunning || p == PhaseReview
}

// Startable reports whether an approval of an item in p is what may start a run.
func (p Phase) Startable() bool {
	return p == PhaseQueued || p == PhaseFailed || p == PhaseBlocked
}

// CanMoveTo reports whether an item may move from p to next, by the spec's
// table: queued -> running -> review -> done, any active phase -> failed,
// blocked or cancelled, and failed or blocked -> queued, which is the path a
// person's new approval re-opens. A phase may always move to itself, so a
// tick that rewrites what it already recorded changes nothing.
func (p Phase) CanMoveTo(next Phase) bool {
	if p == next {
		return true
	}
	switch p {
	case PhaseQueued:
		return next == PhaseRunning || next == PhaseFailed || next == PhaseBlocked || next == PhaseCancelled
	case PhaseRunning:
		return next == PhaseReview || next == PhaseDone || next == PhaseFailed || next == PhaseBlocked || next == PhaseCancelled
	case PhaseReview:
		return next == PhaseDone || next == PhaseFailed || next == PhaseBlocked || next == PhaseCancelled
	case PhaseFailed, PhaseBlocked:
		return next == PhaseQueued || next == PhaseCancelled
	}
	return false
}

// CanMove is CanMoveTo with the moves landing and the next-move step make, which
// wait for schema 10. They are not in CanMoveTo because the folds ask that one
// whether a late report may move an item, and it may not reopen a stopped one.
func (s State) CanMove(from, to Phase) bool {
	if from.CanMoveTo(to) {
		return true
	}
	if s.SchemaVersion < 10 {
		return false
	}
	switch from {
	case PhaseFailed:
		return to == PhaseReview
	case PhaseBlocked:
		return to == PhaseReview || to == PhaseDone
	case PhaseReview:
		return to == PhaseQueued
	case PhaseCancelled:
		// Cancelled while it was landing, and the merge was faster.
		return to == PhaseDone
	}
	return false
}

// Class is who is acting on the state: the person at a terminal, the session
// that carries an item's work, the daemon's own tick, or the decision agent.
// It is a field's whole provenance as well as an actor's identity, so Fact.By
// and Approval.By read the same vocabulary the patch does.
type Class string

// The four classes. A session acts for the person whose credentials it holds,
// so it lands every op a person may — approving a work item or a plan's items,
// setting the goal, closing a decision that waits on a person (the owner's
// ruling of 2026-11-29, amending D1225) — but the word to land (applyLand)
// and another approval of an item whose runs are used up (RunsSpentError). The daemon and the decision agent act
// with nobody watching and land none of those: the daemon's cycle never
// approves what it filed (D1226), and the decision agent proposes rather than
// decides.
const (
	Person        Class = "person"
	Session       Class = "session"
	Daemon        Class = "daemon"
	DecisionAgent Class = "decision-agent"
)

// Classes is the whole vocabulary, person first.
var Classes = []Class{Person, Session, Daemon, DecisionAgent}

// Known reports whether c is one of the four classes.
func (c Class) Known() bool {
	for _, k := range Classes {
		if c == k {
			return true
		}
	}
	return false
}

// On is what a decision waits on: who has to answer it. Its values are the
// classes that can answer — a person, a session or the daemon's own tick — so
// the answer's actor is checked against the decision rather than trusted.
type On string

const (
	OnPerson  On = "person"
	OnSession On = "session"
	OnDaemon  On = "daemon"
)

// Ons is the whole vocabulary.
var Ons = []On{OnPerson, OnSession, OnDaemon}

// Known reports whether o is one of the three.
func (o On) Known() bool {
	for _, k := range Ons {
		if o == k {
			return true
		}
	}
	return false
}

// Class is the acting class the same-named decision waits on.
func (o On) Class() Class { return Class(o) }

// Digest identifies the exact launch spec a person approved. It is unkeyed
// and covers the declarative fields alone (SpecDigest), so a session that can
// read an item can compute one — which is why an approval is never taken from
// a patch's word for it: the approve op carries the digest the person was
// shown and it must equal the item's current one.
type Digest string

// Outcome is how an attempt ended, in the orchestrator's own words. It is not
// the run record's status: O6 and O7 fold that record into one of these, and
// an attempt that has not ended yet carries none.
type Outcome string

const (
	OutcomeSucceeded Outcome = "succeeded"
	OutcomeFailed    Outcome = "failed"
	// OutcomeRefused is a run that started and then reported a refusal — a
	// spend cap, a gate. It is an attempt like any other, so the item is not
	// relaunched on the next tick. A refusal that never started a run leaves
	// no outcome at all and burns no attempt.
	OutcomeRefused Outcome = "refused"
	// OutcomeCancelled is a run a person stopped.
	OutcomeCancelled Outcome = "cancelled"
	// OutcomeAbandoned is an intent recovery refused to re-issue: nothing was
	// ever started under its run id, and nothing will be.
	OutcomeAbandoned Outcome = "abandoned"
	// OutcomeReleasePending is a bump that found no release yet.
	OutcomeReleasePending Outcome = "release_pending"
)

// Outcomes is the whole vocabulary, the empty outcome (declared, nothing
// reported yet) standing beside it rather than in it.
var Outcomes = []Outcome{OutcomeSucceeded, OutcomeFailed, OutcomeRefused, OutcomeCancelled, OutcomeAbandoned, OutcomeReleasePending}

// Known reports whether o is one of the recorded outcomes.
func (o Outcome) Known() bool {
	for _, k := range Outcomes {
		if o == k {
			return true
		}
	}
	return false
}

// Approval is a person's go for one work item: the digest of the spec they
// were shown, who they are, when they said it, and how many attempts it
// covers. Nothing but the approve op writes one, for any actor (an upsert
// carrying an approval is refused, the digest being computable by anyone who
// can read the item).
type Approval struct {
	By         string    `json:"by"`
	At         time.Time `json:"at"`
	SpecDigest Digest    `json:"spec_digest"`
	Attempts   int       `json:"attempts"`
}

// Escalation is the ladder's ledger on one work item: the rung the item is at,
// when it entered it, how many ladder runs it has spent, and every transition
// that got it there (docs/outer-loop-escalation, E7).
//
// It is bookkeeping (bookkeepingFields), and that is what makes the ladder
// usable: the ledger changes on every rung, and an approval that fell off at
// each change would have the daemon asking a person for a go on work they
// already approved (D2042). Only the daemon writes it, and the patch appends
// to it rather than replacing it.
//
// Nothing here is free text (G8). A rung, a reason code, a count, times, a
// head, a repository name and a run id: every string is a value of a closed
// vocabulary, a git object name or a name of a known shape, so a prompt, a
// finding or a diff has nowhere to sit.
type Escalation struct {
	// Repo is the item's repository and RunID is the run this block's last move
	// was about — the ladder's own where it launched one, the item's where the
	// rung starts nothing — both copied from the item the block sits on. They
	// are here because the block is what a reader outside the daemon may read
	// (E12, F27): the reports job's grant covers this block and nothing above
	// it, so a per-repository digest filters on Repo, and RunID is the join to
	// the run record that carries the chain's pull request, hours and cost.
	// Both are the daemon's: a patch that names neither writes a block without
	// them, and only the daemon's own ladder writes these.
	Repo  string `json:"repo,omitempty"`
	RunID string `json:"run_id,omitempty"`
	// Rung is the rung the item is at, and it is the highest it has entered:
	// the ladder does not walk back down, and Apply refuses a patch that tries.
	Rung escalation.Rung `json:"rung"`
	// EnteredAt is when the item entered that rung, on the server clock. It is
	// the last transition's own time, so the two cannot disagree.
	EnteredAt time.Time `json:"entered_at"`
	// OuterAttempts is how many of the ladder's own runs the item has spent —
	// rung 0, the one rung 2, the judge and the review of a rebased head — and
	// never a normal run of the item's recipe, which ApprovalAttempts counts
	// (D2042, G15).
	OuterAttempts int `json:"outer_attempts"`
	// Transitions is the ladder's history, oldest first and append-only. The
	// first one leaves the zero Rung, which is how this document spells an item
	// that had entered none.
	Transitions []Transition `json:"transitions"`
}

// Transition is one move on the ladder: the rung the item left, the one it
// entered, why, when, and the head it was looking at.
type Transition struct {
	// From is the rung the item was at. Absent on the first transition, which
	// is an item entering the ladder: the zero Rung means "none" here as it
	// does in escalation.Facts.Reached.
	From escalation.Rung `json:"from,omitempty"`
	// To is the rung it entered. It is never empty: a transition to nowhere
	// records nothing.
	To escalation.Rung `json:"to"`
	// Reason is why, as one of escalation.Reasons: a code, never a sentence, so
	// the ledger holds no finding text and no model (G8).
	Reason escalation.Reason `json:"reason"`
	// At is when it happened, on the server clock.
	At time.Time `json:"at"`
	// HeadSHA is the head the ladder was looking at, and it is what rung 0 is
	// spent by: a head already in the ledger has had its rebase, so the ladder
	// does not rebase it again (escalation.Facts.RebasedHeads). Absent when the
	// rung has no head of its own.
	HeadSHA string `json:"head_sha,omitempty"`
}

// WorkItem is one piece of work the orchestrator is carrying: what it is,
// where it goes, and the bookkeeping the daemon keeps about the attempts at
// it.
type WorkItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Repo      string `json:"repo"`
	Recipe    string `json:"recipe"`
	RigorTier string `json:"rigor_tier"`
	// Spec is the plan's folder under docs/ this work belongs to, which is what
	// the daemon's `spec:<name>` label is built from. Optional and declarative:
	// a session or a person writes it in the patch that declares the item,
	// because there is no plan import to derive it from (D2438). That makes it
	// part of the spec a person approves, and an item carrying none is an item
	// no tick labels with a spec.
	Spec string `json:"spec,omitempty"`
	// External is the ticket this item came from outside Fugaro with, and it
	// is the dedupe key of the whole backlog: `github:<owner>/<repo>#<n>`,
	// lower-case as the installation's own App answers a repository name,
	// written by the daemon's ingest alone (D2728). One issue is one item, so a
	// mirroring loop — an item pushed out as an issue and pulled back in —
	// meets itself here rather than as a second item, and an item that carries
	// one never has a second one of the same key beside it. It is part of the
	// spec a person approves: an item whose issue changed is not the work they
	// read.
	External string `json:"external,omitempty"`
	// BodySHA256 is the SHA-256 of the external ticket's body as it was when
	// the item was ingested, lower-hex and with no `sha256:` prefix — the
	// ingest stores this and never the body itself (D2720). The body is read
	// again at launch and an item whose body no longer hashes to this is put
	// back to queued and unapproved, so what a person approved is what the run
	// is briefed with. It is digested with the declaration for the same
	// reason: an edit revokes the approval like any other.
	BodySHA256 string `json:"body_sha256,omitempty"`
	// PlanTask joins the item to the node of the plan it came from, as
	// `<plan>/<task>` in the shape task.PlanTaskProblem checks (D2704). It is
	// the declaration of an item a plan import wrote, so a session or a person
	// writes it and not the daemon alone, and it is what tells an item the
	// daemon adopted from a duplicate of the one the session's import is about
	// to write: the two meet on this name instead of both existing (D2702). It
	// is digested: the plan task is part of what the person approved.
	PlanTask string `json:"plan_task,omitempty"`
	Brief    string `json:"brief"`
	// BriefSHA256 names a brief too long for the node: the lower-hex SHA-256 of
	// the text, which is the object briefs/<sha256> of the runs bucket (#7546).
	// Brief is then its summary. It is digested, so an approval covers one text.
	BriefSHA256 string   `json:"brief_sha256,omitempty"`
	DependsOn   []string `json:"depends_on"`
	// Context is the repositories the item's run reads: `owner/name`,
	// `owner/name@<ref>` or `owner/name@item:<id>` (ContextEntry). Publish is
	// the publications its run publishes, and PublicationsFrom the upstream
	// ones it takes, each `<item>:<name>`. All three are digested.
	Context          []string  `json:"context,omitempty"`
	Publish          []string  `json:"publish,omitempty"`
	PublicationsFrom []string  `json:"publications_from,omitempty"`
	Phase            Phase     `json:"phase"`
	RunID            string    `json:"run_id,omitempty"`
	Approved         *Approval `json:"approved,omitempty"`
	// SpentApprovalAt is the At of the approval a retry's intent spent. An
	// approval is cleared when it is spent, so this is the only thing left
	// that says the item already had its retry: recovery reads it to tell a
	// crashed retry from an attempt that was never approved.
	SpentApprovalAt *time.Time `json:"spent_approval_at,omitempty"`
	// SpentApprovalBy is who gave that approval: what still starts under it is
	// theirs. Empty on one spent before schema 8.
	SpentApprovalBy string `json:"spent_approval_by,omitempty"`
	// Attempts is the number of the last attempt committed for this item,
	// counting every approval it has had. It is a mirror the daemon writes
	// with the intent; what a planner decides on is read off the intents
	// (AttemptsUnder), which the caps count from too.
	Attempts int    `json:"attempts"`
	Note     string `json:"note,omitempty"`
	// Adopted marks an item the daemon wrote for a run already in flight when
	// it took the id over (D2702): the run was started by something else, so
	// the item is the daemon's record of it rather than a launch it planned,
	// and the ladder skips every rung that merges until a person approves it.
	// It is the daemon's alone to write, and it is bookkeeping: an item marked
	// adopted is still the work the same brief describes, and a mark that
	// moved the digest would revoke an approval a person then has to give
	// again for a run they did not start.
	Adopted bool `json:"adopted,omitempty"`
	// Escalation is the ladder's ledger, absent until the ladder first acts on
	// the item. It is the daemon's alone to write (applyUpsert) and it is
	// bookkeeping, so a rung change leaves a standing approval where it is.
	Escalation *Escalation `json:"escalation,omitempty"`
	// Bump is where the item's release bump stands. It is bookkeeping: the
	// daemon moves it on each try, which must not revoke the approval.
	Bump *BumpState `json:"bump,omitempty"`

	// The fields below are schema 10's, and bookkeeping
	// (docs/orchestrator-reliability/state-v10.md).

	// Landing is the step the item's landing has reached.
	Landing *Landing `json:"landing,omitempty"`
	// LastMove is the last move picked for the item.
	LastMove *LastMove `json:"last_move,omitempty"`
	// RunsLeft is what is left of the limit the item's approval stored: 0 is
	// spent. Absent is an approval from before the limit, or none, or a piece,
	// whose count is its parent's. It is a field of its own, and not the
	// approval's attempts, because every other reader takes only two there.
	RunsLeft *int `json:"runs_left,omitempty"`
	// RunsKept is what was left of the count when the approval came off, and 0 once
	// the runs are used up: a session's approval goes on from it, and only a
	// person's starts a new count. RunsLeft is 0 then, as nothing may start.
	RunsKept *int `json:"runs_kept,omitempty"`
	// SplitFrom is the item this one is a piece of.
	SplitFrom string `json:"split_from,omitempty"`
	// Land is a person's word to land the pull request at one head.
	Land *LandWord `json:"land,omitempty"`
	// Footprint is the paths the plan expects the task to touch. Absent is
	// unknown, never "nothing".
	Footprint []string `json:"footprint,omitempty"`
}

// Landing is where an item's landing stands, one of the LandStep names, and since
// when.
type Landing struct {
	Step string    `json:"step"`
	At   time.Time `json:"at"`
}

// LastMove is one picked move, when, and the head it was picked for.
type LastMove struct {
	Move    string    `json:"move"`
	At      time.Time `json:"at"`
	HeadSHA string    `json:"head_sha,omitempty"`
}

// LandWord is a person's word to land, good for HeadSHA and no other head.
type LandWord struct {
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	HeadSHA string    `json:"head_sha"`
}

// IntentKind is what an intent starts.
type IntentKind string

const (
	IntentRun      IntentKind = "run"
	IntentFollowUp IntentKind = "follow-up"
	IntentRebase   IntentKind = "rebase"
	IntentReview   IntentKind = "review"
	IntentJudge    IntentKind = "judge"
	IntentLand     IntentKind = "land"
)

// IntentKinds is the whole vocabulary. An intent with no kind is from before
// schema 10: a run, or a follow-up where it names a pull request.
var IntentKinds = []IntentKind{IntentRun, IntentFollowUp, IntentRebase, IntentReview, IntentJudge, IntentLand}

// BumpState counts the tries at replacing an upstream's prerelease pin.
type BumpState struct {
	Tries int `json:"tries,omitempty"`
	// NextAt is the earliest time of the next try, in Unix seconds.
	NextAt int64 `json:"next_at,omitempty"`
	Done   bool  `json:"done,omitempty"`
	Bumped bool  `json:"bumped,omitempty"`
}

// Intent is a committed attempt: the launch is recorded before it is started,
// under a run id minted before the start, so money is spent at most once even
// if the daemon dies between the two. The id is the item and the attempt
// joined (IntentID), which is what makes "the item has no intent for the
// attempt being planned" the same test as "the attempt count is below what
// the approval covers".
type Intent struct {
	ID         string    `json:"id"`
	RunID      string    `json:"run_id"`
	SpecDigest Digest    `json:"spec_digest"`
	ApprovalAt time.Time `json:"approval_at"`
	At         time.Time `json:"at"`
	Outcome    Outcome   `json:"outcome,omitempty"`
	// Context and PublicationInputs are what this attempt's launch pinned, so
	// that a re-issue and the launch fence use the same values.
	Context           []string           `json:"context,omitempty"`
	PublicationInputs []PublicationInput `json:"publication_inputs,omitempty"`
	// PR is the pull request a follow-up attempt is on, absent on a fresh one.
	PR int `json:"pr,omitempty"`
	// ReleaseBump names the inputs this attempt replaces with a released version.
	ReleaseBump []ReleaseBump `json:"release_bump,omitempty"`
	// The fields below are schema 10's. Base is the base branch, and TaskDigest
	// the digest of the task the daemon wrote.
	Kind       IntentKind `json:"kind,omitempty"`
	Engine     string     `json:"engine,omitempty"`
	Base       string     `json:"base,omitempty"`
	TaskDigest Digest     `json:"task_digest,omitempty"`
}

// isBump reports whether the intent is a bump, which spends none of an
// approval's attempts and is never the item's own newest run.
func (it Intent) isBump() bool { return len(it.ReleaseBump) > 0 }

// Judges reports whether the intent's run only reads the pull request: what it
// found is its record's to say, and nothing it reports is about the item's work.
func (it Intent) Judges() bool { return it.Kind == IntentReview || it.Kind == IntentJudge }

// besides reports whether the intent goes beside the item's own work, as the
// ladder's runs do: however it ends the item stays in its phase, and it is none
// of the approval's attempts.
func (it Intent) besides() bool {
	return it.Judges() || it.Kind == IntentRebase || it.Kind == IntentLand
}

// ownRun reports whether the intent is a run of the item's own work.
func (it Intent) ownRun() bool { return !it.isBump() && !it.besides() }

// PublicationInput is one upstream version handed to a run.
type PublicationInput struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Run     string `json:"run"`
	// Repo and PR are the upstream's repository and pull request.
	Repo string `json:"repo,omitempty"`
	PR   int    `json:"pr,omitempty"`
}

// ReleaseBump names one publication input to replace.
type ReleaseBump struct {
	Name string `json:"name"`
}

// Archived is a work item the state no longer carries: its id, how it ended
// and when it was archived out. The item's own history is the pull request
// and the run record, not this node.
type Archived struct {
	ID      string    `json:"id"`
	Outcome string    `json:"outcome"`
	At      time.Time `json:"at"`
	// RunsKept is the item's own (schema 10), for one filed again under its id.
	RunsKept *int `json:"runs_kept,omitempty"`
	// PlanTask is the plan task that used those runs (schema 10), so that no
	// other item of it starts a count of its own.
	PlanTask string `json:"plan_task,omitempty"`
}

// Decision is a question the loop could not answer itself. It waits on the
// class that has to answer it, and only that class may close it; a person may
// close any of them, and so may a session, which acts for the person whose
// credentials it holds (D1225 as amended 2026-11-29).
type Decision struct {
	ID         string     `json:"id"`
	Question   string     `json:"question"`
	WaitingOn  On         `json:"waiting_on"`
	At         time.Time  `json:"at"`
	Answer     string     `json:"answer,omitempty"`
	By         Class      `json:"by,omitempty"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// Resolved reports whether the decision has been answered.
func (d Decision) Resolved() bool { return d.ResolvedAt != nil }

// Fact is one thing the loop has learned, with the class that learned it:
// provenance is what lets a brief show a fact a session wrote beside one the
// daemon derived.
//
// Facts are free key/value pairs — there is no vocabulary and no list of
// names this package refuses — but three of the keys are what a reader
// outside the daemon goes by, so they are the three written on purpose:
//
//   - `plan_in_flight` names a plan one of the runs the daemon adopted at
//     start-up belongs to, so the session that opens a checkout afterwards
//     imports that plan (D2702, R5). One fact per plan.
//   - `graph_suspect` is a run reporting a dependency the graph did not have:
//     an item it needed, or a merge conflict with one merged since its attempt
//     began (D2709, D2710). It is a fact rather than a new field because the
//     graph is repaired on the item's next attempt and what is worth keeping
//     is the note that the graph was wrong.
//   - `hold` is the pause a person or a session puts on one item, and the one
//     key of the three the daemon does not write (HoldFactKey). It is a fact
//     rather than a field of WorkItem because this document is closed: a field
//     added to it is a node the release behind refuses, while a key in the
//     facts map it already reads is one it carries without knowing it — so the
//     pause costs no schema version and no migration, and the item's spec, its
//     digest and its approval are untouched by it.
type Fact struct {
	Value string `json:"value"`
	By    Class  `json:"by"`
}

// HoldFactPrefix starts the key of the fact that pauses one work item:
// `hold_<item id>`. holdFactValue is what that fact says, so a person reading
// the node's facts sees what it does rather than a flag's name.
const (
	HoldFactPrefix = "hold_"
	holdFactValue  = "nothing starts for this item until the hold is cleared"
)

// BacklogLastIDFact is the last id `fugaro backlog add` gave out. No compaction
// drops it: once the archive forgets an item, this alone says its id was used.
const BacklogLastIDFact = "backlog_last_id"

// keptFact reports a fact no compaction may drop.
func keptFact(key string) bool {
	return strings.HasPrefix(key, HoldFactPrefix) || key == BacklogLastIDFact
}

// HoldFactKey is the key of the fact that pauses the work item id, and the one
// key a reader of this package goes by that no daemon writes: `work_item_upsert`
// carrying a hold writes it (a person's, or a session's for them) and carrying
// the release drops it, and nextAttempt skips an item whose key stands. The
// prefix is a constant because two readers go by it — the payload's class fence
// in applyFactSet, and the retention that must never drop a hold — and a second
// spelling of it would be a hold one of them could not see.
func HoldFactKey(id string) string { return HoldFactPrefix + id }

// Holds reports whether the pause stands on the work item id: the fact is
// there, whatever it says. The two readers outside this file go by it — the
// brief a session reads and `fugaro orchestrator state`'s items — as does
// nextAttempt, which is the one place the pause changes what happens.
func (s State) Holds(id string) bool {
	_, ok := s.Facts[HoldFactKey(id)]
	if w, _ := s.Item(id); !ok && w.SplitFrom != "" {
		// Pausing a task pauses what it was split into.
		_, ok = s.Facts[HoldFactKey(w.SplitFrom)]
	}
	return ok
}

// Counters is how many decision-agent calls the state records inside the
// current hour and the current day, which is the bound O12 holds its calls
// to. It is derived from the decisions and the server time (DecisionCalls),
// and Apply writes the reading into the document on every change, so a daemon
// that restarts reads the same numbers instead of a reset counter.
type Counters struct {
	DecisionsHour int `json:"decisions_hour"`
	DecisionsDay  int `json:"decisions_day"`
}

// State is the whole document.
type State struct {
	SchemaVersion int             `json:"schema_version"`
	Rev           int64           `json:"rev"`
	AgentID       string          `json:"agent_id"`
	Role          string          `json:"role"`
	Goal          string          `json:"goal"`
	WorkItems     []WorkItem      `json:"work_items"`
	Decisions     []Decision      `json:"decisions"`
	Facts         map[string]Fact `json:"facts"`
	Archived      []Archived      `json:"archived"`
	Intents       []Intent        `json:"intents"`
	Counters      Counters        `json:"counters"`
}

// Clone is a deep copy: Apply must not hand back a state whose slices or maps
// alias the one it was given, or a caller that kept the old state would see
// its own copy change under it.
func (s State) Clone() State {
	next := s
	next.WorkItems = make([]WorkItem, len(s.WorkItems))
	for i, w := range s.WorkItems {
		next.WorkItems[i] = w.clone()
	}
	next.Decisions = make([]Decision, len(s.Decisions))
	for i, d := range s.Decisions {
		if d.ResolvedAt != nil {
			at := *d.ResolvedAt
			d.ResolvedAt = &at
		}
		next.Decisions[i] = d
	}
	next.Facts = make(map[string]Fact, len(s.Facts))
	for k, f := range s.Facts {
		next.Facts[k] = f
	}
	next.Archived = copyOf(s.Archived)
	next.Intents = copyOf(s.Intents)
	for i := range next.Intents {
		it := &next.Intents[i]
		it.Context = slices.Clone(it.Context)
		it.PublicationInputs = slices.Clone(it.PublicationInputs)
		it.ReleaseBump = slices.Clone(it.ReleaseBump)
	}
	return next
}

// copyOf is a slice's own copy, and never nil: a nil slice marshals as null,
// and every collection this document carries is an array in its schema, so
// an empty one — the state a caller has just built — is written as the empty
// list rather than as something the schema refuses.
func copyOf[T any](v []T) []T {
	out := make([]T, len(v))
	copy(out, v)
	return out
}

func (w WorkItem) clone() WorkItem {
	if w.Approved != nil {
		a := *w.Approved
		w.Approved = &a
	}
	if w.SpentApprovalAt != nil {
		at := *w.SpentApprovalAt
		w.SpentApprovalAt = &at
	}
	if w.Escalation != nil {
		e := *w.Escalation
		e.Transitions = copyOf(w.Escalation.Transitions)
		w.Escalation = &e
	}
	if w.Bump != nil {
		b := *w.Bump
		w.Bump = &b
	}
	if w.Landing != nil {
		l := *w.Landing
		w.Landing = &l
	}
	if w.LastMove != nil {
		m := *w.LastMove
		w.LastMove = &m
	}
	if w.RunsLeft != nil {
		n := *w.RunsLeft
		w.RunsLeft = &n
	}
	if w.RunsKept != nil {
		n := *w.RunsKept
		w.RunsKept = &n
	}
	if w.Land != nil {
		l := *w.Land
		w.Land = &l
	}
	w.Footprint = slices.Clone(w.Footprint)
	w.DependsOn = copyOf(w.DependsOn)
	// Nil when empty, unlike DependsOn: the wire omits these, and SpecDigest
	// must read an empty list and an absent one as one spec.
	w.Context = append([]string(nil), w.Context...)
	w.Publish = append([]string(nil), w.Publish...)
	w.PublicationsFrom = append([]string(nil), w.PublicationsFrom...)
	return w
}

// Item returns the item with the given id.
func (s State) Item(id string) (WorkItem, bool) {
	for _, w := range s.WorkItems {
		if w.ID == id {
			return w, true
		}
	}
	return WorkItem{}, false
}

// Decision returns the decision with the given id.
func (s State) Decision(id string) (Decision, bool) {
	for _, d := range s.Decisions {
		if d.ID == id {
			return d, true
		}
	}
	return Decision{}, false
}

// IntentID is the id of the intent for one attempt at one item. It is the
// item, a colon, and the attempt number, so an attempt is named once and
// planning the same attempt twice is the same intent.
func IntentID(itemID string, attempt int) string {
	return fmt.Sprintf("%s:%d", itemID, attempt)
}

// IntentItem is the item an intent's id names.
func IntentItem(id string) string {
	item, _, _ := strings.Cut(id, ":")
	return item
}

// IntentAttempt is the attempt an intent's id names, or 0 when the id carries
// no attempt at all. The digits are read one by one rather than scanned: an id
// like "wi-1:1x" is not attempt 1, because two ids that mean one attempt would
// have the count an approval is spent against count it twice (the patch schema
// spells the same rule as a pattern).
func IntentAttempt(id string) int {
	_, rest, ok := strings.Cut(id, ":")
	if !ok || rest == "" || len(rest) > 9 {
		return 0
	}
	n := 0
	for i := range len(rest) {
		if c := rest[i]; c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(rest[i]-'0')
	}
	return n
}

// openIntent is the id of an attempt of an item that has been declared and
// has not reported how it went, or "" when every one of them has. An intent is
// the record of a run, so one with no outcome is a run in flight: the item may
// not have a second, and it may not leave the list either.
func openIntent(intents []Intent, itemID string) string {
	for _, it := range intents {
		if IntentItem(it.ID) == itemID && it.Outcome == "" {
			return it.ID
		}
	}
	return ""
}

// attemptsCommitted is the number of the last attempt committed for an item,
// or 0 when none has been. Attempt numbering runs on across approvals — a
// re-approved item starts a new allowance, not a new numbering — which is what
// keeps an intent's id, the item and the attempt, unique for the item's whole
// life.
func attemptsCommitted(s State, itemID string) int {
	n := 0
	for _, it := range s.Intents {
		if IntentItem(it.ID) == itemID {
			n = max(n, IntentAttempt(it.ID))
		}
	}
	return n
}

// AttemptsUnder is how many attempts have been committed against an item
// under the approval made at approvalAt. It is the count G4 reads: the first
// attempt and its retry carry the approval's own At, so a later approval
// cannot inherit an earlier one's attempts, and the plan compares it against
// Approval.Attempts rather than against a counter. A run beside the item's own
// work, a bump included, is not one.
func AttemptsUnder(s State, itemID string, approvalAt time.Time) int {
	n := 0
	for _, it := range s.Intents {
		if IntentItem(it.ID) == itemID && it.ApprovalAt.Equal(approvalAt) && it.ownRun() {
			n++
		}
	}
	return n
}

// DecisionCalls derives the decision-agent call counts from the decisions the
// state carries and the server time, over the hour and the day now falls in.
// Every recorded decision counts, whoever recorded it: the node cannot tell a
// call the agent made from a question a person added by hand, and counting
// both is the safe direction — it stops calls, never starts one.
func DecisionCalls(s State, now time.Time) Counters {
	now = now.UTC()
	hour, day := now.Truncate(time.Hour), dayStart(now)
	var c Counters
	for _, d := range s.Decisions {
		at := d.At.UTC()
		if at.Before(day) {
			continue
		}
		c.DecisionsDay++
		if !at.Before(hour) {
			c.DecisionsHour++
		}
	}
	return c
}

// bookkeepingFields are the WorkItem fields SpecDigest leaves out: what the
// daemon records about the attempts at an item rather than what the person
// approves. It is a skip list and not an include list on purpose, so a field
// added to WorkItem later is digested without anyone remembering to add it
// here (TestSpecDigestCoversEveryFieldButTheBookkeepingList pins the nine).
//
// The ledger is one of them, and it is the one whose absence would stop the
// ladder: the daemon writes a transition every time it moves an item, and a
// digested ledger would revoke the approval at each move, so an item would
// have to be approved again for every rung it climbed (D2042, G12). The
// adoption mark is one because it says how the item entered the node rather
// than what the work is: the person approving an adopted item approves the
// brief in front of them, and a digest that covered the mark would make "a
// run the daemon took over" and "the work that was read" one question
// (D2702).
var bookkeepingFields = []string{"phase", "run_id", "spent_approval_at", "spent_approval_by", "attempts", "note", "approved", "escalation", "adopted", "bump",
	"landing", "last_move", "runs_left", "runs_kept", "split_from", "land", "footprint"}

// SpecDigest is the digest of everything a person approves when they approve
// a work item: every field but the bookkeeping list, hashed in declaration
// order as `name NUL json NUL`. The names are the wire names, so a field
// renamed on the wire — which is a change of meaning, not a spelling — is a
// different digest. The approve op and the launcher both use this one
// function, so what the person was shown and what is about to start cannot
// drift apart.
func SpecDigest(w WorkItem) Digest {
	return specDigestSkipping(w)
}

// The fields each migration step's front half leaves out of the walk: what the
// release that wrote the document being raised did not model, and so never
// hashed. A field added to WorkItem is in this release's walk and in no older
// one's, which is why a step names the fields rather than a version.
var (
	// digestSkippedV5 is what the release before this one left out. `adopted`
	// is absent from these lists because it is bookkeeping, and the bookkeeping
	// list is skipped by every walk.
	digestSkippedV5 = []string{"context", "publish", "publications_from"}
	// digestSkippedV4 is those, and the three fields X1 added to the walk.
	digestSkippedV4 = append([]string{"external", "body_sha256", "plan_task"}, digestSkippedV5...)
	// digestSkippedV2 is what release 2 left out: those, and `spec`.
	digestSkippedV2 = append([]string{"spec"}, digestSkippedV4...)
)

// specDigestSkipping is SpecDigest's walk with fields left out beside the
// bookkeeping list: the digest a release that did not model them computed.
// Migrate's steps are its only callers, and each computes the digest the
// release it raises from stored for an item — release 2's WorkItem carried no
// `spec`, `external`, `body_sha256` or `plan_task`, and release 3's and 4's
// carried no external id, body hash or plan task — so their walks skipped
// fields this one's does not. It has to keep answering what those releases
// answered for as long as a node from one of them may still be read, which is
// the whole of what a migration is.
func specDigestSkipping(w WorkItem, skip ...string) Digest {
	// Over the item as it is written, so that the empty case has one spelling:
	// an item built in Go carries a nil slice where the document carries [].
	// A digest that read those as two specs would revoke an approval by
	// putting the item through the wire and back.
	w = w.clone()
	t := reflect.TypeOf(w)
	v := reflect.ValueOf(w)
	h := sha256.New()
	for i := range t.NumField() {
		f := t.Field(i)
		name := f.Name
		if tag := f.Tag.Get("json"); tag != "" {
			name = strings.Split(tag, ",")[0]
		}
		if name == "" || name == "-" || slices.Contains(skip, name) || isBookkeeping(name) {
			continue
		}
		// Walked only where it is set: every digest stored before schema 9 stands.
		if name == "brief_sha256" && w.BriefSHA256 == "" {
			continue
		}
		raw, err := json.Marshal(v.Field(i).Interface())
		if err != nil {
			// A WorkItem is marshalled on every save, so a field the encoder
			// cannot take is a mistake in this package, not in the input.
			panic(fmt.Sprintf("orchestrator: SpecDigest cannot marshal %s: %v", f.Name, err))
		}
		fmt.Fprintf(h, "%s\x00%s\x00", name, raw)
	}
	return Digest("sha256:" + hex.EncodeToString(h.Sum(nil)))
}

func isBookkeeping(name string) bool {
	for _, b := range bookkeepingFields {
		if b == name {
			return true
		}
	}
	return false
}

// DigestKnown reports whether a digest is shaped like one this package
// writes, so a document is refused for a malformed one rather than read as an
// approval that can never match.
func DigestKnown(d Digest) bool { return digestRE.MatchString(string(d)) }

var digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Migrate raises a state written by an older release to this one and reports
// whether it changed anything. It runs where a node is read — the store's
// Load and the daemon's start-up — so an installation that upgrades once
// (the HARD RULE: `fugaro update` is the whole upgrade) keeps working without
// an operator step. Every step keeps the fields it does not understand: v0
// was the node before the schema carried a version, so a v0 document that
// already carries a later field is stamped, not rewritten, and nothing here
// clears a field.
//
// The steps are one version at a time, each with its own reason:
//
//   - 0 is the node from before the schema carried a version, so the stamp is
//     the whole step.
//   - 1 is the node from before the ladder kept its ledger. The ledger is
//     optional — an item the ladder has not acted on carries none, and a rung
//     is what a ledger is for — so the stamp is the whole step here too, and
//     the daemon's next tick writes the first transition of an item it acts on.
//   - 2 is the node from before a work item carried a spec, which SpecDigest
//     covers. This is one of the two steps that rewrite something a person
//     wrote: the walk sees one field more, so every digest stored under the old
//     walk is a digest the item no longer digests to, and a standing approval
//     left that way is an approval that never launches again (nextAttempt
//     refuses it, recovery abandons the intent as an edited spec, and the ladder
//     has nothing to stand on). redigest rewrites exactly those and nothing else.
//   - 3 is the node from before the ladder's ledger named the item it is on.
//     The block is what the reports job may read and the item beside it is what
//     that reader is refused (E12, F27), so a ledger written before `repo` and
//     `run_id` joined it is a ledger a per-repository digest cannot place. Both
//     values are already on the item, so fillEscalationV3 copies them across;
//     the ladder rewrites the whole block at the item's next move anyway, and
//     this step is what covers an item that has stopped moving.
//   - 4 is the node from before a work item carried the ticket it came from,
//     that ticket's body hash and its plan task (X1, D2720, D2728). All three
//     are digested — the person approving a ticket item approves the body they
//     read — so this step rewrites stored digests as the 2 -> 3 step does, and
//     for the same reason: an approval left under the old walk is an approval
//     that never matches its item again. The three fields are empty on every
//     item of such a node, so what changes is the walk and not the item.
//   - 5 is the node from before a work item carried context, publish and
//     publications_from. All three are digested, so this step rewrites stored
//     digests for the same reason.
//   - 6 is the node from before publication inputs named their upstream and
//     before the bump's fields. All are absent from such a node and none moves
//     an item's digest, so the stamp is the whole step.
//   - 7 is the node from before a spent approval kept who gave it. The name is
//     gone from such a node, so the stamp is the whole step.
//   - 8 is the node from before a brief could live outside it. An item without
//     brief_sha256 digests as it did, so the stamp is the whole step.
//   - 9 is the node from before landing and the next move. Nothing it added is
//     digested, so the stamp is the whole step, and `fugaro update` is what
//     allows it (RaisedPath).
//
// A state newer than this release is left exactly as it is and reported as
// unchanged: the caller's validator refuses it, which is the fail-closed
// answer for a document a later release wrote.
func Migrate(s State) (State, bool) { return migrateTo(s, SchemaVersion) }

func migrateTo(s State, version int) (State, bool) {
	changed := false
	for s.SchemaVersion >= 0 && s.SchemaVersion < version {
		switch s.SchemaVersion {
		case 0:
			s.SchemaVersion = 1
		case 1:
			s.SchemaVersion = 2
		case 2:
			s.SchemaVersion = 3
			redigestV2(&s)
		case 3:
			s.SchemaVersion = 4
			fillEscalationV3(&s)
		case 4:
			s.SchemaVersion = 5
			redigestV4(&s)
		case 5:
			s.SchemaVersion = 6
			redigest(&s, digestSkippedV5)
		case 6:
			s.SchemaVersion = 7
		case 7:
			s.SchemaVersion = 8
		case 8:
			s.SchemaVersion = 9
		case 9:
			s.SchemaVersion = 10
		default:
			// A version with no step of its own is one this release cannot
			// place — the chain has a hole in it, which is a bug here rather
			// than in the document. Stop, and let the validator refuse the
			// number rather than stamp it forward as something it is not.
			return s, changed
		}
		changed = true
	}
	return s, changed
}

// redigestV2 rewrites the digests a schema version 2 document stored, so that
// an approval a person gave before `spec` joined the walk is still the item's
// own after it.
func redigestV2(s *State) { redigest(s, digestSkippedV2) }

// redigestV4 rewrites the digests a schema version 4 document stored, so that
// an approval a person gave before the item's external id, its ticket body's
// hash and its plan task joined the walk is still the item's own after it.
func redigestV4(s *State) { redigest(s, digestSkippedV4) }

// redigest is the one step both of those are: it rewrites every digest on the
// node that equals what the walk of the release being raised answered for its
// own item, and the digest the item has now. skip is the fields that release's
// walk left out.
//
// Only a digest equal to the old walk's answer is touched. That is what makes
// the step exact: a stored digest that was the item's is rewritten, and one
// that was not — an approval an edit has since moved past, an intent left
// behind by that edit — is left as it is, because there is no spec it ever
// matched and rewriting it would be this release approving something nobody
// read. Rewriting only the values equal to the old walk's answer also keeps
// every agreement between them: two digests that were equal to it were equal
// to each other, and two that were not stay as unequal as they were
// (approvalCovers, normalRunsUnder).
//
// An intent whose item the node no longer carries is left alone: the item was
// archived out, there is nothing to compute a digest from, and no plan reaches
// an archived item.
func redigest(s *State, skip []string) {
	items := make(map[string]WorkItem, len(s.WorkItems))
	for _, w := range s.WorkItems {
		items[w.ID] = w
	}
	for i := range s.WorkItems {
		w := &s.WorkItems[i]
		if w.Approved != nil && w.Approved.SpecDigest == specDigestSkipping(*w, skip...) {
			w.Approved.SpecDigest = SpecDigest(*w)
		}
	}
	for i := range s.Intents {
		w, ok := items[IntentItem(s.Intents[i].ID)]
		if !ok || s.Intents[i].SpecDigest != specDigestSkipping(w, skip...) {
			continue
		}
		s.Intents[i].SpecDigest = SpecDigest(w)
	}
}

// fillEscalationV3 gives every ledger on the node the two names the reports
// job's read needs and the item beside it holds: the item's repository, and a
// run for the chain (E12, F27). What this node records is the item's own run —
// its last transition names no run, so the transition the block's EnteredAt is
// the `at` of carries nothing finer to copy — which is the same value a block
// written today carries when the rung that entered it launched nothing. An
// item with no run keeps an empty RunID, which is the absence the reader
// already handles; the ladder rewrites the whole block at the item's next move
// anyway, and this step is what covers an item that has stopped moving.
//
// A block that already names either one is left as it is: this release's own
// ledger has them, and a guess never overwrites a value.
func fillEscalationV3(s *State) {
	for i := range s.WorkItems {
		w := &s.WorkItems[i]
		if w.Escalation == nil {
			continue
		}
		if w.Escalation.Repo == "" {
			w.Escalation.Repo = w.Repo
		}
		if w.Escalation.RunID == "" {
			w.Escalation.RunID = w.RunID
		}
	}
}

// OverCap reports whether the node is over its size target. The daemon fails
// closed on a true answer (O6 plans no spawn) rather than writing a document
// the RTDB rules refuse or one a reader cannot afford.
func OverCap(s State) bool { return stateBytes(s) > MaxStateBytes }

// The retention rule's own bounds: what is kept of the parts of the node that
// are history rather than work. They sit below the caps ValidateState refuses
// at, because retention's job is to keep the node small, not to hold as much
// as the document is allowed to carry.
const (
	keptTerminal = 8
	keptArchived = 16
	keptResolved = 8
	keptFacts    = 32
)

// Retain returns s with its history aged out, so the node stays inside the
// size target: terminal items past their grace and their retention, resolved
// decisions and old intents are archived out past the bounds above, and a
// brief, whose only job was to describe a launch, goes with the item it
// launched.
//
// An item leaves the work list by the aging rule (agedOut), which is what keeps
// a long tail of abandoned items — failed days ago, nothing waiting on them —
// from filling the node with nothing a compaction can drop.
//
// Three things are never evicted, for one reason: the spawn caps are derived
// from the committed intents (O6), so an eviction would raise the allowance a
// cycle has left.
//
//   - an intent younger than RetentionWindow, the longest window a cap counts
//     over, however much the node needs the room;
//   - any intent of an item whose Approved still stands: a standing approval
//     is one the plan may still spend, so an item paused by a cap or by the
//     kill switch for longer than the window must not come back with its
//     count reset and spend the same retry again;
//   - any intent the item's SpentApprovalAt names, which is the retry that
//     was already charged, for the same reason.
//
// An intent with no outcome whose item is still in the list is never evicted
// either, and for a different reason: it is a run that has not reported, and
// it is what keeps that run's id, the phase its result lands in and the
// attempt number it was made under — none of which anything else in the
// document records. An item whose approval is gone — the daemon having
// cancelled it under the run, a session having edited the spec mid-run — is
// exactly the one none of the three rules above reaches, and it is not one
// retention may leave without its run.
//
// A resolved decision the call count reads is never evicted either, and for
// the same reason: the decision-agent call counts are derived from the
// decisions the document carries, so dropping one inside the window
// DecisionCalls reads — the day now falls in, and not the rolling one the
// spawn caps use — would lower the count, the cap moving the other way, which
// is the one direction it must never move (countedDecision).
//
// An item that has left the work list protects nothing: nothing relaunches
// under its approval, so its intents age out with the window like any other.
//
// A hold is a control rather than history, so the trim never drops one
// (retainFacts, shrinkOne); what it forgets is the hold of an item that has
// left the list, because a hold naming no item is a key a later item handed
// that id would come back paused by (pruneOrphanHolds).
//
// A session that inflates facts, items or decisions therefore cannot push an
// in-window intent out; it can only spend the room the node has. If the node
// is still over the target once everything droppable is gone, Retain leaves
// it over the target and OverCap says so — the daemon stops spawning, fail
// closed, rather than the count moving.
func Retain(s State, now time.Time) State {
	// On a copy: the passes below drop history in place — a slice shortened
	// through its own backing array, a fact deleted from the map — and a
	// caller that kept the state it passed in would go on reading one that no
	// longer matches what is stored, down to a digest it hands a launcher.
	s = s.Clone()
	s.WorkItems, s.Archived, _ = retainItems(s, now)
	pruneOrphanHolds(&s)
	s.Decisions = retainDecisions(s.Decisions, now)
	s.Facts = retainFacts(s.Facts)
	s.Intents = retainIntents(s, now)
	for OverCap(s) && shrink(&s, now) {
	}
	return s
}

// retainItems ages the terminal items the aging rule lets go out of the work
// list and drops the oldest archived entries past keptArchived, reporting how
// many archived entries the trim took so a compaction can record the drop
// (Compact): an archive trim is the only drop of a node whose finished work is
// already archived, and a report that left it uncounted would call such a
// compaction a no-op and throw the shrink away.
//
// An item leaves by the aging rule (agedOut), which is what lets a long tail of
// finished items — the work list that filled the node with nothing a compaction
// could drop — age out the way finished work always has: a tail of abandoned
// launches stops being the bulk of the node once the grace and the retention
// (TerminalGrace, TerminalRetention) beside it have run. What that rule refuses
// is never taken: an item an approval or the ladder's ledger still holds inside
// its retention, an attempt of it in flight, a dependent still naming it, a
// question a person still owes an answer to, and the grace of an item that
// stopped too recently for a person to have seen it.
//
// A compaction that is still over target once this pass has run takes the rest
// one step at a time (shrink, which reads the same rule without the retention
// and no count of its own), so the count below is only what a node inside its
// target keeps: it is never what stands between a full node and the room its
// next write needs.
func retainItems(s State, now time.Time) ([]WorkItem, []Archived, int) {
	work, archived := s.WorkItems, s.Archived
	finished := 0
	for _, w := range work {
		if w.Phase.terminal() {
			finished++
		}
	}
	// One pass is not always enough: an item another finished item depends on
	// becomes ageable only once that dependent has gone, so a chain comes
	// apart from its end inwards one pass at a time. The loop stops as soon as
	// a pass drops nothing, which is a set of terminal items that depend on
	// one another — those stay, and shrink and OverCap take it from there.
	for finished > keptTerminal {
		dropped := false
		kept := make([]WorkItem, 0, len(work))
		for _, w := range work {
			if finished > keptTerminal && agedOut(work, s.Intents, s.Decisions, w, now) == nil && !awaitsRetry(s, w) {
				archived = append(archived, s.archivedLine(w, string(w.Phase), now))
				finished--
				dropped = true
				continue
			}
			kept = append(kept, w)
		}
		work = kept
		if !dropped {
			break
		}
	}
	trimmed := 0
	if len(archived) > keptArchived {
		trimmed = len(archived) - keptArchived
		archived = archived[len(archived)-keptArchived:]
	}
	return work, archived, trimmed
}

// retainDecisions drops the oldest resolved decisions past keptResolved, but
// never more than the ones the call counts are not derived from. An open
// question is never dropped either: it is something a person still owes an
// answer to.
func retainDecisions(decisions []Decision, now time.Time) []Decision {
	drop := 0
	for _, d := range decisions {
		if d.Resolved() && !countedDecision(d, now) {
			drop++
		}
	}
	drop -= keptResolved
	if drop <= 0 {
		return decisions
	}
	kept := make([]Decision, 0, len(decisions))
	for _, d := range decisions {
		if drop > 0 && d.Resolved() && !countedDecision(d, now) {
			drop--
			continue
		}
		kept = append(kept, d)
	}
	return kept
}

// countedDecision reports whether DecisionCalls counts a decision at now,
// which is what makes it un-evictable: the count is derived from the
// decisions the document carries, so losing one inside the window would lower
// it.
//
// The window is the one DecisionCalls reads and nothing wider: the day now
// falls in, whose start is the boundary that function truncates to (the hour
// is inside it, both being truncations of the same now). RetentionWindow is
// the safe direction and the wasteful one — it is the spawn caps' rolling day,
// so a decision made yesterday evening would still be un-evictable hours after
// no cap counts it, and retention, unable to drop a day of the call ledger,
// would drop a person's facts to make room for the loop's bookkeeping instead.
// What this protects is exactly what an eviction could move a count by.
func countedDecision(d Decision, now time.Time) bool {
	return d.Resolved() && !d.At.UTC().Before(dayStart(now))
}

// dayStart is the boundary DecisionCalls reads the day's count from.
func dayStart(now time.Time) time.Time { return now.UTC().Truncate(24 * time.Hour) }

// retainFacts keeps the facts whose keys sort first past keptFacts, and every
// kept fact (keptFact) whatever its key sorts as. A fact has no age to sort by — the document
// keeps none, a fact being durable by definition — so the order is the key
// order, which is at least the same answer everywhere and at every run; but a
// hold is a control rather than history, and a compaction that dropped one
// would start work a person stopped.
func retainFacts(facts map[string]Fact) map[string]Fact {
	if len(facts) <= keptFacts {
		return facts
	}
	kept := make(map[string]Fact, keptFacts)
	for k, f := range facts {
		if keptFact(k) {
			kept[k] = f
		}
	}
	for _, k := range sortedKeys(facts) {
		if len(kept) >= keptFacts {
			break
		}
		if _, ok := kept[k]; ok {
			continue
		}
		kept[k] = facts[k]
	}
	return kept
}

// pruneOrphanHolds forgets the pauses of items the work list no longer carries.
// An item leaves on purpose through an archive or a cancel, and both forget its
// hold where they take it (dropHold); aging and the cap shrink are the two that
// take a batch of items without naming them, so the pause is cleared here over
// whatever the list is left holding. A hold naming no item is not a pause: it is
// a key a later item handed that id would inherit, and one nobody placed.
func pruneOrphanHolds(s *State) {
	for k := range s.Facts {
		id, ok := strings.CutPrefix(k, HoldFactPrefix)
		if !ok {
			continue
		}
		if _, exists := s.Item(id); !exists {
			delete(s.Facts, k)
		}
	}
}

// retainIntents drops the oldest intents that may be dropped — the ones the
// three rules on Retain leave free — down to MaxIntents.
func retainIntents(s State, now time.Time) []Intent {
	if len(s.Intents) <= MaxIntents {
		return s.Intents
	}
	drop := len(s.Intents) - MaxIntents
	kept := make([]Intent, 0, len(s.Intents))
	for _, it := range s.Intents {
		if drop > 0 && !protectedIntent(s, it, now) {
			drop--
			continue
		}
		kept = append(kept, it)
	}
	return kept
}

// protectedIntent reports whether an intent may not be evicted, by the rules
// Retain lists.
func protectedIntent(s State, it Intent, now time.Time) bool {
	if now.Sub(it.At) < RetentionWindow {
		return true
	}
	w, ok := s.Item(IntentItem(it.ID))
	if ok && w.Phase == PhaseReview {
		// The only clock ReviewIdle has: without it a fresh item reads as ageless.
		return true
	}
	if !ok {
		// The item is gone, so nothing here is in flight: no result of it can
		// land (an outcome is an upsert against the item) and nothing can be
		// relaunched under it. An open intent of one is history like any other
		// — kept, it would pin the intent cap forever with nothing able to
		// drop it, which is a node that never comes back under its target.
		return false
	}
	if it.Outcome == "" {
		// The item is here and its run has not reported, whatever became of
		// the approval on the way (the daemon may have cancelled the item
		// under it, or a session edited the spec): this declaration is the run
		// id, the phase its result lands in and the attempt number it was made
		// under, and nothing else in the document says the run is there.
		return true
	}
	if w.Approved != nil && w.Approved.At.Equal(it.ApprovalAt) {
		return true
	}
	return w.SpentApprovalAt != nil && w.SpentApprovalAt.Equal(it.ApprovalAt)
}

// shrink drops one more piece of history from a node that is still over the
// target after the passes above, and reports whether it dropped anything. The
// order is what each loss costs: entries that only record something already
// finished first, then the facts, because a fact is something the loop still
// works from — a fact it needs again it can write again, but nothing will write
// it back on its own — and last an approved retry that waits (awaitsRetry).
//
// It stops at what the node is for: an open decision, a resolved one inside
// the window a call count is derived over, an item something still waits on
// (agedOutForRoom), a protected intent, a hold and the goal are never dropped,
// so a node over the target with nothing but those left stays over it and
// OverCap says so.
// That is the fail closed direction: the daemon stops spawning rather than a
// count moving.
//
// A terminal item goes whole rather than losing its brief: an item with an
// empty brief is not a document this release reads back, and the entry it
// would leave in the archived list is room the node is short of.
func shrink(s *State, now time.Time) bool {
	_, ok := shrinkOne(s, now)
	return ok
}

// shrinkOne is one step of shrink, and it names the section it dropped from so
// that a compaction can report what each step cost (Compact). The kinds are the
// section names the state's own document uses.
//
// Its work step reads agedOutForRoom and not agedOut: a node that needs the
// room takes the oldest terminal item nothing else holds and no approved retry
// waits on, without waiting out the retention a standing approval or the
// ladder's ledger would otherwise get.
// The list is oldest-first (a new item is appended), so the first one the rule
// lets go is the oldest one there is.
func shrinkOne(s *State, now time.Time, unreferenced ...string) (string, bool) {
	if len(s.Archived) > 0 {
		s.Archived = s.Archived[1:]
		return "archived", true
	}
	for i, d := range s.Decisions {
		if d.Resolved() && !countedDecision(d, now) {
			s.Decisions = append(s.Decisions[:i], s.Decisions[i+1:]...)
			return "decisions", true
		}
	}
	for i, w := range s.WorkItems {
		if agedOutForRoom(s.WorkItems, s.Intents, s.Decisions, w, now) == nil && !awaitsRetry(*s, w) {
			s.WorkItems = append(s.WorkItems[:i], s.WorkItems[i+1:]...)
			pruneOrphanHolds(s)
			return "items", true
		}
	}
	// After every terminal item: a review item still has a pull request open.
	for i, w := range s.WorkItems {
		if slices.Contains(unreferenced, w.ID) && idleInReview(*s, w, now) {
			s.WorkItems = append(s.WorkItems[:i], s.WorkItems[i+1:]...)
			return "items", true
		}
	}
	for i, it := range s.Intents {
		if !protectedIntent(*s, it, now) {
			s.Intents = append(s.Intents[:i], s.Intents[i+1:]...)
			return "intents", true
		}
	}
	if len(s.Facts) > 0 {
		keys := sortedKeys(s.Facts)
		for i := len(keys) - 1; i >= 0; i-- {
			if keptFact(keys[i]) {
				continue
			}
			delete(s.Facts, keys[i])
			return "facts", true
		}
	}
	// An approved retry goes last, and only so that a full node can shrink.
	for i, w := range s.WorkItems {
		if agedOutForRoom(s.WorkItems, s.Intents, s.Decisions, w, now) == nil {
			s.WorkItems = append(s.WorkItems[:i], s.WorkItems[i+1:]...)
			pruneOrphanHolds(s)
			return "items", true
		}
	}
	return "", false
}

// awaitsRetry reports whether a failed item has an approved attempt left. What it
// waits for, a hold on new runs above all, may last longer than any grace, so its
// age is no reason to drop it.
func awaitsRetry(s State, w WorkItem) bool {
	a := w.Approved
	if a == nil || w.Phase != PhaseFailed || a.SpecDigest != SpecDigest(w) || runsLeft(s, w) == 0 {
		return false
	}
	n := normalRunsUnder(s, w, *a)
	return n == 0 || n < a.Attempts && failedUnder(s, w.ID, a.At, a.SpecDigest)
}

// idleInReview reports whether a review item has sat for ReviewIdle with no run
// open, no question, no hold, no dependent and no bump still to do. One from an
// issue or a plan stays: the next sync or import would write it again as new
// work.
func idleInReview(s State, w WorkItem, now time.Time) bool {
	if w.Phase != PhaseReview || w.External != "" || w.PlanTask != "" || s.Holds(w.ID) || len(w.PublicationsFrom) > 0 && (w.Bump == nil || !w.Bump.Done) {
		return false
	}
	age, hasAge := itemAge(s.Intents, w.ID)
	if at, ok := lastMove(w, age, hasAge); ok && now.Sub(at) < ReviewIdle {
		return false
	}
	return heldByAQuestion(s.Decisions, w) == nil && heldByOthers(s.WorkItems, s.Intents, w) == nil
}

// archivable reports whether an item may leave the list it is in, and the
// refusal that says why not when it may not, so that every caller says the
// same thing about the same item: it is finished, no approval still stands on
// it, no attempt of it is in flight, and nothing left in the list names it in
// DependsOn.
//
// It is the rule a person's own archive answers to (applyArchive, D1241), and
// it is deliberately narrower than agedOut: only Done items leave here, so a
// person cannot archive an item a run only failed, which is one they may still
// re-open (failed -> queued, CanMoveTo).
func archivable(work []WorkItem, intents []Intent, w WorkItem) error {
	// The approval is asked first because it is the one refusal a caller can
	// act on: an item an approval stands on is one whose spec may be edited,
	// which revokes it, and then it can go — and an approved item is never a
	// finished one (ValidateState refuses the pair), so the phase question
	// would answer for it with something the caller cannot do anything about.
	if w.Approved != nil {
		return approvalRefusal(w)
	}
	if !w.Phase.Done() {
		return fmt.Errorf("%w: %q is %s, and only a finished item leaves the work list", ErrInvalid, safetext.OneLine(w.ID), w.Phase)
	}
	return heldByOthers(work, intents, w)
}

// agedOut reports whether the aging rule may take an item out of the live work
// list, and the refusal that says why not when it may not. It is the rule the
// retention pass reads — the compaction's own first passes, and Retain — and it
// is wider than archivable by exactly one phase and one age:
//
//   - a terminal item (terminal) may go, which is Done widened by failed, so a
//     long tail of abandoned failures stops filling the node;
//   - but not before TerminalGrace has run since it last moved, so a person
//     still sees a failure they can re-open before it leaves;
//   - and not before TerminalRetention has run since it last moved either, for
//     an item a standing approval or the ladder's ledger still holds: those are
//     history once the retention is up, and an item the daemon has not retried
//     and the ladder has not walked for days is the abandoned tail, not work.
//     Both callers keep an approved retry longer still (awaitsRetry).
//
// The compaction's shrink step reads the same rule without that last bound
// (agedOutForRoom), because a node over its target has no room to wait it out.
//
// What either rule never takes, whatever the age, is what something still waits
// on, and that is what this function exists to state: an item with an attempt in
// flight (a run that has not reported, live or paused), an item a dependent
// still names (a plan edge that is not done), an item blocked on anything at
// all (a phase that waits by definition), and an item a question on the node
// still waits on a person for (heldByAQuestion). Only a person or a plan edge
// can hold an item open past the retention; nothing else does.
func agedOut(work []WorkItem, intents []Intent, decisions []Decision, w WorkItem, now time.Time) error {
	return agedOutWith(work, intents, decisions, w, now, false)
}

// agedOutForRoom is the aging rule the shrink step reads, which is agedOut for
// a node that needs the room: TerminalGrace, read from the item's last move of
// any kind rather than from its last attempt alone, and no retention. A node
// over its target cannot hold three days of history it has no room for — the
// review of the first fix found exactly that shape stuck, a node at its cap
// whose bulk was items a standing approval or the ladder's ledger held a day
// old, and a node that cannot shrink is a node that refuses the very write its
// next fold needs — so the room comes out of the oldest item that has stood
// untouched past the grace, and out of nothing else.
//
// What it still never takes is what something is doing with the item: a run
// that has not reported, a dependent that names it, and an open question a
// person owes an answer to hold it whatever the node's size, and an item whose
// own last move is inside the grace is one a person has just seen. A node that
// carries nothing but those stays over target and Report.Reached says so, which
// is the fail-closed direction: the daemon names it rather than taking work.
func agedOutForRoom(work []WorkItem, intents []Intent, decisions []Decision, w WorkItem, now time.Time) error {
	return agedOutWith(work, intents, decisions, w, now, true)
}

// agedOutWith is the rule both callers share, and forRoom is which side of it
// they read. The retention pass (forRoom false) keeps an item for TerminalGrace
// after its last attempt and, past that, honours the standing approval or the
// ladder's ledger for TerminalRetention. The shrink step (forRoom true)
// measures the grace from the item's last move of any kind — never only from
// its last attempt, so a hold a person or the ladder has just refreshed still
// holds — and reads no retention at all, so a hold a day old does not stand in
// the way of the write the node is trying to make.
func agedOutWith(work []WorkItem, intents []Intent, decisions []Decision, w WorkItem, now time.Time, forRoom bool) error {
	if !w.Phase.terminal() {
		return fmt.Errorf("%w: %q is %s, and only a terminal item ages out of the work list", ErrInvalid, safetext.OneLine(w.ID), w.Phase)
	}
	age, hasAge := itemAge(intents, w.ID)
	if forRoom {
		if at, ok := lastMove(w, age, hasAge); ok {
			if waited := now.Sub(at); waited < TerminalGrace {
				return fmt.Errorf("%w: %q last moved %s ago, inside the %s an item is kept after its last move", ErrInvalid, safetext.OneLine(w.ID), waited.Truncate(time.Minute), TerminalGrace)
			}
		}
	} else {
		if hasAge {
			if waited := now.Sub(age); waited < TerminalGrace {
				return fmt.Errorf("%w: %q stopped %s ago, inside the %s an item is kept after its last attempt", ErrInvalid, safetext.OneLine(w.ID), waited.Truncate(time.Minute), TerminalGrace)
			}
		}
		// The approval and the ledger are checked only while the retention has
		// not run: past it they are history like anything else, and what
		// protects the item then is what something is still doing with it.
		if !retentionElapsed(w, age, hasAge, now) {
			if w.Approved != nil {
				return approvalRefusal(w)
			}
			if w.Escalation != nil {
				return fmt.Errorf("%w: %q carries an escalation ledger, and an item the ladder still owns does not leave the list", ErrInvalid, safetext.OneLine(w.ID))
			}
		}
	}
	if err := heldByAQuestion(decisions, w); err != nil {
		return err
	}
	return heldByOthers(work, intents, w)
}

// retentionElapsed reports whether TerminalRetention has run since the item
// last moved, which is what lets the aging rule stop honouring the item's
// standing approval and the ladder's ledger.
func retentionElapsed(w WorkItem, age time.Time, hasAge bool, now time.Time) bool {
	at, ok := lastMove(w, age, hasAge)
	return !ok || now.Sub(at) >= TerminalRetention
}

// lastMove is the newest moment an item records about itself — its last
// attempt, the approval a person gave, the approval a retry spent, the ladder's
// last transition — so an item the ladder moved an hour ago is young whatever
// its attempts' age, and one nothing has touched in days is old whatever stands
// on it. ok is false for an item that records none of them: such an item is
// older than anything the document keeps, so every window has run for it.
func lastMove(w WorkItem, age time.Time, hasAge bool) (time.Time, bool) {
	newest, ok := age, hasAge
	consider := func(at time.Time) {
		if !ok || at.After(newest) {
			newest, ok = at, true
		}
	}
	if w.Approved != nil {
		consider(w.Approved.At)
	}
	if w.SpentApprovalAt != nil {
		consider(*w.SpentApprovalAt)
	}
	if w.Escalation != nil {
		consider(w.Escalation.EnteredAt)
	}
	return newest, ok
}

// heldByAQuestion reports the refusal for the item a question on the node still
// waits on a person's answer to: the stop the stalled rule recorded and the rung
// the ladder asked about, each named after the item.
//
// A question about an item the work list no longer holds is one nobody can
// answer, and the item it names is the only thing that says which pull request
// or which rung the question is about, so the item outlives its own grace and
// its retention for as long as the question stands. The ladder's ledger is not
// this rule's: an item the ladder is still walking is held by the ledger's own
// age (agedOut's retentionElapsed), and one it walked days ago is the abandoned
// tail the retention exists to clear.
func heldByAQuestion(decisions []Decision, w WorkItem) error {
	ids := []string{stalledQuestionID(w.ID), ladderQuestionID(w.ID)}
	// A later attempt's question carries the attempt in its name (foldOps).
	for n := 1; n <= MaxIntents; n++ {
		ids = append(ids, stalledQuestionID(w.ID+"-"+strconv.Itoa(n)))
	}
	for _, id := range ids {
		for _, d := range decisions {
			if d.ID == id && !d.Resolved() {
				return fmt.Errorf("%w: %q waits on the open question %q, and an item a person still owes an answer to does not leave the list", ErrInvalid, safetext.OneLine(w.ID), safetext.OneLine(d.ID))
			}
		}
	}
	return nil
}

// approvalRefusal is the one refusal both rules give an item a person's
// approval still stands on, worded once so the two cannot drift.
func approvalRefusal(w WorkItem) error {
	return fmt.Errorf("%w: %q still carries an approval: an edit to its spec revokes it, and then it can be archived", ErrActorNotAllowed, safetext.OneLine(w.ID))
}

// heldByOthers reports the refusal for the checks an item's own phase and age
// cannot answer: an attempt of it in flight and a dependent still naming it.
//
// An attempt with no outcome is a run that has not reported — live or paused,
// the document cannot tell the two apart and neither may be dropped: the item
// is what carries its run id and the phase a result would land in, so an item
// archived out from under one leaves an outcome with nowhere to go. A dependent
// that is still live would be stranded by the loss — the loop cannot start an
// item whose dependency is not there — and a dependent that is finished would
// be left holding a reference to an item the document no longer carries, which
// is a document this release does not read back.
func heldByOthers(work []WorkItem, intents []Intent, w WorkItem) error {
	if open := openIntent(intents, w.ID); open != "" {
		return fmt.Errorf("%w: the attempt %s has not reported how it went, and an item with a run in flight does not leave the list", ErrInvalid, safetext.OneLine(open))
	}
	for _, o := range work {
		if o.ID == w.ID {
			continue
		}
		if o.ID == w.SplitFrom && !o.Phase.Done() {
			return fmt.Errorf("%w: %q is a piece of %q, which is not finished", ErrInvalid, safetext.OneLine(w.ID), safetext.OneLine(o.ID))
		}
		if o.Names(w.ID) {
			return fmt.Errorf("%w: %q is still named by %q, and a dependency that is not there is not done", ErrInvalid, safetext.OneLine(w.ID), safetext.OneLine(o.ID))
		}
	}
	return nil
}

// itemAge is when an item last had an attempt: the newest of its intents' At,
// which is the only age the document keeps for an item. ok is false for an item
// it keeps no attempt of — one whose intents have already aged out — and such
// an item is older than anything the document still records, so the grace has
// long run for it.
func itemAge(intents []Intent, item string) (time.Time, bool) {
	var newest time.Time
	ok := false
	for _, it := range intents {
		if IntentItem(it.ID) != item {
			continue
		}
		if !ok || it.At.After(newest) {
			newest, ok = it.At, true
		}
	}
	return newest, ok
}

// TierKnown reports whether a work item's rigor tier is one of the four
// internal/tier spells. The tier is an expectation of cost and time and never
// a cap, and the item carries the one the person approved, so the launch that
// comes out of the item is the one they read.
func TierKnown(name string) bool { return tier.Known(tier.Tier(name)) }

// A launch is a work item (SF3 of docs/stalled-pr-follow-up, D3620).
//
// `fugaro run` starts a run a person asked for, and until this release nothing
// on the node recorded it: the daemon follows up the items it holds under an
// approval (F60 to F62), a run started by hand was not one of them, and a night
// of hand-launched runs ended failed with nothing moving (F63). RegisterLaunch
// is the other end of that: the launcher writes the item its run is, the person
// who launched it is the approval that item carries — they approved the work by
// asking for it — and the attempt the launch already started is committed under
// that approval, so the daemon sees the run, folds its outcome, counts it and
// follows it up as it does one it launched itself.
//
// What it writes is three ops of the two classes that own them, and the order
// is the fence's: the declaration and the approval as the class that launched
// (a person, or a session acting for one), and the
// attempt — the phase, the run id, the count — as the daemon, which is the one
// class applyUpsert leaves those to. Nothing here is a new rule: the item is
// the shape adoption writes for a run already in flight (adoptedRun), the
// approval is the one work_item_approve writes (ApprovalAttempts), and the
// attempt is D1231's intent.
type LaunchItem struct {
	// RunID is the run the launcher started. It is what the committed attempt
	// carries, and the id of the item where the launch names no plan task: the
	// item is the run (D2702).
	RunID string
	// Title, Repo, Recipe, RigorTier and Brief are the item's declaration, as
	// the task the launch stored states them (task.Spec.TitleLine, .Repo,
	// .Recipe, .Tier, .Task). A look at the item a person approved is a look at
	// what the run is doing, so every one of them is the run's own and none is
	// derived from the launching machine.
	Title     string
	Repo      string
	Recipe    string
	RigorTier string
	Brief     string
	// PlanTask is the run's plan task (`<plan>/<task>`, D2704), empty for a
	// launch that names none. The item's own spec — the plan folder the daemon's
	// `spec:<name>` label is built from — is read off it rather than handed in
	// beside it, so an item cannot name one plan in its spec and another in its
	// plan task.
	PlanTask string
	// RunsPerTask is Actor.RunsPerTask, for the approval this launch may be.
	RunsPerTask projectpolicy.RunsPerTask
	// By names the person whose launch this is: the approval's By and the name
	// the declaration and the approval are written under.
	By string
	// Class is who launched: the person, or an agent's Session, whose launch
	// starts no new count once the item's runs are used up.
	Class Class
}

// LaunchShard is the node a launch's item belongs in: the plan's own where the
// launch names a plan this release can build a node for (F44, D2735), and the
// state node otherwise. It is the reading adoption applies to the runs already
// in flight (shardOf), so the two writers of one plan task's item agree on
// which node it goes to.
func LaunchShard(planTask string) Shard {
	name, ok := planOf(planTask)
	if !ok {
		return ShardState
	}
	return PlanShard(name)
}

// RegisterLaunch records the run a launcher has just started as one work item
// with an implicit approval of ApprovalAttempts attempts and the attempt that
// launch is, and answers the state that carries it and the id of the item.
//
// It is all or nothing: every Apply below is chained on the state the one
// before it made, so a refusal anywhere answers the state the caller handed in
// and a caller that saves nothing of it leaves the node exactly as it was. That
// is the safe direction for the launch — the run is already going and its money
// is already spent, so a registration that cannot be completed must not leave
// half an item (an approved one in `queued`, which the next tick launches a
// second run of) behind: nothing lands, and the daemon's own adoption is what
// folds the run in at its next start (D2702).
//
// A run the state already carries is left as it is, and the item's id is
// answered: a repeat of one launch, a run the daemon started or adopted, is not
// a second item and not a second attempt.
//
// shortcut: a launch beside a run of the same plan task is refused here, since a
// task carries one attempt at a time; the daemon adopts it at its next start.
//
// now is the server's clock as the caller read it (D1230); nothing here reads a
// clock of its own.
func RegisterLaunch(s State, in LaunchItem, now time.Time) (State, string, error) {
	if !task.ValidRunID(in.RunID) {
		return s, "", fmt.Errorf("%w: %q is not a run id", ErrInvalid, safetext.OneLine(in.RunID))
	}
	if in.By == "" {
		return s, "", fmt.Errorf("%w: a launch is the person who asked for it approving the work, and this one names nobody", ErrInvalid)
	}
	for _, w := range s.WorkItems {
		if w.RunID == in.RunID {
			return s, w.ID, nil
		}
	}
	if it, ok := attemptOf(s, in.RunID); ok {
		return s, IntentItem(it.ID), nil
	}
	id, err := launchItemID(s, in)
	if err != nil {
		return s, "", err
	}
	person := Actor{Class: in.Class, Name: cleanLine(in.By, MaxActorNameRunes), Now: now, RunsPerTask: in.RunsPerTask}
	w, exists := s.Item(id)
	if !exists || w.Approved == nil {
		// The declaration is written for a new item, and for one that stands
		// unapproved: what a run is about is the run's own account of it, so an
		// item a plan import wrote and nobody approved is declared as the work
		// this launch is doing rather than left with another brief under it. An
		// item that carries an approval is left exactly as it is — a launch that
		// approves nothing changes nothing a person read, and rewriting the
		// declaration would revoke their approval in the same breath.
		if err := declarationOf(in); err != nil {
			return s, "", err
		}
		op := WorkItemOp{ID: id, Title: &in.Title, Repo: &in.Repo, Recipe: &in.Recipe, RigorTier: &in.RigorTier, Brief: &in.Brief}
		if in.PlanTask != "" {
			op.PlanTask = &in.PlanTask
			if plan, ok := planName(in.PlanTask); ok {
				if name, foldable := specName(plan); foldable {
					op.Spec = &name
				}
			}
		}
		next, err := Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, person)
		if err != nil {
			return s, "", err
		}
		s, w = next, mustItem(next, id)
	}
	if w.Approved == nil {
		op := ApproveOp{ID: id, SpecDigest: SpecDigest(w)}
		next, err := Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemApprove, Approve: &op}}}, person)
		if err != nil {
			return s, "", err
		}
		s, w = next, mustItem(next, id)
	}
	digest, at := SpecDigest(w), w.Approved.At
	intent := IntentOp{ID: IntentID(id, attemptsCommitted(s, id)+1), RunID: &in.RunID, SpecDigest: &digest, ApprovalAt: &at}
	next, err := Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: id, Intent: &intent}}}},
		Actor{Class: Daemon, Name: person.Name, Now: now})
	if err != nil {
		return s, "", err
	}
	return next, id, nil
}

// declarationOf refuses a declaration this document would not carry, so the
// caller is told which field is wrong rather than which op failed. The recipe
// and the tier are the two the state model requires of every item and a launch
// can leave empty: a task that resolved no recipe (no --recipe and no checkout)
// and one that was launched with no --tier carry neither.
func declarationOf(in LaunchItem) error {
	if !recipe.NameRE.MatchString(in.Recipe) {
		return fmt.Errorf("%w: the recipe %q is not a recipe name", ErrInvalid, safetext.OneLine(in.Recipe))
	}
	if !tier.Known(tier.Tier(in.RigorTier)) {
		return fmt.Errorf("%w: the rigor tier %q is not one of %s", ErrInvalid, safetext.OneLine(in.RigorTier), tierList())
	}
	return nil
}

// launchItemID is the id of the item a launch writes. One plan task is one
// work item (D2704, D2746), so where the item that already stands for the
// launch's plan task is not the one this call would name, the id is that item's:
// a second item under the run id would be the duplicate the plan's own import
// refuses, and it would leave two items — one the daemon follows up, one the
// import manages — standing for one task. Where none stands, the id is the plan
// task's node, which is the id the import writes for that task, and the run id
// for a launch that names no plan task at all: the item is the run (D2702).
func launchItemID(s State, in LaunchItem) (string, error) {
	if in.PlanTask == "" {
		return in.RunID, nil
	}
	if _, ok := planName(in.PlanTask); !ok {
		return "", fmt.Errorf("%w: %q is not a plan task, and a launch's item is keyed to one as `<plan>/<task>` (D2704)", ErrInvalid, safetext.OneLine(in.PlanTask))
	}
	for _, w := range s.WorkItems {
		if samePlanTask(w.PlanTask, in.PlanTask) {
			return w.ID, nil
		}
	}
	if node := planTaskNodeOf(in.PlanTask); idRE.MatchString(node) {
		return node, nil
	}
	// A plan task whose node id is not an item id (F37: the rule admits no dot,
	// and the committed plans number their tasks with them) has no item this
	// launch may write under that name, and folding the dot would key the item
	// to a task the plan does not have. The run id is the id it gets instead —
	// the item the run is — which leaves the plan's import to meet the task's
	// item the way it meets an adopted run's.
	return in.RunID, nil
}

// planTaskNodeOf is the last element of a plan task: the node of the plan's
// graph the task is, which is what the import writes as the item's id.
func planTaskNodeOf(planTask string) string {
	return planTask[strings.LastIndex(planTask, "/")+1:]
}

// samePlanTask reports whether two plan tasks are one task of one plan: the
// plan halves folded as a spec name is (specName) and the node as written, so a
// launch that spells the plan differently from the import that wrote the item
// still lands on the item the import wrote.
func samePlanTask(a, b string) bool {
	pa, oka := planName(a)
	pb, okb := planName(b)
	return oka && okb && task.ASCIILower(pa) == task.ASCIILower(pb) && planTaskNodeOf(a) == planTaskNodeOf(b)
}

// mustItem is the item an id names in a state this call has just built one in.
// Unreachable: every op above is chained on the state the one before it made,
// and an upsert either adds the item or leaves the one that is there, so an
// absent id here would be a bug in this file rather than a caller's mistake.
func mustItem(s State, id string) WorkItem {
	w, _ := s.Item(id)
	return w
}

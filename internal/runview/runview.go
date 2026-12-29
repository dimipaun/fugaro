// Package runview joins what the runs bucket and the backend know about a
// run into one row (design §4.7, §9.1 ls): status, stage, cost and links.
// It never reports a run as more finished or more successful than
// result.json says: an execution that ended without a final record is an
// infra_error, never a success.
package runview

import (
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// Statuses beyond runstore's.
const (
	StatusUnlaunched = "unlaunched"
	StatusLaunching  = "launching" // a fresh launch claim, no launch.json yet
	StatusPending    = "pending"
	// StatusError is a run whose objects can't be trusted or read (a
	// corrupt launch.json or result.json, an execution that isn't the
	// run's): Reason says what; nothing about its progress is guessed.
	StatusError = "error"
)

// ReasonEndedBeforeStarted explains a run that died before the runner wrote
// anything: no record exists, and either the backend reports its execution as
// ended or the backend holds none at all past runstore.ClaimTTL. The runner
// never got as far as its first stage, so the run never started and its record
// is never coming -- it failed.
//
// It is derived at read time and never written back, like a preemption, and
// both surfaces read it: `fugaro runs ls` follows the run's execution, while
// `fugaro watch` never opens the backend and so covers the execution it cannot
// see through the launch it has given up (Lost).
const ReasonEndedBeforeStarted = "ended before it started"

// ReasonNoFinalRecord explains a run whose execution is gone but whose
// record never reached a final status (OOM kill, task timeout, node loss).
const ReasonNoFinalRecord = "execution ended without finalizing"

// DerivedPreempted is the read side's derivation for a run the platform
// reclaimed: a Cloud Batch job whose Spot VM was preempted ends FAILED, Batch
// does not retry it, and the runner never reaches finalize, so no object in
// the runs bucket ever records what happened. The status is derived when the
// run is read and is **never written back**: the bucket keeps what the run
// itself wrote, the launch's lease expires by its own timeout, and the
// history sweep settles the cost (the owner's 2026-10-21 ruling; design
// compute-backend.md §1.3).
const DerivedPreempted = "preempted"

// ReasonPreempted explains a row whose Derived is DerivedPreempted. It says
// what the platform did and not what the run did, because nothing about the
// run's own work is known: the record it would have said it with never came.
const ReasonPreempted = "the Batch job was preempted: its Spot VM was reclaimed before the run finalized"

// DerivedStale is the read side's derivation for a run the run index still
// carries as active and that cannot still be going: its run ID is older than
// the longest a run may be live (backend.ActiveSince, D3540), so the entry is
// what the index last wrote about the run and not a run in flight. The status
// stays `running` -- the index's own word, and the vocabulary every reader
// switches on -- and the derivation says what the read side made of it, so a
// page keeps the entry (D3203) without its start pulling the reads behind it
// back through history (F27). Nothing writes it back.
const DerivedStale = "stale"

// StaleDraftAfter is how long past its last status update a running first
// run with no recorded deadline may go before its draft is called stale.
// Stages and verifies run for many minutes and the limits are configurable,
// so it is generous. A recorded deadline always decides instead.
const StaleDraftAfter = 3 * time.Hour

// Input is everything known about one run.
type Input struct {
	Slug, RunID  string
	Task         *task.Spec
	Launch       *runstore.Launch
	Record       *runstore.Record
	Exec         *backend.Execution
	CancelMarker bool
	Claim        *runstore.Claim // the "launching" marker, if any
	// StaleActive is whether the run index still carries the run as active and
	// its run ID is older than the longest a run may be live, which is a fact
	// only an index-answered listing can have (the window reads the runs of a
	// window, and the entry it would read is the run's own record): the row is
	// then the index's word marked stale, and no execution of it is followed
	// (DerivedStale).
	StaleActive bool
	// Problem, when set, is why the run's objects can't be followed; the
	// row is then StatusError with Problem as its reason.
	Problem string
}

// Row is one run as ls and diagnose show it.
type Row struct {
	Run  string `json:"run"`
	Repo string `json:"repo"`
	// AllRepos is every repository the run touches (`all_repos`, D3705;
	// C-REPOS): the one it writes first (Repo), then its read-only context
	// repositories from the task, in the task's own order, without duplicates
	// and without empty names. Absent when the task is unreadable or names
	// none, and the console then falls back to `repo` alone (FL2b).
	AllRepos []string `json:"all_repos,omitempty"`
	Workflow string   `json:"workflow,omitempty"`
	// OAuthAccount is the named Claude account the credentials service
	// served ("" for the repository's default account,
	// docs/named-oauth-tokens/spec.md): the record's own value when it has
	// one (confirmed by the runner itself at finalize), else the launching
	// task's OAuthToken (Join falls back to it when the record has none — a
	// run that died before finalize, or whose record predates this field).
	// Still "" for a run with neither a record nor a task carrying an
	// account (or neither is readable). Informational only.
	OAuthAccount string `json:"oauth_account,omitempty"`
	// Recipe is the run's recipe: the record's, else the task's; "" when
	// neither names one (a default run launched before 0.5.0, or not started).
	Recipe string `json:"recipe,omitempty"`
	// Title is the run's job title, from the ONE place the text comes from
	// (task.Spec.TitleLine): the title its launcher stored (fugaro run
	// --title), else the task prompt's first line. "" only when there is no
	// readable task, or the task has neither. runs ls renders no title
	// column (fugaro watch is where a run is listed by title), but its
	// --json rows carry it for the console and every other reader, so no
	// reader derives the title from the task itself any more.
	Title string `json:"title,omitempty"`
	// ProjectLayer is the project layer the run's task carried, and
	// ConfigSHA256 its resolved config's sum (docs/layered-config/spec.md
	// §8); both absent before 0.6.0 and for a run that has not started.
	ProjectLayer *runstore.ProjectLayerRecord `json:"project_layer,omitempty"`
	ConfigSHA256 string                       `json:"config_sha256,omitempty"`
	RunID        string                       `json:"run_id"`
	Status       string                       `json:"status"`
	Stage        string                       `json:"stage,omitempty"`
	Reason       string                       `json:"reason,omitempty"`
	// FailureClass is why the run did not end succeeded, in the closed
	// vocabulary of docs/failure-classes/design.md §3: the class the runner
	// wrote beside the status, and — for a record written before the field
	// shipped — the reader's reading of the record's own reason (ClassOf).
	//
	// It is the record's own ending and nothing else. Absent for a run that did
	// not fail — a succeeded run, a run still going and a run that never
	// started have no cause to name, and a class on them would be a
	// classification of a success (D1464) — and absent for a row the read side
	// ends itself: a preemption, a lost execution and a cancel before launch,
	// whose record never settled, so nothing named a cause there and there is
	// no reason to read one out of — the read side's own account of those is
	// the Derived field beside this one — and `error`, the row for a run it
	// could not follow at all, whose record it may not claim to have read.
	//
	// It is a *reading* of a legacy record and says so by living in the row
	// alone: nothing writes it back to the runs bucket, and no reader treats
	// it as anything but a value of the closed vocabulary — the way the
	// Derived field beside it is a derivation and says so.
	FailureClass failure.Class `json:"failure_class,omitempty"`
	// Derived, when set, is the read side's own reading of a run the run's
	// record never settled: DerivedPreempted, for a run whose Cloud Batch job
	// ended FAILED because its Spot VM was reclaimed, and DerivedStale, for a
	// run the index still carries as active past the longest a run may be
	// live.
	// It is a *derivation* and says so by being its own field: Status stays the
	// vocabulary every reader already switches on (`failed` for a preemption,
	// `running` for a stale entry), and a consumer that does not know this field
	// loses the decoration, not the status. Nothing writes it back to the runs
	// bucket, and nothing acts on it — a row whose record is not final is
	// derived anew on every read.
	Derived string `json:"derived,omitempty"`
	// Halt is why a halted run was halted.
	Halt        *runstore.Halt `json:"halt,omitempty"`
	Batch       string         `json:"batch,omitempty"`
	RequestedBy string         `json:"requested_by,omitempty"`
	// LaunchedBy is who started the run, as the run's own launch.json
	// recorded it at launch (runstore.Launch.LaunchedBy, written from the
	// launching task's RequestedBy): a person's address, or the identity an
	// automated launch runs as (a service account, a CI runner). It is the
	// launch record's own account of itself and nothing else — absent for a
	// run whose launch.json has none (never launched, or launched by a
	// writer that recorded no identity), and never filled in from the task,
	// the record or the account the run used.
	//
	// UNTRUSTED display text, and the one field of this row that is
	// sanitised here rather than by the renderer: a launcher writes it, so
	// it can carry escapes, newlines, bidi overrides or 10 KB of text, and
	// both documents this row appears in — runs ls --json and the console
	// that reads it — are rendered as they are. safetext.Field drops what
	// could rewrite a line and caps what is left. It is read for display
	// only: nothing authorises or admits anything by it (the guard test in
	// this package fails if any other code reads the field).
	LaunchedBy string `json:"launched_by,omitempty"`
	// PlanTask is the plan task this run works on, as the run's own
	// launch.json recorded it at launch (runstore.Launch.PlanTask, from
	// task.Spec.PlanTask at fugaro run --plan-task): the id of one task in
	// one plan, the join key the console's graph screen matches a run to a
	// node by (console dependency graph plan, decision GD5).
	//
	// It is the launch record's own value and nothing else, like LaunchedBy
	// beside it: absent for a run whose launch.json has none (never
	// launched, or launched by a CLI that recorded none), and never filled
	// in from the task, which carries it for the recovery path and --retry
	// rather than for display.
	//
	// UNTRUSTED display text, dropped here unless it passes the launcher's
	// own shape check (task.PlanTaskProblem: the run's service account can
	// write launch.json too) and sanitised for the same reason the launcher
	// is (safetext.Field): a launcher writes it, and both documents
	// this row appears in — runs ls --json and the console that reads it —
	// are rendered as they are. It is a DISPLAY-ONLY join hint (the plan's
	// constraint C3): nothing decides anything by it, it is never joined
	// into a path, and a run's claim about it changes no other node's state.
	// Since console 0.118.0 it is also what the Coordinator queue prefills
	// the launch confirmation's plan-task field with (Coordinator v2 K1):
	// a second reader of the same text, not a second decision -- the
	// operator edits it or not, and the window checks it the way the flag
	// does before anything spawns.
	PlanTask  string        `json:"plan_task,omitempty"`
	PRURL     string        `json:"pr_url,omitempty"`
	Execution string        `json:"execution,omitempty"`
	LogURL    string        `json:"log_url,omitempty"`
	Created   time.Time     `json:"created"`
	Cost      runstore.Cost `json:"cost"`
	// ImageAgeS is how old the run's image was when the run started
	// (started_at minus built_at), in seconds; absent when either is unknown.
	ImageAgeS *int64 `json:"image_age_s,omitempty"`
	Terminal  bool   `json:"terminal"`
	// Settled means the row won't change on its own: terminal, or
	// unlaunched (nobody is launching it). runs ls --watch stops when every row
	// is settled; a launching row is not, since its launch.json is coming.
	Settled bool `json:"settled"`

	// Branch is the run's branch: the record's, else the task's (a
	// follow-up's, known before it starts).
	Branch  string `json:"branch,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	// ChangedFiles is the run's own record of the paths it changed (console
	// v2 design D27, F17): paths only, bounded, and with the truncation
	// recorded rather than hidden. nil when the run recorded none — a run
	// that died before finalize, or a record from before the field existed —
	// so a reader never sees an empty set where the answer is unknown.
	ChangedFiles *runstore.ChangedFiles `json:"changed_files,omitempty"`
	// OwnerDecisions is what the run's review left for the repository's owner
	// to settle (OD1): the findings a reviewer marked needs_owner, which no
	// code change can fix — the run halted on them where they were the whole
	// round, and ended a draft that waits on them otherwise. It is the
	// record's own block, bounded again on read (runstore.OwnerDecisions.Bounded)
	// and nil when the run's review left none (or the run stopped for its own
	// reason), so no reader renders "no record" as "nothing is pending". The
	// run's own reason says the count — its halt's where it halted on them —
	// and this says what each decision is, which is what a person answers.
	OwnerDecisions *runstore.OwnerDecisions `json:"owner_decisions,omitempty"`
	// Rigor is the mode the run resolved, the layer that decided it, the
	// areas that matched — each with the mode it sets and the moment it was
	// first applied at, strictest first (D23) — and the moment of the block
	// (docs/rigor-modes D22, D24): the record's own block, bounded on read
	// (runstore.RigorRecord.Bounded), and nil when the run recorded none —
	// a record from before the field existed, a run that died before
	// bootstrap, or a block that cannot be read as a decision — so no reader
	// renders "no record" as "it resolved nothing".
	Rigor *runstore.RigorRecord `json:"rigor,omitempty"`
	// Engine is the engine the run ran under, its name alone
	// (docs/engines/implementation-plan.md B3, D4126): the record's own block
	// reduced to the one value a listing shows -- runs ls's ENGINE column, the
	// console's live filter and its engine column. "" when the run recorded
	// none, which is every project with no catalog and every record written
	// before the field existed, and the fields stay absent in the row's JSON
	// then (the rule the other optional fields follow). The block's rank and
	// area are not carried: no row shows them.
	Engine string `json:"engine,omitempty"`
	// ArtifactCount and ArtifactBytes are what the run's record says it
	// delivered: how many artifacts, and their recorded total size (design
	// artifact-runs.md §9). Both are the record's own account, never a
	// bucket listing, and both are 0 for a run whose record has none —
	// which is every run that opens a pull request, so the fields stay
	// absent in its JSON (the rule the other optional fields follow).
	// The artifacts themselves, name by name, are `fugaro artifacts ls`.
	ArtifactCount int   `json:"artifact_count,omitempty"`
	ArtifactBytes int64 `json:"artifact_bytes,omitempty"`
	// TaskPR is the pull request the task continues (a follow-up);
	// RecordPR is the one the run's record names; PR is the record's,
	// else the task's.
	TaskPR   int `json:"task_pr,omitempty"`
	RecordPR int `json:"record_pr,omitempty"`
	PR       int `json:"pr,omitempty"`
	// PRState is the state of the pull request this row carries, in the
	// vocabulary of the owner's 2026-11-12 ruling: `live` (a run is going on
	// it), `ready` (no run is going and it waits only on a merge), `stalled`
	// (it had a run, no run is going, and it is not ready). The fourth word,
	// `orphan` — a pull request no run ever produced or follows — is one no
	// listing of runs can answer, because such a pull request has no row.
	//
	// It is the last state a run recorded of the pull request and not the
	// pull request's state now: no forge is read, so one merged or closed
	// after the run that left it `ready` still reads `ready`.
	//
	// A review run is on the pull request its task reviews, which its record
	// names only at the artifact stage that ends the review, so such a row
	// carries this field while `PR` beside it is still empty.
	//
	// It is the LISTING's computation and not Join's: whether a run is going
	// on a pull request is a fact about every run of that pull request, and
	// Join sees one. A read that holds a window of runs groups them by the
	// pull request they carry, takes the newest run of each group that says
	// what the pull request is (an outcome of `ready` or `draft`, so a rebase
	// or a review that changed nothing about it does not decide) and marks
	// every row of it with the answer (internal/cli's markPRStates), so the
	// field is empty on a row that carries no pull request and on every
	// document whose read is not a window — `diagnose --json`'s `row`, which
	// holds the one run it diagnoses and drops the state rather than answer
	// from a single run of a pull request — and `omitempty` is what keeps
	// that absence out of their JSON, as it does for the fields beside it.
	PRState string `json:"pr_state,omitempty"`
	// ResumeAt and ResumedBy are the pause a run ended in (contract-pause
	// R15, D3195): the instant the orchestrator will resume its chain at, and
	// the run that did resume it. A paused run is a run whose record ended
	// with the status `paused` — its execution is terminal, its chain is in
	// flight — so it is a row of this listing like any other, and these two
	// are what says the chain comes back.
	//
	// Both are the READ SIDE's computation and not Join's, like PRState beside
	// them, and neither is in the run's own records: the instant is the
	// credentials service's node for the pause (`runstore.PauseNode`,
	// `paused/<slug>/<run>`, written by the service alone before the run ends
	// paused) and the resumer is another run's task naming this one under
	// `resumes` (task.Spec.Resumes), which the read side stamps on
	// (internal/cli's markPauses, which `runs ls` and `diagnose` both call). A
	// read that makes neither leaves both absent, which is the run's own record
	// saying all it knows: it suspended itself and a resume is due, without
	// when or by whom.
	//
	// ResumeAt is absent rather than zero when the node could not be read —
	// a project with no pauses database, a read that failed, a node this
	// release does not know — because a zero instant is a time, and this
	// reader has no time to name. ResumedBy is absent until a run has resumed
	// the pause, and is a run id like PreviousRun beside it.
	ResumeAt  *time.Time `json:"resume_at,omitempty"`
	ResumedBy string     `json:"resumed_by,omitempty"`
	// PauseReason is why the pause exists at all, for the runs a launcher
	// asked to suspend themselves rather than the ones a refused credential
	// ended: the node's own word for it (runstore.PauseNode.Reason,
	// runstore.PauseReasonRequested for the launcher's own ask, contract-pause
	// PR22). It is the read side's like the two above, stamped from the same
	// node, and it is display data: a reader draws a pause it names as asked
	// for rather than as a refusal, and nothing decides by it. Absent on every
	// pause a credential decision wrote and on every node this release cannot
	// read.
	PauseReason string `json:"pause_reason,omitempty"`
	// Pause is the pause's own block, and Cause is why the credentials service
	// suspended the run (C3, contract-pause): the cause the service named on the
	// same node `resume_at` comes from (`runstore.PauseNode.Why`), one short
	// line naming the credential that ran out, the instant it is usable again
	// and what else the chain tried — never a value. It is the read side's like
	// the three above and is stamped from the same node (internal/cli's
	// markPauses). The block is absent for a run that is not paused and for a
	// node that carries no cause, which is every service of a release behind
	// this one, so a reader that does not know the key loses nothing it was
	// told. It is display data: nothing decides by it.
	Pause *RowPause `json:"pause,omitempty"`
	// Pushed means the run updated its branch, and PushedHead is the
	// commit it pushed; see Pushed.
	Pushed     bool       `json:"pushed"`
	PushedHead string     `json:"pushed_head,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	// BaseBranch is the record's base branch, when it has one.
	BaseBranch string `json:"base_branch,omitempty"`
	// PreviousRun is the run a follow-up continues.
	PreviousRun string `json:"previous_run,omitempty"`
	FollowUp    bool   `json:"follow_up"`
	// FollowUpOf is the parent a triage follow-up was filed from, as the
	// run's own task carries it (task.Spec.FollowUpOf, docs/post-review-triage
	// D1843): the parent run's ID and the keys of the deferred findings this
	// task settles, written when the task is filed and read by nobody inside a
	// run.
	//
	// It is its own fact beside FollowUp and not a second spelling of it: a
	// follow-up continues the pull request of PreviousRun (a person or a
	// command asked for it), while this names the deferral a run left behind,
	// and a run can be either without the other.
	//
	// Absent for every run that is not one of those -- every run somebody
	// asked for, and every task written before the field existed -- so
	// absence reads as "not filed from a deferral" and never as "filed for
	// no finding". Task-derived and not sanitised, like Title, Batch and
	// RequestedBy beside it: the task's text is the launcher's, and the
	// display layer sanitises it (design §5.1 rule 7).
	FollowUpOf *task.FollowUpOf `json:"follow_up_of,omitempty"`

	// DraftFallback: the host has no draft pull requests, so the PR is an
	// ordinary one with "[DRAFT]" in its title.
	DraftFallback bool `json:"draft_fallback,omitempty"`
	// NeedsGuidance is the record's own needs_guidance (docs/rigor-modes/
	// levels-implementation-plan.md LV5.2, LD8): the run's agent asked a
	// question the run may not settle by itself, so the pull request is a draft
	// whose status section opens with OPEN QUESTIONS and a follow-up answers
	// it. It is the record's flag and nothing derived: absent for a run that
	// asked nothing, which is every record written before the field existed, so
	// a reader never sees "needs guidance" where the answer is unknown.
	NeedsGuidance bool `json:"needs_guidance,omitempty"`
	// PRStatusAt is when the runner last wrote the PR's status section.
	PRStatusAt *time.Time `json:"pr_status_at,omitempty"`
	// StaleDraft means the run's record is still not final but its draft
	// PR's status section is old, or the run's execution is gone: the run
	// probably died and the draft was left as it was.
	StaleDraft bool `json:"stale_draft,omitempty"`
}

// RowPause is the pause a run ended in, as the read side stamps it off the
// credentials service's node (Row.Pause). It carries the cause alone for now:
// the instant and the resumer are on the row's own keys, so this block holds
// what a row has nowhere else to put.
type RowPause struct {
	// Cause is why the service suspended the run (runstore.PauseNode.Why),
	// display text this reader holds to its bound before it prints it.
	Cause string `json:"cause,omitempty"`
}

// Pushed reports whether the run of task t (nil when unreadable) with
// record r pushed its branch, and the commit it pushed. A record with
// pushed_head has. One with only pushing_head stopped during its push, and is
// read as pushed: the commit may be on the branch. A record written before
// follow-ups existed has no pushed_head, but then its pull request was opened only after a
// successful push: a PR number means it pushed its head_sha (none named,
// nothing pushed). That reading never applies to a follow-up, whose record
// names its PR from the start. The record tells one apart without its task
// too: a first run's branch always names its own run ID.
func Pushed(t *task.Spec, r *runstore.Record) (head string, ok bool) {
	switch {
	case r == nil:
		return "", false
	case r.PushedHead != "":
		return r.PushedHead, true
	case r.PushingHead != "":
		return r.PushingHead, true
	case r.FollowUp != nil || (t != nil && t.IsFollowUp()):
		return "", false
	}
	if id, ok := task.BranchRunID(r.Branch); ok && id != r.RunID {
		return "", false // another run's branch: a follow-up
	}
	if r.PR != nil && r.PR.Number > 0 && r.HeadSHA != "" {
		return r.HeadSHA, true
	}
	return "", false
}

// LauncherShort is a launcher identity as a text column shows it: for an
// address, the part before its @ (dana@example.com → dana, which is what
// tells two colleagues' runs apart); for anything else — a service account
// name, a CI identity, whatever an automated launch recorded — the whole
// value, since it has no local part to shorten to. An address with nothing
// before its @ shortens to "", which the caller renders as its own empty
// cell marker.
//
// It shortens what is already there; it does not make a value safe. The
// launcher is untrusted text, so callers pass a sanitised value (Row's own
// LaunchedBy is one) and sanitise the result again for the cell they write
// it into, as every other bucket-derived column does.
func LauncherShort(by string) string {
	if name, _, ok := strings.Cut(by, "@"); ok {
		return name
	}
	return by
}

// PriceBook is the compute price table one execution is priced with (a
// local override, else the backend's list price), for the execution's own
// region and machine type. The execution is passed rather than a region
// string because the region is the backend's to resolve -- a second
// platform's name need not have Cloud Run's fields, so a caller parsing the
// name would price a VM run with the empty region's table (design
// compute-backend.md §5.2) -- and because a VM's price also depends on its
// machine type.
//
// The zero Prices means "no table prices this execution": Join then records
// compute as not estimated, never as $0.00, so a machine type or region the
// table does not carry reads as unknown rather than free. A book that carries
// a source line but bills nothing at all is the same thing (priced), because
// a "$0.00" estimate cannot be told from free either.
type PriceBook func(e *backend.Execution) backend.Prices

// priced reports whether p prices anything: a book whose two rates are both
// zero bills every execution at nothing, and "compute $0.00, estimate" is
// indistinguishable from free, which §5.2 refuses. A table that carries
// genuine prices always has a positive CPU rate -- neither platform sells
// vCPU-seconds for nothing -- so this never refuses a real table; it only
// catches a caller that handed over a partly-filled one.
func priced(p backend.Prices) bool {
	return p.VCPUSecondUSD > 0 || p.GiBSecondUSD > 0
}

// ClassOf is the class a record carries: why the run did not end succeeded, as
// one value of the closed vocabulary, and nothing at all for a record that did
// not fail — a run still going, and a record that never settled, which is what
// a preemption, a lost execution and a cancel before launch leave behind. The
// class is the record's own ending, so a derivation is never one (design §3,
// D1464) — including the derivation that is a row's own: the row whose
// execution could not be followed drops the class this function answers with
// (Row.FailureClass). It answers with the record's own
// field where the record has one, and with a reading of the record's own
// reason where it does not — every record written before the field shipped
// (design §5).
//
// The reading is a reading: it never writes the record back, so the bytes the
// store handed over are the bytes the next reader gets, and the answer is
// published on the row alone. It is exported on D1454's decision: design §5's
// "the digest reads the same function" is the read the digest makes in FC7's
// Failures table, so the callers outside this package are the digest and the
// runner's own agreement walks. It lives here rather than in internal/failure because
// it reads a *runstore.Record* and failure may not import runstore (F21:
// runstore imports failure, so the import back is a cycle).
func ClassOf(rec *runstore.Record) failure.Class {
	if rec == nil || !failedStatus(rec.Status) {
		return ""
	}
	if c := knownClass(rec.FailureClass); c != "" {
		return c
	}
	// A halted record's class is its halt's family, read through this
	// package's copy of the writer's own table. The block is asked for the
	// halted status the writer asks it at: a run halted and then ended by
	// something else (an infra_error, endRefused) carries the block and a
	// class of its own, and the class describes that ending, not the halt.
	if rec.Status == runstore.StatusHalted && rec.Halt != nil {
		return haltClass(rec.Halt.Reason)
	}
	// A cancelled run is the one ending whose class the reason no longer
	// carries: finalize writes the reason the run had already failed for and
	// the class of the ending (design §4.2, "a run that was cancelled after a
	// tests failure is cancelled / cancelled"), so reading the reason here
	// would class it by a sentence the run was about to report.
	if rec.Status == runstore.StatusCancelled {
		return failure.Cancelled
	}
	return legacyClass(rec.Reason)
}

// failedStatus reports whether a record's status is an ending the run did not
// succeed under, which is the set a record's class is written for: a succeeded
// run, a run still going and a record that never settled carry none (design
// §3, D1464). An unreviewed run belongs to that set like the rest: it ended,
// and the review_unread class written beside its status is why it did not end
// succeeded, so leaving the status out would drop the writer's own class off
// the row and count the run under no cause at all (docs/binary-allow-rule's
// NV1, F34's rule that a reader and a writer cannot call one cause by two
// names).
//
// It is asked of the *record*, so the status a row derives over such a record
// — a preemption, a lost execution — never reaches it: that derivation is the
// read side's, and the record recorded no ending at all.
//
// A paused run is in neither set (contract-pause, R15): it stopped its own
// execution to be resumed by its chain, so it did not fail and it did not
// succeed, and it carries no class. It is named here rather than left to the
// return below so the word is answered rather than assumed, and so the next
// status added is a decision someone makes in this switch.
func failedStatus(status runstore.Status) bool {
	switch status {
	case runstore.StatusFailed, runstore.StatusUnreviewed, runstore.StatusHalted, runstore.StatusInfraError, runstore.StatusCancelled:
		return true
	case runstore.StatusPaused:
		return false
	}
	return false
}

// knownClass is the value a record holds, in the vocabulary this build knows:
// a value outside it is *unclassified* rather than echoed, the answer the
// vocabulary's own closure gives (failure.PropertiesOf), so a class a later
// build wrote reads as "a cause this build cannot name" instead of reaching a
// report as a row nobody defined (F27).
func knownClass(c failure.Class) failure.Class {
	if c == "" {
		return ""
	}
	if _, ok := failure.PropertiesOf(c); !ok {
		return failure.Unclassified
	}
	return c
}

// legacyClass reads a reason the runner wrote, through the fixed table below:
// the reading an old record gets, which the row publishes and which the
// digest's own read publishes too (design §5). An answer is never
// derived from the status, and a sentence the table does not carry is
// unclassified rather than a guess.
func legacyClass(reason string) failure.Class {
	lower := strings.ToLower(reason)
	// The agent's own message is looked for first, and the phrases below are
	// looked for only inside this envelope: a result whose text says the
	// provider refused the credential is a cause this table may name, while
	// the same words in a sentence the runner wrote about something else are
	// not (design §5's ordering rule).
	//
	// The envelope is the runner's own opening sentence, so it is read where
	// the runner writes it and nowhere else: every version of stageErrorReason
	// opens a stage error's reason with "stage <name>: the agent reported an
	// error (…)", and everything after those words is the agent's message. A
	// substring over the whole reason would let that message open this branch
	// and choose the class, and the stop whose reason carries model text after
	// the runner's own words is not an envelope at all: a spent OAuth
	// allowance, whose message reading "the agent reported an error: the
	// provider answered with status 403" read as a refused credential where
	// the runner wrote stage_error_unexplained. The record carries no auth, so
	// the reader cannot ask the allowance the way the writer does
	// (stageFailureClass); where the envelope sits is what it can read.
	if rest, onStage := strings.CutPrefix(lower, "stage "); onStage {
		if _, text, cut := strings.Cut(rest, ": "); cut && strings.HasPrefix(text, agentErrorPrefix) {
			return stageErrorClass(lower)
		}
	}
	for _, row := range legacyReasons {
		if strings.Contains(lower, row.reason) {
			return row.class
		}
	}
	return failure.Unclassified
}

// agentErrorPrefix is the runner's own words for a stage whose result reported
// an error (stageErrorReason, internal/runner): the one envelope a reason
// carrying model output arrives in. The words open the runner's own sentence
// for the stage — "stage <name>: the agent reported an error (…)" — and
// legacyClass reads them there, never anywhere in the reason: the model's
// message comes after the runner's words, and it may say them too.
const agentErrorPrefix = "the agent reported an error"

// authRefusedPhrases and transportFailedPhrases are this reader's copy of the
// runner's own tables (authRefusedPhrases, transportFailedPhrases, FC4's
// classifier). They are copies for the import direction's reason — the runner
// imports this package, so this package cannot import it (F21) — and the two
// sides are held together by the runner's
// TestStageErrorClassesAgreeWithTheReadersTable, which reads every phrase of
// those lists through this table.
var (
	authRefusedPhrases     = []string{"the provider answered with status 403", `"error":{"type":"authentication_error"`}
	transportFailedPhrases = []string{"stream closed before completion"}
)

// stageErrorClass names the cause inside a reason carrying the agent's own
// message, over the text the reason may hold already folded to lowercase: the
// closed vocabulary's answer, never a word of the message. A message no phrase
// names — including one that says nothing at all — is stage_error_unexplained,
// which is the class the runner writes for exactly that case (design §4.3).
func stageErrorClass(lower string) failure.Class {
	for _, p := range authRefusedPhrases {
		if strings.Contains(lower, p) {
			return failure.ProviderAuthRefused
		}
	}
	for _, p := range transportFailedPhrases {
		if strings.Contains(lower, p) {
			return failure.TransportFailed
		}
	}
	return failure.StageErrorUnexplained
}

// legacyReason is one row of the reader's table: a sentence the runner itself
// writes, lowercased, and the class the site that writes it chooses.
type legacyReason struct {
	class  failure.Class
	reason string
}

// legacyReasons is the fixed table a legacy record's reason is read through,
// in the order the rows are tried. Every entry is a sentence of the runner's
// own, written at the site named beside it, and the class is the one that site
// writes today — so a record written before the field shipped and one written
// after read the same class for the same fact (F34, D1455).
//
// The order is what tells two rows apart where one sentence carries both: a
// review round that answered nothing carries the "review round <n>" prefix
// every review refusal has, so its own longer sentence is tried first — and
// the row whose reason carries the model's own text is tried before every
// other, so that no word of that text can choose a class.
var legacyReasons = []legacyReason{
	// The OAuth account's spent allowance: stageErrorReason's own sentence for
	// it, which carries no error envelope — the agent reported no error — and
	// has the model's message after it. It is first because of that text: the
	// rows below read their sentence as a substring of the whole reason, so a
	// message that happens to say "is invalid: " or "review round " would
	// otherwise class a stopped allowance as a configuration refusal or a
	// review that did not converge. The runner answers the allowance before its
	// own tables (stageFailureClass, FC4) and the reader has to answer it in
	// the same place; the class is the runner's (FC4, O6).
	{failure.StageErrorUnexplained, "the oauth account's subscription usage limit was reached"},
	// Decide's refusals (internal/runner/outcome.go), the four classes it
	// chooses where it refuses.
	{failure.ReviewUnread, "returned no parseable verdict after a retry"},
	{failure.ReviewUnread, "no review verdict"},
	{failure.ReviewNotConverged, "review round "},
	{failure.ReviewNotConverged, "last shipped nothing: round "},
	{failure.ReviewNotConverged, "the mode was raised to "},
	// finalize's own two, and the sentence it writes instead of the first
	// when it had to commit work the suite never saw.
	{failure.UnverifiedFinalCommit, "no verified test run on the final commit"},
	{failure.UnverifiedFinalCommit, "uncommitted changes were committed at finalize, after the last verified test run"},
	{failure.TestsFailed, "tests failing on the final commit"},
	// Decide's own sentence for a suite its clock stopped (ReasonVerifyTimeout,
	// internal/runner/outcome.go): the same fact tests_failed used to cover, and
	// its class is the one ClassForVerify chooses for it.
	{failure.VerifyTimeout, "the final commit's test verify ran out of time"},
	{failure.NoCommits, "the agent made no commits"},
	// config_invalid's own two examples (design §3): a configured maximum
	// above the model's own, and a file the runner cannot read — which is the
	// shape every configuration refusal takes, fugaro.yaml's own among them.
	{failure.ConfigInvalid, "is above the model's maximum"},
	{failure.ConfigInvalid, "is invalid: "},
	// endUnchanged's reasons, the five shapes of "the pull request or the
	// branch changed under the run" (internal/runner/followup.go, runner.go),
	// which the writer classes branch_moved — and endRefused's, the same fact
	// arriving as a push the host will never accept.
	{failure.BranchMoved, "during the run; nothing was pushed"},
	{failure.BranchMoved, "no longer exists on origin; nothing was pushed"},
	{failure.BranchMoved, "during the run; nothing was overwritten"},
	{failure.BranchMoved, "during the run; the branch was pushed"},
	{failure.BranchMoved, "during finalize; the branch was pushed"},
	{failure.BranchMoved, "github refused the push:"},
}

// haltClass is which family a halt's reason belongs to: this package's copy of
// the runner's own switch (internal/runner/halt.go), which the reader cannot
// call and may not share a function with — failure may not import runstore, so
// the mapping has no home both sides can reach (F21, D1455).
//
// The copy is held to the original by the runner's
// TestHaltClassesAgreeWithTheReadersTable, which walks the whole closed set of
// reasons through both, so a reason renamed or moved to another family on one
// side and not the other is red.
func haltClass(reason runstore.HaltReason) failure.Class {
	switch reason {
	case runstore.HaltKillSwitch:
		return failure.HaltedKillSwitch
	case runstore.HaltRunCap, runstore.HaltRepoDailyCap, runstore.HaltGlobalDailyCap,
		runstore.HaltNoCap, runstore.HaltTokenCap:
		return failure.HaltedBudget
	case runstore.HaltNoCredential, runstore.HaltCredsRulesDenied,
		runstore.HaltBudgetUnavailable, runstore.HaltBudgetTokenExpired:
		return failure.HaltedCredential
	}
	if slices.Contains(runstore.GovernanceHaltReasons(), reason) {
		return failure.HaltedGovernance
	}
	return failure.Unclassified
}

// rowRepos is a run's repositories as Row.AllRepos holds them (`all_repos`,
// D3705; C-REPOS): the written repository first, then the context
// repositories, without duplicates and without empty names. It is the order
// C-REPOS's shortening rule reads, so a cell and the full list agree.
func rowRepos(repo string, context []string) []string {
	out := make([]string, 0, 1+len(context))
	seen := make(map[string]bool, 1+len(context))
	for _, name := range append([]string{repo}, context...) {
		name, _ = task.SplitContextEntry(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// Join builds the row for in, pricing compute with prices.
func Join(in Input, prices PriceBook, now time.Time) Row {
	row := Row{Run: in.Slug + "/" + in.RunID, RunID: in.RunID}
	row.Created, _ = runstore.RunTime(in.RunID)
	if t := in.Task; t != nil {
		row.Repo, row.Workflow, row.Batch, row.RequestedBy = t.Repo, t.Workflow, t.Batch, t.RequestedBy
		row.AllRepos = rowRepos(t.Repo, t.ContextRepos)
		row.Title = t.TitleLine()
	} else {
		row.Reason = "task.json unreadable"
	}
	if in.Launch != nil {
		row.Execution, row.LogURL = in.Launch.Execution, in.Launch.LogURL
		row.LaunchedBy = safetext.Field(in.Launch.LaunchedBy)
		// The run's own service account can write launch.json, so an id the
		// launcher could never have accepted is dropped, not shown.
		if task.PlanTaskProblem(in.Launch.PlanTask) == "" {
			row.PlanTask = safetext.Field(in.Launch.PlanTask)
		}
	}
	r, e := in.Record, in.Exec
	followUpFields(&row, in.Task, r)
	switch {
	case r != nil && r.Recipe != nil:
		row.Recipe = r.Recipe.Name
	case in.Task != nil && in.Task.Recipe != nil:
		row.Recipe = in.Task.Recipe.Name
	}
	switch {
	// The record's own OAuthAccount, confirmed by the runner itself at
	// finalize, is the best evidence once it exists.
	case r != nil && r.OAuthAccount != "":
		row.OAuthAccount = r.OAuthAccount
	// Otherwise fall back to the task's own OAuthToken, the account the
	// launcher actually resolved the run to run under (task.Spec.OAuthToken,
	// set once at launch, never changed afterward): a run that died before
	// finalize (no result.json at all, r == nil) or whose record predates
	// this field (r != nil but r.OAuthAccount == "") would otherwise read
	// "" indistinguishably from "used the default account" (named oauth
	// tokens task 9b, third review round, comment 3).
	case in.Task != nil:
		row.OAuthAccount = in.Task.OAuthToken
	}
	if r != nil {
		row.ProjectLayer, row.ConfigSHA256 = r.ProjectLayer, r.ConfigSHA256
		// Bounded again on read: the record is job-writable, so the row
		// never carries more than the bound or a cut set dressed as whole.
		row.ChangedFiles = r.ChangedFiles.Bounded()
		// The same for the rigor block (docs/rigor-modes D22, D24): a block
		// that cannot name a mode from the vocabulary, a layer from
		// rigor.Layers or one of D22's three moments reaches the row as none
		// at all, which is the answer its absence already gives.
		row.Rigor = r.Rigor.Bounded()
		// The engine the run ran under, its name alone (docs/engines B3,
		// D4126): the record's own block, reduced to the one value a row shows.
		if r.Engine != nil {
			row.Engine = r.Engine.Name
		}
		// Bounded again on read, like the two above: the block is the model's
		// output and the record is job-writable.
		row.OwnerDecisions = r.OwnerDecisions.Bounded()
		row.Stage = r.Stage
		if r.Reason != "" {
			row.Reason = r.Reason
		}
		row.FailureClass = ClassOf(r)
		// Whatever the status: a halted run whose finalize then failed is
		// an infra_error that still says what halted it.
		row.Halt = r.Halt
		if r.PR != nil {
			row.PRURL = r.PR.URL
		}
		if im := r.Image; im != nil && im.BuiltAt != nil && !r.StartedAt.IsZero() {
			// A build time after the start (clock skew) is not an age.
			if s := int64(r.StartedAt.Sub(*im.BuiltAt) / time.Second); s >= 0 {
				row.ImageAgeS = &s
			}
		}
		if r.Execution != "" {
			// The runner's record names the execution that owns the run; after
			// a double launch, launch.json may name the duplicate.
			row.Execution = r.Execution
		}
		// The record's artifacts: the count and the recorded total, for a
		// listing that shows a column (or a field) only when a run has one.
		row.ArtifactCount = len(r.Artifacts)
		for _, a := range r.Artifacts {
			// A negative byte count is not a size; it shows as none rather
			// than subtracting from the total (the record is untrusted text).
			row.ArtifactBytes += max(0, a.Bytes)
		}
	}
	if e != nil && row.LogURL == "" {
		row.LogURL = e.LogURL
	}
	unstarted := in.Launch == nil && r == nil
	if in.Problem != "" {
		// Settled: re-reading won't make an untrusted object trustworthy.
		row.Status, row.Reason, row.Execution, row.Settled = StatusError, in.Problem, "", true
		// The class goes with the reason and the status it was read from: this
		// ending is the read side's own, and it says the run's objects could
		// not be followed, so nothing the record holds is published -- an
		// unreadable record's reason is exactly what this row may not claim to
		// have read (Row.FailureClass).
		row.FailureClass = ""
		row.Cost = runstore.ModelOnlyCost(0, runstore.BasisAPIList)
		return row
	}
	switch {
	case r != nil && r.Status != runstore.StatusRunning:
		row.Status = string(r.Status)
	case in.StaleActive:
		// The index still carries the run as active and no run minted that
		// long ago can be: its word is kept, because the index is where this
		// row is from, and it is marked stale rather than joined with an
		// execution -- the reader follows none of such a run, and an absence
		// is not a fault (F27).
		row.Status, row.Derived = string(runstore.StatusRunning), DerivedStale
	case unstarted && in.CancelMarker:
		row.Status, row.Reason = string(runstore.StatusCancelled), "cancelled before launch"
	case unstarted && in.Claim != nil && now.Sub(in.Claim.At) < runstore.ClaimTTL:
		row.Status = StatusLaunching
	case unstarted:
		row.Status = StatusUnlaunched // no claim, or a stale one: its launcher is gone
	case e != nil && e.State == backend.StateCancelled:
		row.Status, row.Reason = string(runstore.StatusCancelled), "execution cancelled before the run finalized"
	case e != nil && e.Preempted:
		// The platform's own report of the execution settles what happened to
		// the run's machine, and the record above never settled the run: this
		// is a reclamation, not a fault, and it is derived here rather than
		// written anywhere (DerivedPreempted). It comes after the record's own
		// verdict and must: a run that DID finalize keeps what it recorded.
		row.Status, row.Reason, row.Derived = string(runstore.StatusFailed), ReasonPreempted, DerivedPreempted
	case endedBeforeStarted(e, r, in.Launch, row.Created, now):
		// The backend's report closes the run out (an execution that ended, or
		// none past the claim TTL) and nothing was ever recorded: the runner
		// died on its way up, so this row is the run's only account of itself.
		// It comes after the record's own verdict and after a preemption, and
		// must: what did finalize, and what the platform named, keep their own.
		row.Status, row.Reason = string(runstore.StatusFailed), ReasonEndedBeforeStarted
	case e != nil && e.State.Terminal():
		row.Status, row.Reason = string(runstore.StatusInfraError), ReasonNoFinalRecord+" ("+string(e.State)+")"
	case e != nil && e.State == backend.StatePending:
		row.Status = StatusPending
	case e == nil && r != nil && r.Deadline != nil && now.After(*r.Deadline):
		row.Status, row.Reason = string(runstore.StatusInfraError), "no execution found and past the run's deadline"
	case e == nil && r != nil && r.Deadline == nil && !justStarted(r, now):
		// Nothing bounds it and nothing runs it: it will never finish on
		// its own.
		row.Status, row.Reason = string(runstore.StatusInfraError), "no execution found and the run has no deadline"
	case e != nil || r != nil:
		row.Status = string(runstore.StatusRunning)
	default:
		row.Status = StatusPending // launch.json only; the backend doesn't know the execution yet
	}
	switch row.Status {
	case StatusPending, StatusLaunching, StatusUnlaunched, string(runstore.StatusRunning):
	default:
		row.Terminal = true
	}
	row.Settled = row.Terminal || row.Status == StatusUnlaunched
	row.StaleDraft = staleDraft(&row, r, now)
	// A docker-local run's compute is the launching machine's own, so a known
	// $0 (D4532); nobody else can inspect it, so say where it runs (D4530).
	local, isLocal := backend.DockerLocalCodec().Parse(row.Execution)
	if isLocal && e == nil && row.Status == string(runstore.StatusRunning) && row.Reason == "" {
		row.Reason = "running on machine " + safetext.Field(local.Job)
	}
	row.Cost = cost(r, e, prices, isLocal, now)
	if unstarted {
		// Never launched: no compute at all, which is known, not unestimated.
		row.Cost = runstore.NewCost(row.Cost.ModelUSD, 0, row.Cost.ModelBasis)
	}
	return row
}

// staleDraft reports whether row is a first run whose record is not final,
// has a PR, and either lost its execution, or (execution alive) is past its
// recorded deadline, or with no deadline has gone StaleDraftAfter without
// writing the PR's status section (a follow-up's PR may be ready,
// so it is never called a draft here).
func staleDraft(row *Row, r *runstore.Record, now time.Time) bool {
	if r == nil || r.Status != runstore.StatusRunning || r.PR == nil || r.PR.Number == 0 || row.FollowUp {
		return false
	}
	switch {
	case row.Terminal: // the execution ended or is gone, the record never finalized
		return true
	case row.Status != string(runstore.StatusRunning):
		return false
	case r.Deadline != nil:
		// Alive but past the run's own deadline: it should have ended.
		return now.After(*r.Deadline)
	case r.PR.StatusAt != nil:
		return now.Sub(*r.PR.StatusAt) >= StaleDraftAfter
	}
	return false
}

// followUpFields sets row's branch, PR and follow-up fields from task t
// and record r, either of which may be nil.
func followUpFields(row *Row, t *task.Spec, r *runstore.Record) {
	if t != nil {
		row.Branch, row.TaskPR, row.PreviousRun = t.Branch, t.PR, t.PreviousRun
		row.FollowUp = t.IsFollowUp()
		row.FollowUpOf = t.FollowUpOf
	}
	if r != nil {
		if r.Branch != "" {
			row.Branch = r.Branch
		}
		row.Outcome, row.BaseBranch = string(r.Outcome), r.BaseBranch
		row.DraftFallback = r.DraftFallback
		row.NeedsGuidance = r.NeedsGuidance
		if r.PR != nil {
			row.RecordPR = r.PR.Number
			row.PRStatusAt = r.PR.StatusAt
		}
		if !r.StartedAt.IsZero() {
			at := r.StartedAt
			row.StartedAt = &at
		}
		if fu := r.FollowUp; fu != nil {
			row.FollowUp = true
			if row.PreviousRun == "" {
				row.PreviousRun = fu.PreviousRun
			}
		}
	}
	row.PR = row.RecordPR
	if row.PR == 0 {
		row.PR = row.TaskPR
	}
	row.PushedHead, row.Pushed = Pushed(t, r)
}

// Lost reports whether launch l, of a run with no record and no execution
// the backend knows, is older than runstore.ClaimTTL, by launched_at, else
// by created (the run ID's time): the run is then lost, not pending.
func Lost(l *runstore.Launch, created, now time.Time) bool {
	at := created
	if l != nil && !l.LaunchedAt.IsZero() {
		at = l.LaunchedAt
	}
	return l != nil && !at.IsZero() && now.Sub(at) > runstore.ClaimTTL
}

// endedBeforeStarted reports whether the backend's report of a run's execution
// and the run's own objects say it died before the runner wrote anything.
//
// A record is what the runner writes as its stages run, so no record at all
// means the runner never started; the evidence that it never will comes from
// the backend. An execution the platform reports as ended is one (terminal,
// and neither preempted nor cancelled: those have their own verdicts above),
// and so is no execution at all once the launch is past runstore.ClaimTTL
// (Lost). Both then wait out the same grace period from the execution's own
// end: the runner writes its record as it exits (runner.save follows the final
// status), so a record can still be landing when the execution is already
// terminal, and a run judged in that window would be called dead a moment
// before its own account of itself arrived.
func endedBeforeStarted(e *backend.Execution, r *runstore.Record, l *runstore.Launch, created, now time.Time) bool {
	if r != nil {
		return false
	}
	if e == nil {
		return Lost(l, created, now)
	}
	if e.Preempted || e.State == backend.StateCancelled || !e.State.Terminal() {
		return false
	}
	return now.Sub(executionEndedAt(e)) >= runstore.ClaimTTL
}

// executionEndedAt is when the backend's report says an ended execution ended:
// its Completed stamp, else its Created one (the Batch backend leaves Completed
// zero). A zero time is no instant at all, so every grace period is measured
// past it -- an execution whose end is unknown is judged by what is known.
func executionEndedAt(e *backend.Execution) time.Time {
	if !e.Completed.IsZero() {
		return e.Completed
	}
	return e.Created
}

// justStarted reports whether r, a running record the runner wrote, is inside
// runstore.ClaimTTL of now. The record the runner writes as it starts carries
// no deadline -- that is written once bootstrap reads the workflow -- so a
// record this fresh with no execution the backend knows is a lookup that
// missed a run that is starting, not one the platform has lost. A record that
// names no start is not fresh: its age is unknown, so nothing about it is
// assumed (#7174).
func justStarted(r *runstore.Record, now time.Time) bool {
	return !r.StartedAt.IsZero() && now.Sub(r.StartedAt) <= runstore.ClaimTTL
}

// cost is the row's cost: the model spend from the record, and compute
// from the execution when its resources are known, priced with the price
// table of the execution's own backend, region and machine type. The
// record's own facts about the model charge that are not recomputed here are
// carried over — today CatalogStale, which `diagnose` reports (design
// provider-price-catalog.md §7, P7) — because the row is a view of that
// charge, not a second opinion on it; the compute estimate's own source line
// is carried over with it.
func cost(r *runstore.Record, e *backend.Execution, prices PriceBook, local bool, now time.Time) runstore.Cost {
	basis, model := runstore.BasisAPIList, 0.0
	var stored *runstore.Cost
	if r != nil {
		model, stored = r.CostUSD, r.Cost
		if stored != nil && stored.ModelBasis != "" {
			basis = stored.ModelBasis
		}
	}
	var c runstore.Cost
	switch {
	case local:
		c = runstore.NewCost(model, 0, basis)
	case e != nil && (e.CPU > 0 || e.MemoryGiB > 0 || e.MachineType != ""):
		// The window is the execution's own: a VM is billed from its boot
		// window with a one-minute minimum, Cloud Run from its start
		// (backend.Execution.BilledWindow). A window or a price table the
		// backend has not reported leaves compute unestimated, never 0. A
		// VM-backed execution qualifies on its machine type alone: Batch
		// reports no CPU/MemoryGiB limits, so requiring them would leave
		// every VM run on the model-only fallback (design §5.2).
		d, known := e.BilledWindow(now)
		p := prices(e)
		switch {
		case !known || !priced(p):
			c = runstore.ModelOnlyCost(model, basis)
		default:
			// A price table that bills a machine type carries that type's
			// quantities, and they decide the figure: a VM is billed for its
			// machine type whatever the workflow's resources asked for
			// (Prices.Quantities, design compute-backend.md §5.2).
			cpu, mem := p.Quantities(e.CPU, e.MemoryGiB)
			c = runstore.NewCost(model, p.ComputeUSD(cpu, mem, d), basis)
			// Only an estimate priced from a table that names itself
			// records a source line; Cloud Run's list price is what it
			// always was, and its rows are unchanged. A VM run also records
			// which time its window started from, so a reader can tell a
			// window that includes Batch's queue time from one that does
			// not (§5.2).
			if e.MachineType != "" {
				c.ComputeSource = p.Source
				if n := e.WindowNote(); n != "" {
					if c.ComputeSource == "" {
						c.ComputeSource = n
					} else {
						c.ComputeSource += "; " + n
					}
				}
			}
		}
	case stored != nil && stored.ComputeEstimated:
		c = runstore.NewCost(model, stored.ComputeUSD, basis)
		c.ComputeSource = stored.ComputeSource
	default:
		c = runstore.ModelOnlyCost(model, basis)
	}
	if stored != nil {
		c.CatalogStale = stored.CatalogStale
		// The cache token totals travel for the same reason the staleness
		// flag does: only the run's own gateway counted them, and no
		// execution the row re-prices can recompute them (P12).
		c.CacheReadTokens, c.CacheWriteTokens = stored.CacheReadTokens, stored.CacheWriteTokens
		// The tiers a call came back at that the table has no multiplier
		// for travel for the same reason: they name the conservative charge
		// the row's model figure holds, and no execution the row re-prices
		// can recover them (§6.1).
		c.ServiceTiers = stored.ServiceTiers
		// The notional part travels with the model figure: the row is a view
		// of the record's charge, and rebuilding the totals from ModelUSD and
		// ModelBasis alone would bill a cascade run's tier-A dollars as money
		// (P12, D140) -- precisely what the basis cannot tell apart. Applied
		// through WithNotional so the row's TotalUSD is recomputed from it.
		c = c.WithNotional(stored.ModelSubscriptionUSD())
	}
	return c
}

// Totals sums rows' costs (design §10.1).
type Totals struct {
	Runs             int     `json:"runs"`
	ModelUSD         float64 `json:"model_usd"`          // billed model spend: the money part of the rows' model figure
	ModelNotionalUSD float64 `json:"model_notional_usd"` // subscription model spend, not billed
	ComputeUSD       float64 `json:"compute_usd"`
	TotalUSD         float64 `json:"total_usd"`
	// ComputeNotEstimated counts the rows whose compute is unknown: their
	// compute_usd 0 means "not estimated", so the sums are a lower bound.
	ComputeNotEstimated int `json:"compute_not_estimated"`
}

// Sum totals rows.
func Sum(rows []Row) Totals {
	t := Totals{Runs: len(rows)}
	for _, r := range rows {
		// The split is the cost's own notional part, not a reading of the
		// basis: a mixed run's basis is api-list while part of its model
		// figure is the subscription's (P12, D140), and summing ModelUSD into
		// the billed column would call that part money.
		t.ModelNotionalUSD += r.Cost.ModelSubscriptionUSD()
		t.ModelUSD += r.Cost.ModelMoneyUSD()
		t.ComputeUSD += r.Cost.ComputeUSD
		t.TotalUSD += r.Cost.TotalUSD
		if !r.Cost.ComputeEstimated {
			t.ComputeNotEstimated++
		}
	}
	return t
}

// Elapsed is how long the row's run has been going, from the moment it
// started to now, and false for a row that never recorded a start. It is the
// one read of a run that has not finished — a chain measures such a run's
// time against its limit at this same figure (runstore.chainSeconds, stated
// there as well because that package is imported by this one) — and it is
// elapsed time and not a deadline: nothing here knows what the run is
// allowed to take.
func (r Row) Elapsed(now time.Time) (time.Duration, bool) {
	if r.StartedAt == nil {
		return 0, false
	}
	return now.Sub(*r.StartedAt), true
}

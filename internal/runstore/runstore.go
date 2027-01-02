// Package runstore reads and writes a run's objects in the runs bucket (design §3.3).
package runstore

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

// Status is the lifecycle state of a run.
type Status string

const (
	StatusRunning Status = "running"
	// StatusSucceeded is a ready PR, or a change set's member whose work is
	// done and whose PR the set's hold leaves a draft until its siblings
	// ship (outcome draft, D614), or (outcome none, Record.Gate "clean") a
	// check gate that found nothing to fix, so no PR was ever needed.
	StatusSucceeded Status = "succeeded"
	// StatusFailed is a draft PR exists, or (outcome none) review mode
	// refusing a pull request before checkout (no PR of its own ever
	// exists): a policy decision the runner made correctly, not an
	// infrastructure fault.
	StatusFailed Status = "failed"
	// StatusUnreviewed is a run that finished its loop, pushed and opened
	// (or updated) its pull request, and that no review verdict exists for:
	// a senior review round that answered nothing after its retry, or a run
	// whose review never produced a senior round at all. Nothing failed —
	// its tests passed — and nothing read it either, which is the state the
	// label names.
	StatusUnreviewed Status = "unreviewed"
	StatusInfraError Status = "infra_error"
	StatusCancelled  Status = "cancelled"
	StatusHalted     Status = "halted" // a budget or token limit stopped the run
	// StatusPaused is a run that suspended itself when every source its chain
	// could reach was exhausted: it saved its session, pushed its work in
	// progress as a checkpoint, wrote pause.json and asked the credentials
	// service to record the pause, and a fresh run resumes it later
	// (model-credentials-routing, D3185, R15; the shapes are pause.go's). It is
	// a status of its own and not a reuse of an existing one: a paused run is
	// in flight — it will be resumed — where a halted one has stopped, and a
	// reader that could not tell the two apart would count a paused chain as
	// lost. The execution that ends paused has ended — the container stops and
	// the lease is released (R12) — so Terminal's own rule covers it.
	StatusPaused Status = "paused"
)

// Statuses is the whole vocabulary, in source order. It is the one spelling of
// the set: result.schema.json's status enum, internal/digest's closed set and
// the statuses the budget database accepts in an outcome (internal/budget's
// outcomeStatuses, built from these, less the one status no ending run writes)
// are each held to it, so a reader of a run record and the run that wrote it
// cannot drift apart. Nothing in this tree writes a word outside it, and the
// two places a record crosses its boundary refuse one rather than let it be
// read as a status later: a strict reader validates against the schema, and the
// database's rules refuse the outcome.
var Statuses = []Status{StatusRunning, StatusSucceeded, StatusFailed, StatusUnreviewed, StatusInfraError, StatusCancelled, StatusHalted, StatusPaused}

// Terminal reports whether a run carrying this status has ended. Running is the
// one status that has not, which is what the budget database's outcome
// vocabulary needs: a run writes its outcome as it ends, so `running` is a
// status no outcome carries — and one the rules refuse there, where a run that
// ended with its outcome refused would show as a fault that never happened.
func (s Status) Terminal() bool { return s != StatusRunning }

// HaltReason says which limit halted a run.
type HaltReason string

const (
	HaltKillSwitch         HaltReason = "kill_switch"
	HaltRunCap             HaltReason = "run_cap"
	HaltRepoDailyCap       HaltReason = "repo_daily_cap"
	HaltGlobalDailyCap     HaltReason = "global_daily_cap"
	HaltNoCap              HaltReason = "no_cap"
	HaltTokenCap           HaltReason = "token_cap"
	HaltBudgetUnavailable  HaltReason = "budget_unavailable"
	HaltBudgetTokenExpired HaltReason = "budget_token_expired"
	// HaltNoCredential is a credentials-cascade run that ran out of job: the
	// service answered a typed "exhausted until T" (C1.10) and T is not
	// inside what is left of the job's own timeout, so the run can wait for
	// no credential before it must be over (C1.17). The wait-or-switch
	// decision itself is the service's; this reason only says the reset it
	// named fits in no job like this one.
	HaltNoCredential HaltReason = "no_credential"
	// HaltCredsRulesDenied is a cascade run whose write was refused by the
	// deployed rules: the `credential` or `waiting_until` child of its own
	// registry entry, or a by-tier counter (C1.3). It is the known gap of a
	// rules downgrade — an older Fugaro running `fugaro update --firebase-project`
	// redeployed a document without the cascade's children — so the message
	// names the redeploy and the write is never retried (C1.17): silently
	// dropping it would hide the run's credential from the dashboard, and
	// retrying it forever would fill the log instead of the operator's queue.
	HaltCredsRulesDenied HaltReason = "creds_rules_denied"

	// The governance stops (docs/task-governance T6.1, D329, G7) are the
	// reasons a tripwire stops a run: every one of them is a halt with a
	// checkpoint report on the record and a draft pull request, never a
	// silent kill, and each is a value the runner sets from its own state —
	// never task text — so the report, the digest and the pull request can
	// render it.
	//
	// HaltStageBudget is a stage that passed its own budget: its dollars,
	// its calls, its tokens, or the stage's own timeout (T7.2, T7.6).
	HaltStageBudget HaltReason = "stage_budget"
	// HaltReviewRatio is review that spent more calls than the ratio allows
	// for the implementation it read — max(review_floor_calls, N × the
	// implement stage's calls) (T7.2).
	HaltReviewRatio HaltReason = "review_ratio"
	// HaltFanout is a stage that used more distinct sub-agents than the
	// maximum (T7.2).
	HaltFanout HaltReason = "fanout"
	// HaltReviewScope is a review handed a range covering files the run's
	// own commits never changed, so the reviewer would have read another
	// branch's work (T7.3, D332).
	HaltReviewScope HaltReason = "review_scope"
	// HaltExpectedExceeded is a run that passed the cost its tier expected
	// of it (T8.2, D330).
	HaltExpectedExceeded HaltReason = "expected_exceeded"
	// HaltOwnerDecision is a run whose review stopped on findings that only
	// the repository's owner can settle (OD1): a licence or legal clearance, a
	// product or policy choice, an owner-run step. It is not a governance
	// tripwire and carries no checkpoint — no limit was passed and no stage
	// overran — so it is outside GovernanceHaltReasons; what it says is that
	// the run is over until a person answers, and no further fix round can
	// change that.
	HaltOwnerDecision HaltReason = "owner_decision"
)

// GovernanceHaltReasons is every reason a governance tripwire stops a run
// with (T6.1, D329): the values a checkpoint's trigger can be, and the set
// result.schema.json's checkpoint.trigger enum and the digest's halt reasons
// are pinned to. A reason outside it is a budget or a credential halt, which
// carries no checkpoint and no report.
func GovernanceHaltReasons() []HaltReason {
	return []HaltReason{HaltStageBudget, HaltReviewRatio, HaltFanout, HaltReviewScope, HaltExpectedExceeded}
}

// Halt is why and when a run was halted.
type Halt struct {
	Reason HaltReason `json:"reason"`
	Scope  string     `json:"scope"` // run | repo | global
	At     time.Time  `json:"at"`
	Detail string     `json:"detail,omitempty"`
	// WorkspaceRefusal, when set, says the workspace's own credentials
	// service refused this run, and which of the workspace's refusals it was:
	// its stop switch, its cap, or a settle that failed — the values of
	// internal/gateway's WorkspaceRefusals, which result.schema.json's enum
	// is held to (docs/workspaces/spec.md §5, §9; D2022's O19,
	// docs/stateless-orchestrator/implementation-plan.md).
	//
	// It is the marker the run's record did not have (U12, resolved NO on
	// 2026-11-13) and the reason a launcher needs it: a workspace's refusal
	// reaches a member's run as the same budget_unavailable/run halt a
	// member's own credentials-service outage writes, so a daemon reading
	// records alone cannot tell them apart, and counts the refusal as one of an
	// item's ordinary attempts. It
	// says who refused and never why the run stopped — Reason, Scope and
	// Detail keep exactly what they said before this field existed, so a run
	// refused by a workspace stops where it always stopped and only its
	// record says by whom.
	//
	// It is written from the marker the workspace's service put on the
	// refusal it answered (internal/gateway's WorkspaceRefusalHeader, read by
	// the gateway that halts the run) and never inferred from a reason, a
	// scope or a detail: a member's own credentials service writes those the
	// same way, and a field a run can claim for itself is a field a daemon
	// would pause a queue on for nothing. Absent — never an empty string —
	// for every run no workspace refused, which is every run on an
	// installation with no workspace and every record written before this
	// field existed, so an old reader sees the record it always saw.
	WorkspaceRefusal string `json:"workspace_refusal,omitempty"`
	// ServiceReason is the credentials service's own sentence when it refused
	// a request (request_refused): for the person reading the halt, never the
	// agent. Absent for every other halt.
	ServiceReason string `json:"service_reason,omitempty"`
}

// Outcome is the state of the run's pull request.
type Outcome string

const (
	OutcomeReady Outcome = "ready"
	OutcomeDraft Outcome = "draft"
	OutcomeNone  Outcome = "none"
	// OutcomeReviewed is a mode: review run (design generic-tool §3.6,
	// G12): it reviewed one or more existing pull requests and commented
	// on each; it never pushes and never opens or edits a pull request of
	// its own.
	OutcomeReviewed Outcome = "reviewed"
	// OutcomeReleasePending is a bump try that found no release yet: it wrote
	// nothing to the pull request, so its state stands (docs/prerelease-wait).
	OutcomeReleasePending Outcome = "release_pending"
)

// PRRef identifies the run's pull request.
type PRRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	// Desc is retired: a digest of the title and description, in the records
	// of older runners. Nothing writes or reads it.
	Desc string `json:"desc,omitempty"`
	// TitleDigest is a digest of the title the runner last wrote, so finalize
	// replaces the title only while no person has changed it. Empty for a
	// follow-up's PR, for one the runner opened at finalize and for one a
	// person opened, so an execution that restarts knows its own draft.
	TitleDigest string `json:"title_digest,omitempty"`
	// StatusAt is when the runner last wrote the status section into the
	// description. A running record whose StatusAt is long past is the
	// stale draft of a run that died; diagnose and ls say so.
	StatusAt *time.Time `json:"status_at,omitempty"`
}

// ReviewSummary is one review round's verdict.
type ReviewSummary struct {
	Round int `json:"round"`
	// Tier is TierFirst for a first-line review (by the coder's model,
	// never deciding readiness), TierSenior for the reviewer's, and
	// TierAdversarial for level 3's, which runs after the senior's; empty
	// is a senior review in a run that had no first line.
	Tier     string `json:"tier,omitempty"`
	Verdict  string `json:"verdict"`
	Findings int    `json:"findings"`
	// Head is the commit the review read. It stays with the verdict
	// because the levels can approve different heads: after an adversarial
	// rejection the cheap loop runs and the senior level is not reviewed
	// again, so the senior verdict may name an earlier head than the one
	// shipped (docs/review-levels-ab-jobmax D727). Empty when the round
	// recorded none, which is every review written before this field
	// existed.
	Head string `json:"head,omitempty"`
	// Model is the model this round's reviewer ran on: the stage's pinned
	// model (StageTiming.Model, config.Agent.ModelFor), which is the review
	// level's own when a layer named it one. It is what a reader needs to
	// tell which model reviewed the head beside it, as the record states it:
	// the bytes of an unsigned file, so a hint for a person and never an input
	// to a decision (the coordinator decides on the signed review artifact,
	// docs/c39-review-identity). Empty in a round that recorded none, which is
	// every review written before this field existed.
	Model string `json:"model,omitempty"`
	// Effort is the reasoning effort this round's reviewer ran at, and it is
	// the value that reached the stage rather than the one a layer asked for:
	// a level with no effort of its own and a stage on a provider route (which
	// runs with thinking off, G5/D725) both leave it empty, so an empty field
	// is the same statement the stage's own environment makes. Empty in every
	// review written before this field existed.
	Effort string `json:"effort,omitempty"`
	// Bounce is which cheap loop this review followed, under review:
	// {bounce: first_line}: 0 for a review before any senior rejection, 1
	// for the cheap loop after the first one, and so on. Always 0 on a
	// senior (tier "" or "senior") review.
	Bounce int `json:"bounce,omitempty"`
	// Against is what this round was checked against: the task the pull
	// request was written for, or the spec a launcher wrote (spec §2, R8).
	// It is the same record the independent review job's artifact carries
	// (Against, review.json's against), so a reader that wants to know
	// whether a verdict judged the change against a brief reads one object
	// in both — and, as there, it is a CLAIM and never evidence (R16).
	//
	// Every round carries one: a round with no brief to check against
	// records source none with the reason, so a code-only review says so in
	// its own record rather than leaving a reader to guess. Absent on a
	// round written before the field existed, which is every record an
	// older release wrote; the field is additive, so such a record stays
	// valid and version stays 1.
	Against *Against `json:"against,omitempty"`
}

// Review tiers (ReviewSummary.Tier).
const (
	TierFirst       = "first"
	TierSenior      = "senior"
	TierAdversarial = "adversarial"
	// TierIndependent is the independent review job's own tier
	// (docs/cloud-senior-review, O4): the review the coordinator launched as
	// its own run on a named account, whose verdict is a signed artifact
	// rather than an in-run pair. It is DISPLAY-ONLY — it tells a reader
	// which reviewer wrote the entry and carries no authority: the signed
	// artifact is the only authority on that run's outcome, and the entry's
	// Verdict stays one of the record's own two words.
	TierIndependent = "independent"
)

// MaxReviewScopeFiles bounds each path list a review-scope comparison
// stores. The sets come from git, both are read over a range that can be a
// whole integration branch's divergence (the cost the narrowing exists to
// avoid), and the record is a small object every listing reads, so the
// lists are capped — by count, by path, and by bytes between them — and
// Truncated says so (result.schema.json's maxItems).
const MaxReviewScopeFiles = 200

// MaxReviewScopePath bounds one stored path in runes, like MaxToleratedTitle
// bounds a finding's title. A path is at most PATH_MAX bytes on the
// filesystems a repository is checked out on, so this only keeps one from
// filling the record.
const MaxReviewScopePath = 512

// MaxReviewScopeBytes caps the stored paths' total length, the two sets
// together, like MaxChangedPathBytes: a plan that renames a directory puts a
// megabyte of paths in a set, and the block's three lists at the count cap
// hold 600 paths of up to MaxReviewScopePath runes — 300 KiB of ASCII path,
// and over MaxRecordBytes once those runes average more than three bytes
// each — in a record every listing reads.
const MaxReviewScopeBytes = 16 << 10

// The review-scope reasons (ReviewScope.WhyNot), each a short value the
// runner sets and never anything a task wrote, so the digest can render it
// (generic-tool plan T5.2, D332). WhyNot is "" exactly when Applicable is
// true.
const (
	// ReviewScopeFollowUp: a follow-up reviews the pull request's own range,
	// which holds whoever else contributed to it.
	ReviewScopeFollowUp = "follow-up"
	// ReviewScopeReviewRun: a review run has no implement stage, so it has
	// no implement set to compare the range with.
	ReviewScopeReviewRun = "review-run"
	// ReviewScopeDigestRun: a report run's first step is the digest step
	// (internal/runner/digest.go, task-governance T3.2), which the runner
	// executes itself in place of implement: the run has no implement set to
	// compare the range with either. Its own value, not ReviewScopeReviewRun's:
	// a reader has to be able to tell a report run from a review run by the
	// field that says why the comparison does not apply.
	ReviewScopeDigestRun = "digest-run"
	// ReviewScopeAutofix: the check step's commands.fix committed and the run
	// skipped implement (gate.go, the Fixed gate): the run's own work is the
	// fix's, not implement's.
	ReviewScopeAutofix = "autofix"
	// ReviewScopeGitTooOld: a git older than 2.44 cannot say which commits
	// are the run's own without fetching origin's branches, so the wide range
	// is kept and nothing is read for the comparison.
	ReviewScopeGitTooOld = "git-too-old"
	// ReviewScopeNoOwnCommits: the run made no commit of its own, so there is
	// no implement set to compare the range with.
	ReviewScopeNoOwnCommits = "no-own-commits"
	// ReviewScopeOwnCommitsUnreadable: the run's own commits, or the parent
	// of the first one, could not be read.
	ReviewScopeOwnCommitsUnreadable = "own-commits-unreadable"
	// ReviewScopeNoNarrowerRange: the recorded range holds no more commits
	// than the run's own, so it was kept as it was — a run on its base, or one
	// whose branch merged the base in. The comparison is recorded, and it is
	// never a mismatch: the wide range was kept on purpose.
	ReviewScopeNoNarrowerRange = "no-narrower-range"
	// ReviewScopeRangeMoved: the commit the run's own commits start after no
	// longer leads to HEAD, so the review range is not the run's own commits.
	ReviewScopeRangeMoved = "range-moved"
	// ReviewScopeReadFailed: one of the comparison's own git reads failed, so
	// there are no two sets to compare.
	ReviewScopeReadFailed = "read-failed"
)

// ReviewScope is the comparison between the paths implement changed and the
// paths the review range covers (generic-tool plan T5.2, F2, D332): the
// record of what the reviewer was handed beyond the run's own work, taken
// right after implement and before the review prompt is built. It is report
// only — nothing halts on it here; the stop is T7.3's — and it is the input
// of the digest's review-scope flag (T1.4).
//
// Every path is repository-relative, as git listed it, and both sets are
// read over the same diff form the review input is built from, so Outside is
// exactly the review range's paths that the run's own commits did not
// change. Applicable is true only where the review range IS the run's own
// commits — narrowed to them, or equal to them by construction — which is
// where the comparison is a statement about the narrowing; elsewhere the
// range is wider on purpose and Outside is a fact, never a mismatch.
//
// Applicable says the two sets were read from one revision, so Outside is
// empty by construction whenever it is true: every non-empty Outside is
// recorded with a WhyNot (TestReviewScopeEqualRecordsNothingOutside,
// TestReviewScopeRecordsOutsideFiles). That is the shape a later stop has to
// know about (T7.3, D332); this record states the fact and leaves the
// reading of it to the consumer.
//
// Absent — never an empty block — for a run that died before the comparison,
// and in records from before this field existed: the field is additive, so
// an old reader sees the record it always saw and the schema's version stays
// 1.
type ReviewScope struct {
	// Applicable is whether the review range is the run's own commits, and so
	// whether Outside is a mismatch rather than a fact about a range kept
	// wider on purpose. True exactly when WhyNot is "".
	Applicable bool `json:"applicable"`
	// WhyNot is why the comparison does not apply, one of the values above,
	// and "" when Applicable. A reader renders this and never the task.
	WhyNot string `json:"why_not,omitempty"`
	// ImplementFiles are the paths the run's own commits changed, at most
	// MaxReviewScopeFiles of them. Absent — never empty — when there is no
	// implement set to compare with, which WhyNot then says.
	ImplementFiles []string `json:"implement_files,omitempty"`
	// ReviewFiles are the paths the review range covers, the same way.
	ReviewFiles []string `json:"review_files,omitempty"`
	// Outside is the paths in ReviewFiles that are not in ImplementFiles: what
	// the reviewer was handed that implement never wrote. Absent when there
	// are none, which is the answer the comparison is meant to give — an
	// empty list and no list would read as the same fact here, and the
	// digest's flag is a non-empty Outside. It is taken over the two stored
	// lists, so a truncated ImplementFiles can name a path here that the run
	// did change (Truncated says the lists are not the whole ones).
	Outside []string `json:"outside,omitempty"`
	// Truncated is set when one of the lists was capped at
	// MaxReviewScopeFiles, or at MaxReviewScopeBytes of path between them, or
	// one of its paths at MaxReviewScopePath: the stored sets are then not the
	// whole ones.
	Truncated bool `json:"truncated,omitempty"`
}

// NewReviewScope bounds the two sets and returns the block to store:
// Outside is ReviewFiles less ImplementFiles, in git's own (sorted) order,
// every path clipped to MaxReviewScopePath runes and every list capped at
// MaxReviewScopeFiles, or at MaxReviewScopeBytes of path between the two,
// with Truncated saying whether anything was cut. Nil and empty sets are both
// "no set", so a caller that read none stores no list rather than an empty
// one.
//
// applicable must agree with whyNot — true exactly when whyNot is "" — and
// the runner sets both from one reading of git.
func NewReviewScope(applicable bool, whyNot string, implementFiles, reviewFiles []string) *ReviewScope {
	sc := &ReviewScope{Applicable: applicable, WhyNot: whyNot}
	budget := MaxReviewScopeBytes
	var cut bool
	if sc.ImplementFiles, cut = boundReviewScopeFiles(implementFiles, &budget); cut {
		sc.Truncated = true
	}
	if sc.ReviewFiles, cut = boundReviewScopeFiles(reviewFiles, &budget); cut {
		sc.Truncated = true
	}
	if len(sc.ReviewFiles) == 0 {
		return sc
	}
	// The difference is taken over the bounded lists, so a path Outside names
	// is never one the stored ImplementFiles already holds.
	implemented := make(map[string]bool, len(sc.ImplementFiles))
	for _, p := range sc.ImplementFiles {
		implemented[p] = true
	}
	outside := make([]string, 0, len(sc.ReviewFiles))
	for _, p := range sc.ReviewFiles {
		if !implemented[p] {
			outside = append(outside, p)
		}
	}
	if len(outside) > 0 {
		sc.Outside = outside
	}
	return sc
}

// boundReviewScopeFiles is NewReviewScope's cap and clip: paths in git's
// order, at most MaxReviewScopeFiles of them, each at most
// MaxReviewScopePath runes and the lot within budget bytes, which the two
// lists share so the block never grows past MaxReviewScopeBytes whatever the
// sets hold. It also says whether any of the three cut anything. An empty
// path is not a path, and a set that comes to nothing is nil rather than
// empty, so a caller stores no list at all.
func boundReviewScopeFiles(paths []string, budget *int) ([]string, bool) {
	if len(paths) == 0 {
		return nil, false
	}
	out := make([]string, 0, min(len(paths), MaxReviewScopeFiles))
	trimmed := false
	for _, p := range paths {
		if p == "" {
			continue
		}
		if len(out) >= MaxReviewScopeFiles {
			return out, true
		}
		if clipped := clipRunes(p, MaxReviewScopePath); clipped != p {
			p, trimmed = clipped, true
		}
		if *budget < len(p) {
			return out, true
		}
		*budget -= len(p)
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, trimmed
	}
	return out, trimmed
}

// MaxCheckpointText bounds one free-text field of a checkpoint report, in
// runes, like MaxToleratedTitle bounds a finding's title: three of its four
// free-text fields are a model's own answer and the record is a small object
// every listing reads.
const MaxCheckpointText = 500

// Checkpoint is the report a governance halt leaves (T6.1, D329, G7): why
// the run stopped, and what a person deciding whether to continue it needs to
// know. Only a governance stop writes one — a run stopped by a cap, a kill
// switch or a failure carries none — and it is the record half of the draft
// pull request's checkpoint line.
//
// Trigger is one of the governance halt reasons, and WhyOver and EstimateUSD
// the runner reads from the record: the runner's own words for the stop, and
// the model spend the record had reached, which is the figure a continuation
// starts from and the only money figure the record carries before a tier's
// expectation exists (T8.1). Done, Next and HardInstructions are the stopping
// agent's answer to the checkpoint prompt (prompts.go, wired in T7.3): empty
// in every checkpoint written before that stage exists, and after it in every
// governance stop that gets no checkpoint call — a stage timeout, or any
// governance stop of an oauth run (T7.2). A stop that is not a governance one
// writes no block at all, which is why a run the per-run cap halted carries
// none.
//
// Absent — never an empty block — for a run that did not take a governance
// halt, and in records from before this field existed: the field is additive,
// so an old reader sees the record it always saw and the schema's version
// stays 1.
type Checkpoint struct {
	Trigger string `json:"trigger"`
	// Done is what the work had finished when the run stopped.
	Done string `json:"done,omitempty"`
	// WhyOver is why the run is over, in the runner's own words.
	WhyOver string `json:"why_over,omitempty"`
	// Next is what the work would do next to finish the task.
	Next string `json:"next,omitempty"`
	// EstimateUSD is the money the work had cost when it stopped, as the
	// record's cost_usd holds it, notional dollars included: an oauth run's
	// checkpoint carries a figure too, and a reader that needs the billed
	// part splits it the way it splits the record's own.
	EstimateUSD float64 `json:"estimate_usd,omitempty"`
	// HardInstructions is what the work found hard to satisfy or
	// contradictory in its instructions, if anything.
	HardInstructions string `json:"hard_instructions,omitempty"`
}

// NewCheckpoint bounds a checkpoint report's text and returns it to store:
// every text field is clipped to MaxCheckpointText runes. The trigger is the
// runner's own reason and is not checked against the governance set here —
// the runner writes it from those constants — and the number is the record's
// own.
func NewCheckpoint(cp Checkpoint) *Checkpoint {
	cp.Done = clipRunes(cp.Done, MaxCheckpointText)
	cp.WhyOver = clipRunes(cp.WhyOver, MaxCheckpointText)
	cp.Next = clipRunes(cp.Next, MaxCheckpointText)
	cp.HardInstructions = clipRunes(cp.HardInstructions, MaxCheckpointText)
	return &cp
}

// MaxTolerated bounds the tolerated findings a record stores. A round's
// findings are a model's output and the record is a small object every
// listing reads, so the list is capped and Total says how many there really
// were (result.schema.json's maxItems).
const MaxTolerated = 100

// MaxToleratedTitle bounds a stored finding's title in runes. It is the
// reviewer's own sentence for the finding, and the whole summary stays in the
// transcript: what the record keeps is a line a reader can scan.
const MaxToleratedTitle = 200

// ToleratedFindings is the findings a run's resolved mode let through
// (docs/rigor-modes/implementation-plan.md T3.4, D9, F19): one entry per
// finding the mode tolerated, in the reviewer's own order, so a reader — and
// the backlog surface — can see what was let through once the job and the
// pull request are gone.
//
// The findings themselves and not only the count ReviewSummary carries,
// because a backlog of what a mode decided not to fix needs the findings
// (F19). It is bounded data: every entry is enums, three small integers and
// one clipped line, and the list is capped at MaxTolerated with Total saying
// how many the mode really tolerated, so a truncated list is never presented
// as the whole one.
type ToleratedFindings struct {
	// Findings is one entry per tolerated finding, in the reviewer's order.
	// Never empty: a run that tolerated nothing carries no block at all,
	// which is a different fact from a block that lists none.
	Findings []ToleratedFinding `json:"findings"`
	// Total is how many findings the mode tolerated. Never less than
	// len(Findings).
	Total int `json:"total"`
}

// ToleratedFinding is one finding a mode let through: the score the mode's
// table read (D1, D2), the mode that tolerated it, the word a person reads
// for the score, and the reviewer's own words for the finding, clipped.
//
// The score is stored flat rather than as a nested object, like the record's
// other tuples, and all four parts are kept: the axes are what a reader
// re-reads a threshold against, and the class is what the spec's severity
// override turned on.
type ToleratedFinding struct {
	// Title is the reviewer's own summary of the finding, clipped to
	// MaxToleratedTitle runes. An entry without one is not stored.
	Title string `json:"title"`
	// Label is the word for the score (rigor.Label): blocker, high, medium,
	// low or nit. It is derived from the score and never an input to a
	// decision (D2), so NewTolerated fills it from the axes beside it and no
	// caller can store a word that disagrees with them.
	Label rigor.Label `json:"label"`
	// Mode is the mode that tolerated the finding: the run's resolved mode,
	// which is one value (D9, D22).
	Mode rigor.Rigor `json:"mode"`
	// Likelihood, Impact, FixCost and Class are the score the mode's table
	// read, as the reviewer wrote it (D3).
	Likelihood int         `json:"likelihood"`
	Impact     int         `json:"impact"`
	FixCost    int         `json:"fix_cost"`
	Class      rigor.Class `json:"class"`
}

// NewTolerated bounds the findings a run records as tolerated and returns the
// block to store, or nil when it holds none — a run that tolerated nothing
// carries no block at all, rather than an empty one.
//
// The label is taken from the score here and never from the caller, and an
// entry whose mode, score or title cannot be read is dropped: the table reads
// the axes and the class (D2), and a record that carried a word of its own
// would be a second opinion about them.
func NewTolerated(findings []ToleratedFinding) *ToleratedFindings {
	if len(findings) == 0 {
		return nil
	}
	tf := &ToleratedFindings{Findings: []ToleratedFinding{}, Total: len(findings)}
	for _, f := range findings {
		s := rigor.Score{Likelihood: f.Likelihood, Impact: f.Impact, FixCost: f.FixCost, Class: f.Class}
		if f.Title == "" || !rigor.Known(f.Mode) || !s.Scored() {
			continue
		}
		if len(tf.Findings) >= MaxTolerated {
			break
		}
		f.Title, f.Label = clipRunes(f.Title, MaxToleratedTitle), s.Label()
		tf.Findings = append(tf.Findings, f)
	}
	if len(tf.Findings) == 0 {
		return nil
	}
	return tf
}

// The two halves of the stop rule, as the record's accepted block and the
// runner's own reason spell them (the owner's ruling of 2026-11-08): the mode's
// review rounds are spent, or the configured share of the run's time budget has
// elapsed. They are the record's vocabulary rather than the runner's because a
// reader outside this binary draws them — result.schema.json closes the enum on
// these two — and the reason the runner writes and the value it stores are then
// one spelling (runner.FindingsPolicy.AtStop).
const (
	// StopRoundsSpent is the stop the mode's own rounds reached: the loops ran
	// every round the plan and the mode allow and no round shipped.
	StopRoundsSpent = "rounds spent"
	// StopTimeThreshold is the stop the clock reached: the run crossed the
	// share of its time budget before another round, so no further round was
	// bought whatever the plan had left (runner.Budget.PastStop).
	StopTimeThreshold = "time threshold"
)

// AcceptedFindings is the findings a run accepted at its stop: what the mode
// let through because no review round was left to spend on it (the owner's
// ruling of 2026-11-08 — at the stop a Startup or POC run merges as-is and
// follows up the rest). It is a block of its own beside Tolerated and never a
// replacement for it: Tolerated is what the mode would not fix, and this is the
// same account with the two facts a reader needs to tell a run that merged at
// its time threshold from one whose review let the finding go — which round
// left them and which half of the stop rule ended the run.
//
// The entries are ToleratedFinding's, so the pull request's body, the report
// and the filing path read an accepted finding exactly as they read a tolerated
// one, and Mode, Round and At are the same facts the runner's reason states.
type AcceptedFindings struct {
	// Findings is one entry per accepted finding, in the reviewer's order.
	// Never empty: a run that accepted nothing carries no block at all.
	Findings []ToleratedFinding `json:"findings"`
	// Total is how many findings the stop accepted. Never less than
	// len(Findings).
	Total int `json:"total"`
	// Mode is the mode the run resolved, which is the mode whose stop row
	// accepted them (one value, D9, D22).
	Mode rigor.Rigor `json:"mode"`
	// Round is the review round whose findings were accepted: the deciding
	// level's last round, which is the round readiness read.
	Round int `json:"round"`
	// At is the half of the stop rule that ended the run's rounds:
	// StopRoundsSpent or StopTimeThreshold.
	At string `json:"at"`
}

// NewAccepted bounds the findings a run records as accepted at its stop and
// returns the block to store, or nil when it holds none — for the reason
// NewTolerated returns nil: a run that accepted nothing carries no block rather
// than an empty one.
//
// The check is the same one NewTolerated makes, entry by entry, and the two
// facts beside the entries are read here as well: a round is at least 1 and the
// half is one of the two the schema closes on, so a caller cannot store a
// block whose reason a reader cannot place.
func NewAccepted(mode rigor.Rigor, round int, at string, findings []ToleratedFinding) *AcceptedFindings {
	if round < 1 || (at != StopRoundsSpent && at != StopTimeThreshold) {
		return nil
	}
	tf := NewTolerated(findings)
	if tf == nil {
		return nil
	}
	return &AcceptedFindings{Findings: tf.Findings, Total: tf.Total, Mode: mode, Round: round, At: at}
}

// MaxTriageRounds bounds the triage rounds a record stores. Unlike
// MaxTriageEntries it is not a cut any run reaches: a triage round follows a
// review verdict (T-TR7a), a recipe's steps are a fixed tuple of at most four
// with at most three review-bearing ones (schemas/recipe.schema.json's steps,
// items: false), and each of those is held at recipe.MaxReviewRounds — so a run
// triages at most 30 rounds and this cap is above every plan there is. It is
// the record's ceiling for the reason MaxTolerated is: the record is a small
// object every listing reads.
const MaxTriageRounds = 32

// MaxTriageEntries bounds one triage round's verdicts. It is the record's own
// ceiling on a round's list, for the reason MaxTolerated and MaxOwnerDecisions
// are ceilings: the record is a small object every listing reads, and the list
// is a model's output. It is NOT a bound on a review round's findings — nothing
// bounds those (internal/runner/verdict.go caps no finding list and
// internal/triage.Prompt presents every one) — so a round that read more is
// recorded as its first MaxTriageEntries with Total saying how many it read,
// exactly as the tolerated, accepted and owner-decision lists say when they are
// cut. A truncated list is never presented as the whole one (F19's rule for
// those three).
const MaxTriageEntries = 100

// MaxTriageLine bounds a verdict's reason and a group key in runes, like
// MaxToleratedTitle bounds a finding's title: the reason is the judge's own
// one-line why and the group key is a word a reader routes on, and both are
// printed in a table cell and carried into a follow-up task's brief.
const MaxTriageLine = 200

// TriageVerdict is the word a triage round placed on one finding
// (docs/post-review-triage, D1840): the two words internal/triage's own
// vocabulary holds, restated here because the record is read outside this
// binary (result.schema.json closes the enum on these two).
type TriageVerdict string

const (
	// VerdictBlock is the finding fixed in this patch before the merge: it is
	// handed to the fixer and it holds the pull request as a draft.
	VerdictBlock TriageVerdict = "block"
	// VerdictDefer is the finding filed as a follow-up task and merged
	// without. Only the findings that took effect reach Record.Deferred
	// (T-TR7b, T-TR8): a verdict the floor or the mode's table overrode is
	// recorded here and changes nothing.
	VerdictDefer TriageVerdict = "defer"
)

// TriageSource says where a verdict or a deferral came from, so a reader can
// tell a judge's call from the table's fallback (D1846) and from the cap's
// (D1858). It is the record's own vocabulary and not internal/triage's: it
// holds internal/triage's three spellings and adds the cap's, whose deferral is
// not a verdict any judge answers and which no triage.Source names. The three
// shared spellings are the same words on purpose — the record restates them
// rather than importing them, because the two sets differ — and
// TestTriageSourcesCoverTheStagesVocabulary holds the two to each other.
type TriageSource string

const (
	// TriageSourceAgent is a judge's own verdict.
	TriageSourceAgent TriageSource = "agent"
	// TriageSourceTable is the mode's threshold table's call, which the run
	// makes without a judge: a finding the table tolerates (T-TR7b), or one
	// the table blocks where the judge would have deferred (D1840).
	TriageSourceTable TriageSource = "table"
	// TriageSourceFailSafe is the fallback a failed or unreadable triage call
	// leaves: every finding the table blocks blocks (D1846).
	TriageSourceFailSafe TriageSource = "fail_safe"
	// TriageSourceCap is the cap's own deferral (D1858): a run that spent its
	// triage budget defers the findings it could not judge, and this is the
	// source that says the deferral is the cap's rather than anyone's call.
	TriageSourceCap TriageSource = "cap"
	// TriageSourcePerson is a finding about the task's scope on a file only a
	// person's commits changed (docs/persons-commits, R7). No judge placed it, no
	// triage round carries it, and no follow-up is filed for it.
	TriageSourcePerson TriageSource = "person"
)

// The causes a triage round records that are not a service's own words
// (TriageRound.Cause). They are the record's vocabulary and not
// internal/triage's or internal/runner's, because every reader of the record
// has to be able to tell a call that never got through from a judge whose
// answer was unusable without guessing at a service's phrasing: the first is
// what an auth or upstream failure looks like once the service's text is
// clipped to its first line, and this triple is what the run itself knows.
const (
	// TriageCauseUnreadable is a round whose call answered something shaped
	// like a verdict that internal/triage's reader refused: a word outside the
	// two, a key that is not a finding's, a reason wrapped onto a second line,
	// or a finding the round does not have. The judge ran; the answer was
	// unusable, and the fail-safe blocked every finding the table blocks.
	TriageCauseUnreadable = "unreadable verdict"
	// TriageCauseNoAnswer is a round whose call left no words at all to quote:
	// no text, and no error the stage could read — a stream that ended before
	// its first token. It is the cause of last resort, so a failed round says
	// something rather than carrying an empty line beside Failed.
	TriageCauseNoAnswer = "the call answered nothing"
	// TriageCauseNoAccount is the one cause a *skipped* round carries rather
	// than a failed one (TriageRound.Skipped): the triage stage resolved to no
	// Claude account and the model it would run is one only Anthropic serves
	// that no provider route claims, so the run's api-key gateway would refuse
	// the call for the key it does not hold. The call is not made — in that
	// shape it used to be a stage failure that ended the run, with no round
	// recorded at all — and the fail-safe stands in for it exactly as it does
	// for a failure: every finding the mode's table blocks blocks (D1846).
	//
	// It names the fix a reader can act on and not the diagnosis alone: a
	// stage's account reaches it through the published policy's
	// claude_account_stages key or its default_claude_account, and the triage
	// key is held out of the published node until the release after the one
	// that added the stage (config.AccountStageHeldBack), so the operator's
	// two steps are the ones written here.
	TriageCauseNoAccount = "no account for triage: the published policy names none (set default_claude_account, then run fugaro update)"
)

// TriageFailureClause is one failed triage round as one clause of the sentence
// its readers write: which review round's judge bought no verdict, and what
// became of the call that should have been one.
//
// It is here, beside the two causes that are the record's own vocabulary and
// not internal/runner's or internal/cli's, because two readers say it — the
// pull request's status section (internal/runner's triageStatusLine) and
// `fugaro diagnose` (internal/cli's triageFlag) — and one cause read two ways is
// the drift this exists to prevent. What it says is what the record knows and
// no more: TriageCauseUnreadable is a judge that ran and whose answer the
// reader refused, so the clause says the answer could not be read;
// TriageCauseNoAnswer is no words at all, which "did not answer" says on its
// own; anything else is the call's own words — an auth failure, an upstream
// error, a stream cut before the answer — quoted after the colon. A failed
// round carrying no cause at all — a record written before the field existed,
// and the shape a hand-edited one has — is read with those two: the record says
// the round bought no verdict and does not say which way, and "did not answer"
// is the one claim the pair has in common.
//
// The round is named by its number and the level it belongs to, because the
// number alone does not say which level's round it is: each level numbers its
// own from 1 (D1847), so a run that reviewed at two levels and failed a round
// at each would otherwise say "round 1" twice with nothing — in one line, and
// in the stage table under it, which carries no level either — to say that one
// is level 1's and the other level 2's. That pair is a description of the round
// and not a key: a bounce runs the cheap loop again from its round 1 (D727), so
// one run can fail "round 1 of level 1" twice, and the line then carries two
// clauses that read alike. What tells those two apart is the round's own
// ordinal, which the record keeps on the round and on the row that says the
// same call failed (TriageRound.Ordinal, StageTiming.Ordinal) — a reader with
// the record reads the rounds one by one, which `fugaro diagnose` prints. A
// level outside the vocabulary (a hand-edited record) falls back to
// the bare number, which is the most the record says.
//
// The cause reaches a markdown table cell in the runner and a terminal line in
// the CLI, so a caller that has to escape or clip it does so before calling:
// the clause is the record's own words and nothing else.
func TriageFailureClause(level policy.Level, round int, cause string) string {
	where := triageRoundWhere(level, round)
	switch cause {
	case TriageCauseUnreadable:
		return fmt.Sprintf("the judge's answer for %s could not be read", where)
	case TriageCauseNoAnswer, "":
		return fmt.Sprintf("the judge did not answer for %s", where)
	}
	return fmt.Sprintf("the judge did not answer for %s: %s", where, cause)
}

// TriageSkipClause is TriageFailureClause's other half: one round the run did
// not ask at all (TriageRound.Skipped) as one clause of the same sentence, for
// the same two readers and for the same reason — one fact read two ways is the
// drift this pair exists to prevent.
//
// It is a second function and not a word in the first, because the two rounds
// are two facts a reader acts on differently: a failed round is a call that
// went out and bought no verdict, which an installation has to repair, and a
// skipped one is a call this run knew it could not serve and never made. A
// reader who saw "the judge did not answer" over a round no call was made for
// would go looking for an answer that does not exist.
//
// The round is named exactly as the failure clause names it, level and all,
// for the reason stated there. The cause is the record's own words after the
// colon — for the one cause a skip carries (TriageCauseNoAccount) that is the
// sentence naming the two steps that give the stage its account — and a skip
// carrying none (a hand-edited record) says only that triage did not run,
// which is the most such a record says.
func TriageSkipClause(level policy.Level, round int, cause string) string {
	where := triageRoundWhere(level, round)
	if cause == "" {
		return "triage did not run for " + where
	}
	return fmt.Sprintf("triage did not run for %s: %s", where, cause)
}

// triageRoundWhere names one triage round for either clause above: its number
// and the level it belongs to, since the number alone does not say which
// level's round it is (each level numbers its own from 1, D1847), and the bare
// number is what a level outside the vocabulary — a hand-edited record — falls
// back to.
func triageRoundWhere(level policy.Level, round int) string {
	if policy.KnownLevel(level) {
		return fmt.Sprintf("round %d of level %s", round, strings.TrimPrefix(string(level), "l"))
	}
	return fmt.Sprintf("round %d", round)
}

// TriageRecord is what a run's triage decided (docs/post-review-triage, D1850):
// one entry per round the stage ran, in the order it ran them, so a reader can
// see how each finding was placed, by which model, and what a failed call left
// behind. It is a block of its own and never a replacement for `tolerated`:
// that one is the mode's table's account of what it let through, and this one
// is the post-review step's, and a run carries both.
//
// The block is the run's log, so a round is kept whatever it decided — a round
// whose call failed is kept with Failed set (D1846's triage_failed), which is
// the fact a reader needs and a block that dropped it would hide.
type TriageRecord struct {
	// Rounds is one entry per triage round the run ran. Never empty: a run
	// that triaged nothing carries no block at all.
	Rounds []TriageRound `json:"rounds"`
}

// TriageRound is one triage round: which round of the run it judged, the mode
// and review level in force at it, the account and model that answered, and
// one verdict per finding the round read, with Total saying how many it read
// where the list was cut.
type TriageRound struct {
	// Ordinal is which of the run's triage rounds this is, from 1, counted by
	// the run over every level and bounce: it is the round's own name for a
	// reader pairing it with a stage row (StageTiming.Ordinal), and the only
	// one that is unique, because Round and Level repeat — two levels both
	// number a round 1 (D1847), and a bounce numbers a level's rounds from 1
	// again (D727). Absent in records written before the field existed, so a
	// reader must not read it as the run's first round.
	Ordinal int `json:"ordinal,omitempty"`
	// Round is the review round this triage followed, at least 1. It says which
	// review round it judged and not which triage round it is: Ordinal is that.
	Round int `json:"round"`
	// Mode is the mode reached at this round (F14): the mode's persona is what
	// the judge was asked from, and it is not necessarily the run's starting
	// mode.
	Mode rigor.Rigor `json:"mode"`
	// Level is the review level in force at the round (internal/policy's
	// vocabulary, D1847).
	Level policy.Level `json:"level"`
	// Account and Model are the account that served the call and the model
	// that answered it, empty when the round bought no call — a round the
	// table settled alone.
	Account string `json:"account,omitempty"`
	Model   string `json:"model,omitempty"`
	// Failed marks a round whose call failed or whose answer could not be
	// read: the fallback blocks every finding the table blocks (D1846), and
	// the flag is what makes that visible rather than a round that looks like
	// any other.
	Failed bool `json:"failed,omitempty"`
	// Skipped marks a round no call was made for at all: the triage stage
	// resolved to no Claude account and the model it would run is one only
	// Anthropic serves that no provider route claims, so the run's api-key
	// gateway would refuse the call for the key it does not hold
	// (TriageCauseNoAccount). It is not Failed — nothing failed, the run chose
	// not to ask — and it is not an answered round either, which is why it is
	// a flag of its own: a reader telling "the judge ran and its answer was
	// unusable" from "the judge was never asked" reads the two off different
	// members, and the fail-safe stands in for both (D1846).
	//
	// It is additive, so a record written before it existed reads false here,
	// and that is the reading such a record always had: its round either
	// answered or failed, or — in the shape the skip exists for — the run
	// ended at the judge's own stage refusal before any round was written.
	Skipped bool `json:"skipped,omitempty"`
	// Cause is why a round failed or was skipped, one line, and empty for a
	// round that neither. It is the call's own first line where the call
	// answered nothing a verdict could be read from — an auth or upstream
	// failure, a stream cut before the answer — and TriageCauseUnreadable
	// where it answered something shaped like a verdict that the reader
	// refused, and TriageCauseNoAccount for a skipped round, which is the one
	// cause no call of the run ever wrote. Clipped to MaxTriageLine and
	// dropped for a round that neither failed nor was skipped (NewTriage), and
	// redacted with both passes where it is written (internal/runner): a
	// service's auth error quotes the credential it refused, and this line
	// reaches the pull request's body.
	Cause string `json:"cause,omitempty"`
	// Entries is one verdict per finding of the round. It may be empty — a
	// round whose call failed before it placed anything still says so through
	// Failed — and is never null, so a reader can range over it.
	Entries []TriageEntry `json:"entries"`
	// Total is how many findings the round read, so a list the cap cut still
	// says how many verdicts the round wrote (MaxTriageEntries). Never less
	// than len(Entries), and set by NewTriage from the entries it was given
	// rather than by a caller: a round that reported fewer than it holds would
	// be the same silent truncation the cap would otherwise be.
	Total int `json:"total"`
}

// TriageEntry is one finding's placement in a round: which finding, the word,
// the judge's one-line why, the group that ties related deferrals into one
// follow-up task, and where the placement came from.
type TriageEntry struct {
	// Index is the finding's position in the round's list, as the brief
	// numbered it (D1850).
	Index int `json:"index"`
	// Key identifies the finding across rounds: it is the same opaque key the
	// follow-up task carries (T-TR4), so a reader can follow a finding from
	// its verdict to the deferral that took effect.
	Key string `json:"key"`
	// Verdict is the word: block or defer.
	Verdict TriageVerdict `json:"verdict"`
	// Reason is the judge's one-line why, clipped to MaxTriageLine runes.
	Reason string `json:"reason"`
	// Group is the key that puts a deferral in the same follow-up task as
	// other deferrals, empty for a finding that is its own task.
	Group string `json:"group,omitempty"`
	// Source is where the placement came from.
	Source TriageSource `json:"source"`
}

// NewTriage bounds the triage rounds a run records and returns the block to
// store, or nil when it holds none — a run that triaged nothing carries no
// block at all, rather than an empty one.
//
// The rounds are capped at MaxTriageRounds and one round's entries at
// MaxTriageEntries — each round's Total is set here, from the entries the
// caller gave it, so a round the cap cut says how many verdicts it wrote
// instead of looking like one that read only the first hundred — the reason,
// the group key and a failed or skipped round's cause are clipped to
// MaxTriageLine, the cause of a round that neither failed nor was skipped is
// dropped, and a round or an entry a reader
// cannot place is dropped: a round with no number, a mode or a level outside
// its vocabulary, and an entry at a negative index, with no key, no reason, a
// word outside the two or a source outside the four — an index below 0 names no
// position in any round, which is the same refusal internal/triage's own reader
// makes of a verdict. A round whose every entry was dropped is still kept when
// it failed or was skipped, because that is the fact the round carries.
func NewTriage(rounds []TriageRound) *TriageRecord {
	if len(rounds) == 0 {
		return nil
	}
	tr := &TriageRecord{Rounds: []TriageRound{}}
	for _, r := range rounds {
		if r.Round < 1 || !rigor.Known(r.Mode) || !policy.KnownLevel(r.Level) {
			continue
		}
		if len(tr.Rounds) >= MaxTriageRounds {
			break
		}
		r.Total = len(r.Entries)
		entries := []TriageEntry{}
		for _, e := range r.Entries {
			if len(entries) >= MaxTriageEntries {
				break
			}
			if e.Index < 0 || e.Key == "" || e.Reason == "" || !knownVerdict(e.Verdict) || !knownSource(e.Source) {
				continue
			}
			e.Reason, e.Group = clipRunes(e.Reason, MaxTriageLine), clipRunes(e.Group, MaxTriageLine)
			entries = append(entries, e)
		}
		r.Entries = entries
		// The cause belongs to a round that failed or was skipped and to no
		// other: a round that answered a verdict did neither, and a record
		// whose cause outlived its flags would read as a failure beside flags
		// that say otherwise.
		if !r.Failed && !r.Skipped {
			r.Cause = ""
		}
		r.Cause = clipRunes(r.Cause, MaxTriageLine)
		tr.Rounds = append(tr.Rounds, r)
	}
	if len(tr.Rounds) == 0 {
		return nil
	}
	return tr
}

// MaxDeferred bounds the deferred findings a record stores, for the reason
// MaxTolerated bounds the tolerated ones.
const MaxDeferred = 100

// DeferredFindings is the findings whose deferral took effect (D1850): the
// ones the mode's table tolerates, the ones T-TR7b's enforcement left, and the
// ones the cap deferred (D1858). It is what the report and the pull request
// list and what `fugaro followups` files, so it carries exactly what a
// follow-up task needs — the key that ties it to its verdict, the reviewer's
// summary, the one-line why and the group.
//
// A verdict the floor or the mode's table overrode is never here: TriageRecord
// is the log of what was decided and this block is what took effect, and the
// shadow stage of T-TR7a writes the first and never the second.
type DeferredFindings struct {
	// Findings is one entry per deferral that took effect, in the reviewer's
	// order. Never empty: a run that deferred nothing carries no block at all.
	Findings []DeferredFinding `json:"findings"`
	// Total is how many findings the run deferred. Never less than
	// len(Findings).
	Total int `json:"total"`
	// PersonTotal is how many of Total have the source TriageSourcePerson, the
	// ones the cap dropped included.
	PersonTotal int `json:"person_total,omitempty"`
}

// DeferredFinding is one finding whose deferral took effect: the key it is
// known by, the reviewer's own words for it, the one-line why, the group that
// ties it to other deferrals in one task, and the source that made the
// deferral stick.
type DeferredFinding struct {
	// Key is the finding's opaque key, the same one the verdict names and the
	// one the follow-up task carries (T-TR4).
	Key string `json:"key"`
	// Summary is the reviewer's own summary of the finding, clipped to
	// MaxToleratedTitle runes: the one piece of the finding's text the record
	// carries, and the line the follow-up task and the report show.
	Summary string `json:"summary"`
	// Reason is the one-line why the deferral took effect, clipped to
	// MaxTriageLine runes.
	Reason string `json:"reason"`
	// Group is the key that puts this deferral in the same follow-up task as
	// the others that carry it, empty for a finding that is its own task.
	Group string `json:"group,omitempty"`
	// Source is where the deferral came from: the judge's word, the table's
	// tolerance, the cap's, or a person's commit (TriageSourcePerson).
	Source TriageSource `json:"source"`
}

// NewDeferred bounds the deferrals a run records and returns the block to
// store, or nil when it holds none, for the reason NewTolerated returns nil.
//
// The list is capped at MaxDeferred with Total saying how many the run really
// deferred, the summary is clipped to MaxToleratedTitle and the reason and the
// group to MaxTriageLine, and an entry a follow-up cannot be built from is
// dropped: one with no key, no summary, no reason, or a source outside the
// four and TriageSourcePerson.
func NewDeferred(findings []DeferredFinding) *DeferredFindings {
	if len(findings) == 0 {
		return nil
	}
	df := &DeferredFindings{Findings: []DeferredFinding{}, Total: len(findings)}
	for _, f := range findings {
		if f.Source == TriageSourcePerson {
			df.PersonTotal++
		}
		if f.Key == "" || f.Summary == "" || f.Reason == "" || !knownSource(f.Source) && f.Source != TriageSourcePerson {
			continue
		}
		if len(df.Findings) >= MaxDeferred {
			continue
		}
		f.Summary = clipRunes(f.Summary, MaxToleratedTitle)
		f.Reason, f.Group = clipRunes(f.Reason, MaxTriageLine), clipRunes(f.Group, MaxTriageLine)
		df.Findings = append(df.Findings, f)
	}
	if len(df.Findings) == 0 {
		return nil
	}
	return df
}

// Split parts the deferrals a follow-up is filed for from the ones about a
// person's commit, which no command files. Each is nil when there are none, and
// lists nothing where the cap dropped all it counts.
func (d *DeferredFindings) Split() (followUps, person *DeferredFindings) {
	if d == nil {
		return nil, nil
	}
	var filed, own []DeferredFinding
	for _, f := range d.Findings {
		if f.Source == TriageSourcePerson {
			own = append(own, f)
		} else {
			filed = append(filed, f)
		}
	}
	owned := max(d.PersonTotal, len(own)) // an older record has no PersonTotal
	if owned == 0 {
		return d, nil
	}
	if left := max(d.Total-owned, len(filed)); left > 0 {
		followUps = &DeferredFindings{Findings: filed, Total: left}
	}
	return followUps, &DeferredFindings{Findings: own, Total: owned}
}

// knownVerdict and knownSource are the two vocabularies' membership tests, the
// way rigor.Known and policy.KnownLevel are for theirs: a value outside them is
// a placement no reader can act on, so NewTriage and NewDeferred drop it rather
// than store a word the schema's own enum refuses.
func knownVerdict(v TriageVerdict) bool { return v == VerdictBlock || v == VerdictDefer }

func knownSource(s TriageSource) bool {
	switch s {
	case TriageSourceAgent, TriageSourceTable, TriageSourceFailSafe, TriageSourceCap:
		return true
	}
	return false
}

// MergeJudgeVerdict is the word a merge judge answered, one of the two the
// spec names (docs/outer-loop-escalation spec, "Merge judge"): the pull request
// may merge with the leftovers filed as follow-ups, or it is blocked.
type MergeJudgeVerdict string

const (
	// MergeJudgeMergeWithFollowUps is the judge's yes: the change may merge and
	// what it leaves open is filed. It is advisory and never a merge of its own
	// — the deterministic gate decides (D2031, D2047).
	MergeJudgeMergeWithFollowUps MergeJudgeVerdict = "merge_with_follow_ups"
	// MergeJudgeBlocked is the judge's no, and the only word that does
	// anything: it stops the ladder's merge for this head.
	MergeJudgeBlocked MergeJudgeVerdict = "blocked"
	// MergeJudgeAskPerson leaves the merge to a person: a rule says to ask,
	// none fits, or the judge is in doubt (D5464).
	MergeJudgeAskPerson MergeJudgeVerdict = "ask_person"
)

// MergeJudgeImportance is how a leftover finding the judge named is filed: one
// of the two words of D2040. It is a fact a reader sorts by and never an
// approval (D2040, G6): an important follow-up is prioritised above new work,
// and nothing but the owner's own decision lets a pull request merge.
type MergeJudgeImportance string

const (
	// MergeJudgeImportant is a follow-up that has to be done, ahead of new work.
	MergeJudgeImportant MergeJudgeImportance = "important"
	// MergeJudgeMinor is one that goes into the ordinary queue.
	MergeJudgeMinor MergeJudgeImportance = "minor"
)

// MaxMergeJudgeFollowUps bounds the follow-ups a verdict may name, for the
// reason MaxTolerated bounds the tolerated findings: the list is a model's
// output and the block is a small object every listing reads.
const MaxMergeJudgeFollowUps = 32

// MaxMergeJudgeBlocker bounds the fundamental issue a blocked verdict names, in
// runes. The text becomes rung 4's scope (the split is scoped to it), so it is
// one paragraph and not a report: a longer answer is clipped rather than
// refused, because the merge is blocked either way.
const MaxMergeJudgeBlocker = 500

// MaxMergeJudgeRule bounds the rule kept beside a verdict, in runes: a
// fugaro.yaml rule's own limit.
const MaxMergeJudgeRule = 300

// MergeJudge is the merge judge's answer, as the judge run recorded it (E6,
// D2031, D2044): the verdict, the short reason beside it, the fundamental issue
// a blocked verdict names, and the follow-ups a merge leaves behind, each with
// the importance D2040 gives it.
//
// It is the record's own block and not a file beside it because the reader is
// the ladder's launcher, and the ladder reads records: a verdict written
// anywhere else would be a second thing to find and to prove. Absent — never an
// empty block — for every run that judged nothing, which is every run of a
// recipe that holds no judge step and every record written before this field
// existed, so an old reader sees the record it always saw and the format's
// version stays 1.
type MergeJudge struct {
	Verdict MergeJudgeVerdict `json:"verdict"`
	// Reason is the judge's one-line why, clipped to MaxTriageLine runes.
	Reason string `json:"reason"`
	// Blocker is the fundamental issue a blocked verdict names, clipped to
	// MaxMergeJudgeBlocker runes, and the scope rung 4 splits to. Absent on a
	// merge, which blocks nothing.
	Blocker string `json:"blocker,omitempty"`
	// Rule is the text of the project's rule the verdict relied on. Empty on a
	// block, and on an ask_person no rule fitted.
	Rule string `json:"rule,omitempty"`
	// FollowUps are the leftovers a merge leaves behind, one per finding the
	// judge classified. Never null, so a reader can range over it.
	FollowUps []MergeJudgeFollowUp `json:"follow_ups"`
	// Model is the model the judge ran on, from the stage's own resolution.
	// Absent when the run could not name one, as a stage timing's model is.
	Model string `json:"model,omitempty"`
	// Unreadable is set when the judge answered nothing this build could read.
	// The verdict beside it is blocked — D2044's rule that an answer nobody can
	// read is a veto, and the record says which of the two it was: a judge that
	// said blocked, or a judge that said nothing usable.
	Unreadable bool `json:"unreadable,omitempty"`
}

// MergeJudgeFollowUp is one leftover finding a merge leaves behind: the key it
// is known by, so a follow-up task can be filed from it (`fugaro followups`,
// T-TR4), and D2040's word for how urgent it is.
type MergeJudgeFollowUp struct {
	// Key is the finding's opaque key, the same one the verdict that raised it
	// and the record's own deferral carry (DeferredFinding.Key, D1850).
	Key string `json:"key"`
	// Importance is D2040's word: important or minor.
	Importance MergeJudgeImportance `json:"importance"`
}

// NewMergeJudge bounds the block a judge run records and returns what to store,
// or nil when there is nothing to store — a run that judged nothing carries no
// block at all, rather than an empty one.
//
// A verdict outside the two words is refused here as it is refused by the
// reader that produced it (knownMergeJudgeVerdict): a third word is a block no
// reader can act on and, read as a merge, one that would put a word the judge
// never said into the record. Everything else a reader cannot use is dropped
// rather than stored — a follow-up with no key or a word outside the two, over
// the cap — and the text is clipped, so a block this function answers is always
// one the schema and the readers accept.
func NewMergeJudge(v MergeJudge) *MergeJudge {
	if !knownMergeJudgeVerdict(v.Verdict) {
		return nil
	}
	v.Reason = clipRunes(v.Reason, MaxTriageLine)
	v.Blocker = clipRunes(v.Blocker, MaxMergeJudgeBlocker)
	v.Rule = clipRunes(v.Rule, MaxMergeJudgeRule)
	if v.Verdict == MergeJudgeBlocked && v.Blocker == "" && !v.Unreadable {
		// A blocked verdict names the fundamental issue, and that issue is
		// rung 4's scope (D2031, spec §"Merge judge"): a block with nothing to
		// name is a block rung 4 cannot act on, and the reader that produced
		// this block refuses such an answer as unreadable — so the fact is
		// recorded rather than left looking like a judgment it never made.
		v.Unreadable = true
	}
	followUps := []MergeJudgeFollowUp{}
	for _, f := range v.FollowUps {
		if len(followUps) >= MaxMergeJudgeFollowUps {
			break
		}
		if !ValidFindingKey(f.Key) || !knownMergeJudgeImportance(f.Importance) {
			continue
		}
		followUps = append(followUps, f)
	}
	v.FollowUps = followUps
	return &v
}

// knownMergeJudgeVerdict reports whether v is one of the three words, as
// knownVerdict is for triage's.
func knownMergeJudgeVerdict(v MergeJudgeVerdict) bool {
	return v == MergeJudgeMergeWithFollowUps || v == MergeJudgeBlocked || v == MergeJudgeAskPerson
}

// knownMergeJudgeImportance reports whether i is one of D2040's two words.
func knownMergeJudgeImportance(i MergeJudgeImportance) bool {
	return i == MergeJudgeImportant || i == MergeJudgeMinor
}

// ValidFindingKey reports whether key is a finding key this tree writes: the
// lowercase hex digest internal/runner's findingKey builds, which is what the
// schema's own pattern states (16 to 64 characters). A key outside it names no
// finding, so a follow-up built from it would be a task about nothing.
//
// It is exported because the judge's reader states the same rule as the
// document it answers (runner.DecodeMergeJudgeVerdict): a key that is not one
// this tree writes is a malformed member of the answer and refused there, while
// a key that is well formed and names no finding of the brief is dropped later
// — that second rule needs the brief and so belongs to the caller. One
// definition serves both sides, which is why this is the tree's only predicate
// for the shape of a key.
func ValidFindingKey(key string) bool {
	if len(key) < 16 || len(key) > 64 {
		return false
	}
	for _, c := range key {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// MaxOwnerDecisions bounds the pending owner decisions a record stores, for
// the reason MaxTolerated bounds the tolerated findings: the list is a model's
// output and the record is a small object every listing reads.
const MaxOwnerDecisions = 100

// MaxOwnerDecisionText bounds one decision's sentence in runes, like
// MaxToleratedTitle bounds a finding's title.
const MaxOwnerDecisionText = 200

// OwnerDecisions is the findings a run's review left that only the
// repository's owner can settle (OD1): one entry per finding a reviewer
// marked needs_owner, in the reviewer's own order, so the pull request's
// status block, `fugaro runs ls` and `fugaro diagnose` can all say the same
// thing about what the run is waiting for, and a launcher can refuse a blind
// follow-up of the pull request.
//
// The findings themselves and not only a count, because a reader has to know
// what to decide — a count alone sends them to the transcript. It is bounded
// data: every entry is one path and one clipped line, and the list is capped
// at MaxOwnerDecisions with Total saying how many the review really left, so a
// truncated list is never presented as the whole one.
type OwnerDecisions struct {
	// Decisions is one entry per pending decision, in the reviewer's order.
	// Never empty: a run with nothing pending carries no block at all, which
	// is a different fact from a block that lists none.
	Decisions []OwnerDecision `json:"decisions"`
	// Total is how many decisions the review left. Never less than
	// len(Decisions).
	Total int `json:"total"`
}

// OwnerDecision is one finding only the owner can settle: the file the
// reviewer named, and its own sentence for the finding, clipped.
type OwnerDecision struct {
	// File is the path the reviewer read, "" when it named none: a decision
	// about a licence or a product choice may name no file at all, and an
	// entry without one is still a decision to make.
	File string `json:"file,omitempty"`
	// Summary is the reviewer's own sentence for the finding, clipped to
	// MaxOwnerDecisionText runes. An entry without one is not stored: a
	// decision with no sentence is one nobody can answer.
	Summary string `json:"summary"`
}

// NewOwnerDecisions bounds the pending decisions a run records and returns the
// block to store, or nil when there are none — a run with nothing pending
// carries no block at all, rather than an empty one.
func NewOwnerDecisions(ds []OwnerDecision) *OwnerDecisions {
	if len(ds) == 0 {
		return nil
	}
	od := &OwnerDecisions{Decisions: []OwnerDecision{}, Total: len(ds)}
	for _, d := range ds {
		if d.Summary == "" {
			continue
		}
		if len(od.Decisions) >= MaxOwnerDecisions {
			break
		}
		d.Summary, d.File = clipRunes(d.Summary, MaxOwnerDecisionText), clipRunes(d.File, MaxOwnerDecisionText)
		od.Decisions = append(od.Decisions, d)
	}
	if len(od.Decisions) == 0 {
		return nil
	}
	return od
}

// Bounded is od as a reader may show it. The record is an object the job's
// service account can write, so what is read back is not trusted to be the
// bounded, honest block NewOwnerDecisions wrote: it is bounded again (empty
// sentences dropped, the same caps), Total is never less than the decisions it
// read, and nil stays nil — a record with no block is "nothing is pending",
// never a block of nothing. A block whose every sentence is unreadable reads
// as none at all: the run's halt reason still says it is waiting.
func (od *OwnerDecisions) Bounded() *OwnerDecisions {
	if od == nil {
		return nil
	}
	out := NewOwnerDecisions(od.Decisions)
	if out == nil {
		return nil
	}
	out.Total = max(out.Total, od.Total, len(out.Decisions))
	return out
}

// MaxOwnerRulings bounds the rulings a record carries — the one the run worked
// from (Record.OwnerRuled) and the ones before it (Record.OwnerRuledEarlier) —
// for the reason MaxOwnerDecisions bounds one block: the list grows one entry
// per ruling the owner gives, and the record is a small object every listing
// reads.
const MaxOwnerRulings = 8

// OwnerRuling is one ruling the owner gave with the decisions it answered
// (OD1): the pair Record.OwnerRuled and Record.OwnerRuledDecisions hold for
// the ruling the run worked from, and one entry of Record.OwnerRuledEarlier
// for the rulings before it.
type OwnerRuling struct {
	// Ruling is the owner's ruling as it was given, the text the run that
	// answered the decisions below was launched with.
	Ruling string `json:"ruling"`
	// Decisions is the block that ruling answered: the decisions the run
	// before that one left waiting. Absent when it answered none a reader may
	// show, which is what a ruling with no decisions beside it is.
	Decisions *OwnerDecisions `json:"decisions,omitempty"`
}

// BoundedRulings is rs as a record may store it and as a reader may show it:
// one rule for both, because the chain is written from the previous record's
// own chain and read back out of a record the job's service account can write.
// An entry is dropped whole when it is not a pair a brief may quote — no
// ruling text, a text no brief may hold (task.ValidateOwnerRuled, and an empty
// one: it is valid there and still quotes nothing), or no decisions left once
// OwnerDecisions.Bounded has read them, which is what a block whose every
// sentence is unreadable comes to. A ruling and the decisions it answered are
// dropped together everywhere else for the reason they are kept together: a
// ruling no brief may quote is no ruling, and decisions no ruling settles are a
// list no reviewer may be told to be silent about. At most MaxOwnerRulings
// entries are kept, newest first, so what the cap costs is the answer to the
// oldest question — one the reviewers have not raised for many rulings.
func BoundedRulings(rs []OwnerRuling) []OwnerRuling {
	if len(rs) == 0 {
		return nil
	}
	out := make([]OwnerRuling, 0, min(len(rs), MaxOwnerRulings))
	for _, r := range rs {
		if len(out) >= MaxOwnerRulings {
			break
		}
		if r.Ruling == "" {
			continue
		}
		if err := task.ValidateOwnerRuled(r.Ruling); err != nil {
			continue
		}
		if d := r.Decisions.Bounded(); d != nil {
			out = append(out, OwnerRuling{Ruling: r.Ruling, Decisions: d})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// StageSkills is a stage's listed skills. One in neither Loaded nor Missing
// was not seen to load: a session that never said which skills it has calls
// none missing.
type StageSkills struct {
	Listed []string `json:"listed"`
	// Loaded counts a load by an earlier stage of the same session.
	Loaded  []string `json:"loaded,omitempty"`
	Missing []string `json:"missing,omitempty"`
}

// StageTiming records how long one stage took, and what its model calls
// cost (generic-tool plan Task 24). ModelUSD is the gateway's StageReport
// figure for the stage when the run went through the gateway, and the
// result event's total_cost_usd otherwise (an oauth run); Model is the
// model the stage was pinned to (config.Agent.ModelFor). Both are absent
// in records from before 0.8.0, and in a local run that had no gateway and
// reported no cost.
type StageTiming struct {
	Name      string    `json:"name"`
	StartedAt time.Time `json:"started_at"`
	DurationS float64   `json:"duration_s"`
	// Calls is how many model calls the stage made, and Agents how many
	// sub-agent tool calls its own stream carried. Calls is the gateway's
	// stage report, absent without a gateway (an oauth run has no call
	// count); Agents is the relay's count of the sub-agent tool calls the
	// stream named, for every credential, gateway or not. The gateway's count
	// of distinct agent IDs is a different figure and is never recorded: it
	// rests on the agent ID a client claims, which nothing verifies. Both are
	// pointers because a stage nobody counted has the field absent, and that
	// is not the same fact as a stage counted at zero.
	Calls  *int `json:"calls,omitempty"`
	Agents *int `json:"agents,omitempty"`
	// Repeats is the most times one identical shell command ran in this
	// stage, counted by the relay from the stage's own stream for every auth
	// mode (task-governance T1.4). It is a count and never the command, a
	// hash of it or any argument: a command can carry a token or a path, and
	// this record is read by every launcher and by the digest's report. It is
	// a pointer for the same reason Calls and Agents are: a stage nobody
	// counted has the field absent, which is not the same fact as a stage
	// counted at zero, and a record written before the field existed carries
	// none.
	Repeats *int `json:"repeats,omitempty"`
	// Skills is what became of the skills the stage's craft lists; nil when
	// it lists none.
	Skills *StageSkills `json:"skills,omitempty"`
	// ModelUSD is what this stage's calls cost, in USD, whatever model they
	// were on: under the gateway, every call the stage's report carried,
	// the background model's (haiku, say) included. The stages sum to
	// Cost.ModelUSD to the micro-dollar, except for gateway spend that
	// settled after its stage's wait ran out: that is in Cost.ModelUSD and
	// in Cost.ModelBy["unattributed"], in no stage. So, exactly:
	// sum(stages[].model_usd) + Cost.ModelBy["unattributed"] ==
	// Cost.ModelUSD.
	ModelUSD float64 `json:"model_usd,omitempty"`
	// Model is the model the stage was pinned to: the stage role's
	// models.<role>, else agent.model. "" when the config pinned none
	// (Claude Code's own default). It is what the config asked for, not
	// what the upstream served, and a stage may also have called the
	// background model: Model does not account for ModelUSD on its own.
	Model string `json:"model,omitempty"`
	// ModelNotionalUSD is the part of this stage's ModelUSD that was
	// notional: what the calls a subscription paid for would have cost at
	// list rates (D140, P12) -- Claude Code's own figure when the stage ran
	// on oauth, and, in a cascade run, the tier-A calls' share of what the
	// gateway settled. The stage's own split is the only place it exists:
	// one stage of a cascade run can hold both, so Cost.ModelNotionalUSD
	// says how much of the run's figure was notional and this says where.
	ModelNotionalUSD float64 `json:"model_notional_usd,omitempty"`
	// Credential names the credential that served this stage when it was not
	// the run's own: CredentialOAuth for a stage a stage-scoped Claude OAuth
	// account served, which is the one stage of a mixed run whose calls went
	// straight to Anthropic instead of through the gateway
	// (docs/mixed-credentials/spec.md §5, §11). It is what makes this
	// stage's ModelUSD readable: the figure is Claude Code's own, not the
	// gateway's ledger, which is why the stage has no Calls either, and why
	// ModelNotionalUSD equals ModelUSD for it. Empty for every stage the
	// run's own credential served -- which is every stage of every run but a
	// mixed one's two -- so a reader must not read the empty value as "no
	// credential".
	Credential string `json:"credential,omitempty"`
	// Ordinal is which of the run's triage rounds this attempt served, from 1,
	// counted by the run over every level and bounce: the triage judge's row
	// carries it, the same value the round's own record keeps
	// (TriageRound.Ordinal), and it is the only key that names one round -- one
	// run records several rounds that agree on both the level and the review
	// round, because a bounce runs the cheap loop again from its round 1 (D727).
	// The report pairs a row with its round's failure on this and not by
	// counting the rows back from the end: a stage's retried attempt records a
	// row of its own, and position then marks one round's row with another's
	// (D1846). A reader must pair on the value and not on a round's place in
	// TriageRecord.Rounds, which NewTriage can shift by dropping a round it
	// cannot read and by cutting the block at its bound.
	//
	// Absent for every stage that is not tied to a round and in records written
	// before the field existed, so a reader must not read it as the run's first
	// triage round.
	Ordinal int `json:"ordinal,omitempty"`
	// Round is the review round this attempt served, for a stage the run runs
	// once per round: the triage judge's row carries the round it judged, the
	// same number the round's own record keeps (TriageRound.Round). It says
	// which review round a row belongs to and not which triage round it is --
	// the number is the level's own, so two levels of one run both have a round
	// 1 (D1847), and a bounce numbers a level's rounds from 1 again (D727).
	// Ordinal is what the pairing is keyed on. Absent for every stage that is
	// not tied to a round and in records written before the field existed, so a
	// reader must not read it as round 0.
	Round int `json:"round,omitempty"`
	// Level is the review level the round above belongs to, for the stage above
	// and only for it: the row carries the level whose round it judged, the same
	// value the round's own record keeps (TriageRound.Level). Like Round it says
	// which review round the row is and not which triage round, which is
	// Ordinal's. Empty for every stage that is not tied to a round, which is the
	// same set Round is absent for, and in records written before the field
	// existed: an empty value is not level 1.
	Level policy.Level `json:"level,omitempty"`
	// ServedBy names the credential this stage's model calls ran on, the run's
	// own included -- which is the case Credential's stated meaning excludes,
	// and the reason this is a field of its own rather than a second value
	// there (F18, D1415): CredentialAPIKey for a stage a metered API key
	// served, CredentialOAuth for a stage a Claude subscription credential
	// did. It names the class of credential and never which key: a stage of an
	// api-key run whose model a provider route carries was served by the
	// provider's key, and Cost.RouteBy and the gateway's serving_model are
	// what tell a run's two keys apart (F3). Absent where the stage ran on
	// neither class -- a vertex run's service account, a cascade run's calls,
	// which the service's ladder answers one at a time, and a review class
	// run's -- and in records written before the field existed, so an absent
	// value is not the statement that a stage had no credential.
	ServedBy string `json:"served_by,omitempty"`
	// Source is the credential source that served this stage, as the
	// credentials service's own answer named it (C1, CS8): the kind of source
	// and the name of the one that kind names -- a pool's or a provider's
	// name, empty for the two kinds that are a single credential of the
	// project. It is a name and never a value: no key, no token and no
	// account is in it, and a reader must not read it as one.
	//
	// It is the source of the last call of the stage the service answered,
	// and nil for every stage no such call was made from -- every stage of
	// every run whose calls do not go through the service, which is what an
	// absent member means here and not "a source nobody named". Fallback
	// beside it is the stage's other half: this member says which source
	// served, and that one says whether the stage ever fell off the chain's
	// first source.
	Source *routing.SourceName `json:"source,omitempty"`
	// Fallback is true when any call of this stage was served by a source
	// that is not the chain's first (C1, CS8): the stage fell back at least
	// once, whatever source served last. It is the flag folded over the
	// stage's calls, so a stage that fell back and then came back to the
	// chain's first source is still a fallback stage, and Cost.FallbackUSD
	// is the money those calls spent.
	//
	// Absent means false: the stage made no fallback call, and so does a
	// stage the service never answered a call of, and every record written
	// before the member existed.
	Fallback bool `json:"fallback,omitempty"`
	// PeakMemoryBytes is the kernel's high-water mark of the job's memory as
	// read when the stage and its verifies ended. The mark never falls, so it
	// is the job's peak so far: the stage that raised it is the first to show
	// the new figure. Absent when it could not be read.
	PeakMemoryBytes *int64 `json:"peak_memory_bytes,omitempty"`
}

// CredentialOAuth is the word for a Claude OAuth credential in this record:
// StageTiming.Credential for a stage the run's stage-scoped Claude OAuth
// account served (docs/mixed-credentials/spec.md §5), and
// StageTiming.ServedBy for any stage one served -- the account's token or the
// run's own.
const CredentialOAuth = "oauth"

// CredentialAPIKey is StageTiming.ServedBy for a stage a metered API key
// served: the run's own Anthropic key, or the key of a provider route this
// stage's model went to. It is never a value of StageTiming.Credential, whose
// case is the credential that is not the run's own.
const CredentialAPIKey = "api-key"

// CredentialForAuth is the credential a run's own model path serves its stages
// on, as StageTiming.ServedBy names it. A repository has no auth setting (RA14,
// D3767): the routing table and the credentials service choose the credential
// per call, so no single class is the run's own and the answer is "". A stage a
// stage-scoped Claude OAuth account served is named by StageTiming.Credential
// instead, which is the credential that is not the run's own.
func CredentialForAuth() string { return "" }

// Switch is one entry of a run's switch log (D140, C1.16): the run's cascade
// moved its calls from one credential to another, and the credentials
// service said why. From, To and Reason are the service's own record
// (credsvc.Switch, C1.15) as the gateway read it off the answer; everything
// here is a name or a word of that contract, never a credential value.
type Switch struct {
	// From is the credential the call was on, empty when the call started on
	// the credential that answered it (the service's own meaning for an
	// empty from), which is why it is not required.
	From string `json:"from,omitempty"`
	// To is the credential that answered.
	To string `json:"to"`
	// Reason is why the cascade moved, one of the service's closed set of
	// reason words (credsvc.ValidReason), never free text.
	Reason string `json:"reason"`
	// CacheMissUSD is the estimated cost of re-reading what the previous
	// call had cached, priced at the answering tier's input rate less its
	// cache-read rate (F24, C1.16). It is an estimate for a reader and it
	// is charged to nothing: the ledger settles the calls themselves.
	CacheMissUSD float64 `json:"cache_miss_usd,omitempty"`
	// CacheMissUnmeasured is true when the answering tier's cache behaviour
	// is not measured (a Claude model on tier C's OpenRouter route, F24,
	// Checks 46 and 50). Then the miss is unknown rather than free, and
	// CacheMissUSD is 0 because there is no figure -- not because it is one.
	CacheMissUnmeasured bool `json:"cache_miss_unmeasured,omitempty"`
}

// PublicationStatus is how one publication of a run ended.
type PublicationStatus string

const (
	PublicationPublished PublicationStatus = "published"
	// PublicationReused: the chain had already published this version for
	// this commit, so nothing was built (D4874).
	PublicationReused PublicationStatus = "reused"
	PublicationFailed PublicationStatus = "failed"
)

// Publication is one published name of a run. A failed one may carry no
// version, commit or time.
type Publication struct {
	Name        string            `json:"name"`
	Version     string            `json:"version,omitempty"`
	Commit      string            `json:"commit,omitempty"`
	PublishedAt *time.Time        `json:"published_at,omitempty"`
	Status      PublicationStatus `json:"status"`
	// Reason is a runner sentence, redacted, never the build's output.
	Reason string `json:"reason,omitempty"`
}

// FindPublication is r's publication of that name. A name recorded twice is
// refused, since the two could disagree.
func (r *Record) FindPublication(name string) (Publication, bool, error) {
	var found Publication
	n := 0
	for _, p := range r.Publications {
		if p.Name == name {
			found, n = p, n+1
		}
	}
	if n > 1 {
		return Publication{}, false, fmt.Errorf("the record of run %s names the publication %q twice", r.RunID, name)
	}
	return found, n == 1, nil
}

// PublicationEnvName is the variable that carries an upstream publication's
// version into a downstream run.
func PublicationEnvName(name string) string {
	return "FUGARO_PUBLICATION_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_VERSION"
}

// WaitsOn is an upstream pull request a run built on: what it used, not the
// upstream's state now, which a reader asks the host (docs/prerelease-wait).
type WaitsOn struct {
	Repo        string `json:"repo"`
	PR          int    `json:"pr"`
	Publication string `json:"publication"`
	Version     string `json:"version"`
	Run         string `json:"run"`
}

// Bump is a publication input whose prerelease pin a run replaced.
type Bump struct {
	Name string `json:"name"`
	From string `json:"from"`
	// To is empty when By is BumpByAgent: Fugaro reads no build file.
	To string `json:"to,omitempty"`
	By string `json:"by"`
}

// Who found the released version (Bump.By).
const (
	BumpByReleased = "released" // the upstream's released commands
	BumpByAgent    = "agent"
)

// Record is result.json, the run record (design §4.6).
type Record struct {
	Version  int    `json:"version"`
	RunID    string `json:"run_id"`
	Repo     string `json:"repo"`
	Workflow string `json:"workflow,omitempty"`
	// OAuthAccount is the named Claude account the credentials service
	// served this run last ("" meaning the repository's default account,
	// docs/named-oauth-tokens/spec.md); informational only, never read by
	// anything that makes a security decision. Absent in records from
	// before this field existed.
	OAuthAccount string `json:"oauth_account,omitempty"`
	// StageAccounts is the account that served each stage of this run, keyed
	// by the stage name the record's own stage list and result.json's stage
	// enum use: the per-stage answer OAuthAccount cannot give, because that
	// field is one scalar the run writes last (D876, spec §11.5 of
	// docs/accounts-add). The property arrives ahead of the writer that fills
	// it — the runner's stage-start resolution: the account a
	// stages.<stage>.claude_account override or default_claude_account names,
	// and the one a failover took over with — so that writer needs no version
	// move of its own. The runner writes it as each stage is given its
	// environment (recordStageAccount, internal/runner/accountchoice.go), and
	// nothing reads it yet: a map of account names is a new shape, and putting
	// it on a screen goes through the console's redactor, which is a task of
	// its own. Additive:
	// OAuthAccount keeps the meaning it has (the account the run used last), a
	// record written before this field decodes unchanged, and the format's
	// version does not move (schemas/result.schema.json declares the
	// property).
	StageAccounts map[string]string `json:"stage_accounts,omitempty"`
	// StageEfforts is the effort each stage ran at, keyed like StageAccounts
	// (D4637): the value that reached the stage, so a stage with none is absent.
	StageEfforts map[string]string `json:"stage_efforts,omitempty"`
	// StageMaxOutput is each stage's output token limit, keyed the same way.
	StageMaxOutput map[string]int64 `json:"stage_max_output,omitempty"`
	// CredentialOwner names the owner of the token this run's model calls
	// were served with (F16 of docs/secrets-brokering/dynamic-delivery): the
	// account id of the person whose credential answered, which the service
	// states only where that credential is the launcher's own per-user one — a
	// bundle entry is nobody's and a pool's credential may be another person's
	// — so an empty value is the ordinary answer and never a missing one. It
	// is a THIRD fact beside the two above and not a reading of either —
	// OAuthAccount names the credential that answered and StageAccounts the
	// Claude account each stage used, while this one answers whose token paid
	// — so it carries a new name and neither of them moves (CLAUDE.md: a
	// field never changes meaning). The runner writes it as each answer from
	// the service reports it, in the same call and under the same lock as the
	// credential's name above (recordCredential, internal/runner/runner.go):
	// the two are one answer's pair, so no record holds one answer's credential
	// beside another answer's owner; a record written before the field decodes
	// unchanged and the format's version does not move
	// (schemas/result.schema.json declares the property). The value is an
	// account id and never a credential: no value ever leaves the service.
	CredentialOwner string  `json:"credential_owner,omitempty"`
	Execution       string  `json:"execution,omitempty"` // canonical full name, never the short CLOUD_RUN_EXECUTION; compare only via backend.SameExecution
	Status          Status  `json:"status"`
	Stage           string  `json:"stage"`
	Outcome         Outcome `json:"outcome"`
	// NeedsGuidance is set on a run whose own hand-back file asked a question
	// the run may not settle by itself (docs/rigor-modes/levels-implementation-plan.md
	// LV5.2, levels-reconciliation.md LD8, LF11): a scope, cost or data-model
	// call the agent stopped on rather than make. The run ends a draft whose
	// status section opens with OPEN QUESTIONS, and a follow-up — or the
	// orchestrator — answers it. It is a flag beside Outcome and not a second
	// ending: Outcome stays draft, Reason keeps the sentence that says why, and
	// a run that asked nothing carries the field absent. Additive, so an old
	// reader sees the record it always saw and the format's version stays 1
	// (F21).
	NeedsGuidance bool `json:"needs_guidance,omitempty"`
	// DraftOnRequest is set on a run whose pull request was kept a draft
	// because the task asked for it (--draft); Outcome stays draft and Reason
	// says so. Additive: the format's version stays 1.
	DraftOnRequest bool   `json:"draft_on_request,omitempty"`
	Reason         string `json:"reason,omitempty"`
	// FailureClass is why the run did not end succeeded, in the closed
	// vocabulary of internal/failure (docs/failure-classes/design.md §3). It
	// is additive beside Reason, which keeps its text and its meaning: the
	// class is what a report groups and counts, and the reason is what a
	// person reads. Absent on a run that succeeded, on a mode: review run that
	// reviewed and on an artifact run that delivered — there is no cause to
	// name — and on records written before the field existed, which a reader
	// classes from their reason instead.
	FailureClass failure.Class `json:"failure_class,omitempty"`
	// Gate is "clean" or "fixed" when the recipe's check step decided the
	// run (gate.go); "" when the recipe has no check step, or it found a
	// failure and the run went on to implement as usual.
	Gate string `json:"gate,omitempty"`
	// Autofix is what the check step's commands.fix did (gate.go), when the
	// recipe's check step has autofix: true; nil otherwise. Never carries
	// the command's own output.
	Autofix *AutofixRecord `json:"autofix,omitempty"`
	Branch  string         `json:"branch,omitempty"`
	// BaseBranch is the base the run's pull request targets, the
	// git.base_branch of the config it ran with (not the task's ref, which
	// a first run may set to another branch). A follow-up takes it as its
	// ref. Absent in records from before it was kept.
	BaseBranch string `json:"base_branch,omitempty"`
	// StartSHA is the commit the run's branch was cut from: the task's ref
	// (--ref, or the base branch) as bootstrap read it, right after the
	// checkout and before the agent ran. It is the base every question of
	// "did this run change X" is measured against — the workflow guard most
	// of all — which is not the base branch when the run was started from
	// another ref. A follow-up records the commit it started from in
	// follow_up.start_sha instead, and a mode: review run has no branch.
	// Absent in records from before it was kept.
	StartSHA string `json:"start_sha,omitempty"`
	HeadSHA  string `json:"head_sha,omitempty"`
	PR       *PRRef `json:"pr,omitempty"`
	// DraftFallback is set when the host refused real draft pull requests,
	// so the PR is an ordinary one marked "[DRAFT]" in its title.
	DraftFallback bool            `json:"draft_fallback,omitempty"`
	Reviews       []ReviewSummary `json:"reviews,omitempty"`
	Verify        []verify.Record `json:"verify,omitempty"`
	CostUSD       float64         `json:"cost_usd"` // the model spend (design §4.6)
	Cost          *Cost           `json:"cost,omitempty"`
	Stages        []StageTiming   `json:"stages,omitempty"`
	// MemoryLimitBytes is the memory of the run's job shape, absent for a run
	// on no profile job or whose policy could not say.
	MemoryLimitBytes *int64 `json:"memory_limit_bytes,omitempty"`
	// Switches is the run's switch log (D140, C1.16): every credential
	// switch the credentials service reported on one of this run's calls,
	// in the order the gateway settled the answers that carried them, each
	// beside the cache-miss estimate only the gateway can compute (F24). It
	// is the service's record and the estimate, nothing else: no credential
	// value is in it, and nothing reads it to decide anything. Absent for a
	// run that never switched, and in records from before this field
	// existed.
	Switches   []Switch   `json:"switches,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	Deadline   *time.Time `json:"deadline,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// FinalVerifyReused is the n of the verify the run's last verify reused, 0 when
	// it ran its own.
	FinalVerifyReused int `json:"final_verify_reused,omitempty"`
	// InheritedVerify is the earlier run's passed test this follow-up trusts,
	// absent when it inherited none or a red test gate dropped it (D5140).
	InheritedVerify *InheritedVerify `json:"inherited_verify,omitempty"`
	// FinalizeReserveS is the workflow's timeouts.finalize_reserve at the
	// task's ref, overrides applied, in seconds; read it with
	// FinalizeReserve. Absent until bootstrap has read fugaro.yaml.
	FinalizeReserveS float64 `json:"finalize_reserve_s,omitempty"`
	// Image is what the image the run started in was built from; absent
	// when the runner could not tell.
	Image *ImageInfo `json:"image,omitempty"`
	// FollowUp is set for a run that continues an existing pull request.
	FollowUp *FollowUp `json:"follow_up,omitempty"`
	// PushedHead is the commit the run pushed, set right after a
	// successful push (every run) and saved at once, so a run killed
	// after posting still records that it updated its pull request.
	PushedHead string `json:"pushed_head,omitempty"`
	// PushingHead is the commit a push was about to send, saved before it and
	// cleared once its result is known: a record that still has one is of a run
	// that stopped during the push, or could not tell its result: it may have landed.
	PushingHead string `json:"pushing_head,omitempty"`
	// CutHead is the commit of a push that failed without a refusal (cut short, or
	// a dropped connection) and that the branch did not show while the run could
	// still look: it may have landed since. Cleared by a later push that landed,
	// but not by a checkpoint that found the branch already ahead of its commit.
	CutHead string `json:"cut_head,omitempty"`
	// CutHeads is every commit such a push may still have put on the branch, or
	// under someone else's commit there: distinct, oldest first, the newest
	// maxCutHeads. Cleared as CutHead is, which is kept for readers of an older
	// release. Read both with CutPushes.
	CutHeads []string `json:"cut_heads,omitempty"`
	// Halt is set when Status is halted.
	Halt *Halt `json:"halt,omitempty"`
	// Policy is the budget and model policy the run ran under, set only
	// when a layer set something (a run with no policy writes none).
	Policy *PolicyRecord `json:"policy,omitempty"`
	// ChainRaises is the raises a launcher made on this run's chain
	// (docs/run-limit-carry-over L9, D1061): one entry per `fugaro budget
	// chain raise`, each of which rewrote the stored task of the run that
	// began the chain — the one place a chain's limit lives (D1041, D1046) —
	// because the chain had spent it. It is the root run's record that carries
	// them, the chain's limit being the root launch's number and every link
	// reading it there.
	//
	// A launcher writes it, and that is the point (F21: it holds objectUser
	// on the runs/ prefix already): the chain limit is a convention the
	// installation states and not a bound the platform enforces, so who made
	// the raise and why is the whole of what separates a raise from a
	// rewritten limit (spec §4). Nothing reads this block back into a merge:
	// it is the record of an edit, and the figures the edit wrote are in the
	// root run's stored task. Absent — never an empty list — for a chain
	// nobody raised, which is every record written before this field existed.
	ChainRaises []ChainRaise `json:"chain_raises,omitempty"`
	// Recipe is the recipe the run's loop came from (docs/recipes/spec.md
	// §8); absent in records from before 0.5.0.
	Recipe *RecipeRecord `json:"recipe,omitempty"`
	// ProjectLayer is the project layer the run's task carried
	// (docs/layered-config/spec.md §8); absent when it carried none, and
	// in records from before 0.6.0.
	ProjectLayer *ProjectLayerRecord `json:"project_layer,omitempty"`
	// ConfigSHA256 is the sha256 of the resolved fugaro.yaml, before the
	// per-task overrides (config.Config.SHA256); absent before 0.6.0.
	ConfigSHA256 string `json:"config_sha256,omitempty"`
	// Budget is the run's part in the project's shared budget, set only
	// when the run used the budget backend (M9b).
	Budget *BudgetRecord `json:"budget,omitempty"`
	// Reviewed is set for a mode: review run (outcome reviewed): one entry
	// per pull request it reviewed, in the task's review_prs order.
	Reviewed []ReviewedPR `json:"reviewed,omitempty"`
	// Render is set for a mode: artifact run (outcome artifacts, or a
	// failed artifact run whose render ran): what commands.render did. A
	// run refused before its render step (a blank command, a bad recipe)
	// records none.
	Render *RenderRecord `json:"render,omitempty"`
	// Inputs are the files the launcher attached to the run (fugaro run
	// --attach, design artifact-runs.md §4 step 6): the task spec's own
	// list, echoed onto the record once the runner downloaded and verified
	// every one, so a reader can see exactly what the run was given — name,
	// size and sha256. Absent for a run launched without an attachment, and
	// in records from before this field existed.
	Inputs []InputFile `json:"inputs,omitempty"`
	// ChangedFiles is the paths the run changed, recorded by the runner at
	// finalize (console v2 design D27, F17): paths only, bounded, and with
	// the truncation recorded as a fact (changedfiles.go). Absent for a run
	// that recorded none — one that died before finalize, or whose git read
	// failed — and in records from before this field existed, so a reader
	// from before it sees the record it always saw.
	ChangedFiles *ChangedFiles `json:"changed_files,omitempty"`
	// Artifacts is the files a mode: artifact run uploaded, in name order
	// (design artifact-runs.md §3, §8): one entry per object under the
	// run's artifacts/ prefix, each the account a reader verifies what it
	// downloads against. Absent — never an empty array — for every run
	// that delivered none, so a record written before this field existed
	// is byte-for-byte the record an old reader saw.
	Artifacts []ArtifactFile `json:"artifacts,omitempty"`
	// Publications is what the run published, one entry per name
	// (docs/upstream-handoff). Absent for a run that published nothing.
	Publications []Publication `json:"publications,omitempty"`
	WaitsOn      []WaitsOn     `json:"waits_on,omitempty"`
	Bumped       []Bump        `json:"bumped,omitempty"`
	// Rigor is the mode the run resolved, the layer that decided it, the
	// areas that matched and the moment of the run each was known at
	// (docs/rigor-modes/implementation-plan.md T1.2, D22, D24, D25). Absent
	// for a run that resolved none — every record written before this field
	// existed, and a run that died before bootstrap — so an old reader sees
	// the record it always saw.
	Rigor *RigorRecord `json:"rigor,omitempty"`
	// Engine is the engine the run ran under, the rank that chose it and the
	// area it came from (docs/engines/implementation-plan.md B3, D4126): the
	// named block of crafts, each set to an exact model ID, that the runner
	// resolved against the published policy node and wrote into the run's model
	// slots. It is the dimension `fugaro report --by engine` groups spend by
	// and the name `runs ls`, the pull request's status line and the console
	// show. Absent for a run that resolved no engine -- every project with no
	// catalog, and every record written before this field existed -- so an old
	// reader sees the record it always saw.
	Engine *EngineRecord `json:"engine,omitempty"`
	// ModelChoices is the model chosen for each craft that names a list, by
	// craft. A stage's own Model says what ran: a review level's model may
	// still override the choice. Absent for a run with no list.
	ModelChoices map[string]ModelChoice `json:"model_choices,omitempty"`
	// Plan is the plan the runner resolved for this run: one entry per step of
	// the loop after implement, its kind and the rounds planOf resolved for it
	// (docs/review-levels-ab-jobmax/implementation-plan.md V1.3). It is the
	// only place a reader can find a level's cap: the resolution reads the
	// recipe's text, the run's own configuration and the rigor mode, none of
	// which the record keeps, so nothing else can replay it — the recipe member
	// above names the recipe and never its steps. Written by the runner with the
	// plan it runs, rebuilt with it when the security escalation turns level 3
	// on, and rewritten where a raise moves the mode's own number for the senior
	// or the adversarial step (refreshPlanRounds), so a level's cap here is the
	// one its loop is held inside and never the one bootstrap resolved. Absent —
	// never an empty list — for a run that built no plan (a mode: review or
	// artifact run, which planOf is never called for) and in records from before
	// this field existed, so a reader from before it sees the record it always
	// saw.
	Plan *PlanRecord `json:"plan,omitempty"`
	// Security is the security escalation the run took: its own diff matched a
	// row of the list in force, so the runner turned review level 3 on for it
	// (docs/security-classification/implementation-plan.md SC6, D1507, D1509).
	// The member is present for a match whose level was refused too, with the
	// escalation's own Refused set, and finalize keeps such a run out of ready.
	// Absent for a run that escalated nothing — a diff that matched no row, a
	// run that already carried level 3, and every record written before this
	// field existed, so a reader from before it sees the record it always saw.
	Security *SecurityEscalation `json:"security,omitempty"`
	// Tier is the expectation tier the run was dispatched at and the cost and
	// duration Fugaro expects a run of that tier to have
	// (docs/task-governance/implementation-plan.md T8.1, D330): the launcher's
	// fugaro run --tier, or the tier a --pr follow-up keeps from its PR, and
	// the expectation the run's governance resolved for it. Absent for a run
	// that carried no tier — every record written before this field existed
	// included — and the two figures are expectations and never caps: the
	// deployed per-run cap stays the ceiling whatever a tier expects (G6).
	// Nothing reads it yet, as with Backlog below; it is written because the
	// record is what survives the run, and T8.2 is what acts on it.
	Tier *TierRecord `json:"tier,omitempty"`
	// ExpectedScope is roughly which files or areas the run's task expected it
	// to touch (docs/task-governance/implementation-plan.md T8.3, spec §3): the
	// task's own expected_scope, echoed onto the record because the digest is
	// handed records and nothing else, and the scope-drift flag is the MIT
	// digest's (D522, D528). It is paths and not prose, each bounded as the
	// task parser bounds one, and nothing acts on it: the flag is report only
	// (G8). Absent — never an empty list — for a run whose task declared no
	// scope, which is every launch that writes no task file.
	ExpectedScope []string `json:"expected_scope,omitempty"`
	// Backlog is the ids of the backlog items this run filed for what it
	// left open, in the order it filed them: the `<YYYYMMDD-NN>` names
	// their files under docs/backlog/ are known by (docs/rigor-modes/
	// implementation-plan.md T4.5, D9, D26). The runner files none any more:
	// an item was committed after the suite's last run, on a commit that
	// suite never saw, so a test pinning a fact about the tree passed on the
	// commit the run tested and failed on the one it pushed. What a run
	// leaves open is in Reviews and Tolerated instead (runner.go, finalize).
	// The field stays, absent for every run now as it was for a run that
	// filed nothing before — a record written earlier carries its ids, and a
	// field never changes meaning. Nothing reads it yet either: no
	// `Diagnosis` field carries it and `runview.Row`, which the console's
	// record keys are derived from, has no backlog key.
	Backlog []string `json:"backlog,omitempty"`
	// BacklogClosed is the ids of the backlog items this run closed as the
	// follow-up whose review shipped the round an earlier run on its pull
	// request left open (D31, plan T4.7), in the order it closed them, the
	// same `<YYYYMMDD-NN>` names as Backlog — and, like Backlog, no longer
	// written by the runner, which closes nothing now that it files nothing.
	// At most MaxBacklogClosed, and absent — never an empty list — for a run
	// that closed none.
	BacklogClosed []string `json:"backlog_closed,omitempty"`
	// ReviewScope is the comparison between the paths implement changed and
	// the paths the review range covers, taken right after implement
	// (generic-tool plan T5.2, F2, D332): report only, and the input of the
	// digest's review-scope flag (T1.4) and of the review-scope stop (T7.3).
	// Absent for a run that died before the comparison, and in records from
	// before this field existed.
	ReviewScope *ReviewScope `json:"review_scope,omitempty"`
	// Tolerated is the findings the run's resolved mode let through, in the
	// reviewer's order: the findings themselves and not only the count
	// Reviews carries, because what a mode decided not to fix is what a
	// reader — and the backlog surface — needs (docs/rigor-modes/
	// implementation-plan.md T3.4, D9, F19). Nothing reads it yet; it is
	// written because the record is what survives the run. Absent — never an
	// empty block — for a run that tolerated nothing, which is every record
	// written before this field existed: the field is additive, so an old
	// reader sees the record it always saw and the schema's version stays 1
	// (F21).
	Tolerated *ToleratedFindings `json:"tolerated,omitempty"`
	// Accepted is the findings the run accepted at its stop: what its mode let
	// through because the stop rule — the mode's review rounds spent, or the
	// configured share of the run's time budget elapsed — left no round to
	// spend on them, and so the run finalized ready where it would have ended a
	// draft (AcceptedFindings; the owner's ruling of 2026-11-08). A block of
	// its own and never a replacement for Tolerated: the two answer different
	// questions, and a run can carry both. Absent — never an empty block — for
	// every run that accepted nothing, which is every record written before
	// this field existed: the field is additive, so an old reader sees the
	// record it always saw and the schema's version stays 1 (F21).
	Accepted *AcceptedFindings `json:"accepted,omitempty"`
	// Triage is what the run's post-review triage decided (D1850): one entry
	// per round the stage ran, with each finding's placement and, on a round
	// whose call failed or whose answer could not be read, the fact that it
	// did (D1846's triage_failed). A block of its own and never a replacement
	// for Tolerated: that one is the mode's table's account of what it let
	// through, and this one is the triage step's. Absent — never an empty
	// block — for every run that triaged nothing, which is every record
	// written before this field existed: the field is additive, so an old
	// reader sees the record it always saw and the schema's version stays 1
	// (F21).
	Triage *TriageRecord `json:"triage,omitempty"`
	// Deferred is the findings whose deferral took effect: the ones the mode's
	// table tolerates, the ones the judge deferred inside the floor (T-TR7b)
	// and the ones the cap deferred (D1858), with the keys a follow-up task
	// carries. A verdict the floor or the table overrode is never here — the
	// shadow stage of T-TR7a writes Triage and never this — so this block is
	// exactly what the report lists and `fugaro followups` files. Absent —
	// never an empty block — for every run that deferred nothing, which is
	// every record written before this field existed (F21).
	Deferred *DeferredFindings `json:"deferred,omitempty"`
	// MergeJudge is the merge judge's answer (E6, D2031): what rung 3 decided
	// about the head this run read — merge with follow-ups, or blocked with the
	// fundamental issue rung 4 splits to. A block of its own and never a
	// replacement for Reviews: those are the reviewers' verdicts, and this one
	// is the judge's, which the ladder reads as a veto and never as an approval.
	// Absent — never an empty block — for every run that judged nothing, which
	// is every run that is not a merge judge run and every record written before
	// this field existed: the field is additive, so an old reader sees the
	// record it always saw and the format's version stays 1.
	MergeJudge *MergeJudge `json:"merge_judge,omitempty"`
	// NextMove is what a judge asked for an item's next move answered (D4972).
	// Absent for every other run, and for a judge run whose stage did not finish
	// or whose answer was not signed. The daemon acts on the signed answer
	// (NextMoveAnswerName) and never on this.
	NextMove *NextMove `json:"next_move,omitempty"`
	// OwnerDecisions is what the run's review left for the repository's owner
	// to settle (OD1): the findings a reviewer marked needs_owner, which no
	// code change can fix, so the run spent no fix round on them — it stopped
	// on them where the whole round was theirs, and ended a draft that waits
	// on them otherwise. Absent — never an empty block — for every run whose
	// review left none (and for a run that stopped for its own reason), which
	// is every record written before this field existed: the field is
	// additive, so an old reader sees the record it always saw.
	OwnerDecisions *OwnerDecisions `json:"owner_decisions,omitempty"`
	// OwnerRuled is the owner's ruling this run worked from: the one its launch
	// was given (task.Spec.OwnerRuled, fugaro run --owner-ruled), or, for a
	// follow-up launched without one, the one the run before it worked from,
	// which it inherits (internal/runner's workingRulings). The text its brief
	// works from verbatim, echoed onto the record so a reader can see it beside
	// the decisions it answers. Absent for every run that worked from none,
	// which is every record written before this field existed.
	OwnerRuled string `json:"owner_ruled,omitempty"`
	// OwnerRuledDecisions is the decisions the ruling above answered: the block
	// the run before this one left waiting, which the ruling was accepted
	// against (internal/cli, resolvePR) and which the reviewers are shown under
	// it, so they know exactly which findings it settles and which they still
	// report (followup.RulingAddendum). It is recorded beside the ruling and
	// read back with it, because a later follow-up inherits the pair: without
	// it a question the owner has settled would be raised and halted on again
	// run after run, which is the loop the ruling exists to end. Absent for a
	// run that worked from no ruling, and for one whose ruling answered nothing
	// a reader may show: the block is bounded on read like OwnerDecisions, and
	// a ruling with no decisions beside it is text that settles nothing, which
	// no brief is handed as an answer. A reader that inherits the pair holds
	// the ruling to task.ValidateOwnerRuled and drops both when it fails, so
	// what a record says the run worked from is always text a brief may hold.
	OwnerRuledDecisions *OwnerDecisions `json:"owner_ruled_decisions,omitempty"`
	// OwnerRuledEarlier is the rulings the runs before this one worked from,
	// newest first, each with the decisions it answered (OD1): the pairs behind
	// OwnerRuled, as each of those runs recorded them. They are carried
	// because a ruling answers the decisions of the run it was launched over
	// and nothing else, so a newer ruling would otherwise drop the answers
	// before it: the next reviewers, shown the new ruling alone, would meet a
	// question the owner settled two rulings ago, mark it needs_owner and stop
	// the run in the same place — a run per question, the loop the ruling
	// exists to end. With the chain the reviewers are shown every ruling the
	// pull request has been answered with and the decisions each settles
	// (followup.RulingAddendum). Bounded at MaxOwnerRulings entries and by
	// BoundedRulings on the way in and out, like every block here. Absent —
	// never an empty list — for a run that followed none, which is every
	// record written before this field existed: the field is additive, so an
	// old reader sees the record it always saw.
	OwnerRuledEarlier []OwnerRuling `json:"owner_ruled_earlier,omitempty"`
	// Checkpoint is the report a governance halt left (T6.1, D329, G7):
	// what stopped the run, why it is over and what it would have done
	// next, written by the runner as the run stops. Absent — never an empty
	// block — for every run that did not take a governance halt, which is
	// every record written before this field existed: the field is
	// additive, so an old reader sees the record it always saw.
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`
	// AB is the pair block the run's task carried (docs/model-ab-testing,
	// A1.1): the pair both arms belong to, which arm this run is, and, for a
	// challenger, the coder model it ran. It is the task's own block, echoed
	// onto the record so a pair can be scored from records alone, without a
	// bucket listing (D559). Absent — never an empty block — for a run that
	// was not sampled, which is every record written before this field
	// existed, so an old reader sees the record it always saw.
	AB *task.AB `json:"ab,omitempty"`
	// PatchObject is the key of the run's own tree diff under the runs
	// bucket, PatchKey(Store.Prefix()) — runs/<repo-slug>/<run-id>/ab/
	// patch.diff: the diff from the run's StartSHA to its final head, with no
	// commit metadata in it, which both arms upload (A2.1) because the paired
	// comparison reads the two diffs. Absent for a run that uploaded none —
	// every run before this field existed, and one that died before finalize
	// — so an absent key means "no patch", never "an empty patch".
	PatchObject string `json:"patch_object,omitempty"`
	// PatchTruncated is set when the stored patch is shorter than the run's
	// real diff, because the object is capped. The cap is recorded as a fact
	// rather than hidden, as ChangedFiles.Truncated is: a judge or a reader
	// must be able to tell a short patch from a cut-off one.
	PatchTruncated bool `json:"patch_truncated,omitempty"`
	// Retries is how many stage attempts this run threw away and ran again
	// because the model's stream was closed before its response finished
	// (issue #1827; the runner's own transient retry, internal/runner). It
	// counts the retries the run spent, not the stages that ended that way,
	// and it says nothing about which stage: the run log and the stage
	// timings say that. Absent — never a zero — for a run that retried
	// nothing, which is every record written before this field existed, so an
	// old reader sees the record it always saw: the field is additive and the
	// format's version stays 1 (schemas/result.schema.json declares the
	// property, as it does for StageAccounts).
	Retries int `json:"retries,omitempty"`
	// Discovered is what the run found out about the graph while it worked
	// (docs/orchestrator-graph-estimates/implementation-plan.md X2, D2709):
	// the items its own work blocks and the items it found it needed, each a
	// plan task or a footprint path with the run's one-line why, bounded as
	// discovered.go bounds them. Nothing reads it yet — the daemon that folds
	// it into the graph is E3 — and it is written because the record is what
	// survives the run. Absent — never an empty block — for a run that
	// discovered nothing, which is every record written before this field
	// existed: the field is additive, so an old reader sees the record it
	// always saw and the format's version stays 1.
	Discovered *Discovered `json:"discovered,omitempty"`
	// ConflictPaths is the paths a rebase or a push of this run met a
	// conflict on (X2, D2709, D2710): the sign the graph the run worked from
	// was wrong, which the daemon reads beside the footprints of the items
	// merged since the attempt began. Bounded at MaxConflictPaths. Absent —
	// never an empty list — for a run that met none, which is every record
	// written before this field existed, so an old reader sees the record it
	// always saw.
	ConflictPaths []string `json:"conflict_paths,omitempty"`
	// ReadonlyRestored is the readonly_paths matches the run's guard put back to
	// their start content, so a resumed run's pull-request footer still names
	// them. Bounded as ConflictPaths is; absent for a run that restored none.
	ReadonlyRestored []string `json:"readonly_restored,omitempty"`
	// Messages is the run's part in the message channel
	// (docs/run-messages, F13, F24, F25): whether this run reads messages at
	// all, the format and the flags its runner knows, and what became of each
	// message it saw. The block is written at bootstrap, so a sender can tell
	// a run whose runner predates the feature from one that will read the
	// message, and it carries no message text: the record is writable by the
	// run's own agent, so it is an audit trail and never the message. Absent —
	// never an empty block — for a run written before this field existed, so
	// an old reader sees the record it always saw: the field is additive, and
	// the format's version stays 1.
	Messages *runmsg.Record `json:"messages,omitempty"`
}

// maxCutHeads is about five hours of checkpoints retried every 3 minutes.
const maxCutHeads = 100

// NoteCut adds sha to CutHeads.
func (r *Record) NoteCut(sha string) {
	if slices.Contains(r.CutHeads, sha) {
		return
	}
	r.CutHeads = append(r.CutHeads, sha)
	r.CutHeads = r.CutHeads[max(0, len(r.CutHeads)-maxCutHeads):]
}

// CutPushes is the commits of the run's cut-off pushes, newest first. A record
// of an older release has CutHead alone.
func (r *Record) CutPushes() []string {
	cut := slices.Clone(r.CutHeads)
	slices.Reverse(cut)
	if r.CutHead != "" && !slices.Contains(cut, r.CutHead) {
		cut = append(cut, r.CutHead)
	}
	return cut
}

// PatchName is a run's patch object under its own prefix:
// runs/<repo-slug>/<run-id>/ab/patch.diff, the tree diff from the run's
// StartSHA to its final head. Both arms upload one and the reader that scores
// a pair fetches them, so writer and reader spell the leaf once, as InputKey
// and ArtifactPrefix do.
const PatchName = "ab/patch.diff"

// PatchKey is PatchName under prefix (Store.Prefix(), which ends in "/").
func PatchKey(prefix string) string { return prefix + PatchName }

// ManifestName is a judge run's manifest under its own prefix:
// runs/<repo-slug>/<judge-run-id>/ab/manifest.json, the complete and unjudged
// pairs the launcher found. The launcher writes it before the task exists and
// the judge step reads it back, so the pair it judges is fixed at the launch
// rather than recomputed at the judge — and writer and reader spell the leaf
// once, as PatchName is.
const ManifestName = "ab/manifest.json"

// MergeJudgeInputName is the brief a merge judge run reads, written by its
// launcher under the run's own prefix:
// runs/<repo-slug>/<judge-run-id>/merge-judge/input.json. The launcher writes it
// before the run's task exists and the judge stage reads it back, so what the
// judge was shown is fixed at the launch rather than recomputed at the judge —
// and writer and reader spell the leaf once, as ManifestName is.
//
// It is a leaf of its own and not ManifestName, which is the A/B judge's: the
// two are different documents read by different steps, and one name for both
// would be a reader that found the other's manifest.
const MergeJudgeInputName = "merge-judge/input.json"

// MergeJudgeVerdictName is the judge run's signed verdict under its own prefix,
// and MergeJudgeSignName the signature over its exact bytes.
const (
	MergeJudgeVerdictName = "merge-judge/verdict.json"
	MergeJudgeSignName    = "merge-judge/verdict.json.sig"
)

// NextMoveAnswerName is the signed next move of a judge run, and
// NextMoveSignName the signature over its exact bytes and the run's task.
const (
	NextMoveAnswerName = "merge-judge/move.json"
	NextMoveSignName   = "merge-judge/move.json.sig"
)

// VerdictsName is where a judge run writes what it decided, under its own
// prefix and nowhere else: runs/<repo-slug>/<judge-run-id>/ab/verdicts.json.
// It is the record a later reader scores a pair from, so a reader that spells
// it differently would report a judged pair as unjudged and judge it again.
const VerdictsName = "ab/verdicts.json"

// MaxBacklogClosed bounds Record.BacklogClosed. A run closes only what the
// runs of its own pull request filed for a round, one item a run over a walk
// the runner bounds at twenty runs, so this is room for every close a real
// run makes and the point past which a record is not believed
// (result.schema.json's maxItems).
const MaxBacklogClosed = 64

// ReviewedPR is one pull request a mode: review run reviewed (design
// generic-tool §3.6, G12): the commit it reviewed and the stage's verdict,
// ship or changes, shared by every pull request a pick run reviewed
// together.
type ReviewedPR struct {
	Number  int    `json:"number"`
	SHA     string `json:"sha"`
	Verdict string `json:"verdict"`
}

// BudgetRecord says how the run used the shared budget: the UTC day number
// it started on, what its leases granted and gave back in micro-dollars, the
// effective mode and the backend's kind.
type BudgetRecord struct {
	Day            int64  `json:"day"`
	GrantedMicros  int64  `json:"granted_micros"`
	ReleasedMicros int64  `json:"released_micros"`
	Mode           string `json:"mode"`
	Backend        string `json:"backend"`
}

// PolicyRecord is the effective budget and model policy of a run, merged
// from the owner's ceiling, the default branch's fugaro.yaml and the run's
// own, and what was dropped for being looser.
type PolicyRecord struct {
	Effective PolicyEffective `json:"effective"`
	// Sources maps each key that is set to the layer that set it:
	// "ceiling", "default-branch", "branch", or "policy" for a key the
	// project's published policy named (internal/policy.SourcePolicy —
	// the policy replaces the ceiling key by key, plan task 1.3).
	Sources map[string]string `json:"sources,omitempty"`
	Ignored []PolicyIgnored   `json:"ignored,omitempty"`
}

// PolicyEffective is the merged values. A zero value means unset, except
// AllowedModels: nil is unset (every model is allowed) and an empty
// non-nil list is set and forbids every model, so it is written as [] and
// read back as an empty non-nil slice.
type PolicyEffective struct {
	PerRunUSD       float64       `json:"per_run_usd,omitempty"`
	PerDayUSD       float64       `json:"per_day_usd,omitempty"`
	Mode            string        `json:"mode,omitempty"`
	MaxRunTokens    int64         `json:"max_run_tokens,omitempty"`
	MaxOutputTokens *PolicyOutput `json:"max_output_tokens,omitempty"`
	AllowedModels   []string      `json:"allowed_models"`
}

// PolicyOutput is the per-call output limits by role.
type PolicyOutput struct {
	Coder    int64 `json:"coder,omitempty"`
	Reviewer int64 `json:"reviewer,omitempty"`
}

// MarshalJSON omits allowed_models only when it is nil: an empty list is a
// restriction and must survive the round trip.
func (e PolicyEffective) MarshalJSON() ([]byte, error) {
	type plain PolicyEffective
	aux := struct {
		plain
		AllowedModels *[]string `json:"allowed_models,omitempty"`
	}{plain: plain(e)}
	if e.AllowedModels != nil {
		aux.AllowedModels = &e.AllowedModels
	}
	return json.Marshal(aux)
}

// PolicyIgnored is a value a layer set that the run dropped. Value and
// Effective are text; Source is the layer of the effective value and From the
// layer that asked for Value.
//
// Clamped marks the one shape that is not "looser than the limits in force": a
// stage timeout the run's own timeouts.stage bounds at least as tightly, which
// the run drops rather than give a deadline of its own (T7.6). It cannot be
// told from a merge entry by Key, Source and From alone — both can read
// key=stage_timeout.implement source=ceiling from=branch — so the report would
// otherwise call a merge-dropped value one the run's own bound made moot, or
// the other way round; this is the mark that separates them.
type PolicyIgnored struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Effective string `json:"effective"`
	Source    string `json:"source"`
	From      string `json:"from"`
	Clamped   bool   `json:"clamped,omitempty"`
}

// ChainRaise is one raise a launcher made on a chain that had spent its limit
// (docs/run-limit-carry-over L9, D1061): who made it, when, why, and each
// dimension's figure before and after.
//
// The figures are the ones the edit wrote, in the dimension's own unit
// (Amount), which is the unit the chain's reader prints them in too — the
// chain block of `fugaro runs show` and the launch reply (L6, L7). From is
// always there: a raise moves a limit the chain has, and a dimension the
// chain's launch set no figure for is not a limit this command raises.
type ChainRaise struct {
	// By is who made the raise, as the launcher states itself
	// (localcfg.Config.Me): a person's own account, and never the run's.
	By string `json:"by"`
	// At is when the raise was made.
	At time.Time `json:"at"`
	// Reason is why, in the launcher's own words — the one field that says
	// what the raise was for, and never empty.
	Reason string `json:"reason"`
	// Limits are the dimensions the raise moved, in the order every message
	// about them reads: dollars, tokens, wall time, review rounds. Never
	// empty, and never twice one dimension.
	Limits []ChainRaiseLimit `json:"limits"`
}

// ChainRaiseLimit is one dimension of one raise: the chain's limit as the
// launch that began the chain stored it, and the figure the raise wrote in its
// place, both in the dimension's own unit — micro-dollars for the money,
// whole tokens, seconds and a count for the rounds (Amount).
type ChainRaiseLimit struct {
	Dimension Dimension `json:"dimension"`
	From      Amount    `json:"from"`
	To        Amount    `json:"to"`
}

// MaxTrustNotes bounds FollowUp.TrustNotes.
const MaxTrustNotes = 3

// The values of FollowUp.AuthorLinks.
const (
	LinkLinked    = "linked"
	LinkNotLinked = "not_linked"
	LinkUnknown   = "unknown"
)

// MergeLinks is the link state two accounts with one display name show: not
// linked if either is not, else unknown if either is. "" is no account yet.
func MergeLinks(a, b string) string {
	for _, l := range []string{LinkNotLinked, LinkUnknown} {
		if a == l || b == l {
			return l
		}
	}
	return cmp.Or(a, b)
}

// FollowUp is what a follow-up run acted on (design §4.4).
type FollowUp struct {
	PR          int    `json:"pr"`
	PreviousRun string `json:"previous_run"`
	// StartSHA is the pull request's head the run started from.
	StartSHA string `json:"start_sha,omitempty"`
	// Session is "resumed" or "fresh"; SessionNote says why.
	Session     string `json:"session,omitempty"`
	SessionNote string `json:"session_note,omitempty"`
	// Comments is how many comments reached the agent.
	Comments int `json:"comments"`
	// Authors maps each author's display name to the comments of theirs used.
	Authors map[string]int `json:"authors,omitempty"`
	// AuthorReasons is why each of Authors counted: "listed", "fugaro_role",
	// "write_access" or "default_reviewer". Accounts sharing a display name
	// keep each reason.
	AuthorReasons map[string][]string `json:"author_reasons,omitempty"`
	// AuthorLinks is whether each of Authors is linked to a person in Fugaro:
	// LinkLinked, LinkNotLinked or LinkUnknown. It decides nothing, and never
	// reaches the pull request or the agent's prompt.
	AuthorLinks map[string]string `json:"author_links,omitempty"`
	// TrustNotes say who could not be asked about and why, at most
	// MaxTrustNotes.
	TrustNotes []string `json:"trust_notes,omitempty"`
	// UntrustedAuthors are the display names whose comments were dropped
	// because their authors aren't trusted: sorted, at most 20.
	UntrustedAuthors []string `json:"untrusted_authors,omitempty"`
	// UntrustedAuthorCount is how many distinct untrusted authors were
	// dropped, the ones beyond the 20 named included; absent in records
	// from before it was kept.
	UntrustedAuthorCount int `json:"untrusted_author_count,omitempty"`
	// Omitted counts the comments left out, by reason.
	Omitted map[string]int `json:"omitted,omitempty"`
	// PersonCommits are the branch's commits no run made, full names, oldest
	// first; after a rewrite the old names and the new. [] is none, and absent
	// is unknown: the next run then walks back through PreviousRun.
	PersonCommits []string `json:"person_commits,omitzero"`
	// PersonCommitsUnsure is set when the list rests on a doubt, so it may name
	// a run's own commits. Later runs inherit it.
	PersonCommitsUnsure bool `json:"person_commits_unsure,omitempty"`
}

// ImageInfo says what the run's image was built from, read at bootstrap
// before the sync moves the checkout.
type ImageInfo struct {
	// BuiltAt is when the image was built; nil when the image doesn't say.
	BuiltAt *time.Time `json:"built_at,omitempty"`
	// BakedCommit is the baked checkout's HEAD when the run started.
	BakedCommit string `json:"baked_commit"`
}

// AutofixRecord is what the check gate's commands.fix did (gate.go's
// autofixOutcome): its exit code and whether the workflow's timeouts.verify
// killed it before it exited on its own. Never its output.
type AutofixRecord struct {
	ExitCode int `json:"exit_code"`
	// TimedOut is whether commands.fix was killed before it exited; its
	// changes are never committed when this is true (gate.go), so
	// ExitCode is then procgroup's own placeholder for a killed process,
	// not a real exit status.
	TimedOut bool `json:"timed_out,omitempty"`
}

// FinalizeReserve is the run's finalize reserve, for cancel's grace floor
// without a checkout. ok is false when the record has none: an older
// record, or a run that failed before bootstrap read its workflow.
func (r *Record) FinalizeReserve() (d time.Duration, ok bool) {
	if r.FinalizeReserveS <= 0 {
		return 0, false
	}
	return time.Duration(r.FinalizeReserveS * float64(time.Second)), true
}

// ErrNotFound means the requested object does not exist.
var ErrNotFound = errors.New("not found")

// ErrAmbiguous means a bare run ID names runs in several repositories.
var ErrAmbiguous = errors.New("ambiguous run ID")

// ErrExists means a create-once object is already there.
var ErrExists = errors.New("already exists")

// ErrTooLarge means an object is larger than its read cap.
var ErrTooLarge = errors.New("object is larger than its read cap")

// ErrCorrupt means one of the run's own JSON objects is there and is not one a
// reader can use: it does not decode, or -- task.json -- it does not validate.
// The object is the run's own and the run's own agent writes it, so a reader
// that meets one is reading a run's problem rather than its own, which is the
// distinction a caller draws between an unusable object and a read that failed.
// It wraps the decoder's or the parser's own error, which is the one that says
// why.
var ErrCorrupt = errors.New("the run's own object does not decode")

// Read caps. The job's service account, and so a run's agent, can
// write every object under runs/, and the CLI reads them on the
// operator's machine: a hostile object of gigabytes must fail with
// ErrTooLarge rather than exhaust memory. MaxRecordBytes caps the JSON
// objects (task.json, launch.json, result.json, the launch claim) and
// any other object ReadFile serves; MaxTranscriptBytes caps a stage
// transcript (transcripts/…), which legitimately runs larger.
const (
	MaxRecordBytes     = blobx.MaxReadBytes
	MaxTranscriptBytes = 32 << 20
)

// Store addresses one run's objects: runs/<repo-slug>/<run-id>/...
type Store struct {
	bucket *blob.Bucket
	slug   string
	runID  string
	prefix string
}

// Open returns the store for one run.
func Open(b *blob.Bucket, repoSlug, runID string) *Store {
	return &Store{bucket: b, slug: repoSlug, runID: runID, prefix: path.Join("runs", repoSlug, runID) + "/"}
}

// Sibling returns the store for another run of the same repository, in
// the same bucket. The caller checks runID's form first: it becomes part
// of an object name.
func (s *Store) Sibling(runID string) *Store { return Open(s.bucket, s.slug, runID) }

// RunID is the run ID this store was opened with.
func (s *Store) RunID() string { return s.runID }

// Slug is the repository slug this store was opened with. The runner keys
// the branch lock and caches on it, so they always agree with the run's
// own prefix, however the slug was obtained (FUGARO_RUN or --task-file).
func (s *Store) Slug() string { return s.slug }

// runRefRE takes a slug in task.Slug's alphabet, [a-z0-9-]. With no "."
// allowed, a slug can't be "." or "..", which path.Join would resolve
// outside runs/.
var runRefRE = regexp.MustCompile(`^([a-z0-9-]+)/([0-9]{8}-[0-9]{6}-[0-9a-f]{4})$`)

// ParseRef splits "<repo-slug>/<run-id>".
func ParseRef(ref string) (slug, runID string, err error) {
	m := runRefRE.FindStringSubmatch(ref)
	if m == nil {
		return "", "", fmt.Errorf("run %q must look like <repo-slug>/<run-id>", ref)
	}
	return m[1], m[2], nil
}

// Prefix is the object-name prefix of this run, ending in "/".
func (s *Store) Prefix() string { return s.prefix }

// PutFile writes a file under the run's prefix. Routed through blobx.Put so
// a GCS 403 is blobx.ErrForbidden, not gocloud's unclassified NotFound
// (docs/bucket-iam/spec.md §2.3).
func (s *Store) PutFile(ctx context.Context, name string, data []byte, contentType string) error {
	key := s.prefix + strings.TrimPrefix(name, "/")
	if err := blobx.Wrap(s.bucket).Put(ctx, key, data, contentType); err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// PutFileFrom writes the file at path under the run's prefix, streaming it
// (blobx.PutFile), and returns the size and the lower-case hex sha256 of the
// bytes that reached the bucket.
//
// want is the sha256 the caller already took of the same bytes, or "" for no
// check. It is an argument and not something the caller checks afterwards
// because of what a mismatch means here: the file was hashed in the staging
// directory and uploaded from it, and on Cloud Run the agent that produced it
// runs as the same user in the same container, so bytes that changed in
// between are bytes no record of this run may attest to. A mismatch deletes
// the object this call just wrote — it is this call's own key, written a
// moment ago — and fails, so a run that fails here leaves nothing in the
// bucket for its record to be wrong about.
//
// The write is create-only (blobx.PutFile's ifNotExist): a run's artifacts
// are written once, and a second execution of the same run must not overwrite
// what the first one recorded.
func (s *Store) PutFileFrom(ctx context.Context, name, path, contentType, want string) (int64, string, error) {
	key := s.prefix + strings.TrimPrefix(name, "/")
	// The file was staged by this run a moment ago, so a symlink or a device
	// at path is not the staged artifact: it is something that got between the
	// two steps. This names that in the record's own words; what makes the
	// upload itself safe is blobx.PutFile's own guards — the open
	// (O_NOFOLLOW|O_NONBLOCK), the fstat on the fd it opened that refuses
	// anything which is not a regular file before a byte is read, and the copy
	// bounded by that size and by the context — which is why this check may be
	// a check and not the guard.
	if st, err := os.Lstat(path); err != nil {
		return 0, "", fmt.Errorf("reading the staged artifact %s: %w", path, err)
	} else if !st.Mode().IsRegular() {
		return 0, "", fmt.Errorf("the staged artifact %s is not a regular file (%s): %w (it was hashed as a regular file of %d bytes)",
			path, st.Mode(), blobx.ErrChanged, st.Size())
	}
	b := &blobx.Bucket{Bucket: s.bucket}
	size, sum, err := b.PutFile(ctx, key, path, contentType, true)
	if err != nil {
		return 0, "", fmt.Errorf("writing %s: %w", key, err)
	}
	if want != "" && sum != want {
		// The delete is what keeps the bucket free of an object no record
		// accounts for, and its failure is reported with the refusal rather
		// than dropped: the run's reason is where a reader learns what is in
		// the bucket. deleteDetached is what makes it happen at all — the
		// caller's context is usually already cancelled or nearly out of time
		// when an upload goes wrong, which is exactly when the cleanup has to
		// work.
		err := fmt.Errorf("%s: %w (this run staged %s and uploaded %s): the staged file changed before the upload", key, blobx.ErrMismatch, want, sum)
		if derr := deleteDetached(ctx, s.bucket, key); derr != nil {
			return 0, "", errors.Join(err, fmt.Errorf("removing the object this attempt wrote: %w", derr))
		}
		return 0, "", err
	}
	return size, sum, nil
}

// DeleteCleanupTimeout is the budget a cleanup delete gets when it runs
// detached from its caller's context (deleteDetached): long enough for one
// object, short enough that a run being finalised is not held past its
// deadline by a bucket that is not answering.
const DeleteCleanupTimeout = 30 * time.Second

// deleteDetached removes key on a context of its own, so a delete that is
// cleanup after a failure still happens when the caller's context has already
// been cancelled — the reason the failure being cleaned up after happened.
func deleteDetached(ctx context.Context, b *blob.Bucket, key string) error {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DeleteCleanupTimeout)
	defer cancel()
	return b.Delete(dctx, key)
}

// DeleteFile removes one of the run's own objects. It is what a failed upload
// step cleans up after itself with: the writes are create-only, so an object
// left behind by an attempt whose record says it uploaded nothing is both an
// artifact no record accounts for and a key the next execution of the same run
// would fail on. The delete is detached from ctx for the same reason
// PutFileFrom's is.
func (s *Store) DeleteFile(ctx context.Context, name string) error {
	key := s.prefix + strings.TrimPrefix(name, "/")
	if err := deleteDetached(ctx, s.bucket, key); err != nil {
		return fmt.Errorf("deleting %s: %w", key, err)
	}
	return nil
}

// read reads one of the run's objects, refusing one larger than max.
func (s *Store) read(ctx context.Context, name string, max int64) ([]byte, error) {
	key := s.prefix + name
	r, err := s.bucket.NewReader(ctx, key, nil)
	if gcerrors.Code(err) == gcerrors.NotFound {
		return nil, fmt.Errorf("%s: %w", key, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	defer r.Close()
	if r.Size() > max {
		return nil, fmt.Errorf("%s: %w (%d bytes, the cap is %d)", key, ErrTooLarge, r.Size(), max)
	}
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s: %w (the cap is %d bytes)", key, ErrTooLarge, max)
	}
	return data, nil
}

// readRecordObject reads one of the run's JSON objects under MaxRecordBytes.
func (s *Store) readRecordObject(ctx context.Context, name string) ([]byte, error) {
	return s.read(ctx, name, MaxRecordBytes)
}

// ReadFile reads one of the run's objects, such as
// transcripts/review-1.jsonl: up to MaxTranscriptBytes under transcripts/,
// up to MaxRecordBytes for anything else (ErrTooLarge past it).
func (s *Store) ReadFile(ctx context.Context, name string) ([]byte, error) {
	if strings.HasPrefix(name, "transcripts/") {
		return s.read(ctx, name, MaxTranscriptBytes)
	}
	return s.readRecordObject(ctx, name)
}

// create writes name only if it does not exist yet. Routed through
// blobx.Create so a GCS 403 is blobx.ErrForbidden (bucket-iam.md §2.3).
func (s *Store) create(ctx context.Context, name string, data []byte, contentType string) error {
	key := s.prefix + name
	_, err := blobx.Wrap(s.bucket).Create(ctx, key, data, contentType)
	if errors.Is(err, blobx.ErrExists) {
		return fmt.Errorf("%s: %w", key, ErrExists)
	}
	if err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// CreateRecord stores result.json only if none exists yet (ErrExists). On
// Cloud Run the runner writes its first record this way, so a duplicate
// execution of the same run never writes one (design §4.7).
func (s *Store) CreateRecord(ctx context.Context, r *Record) error {
	data, err := encodeRecord(r)
	if err != nil {
		return err
	}
	return s.create(ctx, "result.json", data, "application/json")
}

// CreateTask stores task.json unless it already exists (ErrExists), so two
// launches with one run ID cannot both write a task (design §4.7).
func (s *Store) CreateTask(ctx context.Context, spec *task.Spec) error {
	data, err := spec.Marshal()
	if err != nil {
		return err
	}
	return s.create(ctx, "task.json", data, "application/json")
}

// WriteTask stores task.json.
func (s *Store) WriteTask(ctx context.Context, spec *task.Spec) error {
	data, err := spec.Marshal()
	if err != nil {
		return err
	}
	return s.PutFile(ctx, "task.json", data, "application/json")
}

// ReadTask loads and validates task.json.
func (s *Store) ReadTask(ctx context.Context) (*task.Spec, error) {
	spec, _, err := s.ReadTaskDigest(ctx)
	return spec, err
}

// ReadTaskDigest is ReadTask with the digest of the very bytes it parsed.
func (s *Store) ReadTaskDigest(ctx context.Context) (*task.Spec, string, error) {
	data, err := s.readRecordObject(ctx, "task.json")
	if err != nil {
		return nil, "", err
	}
	spec, err := task.Parse(data)
	if err != nil {
		// A task.json the parser will not take is the run's own object, the
		// same classification launch.json and result.json carry: a reader
		// that could not use it draws that reader's own conclusion from
		// it rather than failing. task.Parse's error is kept in the chain,
		// so a caller matching the decoder's own types goes on working.
		return nil, "", fmt.Errorf("reading task.json: %w: %w", ErrCorrupt, err)
	}
	return spec, task.Digest(data), nil
}

// WriteRecord stores result.json.
func (s *Store) WriteRecord(ctx context.Context, r *Record) error {
	data, err := encodeRecord(r)
	if err != nil {
		return err
	}
	return s.PutFile(ctx, "result.json", data, "application/json")
}

// ReadRecord loads result.json.
func (s *Store) ReadRecord(ctx context.Context) (*Record, error) {
	data, err := s.readRecordObject(ctx, "result.json")
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decoding result.json: %w: %w", ErrCorrupt, err)
	}
	return &r, nil
}

// RequestCancel asks the running runner to stop and finalize. A marker already
// there stands: replacing a RequestCancelNow one would let the run push. Only
// MarkReplaced's gives way, or this cancel would leave no trace.
func (s *Store) RequestCancel(ctx context.Context) error {
	now := []byte(time.Now().UTC().Format(time.RFC3339))
	err := s.create(ctx, "cancel", now, "text/plain")
	if !errors.Is(err, ErrExists) {
		return err
	}
	if word, _, err := s.cancelWord(ctx); err != nil || word != replacedWord {
		return err
	}
	return s.PutFile(ctx, "cancel", now, "text/plain")
}

// ErrCancelled is a run whose cancel marker is not the daemon's own.
var ErrCancelled = errors.New("it was cancelled")

// replacedWord is the marker's second line when the daemon put another run in
// this one's place. Every release refuses to start a run that has a marker,
// whatever it says.
const replacedWord = "replaced"

// MarkReplaced keeps a run that never started from starting, for a daemon about
// to start another in its place. It answers ErrCancelled over anyone's cancel.
func (s *Store) MarkReplaced(ctx context.Context) error {
	err := s.create(ctx, "cancel", []byte(time.Now().UTC().Format(time.RFC3339)+"\n"+replacedWord+"\n"), "text/plain")
	if !errors.Is(err, ErrExists) {
		return err
	}
	_, err = s.Replaced(ctx)
	return err
}

// Replaced reports whether the run carries MarkReplaced's marker, and answers
// ErrCancelled for any other.
func (s *Store) Replaced(ctx context.Context) (bool, error) {
	word, found, err := s.cancelWord(ctx)
	if err == nil && found && word != replacedWord {
		err = ErrCancelled
	}
	return err == nil && found, err
}

// cancelWord is the cancel marker's second line.
func (s *Store) cancelWord(ctx context.Context) (word string, found bool, err error) {
	data, err := s.ReadFile(ctx, "cancel")
	if errors.Is(err, ErrNotFound) {
		return "", false, nil
	}
	_, word, _ = strings.Cut(string(data), "\n")
	return strings.TrimSpace(word), err == nil, err
}

// cancelNowWord is the marker's second line when the cancel was --now.
const cancelNowWord = "now"

// RequestCancelNow is RequestCancel for a run whose work must not land: the
// runner pushes nothing once it has read it.
func (s *Store) RequestCancelNow(ctx context.Context) error {
	return s.PutFile(ctx, "cancel", []byte(time.Now().UTC().Format(time.RFC3339)+"\n"+cancelNowWord+"\n"), "text/plain")
}

// CancelNowRequested reports whether the cancel marker is RequestCancelNow's.
func (s *Store) CancelNowRequested(ctx context.Context) (bool, error) {
	word, _, err := s.cancelWord(ctx)
	return word == cancelNowWord, err
}

// CancelRequested reports whether a cancel marker exists.
func (s *Store) CancelRequested(ctx context.Context) (bool, error) {
	return s.bucket.Exists(ctx, s.prefix+"cancel")
}

// InheritedVerify names a verify by the run that made it: N is that run's
// number, never one of this record's own (Record.Verify).
type InheritedVerify struct {
	RunID   string   `json:"run_id"`
	N       int      `json:"n"`
	HeadSHA string   `json:"head_sha"`
	Tests   int      `json:"tests"`
	Flaky   []string `json:"flaky,omitempty"`
	// Selected and Total are a selection's, 0 for a pass of the whole change.
	Selected int `json:"selected,omitempty"`
	Total    int `json:"total,omitempty"`
}

// RecipeRecord names a run's recipe, where it came from and its exact text's
// sha256, so a run can be traced to the text it ran.
type RecipeRecord struct {
	Name   string `json:"name"`
	Source string `json:"source"` // repo | project | catalog
	SHA256 string `json:"sha256"`
}

// PlanRecord is the plan the runner resolved for a run (Record.Plan): the steps
// of the loop after implement, in the order the runner ran them.
type PlanRecord struct {
	Steps []PlanStepRecord `json:"steps"`
}

// PlanStepRecord is one step of a run's plan: its kind and the rounds the plan
// resolved for it. kind is a recipe.StepKind ("first_line", "review",
// "adversarial", "rebase", …) — the record's own string rather than the recipe
// package's type, because the record's format outlives the package that wrote
// it. rounds is the cap the runner holds the step's loop inside, which is the
// figure the Run screen draws a level's bar against.
type PlanStepRecord struct {
	Kind   string `json:"kind"`
	Rounds int    `json:"rounds"`
}

// ProjectLayerRecord traces a run to the exact project layer it was given.
type ProjectLayerRecord struct {
	SHA256     string `json:"sha256"`
	Generation int64  `json:"generation,omitempty"`
	// Applied is false when fugaro.yaml at the ref did not name the layer's
	// project and gcp_project (a launch from outside a checkout), so the
	// run resolved without it.
	Applied bool `json:"applied"`
}

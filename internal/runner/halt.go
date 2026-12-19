package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// ErrHalted is wrapped by every HaltError.
var ErrHalted = errors.New("run halted")

// HaltError says a budget or token limit halted the run.
type HaltError struct{ Halt runstore.Halt }

func (e *HaltError) Error() string {
	s := fmt.Sprintf("halted: %s", e.Halt.Reason)
	if e.Halt.Detail != "" {
		s += ": " + e.Halt.Detail
	}
	if e.Halt.ServiceReason != "" {
		s += " (service: " + e.Halt.ServiceReason + ")"
	}
	return s
}

func (e *HaltError) Unwrap() error { return ErrHalted }

// leftoverHaltMessage is the commit message for work a halted stage left
// uncommitted: the stage was stopped, so files may be incomplete.
const leftoverHaltMessage = "fugaro: uncommitted work at halt (the stage was stopped; files may be incomplete)"

// strictHaltCheck makes finalize panic, instead of logging, when both a
// halt and a cancel are recorded. Tests set it.
var strictHaltCheck bool

// onNewRun, when set, is called with each run as Run starts it. Tests use
// it to reach the run's halt and cancel hooks.
var onNewRun func(*run)

// haltNow records h and its reason unless a cancel or an earlier halt was
// recorded first, and reports whether it did. It does not stop the running
// stage: cancelHaltedStage does, after the grace period.
func (r *run) haltNow(h runstore.Halt) bool {
	// The detail is published (the record, the report, diagnose): it may
	// quote what a provider or the gateway reported.
	h.Detail = r.redact(h.Detail)
	h.ServiceReason = r.redact(h.ServiceReason)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recordHaltLocked(h)
}

// recordHaltLocked is haltNow's decision for a caller holding r.mu and
// having redacted h.
func (r *run) recordHaltLocked(h runstore.Halt) bool {
	if r.cancelled || r.halt != nil {
		return false
	}
	r.halt = &h
	if r.haltDone != nil {
		// Once, and only here: the check above means r.halt was nil, so this
		// is the run's first halt and the close cannot happen twice. It wakes
		// a caller waiting outside a stage — the credential wait (C1.17),
		// whose sleep may be hours long and hears no halt otherwise. The
		// channel stays where it is rather than being nil'd: a caller that
		// reads it after the halt (waitForCredential reads it once, then
		// selects) must find it closed, not nil, or the select would block on
		// a nil channel for the whole sleep.
		close(r.haltDone)
	}
	r.failLocked((&HaltError{h}).Error())
	return true
}

// haltCh is closed once a halt is recorded, and open until then: a caller
// that may have to wait outside a stage watches it to stop at once
// (waitForCredential). It is read under r.mu, and the channel itself is never
// replaced, so a select on it is decided by the halt whether the halt came
// before or after the read. It is nil only before Run creates it.
func (r *run) haltCh() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.haltDone
}

// cancelHaltedStage cancels the running stage with the halt as its cause,
// which stops the agent's process group. It does nothing between stages.
func (r *run) cancelHaltedStage(h runstore.Halt) {
	r.mu.Lock()
	cancel := r.haltStage
	r.mu.Unlock()
	if cancel != nil {
		cancel(&HaltError{h})
	}
}

// markCancelled records a cancel unless a halt came first, and reports
// whether the cancel is the one recorded.
func (r *run) markCancelled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halt != nil {
		return false
	}
	r.cancelled = true
	return true
}

// haltValue is a copy of the recorded halt, or nil.
func (r *run) haltValue() *runstore.Halt {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halt == nil {
		return nil
	}
	h := *r.halt
	return &h
}

func (r *run) isCancelled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancelled
}

func (r *run) failure() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failReason
}

// countTokens adds a finished stage's tokens to the run's total: the larger
// of the result event's count and the gateway's.
func (r *run) countTokens(res agent.Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tokens += max(res.StageTokens(), r.gatewayTokens)
	r.gatewayTokens = 0
}

// capReached applies the token cap after a stage that succeeded, and
// reports whether the run is halted, by this cap or by an earlier halt. A
// stage that failed never calls it: its failure is already the run's
// reason, and a cap must not turn it into a halt.
func (r *run) capReached() bool {
	r.mu.Lock()
	tokens, limit := r.tokens, r.spend.MaxRunTokens
	r.mu.Unlock()
	if limit > 0 && tokens >= limit {
		r.haltNow(runstore.Halt{Reason: runstore.HaltTokenCap, Scope: "run", At: r.d.Now().UTC(),
			Detail: fmt.Sprintf("run used %d tokens of %d", tokens, limit)})
	}
	return r.haltValue() != nil
}

// haltNoCredential records the halt a run that ran out of credential ends
// with, and returns the error its caller ends the stage with. detail is the
// runner's own account of what was answered or measured — a reset, the job's
// own timeout, the action the service decided — and never task text; it is
// what the report prints beside the reason.
func (r *run) haltNoCredential(detail string) error {
	h := runstore.Halt{Reason: runstore.HaltNoCredential, Scope: "run", At: r.d.Now().UTC(), Detail: detail}
	r.haltNow(h)
	return &HaltError{h}
}

// haltReasonText says in words why each kind of halt stopped a run.
func haltReasonText(h runstore.Halt) string {
	switch h.Reason {
	case runstore.HaltKillSwitch:
		if h.Scope == "global" {
			return "the project's kill switch was on"
		}
		return "the repository's kill switch was on"
	case runstore.HaltRunCap:
		return "the per-run dollar cap was reached"
	case runstore.HaltRepoDailyCap:
		return "the repository's daily dollar cap was reached"
	case runstore.HaltGlobalDailyCap:
		return "the project's daily dollar cap was reached"
	case runstore.HaltNoCap:
		return "an api-key run in enforce mode has no per-run dollar cap"
	case runstore.HaltTokenCap:
		return "the run's token cap was reached"
	case runstore.HaltBudgetUnavailable:
		return "the budget backend could not be reached for the whole grace period"
	case runstore.HaltBudgetTokenExpired:
		return "the run's budget token had expired"
	case runstore.HaltNoCredential:
		return "no credential became usable before the job's own timeout"
	case runstore.HaltCredsRulesDenied:
		return "the database's rules refused this run's credential state"
	case runstore.HaltStageBudget:
		// The stage's own timeout is the same tripwire with the bound that
		// fired being time rather than money (T7.6), which the detail is the
		// runner's own word for: the checkpoint's why_over says which of the
		// two it was, the way the report's line adds the detail beside it.
		if h.Detail == "time" {
			return "a stage passed its own time bound"
		}
		return "a stage passed its own budget"
	case runstore.HaltReviewRatio:
		return "review spent more calls than the ratio allows for the implementation it read"
	case runstore.HaltFanout:
		return "a stage used more sub-agents than the maximum"
	case runstore.HaltReviewScope:
		return "the review range covers files this run never changed"
	case runstore.HaltExpectedExceeded:
		return "the run passed the cost its tier expected of it"
	case runstore.HaltOwnerDecision:
		return "the review left findings only the owner can settle"
	}
	return string(h.Reason)
}

// haltClass is which family a report groups a halt by, read from the halt's
// own closed reason. It does not replace the reason and is not a copy of it:
// the status says halted, the halt says which cap, and the class says which
// family of cause that cap is. The governance arm reads the one slice the
// checkpoint schema and the digest are pinned to, so a tripwire added there is
// classed without a second list to keep in step.
//
// Two of the reasons carry "budget" in their name and are not in the budget
// family, which is the design's §3 rows and not a reading of this switch:
// halted_budget is the dollar and token caps, whose remedy is "once the cap is
// raised", while budget_unavailable and budget_token_expired are the budget
// database or the credential refusing — halted_credential's own definition,
// "no credential became usable, or the budget database refused", kind infra,
// its remedy an account that answers again (for the expired token, a relaunch
// after the wait), never a cap raised.
//
// It sits beside haltReasonText because the two are one fact read twice: the
// reason is the halt in the runner's words a person reads, the class is the
// same reason in the vocabulary a record keeps. The reader that classes a
// record predating the field keeps its own copy of this mapping
// (internal/runview, FC5), and the two are held together by the walk over the
// closed set (haltclasses_internal_test.go).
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

// governanceHalt stops the run at a governance tripwire (T6.1, D329, G7): it
// records the halt, writes the checkpoint report into the run record and puts
// that report on the pull request, which is opened as a draft when the run has
// none yet. It reports whether this call is the one that halted the run, the
// way haltNow does.
//
// detail is the runner's own account of what the tripwire saw — a count, a
// figure, a stage name — and never task text. A stage's own bound arrives as a
// stage hook's decision (governance_hook.go), and the reason and detail it
// leaves are still the runner's words: haltReasonText reads the reason out of
// its own table and the checkpoint records both as prose a person reads. The
// checkpoint's trigger,
// why_over and estimate_usd are the runner's own too: the reason it was
// handed, its words for that reason, and the model spend the record had
// reached. done, next and hard_instructions stay empty until the stopping
// agent answers the checkpoint prompt (T7.2, wired in T7.3).
//
// It may be called mid-stage, and the stage's checkpoint poll goroutine is
// alive then: that poll writes the same pull-request state and the same record
// (prflow.go, checkpoint.go). So this function stops the poll and waits for it
// before it writes anything itself — against the poll it is exactly one writer
// from that point on, and the poll's last write is ordered before the record
// this function saves. It must not be called from the poll goroutine, which
// would make that wait a wait on itself.
//
// Stopping the poll is only part of the ordering this function needs, and it
// is the caller that supplies the rest: the run goroutine writes the record
// itself, without r.mu, between the agent returning and the stage that
// follows — the stage's spend and history (stageOnce's res.CostUSD and its
// Stages entry, updateCost's rec.Cost) and afterStage's boundary push and
// status write. A halt on a goroutine that neither is the run's nor is joined
// by it before those writes races them. So T7.2 must call this from the run
// goroutine, or from a goroutine the run goroutine joins before it writes any
// of that — the stage's own halt watcher (watchHalt, which stopWatch joins) is
// the one such goroutine a stage has today. A tripwire that has to run on a
// goroutine of its own brings those writers under r.mu first, which is why
// this comment says so rather than leaving the next caller to guess.
func (r *run) governanceHalt(ctx context.Context, reason runstore.HaltReason, detail string) bool {
	h := runstore.Halt{Reason: reason, Scope: "run", At: r.d.Now().UTC(), Detail: detail}
	if !r.haltNow(h) {
		return false
	}
	// The report has to reach the record and the pull request whatever happens
	// next: the halt recorded above is what the run's halt watcher acts on, and
	// it cancels the stage after its grace period — so the context this was
	// called with, the stage's own when the tripwire was a stage's, can be done
	// before either write lands.
	ctx = context.WithoutCancel(ctx)
	// One writer, and the poll first: a run with no live poll goroutine — a
	// follow-up, an artifact run, checkpoints off, or a tripwire firing
	// between stages — has nothing to stop and writes as it is.
	r.stopStageCheckpointer()
	// The record is read and written under r.mu, as every mid-stage writer of
	// it is: the record's own model figure is the only money figure a
	// checkpoint can carry before a tier's expectation exists (T8.1), and it
	// is what a continuation starts from.
	r.mu.Lock()
	r.rec.Checkpoint = runstore.NewCheckpoint(runstore.Checkpoint{
		Trigger:     string(h.Reason),
		WhyOver:     haltReasonText(h),
		EstimateUSD: r.rec.CostUSD,
	})
	r.mu.Unlock()
	r.save(ctx)
	r.checkpointPR(ctx, reason)
	return true
}

// checkpointPR puts the checkpoint report on the pull request, opening the
// draft when the run has none yet: a governance stop must leave a person
// something to read, and the draft is where they read it. It never asks for
// the pull request to be made ready. A failure only warns — finalize settles
// the pull request and writes the same report into its final section.
//
// Its caller has stopped the stage's checkpointer and waited for it
// (governanceHalt), so this is the run's only writer of pull-request state for
// the rest of the stage.
func (r *run) checkpointPR(ctx context.Context, reason runstore.HaltReason) {
	// Which pull request, which tip and which stage, read in one go: the
	// record's writers outside the run goroutine hold r.mu (recordCredential,
	// recordSwitch), and a save copies the whole record under it
	// (recordSnapshot).
	r.mu.Lock()
	pr, pushed, stage := r.rec.PR, r.rec.PushedHead, r.rec.Stage
	r.mu.Unlock()
	if pr == nil {
		if pushed == "" || !r.cfg.Git.PR.EarlyDraftOn() {
			// Nothing to open on: no commit of this run is on the branch yet,
			// so finalize is what opens the pull request. A run with the early
			// draft off has no mid-run status section by design.
			return
		}
		r.openDraftPR(ctx, stage, true)
		return
	}
	// during: the stage this was called from is still unwinding, so the
	// section says a checkpoint landed inside it rather than after it.
	err := r.writeStatus(ctx, pr.Number, r.redact(r.runningSection(stage, true)), statusCallTimeout)
	switch {
	case err == nil:
		r.noteStatusWritten(ctx, r.d.Now())
	case errors.Is(err, gitprov.ErrPRNotOpen):
		// The top-level flag that stops later status updates (prflow.go) is
		// left as it is: nothing more is written to this pull request anyway —
		// the stage ends with the halt — and finalize reads its state itself.
		r.d.Log.Warn("the pull request is no longer open; the checkpoint was not written to it", "pr", pr.Number)
	default:
		r.d.Log.Warn("writing the checkpoint to the pull request failed; finalize writes the report",
			"pr", pr.Number, "reason", string(reason), "err", r.redact(err.Error()))
	}
}

// haltLines is the report's halted line and how to continue. The spend is
// left out of a subscription run's line: its model figure is notional.
func haltLines(rec *runstore.Record) string {
	h := rec.Halt
	var b strings.Builder
	fmt.Fprintf(&b, "**Halted:** %s", haltReasonText(*h))
	if h.Detail != "" {
		fmt.Fprintf(&b, " (%s)", h.Detail)
	}
	fmt.Fprintf(&b, " at %s", h.At.UTC().Format("2006-01-02 15:04:05 UTC"))
	if rec.Cost == nil || !rec.Cost.AllNotional() {
		// The money the run spent: rec.CostUSD is the whole model figure, and
		// a cascade run's tier-A dollars are the subscription's, not the
		// run's (C1.16, P12). Without a breakdown (a record from before it)
		// the figure is all there is.
		spent := rec.CostUSD
		if rec.Cost != nil {
			spent = rec.Cost.ModelMoneyUSD()
		}
		fmt.Fprintf(&b, " — this run spent $%.2f", spent)
	}
	b.WriteString(".\n\n")
	// A halt before anything was pushed has no pull request to continue on.
	again := "run `fugaro run --pr N`"
	if rec.PR != nil {
		again = fmt.Sprintf("run `fugaro run --pr %d`", rec.PR.Number)
	} else if rec.Outcome == runstore.OutcomeNone {
		again = "start the run again"
	}
	switch h.Reason {
	case runstore.HaltTokenCap:
		fmt.Fprintf(&b, "To continue: %s, then %s.\n\n", raiseAdvice(rec, policy.KeyMaxRunTokens, "`agent.max_run_tokens`", "`budget.max_run_tokens`"), again)
	case runstore.HaltKillSwitch:
		fmt.Fprintf(&b, "To continue: an admin turns the switch off with `fugaro budget resume`, then %s.\n\n", again)
	case runstore.HaltRepoDailyCap, runstore.HaltGlobalDailyCap:
		if strings.Contains(h.Detail, "fugaro.yaml") {
			fmt.Fprintf(&b, "To continue: %s, then %s.\n\n", raiseAdvice(rec, policy.KeyPerDayUSD, "`budget.per_day_usd`", "`budget.per_day_usd`"), again)
		} else {
			fmt.Fprintf(&b, "To continue: an admin raises the cap with `fugaro budget set` (or wait for the next UTC day), then %s.\n\n", again)
		}
	case runstore.HaltBudgetUnavailable:
		fmt.Fprintf(&b, "To continue: once the budget backend is reachable again, %s.\n\n", again)
	case runstore.HaltBudgetTokenExpired:
		b.WriteString("To continue: start the run again (the run's budget token is minted at launch and lasts an hour; a run that queues longer cannot start).\n\n")
	case runstore.HaltNoCredential:
		fmt.Fprintf(&b, "To continue: %s once a credential is usable again (`fugaro accounts ls` shows each admitted account's state; the project policy's `credentials` decides whether another tier may be used meanwhile).\n\n", again)
	case runstore.HaltCredsRulesDenied:
		fmt.Fprintf(&b, "To continue: an operator re-runs `fugaro update --firebase-project <gcp-project-id>` with this release, which deploys the rules the cascade's fields need, then %s.\n\n", again)
	case runstore.HaltOwnerDecision:
		// OD1: there is no limit to raise and nothing to retry. A person
		// answers the decisions listed below, and the answer is what the next
		// launcher carries — without it the next review finds the same finding
		// again and stops in the same place. Below, not above: the report writes
		// this line and then the Waiting-on-you list (followUpReport), and
		// nothing above names a decision — the Halted line carries the count
		// alone (ownerWaitingReason).
		decisions := "the decisions below"
		if n := pendingOwner(rec.OwnerDecisions); n > 0 {
			decisions = Plural(n, "decision") + " below"
		}
		fmt.Fprintf(&b, "To continue: the owner answers %s, then %s with `--owner-ruled <text-or-file>` carrying the ruling.\n\n", decisions, again)
	case runstore.HaltRunCap, runstore.HaltNoCap:
		if rec.Budget != nil && h.Reason == runstore.HaltNoCap {
			fmt.Fprintf(&b, "To continue: an admin sets the missing cap with `fugaro budget set`, then %s.\n\n", again)
			break
		}
		fmt.Fprintf(&b, "To continue: %s, then %s.\n\n", raiseAdvice(rec, policy.KeyPerRunUSD, "`budget.per_run_usd`", "`budget.per_run_usd`"), again)
	default:
		fmt.Fprintf(&b, "To continue: once the limit that halted this run is lifted, %s.\n\n", again)
	}
	return b.String()
}

// raiseAdvice says where to raise a limit, by the layer that set it: a value
// on the run's own branch can only tighten the ceiling and the default
// branch's file, so raising it there changes nothing.
//
// yamlName and nodeName are the key's spelling in each place it can live, and
// they are not always the same one: the token cap is agent.max_run_tokens in
// fugaro.yaml, but a member of the budget block in the project config and in
// the published policy node (localcfg.Config.Budget, projectpolicy.Budget),
// where it is budget.max_run_tokens. Naming the fugaro.yaml spelling for a
// limit a budget block set sends the operator to a key that does not exist
// there — the same reason the dollar caps already name budget.*_usd.
func raiseAdvice(rec *runstore.Record, key, yamlName, nodeName string) string {
	src := ""
	if rec.Policy != nil {
		src = rec.Policy.Sources[key]
	}
	switch src {
	case policy.SourceCeiling:
		return fmt.Sprintf("raise %s in the project config and run `fugaro update` (a raise in any fugaro.yaml is ignored: it can only tighten the ceiling)", nodeName)
	case policy.SourcePolicy:
		return fmt.Sprintf("raise %s in the project's policy at %s (a raise in any fugaro.yaml is ignored: it can only tighten the ceiling)", nodeName, projectpolicy.PathShared())
	case policy.SourceDefaultBranch:
		return fmt.Sprintf("merge a change to %s in `fugaro.yaml` on the default branch (a raise on the run's own branch is ignored)", yamlName)
	case policy.SourceBranch:
		return fmt.Sprintf("raise %s in `fugaro.yaml` on this run's branch (it cannot exceed the project config's ceiling or the default branch's value)", yamlName)
	case policy.SourceChain:
		// The figure is the chain's, and a chain's limit is the root launch's
		// own number, which lives in that run's stored task and nowhere else
		// (D1046): it is not in any fugaro.yaml this run could write, and a
		// launch can only tighten what a chain has left (D1052). Raising it is
		// the L9 rewrite of the root's task, with the reason recorded — the
		// one supported path, which is why this advice names the run rather
		// than a file.
		return fmt.Sprintf("raise %s in the run that began this chain (the chain's limit is the root launch's figure, and no fugaro.yaml and no later launch can raise it)", yamlName)
	}
	if key == policy.KeyPerRunUSD {
		return fmt.Sprintf("raise %s in the project config and run `fugaro update`", nodeName)
	}
	return fmt.Sprintf("raise %s in `fugaro.yaml`", yamlName)
}

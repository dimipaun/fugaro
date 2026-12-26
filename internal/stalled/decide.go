// Package stalled decides what happens to a stalled pull request: run the
// follow-up that pushes it forward, land it as it is, or stop and say what a
// person has to change (docs/stalled-pr-follow-up spec points 1 to 5, D3620 to
// D3624).
//
// It decides and does nothing else. It reads no store, asks no provider,
// launches no run and takes no clock: a caller gathers the pull request's runs
// and hands them here (SF4), so the daemon and a session that does it by hand
// reach the same answer from the same facts, and the decision can be tested
// with no cloud, no repository and no waiting period.
//
// The caller reads the five-state word, not this rule: it is asked about a
// pull request that is stalled — no run going, no pause standing, not ready
// (CLAUDE.md) — and never about one a run is on or one the orchestrator will
// resume.
package stalled

import (
	"slices"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// Kind is which of the three the decision is.
type Kind string

const (
	// Launch files the follow-up run: the pull request is stalled and nothing
	// about its runs stops it. The launch itself is the caller's — its title,
	// its budget and its `--pr` — and never this rule's.
	Launch Kind = "launch"
	// Land merges the pull request as it is, with its leftovers filed as
	// follow-ups (D3624, and the `landing` rule's D1245 gate).
	Land Kind = "land"
	// Stop acts on nothing and names what a person has to do.
	Stop Kind = "stop"
)

// Reason is why the decision is the one it is: a closed code, never a sentence,
// so that a print and the orchestrator document show the same word for the same
// answer (SF5).
type Reason string

const (
	// ReasonStalled is the launch's reason: the pull request is stalled and
	// nothing in its runs stops a follow-up.
	ReasonStalled Reason = "stalled"
	// ReasonVerifiedAndShipped is the landing's evidence: the last run left
	// the final commit verified and its review shipped, so what is left is
	// follow-ups rather than another pass.
	ReasonVerifiedAndShipped Reason = "verified_and_shipped"
	// ReasonNoRun is a pull request with no attempt of ours on it — a review
	// run read it, or the runs are gone. There is nothing to follow up, and
	// nothing this rule may land.
	ReasonNoRun Reason = "no_run"
	// ReasonNeedsAPerson is a class whose fix is the person's before a run
	// could end any differently, so a follow-up would only repeat it (spec
	// point 3, D3623).
	ReasonNeedsAPerson Reason = "needs_a_person"
	// ReasonSameClass is the same class on the last two attempts: the retry
	// already showed the failure repeats, and a third pass would repeat it
	// again (spec point 4, D3623).
	ReasonSameClass Reason = "same_class"
	// ReasonAttemptsSpent is MaxAttempts runs already spent on this pull
	// request.
	ReasonAttemptsSpent Reason = "attempts_spent"
	// ReasonSecurityPath is a landing the security path holds for a person:
	// the evidence is complete and only the person's word may merge it (spec
	// point 6, D3624).
	ReasonSecurityPath Reason = "security_path"
	// ReasonKeptDraft is a pull request the owner asked to keep a draft
	// (`--draft`): the run ended as asked, so there is nothing to follow up.
	ReasonKeptDraft Reason = "kept_draft"
	// ReasonUpstream is a landing held because an upstream is still open, or
	// merged and its prerelease not yet replaced (D4943). It is a wait, not a
	// stop to record: the caller looks again later.
	ReasonUpstream Reason = "upstream_pending"
)

// MaxAttempts is how many runs one pull request is given: the run that left it
// stalled and one automatic follow-up, the number an approval already covers
// (D3622, orchestrator.ApprovalAttempts). A third is a person's.
const MaxAttempts = 2

// Setting is the one thing a person changes for a class to stop happening: the
// settings key where a class names one, and otherwise the thing itself — a
// credential, the budget, the published policy. It is a name and never a
// sentence or a command: a print puts the class and this beside each other
// (SF5).
type Setting string

const (
	// SettingVerifyTimeout is the workflow's own verify budget. The night's
	// own stall was three verify steps spending it over a suite that had no
	// failing test in it (F65), and a retry on the same pull request spends
	// it again.
	SettingVerifyTimeout Setting = "workflows.*.timeouts.verify"
	// SettingStageTimeout is the workflow's own per-stage budget: the bound a
	// stage that ran out of time names.
	SettingStageTimeout Setting = "workflows.*.timeouts.stage"
	// SettingTotalTimeout is the run's whole time budget.
	SettingTotalTimeout Setting = "workflows.*.timeouts.total"
	// SettingCredential is not a setting but the thing to repair: a class
	// that ran out of credential sources names the credential, whose fix is
	// the runbook's (docs/credentials-service/runbook.md §4).
	SettingCredential Setting = "credentials"
	// SettingBudget is the project's budget — its caps, and the kill switch
	// beside them, which `fugaro budget show` names (the credentials runbook,
	// §7).
	SettingBudget Setting = "budget"
	// SettingPolicy is the project's published policy, the document a
	// governance refusal read and refused.
	SettingPolicy Setting = "policy"
)

// The three class names this rule reads by name. SF1 of
// docs/stalled-pr-follow-up adds them to internal/failure —
// failure.VerifyTimeout, StageTimeout and NoCredential, each with the
// vocabulary's own row and the schema's enum, which the closure test there
// requires together — and until that task lands this build has no constant to
// read them from. They are spelled here, once, as the record itself writes
// them, so that the values this rule answers on are the values a run records.
//
// A class with no name here is still read: the same-class rule below is asked
// of whatever two runs carry, and a class this rule cannot name is one it stops
// on without a setting, which is the honest answer for a cause nobody has
// written a knob for yet.
const (
	classVerifyTimeout failure.Class = "verify_timeout"
	classStageTimeout  failure.Class = "stage_timeout"
	classNoCredential  failure.Class = "no_credential"
)

// needsAPerson is every class whose fix a person owes before a run could end
// any differently, and it is spec point 3's list: a missing credential, a
// budget cap, a policy refusal — and the two ways a person stops a run
// themselves, the kill switch and a cancel, which a follow-up must not undo by
// starting the run again. A failed preflight (docs/preflight/spec.md) and a job
// that lacks what the tests need (docs/fatal-environment/spec.md) join them: a
// follow-up would meet the same environment.
//
// Until SF1 lands, the class a missing credential's halt carries is
// halted_credential and not no_credential (internal/failure's own table), so
// both are named here: the vocabulary of the records this build reads and the
// one it is about to read.
var needsAPerson = []failure.Class{
	classNoCredential,
	failure.NoClaudeToken,
	failure.HaltedCredential,
	failure.HaltedBudget,
	failure.HaltedGovernance,
	failure.HaltedKillSwitch,
	failure.Cancelled,
	failure.PreflightFailed,
	failure.Environment,
}

// settings is the one thing a person changes for a class to stop happening.
// It is why the rule stops at the second identical failure rather than handing
// a person a pull request and no idea what to do with it.
var settings = map[failure.Class]Setting{
	classVerifyTimeout:          SettingVerifyTimeout,
	classStageTimeout:           SettingStageTimeout,
	classNoCredential:           SettingCredential,
	failure.NoClaudeToken:       SettingCredential,
	failure.TimeBudgetExhausted: SettingTotalTimeout,
	failure.HaltedCredential:    SettingCredential,
	failure.HaltedBudget:        SettingBudget,
	failure.HaltedGovernance:    SettingPolicy,
	failure.HaltedKillSwitch:    SettingBudget,
}

// settingOf is the setting that class names, and none where it names one this
// build does not know.
func settingOf(class failure.Class) Setting { return settings[class] }

// Decision is what the rule answered, and the whole of it: the kind, the reason
// behind it, and — for a stop — the class and the setting a person acts on.
type Decision struct {
	Kind   Kind
	Reason Reason
	// Class is the failure class the stop names: the last attempt's, or the
	// one the last two attempts share. Empty for a landing, for a stop that
	// names no class, and for every launch.
	Class failure.Class
	// Setting is what a person changes for Class to stop happening. Empty
	// where the class names none: a stop never names a setting that does not
	// exist.
	Setting Setting
}

// PR is the pull request the decision is about: its runs, oldest first, and
// the one fact that belongs to the pull request rather than to any of them.
type PR struct {
	// Runs are the pull request's runs, oldest first. A review run belongs
	// here too and is not an attempt (Run.Outcome).
	Runs []Run
	// SecurityPath is whether the pull request's own changed paths are a
	// security path, as the path classifier answers them over the whole diff
	// — the read the R3 gate makes (internal/orchestrator/escalate_merge.go,
	// sensitivity.Classify over the host's paths).
	//
	// It is the pull request's fact and never one run's: a pull request is
	// landed whole, so the head a landing would merge carries every path its
	// runs ever changed, and a last run that only touched tests would answer
	// for a smaller change than the one the merge takes (D3624, spec point 6).
	SecurityPath bool
	// UpstreamOpen and Unbumped are the upstreams (`owner/name#N`) not yet
	// merged, and merged with no release bump. Either one holds a landing.
	UpstreamOpen []string
	Unbumped     []string
}

// Run is one run of the pull request, as this rule reads it: the four facts a
// record carries that decide a follow-up.
//
// It is a row and not the record, because the rule reads no field it is not
// given and a record reaches it with a store's weight behind it (the reason
// internal/failure is a package of its own).
type Run struct {
	// Class is the run's failure_class: why it did not end succeeded, which
	// is what "the same failure twice" is read on. Empty is a run that names
	// no class, and it is never one class of two.
	Class failure.Class
	// Outcome is the state the run left the pull request in, in runstore's
	// own words. A review and a release_pending bump try push nothing, so
	// neither is an attempt (Attempt). An outcome this build does not know is
	// an attempt, so a word from a newer build can never be a way around the
	// allowance.
	Outcome runstore.Outcome
	// Verified is whether the run left the pull request's final commit
	// verified — failure.ClassForVerify answering with no class at all.
	Verified bool
	// Verdict is the run's deciding review verdict (runstore.VerdictShip
	// when the review shipped).
	Verdict string
	// DraftOnRequest is the record's draft_on_request: the run left the pull
	// request a draft because it was asked to.
	DraftOnRequest bool
	// ReleaseBump is whether the run's task carried release_bump.
	ReleaseBump bool
}

// Decide is the rule: the pull request and what to do about it.
//
// The order the clauses are tried in is part of the rule, the way the ladder's
// outcomes are ordered (internal/orchestrator's triage): the class a person has
// to clear, then the landing, then the class that repeated, then the allowance,
// and only then the follow-up. So a pull request whose work is done is landed
// however many runs it took to get there, a class only a person can clear stops
// the follow-up whatever else the runs say, and a follow-up is launched only
// for a pull request with something left to try.
func Decide(pr PR) Decision {
	attempts := attemptsOf(pr.Runs)
	if len(attempts) == 0 {
		return stop(ReasonNoRun, "", "")
	}
	last := attempts[len(attempts)-1]
	// newest may be a bump run: it spends no attempt, but it moved the head.
	newest := newestPush(pr.Runs)
	if last.DraftOnRequest || newest.DraftOnRequest {
		return stop(ReasonKeptDraft, "", "")
	}
	if slices.Contains(needsAPerson, last.Class) {
		return stop(ReasonNeedsAPerson, last.Class, settingOf(last.Class))
	}
	if slices.Contains(needsAPerson, newest.Class) {
		return stop(ReasonNeedsAPerson, newest.Class, settingOf(newest.Class))
	}
	if newest.Verified && newest.Verdict == runstore.VerdictShip {
		if len(pr.UpstreamOpen)+len(pr.Unbumped) > 0 {
			return stop(ReasonUpstream, "", "")
		}
		if pr.SecurityPath {
			return stop(ReasonSecurityPath, "", "")
		}
		return Decision{Kind: Land, Reason: ReasonVerifiedAndShipped}
	}
	if len(attempts) >= MaxAttempts {
		previous := attempts[len(attempts)-2]
		if last.Class != "" && last.Class == previous.Class {
			return stop(ReasonSameClass, last.Class, settingOf(last.Class))
		}
		return stop(ReasonAttemptsSpent, last.Class, settingOf(last.Class))
	}
	return Decision{Kind: Launch, Reason: ReasonStalled}
}

// Attempt is whether the run spends the pull request's allowance: a review run
// pushes nothing, and a bump try only replaces a prerelease pin (D4945).
func (r Run) Attempt() bool {
	return r.Outcome != runstore.OutcomeReviewed && r.Outcome != runstore.OutcomeReleasePending && !r.ReleaseBump
}

// attemptsOf is the runs that stand as attempts at the pull request.
func attemptsOf(runs []Run) []Run {
	attempts := make([]Run, 0, len(runs))
	for _, run := range runs {
		if !run.Attempt() {
			continue
		}
		attempts = append(attempts, run)
	}
	return attempts
}

// newestPush is the newest run that could have pushed to the pull request: a
// review and a bump that found no release push nothing.
func newestPush(runs []Run) Run {
	for _, run := range slices.Backward(runs) {
		if run.Outcome != runstore.OutcomeReviewed && run.Outcome != runstore.OutcomeReleasePending {
			return run
		}
	}
	return Run{}
}

// stop is the one decision that acts on nothing.
func stop(reason Reason, class failure.Class, setting Setting) Decision {
	return Decision{Kind: Stop, Reason: reason, Class: class, Setting: setting}
}

package orchestrator

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// LandVerdict is what the landing gates say about a pull request.
type LandVerdict string

const (
	LandNow         LandVerdict = "land"
	LandWait        LandVerdict = "wait"
	LandNeedsReview LandVerdict = "needs-review"
	LandConflicted  LandVerdict = "conflict"
	LandNeedsPerson LandVerdict = "needs-person"
)

// LandFacts is everything the landing gates decide on. A zero or unknown member
// never lands.
type LandFacts struct {
	Now time.Time
	// Running is that the orchestrator may act: its kill switch is off, no
	// question pauses the project and no hold is on it. Leave it false where one of
	// them cannot be read.
	Running bool

	// State is the node that carries the item, and Cross the phases of what its
	// dependencies name in other nodes.
	State  State
	ItemID string
	Cross  crossPhases

	// Policy is what the published policy node says (Policy.Landing). Empty is
	// manual. The local file never counts.
	Policy projectpolicy.LandingPolicy

	// RunID is the run whose work would land, as its intent names it: the item's
	// newest one that is no review, judge or landing and was not abandoned. The rest
	// of this group is from its record. TestsPassed is runner.VerifiedAt at
	// PushedHead, and PushedAt any time at or after the push.
	RunID       string
	Outcome     runstore.Outcome
	PushedHead  string
	PushedAt    time.Time
	TestsPassed bool
	// NoOpenMajor says the run's findings were read and none left open is critical
	// or high. Only a landing the judge picked asks.
	NoOpenMajor bool
	// HeadReviewed says the run's last review round read PushedHead and answered: an
	// unread round leaves no finding either. Only a landing the judge picked asks.
	HeadReviewed bool

	// Read and ReadErr are LandRead's answer, asked for at PushedHead.
	Read    gitprov.LandRead
	ReadErr error
	// Authors are the host accounts Fugaro opens pull requests as.
	Authors []string

	// RepoSecurity is the security: block of fugaro.yaml at Read.BaseSHA, and
	// Layer the project's published layer; nil is "writes none". SecurityRead
	// says both were read. A fugaro.yaml the host cannot confirm is missing, as
	// on Bitbucket, was not read.
	RepoSecurity *config.Security
	Layer        *config.ProjectRepos
	SecurityRead bool
	// Rigor is the level of the change: what fugaro.yaml at Read.BaseSHA and the
	// project's layer say for Read.Paths, which the run's record may only raise.
	// Empty where one of the two could not be read.
	Rigor rigor.Rigor

	// Review is the signed review, nil for none.
	Review *LandReview

	// Judged is the judge's own word to land, nil for none, and JudgeErr why the
	// one that was picked does not count.
	Judged   *LandJudged
	JudgeErr error
}

// LandReview is a separate review whose signature was verified for the run, the
// repository, the pull request and the digest of the task the daemon wrote
// (ReviewAsk). Never fill it from a run record.
type LandReview struct {
	RunID   string
	HeadSHA string
	Base    string
	// Verdict is the artifact's own word; only runstore.VerdictShip lands.
	Verdict string
	// Clean is that it lists no blocker and no major issue, which a ship may.
	Clean bool
	// Issues are its findings in the reviewer's words, which are untrusted.
	Issues []string
}

// LandGate decides whether a pull request may land now (D4974, D4980), with one
// reason that tells a person what to do. It reads no clock and asks nobody. The
// answer holds for Read's head and base only.
func LandGate(f LandFacts) (LandVerdict, string) {
	pr := f.Read.PR
	item, ok := f.State.Item(f.ItemID)
	switch {
	case !ok:
		return LandNeedsPerson, "The orchestrator has no record of this item: merge its pull request by hand."
	case item.Phase != PhaseReview:
		return LandWait, "The item is not in review, so there is nothing to land yet."
	case f.State.Holds(item.ID):
		return LandWait, "The item is paused: release it to let it land."
	case !f.Running:
		return LandWait, "The orchestrator is switched off or paused: turn it on to let this land."
	case pr.Number <= 0:
		return LandWait, "The pull request could not be read from its host; it will be asked again."
	// A fork's read also ends in an error, and that one never passes.
	case f.Read.Fork:
		return LandNeedsPerson, "The pull request comes from a fork: review it and merge it by hand."
	case pr.State != gitprov.PROpen:
		return LandWait, "The pull request is not open; the item moves on by itself."
	}

	if v, why := landIsTheRuns(f, item); v != "" {
		return v, why
	}

	switch {
	case errors.Is(f.ReadErr, gitprov.ErrChecksPermission):
		return LandNeedsPerson, "Fugaro may not read this repository's checks: run `fugaro doctor --check-github-app`, then grant what it names."
	case f.ReadErr != nil:
		return LandWait, "The pull request could not be read in full from its host; it will be asked again."
	}
	switch f.Read.Conflict {
	case gitprov.LandConflictNone:
	case gitprov.LandConflictFound:
		return LandConflicted, "The pull request conflicts with " + clip(pr.Base) + ": rebase it."
	default:
		return LandWait, "The host has not said yet whether the pull request conflicts with its base."
	}
	if waits := landUpstreams(f, item); len(waits) > 0 {
		return LandWait, "It waits for " + clip(waits[0]) + " to be merged and released."
	}
	unreported := ""
	switch f.Read.Reviews {
	case gitprov.LandReviewsNoneMissing:
	case gitprov.LandReviewsNotReported:
		unreported = " The host did not report its required reviews."
	case gitprov.LandReviewsMissing:
		return LandNeedsPerson, "The host requires a review that is missing: approve the pull request there."
	case gitprov.LandReviewsChangesRequested:
		return LandNeedsPerson, "A reviewer asked for changes: settle that review on the pull request."
	default:
		return LandWait, "The host's required reviews are not known yet; they will be asked for again."
	}
	if v, why := landChecks(f); v != "" {
		return v, why
	}
	if item.SplitFrom != "" && (item.Land == nil || item.Land.By == "" || item.Land.HeadSHA != pr.HeadSHA) && outsideSplit(f.State, item, f.Read) {
		return LandNeedsPerson, "This piece changes files outside the task it was split from: say it may land, or merge it by hand."
	}
	if f.Outcome != runstore.OutcomeReady {
		if v, why := landJudgedGates(f, item); v != "" {
			return v, why
		}
	}

	word := item.Land != nil && item.Land.By != "" && item.Land.HeadSHA == pr.HeadSHA
	// Under every policy, and before a review is paid for (D2037, D5461).
	what, asks := personReads(f)
	if asks && !word {
		say := "fugaro orchestrator land"
		// A cut name would make a command that fails.
		if len(item.ID) <= 40 {
			say += " " + item.ID
		}
		return LandNeedsPerson, what + ": read it, then run `" + say + "`."
	}
	// A person's word asks for no review, so one that does not pass does not
	// overrule it (D4980).
	said := word && (asks || landsByHand(f.Policy))
	reviewed := !said && f.Review != nil && f.Review.HeadSHA == pr.HeadSHA && f.Review.Base == pr.Base && launchedReview(f.State, item.ID, f.Review.RunID)
	if reviewed && f.Review.Verdict != runstore.VerdictShip {
		return LandNeedsPerson, "The separate review asks for changes: read it, then fix or merge the pull request by hand."
	}
	if reviewed && !f.Review.Clean {
		return LandNeedsPerson, "The separate review says ship but lists a blocker or major issue: read it, then fix or merge by hand."
	}
	signed := false
	switch {
	case said, f.Policy == projectpolicy.LandingInJob:
	case f.Policy == projectpolicy.LandingSignedSensitive:
		signed = touchesSecurity(f)
	case f.Policy == projectpolicy.LandingSignedAll:
		signed = true
	case item.Land == nil || item.Land.By == "":
		return LandNeedsPerson, "Ready: the landing policy is manual, so a person says when it lands." + unreported
	default:
		return LandNeedsPerson, "The word to land was for an older commit: look at the new one and say it again."
	}
	if signed && !reviewed {
		return LandNeedsReview, "It lands once a separate signed review of this commit passes." + unreported
	}
	return LandNow, "Every landing gate passed." + unreported
}

// landUpstreams is what the item waits for.
func landUpstreams(f LandFacts, item WorkItem) []string {
	open, unbumped := upstreamHolds(f.State, item)
	waits := slices.Concat(open, unbumped, unmetDependencies(f.State, f.Cross, item))
	// A run may start on an upstream still in review; a landing needs it landed.
	for _, id := range item.Upstreams() {
		if up, ok := f.State.Item(id); !ok || up.Phase != PhaseDone {
			waits = append(waits, id)
		}
	}
	return waits
}

// landIsTheRuns answers "" where the pull request is the one the item's run left
// ready, still at the commit and the base it had then. Branch and base come from
// the daemon's own state, because a record is the job's to forge (F25).
func landIsTheRuns(f LandFacts, item WorkItem) (LandVerdict, string) {
	pr := f.Read.PR
	i := slices.IndexFunc(f.State.Intents, func(it Intent) bool {
		return f.RunID != "" && it.RunID == f.RunID && IntentItem(it.ID) == item.ID && !it.Judges() && it.Kind != IntentLand
	})
	if i < 0 {
		return LandNeedsPerson, "The orchestrator did not start the run behind this pull request: merge it by hand."
	}
	it := f.State.Intents[i]
	it.Base = openedOn(f.State, it)
	if why := notTheItems(f, item, it); why != "" {
		return LandNeedsPerson, why
	}
	// A later run may have left a finding the named one knows nothing of. An
	// abandoned one never started.
	stale := slices.ContainsFunc(f.State.Intents, func(later Intent) bool {
		return IntentItem(later.ID) == item.ID && !later.Judges() && later.Kind != IntentLand &&
			later.Outcome != OutcomeAbandoned && IntentAttempt(later.ID) > IntentAttempt(it.ID)
	})
	moving := slices.ContainsFunc(f.State.Intents, func(it Intent) bool {
		return IntentItem(it.ID) == item.ID && it.Outcome == "" && !it.Judges() && it.Kind != IntentLand
	})
	switch {
	case moving:
		return LandWait, "A run is still going on this pull request."
	case stale:
		return LandNeedsPerson, "A later run worked on this pull request: read how it ended, then merge it by hand."
	case f.Outcome == "":
		return LandWait, "The run's record does not say yet how it ended."
	case f.Outcome == runstore.OutcomeReleasePending:
		return LandWait, "It waits for an upstream's release."
	case landsOnJudge(f, item), f.ReadErr != nil && pickedToLand(f.State, item):
		// The judge's word stands in for the outcome, and for nothing else. It is
		// not asked for while the host cannot be read, which never lands.
	case f.Outcome != runstore.OutcomeReady && f.JudgeErr != nil:
		return LandNeedsPerson, "The judge's word to land does not count (" + safetext.Clip(reviewCause(f.JudgeErr), 60) + "): merge it by hand."
	case f.Outcome != runstore.OutcomeReady || pr.Draft:
		return LandNeedsPerson, "The pull request is a draft or was not left ready: finish it, or merge it by hand."
	}
	switch {
	case pr.HeadSHA == "" && f.ReadErr != nil:
		return LandWait, "The pull request's commit could not be read from its host; it will be asked again."
	case f.PushedHead == "" || f.PushedHead != pr.HeadSHA:
		return LandNeedsPerson, "The pull request is not at the commit its run pushed: review the new commits and merge it by hand."
	}
	return "", ""
}

// notTheItems is why the pull request is not the one that it, a run of item,
// works on, and "" where it is.
func notTheItems(f LandFacts, item WorkItem, it Intent) string {
	pr := f.Read.PR
	made, named := task.BranchRunID(pr.SourceBranch)
	known := slices.Contains(f.Authors, pr.AuthorID) && pr.AuthorID != "" ||
		slices.Contains(f.Authors, f.Read.AuthorUUID) && f.Read.AuthorUUID != ""
	switch {
	case f.Read.Fork:
		return "The pull request comes from a fork: review it and merge it by hand."
	case !known:
		return "Fugaro did not open this pull request: review it and merge it by hand."
	case it.PR > 0 && it.PR != pr.Number,
		!named || it.PR != pr.Number && !slices.Contains(runIDsOf(f.State, item), made):
		return "The pull request is not from this item's branch: check it and merge it by hand."
	case it.Base == "":
		return "Fugaro has no record of the base branch it was opened on: check the base and merge it by hand."
	case it.Base != pr.Base:
		return "It now targets " + clip(pr.Base) + ", not " + clip(it.Base) + ": move it back, or merge it by hand."
	}
	return ""
}

// noCheckWait is how long after a push "no check reported" counts (D5462).
const noCheckWait = 10 * time.Minute

// landChecks answers "" where the host's checks, or the run's own recorded pass
// where the repository has none (D4974), let the pull request land.
func landChecks(f LandFacts) (LandVerdict, string) {
	// Checks take a moment to appear after a push.
	known := !f.PushedAt.IsZero()
	settled := known && f.Now.Sub(f.PushedAt) >= noCheckWait
	switch f.Read.Checks {
	case gitprov.LandChecksPass:
		if known && !settled {
			return LandWait, "The run has just pushed: another check may still start."
		}
		return "", ""
	case gitprov.LandChecksFail:
		return LandNeedsPerson, "A check fails on the pull request: fix it, or run it again."
	case gitprov.LandChecksPending:
		switch {
		case f.Read.ChecksMoving:
			return LandWait, "The pull request's checks are still running."
		case known && !settled:
			return LandWait, "The run has just pushed: its checks may still start."
		}
		return LandNeedsPerson, "No check passed and none is running (skipped, or held for approval): start the checks."
	case gitprov.LandChecksNone:
		switch {
		case !known:
			return LandNeedsPerson, "No check is reported, and the time of the push is unknown: check it and merge it by hand."
		case !settled:
			return LandWait, "The run has just pushed: its checks may still start."
		case !f.Read.BaseWithoutChecks:
			return LandNeedsPerson, "No check ran here, though the base branch has checks: start them on the pull request."
		case !f.TestsPassed:
			return LandNeedsPerson, "No check is reported and the run recorded no passing tests: test it and merge it by hand."
		}
		return "", ""
	}
	return LandWait, "The pull request's checks could not be read; they will be asked for again."
}

// launchedReview reports whether the daemon launched runID to review the item.
func launchedReview(s State, itemID, runID string) bool {
	return runID != "" && slices.ContainsFunc(s.Intents, func(it Intent) bool {
		return it.RunID == runID && it.Kind == IntentReview && IntentItem(it.ID) == itemID
	})
}

// personReads is why only a person may land the change, in words: a critical task
// (D2037), or a path (D5461). A rigor that could not be read counts as critical. A
// path no row can be held against counts, and so does a list of paths that the
// host may have cut.
func personReads(f LandFacts) (what string, asks bool) {
	switch f.Rigor {
	case rigor.Critical:
		return "Its rigor is critical", true
	case "":
		return "Its rigor could not be read", true
	}
	if !f.Read.PathsComplete || len(f.Read.Paths) == 0 {
		return "The host may not have listed every changed file", true
	}
	for _, p := range f.Read.Paths {
		if !sensitivity.CleanRelative(p) {
			return "No rule can be matched against the name of " + clipPath(p), true
		}
		if len(sensitivity.Match([]string{p}, sensitivity.MergeFloor())) > 0 {
			return "It changes " + clipPath(p), true
		}
	}
	return "", false
}

// touchesSecurity reports whether the change holds a security path, or may: a
// path or a row that cannot be matched counts as one.
func touchesSecurity(f LandFacts) bool {
	if !f.SecurityRead {
		return true
	}
	// The rows are joined, not merged by name as a run's are: a row that shares
	// its name with one of Fugaro's would be dropped there.
	rows := slices.Concat(config.SecurityPatterns(nil, nil).List().Patterns(), sensitivity.MergeFloor())
	if f.Layer != nil && f.Layer.Security != nil {
		if f.Layer.Security.AlwaysLevel3 {
			return true
		}
		rows = append(rows, f.Layer.Security.Patterns...)
	}
	if f.RepoSecurity != nil {
		rows = append(rows, f.RepoSecurity.Patterns...)
	}
	if slices.ContainsFunc(rows, func(r sensitivity.Pattern) bool { return r.Validate() != "" }) {
		return true
	}
	return f.Read.Touches(func(paths []string) bool {
		// Match skips a path it cannot place, so each is tried against a row
		// that takes every other one.
		unplaced := slices.ContainsFunc(paths, func(p string) bool {
			return len(sensitivity.Match([]string{p}, []sensitivity.Pattern{{Match: "**"}})) == 0
		})
		return len(paths) == 0 || unplaced || len(sensitivity.Match(paths, rows)) > 0
	})
}

// clipPath keeps the end of a path, which names the file.
func clipPath(p string) string {
	p = strings.TrimSpace(safetext.OneLine(p))
	if r := []rune(p); len(r) > 40 {
		return "…" + string(r[len(r)-39:])
	}
	return p
}

// clip keeps a name from the host short enough for a one-line reason.
func clip(name string) string {
	name = strings.TrimSpace(safetext.OneLine(name))
	if r := []rune(name); len(r) > 30 {
		return string(r[:29]) + "…"
	}
	return name
}

package runner

import (
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/verify"
)

// latestVerifiedTest returns the last clean-tree test on sha that verified the
// whole run (TV2, docs/in-run-targeted-verify): a record of scope since
// measured only the change since the last passing verify, and one of scope
// failed only the tests that failed on an earlier commit, so neither is an
// answer to "tests passed on the final commit" — nowhere a run says a commit is
// verified, or reads how its suite went, does such a record count. A record of
// scope run, one of scope retry and one with no scope — written before the
// scopes existed — all stand for the whole change: run is the whole selection
// measured on sha, and retry is a rerun of a whole-change verification's
// failures on that same commit, which leaves them the only tests unaccounted
// for — a rerun of a `since` or `failed` record keeps that scope instead
// (internal/verify.Run). A picked record is skipped whatever its scope says
// (R5, F5): the agent narrowed it to the shards it named, so it measured the
// selection it chose rather than the whole change. An incomplete one is skipped
// too: a rerun counts when the test it follows finished. Those rules are a pass's:
// any test that failed on a clean tree is its commit's latest, so an older pass
// never hides a newer failure. The run's own last verify
// leaves one on the commit it ships (finalVerify, gate.go); a report run's step
// leaves one on the commit its step made (digest.go, reports_commit.go).
//
// A `since` record counts too when passing records chain from it, base by base,
// to one that measured the whole change (D3503, TV6): the run's verifies of a
// change that reaches most of the tree measure nearly the whole selection, and
// a commit whose records cover it needs no verify of its own. recordChain is
// the rule.
//
// base is the base branch commit bootstrap froze: a chain ends only at a
// record measured from it (recordChain), and an empty base ends none.
//
// The records it is given are the runner's own (R8, D3980), this run's or ones
// inherited from an earlier run's stored record (inheritVerifies), which is
// only as sound as that store (D5145). A file in the state directory never is one.
func latestVerifiedTest(records []verify.Record, sha, base string) *verify.Record {
	var latest *verify.Record
	for i := range records {
		r := &records[i]
		if r.Kind != verify.KindTest || r.HeadSHA != sha || !r.CleanTree {
			continue
		}
		if r.Good() && r.Incomplete != "" {
			continue
		}
		switch {
		case !r.Good():
		case r.Picked:
			continue
		case r.Scope == verify.ScopeFailed:
			// The tests that failed alone: clearing them leaves the rest of
			// the change unmeasured.
			continue
		case r.TestSelection != nil && r.TestSelection.Covered:
		case r.TestSelection != nil && !r.TestSelection.End:
			// A loop selection is less than the last verify's, whatever its
			// scope says.
			continue
		case r.Scope == verify.ScopeSince:
			if recordChain(records, r, base) == nil {
				continue
			}
		}
		latest = r
	}
	return latest
}

// recordChain is the chain that makes the commit r ran on verified, r first and
// then the record each link names as its base, ending at one that measured the
// whole change — or nil when no chain does, which is when a run's last verify
// still has to run (D3503, TV6).
//
// A link is a test that passed on a clean tree, was not picked or incomplete,
// and did not run the failures alone: whatever a record measures, one that failed or that the
// agent narrowed stands for nothing but itself. Every link must carry the same
// scope filter as the chain's head: two verifies scoped differently did not run
// the same tests, so the older one cannot vouch for the newer one's remainder.
//
// The chain ends at a record that measured the whole change — scope `run`,
// scope `retry` (a rerun of a whole-change verify's failures), one written
// before the scopes existed, or a `since` record measured from base, the commit
// bootstrap froze. A `since` record with no base_sha says nothing about what it
// measured, one with another base measured from wherever the branch had moved
// to, and an empty base freezes nothing: each breaks the chain and the run's
// last verify runs (TV6, F7).
func recordChain(records []verify.Record, r *verify.Record, base string) []verify.Record {
	if !linkRecord(*r) {
		return nil
	}
	chain := []verify.Record{*r}
	seen := map[string]bool{r.HeadSHA: true}
	for {
		last := chain[len(chain)-1]
		if wholeChangeRecord(last, base) {
			return chain
		}
		if last.BaseSHA == nil || seen[*last.BaseSHA] {
			return nil
		}
		from := *last.BaseSHA
		seen[from] = true
		next := newestLink(records, from, r.ScopeFilter)
		if next == nil {
			return nil
		}
		chain = append(chain, *next)
	}
}

// verifiedChainOn is the chain of the records given that verifies head, or
// nil when none does: what finalVerify reads before it decides it has a verify
// left to run (D3503, TV6). A passing record is required: one that failed on
// the head is exactly what the run's last verify is there to re-run.
func verifiedChainOn(records []verify.Record, head, base string) []verify.Record {
	rec := latestVerifiedTest(records, head, base)
	if rec == nil || !rec.Good() {
		return nil
	}
	return recordChain(records, rec, base)
}

// failedTest says whether a record is a test that failed on its commit: on a
// clean tree, whatever it measured.
func failedTest(r verify.Record) bool {
	return r.Kind == verify.KindTest && !r.Good() && r.CleanTree
}

// linkRecord says whether a record can be a link of a chain (recordChain).
func linkRecord(r verify.Record) bool {
	return r.Kind == verify.KindTest && r.Good() && r.CleanTree && !r.Picked && r.Incomplete == "" &&
		r.HeadSHA != "" && r.Scope != verify.ScopeFailed && !selfBased(r) &&
		// A selected record ran its files, never the whole change (D5006).
		r.TestSelection == nil
}

// selfBased says whether a `since` record measured from its own head: an empty
// selection that passes whatever the tree holds, which is what a forged base
// buys (F19).
func selfBased(r verify.Record) bool {
	return r.Scope == verify.ScopeSince && r.BaseSHA != nil && *r.BaseSHA == r.HeadSHA
}

// wholeChangeRecord says whether a record measured the whole change against the
// base branch on its own: the end of a chain (recordChain).
func wholeChangeRecord(r verify.Record, base string) bool {
	if r.Scope != verify.ScopeSince {
		// run, retry, and the scopes written before they existed.
		return true
	}
	// A `since` verify measured the change since the commit it was handed, and
	// the whole change only when that is the frozen base (F7).
	return base != "" && r.BaseSHA != nil && *r.BaseSHA == base
}

// newestLink is the newest record that can be the link whose commit is sha: the
// same launch scope as the chain's head, in the shape of a link (linkRecord).
// A commit verified by several records is verified by the newest of them, and by
// none that a newer test failed on.
func newestLink(records []verify.Record, sha, scopeFilter string) *verify.Record {
	for i := len(records) - 1; i >= 0; i-- {
		r := &records[i]
		if r.HeadSHA == sha && failedTest(*r) {
			return nil
		}
		if r.HeadSHA == sha && r.ScopeFilter == scopeFilter && linkRecord(*r) {
			return r
		}
	}
	return nil
}

// chainText names a chain of records for the log line that says which records
// a skipped verify trusted: the newest first, each by number, commit, what it
// measured and, for an inherited one, the run it is of.
func chainText(chain []verify.Record) string {
	parts := make([]string, 0, len(chain))
	for _, r := range chain {
		part := fmt.Sprintf("#%d on %s (%s)", r.N, shortSHA(r.HeadSHA), r.Selection)
		if r.FromRun != "" {
			part += " from run " + r.FromRun
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

// ReasonNoVerifiedTest is Decide's reason when no clean-tree test record
// exists for the final commit.
const ReasonNoVerifiedTest = "no verified test run on the final commit"

// ReasonNoFinalVerify is Decide's reason when the run's own final verify left
// no record at all: only the finalize reserve was left, so the run spent
// nothing on it (R8, D3980), or the verify could not be made. It replaces
// ReasonNoVerifiedTest at the two call sites that know the runner made none
// (finalize, shadowFinalize): a run in that state is a draft whatever the state
// directory holds, because the only records readiness reads are the ones the
// runner returned in this process.
const ReasonNoFinalVerify = "the run's own final verify did not run"

// ReasonUnreadFailures is the reason of a follow-up that selected its tests
// without knowing which ones the runs before it failed (applyLostFailures).
const ReasonUnreadFailures = "an earlier run's test results could not be read, so its failed tests may not have run again"

// ReasonUnplacedFailures is the reason of a follow-up of a run that ended on a
// failure no test file is known for (applyLostFailures).
const ReasonUnplacedFailures = "an earlier run's test failure names no test file, so nothing shows it is fixed: check it and mark the pull request ready"

// ReasonVerifyTimeout is Decide's reason when the final commit's test verify
// was still running when its own clock ran out. Its class is verify_timeout
// (failure.ClassForVerify), and the sentence says the suite did not finish
// rather than that it failed: the two read differently to a person deciding
// whether to raise timeouts.verify or fix the work (owner ruling 2026-12-04;
// the stalled-PR follow-up's F65 is the gap this closes, a timeout that read as
// "tests failing" with zero failures).
const ReasonVerifyTimeout = "the final commit's test verify ran out of time"

// ReasonUnfinishedSuite is the reason when the final commit's test command
// failed and its reports named no failed test (verify.Record.Unfinished).
const ReasonUnfinishedSuite = "the test suite did not finish: the command failed and named no failed test"

// unfinishedReason is why an unfinished rec left its commit unverified. One that
// follows an attempt that named failed tests names the first of them.
func unfinishedReason(rec verify.Record) string {
	if len(rec.Named) == 0 {
		return ReasonUnfinishedSuite
	}
	// The end of a test ID is what tells it from its package's others.
	name := []rune(safetext.OneLine(rec.Named[0]))
	if len(name) > 50 {
		name = append([]rune("…"), name[len(name)-49:]...)
	}
	more := ""
	if n := len(rec.Named) - 1; n > 0 {
		more = fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("the first test run failed %s%s; the rerun failed and named no failed test", string(name), more)
}

// ReasonNoHandBack is Decide's reason when the level the run resolved owes the
// agent's own hand-back file and the agent wrote none (LV5.1). The file is
// pr.md on a first run and followup.md on a follow-up, which is handBack's own
// lookup; the sentence names neither, because which one a run owes is a fact
// about the run rather than about this refusal.
const ReasonNoHandBack = "the agent wrote no hand-back file"

// ReasonHandBackSection is Decide's reason when a section the level's promise
// stands on is empty — a heading the file does not carry at all, or one with
// nothing under it (LV5.1). The format takes the section's name, so the
// sentence says which of them the agent owed and did not write.
const ReasonHandBackSection = "the hand-back's %s section is empty"

// ReasonOpenQuestions is Decide's reason when the agent's own hand-back asked
// a question the run may not settle by itself (LV5.2, LD8): a scope, cost or
// data-model call the agent stopped on rather than make. It is not a level's
// section — the contract lets any level's agent write it — so the sentence
// says what the run is waiting for and never which level owed it.
const ReasonOpenQuestions = "the agent's hand-back asks for guidance: a follow-up answers it, and the pull request is a draft until one does"

// askedGuidance reports whether the agent's own hand-back file asked the run's
// questions, which is the one thing LV5.2 reads from it: the section is
// non-empty, and the text is the agent's own file (handBack). The record's needs_guidance,
// the draft Decide keeps and the status section's OPEN QUESTIONS block are all
// this one reading.
func askedGuidance(hb HandBack, fromAgent bool) bool {
	return fromAgent && len(hb.OpenQuestions.Entries) > 0
}

// Kind is which of the three endings Decide's answer is, as one word beside
// the reason and the class: what the record's status is written from (D995).
// It is an enum of its own rather than a reading of the reason, because the
// reason is a sentence a later task may reword, and a sentence is not a thing
// a status may move on.
type Kind string

const (
	// KindReady is the run this rule publishes ready: a clean verified test on
	// the commit that ships and a last review round the mode lets through.
	KindReady Kind = "ready"
	// KindBlocked is every run Decide refuses readiness for a cause of its
	// own: tests failing on the final commit, a verify record that is not
	// there, findings the mode does not tolerate, a fix no round read, a
	// question the run is waiting on the owner for, a hand-back the level's
	// promise is missing. The record's status for it
	// is the failure one, which is what `failed` means: a policy decision the
	// runner made correctly.
	KindBlocked Kind = "blocked"
	// KindUnreviewed is the run no review verdict exists for, and it is one
	// Kind for F6's two states (D994): a senior round that answered nothing
	// after the retry, and a run with no round for this rule to read at all.
	// Nothing failed in either — the tests passed — and nothing read the diff
	// either, which is the state `unreviewed` names and no other word does.
	KindUnreviewed Kind = "unreviewed"
)

// Decision is Decide's answer as one value: the readiness, the reason the run
// did not become ready, the failure class the cause is filed under, and the
// Kind the ending's status is written from (D995). The four travel together
// because finalize replaces the answer whole — a refusal found at finalize
// writes its own reason, class and kind (blockedDecision) — and a status read
// apart from the sentence it describes is how a run came to be filed as failed
// for a review nobody held.
type Decision struct {
	// Ready is whether the pull request may be published ready.
	Ready bool
	// Reason is why it may not, "" for a ready answer, and the sentence the
	// record, the pull request's status section and the launcher print.
	Reason string
	// Class is the reason's cause, in the vocabulary a record's failure_class
	// holds. It is empty for a ready run, the way a succeeded record carries
	// none.
	Class failure.Class
	// Kind is which ending this is. Ready is true exactly when it is
	// KindReady, and the constructors below are the only way this package
	// builds one.
	Kind Kind
	// NeedsGuidance says the run stopped on a question its agent asked rather
	// than on anything its own work failed (LV5.2, LD8). It is set by the one
	// answer that reads the questions and is written to the record's
	// needs_guidance by the caller, so a Decision and the record it produced
	// cannot disagree about it. False for every other answer.
	NeedsGuidance bool
}

// readyDecision is Decide's yes: the reason a tolerated or accepted round earns
// it — which the record and the pull request's status section print — or ""
// where the run needed no acceptance. Either way it carries no class, the way
// a succeeded record carries none.
func readyDecision(reason string) Decision {
	return Decision{Ready: true, Reason: reason, Kind: KindReady}
}

// blockedDecision is Decide's no for a cause of the run's own, and the answer
// every writer that replaces Decide's sentence hands over — finalize's own
// first failure, a halt, a refusal found after the last round, a pull request
// that could not be set up (D995). The kind is blocked rather than unreviewed
// because the sentence is not Decide's: the run did not end for the absence of
// a verdict, and a status written from the absence would name a state the
// record's own reason contradicts.
func blockedDecision(reason string, class failure.Class) Decision {
	return Decision{Reason: reason, Class: class, Kind: KindBlocked}
}

// unreviewedDecision is Decide's no for the two states F6 names: a senior
// round that answered nothing, and no round at all. Both carry the same class
// — review_unread, which is what the vocabulary says happened — and the same
// kind, which is what the status is written from.
func unreviewedDecision(reason string) Decision {
	return Decision{Reason: reason, Class: failure.ReviewUnread, Kind: KindUnreviewed}
}

// guidanceDecision is Decide's no for a run whose agent asked a question it
// may not settle by itself (LV5.2, LD8). The kind is blocked rather than
// unreviewed: the run did not end for the absence of a verdict — its reviews
// may have shipped — but on a call only a person can make, which is the
// owner-decision stop's own answer (D995). The class is empty for the same
// reason: the design's §3 has no row for a run waiting on a person, which is
// what unclassified says.
func guidanceDecision() Decision {
	return Decision{Reason: ReasonOpenQuestions, Class: failure.Unclassified, Kind: KindBlocked, NeedsGuidance: true}
}

// Decide applies the PR outcome rule (design §4.2): ready only if the latest
// test record on finalSHA with a clean tree that verified the whole run
// (latestVerifiedTest, TV2) passed and the last review either shipped or
// left nothing the run's mode blocks on (T3.1, D7). A clean or
// fixed check gate (gate.go) never reaches Decide: a clean gate ends the run
// as succeeded with outcome none before any PR exists, and a fixed one goes on
// to review as usual.
//
// pol is the mode's findings policy, and the one answer it can change is a
// `changes` verdict whose every finding it tolerates (D9). Every other answer
// is the one this function gave before modes existed, reason string included:
// the reasons above the tolerance are the gates, and a mode cannot make an
// unverified or unreviewed run ready.
//
// A mode raised after the review round the verdict came from is the one
// exception to that tolerance (T3.5): a round the raised mode tolerates is
// still a draft when no review was held at the mode the run ends at, and the
// reason names the raise — the mode, the rule that raised it and the moment
// (D22's third moment is the case a run cannot buy rounds with).
//
// owner is what the run's review left for the repository's owner to settle
// (OD1, runstore.OwnerDecisions), nil for a run that left none. It is checked
// above the mode's tolerance and above every review verdict: a finding whose
// only remedies are the owner's is not a finding a mode may let through, and
// the round it came from is not one the run was read by — the run is waiting
// for a person, which no configuration can answer.
//
// The class is returned beside the reason and never instead of it: it is why
// the run did not become ready, as one of the vocabulary's values, and this is
// the site that knows which refusal the run carries — nothing downstream reads
// the sentence back to work one out (design §4.2). A run Decide makes ready
// carries no class, the way a succeeded record carries none.
//
// hb is the agent's own hand-back, fromAgent whether the agent wrote the file
// it comes from at all (handBack, LV4.2's parse), and owes whether this run's
// level promised the reader an account of the agent's own (owesHandBack).
// Readiness asks it only where the run owes one, a level resolved and that
// level's row carries a section the agent writes (LV5.1): the file must be
// there, and the sections the level's promise stands on must have something
// under them, while the lists beside them may be empty — a list with nothing on
// it is honest. The same reading answers the run's questions (LV5.2, LD8): a
// non-empty Open questions section is the agent's own stop, and the run ends a
// draft with NeedsGuidance whatever its reviews said, which is why that case
// sits above the verdicts and not among the yeses. LV5.1's sections are asked
// last, at the answers that would otherwise be yes,
// so a run refused for a cause of its own still reports that cause; the check
// proves the agent wrote a non-empty heading and nothing about what the heading
// says, which is the reviewer's to judge.
//
// The answer is one value, and its Kind is what finalize's status switch reads
// instead of the sentence (Decision, D995): this is the only site that knows
// whether the run was refused for a cause of its own or for the absence of a
// verdict, and that difference is the difference between `failed` and the label
// a run no review answered carries.
func Decide(records []verify.Record, finalSHA string, last *runstore.ReviewSummary, pol FindingsPolicy, owner *runstore.OwnerDecisions, hb HandBack, fromAgent, owes bool) Decision {
	latest := latestVerifiedTest(records, finalSHA, pol.FrozenBase)
	switch {
	case latest == nil:
		return blockedDecision(ReasonNoVerifiedTest, failure.ClassForVerify(verify.Record{}, finalSHA))
	case !latest.Good():
		if latest.TimedOut {
			// A stopped suite left no result to call failing: it is the
			// setting's clock, not the work, and the class says so
			// (failure.ClassForVerify asks the timeout first).
			return blockedDecision(ReasonVerifyTimeout, failure.ClassForVerify(*latest, finalSHA))
		}
		reason := "tests failing on the final commit"
		if latest.Unfinished {
			reason = unfinishedReason(*latest)
		}
		return blockedDecision(reason, failure.ClassForVerify(*latest, finalSHA))
	case pendingOwner(owner) > 0:
		// Above the verdicts, and above the tolerance below: the round that
		// left these did not fail, it asked a question the run cannot answer,
		// and the pull request stays a draft until someone does (OD1). The
		// tests are read first because a failing suite is a thing the run can
		// still act on; nothing here can act on an owner's decision.
		//
		// It carries no class of its own: the run is waiting, not stopped for a
		// cause the vocabulary holds — a person is what comes next, and the
		// design's §3 has no row for it, which is what unclassified says. A
		// halt on the same decisions reads its class off the halt's own reason
		// instead (haltClass), where no family holds it either.
		return blockedDecision(ownerWaitingReason(pendingOwner(owner)), failure.Unclassified)
	case askedGuidance(hb, fromAgent):
		// Below the owner's decisions and above every verdict: a decision left
		// to the owner is one a follow-up can only be launched with the
		// owner's ruling over, so it is the answer a launcher has to see
		// first. The questions are the agent's own and stop the run whatever
		// its rounds said — a reviewer's `ship` approves the diff, never the
		// call the agent declined to make (LV5.2, LD8, LF11) — so they are
		// read before the verdicts, and the pull request stays a draft until a
		// follow-up answers them.
		return guidanceDecision()
	case last == nil:
		return unreviewedDecision("no review verdict")
	case last.Verdict == "none":
		// A review round that produced no parseable verdict, after the retry
		// the loop gives it (seniorLoop), is not a tolerance of findings: it
		// asked for nothing, so nothing is fabricated into a blocker, no fix
		// round is spent on it and the mode has no say in it. It is not a
		// review either, and a run nobody read is not one this rule marks
		// ready — the round's answer comes from a diff the run's own coder
		// wrote, and a coder that can make the reviewer answer nothing twice
		// would otherwise have its work shipped unread. The pull request stays
		// a draft and the reason says which round it was (reviewsPart).
		return unreviewedDecision(fmt.Sprintf("review round %d returned no parseable verdict after a retry", last.Round))
	case last.Verdict != "ship":
		if len(pol.StopBlocking) > 0 {
			// The stop accepts what a run's rounds left it, and the one thing it
			// accepts nothing of is a catastrophic finding — wherever in the run
			// it was left. The round Decide is reading is the highest level's,
			// so a level under it that the stop does not take is a reason this
			// sentence has to name: a reader who went to the round the count's
			// own reason points at would find nothing blocking there.
			return blockedDecision(stopBlockingReason(pol.StopBlocking), failure.ReviewNotConverged)
		}
		// The mode takes this round whole — the stop accepts it, or its own row
		// tolerates it — and the round read an earlier commit than the one the
		// run publishes: the fix its verdict bought is on the branch and no
		// review round read it (the time half of the stop is asked at the top of
		// a loop, after the fix the round before it bought, and the cheap loop
		// buys one after its last round too). Both of the mode's answers are
		// about the round, and neither reaches the commit that ships, so the
		// pull request stays a draft whose reason names the round (BF1m).
		if pol.UnreadFix != nil && pol.tolerates(last) && !pol.raisedAfterReview() {
			return blockedDecision(unreadFixReason(*pol.UnreadFix), failure.ReviewUnread)
		}
		if pol.acceptsAtStop(last) {
			// The run stopped without shipping a round, and what the round
			// left is what the mode accepts at the stop (the owner's ruling
			// of 2026-11-08): the pull request goes ready rather than
			// staying a draft, and the reason names the half of the stop
			// rule that ended the rounds — the record's own two words
			// (runstore.StopRoundsSpent, StopTimeThreshold).
			return pol.ready(pol.leftReason(last.Round, fmt.Sprintf("accepted at %s (%s)", pol.Mode, pol.AtStop)), hb, fromAgent, owes)
		}
		if pol.tolerates(last) && !pol.raisedAfterReview() {
			return pol.ready(pol.leftReason(last.Round, fmt.Sprintf("tolerated at %s", pol.Mode)), hb, fromAgent, owes)
		}
		if pol.Raised != nil {
			return blockedDecision(pol.raiseReason(last), failure.ReviewNotConverged)
		}
		return blockedDecision(fmt.Sprintf("review round %d still has %s", last.Round, Plural(last.Findings, "finding")), failure.ReviewNotConverged)
	case pol.HeldBack != nil:
		// The level that decided shipped, and an enabled level above it did
		// not: readiness is decided by the highest level that ran, and only
		// when every enabled outer level's last verdict is `ship` (D727, G4).
		// The case sits below the tolerance on purpose — a round the mode
		// tolerates is not a ship, and the level it came from is the one
		// Decide is reading, not one held back beside it.
		return blockedDecision(heldBackReason(*pol.HeldBack), failure.ReviewNotConverged)
	}
	return pol.ready("", hb, fromAgent, owes)
}

// ready is Decide's yes with the hand-back rule applied: a run whose level
// owes the agent's own account and does not have it is not ready however clean
// its rounds were (LV5.1). It is the three answers that would otherwise be yes
// that ask it, and no other, so a run refused for a cause of its own reports
// that cause rather than this one.
func (pol FindingsPolicy) ready(reason string, hb HandBack, fromAgent, owes bool) Decision {
	if dec, refused := handBackRefusal(pol.Mode, hb, fromAgent, owes); refused {
		return dec
	}
	return readyDecision(reason)
}

// handBackRefusal is the hand-back half of readiness (LV5.1): what the level
// the run resolved promised the reader (rigor.HandBackOf's row) and what the
// agent's own file handed back. It answers the Decision the run carries when
// the promise is unmet, and ok is false when the run may be ready for all this
// rule can see.
//
// Which sections a level carries is the table's row and not a list here — the
// plan's "the check reads it rather than a second list" — so a level that grew
// a section grows this check with it. Three kinds of run owe nothing and pass:
// POC, whose row carries only the line the runner writes itself (LD5); a level
// that never resolved, which is a run built by hand rather than one whose
// resolver failed — D19 resolves the default for a real run, so readiness is
// not the place to invent a level for a record that has none; and a run whose
// recipe begins with the runner's own step (owesHandBack).
//
// The sections the level's promise stands on are the row's own: a level that
// owes a proof, a revert plan or a morning note owes the entries under it,
// while the two lists beside them may be empty, because a list with nothing on
// it is an honest answer and the level's promise is the list itself (LV5.1).
func handBackRefusal(level rigor.Rigor, hb HandBack, fromAgent, owes bool) (Decision, bool) {
	if !owes || !rigor.Known(level) {
		return Decision{}, false
	}
	row := rigor.HandBackOf(level)
	// The five sections the agent writes, with the ones the level's promise
	// stands on marked: the level owes the file where its row carries any of
	// them, and owes entries under the marked ones alone.
	written := []struct {
		name     string
		carried  bool
		required bool
		section  HandBackSection
	}{
		{handBackDeferred, row.Deferred, false, hb.Deferred},
		{handBackOpenRisks, row.OpenRisks, false, hb.OpenRisks},
		{handBackVerification, row.Verification, true, hb.Verification},
		{handBackRevertPlan, row.RevertPlan, true, hb.RevertPlan},
		{handBackMorningNote, row.MorningNote, true, hb.MorningNote},
	}
	owed := false
	for _, s := range written {
		if s.carried {
			owed = true
			break
		}
	}
	if !owed {
		return Decision{}, false
	}
	if !fromAgent {
		// The runner fell back to the body it builds from the task text: no
		// file of the agent's own is behind this run, so the headings a task
		// happens to carry satisfy nothing (reconciliation §3b item 13).
		return blockedDecision(ReasonNoHandBack, failure.Unclassified), true
	}
	for _, s := range written {
		if s.carried && s.required && len(s.section.Entries) == 0 {
			return blockedDecision(fmt.Sprintf(ReasonHandBackSection, s.name), failure.Unclassified), true
		}
	}
	return Decision{}, false
}

// heldBackReason is Decide's reason for a run whose deciding level shipped and
// whose other enabled level did not: the level, its last verdict and round, and
// the head that verdict read (D727). The head is named because telling the two
// apart is the whole point of the rule — the level approved an earlier commit
// than the one shipped — and a reader has to be able to see which.
func heldBackReason(rs runstore.ReviewSummary) string {
	reason := fmt.Sprintf("review %s last shipped nothing: round %d left %s", levelNames[reviewLevelOf(rs)], rs.Round, rs.Verdict)
	if rs.Head != "" {
		reason += fmt.Sprintf(" on %s", shortGitHead(rs.Head))
	}
	return reason + ", so the pull request is a draft until every enabled review level ships"
}

// stopBlockingReason is Decide's reason for a run the stop kept a draft on
// because a level other than the deciding one left a finding no mode accepts at
// its stop: the levels, their rounds and the heads those rounds read (D727's
// formatting), and the fact that the stop is what does not take them. The
// finding itself is not named here — the pull request's own levels line and
// review section carry the round — but the level is, because the round Decide
// otherwise reports is not the one a reader has to go and look at.
//
// It says the stop does not accept them rather than counting them: the count on
// the record is the whole round's, and one blocking finding beside two accepted
// ones is a round the level's own line already accounts for.
func stopBlockingReason(rs []runstore.ReviewSummary) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		part := fmt.Sprintf("review %s left a finding the stop does not accept in round %d", levelNames[reviewLevelOf(r)], r.Round)
		if r.Head != "" {
			part += fmt.Sprintf(" on %s", shortGitHead(r.Head))
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " and ") + ", so the pull request is a draft"
}

// unreadFixReason is Decide's reason for a run whose last review round read an
// earlier commit than the one it publishes: the round whose fix no review read.
// It is the round rather than the count that is named because the count is the
// round's own and the run is not a draft on what the round found — the mode
// takes that — but on the commit the round never saw, which is the head the
// pull request's own review line prints and the record's last round.
func unreadFixReason(rs runstore.ReviewSummary) string {
	return fmt.Sprintf("the fix after review round %d was not reviewed", rs.Round)
}

// reviewLevelOf is the level a recorded round is a round of: its tier says
// which. A tier of "" is the senior review of a run that had no first line
// (ReviewSummary.Tier), and a tier this build does not know is read as the
// senior level too, which is what such a round recorded before the levels
// existed.
func reviewLevelOf(rs runstore.ReviewSummary) policy.Level {
	switch rs.Tier {
	case runstore.TierFirst:
		return policy.LevelL1
	case runstore.TierAdversarial:
		return policy.LevelL3
	}
	return policy.LevelL2
}

// lastRoundOf is the level's last round in the record, nil for a level that
// never ran.
func lastRoundOf(rs []runstore.ReviewSummary, level policy.Level) *runstore.ReviewSummary {
	for i := len(rs) - 1; i >= 0; i-- {
		if reviewLevelOf(rs[i]) == level {
			return &rs[i]
		}
	}
	return nil
}

// levelsResolved reports whether this run resolved its review levels at all
// (resolveLevels). A run that did not — one built by hand, and every run the
// unit tests build without a mode — reads readiness the way it did before the
// levels existed (decidingReview, seniorReview).
func (r *run) levelsResolved() bool {
	return rigor.Known(r.reachedRigor())
}

// decidingReview is the round readiness is decided on: the last round of the
// highest enabled review level (D723, G4) — level 3's where it is on, level 2's
// where level 3 is not, level 1's in a run whose level 2 does not run at all
// (POC). nil when that level left no round, which is a run that stopped before
// its decider ran: the mode asked for a level the run never held, nothing
// decided, and Decide keeps the pull request a draft (G4's "every enabled outer
// level's last verdict is ship" has no verdict at all to read).
//
// At the stop (r.stopAt) an enabled level that left no round, in a mode whose
// row names a stop that accepts what it left (rigor.AcceptsAtStop), is a level
// the stop cut rather than one the run failed to reach: no new round is started
// past the stop, so the level above the last one that ran holds none by
// construction, and readiness reads the highest level that did run. Without
// that, turning level 3 on would end a Startup run at the time threshold a
// draft where the same run with level 3 off is ready — the strictness the
// owner's ruling of 2026-11-08 forbids. A run that stopped for any other reason
// keeps the answer it always had.
//
// The mode's stop row is what gates it, and not the stop alone: Pro and
// Critical say nothing about the stop, so the stop arranges no answer for them
// and a level they enabled that never ran is a level the run lacks. Reading
// past it would decide a Pro run on its first-line round — which advises and
// never decides — the moment the time threshold falls at the top of level 2's
// loop, shipping a commit no senior review read. A level 3 the stop cut before
// it started is the same answer for a Critical run. Both keep the draft, which
// is what such a run held before the stop rule existed.
//
// A run that resolved no levels falls back to the last senior review, which is
// what every such run recorded before the levels existed and what readiness
// read then.
func (r *run) decidingReview() *runstore.ReviewSummary {
	if !r.levelsResolved() {
		return seniorReview(r.rec.Reviews)
	}
	cutByStop := r.stopAt != "" && rigor.AcceptsAtStop(r.reachedRigor())
	for _, l := range []policy.Level{policy.LevelL3, policy.LevelL2, policy.LevelL1} {
		if !levelOn(r.levels, l) {
			continue
		}
		if rs := lastRoundOf(r.rec.Reviews, l); rs != nil {
			return rs
		}
		if !cutByStop {
			return nil
		}
	}
	return nil
}

// heldBackLevel is the enabled outer level, other than the one that decided,
// whose last round left the run something the mode blocks on: the pull request
// is a draft when there is one (D727, G4). It is level 2 when level 3 decided,
// and nothing when level 2 or level 1 decided — level 3 is the only level above
// either of them.
//
// A level's round is read through the same findings policy the deciding round
// is read through (levelTolerated), which is what keeps a mode from becoming
// stricter as levels are turned on: a round whose every finding the mode
// tolerates counts as shipped, so a level 3 run is not held back by a level 2
// round level 2 alone would have been ready on. A round the mode blocks on is
// still the reason, whichever level it is.
//
// Level 1 is never one of them. It advises the levels above it and never
// decides on its own (seniorReview), so a cheap loop that ran out of rounds
// asking for changes is not what keeps a shipped senior review a draft; that is
// what the bounce is for. And a level whose round the run never held is not
// read here either: decidingReview answers nil for it, and the decider's own
// absence is the reason.
//
// It is read only where the deciding round itself shipped. Where it did not,
// that round's verdict is the reason Decide gives, and a second level's would
// only be noise beside it.
func (r *run) heldBackLevel() *runstore.ReviewSummary {
	if !r.levelsResolved() {
		return nil
	}
	decided := r.decidingReview()
	if decided == nil || decided.Verdict != "ship" {
		return nil
	}
	// Level 1 is skipped by name rather than by leaving it out of the slice
	// walked here: it is never a candidate whatever order the levels are read
	// in (below), and the code says so rather than the reader having to know
	// that level 2 is the only level it sits under.
	for _, l := range []policy.Level{policy.LevelL1, policy.LevelL2, policy.LevelL3} {
		if l == policy.LevelL1 || !levelOn(r.levels, l) || l == reviewLevelOf(*decided) {
			continue
		}
		rs := lastRoundOf(r.rec.Reviews, l)
		if rs == nil || rs.Verdict == "ship" {
			continue
		}
		if !r.levelTolerated(l, *rs) {
			return rs
		}
	}
	return nil
}

// levelTolerated reports whether the run's own findings policy lets this
// level's last round through whole: the question tolerates asks of the deciding
// round, asked of any enabled level's (D727, G4). The policy is built for that
// level's round — the same mode, the same gate and the same rule the deciding
// round was read through (findingsPolicyOf), the stop's own row included when
// the run stopped at it — so no level can be judged by a rule another level's
// round was not.
//
// It answers false for a round the run did not keep: the record's summary
// counts the findings, and the split needs their scores, so a level whose round
// the loop did not keep beside its own is a level this cannot read — and one
// that cannot be read is not tolerated (D4).
func (r *run) levelTolerated(l policy.Level, rs runstore.ReviewSummary) bool {
	if rs.Verdict == "ship" {
		return true
	}
	sr, ok := r.levelRound(l, rs.Round)
	if !ok {
		return false
	}
	// The level's own deferrals, which the round's recorded verdict word does
	// not carry: a level-2 round a judge deferred whole left the pull request
	// nothing to be a draft on, and level 3 shipping over it does not change
	// that (F21).
	pol := findingsPolicyOf(r.rigorCfg, r.spec.Repo, r.reachedRigor(), rs.Round, scoresOf(sr.Findings), r.stopAt).withDeferred(sr.Deferred).withPerson(sr)
	return pol.tolerates(&rs)
}

// stopBlockingLevels is every enabled level other than the deciding one whose
// last round the stop does not accept whole (FindingsPolicy.StopBlocking): the
// second half of the ruling's "every remaining finding that is not
// catastrophic", asked of the run rather than of one round.
//
// It is asked only of a run that stopped, and only where the mode's row names a
// stop (rigor.AcceptsAtStop): those are the runs whose acceptance could
// otherwise flip a ready pull request whose deciding round did not carry the
// blocking finding itself. A mode whose stop is a draft — Pro, Critical, the
// zero mode — keeps Decide's own reasons, unchanged.
//
// Level 1 is read only where the run's loop ended on its round — where that
// round is the last the record holds, so no enabled level above it has read the
// commit it read or ever will. Everywhere else it is the level the one above it
// reviewed, which is why heldBackLevel and this function leave it out: a cheap
// round the outer level reviewed is an input to that level's round, and the
// stop accepts what the round it decides on left. Where the stop was asked
// after the cheap round (the bounce's, on the head level 2's fix bought), the
// deciding round is the outer one *behind* it — read on the commit before that
// fix — and the cheap round's findings are the run's own, on the commit that
// ships: a catastrophic one there is a finding the stop accepts nothing of,
// "wherever in the run it was left" (the ruling of 2026-11-08), and readiness
// would otherwise file an acceptance over it.
//
// A level's round is read through the stop's own policy (levelTolerated with
// r.stopAt), so "the stop does not accept it" is the same rule the deciding
// round is read through, and a round the mode's rounds would have blocked on but
// the stop takes is not read here at all.
func (r *run) stopBlockingLevels() []runstore.ReviewSummary {
	if r.stopAt == "" || !r.levelsResolved() || !rigor.AcceptsAtStop(r.reachedRigor()) {
		return nil
	}
	decided := r.decidingReview()
	if decided == nil {
		return nil
	}
	// The cheap loop's round is the one the record ends on in the bounce the
	// stop cut: nothing above it ran after it, and the round readiness is
	// decided on is the level 2 round it followed.
	endedOnLevel1 := len(r.rec.Reviews) > 0 && reviewLevelOf(r.rec.Reviews[len(r.rec.Reviews)-1]) == policy.LevelL1
	var out []runstore.ReviewSummary
	for _, l := range []policy.Level{policy.LevelL1, policy.LevelL2, policy.LevelL3} {
		if !levelOn(r.levels, l) || l == reviewLevelOf(*decided) {
			continue
		}
		if l == policy.LevelL1 && !endedOnLevel1 {
			continue
		}
		rs := lastRoundOf(r.rec.Reviews, l)
		if rs == nil || rs.Verdict == "ship" {
			continue
		}
		if !r.levelTolerated(l, *rs) {
			out = append(out, *rs)
		}
	}
	return out
}

// levelRound is the level's last round as the loop kept it: the findings and
// deferrals the record's summary only counts, for the three levels the loop
// keeps a round of — level 3 in lastSenior, level 2 in seniorLevelLast (which is the copy level
// 3 would otherwise overwrite) and level 1 in firstLineLast, the cheap loop's
// own field whichever of the two things it is doing. The round numbers of the
// levels are not comparable (each loop counts from 1), which is why the level
// decides which of the three is read and the number only has to agree with the
// record's.
//
// Level 1's own round is read off firstLineLast and not off lastSenior, which
// holds it only where the cheap loop decides readiness or where a stop ended
// the run before level 2 started (firstLine, timeStop): a run that ended on the
// cheap round with an outer level above it reviewed keeps that level's round in
// lastSenior, and its own in firstLineLast, which is the field that says what
// the round nobody above it read left (stopBlockingLevels).
func (r *run) levelRound(l policy.Level, round int) (seniorRound, bool) {
	switch l {
	case policy.LevelL1:
		if r.firstLineLast.Round == round {
			return r.firstLineLast, true
		}
	case policy.LevelL2:
		if r.seniorLevelLast.Round == round {
			return r.seniorLevelLast, true
		}
	case policy.LevelL3:
		if r.lastSenior.Round == round {
			return r.lastSenior, true
		}
	}
	return seniorRound{}, false
}

// FindingsPolicy is the mode's findings policy as Decide is given it
// (docs/rigor-modes/implementation-plan.md T3.1): the last senior review
// round's findings, split by the mode's threshold table (rigor.Split, D2,
// D7a), and the round they were split from.
//
// It is how the mode's thresholds act without readiness gaining a second
// answer (F4): the split is computed at the call site, from the table in
// internal/rigor, and Decide is the only code that reads it.
type FindingsPolicy struct {
	// FrozenBase is the base branch commit bootstrap froze, the one a chain of
	// `since` records must end at to verify the final commit (latestVerifiedTest).
	FrozenBase string
	// Mode is the mode the run resolved (D22's fold). A tolerated round's
	// reason names it, so the record says which mode let the findings through,
	// and readiness reads it as the level whose hand-back the run owes (LV5.1),
	// so findingsPolicy sets it for every run rather than only for the runs
	// whose mode tolerates a finding — a level that tolerates nothing still
	// owes the reader what its promise names.
	Mode rigor.Rigor
	// Round is the review round the split was made from. Decide checks it
	// against the summary it was given, so a split from another round is a
	// policy it cannot read — and a policy that cannot decide blocks (F3).
	Round int
	// Blocking and Tolerated are rigor.Split's two halves of that round's
	// findings, in the reviewer's own order. Both are empty for a run that may
	// tolerate nothing at all: one that configured no rigor, or a mode whose
	// rigor.Files row files no tolerated finding (D9).
	Blocking, Tolerated []rigor.Score
	// Deferred is the scores of the round's findings a judge deferred and the
	// table did not tolerate (T-TR7b, D1840): a round whose findings all sit
	// here or in Tolerated is one the mode does not block on, whatever the
	// recorded verdict word says. It is empty for a round no judge was asked
	// about — the switch off, POC, Critical, Hotfix, a repository that never
	// opted in — which is what keeps such a run deciding by the recorded count
	// exactly as it did before the stage existed (F32).
	//
	// The two sites that ask tolerates of a round readiness is decided on fill
	// it from the round the loop kept, through withDeferred, which is also where
	// the one split it may not be added to is stated; findingsPolicyOf leaves it
	// empty, and the policy that only reads the record's tolerated block has no
	// use for it.
	Deferred []rigor.Score
	// Person is how many findings left the round because they call a person's
	// commit out of scope (deferPersonFindings). No mode weighs them, and the
	// record's count of the round still holds them.
	Person int
	// Raised is the raise the run's mode took during the run, nil when it never
	// rose (T3.5, D19). It is what makes a raised mode decide readiness and
	// name itself in the reason.
	Raised *RigorRaise
	// HeldBack is an enabled outer level's last round whose verdict is not
	// `ship`, where the level that decided shipped (heldBackLevel, D727, G4).
	// Decide blocks on it: the run's highest level approved the change, and a
	// level the run's mode required did not.
	HeldBack *runstore.ReviewSummary
	// AtStop is the half of the stop rule that ended the run's rounds, "" for a
	// run whose decider stopped for a reason of its own — a shipped round, a
	// failed stage, a halt. It is not "" exactly when the split above is
	// rigor.SplitAtStop's rather than rigor.Split's, so the policy says which
	// rule read the round: Decide's reason names the acceptance instead of the
	// tolerance, and a run whose round a stop cut is reported as the ruling of
	// 2026-11-08 has it — merged as-is with what it left.
	AtStop string
	// StopBlocking is every enabled level other than the deciding one whose last
	// round the stop does not accept whole, in the order the levels run
	// (stopBlockingLevels). It is what the ruling's "every remaining finding that
	// is not catastrophic" makes of a run whose deciding round is not the only
	// round the stop found: the stop accepts what any level left it but the
	// catastrophic finding no mode's row takes, so a level under the decider that
	// left one is a reason Decide has to name — the round it is reading would not
	// show it. Empty for every run whose row names no stop, and for every run
	// that did not stop.
	StopBlocking []runstore.ReviewSummary
	// UnreadFix is the last review round the run's record holds, set only where
	// the commit the run publishes is not the one that round read: the fix the
	// round's verdict bought — or the work a later stage did — is on the branch
	// and no review round read it. Both answers the mode gives about a round,
	// the stop's acceptance and its own tolerance, are answers about the commit
	// that round read, and neither reaches code no review read: a pull request is
	// never ready on it (BF1m). nil wherever the last round read the commit that
	// ships, which is every run whose loop bought no fix after its last round,
	// and wherever that round recorded no head: a head nobody read is not a
	// mismatch, and the reason this field earns a run names a fix (unreadFix).
	UnreadFix *runstore.ReviewSummary
}

// RigorRaise is the raise a run's mode took during the run (T3.5, D22): the
// mode it rose to, the rule the moment that raised it matched when it matched
// one, and D22's moment it rose at. The moment that took it records it
// (noteRigorRaise, rigor.go), because the block keeps no per-moment history and
// the moment is what says whether any review round was held at the mode the run
// ends at. A run whose mode never rose has none, which is D19.
type RigorRaise struct {
	// Mode is the mode this raise reached, which is the mode the reason names.
	Mode rigor.Rigor
	// Area is the rule the raising moment matched — its own strictest, which
	// D23 makes the deciding one — and "" when the layer that decided it is not
	// an area: a raise by a layer, or by a built-in floor outside every layer
	// (D18), has no rule to name.
	Area string
	// At is D22's moment the raise happened at: a round, or finalize, the one
	// moment no review round follows.
	At string
}

// raisedAfterReview reports whether the mode rose after the last review round:
// D22's third moment, before the pull request is marked ready. Tolerating that
// round's findings would make the pull request ready on a review nobody held at
// the mode the run is judged by, which is what D22's "too late to buy rounds"
// forbids.
func (pol FindingsPolicy) raisedAfterReview() bool {
	return pol.Raised != nil && pol.Raised.At == runstore.RigorAtFinalize
}

// raiseReason is Decide's reason for a run its raised mode keeps a draft: the
// raise first — the mode, the rule that raised it and the moment — and, when
// the raised mode does not tolerate the round either, the round's own count
// ahead of it. A reader of the reason can go and look at the rule the run's own
// work matched rather than guess what changed.
func (pol FindingsPolicy) raiseReason(last *runstore.ReviewSummary) string {
	reason := fmt.Sprintf("the mode was raised to %s", pol.Raised.Mode)
	if pol.Raised.Area != "" {
		reason += fmt.Sprintf(" by area %s", pol.Raised.Area)
	}
	if pol.Raised.At == runstore.RigorAtFinalize {
		reason += " at finalize, after the last review round"
	} else {
		reason += " after a review round"
	}
	if !pol.tolerates(last) {
		reason = fmt.Sprintf("review round %d still has %s, and %s", last.Round, Plural(last.Findings, "finding"), reason)
	}
	return reason
}

// tolerates reports whether the mode lets the whole round through: the split
// Decide was given is the one that round produced, every finding the record
// counts sits in one of the policy's two letting-through halves, and there is
// at least one.
//
// The two halves are the mode's own tolerance and the judge's deferrals
// (Deferred, T-TR7b): a round whose findings a judge deferred whole is a round
// the run does not block on, and readiness reads it as the tolerated one it is
// — which is what makes an all-deferred round end the loop ready (F21). The
// halves do not overlap: a finding the table tolerates is in Tolerated and
// never in Deferred (triageOutcome), so a finding counts once either way.
//
// The count is checked against the record rather than trusted, and a round
// that left no finding is not tolerated: a `changes` verdict that names
// nothing is a review which failed to say what it wanted, and D4's rule is
// that a policy which cannot decide blocks.
func (pol FindingsPolicy) tolerates(last *runstore.ReviewSummary) bool {
	return last.Findings > 0 &&
		pol.Round == last.Round &&
		pol.through() == last.Findings
}

// through is how many of the round's findings the policy lets through: the ones
// the mode's own table tolerates, the ones a judge deferred (Deferred,
// T-TR7b) and the ones about a person's commit (Person). It is what tolerates
// counts and what Decide's own reasons name — a round a judge deferred whole
// was left with its findings, and a reason saying it left none of them would
// report a review that found nothing (F21).
func (pol FindingsPolicy) through() int { return len(pol.Tolerated) + len(pol.Deferred) + pol.Person }

// leftReason is the reason of a run made ready over what its round left: how is
// what the mode did with the findings that are not about a person's commit.
func (pol FindingsPolicy) leftReason(round int, how string) string {
	left := fmt.Sprintf("review round %d left %s", round, Plural(pol.through(), "finding"))
	switch pol.Person {
	case 0:
		return left + ", " + how
	case pol.through():
		return left + " on a person's commits"
	}
	return fmt.Sprintf("%s, %d on a person's commits and the rest %s", left, pol.Person, how)
}

// withPerson counts the findings a person's commits took out of the round. It
// names the round because the zero policy of a repository with no mode has
// none, and with nothing else left there is nothing for a stop to accept.
func (pol FindingsPolicy) withPerson(last seniorRound) FindingsPolicy {
	if last.Person == 0 {
		return pol
	}
	pol.Round, pol.Person = last.Round, last.Person
	if len(last.Findings) == 0 {
		pol.AtStop = ""
	}
	return pol
}

// withDeferred folds the round's deferrals into the policy at the one moment
// they are the policy's to count, which is what keeps a finding from being
// counted twice (T-TR7b). A deferral is a finding the mode's own table blocks
// and a judge let through — the floor is what no verdict moves (F3, D1857) — so
// it belongs in the tolerant half beside the mode's own tolerations, which are
// the findings that rule does not block, and the two halves a round splits into
// under the mode's own rule are disjoint.
//
// The stop's split is not that rule (AtStop, rigor.SplitAtStop): it accepts
// every finding but the catastrophic ones, and a judge may only defer a finding
// the floor does not name, so it already carries every deferral the round has.
// Adding them there would count each of them twice and read a round the stop
// blocks one finding of as a round the stop takes whole — a draft published
// ready (F31's shape, on the stop's side).
func (pol FindingsPolicy) withDeferred(deferred []rigor.Score) FindingsPolicy {
	if pol.AtStop == "" {
		pol.Deferred = deferred
	}
	return pol
}

// acceptsAtStop reports whether the stop is what makes this run ready: the
// policy is the stop's own split of the deciding round (AtStop, and the split
// taken from rigor.SplitAtStop), that round did not ship — a shipped round is
// ready on its own verdict and the stop has nothing to accept for it — the
// round is one the policy takes whole, no enabled level under the decider left
// a finding the stop does not take (StopBlocking), no raise after the last
// round withdrew the mode the split was read under (D22, raisedAfterReview), and
// the commit the run publishes is the one the run's last review round read
// (UnreadFix, BF1m): the acceptance is an answer about a round, and a round
// whose fix nobody read is an answer about code the run did not publish.
//
// It is Decide's ready answer and the record's Accepted block stated once: the
// block says the run merged with what it left, and a record that claimed one
// where Decide kept the pull request a draft would report an acceptance the run
// never made.
func (pol FindingsPolicy) acceptsAtStop(last *runstore.ReviewSummary) bool {
	return pol.AtStop != "" && last != nil && last.Verdict != "ship" &&
		len(pol.StopBlocking) == 0 &&
		pol.UnreadFix == nil &&
		!pol.raisedAfterReview() &&
		pol.tolerates(last)
}

// findingsPolicyOf is the policy Decide is given for one review round: the
// mode's split of that round's findings, or the zero policy where the run may
// not tolerate anything at all.
//
// D9 is the bound on an ordinary round. A mode may not let a finding through
// where the repository has not asked for the mode, so the split is taken only
// where both hold: the repository opted in (rigor.Config.Configured — an opt-in
// read from the base branch, D25) and the mode's rigor.Files row tolerates.
// Every other run gets the zero policy and decides by the count on the record,
// exactly as it did before modes existed — the unconfigured repository, which
// D19 resolves Pro for its budget, and POC, whose account of what it left open
// is its pull request body's own line (D30). A tolerated finding is recorded in
// the run's record (Tolerated, T3.4) and named in the pull request's status
// section, which is all the run does with it: nothing is written into the
// repository for it (finalize).
//
// repo is the repository the run is for, the one rigor.Config.Configured asks
// its question of: the opt-in is per repository (D3294), so a project that
// names one repository in defaults.rigor.repos or in a member area must not
// bring the mode's table to its other repositories.
//
// atStop is the half of the stop rule that ended the run's rounds, "" for a run
// that stopped for a reason of its own. It is asked last, and only of a round
// the mode's own rule blocks on: the stop changes what a run *accepts* — the
// findings its rounds were gone before it could buy a fix for — and it renames
// nothing the mode already let through. A round below Pro's floor is tolerated
// at the stop exactly as it is tolerated in a round, and its reason says so.
//
// Where the round is one the mode's own rule blocks on, the mode's row answers
// what it accepts at the stop (rigor.SplitAtStop, the owner's ruling of
// 2026-11-08), and only for a mode whose row names a stop (rigor.AcceptsAtStop):
// POC and Startup accept everything but a catastrophic finding, Hotfix keeps its
// own row, and Pro, Critical and every name the table does not hold keep the
// draft, which is the fail-closed zero value. D9's bound is not asked here and
// does not need to be: it is about filing an item, and the stop accepts
// findings into the run record and the pull request's body alone. A run whose
// repository never opted in resolves the default mode (D19), whose row names no
// stop, so it is a draft at the stop whatever this branch does; a task that
// named a mode is a run in that mode (rigor.Request.Mode), and the ruling's
// answer is the mode's.
func findingsPolicyOf(cfg rigor.Config, repo string, mode rigor.Rigor, round int, findings []rigor.Score, atStop string) FindingsPolicy {
	// D9 first, and the mode's own round rule with it: a mode may not let a
	// finding through where the repository has not asked for the mode, so the
	// split is taken only where both hold — the repository opted in
	// (rigor.Config.Configured — an opt-in read from the base branch, D25) and
	// the mode's rigor.Files row tolerates. Every other run gets the zero
	// policy and decides by the count on the record, exactly as it did before
	// modes existed — the unconfigured repository, which D19 resolves Pro for
	// its budget, and POC, whose account of what it left open is its pull
	// request body's own line (D30). A tolerated finding is recorded in the
	// run's record (Tolerated, T3.4) and named in the pull request's status
	// section, which is all the run does with it: nothing is written into the
	// repository for it (finalize).
	ordinary := FindingsPolicy{}
	if cfg.Configured(repo) && rigor.Files(mode).Tolerated {
		blocking, tolerated := rigor.Split(mode, findings)
		ordinary = FindingsPolicy{Mode: mode, Round: round, Blocking: blocking, Tolerated: tolerated}
		if len(blocking) == 0 {
			return ordinary
		}
	}
	if atStop != "" && rigor.AcceptsAtStop(mode) {
		blocking, accepted := rigor.SplitAtStop(mode, findings)
		return FindingsPolicy{Mode: mode, Round: round, Blocking: blocking, Tolerated: accepted, AtStop: atStop}
	}
	return ordinary
}

// findingsPolicy is findingsPolicyOf for this run: the last review round the
// loop read as the decider's, the mode the run resolved, the rigor
// configuration that mode was read from, the raise the run's mode took during
// it (noteRigorRaise, rigor.go), the outer level the deciding one held back,
// if any, and the half of the stop rule the run's rounds ended on, if any.
//
// A commit run tolerates every finding, whatever the mode: its files are the
// store's bytes, which no stage may change, so a finding about them is the
// reports job's to answer. It is recorded and named on the pull request, and it
// does not fail the run (#7121).
func (r *run) findingsPolicy() FindingsPolicy {
	if r.commitReports {
		return FindingsPolicy{Mode: r.reachedRigor(), FrozenBase: r.frozenBase(), Round: r.lastSenior.Round, Tolerated: scoresOf(r.lastSenior.Findings)}
	}
	// The deciding round's deferrals, read from the round the loop kept and
	// never from the recorded verdict word: a round a judge deferred whole
	// records `changes` and is a round the mode does not block on (F21).
	pol := findingsPolicyOf(r.rigorCfg, r.spec.Repo, r.reachedRigor(), r.lastSenior.Round, scoresOf(r.lastSenior.Findings), r.stopAt).withDeferred(r.lastSenior.Deferred).withPerson(r.lastSenior)
	// The level the run resolved, whatever its row tolerates: findingsPolicyOf
	// writes Mode only where the mode let a finding through, and readiness owes
	// the hand-back of every level (LV5.1), so the gap is filled here rather
	// than by a second reading of the record at the call site. It is the same
	// value findingsPolicyOf was given, so a tolerated round's reason and the
	// run's own level can never disagree.
	pol.Mode = r.reachedRigor()
	pol.FrozenBase = r.frozenBase()
	pol.Raised = r.rigorRaise
	pol.HeldBack = r.heldBackLevel()
	pol.StopBlocking = r.stopBlockingLevels()
	pol.UnreadFix = r.unreadFix()
	return pol
}

// owesHandBack reports whether the level this run resolved promised the reader
// an account of the agent's own, which is what readiness asks the hand-back
// file for (LV5.1).
//
// A run whose pull request an agent wrote owes one. A run whose recipe begins
// with the runner's own step (ownStepRecipe: digest, commit_reports) does not:
// no coder stage runs at its implement, the pull request is the runner's own
// work, and no agent could have written the file the check would ask for — a
// rule that run can never meet is a refusal it can never answer, so the level
// owes it nothing. The plan's own two carve-outs are the same case: a review
// run and an artifact run open no pull request for an agent to account for, and
// they never reach Decide at all (skipPR).
func (r *run) owesHandBack() bool { return !r.ownStepRecipe() }

// ordinaryFindingsPolicy is that policy without the stop: the run's deciding
// round read by the mode's own row alone, which is the split a round of the
// run's rounds has whatever the stop later makes of it. It is what the record's
// tolerated findings are read from, so that the stop's wider split reaches the
// record only through the acceptance the stop actually made
// (toleratedRecord, acceptsAtStop).
func (r *run) ordinaryFindingsPolicy() FindingsPolicy {
	return findingsPolicyOf(r.rigorCfg, r.spec.Repo, r.reachedRigor(), r.lastSenior.Round, scoresOf(r.lastSenior.Findings), "")
}

// unreadFix is the last review round the run's record holds where the commit
// the run publishes is not the one that round read: the fix the round's verdict
// bought, or the work a stage after it did, is on the branch and no review
// round read it. It is what the mode's two answers about a round cannot cover
// (FindingsPolicy.UnreadFix, BF1m).
//
// The record's *last* round is the one compared, and not the deciding round the
// policy is otherwise built from, because a review round moves the head only
// where a fix follows it: where some round read the commit that ships, every
// round after it read that same commit, so the last entry is the round that
// would have had to read it — and in a bounce it is the cheap loop's round,
// which reads the head level 2's round bought the fix for, while the deciding
// round's head is the one before that fix by construction.
//
// A round that recorded no head — the read of the repository's head failed
// (reviewedHead) — is not read as an unread fix. An empty head says nothing
// about which commit the round read, and the reason this field earns a run is a
// sentence about a fix, so reading it as one would turn a round the mode takes
// into a draft on a fix nobody can show was left unreviewed. The rule is for the
// mismatch it can see: the round's head and the commit the run publishes are
// both known and differ.
func (r *run) unreadFix() *runstore.ReviewSummary {
	rs := r.rec.Reviews
	if len(rs) == 0 {
		return nil
	}
	last := &rs[len(rs)-1]
	if last.Head == "" || last.Head == r.rec.HeadSHA {
		return nil
	}
	return last
}

// toleratedRecord is what the run's record keeps of the findings the mode let
// through (docs/rigor-modes/implementation-plan.md T3.4, D9, F19): one entry
// per tolerated finding, with the reviewer's own words for it. It is nil when
// the policy tolerates nothing, so the record carries no block at all rather
// than an empty one. A run that stopped at the stop keeps the findings its stop
// accepted here too, because that is what this field is for: the findings the
// run's mode decided not to fix, whichever moment of the run it decided at.
//
// The stop's split reaches the record only where the stop is what makes the run
// ready (acceptsAtStop, last is the deciding round): that is the acceptance
// Accepted states, and this block is its other half. Where the acceptance was
// withdrawn — the commit the run publishes is one no review round read, an
// enabled level under the decider left a finding the stop does not take, the
// mode rose after the last round — the run's mode did not let those findings
// through: it is a draft on them, and the split that says what it *would* have
// let through in a round is the ordinary one. Reading the stop's split anyway
// would file a finding the mode's own floor blocks as "tolerated by <mode>" in
// the record and in what fugaro diagnose prints from it.
func (r *run) toleratedRecord(pol FindingsPolicy, last *runstore.ReviewSummary) *runstore.ToleratedFindings {
	if pol.AtStop != "" && !pol.acceptsAtStop(last) {
		pol = r.ordinaryFindingsPolicy()
	}
	return runstore.NewTolerated(r.toleratedEntries(pol, r.lastSenior.Findings))
}

// acceptedRecord is what the run's record keeps of a stop's acceptance (the
// owner's ruling of 2026-11-08): the findings the mode accepted because the run
// had no round left to spend on them, with the round they were left by and the
// half of the stop rule that ended the run. It is a block of its own rather
// than a flag on Tolerated's entries because the two facts differ: Tolerated
// says what the mode would not fix, and this says that the run stopped, why,
// and what that left open — a reader that only saw the first would read a run
// merged at its time threshold as a run whose review let the finding go.
//
// nil for every run whose stop did not accept the round it ended on: one that
// stopped for a reason of its own, and one whose stop found a finding the mode
// blocks on (which is a draft). It is written beside Tolerated and never
// instead of it, so the pull request's body, the report and the filing path
// read the accepted findings exactly as they read a tolerated one — and on the
// same terms: like Tolerated, the block is the mode's own reading of the round
// the run ended on, and the reasons a pull request is still a draft — no
// verified test on the final commit, tests failing on it, a decision the run is
// waiting on the owner for — are Decide's, checked above the verdict and stated
// in the run's own reason rather than here.
func (r *run) acceptedRecord(pol FindingsPolicy, last *runstore.ReviewSummary) *runstore.AcceptedFindings {
	if !pol.acceptsAtStop(last) {
		return nil
	}
	return runstore.NewAccepted(pol.Mode, last.Round, pol.AtStop, r.toleratedEntries(pol, r.lastSenior.Findings))
}

// capDeferredReason is what a cap's deferral says put it there: the run's
// rounds ended — spent, or cut by the time threshold — with the finding still
// open and no review round left to spend on it. It is one line, like the
// table's own reason for the findings it tolerates (internal/triage), and it
// reaches a follow-up task's brief and the pull request's deferred section
// (T-TR9).
const capDeferredReason = "the run reached its review cap with this finding still open"

// capDeferrals is what a cap leaves open (T-TR8, D1845): the deciding round's
// findings the cap does not hold the run on, each recorded under
// runstore.TriageSourceCap so a reader can tell it from a judge's deferral —
// the block's other writer (T-TR7b).
//
// The set is the stop's own rule and not the mode's round rule: a cap defers
// what it lets go, so a finding the mode's table blocks in a round but the stop
// takes is a leftover here, and one the mode tolerates in a round is one too.
// Read as the stop's split it is D1845's "non-floor leftovers" in each mode's
// own terms rather than as a list of modes: for Startup and POC the finding the
// stop holds is exactly the floor (rigor.BlocksAtStop), so what is filed is
// every non-floor finding the round left; for Pro, whose row names no stop and
// whose floor the stop does not widen, it is the findings the mode tolerates;
// and for Critical, which tolerates nothing, it is empty (D7). It is BF1m's cap
// rule that says which findings a stopped run merges with, which is why a cap's
// deferrals are not the judge's and survive agent.triage off (D1858).
//
// A floor finding is never one of them, and no line here has to say so:
// rigor.BlocksAtStop holds every finding rigor.Floor names, mode by mode and
// class by class, so a stop that lets a floor finding through is not one the
// table has. That is what makes D1845's "a floor finding always holds the
// draft" true of this block and not only of Decide, which never reads it.
//
// A finding only the owner can settle is not one either, however low its scores
// are: the cap's block is follow-up tasks, and a decision that is not a run's to
// make is not one a later run settles (OD1). The judge never defers such a
// finding for the same reason (triage.Apply), and a cap that filed one would
// have `fugaro followups` open a coding task for the question the record beside
// it says the run is waiting on.
//
// The repository's opt-in is asked before anything else (D1858, D1852): a
// deferral recorded for a repository that never asked for the mode would file a
// follow-up task out of a reading the run does not publish under, and an
// unconfigured repository resolves Pro and keeps the record it always had. A
// run whose rounds ended for a reason of their own has no cap at all and files
// nothing, which is what r.stopAt — the half of the stop rule that ended them
// (BF1m) — is empty for.
func (r *run) capDeferrals() []runstore.DeferredFinding {
	if r.stopAt == "" || !r.rigorCfg.Configured(r.spec.Repo) {
		return nil
	}
	mode := r.reachedRigor()
	var out []runstore.DeferredFinding
	for _, f := range r.lastSenior.Findings {
		if f.NeedsOwner || rigor.BlocksAtStop(mode, scoreOf(f)) {
			continue
		}
		out = append(out, runstore.DeferredFinding{
			Key:     findingKey(f),
			Summary: r.redact(f.Summary),
			Reason:  capDeferredReason,
			Source:  runstore.TriageSourceCap,
		})
	}
	return out
}

// recordCapDeferrals folds the cap's leftovers into the run's deferral ledger
// and the record's block. It is called from finalize beside the tolerated and
// accepted blocks — the three are one account of what the run left open, and
// the pull request's body and the report read them (T-TR9) — and from the
// shadow arm's ending, which mirrors the champion's record so the two arms can
// be compared.
//
// An entry an earlier rule already filed stands: a judge's deferral carries the
// judge's own word for the finding and the table's carries the table's
// (T-TR7b), and a cap that rewrote either would lose that account of who
// deferred the finding. The key is what says it is the same finding (D1850), so
// a cap files nothing for a finding an earlier round already filed.
func (r *run) recordCapDeferrals() {
	filed := false
	for _, e := range r.capDeferrals() {
		known := false
		for _, d := range r.deferred {
			if d.Key == e.Key {
				known = true
				break
			}
		}
		if known {
			continue
		}
		r.rememberDeferred(e)
		filed = true
	}
	if filed {
		r.rec.Deferred = runstore.NewDeferred(r.deferred)
	}
}

// toleratedEntries pairs the policy's tolerated scores back with the round's
// findings, as the record's entries.
//
// The pairing is the split's own, without asking the table a second time.
// rigor.Split appends a finding's score to Tolerated in the reviewer's order,
// and whether a finding blocks is a function of its score alone (rigor.Blocks
// reads nothing else), so a tolerated score is tolerated at every finding that
// carries it: walking the round's findings and taking each tolerated score at
// the next finding it equals pairs the two lists exactly, and the record
// cannot disagree with the readiness rule about which findings were tolerated.
func (r *run) toleratedEntries(pol FindingsPolicy, findings []Finding) []runstore.ToleratedFinding {
	if len(pol.Tolerated) == 0 {
		return nil
	}
	entries := make([]runstore.ToleratedFinding, 0, len(pol.Tolerated))
	next := 0
	for _, f := range findings {
		if next == len(pol.Tolerated) {
			break
		}
		s := scoreOf(f)
		if s != pol.Tolerated[next] {
			continue
		}
		entries = append(entries, runstore.ToleratedFinding{
			Title:      r.redact(f.Summary),
			Mode:       pol.Mode,
			Likelihood: s.Likelihood,
			Impact:     s.Impact,
			FixCost:    s.FixCost,
			Class:      s.Class,
		})
		next++
	}
	return entries
}

// seniorRound is one review round as the loop read it: the round number the
// record carries, the findings the summary beside it only counts, and the ones
// a judge deferred out of them (T-TR7b).
//
// The findings are kept whole because the mode's threshold table reads their
// scores, and a count is not enough for it (T3.1, D7a). The deferrals are kept
// beside them for the same reason: they are what a round the table blocks on is
// read through when no judge was asked about it, and the recorded verdict word
// — `changes`, for a round the judge deferred whole — says nothing about them
// (F21).
type seniorRound struct {
	Round    int
	Findings []Finding
	Deferred []rigor.Score
	// Person is how many findings about a person's commit were taken out of
	// Findings (deferPersonFindings).
	Person int
}

// scoresOf presents the reviewer's findings to the threshold table: the three
// anchored axes, the class and the task scope it reads, never the free-form
// severity string beside them (D2). A finding with no score reads as the zero
// Score, which blocks in every mode (D4).
func scoresOf(findings []Finding) []rigor.Score {
	out := make([]rigor.Score, 0, len(findings))
	for _, f := range findings {
		out = append(out, scoreOf(f))
	}
	return out
}

// scoreOf is one finding as the table reads it. The scope goes in as the
// reviewer wrote it, the way internal/runner reads the class: the words are
// closed by the schema the reviewer is held to and by the artifact's own check
// (issuescope.go), and a word the table does not know is one it must not let
// decide a merge.
func scoreOf(f Finding) rigor.Score {
	return rigor.Score{
		Likelihood: f.Likelihood, Impact: f.Impact, FixCost: f.FixCost,
		Class: rigor.Class(f.Class), Scope: rigor.Scope(f.Scope),
	}
}

// Plural formats "1 finding" / "3 findings".
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

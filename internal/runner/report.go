package runner

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

// LogTail is the end of the output that explains a draft PR (design §4.5).
type LogTail struct {
	Source string   // what the lines are from, such as "stage implement-1, stderr"
	Lines  []string // already redacted
	// Hint is one line the report shows above the code block and the run logs
	// once: why a fenced verify failure looks like no network, and what to do
	// about it (fence-egress R6, H1). "" for every ordinary failure, which is
	// every tail the runner sets without a no-network reading.
	Hint string
}

// FollowUpSection is what a follow-up's report says about the pull
// request it continued: whose comments drove it, and what the agent says
// it did.
type FollowUpSection struct {
	PreviousRun          string
	Session, SessionNote string
	// Authors are the display names whose comments reached the agent,
	// with their counts; UntrustedAuthors (at most 20) and
	// UntrustedAuthorCount (all of them) name those who were dropped,
	// with UntrustedComments comments between them.
	Authors              map[string]int
	AuthorReasons        map[string][]string // why each of Authors counts
	UntrustedAuthors     []string
	UntrustedAuthorCount int
	UntrustedComments    int
	// TrustNotes say who could not be asked about and why, already redacted.
	TrustNotes []string
	// MarkersFromAnyone is set when the provider couldn't tell Fugaro's
	// own comments apart, so markers from every author were honoured.
	MarkersFromAnyone bool
	// AuthorUnknown is set when the provider didn't name the pull
	// request's author: no comment could then be told apart from Fugaro's
	// own, so none was trusted.
	AuthorUnknown bool
	NoNewCommits  bool
	// MovedToDraft is set when the pull request was ready before the run
	// and ends as a draft.
	MovedToDraft bool
	// Answer is the agent's followup.md as followup.QuoteAnswer returns it.
	Answer string
	// HandBack is the level's hand-back block (LV4.3), read from the same
	// followup.md: the sections the level reached carries, under their own
	// head. A follow-up never rewrites the pull request's description, so the
	// comment is the only account it publishes, and the block is what says
	// which of the sections this level owed — the quoted Answer below it is
	// the whole file, whatever sections the agent chose to write.
	HandBack string
}

// Report renders the run report posted to the PR and stored as report.md.
// tail, when non-nil, is shown in a code block.
func Report(rec *runstore.Record, location string, tail *LogTail) string {
	return FollowUpReport(rec, location, tail, nil)
}

// FollowUpReport is Report with a follow-up's section, when fu is non-nil.
func FollowUpReport(rec *runstore.Record, location string, tail *LogTail, fu *FollowUpSection) string {
	return followUpReport(rec, location, tail, fu, nil)
}

// followUpReport is FollowUpReport with notes about the pull request itself
// (reviewers that could not be requested, a host without drafts), each
// shown as a line after the outcome, and without the Messages section: every
// report site that can carry messages calls reportWithMessages instead, and
// the artifact path comes through here, which never carries any (F24).
func followUpReport(rec *runstore.Record, location string, tail *LogTail, fu *FollowUpSection, notes []string) string {
	return reportWithMessages(rec, location, tail, fu, notes, nil)
}

// ReportMessages is what the report's Messages section shows and the run's own
// record cannot: the text of each message — the record carries none (F13) —
// and the pull request an undelivered one would be sent on. The caller hands
// it in from the run's memory, never from anything under runs/: that prefix is
// the run's own write, which a hostile agent can rewrite, so a command built
// from the record would be a command the run could forge (F19, F20).
type ReportMessages struct {
	// Texts is the text of each message, by number, as the runner holds it.
	// A number with no entry is one whose text the run never had — a refused
	// object it did not read, or a number that was never written — and it is
	// shown in the summary alone.
	Texts map[int]string
	// Repo is the repository as owner/name, which the printed line names so
	// that pasting it does not follow up a pull request of whatever checkout
	// it is pasted in (F19).
	Repo string
	// PR is the number of the pull request this run opened, or 0 for a run
	// that opened none: an undelivered message then gets no line, and its text
	// is shown on its own, to send in a new run (F19).
	PR int
}

// text is the text the runner holds for seq: "" for a message whose text it
// never read, and for a report rendered with no memory at all.
func (m *ReportMessages) text(seq int) string {
	if m == nil {
		return ""
	}
	return m.Texts[seq]
}

// reportWithMessages is followUpReport with the Messages section: mem supplies
// the part of it that only the runner's memory holds. A nil mem renders the
// record's own account of the messages without their text, which is what a
// caller that has none — the artifact path — gets.
func reportWithMessages(rec *runstore.Record, location string, tail *LogTail, fu *FollowUpSection, notes []string, mem *ReportMessages) string {
	var b strings.Builder
	// The heading names the run by its short ID, the form spec.md §1 settles on
	// (D1701); the marker that closes the report keeps the full ID, which is
	// what a follow-up reads back (D1705).
	fmt.Fprintf(&b, "### Fugaro run `%s`\n\n", task.ShortRun(rec.RunID))
	if rec.Status == runstore.StatusHalted && rec.Halt != nil {
		b.WriteString(haltLines(rec))
		b.WriteString(ownerSection(rec))
	}
	switch rec.Outcome {
	case runstore.OutcomeReady:
		b.WriteString("**Outcome:** ready for review\n\n")
	case runstore.OutcomeNone:
		fmt.Fprintf(&b, "**Outcome:** stopped — %s\n\n", reasonText(rec.Reason))
	case runstore.OutcomeArtifacts:
		// Without this arm an artifact run falls into the default below and
		// reads as a draft pull request with an empty reason, which is the
		// one thing it is not: it opens no pull request at all.
		b.WriteString("**Outcome:** artifacts — the deliverable is in this run's bucket, no pull request\n\n")
	default:
		fmt.Fprintf(&b, "**Outcome:** draft — %s\n\n", reasonText(rec.Reason))
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "**Note:** %s\n\n", n)
	}
	b.WriteString(triageStatusLine(rec))
	b.WriteString(stageTable(rec))
	b.WriteString(verifyTable(rec))
	b.WriteString(verifyScopeLine(rec))
	b.WriteString(verifyShardsLine(rec))
	if rec.Outcome == runstore.OutcomeArtifacts {
		b.WriteString(artifactsSection(rec))
	}
	if len(rec.Reviews) > 0 {
		parts := make([]string, 0, len(rec.Reviews))
		for _, r := range rec.Reviews {
			p := fmt.Sprintf("round %d: %s", r.Round, r.Verdict)
			if r.Tier != "" {
				p = r.Tier + " " + p
			}
			if r.Verdict != "ship" && r.Verdict != "none" {
				p += " (" + Plural(r.Findings, "finding") + ")"
			}
			parts = append(parts, p)
		}
		fmt.Fprintf(&b, "**Reviews:** %s\n\n", strings.Join(parts, "; "))
	}
	// The mode and the findings it let through, right under the reviews whose
	// rounds it decided: the line says what the run was held to, and the table
	// says what that left unfixed (docs/rigor-modes/implementation-plan.md
	// T4.2, D9, F19).
	b.WriteString(rigorLine(rec.Rigor))
	b.WriteString(toleratedSection(rec))
	b.WriteString(deferralsSection(rec))
	b.WriteString(testsLine(rec))
	b.WriteString(publicationsSection(rec))
	if rec.Cost != nil {
		b.WriteString(CostLine(*rec.Cost) + "\n\n")
	} else {
		fmt.Fprintf(&b, "**Cost:** $%.2f\n\n", rec.CostUSD)
	}
	b.WriteString(policyLine(rec.Policy))
	b.WriteString(messagesSection(rec, mem))
	if fu != nil {
		b.WriteString(followUpSection(fu, rec.Reason))
	}
	if tail != nil && len(tail.Lines) > 0 {
		text := strings.Join(tail.Lines, "\n")
		f := fence(text)
		fmt.Fprintf(&b, "**Log tail** (%s):\n\n", tail.Source)
		if tail.Hint != "" {
			fmt.Fprintf(&b, "%s\n\n", tail.Hint)
		}
		fmt.Fprintf(&b, "%stext\n%s\n%s\n\n", f, text, f)
	}
	fmt.Fprintf(&b, "Transcripts and verify records: `%s` in the runs bucket.\n", location)
	b.WriteString("\n" + gitprov.ReportMarker(rec.RunID) + "\n")
	return b.String()
}

// stageTable is the report's stage table: one row per stage the run recorded,
// naming the stage and the time it took. "" for a record that recorded none,
// which is every run that ended before its first stage.
//
// A triage row whose round failed or was skipped carries the mark
// triageRowStates answers instead of a bare name (D1846): the row said
// "triage 1s" for a call that bought no verdict, which is exactly the shape a
// reader took for a judge that ran. A skipped round's row shows no duration
// either — the cell reads "—" where every other row reads a time — because a
// duration cell over a round no call was made for is the same false reading in
// a different column (docs/triage.md). It is the table row the report's own
// line above it is read with, and the two are written from one record.
func stageTable(rec *runstore.Record) string {
	if len(rec.Stages) == 0 {
		return ""
	}
	rows := triageRowStates(rec)
	var b strings.Builder
	b.WriteString("| Stage | Duration |\n|---|---|\n")
	for i, s := range rec.Stages {
		d := time.Duration(s.DurationS * float64(time.Second)).Round(time.Second)
		cell := d.String()
		if rows[i].skipped {
			// No call ran for this round, so there is no time to show: a "0s"
			// cell would read as a judge that answered instantly, which is the
			// claim the mark beside it exists to refuse.
			cell = "—"
		}
		fmt.Fprintf(&b, "| %s%s | %s |\n", s.Name, rows[i].mark, cell)
	}
	b.WriteString("\n")
	return b.String()
}

// verifyTable is the report's table of the run's verify records: one row per
// `fugaro verify` invocation, in the order the run made them, under the stage
// table. The stage table folds every verification into the stage that ran it,
// so a reader of the report alone cannot say how much of the run went to
// building and testing — the fact the owner asked for on 2026-11-17.
//
// A count is what the wrapper read out of the JUnit reports, and only a test
// run reads any: a build or lint row counts zero, and a test run that found no
// report at all carries the wrapper's warning and zero counts too. Both leave
// the cell empty — "0 tests" over a suite nobody counted is the false reading
// stageTable's "—" exists to refuse.
//
// A `--rerun-failed` row does not read its count: the record copies the earlier
// record's tests, which stands for the selection it completes, so its cell says
// what it re-ran instead (rerunMark, D3504).
//
// The footer gives the time all the records add up to beside the run's own wall
// clock, so a reader can see whether making the suite faster is worth anything
// (verifyTimeLine). "" for a record carrying no verify records, which is every
// run that never called the wrapper and every review class run, unless an
// earlier run's test stands for its final commit.
func verifyTable(rec *runstore.Record) string {
	_, inherited := finalTest(rec)
	if len(rec.Verify) == 0 && inherited == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("| Verify | Head | Result | Tests | Duration |\n|---|---|---|---|---|\n")
	total := 0.0
	for _, v := range rec.Verify {
		state := v.Status()
		count := ""
		switch {
		case v.Rerun && v.Tests > 0:
			// A `--rerun-failed` record copies the earlier record's tests,
			// which stands for the selection it completes, so the cell says
			// what it re-ran instead of the suite it never ran (D3504, F8).
			count = fmt.Sprintf("re-ran %d of %d", len(v.Retried), v.Tests)
		case v.Tests > 0:
			count = Plural(v.Tests, "test")
		}
		// The kind and the head are text a record states, and a record is a
		// file inside the container the agent works in: inlineText is what
		// keeps a hand-written one from ending the cell, the row or the report
		// with a line of its own (the artifact table's rule, tableCode).
		fmt.Fprintf(&b, "| %s | %s | %s (exit %d) | %s | %s |\n",
			inlineText(string(v.Kind)), tableCode(inlineText(shortSHA(v.HeadSHA))),
			state, v.ExitCode, count, secsText(v.DurationS))
		total += v.DurationS
	}
	if rec.FinalVerifyReused > 0 {
		fmt.Fprintf(&b, "| final | %s | reused verify %d | | |\n", tableCode(inlineText(shortSHA(rec.HeadSHA))), rec.FinalVerifyReused)
	}
	if inherited != nil {
		count := ""
		if inherited.Tests > 0 {
			count = Plural(inherited.Tests, "test")
		}
		if sel := InheritedSelection(inherited); sel != "" {
			count = strings.TrimPrefix(count+", "+sel, ", ")
		}
		fmt.Fprintf(&b, "| inherited | `%s` | passed (from run %s, verify %d) | %s | |\n",
			shortGitHead(inherited.HeadSHA), tableCode(inlineText(task.ShortRun(inherited.RunID))), inherited.N, count)
	}
	b.WriteString("\n")
	if len(rec.Verify) > 0 {
		b.WriteString(verifyTimeLine(rec, total))
	}
	return b.String()
}

// verifyTimeLine is the line under the verify table: what the run's
// verifications add up to, and the share of the run's wall clock that is. It is
// the one figure neither table gives, since the stage table's rows cannot be
// added up to reach it — each of them times a stage its verifications sit
// inside, and the run's own clock also covers finalize.
//
// The share is left out rather than guessed when the record states no clock at
// all (wallClockSeconds): a rebase run records no stage and has no finished_at
// yet, so its total stands alone rather than over a zero.
func verifyTimeLine(rec *runstore.Record, total float64) string {
	line := "**Verify time:** " + secsText(total)
	if wall := wallClockSeconds(rec); wall > 0 {
		line += fmt.Sprintf(", %.0f%% of the run's %s wall clock", 100*total/wall, secsText(wall))
	}
	return line + "\n\n"
}

// verifyScopeLine is the report's one line naming the launch's verify scope:
// the -run filter and the packages it applied to, from the newest verify record
// that carries one, under the verify table. A launch names one scope for its
// whole run, so the line is said once however many of the run's records carry
// it. "" when no record does, which is every unscoped run and every record
// written before the field existed.
//
// The filter is the record's own text, and the record is a file the run's own
// agent can rewrite, so it goes through inlineText: a newline in it would end
// the line the report wrote — and the line after it would read as the report's
// own — and a mention or a marker in it must not reach the body as either.
func verifyScopeLine(rec *runstore.Record) string {
	for i := len(rec.Verify) - 1; i >= 0; i-- {
		if rec.Verify[i].ScopeFilter != "" {
			return "**Verify scoped to** `" + inlineText(rec.Verify[i].ScopeFilter) + "`\n\n"
		}
	}
	return ""
}

// verifyShardsLine is the report's account of the shards each verify ran (R10,
// spec §5): one line per verify record that carries them, naming the commit it
// read so two verifies read apart, and the launch's variables once under them
// (a launch sets one map for its whole run). "no shard selected" stands for a
// verify that ran none. "" for a run with no sharded verify, which reads as it
// always has.
//
// Every piece of a record's own text — a shard name, a why, a launch variable —
// goes through inlineText: the record is a file the run's own agent can
// rewrite, and the report is a comment on a pull request.
func verifyShardsLine(rec *runstore.Record) string {
	var b strings.Builder
	envDone := false
	for _, v := range rec.Verify {
		summary := ShardSummary(v, inlineText)
		if summary == "" {
			continue
		}
		label := "Shards"
		if v.Kind == verify.KindBuild {
			label = "Build shards"
		}
		fmt.Fprintf(&b, "**%s** on `%s`: %s\n", label, inlineText(shortSHA(v.HeadSHA)), summary)
		if !envDone {
			if env := ShardEnvText(v, inlineText); env != "" {
				fmt.Fprintf(&b, "**Shard env:** %s\n", env)
				envDone = true
			}
		}
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteString("\n")
	return b.String()
}

// ShardSummary names one verify record's shards in a line (R10): each shard
// that ran with why it did (changed, env, always, picked, failed), each
// skipped, or "no shard selected" when the record carries shards and none ran.
// "" for a record without shards, which renders as it always has. esc makes
// each piece of the record's own text — a shard name, a why — safe for the
// caller's output: the report's inlineText, the CLI's oneLine. The record is a
// file the run's own agent can rewrite, so nothing in it is trusted.
func ShardSummary(r verify.Record, esc func(string) string) string {
	if len(r.Shards) == 0 {
		return ""
	}
	parts := make([]string, 0, len(r.Shards))
	ran := false
	for _, s := range r.Shards {
		name := esc(s.Name)
		if s.Ran {
			ran = true
			parts = append(parts, name+" ran ("+esc(s.Why)+")")
		} else {
			parts = append(parts, name+" skipped")
		}
	}
	if !ran {
		return "no shard selected"
	}
	return strings.Join(parts, ", ")
}

// ShardEnvText names a verify record's launch variables in a line (R10), each
// through esc. "" when the launch set none.
func ShardEnvText(r verify.Record, esc func(string) string) string {
	if len(r.ShardEnv) == 0 {
		return ""
	}
	out := make([]string, 0, len(r.ShardEnv))
	for _, pair := range r.ShardEnv {
		out = append(out, esc(pair))
	}
	return strings.Join(out, ", ")
}

// runnerVerifiedTest is latestVerifiedTest over the records the runner itself
// marked (Runner, R8): the report's "Tests:" line and the branch's "verified"
// mark count only those, never a record the run's own agent wrote to the state
// directory (F26). Counting is strict, not a fallback: a run whose runner made
// no verify (budget exhausted, D3980) has no marked record, and an unmarked
// file there is the agent's — trusting it would let a forged record make the
// run read verified and flip a member pull request ready (R8, D3980).
func runnerVerifiedTest(records []verify.Record, sha, base string) *verify.Record {
	only := make([]verify.Record, 0, len(records))
	for _, r := range records {
		if r.Runner {
			only = append(only, r)
		}
	}
	return latestVerifiedTest(only, sha, base)
}

// wallClockSeconds is the run's elapsed time as its record states it: what
// StartedAt and FinishedAt span, or, when the record's ends do not state one,
// the sum of its stages. The report is written at the end of a run whose
// finished_at is stamped only after finalize, so a report rendered from the
// live record carries no ends and the stages are the whole of the clock it has
// (chainSeconds weighs the same pair). 0 for a record stating neither, which is
// a fixture read on its own; the footer then prints no share rather than divide
// by it.
func wallClockSeconds(rec *runstore.Record) float64 {
	var stages float64
	for _, s := range rec.Stages {
		if s.DurationS > 0 {
			stages += s.DurationS
		}
	}
	var elapsed float64
	if rec.FinishedAt != nil {
		elapsed = rec.FinishedAt.Sub(rec.StartedAt).Seconds()
	}
	if elapsed < 0 {
		elapsed = 0
	}
	return max(elapsed, stages)
}

// triageStatusLine is the one line the report carries above its stage table
// when a triage round bought no verdict (D1846): which review rounds bought
// none and what became of each call, and what the fail-safe did — every finding
// the mode's table blocks blocked, and the fixer was handed them as the round's
// own work. A pull request under it therefore carries a fix commit for findings
// no judge ever weighed, which is the fact a reader of the body cannot get from
// the table alone.
//
// A failed round and a skipped one are one sentence and not two, because they
// are one reading of one record's triage block and one statement of what the
// fail-safe did with it: each round's own clause says which of the two it was
// (runstore.TriageFailureClause, runstore.TriageSkipClause), and the clauses
// stand in the record's order, so a run that skipped a round and failed a later
// one reads in the order it happened.
//
// What each round's clause says is runstore's, which `fugaro diagnose` writes
// its own line with: a judge that answered nothing, a judge whose answer could
// not be read and a judge that was never asked are three different facts, and
// the two readers of the record must not tell them apart differently. The cause
// is escaped here and not there, because this line reaches a pull request's
// markdown body and that one a terminal (inlineText).
//
// "" for a record carrying no failed and no skipped round, which is every
// ordinary run and every record written before the cause existed: a round that
// answered has nothing to say here, and a line over no such round would read as
// one.
func triageStatusLine(rec *runstore.Record) string {
	if rec.Triage == nil {
		return ""
	}
	var parts []string
	for _, rnd := range rec.Triage.Rounds {
		switch {
		case rnd.Skipped:
			parts = append(parts, runstore.TriageSkipClause(rnd.Level, rnd.Round, inlineText(rnd.Cause)))
		case rnd.Failed:
			parts = append(parts, runstore.TriageFailureClause(rnd.Level, rnd.Round, inlineText(rnd.Cause)))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("**Triage:** %s, so the fail-safe blocked every finding the mode's table blocks.\n\n", strings.Join(parts, "; "))
}

// triageRowState is what a stage row of the report's table carries beyond its
// name: the mark a triage round's failure or skip puts after it, and whether
// that round was skipped — a skipped round made no call, so the row shows no
// duration for it either (stageTable, docs/triage.md).
type triageRowState struct {
	// mark is " (failed: <cause>)", " (failed)" for a round whose record kept
	// no cause — one written before the field existed, and the shape a
	// hand-edited record has — or triageSkippedMark. "" for every other row,
	// and for the rows of a record that triaged nothing.
	mark string
	// skipped is true for the row of a round the run did not ask at all.
	skipped bool
}

// triageSkippedMark is how a stage row says its triage round was not run: the
// short form of the one skip cause the runner writes
// (runstore.TriageCauseNoAccount), with the cause in full on the line above the
// table. A row is a table cell and the cause is a sentence naming two steps.
const triageSkippedMark = " (skipped: no account)"

// triageRowStates answers, for each row of rec.Stages, the mark that row
// carries where its triage round failed or was skipped, and whether that round
// was skipped.
//
// A row and a round are paired by the key the row carries -- the ordinal of the
// triage round it served (runstore.StageTiming.Ordinal, which is the round's own
// TriageRound.Ordinal) -- and never by position: the table has
// a row per *attempt*, and a stage whose model stream closed is run once more
// (stage's own retry), so counting rows and rounds back from the end marks a row
// with a failure that belongs to the round before or after it as soon as an extra
// attempt falls on the wrong side of a failed one. Both rows of a round that was
// retried carry its mark, because both are that round's own call.
//
// Nothing narrower is a key. The round number alone names two rounds as soon as
// a run reviews at two levels, since a level numbers its own rounds from 1
// (D1847); adding the level to it still names two rounds as soon as the run
// bounces, because a bounce runs the cheap loop again from its round 1 (D727),
// and keying on that pair marks a bounced level-1 round-1 row whose judge
// answered with the failure of the level-1 round 1 that bought no verdict before
// it. The ordinal is the run's own count of triage rounds, which nothing repeats.
//
// A record written before the rows carried the ordinal has rows no round can be
// paired with, and reads the failures and the skips from the line above the
// table, which is written from the rounds alone.
//
// The mark is the record's own cause through inlineText, because it reaches a
// markdown table cell: a cause carrying a `|` or a newline would end the row it
// sits in.
func triageRowStates(rec *runstore.Record) []triageRowState {
	states := make([]triageRowState, len(rec.Stages))
	if rec.Triage == nil {
		return states
	}
	byOrdinal := make(map[int]triageRowState, len(rec.Triage.Rounds))
	for _, rnd := range rec.Triage.Rounds {
		// The round's own ordinal, which is what its row carries, and not its
		// place in this list: NewTriage drops a round it cannot read and cuts
		// the block at its bound, so the two are the same only while the block
		// is whole — and a pairing read off the place would then hand a row the
		// failure of the round beside it.
		switch {
		case rnd.Skipped:
			byOrdinal[rnd.Ordinal] = triageRowState{mark: triageSkippedMark, skipped: true}
		case rnd.Failed && rnd.Cause == "":
			byOrdinal[rnd.Ordinal] = triageRowState{mark: " (failed)"}
		case rnd.Failed:
			byOrdinal[rnd.Ordinal] = triageRowState{mark: " (failed: " + inlineText(rnd.Cause) + ")"}
		}
	}
	for i, s := range rec.Stages {
		if s.Name != stageTriage {
			continue
		}
		if st, ok := byOrdinal[s.Ordinal]; ok {
			states[i] = st
		}
	}
	return states
}

// artifactsSection is the report's Artifacts section (design §9) for a
// mode: artifact run: what the render step did, the files the run uploaded
// with the probe's verdict on each, and the compute estimate the run's wall
// clock priced. The per-file table is written from the record's own
// artifacts, so a record that carries none (a release without the upload
// step, or a run that ended before it) says so rather than printing a header
// over nothing.
func artifactsSection(rec *runstore.Record) string {
	var b strings.Builder
	b.WriteString("#### Artifacts\n\n")
	if r := rec.Render; r != nil {
		exit := fmt.Sprintf("exit %d", r.ExitCode)
		if r.TimedOut {
			exit += ", timed out"
		}
		fmt.Fprintf(&b, "- **Render:** `%s` in the %s tree, %s, %s\n", r.Command, r.Tree, exit, secsText(r.DurationS))
		fmt.Fprintf(&b, "- **Command sha256:** `%s`\n", r.CommandSHA256)
		if c := rec.Cost; c != nil && c.ComputeEstimated {
			// The figure is priced from the run's wall clock (updateCost), so
			// it is never attributed to the render's seconds: a short render
			// on a long run would otherwise read as its own price.
			fmt.Fprintf(&b, "- **Compute:** $%.4f estimated from the run's wall clock, of which the render is %s\n", c.ComputeUSD, secsText(r.DurationS))
		}
	} else {
		b.WriteString("- **Render:** none recorded: the run ended before its render step ran.\n")
	}
	if len(rec.Artifacts) == 0 {
		// Reported, not silent: a render that matched none of the recipe's
		// globs is not an error by itself (design §8.4), so the record
		// carries no artifacts and this line is where a reader learns that
		// the run uploaded nothing rather than that the section is missing.
		b.WriteString("\n**Files:** none recorded: the run uploaded no artifacts (the render matched none of the recipe's `outputs.globs`, or the run ended before its upload step).\n\n")
		return b.String()
	}
	fmt.Fprintf(&b, "\n%d files, uploaded to this run's bucket under `%s`:\n\n", len(rec.Artifacts), runstore.ArtifactPrefix)
	b.WriteString("| Artifact | Bytes | sha256 | Type | Probe |\n|---|---|---|---|---|\n")
	for _, a := range rec.Artifacts {
		fmt.Fprintf(&b, "| %s | %d | `%s` | %s | %s |\n", tableCode(a.Name), a.Bytes, shortSum(a.SHA256), tableText(a.ContentType), probeCell(a))
	}
	b.WriteString("\nEach row is what the run's own record says the object at that name holds: download it and hash it to check the bytes arrived as rendered. In the Probe column, `ok` is the recipe's own `commands.probe` having exited zero on the whole set, `none` is a recipe that asked for no probe, and `—` is a record written before the probe step existed, which carries no verdict to read.\n\n")
	return b.String()
}

// probeCell is the table's probe column: what the probe step said about this
// artifact. "none" is the recipe's own answer when it asked for no probe —
// the record carries {ran: false, exit_code: -1}, and the column says so
// rather than leaving a reader to infer it from an empty cell. A recorded
// non-zero exit code is printed as such rather than folded into "ok": the
// table must never claim a check passed when the record says it did not.
//
// A record with NO verdict is a third thing and gets a third answer. It is a
// record written before the probe step existed (the schema's own description
// of the absent key), and what the run knows about it is that nothing was
// recorded — not that the recipe asked for no probe. Rendering it "none"
// would put the recipe's intent into a record that cannot know it.
func probeCell(a runstore.ArtifactFile) string {
	switch {
	case a.Probe == nil:
		return "—"
	case !a.Probe.Ran:
		return "none"
	case a.Probe.ExitCode == 0:
		return "ok"
	default:
		return fmt.Sprintf("exit %d", a.Probe.ExitCode)
	}
}

// shortSum is a sha256 as a report row shows it: the first twelve hex
// characters, which is what a reader compares by eye. The full hash is in
// result.json, which is what a reader verifies with.
func shortSum(sum string) string {
	const n = 12
	if len(sum) > n {
		return sum[:n]
	}
	return sum
}

// secsText is a recorded duration in seconds for a report line.
func secsText(s float64) string {
	return time.Duration(s * float64(time.Second)).Round(time.Second).String()
}

// rigorLine is the mode the run resolved as the report prints it: the block's
// own words (runstore.RigorRecord.Line, which `fugaro diagnose` prints too)
// under the report's label, so the pull request and the diagnosis cannot say
// different things about one fact.
//
// "" for a record carrying no block, which is every run that resolved no mode
// and every record written before the field existed: an absent answer is not
// the built-in default, and a line claiming one would name a mode nobody
// resolved (D18's one-value rule).
func rigorLine(rg *runstore.RigorRecord) string {
	if rg == nil {
		return ""
	}
	return "**Rigor:** " + rg.Line() + "\n\n"
}

// toleratedSection is the report's list of the findings the run's resolved
// mode let through (T4.2, D9, F19): the block `fugaro diagnose --json` prints
// back from the record under `tolerated`, one row per finding — the score the
// mode's table read, the word a person reads for it, the mode that tolerated it
// and the reviewer's own words for the finding — so the pull request says what
// was left unfixed and not only how many findings the round had.
//
// "" for a record carrying no block, which is every run that tolerated
// nothing: an absent block is a different fact from a block that lists none,
// and a section over an empty list would claim a decision no mode made.
//
// "" too for a round the mode blocked. The record keeps the tolerated half of
// every round the split scored, a mixed round's included, while the body names
// what was tolerated only where the round was let through whole (prflow.go
// toleratedPart): a table over that half would claim a decision Decide never
// made, and it is the round's own count printed above it that a reader goes by.
//
// A record carrying an accepted block (the owner's ruling of 2026-11-08) gets
// the same table under "#### Accepted at the stop" and a line naming the mode
// and the half of the stop rule that ended the run's review: the entries are
// the ones the stop accepted, the tolerated block beside them holding the same
// ones, and the heading and the line are what keep a reader from taking
// findings a stop left for findings a review waved through.
// ownerSection is the report's Waiting-on-you list (OD1): the findings the
// run's review left that only the repository's owner can settle, one line per
// decision — the file the reviewer named and its own sentence — so the report
// says what a person has to answer and not only that the run is waiting. The
// same lines the pull request's status section carries (prflow.go ownerPart).
//
// "" for a record carrying no block, which is every run that is not waiting on
// one: the reason above already says how many, and an empty list would claim
// the run is waiting on nothing.
//
// Both fields are the reviewer's own text about an untrusted diff, so both go
// through inlineText: a sentence carrying a newline would end its own bullet,
// and a mention or a marker in one must not reach the report as either.
func ownerSection(rec *runstore.Record) string {
	od := rec.OwnerDecisions
	if od == nil || len(od.Decisions) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("**Waiting on you**\n\n")
	for _, d := range od.Decisions {
		if d.File != "" {
			fmt.Fprintf(&b, "- `%s`: %s\n", inlineText(d.File), inlineText(d.Summary))
			continue
		}
		fmt.Fprintf(&b, "- %s\n", inlineText(d.Summary))
	}
	if od.Total > len(od.Decisions) {
		fmt.Fprintf(&b, "- and %s more; the run's record lists %d of them\n", Plural(od.Total-len(od.Decisions), "decision"), len(od.Decisions))
	}
	b.WriteString("\n")
	return b.String()
}

func toleratedSection(rec *runstore.Record) string {
	tf := rec.Tolerated
	if tf == nil || len(tf.Findings) == 0 {
		return ""
	}
	// The split is a partition of the round (rigor.Split), so the findings the
	// record counts as tolerated are all of them — the only count a round the
	// mode let through whole can leave — and fewer of them is a round Decide
	// blocked on the rest. The comparison is against the record's own total
	// rather than the rows, which the cap can shorten.
	last := seniorReview(rec.Reviews)
	if ac := rec.Accepted; ac != nil {
		// Which round the block is the split of is the accepted block's own
		// fact, and it is the only reader that can be right here: the round the
		// stop ended on is level 1's where the stop cut every outer level before
		// it started (firstLineStop, item 6b), and seniorReview skips exactly
		// that round — the block would be dropped, or compared against an outer
		// level's older round, and a run the ruling merges as-is would file
		// nothing.
		last = decidingRound(rec.Reviews, ac.Round)
	}
	// The record's count also holds the findings about a person's commit, which
	// no mode tolerates, so a round that has some is whole when the run is ready.
	_, person := rec.Deferred.Split()
	if last == nil || tf.Total != last.Findings && (person == nil || rec.Outcome != runstore.OutcomeReady) {
		return ""
	}
	var b strings.Builder
	// The same table under the heading that says which list it is. A run that
	// accepted these findings at its stop carries both blocks, and they hold
	// the same entries (finalize writes them from one split); the accepted
	// block is the one that adds the two facts a reader needs not to mistake
	// them for findings the mode waved through — the mode, and the half of the
	// stop rule that ended the run's rounds (runstore.AcceptedFindings, the
	// owner's ruling of 2026-11-08).
	if ac := rec.Accepted; ac != nil {
		b.WriteString("#### Accepted at the stop\n\n")
		fmt.Fprintf(&b, "The run's review ended at the stop rule's %s and the mode %s accepts these findings at the stop: they are left for a follow-up rather than fixed.\n\n",
			inlineText(ac.At), inlineText(string(ac.Mode)))
	} else {
		b.WriteString("#### Tolerated\n\n")
	}
	b.WriteString("| Label | Likelihood | Impact | Fix cost | Class | Mode | Finding |\n|---|---|---|---|---|---|---|\n")
	for _, f := range tf.Findings {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %s | %s | %s |\n",
			tableText(string(f.Label)), f.Likelihood, f.Impact, f.FixCost,
			tableText(string(f.Class)), tableText(string(f.Mode)), toleratedCell(f.Title))
	}
	if tf.Total > len(tf.Findings) {
		// The table is not the whole answer, and it says so rather than
		// passing its last row off as the last finding the mode tolerated.
		// The gap is not always the record's cap (runstore.MaxTolerated):
		// NewTolerated also drops an entry it cannot read, so the rows are
		// "some of" the total and never "the first" of it.
		fmt.Fprintf(&b, "\n%s tolerated in all; the record lists %d of them.\n", Plural(tf.Total, "finding"), len(tf.Findings))
	}
	b.WriteString("\n")
	return b.String()
}

// deferralsSection is the report's list of the findings the run did not fix
// and left to a follow-up (T-TR9, D1843): the same lines the pull request's
// status section carries, under the report's own heading, plus the command
// that files them.
//
// "" for a record carrying no block, which is every run that deferred nothing
// — and for a block holding no entry, which a hand-edited record can carry: a
// section over an empty list would claim a decision no run made.
func deferralsSection(rec *runstore.Record) string {
	df, person := rec.Deferred.Split()
	out := ""
	if df != nil && df.Total > 0 {
		out = "#### Deferred (follow-ups)\n\n" + deferralLines(df) + "\n" + followupsLine(rec.RunID) + "\n"
	}
	if person != nil {
		out += "#### " + personDeferralsHead + "\n\n" + deferralLines(person) + "\n"
	}
	return out
}

// personDeferralsHead heads the findings about a person's commits, which are
// listed apart because `fugaro followups` files the other list and not this.
const personDeferralsHead = "On a person's commits (not filed as follow-ups)"

// deferralLines is one line per finding whose deferral took effect: the key it
// is known by (the one a follow-up task carries), the reviewer's own summary
// of the finding and the one-line why the deferral took effect, with a line
// saying how many more the run deferred where the record's cap cut the list
// (runstore.MaxDeferred). The pull request's status section and the report
// carry the same lines, which is why they are built here once and not in
// either renderer.
//
// The summary and the why are the reviewer's and the judge's words about an
// untrusted diff, and the record is launcher-writable, so both go through
// inlineText: a sentence carrying a newline would end its own bullet — and a
// line after it would be read as Markdown of the report's — and a mention or a
// marker in one must not reach the report as either.
func deferralLines(df *runstore.DeferredFindings) string {
	var b strings.Builder
	for _, f := range df.Findings {
		fmt.Fprintf(&b, "- `%s`: %s — %s\n", inlineText(f.Key), inlineText(f.Summary), inlineText(f.Reason))
	}
	if df.Total > len(df.Findings) {
		// The list is not the whole answer, and it says so rather than passing
		// its last line off as the last finding the run deferred. The gap is
		// not always the record's cap: NewDeferred also drops an entry a
		// follow-up cannot be built from, so what is unlisted is "some of" the
		// total and never the run's last ones.
		fmt.Fprintf(&b, "- and %s the record does not list, of %s this run deferred\n",
			Plural(df.Total-len(df.Findings), "finding"), Plural(df.Total, "finding"))
	}
	return b.String()
}

// followupsLine is the sentence both the pull request and the report end the
// deferral list with: the command that turns the findings into follow-up tasks
// (T-TR10), which refuses until the pull request is merged, so the sentence
// says whose act the merge is (D1842: a run marks its pull request ready and
// never merges it) and names the run exactly, because a lookup resolves an
// ending only once one accepts it.
func followupsLine(runID string) string {
	return fmt.Sprintf("Run `fugaro followups %s` after merging: it turns these findings into follow-up tasks, and refuses until this pull request is merged.\n", inlineText(runID))
}

// toleratedCell renders a reviewer's title into the one table cell it can
// break. The title is the reviewer's own text: a newline in it would end the
// row, and the line after it would be read as Markdown of its own — a title
// opening "# " becomes a heading — so its whitespace is flattened first. What
// is left is a value the render's own text chose, like an artifact's name, so
// it goes through tableCode: the pipe that would slide the columns is escaped
// and the fence is longer than any backtick run in it.
func toleratedCell(title string) string {
	return cellText(title)
}

// cellText is a value a record states of its own, rendered into one cell of a
// table: its whitespace is flattened, so a newline in it cannot end the row
// and have the line after it read as Markdown of the report's, and it goes
// through tableCode, so a pipe cannot slide the columns and the value cannot
// close the code span it sits in. The record's values are the untrusted ones —
// it is a file the run's own agent can rewrite (F20) — and a report is posted
// as a comment on a pull request.
func cellText(s string) string {
	return tableCode(strings.Join(strings.Fields(s), " "))
}

// testsLine is the report's account of the suite on the final commit: the run
// writes nothing after the commit it tested (finalize), so the only way the
// final commit is not the tested one is the leftover work finalize committed,
// and that is a draft whose reason says so rather than a line here. It reads
// the record Decide reads (latestVerifiedTest) through runnerVerifiedTest, so a
// stage's own verify — which covers the change since the last passing one and
// not the run — never stands in for the whole-run one the reason "no verified
// test run on the final commit" is about, and a record the agent wrote to the
// state directory never stands in for the runner's own (F26, R8).
func testsLine(rec *runstore.Record) string {
	last, inherited := finalTest(rec)
	if inherited != nil {
		s := fmt.Sprintf("**Tests:** passed on %s (from run `%s`; %s%s)", shortGitHead(inherited.HeadSHA),
			inlineText(task.ShortRun(inherited.RunID)), Plural(inherited.Tests, "test"), flakyText(inherited.Flaky))
		if sel := InheritedSelection(inherited); sel != "" {
			s += ". Tests: " + sel + "; full CI is the backstop"
		}
		return s + "\n\n"
	}
	if last == nil {
		return "**Tests:** no recorded test run on the final commit\n\n"
	}
	status := last.Status()
	sha := last.HeadSHA
	if len(sha) > 7 {
		sha = sha[:7]
	}
	s := fmt.Sprintf("**Tests:** %s on %s (%s, %s", status, sha, Plural(last.Tests, "test"), Plural(last.Failures, "failure"))
	if len(last.Flaky) > 0 {
		s += ", flaky: " + strings.Join(last.Flaky, ", ")
	}
	s += ")"
	before := "passed"
	if names := excusedTests(rec.Verify, last); len(names) > 0 {
		before = "run" // an excused file did not pass
		s += ". Excused, already failing in CI: " + excusedNames(names)
	}
	if sel := last.TestSelection; sel != nil {
		if sel.Selected == 0 && sel.PassedBefore == 0 {
			s += ". Tests: no tests selected"
		} else {
			s += ". Tests: " + selectedText(sel.Selected, sel.Total)
			if sel.PassedBefore > 0 {
				s += fmt.Sprintf(", %d %s before", sel.PassedBefore, before)
			}
		}
		s += "; full CI is the backstop"
	}
	return s + "\n\n"
}

func selectedText(selected, total int) string {
	return fmt.Sprintf("%d of %d selected", selected, total)
}

// InheritedSelection is how much of the tests an inherited selection ran, ""
// for a pass of the whole change: a reader is never shown the one as the other.
func InheritedSelection(iv *runstore.InheritedVerify) string {
	if iv.Total == 0 {
		return ""
	}
	return selectedText(iv.Selected, iv.Total)
}

// excusedTests is the failures excused in last and in the records it rests on:
// the chain of bases of a `since` record, and, for a selection that is covered
// or was shortened, the selected records on its commit.
func excusedTests(records []verify.Record, last *verify.Record) []string {
	var out []string
	add := func(r *verify.Record) {
		if r.Excused {
			out = append(out, r.Failed...)
		}
	}
	seen := map[string]bool{}
	for r := last; r != nil && !seen[r.HeadSHA]; {
		seen[r.HeadSHA] = true
		add(r)
		var base string
		if r.Scope == verify.ScopeSince && r.BaseSHA != nil {
			base = *r.BaseSHA
		}
		covered := r.TestSelection != nil && (r.TestSelection.Covered || r.TestSelection.PassedBefore > 0)
		head := r.HeadSHA
		r = nil
		for i := range records {
			v := &records[i]
			if !v.Runner || v.Kind != verify.KindTest || !v.CleanTree {
				continue
			}
			if covered && v.HeadSHA == head && v.TestSelection != nil {
				add(v)
			}
			if v.HeadSHA == base && v.Good() {
				r = v
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// excusedShown bounds the names the report's line carries.
const excusedShown = 20

func excusedNames(names []string) string {
	shown := make([]string, 0, excusedShown)
	for _, n := range names[:min(len(names), excusedShown)] {
		shown = append(shown, inlineText(plainName(n)))
	}
	s := strings.Join(shown, ", ")
	if len(names) > excusedShown {
		s += fmt.Sprintf(" and %d more", len(names)-excusedShown)
	}
	return s
}

// finalTest is the test that stands for the final commit: the run's own, else
// the inherited one of that commit. Both are nil when there is none.
func finalTest(rec *runstore.Record) (*verify.Record, *runstore.InheritedVerify) {
	last := runnerVerifiedTest(rec.Verify, rec.HeadSHA, "")
	if rec.FinalVerifyReused > 0 {
		// The record holds no frozen base to rebuild the chain from, so the
		// reuse the run recorded names the verify it trusted.
		for i := range rec.Verify {
			if v := &rec.Verify[i]; v.Runner && v.N == rec.FinalVerifyReused && v.HeadSHA == rec.HeadSHA {
				last = v
			}
		}
	}
	if iv := rec.InheritedVerify; last == nil && iv != nil && iv.HeadSHA == rec.HeadSHA {
		return nil, iv
	}
	return last, nil
}

// ShownInherited is the inherited test a reader is shown in place of own, the
// run's own records: nil when the head the run reports is another, or own holds
// a test of it. A run still going reports no head yet, so any test of its own
// is the newer news.
func ShownInherited(rec *runstore.Record, own []verify.Record) *runstore.InheritedVerify {
	iv := rec.InheritedVerify
	if iv == nil || cmp.Or(rec.HeadSHA, rec.PushedHead, iv.HeadSHA) != iv.HeadSHA {
		return nil
	}
	if slices.ContainsFunc(own, func(v verify.Record) bool {
		return v.Kind == verify.KindTest && (rec.HeadSHA == "" || v.HeadSHA == iv.HeadSHA)
	}) {
		return nil
	}
	return iv
}

// PublicationLines is one `name version status` line per publication of a
// record, in its order, each value through esc. The record is a file the run's
// job wrote, so a name listed twice keeps both entries, marked: neither is the
// one to believe. A usable entry's reason follows it: a later commit was not
// published.
func PublicationLines(pubs []runstore.Publication, esc func(string) string) []string {
	seen := map[string]int{}
	for _, p := range pubs {
		seen[safetext.Field(p.Name)]++
	}
	// A value with nothing printable is "-": an empty code span would let the
	// next value out of its own.
	show := func(s string) string {
		if safetext.Field(s) == "" {
			return "-"
		}
		return esc(s)
	}
	lines := make([]string, len(pubs))
	for i, p := range pubs {
		lines[i] = show(p.Name) + " " + show(p.Version) + " " + show(string(p.Status))
		if seen[safetext.Field(p.Name)] > 1 {
			lines[i] += " (name listed more than once)"
		}
		if publicationGood(p) && safetext.Field(p.Reason) != "" {
			lines[i] += ": " + esc(p.Reason)
		}
	}
	return lines
}

func publicationsSection(rec *runstore.Record) string {
	if len(rec.Publications) == 0 {
		return ""
	}
	lines := PublicationLines(rec.Publications, func(s string) string { return cellText(safetext.Field(s)) })
	return "**Publications:**\n\n- " + strings.Join(lines, "\n- ") + "\n\n"
}

// tableText renders a value into a markdown table cell. A pipe ends the cell
// — every value after it slides a column, so a reader sees the render's text
// where the run's account should be — and GFM's own escape for it is a
// backslash, which is why the value is escaped rather than the row rebuilt.
// An artifact's name is the render's to choose, so this is reachable: the
// sanitiser refuses control characters and keeps punctuation.
func tableText(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

// tableCode is tableText as a code span, which is how the report shows a name
// or a hash. A backtick inside the value would end the span, so the fence is
// one backtick longer than the longest run of them in the value, and a value
// that starts or ends with one gets GFM's own padding space, which the code
// span's rule strips again.
func tableCode(s string) string {
	fence := "`"
	if n := longestRun(s, '`'); n > 0 {
		fence = strings.Repeat("`", n+1)
	}
	body := tableText(s)
	if strings.HasPrefix(body, "`") || strings.HasSuffix(body, "`") {
		body = " " + body + " "
	}
	return fence + body + fence
}

// longestRun is the length of the longest run of c in s.
func longestRun(s string, c rune) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == c {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// fence returns a backtick fence longer than any backtick run in s, so s
// cannot end the code block early.
func fence(s string) string {
	return strings.Repeat("`", max(3, longestRun(s, '`')+1))
}

// writeFenced writes s as a block of the report's own markdown, in a fence
// longer than any run of backticks in it. That fence is what keeps s from
// ending its own block: the text is a person's words, and a line of them after
// a fence it closed would be read as the report's own (F19).
func writeFenced(b *strings.Builder, s string) {
	f := fence(s)
	fmt.Fprintf(b, "%s\n%s\n%s\n\n", f, s, f)
}

// messagesSection is the report's Messages section: what became of every
// message the run read — its number, its sender, the flags it asked for, its
// fate and the stage it reached (F13, rule 5) — the text of each as mem holds
// it, and, for one the run never delivered, the command that sends it in a new
// run (F19, rule 5).
//
// "" for a run carrying no message, which is every run that received none and
// every record written before the block existed: a report without messages is
// byte for byte the report it always was.
func messagesSection(rec *runstore.Record, mem *ReportMessages) string {
	if rec.Messages == nil || len(rec.Messages.Messages) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("#### Messages\n\n")
	b.WriteString("| # | Sender | Flags | Fate | Stage |\n|---|---|---|---|---|\n")
	for _, d := range rec.Messages.Messages {
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n",
			d.Seq, senderCell(d.SentBy), flagsCell(d.Flags), stateCell(string(d.State)), stageCell(d.Stage))
	}
	b.WriteString("\n")
	for _, d := range rec.Messages.Messages {
		// The words the person typed, cleaned as every other text the run
		// shows is: the report is posted on a pull request and stored in a
		// file, and a control character or a bidi override in it is neither.
		text := safetext.MultiLine(mem.text(d.Seq))
		if text == "" {
			continue
		}
		fmt.Fprintf(&b, "**Message %d**:\n\n", d.Seq)
		writeFenced(&b, text)
		if d.State != runmsg.StateUndelivered {
			continue
		}
		if slices.Contains(d.Flags, runmsg.FlagPause) {
			// The run answered this one: it suspended itself, and the record's
			// reason says so beside the state. There is nothing to send again
			// — the ask is being acted on (pauseStopped, yield.go).
			continue
		}
		if mem == nil || mem.PR == 0 {
			// No pull request was opened, so there is nothing to continue:
			// the text above is the whole answer, to send in a new run (F19).
			continue
		}
		b.WriteString("Send it in a new run:\n\n")
		writeFenced(&b, undeliveredLine(mem.Repo, mem.PR, text))
	}
	return b.String()
}

// senderCell is a message's sender in the section's table. The name is what
// the sender states about itself and is display only — the bucket's own IAM,
// never this field, is what makes a message unforgeable (F1, D2940) — so it
// goes through the report's inline escaping like any other text a record
// carries into a table cell. "—" for a message that names none, which a
// hand-written object can be.
func senderCell(sender string) string {
	if sender == "" {
		return "—"
	}
	return tableCode(inlineText(sender))
}

// flagsCell is the flags a message asked for; "—" for a message that asked for
// none. The set is closed at the message object (runmsg.check), and the record
// beside it is not: the record is a file the run's own agent can rewrite
// (F20), so what it states goes into the cell through cellText like the
// reviewer text toleratedCell renders.
func flagsCell(flags []string) string {
	if len(flags) == 0 {
		return "—"
	}
	return cellText(strings.Join(flags, ", "))
}

// stateCell is what became of a message, for the reason flagsCell is: the
// record states it, and the record is the run's own write (F20).
func stateCell(state string) string {
	return cellText(state)
}

// stageCell is the coder stage a message reached; "—" for one the run never
// delivered, which has no stage to name.
func stageCell(stage string) string {
	if stage == "" {
		return "—"
	}
	return tableCode(inlineText(stage))
}

// undeliveredLine is the command that sends an undelivered message in a new
// run (F19, rule 5). Every part of it is handed in by the caller from the
// runner's memory, because a run can rewrite anything under its own prefix.
// The repository is named so that pasting the line does not follow up a pull
// request of whatever checkout it is pasted in, and the text goes after "--",
// quoted with the quoter this program prints its own commands with, so a text
// that begins with "-" is never read as a flag and a text carrying a space, a
// quote or a "$" stays one argument that runs nothing of its own.
func undeliveredLine(repo string, pr int, text string) string {
	return fmt.Sprintf("fugaro run --pr %d --repo %s -- %s", pr, shellword.Quote(repo), shellword.Quote(text))
}

// followUpSection renders fu; reason is why the run ended a draft.
func followUpSection(fu *FollowUpSection, reason string) string {
	var b strings.Builder
	b.WriteString("#### Follow-up\n\n")
	// The run this follow-up continued is named by its short ID like every
	// other run a person reads about here; which run it is stays whole in the
	// record's own `previous_run` (D1705).
	fmt.Fprintf(&b, "- **Previous run:** `%s`\n", task.ShortRun(fu.PreviousRun))
	if fu.Session != "" {
		fmt.Fprintf(&b, "- **Session:** %s", fu.Session)
		if fu.SessionNote != "" {
			fmt.Fprintf(&b, " (%s)", fu.SessionNote)
		}
		b.WriteString("\n")
	}
	if len(fu.Authors) == 0 {
		b.WriteString("- **Comments:** no trusted comments; acting on the launcher's instructions only\n")
	} else {
		total, names := 0, make([]string, 0, len(fu.Authors))
		for _, name := range slices.Sorted(maps.Keys(fu.Authors)) {
			total += fu.Authors[name]
			about := []string{fmt.Sprint(fu.Authors[name])}
			for _, why := range fu.AuthorReasons[name] {
				about = append(about, followup.ReasonText(why))
			}
			names = append(names, fmt.Sprintf("%s (%s)", followup.MarkdownName(name), strings.Join(about, ", ")))
		}
		fmt.Fprintf(&b, "- **Comments used:** %d, by %s\n", total, strings.Join(names, ", "))
	}
	switch n := max(fu.UntrustedAuthorCount, len(fu.UntrustedAuthors)); {
	case fu.AuthorUnknown:
		fmt.Fprintf(&b, "- **Not used:** %s; the provider did not name the pull request's author, so no comment could be trusted\n", Plural(fu.UntrustedComments, "comment"))
	case n > 0:
		names := make([]string, len(fu.UntrustedAuthors))
		for i, name := range fu.UntrustedAuthors {
			names[i] = followup.MarkdownName(name)
		}
		fmt.Fprintf(&b, "- **Not used:** %s by %s", Plural(fu.UntrustedComments, "comment"), Plural(n, "untrusted author"))
		if len(names) > 0 {
			fmt.Fprintf(&b, " (%s", strings.Join(names, ", "))
			if n > len(names) {
				fmt.Fprintf(&b, ", and %d more", n-len(names))
			}
			b.WriteString(")")
		}
		b.WriteString("\n- Once someone counts, ask them to comment again: earlier conversation comments are not read later.\n")
	}
	for _, note := range fu.TrustNotes[:min(len(fu.TrustNotes), runstore.MaxTrustNotes)] {
		fmt.Fprintf(&b, "- **Note:** %s\n", reasonText(note))
	}
	if fu.MarkersFromAnyone {
		b.WriteString("- **Note:** the provider could not tell Fugaro's own comments apart, so Fugaro's markers were honoured from every author\n")
	}
	if fu.NoNewCommits {
		b.WriteString("- **Commits:** no new commits; the branch is where this run started\n")
	}
	if fu.MovedToDraft {
		fmt.Fprintf(&b, "- **Draft:** was ready; moved back to draft because %s\n", reasonText(reason))
	}
	b.WriteString("\n")
	if hb := strings.TrimSpace(fu.HandBack); hb != "" {
		b.WriteString(hb)
		b.WriteString("\n\n")
	}
	if answer := strings.TrimSpace(fu.Answer); answer != "" {
		b.WriteString("**What the agent says it did** (`followup.md`):\n\n")
		for _, l := range strings.Split(answer, "\n") {
			b.WriteString(strings.TrimRight("> "+l, " ") + "\n")
		}
		b.WriteString("\n")
	} else {
		b.WriteString("The agent wrote no `followup.md`.\n\n")
	}
	return b.String()
}

// policyLine is the report's note that the run dropped values a layer wrote:
// the fugaro.yaml values looser than the limits in force, one entry per key,
// and the stage timeouts the run's own timeouts.stage bounds at least as
// tightly (T7.6), which are not looser than a limit but get a sentence of
// their own so the report does not call them one. Empty when nothing was.
//
// The stage-timeout sentence is for the entries Clamped marks, and only those.
// A stage timeout a tighter layer capped is a merge entry like any other — its
// key, source and from can read exactly like a clamp's — and it takes the
// "looser than the project's limits" sentence, as it should; a key that has
// both shapes gets a part in each sentence.
func policyLine(p *runstore.PolicyRecord) string {
	if p == nil || len(p.Ignored) == 0 {
		return ""
	}
	type entry struct{ first, last runstore.PolicyIgnored }
	seen, order, fromDefault := map[string]*entry{}, []string{}, false
	// The clamped entries, kept apart: the drop's why is the run's own bound
	// and never "looser than the project's limits" (the value can come from
	// the project layer itself), so they must not join the sentence below.
	var clampedKeys []string
	clamped := map[string]runstore.PolicyIgnored{}
	for _, ig := range p.Ignored {
		if ig.Clamped {
			if _, ok := clamped[ig.Key]; !ok {
				clampedKeys = append(clampedKeys, ig.Key)
			}
			clamped[ig.Key] = ig
			continue
		}
		fromDefault = fromDefault || ig.From == policy.SourceDefaultBranch
		if e := seen[ig.Key]; e != nil {
			e.last = ig
			continue
		}
		seen[ig.Key] = &entry{ig, ig}
		order = append(order, ig.Key)
	}
	var b strings.Builder
	if n := len(order); n > 0 {
		parts := make([]string, n)
		for i, k := range order {
			e := seen[k]
			parts[i] = fmt.Sprintf("%s %s -> %s", PolicyKeyPath(k), policyValue(k, e.first.Value), policyValue(k, e.last.Effective))
		}
		where, limits := " on this branch", "the project's limits"
		if fromDefault {
			where, limits = "", "the limits set above them"
		}
		were := "were"
		if n == 1 {
			were = "was"
		}
		fmt.Fprintf(&b, "**Policy:** %s from fugaro.yaml%s %s looser than %s and %s ignored (%s)\n\n",
			Plural(n, "value"), where, were, limits, were, strings.Join(parts, "; "))
	}
	if n := len(clampedKeys); n > 0 {
		parts := make([]string, n)
		for i, k := range clampedKeys {
			ig := clamped[k]
			parts[i] = fmt.Sprintf("%s %s from %s -> %s",
				PolicyKeyPath(k), policyValue(k, ig.Value), policyFrom(ig.From), policyValue(k, ig.Effective))
		}
		were := "were"
		if n == 1 {
			were = "was"
		}
		fmt.Fprintf(&b, "**Policy:** the run's own timeouts.stage bounds a stage at least as tightly as the stage timeout asked for, so %s %s ignored (%s)\n\n",
			Plural(n, "value"), were, strings.Join(parts, "; "))
	}
	return b.String()
}

// policyFrom names the layer that asked for a dropped stage timeout, as
// PolicyIgnored.From spells it (the ceiling there is the project layer's
// governance, which the run drops when its own timeouts.stage is tighter).
func policyFrom(from string) string {
	switch from {
	case policy.SourceCeiling:
		return "the project layer"
	case policy.SourceDefaultBranch:
		return "the default branch's fugaro.yaml"
	default:
		return "fugaro.yaml on this branch"
	}
}

// policyValue is a limit's value for the report. An allow-list's models come
// from a branch, so they are quoted as code; the numbers and modes are ours.
func policyValue(key, v string) string {
	if v == "" {
		return "none"
	}
	if key == policy.KeyAllowedModels {
		return config.CodeSpan(v)
	}
	return v
}

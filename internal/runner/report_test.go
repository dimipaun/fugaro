package runner

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// toleratedRec is a record whose mode let one finding through: the shape
// T4.2's report reads back.
func toleratedRec(findings []runstore.ToleratedFinding) *runstore.Record {
	return &runstore.Record{
		RunID:   "20261027-120000-abcd",
		Outcome: runstore.OutcomeReady,
		Rigor: &runstore.RigorRecord{
			Level: rigor.Pro, From: rigor.FromRepo, At: runstore.RigorAtFinalize, Revision: "origin/main",
		},
		Reviews:   []runstore.ReviewSummary{{Round: 1, Tier: runstore.TierSenior, Verdict: "changes", Findings: len(findings)}},
		Tolerated: runstore.NewTolerated(findings),
	}
}

// TestReportOmitsToleratedForARoundTheModeBlocked: a round that left a
// blocking finding beside a tolerated one is a round Decide did not tolerate,
// and the pull request's body says so in the round's own count rather than
// naming anything tolerated. The report's table must not claim what the body
// leaves out: what the mode tolerated is the whole round or nothing (D7, F4).
func TestReportOmitsToleratedForARoundTheModeBlocked(t *testing.T) {
	tol, blocked := tiny, big
	rec := &runstore.Record{
		RunID:   "20261027-120000-abcd",
		HeadSHA: "abc",
		Outcome: runstore.OutcomeDraft,
		Rigor: &runstore.RigorRecord{
			Level: rigor.Startup, From: rigor.FromRepo, At: runstore.RigorAtFinalize, Revision: "origin/main",
		},
		Reviews: []runstore.ReviewSummary{{Round: 2, Tier: runstore.TierSenior, Verdict: "changes", Findings: 2}},
		Tolerated: runstore.NewTolerated([]runstore.ToleratedFinding{{
			Title: "unbounded retry loop in the fetch", Mode: rigor.Startup,
			Likelihood: tol.Likelihood, Impact: tol.Impact, FixCost: tol.FixCost, Class: tol.Class,
		}}),
	}
	pol := FindingsPolicy{Mode: rigor.Startup, Round: 2, Tolerated: []rigor.Score{tol}, Blocking: []rigor.Score{blocked}}
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: rec.HeadSHA, CleanTree: true, Passed: true}
	dec := decide([]verify.Record{pass}, rec.HeadSHA, seniorReview(rec.Reviews), pol, nil)
	ready, reason := dec.Ready, dec.Reason
	if ready {
		t.Fatalf("the round was tolerated: %q", reason)
	}
	rec.Reason = reason

	got := Report(rec, "runs/acme-app/20261027-120000-abcd/", nil)
	if !strings.Contains(got, "**Outcome:** draft — "+reason) {
		t.Errorf("the report does not carry the round the mode blocked:\n%s", got)
	}
	if !strings.Contains(got, "**Reviews:** senior round 2: changes (2 findings)") {
		t.Errorf("the report lost the round's own count:\n%s", got)
	}
	if !strings.Contains(got, "**Rigor:** "+rec.Rigor.Line()) {
		t.Errorf("the report lost the mode line:\n%s", got)
	}
	for _, claim := range []string{"#### Tolerated", "| Label |", "unbounded retry loop"} {
		if strings.Contains(got, claim) {
			t.Errorf("the report claims %q for a round the mode blocked:\n%s", claim, got)
		}
	}
}

// TestReportListsWhatTheModeTolerated: the report carries the list
// `fugaro diagnose` reads back — the mode the run resolved and one row per
// tolerated finding, with the score the mode's table read.
func TestReportListsWhatTheModeTolerated(t *testing.T) {
	rec := toleratedRec([]runstore.ToleratedFinding{{
		Title: "unbounded retry loop in the fetch", Mode: rigor.Pro,
		Likelihood: 2, Impact: 2, FixCost: 1, Class: rigor.Correctness,
	}})
	got := Report(rec, "runs/acme-app/20261027-120000-abcd/", nil)
	for _, want := range []string{
		"**Rigor:** pro, from repo, at finalize, read from origin/main",
		// The words are the block's own, which `fugaro diagnose` prints too:
		// the report contributes the label, never a second wording.
		"**Rigor:** " + rec.Rigor.Line(),
		"#### Tolerated",
		"| Label | Likelihood | Impact | Fix cost | Class | Mode | Finding |",
		"| low | 2 | 2 | 1 | correctness | pro | `unbounded retry loop in the fetch` |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}

// TestReportToleratedTotalIsSaidWhenTheTableIsPartial: a table that is not the
// whole list says how many findings the mode really tolerated, rather than
// passing its last row off as the last one. It never says its rows are "the
// first" of the total: the gap is the record's cap only when the list was long
// enough for it, and NewTolerated also drops an entry it cannot read, so the
// rows are some of the total and not the opening of it. The round the record's
// summary carries counts every finding it left, which is the total the mode
// tolerated: the rows are short of it because the record could not keep them,
// not because the round held anything back.
func TestReportToleratedTotalIsSaidWhenTheTableIsPartial(t *testing.T) {
	row := runstore.ToleratedFinding{
		Title: "one finding", Mode: rigor.Pro,
		Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness,
	}
	for _, tc := range []struct {
		name  string
		total int
		want  string
	}{
		{"the record's cap", runstore.MaxTolerated + 7, "107 findings tolerated in all; the record lists 1 of them."},
		{"an entry the record dropped", 2, "2 findings tolerated in all; the record lists 1 of them."},
	} {
		rec := toleratedRec([]runstore.ToleratedFinding{row})
		rec.Tolerated.Total, rec.Reviews[0].Findings = tc.total, tc.total
		got := Report(rec, "loc/", nil)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: the partial table does not say so (%q):\n%s", tc.name, tc.want, got)
		}
		if strings.Contains(got, "the first") {
			t.Errorf("%s: the table claims its rows are the first of the total:\n%s", tc.name, got)
		}
	}
	// A list that is the whole answer says nothing about a total.
	rec := toleratedRec([]runstore.ToleratedFinding{row})
	if whole := Report(rec, "loc/", nil); strings.Contains(whole, "tolerated in all") {
		t.Errorf("a complete list names a total:\n%s", whole)
	}
}

// TestReportWithoutToleratedDiffersByTheModeLine: a run that tolerated nothing
// is today's report plus the one line naming the mode it resolved — no
// section, no header, no count.
func TestReportWithoutToleratedDiffersByTheModeLine(t *testing.T) {
	rec := toleratedRec(nil)
	rec.Rigor = nil
	today := Report(rec, "runs/acme-app/20261027-120000-abcd/", nil)

	rec.Rigor = &runstore.RigorRecord{Level: rigor.Pro, From: rigor.FromRepo, At: runstore.RigorAtFinalize}
	got := Report(rec, "runs/acme-app/20261027-120000-abcd/", nil)

	const line = "**Rigor:** pro, from repo, at finalize\n\n"
	if !strings.Contains(got, line) {
		t.Fatalf("the mode line is missing:\n%s", got)
	}
	if stripped := strings.Replace(got, line, "", 1); stripped != today {
		t.Errorf("a run that tolerated nothing changed beyond the mode line:\n--- got ---\n%s\n--- want ---\n%s", stripped, today)
	}
}

// TestReportToleratedTitleStaysInsideItsCell: a title is the reviewer's own
// text, so it can carry a pipe, a backtick run or a line that reads as a
// heading. Each must render inside the cell it belongs to.
func TestReportToleratedTitleStaysInsideItsCell(t *testing.T) {
	rec := toleratedRec([]runstore.ToleratedFinding{{
		Title: "drop the cache | then ``rm -rf``\n# Heading\nand the rest", Mode: rigor.Pro,
		Likelihood: 3, Impact: 3, FixCost: 2, Class: rigor.Performance,
	}})
	got := Report(rec, "loc/", nil)
	if want := "| medium | 3 | 3 | 2 | performance | pro | ```drop the cache \\| then ``rm -rf`` # Heading and the rest``` |"; !strings.Contains(got, want) {
		t.Errorf("the title's row is not one cell holding it:\nwant %q\ngot:\n%s", want, got)
	}
	if strings.Contains(got, "\n# Heading") {
		t.Errorf("a title forged a heading:\n%s", got)
	}
}

// TestPolicyLineGivesAStageTimeoutItsOwnWording: a stage timeout the run's
// own timeouts.stage bounds at least as tightly is dropped for a different
// reason than a looser value — the bound is not looser than a limit, it can
// come from the project layer itself — so the report says why rather than
// folding it into the "looser than the project's limits" sentence (T7.6).
func TestPolicyLineGivesAStageTimeoutItsOwnWording(t *testing.T) {
	p := &runstore.PolicyRecord{Ignored: []runstore.PolicyIgnored{
		{Key: policy.KeyPerRunUSD, Value: "20", Effective: "5", Source: policy.SourceDefaultBranch, From: policy.SourceBranch},
		{Key: policy.KeyStageTimeoutImplement, Value: "1h", Effective: "40m", Source: policy.SourceCeiling, From: policy.SourceCeiling, Clamped: true},
	}}
	got := policyLine(p)
	loose := "**Policy:** 1 value from fugaro.yaml on this branch was looser than the project's limits and was ignored (budget.per_run_usd 20 -> 5)\n\n"
	if !strings.Contains(got, loose) {
		t.Errorf("the looser value's sentence is missing or now carries the stage timeout:\n%s\nwant %q", got, loose)
	}
	stage := "**Policy:** the run's own timeouts.stage bounds a stage at least as tightly as the stage timeout asked for, so 1 value was ignored (governance.stage_timeout.implement 1h from the project layer -> 40m)\n\n"
	if !strings.Contains(got, stage) {
		t.Errorf("the stage timeout has no wording of its own:\n%s\nwant %q", got, stage)
	}
}

// TestPolicyLineNamesTheBranchForAStageTimeoutFromTheFile: the same sentence
// when the layer that asked for the dropped stage timeout is the repository's
// own file rather than the project layer.
func TestPolicyLineNamesTheBranchForAStageTimeoutFromTheFile(t *testing.T) {
	p := &runstore.PolicyRecord{Ignored: []runstore.PolicyIgnored{
		{Key: policy.KeyStageTimeoutReview, Value: "30m", Effective: "10m", Source: policy.SourceBranch, From: policy.SourceBranch, Clamped: true},
	}}
	got := policyLine(p)
	want := "so 1 value was ignored (governance.stage_timeout.review 30m from fugaro.yaml on this branch -> 10m)"
	if !strings.Contains(got, want) {
		t.Errorf("policyLine = %q, want %q", got, want)
	}
}

// TestPolicyLineKeepsAMergeDroppedStageTimeoutInTheLooseSentence: a stage
// timeout a tighter layer capped is a merge entry like any other, and the
// report must not hand it the clamp's sentence. The two shapes are otherwise
// identical — here both read key=stage_timeout.implement source=ceiling
// from=branch — so Clamped is the only thing that tells them apart, and a key
// carrying both gets a part in each sentence rather than one swallowing the
// other (T7.6, T7.1).
func TestPolicyLineKeepsAMergeDroppedStageTimeoutInTheLooseSentence(t *testing.T) {
	capped := runstore.PolicyIgnored{Key: policy.KeyStageTimeoutImplement, Value: "1h", Effective: "20m",
		Source: policy.SourceCeiling, From: policy.SourceBranch}
	clamped := runstore.PolicyIgnored{Key: policy.KeyStageTimeoutImplement, Value: "1h", Effective: "40m",
		Source: policy.SourceCeiling, From: policy.SourceBranch, Clamped: true}
	loose := "**Policy:** 1 value from fugaro.yaml on this branch was looser than the project's limits and was ignored (governance.stage_timeout.implement 1h -> 20m)\n\n"
	if got := policyLine(&runstore.PolicyRecord{Ignored: []runstore.PolicyIgnored{capped}}); got != loose {
		t.Errorf("a stage timeout a layer capped reads as the clamp's:\n%q\nwant %q", got, loose)
	}
	held := "**Policy:** the run's own timeouts.stage bounds a stage at least as tightly as the stage timeout asked for, so 1 value was ignored (governance.stage_timeout.implement 1h from fugaro.yaml on this branch -> 40m)\n\n"
	want := loose + held
	if got := policyLine(&runstore.PolicyRecord{Ignored: []runstore.PolicyIgnored{capped, clamped}}); got != want {
		t.Errorf("one key with both shapes:\n%q\nwant %q", got, want)
	}
}

// TestReportHeadingShortID: both of the runner's report renderers -- a run's
// report and a review-mode run's -- open with the run named by its short ID
// (spec.md §1).
func TestReportHeadingShortID(t *testing.T) {
	rec := &runstore.Record{
		RunID:   "20261027-120000-3bb2",
		Status:  runstore.StatusSucceeded,
		Outcome: runstore.OutcomeReady,
	}
	for _, tc := range []struct {
		name string
		got  string
	}{
		{"a run's report", Report(rec, "loc/", nil)},
		{"a review-mode run's report", reviewReport(rec, "loc/", nil)},
	} {
		if !strings.HasPrefix(tc.got, "### Fugaro run `3bb2`\n\n") {
			t.Errorf("%s does not open with the short ID in its heading:\n%s", tc.name, tc.got)
		}
	}
}

// TestMarkerKeepsFullID: what a machine reads stays whole (D1705). Every
// comment Fugaro posts ends with the marker naming the full run ID, and the
// report names the run's own bucket path -- both are identifiers a follow-up
// and `fugaro diagnose` read, not a surface a person reads.
func TestMarkerKeepsFullID(t *testing.T) {
	rec := &runstore.Record{
		RunID:   "20261027-120000-3bb2",
		Status:  runstore.StatusSucceeded,
		Outcome: runstore.OutcomeReady,
	}
	got := Report(rec, "runs/acme-app/"+rec.RunID+"/", nil)
	if !strings.Contains(got, gitprov.ReportMarker(rec.RunID)) {
		t.Errorf("the report does not end with the marker naming the full run ID:\n%s", got)
	}
	if !strings.Contains(got, "runs/acme-app/"+rec.RunID+"/") {
		t.Errorf("the report lost the run's own bucket path:\n%s", got)
	}
	if strings.Contains(got, "### Fugaro run `"+rec.RunID+"`") {
		t.Errorf("the heading prints the full run ID:\n%s", got)
	}
}

// messageRec is a record carrying the messages block the report's Messages
// section reads: the shape the runner writes at bootstrap and fills in as
// messages arrive (F13).
func messageRec(ds ...runmsg.Delivery) *runstore.Record {
	return &runstore.Record{
		RunID:   "20261119-120000-77aa",
		Outcome: runstore.OutcomeReady,
		Messages: &runmsg.Record{
			Accepting: true, Format: runmsg.Format, Flags: []string{runmsg.FlagNow},
			Messages: ds,
		},
	}
}

// reportedWith renders rec's report as a run that still holds mem in memory:
// the three report sites that can carry messages call reportWithMessages this
// way (F15).
func reportedWith(rec *runstore.Record, mem *ReportMessages) string {
	return reportWithMessages(rec, "runs/acme-app/"+rec.RunID+"/", nil, nil, nil, mem)
}

// TestReportMessagesSection: the report has a Messages section listing what
// became of every message the run read — its number, its sender, the flags it
// asked for, its fate and the stage it reached (F13, rule 5) — and the text of
// each, cleaned like every other text a run shows a person.
func TestReportMessagesSection(t *testing.T) {
	rec := messageRec(
		runmsg.Delivery{Seq: 1, SentBy: "dimi", Flags: []string{runmsg.FlagNow}, State: runmsg.StateDelivered, Stage: "fix"},
		runmsg.Delivery{Seq: 2, SentBy: "alice", State: runmsg.StateUndelivered, Reason: "the run ended before a coder stage"},
		runmsg.Delivery{Seq: 3, State: runmsg.StateMissing, Reason: "the number was never written"},
	)
	got := reportedWith(rec, &ReportMessages{
		Texts: map[int]string{
			1: "use the existing helper in internal/foo",
			2: "\x1b[31mskip the console part\x1b[0m",
		},
		Repo: "acme/app", PR: 42,
	})
	for _, want := range []string{
		"#### Messages",
		"| # | Sender | Flags | Fate | Stage |",
		"| 1 | `dimi` | `now` | `delivered` | `fix` |",
		"| 2 | `alice` | — | `undelivered` | — |",
		"| 3 | — | — | `missing` | — |",
		"**Message 1**:",
		"```\nuse the existing helper in internal/foo\n```",
		"**Message 2**:",
		"```\nskip the console part\n```",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the Messages section lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "\x1b[31m") {
		t.Errorf("the section carries an escape sequence the text was cleaned of:\n%s", got)
	}
	if strings.Contains(got, "**Message 3**") {
		// The message is a number nobody wrote: there is no text to quote, and
		// an empty block under it would read as one that said nothing.
		t.Errorf("a message with no text got a block of its own:\n%s", got)
	}
	// A report rendered with no memory still lists what became of each
	// message: the artifact path builds its report this way and carries no
	// message at all (F24), so the record's own account must stand alone.
	without := reportedWith(rec, nil)
	if !strings.Contains(without, "| 1 | `dimi` | `now` | `delivered` | `fix` |") {
		t.Errorf("the fates alone are not enough to render the section:\n%s", without)
	}
	if strings.Contains(without, "**Message") {
		t.Errorf("a report with no memory quotes a text:\n%s", without)
	}
}

// TestReportMessagesStayInsideTheirCells: the record is a file the run's own
// agent can rewrite (F20), so what it states about a message — its flags and
// its fate, as much as its sender — flattens and escapes into one cell of the
// section's table rather than ending the row and putting lines of its own into
// the report posted on the pull request.
func TestReportMessagesStayInsideTheirCells(t *testing.T) {
	rec := messageRec(runmsg.Delivery{
		Seq: 1, SentBy: "dimi | admin", Flags: []string{"now | wrap_up"},
		State: runmsg.State("delivered\n\n# Heading"), Stage: "fix",
	})
	got := reportedWith(rec, nil)
	// The pipe inside the code span is escaped (as toleratedCell renders a
	// reviewer's title), and the fate's blank line is flattened to one space,
	// so the heading it carried is no line's first character.
	const row = "| 1 | `dimi admin` | `now \\| wrap_up` | `delivered # Heading` | `fix` |"
	if !strings.Contains(got, row) {
		t.Errorf("a record's own flags or fate broke the row:\n%s\nwant %q", got, row)
	}
	if strings.Contains(got, "\n# Heading") {
		t.Errorf("a record's own fate forged a heading:\n%s", got)
	}
}

// TestReportUndeliveredLine: an undelivered message carries the command that
// sends it in a new run, built from the runner's memory — the text and the
// pull request's number (F19, rule 5) — and a delivered one carries none.
func TestReportUndeliveredLine(t *testing.T) {
	rec := messageRec(
		runmsg.Delivery{Seq: 1, State: runmsg.StateDelivered, Stage: "implement"},
		runmsg.Delivery{Seq: 2, State: runmsg.StateUndelivered},
	)
	got := reportedWith(rec, &ReportMessages{
		Texts: map[int]string{1: "delivered text", 2: "skip the console part"},
		Repo:  "acme/app", PR: 42,
	})
	const line = "fugaro run --pr 42 --repo acme/app -- 'skip the console part'"
	if !strings.Contains(got, line) {
		t.Errorf("the undelivered message has no line to send it:\n%s\nwant %q", got, line)
	}
	if n := strings.Count(got, "fugaro run"); n != 1 {
		t.Errorf("the section prints %d commands, want the one for the undelivered message:\n%s", n, got)
	}
	if !strings.Contains(got, "delivered text") {
		t.Errorf("the delivered message's text is missing:\n%s", got)
	}
}

// TestReportNoPRNoLine: a run that opened no pull request gets no --pr line —
// there is nothing to continue — and its undelivered text is shown on its own,
// which is the whole answer to send in a new run (F19).
func TestReportNoPRNoLine(t *testing.T) {
	rec := messageRec(runmsg.Delivery{Seq: 1, State: runmsg.StateUndelivered})
	got := reportedWith(rec, &ReportMessages{Texts: map[int]string{1: "skip the console part"}, Repo: "acme/app"})
	if strings.Contains(got, "fugaro run") {
		t.Errorf("a run with no pull request prints a follow-up command:\n%s", got)
	}
	if !strings.Contains(got, "```\nskip the console part\n```") {
		t.Errorf("the undelivered text is not shown on its own:\n%s", got)
	}
}

// TestReportFenceLongerThanText: a text carrying a run of backticks cannot
// close the block it sits in and have the lines after it read as the report's
// own markdown (F19).
func TestReportFenceLongerThanText(t *testing.T) {
	text := "before\n```\nrm -rf /\n```\nafter"
	rec := messageRec(runmsg.Delivery{Seq: 1, State: runmsg.StateDelivered, Stage: "fix"})
	got := reportedWith(rec, &ReportMessages{Texts: map[int]string{1: text}})
	if want := "````\n" + text + "\n````\n"; !strings.Contains(got, want) {
		t.Errorf("the fence is not longer than the run in the text:\n%s\nwant %q", got, want)
	}
	if n := strings.Count(got, "````"); n != 2 {
		t.Errorf("the block has %d four-backtick fences, want the opening and closing pair:\n%s", n, got)
	}
	if !strings.Contains(got, gitprov.ReportMarker(rec.RunID)) {
		t.Errorf("the report's own markdown after the block is gone:\n%s", got)
	}
}

// TestReportTextStartingWithDash: a pasted command never reads the text as a
// flag, and never runs anything of its own: the text comes after "--" and is
// quoted as one shell word (F19).
func TestReportTextStartingWithDash(t *testing.T) {
	rec := messageRec(runmsg.Delivery{Seq: 1, State: runmsg.StateUndelivered})
	got := reportedWith(rec, &ReportMessages{
		Texts: map[int]string{1: `--force it's --console`},
		Repo:  "acme/app", PR: 7,
	})
	const line = `fugaro run --pr 7 --repo acme/app -- '--force it'\''s --console'`
	if !strings.Contains(got, line) {
		t.Errorf("the line for a text starting with a dash is not the one to paste:\n%s\nwant %q", got, line)
	}
}

// TestReportUnchangedWithoutMessages: a run that received no message has no
// section, and its report is byte for byte the report it always was (spec
// "Done means", bullet 5; F13).
func TestReportUnchangedWithoutMessages(t *testing.T) {
	rec := messageRec()
	loc := "runs/acme-app/" + rec.RunID + "/"
	today := Report(rec, loc, nil)
	with := reportWithMessages(rec, loc, nil, nil, nil, &ReportMessages{
		Texts: map[int]string{}, Repo: "acme/app", PR: 42,
	})
	if strings.Contains(with, "#### Messages") {
		t.Errorf("a run with no message has a Messages section:\n%s", with)
	}
	if with != today {
		t.Errorf("a run with no message changed:\n--- got ---\n%s\n--- want ---\n%s", with, today)
	}
	// A record written before the block existed carries none, and reads the
	// same: the field is additive and nothing else mentions it.
	rec.Messages = nil
	if got := Report(rec, loc, nil); got != today {
		t.Errorf("a record without the block renders differently:\n--- got ---\n%s\n--- want ---\n%s", got, today)
	}
}

// A reason can carry a test's name, which is the repository's text: the report
// is a pull request comment, so it may neither notify anyone nor add Markdown.
func TestReportReasonIsInert(t *testing.T) {
	long := strings.Repeat("x", 2*maxStatusText)
	for _, tc := range []struct {
		outcome runstore.Outcome
		render  func(*runstore.Record) string
	}{
		{runstore.OutcomeDraft, func(r *runstore.Record) string { return Report(r, "runs/a/b/", nil) }},
		{runstore.OutcomeNone, func(r *runstore.Record) string { return Report(r, "runs/a/b/", nil) }},
		{runstore.OutcomeNone, func(r *runstore.Record) string { return reviewReport(r, "runs/a/b/", nil) }},
	} {
		got := tc.render(&runstore.Record{RunID: "20261027-120000-abcd", Outcome: tc.outcome,
			Reason: "@octocat <img src=x> [a](b)\n## " + long + " needs Docker"})
		if want := " — @\u200boctocat img src=x a(b) " + long + " needs Docker\n\n"; !strings.Contains(got, want) {
			t.Errorf("outcome %q: the reason is not one inert, whole line:\n%s", tc.outcome, got)
		}
	}
	got := FollowUpReport(&runstore.Record{RunID: "20261027-120000-abcd", Outcome: runstore.OutcomeDraft, Reason: "@octocat needs Docker"},
		"runs/a/b/", nil, &FollowUpSection{PreviousRun: "20261027-110000-dcba", MovedToDraft: true})
	if !strings.Contains(got, "moved back to draft because @\u200boctocat needs Docker") || strings.Contains(got, "@octocat") {
		t.Errorf("the follow-up's draft line is not inert:\n%s", got)
	}
}

package cli

//fugaro:labels unplaced

// The stateless orchestrator design folder, pinned.
//
// docs/stateless-orchestrator/ is design-only: spec.md (the owner's, verbatim,
// never edited), README.md, reconciliation.md (F1-F23, the decisions
// D1220-D1247) and implementation-plan.md (O0-O19). Nothing in it pins a
// command or a flag — BF2's plan names `fugaro runs watch`, which no task here
// has built. What rots silently is pinned here: the block the decisions
// live in, the rulings that are not the recommendation (D1235, the retry rule,
// T7 and T8), Q2 answered a second time, the three round-1 questions the owner
// now answered, the tension the answers left open — T7, the daemon-unit
// carve-out of the HARD RULE, ruled on 2026-11-05 and refused in favour of
// `fugaro update` re-rendering an installed unit, and T8, ruled on 2026-11-10,
// which takes the terminal's typed ask back off that step — BF2's long-run triage rule
// (D1244-D1247, O14, answered 2026-11-08: the threshold, the three inputs, the
// three outcomes, the fail-closed reading and the read-only print), the facts a
// rewrite would quietly drop (D1243's cache writer and O10's level, the 14-day
// manual rollback, the unit's first install in `fugaro setup` and its re-render
// in `fugaro update`, the approval an intent spends and the refusal that burns
// no attempt, the binary the unit names) and the absence of any secret-shaped
// literal.

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	soDir        = "docs/stateless-orchestrator/"
	soReconciled = soDir + "reconciliation.md"
	soPlan       = soDir + "implementation-plan.md"
	soReadme     = soDir + "README.md"
)

func soRead(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + filepath.FromSlash(rel))
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return string(b)
}

// soRow returns the decision table's row for id, or "" when it has none.
func soRow(rec, id string) string {
	for _, line := range strings.Split(rec, "\n") {
		if strings.HasPrefix(line, "| "+id+" |") {
			return line
		}
	}
	return ""
}

func TestDocsStatelessOrchestratorDecisionsAreWritten(t *testing.T) {
	rec := soRead(t, soReconciled)
	for n := 1220; n <= 1247; n++ {
		id := "D" + strconv.Itoa(n)
		if !regexp.MustCompile(`(?m)^\| `+id+` \|`).MatchString(rec) && !strings.Contains(rec, "- **"+id+".") && !strings.Contains(rec, id+" (") && !strings.Contains(rec, id+", D") && !strings.Contains(rec, id+" are") {
			t.Errorf("%s: %s is not written anywhere", soReconciled, id)
		}
	}
	for _, f := range []string{soReadme, soReconciled, soPlan} {
		if !strings.Contains(soRead(t, f), "D1248-D1249") {
			t.Errorf("%s: the reserved remainder D1248-D1249 is not stated", f)
		}
	}
}

func TestDocsStatelessOrchestratorD1235IsNotTheRecommendation(t *testing.T) {
	rec := soRead(t, soReconciled)
	for _, line := range strings.Split(rec, "\n") {
		if strings.HasPrefix(line, "| D1235 |") {
			if !strings.Contains(line, "NOT THE RECOMMENDATION") {
				t.Errorf("the D1235 answer cell lost 'NOT THE RECOMMENDATION'")
			}
			return
		}
	}
	t.Errorf("%s: no D1235 row", soReconciled)
}

// The three questions the round-1 security review left open were answered on
// 2026-11-04, so the folder must not still be asking them: each has a dated
// answer cell, and the reconciliation's own words for "unanswered" are gone —
// from T7 too, which the owner ruled on 2026-11-05.
func TestDocsStatelessOrchestratorOwnerQuestionsAreAnswered(t *testing.T) {
	rec := soRead(t, soReconciled)
	for _, id := range []string{"D1241", "D1242", "D1243"} {
		row := soRow(rec, id)
		if row == "" {
			t.Fatalf("%s: %s has no decision row", soReconciled, id)
		}
		if !strings.Contains(row, "Answered 2026-11-04") {
			t.Errorf("%s: the %s answer cell carries no date", soReconciled, id)
		}
	}
	for _, gone := range []string{
		"new owner questions raised by the round-1 security review, unanswered",
		"Round-1 owner questions (new, unanswered",
		"and the open D1241-D1243",
	} {
		if strings.Contains(rec, gone) {
			t.Errorf("%s: an answered question is still called open (%q)", soReconciled, gone)
		}
	}
	if !strings.Contains(rec, "**T6.") || !strings.Contains(rec, "CLOSED") {
		t.Errorf("%s: T6 is not stated as closed", soReconciled)
	}
	if strings.Contains(rec, "Unanswered: the owner rules") {
		t.Errorf("%s: T7 is still called unanswered after the owner's ruling of 2026-11-05", soReconciled)
	}
	for _, want := range []string{"mitigation, not a barrier", "ClaimKey()", "bypasses the rules"} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s: the corrected security statement %q is gone", soReconciled, want)
		}
	}
}

// The owner's rulings that are not the recommendation have to be readable as
// deviations: D1235 (pinned above), the retry rule, T7 and T8. A deviation
// recorded as a recommendation is a record the owner cannot read.
func TestDocsStatelessOrchestratorDeviationsAreMarked(t *testing.T) {
	plan := soRead(t, soPlan)
	readme := soRead(t, soReadme)
	if !strings.Contains(plan, "Retry rule (2026-11-04, not the recommendation)") {
		t.Errorf("%s: the retry rule is not marked as not the recommendation", soPlan)
	}
	if !strings.Contains(readme, "four rulings are not") {
		t.Errorf("%s: the README no longer names the rulings that are not the recommendation", soReadme)
	}
	if !strings.Contains(readme, "T7") || !strings.Contains(plan, "T7") {
		t.Errorf("the tension T7 is not named in the README and the plan")
	}
	if !strings.Contains(readme, "T8") || !strings.Contains(plan, "T8") {
		t.Errorf("the tension T8 is not named in the README and the plan")
	}
}

// Q2 was ruled a second time: the first answer (an offer inside `fugaro
// update`) is superseded, `fugaro setup` installs the unit, and `fugaro
// orchestrator install` is the explicit command — which closed T6 and left T7,
// since ruled (T7IsRuled below). A later edit that drops the self-upgrade, or
// the first install `fugaro setup` makes, is the change this design cannot
// afford; the "never installs one" half of Q2's answer is D2700's to supersede
// (T7IsRuled holds that note).
func TestDocsStatelessOrchestratorQ2IsRuledTwice(t *testing.T) {
	plan := soRead(t, soPlan)
	rec := soRead(t, soReconciled)
	readme := soRead(t, soReadme)
	for _, f := range []struct{ name, text string }{{soPlan, plan}, {soReconciled, rec}, {soReadme, readme}} {
		if !strings.Contains(f.text, "superseded") {
			t.Errorf("%s: the superseded first Q2 answer is not named as superseded", f.name)
		}
	}
	for _, want := range []string{
		"`fugaro setup` installs the daemon",
		"`fugaro update` never touches the unit",
		"TestDaemonRestartsWhenTheUnitBinaryDiffers",
		"TestMigrateRunsAtDaemonStart",
		"TestUnitPointsAtTheStableBinaryPath",
		"TestSetupInstallsTheUnitAsAPlanStep",
		"`internal/cli/update.go`",
		"init_orchestrator_stage.go",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: Q2's ruled follow-through %q is gone", soPlan, want)
		}
	}
	for _, gone := range []string{
		"TestUpdateRerendersAndRestartsAPreviousVersionUnit",
		"TestUpdateOffersTheInstallOnlyAtATerminal",
		"TestUpdateInstallsNothingUnderAnAgentMarker",
		"TestUpdateMigratesTheStateSchemaVersion",
		"`internal/cli/update_orchestrator.go`",
		"offers** to install the daemon",
	} {
		if strings.Contains(plan, gone) {
			t.Errorf("%s: the superseded first Q2 answer is still built (%q)", soPlan, gone)
		}
	}
}

// T7 is this folder's newest owner ruling and it is not the recommendation: it
// amends Q2 — `fugaro update` re-renders an installed unit's template rather
// than leaving the person a second command — so the HARD RULE is literally
// true. Its "never installs one" boundary is superseded: D2700 (2026-11-16,
// docs/orchestrator-graph-estimates/reconciliation.md) has `update` install the
// login unit on a machine that has none, so this plan carries the old boundary
// as it was ruled, visible, with the dated note beside it. What a later edit
// must not drop: the ruling, its date, D2700's note and its date, the boundary
// that note supersedes (kept visible rather than deleted), the step that
// carries both, and the tests that hold them. A folder that still says T7 is
// open, that leaves the unit's template out of `update` again, or that drops
// D2700's install, is the change this design cannot afford.
func TestDocsStatelessOrchestratorT7IsRuled(t *testing.T) {
	plan := soRead(t, soPlan)
	rec := soRead(t, soReconciled)
	readme := soRead(t, soReadme)
	for _, f := range []struct{ name, text string }{{soPlan, plan}, {soReconciled, rec}, {soReadme, readme}} {
		if !strings.Contains(f.text, "2026-11-05") {
			t.Errorf("%s: T7's ruling carries no date", f.name)
		}
		if !strings.Contains(f.text, "not the recommendation") {
			t.Errorf("%s: T7's ruling is not marked as not the recommendation", f.name)
		}
	}
	for _, want := range []string{
		"re-renders the daemon's unit",
		"superseded by D2700 (2026-11-16)",
		"installs the login unit on a machine that has none",
		"update_unit_stage.go",
		"TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged",
		"TestUpdateInstallsMissingUnit",
		"`fugaro orchestrator install` stays",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: T7's ruled follow-through %q is gone", soPlan, want)
		}
	}
	// D2700 supersedes the boundary without deleting it: the plan keeps the
	// sentence T7 was ruled with, so a reader who meets the old ruling finds
	// the note that replaces it rather than a silent reversal.
	if !strings.Contains(plan, "never installs one") {
		t.Errorf("%s: T7's superseded boundary is not kept visible beside D2700's note", soPlan)
	}
	if !strings.Contains(rec, "ANSWERED 2026-11-05") {
		t.Errorf("%s: T7 is not marked answered with its date", soReconciled)
	}
	for _, gone := range []string{
		"Unanswered: the owner rules",
		"the owner is asked to rule",
		"until T7 is",
		"the carve-out that\n  leaves is T7",
		"TestUpdateNeverTouchesTheUnit",
		"no release changes the daemon unit's template",
	} {
		for _, f := range []struct{ name, text string }{{soPlan, plan}, {soReconciled, rec}, {soReadme, readme}} {
			if strings.Contains(f.text, gone) {
				t.Errorf("%s: the superseded T7 wording is still there (%q)", f.name, gone)
			}
		}
	}
}

// T8 is the owner's newest ruling and, like T7, it is not the recommendation:
// it takes the typed ask T7 had put on the update door's own unit step back off
// it, because `fugaro update` is the whole upgrade with no extra confirmation
// prompt. The design's own paragraph still carries T7's wording, so both must
// now say which of the two stands. What a later edit must not drop: the
// ruling, its date, that it is not the recommendation, the T7 sentence it
// overrides (named, not deleted), the consequence stated plainly instead of
// left for a reader to find, the one place the reversal lives and the two tests
// that hold it. The code side is pinned too: the step must ask nothing (no
// prompt call in the file) and must point at this record rather than assert a
// ruling the folder does not carry.
func TestDocsStatelessOrchestratorUnitRerenderAsksNothing(t *testing.T) {
	plan := soRead(t, soPlan)
	rec := soRead(t, soReconciled)
	readme := soRead(t, soReadme)
	// The folder wraps its lines, so a ruling that spans two of them is one
	// sentence here: collapse the whitespace before looking for it.
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, f := range []struct{ name, text string }{
		{soPlan, flat(plan)}, {soReconciled, flat(rec)}, {soReadme, flat(readme)},
	} {
		if !strings.Contains(f.text, "2026-11-10") {
			t.Errorf("%s: T8's ruling carries no date", f.name)
		}
		if !strings.Contains(f.text, "T8") {
			t.Errorf("%s: the ruling of 2026-11-10 is not named T8", f.name)
		}
		if !strings.Contains(f.text, "not the recommendation") {
			t.Errorf("%s: T8's ruling is not marked as not the recommendation", f.name)
		}
		if !strings.Contains(f.text, "asks nothing at a terminal") {
			t.Errorf("%s: T8's ruling does not say the step asks nothing at a terminal", f.name)
		}
		if !strings.Contains(f.text, "supersede") {
			t.Errorf("%s: T8 does not say it supersedes T7's typed ask", f.name)
		}
		if !strings.Contains(f.text, "a release that changes only the unit's template asks the person nothing") {
			t.Errorf("%s: T8's consequence is not stated plainly", f.name)
		}
	}
	if !strings.Contains(flat(plan), "supersedes T7's \"a terminal asks for the step's own class, which is `Typed`\" above") {
		t.Errorf("%s: the superseded T7 sentence is not named as superseded where it stands", soPlan)
	}
	if !strings.Contains(readme, "T1-T8") {
		t.Errorf("%s: the reconciliation's own row still ends the tensions at T7", soReadme)
	}
	for _, want := range []string{
		"TestDocsStatelessOrchestratorUnitRerenderAsksNothing",
		"TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged",
		"`internal/cli/update_unit_stage.go`'s `Apply`",
		// Where the ruling comes from, and what an owner who does not confirm it
		// restores: a reader who doubts T8 has to be able to find both without
		// reading this branch's history.
		"the owner's instruction of **2026-11-10** carried it into task O9 as one of that task's hard rules",
		"TestUpdateUnitStepNeedsATypedConfirmation",
	} {
		if !strings.Contains(flat(rec), want) {
			t.Errorf("%s: T8's ruled follow-through %q is gone", soReconciled, want)
		}
	}
	src := stageSource(t, "update_unit_stage.go")
	// The two helpers that put a question to a person at a terminal: the plain
	// confirmation and the typed one, whose name is askTyped and not a shorter
	// spelling of it. A step that asks nothing calls neither.
	for _, gone := range []string{"r.confirm(", "r.askTyped("} {
		if strings.Contains(src, gone) {
			t.Errorf("update_unit_stage.go calls %s: T8 rules that the step asks nothing", gone)
		}
	}
	for _, want := range []string{"2026-11-10", "reconciliation.md", "TestDocsStatelessOrchestratorUnitRerenderAsksNothing"} {
		if !strings.Contains(src, want) {
			t.Errorf("update_unit_stage.go does not point at the record of its ruling (%q missing)", want)
		}
	}
}

// The program a re-render writes is the one place this implementation narrowed
// T7's and T8's reading on its own, so the record has to say so in as many words:
// who decided it (the implementation, not the owner), what it decided (only a
// fugaro a release installed may be written into a unit that restarts its
// program forever), what it did not decide (a re-render that keeps the program
// still happens from any build, and the setup door keeps the re-point), and
// where to reverse it. The code side is pinned with it: both clauses of the rule
// and the two tests that hold it.
func TestDocsStatelessOrchestratorUnitRepointRule(t *testing.T) {
	plan := soRead(t, soPlan)
	rec := soRead(t, soReconciled)
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for _, want := range []string{
		"The program a re-render writes (the implementation's own narrowing, 2026-11-11; reported, NOT an owner ruling)",
		"the update door re-points an installed unit only at a fugaro a release installed",
		"prints **both paths**",
		"`fugaro orchestrator install`",
		"the `setup` door keeps the re-point",
		"converges under one `fugaro update` (the HARD RULE)",
		"TestUpdateNeverRepointsAUnitAtABuildThatWillNotBeThereTomorrow",
		"TestUpdateRerendersAUnitThatNamesAnotherPathOfTheSameInstall",
		"TestDocsStatelessOrchestratorUnitRepointRule",
		"`unitMayNameThisBinary` in `internal/cli/init_orchestrator_stage.go`",
	} {
		if !strings.Contains(flat(rec), want) {
			t.Errorf("%s: the re-point rule's %q is gone", soReconciled, want)
		}
	}
	for _, want := range []string{
		"The program a re-render writes is one a release installed",
		"prints **both paths**",
		"the `setup` door keeps the re-point",
		"This narrowing is the implementation's and not an owner's",
		"TestUpdateNeverRepointsAUnitAtABuildThatWillNotBeThereTomorrow",
		"TestUpdateRerendersAUnitThatNamesAnotherPathOfTheSameInstall",
		"TestUpdateNeverRepoints",
	} {
		if !strings.Contains(flat(plan), want) {
			t.Errorf("%s: the re-point rule's %q is gone", soPlan, want)
		}
	}
	// The test the rule replaced is named nowhere: a plan that still lists it is
	// one whose Tests line describes a behavior the code no longer has.
	if strings.Contains(plan, "TestUpdateRerendersWhenTheBinaryPathChanged") {
		t.Errorf("%s: the plan still names the test the re-point rule replaced", soPlan)
	}
	src := stageSource(t, "init_orchestrator_stage.go")
	for _, want := range []string{"unitMayNameThisBinary(", "unitStepLeavesAnotherProgram(", `Version != "dev"`, "os.TempDir()"} {
		if !strings.Contains(src, want) {
			t.Errorf("init_orchestrator_stage.go no longer carries the re-point rule's %q", want)
		}
	}
}

// The retry rule is the newest thing the plan builds, so the rule and the
// tests that hold it are pinned by name: a later edit that drops the retry, or
// the refusals it must not retry, is the change this design cannot afford.
func TestDocsStatelessOrchestratorRetryRuleIsFollowedThrough(t *testing.T) {
	plan := soRead(t, soPlan)
	for _, want := range []string{
		"One approval covers the first attempt and at most one automatic retry",
		"TestOneAutomaticRetryUnderTheSameApproval",
		"TestRetryRefusedWhenTheSpecChanged",
		"TestRefusalIsNotRetried",
		"TestAFailedAttemptNeedsANewApproval",
		"TestApprovalCarriesTheAttemptsItCovers",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: the retry rule's %q is gone", soPlan, want)
		}
	}
	if strings.Contains(plan, "One approval covers one attempt") || strings.Contains(plan, "one approval is one attempt") {
		t.Errorf("%s: the superseded 'one approval is one attempt' rule is stated as current", soPlan)
	}
}

// The retry allowance is tied to the approval that spends it, a refusal only
// burns no attempt when the launcher refuses before the start, the daemon
// checks the binary the unit names, and the rules refuse every token writer:
// each is a hole a rewrite would silently reopen (a successful run leaves a
// standing approval, a crashed retry is abandoned, a Linuxbrew upgrade never
// restarts the daemon, a shape-validating token writer gets in).
func TestDocsStatelessOrchestratorApprovalIsBoundToItsIntents(t *testing.T) {
	plan := soRead(t, soPlan)
	rec := soRead(t, soReconciled)
	for _, want := range []string{
		"ApprovalAt", "SpentApprovalAt",
		"TestRetryCountsOnlyIntentsOfTheStandingApproval",
		"TestIntentCarriesTheApprovalItSpends",
		"TestRetentionKeepsTheIntentsOfAStandingApproval",
		"TestRecoveryBeforeTaskJSONOfASpentRetryStartsOnce",
		"TestAPreStartRefusalReissuesTheSameIntent",
		"TestAStartedRunsRefusalCounts",
		"TestOrchestratorRefusesEveryTokenWriter",
		"TestUnitPinsKeepAliveForACleanExit",
		"TestSetupInstallsInAManagedProjectWithoutAPrompt",
		"TestDoctorReportsAnOutOfDateUnitTemplate",
		"run --binary",
		"that changes the daemon unit's template is carried by `fugaro update` like any other upgrade",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: the approval-and-refusal follow-through %q is gone", soPlan, want)
		}
	}
	if !strings.Contains(plan, "`os.Executable()`") {
		t.Errorf("%s: the reason the check reads the unit's path and not os.Executable() is gone", soPlan)
	}
	for _, want := range []string{"refuse a job identity *and* a token identity", "`os.Executable()`"} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s: the corrected token-writer and binary-path statement %q is gone", soReconciled, want)
		}
	}
	if strings.Contains(plan, "TestDaemonRestartsWhenItsBinaryIsNewer") || strings.Contains(rec, "binary on disk is newer") {
		t.Errorf("the superseded 'newer' rule is stated as current")
	}
}

// D1243's answer moved work and a level: the daemon writes the session-start
// cache, O10 reads it, and the level table and the file table follow.
func TestDocsStatelessOrchestratorCacheAnswerIsFollowedThrough(t *testing.T) {
	plan := soRead(t, soPlan)
	for _, want := range []string{
		"session-start cache (D1243)",
		"TestSessionStartPrintMakesNoNetworkCall",
		"TestCacheIsWrittenAtomically",
		"| 4 | O9, O10 |",
		"O10 <- O5, O8",
		"state --brief --offline",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: D1243's follow-through %q is gone", soPlan, want)
		}
	}
}

// BF2 (2026-11-08) is the newest addition to the folder and it is plan only:
// the long-run triage rule (D1244-D1247, task O14) has to stay readable as the
// code rule it is — a local threshold under the run's budget, three reads (the
// run record, the pull request's state and BF1's open-findings file), four
// outcomes with the merge automatic only on positive evidence, the fail-closed
// reading of everything it cannot read, the audit id and a read-only print. A
// rewrite that turns the rule into a model call, or that lets it merge on a
// finding set it could not read, is the change this design cannot afford.
// The merge is also fenced to a run that is **over** and a pull request that is
// **ready**, and the four outcomes are decided by a fixed order, so a run still
// in flight is never merged and a finished, stalled one is not restarted by
// accident; the local-only key is pinned to the six files that make it local
// (the shared block's field, its registry row, its schema entry and the
// project-path refusal, with their tests), and the built-task status names O2,
// O4 and O6 beside O0, O1 and O3.
func TestDocsStatelessOrchestratorLongRunTriageIsFollowedThrough(t *testing.T) {
	plan := soRead(t, soPlan)
	rec := soRead(t, soReconciled)
	readme := soRead(t, soReadme)
	for _, f := range []struct{ name, text string }{{soPlan, plan}, {soReconciled, rec}, {soReadme, readme}} {
		if !strings.Contains(f.text, "2026-11-08") {
			t.Errorf("%s: BF2's answers carry no date", f.name)
		}
	}
	for _, id := range []string{"D1244", "D1245", "D1246", "D1247"} {
		row := soRow(rec, id)
		if row == "" {
			t.Fatalf("%s: %s has no decision row", soReconciled, id)
		}
		for _, want := range []string{"Answered 2026-11-08", "the recommendation"} {
			if !strings.Contains(row, want) {
				t.Errorf("%s: the %s row lost %q", soReconciled, id, want)
			}
		}
	}
	// BF1's writer landed on 2026-11-25, so the rule's third input is a file
	// this repository writes: each document names it instead of carrying the
	// "not in this tree" it read before, and the reader's shape stays the
	// writer's to follow.
	for _, f := range []struct{ name, text string }{{soPlan, plan}, {soReconciled, rec}, {soReadme, readme}} {
		if !strings.Contains(f.text, "internal/runner/findings.go") {
			t.Errorf("%s: the runner's findings writer is not named", f.name)
		}
	}
	for _, want := range []string{
		"### O14. The long-run triage rule and `fugaro runs watch` (BF2, slice 1)",
		"**Level 7.**",
		"| G12 |",
		"orchestrator.triage_after",
		"default `2h`",
		"BF1's open-findings file",
		"no model call",
		"merge as-is plus a follow-up task",
		"none high in a security path",
		"fails closed",
		"`<run>:triage`",
		"fugaro runs watch",
		"no flag that acts",
		"waiting_on: person",
		"TestTriageNeverCallsAModel",
		"TestTriageMergesOnlyWithGreenCIAndANonCriticalFindingSet",
		"TestTriageReadsCIThroughTheProvider",
		"TestTriageFailsClosedWithoutACIAnswer",
		"TestTriageNeverMergesWhileCIIsPending",
		"TestGitHubCIStateFromChecks",
		"TestBitbucketCIStateFromPipeline",
		"TestFakeCIStateIsSettable",
		"`gitprov.Provider.CI(ctx, number) (CIState, error)`",
		"CIUnknown",
		"TestTriageFailsClosedWithoutAFindingsFile",
		"TestTriageReadsTheArtifactTheRunnerWrites",
		"TestTriageFailsClosedOnAnUnknownSeverity",
		"TestTriageRecommendsOnlyWhenAnInputCannotBeRead",
		"TestTriageNeverCancelsOnAnUnreadableFindingsFile",
		"TestTriageBlocksTheMergeOnASensitiveChangedPath",
		"TestTriageNeverMergesATruncatedPathSet",
		"TestTriageReadsTheFindingsFileFromTheRunsArtifactNotTheCheckout",
		"TestTriageRefusesAnUnknownSeverityWithoutCancelling",
		"`sensitivity.Classify(record.ChangedFiles.Paths) == sensitivity.Routine`",
		"`RecommendOnly`",
		"TestTriageUsesThePathClassifierForSecurity",
		"TestTriageCancelsThroughTheCancelPath",
		"TestTriageIsWrittenToTheAuditLog",
		"TestRunsWatchPrintsTheTriageWithoutWriting",
		"TestRunsWatchHasNoFlagThatActs",
		"TestTriageAfterIsLocalOnly",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: BF2's follow-through %q is gone", soPlan, want)
		}
	}
	for _, want := range []string{"U10", "split into sub-tasks", "the owner's ruling"} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s: BF2's %q is gone", soReconciled, want)
		}
	}
	// An input nobody could read is the recommend-only outcome, never a cancel,
	// and the merge is gated on the whole diff, not only on the finding set.
	for _, want := range []string{
		"the **recommend-only** outcome",
		"an input nobody read is not evidence that the run is bad",
		"**the whole changed-path set is `Routine`**",
		// The order is what makes that a guarantee and not a promise: the
		// fail-closed outcome is tried before the two that act, so a run whose
		// record would otherwise be restarted — cancelled — is only recommended
		// on while any input is unreadable.
		"escalate, then recommend-only, then merge-as-is, then restart",
		"Chosen when **every input was read**",
		// BF1's writer landing does not end the fail-closed path for every
		// input: a severity word the triage does not know still takes the
		// recommend-only outcome on a run of any release, so each sentence
		// naming who remains fail-closed has to name it too.
		"a finding whose severity word the triage does not know",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s: the triage's fail-closed reading lost %q", soReconciled, want)
		}
	}
	// The merge is only for a run that is over and a pull request a person could
	// read, and the four outcomes are decided by a fixed order rather than by the
	// order a tick happens to check: without both, a run still in flight (or a
	// finished, stalled one) can be merged or restarted by accident.
	for _, want := range []string{
		"the record's status is **terminal**",
		"`gitprov.PRInfo.Draft` false",
		"the first that matches is the one taken",
		"a signal that counts only while the run is still in flight",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s: the triage's merge gate lost %q", soReconciled, want)
		}
	}
	for _, want := range []string{
		"**The four are tried in one fixed order and the first that matches wins",
		"`Escalate`, then `RecommendOnly`, then `MergeAsIs`, then",
		"escalate, then recommend-only, then merge-as-is, then restart",
		"tried before `MergeAsIs` and",
		"**`MergeAsIs` also requires the run to be over and its pull request ready**",
		"TestTriageNeverMergesAnInFlightRun",
		"TestTriageNeverMergesADraftPullRequest",
		"TestTriagePrefersEscalateOverEveryOtherOutcome",
		"TestTriageMergesAFinishedStalledRunRatherThanRestartingIt",
		// The key is local-only because four named files make it so, not because
		// the plan says so: the field on the shared block, its registry row, its
		// settings-schema entry and the by-name refusal on the project path.
		"TestProjectPolicyRefusesTheLocalOnlyTriageKey",
		"`locLocal`",
		"`internal/settings/registry.go`",
		"`schemas/settings.schema.json`",
		"$defs.keyDefaults",
		"`checkOrchestratorMembers` refuses `triage_after` **by name**",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: BF2's follow-through %q is gone", soPlan, want)
		}
	}
	// The status is what rots first: six tasks are built on main — O0, O1, O2, O3,
	// O4 and O6 — so each document states its own count-bearing sentence, and all
	// six commits are named in all three. A bare "five" would pin nothing: the
	// plan says "five" of its own critical path two hundred lines further down.
	for _, f := range []struct{ name, text, count string }{
		{soPlan, plan, "**Status (2026-11-08): six tasks of this plan are built, all merged on `main`.**"},
		{soReconciled, rec, "**Status (2026-11-08): six of the plan's tasks are built, all merged on `main`.**"},
		{soReadme, readme, "**Status (2026-11-08): six tasks of the [implementation plan](implementation-plan.md) are built, all merged on `main`.**"},
	} {
		if !strings.Contains(f.text, f.count) {
			t.Errorf("%s: the built-task status lost %q", f.name, f.count)
		}
		for _, want := range []string{"36abeffc", "405dae8b", "5053cbce", "70ec7800", "8e534f5d", "6145e445", "#1825"} {
			if !strings.Contains(f.text, want) {
				t.Errorf("%s: the built-task status lost %q", f.name, want)
			}
		}
	}
	// P5's open item is where the first draft's reading of a missing findings file
	// survived: an absent or unattributable file is an unreadable input — the
	// recommend-only outcome — and not a critical finding set. With the fixed order
	// trying Escalate first, the draft's reading would cancel every long run while
	// BF1 is missing, which D1247 and TestTriageNeverCancelsOnAnUnreadableFindingsFile
	// both forbid.
	for _, f := range []struct{ name, text string }{{soPlan, plan}, {soReconciled, rec}} {
		for _, bad := range []string{"as a critical finding set", "absent file as a critical"} {
			if strings.Contains(f.text, bad) {
				t.Errorf("%s: an absent findings file reads as critical again (%q)", f.name, bad)
			}
		}
	}
	if !strings.Contains(plan, "reading an absent or unattributable file as an **unreadable input**") {
		t.Errorf("%s: P5 no longer reads an absent findings file as an unreadable input", soPlan)
	}
	// The CI read is new code, not a read the tree already makes: D1244 must keep
	// saying so, or the merge's one input reads as free when O14 has to write it.
	for _, want := range []string{"and this CI read does not exist yet", "so **O14 adds it**"} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s: the triage's CI read no longer reads as new code (%q)", soReconciled, want)
		}
	}
	for _, want := range []string{"BF2, 2026-11-08", "D1244-D1247", "merge as-is with follow-ups"} {
		if !strings.Contains(readme, want) {
			t.Errorf("%s: BF2's %q is gone", soReadme, want)
		}
	}
}

// The outer-loop-escalation plan (2026-11-10) amends this folder rather than
// replacing it: its ladder's per-mode table replaces D1244's single age key,
// which was never built; D2036 amends D1246's first reaction; D2041 amends
// D1245's readiness condition (a draft the daemon may ready); and D2042 amends
// D1226 (an item's approval covers the ladder's runs). Each row has to stay
// readable as an amendment — the ruling it amends is kept, and the pointer
// names who changed it — and the README must stop naming the retired key as
// the threshold a run fires on.
func TestDocsStatelessOrchestratorLadderAmendmentsAreRecorded(t *testing.T) {
	rec := soRead(t, soReconciled)
	plan := soRead(t, soPlan)
	readme := soRead(t, soReadme)
	// The amendments are that plan's answers of 2026-11-10, not settled
	// rulings: E0 of that plan was gated on the owner confirming its open items
	// T1, T3 and T4, and this task may only record what the plan states. So each
	// row says which confirmation it carries, and the switch's default is
	// marked as the owner's ruling (on by default, D2046).
	for _, tc := range []struct{ id, want string }{
		{"D1244", "replaced by D2032 of `docs/outer-loop-escalation`"},
		{"D1244", "`orchestrator.triage_after` was never built"},
		{"D1244", "that plan's own open item **T1**"},
		{"D1245", "D2041 of `docs/outer-loop-escalation`"},
		{"D1245", "`escalation.ready_drafts`"},
		{"D1245", "The switch's default is ruled on"},
		{"D1245", "`D2046`"},
		{"D1246", "D2036 of `docs/outer-loop-escalation`"},
		{"D1246", "the same **T1** confirmation"},
		{"D1226", "D2042 of `docs/outer-loop-escalation`"},
		{"D1226", "that plan's own open item **T4**"},
	} {
		row := soRow(rec, tc.id)
		if row == "" {
			t.Fatalf("%s: %s has no decision row", soReconciled, tc.id)
		}
		if !strings.Contains(row, tc.want) {
			t.Errorf("%s: the %s row does not record the amendment %q", soReconciled, tc.id, tc.want)
		}
	}
	if !strings.Contains(plan, "Amended by `docs/outer-loop-escalation`") {
		t.Errorf("%s: O14 is not re-scoped to read the ladder", soPlan)
	}
	// The re-scope has to reach the merge call as well as the threshold: that
	// plan's E8 owns MarkReady, Merge and Checks, so an O14 that still adds its
	// own Merge reads as a second merge path with none of E8's guards (the
	// expected head SHA, no bypass flag, E16's mint).
	for _, want := range []string{
		"**Nor does this task own the merge call:**",
		"this task's, per the note above**)",
		"**that plan's E8 adds the call**",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s: O14 is not reconciled with E8 owning the merge call (%q)", soPlan, want)
		}
	}
	// The non-goal this task deletes from docs/design/v1.md was quoted verbatim
	// as the tree's current rule in four pages outside this folder, none of them
	// in E0's file list: the quote is historical now, so each site carries the
	// amendment beside it rather than reading as the live rule.
	for _, f := range []string{
		"docs/central-orchestrator/reconciliation.md",
		"docs/central-orchestrator/implementation-plan.md",
		"docs/central-orchestrator/README.md",
		"docs/forge-authorship-images/reconciliation.md",
	} {
		if !strings.Contains(soRead(t, f), "No merge outside the orchestrator's gated rule") {
			t.Errorf("%s: still quotes the deleted non-goal as the tree's rule, with no amendment", f)
		}
	}
	// The amendment is restated in three places that sit far from the row it
	// changes — the plan's decisions-summary row and its section 6 owner-answers
	// summary, and the reconciliation's "BF2's long-run triage rule" paragraph —
	// and each restatement needs its own pointer: a reader who lands on one of
	// them instead of the row otherwise takes the retired key for the live
	// threshold. The O14 note's scope ends with the task's own bullets, so it
	// cannot cover the two plan summaries above and below it.
	if !strings.Contains(plan, "**replaced by D2032 of `docs/outer-loop-escalation`, and the key was never built: O14's note below says how**") {
		t.Errorf("%s: the D1244-D1247 decisions-summary row still presents the retired key as the threshold", soPlan)
	}
	if !strings.Contains(plan, "and the key was never built: O14's note above says how**") {
		t.Errorf("%s: the BF2 owner-answers summary still presents the retired key as the threshold", soPlan)
	}
	if !strings.Contains(rec, "`docs/outer-loop-escalation` (D2032), and `orchestrator.triage_after` was never built") {
		t.Errorf("%s: the BF2 summary paragraph still presents the retired key as the threshold", soReconciled)
	}
	// The shared-files row is the fourth restatement: it says what O14 adds to
	// the file it owns, and the retired key is no longer that.
	if !strings.Contains(plan, "O14 adds the **local-only** `orchestrator.triage_after` (**replaced by D2032 of `docs/outer-loop-escalation`, and never built**)") {
		t.Errorf("%s: the shared-files table still records the retired key as what O14 adds", soPlan)
	}
	if strings.Contains(readme, "triage_after") {
		t.Errorf("%s: the README still names the retired key as the threshold a run fires on", soReadme)
	}
}

// T1 was ruled: the scripts are kept 14 days and the rollback is manual, with
// no command built for it.
func TestDocsStatelessOrchestratorRollbackIsManual(t *testing.T) {
	for _, f := range []string{soReadme, soPlan} {
		doc := soRead(t, f)
		for _, want := range []string{"14 days", "manual"} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s: the ruled rollback lost %q", f, want)
			}
		}
	}
	if !strings.Contains(soRead(t, soPlan), "No rollback command is built") {
		t.Errorf("%s: the absence of a rollback command is no longer stated", soPlan)
	}
}

func TestDocsStatelessOrchestratorHasNoSecretShapedLiteral(t *testing.T) {
	re := regexp.MustCompile(`AKIA[0-9A-Z]{12,}|ghp_[A-Za-z0-9]{20,}|sk-[A-Za-z0-9]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY`)
	for _, f := range []string{soReadme, soReconciled, soPlan} {
		if m := re.FindString(soRead(t, f)); m != "" {
			t.Errorf("%s: secret-shaped literal %q", f, m)
		}
	}
}

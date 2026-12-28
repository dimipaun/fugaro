package failure

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/verify"
)

// TestFailureClassesAreClosedAndPropertyComplete: the vocabulary and the table
// that describes it are the same set. Every value of Classes() has a row, no
// row is orphaned, and every row's kind is one of the six the report is allowed
// to print.
//
// The report renders a class's kind, retryable and needs-owner beside its name,
// so a class with no row is a blank cell and a row with no class is a figure
// nothing produces. Both are silent in the report and loud here, which is the
// only place they are cheap to fix.
func TestFailureClassesAreClosedAndPropertyComplete(t *testing.T) {
	classes := Classes()
	if len(classes) == 0 {
		t.Fatal("Classes() is empty: this test would pass against no vocabulary at all")
	}
	seen := map[Class]bool{}
	for _, c := range classes {
		if seen[c] {
			t.Errorf("Classes() names %q twice: the schema's enum and the report's rows are built from this list, so a repeat is a class with two positions", c)
		}
		seen[c] = true
		if _, ok := PropertiesOf(c); !ok {
			t.Errorf("Classes() carries %q and the property table has no row for it: the report would print its kind, retryable and needs-owner as blanks", c)
		}
	}
	for c := range properties {
		if !slices.Contains(classes, c) {
			t.Errorf("the property table has a row for %q, which is not one of Classes(): a class no run can write is a figure the report would count at zero forever", c)
		}
	}
	kinds := []Kind{KindQuality, KindBudget, KindInfra, KindExternal, KindConfig, KindOther}
	for c, p := range properties {
		if !slices.Contains(kinds, p.Kind) {
			t.Errorf("%q's kind is %q, which is not one of the vocabulary's six: the report prints it in a cell that is a closed value, never a word a row chose", c, p.Kind)
		}
	}
	// A value from a newer build is not in the vocabulary, and saying so is the
	// whole answer a reader gets: it is never a guess at the nearest row.
	if p, ok := PropertiesOf(Class("delivered_draft")); ok {
		t.Errorf("PropertiesOf(%q) = %+v, true: a value outside Classes() has no properties, and answering with one is how a class nobody wrote becomes a figure", "delivered_draft", p)
	}
}

// verifyRecord is the record the cases below differ in one field of: a
// test run that left sha verified on a clean tree, which is the record
// ClassForVerify reads a class out of.
func verifyRecord(mutate func(*verify.Record)) verify.Record {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	rec := verify.Record{Kind: verify.KindTest, HeadSHA: sha, CleanTree: true, Passed: true}
	mutate(&rec)
	return rec
}

// TestClassifiesATimedOutVerifyStep: the final commit's test step stopped by
// its own clock is verify_timeout, and not the class it carried while the two
// were one — tests_failed, which says the work refused where nothing about the
// work was read at all. A retry on the same commit meets the same clock, so
// the class is what tells a person the setting is the thing to change.
//
// The neighbours are the near misses the order of the checks decides: a test
// record that failed on its own is still tests_failed, a record of another
// kind that timed out leaves the commit unverified, and a passing record names
// no class at all.
func TestClassifiesATimedOutVerifyStep(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name string
		rec  verify.Record
		want Class
	}{
		{"the suite was still running when its clock ran out",
			verifyRecord(func(r *verify.Record) { r.TimedOut, r.Passed = true, false }), VerifyTimeout},
		{"the suite ran and failed on its own",
			verifyRecord(func(r *verify.Record) { r.Passed, r.Failures = false, 3 }), TestsFailed},
		{"a build timed out, so the commit has no passing test",
			verifyRecord(func(r *verify.Record) { r.Kind, r.TimedOut, r.Passed = verify.KindBuild, true, false }), UnverifiedFinalCommit},
		{"the tree was not clean",
			verifyRecord(func(r *verify.Record) { r.CleanTree = false }), UnverifiedFinalCommit},
		{"the record is of another commit",
			verifyRecord(func(r *verify.Record) { r.HeadSHA = "ffffffffffffffffffffffffffffffffffffffff" }), UnverifiedFinalCommit},
		{"the suite passed on the commit", verifyRecord(func(*verify.Record) {}), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassForVerify(tc.rec, sha); got != tc.want {
				t.Errorf("ClassForVerify(%+v) = %q, want %q: the class says why the run did not end succeeded, and a timeout the setting caused is not the work refusing", tc.rec, got, tc.want)
			}
		})
	}
}

// TestClassifiesAStageTimeout: a stage that ran out of timeouts.stage is
// stage_timeout — the run's own machinery, retryable, and a person's to raise —
// rather than the two classes a reader would otherwise reach for: unclassified,
// which is a cause the vocabulary does not hold, and tests_failed, which is
// about the work and is the class the final commit's own suite carries.
//
// The stage's own clock is not the governance tripwire of the same word: a
// stage that passes the checkpoint's bound halts the run, and a halted run
// carries its halt's family (halted_governance), which is why this class is
// named for the failure and not for the stop.
func TestClassifiesAStageTimeout(t *testing.T) {
	if string(StageTimeout) != "stage_timeout" {
		t.Errorf("the class is spelled %q, want %q: the value is what a record carries and what the schema's enum publishes, so another spelling is a class no reader of a record ever finds", StageTimeout, "stage_timeout")
	}
	if !slices.Contains(Classes(), StageTimeout) {
		t.Fatalf("%q is not one of Classes(): the vocabulary is closed, so a class outside it is one no schema's enum and no report's table carries", StageTimeout)
	}
	p, ok := PropertiesOf(StageTimeout)
	if !ok {
		t.Fatalf("PropertiesOf(%q) answers nothing: a class with no property row prints as blanks in the report that groups by it", StageTimeout)
	}
	if p.Kind != KindInfra || !p.Retryable || !p.NeedsOwner {
		t.Errorf("stage_timeout's properties = %+v, want the run's own machinery, a re-run that may finish inside the bound, and a setting a person raises: the row is what tells a reader to change the bound rather than the work", p)
	}
}

// TestClassifiesAMissingCredential: a run that needed a credential the
// installation could not serve is no_credential — the run's own machinery,
// needing a person — and it is not halted_credential, which is the class of a
// run a halt carried there: one record holds one class, and the status says
// which of the two stops it was.
func TestClassifiesAMissingCredential(t *testing.T) {
	if string(NoCredential) != "no_credential" {
		t.Errorf("the class is spelled %q, want %q: the value is what a record carries and what the schema's enum publishes, so another spelling is a class no reader of a record ever finds", NoCredential, "no_credential")
	}
	if !slices.Contains(Classes(), NoCredential) {
		t.Fatalf("%q is not one of Classes(): the vocabulary is closed, so a class outside it is one no schema's enum and no report's table carries", NoCredential)
	}
	if NoCredential == HaltedCredential {
		t.Errorf("no_credential and halted_credential are one value: a halt's family and the credential a run could not get are two causes, and a report that counts them as one cannot name the fix for either")
	}
	p, ok := PropertiesOf(NoCredential)
	if !ok {
		t.Fatalf("PropertiesOf(%q) answers nothing: a class with no property row prints as blanks in the report that groups by it", NoCredential)
	}
	if p.Kind != KindInfra || !p.Retryable || !p.NeedsOwner {
		t.Errorf("no_credential's properties = %+v, want infra, a re-run once the account answers, and a person to make it answer: the class exists so the report names the credential rather than the cap beside it", p)
	}
}

// TestClassifiesAnAgentCrash: the run's own machinery dying under it is crash
// — the run's own machinery, retryable, and nobody's to fix first — rather
// than stage_no_result, which is a stage that ended without a result event and
// says nothing about why, or infra_error, which is a run that never got far
// enough to name anything at all.
func TestClassifiesAnAgentCrash(t *testing.T) {
	if string(Crash) != "crash" {
		t.Errorf("the class is spelled %q, want %q: the value is what a record carries and what the schema's enum publishes, so another spelling is a class no reader of a record ever finds", Crash, "crash")
	}
	if !slices.Contains(Classes(), Crash) {
		t.Fatalf("%q is not one of Classes(): the vocabulary is closed, so a class outside it is one no schema's enum and no report's table carries", Crash)
	}
	if Crash == StageNoResult || Crash == InfraError {
		t.Errorf("crash is spelled as %q: a class that reads as another is a cause no reader can tell apart from it", Crash)
	}
	p, ok := PropertiesOf(Crash)
	if !ok {
		t.Fatalf("PropertiesOf(%q) answers nothing: a class with no property row prints as blanks in the report that groups by it", Crash)
	}
	if p.Kind != KindInfra || !p.Retryable || p.NeedsOwner {
		t.Errorf("crash's properties = %+v, want infra, a re-run that tells a flake from a fault, and nothing a person has to do first: a crash is not a cap to raise or a checkpoint to read", p)
	}
}

// TestPreflightFailedProperties: a failed preflight command is the run's
// environment, which a person repairs and the same task then passes.
func TestPreflightFailedProperties(t *testing.T) {
	if string(PreflightFailed) != "preflight_failed" {
		t.Errorf("the class is spelled %q, want %q", PreflightFailed, "preflight_failed")
	}
	classes := Classes()
	if i := slices.Index(classes, PreflightFailed); i < 1 || classes[i-1] != ConfigInvalid {
		t.Errorf("%q is not listed after %q: %v", PreflightFailed, ConfigInvalid, classes)
	}
	want := Properties{Kind: KindInfra, Retryable: true, NeedsOwner: true}
	if p, ok := PropertiesOf(PreflightFailed); !ok || p != want {
		t.Errorf("PropertiesOf(%q) = %+v, %v, want %+v", PreflightFailed, p, ok, want)
	}
}

// TestEnvironmentProperties: a test that needs Docker fails on every run until
// a person changes the repository, so a rerun is never the answer.
func TestEnvironmentProperties(t *testing.T) {
	if string(Environment) != "environment" {
		t.Errorf("the class is spelled %q, want %q", Environment, "environment")
	}
	classes := Classes()
	if i := slices.Index(classes, Environment); i < 1 || classes[i-1] != PreflightFailed {
		t.Errorf("%q is not listed after %q: %v", Environment, PreflightFailed, classes)
	}
	want := Properties{Kind: KindInfra, Retryable: false, NeedsOwner: true}
	if p, ok := PropertiesOf(Environment); !ok || p != want {
		t.Errorf("PropertiesOf(%q) = %+v, %v, want %+v", Environment, p, ok, want)
	}
}

// TestClassifiesAnUnfinishedSuite: a suite that named no failed test is not
// failing tests; anything else that failed still is.
func TestClassifiesAnUnfinishedSuite(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for name, tc := range map[string]struct {
		unfinished bool
		exit       int
		failed     []string
		want       Class
	}{
		"with results":           {unfinished: true, exit: 1, want: UnverifiedFinalCommit},
		"killed without results": {unfinished: true, exit: 137, want: UnverifiedFinalCommit},
		"with a carried failure": {unfinished: true, exit: 1, failed: []string{"p.B"}, want: UnverifiedFinalCommit},
		"exit 1 without results": {exit: 1, want: TestsFailed},
		"a failed build":         {exit: 1, failed: []string{"q.[build failed]"}, want: TestsFailed},
		"no test results":        {exit: 1, failed: []string{"q.[no test results]"}, want: TestsFailed},
	} {
		t.Run(name, func(t *testing.T) {
			rec := verifyRecord(func(r *verify.Record) {
				r.Passed, r.Unfinished, r.ExitCode, r.Failed = false, tc.unfinished, tc.exit, tc.failed
			})
			if got := ClassForVerify(rec, sha); got != tc.want {
				t.Errorf("ClassForVerify = %q, want %q", got, tc.want)
			}
		})
	}
}

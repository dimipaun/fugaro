package runner

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

func TestFindingKeyMatchesTriage(t *testing.T) {
	f := Finding{Severity: "nit", File: "a/b.go", Summary: "leaks"}
	if got, want := FindingKey(f.File, f.Summary), findingKey(f); got != want {
		t.Fatalf("FindingKey = %s, triage writes %s", got, want)
	}
}

const testedSHA = "1111111111111111111111111111111111111111"

func runnerTest(n int, edit func(*verify.Record)) verify.Record {
	v := verify.Record{N: n, Kind: verify.KindTest, Scope: verify.ScopeRun, HeadSHA: testedSHA, CleanTree: true, Passed: true, Runner: true}
	if edit != nil {
		edit(&v)
	}
	return v
}

func verified(records ...verify.Record) bool {
	return VerifiedAt(&runstore.Record{HeadSHA: testedSHA, Verify: records}, testedSHA)
}

func TestVerifiedAtNeedsTheRunnersOwnPassOnThatCommit(t *testing.T) {
	if !verified(runnerTest(1, nil)) {
		t.Fatal("the runner's own clean pass is not verified")
	}
	if VerifiedAt(nil, testedSHA) || verified() {
		t.Error("no record verified a commit")
	}
	if VerifiedAt(&runstore.Record{Verify: []verify.Record{runnerTest(1, nil)}}, "2222222222222222222222222222222222222222") {
		t.Error("another commit is verified")
	}
	for name, edit := range map[string]func(*verify.Record){
		"the agent's": func(v *verify.Record) { v.Runner = false },
		"a failure":   func(v *verify.Record) { v.Passed = false },
		"a dirty one": func(v *verify.Record) { v.CleanTree = false },
		"a build":     func(v *verify.Record) { v.Kind = verify.KindBuild },
	} {
		if verified(runnerTest(1, edit)) {
			t.Errorf("%s record verified the commit", name)
		}
	}
	if verified(runnerTest(1, nil), runnerTest(2, func(v *verify.Record) { v.Passed = false })) {
		t.Error("an older pass hid a newer failure")
	}
}

// sinceOn is a `since` pass of testedSHA measured from an earlier commit, and
// that commit's own record.
func sinceOn(edit func(*verify.Record)) []verify.Record {
	from := "3333333333333333333333333333333333333333"
	first := runnerTest(1, func(v *verify.Record) {
		v.HeadSHA = from
		if edit != nil {
			edit(v)
		}
	})
	return []verify.Record{first, runnerTest(2, func(v *verify.Record) { v.Scope, v.BaseSHA = verify.ScopeSince, &from })}
}

func TestVerifiedAtRefusesAnExcusedRun(t *testing.T) {
	excused := func(v *verify.Record) { v.Passed, v.Excused = false, true }
	if verified(runnerTest(1, excused)) {
		t.Error("an excused run verified the commit")
	}
	if !verified(sinceOn(nil)...) {
		t.Fatal("a chain of passes is not verified")
	}
	if verified(sinceOn(excused)...) {
		t.Error("a chain resting on an excused run verified the commit")
	}
	end := runnerTest(2, func(v *verify.Record) { v.TestSelection = &verify.RecordSelection{End: true, PassedBefore: 1} })
	if verified(runnerTest(1, excused), end) {
		t.Error("a selection beside an excused run of the commit verified it")
	}
}

func TestVerifiedAtRefusesAScopedRun(t *testing.T) {
	if verified(runnerTest(1, func(v *verify.Record) { v.ScopeFilter = "-run TestX ./a" })) {
		t.Error("a scoped run verified the commit")
	}
}

func TestVerifiedAtRefusesUnclearedFailuresAndAnEmptySelection(t *testing.T) {
	for _, reason := range []string{ReasonUnreadFailures, ReasonUnplacedFailures} {
		rec := &runstore.Record{HeadSHA: testedSHA, Reason: reason, Verify: []verify.Record{runnerTest(1, nil)}}
		if VerifiedAt(rec, testedSHA) {
			t.Errorf("verified a run whose reason is %q", reason)
		}
	}
	if verified(runnerTest(1, func(v *verify.Record) { v.TestSelection = &verify.RecordSelection{End: true} })) {
		t.Error("a selection that ran no test verified the commit")
	}
}

func TestVerifiedAtCountsAReusedVerify(t *testing.T) {
	// A `since` pass with no chain here: only the run's own reuse names it.
	base := "4444444444444444444444444444444444444444"
	rec := &runstore.Record{HeadSHA: testedSHA, Verify: []verify.Record{runnerTest(1, func(v *verify.Record) { v.Scope, v.BaseSHA = verify.ScopeSince, &base })}}
	if VerifiedAt(rec, testedSHA) {
		t.Fatal("an unchained since run verified the commit")
	}
	rec.FinalVerifyReused = 1
	if !VerifiedAt(rec, testedSHA) {
		t.Error("the verify the run reused does not count")
	}
	if !verified(runnerTest(1, func(v *verify.Record) { v.TestSelection = &verify.RecordSelection{End: true, Selected: 1} })) {
		t.Error("an end-of-run selection does not count")
	}
}

// Reason may name another cause, or none, while an earlier run's failures stand.
func TestVerifiedAtRefusesAFollowUpsSelectedPass(t *testing.T) {
	for name, reason := range map[string]string{"a follow-up with another reason": draftOnRequestReason, "a rung 0 rebase": ""} {
		rec := &runstore.Record{HeadSHA: testedSHA, Reason: reason, FollowUp: &runstore.FollowUp{PR: 7},
			Verify: []verify.Record{runnerTest(1, func(v *verify.Record) { v.TestSelection = &verify.RecordSelection{End: true, Selected: 1} })}}
		if VerifiedAt(rec, testedSHA) {
			t.Errorf("%s: a selected pass verified the commit", name)
		}
	}
}

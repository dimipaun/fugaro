package stalled

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestDecideTable is the rule whole: each row is one pull request's runs,
// oldest first, and the decision those runs answer. The class words are spelled
// as a record writes them rather than through this package's own constants,
// because the table's job is to pin what the decision makes of the words runs
// really carry.
func TestDecideTable(t *testing.T) {
	const (
		draft    = runstore.OutcomeDraft
		reviewed = runstore.OutcomeReviewed
	)
	tests := []struct {
		name string
		runs []Run
		// security is the pull request's own answer to the path classifier,
		// apart from any run's: a landing takes the whole diff.
		security bool
		want     Decision
	}{
		{
			name: "one failed run is followed up",
			runs: []Run{{Class: "verify_timeout", Outcome: draft}},
			want: Decision{Kind: Launch, Reason: ReasonStalled},
		},
		{
			name: "the failure the night ended on is followed up",
			runs: []Run{{Class: failure.TestsFailed, Outcome: draft}},
			want: Decision{Kind: Launch, Reason: ReasonStalled},
		},
		{
			name: "a run that names no class at all is still followed up",
			runs: []Run{{Outcome: draft}},
			want: Decision{Kind: Launch, Reason: ReasonStalled},
		},
		{
			name: "a failed preflight stops on the first run",
			runs: []Run{{Class: failure.PreflightFailed, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.PreflightFailed},
		},
		{
			name: "a job without what the tests need stops on the first run",
			runs: []Run{{Class: failure.Environment, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.Environment},
		},
		{
			name: "a verified final commit with a shipped review lands",
			runs: []Run{{Outcome: draft, Verified: true, Verdict: runstore.VerdictShip}},
			want: Decision{Kind: Land, Reason: ReasonVerifiedAndShipped},
		},
		{
			name: "a verified commit the review did not ship does not land",
			runs: []Run{{Outcome: draft, Verified: true, Verdict: "changes"}},
			want: Decision{Kind: Launch, Reason: ReasonStalled},
		},
		{
			name: "a shipped review over an unverified commit does not land",
			runs: []Run{{Outcome: draft, Verdict: runstore.VerdictShip}},
			want: Decision{Kind: Launch, Reason: ReasonStalled},
		},
		{
			name:     "a security path holds the landing for a person",
			runs:     []Run{{Outcome: draft, Verified: true, Verdict: runstore.VerdictShip}},
			security: true,
			want:     Decision{Kind: Stop, Reason: ReasonSecurityPath},
		},
		{
			name: "a security path on an earlier run holds the landing too",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Outcome: draft, Verified: true, Verdict: runstore.VerdictShip},
			},
			security: true,
			want:     Decision{Kind: Stop, Reason: ReasonSecurityPath},
		},
		{
			name: "a landing is taken after the allowance is spent",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Outcome: draft, Verified: true, Verdict: runstore.VerdictShip},
			},
			want: Decision{Kind: Land, Reason: ReasonVerifiedAndShipped},
		},
		{
			name: "the same class twice stops and names its setting",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: "verify_timeout", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonSameClass, Class: "verify_timeout", Setting: SettingVerifyTimeout},
		},
		{
			name: "a stage timeout twice names the stage budget",
			runs: []Run{
				{Class: "stage_timeout", Outcome: draft},
				{Class: "stage_timeout", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonSameClass, Class: "stage_timeout", Setting: SettingStageTimeout},
		},
		{
			name: "two crashes stop with no setting to name",
			runs: []Run{
				{Class: "crash", Outcome: draft},
				{Class: "crash", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonSameClass, Class: "crash"},
		},
		{
			name: "two different classes spend the allowance and stop",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: "stage_timeout", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonAttemptsSpent, Class: "stage_timeout", Setting: SettingStageTimeout},
		},
		{
			name: "a third run stops whatever the classes say",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: "stage_timeout", Outcome: draft},
				{Class: "crash", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonAttemptsSpent, Class: "crash"},
		},
		{
			name: "a missing credential is never followed up",
			runs: []Run{{Class: "no_credential", Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: "no_credential", Setting: SettingCredential},
		},
		{
			name: "a missing credential after another class still stops",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: "no_credential", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: "no_credential", Setting: SettingCredential},
		},
		{
			name: "a credential halt is never followed up",
			runs: []Run{{Class: failure.HaltedCredential, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.HaltedCredential, Setting: SettingCredential},
		},
		{
			name: "a budget halt is never followed up",
			runs: []Run{{Class: failure.HaltedBudget, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.HaltedBudget, Setting: SettingBudget},
		},
		{
			name: "a governance halt is never followed up",
			runs: []Run{{Class: failure.HaltedGovernance, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.HaltedGovernance, Setting: SettingPolicy},
		},
		{
			name: "the kill switch is never followed up",
			runs: []Run{{Class: failure.HaltedKillSwitch, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.HaltedKillSwitch, Setting: SettingBudget},
		},
		{
			name: "a cancelled run is never followed up",
			runs: []Run{{Class: failure.Cancelled, Outcome: draft}},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.Cancelled},
		},
		{
			name: "a halt a person owes stops after another class too",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: failure.HaltedBudget, Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonNeedsAPerson, Class: failure.HaltedBudget, Setting: SettingBudget},
		},
		{
			name: "a stop names the last attempt's class and setting",
			runs: []Run{
				{Class: "no_credential", Outcome: draft},
				{Class: "verify_timeout", Outcome: draft},
			},
			want: Decision{Kind: Stop, Reason: ReasonAttemptsSpent, Class: "verify_timeout", Setting: SettingVerifyTimeout},
		},
		{
			name: "a review run is not an attempt",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Outcome: reviewed},
			},
			want: Decision{Kind: Launch, Reason: ReasonStalled},
		},
		{
			name: "a review run does not erase the class it read",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: "verify_timeout", Outcome: draft},
				{Outcome: reviewed},
			},
			want: Decision{Kind: Stop, Reason: ReasonSameClass, Class: "verify_timeout", Setting: SettingVerifyTimeout},
		},
		{
			name: "an outcome this build does not know is an attempt",
			runs: []Run{
				{Class: "verify_timeout", Outcome: draft},
				{Class: "verify_timeout", Outcome: "something_new"},
			},
			want: Decision{Kind: Stop, Reason: ReasonSameClass, Class: "verify_timeout", Setting: SettingVerifyTimeout},
		},
		{
			name: "a pull request whose only run was a review is not followed up",
			runs: []Run{{Outcome: reviewed}},
			want: Decision{Kind: Stop, Reason: ReasonNoRun},
		},
		{
			name: "no runs at all stop",
			want: Decision{Kind: Stop, Reason: ReasonNoRun},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pr := PR{Runs: tt.runs, SecurityPath: tt.security}
			if got := Decide(pr); got != tt.want {
				t.Errorf("Decide(%+v) = %+v, want %+v", pr, got, tt.want)
			}
		})
	}
}

func TestDecideStopsOnADraftKeptOnRequest(t *testing.T) {
	got := Decide(PR{Runs: []Run{{Outcome: runstore.OutcomeDraft, Verified: true, Verdict: runstore.VerdictShip, DraftOnRequest: true}}})
	if want := (Decision{Kind: Stop, Reason: ReasonKeptDraft}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDecideUnchangedWithoutDraftOnRequest(t *testing.T) {
	got := Decide(PR{Runs: []Run{{Outcome: runstore.OutcomeDraft}}})
	if want := (Decision{Kind: Launch, Reason: ReasonStalled}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// shippedPR is a pull request that would land but for its upstreams.
func shippedPR() PR {
	return PR{Runs: []Run{{Outcome: runstore.OutcomeDraft, Verified: true, Verdict: runstore.VerdictShip}}}
}

func TestDecideStopsOnOpenUpstream(t *testing.T) {
	pr := shippedPR()
	pr.UpstreamOpen = []string{"acme/lib#7"}
	if got := Decide(pr); got != (Decision{Kind: Stop, Reason: ReasonUpstream}) {
		t.Errorf("Decide = %+v, want the upstream stop", got)
	}
	// Only the landing waits: a follow-up is still launched.
	pr.Runs[0].Verdict = "changes"
	if got := Decide(pr); got.Kind != Launch {
		t.Errorf("Decide = %+v, want a launch", got)
	}
}

func TestDecideStopsOnUnbumped(t *testing.T) {
	pr := shippedPR()
	pr.Unbumped = []string{"acme/lib#7"}
	if got := Decide(pr); got != (Decision{Kind: Stop, Reason: ReasonUpstream}) {
		t.Errorf("Decide = %+v, want the upstream stop", got)
	}
}

// TestDecideSkipsBumpTries: a bump try (outcome release_pending, or a task with
// release_bump) is no attempt (D4945).
func TestDecideSkipsBumpTries(t *testing.T) {
	first := Run{Class: failure.TestsFailed, Outcome: runstore.OutcomeDraft}
	for name, try := range map[string]Run{
		"release_pending": {Outcome: runstore.OutcomeReleasePending},
		"release_bump":    {Class: failure.TestsFailed, Outcome: runstore.OutcomeDraft, ReleaseBump: true},
	} {
		got := Decide(PR{Runs: []Run{first, try, try}})
		if want := (Decision{Kind: Launch, Reason: ReasonStalled}); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

// TestDecideLandsOnlyAfterAGoodBump: a bump run after the last attempt holds
// the landing unless it too is verified and shipped.
func TestDecideLandsOnlyAfterAGoodBump(t *testing.T) {
	shipped := Run{Outcome: runstore.OutcomeDraft, Verified: true, Verdict: runstore.VerdictShip}
	good := shipped
	good.ReleaseBump = true
	bad := Run{Class: failure.TestsFailed, Outcome: runstore.OutcomeDraft, ReleaseBump: true}
	pending := Run{Outcome: runstore.OutcomeReleasePending, ReleaseBump: true}
	review := Run{Outcome: runstore.OutcomeReviewed}
	kept := good
	kept.DraftOnRequest = true
	cancelled := bad
	cancelled.Class = failure.Cancelled
	for name, tc := range map[string]struct {
		runs []Run
		want Reason
	}{
		"failed bump":          {[]Run{shipped, bad}, ReasonStalled},
		"failed then skipped":  {[]Run{shipped, bad, pending, review}, ReasonStalled},
		"good bump":            {[]Run{shipped, bad, good, review}, ReasonVerifiedAndShipped},
		"only pending":         {[]Run{shipped, pending}, ReasonVerifiedAndShipped},
		"bad bump, then fixed": {[]Run{shipped, bad, shipped}, ReasonVerifiedAndShipped},
		"allowance spent":      {[]Run{shipped, shipped, bad}, ReasonAttemptsSpent},
		"kept-draft bump":      {[]Run{shipped, kept, pending}, ReasonKeptDraft},
		"cancelled bump":       {[]Run{shipped, cancelled, review}, ReasonNeedsAPerson},
	} {
		if got := Decide(PR{Runs: tc.runs}); got.Reason != tc.want {
			t.Errorf("%s: %+v, want %s", name, got, tc.want)
		}
	}
}

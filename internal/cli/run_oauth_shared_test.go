package cli

//fugaro:labels run

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// A run's credential is the routing table's: a launch derives no account for
// its profile job, `--token` is refused naming `--pool`, and a task that
// recorded an account still launches, on the table.

// TestTokenOnAProfileJobNamesPool: a written --token is refused before any
// launch, and the refusal names the flag that replaced it.
//
// Mutation (run, restore): let a written name through claudeAccountChoice as a
// recorded one is — the launch starts and the test fails.
func TestTokenOnAProfileJobNamesPool(t *testing.T) {
	f := newProjectJobServingFixture(t)
	projectJobCheckout(t)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261217-100000-aaaa", "--token", "acme-personal", "Add a feature")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--pool") {
		t.Fatalf("err = %v, want a user error naming --pool", err)
	}
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("%d Cloud Run calls, want none", n)
	}
}

// TestSentinelSelectionRefusedWithItsRealCause: a written sentinel is refused
// saying the routing table serves that key, never naming an auth that could not
// be read, with and without a checkout of the repository.
//
// Mutation (run, restore): fold the sentinel arm into the account one — the
// refusal stops naming the routing table and the test fails.
func TestSentinelSelectionRefusedWithItsRealCause(t *testing.T) {
	for _, checkout := range []bool{true, false} {
		for _, key := range []string{config.AnthropicKeyAccount, config.ProviderKeyAccount} {
			t.Run(key, func(t *testing.T) {
				f := newProjectJobServingFixture(t)
				if checkout {
					projectJobCheckout(t)
				}
				_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261217-100000-bbbb", "--token", key, "Add a feature")
				if ExitCode(err) != ExitUserError {
					t.Fatalf("err = %v, want a user error", err)
				}
				msg := err.Error()
				if !strings.Contains(msg, "routing table serves") || !strings.Contains(msg, key) || strings.Contains(msg, "could not be read") {
					t.Errorf("checkout %v: the refusal does not give its real cause: %v", checkout, err)
				}
				if len(msg) > 140 {
					t.Errorf("the refusal is %d characters: %v", len(msg), err)
				}
				if n := len(f.run.RunRequests()); n != 0 {
					t.Fatalf("%d Cloud Run calls, want none", n)
				}
			})
		}
	}
}

// TestFollowUpOfAnAccountRunLaunches: a follow-up whose previous run recorded a
// named account the config no longer allows launches on the routing table, with
// one note naming the recorded account; the task keeps the name it recorded.
//
// Mutation (run, restore): hold the recorded name to the allow-list again — the
// follow-up is refused naming claude_accounts and the test fails.
func TestFollowUpOfAnAccountRunLaunches(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	seedAppFollowUpRoot(t, f, "acme-personal")
	var warned bytes.Buffer
	prevWarn := launchWarn
	launchWarn = &warned
	t.Cleanup(func() { launchWarn = prevWarn })

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "more work"); err != nil {
		t.Fatalf("a follow-up of a run recorded on a named account: %v", err)
	}
	if n := len(f.run.RunRequests()); n != 1 {
		t.Fatalf("%d Cloud Run calls, want one", n)
	}
	if n := strings.Count(warned.String(), "acme-personal"); n != 1 {
		t.Errorf("the note names the recorded account %d times, want once:\n%s", n, warned.String())
	}
	if got := readSpec(t, f, fuID).OAuthToken; got != "acme-personal" {
		t.Errorf("the follow-up's task records %q, want the account its previous run recorded", got)
	}
}

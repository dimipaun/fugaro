package cli

//fugaro:labels unplaced

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
)

// TestRepeatOfAStoredAccountNoLongerDeclaredRuns: a repeat reuses a stored task
// whose account was taken out of claude_accounts since, and it is not refused:
// the routing table picks a run's credential, so the recorded name chooses
// nothing and a repeat never fails on its history. storedRepeat is the funnel
// every reuse shape passes through (--continues, --pr, a review recipe, --retry).
//
// Mutation (run, restore): hold a recorded name to the allow-list again in
// claudeAccountFor — the repeat is refused and the test fails.
func TestRepeatOfAStoredAccountNoLongerDeclaredRuns(t *testing.T) {
	f := newCloudFixture(t)
	otherCheckout(t, f)
	const id = "20261113-120000-c1c1"
	spec := firstRunSpec(id)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)

	b, err := blobx.Open(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	got, err := storedRepeat(context.Background(), envOn(t, f, b), appSlug, &runOptions{runID: id}, 0, "x", 0)
	if err != nil {
		t.Fatalf("a repeat of a task recorded on an undeclared account: %v", err)
	}
	if got == nil || got.OAuthToken != "acme-overflow" {
		t.Errorf("the repeat answers %+v, want the stored task with the account it recorded", got)
	}
}

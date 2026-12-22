package cli

//fugaro:labels run

import (
	"testing"
	"time"
)

// TestRunDraftStoresTheField: --draft writes task.draft, and a launch without
// it writes none.
func TestRunDraftStoresTheField(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261222-100000-abcd", "--draft", "A task"); err != nil {
		t.Fatal(err)
	}
	if !readSpec(t, f, "20261222-100000-abcd").Draft {
		t.Fatal("task.draft is false after --draft")
	}
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261222-100001-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	if readSpec(t, f, "20261222-100001-abcd").Draft {
		t.Fatal("task.draft is true without --draft")
	}
}

// TestFollowUpDoesNotInheritDraft: a kept draft's next round is an ordinary
// run unless --draft is given again.
func TestFollowUpDoesNotInheritDraft(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if readSpec(t, f, fuID).Draft {
		t.Fatal("the follow-up inherited draft")
	}
}

// TestFollowUpStoresDraftWhenGivenAgain: --draft on a --pr follow-up is stored.
func TestFollowUpStoresDraftWhenGivenAgain(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--draft", "again"); err != nil {
		t.Fatal(err)
	}
	if !readSpec(t, f, fuID).Draft {
		t.Fatal("--draft on a follow-up was not stored")
	}
}

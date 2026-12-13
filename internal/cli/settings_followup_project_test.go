package cli

//fugaro:labels settings,project

import (
	"slices"
	"testing"
)

// The owner's local follow-up block, one account of each provider: the project
// list is one flat list for every repository of the installation, and the two
// providers' formats never overlap (R2).
const (
	projectFollowupGitHubID    = "100000001"
	projectFollowupBitbucketID = "557058:00000000-0000-0000-0000-000000000001"
)

// TestProjectFollowupSettingsGetNamesPolicy (A5, R3): the owner's local block,
// published, is what a run of the project reads, and `settings get` names the
// policy layer as the one that decided both members. It is the read half of
// A5's end-to-end: the block the owner writes into the local config reaches the
// node through the publish, and the settings read reports the node — not the
// local file — as the value a run gets.
func TestProjectFollowupSettingsGetNamesPolicy(t *testing.T) {
	f := newProjectFixture(t, "followup:\n  trusted: [\""+projectFollowupGitHubID+"\", \""+projectFollowupBitbucketID+"\"]\n  allow_public: true\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.Followup == nil {
		t.Fatal("the published node carries no followup member the local config states")
	}
	if want := []string{projectFollowupGitHubID, projectFollowupBitbucketID}; !slices.Equal(p.Followup.Trusted, want) {
		t.Errorf("followup.trusted = %v, want %v", p.Followup.Trusted, want)
	}
	if !p.Followup.AllowPublic {
		t.Errorf("followup.allow_public = false, want the file's true")
	}

	// The published node is the level a run of this project gets, and the read
	// says so: the local config is what the publish wrote from and never a value
	// a run reads (R3).
	trusted := rowOf(t, readSettingsJSON(t, "followup.trusted"), "followup.trusted", "project")
	if trusted.Wins != "policy" || deref(trusted.Value) != projectFollowupGitHubID+", "+projectFollowupBitbucketID {
		t.Errorf("followup.trusted = %q/%q, want the owner's list with WINS policy", deref(trusted.Value), trusted.Wins)
	}
	allow := rowOf(t, readSettingsJSON(t, "followup.allow_public"), "followup.allow_public", "project")
	if allow.Wins != "policy" || deref(allow.Value) != "true" {
		t.Errorf("followup.allow_public = %q/%q, want true with WINS policy", deref(allow.Value), allow.Wins)
	}
}

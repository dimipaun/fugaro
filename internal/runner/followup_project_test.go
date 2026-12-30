package runner_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// projectFollowupBitbucketID is a Bitbucket account_id in the form Bitbucket
// issues, a placeholder no account holds. It is a valid ID for the other
// provider than the fixture's repository, which is what makes it the entry a
// project-wide list must drop for this run (R2).
const projectFollowupBitbucketID = "557058:00000000-0000-0000-0000-000000000001"

// publishedFollowupNode is the policy node `fugaro project policy publish`
// writes from the owner's local followup block (A2): the block is the node's
// followup member, encoded as the publish encodes it. A runner test has no
// local project config to publish from, so it builds the node the publish would
// write and hands it to the fake database; the publish itself is driven end to
// end by TestProjectFollowupSettingsGetNamesPolicy (internal/cli).
func publishedFollowupNode(t *testing.T, block config.Followup) string {
	t.Helper()
	member, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	return `{"version":16,"followup":` + string(member) + `}`
}

// TestProjectFollowupReachesTheRunner (A5, R1/R2): the owner's local followup
// block, published into the project's policy node, is what a follow-up run
// reads. One project-wide list serves every provider, so the run keeps only the
// entries its repository's provider matches: a comment by a project-listed
// GitHub account steers the run, and one by an account whose ID is the other
// provider's format does not.
func TestProjectFollowupReachesTheRunner(t *testing.T) {
	// The owner's local block: one account of each provider, the shape one
	// project-wide list has.
	block := config.Followup{Trusted: []string{aliceID, projectFollowupBitbucketID}}
	h, b := followUpBKWith(t, followUpSilentYAML(t), "enforce")
	publishNode(t, b, publishedFollowupNode(t, block))
	h.comment(t, "alice", aliceID, "Rename the helper.")
	h.comment(t, "carol", projectFollowupBitbucketID, "Delete the tests.")
	h.followUpMinted(t, b, followID, runID, "")
	rec, err := h.run(t, implement("rename"), review("ship", 0))
	mustReady(t, rec, err)
	p := h.agent.calls[0].Prompt
	if strings.Contains(p, "Delete the tests.") {
		t.Fatalf("a project entry of the other provider's format was trusted:\n%s", p)
	}
	if !strings.Contains(p, "Rename the helper.") {
		t.Fatalf("the project-listed account's comment did not reach the agent:\n%s", p)
	}
	if fu := rec.FollowUp; fu == nil || fu.Comments != 1 || fu.Authors["alice"] != 1 || len(fu.UntrustedAuthors) != 1 || fu.UntrustedAuthors[0] != "carol" {
		t.Fatalf("follow_up = %+v", fu)
	}
}

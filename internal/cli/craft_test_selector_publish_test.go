package cli

//fugaro:labels unplaced

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// releaseBehindReads is the previous release's read of the node's crafts: a
// closed set without test-selector, decoded strictly.
func releaseBehindReads(t *testing.T, node []byte) {
	t.Helper()
	var doc struct {
		Crafts json.RawMessage `json:"crafts"`
	}
	if err := json.Unmarshal(node, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Crafts == nil {
		return
	}
	var old struct {
		Coder          config.Craft `json:"coder"`
		Review         config.Craft `json:"review"`
		SeniorReview   config.Craft `json:"senior-review"`
		SecurityReview config.Craft `json:"security-review"`
		MergeJudge     config.Craft `json:"merge-judge"`
	}
	dec := json.NewDecoder(bytes.NewReader(doc.Crafts))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&old); err != nil {
		t.Errorf("the release behind refuses the policy: %v", err)
	}
}

// The policy stage runs while the old images and service are still reading the
// node, so it carries none of the block; the effort stage publishes it once
// they are current.
func TestUpdateHoldsTestSelectorWhileAReaderIsOld(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.lc.Crafts = config.Crafts{TestSelector: config.Craft{Model: "claude-haiku-4-5", Access: config.CredentialVertex}}

	s := newPolicyMigrateStage(rg.e)
	if _, _, err := s.plan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := publishedCrafts(rg.e.lc, &projectpolicy.Policy{}); got != nil {
		t.Errorf("the policy stage would publish %+v", got)
	}

	seedInstallationTfvars(t, rg.e, credentialsImageAt("0.1.0"))
	rg.run(t)
	raw, _ := rg.nodeRaw(t, rg.e)
	releaseBehindReads(t, raw)
	if rg.nodeWrites() != 0 {
		t.Errorf("the block was published under the hold:\n%s", raw)
	}

	seedInstallationTfvars(t, rg.e, credentialsImageAt(releaseVersion()))
	rg.run(t)
	raw, _ = rg.nodeRaw(t, rg.e)
	node, ok, err := projectpolicy.Decode(raw)
	if err != nil || !ok || node.Crafts == nil || node.Crafts.TestSelector != rg.e.lc.Crafts.TestSelector {
		t.Fatalf("test-selector is not on the node after the hold lifted (%v):\n%s", err, raw)
	}
}

// The whole update over a catalog image the release behind built.
func TestUpdateLeavesTheReleaseBehindAbleToReadATestSelectorProject(t *testing.T) {
	r, _, _ := catalogStaleRigYAML(t, catalogStaleYAML+"crafts:\n  test-selector: { model: claude-haiku-4-5 }\n", releaseBehindBuild(), thisReleaseBuild())
	fakeTerminal(t)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	releaseBehindReads(t, raw)
}

// The craft classifiers read the selector's access, effort and limit, so a
// change of those alone is not also a loosening of an unread "crafts" member.
func TestTestSelectorCraftIsReadByTheClassifiers(t *testing.T) {
	old := &projectpolicy.Policy{Crafts: &config.Crafts{}}
	new := &projectpolicy.Policy{Crafts: &config.Crafts{TestSelector: config.Craft{
		Access: config.CredentialVertex, Effort: "low", MaxOutputTokens: 1000,
	}}}
	if got := unknownWidening(old, new); len(got) != 0 {
		t.Errorf("unknownWidening = %+v", got)
	}
}

func TestCuttingTheTestSelectorsLimitAndEffortIsNoLoosening(t *testing.T) {
	node := func(effort string, limit int64) *projectpolicy.Policy {
		return &projectpolicy.Policy{Crafts: &config.Crafts{TestSelector: config.Craft{Effort: effort, MaxOutputTokens: limit}}}
	}
	if got := policyLooseningBetween(node("max", 2000), node("low", 1000), nil); len(got) != 0 {
		t.Errorf("loosening = %q", policyCeilingNames(got))
	}
}

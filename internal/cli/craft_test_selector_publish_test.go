package cli

//fugaro:labels unplaced

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

// selectorNode is the published node, read as the next update reads it.
func selectorNode(t *testing.T, r *convergeRig) *projectpolicy.Policy {
	t.Helper()
	raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := projectpolicy.DecodeStrict(raw)
	if err != nil || node.Crafts == nil || node.ModelRouting == nil {
		t.Fatalf("the next update cannot read the node: %v\n%s", err, raw)
	}
	return node
}

// The policy stage writes the table before the effort stage runs, so the model
// has to go with it: beside the new table the old one has no route (#6957). An
// update that failed on it left the edited file and the old node, which is
// where each of these starts.
func TestUpdateSwapsTheTestSelectorsModelAndRoute(t *testing.T) {
	const a, b = "mistralai/mistral-5-flash", "deepseek/deepseek-v4.1-flash"
	published := strings.NewReplacer("coder: { models: ["+b+", "+a+"] }", "test-selector: { model: "+a+" }",
		`match: "deepseek/*"`, `match: "mistralai/*"`).Replace(listUpdateYAML)
	const listed = "deepseek/deepseek-v4.1-pro"
	provider, vertex := `"deepseek/*", chain: [{ kind: provider, provider: openrouter }]`, `"claude-*", chain: [{ kind: vertex }]`
	for name, c := range map[string]struct {
		craft, route string
		// reader is the catalog image's build when the edit is made: one the
		// release behind built keeps the hold on for the whole update.
		reader catalogBuild
		want   config.Craft
	}{
		"model alone":              {"{ model: " + b + " }", provider, thisReleaseBuild(), config.Craft{Model: b}},
		"model alone, old image":   {"{ model: " + b + " }", provider, releaseBehindBuild(), config.Craft{Model: b}},
		"list beside":              {"{ models: [" + b + ", " + listed + "] }", provider, thisReleaseBuild(), listCraft(b, listed)},
		"list beside, old image":   {"{ models: [" + b + ", " + listed + "] }", provider, releaseBehindBuild(), config.Craft{Model: b}},
		"effort beside":            {"{ model: claude-sonnet-5-5, effort: low }", vertex, thisReleaseBuild(), config.Craft{Model: "claude-sonnet-5-5", Effort: "low"}},
		"effort beside, old image": {"{ model: claude-sonnet-5-5, effort: low }", vertex, releaseBehindBuild(), config.Craft{Model: "claude-sonnet-5-5"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, _, _ := catalogStaleRigYAML(t, published, thisReleaseBuild(), thisReleaseBuild())
			fakeTerminal(t)
			update := func(step string) {
				t.Helper()
				if out, errOut, err := executeStdin(t, "", "update"); err != nil {
					t.Fatalf("%s: %v\n%s%s", step, err, out, errOut)
				}
			}
			nodeWrites := (&mapRetireRig{db: r.db}).nodeWrites
			update("first")
			if got := selectorNode(t, r).Crafts.TestSelector; got != (config.Craft{Model: a}) {
				t.Fatalf("first: the node's test selector = %+v", got)
			}

			path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
			doc, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			swapped := regexp.MustCompile(`test-selector:\s+model: \S+`).ReplaceAllString(string(doc), "test-selector: "+c.craft)
			swapped = regexp.MustCompile(`match: mistralai/\*\s+chain:\s+- kind: provider\s+provider: openrouter`).ReplaceAllString(swapped, "{ match: "+c.route+" }")
			if !strings.Contains(swapped, c.craft) || !strings.Contains(swapped, c.route) {
				t.Fatalf("the edit did not land in\n%s", doc)
			}
			if err := os.WriteFile(path, []byte(swapped), 0o600); err != nil {
				t.Fatal(err)
			}
			putCatalogRecord(t, mustSlug("github", "acme/app"), "server", c.reader)

			update("swapped")
			node := selectorNode(t, r)
			if got := node.Crafts.TestSelector; got != c.want {
				t.Errorf("the node's test selector = %+v, want %+v", got, c.want)
			}
			if es := node.ModelRouting.Entries; len(es) != 1 || !strings.HasPrefix(c.route, `"`+es[0].Match+`"`) {
				t.Errorf("the node's routes = %+v, want the new one alone", es)
			}
			writes := nodeWrites()
			update("again")
			if nodeWrites() != writes {
				t.Errorf("a second update wrote the node again: %+v", selectorNode(t, r).Crafts)
			}
		})
	}
}

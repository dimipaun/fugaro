package cli

//fugaro:labels update

import (
	"context"
	"maps"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// update_held_publish_test.go is D3644 as amended (O4) at the two writers of
// per-repository entries in the policy node: a repository the run holds keeps
// the entry the node already carries, so a release that moves the map does not
// reach it while it stays held. Nothing produces a hold until the repository
// stage lands, so each test names the held set itself (heldRepoStage).
//
// Every test is hermetic: the fixtures' fake RTDB and local config, no cloud.

// heldRepoStage is a fabricated holder: it settles done and reports the set a
// test names, so every stage behind it reads that set off the loop (Held).
type heldRepoStage struct{ held []string }

// Its name is the repository stage's, because a run's stages are validated
// against the canonical names (initflow.Validate); nothing produces a hold until
// that stage really does, so the holder stands in for it.
func (heldRepoStage) Name() string { return initflow.Repository }

func (heldRepoStage) Check(context.Context) (initflow.Status, error) {
	return initflow.Status{State: initflow.Done}, nil
}

func (heldRepoStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{NothingToDo: true}, nil
}

func (heldRepoStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	return initflow.Outcome{}, nil
}

func (heldRepoStage) Verify(context.Context) error { return nil }

func (heldRepoStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.Repository, Kind: initflow.LeftCommand, Text: "fugaro update"}
}

func (h heldRepoStage) Holds() []string { return h.held }

// TestAHeldRepositoryKeepsItsPolicyEntry is O4's red step at the policy stage
// (D3644 as amended): the config states a map that moves every repository, and
// the held one keeps the entry the node already carries while the publish
// reaches the other. Before this, the publish built the node from the config's
// map alone, so the held repository's entry was rewritten (or dropped) by the
// very run that was told to leave it alone.
func TestAHeldRepositoryKeepsItsPolicyEntry(t *testing.T) {
	f := newProjectFixture(t, "")
	node := currentPolicyNode()
	node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{
		"github/acme/app":      "entry-a",
		"bitbucket/acme/other": "entry-b",
	})
	f.db.Set(projectpolicy.PathShared(), node)
	setConfig(t, f, func(s string) string {
		return s + "repo_images:\n  github/acme/app: universal\n  bitbucket/acme/other: universal\n"
	})
	h := newMigrationRig(t, f, &initOptions{})
	h.s.Held([]string{"acme/app"})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the policy stage refused a run that holds a repository: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if got := p.RepoImages["github/acme/app"]; got != "entry-a" {
		t.Errorf("the held repository's entry is %q, want the entry the node carried (entry-a): the config's universal was published over it: %+v", got, p.RepoImages)
	}
	if got := p.RepoImages["bitbucket/acme/other"]; got != "universal" {
		t.Errorf("the repository this run does not hold maps to %q, want the config's universal: the publish did not reach it: %+v", got, p.RepoImages)
	}
	// The stage says so in the held repository's own line (O4).
	lines := h.s.RepoLines()
	if len(lines) != 1 || lines[0].Repo != "acme/app" || lines[0].State != initflow.RepoNeedsYou ||
		lines[0].Detail != "this release's policy has not reached it" {
		t.Errorf("the stage's held line is %+v, want one needs-you line for acme/app saying this release's policy has not reached it", lines)
	}
}

// TestAPolicyStageReportsNoHeldLineBeforeItWrites is the guard's other half
// (D3644 as amended): the stage's plan holds a node write from its own check on
// (writesNode), so a held line reported then would make the loop replace the
// stage's own detail — the version this run would write, or the service that
// holds it — with the repositories' summary on the preview the person reads
// before confirming anything. The line is about the node this run put, so it
// waits for the write, the way the image-map retirement's own line waits on its
// wroteIt.
func TestAPolicyStageReportsNoHeldLineBeforeItWrites(t *testing.T) {
	f := newProjectFixture(t, "")
	node := currentPolicyNode()
	node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{
		"github/acme/app":      "entry-a",
		"bitbucket/acme/other": "entry-b",
	})
	f.db.Set(projectpolicy.PathShared(), node)
	setConfig(t, f, func(s string) string {
		return s + "repo_images:\n  github/acme/app: universal\n  bitbucket/acme/other: universal\n"
	})
	h := newMigrationRig(t, f, &initOptions{})
	h.s.Held([]string{"acme/app"})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatalf("the policy stage failed its check: %v", err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the stage's check is %+v, want the publish as a step still to run", st)
	}
	if lines := h.s.RepoLines(); len(lines) != 0 {
		t.Errorf("the stage reports %+v before it wrote, want none: the loop would replace its own %q detail with the repositories' summary", lines, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the policy stage refused a run that holds a repository: %v\n%s", err, out)
	}
	if lines := h.s.RepoLines(); len(lines) != 1 || lines[0].Repo != "acme/app" || lines[0].State != initflow.RepoNeedsYou {
		t.Errorf("the stage reports %+v after it wrote, want the held repository's line", lines)
	}
}

// TestAHeldRepositoryKeepsItsLegacyMapEntry is O4 at the upgrade a run does
// while the node still serves the legacy member (U1b): the node maps the held
// repository there and nowhere else, so the entry the migration carries into
// repo_images has to be the node's own. Before this, the held key was dropped
// from the published map — and repo_images wins over image_map as a whole (R2),
// so the held repository was left with no effective entry at all, this release's
// credentials service, redeployed by the same update, among its readers.
func TestAHeldRepositoryKeepsItsLegacyMapEntry(t *testing.T) {
	f := newProjectFixture(t, "image_map:\n  acme/app: universal\n  acme/other: universal\n")
	node := currentPolicyNode()
	node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"acme/app": "entry-a", "acme/other": "entry-b"})
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})
	h.s.Held([]string{"acme/app"})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the policy stage refused a run that holds a repository the node maps with the legacy member: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	effective, fromRepoImages := p.EffectiveRepoImages()
	if !fromRepoImages {
		t.Fatalf("the migration left the node on the legacy member: %+v", p.ImageMap)
	}
	if got := effective["github/acme/app"]; got != "entry-a" {
		t.Errorf("the held repository's effective entry is %q, want the entry the node carries (entry-a): the migration dropped it from repo_images, which wins over the legacy member as a whole: %+v", got, effective)
	}
	if got := effective["bitbucket/acme/other"]; got != "universal" {
		t.Errorf("the repository this run does not hold maps to %q, want the config's universal: the migration did not reach it: %+v", got, effective)
	}
	// The legacy member is published beside repo_images while this file states it
	// (R14, D3376 as amended), so the release behind reads the held repository's
	// entry there too: the very migration that carries repo_images must not
	// rewrite it to the config's value.
	if got := p.ImageMap["acme/app"]; got != "entry-a" {
		t.Errorf("the node's legacy image_map maps the held repository to %q, want the entry the node carried (entry-a): the migration rewrote the map the release behind reads: %+v", got, p.ImageMap)
	}
	if got := p.ImageMap["acme/other"]; got != "universal" {
		t.Errorf("the node's legacy image_map maps the repository this run does not hold to %q, want the config's universal: %+v", got, p.ImageMap)
	}
}

// TestAHeldRepositoryKeepsItsImageMap is O4's red step at the image-map
// retirement (D3644 as amended): the removal takes the legacy member off the
// node for every repository it does not hold, and leaves the held one's key
// exactly as it was. Before this, the member left whole, so the held
// repository's image went with it.
func TestAHeldRepositoryKeepsItsImageMap(t *testing.T) {
	rg := newMapRetireRig(t)
	e := rg.engine(t, &initOptions{door: updateDoor.name, yes: true})
	rg.node(t, map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []any{"github/acme/app", "bitbucket/acme/other"},
		"image_map":   map[string]any{"acme/app": "entry-a", "acme/other": "entry-b"},
		"repo_images": projectpolicy.RepoImages{"github/acme/app": "entry-a", "bitbucket/acme/other": "entry-b"},
	})

	res, out, err := runRetireStageHolding(t, e, []string{"acme/app"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	st := res.Stages[1]
	if st.State != initflow.Changed {
		t.Fatalf("stage = %+v, want the removal as the stage's own outcome:\n%s", st, out)
	}
	if len(st.Repos) != 1 || st.Repos[0].Repo != "acme/app" || st.Repos[0].State != initflow.RepoNeedsYou {
		t.Errorf("the stage's held line is %+v, want one needs-you line for acme/app", st.Repos)
	}
	raw, found := rg.nodeRaw(t, e)
	if !found {
		t.Fatal("the policy node is gone")
	}
	node, ok, err := projectpolicy.Decode(raw)
	if err != nil || !ok {
		t.Fatalf("the node does not decode after the write (found=%v): %v", ok, err)
	}
	want := projectpolicy.ImageMap{"acme/app": "entry-a"}
	if !maps.Equal(node.ImageMap, want) {
		t.Errorf("the node's image_map is %v, want the held repository's entry alone (%v): the removal took the other's off and left the held one", node.ImageMap, want)
	}
	if got := node.RepoImages["github/acme/app"]; got != "entry-a" {
		t.Errorf("the node's repo_images maps the held repository to %q, want entry-a: %+v", got, node.RepoImages)
	}
}

// TestTheRetirementLineNamesTheHeldKeysThatStay is the line's half of the
// partial case (D3644 as amended): the node carries a key this run takes off
// beside one a held repository owns, so the removal writes — it reaches the
// other repository — and the node keeps the held one's entry. The stage's own
// line may not be the sentence it uses for a node serving from repo_images
// alone, which is a state this run does not leave.
func TestTheRetirementLineNamesTheHeldKeysThatStay(t *testing.T) {
	rg := newMapRetireRig(t)
	e := rg.engine(t, &initOptions{door: updateDoor.name, yes: true})
	rg.node(t, map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []any{"github/acme/app", "bitbucket/acme/other"},
		"image_map":   map[string]any{"acme/app": "entry-a", "acme/other": "entry-b"},
		"repo_images": projectpolicy.RepoImages{"github/acme/app": "entry-a", "bitbucket/acme/other": "entry-b"},
	})
	s := newImageMapRetireStage(e)
	s.Held([]string{"acme/app"})

	st, err := s.Check(t.Context())
	if err != nil {
		t.Fatalf("the retirement failed its check: %v", err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the stage's check is %+v, want the removal as a step still to run", st)
	}
	if st.Detail == imageMapRetireDone {
		t.Errorf("the stage's line is %q — the state it is there to reach — though the node keeps the held repository's key beside repo_images", st.Detail)
	}
	if st.Detail != imageMapRetireHeldPart {
		t.Errorf("the stage's line is %q, want %q: the removal reaches the other key and leaves the held one's entry", st.Detail, imageMapRetireHeldPart)
	}
}

// runRetireStageHolding drives the fabricated holder and the retirement stage
// through the loop, so the held set reaches the stage the way `fugaro update`
// hands it.
func runRetireStageHolding(t *testing.T, e *initEngine, held []string) (*initflow.Result, string, error) {
	t.Helper()
	out := atTerminal(t, e, "")
	res, err := initflow.Run(t.Context(), []initflow.Stage{heldRepoStage{held: held}, newImageMapRetireStage(e)}, e.options())
	return res, out.String(), err
}

package cli

//fugaro:labels project

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// project_cmd_test.go holds the tests of the two things this release adds to
// `fugaro project policy publish` itself: the one removal a coding agent's
// session may not make (--delete, an irreplaceable delete, D3425) and the flags
// that are this door's own — --delete and --seed-repos — which the shared build
// the door now takes (policyNodeForPublish) must not swallow. Everything else
// about the command is project_policy_test.go's.
//
// It also holds the image catalog's node half (PIC2): the key the operator's
// catalog travels in, the member the publisher omits when there is no catalog,
// the refusal an older CLI makes of a node that carries the key, and the gate
// that is this catalog's and not the price catalog's.

// TestAgentPolicyDeleteRefused is D3425's keep on this door: --delete removes
// the node every run of the project is admitted by, which is an irreplaceable
// delete, so it stays a person's. The publish itself is a coding agent's now
// (TestAgentMayEnrol); the removal is not, and it is refused before anything is
// written.
func TestAgentPolicyDeleteRefused(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	t.Setenv("CLAUDECODE", "1")
	before := nodeOf(t, f.db)

	out, errOut, err := executeStdin(t, "", "project", "policy", "publish", "--delete")
	if err == nil {
		t.Fatalf("a coding agent's session deleted the policy:\n%s%s", out, errOut)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	for _, want := range []string{"nothing was removed", "coding agent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the database changed in a coding agent's session:\nbefore %s\nafter  %s", before, after)
	}
	if gen := recordedGeneration(t, f); gen != "" {
		t.Errorf("a coding agent's session recorded policy_generation = %q", gen)
	}
}

// TestProjectPolicyPublishKeepsDeleteAndSeedRepos: the two flags the door owns
// and the stage does not have. The node's allow-list is the node's own and a
// publish keeps it (P4), so the seed is only ever written when the operator asks
// for it by name — and a publish that went through the shared build and dropped
// the flag would look exactly like one that had never been asked.
func TestProjectPolicyPublishKeepsDeleteAndSeedRepos(t *testing.T) {
	t.Run("--seed-repos", func(t *testing.T) {
		f := newProjectFixture(t, "")
		node := staleBudgetNode()
		node["allow_repos"] = []string{"github/acme/hand-added"}
		f.db.Set(projectpolicy.PathShared(), node)

		if _, _, err := execute(t, "project", "policy", "publish", "--seed-repos"); err != nil {
			t.Fatal(err)
		}
		got := publishedPolicy(t, f).AllowRepos
		want := []string{"bitbucket/acme/other", "github/acme/app"}
		if len(got) != len(want) {
			t.Fatalf("allow_repos = %v, want the operator's repositories %v", got, want)
		}
		for i, r := range want {
			if got[i] != r {
				t.Fatalf("allow_repos = %v, want %v", got, want)
			}
		}
	})

	t.Run("--delete", func(t *testing.T) {
		f := newProjectFixture(t, "")
		f.db.Set(projectpolicy.PathShared(), staleBudgetNode())

		// The deletion names what it takes away and asks for the project's name
		// before it does: with --yes gone from the door, the typed name at a
		// real terminal is the only thing that confirms it (T11).
		fakeTerminal(t)
		out, _, err := executeStdin(t, "aurora\n", "project", "policy", "publish", "--delete")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if v := f.db.Value(projectpolicy.PathShared()); v != nil {
			t.Errorf("--delete left the node: %v", v)
		}
	})
}

// catalogConfigYAML is the operator's image catalog, written in the local
// configuration the way the spec's example writes it: one universal entry
// marked default and one narrow entry, so a test can tell the entries apart by
// name and see the marker survive the trip to the node.
const catalogConfigYAML = `image_catalog:
  entries:
    - name: universal
      tags: [node]
      default: true
      source: { kind: image, image: ghcr.io/acme/agent:1.2 }
    - name: rust
      tags: [cargo]
      source: { kind: dockerfile, repo: acme/other, path: docker/agent.Dockerfile }
`

// TestPolicyNodeOmitsAnEmptyCatalog is D1156's byte-for-byte promise, and this
// task's red step: a project that names no catalog — and one whose config
// writes an empty one, which is the same project — publishes no image_catalog
// member at all, so the node of such a project is what it was before the key
// existed and no teammate of it meets the key's skew. The key's cost is the
// whole reason: an older CLI refuses a node that carries it
// (refuseUnknownPolicyKeys, TestOlderCLIRefusesANodeCarryingImageCatalog).
func TestPolicyNodeOmitsAnEmptyCatalog(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if raw := nodeJSON(t, f, projectpolicy.PathShared()); strings.Contains(raw, "image_catalog") {
		t.Errorf("a project that names no catalog published a member:\n%s", raw)
	}
	// A written empty catalog is that same project: it is how a published
	// catalog is taken away on purpose, and it must not leave the member
	// behind — an empty block is still a key an older CLI refuses.
	g := newProjectFixture(t, "image_catalog: { entries: [] }\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if raw := nodeJSON(t, g, projectpolicy.PathShared()); strings.Contains(raw, "image_catalog") {
		t.Errorf("a config that writes an empty catalog published a member:\n%s", raw)
	}
	if p := publishedPolicy(t, g); p.ImageCatalog != nil {
		t.Errorf("ImageCatalog = %+v, want none", p.ImageCatalog)
	}
}

// TestPolicyNodeCarriesTheCatalogWhenSet: the operator's catalog reaches the
// node whole — every entry, its tags, its source and the default marker — so
// the run and the build read the definitions the file states and nothing else.
func TestPolicyNodeCarriesTheCatalogWhenSet(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if p.ImageCatalog == nil || len(p.ImageCatalog.Entries) != 2 {
		t.Fatalf("ImageCatalog = %+v, want the config's two entries", p.ImageCatalog)
	}
	var names []string
	for _, e := range p.ImageCatalog.Entries {
		names = append(names, e.Name)
	}
	if want := []string{"universal", "rust"}; !slices.Equal(names, want) {
		t.Errorf("entries = %v, want %v in the order the file writes them", names, want)
	}
	universal := p.ImageCatalog.Entries[0]
	if !universal.Default {
		t.Errorf("the default marker did not reach the node: %+v", universal)
	}
	if want := []string{"node"}; !slices.Equal(universal.Tags, want) {
		t.Errorf("tags = %v, want %v", universal.Tags, want)
	}
	if universal.Source.Image != "ghcr.io/acme/agent:1.2" {
		t.Errorf("source = %+v, want the prebuilt reference the file names", universal.Source)
	}
	rust := p.ImageCatalog.Entries[1]
	if rust.Source.Path != "docker/agent.Dockerfile" || rust.Source.Repo != "acme/other" {
		t.Errorf("source = %+v, want the repo and path the file names", rust.Source)
	}
	if raw := nodeJSON(t, f, projectpolicy.PathShared()); !strings.Contains(raw, `"image_catalog"`) {
		t.Errorf("the node does not carry the catalog:\n%s", raw)
	}
}

// TestOlderCLIRefusesANodeCarryingImageCatalog is the skew D1156 states, as the
// CLI's half of it: a launcher older than the key models every top-level key
// but image_catalog, so a node that carries one is a node it does not know, and
// every CLI reader refuses such a node rather than acting on a half-read policy
// (P8 leaves the tolerance to the runner, which enforces every value it
// understands and logs the rest). The reader that predates the key is
// projectpolicy's own test (TestImageCatalogIsUnknownToAReaderThatPredatesIt,
// which decodes one node twice); what is pinned here is the refusal that reader
// reaches, because a reader that stopped refusing unknown keys would make the
// skew note false while the node still carried a key it does not read.
func TestOlderCLIRefusesANodeCarryingImageCatalog(t *testing.T) {
	older := &projectpolicy.Policy{Version: projectpolicy.Version, UnknownKeys: []string{"image_catalog"}}
	err := refuseUnknownPolicyKeys(older)
	if err == nil {
		t.Fatal("a launcher of an older CLI accepted a node carrying image_catalog")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d: the operator can fix this, so it is not a crash", got, ExitUserError)
	}
	for _, want := range []string{"image_catalog", projectpolicy.PathShared(), "does not know", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The same reader on a node it does know refuses nothing: the refusal is
	// about the key nobody reads and not about the catalog.
	if err := refuseUnknownPolicyKeys(&projectpolicy.Policy{Version: projectpolicy.Version}); err != nil {
		t.Errorf("a node carrying no unknown key was refused: %v", err)
	}
}

// TestOlderCLIRefusesANodeCarryingTheTokensKey is the same skew for R5's key,
// and it is the one acceptance T3 has on the CLI side: a launcher older than
// the key models every top-level key but bitbucket_tokens, so a node a project
// with typed Bitbucket tokens publishes is a node that release does not know,
// and every CLI reader refuses it rather than launching against a policy it
// half-reads — while the runner of that release tolerates the key and keeps
// serving (projectpolicy's TestOldRunnerReaderToleratesTheTokensKey, which
// decodes one node twice). What the refusal costs is one line in the release
// notes and one upgrade, which is why the key is at the top level: an unknown
// member inside the bitbucket_token block would be refused by every reader,
// runner included, and no run in flight would survive it.
func TestOlderCLIRefusesANodeCarryingTheTokensKey(t *testing.T) {
	older := &projectpolicy.Policy{Version: projectpolicy.Version, UnknownKeys: []string{projectpolicy.BitbucketTokensKey}}
	err := refuseUnknownPolicyKeys(older)
	if err == nil {
		t.Fatal("a launcher of an older CLI accepted a node carrying bitbucket_tokens")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d: the operator can fix this, so it is not a crash", got, ExitUserError)
	}
	for _, want := range []string{projectpolicy.BitbucketTokensKey, projectpolicy.PathShared(), "does not know", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The refusal is about the key nobody reads and not about the tokens: a
	// node whose policy carries the key this Fugaro knows refuses nothing.
	if err := refuseUnknownPolicyKeys(&projectpolicy.Policy{Version: projectpolicy.Version, BitbucketTokens: &projectpolicy.BitbucketTokens{}}); err != nil {
		t.Errorf("a node carrying a key this Fugaro reads was refused: %v", err)
	}
}

// TestImageCatalogGateIsNotThePriceCatalogGate is F14: catalogSince and
// catalogShipped are the *price* catalog's — a route's require_zdr and
// price_policy — and the image catalog's gate is spelled apart from them
// (D1156). A release can ship one catalog and not the other, so a reader that
// spelled the two with one name, or that flipped one flag for both, would judge
// an image document by the price catalog's knowledge and the other way round.

// TestUpdatePublishesTheCatalogWithNoSecondCommand: the catalog reaches the
// node through the one command the user runs (the HARD RULE), the policy stage
// of `fugaro update` — the same stage that publishes verifier_accounts — and
// not through a second command beside it. The stage has nothing left to do
// once it has run, which is what "one command is the whole upgrade" means for a
// key that arrives inside it.
func TestUpdatePublishesTheCatalogWithNoSecondCommand(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the update's policy stage says %s %q, want a pending publish", st.State, st.Detail)
	}
	if _, err := h.apply(t, true); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if p.ImageCatalog == nil || len(p.ImageCatalog.Entries) != 2 {
		t.Fatalf("ImageCatalog = %+v, want the config's two entries", p.ImageCatalog)
	}
	h.s.forget()
	st, err = h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the stage has %s %q after the update: publishing a catalog asks for no second command", st.State, st.Detail)
	}
}

// TestUpdatePublishesACatalogOnlyChange: the node already agrees with the config
// in everything except the catalog, so the only reason the stage has anything to
// publish is the catalog itself. The test above passes through a stale budget
// node and would pass without the catalog being compared at all.
func TestUpdatePublishesACatalogOnlyChange(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if p := publishedPolicy(t, f); p.ImageCatalog != nil {
		t.Fatalf("the first publish carries a catalog: %+v", p.ImageCatalog)
	}
	// The operator then adds the catalog to the file and nothing else: the node
	// differs from the config only in that member.
	cfg := readFileString(t, f.path)
	if err := os.WriteFile(f.path, []byte(cfg+"\n"+catalogConfigYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the update's policy stage says %s %q, want a pending publish: a node that differs only in the catalog is not up to date", st.State, st.Detail)
	}
	if _, err := h.apply(t, true); err != nil {
		t.Fatal(err)
	}
	if p := publishedPolicy(t, f); p.ImageCatalog == nil || len(p.ImageCatalog.Entries) != 2 {
		t.Fatalf("ImageCatalog = %+v, want the config's two entries", p.ImageCatalog)
	}
}

// TestImageCatalogIsKeptWhenTheConfigIsSilent is the keep rule's publish half
// (D1140, D1156), and the reason this task is a SEC one: a machine whose file
// says nothing about the catalog — a teammate's, a CI box's, an operator's
// second laptop — must not republish the node without it, which would leave
// every repository that names an entry with nothing to run. Deleting the key is
// therefore not how a catalog is taken away; the test below is the spelling
// that is.
func TestImageCatalogIsKeptWhenTheConfigIsSilent(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	rewriteProjectConfig(t, f, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if p.ImageCatalog == nil || len(p.ImageCatalog.Entries) != 2 {
		t.Fatalf("ImageCatalog = %+v, want the published catalog kept", p.ImageCatalog)
	}
	if p.ImageCatalog.Entries[0].Name != "universal" {
		t.Errorf("entries[0] = %+v, want the entry the node already carried", p.ImageCatalog.Entries[0])
	}
}

// TestImageCatalogIsDroppedOnAnExplicitEmptyCatalog: a written catalog with no
// entry is how a published one is taken away on purpose, and taking it away
// takes the member away too — the node an operator clears is byte for byte the
// node of a project that never named a catalog, so no launcher of an older CLI
// meets the key's skew for a catalog nobody has.
func TestImageCatalogIsDroppedOnAnExplicitEmptyCatalog(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	rewriteProjectConfig(t, f, "image_catalog: { entries: [] }\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if p := publishedPolicy(t, f); p.ImageCatalog != nil {
		t.Errorf("ImageCatalog = %+v, want none after a written empty catalog", p.ImageCatalog)
	}
	if raw := nodeJSON(t, f, projectpolicy.PathShared()); strings.Contains(raw, "image_catalog") {
		t.Errorf("the node still carries the member:\n%s", raw)
	}
}

// TestPolicyShowAndPublishDiffPrintTheImageCatalog is #1657's red step: the
// node carries the catalog, and both the publish diff and `policy show` printed
// nothing of it — the publish run only to carry a catalog printed a diff with no
// catalog line, which read as if the catalog had not been published at all, and
// the text a person audits the node with could not show the definitions a run
// executes in. One line per entry, naming it and the three things that decide
// how it is used: its tags, whether it is the default, and its source.
func TestPolicyShowAndPublishDiffPrintTheImageCatalog(t *testing.T) {
	newProjectFixture(t, catalogConfigYAML)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	// The publish was run only to carry the catalog: no prior node, so every
	// line is an addition.
	want := []string{
		"+ image_catalog universal: tags node, default true, source image ghcr.io/acme/agent:1.2",
		"+ image_catalog rust: tags cargo, default false, source dockerfile acme/other:docker/agent.Dockerfile",
	}
	for _, line := range want {
		if !strings.Contains(out, line) {
			t.Errorf("the publish diff does not print %q:\n%s", line, out)
		}
	}
	show, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range want {
		if !strings.Contains(show, strings.TrimPrefix(line, "+ ")) {
			t.Errorf("`policy show` does not print %q:\n%s", strings.TrimPrefix(line, "+ "), show)
		}
	}
}

// TestPolicyShowAndPublishDiffPrintACatalogChange: the same lines for a second
// publish, where the catalog is what changed — the entry's tags, its default
// marker and its source are each a value a run reads, so the diff has to show
// the one that moved rather than only the entries that appeared (#1657).
func TestPolicyShowAndPublishDiffPrintACatalogChange(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	rewriteProjectConfig(t, f, `image_catalog:
  entries:
    - name: universal
      tags: [node, postgres]
      default: true
      source: { kind: image, image: ghcr.io/acme/agent:1.3 }
    - name: rust
      tags: [cargo]
      source: { kind: dockerfile, repo: acme/other, path: docker/agent.Dockerfile }
`)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "~ image_catalog universal: tags node, default true, source image ghcr.io/acme/agent:1.2 → tags node, postgres, default true, source image ghcr.io/acme/agent:1.3") {
		t.Errorf("the diff does not show the catalog entry that changed:\n%s", out)
	}
}

// TestBuildProjectPolicyPublishesTheLocalBlocksAndNotTheNodesCopy: the
// clone_urls block moved out of the node and into the local config (SD5,
// D842), so what the node holds is not the source any more — the file is. An
// entry the file states is what this publish writes, even where the node
// carried another value for the same repository and a member of its own that
// this binary does not model beside it, and an entry only the node carries is
// still kept, because a config that states no block states nothing to publish
// (`localcfg.Config.CloneURLsEffective`). The two halves are one test because
// they are one rule: a publish that took the block from the node in both cases
// would ignore the operator's own file, and one that took it from the file in
// both would drop the entries of every installation whose config predates the
// key.
func TestBuildProjectPolicyPublishesTheLocalBlocksAndNotTheNodesCopy(t *testing.T) {
	const (
		canonical = "github/acme/app"
		member    = "github%2Facme%2Fapp"
	)
	f := newProjectFixture(t, "clone_urls:\n  github/acme/app: https://github.com/acme/app\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	// The node now carries a different value for the same repository, and one
	// member beside it that this binary reads as no canonical name at all:
	// both belong to the source the file has just replaced.
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["clone_urls"] = map[string]any{
		member:                  "https://github.com/acme/app.git",
		"github%2Facme%2Fother": "https://github.com/acme/other.git",
	}
	f.db.Set(projectpolicy.PathShared(), node)

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	pol := publishedPolicy(t, f)
	if got := pol.CloneURL(canonical); got != "https://github.com/acme/app" {
		t.Errorf("CloneURL(%q) = %q, want the URL this machine's config states, not the node's copy", canonical, got)
	}
	if got := pol.CloneURL("github/acme/other"); got != "" {
		t.Errorf("CloneURL(github/acme/other) = %q, want none: the config states no entry for it and the node's copy is the source the file replaced", got)
	}
	if strings.Contains(out, "clone_urls "+canonical+" kept") {
		t.Errorf("the diff says the entry is kept when it is this config's:\n%s", out)
	}
	if !strings.Contains(out, "clone_urls "+canonical+": https://github.com/acme/app") {
		t.Errorf("the diff does not name the entry this publish wrote:\n%s", out)
	}
	// The entry the file replaced is a removal the operator has to read: the
	// repository whose runs cloned from a URL of their own goes back to the
	// provider's own clone URL, which is a difference in where a run's code
	// comes from.
	if !strings.Contains(out, "clone_urls github/acme/other removed (was https://github.com/acme/other.git)") {
		t.Errorf("the diff does not name the entry it removed:\n%s", out)
	}

	// The other half of the rule: a config that states no block keeps the
	// node's entries, so an installation whose file predates the key — and an
	// owner who declines the import (§6.4) — is left exactly as it was.
	rewriteProjectConfig(t, f, "")
	node["clone_urls"] = map[string]any{member: "https://github.com/acme/app.git"}
	f.db.Set(projectpolicy.PathShared(), node)
	out, _, err = execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	if got := publishedPolicy(t, f).CloneURL(canonical); got != "https://github.com/acme/app.git" {
		t.Errorf("CloneURL(%q) = %q, want the node's own entry: this config states no clone_urls block", canonical, got)
	}
	if !strings.Contains(out, "clone_urls "+canonical+" kept: https://github.com/acme/app.git") {
		t.Errorf("the diff does not say the node's entry is kept:\n%s", out)
	}
}

// followupLocalTrusted is an account ID in the form GitHub issues, and it is a
// placeholder no account holds: a test naming it knows which provider it named,
// because the two formats never overlap (R2).
const followupLocalTrusted = "100000001"

// TestPublishWritesProjectFollowup: the owner's local block is what the node
// carries, both members of it (A2, R1). The node is where the runner reads a
// run's follow-up trust, so a publish that dropped the block would leave every
// run of the project trusting nobody no matter what the file says.
func TestPublishWritesProjectFollowup(t *testing.T) {
	f := newProjectFixture(t, "followup:\n  trusted: [\""+followupLocalTrusted+"\"]\n  allow_public: true\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.Followup == nil {
		t.Fatal("the node carries no followup member the local config states")
	}
	if want := []string{followupLocalTrusted}; !slices.Equal(p.Followup.Trusted, want) {
		t.Errorf("followup.trusted = %v, want %v", p.Followup.Trusted, want)
	}
	if !p.Followup.AllowPublic {
		t.Errorf("followup.allow_public = false, want the file's true")
	}
}

// TestPublishKeepsFollowupWhenTheFileIsSilent is R13's keep half: a machine
// whose config predates the key — a teammate's — publishes nothing about it, so
// the project list the owner wrote survives that teammate's publish instead of
// being erased by it. It is review_floor's rule, and here it decides whose
// comments steer a run.
func TestPublishKeepsFollowupWhenTheFileIsSilent(t *testing.T) {
	f := newProjectFixture(t, "followup:\n  trusted: [\""+followupLocalTrusted+"\"]\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	rewriteProjectConfig(t, f, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish from a silent file was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.Followup == nil || !slices.Equal(p.Followup.Trusted, []string{followupLocalTrusted}) {
		t.Errorf("followup = %+v, want the node's own list: this config says nothing about it", p.Followup)
	}
}

// TestPublishClearsFollowupOnAnEmptyBlock is R13's removal half: the explicit
// empty block is how the owner takes the list away, and it is the only
// spelling that does. A config silent about the key keeps the node's, so
// without this one there would be no way to publish "nobody is trusted" from a
// project that trusts somebody.
func TestPublishClearsFollowupOnAnEmptyBlock(t *testing.T) {
	f := newProjectFixture(t, "followup:\n  trusted: [\""+followupLocalTrusted+"\"]\n  allow_public: true\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	rewriteProjectConfig(t, f, "followup: {}\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish of an empty block was refused: %v\n%s", err, out)
	}
	if p := publishedPolicy(t, f); p.Followup != nil && (len(p.Followup.Trusted) > 0 || p.Followup.AllowPublic) {
		t.Errorf("followup = %+v, want an empty block: the file writes followup: {}", p.Followup)
	}
}

// TestSkewWarningNamesFollowup is D4030's line: an older CLI refuses a node that
// carries the key, so the publish that writes it says so, once, in one line
// short enough to read at a terminal (under 140 characters, the same bound the
// warning is held to).
func TestSkewWarningNamesFollowup(t *testing.T) {
	lines := skewWarning(&projectpolicy.Policy{Followup: &config.Followup{Trusted: []string{followupLocalTrusted}}})
	if len(lines) != 1 {
		t.Fatalf("skewWarning = %v, want the one followup line", lines)
	}
	if !strings.Contains(lines[0], "followup") {
		t.Errorf("the line does not name followup: %q", lines[0])
	}
	if n := len(lines[0]); n >= 140 {
		t.Errorf("the line is %d characters, want under 140 (D4030): %q", n, lines[0])
	}
}

// TestPolicyPublishInAnAgentSessionRefusesAWidenedFollowup is R18: on a project
// the read does not prove is managed, no publish gate runs, so this door's own
// fence is all there is between an agent session that edits the local file and
// a wider trust than the project held. It is R14's rule the session is held to
// — an ID the node lacks, or allow_public turned on — and the node is asserted
// unmoved, which is what makes this a refusal and not a sentence.
func TestPolicyPublishInAnAgentSessionRefusesAWidenedFollowup(t *testing.T) {
	f := newProjectFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's own publish was refused: %v\n%s", err, out)
	}
	rewriteProjectConfig(t, f, "followup:\n  trusted: [\""+followupLocalTrusted+"\"]\n")
	withStorageEndpoint(t, f)
	before := nodeOf(t, f.db)
	t.Setenv("CLAUDECODE", "1")
	out, errOut, err := executeStdin(t, "", "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a coding agent's session published a widened followup:\n%s%s", out, errOut)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	if strings.Contains(err.Error(), "could not be read") {
		t.Errorf("the refusal is a read failure, not the fence: %v", err)
	}
	for _, want := range []string{"followup", "coding agent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if after := nodeOf(t, f.db); after != before {
		t.Errorf("the refused session moved the node:\nbefore %s\nafter  %s", before, after)
	}
}

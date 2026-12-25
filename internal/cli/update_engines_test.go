package cli

//fugaro:labels project,update

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// enginesPublishYAML is the project layer's own statement of the two members
// task T2 publishes: a catalog of two engines — the second extending the first —
// the project's pick from it (a default, a repository entry and an area rule),
// and the routing table that claims every model the catalog names, without which
// the publish would refuse the catalog (D4131). The models are the fixture's own
// provider's (`projectProvidersYAML` carries `deepseek/*`), so the table's own
// checks pass as they do for a project that really publishes one.
const enginesPublishYAML = `
engines:
  small:
    description: cheap
    crafts:
      coder: {model: deepseek/model-a}
      senior-review: {model: deepseek/model-b}
  large:
    extends: small
    crafts:
      coder: {model: deepseek/model-c}
engine:
  default: small
  repos:
    acme/app: large
  areas:
    - {name: payments, match: "payments/**", engine: large}
model_routing:
  - match: deepseek/*
    chain:
      - {kind: provider, provider: openrouter}
`

// enginesUnroutedYAML is the same catalog with a table that claims one model of
// it: `deepseek/model-b`, which `large` runs in every craft it does not spell
// itself, has no entry — the state the publish refuses.
const enginesUnroutedYAML = `
engines:
  small:
    crafts:
      coder: {model: deepseek/model-a}
  large:
    extends: small
    crafts:
      coder: {model: deepseek/model-b}
model_routing:
  - match: deepseek/model-a
    chain:
      - {kind: provider, provider: openrouter}
`

// enginesConvergeProvidersYAML is the provider the update rig's own config does
// not carry: the table above names a source of kind provider, and a source that
// names a provider the project does not declare reaches no credential (RT3), so
// the fixture states one. The project-door fixture carries the same provider
// already (projectProvidersYAML), which is why only the rig appends it.
const enginesConvergeProvidersYAML = `
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["deepseek/*"]
`

// TestPublishEnginesCarriesThem: the catalog and the project's pick from it —
// `defaults.engines` and `defaults.engine`, the two members this task publishes
// — reach the published node with `fugaro update` alone (the HARD RULE), on an
// installation whose node predates the keys. The node is the one place a run
// reads a catalog (D4130), so a publish that dropped it would leave every
// repository of the project running the models it ran before engines existed,
// silently.
func TestPublishEnginesCarriesThem(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, enginesPublishYAML)
	registerInstallation(t, r.initRig)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	p := convergeNode(t, r)
	if len(p.Engines) != 2 {
		t.Fatalf("after fugaro update the node carries %d engines, want the catalog's two: %+v", len(p.Engines), p.Engines)
	}
	if got := p.Engines["small"].Description; got != "cheap" {
		t.Errorf("engines.small.description = %q, want cheap", got)
	}
	if got := p.Engines["small"].Crafts["coder"].Model; got != "deepseek/model-a" {
		t.Errorf("engines.small.crafts.coder.model = %q, want deepseek/model-a", got)
	}
	if got := p.Engines["large"].Extends; got != "small" {
		t.Errorf("engines.large.extends = %q, want small", got)
	}
	if p.Engine == nil {
		t.Fatal("the node carries no engine pick after fugaro update")
	}
	if got := p.Engine.Default; got != "small" {
		t.Errorf("engine.default = %q, want small", got)
	}
	if got := p.Engine.Repos["acme/app"]; got != "large" {
		t.Errorf("engine.repos[acme/app] = %q, want large", got)
	}
	if len(p.Engine.Areas) != 1 || p.Engine.Areas[0].Engine != "large" || p.Engine.Areas[0].Match != "payments/**" {
		t.Errorf("engine.areas = %+v, want the payments rule on large", p.Engine.Areas)
	}
	// The members travel as the node's own keys, which is what a run of the
	// release behind skips rather than refuses (B4, D4133). A repository name
	// reaches the node escaped, because RTDB refuses a key carrying a "/" and
	// rejects the whole write: the spelling is budget.Key's, the same one the
	// paths and the rules use, and this is where the three copies of that
	// escape are pinned equal (config's escRepoKey cannot import either).
	raw := nodeJSONOf(t, r)
	for _, key := range []string{`"engines"`, `"engine"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("the published node does not carry %s:\n%s", key, raw)
		}
	}
	if escaped := budget.Key("acme/app"); !strings.Contains(raw, `"`+escaped+`"`) {
		t.Errorf("the node does not hold acme/app under %s, the key RTDB accepts:\n%s", escaped, raw)
	}
}

// TestPublishWithoutEnginesUnchanged: a project whose config states no engine
// publishes no member for either key, so its node is what it was before the keys
// existed — and a publish from a machine whose file states none keeps the
// engines the node already carries (D2607), which is the state an installation
// is in when its file predates the keys. A publish that read the silence as "the
// project names no engine" would take the catalog away from every run of it with
// no refusal and no line.
func TestPublishWithoutEnginesUnchanged(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if p.Engines != nil || p.Engine != nil {
		t.Errorf("a project that names no engine published %+v %+v, want no member at all", p.Engines, p.Engine)
	}
	raw := nodeJSON(t, f, projectpolicy.PathShared())
	for _, key := range []string{`"engines"`, `"engine"`} {
		if strings.Contains(raw, key) {
			t.Errorf("a project that names no engine published %s:\n%s", key, raw)
		}
	}

	g := newProjectFixture(t, enginesPublishYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if p := publishedPolicy(t, g); len(p.Engines) != 2 {
		t.Fatalf("the fixture's first publish carries %d engines, want the catalog's two: %+v", len(p.Engines), p.Engines)
	}
	rewriteProjectConfig(t, g, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	q := publishedPolicy(t, g)
	if len(q.Engines) != 2 || q.Engine == nil || q.Engine.Default != "small" {
		t.Errorf("a publish from a config that states no catalog dropped the node's engines: %+v %+v", q.Engines, q.Engine)
	}
}

// TestPublishEnginesRefusesAnUnroutedModel: a model an engine names that no
// entry of the table matches is refused at publish, in one line naming the
// engine, the craft and `fugaro routing` (D4131) — and nothing is written, so
// the node the project already had stands. The refusal is the publisher's own
// and not the run's: a catalog that reached a run would stop that run at its
// first call with the resolver's sentence and no way to act on it.
func TestPublishEnginesRefusesAnUnroutedModel(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	rewriteProjectConfig(t, f, enginesUnroutedYAML)

	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatal("a publish whose engines name a model no routing entry matches succeeded, want the refusal")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("the refusal exits %d, want the user error a publish's refusal is: %v", ExitCode(err), err)
	}
	for _, want := range []string{"engines.large.crafts.coder.model", "deepseek/model-b", "fugaro routing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if p := publishedPolicy(t, f); p.Engines != nil || p.Engine != nil {
		t.Errorf("the refused publish wrote engines onto the node: %+v %+v", p.Engines, p.Engine)
	}
}

// TestUpdatePublishingEnginesLeavesARunInFlight: the publish above, run by
// `fugaro update` while a run of the project's repository is in flight. The
// requirement of 2026-11-09 is what the two halves assert — the update names the
// run once and asks it nothing, and every write the run makes afterwards still
// lands — and the engines are the member this release adds to the node the run
// read at bootstrap, so a publish that reached a run's own documents would be
// the failure the requirement is about.
func TestUpdatePublishingEnginesLeavesARunInFlight(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, enginesPublishYAML)
	registerInstallation(t, r.initRig)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if p := convergeNode(t, r); len(p.Engines) != 2 {
		t.Errorf("the update published no catalog while the run was in flight: %+v", p.Engines)
	}
	line := inFlightLine(t, out)
	if !strings.Contains(line, "1 run in flight") || !strings.Contains(line, "waits for none") {
		t.Errorf("the update's line does not name the run in flight: %q", line)
	}

	// What the run holds is what it held before the update: its record is the one
	// it bootstrapped with, and the lease, the ledger, the counters and the
	// record it writes afterwards all still land.
	ctx := context.Background()
	rec, err := run.store.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("the run's record could not be read after the update: %v", err)
	}
	if rec.Status != runstore.StatusRunning || rec.Stage != "implement" {
		t.Errorf("the run's record reads status %q stage %q after the update, want the running/implement it bootstrapped with: the publish rewrote a record a run holds", rec.Status, rec.Stage)
	}
	run.laterWrites(t, r)
}

// nodeJSONOf is nodeJSON's reading for a rig the caller built: the published
// node's own bytes, marshalled from the database the update wrote rather than
// from this binary's decoded view of them, which is what a reader of the release
// behind meets.
func nodeJSONOf(t *testing.T, r *convergeRig) string {
	t.Helper()
	v := r.db.Value(projectpolicy.PathShared())
	if v == nil {
		t.Fatalf("no node at %s", projectpolicy.PathShared())
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestUpdateHeldEffortOnlyEngineIsNoDrift: an engine that states only efforts is
// nothing the policy stage may publish under the hold, so it is not drift there,
// and the effort stage of the same update puts it on the node (#6790).
func TestUpdateHeldEffortOnlyEngineIsNoDrift(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	r.appendConfig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {effort: high}\n")
	registerInstallation(t, r.initRig)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Engines["deep"].Crafts["coder"].Effort; got != "high" {
		t.Fatalf("engines.deep.crafts.coder.effort = %q after one update, want high:\n%s", got, nodeJSONOf(t, r))
	}

	lc := r.localConfig(t)
	node := convergeNode(t, r)
	if cat, _ := publishedEngines(lc, node); !sameEncoding(cat, node.Engines) {
		t.Errorf("under the hold a second update would publish the engines again: %+v", cat)
	}
	lc.SetEffortHold("")
	if _, engines := effortsOnto(node, publishedCrafts(lc, node), publishedEnginesCatalog(lc, node)); !sameEncoding(engines, node.Engines) {
		t.Errorf("a second update's effort stage would write the engines again: %+v", engines)
	}
}

// TestUpdateHeldEffortOnlyEngineKeepsTheNodesModel: the file states only an
// effort for an engine another machine published with a model, so the hold must
// leave the node's entry alone rather than replace it with what is left of the
// file's, and the effort stage patches the effort beside the model.
func TestUpdateHeldEffortOnlyEngineKeepsTheNodesModel(t *testing.T) {
	r := newConvergeRig(t, v3Node(map[string]any{
		"engines": map[string]any{"deep": map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}},
	}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {effort: high}\nmodel_routing:\n  - match: deepseek/*\n    chain:\n      - {kind: provider, provider: openrouter}\n")
	registerInstallation(t, r.initRig)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Engines["deep"].Crafts["coder"]; got.Model != "deepseek/model-a" || got.Effort != "high" {
		t.Errorf("engines.deep.crafts.coder = %+v after one update, want the node's model and the file's effort:\n%s", got, nodeJSONOf(t, r))
	}
}

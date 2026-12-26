package cli

//fugaro:labels project,update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// enginesNoneYAML is a catalog and a pick with all three members, on the
// models enginesMoveRouting routes.
const enginesNoneYAML = `
engines:
  small:
    crafts:
      coder: {model: deepseek/model-a}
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
`

// clearedPickRig is an installation whose node carries enginesNoneYAML's pick,
// after `engines use` ran with clear.
func clearedPickRig(t *testing.T, clear ...string) (*enginesMoveRig, *projectpolicy.Policy) {
	t.Helper()
	r := newEnginesMoveRig(t, enginesNoneYAML)
	r.update(t)
	if p := convergeNode(t, r.conv).Engine; p == nil || p.Default != "small" || p.Repos["acme/app"] != "large" || len(p.Areas) != 1 {
		t.Fatalf("the node's pick before the clear = %+v", p)
	}
	if out, _, err := execute(t, append([]string{"engines", "use", "--none"}, clear...)...); err != nil {
		t.Fatalf("engines use --none %v: %v\n%s", clear, err, out)
	}
	r.update(t)
	if raw := nodeJSONOf(t, r.conv); strings.Contains(raw, `"`+config.EngineNone+`"`) {
		t.Errorf("the node holds the word none:\n%s", raw)
	}
	p := convergeNode(t, r.conv)
	if drift := policyConfigDrift(r.local(t), p, nil); len(drift) != 0 {
		t.Errorf("drift after the clear was published: %+v", drift)
	}
	before := nodeJSONOf(t, r.conv)
	r.update(t)
	if now := nodeJSONOf(t, r.conv); now != before {
		t.Errorf("a second update wrote the node:\n%s\nwas:\n%s", now, before)
	}
	return r, p
}

// TestUpdateClearsTheDefault: `engine.default: none` reaches the node as no
// default, and the other two members stand (D5177, D5179).
func TestUpdateClearsTheDefault(t *testing.T) {
	_, p := clearedPickRig(t)
	if p.Engine == nil || p.Engine.Default != "" {
		t.Fatalf("the node's pick after the clear = %+v, want no default", p.Engine)
	}
	if p.Engine.Repos["acme/app"] != "large" || len(p.Engine.Areas) != 1 {
		t.Errorf("clearing the default took another member: %+v", p.Engine)
	}
	list, _, err := execute(t, "engines", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(list, "default: none") {
		t.Errorf("engines list does not print default: none:\n%s", list)
	}
}

// TestUpdateClearsARepoPick: `engine.repos.REPO: none` reaches the node as no
// entry for that repository.
func TestUpdateClearsARepoPick(t *testing.T) {
	_, p := clearedPickRig(t, "--repo", "acme/app")
	if p.Engine == nil || len(p.Engine.Repos) != 0 {
		t.Fatalf("the node's pick after the clear = %+v, want no repos entry", p.Engine)
	}
	if p.Engine.Default != "small" || len(p.Engine.Areas) != 1 {
		t.Errorf("clearing a repository's pick took another member: %+v", p.Engine)
	}
}

// TestUpdateClearsTheLastArea: the `areas: []` the last removal leaves survives
// the load as a stated empty list (U6) and reaches the node as no areas.
func TestUpdateClearsTheLastArea(t *testing.T) {
	r, p := clearedPickRig(t, "--area", "payments/**", "--name", "payments")
	if a := r.local(t).Engine.Areas; a == nil || len(a) != 0 {
		t.Fatalf("the loaded config's areas = %#v, want a stated empty list", a)
	}
	if p.Engine == nil || len(p.Engine.Areas) != 0 {
		t.Fatalf("the node's pick after the clear = %+v, want no areas", p.Engine)
	}
	if p.Engine.Default != "small" || p.Engine.Repos["acme/app"] != "large" {
		t.Errorf("clearing the last area took another member: %+v", p.Engine)
	}
}

// TestPolicyPublishClearsTheDefault: the project door's publish clears it too,
// and a second publish leaves the node as it is.
func TestPolicyPublishClearsTheDefault(t *testing.T) {
	f := newProjectFixture(t, enginesPublishYAML)
	publish := func() {
		t.Helper()
		if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	publish()
	rewriteProjectConfig(t, f, strings.Replace(enginesPublishYAML, "default: small", "default: none", 1))
	publish()

	raw := nodeJSON(t, f, projectpolicy.PathShared())
	if strings.Contains(raw, `"`+config.EngineNone+`"`) {
		t.Errorf("the node holds the word none:\n%s", raw)
	}
	p := publishedPolicy(t, f)
	if p.Engine == nil || p.Engine.Default != "" || p.Engine.Repos["acme/app"] != "large" {
		t.Fatalf("the node's pick after the clear = %+v, want no default and the repository's entry", p.Engine)
	}
	publish()
	if again := nodeJSON(t, f, projectpolicy.PathShared()); again != raw {
		t.Errorf("a second publish wrote the node:\n%s\nwas:\n%s", again, raw)
	}
}

// TestPublishEnginesClearedPick: the merge's own edges. A pick cleared to
// nothing is no member at all, which is what the node reads back; and where the
// catalog holds an engine named none, the word names it (D5179).
func TestPublishEnginesClearedPick(t *testing.T) {
	node := &projectpolicy.Policy{Engine: &config.LayerEngine{
		Default: "small",
		Repos:   config.EngineRepos{"acme/app": "small"},
		Areas:   []config.EngineArea{{Name: "docs", Match: "docs/**", Engine: "small"}},
	}}
	lc := &localcfg.Config{Engine: config.LayerEngine{
		Default: config.EngineNone,
		Repos:   config.EngineRepos{"acme/app": config.EngineNone, "acme/gone": config.EngineNone},
		Areas:   []config.EngineArea{},
	}}
	if _, pick := publishedEngines(lc, node); pick != nil {
		t.Errorf("a pick cleared whole is published as %+v, want no member", pick)
	}
	if _, pick := publishedEngines(lc, nil); pick != nil {
		t.Errorf("a clear over a node with no pick is published as %+v, want no member", pick)
	}

	lc.Engines = config.Engines{config.EngineNone: {Description: "an engine of that name"}}
	_, pick := publishedEngines(lc, node)
	if pick == nil || pick.Default != config.EngineNone || pick.Repos["acme/app"] != config.EngineNone {
		t.Errorf("with an engine named none in the catalog the pick is %+v, want that engine", pick)
	}
}

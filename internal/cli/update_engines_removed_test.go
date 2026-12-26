package cli

//fugaro:labels project,update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// enginesRemovedYAML is a catalog of two engines nothing but the default
// points into, on the models enginesMoveRouting routes.
const enginesRemovedYAML = `
engines:
  keep:
    crafts:
      coder: {model: deepseek/model-a}
  gone:
    crafts:
      coder: {model: deepseek/model-c}
engine:
  default: keep
`

const enginesRemovedRouting = `
model_routing:
  - match: deepseek/*
    chain:
      - {kind: provider, provider: openrouter}
`

const goneDroppedLine = "engine gone removed from the published policy"

// removedEngineRig is an installation whose node holds enginesRemovedYAML.
func removedEngineRig(t *testing.T) *enginesMoveRig {
	t.Helper()
	r := newEnginesMoveRig(t, enginesRemovedYAML)
	// Twice: the rig's second update still writes a default profile.
	r.update(t)
	r.update(t)
	if _, held := convergeNode(t, r.conv).Engines["gone"]; !held {
		t.Fatalf("the node holds no engine gone before the removal:\n%s", nodeJSONOf(t, r.conv))
	}
	return r
}

func (r *enginesMoveRig) enginesRm(t *testing.T, name string) {
	t.Helper()
	if out, _, err := execute(t, "engines", "rm", name); err != nil {
		t.Fatalf("engines rm %s: %v\n%s", name, err, out)
	}
}

// teammateNode is a teammate's edit of the node that this machine has since
// read: its file records the node's new generation.
func (r *enginesMoveRig) teammateNode(t *testing.T, edit func(node map[string]any)) {
	t.Helper()
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	edit(node)
	r.conv.db.Set(projectpolicy.PathShared(), node)
	lc := r.local(t)
	_, db, err := budgetDBFor(context.Background(), lc)
	if err != nil {
		t.Fatal(err)
	}
	etag, _, _, err := readPolicyNode(context.Background(), db, lc)
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, []byte(strings.Replace(string(readJoined(t, r.cfg)), lc.PolicyGeneration, etag, 1))); err != nil {
		t.Fatal(err)
	}
}

func (r *enginesMoveRig) nodeEngines(t *testing.T) string {
	t.Helper()
	p := convergeNode(t, r.conv)
	return jsonText(p.Engines) + jsonText(p.Engine)
}

// TestUpdateDropsARemovedEngine: `engines rm` recorded the name, and the next
// update takes the engine off the node with one line (D5155). The node then
// carries what the file states, so a second update writes nothing.
func TestUpdateDropsARemovedEngine(t *testing.T) {
	r := removedEngineRig(t)
	r.enginesRm(t, "gone")

	all := r.update(t)

	p := convergeNode(t, r.conv)
	if _, held := p.Engines["gone"]; held {
		t.Fatalf("the engine is still on the node after the update:\n%s", all)
	}
	if _, held := p.Engines["keep"]; !held || p.Engine == nil || p.Engine.Default != "keep" {
		t.Errorf("the removal took more than its engine: %s %s", jsonText(p.Engines), jsonText(p.Engine))
	}
	wantLines(t, all, goneDroppedLine)
	if drift := policyConfigDrift(r.local(t), p, nil); len(drift) != 0 {
		t.Errorf("drift after the removal was published: %+v", drift)
	}
	before := nodeJSONOf(t, r.conv)
	again := r.update(t)
	if now := nodeJSONOf(t, r.conv); now != before {
		t.Errorf("a second update wrote the node:\n%s\nwas:\n%s", now, before)
	}
	if strings.Contains(again, "engine gone") {
		t.Errorf("a second update still names the engine:\n%s", again)
	}
}

// TestUpdateKeepsARemovedEngineStillNamed: the node names the engine from a
// place this machine's file does not state, so the engine stays and the update
// names the pointer, refusing nothing (D5163).
func TestUpdateKeepsARemovedEngineStillNamed(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(node map[string]any)
		want string
	}{
		"a teammate's pick": {func(node map[string]any) {
			node["engine"].(map[string]any)["repos"] = map[string]any{"acme/other": "gone"}
		}, "engine gone stays published, still used by repo acme/other"},
		"another engine's extends": {func(node map[string]any) {
			node["engines"].(map[string]any)["child"] = map[string]any{"extends": "gone"}
		}, "engine gone stays published, still used by engine child"},
	} {
		t.Run(name, func(t *testing.T) {
			r := removedEngineRig(t)
			r.teammateNode(t, tc.edit)
			r.enginesRm(t, "gone")
			before := r.nodeEngines(t)

			all := r.update(t)

			if now := r.nodeEngines(t); now != before {
				t.Fatalf("the update changed the node's engines:\n%s\nwas:\n%s\n%s", now, before, all)
			}
			wantLines(t, all, tc.want)
			if strings.Contains(all, goneDroppedLine) {
				t.Errorf("the update says it dropped an engine it kept:\n%s", all)
			}
		})
	}
}

// TestUpdateDropsARemovedEngineBehindTheNode: the node moved past this
// machine's recorded generation, so the engines are patched onto it, and the
// patch drops the engine too without calling it replaced.
func TestUpdateDropsARemovedEngineBehindTheNode(t *testing.T) {
	r := newEnginesMoveRig(t, enginesRemovedYAML)
	r.staleMachine(t, func(node map[string]any) {
		node["engines"].(map[string]any)["theirs"] = tieEngine(4)
	})
	r.enginesRm(t, "gone")

	all := r.update(t)

	p := convergeNode(t, r.conv)
	if _, held := p.Engines["gone"]; held {
		t.Fatalf("the engine is still on the node behind a stale generation:\n%s", all)
	}
	for _, name := range []string{"keep", "theirs"} {
		if _, held := p.Engines[name]; !held {
			t.Errorf("the patch took %s off the node: %s", name, jsonText(p.Engines))
		}
	}
	wantLines(t, all, goneDroppedLine)
	if strings.Contains(all, "replaced on the node") || strings.Contains(all, "nothing is removed") {
		t.Errorf("the patch calls a dropped engine replaced, or says nothing is removed:\n%s", all)
	}
	before := r.nodeEngines(t)
	r.update(t)
	if now := r.nodeEngines(t); now != before {
		t.Errorf("a second update wrote the node's engines:\n%s\nwas:\n%s", now, before)
	}
}

// teammateRemoved is a teammate's `engines rm n` of an engine only the node
// holds: the bucket's project file lists it and states the engines this
// machine's file states, and the node still holds it.
func (r *enginesMoveRig) teammateRemoved(t *testing.T) {
	t.Helper()
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	node["engines"].(map[string]any)["n"] = tieEngine(5)
	r.conv.db.Set(projectpolicy.PathShared(), node)
	r.publishProjectWith(t, func(lc *localcfg.Config) { lc.EnginesRemoved = map[string]bool{"n": true} }, "")
}

// TestUpdateTakesATeammatesRemoval: the removal arrives with the project
// file's merge, and the update that takes the merge drops the engine: the
// plan is not made from the list this machine loaded (F28).
func TestUpdateTakesATeammatesRemoval(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.teammateRemoved(t)

	all := r.update(t)

	if !r.local(t).EnginesRemoved["n"] {
		t.Fatalf("this machine's file did not take the teammate's removal:\n%s", all)
	}
	p := convergeNode(t, r.conv)
	if _, held := p.Engines["n"]; held {
		t.Fatalf("the engine a teammate removed is still on the node after the update that took the merge:\n%s", all)
	}
	if _, held := p.Engines["b"]; !held {
		t.Errorf("the removal took this machine's engine: %s", jsonText(p.Engines))
	}
	wantLines(t, all, "engine n removed from the published policy")
}

// TestPolicyPublishDropsARemovedEngine: the project door's publish drops the
// engine with the same line, and a second publish leaves the node as it is.
func TestPolicyPublishDropsARemovedEngine(t *testing.T) {
	spare := strings.Replace(enginesPublishYAML, "  large:", "  gone:\n    crafts:\n      coder: {model: deepseek/model-a}\n  large:", 1)
	f := newProjectFixture(t, spare)
	publish := func() string {
		t.Helper()
		out, errOut, err := execute(t, "project", "policy", "publish")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return out + errOut
	}
	publish()
	if _, held := publishedPolicy(t, f).Engines["gone"]; !held {
		t.Fatal("the first publish carried no engine gone")
	}
	rewriteProjectConfig(t, f, enginesPublishYAML+"engines_removed:\n  gone: true\n")

	all := publish()

	p := publishedPolicy(t, f)
	if _, held := p.Engines["gone"]; held {
		t.Fatalf("the engine is still on the node after the publish:\n%s", all)
	}
	if len(p.Engines) != 2 {
		t.Errorf("the publish took more than the removed engine: %s", jsonText(p.Engines))
	}
	wantLines(t, all, goneDroppedLine)
	raw := nodeJSON(t, f, projectpolicy.PathShared())
	if again := publish(); nodeJSON(t, f, projectpolicy.PathShared()) != raw || strings.Contains(again, "engine gone") {
		t.Errorf("a second publish wrote the node or named the engine again:\n%s", again)
	}
}

// TestEffortStageLeavesARemovedEngineOff: the effort stage patches the
// engines after the policy stage dropped one, from the same merge, so its
// write does not bring the engine back (F30).
func TestEffortStageLeavesARemovedEngineOff(t *testing.T) {
	coder := map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}
	r := newConvergeRig(t, v3Node(map[string]any{"engines": map[string]any{"deep": coder, "gone": coder}}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {effort: high}\nengines_removed:\n  gone: true\n"+enginesRemovedRouting)
	registerInstallation(t, r.initRig)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	p := convergeNode(t, r)
	if got := p.Engines["deep"].Crafts["coder"]; got.Model != "deepseek/model-a" || got.Effort != "high" {
		t.Fatalf("the effort stage did not write deep's effort beside its model: %+v\n%s", got, out)
	}
	if _, held := p.Engines["gone"]; held {
		t.Errorf("the removed engine is on the node after the effort stage's write:\n%s", nodeJSONOf(t, r))
	}
	lc := r.localConfig(t)
	lc.SetEffortHold("")
	if _, engines := effortsOnto(p, publishedCrafts(lc, p), publishedEnginesCatalog(lc, p)); !sameEncoding(engines, p.Engines) {
		t.Errorf("a second update's effort stage would write the engines again: %+v", engines)
	}
}

// TestAgentSessionRemovalDeletesNothing: no caller of the merge drops an
// engine in an agent's session, whichever file the session reads (D5174).
func TestAgentSessionRemovalDeletesNothing(t *testing.T) {
	coder := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}
	node := &projectpolicy.Policy{Engines: config.Engines{"keep": coder, "gone": coder}}
	removed := map[string]bool{"gone": true}
	file := &localcfg.Config{EnginesRemoved: removed}
	if cat, _ := publishedEngines(file, node); len(cat) != 1 {
		t.Fatalf("at the owner's terminal the publish keeps the removed engine: %s", jsonText(cat))
	}

	t.Setenv("CLAUDECODE", "1")
	for name, lc := range map[string]*localcfg.Config{
		"a published document that holds the key": file.WithPublished(&localcfg.Config{EnginesRemoved: removed}, nil),
		"a published document that lacks it":      file.WithPublished(&localcfg.Config{}, nil),
		"no published document":                   file,
	} {
		t.Run(name, func(t *testing.T) {
			if cat, _ := publishedEngines(lc, node); jsonText(cat) != jsonText(node.Engines) {
				t.Errorf("the publish would write %s, want the node's engines", jsonText(cat))
			}
			if cat := publishedEnginesCatalog(lc, node); jsonText(cat) != jsonText(node.Engines) {
				t.Errorf("the effort stage would write %s, want the node's engines", jsonText(cat))
			}
			for _, d := range policyConfigDrift(lc, node, nil) {
				if d.Member == "engines" {
					t.Errorf("the session reads the removal as drift: %+v", d)
				}
			}
			if _, _, dropped, kept := engineRemovals(lc, node); dropped != nil || kept != nil {
				t.Errorf("a publish would say it dropped %v and kept %v", dropped, kept)
			}
		})
	}
}

// TestUpdateRemovalNamesTheRunInFlight: an update that drops an engine while
// runs are in flight says so in one line and changes nothing a run holds
// (D5173).
func TestUpdateRemovalNamesTheRunInFlight(t *testing.T) {
	const want = "engines removed: gone; a paused run whose task names one ends config_invalid on resume"
	coder := map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}
	r := newConvergeRig(t, v3Node(map[string]any{"engines": map[string]any{"keep": coder, "gone": coder}}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines_removed:\n  gone: true\n"+enginesRemovedRouting)
	registerInstallation(t, r.initRig)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if p := convergeNode(t, r); len(p.Engines) != 1 {
		t.Fatalf("the update with a run in flight left the node's engines as %s, want keep alone", jsonText(p.Engines))
	}
	line := inFlightLine(t, out)
	if !strings.Contains(line, "\n  "+want) {
		t.Errorf("the note does not name the removal among its steps: %q", line)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, want) && l != "  "+want {
			t.Errorf("the policy stage names a removal the door already named: %q", l)
		}
	}
	rec, err := run.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatalf("the run's record could not be read after the update: %v", err)
	}
	if rec.Status != runstore.StatusRunning || rec.Stage != "implement" {
		t.Errorf("the run's record reads status %q stage %q after the update, want the running/implement it bootstrapped with", rec.Status, rec.Stage)
	}
	run.laterWrites(t, r)
}

// TestUpdateTeammatesRemovalNamesTheRunInFlight: the door could not name a
// removal the project file's merge had not brought yet, so the policy stage
// says the same line when it drops the engine.
func TestUpdateTeammatesRemovalNamesTheRunInFlight(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.teammateRemoved(t)
	startRunInFlight(t, r.conv)

	all := r.update(t)

	if _, held := convergeNode(t, r.conv).Engines["n"]; held {
		t.Fatalf("the engine a teammate removed is still on the node:\n%s", all)
	}
	wantLines(t, all, "engines removed: n; a paused run whose task names one ends config_invalid on resume")
}

// TestPolicyStageTakesTheMergedEnginesRemoved: the merged project file's
// removals come with its engines, and a list that differs is a new plan (F28).
func TestPolicyStageTakesTheMergedEnginesRemoved(t *testing.T) {
	lc, theirs := mergedEnginesPair(t)
	theirs.EnginesRemoved = map[string]bool{"old": true}
	s := &policyMigrateStage{e: &initEngine{lc: lc}, planned: true, m: &policyMigration{}}

	s.takeMergedEngines(projectDocOf(t, theirs))
	if !lc.EnginesRemoved["old"] || s.planned {
		t.Fatalf("the run's config lists %v as removed (plan kept: %v), want the merged file's list and a new plan", lc.EnginesRemoved, s.planned)
	}
	s.planned = true
	s.takeMergedEngines(projectDocOf(t, theirs))
	if !s.planned {
		t.Error("a merge that changed no removal dropped the plan")
	}
	if plan := withMergedEngines(&localcfg.Config{Name: lc.Name, GCPProject: lc.GCPProject, ImageSource: lc.ImageSource}, projectDocOf(t, theirs)); !plan.EnginesRemoved["old"] {
		t.Error("a plan made before the merge is written does not carry its removals")
	}

	// A name listed false is no removal, so it is no change either.
	theirs.EnginesRemoved["kept"] = false
	s.takeMergedEngines(projectDocOf(t, theirs))
	if !s.planned {
		t.Error("a merge that added a false entry dropped the plan")
	}
}

// TestPolicyStageTakesTheMergedEnginesEmptyAreas: the merged file states
// `areas: []` where this machine's states none. That clears the node's areas,
// so it is a change this update takes (#6907).
func TestPolicyStageTakesTheMergedEnginesEmptyAreas(t *testing.T) {
	lc, theirs := mergedEnginesPair(t)
	theirs.Engine.Areas = []config.EngineArea{}
	s := &policyMigrateStage{e: &initEngine{lc: lc}, planned: true, m: &policyMigration{}}

	s.takeMergedEngines(projectDocOf(t, theirs))
	if lc.Engine.Areas == nil || s.planned {
		t.Fatalf("the run's config holds areas %#v (plan kept: %v), want the merged file's stated empty list and a new plan", lc.Engine.Areas, s.planned)
	}
	node := &projectpolicy.Policy{Engines: lc.Engines, Engine: &config.LayerEngine{Default: "deep",
		Areas: []config.EngineArea{{Name: "docs", Match: "docs/**", Engine: "deep"}}}}
	if _, pick := publishedEngines(lc, node); pick == nil || len(pick.Areas) != 0 {
		t.Errorf("the plan would publish the pick %s, want the node's areas cleared", jsonText(pick))
	}
	s.planned = true
	s.takeMergedEngines(projectDocOf(t, theirs))
	if !s.planned {
		t.Error("a merge that changed nothing dropped the plan")
	}
}

// mergedEnginesPair is this machine's config and a teammate's copy of it, both
// holding one engine and a default.
func mergedEnginesPair(t *testing.T) (lc, theirs *localcfg.Config) {
	t.Helper()
	lc = parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n"))
	lc.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}}
	lc.Engine = config.LayerEngine{Default: "deep"}
	copied := *lc
	copied.Engines = maps.Clone(lc.Engines)
	if copied.RegistryHost == "" {
		var err error
		if copied.RegistryHost, err = infra.RegistryHost(&copied); err != nil {
			t.Fatal(err)
		}
	}
	return lc, &copied
}

// TestPublishEnginesRemoved: the merge's own edges for engines_removed. The
// value is read and not the key, a stated engine stays, and an engine the
// published pick or a staying engine's extends names stays with its pointer.
func TestPublishEnginesRemoved(t *testing.T) {
	coder := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}
	child := config.Engine{Extends: "base"}
	node := func() *projectpolicy.Policy {
		return &projectpolicy.Policy{
			Engines: config.Engines{"a": coder, "b": coder, "base": coder, "child": child},
			Engine:  &config.LayerEngine{Default: "a", Repos: config.EngineRepos{"acme/app": "b"}},
		}
	}
	for name, tc := range map[string]struct {
		lc      *localcfg.Config
		dropped []string
		kept    map[string][]string
	}{
		"listed false":            {&localcfg.Config{EnginesRemoved: map[string]bool{"base": false, "child": false}}, nil, nil},
		"stated and listed":       {&localcfg.Config{Engines: config.Engines{"child": child}, EnginesRemoved: map[string]bool{"child": true}}, nil, nil},
		"not on the node":         {&localcfg.Config{EnginesRemoved: map[string]bool{"other": true}}, nil, nil},
		"a child":                 {&localcfg.Config{EnginesRemoved: map[string]bool{"child": true}}, []string{"child"}, nil},
		"a parent and its child":  {&localcfg.Config{EnginesRemoved: map[string]bool{"child": true, "base": true}}, []string{"base", "child"}, nil},
		"a parent still extended": {&localcfg.Config{EnginesRemoved: map[string]bool{"base": true}}, nil, map[string][]string{"base": {"engine child"}}},
		"the node's picks": {&localcfg.Config{EnginesRemoved: map[string]bool{"a": true, "b": true, "child": true}}, []string{"child"},
			map[string][]string{"a": {"the default"}, "b": {"repo acme/app"}}},
		"a pick this file clears": {&localcfg.Config{Engine: config.LayerEngine{Default: config.EngineNone}, EnginesRemoved: map[string]bool{"a": true}}, []string{"a"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			n := node()
			cat, _, dropped, kept := engineRemovals(tc.lc, n)
			if jsonText(dropped) != jsonText(tc.dropped) || jsonText(kept) != jsonText(tc.kept) {
				t.Errorf("dropped %v and kept %v, want %v and %v", dropped, kept, tc.dropped, tc.kept)
			}
			if len(cat) != 4-len(tc.dropped) || len(n.Engines) != 4 {
				t.Errorf("the catalog to publish is %s over a node left as %s", jsonText(cat), jsonText(n.Engines))
			}
			if again, _ := publishedEngines(tc.lc, &projectpolicy.Policy{Engines: cat, Engine: n.Engine}); jsonText(again) != jsonText(cat) {
				t.Errorf("a second publish would write %s over %s", jsonText(again), jsonText(cat))
			}
		})
	}

	// The database reads an empty catalog back as none.
	only := &projectpolicy.Policy{Engines: config.Engines{"a": coder}}
	if cat, _ := publishedEngines(&localcfg.Config{EnginesRemoved: map[string]bool{"a": true}}, only); cat != nil {
		t.Errorf("the last engine removed leaves the catalog %#v, want none", cat)
	}
}

// TestEngineRemovalLinesFitTheCap: every line a removal prints stays within
// 140 characters with 32-character engine names, and a name is printed safe.
func TestEngineRemovalLinesFitTheCap(t *testing.T) {
	long := func(c string) string { return strings.Repeat(c, 32) }
	names := []string{long("a"), long("b"), long("c")}
	kept := map[string][]string{}
	for _, name := range names {
		kept[name] = []string{"the default", "repo acme/" + long("r"), "area " + long("p"), "engine " + long("e"), "engine " + long("f")}
	}
	lines := append(engineRemovalLines(names, kept), enginesRemovedInFlightLine(names), "  "+enginesRemovedInFlightLine(names[:1]))
	if len(lines) != 8 {
		t.Fatalf("got %d lines, want one per engine dropped, one per engine kept and the two in-flight ones: %q", len(lines), lines)
	}
	for _, line := range lines {
		if n := len([]rune(line)); n > 140 || !strings.Contains(line, long("a")) && !strings.Contains(line, long("b")) && !strings.Contains(line, long("c")) {
			t.Errorf("a line of %d characters, or one that names no engine: %q", n, line)
		}
	}

	hostile := "deep\x1b[31m\nrm"
	said := append(engineRemovalLines([]string{hostile}, map[string][]string{hostile: {"the default"}}), enginesRemovedInFlightLine([]string{hostile}))
	for _, line := range said {
		if strings.ContainsAny(line, "\x1b\n") {
			t.Errorf("a line prints an engine's name raw: %q", line)
		}
	}
}

// screenUpdate is the rig's update with the screen alone: the run log is left
// out, so a line found here is one the person saw.
func (r *enginesMoveRig) screenUpdate(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeScreen(t, "aurora\n", "update")
	// With no terminal this rig's update ends with a step left, removal or not.
	if err != nil && (stdinIsTerminal(nil) || !strings.Contains(err.Error(), "is not finished")) {
		t.Fatalf("fugaro update stopped at %s: %v\n%s", stoppedStage(out), err, out+errOut)
	}
	return out + errOut
}

// nodeOnlyEngine puts an engine on the node that no file states, at the
// generation this machine recorded.
func (r *enginesMoveRig) nodeOnlyEngine(t *testing.T, name string, strength int) {
	t.Helper()
	r.teammateNode(t, func(node map[string]any) { node["engines"].(map[string]any)[name] = tieEngine(strength) })
}

// teammateTakesBack is a teammate's `engines set NAME` and update after this
// machine removed NAME: their project file states the engine and lists it no
// more, and the node holds it again.
func (r *enginesMoveRig) teammateTakesBack(t *testing.T, name string, strength int) {
	t.Helper()
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		if lc.Engines == nil {
			lc.Engines = config.Engines{}
		}
		lc.Engines[name] = config.Engine{Strength: &strength, Crafts: map[string]config.Craft{"coder": {Model: "deepseek/model-a"}}}
		delete(lc.EnginesRemoved, name)
	}, "")
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	if node["engines"] == nil {
		node["engines"] = map[string]any{}
	}
	node["engines"].(map[string]any)[name] = tieEngine(strength)
	r.conv.db.Set(projectpolicy.PathShared(), node)
}

// TestUpdateDropsARemovedEngineThroughTheMerge: on an installation whose
// project file really merges, the removal reaches the node and the bucket's
// file, and the person reads its line on the screen, once.
func TestUpdateDropsARemovedEngineThroughTheMerge(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.nodeOnlyEngine(t, "gone", 7)
	r.enginesRm(t, "gone")

	screen := r.screenUpdate(t)

	if _, held := convergeNode(t, r.conv).Engines["gone"]; held {
		t.Fatalf("the engine is still on the node after the update:\n%s", screen)
	}
	if n := strings.Count(screen, goneDroppedLine); n != 1 {
		t.Errorf("the screen names the removal %d times, want once:\n%s", n, screen)
	}
	doc, _, err := r.bucket.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil || !strings.Contains(string(doc), "engines_removed") {
		t.Errorf("the bucket's project file does not carry the removal (%v):\n%s", err, doc)
	}
	before := nodeJSONOf(t, r.conv)
	if again := r.screenUpdate(t); nodeJSONOf(t, r.conv) != before || strings.Contains(again, "engine gone") {
		t.Errorf("a second update wrote the node or named the engine again:\n%s", again)
	}
}

// TestUpdateShowsAKeptEngineWhenItPublishes: the update publishes something
// else, so the kept engine's line is in the publish's own diff, which is the
// log's. The person still reads it on the screen.
func TestUpdateShowsAKeptEngineWhenItPublishes(t *testing.T) {
	r := removedEngineRig(t)
	r.teammateNode(t, func(node map[string]any) {
		node["engine"].(map[string]any)["repos"] = map[string]any{"acme/other": "gone"}
	})
	r.enginesRm(t, "gone")
	if out, _, err := execute(t, "engines", "set", "added", "--craft", "coder=deepseek/model-a"); err != nil {
		t.Fatalf("engines set added: %v\n%s", err, out)
	}

	screen := r.screenUpdate(t)

	p := convergeNode(t, r.conv)
	if _, held := p.Engines["added"]; !held {
		t.Fatalf("the update published nothing else:\n%s", screen)
	}
	if _, held := p.Engines["gone"]; !held {
		t.Errorf("the update dropped an engine a teammate's pick names:\n%s", screen)
	}
	if n := strings.Count(screen, "engine gone stays published, still used by repo acme/other"); n != 1 {
		t.Errorf("the screen names the kept engine %d times, want once:\n%s", n, screen)
	}
}

// TestPolicyPublishKeepsAnEngineATeammateTookBack: this machine removed the
// engine and published that; a teammate set it again. This machine's file still
// lists it, and its `project policy publish` reads the merged project file
// before it deletes: only this machine's own newer removal is dropped.
func TestPolicyPublishKeepsAnEngineATeammateTookBack(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.nodeOnlyEngine(t, "gone", 7)
	r.nodeOnlyEngine(t, "mine", 8)
	r.enginesRm(t, "gone")
	r.update(t)
	if _, held := convergeNode(t, r.conv).Engines["gone"]; held {
		t.Fatal("this machine's update did not drop the engine it removed")
	}
	r.teammateTakesBack(t, "gone", 7)
	r.enginesRm(t, "mine")

	out, errOut, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("project policy publish: %v\n%s", err, out+errOut)
	}

	p := convergeNode(t, r.conv)
	if _, held := p.Engines["gone"]; !held {
		t.Errorf("the publish deleted the engine a teammate took back:\n%s", out+errOut)
	}
	if _, held := p.Engines["mine"]; held {
		t.Errorf("the publish kept this machine's own removal, which the merge carries:\n%s", out+errOut)
	}
	if strings.Contains(out+errOut, goneDroppedLine) {
		t.Errorf("the publish says it removed the engine:\n%s", out+errOut)
	}
}

// TestUpdateKeepsAnEngineTakenBackWhereTheMergeIsSkipped: this installation's
// project file is not merged, so this machine's list never takes a teammate's
// take-back. The bucket's file states the engine, and the update leaves it:
// two such machines would otherwise delete and restore it in turn.
func TestUpdateKeepsAnEngineTakenBackWhereTheMergeIsSkipped(t *testing.T) {
	r := removedEngineRig(t)
	r.enginesRm(t, "gone")
	r.update(t)
	if _, held := convergeNode(t, r.conv).Engines["gone"]; held {
		t.Fatal("this machine's update did not drop the engine it removed")
	}
	r.teammateTakesBack(t, "gone", 7)
	// With a run in flight the door would name the removal before the stage.
	startRunInFlight(t, r.conv)

	for _, run := range []string{"the first update", "the second update"} {
		all := r.update(t)
		if _, held := convergeNode(t, r.conv).Engines["gone"]; !held {
			t.Fatalf("%s deleted the engine a teammate took back:\n%s", run, all)
		}
		if strings.Contains(all, goneDroppedLine) || strings.Contains(all, "engines removed: gone") {
			t.Errorf("%s says it removed the engine:\n%s", run, all)
		}
	}
}

// TestTakenBackRemovalsHoldsAllUnchecked: a project file that cannot be asked
// drops nothing, and the line says the read's own cause within the cap.
func TestTakenBackRemovalsHoldsAllUnchecked(t *testing.T) {
	fakeTerminal(t)
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, errors.New("dial tcp: " + strings.Repeat("no route to host ", 20))
	}
	t.Cleanup(func() { sharedBucketOpener = old })
	lc, _ := mergedEnginesPair(t)
	lc.EnginesRemoved = map[string]bool{"gone": true, "kept": false}

	hold, why := takenBackRemovals(context.Background(), lc, projectPublishOptions{})

	if !hold["gone"] || hold["kept"] || !strings.Contains(why, "no route to host") || len([]rune(why)) > 140 {
		t.Fatalf("held %v with the line %q (%d characters), want gone held and the cause within 140", hold, why, len([]rune(why)))
	}
	lc.SetRemovalHold(hold)
	node := &projectpolicy.Policy{Engines: config.Engines{"gone": lc.Engines["deep"], "deep": lc.Engines["deep"]}}
	if _, _, dropped, _ := engineRemovals(lc, node); dropped != nil {
		t.Errorf("a publish would drop %v with the project file unchecked", dropped)
	}
}

// TestUpdateDropsARemovedEngineWithNoTerminal: a removal is no widening (owner,
// 2026-12-26), so a cron update takes the engine off the node, says so once,
// and the next one is quiet.
func TestUpdateDropsARemovedEngineWithNoTerminal(t *testing.T) {
	r := removedEngineRig(t)
	r.enginesRm(t, "gone")
	noTerminal(t)

	screen := r.screenUpdate(t)

	if _, held := convergeNode(t, r.conv).Engines["gone"]; held {
		t.Fatalf("the update with no terminal left the removed engine on the node:\n%s", screen)
	}
	if strings.Contains(screen, "a widening needs a terminal") {
		t.Errorf("the update reads the removal as a widening:\n%s", screen)
	}
	wantLines(t, screen, goneDroppedLine)
	before := nodeJSONOf(t, r.conv)
	if again := r.screenUpdate(t); nodeJSONOf(t, r.conv) != before || strings.Contains(again, "engine gone") || strings.Contains(again, "a widening needs a terminal") {
		t.Errorf("a second update with no terminal wrote the node or was not quiet:\n%s", again)
	}
}

// TestUpdateCutsARemovalWithAnAddedEngineWithNoTerminal: an added engine is
// still a widening, and the publish it cuts takes the removal with it.
func TestUpdateCutsARemovalWithAnAddedEngineWithNoTerminal(t *testing.T) {
	r := removedEngineRig(t)
	r.enginesRm(t, "gone")
	if out, _, err := execute(t, "engines", "set", "added", "--craft", "coder=deepseek/model-a"); err != nil {
		t.Fatalf("engines set added: %v\n%s", err, out)
	}
	noTerminal(t)

	screen := r.screenUpdate(t)

	p := convergeNode(t, r.conv)
	if _, held := p.Engines["added"]; held {
		t.Fatalf("the update with no terminal published an added engine:\n%s", screen)
	}
	if _, held := p.Engines["gone"]; !held {
		t.Errorf("the cut publish dropped the engine:\n%s", screen)
	}
	wantLines(t, screen, "a widening needs a terminal")
	if strings.Contains(screen, goneDroppedLine) {
		t.Errorf("the update says it removed an engine its cut publish kept:\n%s", screen)
	}
}

// TestPolicyLooseningARemovedEngine: an engine gone from the node is no
// widening; one the write's pick or an extends still names, a changed or added
// engine, and a pick cleared in the same write, all are.
func TestPolicyLooseningARemovedEngine(t *testing.T) {
	coder := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}
	other := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "claude-sonnet-5"}}}
	old := &projectpolicy.Policy{
		Engines: config.Engines{"a": coder, "b": coder, "child": {Extends: "b"}},
		Engine:  &config.LayerEngine{Default: "a"},
	}
	for name, tc := range map[string]struct {
		engines config.Engines
		pick    *config.LayerEngine
		want    string
	}{
		"a removal":                    {config.Engines{"a": coder, "b": coder}, old.Engine, ""},
		"a parent and its child":       {config.Engines{"a": coder}, old.Engine, ""},
		"a removal and an addition":    {config.Engines{"a": coder, "b": coder, "new": coder}, old.Engine, "engines"},
		"a removal and a change":       {config.Engines{"a": other, "b": coder}, old.Engine, "engines"},
		"a parent still extended":      {config.Engines{"a": coder, "child": {Extends: "b"}}, old.Engine, "engines"},
		"the default's engine":         {config.Engines{"b": coder}, old.Engine, "engines"},
		"a removal and a cleared pick": {config.Engines{"b": coder}, nil, "engine"},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, c := range unknownWidening(old, &projectpolicy.Policy{Engines: tc.engines, Engine: tc.pick}) {
				got = append(got, c.Member)
			}
			if strings.Join(got, ",") != tc.want {
				t.Errorf("the write widens %v, want %q", got, tc.want)
			}
		})
	}
}

// TestPolicyPublishRetryAsksTheHoldAgain: the teammate's take-back lands after
// this publish read the node, so its write is refused and it reads again. The
// hold is asked with the node it guards: the retry keeps the engine and still
// drops this machine's own removal.
func TestPolicyPublishRetryAsksTheHoldAgain(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.nodeOnlyEngine(t, "gone", 7)
	r.nodeOnlyEngine(t, "mine", 8)
	r.enginesRm(t, "gone")
	r.update(t)
	r.enginesRm(t, "mine")
	carry, landed := budgetTransport, false
	budgetTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPut && strings.Contains(req.URL.Path, "policy/shared") && !landed {
			landed = true
			r.teammateTakesBack(t, "gone", 7)
		}
		return carry.RoundTrip(req)
	})

	out, errOut, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("project policy publish: %v\n%s", err, out+errOut)
	}

	all := out + errOut
	if !landed || !strings.Contains(all, "changed by someone else meanwhile") {
		t.Fatalf("the publish met no refused write, so nothing here retried:\n%s", all)
	}
	p := convergeNode(t, r.conv)
	if _, held := p.Engines["gone"]; !held || strings.Contains(all, goneDroppedLine) {
		t.Errorf("the retry deleted the engine a teammate took back:\n%s", all)
	}
	if _, held := p.Engines["mine"]; held {
		t.Errorf("the retry kept this machine's own removal:\n%s", all)
	}
}

// TestHoldRemovalsAsksAgainForANewPlan: a plan made again asks the project
// file again, so a take-back that landed since the first plan is held; a
// caller that only reads the run's answer gets the newest one.
func TestHoldRemovalsAsksAgainForANewPlan(t *testing.T) {
	r := removedEngineRig(t)
	r.enginesRm(t, "gone")
	e := &initEngine{lc: r.local(t), r: &initRun{o: &initOptions{}}}
	ctx := context.Background()

	e.holdRemovals(ctx, true)
	if e.lc.RemovalHeld("gone") {
		t.Fatal("the removal is held before anyone took it back")
	}
	r.teammateTakesBack(t, "gone", 7)
	e.holdRemovals(ctx, false)
	if e.lc.RemovalHeld("gone") {
		t.Error("a caller that makes no plan asked the project file again")
	}
	e.holdRemovals(ctx, true)
	e.holdRemovals(ctx, false)
	if !e.lc.RemovalHeld("gone") {
		t.Error("a new plan did not take the teammate's take-back")
	}
}

// TestCutToNamedSaysNoRemovalItDidNotMake: a write cut to the command's own
// edit keeps the engine, so it carries no line that says it was removed.
func TestCutToNamedSaysNoRemovalItDidNotMake(t *testing.T) {
	node := []byte(nodeJSONOf(t, removedEngineRig(t).conv))
	m := &policyMigration{raw: node, moved: node, before: node, after: node,
		enginesDropped: []string{"gone"}, removalLines: []string{goneDroppedLine}}
	if !m.cutToNamed(io.Discard, "a widening needs a terminal", "run fugaro update at a terminal", false) {
		t.Fatal("the write was not cut to the command's own edit")
	}
	if len(m.removalLines) != 0 {
		t.Errorf("the cut write still says %q", m.removalLines)
	}
}

// TestUpdateTakeLeavesARemovedEngineRemoved: a stale machine with no merge
// takes the node's value of an engine its file states (D5158) and, in the same
// update, still drops the one it lists as removed: the take puts no removed
// engine back into the file.
func TestUpdateTakeLeavesARemovedEngineRemoved(t *testing.T) {
	r := newEnginesMoveRig(t, enginesRemovedYAML)
	r.staleMachine(t, func(node map[string]any) {
		node["engines"].(map[string]any)["keep"] = tieEngine(4)
	})
	r.enginesRm(t, "gone")

	all := r.update(t)

	p := convergeNode(t, r.conv)
	if _, held := p.Engines["gone"]; held {
		t.Fatalf("the update that took an engine left the removed one on the node:\n%s", all)
	}
	lc := r.local(t)
	if keep := p.Engines["keep"]; keep.Strength == nil || *keep.Strength != 4 || lc.Engines["keep"].Strength == nil {
		t.Errorf("the node's keep was not taken: node %s, file %s\n%s", jsonText(keep), jsonText(lc.Engines["keep"]), all)
	}
	if _, stated := lc.Engines["gone"]; stated || !lc.EnginesRemoved["gone"] {
		t.Errorf("the take put the removed engine back into the file: %s, removed %v", jsonText(lc.Engines), lc.EnginesRemoved)
	}
	wantLines(t, all, goneDroppedLine)
}

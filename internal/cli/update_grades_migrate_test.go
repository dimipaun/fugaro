package cli

//fugaro:labels update

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const gradesLocalYAML = "model_grades:\n  strong:\n    model: anthropic/claude-sonnet-5.5\n  strongest:\n    model: anthropic/claude-opus-5.5\n"

func wantGradeEngine(t *testing.T, cat config.Engines, name, model string, strength int) {
	t.Helper()
	e, ok := cat[name]
	if !ok {
		t.Fatalf("the node holds no engine %s: %+v", name, cat)
	}
	if got := e.Crafts["coder"].Model; got != model {
		t.Errorf("%s's coder = %q, want %q", name, got, model)
	}
	if e.Strength == nil || *e.Strength != strength {
		t.Errorf("%s's strength = %v, want %d", name, e.Strength, strength)
	}
}

// TestUpdateMigratesGradesToEngines: update turns the local config's grades
// into grade-strong and grade-strongest on the node, says so, and drops the
// block from the file (docs/grade-engines D4576).
func TestUpdateMigratesGradesToEngines(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, gradesLocalYAML)
	registerInstallation(t, r.initRig)
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	p := convergeNode(t, r)
	wantGradeEngine(t, p.Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
	wantGradeEngine(t, p.Engines, "grade-strongest", "anthropic/claude-opus-5.5", 20)
	if !strings.Contains(out, "grade strong is now engine grade-strong") {
		t.Errorf("update did not say it migrated the grade:\n%s", out)
	}
	local := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	if b, _ := os.ReadFile(local); strings.Contains(string(b), "model_grades") {
		t.Errorf("the local config still holds model_grades:\n%s", b)
	}
}

// TestUpdateConvergesFromGrades: a second update after the migration is
// silent and leaves the engines as the first wrote them.
func TestUpdateConvergesFromGrades(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, gradesLocalYAML)
	registerInstallation(t, r.initRig)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	out := convergeOn(t, r, nil)
	if strings.Contains(out, "grade-strong") {
		t.Errorf("the second update spoke of the grades again:\n%s", out)
	}
	p := convergeNode(t, r)
	wantGradeEngine(t, p.Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
	wantGradeEngine(t, p.Engines, "grade-strongest", "anthropic/claude-opus-5.5", 20)
}

// TestUpdateGradeMigrationReadsTheLayerFile: grades the project layer file
// states become engines when the local config states none.
func TestUpdateGradeMigrationReadsTheLayerFile(t *testing.T) {
	layer := filepath.Join(t.TempDir(), "aurora.layer.yaml")
	if err := os.WriteFile(layer, []byte("defaults:\n  model_grades:\n    strong:\n      model: anthropic/claude-sonnet-5.5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next, g, _ := migrateGradesForPublish(&localcfg.Config{}, "", layer, nil)
	if g == nil || !g.fromLayer || g.fromLocal {
		t.Fatalf("migration = %+v, want one from the layer file", g)
	}
	if got := next.Engines["grade-strong"].Crafts["coder"].Model; got != "anthropic/claude-sonnet-5.5" {
		t.Errorf("grade-strong's coder = %q", got)
	}
}

// TestUpdateGradeMigrationFromTheNode: with no grade in either file, the
// node's own model_grades member becomes the engines.
func TestUpdateGradeMigrationFromTheNode(t *testing.T) {
	node := currentNode()
	node["model_grades"] = map[string]any{"strongest": map[string]any{"model": "anthropic/claude-opus-5.5"}}
	r := newConvergeRig(t, node)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	p := convergeNode(t, r)
	wantGradeEngine(t, p.Engines, "grade-strongest", "anthropic/claude-opus-5.5", 20)
	if raw := nodeJSONOf(t, r); strings.Contains(raw, `"model_grades"`) {
		t.Errorf("the node still carries model_grades:\n%s", raw)
	}
}

func gradeNode(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestUpdateGradeMigrationNameTaken: an engine already named grade-strong
// with other models keeps them, and one line says the grade was not migrated.
func TestUpdateGradeMigrationNameTaken(t *testing.T) {
	node := gradeNode(t, map[string]any{
		"model_grades": map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}},
		"engines":      map[string]any{"grade-strong": map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}},
	})
	next, g, lines := migrateGradesForPublish(&localcfg.Config{}, "", "", node)
	if _, ok := next.Engines["grade-strong"]; ok {
		t.Errorf("the migration replaced the existing grade-strong: %+v", next.Engines)
	}
	if g == nil || !g.settled {
		t.Errorf("migration = %+v, want it settled: a taken name is named once and the block goes", g)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "already exists") || !strings.Contains(lines[0], "anthropic/claude-sonnet-5.5") {
		t.Errorf("lines = %q, want one naming the taken name", lines)
	}
}

// TestUpdateGradeMigrationStrengthTaken: a strength already taken leaves the
// migrated engine without one and names the fix; a grade's access is dropped
// with a line naming the routing table.
func TestUpdateGradeMigrationStrengthTaken(t *testing.T) {
	node := gradeNode(t, map[string]any{
		"model_grades": map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5", "access": "pool-a"}},
		"engines":      map[string]any{"big": map[string]any{"strength": 10, "crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}},
	})
	next, _, lines := migrateGradesForPublish(&localcfg.Config{}, "", "", node)
	e, ok := next.Engines["grade-strong"]
	if !ok || e.Strength != nil || e.Crafts["coder"].Model != "anthropic/claude-sonnet-5.5" {
		t.Errorf("grade-strong = %+v (found %v), want the model with no strength", e, ok)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"fugaro engines set grade-strong --craft coder=anthropic/claude-sonnet-5.5 --strength N", "fugaro routing set"} {
		if !strings.Contains(joined, want) {
			t.Errorf("lines = %q, want one naming %q", lines, want)
		}
	}
}

// TestUpdateGradeMigrationIdempotent: once the node holds the engines as the
// migration would write them, a later update is silent and changes nothing.
func TestUpdateGradeMigrationIdempotent(t *testing.T) {
	node := gradeNode(t, map[string]any{
		"model_grades": map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}},
		"engines":      map[string]any{"grade-strong": map[string]any{"strength": 10, "crafts": map[string]any{"coder": map[string]any{"model": "anthropic/claude-sonnet-5.5"}}}},
	})
	next, g, lines := migrateGradesForPublish(&localcfg.Config{}, "", "", node)
	if len(lines) != 0 || len(next.Engines) != 0 || g == nil || !g.settled {
		t.Errorf("lines %q, engines %+v, migration %+v: want silent and settled", lines, next.Engines, g)
	}
	none, g, lines := migrateGradesForPublish(&localcfg.Config{}, "", "", gradeNode(t, map[string]any{"version": 7}))
	if g != nil || len(lines) != 0 || none.Engines != nil {
		t.Errorf("with no grade anywhere: migration %+v, lines %q", g, lines)
	}
}

// gradesOnTheNode writes model_grades onto the rig's converged node, the way
// another machine or the release behind left it. matched records the new
// node's generation in this machine's config (D854); otherwise the record is
// the one the rig's own converge wrote, now stale.
func gradesOnTheNode(t *testing.T, r *convergeRig, matched bool) {
	t.Helper()
	node, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	if node == nil {
		t.Fatal("the rig has no converged node")
	}
	node["model_grades"] = map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}}
	r.db.Set(projectpolicy.PathShared(), node)
	if !matched {
		return
	}
	db, err := newBudgetClient(t.Context(), r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	etag, found, _, err := readPolicyNode(t.Context(), db, lc)
	if err != nil || !found {
		t.Fatalf("no node to record (found=%v): %v", found, err)
	}
	text := readFileString(t, path)
	line := "policy_generation: " + etag
	if i := strings.Index(text, "policy_generation: "); i >= 0 {
		end := i + strings.IndexByte(text[i:], '\n')
		text = text[:i] + line + text[end:]
	} else {
		text += line + "\n"
	}
	if err := localcfg.WriteConfigFile(path, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

// TestUpdateMigratesNodeGradesWhateverTheGeneration: a node that holds
// model_grades and is otherwise what this machine's file states converges in
// one update, whether the file's recorded generation is the node's or stale
// (another machine or the release behind published last). The engines the
// grades become are this run's migration, never a value of the file's, so they
// raise no re-seed and no hand edit.
func TestUpdateMigratesNodeGradesWhateverTheGeneration(t *testing.T) {
	for _, tc := range []struct {
		name            string
		matched, inFile bool
	}{
		{"generation recorded", true, false},
		{"generation stale", false, false},
		// The release behind on one machine: the grades in the node and in
		// this machine's file, which records the node's generation.
		{"previous release, one machine", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConvergeRig(t, currentNode())
			registerInstallation(t, r.initRig)
			convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
			convergeOn(t, r, nil)
			local := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
			if tc.inFile {
				if err := localcfg.WriteConfigFile(local, []byte(readFileString(t, local)+"model_grades:\n  strong:\n    model: anthropic/claude-sonnet-5.5\n")); err != nil {
					t.Fatal(err)
				}
			}
			gradesOnTheNode(t, r, tc.matched)
			out := convergeOn(t, r, nil)
			// The landing notice offers "landing by hand", which is no edit.
			if strings.Contains(strings.ReplaceAll(out, "To keep landing by hand", ""), "by hand") {
				t.Errorf("the update asked for a hand edit:\n%s", out)
			}
			wantGradeEngine(t, convergeNode(t, r).Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
			if raw := nodeJSONOf(t, r); strings.Contains(raw, `"model_grades"`) {
				t.Errorf("the node still carries model_grades:\n%s", raw)
			}
			if b := readFileString(t, local); strings.Contains(b, "model_grades") {
				t.Errorf("the local config still holds model_grades:\n%s", b)
			}
			before := nodeJSONOf(t, r)
			again := convergeOn(t, r, nil)
			if strings.Contains(again, "grade-strong") {
				t.Errorf("the next update spoke of the grades again:\n%s", again)
			}
			if after := nodeJSONOf(t, r); after != before {
				t.Errorf("the next update changed the node:\n%s\nwas\n%s", after, before)
			}
		})
	}
}

// TestUpdateSettlesGradesAnotherMachineMigrated: the node already holds the
// engine the file's grade becomes (another machine's update migrated it), so
// this update writes no node and still takes the block out of the file; the
// next update says nothing of grades.
func TestUpdateSettlesGradesAnotherMachineMigrated(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	registerInstallation(t, r.initRig)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	convergeOn(t, r, nil)
	node, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["engines"] = map[string]any{"grade-strong": map[string]any{"strength": 10, "crafts": map[string]any{"coder": map[string]any{"model": "anthropic/claude-sonnet-5.5"}}}}
	r.db.Set(projectpolicy.PathShared(), node)
	gradesOnTheNode(t, r, true)
	local := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	text := readFileString(t, local)
	if err := localcfg.WriteConfigFile(local, []byte(text+"model_grades:\n  strong:\n    model: anthropic/claude-sonnet-5.5\n")); err != nil {
		t.Fatal(err)
	}
	convergeOn(t, r, nil)
	if b := readFileString(t, local); strings.Contains(b, "model_grades") {
		t.Errorf("the local config still holds model_grades:\n%s", b)
	}
	if again := convergeOn(t, r, nil); strings.Contains(again, "model_grades") || strings.Contains(again, "grade strong") {
		t.Errorf("the next update spoke of the grades again:\n%s", again)
	}
}

// staleGradesRig is a converged installation whose node another machine has
// since moved (this file's recorded generation is stale), set by edit, with
// fileGrades appended to this machine's file when it is not empty.
func staleGradesRig(t *testing.T, fileGrades string, edit func(node map[string]any)) (*convergeRig, string) {
	t.Helper()
	r := newConvergeRig(t, currentNode())
	registerInstallation(t, r.initRig)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	convergeOn(t, r, nil)
	local := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	if fileGrades != "" {
		if err := localcfg.WriteConfigFile(local, []byte(readFileString(t, local)+fileGrades)); err != nil {
			t.Fatal(err)
		}
	}
	node, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
	edit(node)
	r.db.Set(projectpolicy.PathShared(), node)
	return r, local
}

// TestUpdateStaleFileKeepsAnotherMachinesProviders: the node another machine
// published holds providers this machine's stale file does not; migrating the
// node's grades writes the node as read, so the providers stay.
func TestUpdateStaleFileKeepsAnotherMachinesProviders(t *testing.T) {
	r, _ := staleGradesRig(t, "", func(n map[string]any) {
		n["model_grades"] = map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}}
		n["providers"] = map[string]any{"openrouter": map[string]any{
			"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer",
			"secret": "openrouter-key", "models": []string{"deepseek/*"}, "price_policy": "highest",
		}}
	})
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	raw := nodeJSONOf(t, r)
	if !strings.Contains(raw, "openrouter") {
		t.Errorf("another machine's providers are gone from the node:\n%s", raw)
	}
	if !strings.Contains(raw, "grade-strong") || strings.Contains(raw, "model_grades") {
		t.Errorf("the node's grade was not migrated:\n%s", raw)
	}
}

// TestUpdateStaleFileDoesNotBringBackADeletedEngine: another machine migrated
// the grades and deleted grade-strong; this machine's stale file still holds
// the grade, and its update must not put the engine back.
func TestUpdateStaleFileDoesNotBringBackADeletedEngine(t *testing.T) {
	r, local := staleGradesRig(t, "model_grades:\n  strong:\n    model: anthropic/claude-sonnet-5.5\n", func(n map[string]any) {
		n["allow_repos"] = []string{"github/acme/app", "github/acme/other"}
	})
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if raw := nodeJSONOf(t, r); strings.Contains(raw, "grade-strong") {
		t.Errorf("the stale file put grade-strong back:\n%s", raw)
	}
	if !strings.Contains(nodeJSONOf(t, r), "github/acme/other") {
		t.Errorf("the other machine's allow_repos entry is gone:\n%s", nodeJSONOf(t, r))
	}
	if strings.Contains(readFileString(t, local), "model_grades") {
		t.Error("the stale file's grade block is still in the file")
	}
	if !strings.Contains(out+errOut, "grade strong differs from the published one: fugaro engines set grade-strong --craft coder=anthropic/claude-sonnet-5.5 --strength 10\n") {
		t.Errorf("the update did not name the grade it left:\n%s%s", out, errOut)
	}
}

// TestUpdateStaleFileGradeDoesNotWin: the node's grade is the newer one; the
// engine it becomes runs the node's model, never the stale file's.
func TestUpdateStaleFileGradeDoesNotWin(t *testing.T) {
	r, _ := staleGradesRig(t, "model_grades:\n  strong:\n    model: anthropic/claude-sonnet-5.5\n", func(n map[string]any) {
		n["model_grades"] = map[string]any{"strong": map[string]any{"model": "anthropic/claude-haiku-4.5"}}
	})
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	raw := nodeJSONOf(t, r)
	if strings.Contains(raw, "claude-sonnet-5.5") || !strings.Contains(raw, "claude-haiku-4.5") || !strings.Contains(raw, "grade-strong") {
		t.Errorf("grade-strong does not run the node's own grade model:\n%s", raw)
	}
}

// TestNodeGradeMigrationNeverCarriesTheFile is the property of the path a
// file that states nothing the node does not carry takes, whatever its
// recorded generation: the node written is the node read with only engines
// added and model_grades removed, every added engine runs the node's own
// grade, and nothing of the file's grades reaches it. 3000 random cases.
func TestNodeGradeMigrationNeverCarriesTheFile(t *testing.T) {
	rng := rand.New(rand.NewPCG(4570, 4579))
	models := []string{"anthropic/claude-sonnet-5.5", "anthropic/claude-opus-5.5", "anthropic/claude-haiku-4.5", "deepseek/model-a"}
	pick := func() string { return models[rng.IntN(len(models))] }
	grades := func() map[string]any {
		g := map[string]any{}
		for _, name := range []string{"strong", "strongest", "stronger"} {
			if rng.IntN(2) == 0 {
				e := map[string]any{"model": pick()}
				if rng.IntN(3) == 0 {
					e["access"] = "pool-a"
				}
				g[name] = e
			}
		}
		return g
	}
	dir := t.TempDir()
	const cases = 3000
	for i := range cases {
		node := map[string]any{"version": projectpolicy.Version, "allow_repos": []string{"github/acme/app"}}
		if rng.IntN(2) == 0 {
			node["providers"] = map[string]any{"p": map[string]any{"kind": "anthropic-compat", "secret": "s"}}
		}
		if rng.IntN(3) != 0 {
			node["model_grades"] = grades()
		}
		if rng.IntN(2) == 0 {
			cat := map[string]any{}
			for _, name := range []string{"grade-strong", "grade-strongest", "big"} {
				if rng.IntN(2) == 0 {
					e := map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": pick()}}}
					if rng.IntN(2) == 0 {
						e["strength"] = []int{10, 20, 30}[rng.IntN(3)]
					}
					cat[name] = e
				}
			}
			node["engines"] = cat
		}
		file := filepath.Join(dir, "c.yaml")
		fileGrades := grades()
		fb, _ := json.Marshal(map[string]any{"model_grades": fileGrades})
		if err := os.WriteFile(file, fb, 0o600); err != nil {
			t.Fatal(err)
		}
		base := gradeNode(t, node)
		patched, g, _, err := nodeGradeMigration(base, file, "")
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if g == nil || !g.settled {
			t.Fatalf("case %d: migration %+v, want settled", i, g)
		}
		_, nodeHasGrades := node["model_grades"]
		if patched == nil {
			if nodeHasGrades {
				t.Fatalf("case %d: the node holds grades and nothing is written", i)
			}
			continue
		}
		var got, want map[string]any
		_ = json.Unmarshal(patched, &got)
		_ = json.Unmarshal(base, &want)
		if _, ok := got["model_grades"]; ok {
			t.Fatalf("case %d: model_grades left on the node", i)
		}
		gotEngines, _ := got["engines"].(map[string]any)
		wantEngines, _ := want["engines"].(map[string]any)
		delete(got, "engines")
		delete(want, "engines")
		delete(want, "model_grades")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d: the node changed beyond engines:\n%v\nwant\n%v", i, got, want)
		}
		ng, _ := node["model_grades"].(map[string]any)
		for name, e := range gotEngines {
			if old, ok := wantEngines[name]; ok {
				if !reflect.DeepEqual(e, old) {
					t.Fatalf("case %d: engine %s was rewritten: %v, was %v", i, name, e, old)
				}
				continue
			}
			grade := strings.TrimPrefix(name, "grade-")
			src, _ := ng[grade].(map[string]any)
			model := e.(map[string]any)["crafts"].(map[string]any)["coder"].(map[string]any)["model"]
			if src == nil || model != src["model"] {
				t.Fatalf("case %d: added engine %s runs %v, not the node's grade %v (file %v)", i, name, model, src, fileGrades)
			}
		}
	}
	t.Logf("%d cases", cases)
}

// TestNodeGradeMigrationKeepsAnEngineFieldItDoesNotKnow: an engine a newer
// release wrote with a field this one does not know keeps it, byte for byte,
// when the node's grades are patched in beside it.
func TestNodeGradeMigrationKeepsAnEngineFieldItDoesNotKnow(t *testing.T) {
	base := gradeNode(t, map[string]any{
		"version":      projectpolicy.Version,
		"model_grades": map[string]any{"strong": map[string]any{"model": "anthropic/claude-sonnet-5.5"}},
		"engines": map[string]any{"big": map[string]any{
			"crafts": map[string]any{"coder": map[string]any{"model": "anthropic/claude-opus-5.5"}}, "future_field": "kept",
		}},
	})
	patched, _, _, err := nodeGradeMigration(base, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(patched), `"future_field":"kept"`) || !strings.Contains(string(patched), "grade-strong") {
		t.Errorf("the patched node lost a field or the engine:\n%s", patched)
	}
}

// TestNodeGradeMigrationRemedyKeepsTheLadder: the line for a file grade the
// node does not hold names the strength its engine needs (an engine with none
// is never escalated to), and stays one short line for the longer grade.
func TestNodeGradeMigrationRemedyKeepsTheLadder(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(file, []byte("model_grades:\n  strongest: {model: anthropic/claude-sonnet-5.5}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, lines, err := nodeGradeMigration(gradeNode(t, map[string]any{"version": projectpolicy.Version}), file, "")
	if err != nil {
		t.Fatal(err)
	}
	want := "grade strongest differs from the published one: fugaro engines set grade-strongest --craft coder=anthropic/claude-sonnet-5.5 --strength 20"
	if len(lines) != 1 || lines[0] != want || len(want) > 140 {
		t.Errorf("lines = %q, want [%q] (at most 140 characters)", lines, want)
	}
}

// TestGradeMigrationUnreadableBlockIsDroppedNotACrash: a model_grades block
// with a list as a merged key makes a decode into `any` panic. The file still
// loads (the block is set aside), so update reaches it: the block counts as
// settled, goes with one line, and no other key of the file is read.
func TestGradeMigrationUnreadableBlockIsDroppedNotACrash(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "c.yaml")
	// A list as a key beside a merge key panics even the typed decode.
	if err := os.WriteFile(file, []byte("model_grades: {? [x] : 1, <<: {y: 2}}\nother: {1: 2, <<: {? [y]: 1}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := func(lines []string) bool {
		return slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "cannot be read") && len(l) <= 140 })
	}
	_, g, lines := migrateGradesForPublish(&localcfg.Config{}, file, "", nil)
	if g == nil || !g.fromLocal || !g.settled || !unreadable(lines) {
		t.Errorf("publish path: g=%+v lines=%q", g, lines)
	}
	_, g, lines, err := nodeGradeMigration(gradeNode(t, map[string]any{"version": projectpolicy.Version}), file, "")
	if err != nil || g == nil || !g.fromLocal || !g.settled || !unreadable(lines) {
		t.Errorf("node path: g=%+v lines=%q err=%v", g, lines, err)
	}
	layer := filepath.Join(dir, "layer.yaml")
	if err := os.WriteFile(layer, []byte("defaults:\n  model_grades: {? {x: 1} : 1, <<: {y: 2}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, g, lines := migrateGradesForPublish(&localcfg.Config{}, "", layer, nil); g == nil || !g.fromLayer || !g.settled || !unreadable(lines) {
		t.Errorf("layer file: g=%+v lines=%q", g, lines)
	}
	quiet := filepath.Join(dir, "q.yaml")
	if err := os.WriteFile(quiet, []byte("other: {1: 2, <<: {? [y]: 1}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, g, lines := migrateGradesForPublish(&localcfg.Config{}, quiet, "", nil); g != nil || len(lines) > 0 {
		t.Errorf("a file with no block: g=%+v lines=%q", g, lines)
	}
}

// TestRetiredGradesNeverReachTheBucket: a project file that still holds
// model_grades publishes a document without it; a bucket document that
// carries it (an earlier release published it) does not hand it back to the
// next publish, and the pull leaves the working copy's own block for update.
func TestRetiredGradesNeverReachTheBucket(t *testing.T) {
	const block = "model_grades:\n  strong:\n    model: anthropic/claude-sonnet-5.5\n"
	r := newPubRig(t, projProjectKeys+projPersonalKeys+block)
	r.mustPublish()
	if got := string(mustObject(r)); strings.Contains(got, "model_grades") {
		t.Fatalf("the published document carries model_grades:\n%s", got)
	}
	r.put(string(mustObject(r)) + block)
	r.edit("max_parallel: 20", "max_parallel: 25")
	r.mustPublish()
	if got := string(mustObject(r)); strings.Contains(got, "model_grades") || !strings.Contains(got, "max_parallel: 25") {
		t.Errorf("the next publish carried the base's model_grades back, or lost the edit:\n%s", got)
	}
	if !strings.Contains(r.file(), "model_grades") {
		t.Errorf("the working copy's own block went before update settled it:\n%s", r.file())
	}
	// What this machine would publish (config status reads it too) holds the
	// block neither from its file nor from a base that carries it.
	pub, _ := r.object()
	for name, base := range map[string][]byte{"no base": nil, "a base with the block": append(pub, block...)} {
		ours, err := projectOurs(r.lc(), "", base)
		if err != nil || strings.Contains(string(ours), "model_grades") {
			t.Errorf("%s: projectOurs = %v\n%s", name, err, ours)
		}
	}
}

const (
	bucketGrades = "model_grades:\n  strong:\n    model: theirs/bucket\n"
	localGrades  = "model_grades:\n  strong:\n    model: mine/local\n"
)

// appendToProjectFile adds text to the end of machine m's project file.
func appendToProjectFile(t *testing.T, m *cfgMachine, text string) {
	t.Helper()
	data, err := os.ReadFile(m.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.cfg, append(data, text...), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRetiredGradesLeaveTheBucketAfterAPull: a bucket document a release
// behind published with model_grades is pulled by a teammate whose own file
// holds a different block. The pull keeps the teammate's block and writes
// none of the bucket's; their next publish, from that base, removes it from
// the bucket.
func TestRetiredGradesLeaveTheBucketAfterAPull(t *testing.T) {
	a, b := newCfgMachines(t)
	a.use()
	data, _ := a.r.object()
	a.r.put(string(data) + bucketGrades)
	_, withGrades := a.r.object()
	appendToProjectFile(t, b, localGrades)
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	if f := b.fileText(); !strings.Contains(f, "mine/local") || strings.Contains(f, "theirs/bucket") {
		t.Fatalf("the pull did not keep this machine's own grades:\n%s", f)
	}
	b.use()
	if b.r.path != b.cfg || b.r.lc().ProjectConfigGeneration != itoa64(withGrades) {
		t.Fatalf("B publishes from %s at generation %s, want its own file at %d", b.r.path, b.r.lc().ProjectConfigGeneration, withGrades)
	}
	b.edit("max_parallel: 20", "max_parallel: 26")
	b.mustPublish()
	if got, _ := b.r.object(); strings.Contains(string(got), "model_grades") || !strings.Contains(string(got), "max_parallel: 26") {
		t.Errorf("the publish kept the bucket's model_grades, or lost the edit:\n%s", got)
	}
	if f := b.fileText(); !strings.Contains(f, "mine/local") {
		t.Errorf("the publish lost this machine's own grades:\n%s", f)
	}
}

// TestRollbackRepublishesNoRetiredGrades: rolling back to a generation a
// release behind wrote with model_grades restores the rest of it, publishes
// no grades and leaves this machine's own block in its file.
func TestRollbackRepublishesNoRetiredGrades(t *testing.T) {
	noAgentSession(t)
	a, _ := newCfgMachines(t)
	a.use()
	data, _ := a.r.object()
	a.r.put(string(data) + bucketGrades)
	_, withGrades := a.r.object()
	if out, err := a.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	a.edit("max_parallel: 20", "max_parallel: 27")
	a.mustPublish()
	appendToProjectFile(t, a, localGrades)
	if out, err := a.run("config", "rollback", itoa64(withGrades), "--document", "project"); err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	if got, _ := a.r.object(); strings.Contains(string(got), "model_grades") || !strings.Contains(string(got), "max_parallel: 20") {
		t.Errorf("the rollback republished model_grades, or did not restore the generation:\n%s", got)
	}
	if f := a.fileText(); !strings.Contains(f, "mine/local") || strings.Contains(f, "theirs/bucket") {
		t.Errorf("the rollback replaced this machine's own grades:\n%s", f)
	}
}

// TestAPullKeepsAGradesBlockThatDoesNotReadAsPlainData: the record step puts
// this machine's own block back after the bucket's document; a block whose
// other values do not decode as plain data (a list key, a bad tag) still holds
// a grade update migrates, so it is kept, not dropped.
func TestAPullKeepsAGradesBlockThatDoesNotReadAsPlainData(t *testing.T) {
	for name, extra := range map[string]string{
		"list key": "    note: {? [x]: 1}\n",
		"bad tag":  "    note: !!int \"x\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			a, b := newCfgMachines(t)
			a.use()
			data, _ := a.r.object()
			a.r.put(string(data) + bucketGrades)
			appendToProjectFile(t, b, localGrades+extra)
			if out, err := b.run("config", "pull"); err != nil {
				t.Fatalf("pull: %v\n%s", err, out)
			}
			if f := b.fileText(); !strings.Contains(f, "mine/local") || strings.Contains(f, "theirs/bucket") {
				t.Errorf("the pull did not keep this machine's own grades:\n%s", f)
			}
		})
	}
}

// TestInsertPairAfterReadsBackWithoutPanicking: a pair holding a merged
// mapping with a list key panics a decode into `any`; the read-back answers
// data unchanged instead.
func TestInsertPairAfterReadsBackWithoutPanicking(t *testing.T) {
	data := []byte("a: 1\n")
	if got := insertPairAfter(data, "a", []byte("b: {1: 2, <<: {? [x]: 1}}\n")); string(got) != string(data) {
		t.Errorf("insertPairAfter = %q, want data unchanged", got)
	}
}

// TestWithoutTopLevelRefusesNotPanics: a grades block the splice refuses (an
// anchor on it) is cut by re-rendering, and another key holding a merged
// mapping with a list key panics that render's decode; the cut answers
// errNoReadBack instead.
func TestWithoutTopLevelRefusesNotPanics(t *testing.T) {
	doc := []byte("name: belong\ndefaults: {strong: {1: 2, <<: {? [y]: 1}}}\nmodel_grades: &g {strong: {model: m}}\n")
	if _, _, err := withoutTopLevel(doc, retiredProjectKey); !errors.Is(err, errNoReadBack) {
		t.Errorf("withoutTopLevel = %v, want errNoReadBack", err)
	}
}

// TestUpdateSettlesAGradesBlockTheSpliceRefuses: a tag inside the block, or an
// anchor or tag on it, makes the line splice refuse to cut it; update still
// removes it on the first run, with no hand step, and the second is silent.
func TestUpdateSettlesAGradesBlockTheSpliceRefuses(t *testing.T) {
	for name, block := range map[string]string{
		"tag inside":      "model_grades:\n  strong:\n    model: !!str mine/local\n",
		"bad tag":         "model_grades:\n  strong:\n    model: mine/local\n  note: !!int \"x\"\n",
		"anchor on block": "model_grades: &g\n  strong:\n    model: mine/local\n",
		"tag on block":    "model_grades: !!map\n  strong:\n    model: mine/local\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newConvergeRig(t, currentNode())
			registerInstallation(t, r.initRig)
			convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
			convergeOn(t, r, nil)
			local := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
			if err := os.WriteFile(local, []byte(readFileString(t, local)+block), 0o600); err != nil {
				t.Fatal(err)
			}
			out := convergeOn(t, r, nil)
			if strings.Contains(out, "left in place") {
				t.Errorf("the first update left the block for a hand edit:\n%s", out)
			}
			if f := readFileString(t, local); strings.Contains(f, "model_grades") {
				t.Fatalf("the first update did not remove the block:\n%s", f)
			}
			if _, err := localcfg.Load(local); err != nil {
				t.Errorf("the settled file does not load: %v", err)
			}
			before := nodeJSONOf(t, r)
			if again := convergeOn(t, r, nil); strings.Contains(again, "model_grades") || strings.Contains(again, "grade ") {
				t.Errorf("the second update spoke of grades:\n%s", again)
			}
			if nodeJSONOf(t, r) != before {
				t.Error("the second update changed the node")
			}
		})
	}
}

// TestKeepNeverWrittenAppendsOnlyTheGradesAsTheyAre: the append that keeps a
// grades block which does not read back as plain data is for that key alone,
// and never after a flow mapping, whose trailing text no reader sees.
func TestKeepNeverWrittenAppendsOnlyTheGradesAsTheyAre(t *testing.T) {
	const odd = "model_grades:\n  strong:\n    model: mine/local\n  note: {? [x]: 1}\n"
	if got := string(keepNeverWritten([]byte("name: belong\n"+odd), []byte("name: belong\n"))); !strings.Contains(got, "mine/local") {
		t.Errorf("the grades block was lost:\n%s", got)
	}
	if got := string(keepNeverWritten([]byte("name: belong\nbucket_url: {? [x]: 1}\n"), []byte("name: belong\n"))); strings.Contains(got, "bucket_url") {
		t.Errorf("another key that does not read back was appended:\n%s", got)
	}
	flow := []byte("{name: belong}\n")
	if got := keepNeverWritten([]byte("name: belong\n"+odd), flow); string(got) != string(flow) {
		t.Errorf("the block went after a flow mapping:\n%s", got)
	}
}

func TestGradesLeftInPlaceNamesTheHandEdit(t *testing.T) {
	// The anchor refuses the splice and the merged list key refuses the render.
	doc := "name: belong\ndefaults: {strong: {1: 2, <<: {? [y]: 1}}}\nmodel_grades: &g {strong: {model: m}}\n"
	path := filepath.Join(t.TempDir(), "p.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	err := gradesRefusal(&localcfg.Config{}, path, "", []byte(`{}`), true)
	if err == nil || !strings.Contains(err.Error(), "delete model_grades") || !strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "fugaro update") {
		t.Errorf("refusal = %v", err)
	}
	r := &initRun{o: &initOptions{door: updateDoor.name}, w: &strings.Builder{}, cmd: NewRootCmd(), gradeMig: &gradeMigration{settled: true, fromLocal: true}}
	(&initEngine{r: r, path: path}).settleGrades()
	if w := strings.Join(r.res.Warnings, "\n"); !strings.Contains(w, "delete model_grades") || !strings.Contains(w, path) {
		t.Errorf("warnings = %q", w)
	}
}

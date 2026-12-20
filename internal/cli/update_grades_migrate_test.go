package cli

//fugaro:labels update

import (
	"encoding/json"
	"os"
	"path/filepath"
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
			if strings.Contains(out, "by hand") {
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

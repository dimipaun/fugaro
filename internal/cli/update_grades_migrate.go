package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// gradeEngines is what each retired grade becomes (docs/grade-engines, D4576).
var gradeEngines = []struct {
	grade, engine string
	strength      int
}{
	{"strong", "grade-strong", 10},
	{"strongest", "grade-strongest", 20},
}

// rawGrade is a grade as any of its three homes spells it. The grades are read
// raw, not through config.ModelGrades, so the migration outlives the type.
type rawGrade struct {
	Model  string `yaml:"model" json:"model"`
	Access string `yaml:"access" json:"access"`
}

// gradeMigration is what the policy stage's plan found and did with the grades.
type gradeMigration struct {
	// fromLocal and fromLayer are the files whose blocks the converge's tail
	// removes once the node holds the engines.
	fromLocal, fromLayer bool
	// settled: every engine the grades become is already in the catalog as
	// the migration would write it, so a later update says nothing.
	settled bool
	// published is set by the stage once its write landed.
	published bool
}

// migrateGradesForPublish turns the grades into engines on a COPY of the config
// the publish is built from, so the node the stage writes holds them. The local
// config file wins, then the project layer file, then the node's own member.
// It answers lc unchanged, and no lines, when no grade is anywhere.
func migrateGradesForPublish(lc *localcfg.Config, configPath, layerPath string, node json.RawMessage) (*localcfg.Config, *gradeMigration, []string) {
	if lc == nil {
		return lc, nil, nil
	}
	g := &gradeMigration{}
	grades := readFileGrades(configPath, func(doc map[string]any) any { return doc["model_grades"] })
	g.fromLocal = len(grades) > 0
	if layer := readFileGrades(layerPath, func(doc map[string]any) any {
		d, _ := doc["defaults"].(map[string]any)
		return d["model_grades"]
	}); len(layer) > 0 {
		g.fromLayer = true
		for k, v := range layer {
			if _, ok := grades[k]; !ok {
				grades[k] = v
			}
		}
	}
	var nodeDoc struct {
		Grades  map[string]rawGrade `json:"model_grades"`
		Engines config.Engines      `json:"engines"`
	}
	if len(node) > 0 {
		_ = json.Unmarshal(node, &nodeDoc)
	}
	if len(grades) == 0 {
		grades = nodeDoc.Grades
	}
	if len(grades) == 0 {
		return lc, nil, nil
	}
	catalog := maps.Clone(nodeDoc.Engines)
	if catalog == nil {
		catalog = config.Engines{}
	}
	maps.Copy(catalog, lc.Engines)
	next := *lc
	next.Engines = maps.Clone(lc.Engines)
	if next.Engines == nil {
		next.Engines = config.Engines{}
	}
	var lines []string
	g.settled = true
	for _, ge := range gradeEngines {
		gr, ok := grades[ge.grade]
		if !ok || gr.Model == "" {
			continue
		}
		if gr.Access != "" {
			lines = append(lines, fmt.Sprintf("grade %s's access was dropped: route its model with fugaro routing set", ge.grade))
		}
		if have, taken := catalog[ge.engine]; taken {
			// A name the owner already uses is theirs: the grade is named once,
			// with its model, and its block goes like a migrated one, so the
			// line does not come back on every update.
			if !sameGradeEngine(have, gr.Model, ge.strength) {
				lines = append(lines, fmt.Sprintf("engine %s already exists, so grade %s (%s) was not migrated", ge.engine, ge.grade, gr.Model))
			}
			continue
		}
		g.settled = false
		e := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: gr.Model}}}
		if other := strengthHolder(catalog, ge.strength); other != "" {
			lines = append(lines, fmt.Sprintf("strength %d is taken by %s: fugaro engines set %s --craft coder=%s --strength N", ge.strength, other, ge.engine, gr.Model))
		} else {
			s := ge.strength
			e.Strength = &s
			lines = append(lines, fmt.Sprintf("grade %s is now engine %s (strength %d)", ge.grade, ge.engine, ge.strength))
		}
		catalog[ge.engine] = e
		next.Engines[ge.engine] = e
	}
	return &next, g, lines
}

func sameGradeEngine(e config.Engine, model string, strength int) bool {
	return e.Extends == "" && len(e.Crafts) == 1 && e.Crafts["coder"].Model == model &&
		(e.Strength == nil || *e.Strength == strength)
}

func strengthHolder(catalog config.Engines, strength int) string {
	for _, name := range slices.Sorted(maps.Keys(catalog)) {
		if s := catalog[name].Strength; s != nil && *s == strength {
			return name
		}
	}
	return ""
}

// readFileGrades reads a model_grades block raw out of a YAML file; an absent
// or unreadable file holds none (the loaders name a broken file themselves).
func readFileGrades(path string, pick func(map[string]any) any) map[string]rawGrade {
	out := map[string]rawGrade{}
	if path == "" {
		return out
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var doc map[string]any
	if yaml.Unmarshal(data, &doc) != nil || doc == nil {
		return out
	}
	block, err := yaml.Marshal(pick(doc))
	if err != nil {
		return out
	}
	var got map[string]rawGrade
	if yaml.Unmarshal(block, &got) != nil || got == nil {
		return out
	}
	return got
}

// settleGrades is the converge's tail for the grades: once the node holds the
// engines, the blocks they came from leave the files. Only `fugaro update` does
// it, after a run that failed nothing.
func (e *initEngine) settleGrades() {
	r := e.r
	g := r.gradeMig
	if g == nil || !(g.published || g.settled) || r.o.doorName() != updateDoor.name {
		return
	}
	drop := func(path string, key []string) {
		old, err := os.ReadFile(path)
		if err != nil {
			r.warn(fmt.Sprintf("%s: model_grades left in place: %s", path, err))
			return
		}
		next, err := yamledit.RemoveKey(old, key)
		if err == nil && yamledit.Changed(old, next) {
			err = writeFileAtomic(path, next)
		}
		if err != nil {
			r.warn(fmt.Sprintf("%s: model_grades left in place: %s", path, err))
		}
	}
	if g.fromLocal && e.path != "" {
		drop(e.path, []string{"model_grades"})
	}
	if g.fromLayer && e.lc != nil {
		if path, err := localcfg.LayerFile(os.Getenv, e.lc.Name); err == nil {
			drop(path, []string{"defaults", "model_grades"})
		}
	}
}

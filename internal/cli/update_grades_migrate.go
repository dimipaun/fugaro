package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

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
	// lines are what the converge's tail prints when it removes the blocks,
	// for a run whose node write carries none (no grades left on the node).
	lines []string
	// all is every line the migration found, for the result's warnings.
	all []string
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
	grades, lines := fileGrades(configPath, layerPath, g)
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
		if len(lines) > 0 {
			g.settled = true
			return lc, g, lines
		}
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
				lines = append(lines, g.named(fmt.Sprintf("engine %s already exists, so grade %s (%s) was not migrated", ge.engine, ge.grade, gr.Model)))
			}
			continue
		}
		g.settled = false
		e := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: gr.Model}}}
		if other := strengthHolder(catalog, ge.strength); other != "" {
			lines = append(lines, g.named(fmt.Sprintf("strength %d is taken by %s: fugaro engines set %s --craft coder=%s --strength N", ge.strength, other, ge.engine, gr.Model)))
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

// readFileGrades reads the model_grades block at path (keys, one or two deep)
// raw out of a YAML file; an absent or unreadable file holds none (the loaders
// name a broken file themselves). Only the block is decoded, so another key of
// the file is never read. unreadable is a block that is there and does not
// decode (a list as a merged key panics a decode): it holds no grade, and
// update removes it like a migrated one.
func readFileGrades(file string, path ...string) (grades map[string]rawGrade, unreadable bool) {
	out := map[string]rawGrade{}
	if file == "" {
		return out, false
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return out, false
	}
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) != 1 {
		return out, false
	}
	block := doc.Content[0]
	for _, k := range path {
		block = mappingChildNode(block, k)
	}
	if block == nil {
		return out, false
	}
	var got map[string]rawGrade
	if yamledit.SafeDecode(func() error { return block.Decode(&got) }) != nil {
		return out, true
	}
	if got == nil {
		return out, false
	}
	return got, false
}

// mappingChildNode is the value under key in the mapping m, nil when m is no
// mapping or holds no key.
func mappingChildNode(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// unreadableGradesLine names a grades block update removes unread.
const unreadableGradesLine = "model_grades cannot be read as YAML, so it was removed without migrating: set an engine's strength instead"

// fileGrades reads this machine's file's grades and the layer file's, the
// file's winning a grade both hold, and says which files hold a block.
func fileGrades(configPath, layerPath string, g *gradeMigration) (map[string]rawGrade, []string) {
	var lines []string
	grades, bad := readFileGrades(configPath, "model_grades")
	g.fromLocal = len(grades) > 0 || bad
	layer, badLayer := readFileGrades(layerPath, "defaults", "model_grades")
	g.fromLayer = len(layer) > 0 || badLayer
	if bad || badLayer {
		lines = append(lines, unreadableGradesLine)
	}
	for k, v := range layer {
		if _, ok := grades[k]; !ok {
			grades[k] = v
		}
	}
	return grades, lines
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
			r.warn(gradesByHand(path, key, err))
			return
		}
		next, err := cutKey(old, key)
		if err == nil && yamledit.Changed(old, next) {
			err = writeFileAtomic(path, next)
		}
		if err != nil {
			r.warn(gradesByHand(path, key, err))
		}
	}
	for _, line := range g.lines {
		r.noteShown(line)
	}
	if g.fromLocal && e.path != "" {
		drop(e.path, []string{"model_grades"})
	}
	if g.fromLayer && e.lc != nil {
		if path, err := localcfg.ReposFile(os.Getenv, e.lc.Name); err == nil {
			drop(path, []string{"defaults", "model_grades"})
		}
	}
}

// cutKey is old without the block at key. The splice refuses a tag or an anchor
// in or on the block: the file is then re-rendered without it, which costs its
// comments but needs no hand edit. Only a file that would not read back the same
// stays as it is.
func cutKey(old []byte, key []string) ([]byte, error) {
	next, err := yamledit.RemoveKey(old, key)
	if err == nil {
		return next, nil
	}
	// The re-render reads one well-formed document: anything else stays whole.
	if r := yamledit.ReasonOf(err); r == yamledit.ReasonMultiDocument || r == yamledit.ReasonMalformed {
		return next, err
	}
	var doc yaml.Node
	if yaml.Unmarshal(old, &doc) == nil && len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		if out, rerr := renderedWithout(&doc, func(p []string) bool { return slices.Equal(p, key) }); rerr == nil {
			return out, nil
		}
	}
	return next, err
}

func gradesByHand(path string, key []string, err error) string {
	return fmt.Sprintf("%s: delete %s by hand: %s", path, strings.Join(key, "."), err)
}

// gradesRefusal refuses a publish that would drop grades unmigrated. It names
// the hand edit for a file whose block `fugaro update` cannot cut.
// shortcut: a file update cannot write is not foreseen here; its own warning
// names the edit.
func gradesRefusal(lc *localcfg.Config, configPath, layerPath string, node json.RawMessage, exists bool) error {
	where := gradesRemain(lc, configPath, layerPath, node, exists)
	if where == "" {
		return nil
	}
	for _, f := range []struct {
		path string
		key  []string
	}{{configPath, []string{"model_grades"}}, {layerPath, []string{"defaults", "model_grades"}}} {
		grades, bad := readFileGrades(f.path, f.key...)
		if len(grades) == 0 && !bad {
			continue
		}
		old, err := os.ReadFile(f.path)
		if err != nil {
			continue
		}
		if _, err := cutKey(old, f.key); err != nil {
			return userErr("delete %s from %s by hand; nothing was published", strings.Join(f.key, "."), f.path)
		}
	}
	return userErr("model_grades remain in %s: `fugaro update` turns them into engines; nothing was published", where)
}

// nodeGradeMigration is the grade migration of a run whose file states
// nothing the node does not carry, which may be a file another machine has
// since moved past (D854). Only the node's own grades migrate, and the node is
// written as it was read with the engines they become added and model_grades
// removed: nothing of this machine's file reaches it. A file's grade the node
// does not hold, or holds differently, is named once and its block goes.
//
// patched is nil when the node holds no grades and there is nothing to write.
func nodeGradeMigration(base []byte, configPath, layerPath string) (patched []byte, g *gradeMigration, lines []string, err error) {
	g = &gradeMigration{settled: true}
	file, lines := fileGrades(configPath, layerPath, g)
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(base, &doc); err != nil {
		return nil, nil, nil, err
	}
	var node map[string]rawGrade
	if raw, ok := doc["model_grades"]; ok {
		_ = json.Unmarshal(raw, &node)
	}
	// The engines stay raw, so a field a newer release wrote survives; the
	// typed catalog is only what the name and strength checks read.
	rawEngines := map[string]json.RawMessage{}
	if raw, ok := doc["engines"]; ok {
		if err := json.Unmarshal(raw, &rawEngines); err != nil {
			return nil, nil, nil, err
		}
	}
	catalog := config.Engines{}
	for name, raw := range rawEngines {
		var e config.Engine
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, nil, nil, err
		}
		catalog[name] = e
	}
	for _, ge := range gradeEngines {
		f, inFile := file[ge.grade]
		n, onNode := node[ge.grade]
		if inFile && f.Model != "" && (!onNode || n.Model != f.Model) {
			if have, ok := catalog[ge.engine]; !ok || !sameGradeEngine(have, f.Model, ge.strength) {
				lines = append(lines, g.named(fmt.Sprintf("grade %s differs from the published one: fugaro engines set %s --craft coder=%s --strength %d", ge.grade, ge.engine, f.Model, ge.strength)))
			}
		}
		if !onNode || n.Model == "" {
			continue
		}
		if n.Access != "" {
			lines = append(lines, fmt.Sprintf("grade %s's access was dropped: route its model with fugaro routing set", ge.grade))
		}
		if have, taken := catalog[ge.engine]; taken {
			if !sameGradeEngine(have, n.Model, ge.strength) {
				lines = append(lines, g.named(fmt.Sprintf("engine %s already exists, so grade %s (%s) was not migrated", ge.engine, ge.grade, n.Model)))
			}
			continue
		}
		e := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: n.Model}}}
		if other := strengthHolder(catalog, ge.strength); other != "" {
			lines = append(lines, g.named(fmt.Sprintf("strength %d is taken by %s: fugaro engines set %s --craft coder=%s --strength N", ge.strength, other, ge.engine, n.Model)))
		} else {
			s := ge.strength
			e.Strength = &s
			lines = append(lines, fmt.Sprintf("grade %s is now engine %s (strength %d)", ge.grade, ge.engine, ge.strength))
		}
		catalog[ge.engine] = e
		if rawEngines[ge.engine], err = json.Marshal(e); err != nil {
			return nil, nil, nil, err
		}
	}
	if _, ok := doc["model_grades"]; !ok {
		return nil, g, lines, nil
	}
	delete(doc, "model_grades")
	if doc["engines"], err = json.Marshal(rawEngines); err != nil {
		return nil, nil, nil, err
	}
	if patched, err = json.Marshal(doc); err != nil {
		return nil, nil, nil, err
	}
	return patched, g, lines, nil
}

// gradesRemain says where a model_grades block that a plain publish would drop
// unmigrated still lives ("" when none does). With no node, only grades that
// would become engines count: `fugaro update` removes no other block before the
// first publish, so refusing on one would strand the operator.
func gradesRemain(lc *localcfg.Config, configPath, layerPath string, node json.RawMessage, exists bool) string {
	if !exists {
		migrated, _, _ := migrateGradesForPublish(lc, configPath, layerPath, nil)
		if firstPublishCarriesGrades(migrated, lc) {
			return "the files"
		}
		return ""
	}
	g := &gradeMigration{}
	fileGrades(configPath, layerPath, g)
	if g.fromLocal || g.fromLayer {
		return "the files"
	}
	var doc struct {
		Grades map[string]json.RawMessage `json:"model_grades"`
	}
	_ = json.Unmarshal(node, &doc)
	if len(doc.Grades) > 0 {
		return "the node"
	}
	return ""
}

// named records a line --json's warnings carry: only the ones that say the
// migration left something unmigrated, never a "now engine" success the
// result would show for a node nothing was published to.
func (g *gradeMigration) named(line string) string {
	g.all = append(g.all, line)
	return line
}

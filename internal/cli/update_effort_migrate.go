package cli

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// levelCraftOfRetiredEffort is the craft whose stage each review level's effort drove
// before a craft carried one.
var levelCraftOfRetiredEffort = map[string]string{"l1": config.CraftReview, "l2": config.CraftSeniorReview, "l3": config.CraftSecurityReview}

// effortMigration is what moving a layer document's level efforts into the
// local config's crafts comes to: the layer without them, the efforts to write
// into the config, and one line per level for the person.
type effortMigration struct {
	layer []byte
	set   map[string]string
	lines []string
}

// migrateLevelEffort takes defaults.agent.levels.lN.effort out of a layer
// document and moves each into crafts.<craft>.effort of lc. A craft that
// already has an effort keeps it, and one a provider serves takes none (T2's
// refusal): the level's value is dropped either way, with a line. nil is a
// document with none to move, or one this edit cannot change safely.
func migrateLevelEffort(doc []byte, lc *localcfg.Config) *effortMigration {
	var v struct {
		Defaults struct {
			Agent struct {
				Levels map[string]map[string]any `yaml:"levels"`
			} `yaml:"agent"`
		} `yaml:"defaults"`
	}
	if yaml.Unmarshal(doc, &v) != nil {
		return nil
	}
	m := &effortMigration{layer: doc, set: map[string]string{}}
	crafts := lc.Crafts
	for _, level := range []string{"l1", "l2", "l3"} {
		block := v.Defaults.Agent.Levels[level]
		effort, ok := block["effort"].(string)
		if !ok {
			continue
		}
		next, err := yamledit.RemoveKeyWithOptions(m.layer, []string{"defaults", "agent", "levels", level, "effort"}, yamledit.RemoveOptions{DropEmptyParents: true})
		if err != nil {
			continue
		}
		m.layer = next
		craft := levelCraftOfRetiredEffort[level]
		c := crafts.Of(craft)
		switch {
		case c.Effort != "":
			m.lines = append(m.lines, fmt.Sprintf("crafts.%s.effort stays %s; the layer's %s effort %s is dropped", craft, c.Effort, level, effort))
		default:
			c.Effort = effort
			if errs, _ := config.CraftEffortProblems(withCraft(config.Crafts{}, craft, c), nil, lc.Providers); len(errs) > 0 {
				m.lines = append(m.lines, fmt.Sprintf("the layer's %s effort %s is dropped: the %s craft takes none", level, effort, craft))
				break
			}
			crafts = withCraft(crafts, craft, c)
			m.set[craft] = effort
			m.lines = append(m.lines, fmt.Sprintf("the layer's %s effort %s moved to crafts.%s.effort in the local config", level, effort, craft))
		}
		if len(block) == 1 {
			m.lines = append(m.lines, fmt.Sprintf("level %s had only an effort: it now follows the rigor mode (set agent.levels.%s.model to pin it)", level, level))
		}
	}
	if len(m.lines) == 0 {
		return nil
	}
	return m
}

// writeCraftEfforts writes the moved efforts into the local config file, in
// place, and into the config the run holds.
func writeCraftEfforts(path string, lc *localcfg.Config, set map[string]string) error {
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return userErr("moving the layer's effort into %s: %v", path, err)
	}
	out := old
	for _, craft := range slices.Sorted(maps.Keys(set)) {
		if out, err = yamledit.SetScalar(out, []string{"crafts", craft, "effort"}, set[craft]); err != nil {
			return userErr("moving the layer's effort into %s: %v", path, err)
		}
	}
	if yamledit.Changed(old, out) {
		if _, err := backupConfigFile(path, time.Now()); err != nil {
			return userErr("backing up %s before moving the layer's effort into it: %v", path, err)
		}
		if err := localcfg.WriteConfigFile(path, out); err != nil {
			return userErr("moving the layer's effort into %s: %v", path, err)
		}
	}
	for craft, effort := range set {
		c := lc.Crafts.Of(craft)
		c.Effort = effort
		lc.Crafts = withCraft(lc.Crafts, craft, c)
	}
	return nil
}

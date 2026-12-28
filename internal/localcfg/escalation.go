package localcfg

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// escalationModeNames is the mode vocabulary as one refusal spells it, from
// the package that owns the order.
func escalationModeNames() string {
	names := make([]string, 0, len(rigor.Rigors))
	for _, m := range rigor.Rigors {
		names = append(names, string(m))
	}
	return strings.Join(names, ", ")
}

// The outer loop's ladder, as the local config holds it
// (docs/outer-loop-escalation/implementation-plan.md E3, spec.md
// "Configuration").
//
// These keys are thresholds, and a threshold is authority rather than
// preference (D2032, F16, G3): they decide when a stalled pull request is
// taken off its normal recipe, what it runs on then, and at what cost it is
// merged under the deterministic gate. So the local config is their only
// store. A repository's `fugaro.yaml` and the project layer refuse the block
// by name — the strict decoders of both documents have no such field — and
// Shared drops it, so a launcher who can write the runs bucket's shared file
// cannot hand every teammate a ladder of their choosing. What the project
// layer may state is a model grade, because a grade is a model choice and not
// a threshold (D2039, E2).
//
// The keys are named for rungs and not for tiers (D2033): `internal/tier`
// already means trivial/small/medium/large, so the spec's `tier2_*`,
// `tier3_*` and `tier2_coder` are `r2_*`, `r3_*` and `r2_coder` here, and the
// reconciliation maps one vocabulary to the other.
//
// The block states an override, never a whole table: the shipped rows are
// escalation.DefaultThresholds, and a key the file writes replaces one figure
// of them.

// DefaultEscalationCriticalPathFactor is the scale an item that blocks other
// work has its time thresholds multiplied by: the spec's "Critical-path PRs
// halve all times". It is stated here rather than read out of
// escalation.DefaultThresholds so the settings registry can cite the constant
// that holds the value a file that sets none gets.
const DefaultEscalationCriticalPathFactor = 0.5

// DefaultEscalationReadyDrafts is whether the orchestrator may ready a stalled
// draft on its own: on (D2046, T3). The owner ruled it on by default, so a
// machine that states nothing readies a stalled draft whose gate passes, and
// a written false in the owner's own file is the way to turn it off.
const DefaultEscalationReadyDrafts = true

// DefaultEscalationEnabled is whether the ladder is on: off (D5444).
const DefaultEscalationEnabled = false

// Escalation is the `escalation:` block. Every field is a pointer for the
// Issues block's reason: a file that writes one key leaves the rest of the
// table the shipped one, and the loader can tell "wrote nothing" from "wrote
// the value the shipped row already carries".
//
// The ranges are validate's (validateEscalation below). Nothing here is a
// figure a run may read a guess out of (G5): a threshold the decision cannot
// compare, a scale of zero and a grade outside the vocabulary are refused
// where the file is loaded, not defaulted at.
type Escalation struct {
	// Enabled is escalation.enabled: whether the orchestrator walks the ladder
	// at all. Off unless written (D5444).
	Enabled *bool `yaml:"enabled,omitempty"`
	// MergeRules is escalation.merge_rules: the merge rules every repository
	// shares (D5463).
	MergeRules []string `yaml:"merge_rules,omitempty"`
	// R2AfterHours is escalation.r2_after_hours: how long an item may wait
	// before rung 2 runs, in every mode. 0 is legal because Hotfix's shipped
	// row is 0 — "straight to Tier 2" — and a person may deliberately put a
	// mode there.
	R2AfterHours *float64 `yaml:"r2_after_hours,omitempty"`
	// R2AfterAttempts is escalation.r2_after_attempts: how many whole runs of
	// the item's normal recipe it spends before rung 2, in every mode. Rung 2
	// comes at the time or the attempt count, whichever is first (F18).
	R2AfterAttempts *int `yaml:"r2_after_attempts,omitempty"`
	// R3AfterHours is escalation.r3_after_hours: the hard ceiling, in every
	// mode. At or past it the ladder merges under the gate rather than
	// launching another pass, so zero is refused rather than read as no
	// ceiling: it would put every item at its ceiling the moment it opened.
	R3AfterHours *float64 `yaml:"r3_after_hours,omitempty"`
	// CriticalPathFactor is escalation.critical_path_factor: the scale every
	// time threshold of an item that blocks other work is multiplied by. The
	// value must be inside (0, 1], which escalation.Thresholds refuses
	// anything outside of anyway.
	CriticalPathFactor *float64 `yaml:"critical_path_factor,omitempty"`
	// CostCeiling is escalation.cost_ceiling: the optional ceiling over the
	// sum of the item's own run records (D2038, G9). It has no default and no
	// "off": a file that writes none gets no cost trigger, and a written zero
	// is refused rather than read as that absence — the value the type gives
	// zero is "no ceiling", so a file saying 0 would say nothing under a word
	// that looks like a figure.
	CostCeiling *float64 `yaml:"cost_ceiling,omitempty"`
	// ReadyDrafts is escalation.ready_drafts: whether the orchestrator may
	// ready a stalled draft itself (D2041, D2046). The only key here that is
	// not a figure, and the only one whose direction is widening rather than
	// tightening — the settings writer refuses turning it on from a coding
	// agent's session for that reason.
	ReadyDrafts *bool `yaml:"ready_drafts,omitempty"`
	// Modes is the per-mode override table: what one rigor mode's row is
	// instead of what the block's scalars above say. The mode is
	// rigor.Parse's to name, so a key outside the vocabulary is a load error
	// rather than a row nothing ever reads.
	Modes map[string]EscalationMode `yaml:"modes,omitempty"`
}

// EscalationMode is one mode's line of the override table: the same four
// figures the block states for every mode, for this one mode.
//
// AtCeiling is deliberately not here. It is the spec's "At ceiling" column —
// who is told and who must approve — and it is a decision about a person
// rather than a threshold a project tunes (D2030, F3): the shipped rows keep
// it.
type EscalationMode struct {
	R2AfterHours    *float64 `yaml:"r2_after_hours,omitempty"`
	R2AfterAttempts *int     `yaml:"r2_after_attempts,omitempty"`
	R3AfterHours    *float64 `yaml:"r3_after_hours,omitempty"`
}

// validateEscalation holds the block's keys to the ranges the decision reads.
//
// The reading is the fail-closed one throughout (G5): a figure this code
// cannot compare, a scale that means either no scaling or a threshold of zero,
// and a grade outside the vocabulary are refused here, so no run meets one and
// has to choose between guessing and stopping mid-ladder.
func (c *Config) validateEscalation(bad func(string, ...any)) {
	e := c.Escalation
	if e == nil {
		return
	}
	for _, p := range config.CheckMergeRules("escalation.merge_rules", e.MergeRules) {
		bad("%s", p.String())
	}
	if v := e.R2AfterHours; v != nil && *v < 0 {
		bad("escalation.r2_after_hours %v must be zero or more hours", *v)
	}
	if v := e.R2AfterAttempts; v != nil && *v < 0 {
		bad("escalation.r2_after_attempts %d must be zero or more runs", *v)
	}
	if v := e.R3AfterHours; v != nil && *v <= 0 {
		bad("escalation.r3_after_hours %v must be more than zero hours: it is the ceiling the ladder merges at, and zero would be every item's ceiling from the moment it opened", *v)
	}
	if v := e.CriticalPathFactor; v != nil && (*v <= 0 || *v > 1) {
		bad("escalation.critical_path_factor %v must be more than 0 and at most 1: it scales every time threshold of a critical-path item, and a scale outside that range is either no scaling at all or a threshold of zero", *v)
	}
	if v := e.CostCeiling; v != nil && *v <= 0 {
		bad("escalation.cost_ceiling %v must be more than zero: a file that sets none has no cost trigger, and a written zero would be that absence stated as a figure", *v)
	}
	for _, name := range slices.Sorted(maps.Keys(e.Modes)) {
		if _, ok := rigor.Parse(name); !ok {
			bad("escalation.modes.%s is not a rigor mode (%s)", name, escalationModeNames())
			continue
		}
		row := e.Modes[name]
		if v := row.R2AfterHours; v != nil && *v < 0 {
			bad("escalation.modes.%s.r2_after_hours %v must be zero or more hours", name, *v)
		}
		if v := row.R2AfterAttempts; v != nil && *v < 0 {
			bad("escalation.modes.%s.r2_after_attempts %d must be zero or more runs", name, *v)
		}
		if v := row.R3AfterHours; v != nil && *v <= 0 {
			bad("escalation.modes.%s.r3_after_hours %v must be more than zero hours: it is the ceiling the ladder merges at, and zero would be every item's ceiling from the moment it opened", name, *v)
		}
	}
}

// EscalationThresholds is the ladder's table for this config: the shipped rows
// (escalation.DefaultThresholds) with this file's keys laid over them — the
// block's scalars first, because they are every mode's, and a mode's own
// members after them, because they are that mode's alone.
//
// It answers the shipped table for a file that states no block at all, which
// is the one place the ladder defaults rather than refuses: a threshold the
// owner never chose is the spec's own, where a grade nobody chose refuses and
// asks (G5).
func (c *Config) EscalationThresholds() escalation.Thresholds {
	t := escalation.DefaultThresholds()
	e := c.Escalation
	if e == nil {
		return t
	}
	if v := e.CriticalPathFactor; v != nil {
		t.CriticalPathFactor = *v
	}
	if v := e.CostCeiling; v != nil {
		t.CostCeiling = *v
	}
	for mode, row := range t.Rows {
		if v := e.R2AfterHours; v != nil {
			row.R2Hours = *v
		}
		if v := e.R2AfterAttempts; v != nil {
			row.RunsBeforeR2 = *v
		}
		if v := e.R3AfterHours; v != nil {
			row.CeilingHours = *v
		}
		if own, ok := e.Modes[string(mode)]; ok {
			if v := own.R2AfterHours; v != nil {
				row.R2Hours = *v
			}
			if v := own.R2AfterAttempts; v != nil {
				row.RunsBeforeR2 = *v
			}
			if v := own.R3AfterHours; v != nil {
				row.CeilingHours = *v
			}
		}
		t.Rows[mode] = row
	}
	return t
}

// EscalationReadyDrafts is escalation.ready_drafts: whether the orchestrator
// may ready a stalled draft itself, and DefaultEscalationReadyDrafts when the
// file sets no block.
func (c *Config) EscalationReadyDrafts() bool {
	if c.Escalation == nil || c.Escalation.ReadyDrafts == nil {
		return DefaultEscalationReadyDrafts
	}
	return *c.Escalation.ReadyDrafts
}

// EscalationEnabled is escalation.enabled, DefaultEscalationEnabled when the
// file does not say.
func (c *Config) EscalationEnabled() bool {
	if c.Escalation == nil || c.Escalation.Enabled == nil {
		return DefaultEscalationEnabled
	}
	return *c.Escalation.Enabled
}

// EscalationMergeRules is escalation.merge_rules, nil when the file states none.
func (c *Config) EscalationMergeRules() []string {
	if c.Escalation == nil {
		return nil
	}
	return c.Escalation.MergeRules
}

// foldRetiredEscalation drops escalation.r2_coder, escalation.merge_judge and
// every mode's r2_coder before the strict decode (docs/grade-engines D4577):
// rung 2 picks an engine by strength, so a file that still writes one loads
// and Warnings says so once. A document that is not the YAML this expects is
// returned as it came, for the typed decode to report; err is a key whose
// alias the rest of the file uses and the fold cannot write out.
func foldRetiredEscalation(data []byte) ([]byte, bool, error) {
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil || root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return data, false, nil
	}
	esc := mappingValue(root.Content[0], "escalation")
	if esc == nil || esc.Kind != yaml.MappingNode {
		return data, false, nil
	}
	dropped, err := dropMappingKeys(root.Content[0], esc, "r2_coder", "merge_judge")
	if modes := mappingValue(esc, "modes"); err == nil && modes != nil && modes.Kind == yaml.MappingNode {
		for i := 1; i < len(modes.Content) && err == nil; i += 2 {
			if m := modes.Content[i]; m.Kind == yaml.MappingNode {
				var d bool
				d, err = dropMappingKeys(root.Content[0], m, "r2_coder")
				dropped = dropped || d
			}
		}
	}
	if err != nil {
		return data, false, aliasRefusal("escalation", err)
	}
	if !dropped {
		return data, false, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return data, false, nil
	}
	return out, true, nil
}

// aliasRefusal is a fold's refusal of an alias into the block at key that
// the rest of the file uses and that cannot be written out (a cycle, a bomb).
func aliasRefusal(key string, err error) error {
	return fmt.Errorf("%s holds a cyclic or oversized YAML alias the file uses: write the values out (%w)", key, err)
}

// foldRetiredGrades takes the top-level model_grades block out of data before
// the strict decode and hands it back, so Marshal can keep it (D4577); err is
// as foldRetiredEscalation's.
func foldRetiredGrades(data []byte) ([]byte, *yaml.Node, error) {
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil || root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return data, nil, nil
	}
	block := mappingValue(root.Content[0], "model_grades")
	if block == nil {
		return data, nil, nil
	}
	dropped, err := dropMappingKeys(root.Content[0], root.Content[0], "model_grades")
	if err != nil {
		return data, nil, aliasRefusal("model_grades", err)
	}
	if !dropped {
		return data, nil, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return data, nil, nil
	}
	return out, block, nil
}

// dropMappingKeys removes keys from the mapping m, reporting whether any was
// there. An alias elsewhere in root to an anchor inside a dropped value is
// replaced by a copy first, so the rest of the document still decodes; one
// that cannot be (a cycle, a bomb) is an error, and root is then unusable.
// root's aliases are walked before any is inlined: a cycle or an expansion
// past the budget is refused before a copy is made. The walk, not a yaml.v3
// decode into `any`, which checks every pair of a mapping's keys and panics on
// a list used as a merged key.
func dropMappingKeys(root, m *yaml.Node, keys ...string) (bool, error) {
	dropped := false
	walked := false
	for i := 0; i+1 < len(m.Content); {
		if k := m.Content[i]; k.Kind == yaml.ScalarNode && slices.Contains(keys, k.Value) {
			if !walked {
				if err := yamledit.CheckAliases(root, yamledit.MaxExpandedNodes); err != nil {
					return false, err
				}
				walked = true
			}
			if err := yamledit.InlineAliasesInto(root, m.Content[i+1]); err != nil {
				return false, err
			}
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			dropped = true
			continue
		}
		i += 2
	}
	return dropped, nil
}

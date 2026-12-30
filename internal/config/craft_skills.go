package config

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"gopkg.in/yaml.v3"
)

// A craft's skills are the names Claude Code lists for the checkout, loaded by
// the stages that craft runs (docs/craft-skills). The key is
// `agent.crafts.<craft>.skills`, in a repository's fugaro.yaml and in the
// project layer's `defaults.agent.crafts.<craft>.skills`.

// skillNameRE is the shape one skill's name is held to (R2): the name Claude
// Code lists, `name` or `plugin:name`. It admits only letters, digits, '.',
// '_' and '-' — so a name is safe to print back in a log line and in the pull
// request's own sentence — and bounds each half at 64 characters.
var skillNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}(:[A-Za-z0-9][A-Za-z0-9._-]{0,63})?$`)

// MaxCraftSkills is how many skills one file's list may name, and how many a
// joined list may hold (R2): a stage told to load a longer list would spend its
// first turns on skills and little else.
const MaxCraftSkills = 10

// craftSkillNotRead is R2's refusal of a skill list on the two crafts that make
// one narrow call: the merge judge's one verdict, the test selector's one pick.
const craftSkillNotRead = "is not read: this craft makes one narrow call"

// noSkills is a list a file wrote empty: it adds nothing, but the crafts and
// the document that refuse the key refuse it too.
const noSkills SkillList = "[]"

// SkillList is an ordered list of skill names, "" for none. It is a string,
// the list's own JSON, so that Craft and Crafts stay comparable with == — the
// same reason ModelList is one.
type SkillList string

// NewSkillList is the list of names, each kept once at its first place: a list
// that names one skill twice names it once (R2), whether the repeat is inside
// one file's list or across the two the join puts together.
func NewSkillList(names ...string) SkillList {
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		return ""
	}
	b, _ := json.Marshal(out)
	return SkillList(b)
}

// Names is the list's skills in order, nil for none.
func (l SkillList) Names() []string {
	var names []string
	_ = json.Unmarshal([]byte(l), &names)
	return names
}

func (l SkillList) MarshalYAML() (any, error) { return l.Names(), nil }

func (l *SkillList) UnmarshalYAML(n *yaml.Node) error {
	var names []string
	if err := n.Decode(&names); err != nil {
		return err
	}
	if *l = NewSkillList(names...); *l == "" {
		*l = noSkills
	}
	return nil
}

func (l SkillList) MarshalJSON() ([]byte, error) { return json.Marshal(l.Names()) }

func (l *SkillList) UnmarshalJSON(data []byte) error {
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		return err
	}
	*l = NewSkillList(names...)
	return nil
}

// readsNoSkills is whether the craft refuses the key, an empty list included.
func readsNoSkills(name string) bool {
	return name == CraftMergeJudge || name == CraftTestSelector
}

// craftSkillsOf is the skill lists a block of crafts holds, by craft name: nil
// for a block that names none. An empty list counts only on a craft that
// refuses the key.
func craftSkillsOf(c Crafts) map[string][]string {
	var out map[string][]string
	for _, name := range CraftNames {
		list := c.Of(name).Skills
		if names := list.Names(); len(names) > 0 || list != "" && readsNoSkills(name) {
			if out == nil {
				out = map[string][]string{}
			}
			out[name] = names
		}
	}
	return out
}

// setCraftSkills writes l on the craft name, for the readers that put the
// joined list back where a person looks for it.
func setCraftSkills(c *Crafts, name string, l SkillList) {
	switch name {
	case CraftCoder:
		c.Coder.Skills = l
	case CraftReview:
		c.Review.Skills = l
	case CraftSeniorReview:
		c.SeniorReview.Skills = l
	case CraftSecurityReview:
		c.SecurityReview.Skills = l
	case CraftMergeJudge:
		c.MergeJudge.Skills = l
	case CraftTestSelector:
		c.TestSelector.Skills = l
	}
}

// liftCraftSkills moves every craft's skill list out of the craft into
// Agent.CraftSkills (R1): a craft is the type four documents share, and many
// readers take any craft unequal to Craft{} as one that sets a model or an
// access, so a list left on it could be honoured where it means nothing. The
// map is what the runner reads and what the join writes into; the craft is
// left as if the key had never been written.
func (c *Config) liftCraftSkills() {
	skills := craftSkillsOf(c.Agent.Crafts)
	for _, name := range CraftNames {
		setCraftSkills(&c.Agent.Crafts, name, "")
	}
	if len(skills) > 0 {
		c.Agent.CraftSkills = skills
	}
}

// WithSkills is c with each craft's joined skill list written back on it. R1's
// readers that render a resolved config as YAML — `fugaro config show` and the
// troubleshoot bundle — print the list where a person looks for it (F13),
// under `agent.crafts.<craft>.skills`, and Agent.CraftSkills is `yaml:"-"`.
func (c Crafts) WithSkills(skills map[string][]string) Crafts {
	for _, name := range CraftNames {
		if names := skills[name]; len(names) > 0 {
			setCraftSkills(&c, name, NewSkillList(names...))
		}
	}
	return c
}

// CraftSkillProblems reports every rule one document's own skill lists break
// (R2): the two crafts that make one narrow call refuse the key, a list names
// at most MaxCraftSkills, and every name matches skillNameRE. prefix is the
// key's own — "agent.crafts" for a fugaro.yaml, "defaults.agent.crafts" for the
// project layer — so the refusal names the line the author wrote.
func CraftSkillProblems(prefix string, skills map[string][]string) []Problem {
	var ps []Problem
	for _, name := range sortedKeys(skills) {
		names := skills[name]
		at := prefix + "." + name + ".skills"
		if readsNoSkills(name) {
			ps = append(ps, Problem{Path: at, Message: craftSkillNotRead})
			continue
		}
		if len(names) > MaxCraftSkills {
			ps = append(ps, Problem{Path: at, Message: fmt.Sprintf("names %d skills, and one file names at most %d", len(names), MaxCraftSkills)})
		}
		for i, n := range names {
			if !skillNameRE.MatchString(n) {
				ps = append(ps, Problem{Path: fmt.Sprintf("%s[%d]", at, i), Message: fmt.Sprintf("must match %s", skillNameRE)})
			}
		}
	}
	return ps
}

// LocalCraftSkills reports every craft of the local config that writes a skill
// list, its craft and its engines' crafts alike: the key is the project layer's
// and the repository's (R1, A2), so the local config refuses it rather than
// drop it in silence.
func LocalCraftSkills(crafts Crafts, engines Engines) []Problem {
	var ps []Problem
	eachCraft(&crafts, engines, func(path string, cr *Craft) {
		if cr.Skills == "" {
			return
		}
		ps = append(ps, Problem{Path: path + ".skills", Message: "is not read here: skills are the project layer's and the repository's (agent.crafts.<craft>.skills)"})
	})
	return ps
}

// craftSkillTree is the skill lists one tree's agent.crafts blocks write, by
// craft name. The join reads the trees the merge works on rather than the
// crafts it produced (F8): a list replaces a list whole, so the resolved
// config carries only one of the two, and a repository's `skills: []` has to
// add nothing without removing the project's.
func craftSkillTree(tree map[string]any) map[string][]string {
	agent, _ := tree["agent"].(map[string]any)
	crafts, _ := agent["crafts"].(map[string]any)
	var out map[string][]string
	for name, v := range crafts {
		c, ok := v.(map[string]any)
		if !ok {
			continue
		}
		n, ok := c["skills"].(*yaml.Node)
		if !ok || n.Kind != yaml.SequenceNode {
			continue
		}
		var names []string
		if n.Decode(&names) != nil {
			continue
		}
		if names = NewSkillList(names...).Names(); len(names) > 0 || readsNoSkills(name) {
			if out == nil {
				out = map[string][]string{}
			}
			out[name] = names
		}
	}
	return out
}

// layerCraftSkillProblems is CraftSkillProblems for the project layer, asked
// before its scope check: the two crafts that make one narrow call have no
// scope row, so the scope check would report their lists as keys the layer does
// not know rather than in R2's words. Their keys are cut from the tree first,
// the way dropCraftKeys cuts the local config's own (defaults.agent.crafts).
func layerCraftSkillProblems(d map[string]any) []Problem {
	skills := craftSkillTree(d)
	ps := CraftSkillProblems("defaults.agent.crafts", skills)
	agent, _ := d["agent"].(map[string]any)
	crafts, _ := agent["crafts"].(map[string]any)
	for _, name := range []string{CraftMergeJudge, CraftTestSelector} {
		if _, wrote := skills[name]; !wrote {
			continue
		}
		if c, ok := crafts[name].(map[string]any); ok {
			delete(c, "skills")
		}
	}
	return ps
}

// tightenCraftSkills joins each craft's lists, the project's first and the
// repository's after it with each name kept once (R2), and leaves the result in
// c.Agent.CraftSkills. It runs over the resolved config, after Validate, as
// tightenFocus does: the per-file rules were judged where each file was
// written, and the join is neither file's own — a repository's `skills: []`
// adds nothing and removes nothing, so the project's list stands.
//
// A joined list over MaxCraftSkills is refused here rather than at either file,
// and the sentence names both files' counts, because neither file's list is
// over the bound on its own.
func tightenCraftSkills(c *Config, repo, layer map[string]any) []Problem {
	proj, rep := craftSkillTree(layer), craftSkillTree(repo)
	var ps []Problem
	joined := map[string][]string{}
	for _, name := range CraftNames {
		p, r := proj[name], rep[name]
		if len(p) == 0 && len(r) == 0 {
			continue
		}
		list := NewSkillList(slices.Concat(p, r)...).Names()
		if len(list) > MaxCraftSkills {
			ps = append(ps, Problem{Path: "agent.crafts." + name + ".skills", Message: fmt.Sprintf("names %d skills once the project's %d and the repository's %d are joined, and a joined list holds at most %d", len(list), len(p), len(r), MaxCraftSkills)})
		}
		joined[name] = list
	}
	if len(joined) > 0 {
		c.Agent.CraftSkills = joined
	}
	return ps
}

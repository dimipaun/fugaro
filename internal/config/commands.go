package config

import (
	"fmt"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// commands.go is a workflow's commands: block at fugaro.yaml version 2
// (docs/command-lists): each of the six commands is a list of lines run in
// sequence, stopping at the first failure, where version 1 wrote one string.
// The two versions read the same field — the joined text (F6) — so every reader
// below this decoder is unchanged, and the join is R1's. preflight is the
// exception: it stays a list (docs/preflight/spec.md).

// commandKeys are the keys of a commands: block whose value is a command: a
// string at version 1, a list of lines at version 2 (R2). preflight is version
// 2 only.
var commandKeys = map[string]bool{
	"build": true, "test": true, "lint": true, "fix": true, "render": true, "probe": true,
	"preflight": true,
}

// commandsKeys is every key the block accepts: the commands, and the two
// keys whose shapes did not change (rerun_failed, reports). UnmarshalYAML
// refuses the rest by hand, because a type with an unmarshaler opts out of the
// strict decoder's KnownFields (R2, Rigor's precedent).
var commandsKeys = map[string]bool{
	"build": true, "test": true, "lint": true, "fix": true, "render": true, "probe": true,
	"preflight": true, "rerun_failed": true, "reports": true,
}

// commandsType and rerunFailedType are the blocks' own type names, for the
// unknown-field refusals below: UnmarshalYAML builds the message yaml.v3's
// strict mode would have built.
var (
	commandsType    = reflect.TypeOf(Commands{})
	rerunFailedType = reflect.TypeOf(RerunFailed{})
)

// commandValue is one command as written: a string (one item) or a list of
// items. Its own unmarshaler lets yaml.v3 keep its merge-key and alias handling
// for the block, which a hand walk of the raw nodes would lose.
type commandValue struct {
	items []string
	list  bool
}

func (v *commandValue) UnmarshalYAML(node *yaml.Node) error {
	items, err := commandItems(node)
	if err != nil {
		return err
	}
	v.items, v.list = items, deref(node).Kind == yaml.SequenceNode
	return nil
}

// commandsWire is the commands: block decoded: test takes its raw node, the
// five other commands their items, and the two remaining keys decode as they
// always have. test is a raw node rather than a walk of the block's own
// content so a test: supplied through a YAML merge key (`<<: *anchor`) reaches
// this decoder: node.Decode expands merges into the fields, while a hand walk
// of node.Content would see only the keys the block writes itself.
type commandsWire struct {
	Build       yaml.Node    `yaml:"build"`
	Test        yaml.Node    `yaml:"test"`
	Lint        commandValue `yaml:"lint"`
	Fix         commandValue `yaml:"fix"`
	Render      commandValue `yaml:"render"`
	Probe       commandValue `yaml:"probe"`
	Preflight   commandValue `yaml:"preflight"`
	RerunFailed *RerunFailed `yaml:"rerun_failed"`
	Reports     []string     `yaml:"reports"`
}

// UnmarshalYAML reads a commands: block, joining each command's list into the
// one string the readers below expect (R1, F6). A command is a string at
// version 1 and a list of non-empty items at version 2 (R2); the version rule
// that ties the shape to the file's version is R3's, judged on the file's own
// tree before this decode (commandsTreeProblems), so this decoder accepts both
// shapes and never refuses a list on a version-1 layer it is handed merged
// (F9). test takes one more shape: a list of mappings is a list of shards
// (docs/test-shards, R1), decoded into Shards with Test set to the subshell
// fallback string a reader that never learns shards still runs.
func (c *Commands) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: cannot unmarshal %s into %s", node.Line, node.ShortTag(), commandsType)}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i]
		if k.ShortTag() == "!!merge" {
			continue
		}
		if !commandsKeys[k.Value] {
			return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, commandsType)}}
		}
	}
	// rerun_failed keeps the strict decode its own block had: KnownFields is
	// off for this subtree, so its two keys are checked here.
	if rf := mappingValue(node, "rerun_failed"); rf != nil {
		rf = deref(rf)
		if rf.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(rf.Content); i += 2 {
				if k := rf.Content[i]; k.Value != "command" && k.Value != "each" {
					return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, rerunFailedType)}}
				}
			}
		}
	}
	var w commandsWire
	if err := node.Decode(&w); err != nil {
		return err
	}
	c.RerunFailed, c.Reports = w.RerunFailed, w.Reports
	// Never joined: each item runs as its own `sh -c`.
	c.Preflight = w.Preflight.items
	for _, e := range []struct {
		key string
		v   commandValue
	}{
		{"lint", w.Lint},
		{"fix", w.Fix}, {"render", w.Render}, {"probe", w.Probe},
	} {
		c.setCommand(e.key, joinCommand(e.v.items))
		// A list is kept as written, so the ./script check can read every item
		// (F7). A string is read from the joined field by Items, and a
		// version-1 file leaves this nil, exactly as it read before.
		if e.v.list {
			if c.items == nil {
				c.items = map[string][]string{}
			}
			c.items[e.key] = e.v.items
		}
	}
	// build and test carry one more shape than the other four: a list of
	// shards (docs/test-shards R1, docs/build-shards). A list of lines joins
	// as command-lists joins one, a scalar is the version-1 string, and the
	// version rule that ties a string to version 1 (commandsTreeProblems) is
	// unchanged. The nodes come from the decode above, so a key an anchor
	// supplies through a merge key reaches here like one the block writes.
	for _, e := range []struct {
		key    string
		n      *yaml.Node
		shards *[]Shard
	}{{"build", &w.Build, &c.BuildShards}, {"test", &w.Test, &c.Shards}} {
		if e.n.Kind == 0 {
			continue
		}
		lines, shards, isShardList, err := decodeShardableValue(e.n, e.key)
		if err != nil {
			return err
		}
		if isShardList {
			*e.shards = shards
			c.setCommand(e.key, joinShards(shards))
			continue
		}
		c.setCommand(e.key, joinCommand(lines))
		if deref(e.n).Kind == yaml.SequenceNode {
			if c.items == nil {
				c.items = map[string][]string{}
			}
			c.items[e.key] = lines
		}
	}
	return nil
}

// Items is the command a workflow's key was written as: the list of lines at
// version 2, or the one string at version 1 (R1, F7). It is what the ./script
// check reads, since the joined text's first word is only the first item's.
func (c Commands) Items(key string) []string {
	if key == "preflight" {
		return c.Preflight
	}
	if items, ok := c.items[key]; ok {
		return items
	}
	if s := c.command(key); s != "" {
		return []string{s}
	}
	return nil
}

// command is the joined text of key, or "" for a key this block does not have.
func (c Commands) command(key string) string {
	switch key {
	case "build":
		return c.Build
	case "test":
		return c.Test
	case "lint":
		return c.Lint
	case "fix":
		return c.Fix
	case "render":
		return c.Render
	case "probe":
		return c.Probe
	}
	return ""
}

// setCommand writes key's joined text onto its field.
func (c *Commands) setCommand(key, joined string) {
	switch key {
	case "build":
		c.Build = joined
	case "test":
		c.Test = joined
	case "lint":
		c.Lint = joined
	case "fix":
		c.Fix = joined
	case "render":
		c.Render = joined
	case "probe":
		c.Probe = joined
	}
}

// commandItems reads one command's value: a string is its own one item, a list
// its items, and an empty list or a null has none. An item is non-empty shell
// text (R2); anything else is refused.
func commandItems(value *yaml.Node) ([]string, error) {
	v := deref(value)
	switch v.Kind {
	case yaml.ScalarNode:
		if v.ShortTag() == "!!null" {
			return nil, nil
		}
		var s string
		if err := v.Decode(&s); err != nil {
			return nil, err
		}
		return []string{s}, nil
	case yaml.SequenceNode:
		var out []string
		for _, raw := range v.Content {
			item := deref(raw)
			var s string
			if err := item.Decode(&s); err != nil {
				return nil, err
			}
			if strings.TrimSpace(s) == "" {
				return nil, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: a command item is empty; every item is a line of shell", item.Line)}}
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: a command must be a string or a list of lines", v.Line)}}
	}
}

// joinCommand is R1's join: a one-item list is its item verbatim, so a
// converted file runs exactly as before; a longer list puts each item on its
// own top-level line as `eval '<item>'`, and every item but the last is
// followed by the return check that stops the run at the first failure. The
// form keeps an item's own `set -e`, carries cd, export, functions and set
// across items, and fails only its own item on an unbalanced quote.
func joinCommand(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("eval ")
		b.WriteString(shellQuote(item))
		if i < len(items)-1 {
			b.WriteString("\n__fugaro_rc=$?; [ \"$__fugaro_rc\" -eq 0 ] || exit \"$__fugaro_rc\"")
		}
	}
	return b.String()
}

// shellQuote wraps s in single quotes for the shell, escaping an embedded
// single quote as '\” so the item reaches eval byte for byte.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// commandsTreeProblems is R3's version rule, checked on a repository file's own
// tree before any merge (F9): a version-2 file refuses a string in the six
// command keys, and a version-1 file refuses a list there, naming the version
// that reads it. It walks only the file's own workflows, so a project layer —
// a separately published document with its own version rule (T2) — is never
// judged here.
func commandsTreeProblems(data []byte, version int) []Problem {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return nil
	}
	wfs := mappingValue(doc.Content[0], "workflows")
	if wfs == nil {
		return nil
	}
	if wfs = deref(wfs); wfs.Kind != yaml.MappingNode {
		return nil
	}
	var ps []Problem
	for i := 0; i+1 < len(wfs.Content); i += 2 {
		name, wf := wfs.Content[i], deref(wfs.Content[i+1])
		if wf.Kind != yaml.MappingNode {
			continue
		}
		ps = append(ps, commandShapeProblems("workflows."+showKey(name.Value)+".commands", mappingValue(wf, "commands"), version)...)
		ps = append(ps, cacheWarmShapeProblems("workflows."+showKey(name.Value), wf, version)...)
	}
	return ps
}

// commandShapeProblems is the command-key half of commandsTreeProblems: each
// command key the block writes, judged against the version that reads it.
func commandShapeProblems(path string, cmds *yaml.Node, version int) []Problem {
	if cmds == nil {
		return nil
	}
	if cmds = deref(cmds); cmds.Kind != yaml.MappingNode {
		return nil
	}
	var ps []Problem
	for i := 0; i+1 < len(cmds.Content); i += 2 {
		k := cmds.Content[i]
		if !commandKeys[k.Value] {
			continue
		}
		v := deref(cmds.Content[i+1])
		switch {
		case version < 2 && k.Value == "preflight":
			ps = append(ps, Problem{Path: path + "." + k.Value, Message: "needs version: 2"})
		case version >= 2 && v.Kind == yaml.ScalarNode && v.ShortTag() == "!!str":
			ps = append(ps, Problem{Path: path + "." + k.Value, Message: "must be a list of lines: write " + k.Value + ": [make]"})
		case version < 2 && v.Kind == yaml.SequenceNode:
			ps = append(ps, Problem{Path: path + "." + k.Value, Message: "is a list of lines; write version: 2"})
		}
	}
	return ps
}

// cacheWarmShapeProblems is the same version rule for a cache entry's warm
// under path ("workflows.w" or "templates.p"): a string at version 2 and a list
// at version 1 are refused, as for the six command keys.
func cacheWarmShapeProblems(path string, owner *yaml.Node, version int) []Problem {
	list := mappingValue(owner, "cache")
	if list == nil {
		return nil
	}
	if list = deref(list); list.Kind != yaml.SequenceNode {
		return nil
	}
	var ps []Problem
	for i, raw := range list.Content {
		v := mappingValue(raw, "warm")
		if v == nil {
			continue
		}
		v = deref(v)
		at := fmt.Sprintf("%s.cache[%d].warm", path, i)
		switch {
		case version >= 2 && v.Kind == yaml.ScalarNode && v.ShortTag() == "!!str" && v.Value != "":
			ps = append(ps, Problem{Path: at, Message: "must be a list of lines: write warm: [make]"})
		case version < 2 && v.Kind == yaml.SequenceNode:
			ps = append(ps, Problem{Path: at, Message: "is a list of lines; write version: 2"})
		}
	}
	return ps
}

// mappingValue is the value node a mapping node holds for key, or nil.
func mappingValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil {
		return nil
	}
	if n = deref(n); n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if deref(n.Content[i]).Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

package config

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"
)

// shards.go is a workflow's test written as a list of shards at fugaro.yaml
// version 2 (docs/test-shards/spec.md §1, reconciliation R1): a named command
// run only when its changed paths or launcher variables match. It is one shape
// of the test key; command-lists' list of lines is the other, and a list that
// mixes the two is refused.

// shardNameRE is a shard's name: a short identifier, unique in its workflow.
var shardNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// shardKeys and shardWhenKeys are the keys a shard and its when: block accept,
// refused by hand because Commands has its own unmarshaler and so opts out of
// the strict decoder's KnownFields (the same reason commandsKeys is).
var (
	shardKeys     = map[string]bool{"name": true, "run": true, "when": true, "reports": true, "rerun_failed": true}
	shardWhenKeys = map[string]bool{"changed": true, "env": true}
)

// shardType and shardWhenType are the types' names, for the unknown-field
// refusals: UnmarshalYAML builds the message yaml.v3's strict mode would have.
var (
	shardType     = reflect.TypeOf(Shard{})
	shardWhenType = reflect.TypeOf(ShardWhen{})
)

// Shard is one named test shard (spec §1): a list of lines (Run) run when its
// conditions (When) match, with the shard's own reports and rerun syntax over
// the workflow's. It is the decoded form of one mapping of a version-2 test
// list, and of a layer template's test list of the same shape (T2).
type Shard struct {
	Name        string       `yaml:"name" json:"name"`
	Run         []string     `yaml:"run" json:"run"`
	When        ShardWhen    `yaml:"when,omitempty" json:"when,omitempty"`
	Reports     []string     `yaml:"reports,omitempty" json:"reports,omitempty"`
	RerunFailed *RerunFailed `yaml:"rerun_failed,omitempty" json:"rerun_failed,omitempty"`
}

// ShardWhen is a shard's conditions: changed globs and variable names, each a
// non-empty list when the key is written. A shard with no when: always runs.
type ShardWhen struct {
	Changed []string `yaml:"changed,omitempty" json:"changed,omitempty"`
	Env     []string `yaml:"env,omitempty" json:"env,omitempty"`
}

// decodeShardableValue reads a build: or test: key's value: command-lists' lines, or a list
// of shards (R1). A sequence whose items are mappings is a shard list; one
// whose items are scalars is a line list; a sequence that mixes them is
// refused, since a shard list can hold no bare line. A scalar is the version-1
// string command-lists reads.
func decodeShardableValue(node *yaml.Node, key string) (lines []string, shards []Shard, isShardList bool, err error) {
	if deref(node).Kind != yaml.SequenceNode {
		lines, err = commandItems(node)
		return lines, nil, false, err
	}
	shards, isShardList, err = decodeShardList(deref(node), key)
	if err != nil {
		return nil, nil, false, err
	}
	if isShardList {
		return nil, shards, true, nil
	}
	lines, err = commandItems(node)
	return lines, nil, false, err
}

// decodeShardList reads a test list whose items are mappings (R1): isShardList
// is false when no item is one, so the caller reads the list as lines. A mix
// of the two is the one line naming the key.
func decodeShardList(seq *yaml.Node, key string) (shards []Shard, isShardList bool, err error) {
	found := false
	for _, raw := range seq.Content {
		if deref(raw).Kind == yaml.MappingNode {
			found = true
			break
		}
	}
	if !found {
		return nil, false, nil
	}
	for _, raw := range seq.Content {
		item := deref(raw)
		if item.Kind != yaml.MappingNode {
			return nil, false, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: commands.%s mixes lines and shards; a %s list is all lines or all shards", item.Line, key, key)}}
		}
		s, err := decodeShard(item)
		if err != nil {
			return nil, false, err
		}
		shards = append(shards, s)
	}
	return shards, true, nil
}

// shardWire is a shard mapping decoded: name, reports and rerun_failed decode as
// they always have, and run and when take the raw node their own decoder reads.
// The nodes come from this decode, so a run: or when: an anchor supplies through
// a merge key (`<<: *anchor`) reaches the decoder like one the shard writes
// itself: a hand walk of the mapping's own content sees only its own keys.
type shardWire struct {
	Name        string       `yaml:"name"`
	Run         yaml.Node    `yaml:"run"`
	When        yaml.Node    `yaml:"when"`
	Reports     []string     `yaml:"reports"`
	RerunFailed *RerunFailed `yaml:"rerun_failed"`
}

// decodeShard reads one shard mapping: name, run, when, reports and
// rerun_failed, refusing every other key.
func decodeShard(node *yaml.Node) (Shard, error) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		k := node.Content[i]
		if k.ShortTag() == "!!merge" {
			continue
		}
		if !shardKeys[k.Value] {
			return Shard{}, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, shardType)}}
		}
	}
	var w shardWire
	if err := node.Decode(&w); err != nil {
		return Shard{}, err
	}
	s := Shard{Name: w.Name, Reports: w.Reports, RerunFailed: w.RerunFailed}
	if w.Run.Kind != 0 {
		if r := deref(&w.Run); r.Kind != yaml.SequenceNode && r.ShortTag() != "!!null" {
			return Shard{}, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: a shard's run is a list of lines: write run: [make]", r.Line)}}
		}
		items, err := commandItems(&w.Run)
		if err != nil {
			return Shard{}, err
		}
		s.Run = items
	}
	if w.When.Kind != 0 && deref(&w.When).ShortTag() != "!!null" {
		when, err := decodeShardWhen(&w.When)
		if err != nil {
			return Shard{}, err
		}
		s.When = when
	}
	return s, nil
}

// decodeShardWhen reads a shard's when: block: changed and env, each a list,
// and no other key. An empty list is kept — a non-nil, empty slice — so
// Validate refuses a written-but-empty condition rather than reading it as
// absent.
func decodeShardWhen(node *yaml.Node) (ShardWhen, error) {
	v := deref(node)
	if v.Kind != yaml.MappingNode {
		return ShardWhen{}, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: a shard's when is a mapping of changed and env, or absent", v.Line)}}
	}
	for i := 0; i+1 < len(v.Content); i += 2 {
		k := v.Content[i]
		if k.ShortTag() == "!!merge" {
			continue
		}
		if !shardWhenKeys[k.Value] {
			return ShardWhen{}, &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, shardWhenType)}}
		}
	}
	var w ShardWhen
	if err := v.Decode(&w); err != nil {
		return ShardWhen{}, err
	}
	return w, nil
}

// joinShards is R1's fallback string: every shard's run joined by
// command-lists' join, wrapped in a subshell so one shard's cd or export cannot
// reach the next (F19), and the subshells joined in order by the same join, so
// the string stops at the first shard that fails. A reader that never learns
// shards runs the whole suite. The parenthesis goes on its own line, not beside
// the run: a run's last line may be a trailing comment or a heredoc's body,
// which would swallow a closing parenthesis written on the same line. The body
// opens with a ":" no-op for the same reason at the other end: a run whose only
// line is a comment would leave the subshell an empty compound list, which sh
// refuses, and every shard after it would never run.
func joinShards(shards []Shard) string {
	parts := make([]string, len(shards))
	for i, s := range shards {
		parts[i] = "(\n:\n" + joinCommand(s.Run) + "\n)"
	}
	return joinCommand(parts)
}

// validateBuildShards is validateShards for commands.build, whose shards are
// never read for reports or a rerun (docs/build-shards R3).
func validateBuildShards(p string, shards []Shard) []Problem {
	ps := validateShards(p, shards)
	for i, s := range shards {
		if s.Reports != nil || s.RerunFailed != nil {
			ps = append(ps, Problem{Path: fmt.Sprintf("%s[%d]", p, i), Message: "a build shard takes no reports or rerun_failed"})
		}
	}
	return ps
}

// validateShards reports a shard list's problems, each at p[i].<field>: p is
// the commands.test path of the workflow or layer template the list belongs to.
// The rules are R2's.
func validateShards(p string, shards []Shard) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	seen := map[string]bool{}
	for i, s := range shards {
		sp := fmt.Sprintf("%s[%d]", p, i)
		switch {
		case s.Name == "":
			add(sp+".name", "is required")
		case !shardNameRE.MatchString(s.Name):
			add(sp+".name", "must be 1 to 40 letters, digits, '-' or '_'")
		case seen[s.Name]:
			add(sp+".name", "%s is declared twice; a shard name is unique in its workflow", s.Name)
		}
		seen[s.Name] = true
		switch {
		case len(s.Run) == 0:
			add(sp+".run", "is required: a shard runs at least one line")
		default:
			for j, item := range s.Run {
				if strings.TrimSpace(item) == "" {
					add(fmt.Sprintf("%s.run[%d]", sp, j), "must not be empty: every item is a line of shell")
				}
			}
		}
		if s.When.Changed != nil && len(s.When.Changed) == 0 {
			add(sp+".when.changed", "must list at least one glob")
		}
		for j, g := range s.When.Changed {
			switch {
			case strings.TrimSpace(g) == "":
				add(fmt.Sprintf("%s.when.changed[%d]", sp, j), "must not be empty")
			case !doublestar.ValidatePattern(g):
				add(fmt.Sprintf("%s.when.changed[%d]", sp, j), "is not a valid glob pattern")
			}
		}
		if s.When.Env != nil && len(s.When.Env) == 0 {
			add(sp+".when.env", "must list at least one variable")
		}
		for j, name := range s.When.Env {
			switch {
			case !envNameRE.MatchString(name):
				add(fmt.Sprintf("%s.when.env[%d]", sp, j), "must be an upper-case environment variable name")
			case ShardEnvReserved(name):
				add(fmt.Sprintf("%s.when.env[%d]", sp, j), "%s is reserved: Fugaro sets it, or it changes how a run behaves; rename it", name)
			}
		}
		if rf := s.RerunFailed; rf != nil {
			if strings.TrimSpace(rf.Command) == "" {
				add(sp+".rerun_failed.command", "is required")
			}
			if !strings.Contains(rf.Each, "{id}") {
				add(sp+".rerun_failed.each", "must contain {id}")
			}
		}
	}
	return ps
}

// ShardEnvReserved reports whether name, in any case, may not name a shard's
// when.env variable or a launcher --env variable (D3973 as amended): the
// families config.ReservedEnvPrefixes and the names config.ReservedEnvNames,
// which include FUGARO_*, PATH, HOME and LD_*. A variable Fugaro sets, or one
// that changes how the runner, git, a shell or a runtime behaves, could make a
// shard pass with no test.
func ShardEnvReserved(name string) bool { return ReservedEnv(name) }

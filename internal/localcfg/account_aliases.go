package localcfg

import (
	"bytes"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// claude_account_aliases is retired. A file an earlier release wrote still
// loads with every key naming an alias read as its target, and `fugaro update`
// writes that into the file (RetireAccountAliases).

const aliasesKey = "claude_account_aliases"

// aliasTarget is the account name stands for, or name itself. An account's own
// name always wins over an alias of the same name.
func aliasTarget(aliases map[string]string, accounts map[string]yaml.Node, name string) string {
	target, ok := aliases[name]
	if _, account := accounts[name]; !ok || account {
		return name
	}
	return target
}

type aliasDoc struct {
	Aliases  map[string]string      `yaml:"claude_account_aliases"`
	Accounts map[string]yaml.Node   `yaml:"claude_accounts"`
	Default  string                 `yaml:"default_claude_account"`
	Stages   map[string]StageChoice `yaml:"stages"`
}

// AliasTarget is aliasTarget for the block this config was loaded with.
func (c *Config) AliasTarget(name string) string {
	accounts := map[string]yaml.Node{}
	for account := range c.ClaudeAccounts {
		accounts[account] = yaml.Node{}
	}
	return aliasTarget(c.retiredAliases, accounts, name)
}

// foldAccountAliases resolves the choice keys and drops the block, so no reader
// and no whole write of the config sees an alias.
func (c *Config) foldAccountAliases() {
	c.retiredAliases, c.ClaudeAccountAliases = c.ClaudeAccountAliases, nil
	c.DefaultClaudeAccount = c.AliasTarget(c.DefaultClaudeAccount)
	for stage, choice := range c.ClaudeAccountStages {
		choice.ClaudeAccount = c.AliasTarget(choice.ClaudeAccount)
		c.ClaudeAccountStages[stage] = choice
	}
}

// RetireAccountAliases is data with every key naming an alias rewritten to the
// alias's target and the block removed. data without the block is returned as
// it is. Comments are kept; a shape yamledit cannot splice is rendered again.
func RetireAccountAliases(data []byte) ([]byte, error) {
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(data, &top); err != nil {
		return nil, err
	}
	if _, ok := top[aliasesKey]; !ok {
		return data, nil
	}
	var d aliasDoc
	if err := yaml.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	var edits [][]string
	var values []string
	change := func(was string, path ...string) {
		if to := aliasTarget(d.Aliases, d.Accounts, was); to != was {
			edits, values = append(edits, path), append(values, to)
		}
	}
	change(d.Default, "default_claude_account")
	for _, stage := range slices.Sorted(maps.Keys(d.Stages)) {
		change(d.Stages[stage].ClaudeAccount, "stages", stage, "claude_account")
	}
	out, err := data, error(nil)
	for i, path := range edits {
		if out, err = yamledit.SetScalar(out, path, values[i]); err != nil {
			return renderWithoutAliases(data, edits, values)
		}
	}
	if out, err = yamledit.RemoveKey(out, []string{aliasesKey}); err != nil {
		return renderWithoutAliases(data, edits, values)
	}
	return out, nil
}

// renderWithoutAliases is RetireAccountAliases through the node tree, for flow
// mappings and anchors.
func renderWithoutAliases(data []byte, edits [][]string, values []string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	root, err := yamledit.Expand(&doc, yamledit.MaxInlinedNodes)
	if err != nil {
		return nil, err
	}
	m := root.Content[0]
	for i, path := range edits {
		n := m
		for _, key := range path {
			n = mappingValue(n, key)
			if n == nil {
				return nil, yamledit.ErrUnreadable
			}
		}
		n.Value = values[i]
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == aliasesKey {
			m.Content = slices.Delete(m.Content, i, i+2)
			break
		}
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

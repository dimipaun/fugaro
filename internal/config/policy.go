package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/dimipaun/fugaro/internal/policy"
	"gopkg.in/yaml.v3"
)

// Policy is the cost and model policy a fugaro.yaml sets: the budget: block,
// agent.max_run_tokens, agent.max_output_tokens, and the governance: block. A
// zero field sets nothing (0 is "no value", not "no cap"), so a file without
// these keys is the zero Policy.
type Policy struct {
	Mode            string
	PerRunUSD       float64
	PerDayUSD       float64
	MaxRunTokens    int64
	MaxOutputTokens RoleTokens
	AllowedModels   []string
	// Governance is the file's governance: block (T7.1). It is read here with
	// the rest of the policy because it is one: a layer of the merge, and the
	// one a launcher reads a default branch's file for. A file that writes no
	// block is the zero policy.Governance, which sets no limit.
	Governance policy.Governance
}

// PolicyOf reads only the policy keys of a fugaro.yaml: unknown keys
// elsewhere and invalid values outside the policy are ignored, as ProjectOf
// does. The policy blocks themselves are strict: budget:, governance: and
// the agent: block (whose unknown keys are refused, so a misspelt
// max_run_tokens can't pass for "no limit") are checked for unknown keys, and
// the policy values are validated. An error means the file's policy is
// unusable.
func PolicyOf(data []byte) (Policy, error) {
	var root yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(data)).Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return Policy{}, nil
		}
		return Policy{}, fmt.Errorf("policy: %w", err)
	}
	var budgetNode, agentNode, governanceNode *yaml.Node
	if len(root.Content) == 1 && isNull(root.Content[0]) {
		return Policy{}, nil
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		// A scalar or list root is no config; reading it as "no policy"
		// would hide a broken default-branch file.
		return Policy{}, fmt.Errorf("policy: the file must be a mapping")
	}
	{
		m := root.Content[0]
		for i := 0; i+1 < len(m.Content); i += 2 {
			k, v := m.Content[i].Value, m.Content[i+1]
			if k == "<<" {
				return Policy{}, fmt.Errorf("policy: a top-level merge key (<<) is not supported: write budget:, governance: and agent: out")
			}
			if lk := strings.ToLower(k); (lk == "budget" || lk == "agent" || lk == "governance") && k != lk {
				return Policy{}, fmt.Errorf("policy: %q: the key must be spelt %q", k, lk)
			}
			switch k {
			case "budget", "agent", "governance":
				dst := &budgetNode
				if k == "agent" {
					dst = &agentNode
				}
				if k == "governance" {
					dst = &governanceNode
				}
				if *dst != nil {
					return Policy{}, fmt.Errorf("policy: %s: the key is defined twice", k)
				}
				*dst = v
			}
		}
	}

	// The policy blocks are strict: a misspelt key is an error, never "no
	// policy". Everything else in the file is the file's own business.
	var budget *Budget
	if budgetNode != nil && !isNull(budgetNode) {
		if budgetNode.Kind != yaml.MappingNode {
			return Policy{}, fmt.Errorf("policy: budget: must be a mapping")
		}
		budget = &Budget{}
		if err := strictDecode(budgetNode, budget); err != nil {
			return Policy{}, fmt.Errorf("policy: budget: %w", err)
		}
	}
	var a Agent
	if agentNode != nil && !isNull(agentNode) {
		if agentNode.Kind != yaml.MappingNode {
			return Policy{}, fmt.Errorf("policy: agent: must be a mapping")
		}
		// The retired agent auth key goes before the strict decode (RA20): the
		// field is gone, and the runner reads the default branch's file here,
		// so a repository the migration has not yet rewritten would be refused
		// for a key no release honours as an unknown one instead of being read
		// as the file it is.
		agentNode, _ = dropRetiredAuthNode(agentNode)
		// Only unknown keys are refused here: values of the agent's other
		// keys are not the policy's to judge.
		if err := strictDecode(agentNode, &a); err != nil {
			var te *yaml.TypeError
			if !errors.As(err, &te) {
				return Policy{}, fmt.Errorf("policy: agent: %w", err)
			}
			for _, m := range te.Errors {
				if strings.Contains(m, "not found in type") {
					return Policy{}, fmt.Errorf("policy: agent: %s", m)
				}
			}
		}
		// Re-read the two policy keys alone, so a bad value elsewhere in
		// agent: can't leak into them.
		a = Agent{}
		var only struct {
			MaxRunTokens    int64      `yaml:"max_run_tokens"`
			MaxOutputTokens RoleTokens `yaml:"max_output_tokens"`
		}
		if err := agentNode.Decode(&only); err != nil {
			return Policy{}, fmt.Errorf("policy: agent: %w", err)
		}
		a.MaxRunTokens, a.MaxOutputTokens = only.MaxRunTokens, only.MaxOutputTokens
	}

	// The governance block is strict for the same reason budget: is: a
	// misspelt stage key would otherwise read as "no limit on that stage".
	var gov *Governance
	if governanceNode != nil && !isNull(governanceNode) {
		if governanceNode.Kind != yaml.MappingNode {
			return Policy{}, fmt.Errorf("policy: governance: must be a mapping")
		}
		gov = &Governance{}
		if err := strictDecode(governanceNode, gov); err != nil {
			return Policy{}, fmt.Errorf("policy: governance: %w", err)
		}
	}

	ps := append(validateBudget(budget), validateAgentTokens(a)...)
	ps = append(ps, validateGovernance("governance", gov)...)
	if len(ps) > 0 {
		msgs := make([]string, len(ps))
		for i, p := range ps {
			msgs[i] = p.String()
		}
		return Policy{}, fmt.Errorf("policy: %s", strings.Join(msgs, "; "))
	}
	p := Policy{MaxRunTokens: a.MaxRunTokens, MaxOutputTokens: a.MaxOutputTokens, Governance: gov.Policy()}
	if b := budget; b != nil {
		p.Mode, p.PerRunUSD, p.PerDayUSD, p.AllowedModels = b.Mode, b.PerRunUSD, b.PerDayUSD, b.AllowedModels
	}
	return p, nil
}

func isNull(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.Tag == "!!null" }

// strictDecode decodes n into v, refusing keys v doesn't have.
func strictDecode(n *yaml.Node, v any) error {
	b, err := yaml.Marshal(expandAliases(n, 0))
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// expandAliases copies n with every alias replaced by what it points at, so
// the copy stands alone: re-marshalling a block that uses an anchor defined
// elsewhere in the file would otherwise fail with "unknown anchor".
func expandAliases(n *yaml.Node, depth int) *yaml.Node {
	if n == nil || depth > 64 {
		return n
	}
	if n.Kind == yaml.AliasNode {
		return expandAliases(n.Alias, depth+1)
	}
	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, ch := range n.Content {
		c.Content[i] = expandAliases(ch, depth+1)
	}
	return &c
}

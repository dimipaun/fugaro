package localcfg

import (
	"bytes"
	"fmt"

	"gopkg.in/yaml.v3"
)

const (
	credentialsServiceKey = "credentials_service"
	repoClaimKey          = "repo_claim_deployed_at"
)

// parseMapping reads a config document into its root mapping. An empty
// document is an empty mapping, so a missing local file joins like a blank one.
func parseMapping(doc []byte, what string) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		return nil, fmt.Errorf("%s does not read as YAML: %v", what, err)
	}
	if len(root.Content) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	m := root.Content[0]
	if m.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s is not a mapping of keys", what)
	}
	return m, nil
}

func renderMapping(m *yaml.Node, step int) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(step)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pairIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func newMapping(pairs ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: pairs}
}

// SplitLocal moves every top-level key isLocal accepts, and the one local
// sub-field of credentials_service, out of doc into the local half. A document
// with nothing to move comes back as it was, byte for byte, and local is nil.
// A value the local file already holds wins in JoinLocal, which the writer
// reads through first, so the split never sees two of them.
func SplitLocal(doc []byte, isLocal func(string) bool) (project, local []byte, err error) {
	m, err := parseMapping(doc, "the config")
	if err != nil {
		return nil, nil, err
	}
	var kept, moved []*yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		switch {
		case isLocal(k.Value):
			moved = append(moved, k, v)
		case k.Value == credentialsServiceKey && v.Kind == yaml.MappingNode && pairIndex(v, repoClaimKey) >= 0:
			j := pairIndex(v, repoClaimKey)
			moved = append(moved, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k.Value}, newMapping(v.Content[j], v.Content[j+1]))
			v.Content = append(v.Content[:j:j], v.Content[j+2:]...)
			if len(v.Content) > 0 {
				kept = append(kept, k, v)
			}
		default:
			kept = append(kept, k, v)
		}
	}
	if len(moved) == 0 {
		return doc, nil, nil
	}
	step := indentUnit(m)
	m.Content = kept
	if project, err = renderMapping(m, step); err != nil {
		return nil, nil, err
	}
	if len(kept) == 0 {
		project = nil
	}
	local, err = renderMapping(newMapping(moved...), step)
	return project, local, err
}

// JoinLocal overlays the local half on the project half. The local half is a
// file this binary owns, so a key it has no business holding is refused by
// name rather than overlaid: it would otherwise stand in for the shared value.
// A local key the project half also carries (a file from before the split)
// takes the local value.
func JoinLocal(project, local []byte, isLocal func(string) bool) ([]byte, error) {
	l, err := parseMapping(local, "the local config")
	if err != nil {
		return nil, err
	}
	if len(l.Content) == 0 {
		return project, nil
	}
	for i := 0; i+1 < len(l.Content); i += 2 {
		k, v := l.Content[i], l.Content[i+1]
		if k.Value == credentialsServiceKey {
			if v.Kind != yaml.MappingNode || len(v.Content) != 2 || v.Content[0].Value != repoClaimKey {
				return nil, fmt.Errorf("the local config may hold only %s.%s of %s", credentialsServiceKey, repoClaimKey, credentialsServiceKey)
			}
			continue
		}
		if !isLocal(k.Value) {
			return nil, fmt.Errorf("the local config holds %q, a project key: it belongs in the project file", k.Value)
		}
	}
	p, err := parseMapping(project, "the project config")
	if err != nil {
		return nil, err
	}
	step := indentUnit(p)
	if len(p.Content) == 0 {
		step = indentUnit(l)
	}
	for i := 0; i+1 < len(l.Content); i += 2 {
		k, v := l.Content[i], l.Content[i+1]
		j := pairIndex(p, k.Value)
		switch {
		case j < 0:
			p.Content = append(p.Content, k, v)
		case k.Value == credentialsServiceKey && p.Content[j+1].Kind == yaml.MappingNode:
			cs := p.Content[j+1]
			if c := pairIndex(cs, repoClaimKey); c >= 0 {
				cs.Content[c+1] = v.Content[1]
			} else {
				cs.Content = append(cs.Content, v.Content...)
			}
		default:
			p.Content[j+1] = v
		}
	}
	return renderMapping(p, step)
}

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

// cutPairs is doc without the top-level pairs whose key index drop holds, cut
// by their lines so every other byte stays as written: a file a person keeps
// is not respelt by a write that moves or drops a key (D4483). ok is false
// when the lines cannot be told apart (a flow mapping, an indented root).
func cutPairs(doc []byte, m *yaml.Node, drop map[int]bool) (out []byte, ok bool) {
	if len(drop) == 0 {
		return doc, true
	}
	if m.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	lines := bytes.SplitAfter(doc, []byte("\n"))
	cut := make([]bool, len(lines))
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !drop[i] {
			continue
		}
		k := m.Content[i]
		if k.Column != 1 || k.Line < 1 || k.Line > len(lines) {
			return nil, false
		}
		start, end := k.Line-1, len(lines)
		if i+2 < len(m.Content) {
			end = m.Content[i+2].Line - 1
		}
		// Blank and comment lines before the next key are that key's.
		for end > start+1 && isTrivia(lines[end-1]) {
			end--
		}
		// A comment right above the key is its own and leaves with it.
		for start > 0 && isComment(lines[start-1]) {
			start--
		}
		for j := start; j < end; j++ {
			cut[j] = true
		}
	}
	var buf bytes.Buffer
	for j, l := range lines {
		if !cut[j] {
			buf.Write(l)
		}
	}
	return buf.Bytes(), true
}

func isComment(line []byte) bool { return bytes.HasPrefix(line, []byte("#")) }

func isTrivia(line []byte) bool {
	t := bytes.TrimSpace(line)
	return len(t) == 0 || t[0] == '#'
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
	movedAt := map[int]bool{}
	splice := true
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		switch {
		case isLocal(k.Value):
			moved = append(moved, k, v)
			movedAt[i] = true
		case k.Value == credentialsServiceKey && v.Kind == yaml.MappingNode && pairIndex(v, repoClaimKey) >= 0:
			splice = false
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
	cutDoc, cutOK := cutPairs(doc, m, movedAt)
	m.Content = kept
	switch {
	case len(kept) == 0:
		project = nil
	case splice && cutOK:
		project = cutDoc
	default:
		if project, err = renderMapping(m, step); err != nil {
			return nil, nil, err
		}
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
	if out, ok := appendLocal(project, p, l, step); ok {
		return out, nil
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

// appendLocal is the join as the project's own bytes with the local pairs
// after them, when the project holds none of them: SplitLocal then cuts those
// lines off again and the project file comes back byte for byte.
func appendLocal(project []byte, p, l *yaml.Node, step int) ([]byte, bool) {
	if p.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	for i := 0; i+1 < len(l.Content); i += 2 {
		if pairIndex(p, l.Content[i].Value) >= 0 {
			return nil, false
		}
	}
	tail, err := renderMapping(newMapping(l.Content...), step)
	if err != nil {
		return nil, false
	}
	out := append([]byte{}, project...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, tail...), true
}

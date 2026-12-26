package config

import (
	"reflect"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// StripCraftMaxOutput is a parsed project layer's bytes without any craft's
// max_output_tokens, and whether there was one. A job image older than the key
// decodes the published layer strictly and would refuse it whole. The keys are
// cut out of the text, so the rest stays as written; where that does not read
// as intended, the document is re-rendered.
func StripCraftMaxOutput(data []byte) ([]byte, bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return data, false, err
	}
	// Before any decode below: each follows an alias as often as it is used.
	if err := yamledit.CheckAliases(&doc, yamledit.MaxExpandedNodes); err != nil {
		return data, false, err
	}
	root := doc.Content[0]
	d := mappingChild(root, "defaults")
	paths := maxOutputPaths(mappingChild(mappingChild(d, "agent"), "crafts"), "defaults", "agent", "crafts")
	if engines := mappingChild(d, "engines"); engines != nil {
		for i := 0; i+1 < len(engines.Content); i += 2 {
			paths = append(paths, maxOutputPaths(mappingChild(engines.Content[i+1], "crafts"), "defaults", "engines", engines.Content[i].Value, "crafts")...)
		}
	}
	if len(paths) == 0 {
		return data, false, nil
	}
	out, cutErr := data, error(nil)
	for _, p := range paths {
		// A mapping that holds only this goes with it; an engine stays.
		floor := 2
		if p[1] == "engines" {
			floor = 4
		}
		for len(p) > floor && len(nodeAt(root, p[:len(p)-1]).Content) == 2 {
			p = p[:len(p)-1]
		}
		m := nodeAt(root, p[:len(p)-1])
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == p[len(p)-1] {
				m.Content = slices.Delete(m.Content, i, i+2)
				break
			}
		}
		if cutErr == nil {
			out, cutErr = yamledit.RemoveKey(out, p)
		}
	}
	// A splice's residue can be live YAML the bytes given did not hold, so the
	// spliced bytes get the alias walk of their own.
	var cut yaml.Node
	var got, want any
	if cutErr == nil && yaml.Unmarshal(out, &cut) == nil && yamledit.CheckAliases(&cut, yamledit.MaxExpandedNodes) == nil &&
		yamledit.SafeDecode(func() error { return cut.Decode(&got) }) == nil &&
		yamledit.SafeDecode(func() error { return doc.Decode(&want) }) == nil && reflect.DeepEqual(got, want) {
		return out, true, nil
	}
	out, err := configmerge.Marshal(&doc)
	return out, true, err
}

// maxOutputPaths is the path of every craft's key in a crafts mapping.
func maxOutputPaths(crafts *yaml.Node, at ...string) (paths [][]string) {
	if crafts == nil {
		return nil
	}
	for i := 0; i+1 < len(crafts.Content); i += 2 {
		if mappingChild(crafts.Content[i+1], "max_output_tokens") != nil {
			paths = append(paths, append(slices.Clone(at), crafts.Content[i].Value, "max_output_tokens"))
		}
	}
	return paths
}

func nodeAt(n *yaml.Node, path []string) *yaml.Node {
	for _, k := range path {
		n = mappingChild(n, k)
	}
	return n
}

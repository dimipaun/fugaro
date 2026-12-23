package config

import (
	"slices"

	"gopkg.in/yaml.v3"
)

// StripCraftMaxOutput is a parsed project layer's bytes without any craft's
// max_output_tokens, and whether there was one. A job image older than the key
// decodes the published layer strictly and would refuse it whole.
func StripCraftMaxOutput(data []byte) ([]byte, bool, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		return data, false, err
	}
	d := mappingChild(doc.Content[0], "defaults")
	found := stripMaxOutput(mappingChild(mappingChild(d, "agent"), "crafts"))
	if engines := mappingChild(d, "engines"); engines != nil {
		for i := 1; i < len(engines.Content); i += 2 {
			found = stripMaxOutput(mappingChild(engines.Content[i], "crafts")) || found
		}
	}
	if !found {
		return data, false, nil
	}
	out, err := yaml.Marshal(&doc)
	return out, true, err
}

// stripMaxOutput drops the key from every craft of a crafts mapping, and a
// craft it leaves empty with it.
func stripMaxOutput(crafts *yaml.Node) (found bool) {
	if crafts == nil {
		return false
	}
	for i := 0; i+1 < len(crafts.Content); {
		c := crafts.Content[i+1]
		had := false
		for j := 0; j+1 < len(c.Content); j += 2 {
			if c.Content[j].Value == "max_output_tokens" {
				c.Content, had = slices.Delete(c.Content, j, j+2), true
				break
			}
		}
		found = found || had
		if had && len(c.Content) == 0 {
			crafts.Content = slices.Delete(crafts.Content, i, i+2)
			continue
		}
		i += 2
	}
	return found
}

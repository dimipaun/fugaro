package localcfg

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// retiredRepoSwitchKey is the per-repository record the credentials service's
// switch used to keep: the service is on for every repository now, so a file an
// un-updated machine still holds must load (the entry decode is strict) and
// loses the key on its next write.
const retiredRepoSwitchKey = "credentials_service_ready"

// foldRetiredRepoSwitch drops retiredRepoSwitchKey from every entry of `repos:`
// before the strict decode.
func foldRetiredRepoSwitch(data []byte) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return data, nil // not YAML at all: the typed decode says so, in its own words
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	repos := mappingValue(root.Content[0], "repos")
	if repos == nil || repos.Kind != yaml.MappingNode {
		return data, nil
	}
	dropped := false
	for i := 1; i < len(repos.Content); i += 2 {
		entry := repos.Content[i]
		if entry.Kind != yaml.MappingNode {
			continue
		}
		kept := entry.Content[:0]
		for j := 0; j+1 < len(entry.Content); j += 2 {
			if entry.Content[j].Value == retiredRepoSwitchKey {
				dropped = true
				continue
			}
			kept = append(kept, entry.Content[j], entry.Content[j+1])
		}
		entry.Content = kept
	}
	if !dropped {
		return data, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	return out, nil
}

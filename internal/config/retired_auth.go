package config

import "gopkg.in/yaml.v3"

// RetiredAuthOf reads the retired `agent.auth` a document still writes from its
// own bytes, "" when it writes none. It is the one reader of the key the
// migration keeps once the field is gone (D3761): `config.Agent.Auth` decodes
// the value and is deleted with the key, so a caller that has to MOVE the old
// value — the routing migration — reads it here, from the document rather than
// from a Config.
//
// It decides nothing and refuses nothing: bytes it cannot read as YAML, or that
// write no agent.auth, answer "" — the same answer a caller treats as "no old
// value to move". A file whose agent.auth resolves from the project layer is not
// answered for: the layer's own key is X5's to strip, and the migration moves
// the repository's file, which is the document here.
func RetiredAuthOf(data []byte) string {
	up, ps := upgradeVersion(data)
	if len(ps) > 0 {
		return ""
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(up, &doc); err != nil {
		return ""
	}
	tree, ps := docTree(&doc)
	if len(ps) > 0 {
		return ""
	}
	agent, ok := tree["agent"].(map[string]any)
	if !ok {
		return ""
	}
	return scalarText(agent["auth"])
}

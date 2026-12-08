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

// dropRetiredAuthBytes is data with the retired `agent.auth` key removed, for
// the strict decodes that read a document's own bytes (RA20, F12): the field is
// gone, so a document that still writes the key — a branch file the migration
// has not yet rewritten, an installation at the previous release — would be
// refused as an unknown field, and `fugaro update` and the credentials service's
// read of a repository's workflow secrets both read such a document.
//
// It answers data unchanged when the key is absent, so a file's own problems —
// a duplicate key, a line number — are judged on the bytes as written. What it
// hands back when it drops is a marshalled copy of the tree, the form the
// lift's own drop gives its decode (decodeTree); the key is named where a
// document still writes it (RetiredKeyNotes), never here.
func dropRetiredAuthBytes(data []byte) ([]byte, []Problem) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, yamlProblems(err)
	}
	tree, ps := docTree(&doc)
	if len(ps) > 0 {
		return nil, ps
	}
	dropped, ok := dropRetiredAuth(tree)
	if !ok {
		return data, nil
	}
	out, err := yaml.Marshal(dropped)
	if err != nil {
		return nil, []Problem{{Message: "resolving: " + err.Error()}}
	}
	return out, nil
}

// dropRetiredAuth is tree with the retired `agent.auth` removed, a copy, and
// says whether the key was there. An agent: block the drop empties is left
// standing: a file that wrote nothing but the key resolves as one that wrote an
// empty block, which is the same configuration.
func dropRetiredAuth(tree map[string]any) (map[string]any, bool) {
	agent, ok := tree["agent"].(map[string]any)
	if !ok {
		return tree, false
	}
	if _, ok := agent["auth"]; !ok {
		return tree, false
	}
	out := copyTree(tree)
	delete(out["agent"].(map[string]any), "auth")
	return out, true
}

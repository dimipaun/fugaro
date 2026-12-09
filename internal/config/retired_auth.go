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
// a key YAML reads as other than a string, a line number — are judged on the
// bytes as written. What it hands back when it drops is the document node with
// the one pair removed, marshalled: it takes the pair and nothing else, so a
// duplicate key beside it is still a duplicate the strict decode refuses. A tree
// (map[string]any) would keep the last of two and hide it, and the default
// branch refuses the key anyway — so the hole would be on exactly the refs a
// hostile branch controls, reopening the reader disagreement that refusing
// duplicates closes. The key is named where a document still writes it
// (RetiredKeyNotes), never here.
func dropRetiredAuthBytes(data []byte) ([]byte, []Problem) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, yamlProblems(err)
	}
	// The key-type problem is judged on the file as written, as Resolve judges
	// it, even though the tree this call builds is not what the drop works on
	// (a non-string key a map[string]any decode would still take).
	if _, ps := docTree(&doc); len(ps) > 0 {
		return nil, ps
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	root := doc.Content[0]
	dropped := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := root.Content[i]
		if k.Kind != yaml.ScalarNode || k.Value != "agent" {
			continue
		}
		if n, ok := dropRetiredAuthNode(deref(root.Content[i+1])); ok {
			root.Content[i+1] = n
			dropped = true
		}
	}
	if !dropped {
		return data, nil
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, []Problem{{Message: "resolving: " + err.Error()}}
	}
	return out, nil
}

// dropRetiredAuthNode is a copy of a mapping node without the retired
// `agent.auth` pair, and says whether it took one: dropRetiredAuth's shape for
// the strict decodes that read a document's nodes rather than its bytes or its
// tree (RA20). PolicyOf is the one — its agent: block is strict, and the runner
// reads the default branch's file there — so the key goes before that decode, as
// it does before the others (dropRetiredAuthBytes, dropRetiredAuth). Every other
// pair, and the node's line, stay as written: what a policy problem says about
// the file is about the file. ok=false hands the node back unchanged, which is
// what lets dropRetiredAuthBytes leave a file it does not touch as written.
func dropRetiredAuthNode(n *yaml.Node) (*yaml.Node, bool) {
	if n == nil || n.Kind != yaml.MappingNode {
		return n, false
	}
	out := *n
	out.Content = make([]*yaml.Node, 0, len(n.Content))
	dropped := false
	for i := 0; i < len(n.Content); i += 2 {
		if i+1 >= len(n.Content) {
			out.Content = append(out.Content, n.Content[i])
			break
		}
		if k := n.Content[i]; k.Kind == yaml.ScalarNode && k.Value == "auth" {
			// The scalar the key held goes; a list or a map at it stays for the
			// strict decode to refuse (retiredAuthShape).
			if v := deref(n.Content[i+1]); v.Kind == yaml.ScalarNode {
				dropped = true
				continue
			}
		}
		out.Content = append(out.Content, n.Content[i], n.Content[i+1])
	}
	if !dropped {
		return n, false
	}
	return &out, true
}

// dropRetiredAuth is tree with the retired `agent.auth` removed, a copy, and
// says whether the key was there. An agent: block the drop empties is left
// standing: a file that wrote nothing but the key resolves as one that wrote an
// empty block, which is the same configuration.
//
// The key is the scalar it always held (retiredAuthShape): a list or a map at
// it is no value any release read, and the drop leaves it standing so the
// strict decode refuses it as the unknown field the key now is.
func dropRetiredAuth(tree map[string]any) (map[string]any, bool) {
	agent, ok := tree["agent"].(map[string]any)
	if !ok {
		return tree, false
	}
	v, ok := agent["auth"]
	if !ok || !retiredAuthShape(v) {
		return tree, false
	}
	out := copyTree(tree)
	delete(out["agent"].(map[string]any), "auth")
	return out, true
}

// retiredAuthShape reports whether v is a value the retired key could hold: the
// scalar it was written with, or the null a bare `agent.auth:` leaves. What it
// rules out is a sequence or a mapping, which the key never took and which no
// reader would drop as the key: a write of one lands in the file, so the drop
// leaving it for the strict decode to refuse is what keeps a key no run honours
// out of reach of a command that would otherwise write it and report success
// (`settings set agent.auth --add`, whose row the registry keeps, D3766).
func retiredAuthShape(v any) bool {
	if v == nil {
		return true
	}
	n, ok := v.(*yaml.Node)
	return ok && n.Kind == yaml.ScalarNode
}

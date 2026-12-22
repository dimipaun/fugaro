package localcfg

import (
	"bytes"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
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
	out, err := encodeMapping(m, step)
	var held any
	derr := yamledit.SafeDecode(func() error { return m.Decode(&held) })
	if errors.Is(derr, yamledit.ErrUnreadable) {
		// A list as a merged key panics the decode: no read can refuse it by
		// name later, so this is the refusal.
		return nil, fmt.Errorf("the config %w", derr)
	}
	if err != nil || derr != nil || readsAs(out, m) {
		// A mapping that does not decode (a duplicate key) is left for the
		// read that refuses it by name.
		return out, err
	}
	// yaml re-emits some folded scalars (a more-indented line, a blank run)
	// with a line more than they hold; written literal they read back as held.
	restyleFolded(m)
	if out, err = encodeMapping(m, step); err == nil && !readsAs(out, m) {
		err = errors.New("the config would not read back as written")
	}
	return out, err
}

func encodeMapping(m *yaml.Node, step int) ([]byte, error) {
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

func restyleFolded(n *yaml.Node) {
	if n.Style&yaml.FoldedStyle != 0 {
		n.Style = n.Style&^yaml.FoldedStyle | yaml.LiteralStyle
	}
	for _, c := range n.Content {
		restyleFolded(c)
	}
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
// when the cut cannot be trusted (a flow mapping, an indented root, a line
// break yaml counts and a split on "\n" does not, or a result that does not
// read back as the kept pairs); the caller then re-renders.
func cutPairs(doc []byte, m *yaml.Node, drop map[int]bool) (out []byte, ok bool) {
	if len(drop) == 0 {
		return doc, true
	}
	if m.Style&yaml.FlowStyle != 0 || oddLineBreak(doc) {
		return nil, false
	}
	lines := bytes.SplitAfter(doc, []byte("\n"))
	cut := make([]bool, len(lines))
	var kept []*yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !drop[i] {
			kept = append(kept, m.Content[i], m.Content[i+1])
			continue
		}
		k := m.Content[i]
		if k.Column != 1 || k.Line < 1 || k.Line > len(lines) {
			return nil, false
		}
		// A comment right above a moved key is the local half's to keep, so the
		// cut takes its lines too; one indented, or one yaml holds that is not
		// on those lines, cannot be cut by lines and the caller re-renders.
		start := k.Line - 1
		for start > 0 && bytes.HasPrefix(lines[start-1], []byte("#")) {
			start--
		}
		if start > 0 && bytes.HasPrefix(bytes.TrimLeft(lines[start-1], " \t\ufeff"), []byte("#")) {
			return nil, false
		}
		if k.HeadComment != "" && start == k.Line-1 {
			return nil, false
		}
		end := len(lines)
		if i+2 < len(m.Content) {
			end = m.Content[i+2].Line - 1
		} else if tc := trailingCommentLine(lines); tc >= k.Line {
			// The file's closing comment block is the project's, not the last
			// pair's: the cut stops above it.
			end = tc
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
	if !readsAs(buf.Bytes(), newMapping(kept...)) {
		return nil, false
	}
	return buf.Bytes(), true
}

// trailingCommentLine is the index of the first line of doc's closing block of
// blank lines and comments that start in the first column: a comment indented
// under a key may be a block scalar's text, so it is never counted. It is
// len(lines) when there is none.
func trailingCommentLine(lines [][]byte) int {
	at := len(lines)
	for at > 0 {
		l := bytes.TrimRight(lines[at-1], "\r\n")
		if len(bytes.TrimSpace(l)) != 0 && !bytes.HasPrefix(l, []byte("#")) {
			break
		}
		at--
	}
	return at
}

func hasComment(lines [][]byte) bool {
	for _, l := range lines {
		if bytes.HasPrefix(l, []byte("#")) {
			return true
		}
	}
	return false
}

// clearFoot drops the foot comment of n and of its last descendants, where
// yaml may hang a comment that follows a block value.
func clearFoot(n *yaml.Node) {
	for n != nil {
		n.FootComment = ""
		if len(n.Content) == 0 {
			return
		}
		n = n.Content[len(n.Content)-1]
	}
}

// oddLineBreak is whether doc holds a line break yaml counts and a split on
// "\n" does not: a lone CR, NEL, LS or PS.
func oddLineBreak(doc []byte) bool {
	if bytes.ContainsAny(doc, "\u0085\u2028\u2029") {
		return true
	}
	for i, b := range doc {
		if b == '\r' && (i+1 == len(doc) || doc[i+1] != '\n') {
			return true
		}
	}
	return false
}

// readsAs is whether doc decodes to the same value as want: a splice is kept
// only when it means what the re-render would.
func readsAs(doc []byte, want *yaml.Node) bool {
	var got, exp any
	if yamledit.SafeDecode(func() error { return yaml.Unmarshal(doc, &got) }) != nil ||
		yamledit.SafeDecode(func() error { return want.Decode(&exp) }) != nil {
		return false
	}
	if got == nil {
		got = map[string]any{}
	}
	return SameValues(got, exp)
}

// SameValues is whether two decoded YAML values are equal, a NaN equal to a
// NaN: compared as yaml renders them, which sorts map keys.
func SameValues(a, b any) bool {
	x, err1 := yaml.Marshal(a)
	y, err2 := yaml.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func newMapping(pairs ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: pairs}
}

// SplitLocal moves every top-level key isLocal accepts, and the one local
// sub-field of credentials_service, out of doc into the local half. A document
// with nothing to move comes back as it was, byte for byte, and local is nil.
// Moving credentials_service.repo_claim_deployed_at, or a cut by lines that is
// not safe (cutPairs), re-renders the project half.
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
	if n := len(m.Content); n >= 2 && movedAt[n-2] {
		if lines := bytes.SplitAfter(doc, []byte("\n")); trailingCommentLine(lines) < len(lines) && hasComment(lines[trailingCommentLine(lines):]) {
			// yaml hangs the file's closing comment on the last pair; it stays
			// in the project half, so the local half does not carry it too.
			clearFoot(m.Content[n-2])
			clearFoot(m.Content[n-1])
		}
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
		// The closing comment block goes back as written: rendered, yaml would
		// hang it on the last kept pair or drop it. Not when its blank lines
		// are a keep-chomped value's, which the render already holds.
		lines := bytes.SplitAfter(doc, []byte("\n"))
		tc := trailingCommentLine(lines)
		if n := len(kept); hasComment(lines[tc:]) && n >= 2 {
			clearFoot(kept[n-2])
			clearFoot(kept[n-1])
			m.FootComment = ""
			out, err := renderMapping(m, step)
			if out = withClosing(out, bytes.Join(lines[tc:], nil)); err == nil && readsAs(out, newMapping(kept...)) {
				project = out
			}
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
	// The local file's closing comment is its own: in the joined document it
	// would sit where the split gives it to the project half, and be published.
	// WriteConfigFile carries it in the local file instead.
	l.FootComment = ""
	clearFoot(l.Content[len(l.Content)-2])
	clearFoot(l.Content[len(l.Content)-1])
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
	// The re-render takes the project without its closing comment block, which
	// goes back at the end as written: rendered, yaml would hang it on the last
	// pair, and the split would give it to whichever half that pair is in.
	pl := bytes.SplitAfter(project, []byte("\n"))
	tc := trailingCommentLine(pl)
	closing := bytes.Join(pl[tc:], nil)
	// A keep-chomped block scalar at the end owns the blank lines below it:
	// the closing block is taken off only when that changes no value.
	if head := bytes.Join(pl[:tc], nil); hasComment(pl[tc:]) && readsAs(head, p) {
		if p, err = parseMapping(head, "the project config"); err != nil {
			return nil, err
		}
	} else {
		closing = nil
	}
	for i := 0; i+1 < len(l.Content); i += 2 {
		k, v := l.Content[i], l.Content[i+1]
		// On this path the local half's comments are dropped from the joined
		// document, a known limit: re-rendered here, the split could read one
		// as a project node's comment and publish it.
		k.HeadComment, k.LineComment, k.FootComment = "", "", ""
		v.HeadComment, v.LineComment = "", ""
		clearFoot(v)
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
	out, err := renderMapping(p, step)
	if err != nil || closing == nil {
		return out, err
	}
	// Still the file's closing block, where the split keeps it in the project half.
	return withClosing(out, closing), nil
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
	tail = cutClosing(tail)
	// The local pairs go above the project's closing comment block, so the
	// comment stays the project half's and the cut never meets it above a
	// moved key.
	lines := bytes.SplitAfter(project, []byte("\n"))
	at := 0
	for _, l := range lines[:trailingCommentLine(lines)] {
		at += len(l)
	}
	head := append([]byte{}, project[:at]...)
	if len(head) > 0 && head[len(head)-1] != '\n' {
		head = append(head, '\n')
	}
	out := withClosing(append(head, tail...), project[at:])
	if !readsAs(out, newMapping(append(append([]*yaml.Node{}, p.Content...), l.Content...)...)) {
		return nil, false
	}
	return out, true
}

// ClosingCommentLine is trailingCommentLine for a writer outside this package
// that places a pair in a project file above its closing comment block.
func ClosingCommentLine(lines [][]byte) int { return trailingCommentLine(lines) }

// cutClosing is b without its closing comment block, or b as written when a
// keep-chomped value at the end owns the block's blank lines.
func cutClosing(b []byte) []byte {
	lines := bytes.SplitAfter(b, []byte("\n"))
	if head := bytes.Join(lines[:trailingCommentLine(lines)], nil); sameDoc(head, b) {
		return head
	}
	return b
}

// withClosing puts a closing block below head. A keep-chomped value at the
// end of head would take the block's blank lines: then the block goes without
// them, and not at all when even that changes a value.
func withClosing(head, closing []byte) []byte {
	head = append([]byte{}, head...)
	if len(head) > 0 && head[len(head)-1] != '\n' {
		head = append(head, '\n')
	}
	if len(closing) > 0 && closing[len(closing)-1] != '\n' {
		closing = append(append([]byte{}, closing...), '\n')
	}
	lines := bytes.SplitAfter(closing, []byte("\n"))
	blank := 0
	for blank < len(lines) && len(lines[blank]) > 0 && len(bytes.TrimSpace(lines[blank])) == 0 {
		blank++
	}
	for _, c := range [][]byte{closing, bytes.Join(lines[blank:], nil)} {
		if out := append(append([]byte{}, head...), c...); sameDoc(head, out) {
			return out
		}
	}
	return head
}

func sameDoc(a, b []byte) bool {
	var x, y any
	return yamledit.SafeDecode(func() error { return yaml.Unmarshal(a, &x) }) == nil &&
		yamledit.SafeDecode(func() error { return yaml.Unmarshal(b, &y) }) == nil && SameValues(x, y)
}

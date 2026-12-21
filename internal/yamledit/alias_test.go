package yamledit

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// dropAndDecode inlines the aliases into the value of key and cuts it out of
// doc, then decodes what is left.
func dropAndDecode(t *testing.T, doc, key string) (map[string]any, error) {
	t.Helper()
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(doc), &root); err != nil {
		t.Fatal(err)
	}
	m := root.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			if err := InlineAliasesInto(&root, m.Content[i+1]); err != nil {
				return nil, err
			}
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			break
		}
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatalf("the rest does not decode: %v\n%s", err, out)
	}
	return got, nil
}

// TestInlineAliasesKeepsMergeKeysAndAliasOfAlias: a merge key whose anchor is
// in the dropped block still merges, and an anchor inside the block on a node
// that itself holds an alias to another anchor inside it resolves both.
func TestInlineAliasesKeepsMergeKeysAndAliasOfAlias(t *testing.T) {
	got, err := dropAndDecode(t, "drop:\n  base: &b {x: 1, y: 2}\n  outer: &o {inner: *b}\nmerged:\n  <<: *b\n  y: 3\nnested: *o\n", "drop")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"merged": map[string]any{"x": 1, "y": 3},
		"nested": map[string]any{"inner": map[string]any{"x": 1, "y": 2}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestInlineAliasesRefusesACycleAndABomb: neither crashes nor expands.
func TestInlineAliasesRefusesACycleAndABomb(t *testing.T) {
	bomb := "drop:\n  l0: &l0 [x, x, x, x, x, x, x, x, x, x]\n"
	for i := 1; i <= 6; i++ {
		bomb += fmt.Sprintf("  l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*l%d, ", i-1), 10), ", "))
	}
	for name, c := range map[string]struct {
		doc  string
		want error
	}{
		"cycle": {"drop: &x\n  a: *x\nzzz: *x\n", ErrAliasCycle},
		"bomb":  {bomb + "zzz: *l6\n", ErrAliasBudget},
	} {
		if _, err := dropAndDecode(t, c.doc, "drop"); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
}

// aliasDoc writes a random flow-style document: anchors on scalars,
// mappings and sequences, aliases to any anchor already begun (so cycles
// too), merge keys and aliases of nodes that hold aliases, under a `drop`
// key and around it.
type aliasDoc struct {
	rng      *rand.Rand
	n        int
	done     []string // anchors whose node is complete
	open     []string // anchors whose node is being written: an alias to one is a cycle
	doneMaps []string
	openMaps []string
}

func (g *aliasDoc) pick(done, open []string) string {
	if len(open) > 0 && g.rng.IntN(40) == 0 {
		return open[g.rng.IntN(len(open))]
	}
	if len(done) == 0 {
		return ""
	}
	return done[g.rng.IntN(len(done))]
}

func (g *aliasDoc) value(depth int) string {
	r := g.rng.IntN(5)
	if r == 0 {
		if a := g.pick(g.done, g.open); a != "" {
			// A rune, not a "*" string: the test read-map takes that for a glob.
			return string('*') + a
		}
	}
	name := ""
	if g.rng.IntN(3) == 0 {
		name = fmt.Sprintf("a%d", g.n)
		g.n++
	}
	anchor := ""
	if name != "" {
		anchor = "&" + name + " "
	}
	var out string
	switch {
	case depth > 3 || r == 1:
		out = anchor + fmt.Sprintf("v%d", g.rng.IntN(4))
	case r == 2:
		if name != "" {
			g.open = append(g.open, name)
		}
		items := make([]string, 1+g.rng.IntN(4))
		for i := range items {
			items[i] = g.value(depth + 1)
		}
		out = anchor + "[" + strings.Join(items, ", ") + "]"
	default:
		if name != "" {
			g.open = append(g.open, name)
			g.openMaps = append(g.openMaps, name)
		}
		var items []string
		if g.rng.IntN(3) == 0 {
			if a := g.pick(g.doneMaps, g.openMaps); a != "" {
				items = append(items, "<<: *"+a)
			}
		}
		for i := range 1 + g.rng.IntN(4) {
			items = append(items, fmt.Sprintf("k%d: %s", i, g.value(depth+1)))
		}
		out = anchor + "{" + strings.Join(items, ", ") + "}"
		if name != "" {
			g.openMaps = slices.DeleteFunc(g.openMaps, func(s string) bool { return s == name })
			g.doneMaps = append(g.doneMaps, name)
		}
	}
	if name != "" {
		g.open = slices.DeleteFunc(g.open, func(s string) bool { return s == name })
		g.done = append(g.done, name)
	}
	return out
}

// TestInlineAliasesFuzz: on 3000 random documents the inliner returns within
// its time, never panics, copies no more than its budget, and when it
// succeeds on a document yaml.v3 decodes, what is left decodes to the same
// values as the original without the dropped key.
func TestInlineAliasesFuzz(t *testing.T) {
	rng := rand.New(rand.NewPCG(4577, 3))
	const cases = 3000
	var inlined, refused, undecodable int
	for i := range cases {
		g := &aliasDoc{rng: rng}
		var keys []string
		at := rng.IntN(3)
		for k := range 3 {
			name := fmt.Sprintf("t%d", k)
			if k == at {
				name = "drop"
			}
			keys = append(keys, name+": "+g.value(0))
		}
		doc := "{" + strings.Join(keys, ", ") + "}\n"
		var root yaml.Node
		if yaml.Unmarshal([]byte(doc), &root) != nil {
			continue
		}
		var want map[string]any
		decodes := yaml.Unmarshal([]byte(doc), &want) == nil
		before := countNodes(&root)
		done := make(chan error, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					done <- fmt.Errorf("panic: %v", r)
				}
			}()
			m := root.Content[0]
			for j := 0; j+1 < len(m.Content); j += 2 {
				if m.Content[j].Value == "drop" {
					if err := InlineAliasesInto(&root, m.Content[j+1]); err != nil {
						done <- err
						return
					}
					m.Content = append(m.Content[:j], m.Content[j+2:]...)
					break
				}
			}
			done <- nil
		}()
		var err error
		select {
		case err = <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("case %d: the inliner hangs on %s", i, doc)
		}
		if err != nil && !errors.Is(err, ErrAliasCycle) && !errors.Is(err, ErrAliasBudget) {
			t.Fatalf("case %d: %v on %s", i, err, doc)
		}
		if after := countNodes(&root); after > before+MaxInlinedNodes {
			t.Fatalf("case %d: %d nodes after, %d before: past the budget", i, after, before)
		}
		switch {
		case err != nil:
			refused++
			continue
		case !decodes:
			undecodable++
			continue
		}
		inlined++
		out, merr := yaml.Marshal(&root)
		if merr != nil {
			t.Fatalf("case %d: %v", i, merr)
		}
		var got map[string]any
		if derr := yaml.Unmarshal(out, &got); derr != nil {
			t.Fatalf("case %d: the rest does not decode: %v\n%s\nfrom %s", i, derr, out, doc)
		}
		delete(want, "drop")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d: got %v, want %v\nfrom %s", i, got, want, doc)
		}
	}
	t.Logf("%d cases: %d inlined and compared, %d refused, %d inlined on a document yaml.v3 refuses", cases, inlined, refused, undecodable)
	if inlined < cases/4 || refused == 0 {
		t.Errorf("the generator is lopsided: %d inlined, %d refused", inlined, refused)
	}
}

// countNodes counts the nodes under n by Content, not following aliases.
func countNodes(n *yaml.Node) int {
	c := 1
	for _, k := range n.Content {
		c += countNodes(k)
	}
	return c
}

// TestCheckAliasesRefusesACycleAndTakesASharedNode: a node reached through
// itself is a cycle; one reached by two paths is reuse, and is accepted.
func TestCheckAliasesRefusesACycleAndTakesASharedNode(t *testing.T) {
	var cyc, shared yaml.Node
	if err := yaml.Unmarshal([]byte("a: &b {k: {k: 1, <<: *b}}\n"), &cyc); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte("a: &b {k: 1}\nc: *b\nd: {<<: *b, e: *b}\n"), &shared); err != nil {
		t.Fatal(err)
	}
	if err := CheckAliases(&cyc, MaxExpandedNodes); !errors.Is(err, ErrAliasCycle) {
		t.Errorf("cycle: %v, want ErrAliasCycle", err)
	}
	if err := CheckAliases(&shared, MaxExpandedNodes); err != nil {
		t.Errorf("shared node: %v", err)
	}
	if err := CheckAliases(&shared, 5); !errors.Is(err, ErrAliasBudget) {
		t.Errorf("past the budget: %v, want ErrAliasBudget", err)
	}
}

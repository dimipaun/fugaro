package config

import (
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// The retired keys (R3 of docs/credentials-belong-to-models/reconciliation.md):
// the keys a repository's file and a project layer may still write, which the
// first release of that plan reads and no longer honours. Each still decodes
// and still validates (D3063) — nothing here refuses a document, and this file
// changes no reader — so what the release owes is that the key is *named*
// wherever it is written: `fugaro update` offers its removal as a diff,
// `fugaro validate` and `fugaro doctor` print the sentence beside it, and a
// person is told what stopped working before the release that rejects the key
// (CM29) does.
//
// ScopeRow.Retired says, key by key, where the key is retired and
// ScopeRow.RetiredWhy is the sentence a person reads; RetiredKeys is that
// table read out, so there is one list rather than two, and RetiredKeyNotes is
// the one function that answers, for a document, every retired key it still
// writes.

// RetiredKey is one retired key where it is retired: the path a person reads
// and the sentence they read beside it.
type RetiredKey struct {
	// Key is the fugaro.yaml path, as config.Scopes spells it.
	Key string
	// In is the document the key is retired in: InRepo for a repository's own
	// fugaro.yaml, InProject for a project layer's defaults:.
	In Scope
	// Why is the sentence a person reads.
	Why string
}

// RetiredKeys is every retired key, one entry per document it is retired in, in
// the order of Scopes.
var RetiredKeys = retiredKeys()

func retiredKeys() []RetiredKey {
	var out []RetiredKey
	for _, r := range Scopes {
		for _, doc := range []Scope{InRepo, InProject} {
			if r.Retired&doc != 0 {
				out = append(out, RetiredKey{Key: r.Key, In: doc, Why: r.RetiredWhy})
			}
		}
	}
	return out
}

// RetiredKeyNote is a retired key one document still writes: the path as that
// document writes it and the sentence a person reads.
type RetiredKeyNote struct {
	// Path is the key's path as the document writes it: a fugaro.yaml key, or
	// a project layer's own ("defaults.agent.auth").
	Path string
	// Why is the sentence a person reads.
	Why string
}

// RetiredKeyNotes is every retired key data still writes, in path order (a
// stable order for a diff and for a message), for a repository's own
// fugaro.yaml (doc = InRepo) or a project layer (doc = InProject, whose every
// key of fugaro.yaml's is written under defaults:).
//
// It decides nothing: a document this cannot read as YAML answers no notes, and
// the keys it does name still decode and still validate (D3063), so a caller
// prints a note and never a refusal. What a caller does with the answer is its
// own — `fugaro update` offers each key's removal as a diff, `validate` and
// `doctor` print the sentence.
func RetiredKeyNotes(data []byte, doc Scope) []RetiredKeyNote {
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil
	}
	tree, _ := docTree(&node)
	// Only defaults: holds fugaro.yaml keys in a project layer; templates: and
	// the layer's other top-level keys are the layer's own.
	prefix := ""
	if doc == InProject {
		prefix = "defaults."
	}
	var notes []RetiredKeyNote
	keyPaths(tree, "", func(path string) {
		if !strings.HasPrefix(path, prefix) {
			return
		}
		row, ok := ScopeOf(strings.TrimPrefix(path, prefix))
		if !ok || row.Retired&doc == 0 {
			return
		}
		notes = append(notes, RetiredKeyNote{Path: path, Why: row.RetiredWhy})
	})
	return notes
}

// CodeRetiredRefused is the Code of release 2's refusal (X2): the problem a
// document earns for a retired key it writes, wherever the refusal is judged
// with the document's own bytes. Every refusal carries it, so a caller tells one
// from a problem with the file without reading a sentence (RefusesRetiredKeys).
const CodeRetiredRefused = "retired_refused"

// retiredRefusals is release 2's answer for a document that writes retired keys
// (X2): one problem per note, in path order, each with the row's own sentence as
// its message and the key's path — the fix a person reads, and the same sentence
// release 1 printed as a note. It is empty for a document that writes none.
func retiredRefusals(notes []RetiredKeyNote) []Problem {
	ps := make([]Problem, 0, len(notes))
	for _, n := range notes {
		ps = append(ps, Problem{Path: n.Path, Message: n.Why, Code: CodeRetiredRefused})
	}
	return ps
}

// RetiredKeyRefusals is retiredRefusals for a caller outside this package that
// holds a document's own bytes and knows it is release 2's question (X2): the
// problems a repository's file (doc = InRepo) or a project layer (doc =
// InProject) earns for the retired keys it writes. A default-branch launch reads
// it off the file it refused; `fugaro update` names them for a repository whose
// default branch still writes one.
func RetiredKeyRefusals(data []byte, doc Scope) []Problem {
	return retiredRefusals(RetiredKeyNotes(data, doc))
}

// RefusesRetiredKeys is whether ps holds release 2's refusal rather than a
// problem with the file: a caller that resolves a default branch — the runner's
// own read, which must not bootstrap a run from a file a repository has to fix —
// tells the one from the other here (Problem.Code), never by matching a
// sentence.
func RefusesRetiredKeys(ps []Problem) bool {
	for _, p := range ps {
		if p.Code == CodeRetiredRefused {
			return true
		}
	}
	return false
}

// CodeRenamedKey is the Code of the problem of a key that has a new name.
const CodeRenamedKey = "renamed_key"

// RefusesRenamedKeys reports whether any of ps is a renamed key's refusal, so a
// reader that falls back over an invalid file refuses this one instead.
func RefusesRenamedKeys(ps []Problem) bool {
	return slices.ContainsFunc(ps, func(p Problem) bool { return p.Code == CodeRenamedKey })
}

// renamedLayerKeys are the project layer's old key names, each with its new one:
// refused by name, never read, so no reader sees "no templates" where the
// document says profiles.
var renamedLayerKeys = map[string]string{"profiles": "templates", "default_profile": "default_template"}

// misplacedKeyProblems refuses every old key name a fugaro.yaml still writes,
// and an env: block, which only the project layer may hold: one problem per key
// and all at once, each at its own line. A document it cannot read answers none:
// the strict decode refuses that one.
func misplacedKeyProblems(data []byte) []Problem {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	// The tree is what the strict decode reads, so a key that arrives by a merge
	// key or an alias is found too.
	tree, ps := docTree(&doc)
	if len(ps) > 0 {
		return nil
	}
	check := func(path string, m map[string]any, n *yaml.Node, old, now string) {
		if _, ok := m[old]; ok {
			ps = append(ps, Problem{Path: path + old, Line: keyLine(n, old), Message: "is now " + now + ": rename it in fugaro.yaml", Code: CodeRenamedKey})
		}
	}
	plain := func(path string, m map[string]any, n *yaml.Node) {
		if _, ok := m["env"]; ok {
			ps = append(ps, Problem{Path: path + "env", Line: keyLine(n, "env"), Message: "belongs in the project's shared config: set it with fugaro config env"})
		}
	}
	root := doc.Content[0]
	plain("", tree, root)
	if _, ok := tree["landing_policy"]; ok {
		ps = append(ps, Problem{Path: "landing_policy", Line: keyLine(root, "landing_policy"), Message: "is the project's setting: remove it and run fugaro settings set landing_policy"})
	}
	check("", tree, root, "profile", "template")
	wm, _ := tree["workflows"].(map[string]any)
	for _, name := range sortedKeys(wm) {
		if w, ok := wm[name].(map[string]any); ok {
			path, n := "workflows."+showKey(name)+".", mappingValue(mappingValue(root, "workflows"), name)
			check(path, w, n, "profile", "template")
			check(path, w, n, "job_profile", "job_shape")
			plain(path, w, n)
		}
	}
	return ps
}

// keyLine is the line n's own mapping writes key at, 0 for one a merge key
// brings in.
func keyLine(n *yaml.Node, key string) int {
	if n == nil {
		return 0
	}
	n = deref(n)
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := deref(n.Content[i]); k.Value == key {
			return n.Content[i].Line
		}
	}
	return 0
}

// dropRetiredKeys is tree with every retired key a repository's file writes
// removed (R2 of docs/credentials-belong-to-models/reconciliation.md, X2):
// release 2 reads the key as ignored on any ref but the default branch, so no
// reader downstream honours a value the project's routing table and pools
// replace. It is dropLiftedKeys' sibling, and the answer is a copy: tree stays
// as written, so the file's own problems are still judged on the file as its
// author wrote it, while what a run carries comes from the file the drop left.
func dropRetiredKeys(tree map[string]any) (map[string]any, []RetiredKeyNote) {
	out := copyTree(tree)
	notes, _ := dropRetired(out, "")
	return out, notes
}

// dropRetired is dropRetiredKeys at one mapping: it takes every key whose
// Scopes row is retired in a repository's file, and reports whether anything
// under m was dropped.
func dropRetired(m map[string]any, path string) ([]RetiredKeyNote, bool) {
	var notes []RetiredKeyNote
	dropped := false
	for _, k := range sortedKeys(m) {
		p := k
		if path != "" {
			p = path + "." + k
		}
		if row, ok := scopeRow(starWorkflow(p)); ok && row.Retired&InRepo != 0 {
			delete(m, k)
			notes = append(notes, RetiredKeyNote{Path: p, Why: row.RetiredWhy})
			dropped = true
			continue
		}
		sub, ok := m[k].(map[string]any)
		if !ok {
			continue
		}
		subNotes, subDropped := dropRetired(sub, p)
		notes = append(notes, subNotes...)
		dropped = dropped || subDropped
		if subDropped && len(sub) == 0 {
			delete(m, k)
		}
	}
	return notes, dropped
}

// IgnoredKeyNote is a key a repository's file may still write that the
// resolution drops: the path as the file writes it and the sentence a person
// reads. It is RetiredKeyNote's sibling for the other half of the keys a file
// may no longer decide — the ones with no home in the project's own document —
// and the two are never the same key: an ignored key's value comes from a
// template, which a repository picks and never writes (D3421).
type IgnoredKeyNote struct {
	// Path is the key's path as the file writes it: the block the person
	// deletes ("workflows.api.resources") or the leaf they take out
	// ("workflows.api.checkout").
	Path string
	// Why is the sentence a person reads.
	Why string
}

// dropIgnoredKeys is tree with every key a repository's file may no longer
// decide removed, and the note of each, in workflow order: the
// workflows.*.resources block, whose sizing the template the workflow starts
// from decides (D3421), and workflows.*.checkout, whose every kind retired —
// the runner fetches a usable bake or clones (D3440), and the job's image is
// its catalog entry's, so the key decides nothing (IM1, F9).
//
// It is dropLiftedKeys' sibling and runs on the tree the lift left: the answer
// is a copy and tree itself stays as it was written, so Resolve judges a file's
// problems on the file as written and merges the copy. The two lists differ in
// where the value goes — a lifted key's home is the project's own document, an
// ignored key's is the template the workflow starts from — which is why the note
// names that template rather than a defaults: path.
func dropIgnoredKeys(tree map[string]any) (map[string]any, []IgnoredKeyNote) {
	out := copyTree(tree)
	var notes []IgnoredKeyNote
	if _, ok := out["merge"]; ok {
		delete(out, "merge")
		notes = append(notes, IgnoredKeyNote{Path: "merge", Why: "merge is ignored: delete it; the project's landing_policy says what may land"})
	}
	wm, _ := out["workflows"].(map[string]any)
	for _, name := range sortedKeys(wm) {
		w, ok := wm[name].(map[string]any)
		if !ok {
			continue
		}
		if _, ok := w["resources"]; ok {
			delete(w, "resources")
			notes = append(notes, IgnoredKeyNote{
				Path: "workflows." + name + ".resources",
				Why:  resourcesIgnored(name, templateNamed(w)),
			})
		}
		// Every kind is dropped: IM1 retires the key's job-image role, so
		// baked, clone and shared alike decide nothing. A value that is no
		// kind is left for the enum check to refuse, rather than dropped into
		// silence.
		if v, ok := w["checkout"]; ok && checkoutKind(v) {
			delete(w, "checkout")
			notes = append(notes, IgnoredKeyNote{
				Path: "workflows." + name + ".checkout",
				Why:  checkoutIgnored(),
			})
		}
	}
	return out, append(append(notes, dropCraftKeys(out, "")...), dropLevelEffort(out)...)
}

// localCraftKeys are the craft keys only the local config sets: a repository's
// file or a layer never decides one, and is never refused for it either, which
// would end the default branch's runs (D4643, D4923).
var localCraftKeys = []string{"effort", "max_output_tokens", "models"}

// dropCraftKeys removes every craft's local keys from tree's agent.crafts and
// notes each (prefix "defaults." for a layer).
func dropCraftKeys(tree map[string]any, prefix string) []IgnoredKeyNote {
	agent, _ := tree["agent"].(map[string]any)
	crafts, _ := agent["crafts"].(map[string]any)
	var notes []IgnoredKeyNote
	for _, name := range sortedKeys(crafts) {
		c, ok := crafts[name].(map[string]any)
		if !ok {
			continue
		}
		for _, key := range localCraftKeys {
			if _, has := c[key]; !has {
				continue
			}
			delete(c, key)
			path := prefix + "agent.crafts." + name + "." + key
			notes = append(notes, IgnoredKeyNote{Path: path, Why: path + " is ignored: set crafts." + name + "." + key + " in the local config"})
		}
	}
	return notes
}

// dropLevelEffort removes each review level's effort from tree's agent.levels
// and notes it, naming the craft key that decides one now. A block that held
// nothing else is left to the rigor mode, which the note says (D4642); the
// level is never refused for it, which would end the default branch's runs.
func dropLevelEffort(tree map[string]any) []IgnoredKeyNote {
	agent, _ := tree["agent"].(map[string]any)
	levels, _ := agent["levels"].(map[string]any)
	var notes []IgnoredKeyNote
	for _, name := range sortedKeys(levels) {
		l, ok := levels[name].(map[string]any)
		if _, has := l["effort"]; !ok || !has {
			continue
		}
		delete(l, "effort")
		path := "agent.levels." + name + ".effort"
		why := path + " is ignored: set the craft's effort in the local config"
		if !writesAKey(l) {
			why = path + " is ignored: the level follows the rigor mode; set the craft's effort in the local config"
		}
		notes = append(notes, IgnoredKeyNote{Path: path, Why: why})
	}
	return notes
}

// checkoutKind reports whether a tree's checkout: value is one of the three
// kinds the drop takes, which is the condition dropIgnoredKeys and the flag
// IgnoredWorkflowKeys reads (setsIgnoredWritten) both answer: a value that is
// no kind is dropped from neither, so it reaches the enum check that refuses
// it rather than being ignored in silence.
func checkoutKind(v any) bool {
	switch scalarText(v) {
	case CheckoutBaked, CheckoutClone, CheckoutShared:
		return true
	}
	return false
}

// scalarText is a tree leaf's YAML scalar text, "" for a leaf that is not one.
func scalarText(v any) string {
	n, ok := v.(*yaml.Node)
	if !ok || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// templateNamed is the template a workflow of a repository's file starts from as
// the file wrote it, "" for a workflow that names none.
func templateNamed(w map[string]any) string {
	n, ok := w["template"].(*yaml.Node)
	if !ok || n.Kind != yaml.ScalarNode {
		return ""
	}
	return n.Value
}

// resourcesIgnored is the one sentence a repository's workflows.*.resources
// earns: the block is read and decides nothing, and the template the workflow
// starts from sizes it (D3421). A workflow that names no template is sized by
// Fugaro's defaults, and the note names no template rather than one that decides
// nothing of that workflow's.
func resourcesIgnored(workflow, template string) string {
	if template == "" {
		return "workflows." + workflow + ".resources is ignored: Fugaro's defaults size this workflow"
	}
	return "workflows." + workflow + ".resources is ignored: template " + template + " sizes this workflow"
}

// checkoutIgnored is the one sentence a repository's workflows.*.checkout
// earns: the key retires (D3440), and every run fetches a usable baked copy or
// clones fresh, whatever the key says. It names no key path — a note a run
// prints is one line, and the resources sentence's own shape is the exception,
// not the rule — so it reads the same for whichever workflow wrote it.
func checkoutIgnored() string {
	return "the checkout key is ignored: a run fetches a usable baked copy or clones fresh"
}

// keyPaths visits the path of every key of m, the block at prefix, in key
// order: a block's own path and then each key under it.
func keyPaths(m map[string]any, prefix string, visit func(path string)) {
	for _, k := range sortedKeys(m) {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		visit(path)
		if sub, ok := m[k].(map[string]any); ok {
			keyPaths(sub, path, visit)
		}
	}
}

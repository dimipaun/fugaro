package config

import (
	"bytes"
	"maps"
	"strings"

	"gopkg.in/yaml.v3"
)

// LiftedKeyPaths is the path of every lifted key, in path order: LiftedKeys'
// own list as a caller that has no use for the homes and the sentences needs
// it, which is a fixture moving a repository's file's own keys into a project
// layer (internal/testutil's pins) rather than a reader of the contract.
//
// The slice is built per call and shared with no one: a caller may keep it, and
// nothing here hands out LiftedKeys itself.
func LiftedKeyPaths() []string {
	paths := make([]string, 0, len(LiftedKeys))
	for _, k := range LiftedKeys {
		paths = append(paths, k.Key)
	}
	return paths
}

// dropLiftedKeys is tree with every lifted key a repository's file writes
// removed, and the note of each (config.LiftedKeys, R2 of
// docs/repo-override-rulings/reconciliation.md, D3237). It is the one drop:
// the merge never sees a lifted value, so no reader downstream — the merge,
// the repository's own flags or a config a run carries — has to know a key was
// lifted in order to stop honouring it.
//
// The answer is a copy, and tree itself is left as it was written: Resolve
// judges a file's problems on the file as written (spec §4), where the lifted
// keys still decode and still validate for one release, and merges the copy —
// so the tree it drops from is never the only copy of what the file said.
//
// A block left empty by the drop goes with its keys, so a file that wrote
// nothing but lifted keys resolves exactly as one that wrote none of them:
// `ab: {rate: 0}` is the repository's own A/B opt-out (ee/ab's abBlock reads
// Config.AB's presence, D556/D557), and a block left standing beside the
// project's would keep the opt-out the drop removed. `rigor:` alone stays when
// its keys go: the block's own presence is the repository opting in
// (RepoRigorSet, setsRigor) and R2 keeps it opting in after the drop — a file
// that wrote `rigor: {default: hotfix}` still runs by the repository's own
// rules, with no level of its own.
func dropLiftedKeys(tree map[string]any) (map[string]any, []RetiredKeyNote) {
	out := copyTree(tree)
	notes, _ := dropLifted(out, "")
	return out, notes
}

// liftedRefusals are the problems release B answers for a repository's default
// branch's file: C1's sentence for every lifted key the file writes, in path
// order, and the rigor sentence below where the file is left with an empty
// rigor: block. Release B's two triggers are exactly these (XB4's launch gate,
// judged on the same pair), and each is what a file the drop already names must
// lose before a run may bootstrap from it.
//
// notes is the drop's own answer for the file as written (dropLiftedKeys), and
// own is that file the drop left, decoded: the empty-block question is the
// block's, not a key's, so it is read from the configuration a run would carry
// rather than from the bytes (RepoRigorSet, RepoRigor — repoRigorEmpty).
func liftedRefusals(notes []RetiredKeyNote, own *Config, dropped map[string]any) []Problem {
	ps := make([]Problem, 0, len(notes)+1)
	for _, n := range notes {
		// C1's sentence names the key itself and opens with its path, so it
		// stands alone and takes no Path of its own: the line reads
		// "error: <the key> is the project's choice…", not the key twice.
		ps = append(ps, Problem{Message: n.Why, Code: CodeLiftedRefused})
	}
	// A block the drop emptied because it named a lifted key earns no problem
	// of its own: the key's is the same sentence, and two lines for one thing
	// are a sentence restating another.
	if !namesRigor(notes) && repoRigorEmpty(setsRigor(dropped), own.Rigor) {
		ps = append(ps, Problem{Path: "rigor", Message: rigorEmptyWhy(), Code: CodeLiftedRefused})
	}
	return ps
}

// RefusesLiftedKeys is whether ps holds release B's refusal rather than a
// problem with the file (XB1, XB2): a caller that resolves a repository's
// default branch — the runner's own read of it, which falls back to the project
// layer's answer for a file it merely cannot use — has to tell the one from the
// other, and reads it here rather than matching a sentence (Problem.Code).
func RefusesLiftedKeys(ps []Problem) bool {
	for _, p := range ps {
		if p.Code == CodeLiftedRefused {
			return true
		}
	}
	return false
}

// namesRigor is whether the drop took a key out of the file's rigor: block,
// which is one of the two ways the block is left empty (repoRigorEmpty). The
// notes are LiftedKeys' own answers for the document, so reading their block is
// no second list of what is lifted: a note is a lifted key the file wrote.
func namesRigor(notes []RetiredKeyNote) bool {
	for _, n := range notes {
		if block, _, ok := strings.Cut(n.Path, "."); ok && block == "rigor" {
			return true
		}
	}
	return false
}

// rigorEmptyWhy is the sentence an empty rigor: block earns, which is
// rigor.default's own (LiftedKeys): the block writes no key, so C1 holds no
// sentence for it, and what a person has to do with either is the same — their
// level is the project's `rigor.repos.<owner/name>` entry now. It is read from
// the list rather than written again, so the one sentence stays one sentence;
// the problem's Path is the block the file writes, never rigor.default, which
// the file does not write.
func rigorEmptyWhy() string {
	k, _ := liftedRow("rigor.default")
	return k.Why
}

// RigorEmptyWhy is rigorEmptyWhy for a caller outside this package that refuses
// the block itself rather than a key of it: release B's launch and its validate
// print this sentence where a repository's file writes a rigor: block that
// leaves the repository nothing of its own (XB2, XB6). It is the same sentence
// the refusal's own problem carries, read from the same row, so a person reads
// one text wherever the block is met.
func RigorEmptyWhy() string { return rigorEmptyWhy() }

// repoRigorEmpty is whether a repository's own file writes a rigor: key that
// leaves the repository nothing of its own: the key stands (set) and what it
// holds is nothing — the explicit null (r nil), an empty block, or a block whose
// every member was a lifted key, which the drop leaves standing where the block
// was (dropLiftedKeys). The scalar shorthand `rigor: critical` is not one: it
// writes default, and W1's S1 pin keeps it the form a repository may still
// write.
func repoRigorEmpty(set bool, r *Rigor) bool {
	if !set {
		return false
	}
	return r == nil || (r.Default == "" && len(r.Areas) == 0)
}

// copyTree is tree with every mapping under it copied and the leaves shared: a
// *yaml.Node is read and never written once it is in the tree, so the copy is
// a tree of its own to delete keys from (dropLifted) while the nodes the file
// wrote stay the ones both trees go on to marshal.
func copyTree(tree map[string]any) map[string]any {
	out := make(map[string]any, len(tree))
	for k, v := range tree {
		if sub, ok := v.(map[string]any); ok {
			v = copyTree(sub)
		}
		out[k] = v
	}
	return out
}

// dropLifted is dropLiftedKeys at one mapping, and says whether anything under
// it was dropped, which is what lets its caller take a block the drop emptied.
func dropLifted(m map[string]any, path string) ([]RetiredKeyNote, bool) {
	var notes []RetiredKeyNote
	dropped := false
	for _, k := range sortedKeys(m) {
		p := k
		if path != "" {
			p = path + "." + k
		}
		if row, ok := liftedRow(p); ok {
			delete(m, k)
			notes = append(notes, RetiredKeyNote{Path: p, Why: row.Why})
			dropped = true
			continue
		}
		sub, ok := m[k].(map[string]any)
		if !ok {
			continue
		}
		subNotes, subDropped := dropLifted(sub, p)
		notes = append(notes, subNotes...)
		dropped = dropped || subDropped
		if subDropped && len(sub) == 0 && p != "rigor" {
			delete(m, k)
		}
	}
	return notes, dropped
}

// decodeTree is decodeRepo's strict decode over the tree Resolve has dropped
// the lifted keys from instead of a file's own bytes: yaml.Marshal writes the
// tree's nodes back as the text and tag they were written with, so what comes
// out is the file minus the keys it may no longer decide. Both callers have
// read the same document with decodeRepo already, so a problem here is not
// expected and carries no line of either file — the layer arm's own decode
// says so in the same words.
func decodeTree(tree map[string]any) (*Config, []Problem) {
	// The retired agent auth key is dropped here too (RA20): the keep-retired arm
	// still carries it for the migration, and AgentOf decodes a tree that still
	// writes it, so the field would be refused as an unknown key without this.
	tree, _ = dropRetiredAuth(tree)
	tree = dropRetiredGrades(tree)
	if _, ok := tree["merge"]; ok {
		tree = maps.Clone(tree)
		delete(tree, "merge")
	}
	out, err := yaml.Marshal(tree)
	if err != nil {
		return nil, []Problem{{Message: "resolving: " + err.Error()}}
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(out))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		ps := yamlProblems(err)
		for i := range ps {
			ps[i].Line, ps[i].Message = 0, "resolving: "+ps[i].Message
		}
		return nil, ps
	}
	// The skill lists leave the crafts here too (R1): the arm that resolved
	// from a tree hands a run a config whose crafts carry none.
	c.liftCraftSkills()
	return &c, nil
}

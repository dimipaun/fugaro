package config

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestLiftedKeyRefusedOnTheDefaultBranch is release B's own red step (XB1,
// D3298, R2): a file the reader knows is a repository's default branch's own —
// ResolveDefaultBranch — is refused for every lifted key it writes, with C1's
// sentence and nothing else, and resolves no further, so nothing downstream
// sees a config a repository's own key decided.
//
// The document writes every key of LiftedKeys (refuseFile), so the refusal
// answers one problem per key: a key the list holds that this does not refuse
// is one still dropped on the default branch as it is on a branch, which is the
// drop release B exists to end. The rigor: block the drop empties is not a
// second problem: the sentence a person reads for it is the one its keys
// already carry.
//
// Mutation (make resolve ignore refuseLifted): the refusal comes back empty and
// this test names the first silent key.
func TestLiftedKeyRefusedOnTheDefaultBranch(t *testing.T) {
	file := refuseFile(t)
	cfg, res, ps := ResolveDefaultBranch(file, nil)
	if cfg != nil || res != nil {
		t.Errorf("a default branch's file that writes every lifted key resolved to a config (%v) and a resolution (%v), want the problems alone", cfg, res)
	}
	if len(ps) != len(LiftedKeys) {
		t.Fatalf("a default branch's file that writes every lifted key earns %d problems (%+v), want %d — one per lifted key", len(ps), ps, len(LiftedKeys))
	}
	for i, k := range LiftedKeys {
		if ps[i].Message != k.Why {
			t.Errorf("problem %d reads %q, want the lifted key %s's own sentence %q", i, ps[i].Message, k.Key, k.Why)
		}
		// C1's sentence opens with the key's own path, so it stands alone and
		// takes no Path: a line carrying one would read the key twice.
		if ps[i].Path != "" {
			t.Errorf("problem %d carries the path %q, want none: C1's sentence names the key itself", i, ps[i].Path)
		}
	}
}

// TestLiftedKeyIgnoredOnAnOlderRef is the other half of R2: the ref a follow-up
// bases on, a review's, or a --ref branch keeps release A's behaviour exactly —
// the lifted key is dropped from the config a run carries, the resolution names
// it with C1's sentence, and no problem is reported. A branch under review may
// write a key the project owns; the run that resolves it never honours it.
func TestLiftedKeyIgnoredOnAnOlderRef(t *testing.T) {
	file := refuseFile(t)
	cfg, res, ps := Resolve(file, nil)
	if len(ps) > 0 {
		t.Fatalf("a branch's file that writes every lifted key is refused: %+v", ps)
	}
	if cfg == nil || res == nil {
		t.Fatal("a branch's file that writes every lifted key resolved to nothing")
	}
	if len(res.Lifted) != len(LiftedKeys) {
		t.Fatalf("the resolution names %d lifted keys, want %d: the drop's notes are how a reader tells a person what the file wrote", len(res.Lifted), len(LiftedKeys))
	}
	for i, k := range LiftedKeys {
		if res.Lifted[i].Path != k.Key || res.Lifted[i].Why != k.Why {
			t.Errorf("note %d is %s (%q), want %s (%q)", i, res.Lifted[i].Path, res.Lifted[i].Why, k.Key, k.Why)
		}
		// Dropped is set by no layer: a key the repository's file wrote and the
		// drop removed is in no Sources entry.
		if src := res.SourceOf(k.Key); src != SourceDefault {
			t.Errorf("%s resolves from %s, and the drop removed it from every layer", k.Key, src)
		}
	}
	if cfg.Agent.Model != "" || cfg.Agent.Models.Coder != "" || cfg.Agent.Crafts.Coder.Model != "" ||
		(cfg.Agent.Levels.L2 != nil && cfg.Agent.Levels.L2.Model != "") {
		t.Errorf("the config a run carries holds a repository's own model choice: %+v", cfg.Agent)
	}
	if cfg.AB != nil {
		t.Errorf("Config.AB is %+v, want the drop's nil: ab.rate is the project's (D3237)", cfg.AB)
	}
	// The block's own values went with the keys; the block still standing is
	// release A's opt-in (RepoRigorSet, R2), which release B refuses instead.
	if cfg.RepoRigor != nil && (cfg.RepoRigor.Default != "" || len(cfg.RepoRigor.Areas) != 0) {
		t.Errorf("the config a run carries holds the file's own rigor: values: %+v", cfg.RepoRigor)
	}
}

// TestEmptyRigorBlockRefusedOnTheDefaultBranch is release B's second trigger
// (XB1; XB3 reads the same pair, and XB4's launch gate): a rigor: key that
// leaves the repository nothing of its own — the empty block, the explicit
// null, and a block whose every member is a lifted key — is refused on the
// default branch, at the block the file writes, with rigor.default's own
// sentence: C1 holds no sentence for a block, and what a person has to do with
// either is the same. The scalar shorthand `rigor: critical` is not one — it
// writes a default, so it stays the one form a repository may still write
// (S1's pin) — and neither is a file that writes no rigor: key at all.
//
// A block a lifted key emptied is refused for that key alone: its own problem
// already names it, and a second line saying the same thing restates a
// sentence.
func TestEmptyRigorBlockRefusedOnTheDefaultBranch(t *testing.T) {
	rigor, ok := liftedRow("rigor.default")
	if !ok {
		t.Fatal("rigor.default is no Scopes row")
	}
	for _, tc := range []struct {
		what  string
		write string
		// keys are the lifted keys the writing holds, in path order: what the
		// drop names, each with its own sentence.
		keys []string
		// block is whether the empty rigor: block is itself the trigger, so the
		// refusal carries the block's path beside its sentence.
		block bool
	}{
		{what: "the empty block", write: "rigor: {}\n", block: true},
		{what: "the explicit null", write: "rigor:\n", block: true},
		{what: "a block a lifted key empties", write: "rigor: {default: hotfix}\n", keys: []string{"rigor.default"}},
		{what: "a block whose areas are lifted", write: "rigor: {areas: [{name: repo-area, match: 'src/**', level: pro}]}\n", keys: []string{"rigor.areas"}},
		{what: "a block of lifted keys only", write: "rigor: {default: hotfix, areas: [{name: repo-area, match: 'src/**', level: pro}]}\n", keys: []string{"rigor.areas", "rigor.default"}},
		{what: "the scalar shorthand", write: "rigor: critical\n"},
		{what: "no rigor: key at all", write: ""},
	} {
		file := []byte(liftFileHead + tc.write + liftFileWorkflows)
		_, _, ps := ResolveDefaultBranch(file, nil)
		want := len(tc.keys)
		if tc.block {
			want++
		}
		if len(ps) != want {
			t.Errorf("%s on the default branch earns %d problems (%+v), want %d", tc.what, len(ps), ps, want)
			continue
		}
		for i, key := range tc.keys {
			row, _ := liftedRow(key)
			if ps[i].Message != row.Why {
				t.Errorf("%s: problem %d reads %q, want %s's own sentence %q", tc.what, i, ps[i].Message, key, row.Why)
			}
		}
		if tc.block {
			last := ps[len(ps)-1]
			if last.Path != "rigor" {
				t.Errorf("%s is refused at the path %q, want the block the file writes (rigor)", tc.what, last.Path)
			}
			if last.Message != rigor.Why {
				t.Errorf("%s is refused with %q, want rigor.default's own sentence %q", tc.what, last.Message, rigor.Why)
			}
		}
		// The same file on any other ref: the drop and its notes, and no
		// problem — the block stands as the repository wrote it for the gates
		// that read it.
		_, res, ps := Resolve(file, nil)
		if len(ps) > 0 {
			t.Errorf("%s on another ref is refused: %+v", tc.what, ps)
			continue
		}
		var got []string
		for _, n := range res.Lifted {
			got = append(got, n.Path)
		}
		if !slices.Equal(got, tc.keys) {
			t.Errorf("%s on another ref names %v, want the keys %v", tc.what, got, tc.keys)
		}
	}
}

// refuseFile is a repository's own file that writes every key of LiftedKeys,
// each with a value the file's own decoder accepts, and that resolves once the
// drop has taken them — so the problems the two tests above read are the lift's
// own work and never a broken document.
//
// The document is built from LiftedKeys itself, so a key added to the list is
// written here the moment it is added, and the test asserts the notes come back
// one per key: a key whose value this cannot write fails there rather than
// going unjudged.
func refuseFile(t *testing.T) []byte {
	t.Helper()
	root := map[string]any{}
	for _, k := range LiftedKeys {
		at := root
		parts := strings.Split(k.Key, ".")
		for _, p := range parts[:len(parts)-1] {
			sub, ok := at[p].(map[string]any)
			if !ok {
				sub = map[string]any{}
				at[p] = sub
			}
			at = sub
		}
		at[parts[len(parts)-1]] = refuseValue(k.Key)
	}
	body, err := yaml.Marshal(root)
	if err != nil {
		t.Fatalf("marshalling a document that writes every lifted key: %v", err)
	}
	file := []byte(liftFileHead + string(body) + liftFileWorkflows)
	if got := LiftedKeyNotes(file); len(got) != len(LiftedKeys) {
		t.Fatalf("the document writes %d lifted keys (%+v), want %d: every key of the list has to be written here for the refusal to be judged on it", len(got), got, len(LiftedKeys))
	}
	return file
}

// refuseValue is the value refuseFile writes for one lifted key: the file's own
// value, in the only shape its decoder takes — a model name for the seventeen
// model keys, the one rate a repository may write (validateRepoAB), and a level
// and an area rule for rigor's two.
func refuseValue(key string) any {
	switch key {
	case "ab.rate":
		return 0
	case "rigor.default":
		return "hotfix"
	case "rigor.areas":
		return []map[string]any{{"name": "repo-area", "match": "src/**", "level": "pro"}}
	default:
		return "repo-9"
	}
}

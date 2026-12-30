package config

import (
	"slices"
	"strings"
	"testing"
)

// dead_keys_test.go is L13's own test (module `dead-keys`, D3299): the keys
// that are dead in a repository's own fugaro.yaml — the escalation ladder's two
// grade models, which D3237 moves to the project (C1, S1), and
// agent.compression, which no value but off survives (F16) — and the grade rows
// that stay somebody else's: model-credentials-routing's two `.access` rows,
// named until that plan's own release 2, which drops them (R11, X2).
//
// What the drop does is TestResolveDropsLiftedKeys' business, one case per
// lifted key; what these tests hold is the scope table beside it — which row
// may still say InRepo, and what the row a person reads says the drop is.

// TestRepoModelGradesModelDropped: a repository's own model_grades.<grade>.model
// is dropped before the merge and named where it was written, in both arms of
// Resolve, and its row says so — the drop is the lift's and names the key, not
// the merge recording a value (R2, R11). Release B takes InRepo off the row
// (XB1): the key is one a file may no longer write, which is why the naming has
// a place to be read and why the default branch is refused rather than named.
//
// Mutation (honour the repository's grade again, drop the naming, or write the
// merge back into the row): this test fails.
func TestRepoModelGradesModelDropped(t *testing.T) {
	const grades = "model_grades:\n  strong: {model: repo-9, access: pool-b}\n  strongest: {model: repo-10}\n"
	for _, arm := range []struct {
		what  string
		layer *ProjectRepos
	}{
		{"without a layer", nil},
		{"with a layer that still writes grades", mustLayer(t, liftLayerHead+"defaults: {model_grades: {strong: {model: proj-5}}}\n")},
	} {
		_, res, ps := Resolve([]byte(liftFileHead+grades+liftFileWorkflows), arm.layer)
		if len(ps) > 0 {
			t.Fatalf("%s: %v", arm.what, ps)
		}
		var named []string
		for _, n := range res.Lifted {
			named = append(named, n.Path)
		}
		if want := []string{"model_grades.strong.model", "model_grades.strongest.model"}; !slices.Equal(named, want) {
			t.Errorf("%s: the resolution names %v, want the two grade models, %v", arm.what, named, want)
		}
		// The access beside the model folds away with the block (D4577).
		if len(res.Retired) != 0 {
			t.Errorf("%s: the retired keys are %v, want none", arm.what, res.Retired)
		}
	}

	for _, key := range []string{"model_grades.strong.model", "model_grades.strongest.model"} {
		row, ok := ScopeOf(key)
		if !ok {
			t.Fatalf("%s has no Scopes row", key)
		}
		if row.In != InNoLayer {
			t.Errorf("%s: In = %v, want no layer: the grades are retired, and release B refuses a file that writes one on the default branch and drops and names it anywhere else (XB1)", key, row.In)
		}
		if row.Retired != 0 {
			t.Errorf("%s is marked Retired %v: a lifted key is not a retired one (R1)", key, row.Retired)
		}
		if !strings.Contains(row.Why, "dropped and named") {
			t.Errorf("%s: the row says %q, want the drop and the naming of it — nobody reads a grade the file wrote, so what a person is owed is the sentence, not a merge that recorded a value", key, row.Why)
		}
	}
}

// TestCompressionLeavesARepositoryFile: agent.compression is refused at any
// value but the empty one it already defaults to (config.Validate), so no
// repository decides it and its row loses InRepo (F16) — the layer a template is
// written in is out for its own reason, the bucket object agent.oauth_token
// already distrusts, and the override is what is left.
//
// Mutation (put InRepo back on the row, or retire the key instead): this test
// fails.
func TestCompressionLeavesARepositoryFile(t *testing.T) {
	row, ok := ScopeOf("agent.compression")
	if !ok {
		t.Fatal("agent.compression has no Scopes row")
	}
	if row.In != InOverride {
		t.Errorf("agent.compression: In = %v, want %v alone: a repository's file no longer sets a key whose only admitted value is the default (F16)", row.In, InOverride)
	}
	if row.Retired != 0 {
		t.Errorf("agent.compression is marked Retired %v: the key is refused where it is written, not named and honoured (D3063)", row.Retired)
	}
	if row.Why == "" {
		t.Error("agent.compression: the row says nothing, and the layers beside it are the whole of why a repository may not set it")
	}
}

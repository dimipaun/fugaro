package cli

//fugaro:labels verify

// verify_shard_test.go is test-shards T5 (docs/test-shards/spec.md §3,
// reconciliation R7): `fugaro verify test --shard a,b` narrows an intermediate
// verify to the named shards of a sharded workflow. The pick is verify.Run's
// (T3, Options.Pick); this command splits the flag and hands it over, and
// verify.Run refuses it where it does not apply: over the final verify, over a
// rerun, over a workflow without shards, and for a name the workflow does not
// have.

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// shardRepo is a clean checkout whose state dir carries sharded settings, for a
// CLI verify to run against.
func shardRepo(t *testing.T, shards []verify.Shard) (repo, state string) {
	t.Helper()
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, map[string]string{"README.md": "x\n"})
	parent := t.TempDir()
	repo = filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repo)
	state = t.TempDir()
	base := testutil.Git(t, repo, "rev-parse", "HEAD")
	if err := verify.WriteSettings(state, verify.Settings{
		RepoDir: repo, Build: "true", Test: "exit 0", TimeoutS: 60,
		Shards: shards, BaseSHA: base,
	}); err != nil {
		t.Fatal(err)
	}
	return repo, state
}

// TestVerifyShardFlag: --shard reaches verify.Run as its pick, so exactly the
// named shards run and the record says it was picked.
//
// Mutation (drop Pick from the Options literal): the pick never arrives, every
// shard runs, and the record's Picked is false.
func TestVerifyShardFlag(t *testing.T) {
	_, state := shardRepo(t, []verify.Shard{
		{Name: "cli", Run: []string{"true"}},
		{Name: "sync", Run: []string{"true"}},
	})
	t.Setenv("FUGARO_STATE_DIR", state)
	if _, _, err := execute(t, "verify", "test", "--shard", "cli"); err != nil {
		t.Fatalf("verify test --shard cli: %v", err)
	}
	recs, err := verify.Records(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("records = %d, want 1", len(recs))
	}
	rec := recs[0]
	if !rec.Picked {
		t.Fatalf("record Picked = false, want true: the pick did not reach verify.Run")
	}
	ran := map[string]bool{}
	for _, s := range rec.Shards {
		ran[s.Name] = s.Ran
	}
	if !ran["cli"] || ran["sync"] {
		t.Fatalf("shards ran = %v, want cli only", ran)
	}
}

// TestVerifyShardRefusals: verify.Run refuses the pick with --final, with
// --rerun-failed, on a workflow without shards and for an unknown name, each in
// one line under 140 characters (R7).
func TestVerifyShardRefusals(t *testing.T) {
	sharded := []verify.Shard{{Name: "cli", Run: []string{"true"}}, {Name: "sync", Run: []string{"true"}}}
	cases := []struct {
		name   string
		shards []verify.Shard
		args   []string
		want   string
	}{
		{"final", sharded, []string{"verify", "test", "--shard", "cli", "--final"}, "--shard does not apply to --final"},
		{"rerun", sharded, []string{"verify", "test", "--shard", "cli", "--rerun-failed"}, "--shard does not apply to --rerun-failed"},
		{"unsharded", nil, []string{"verify", "test", "--shard", "cli"}, "no test shards"},
		{"unknown", sharded, []string{"verify", "test", "--shard", "nope"}, "unknown shard"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, state := shardRepo(t, tc.shards)
			t.Setenv("FUGARO_STATE_DIR", state)
			_, _, err := execute(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "\n") {
				t.Fatalf("refusal is not one line: %q", err)
			}
			if n := len([]rune(err.Error())); n > 140 {
				t.Fatalf("refusal is %d characters, over the 140 a message gets: %q", n, err)
			}
		})
	}
}

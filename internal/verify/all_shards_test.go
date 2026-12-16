package verify

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAllShardsTest: AllShards runs every test shard, why "all", whatever the
// change, a failing earlier record or a pick (R10).
func TestAllShardsTest(t *testing.T) {
	f := setup(t)
	failFile := filepath.Join(t.TempDir(), "fail")
	base := changeBase(t, f)
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "api", ShardWhen{Changed: []string{"api/**"}}, never(t)),
		togglingShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, never(t)),
		togglingShard(t, "unit", ShardWhen{}, failFile),
	}, base, nil))
	if err := os.WriteFile(failFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if first.Passed || shardOf(t, first, "api").Ran {
		t.Fatalf("setup: record = %+v", first)
	}
	if err := os.Remove(failFile); err != nil {
		t.Fatal(err)
	}
	commitFile(t, f, "later.txt") // the failing record now sits on an ancestor head
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, AllShards: true, Pick: []string{"unit"}})
	if !rec.Passed || rec.Scope != ScopeSince || len(rec.Retried) != 0 {
		t.Fatalf("record = %+v", rec)
	}
	for _, n := range []string{"api", "e2e", "unit"} {
		if r := shardOf(t, rec, n); !r.Ran || r.Why != whyAll || r.Tests != 1 {
			t.Fatalf("%s = %+v", n, r)
		}
	}
}

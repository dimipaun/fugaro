package verify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestBeforeShardsGetsTheSelectedNames(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, f.repoDir, map[string]string{"cli/a.txt": "x\n"})
	testutil.Git(t, f.repoDir, "add", "-A")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "-m", "changes")
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
		togglingShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, never(t)),
		togglingShard(t, "unit", ShardWhen{}, never(t)),
	}, base, nil))

	var got [][]string
	runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true,
		BeforeShards: func(_ context.Context, names []string) { got = append(got, names) }})
	if len(got) != 1 || !slices.Equal(got[0], []string{"cli", "unit"}) {
		t.Fatalf("hook calls = %v, want one with [cli unit]", got)
	}
}

func TestBeforeShardsRerunGetsTheFailedShards(t *testing.T) {
	f := setup(t)
	fail := filepath.Join(t.TempDir(), "fail")
	writeShards(t, f, shardedSettings(f, []Shard{
		rerunShard(t, "cli", ShardWhen{}, fail),
		rerunShard(t, "sync", ShardWhen{}, never(t)),
	}, "", nil))
	if err := os.WriteFile(fail, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})

	var got [][]string
	runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true,
		BeforeShards: func(_ context.Context, names []string) { got = append(got, names) }})
	if len(got) != 1 || !slices.Equal(got[0], []string{"cli"}) {
		t.Fatalf("hook calls = %v, want one with [cli]", got)
	}
}

func TestBeforeShardsRunsBeforeTheClock(t *testing.T) {
	f := setup(t)
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "unit", ShardWhen{}, never(t)),
	}, "", nil))

	calls, atHook := 0, -1
	rec, err := Run(context.Background(), Options{
		StateDir: f.stateDir, Kind: KindTest, Final: true, Stdout: io.Discard, Stderr: io.Discard,
		Now:          func() time.Time { calls++; return time.Now() },
		BeforeShards: func(context.Context, []string) { atHook = calls },
	})
	if err != nil || !rec.Passed {
		t.Fatalf("err=%v record=%+v", err, rec)
	}
	if atHook != 0 {
		t.Fatalf("the clock was read %d times before the hook, want 0", atHook)
	}
}

func TestBeforeShardsNotCalledWhenNoneRun(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "docs/readme.md")
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
	}, base, nil))

	called := false
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true,
		BeforeShards: func(context.Context, []string) { called = true }})
	if called || rec.Selection != selectionNone {
		t.Fatalf("called=%v selection=%q, want no call and %q", called, rec.Selection, selectionNone)
	}
}

func TestNoHookIsTheOldBehaviour(t *testing.T) {
	f := setup(t)
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "unit", ShardWhen{}, never(t)),
	}, "", nil))
	if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true}); !rec.Passed || !shardOf(t, rec, "unit").Ran {
		t.Fatalf("record = %+v, want unit ran and passed", rec)
	}
}

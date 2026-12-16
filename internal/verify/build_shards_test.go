package verify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// buildShard is a shard that appends its name to marks and dumps the selection
// and launch variables it was handed.
func buildShard(t *testing.T, name string, when ShardWhen, marks string) Shard {
	t.Helper()
	body := "echo " + name + " >> " + shellQuote(marks) + "\n" +
		"env | grep -E '^(FUGARO_VERIFY_|RUN_E2E=)' > " + shellQuote(marks+"."+name+".env") + "\n" +
		"mkdir -p build/" + name + "\n" +
		"echo '<testsuite><testcase classname=\"x\" name=\"t\"/></testsuite>' > build/" + name + "/TEST.xml\n"
	return Shard{Name: name, Run: []string{scriptFile(t, name+"-build.sh", body)}, When: when}
}

func buildSettings(f fixture, shards []Shard, base string, env map[string]string) Settings {
	s := shardedSettings(f, nil, base, env)
	s.BuildShards = shards
	s.Build = "false" // a reader that runs Build instead of the shards fails the test
	return s
}

func buildRun(t *testing.T, f fixture, o Options) Record {
	t.Helper()
	o.StateDir, o.Kind = f.stateDir, KindBuild
	return runOpts(t, o)
}

func readMarks(t *testing.T, marks string) []string {
	t.Helper()
	b, err := os.ReadFile(marks)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

func changeBase(t *testing.T, f fixture) string {
	t.Helper()
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, f.repoDir, map[string]string{"cli/a.txt": "x\n"})
	testutil.Git(t, f.repoDir, "add", "-A")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "-m", "changes")
	return base
}

func TestBuildShardsSelectByChange(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	base := changeBase(t, f)
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, marks),
		buildShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, marks),
	}, base, nil))
	rec := buildRun(t, f, Options{})
	if got := readMarks(t, marks); !slices.Equal(got, []string{"cli"}) {
		t.Fatalf("ran %v, want [cli]", got)
	}
	if r := shardOf(t, rec, "cli"); !r.Ran || r.Why != whyChanged || !r.Passed {
		t.Fatalf("cli = %+v", r)
	}
	if r := shardOf(t, rec, "sync"); r.Ran {
		t.Fatalf("sync = %+v, want skipped", r)
	}
	if !rec.Passed || rec.Kind != KindBuild {
		t.Fatalf("record = %+v", rec)
	}
}

func TestBuildShardsAlwaysWholeChange(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	base := changeBase(t, f)
	// A later passing build must not move the base: build records do not chain.
	if err := writeRecord(f.stateDir, &Record{Kind: KindBuild, HeadSHA: testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), CleanTree: true, Passed: true}); err != nil {
		t.Fatal(err)
	}
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "all", ShardWhen{}, marks),
		buildShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, marks),
	}, base, nil))
	rec := buildRun(t, f, Options{})
	if r := shardOf(t, rec, "all"); !r.Ran || r.Why != whyAlways {
		t.Fatalf("all = %+v", r)
	}
	if r := shardOf(t, rec, "cli"); !r.Ran || r.Why != whyChanged {
		t.Fatalf("cli = %+v, want selected by the whole change", r)
	}
}

func TestBuildShardPick(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "a", ShardWhen{}, marks),
		buildShard(t, "b", ShardWhen{}, marks),
	}, "", nil))
	rec := buildRun(t, f, Options{Pick: []string{"b"}})
	if got := readMarks(t, marks); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("ran %v, want [b]", got)
	}
	if !rec.Picked || shardOf(t, rec, "b").Why != whyPicked || shardOf(t, rec, "a").Ran {
		t.Fatalf("record = %+v", rec)
	}
	o := Options{StateDir: f.stateDir, Kind: KindBuild, Stdout: io.Discard, Stderr: io.Discard}
	for pick, want := range map[string]string{"nope": `unknown shard "nope"; this workflow has: a, b`} {
		o.Pick = []string{pick}
		if _, err := Run(context.Background(), o); err == nil || err.Error() != want {
			t.Fatalf("pick %s: err = %v", pick, err)
		}
	}
	o.Pick, o.Final = []string{"a"}, true
	if _, err := Run(context.Background(), o); err == nil {
		t.Fatal("--final over build accepted")
	}
	o.Pick, o.Final, o.Kind = []string{"a"}, false, KindLint
	if err := Validate(o); err == nil || !strings.Contains(err.Error(), "only applies to test or build") {
		t.Fatalf("lint pick err = %v", err)
	}
	s := buildSettings(f, nil, "", nil)
	s.Build = "true"
	writeShards(t, f, s)
	o.Kind = KindBuild
	if err := Validate(o); err == nil || !strings.Contains(err.Error(), "no build shards") {
		t.Fatalf("unsharded build pick err = %v", err)
	}
}

func TestBuildShardNoBaseRunsAll(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, marks),
		buildShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, marks),
	}, "", nil))
	rec := buildRun(t, f, Options{})
	if got := readMarks(t, marks); !slices.Equal(got, []string{"cli", "sync"}) {
		t.Fatalf("ran %v, want both", got)
	}
	if shardOf(t, rec, "cli").Why != whyAll {
		t.Fatalf("why = %q", shardOf(t, rec, "cli").Why)
	}
}

func TestBuildShardEnvSelects(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, marks),
		buildShard(t, "other", ShardWhen{Env: []string{"OTHER"}}, marks),
	}, "", map[string]string{"RUN_E2E": "1"}))
	rec := buildRun(t, f, Options{})
	if r := shardOf(t, rec, "e2e"); !r.Ran || r.Why != whyEnv {
		t.Fatalf("e2e = %+v", r)
	}
	if shardOf(t, rec, "other").Ran {
		t.Fatal("other ran without its variable")
	}
}

func TestBuildShardEnvNotHanded(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	writeShards(t, f, buildSettings(f, []Shard{buildShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, marks)}, "", map[string]string{"RUN_E2E": "1"}))
	s, _ := LoadSettings(f.stateDir)
	s.VerifyRun, s.VerifyPackages = "TestX", "./pkg"
	writeShards(t, f, s)
	buildRun(t, f, Options{Env: append(os.Environ(), EnvBase+"=outer", EnvScope+"=run")})
	b, err := os.ReadFile(marks + ".e2e.env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "" {
		t.Fatalf("a build shard was handed %q", b)
	}
}

func TestBuildShardRecordFields(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	base := changeBase(t, f)
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, marks),
		buildShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, marks),
	}, base, map[string]string{"RUN_E2E": "1"}))
	s, _ := LoadSettings(f.stateDir)
	s.VerifyRun, s.VerifyPackages = "TestX", "./pkg"
	writeShards(t, f, s)
	for _, o := range []Options{{}, {Pick: []string{"cli"}}} {
		rec := buildRun(t, f, o)
		if rec.Scope != "" || rec.BaseSHA != nil || rec.Selection != "" || rec.ScopeFilter != "" || rec.ShardEnv != nil || rec.Warning != "" || rec.Tests != 0 {
			t.Fatalf("record holds selection state: %+v", rec)
		}
		if rec.Picked != (len(o.Pick) > 0) {
			t.Fatalf("picked = %v", rec.Picked)
		}
	}
}

func TestBuildShardsNoneSelected(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	base := changeBase(t, f)
	writeShards(t, f, buildSettings(f, []Shard{buildShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, marks)}, base, nil))
	rec := buildRun(t, f, Options{})
	if !rec.Passed || rec.Selection != "" || rec.BaseSHA != nil || rec.Scope != "" || shardOf(t, rec, "sync").Ran || len(readMarks(t, marks)) != 0 {
		t.Fatalf("record = %+v", rec)
	}
}

func TestBuildShardsAll(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	base := changeBase(t, f)
	writeShards(t, f, buildSettings(f, []Shard{
		buildShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, marks),
		buildShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, marks),
	}, base, nil))
	rec := buildRun(t, f, Options{AllShards: true})
	for _, n := range []string{"sync", "e2e"} {
		if r := shardOf(t, rec, n); !r.Ran || r.Why != whyAll {
			t.Fatalf("%s = %+v", n, r)
		}
	}
}

func TestBuildShardsSkipHook(t *testing.T) {
	f := setup(t)
	marks := filepath.Join(t.TempDir(), "marks")
	writeShards(t, f, buildSettings(f, []Shard{buildShard(t, "a", ShardWhen{}, marks)}, "", nil))
	calls := 0
	buildRun(t, f, Options{BeforeShards: func(context.Context, []string) { calls++ }})
	if calls != 0 {
		t.Fatalf("hook called %d times", calls)
	}
}

func TestBuildShardNoReportWarning(t *testing.T) {
	f := setup(t)
	sh := Shard{Name: "a", Run: []string{"true"}}
	writeShards(t, f, buildSettings(f, []Shard{sh}, "", nil))
	rec := buildRun(t, f, Options{})
	if rec.Warning != "" || !rec.Passed {
		t.Fatalf("record = %+v", rec)
	}
}

func TestBuildShardFailureFails(t *testing.T) {
	f := setup(t)
	writeShards(t, f, buildSettings(f, []Shard{{Name: "a", Run: []string{"exit 3"}}, {Name: "b", Run: []string{"true"}}}, "", nil))
	rec := buildRun(t, f, Options{})
	if rec.Passed || rec.ExitCode != 3 || !shardOf(t, rec, "b").Ran {
		t.Fatalf("record = %+v", rec)
	}
}

func TestBuildShardRerunRefused(t *testing.T) {
	f := setup(t)
	writeShards(t, f, buildSettings(f, []Shard{{Name: "a", Run: []string{"true"}}}, "", nil))
	_, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindBuild, Rerun: true, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "--rerun-failed only applies to test") {
		t.Fatalf("err = %v", err)
	}
}

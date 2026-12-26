package verify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// shardedSettings is the fixture's settings with the shards and base under
// test: every field the non-sharded fixture sets, plus Shards, BaseSHA and
// ShardEnv.
func shardedSettings(f fixture, shards []Shard, base string, env map[string]string) Settings {
	return Settings{
		RepoDir: f.repoDir, Build: "sh build.sh", Test: "exit 0",
		Reports: []string{"build/*/TEST.xml"}, ReportsDeclared: true, TimeoutS: 60,
		Shards: shards, BaseSHA: base, ShardEnv: env,
	}
}

// writeShards installs settings under test in the fixture's state dir.
func writeShards(t *testing.T, f fixture, s Settings) {
	t.Helper()
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
}

// togglingShard is a shard whose command reports one test — cli.t for the shard
// cli — failing while failFile exists. Its report goes under build/<name>/, so
// one shard's fresh reports are never another's.
func togglingShard(t *testing.T, name string, when ShardWhen, failFile string) Shard {
	t.Helper()
	pass := `<testsuite name="` + name + `"><testcase classname="` + name + `" name="t"/></testsuite>`
	fail := `<testsuite name="` + name + `"><testcase classname="` + name + `" name="t"><failure message="boom"/></testcase></testsuite>`
	body := "mkdir -p build/" + name + "\n" +
		"if [ -f " + shellQuote(failFile) + " ]; then\n" +
		"  printf '%s\\n' " + shellQuote(fail) + " > build/" + name + "/TEST.xml\n" +
		"  exit 1\n" +
		"fi\n" +
		"printf '%s\\n' " + shellQuote(pass) + " > build/" + name + "/TEST.xml\n"
	return Shard{
		Name:    name,
		Run:     []string{scriptFile(t, name+".sh", body)},
		When:    when,
		Reports: []string{"build/" + name + "/*.xml"},
	}
}

// rerunShard is a shard whose own rerun_failed writes a passing report for the
// test its failing run recorded, and whose plain run is run together with it.
func rerunShard(t *testing.T, name string, when ShardWhen, failFile string) Shard {
	t.Helper()
	sh := togglingShard(t, name, when, failFile)
	pass := `<testsuite name="` + name + `"><testcase classname="` + name + `" name="t"/></testsuite>`
	body := "mkdir -p build/" + name + "\nprintf '%s\\n' " + shellQuote(pass) + " > build/" + name + "/TEST.xml\n"
	sh.RerunFailed = &config.RerunFailed{Command: scriptFile(t, name+"-rerun.sh", body), Each: "{id}"}
	return sh
}

// never is a fail file that never exists, so a shard runs and passes.
func never(t *testing.T) string { return filepath.Join(t.TempDir(), "never") }

func runOpts(t *testing.T, o Options) Record {
	t.Helper()
	o.Stdout, o.Stderr = io.Discard, io.Discard
	rec, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// shardOf returns the record's result for one shard.
func shardOf(t *testing.T, rec Record, name string) ShardResult {
	t.Helper()
	for _, s := range rec.Shards {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("record has no shard %q: %+v", name, rec.Shards)
	return ShardResult{}
}

// commitFile commits one file so HEAD moves past a base taken before it.
func commitFile(t *testing.T, f fixture, path string) {
	t.Helper()
	testutil.WriteFiles(t, f.repoDir, map[string]string{path: "x\n"})
	testutil.Git(t, f.repoDir, "add", "-A")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "-m", path)
}

// TestSelectFinal: the run's last verify selects shards by the pull request's
// whole change against its frozen base, every shard without when:, and every
// shard a launch variable selects (R3).
func TestSelectFinal(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, f.repoDir, map[string]string{"cli/a.txt": "x\n", "sync/b.txt": "y\n"})
	testutil.Git(t, f.repoDir, "add", "-A")
	testutil.Git(t, f.repoDir, "commit", "--quiet", "-m", "changes")

	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
		togglingShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, never(t)),
		togglingShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, never(t)),
		togglingShard(t, "unit", ShardWhen{}, never(t)),
	}, base, nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if rec.Scope != ScopeRun || !rec.Passed {
		t.Fatalf("final verify = %+v, want a passing %q", rec, ScopeRun)
	}
	if r := shardOf(t, rec, "cli"); !r.Ran || r.Why != whyChanged {
		t.Fatalf("cli = %+v, want ran by changed", r)
	}
	if r := shardOf(t, rec, "sync"); !r.Ran || r.Why != whyChanged {
		t.Fatalf("sync = %+v, want ran by changed", r)
	}
	if r := shardOf(t, rec, "e2e"); r.Ran {
		t.Fatalf("e2e = %+v, want skipped without its variable", r)
	}
	if r := shardOf(t, rec, "unit"); !r.Ran || r.Why != whyAlways {
		t.Fatalf("unit = %+v, want always", r)
	}
}

// TestSelectSinceLastPass: an intermediate verify matches changed against the
// change since the last passing verify's head, not the whole pull request
// (D3970).
func TestSelectSinceLastPass(t *testing.T) {
	f := setup(t)
	head0 := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{Kind: KindTest, HeadSHA: head0, CleanTree: true, Passed: true}); err != nil {
		t.Fatal(err)
	}
	commitFile(t, f, "cli/a.txt")

	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
		togglingShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, never(t)),
	}, "", nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if rec.Scope != ScopeSince {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeSince)
	}
	if r := shardOf(t, rec, "cli"); !r.Ran {
		t.Fatalf("cli = %+v, want ran: the change since the last passing head touched it", r)
	}
	if r := shardOf(t, rec, "sync"); r.Ran {
		t.Fatalf("sync = %+v, want skipped: the change since the last passing head missed it", r)
	}
}

// TestShardedSinceWithNoPassingHead: a sharded `since` verify the run's own
// records left no passing head for was handed no base and measured the whole
// change, so its shards select, are handed and its record names the commit bootstrap
// froze (R3, D3981, F7).
func TestShardedSinceWithNoPassingHead(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "cli/a.txt")

	shOut := filepath.Join(t.TempDir(), "sh-selection")
	writeShards(t, f, shardedSettings(f, []Shard{
		{
			Name:    "cli",
			Run:     []string{"printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > " + shellQuote(shOut)},
			When:    ShardWhen{Changed: []string{"cli/**"}},
			Reports: []string{"build/cli/*.xml"},
		},
		togglingShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, never(t)),
	}, base, nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if rec.Scope != ScopeSince || !rec.Passed {
		t.Fatalf("record = %+v, want a passing %q", rec, ScopeSince)
	}
	if rec.BaseSHA == nil || *rec.BaseSHA != base {
		t.Fatalf("base_sha = %v, want the frozen base %q the shards were handed", rec.BaseSHA, base)
	}
	if rec.Selection != "the change against the base branch" {
		t.Fatalf("selection = %q, want the whole change", rec.Selection)
	}
	if r := shardOf(t, rec, "cli"); !r.Ran || r.Why != whyChanged {
		t.Fatalf("cli = %+v, want ran by changed against the frozen base", r)
	}
	if r := shardOf(t, rec, "sync"); r.Ran {
		t.Fatalf("sync = %+v, want skipped: the change since the frozen base missed it", r)
	}
	if got, scope := readSelection(t, shOut); got != base || scope != string(ScopeSince) {
		t.Fatalf("the shard saw base=%q scope=%q, want %q and %q", got, scope, base, ScopeSince)
	}
}

// TestSelectFailedPerShard: after a failure, the next verify re-runs each
// failing shard's own failures and skips the shards that passed (R3).
func TestSelectFailedPerShard(t *testing.T) {
	f := setup(t)
	fail := filepath.Join(t.TempDir(), "fail")
	writeShards(t, f, shardedSettings(f, []Shard{
		rerunShard(t, "cli", ShardWhen{}, fail),
		rerunShard(t, "sync", ShardWhen{}, never(t)),
	}, "", nil))

	if err := os.WriteFile(fail, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if r := shardOf(t, first, "cli"); r.Passed {
		t.Fatalf("cli = %+v, want the failing run", r)
	}
	commitFile(t, f, "fix.txt")
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if rec.Scope != ScopeFailed {
		t.Fatalf("record scope = %q, want %q", rec.Scope, ScopeFailed)
	}
	if r := shardOf(t, rec, "cli"); !r.Ran {
		t.Fatalf("cli = %+v, want the failing shard re-run", r)
	}
	if r := shardOf(t, rec, "sync"); r.Ran {
		t.Fatalf("sync = %+v, want skipped: it passed and nothing failed there", r)
	}
	if !rec.Passed {
		t.Fatalf("record = %+v, want the failure cleared", rec)
	}
}

// TestRetryShardRerunWithoutWorkflowRerun: a shard's own rerun_failed re-runs
// its failures even when the workflow sets none (R3, F17).
func TestRetryShardRerunWithoutWorkflowRerun(t *testing.T) {
	f := setup(t)
	fail := filepath.Join(t.TempDir(), "fail")
	s := shardedSettings(f, []Shard{rerunShard(t, "cli", ShardWhen{}, fail)}, "", nil)
	if s.RerunFailed != nil {
		t.Fatal("this test needs a workflow without commands.rerun_failed")
	}
	writeShards(t, f, s)

	if err := os.WriteFile(fail, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest}); first.Passed {
		t.Fatal("the first verify passed although the shard was set to fail")
	}
	commitFile(t, f, "fix.txt")
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if rec.Scope != ScopeFailed || !rec.Passed {
		t.Fatalf("record = %+v, want the shard's own rerun_failed to clear the failure", rec)
	}
	if !slices.Equal(rec.Flaky, []string{"cli.t"}) {
		t.Fatalf("flaky = %v, want the failure the shard's rerun command cleared", rec.Flaky)
	}
}

// TestUnreadableChangeRunsEveryShard: a change that cannot be read, and an
// unresolved base, both fail closed, running every shard, and the record says
// why (R3).
func TestUnreadableChangeRunsEveryShard(t *testing.T) {
	f := setup(t)
	shards := []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
		togglingShard(t, "unit", ShardWhen{}, never(t)),
	}

	writeShards(t, f, shardedSettings(f, shards, strings.Repeat("0", 40), nil))
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if r := shardOf(t, rec, "cli"); !r.Ran || r.Why != whyUnreadable {
		t.Fatalf("cli = %+v, want every shard to run when the change cannot be read", r)
	}
	if r := shardOf(t, rec, "unit"); !r.Ran {
		t.Fatalf("unit = %+v, want every shard to run when the change cannot be read", r)
	}
	if !strings.Contains(rec.Selection, "could not be read") {
		t.Fatalf("selection = %q, want the record to say why every shard ran", rec.Selection)
	}

	writeShards(t, f, shardedSettings(f, shards, "", nil))
	rec = runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if r := shardOf(t, rec, "cli"); !r.Ran || r.Why != whyNoBase {
		t.Fatalf("cli = %+v, want every shard to run when the base is unresolved", r)
	}
	if !strings.Contains(rec.Selection, "could not be resolved") {
		t.Fatalf("selection = %q, want the record to say why every shard ran", rec.Selection)
	}
}

// TestPickRefusedWithFinal: a pick cannot narrow the run's last verify, a
// rerun, or name a shard the workflow does not have (R7).
func TestPickRefusedWithFinal(t *testing.T) {
	f := setup(t)
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{}, never(t)),
		togglingShard(t, "sync", ShardWhen{}, never(t)),
	}, "", nil))

	for _, c := range []struct {
		name string
		o    Options
		want string
	}{
		{"final", Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Pick: []string{"cli"}}, "--final"},
		{"rerun", Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Pick: []string{"cli"}}, "--rerun-failed"},
		{"unknown", Options{StateDir: f.stateDir, Kind: KindTest, Pick: []string{"nope"}}, "unknown shard"},
	} {
		_, err := Run(context.Background(), c.o)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("pick refused %s: err = %v, want %q", c.name, err, c.want)
		}
	}
	_, err := Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindTest, Pick: []string{"nope"}})
	if err == nil || !strings.Contains(err.Error(), "cli") || !strings.Contains(err.Error(), "sync") {
		t.Fatalf("unknown shard err = %v, want it to list the workflow's shards", err)
	}
}

// TestLastPassingHeadSkipsPicked: a passed record an agent picked shards for
// re-ran only a selection, so it is no base for the next since verify (F15).
func TestLastPassingHeadSkipsPicked(t *testing.T) {
	f := setup(t)
	head0 := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{Kind: KindTest, HeadSHA: head0, CleanTree: true, Passed: true}); err != nil {
		t.Fatal(err)
	}
	commitFile(t, f, "one.txt")
	head1 := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{Kind: KindTest, HeadSHA: head1, CleanTree: true, Passed: true, Picked: true}); err != nil {
		t.Fatal(err)
	}
	repo, err := gitops.Open(f.repoDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := lastPassingHead(context.Background(), repo, Options{StateDir: f.stateDir}, head1)
	if err != nil {
		t.Fatal(err)
	}
	if got != head0 {
		t.Fatalf("lastPassingHead = %q, want %q: a picked record is not a base", got, head0)
	}
}

// TestEnvConditionIgnoresJobEnv: when.env matches the launch's variables only,
// never the job's own environment, where a workflow secret's variable would
// make such a shard always run (F9).
func TestEnvConditionIgnoresJobEnv(t *testing.T) {
	f := setup(t)
	t.Setenv("RUN_E2E", "1")
	s := shardedSettings(f, []Shard{togglingShard(t, "e2e", ShardWhen{Env: []string{"RUN_E2E"}}, never(t))}, "", nil)
	writeShards(t, f, s)

	if r := shardOf(t, runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest}), "e2e"); r.Ran {
		t.Fatalf("e2e = %+v, want skipped: the job's own RUN_E2E is not a launch variable", r)
	}
	s.ShardEnv = map[string]string{"RUN_E2E": "1"}
	writeShards(t, f, s)
	if r := shardOf(t, runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest}), "e2e"); !r.Ran || r.Why != whyEnv {
		t.Fatalf("e2e = %+v, want ran by the launch variable", r)
	}
}

// TestFailedStaysFlat: Record.Failed is the flat list of every shard's
// failures, unprefixed, beside the per-shard results (F7).
func TestFailedStaysFlat(t *testing.T) {
	f := setup(t)
	fail := filepath.Join(t.TempDir(), "fail")
	if err := os.WriteFile(fail, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{}, fail),
		togglingShard(t, "sync", ShardWhen{}, fail),
	}, "", nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if rec.Failures != 2 || !slices.Equal(rec.Failed, []string{"cli.t", "sync.t"}) {
		t.Fatalf("failed = %v, want the flat unprefixed failures", rec.Failed)
	}
	if !slices.Equal(shardOf(t, rec, "cli").Failed, []string{"cli.t"}) {
		t.Fatalf("cli = %+v, want its own failure beside the flat list", shardOf(t, rec, "cli"))
	}
}

// TestFinalDropsUnselectedShardFailures: a failure of a shard the final verify
// does not select is dropped rather than kept failed forever (F16).
func TestFinalDropsUnselectedShardFailures(t *testing.T) {
	f := setup(t)
	start := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	if err := writeRecord(f.stateDir, &Record{
		Kind: KindTest, HeadSHA: start, CleanTree: true, Passed: false, Failures: 1,
		Failed: []string{"cli.t"},
		Shards: []ShardResult{{Name: "cli", Ran: true, Passed: false, Failures: 1, Failed: []string{"cli.t"}}},
	}); err != nil {
		t.Fatal(err)
	}
	commitFile(t, f, "sync/b.txt")
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
		togglingShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, never(t)),
	}, start, nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if slices.Contains(rec.Failed, "cli.t") || len(rec.Failed) != 0 {
		t.Fatalf("failed = %v, want the unselected shard's old failure dropped", rec.Failed)
	}
	if !rec.Passed {
		t.Fatalf("record = %+v, want the final verify to pass", rec)
	}
}

// TestNoShardSelected: a change outside every shard's paths runs nothing, and
// the verify passes saying no shard was selected (R4).
func TestNoShardSelected(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "docs/readme.md")
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
		togglingShard(t, "sync", ShardWhen{Changed: []string{"sync/**"}}, never(t)),
	}, base, nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if !rec.Passed || rec.Selection != selectionNone {
		t.Fatalf("record = %+v, want a pass with %q", rec, selectionNone)
	}
	for _, r := range rec.Shards {
		if r.Ran {
			t.Fatalf("shard %s ran although nothing selected it", r.Name)
		}
	}
}

// TestShardsKeepGoing: a failing shard does not stop the ones after it
// (D3971).
func TestShardsKeepGoing(t *testing.T) {
	f := setup(t)
	fail := filepath.Join(t.TempDir(), "fail")
	if err := os.WriteFile(fail, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "one", ShardWhen{}, fail),
		togglingShard(t, "two", ShardWhen{}, never(t)),
		togglingShard(t, "three", ShardWhen{}, fail),
	}, "", nil))

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	for _, name := range []string{"one", "two", "three"} {
		if r := shardOf(t, rec, name); !r.Ran {
			t.Fatalf("shard %s did not run: a failing shard must not stop the next", name)
		}
	}
	if rec.Passed || rec.Failures != 2 {
		t.Fatalf("record = %+v, want two failures and a failed verify", rec)
	}
}

// TestOptionsSettingsOverrideFile: Options.Settings and Options.Prev replace
// the file's settings and the previous record the runner holds in memory
// (R8).
func TestOptionsSettingsOverrideFile(t *testing.T) {
	f := setup(t)
	head0 := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	// A passing record on disk, which Options.Prev must override.
	if err := writeRecord(f.stateDir, &Record{Kind: KindTest, HeadSHA: head0, CleanTree: true, Passed: true}); err != nil {
		t.Fatal(err)
	}
	onFile := shardedSettings(f, []Shard{togglingShard(t, "file", ShardWhen{}, never(t))}, "", nil)
	writeShards(t, f, onFile)
	commitFile(t, f, "fix.txt")

	opt := shardedSettings(f, []Shard{rerunShard(t, "opt", ShardWhen{}, never(t))}, "", nil)
	prev := &Record{
		Kind: KindTest, HeadSHA: head0, CleanTree: true, Passed: false, Failures: 1,
		Failed: []string{"opt.t"},
		Shards: []ShardResult{{Name: "opt", Ran: true, Passed: false, Failures: 1, Failed: []string{"opt.t"}}},
	}
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Settings: &opt, Prev: prev})

	if rec.Scope != ScopeFailed {
		t.Fatalf("record scope = %q, want %q: Options.Prev replaced the passing record file", rec.Scope, ScopeFailed)
	}
	if r := shardOf(t, rec, "opt"); !r.Ran {
		t.Fatalf("opt = %+v, want the settings' own shard used", r)
	}
	for _, r := range rec.Shards {
		if r.Name == "file" {
			t.Fatalf("the file's shard ran although Options.Settings replaced the file: %+v", rec.Shards)
		}
	}
}

// TestShardedRecordKeepsScopeFilter: a sharded verify records the launch's
// verify scope and the no-reports warning exactly as the unsharded one does,
// and warns about no reports only when a shard really ran.
func TestShardedRecordKeepsScopeFilter(t *testing.T) {
	f := setup(t)
	s := shardedSettings(f, []Shard{{
		Name:    "cli",
		Run:     []string{"true"},
		Reports: []string{"build/cli/*.xml"},
	}}, "", nil)
	s.VerifyRun, s.VerifyPackages = "TestX", "./..."
	writeShards(t, f, s)

	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
	if want := ScopeFilterText("TestX", "./..."); rec.ScopeFilter != want {
		t.Fatalf("scope_filter = %q, want %q", rec.ScopeFilter, want)
	}
	if !strings.Contains(rec.Warning, "no JUnit reports") {
		t.Fatalf("warning = %q, want the unsharded record's no-reports warning", rec.Warning)
	}

	// Nothing selected runs no shard, so no report is missing either.
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "docs/readme.md")
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "cli", ShardWhen{Changed: []string{"cli/**"}}, never(t)),
	}, base, nil))
	rec = runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if rec.Selection != selectionNone || rec.Warning != "" {
		t.Fatalf("record = %+v, want %q and no warning", rec, selectionNone)
	}
}

// TestFinalVerifyHandsBaseSHA: a final verify hands FUGARO_VERIFY_BASE the
// settings' base SHA, sharded or not (D3981).
func TestFinalVerifyHandsBaseSHA(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")

	// Not sharded: the fixture's own test command records what it saw.
	out := selection(t, f)
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.BaseSHA = base
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if got, scope := readSelection(t, out); got != base || scope != string(ScopeRun) {
		t.Fatalf("the command saw base=%q scope=%q, want %q and %q", got, scope, base, ScopeRun)
	}

	// Sharded: the one shard's command records what it saw.
	shOut := filepath.Join(t.TempDir(), "sh-selection")
	sh := Shard{
		Name:    "one",
		Run:     []string{"printf '%s|%s\\n' \"$FUGARO_VERIFY_BASE\" \"$FUGARO_VERIFY_SCOPE\" > " + shellQuote(shOut)},
		Reports: []string{"build/one/*.xml"},
	}
	writeShards(t, f, shardedSettings(f, []Shard{sh}, base, nil))
	runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if got, scope := readSelection(t, shOut); got != base || scope != string(ScopeRun) {
		t.Fatalf("the shard saw base=%q scope=%q, want %q and %q", got, scope, base, ScopeRun)
	}
}

// TestShardedContextEndsBetweenShards: when the timeout runs out, or the
// parent is cancelled, after one shard returns and before the next starts, the
// selected shard left unrun must not leave a passed verify.
func TestShardedContextEndsBetweenShards(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout bool
	}{{"timeout", true}, {"cancel", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			s := shardedSettings(f, []Shard{
				togglingShard(t, "one", ShardWhen{}, never(t)),
				togglingShard(t, "two", ShardWhen{}, never(t)),
			}, "", nil)
			s.TimeoutS = 1
			writeShards(t, f, s)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			// Calls: start, shard one's start, shard one's end; the next
			// check happens before shard two, so the context ends here.
			now := func() time.Time {
				if calls++; calls == 3 {
					if tc.timeout {
						time.Sleep(1100 * time.Millisecond)
					} else {
						cancel()
					}
				}
				return time.Now()
			}
			rec, err := Run(ctx, Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Now: now, Stdout: io.Discard, Stderr: io.Discard})
			if !tc.timeout {
				if err == nil {
					t.Fatalf("cancelled parent returned a record: %+v", rec)
				}
				return
			}
			if err != nil || rec.Passed || !rec.TimedOut {
				t.Fatalf("err=%v record=%+v, want a timed-out, not passed verify", err, rec)
			}
			if !shardOf(t, rec, "one").Ran || shardOf(t, rec, "two").Ran {
				t.Fatalf("shards = %+v, want one ran and two not", rec.Shards)
			}
		})
	}
}

func TestAShardedRecordCarriesItsBase(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	writeShards(t, f, shardedSettings(f, []Shard{togglingShard(t, "cli", ShardWhen{}, never(t))}, base, nil))
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if rec.BaseSHA == nil || *rec.BaseSHA != base {
		t.Fatalf("base_sha = %v, want the frozen base %q", rec.BaseSHA, base)
	}
}

func TestAShardedRerunCarriesItsPreviousBase(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	failFile := filepath.Join(t.TempDir(), "fail")
	if err := os.WriteFile(failFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	writeShards(t, f, shardedSettings(f, []Shard{togglingShard(t, "cli", ShardWhen{}, failFile)}, base, nil))
	failed := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if failed.Passed {
		t.Fatalf("record = %+v, want a failing verify to re-run", failed)
	}
	other := "0123456789abcdef"
	failed.Scope, failed.BaseSHA = ScopeRun, &other
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: &failed})
	if rec.BaseSHA == nil || *rec.BaseSHA != other {
		t.Fatalf("rerun base = %v, want the previous record's %q", rec.BaseSHA, other)
	}
}

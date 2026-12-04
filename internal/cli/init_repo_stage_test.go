package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// stageEngine is an engine with just what the stages here read: the output,
// the stdin and the local config's name.
func stageEngine(t *testing.T, stdin string, o *initOptions) (*initEngine, *syncBuf) {
	t.Helper()
	for _, k := range agentMarkers {
		t.Setenv(k, "") // this session may be a coding agent's
	}
	noClaudeOnPath(t) // and the checkout stage may not run the developer's claude
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetErr(&syncBuf{})
	if o == nil {
		o = &initOptions{}
	}
	return &initEngine{r: &initRun{o: o, w: out, in: bufio.NewReader(strings.NewReader(stdin)), cmd: cmd}, lc: &localcfg.Config{Name: "aurora", Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}}, out
}

// commit lands the checkout's own file, and does nothing when there is nothing
// to land: `fugaro update` writes no file in a checkout any more (U9b, the
// anchor is `fugaro project repos add`'s), so a converge leaves the tree the
// default branch's already and `git commit` would fail on an empty index.
func commit(t *testing.T, dir, msg string) {
	t.Helper()
	if dirty := testutil.Git(t, dir, "status", "--porcelain"); strings.TrimSpace(dirty) == "" {
		return
	}
	testutil.Git(t, dir, "add", ".")
	testutil.Git(t, dir, "commit", "-q", "-m", msg)
}

// No fugaro.yaml on the default branch: the stage is skipped, saying why and
// what to do next, and the loop goes on (nothing is blocked, nothing left).
func TestRepoStageSkippedWithoutConfig(t *testing.T) {
	dir := repoCheckout(t, githubOrigin, "")
	t.Chdir(dir)
	e, _ := stageEngine(t, "", nil)
	s := newRepositoryStage(e)
	res, err := initflow.Run(t.Context(), []initflow.Stage{s}, e.options())
	if err != nil {
		t.Fatal(err)
	}
	st := res.Stages[0]
	if st.State != initflow.Skipped || !strings.Contains(st.Detail, "no fugaro.yaml on the default branch") || !strings.Contains(st.Detail, "/fugaro:setup") || len(res.Left) != 0 {
		t.Fatalf("%+v, left %v", st, res.Left)
	}
	// Outside a checkout too.
	t.Chdir(t.TempDir())
	e, _ = stageEngine(t, "", nil)
	if st, _ := newRepositoryStage(e).Check(t.Context()); st.State != initflow.Skipped || !strings.Contains(st.Detail, "not in a checkout") {
		t.Errorf("outside a checkout: %+v", st)
	}
}

// The default branch's fugaro.yaml decides, not whatever the working tree
// holds: one only on a feature branch is not there yet; the working tree must
// be the default branch's file for the engine (which reads it) to onboard it.
func TestRepoStageUsesDefaultBranchConfig(t *testing.T) {
	dir := repoCheckout(t, githubOrigin, "")
	t.Chdir(dir)
	yaml := checkoutYAML("github", "oauth", "aurora", "")
	testutil.Git(t, dir, "switch", "-q", "-c", "setup")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "setup")
	check := func() initflow.Status {
		t.Helper()
		e, _ := stageEngine(t, "", nil)
		st, err := newRepositoryStage(e).Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := check(); st.State != initflow.Skipped || !strings.Contains(st.Detail, "default branch (main)") {
		t.Fatalf("on the feature branch only: %+v", st)
	}
	testutil.Git(t, dir, "switch", "-q", "main")
	testutil.Git(t, dir, "merge", "-q", "setup")
	fetched(t, dir)
	testutil.Git(t, dir, "switch", "-q", "setup")
	// Merged: on the feature branch with the same file, it applies.
	if st := check(); st.State != initflow.Todo || !strings.Contains(st.Detail, "acme/app") {
		t.Fatalf("merged: %+v", st)
	}
	// A working-tree file that is not the default branch's is the user's to
	// settle first.
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml+"# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := check()
	if st.State != initflow.NeedsYou || st.Left == nil || !strings.Contains(st.Left.Text, "git switch -- main") || strings.Contains(st.Left.Text, "\n") {
		t.Fatalf("edited: %+v %+v", st, st.Left)
	}
	// Another project's file is not this project's repository.
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	e, _ := stageEngine(t, "", nil)
	e.lc.Name = "borealis"
	if st, _ := newRepositoryStage(e).Check(t.Context()); st.State != initflow.Skipped || !strings.Contains(st.Detail, "another project") {
		t.Errorf("another project: %+v", st)
	}
	// An invalid file on the default branch is the user's to fix.
	testutil.Git(t, dir, "switch", "-q", "main")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte("version: 1\nworkflows: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "broken")
	fetched(t, dir)
	e, _ = stageEngine(t, "", nil)
	if st, _ := newRepositoryStage(e).Check(t.Context()); st.State != initflow.NeedsYou || !strings.Contains(st.Detail, "not valid") {
		t.Errorf("invalid: %+v", st)
	}
	// The stop names this checkout's repository (the one resolveRepoTarget read,
	// since a refusal at the file returns no target) so the checkout stage drops
	// the cloud step for it alone and builds every other's: an empty
	// repoStopRepo would drop it for the whole project and leave every other
	// repository on its old base image.
	if e.repoStopRepo != "acme/app" {
		t.Errorf("repoStopRepo = %q after the invalid default-branch stop, want acme/app", e.repoStopRepo)
	}
}

// gateStage is a stage that records when it ran.
type gateStage struct {
	name  string
	state initflow.State
	log   *[]string
}

func (s gateStage) Name() string { return s.name }
func (s gateStage) Check(context.Context) (initflow.Status, error) {
	return initflow.Status{State: s.state, Detail: "stub"}, nil
}
func (s gateStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{}, nil
}
func (s gateStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	*s.log = append(*s.log, s.name)
	return initflow.Outcome{Changed: true}, nil
}
func (s gateStage) Verify(context.Context) error { return nil }
func (s gateStage) Left() initflow.Left {
	return initflow.Left{Kind: initflow.LeftCommand, Text: "do the " + s.name}
}

// The repository stage never runs before the secrets are stored: with them
// waiting on the user it is blocked and its engine is not called; once they
// are done it runs, after them (the first image build's confirmation is the
// engine's own, and comes after).
func TestRepoStageRunsAfterSecrets(t *testing.T) {
	dir := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
	t.Chdir(dir)
	var log []string
	fakeTerminal(t) // the secrets stage is never covered by --yes: a terminal applies it
	run := func(secrets initflow.State) *initflow.Result {
		log = nil
		e, _ := stageEngine(t, "", &initOptions{githubAppID: "12345"})
		s := newRepositoryStage(e)
		s.engineStage.run = func(context.Context) error { log = append(log, "repository engine"); return nil }
		res, err := initflow.Run(t.Context(), []initflow.Stage{gateStage{"secrets", secrets, &log}, s}, e.options())
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := run(initflow.NeedsYou)
	if len(log) != 0 || stateOf(res, "repository") != initflow.Blocked || len(res.Left) != 1 {
		t.Fatalf("blocked: log %v, stages %+v", log, res.Stages)
	}
	res = run(initflow.Todo)
	if got := strings.Join(log, ","); got != "secrets,repository engine" || stateOf(res, "repository") != initflow.Done {
		t.Fatalf("log %q, stages %+v", got, res.Stages)
	}
	// A failed secrets stage stops it as well.
	log = nil
	e, _ := stageEngine(t, "", &initOptions{githubAppID: "12345"})
	s := newRepositoryStage(e)
	s.engineStage.run = func(context.Context) error { log = append(log, "repository engine"); return nil }
	if _, err := initflow.Run(t.Context(), []initflow.Stage{failingStage{gateStage{"secrets", initflow.Todo, &log}}, s}, e.options()); err != nil || len(log) != 0 {
		t.Errorf("after a failed secrets stage: %v, %v", err, log)
	}
}

type failingStage struct{ gateStage }

func (f failingStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	return initflow.Outcome{}, errors.New("store refused")
}

// The GitHub App's ID is asked once, at a terminal, handed to the engine, and
// not asked again in the run; with the local config holding it (the engine
// records it when it succeeds) it is never asked, and --non-interactive does
// not list it as missing.
func TestAppIDAskedOnceAndStored(t *testing.T) {
	dir := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
	t.Chdir(dir)
	fakeTerminal(t)
	e, out := stageEngine(t, "not a number\n12345\n99999\n", nil)
	s := newRepositoryStage(e)
	var seen []string
	s.engineStage.run = func(context.Context) error { seen = append(seen, e.r.o.githubAppID); return nil }
	for range 2 {
		if _, err := s.Apply(t.Context(), initflow.Env{Interactive: true, Yes: true}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(seen, ",") != "12345,12345" || strings.Count(out.String(), "GitHub App ID for") != 2 { // the prompt, once, and its retry
		t.Errorf("engine saw %v:\n%s", seen, out.String())
	}
	// Not interactive: the one-line command, not a prompt.
	e, out = stageEngine(t, "12345\n", nil)
	s = newRepositoryStage(e)
	s.engineStage.run = func(context.Context) error { t.Error("the engine ran without the App ID"); return nil }
	_, err := s.Apply(t.Context(), initflow.Env{})
	var ny *initflow.NeedsYouError
	if !errors.As(err, &ny) || !strings.Contains(ny.Left.Text, "setup --github-app-id <id>") || strings.Contains(out.String(), "GitHub App ID") {
		t.Errorf("err %v\n%s", err, out.String())
	}
	// The stop is about this repository and no other: the checkout stage reads
	// this to drop its cloud step for one repository and build every other's.
	if e.repoStopRepo != "acme/app" {
		t.Errorf("repoStopRepo = %q after the App ID stop, want acme/app", e.repoStopRepo)
	}
	if m := s.Missing(); len(m) != 1 || !strings.Contains(m[0], "--github-app-id") {
		t.Errorf("Missing %v", m)
	}
	// The flag, or the local config's entry, answers it.
	e, _ = stageEngine(t, "", &initOptions{githubAppID: "7"})
	if m := newRepositoryStage(e).Missing(); len(m) != 0 {
		t.Errorf("with the flag: %v", m)
	}
	// What the engine writes after a success is what later runs read.
	e, _ = stageEngine(t, "", nil)
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	e.lc = &localcfg.Config{Version: 1, Name: "aurora", GCPProject: initProject, Region: "us-east5", RunsBucket: initRunsBucket}
	cfg, problems := config.Parse([]byte(checkoutYAML("github", "oauth", "aurora", "")))
	if cfg == nil {
		t.Fatal(problems)
	}
	e.r.cmd.SetErr(io.Discard)
	if err := e.r.writeRepoConfig(t.Context(), e.lc, infra.RepoSpec{Name: "acme/app", Provider: "github", BaseBranch: "main", GitHubAppID: "12345"}, cfg, path, nil); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	e.lc = lc
	if got := storedAppID(lc, "acme/app"); got != "12345" {
		t.Fatalf("stored %q", got)
	}
	if m := newRepositoryStage(e).Missing(); len(m) != 0 {
		t.Errorf("with the config's entry: %v", m)
	}
	// Another repository of the team gets it as the suggestion.
	if anyStoredAppID(lc) != "12345" {
		t.Error("the team's App ID is not suggested")
	}
}

// A repository's own account list lives in its repos entry and in no document
// an update reads, so the write that rebuilds that entry — `fugaro update
// --repo .`, the documented onboarding and the whole upgrade — must carry it
// over. Dropping it would erase in silence the only admission a
// per-repository job can state: the node the publish writes would keep the
// account while the config that asked for it stopped saying so, and that
// repository's runs would be answered 503 state_unavailable.
//
// The mutation is the missing ClaudeAccounts in writeRepoConfig's own literal:
// the list comes back empty out of the file this writes.
func TestUpdateRepoKeepsTheRepositorysOwnAccountList(t *testing.T) {
	e, _ := stageEngine(t, "", &initOptions{yes: true})
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	e.lc = &localcfg.Config{
		Version: 1, Name: "aurora", GCPProject: initProject, Region: "us-east5", RunsBucket: initRunsBucket,
		Repos: map[string]localcfg.Repo{"acme/app": {
			Provider: "github", BaseBranch: "trunk", ClaudeAccounts: []string{"ops"},
		}},
	}
	cfg, problems := config.Parse([]byte(checkoutYAML("github", "oauth", "aurora", "")))
	if cfg == nil {
		t.Fatal(problems)
	}
	e.r.cmd.SetErr(io.Discard)
	if err := e.r.writeRepoConfig(t.Context(), e.lc, infra.RepoSpec{Name: "acme/app", Provider: "github", BaseBranch: "main", GitHubAppID: "12345"}, cfg, path, nil); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := lc.Repos["acme/app"]
	if !ok {
		t.Fatalf("the repository's entry is gone from %s", path)
	}
	if got := entry.ClaudeAccounts; len(got) != 1 || got[0] != "ops" {
		t.Fatalf("the entry's claude_accounts = %v, want [ops]: the write rebuilt the entry without the repository's own admission", got)
	}
	// Everything else is the spec's, as before: the account list is the
	// entry's one field this write is not the author of.
	if entry.Provider != "github" || entry.BaseBranch != "main" || entry.GitHubAppID != "12345" || len(entry.Workflows) == 0 {
		t.Errorf("the entry is not the one the spec describes: %+v", entry)
	}
}

// update --repo is the engine unchanged: its flag checks, its --print-vars
// output (the variables alone on stdout, no result), and the embedded run's
// refusal of an installation of another project, with the same words.
func TestInitRepoUnchanged(t *testing.T) {
	isolateProjects(t, t.TempDir())
	path := writeProject(t, "aurora", "proj-1234")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	root := gitCheckout(t, filepath.Join(t.TempDir(), "app"), checkoutYAML("github", "api-key", "aurora", ""))
	testutil.Git(t, root, "remote", "add", "origin", "https://github.com/acme/webapp.git")
	t.Chdir(t.TempDir())
	out, errOut, err := execute(t, "setup", "--repo", "--print-vars", "--project", "aurora", "--github-app-id", "42", root)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(out), "{") || strings.Contains(out, `"stages"`) || strings.Contains(out, "left_for_you") || !strings.Contains(errOut, "ungated") {
		t.Fatalf("print-vars: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if json.Valid([]byte(out)) {
		var m map[string]any
		_ = json.Unmarshal([]byte(out), &m)
		if _, ok := m["stages"]; ok {
			t.Errorf("a result was appended to the variables: %s", out)
		}
	}
	// The installation's flags are still refused for --repo, and --repo's own
	// three are gone from the command altogether (UO4a, D3420/D3431): a run
	// that still carries one is refused by name rather than by pflag's bare
	// "unknown flag".
	for _, tc := range [][]string{
		{"setup", "--repo", "--firebase-project", "fb-proj-1234", root},
		{"setup", "--repo", "--operator", "user:a@b.c", root},
		{"setup", "--no-build"},
		{"setup", "--allow-job-delete"},
		{"setup", "--retire"},
	} {
		if _, _, err := execute(t, tc...); ExitCode(err) != ExitUserError || err == nil {
			t.Errorf("%v: exit %d, err %v", tc, ExitCode(err), err)
		}
	}
	// --github-app-id is init's own flag (the converge asks for it), but not
	// with the modes that never reach the repository; a bad value is refused
	// where it is given.
	for _, tc := range [][]string{
		{"setup", "--github-app-id", "42", "--print-vars", "--project", "aurora"},
		{"setup", "--github-app-id", "42", "--config-only"},
		{"update", "--github-app-id", "42", "--forget"},
		{"setup", "--github-app-id", "forty-two", "--plan-only"},
		{"setup", "--repo", "--github-app-id", "4 2", root},
	} {
		if _, _, err := execute(t, tc...); ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "github-app-id") {
			t.Errorf("%v: exit %d, err %v", tc, ExitCode(err), err)
		}
	}
}

// The repository stage runs the same engine as update --repo: against the
// rig, an installation of another project is refused with the engine's words.
// The refusal holds the repository and does not fail the run (D3644): the
// stage's result carries the held slug and one needs-you line with the
// engine's own reason, the run leaves the owner one step, and no later stage
// touches the repository the engine refused.
func TestRepoStageRunsTheEngine(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r.appendConfig(t, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"project_name": "borealis"})}
	r.save(t)
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "oauth", "aurora", ""))
	t.Chdir(dir)
	e := rigEngine(t, r, &initOptions{yes: true})
	res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newRepositoryStage(e)}, e.options())
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != nil || res.Cause != nil {
		t.Fatalf("a refused repository failed the run: stages %+v, cause %v", res.Stages, res.Cause)
	}
	if len(res.Left) == 0 || res.ExitCode() != ExitUserError {
		t.Fatalf("exit %d, left %+v", res.ExitCode(), res.Left)
	}
	var stage *initflow.StageResult
	for i := range res.Stages {
		if res.Stages[i].Name == initflow.Repository {
			stage = &res.Stages[i]
		}
	}
	if stage == nil {
		t.Fatalf("stages %+v", res.Stages)
	}
	if !slices.Equal(stage.Held, []string{"acme/sandbox"}) {
		t.Errorf("held %q", stage.Held)
	}
	const engineRefusal = "fugaro.yaml names project aurora, but this installation is project borealis"
	if len(stage.Repos) != 1 || stage.Repos[0].Repo != "acme/sandbox" || stage.Repos[0].State != initflow.RepoNeedsYou ||
		!strings.Contains(stage.Repos[0].Detail, engineRefusal) {
		t.Errorf("repos %+v", stage.Repos)
	}
	if len(r.ran(t, "apply")) != 0 {
		t.Errorf("a refused repository was applied: %q", r.calls(t))
	}
}

// Review fix (1), security (decision L16): the init repo engine's own build
// offer (repoEngine, step 6) must use resolveForBuild's strictly-resolved
// config, not the earlier, lenient one it read at step 1 — pinning the
// actual call site inside repoEngine, not just the resolveForBuild helper
// (TestResolveForBuildRefusesWhenTheLayerBucketIsUnreadable, image_layer_test.go,
// only proves the helper itself refuses; swapping the argument back at the
// call site left that test, and the whole focused set, green).
//
// layerBucketOpener is patched to fail (an unreachable bucket), as
// run_layer_test.go's TestRunRefusesWhenTheLayerBucketIsUnreadable does for
// fugaro run: with isolateCache leaving nothing cached, a strict reader
// refuses outright, and a lenient one resolves as "no layer" (no error).
// The repository and its first build are onboarded far enough (terraform
// applies, a build would otherwise be needed and offered) that this is a
// real refusal of a real build, not an early, unrelated failure.
//
// Mutation (run, restore): change repoEngine's `r.offerBuilds(ctx, lc,
// buildCfg, spec, names)` call to pass `cfg` (the step 1 lenient read)
// instead of `buildCfg`, and this test fails: the build is offered (and,
// with --yes and no terminal here, left pending) instead of being refused,
// and would have gone out with no layer.
func TestRepoEngineRefusesTheBuildWhenTheLayerBucketIsUnreadable(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r.appendConfig(t, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)} // project_name: aurora, matching the checkout below
	r.save(t)
	isolateCache(t)
	// Anchored (gcp_project), on bitbucket (no GitHub App to pre-check), with
	// one workflow that needs no build record to be offered a first build.
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\nagent: { auth: oauth }\nworkflows:\n" +
		"  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml)
	t.Chdir(dir)
	// Both of app's secrets (its git credential and, agent.auth: oauth,
	// claude-oauth-token) need a version, or infra.NeedsBuild leaves the
	// workflow out as not ready to build (same reason as the "both seeded"
	// comment below), and this test would never reach resolveForBuild at
	// all: the layer bucket's own unreadability would then go untested.
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	seedLabel := func(name string) map[string]string {
		return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}
	}
	r.sm.Seed(gcp.SecretID(slug, "bitbucket-token"), seedLabel("bitbucket-token"), []byte("tok"))
	r.sm.Seed(gcp.SecretID(slug, "claude-oauth-token"), seedLabel("claude-oauth-token"), []byte("tok"))
	e := rigEngine(t, r, &initOptions{yes: true})
	fb := useFakeBuilder(t)
	open := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = open })
	layerBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	err = e.r.repoEngine(t.Context(), ".", "", true)
	if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "no route to host") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(fb.specs) != 0 {
		t.Fatalf("%d build(s) submitted despite an unreadable, uncached project layer bucket", len(fb.specs))
	}
	if len(r.ran(t, "apply")) == 0 {
		t.Fatal("fixture: the repository's own terraform apply never ran, so this test never reached the build-offer step it means to pin")
	}
}

// (code review, high) D2 made project scope the default store, and a
// repository whose git credential lives only there must still get its first
// image build: SecretVersions/NeedsBuild looked at the repository's own
// container alone, so the engine exited 0 without ever reaching the build
// offer, the job was never deployed, and the run listed the credential as
// still missing with the repository-copy command
// (`secrets set bitbucket-token --repo acme/sandbox`) that D2's other
// message sites were changed to stop printing.
//
// The Anthropic key is absent on purpose (agent.auth: oauth, no key): it is
// the optional mount, so it gates nothing and must not stand in for the
// credential this test is about.
//
// Mutation (run, restore): give init.go's SecretVersions its pre-D2 body (or
// hand it the pre-Readiness spec) and no build is submitted, bitbucket-token
// comes back under res.Missing, and this test fails; drop the
// ProjectSecretCandidates lookup in infra.SecretCommands and it fails on the
// `--repo` line alone.
func TestRepoEngineBuildsOnAProjectWideGitCredential(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// A base at gitSecretIDSince (0.7.5) or later: an older image's fugaro
	// predates project-wide resolution and B2's own gate refuses a
	// repository whose credential has no repository copy (its daily check
	// job's rebuild would fall back to one that has no version), which is
	// this test's whole setup.
	r.appendConfig(t, "base_images: {base: "+sandboxBaseRelease+"}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)} // project_name: aurora, matching the checkout below
	// The owner's own opt-in to a project-wide git credential (round 2, the
	// owner's ruling of 2026-10-15): bitbucket-token has no project-wide
	// default -- a repository access token is issued for one repository -- so a
	// project copy of it is this repository's only through an explicit
	// project_secrets entry that lists it.
	r.appendConfig(t, "project_secrets:\n  bitbucket-token: { allow_data_to: [acme/sandbox] }\n")
	r.save(t)
	isolateCache(t)
	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layerDir, "fugaro", "project-layer.yaml"), []byte(testProjectLayer), 0o644); err != nil {
		t.Fatal(err)
	}
	openLayer := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = openLayer })
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+layerDir) }
	openRecords := openRecordBucket
	t.Cleanup(func() { openRecordBucket = openRecords })
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+t.TempDir())
	}
	// Anchored (gcp_project), on bitbucket (no GitHub App to pre-check), with
	// one workflow that needs no build record to be offered a first build.
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\nagent: { auth: oauth }\nworkflows:\n" +
		"  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml)
	t.Chdir(dir)
	// The git credential exists project-wide with a version and the marks
	// discovery checks, and nowhere else: this is what `fugaro secrets set
	// bitbucket-token --project-wide` stores for an owner whose local config
	// allow-lists this repository (the entry appended above; with no entry the
	// name has no project-wide scope at all, so the bare command stores the
	// repository's own copy). The bare claude-oauth-token is the other name of
	// agent.auth: oauth's mounts that is not project-scope-eligible
	// (person-owned), so it is seeded as the repository's own copy, which is
	// what update --repo's prompt stores for it.
	projectID := gcp.ProjectSecretID(initProjectName, "bitbucket-token")
	r.sm.Seed(projectID, projectLabels(initProjectName, "bitbucket-token"), []byte("tok"))
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	r.sm.Seed(gcp.SecretID(slug, "claude-oauth-token"),
		map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: "claude-oauth-token"}, []byte("tok"))
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 3))
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(fb.specs) != 1 || fb.specs[0].Workflow != "app" {
		t.Fatalf("specs = %+v, want the app workflow's first build: a project-wide credential must not strand the repository", fb.specs)
	}
	for _, m := range e.r.res.Missing {
		if strings.Contains(m, "bitbucket-token") {
			t.Errorf("a credential stored project-wide is listed as missing: %v", e.r.res.Missing)
		}
	}
}

// Review fix (code review on the prior fix): submitAndWait's project-layer
// copy write now opens the record bucket through openRecordBucket (the
// test seam), not blobx.Open directly: this is the happy path that gap
// left untested — a repository onboarded far enough to actually submit its
// first build, with a project layer that resolves and a reachable record
// bucket, confirming the copy lands at builds/<slug>/project-layer.yaml and
// the submitted spec carries its sha256.
//
// Mutation (run, restore): change submitAndWait's openRecordBucket(ctx,
// lc.RecordBucketURL()) call back to blobx.Open(ctx, lc.RecordBucketURL()),
// and this test fails: blobx.Open ignores the override below and tries the
// real gs:// URL, which (unlike layerBucketOpener) TestMain does not
// panic-guard, so it attempts a real network connection and the build
// fails with a connection/credentials error instead of succeeding.
func TestRepoEngineWritesTheProjectLayerCopyForItsFirstBuild(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// A base at layeredSince (0.6.0) or later: an older one is refused
	// before the copy write this test means to exercise.
	r.appendConfig(t, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:0.6.0}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)} // project_name: aurora, matching the checkout below
	r.save(t)
	isolateCache(t)
	// A reachable project layer, published to a file://-backed fake bucket.
	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layerDir, "fugaro", "project-layer.yaml"), []byte(testProjectLayer), 0o644); err != nil {
		t.Fatal(err)
	}
	openLayer := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = openLayer })
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+layerDir) }
	// A reachable record bucket, likewise file://-backed, so the copy write
	// (and its content) can be read back after the run.
	recordsDir := t.TempDir()
	openRecords := openRecordBucket
	t.Cleanup(func() { openRecordBucket = openRecords })
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+recordsDir)
	}
	// Anchored (gcp_project), on bitbucket (no GitHub App to pre-check), with
	// one workflow that needs no build record to be offered a first build.
	// testProjectLayer's own anchor is project aurora, gcp_project proj-1234,
	// matching this checkout and r.script["output"]'s project_name.
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\nworkflows:\n" +
		"  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml)
	t.Chdir(dir)
	// testProjectLayer's defaults.agent.auth is api-key, so the workflow
	// needs an anthropic-api-key secret besides its git credential, or
	// NeedsBuild leaves it out (not an image.* concern this test means to
	// exercise): both are seeded so the build is actually offered.
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	seedLabels := func(name string) map[string]string {
		return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}
	}
	r.sm.Seed(gcp.SecretID(slug, "bitbucket-token"), seedLabels("bitbucket-token"), []byte("tok"))
	r.sm.Seed(gcp.SecretID(slug, "anthropic-api-key"), seedLabels("anthropic-api-key"), []byte("key"))
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	// The first build's confirmation is typed-only (initflow.Typed excludes
	// --yes, unlike the terraform apply's own ordinary one, and unlike
	// fugaro image refresh's own build confirmation): a fake terminal, with
	// the project's name on stdin for each of the three prompts this
	// reaches (the terraform apply, the build, then the apply that deploys
	// the image just built).
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 3))
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	l, ps := config.ParseProjectLayer([]byte(testProjectLayer), config.LayerAnchor{})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if len(fb.specs) != 1 || fb.specs[0].ProjectLayerSHA256 != l.SHA256 {
		t.Fatalf("specs = %+v, want one with ProjectLayerSHA256 %s", fb.specs, l.SHA256)
	}
	got, err := os.ReadFile(filepath.Join(recordsDir, "builds", slug, "project-layer.yaml"))
	if err != nil || string(got) != testProjectLayer {
		t.Fatalf("the copy = %q, %v; want testProjectLayer", got, err)
	}
}

// (code review, high + medium) A repository whose only pin is served by a
// provider it may send code to needs no Anthropic key -- but the spec the
// build gate reads is the pre-readiness one, whose job still mounts
// ANTHROPIC_API_KEY (spec.go sets it for every api-key run). Gating the first
// image build on that mount left such a repository with no build at all
// (infra.NeedsBuild skipped it, so nothing was ever submitted and the job the
// build is meant to deploy could never come), and the same key was listed
// under "Still missing" with a fugaro secrets set command, and carried into
// res.Missing and --json, for a run that never calls Anthropic.
//
// Mutation (run, restore): drop `&& !OptionalSecret(l)` from NeedsBuild's skip
// guard and no spec is submitted here; drop the SecretStep.Optional filter in
// printMissing and the key comes back into res.Missing.
func TestRepoEngineBuildsKeylessProviderOnly(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// The project config enforces, so the gateway exists: openrouter serves
	// every pin this checkout commits, and the run never calls Anthropic.
	r.appendConfig(t, "budget: { mode: enforce, per_run_usd: 2 }\n"+
		"providers:\n  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n"+
		"    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n    allow_data_to: [acme/sandbox]\n"+
		"base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:0.6.0}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	isolateCache(t)
	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The file's own models are lifted (S1, D3237), so this checkout's pins are
	// read from the layer: openrouter serves every one of them, and the reviewer
	// is another model than level 1's, which D721's guard asks of a layer naming
	// both.
	layer := layerWithAgent("auth: api-key, model: deepseek/deepseek-v4-flash, " +
		"models: { reviewer: deepseek/deepseek-v4-pro, background: deepseek/deepseek-v4-flash }")
	if err := os.WriteFile(filepath.Join(layerDir, "fugaro", "project-layer.yaml"), []byte(layer), 0o644); err != nil {
		t.Fatal(err)
	}
	openLayer := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = openLayer })
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+layerDir) }
	openRecords := openRecordBucket
	t.Cleanup(func() { openRecordBucket = openRecords })
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+t.TempDir())
	}
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\n" +
		"agent: { auth: api-key, models: { coder: deepseek/deepseek-v4-flash, reviewer: deepseek/deepseek-v4-flash, background: deepseek/deepseek-v4-flash } }\n" +
		"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml)
	t.Chdir(dir)
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	seedLabels := func(name string) map[string]string {
		return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}
	}
	// Every mounted secret has a version -- but not the optional Anthropic
	// key, which no call of this run needs.
	r.sm.Seed(gcp.SecretID(slug, "bitbucket-token"), seedLabels("bitbucket-token"), []byte("tok"))
	r.sm.Seed(gcp.SecretID(slug, "openrouter-api-key"), seedLabels("openrouter-api-key"), []byte("key"))
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 3))
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(fb.specs) != 1 || fb.specs[0].Workflow != "app" {
		t.Fatalf("specs = %+v, want the app workflow's first build: the keyless run must not be stranded", fb.specs)
	}
	for _, m := range e.r.res.Missing {
		if strings.Contains(m, config.AnthropicSecret) {
			t.Errorf("the key is still listed as missing for a run that never calls Anthropic: %v", e.r.res.Missing)
		}
	}
}

// stageAccountRepo is the project config of an api-key repository whose
// reviews may go out on a Claude account (docs/mixed-credentials/spec.md §11):
// openrouter serves the coder, and mix is the account half the test variants
// with -- the owner's own shape (fugaro.yaml here, docs/dogfooding.md).
const stageAccountRepo = "budget: { mode: enforce, per_run_usd: 2 }\n" +
	"providers:\n  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n" +
	"    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n    allow_data_to: [acme/sandbox]\n"

// stageAccountMix names the account for this repository's review stages: the
// project's default_claude_account where the stage's own model is an
// Anthropic one (rung 4), and stages.review.claude_account beside it (rung 2).
const stageAccountMix = "claude_accounts:\n  bmb: { allow_data_to: [acme/sandbox] }\n" +
	"default_claude_account: bmb\n" +
	"stages:\n  review: { claude_account: bmb }\n"

// stageAccountEngine drives update --repo over a checkout whose coder is
// openrouter's and whose reviewer is a Claude model -- the pair the owner runs,
// where the review is the only Anthropic pin. mix is the account half of the
// local project config, "" for a repository that names no account. It returns
// the run, the terminal output and the builder, so a test can read what the run
// recorded as missing.
func stageAccountEngine(t *testing.T, mix string) (*initEngine, *syncBuf, *fakeBuilder) {
	t.Helper()
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r.appendConfig(t, stageAccountRepo+mix+"base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:0.6.0}\n")
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	isolateCache(t)
	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The layer's own pins are the same pair as the checkout's: openrouter
	// serves the coder and the reviewer is the Claude model the account serves,
	// which is also what D721's guard asks of a layer naming both (they differ).
	layer := layerWithAgent("auth: api-key, model: deepseek/deepseek-v4-flash, " +
		"models: { reviewer: claude-opus-5-5, background: deepseek/deepseek-v4-flash }")
	if err := os.WriteFile(filepath.Join(layerDir, "fugaro", "project-layer.yaml"), []byte(layer), 0o644); err != nil {
		t.Fatal(err)
	}
	openLayer := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = openLayer })
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+layerDir) }
	openRecords := openRecordBucket
	t.Cleanup(func() { openRecordBucket = openRecords })
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+t.TempDir())
	}
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket }\n" +
		"agent: { auth: api-key, models: { coder: deepseek/deepseek-v4-flash, reviewer: claude-opus-5-5, background: deepseek/deepseek-v4-flash } }\n" +
		"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml)
	t.Chdir(dir)
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	seedLabels := func(name string) map[string]string {
		return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}
	}
	// Every mount this run cannot go without has a version: the git credential,
	// the provider's key, and the account's own token -- whether the mix names
	// the account is the variant's business, and seeding the token of a
	// repository that does not mount it is no mount either way. The Anthropic
	// key is deliberately NOT seeded: that is what the notice is about.
	r.sm.Seed(gcp.SecretID(slug, "bitbucket-token"), seedLabels("bitbucket-token"), []byte("tok"))
	r.sm.Seed(gcp.SecretID(slug, "openrouter-api-key"), seedLabels("openrouter-api-key"), []byte("key"))
	r.sm.Seed(gcp.SecretID(slug, config.ClaudeAccountSecret("bmb")), seedLabels(config.ClaudeAccountSecret("bmb")), []byte("tok"))
	// The credentials service's own account reads the account's token: the
	// live grant the owner's own update found and could do nothing about
	// (2026-11-27). The plan neither grants nor removes it, and no step of the
	// owner's is missing for it.
	accountSecret := gcp.SecretID(slug, config.ClaudeAccountSecret("bmb"))
	r.sm.SetPolicy(accountSecret, []gcpfake.Binding{{Role: gcp.SecretAccessorRole,
		Members: []string{"serviceAccount:fugaro-credentials@proj-1234.iam.gserviceaccount.com"}}})
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 8))
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	return e, out, fb
}

// A repository whose reviews run on a Claude OAuth account needs no stored
// Anthropic API key: the review is its only Anthropic pin, and that call goes
// direct on the account's own token (docs/mixed-credentials/spec.md §11). The
// "Still missing" list is the one place update --repo tells the owner what to
// store, and it must not ask for a key no call of this run would read -- before
// this it did, on the owner's own repository (docs/dogfooding.md), whose config
// is this one.
//
// Mutation (run, restore): read the reviewer role as an unconditional direct
// call again (drop the stage-account loop in config.NeedsAnthropicKey) and the
// key comes back into res.Missing and onto the terminal.
func TestRepoEngineStageAccountNeedsNoAnthropicKey(t *testing.T) {
	e, out, fb := stageAccountEngine(t, stageAccountMix)
	if len(fb.specs) != 1 || fb.specs[0].Workflow != "app" {
		t.Fatalf("specs = %+v, want the app workflow's first build: the keyless run must not be stranded", fb.specs)
	}
	for _, m := range e.r.res.Missing {
		if strings.Contains(m, config.AnthropicSecret) {
			t.Errorf("the key is listed as missing for a run whose reviews go out on a Claude account: %v", e.r.res.Missing)
		}
	}
	if strings.Contains(out.String(), config.AnthropicSecret) {
		t.Errorf("the terminal asks for the key of a run whose reviews go out on a Claude account:\n%s", out.String())
	}
	// The live grant on the account's token is the same run's other notice:
	// no step of the owner's is missing for it, so it is nowhere on their
	// screen -- in the log and in the result, and never a "by hand" line.
	if strings.Contains(out.String(), "can also be read by") || strings.Contains(out.String(), "by hand") {
		t.Errorf("the terminal asks the owner to settle a grant the plan neither grants nor removes:\n%s", out.String())
	}
	kept := false
	for _, w := range e.r.res.Warnings {
		if strings.Contains(w, "can also be read by") {
			kept = true
		}
	}
	if !kept {
		t.Errorf("the grant is in no field a log or --json reader sees: %v", e.r.res.Warnings)
	}
}

// The other half: the same repository with no account named still needs the
// key, and is told so. The Claude reviewer is a direct call to Anthropic
// there, and `fugaro secrets set anthropic-api-key` is the step that makes it
// work (config.AnthropicKeyNeeded, the rule init's own secrets stage asks).
func TestRepoEngineClaudeReviewWithoutAnAccountNeedsTheAnthropicKey(t *testing.T) {
	e, out, _ := stageAccountEngine(t, "")
	found := false
	for _, m := range e.r.res.Missing {
		if strings.Contains(m, config.AnthropicSecret) {
			found = true
		}
	}
	if !found {
		t.Errorf("the key is not listed as missing for a run whose reviewer goes direct to Anthropic: %v", e.r.res.Missing)
	}
	if !strings.Contains(out.String(), config.AnthropicSecret) {
		t.Errorf("the terminal does not ask for the key a direct reviewer needs:\n%s", out.String())
	}
}

// rigEngine is an engine over the rig's local config, as the converge builds
// it: no new config to write (old is the file's content).
func rigEngine(t *testing.T, r *initRig, o *initOptions) *initEngine {
	t.Helper()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetErr(&syncBuf{})
	run := &initRun{o: o, w: &syncBuf{}, in: bufio.NewReader(strings.NewReader("")), cmd: cmd}
	run.setProject(lc)
	spec, err := installOptions(o, lc)
	if err != nil {
		t.Fatal(err)
	}
	return &initEngine{r: run, lc: lc, spec: spec, path: r.cfg, old: old}
}

// With every input given, the repository stage's own Missing makes a run that
// never prompts name the GitHub App's ID before any stage runs. The flag that
// said so on the command line is gone (T11, docs/no-prompt-policy), so it is
// the run itself that carries the shape now, and the stage is driven on its own
// as the other one-stage tests drive theirs.
func TestARunThatNeverPromptsNamesAppIDFromTheStage(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	root := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
	t.Chdir(root)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name, nonInteractive: true, onboardRepo: "acme/app"})
	if _, err := initflow.Run(t.Context(), []initflow.Stage{newRepositoryStage(e)}, e.options()); err == nil ||
		!strings.Contains(err.Error(), "never prompts") || !strings.Contains(err.Error(), "missing --github-app-id") {
		t.Fatalf("%v", err)
	}
	if len(r.ran(t, "apply")) != 0 {
		t.Errorf("calls %q", r.calls(t))
	}
}

// A run that wrote a new machine's config from an installation is told so
// before it is asked anything:
// an unlisted repository's typed opt-in would be a prompt for a step that is
// then refused.
func TestRepoStageNewMachineRefusalComesBeforeTheTypedPrompt(t *testing.T) {
	dir := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
	t.Chdir(dir)
	fakeTerminal(t)
	e, out := stageEngine(t, "acme/app\n", nil)
	e.lc.Repos = nil // not listed: it would ask for owner/name
	e.newMachine = "wrote this machine's local config"
	s := newRepositoryStage(e)
	s.engineStage.run = func(context.Context) error {
		t.Error("the engine ran after a new machine's config was written")
		return nil
	}
	_, err := s.Apply(t.Context(), initflow.Env{Interactive: true})
	var ny *initflow.NeedsYouError
	if !errors.As(err, &ny) || !strings.Contains(ny.Left.Text, "this machine's local config") {
		t.Fatalf("err %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "Type") || strings.Contains(out.String(), "CONFIRM") {
		t.Errorf("asked before refusing:\n%s", out.String())
	}
}

// repoBuildRig is the head every update --repo test that reaches the build
// step writes: the rig, its installation's state, a reachable project layer
// and record bucket (a build resolves the layer and writes the repository's
// copy of it), the fake terraform's plan and outputs, and an isolated cache.
// The checkout's own head is each test's (project aurora, gcp_project
// proj-1234, matching r.script["output"]'s project_name).
func repoBuildRig(t *testing.T, extra string) *initRig {
	t.Helper()
	r := newInitRig(t)
	r.stateBucket()
	w, err := r.gcs.Bucket(t, initStateBucket).NewWriter(context.Background(), infra.StatePrefixInstallation+"/default.tfstate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r.appendConfig(t, "base_images: {base: "+sandboxBaseRelease+"}\n"+extra)
	r.script["show"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"x"}]}}}`}
	r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
	r.save(t)
	isolateCache(t)
	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(layerDir, "fugaro", "project-layer.yaml"), []byte(testProjectLayer), 0o644); err != nil {
		t.Fatal(err)
	}
	openLayer := layerBucketOpener
	t.Cleanup(func() { layerBucketOpener = openLayer })
	layerBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+layerDir) }
	openRecords := openRecordBucket
	t.Cleanup(func() { openRecordBucket = openRecords })
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+t.TempDir())
	}
	return r
}

// seedRepoSecrets gives acme/sandbox's own copies of names a version, so
// infra.NeedsBuild has nothing but the image record to judge a first build by.
func seedRepoSecrets(t *testing.T, r *initRig, names ...string) {
	t.Helper()
	slug := mustSlug("bitbucket", "acme/sandbox")
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		r.sm.Seed(gcp.SecretID(slug, name),
			map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}, []byte("tok"))
	}
}

// catalogTeam is the operator's catalog: one entry whose source is a
// Dockerfile Fugaro builds, which no default marker, so only a workflow that
// pins it by name runs it. The source is built rather than prebuilt because
// R1 (#1698, D1191) refuses a prebuilt entry on the baked workflow these
// tests use; the entry's image is still the catalog's own project-level
// build, never this repository's.
func catalogTeam() string {
	return "image_catalog:\n  entries:\n    - name: team\n      source: { kind: dockerfile, repo: acme/images, path: team/Dockerfile }\n"
}

// #1749's repository: its only workflow runs a catalog entry, so its job
// carries the entry's own reference and no per-repository image exists — no
// first build to offer, none to confirm (the confirmation is billable) and
// none to submit. The run reaches its end instead, writing the local config,
// which is what the converge's stages after the repository stage (the plugin
// pin among them) wait for: before, the build was submitted, failed at its
// render step because the base branch had no fugaro.yaml yet, and ended the
// run.
//
// Mutation (run, restore): drop `|| ws.CatalogEntry != ""` from NeedsBuild's
// skip guard and this test fails twice over — a build is submitted, and the
// output carries its CONFIRM banner.
func TestRepoEngineAsksNoBuildForACatalogWorkflow(t *testing.T) {
	r := repoBuildRig(t, catalogTeam())
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket, base_branch: main }\n" +
		"agent: { auth: oauth }\n" +
		"workflows:\n  app: { image_name: team, commands: { build: sh build.sh, test: sh test.sh } }\n"
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml))
	seedRepoSecrets(t, r, "bitbucket-token", "claude-oauth-token")
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 4))
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(fb.specs) != 0 {
		t.Fatalf("specs = %+v, want no per-repository build for a workflow a catalog entry gives its image to", fb.specs)
	}
	if strings.Contains(out.String(), "submits a Cloud Build") {
		t.Errorf("the run asked to confirm a build the entry's job never runs:\n%s", out.String())
	}
	// The engine reached its last step (the local config), which is what the
	// converge's stages after the repository stage need.
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.Repos["acme/sandbox"].Workflows; len(got) != 1 || got[0] != "app" {
		t.Errorf("the local config records %q, want the repository the run onboarded: the run did not reach its end", got)
	}
}

// A repository with one workflow on a catalog entry and one that builds its
// own image: only the second is offered a first build — the entry's job runs
// a reference this repository's build never writes.
//
// Mutation (run, restore): drop `|| ws.CatalogEntry != ""` from NeedsBuild's
// skip guard and both workflows are built.
func TestRepoEngineBuildsOnlyThePerRepositoryWorkflow(t *testing.T) {
	r := repoBuildRig(t, catalogTeam())
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket, base_branch: main }\n" +
		"agent: { auth: oauth }\n" +
		"workflows:\n" +
		"  app: { image_name: team, commands: { build: sh build.sh, test: sh test.sh } }\n" +
		"  api: { dockerfile: .fugaro/api.Dockerfile, commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml)
	testutil.WriteFiles(t, dir, map[string]string{".fugaro/api.Dockerfile": "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\nRUN git clone \"$REPO_URL\" /work/repo\n"})
	t.Chdir(dir)
	seedRepoSecrets(t, r, "bitbucket-token", "claude-oauth-token")
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 4))
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(fb.specs) != 1 || fb.specs[0].Workflow != "api" {
		t.Fatalf("specs = %+v, want only api's first build: app's job runs the catalog entry team", fb.specs)
	}
	if strings.Contains(out.String(), "submits a Cloud Build for acme/sandbox/app") {
		t.Errorf("the run asked to confirm a build for the catalog workflow:\n%s", out.String())
	}
}

// A first onboarding before /fugaro:setup's pull request is merged: the
// checkout holds fugaro.yaml and the base branch does not. The build clones
// the base branch and renders the file from it, so the run would spend a
// billable build to fail at that step, with the render step's own words —
// held on that reason instead, before the confirmation, naming the merge.
//
// Held, never refused: the apply has already landed when this is known, so
// the run goes on, writes the local config and reaches the stages after the
// repository stage (the plugin pin among them), exactly as it does when the
// GitHub App's pre-check holds a build. Only the billable build is left.
//
// Mutation (run, restore): drop repoEngine's baseBranchFugaroYAML call and
// the build is submitted and confirmed; make the hold return through
// retireLeftover instead (as the refusal first did) and the local config is
// left without the repository.
func TestRepoEngineRefusesTheFirstBuildWithoutFugaroYAMLOnTheBaseBranch(t *testing.T) {
	r := repoBuildRig(t, "")
	// The checkout: fugaro.yaml committed here, origin/main still at the
	// commit before it (repoCheckout fetches first, this commit comes after).
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", "")
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket, base_branch: main }\n" +
		"agent: { auth: oauth }\n" +
		"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, "fugaro.yaml")
	t.Chdir(dir)
	seedRepoSecrets(t, r, "bitbucket-token", "claude-oauth-token")
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 4))
	err := e.r.repoEngine(t.Context(), ".", "", true)
	if err == nil || ExitCode(err) != ExitUserError ||
		!strings.Contains(err.Error(), "fugaro.yaml is not on main yet: merge it before the first build") {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, out.String())
	}
	if len(fb.specs) != 0 {
		t.Fatalf("specs = %+v, want no build for a fugaro.yaml the base branch does not hold", fb.specs)
	}
	if len(e.r.buildsLeft) != 1 || e.r.buildsLeft[0] != "app" {
		t.Errorf("buildsLeft = %q, want the workflow whose build is held", e.r.buildsLeft)
	}
	// The run reached its last step: the first apply already made the
	// repository's resources, so they join the local config even though the
	// build is held, which is what the converge's stages after this one need.
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.Repos["acme/sandbox"]; len(got.Workflows) != 1 || got.Workflows[0] != "app" || got.BaseBranch != "main" {
		t.Errorf("the local config records %+v, want the repository the run onboarded: the run did not reach its end", got)
	}
}

// publishSharedNode publishes the policy node that marks a project's shared
// jobs (M6, docs/shared-jobs-default): the rules marker that makes the node
// visible to this run's own read (projectpolicy.ReadCarriedForwardShapeFree),
// the project's allow-list, and one profile serving provider for the
// repositories named. A repository these lists do not name is one no profile
// admits, which is the path M7 leaves exactly as it was.
func publishSharedNode(t *testing.T, db *gcpfake.RTDB, provider string, repos ...string) {
	t.Helper()
	publishSharedNodeAt(t, db, projectpolicy.Version, provider, repos...)
}

// publishSharedNodeAt is publishSharedNode with the version the node STATES,
// for the readers that have to answer the same way on a node written by the
// release behind (projectpolicy.Version-1) as on this release's: the version is
// the one fact a strict read refuses and the carried-forward read carries.
func publishSharedNodeAt(t *testing.T, db *gcpfake.RTDB, version int, provider string, repos ...string) {
	t.Helper()
	if len(repos) == 0 {
		t.Fatal("publishSharedNode needs the repositories the profile admits")
	}
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), map[string]any{
		"version":     version,
		"allow_repos": repos,
		"profiles": map[string]any{
			projectpolicy.DefaultProfileName: map[string]any{
				"provider": provider, "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
				"allow_repos": repos,
			},
		},
	})
}

// sharedRepoCheckout is the checkout both halves of the M7 tests drive: a
// bitbucket repository whose profile admits it on main, with one workflow that
// would build an image of its own and one repository-level secret. It is a
// repository the shared path must reach no build for, and a file whose
// `secrets:` earns M1's warning.
func sharedRepoCheckout(t *testing.T) string {
	t.Helper()
	return repoCheckout(t, "https://bitbucket.org/acme/sandbox.git",
		"version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket, base_branch: main }\n"+
			"agent: { auth: oauth }\n"+
			"workflows:\n  app:\n    commands: { build: sh build.sh, test: sh test.sh }\n"+
			"    secrets:\n      - { name: npm-token, env: WORKFLOW_SECRET }\n")
}

// TestOnboardingASharedRepoAppliesNoTerraform: a repository a deployed profile
// admits is onboarded by its local config entry, the profile's allow_repos (the
// shared config the same write publishes) and the project's records — and by
// nothing else (M7, D2312 as amended). No Terraform of its own runs at all:
// not the plan of a root nobody applies, not a state read, not a `state rm`;
// and no first image build, which is F5's per-repository half — the run reaches
// the machinery that would submit one and stops before it.
//
// M1's warning (D2313) is one line for the repository, printed once: the
// enrolment is the door with no secrets stage before it to say it, and a file
// declaring four secrets still earns one sentence.
//
// Mutation (run, restore): drop the `if spec.Shared` branch of repoEngine and
// this test fails on its first assertion — the repository root's plan and apply
// are in the fake's log, and its first build is submitted.
func TestOnboardingASharedRepoAppliesNoTerraform(t *testing.T) {
	infra.SharedJobBaked = true
	t.Cleanup(func() { infra.SharedJobBaked = false })
	repoSecretsOn(t) // the door as it ships, which is what M1's warning is about
	r := repoBuildRig(t, "")
	db := buildBudgetForRig(t, r)
	publishSharedNode(t, db, "bitbucket", "bitbucket/acme/sandbox")
	t.Chdir(sharedRepoCheckout(t))
	e := rigEngine(t, r, &initOptions{yes: true})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, "")
	res, err := initflow.Run(t.Context(), []initflow.Stage{newRepositoryStage(e)}, e.options())
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, sub := range []string{"plan", "apply", "state rm"} {
		if got := r.ran(t, sub); len(got) != 0 {
			t.Errorf("terraform %s ran for a shared repository: %q\n%s", sub, got, out.String())
		}
	}
	if len(fb.specs) != 0 {
		t.Errorf("the run submitted a build for a shared repository: %+v", fb.specs)
	}
	st := res.Stages[0]
	if st.State != initflow.Changed || !strings.Contains(st.Detail, "enrolled acme/sandbox with no repository-level Terraform") {
		t.Errorf("stage = %+v, want the enrolment as the stage's own outcome: a run that wrote the local config and the project's records is not 'No changes'", st)
	}
	if got := strings.Count(out.String(), "workflows.app.secrets: "); got != 1 {
		t.Errorf("M1's warning appears %d times, want once:\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "repository-level secrets (npm-token) are disabled for now and ignored") {
		t.Errorf("the warning is not M1's own sentence:\n%s", out.String())
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.Repos["acme/sandbox"]; len(got.Workflows) != 1 || got.Workflows[0] != "app" || got.BaseBranch != "main" {
		t.Errorf("the local config records %+v, want the repository this run enrolled", got)
	}
	warned := false
	for _, w := range e.r.res.Warnings {
		warned = warned || strings.Contains(w, "repository-level secrets (npm-token)")
	}
	if !warned {
		t.Errorf("the warning is not in the run's result: %v", e.r.res.Warnings)
	}
}

// TestARepoNoProfileAdmitsKeepsTheRepoRoot: M7 is a branch, not a replacement.
// A project that has published profiles is not a project whose every repository
// runs on a shared job: a repository no profile admits keeps the whole path it
// had — its own plan, its own apply, its own root — and the stage reports the
// apply and not an enrolment.
//
// Mutation (run, restore): make SharedRepo answer true for a repository no
// profile admits (drop the Admits call) and this test fails: no apply runs and
// the stage reports the enrolment line.
func TestARepoNoProfileAdmitsKeepsTheRepoRoot(t *testing.T) {
	r := repoBuildRig(t, catalogTeam())
	db := buildBudgetForRig(t, r)
	publishSharedNode(t, db, "bitbucket", "bitbucket/other/repo")
	yaml := "version: 1\nproject: aurora\ngcp_project: proj-1234\ngit: { provider: bitbucket, base_branch: main }\n" +
		"agent: { auth: oauth }\n" +
		"workflows:\n  app: { image_name: team, commands: { build: sh build.sh, test: sh test.sh } }\n"
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", yaml))
	e := rigEngine(t, r, &initOptions{})
	fb := useFakeBuilder(t)
	out := atTerminal(t, e, strings.Repeat(initProjectName+"\n", 4))
	res, err := initflow.Run(t.Context(), []initflow.Stage{newRepositoryStage(e)}, e.options())
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if got := r.ran(t, "apply"); len(got) != 1 {
		t.Errorf("apply ran %d times, want the repository root's one: a repository no profile admits keeps its own root\n%s", len(got), out.String())
	}
	if st := res.Stages[0]; !strings.Contains(st.Detail, "applied:") {
		t.Errorf("stage = %+v, want the apply as the stage's own outcome", st)
	}
	if strings.Contains(out.String(), "with no repository-level Terraform") {
		t.Errorf("a repository no profile admits was enrolled instead of applied:\n%s", out.String())
	}
	if len(fb.specs) != 0 {
		t.Errorf("a build was submitted for a workflow whose image the catalog entry gives: %+v", fb.specs)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.Repos["acme/sandbox"]; len(got.Workflows) != 1 || got.Workflows[0] != "app" {
		t.Errorf("the local config records %+v, want the repository this run onboarded", got)
	}
}

// TestRemovingASharedRepoIsAConfigChange: `--forget` for a repository a
// deployed profile admits is the local config entry taken away (and the shared
// config published again, which is what takes it out of the profile's
// allow_repos). Nothing of the root's removal runs, because there is no root
// of this door's to remove: no state is read, no address is removed from it and
// no state object is deleted, so nothing is confirmed either — the removal
// destroys nothing, and a confirmation for it would be a step with no fact
// behind it.
//
// The mutation is the shared arm of repoEngine's forget branch: drop it and
// this test fails on the first assertion, because forgetRepo reads the state
// and runs `state rm`.
func TestRemovingASharedRepoIsAConfigChange(t *testing.T) {
	r := repoBuildRig(t, "")
	db := buildBudgetForRig(t, r)
	publishSharedNode(t, db, "bitbucket", "bitbucket/acme/sandbox")
	t.Chdir(sharedRepoCheckout(t))
	e := rigEngine(t, r, &initOptions{yes: true, forget: true})
	out := atTerminal(t, e, "")
	if err := e.r.repoEngine(t.Context(), ".", "", true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, sub := range []string{"plan", "apply", "state rm"} {
		if got := r.ran(t, sub); len(got) != 0 {
			t.Errorf("terraform %s ran for a shared repository's removal: %q\n%s", sub, got, out.String())
		}
	}
	if !e.r.res.Forgotten {
		t.Error("the result does not say the repository was forgotten")
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lc.Repos["acme/sandbox"]; ok {
		t.Errorf("the local config still records the repository this run removed: %+v", lc.Repos)
	}
	if !strings.Contains(out.String(), "left the local config; no repository-level Terraform ran, and nothing was destroyed") {
		t.Errorf("the run does not say what it did:\n%s", out.String())
	}
}

// A checkout on another branch must not stop the walk: the walk reads every
// repository at its default branch, so one machine's working tree left the
// stages behind it (the images' rebuild among them) unrun for the whole
// project, and 0.32.0's go image stayed on the previous release's base.
func TestWalkCoversACheckoutOnAnotherBranchButNotAnInvalidOne(t *testing.T) {
	e, _ := stageEngine(t, "", nil)
	switched := switchLeft("master")
	validate := initflow.Left{Stage: initflow.Repository, Kind: initflow.LeftCommand, Text: selfCommand() + " validate"}
	for _, c := range []struct {
		name string
		st   initflow.Status
		want bool
	}{
		{"another branch", initflow.Status{State: initflow.NeedsYou, Left: &switched}, true},
		{"an invalid default branch file", initflow.Status{State: initflow.NeedsYou, Left: &validate}, false},
		{"a skipped checkout", initflow.Status{State: initflow.Skipped}, true},
	} {
		s := newRepositoryStage(e)
		s.st = c.st
		if got := s.covers(); got != c.want {
			t.Errorf("%s: covers() = %v, want %v", c.name, got, c.want)
		}
	}
}

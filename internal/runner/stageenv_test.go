package runner

//fugaro:labels core

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// envValue is name's value in env and whether it is set at all.
func envValue(env []string, name string) (string, bool) {
	v, ok := "", false
	for _, kv := range env {
		if k, val, found := strings.Cut(kv, "="); found && k == name {
			v, ok = val, true
		}
	}
	return v, ok
}

// envFile reads the `env` dump a command wrote to path.
func envFile(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the command left no env dump: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestStageAgentEnvNamesTheStage(t *testing.T) {
	r := &run{env: []string{"PATH=/usr/bin:/bin"}}
	for stage, want := range map[string]string{
		"implement":      "implement",
		"fix":            "fix",
		"plan":           "plan",
		"review_first":   "review",
		"review":         "review",
		stageAdversarial: "review",
		stageTriage:      "review",
		stageMergeJudge:  "review",
	} {
		env, err := r.stageAgentEnv(stage, map[string]string{"FUGARO_STAGE": "shadowed"})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := envValue(env, "FUGARO_STAGE"); got != want {
			t.Errorf("stage %s: FUGARO_STAGE = %q, want %q", stage, got, want)
		}
		if _, ok := envValue(env, "FUGARO_VERIFY"); ok {
			t.Errorf("stage %s: an agent stage carries FUGARO_VERIFY", stage)
		}
	}
	for _, stage := range []string{stageDiagnose, checkpointStageName} {
		env, err := r.stageAgentEnv(stage, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := envValue(env, "FUGARO_STAGE"); ok {
			t.Errorf("stage %s: FUGARO_STAGE = %q, a value outside the fixed set", stage, v)
		}
	}
}

func TestVerifyEnvSaysFinal(t *testing.T) {
	dump := filepath.Join(t.TempDir(), "env")
	f := newServed(t, "env > "+dump)
	f.r.env = []string{"PATH=/usr/bin:/bin", "HOME=" + f.repo}
	f.r.rec = &runstore.Record{Workflow: "w"}
	f.r.d.Now, f.r.d.WorkDir = time.Now, f.repo
	f.r.wf.Timeouts.Total.Duration = time.Hour

	check := func(what, want string) {
		t.Helper()
		env := envFile(t, dump)
		if got, _ := envValue(env, "FUGARO_VERIFY"); got != want {
			t.Errorf("%s: FUGARO_VERIFY = %q, want %q", what, got, want)
		}
		if v, ok := envValue(env, "FUGARO_STAGE"); ok {
			t.Errorf("%s: a verify carries FUGARO_STAGE=%q", what, v)
		}
		os.Remove(dump)
	}

	if resp, err := f.ask(verify.Request{Kind: verify.KindTest}); err != nil || !resp.Passed {
		t.Fatalf("served verify: %+v, %v", resp, err)
	}
	check("the agent's served verify", "intermediate")

	f.r.verifyOnce(context.Background(), verify.KindTest, "an autofix commit", false)
	check("an intermediate runner verify", "intermediate")

	if _, err := f.r.runGate(context.Background(), []recipe.Step{{Command: recipe.CheckTest}}); err != nil {
		t.Fatal(err)
	}
	check("the check gate", "intermediate")

	f.r.verifyOnce(context.Background(), verify.KindTest, "a report step", true)
	check("a final runner verify", "final")

	commitOnHead(t, f.repo)
	f.r.finalVerify(context.Background())
	check("the run's last verify", "final")
}

// commitOnHead moves HEAD so finalVerify finds no record already verifying it.
func commitOnHead(t *testing.T, repo string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "moved.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, repo, "add", "moved.txt")
	testutil.Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "move")
}

func TestPRUnsetBeforeThePullRequest(t *testing.T) {
	r := &run{env: []string{"PATH=/usr/bin:/bin"}, rec: &runstore.Record{}}
	env, err := r.stageAgentEnv("implement", nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := envValue(env, "FUGARO_PR"); ok {
		t.Fatalf("FUGARO_PR = %q before the pull request exists", v)
	}
	r.rec.PR = &runstore.PRRef{Number: 42}
	env, err = r.stageAgentEnv("fix", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := envValue(env, "FUGARO_PR"); got != "42" {
		t.Fatalf("FUGARO_PR = %q once the pull request exists, want 42", got)
	}
}

func TestStageAgentEnvDropsEarlierCopies(t *testing.T) {
	r := &run{env: []string{"PATH=/usr/bin:/bin", "FUGARO_STAGE=x", "FUGARO_VERIFY=final", "FUGARO_PR=9"}, rec: &runstore.Record{}}
	env, err := r.stageAgentEnv(stageDiagnose, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"FUGARO_STAGE", "FUGARO_VERIFY", "FUGARO_PR"} {
		if v, ok := envValue(env, name); ok {
			t.Errorf("%s=%q survived from the base environment", name, v)
		}
	}
}

func TestVerifyEnvServedFinal(t *testing.T) {
	dump := filepath.Join(t.TempDir(), "env")
	f := newServed(t, "env > "+dump)
	f.r.env = []string{"PATH=/usr/bin:/bin", "HOME=" + f.repo}
	if resp, err := f.ask(verify.Request{Kind: verify.KindTest, Final: true}); err != nil || !resp.Passed {
		t.Fatalf("served verify: %+v, %v", resp, err)
	}
	if got, _ := envValue(envFile(t, dump), "FUGARO_VERIFY"); got != "final" {
		t.Fatalf("FUGARO_VERIFY = %q in a served final verify, want final", got)
	}
}

func TestRenderCommandSaysRender(t *testing.T) {
	dir := t.TempDir()
	dump := filepath.Join(dir, "env")
	r := &run{
		d:      Deps{WorkDir: dir, Now: time.Now, Log: slog.New(slog.DiscardHandler)},
		env:    []string{"PATH=/usr/bin:/bin"},
		rec:    &runstore.Record{PR: &runstore.PRRef{Number: 7}},
		budget: Budget{Start: time.Now(), Total: time.Hour, Reserve: time.Minute, Now: time.Now},
	}
	r.wf.Commands.Render = "env > " + dump
	r.wf.Timeouts.Render.Duration = time.Minute
	if _, err := r.runRender(context.Background()); err != nil {
		t.Fatal(err)
	}
	env := envFile(t, dump)
	if got, _ := envValue(env, "FUGARO_STAGE"); got != "render" {
		t.Errorf("FUGARO_STAGE = %q, want render", got)
	}
	if got, _ := envValue(env, "FUGARO_PR"); got != "7" {
		t.Errorf("FUGARO_PR = %q, want 7", got)
	}
	if v, ok := envValue(env, "FUGARO_VERIFY"); ok {
		t.Errorf("the render carries FUGARO_VERIFY=%q", v)
	}
}

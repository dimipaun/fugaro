package runner_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

const plainURL = "https://registry.example.com/plain"

// plainEnvLayer is runnerLayer with a project env: and a template env: of the
// given YAML flow maps.
func plainEnvLayer(project, template string) string {
	return strings.Replace(runnerLayer, "  app:\n", "  app:\n    env: "+template+"\n", 1) + "env: " + project + "\n"
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestPlainEnvReachesTheRun(t *testing.T) {
	dir := t.TempDir()
	built, flown := filepath.Join(dir, "built"), filepath.Join(dir, "preflight")
	layer := strings.Replace(plainEnvLayer("{ REGISTRY_URL: "+plainURL+" }", "{ REGISTRY_USERNAME: ci-user }"),
		"build: sh build.sh", `build: 'echo "$REGISTRY_URL $REGISTRY_USERNAME" > `+built+`'`, 1) +
		"preflight:\n  - 'echo \"$REGISTRY_URL\" > " + flown + "'\n"
	h := newHarness(t, layeredRepo, layerSpec(layer))
	// Run takes Deps by value: spare capacity makes the runner's appends to its
	// own environment land in an array this test can read.
	h.deps.Env = slices.Grow(h.deps.Env, 32)
	var agentSaw string
	rec, err := h.run(t,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			agentSaw = envValue(req.Env, "REGISTRY_URL") + " " + envValue(req.Env, "REGISTRY_USERNAME")
			// The build command, as the agent's `fugaro verify build` runs it.
			if _, err := verify.Run(ctx, verify.Options{StateDir: envValue(req.Env, "FUGARO_STATE_DIR"), Kind: verify.KindBuild, Env: req.Env, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
				t.Fatal(err)
			}
			return implement("feature")(t, ctx, req)
		},
		review("ship", 0))
	mustReady(t, rec, err)
	want := plainURL + " ci-user"
	if agentSaw != want {
		t.Errorf("the agent saw %q", agentSaw)
	}
	if got := fileText(t, built); got != want {
		t.Errorf("the build saw %q", got)
	}
	if got := fileText(t, flown); got != plainURL {
		t.Errorf("preflight saw %q", got)
	}
	if got := envValue(h.deps.Env[:cap(h.deps.Env)], "REGISTRY_URL"); got != "" {
		t.Errorf("the runner's own environment holds %q", got)
	}
}

func TestPlainEnvIsNotASecret(t *testing.T) {
	h := newHarness(t, layeredRepo, layerSpec(plainEnvLayer("{ REGISTRY_URL: "+plainURL+" }", "{}")))
	var logs strings.Builder
	h.deps.Log = runner.NewLogger(&logs)
	rec, err := h.run(t,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			shell(t, req, `echo "$REGISTRY_URL" > url.txt && git add url.txt && git commit -qm 'Add url'`)
			res, err := implement("feature")(t, ctx, req)
			_, _ = req.Stderr.Write([]byte("debug: using " + plainURL + "\n"))
			pr := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "pr.md")
			if werr := os.WriteFile(pr, []byte("# Add "+plainURL+"\n\nAdds url.txt."), 0o644); werr != nil {
				t.Fatal(werr)
			}
			return res, err
		},
		review("ship", 0))
	mustReady(t, rec, err)
	// Nothing else in this run is redacted, so any marker is the plain value's.
	if keys := objectsContaining(t, h, "[REDACTED]"); len(keys) > 0 {
		t.Errorf("the value is redacted in %v", keys)
	}
	if got := testutil.Git(t, h.remote, "show", "fugaro/"+runID+":url.txt"); got != plainURL {
		t.Errorf("url.txt on the remote = %q", got)
	}
	if !strings.Contains(logs.String(), "debug: using "+plainURL) {
		t.Errorf("the log redacted the value: %s", logs.String())
	}
	if pr := onlyPR(t, h.provider); pr.Title != "Add "+plainURL {
		t.Errorf("title = %q", pr.Title)
	}
}

func TestPlainEnvInAReviewRun(t *testing.T) {
	spec := reviewTaskSpec("reviewonly", reviewOnlyYAML, 7)
	spec.ProjectLayer = layerSpec(plainEnvLayer("{ REGISTRY_URL: "+plainURL+", FIXTURE_FAILS_FILE: plain }", "{}")).ProjectLayer
	h := newHarness(t, layeredRepo, spec)
	pushReviewBranch(t, h, "feature", func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"other.txt": "x\n"})
	})
	addPR(h, 7, "feature", "")
	var env []string
	if _, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		env = req.Env
		return review("changes", 1)(t, ctx, req)
	}); err != nil {
		t.Fatal(err)
	}
	if got := envValue(env, "REGISTRY_URL"); got != plainURL {
		t.Errorf("the review agent saw %q", got)
	}
	if got := envValue(env, "FIXTURE_FAILS_FILE"); got != "" {
		t.Errorf("FIXTURE_FAILS_FILE = %q, a secret's name, reached the review agent", got)
	}
}

func TestPlainEnvAndAPublication(t *testing.T) {
	built := filepath.Join(t.TempDir(), "built")
	repo := layeredRepo + `    publications:
      - names: [lib]
        build: ['echo "$VERSION_SUFFIX $REGISTRY_DEPLOY" > ` + built + `']
        version: ['echo 1.2.3-$VERSION_SUFFIX']
        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]
`
	spec := layerSpec(plainEnvLayer("{ VERSION_SUFFIX: rc, REGISTRY_DEPLOY: plain }", "{}"))
	spec.Workflow, spec.Publish = "app", []string{"lib"}
	h := newHarness(t, repo, spec)
	h.deps.Env = append(h.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
	var agentSaw []string
	rec, err := h.run(t,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			agentSaw = req.Env
			return implement("feature")(t, ctx, req)
		},
		review("ship", 0))
	mustReady(t, rec, err)
	if len(rec.Publications) != 1 || rec.Publications[0].Version != "1.2.3-rc" {
		t.Fatalf("publications = %+v", rec.Publications)
	}
	if got := fileText(t, built); got != "rc "+publishSecretValue {
		t.Errorf("the build saw %q", got)
	}
	if got := envValue(agentSaw, "REGISTRY_DEPLOY"); got != "" {
		t.Errorf("the agent saw REGISTRY_DEPLOY = %q", got)
	}
}

func TestPlainEnvUnderRunEnv(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	layer := strings.Replace(plainEnvLayer("{ RUN_E2E: plain, REGISTRY_URL: "+plainURL+" }", "{}"), "      test: sh test.sh\n",
		"      test:\n        - name: cli\n          run: ['echo \"$RUN_E2E $REGISTRY_URL\" > "+ran+"; sh test.sh']\n", 1)
	layer = strings.NewReplacer("version: 1\n", "version: 2\n", "build: sh build.sh", "build: [sh build.sh]").Replace(layer)
	spec := layerSpec(layer)
	spec.Workflow, spec.ShardEnv = "app", map[string]string{"RUN_E2E": "1"}
	h := newHarness(t, strings.Replace(layeredRepo, "version: 1\n", "version: 2\n", 1), spec)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if got := fileText(t, ran); got != "1 "+plainURL {
		t.Errorf("the test command saw %q, want the run's own RUN_E2E and the plain REGISTRY_URL", got)
	}
}

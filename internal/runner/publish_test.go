package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const publishSecretValue = "publication-deploy-value-51c2"

// publishConfig is the fixture's configuration with one publication, whose
// build runs command.
func publishConfig(t *testing.T, command string) string {
	t.Helper()
	cfg := testutil.FixtureFiles(t)["fugaro.yaml"]
	out := strings.Replace(cfg, "    timeouts:", `    publications:
      - names: [lib-api, lib-client]
        build: ['`+command+`']
        version: ['echo "[$REGISTRY_DEPLOY]" >&2; echo 1.2.3-${REGISTRY_DEPLOY}rc']
        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]
    timeouts:`, 1)
	if out == cfg {
		t.Fatal("the fixture's timeouts line moved")
	}
	return out
}

func publishHarness(t *testing.T, command string, publish ...string) *harness {
	t.Helper()
	h := newHarness(t, publishConfig(t, command), &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main",
		Workflow: "app", Task: "Add a feature", Publish: publish})
	h.deps.Env = append(h.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
	return h
}

// TestPublishReadyRun: the version runs without the secret and the build with
// it, the agent never holds it, and no write of the record shows the run
// succeeded without its publications.
func TestPublishReadyRun(t *testing.T) {
	built := filepath.Join(t.TempDir(), "built")
	h := publishHarness(t, `echo "$REGISTRY_DEPLOY" > `+built, "lib-client")
	var early int
	runner.SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
		if rec.Status == runstore.StatusSucceeded && len(rec.Publications) == 0 {
			early++
		}
		return s.WriteRecord(ctx, rec)
	})
	var agentSaw string
	rec, err := h.run(t,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			agentSaw = envValue(req.Env, "REGISTRY_DEPLOY")
			return implement("feature")(t, ctx, req)
		},
		review("ship", 0))
	mustReady(t, rec, err)
	if len(rec.Publications) != 2 {
		t.Fatalf("publications = %+v", rec.Publications)
	}
	for _, p := range rec.Publications {
		if p.Status != runstore.PublicationPublished || p.Version != "1.2.3-rc" || p.Commit != rec.PushedHead || p.PublishedAt == nil {
			t.Errorf("publication = %+v", p)
		}
	}
	if got, err := os.ReadFile(built); err != nil || strings.TrimSpace(string(got)) != publishSecretValue {
		t.Errorf("the build saw %q (%v), want the secret", got, err)
	}
	if agentSaw != "" || envValue(h.deps.Env, "REGISTRY_DEPLOY") != publishSecretValue {
		t.Errorf("the agent saw %q", agentSaw)
	}
	if early != 0 {
		t.Errorf("%d writes showed a succeeded run without its publications", early)
	}
}

// TestPublishFailedKeepsReady: a failed build, and a name no publication
// declares, are recorded and leave the outcome alone; the reason carries
// neither the output nor the secret.
func TestPublishFailedKeepsReady(t *testing.T) {
	h := publishHarness(t, `echo "leak $REGISTRY_DEPLOY"; exit 3`, "lib-api", "nope")
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if len(rec.Publications) != 3 {
		t.Fatalf("publications = %+v", rec.Publications)
	}
	for _, p := range rec.Publications {
		if p.Status != runstore.PublicationFailed || p.Reason == "" || strings.Contains(p.Reason, "leak") ||
			strings.Contains(p.Reason, publishSecretValue) {
			t.Errorf("publication = %+v", p)
		}
	}
	if last := rec.Publications[2]; last.Name != "nope" || !strings.Contains(last.Reason, "no publication") {
		t.Errorf("unknown name = %+v", last)
	}
}

// TestPublishDraftPublishesNothing: only a ready run publishes.
func TestPublishDraftPublishesNothing(t *testing.T) {
	built := filepath.Join(t.TempDir(), "built")
	h := publishHarness(t, "touch "+built, "lib-api")
	spec, err := h.store.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.Draft = true
	h.setSpec(t, spec)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeDraft {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if _, err := os.Stat(built); err == nil || len(rec.Publications) != 0 {
		t.Errorf("a draft run published: %+v", rec.Publications)
	}
}

// TestPublishSecretBuildWritesNoCache: a build that held a secret may have put
// it under a cached path, so the run writes no cache.
func TestPublishSecretBuildWritesNoCache(t *testing.T) {
	cfg := strings.Replace(cacheYAML, "    timeouts:", `    publications:
      - names: [lib]
        build: ['mkdir -p "$HOME/.fugaro-test-cache" && echo "$REGISTRY_DEPLOY" > "$HOME/.fugaro-test-cache/settings"']
        version: ['echo 1.0.0']
        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]
    timeouts:`, 1)
	h := newHarness(t, cfg, &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main",
		Workflow: "app", Task: "Add a feature", Publish: []string{"lib"}})
	h.deps.Env = append(h.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
	b := withBucket(h)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if len(rec.Publications) != 1 || rec.Publications[0].Status != runstore.PublicationPublished {
		t.Fatalf("publications = %+v", rec.Publications)
	}
	it := b.List(&blob.ListOptions{Prefix: "cache/"})
	if obj, err := it.Next(context.Background()); err == nil {
		t.Fatalf("a run that built with a secret wrote a cache: %s", obj.Key)
	}
}

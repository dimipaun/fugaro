package runner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// commitVersion is a version read from the commit alone, as a real one is.
const commitVersion = "echo 1.0.0-$(git rev-parse HEAD)"

// withEarly is cfg with one on_request publication, whose build runs build.
func withEarly(t *testing.T, cfg, build string) string {
	t.Helper()
	out := strings.Replace(cfg, "    timeouts:", `    publications:
      - names: [lib-api, lib-client]
        publish_at: on_request
        build: ['`+build+`']
        version: ['`+commitVersion+`']
        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]
    timeouts:`, 1)
	if out == cfg {
		t.Fatal("the fixture's timeouts line moved")
	}
	return out
}

func newEarlyRig(t *testing.T, build string) *ckptRig {
	t.Helper()
	g := newCkptRig(t, withEarly(t, prCfg(t, 2, ""), build))
	g.publishes(t)
	return g
}

func (h *harness) publishes(t *testing.T) {
	t.Helper()
	spec, err := h.store.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.Publish = []string{"lib-api"}
	h.setSpec(t, spec)
	h.deps.Env = append(h.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
}

// ask writes the request file as the agent does.
func ask(t *testing.T, req agent.Request, asked map[string]string) {
	t.Helper()
	b, err := json.Marshal(asked)
	if err != nil {
		t.Fatal(err)
	}
	writeRequest(t, req, string(b))
}

func writeRequest(t *testing.T, req agent.Request, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), runner.PublishRequestFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// eventually fails t unless ok answers true within 20 seconds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

// stored is the saved record's entry for lib-api.
func (h *harness) stored(t *testing.T) (runstore.Publication, bool) {
	t.Helper()
	rec, err := h.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := rec.FindPublication("lib-api")
	if err != nil {
		t.Fatal(err)
	}
	return p, found
}

// pollUntilPublished polls until the saved record holds lib-api for sha.
func (g *ckptRig) pollUntilPublished(t *testing.T, sha string) runstore.Publication {
	t.Helper()
	var p runstore.Publication
	eventually(t, "a record of the early publish", func() bool {
		g.tick()
		var found bool
		p, found = g.stored(t)
		return found && p.Commit == sha
	})
	return p
}

// gated is a build that says it started and waits for open.
func gated(dir string) (build, started, open string) {
	started, open = filepath.Join(dir, "started"), filepath.Join(dir, "open")
	return "touch " + started + "; while [ ! -e " + open + " ]; do sleep 0.05; done", started, open
}

func TestEarlyPublishMidStage(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	g := newEarlyRig(t, `echo "$(pwd) $(git rev-parse HEAD) $(ls wip.txt later.txt 2>/dev/null | tr "\n" ,) $REGISTRY_DEPLOY" >> `+seen)
	var first string
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		first = commitWIP(t, req, "wip")
		later := commitWIP(t, req, "later")
		ask(t, req, map[string]string{"lib-client": first})
		p := g.pollUntilPublished(t, first)
		if p.Status != runstore.PublicationPublished || p.Version != "1.0.0-"+first {
			t.Errorf("publication = %+v", p)
		}
		rec, err := g.store.ReadRecord(ctx)
		if err != nil || rec.Status != runstore.StatusRunning || rec.PR == nil || len(rec.Publications) != 2 {
			t.Errorf("rec = %+v, err = %v", rec, err)
		}
		if head := headOf(t, req); head != later {
			t.Errorf("the checkout moved to %s", head)
		}
		g.tick() // the same request is not built twice
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
	if len(rec.Publications) != 2 {
		t.Fatalf("publications = %+v", rec.Publications)
	}
	for _, p := range rec.Publications {
		if p.Status != runstore.PublicationPublished || p.Commit != rec.PushedHead || p.Version != "1.0.0-"+rec.PushedHead || p.Reason != "" {
			t.Errorf("at the end: %+v", p)
		}
	}
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d builds: %q", len(lines), lines)
	}
	f := strings.Fields(lines[0])
	if len(f) != 4 || f[1] != first || f[2] != "wip.txt," || f[3] != publishSecretValue {
		t.Fatalf("the early build saw %q", f)
	}
	for _, dir := range []string{g.deps.WorkDir, g.deps.StateDir} {
		if strings.HasPrefix(f[0], dir) {
			t.Errorf("the early build ran inside %s", dir)
		}
	}
	if exists(f[0]) || strings.Contains(testutil.Git(t, g.deps.WorkDir, "worktree", "list"), "fugaro-publish-") {
		t.Errorf("the worktree %s was left behind", f[0])
	}
}

// TestEarlyPublishWaitsForPR: nothing is built while no pull request opened.
func TestEarlyPublishWaitsForPR(t *testing.T) {
	built := filepath.Join(t.TempDir(), "built")
	g := newEarlyRig(t, "touch "+built)
	g.provider.FailEnsure = 3 // one open's attempts
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha := commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": sha})
		g.tick()
		g.tick()
		if remoteTip(t, g.harness) != sha || storedPR(t, g.harness) != nil || exists(built) {
			t.Errorf("remote at %s, PR %+v, built %v", remoteTip(t, g.harness), storedPR(t, g.harness), exists(built))
		}
		commitWIP(t, req, "more")
		g.settle() // the next checkpoint opens it
		g.pollUntilPublished(t, sha)
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
}

// TestEarlyPublishSurvivesStageEnd: the build goes on after its stage, and the
// review stage's poll records it.
func TestEarlyPublishSurvivesStageEnd(t *testing.T) {
	build, started, open := gated(t.TempDir())
	g := newEarlyRig(t, build)
	var sha string
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha = commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": sha})
		g.tick()
		eventually(t, "the build's start", func() bool { return exists(started) })
		return implement("feature")(t, ctx, req)
	}, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if p, found := g.stored(t); found {
			t.Errorf("recorded before it ended: %+v", p)
		}
		touch(t, open)
		if p := g.pollUntilPublished(t, sha); p.Status != runstore.PublicationPublished {
			t.Errorf("publication = %+v", p)
		}
		return review("ship", 0)(t, ctx, req)
	})
	mustReady(t, rec, err)
}

// startsBuild commits, asks, and returns once the build is going.
func startsBuild(g *ckptRig, started string, then step) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		ask(t, req, map[string]string{"lib-api": commitWIP(t, req, "wip")})
		g.tick()
		eventually(t, "the build's start", func() bool { return exists(started) })
		return then(t, ctx, req)
	}
}

func (h *harness) wantStopped(t *testing.T) {
	t.Helper()
	p, found := h.stored(t)
	if !found || p.Status != runstore.PublicationFailed || p.Reason != "the build command was stopped as the run ended" {
		t.Errorf("publication = %+v, found %v", p, found)
	}
}

func TestEarlyPublishStopsOnHaltCancelAndPause(t *testing.T) {
	t.Run("halt", func(t *testing.T) {
		b := newHandleBox(t)
		build, started, _ := gated(t.TempDir())
		g := newEarlyRig(t, build)
		rec, err := g.run(t, startsBuild(g, started, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			if !b.h.HaltNow(runCapHalt) {
				t.Error("HaltNow was refused")
			}
			// Before the stage ends: the halt itself stops the build.
			eventually(t, "the stopped build's record", func() bool { g.tick(); _, found := g.stored(t); return found })
			return agent.Result{CostUSD: 1}, nil
		}))
		if err != nil || rec.Status != runstore.StatusHalted {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		g.wantStopped(t)
	})
	t.Run("cancel", func(t *testing.T) {
		build, started, _ := gated(t.TempDir())
		g := newEarlyRig(t, build)
		rec, err := g.run(t, startsBuild(g, started, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			if err := g.store.RequestCancel(context.Background()); err != nil {
				t.Fatal(err)
			}
			return blockUntilDone(t, ctx, req)
		}))
		if err != nil || rec.Status != runstore.StatusCancelled {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		g.wantStopped(t)
	})
	t.Run("pause", func(t *testing.T) {
		build, started, _ := gated(t.TempDir())
		tick := runner.DriveCheckpoints(t)
		b := pauseRunCfg(t, &pauseService{}, withEarly(t, secretsConfig(t, "  first_line_review: off\n"), build))
		b.publishes(t)
		handle := watchRun(t)
		runner.SetCredsWait(t, noWait(t))
		reset := time.Now().Add(3 * time.Minute)
		g := &ckptRig{harness: b.harness, tick: tick}
		rec, err := b.run(t, suspendingStage(handle, reset, reset.Add(time.Minute), startsBuild(g, started, implement("feature"))))
		if err != nil || rec.Status != runstore.StatusPaused {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		g.wantStopped(t)
	})
}

// TestEarlyPublishCollectedOnEveryEnding: the ways a run ends without a
// publish step each stop the build and save its result.
func TestEarlyPublishCollectedOnEveryEnding(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prep    func(s *task.Spec)
		end     func(t *testing.T, g *ckptRig, req agent.Request)
		wantErr bool
		outcome runstore.Outcome
	}{
		{name: "a draft", outcome: runstore.OutcomeDraft, prep: func(s *task.Spec) { s.Draft = true }, end: func(*testing.T, *ckptRig, agent.Request) {}},
		{name: "a closed pull request", outcome: runstore.OutcomeNone, end: func(t *testing.T, g *ckptRig, req agent.Request) { closePR(g.harness) }},
		{name: "cancel --now", outcome: runstore.OutcomeDraft, end: func(t *testing.T, g *ckptRig, req agent.Request) {
			if err := g.store.RequestCancelNow(context.Background()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a refused push", outcome: runstore.OutcomeNone, wantErr: true, end: func(t *testing.T, g *ckptRig, req agent.Request) {
			refuseAll(t, g.remote, "GH013: Repository rule violations found for refs/heads/x. Commits must have verified signatures.")
		}},
		{name: "a failed push", outcome: runstore.OutcomeNone, wantErr: true, end: func(t *testing.T, g *ckptRig, req agent.Request) {
			if err := os.Rename(g.remote, g.remote+".gone"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, started, _ := gated(t.TempDir())
			g := newEarlyRig(t, build)
			if tc.prep != nil {
				spec, err := g.store.ReadTask(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				tc.prep(spec)
				g.setSpec(t, spec)
			}
			rec, err := g.run(t, startsBuild(g, started, implement("feature")),
				func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
					tc.end(t, g, req)
					commitWIP(t, req, "last")
					return review("changes", 0)(t, ctx, req)
				}, commitOnly("fix"), review("ship", 0))
			if tc.wantErr != (err != nil) {
				t.Fatalf("err = %v", err)
			}
			if err == nil && rec.Outcome != tc.outcome {
				t.Fatalf("rec = %+v", rec)
			}
			g.wantStopped(t)
		})
	}
}

// TestEarlyPublishAtTheBoundaryThatOpensTheDraft: no poll ran; the boundary
// that opens the draft takes the request right after.
func TestEarlyPublishAtTheBoundaryThatOpensTheDraft(t *testing.T) {
	g := newEarlyRig(t, "true")
	var sha string
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha = commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": sha})
		return implement("feature")(t, ctx, req)
	}, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if p := g.pollUntilPublished(t, sha); p.Status != runstore.PublicationPublished {
			t.Errorf("publication = %+v", p)
		}
		return review("ship", 0)(t, ctx, req)
	})
	mustReady(t, rec, err)
}

// TestEarlyPublishDuringCredentialRefresh: pushes that change the run's git
// credentials go on beside a build; the race detector is the assertion.
func TestEarlyPublishDuringCredentialRefresh(t *testing.T) {
	build, started, open := gated(t.TempDir())
	g := newEarlyRig(t, build)
	var minted atomic.Int32
	g.provider.Auth = func(time.Duration) gitprov.GitAuth {
		return gitprov.GitAuth{Env: map[string]string{"HOST_TOKEN": fmt.Sprintf("minted-%04d", minted.Add(1))}}
	}
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha := commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": sha})
		g.tick()
		before := minted.Load()
		for i := range 3 {
			commitWIP(t, req, fmt.Sprintf("more%d", i))
			g.settle()
		}
		if minted.Load() == before {
			t.Error("no push refreshed the credentials")
		}
		eventually(t, "the build's start", func() bool { return exists(started) })
		touch(t, open)
		g.pollUntilPublished(t, sha)
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
}

// TestEarlyPublishTimesOut: the limit is named, and the end tries again.
func TestEarlyPublishTimesOut(t *testing.T) {
	runner.SetEarlyPublishLimit(t, 3*time.Second)
	once := filepath.Join(t.TempDir(), "once")
	g := newEarlyRig(t, "[ -e "+once+" ] || { touch "+once+"; sleep 60; }")
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha := commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": sha})
		p := g.pollUntilPublished(t, sha)
		if p.Status != runstore.PublicationFailed || p.Reason != "the build command ran past the 3s an early publish has" {
			t.Errorf("publication = %+v", p)
		}
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
	if p, _ := g.stored(t); p.Status != runstore.PublicationPublished || p.Commit != rec.PushedHead {
		t.Errorf("at the end: %+v", p)
	}
}

func TestEarlyPublishBadRequestIgnored(t *testing.T) {
	built := filepath.Join(t.TempDir(), "built")
	g := newEarlyRig(t, "touch "+built)
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		start := headOf(t, req)
		sha := commitWIP(t, req, "wip")
		shell(t, req, "git checkout -q --detach && git commit -q --allow-empty -m aside && git rev-parse HEAD > ../aside && git checkout -q -")
		aside, err := os.ReadFile(filepath.Join(req.Dir, "..", "aside"))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{
			"not JSON", `["lib-api"]`, `{"lib-api":"` + sha + `"}{}`,
			`{"nope":"` + sha + `"}`, `{"lib-api":"` + sha[:12] + `"}`, `{"lib-api":"HEAD"}`,
			`{"lib-api":"` + strings.TrimSpace(string(aside)) + `"}`, `{"lib-api":"` + start + `"}`,
			strings.Repeat(" ", 64<<10) + `{"lib-api":"` + sha + `"}`,
		} {
			writeRequest(t, req, text)
			g.tick()
			g.tick()
		}
		link := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), runner.PublishRequestFile)
		elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
		if err := os.WriteFile(elsewhere, []byte(`{"lib-api":"`+sha+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatal(err)
		}
		g.tick()
		g.tick()
		if exists(built) || remoteHasBranch(t, g.harness) {
			t.Error("a bad request was acted on")
		}
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
	// Ten requests, two of them the same decode error text.
	if n := strings.Count(g.logs.String(), "msg=\"ignoring "); n < 9 || n > 10 {
		t.Errorf("%d log lines for ten bad requests:\n%s", n, g.logs)
	}
}

// TestEarlyPublishRefusedCommitNotPublished: a commit the checkpoint's guards
// refuse is never built.
func TestEarlyPublishRefusedCommitNotPublished(t *testing.T) {
	const mounted = "mounted-early-secret-value"
	for name, commit := range map[string]string{
		"a secret":       "echo " + mounted + " > leak.txt",
		"read-only path": "echo changed > guarded.txt",
	} {
		t.Run(name, func(t *testing.T) {
			built := filepath.Join(t.TempDir(), "built")
			cfg := withEarly(t, prCfg(t, 2, ""), "touch "+built) + "readonly_paths: [guarded.txt]\n"
			g := newCkptRig(t, cfg)
			g.publishes(t)
			g.deps.Env = append(g.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
			if _, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				shell(t, req, commit+" && git add -A && git commit -qm bad")
				ask(t, req, map[string]string{"lib-api": headOf(t, req)})
				g.settle()
				g.settle()
				if p, found := g.stored(t); found || exists(built) || remoteHasBranch(t, g.harness) {
					t.Errorf("a refused commit was published: %+v", p)
				}
				return agent.Result{}, nil
			}, probe(func(t *testing.T) {
				if exists(built) {
					t.Error("the stage's boundary built the refused commit")
				}
			}, review("ship", 0))); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestEarlyPublishSecretRedactedInTranscript: the value is known before the
// first stage starts, so that stage's own transcript never holds it.
func TestEarlyPublishSecretRedactedInTranscript(t *testing.T) {
	g := newEarlyRig(t, "true")
	if _, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if v := envValue(req.Env, "REGISTRY_DEPLOY"); v != "" {
			t.Errorf("the agent's environment holds the secret")
		}
		fmt.Fprintf(req.Transcript, "{\"leaked\":%q}\n", publishSecretValue)
		return implement("feature")(t, ctx, req)
	}, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	data, err := g.bucket.ReadAll(context.Background(), g.store.Prefix()+"transcripts/implement-1.jsonl")
	if err != nil || !strings.Contains(string(data), "[REDACTED]") || strings.Contains(string(data), publishSecretValue) {
		t.Fatalf("transcript = %q, err = %v", data, err)
	}
}

// TestEarlyPublishFollowUpAtEnd: a follow-up takes no request; its end does.
func TestEarlyPublishFollowUpAtEnd(t *testing.T) {
	runner.DriveCheckpoints(t) // the first run's polls are never sent
	h := followUpHarness(t, withEarly(t, followUpYAML(t, ""), "true"), nil, implement("feature"), review("ship", 0))
	h.deps.Env = append(h.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
	h.followUpRecipe(t, followID, runID, "", nil, func(s *task.Spec) { s.Publish = []string{"lib-api"} })
	rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		ask(t, req, map[string]string{"lib-api": commitWIP(t, req, "more")})
		return implement("again")(t, ctx, req)
	}, probe(func(t *testing.T) {
		if p, found := h.stored(t); found {
			t.Errorf("a follow-up published early: %+v", p)
		}
	}, review("ship", 0)))
	mustReady(t, rec, err)
	if p, _ := h.stored(t); p.Status != runstore.PublicationPublished || p.Commit != rec.PushedHead {
		t.Errorf("publication = %+v", p)
	}
}

func TestEarlyPublishNewRequestReplaces(t *testing.T) {
	g := newEarlyRig(t, "true")
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		for _, name := range []string{"one", "two"} {
			sha := commitWIP(t, req, name)
			ask(t, req, map[string]string{"lib-api": sha})
			if p := g.pollUntilPublished(t, sha); p.Status != runstore.PublicationPublished || p.Version != "1.0.0-"+sha {
				t.Errorf("publication = %+v", p)
			}
		}
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
	if len(rec.Publications) != 2 {
		t.Errorf("publications = %+v", rec.Publications)
	}
}

// TestEarlyPublishNamesAtTwoCommits: one entry's names ask for two commits, at
// once or one after the other: only the newest is built, for every name.
func TestEarlyPublishNamesAtTwoCommits(t *testing.T) {
	for _, together := range []bool{true, false} {
		t.Run(fmt.Sprintf("together=%v", together), func(t *testing.T) {
			dir := t.TempDir()
			builds, checkout := filepath.Join(dir, "builds"), filepath.Join(dir, "checkout")
			g := newEarlyRig(t, "git rev-parse HEAD >> "+builds+"; pwd > "+checkout)
			var older, newer string
			rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				older, newer = commitWIP(t, req, "one"), commitWIP(t, req, "two")
				if !together {
					ask(t, req, map[string]string{"lib-client": newer})
					g.pollUntilPublished(t, newer)
				}
				ask(t, req, map[string]string{"lib-api": older, "lib-client": newer})
				g.pollUntilPublished(t, newer)
				b, err := os.ReadFile(checkout)
				if err != nil {
					t.Fatal(err)
				}
				// While it is there no request is taken.
				eventually(t, "the checkout's removal", func() bool { return !exists(filepath.Dir(strings.TrimSpace(string(b)))) })
				for range 3 {
					g.tick()
				}
				return implement("feature")(t, ctx, req)
			}, review("ship", 0))
			mustReady(t, rec, err)
			data, _ := os.ReadFile(builds)
			if got, want := strings.Fields(string(data)), []string{newer, rec.PushedHead}; !slices.Equal(got, want) {
				t.Errorf("built %q, want %q (older %s)", got, want, older)
			}
		})
	}
}

// TestEarlyPublishFailedCommitAskedAgain: one line when the agent writes the
// same request again, none while the old one only lies there.
func TestEarlyPublishFailedCommitAskedAgain(t *testing.T) {
	for _, again := range []bool{true, false} {
		t.Run(fmt.Sprintf("again=%v", again), func(t *testing.T) {
			g := newEarlyRig(t, "exit 3")
			rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				asked := map[string]string{"lib-api": commitWIP(t, req, "wip")}
				ask(t, req, asked)
				g.pollUntilPublished(t, asked["lib-api"])
				g.tick()
				if again {
					ask(t, req, asked)
				}
				g.tick()
				g.tick()
				return implement("feature")(t, ctx, req)
			}, review("ship", 0))
			mustReady(t, rec, err)
			want := 0
			if again {
				want = 1
			}
			if n := strings.Count(g.logs.String(), "its early publish failed"); n != want {
				t.Errorf("%d log lines, want %d:\n%s", n, want, g.logs)
			}
		})
	}
}

// TestEarlyPublishBadNamesLogBounded: an agent that keeps changing a bad name
// does not fill the log, nor hide a declared name's bad commit or a bad file.
func TestEarlyPublishBadNamesLogBounded(t *testing.T) {
	g := newEarlyRig(t, "true")
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha := commitWIP(t, req, "wip")
		for i := range 3 {
			asked := map[string]string{}
			for j := range 50 {
				asked[fmt.Sprintf("nope-%d-%d", i, j)] = sha
			}
			ask(t, req, asked)
			g.tick()
		}
		for i := range runner.PublishRequestWarnings + 5 {
			ask(t, req, map[string]string{"lib-api": fmt.Sprintf("bad-%d", i)})
			g.tick()
		}
		writeRequest(t, req, "not JSON")
		g.tick()
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
	for msg, want := range map[string]int{
		"no such name on request":        runner.PublishRequestWarnings,
		"not a full commit ID":           runner.PublishRequestWarnings,
		"ignoring publish.json":          1,
		"ignoring more publish requests": 2,
	} {
		if n := strings.Count(g.logs.String(), msg); n != want {
			t.Errorf("%d log lines say %q, want %d", n, msg, want)
		}
	}
}

// TestEarlyPublishFinalCommitDiffers: at the publish step a build of the final
// commit is waited for and stands, and a build of another is stopped.
func TestEarlyPublishFinalCommitDiffers(t *testing.T) {
	for _, final := range []bool{true, false} {
		t.Run(fmt.Sprintf("final=%v", final), func(t *testing.T) {
			dir := t.TempDir()
			builds := filepath.Join(dir, "builds")
			_, started, open := gated(dir)
			// Only the first build waits.
			g := newEarlyRig(t, "echo x >> "+builds+"; [ -e "+started+" ] || { touch "+started+"; while [ ! -e "+open+" ]; do sleep 0.05; done; }")
			var sha string
			rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				sha = commitWIP(t, req, "wip")
				if !final {
					defer commitWIP(t, req, "last")
				}
				ask(t, req, map[string]string{"lib-api": sha})
				g.tick()
				eventually(t, "the build's start", func() bool { return exists(started) })
				if final {
					verifyTest(t, ctx, req)
					return agent.Result{CostUSD: 1}, nil
				}
				return implement("feature")(t, ctx, req)
			}, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				if final {
					// Released once finalize is under way.
					time.AfterFunc(500*time.Millisecond, func() { _ = os.WriteFile(open, nil, 0o644) })
				}
				return review("ship", 0)(t, ctx, req)
			})
			mustReady(t, rec, err)
			want := 2
			if final {
				want = 1
			}
			data, _ := os.ReadFile(builds)
			if n := strings.Count(string(data), "x"); n != want {
				t.Errorf("%d builds, want %d", n, want)
			}
			p, _ := g.stored(t)
			if p.Status != runstore.PublicationPublished || p.Commit != rec.PushedHead || p.Reason != "" || (p.Commit == sha) != final {
				t.Errorf("publication = %+v, early commit %s", p, sha)
			}
		})
	}
}

// TestEarlyPublishDraftKeepsEntry: a run that ends a draft keeps what it
// published and builds nothing more.
func TestEarlyPublishDraftKeepsEntry(t *testing.T) {
	builds := filepath.Join(t.TempDir(), "builds")
	g := newEarlyRig(t, "echo x >> "+builds)
	spec, err := g.store.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.Draft = true
	g.setSpec(t, spec)
	var early runstore.Publication
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		sha := commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": sha})
		early = g.pollUntilPublished(t, sha)
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeDraft {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	p, _ := g.stored(t)
	if data, _ := os.ReadFile(builds); string(data) != "x\n" || p.Commit != early.Commit || p.Status != runstore.PublicationPublished || p.Reason != "" {
		t.Errorf("publication = %+v, want %+v; builds %q", p, early, data)
	}
}

// TestEarlyPublishStubbornBuildLeavesTimeToSave: on a plain SIGTERM a build
// that ignores it is killed soon enough for the last record to be saved within
// the 10 seconds Cloud Run gives.
func TestEarlyPublishStubbornBuildLeavesTimeToSave(t *testing.T) {
	const container = 10 * time.Second
	if real := runner.SetPublishGrace(t, 100*time.Millisecond); real > container/3 {
		t.Errorf("a stopped publish command has %s of the container's %s", real, container)
	}
	started := filepath.Join(t.TempDir(), "started")
	checkout := filepath.Join(t.TempDir(), "checkout")
	g := newEarlyRig(t, `trap "" TERM; pwd > `+checkout+`; touch `+started+`; while :; do sleep 0.05; done`)
	var dir string
	var lastSaveHadCheckout bool
	runner.SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
		if len(rec.Publications) > 0 {
			b, _ := os.ReadFile(checkout)
			dir = strings.TrimSpace(string(b))
			lastSaveHadCheckout = exists(dir)
		}
		return s.WriteRecord(ctx, rec)
	})
	ctx, sigterm := context.WithCancel(context.Background())
	defer sigterm()
	var at time.Time
	g.agent.steps = []step{startsBuild(g, started, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		at = time.Now()
		sigterm()
		return blockUntilDone(t, ctx, req)
	})}
	if _, err := runner.Run(ctx, g.deps); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(at); took >= container {
		t.Errorf("the last record was saved %s after SIGTERM", took)
	}
	g.wantStopped(t)
	if !lastSaveHadCheckout {
		t.Error("the checkout was removed before the last save")
	}
	if exists(dir) || strings.Contains(testutil.Git(t, g.deps.WorkDir, "worktree", "list"), "fugaro-publish-") {
		t.Errorf("the worktree %s was left behind", dir)
	}
	if rec, err := g.store.ReadRecord(context.Background()); err != nil || rec.Status == runstore.StatusRunning {
		t.Errorf("rec = %+v, err = %v", rec, err)
	}
}

func TestEarlyPublishWithAPublicValue(t *testing.T) {
	g := newEarlyRig(t, "true")
	g.mount("REGISTRY_USERNAME", "fugaro")
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		first := commitWIP(t, req, "wip")
		ask(t, req, map[string]string{"lib-api": first})
		if p := g.pollUntilPublished(t, first); p.Status != runstore.PublicationPublished {
			t.Errorf("publication = %+v", p)
		}
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	mustReady(t, rec, err)
}

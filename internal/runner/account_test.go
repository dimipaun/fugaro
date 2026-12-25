package runner_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/fileblob"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// stored is what the run's prefix holds under name, or "" for no such object.
func stored(t *testing.T, s *runstore.Store, name string) string {
	t.Helper()
	data, err := s.ReadFile(context.Background(), name)
	if err != nil && !errors.Is(err, runstore.ErrNotFound) {
		t.Fatal(err)
	}
	return string(data)
}

// writesState is s, after writing text to name in the state directory.
func writesState(s step, name, text string) step {
	return then(s, func(t *testing.T, req agent.Request) {
		if err := os.WriteFile(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	})
}

// TestPRFileIsStored: however a first run ends, its prefix holds the pr.md its
// agent wrote.
func TestPRFileIsStored(t *testing.T) {
	const want = "Adds feature.txt."
	work := []step{implement("feature"), review("ship", 0)}
	cases := []struct {
		name    string
		prep    func(t *testing.T, h *harness)
		steps   []step
		wantErr string
	}{
		{name: "finalize", steps: work},
		{name: "a refused push", steps: work, wantErr: "GitHub refused the push", prep: func(t *testing.T, h *harness) {
			refuseAll(t, h.remote, "GH006: Protected branch update failed (protected branch hook declined)")
		}},
		{name: "a plain push failure", steps: work, wantErr: "pushing fugaro/", prep: func(t *testing.T, h *harness) {
			refuseAll(t, h.remote, "no thanks")
		}},
		{name: "a pull request that could not be opened", steps: work, wantErr: "finalize", prep: func(t *testing.T, h *harness) {
			h.provider.FailEnsure, h.deps.RetryDelay = 100, time.Millisecond
		}},
		{name: "a panic in finalize", steps: work, wantErr: "panic", prep: func(t *testing.T, h *harness) {
			h.deps.OpenProvider = gitprov.Static(panicky{h.provider})
		}},
		{name: "a stage error", steps: []step{implement("feature"), func(*testing.T, context.Context, agent.Request) (agent.Result, error) {
			return agent.Result{}, errors.New("the stage broke")
		}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, "", nil)
			if c.prep != nil {
				c.prep(t, h)
			}
			_, err := h.run(t, c.steps...)
			if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("err = %v, want %q", err, c.wantErr)
			}
			if got := stored(t, h.store, "pr.md"); !strings.Contains(got, want) {
				t.Fatalf("stored pr.md = %q, want the agent's account", got)
			}
		})
	}

	t.Run("a stopped execution", func(t *testing.T) {
		h := newHarness(t, "", nil)
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		h.agent.steps = []step{func(t *testing.T, sctx context.Context, req agent.Request) (agent.Result, error) {
			if _, err := implement("feature")(t, sctx, req); err != nil {
				return agent.Result{}, err
			}
			stop()
			return blockUntilDone(t, sctx, req)
		}}
		if _, err := runner.Run(ctx, h.deps); err != nil {
			t.Fatal(err)
		}
		if got := stored(t, h.store, "pr.md"); !strings.Contains(got, want) {
			t.Fatalf("stored pr.md = %q, want the agent's account", got)
		}
	})

	t.Run("a pause", func(t *testing.T) {
		b := pauseRun(t, &pauseService{})
		handle := watchRun(t)
		runner.SetCredsWait(t, noWait(t))
		reset := time.Now().Add(3 * time.Minute)
		var st []int
		rec, err := b.run(t, suspendingStage(handle, reset, reset.Add(30*time.Minute), calling(&st, implement("feature"), call{sonnet, 4000})))
		if err != nil || rec.Status != runstore.StatusPaused || len(st) != 1 || st[0] != http.StatusOK {
			t.Fatalf("rec = %+v, err = %v, calls %v; want a suspended run", rec, err, st)
		}
		if got := stored(t, b.store, "pr.md"); !strings.Contains(got, want) {
			t.Fatalf("stored pr.md = %q, want the agent's account", got)
		}
	})
}

func TestPRFileSymlinkIsNeitherStoredNorPublished(t *testing.T) {
	const outside = "credentials of the runner"
	target := filepath.Join(t.TempDir(), "creds")
	if err := os.WriteFile(target, []byte("# "+outside+"\n\n"+outside), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, "", nil)
	h.noHandBack = true
	_, err := h.run(t, then(implement("feature"), func(t *testing.T, req agent.Request) {
		p := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "pr.md")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if keys := objectsContaining(t, h, outside); len(keys) != 0 {
		t.Errorf("the link's target is stored in %v", keys)
	}
	if got := stored(t, h.store, "pr.md"); got != "" {
		t.Errorf("stored pr.md = %q", got)
	}
	if pr := onlyPR(t, h.provider); strings.Contains(pr.Title+pr.Body+strings.Join(pr.Comments, "\n"), outside) {
		t.Errorf("the link's target is published: title %q, body %q", pr.Title, pr.Body)
	}
}

// The text is redacted before it is cut, so no cut can leave a piece of a
// secret the redactor no longer recognises.
func TestPRFileIsStoredRedacted(t *testing.T) {
	const mounted, limit = "mounted-secret-value-1234", 60000
	h := newHarness(t, "", nil)
	h.noHandBack = true
	h.deps.Env = append(h.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
	text := "# Add it\n\n" + strings.Repeat(mounted, 2*limit/len(mounted)) + strings.Repeat("x", 2*limit)
	if _, err := h.run(t, writesState(implement("feature"), "pr.md", text), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	got := stored(t, h.store, "pr.md")
	if !strings.HasPrefix(got, "# Add it") || len(got) > limit {
		t.Fatalf("stored pr.md is %d bytes, starting %.40q; want the account in at most %d", len(got), got, limit)
	}
	if strings.Contains(got, mounted[:6]) {
		t.Fatal("the stored pr.md holds a piece of the secret")
	}
}

// pausedAs leaves the run h last ran suspended in implement, on the branch as
// it now is, so another run can resume it.
func pausedAs(t *testing.T, h *fuHarness, id string) {
	t.Helper()
	session, head := agent.NewSessionID(), testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID)
	s := runstore.Open(h.bucket, repoSlug, id)
	m := runstore.SessionMeta{Version: 1, ID: session, HeadSHA: head, Pushed: true,
		WorkDir: h.deps.WorkDir, Bytes: int64(len(pauseSession))}
	if err := s.PutSession(context.Background(), m, []byte(pauseSession)); err != nil {
		t.Fatal(err)
	}
	if err := s.WritePause(context.Background(), runstore.PauseRecord{Version: runstore.PauseVersion,
		Stage: "implement", Session: session, Checkpoint: head}); err != nil {
		t.Fatal(err)
	}
}

// TestAResumeCarriesTheEarlierAccount (D5073): run A pauses, B resumes it and C
// resumes B. C wrote nothing, so what its prefix holds is the account it read.
func TestAResumeCarriesTheEarlierAccount(t *testing.T) {
	const first, second, third = "A's account.", "B's account.", "20260927-120000-a002"
	cases := []struct {
		name string
		b    step
		prep func(h *fuHarness)
		// want is the file C carries, and wantText what it says.
		want, wantText, wantNot string
	}{
		{name: "B wrote nothing", b: commitOnly("resumed"), want: "pr.md", wantText: first, wantNot: "followup.md"},
		{name: "B wrote its own", b: writesState(commitOnly("resumed"), "followup.md", second),
			want: "followup.md", wantText: second, wantNot: "pr.md"},
		{name: "B's finalize failed", b: writesState(commitOnly("resumed"), "followup.md", second),
			prep: func(h *fuHarness) { h.deps.OpenProvider = gitprov.Static(panicky{h.provider}) },
			want: "followup.md", wantText: second, wantNot: "pr.md"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := followUpHarness(t, "", func(h *harness) { h.noHandBack = true },
				writesState(commitOnly("feature"), "pr.md", "# Add it\n\n"+first), review("ship", 0))
			open := h.deps.OpenProvider
			pausedAs(t, h, runID)
			h.followUpSpec(t, resumeTask(h, "Carry the change on"))
			if c.prep != nil {
				c.prep(h)
			}
			if _, err := h.run(t, c.b, review("ship", 0)); (err != nil) != (c.prep != nil) {
				t.Fatalf("B: err = %v", err)
			}
			h.deps.OpenProvider = open
			pausedAs(t, h, resumeID)
			spec := resumeTask(h, "Carry the change on")
			spec.RunID, spec.PreviousRun, spec.Resumes = third, resumeID, resumeID
			h.followUpSpec(t, spec)
			if _, err := h.run(t, commitOnly("again"), review("ship", 0)); err != nil {
				t.Fatalf("C: %v", err)
			}
			if got := stored(t, h.store, c.want); !strings.Contains(got, c.wantText) {
				t.Errorf("C's %s = %q, want %q", c.want, got, c.wantText)
			}
			if got := stored(t, h.store, c.wantNot); got != "" {
				t.Errorf("C also holds %s = %q", c.wantNot, got)
			}
		})
	}
}

// A plain follow-up's account is its followup.md: it neither stores a pr.md of
// its own nor carries the previous run's.
func TestAPlainFollowUpStoresNoPRFile(t *testing.T) {
	h := followUpHarness(t, "", nil)
	h.followUp(t, followID, runID, "Tidy up.")
	if _, err := h.run(t, implement("tidy"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, h.store, "pr.md"); got != "" {
		t.Fatalf("stored pr.md = %q", got)
	}
	if stored(t, h.store, "followup.md") == "" {
		t.Fatal("followup.md is not stored")
	}

	h = followUpHarness(t, "", func(h *harness) { h.noHandBack = true }, writesState(commitOnly("feature"), "pr.md", "# Add it\n\nThe first run's."), review("ship", 0))
	h.followUp(t, followID, runID, "Tidy up.")
	if _, err := h.run(t, commitOnly("tidy"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pr.md", "followup.md"} {
		if got := stored(t, h.store, name); got != "" {
			t.Errorf("a follow-up that wrote no account stored %s = %q", name, got)
		}
	}
}

// A pr.md an earlier run left in a reused state directory is not this run's,
// and a run that fails before it clears the directory must not store it.
func TestAStalePRFileIsNotStored(t *testing.T) {
	h := newHarness(t, "", nil)
	if err := os.MkdirAll(h.deps.StateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.deps.StateDir, "pr.md"), []byte("# STALE\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.deps.Remote = filepath.Join(t.TempDir(), "gone.git")
	rec, err := h.run(t, implement("feature"))
	if err == nil || rec == nil || rec.Status != runstore.StatusInfraError {
		t.Fatalf("rec = %+v, err = %v; want a failed bootstrap", rec, err)
	}
	if got := stored(t, h.store, "pr.md"); got != "" {
		t.Fatalf("stored pr.md = %q", got)
	}
}

// A bucket that refuses the account changes nothing about how the run ends.
func TestAFailedPRFileStoreIsAWarning(t *testing.T) {
	h := newHarness(t, "", nil)
	spec, err := h.store.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// A directory where the object goes: the one write that cannot land.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(h.store.Prefix()), "pr.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	bucket, err := fileblob.OpenBucket(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bucket.Close() })
	h.bucket, h.store = bucket, runstore.Open(bucket, repoSlug, runID)
	h.deps.Store = h.store
	if err := h.store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	logs := &lockedBuf{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if !strings.Contains(logs.String(), "storing pr.md failed") {
		t.Fatalf("no warning in the log:\n%s", logs)
	}
}

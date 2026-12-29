package runner

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/backlog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const roBranch = "fugaro/20260101-000000-abcd"

// roRig is a coding run on a checkout of a bare origin whose main holds
// graph/a.json, on the run branch cut from main, with graph/** read-only.
type roRig struct {
	r      *run
	dir    string
	origin string
	start  string
	logs   *bytes.Buffer
}

func newRORig(t *testing.T) *roRig {
	t.Helper()
	testutil.IsolateGit(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, filepath.Dir(origin), "init", "--quiet", "--bare", "-b", "main", origin)
	dir := t.TempDir()
	testutil.Git(t, dir, "clone", "--quiet", origin, ".")
	g := &roRig{dir: dir, origin: origin, logs: &bytes.Buffer{}}
	g.start = g.commit(t, map[string]string{"a.txt": "a\n", "graph/a.json": "base\n"})
	testutil.Git(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	testutil.Git(t, dir, "checkout", "--quiet", "-b", roBranch)
	repo, err := gitops.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { _ = b.Close() })
	g.r = svcRun(t, func(r *run) {
		r.repo = repo
		r.d.Store = runstore.Open(b, "acme-app", "20260101-000000-abcd") // a push reads the cancel marker
		r.cfg = &config.Config{Git: config.Git{BaseBranch: "main"}}
		r.spec = &task.Spec{Version: 1, Ref: "main"}
		r.provider = &fake.Provider{}
		r.rec = &runstore.Record{Version: 1, Branch: roBranch}
		r.startSHA = g.start
		r.readonly, r.readonlyRead = []string{"graph/**"}, true
		r.d.Log = slog.New(slog.NewTextHandler(g.logs, nil))
	})
	return g
}

func (g *roRig) commit(t *testing.T, files map[string]string) string {
	t.Helper()
	testutil.WriteFiles(t, g.dir, files)
	testutil.Git(t, g.dir, "add", "-A")
	testutil.Git(t, g.dir, "commit", "--quiet", "-m", "change")
	return testutil.Git(t, g.dir, "rev-parse", "HEAD")
}

func (g *roRig) changed(t *testing.T, to string) []string {
	t.Helper()
	got, err := g.r.readonlyChanged(t.Context(), g.r.readonlyStartSHA(), to)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A review or evaluate run pushes no branch of its own, so the guard reads
// nothing for it; a coding run on the same checkout is guarded.
func TestReadonlyChangedSkipsReviewAndEvaluate(t *testing.T) {
	g := newRORig(t)
	g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	for _, c := range []struct {
		name string
		edit func(*run)
		want []string
	}{
		{"coding", func(*run) {}, []string{"graph/a.json"}},
		{"review", func(r *run) { r.review = true }, nil},
		{"evaluate", func(r *run) { r.evaluate = true }, nil},
	} {
		g.r.review, g.r.evaluate = false, false
		c.edit(g.r)
		if got := g.changed(t, "HEAD"); !slices.Equal(got, c.want) {
			t.Errorf("%s: readonlyChanged = %q, want %q", c.name, got, c.want)
		}
	}
}

// The range ends at the commit given, which a checkpoint sets to the tip it
// pushes: HEAD elsewhere does not hide that tip's change.
func TestReadonlyChangedJudgesTo(t *testing.T) {
	g := newRORig(t)
	tip := g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	testutil.Git(t, g.dir, "checkout", "--quiet", "--detach", g.start)
	if got := g.changed(t, tip); !slices.Equal(got, []string{"graph/a.json"}) {
		t.Fatalf("readonlyChanged to the tip = %q", got)
	}
}

// The base tips are read from the remote: the agent pointing its checkout's
// origin/main at a commit carrying its own change excuses nothing.
func TestReadonlyLocalTrackingRefNotTrusted(t *testing.T) {
	g := newRORig(t)
	forged := g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	testutil.Git(t, g.dir, "update-ref", "refs/remotes/origin/main", forged)
	if got := g.changed(t, "HEAD"); !slices.Equal(got, []string{"graph/a.json"}) {
		t.Fatalf("readonlyChanged = %q, want the agent's change", got)
	}
}

// A change the base made after the fork point, merged in, is the base's.
func TestReadonlyMergedBaseChangeExcused(t *testing.T) {
	g := newRORig(t)
	other := t.TempDir()
	testutil.Git(t, other, "clone", "--quiet", g.origin, ".")
	testutil.WriteFiles(t, other, map[string]string{"graph/a.json": "refreshed\n"})
	testutil.Git(t, other, "commit", "--quiet", "-am", "refresh")
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	testutil.Git(t, g.dir, "fetch", "--quiet", "origin", "main")
	testutil.Git(t, g.dir, "merge", "--quiet", "--no-edit", "origin/main")
	if got := g.changed(t, "HEAD"); len(got) != 0 {
		t.Fatalf("readonlyChanged = %q, want the base's refresh excused", got)
	}
}

// A follow-up starts at its pull request's head. Setting a path the pull
// request refreshed back to the base's content is the run's own revert,
// though it matches the base tip: the base never changed it.
func TestReadonlyFollowUpRevertRestored(t *testing.T) {
	g := newRORig(t)
	g.r.startSHA = g.commit(t, map[string]string{"graph/a.json": "refreshed\n"})
	testutil.Git(t, g.dir, "checkout", "--quiet", g.start, "--", "graph/a.json")
	testutil.Git(t, g.dir, "commit", "--quiet", "-m", "revert the refresh")
	if got := g.changed(t, "HEAD"); !slices.Equal(got, []string{"graph/a.json"}) {
		t.Fatalf("readonlyChanged = %q, want the revert caught", got)
	}
}

// A start commit whose fugaro.yaml cannot be read fails the push it guards
// (finalize's included) rather than push unguarded, and is read again at
// the next push rather than kept.
func TestReadonlyGlobsReadFailureFailsClosed(t *testing.T) {
	g := newRORig(t)
	g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	g.r.readonly, g.r.readonlyRead = nil, false
	g.r.startSHA = strings.Repeat("1", 40)
	if _, err := g.r.restoreReadonly(t.Context()); err == nil {
		t.Fatal("a push went on with the start commit's fugaro.yaml unread")
	}
	if g.r.readonlyRead {
		t.Fatal("a failed read was kept for the rest of the run")
	}
}

// A start commit with no fugaro.yaml names no read-only path.
func TestReadonlyGlobsNoConfig(t *testing.T) {
	g := newRORig(t)
	g.r.readonly, g.r.readonlyRead = nil, false
	if globs, err := g.r.readonlyGlobs(t.Context(), g.start); err != nil || globs != nil {
		t.Fatalf("readonlyGlobs = %q, %v", globs, err)
	}
}

// A base tip with no merge base with the start (an unrelated history the
// remote's main was replaced by) excuses nothing, though it holds the
// agent's content.
func TestReadonlyNoMergeBaseExcusesNothing(t *testing.T) {
	g := newRORig(t)
	g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	other := t.TempDir()
	testutil.Git(t, other, "init", "--quiet", "-b", "main")
	testutil.WriteFiles(t, other, map[string]string{"graph/a.json": "agent\n"})
	testutil.Git(t, other, "add", "-A")
	testutil.Git(t, other, "commit", "--quiet", "-m", "unrelated")
	testutil.Git(t, other, "push", "--quiet", "--force", g.origin, "HEAD:refs/heads/main")
	testutil.Git(t, g.dir, "fetch", "--quiet", "origin", "main")
	if got := g.changed(t, "HEAD"); !slices.Equal(got, []string{"graph/a.json"}) {
		t.Fatalf("readonlyChanged = %q, want the change kept in the guard", got)
	}
}

// The checkpoint judges the commit it is handed, not HEAD: with HEAD moved
// off a tip carrying a read-only change, nothing is pushed.
func TestReadonlyCheckpointPushJudgesItsCommit(t *testing.T) {
	g := newRORig(t)
	g.commit(t, map[string]string{"feature.txt": "feature\n"})
	tip := g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	testutil.Git(t, g.dir, "checkout", "--quiet", "--detach", "HEAD~1")
	g.r.ckpt.sched = newCheckpointSchedule(g.start)
	g.r.checkpointPush(t.Context(), "implement", tip, true)
	if out := testutil.Git(t, g.origin, "for-each-ref", "refs/heads/"+roBranch); out != "" {
		t.Fatalf("a checkpoint pushed a tip carrying a read-only change: %s", out)
	}
	if !strings.Contains(g.logs.String(), "checkpoint skipped") {
		t.Fatalf("no skip logged:\n%s", g.logs)
	}
}

// pushBranch (the early draft and the verified tip) restores before it
// pushes: the remote branch carries the run's work and the start content.
func TestReadonlyPushBranchRestores(t *testing.T) {
	g := newRORig(t)
	head := g.commit(t, map[string]string{"graph/a.json": "agent\n", "feature.txt": "feature\n"})
	if err := g.r.pushBranch(t.Context(), head); err != nil {
		t.Fatal(err)
	}
	ref := "refs/heads/" + roBranch
	if got := testutil.Git(t, g.origin, "show", ref+":graph/a.json"); got != "base" {
		t.Fatalf("pushed graph/a.json = %q, want the start content", got)
	}
	if got := testutil.Git(t, g.origin, "show", ref+":feature.txt"); got != "feature" {
		t.Fatalf("pushed feature.txt = %q", got)
	}
	if pushed := testutil.Git(t, g.origin, "rev-parse", ref); g.r.rec.PushedHead != pushed {
		t.Fatalf("PushedHead = %s, the remote has %s", g.r.rec.PushedHead, pushed)
	}
}

// A fork point whose tree cannot be read excuses nothing: the base's merged
// change then stays in the guard rather than passing as the base's own.
func TestReadonlyForkPointReadFailureExcusesNothing(t *testing.T) {
	g := newRORig(t)
	fork := testutil.Git(t, g.dir, "rev-parse", g.start+"^{tree}")
	g.r.startSHA = g.commit(t, map[string]string{"a.txt": "pull request\n"})
	other := t.TempDir()
	testutil.Git(t, other, "clone", "--quiet", g.origin, ".")
	testutil.WriteFiles(t, other, map[string]string{"graph/a.json": "refreshed\n"})
	testutil.Git(t, other, "commit", "--quiet", "-am", "refresh")
	testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	testutil.Git(t, g.dir, "fetch", "--quiet", "origin", "main")
	testutil.Git(t, g.dir, "merge", "--quiet", "--no-edit", "origin/main")
	if got := g.changed(t, "HEAD"); len(got) != 0 {
		t.Fatalf("readonlyChanged = %q, want the base's refresh excused while the fork point reads", got)
	}
	obj := filepath.Join(g.dir, ".git", "objects", fork[:2], fork[2:])
	if err := os.Remove(obj); err != nil {
		t.Fatal(err)
	}
	if got := g.changed(t, "HEAD"); !slices.Equal(got, []string{"graph/a.json"}) {
		t.Fatalf("readonlyChanged = %q, want the change kept when the fork point cannot be read", got)
	}
}

// A start commit whose fugaro.yaml is no regular file, or cannot be decoded,
// refuses the push: the pull request's head is a person's, and the guard must
// never turn itself off over it.
func refusesConfig(t *testing.T, setup func(g *roRig) string) {
	t.Helper()
	g := newRORig(t)
	g.r.readonly, g.r.readonlyRead = nil, false
	g.r.startSHA = setup(g)
	g.commit(t, map[string]string{"graph/a.json": "agent\n"})
	_, err := g.r.restoreReadonly(t.Context())
	if err == nil {
		t.Fatal("a push went on with the start commit's read-only paths unreadable")
	}
	if !g.r.readonlyRead {
		t.Fatal("the refusal was not kept, so its line prints again")
	}
	if _, err2 := g.r.restoreReadonly(t.Context()); err2 == nil || err2.Error() != err.Error() {
		t.Fatalf("second push: %v", err2)
	}
}

func TestReadonlyGitlinkConfigRefusesThePush(t *testing.T) {
	refusesConfig(t, func(g *roRig) string {
		testutil.Git(t, g.dir, "update-index", "--add", "--cacheinfo", "160000,"+g.start+",fugaro.yaml")
		testutil.Git(t, g.dir, "commit", "--quiet", "-m", "gitlink config")
		return testutil.Git(t, g.dir, "rev-parse", "HEAD")
	})
}

func TestReadonlySymlinkConfigRefusesThePush(t *testing.T) {
	refusesConfig(t, func(g *roRig) string {
		if err := os.Symlink("{}", filepath.Join(g.dir, "fugaro.yaml")); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, g.dir, "add", "fugaro.yaml")
		testutil.Git(t, g.dir, "commit", "--quiet", "-m", "symlink config")
		return testutil.Git(t, g.dir, "rev-parse", "HEAD")
	})
}

func TestReadonlyUndecodableConfigRefusesThePush(t *testing.T) {
	refusesConfig(t, func(g *roRig) string {
		return g.commit(t, map[string]string{"fugaro.yaml": "readonly_paths: [unclosed\n"})
	})
}

// A coding run with no start commit fails its push rather than skip the guard.
func TestReadonlyNoStartCommitFailsClosed(t *testing.T) {
	g := newRORig(t)
	g.r.startSHA = ""
	if _, err := g.r.restoreReadonly(t.Context()); err == nil {
		t.Fatal("the guard went off with no start commit")
	}
}

// The base moved to a fugaro.yaml nobody can read after the run started: the
// rebase push has no read-only paths to judge by and refuses.
func TestRebasePushRefusesAnUndecodableBaseConfig(t *testing.T) {
	g := newRORig(t)
	g.r.follow = &followState{startSHA: g.start}
	g.r.spec.WriteReadonly = false
	testutil.Git(t, g.dir, "checkout", "--quiet", "-b", "moved", g.start)
	bad := g.commit(t, map[string]string{"fugaro.yaml": "readonly_paths: [unclosed\n"})
	testutil.Git(t, g.dir, "checkout", "--quiet", roBranch)
	if _, err := g.r.guardRebase(t.Context(), bad, g.start); err == nil || !strings.Contains(err.Error(), "cannot be decoded") {
		t.Fatalf("err = %v, want a refusal naming the base's config", err)
	}
}

// The start commit cannot be read: a coding run stops before the agent, but
// a run the guard does not cover goes on.
func TestUnreadableStartStopsAtBootstrap(t *testing.T) {
	g := newRORig(t)
	g.r.commitOf = func(context.Context, *gitops.Repo, string) (string, error) {
		return "", errors.New("boom")
	}
	err := g.r.readStart(t.Context(), g.r.repo, roBranch)
	if err == nil || !strings.Contains(err.Error(), "start commit could not be read") || !g.r.guardCoversStart() {
		t.Fatalf("readStart = %v, covered %v", err, g.r.guardCoversStart())
	}
	g.r.spec.WriteReadonly = true
	if g.r.guardCoversStart() {
		t.Fatal("--write-readonly run stopped")
	}
}

// Each line escapes the names it prints, and an escaped secret is one no later
// redaction matches.
func TestAPathsSecretIsRedactedBeforeItIsEscaped(t *testing.T) {
	const secret = "path_secret_value_1234"
	r := &run{rec: &runstore.Record{ReadonlyRestored: []string{"generated/" + secret}}, binariesAdmitted: []string{"public/" + secret}}
	r.addSecret(secret)
	it := []backlog.Item{{ID: "20261120-01", Title: "/" + secret}}
	r.promote = &promotePass{closed: it, kept: it}
	for _, line := range []string{r.readonlyFooter(), r.binariesPart(), r.promotePart()} {
		if strings.Contains(strings.ReplaceAll(line, "\\", ""), secret) || !strings.Contains(line, "/REDACTED") {
			t.Errorf("want the secret redacted: %q", line)
		}
	}
}

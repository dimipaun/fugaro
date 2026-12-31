package runner

//fugaro:labels core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestCutOffPushIsSettledFromTheRemote: a push whose context ended is on the
// record as what the remote says it was, and as unknown only when unreadable.
func TestCutOffPushIsSettledFromTheRemote(t *testing.T) {
	for _, tc := range []struct {
		name            string
		lands, unread   bool
		silent          bool
		pushed, pushing bool
		cut             bool
	}{
		{name: "never landed", cut: true},
		{name: "landed", lands: true, pushed: true},
		{name: "remote unreadable", unread: true, pushing: true},
		{name: "remote never answers", silent: true, pushing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRORig(t)
			sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var cutAt time.Time
			err := g.r.push(ctx, sha, func() error {
				if tc.lands {
					testutil.Git(t, g.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+roBranch)
				}
				if tc.unread {
					testutil.Git(t, g.dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
				}
				if tc.silent {
					testutil.Git(t, g.dir, "remote", "set-url", "origin", silentRemote(t))
				}
				stop()
				cutAt = time.Now()
				return ctx.Err()
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v", err)
			}
			if took := time.Since(cutAt); took > 4500*time.Millisecond {
				t.Errorf("settling took %s of the 10 seconds a stopped container has", took)
			}
			want := func(on bool) string {
				if on {
					return sha
				}
				return ""
			}
			if logged := strings.Contains(g.logs.String(), "a push failed but landed"); logged != tc.pushed {
				t.Errorf("the landed push's error is in the log: %v, want %v\n%s", logged, tc.pushed, g.logs)
			}
			if rec := g.r.rec; rec.PushedHead != want(tc.pushed) || rec.PushingHead != want(tc.pushing) || rec.CutHead != want(tc.cut) ||
				slices.Contains(rec.CutHeads, sha) != (tc.cut || tc.pushing) {
				t.Fatalf("pushed_head = %q, pushing_head = %q, cut_head = %q, cut_heads = %q", rec.PushedHead, rec.PushingHead, rec.CutHead, rec.CutHeads)
			}
		})
	}
}

// silentRemote is the URL of a remote that accepts and never answers.
func silentRemote(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return "http://" + l.Addr().String() + "/x.git"
}

// TestALaterPushClearsTheCutOne: once a push lands, the one cut before it no
// longer can.
func TestALaterPushClearsTheCutOne(t *testing.T) {
	g := newRORig(t)
	g.r.rec.CutHead = "1111111111111111111111111111111111111111"
	g.r.rec.CutHeads = []string{g.r.rec.CutHead}
	sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	if err := g.r.push(t.Context(), sha, func() error { return &gitops.PushRejected{} }); err == nil || g.r.rec.CutHead == "" || g.r.rec.CutHead == sha {
		t.Fatalf("err = %v, cut_head = %q after a refused push", err, g.r.rec.CutHead)
	}
	if err := g.r.push(t.Context(), sha, func() error { return nil }); err != nil || len(g.r.rec.CutPushes()) != 0 {
		t.Fatalf("err = %v, cut pushes %q", err, g.r.rec.CutPushes())
	}
}

// TestAnAheadBranchKeepsTheCutPush: a checkpoint of an older commit, on a
// branch a cut push reached late, leaves that push named.
func TestAnAheadBranchKeepsTheCutPush(t *testing.T) {
	g := newRORig(t)
	older := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	late := g.commit(t, map[string]string{"late.txt": "late\n"})
	g.r.rec.CutHead = late
	g.r.rec.NoteCut(late)
	testutil.Git(t, g.dir, "push", "--quiet", "origin", late+":refs/heads/"+roBranch)
	if err := g.r.pushCheckpoint(t.Context(), older); err != nil || g.r.rec.PushedHead != older || !slices.Contains(g.r.rec.CutHeads, late) || g.r.rec.CutHead != late {
		t.Fatalf("err = %v, pushed_head = %q, cut pushes %q", err, g.r.rec.PushedHead, g.r.rec.CutPushes())
	}
	if err := g.r.pushCheckpoint(t.Context(), late); err != nil || g.r.rec.PushedHead != late || len(g.r.rec.CutPushes()) != 0 {
		t.Fatalf("at the branch's tip: err = %v, pushed_head = %q, cut pushes %q", err, g.r.rec.PushedHead, g.r.rec.CutPushes())
	}
}

// TestWorkflowGuardJudgesThePushedCommit: HEAD moved off a commit hides none of
// its workflow changes, and one HEAD gained is not blamed on it.
func TestWorkflowGuardJudgesThePushedCommit(t *testing.T) {
	g := newRORig(t)
	g.r.providerKind = gitprov.KindGitHub
	clean := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	ci := g.commit(t, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	if err := g.r.workflowGuard(t.Context(), clean); err != nil {
		t.Errorf("refused %s for HEAD's change: %v", clean, err)
	}
	testutil.Git(t, g.dir, "reset", "--quiet", "--hard", clean)
	if err := g.r.pushBranch(t.Context(), ci); g.r.asRefusal(err) == nil {
		t.Errorf("err = %v, want the workflow change refused", err)
	}
}

// TestAStalledGuardLeavesThePushItsTime: the host stalls through the workflow
// guard's fetch of history and then recovers; the push fetches what it lacks
// and lands. A pause meets the stall in its scan, and is refused for it.
func TestAStalledGuardLeavesThePushItsTime(t *testing.T) {
	defer func(d time.Duration) { gitops.HistoryFetchTimeout = d }(gitops.HistoryFetchTimeout)
	gitops.HistoryFetchTimeout = 5 * time.Second
	for name, push := range map[string]func(*run, context.Context, string) error{
		"checkpoint":  (*run).pushCheckpoint,
		"early draft": (*run).pushBranch,
		"final":       finalPush,
		"follow-up":   followUpPush,
		"pause":       pausePush,
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			advance := func(f string) {
				g.commit(t, map[string]string{f: f})
				testutil.Git(t, g.dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
			}
			advance("1.txt")
			shallow := filepath.Join(t.TempDir(), "work")
			testutil.Git(t, g.dir, "clone", "--quiet", "--depth", "1", "file://"+g.origin, shallow)
			advance("2.txt") // origin names no commit the checkout has
			g.dir = shallow
			testutil.Git(t, shallow, "checkout", "--quiet", "-b", roBranch)
			sha := g.commit(t, map[string]string{"own.txt": "own"})

			dir := t.TempDir()
			ssh, pack, stalled := filepath.Join(dir, "ssh"), filepath.Join(dir, "pack"), filepath.Join(dir, "stalled")
			for file, script := range map[string]string{
				pack: "if mkdir '" + stalled + "' 2>/dev/null; then exec sleep 60; fi\nexec \"$@\"\n",
				ssh: "case \"$*\" in *receive-pack*) exec git receive-pack '" + g.origin + "';; esac\n" +
					"GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=uploadpack.packObjectsHook GIT_CONFIG_VALUE_0='" + pack + "' exec git upload-pack '" + g.origin + "'\n",
			} {
				if err := os.WriteFile(file, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			testutil.Git(t, shallow, "remote", "set-url", "origin", "ssh://git.example.com/r.git")
			repo, err := gitops.Open(shallow, []string{"GIT_SSH=" + ssh, "GIT_SSH_VARIANT=simple"})
			if err != nil {
				t.Fatal(err)
			}
			// A start the shallow history does not reach makes the guard fetch.
			g.r.startSHA = testutil.Git(t, shallow, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
			g.r.repo, g.r.readonly, g.r.providerKind = repo, nil, gitprov.KindGitHub

			if name == "follow-up" {
				testutil.Git(t, shallow, "push", "--quiet", g.origin, g.r.startSHA+":refs/heads/"+roBranch)
			}
			err = push(g.r, gitops.ShareHistoryLimit(t.Context()), sha)
			if name == "pause" {
				if err == nil || !strings.Contains(g.logs.String(), "fetching the history") {
					t.Fatalf("err = %v, want the pause refused for the stalled fetch\n%s", err, g.logs)
				}
				return
			}
			if err != nil {
				t.Fatalf("the push did not land: %v", err)
			}
			if !strings.Contains(g.logs.String(), "checking the commits for workflow files failed") {
				t.Fatalf("the guard's fetch did not stall: the test proves nothing\n%s", g.logs)
			}
			if got := testutil.Git(t, g.origin, "rev-parse", "refs/heads/"+roBranch); got != sha {
				t.Fatalf("origin is at %s, want %s", got, sha)
			}
		})
	}
}

func finalPush(r *run, ctx context.Context, sha string) error {
	return r.pushFinal(ctx, sha, func(ctx context.Context) error { return r.repo.Push(ctx, roBranch, sha) })
}

func followUpPush(r *run, ctx context.Context, sha string) error {
	r.follow, r.rec.HeadSHA = &followState{startSHA: r.startSHA}, sha
	_, err := r.pushFollowUp(ctx, nil)
	return err
}

func pausePush(r *run, ctx context.Context, _ string) error {
	if _, why := r.pauseCheckpoint(ctx); why != "" {
		return errors.New(why)
	}
	return nil
}

// TestEveryPushSharesTheHistoryLimit: a slow host is waited for once a push,
// whichever path makes it (a rebase's: TestRebaseCancelDuringALandingPushRecordsIt).
func TestEveryPushSharesTheHistoryLimit(t *testing.T) {
	for name, push := range map[string]func(*run, context.Context, string) error{
		"checkpoint": func(r *run, ctx context.Context, sha string) error {
			r.ckpt.sched = newCheckpointSchedule(r.startSHA)
			r.d.Now = time.Now
			r.checkpointPush(ctx, "implement", sha, true)
			return nil
		},
		"early draft": (*run).pushBranch,
		"final":       finalPush,
		"follow-up":   followUpPush,
		"pause":       pausePush,
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			shared := WatchPushLimits(t)
			g.r.owned = true // else nothing is saved
			if name == "follow-up" {
				testutil.Git(t, g.dir, "push", "--quiet", "origin", g.start+":refs/heads/"+roBranch)
			}
			sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
			if err := push(g.r, t.Context(), sha); err != nil || g.r.rec.PushedHead != sha {
				t.Fatalf("err = %v, pushed_head = %q\n%s", err, g.r.rec.PushedHead, g.logs)
			}
			if !shared() {
				t.Error("the push ran under no shared history limit")
			}
		})
	}
}

// TestAnUnreadBaseIsNotBlamedOnTheRun: a merged base's workflow file is not
// called the run's when origin does not answer for that base, and a change that
// is the run's is pushed in no case.
func TestAnUnreadBaseIsNotBlamedOnTheRun(t *testing.T) {
	for name, tc := range map[string]struct{ own, unread, refused, failed bool }{
		"the base's":         {},
		"the base's, unread": {unread: true, failed: true},
		"the run's":          {own: true, refused: true},
		"the run's, unread":  {own: true, unread: true, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			g.r.providerKind = gitprov.KindGitHub
			sha := g.commit(t, map[string]string{".github/workflows/ci.yml": "on: push\n"})
			if !tc.own {
				testutil.Git(t, g.dir, "push", "--quiet", "origin", sha+":refs/heads/main")
			}
			if tc.unread {
				testutil.Git(t, g.dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
			}
			err := finalPush(g.r, t.Context(), sha)
			if (err != nil) != (tc.refused || tc.failed) || (g.r.asRefusal(err) != nil) != tc.refused {
				t.Fatalf("err = %v", err)
			}
			if tc.failed && !strings.Contains(err.Error(), "a base branch could not be read") {
				t.Fatalf("err = %v, want the unread base named", err)
			}
		})
	}
}

// TestFailedLFSUploadNeverLanded: also once the stage has ended, when the
// branch is at the commit by the agent's own push.
func TestFailedLFSUploadNeverLanded(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("git-lfs is not installed")
	}
	for name, push := range map[string]func(*run, context.Context, string) error{
		"Push":            func(r *run, ctx context.Context, sha string) error { return r.repo.Push(ctx, roBranch, sha) },
		"PushFastForward": func(r *run, ctx context.Context, sha string) error { return r.repo.PushFastForward(ctx, roBranch, sha) },
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			testutil.Git(t, g.dir, "lfs", "install", "--local", "--skip-repo")
			sha := g.commit(t, map[string]string{".gitattributes": "*.bin filter=lfs -text\n", "graph.bin": "graph\n"})
			if err := os.RemoveAll(filepath.Join(g.dir, ".git", "lfs", "objects")); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			err := g.r.push(ctx, sha, func() error {
				err := push(g.r, ctx, sha)
				testutil.Git(t, g.dir, "push", "--quiet", "--no-verify", "origin", "HEAD:refs/heads/"+roBranch)
				stop()
				return err
			})
			if rec := g.r.rec; !errors.Is(err, gitops.ErrLFSUpload) || rec.PushedHead != "" || rec.PushingHead != "" || len(rec.CutPushes()) != 0 {
				t.Fatalf("err = %v, pushed_head = %q, pushing_head = %q, cut pushes %q", err, rec.PushedHead, rec.PushingHead, rec.CutPushes())
			}
		})
	}
}

// TestDroppedPushIsSettledFromTheRemote: a push that failed while its context
// lives, as on a network drop, is settled too, and is no failure if it landed.
// The agent's own push of the commit does not stand in for a failed LFS upload.
func TestDroppedPushIsSettledFromTheRemote(t *testing.T) {
	dropped := errors.New("the remote end hung up unexpectedly")
	for name, tc := range map[string]struct {
		err    error
		atSHA  bool // the branch is at the pushed commit
		other  bool // the branch is at someone else's
		start  bool // the branch is where the run started
		pushed bool // the branch is at the run's earlier push
		landed bool
		cut    bool
		under  bool // it may be under someone else's commit
	}{
		"landed":                        {err: dropped, atSHA: true, landed: true},
		"landed, read as a foreign tip": {err: gitops.ErrForeignTip, atSHA: true, landed: true},
		"never landed":                  {err: dropped, cut: true},
		"someone else's tip":            {err: gitops.ErrForeignTip, other: true},
		"under someone else's tip":      {err: fmt.Errorf("%w (%w)", gitops.ErrForeignTip, gitops.ErrMayHaveLanded), other: true, under: true},
		"back at the start":             {err: gitops.ErrForeignTip, start: true, cut: true},
		"back at its earlier push":      {err: gitops.ErrForeignTip, pushed: true, cut: true},
		"foreign, then gone":            {err: gitops.ErrForeignTip, cut: true},
		"no LFS upload":                 {err: gitops.ErrLFSUpload, atSHA: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			g.r.follow = &followState{startSHA: g.start}
			g.r.rec.PushedHead = g.commit(t, map[string]string{"earlier.txt": "earlier\n"})
			sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
			err := g.r.push(t.Context(), sha, func() error {
				if tc.atSHA {
					testutil.Git(t, g.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+roBranch)
				}
				if tc.start {
					testutil.Git(t, g.dir, "push", "--quiet", "origin", g.start+":refs/heads/"+roBranch)
				}
				if tc.pushed {
					testutil.Git(t, g.dir, "push", "--quiet", "origin", g.r.rec.PushedHead+":refs/heads/"+roBranch)
				}
				if tc.other {
					theirs := testutil.Git(t, g.dir, "commit-tree", g.start+"^{tree}", "-p", g.start, "-m", "theirs")
					testutil.Git(t, g.dir, "push", "--quiet", "origin", theirs+":refs/heads/"+roBranch)
				}
				return tc.err
			})
			rec := g.r.rec
			if tc.landed != (err == nil) || !tc.landed && !errors.Is(err, tc.err) || tc.landed != (rec.PushedHead == sha) ||
				tc.cut != (rec.CutHead == sha) || (tc.cut || tc.under) != slices.Contains(rec.CutHeads, sha) || rec.PushingHead != "" {
				t.Fatalf("err = %v, pushed_head = %q, pushing_head = %q, cut_head = %q, cut_heads = %q", err, rec.PushedHead, rec.PushingHead, rec.CutHead, rec.CutHeads)
			}
			if logged := strings.Contains(g.logs.String(), tc.err.Error()); logged != tc.landed {
				t.Fatalf("the error is in the log: %v, want %v\n%s", logged, tc.landed, g.logs)
			}
		})
	}
}

// TestSettleRetriesAFailedRead: one failed read of the remote does not end the
// settle.
func TestSettleRetriesAFailedRead(t *testing.T) {
	g := newRORig(t)
	sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	restored := make(chan error, 1)
	err := g.r.push(ctx, sha, func() error {
		testutil.Git(t, g.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+roBranch)
		testutil.Git(t, g.dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
		time.AfterFunc(2*settlePoll, func() {
			restored <- exec.Command("git", "-C", g.dir, "remote", "set-url", "origin", g.origin).Run()
		})
		stop()
		return ctx.Err()
	})
	if rerr := <-restored; rerr != nil {
		t.Fatal(rerr)
	}
	if rec := g.r.rec; !errors.Is(err, context.Canceled) || rec.PushedHead != sha || rec.PushingHead != "" {
		t.Fatalf("err = %v, pushed_head = %q, pushing_head = %q", err, rec.PushedHead, rec.PushingHead)
	}
}

// TestCutOffPushThatLandsLateIsRecorded: the host applies the push after the
// first read of the branch.
func TestCutOffPushThatLandsLateIsRecorded(t *testing.T) {
	g := newRORig(t)
	sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	landed := make(chan error, 1)
	err := g.r.push(ctx, sha, func() error {
		time.AfterFunc(2*settlePoll, func() {
			landed <- exec.Command("git", "-C", g.dir, "push", "--quiet", g.origin, "HEAD:refs/heads/"+roBranch).Run()
		})
		stop()
		return ctx.Err()
	})
	if perr := <-landed; perr != nil {
		t.Fatal(perr)
	}
	if rec := g.r.rec; !errors.Is(err, context.Canceled) || rec.PushedHead != sha || rec.PushingHead != "" {
		t.Fatalf("err = %v, pushed_head = %q, pushing_head = %q", err, rec.PushedHead, rec.PushingHead)
	}
}

// TestCancelNowStopsEveryMidRunPush: a checkpoint and the early draft push
// nothing after cancel --now, a later plain cancel included.
func TestCancelNowStopsEveryMidRunPush(t *testing.T) {
	for name, push := range map[string]func(*run, context.Context, string) error{
		"checkpoint":  (*run).pushCheckpoint,
		"early draft": (*run).pushBranch,
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
			if err := errors.Join(g.r.d.Store.RequestCancelNow(t.Context()), g.r.d.Store.RequestCancel(t.Context())); err != nil {
				t.Fatal(err)
			}
			if err := push(g.r, t.Context(), sha); !errors.Is(err, errCancelNow) {
				t.Fatalf("err = %v, want errCancelNow", err)
			}
			if out := testutil.Git(t, g.origin, "for-each-ref", "refs/heads/"+roBranch); out != "" {
				t.Fatalf("pushed after cancel --now: %s", out)
			}
		})
	}
}

// TestCancelNowReasonNamesAnUnsettledPush: the reason does not deny a push
// the record still holds as unknown.
func TestCancelNowReasonNamesAnUnsettledPush(t *testing.T) {
	g := newRORig(t)
	sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	g.r.rec.PushingHead, g.r.rec.HeadSHA = sha, sha
	g.r.endCancelNow(t.Context(), nil)
	if rec := g.r.rec; rec.Status != runstore.StatusCancelled || !strings.Contains(rec.Reason, shortSHA(sha)+" may have landed") {
		t.Fatalf("status %s, reason %q", rec.Status, rec.Reason)
	}
}

// TestCancelReasonLogsAnUnreadableMarker: a cancel --now recorded as a plain
// one, because its marker could not be read, says so in the log.
func TestCancelReasonLogsAnUnreadableMarker(t *testing.T) {
	g := newRORig(t)
	b := memblob.OpenBucket(nil)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	g.r.d.Store = runstore.Open(b, "acme-app", "20260101-000000-abcd")
	g.r.cancelled = true
	if by := g.r.cancelledBy(t.Context()); by != cancelPrefix || !strings.Contains(g.logs.String(), "reading the cancel marker failed") {
		t.Fatalf("by = %q, logs:\n%s", by, g.logs)
	}
}

// TestRebaseEndingSaysWhatItsPushDid: a halt included.
func TestRebaseEndingSaysWhatItsPushDid(t *testing.T) {
	const sha = "1111111111111111111111111111111111111111"
	for name, tc := range map[string]struct {
		pushed, pushing string
		halt            *runstore.Halt
		status          runstore.Status
		want            string
	}{
		"unknown":         {pushing: sha, status: runstore.StatusInfraError, want: "; 1111111 may have landed"},
		"halted, landed":  {pushed: sha, halt: &runstore.Halt{Reason: runstore.HaltTokenCap}, status: runstore.StatusHalted, want: "; 1111111 was pushed"},
		"halted, unknown": {pushing: sha, halt: &runstore.Halt{Reason: runstore.HaltTokenCap}, status: runstore.StatusHalted, want: "; 1111111 may have landed"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			g.r.rec.PushedHead, g.r.rec.PushingHead, g.r.halt = tc.pushed, tc.pushing, tc.halt
			g.r.endRebase(t.Context(), runstore.StatusInfraError, failure.InfraError, "pushing failed", nil)
			if rec := g.r.rec; rec.Status != tc.status || !strings.HasSuffix(rec.Reason, tc.want) {
				t.Fatalf("status %s, reason %q, want it to end %q", rec.Status, rec.Reason, tc.want)
			}
		})
	}
}

// cutOpen is a provider whose first EnsurePR is cut short by its stage's end.
type cutOpen struct {
	*fake.Provider
	stop  func()
	calls int
}

func (p *cutOpen) EnsurePR(ctx context.Context, spec gitprov.PRSpec) (gitprov.PR, error) {
	if p.calls++; p.calls == 1 {
		p.stop()
		return gitprov.PR{}, ctx.Err()
	}
	return p.Provider.EnsurePR(ctx, spec)
}

// TestStageEndLeavesTheDraftToTheBoundary: a checkpoint that landed counts even
// when its stage ended, and the boundary opens the draft the stage's end cut
// short, once, the checkout busy or not.
func TestStageEndLeavesTheDraftToTheBoundary(t *testing.T) {
	for name, tc := range map[string]struct{ opening, busy bool }{
		"ended as the push landed":            {},
		"ended as the push landed, then busy": {busy: true},
		"ended as the draft opened":           {opening: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			g.r.budget = Budget{Start: time.Now(), Total: time.Hour, Now: time.Now}
			g.r.baseSHA, g.r.wf = g.start, config.Workflow{}
			g.r.ckpt.sched, g.r.ckpt.openTries = newCheckpointSchedule(g.start), checkpointOpenTries-1
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			p := &cutOpen{Provider: &fake.Provider{}, stop: stop}
			if !tc.opening {
				p.calls = 1
				checkpointPushedSeam = stop
				t.Cleanup(func() { checkpointPushedSeam = nil })
			}
			g.r.provider = p
			sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
			g.r.checkpointPush(ctx, "implement", sha, true)
			if g.r.rec.PushedHead != sha || g.r.ckpt.pushes != 1 || g.r.ckpt.sched.lastPush.IsZero() || !strings.Contains(g.logs.String(), "checkpoint pushed") {
				t.Fatalf("pushed_head = %q, %d pushes, last at %v, logs:\n%s", g.r.rec.PushedHead, g.r.ckpt.pushes, g.r.ckpt.sched.lastPush, g.logs)
			}
			if g.r.rec.PR != nil {
				t.Fatal("the draft opened before the boundary")
			}
			if tc.busy {
				testutil.WriteFiles(t, g.dir, map[string]string{".git/BISECT_LOG": ""})
			}
			g.r.boundaryCheckpoint(t.Context(), "implement")
			if g.r.rec.PR == nil {
				t.Fatalf("the boundary opened no draft, logs:\n%s", g.logs)
			}
		})
	}
}

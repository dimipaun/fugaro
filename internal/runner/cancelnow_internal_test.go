package runner

//fugaro:labels core

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestCutOffPushIsSettledFromTheRemote: a push whose context ended is on the
// record as what the remote says it was, and as unknown only when unreadable.
func TestCutOffPushIsSettledFromTheRemote(t *testing.T) {
	for _, tc := range []struct {
		name            string
		lands, unread   bool
		pushed, pushing bool
		cut             bool
	}{
		{name: "never landed", cut: true},
		{name: "landed", lands: true, pushed: true},
		{name: "remote unreadable", unread: true, pushing: true},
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
			if rec := g.r.rec; rec.PushedHead != want(tc.pushed) || rec.PushingHead != want(tc.pushing) || rec.CutHead != want(tc.cut) {
				t.Fatalf("pushed_head = %q, pushing_head = %q, cut_head = %q", rec.PushedHead, rec.PushingHead, rec.CutHead)
			}
		})
	}
}

// TestALaterPushClearsTheCutOne: once a push lands, the one cut before it no
// longer can.
func TestALaterPushClearsTheCutOne(t *testing.T) {
	g := newRORig(t)
	g.r.rec.CutHead = "1111111111111111111111111111111111111111"
	sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
	if err := g.r.push(t.Context(), sha, func() error { return &gitops.PushRejected{} }); err == nil || g.r.rec.CutHead == "" || g.r.rec.CutHead == sha {
		t.Fatalf("err = %v, cut_head = %q after a refused push", err, g.r.rec.CutHead)
	}
	if err := g.r.push(t.Context(), sha, func() error { return nil }); err != nil || g.r.rec.CutHead != "" {
		t.Fatalf("err = %v, cut_head = %q", err, g.r.rec.CutHead)
	}
}

// TestDroppedPushIsSettledFromTheRemote: a push that failed while its context
// lives, as on a network drop, is settled too, and is no failure if it landed.
func TestDroppedPushIsSettledFromTheRemote(t *testing.T) {
	dropped := errors.New("the remote end hung up unexpectedly")
	for name, tc := range map[string]struct {
		err   error
		lands bool
	}{
		"landed":                        {err: dropped, lands: true},
		"landed, read as a foreign tip": {err: gitops.ErrForeignTip, lands: true},
		"never landed":                  {err: dropped},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRORig(t)
			sha := g.commit(t, map[string]string{"feature.txt": "feature\n"})
			err := g.r.push(t.Context(), sha, func() error {
				if tc.lands {
					testutil.Git(t, g.dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+roBranch)
				}
				return tc.err
			})
			rec := g.r.rec
			if tc.lands && (err != nil || rec.PushedHead != sha || rec.CutHead != "") ||
				!tc.lands && (!errors.Is(err, tc.err) || rec.PushedHead != "" || rec.CutHead != sha) || rec.PushingHead != "" {
				t.Fatalf("err = %v, pushed_head = %q, pushing_head = %q, cut_head = %q", err, rec.PushedHead, rec.PushingHead, rec.CutHead)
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

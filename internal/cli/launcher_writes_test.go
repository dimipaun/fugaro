package cli

//fugaro:labels unplaced

import (
	"context"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// Every write a launcher makes is under runs/, tokens/ or issues/, so the
// launchers' conditioned write (gcp.LauncherBucketCondition: runs/ and, since
// the run message channel, tokens/ — docs/budget-token-channel/spec.md §7.2,
// D2941 — and, since the shared issue store, issues/ — T-IS17) with writes
// denied everywhere else leaves launching, the claim takeover and release,
// cancelling and a message working (bucket-iam.md §2.2).
//
// The launcher writes no budget token object at all any more: LM18 removed the
// seal, and a run's identity is a ticket the credentials service issues and the
// run claims (internal/cli/launch_identity.go).
func TestLauncherGrantsCoverEveryLauncherWrite(t *testing.T) {
	ctx := context.Background()
	fake := gcpfake.NewGCS(t)
	for _, p := range []string{"fugaro/", "builds/", "cache/", "locks/"} {
		fake.DenyWrites("fugaro-runs-proj-1234", p)
	}
	b := fake.Bucket(t, "fugaro-runs-proj-1234")
	const slug, run = "acme-web-0123456789abcdef", "20261008-120000-abcd"
	s := runstore.Open(b.Bucket, slug, run)
	if err := s.CreateTask(ctx, &task.Spec{RunID: run, Repo: "acme/web"}); err != nil {
		t.Fatalf("task.json: %v", err)
	}
	if ok, _, err := s.Claim(ctx, "me", time.Now()); err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	data, gen, err := b.Read(ctx, s.ClaimKey())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ReplaceIf(ctx, s.ClaimKey(), data, gen, data); err != nil {
		t.Fatalf("claim takeover: %v", err)
	}
	if err := s.WriteLaunch(ctx, &runstore.Launch{}); err != nil {
		t.Fatalf("launch.json: %v", err)
	}
	if err := s.RequestCancel(ctx); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := runmsg.Put(ctx, b, slug, run, runmsg.Message{Version: runmsg.Format, Text: "hello"}); err != nil {
		t.Fatalf("a message: %v", err)
	}
	_, gen, _ = b.Read(ctx, s.ClaimKey())
	if err := b.DeleteIf(ctx, s.ClaimKey(), gen, nil); err != nil {
		t.Fatalf("claim release: %v", err)
	}
}

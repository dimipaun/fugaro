package cli

//fugaro:labels update

import (
	"context"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
)

// sharedOnFake sends the shared config's publishes to the rig's storage fake.
func sharedOnFake(t *testing.T, r *initRig) {
	t.Helper()
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, initRunsBucket), nil }
	t.Cleanup(func() { sharedBucketOpener = old })
}

func sharedWrites(r *initRig) int {
	return r.gcs.ObjectWrites(initRunsBucket, infra.SharedConfigObject)
}

// sharedUpdateRig is an update whose shared config passes the publish's checks
// (the converge rig's fake database URL does not).
func sharedUpdateRig(t *testing.T) *initRig {
	t.Helper()
	return sharedUpdateRigWithKey(t, true)
}

// sharedUpdateRigWithKey without the retired seal key has a config that
// publishes even before the update has rewritten it, which a run that stops
// early needs for its "no write" to mean anything.
func sharedUpdateRigWithKey(t *testing.T, key bool) *initRig {
	t.Helper()
	r := updateRigOnTheReleaseBehind(t, true, key, launcherGrantChange(updateBatchOperator))
	sharedOnFake(t, r)
	fakeTerminal(t)
	return r
}

func runUpdate(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeScreen(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	return out
}

// TestUpdatePublishesTheSharedConfigOnce: every publish an update's steps ask
// for is held, and the end writes the file as it then stands, once.
func TestUpdatePublishesTheSharedConfigOnce(t *testing.T) {
	ir := newInitRig(t)
	sharedOnFake(t, ir)
	run := &initRun{w: io.Discard, o: &initOptions{door: updateDoor.name}, deferShared: true, sharedPath: os.Getenv("FUGARO_CONFIG")}
	for range 3 {
		run.publishSharedConfig(context.Background(), publishable(t))
	}
	if n := sharedWrites(ir); n != 0 {
		t.Fatalf("a step's publish wrote %d times during the update", n)
	}
	for range 2 {
		run.flushShared(context.Background())
	}
	if n := sharedWrites(ir); n != 1 || run.sharedOutcome != "published" {
		t.Fatalf("the end wrote %d times (%s), want once", n, run.sharedOutcome)
	}
}

func TestUpdateSummarySaysTheSharedConfigPublished(t *testing.T) {
	r := sharedUpdateRig(t)
	out := runUpdate(t)
	if n := sharedWrites(r); n != 1 {
		t.Fatalf("the update wrote the shared config %d times, want once\n%s", n, out)
	}
	if !strings.Contains(out, "Shared config: published") {
		t.Errorf("the summary does not say it was published:\n%s", out)
	}
	out = runUpdate(t)
	if n := sharedWrites(r); n != 1 || !strings.Contains(out, "Shared config: unchanged") {
		t.Errorf("a repeat update wrote %d times in all, want 1 and \"unchanged\":\n%s", n, out)
	}
}

func TestSummaryNamesTheSharedConfigOutcome(t *testing.T) {
	r := sharedUpdateRig(t)
	r.gcs.DenyWrites(initRunsBucket, infra.SharedConfigObject)
	out := runUpdate(t)
	if !strings.Contains(out, "Shared config: not published: ") {
		t.Errorf("the summary does not say it was not published:\n%s", out)
	}
}

func TestSharedConfigPublishRecordsTheGeneration(t *testing.T) {
	r := sharedUpdateRig(t)
	out := runUpdate(t)
	_, gen, err := r.gcs.Bucket(t, initRunsBucket).ReadMax(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got, want := generationOf(t, r.cfg), strconv.FormatInt(gen, 10); got != want {
		t.Errorf("the local config records generation %q, the object is at %q", got, want)
	}
}

func TestFailedUpdateStillPublishesTheSharedConfig(t *testing.T) {
	r := sharedUpdateRig(t)
	r.script["apply"] = map[string]any{"exit": 1}
	r.save(t)
	out, _, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the update did not fail:\n%s", out)
	}
	if n := sharedWrites(r); n != 1 {
		t.Errorf("a failed update wrote the shared config %d times, want once:\n%s", n, out)
	}
}

// TestCancelledUpdateStillPublishesTheSharedConfig: the end publish is
// detached from the run's context.
func TestCancelledUpdateStillPublishesTheSharedConfig(t *testing.T) {
	ir := newInitRig(t)
	sharedOnFake(t, ir)
	run := &initRun{w: io.Discard, o: &initOptions{door: updateDoor.name}, sharedOwed: true, sharedPath: os.Getenv("FUGARO_CONFIG")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	run.flushShared(ctx)
	if n := sharedWrites(ir); n != 1 {
		t.Errorf("a cancelled update wrote the shared config %d times (%s), want once", n, run.sharedOutcome)
	}
}

func TestRefusedUpdateDoesNotPublishTheSharedConfig(t *testing.T) {
	r := sharedUpdateRigWithKey(t, false)
	out, errOut, err := executeStdin(t, "", "update", "--ask", "--json")
	if err == nil {
		t.Fatalf("--ask --json was not refused:\n%s%s", out, errOut)
	}
	if n := sharedWrites(r); n != 0 {
		t.Errorf("a refused update wrote the shared config %d times:\n%s%s", n, out, errOut)
	}
}

func TestDeclinedUpdateDoesNotPublishTheSharedConfig(t *testing.T) {
	r := sharedUpdateRigWithKey(t, false)
	out, errOut, err := executeStdin(t, strings.Repeat("n\n", 10), "update", "--ask")
	if !strings.Contains(out+errOut, "[y/N]") {
		t.Fatalf("nothing was asked: %v\n%s%s", err, out, errOut)
	}
	if n := sharedWrites(r); n != 0 {
		t.Errorf("a declined update wrote the shared config %d times:\n%s%s", n, out, errOut)
	}
}

// instantSharedRetries records the waits instead of sleeping them.
func instantSharedRetries(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	old := sharedPutSleep
	sharedPutSleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	t.Cleanup(func() { sharedPutSleep = old })
	return &waits
}

func TestSharedConfigSkipsAnUnchangedWrite(t *testing.T) {
	r := newInitRig(t)
	sharedOnFake(t, r)
	for range 2 {
		written, _, err := publishSharedWarn(context.Background(), publishable(t), func(m string) { t.Log(m) })
		if err != nil || !written {
			t.Fatalf("written=%v err=%v", written, err)
		}
	}
	if n := sharedWrites(r); n != 1 {
		t.Errorf("two publishes of the same config wrote %d times, want 1", n)
	}
}

func TestSharedConfigRetriesA429(t *testing.T) {
	r := newInitRig(t)
	sharedOnFake(t, r)
	waits := instantSharedRetries(t)
	r.gcs.RateLimitObjectWrites(initRunsBucket, infra.SharedConfigObject, 4)
	written, _, err := publishSharedWarn(context.Background(), publishable(t), func(m string) { t.Log(m) })
	if err != nil || !written || sharedWrites(r) != 1 {
		t.Fatalf("written=%v err=%v writes=%d", written, err, sharedWrites(r))
	}
	if len(*waits) != 4 {
		t.Fatalf("waits = %v, want 4", *waits)
	}
	for i, d := range *waits {
		if base := 2 * time.Second << i; d < base || d > base+base/4 {
			t.Errorf("wait %d = %v, want %v plus jitter", i, d, base)
		}
	}
	r.gcs.RateLimitObjectWrites(initRunsBucket, infra.SharedConfigObject, 5)
	r.gcs.Remove(initRunsBucket, infra.SharedConfigObject)
	if _, _, err := publishSharedWarn(context.Background(), publishable(t), func(string) {}); err == nil {
		t.Error("a limit that never lifts is no error")
	}
}

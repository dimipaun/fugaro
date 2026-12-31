package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// earlyRig is catalogStaleRig with one stale entry, server, on an installation
// whose credentials service has an address, which an early build needs.
func earlyRig(t *testing.T) *convergeRig {
	t.Helper()
	r, _, _ := catalogStaleRigYAML(t, catalogStaleYAML+"credentials_service: { url: "+credentialsServiceURL+" }\n", releaseBehindBuild(), thisReleaseBuild())
	credentialsOutputs(t, r.imagesRig)
	seedRecordedServices(t, r, credentialsServiceURL)
	return r
}

// submitted names a build as the real one does; a caller that holds no lease
// and collects no early build asks for no name.
func submitted(o imageBuildOptions, id string) {
	if o.submitted != nil {
		o.submitted(id)
	}
}

// heldBuilds is a catalogRebuild whose builds are submitted at once and end
// only when the test says so, with the error it gives.
type heldBuilds struct {
	mu      sync.Mutex
	calls   []string
	release chan error
}

func holdBuilds(t *testing.T) *heldBuilds {
	t.Helper()
	h := &heldBuilds{release: make(chan error)}
	prev := catalogRebuild
	catalogRebuild = func(cmd *cobra.Command, entry string, o imageBuildOptions) error {
		h.mu.Lock()
		h.calls = append(h.calls, entry)
		n := len(h.calls)
		h.mu.Unlock()
		submitted(o, fmt.Sprintf("b%04d", n))
		// The real wait ends with the run's context, whatever the build does.
		select {
		case err := <-h.release:
			return err
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		}
	}
	t.Cleanup(func() { catalogRebuild = prev })
	return h
}

func (h *heldBuilds) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

// TestUpdateRunsItsStepsBesideTheBuild: the image build is submitted before
// the installation's other steps and they run while it goes, so an update is as
// long as its longest build and not that plus everything else. It still waits
// for the build before it returns.
func TestUpdateRunsItsStepsBesideTheBuild(t *testing.T) {
	r := earlyRig(t)
	h := holdBuilds(t)

	fakeTerminal(t)
	type result struct {
		out, errOut string
		err         error
	}
	done := make(chan result, 1)
	go func() {
		out, errOut, err := executeStdin(t, "", "update")
		done <- result{out, errOut, err}
	}()
	deadline := time.After(60 * time.Second)
	for !laterStepRan(r) {
		select {
		case res := <-done:
			t.Fatalf("the update returned while its build was still going: %v\n%s\n%s", res.err, res.out, res.errOut)
		case <-deadline:
			t.Fatal("no later step ran while the build was going")
		case <-time.After(5 * time.Millisecond):
		}
	}
	select {
	case res := <-done:
		t.Fatalf("the update returned while its build was still going: %v\n%s", res.err, res.out)
	default:
	}
	h.release <- nil
	res := <-done
	if res.err != nil {
		t.Fatalf("the update did not converge (exit %d):\n%s\n%s", ExitCode(res.err), res.out, res.errOut)
	}
	if h.count() != 1 {
		t.Errorf("the entry was built %d times, want once", h.count())
	}
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(res.out, want) {
		t.Errorf("the run does not say what the rebuild came to:\n%s\nwant %q", res.out, want)
	}
}

// TestEarlyBuildFailureFailsOnlyTheCatalogStep: a build that was submitted and
// failed is reported once and not built again, and the steps beside it ran.
func TestEarlyBuildFailureFailsOnlyTheCatalogStep(t *testing.T) {
	earlyRig(t)
	calls := 0
	catalogRebuild = func(_ *cobra.Command, _ string, o imageBuildOptions) error {
		calls++
		submitted(o, "b0001")
		return errors.New("step build failed")
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a failed build ended the update clean:\n%s", out)
	}
	if calls != 1 {
		t.Errorf("the failed build was submitted %d times, want once", calls)
	}
	if !strings.Contains(out+errOut, "step build failed") {
		t.Errorf("the run does not say why the build failed:\n%s\n%s", out, errOut)
	}
	for _, step := range []string{initflow.VersionStamp, initflow.Lift, initflow.Checkout} {
		if !strings.Contains(out, step) {
			t.Errorf("%q did not run beside the failed build:\n%s", step, out)
		}
	}
}

// TestEarlySubmitFailureIsBuiltAtTheEnd: nothing was submitted, so nothing was
// paid for, and the last step tries again.
func TestEarlySubmitFailureIsBuiltAtTheEnd(t *testing.T) {
	earlyRig(t)
	calls := 0
	catalogRebuild = func(_ *cobra.Command, _ string, o imageBuildOptions) error {
		if calls++; calls == 1 {
			return errors.New("the bucket could not be read")
		}
		submitted(o, "b0002")
		return nil
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the update did not converge (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if calls != 2 {
		t.Errorf("the entry was submitted %d times, want the early try and the last step's", calls)
	}
}

// TestCatalogSubmitTakesFour: the cap on builds at once holds across the two
// steps, and an entry past it is the last step's, once.
func TestCatalogSubmitTakesFour(t *testing.T) {
	r := newCatalogLeaseRig(t)
	r.engine.images = r.machine()
	h := holdBuilds(t)
	var all []catalogStaleEntry
	for i := range 6 {
		all = append(all, catalogStaleEntry{
			entry: config.Entry{Name: fmt.Sprintf("app%d", i)},
			repo:  infra.CatalogCheckRepoSpec{Repo: "acme/app", Slug: "acme-app"},
		})
	}
	r.engine.images.submitEarly(t.Context(), all)
	if len(r.engine.earlyBuilds) != catalogRebuildAtOnce || h.count() != catalogRebuildAtOnce {
		t.Fatalf("%d builds are early and %d submitted, want %d", len(r.engine.earlyBuilds), h.count(), catalogRebuildAtOnce)
	}
	go func() {
		for range 6 {
			h.release <- nil
		}
	}()
	if _, err := r.engine.images.catalogOutcome(t.Context(), catalogStaleSet{entries: all}, initflow.Outcome{}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(h.calls)
	if got := strings.Join(h.calls, ","); got != "app0,app1,app2,app3,app4,app5" {
		t.Errorf("built %q, want each entry once", got)
	}
}

// TestCatalogSubmitLeavesAHeldEntry: waiting on another update's build is
// minutes, and the steps after this one would wait with it.
func TestCatalogSubmitLeavesAHeldEntry(t *testing.T) {
	r := newCatalogLeaseRig(t)
	r.engine.images = r.machine()
	h := holdBuilds(t)
	if _, err := imagecheck.TakeLease(t.Context(), r.store(), imagecheck.NewLease(serverEntry, "the other machine", time.Now())); err != nil {
		t.Fatal(err)
	}
	r.engine.images.submitEarly(t.Context(), catalogLeaseEntries())
	if len(r.engine.earlyBuilds) != 0 || h.count() != 0 {
		t.Errorf("%d early builds and %d submissions of an entry another update holds, want none", len(r.engine.earlyBuilds), h.count())
	}
}

// TestCatalogSubmitLeavesToTheEnd: what cannot be built safely beside the
// credentials service's replacement is the last step's.
func TestCatalogSubmitLeavesToTheEnd(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *initEngine){
		"a base that is not this release's": func(_ *testing.T, e *initEngine) {
			e.lc.BaseImages = map[string]string{config.BaseKind: "ghcr.io/acme-mirror/fugaro-base:" + convergePrev}
		},
		"no credentials service address": func(_ *testing.T, e *initEngine) { e.lc.CredentialsService.URL = "" },
		"a new machine":                  func(_ *testing.T, e *initEngine) { e.newMachine = "yes" },
		"an agent outside the gate":      func(t *testing.T, _ *initEngine) { t.Setenv("CLAUDECODE", "1") },
	} {
		t.Run(name, func(t *testing.T) {
			withVersion(t, convergeRelease)
			e := &initEngine{lc: refreshLC(nil), r: &initRun{o: &initOptions{}}}
			e.lc.CredentialsService = &localcfg.CredentialsService{URL: "https://credentials.example.com"}
			e.images = newImagesStage(e)
			if why := e.images.notEarly(); why != "" {
				t.Fatalf("the fixture is already left to the end: %s", why)
			}
			change(t, e)
			if e.images.notEarly() == "" {
				t.Error("the builds are submitted early, want them left to the last step")
			}
		})
	}
}

// TestPlanOnlySubmitsNothing: a plan starts no billable build.
func TestPlanOnlySubmitsNothing(t *testing.T) {
	earlyRig(t)
	calls := 0
	catalogRebuild = func(*cobra.Command, string, imageBuildOptions) error { calls++; return nil }
	fakeTerminal(t)
	out, _, _ := executeStdin(t, "", "update", "--plan-only")
	if calls != 0 {
		t.Errorf("--plan-only started %d builds:\n%s", calls, out)
	}
}

// TestStopBeforeThePolicyCancelsTheBuilds: an update that fails before it
// publishes the policy leaves the old release's image live.
func TestStopBeforeThePolicyCancelsTheBuilds(t *testing.T) {
	r := earlyRig(t)
	h := holdBuilds(t)
	b := useFakeBuilder(t)
	b.onCancel = func(string) { h.release <- errors.New("Cloud Build b0001 is CANCELLED") }
	r.db.DenyRules(100)

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the rules could not be deployed and the update ended clean:\n%s\n%s", out, errOut)
	}
	if h.count() != 1 || !slices.Equal(b.cancelled, []string{"b0001"}) {
		t.Errorf("%d builds submitted and %q cancelled, want b0001 submitted and cancelled:\n%s", h.count(), b.cancelled, out)
	}
}

// earlyBuildRig is an engine with one early build, b0001, still going.
func earlyBuildRig(t *testing.T, ctx context.Context) (*catalogLeaseRig, *heldBuilds) {
	t.Helper()
	r := newCatalogLeaseRig(t)
	r.engine.images = r.machine()
	h := holdBuilds(t)
	r.engine.images.submitEarly(ctx, catalogLeaseEntries())
	if len(r.engine.earlyBuilds) != 1 {
		t.Fatalf("%d early builds, want one", len(r.engine.earlyBuilds))
	}
	return r, h
}

func leaseStands(t *testing.T, r *catalogLeaseRig) (string, bool) {
	t.Helper()
	l, ok, err := imagecheck.ReadLease(t.Context(), r.store(), leaseKey(t, serverEntry))
	if err != nil {
		t.Fatal(err)
	}
	return l.Lease.BuildID, ok
}

// TestStopBeforeThePolicyReleasesTheLease: the next update need not wait for a
// build that was cancelled.
func TestStopBeforeThePolicyReleasesTheLease(t *testing.T) {
	r, h := earlyBuildRig(t, t.Context())
	r.builder.onCancel = func(string) { h.release <- errors.New("CANCELLED") }
	r.engine.settleEarlyBuilds(t.Context(), policyResult(initflow.Blocked))
	if id, ok := leaseStands(t, r); ok {
		t.Errorf("the entry's lease still names %q after its build was cancelled", id)
	}
}

// TestStopAfterThePolicyLeavesTheBuilds: the project is on the new release by
// then, so the build is wanted, and its lease tells the next update so.
func TestStopAfterThePolicyLeavesTheBuilds(t *testing.T) {
	for _, state := range []initflow.State{initflow.Done, initflow.Changed, initflow.Skipped} {
		r, h := earlyBuildRig(t, t.Context())
		early := r.engine.earlyBuilds[0]
		r.engine.settleEarlyBuilds(t.Context(), policyResult(state))
		if len(r.builder.cancelled) != 0 {
			t.Errorf("policy %s: cancelled %q", state, r.builder.cancelled)
		}
		if id, ok := leaseStands(t, r); !ok || id != "b0001" {
			t.Errorf("policy %s: the lease names %q (stands %v), want b0001", state, id, ok)
		}
		h.release <- nil
		<-early.done
	}
}

// TestInterruptBeforeThePolicyCancelsTheBuilds: Ctrl-C ends the run's context,
// and the cancel is still sent.
func TestInterruptBeforeThePolicyCancelsTheBuilds(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	r, _ := earlyBuildRig(t, ctx)
	stop()
	<-r.engine.earlyBuilds[0].done
	r.engine.settleEarlyBuilds(ctx, nil)
	if !slices.Equal(r.builder.cancelled, []string{"b0001"}) {
		t.Errorf("cancelled %q, want b0001", r.builder.cancelled)
	}
}

// TestCancelOfAnEndedBuildIsQuiet: Cloud Build refuses to cancel a build that
// has ended, and there is nothing to tell anyone about it.
func TestCancelOfAnEndedBuildIsQuiet(t *testing.T) {
	r, h := earlyBuildRig(t, t.Context())
	early := r.engine.earlyBuilds[0]
	r.builder.cancelErr = errors.New("the build has ended")
	r.builder.statuses = map[string]string{"b0001": "SUCCESS"}
	r.engine.settleEarlyBuilds(t.Context(), policyResult(initflow.Blocked))
	if w := r.engine.r.res.Warnings; len(w) != 0 {
		t.Errorf("warned %q about a build that had ended", w)
	}
	h.release <- nil
	<-early.done
}

// TestCancelRefusedWarnsOnce: a role that may submit a build may not cancel
// one. The person is told once and the run does not wait for the builds.
func TestCancelRefusedWarnsOnce(t *testing.T) {
	r, h := earlyBuildRig(t, t.Context())
	early := r.engine.earlyBuilds[0]
	r.engine.earlyBuilds = append(r.engine.earlyBuilds, &earlyBuild{se: early.se, id: "b0002", done: early.done})
	r.builder.cancelErr = errors.New("googleapi: Error 403: " + strings.Repeat("the caller does not have permission ", 8))
	before := len(r.engine.r.res.Warnings)
	r.engine.settleEarlyBuilds(t.Context(), policyResult(initflow.Blocked))
	warns := r.engine.r.res.Warnings[before:]
	if len(warns) != 1 || len(warns[0]) > 140 || !strings.Contains(warns[0], "2 catalog image build(s)") {
		t.Errorf("warnings %q, want one of at most 140 characters naming both builds", warns)
	}
	h.release <- nil
	<-early.done
}

func policyResult(state initflow.State) *initflow.Result {
	return &initflow.Result{Stages: []initflow.StageResult{{Name: initflow.Policy, State: state}}}
}

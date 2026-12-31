package cli

//fugaro:labels update

import (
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
	catalogRebuild = func(_ *cobra.Command, entry string, o imageBuildOptions) error {
		h.mu.Lock()
		h.calls = append(h.calls, entry)
		n := len(h.calls)
		h.mu.Unlock()
		submitted(o, fmt.Sprintf("b%04d", n))
		return <-h.release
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
	for name, change := range map[string]func(*initEngine){
		"a base that is not this release's": func(e *initEngine) {
			e.lc.BaseImages = map[string]string{config.BaseKind: "ghcr.io/acme-mirror/fugaro-base:" + convergePrev}
		},
		"no credentials service address": func(e *initEngine) { e.lc.CredentialsService.URL = "" },
		"a new machine":                  func(e *initEngine) { e.newMachine = "yes" },
	} {
		t.Run(name, func(t *testing.T) {
			withVersion(t, convergeRelease)
			e := &initEngine{lc: refreshLC(nil), r: &initRun{o: &initOptions{}}}
			e.lc.CredentialsService = &localcfg.CredentialsService{URL: "https://credentials.example.com"}
			e.images = newImagesStage(e)
			if why := e.images.notEarly(); why != "" {
				t.Fatalf("the fixture is already left to the end: %s", why)
			}
			change(e)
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

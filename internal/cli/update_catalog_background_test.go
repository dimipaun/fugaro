package cli

//fugaro:labels update

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/spf13/cobra"
)

// laterStepRan says whether a step the update runs after the images stage has
// written its marker.
func laterStepRan(r *convergeRig) bool {
	return r.db.Value(rules.PathOrchestratorRulesMarker()) != nil
}

// sawLaterStep waits up to d for a step after the images stage to write its
// marker, and says whether it did. A build the stage waits for never sees one:
// the step that writes it cannot start until the build returns.
func sawLaterStep(r *convergeRig, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if laterStepRan(r) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// TestUpdateWaitsForItsCatalogRebuild: the images stage submits the rebuild of
// an entry on an older base image and returns only once the build has, so the
// run's later steps run after it rather than beside it — a stage that returned
// with the build still in flight would leave the run deploying jobs onto the
// image it is replacing (D3446).
func TestUpdateWaitsForItsCatalogRebuild(t *testing.T) {
	r, built, opts := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())

	sawLater := false
	prev := catalogRebuild
	catalogRebuild = func(cmd *cobra.Command, entry string, o imageBuildOptions) error {
		sawLater = sawLaterStep(r, 2*time.Second)
		return prev(cmd, entry, o)
	}
	t.Cleanup(func() { catalogRebuild = prev })

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the update did not converge (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want the stale entry of this checkout alone", got)
	}
	if len(*opts) != 1 || (*opts)[0].noWait {
		t.Errorf("the run submitted the rebuild with %v, want it waited for: nobody may deploy onto an image that is still being replaced", *opts)
	}
	if sawLater {
		t.Errorf("a later step ran while the catalog rebuild was in flight: the images stage did not wait for it")
	}
	if !laterStepRan(r) {
		t.Errorf("the run's later steps did not run:\n%s", out)
	}
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(out, want) {
		t.Errorf("the run does not say what the rebuild came to:\n%s\nwant %q", out, want)
	}
	for _, unwanted := range []string{"not covered", "waiting for"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("a run that waited for its rebuild says %q:\n%s", unwanted, out)
		}
	}
}

// TestUpdateWaitsOnlyOnEpoch: an entry whose record states another epoch — or
// none at all — is rebuilt here and waited for, because the image is on a base
// the launcher may refuse: the run says it rebuilt the entry rather than
// submitting it. The entry past its age alone is in no set of this stage's at
// all (D3468): nothing is rebuilt for it and nothing is named, in the same run.
func TestUpdateWaitsOnlyOnEpoch(t *testing.T) {
	_, built, opts := catalogPoolRig(t, releaseBehindBuild(), oldBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the update did not converge (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "app0" {
		t.Errorf("the run rebuilt %q, want the epoch-stale entry alone: the entry past its age is the nightly job's (D3468)", got)
	}
	if len(*opts) != 1 || (*opts)[0].noWait {
		t.Errorf("the run submitted the rebuild with %v, want it waited for: the image is on a base the launcher may refuse", *opts)
	}
	if !strings.Contains(out, "rebuilt 1 catalog image(s) FROM this release's base image: app0") {
		t.Errorf("the run does not say it rebuilt the epoch-stale entry here:\n%s", out)
	}
}

// TestPreviousBaseIsRebuiltAndStaysCurrent: an entry whose record states this
// binary's epoch and was built recently, but whose base names the release
// behind, is stale — the 2026-12-04 incident, where a catalog project's jobs
// halted because their image was left FROM the release behind while the base's
// epoch had not moved. `fugaro update` rebuilds it here and waits for it, and
// once the rebuild has written this release's record a second update rebuilds
// nothing: the installation reaches the new base in one update and then stays
// there.
func TestPreviousBaseIsRebuiltAndStaysCurrent(t *testing.T) {
	behind := thisReleaseBuild()
	behind.base = pinnedRef(config.BaseKind, convergePrev)
	_, built, opts := catalogStaleRig(t, behind, thisReleaseBuild())
	// The rebuild writes the entry's record the way the real build does, so the
	// second run reads this release's base and has nothing to do.
	recording := catalogRebuild
	catalogRebuild = func(cmd *cobra.Command, entry string, o imageBuildOptions) error {
		if err := recording(cmd, entry, o); err != nil {
			return err
		}
		if entry == "server" {
			putCatalogRecord(t, mustSlug("github", "acme/app"), "server", thisReleaseBuild())
		}
		return nil
	}
	t.Cleanup(func() { catalogRebuild = recording })

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an installation whose entry is on the release behind's base image did not converge (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want the entry on the release behind's base image alone: `worker` is already on this release's base", got)
	}
	if len(*opts) != 1 || (*opts)[0].noWait {
		t.Errorf("the run submitted the rebuild with %v, want it waited for: the image is on a base the launcher may refuse", *opts)
	}
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(out, want) {
		t.Errorf("the run does not say it rebuilt the entry:\n%s\nwant %q", out, want)
	}
	for _, unwanted := range []string{"not covered", "rebuild in the background"} {
		if strings.Contains(out+errOut, unwanted) {
			t.Errorf("a run that rebuilt the entry and left no step says %q:\n%s", unwanted, out+errOut)
		}
	}

	// The second update: the record names this release's base now, so nothing is
	// rebuilt and nothing is said.
	*built, *opts = nil, nil
	fakeTerminal(t)
	out2, errOut2, err2 := executeStdin(t, "", "update")
	if err2 != nil {
		t.Fatalf("the second update failed (exit %d):\n%s\n%s", ExitCode(err2), out2, errOut2)
	}
	if len(*built) != 0 || len(*opts) != 0 {
		t.Errorf("the second run rebuilt or submitted %q, want nothing: the entry is on this release's base image", *built)
	}
	if all := out2 + errOut2; strings.Contains(all, "catalog image(s) FROM this release's base image") {
		t.Errorf("the second run says it rebuilt a catalog image that is current:\n%s", all)
	}
}

// TestCatalogBuildsFourAtOnce: five stale entries are rebuilt four at a time
// (D3444, D3446). The fifth waits for a slot rather than starting beside the
// four — an installation's whole catalog is not one build after another, and
// it is not fifteen Cloud Builds at once either.
func TestCatalogBuildsFourAtOnce(t *testing.T) {
	const entries = 5
	states := make([]catalogBuild, entries)
	for i := range states {
		states[i] = releaseBehindBuild()
	}
	_, built, _ := catalogPoolRig(t, states...)

	var mu sync.Mutex
	inFlight, most := 0, 0
	arrived := make(chan struct{}, entries)
	release := make(chan struct{})
	prev := catalogRebuild
	catalogRebuild = func(cmd *cobra.Command, entry string, o imageBuildOptions) error {
		mu.Lock()
		inFlight++
		if inFlight > most {
			most = inFlight
		}
		mu.Unlock()
		arrived <- struct{}{}
		<-release
		mu.Lock()
		inFlight--
		mu.Unlock()
		return prev(cmd, entry, o)
	}
	t.Cleanup(func() { catalogRebuild = prev })

	fakeTerminal(t)
	done := make(chan error, 1)
	go func() {
		_, _, err := executeStdin(t, "", "update")
		done <- err
	}()
	// Four arrive and none of them returns, so a fifth beside them would be a
	// fifth at once. A pool that ran them one at a time never reaches four.
	for i := 0; i < catalogRebuildAtOnce; i++ {
		select {
		case <-arrived:
		case <-time.After(60 * time.Second):
			close(release)
			t.Fatalf("%d rebuild(s) reached the build in 60s: the stage does not submit four at a time", i)
		}
	}
	mu.Lock()
	atFour := inFlight
	mu.Unlock()
	if atFour != catalogRebuildAtOnce {
		t.Errorf("%d rebuild(s) in flight once %d had arrived, want %d", atFour, catalogRebuildAtOnce, catalogRebuildAtOnce)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("the update did not converge (exit %d): %v", ExitCode(err), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if most != catalogRebuildAtOnce {
		t.Errorf("%d rebuild(s) ran at once, want %d", most, catalogRebuildAtOnce)
	}
	if len(*built) != entries {
		t.Errorf("the run submitted %d rebuild(s), want %d", len(*built), entries)
	}
}

// TestEagerBuildFailureFailsStep: a rebuild that fails fails the images step,
// in one line naming the entry. The person or agent reruns `fugaro update`,
// which is the step the loop leaves: the entry is on a base the launcher may
// refuse, and it is never left silently behind (D3446).
//
// The run's only rebuild is this one: the entry beside it is past its age
// alone, and so in no set of this stage's at all (D3468). What the failure
// costs is the step, and the run never reaches its own report of what it built.
func TestEagerBuildFailureFailsStep(t *testing.T) {
	const reason = "Cloud Build ended FAILURE for app0"
	_, _, _ = catalogPoolRig(t, releaseBehindBuild(), oldBuild())
	var mu sync.Mutex
	var opts []imageBuildOptions
	catalogRebuild = func(_ *cobra.Command, _ string, o imageBuildOptions) error {
		mu.Lock()
		opts = append(opts, o)
		mu.Unlock()
		if o.noWait {
			return nil
		}
		return errors.New(reason)
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a run whose eager rebuild failed reported success:\n%s", out)
	}
	all := out + errOut
	if want := "app0: the rebuild from this release's base image did not finish (" + reason + ")"; !strings.Contains(all, want) {
		t.Errorf("the run does not name the entry and its failure in one line:\n%s\nwant %q", all, want)
	}
	if !strings.Contains(all, "fugaro update again") {
		t.Errorf("the run does not say what the person does next:\n%s", all)
	}
	for _, unwanted := range []string{"left for you (images, command)", "not covered", "submitted"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("a failed eager rebuild says %q:\n%s", unwanted, all)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(opts) != 1 {
		t.Errorf("the run attempted %d rebuild(s), want one: the entry past its age is in no set of this stage's (D3468)", len(opts))
	}
}

// TestPreviousReleaseConverges: an installation that last ran `update` on the
// release before converges on this one. Its catalog's records are the ones
// that release wrote — no epoch stated, its own base named — and the epoch is
// what rebuilds them, eagerly, once (D3445).
func TestPreviousReleaseConverges(t *testing.T) {
	_, built, opts := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an installation from the release before did not converge (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want the entry of this checkout — `worker`'s build belongs to another checkout", got)
	}
	for _, o := range *opts {
		if o.noWait {
			t.Errorf("the run submitted a record that states no epoch with --no-wait: release A's rebuild is the one it waits for")
		}
	}
	if !strings.Contains(out, "rebuilt 1 catalog image(s) FROM this release's base image: server") {
		t.Errorf("the run does not say it rebuilt the entry the release before left:\n%s", out)
	}
}

// catalogPoolRig is catalogStaleRig's fixture with one entry per state, every
// one of them in acme/app — the checkout this run is in — so that all of them
// are this run's to rebuild. Which of them is eager and which is past its age
// is the test's to say; an entry of another checkout would only be left
// behind, and the pool is about what this run submits itself.
func catalogPoolRig(t *testing.T, states ...catalogBuild) (*convergeRig, *[]string, *[]imageBuildOptions) {
	t.Helper()
	useSelf(t)
	r := newConvergeRig(t, currentNode())
	var yaml strings.Builder
	yaml.WriteString("image_catalog:\n  entries:\n")
	files := map[string]string{}
	for i := range states {
		name := fmt.Sprintf("app%d", i)
		fmt.Fprintf(&yaml, "    - name: %s\n      source: { kind: dockerfile, repo: acme/app, path: images/%s.Dockerfile }\n", name, name)
		files["images/"+name+".Dockerfile"] = "FROM example.invalid/base\nRUN true\n"
	}
	r.appendConfig(t, yaml.String())
	registerInstallation(t, r.initRig)
	stubCatalogCredential(t)
	stubCatalogProviderState(t, fake.State{Files: files})
	for i, b := range states {
		putCatalogRecord(t, mustSlug("github", "acme/app"), fmt.Sprintf("app%d", i), b)
	}
	var mu sync.Mutex
	var built []string
	var opts []imageBuildOptions
	prev := catalogRebuild
	catalogRebuild = func(_ *cobra.Command, entry string, o imageBuildOptions) error {
		mu.Lock()
		defer mu.Unlock()
		built = append(built, entry)
		opts = append(opts, o)
		return nil
	}
	t.Cleanup(func() { catalogRebuild = prev })
	return r, &built, &opts
}

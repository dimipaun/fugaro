package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// update_recreate_test.go is D3456: a registry an update finds recreated is
// rebuilt, eagerly, in that same update — the one other case beside a stale
// epoch in which VS3b's images step waits — and a registry holding an image a
// run in flight uses is left to a later update, in one line, the way D3450
// leaves a job's removal.
//
// The fixture is update_catalog_stale_test.go's converge rig, whose records are
// current in every input the catalog check reads — this release's epoch, built
// today — so the only fact that makes an entry stale is the registry read. The
// registry is a fake behind the stage's own seam (catalogRegistry), and it is
// EMPTIED rather than absent: the entry's image is one the registry has lost,
// which is what a recreation is, and a rebuild puts it back — so the test's own
// reading, that the update did not end with an empty registry, is a fact about
// the run and not about the recorder.

// TestRecreatedRegistryRebuiltEagerly: an installation whose shared registry
// was recreated — its catalog entry's image is gone, while the entry's own
// record states this release's epoch — reaches this release with `fugaro
// update` alone: the run rebuilds the entry here, waits for it, and the
// registry holds the image again when it ends.
//
// Before D3456 the entry was current by every input this stage read, whose
// epoch rule is right about the BASE an image was built from and silent about
// the registry holding it at all: the run said "No changes" over a registry
// with nothing in it, and every launch onto that entry failed.
func TestRecreatedRegistryRebuiltEagerly(t *testing.T) {
	_, built, reg := recreatedRegistryRig(t)

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a registry recreation does not reach this release with `fugaro update` alone (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want the entry whose image the registry lost", got)
	}
	if reg.lost("server") {
		t.Errorf("the update ended with an empty registry: `server`'s image is still not in it:\n%s", out)
	}
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(out, want) {
		t.Errorf("the run does not say it rebuilt the entry:\n%s\nwant %q in it", out, want)
	}
}

// TestPreviousReleaseConvergesOnARecreatedRegistry: DG6's acceptance says an
// installation from the release before converges, and this is that line — the
// HARD RULE's own claim reached where a registry recreation meets the rest of
// a previous release. (DG6's plan names this test TestPreviousReleaseConverges,
// which VS3b's already is, in update_catalog_background_test.go; the plan's own
// -run pattern is unanchored and matches this name too.)
//
// The installation is the converge rig's: its published policy node, its
// deployed rules generation, the base image its local config records and the
// plugin pin in its checkout are all the release before's, and its shared
// registry was recreated. ONE `fugaro update` converges it: convergeOn asserts
// the fixture is stale before the run, that the run ends exit 0 and that doctor
// is clean after it — a run that left the rebuild as a step ends exit 1, so
// that assertion is the "one command" half — and the assertions below are the
// registry's own: the rebuild of the entry the registry lost is submitted in
// the same run that re-pins the base, the run says so, and it neither left the
// entry (not covered) nor deferred the registry to a later update.
//
// A run that converged the installation but left the rebuild to a second
// command fails here with the entry still missing from the registry: the
// person runs `fugaro update`, is told the installation is done, and every
// launch onto that entry is refused.
func TestPreviousReleaseConvergesOnARecreatedRegistry(t *testing.T) {
	r, built, reg := recreatedRegistryRig(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", repoPluginPinCheckID})
	// The terminal cuts a stage's own line at one line's width, so a stage's
	// detail is read where it is written whole: the run's log.
	all := out + newestLog(t, "update")

	if got := strings.Join(*built, ","); got != "server" {
		t.Fatalf("one fugaro update rebuilt %q, want the entry whose image the recreated registry lost: a previous-release installation reaches this release with the one command alone, and the rebuild belongs to the same run that re-pins the base (D3456, the HARD RULE)", got)
	}
	if reg.lost("server") {
		t.Errorf("the update ended with an empty registry: `server`'s image is still not in it:\n%s", all)
	}
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(all, want) {
		t.Errorf("the run does not say it rebuilt the entry:\n%s\nwant %q in it", all, want)
	}
	for _, unwanted := range []string{"not covered", "left for you", "a later update rebuilds it"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run says %q, so the rebuild is a step a second `fugaro update` would have to take:\n%s", unwanted, all)
		}
	}
}

// TestRegistryRecreationDeferredInFlight: the same installation, with a run of
// the entry's own repository in flight across the update. The registry is not
// rebuilt while that run runs — it is deferred with one line, like D3450 — the
// run is asked to finish nothing, and the update converges: a deferral is not a
// step, so the run does not end not-covered.
func TestRegistryRecreationDeferredInFlight(t *testing.T) {
	r, built, reg := recreatedRegistryRig(t)
	// The registry entry a running run writes, and the repository its own field
	// names: the catalog image IS the image a catalog project's jobs run
	// (D1900), so this run uses `server`'s image.
	r.db.Set("agents", map[string]any{"acme/app": map[string]any{inFlightRunID: map[string]any{"repo": "acme/app", "updatedAt": time.Now().UnixMilli()}}})

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an update that left a registry to a later update failed (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q while a run in flight uses the registry's images", *built)
	}
	if !reg.lost("server") {
		t.Errorf("the run rebuilt the registry under a run in flight: `server`'s image is back in it")
	}
	// The terminal cuts a stage's own line at one line's width, so the stage's
	// detail is read where it is written whole: the run's log.
	all := out + errOut + newestLog(t, "update")
	for _, want := range []string{
		"the shared image registry is not rebuilt: a run in flight uses its images, and a later update rebuilds it once that run has finished",
		"the shared image registry is not rebuilt while a run in flight uses its images; a later update rebuilds it",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the run does not say %q, so the deferral is silent:\n%s", want, all)
		}
	}
	if strings.Contains(all, "not covered") {
		t.Errorf("a deferred registry is left as a step for the person, and it is not one:\n%s", all)
	}
	// The note the door prints for the runs in flight is the same run's: one
	// line, naming the count and that the update changes nothing it holds.
	if !strings.Contains(all, "in flight: update waits for none and changes nothing they hold") {
		t.Errorf("the run in flight is not named:\n%s", all)
	}
}

// TestRecreatedRegistryIsNamedInThePlan: a plan-only run says why the entry is
// in it — the registry, and not a base that moved — so a person reading the
// plan before it applies knows what the rebuild is for.
func TestRecreatedRegistryIsNamedInThePlan(t *testing.T) {
	recreatedRegistryRig(t)

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--plan-only")
	if err != nil {
		t.Fatalf("--plan-only failed over a registry recreation (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	all := out + errOut + newestLog(t, "update")
	want := "the shared image registry no longer holds server, so this run rebuilds them whatever their base"
	if !strings.Contains(all, want) {
		t.Errorf("the plan does not say the registry no longer holds the entry:\n%s\nwant %q in it", all, want)
	}
}

// recreatedRegistryRig is recreatedRegistryRig's fixture: the catalog rig with
// the entries current by epoch, `server`'s image missing from the fake
// registry, and `worker`'s record silent about an image — an entry of another
// checkout, which this run names and does not rebuild either way.
func recreatedRegistryRig(t *testing.T) (*convergeRig, *[]string, *recreatedRegistry) {
	t.Helper()
	r, built, _ := catalogStaleRig(t, thisReleaseBuild(), thisReleaseBuild())
	reg := newRecreatedRegistry()
	prevReg := catalogRegistry
	catalogRegistry = func() catalogRegistryReader { return reg }
	t.Cleanup(func() { catalogRegistry = prevReg })
	putLostImageRecord(t, appSlug, "server", reg)
	// A rebuild puts the entry's image back in the registry, which is what the
	// run's own answer is about: the recorder wraps the rig's, so the entries
	// this run rebuilt are still the ones recorded.
	prevRebuild := catalogRebuild
	catalogRebuild = func(cmd *cobra.Command, entry string, o imageBuildOptions) error {
		reg.restored(entry)
		return prevRebuild(cmd, entry, o)
	}
	t.Cleanup(func() { catalogRebuild = prevRebuild })
	return r, built, reg
}

// recreatedRegistry is the fake registry the tests point catalogRegistry at: an
// installation's shared registry holding every catalog image until an entry's
// is lost — a recreation — and holding it again once a rebuild puts it back.
// HasManifest answers the digest-pinned read the stage makes, by the entry the
// image's own name carries (gcp.SharedCatalogImage writes `catalog-<entry>`).
type recreatedRegistry struct {
	mu    sync.Mutex
	lost_ map[string]bool
}

func newRecreatedRegistry() *recreatedRegistry {
	return &recreatedRegistry{lost_: map[string]bool{}}
}

func (r *recreatedRegistry) HasManifest(_ context.Context, ref string) (bool, error) {
	entry := catalogImageEntry(ref)
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry == "" {
		return true, nil
	}
	return !r.lost_[entry], nil
}

// lost reports whether the registry still does not hold the entry's image: the
// state a recreation leaves and a rebuild ends.
func (r *recreatedRegistry) lost(entry string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lost_[entry]
}

// restored is the rebuild putting the entry's image back.
func (r *recreatedRegistry) restored(entry string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.lost_, entry)
}

// catalogImageEntry is the entry a catalog image's reference names, "" when the
// reference is not one — the reader of gcp.SharedCatalogImage's own spelling,
// which is `catalog-<entry>` inside the installation's shared registry.
func catalogImageEntry(ref string) string {
	image, _, _ := strings.Cut(ref, "@")
	i := strings.LastIndex(image, "/catalog-")
	if i < 0 {
		return ""
	}
	return image[i+len("/catalog-"):]
}

// putLostImageRecord stores one entry's build record as an entry whose image
// the recreated registry no longer holds: current in every input the catalog
// check reads — this release's epoch, built now — and naming the image and
// digest the registry read asks about.
func putLostImageRecord(t *testing.T, slug, entry string, reg *recreatedRegistry) {
	t.Helper()
	key, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		t.Fatal(err)
	}
	image, err := gcp.SharedCatalogImage("us-central1", "example", entry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(imagecheck.CatalogRecordState{
		Version: imagecheck.CatalogRecordVersion, Entry: entry,
		DefinitionSHA256: strings.Repeat("b", 64),
		Epoch:            imagecheck.BaseEpoch,
		BaseRef:          pinnedRef(config.BaseKind, convergeRelease),
		BaseDigest:       "sha256:" + strings.Repeat("c", 64),
		Image:            image, ImageDigest: "sha256:" + strings.Repeat("d", 64),
		BuiltAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	records[key] = string(rec)
	reg.lost_[entry] = true
}

// TestRegistryReadAnswersTheEntryItsImageNames pins the fake's own reader, so a
// change to the shared registry's image name cannot make the tests above pass
// by reading every ref as some other entry.
func TestRegistryReadAnswersTheEntryItsImageNames(t *testing.T) {
	image, err := gcp.SharedCatalogImage("us-central1", "example", "server")
	if err != nil {
		t.Fatal(err)
	}
	ref := image + "@sha256:" + strings.Repeat("d", 64)
	if got := catalogImageEntry(ref); got != "server" {
		t.Errorf("catalogImageEntry(%s) = %q, want server", ref, got)
	}
	reg := newRecreatedRegistry()
	reg.lost_["server"] = true
	gone, err := reg.HasManifest(context.Background(), ref)
	if err != nil || gone {
		t.Errorf("a lost image reads as held: gone=%v err=%v", gone, err)
	}
	reg.restored("server")
	held, err := reg.HasManifest(context.Background(), ref)
	if err != nil || !held {
		t.Errorf("a restored image reads as lost: held=%v err=%v", held, err)
	}
	if entries := slices.Sorted(maps.Keys(reg.lost_)); len(entries) != 0 {
		t.Errorf("restored left %v", entries)
	}
}

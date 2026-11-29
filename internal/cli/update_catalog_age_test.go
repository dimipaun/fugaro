package cli

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// `update` rebuilds a catalog image for one reason and one only: the entry's
// build ran under a base-image epoch older than the one this release ships
// (D3446, D3468). Age is not that reason. A base image older than the entry's
// rebuild.max_age is rebuilt by the nightly catalog check, whose whole work is
// keeping every entry current (D3444, VS4), and `fugaro update` neither
// submits such a rebuild nor waits on one: a release reaching a project would
// otherwise pay one build per entry, on a timer the project already runs.
//
// The fixture is update_catalog_stale_test.go's rig — acme/app's `server` and
// acme/sandbox's `worker`, the second of which no checkout here is — with the
// epoch and the built_at of each record under the test's control.

// TestAgeAloneNotBuiltByUpdate: both entries are under this release's base epoch
// and both records are older than the age the nightly check rebuilds on, so
// the run submits nothing, names nothing and leaves no step: as far as an
// update can tell, the entries are current.
func TestAgeAloneNotBuiltByUpdate(t *testing.T) {
	_, built, _ := catalogStaleRig(t, imagecheck.BaseEpoch, imagecheck.BaseEpoch)
	// Both records predate the age the nightly job rebuilds on by a year and
	// carry every other input the catalog check reads — the definition digest,
	// the epoch and the base its build ran from. Only the date is behind.
	old := time.Now().Add(-365 * 24 * time.Hour)
	if !old.Before(time.Now().Add(-config.DefaultMaxAge)) {
		t.Fatalf("the fixture's date %s is not older than the nightly job's max age (%s)", old, config.DefaultMaxAge)
	}
	putCatalogRecordBuiltAt(t, mustSlug("github", "acme/app"), "server", imagecheck.BaseEpoch, old)
	putCatalogRecordBuiltAt(t, mustSlug("bitbucket", "acme/sandbox"), "worker", imagecheck.BaseEpoch, old)
	// The other half of the claim, from the nightly job's own side: this very
	// record fires that check, and fires it for the age alone — so a run that
	// rebuilt nothing here left the entry to a job that does rebuild it.
	nightly := recordStaleByAgeAlone(old)
	dec := imagecheck.DecideCatalog(imagecheck.CatalogInputs{
		Entry: "server", Record: nightly,
		DefinitionSHA256: nightly.DefinitionSHA256,
		BaseRef:          nightly.BaseRef, BaseDigest: nightly.BaseDigest,
		MaxAge: config.DefaultMaxAge, Now: time.Now(),
	})
	if dec.Decision != imagecheck.Rebuild || !slices.Equal(dec.Reasons, []string{imagecheck.ReasonMaxAge}) {
		t.Fatalf("the fixture's record does not fire the nightly check for age alone (%s %v), so what this test pins is not the age trigger", dec.Decision, dec.Reasons)
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an installation whose catalog images are old and current failed its update (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run submitted the catalog rebuild(s) %q: an entry whose only stale input is its date is the nightly job's (D3468)", *built)
	}
	all := out + errOut
	for _, unwanted := range []string{"under this release's base epoch", "not covered"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run says %q about catalog images that are only old, which is the nightly job's line and not this run's:\n%s", unwanted, all)
		}
	}
}

// recordStaleByAgeAlone is the record putCatalogRecordBuiltAt writes for one
// entry, built at: every input the catalog check compares is this release's,
// and the date is the only one behind.
func recordStaleByAgeAlone(builtAt time.Time) *imagecheck.CatalogRecordState {
	return &imagecheck.CatalogRecordState{
		Version: imagecheck.CatalogRecordVersion, Entry: "server",
		DefinitionSHA256: strings.Repeat("b", 64), Epoch: imagecheck.BaseEpoch,
		BaseRef:    pinnedRef(config.BaseKind, convergeRelease),
		BaseDigest: "sha256:" + strings.Repeat("c", 64),
		BuiltAt:    builtAt,
	}
}

// TestEpochStillBuiltByUpdate: the epoch alone is still what this stage
// rebuilds on. An entry of this checkout whose record states an older epoch is
// rebuilt here, and so is one that states none at all — a record written
// before the field existed, which is stale too (D3445).
func TestEpochStillBuiltByUpdate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		server  int
		because string
	}{
		{"an older epoch", olderEpoch, "its build ran under an older base-image epoch"},
		{"no epoch stated", 0, "its record states no base-image epoch, which is a build from before the field existed (D3445)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, built, _ := catalogStaleRig(t, tc.server, imagecheck.BaseEpoch)
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("an entry whose record is %s does not reach this release with `fugaro update` alone (exit %d):\n%s\n%s", tc.name, ExitCode(err), out, errOut)
			}
			if got := strings.Join(*built, ","); got != "server" {
				t.Errorf("the run rebuilt %q, want the stale entry of this checkout alone (%s): `worker` is under this release's base epoch", got, tc.because)
			}
			if want := "rebuilt 1 catalog image(s) under this release's base epoch: server"; !strings.Contains(out, want) {
				t.Errorf("the run does not say it rebuilt the entry:\n%s\nwant %q in it", out, want)
			}
		})
	}
}

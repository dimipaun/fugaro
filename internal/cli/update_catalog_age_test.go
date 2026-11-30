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
// (D3446 as amended by D3468). Age is not that reason. An entry past the age
// the nightly catalog check rebuilds on is current and merely old, which is
// that check's own trigger (D3444), and `fugaro update` neither submits such a
// build nor waits on one: a release reaching a project would otherwise pay one
// build per entry, on a timer the project already runs.
//
// The fixture is update_catalog_stale_test.go's rig — acme/app's `server` and
// acme/sandbox's `worker`, the second of which no checkout here is — with the
// epoch and the built_at of each record under the test's control.

// olderEpoch is a base-image epoch behind this release's: what the record of a
// build made from an earlier epoch's base image files states.
const olderEpoch = imagecheck.BaseEpoch - 1

// TestAgeAloneNotBuiltByUpdate: both entries are under this release's base
// epoch and both records are a year old, everything else the catalog check
// reads current, so the run submits nothing, names nothing and leaves no step:
// as far as an update can tell, the entries are current.
func TestAgeAloneNotBuiltByUpdate(t *testing.T) {
	_, built, opts := catalogStaleRig(t, oldBuild(), oldBuild())

	// The other half of the claim, from the nightly job's own side: this very
	// record fires that check, and fires it for the age alone — so the run that
	// rebuilt nothing here left each entry to the job that does rebuild it.
	rec := catalogRecordState("server", oldBuild())
	dec := imagecheck.DecideCatalog(imagecheck.CatalogInputs{
		Entry: "server", Record: &rec,
		// This binary's epoch, as the nightly job's own caller states it
		// (image_check_catalog.go): a caller that leaves it out states the
		// zero epoch, which fires the base trigger and is not what this test
		// is about.
		Epoch:            rec.Epoch,
		DefinitionSHA256: rec.DefinitionSHA256,
		BaseRef:          rec.BaseRef, BaseDigest: rec.BaseDigest, Epoch: rec.Epoch,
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
	if len(*built) != 0 || len(*opts) != 0 {
		t.Errorf("the run rebuilt or submitted %q: an entry whose only stale input is its date is the nightly job's (D3468)", *built)
	}
	all := out + errOut
	for _, unwanted := range []string{"catalog image(s) FROM this release's base image", "not covered"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run says %q about catalog images that are only old:\n%s", unwanted, all)
		}
	}
}

// TestEpochStillBuiltByUpdate: the epoch alone is still what this stage
// rebuilds on. An entry of this checkout whose record states an older epoch is
// rebuilt here and waited for, and so is one that states none at all — a record
// written before the field existed, which is stale too (D3445).
func TestEpochStillBuiltByUpdate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		server  catalogBuild
		because string
	}{
		{"an older epoch", catalogBuild{base: pinnedRef(config.BaseKind, convergeRelease), epoch: olderEpoch}, "its build ran under an older base-image epoch"},
		{"no epoch stated", releaseBehindBuild(), "its record states no base-image epoch, which is a build from before the field existed (D3445)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, built, opts := catalogStaleRig(t, tc.server, thisReleaseBuild())

			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("an entry whose record is %s does not reach this release with `fugaro update` alone (exit %d):\n%s\n%s", tc.name, ExitCode(err), out, errOut)
			}
			if got := strings.Join(*built, ","); got != "server" {
				t.Errorf("the run rebuilt %q, want the stale entry of this checkout alone (%s): `worker` is under this release's base epoch", got, tc.because)
			}
			if len(*opts) != 1 || (*opts)[0].noWait {
				t.Errorf("the run submitted the rebuild with %v, want it waited for: the image is on a base the launcher may refuse", *opts)
			}
			if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(out, want) {
				t.Errorf("the run does not say it rebuilt the entry:\n%s\nwant %q in it", out, want)
			}
		})
	}
}

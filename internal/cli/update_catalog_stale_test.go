package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/spf13/cobra"
)

// The gap these tests pin is the one the owner met twice on 2026-11-14, after
// 0.24.0: `fugaro update` said "No changes" and every launch was refused,
// because the images stage pins the base and copies the history image and
// rebuilds nothing FROM the base it recorded. The catalog's entries are the
// images a catalog project's jobs run (D1900), and the stage now rebuilds the
// ones of the checkout it runs in and names the ones only another checkout can
// build.
//
// The fixture is the converge rig — a real checkout of acme/app at the release
// behind, the fakes the update's other tests use — with a catalog whose two
// entries are built in two different repositories of the installation:
// `server` in acme/app, the checkout this run is in, and `worker` in
// acme/sandbox, which no checkout here is. Which of the two the run rebuilds
// is what each test varies, and nothing is submitted to a Cloud Build: the
// submission is image_build_catalog_test.go's, and what these tests drive is
// the stage's decision.

// catalogStaleYAML is the catalog of an installation whose entries are built
// in two of its repositories. The two are the rig's own: acme/app, the
// checkout the run is in, and acme/sandbox, a repository of the project that
// no checkout on this machine is.
const catalogStaleYAML = `image_catalog:
  entries:
    - name: server
      source: { kind: dockerfile, repo: acme/app, path: images/server.Dockerfile }
    - name: worker
      source: { kind: dockerfile, repo: acme/sandbox, path: images/worker.Dockerfile }
`

// catalogBuild is what a test's fixture says one entry's build record states:
// the epoch the build ran under (0 is a record written before the field
// existed — no epoch stated, which is stale), how long ago it ran, and the
// base it names. The base is read: a record that names a release older than
// the base this run would build FROM is stale whatever its epoch says
// (catalogBaseBehind), which is the 2026-12-04 fix.
type catalogBuild struct {
	base  string
	epoch int
	age   time.Duration
}

// thisReleaseBuild is an entry built under this binary's epoch and recently:
// current on both counts, so the run says nothing about it.
func thisReleaseBuild() catalogBuild {
	return catalogBuild{base: pinnedRef(config.BaseKind, convergeRelease), epoch: imagecheck.BaseEpoch}
}

// releaseBehindBuild is the record the release before VS3a wrote: built FROM
// its own base image and stating no epoch at all. It is release A's eager
// rebuild (D3445), and its base is behind this release's too, so it is stale on
// both counts (catalogRecordStale).
func releaseBehindBuild() catalogBuild {
	return catalogBuild{base: pinnedRef(config.BaseKind, convergePrev)}
}

// oldBuild is an entry built a year ago under this binary's epoch: current in
// every input the catalog check reads and merely old, which is what the nightly
// rebuild fires on (D3444) and what `update` leaves to it (D3468).
func oldBuild() catalogBuild {
	return catalogBuild{base: pinnedRef(config.BaseKind, convergeRelease), epoch: imagecheck.BaseEpoch, age: 365 * 24 * time.Hour}
}

// TestCustomBaseIsNotRebuiltByUpdate: a base the operator pointed the kind at —
// one this tool never pinned, so `record` leaves it and every catalog build
// reads it straight from the config — is never a base the run moves. A record
// built FROM it is not behind the base the run would build FROM, so it is
// current and no update rebuilds it. Judged against this binary's release
// instead (a bare releaseVersion() comparison, the way the 2026-12-04 fix first
// read it), the entry reads stale on every update and each one submits a
// billable build per entry that writes the same record again: the loop this
// pins against.
func TestCustomBaseIsNotRebuiltByUpdate(t *testing.T) {
	withVersion(t, convergeRelease)
	// A custom base — not this installation's pin, and naming the release
	// behind: exactly the shape that used to rebuild forever.
	const custom = "ghcr.io/acme-mirror/fugaro-base:" + convergePrev
	e := &initEngine{lc: refreshLC(map[string]string{config.BaseKind: custom}), r: &initRun{o: &initOptions{}}}
	s := newImagesStage(e)

	target := s.catalogBaseTarget()
	if target != convergePrev {
		t.Fatalf("the base this run would build FROM reads as %q, want the custom base's release %q: the run leaves a custom base alone and builds FROM it, so that release is what a record is judged against", target, convergePrev)
	}
	rec := &imagecheck.CatalogRecordState{Entry: "server", BaseRef: custom, Epoch: imagecheck.BaseEpoch}
	if catalogRecordStale(rec, target) {
		t.Errorf("a record built FROM the custom base %s reads stale against the base the run would build FROM, so every update submits a build that writes the same record again", custom)
	}
}

// catalogStaleRig is the converge rig in that state, with each entry's build
// record the test passes for it.
//
// The rebuilds are recorded rather than submitted — a hermetic test has no
// Cloud Build account, and the decision is what this file is about — and the
// returned value is the entries the run rebuilt, in order, with the options
// each rebuild was handed. The recorder is guarded: four rebuilds run at once,
// and one test drives that.
func catalogStaleRig(t *testing.T, server, worker catalogBuild) (*convergeRig, *[]string, *[]imageBuildOptions) {
	t.Helper()
	useSelf(t)
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, catalogStaleYAML)
	// The config the run selects is the canonical copy under projects/, and
	// the checkout names the project that has one there (localcfg's selection,
	// step 3): the append reaches the run through the copy, not through the
	// rig's own file.
	registerInstallation(t, r.initRig)
	// The guard `fugaro update` runs before its first stage
	// (update_catalog_guard.go) reads each entry's repository, so the catalog
	// build's provider seam points at a fake repository holding both
	// definitions: the two are the entries' own and ask for no secret, so the
	// guard has nothing to say about this catalog and the tests below are about
	// the images stage alone.
	stubCatalogCredential(t)
	stubCatalogProviderState(t, fake.State{Files: map[string]string{
		"images/server.Dockerfile": "FROM example.invalid/base\nRUN true\n",
		"images/worker.Dockerfile": "FROM example.invalid/base\nRUN true\n",
	}})
	putCatalogRecord(t, mustSlug("github", "acme/app"), "server", server)
	putCatalogRecord(t, mustSlug("bitbucket", "acme/sandbox"), "worker", worker)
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

// putCatalogRecord stores one entry's build record in the bucket this rig's
// records are read through, as the fixture states it.
func putCatalogRecord(t *testing.T, slug, entry string, b catalogBuild) {
	t.Helper()
	key, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(catalogRecordState(entry, b))
	if err != nil {
		t.Fatal(err)
	}
	records[key] = string(rec)
}

// catalogRecordState is the build record the fixture states for one entry, as
// putCatalogRecord stores it: the entry's own name, every other input the
// catalog check reads as this release's, the epoch and the age the test passes.
func catalogRecordState(entry string, b catalogBuild) imagecheck.CatalogRecordState {
	at := time.Now()
	if b.age > 0 {
		at = at.Add(-b.age)
	}
	return imagecheck.CatalogRecordState{
		Version: imagecheck.CatalogRecordVersion, Entry: entry,
		DefinitionSHA256: strings.Repeat("b", 64),
		Epoch:            b.epoch,
		BaseRef:          b.base, BaseDigest: "sha256:" + strings.Repeat("c", 64),
		BuiltAt: at,
	}
}

// TestUpdateRebuildsTheStaleCatalogImageOfThisCheckout: an installation whose
// catalog entry of the checkout the run is in carries a build record from
// before the epoch existed — the state every entry is in on the release that
// introduces it (D3445) — reaches this release with `fugaro update` alone: the
// run rebuilds it here, waits for it, says so, and leaves nothing for the user.
//
// This is the owner's failure: before the images stage read the catalog's
// records, this run printed "No changes" over an entry whose image the
// launcher refuses, because the entry's build is a nightly job's and nothing
// in this run built one.
func TestUpdateRebuildsTheStaleCatalogImageOfThisCheckout(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an entry whose record states no epoch does not reach this release with `fugaro update` alone (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want the stale entry of this checkout alone: `worker` needs no rebuild", got)
	}
	if want := "rebuilt 1 catalog image(s) FROM this release's base image: server"; !strings.Contains(out, want) {
		t.Errorf("the run does not say it rebuilt the entry:\n%s\nwant %q in it", out, want)
	}
	if strings.Contains(out, "not covered") {
		t.Errorf("a run that rebuilt the only stale entry of its own checkout left a step behind:\n%s", out)
	}
}

// TestUpdateNamesTheStaleCatalogImageOfAnotherCheckout: an entry behind this
// release's base image whose build belongs to another repository of the
// installation cannot be built from this checkout — a catalog build runs as the build account of the repository it is
// submitted from, with that repository's credential and secrets — so the run
// must NOT pass it over in silence and must not claim the installation is
// done: it prints the entry, the checkout and the exact command, and it ends
// not finished (exit 1).
func TestUpdateNamesTheStaleCatalogImageOfAnotherCheckout(t *testing.T) {
	_, built, _ := catalogStaleRig(t, thisReleaseBuild(), releaseBehindBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a run that did not rebuild a catalog image behind this release's base reported success:\n%s", out)
	}
	if got := ExitCode(err); got != 1 {
		t.Errorf("exit %d, want 1: the run leaves a step for the user and must not read as done:\n%s\n%s", got, out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q from a checkout that is not the entry's own: a catalog build needs that repository's credential and secrets", *built)
	}
	all := out + errOut
	for _, want := range []string{
		// One line per entry, naming the entry, the checkout its build runs
		// as and the exact command that rebuilds it there.
		"worker: NOT rebuilt: its build runs as acme/sandbox's build account, with that repository's credential and secrets; run fugaro image build worker in acme/sandbox's checkout",
		// And the run does not end on a success claim: it says what it did
		// not cover, and it leaves the command as the step for the user.
		"not covered: 1 catalog image(s)",
		"left for you (images, command): this run did not rebuild 1 catalog image(s)",
		// The step's reason, on the line under it: the stage applied what it
		// could, so its own line is a success line and not one — the catalog
		// half sets this itself (catalogLeftFor), and the loop takes no reason
		// from an applying stage's detail.
		"    not covered: 1 catalog image(s) this run did not rebuild",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the run does not name %q, so the entry is passed over in silence:\n%s", want, all)
		}
	}
	// The stage's own line and no other: the installation has fifteen other
	// stages, and "No changes" from one of them is that stage's business. A
	// marker, the stage's name and its detail is what the converge prints, so
	// this can only match the images stage's.
	if strings.Contains(all, "images: No changes") {
		t.Errorf("the images stage reported nothing to do while a catalog image of this installation is on an older base:\n%s", all)
	}
}

// TestUpdateSaysNothingAboutACatalogOnThisReleaseBase: the other half of the
// rule — an installation whose entries were both built FROM this release's
// base image is not touched at all. A run that rebuilt or named one of them
// would be one rebuilding images that are current, which is a billable build
// the user did not ask for.
func TestUpdateSaysNothingAboutACatalogOnThisReleaseBase(t *testing.T) {
	_, built, _ := catalogStaleRig(t, thisReleaseBuild(), thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a catalog on this release's base image is not an update's business, and this run failed over it (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q, want nothing: both entries are on this release's base image", *built)
	}
	all := out + errOut
	for _, unwanted := range []string{"catalog image(s) FROM this release's base image", "not covered"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run says %q about a catalog that is current:\n%s", unwanted, all)
		}
	}
}

// TestUpdateJSONDoesNotReachTheCatalogRebuild: a `fugaro update --json` reaches
// no catalog rebuild at all, and that is what keeps --json out of the nested
// build's own session. The run's first step that a person's presence confirms is
// the installation stage's write, and --json confirms no step (T11,
// docs/no-prompt-policy), so the run stops there and nothing is submitted.
//
// The flag must not reach the build: handed on it becomes the build's own
// Conditions.JSON, which takes the session out of judgedHere
// (PersonAtTheTerminal) — and openBuildManaged then returns nil, so the build
// would be submitted with no kill-switch read, no project build rules and no
// admission record, under its lease alone. imagesStage.rebuildCatalogEntry
// builds the nested options from scratch, so the flag cannot ride along on the
// struct; what this pins is that the command offers no route that carries it
// there (`fugaro image build` never gets there either: runImageBuild refuses
// --json for a Cloud Build before this machinery is reached).
func TestUpdateJSONDoesNotReachTheCatalogRebuild(t *testing.T) {
	_, built, opts := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--json")
	if err == nil {
		t.Fatalf("a --json run applied a step no word confirmed (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 || len(*opts) != 0 {
		t.Fatalf("a --json update submitted the catalog rebuild(s) %q, though it reaches no stage a word confirms:\n%s\n%s", *built, out, errOut)
	}
	if all := out + errOut + newestLog(t, "update"); !strings.Contains(all, "not confirmed (--json confirms no step") {
		t.Errorf("the run does not name --json as the reason it stopped before the stages:\n%s", all)
	}
}

// TestUpdateSaysWhyACatalogRebuildDidNotFinish: the rebuild of an entry on an
// older base image that did not finish fails the images step in one line naming
// the entry and carrying what the nested build said — the reason is not only in
// the log. Without it the run ends on a line whose reason the reader has to dig
// out of the log to know what to change.
func TestUpdateSaysWhyACatalogRebuildDidNotFinish(t *testing.T) {
	const reason = "the catalog entry server: line 31 of its Dockerfile asks for a secret"
	_, _, _ = catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())
	catalogRebuild = func(_ *cobra.Command, _ string, _ imageBuildOptions) error {
		return errors.New(reason)
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a run whose rebuild did not finish reported success:\n%s", out)
	}
	want := "server: the rebuild from this release's base image did not finish (" + reason + "); run fugaro update again"
	if all := out + errOut; !strings.Contains(all, want) {
		t.Errorf("the run does not name the entry and its failure in one line:\n%s\nwant %q", all, want)
	}
}

// TestUpdateOffersNoCommandThatWouldRefuse: a rebuild that ends on the entry's
// OWN definition being refused names the refusal and offers no command.
//
// The run has already run the command — `fugaro image build <entry>` IS what
// the stage submits, and the resolve and the validation of the definition are
// its first stage — so a definition it watched refuse is one the person's own
// `fugaro image build server` refuses the same way, on the same bytes at the
// same pinned ref: offering it is handing the reader a step that fails and
// says nothing about the line to change. What the run says instead is the
// refusal's own sentence, which names the line, and the change it asks for;
// the step that remains is the one the refusal's reader takes — change the
// definition, then `fugaro update` again, which is the run this is.
func TestUpdateOffersNoCommandThatWouldRefuse(t *testing.T) {
	const refusal = "the catalog entry server: line 31 of its Dockerfile asks for a secret; a catalog entry carries no secret of its own — the clone step supplies the checkout — so remove it (read from acme/app at legacy)"
	_, _, _ = catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())
	catalogRebuild = func(_ *cobra.Command, entry string, _ imageBuildOptions) error {
		if entry != "server" {
			t.Fatalf("the run rebuilt %q, want the stale entry of this checkout alone", entry)
		}
		return catalog.Refused(errors.New(refusal))
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a run whose entry's definition was refused reported success:\n%s", out)
	}
	if got := ExitCode(err); got != 1 {
		t.Errorf("exit %d, want 1: the entry is still on an older base and the step is the person's:\n%s\n%s", got, out, errOut)
	}
	all := out + errOut
	if !strings.Contains(all, refusal) {
		t.Errorf("the run does not say the refusal %q, so its reader is not told what to change:\n%s", refusal, all)
	}
	for _, unwanted := range []string{
		"image build server",
		"left for you (images, command)",
		"Run each command below",
	} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run offers %q for a definition its own rebuild watched refuse:\n%s", unwanted, all)
		}
	}
}

// TestUpdatePassesOverAnEntryBuiltFromAnotherRepository is the owner's
// 2026-12-05 failure on 0.34.1: once the run reads every enrolled repository
// (I1), an entry whose Dockerfile is another repository's counts as one this
// run may rebuild, but the rebuild is `fugaro image build <entry>` from this
// checkout, which refuses it — and that refusal failed the images stage and
// every stage after it. The entry is passed over with one warning naming why
// and the fix, the entry of this checkout is still rebuilt, and the run goes on.
func TestUpdatePassesOverAnEntryBuiltFromAnotherRepository(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), releaseBehindBuild())
	stubEnrolledRepos(t, func(ctx context.Context, in enrolledIn) ([]repoView, []string) {
		views, patterns := checkoutView(ctx, in)
		if len(views) == 1 && views[0].Read() {
			other := views[0]
			other.Repo, other.Provider = "acme/sandbox", "bitbucket"
			cfg := *other.Cfg
			cfg.Git.Provider = "bitbucket"
			other.Cfg = &cfg
			views = append(views, other)
		}
		return views, patterns
	})
	source := map[string]string{"server": "acme/app", "worker": "acme/sandbox"}
	catalogRebuild = func(_ *cobra.Command, entry string, _ imageBuildOptions) error {
		// The nested build's own guard, as `fugaro image build` runs it from
		// this checkout of acme/app.
		e := config.Entry{Name: entry, Source: config.Source{Kind: config.SourceDockerfile, Repo: source[entry]}}
		if err := catalogBuildEntryGuard(e, "acme/app", false); err != nil {
			return err
		}
		*built = append(*built, entry)
		return nil
	}

	fakeTerminal(t)
	out, errOut, _ := executeStdin(t, "", "update")
	all := out + errOut
	// The stand-in acme/sandbox leaves the secrets stage a step of its own, so
	// the exit code is not this test's: the images stage's own outcome is, and
	// the stages after it running at all.
	for _, unwanted := range []string{"Error:", "Failed in", "left for you (images"} {
		if strings.Contains(all, unwanted) {
			t.Fatalf("an entry built from another repository's Dockerfile stopped the update (%q):\n%s", unwanted, all)
		}
	}
	if !strings.Contains(all, "Rebuilding the run index") {
		t.Errorf("the stages after the images stage did not run:\n%s", all)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want this checkout's entry server", got)
	}
	want := catalogOtherRepoSkip("worker", "acme/sandbox", false)
	if !strings.Contains(all, want) {
		t.Errorf("the run does not pass the entry over in one line:\n%s\nwant %q", all, want)
	}
	// The cap is checked on the longest entry the catalog names, not the
	// fixture's six characters: the entry the task names is what pushed the
	// line over it.
	long := catalogOtherRepoSkip("sandbox-web-gh", "acme/sandbox", false)
	if n := len([]rune(long)); n > 140 {
		t.Errorf("the skip line for sandbox-web-gh is %d characters, want at most 140: %q", n, long)
	}
	if strings.Contains(all, "did not finish") {
		t.Errorf("the run reports the entry it passed over as a failed rebuild:\n%s", all)
	}
}

// TestUpdateRebuildsAStaleCatalogEntryOfACheckoutItIsNotIn is the owner's
// 2026-12-06 failure, one task on: `fugaro update` run from a directory that is
// not the entry's checkout — a scratch directory with no fugaro.yaml, the shape
// Check 180's script runs it in — read the missing file as the nested build's
// own refusal and failed the images stage, and every stage after it, instead of
// rebuilding the entry. The entry's repository is enrolled and readable (the
// list is the project's, R10), and the nested build reads that repository
// itself now (D3811), so the run rebuilds the entry here, reports it rebuilt
// and reaches its later steps.
//
// The rebuild is recorded rather than submitted, as catalogStaleRig's is: a
// hermetic test has no Cloud Build account, and what this test is about is that
// the stage reaches the nested build for an entry of a repository this run is
// not in.
func TestUpdateRebuildsAStaleCatalogEntryOfACheckoutItIsNotIn(t *testing.T) {
	useSelf(t)
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, catalogStaleYAML)
	registerInstallation(t, r.initRig)
	stubCatalogCredential(t)
	stubCatalogProviderState(t, fake.State{Files: map[string]string{
		"images/server.Dockerfile": "FROM example.invalid/base\nRUN true\n",
	}})
	putCatalogRecord(t, mustSlug("github", "acme/app"), "server", releaseBehindBuild())
	// worker is current, so no part of this run is about it.
	putCatalogRecord(t, mustSlug("bitbucket", "acme/sandbox"), "worker", thisReleaseBuild())
	// The enrolled list is the project's own, read from the code host and not
	// from the directory the run is started in (C1, R10): capture the
	// checkout's view before leaving it.
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	view := viewFrom(t, root, "acme/app")
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) {
		return []repoView{view}, nil
	})
	var rebuilt []string
	prev := catalogRebuild
	catalogRebuild = func(_ *cobra.Command, entry string, _ imageBuildOptions) error {
		rebuilt = append(rebuilt, entry)
		return nil
	}
	t.Cleanup(func() { catalogRebuild = prev })
	// The scratch directory a person (or Check 180) runs update from: no
	// fugaro.yaml and no git checkout.
	t.Chdir(t.TempDir())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := out + errOut
	if err != nil {
		t.Fatalf("update run from a directory that is not the stale entry's checkout failed (exit %d):\n%s", ExitCode(err), all)
	}
	if len(rebuilt) != 1 || rebuilt[0] != "server" {
		t.Errorf("the run rebuilt %v, want the one stale entry server: an entry of a repository this run is not in is one the nested build reads for itself now", rebuilt)
	}
	want := "rebuilt 1 catalog image(s) FROM this release's base image: server"
	if !strings.Contains(all, want) {
		t.Errorf("the run does not report the entry it rebuilt:\n%s\nwant %q", all, want)
	}
	if !strings.Contains(all, "Rebuilding the run index") {
		t.Errorf("the stages after the images stage did not run:\n%s", all)
	}
	if strings.Contains(all, "did not finish") {
		t.Errorf("the run reports the entry it rebuilt as a failed rebuild:\n%s", all)
	}
	if skip := catalogOtherRepoSkip("server", "acme/app", false); strings.Contains(all, skip) {
		t.Errorf("the run still passes the entry over as one of another checkout:\n%s\nwant no %q", all, skip)
	}
	for _, unwanted := range []string{"fugaro setup --repo", "this checkout has no fugaro.yaml"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run tells the reader %q:\n%s", unwanted, all)
		}
	}
}

// TestCatalogOtherRepoSkipNamesTheNightlyCheckOnlyWhenItRebuildsTheEntry: the
// nightly check has no trigger for an image the shared registry no longer
// holds, so an entry stale only because the registry was recreated is rebuilt
// by no automatic step and its line names the command, not the nightly check.
func TestCatalogOtherRepoSkipNamesTheNightlyCheckOnlyWhenItRebuildsTheEntry(t *testing.T) {
	baseStale := catalogOtherRepoSkip("worker", "acme/sandbox", false)
	if !strings.Contains(baseStale, "the nightly check rebuilds it") {
		t.Errorf("a base-stale entry's line does not say the nightly check rebuilds it: %q", baseStale)
	}
	recreated := catalogOtherRepoSkip("worker", "acme/sandbox", true)
	if strings.Contains(recreated, "the nightly check rebuilds it") {
		t.Errorf("a registry-recreated entry's line says the nightly check rebuilds it, which has no image-gone trigger: %q", recreated)
	}
	if !strings.Contains(recreated, "image build worker") {
		t.Errorf("a registry-recreated entry's line does not name the command: %q", recreated)
	}
}

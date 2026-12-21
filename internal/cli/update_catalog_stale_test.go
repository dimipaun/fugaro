package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/spf13/cobra"
)

// The gap these tests pin is the one the owner met twice on 2026-11-14, after
// 0.24.0: `fugaro update` said "No changes" and every launch was refused,
// because the images stage pins the base and copies the history image and
// rebuilds nothing FROM the base it recorded. The catalog's entries are the
// images a catalog project's jobs run (D1900), and the stage rebuilds every
// stale one from any machine (D3811), through the nightly check's own
// resubmitter, so no entry is left as a command.
//
// The fixture is the converge rig — a real checkout of acme/app at the release
// behind, the fakes the update's other tests use — with a catalog whose two
// entries are built in two different repositories of the installation:
// `server` in acme/app, the checkout this run is in, and `worker` in
// acme/sandbox, which no checkout here is. Which of the two the run rebuilds
// is what each test varies, and nothing is submitted to a Cloud Build: the
// submission is the resubmitter's own tests' (catalog_check_spec_test.go), and
// what these tests drive is the stage's decision.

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
	base   string
	epoch  int
	age    time.Duration
	commit string // the record's source_commit; empty states none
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
	return catalogStaleRigYAML(t, catalogStaleYAML, server, worker)
}

func catalogStaleRigYAML(t *testing.T, yaml string, server, worker catalogBuild) (*convergeRig, *[]string, *[]imageBuildOptions) {
	t.Helper()
	useSelf(t)
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, yaml)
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

// seedRecordsDir writes every record the rig's fake holds into a directory, so
// a file-backed bucket serves the same bytes the write-dropping fake would
// have: what the migration writes there is one a test can read back, which the
// fake's fresh-per-open bucket never is.
func seedRecordsDir(t *testing.T, dir string) {
	t.Helper()
	b, err := blobx.Open(t.Context(), "file://"+dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	for k, v := range records {
		if _, err := b.Create(t.Context(), k, []byte(v), "application/json"); err != nil {
			t.Fatal(err)
		}
	}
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
		BuiltAt:      at,
		SourceCommit: b.commit,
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

// TestUpdateRebuildsStaleEntriesOfEveryRepository: an installation whose two
// catalog entries are stale — one built in the checkout this run is in, one in
// a repository no checkout here is — reaches this release with `fugaro update`
// alone from any machine: the run rebuilds both through the resubmitter
// (D3811), says so, and leaves no `fugaro image build` command.
//
// This is the owner's 2026-12-08 ruling: a rebuild moves no source — it reads
// the definition the runs bucket holds and the commit the entry's record names
// — so an entry of another repository is rebuilt here and is no longer named as
// a step for a checkout this machine does not have.
func TestUpdateRebuildsStaleEntriesOfEveryRepository(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), releaseBehindBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an entry built in another repository did not reach this release with `fugaro update` alone (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	got := append([]string(nil), *built...)
	sort.Strings(got)
	if strings.Join(got, ",") != "server,worker" {
		t.Errorf("the run rebuilt %q, want both stale entries: the one of this checkout and the one of another repository", got)
	}
	all := out + errOut
	if want := "rebuilt 2 catalog image(s) FROM this release's base image"; !strings.Contains(all, want) {
		t.Errorf("the run does not say it rebuilt both entries:\n%s\nwant %q in it", all, want)
	}
	for _, unwanted := range []string{"fugaro image build", "not covered", "left for you (images"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run leaves %q for an entry it rebuilt:\n%s", unwanted, all)
		}
	}
}

// TestUpdateMovesTheCatalogRecordsToTheProjectsKey: `fugaro update` runs A3's
// migration before it judges any entry (D3812), so the record the release
// behind wrote under a repository's slug is at the project's key by the time
// the images stage reads it — and an installation at the previous release
// reaches this one with `update` alone.
//
// The rig's record bucket drops writes, so this test backs it with a directory
// instead: the migration's write is one the test reads back, and a run that
// stopped calling it — or called it after the stage judged the entries — leaves
// the project's key empty and fails here. The old key stays, because a run in
// flight under the release behind still reads and writes it.
func TestUpdateMovesTheCatalogRecordsToTheProjectsKey(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), releaseBehindBuild())

	dir := t.TempDir()
	seedRecordsDir(t, dir)
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+dir)
	}
	t.Cleanup(func() { openRecordBucket = prev })

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("`fugaro update` failed with records still at the release behind's keys (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	got := append([]string(nil), *built...)
	sort.Strings(got)
	if strings.Join(got, ",") != "server,worker" {
		t.Fatalf("the run rebuilt %q, want both stale entries: the migration does not change what is stale", got)
	}
	b, err := blobx.Open(t.Context(), "file://"+dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	for _, entry := range []string{"server", "worker"} {
		newKey, err := gcp.CatalogRecordKey(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.Read(t.Context(), newKey); err != nil {
			t.Errorf("the record of %s is not at the project's key after `fugaro update`: the images stage's migration did not run before it judged the entry (D3812): %v", entry, err)
		}
	}
	legacy := mustLegacyKey(t, mustSlug("github", "acme/app"), "server")
	if _, _, err := b.Read(t.Context(), legacy); err != nil {
		t.Errorf("the migration removed the old record at %s, which a run in flight still holds: %v", legacy, err)
	}
}

// TestCatalogOutcomeNamesTheNightlyCheckWhenTheGateRefuses: a session the
// managed gate refuses to build in prints one line per stale entry saying the
// nightly check rebuilds it, and no `fugaro image build` command (D3819). The
// stage goes on — the gate's refusal is the rule working, not a build that went
// wrong — so the run ends finished rather than exit 1.
func TestCatalogOutcomeNamesTheNightlyCheckWhenTheGateRefuses(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), releaseBehindBuild())
	catalogRebuild = func(_ *cobra.Command, _ string, _ imageBuildOptions) error {
		return &initflow.AgentError{Marker: "claude"}
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a session the gate refused to build in failed the update (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q in a session the gate refused", *built)
	}
	all := out + errOut
	for _, want := range []string{
		"server: not rebuilt here: the nightly check rebuilds it",
		"worker: not rebuilt here: the nightly check rebuilds it",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the run does not name %q for an entry the gate refused to rebuild:\n%s", want, all)
		}
	}
	if strings.Contains(all, "fugaro image build") {
		t.Errorf("the run offers a command for an entry the gate refused to rebuild:\n%s", all)
	}
}

// TestCatalogOutcomeSplitsTheRefusalByCause: the line an entry goes unbuilt on
// names its real cause (the owner's ruling of 2026-12-09), because the two
// causes have two different remedies. An entry the shared registry no longer
// holds the image of is stale in a way only this stage can see (D3456), so no
// nightly check can rebuild it — a project admin's `fugaro update` is the one
// run that does. An entry stale by its record is the nightly check's own
// trigger (D3444), so `update` names that and nothing else.
//
// The refused rebuilds are the project-admin gate's own error here: which gate
// refused is a different question, and a line that read the gate rather than
// the entry would tell half these readers to wait for a build that never comes.
func TestCatalogOutcomeSplitsTheRefusalByCause(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), releaseBehindBuild())
	reg := newRecreatedRegistry()
	prevReg := catalogRegistry
	catalogRegistry = func() catalogRegistryReader { return reg }
	t.Cleanup(func() { catalogRegistry = prevReg })
	// server's record is current and names an image the registry no longer
	// holds: the recreation. worker's stays the release behind's record, which
	// the nightly check rebuilds.
	putLostImageRecord(t, appSlug, "server", reg)
	catalogRebuild = func(_ *cobra.Command, _ string, _ imageBuildOptions) error {
		return &catalogNotAdminError{cause: errors.New("you hold no project-scope grant")}
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a non-admin's update failed over rebuilds it may not make (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q for a caller the project-admin gate refuses", *built)
	}
	all := out + errOut
	for _, want := range []string{
		"server: not rebuilt here: run fugaro update as a project admin",
		"worker: not rebuilt here: the nightly check rebuilds it",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the run does not name %q for the entry it left unbuilt:\n%s", want, all)
		}
	}
	// Each line names its own cause: a recreated entry was never the nightly
	// check's to rebuild, so it must not be told to wait for one.
	if strings.Contains(all, "server: not rebuilt here: the nightly check rebuilds it") {
		t.Errorf("the run tells the reader a nightly check rebuilds an entry whose image the registry no longer holds:\n%s", all)
	}
	if strings.Contains(all, "fugaro image build") {
		t.Errorf("the run offers a command for an entry the gate refused to rebuild:\n%s", all)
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

// TestUpdateRebuildsAStaleCatalogEntryOfACheckoutItIsNotIn is the owner's
// 2026-12-06 failure, one task on: `fugaro update` run from a directory that is
// not the entry's checkout — a scratch directory with no fugaro.yaml, the shape
// Check 180's script runs it in — read the missing file as the nested build's
// own refusal and failed the images stage, and every stage after it, instead of
// rebuilding the entry. The resubmitter reads the definition the runs bucket
// holds and the commit the entry's record names, opening no checkout at all
// (D3811), so the run rebuilds the entry here, reports it rebuilt and reaches
// its later steps.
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
		t.Errorf("the run rebuilt %v, want the one stale entry server: an entry of a repository this run is not in is one the resubmitter rebuilds from anywhere", rebuilt)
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
	if strings.Contains(all, "fugaro image build") {
		t.Errorf("the run leaves a command for an entry it rebuilt:\n%s", all)
	}
	for _, unwanted := range []string{"fugaro setup --repo", "this checkout has no fugaro.yaml"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run tells the reader %q:\n%s", unwanted, all)
		}
	}
}

// TestUpdateFromAScratchDirectoryLeavesNoCommand is D3811's whole, in the run
// the owner met it in: a scratch directory that is no repository's checkout, a
// stale entry of each of the project's two, and `fugaro update` alone. Both are
// the project's images, and a rebuild reads the definition the runs bucket
// holds and the commit the entry's record names rather than opening any
// checkout (the resubmitter, D3811), so the run rebuilds both from here and
// says so in one line.
//
// The command is what this pins: on 2026-12-08 `update` printed `fugaro image
// build sandbox-web-gh` and `fugaro image build sandbox-web`, one per entry,
// for checkouts the machine did not have. D3819 forbids it — the run rebuilds
// the entry itself or names the nightly check — and a scratch-directory update
// over two repositories' entries is the run that used to print them, so the
// stage's line is read whole here rather than only where the entry is this
// directory's.
func TestUpdateFromAScratchDirectoryLeavesNoCommand(t *testing.T) {
	useSelf(t)
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, catalogStaleYAML)
	registerInstallation(t, r.initRig)
	stubCatalogCredential(t)
	stubCatalogProviderState(t, fake.State{Files: map[string]string{
		"images/server.Dockerfile": "FROM example.invalid/base\nRUN true\n",
		"images/worker.Dockerfile": "FROM example.invalid/base\nRUN true\n",
	}})
	putCatalogRecord(t, mustSlug("github", "acme/app"), "server", releaseBehindBuild())
	putCatalogRecord(t, mustSlug("bitbucket", "acme/sandbox"), "worker", releaseBehindBuild())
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
	// The stage rebuilds the entries four at a time (catalogRebuildAtOnce), so
	// the two calls below arrive at once: the append is guarded as
	// catalogStaleRig's is.
	var mu sync.Mutex
	var rebuilt []string
	prev := catalogRebuild
	catalogRebuild = func(_ *cobra.Command, entry string, _ imageBuildOptions) error {
		mu.Lock()
		defer mu.Unlock()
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
		t.Fatalf("update run from a scratch directory over a catalog of two repositories failed (exit %d):\n%s", ExitCode(err), all)
	}
	got := append([]string(nil), rebuilt...)
	sort.Strings(got)
	if strings.Join(got, ",") != "server,worker" {
		t.Errorf("the run rebuilt %v, want both stale entries: neither is built in a checkout this machine has, and both are the resubmitter's to rebuild from anywhere (D3811)", got)
	}
	if want := "rebuilt 2 catalog image(s) FROM this release's base image"; !strings.Contains(all, want) {
		t.Errorf("the run does not say it rebuilt both entries:\n%s\nwant %q in it", all, want)
	}
	for _, unwanted := range []string{"fugaro image build", "not covered", "left for you (images"} {
		if strings.Contains(all, unwanted) {
			t.Errorf("the run leaves %q for an entry it rebuilt, so a scratch-directory update still hands the person a command (D3819):\n%s", unwanted, all)
		}
	}
}

// TestUpdateCatalogNamesRebuiltCommits: the line naming what the run rebuilt
// carries the commit each entry's last build recorded, short; an entry whose
// record states none is named bare.
func TestUpdateCatalogNamesRebuiltCommits(t *testing.T) {
	server, worker := releaseBehindBuild(), releaseBehindBuild()
	server.commit = "1111111111111111111111111111111111111111"
	_, built, _ := catalogStaleRig(t, server, worker)

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update failed (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 2 {
		t.Fatalf("rebuilt %v, want both entries", *built)
	}
	if want := "rebuilt 2 catalog image(s) FROM this release's base image: server@1111111, worker\n"; !strings.Contains(out, want) {
		t.Errorf("the rebuilt line does not name the recorded commit:\n%s\nwant %q", out, want)
	}
}

// TestUpdateCatalogContextEntryHasNoSha: an entry with a build context is
// rebuilt from a staged tree, so the commit its record holds is not the one
// the rebuild uses and the line names it bare.
func TestUpdateCatalogContextEntryHasNoSha(t *testing.T) {
	const sha = "1111111111111111111111111111111111111111"
	h, _ := newGuardRig(t, "image_catalog:\n  entries:\n    - name: ctx\n      source: { kind: dockerfile, repo: acme/app, path: docker/plain.Dockerfile, context: docker }\n", guardState())
	putGuardRecord(t, "ctx", sha)

	h.s.e.guardCatalogEntries(context.Background())

	if got := h.s.e.catalogBuiltAt["ctx"]; got != "" {
		t.Errorf("the guard recorded %q for an entry with a context", got)
	}
}

// TestUpdateNeverRebuildsAPrebuiltCatalogEntry: an entry that names a prebuilt
// image has a record (its run smokes the reference) but nothing to build, so an
// old-epoch record must not put it in the stale set: the resubmit refuses it
// and the update fails with no rerun that can succeed (0.45.0).
func TestUpdateNeverRebuildsAPrebuiltCatalogEntry(t *testing.T) {
	yaml := catalogStaleYAML + "    - name: base\n      source: { kind: image, image: \"docker.io/library/node:22\" }\n"
	_, built, _ := catalogStaleRigYAML(t, yaml, thisReleaseBuild(), thisReleaseBuild())
	putCatalogRecord(t, mustSlug("github", "acme/app"), "base", releaseBehindBuild())

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update failed (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if len(*built) != 0 {
		t.Errorf("the run rebuilt %q: a prebuilt entry has nothing to build", *built)
	}
}

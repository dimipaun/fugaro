package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// catalogRebuildAtOnce is how many catalog rebuilds this stage runs at a time:
// four, the number D3444 and D3446 set.
const catalogRebuildAtOnce = 4

// A catalog image is stale in one of three ways. Its build record names a base
// image from an earlier release than the base this run would build it FROM
// (catalogBaseBehind, catalogBaseTarget), so the runner it holds is older than
// this launcher's stamp — the 2026-12-04 incident, where a catalog project's
// jobs halted because their image was left FROM the release behind while the
// base's epoch had not moved. Its build record carries another base-image epoch
// (imagecheck.BaseEpoch), or none at all (D3446 as amended by D3468): the image
// was built from base-image files that have changed since, so a run that boots
// it may meet a runner the launcher refuses. Or the shared image registry no
// longer holds the image the record names — the registry was recreated, and its
// images are gone with it (D3456): the entry's image is missing, whatever its
// record says about the base, so the entry is rebuilt here too. The last is why
// the rule is not offline: a record alone cannot say whether its image is still
// there.
//
// A recreated registry is not rebuilt while a run in flight uses one of its
// images (D3456 as re-asked): the rebuild is left to a later update in one
// line, the way a job's removal is (D3450). The catalog image IS the image a
// catalog project's jobs run (D1900), so a run in flight of a repository with
// an entry there is a run using that registry's image.
//
// The rebuild is
// eager — this stage submits it here, in process, through R1's
// catalogResubmitter (D3811), and waits for it. A record stating no epoch is
// release A's own case: every entry an
// earlier release built is rebuilt once, which is D3445's one eager rebuild. A
// build that fails here fails the images step in one line naming the entry —
// it is on a runner the launcher may refuse, so it is never left silently
// behind — and the step that fixes it is the one the run is: `fugaro update`
// again.
//
// One thing is deliberately not a stale input here. Age (D3468): an entry
// whose build is older than config.DefaultMaxAge and is otherwise current is
// merely old, which is the nightly rebuild's work (D3444), so this stage
// neither submits such a build nor waits on one — an entry nobody has rebuilt
// yet on a base this release already pins is the nightly job's, and a step for
// it every update would be a run that never finishes over an image that is
// fine.
//
// A release IS a stale input, and that is the 2026-12-04 fix. The base image
// bakes the Fugaro binary, so a release moves the base's digest even when no
// file under images/ changed, and an entry built FROM the release behind holds
// a runner older than this launcher's stamp. The epoch moves only when
// images/base, images/derived or images/common changes, so it cannot see this
// on its own, and the nightly job rebuilds on age alone (D3444) — a timer a
// project may have paused. So this stage reads the release the record's base
// names and rebuilds the entry when it is older than the base the run would
// build it FROM (catalogBaseBehind): every release reaches a catalog project's
// pinned entries through `fugaro update` and nothing else, while a base the
// operator pointed the kind at (a custom image) is left as it is.
//
// The rebuilds run four at a time (D3444, D3446), each on a command of its
// own. Two things follow from the four that did not from the one, and both
// are named here rather than discovered later: four nested `fugaro image
// build` runs in the same second open the same log file name — report.OpenLog
// is O_EXCL and the name carries the pid and not the entry — so of two builds
// opened in one second the second keeps no log; and each build's own lines
// land in this stage's buffer, which is printed only for a build that failed,
// so a submitted build's Cloud Build log URL is on no line of this run. The
// build itself is untouched by either, and the entry's record and the Cloud
// Build console both carry what the URL carried.
//
// The checkout's own case is the gap `fugaro update` left behind twice on
// 2026-11-14: the images stage pins base_images.base and copies the history
// image, and it rebuilt nothing FROM the base it recorded, while the catalog
// check job builds an entry once a night — so a project whose schedule is
// paused, or whose entry nobody pushed, kept an image built from a release
// whose launches the launcher refuses, and the stage that had just pinned the
// new base said "No changes".
//
// A rebuild is bounded the way `fugaro image build <entry>`'s builds are, by
// the banner, the lease and the managed gate, never by a confirmation of this
// stage's, which a Cloud Build does not ask. Every stale entry is rebuilt here,
// from any machine (D3811): the resubmitter reads the definition the manual
// build copied into the runs bucket and the commit the entry's record names, so
// no entry is another checkout's any more and the stage leaves no command
// behind. An entry the run does not rebuild — a session the managed gate
// refuses, or a caller the project-admin gate refuses — is named in one line
// per entry that gives the real cause: the nightly check for an entry stale by
// its record, an admin's `fugaro update` for one the shared registry no longer
// holds the image of (D3819 as the owner ruled 2026-12-09). The stage never
// prints the command the owner objected to, and it never prints "No changes"
// while an entry is on an older base image. An entry past its rebuild age and
// no further behind is in no set of this stage's at all:
// the entry is current, and a step for it every update would be a run that
// never finishes over an image that is fine.
//
// A rebuild this run submits can also end on the entry's own definition being
// refused — a pinned branch whose Dockerfile mounts a secret, a definition
// over the ceiling — and such an entry is not handed a command: the resubmitter
// reads the definition the runs bucket holds and refuses those bytes itself, so
// the line prints the refusal, which names the line and the change, instead of a
// command that would fail the same way and say nothing (the owner's 0.26.0
// update, where the images step ended on exactly that command).
//
// The epoch and release halves of the rule are offline and record-only: they
// read the epoch and the base the entry's own record carries. An entry with no
// record has never been built — a build that has not happened is not a stale
// image — and the registry half asks
// nothing about such an entry either: a record that names no image is no
// question the registry can answer. The registry read is made for the entries
// whose record is current and, like every read of this stage, a read that did
// not answer is never a rebuild: the entry is left alone.

// catalogStaleEntry is one catalog entry whose recorded build is behind what
// this run would build — an older base-image epoch, none at all, or a base
// image from an earlier release than the run's own (catalogRecordStale) — with
// the repository that build belongs to.
type catalogStaleEntry struct {
	entry config.Entry
	repo  infra.CatalogCheckRepoSpec
	// recreated is set when the shared image registry no longer holds the
	// image the entry's record names (D3456): the entry is stale because the
	// registry was recreated, and not because of the base its record carries.
	// It is what the registry's own recreation is deferred by, and never a
	// stale epoch: that one is rebuilt while any run is in flight.
	recreated bool
}

// catalogStaleSet is what the images stage reads of the installation's
// catalog before it does anything: the stale entries, each with the repository
// whose build account rebuilds it, and why the records could not be read when
// they could not.
//
// There is no "here" split: an entry carries its building repository and
// nothing about where this run stands, and every stale entry is rebuilt here
// from any machine (D3811), so no entry is another checkout's.
type catalogStaleSet struct {
	// entries are the stale entries, in the order their building repositories
	// are named (infra.CatalogRepos: one repository's entries together).
	entries []catalogStaleEntry
	// unread is why no record could be read at all, "" when they were. It is
	// a state of its own: a record nobody read is not a stale image, and it is
	// not a current one either, so the stage says it could not tell rather
	// than claiming either (the layer stage's rule for a bucket it cannot
	// read). It never fails the update.
	unread string
	// notJudged are the entries whose record states no base at all, or one
	// that names no release: nothing places the runner such an image holds, so
	// the entry is neither stale on the floor's account nor refused at launch,
	// and the stage names what it could not judge rather than claiming either
	// (baseReleaseUnknown, D3467). It never fails the update.
	notJudged []string
}

// any reports whether any entry is known to be stale.
func (s catalogStaleSet) any() bool { return len(s.entries) > 0 }

// staleCatalog reads every catalog entry's build record and lists the stale
// ones with their building repository. When migrate is set it first runs A3's
// migration, which moves each entry's record from the per-repository key a
// release behind wrote to the project-wide key this release reads (D3812):
// `fugaro update` runs it before it judges any entry, so an installation
// reaches this release with `update` alone (the HARD RULE). Check and Plan
// read the records and change nothing, so they pass false.
//
// It returns no error: a record the run cannot read is a state the stage
// reports, never a failure — `fugaro update` is the whole upgrade (the HARD
// RULE), and a project whose records are unreadable still has every other stage
// applied.
func (s *imagesStage) staleCatalog(ctx context.Context, migrate bool) catalogStaleSet {
	lc := s.e.lc
	if lc == nil || releaseVersion() == "" || s.only != nil {
		// A development build has no release base for a build to be older
		// than, and a refresh (s.only) is about base kinds alone: its answer
		// about the project's catalog images is the refresh's own steps.
		return catalogStaleSet{}
	}
	cat := lc.ImageCatalogEffective(nil)
	if cat == nil || len(cat.Entries) == 0 {
		return catalogStaleSet{}
	}
	// The assignment the check job is deployed with is what says whose build
	// account an entry's build runs as, so the two can never disagree about
	// it (infra.CatalogRepos). Its error is CatalogBuilds' own reading: a
	// repositories key the URL rules refuse, which localcfg validation has
	// already ruled out.
	repos, err := infra.CatalogRepos(lc)
	if err != nil || len(repos) == 0 {
		return catalogStaleSet{}
	}
	url := recordReadURL(lc)
	if fakeEndpointsOnGS(lc, url) {
		return catalogStaleSet{unread: "the local config's storage endpoint is a fake, so the real bucket is not read"}
	}
	rb, err := openRecordBucket(ctx, url)
	if err != nil {
		return catalogStaleSet{unread: oneLine(err.Error())}
	}
	defer func() { _ = rb.Close() }()
	if migrate {
		if _, err := migrateCatalogRecords(ctx, rb, cat, repos); err != nil {
			// The old key stays readable for one release (A1's fallback), so a
			// migration that could not finish leaves every entry judged as it
			// was rather than failing the update over the move.
			s.e.r.warn(fmt.Sprintf("the catalog records were not moved to the project's key (%s); the old key is still read, so the entries are judged as before", oneLine(err.Error())))
		}
	}
	target := s.catalogBaseTarget()
	var set catalogStaleSet
	for _, rs := range repos {
		for _, name := range rs.Entries {
			e, ok := catalogEntryNamed(cat, name)
			if !ok || e.Source.Kind == config.SourceImage {
				// Its record is the smoke of the reference; nothing builds it.
				continue
			}
			rec, err := catalogEntryRecord(ctx, rb, []string{rs.Slug}, name)
			if err != nil {
				set.unread = oneLine(err.Error())
				continue
			}
			if rec == nil {
				continue
			}
			if baseReleaseUnknown(rec.BaseRef) != "" {
				set.notJudged = append(set.notJudged, pluginwire.Printable(name))
			}
			switch {
			case catalogRecordStale(rec, target):
				set.entries = append(set.entries, catalogStaleEntry{entry: e, repo: rs})
			case catalogImageGone(ctx, rec):
				set.entries = append(set.entries, catalogStaleEntry{entry: e, repo: rs, recreated: true})
			}
		}
	}
	return set
}

// catalogRecordStale reports whether an entry's build record says its image is
// behind the base this run would build it FROM (target): the build ran under an
// older base-image epoch, or states none at all — a record written before the
// field existed, which is stale too (D3445) and is the one eager rebuild such
// an installation takes — or names a base image from an earlier release
// (catalogBaseBehind), which is the 2026-12-04 fix. A record that is missing
// entirely is not stale: a build that has not happened is not a stale image.
//
// Age is left out on purpose. It is the nightly catalog check's trigger
// (D3468): an entry whose only stale input is the date it was built is rebuilt
// there, and this stage neither submits one nor waits on one. And a base that
// names no release is not stale either: nothing places the runner that image
// holds, so this stage neither rebuilds it nor refuses a launch onto it — it
// says so (baseReleaseUnknown), the way every unreadable version is carried
// past.
func catalogRecordStale(rec *imagecheck.CatalogRecordState, target string) bool {
	return rec != nil && (rec.Epoch != imagecheck.BaseEpoch || catalogBaseBehind(rec.BaseRef, target))
}

// catalogBaseBehind reports whether a build record's base image names a release
// older than target, the release of the base this run would build the entry
// FROM (catalogBaseTarget): the entry was built FROM a base the run has moved
// past, so the runner it holds is older than the launcher's stamp and a launch
// onto it can die before its first stage. The release in the record's base is
// what is compared, not the digest: the digest is the base's and not this
// release's, and the release is the half knowable offline, before the pin is
// written. A base naming no release is not judged — unknown is not older
// (baseReleaseUnknown).
func catalogBaseBehind(baseRef, target string) bool {
	rel, ok := releaseOf(baseRef)
	return ok && imagePredates(rel, target)
}

// catalogBaseTarget is the release of the base image this run would build a
// catalog entry FROM: this release's managed pin where the run re-pins the kind
// (an empty or managed base in the config, basePlanItem), and otherwise the
// base the config — or --base-image — already names, which the run leaves
// alone. A record's base is judged against it and never against this binary's
// release directly: a custom base the run never moves is not one a rebuild can
// get ahead of, so an entry built FROM it stays current. A bare releaseVersion()
// comparison would call such an entry stale every time and submit a billable
// build per entry per update that writes the same record.
func (s *imagesStage) catalogBaseTarget() string {
	lc := s.e.lc
	if lc == nil {
		return ""
	}
	for _, v := range s.e.r.o.baseImages {
		if k, img, err := localcfg.ParseBaseImageFlag(v); err == nil && k == config.BaseKind {
			rel, _ := releaseOf(img)
			return rel
		}
	}
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return ""
	}
	if _, pin, err := s.basePinItem(lc, host, config.BaseKind, baseOwner(lc), releaseVersion()); err != nil || !pin {
		rel, _ := releaseOf(lc.BaseImage(config.BaseKind))
		return rel
	}
	return releaseVersion()
}

// catalogRegistryReader is the one read this stage makes of the cloud: whether
// the shared image registry still holds a manifest, which *imagecheck.Registry
// answers with a HEAD of the manifest (the read doctor makes of a lock entry's
// digest). It is an interface so a hermetic test can answer it without a
// registry.
type catalogRegistryReader interface {
	HasManifest(ctx context.Context, ref string) (bool, error)
}

// catalogRegistry is where that read is made: the installation's Artifact
// Registry, with the operator's own ADC. Production leaves it as it is; tests
// point it at a fake.
var catalogRegistry = func() catalogRegistryReader { return &imagecheck.Registry{} }

// catalogImageGone reports whether the shared image registry no longer holds
// the image an entry's build record names: the registry was recreated and the
// entry's image went with it (D3456). It is the second stale input, and it is
// asked only of a record that is current by epoch — an entry already stale
// needs no second reason — and only when the read can be made at all.
//
// The three answers that are NOT "gone" are deliberate. A record naming no
// image, or no digest, is no question a registry can answer (a build that has
// not happened, and the digest-pinned read HasManifest needs). An image that is
// not the shared registry's — a derived image of another registry, which the
// host's own name tells apart — is not this read's. And a read that did not
// answer is not the fact that a manifest is gone (HasManifest's own rule): the
// entry is left alone rather than rebuilt on a guess, which is the direction
// this stage takes for every record it cannot read.
func catalogImageGone(ctx context.Context, rec *imagecheck.CatalogRecordState) bool {
	if rec == nil || rec.Image == "" || !gcp.IsDigest(rec.ImageDigest) {
		return false
	}
	if !strings.Contains(rec.Image, "-docker.pkg.dev/") {
		return false
	}
	ok, err := catalogRegistry().HasManifest(ctx, rec.Image+"@"+rec.ImageDigest)
	return err == nil && !ok
}

// catalogRebuild is the submission of one catalog entry's rebuild, a var
// because a real Cloud Build is not something a test has an account for: the
// stage's decision — which entries it rebuilds, which it names, and that it
// never reports "No changes" while one is behind — is what a test can drive,
// and the submission itself is the resubmitter's own tests'
// (catalog_check_spec_test.go). The stage calls it once per entry, with the
// entry's name.
var catalogRebuild = runCatalogResubmit

// catalogPlanDetail is the catalog half of a plan line: what the run will
// rebuild here and wait for, and whether it could tell at all.
func (s *imagesStage) catalogPlanDetail(ctx context.Context, set catalogStaleSet) string {
	mine := set.entries
	var parts []string
	if len(mine) > 0 {
		parts = append(parts, fmt.Sprintf("rebuilds %d catalog image(s) FROM this release's base image with Cloud Build and waits for it (%s)", len(mine), strings.Join(catalogEntryNames(mine), ", ")))
	}
	if names := catalogRecreatedNames(mine); len(names) > 0 {
		parts = append(parts, fmt.Sprintf("the shared image registry no longer holds %s, so this run rebuilds them whatever their base", strings.Join(names, ", ")))
	}
	if len(set.notJudged) > 0 {
		parts = append(parts, catalogNotJudged(set.notJudged))
	}
	if set.unread != "" {
		parts = append(parts, "the catalog images' build records could not be read ("+set.unread+"), so this run cannot say whether they are on this release's base")
	}
	return strings.Join(parts, "; ")
}

// catalogRecreatedNames is the entries of the set whose image the shared
// registry no longer holds (D3456), as a plan line names them: the ones a plan
// has to say the base has nothing to do with.
func catalogRecreatedNames(entries []catalogStaleEntry) []string {
	var out []string
	for _, se := range entries {
		if se.recreated {
			out = append(out, pluginwire.Printable(se.entry.Name))
		}
	}
	return out
}

// catalogNotJudged is the fact the stage's plan line and its outcome both
// carry: entries whose record does not place the runner their image holds, so
// the floor is not judged for them (baseReleaseUnknown, D3467). It is one
// sentence in two places, so the two can never disagree about what the stage
// left unjudged.
func catalogNotJudged(names []string) string {
	return fmt.Sprintf("%d catalog image(s) are on a base whose release cannot be read (%s), so whether their runner can upgrade itself is not checked", len(names), strings.Join(names, ", "))
}

// reportNotJudged names the entries the floor was not judged for, one line
// each, the way reportCatalogBuilds names the ones this run rebuilt or left:
// the stage's own line is a reason the screen cuts at its first clause
// (report.Short), so a fact carried only there is a fact nobody reading a run
// sees.
func reportNotJudged(w io.Writer, names []string) {
	for _, name := range names {
		fmt.Fprintf(w, "  %s: built FROM a base whose release cannot be read, so whether its runner can upgrade itself is not checked\n", name)
	}
}

// uncertain reports whether the stage has a fact about a catalog it could not
// judge: a record nobody read, or an entry on a base whose release cannot be
// read. Both are reported and neither is work — a stage with one of them has
// nothing to rebuild — so they are counted apart from any().
func (s catalogStaleSet) uncertain() bool { return s.unread != "" || len(s.notJudged) > 0 }

// catalogEntryNames is entries' names as a plan or a line names them.
func catalogEntryNames(entries []catalogStaleEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = pluginwire.Printable(e.entry.Name)
	}
	return out
}

// catalogBuildResult is one entry's rebuild attempt: the error it ended on,
// what its nested run printed, which the stage writes out only for a build
// that failed, and whether another update's build of the entry is what
// rebuilt it (UP2, D3465).
type catalogBuildResult struct {
	err error
	out bytes.Buffer
	// rebuiltElsewhere is set when this run waited on the entry's build lease
	// until the holder's build wrote the entry's record: this run submitted
	// nothing, and the entry is rebuilt.
	rebuiltElsewhere bool
	// head is the branch head the rebuild staged and builds, and info the line
	// for an entry that stayed at its recorded commit (stageCatalogHead).
	head, info string
	// warns are an early build's own warnings, held for the stage that collects
	// it: another stage has the run's output by then (earlyBuild).
	warns []string
}

// catalogLeasePoll is how often a run waiting on another update's lease looks
// again. It is a var so a test does not wait a real interval out.
var catalogLeasePoll = 3 * time.Second

// catalogLeaseLine is how often a run that is still waiting on another
// update's build says so, so a step that takes minutes does not read as hung.
var catalogLeaseLine = time.Minute

// catalogLeaseHolder names this machine in the leases it takes: the host and
// the process, which is what a person reading the bucket wants to see.
func catalogLeaseHolder() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "an unnamed machine"
	}
	return fmt.Sprintf("%s (pid %d)", host, os.Getpid())
}

// openCatalogLeaseBucket opens the bucket the catalog build leases live in:
// the installation's state bucket, the one place in the cloud only operators
// may write (F31), so no job, build or catalog-check account can plant a
// lease that makes an update skip a build it should have submitted. It is nil
// and no error when there is nothing to open — a project that names no state
// bucket, and a machine whose endpoints are fakes, which must not be sent to
// a real bucket (the rule staleCatalog reads records by). Tests replace it.
var openCatalogLeaseBucket = func(ctx context.Context, lc *localcfg.Config) (*blobx.Bucket, error) {
	name := lc.Terraform.StateBucket
	if name == "" || fakeEndpointsOnGS(lc, "gs://"+name) {
		return nil, nil
	}
	return blobx.Open(ctx, "gs://"+name)
}

// catalogLeaseEnv is what a rebuild needs beyond its entry: the store the
// leases are taken in, the bucket the entries' build records are read from —
// the record is how a waiting run sees the holder's build land (below) — and
// the two opened buckets, to close.
type catalogLeaseEnv struct {
	store   imagecheck.LeaseStore
	records *blobx.Bucket
	lease   *blobx.Bucket
}

func (e catalogLeaseEnv) close() {
	if e.lease != nil {
		_ = e.lease.Close()
	}
	if e.records != nil {
		_ = e.records.Close()
	}
}

// catalogLeases opens the leases' store and the records bucket for this
// run's rebuilds, and is empty when this machine takes no lease: no state
// bucket, or a coding agent's session outside a managed gate, which writes
// nothing to the cloud it is not admitted for (the rule every other write
// this run makes follows, writeAdminList's). An empty environment costs the
// lease and nothing else: the rebuilds go on, and the lease is a guard
// against a second build, never a reason this run builds nothing.
func (s *imagesStage) catalogLeases(ctx context.Context) catalogLeaseEnv {
	r := s.e.r
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() {
		return catalogLeaseEnv{}
	}
	b, err := openCatalogLeaseBucket(ctx, s.e.lc)
	if err != nil {
		r.warn(fmt.Sprintf("no catalog build lease (%s), so this run may build an entry another update is building too", oneLine(err.Error())))
		return catalogLeaseEnv{}
	}
	if b == nil {
		return catalogLeaseEnv{}
	}
	env := catalogLeaseEnv{store: b, lease: b}
	if rb, err := openRecordBucket(ctx, recordReadURL(s.e.lc)); err != nil {
		// The record is how a waiting run sees another update's build land.
		// Without it the wait still ends — on the holder's lease going, on
		// its build failing, or on the timeout — so this is said and the
		// rebuilds go on.
		r.warn(fmt.Sprintf("the catalog build records cannot be read (%s), so a run waiting on another update's build of an entry watches its lease alone", oneLine(err.Error())))
	} else {
		env.records = rb
	}
	return env
}

// rebuildCatalog runs the entries' rebuilds, four at a time, and returns one
// result per entry in the entries' order. Each runs in this process the way
// `fugaro image build <entry>` does — the resubmitter reads the definition the
// runs bucket holds and the commit the entry's record names, opening no
// checkout, and the build runs as the project's build identity (D3811); it is
// bounded by its own lease and, in a managed project, the gate's own verdict,
// and the record it writes carries this release's base for the next check to
// read — on a command of its own that shares the run's flags and its input.
// The input is what the managed gate reads a person at a terminal by, so the
// build is judged as it would be on the run's own command.
//
// Every one of them is waited for: an entry is in this set because its image
// is on a base the launcher may refuse, and the run that hands it out before
// the rebuild returned would hand out the image it is replacing (D3446).
//
// Each entry's build is taken under that entry's own lease (UP2, D3465), so
// two of the operator's machines reaching the same project — the case this
// stage cannot see from here, and the one a lock on this machine cannot
// cover — submit one Cloud Build between them rather than two.
//
// --json is NOT handed on, and that is the one flag this call must not carry:
// it becomes the nested build's own Conditions.JSON, which takes the session
// out of judgedHere (PersonAtTheTerminal), and openBuildManaged then returns
// nil — the build would be submitted with no kill-switch read, no project build
// rules and no admission record, under its lease alone, which is the opposite
// of the bound above. `fugaro image build` never gets there because
// runImageBuild refuses --json for a Cloud Build; a caller inside another
// command bypasses that refusal, so it must not create the state the refusal
// exists to prevent. The nested reporter reads the rest of the flags off the
// command itself (reporterFor), so a nested run's own account lands where this
// run's does rather than in the document on stdout.
func (s *imagesStage) rebuildCatalog(ctx context.Context, entries []catalogStaleEntry) []catalogBuildResult {
	r := s.e.r
	res := make([]catalogBuildResult, len(entries))
	subs := s.rebuildCommands(ctx, len(entries), func(i int) *catalogBuildResult { return &res[i] })
	env := s.catalogLeases(ctx)
	defer env.close()
	slots := make(chan struct{}, catalogRebuildAtOnce)
	var wg sync.WaitGroup
	for i, se := range entries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			label := fmt.Sprintf("%d/%d %s", i+1, len(entries), pluginwire.Printable(se.entry.Name))
			fmt.Fprintf(r.w, "  rebuilding %s\n", label)
			start := time.Now()
			s.rebuildCatalogEntry(ctx, subs[i], se, &res[i], env, nil)
			if res[i].err == nil && !res[i].rebuiltElsewhere {
				fmt.Fprintf(r.w, "  %s took %s\n", label, time.Since(start).Round(time.Second))
			}
		}()
	}
	wg.Wait()
	return res
}

// rebuildCommands is the command each of n rebuilds runs on, writing into its
// own result.
func (s *imagesStage) rebuildCommands(ctx context.Context, n int, res func(i int) *catalogBuildResult) []*cobra.Command {
	r := s.e.r
	// Every nested command and its own flag set is built before the first
	// goroutine starts: pflag's AddFlag writes the *Flag it is handed
	// (flag.Name = …), and the flags handed to it here are the run's own, so
	// four AddFlagSet calls at once — or one beside a build already running —
	// is a data race on the command this run is.
	subs := make([]*cobra.Command, n)
	for i := range subs {
		out := &res(i).out
		sub := &cobra.Command{Use: r.cmd.Use}
		sub.Flags().AddFlagSet(r.cmd.Flags())
		sub.SetIn(r.cmd.InOrStdin())
		sub.SetOut(out)
		sub.SetErr(out)
		sub.SetContext(ctx)
		subs[i] = sub
	}
	return subs
}

// rebuildCatalogEntry rebuilds one entry under its build lease (UP2, D3465):
// the lease is taken before the submission, named with the Cloud Build's ID
// once the submission is out, and released only once the build this run
// submitted has ended — failed or not — and never while it runs, so a run
// that exits leaves the lease standing for the next machine to wait out or
// take over rather than leaving an entry nobody may build.
//
// A lease another machine holds does not stop this run: the entry is on a
// base the launcher may refuse, so this run waits for that machine's build —
// saying so, and saying it again while it waits — and builds the entry
// itself when the holder's build ended in a failure or the lease outlived its
// build. It is what a waiting run watches that is the point: the entry's own
// build record, which the holder's build writes, so the wait ends on the
// fact that the entry is rebuilt and not on a claim about it.
func (s *imagesStage) rebuildCatalogEntry(ctx context.Context, sub *cobra.Command, se catalogStaleEntry, res *catalogBuildResult, env catalogLeaseEnv, early *earlyBuild) {
	name := se.entry.Name
	o := imageBuildOptions{cloud: s.e.r.o.cloud}
	o.head = func(ctx context.Context, e config.Entry) catalogHead {
		h, info := s.e.stageCatalogHead(ctx, e)
		res.head, res.info = h.Commit, info
		return h
	}
	if early != nil {
		o.submitted = func(id string) {
			early.id = id
			early.submitted()
		}
	}
	if env.store == nil {
		res.err = catalogRebuild(sub, name, o)
		return
	}
	key, err := imagecheck.LeaseKey(name)
	if err != nil {
		res.err = userErr("%s: %v", pluginwire.Printable(name), err)
		return
	}
	hold, err := imagecheck.TakeLease(ctx, env.store, imagecheck.NewLease(name, catalogLeaseHolder(), time.Now()))
	switch {
	case errors.Is(err, imagecheck.ErrLeaseHeld) && early != nil:
		res.err = errLeftToCollect
		return
	case errors.Is(err, imagecheck.ErrLeaseHeld):
		taken, rebuilt, err := s.waitForCatalogHolder(ctx, env, se, key)
		if err != nil {
			// A lease this run cannot read or write is the lease's failure and
			// not the update's: the build goes on without it, as it does on a
			// machine that has no lease at all.
			s.e.r.warn(fmt.Sprintf("%s: the build lease could not be read (%s); building it without one", pluginwire.Printable(name), oneLine(err.Error())))
			res.err = catalogRebuild(sub, name, o)
			return
		}
		if rebuilt {
			res.rebuiltElsewhere = true
			return
		}
		hold = taken
	case err != nil:
		s.e.r.warn(fmt.Sprintf("%s: no build lease (%s), so another update may build this entry too", pluginwire.Printable(name), oneLine(err.Error())))
		res.err = catalogRebuild(sub, name, o)
		return
	}
	// The build is named in the lease as soon as it is out, so a machine
	// waiting on this entry can tell a build that is running from a lease
	// whose holder is gone (rebuildCatalogEntry's own rule, and the reason the
	// callback is set here and not on the build).
	signal := o.submitted
	o.submitted = func(id string) {
		if signal != nil {
			// Last: the engine is another stage's once an early build signals.
			defer signal(id)
		}
		next, err := hold.NameBuild(ctx, env.store, id)
		if err != nil {
			s.e.r.warn(fmt.Sprintf("%s: the build lease does not name Cloud Build %s (%s): another update may build this entry too", pluginwire.Printable(name), oneLine(id), oneLine(err.Error())))
			return
		}
		hold = next
	}
	res.err = catalogRebuild(sub, name, o)
	// Released only here, once the nested build has returned: this run's own
	// build has ended, and releasing while it ran is a second machine building
	// the same entry beside it.
	if err := imagecheck.ReleaseLease(ctx, env.store, hold); err != nil && !errors.Is(err, imagecheck.ErrLeaseMoved) {
		msg := fmt.Sprintf("%s: the build lease was not released (%s); it expires on its own", pluginwire.Printable(name), oneLine(err.Error()))
		if early != nil {
			res.warns = append(res.warns, msg)
			return
		}
		s.e.r.warn(msg)
	}
}

// waitForCatalogHolder waits for the update that holds the entry's lease. It
// returns rebuilt true when that machine's build wrote the entry's record —
// the entry is rebuilt, and this run submits nothing and leaves it to that
// run, which is the whole point of the lease — and otherwise the lease this
// run may build under, taken over from a holder whose build ended in a
// failure or whose lease outlived its build.
func (s *imagesStage) waitForCatalogHolder(ctx context.Context, env catalogLeaseEnv, se catalogStaleEntry, key string) (imagecheck.Held, bool, error) {
	name := pluginwire.Printable(se.entry.Name)
	w := s.e.r.w
	wait := imagecheck.LeaseWait{}
	since, next := time.Time{}, time.Time{}
	// takeOver takes the lease this run just read, and reports false when
	// another machine got there first: the wait then goes on rather than
	// fighting over it.
	takeOver := func(held imagecheck.Held, now time.Time) (imagecheck.Held, bool, error) {
		taken, err := imagecheck.TakeOverLease(ctx, env.store, imagecheck.NewLease(se.entry.Name, catalogLeaseHolder(), now), held)
		switch {
		case errors.Is(err, imagecheck.ErrLeaseMoved):
			return imagecheck.Held{}, false, nil
		case err != nil:
			return imagecheck.Held{}, false, err
		}
		return taken, true, nil
	}
	for {
		now := time.Now()
		held, ok, err := imagecheck.ReadLease(ctx, env.store, key)
		if err != nil {
			return imagecheck.Held{}, false, err
		}
		// The record the holder's build writes is the fact this wait ends on,
		// and it is read whatever the lease says: a holder that released the
		// lease a moment before is a build that has just landed, and building
		// the entry again on the lease's absence would be the second build the
		// lease exists to prevent. A machine that cannot read the records waits
		// on the lease alone.
		if env.records != nil {
			if rec, err := catalogEntryRecord(ctx, env.records, []string{se.repo.Slug}, se.entry.Name); err == nil && rec != nil && !catalogRecordStale(rec, s.catalogBaseTarget()) {
				return imagecheck.Held{}, true, nil
			}
		}
		if !ok {
			taken, err := imagecheck.TakeLease(ctx, env.store, imagecheck.NewLease(se.entry.Name, catalogLeaseHolder(), now))
			switch {
			case err == nil:
				return taken, false, nil
			case !errors.Is(err, imagecheck.ErrLeaseHeld):
				return imagecheck.Held{}, false, err
			}
		} else {
			wait.Observe(held.Generation, now)
			switch {
			case since.IsZero():
				since, next = now, now.Add(catalogLeaseLine)
				fmt.Fprintf(w, "  %s: another update is building it%s; waiting for that build\n", name, catalogBuildPhrase(held.Lease.BuildID))
			case now.After(next):
				next = now.Add(catalogLeaseLine)
				fmt.Fprintf(w, "  still waiting for another update's build of %s%s\n", name, catalogBuildPhrase(held.Lease.BuildID))
			}
			// A build that ended and left the entry stale may be built again
			// here, and it is Cloud Build's own answer about the build the lease names —
			// never the silence of a holder that is gone, which is what the
			// lease's own timeout is for.
			status := ""
			if held.Lease.BuildID != "" {
				status = s.catalogHolderBuildStatus(ctx, held.Lease.BuildID)
			}
			over := gcp.TerminalStatus(status)
			if status == "SUCCESS" {
				// The build may have written its record since the read above. One
				// still stale is an older release's build, whose update stopped
				// before it released the lease.
				stale := false
				if env.records != nil {
					rec, err := catalogEntryRecord(ctx, env.records, []string{se.repo.Slug}, se.entry.Name)
					if err == nil && rec != nil && !catalogRecordStale(rec, s.catalogBaseTarget()) {
						return imagecheck.Held{}, true, nil
					}
					stale = err == nil
				}
				over = stale
			}
			if over || wait.Expired(now) {
				taken, takenOver, err := takeOver(held, now)
				if err != nil {
					return imagecheck.Held{}, false, err
				}
				if takenOver {
					return taken, false, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return imagecheck.Held{}, false, ctx.Err()
		case <-time.After(catalogLeasePoll):
		}
	}
}

// catalogHolderBuildStatus asks Cloud Build for the status of the build another
// machine's lease names, "" when this machine cannot read it: the wait goes on
// then, and the lease's own timeout is what ends a wait on a machine that is
// gone.
func (s *imagesStage) catalogHolderBuildStatus(ctx context.Context, id string) string {
	b, err := newCloudBuilder(ctx, s.e.lc)
	if err != nil {
		return ""
	}
	status, err := b.Status(ctx, id)
	if err != nil {
		return ""
	}
	return status
}

// catalogBuildPhrase names the build a waited-on lease holds, empty when the
// holder has not submitted yet.
func catalogBuildPhrase(id string) string {
	if id == "" {
		return ""
	}
	return " (Cloud Build " + oneLine(id) + ")"
}

// catalogRunsInFlight is the repositories with a run in flight, read through the
// registry the update door's own count reads (inFlightRegistry), each entry
// stating the repository its run is for. It is how this stage asks D3456's
// question: a catalog image is the image a catalog project's jobs run (D1900),
// so a run of a repository with an entry in the shared registry is a run using
// that registry's image.
//
// A read that failed is silence and defers nothing, which is the direction this
// stage takes for every fact it cannot read: a registry rebuilt over a run this
// read could not see is the run's own execution, and the run holds the image it
// booted either way.
func (e *initEngine) catalogRunsInFlight(ctx context.Context) map[string]bool {
	if e.lc == nil {
		return nil
	}
	_, db, err := budgetDBFor(ctx, e.lc)
	if err != nil {
		return nil
	}
	agents, err := inFlightRegistry(ctx, db, e.lc)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, runs := range agents {
		for _, a := range runs {
			if a.Repo != "" {
				out[a.Repo] = true
			}
		}
	}
	return out
}

// registryRecreation holds back the entries whose registry was recreated while a
// run in flight uses one of its images (D3456 as re-asked): the recreation is
// left to a later update — the D3450 shape — and it is the whole registry that
// waits, because the registry is the thing recreated and one run using one of
// its images is a reason not to take it away.
//
// It returns the entries to rebuild now and whether the recreation was
// deferred. Entries stale by epoch are never held back: their rebuild is VS3b's
// and reaches the next execution, never a run's own.
func (s *imagesStage) registryRecreation(ctx context.Context, eager []catalogStaleEntry) ([]catalogStaleEntry, bool) {
	using := map[string]bool{}
	recreated := false
	for _, se := range eager {
		if !se.recreated {
			continue
		}
		recreated = true
		using[se.repo.Repo] = true
	}
	if !recreated {
		return eager, false
	}
	deferred := false
	for repo := range s.e.catalogRunsInFlight(ctx) {
		if using[repo] {
			deferred = true
			break
		}
	}
	if !deferred {
		return eager, false
	}
	out := make([]catalogStaleEntry, 0, len(eager))
	for _, se := range eager {
		if !se.recreated {
			out = append(out, se)
		}
	}
	return out, true
}

// catalogOutcome is the images stage's catalog half, run once the base these
// builds start FROM is recorded: it rebuilds every stale entry, prints one line
// per entry it could not, and adds the half to the stage's own line.
//
// A "No changes" the ordinary half answered is replaced, never kept beside
// these lines: the stage may not report nothing to do while a catalog image
// of this installation is on an older base.
//
// A rebuild is waited for and its failure fails this stage, in one line naming
// the entry: the image is on a base the launcher may refuse, and the run that
// fixes it is `fugaro update` again — the loop's own fix line, so no second
// step is left saying the same thing.
//
// These rebuilds ask the run's one confirmation nothing, and that is the rule
// and not an omission: a Cloud Build keeps its own bounds (a new file may not
// call init_review.go's run confirmation at all, TestRunConfirmationCallSites),
// and what bounds one is the banner the build prints, the lease it takes and —
// in a managed project — the gate's own verdict, exactly as they bound
// `fugaro image build <entry>` itself. An entry the run does not rebuild — a
// session the managed gate refuses, or a caller the project-admin gate refuses
// (F19) — is named in one line whose words are the entry's real cause
// (catalogSkipLine, D3819 as the owner ruled 2026-12-09), with no command, and
// the stage goes on rather than failing over a build the gate did not admit.
func (s *imagesStage) catalogOutcome(ctx context.Context, set catalogStaleSet, out initflow.Outcome) (initflow.Outcome, error) {
	collected := s.collectEarly()
	set.entries = withoutEntries(set.entries, collected)
	if !set.any() && !set.uncertain() && len(collected) == 0 {
		if lines := s.behindInfo(nil); len(lines) > 0 {
			out.Detail = strings.Join(append([]string{out.Detail}, lines...), "; ")
			out.Detail = strings.TrimPrefix(out.Detail, "; ")
		}
		return out, nil
	}
	w, errw := s.e.r.w, s.e.r.cmd.ErrOrStderr()
	var parts []string
	if out.Changed && out.Detail != "" {
		parts = append(parts, out.Detail)
	}
	var built, byOther, refusedNightly, refusedAdmin []string
	eager, recreationDeferred := s.registryRecreation(ctx, set.entries)
	if recreationDeferred {
		fmt.Fprintf(w, "  the shared image registry is not rebuilt: a run in flight uses its images, and a later update rebuilds it once that run has finished\n")
		parts = append(parts, "the shared image registry is not rebuilt while a run in flight uses its images; a later update rebuilds it")
	}
	covered := map[string]bool{}
	late := s.rebuildCatalog(ctx, eager)
	for i := range late {
		collected = append(collected, catalogBuilt{eager[i], &late[i]})
	}
	for _, b := range collected {
		se, res := b.se, b.res
		// A session the managed gate refused, or a caller the project-admin
		// gate refused, submitted nothing: the entry is not rebuilt here, and
		// one line per entry names who does rebuild it — the nightly check for
		// an entry stale by its record, an admin's `fugaro update` for one the
		// shared registry no longer holds the image of (catalogSkipLine, D3819
		// as the owner ruled 2026-12-09). No command is offered (the thing the
		// owner objected to), and it is never a failure: the gate's refusal is
		// the rule working, not a build that went wrong.
		var refusedAgent *initflow.AgentError
		var refusedNotAdmin *catalogNotAdminError
		if errors.As(res.err, &refusedAgent) || errors.As(res.err, &refusedNotAdmin) {
			name := pluginwire.Printable(se.entry.Name)
			s.e.r.warn(catalogSkipLine(name, se.recreated))
			if se.recreated {
				refusedAdmin = append(refusedAdmin, name)
			} else {
				refusedNightly = append(refusedNightly, name)
			}
			continue
		}
		var throttled *catalogThrottledError
		if errors.As(res.err, &throttled) {
			return initflow.Outcome{}, userErr("%s: %w", pluginwire.Printable(se.entry.Name), throttled)
		}
		if res.err != nil {
			// The nested run's own account is what says why, in as much detail
			// as the build had; the step's line is the one sentence.
			_, _ = errw.Write(res.out.Bytes())
			return initflow.Outcome{}, userErr("%s: the rebuild from this release's base image did not finish (%s); run %s again", pluginwire.Printable(se.entry.Name), oneLine(res.err.Error()), selfCommand()+" update")
		}
		if res.rebuiltElsewhere {
			byOther = append(byOther, pluginwire.Printable(se.entry.Name))
			continue
		}
		name := pluginwire.Printable(se.entry.Name)
		sha := cmp.Or(res.head, s.e.catalogBuiltAt[se.entry.Name])
		if sha != "" {
			name += "@" + shortGitHead(sha)
		}
		built = append(built, name)
		if res.info != "" {
			parts = append(parts, res.info)
		}
		covered[se.entry.Name] = true
	}
	parts = append(parts, s.behindInfo(covered)...)
	parts = append(parts, reportCatalogBuilds(w, built, byOther)...)
	if len(refusedNightly) > 0 {
		parts = append(parts, fmt.Sprintf("%d catalog image(s) not rebuilt here: the nightly check rebuilds them (%s)", len(refusedNightly), strings.Join(refusedNightly, ", ")))
	}
	if len(refusedAdmin) > 0 {
		parts = append(parts, fmt.Sprintf("%d catalog image(s) not rebuilt here: run %s as a project admin (%s)", len(refusedAdmin), selfCommand()+" update", strings.Join(refusedAdmin, ", ")))
	}
	if len(set.notJudged) > 0 {
		reportNotJudged(w, set.notJudged)
		parts = append(parts, catalogNotJudged(set.notJudged))
	}
	if set.unread != "" {
		parts = append(parts, "the catalog images' build records could not be read ("+set.unread+"), so this run cannot say whether they are on this release's base")
	}
	detail := strings.Join(parts, "; ")
	if detail == "" {
		detail = "No changes"
	}
	changed := out.Changed || len(built) > 0 || len(byOther) > 0
	out = initflow.Outcome{Changed: changed, Detail: detail}
	if n := len(built) + len(byOther); n > 0 {
		out.Summary = fmt.Sprintf("%d catalog %s rebuilt", n, plural(n, "image", "images"))
	}
	return out, nil
}

// catalogThrottledError is a rebuild whose source read met Bitbucket's rate
// limit: nothing was submitted.
type catalogThrottledError struct{ t repofiles.Throttled }

func (e *catalogThrottledError) Error() string {
	if e.t.Until.IsZero() {
		return "the Bitbucket token is rate-limited; run " + selfCommand() + " update later"
	}
	return "the Bitbucket token is rate-limited until " + e.t.Until.Local().Format("15:04") + "; then " + selfCommand() + " update"
}

// throttledRebuild is err as a catalog rebuild reports it.
func throttledRebuild(err error) error {
	if t, ok := repofiles.ThrottleOf(err); ok {
		return &catalogThrottledError{t}
	}
	return err
}

// catalogSkipLine is the one line for a stale entry this run did not rebuild,
// naming the real cause: an entry the shared registry no longer holds the image
// of is stale in a way the nightly check cannot see — the registry read is this
// stage's own (D3456) — so only a project admin's `fugaro update` rebuilds it;
// an entry stale by its record is the nightly check's own trigger (D3444). No
// `image build` command is offered — the thing the owner objected to — because
// a session the gate refuses cannot run one either. The owner ruled the split
// on 2026-12-09, and each line names its cause under one line's width.
func catalogSkipLine(entry string, recreated bool) string {
	if recreated {
		return fmt.Sprintf("%s: not rebuilt here: run %s as a project admin", entry, selfCommand()+" update")
	}
	return fmt.Sprintf("%s: not rebuilt here: the nightly check rebuilds it", entry)
}

// reportCatalogBuilds prints what a run's catalog rebuilds came to — the ones
// it rebuilt and waited for, and the ones another update's build rebuilt while
// this run waited on their lease — and returns the parts of the stage's own
// line.
func reportCatalogBuilds(w io.Writer, built, byOther []string) []string {
	var parts []string
	if len(built) > 0 {
		fmt.Fprintf(w, "  rebuilt %d catalog image(s) FROM this release's base image: %s\n", len(built), strings.Join(built, ", "))
		parts = append(parts, fmt.Sprintf("%d catalog image(s) rebuilt FROM this release's base image (%s)", len(built), strings.Join(built, ", ")))
	}
	if len(byOther) > 0 {
		for _, name := range byOther {
			fmt.Fprintf(w, "  %s: rebuilt by another update's build; this run left it to that run\n", name)
		}
		fmt.Fprintf(w, "  rebuilt by another update: %d catalog image(s)\n", len(byOther))
		parts = append(parts, fmt.Sprintf("%d catalog image(s) rebuilt by another update (%s)", len(byOther), strings.Join(byOther, ", ")))
	}
	return parts
}

// catalogImagesStage collects the builds the catalog-submit stage started and
// rebuilds the stale images it left. It comes after the credentials service's
// stage because the build's credential step calls that service, and one a
// release behind cannot read the policy node this release published: a build
// started early waits that out (mintRetrying), one started here never meets it.
// Nothing needs it, so a rebuild that fails stops no other step.
type catalogImagesStage struct{ e *initEngine }

func newCatalogImagesStage(e *initEngine) *catalogImagesStage { return &catalogImagesStage{e: e} }

func (s *catalogImagesStage) Name() string                 { return initflow.CatalogImages }
func (s *catalogImagesStage) SelfConfirming()              {}
func (s *catalogImagesStage) Verify(context.Context) error { return nil }
func (s *catalogImagesStage) Left() initflow.Left {
	return promptLeft(initflow.CatalogImages, "run the command below: it asks you nothing and rebuilds the catalog images from this release's base image", s.e.r.o.doorName())
}

func (s *catalogImagesStage) Check(ctx context.Context) (initflow.Status, error) {
	if early := s.e.earlyEntries(); len(early) > 0 {
		return initflow.Status{State: initflow.Todo, Detail: collectDetail(early)}, nil
	}
	set := s.e.images.staleCatalog(ctx, false)
	switch {
	case set.any() || set.uncertain():
		// An unreadable record is a Todo whose apply only reports it, so the
		// entry names reach the person rather than a cut skip line.
		return initflow.Status{State: initflow.Todo, Detail: s.e.images.catalogPlanDetail(ctx, set)}, nil
	}
	switch due, skips := s.e.images.armDue(ctx); {
	case len(due) > 0 && armHostArch == "arm64":
		return initflow.Status{State: initflow.Todo, Detail: armPlanDetail(due)}, nil
	case len(due) > 0:
		return initflow.Status{State: initflow.Skipped, Detail: armElsewhere(due)}, nil
	case len(skips) > 0:
		return initflow.Status{State: initflow.Skipped, Detail: strings.Join(skips, "; ")}, nil
	}
	return initflow.Status{State: initflow.Skipped, Detail: "no catalog image to rebuild"}, nil
}

func (s *catalogImagesStage) Plan(ctx context.Context, _ initflow.Env) (initflow.Plan, error) {
	if early := s.e.earlyEntries(); len(early) > 0 {
		return initflow.Plan{Detail: collectDetail(early)}, nil
	}
	set := s.e.images.staleCatalog(ctx, false)
	if !set.any() && !set.uncertain() {
		if due, _ := s.e.images.armDue(ctx); len(due) > 0 && armHostArch == "arm64" {
			return initflow.Plan{Detail: armPlanDetail(due)}, nil
		}
		return initflow.Plan{NothingToDo: true, Detail: "No changes"}, nil
	}
	return initflow.Plan{Detail: s.e.images.catalogPlanDetail(ctx, set)}, nil
}

func (s *catalogImagesStage) Apply(ctx context.Context, _ initflow.Env) (initflow.Outcome, error) {
	if err := s.e.newMachineGuard(initflow.CatalogImages); err != nil {
		return initflow.Outcome{}, err
	}
	out, err := s.e.images.catalogOutcome(ctx, s.e.images.staleCatalog(ctx, true), initflow.Outcome{Detail: "No changes"})
	if err != nil {
		return out, err
	}
	// After the rebuilds, so the ARM half is of the build just recorded.
	return s.e.images.armOutcome(ctx, out), nil
}

// behindInfo is the info line of each entry whose branch is past its record
// and whose rebuild this run did not take to the head: what it is built at and
// where its branch is, with no command (D4442).
func (s *imagesStage) behindInfo(covered map[string]bool) []string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(s.e.catalogBehind)) {
		if !covered[name] {
			b := s.e.catalogBehind[name]
			lines = append(lines, headBehindLine(name, b.Built, b.Head))
		}
	}
	return lines
}

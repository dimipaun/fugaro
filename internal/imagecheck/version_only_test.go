package imagecheck

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// A Fugaro-version-only upgrade: the salt a build records no longer covers the
// release (D3468), and an entry is stale by the epoch, which a change to the
// base image's own files moves. The base release a release moves is the
// base-release trigger since the owner's ruling of 2026-12-05 (D3446's
// amendment): an entry the release behind built holds a runner older than the
// launcher's stamp, so it is rebuilt by the nightly check rather than waiting on
// the base's own upgrade. The tests below are the faces of that: the salt's own
// value, the record the release before left, the epoch still firing, the
// base-release trigger firing, and the recomputation that reads that record.
const (
	releaseBefore = "0.30.5"
	releaseNow    = "0.30.6"
)

// releaseBaseRef is a base image a build record names, in the shape the anchor
// check reads one by (internal/cli's baseRefReleaseRE): a release image of the
// installation's base kind, on any host, with the digest it was built at.
func releaseBaseRef(release, digest string) string {
	return "ghcr.io/acme/fugaro-base:v" + release + "@" + digest
}

// versionOnlyRecord is the record the release before left for an entry: its own
// base image at that release, and the salt that release computed, which covers
// the release as well as the template.
func versionOnlyRecord(now time.Time) *CatalogRecordState {
	return &CatalogRecordState{
		Version: CatalogRecordVersion, Entry: "agent",
		DefinitionSHA256: strings.Repeat("a", 64), SourceCommit: "c1",
		TemplateSalt: gcp.TemplateSaltV1(releaseBefore),
		BaseRef:      releaseBaseRef(releaseBefore, digestA), BaseDigest: digestA,
		Epoch: BaseEpoch, BuiltAt: now.Add(-2 * time.Hour),
	}
}

// versionOnlyInputs is what a check of that entry makes now, on the release
// after: a new base release with the digest it was rebuilt at, this binary's
// salt, the epoch the release left alone, and the two releases the caller read —
// the record's own base and the job's base.
func versionOnlyInputs(now time.Time) CatalogInputs {
	in := catalogInputs(now)
	in.Record = versionOnlyRecord(now)
	in.TemplateSalt = gcp.TemplateSalt(releaseNow)
	in.RecordRelease = releaseBefore
	in.BaseRelease = releaseNow
	in.Epoch = BaseEpoch
	in.BaseRef, in.BaseDigest = releaseBaseRef(releaseNow, digestB), digestB
	return in
}

// TestVersionOnlySaltCoversNoRelease: the salt a build records no longer covers
// the fugaro version (D3468). An entry whose record's own base names the same
// release as the job's base, and whose salt matches, fires nothing even though
// the binary's release moved: only the base release of the record, not the
// binary, is what the new trigger compares.
func TestVersionOnlySaltCoversNoRelease(t *testing.T) {
	if a, b := gcp.TemplateSalt(releaseBefore), gcp.TemplateSalt(releaseNow); a != b {
		t.Fatalf("the salt covers the release: %q and %q differ", a, b)
	}
	if s := gcp.TemplateSalt(releaseNow); !strings.HasPrefix(s, "v2:") {
		t.Fatalf("the salt %q carries no v2: prefix, so a reader cannot tell it from the one a release before wrote", s)
	}
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	in := versionOnlyInputs(now)
	in.Record.TemplateSalt = in.TemplateSalt
	in.RecordRelease, in.BaseRelease = releaseNow, releaseNow
	in.Record.BaseRef, in.BaseRef = releaseBaseRef(releaseNow, digestA), releaseBaseRef(releaseNow, digestA)
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an entry on the job's own base release, its salt matching: %s %v", got.Decision, got.Reasons)
	}
}

// TestCatalogBaseReleaseFiresTheNightlyRebuild: the entry the release before
// built is rebuilt now. Its record names the earlier release's base while the
// job would build FROM this release's, so the base-release trigger fires — the
// owner's ruling of 2026-12-05, which reverses the 2026-12-04 amendment's "the
// nightly job is unchanged" for this one trigger. Its template salt still
// matches by recomputation (D3468), so the base release alone is what fires.
func TestCatalogBaseReleaseFiresTheNightlyRebuild(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	in := versionOnlyInputs(now)
	got := DecideCatalog(in)
	if got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonBaseRelease}) {
		t.Fatalf("an entry built FROM the release before's base: %s %v — the nightly check rebuilds it", got.Decision, got.Reasons)
	}
}

// TestEpochStillFires: the base trigger is the epoch (D3446), the number a
// change to the base image's own files moves. An entry whose record states
// another epoch was built from files that have changed since, and one that
// states none is a record written before the field existed: both are stale. A
// new base release, or a base rebuilt at another digest within the same epoch,
// is neither: what moved is the fugaro inside the base, which a job upgrades
// itself (D3445).
func TestEpochStillFires(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	current := func() CatalogInputs {
		in := catalogInputs(now)
		in.Record.TemplateSalt, in.TemplateSalt = gcp.TemplateSalt(releaseNow), gcp.TemplateSalt(releaseNow)
		in.Epoch, in.Record.Epoch = BaseEpoch, BaseEpoch
		return in
	}
	in := current()
	in.Epoch = BaseEpoch + 1
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonBase}) {
		t.Fatalf("a moved epoch: %s %v", got.Decision, got.Reasons)
	}
	in = current()
	in.Record.Epoch = 0
	if got := DecideCatalog(in); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonBase}) {
		t.Fatalf("a record written before the epoch existed: %s %v", got.Decision, got.Reasons)
	}
	in = current()
	in.BaseRef, in.BaseDigest = releaseBaseRef(releaseNow, digestB), digestB
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a new base release within the epoch: %s %v — a rebuilt base is not a rebuild of the entry", got.Decision, got.Reasons)
	}
}

// TestOldSaltRecordFiresNothing: the salt a release before wrote has no prefix
// and covers the fugaro version, so the check can only read it by recomputing it
// from the template this binary embeds and the release the record's own base
// image names. An equal one is the very template the entry was built with, so
// nothing fires; a different one says the template moved, so it does (D1402's
// second half); and a base that names no release this tool wrote cannot be
// recomputed at all, so the entry is rebuilt once — after which its record
// carries the v2 salt and stops. The job's base release is held equal to the
// record's here, so the base-release trigger is left out and the salt alone is
// what the test reads.
func TestOldSaltRecordFiresNothing(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	in := versionOnlyInputs(now)
	in.BaseRelease = releaseBefore
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("the release before's salt, the template unchanged: %s %v", got.Decision, got.Reasons)
	}
	// The same record, of a template that is not the one this binary embeds:
	// the salt that release wrote was computed from another template, so the
	// recomputation differs and the entry is rebuilt.
	older := in
	older.RecordRelease, older.BaseRelease = releaseNow, releaseNow
	if got := DecideCatalog(older); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogTemplate}) {
		t.Fatalf("the release before's salt, the template moved: %s %v", got.Decision, got.Reasons)
	}
	// A base this tool did not write: the release cannot be read off it, so the
	// old salt cannot be recomputed and the entry is rebuilt once.
	unknown := in
	unknown.RecordRelease = ""
	unknown.Record.BaseRef = "docker.io/library/custom:1.0"
	if got := DecideCatalog(unknown); got.Decision != Rebuild || !slices.Equal(got.Reasons, []string{ReasonCatalogTemplate}) {
		t.Fatalf("a record whose base names no release: %s %v", got.Decision, got.Reasons)
	}
}

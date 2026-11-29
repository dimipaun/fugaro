package imagecheck

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// A Fugaro-version-only upgrade rebuilds no catalog image (D3468, F19): the
// salt a build records no longer covers the release, the base a release moves
// fires nothing, and an entry is stale by the epoch, which a change to the base
// image's own files moves. The tests below are the four faces of that: the
// salt's own value, the record the release before left, the epoch still firing,
// and the recomputation that reads that record.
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
// salt, the epoch the release left alone, and the release the caller read off
// the record's own base image.
func versionOnlyInputs(now time.Time) CatalogInputs {
	in := catalogInputs(now)
	in.Record = versionOnlyRecord(now)
	in.TemplateSalt = gcp.TemplateSalt(releaseNow)
	in.RecordRelease = releaseBefore
	in.Epoch = BaseEpoch
	in.BaseRef, in.BaseDigest = releaseBaseRef(releaseNow, digestB), digestB
	return in
}

// TestVersionOnlyFiresNoTrigger: a release that changes nothing else fires no
// catalog trigger. The salt is what a build records and the check compares, and
// it no longer covers the fugaro version (D3468): the release left it alone, so
// an entry built by the same template still matches while the base release, its
// digest and the binary's release all moved.
func TestVersionOnlyFiresNoTrigger(t *testing.T) {
	if a, b := gcp.TemplateSalt(releaseBefore), gcp.TemplateSalt(releaseNow); a != b {
		t.Fatalf("the salt covers the release: %q and %q differ", a, b)
	}
	if s := gcp.TemplateSalt(releaseNow); !strings.HasPrefix(s, "v2:") {
		t.Fatalf("the salt %q carries no v2: prefix, so a reader cannot tell it from the one a release before wrote", s)
	}
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	in := catalogInputs(now)
	in.Record = versionOnlyRecord(now)
	in.Record.TemplateSalt = gcp.TemplateSalt(releaseNow)
	in.RecordRelease = releaseBefore
	in.TemplateSalt = gcp.TemplateSalt(releaseNow)
	in.Epoch = BaseEpoch
	in.BaseRef, in.BaseDigest = releaseBaseRef(releaseNow, digestB), digestB
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("a version-only upgrade: %s %v", got.Decision, got.Reasons)
	}
}

// TestCatalogVersionOnlyNotStale: the entry the release before built is not
// stale. Its record carries that release's salt — the pre-v2 one, which covers
// the release as well as the template — and a version-only upgrade moves the
// base release and its digest, so it is the recomputation from the release the
// record's own base names that leaves the entry alone (D3468).
func TestCatalogVersionOnlyNotStale(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	in := versionOnlyInputs(now)
	got := DecideCatalog(in)
	if got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("an entry the release before built, with the template unchanged: %s %v — a Fugaro release fires no catalog rebuild", got.Decision, got.Reasons)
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
// carries the v2 salt and stops.
func TestOldSaltRecordFiresNothing(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 30, 0, 0, time.UTC)
	in := versionOnlyInputs(now)
	if got := DecideCatalog(in); got.Decision != Skip || len(got.Reasons) != 0 {
		t.Fatalf("the release before's salt, the template unchanged: %s %v", got.Decision, got.Reasons)
	}
	// The same record, of a template that is not the one this binary embeds:
	// the salt that release wrote was computed from another template, so the
	// recomputation differs and the entry is rebuilt.
	older := in
	older.RecordRelease = releaseNow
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

package imagecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

// The decisions of the daily check.
const (
	Rebuild = "rebuild" // a trigger fired: a build is submitted
	Skip    = "skip"    // nothing changed that a build would pick up
	// RebuildFailedLast: a trigger fired, but the last build of these very
	// inputs failed, or ended without clearing the trigger, so it isn't
	// paid for again until something changes.
	RebuildFailedLast = "rebuild-failed-last"
	// CheckFailed: the check itself could not decide.
	CheckFailed = "check-failed"
	// NotInstalled: head's fugaro.yaml and the installed check job
	// disagree about the workflow (fugaro update fixes it).
	NotInstalled = "not-installed"
	// NeedsBuild: the catalog entry has no build record, so nothing has
	// ever built it and there is no commit a rebuild could be pinned to.
	// It is the catalog's counterpart of the workflow check's
	// paused-until-a-record rule: the schedule stays paused until every
	// entry has one, and a run that finds one missing says so without
	// alarming — fugaro image build <entry>, from the entry's
	// repository's checkout, builds it once and the schedule takes it
	// from there. Only the catalog check job decides it: a workflow's job
	// clones, so it always has the commit a first build needs.
	NeedsBuild = "needs-build"
)

// The reasons a decision records. The triggers come first, in the order
// they are evaluated; the rest are notes that never rebuild alone.
const (
	ReasonForce           = "force"
	ReasonNoRecord        = "no-record"
	ReasonImageConfig     = "image-config"
	ReasonLockfiles       = "lockfiles"
	ReasonBase            = "base"
	ReasonBaseRelease     = "base-release"
	ReasonPaths           = "paths"
	ReasonMaxAge          = "max-age"
	ReasonBuiltCommitGone = "built-commit-gone"
	ReasonLatestDrift     = "latest-drift"

	// ReasonBaseUnknown: the base image's digest couldn't be read, so the
	// base trigger was skipped.
	ReasonBaseUnknown = "base-unknown"
	// ReasonLatestUnknown: the image's latest digest couldn't be read, so
	// the latest-drift trigger was skipped.
	ReasonLatestUnknown = "latest-unknown"
	// ReasonBuildRunning: the last build of these inputs hasn't finished.
	ReasonBuildRunning = "build-running"
	// ReasonLastBuildIneffective: the last build of these inputs ended
	// without failing, but didn't clear the trigger.
	ReasonLastBuildIneffective = "last-build-ineffective"
)

// FailedBuild reports whether a Cloud Build status is a failure the check
// backs off from: the build ran and did not succeed. A cancelled or
// expired build is not one: somebody stopped it, it didn't fail.
func FailedBuild(status string) bool {
	return status == "FAILURE" || status == "TIMEOUT" || status == "INTERNAL_ERROR"
}

// RunningBuild reports whether a Cloud Build status is not final yet.
func RunningBuild(status string) bool {
	return status == "PENDING" || status == "QUEUED" || status == "WORKING"
}

// FinalBuild reports whether a Cloud Build status can no longer change.
func FinalBuild(status string) bool {
	return FailedBuild(status) || status == "SUCCESS" || status == "CANCELLED" || status == "EXPIRED"
}

// InputsFingerprint is what a build would be built from: the back-off
// compares it with the one the last failed build ran with.
type InputsFingerprint struct {
	SourceCommit    string            `json:"source_commit"`
	ImageConfigHash string            `json:"image_config_hash"`
	KeyFiles        map[string]string `json:"key_files"`
	BaseDigest      string            `json:"base_digest"`
}

// Equal reports whether f and o are the same inputs.
func (f InputsFingerprint) Equal(o InputsFingerprint) bool {
	return f.SourceCommit == o.SourceCommit && f.ImageConfigHash == o.ImageConfigHash &&
		f.BaseDigest == o.BaseDigest && maps.Equal(f.KeyFiles, o.KeyFiles)
}

// Inputs are what one workflow's decision is made from.
type Inputs struct {
	// Config is head's fugaro.yaml, and Workflow the workflow decided.
	Config   *config.Config
	Workflow string
	// Record is the workflow's image.json; nil when there is none.
	Record *Record
	// LastCheck is the previous check.json; nil when there is none.
	LastCheck *CheckState
	// LastBuildStatus is the Cloud Build status of LastCheck's build.
	LastBuildStatus string
	// Head is the base branch's head commit, and Tree its tree.
	Head string
	Tree Tree
	// BuiltCommitReachable: the record's commit is an ancestor of Head.
	BuiltCommitReachable bool
	// Changed reports whether a file matching one of globs changed
	// between the commits from and to, and which.
	Changed func(from, to string, globs []string) (bool, []string, error)
	// BaseRef is the base image the build would be given, and BaseDigest
	// its current digest ("" when it couldn't be read).
	BaseRef, BaseDigest string
	// LatestDigest is the digest the image's latest tag points at (""
	// when unknown); LatestMissing means the tag doesn't exist.
	LatestDigest  string
	LatestMissing bool
	// TemplateSalt is gcp.TemplateSalt of the build a rebuild would run;
	// "" leaves the salt out of the image-config trigger.
	TemplateSalt string
	Now          time.Time
	// Rebuild is the workflow's rebuild: block, with defaults filled in.
	Rebuild config.Rebuild
	Force   bool
}

// Decision is one workflow's decision.
type Decision struct {
	Workflow string   `json:"workflow"`
	Decision string   `json:"decision"`
	Reasons  []string `json:"reasons"`
	// Error is why the check failed (CheckFailed only).
	Error string `json:"error,omitempty"`
	// Inputs are what a build submitted now would be built from.
	Inputs InputsFingerprint `json:"inputs"`
}

// Decide evaluates the workflow's rebuild triggers, in order, recording
// every one that fires, and then the back-off, unless forced: a rebuild
// whose inputs are those the last build ran with is RebuildFailedLast when
// that build ended (failed, or finished without clearing the trigger), and
// Skip while it is still running. It makes no calls: the caller reads everything first.
func Decide(_ context.Context, in Inputs) Decision {
	d := Decision{Workflow: in.Workflow, Decision: Skip}
	failed := func(err error) Decision {
		d.Decision, d.Reasons, d.Error = CheckFailed, nil, err.Error()
		return d
	}
	if in.Config == nil || in.Tree == nil {
		return failed(errors.New("the check has no fugaro.yaml or tree to evaluate"))
	}
	keys, err := KeyFiles(in.Config, in.Workflow, in.Tree)
	if err != nil {
		return failed(err)
	}
	hash, err := ImageConfigHash(in.Config, in.Workflow, in.Tree)
	if err != nil {
		return failed(err)
	}
	d.Inputs = InputsFingerprint{SourceCommit: in.Head, ImageConfigHash: hash, KeyFiles: keys, BaseDigest: in.BaseDigest}

	fired, notes, err := triggers(in, d.Inputs)
	if err != nil {
		return failed(err)
	}
	d.Reasons = append(fired, notes...)
	if len(fired) == 0 {
		return d
	}
	d.Decision = Rebuild
	if in.Force || in.LastCheck == nil || in.LastCheck.BuildID == "" || in.LastCheck.BuildInputs == nil {
		return d
	}
	last := *in.LastCheck.BuildInputs
	cur := d.Inputs
	// A base digest that couldn't be read tonight is no change: otherwise
	// a registry hiccup would resubmit a build known to fail.
	if cur.BaseDigest == "" {
		cur.BaseDigest = last.BaseDigest
	}
	if !last.Equal(cur) {
		return d
	}
	if dec, reason, ok := backOffDecision(in.LastBuildStatus); ok {
		d.Decision = dec
		if reason != "" {
			d.Reasons = append(d.Reasons, reason)
		}
	}
	return d
}

// backOffDecision is the back-off a check applies once a trigger has fired
// and the last build of these very inputs is known: the workflow check's
// tail, and the catalog check's (DecideCatalog), so an entry is backed off
// from the same way a workflow is. It answers the decision to use instead of
// the rebuild, the note to record beside it ("" for none), and whether it
// applies at all — false leaves the rebuild standing, which is also the
// answer for a build status that is neither running, failed nor final.
func backOffDecision(status string) (decision, reason string, ok bool) {
	switch {
	case RunningBuild(status):
		return Skip, ReasonBuildRunning, true
	case FailedBuild(status):
		return RebuildFailedLast, "", true
	case FinalBuild(status):
		// It ended without failing, yet a trigger still fires: it didn't
		// clear it (a gate that kept a newer record after a force-push to
		// an older commit, say). Another build of the same inputs would do
		// the same, every night: a human is needed.
		return RebuildFailedLast, ReasonLastBuildIneffective, true
	}
	return "", "", false
}

// ReasonCatalogDefinition is the catalog trigger: the definition a catalog
// image was built from is not the one in the runs bucket now. A catalog
// entry belongs to no repository — there are no commits of its own to watch
// — so the copied definition's sha256 is what says the image is stale, and
// this trigger, with the max-age one, is what lets an entry be rebuilt when
// nothing else about it moved (F4).
const ReasonCatalogDefinition = "catalog-definition"

// ReasonCatalogContext is the catalog trigger for a moved build context: the
// digest the copy staged beside the Dockerfile is not the one the entry's last
// build recorded. It is a reason of its own rather than part of
// ReasonCatalogDefinition's, which means the copied definition's bytes changed:
// the context is a second input, and a night when both moved records both, so
// an operator reading the decisions can tell a Dockerfile edit from a
// repository edit (D1402). The whole context tree is the trigger — a change
// anywhere under it moves the digest — and there is no narrower path list
// (F18, D1401).
const ReasonCatalogContext = "catalog-context"

// ReasonCatalogTemplate is the catalog trigger for a changed build template:
// the template the entry's last build ran is not the one a rebuild would run
// now. It is the catalog's own half of the workflow check's image-config
// trigger, whose salt covers the embedded build template and the fugaro
// version: without it a release that adds a build step changes how every
// catalog image is built and rebuilds no entry at all, because the copied
// definition and the context it builds are the same bytes (F33, D1402).
const ReasonCatalogTemplate = "catalog-template"

// ReasonDownloads is the catalog trigger for changed downloads: the digest of
// the external files the entry lists is not the one its last build recorded
// (R6).
const ReasonDownloads = "downloads"

// CatalogRecordState is one catalog entry's build record, as
// internal/backend/gcp's record step writes it (gcp.CatalogLegacyRecordKey,
// the per-repository key, until D3812's build task writes the project's own,
// gcp.CatalogRecordKey) and this check reads it: which copy the build read
// (the sha256 of the bytes it built, the object's generation and the commit
// PIC3's copy took it from), the base it was built FROM and the image it
// produced. Its field names are the record's JSON keys, and the ones whose
// meaning matches a workflow Record's are spelled the same.
type CatalogRecordState struct {
	Version int    `json:"version"`
	Entry   string `json:"entry"`
	// SourceCommit is the commit the copy took the Dockerfile from;
	// ContextCommit and ContextSHA256 are the build context's own identity —
	// the commit the entry's repository was checked out at and the sha256 of
	// the tree — and both are "" for an entry that names no build context.
	// They are new fields rather than a reuse of source_commit (D1400): a
	// reader that knows that field already would read a context's commit as
	// the commit the definition came from.
	SourceCommit         string `json:"source_commit"`
	ContextCommit        string `json:"context_commit"`
	ContextSHA256        string `json:"context_sha256"`
	DefinitionGeneration int64  `json:"definition_generation"`
	DefinitionSHA256     string `json:"definition_sha256"`
	// TemplateSalt is gcp.TemplateSalt of the binary that submitted the build
	// — the digest of the embedded build template, which is how the engine
	// builds a catalog image rather than what the entry holds. The check
	// compares it with its own, so a change to the template reaches the
	// entries built by the release behind (F33, D1402). It is "" on a record
	// whose build stated none. A salt with no v2: prefix is one a release
	// before D3468 wrote, which covers the fugaro version as well: it matches
	// only when it equals TemplateSaltV1 of the template this binary embeds
	// and the release the record's own base image names.
	TemplateSalt string `json:"template_salt"`
	// Epoch is the base-image epoch (BaseEpoch) the build ran under, as the
	// binary that submitted it stated it: an entry whose record carries
	// another epoch was built from base image files that have changed since,
	// and is stale (D3446). It is 0 on a record written before the field
	// existed — no epoch stated, which is stale too (D3445).
	Epoch       int       `json:"epoch"`
	BaseRef     string    `json:"base_ref"`
	BaseDigest  string    `json:"base_digest"`
	Image       string    `json:"image"`
	ContentTag  string    `json:"content_tag"`
	ImageDigest string    `json:"image_digest"`
	BuildID     string    `json:"build_id"`
	BuiltAt     time.Time `json:"built_at"`
	// DownloadsSHA256 is gcp.DownloadsSHA256 of the downloads the build read. A
	// record written before the field reads "", which is what an entry with no
	// downloads states, so that entry stays fresh (R6).
	DownloadsSHA256 string `json:"downloads_sha256"`
}

// CatalogRecordVersion is the CatalogRecordState schema version the catalog
// build's record step writes.
const CatalogRecordVersion = 1

// ParseCatalogRecordState decodes an entry's record, the way ParseRecord
// decodes a workflow's. Unknown fields are ignored, and a version this
// package does not know is an error rather than a record with a field
// missing: the check reads the definition's sha256 and the commit a rebuild
// is pinned to off it, and both must be there.
func ParseCatalogRecordState(data []byte) (*CatalogRecordState, error) {
	var s CatalogRecordState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("the catalog record: %w", err)
	}
	if s.Version != CatalogRecordVersion {
		return nil, fmt.Errorf("the catalog record has version %d, which this fugaro does not know (it reads version %d)", s.Version, CatalogRecordVersion)
	}
	return &s, nil
}

// CatalogInputs are what one entry's decision is made from.
type CatalogInputs struct {
	// Entry is the entry's name and Record its last build, nil when there
	// is none.
	Entry  string
	Record *CatalogRecordState
	// LastCheck is the entry's previous check.json (CatalogCheckKey); nil
	// when there is none, and LastBuildStatus the Cloud Build status of
	// LastCheck's build.
	LastCheck       *CatalogCheckState
	LastBuildStatus string
	// DefinitionSHA256 is the sha256 of the definition in the runs bucket
	// now: config.CatalogDockerfileKey's object, as the caller read it.
	DefinitionSHA256 string
	// ContextSHA256 is the digest of the build context the entry names, as the
	// copy staged it (config.CatalogContextHashKey): the caller reads it from
	// the bucket, never from the repository, so the check sees that a context
	// moved without holding a git credential (D1401). It is "" for an entry
	// that names no context, and a record that predates the entry's context
	// carries "" too, which is not the same as an unchanged one: the entry is
	// rebuilt once and records it.
	ContextSHA256 string
	// DownloadsSHA256 is gcp.DownloadsSHA256 of the downloads the entry lists
	// now, "" for none.
	DownloadsSHA256 string
	// TemplateSalt is gcp.TemplateSalt of the build a rebuild would run — the
	// caller's own binary. "" leaves the template out of the trigger, which is
	// what a caller that knows no template states, the way the workflow
	// check's TemplateSalt does.
	TemplateSalt string
	// RecordRelease is the fugaro release the record's own base image names
	// (Record.BaseRef), read by the caller, and "" when that base names no
	// release of ours. It is what a record's unprefixed TemplateSalt is
	// recomputed from: the binary that wrote it covered its own release, so
	// the release is the only way to tell a template change from a release
	// that moved (D3468).
	RecordRelease string
	// Epoch is the base-image epoch this binary builds under (BaseEpoch), and
	// the base trigger is that number against the record's: an entry built
	// from other base image files is stale. The same epoch rebuilt at another
	// digest is not (D3445, D3446); a new base release is BaseRelease's
	// trigger, not this one.
	Epoch int
	// BaseRelease is the fugaro release the base a rebuild would be built FROM
	// names, read by the caller off the job's own base image, and when that
	// base names no release of ours it is a value RecordRelease cannot predate
	// (it is empty, or not a release). A record built FROM an earlier
	// release's base states a release in RecordRelease that predates it, and
	// that is the trigger: a release moves the base image even when no file
	// under images/ changed, so an entry the release behind built holds a
	// runner older than the launcher's stamp and a run on it can halt at the
	// identity claim (the 2026-12-04 incident). A record that does not predate
	// it leaves the trigger out: a newer record is not rebuilt FROM the older
	// base, and unknown is not older, so a custom base is left as it is
	// (D3467).
	BaseRelease string
	// BaseRef is the base the entry would be built FROM and BaseDigest its
	// current digest ("" when it couldn't be read). Neither fires the base
	// trigger — the epoch does (D3446) — and both are recorded with the
	// decision, so a rebuild that was backed off is submitted again once the
	// base's digest moves again.
	BaseRef, BaseDigest string
	// Lockfiles reports that the dependency files of the baked repository
	// the entry was built from moved since the record's commit, which the
	// caller decides from its tree (imagecheck.KeyFiles), the way the
	// workflow check's lockfiles trigger does. It is false for an entry
	// that bakes no repository.
	Lockfiles bool
	// MaxAge is the entry's rebuild.max_age; 0 is off.
	MaxAge time.Duration
	Now    time.Time
	Force  bool
}

// CatalogInputsFingerprint is what a catalog build would be built from, the
// back-off compares it with the one the last build ran with, and the check
// state holds it. It is InputsFingerprint's counterpart for an entry, which
// has no commit, no image-config hash and no lockfile blobs of its own: the
// definition the build would read stands where a workflow's image config
// does.
type CatalogInputsFingerprint struct {
	DefinitionSHA256 string `json:"definition_sha256"`
	// ContextSHA256 is the context's own identity, so the back-off tells one
	// build's inputs from another's: a failed build of one context is not the
	// failure of a build of another, and a context that moved and moved back
	// is the inputs the last build already ran with.
	ContextSHA256 string `json:"context_sha256,omitempty"`
	// TemplateSalt is the template the build would run, for the same reason:
	// a failed build of the old template is not the failure of a build of the
	// new one, and a template that moved and moved back is the inputs the last
	// build already ran with.
	TemplateSalt string `json:"template_salt,omitempty"`
	// DownloadsSHA256 is the downloads the build would read, so a
	// downloads-only change after a failed build is retried; omitted when empty
	// so a check.json written before it stays equal for an entry with none.
	DownloadsSHA256 string `json:"downloads_sha256,omitempty"`
	BaseRef         string `json:"base_ref"`
	BaseDigest      string `json:"base_digest"`
	Lockfiles       bool   `json:"lockfiles,omitempty"`
}

// Equal reports whether f and o are the same inputs.
func (f CatalogInputsFingerprint) Equal(o CatalogInputsFingerprint) bool { return f == o }

// CatalogDecision is one entry's decision: Decision's shape under the
// entry's name, since an entry has no workflow.
type CatalogDecision struct {
	Entry    string   `json:"entry"`
	Decision string   `json:"decision"`
	Reasons  []string `json:"reasons"`
	// Error is why the check failed (CheckFailed only).
	Error string `json:"error,omitempty"`
	// Inputs are what a build submitted now would be built from.
	Inputs CatalogInputsFingerprint `json:"inputs"`
}

// DecideCatalog evaluates one catalog entry's triggers, in the order the
// workflow check evaluates them: force, the definition the last build read,
// the build context it read, its downloads, the template the build would run,
// the base image's epoch, the record's base release against the base a rebuild would use, the
// baked repository's dependency files, then the image's age. Every
// trigger that fires is recorded, and the reasons keep that order, so a night
// when both the definition and the epoch moved records catalog-definition
// before base. It makes no calls: the caller reads everything first.
//
// An entry is backed off exactly as a workflow is (backOffDecision): when a
// trigger fires and the last build of these very inputs is known, a build
// still running leaves it a skip, and one that failed — or that ended without
// clearing the trigger — leaves it rebuild-failed-last, so a definition that
// cannot build is not paid for every night. The caller reads the entry's
// check.json (CatalogCheckKey) and its build's status for that, the way the
// workflow check reads builds/<slug>/<workflow>/check.json.
func DecideCatalog(in CatalogInputs) CatalogDecision {
	d := CatalogDecision{Entry: in.Entry, Decision: Skip}
	d.Inputs = CatalogInputsFingerprint{
		DefinitionSHA256: in.DefinitionSHA256, ContextSHA256: in.ContextSHA256,
		DownloadsSHA256: in.DownloadsSHA256, TemplateSalt: in.TemplateSalt,
		BaseRef: in.BaseRef, BaseDigest: in.BaseDigest, Lockfiles: in.Lockfiles,
	}
	var fired, notes []string
	if in.Force {
		fired = append(fired, ReasonForce)
	}
	rec := in.Record
	if rec == nil {
		// Nothing to compare with and nothing to age: the image has to be
		// built (or, on a forced run, rebuilt) before there is anything to
		// decide about.
		fired = append(fired, ReasonNoRecord)
	} else {
		if in.DefinitionSHA256 != rec.DefinitionSHA256 {
			fired = append(fired, ReasonCatalogDefinition)
		}
		if in.ContextSHA256 != rec.ContextSHA256 {
			fired = append(fired, ReasonCatalogContext)
		}
		if in.DownloadsSHA256 != rec.DownloadsSHA256 {
			fired = append(fired, ReasonDownloads)
		}
		// The salt is left out when the caller states none, so a caller that
		// knows no template never fires this trigger on a record it cannot
		// compare with (the workflow check's own rule). A salt the record's own
		// release wrote is read by recomputing it: the fugaro version was in it
		// then, and that release is the only one it can have covered (D3468).
		if in.TemplateSalt != "" && !in.saltMatches(rec) {
			fired = append(fired, ReasonCatalogTemplate)
		}
		if in.Epoch != rec.Epoch {
			fired = append(fired, ReasonBase)
		}
		// The record's own base release against the base a rebuild would be
		// built FROM: only a record that predates it is rebuilt, and either
		// value not being a release of ours leaves the trigger out, so a
		// custom base is never rebuilt and an unreadable one is carried past
		// (unknown is not older). A record NEWER than the job's base is not
		// rebuilt: a build FROM the older base would put back the very runner
		// older than this launcher that the trigger exists to replace (a
		// partial update, a build from a newer CLI).
		if releaseOlder(in.RecordRelease, in.BaseRelease) {
			fired = append(fired, ReasonBaseRelease)
		}
		if in.Lockfiles {
			fired = append(fired, ReasonLockfiles)
		}
		if age := in.MaxAge; age > 0 && in.Now.Sub(rec.BuiltAt) > age {
			fired = append(fired, ReasonMaxAge)
		}
	}
	d.Reasons = append(fired, notes...)
	if len(fired) == 0 {
		return d
	}
	d.Decision = Rebuild
	if in.Force || in.LastCheck == nil || in.LastCheck.BuildID == "" || in.LastCheck.BuildInputs == nil {
		return d
	}
	last := *in.LastCheck.BuildInputs
	cur := d.Inputs
	if cur.BaseDigest == "" {
		cur.BaseDigest = last.BaseDigest
	}
	if !last.Equal(cur) {
		return d
	}
	if dec, reason, ok := backOffDecision(in.LastBuildStatus); ok {
		d.Decision = dec
		if reason != "" {
			d.Reasons = append(d.Reasons, reason)
		}
	}
	return d
}

// saltMatches reports whether the record's template salt is the one this build
// would run. The salt of a record written since D3468 is this binary's own — a
// digest of the template, prefixed — and is compared with it as it stands. The
// one a release before wrote carries no prefix and covers the fugaro version as
// well, so it can only be recomputed: from the template this binary embeds and
// the release the record's own base names (D3468). A record that states no
// salt, and one whose release the caller could not read, never match: the entry
// is rebuilt once, and the record that build writes then carries a salt this
// check can read.
func (in CatalogInputs) saltMatches(rec *CatalogRecordState) bool {
	if strings.HasPrefix(rec.TemplateSalt, gcp.TemplateSaltV2Prefix) {
		return in.TemplateSalt == rec.TemplateSalt
	}
	if rec.TemplateSalt == "" || in.RecordRelease == "" {
		return false
	}
	return rec.TemplateSalt == gcp.TemplateSaltV1(in.RecordRelease)
}

// releaseOlder reports whether release a predates release b, both the X.Y.Z
// form releaseOf reads off a base image. A value that is not that form is not
// judged: it neither predates the other nor is predated by it, so the
// base-release trigger is left out (unknown is not older).
func releaseOlder(a, b string) bool {
	an, aok := releaseNumbers(a)
	bn, bok := releaseNumbers(b)
	if !aok || !bok {
		return false
	}
	return slices.Compare(an[:], bn[:]) < 0
}

// releaseNumbers parses the X.Y.Z release releaseOf reads off a base image,
// and whether the value is that form at all: a dev build, a hand-pushed image
// or one mirrored without a release tag does not parse and is never judged.
func releaseNumbers(v string) ([3]int, bool) {
	var n [3]int
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return n, false
	}
	for i, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil {
			return n, false
		}
		n[i] = x
	}
	return n, true
}

// CatalogCheckKey is where one catalog entry's check state is written: under
// the repository whose build account the entry is built as, so the same
// builds/<slug>/ grant the build account already holds covers it. It is not
// beside the build record, whose key is the project's (gcp.CatalogRecordKey,
// D3812) and not a repository's. It makes no calls, and takes the slug and
// entry gcp.CatalogLegacyRecordKey validated.
func CatalogCheckKey(slug, entry string) string {
	return "builds/" + slug + "/catalog/" + entry + "/check.json"
}

// CatalogCheckVersion is the CatalogCheckState schema version this package
// writes.
const CatalogCheckVersion = 1

// CatalogCheckState is the last check of one catalog entry, as the catalog
// check job writes it to CatalogCheckKey: CheckState's fields under the
// entry's own inputs, since an entry has no workflow. It is what the entry's
// back-off is read from, and it is kept beside the record rather than in it:
// the build's record step writes on success alone, so a failed build leaves
// no record and this state is the only trace that says one was tried.
type CatalogCheckState struct {
	Version   int       `json:"version"`
	CheckedAt time.Time `json:"checked_at"`
	Decision  string    `json:"decision"`
	Reasons   []string  `json:"reasons"`
	Error     string    `json:"error,omitempty"`
	// BuildID is the last build a check submitted, and BuildInputs what it
	// was built from; both carry over until the next submission.
	BuildID     string                    `json:"build_id,omitempty"`
	BuildInputs *CatalogInputsFingerprint `json:"build_inputs,omitempty"`
	// LastBuildStatus is BuildID's status as this check read it, and
	// LastBuildAt when it was submitted.
	LastBuildStatus string     `json:"last_build_status,omitempty"`
	LastBuildAt     *time.Time `json:"last_build_at,omitempty"`
}

// Marshal encodes s as the entry's check.json.
func (s *CatalogCheckState) Marshal() ([]byte, error) { return json.MarshalIndent(s, "", "  ") }

// ParseCatalogCheckState decodes an entry's check.json. Unknown fields are
// ignored.
func ParseCatalogCheckState(data []byte) (*CatalogCheckState, error) {
	var s CatalogCheckState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("the catalog check state: %w", err)
	}
	if s.Version < 1 {
		return nil, errors.New("the catalog check state has no version")
	}
	return &s, nil
}

// CheckVersion is the CheckState schema version this package writes.
const CheckVersion = 1

// CheckState is the last check of one workflow, as the check job writes
// it to builds/<slug>/<workflow>/check.json.
type CheckState struct {
	Version   int       `json:"version"`
	CheckedAt time.Time `json:"checked_at"`
	Decision  string    `json:"decision"`
	Reasons   []string  `json:"reasons"`
	Error     string    `json:"error,omitempty"`
	// BuildID is the last build a check submitted, and BuildInputs what
	// it was built from; both carry over until the next submission.
	BuildID     string             `json:"build_id,omitempty"`
	BuildInputs *InputsFingerprint `json:"build_inputs,omitempty"`
	// LastBuildStatus is BuildID's status as this check read it (the
	// status at submission when this check submitted it), and LastBuildAt
	// when it was submitted.
	LastBuildStatus string     `json:"last_build_status,omitempty"`
	LastBuildAt     *time.Time `json:"last_build_at,omitempty"`
}

// CheckKey is the workflow's check.json in the runs bucket.
func CheckKey(slug, workflow string) string {
	return "builds/" + slug + "/" + workflow + "/check.json"
}

// Marshal encodes s as check.json.
func (s *CheckState) Marshal() ([]byte, error) { return json.MarshalIndent(s, "", "  ") }

// ParseCheckState decodes a check.json. Unknown fields are ignored.
func ParseCheckState(data []byte) (*CheckState, error) {
	var s CheckState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("the image check state: %w", err)
	}
	if s.Version < 1 {
		return nil, errors.New("the image check state has no version")
	}
	return &s, nil
}

// MatchPaths returns the files matching one of globs, in files' order.
func MatchPaths(globs, files []string) []string {
	var out []string
	for _, f := range files {
		if slices.ContainsFunc(globs, func(g string) bool { return matchGlob(g, f) }) {
			out = append(out, f)
		}
	}
	return out
}

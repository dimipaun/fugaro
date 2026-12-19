package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// catalogCheckSpecEnv is where the project's catalog check job reads its spec:
// the project's own Cloud Run job, one run of which decides every entry of the
// project's image catalog (D1148). fugaro update writes it, as it writes the
// repository check job's infra.CheckSpecEnv.
const catalogCheckSpecEnv = "FUGARO_CATALOG_CHECK_SPEC"

// catalogNotInstalledReason is the reason an entry the published catalog has
// and the installed job's spec does not gets, and the one a spec whose names
// disagree with this fugaro's gets: the installation's catalog check job is
// behind the project's catalog, and the operator's one command fixes it.
const catalogNotInstalledReason = "run fugaro update"

// catalogCheckSpec is the catalog check job's spec, as fugaro update renders it
// into FUGARO_CATALOG_CHECK_SPEC.
//
// It carries the catalog and the repositories because the job can read neither
// on its own: the published catalog lives in the project's policy node, whose
// rules grant a read to a Fugaro-minted token alone (internal/budget/rules), so
// a service account's IAM read of it would be a project-level database role
// (D1148). The catalog therefore reaches the job here, as the published
// catalog the operator's own fugaro update read, and the repositories come
// with it: which entries each one builds, and the facts a build of them is
// submitted with.
type catalogCheckSpec struct {
	Version int `json:"version"`
	// Catalog is the project's published image catalog, config.Catalog's own
	// shape. An entry the spec assigns and the catalog no longer has, and an
	// entry the catalog has that no repository is assigned, are both reported:
	// the installed job and the project's catalog have to agree.
	Catalog *config.Catalog `json:"catalog"`
	// ImageScanAllow are the project's leak-scan allowances (issue #5146), as
	// the installation's own catalog holds them: config.Catalog.ScanAllow
	// travels here because the catalog block that reaches this job is the
	// strict node shape, and the allowances are a key of their own
	// (projectpolicy's image_scan_allow, F20). Each entry's rebuild runs the
	// allowances that cover it (config.ScanAllowForEntry).
	ImageScanAllow []config.ScanAllowance `json:"image_scan_allow,omitempty"`
	// ImageDownloads are the entries' downloads by entry name (R1a): the
	// catalog above drops them, as the node's block does, so they travel
	// beside it and readCatalogJobEnv puts them back on their entries. A spec
	// an older update wrote has none, and its entries build without.
	ImageDownloads projectpolicy.ImageDownloads `json:"image_downloads,omitempty"`
	// Repositories are the project's repositories, each with the entries it
	// builds. That assignment is what makes the same-repo guard
	// (catalogBuildEntryGuard) load-bearing here: an entry whose Dockerfile
	// has moved to another repository is refused rather than built as the
	// account of the repository the spec still lists it under.
	Repositories []catalogCheckRepo `json:"repositories"`
	// BaseImages are the installation's base images by kind (the local config's
	// base_images), and every entry's image is built FROM the one
	// config.BaseKind names.
	BaseImages map[string]string `json:"base_images"`
	// MachineType is the machine a build runs on, and BuildRegion the Cloud
	// Build region it is submitted to (the local config's build settings).
	// They are what a build's lease is priced at (the estimator reads the
	// machine's rate in that region), and they are read here rather than from a
	// config because this job has no checkout.
	MachineType string `json:"machine_type"`
	BuildRegion string `json:"build_region"`
	// FirebaseProject is the installation's Firebase project: the database
	// every lease this run takes is written into is that project's own, and
	// the job proves it with the predicate every writer into that database
	// asks (requireOwnBudgetDB). It is not read out of the database URL, which
	// is the very pair the proof is about. Empty on an installation whose
	// config names no Firebase project, where the lease is refused by name
	// rather than written into a database nothing proves is the
	// installation's.
	FirebaseProject string `json:"firebase_project"`
}

// catalogBuildsAtOnce is how many rebuilds one run of the catalog check job
// submits at a time (D3444).
//
// It bounds concurrency and nothing else: every entry whose triggers fired is
// submitted, so a release, a base-image change or a moved definition that made
// the whole catalog stale is caught up in one night rather than one entry a
// night. The builds are independent of one another — each entry's spec is its
// own, and each takes its own lease — so submitting four of them at once costs
// the same wall clock as one, and the project's budget still bounds the night:
// what a build may cost is what its lease has room for, refused by name when
// the caps are full (D1550, D1554). D1013's project count and the job's own
// per-night count are both gone (D1543, D3444).
const catalogBuildsAtOnce = 4

// catalogCheckRepo is one repository's part of the catalog check job's spec:
// the facts a build of one of its entries is submitted with, and the entries it
// builds.
type catalogCheckRepo struct {
	// Repo is the repository (owner/name) and Slug the storage slug this
	// fugaro derives for it (task.Slug): the record, the check state and the
	// build's own record all live under builds/<slug>/, and the build runs as
	// the project's build identity (B6).
	Repo string `json:"repo"`
	Slug string `json:"slug"`
	// Provider, RepoURL and BaseBranch are the repository as a build clones
	// it, and GitSecretID, GitUser and GitHubAppID the credential it clones
	// with — the repository's own, never the job's. GitSecretID reaches no
	// build: it is kept so a spec an older update wrote still reads (D3815).
	Provider    string `json:"provider"`
	RepoURL     string `json:"repo_url"`
	BaseBranch  string `json:"base_branch"`
	GitSecretID string `json:"git_secret_id,omitempty"`
	GitUser     string `json:"git_user,omitempty"`
	GitHubAppID string `json:"github_app_id,omitempty"`
	// Workflow is the name the smoke's spec is rendered for. A catalog entry
	// is not a workflow, and image.SpecForCloud reads a config only to check
	// that the name it is given exists, so this is the repository's own first
	// workflow, as the manual path passes for the same reason.
	Workflow string `json:"workflow"`
	// BuildServiceAccount is the email of the repository's own build account,
	// as an earlier release's update wrote it. Nothing reads it (D3815): every
	// build this job submits runs as the project's build identity (B6), never
	// a repository's account, so there is no account left for this fugaro to
	// disagree with. The field stays in the wire shape because a job whose
	// spec an update has not rewritten yet still carries it, and a reader
	// ignores what it does not use.
	BuildServiceAccount string `json:"build_service_account"`
	// Entries are the catalog entries this repository builds.
	Entries []string `json:"entries"`
}

// catalogJobEnv is the job's spec and the cloud names its own environment
// carries.
type catalogJobEnv struct {
	spec                             catalogCheckSpec
	name, gcpProject, region, bucket string
	// budgetURL is the installation's budget database, from the same
	// FUGARO_RTDB_URL every other job of the installation carries: "" on an
	// installation with no Firebase backend, where a build takes no lease
	// (openCatalogJobLease says so in one line and submits nothing less).
	budgetURL string
}

// readCatalogJobEnv reads the job's spec and its own variables, refusing an
// incomplete one the way readJobEnv refuses the repository job's: a job that
// cannot tell what to check says so rather than deciding nothing.
func readCatalogJobEnv() (catalogJobEnv, error) {
	var e catalogJobEnv
	raw := os.Getenv(catalogCheckSpecEnv)
	if raw == "" {
		return e, fmt.Errorf("%s is not set: fugaro image check --job --catalog runs in the project's catalog check job, which fugaro update sets up", catalogCheckSpecEnv)
	}
	if err := json.Unmarshal([]byte(raw), &e.spec); err != nil {
		return e, fmt.Errorf("%s: %w", catalogCheckSpecEnv, err)
	}
	s := e.spec
	if s.Catalog != nil {
		for i, en := range s.Catalog.Entries {
			s.Catalog.Entries[i].Downloads = s.ImageDownloads[en.Name]
		}
	}
	if s.Version < 1 || s.Catalog == nil || len(s.Repositories) == 0 || len(s.BaseImages) == 0 || s.MachineType == "" || s.BuildRegion == "" {
		return e, fmt.Errorf("%s is incomplete: %s", catalogCheckSpecEnv, catalogNotInstalledReason)
	}
	for _, r := range s.Repositories {
		// Neither the repository's own build account nor its git credential is
		// required any more (D3815): every build this job submits runs as the
		// project's build identity (B6) and clones through the credentials
		// service (IS8), so a spec an earlier update wrote, carrying either,
		// is read and both are ignored.
		if r.Repo == "" || r.Slug == "" || r.Provider == "" || r.RepoURL == "" || r.BaseBranch == "" ||
			r.Workflow == "" || len(r.Entries) == 0 {
			return e, fmt.Errorf("%s: the repository %s is incomplete: %s", catalogCheckSpecEnv, pluginwire.Printable(r.Repo), catalogNotInstalledReason)
		}
	}
	e.name, e.gcpProject, e.region = os.Getenv("FUGARO_PROJECT"), os.Getenv("FUGARO_GCP_PROJECT"), os.Getenv("FUGARO_REGION")
	e.budgetURL = os.Getenv(infra.RTDBURLEnv)
	u, err := url.Parse(os.Getenv("FUGARO_BUCKET"))
	if e.name == "" || e.gcpProject == "" || e.region == "" || err != nil || u.Scheme != "gs" || u.Host == "" || strings.Trim(u.Path, "/") != "" {
		return e, fmt.Errorf("FUGARO_PROJECT (the project's name), FUGARO_GCP_PROJECT, FUGARO_REGION and FUGARO_BUCKET (gs://<runs bucket>) must be set, as the catalog check job's spec sets them; %s", catalogNotInstalledReason)
	}
	e.bucket = u.Host
	return e, nil
}

// catalogCheckTarget is one run's read of the catalog: the clients every
// entry's decision and submission goes through, and the base every entry's
// image is built FROM.
type catalogCheckTarget struct {
	spec       catalogCheckSpec
	gcpProject string
	region     string
	force      bool
	now        time.Time
	bucket     *blobx.Bucket
	builder    *gcp.Builder
	registry   *imagecheck.Registry
	// base is the installation's base image, and baseDigest its digest now
	// ("" when it could not be read, which the entry's build inputs record).
	base, baseDigest string
	// service is the credentials service a build of this target names, when the
	// target is not the job's own: the job reads its environment
	// (checkServiceURL), and a resubmitter built by fugaro update carries the
	// installation's published address instead, which is a local config's fact
	// and not a variable of that process (credentialsService).
	service string
	warn    func(string)
}

// credentialsService is the address a rebuild of this target names: its own
// when it carries one (the resubmitter's, read from the installation's
// config), and the job's own environment otherwise. A job whose environment
// names none has nothing to submit: the request names no secret of its own any
// more (IS8, D3330), so a build submitted without the address would hold no
// credential at all.
func (t *catalogCheckTarget) credentialsService() (string, error) {
	if t.service != "" {
		return t.service, nil
	}
	service, on, err := checkServiceURL()
	if err != nil {
		return "", err
	}
	if !on {
		return "", fmt.Errorf("this job's environment names no credentials service (%s), and a catalog entry's build clones its source through it: the request names no secret of its own any more, so a rebuild submitted without the address would hold no credential at all. Run %s at the installation's own checkout — that records the service's address and re-deploys this job — and then let the next tick rebuild the entry", providers.EnvCredentialsServiceURL, selfCommand()+" update")
	}
	return service, nil
}

// readBaseDigest reads the base image's digest, which the entry's build inputs
// carry; the base trigger reads no digest (the epoch is what fires it, D3446).
func (t *catalogCheckTarget) readBaseDigest(ctx context.Context) {
	d, err := t.registry.Digest(ctx, t.base)
	if err != nil {
		t.warn(fmt.Sprintf("could not read the base image's digest (%s)", oneLine(err.Error())))
		return
	}
	t.baseDigest = d
}

// catalogRecordRelease is the release the record's own base image names, "" for
// a base that names none of ours: the binary that wrote a record's unprefixed
// template salt covered its own release with it, so this is what the check
// recomputes that salt from (D3468), and what its base-release trigger compares
// with the job's own base (imagecheck.CatalogInputs.BaseRelease).
func catalogRecordRelease(rec *imagecheck.CatalogRecordState) string {
	if rec == nil {
		return ""
	}
	rel, _ := releaseOf(rec.BaseRef)
	return rel
}

// catalogEvaluation is one entry's decision and what it was made from.
type catalogEvaluation struct {
	d          imagecheck.CatalogDecision
	rec        *imagecheck.CatalogRecordState
	prev       *imagecheck.CatalogCheckState
	prevRaw    []byte
	prevGen    int64
	prevExists bool
	// prevUnreadable: the check state exists but does not parse. It is left as
	// it is, for a human to look at, and nothing is submitted for the entry.
	prevUnreadable bool
	// lastStatus is the status of prev's build as read now, "" if none.
	lastStatus string
	// definitionSHA256 and definitionGeneration are the copied definition the
	// build would read: the sha256 of the object's bytes and its generation,
	// read back from the one object the build itself reads.
	definitionSHA256     string
	definitionGeneration int64
	// contextSHA256 and contextCommit are the digest of the build context the
	// entry names and the commit the copy staged it from, as the copy staged
	// both beside the Dockerfile; "" for an entry that names no context. The
	// rebuild is pinned to them rather than to the record's, which holds what
	// the last build already built.
	contextSHA256 string
	contextCommit string
	// headCommit is the commit an update staged the copy at: a rebuild builds
	// it in place of the record's. Only the resubmitter sets it.
	headCommit string
	// bakedDir is the directory the copied definition bakes its checkout at,
	// and baked whether it bakes one at all (imagebake.BakedDir): the smoke a
	// rebuild of this entry runs reads the checkout there.
	bakedDir string
	baked    bool
	// bakedRepos are the repositories the copied definition bakes, read from
	// its marker lines (catalogBakedRepos): the rebuild's clone step produces
	// each of them, and the generated stages of the definition copy them out of
	// the image it tags.
	bakedRepos []imagebake.Repo
	// inputs are what imagecheck.CheckCatalog decides the entry from: this
	// run's read of everything a decision needs, which the pass below hands
	// the library rather than deciding the entry itself.
	inputs imagecheck.CatalogInputs
}

// evaluate reads what entry e's decision needs and decides it. An error is a
// failure to read or a refusal; the caller reports it as check-failed and
// submits nothing.
func (t *catalogCheckTarget) evaluate(ctx context.Context, e config.Entry, r catalogCheckRepo, slug string) (catalogEvaluation, error) {
	var ev catalogEvaluation
	// The guard comes first, before anything is read or submitted: an entry
	// whose Dockerfile is another repository's is built by that repository's
	// build account or not at all (catalogEntryGuardOf, the manual path's rule,
	// and the reason a spec rendered before the catalog moved an entry is
	// refused rather than obeyed). Its route is the job's own: nobody reading
	// this line is at a checkout, and the installed job — not the catalog — is
	// what is behind, so the one command that fixes it is fugaro update.
	switch catalogEntryGuardOf(e, r.Repo) {
	case catalogEntryPrebuilt:
		return ev, fmt.Errorf("the catalog entry %s is the prebuilt image %s: there is nothing to build", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Image))
	case catalogEntryOtherRepo:
		return ev, fmt.Errorf("the catalog entry %s is built from %s's Dockerfile, but the installed catalog check job assigns it to %s: %s",
			pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Repo), pluginwire.Printable(r.Repo), catalogNotInstalledReason)
	}
	recKeys, err := gcp.CatalogRecordReadKeys([]string{slug}, e.Name)
	if err != nil {
		return ev, err
	}
	var data []byte
	var recKey string
	for _, key := range recKeys {
		d, _, rerr := t.bucket.Read(ctx, key)
		switch {
		case errors.Is(rerr, blobx.ErrNotExist):
			continue
		case rerr != nil:
			return ev, fmt.Errorf("reading %s: %w", key, rerr)
		}
		data, recKey = d, key
		break
	}
	if recKey != "" {
		rec, perr := imagecheck.ParseCatalogRecordState(data)
		if perr != nil {
			// A workflow's unreadable record is replaced by the build's own
			// gate, so its check may treat it as missing. Nothing repairs an
			// entry's record, and it is what says which definition the image
			// was built from and which commit a rebuild is pinned to: an
			// unreadable one is not a missing one, and nothing is submitted for
			// this entry until it is fixed.
			return ev, fmt.Errorf("%s is unreadable (%v), and holds the definition the image was built from and the commit a rebuild is pinned to: nothing is submitted for %s until it is fixed or deleted", recKey, perr, pluginwire.Printable(e.Name))
		}
		ev.rec = rec
	}
	// The definition the build would read, and the generation it pins. A copy
	// that is missing is not "nothing changed" — a build submitted now would
	// have nothing to build FROM — so it is an error here, naming the one
	// command that writes it.
	key, err := config.CatalogDockerfileKey(e.Name)
	if err != nil {
		return ev, err
	}
	def, gen, err := t.bucket.ReadMax(ctx, key, catalog.MaxDockerfileBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return ev, fmt.Errorf("the catalog entry %s has no copied definition at %s, which is what its build reads: fugaro image build %s from %s's checkout copies it there and builds it once, and this job rebuilds it from then on",
			pluginwire.Printable(e.Name), key, pluginwire.Printable(e.Name), pluginwire.Printable(r.Repo))
	case err != nil:
		return ev, fmt.Errorf("reading %s: %w", key, err)
	}
	// A definition that asks for a secret of its own is an entry no build may
	// be submitted for (D2311, B9). This release refuses to publish another one
	// (catalog's refuseCredentialIn), and an object an earlier release copied
	// into the bucket is still what a rebuild would read, so the entry is left
	// alone: a build of it would hand the entry's own steps the very secret the
	// ruling keeps out of every entry build (F19). What the owner has to do
	// instead is in the line.
	//
	// The entry's own bytes, never the whole object: a definition this engine
	// composed carries the bake's own stage, which mounts the git credential
	// until the clone leaves the definition (imagebake.EntryOwn, and the
	// reasoning on doctor_catalog.go's entryAsksForASecret). Such an entry is
	// rebuilt like any other — its author asked for no secret, and the stage
	// below is what binds the rebuild to the repository it bakes.
	if line, ok := entryAsksForASecret(def); ok {
		return ev, fmt.Errorf("the catalog entry %s asks for a secret at line %d of its definition (D2311): a catalog entry carries no secret of its own, because the clone step supplies the checkout, so nothing is submitted for it — change the entry's definition and run fugaro image build %s from %s's checkout",
			pluginwire.Printable(e.Name), line, pluginwire.Printable(e.Name), pluginwire.Printable(r.Repo))
	}
	sum := sha256.Sum256(def)
	ev.definitionSHA256, ev.definitionGeneration = hex.EncodeToString(sum[:]), gen
	// Where the definition this job rebuilds bakes its checkout, when a build
	// composed one into it (imagebake, the image setup skill's bake step): the
	// smoke this job submits is the manual build's own spec, and it has to read
	// the checkout where the image the build produced actually put it.
	//
	// The marker names the checkout the definition was composed with, and a
	// rebuild reproduces that definition only when it runs as the repository
	// that checkout is of: a build's REPO_URL is this job's repository's
	// (r.RepoURL), so a marker for another one means the rebuild would clone
	// the wrong source into that path, under the same tag and the same smoke
	// the composed definition carried — a checkout nobody downstream could tell
	// from the right one. The composed stage refuses that REPO_URL itself; this
	// refuses it a step earlier, before a build is submitted, where the entry,
	// the checkout and the command that fixes it can be named.
	ev.bakedDir, ev.baked = imagebake.BakedDir(def)
	// The repositories the definition bakes, which the rebuild's clone step
	// produces and the definition's own stages copy out of the image it tags
	// (gcp.CatalogBuildSpec.Baked). A copy an earlier release composed bakes
	// with a clone of its own inside the entry's build, which this release hands
	// no credential at all, so it has no rebuild to submit.
	if ev.bakedRepos, err = catalogBakedRepos(def, e.Name); err != nil {
		return ev, err
	}
	if ev.baked {
		if bakedSlug, ok := imagebake.BakedSlug(def); !ok || bakedSlug != r.Slug {
			what, fix := "a checkout at "+pluginwire.Printable(ev.bakedDir),
				fmt.Sprintf("run fugaro image build %s from that repository's checkout", pluginwire.Printable(e.Name))
			if repo, known := t.bakedRepoFor(bakedSlug); known {
				what = "the checkout of " + pluginwire.Printable(repo)
				fix = fmt.Sprintf("map the entry to it (fugaro image map set %s %s) and run fugaro update, or run fugaro image build %s from its checkout",
					pluginwire.Printable(repo), pluginwire.Printable(e.Name), pluginwire.Printable(e.Name))
			}
			return ev, fmt.Errorf("the catalog entry %s bakes %s, but the installed catalog check job rebuilds the entry as %s: a rebuild has to run as the repository whose checkout the entry bakes, so %s",
				pluginwire.Printable(e.Name), what, pluginwire.Printable(r.Repo), fix)
		}
	}

	// The context the entry names, for the entry that names one: the digest the
	// copy staged beside the Dockerfile, read from the bucket and never from the
	// repository. That read is what makes the context trigger cost this job no
	// credential at all (D1401), and a missing object is not "nothing changed":
	// it is a copy that never staged the context, which is what a build pins.
	if e.Source.Context != "" {
		hashKey, err := config.CatalogContextHashKey(e.Name)
		if err != nil {
			return ev, err
		}
		staged, _, err := t.bucket.Read(ctx, hashKey)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
			return ev, fmt.Errorf("the catalog entry %s names the build context %s but has no staged context digest at %s, which is what its rebuild pins: fugaro image build %s from %s's checkout stages it and builds it once, and this job rebuilds it from then on",
				pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Context), hashKey, pluginwire.Printable(e.Name), pluginwire.Printable(r.Repo))
		case err != nil:
			return ev, fmt.Errorf("reading %s: %w", hashKey, err)
		}
		// The commit that digest was taken at, staged by the same copy. The
		// record's own commit is the one the last build already built, so a
		// rebuild pinned to it would build the same tree and record the same
		// digest: the staged one is what makes the rebuild converge.
		commitKey, err := config.CatalogContextCommitKey(e.Name)
		if err != nil {
			return ev, err
		}
		stagedCommit, _, err := t.bucket.Read(ctx, commitKey)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
			return ev, fmt.Errorf("the catalog entry %s names the build context %s but has no staged context commit at %s, which is the commit its rebuild pins: fugaro image build %s from %s's checkout stages it and builds it once, and this job rebuilds it from then on",
				pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Context), commitKey, pluginwire.Printable(e.Name), pluginwire.Printable(r.Repo))
		case err != nil:
			return ev, fmt.Errorf("reading %s: %w", commitKey, err)
		}
		ev.contextSHA256, ev.contextCommit = string(staged), string(stagedCommit)
	}

	checkKey := imagecheck.CatalogCheckKey(slug, e.Name)
	ev.prevRaw, ev.prevGen, err = t.bucket.Read(ctx, checkKey)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
	case err != nil:
		return ev, fmt.Errorf("reading %s: %w", checkKey, err)
	default:
		ev.prevExists = true
		if ev.prev, err = imagecheck.ParseCatalogCheckState(ev.prevRaw); err != nil {
			// It holds the back-off state: without it a build known to fail
			// could be submitted again. Fail safe, and leave it for a human.
			ev.prevUnreadable = true
			return ev, fmt.Errorf("%s is unreadable (%v), and holds the last rebuild's state: nothing is submitted for %s until it is fixed or deleted", checkKey, err, pluginwire.Printable(e.Name))
		}
	}
	if p := ev.prev; p != nil && p.BuildID != "" {
		if imagecheck.FinalBuild(p.LastBuildStatus) {
			ev.lastStatus = p.LastBuildStatus
		} else {
			ev.lastStatus, err = t.builder.Status(ctx, p.BuildID)
			switch {
			case errors.Is(err, gcp.ErrBuildNotFound):
				t.warn(fmt.Sprintf("the last rebuild %s of %s is unknown to Cloud Build", p.BuildID, e.Name))
				ev.lastStatus = ""
			case err != nil:
				return ev, err
			}
		}
	}
	baseRelease, _ := releaseOf(t.base)
	ev.inputs = imagecheck.CatalogInputs{
		Entry: e.Name, Record: ev.rec, LastCheck: ev.prev, LastBuildStatus: ev.lastStatus,
		DefinitionSHA256: ev.definitionSHA256, ContextSHA256: ev.contextSHA256,
		// The entry's own list, digested as the build's record step digests it.
		DownloadsSHA256: gcp.DownloadsSHA256(e.Downloads),
		// The template this job's own binary would build with: a change to how
		// the engine builds reaches the entries built by the release behind,
		// which is the blind spot the check closes with the same salt (F33,
		// D1402). The release is not in the salt any more (D3468), and the one
		// read off the record's own base is what its unprefixed salt is
		// recomputed from.
		TemplateSalt: gcp.TemplateSalt(Version),
		// The release the record's own base names: its unprefixed salt covers
		// it, so it is what the check recomputes that salt from (D3468), and
		// the release the job's own base names is what that record is compared
		// against, so an entry the release behind built is rebuilt (D3446's
		// 2026-12-05 amendment).
		RecordRelease: catalogRecordRelease(ev.rec),
		BaseRelease:   baseRelease,
		Epoch:         imagecheck.BaseEpoch,
		BaseRef:       t.base, BaseDigest: t.baseDigest,
		// The lockfiles trigger is the one trigger this job cannot evaluate: it
		// is decided from the baked repository's tree, and this job has no
		// checkout of it and no git credential to read one with. An entry whose
		// repository's dependency files moved is therefore not rebuilt by the
		// schedule; fugaro image build <entry> from that checkout is what picks
		// that up.
		Lockfiles: false,
		MaxAge:    config.DefaultMaxAge, Now: t.now, Force: t.force,
	}
	return ev, nil
}

// bakedRepoFor is the repository a baked checkout is of, when this job's spec
// knows it. The spec lists every repository the catalog builds in — the map is
// what puts an entry with no repository of its own on one (infra's
// catalogCheckRepos) — and the marker names the repository that composed the
// definition. A composing repository this installation does not build in is not
// in the spec, and the caller falls back to naming the directory.
func (t *catalogCheckTarget) bakedRepoFor(slug string) (string, bool) {
	for _, r := range t.spec.Repositories {
		if r.Slug == slug {
			return r.Repo, true
		}
	}
	return "", false
}

// submit submits entry e's rebuild as the project's build identity (B6): the
// request fugaro image build <entry> sends, with the definition this run read
// and the commit the entry's record names — or, for an entry that names a
// build context, the commit and digest the copy staged with it, which is what
// its rebuild is pinned to. The account is the installation's own and not r's:
// CatalogBuildSpec.check refuses any other, so neither a repository's build
// account (which a retired root has destroyed) nor this job's own account is
// ever the one a build runs as. r decides everything else the request names —
// the credential it clones with and the record's slug.
func (t *catalogCheckTarget) submit(ctx context.Context, e config.Entry, r catalogCheckRepo, slug string, ev catalogEvaluation) (id, status string, src catalogBuildSource, err error) {
	rec := ev.rec
	if rec == nil {
		// The definition trigger can fire with no record — the copy moved and
		// nothing recorded building it — and a build must state the commit its
		// image bakes: this job clones nothing, so the record is the only place
		// it could read one. An entry that has never been built is therefore
		// the operator's own build, once.
		return "", "", catalogBuildSource{}, fmt.Errorf("the catalog entry %s has no build record in the runs bucket, and a rebuild is pinned to the commit its last build recorded: fugaro image build %s from %s's checkout builds it once, and the schedule rebuilds it from then on",
			pluginwire.Printable(e.Name), pluginwire.Printable(e.Name), pluginwire.Printable(r.Repo))
	}
	imageRef, err := gcp.SharedCatalogImage(t.region, t.gcpProject, e.Name)
	if err != nil {
		return "", "", catalogBuildSource{}, err
	}
	// The address is read once, before the request is built: a target whose
	// environment names one that is not the service's own URL has nothing to
	// submit, and neither has one that names none. The sentence for the
	// absent one names the command that puts it there, because the job's own
	// environment is written by an apply and not by a person (IS8, D3330).
	service, err := t.credentialsService()
	if err != nil {
		return "", "", catalogBuildSource{}, err
	}
	// An entry that names a context is built at the commit the copy staged it
	// from — the definition is read there too, since the copy wrote both from
	// that one commit — and carries the staged context with it. An entry that
	// names none is built at the commit its record holds, unchanged.
	commit := rec.SourceCommit
	if ev.headCommit != "" {
		commit = ev.headCommit
	}
	spec := gcp.CatalogBuildSpec{
		Entry: e.Name, Slug: slug,
		GitProvider: r.Provider, RepoURL: r.RepoURL, BaseBranch: r.BaseBranch,
		GitUser: r.GitUser, GitHubAppID: r.GitHubAppID,
		Base: t.base, Image: imageRef,
		Definition: gcp.CatalogDefinition{SourceCommit: commit, Generation: ev.definitionGeneration, SHA256: ev.definitionSHA256},
		// The repositories the definition bakes, which this rebuild's clone step
		// clones and the definition's own stages copy out of the image it tags
		// (gcp.CatalogBuildSpec.Baked).
		Baked:          ev.bakedRepos,
		ServiceAccount: gcp.BuildIdentityEmail(t.gcpProject), MachineType: t.spec.MachineType,
		Bucket: "gs://" + t.bucket.GCSName,
		// The entry's credential step asks the installation's credentials
		// service for the git credential it clones with (IS8, D3330), exactly
		// as the repository this job checks asks for its own (imagecheck.go's
		// rebuildSubmission): the address is the job's own environment's, and a
		// job that names none submits no rebuild — the spec is refused before
		// the build is paid for.
		CredentialsServiceURL: service,
		// The rebuild records the template it ran, which is this job's own: the
		// entry it rebuilds stops firing the template trigger (F33, D1402).
		TemplateSalt: gcp.TemplateSalt(Version),
		// And the epoch it ran under, so a rebuild this job submits is not a
		// record update rebuilds again for an epoch it never left (D3446).
		Epoch: imagecheck.BaseEpoch,
		// The leak-scan allowances that cover this entry (issue #5146), from
		// the spec's own catalog: the same list a manual `fugaro image build`
		// reads, so the nightly rebuild scans with the allowances the project
		// published.
		ScanAllow: config.ScanAllowForEntry(t.spec.ImageScanAllow, e.Name),
		Downloads: e.Downloads,
	}
	if e.Source.Context != "" {
		commit = ev.contextCommit
		spec.Definition.SourceCommit = commit
		spec.Context, spec.ContextCommit, spec.ContextSHA256 = e.Source.Context, ev.contextCommit, ev.contextSHA256
	}
	selftest, err := catalogSmokeSpec(r, commit, ev.bakedDir)
	if err != nil {
		return "", "", catalogBuildSource{}, err
	}
	spec.Selftest = selftest
	res, err := t.builder.SubmitCatalog(ctx, spec)
	if err != nil {
		return "", "", catalogBuildSource{}, err
	}
	src = catalogBuildSource{Entry: e.Name, Repo: e.Source.Repo, Branch: e.Source.Branch, Commit: commit, Why: catalogWhyLastBuild}
	return res.ID, res.Status, src, nil
}

// catalogSubmission is one entry's rebuild as submitAll sent it: the build
// Cloud Build accepted it as, the lease it took (the caller settles or releases
// it once it has recorded what happened), why there is no build when there is
// none, and the notes the lease's own writes had for a person. The notes are
// held here rather than printed, because catalogBuildsAtOnce of these run at
// once and the run's stderr is one writer.
type catalogSubmission struct {
	id     string
	status string
	lease  *buildLease
	err    error
	notes  bytes.Buffer
}

// submitAll submits every entry in due, catalogBuildsAtOnce at a time (D3444):
// one night rebuilds the whole catalog however many entries are stale, and what
// bounds that night is the lease each submission takes (D1550), not a count of
// builds the run allows itself. Nothing here writes to the command's output: a
// submission that refuses — a lease with no room, a price the catalog will not
// give, a database that will not answer — comes back in its own result, and the
// caller prints every line a person has to read, in the catalog's order.
//
// Every entry of due is in the map, so the caller's record pass sees a result
// for each one it submitted.
func (t *catalogCheckTarget) submitAll(ctx context.Context, e catalogJobEnv, due []*catalogRun) map[*catalogRun]catalogSubmission {
	subs := make(map[*catalogRun]catalogSubmission, len(due))
	if len(due) == 0 {
		return subs
	}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	tokens := make(chan struct{}, catalogBuildsAtOnce)
	for _, r := range due {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokens <- struct{}{}
			defer func() { <-tokens }()
			sub := t.submitOne(ctx, e, r)
			mu.Lock()
			subs[r] = sub
			mu.Unlock()
		}()
	}
	wg.Wait()
	return subs
}

// submitOne is one entry's rebuild: the lease first, then the submission. The
// lease is taken under the entry's own name, so a build the project's caps have
// no room for is refused before anything is paid for (D1550, D1554); a
// submission Cloud Build refused gives the whole reservation back, since a build
// that never ran is not money spent.
func (t *catalogCheckTarget) submitOne(ctx context.Context, e catalogJobEnv, r *catalogRun) catalogSubmission {
	var sub catalogSubmission
	lease, lerr := openCatalogJobLease(ctx, &sub.notes, e, t.spec, []string{r.w.slug})
	if lerr != nil {
		sub.err = fmt.Errorf("leasing the rebuild: %s", oneLine(lerr.Error()))
		return sub
	}
	sub.lease = lease
	id, status, src, serr := t.submit(ctx, r.w.entry, r.w.repo, r.w.slug, r.ev)
	if serr != nil {
		sub.err = fmt.Errorf("submitting the rebuild: %s", oneLine(withLease(serr, lease.release(ctx)).Error()))
		return sub
	}
	fmt.Fprintln(&sub.notes, src.Line())
	sub.id, sub.status = id, status
	return sub
}

// catalogSmokeSpec is the smoke a catalog build of r's entries runs: the spec
// image.SpecForCloud renders for the manual path, so the two submit the same
// one. The config is a stub because an entry is not a workflow and
// SpecForCloud reads a config only to check that the name it is given exists
// (it reads the same constant for every workflow).
//
// bakedDir is where the copied definition put the checkout, when it baked one
// (imagebake.BakedDir of the same bytes this job read): the manual build
// submits the same directory for the definition it composed, and a rebuild
// that looked at /work/repo instead would fail the smoke of an image whose
// checkout is where the engine bakes it.
func catalogSmokeSpec(r catalogCheckRepo, commit, bakedDir string) ([]byte, error) {
	spec, err := image.SpecForCloud(&config.Config{Workflows: map[string]config.Workflow{r.Workflow: {}}}, r.Workflow, commit, r.RepoURL, bakedDir != "")
	if err != nil {
		return nil, err
	}
	if bakedDir != "" {
		spec.RepoDir = bakedDir
	}
	return json.Marshal(spec)
}

// catalogCheckLogLine is the catalog check job's log line for one entry:
// checkLogLine's shape under the entry's own names, since an entry is not a
// workflow. Cloud Run takes a JSON line on stdout as a structured entry, with
// its severity.
type catalogCheckLogLine struct {
	Severity        string   `json:"severity"`
	Event           string   `json:"event"`
	Entry           string   `json:"entry"`
	Repo            string   `json:"repo,omitempty"`
	Decision        string   `json:"decision"`
	Reasons         []string `json:"reasons"`
	BuildID         string   `json:"build_id"`
	LastBuildStatus string   `json:"last_build_status,omitempty"`
	Error           string   `json:"error,omitempty"`
	DryRun          bool     `json:"dry_run,omitempty"`
	Message         string   `json:"message"`
}

type catalogCheckLogger struct {
	w      io.Writer
	dryRun bool
}

// log writes one entry's line. rebuild-failed-last, check-failed and a last
// rebuild that failed are ERROR, which the alert matches; an entry the
// installed job does not know and one nothing has built yet are WARNING, the
// severity checkLogger gives a workflow head and the job disagree about: both
// are states fugaro update or one fugaro image build fixes, not a check that
// failed.
func (l *catalogCheckLogger) log(entry, repo, decision string, reasons []string, buildID, lastStatus, errMsg string) {
	sev := "INFO"
	switch {
	case decision == imagecheck.RebuildFailedLast || decision == imagecheck.CheckFailed,
		// A failed last rebuild matters while a rebuild is still due.
		decision == imagecheck.Rebuild && imagecheck.FailedBuild(lastStatus):
		sev = "ERROR"
	case decision == imagecheck.NotInstalled, decision == imagecheck.NeedsBuild:
		sev = "WARNING"
	}
	msg := entry
	if repo != "" {
		msg += " (" + repo + ")"
	}
	msg += ": " + decision
	if len(reasons) > 0 {
		msg += " (" + strings.Join(reasons, ", ") + ")"
	}
	switch {
	case errMsg != "":
		msg += ": " + errMsg
	case decision == imagecheck.Rebuild && buildID != "" && !l.dryRun:
		msg += "; submitted Cloud Build build " + buildID
	case decision == imagecheck.RebuildFailedLast:
		msg += "; the last rebuild " + buildID + " ended " + lastStatus + " on these same inputs without clearing the triggers, so it is not submitted again until something changes (fugaro image check --force overrides)"
	}
	line := catalogCheckLogLine{
		Severity: sev, Event: "catalog-check", Entry: entry, Repo: repo, Decision: decision,
		Reasons: nonNil(reasons), BuildID: buildID, LastBuildStatus: lastStatus, Error: errMsg, DryRun: l.dryRun, Message: msg,
	}
	data, err := json.Marshal(line)
	if err != nil {
		data = []byte(`{"severity":"ERROR","event":"catalog-check","message":"unloggable line"}`)
	}
	fmt.Fprintln(l.w, string(data))
}

// catalogNextState is the entry's check.json after decision d: the last
// submitted build and its inputs carry over from prev, the way nextState
// carries a workflow's.
func catalogNextState(prev *imagecheck.CatalogCheckState, d imagecheck.CatalogDecision, lastStatus string, now time.Time) *imagecheck.CatalogCheckState {
	s := &imagecheck.CatalogCheckState{Version: imagecheck.CatalogCheckVersion, CheckedAt: now, Decision: d.Decision,
		Reasons: nonNil(d.Reasons), Error: d.Error}
	if prev != nil {
		s.BuildID, s.BuildInputs, s.LastBuildAt = prev.BuildID, prev.BuildInputs, prev.LastBuildAt
		s.LastBuildStatus = cmp.Or(lastStatus, prev.LastBuildStatus)
	}
	return s
}

// catalogAssignment is one entry this run checks: the name the spec assigns,
// the entry the catalog has under that name (found reports whether it has one
// at all), and the repository the spec assigns it to.
type catalogAssignment struct {
	name  string
	entry config.Entry
	found bool
	repo  catalogCheckRepo
	slug  string
}

// catalogRun is one entry this run decides: the assignment it came from, what
// this run read for it, and why it could not be read when it could not.
type catalogRun struct {
	w  catalogAssignment
	ev catalogEvaluation
	// err is why this run could not read the entry, nil when it could.
	err error
}

// runImageCheckCatalogJob is fugaro image check --job --catalog: one run of the
// project's own catalog check job (D1148). It decides every entry of the
// project's image catalog with imagecheck.DecideCatalog's triggers and submits
// at most one Cloud Build per entry that fires — as that entry's own
// repository's build account, never as the job's own — writing each entry's
// decision to builds/<slug>/catalog/<entry>/check.json, which is the state its
// next run's back-off is read from.
//
// It builds nothing it could not read: an entry's record, its copied definition
// or its check state that cannot be read is an error for that entry
// (check-failed, nothing submitted), never "no record, so rebuild". Each
// submission takes a lease on its estimated cost before it is sent
// (openCatalogJobLease), so a build the project's caps have no room for is
// refused by name and is not submitted at all (D1550, D1554). Every entry
// whose triggers fired is submitted, catalogBuildsAtOnce at a time (D3444):
// the run catches the catalog up in one night, and the project's caps — the
// lease each build takes — are what bound what that night costs.
func runImageCheckCatalogJob(cmd *cobra.Command, o imageCheckOptions) error {
	ctx := cmd.Context()
	now := time.Now().UTC().Truncate(time.Second)
	lg := &catalogCheckLogger{w: cmd.OutOrStdout(), dryRun: o.dryRun}
	e, err := readCatalogJobEnv()
	if err != nil {
		lg.log("", "", imagecheck.CheckFailed, nil, "", "", oneLine(err.Error()))
		return remote(err)
	}
	s := e.spec
	warn := func(msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", msg) }

	// The spec's assignment, and the one cross-check that says the installed
	// job and this fugaro agree: the slug is this fugaro's own derivation
	// (task.Slug). A mismatch is the whole job's rather than one entry's: the
	// spec was written by a fugaro that names a repository differently from
	// this one, so nothing is submitted. The build account the spec used to
	// record is not checked any more (D3815): every build runs as the
	// project's build identity (B6), so there is no account left for the two
	// to disagree about.
	var work []catalogAssignment
	assigned := map[string]bool{}
	for _, r := range s.Repositories {
		slug, serr := task.Slug(r.Provider, r.Repo)
		if serr != nil {
			return catalogFailAll(cmd, ctx, lg, e, nil, fmt.Errorf("the spec's repository %s: %w", pluginwire.Printable(r.Repo), serr), now, o.dryRun)
		}
		if slug != r.Slug {
			return catalogFailAll(cmd, ctx, lg, e, nil, fmt.Errorf("the installed catalog check job names the repository %s as %s, but this fugaro names it %s: %s",
				pluginwire.Printable(r.Repo), pluginwire.Printable(r.Slug), slug, catalogNotInstalledReason), now, o.dryRun)
		}
		for _, name := range r.Entries {
			// An entry built twice in one run would submit two builds of the same
			// inputs, and the second one's check.json write would lose its
			// precondition: a spec that assigns a name twice is as wrong as one
			// that names the wrong account, so nothing is submitted.
			if assigned[name] {
				return catalogFailAll(cmd, ctx, lg, e, nil, fmt.Errorf("the installed catalog check job assigns the entry %s more than once: %s",
					pluginwire.Printable(name), catalogNotInstalledReason), now, o.dryRun)
			}
			entry, found := catalogEntryNamed(s.Catalog, name)
			work = append(work, catalogAssignment{name: name, entry: entry, found: found, repo: r, slug: slug})
			assigned[name] = true
		}
	}

	bucket, err := checkOpenBucket(ctx, "gs://"+e.bucket)
	if err != nil {
		return catalogFailAll(cmd, ctx, lg, e, nil, err, now, o.dryRun)
	}
	defer bucket.Close()
	builder, err := gcp.NewBuilder(ctx, gcp.Options{GCPProject: e.gcpProject, Region: e.region, Endpoints: checkEndpoints}, s.BuildRegion)
	if err != nil {
		return catalogFailAll(cmd, ctx, lg, e, bucket, err, now, o.dryRun)
	}
	base := s.BaseImages[config.BaseKind]
	if base == "" {
		return catalogFailAll(cmd, ctx, lg, e, bucket, fmt.Errorf("the installed catalog check job has no %s base image: %s", config.BaseKind, catalogNotInstalledReason), now, o.dryRun)
	}
	t := &catalogCheckTarget{
		spec: s, gcpProject: e.gcpProject, region: e.region,
		force: o.force, now: now, bucket: bucket, builder: builder, registry: checkRegistry(),
		base: base, warn: warn,
	}
	t.readBaseDigest(ctx)

	// This run reads every entry the spec assigns, and imagecheck.CheckCatalog
	// then decides them: the library's pass is the one that runs, so the
	// prebuilt skip and the catalog's own order are one implementation and not
	// two. An entry this run could not read is never handed to it — it is
	// check-failed here, and nothing is submitted for it.
	var runs []*catalogRun
	inputs := map[string]imagecheck.CatalogInputs{}
	for _, w := range work {
		if !w.found {
			// The installed job is behind the catalog: an entry it was
			// installed for is gone from the published catalog, so there is
			// nothing to decide and nothing to record.
			lg.log(w.name, w.repo.Repo, imagecheck.NotInstalled, []string{catalogNotInstalledReason}, "", "", "")
			continue
		}
		if w.entry.Source.Kind == config.SourceImage {
			// A prebuilt image has nothing to build (CheckCatalog passes it
			// over for the same reason), so it is named rather than silently
			// dropped: a spec listing an entry that needs no build was rendered
			// from an older catalog.
			fmt.Fprintf(cmd.ErrOrStderr(), "note: the catalog entry %s is the prebuilt image %s, so it has nothing to build; passing it over\n",
				pluginwire.Printable(w.entry.Name), pluginwire.Printable(w.entry.Source.Image))
			continue
		}
		r := &catalogRun{w: w}
		if r.ev, r.err = t.evaluate(ctx, w.entry, w.repo, w.slug); r.err == nil {
			inputs[w.name] = r.ev.inputs
		}
		runs = append(runs, r)
	}
	// The catalog CheckCatalog is handed: the assigned entries this run read,
	// in the published catalog's own order. An entry it could not read is
	// decided above instead, since the library decides no entry it was given
	// no inputs for, and one a prebuilt image answers was never read at all.
	var cat config.Catalog
	for _, ce := range s.Catalog.Entries {
		if _, ok := inputs[ce.Name]; ok {
			cat.Entries = append(cat.Entries, ce)
		}
	}
	decisions, err := imagecheck.CheckCatalog(&cat, inputs)
	if err != nil {
		return catalogFailAll(cmd, ctx, lg, e, bucket, err, now, o.dryRun)
	}
	byName := make(map[string]imagecheck.CatalogDecision, len(decisions))
	for _, d := range decisions {
		byName[d.Entry] = d
	}

	// The decisions first, and every entry that is due collected: the rebuilds
	// are submitted together, so the pass that decides must not print or write
	// anything (D3444). An entry whose triggers fired is this run's to rebuild,
	// whatever the rest of the catalog says — no count of builds bounds the
	// night.
	var due []*catalogRun
	for _, r := range runs {
		w, ev := r.w, &r.ev
		switch {
		case r.err != nil:
			ev.d = imagecheck.CatalogDecision{Entry: w.name, Decision: imagecheck.CheckFailed, Error: oneLine(r.err.Error())}
		default:
			ev.d = byName[w.name]
		}
		if ev.d.Decision == imagecheck.Rebuild && ev.rec == nil {
			// Nothing has ever built this entry, and a rebuild is pinned to the
			// commit its last build recorded, so this run cannot submit one.
			// The design's rule is that the schedule stays paused until every
			// entry has a record (readiness keeps the workflow check's schedule
			// paused the same way), so a run that finds one missing does not
			// alarm: it says what to run, and the entry keeps its no-record
			// decision for the next run to read the same way.
			ev.d.Decision, ev.d.Error = imagecheck.NeedsBuild, fmt.Sprintf("fugaro image build %s from %s's checkout builds it once, and the schedule rebuilds it from then on",
				pluginwire.Printable(w.name), pluginwire.Printable(w.repo.Repo))
		}
		if ev.d.Decision == imagecheck.Rebuild && !o.dryRun {
			due = append(due, r)
		}
	}

	// The rebuilds, catalogBuildsAtOnce at a time (D3444). Each carries its own
	// entry and takes its own lease, so the submissions share nothing but the
	// clients; each writes the notes it would print to its own buffer, so the
	// run's stderr stays in the catalog's order rather than in the order four
	// goroutines happened to reach it.
	submitted := t.submitAll(ctx, e, due)

	failed := make([]string, 0, len(runs))
	for _, r := range runs {
		w, ev := r.w, &r.ev
		state := catalogNextState(ev.prev, ev.d, ev.lastStatus, now)
		if sub, ok := submitted[r]; ok {
			// The lease's own notes — no budget backend, an unpriced build, a
			// reclaimed lease — are the submission's, and they print here, in
			// the catalog's order, once each.
			fmt.Fprint(cmd.ErrOrStderr(), sub.notes.String())
			switch {
			case sub.err != nil:
				// The lease is taken before the submission, so a cap with no
				// room, a price the catalog will not give and a database that
				// will not answer are all refusals of the build itself
				// (D1550): nothing is submitted, and the next run is the one
				// that tries again.
				ev.d.Decision, ev.d.Error = imagecheck.CheckFailed, sub.err.Error()
				state = catalogNextState(ev.prev, ev.d, ev.lastStatus, now)
			default:
				// Nothing here watches the build to an end — SubmitCatalog
				// returns as soon as Cloud Build accepts it — so the whole
				// reservation is what the day counts (buildLease.settle).
				inputs := ev.d.Inputs
				state.BuildID, state.BuildInputs, state.LastBuildStatus, state.LastBuildAt = sub.id, &inputs, sub.status, &now
				if lerr := sub.lease.settle(ctx, false); lerr != nil {
					// The build runs; what failed is the day's counters, and
					// the entry says which build it was.
					ev.d.Decision, ev.d.Error = imagecheck.CheckFailed,
						"submitted Cloud Build build "+sub.id+", but could not record what it reserves: "+oneLine(lerr.Error())
				}
			}
		}
		if !o.dryRun && !ev.prevUnreadable {
			if err := catalogWriteState(ctx, bucket, imagecheck.CatalogCheckKey(w.slug, w.name), state, *ev); err != nil {
				msg := oneLine(err.Error())
				if ev.d.Decision == imagecheck.Rebuild && state.BuildID != "" {
					// The build runs, but the next check cannot back off from it
					// or wait for it: say which build it is.
					msg = "submitted Cloud Build build " + state.BuildID + ", but could not record it in check.json: " + msg
				}
				ev.d.Decision, ev.d.Error = imagecheck.CheckFailed, cmp.Or(ev.d.Error, msg)
			}
		}
		lg.log(w.name, w.repo.Repo, ev.d.Decision, ev.d.Reasons, state.BuildID, ev.lastStatus, ev.d.Error)
		if ev.d.Decision == imagecheck.CheckFailed {
			failed = append(failed, w.name)
		}
	}
	// Every entry of the published catalog that no repository is assigned is
	// named: nothing refreshes it, and it has no repository whose check.json
	// could hold the decision, so the log line is the only record of it there
	// is.
	for _, ce := range s.Catalog.Entries {
		if ce.Source.Kind == config.SourceImage || assigned[ce.Name] {
			continue
		}
		lg.log(ce.Name, "", imagecheck.NotInstalled, []string{catalogNotInstalledReason}, "", "", "")
	}
	if len(failed) > 0 {
		return remote(fmt.Errorf("the catalog check failed for %s", strings.Join(failed, ", ")))
	}
	return nil
}

// catalogFailAll is a failure before any entry is decided: every entry the
// spec assigns is logged, and its check.json says so, best-effort. bucket is
// nil when the failure happened before the runs bucket was opened.
func catalogFailAll(cmd *cobra.Command, ctx context.Context, lg *catalogCheckLogger, e catalogJobEnv, bucket *blobx.Bucket, fail error, now time.Time, dryRun bool) error {
	msg := oneLine(fail.Error())
	for _, r := range e.spec.Repositories {
		slug, slugErr := task.Slug(r.Provider, r.Repo)
		for _, name := range r.Entries {
			lg.log(name, r.Repo, imagecheck.CheckFailed, nil, "", "", msg)
			if bucket == nil || dryRun || slugErr != nil {
				continue
			}
			key := imagecheck.CatalogCheckKey(slug, name)
			var ev catalogEvaluation
			var err error
			ev.prevRaw, ev.prevGen, err = bucket.Read(ctx, key)
			ev.prevExists = err == nil
			if ev.prevExists {
				if ev.prev, err = imagecheck.ParseCatalogCheckState(ev.prevRaw); err != nil {
					continue // left for a human, as evaluate leaves it
				}
			}
			state := catalogNextState(ev.prev, imagecheck.CatalogDecision{Entry: name, Decision: imagecheck.CheckFailed, Error: msg}, "", now)
			if werr := catalogWriteState(ctx, bucket, key, state, ev); werr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", oneLine(werr.Error()))
			}
		}
	}
	return remote(fmt.Errorf("the catalog check failed: %s", msg))
}

// catalogWriteState writes an entry's check.json over what evaluate read,
// generation-matched, the way writeState writes a workflow's.
func catalogWriteState(ctx context.Context, b *blobx.Bucket, key string, s *imagecheck.CatalogCheckState, ev catalogEvaluation) error {
	data, err := s.Marshal()
	if err != nil {
		return err
	}
	return writeStateAt(ctx, b, key, data, ev.prevExists, ev.prevGen, ev.prevRaw)
}

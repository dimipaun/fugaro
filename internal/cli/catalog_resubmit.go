package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// catalogResubmitter submits a catalog entry's rebuild from anywhere: the
// nightly check's own submission (catalogCheckTarget.submit), reachable from
// `fugaro update`, which holds no checkout of the entry's repository either
// (D3811). What the build reads is the definition the manual build copied into
// the runs bucket and the commit the entry's own record names, so a rebuild
// moves no source and reads no repository; the account it runs as is the
// project's build identity (B6), never a repository's.
type catalogResubmitter struct {
	lc  *localcfg.Config
	cat *config.Catalog
}

// newCatalogResubmitter is the resubmitter for lc's installation over cat, the
// catalog whose entries it rebuilds.
func newCatalogResubmitter(lc *localcfg.Config, cat *config.Catalog) *catalogResubmitter {
	return &catalogResubmitter{lc: lc, cat: cat}
}

// Resubmit submits entry's rebuild and answers the Cloud Build's ID and the source it pinned. It reads
// the entry's record and its copied definition from the runs bucket, pins the
// build to them, and sends the request the nightly check sends: the project's
// build identity, the entry's own image in the shared registry, and the
// installation's credentials service as the one place the clone step asks for
// the git credential it clones with (IS8, D3330). It opens no checkout, loads
// no fugaro.yaml and reads no repository.
func (rs *catalogResubmitter) Resubmit(ctx context.Context, e config.Entry) (string, catalogBuildSource, error) {
	return rs.ResubmitAt(ctx, e, catalogHead{})
}

// ResubmitAt is Resubmit building head, the commit an update staged the copy at
// (stageCatalogHead), instead of the record's; a zero head is Resubmit. The
// nightly check never passes one, so it still builds the recorded commit. A
// copy that is no longer the generation staged was changed by another writer
// since, and nothing is submitted for it.
func (rs *catalogResubmitter) ResubmitAt(ctx context.Context, e config.Entry, head catalogHead) (string, catalogBuildSource, error) {
	var none catalogBuildSource
	if rs.lc == nil {
		return "", none, errors.New("no installation's config to resubmit from")
	}
	if _, ok := catalogEntryNamed(rs.cat, e.Name); !ok {
		return "", none, fmt.Errorf("the catalog entry %s is not in this project's image catalog", pluginwire.Printable(e.Name))
	}
	r, ok, err := catalogResubmitAssignment(rs.lc, e)
	if err != nil {
		return "", none, err
	}
	if !ok {
		return "", none, fmt.Errorf("the entry %s is built in %s, and this installation cannot build there: the nightly check rebuilds it once its key names a credential", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Repo))
	}
	// The address is the installation's published one and never a variable of
	// this process's environment: the resubmitter runs in a person's update and
	// not in the job, whose own environment is where checkServiceURL reads it.
	service := configuredCredentialsServiceURL(rs.lc)
	if service == "" {
		return "", none, fmt.Errorf("no credentials_service.url is recorded, and a catalog build clones through it: %s is the nightly check's to rebuild", pluginwire.Printable(e.Name))
	}
	bucket, err := openRecordBucket(ctx, recordReadURL(rs.lc))
	if err != nil {
		return "", none, err
	}
	defer func() { _ = bucket.Close() }()
	builder, err := gcp.NewBuilder(ctx, gcp.Options{GCPProject: rs.lc.GCPProject, Region: rs.lc.Region, Endpoints: checkEndpoints}, rs.lc.BuildRegion())
	if err != nil {
		return "", none, err
	}
	t := &catalogCheckTarget{
		spec: catalogCheckSpec{
			MachineType:    rs.lc.Build.MachineType,
			ImageScanAllow: projectpolicy.ScanAllowFromCatalog(rs.cat),
		},
		gcpProject: rs.lc.GCPProject,
		region:     rs.lc.Region,
		bucket:     bucket,
		builder:    builder,
		base:       rs.lc.BaseImage(config.BaseKind),
		service:    service,
	}
	ev, err := catalogResubmitInputs(ctx, bucket, e, r)
	if err != nil {
		return "", none, err
	}
	if head.Commit != "" {
		if ev.definitionGeneration != head.Generation {
			return "", none, fmt.Errorf("the copy of %s changed after it was staged at its branch head, so nothing was submitted", pluginwire.Printable(e.Name))
		}
		ev.headCommit = head.Commit
	}
	id, _, src, err := t.submit(ctx, e, r, r.Slug, ev)
	if err != nil {
		return "", none, err
	}
	return id, src, nil
}

// catalogResubmitAssignment is the repository a rebuild of e clones its source
// from: the assignment the check job is deployed with (infra.CatalogRepos), so
// a rebuild this path submits and one the nightly submits name the same
// repository, the same credential and the same record slug. false means this
// installation cannot build in the entry's repository at all — its key names no
// provider, no workflow or no credential a build could clone with — which is
// the state the nightly check names the entry once a night for.
func catalogResubmitAssignment(lc *localcfg.Config, e config.Entry) (catalogCheckRepo, bool, error) {
	repos, err := infra.CatalogRepos(lc)
	if err != nil {
		return catalogCheckRepo{}, false, err
	}
	for _, spec := range repos {
		for _, name := range spec.Entries {
			if name != e.Name {
				continue
			}
			return catalogCheckRepo{
				Repo: spec.Repo, Slug: spec.Slug, Provider: spec.Provider,
				RepoURL: spec.RepoURL, BaseBranch: spec.BaseBranch,
				GitUser: spec.GitUser, GitHubAppID: spec.GitHubAppID,
				Workflow: spec.Workflow, Entries: spec.Entries,
			}, true, nil
		}
	}
	return catalogCheckRepo{}, false, nil
}

// catalogResubmitInputs reads what a rebuild of e is pinned to, from the runs
// bucket and never from a repository: the record its last build wrote, at the
// project-wide key with the fallback to the per-repository one a release behind
// wrote (A1), the definition the manual build copied there, and — for an entry
// that names a build context — the digest and the commit the copy staged beside
// it. It is the nightly job's own read (catalogCheckTarget.evaluate) in this
// path's words: a refusal here is `fugaro update`'s, and it names no command to
// run in a checkout, because the run that reads it has none.
func catalogResubmitInputs(ctx context.Context, b *blobx.Bucket, e config.Entry, r catalogCheckRepo) (catalogEvaluation, error) {
	var ev catalogEvaluation
	switch catalogEntryGuardOf(e, r.Repo) {
	case catalogEntryPrebuilt:
		return ev, fmt.Errorf("the catalog entry %s is the prebuilt image %s: there is nothing to build", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Image))
	case catalogEntryOtherRepo:
		return ev, fmt.Errorf("the catalog entry %s is built from %s's Dockerfile, but this installation builds it in %s", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Repo), pluginwire.Printable(r.Repo))
	}
	recKeys, err := gcp.CatalogRecordReadKeys([]string{r.Slug}, e.Name)
	if err != nil {
		return ev, err
	}
	var data []byte
	var recKey string
	for _, key := range recKeys {
		d, _, rerr := b.Read(ctx, key)
		switch {
		case errors.Is(rerr, blobx.ErrNotExist):
			continue
		case rerr != nil:
			return ev, fmt.Errorf("reading %s: %w", key, rerr)
		}
		data, recKey = d, key
		break
	}
	if recKey == "" {
		// Nothing has ever built this entry, and a rebuild is pinned to the
		// commit its last build recorded: the nightly check builds it once it
		// has one, and this run submits nothing for it.
		return ev, fmt.Errorf("the catalog entry %s has no build record in the runs bucket, and a rebuild is pinned to the commit its last build recorded", pluginwire.Printable(e.Name))
	}
	rec, err := imagecheck.ParseCatalogRecordState(data)
	if err != nil {
		return ev, fmt.Errorf("%s is unreadable (%v), and holds the definition the image was built from and the commit a rebuild is pinned to", recKey, err)
	}
	ev.rec = rec
	// The definition the build reads, and the generation it pins. A copy that
	// is missing is not "nothing changed": a build submitted now would have
	// nothing to build FROM.
	key, err := config.CatalogDockerfileKey(e.Name)
	if err != nil {
		return ev, err
	}
	def, gen, err := b.ReadMax(ctx, key, catalog.MaxDockerfileBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return ev, fmt.Errorf("the catalog entry %s has no copied definition at %s, which is what a rebuild reads", pluginwire.Printable(e.Name), key)
	case err != nil:
		return ev, fmt.Errorf("reading %s: %w", key, err)
	}
	// A definition that asks for a secret of its own is an entry no build may
	// be submitted for (D2311, B9), the same refusal the nightly check makes.
	if line, ok := entryAsksForASecret(def); ok {
		return ev, fmt.Errorf("the catalog entry %s asks for a secret at line %d of its definition (D2311): a catalog entry carries no secret of its own", pluginwire.Printable(e.Name), line)
	}
	sum := sha256.Sum256(def)
	ev.definitionSHA256, ev.definitionGeneration = hex.EncodeToString(sum[:]), gen
	// Where the definition bakes its checkout, and which repositories it bakes
	// (imagebake): the rebuild's clone step produces each of them, and the
	// definition's own stages copy them out of the image it tags.
	ev.bakedDir, ev.baked = imagebake.BakedDir(def)
	if ev.bakedRepos, err = catalogBakedRepos(def, e.Name); err != nil {
		return ev, err
	}
	if ev.baked {
		if bakedSlug, ok := imagebake.BakedSlug(def); !ok || bakedSlug != r.Slug {
			return ev, fmt.Errorf("the catalog entry %s bakes a checkout of another repository, and a rebuild of it would clone %s into that path under the same tag", pluginwire.Printable(e.Name), pluginwire.Printable(r.Repo))
		}
	}
	// The context the entry names, for the entry that names one: the digest and
	// the commit the copy staged beside the Dockerfile, read from the bucket
	// and never from the repository, which is what its rebuild is pinned to
	// rather than the record's own (D1401).
	if e.Source.Context != "" {
		hashKey, err := config.CatalogContextHashKey(e.Name)
		if err != nil {
			return ev, err
		}
		staged, _, err := b.Read(ctx, hashKey)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
			return ev, fmt.Errorf("the catalog entry %s names the build context %s but has no staged context digest at %s, which is what a rebuild pins", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Context), hashKey)
		case err != nil:
			return ev, fmt.Errorf("reading %s: %w", hashKey, err)
		}
		commitKey, err := config.CatalogContextCommitKey(e.Name)
		if err != nil {
			return ev, err
		}
		stagedCommit, _, err := b.Read(ctx, commitKey)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
			return ev, fmt.Errorf("the catalog entry %s names the build context %s but has no staged context commit at %s, which is the commit a rebuild pins", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Context), commitKey)
		case err != nil:
			return ev, fmt.Errorf("reading %s: %w", commitKey, err)
		}
		ev.contextSHA256, ev.contextCommit = string(staged), string(stagedCommit)
	}
	return ev, nil
}

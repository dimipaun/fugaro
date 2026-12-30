package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_job_model.go is plan task J4 of docs/job-model (D3602): the step
// around the workflow-to-entry mapping IM7 writes. The mapping IS the switch: a
// launch targets the profile job of the entry it names. D3604's four pieces no
// longer gate it, because J5d-a removed the per-account job a withheld mapping
// fell back to. Old jobs and their accounts stay (J5a retires them) and one line
// says the runs in flight are untouched.

// jobModelSwitch keeps the mapping IM7 wrote and reports whether this run
// turned the switch on. It is called right after migrateJobModelImages, so the
// mapping it names is the one this run computed.
func (e *initEngine) jobModelSwitch(ctx context.Context) bool {
	o := e.r.o
	if e.lc == nil || o.planOnly || o.forget || o.printVars {
		return false
	}
	// The jobs serve the merged map, so the entries other machines published are
	// checked and counted with this file's own.
	var published projectpolicy.Policy
	if p, _, err := e.r.policyMemo().read(ctx, e.lc); err == nil && p != nil {
		published = *p
	}
	images := workflowImagesForPublish(e.lc, published.WorkflowImages)
	if len(images) == 0 {
		return false
	}
	// The mapping is kept whatever D3604's pieces say: since J5d-a every launch
	// runs on a profile job and a workflow the node does not map is refused, so
	// a dropped map strands the project (the App-key piece alone is never on).
	// An unbuilt image is only named: the build update started is what fixes it.
	unbuilt, err := unbuiltCatalogEntries(ctx, e.lc, published.ImageCatalog, jobModelMappedEntries(images))
	switch {
	case err != nil:
		e.r.warn(fmt.Sprintf("reading the catalog build records failed (%s); whether every mapped image is built is not checked",
			oneLineCLI(err.Error())))
	case len(unbuilt) > 0 && e.r.nameUnbuiltOnce(unbuilt[0]):
		e.r.warn(fmt.Sprintf("the image of %s is not built yet: run %s image build %s",
			pluginwire.Printable(unbuilt[0]), selfCommand(), pluginwire.Printable(unbuilt[0])))
	}
	e.jobModelSwitched = true
	fmt.Fprintf(e.r.w, "job switch: launches move to the job-shape jobs (%d mapped entries); the old jobs and accounts stay and runs in flight are untouched\n",
		len(images))
	return true
}

// jobModelRoutingRelease2 is the value release 2's X3 writes into the published
// node's `migrated_release`; release 1 leaves the member unset, so a node that
// carries it is the one whose removals have run.
const jobModelRoutingRelease2 = 2

// errNoRecords is the config naming no runs bucket: no build record can exist,
// so a caller that knows that may count every entry unbuilt.
var errNoRecords = errors.New("the runs bucket, which holds the catalog build records, is not named in this config")

// unbuiltCatalogEntries is every entry no build has produced. "Prebuilt" is
// judged over the catalog ProfileJobs uses (local, else published), and the
// read is strict so a 403 is an error, never "unbuilt".
//
// A profile job deployed for an entry with no image is a launch that fails, so
// the switch waits for the build: the update that starts one (IM7's own
// startJobModelBuilds) is the one that makes the next update switch.
//
// The record lives at the project's key (gcp.CatalogRecordKey), with a
// fallback to the slug of any repository the project declares — not only the
// workflow's own, since D3608 folds identical sources into one entry built
// from one of the repositories it is defined in, and doctor's catalog check
// reads the record the same way (entrySlugs). An entry with no record
// anywhere is unbuilt.
//
// A mapped entry whose image this installation already holds and no build
// produces — the prebuilt default entry writeDefaultCatalogEntry writes, which
// a plain or clone workflow now maps onto (AS6, D3680, R7) — is not waited for:
// no build was ever going to record it, so waiting would drop the whole mapping
// (jobModelPrebuiltEntries).
func unbuiltCatalogEntries(ctx context.Context, lc *localcfg.Config, published *config.Catalog, entries []string) ([]string, error) {
	url := recordReadURL(lc)
	if url == "" {
		return nil, errNoRecords
	}
	b, err := openRecordBucket(ctx, url)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	slugs := jobModelRecordSlugs(lc)
	prebuilt := jobModelPrebuiltEntries(lc, published)
	var out []string
	for _, entry := range entries {
		if prebuilt[entry] {
			continue
		}
		keys, err := gcp.CatalogRecordReadKeys(slugs, entry)
		if err != nil {
			continue
		}
		built := false
		for _, key := range keys {
			_, _, err = b.ReadStrict(ctx, key)
			if errors.Is(err, blobx.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			built = true
			break
		}
		if !built {
			out = append(out, entry)
		}
	}
	return out, nil
}

// unbuiltCatalogEntry is the first of unbuiltCatalogEntries, judged over the
// local catalog alone.
func unbuiltCatalogEntry(ctx context.Context, lc *localcfg.Config, entries []string) (string, error) {
	got, err := unbuiltCatalogEntries(ctx, lc, nil, entries)
	if err != nil || len(got) == 0 {
		return "", err
	}
	return got[0], nil
}

// jobModelPrebuiltEntries is the entries the mapping may name whose image this
// installation already holds and no Fugaro build produces, so the gate owes no
// build record for them: an entry the project's catalog states as a prebuilt
// image reference (catalog.BuildsImage), and config.DefaultCatalogEntry itself
// where the catalog defines no entry of that name — the shared job then runs
// the installation's base image (projectJobImage), which is prebuilt too.
//
// writeDefaultCatalogEntry writes that default entry as the base image
// reference, so a plain or clone workflow AS6 maps onto it (D3680, R7) is one
// nothing will ever build: without this exemption the gate would wait on a
// record that never comes and drop the whole mapping.
func jobModelPrebuiltEntries(lc *localcfg.Config, published *config.Catalog) map[string]bool {
	out := map[string]bool{}
	cat := lc.ImageCatalogEffective(published)
	defined := cat != nil && slices.ContainsFunc(cat.Entries, func(x config.Entry) bool {
		return x.Name == config.DefaultCatalogEntry
	})
	if !defined {
		out[config.DefaultCatalogEntry] = true
	}
	if cat == nil {
		return out
	}
	for _, entry := range cat.Entries {
		if !catalog.BuildsImage(entry) {
			out[entry.Name] = true
		}
	}
	return out
}

// jobModelRecordSlugs is where the mapped entries' build records may live: the
// slug of each mapping's own repository first, then every repository this
// project declares.
func jobModelRecordSlugs(lc *localcfg.Config) []string {
	var out []string
	add := func(slug string) {
		if slug != "" && !slices.Contains(out, slug) {
			out = append(out, slug)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(lc.WorkflowImages)) {
		repo, _, ok := projectpolicy.CutWorkflowImageKey(key)
		if !ok {
			continue
		}
		provider, path, ok := strings.Cut(repo, "/")
		if !ok {
			continue
		}
		if slug, err := task.Slug(provider, path); err == nil {
			add(slug)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(lc.Repos)) {
		if slug, err := task.Slug(lc.Repos[name].Provider, name); err == nil {
			add(slug)
		}
	}
	return out
}

// jobModelMappedEntries is the entries a mapping names, sorted and with no
// duplicate: two workflows of one repository fold onto one entry, and the entry
// is checked for a build once.
func jobModelMappedEntries(m map[string]string) []string {
	var out []string
	for _, entry := range slices.Sorted(maps.Values(m)) {
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return out
}

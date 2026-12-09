package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_job_model.go is plan task J4 of docs/job-model (D3602, D3604 as
// amended): the enforcement gate around the workflow-to-entry mapping IM7
// writes.
//
// The mapping IS the switch. A launch resolves the catalog entry its workflow
// runs from it and, only where it names one, targets the profile job J2b
// deployed for that pair; a workflow the mapping does not name keeps the
// per-account job it ran on before (project_job.go). So the mapping is what
// moves launches, and the gate is what keeps it from moving them too early.
//
// D3604's order is the whole of the gate: the switch ships after
// launcher-does-not-mint, secrets-brokering's switch, the App key served by the
// service (#907) with KS16, and model-credentials-routing release 2. Until an
// installation records all four, a run that landed on a profile job would be a
// run whose grants, credentials and routing the release has not moved yet —
// which is why this is an enforcement and not a nicety: an early switch strips
// a run of what it needs.
//
// Each piece is read from the installation's own records, and nothing here is a
// version check: a record that cannot be read skips the switch naming the read
// that failed, because the piece it would have answered about is one this run
// does not know is there.
//
// Old jobs and their accounts stay (J5a is what retires them, one release
// later) and one line says the runs in flight are untouched.

// jobModelSwitchPiece is one of D3604's four pieces as this installation's own
// records answer it: on, off, or a read that failed. name is what a person is
// told the switch waits on, and it is the plan's own spelling of the piece —
// never an internal name (CLAUDE.md, reporting).
type jobModelSwitchPiece struct {
	name    string
	on      bool
	readErr error
}

// jobModelSwitch keeps or drops the workflow-to-entry mapping IM7 wrote, and
// reports whether this run turned the switch on.
//
// A mapping this run keeps is one every one of the four pieces is recorded for
// and every entry it names has a built image; anything less drops the whole map
// — a written map with no entry is how a published one is taken away on purpose
// (workflowImagesForPublish), so a project that switched too early, or one
// whose piece has since gone, is put back on the per-account jobs by the same
// update that carries the reason.
//
// It is called right after migrateJobModelImages, in the same step, so the
// mapping it judges is the one this run computed and the config it drops has
// not been published yet.
func (e *initEngine) jobModelSwitch(ctx context.Context) bool {
	o := e.r.o
	if e.lc == nil || o.planOnly || o.forget || o.printVars {
		return false
	}
	if len(e.lc.WorkflowImages) == 0 {
		return false
	}
	// The pieces that are off are gathered and named in ONE line: D3604's order
	// is a chain, so an installation usually lacks several at once, and what a
	// person needs is the whole list to work through rather than the first piece
	// the loop reached. A piece whose record could not be read is not one of
	// them — nothing says it is missing — so it keeps its own line, naming the
	// read that failed.
	var missing []string
	blocked := false
	for _, p := range e.jobModelSwitchPieces(ctx) {
		switch {
		case p.readErr != nil:
			blocked = true
			e.r.warn(fmt.Sprintf("the job switch waits, and reading %s failed (%s): launches stay on the per-account jobs",
				p.name, oneLineCLI(p.readErr.Error())))
		case !p.on:
			blocked = true
			missing = append(missing, p.name)
		}
	}
	if len(missing) > 0 {
		// No tail saying launches stay on the per-account jobs: with all four
		// pieces named the line is already long, and the pieces themselves are
		// what a person has to act on -- the rest of the gate's lines and the
		// release that ships a piece are where the consequence is written.
		e.r.warn("shared job: missing " + strings.Join(missing, ", "))
	}
	if blocked {
		e.dropJobModelMapping()
		return false
	}
	entry, err := e.jobModelUnbuiltEntry(ctx)
	switch {
	case err != nil:
		e.dropJobModelMapping()
		e.r.warn(fmt.Sprintf("the job switch waits, and reading the catalog build records failed (%s): launches stay on the per-account jobs",
			oneLineCLI(err.Error())))
		return false
	case entry != "":
		e.dropJobModelMapping()
		e.r.warn(fmt.Sprintf("the job switch waits on the image of %s, which no build has produced yet: run %s image build %s",
			pluginwire.Printable(entry), selfCommand(), pluginwire.Printable(entry)))
		return false
	}
	e.jobModelSwitched = true
	fmt.Fprintf(e.r.w, "job switch: launches move to the profile jobs (%d mapped entries); the old jobs and accounts stay and runs in flight are untouched\n",
		len(e.lc.WorkflowImages))
	return true
}

// jobModelSwitchPieces is D3604's four pieces, each read from this
// installation's own records and each answered on its own: a piece read here
// that failed never hides the state of the three beside it, so one update names
// everything a person has left to fix.
func (e *initEngine) jobModelSwitchPieces(ctx context.Context) []jobModelSwitchPiece {
	return []jobModelSwitchPiece{
		e.launcherDoesNotMint(),
		e.secretsBrokeringOn(),
		jobModelAppKeyServed(),
		e.modelRoutingMigrated(ctx),
	}
}

// launcherDoesNotMint is piece one as LM14's own record answers it: the
// installation root's tfvars say the launcher no longer mints a run's identity,
// which is what makes the run's identity the credentials service's to issue.
func (e *initEngine) launcherDoesNotMint() jobModelSwitchPiece {
	const name = "launcher-does-not-mint"
	doc, err := e.jobModelInstallationVars()
	if err != nil {
		return jobModelSwitchPiece{name: name, readErr: err}
	}
	off, err := infra.PeopleMinterOff(doc)
	if err != nil {
		return jobModelSwitchPiece{name: name, readErr: err}
	}
	return jobModelSwitchPiece{name: name, on: off}
}

// jobModelInstallationVars is the installation root's tfvars as this run finds
// them: the document recordedCredentialsImage reads for the same root, without
// that function's credentials-service filter — the key read here is beside the
// service's block and outlives it.
//
// A workdir is read first (the document as some stage of this run left it, else
// the snapshot prepare took), and a run without one reads the file the last
// update left, which is the checks' own case.
func (e *initEngine) jobModelInstallationVars() ([]byte, error) {
	switch {
	case e.wd != nil:
		now, err := e.wd.Vars()
		if err != nil {
			return nil, err
		}
		if len(now) > 0 {
			return now, nil
		}
		return e.wd.PrevVars, nil
	case e.lc != nil:
		dir, err := infra.InstallationWorkdir(os.Getenv, e.lc.GCPProject)
		if err != nil {
			return nil, err
		}
		return infra.ReadWorkdirVars(dir, "installation")
	}
	return nil, nil
}

// secretsBrokeringOn is piece two as the project's own records answer it: the
// installation has opted into the credentials service (the block the update that
// deployed it wrote) and every repository the mapping moves records that the
// service holds what its runs would ask it for (R12's two facts,
// ProviderKeysServedOn and StageAccountServedOn).
//
// Both halves are the switch's own, and the second is not the first spelled
// again: a project that deployed the service for one repository serves no other
// until that repository's root is re-applied, and a run of one it does not
// serve reaches for the key its job mounts.
//
// It is asked of the repositories the mapping moves and not of the project, and
// that is the whole point: a profile job mounts no credential of its own
// (infra's profile jobs), so a workflow the mapping moves whose repository the
// service does not serve is a run with nothing to authenticate with — the early
// switch this gate exists to stop. One served repository elsewhere in the
// project answers for none of them.
//
// The mapping is judged whole rather than key by key, because a mapping with
// some workflows moved and their repository's others left behind is mixing job
// models inside one repository, which the plan declines (D3604). So an unserved
// repository blocks the switch, and the line names it.
func (e *initEngine) secretsBrokeringOn() jobModelSwitchPiece {
	const name = "secrets-brokering's switch"
	if !e.credentialsServiceInstalled() {
		return jobModelSwitchPiece{name: name}
	}
	if repo, unserved := jobModelUnservedRepo(e.lc); unserved {
		return jobModelSwitchPiece{name: name + " for " + repo}
	}
	return jobModelSwitchPiece{name: name, on: true}
}

// jobModelUnservedRepo is the first repository the mapping moves that the
// credentials service does not serve, as this config spells it, and whether
// there is one.
//
// A repository is served when its own record says so; a repository this config
// does not list at all is not served, because nothing recorded the switch for
// it. An empty mapping has no repository to be unserved by, which the gate's
// own early return already covers.
func jobModelUnservedRepo(lc *localcfg.Config) (string, bool) {
	for _, key := range slices.Sorted(maps.Keys(lc.WorkflowImages)) {
		canonical, _, ok := projectpolicy.CutWorkflowImageKey(key)
		if !ok {
			continue
		}
		name := projectpolicy.RepoName(canonical)
		entry, ok := lc.RepoFor(name)
		if ok && (entry.ProviderKeysServedOn() || entry.StageAccountServedOn()) {
			continue
		}
		return name, true
	}
	return "", false
}

// jobModelAppKeyServed is piece three: the GitHub App's private key is a
// credential the credentials service holds and the job's own account has given
// up (#907, C2.3), which needs the key in ServiceHeldSecretNames (C2.2's own
// release) and the model class served to a shared job (KS16).
//
// Both are read from the shipped lists rather than from a record, and that is
// the piece's whole nature: neither is per installation, so an installation has
// nothing to record — the release either carries them or does not.
func jobModelAppKeyServed() jobModelSwitchPiece {
	const name = "the App key served by the service (#907)"
	return jobModelSwitchPiece{
		name: name,
		on: config.IsServiceHeldSecretName(config.GitHubAppKeySecret) &&
			config.SharedJobServesClass(config.SharedJobClassModel),
	}
}

// modelRoutingMigrated is piece four as the published node answers it:
// model-credentials-routing release 2's OWN migration marker, and not the
// node's `model_routing` member. That member is release 1's marker — RT4
// publishes it, and presence is the whole of what the credentials service reads
// (credsvc's `migrated`) — so the key alone would let the switch move launches
// onto the profile jobs for an installation whose release-2 removals (X1-X5,
// X8, X10) have not landed, the early switch D3604's order forbids.
//
// The member release 2's X3 writes is `migrated_release`, set as it empties the
// retired members in place (R25); release 1 leaves it unset, so an installation
// migrated to release 1 alone stays off here until that task lands.
//
// A project that has published no node at all has not migrated, which is the
// answer for a node that is not there rather than a read to hide.
func (e *initEngine) modelRoutingMigrated(ctx context.Context) jobModelSwitchPiece {
	const name = "model-credentials-routing release 2"
	// Through the run's memo, not repoPolicyRead directly: the migration just
	// before this gate reads the same node through it, and a second read here
	// would reach the database twice for one update.
	p, _, err := e.r.policyMemo().read(ctx, e.lc)
	if err != nil {
		return jobModelSwitchPiece{name: name, readErr: err}
	}
	on := p != nil && p.ModelRouting != nil && p.ModelRouting.MigratedRelease >= jobModelRoutingRelease2
	return jobModelSwitchPiece{name: name, on: on}
}

// jobModelRoutingRelease2 is the value release 2's X3 writes into the published
// node's `migrated_release`; release 1 leaves the member unset, so a node that
// carries it is the one whose removals have run.
const jobModelRoutingRelease2 = 2

// dropJobModelMapping takes the mapping out of this run's config: a written map
// with no entry, which is the one spelling that takes a published map away
// (localcfg's WorkflowImages, workflowImagesForPublish), never a nil.
func (e *initEngine) dropJobModelMapping() {
	e.lc.WorkflowImages = map[string]string{}
}

// jobModelUnbuiltEntry is the first catalog entry the mapping names whose image
// no build has produced, and the empty string when every one of them is built.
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
func (e *initEngine) jobModelUnbuiltEntry(ctx context.Context) (string, error) {
	url := recordReadURL(e.lc)
	if url == "" {
		return "", errors.New("the runs bucket, which holds the catalog build records, is not named in this config")
	}
	b, err := openRecordBucket(ctx, url)
	if err != nil {
		return "", err
	}
	defer b.Close()
	slugs := e.jobModelRecordSlugs()
	prebuilt := e.jobModelPrebuiltEntries()
	for _, entry := range jobModelMappedEntries(e.lc.WorkflowImages) {
		if prebuilt[entry] {
			continue
		}
		keys, err := gcp.CatalogRecordReadKeys(slugs, entry)
		if err != nil {
			continue
		}
		built := false
		for _, key := range keys {
			_, _, err = b.Read(ctx, key)
			if errors.Is(err, blobx.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			built = true
			break
		}
		if !built {
			return entry, nil
		}
	}
	return "", nil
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
func (e *initEngine) jobModelPrebuiltEntries() map[string]bool {
	out := map[string]bool{}
	cat := e.lc.ImageCatalogEffective(nil)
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
func (e *initEngine) jobModelRecordSlugs() []string {
	var out []string
	add := func(slug string) {
		if slug != "" && !slices.Contains(out, slug) {
			out = append(out, slug)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(e.lc.WorkflowImages)) {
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
	for _, name := range slices.Sorted(maps.Keys(e.lc.Repos)) {
		if slug, err := task.Slug(e.lc.Repos[name].Provider, name); err == nil {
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

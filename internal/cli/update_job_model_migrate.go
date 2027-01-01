package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// update_job_model_migrate.go is plan task IM7 of docs/job-model (D3606 as
// amended, D3608, D3609, D3610, D3614), widened by plan task AS6 of
// docs/always-shared (D3680): `fugaro update` maps every workflow onto a
// catalog entry — one that carries an image definition of its own becomes an
// entry the migration builds, and every other takes the entry `catalog.JobImage`
// resolves, or the project's default image where the resolver answers SourceRepo
// or SourceBase — records which entry each workflow runs in the project layer,
// starts the build of every entry the catalog gained, and offers the workflow's
// own cleanup as a line — never a prompt, and never something a run waits for.
//
// It runs before the converge loop, beside writeDefaultCatalogEntry: the
// catalog and the mapping are part of this machine's config, which the policy
// stage publishes later in the same run, so the node carries the mapping by the
// time the update ends.
//
// Nothing here changes a run. The image a launch targets is resolved from
// repo_images by the release that launches per-repository jobs, and the map
// written here is read by the profile-job launcher alone (F29) — which is what
// lets the migration land while runs are in flight (the HARD RULE). The build
// it starts is the build the entry needs; a build that cannot start is one line
// naming the entry, and the next `fugaro update` tries again.

// jobModelEntry is one catalog entry the migration folded a workflow onto:
// what it is built from, the repository whose file it tracks, and whether this
// run added it.
type jobModelEntry struct {
	Name      string
	Source    config.Source
	Repo      string // the repository the entry is built from (D3614)
	Canonical string
	New       bool
}

// jobModelMapping is one workflow's entry, which is what the project layer
// records: the repository and workflow a launch resolves, the entry it runs,
// and the cleanup its fugaro.yaml is owed.
type jobModelMapping struct {
	Repo      string
	Provider  string
	Canonical string
	Workflow  string
	Entry     string
	// Named is the entry the workflow's own image_name: already names, "" when
	// it names none: the file of a workflow that pins its entry needs no line
	// from jobModelLines, because the mapping is only the record the deployer
	// reads (D4195) and there is nothing to add.
	Named string
	// Cleanup is what the workflow's own fugaro.yaml drops or changes once the
	// mapping is what decides its image, with the values it carries. A workflow
	// that newly maps (AS6) is owed none: it states no image definition of its
	// own, so the mapping decides its job and its file is left as it is.
	Cleanup []string
}

// jobModelInput is what the mapping is computed over: the catalog the project
// has, the repository-to-image map and which keyspace it is in, and the backend
// the resolver judges a docker tag against (catalog.JobImage). It is one value
// so the step and the tests name the same facts, and so the resolver is asked
// the way the launcher and the deployer ask it (F21).
type jobModelInput struct {
	Catalog        *config.Catalog
	RepoImages     map[string]string
	FromRepoImages bool
	Backend        catalog.Backend
	// NodeDefault is the published node's default entry, "" when none is read;
	// Keys is the workflow_images map in effect.
	NodeDefault string
	Keys        map[string]string
}

// jobModelSkip is one workflow the migration could not map, with the reason it
// is a line and not a failure: a workflow that keeps the image it runs today is
// the state the migration leaves a project in when it cannot read what the
// workflow's entry would be (the HARD RULE on update).
type jobModelSkip struct {
	Repo     string
	Workflow string
	Reason   string
}

// migrateJobModelImages is the step. The guard is writeDefaultCatalogEntry's,
// one member over: the door, because this is the upgrade's step and a
// plan-only, --print-vars or forget run writes nothing. The session needs no
// guard of its own: a coding agent's session reads no repository (D3352), so
// the plan below is empty there and nothing is written. The installation's
// outputs are not read either: the step writes this machine's config and starts
// a catalog build, and it runs before the installation stage that fills them in.
func (e *initEngine) migrateJobModelImages(ctx context.Context) {
	r, o := e.r, e.r.o
	if e.lc == nil || !o.runsUpdatePreamble() || o.planOnly || o.forget || o.printVars {
		return
	}
	if p, _, err := r.policyMemo().read(ctx, e.lc); err == nil && p != nil {
		r.policyMemo().warnUnknown(r.warn)
		defer e.settleWorkflowImages(ctx, p)()
		e.dropUnenrolledMappings(p)
	}
	views := e.jobModelViews(ctx)
	if len(views) == 0 {
		return
	}
	// The published node, for the reason writeDefaultCatalogEntry reads it: a
	// catalog the project publishes and this config does not hold is not one to
	// write into — an entry added here would replace it rather than join it.
	p, _, err := r.policyMemo().read(ctx, e.lc)
	if err != nil && !olderPolicyNode(err) {
		cause := policyReadErr(err)
		r.withheld(
			lineWithCause("no workflow was mapped: policy not read; fix that and run `"+selfCommand()+" update` again: ", cause),
			fmt.Sprintf("the project's published policy could not be read (%s)", oneLineCLI(cause.Error())))
		return
	}
	var published *config.Catalog
	if p != nil {
		published = p.ImageCatalog
	}
	if e.lc.ImageCatalog == nil && published != nil && len(published.Entries) > 0 {
		r.warn("no workflow was mapped: the project publishes an image catalog this config does not hold; nothing to do")
		return
	}
	images, fromRepoImages := e.lc.RepoImagesEffective(p)
	var publishedImages projectpolicy.WorkflowImages
	if p != nil {
		publishedImages = p.WorkflowImages
	}
	in := jobModelInput{
		Catalog:        e.lc.ImageCatalogEffective(published),
		RepoImages:     images,
		FromRepoImages: fromRepoImages,
		Backend:        catalog.Backend(e.lc.Backend()),
		NodeDefault:    p.DefaultEntry(),
		Keys:           e.lc.WorkflowImagesEffective(publishedImages),
	}
	// An enrolment publishes this catalog in the same run, and must write no key
	// the next one would drop.
	if o.door == reposAddDoorName {
		in.NodeDefault = jobModelDefaultEntry(in)
	}
	entries, mappings, baseKeys, skips, warnings := jobModelPlans(views, in)
	e.dropRedundantMappings(baseKeys, p)
	for _, s := range skips {
		r.warn(fmt.Sprintf("%s: workflows.%s keeps the image it runs today (%s)", pluginwire.Printable(s.Repo), pluginwire.Printable(s.Workflow), s.Reason))
	}
	for _, w := range warnings {
		r.warn(w)
	}
	if len(mappings) == 0 {
		return
	}
	// The config carries what this run decided: the entries the catalog gained,
	// and the workflow-to-entry mapping the profile-job launcher reads. Both are
	// written before the policy stage publishes the node, and the local config
	// is written by the run's own writeConfig like every other key.
	//
	// The catalog is created only when an entry is appended to it: a mapping
	// alone creates none, because an empty written catalog is the D1140
	// spelling that takes a published one away (a project with no catalog maps
	// every plain workflow without gaining an entry), and writeDefaultCatalogEntry's
	// nil guard no longer holds for a catalog this step made non-nil.
	added := 0
	for _, en := range entries {
		if !en.New {
			continue
		}
		if e.lc.ImageCatalog == nil {
			e.lc.ImageCatalog = &config.Catalog{}
		}
		e.lc.ImageCatalog.Entries = append(e.lc.ImageCatalog.Entries, config.Entry{Name: en.Name, Source: en.Source})
		added++
	}
	for _, m := range mappings {
		key, err := projectpolicy.WorkflowImageKey(m.Provider, m.Repo, m.Workflow)
		if err != nil {
			r.warn(fmt.Sprintf("%s: workflows.%s was not mapped (%s)", pluginwire.Printable(m.Repo), pluginwire.Printable(m.Workflow), oneLineCLI(err.Error())))
			continue
		}
		e.lc.MapWorkflowImage(key, m.Entry)
	}
	e.jobModelLines(mappings, len(entries), added)
	e.startJobModelBuilds(ctx, entries)
}

// jobModelLines prints the mapping and the cleanup each repository's
// fugaro.yaml is owed, one line per repository.
//
// The cleanup is a line and not a write (D3606 as amended): applying a diff to
// another repository is an operator step, and the run works without it, because
// the mapping is what the next release's launches read. `image_name`, the
// definition it replaces, `baked` for a shared workflow, and the two keys the
// profile retires (resources:, rebuild:) are named with the values they carry,
// so a person reading the line knows what leaves the file and what the workflow
// runs instead (D3609).
func (e *initEngine) jobModelLines(mappings []jobModelMapping, entries, added int) {
	w := e.r.w
	var order []string
	byRepo := map[string][]string{}
	for _, m := range mappings {
		// A workflow whose own file already names this entry is owed no line:
		// the mapping is only the record the deployer reads (D4195), and there
		// is nothing to add to the file. One that builds its own image or picks
		// its entry through needs: is owed the line below.
		if m.Named == m.Entry && len(m.Cleanup) == 0 {
			continue
		}
		if _, ok := byRepo[m.Repo]; !ok {
			order = append(order, m.Repo)
		}
		line := "workflows." + pluginwire.Printable(m.Workflow) + ": add image_name: " + m.Entry
		if len(m.Cleanup) > 0 {
			line += "; " + strings.Join(m.Cleanup, "; ")
		}
		byRepo[m.Repo] = append(byRepo[m.Repo], line)
	}
	for _, repo := range order {
		fmt.Fprintf(w, "%s: %s\n", pluginwire.Printable(repo), strings.Join(byRepo[repo], " | "))
	}
	fmt.Fprintf(w, "mapped %d workflows onto %d catalog entries (%d new); nothing has to be applied for runs to work, and the lines above are optional cleanup\n",
		len(mappings), entries, added)
}

// startJobModelBuilds starts the build of every entry this run added, so the
// job the next release deploys finds its image built (J4). It is best-effort
// like every step of this family: an entry whose build cannot start here — a
// catalog build that refuses a submission from this checkout, a session under
// the managed gate — is one line naming the entry and the command that builds
// it, and the update goes on.
//
// Four at a time, the number the images stage rebuilds at (catalogRebuildAtOnce,
// D3444): a first migration on a project with several repositories starts one
// build per entry, and a build is waited for, so a serial sweep would put the
// whole project's images one after another inside the run.
func (e *initEngine) startJobModelBuilds(ctx context.Context, entries []jobModelEntry) {
	r, o := e.r, e.r.o
	var fresh []jobModelEntry
	for _, en := range entries {
		if en.New {
			fresh = append(fresh, en)
		}
	}
	if len(fresh) == 0 {
		return
	}
	if o.noBuild {
		for _, en := range fresh {
			if !r.nameUnbuiltOnce(en.Name) {
				continue
			}
			r.warn(fmt.Sprintf("the entry %s is not built: run %s image build %s", en.Name, selfCommand(), en.Name))
		}
		return
	}
	// Every nested command and its own flag set is built before the first
	// goroutine starts: pflag's AddFlag writes the *Flag it is handed, and the
	// flags handed to it here are the run's own (rebuildCatalog's own reason).
	// A build's output is not printed — the entry's record and the Cloud Build
	// console carry it, and a failure is one warning line, not a log.
	subs := make([]*cobra.Command, len(fresh))
	outs := make([]bytes.Buffer, len(fresh))
	for i := range fresh {
		sub := &cobra.Command{Use: r.cmd.Use}
		sub.Flags().AddFlagSet(r.cmd.Flags())
		sub.SetIn(r.cmd.InOrStdin())
		sub.SetOut(&outs[i])
		sub.SetErr(&outs[i])
		sub.SetContext(ctx)
		subs[i] = sub
	}
	// The builds are waited for, and before the first stage the early line says so.
	defer e.showEarly("Building images")()
	errs := make([]error, len(fresh))
	slots := make(chan struct{}, catalogRebuildAtOnce)
	var wg sync.WaitGroup
	for i, en := range fresh {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = catalogRebuild(subs[i], en.Name, imageBuildOptions{cloud: o.cloud, lc: e.lc})
		}()
	}
	wg.Wait()
	for i, en := range fresh {
		if errs[i] != nil {
			r.warn(fmt.Sprintf("the entry %s was added and nothing built it yet (%s): run %s image build %s from a checkout of %s",
				en.Name, oneLineCLI(errs[i].Error()), selfCommand(), en.Name, pluginwire.Printable(en.Repo)))
		}
	}
}

// jobModelViews reads the project's enrolled repositories, then asks each for
// the Dockerfiles its own workflows name: naming an entry by content (D3608,
// D3614) needs the file's bytes, and a workflow's dockerfile: is known only
// once its fugaro.yaml is parsed. A repository that read fails is unread, as a
// stage sees one.
//
// It reads without the run's list memo, so that the stages' list is built with
// their own extra paths; what it fetches is shared with them (Reads).
func (e *initEngine) jobModelViews(ctx context.Context) []repoView {
	in := enrolledIn{LC: e.lc, Reads: &e.reposState, ExtraPaths: updateExtraPaths, InRun: true, PublishedLayer: true}
	views, _ := enrolledRepos(ctx, in)
	want := map[string][]string{}
	at := map[string]int{}
	for i, v := range views {
		missing := slices.DeleteFunc(jobModelDockerfilePaths(v), func(path string) bool {
			_, ok := v.Files[path]
			return ok
		})
		if len(missing) > 0 {
			want[v.Repo], at[v.Repo] = missing, i
		}
	}
	if len(want) == 0 {
		return views
	}
	got, err := e.reposState.readPathsOnce(ctx, want, enrolledReadOpener(&cloudEnv{lc: e.lc, enrolledInRun: true}))
	if err != nil {
		// The caller's own cancellation: nothing was read.
		return nil
	}
	for _, r := range got {
		v := &views[at[r.Repo]]
		if r.Unread != "" {
			*v = enrolledView(r, nil, nil)
			continue
		}
		if v.Files == nil {
			v.Files = map[string][]byte{}
		}
		maps.Copy(v.Files, enrolledFiles(r.Extra))
	}
	return views
}

// jobModelDockerfilePaths is every Dockerfile path v's workflows name, sorted
// and deduplicated: one read of one file answers every workflow that names it.
func jobModelDockerfilePaths(v repoView) []string {
	if !v.Read() || v.Cfg == nil {
		return nil
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(v.Cfg.Workflows)) {
		if w := v.Cfg.Workflows[name]; jobModelWorkflow(w) && w.Dockerfile != "" {
			out = append(out, w.Dockerfile)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// jobModelWorkflow reports whether the migration gives this workflow an entry
// of its own: it carries an image definition — a dockerfile: or an image:
// block — rather than running one of the project's entries. A workflow that
// states none is mapped all the same, to the entry the resolver gives it (AS6);
// this one decides whether the migration creates a catalog entry for it.
func jobModelWorkflow(w config.Workflow) bool {
	return w.Dockerfile != "" || !w.Image.IsZero()
}

// jobModelPlans is the whole decision, taken over the project's repositories
// and the catalog they have: one entry per distinct source, one mapping per
// workflow, one skip per workflow it could not map, and the warnings the
// resolver wrote for a workflow it answered SourceRepo or SourceBase for.
//
// A workflow with a dockerfile: becomes a dockerfile entry on that repository,
// at its default branch, with the repository as the build's context: it keeps
// tracking the file and the context rather than a copy of them (D3610), so a
// commit to the repository reaches the image the way it does today. A workflow
// with no dockerfile: becomes an inline entry holding the Dockerfile Fugaro
// renders for its image: block — what this read can know of the same template
// the derived image is built from (IM3 takes the derived image out of the
// deploy path).
//
// Identical sources fold into one entry, built from the first repository in
// canonical order: the others mapped to it trust that repository's writers
// (D3614). An entry is named after the Dockerfile's path, or after the workflow
// when there is no Dockerfile, and never after the repository (D3608); the
// source's digest is appended, so two different files at one path are two
// entries and a rerun of the same read reuses the entry the run before wrote.
//
// Every other workflow maps to the entry catalog.JobImage resolves for it — its
// image_name:, the tag-cover rule over its needs:, or the project's map (AS6,
// D3680) — so that a launch, which reads this map to pick a profile job, moves
// every workflow and not only the ones with an image of their own. A workflow
// the resolver answers SourceRepo or SourceBase for runs the project's default
// image (projectJobImage), so it maps to the default entry's name, and the
// warnings the resolver wrote for it — the entry choice's, the baked-only keys
// it ignored — ride back out with the mapping. Such a workflow is owed no
// cleanup: it states no image definition of its own, and the mapping, not its
// file, is what decides its job. A workflow that does state one keeps the path
// above, so the resolver's defaultSetAside warning — owed to a workflow whose
// own image its job keeps (definesOwnImage) — is not this path's to carry.
func jobModelPlans(views []repoView, in jobModelInput) (entries []jobModelEntry, mappings, baseKeys []jobModelMapping, skips []jobModelSkip, warnings []string) {
	byFold := map[string]int{}    // fold key -> index in entries
	byName := map[string]string{} // entry name -> fold key it was taken for
	// The project's default entry, resolved once: every workflow the resolver
	// answers SourceRepo or SourceBase for maps to it.
	defaultEntry := jobModelDefaultEntry(in)
	nodeDefault := cmp.Or(in.NodeDefault, config.DefaultCatalogEntry)
	for _, v := range jobModelOrder(views) {
		canonical, cerr := projectpolicy.Canonical(v.Provider, v.Repo)
		// A key of a workflow the repository no longer has resolves for no
		// launch; a repository this run did not read keeps all of its keys.
		if cerr == nil {
			for _, key := range slices.Sorted(maps.Keys(in.Keys)) {
				if repo, wf, ok := projectpolicy.CutWorkflowImageKey(key); ok && repo == canonical {
					if _, there := v.Cfg.Workflows[wf]; !there {
						baseKeys = append(baseKeys, jobModelMapping{Repo: v.Repo, Provider: v.Provider, Canonical: canonical, Workflow: wf})
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(v.Cfg.Workflows)) {
			w := v.Cfg.Workflows[name]
			if cerr != nil {
				skips = append(skips, jobModelSkip{Repo: v.Repo, Workflow: name, Reason: oneLineCLI(cerr.Error())})
				continue
			}
			if !jobModelWorkflow(w) {
				entry, warns, err := jobModelResolvedEntry(v, w, in, defaultEntry)
				if err != nil {
					skips = append(skips, jobModelSkip{Repo: v.Repo, Workflow: name, Reason: oneLineCLI(err.Error())})
					continue
				}
				warnings = append(warnings, warns...)
				m := jobModelMapping{
					Repo: v.Repo, Provider: v.Provider, Canonical: canonical,
					Workflow: name, Entry: entry, Named: w.ImageName,
				}
				// A workflow is left to the launch — its key is dropped — when the
				// key says what the launch resolves anyway: ProfileJobEntries
				// declares the published default's job whatever the map says.
				if workflowKeyRedundant(w, entry, defaultEntry, nodeDefault) {
					baseKeys = append(baseKeys, m)
					continue
				}
				mappings = append(mappings, m)
				continue
			}
			src, content, slug, err := jobModelSource(v, name, w)
			if err != nil {
				skips = append(skips, jobModelSkip{Repo: v.Repo, Workflow: name, Reason: oneLineCLI(err.Error())})
				continue
			}
			fold := jobModelFoldKey(src, content)
			at, ok := byFold[fold]
			if !ok {
				entry, added := jobModelName(in.Catalog, byName, slug, fold, src)
				if entry == "" {
					skips = append(skips, jobModelSkip{
						Repo: v.Repo, Workflow: name,
						Reason: "the catalog already holds an entry under every name this workflow's image could take",
					})
					continue
				}
				byName[entry] = fold
				byFold[fold] = len(entries)
				entries = append(entries, jobModelEntry{Name: entry, Source: src, Repo: v.Repo, Canonical: canonical, New: added})
				at = len(entries) - 1
			}
			mappings = append(mappings, jobModelMapping{
				Repo: v.Repo, Provider: v.Provider, Canonical: canonical,
				Workflow: name, Entry: entries[at].Name, Cleanup: jobModelCleanup(w),
			})
		}
	}
	return entries, mappings, baseKeys, skips, warnings
}

// settleWorkflowImages brings this config's workflow_images in line with the
// node before the run maps anything: the entries a person took out are dropped,
// and where the node has moved since this file was written from it, the node's
// value replaces the file's for an entry the two name differently (D854). The
// func it returns names those once the run's own mapping is done.
func (e *initEngine) settleWorkflowImages(ctx context.Context, published *projectpolicy.Policy) func() {
	own, node := e.lc.WorkflowImages, published.WorkflowImages
	var differ []string
	for key, entry := range node {
		if mine, ok := own[key]; ok && mine != entry {
			differ = append(differ, key)
		}
	}
	behind := own != nil && (len(own) == 0 || len(differ) > 0) && e.policyMoved(ctx)
	if line := dropRemovedWorkflowImages(ctx, e.path, e.lc, node, behind); line != "" {
		e.r.noteShown(line)
	}
	for _, key := range differ {
		if !behind {
			break
		}
		// A line dropped or moved above already follows the project config.
		if e.lc.WorkflowImages[key] == own[key] {
			e.lc.TakeWorkflowImage(key, node[key])
		}
	}
	return func() {
		slices.Sort(differ)
		for _, key := range differ {
			mine := e.lc.WorkflowImages[key]
			switch {
			case mine == "" || e.lc.WorkflowImageMapped(key):
			case mine == node[key]:
				e.r.note(fmt.Sprintf("workflow_images[%s]: took the published %s", pluginwire.Printable(key), pluginwire.Printable(node[key])))
			default:
				e.r.noteShown(fmt.Sprintf("workflow_images[%s]: this config's %s replaces the published %s", pluginwire.Printable(key), pluginwire.Printable(mine), pluginwire.Printable(node[key])))
			}
		}
	}
}

// policyMoved is whether the published node is past the generation this file
// was written from. A node that cannot be read counts as moved: the answer
// that takes nothing away from it.
func (e *initEngine) policyMoved(ctx context.Context) bool {
	if e.lc.PolicyGeneration == "" {
		return false
	}
	lc, db, err := budgetDBFor(ctx, e.lc)
	if err != nil {
		return true
	}
	etag, _, _, err := readPolicyNode(ctx, db, lc)
	return err != nil || etag != e.lc.PolicyGeneration
}

// dropRedundantMappings deletes the keys the launch resolves without (see
// workflowKeyRedundant) and the keys of workflows a read repository no longer
// has, from this config and from the node the policy stage publishes next.
func (e *initEngine) dropRedundantMappings(baseKeys []jobModelMapping, published *projectpolicy.Policy) {
	var node projectpolicy.WorkflowImages
	if published != nil {
		node = published.WorkflowImages
	}
	held := e.lc.WorkflowImagesEffective(node)
	for _, m := range baseKeys {
		key, err := projectpolicy.WorkflowImageKey(m.Provider, m.Repo, m.Workflow)
		if err != nil {
			continue
		}
		if _, ok := held[key]; ok {
			e.lc.DropWorkflowImage(key, node[key])
		}
	}
}

// dropUnenrolledMappings deletes the keys of repositories the published
// allow-list no longer admits: `repos rm` leaves a published map's keys, and
// a key left behind keeps a profile job deployed for nothing. A node with no
// allow-list says nothing about enrolment, so nothing is dropped from it.
func (e *initEngine) dropUnenrolledMappings(published *projectpolicy.Policy) {
	for _, line := range dropUnenrolledWorkflowImages(e.lc, published) {
		e.r.note(line)
	}
}

// dropUnenrolledWorkflowImages is the rule itself, shared with `project policy
// publish`; it returns one line per key it dropped.
func dropUnenrolledWorkflowImages(lc *localcfg.Config, published *projectpolicy.Policy) (lines []string) {
	if published == nil || len(published.AllowRepos) == 0 {
		return nil
	}
	// A Bitbucket project pattern admits what only a lookup can tell: keep all.
	for _, a := range published.AllowRepos {
		if _, _, _, ok := projectpolicy.ProjectPattern(a); ok {
			return nil
		}
	}
	// A repository this machine still lists is read below and mapped again:
	// dropping its key here would only print a removal the run undoes.
	listed := map[string]bool{}
	for name, r := range lc.Repos {
		if c, err := projectpolicy.Canonical(r.Provider, enrolledRepoName(name)); err == nil {
			listed[strings.ToLower(c)] = true
		}
	}
	var gone []string
	for key := range lc.WorkflowImagesEffective(published.WorkflowImages) {
		repo, _, ok := projectpolicy.CutWorkflowImageKey(key)
		if !ok || projectpolicy.AdmitRepo(published.AllowRepos, repo) || listed[strings.ToLower(repo)] {
			continue
		}
		gone = append(gone, key)
	}
	slices.Sort(gone)
	for _, key := range gone {
		lc.DropWorkflowImage(key, published.WorkflowImages[key])
		lines = append(lines, fmt.Sprintf("workflow_images[%s]: removed, its repository is not enrolled", pluginwire.Printable(key)))
	}
	return lines
}

// jobModelResolvedEntry is the entry a workflow with no image definition of its
// own runs, asked of the one resolver (catalog.JobImage, F21) with the same
// facts the launcher and the deployer ask it: the catalog, the repository map,
// the workflow's reference and needs, and the backend. A catalog entry is the
// entry it resolves; anything else — SourceRepo or SourceBase — is the
// project's default image, whose entry name defaultEntry is, because a shared
// job runs projectJobImage and not the repository's derived image or the base
// (R7). The warnings the resolver wrote for it ride back with the mapping; its
// defaultSetAside warning is not among them, because that one needs an image
// definition of the workflow's own (definesOwnImage) and this path is for a
// workflow that states none.
func jobModelResolvedEntry(v repoView, w config.Workflow, in jobModelInput, defaultEntry string) (string, []string, error) {
	return jobImageEntry(jobImageRequestOf(in.Catalog, in.RepoImages, in.FromRepoImages,
		in.Backend, v.Provider, v.Repo, w), defaultEntry)
}

// jobModelDefaultEntry is the name of the entry a workflow runs when the
// resolver answers SourceRepo or SourceBase for it: the project's default image
// (projectJobImage). It is catalog.JobImage's own answer for a job that names
// no entry, so this mapping and the deployer's shared-job image cannot come
// apart, and config.DefaultCatalogEntry when the project's catalog names no
// default — the name every profile job carries whatever the mapping says
// (projectpolicy.ProfileJobEntries).
func jobModelDefaultEntry(in jobModelInput) string {
	return jobImageDefaultEntry(in.Catalog, in.Backend)
}

// workflowKeyRedundant reports whether a workflow's key says nothing the launch
// does not resolve anyway: the workflow's file pins no entry and no image of its
// own, and the entry it resolves is the default both in this run's catalog and
// in the published node, whose job ProfileJobEntries declares without the key.
func workflowKeyRedundant(w config.Workflow, entry, planDefault, nodeDefault string) bool {
	return !jobModelWorkflow(w) && !jobModelPinsEntry(w) && entry == planDefault && entry == nodeDefault
}

// jobModelPinsEntry reports whether the workflow's own file is what picks the
// entry it runs: image_name: or needs:. Such an entry no project configuration
// but that line names, so no launch could resolve it without the key — one of
// the two ways a key survives the drop (D3931, F20).
func jobModelPinsEntry(w config.Workflow) bool {
	return w.ImageName != "" || len(w.Needs) > 0
}

// jobModelCleanup is what one workflow's own fugaro.yaml drops once the mapping
// decides its image (D3609): image_name: is added, and resources: and rebuild:
// are dropped with the values they carry, because the workflow runs on the
// project's default profile and the entry's own build is when its image is
// rebuilt. A shared checkout became a baked one here until the checkout mode
// retired (CF2c, D3440).
func jobModelCleanup(w config.Workflow) []string {
	var out []string
	// The definition image_name: replaces goes first, and it is not optional:
	// a workflow that states its own image: or dockerfile: beside a catalog
	// reference is refused whole (D1155, validateCatalogRef), so a line that
	// added image_name: and left the definition would be a diff that cannot be
	// applied.
	switch {
	case w.Dockerfile != "":
		out = append(out, "drop dockerfile: "+pluginwire.Printable(w.Dockerfile))
	case !w.Image.IsZero():
		out = append(out, "drop image:")
	}
	if w.Resources.CPU != 0 || w.Resources.Memory != "" {
		out = append(out, fmt.Sprintf("drop resources (cpu: %d, memory: %s)", w.Resources.CPU, pluginwire.Printable(w.Resources.Memory)))
	}
	if values := jobModelRebuildValues(w.Rebuild); len(values) > 0 {
		out = append(out, "drop rebuild ("+strings.Join(values, ", ")+")")
	}
	return out
}

// jobModelRebuildValues names the rebuild keys a workflow states, with their
// values, in the order the key is written in fugaro.yaml.
func jobModelRebuildValues(r config.Rebuild) []string {
	var out []string
	if r.Check != "" {
		out = append(out, "check: "+pluginwire.Printable(r.Check))
	}
	if r.MaxAge.Set {
		out = append(out, "max_age: "+r.MaxAge.Duration.String())
	}
	if r.Lockfiles != nil {
		out = append(out, fmt.Sprintf("lockfiles: %t", *r.Lockfiles))
	}
	if r.Base != nil {
		out = append(out, fmt.Sprintf("base: %t", *r.Base))
	}
	if len(r.Paths) > 0 {
		out = append(out, "paths: "+pluginwire.Printable(strings.Join(r.Paths, ", ")))
	}
	return out
}

// jobModelOrder is the project's repositories in canonical order, which is the
// order that decides which repository a folded entry is built from (D3614), and
// which drops every repository this run could not read or parse: a stage plans
// from neither (R13).
func jobModelOrder(views []repoView) []repoView {
	out := make([]repoView, 0, len(views))
	for _, v := range views {
		if v.Read() && v.Cfg != nil {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b repoView) int {
		ca, ea := projectpolicy.Canonical(a.Provider, a.Repo)
		cb, eb := projectpolicy.Canonical(b.Provider, b.Repo)
		switch {
		case ea == nil && eb == nil:
			return strings.Compare(ca, cb)
		case ea != nil && eb != nil:
			return strings.Compare(a.Provider+"\x00"+a.Repo, b.Provider+"\x00"+b.Repo)
		case ea != nil:
			return 1
		default:
			return -1
		}
	})
	return out
}

// jobModelSource is the source of one workflow's entry, and the readable half
// of its name.
func jobModelSource(v repoView, name string, w config.Workflow) (src config.Source, content []byte, slug string, err error) {
	if w.Dockerfile != "" {
		data, ok := v.Files[w.Dockerfile]
		if !ok {
			return config.Source{}, nil, "", fmt.Errorf("its Dockerfile %s was not read", pluginwire.Printable(w.Dockerfile))
		}
		return config.Source{
			Kind:    config.SourceDockerfile,
			Repo:    v.Repo,
			Path:    w.Dockerfile,
			Branch:  v.Branch,
			Context: "./",
		}, data, jobModelSlug(w.Dockerfile, name), nil
	}
	in := image.RenderInput{Workflow: name, Base: config.BaseKind, Image: w.Image, Version: Version}
	// The two inputs this read can know without a working tree: the workflow's
	// own tools decide whether mise is installed, and its secrets are mounted
	// into the warm-up and setup steps. What needs the checkout — the package
	// manager's warm-up, the lockfiles and the key-file layer — is not here, and
	// the derived image leaves the deploy path in IM3.
	in.Mise = len(w.Image.Tools) > 0
	for _, s := range w.Secrets {
		in.Secrets = append(in.Secrets, s.Env)
	}
	data, err := image.Render(in)
	if err != nil {
		return config.Source{}, nil, "", err
	}
	return config.Source{Kind: config.SourceInline, Inline: string(data)}, data, name, nil
}

// jobModelFoldKey is what identical sources fold under: the bytes the entry is
// built from, and the context they are read in. Two repositories whose
// Dockerfile is byte for byte the same fold into one entry; two that differ do
// not, and neither do a dockerfile entry and an inline one.
//
// The path is not part of it for a dockerfile source: two repositories whose
// same-content file sits at different paths are one image, and the entry keeps
// the path of the repository it is built from (D3614).
func jobModelFoldKey(src config.Source, content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// jobModelEntryMaxSlug bounds the readable half of an entry's name, so that the
// name and the widest digest together fit config.ValidCatalogName's 40
// characters.
const jobModelEntryMaxSlug = 40 - 1 - 12

// jobModelSlug is the readable half of a migrated entry's name: the Dockerfile
// path with its extension dropped and every byte outside [a-z0-9] folded into
// one hyphen, or the workflow's own name when the workflow names no Dockerfile
// (D3608). The repository is never part of it.
func jobModelSlug(dockerfile, workflow string) string {
	p := strings.TrimSuffix(strings.TrimPrefix(dockerfile, "./"), "/")
	if i := strings.LastIndexByte(p, '.'); i > strings.LastIndexByte(p, '/') {
		p = p[:i]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(p) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = workflow
	}
	if len(out) > jobModelEntryMaxSlug {
		out = strings.Trim(out[:jobModelEntryMaxSlug], "-")
	}
	if out == "" {
		return "entry"
	}
	return out
}

// jobModelName is the entry's name: the slug and as much of the source's digest
// as it takes to name one entry. A name the catalog already holds with this same
// source is reused, which is the fold a rerun finds; a name another source holds
// is stepped over by widening the digest, so a migration never lands on an entry
// a person wrote. It answers "" when every name this source could take is taken,
// which is one skip line and not a failure.
func jobModelName(cat *config.Catalog, byName map[string]string, slug, fold string, src config.Source) (name string, added bool) {
	for _, n := range []int{8, 12} {
		candidate := slug + "-" + fold[:n]
		if held, ok := byName[candidate]; ok {
			if held == fold {
				return candidate, false
			}
			continue
		}
		switch e, exists := jobModelCatalogEntry(cat, candidate); {
		case exists && e.Source == src:
			return candidate, false
		case !exists:
			return candidate, true
		}
	}
	return "", false
}

// jobModelCatalogEntry is the catalog's entry of that name, and whether it holds
// one.
func jobModelCatalogEntry(cat *config.Catalog, name string) (config.Entry, bool) {
	if cat == nil {
		return config.Entry{}, false
	}
	for _, e := range cat.Entries {
		if e.Name == name {
			return e, true
		}
	}
	return config.Entry{}, false
}

package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// jobModelDockerfileYAML is one repository whose web workflow builds its image
// from a Dockerfile of its own: the state IM7 migrates, and the one every
// installation with a `dockerfile:` key is in.
const jobModelDockerfileYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    dockerfile: docker/web.Dockerfile\n" +
	"    commands: { build: sh build.sh, test: sh test.sh }\n"

// jobModelImageYAML is a repository whose web workflow carries an image: block
// and no Dockerfile: its entry is the Dockerfile Fugaro renders for those
// settings, which is the derived image IM3 takes out of the deploy path.
const jobModelImageYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    image: { apt: [jq], setup: [echo hi] }\n" +
	"    commands: { build: sh build.sh, test: sh test.sh }\n"

const jobModelDockerfile = "FROM scratch\nRUN echo hi\n"

// jobModelView is one enrolled repository as the migration reads it: its
// fugaro.yaml, and the Dockerfiles its workflows name, read at the default
// branch the way repofiles answers them.
func jobModelView(provider, repo, yaml string, files map[string]string) repoView {
	var extras []repofiles.Extra
	for _, path := range sortedKeys(files) {
		extras = append(extras, repofiles.Extra{Path: path, Files: []repofiles.File{{Path: path, Data: []byte(files[path])}}})
	}
	return enrolledView(repofiles.Repo{
		Repo: repo, Provider: provider, Branch: "main",
		YAML: []byte(yaml), Extra: extras,
	}, nil, nil)
}

// useJobModelRepos stands the project's enrolled list in for the reader the
// migration makes it with: one readable view per repository, each answered for
// every read the step makes.
func useJobModelRepos(t *testing.T, views ...repoView) {
	t.Helper()
	stubEnrolledRepos(t, func(context.Context, enrolledIn) ([]repoView, []string) { return views, nil })
}

// recordJobModelBuilds stands the build submission in for the seam the images
// stage uses (catalogRebuild): what is asserted is which entries the migration
// asked to build, never a Cloud Build. It is asked from the goroutines the
// builds run in, so the record is written under a lock and read through the
// function it returns.
func recordJobModelBuilds(t *testing.T) func() []string {
	t.Helper()
	old := catalogRebuild
	var mu sync.Mutex
	var built []string
	catalogRebuild = func(_ *cobra.Command, name string, _ imageBuildOptions) error {
		mu.Lock()
		defer mu.Unlock()
		built = append(built, name)
		return nil
	}
	t.Cleanup(func() { catalogRebuild = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(built)
	}
}

// entryNames is the catalog's entries by name, for a test that reads what the
// migration wrote.
func entryNames(cat *config.Catalog) []string {
	if cat == nil {
		return nil
	}
	var out []string
	for _, e := range cat.Entries {
		out = append(out, e.Name)
	}
	return out
}

// jobModelReaderYAML is the same repository as the fixture above, spelled for
// the reader's own rig: a project and a provider the local config agrees with,
// so the read is the one `fugaro update` makes and not a repository it refuses.
const jobModelReaderYAML = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n" +
	"workflows:\n  web:\n    dockerfile: docker/web.Dockerfile\n    commands: { build: sh b.sh, test: sh t.sh }\n"

// The migration reads a workflow's Dockerfile in the run's own pass: it asks
// the reader for the paths its workflows name (enrolledIn.ExtraPaths), so the
// bytes a migrated entry's name is folded from are read once per repository
// rather than by a read of the whole project (contract-repos.md §Extra files).
func TestMigrationReadsWorkflowDockerfiles(t *testing.T) {
	lc := enrolledLC(map[string]localcfg.Repo{
		"acme/app": {Provider: gitprov.KindGitHub, BaseBranch: "main"},
	})
	stubEnrolledRead(t, nil, enrolledFakeOpener(map[string]gitprov.Provider{
		"github/acme/app": held("acme/app", map[string]string{"docker/web.Dockerfile": jobModelDockerfile}, jobModelReaderYAML),
	}))

	views, _ := readEnrolledRepos(context.Background(), enrolledIn{
		LC: lc, ExtraPaths: []string{"docker/web.Dockerfile"},
	})
	if len(views) != 1 || !views[0].Read() {
		t.Fatalf("the read answered %+v, want the one repository it lists", views)
	}
	if got := string(views[0].Files["docker/web.Dockerfile"]); got != jobModelDockerfile {
		t.Errorf("the view holds %q for docker/web.Dockerfile, want the Dockerfile the workflow names: a caller's extra path is read in the run's own pass", got)
	}
}

// The offer is a diff and not a prompt (D3606 as amended, D3609): it names the
// entry the workflow points at, the definition image_name: replaces — which has
// to leave, because a workflow that states both is refused — and every value of
// the two keys the profile retires. The checkout mode is not one of them: it
// retires whole (CF2c, D3440) and nothing offers to change it.
func TestCleanupLineNamesWhatLeaves(t *testing.T) {
	lockfiles := false
	got := strings.Join(jobModelCleanup(config.Workflow{
		Dockerfile: "docker/web.Dockerfile",
		Resources:  config.Resources{CPU: 2, Memory: "4Gi"},
		Rebuild:    config.Rebuild{Check: "off", MaxAge: config.Duration{Duration: 48 * time.Hour, Set: true}, Lockfiles: &lockfiles, Paths: []string{"go.mod", "web/**"}},
	}), "; ")
	want := "drop dockerfile: docker/web.Dockerfile; " +
		"drop resources (cpu: 2, memory: 4Gi); drop rebuild (check: off, max_age: 48h0m0s, lockfiles: false, paths: go.mod, web/**)"
	if got != want {
		t.Errorf("the offered cleanup is %q, want %q", got, want)
	}
	// A workflow whose image: block the entry was rendered from: the block goes
	// the same way, and the rest of the file is the workflow's own.
	if got := strings.Join(jobModelCleanup(config.Workflow{}), "; "); got != "" {
		t.Errorf("a workflow that states nothing is owed %q, want nothing", got)
	}
}

// The mapping is published, which is the whole point of writing it: the
// launcher reads the project's node and not one machine's config, so a workflow
// this run mapped is mapped for every machine the release after this runs on —
// while a project that maps no workflow publishes a node without the key (the
// keep rule, one member over from repo_images').
func TestWorkflowImagesReachThePublishedPolicy(t *testing.T) {
	const key = "github/acme/app/web"
	const entry = "docker-web-1a2b3c4d"
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		WorkflowImages: map[string]string{key: entry},
	}
	pol, _, _, err := buildProjectPolicy(lc, []string{"github/acme/app"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if got := pol.WorkflowImages[key]; got != entry {
		t.Errorf("the published policy maps %s to %q, want %q", key, got, entry)
	}
	if err := projectpolicy.ValidWorkflowImages(pol.WorkflowImages); err != nil {
		t.Errorf("the published map is one its own reader refuses: %v", err)
	}
	// This file says nothing: the node's map is kept, which is what lets a
	// second machine publish without taking the first one's mapping away.
	node := projectpolicy.WorkflowImages{key: entry}
	if got := workflowImagesForPublish(&localcfg.Config{Name: "acme"}, node); got[key] != entry {
		t.Errorf("a config that maps nothing published %v, want the node's own map", got)
	}
	// This file says nothing is mapped: the node's map goes, which is the only
	// way a mapping a person wants gone can leave the project.
	if got := workflowImagesForPublish(&localcfg.Config{Name: "acme", WorkflowImages: map[string]string{}}, node); got != nil {
		t.Errorf("a config that writes an empty map published %v, want none", got)
	}
}

// The task's own acceptance: a workflow with a dockerfile: gets a catalog entry
// named after that Dockerfile's path, the workflow's entry is recorded under
// the project layer's per-workflow key, the entry's source keeps tracking the
// repository's file and context rather than a copy of them (D3610), and the
// entry's build is started so the next release's job finds it built.
func TestUpdateMapsWorkflowImages(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	// The step runs before the installation stage composes the outputs, so it
	// reads none: an update is the whole upgrade, and a mapping that waited for
	// them would never be written by the run that has to write it.
	e.r.res.Outputs = nil
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML,
		map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	built := recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	names := entryNames(e.lc.ImageCatalog)
	if len(names) != 1 {
		t.Fatalf("the catalog holds %v, want the one entry the workflow's Dockerfile becomes\n%s", names, e.r.w.(*syncBuf).String())
	}
	entry, ok := jobModelCatalogEntry(e.lc.ImageCatalog, names[0])
	if !ok {
		t.Fatalf("the catalog has no entry %q", names[0])
	}
	want := config.Source{
		Kind: config.SourceDockerfile, Repo: "acme/app",
		Path: "docker/web.Dockerfile", Branch: "main", Context: "./",
	}
	if entry.Source != want {
		t.Errorf("the entry's source is %+v, want %+v: a migrated entry keeps tracking the repository's Dockerfile and context", entry.Source, want)
	}
	if got, want := e.lc.WorkflowImages["bitbucket/acme/app/web"], names[0]; got != want {
		t.Errorf("workflow_images[bitbucket/acme/app/web] = %q, want %q", got, want)
	}
	if got := built(); len(got) != 1 || got[0] != names[0] {
		t.Errorf("the builds started are %v, want [%s]: a new entry's image is built so the next release's job finds it", got, names[0])
	}
	out := e.r.w.(*syncBuf).String()
	line := "workflows.web: add image_name: " + names[0] + "; drop dockerfile: docker/web.Dockerfile"
	if !strings.Contains(out, line) {
		t.Errorf("the run does not offer the cleanup %q:\n%s", line, out)
	}
}

// Every entry the migration adds is built, and each once: the builds run four
// at a time (catalogRebuildAtOnce), so the entries are the run's own and the
// count is not — a first migration leaves nothing behind for the next release's
// job to find unbuilt (J4).
func TestEveryNewEntryIsBuilt(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	useJobModelRepos(t,
		jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML,
			map[string]string{"docker/web.Dockerfile": "FROM scratch\nRUN echo app\n"}),
		jobModelView("bitbucket", "acme/api", jobModelDockerfileYAML,
			map[string]string{"docker/web.Dockerfile": "FROM scratch\nRUN echo api\n"}),
		jobModelView("bitbucket", "acme/web", jobModelDockerfileYAML,
			map[string]string{"docker/web.Dockerfile": "FROM scratch\nRUN echo web\n"}))
	built := recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	want := entryNames(e.lc.ImageCatalog)
	if len(want) != 3 {
		t.Fatalf("the catalog holds %v, want one entry per distinct Dockerfile", want)
	}
	if got := built(); len(got) != 3 {
		t.Fatalf("the builds started are %v, want the three entries", got)
	}
	for _, name := range want {
		if !slices.Contains(built(), name) {
			t.Errorf("the entry %s was added and no build was started for it: %v", name, built())
		}
	}
}

// The fold: two repositories whose Dockerfile is byte for byte the same become
// one entry, built from the first repository in canonical order, and both
// workflows are mapped to it (D3608, D3614).
func TestIdenticalSourcesFold(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	same := map[string]string{"docker/web.Dockerfile": jobModelDockerfile}
	useJobModelRepos(t,
		jobModelView("bitbucket", "acme/web", jobModelDockerfileYAML, same),
		jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML, same))
	built := recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	names := entryNames(e.lc.ImageCatalog)
	if len(names) != 1 {
		t.Fatalf("the catalog holds %v, want one entry for the identical sources", names)
	}
	entry, _ := jobModelCatalogEntry(e.lc.ImageCatalog, names[0])
	if entry.Source.Repo != "acme/app" {
		t.Errorf("the folded entry is built from %q, want acme/app: the first repository in canonical order", entry.Source.Repo)
	}
	for _, key := range []string{"bitbucket/acme/app/web", "bitbucket/acme/web/web"} {
		if got := e.lc.WorkflowImages[key]; got != names[0] {
			t.Errorf("workflow_images[%s] = %q, want %q", key, got, names[0])
		}
	}
	if got := built(); len(got) != 1 {
		t.Errorf("the builds started are %v, want the entry once: two workflows of one source are one image", got)
	}
}

// An entry is named after the Dockerfile's path, or after the workflow when the
// workflow names no Dockerfile, and never after the repository — the name
// reaches a registry tag and a job name, and a repository that is migrated,
// renamed or folded must not carry it into either (D3608).
func TestEntryNeverNamedAfterRepo(t *testing.T) {
	plans := func(views ...repoView) ([]jobModelEntry, []jobModelMapping) {
		entries, mappings, _, skips, _ := jobModelPlans(views, jobModelInput{})
		if len(skips) != 0 {
			t.Fatalf("the migration skipped %+v", skips)
		}
		return entries, mappings
	}

	entries, _ := plans(jobModelView("bitbucket", "acme/zeta-service", jobModelDockerfileYAML,
		map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	if len(entries) != 1 {
		t.Fatalf("entries = %v, want the one the workflow's Dockerfile becomes", entries)
	}
	fromPath := entries[0].Name
	for _, word := range []string{"acme", "zeta", "service", "zeta-service"} {
		if strings.Contains(fromPath, word) {
			t.Errorf("the entry %q carries the repository's own name (%q): an entry is named after the Dockerfile's path or the workflow", fromPath, word)
		}
	}
	if !strings.HasPrefix(fromPath, "docker-web-") {
		t.Errorf("the entry is %q, want a name built from the Dockerfile's path (docker/web.Dockerfile)", fromPath)
	}

	entries, _ = plans(jobModelView("bitbucket", "acme/zeta-service", jobModelImageYAML, nil))
	if len(entries) != 1 {
		t.Fatalf("entries = %v, want the one the workflow's image: block becomes", entries)
	}
	fromWorkflow := entries[0].Name
	for _, word := range []string{"acme", "zeta", "service"} {
		if strings.Contains(fromWorkflow, word) {
			t.Errorf("the entry %q carries the repository's own name (%q): a workflow with no Dockerfile is named after the workflow", fromWorkflow, word)
		}
	}
	if !strings.HasPrefix(fromWorkflow, "web-") {
		t.Errorf("the entry is %q, want a name built from the workflow (web)", fromWorkflow)
	}
	if entries[0].Source.Kind != config.SourceInline {
		t.Errorf("the entry's source is %q, want the rendered Dockerfile an image: workflow becomes", entries[0].Source.Kind)
	}
}

// The plain workflows AS6 maps: one that names nothing at all, one that asks
// for a tag, and one that clones. None carries an image definition of its own,
// so the migration creates no entry for it.
const jobModelPlainYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    commands: { build: sh build.sh, test: sh test.sh }\n"

const jobModelNeedsYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    needs: [node]\n    commands: { build: sh build.sh, test: sh test.sh }\n"

const jobModelCloneYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    checkout: clone\n    commands: { build: sh build.sh, test: sh test.sh }\n"

// jobModelInlineEntry is one catalog entry the resolver can choose: an inline
// source, so the entry is one this project builds rather than a prebuilt image.
func jobModelInlineEntry(name string, tags []string, def bool) config.Entry {
	return config.Entry{Name: name, Tags: tags, Default: def,
		Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}}
}

// TestUpdateMapsEveryWorkflow is AS6's red step and its whole point: a plain
// baked workflow — one that names no dockerfile:, image:, image_name: or
// needs: — is mapped all the same, to the entry the one resolver gives it
// (D3680). It creates no catalog entry and starts no build: there is no image
// of its own to migrate, and the mapping, not its fugaro.yaml, is what decides
// the job it runs.
//
// The key stays here because the catalog's marked default is not the base
// entry and the published node does not mark it yet: nothing but the key
// declares that entry's job, and dropping it would leave every launch of the
// workflow refused (F20). The
// key a workflow the resolver places on the base entry carries is dropped
// (D3931 as D4193 amends it), which TestUpdateRecordsNoPlainWorkflowKey pins.
func TestUpdateMapsEveryWorkflow(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil))
	built := recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	// The resolver's answer for a workflow that names no entry and needs no
	// tag is the catalog's default entry.
	if got := e.lc.WorkflowImages["bitbucket/acme/plain/web"]; got != "tools" {
		t.Errorf("workflow_images[bitbucket/acme/plain/web] = %q, want the catalog's default entry tools\n%s", got, e.r.w.(*syncBuf).String())
	}
	if names := entryNames(e.lc.ImageCatalog); len(names) != 1 || names[0] != "tools" {
		t.Errorf("the catalog holds %v, want the one entry it had: a workflow with no image of its own creates none", names)
	}
	if got := built(); len(got) != 0 {
		t.Errorf("the builds started are %v, want none: no entry was added", got)
	}
	out := e.r.w.(*syncBuf).String()
	if line := "workflows.web: add image_name: tools"; !strings.Contains(out, line) {
		t.Errorf("the run does not map the workflow:\n%s", out)
	}
	// A newly mapped workflow is owed no cleanup: it states no image definition
	// the mapping replaces.
	if line := "workflows.web: add image_name: tools;"; strings.Contains(out, line) {
		t.Errorf("the run offers a cleanup for a workflow that states no image definition:\n%s", out)
	}
	// A second update changes nothing: the migration is idempotent, so a plain
	// workflow already mapped stays on the same entry and adds no catalog entry.
	before := entryNames(e.lc.ImageCatalog)
	e.migrateJobModelImages(t.Context())
	if got := e.lc.WorkflowImages["bitbucket/acme/plain/web"]; got != "tools" {
		t.Errorf("a second update moved the workflow to %q, want the same entry tools", got)
	}
	if after := entryNames(e.lc.ImageCatalog); !slices.Equal(before, after) {
		t.Errorf("a second update changed the catalog from %v to %v", before, after)
	}
}

// TestUpdateWritesNoEmptyCatalog: a project that has no catalog, whose only
// workflows are plain, gains a mapping and no catalog entry — so the migration
// must leave the catalog nil rather than write an empty one, which is the D1140
// spelling that takes a published catalog away from every machine but this one.
func TestUpdateWritesNoEmptyCatalog(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	if e.lc.ImageCatalog != nil {
		t.Fatalf("the rig gives the project a catalog (%v), so this says nothing about the empty write", e.lc.ImageCatalog)
	}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if got, ok := e.lc.WorkflowImages["bitbucket/acme/plain/web"]; ok {
		t.Errorf("workflow_images[bitbucket/acme/plain/web] = %q, want no key: the launch resolves the entry itself (D4193)", got)
	}
	if e.lc.ImageCatalog != nil {
		t.Errorf("the migration wrote a catalog %v, want nil: a mapping alone creates no entry, and an empty write takes a published catalog away", e.lc.ImageCatalog)
	}
}

// TestUnpinnedWorkflowMapsToTheResolversEntry: a workflow that names no entry
// but asks for a tag maps to the entry the tag-cover rule chooses for it
// (catalog.JobImage, D3680), and not to the default.
func TestUnpinnedWorkflowMapsToTheResolversEntry(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{
		jobModelInlineEntry("base", nil, true),
		jobModelInlineEntry("node", []string{"node"}, false),
	}}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelNeedsYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages["bitbucket/acme/app/web"]; got != "node" {
		t.Errorf("workflow_images[bitbucket/acme/app/web] = %q, want the entry the needs: match chooses (node)\n%s", got, e.r.w.(*syncBuf).String())
	}
	if names := entryNames(e.lc.ImageCatalog); len(names) != 2 {
		t.Errorf("the catalog holds %v, want the two entries it had", names)
	}
}

// TestCloneWorkflowMapsToTheDefaultEntry: a checkout: clone workflow runs the
// project's default image on a shared job (R7), so it maps to the default
// entry's name and not to the base image's own. The default entry here is not
// the base entry, so the key stays until the published node marks it default.
func TestCloneWorkflowMapsToTheDefaultEntry(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelCloneYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages["bitbucket/acme/app/web"]; got != "tools" {
		t.Errorf("workflow_images[bitbucket/acme/app/web] = %q, want the project's default entry tools, not the base image\n%s", got, e.r.w.(*syncBuf).String())
	}
	// The one warning names the checkout key the file wrote, although the
	// resolution drops it off the workflow (IM1, F9): `fugaro update` warns
	// about the same keys `fugaro validate` does, as docs/checkout.md says.
	out := e.r.w.(*syncBuf).String()
	if !strings.Contains(out, "checkout:") || !strings.Contains(out, "fugaro image add") {
		t.Errorf("update said %q, want one warning naming checkout: and the remedy", out)
	}
}

// TestRepoSourceWorkflowMapsToTheDefaultImage: a workflow the resolver answers
// SourceRepo for — the project's catalog marks no default, so there is no entry
// to give it — runs the project's default image, which is the base image with
// no catalog default (R7), named by config.DefaultCatalogEntry. That is the
// base entry, whose job projectpolicy.ProfileJobEntries declares whatever the
// map says, so the launch resolves it without a key and the migration records
// none (D3931 as D4193 amends it).
func TestRepoSourceWorkflowMapsToTheDefaultImage(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", []string{"node"}, false)}}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelPlainYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if got, ok := e.lc.WorkflowImages["bitbucket/acme/app/web"]; ok {
		t.Errorf("workflow_images[bitbucket/acme/app/web] = %q, want no key: the launch resolves the project's default entry itself (D4193)", got)
	}
	if names := entryNames(e.lc.ImageCatalog); len(names) != 1 || names[0] != "tools" {
		t.Errorf("the catalog holds %v, want the one entry it had: a SourceRepo workflow creates none", names)
	}
}

// TestUpdateKeepsAPublishedWorkflowImageForAnUnreadRepository: the node holds a
// key for a repository this run cannot read (it is not in the enrolled list the
// step reads), and the config states no map. The map the policy stage publishes
// next is the node's keys plus this run's, so a teammate's key is not lost with
// the entry's profile job.
//
// Mutation (run, restore): seed the map empty again in migrateJobModelImages.
func TestUpdateKeepsAPublishedWorkflowImageForAnUnreadRepository(t *testing.T) {
	e := unreadKeyEngine(t, nil)
	e.migrateJobModelImages(t.Context())
	got := workflowImagesForPublish(e.lc, e.r.policy.p.WorkflowImages)
	if got[unreadWorkflowKey] != "team" {
		t.Errorf("the publisher would write %v: the unread repository's key is gone", got)
	}
	if got["bitbucket/acme/app/web"] == "" {
		t.Errorf("the publisher would write %v: this run's own mapping is missing", got)
	}
}

// A key the run drops as redundant still goes when the node's other keys are
// kept.
//
// Mutation (run, restore): skip the seed's clone of the published map in
// dropRedundantMappings, or seed after it.
func TestUpdateStillDropsABaseKeyBesideAnUnreadRepositorysKey(t *testing.T) {
	e := unreadKeyEngine(t, map[string]string{baseKeyPlain: config.DefaultCatalogEntry})
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil),
		jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML, map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	e.migrateJobModelImages(t.Context())
	got := workflowImagesForPublish(e.lc, e.r.policy.p.WorkflowImages)
	if got[unreadWorkflowKey] != "team" || got["bitbucket/acme/app/web"] == "" {
		t.Errorf("the publisher would write %v: want the unread key kept and this run's mapping added", got)
	}
	if _, ok := got[baseKeyPlain]; ok {
		t.Errorf("the publisher would write %v: the redundant base key stays", got)
	}
}

const unreadWorkflowKey = "github/owner/repo-z/web"

// unreadKeyEngine is an engine whose config states no map, over a node that
// holds the key of a repository the step cannot read (plus extra), and one
// readable repository with a Dockerfile workflow.
func unreadKeyEngine(t *testing.T, extra map[string]string) *initEngine {
	t.Helper()
	e := repoJobImagesEngine(t, newInitRig(t))
	e.lc.WorkflowImages = nil
	node := projectpolicy.WorkflowImages{unreadWorkflowKey: "team"}
	maps.Copy(node, extra)
	e.r.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{WorkflowImages: node}}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML, map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	recordJobModelBuilds(t)
	return e
}

// This run's entry for a workflow wins over the one the node holds for it.
//
// Mutation (run, restore): write a mapping only when its key is absent.
func TestUpdateMappingOverridesAStalePublishedWorkflowImage(t *testing.T) {
	const key = "bitbucket/acme/app/web"
	e := unreadKeyEngine(t, map[string]string{key: "stale"})
	e.migrateJobModelImages(t.Context())
	got := workflowImagesForPublish(e.lc, e.r.policy.p.WorkflowImages)
	if got[key] == "" || got[key] == "stale" {
		t.Errorf("the publisher would write %v: want this run's entry for %s, not the node's", got, key)
	}
}

// A policy that could not be read is named with its cause and what to do.
func TestUnreadPolicySkipsTheMappingWithItsCause(t *testing.T) {
	e := unreadKeyEngine(t, nil)
	e.r.policy = policyReadOnce{done: true, err: errors.New("the database refused the read")}
	var out bytes.Buffer
	e.r.w = &out
	e.migrateJobModelImages(t.Context())
	for _, want := range []string{"the database refused the read", "fix that and run `" + selfCommand() + " update` again"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the warning does not say %q: %q", want, out.String())
		}
	}
	e = unreadKeyEngine(t, nil)
	e.r.policy = policyReadOnce{done: true, err: errors.New(strings.Repeat("the database refused the read ", 10))}
	e.r.w = &out
	e.migrateJobModelImages(t.Context())
	line := strings.ReplaceAll(e.r.res.Warnings[0], selfCommand(), "fugaro")
	if n := len([]rune(line)); n > maxMessageChars {
		t.Errorf("the warning is %d characters, want at most %d: %q", n, maxMessageChars, line)
	}
}

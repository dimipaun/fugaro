package cli

import (
	"context"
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
	}, nil)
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
// to leave, because a workflow that states both is refused — a shared checkout
// that becomes baked, and every value of the two keys the profile retires.
func TestCleanupLineNamesWhatLeaves(t *testing.T) {
	lockfiles := false
	got := strings.Join(jobModelCleanup(config.Workflow{
		Dockerfile: "docker/web.Dockerfile",
		Checkout:   config.CheckoutShared,
		Resources:  config.Resources{CPU: 2, Memory: "4Gi"},
		Rebuild:    config.Rebuild{Check: "off", MaxAge: config.Duration{Duration: 48 * time.Hour, Set: true}, Lockfiles: &lockfiles, Paths: []string{"go.mod", "web/**"}},
	}), "; ")
	want := "drop dockerfile: docker/web.Dockerfile; change checkout: shared to baked; " +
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
	pol, _, err := buildProjectPolicy(lc, []string{"github/acme/app"}, nil, false, nil)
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
		entries, mappings, skips := jobModelPlans(views, nil)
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

package cli

//fugaro:labels update

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	baseKeyPlain = "bitbucket/acme/plain/web"
)

const jobModelImageNameBaseYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    image_name: base\n    commands: { build: sh build.sh, test: sh test.sh }\n"

func baseMappingEngine(t *testing.T, yaml string, wf map[string]string, cat *config.Catalog) *initEngine {
	t.Helper()
	e := repoJobImagesEngine(t, newInitRig(t))
	e.lc.ImageCatalog = cat
	e.lc.WorkflowImages = wf
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", yaml, nil))
	recordJobModelBuilds(t)
	return e
}

// TestUpdateDropsAPlainWorkflowKeyOnTheBaseEntry: a workflow whose own file
// picks no entry and whose catalog marks none either runs the base entry, whose
// job projectpolicy.ProfileJobEntries declares whatever the map says — so the
// key is dropped and none is recorded (D3931 as D4193 amends it). A key naming
// any other entry stays, because that entry's job is declared from the key
// alone until ProfileJobEntries carries the marked default (T5, D4195);
// TestUpdateKeepsMarkedDefaultMapping and
// TestUpdateKeepsTheResolvedEntrysJobDeclared pin the two halves of that.
func TestUpdateDropsAPlainWorkflowKeyOnTheBaseEntry(t *testing.T) {
	views := []repoView{jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil)}
	_, mappings, dropped, _, _ := jobModelPlans(views, jobModelInput{})
	if len(mappings) != 0 || len(dropped) != 1 || dropped[0].Entry != config.DefaultCatalogEntry {
		t.Errorf("mappings %v, dropped %v: want no mapping recorded and the plain workflow's key dropped", mappings, dropped)
	}
}

func TestUpdateDeletesBaseMappings(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{
		baseKeyPlain:           config.DefaultCatalogEntry,
		"bitbucket/acme/o/web": "docker-web-1a2b3c4d",
	}, nil)

	e.migrateJobModelImages(t.Context())

	if _, ok := e.lc.WorkflowImages[baseKeyPlain]; ok {
		t.Errorf("the base key stays: %v", e.lc.WorkflowImages)
	}
	if e.lc.WorkflowImages["bitbucket/acme/o/web"] != "docker-web-1a2b3c4d" {
		t.Errorf("a key naming another entry went: %v", e.lc.WorkflowImages)
	}
}

// A machine whose config holds no map still publishes none of the keys this
// run deleted from the node.
func TestUpdateDeletesBaseMappingsFromThePublishedMap(t *testing.T) {
	e := repoJobImagesEngine(t, newInitRig(t))
	node := &projectpolicy.Policy{WorkflowImages: projectpolicy.WorkflowImages{
		baseKeyPlain: config.DefaultCatalogEntry, "bitbucket/acme/o/web": "docker-x",
	}}
	e.dropRedundantMappings([]jobModelMapping{{Provider: "bitbucket", Repo: "acme/plain", Workflow: "web", Entry: config.DefaultCatalogEntry}}, node)
	got := workflowImagesForPublish(e.lc, node.WorkflowImages)
	if len(got) != 1 || got["bitbucket/acme/o/web"] != "docker-x" {
		t.Errorf("the publisher would write %v, want only the other entry's key", got)
	}
}

// TestUpdateKeepsMarkedDefaultMapping: a key naming the entry the resolver
// answers stays when that entry is not the base entry (D3931 as D4193 amends
// it). The catalog marks `tools` default here, so a launch resolves `tools` for
// this workflow — and until projectpolicy.ProfileJobEntries carries the marked
// default (T5, D4195) the key is the only thing that declares `tools`'s job, so
// dropping it would refuse every launch of the workflow (F20).
func TestUpdateKeepsMarkedDefaultMapping(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{baseKeyPlain: "tools"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != "tools" {
		t.Errorf("the marked default's key is %q, want tools kept", got)
	}
}

// TestUpdateKeepsTheResolvedEntrysJobDeclared is why the key survives: the map
// is what the deployer turns into jobs (projectpolicy.ProfileJobEntries, read
// by infra.ProfileJobs and by the runner's placement), and on this branch it
// carries the catalog's marked default only through a key. A migration that
// dropped such a key would leave the entry the launch resolves with no job at
// all: every launch of the workflow refused "needs the team job: run fugaro
// update" (D4194), and that command would drop the key again and never deploy
// it — #5530's case, with `team` the marked default and a plain workflow
// running it.
func TestUpdateKeepsTheResolvedEntrysJobDeclared(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{
		jobModelInlineEntry(config.DefaultCatalogEntry, nil, false),
		jobModelInlineEntry("team", nil, true),
	}}
	e.lc.Profiles = map[string]config.JobProfile{"standard": {}}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	// The launch's own resolution for this workflow, over the config the
	// migration just wrote.
	req := jobImageRequest(e.lc, nil, config.Workflow{}, "bitbucket", "acme/plain")
	entry, _, err := jobImageEntry(req, jobImageDefaultEntry(req.Catalog, req.Backend))
	if err != nil {
		t.Fatal(err)
	}
	if entry != "team" {
		t.Fatalf("the launcher resolves %q for the plain workflow, want the catalog's marked default team", entry)
	}
	jobs, err := infra.ProfileJobs(e.lc, nil, initRunsBucket, false)
	if err != nil {
		t.Fatal(err)
	}
	want := gcp.ProfileJobName("standard", entry)
	if _, ok := jobs[want]; !ok {
		t.Fatalf("the deployer declares no job for %s, the entry the launch resolves: every launch of the workflow would be refused for it and no update would deploy it (F20): %+v", want, jobs)
	}
}

// `image_name: base` as a source entry beside another marked default is not the base job's image
// (R1), so a launch would refuse it without the key.
func TestUpdateKeepsBaseKeyBesideOtherDefault(t *testing.T) {
	e := baseMappingEngine(t, jobModelImageNameBaseYAML, map[string]string{baseKeyPlain: config.DefaultCatalogEntry},
		&config.Catalog{Entries: []config.Entry{
			jobModelInlineEntry(config.DefaultCatalogEntry, nil, false),
			jobModelInlineEntry("tools", nil, true),
		}})

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != config.DefaultCatalogEntry {
		t.Errorf("the base key is %q, want it kept beside another default: %s", got, e.r.w.(*syncBuf).String())
	}
}

// Both doors read one keep rule: a map written without the key never has it
// merged back from the node.
func TestBothPublishDoorsDropDeletedMapping(t *testing.T) {
	node := projectpolicy.WorkflowImages{baseKeyPlain: config.DefaultCatalogEntry, "bitbucket/acme/o/web": "docker-x"}
	lc := &localcfg.Config{
		Name: "acme", Budget: &localcfg.Budget{Mode: "observe"},
		WorkflowImages: map[string]string{"bitbucket/acme/o/web": "docker-x"},
	}
	if got := workflowImagesForPublish(lc, node); len(got) != 1 || got[baseKeyPlain] != "" {
		t.Errorf("the update door wrote %v", got)
	}
	pol, _, _, err := buildProjectPolicy(lc, []string{"bitbucket/acme/plain"}, &projectpolicy.Policy{WorkflowImages: node}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pol.WorkflowImages[baseKeyPlain]; ok || len(pol.WorkflowImages) != 1 {
		t.Errorf("the project door wrote %v", pol.WorkflowImages)
	}
}

const jobModelOwnImageYAML = "version: 1\nproject: " + initProjectName + "\n" +
	"git: { provider: bitbucket }\n" +
	"workflows:\n  web:\n    dockerfile: Dockerfile\n    commands: { build: sh build.sh, test: sh test.sh }\n"

// publishedDefault stands in the node the policy stage published before this
// run: its catalog marks entry as the default.
func publishedDefault(e *initEngine, entry string) {
	e.r.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
		ImageCatalog: &config.Catalog{Entries: []config.Entry{jobModelInlineEntry(entry, nil, true)}},
	}}
}

// TestUpdateDropsAKeyNamingTheMarkedDefault: ProfileJobEntries declares the
// marked default's job, so a plain workflow's key naming it is redundant once
// the published node and this run's catalog agree on that default.
func TestUpdateDropsAKeyNamingTheMarkedDefault(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{baseKeyPlain: "tools", "bitbucket/acme/o/web": "docker-x"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})
	publishedDefault(e, "tools")

	e.migrateJobModelImages(t.Context())

	if _, ok := e.lc.WorkflowImages[baseKeyPlain]; ok {
		t.Errorf("the marked default's key stays: %v", e.lc.WorkflowImages)
	}
	if e.lc.WorkflowImages["bitbucket/acme/o/web"] != "docker-x" {
		t.Errorf("a key under an unread repository went: %v", e.lc.WorkflowImages)
	}
}

// A default the node does not publish yet has no job declared without the key.
func TestUpdateKeepsAKeyWhenTheTwoDefaultsDiffer(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{baseKeyPlain: "tools"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})
	publishedDefault(e, "other")

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != "tools" {
		t.Errorf("the key is %q, want tools kept", got)
	}
}

func TestUpdateDropsTheKeyOfARemovedWorkflow(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{
		baseKeyPlain:                 config.DefaultCatalogEntry,
		"bitbucket/acme/plain/gone":  "docker-y",
		"bitbucket/acme/unread/gone": "docker-z",
	}, nil)

	e.migrateJobModelImages(t.Context())

	if _, ok := e.lc.WorkflowImages["bitbucket/acme/plain/gone"]; ok {
		t.Errorf("the removed workflow's key stays: %v", e.lc.WorkflowImages)
	}
	if e.lc.WorkflowImages["bitbucket/acme/unread/gone"] != "docker-z" {
		t.Errorf("a key under an unread repository went: %v", e.lc.WorkflowImages)
	}
}

// A workflow with an image of its own is mapped to its own entry: never dropped.
func TestUpdateKeepsAnOwnImageWorkflowsDefaultKey(t *testing.T) {
	e := baseMappingEngine(t, jobModelOwnImageYAML, nil, nil)
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelOwnImageYAML, map[string]string{"Dockerfile": "FROM scratch\n"}))

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got == "" {
		t.Errorf("no key for the own-image workflow: %v %s", e.lc.WorkflowImages, e.r.w.(*syncBuf).String())
	}
}

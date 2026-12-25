package cli

//fugaro:labels update

import (
	"strings"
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
// any other entry stays unless the published node marks it default too
// (TestUpdateDropsAKeyNamingTheMarkedDefault); the keeping halves are pinned by
// TestUpdateKeepsMarkedDefaultMapping and TestUpdateKeepsAKeyWhenTheTwoDefaultsDiffer.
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
// answers stays when that entry is not the base entry and the published node
// does not mark it default yet (D3931 as D4193 amends it): until the node
// carries that default, nothing but the key declares its job (F20).
func TestUpdateKeepsMarkedDefaultMapping(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{baseKeyPlain: "tools"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != "tools" {
		t.Errorf("the marked default's key is %q, want tools kept", got)
	}
}

// TestUpdateKeepsTheResolvedEntrysJobDeclared is the converge test: an
// installation at the previous release keeps `team`'s key (no node marks it
// default), and once the published node marks `team` default one update drops
// the key while the launch still resolves `team` and the deployer still
// declares its job (F20, #5530).
func TestUpdateKeepsTheResolvedEntrysJobDeclared(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{
		jobModelInlineEntry(config.DefaultCatalogEntry, nil, false),
		jobModelInlineEntry("team", nil, true),
	}}
	e.lc.Profiles = map[string]config.JobProfile{"standard": {}}
	e.lc.WorkflowImages = map[string]string{baseKeyPlain: "team"}
	publishedDefault(e, "team")
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if _, ok := e.lc.WorkflowImages[baseKeyPlain]; ok {
		t.Errorf("the key stays: %v", e.lc.WorkflowImages)
	}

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

// Both doors read one merge: a key this run dropped is not merged back from the
// node, and a key this config does not name stays.
func TestBothPublishDoorsDropDeletedMapping(t *testing.T) {
	node := projectpolicy.WorkflowImages{baseKeyPlain: config.DefaultCatalogEntry, "bitbucket/acme/o/web": "docker-x"}
	lc := &localcfg.Config{Name: "acme", Budget: &localcfg.Budget{Mode: "observe"}}
	lc.DropWorkflowImage(baseKeyPlain, config.DefaultCatalogEntry)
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
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil),
		repoView{Repo: "acme/unread", Provider: "bitbucket", Unread: "no access"})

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

// A pinned workflow's key is the only record of the entry its file picks.
func TestUpdateKeepsAPinnedWorkflowsDefaultKey(t *testing.T) {
	yaml := "version: 1\nproject: " + initProjectName + "\n" +
		"git: { provider: bitbucket }\n" +
		"workflows:\n  web:\n    image_name: tools\n    commands: { build: sh build.sh, test: sh test.sh }\n"
	e := baseMappingEngine(t, yaml, map[string]string{baseKeyPlain: "tools"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})
	publishedDefault(e, "tools")

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != "tools" {
		t.Errorf("the pinned workflow's key is %q, want tools kept", got)
	}
}

// A workflow still declared but skipped by the resolver keeps its key: only a
// workflow the repository no longer has loses it.
func TestUpdateKeepsTheKeyOfASkippedWorkflow(t *testing.T) {
	e := baseMappingEngine(t, jobModelOwnImageYAML, map[string]string{baseKeyPlain: "docker-x"}, nil)

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != "docker-x" {
		t.Errorf("the skipped workflow's key is %q, want docker-x kept: %s", got, e.r.w.(*syncBuf).String())
	}
	if !strings.Contains(e.r.w.(*syncBuf).String(), "keeps the image it runs today") {
		t.Errorf("the workflow was not skipped: %s", e.r.w.(*syncBuf).String())
	}
}

// TestUpdateDropsTheKeysOfAnUnenrolledRepository is the converge for an
// installation whose `repos rm` left a repository's workflow_images keys (and
// with them a profile job and an unbuilt-image warning): the update drops the
// keys of every repository the published allow-list no longer admits, and
// keeps an admitted one's.
func TestUpdateDropsTheKeysOfAnUnenrolledRepository(t *testing.T) {
	r := newInitRig(t)
	db := buildBudgetForRig(t, r)
	publishSharedNode(t, db, "bitbucket", "bitbucket/acme/plain", "bitbucket/acme/other")
	e := repoJobImagesEngine(t, r)
	e.lc.ImageCatalog = &config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, false)}}
	e.lc.WorkflowImages = map[string]string{"bitbucket/acme/other/web": "tools", "bitbucket/acme/gone/android": "tools"}
	useJobModelRepos(t, jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if _, ok := e.lc.WorkflowImages["bitbucket/acme/gone/android"]; ok {
		t.Errorf("the unenrolled repository's key stays: %v", e.lc.WorkflowImages)
	}
	if e.lc.WorkflowImages["bitbucket/acme/other/web"] != "tools" {
		t.Errorf("an enrolled repository's key went: %v", e.lc.WorkflowImages)
	}
}

// A node with no allow-list, or one with a Bitbucket project pattern only a
// lookup can decide, drops nothing.
func TestUpdateKeepsKeysItCannotJudge(t *testing.T) {
	for name, allow := range map[string][]string{
		"no allow-list":   nil,
		"project pattern": {"bitbucket/acme/Core/*"},
	} {
		t.Run(name, func(t *testing.T) {
			e := repoJobImagesEngine(t, newInitRig(t))
			e.lc.WorkflowImages = map[string]string{"bitbucket/acme/gone/android": "tools"}
			e.dropUnenrolledMappings(&projectpolicy.Policy{AllowRepos: allow})
			if e.lc.WorkflowImages["bitbucket/acme/gone/android"] != "tools" {
				t.Errorf("the key went: %v", e.lc.WorkflowImages)
			}
		})
	}
}

// A repository this machine still lists is mapped again by the same run, so
// its key stays rather than being dropped and written back every update.
func TestUpdateKeepsTheKeysOfAListedRepository(t *testing.T) {
	e := repoJobImagesEngine(t, newInitRig(t))
	e.lc.Repos = map[string]localcfg.Repo{"acme/gone": {Provider: "bitbucket"}}
	e.lc.WorkflowImages = map[string]string{"bitbucket/acme/gone/android": "tools", "bitbucket/acme/old/web": "tools"}
	e.dropUnenrolledMappings(&projectpolicy.Policy{AllowRepos: []string{"bitbucket/acme/plain"}})
	if e.lc.WorkflowImages["bitbucket/acme/gone/android"] != "tools" {
		t.Errorf("the listed repository's key went: %v", e.lc.WorkflowImages)
	}
	if _, ok := e.lc.WorkflowImages["bitbucket/acme/old/web"]; ok {
		t.Errorf("an unlisted, unadmitted repository's key stays: %v", e.lc.WorkflowImages)
	}
}

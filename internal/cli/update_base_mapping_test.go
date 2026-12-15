package cli

//fugaro:labels update

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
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

// TestUpdateRecordsNoPlainWorkflowKey: a workflow whose own file picks no entry
// is not recorded at all, and the key an earlier update wrote for it is dropped
// (D3931 as D4193 amends it). The launch resolves such a workflow's entry from
// the project's own repository map or the catalog's marked default, so a key
// naming the same entry would be a second answer to one question — and a key
// naming another entry is one no launch reads any more.
//
// The name of this test was TestUpdateMapsNoBaseEntry while the rule was "drop
// the key only where the launch would place the workflow on the base entry":
// that verdict is gone with workflowRunsTheBaseJobImage (T6).
func TestUpdateRecordsNoPlainWorkflowKey(t *testing.T) {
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

// TestUpdateDropsAKeyTheResolverAnswers: a key naming the entry the resolver
// answers anyway is dropped, whatever entry it names (D3931 as D4193 amends
// it). The catalog marks `tools` default here, so a launch resolves `tools` for
// this workflow without a key — the key is the same answer written twice, and
// the migration's own record is the config the launch reads, never a map a
// person has to keep in step with the catalog.
//
// The name of this test was TestUpdateKeepsMarkedDefaultMapping while the rule
// was "keep the key where the launch's answer and the key agree": agreement is
// what makes the key redundant now (T6).
func TestUpdateDropsAKeyTheResolverAnswers(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{baseKeyPlain: "tools"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})

	e.migrateJobModelImages(t.Context())

	if got, ok := e.lc.WorkflowImages[baseKeyPlain]; ok {
		t.Errorf("the key is %q, want it dropped: the launch resolves tools from the catalog's marked default without one", got)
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

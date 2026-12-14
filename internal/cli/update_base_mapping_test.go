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

func TestUpdateMapsNoBaseEntry(t *testing.T) {
	views := []repoView{jobModelView("bitbucket", "acme/plain", jobModelPlainYAML, nil)}
	_, mappings, dropped, _, _ := jobModelPlans(views, jobModelInput{
		OnBase: func(repoView, config.Workflow) bool { return true },
	})
	if len(mappings) != 0 || len(dropped) != 1 || dropped[0].Entry != config.DefaultCatalogEntry {
		t.Errorf("mappings %v, dropped %v: want the base workflow dropped and none recorded", mappings, dropped)
	}
	// Where a launch would not place it on base, the mapping is kept.
	_, mappings, dropped, _, _ = jobModelPlans(views, jobModelInput{})
	if len(mappings) != 1 || len(dropped) != 0 {
		t.Errorf("mappings %v, dropped %v: want the mapping kept without a base verdict", mappings, dropped)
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
	e.dropBaseMappings([]jobModelMapping{{Provider: "bitbucket", Repo: "acme/plain", Workflow: "web", Entry: config.DefaultCatalogEntry}}, node)
	got := workflowImagesForPublish(e.lc, node.WorkflowImages)
	if len(got) != 1 || got["bitbucket/acme/o/web"] != "docker-x" {
		t.Errorf("the publisher would write %v, want only the other entry's key", got)
	}
}

func TestUpdateKeepsMarkedDefaultMapping(t *testing.T) {
	e := baseMappingEngine(t, jobModelPlainYAML, map[string]string{baseKeyPlain: "tools"},
		&config.Catalog{Entries: []config.Entry{jobModelInlineEntry("tools", nil, true)}})

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages[baseKeyPlain]; got != "tools" {
		t.Errorf("the marked default's key is %q, want tools kept", got)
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

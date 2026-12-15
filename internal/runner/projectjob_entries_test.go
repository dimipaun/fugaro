package runner

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestProfileJobCandidatesIncludeTheDefaultEntry: the runner places a run on the
// name it computes from the published policy's entry set, and that set is
// projectpolicy.ProfileJobEntries — the catalog's MARKED default entry, every
// repo_images entry and every workflow_images entry (D4195, F12). So a project
// whose catalog marks the team entry default has a candidate for (standard,
// team), and none for (standard, base): the base job is the one the plan drops,
// and a run the launcher targets on team has to be one the runner places.
//
// Mutation (run, restore): seed the entry set with config.DefaultCatalogEntry
// rather than the marked default, and the team candidate is missing and the base
// one is there — the two sides of the launch disagree.
func TestProfileJobCandidatesIncludeTheDefaultEntry(t *testing.T) {
	p := policyOf(map[string]config.JobProfile{"standard": profileOf("github")})
	p.ImageCatalog = &config.Catalog{Entries: []config.Entry{
		{Name: config.DefaultCatalogEntry, Source: config.Source{Kind: config.SourceImage, Image: "ghcr.io/acme/base:1.0"}},
		{Name: "team", Default: true, Source: config.Source{Kind: config.SourceImage, Image: "ghcr.io/acme/team:1.0"}},
	}}
	p.WorkflowImages = projectpolicy.WorkflowImages{"github/acme/app/web": "web"}

	got := profileJobCandidates(p)
	for _, want := range []jobTriple{
		{Profile: "standard", Entry: "team"},
		{Profile: "standard", Entry: "web"},
	} {
		if !slices.Contains(got, want) {
			t.Errorf("profileJobCandidates does not hold %+v: the entry set is the marked default and every mapping, and the set is %+v", want, got)
		}
	}
	if slices.Contains(got, jobTriple{Profile: "standard", Entry: config.DefaultCatalogEntry}) {
		t.Errorf("profileJobCandidates holds (%s, %s): the catalog marks team default, so the base job is the one the plan drops (F12): %+v",
			"standard", config.DefaultCatalogEntry, got)
	}
}

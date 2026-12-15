package projectpolicy

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// imageEntry is one prebuilt catalog entry, marked default or not: the shape
// the tests below build a catalog from.
func imageEntry(name string, def bool) config.Entry {
	return config.Entry{
		Name:    name,
		Default: def,
		Source:  config.Source{Kind: config.SourceImage, Image: "ghcr.io/acme/" + name + ":1.0"},
	}
}

// TestProfileJobEntriesIsTheDefaultNotBase: the entry every job name carries is
// the one the catalog MARKS default, and config.DefaultCatalogEntry only when it
// marks none (D4195, F12). A catalog whose default is the team image deploys one
// job for that entry, and no second job for `base` beside it: two jobs would run
// one image under two names, and the `base` name would be the misleading one.
//
// Mutation (run, restore): seed the set with config.DefaultCatalogEntry rather
// than the marked default, and the set is [base, team] — the base job the plan
// drops.
func TestProfileJobEntriesIsTheDefaultNotBase(t *testing.T) {
	p := &Policy{
		ImageCatalog: &config.Catalog{Entries: []config.Entry{
			imageEntry(config.DefaultCatalogEntry, false),
			imageEntry("team", true),
		}},
		WorkflowImages: WorkflowImages{"github/acme/app/web": "team"},
	}
	got := p.ProfileJobEntries()
	want := []string{"team"}
	if !slices.Equal(got, want) {
		t.Fatalf("ProfileJobEntries = %q, want %q: the catalog's marked default is the entry, not base beside it (D4195)", got, want)
	}
}

// TestProfileJobEntriesCarriesRepoImages: every value of the repository-to-image
// map is an entry a profile job exists for (D4195, F12), beside the default one:
// the map is what a launch resolves an unmapped workflow through (T6), so a job
// the launcher can target has to be one the deployer built.
//
// Mutation (run, restore): read only the workflow mapping, and the repo_images
// entry `fast` has no job at all.
func TestProfileJobEntriesCarriesRepoImages(t *testing.T) {
	p := &Policy{
		RepoImages: RepoImages{"github/acme/app": "fast"},
	}
	got := p.ProfileJobEntries()
	want := []string{config.DefaultCatalogEntry, "fast"}
	if !slices.Equal(got, want) {
		t.Fatalf("ProfileJobEntries = %q, want %q: every repo_images entry is a job beside the default", got, want)
	}
}

// TestProfileJobEntriesNoCatalogKeepsBase: a project that publishes no catalog
// marks no default, so its profile jobs are exactly the `base` job it has today
// (the task's own acceptance). It is the state an installation the catalog has
// not reached is in, and it must not change.
func TestProfileJobEntriesNoCatalogKeepsBase(t *testing.T) {
	p := &Policy{WorkflowImages: WorkflowImages{}}
	got := p.ProfileJobEntries()
	want := []string{config.DefaultCatalogEntry}
	if !slices.Equal(got, want) {
		t.Fatalf("ProfileJobEntries = %q, want %q: a project with no catalog keeps the base job", got, want)
	}
	if nilPolicy := (*Policy)(nil).ProfileJobEntries(); !slices.Equal(nilPolicy, want) {
		t.Fatalf("(*Policy)(nil).ProfileJobEntries() = %q, want %q: a project that published no policy has the base job alone", nilPolicy, want)
	}
}

package cli

//fugaro:labels project

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The launcher's resolution of a workflow the project's mapping does not name
// (plan task T6, D4193, R1): the entry the repository's own map, the workflow's
// tags or image_name:, or the catalog's marked default answers, and the job of
// that entry — which the launch refuses to start on where the installation has
// not deployed it (D4194, F20). The tests below pin the entry's two answers
// that a workflow's own file does not decide, the one shape the resolver cannot
// answer at all (a workflow that builds its own image), and the one difference
// in the refusal's words: a repository the allow-list admits only by a pattern
// is read by no `fugaro update` at all, so its fix starts by naming it (F9, R2).
// The launch itself, and the refusal's timing, are launch_unmapped_entry_test.go's.

// unmappedPolicy is the fixture's policy with an empty workflow_images: the
// node `fugaro update` publishes for a project whose workflows all run the
// entry repo_images or the catalog's default answers (D3931), and the state a
// repository the allow-list admits only by a pattern is launched from without
// any mapping at all (F9). allow is the policy's allow_repos, as JSON.
func unmappedPolicy(allow string) string {
	return `{"version":16,"allow_repos":[` + allow + `],"workflow_images":{},` +
		`"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
}

// newUnmappedProjectJobFixture is newProjectJobFixture with the base entry's
// job deployed beside the mapped one and the mapping emptied: the world the
// resolution is judged in. f.job becomes the base entry's job.
func newUnmappedProjectJobFixture(t *testing.T, allow string) *projectJobFixture {
	t.Helper()
	return newUnmappedProjectJobFixtureEntry(t, allow, config.DefaultCatalogEntry)
}

// newUnmappedProjectJobFixtureEntry is newUnmappedProjectJobFixture with the
// job of entry deployed instead of the base entry's: the world a launch lands
// on where the entry its workflow resolves is not `base`.
func newUnmappedProjectJobFixtureEntry(t *testing.T, allow, entry string) *projectJobFixture {
	t.Helper()
	f := newProjectJobFixture(t)
	publishPolicy(t, f.launchBudgetFixture, unmappedPolicy(allow))
	f.job = deployProfileJob(t, f, entry)
	return f
}

// deployProfileJob deploys entry's profile job on the fixture, as `fugaro
// update` leaves it: the job a launch's own existence read finds (D4194). The
// name is the caller's to compute (the fake cannot import internal/backend/gcp:
// that package's own tests import the fake).
func deployProfileJob(t *testing.T, f *projectJobFixture, entry string) string {
	t.Helper()
	job := gcp.ProfileJobName("standard", entry)
	f.run.AddJob(job, "2", "4Gi")
	f.run.SetJobTimeout(job, projectJobTimeout+backend.TaskTimeoutSlack)
	// A profile job is deployed with the service's address, which a launch reads back (LM18).
	f.run.AddJobEnv(job, map[string]string{envCredentialsServiceURL: launchCredsURL})
	return job
}

// unmappedRepoYAML is the fixture's checkout with key written under its web
// workflow: the key that decides which image the workflow's job runs.
func unmappedRepoYAML(key string) string {
	yaml := strings.Replace(projectJobRepoYAML, "    checkout: clone\n", "    checkout: clone\n"+key, 1)
	if !strings.Contains(yaml, key) {
		panic("the fixture's checkout no longer has the workflow to put " + key + " under")
	}
	return yaml
}

// unmappedLaunch runs the fixture's launch and answers its error.
func unmappedLaunch(t *testing.T, id string) error {
	t.Helper()
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "Add a feature")
	return err
}

// wantUnmappedRefusal asserts a launch was refused by the own-image refusal,
// and that the refusal says every want.
func wantUnmappedRefusal(t *testing.T, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the launch went through, and no profile job runs the image the workflow builds")
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the refusal is not a user error (exit %d): %v", ExitCode(err), err)
	}
	for _, w := range append(want, "builds its own image") {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("the refusal does not say %q: %v", w, err)
		}
	}
}

// TestUnmappedOwnImageWorkflowIsRefused: a workflow that builds an image of its
// own is the one the resolver cannot answer for. Its entry is one `fugaro
// update` computes from the repository's Dockerfile or image block (IM7,
// D3608), so no launch can name it, and the resolver's own answer for such a
// workflow would be the project's default entry — a run on another image, on a
// job that exists. What folds it into a catalog entry and maps it is `fugaro
// update`, so the refusal is the one that names the migration (D3930, R1).
//
// Mutation (run, restore): drop the jobModelWorkflow guard from
// launchProjectJobFor, and a repository with no catalog resolves to the base
// image on both sides — the launch goes through on a job whose image is the
// catalog's, not the one the workflow's Dockerfile builds.
func TestUnmappedOwnImageWorkflowIsRefused(t *testing.T) {
	for _, tc := range []struct{ name, key string }{
		{"dockerfile:", "    dockerfile: Dockerfile\n"},
		{"image:", "    image: { apt: [jq] }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
			projectJobCheckoutYAML(t, unmappedRepoYAML(tc.key))

			wantUnmappedRefusal(t, unmappedLaunch(t, "20261213-090001-aaaa"), "run `fugaro update` in its checkout")
			if n := len(f.run.RunRequests()); n != 0 {
				t.Fatalf("a refused launch started %d executions", n)
			}
		})
	}
}

// TestRefusalNamesAllowReposOnlyForPatternRepo is R2 in the refusal's words:
// `update` reads the repositories the config names and the concrete names the
// allow-list carries, and a pattern-only repository is read by none of them
// (F9) — so its fix is to name it, and a named repository's is the migration
// alone. The two launches differ in nothing but the allow-list, and the
// workflow is the one that builds its own image, which is the only refusal
// whose fix is a migration at all.
//
// Mutation (run, restore): word the two refusals the same (drop the
// namedInAllowRepos branch) — the pattern row's line stops naming allow_repos,
// and the person it is written for has no way to the fix.
func TestRefusalNamesAllowReposOnlyForPatternRepo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		allow string
		repo  string
		want  []string
		never []string
	}{
		{
			// The pattern admits the repository, and names it as no entry:
			// `update` reads it and maps nothing, so the fix is the line.
			name:  "a repository the allow-list admits only by a pattern",
			allow: `"github/acme/*"`,
			repo:  "github/acme/app",
			want:  []string{"add github/acme/app to allow_repos and run `fugaro update`"},
			never: []string{"in its checkout"},
		},
		{
			// A concrete entry: `update` reads the repository's checkout and
			// maps every workflow it holds, which is the whole fix.
			name:  "a repository the allow-list names",
			allow: `"github/acme/app"`,
			repo:  "acme/app",
			want:  []string{"run `fugaro update` in its checkout"},
			never: []string{"allow_repos"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnmappedProjectJobFixture(t, tc.allow)
			projectJobCheckoutYAML(t, unmappedRepoYAML("    dockerfile: Dockerfile\n"))

			err := unmappedLaunch(t, "20261213-090005-aaaa")
			wantUnmappedRefusal(t, err, tc.want...)
			if !strings.Contains(err.Error(), tc.repo) {
				t.Fatalf("the refusal does not name the repository: %v", err)
			}
			for _, n := range tc.never {
				if strings.Contains(err.Error(), n) {
					t.Fatalf("the refusal says %q, which is the other fix's: %v", n, err)
				}
			}
			if n := len(f.run.RunRequests()); n != 0 {
				t.Fatalf("a refused launch started %d executions", n)
			}
		})
	}
}

// unmappedRepoImagesPolicy is unmappedPolicy with the project's own repository
// map naming an entry for one repository (R2), and no workflow mapping: the
// state a project is in when the migration has recorded the repository's job
// and the mapping a workflow would be keyed by is not written yet. key and
// entry are the map's pair, as JSON.
func unmappedRepoImagesPolicy(allow, key, entry string) string {
	return `{"version":16,"allow_repos":[` + allow + `],"workflow_images":{},` +
		`"repo_images":{"` + key + `":"` + entry + `"},` +
		`"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
}

// TestBaseJobImageIsTheDeployedOne holds the launcher's answer to the
// deployer's: the entry the launch resolves for a workflow the project's
// mapping does not name is an entry infra.ProfileJobs deploys a job for, and
// that job is the one the run starts on. The launcher resolves an entry and
// never an image (D4193) — the image a profile job runs is the deployer's own
// answer (infra.profileJobImages), which a launcher's config need not be able
// to compute — so the two agree on the entry, and that is what this pins.
//
// Where the catalog marks another entry default the launcher answers that
// entry, and its job is the one T5 deploys for it: ProfileJobs' entry set is
// the marked default plus every repo_images and workflow_images value (D4195),
// so this row asserts the name alone. Every other shape answers the default
// entry `base`, which the deployer has always built a job for.
func TestBaseJobImageIsTheDeployedOne(t *testing.T) {
	const baseImage = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:1.2.3"
	for _, tc := range []struct {
		name  string
		cat   *config.Catalog
		entry string
	}{
		{"no catalog at all", nil, config.DefaultCatalogEntry},
		{"base is a prebuilt image and the marked default", &config.Catalog{Entries: []config.Entry{
			{Name: "base", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceImage, Image: "ghcr.io/acme/prebuilt-base:1"}, Default: true},
			{Name: "node", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}},
		}}, config.DefaultCatalogEntry},
		{"base is built and the marked default", &config.Catalog{Entries: []config.Entry{
			{Name: "base", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}, Default: true},
			{Name: "node", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}},
		}}, config.DefaultCatalogEntry},
		{"the catalog marks another entry default", &config.Catalog{Entries: []config.Entry{
			{Name: "base", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}},
			{Name: "node", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}, Default: true},
		}}, "node"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := &localcfg.Config{
				Name: "aurora", GCPProject: "proj-1234", Region: "us-east5",
				BaseImages:   map[string]string{config.BaseKind: baseImage},
				ImageCatalog: tc.cat,
				Profiles:     map[string]config.JobProfile{"standard": {}},
			}
			req := jobImageRequest(lc, nil, config.Workflow{}, "github", "acme/app")
			entry, _, err := jobImageEntry(req, jobImageDefaultEntry(req.Catalog, req.Backend))
			if err != nil {
				t.Fatal(err)
			}
			if entry != tc.entry {
				t.Fatalf("the launcher resolves %q for an unmapped workflow, want %q", entry, tc.entry)
			}
			jobs, err := infra.ProfileJobs(lc, nil, "aurora-runs", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := jobs[gcp.ProfileJobName("standard", entry)]; !ok {
				t.Fatalf("the deployer built no job for %s, the entry the launcher resolves: %+v", entry, jobs)
			}
			if _, ok := jobs[gcp.ProfileJobName("standard", config.DefaultCatalogEntry)]; ok && entry != config.DefaultCatalogEntry {
				t.Fatalf("the deployer built a %s job beside the marked default (F12)", config.DefaultCatalogEntry)
			}
		})
	}
}

// The catalogs the resolution's tests are judged against. Each names `base` and
// one other entry, and they differ in one fact: which entry is marked default,
// which is what decides whether the resolver answers `base` or the other one.

// unmappedMarkedDefaultCatalogYAML: `base` is built from a source and `node` is
// the marked default, so an unmapped workflow resolves `node`.
const unmappedMarkedDefaultCatalogYAML = `image_catalog:
  entries:
    - name: base
      tags: [node]
      source: { kind: inline, inline: "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\n" }
    - name: node
      tags: [node]
      source: { kind: inline, inline: "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\n" }
      default: true
`

// unmappedDefaultBaseCatalogYAML: `base` is built from a source and is the
// marked default, so an unmapped workflow resolves `base` and the project's own
// map is the only thing that can name another entry.
const unmappedDefaultBaseCatalogYAML = `image_catalog:
  entries:
    - name: base
      tags: [node]
      source: { kind: inline, inline: "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\n" }
      default: true
    - name: node
      tags: [node]
      source: { kind: inline, inline: "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\n" }
`

// publishMarkedDefaultNode is the node `fugaro update` publishes for a project
// whose catalog marks `node` default: the service's default entry follows it,
// as the launcher's own resolution does (W3).
func publishMarkedDefaultNode(t *testing.T, f *projectJobFixture) {
	t.Helper()
	const src = `"source":{"kind":"inline","inline":"ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\n"}`
	publishPolicy(t, f.launchBudgetFixture, `{"version":16,"allow_repos":["github/acme/app"],"workflow_images":{},`+
		`"image_catalog":{"entries":[{"name":"base",`+src+`},{"name":"node",`+src+`,"default":true}]},`+
		`"job_shapes":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`)
}

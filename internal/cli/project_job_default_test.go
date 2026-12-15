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

// The launcher's default fallback (plan task T1, D3930, R1): a workflow the
// project's mapping does not name runs on the base entry's job when its image
// is that job's, and is refused — naming the fix — otherwise. The tests below
// pin the four catalog shapes the rule turns on, and the one difference in the
// refusal's words: a repository the allow-list admits only by a pattern is read
// by no `fugaro update` at all, so its fix starts by naming it (F9, R2).

// unmappedPolicy is the fixture's policy with an empty workflow_images: the
// node `fugaro update` publishes for a project whose workflows all run the base
// entry's image (D3931), and the state a repository the allow-list admits only
// by a pattern is launched from without any mapping at all (F9). allow is the
// policy's allow_repos, as JSON.
func unmappedPolicy(allow string) string {
	return `{"version":9,"allow_repos":[` + allow + `],"workflow_images":{},` +
		`"profiles":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
}

// newUnmappedProjectJobFixture is newProjectJobFixture with the base entry's
// job deployed beside the mapped one and the mapping emptied: the world the
// fallback is judged in. f.job becomes the base entry's job, which is the job
// a workflow the fallback places runs on.
func newUnmappedProjectJobFixture(t *testing.T, allow string) *projectJobFixture {
	t.Helper()
	f := newProjectJobFixture(t)
	publishPolicy(t, f.launchBudgetFixture, unmappedPolicy(allow))
	job := gcp.ProfileJobName("standard", config.DefaultCatalogEntry)
	f.run.AddJob(job, "2", "4Gi")
	f.run.SetJobTimeout(job, projectJobTimeout+backend.TaskTimeoutSlack)
	f.run.AddJobEnv(job, map[string]string{envCredentialsServiceURL: launchCredsURL})
	f.job = job
	return f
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

// wantUnmappedRefusal asserts a launch was refused by the fallback's own
// refusal, and that the refusal says every want.
func wantUnmappedRefusal(t *testing.T, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("the launch went through, and the workflow's image is not the base job's")
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the refusal is not a user error (exit %d): %v", ExitCode(err), err)
	}
	for _, w := range append(want, "is unmapped") {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("the refusal does not say %q: %v", w, err)
		}
	}
}

// TestUnmappedPlainWorkflowRunsOnBaseJob is D3930's own case: a workflow the
// mapping does not name, with no image definition of its own, runs on the base
// entry's job. Both rows are the same question of two catalogs, and the second
// is why R1 compares image references rather than cases: a project whose `base`
// entry is built from a source runs the marked default's image on the base job
// — projectJobImage is that job's image (A3) — so a plain workflow, which the
// resolver answers with that same default, is the base job's own and runs
// there. Comparing the entry names instead would refuse it, and comparing the
// images is what says it may.
//
// Mutation (run, restore): refuse every workflow the mapping does not name, as
// main does (noProfileJobRefusal) — both rows are refused and no execution
// starts. Or compare the resolved entry's name with `base` instead of the
// image: the second row is refused too.
func TestUnmappedPlainWorkflowRunsOnBaseJob(t *testing.T) {
	for _, tc := range []struct {
		name    string
		catalog string
	}{
		{"no catalog at all", ""},
		{"base is a source entry beside a marked default", unmappedMarkedDefaultCatalogYAML},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnmappedProjectJobFixture(t, `"github/acme/*"`)
			if tc.catalog != "" {
				f.appendConfig(t, tc.catalog)
			}
			projectJobCheckout(t)

			if err := unmappedLaunch(t, "20261213-090000-aaaa"); err != nil {
				t.Fatalf("a launch of a workflow the mapping does not name, whose image is the base job's: %v", err)
			}
			calls := f.run.RunRequests()
			if len(calls) != 1 || calls[0].Job != f.job {
				t.Fatalf("the launch made %d jobs.run calls (%+v), want one on the base entry's job %s (D3930)", len(calls), calls, f.job)
			}
		})
	}
}

// TestUnmappedOwnImageWorkflowIsRefused: a workflow that states an image
// definition of its own never runs on the base job, whatever the catalog says.
// The reference the resolver answers for such a workflow is the image this
// project builds for the repository — or, where the catalog's default cannot
// run it, that default set aside — and neither is the base job's image. What
// folds it into a catalog entry and maps it is `fugaro update` (IM7), so the
// refusal is the one that names the migration.
//
// Mutation (run, restore): drop the `definesOwnImage` guard from
// workflowRunsTheBaseJobImage, and a repository with no catalog resolves to the
// base image on both sides — the launch goes through on a job whose image is
// the catalog's, not the one the workflow's Dockerfile builds.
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

// TestUnmappedNonDefaultEntryIsRefused: a workflow pinned to an entry that is
// not the base job's image is refused. `base` is the marked default here, so
// the base job runs the catalog entry `base` and the workflow's pin names
// `node`: two entries, two images.
//
// Mutation (run, restore): resolve an unmapped workflow to the base entry
// whatever its pin says (ignore image_name:), and this launch goes through on a
// job running an image the workflow's own file does not name.
func TestUnmappedNonDefaultEntryIsRefused(t *testing.T) {
	f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
	f.appendConfig(t, unmappedDefaultBaseCatalogYAML)
	projectJobCheckoutYAML(t, unmappedRepoYAML("    image_name: node\n"))

	wantUnmappedRefusal(t, unmappedLaunch(t, "20261213-090002-aaaa"), "run `fugaro update` in its checkout")
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("a refused launch started %d executions", n)
	}
}

// TestUnmappedMarkedDefaultBesideBaseImageIsRefused is A3's first half: when
// the catalog's `base` entry is a prebuilt image, the base job runs that image
// and not the entry marked default, so a plain workflow — which the resolver
// answers with the marked default — does not run there.
//
// Mutation (run, restore): read the base job's image as projectJobImage alone
// (the marked default), and this launch goes through on a job that runs the
// prebuilt `base` reference while the run needs node.
func TestUnmappedMarkedDefaultBesideBaseImageIsRefused(t *testing.T) {
	f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
	f.appendConfig(t, unmappedPrebuiltBaseCatalogYAML)
	projectJobCheckout(t)

	wantUnmappedRefusal(t, unmappedLaunch(t, "20261213-090003-aaaa"), "run `fugaro update` in its checkout")
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("a refused launch started %d executions", n)
	}
}

// TestUnmappedPinnedBaseSourceEntryBesideOtherDefaultIsRefused is A3's mirror:
// when the catalog's `base` entry is built from a source, the base job runs the
// marked default's image, so a workflow pinned to `base` itself does not run
// there — the pin names an image the base job does not have.
//
// Mutation (run, restore): compare the entry names with `base` accepted
// outright (a pin to the default entry is always the base job's), and this
// launch goes through on a job running the marked default while the workflow's
// own file names `base`.
func TestUnmappedPinnedBaseSourceEntryBesideOtherDefaultIsRefused(t *testing.T) {
	f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
	f.appendConfig(t, unmappedMarkedDefaultCatalogYAML)
	projectJobCheckoutYAML(t, unmappedRepoYAML("    image_name: base\n"))

	wantUnmappedRefusal(t, unmappedLaunch(t, "20261213-090004-aaaa"), "run `fugaro update` in its checkout")
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("a refused launch started %d executions", n)
	}
}

// TestRefusalNamesAllowReposOnlyForPatternRepo is R2 in the refusal's words:
// `update` reads the repositories the config names and the concrete names the
// allow-list carries, and a pattern-only repository is read by none of them
// (F9) — so its fix is to name it, and a named repository's is the migration
// alone. The two launches differ in nothing but the allow-list.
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
			f.appendConfig(t, unmappedDefaultBaseCatalogYAML)
			projectJobCheckoutYAML(t, unmappedRepoYAML("    image_name: node\n"))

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
		})
	}
}

// unmappedRepoImagesPolicy is unmappedPolicy with the project's own repository
// map naming an entry for one repository (R2), and no workflow mapping: the
// state a project is in when the migration has recorded the repository's job
// and the mapping a workflow would be keyed by is not written yet. key and
// entry are the map's pair, as JSON.
func unmappedRepoImagesPolicy(allow, key, entry string) string {
	return `{"version":9,"allow_repos":[` + allow + `],"workflow_images":{},` +
		`"repo_images":{"` + key + `":"` + entry + `"},` +
		`"profiles":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
}

// TestUnmappedWorkflowIsJudgedByTheProjectsOwnMap pins the spelling the
// resolver's repository map is read under, which is the whole difference
// between this launch going through and being refused. The deployer and
// `update`'s migration hand the resolver the repository as a person spells it
// (F21), and the resolver reads the map under its canonical form — so a
// fallback handing it the canonical name instead would key the repository
// twice, read its own entry as no entry at all, and answer the catalog's marked
// default for a repository the project's map gives another entry.
//
// Mutation (run, restore): pass the canonical name as ImageRequest.Canonical —
// the map lookup misses, the resolver answers the marked default `base`, whose
// reference is the base job's, and this launch goes through on a job running
// base's image while the project's own map gives the repository node.
func TestUnmappedWorkflowIsJudgedByTheProjectsOwnMap(t *testing.T) {
	f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
	publishPolicy(t, f.launchBudgetFixture, unmappedRepoImagesPolicy(`"github/acme/app"`, "github/acme/app", "node"))
	f.appendConfig(t, unmappedDefaultBaseCatalogYAML)
	projectJobCheckout(t)

	wantUnmappedRefusal(t, unmappedLaunch(t, "20261213-090006-aaaa"), "run `fugaro update` in its checkout")
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("a refused launch started %d executions", n)
	}
}

// TestBaseJobImageIsTheDeployedOne holds this file's spelling of a catalog
// entry's reference to the deployer's: baseJobImage is asked here of the same
// config the installation's jobs are deployed from (infra.ProfileJobs), and the
// two must answer one reference — a launcher that judged the fallback by
// another one would place a run on a job running an image the workflow's file
// does not name.
//
// The rule is infra.profileJobImages', which the launcher cannot call: it is
// unexported, and it asks the entry set of an installation's profiles, which a
// launcher's own config need not hold. So the spelling lives in
// project_job.go's catalogEntryRef and is pinned here.
//
// The comparison holds only where the deployer builds a base job: the catalog
// that marks no default. A catalog that marks another entry default has no
// `base` job — the marked default's own is the fallback (D4195) — so the case
// asserts the entry set instead, and the launcher's spelling of the fallback
// is pinned by TestLaunchUnmappedWorkflowLandsOnTheDefaultEntry.
func TestBaseJobImageIsTheDeployedOne(t *testing.T) {
	const baseImage = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:1.2.3"
	for _, tc := range []struct {
		name string
		cat  *config.Catalog
		// entry is the catalog entry the deployer builds a job for: the marked
		// default (D4195), and `base` when the catalog marks none.
		entry string
	}{
		{"base is a prebuilt image", &config.Catalog{Entries: []config.Entry{
			{Name: "base", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceImage, Image: "ghcr.io/acme/prebuilt-base:1"}},
			{Name: "node", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}, Default: true},
		}}, "node"},
		{"base is built and another entry is the marked default", &config.Catalog{Entries: []config.Entry{
			{Name: "base", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}},
			{Name: "node", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}, Default: true},
		}}, "node"},
		{"the catalog marks no default", &config.Catalog{Entries: []config.Entry{
			{Name: "node", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}},
		}}, config.DefaultCatalogEntry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := &localcfg.Config{
				Name: "aurora", GCPProject: "proj-1234", Region: "us-east5",
				BaseImages:   map[string]string{config.BaseKind: baseImage},
				ImageCatalog: tc.cat,
				Profiles:     map[string]config.JobProfile{"standard": {}},
			}
			jobs, err := infra.ProfileJobs(lc, nil, "aurora-runs", false)
			if err != nil {
				t.Fatal(err)
			}
			deployed, ok := jobs[gcp.ProfileJobName("standard", tc.entry)]
			if !ok {
				t.Fatalf("the deployer built no job for %s: %+v", tc.entry, jobs)
			}
			if tc.entry != config.DefaultCatalogEntry {
				if _, ok := jobs[gcp.ProfileJobName("standard", config.DefaultCatalogEntry)]; ok {
					t.Fatalf("the deployer built a %s job beside the marked default: the two would run one image under two names (F12)", config.DefaultCatalogEntry)
				}
				return
			}
			got, err := baseJobImage(lc, tc.cat)
			if err != nil {
				t.Fatal(err)
			}
			if got != deployed.Image {
				t.Fatalf("the launcher's base job image is %s, and the deployed base job runs %s", got, deployed.Image)
			}
		})
	}
}

// The catalogs the fallback's tests are judged against. Each names `base` and
// one other entry, and they differ in the two facts A3 turns on: what `base`'s
// source is, and which entry is marked default.

// unmappedMarkedDefaultCatalogYAML: `base` is built from a source and `node` is
// the marked default, so the base job runs node's image (projectJobImage).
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
// marked default, so the base job runs base's own image.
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

// unmappedPrebuiltBaseCatalogYAML: `base` is a prebuilt reference and `node` is
// the marked default, so the base job runs the prebuilt image and not node's.
const unmappedPrebuiltBaseCatalogYAML = `image_catalog:
  entries:
    - name: base
      tags: [node]
      source: { kind: image, image: ghcr.io/acme/prebuilt-base:1 }
    - name: node
      tags: [node]
      source: { kind: inline, inline: "ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\n" }
      default: true
`

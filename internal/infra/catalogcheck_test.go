package infra

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
)

// catalogCheckLocal is the local config the producer's tests are about: two
// repositories it can build with (one per provider, one of them declaring two
// workflows), one it cannot (no provider kind), and a catalog with an entry of
// each source kind — one of them naming a repository the config does not have.
const catalogCheckLocal = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
registry_host: us-east5-docker.pkg.dev/proj-1234
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
repos:
  acme/app: { provider: bitbucket, workflows: [web, smoke] }
  acme/none: { workflows: [web] }
  acme/other: { provider: github, github_app_id: "12345", workflows: [app] }
image_catalog:
  entries:
    - name: tools
      tags: [node]
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/tools.Dockerfile }
    - name: runtime
      tags: [node]
      source: { kind: dockerfile, repo: acme/other, path: .fugaro/runtime.Dockerfile }
    - name: stale
      tags: [node]
      source: { kind: dockerfile, repo: acme/gone, path: .fugaro/stale.Dockerfile }
    - name: scratch
      tags: [node]
      source: { kind: inline, inline: "FROM scratch\n" }
    - name: prebuilt
      tags: [node]
      source: { kind: image, image: "docker.io/library/node:22" }
`

// catalogCheckJob is the assignment of the job CatalogCheck renders for yaml,
// decoded from the environment variable the job reads it from.
func catalogCheckJob(t *testing.T, yaml string) (*CatalogCheckSpec, CatalogCheckJobSpec) {
	t.Helper()
	lc := parseLC(t, yaml)
	cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
	if err != nil {
		t.Fatalf("CatalogCheck: %v", err)
	}
	if cc == nil {
		t.Fatal("CatalogCheck planned no job, want the project's catalog check job")
	}
	raw := cc.Env[CatalogCheckSpecEnv]
	if raw == "" {
		t.Fatalf("the job's environment carries no %s", CatalogCheckSpecEnv)
	}
	var spec CatalogCheckJobSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatalf("%s: %v", CatalogCheckSpecEnv, err)
	}
	return cc, spec
}

// repoOf is the spec's entry for repo, and the entries it builds.
func repoOf(t *testing.T, spec CatalogCheckJobSpec, repo string) CatalogCheckRepoSpec {
	t.Helper()
	for _, r := range spec.Repositories {
		if r.Repo == repo {
			return r
		}
	}
	t.Fatalf("the spec names no repository %s: %+v", repo, spec.Repositories)
	return CatalogCheckRepoSpec{}
}

// TestCatalogCheckAssignsEveryEntry: an entry goes to the repository that can
// build it — its Dockerfile's repository, or the project's first for an entry
// that has none of its own — and one no repository of this installation names
// is assigned nowhere rather than to a repository whose account would build
// another repository's Dockerfile.
// TestCatalogCheckAssignsAnInlineEntryToTheRepositoryThatRunsIt: an entry with
// no repository of its own is built by one repository, and which one is not the
// project's first — it is the repository the project's map puts on the entry,
// which is the repository a build of it reads to decide whose checkout it bakes
// (imagebake.Decide). Rebuilding it as any other repository would run as an
// account that does not reach the checkout the definition bakes, and the
// nightly job refuses that rather than baking the wrong source; resolving it
// here is the same answer one step earlier, and it is the one the map already
// states.
func TestCatalogCheckAssignsAnInlineEntryToTheRepositoryThatRunsIt(t *testing.T) {
	_, spec := catalogCheckJob(t, catalogCheckLocal+"image_map:\n  acme/other: scratch\n")
	app, other := repoOf(t, spec, "acme/app"), repoOf(t, spec, "acme/other")
	if want := []string{"tools", "prebuilt"}; !slices.Equal(app.Entries, want) {
		t.Errorf("acme/app builds %v, want %v: the map puts scratch on acme/other", app.Entries, want)
	}
	if want := []string{"runtime", "scratch"}; !slices.Equal(other.Entries, want) {
		t.Errorf("acme/other builds %v, want %v: the repository the map puts the inline entry on is the one its rebuild runs as", other.Entries, want)
	}
	// A map entry that names no repository this installation can build with
	// leaves the entry where it was: there is no account to run it as, and the
	// job's own guard refuses a definition that bakes another repository.
	_, spec = catalogCheckJob(t, catalogCheckLocal+"image_map:\n  acme/none: scratch\n")
	if want := []string{"tools", "scratch", "prebuilt"}; !slices.Equal(repoOf(t, spec, "acme/app").Entries, want) {
		t.Errorf("acme/app builds %v, want %v: acme/none has no provider kind, so it cannot be the repository an entry is built in", repoOf(t, spec, "acme/app").Entries, want)
	}
}

// A repo_images key is read by the provider it names: an inline entry's rebuild
// account is the repository whose key serves it, and a key at a provider this
// installation does not have that repository on serves nothing (R9), so it is
// skipped rather than assigning the entry to a repository that would run the
// rebuild as an account that does not reach the checkout the definition bakes.
func TestCatalogCheckInlineEntryByProvider(t *testing.T) {
	_, spec := catalogCheckJob(t, catalogCheckLocal+"repo_images:\n  github/acme/other: scratch\n")
	app, other := repoOf(t, spec, "acme/app"), repoOf(t, spec, "acme/other")
	if want := []string{"tools", "prebuilt"}; !slices.Equal(app.Entries, want) {
		t.Errorf("acme/app builds %v, want %v: the repo_images key puts scratch on acme/other", app.Entries, want)
	}
	if want := []string{"runtime", "scratch"}; !slices.Equal(other.Entries, want) {
		t.Errorf("acme/other builds %v, want %v: github/acme/other is the key its rebuild runs as", other.Entries, want)
	}
}

// acme/app is this installation's Bitbucket repository, so a github/acme/app key
// serves nothing, and acme/other's own GitHub key is the one that answers. The
// unserved key sorts first, so an implementation that read it would assign
// scratch to acme/app — a build submitted as an account that cannot reach the
// checkout scratch bakes.
func TestCatalogCheckSkipsUnservedKey(t *testing.T) {
	_, spec := catalogCheckJob(t, catalogCheckLocal+"repo_images:\n  github/acme/app: scratch\n  github/acme/other: scratch\n")
	if want := []string{"tools", "prebuilt"}; !slices.Equal(repoOf(t, spec, "acme/app").Entries, want) {
		t.Errorf("acme/app builds %v, want %v: github/acme/app serves nothing, so it names no rebuild account", repoOf(t, spec, "acme/app").Entries, want)
	}
	if want := []string{"runtime", "scratch"}; !slices.Equal(repoOf(t, spec, "acme/other").Entries, want) {
		t.Errorf("acme/other builds %v, want %v: its own key is the one that answers", repoOf(t, spec, "acme/other").Entries, want)
	}
}

func TestCatalogCheckAssignsEveryEntry(t *testing.T) {
	cc, spec := catalogCheckJob(t, catalogCheckLocal)
	if spec.Version != CatalogCheckSpecVersion {
		t.Errorf("the spec is version %d, want %d", spec.Version, CatalogCheckSpecVersion)
	}
	if spec.Catalog == nil || len(spec.Catalog.Entries) != 5 {
		t.Fatalf("the spec's catalog is %+v, want the local config's five entries", spec.Catalog)
	}
	var named []string
	for _, r := range spec.Repositories {
		named = append(named, r.Repo)
	}
	if want := []string{"acme/app", "acme/other"}; !slices.Equal(named, want) {
		t.Fatalf("the spec names the repositories %v, want %v: a repository with no provider kind, and one with no workflow, are ones no build of this installation can run as", named, want)
	}
	app, other := repoOf(t, spec, "acme/app"), repoOf(t, spec, "acme/other")
	if want := []string{"tools", "scratch", "prebuilt"}; !slices.Equal(app.Entries, want) {
		t.Errorf("acme/app builds %v, want %v (its own Dockerfile's entry, then the entries with no repository of their own, in the catalog's order)", app.Entries, want)
	}
	if want := []string{"runtime"}; !slices.Equal(other.Entries, want) {
		t.Errorf("acme/other builds %v, want %v", other.Entries, want)
	}
	for _, r := range spec.Repositories {
		for _, name := range r.Entries {
			if name == "stale" {
				t.Errorf("%s builds the entry stale, whose Dockerfile is acme/gone's: no repository of this installation names it", r.Repo)
			}
		}
	}

	// Each repository's own facts, which the job cross-checks before it
	// submits anything and passes to the build it submits.
	slug, err := task.Slug("bitbucket", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if app.Slug != slug {
		t.Errorf("acme/app's slug is %s, want %s", app.Slug, slug)
	}
	if app.Provider != gitprov.KindBitbucket || app.GitUser != bitbucket.GitUsername ||
		app.RepoURL != "https://bitbucket.org/acme/app.git" || app.BaseBranch != "main" {
		t.Errorf("acme/app's build facts are %+v, want the repository's own", app)
	}
	// The credential is the container the repository's own jobs mount: this
	// config stores no bitbucket token project-wide, and that name is
	// per-repository by default (config.PerRepositorySecret).
	if want := gcp.SecretID(slug, config.BitbucketSecret); app.GitSecretID != want {
		t.Errorf("acme/app's git credential is %s, want its own container %s", app.GitSecretID, want)
	}
	// The smoke's spec is rendered for the first of the repository's workflow
	// names, as the manual path renders it for the same reason: an entry is not
	// a workflow.
	if app.Workflow != "smoke" {
		t.Errorf("acme/app's workflow is %q, want the first of its sorted names (smoke)", app.Workflow)
	}
	if other.GitHubAppID != "12345" || other.GitUser != githubGitUser {
		t.Errorf("acme/other's build facts are %+v, want its App ID and the App's own git user", other)
	}

	// The job's own half, and the two conditions the plan review reads byte
	// for byte.
	if cc.AccountID != tf.CatalogCheckAccountID || !strings.HasPrefix(cc.Job, "fugarochk-") {
		t.Errorf("the job is %s as %s, want %s as a fugarochk- job", cc.Job, cc.AccountID, tf.CatalogCheckAccountID)
	}
	if cc.Image != "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc" {
		t.Errorf("the job's image is %q, want the installation's fugaro image", cc.Image)
	}
	if got, want := cc.DefinitionsCondition.Expression, gcp.CatalogReadCondition("fugaro-runs-proj-1234"); got != want {
		t.Errorf("the definitions condition is %q, want %q", got, want)
	}
	if got, want := cc.DefinitionsCondition.Title, gcp.CatalogReadConditionTitle(tf.CatalogCheckAccountID); got != want {
		t.Errorf("the definitions title is %q, want %q", got, want)
	}
	// The records grant the plan review reads, ONE for the project (D3812):
	// the key a catalog build writes its record at, under the title built for
	// the account the grant is written for. It carries no repository, and
	// neither does any repository entry below, which is what makes adding or
	// removing one a change of the assignment alone.
	if len(cc.Repositories) != 2 {
		t.Fatalf("the tfvars carry %d repositories, want one per repository the spec names", len(cc.Repositories))
	}
	if got, want := cc.RecordsCondition.Expression, gcp.CatalogRecordsCondition("fugaro-runs-proj-1234"); got != want {
		t.Errorf("the records condition is %q, want %q", got, want)
	}
	if got, want := cc.RecordsCondition.Title, gcp.CatalogRepositoryRecordsConditionTitlePrefix+BuildIdentityAccountID; got != want {
		t.Errorf("the records title is %q, want %q", got, want)
	}
	// The job reads its whole assignment from its environment, and an
	// installation that carries the spec without the platform variables would
	// deploy a job that cannot name the project it checks.
	for _, name := range []string{BucketEnv, BackendEnv, GCPProjectEnv, ProjectEnv, RegionEnv} {
		if cc.Env[name] == "" {
			t.Errorf("the job's environment carries no %s: %v", name, cc.Env)
		}
	}
}

// catalogCheckTwoNames is the local config of a project that spells one
// repository twice, in the two cases the fold makes equal (task.CanonicalRepo):
// only the second key, the one whose provider and workflow the config names, is
// one this installation can build with.
const catalogCheckTwoNames = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
registry_host: us-east5-docker.pkg.dev/proj-1234
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
repos:
  acme/APP: {}
  acme/app: { provider: bitbucket, workflows: [web] }
image_catalog:
  entries:
    - name: tools
      tags: [node]
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/tools.Dockerfile }
`

// TestCatalogCheckAssignsAnEntryToTheBuildableKeyOfTwoNames: two keys of the
// local config can name one repository — only the fold says so — and a key this
// installation cannot build with must not hide the buildable one beside it: an
// entry naming that repository goes to the key that can build it, rather than
// to no build at all, which is what the sorted-first key would leave it.
func TestCatalogCheckAssignsAnEntryToTheBuildableKeyOfTwoNames(t *testing.T) {
	cc, spec := catalogCheckJob(t, catalogCheckTwoNames)
	if len(spec.Repositories) != 1 {
		t.Fatalf("the spec names %d repositories (%+v), want the one this installation can build with", len(spec.Repositories), spec.Repositories)
	}
	r := spec.Repositories[0]
	if r.Repo != "acme/app" || r.Provider != gitprov.KindBitbucket || !slices.Equal(r.Entries, []string{"tools"}) {
		t.Fatalf("the spec's repository is %+v, want acme/app on bitbucket building tools", r)
	}
	if len(cc.Repositories) != 1 {
		t.Errorf("the tfvars carry the records grant of %d repositories, want one", len(cc.Repositories))
	}
}

// TestCatalogCheckUsesTheProjectCopyOfAProjectScopedCredential: an operator who
// stores a provider's credential once for the project stores it in the
// project's own container, and the repository's build mounts that one — the
// precedence the repository module's Terraform merge takes
// (RepoSpec.MountSecretID).
func TestCatalogCheckUsesTheProjectCopyOfAProjectScopedCredential(t *testing.T) {
	lc := parseLC(t, catalogCheckLocal+`project_secrets:
  bitbucket-token: { allow_data_to: [acme/app] }
`)
	// The planned set: the config's container and the GitHub App key's, which
	// `fugaro secrets set github-app-key` created live with no config entry.
	planned := projectSecretContainers(lc)
	planned[config.GitHubAppKeySecret] = gcp.ProjectSecretID("aurora", config.GitHubAppKeySecret)
	spec := catalogJobSpec(t, lc, planned)
	app := repoOf(t, spec, "acme/app")
	if want := gcp.ProjectSecretID("aurora", config.BitbucketSecret); app.GitSecretID != want {
		t.Errorf("acme/app's git credential is %s, want the project's copy %s", app.GitSecretID, want)
	}
	// ... and the GitHub App key is the same answer with no entry at all: a
	// provider key is project-scoped by default (config.ProjectScopeByDefault),
	// so both repositories mount the project's copy.
	if other := repoOf(t, spec, "acme/other"); other.GitSecretID != gcp.ProjectSecretID("aurora", config.GitHubAppKeySecret) {
		t.Errorf("acme/other's git credential is %s, want the project's copy of %s", other.GitSecretID, config.GitHubAppKeySecret)
	}
}

// TestCatalogCheckNamesNoProjectContainerThePlanLacks: a GitHub repository
// with no project_secrets entry and no live github-app-key container names its
// own credential. The project's copy there is a grant on a secret that does
// not exist, the 404 that stopped fugaro update 0.25.0 -> 0.26.0; and
// spec.ProjectSecrets (config plus discovery) is what decides it, through
// WithPlannedProjectSecrets.
func TestCatalogCheckNamesNoProjectContainerThePlanLacks(t *testing.T) {
	lc := parseLC(t, catalogCheckLocal)
	cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
	if err != nil || cc == nil {
		t.Fatalf("CatalogCheck: %v, %v", cc, err)
	}
	spec := InstallationSpec{RunsBucket: "fugaro-runs-proj-1234", CatalogCheck: cc}
	for _, tc := range []struct {
		name    string
		planned map[string]string
		project bool
	}{
		{"no container", map[string]string{}, false},
		{"live container", map[string]string{config.GitHubAppKeySecret: gcp.ProjectSecretID("aurora", config.GitHubAppKeySecret)}, true},
	} {
		s := spec
		s.ProjectSecrets = tc.planned
		s, err := s.WithPlannedProjectSecrets(lc)
		if err != nil {
			t.Fatal(err)
		}
		var job CatalogCheckJobSpec
		if err := json.Unmarshal([]byte(s.CatalogCheck.Env[CatalogCheckSpecEnv]), &job); err != nil {
			t.Fatal(err)
		}
		other := repoOf(t, job, "acme/other")
		want := gcp.SecretID(other.Slug, config.GitHubAppKeySecret)
		if tc.project {
			want = gcp.ProjectSecretID("aurora", config.GitHubAppKeySecret)
		}
		if other.GitSecretID != want {
			t.Errorf("%s: env spec names %s, want %s", tc.name, other.GitSecretID, want)
		}
		for _, r := range s.CatalogCheck.Repositories {
			if r.Slug == other.Slug && r.GitSecretID != want {
				t.Errorf("%s: tfvars row names %s, want %s", tc.name, r.GitSecretID, want)
			}
		}
	}
}

func catalogJobSpec(t *testing.T, lc *localcfg.Config, planned map[string]string) CatalogCheckJobSpec {
	t.Helper()
	cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, planned)
	if err != nil || cc == nil {
		t.Fatalf("CatalogCheck: %v, %v", cc, err)
	}
	var spec CatalogCheckJobSpec
	if err := json.Unmarshal([]byte(cc.Env[CatalogCheckSpecEnv]), &spec); err != nil {
		t.Fatalf("%s: %v", CatalogCheckSpecEnv, err)
	}
	return spec
}

// TestCatalogCheckIsNilWhenThereIsNothingToCheck: an installation whose project
// publishes no catalog, and one whose catalog names only repositories it does
// not have, plan exactly what they planned before the job existed — the
// module's own null, whose repositories list must not be empty.
func TestCatalogCheckIsNilWhenThereIsNothingToCheck(t *testing.T) {
	for _, tc := range []struct {
		what, yaml string
	}{
		{"no catalog at all", ""},
		{"entries whose repository the config does not have", `image_catalog:
  entries:
    - name: stale
      tags: [node]
      source: { kind: dockerfile, repo: acme/gone, path: .fugaro/stale.Dockerfile }
`},
	} {
		t.Run(tc.what, func(t *testing.T) {
			lc := parseLC(t, m4LocalConfig+m5Additions+tc.yaml)
			cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
			if err != nil {
				t.Fatalf("CatalogCheck: %v", err)
			}
			if cc != nil {
				t.Fatalf("CatalogCheck planned %+v, want no job", cc)
			}
			spec, err := Installation(lc, InstallOptions{})
			if err != nil {
				t.Fatalf("Installation: %v", err)
			}
			vars, err := InstallationVars(spec)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(vars), "catalog_check") {
				t.Errorf("the installation tfvars name catalog_check, want the key left out:\n%s", vars)
			}
		})
	}
}

// TestCatalogCheckHasNoJobWithoutABaseImage: the job runs the installation's
// own fugaro image and every build it submits is FROM it, so an installation
// that has a catalog to build and no such image is given no job at all. Not a
// job running from an image this run guessed, and — since #1843 — not a
// refusal either: the pin is the images stage's, in the same run, and the
// installation root is applied again behind it. An installation that stays
// without a base image is the state it was in before the job existed, which
// the module's own null plans exactly.
func TestCatalogCheckHasNoJobWithoutABaseImage(t *testing.T) {
	lc := parseLC(t, strings.Replace(catalogCheckLocal,
		"base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }\n", "", 1))
	cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
	if err != nil || cc != nil {
		t.Fatalf("CatalogCheck with the project's catalog and no base image = %+v, %v, want no job and no error", cc, err)
	}
	spec, err := Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatalf("Installation: %v", err)
	}
	vars, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(vars), "catalog_check") {
		t.Errorf("the installation tfvars name catalog_check, want the key left out:\n%s", vars)
	}
	// The base image is the job's own need: with one recorded, the same catalog
	// gets the job, so the two readings above are not a job that nothing
	// deploys at all.
	cc, err = CatalogCheck(parseLC(t, catalogCheckLocal), "fugaro-runs-proj-1234", true, nil)
	if err != nil || cc == nil {
		t.Fatalf("CatalogCheck with a base image = %+v, %v, want the job", cc, err)
	}
	// ... and with no catalog to build, no job and no error: the same nil.
	lc = parseLC(t, m4LocalConfig)
	if cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil); err != nil || cc != nil {
		t.Fatalf("CatalogCheck with no catalog = %+v, %v, want no job and no error", cc, err)
	}
}

// TestCatalogCheckWritesNoBuildBound: the document one run reads carries no
// bound on how many builds it may submit (D1543, D1554). What bounds a build is
// the lease it takes, which is why the same document has to carry the budget
// backend's URL: without it the job submits its builds under no lease at all
// and nothing counts their cost.
//
// The key is asserted on the bytes rather than on the struct, because the
// struct is what stopped having a field: a version-2 document with a
// max_image_builds in it would be a count this build wrote without meaning it,
// and the release behind's job binary reads the document this release writes.
func TestCatalogCheckWritesNoBuildBound(t *testing.T) {
	cc, _ := catalogCheckJob(t, catalogCheckLocal)
	var doc map[string]any
	if err := json.Unmarshal([]byte(cc.Env[CatalogCheckSpecEnv]), &doc); err != nil {
		t.Fatalf("%s: %v", CatalogCheckSpecEnv, err)
	}
	if v, ok := doc["version"]; !ok || v != float64(CatalogCheckSpecVersion) {
		t.Errorf("the document is version %v, want this release's %d", v, CatalogCheckSpecVersion)
	}
	if _, ok := doc["max_image_builds"]; ok {
		t.Errorf("the document carries max_image_builds: %s", cc.Env[CatalogCheckSpecEnv])
	}
	if cc.Env[RTDBURLEnv] != "" {
		t.Errorf("an installation with no budget backend carries %s=%q, want nothing: the job would try to lease against a database that is not there", RTDBURLEnv, cc.Env[RTDBURLEnv])
	}

	// The same installation with the database it leases against, which is the
	// whole of what makes a build's cost counted: fugaro update sets the
	// variable, and the job's own lease reads it.
	lc := parseLC(t, catalogCheckLocal)
	lc.Budget = &localcfg.Budget{RTDBURL: "https://init-project.firebaseio.com"}
	with, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
	if err != nil {
		t.Fatalf("CatalogCheck with a budget backend: %v", err)
	}
	if got := with.Env[RTDBURLEnv]; got != lc.Budget.RTDBURL {
		t.Errorf("the job's %s is %q, want the installation's %q: a build of this job leases nothing without it", RTDBURLEnv, got, lc.Budget.RTDBURL)
	}

	if _, err := CatalogCheck(parseLC(t, catalogCheckLocal), "Fugaro Runs", true, nil); err == nil {
		t.Fatal("a runs bucket outside [a-z0-9._-] was accepted: the condition built from it would be one no comparison expects")
	}
}

// TestCatalogCheckCarriesTheFirebaseProjectItsLeaseIsWrittenIn: the job's
// database role is created in the installation's Firebase project and its
// lease is written into that project's database, so the one fact reaches two
// renderings of one plan — the module's variable, which is where the role and
// its binding are planned, and the job's own spec, which is what the lease
// proves the database it was handed belongs to (requireOwnBudgetDB). They come
// from one read of the local config, and an installation whose config names no
// Firebase project writes neither: no role on a project nobody named, and a
// job that submits its builds unleased rather than leasing into a database it
// cannot prove is the installation's (openCatalogJobLease).
func TestCatalogCheckCarriesTheFirebaseProjectItsLeaseIsWrittenIn(t *testing.T) {
	// The installation with no budget backend: the key is absent from the
	// module's variable rather than empty, which is what the module's
	// catalog_lease_on reads and what its variable's validation admits.
	cc, spec := catalogCheckJob(t, catalogCheckLocal)
	if cc.FirebaseProject != "" || spec.FirebaseProject != "" {
		t.Errorf("an installation with no budget backend names a Firebase project (%q, %q), want neither: there is no database for a lease, and no project to create a role in", cc.FirebaseProject, spec.FirebaseProject)
	}
	var vars map[string]any
	rawVars, err := json.Marshal(cc)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawVars, &vars); err != nil {
		t.Fatal(err)
	}
	if _, ok := vars["firebase_project"]; ok {
		t.Errorf("the module's variable carries firebase_project on an installation with no budget backend: %s", rawVars)
	}

	lc := parseLC(t, catalogCheckLocal)
	lc.Budget = &localcfg.Budget{RTDBURL: "https://aurora-fp-default-rtdb.firebaseio.com", FirebaseProject: "aurora-fp"}
	with, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
	if err != nil {
		t.Fatalf("CatalogCheck with a budget backend: %v", err)
	}
	if got := with.FirebaseProject; got != "aurora-fp" {
		t.Errorf("the module's firebase_project is %q, want the installation's %q: the job's database role is created and bound in that project", got, lc.Budget.FirebaseProject)
	}
	var job CatalogCheckJobSpec
	if err := json.Unmarshal([]byte(with.Env[CatalogCheckSpecEnv]), &job); err != nil {
		t.Fatalf("%s: %v", CatalogCheckSpecEnv, err)
	}
	if got := job.FirebaseProject; got != "aurora-fp" {
		t.Errorf("the job's own spec names the Firebase project %q, want %q: the lease proves its database is that project's own before it writes one", got, lc.Budget.FirebaseProject)
	}
}

// catalogCheckReposLC is the repository the catalog's entries build in beside
// m4LocalConfig's own: GitHub, because the entry it is assigned is a
// Dockerfile's, with the App ID a build of it mints its installation token
// from.
const catalogCheckReposLC = `  acme/edge: { provider: github, base_branch: main, workflows: [web], github_app_id: "123456789" }
`

// catalogCheckCatalogLC is the project's image catalog: one entry in each of
// the installation's repositories, and one with no repository of its own,
// which the job assigns to the project's first.
const catalogCheckCatalogLC = `image_catalog:
  entries:
    - name: tools
      tags: [node]
      source: { kind: dockerfile, repo: acme/sandbox, path: .fugaro/tools.Dockerfile }
    - name: runtime
      tags: [node]
      source: { kind: dockerfile, repo: acme/edge, path: .fugaro/runtime.Dockerfile }
    - name: scratch
      tags: [node]
      source: { kind: inline, inline: "FROM scratch\n" }
`

// catalogCheckAddedRepoLC and catalogCheckAddedEntryLC are what the second
// fixture adds to the first's installation: one repository inside the repos
// block and one catalog entry at the end of the entries, so the job's
// assignment names one more repository and the module plans one more records
// grant for it.
const (
	catalogCheckAddedRepoLC = `  acme/late: { provider: bitbucket, base_branch: main, workflows: [web] }
`
	catalogCheckAddedEntryLC = `    - name: late
      tags: [node]
      source: { kind: dockerfile, repo: acme/late, path: .fugaro/late.Dockerfile }
`
)

// catalogCheckInstallLC is the local config the catalog-check installation
// fixtures are built from: m4LocalConfig with the repositories the catalog's
// entries build in, an M5 base image, and the catalog itself. added is the
// same installation one repository later.
func catalogCheckInstallLC(added bool) string {
	repos, entries := "", ""
	if added {
		repos, entries = catalogCheckAddedRepoLC, catalogCheckAddedEntryLC
	}
	return m4LocalConfig + catalogCheckReposLC + repos + m5Additions + catalogCheckCatalogLC + entries
}

// TestCatalogCheckTfvarsGolden: the two fixtures the catalog check's golden
// plan is made from (D1148). The first is a project that publishes a catalog:
// the installation plans the job, its account and one objectUser records grant
// per repository whose entries the catalog builds, under the condition
// gcp builds for that repository. The second is the same installation one
// repository later — the plan `fugaro update` writes when a repository is
// added to a project that already has the job, which is the plan the managed
// gate has to admit (scripts/gen-golden-plans.sh's
// installation-catalog-add-repo, whose prior state is the first's plan): the
// account exists by then, so the new repository's grant carries its name
// rather than a value computed at apply time.
func TestCatalogCheckTfvarsGolden(t *testing.T) {
	var first, second []string
	for _, c := range []struct {
		name  string
		added bool
		got   *[]string
	}{
		{"installation-catalog.tfvars.json", false, &first},
		{"installation-catalog-added.tfvars.json", true, &second},
	} {
		spec, err := Installation(parseLC(t, catalogCheckInstallLC(c.added)), InstallOptions{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if spec.CatalogCheck == nil || len(spec.CatalogCheck.Repositories) == 0 {
			t.Fatalf("%s: the installation plans no catalog check, so the fixture is not the subject", c.name)
		}
		for _, r := range spec.CatalogCheck.Repositories {
			*c.got = append(*c.got, r.Slug)
		}
		data, err := InstallationVars(spec)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		checkGolden(t, c.name, data)
	}
	// The second fixture is the first one repository later: without the pair
	// the golden plan of the add-repo case would be a plan of a change nobody
	// made.
	if len(second) != len(first)+1 {
		t.Fatalf("the added fixture names the repositories %v, want %v and one more", second, first)
	}
	for _, slug := range first {
		if !slices.Contains(second, slug) {
			t.Fatalf("the added fixture names the repositories %v, which no longer hold the first's %q: it is the first installation one repository later, and not another one", second, slug)
		}
	}
}

// catalogCheckPaused is the paused key of the catalog check variable in the
// installation tfvars the options render for the producer's local config.
func catalogCheckPaused(t *testing.T, o InstallOptions) bool {
	t.Helper()
	spec, err := Installation(parseLC(t, catalogCheckLocal), o)
	if err != nil {
		t.Fatalf("Installation: %v", err)
	}
	vars, err := InstallationVars(spec)
	if err != nil {
		t.Fatalf("InstallationVars: %v", err)
	}
	var doc struct {
		CatalogCheck map[string]json.RawMessage `json:"catalog_check"`
	}
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatalf("the installation tfvars: %v", err)
	}
	raw, ok := doc.CatalogCheck["paused"]
	if !ok {
		t.Fatal("the catalog check variable carries no paused key: the module applies its own default, and no setting of the layer's reaches the schedule")
	}
	var paused bool
	if err := json.Unmarshal(raw, &paused); err != nil {
		t.Fatalf("paused: %v", err)
	}
	return paused
}

// TestCatalogCheckSpecCarriesThePausedSetting: the schedule's own state is a
// field of the spec, so the project layer's jobs.catalog_check.paused (R13)
// reaches the variable the module applies to the Scheduler job's paused. A
// caller that read no layer gets the running schedule (D3444), and the key is
// written out for it: the module's own default is still the stopped one, so a
// value left unwritten would keep the nightly rebuild from ever running.
//
// The gap it closes is not theoretical: paused was a Terraform variable with no
// field here for a run to set it from, so the 0.18.0 job's own operator note
// offered a `gcloud scheduler jobs resume` that the next fugaro update reverted
// — the module always applies paused, and the tfvars carried none.
func TestCatalogCheckSpecCarriesThePausedSetting(t *testing.T) {
	if paused := catalogCheckPaused(t, InstallOptions{}); paused {
		t.Error("an option set that names no layer stopped the catalog check's schedule: the nightly rebuild runs unless the layer stops it (D3444)")
	}
	yes := true
	if paused := catalogCheckPaused(t, InstallOptions{CatalogCheckPaused: &yes}); !paused {
		t.Error("the layer's paused: true is not what the module applies")
	}
}

// TestCatalogCheckSpecCarriesPausedFalse: a layer that wrote paused: false is
// carried as that value rather than left to the module's own default, which is
// the stopped one.
func TestCatalogCheckSpecCarriesPausedFalse(t *testing.T) {
	no := false
	if paused := catalogCheckPaused(t, InstallOptions{CatalogCheckPaused: &no}); paused {
		t.Error("the layer's paused: false did not reach the variable: enabling a job would need the gcloud command the layer replaced")
	}
}

// TestCatalogCheckVarsCarryMirrorCondition: the installation's input carries
// the downloads mirror's condition and its title (R3, D4072), which are the
// bytes the two grants the project's build identity holds on the runs bucket
// are bound under — objectViewer and objectCreator on mirror/<alg>/<hex>, and
// no role that deletes. The condition is internal/infra's to build
// (gcp.MirrorCondition) and the plan review's to read byte for byte, which is
// why it travels here beside the definitions and records conditions rather
// than being spelled again in the module, and why the title names the account
// the grants are written for: the expression names no account, so the title is
// what says whose grant a mirror condition is.
func TestCatalogCheckVarsCarryMirrorCondition(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	lc := parseLC(t, catalogCheckLocal)
	spec, err := Installation(lc, InstallOptions{})
	if err != nil {
		t.Fatalf("Installation: %v", err)
	}
	if spec.CatalogCheck == nil {
		t.Fatal("the fixture plans no catalog check, so it is not the subject")
	}
	if got, want := spec.CatalogCheck.MirrorCondition.Expression, gcp.MirrorCondition(bucket); got != want {
		t.Errorf("the spec's mirror condition is %q, want %q", got, want)
	}
	if got, want := spec.CatalogCheck.MirrorCondition.Title, gcp.MirrorConditionTitle(BuildIdentityAccountID); got != want {
		t.Errorf("the spec's mirror title is %q, want %q: the account the two grants are written for", got, want)
	}
	// The three conditions the identity's grants are bound under are three
	// different reaches of the bucket, and the mirror's is not one of the other
	// two: a copy pasted condition would bind a grant to a prefix its role was
	// never reviewed for.
	for name, other := range map[string]string{
		"the copied definitions": gcp.CatalogReadCondition(bucket),
		"a build record":         gcp.CatalogRecordsCondition(bucket),
	} {
		if spec.CatalogCheck.MirrorCondition.Expression == other {
			t.Errorf("the mirror condition is %s's condition: %q", name, other)
		}
	}
	if !strings.Contains(spec.CatalogCheck.MirrorCondition.Expression, "/objects/"+gcp.MirrorBucketPrefix+"/") {
		t.Errorf("the mirror condition is %q, want the objects under %s/ of the runs bucket", spec.CatalogCheck.MirrorCondition.Expression, gcp.MirrorBucketPrefix)
	}

	// ... and the tfvars the module is applied with carry both keys, which is
	// the whole carrier: a plan that carried neither would bind the two roles
	// the module plans only when the key is there.
	vars, err := InstallationVars(spec)
	if err != nil {
		t.Fatalf("InstallationVars: %v", err)
	}
	var doc struct {
		CatalogCheck struct {
			Mirror struct {
				Title      string `json:"title"`
				Expression string `json:"expression"`
			} `json:"mirror_condition"`
		} `json:"catalog_check"`
	}
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatalf("the installation tfvars: %v", err)
	}
	if got, want := doc.CatalogCheck.Mirror.Expression, gcp.MirrorCondition(bucket); got != want {
		t.Errorf("the tfvars carry the mirror condition %q, want %q", got, want)
	}
	if got, want := doc.CatalogCheck.Mirror.Title, gcp.MirrorConditionTitle(BuildIdentityAccountID); got != want {
		t.Errorf("the tfvars carry the mirror title %q, want %q", got, want)
	}
}

// TestCatalogCheckFollowsTheOwnCopyThatHoldsTheToken: a repository whose own
// credential container holds a live version is the one every build resolves,
// so it is the one the build identity is granted even when the project's copy
// is planned too. Granting the project's copy alone left a catalog build
// unable to read the token it clones with.
func TestCatalogCheckFollowsTheOwnCopyThatHoldsTheToken(t *testing.T) {
	lc := parseLC(t, catalogCheckLocal)
	cc, err := CatalogCheck(lc, "fugaro-runs-proj-1234", true, nil)
	if err != nil || cc == nil {
		t.Fatalf("CatalogCheck: %v, %v", cc, err)
	}
	projectCopy := gcp.ProjectSecretID("aurora", config.GitHubAppKeySecret)
	s := InstallationSpec{
		RunsBucket:     "fugaro-runs-proj-1234",
		CatalogCheck:   cc,
		ProjectSecrets: map[string]string{config.GitHubAppKeySecret: projectCopy},
	}
	s, err = s.WithPlannedProjectSecrets(lc)
	if err != nil {
		t.Fatal(err)
	}
	var ownID string
	for _, r := range s.CatalogCheck.Repositories {
		if r.GitSecretID == projectCopy {
			ownID = gcp.SecretID(r.Slug, config.GitHubAppKeySecret)
		}
	}
	if ownID == "" {
		t.Fatal("no repository is granted the project's copy; the fixture no longer shows the case")
	}
	s.OwnGitSecrets = map[string]bool{ownID: true}
	s, err = s.WithPlannedProjectSecrets(lc)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, r := range s.CatalogCheck.Repositories {
		if gcp.SecretID(r.Slug, config.GitHubAppKeySecret) == ownID {
			found = true
			if r.GitSecretID != projectCopy {
				t.Errorf("the first grant moved to %s, want %s kept so the plan only adds one", r.GitSecretID, projectCopy)
			}
			if r.OwnGitSecretID != ownID {
				t.Errorf("second grant names %q, want the repository's own %s", r.OwnGitSecretID, ownID)
			}
		}
	}
	if !found {
		t.Fatal("repository vanished")
	}
	var job CatalogCheckJobSpec
	if err := json.Unmarshal([]byte(s.CatalogCheck.Env[CatalogCheckSpecEnv]), &job); err != nil {
		t.Fatal(err)
	}
	for _, r := range job.Repositories {
		if gcp.SecretID(r.Slug, config.GitHubAppKeySecret) == ownID && r.GitSecretID != ownID {
			t.Errorf("the job's spec names %s, want the repository's own %s", r.GitSecretID, ownID)
		}
	}
}

// catalogCheckRecordsRow is one of the per-repository records grants D3812
// takes away, as the installation root's plan spells it: the check job's own
// grant on one repository's builds/<slug>/catalog/ of the runs bucket, keyed by
// the repository's records slug.
func catalogCheckRecordsRow(key string) string {
	return `module.installation.google_storage_bucket_iam_member.catalog_check_records["` + key + `"]`
}

// catalogCheckRecordsChange is one such row as a plan carries it.
func catalogCheckRecordsChange(addr string, actions ...string) tf.ResourceChange {
	return tf.ResourceChange{Address: addr, Type: "google_storage_bucket_iam_member", Change: tf.Change{
		Actions: actions,
		Before: map[string]any{
			"member": "serviceAccount:fugaro-catalog-check@fp-1234.iam.gserviceaccount.com",
			"role":   "roles/storage.objectUser",
		},
	}}
}

// TestCatalogCheckRecordsRowsAllowDelete is the check job's half of
// TestBuildIdentityRecordsRowsAllowDelete: the grant moved with the identity's
// (D3812), so the plan that lands the change deletes one row per repository and
// CatalogCheckRecordsRowsAllowDelete names exactly those and nothing the module
// keeps.
func TestCatalogCheckRecordsRowsAllowDelete(t *testing.T) {
	plain, own := catalogCheckRecordsRow("acme/app"), catalogCheckRecordsRow("acme/app/own")
	neighbour := "module.installation.google_storage_bucket_iam_member.catalog_check_records_extra[0]"
	// The count = 1 row that stays, and the check job's read-only definitions
	// grant beside it: neither is this change's removal.
	kept := "module.installation.google_storage_bucket_iam_member.catalog_check_records[0]"
	definitions := "module.installation.google_storage_bucket_iam_member.catalog_check_definitions[0]"
	plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		catalogCheckRecordsChange(plain, "delete"),
		catalogCheckRecordsChange(own, "delete"),
		catalogCheckRecordsChange(neighbour, "delete"),
		catalogCheckRecordsChange(kept, "delete"),
		catalogCheckRecordsChange(definitions, "delete"),
		catalogCheckRecordsChange(kept, "create"),
	}}
	want := []string{plain, own}
	if got := CatalogCheckRecordsRowsAllowDelete(plan); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	judged := tf.WithoutRemovals(plan, want)
	for _, addr := range want {
		for _, rc := range judged.ResourceChanges {
			if rc.Address == addr && slices.Contains(rc.Change.Actions, "delete") {
				t.Errorf("the plan the guard reads still removes %s, which the list names", addr)
			}
		}
	}
	only := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		catalogCheckRecordsChange(plain, "delete"),
		catalogCheckRecordsChange(own, "delete"),
	}}
	if err := tf.Guard(only, tf.RemovalFacts{}); err != nil {
		t.Fatalf("the guard refused the update's own deletes: %v", err)
	}
	if got := CatalogCheckRecordsRowsAllowDelete(nil); got != nil {
		t.Fatalf("the list named %q for no plan", got)
	}
}

// TestCatalogCheckJobCarriesTheProjectsScanAllowances: the nightly rebuild the
// check job submits reads the same leak-scan allowances the manual build does
// (issue #5146) — the ones the operator wrote with `fugaro image allow add` —
// so a public sample a dependency ships is excused in the nightly rebuild as it
// is in a manual one. The job's spec carries them as image_scan_allow, the key
// the job reads them from, and a project with none carries no member.
func TestCatalogCheckJobCarriesTheProjectsScanAllowances(t *testing.T) {
	_, none := catalogCheckJob(t, catalogCheckLocal)
	if len(none.ImageScanAllow) != 0 {
		t.Errorf("a project with no allowance carries %+v, want none", none.ImageScanAllow)
	}

	yaml := catalogCheckLocal + `  scan_allow:
    - rule: gcp-service-account
      path: '^home/fugaro/go/pkg/mod/gocloud\.dev@[^/]+/blob/gcsblob/gcsblob\.go$'
      description: gocloud.dev's placeholder service-account JSON
    - rule: fugaro-netrc
      path: '^home/fugaro/\.netrc$'
      entry: tools
`
	_, spec := catalogCheckJob(t, yaml)
	if len(spec.ImageScanAllow) != 2 {
		t.Fatalf("ImageScanAllow = %+v, want the project's two allowances", spec.ImageScanAllow)
	}
	if spec.ImageScanAllow[0].Rule != "gcp-service-account" || spec.ImageScanAllow[1].Entry != "tools" {
		t.Errorf("ImageScanAllow = %+v, want the catalog's allowances whole", spec.ImageScanAllow)
	}
}

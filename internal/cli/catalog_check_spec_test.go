package cli

//fugaro:labels catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
)

// catalogProducerLocal is the local config the round trip below is about: two
// repositories, one per provider, and a catalog with one entry of each source
// kind. The Dockerfile-sourced ones name their own repository; the inline and
// the prebuilt one have no repository of their own.
const catalogProducerLocal = `version: 1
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
  acme/app: { provider: bitbucket, workflows: [web] }
  acme/other: { provider: github, github_app_id: "12345", workflows: [app] }
image_catalog:
  entries:
    - name: tools
      tags: [node]
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/tools.Dockerfile }
    - name: runtime
      tags: [node]
      source: { kind: dockerfile, repo: acme/other, path: .fugaro/runtime.Dockerfile }
    - name: scratch
      tags: [node]
      source: { kind: inline, inline: "FROM scratch\n" }
    - name: prebuilt
      tags: [node]
      source: { kind: image, image: "docker.io/library/node:22" }
`

// catalogCheckVars is the catalog check variable of the installation tfvars for
// yaml, decoded as the installation module's var.catalog_check spells it, and
// the local config it was built from. A nil answer is an installation whose
// tfvars carry no catalog_check at all.
type catalogCheckVars struct {
	AccountID       string            `json:"account_id"`
	Job             string            `json:"job"`
	Image           string            `json:"image"`
	SchedulerJob    string            `json:"scheduler_job"`
	SchedulerRegion string            `json:"scheduler_region"`
	Env             map[string]string `json:"env"`
	Definitions     struct {
		Title      string `json:"title"`
		Expression string `json:"expression"`
	} `json:"definitions_condition"`
	// The build identity's records grant, which is the PROJECT's own and no
	// repository's any more (D3812): one condition in the input, rendered once
	// for the identity, so the repository list below carries none.
	RecordsCondition struct {
		Title      string `json:"title"`
		Expression string `json:"expression"`
	} `json:"records_condition"`
	Repositories []struct {
		Slug string `json:"slug"`
	} `json:"repositories"`
}

// installationCatalogCheck renders the installation tfvars for yaml and returns
// the catalog_check block and its local config.
func installationCatalogCheck(t *testing.T, yaml string, o infra.InstallOptions) (*catalogCheckVars, *localcfg.Config) {
	t.Helper()
	lc, err := localcfg.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("the local config: %v", err)
	}
	spec, err := infra.Installation(lc, o)
	if err != nil {
		t.Fatalf("infra.Installation: %v", err)
	}
	vars, err := infra.InstallationVars(spec)
	if err != nil {
		t.Fatalf("infra.InstallationVars: %v", err)
	}
	var doc struct {
		CatalogCheck *catalogCheckVars `json:"catalog_check"`
	}
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatalf("the installation tfvars: %v", err)
	}
	return doc.CatalogCheck, lc
}

// TestCatalogCheckSpecRoundTripsThroughItsReader: the spec fugaro update writes
// into the project's catalog check job is the spec that job reads. Both halves
// declare the document themselves — internal/infra renders it, internal/cli's
// readCatalogJobEnv parses it — so this round trip is the only thing that keeps
// the two in step, and without it the scheduled check (D1148) is inert: the job
// refuses to start, once a night, on bytes the installation wrote.
//
// Mutation (run, restore): change infra.CatalogCheckSpecVersion — or the
// producer's `version` tag — and this test fails on the version it read back.
func TestCatalogCheckSpecRoundTripsThroughItsReader(t *testing.T) {
	// The tools entry pins a download: the catalog drops it on the wire, and
	// image_downloads is what carries it back onto the entry (R1a).
	withDownloads := strings.Replace(catalogProducerLocal, "path: .fugaro/tools.Dockerfile }\n", "path: .fugaro/tools.Dockerfile }\n"+e2eDownloadsYAML, 1)
	cc, lc := installationCatalogCheck(t, withDownloads, infra.InstallOptions{})
	if cc == nil {
		t.Fatal("the installation tfvars carry no catalog_check, and this project's image catalog has entries to build: without the job, nothing refreshes them (D1148), and this run is the producer that writes its FUGARO_CATALOG_CHECK_SPEC")
	}
	raw := cc.Env[infra.CatalogCheckSpecEnv]
	if raw == "" {
		t.Fatalf("the catalog check job's environment carries no %s: the job refuses to start without it (the module's own validation says so)", infra.CatalogCheckSpecEnv)
	}
	// The job's own environment, read back the way the job reads it.
	for _, name := range []string{infra.ProjectEnv, infra.GCPProjectEnv, infra.RegionEnv, infra.BucketEnv} {
		if cc.Env[name] == "" {
			t.Fatalf("the catalog check job's environment carries no %s: %v", name, cc.Env)
		}
		t.Setenv(name, cc.Env[name])
	}
	t.Setenv(catalogCheckSpecEnv, raw)

	e, err := readCatalogJobEnv()
	if err != nil {
		t.Fatalf("the installed catalog check job would refuse the spec this installation writes: %v", err)
	}
	// The version is a wire value: the reader accepts the document it knows
	// (infra.CatalogCheckSpecVersion) and refuses anything below it, so a
	// producer that bumped its own version without the reader's is caught here
	// rather than once a night in a job that starts nothing.
	if e.spec.Version != infra.CatalogCheckSpecVersion {
		t.Fatalf("the reader read version %d, and this release's document is version %d (infra.CatalogCheckSpecVersion): an installation and the job it deploys disagree about the bytes between them", e.spec.Version, infra.CatalogCheckSpecVersion)
	}
	if e.spec.Catalog == nil || len(e.spec.Catalog.Entries) != 4 {
		t.Fatalf("the reader read the catalog %+v, want the four entries of the local config", e.spec.Catalog)
	}
	for _, en := range e.spec.Catalog.Entries {
		want := 0
		if en.Name == "tools" {
			want = 1
		}
		if len(en.Downloads) != want || (want == 1 && en.Downloads[0] != e2eDownload) {
			t.Errorf("the reader read the entry %s with downloads %+v, want %d of the local config's", en.Name, en.Downloads, want)
		}
	}
	// A catalog with no downloads writes no image_downloads key: the spec an
	// older job reads is the one it read before.
	if plain, _ := installationCatalogCheck(t, catalogProducerLocal, infra.InstallOptions{}); plain == nil || strings.Contains(plain.Env[infra.CatalogCheckSpecEnv], "image_downloads") {
		t.Errorf("a catalog with no downloads wrote image_downloads into the spec")
	}
	if e.name != lc.Name || e.gcpProject != lc.GCPProject || e.region != lc.Region {
		t.Fatalf("the reader read %s/%s/%s, want the installation's %s/%s/%s", e.name, e.gcpProject, e.region, lc.Name, lc.GCPProject, lc.Region)
	}
	if got, want := e.spec.BaseImages[config.BaseKind], lc.BaseImage(config.BaseKind); got != want {
		t.Fatalf("the spec's %s base image is %q, want the local config's %q", config.BaseKind, got, want)
	}

	// Every entry of the catalog is assigned exactly once, and the assignment
	// is what the reader's own guard demands: a Dockerfile-sourced entry to the
	// repository its source names, an entry with no repository of its own to
	// the project's first.
	assigned := map[string]string{}
	var repos []string
	for _, r := range e.spec.Repositories {
		repos = append(repos, r.Repo)
		for _, name := range r.Entries {
			if prev, dup := assigned[name]; dup {
				t.Errorf("the producer assigns the entry %s to both %s and %s: the job refuses a spec that assigns one twice, submitting nothing", name, prev, r.Repo)
			}
			assigned[name] = r.Repo
		}
	}
	want := map[string]string{"tools": "acme/app", "runtime": "acme/other", "scratch": "acme/app", "prebuilt": "acme/app"}
	for name, repo := range want {
		if got := assigned[name]; got != repo {
			t.Errorf("the producer assigns the entry %s to %q, want %q", name, got, repo)
		}
	}
	if len(e.spec.Repositories) != 2 {
		t.Fatalf("the spec names %d repositories (%v), want both of the local config's", len(e.spec.Repositories), repos)
	}

	// And each repository's own facts are the ones the job cross-checks before
	// it submits anything: this fugaro's slug, and the source a build of one of
	// its entries clones. Neither the repository's own build account nor its
	// git credential is among them any more (D3815): every build runs as the
	// project's build identity (B6) and clones through the credentials service
	// (IS8), so there is no account left for the job and this fugaro to
	// disagree about, and neither field is required of a spec that names none.
	for _, r := range e.spec.Repositories {
		slug, err := task.Slug(r.Provider, r.Repo)
		if err != nil {
			t.Fatalf("the spec's repository %s: %v", r.Repo, err)
		}
		if r.Slug != slug {
			t.Errorf("the spec names %s as %s, and this fugaro names it %s: the job refuses the whole run over it", r.Repo, r.Slug, slug)
		}
		if r.RepoURL == "" || r.BaseBranch == "" || r.Workflow == "" {
			t.Errorf("the spec's repository %s is incomplete: %+v", r.Repo, r)
		}
	}

	// The installation's own half: the job the module creates, the image it
	// runs, and the two IAM conditions the plan review reads byte for byte.
	if cc.AccountID != tf.CatalogCheckAccountID {
		t.Errorf("the catalog check account is %q, want %q", cc.AccountID, tf.CatalogCheckAccountID)
	}
	if !strings.HasPrefix(cc.Job, "fugarochk-") {
		t.Errorf("the job is named %q: the module refuses one that does not start with fugarochk- (ls and max_parallel count the fugaro- ones, and the alert policies match that prefix)", cc.Job)
	}
	if cc.Image != lc.BaseImage(config.BaseKind) {
		t.Errorf("the job's image is %q, want the installation's fugaro image %q", cc.Image, lc.BaseImage(config.BaseKind))
	}
	if cc.SchedulerJob == "" || cc.SchedulerRegion == "" {
		t.Errorf("the job's schedule is %q in %q, want both set: the module refuses either empty", cc.SchedulerJob, cc.SchedulerRegion)
	}
	bucket := strings.TrimPrefix(cc.Env[infra.BucketEnv], "gs://")
	if got, want := cc.Definitions, gcp.CatalogReadCondition(bucket); got.Expression != want || got.Title != gcp.CatalogReadConditionTitle(tf.CatalogCheckAccountID) {
		t.Errorf("the definitions grant's condition is %+v, want the catalog read of %s titled for %s", got, want, tf.CatalogCheckAccountID)
	}
	if len(cc.Repositories) != len(e.spec.Repositories) {
		t.Fatalf("the tfvars carry %d repositories, and the spec assigns %d", len(cc.Repositories), len(e.spec.Repositories))
	}
	// ONE records condition for the whole project (D3812): the record a build
	// writes lives at the project's own key, so the identity's grant carries the
	// project's condition and not one per repository — this single input is what
	// the module renders once, and the repository list beside it carries no
	// condition a later repository would move. The tfvars golden pins that the
	// per-repository key is gone from the bytes and not merely ignored here
	// (TestCatalogCheckTfvarsGolden).
	if got, want := cc.RecordsCondition, gcp.CatalogRecordsCondition(bucket); got.Expression != want || got.Title != gcp.CatalogRepositoryRecordsConditionTitlePrefix+tf.BuildIdentityAccountID {
		t.Errorf("the identity's records condition is %+v, want %s under the title for %s", got, want, tf.BuildIdentityAccountID)
	}
}

// TestCatalogCheckSpecIgnoresOldAccountFields: the repository's own build
// account and its git credential are not facts the job needs (D3815). Every
// build it submits runs as the project's build identity (B6) and clones
// through the installation's credentials service (IS8), so neither field
// decides anything: a spec an earlier release's update wrote, carrying both, is
// read as the catalog it names, and one carrying neither — the shape this
// release's producer writes — is read too rather than refused for the absence.
//
// A value either field does carry reaches nothing, so the reader hands it back
// as the bytes it was: nothing normalizes it and nothing compares it against
// the project's own identity, which is what the cross-check that is gone did.
func TestCatalogCheckSpecIgnoresOldAccountFields(t *testing.T) {
	cc, lc := installationCatalogCheck(t, catalogProducerLocal, infra.InstallOptions{})
	if cc == nil {
		t.Fatal("the installation tfvars carry no catalog_check")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(cc.Env[infra.CatalogCheckSpecEnv]), &doc); err != nil {
		t.Fatalf("%s: %v", infra.CatalogCheckSpecEnv, err)
	}
	repos, ok := doc["repositories"].([]any)
	if !ok || len(repos) != 2 {
		t.Fatalf("the spec names the repositories %v, want the local config's two", doc["repositories"])
	}
	for _, name := range []string{infra.ProjectEnv, infra.GCPProjectEnv, infra.RegionEnv, infra.BucketEnv} {
		t.Setenv(name, cc.Env[name])
	}
	read := func(t *testing.T, d map[string]any) catalogJobEnv {
		t.Helper()
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(catalogCheckSpecEnv, string(raw))
		e, err := readCatalogJobEnv()
		if err != nil {
			t.Fatalf("the job refuses the spec (%v): an installation whose spec carries neither field would run no check at all", err)
		}
		return e
	}

	// The shape this release's producer writes: neither field anywhere.
	for _, r := range repos {
		m, ok := r.(map[string]any)
		if !ok {
			t.Fatalf("the spec's repository %v is not an object", r)
		}
		delete(m, "build_service_account")
		delete(m, "git_secret_id")
	}
	e := read(t, doc)
	if len(e.spec.Repositories) != 2 {
		t.Fatalf("the reader read %d repositories, want the spec's two", len(e.spec.Repositories))
	}
	for _, r := range e.spec.Repositories {
		if r.BuildServiceAccount != "" || r.GitSecretID != "" {
			t.Errorf("the reader read %s's account and credential as %q and %q, want both empty", r.Repo, r.BuildServiceAccount, r.GitSecretID)
		}
	}

	// And the shape an earlier update left: both present, the account another
	// project's, and empty on the second repository — which is the value the
	// requirement that is gone refused.
	other := "fugaro-b-acme-app@proj-9999.iam.gserviceaccount.com"
	for i, r := range repos {
		m := r.(map[string]any)
		m["build_service_account"], m["git_secret_id"] = other, "projects/proj-9999/secrets/elsewhere"
		if i == 1 {
			m["build_service_account"], m["git_secret_id"] = "", ""
		}
	}
	e = read(t, doc)
	if got := e.spec.Repositories[0].BuildServiceAccount; got != other {
		t.Errorf("the reader read the account as %q, want the spec's own %q: nothing normalizes it", got, other)
	}
	if got := e.spec.Repositories[0].GitSecretID; got != "projects/proj-9999/secrets/elsewhere" {
		t.Errorf("the reader read the credential as %q, want the spec's own", got)
	}
	if e.name != lc.Name || e.gcpProject != lc.GCPProject {
		t.Errorf("the reader read the project as %s/%s, want %s/%s", e.name, e.gcpProject, lc.Name, lc.GCPProject)
	}
}

// catalogResubmitLocal is the installation the resubmitter below is about: one
// repository, one Dockerfile-sourced entry, and the credentials service address
// an entry's build asks for the git credential it clones with (IS8). The
// workflow is `app` so the smoke spec the rebuild submits is the one
// catalogCheckSelftest renders.
const catalogResubmitLocal = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
registry_host: us-east5-docker.pkg.dev/proj-1234
credentials_service: { url: https://credentials.example.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
repos:
  acme/app: { provider: bitbucket, workflows: [app] }
image_catalog:
  entries:
    - name: tools
      tags: [node]
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/tools.Dockerfile }
`

// putResubmitRecord writes what a rebuild of entry reads from the runs bucket:
// the definition the manual build copied, and the record that build left — at
// the project-wide key A1 reads first, with nothing under the legacy one.
func putResubmitRecord(t *testing.T, gcs *gcpfake.GCS, entry config.Entry) (gen int64, sum [32]byte) {
	t.Helper()
	defKey, err := config.CatalogDockerfileKey(entry.Name)
	if err != nil {
		t.Fatal(err)
	}
	gcs.Put(catalogBuildBucket, defKey, []byte(catalogCheckAppDef))
	_, gen, err = gcs.Bucket(t, catalogBuildBucket).Read(context.Background(), defKey)
	if err != nil {
		t.Fatal(err)
	}
	sum = sha256.Sum256([]byte(catalogCheckAppDef))
	recKey, err := gcp.CatalogRecordKey(entry.Name)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(imagecheck.CatalogRecordState{
		Version: imagecheck.CatalogRecordVersion, Entry: entry.Name, SourceCommit: catalogCheckCommit,
		DefinitionGeneration: gen, DefinitionSHA256: hex.EncodeToString(sum[:]),
		TemplateSalt: gcp.TemplateSalt(Version), BaseRef: checkBase, BaseDigest: checkBaseDigest,
		Epoch: imagecheck.BaseEpoch, BuiltAt: time.Now().Add(-time.Hour).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	gcs.Put(catalogBuildBucket, recKey, rec)

	return gen, sum
}

// seedCatalogResubmit is the world a resubmit reads: the local config, its
// one entry, the Cloud Build fake, and the runs bucket holding the entry's
// copied definition and the record its last build wrote.
func seedCatalogResubmit(t *testing.T, local string) (lc *localcfg.Config, cat *config.Catalog, entry config.Entry, fb *gcpfake.Build, gcs *gcpfake.GCS, gen int64, sum [32]byte) {
	t.Helper()
	var err error
	lc, err = localcfg.Parse([]byte(local))
	if err != nil {
		t.Fatal(err)
	}
	cat = lc.ImageCatalogEffective(nil)
	if cat == nil || len(cat.Entries) != 1 {
		t.Fatalf("the local config's catalog = %+v", cat)
	}
	entry = cat.Entries[0]

	fb, gcs = gcpfake.NewBuild(t), gcpfake.NewGCS(t)
	oldBucket, oldEndpoints, oldProvider := openRecordBucket, checkEndpoints, openCatalogProvider
	t.Cleanup(func() { openRecordBucket, checkEndpoints, openCatalogProvider = oldBucket, oldEndpoints, oldProvider })
	openRecordBucket = func(_ context.Context, url string) (*blobx.Bucket, error) {
		if url != lc.RecordBucketURL() {
			t.Errorf("the resubmitter opened %s, want the runs bucket %s", url, lc.RecordBucketURL())
		}
		return gcs.Bucket(t, catalogBuildBucket), nil
	}
	checkEndpoints = gcp.Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}
	openCatalogProvider = func([]string, func(string)) (string, gitprov.Opener, error) {
		t.Error("the resubmitter opened a repository: a rebuild reads the definition and the record from the runs bucket and nothing else")
		return "", nil, errors.New("no repository")
	}

	gen, sum = putResubmitRecord(t, gcs, entry)
	return
}

// TestCatalogResubmitterSubmitsAsTheIdentity: a rebuild `fugaro update` submits
// is the job's own request (R1, B2) — the project's build identity (B6), the
// installation's credentials service as the one place the clone step asks for
// the git credential (IS8, D3330), the definition the runs bucket holds pinned
// by generation and sha256, and the commit the entry's record names.
//
// Nothing on the path opens a checkout or reads a repository: the record is
// read at the project-wide key A1 writes (builds/catalog/<entry>/image.json),
// with no legacy record beside it, and the provider a checkout would be opened
// through fails this test if it is asked for at all.
func TestCatalogResubmitterSubmitsAsTheIdentity(t *testing.T) {
	lc, cat, entry, fb, _, gen, sum := seedCatalogResubmit(t, catalogResubmitLocal)
	id, _, err := newCatalogResubmitter(lc, cat).Resubmit(context.Background(), entry)
	if err != nil {
		t.Fatalf("Resubmit: %v", err)
	}
	if id != "b0001" {
		t.Fatalf("the resubmitter answered the build %q, want the Cloud Build fake's first", id)
	}

	slug := mustSlug("bitbucket", "acme/app")
	want, err := gcp.CatalogBuildRequest("proj-1234", gcp.CatalogBuildSpec{
		Entry: entry.Name, Slug: slug,
		GitProvider: "bitbucket", RepoURL: "https://bitbucket.org/acme/app.git", BaseBranch: "main",
		GitUser: bitbucket.GitUsername,
		Base:    lc.BaseImage(config.BaseKind), Image: catalogBuildImage(t, entry.Name),
		Definition:            gcp.CatalogDefinition{SourceCommit: catalogCheckCommit, Generation: gen, SHA256: hex.EncodeToString(sum[:])},
		ServiceAccount:        gcp.BuildIdentityEmail("proj-1234"),
		MachineType:           lc.Build.MachineType,
		Bucket:                "gs://" + catalogBuildBucket,
		CredentialsServiceURL: "https://credentials.example.com",
		TemplateSalt:          gcp.TemplateSalt(Version),
		Epoch:                 imagecheck.BaseEpoch,
		Selftest:              catalogCheckSelftest(t, "acme/app", catalogCheckCommit),
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var wantMap map[string]any
	if err := json.Unmarshal(data, &wantMap); err != nil {
		t.Fatal(err)
	}
	if got := fb.Last(); !reflect.DeepEqual(got, wantMap) {
		t.Fatalf("request =\n%v\nwant\n%v", got, wantMap)
	}
	if got := fb.Last()["serviceAccount"]; got != "projects/proj-1234/serviceAccounts/"+gcp.BuildIdentityEmail("proj-1234") {
		t.Errorf("the rebuild runs as %v, want the project's build identity and never a repository's account", got)
	}
}

// TestCatalogCheckSpecCarriesNoBuildBound: the spec records no count of builds
// (D1543), because no installation has one to record — the marker's
// max_image_builds is gone and the run has no count of its own either (D3444:
// it rebuilds every stale entry, four at a time). What bounds a build's cost is
// the lease it takes (D1554), and this pins that the removal really reached the
// bytes on the wire rather than leaving a key the reader would silently ignore.
//
// The other direction — the mixture `fugaro update` leaves behind, since the
// spec and the job image swap without an order between them — is pinned beside
// it: a spec the release behind rendered (version 1, with the count) is read
// here as the catalog it names, with the count ignored, because
// json.Unmarshal is not strict about a key a newer document dropped and
// nothing else about the two versions differs.
func TestCatalogCheckSpecCarriesNoBuildBound(t *testing.T) {
	cc, lc := installationCatalogCheck(t, catalogProducerLocal, infra.InstallOptions{})
	if cc == nil {
		t.Fatal("the installation tfvars carry no catalog_check")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(cc.Env[infra.CatalogCheckSpecEnv]), &doc); err != nil {
		t.Fatalf("%s: %v", infra.CatalogCheckSpecEnv, err)
	}
	if v, ok := doc["max_image_builds"]; ok {
		t.Fatalf("the spec still records an image build bound (%v): no installation has one to record, and the job's own count is what bounds a night's builds", v)
	}
	for _, name := range []string{infra.ProjectEnv, infra.GCPProjectEnv, infra.RegionEnv, infra.BucketEnv} {
		t.Setenv(name, cc.Env[name])
	}
	t.Setenv(catalogCheckSpecEnv, cc.Env[infra.CatalogCheckSpecEnv])
	e, err := readCatalogJobEnv()
	if err != nil {
		t.Fatalf("readCatalogJobEnv: %v", err)
	}
	if e.spec.Version != infra.CatalogCheckSpecVersion || e.name != lc.Name {
		t.Fatalf("the reader read %+v, want the spec this installation writes", e.spec)
	}

	// The release behind's bytes: the same document with the count it wrote and
	// the version it wrote them under.
	doc["version"] = 1
	doc["max_image_builds"] = 1
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(catalogCheckSpecEnv, string(raw))
	e, err = readCatalogJobEnv()
	if err != nil {
		t.Fatalf("the job refuses the spec the release behind wrote, so an installation whose job image was rebuilt before its spec was written runs no check at all: %v", err)
	}
	if len(e.spec.Repositories) != 2 || len(e.spec.Catalog.Entries) != 4 {
		t.Fatalf("the reader read the older document as %+v", e.spec)
	}
}

// TestCatalogCheckSpecVersionIsRefusedWhenItIsNotOne: the version is the
// document's own gate, and a job whose bytes say something else is one nothing
// may decide the catalog from: it starts nothing rather than deciding every
// entry of the project from a document it does not understand.
func TestCatalogCheckSpecVersionIsRefusedWhenItIsNotOne(t *testing.T) {
	cc, _ := installationCatalogCheck(t, catalogProducerLocal, infra.InstallOptions{})
	if cc == nil {
		t.Fatal("the installation tfvars carry no catalog_check")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(cc.Env[infra.CatalogCheckSpecEnv]), &doc); err != nil {
		t.Fatalf("%s: %v", infra.CatalogCheckSpecEnv, err)
	}
	doc["version"] = 0
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{infra.ProjectEnv, infra.GCPProjectEnv, infra.RegionEnv, infra.BucketEnv} {
		t.Setenv(name, cc.Env[name])
	}
	t.Setenv(catalogCheckSpecEnv, string(raw))
	if _, err := readCatalogJobEnv(); err == nil || !strings.Contains(err.Error(), catalogCheckSpecEnv) {
		t.Fatalf("err = %v, want a spec of version 0 refused, naming %s", err, catalogCheckSpecEnv)
	}
}

// TestInstallOptionsReadsTheJobsPausedSettingFromTheLayer: the setting's whole
// path, from the owner's layer file to the installation's own variable. The two
// hops are tested apart — jobsPaused reads the file, internal/infra's own tests
// take the options — so this is the line between them, and the one a change
// could drop with neither of the others noticing.
//
// The layer being silent runs the check (D3444), so the file's own answer is
// what both directions of this table are read through.
func TestInstallOptionsReadsTheJobsPausedSettingFromTheLayer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	lc, err := localcfg.Parse([]byte(catalogProducerLocal))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		what   string
		layer  string // "" writes no layer file at all
		paused bool
	}{
		{"no layer file", "", false},
		{"a layer that says nothing about jobs", "version: 1\nproject: aurora\ngcp_project: proj-1234\n", false},
		{"a layer that starts the check", "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: false }\n", false},
		{"a layer that stops the check", "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: true }\n", true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			path := localLayerPath(t)
			if tc.layer == "" {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.layer), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			spec, err := installOptions(&initOptions{}, lc)
			if err != nil {
				t.Fatalf("installOptions: %v", err)
			}
			if spec.CatalogCheck == nil {
				t.Fatal("the installation plans no catalog check, and this local config produces one")
			}
			if spec.CatalogCheck.Paused != tc.paused {
				t.Errorf("the installation's catalog check carries paused %v, want %v: the layer is what decides it", spec.CatalogCheck.Paused, tc.paused)
			}
		})
	}
}

// TestTheInstallationTakesTheJobsSettingFromThePublishedLayer: the half of R13's
// setting a local layer file cannot always answer. The installation stage
// applies before the layer stage, and that stage does not always leave the
// file's bytes in place: it seeds a file that is not there FROM the published
// object (D830), and it re-seeds one the object has moved past (D854's stale
// state, where the file's bytes are discarded for the object's). Reading the
// file alone in either state would apply the file's answer where the project
// published another. Since the check runs unless the layer stops it (D3444),
// what the correction carries here is a stop: a file seeded silent while the
// published object says paused: true would run a project-wide schedule the
// project had stopped, until the next update put it back. The published object
// is the project's answer there, and in every other state the file wins,
// whatever it says: it is the one this run publishes.
//
// The read is the layer stage's own (layerPlanFor, and through it
// layerPublishedRead), so the two agree about the bucket and about which state
// this run is in, and a config whose endpoints are fakes reads nothing here
// either.
func TestTheInstallationTakesTheJobsSettingFromThePublishedLayer(t *testing.T) {
	const (
		started = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: false }\n"
		stopped = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: true }\n"
		silent  = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
	)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	lc, err := localcfg.Parse([]byte(catalogProducerLocal))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		what      string
		file      string // "" writes no local layer file, "unreadable" one this CLI does not read
		published string // "" publishes no layer at all
		readErr   bool
		// recorded is the generation this machine's config says its layer file
		// was written from; "" is the first run, which has none to compare
		// against. The stub publishes generation 7, so anything else is stale.
		recorded string
		want     bool
		reads    bool // whether the run reads the bucket at all
	}{
		{"no local file, the published layer starts the check", "", started, false, "", false, true},
		{"no local file, the published layer stops the check", "", stopped, false, "", true, true},
		{"no local file, the published layer says nothing", "", silent, false, "", false, true},
		{"no local file, no published layer", "", "", false, "", false, true},
		{"no local file, the bucket cannot be read", "", stopped, true, "", false, true},
		{"no local file, a published layer this CLI does not read", "", "version: 1\njobz: {}\n", false, "", false, true},
		{"the local file says nothing, the published one starts the check", silent, started, false, "", false, true},
		{"the local file starts the check, the published one stops it", started, stopped, false, "7", false, true},
		{"the local file differs from the published one with no generation recorded", started, stopped, false, "", true, true},
		{"the local file is one this CLI does not read", "unreadable", started, false, "", false, false},
		{"the local file is stale and says nothing, the published one starts the check", silent, started, false, "3", false, true},
		{"the local file is stale and starts the check, the published one stops it", started, stopped, false, "3", true, true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			lc.LayerGeneration = tc.recorded
			path := localLayerPath(t)
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			switch tc.file {
			case "":
			case "unreadable":
				unreadableLayerFile(t, path, "symlink")
			default:
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// The installation's spec as the door builds it — from this file —
			// and then the run's own correction of it, in that order.
			spec, err := installOptions(&initOptions{}, lc)
			if err != nil {
				t.Fatalf("installOptions: %v", err)
			}
			if spec.CatalogCheck == nil {
				t.Fatal("the installation plans no catalog check, and this local config produces one")
			}
			var read bool
			old := layerPublishedRead
			t.Cleanup(func() { layerPublishedRead = old })
			layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
				read = true
				if tc.readErr {
					return nil, 0, false, errors.New("the bucket answered with a refusal")
				}
				if tc.published == "" {
					return nil, 0, false, nil
				}
				return []byte(tc.published), 7, true, nil
			}
			got, _ := (&initRun{}).publishedJobsPaused(context.Background(), lc, spec)
			if read != tc.reads {
				t.Errorf("the bucket was read: %v, want %v", read, tc.reads)
			}
			if got.CatalogCheck == nil {
				t.Fatal("the spec lost its catalog check")
			}
			if got.CatalogCheck.Paused != tc.want {
				t.Errorf("the installation applies paused %v, want %v", got.CatalogCheck.Paused, tc.want)
			}
		})
	}

	// An installation with neither of the scheduled jobs reads nothing: there
	// is no value to correct, and the read would be a bucket call this run does
	// not owe.
	old := layerPublishedRead
	t.Cleanup(func() { layerPublishedRead = old })
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		t.Fatal("the bucket was read for an installation with neither of the scheduled jobs")
		return nil, 0, false, nil
	}
	if got, _ := (&initRun{}).publishedJobsPaused(context.Background(), lc, infra.InstallationSpec{}); got.CatalogCheck != nil {
		t.Errorf("a spec with no catalog check came back with one: %+v", got.CatalogCheck)
	}
}

// TestTheInstallationTakesTheReportsJobSettingFromThePublishedLayer: the
// reports job's half of the same correction (R7). Its schedule is stopped by
// default and started by jobs.reports.paused alone, so a run whose local layer
// file is not the project's answer — one the layer stage seeds FROM the
// published object, or re-seeds because the object has moved past it (D854) —
// would apply a stop the project never asked for and leave the job idle until
// the next update.
//
// The two keys are one object, so the answers are read together: a document
// that starts both jobs corrects both, and the bucket is read once. The catalog
// check's own default is the other direction (D3444: it runs unless the layer
// stops it), so the same object carries both answers and only one of them is
// the stop this test's own job is about.
func TestTheInstallationTakesTheReportsJobSettingFromThePublishedLayer(t *testing.T) {
	const (
		both            = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: false }\n  reports: { paused: false }\n"
		silent          = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
		stopped         = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  reports: { paused: true }\n"
		checkStoppedJob = "version: 1\nproject: aurora\ngcp_project: proj-1234\njobs:\n  catalog_check: { paused: true }\n  reports: { paused: false }\n"
	)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	lc, err := localcfg.Parse([]byte(catalogProducerLocal))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		what      string
		file      string // "" writes no local layer file
		published string // "" publishes no layer at all
		recorded  string // the generation this machine's file was written from; "" is the first run
		want      bool
		// check is the catalog check's answer out of the same read (D3444:
		// running by default, stopped by the layer).
		check bool
	}{
		{"no local file, the published layer starts the job", "", both, "", false, false},
		{"the local file is stale, the published layer starts the job", silent, both, "3", false, false},
		{"the local file is the published one, and it starts the job", both, both, "7", false, false},
		{"the local file is the published one, and it stops the job", stopped, stopped, "7", true, false},
		{"no local file, no published layer", "", "", "", true, false},
		{"no local file, the published layer stops the check", "", checkStoppedJob, "", false, true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			lc.LayerGeneration = tc.recorded
			path := localLayerPath(t)
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if tc.file != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			spec, err := installOptions(&initOptions{}, lc)
			if err != nil {
				t.Fatalf("installOptions: %v", err)
			}
			if spec.Reports == nil {
				t.Fatal("the installation plans no reports job, and this local config records a base image")
			}
			var reads int
			old := layerPublishedRead
			t.Cleanup(func() { layerPublishedRead = old })
			layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
				reads++
				if tc.published == "" {
					return nil, 0, false, nil
				}
				return []byte(tc.published), 7, true, nil
			}
			got, _ := (&initRun{}).publishedJobsPaused(context.Background(), lc, spec)
			if reads != 1 {
				t.Errorf("the bucket was read %d times, want 1: the two keys are one object, and one read answers for both", reads)
			}
			if got.Reports == nil {
				t.Fatal("the spec lost its reports job")
			}
			if got.Reports.Paused != tc.want {
				t.Errorf("the installation applies the reports schedule paused %v, want %v: the setting is the project layer's, and this run's own file is not always the project's answer", got.Reports.Paused, tc.want)
			}
			// The two keys are corrected together, from the one read: the
			// document starts both jobs, so whenever it is the project's answer
			// the catalog check comes back as that document wrote it.
			if got.CatalogCheck == nil {
				t.Fatal("the spec lost its catalog check")
			}
			if got.CatalogCheck.Paused != tc.check {
				t.Errorf("the catalog check comes back paused %v, want %v: the two keys are one object, and one read answers for both", got.CatalogCheck.Paused, tc.check)
			}
		})
	}
}

const catalogResubmitStagedCommit = "89abcdef0123456789abcdef0123456789abcdef"

// TestCatalogResubmitNamesItsCommit: Resubmit answers the source it pinned, the
// commit the entry's record names.
func TestCatalogResubmitNamesItsCommit(t *testing.T) {
	lc, cat, entry, _, _, _, _ := seedCatalogResubmit(t, catalogResubmitLocal)
	_, src, err := newCatalogResubmitter(lc, cat).Resubmit(context.Background(), entry)
	if err != nil {
		t.Fatal(err)
	}
	want := catalogBuildSource{Entry: "tools", Repo: "acme/app", Commit: catalogCheckCommit, Why: catalogWhyLastBuild}
	if src != want {
		t.Fatalf("source = %+v, want %+v", src, want)
	}
}

// TestCatalogResubmitContextNamesTheStagedCommit: an entry with a context is
// pinned to the commit the copy staged, not the record's.
func TestCatalogResubmitContextNamesTheStagedCommit(t *testing.T) {
	local := strings.Replace(catalogResubmitLocal, "path: .fugaro/tools.Dockerfile }", "path: .fugaro/tools.Dockerfile, branch: dev, context: . }", 1)
	lc, cat, entry, _, gcs, _, _ := seedCatalogResubmit(t, local)
	hashKey, err := config.CatalogContextHashKey(entry.Name)
	if err != nil {
		t.Fatal(err)
	}
	commitKey, err := config.CatalogContextCommitKey(entry.Name)
	if err != nil {
		t.Fatal(err)
	}
	gcs.Put(catalogBuildBucket, hashKey, []byte(strings.Repeat("7", 64)))
	gcs.Put(catalogBuildBucket, commitKey, []byte(catalogResubmitStagedCommit))
	_, src, err := newCatalogResubmitter(lc, cat).Resubmit(context.Background(), entry)
	if err != nil {
		t.Fatal(err)
	}
	if src.Commit != catalogResubmitStagedCommit || src.Branch != "dev" || src.Why != catalogWhyLastBuild {
		t.Fatalf("source = %+v, want the staged commit on branch dev", src)
	}
}

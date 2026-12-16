package cli

//fugaro:labels image

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// The project's catalog check job (D1148 (i)): one run of the project's own
// Cloud Run job decides every entry of the project's image catalog, and
// submits at most one Cloud Build per entry that fires — as that entry's own
// repository's build account, never as the job's own.

// catalogCheckCommit is the commit the fixture's records name: what a rebuild
// is pinned to, since the job clones nothing.
const catalogCheckCommit = "0123456789abcdef0123456789abcdef01234567"

const (
	catalogCheckAppDef   = "FROM example.invalid/app\nRUN true\n"
	catalogCheckOtherDef = "FROM example.invalid/other\nRUN true\n"
	// catalogCheckServiceURL is the installation's credentials service as the
	// job's environment names it on every installation that deployed one (IS8,
	// D3330): a rebuild's credential step asks it for the git credential the
	// build clones with, and the request carries the same address.
	catalogCheckServiceURL = "https://credentials.example.com"
)

// catalogCheckEntry is the definition of the catalog entry named name: two
// entries whose Dockerfiles are acme/app's (tools, extra), one whose Dockerfile
// is acme/other's (runtime), and one prebuilt image.
func catalogCheckEntry(name string) config.Entry {
	if name == "prebuilt" {
		return config.Entry{Name: name, Tags: []string{"docker"},
			Source: config.Source{Kind: config.SourceImage, Image: "docker.io/library/node:22"}}
	}
	repo := "acme/app"
	if name == "runtime" {
		repo = "acme/other"
	}
	return config.Entry{Name: name, Tags: []string{"node"},
		Source: config.Source{Kind: config.SourceDockerfile, Repo: repo, Path: ".fugaro/" + name + ".Dockerfile"}}
}

// catalogCheckCatalog is the project's published catalog: the entries a test
// names, so each test's catalog holds exactly the entries it seeds.
func catalogCheckCatalog(names ...string) *config.Catalog {
	cat := &config.Catalog{}
	for _, n := range names {
		cat.Entries = append(cat.Entries, catalogCheckEntry(n))
	}
	return cat
}

// catalogCheckSpecFor renders the job's spec from cat, the way the
// installation renders it at fugaro update: a dockerfile-sourced entry goes to
// the repository its source names, and an entry with no repository of its own
// (an inline definition, a prebuilt image) to the project's first repository.
//
// The spec carries no count of builds: the run's own figure is gone (D1543) and
// what bounds a night is the lease each build takes (D1550), so no installation
// has one to render here any more.
func catalogCheckSpecFor(t *testing.T, cat *config.Catalog) catalogCheckSpec {
	t.Helper()
	spec := catalogCheckSpec{
		Version: infra.CatalogCheckSpecVersion, Catalog: cat,
		BaseImages:  map[string]string{config.BaseKind: checkBase},
		MachineType: "E2_HIGHCPU_8", BuildRegion: "us-east5",
		// The installation's Firebase project, deliberately not the GCP
		// project the job runs in: the lease proves the pair it was handed,
		// and a fixture that handed it one value for both would pass over a
		// job that never read the field.
		FirebaseProject: "aurora-fp",
	}
	for i, repo := range []string{"acme/app", "acme/other"} {
		slug := mustSlug("bitbucket", repo)
		r := catalogCheckRepo{
			Repo: repo, Slug: slug, Provider: "bitbucket",
			RepoURL: "https://bitbucket.org/" + repo + ".git", BaseBranch: "main",
			GitSecretID: gcp.SecretID(slug, "bitbucket-token"), GitUser: bitbucket.GitUsername,
			Workflow: "app", BuildServiceAccount: "fugaro-b-" + slug + "@proj-1234.iam.gserviceaccount.com",
		}
		for _, e := range cat.Entries {
			switch {
			case e.Source.Kind == config.SourceDockerfile && e.Source.Repo == repo:
				r.Entries = append(r.Entries, e.Name)
			case e.Source.Kind != config.SourceDockerfile && i == 0:
				r.Entries = append(r.Entries, e.Name)
			}
		}
		if len(r.Entries) > 0 {
			spec.Repositories = append(spec.Repositories, r)
		}
	}
	return spec
}

// catalogCheckFixture is the job's world: the runs bucket (a GCS fake, so the
// copied definition has an object generation), the Cloud Build fake its
// rebuilds are submitted to, and the registry fake the base's digest is read
// from.
type catalogCheckFixture struct {
	fb    *gcpfake.Build
	gcs   *gcpfake.GCS
	reg   *gcpfake.Registry
	spec  catalogCheckSpec
	slugs map[string]string // repository -> slug
}

// newCatalogCheckJob installs the project's catalog check job for spec: the
// fakes, and the environment fugaro update sets on the job.
func newCatalogCheckJob(t *testing.T, spec catalogCheckSpec) *catalogCheckFixture {
	t.Helper()
	f := &catalogCheckFixture{fb: gcpfake.NewBuild(t), gcs: gcpfake.NewGCS(t), reg: gcpfake.NewRegistry(t), spec: spec,
		slugs: map[string]string{}}
	for _, r := range spec.Repositories {
		f.slugs[r.Repo] = r.Slug
	}
	oldBucket, oldEndpoints, oldRegistry := checkOpenBucket, checkEndpoints, checkRegistry
	t.Cleanup(func() { checkOpenBucket, checkEndpoints, checkRegistry = oldBucket, oldEndpoints, oldRegistry })
	checkOpenBucket = func(_ context.Context, url string) (*blobx.Bucket, error) {
		if url != "gs://"+catalogBuildBucket {
			t.Errorf("the catalog check opened %s, want the runs bucket", url)
		}
		return f.gcs.Bucket(t, catalogBuildBucket), nil
	}
	checkEndpoints = gcp.Endpoints{CloudBuild: f.fb.URL + "/", NoAuth: true}
	checkRegistry = func() *imagecheck.Registry {
		return &imagecheck.Registry{HTTP: &http.Client{}, Google: &http.Client{}, Endpoint: func(string) string { return f.reg.URL }}
	}
	f.reg.SetManifest("proj-1234/fugaro-base/fugaro-base", "dev-abc", checkBaseDigest)

	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_PROJECT", "aurora")
	t.Setenv("FUGARO_GCP_PROJECT", "proj-1234")
	t.Setenv("FUGARO_REGION", "us-east5")
	t.Setenv("FUGARO_BUCKET", "gs://"+catalogBuildBucket)
	// The installation's credentials service, which the job's environment
	// carries on every installation that deployed one (infra's
	// CatalogCheckSpec, IS8): a rebuild's credential step asks it for the git
	// credential the build clones with, so a job without the address submits
	// no rebuild at all.
	t.Setenv(providers.EnvCredentialsServiceURL, catalogCheckServiceURL)
	t.Setenv(catalogCheckSpecEnv, string(data))
	return f
}

// seed copies definition into the runs bucket as entry's Dockerfile and writes
// the record a build of it would have written, built FROM the base at the
// current epoch. A test that wants a stale entry passes another epoch. It
// returns the copy's object generation and its sha256, which are what a
// rebuild of it pins.
func (f *catalogCheckFixture) seed(t *testing.T, entry, repo, definition string, epoch int) (int64, string) {
	t.Helper()
	key, err := config.CatalogDockerfileKey(entry)
	if err != nil {
		t.Fatal(err)
	}
	f.gcs.Put(catalogBuildBucket, key, []byte(definition))
	data, gen, err := f.gcs.Bucket(t, catalogBuildBucket).Read(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	f.putRecord(t, entry, repo, gen, hex.EncodeToString(sum[:]), epoch)
	return gen, hex.EncodeToString(sum[:])
}

// putRecord writes the record a build of entry would have left, built FROM the
// base at epoch, without copying a definition: the state a build of a
// definition the bucket no longer has leaves behind.
func (f *catalogCheckFixture) putRecord(t *testing.T, entry, repo string, gen int64, sum string, epoch int) {
	t.Helper()
	recKey, err := gcp.CatalogLegacyRecordKey(f.slugs[repo], entry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(imagecheck.CatalogRecordState{
		Version: imagecheck.CatalogRecordVersion, Entry: entry, SourceCommit: catalogCheckCommit,
		DefinitionGeneration: gen, DefinitionSHA256: sum,
		// The template the job's own binary would run: a record that names it
		// is a build of this same release, so the tests below are about the
		// triggers they name and not about the template one.
		TemplateSalt: gcp.TemplateSalt(Version),
		BaseRef:      checkBase, BaseDigest: checkBaseDigest, Epoch: epoch,
		BuiltAt: time.Now().Add(-time.Hour).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.gcs.Put(catalogBuildBucket, recKey, rec)
}

// raw is the bytes of the object at key, false when there is none.
func (f *catalogCheckFixture) raw(t *testing.T, key string) ([]byte, bool) {
	t.Helper()
	data, _, err := f.gcs.Bucket(t, catalogBuildBucket).Read(context.Background(), key)
	if errors.Is(err, blobx.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return data, true
}

// put stores data as the object a build or a check would have written at key.
func (f *catalogCheckFixture) put(t *testing.T, key string, data []byte) {
	t.Helper()
	f.gcs.Put(catalogBuildBucket, key, data)
}

func (f *catalogCheckFixture) state(t *testing.T, entry, repo string) *imagecheck.CatalogCheckState {
	t.Helper()
	data, _, err := f.gcs.Bucket(t, catalogBuildBucket).Read(context.Background(), imagecheck.CatalogCheckKey(f.slugs[repo], entry))
	if errors.Is(err, blobx.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := imagecheck.ParseCatalogCheckState(data)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// catalogCheckLine is one JSON log line of the catalog check job.
type catalogCheckLine struct {
	Severity        string   `json:"severity"`
	Event           string   `json:"event"`
	Entry           string   `json:"entry"`
	Repo            string   `json:"repo"`
	Decision        string   `json:"decision"`
	Reasons         []string `json:"reasons"`
	BuildID         *string  `json:"build_id"`
	LastBuildStatus string   `json:"last_build_status"`
	Error           string   `json:"error"`
	DryRun          bool     `json:"dry_run"`
	Message         string   `json:"message"`
}

func catalogLines(t *testing.T, out string) []catalogCheckLine {
	t.Helper()
	var lines []catalogCheckLine
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		var l catalogCheckLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("not a JSON line: %q", sc.Text())
		}
		if l.Event != "catalog-check" || l.Reasons == nil || l.BuildID == nil {
			t.Fatalf("line = %s", sc.Text())
		}
		lines = append(lines, l)
	}
	return lines
}

func runCatalogCheck(t *testing.T, args ...string) ([]catalogCheckLine, error) {
	t.Helper()
	out, stderr, err := executeJob(t, append([]string{"image", "check", "--job", "--catalog"}, args...)...)
	if stderr != "" {
		t.Logf("stderr: %s", stderr)
	}
	return catalogLines(t, out), err
}

// lineFor is the one line the run logged for entry.
func lineFor(t *testing.T, lines []catalogCheckLine, entry string) catalogCheckLine {
	t.Helper()
	var found []catalogCheckLine
	for _, l := range lines {
		if l.Entry == entry {
			found = append(found, l)
		}
	}
	if len(found) != 1 {
		t.Fatalf("lines for %s = %+v, want exactly one", entry, found)
	}
	return found[0]
}

// catalogCheckSelftest is the smoke spec a rebuild of entry submits, rendered
// from the image package rather than from the job's own helper: the two must
// be the same bytes.
func catalogCheckSelftest(t *testing.T, repo, commit string) []byte {
	t.Helper()
	spec, err := image.SpecForCloud(&config.Config{Workflows: map[string]config.Workflow{"app": {}}}, "app", commit, "https://bitbucket.org/"+repo+".git", false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestCatalogCheckJobRebuildsTheChangedEntryAsTheBuildIdentity: the job
// submits exactly the entry whose base moved, and the request is the one
// fugaro image build <entry> sends — the entry's own image in the shared
// registry, the copied definition pinned by generation and sha256, and the
// project's build identity, which is the account every catalog build runs as
// (B6) and never the repository's build account the request's slug names.
func TestCatalogCheckJobRebuildsTheChangedEntryAsTheBuildIdentity(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools", "runtime", "prebuilt")))
	f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch)
	gen, sum := f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch-1)

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}

	otherSlug := f.slugs["acme/other"]
	want, err := gcp.CatalogBuildRequest("proj-1234", gcp.CatalogBuildSpec{
		Entry: "runtime", Slug: otherSlug,
		GitProvider: "bitbucket", RepoURL: "https://bitbucket.org/acme/other.git", BaseBranch: "main",
		GitUser: bitbucket.GitUsername,
		Base:    checkBase, Image: catalogBuildImage(t, "runtime"),
		Definition:            gcp.CatalogDefinition{SourceCommit: catalogCheckCommit, Generation: gen, SHA256: sum},
		ServiceAccount:        gcp.BuildIdentityEmail("proj-1234"),
		MachineType:           "E2_HIGHCPU_8",
		Bucket:                "gs://" + catalogBuildBucket,
		CredentialsServiceURL: catalogCheckServiceURL,
		TemplateSalt:          gcp.TemplateSalt(Version),
		Epoch:                 imagecheck.BaseEpoch,
		Selftest:              catalogCheckSelftest(t, "acme/other", catalogCheckCommit),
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
	if got := f.fb.Last(); !reflect.DeepEqual(got, wantMap) {
		t.Fatalf("request =\n%v\nwant\n%v", got, wantMap)
	}

	// The entry that changed is the one that was rebuilt; the entry whose base
	// did not move is decided a skip.
	rt := f.state(t, "runtime", "acme/other")
	if rt == nil || rt.Decision != imagecheck.Rebuild || rt.BuildID != "b0001" || rt.BuildInputs == nil ||
		rt.BuildInputs.BaseDigest != checkBaseDigest || rt.BuildInputs.DefinitionSHA256 != sum || !slices.Equal(rt.Reasons, []string{imagecheck.ReasonBase}) {
		t.Fatalf("runtime check.json = %+v", rt)
	}
	if tools := f.state(t, "tools", "acme/app"); tools == nil || tools.Decision != imagecheck.Skip || len(tools.Reasons) != 0 {
		t.Fatalf("tools check.json = %+v", tools)
	}
	if l := lineFor(t, lines, "runtime"); l.Decision != imagecheck.Rebuild || *l.BuildID != "b0001" || l.Repo != "acme/other" || l.Severity != "INFO" {
		t.Fatalf("runtime line = %+v", l)
	}
	if l := lineFor(t, lines, "tools"); l.Decision != imagecheck.Skip {
		t.Fatalf("tools line = %+v", l)
	}
	// A prebuilt entry has nothing to build, and the job says so rather than
	// failing the run: it is passed over with no line of its own.
	for _, l := range lines {
		if l.Entry == "prebuilt" {
			t.Fatalf("prebuilt line = %+v, want none", l)
		}
	}
}

// TestCatalogCheckRebuildClonesWhatTheCopyBakes: the nightly job submits the
// request the manual build does, and the bake it composes (Baked) is read from
// the copied definition's own bytes (image_check_catalog.go) — the second of the
// two submit sites, and the one check 390's failure reached: a rebuild submitted
// with no baked checkout left the entry's build failing on the COPY the copy's
// own stages carry. The rebuild of a definition that bakes has the clone step
// produce the baked image; one that bakes nothing has none. Neither hands the
// entry's build step the git credential, which reaches the clone step's build
// alone (B8, F19).
func TestCatalogCheckRebuildClonesWhatTheCopyBakes(t *testing.T) {
	def, err := imagebake.Append([]byte(catalogCheckAppDef), imagebake.Plan{Baked: []imagebake.Repo{{
		Repo: "acme/app", Slug: mustSlug("bitbucket", "acme/app"),
		URL: "https://bitbucket.org/acme/app.git", Branch: "main",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	// The record was built from another epoch, so the job decides a rebuild
	// either way: the marker is the only difference between the two rows.
	moved := imagecheck.BaseEpoch - 1
	for name, tc := range map[string]struct {
		definition string
		bakes      bool
	}{
		"a definition that bakes":    {string(def), true},
		"a definition that does not": {catalogCheckAppDef, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
			f.seed(t, "tools", "acme/app", tc.definition, moved)
			if _, err := runCatalogCheck(t); err != nil {
				t.Fatal(err)
			}
			if got := buildPosts(f.fb); got != 1 {
				t.Fatalf("builds submitted = %d, want the one rebuild", got)
			}
			if catalogBuildStepCredential(t, f.fb) {
				t.Error("the rebuild's build step is handed the git credential: every entry's build is secret-free, and the credential reaches the clone step's build alone (B8, F19)")
			}
			if got := strings.Contains(buildStepArgs(t, f.fb, "catalog-clone"), "--target baked"); got != tc.bakes {
				t.Errorf("the rebuild's clone step builds a baked image = %v, want %v", got, tc.bakes)
			}
		})
	}
}

// TestCatalogCheckJobBuildsNothingFromAnUnreadableRecord: a record that cannot
// be read is not a record that is not there. It holds the definition the image
// was built from and the commit a rebuild is pinned to, so nothing is
// submitted for that entry and the run reports it.
func TestCatalogCheckJobBuildsNothingFromAnUnreadableRecord(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools", "runtime")))
	f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch)
	// A record with no version: the shape ParseCatalogRecordState refuses.
	key, err := gcp.CatalogLegacyRecordKey(f.slugs["acme/other"], "runtime")
	if err != nil {
		t.Fatal(err)
	}
	defKey, err := config.CatalogDockerfileKey("runtime")
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, defKey, []byte(catalogCheckOtherDef))
	f.put(t, key, []byte(`{"entry":"runtime","source_commit":"`+catalogCheckCommit+`"}`))

	lines, err := runCatalogCheck(t)
	if err == nil {
		t.Fatal("the catalog check reported no failure for an unreadable record")
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" || !strings.Contains(l.Error, "unreadable") ||
		!strings.Contains(l.Error, key) || *l.BuildID != "" {
		t.Fatalf("runtime line = %+v", l)
	}
	// The check state says the same thing, so the next run does not read this
	// entry as one that was never checked.
	if st := f.state(t, "runtime", "acme/other"); st == nil || st.Decision != imagecheck.CheckFailed || !strings.Contains(st.Error, "unreadable") {
		t.Fatalf("runtime check.json = %+v", st)
	}
}

// TestCatalogCheckJobLeavesAnUnreadableCheckStateAlone: the check state holds
// the back-off, so one that cannot be read is refused rather than treated as
// absent (a build known to fail would be paid for again) — and it is left on
// disk as it is, for a human, rather than overwritten with this run's decision.
func TestCatalogCheckJobLeavesAnUnreadableCheckStateAlone(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch-1)
	key := imagecheck.CatalogCheckKey(f.slugs["acme/other"], "runtime")
	f.put(t, key, []byte(`{"version":1,"decision":"nonsense"`))

	lines, err := runCatalogCheck(t)
	if err == nil {
		t.Fatal("the catalog check reported no failure for an unreadable check state")
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" || !strings.Contains(l.Error, "unreadable") || !strings.Contains(l.Error, key) {
		t.Fatalf("runtime line = %+v", l)
	}
	if data, ok := f.raw(t, key); !ok || string(data) != `{"version":1,"decision":"nonsense"` {
		t.Fatalf("check.json = %q, want it left as it was", data)
	}
}

// TestCatalogCheckJobBuildsNothingWithoutACopiedDefinition: a build submitted
// now would have nothing to build FROM, so a missing copy is an error for that
// entry — not a rebuild — and the message names the command that writes it.
func TestCatalogCheckJobBuildsNothingWithoutACopiedDefinition(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.putRecord(t, "runtime", "acme/other", 0, strings.Repeat("a", 64), imagecheck.BaseEpoch-1)

	lines, err := runCatalogCheck(t)
	if err == nil {
		t.Fatal("the catalog check reported no failure for an entry with no copied definition")
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" ||
		!strings.Contains(l.Error, "has no copied definition") || !strings.Contains(l.Error, "fugaro image build runtime") {
		t.Fatalf("runtime line = %+v", l)
	}
	if st := f.state(t, "runtime", "acme/other"); st == nil || st.Decision != imagecheck.CheckFailed {
		t.Fatalf("runtime check.json = %+v", st)
	}
}

// TestCatalogCheckJobBuildsNothingWithoutAStagedContext: an entry that names a
// build context is pinned to the digest and the commit the copy staged with it,
// so a copy that staged neither — or the digest but not the commit — is an
// error for that entry, not a rebuild, and the message names the command that
// stages them. A copy that never staged the context is not "nothing changed".
func TestCatalogCheckJobBuildsNothingWithoutAStagedContext(t *testing.T) {
	cat := &config.Catalog{Entries: []config.Entry{
		{Name: "tools", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/app", Path: ".fugaro/tools.Dockerfile", Context: "ci"}},
	}}
	for _, tc := range []struct {
		name         string
		hash, commit bool
		want         string
	}{
		{"no digest", false, false, "has no staged context digest"},
		{"no commit", true, false, "has no staged context commit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCatalogCheckJob(t, catalogCheckSpecFor(t, cat))
			gen, sum := f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch)
			f.putRecord(t, "tools", "acme/app", gen, sum, imagecheck.BaseEpoch)
			for _, obj := range []struct {
				put  bool
				key  func(string) (string, error)
				data string
			}{
				{tc.hash, config.CatalogContextHashKey, strings.Repeat("7", 64)},
				{tc.commit, config.CatalogContextCommitKey, catalogCheckCommit},
			} {
				if !obj.put {
					continue
				}
				key, err := obj.key("tools")
				if err != nil {
					t.Fatal(err)
				}
				f.put(t, key, []byte(obj.data))
			}

			lines, err := runCatalogCheck(t)
			if err == nil {
				t.Fatal("the catalog check reported no failure for a context entry with no staged context")
			}
			if got := buildPosts(f.fb); got != 0 {
				t.Fatalf("builds submitted = %d, want 0", got)
			}
			l := lineFor(t, lines, "tools")
			if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" ||
				!strings.Contains(l.Error, tc.want) || !strings.Contains(l.Error, "fugaro image build tools") {
				t.Fatalf("tools line = %+v", l)
			}
		})
	}
}

// TestCatalogCheckJobDryRunSubmitsAndRecordsNothing: --dry-run decides the
// whole catalog and writes nothing at all — no build, and no check.json, so a
// dry run cannot become the back-off the next real run reads.
func TestCatalogCheckJobDryRunSubmitsAndRecordsNothing(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch-1)

	lines, err := runCatalogCheck(t, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.Rebuild || !l.DryRun || *l.BuildID != "" || !slices.Equal(l.Reasons, []string{imagecheck.ReasonBase}) {
		t.Fatalf("runtime line = %+v", l)
	}
	if st := f.state(t, "runtime", "acme/other"); st != nil {
		t.Fatalf("runtime check.json = %+v, want none", st)
	}
}

// TestCatalogCheckJobForceRebuildsAnUnchangedEntry: --force decides a rebuild
// whatever the triggers say, and the entry whose base did not move is the one
// that is built.
func TestCatalogCheckJobForceRebuildsAnUnchangedEntry(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch)

	if _, err := runCatalogCheck(t); err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0 without --force", got)
	}

	lines, err := runCatalogCheck(t, "--force")
	if err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1 with --force", got)
	}
	if l := lineFor(t, lines, "runtime"); l.Decision != imagecheck.Rebuild || !slices.Equal(l.Reasons, []string{imagecheck.ReasonForce}) {
		t.Fatalf("runtime line = %+v", l)
	}
}

// TestCatalogCheckJobDecidesWithoutABaseDigest: a base image whose digest
// cannot be read is not a rebuild and not a failure. The base trigger reads the
// epoch, not the digest (D3446), so the entry is decided as it would be with
// one, the digest is left out of the decision's inputs, and the job says it
// could not read it.
func TestCatalogCheckJobDecidesWithoutABaseDigest(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch)
	f.reg.DeleteManifest("proj-1234/fugaro-base/fugaro-base", "dev-abc")

	out, stderr, err := executeJob(t, "image", "check", "--job", "--catalog")
	if err != nil {
		t.Fatalf("the job failed over a base image whose digest could not be read: %v\n%s\n%s", err, out, stderr)
	}
	if !strings.Contains(stderr, "could not read the base image's digest") {
		t.Errorf("the job does not say it could not read the base image's digest:\n%s", stderr)
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	l := lineFor(t, catalogLines(t, out), "runtime")
	if l.Decision != imagecheck.Skip || len(l.Reasons) != 0 || l.Severity != "INFO" {
		t.Fatalf("runtime line = %+v", l)
	}
	if st := f.state(t, "runtime", "acme/other"); st == nil || st.Decision != imagecheck.Skip || len(st.Reasons) != 0 {
		t.Fatalf("runtime check.json = %+v", st)
	}
}

// TestCatalogCheckJobFailsEveryAssignedEntryWhenItsBaseIsMissing: a job that
// cannot tell what every entry is built FROM decides nothing — every entry the
// spec assigns is check-failed, its check.json says the same, and no build is
// submitted for any of them.
func TestCatalogCheckJobFailsEveryAssignedEntryWhenItsBaseIsMissing(t *testing.T) {
	spec := catalogCheckSpecFor(t, catalogCheckCatalog("tools", "runtime"))
	spec.BaseImages = map[string]string{"legacy": checkBase}
	f := newCatalogCheckJob(t, spec)
	old := imagecheck.BaseEpoch - 1
	f.seed(t, "tools", "acme/app", catalogCheckAppDef, old)
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, old)

	lines, err := runCatalogCheck(t)
	if err == nil {
		t.Fatal("the catalog check reported no failure for a spec with no base image")
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	for _, entry := range []struct{ name, repo string }{{"tools", "acme/app"}, {"runtime", "acme/other"}} {
		l := lineFor(t, lines, entry.name)
		if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" || !strings.Contains(l.Error, catalogNotInstalledReason) {
			t.Fatalf("%s line = %+v", entry.name, l)
		}
		st := f.state(t, entry.name, entry.repo)
		if st == nil || st.Decision != imagecheck.CheckFailed || !strings.Contains(st.Error, catalogNotInstalledReason) {
			t.Fatalf("%s check.json = %+v", entry.name, st)
		}
	}
}

// TestCatalogCheckJobLeavesAnEntryWithNoRecordToItsOwnBuild: an entry the
// catalog has, with a definition copied and no build record, is due — and the
// job submits nothing, because the record is the only place a rebuild could
// read the commit its image bakes. The design's rule is that the schedule stays
// paused until every entry has a record, so a run that finds one missing is not
// a failed check: it is a WARNING naming the one command that builds it once,
// and the run exits 0.
func TestCatalogCheckJobLeavesAnEntryWithNoRecordToItsOwnBuild(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	key, err := config.CatalogDockerfileKey("runtime")
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, key, []byte(catalogCheckOtherDef))

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatalf("the catalog check failed for an entry with no build record: %v", err)
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.NeedsBuild || l.Severity != "WARNING" || !slices.Equal(l.Reasons, []string{imagecheck.ReasonNoRecord}) ||
		!strings.Contains(l.Error, "fugaro image build runtime") || *l.BuildID != "" {
		t.Fatalf("runtime line = %+v", l)
	}
	// The state says the same, so the next run reads the entry the same way
	// rather than as one whose check failed.
	st := f.state(t, "runtime", "acme/other")
	if st == nil || st.Decision != imagecheck.NeedsBuild || !slices.Equal(st.Reasons, []string{imagecheck.ReasonNoRecord}) ||
		!strings.Contains(st.Error, "fugaro image build runtime") {
		t.Fatalf("runtime check.json = %+v", st)
	}
}

// TestNightlyRebuildsAllStale: one night rebuilds every stale entry the spec
// assigns, four at a time (D3444). The run's own count of builds is gone
// (D1543) — the entries are as many as the catalog has gone stale — and what
// bounds the night is the lease each build takes (D1550), so a run that stopped
// at a figure of its own would leave the rest of the catalog stale for another
// night. The bound here is on how many go at once, not on how many go.
//
// Mutations caught: submitting only the first entry (five of the six entries
// stay stale with no build of their own), and submitting them one at a time
// (the peak in flight drops to 1).
func TestNightlyRebuildsAllStale(t *testing.T) {
	if catalogBuildsAtOnce != 4 {
		t.Fatalf("the job submits %d rebuilds at a time, and this test is written for the four D3444 names", catalogBuildsAtOnce)
	}
	// Six entries, so more than one round of four: every one of them has gone
	// stale, and every one of them is this run's to rebuild.
	entries := []string{"tools", "extra", "images", "checks", "web"}
	repos := map[string]string{"runtime": "acme/other"}
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog(append(entries, "runtime")...)))
	proxy := newCountingBuildProxy(t, f.fb.URL)
	checkEndpoints = gcp.Endpoints{CloudBuild: proxy.URL + "/", NoAuth: true}
	old := imagecheck.BaseEpoch - 1
	for _, e := range entries {
		f.seed(t, e, "acme/app", catalogCheckAppDef, old)
	}
	// runtime is acme/other's one entry, and its definition is that
	// repository's own.
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, old)
	all := append(entries, "runtime")

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatalf("the nightly run failed with every entry stale: %v", err)
	}
	if got := buildPosts(f.fb); got != len(all) {
		t.Fatalf("builds submitted = %d, want %d: a night rebuilds the whole catalog however many entries are stale", got, len(all))
	}
	ids := map[string]bool{}
	for _, e := range all {
		repo := cmp.Or(repos[e], "acme/app")
		l := lineFor(t, lines, e)
		if l.Decision != imagecheck.Rebuild || l.Severity != "INFO" || !slices.Equal(l.Reasons, []string{imagecheck.ReasonBase}) {
			t.Fatalf("%s line = %+v, want a rebuild this run submitted, for the base that moved", e, l)
		}
		if *l.BuildID == "" || ids[*l.BuildID] {
			t.Fatalf("%s line = %+v, want a build of its own (ids so far %v)", e, l, ids)
		}
		ids[*l.BuildID] = true
		// The entry's own check.json records the build it was rebuilt as, so the
		// next run backs off from a build that is really going.
		if st := f.state(t, e, repo); st == nil || st.Decision != imagecheck.Rebuild || st.BuildID != *l.BuildID || st.BuildInputs == nil {
			t.Fatalf("%s check.json = %+v, want the build %s recorded", e, st, *l.BuildID)
		}
	}
	if peak := proxy.peakInFlight(); peak <= 1 || peak > catalogBuildsAtOnce {
		t.Errorf("%d rebuilds were in flight at once, want more than one and at most %d (D3444)", peak, catalogBuildsAtOnce)
	}
}

// countingBuildProxy is the Cloud Build endpoint the fake is reached through,
// counting the submissions in flight at once: the job's own bound is a fact
// about how many go together, and a test that read the constant instead would
// pass over a run that submitted them one at a time.
type countingBuildProxy struct {
	*httptest.Server
	mu   sync.Mutex
	open int
	peak int
}

// hold is how long a submission is held before it reaches the fake: long
// enough that the four a run submits together are in flight together even on a
// slow machine, short enough to cost the test nothing.
const countingBuildProxyHold = 50 * time.Millisecond

func newCountingBuildProxy(t *testing.T, target string) *countingBuildProxy {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &countingBuildProxy{}
	rp := httputil.NewSingleHostReverseProxy(u)
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			rp.ServeHTTP(w, r)
			return
		}
		p.mu.Lock()
		p.open++
		if p.open > p.peak {
			p.peak = p.open
		}
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.open--
			p.mu.Unlock()
		}()
		time.Sleep(countingBuildProxyHold)
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *countingBuildProxy) peakInFlight() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peak
}

// TestCatalogCheckJobLeasesEachBuild: a build the nightly job submits is money
// nobody is watching, so it leases its estimated cost from the same budget the
// project's runs spend from, before Cloud Build is asked for it (D1554): the
// reservation is the whole estimate at the assignment's own machine and region,
// taken under the job's own service account — the account the installation
// grants the database role to, because a lease is an IAM write and the
// /buildleases path is denied to every client token — and the day counts it,
// since nothing here watches the build to its end.
//
// The two negative halves are the ones a quiet job would fail at silently. An
// installation whose database holds no budget backend submits its builds
// uncounted, after one warning naming the command that adds one: `fugaro
// update` re-deploys this job with the backend the same run sets up, and until
// then nothing counts what the schedule spends. And a build the project's caps
// have no room for is not submitted at all (D1550): the entry is recorded as a
// check failure naming the lease, rather than built past the cap it met.
func TestCatalogCheckJobLeasesEachBuild(t *testing.T) {
	t.Run("each build leases its cost from the project's budget", func(t *testing.T) {
		db := gcpfake.NewRTDB(t)
		adoptBudgetFake(db)
		buildBudgetCaps(db)
		stubBuildPricer(t)
		t.Setenv(infra.RTDBURLEnv, db.URL)

		f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
		f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch-1)
		lines, err := runCatalogCheck(t)
		if err != nil {
			t.Fatal(err)
		}
		if got := buildPosts(f.fb); got != 1 {
			t.Fatalf("builds submitted = %d, want the one the changed entry asks for", got)
		}
		if l := lineFor(t, lines, "tools"); l.Decision != imagecheck.Rebuild || *l.BuildID == "" {
			t.Fatalf("tools line = %+v, want the rebuild this run submitted", l)
		}
		// The lease, read the way every writer of this database reads one.
		client, err := newBudgetClient(context.Background(), db.URL, true)
		if err != nil {
			t.Fatal(err)
		}
		slug := f.slugs["acme/app"]
		var leases map[string]budget.BuildLease
		if _, err := client.Get(context.Background(), budget.PathCatalogBuildLeases(), &leases); err != nil {
			t.Fatalf("reading the project's catalog build leases: %v", err)
		}
		if len(leases) != 1 {
			t.Fatalf("the run left %d build leases (%v), want the one lease of the one build it submitted", len(leases), leases)
		}
		var lease budget.BuildLease
		for _, l := range leases {
			lease = l
		}
		if want := buildRate(t).Estimate(); lease.Reserved != want {
			t.Errorf("the lease reserves %d µ$, want the build's whole estimate (%d µ$): a build nothing watches records all of it", lease.Reserved, want)
		}
		if lease.Settled != lease.Reserved || lease.Released != 0 || lease.State != budget.BuildLeaseSettled {
			t.Errorf("the lease is %+v after the submission, want it settled at the whole reservation: this job never watches the build to an end (SubmitCatalog returns as soon as Cloud Build accepts it)", lease)
		}
		if want := tf.CatalogCheckAccountID + "@" + initProject + ".iam.gserviceaccount.com"; lease.By != want {
			t.Errorf("the lease was taken by %q, want the job's own account (%q): a lease is an IAM write, and that account is the one the installation grants the database role to", lease.By, want)
		}
		if lease.Repo != budget.CatalogBuildLeasesSlug || lease.MachineType != "E2_HIGHCPU_8" || lease.Region != "us-east5" {
			t.Errorf("the lease is %+v, want it under the project's key (%s, not the repository %s) at the assignment's machine and region", lease, budget.CatalogBuildLeasesSlug, slug)
		}
		wholeReservationCounted(t, db, budget.CatalogBuildLeasesSlug, "the catalog check job's build")
	})

	t.Run("an installation with no budget backend builds uncounted", func(t *testing.T) {
		f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
		f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch-1)
		out, stderr, err := executeJob(t, "image", "check", "--job", "--catalog")
		if err != nil {
			t.Fatalf("the job failed on an installation with no budget backend: %v\n%s\n%s", err, out, stderr)
		}
		for _, want := range []string{
			"has no Firebase budget backend",
			"nothing counts their cost",
			"fugaro update --firebase-project " + initProject,
		} {
			if !strings.Contains(stderr, want) {
				t.Errorf("the job does not say %q over an installation with no budget backend:\n%s", want, stderr)
			}
		}
		if got := buildPosts(f.fb); got != 1 {
			t.Errorf("builds submitted = %d, want 1: a backend this installation does not have is not a reason to stop refreshing its catalog, and the warning says what it means", got)
		}
		if l := lineFor(t, catalogLines(t, out), "tools"); l.Decision != imagecheck.Rebuild || *l.BuildID == "" {
			t.Errorf("tools line = %+v, want the rebuild the run submitted: a lease nobody can take is not a reason to keep an image stale", l)
		}
	})

	t.Run("a build the caps have no room for is not submitted", func(t *testing.T) {
		db := gcpfake.NewRTDB(t)
		adoptBudgetFake(db)
		buildBudgetCaps(db)
		stubBuildPricer(t)
		// Less room on the day than one build reserves, with the mode in
		// enforce: the whole point of a lease is that this build does not run.
		db.Set(budget.PathCapsGlobal, map[string]any{"perRunMicros": 1, "dailyMicros": 1})
		t.Setenv(infra.RTDBURLEnv, db.URL)

		f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
		f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch-1)
		lines, err := runCatalogCheck(t)
		if err == nil {
			t.Fatal("the catalog check reported no failure for a build no cap has room for")
		}
		if got := buildPosts(f.fb); got != 0 {
			t.Fatalf("builds submitted = %d, want 0: the lease is taken before the submission, so a build no cap has room for is refused rather than built", got)
		}
		l := lineFor(t, lines, "tools")
		if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" || !strings.Contains(l.Error, "leasing the rebuild") {
			t.Fatalf("tools line = %+v, want the failure the lease's refusal is", l)
		}
		// And the entry is left due rather than recorded as a build that
		// happened: the next run reads it as a rebuild again.
		if st := f.state(t, "tools", "acme/app"); st == nil || st.Decision != imagecheck.CheckFailed || st.BuildID != "" {
			t.Fatalf("tools check.json = %+v", st)
		}
		client, err := newBudgetClient(context.Background(), db.URL, true)
		if err != nil {
			t.Fatal(err)
		}
		var leases map[string]budget.BuildLease
		if _, err := client.Get(context.Background(), budget.PathCatalogBuildLeases(), &leases); err != nil {
			t.Fatal(err)
		}
		if len(leases) != 0 {
			t.Errorf("the refused build left %v: a lease no cap has room for is never written", leases)
		}
	})
}

// TestCatalogCheckJobSkipsWhileItsLastRebuildRuns: an entry whose last build of
// these very inputs has not finished is a skip, not a second build.
func TestCatalogCheckJobSkipsWhileItsLastRebuildRuns(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
	f.seed(t, "tools", "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch-1)

	if _, err := runCatalogCheck(t); err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}
	f.fb.Outcome = "WORKING"

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want still 1 (the last one is running)", got)
	}
	l := lineFor(t, lines, "tools")
	if l.Decision != imagecheck.Skip || !slices.Equal(l.Reasons, []string{imagecheck.ReasonBase, imagecheck.ReasonBuildRunning}) || l.Severity != "INFO" {
		t.Fatalf("tools line = %+v", l)
	}
	if st := f.state(t, "tools", "acme/app"); st == nil || st.Decision != imagecheck.Skip || st.BuildID != "b0001" || st.LastBuildStatus != "WORKING" {
		t.Fatalf("tools check.json = %+v", st)
	}
}

// TestCatalogCheckJobRefusesAnEntryAssignedToAnotherRepository: the guard the
// manual path answers to is the scheduled path's too. A spec that assigns an
// entry to a repository its Dockerfile is not in is refused — the build would
// run as the wrong repository's account — and the run builds nothing for it.
func TestCatalogCheckJobRefusesAnEntryAssignedToAnotherRepository(t *testing.T) {
	spec := catalogCheckSpecFor(t, catalogCheckCatalog("tools", "runtime"))
	spec.Repositories = spec.Repositories[:1]
	spec.Repositories[0].Entries = []string{"runtime"}
	f := newCatalogCheckJob(t, spec)
	// Everything the build the spec asks for would need is there, so only the
	// guard stands between this run and a build of acme/other's Dockerfile
	// submitted as acme/app's account.
	f.seed(t, "runtime", "acme/app", catalogCheckOtherDef, imagecheck.BaseEpoch-1)

	lines, err := runCatalogCheck(t)
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0: the entry's Dockerfile is another repository's, and its build would run as acme/app's account", got)
	}
	if err == nil {
		t.Fatal("the catalog check reported no failure for an entry assigned to another repository")
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" ||
		!strings.Contains(l.Error, "is built from acme/other's Dockerfile") || !strings.Contains(l.Error, catalogNotInstalledReason) {
		t.Fatalf("runtime line = %+v", l)
	}
	// The entries of the catalog this spec assigns to no repository are named
	// too: nothing refreshes them, and the installed job is behind.
	if l := lineFor(t, lines, "tools"); l.Decision != imagecheck.NotInstalled || l.Severity != "WARNING" || !slices.Equal(l.Reasons, []string{catalogNotInstalledReason}) {
		t.Fatalf("tools line = %+v", l)
	}
}

// TestCatalogCheckJobRefusesAnEntryAssignedTwice: a spec that lists one entry
// twice (in one repository's entries, or under two repositories) would submit
// two builds of the same inputs in one run, so the whole run is refused and
// nothing is built.
func TestCatalogCheckJobRefusesAnEntryAssignedTwice(t *testing.T) {
	spec := catalogCheckSpecFor(t, catalogCheckCatalog("tools"))
	spec.Repositories = spec.Repositories[:1]
	spec.Repositories[0].Entries = []string{"tools", "tools"}
	f := newCatalogCheckJob(t, spec)
	f.seed(t, "tools", spec.Repositories[0].Repo, catalogCheckOtherDef, imagecheck.BaseEpoch-1)

	_, err := runCatalogCheck(t)
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0: the entry is assigned twice", got)
	}
	if err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("err = %v, want the duplicate assignment named", err)
	}
}

// TestCatalogCheckReadsTheStagedContextHash: the context trigger's input is the
// digest the copy staged beside the Dockerfile, read from the runs bucket and
// never from the repository. An entry whose staged digest is not the one its
// record names is a rebuild with the catalog-context reason, one whose staged
// digest is the record's is a skip, and the fingerprint the entry's check.json
// keeps carries the staged value, and the rebuild it submits is the entry's own
// build, pinned to the staged commit and digest — all four of which the bucket
// read is the only source of. Nothing on this path opens a git provider, and
// the opener below fails the test if one is ever reached: the digest is read
// from the bucket precisely so this job keeps the credential-less shape the
// comment on its Lockfiles: false states (D1401, reconciliation §4.6).
func TestCatalogCheckReadsTheStagedContextHash(t *testing.T) {
	was := openCatalogProvider
	openCatalogProvider = func([]string, func(string)) (string, gitprov.Opener, error) {
		t.Error("the catalog check opened a git provider: the context trigger reads the digest the copy staged in the runs bucket (D1401)")
		return "", nil, errors.New("no provider")
	}
	t.Cleanup(func() { openCatalogProvider = was })

	cat := &config.Catalog{Entries: []config.Entry{
		{Name: "tools", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/app", Path: ".fugaro/tools.Dockerfile", Context: "."}},
		{Name: "extra", Tags: []string{"node"}, Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/app", Path: ".fugaro/extra.Dockerfile", Context: "ci"}},
	}}
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, cat))
	staged, same := strings.Repeat("7", 64), strings.Repeat("8", 64)
	stagedCommit := strings.Repeat("c1", 20)
	gens, sums := map[string]int64{}, map[string]string{}
	for _, tc := range []struct{ entry, recorded, staged string }{
		{"tools", strings.Repeat("9", 64), staged},
		{"extra", same, same},
	} {
		gen, sum := f.seed(t, tc.entry, "acme/app", catalogCheckAppDef, imagecheck.BaseEpoch)
		gens[tc.entry], sums[tc.entry] = gen, sum
		recKey, err := gcp.CatalogLegacyRecordKey(f.slugs["acme/app"], tc.entry)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(imagecheck.CatalogRecordState{
			Version: imagecheck.CatalogRecordVersion, Entry: tc.entry, SourceCommit: catalogCheckCommit,
			ContextCommit: catalogCheckCommit, ContextSHA256: tc.recorded,
			DefinitionGeneration: gen, DefinitionSHA256: sum,
			TemplateSalt: gcp.TemplateSalt(Version),
			BaseRef:      checkBase, BaseDigest: checkBaseDigest, Epoch: imagecheck.BaseEpoch,
			BuiltAt: time.Now().Add(-time.Hour).UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		f.put(t, recKey, data)
		hashKey, err := config.CatalogContextHashKey(tc.entry)
		if err != nil {
			t.Fatal(err)
		}
		f.put(t, hashKey, []byte(tc.staged))
		commitKey, err := config.CatalogContextCommitKey(tc.entry)
		if err != nil {
			t.Fatal(err)
		}
		f.put(t, commitKey, []byte(stagedCommit))
	}

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatal(err)
	}
	if l := lineFor(t, lines, "tools"); l.Decision != imagecheck.Rebuild || !slices.Equal(l.Reasons, []string{imagecheck.ReasonCatalogContext}) {
		t.Fatalf("tools line = %+v, want a rebuild on the moved context", l)
	}
	if l := lineFor(t, lines, "extra"); l.Decision != imagecheck.Skip || len(l.Reasons) != 0 {
		t.Fatalf("extra line = %+v, want a skip (its staged digest is its record's)", l)
	}
	st := f.state(t, "tools", "acme/app")
	if st == nil || st.BuildInputs == nil || st.BuildInputs.ContextSHA256 != staged {
		t.Fatalf("tools check.json = %+v, want the staged context digest %s on its inputs", st, staged)
	}

	// The rebuild the trigger fires is the entry's own build: the staged commit
	// and digest go with it, so the build runs the entry's context rather than
	// the template's one-file directory and records the digest it built — a
	// rebuild that states no context would record context_sha256: "" and fire
	// again the next night.
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}
	slug := f.slugs["acme/app"]
	want, err := gcp.CatalogBuildRequest("proj-1234", gcp.CatalogBuildSpec{
		Entry: "tools", Slug: slug,
		GitProvider: "bitbucket", RepoURL: "https://bitbucket.org/acme/app.git", BaseBranch: "main",
		GitUser: bitbucket.GitUsername,
		Base:    checkBase, Image: catalogBuildImage(t, "tools"),
		Definition:            gcp.CatalogDefinition{SourceCommit: stagedCommit, Generation: gens["tools"], SHA256: sums["tools"]},
		Context:               ".",
		ContextCommit:         stagedCommit,
		ContextSHA256:         staged,
		ServiceAccount:        gcp.BuildIdentityEmail("proj-1234"),
		MachineType:           "E2_HIGHCPU_8",
		Bucket:                "gs://" + catalogBuildBucket,
		CredentialsServiceURL: catalogCheckServiceURL,
		TemplateSalt:          gcp.TemplateSalt(Version),
		Epoch:                 imagecheck.BaseEpoch,
		Selftest:              catalogCheckSelftest(t, "acme/app", stagedCommit),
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
	if got := f.fb.Last(); !reflect.DeepEqual(got, wantMap) {
		t.Fatalf("request =\n%v\nwant\n%v", got, wantMap)
	}
}

// TestCatalogCheckRebuildsOnAChangedTemplate: an entry whose last build ran a
// template this job does not know — the release behind — is rebuilt, and the
// record the rebuild writes carries this job's own template, so the trigger
// fires once and not every night. The copied definition, the context and the
// base are the same bytes either way, so without the salt a release that
// changes how catalog images are built rebuilds every workflow image and no
// catalog entry at all (F33, D1402's second half).
func TestCatalogCheckRebuildsOnAChangedTemplate(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	gen, sum := f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch)
	recKey, err := gcp.CatalogLegacyRecordKey(f.slugs["acme/other"], "runtime")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(imagecheck.CatalogRecordState{
		Version: imagecheck.CatalogRecordVersion, Entry: "runtime", SourceCommit: catalogCheckCommit,
		DefinitionGeneration: gen, DefinitionSHA256: sum,
		// A build of the release behind: the same definition and base, a
		// template this job has never run.
		TemplateSalt: strings.Repeat("9", 64),
		BaseRef:      checkBase, BaseDigest: checkBaseDigest, Epoch: imagecheck.BaseEpoch,
		BuiltAt: time.Now().Add(-time.Hour).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, recKey, data)

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatal(err)
	}
	if l := lineFor(t, lines, "runtime"); l.Decision != imagecheck.Rebuild || !slices.Equal(l.Reasons, []string{imagecheck.ReasonCatalogTemplate}) {
		t.Fatalf("runtime line = %+v, want a rebuild on the changed template", l)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}
	// The rebuild states the template this job would run, which is what the
	// record it writes carries: the same salt twice would fire again tomorrow.
	st := catalogBuildStep(t, f.fb, "catalog-record")
	if st == nil {
		t.Fatal("the request has no catalog-record step")
	}
	var salt string
	env, _ := st["env"].([]any)
	for _, raw := range env {
		kv, _ := raw.(string)
		if v, ok := strings.CutPrefix(kv, "TEMPLATE_SALT="); ok {
			salt = v
		}
	}
	if want := gcp.TemplateSalt(Version); salt != want {
		t.Fatalf("the rebuild states the template salt %q, want this job's own %q", salt, want)
	}
}

// TestCatalogCheckRebuildsTheEntryTheReleaseBeforeBuilt: the nightly check
// rebuilds an entry whose record's own base names an earlier release than the
// job's base, with no hand step — the owner's ruling of 2026-12-05, which
// reverses the 2026-12-04 amendment's "the nightly job is unchanged" for this
// one trigger: a release moves the base image even when no file under images/
// changed, and the entry the release behind built holds a runner older than the
// launcher's stamp (the 2026-12-04 incident). The record's template salt is
// still read by recomputation (D3468), so the base release is a reason of its
// own; a salt the recomputation does not reproduce is a template that moved and
// records both.
func TestCatalogCheckRebuildsTheEntryTheReleaseBeforeBuilt(t *testing.T) {
	const before, after = "0.30.5", "0.30.6"
	recordBase := "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:v" + before + "@" + checkBaseDigest
	jobBase := "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:v" + after + "@" + checkBaseDigest
	movedTemplate := "0.30.4"
	for name, tc := range map[string]struct {
		salt     string
		decision string
		reasons  []string
	}{
		"the release before's own salt": {gcp.TemplateSaltV1(before), imagecheck.Rebuild, []string{imagecheck.ReasonBaseRelease}},
		"a salt from another template":  {gcp.TemplateSaltV1(movedTemplate), imagecheck.Rebuild, []string{imagecheck.ReasonCatalogTemplate, imagecheck.ReasonBaseRelease}},
	} {
		t.Run(name, func(t *testing.T) {
			spec := catalogCheckSpecFor(t, catalogCheckCatalog("runtime"))
			spec.BaseImages[config.BaseKind] = jobBase
			f := newCatalogCheckJob(t, spec)
			gen, sum := f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch)
			recKey, err := gcp.CatalogLegacyRecordKey(f.slugs["acme/other"], "runtime")
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(imagecheck.CatalogRecordState{
				Version: imagecheck.CatalogRecordVersion, Entry: "runtime", SourceCommit: catalogCheckCommit,
				DefinitionGeneration: gen, DefinitionSHA256: sum,
				TemplateSalt: tc.salt,
				BaseRef:      recordBase, BaseDigest: checkBaseDigest, Epoch: imagecheck.BaseEpoch,
				BuiltAt: time.Now().Add(-time.Hour).UTC(),
			})
			if err != nil {
				t.Fatal(err)
			}
			f.put(t, recKey, data)

			lines, err := runCatalogCheck(t)
			if err != nil {
				t.Fatal(err)
			}
			if l := lineFor(t, lines, "runtime"); l.Decision != tc.decision || !slices.Equal(l.Reasons, tc.reasons) {
				t.Fatalf("runtime line = %+v, want %s %v", l, tc.decision, tc.reasons)
			}
			wantBuilds := 0
			if tc.decision == imagecheck.Rebuild {
				wantBuilds = 1
			}
			if got := buildPosts(f.fb); got != wantBuilds {
				t.Fatalf("builds submitted = %d, want %d", got, wantBuilds)
			}
		})
	}
}

// TestCatalogCheckJobNeedsItsSpec: a job that cannot read what to check says
// so, and submits nothing.
func TestCatalogCheckJobNeedsItsSpec(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
	t.Setenv(catalogCheckSpecEnv, "")

	lines, err := runCatalogCheck(t)
	if err == nil || !strings.Contains(err.Error(), catalogCheckSpecEnv) {
		t.Fatalf("err = %v, want the missing spec", err)
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0", got)
	}
	if len(lines) != 1 || lines[0].Decision != imagecheck.CheckFailed || lines[0].Severity != "ERROR" {
		t.Fatalf("lines = %+v", lines)
	}
}

// TestCatalogCheckJobSmokesABakedDefinitionWhereTheImagePutIt: a rebuild is
// submitted from the copy this job reads, and that copy is the one a build
// composed (imagebake, the image setup skill's bake step, IS8b). The smoke is
// the manual build's own spec, so it has to read the checkout where the
// definition put it — /work/baked/<slug> — rather than at /work/repo, or the
// nightly rebuild of every baked entry fails against an image that is exactly
// what the build before it verified.
func TestCatalogCheckJobSmokesABakedDefinitionWhereTheImagePutIt(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	slug := f.slugs["acme/other"]
	baked, err := imagebake.Append([]byte(catalogCheckOtherDef), imagebake.Plan{Baked: []imagebake.Repo{{
		Repo: "acme/other", Slug: slug,
		URL: "https://bitbucket.org/acme/other.git", Branch: "main",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	// The base has moved, which is what the schedule rebuilds for.
	f.seed(t, "runtime", "acme/other", string(baked), imagecheck.BaseEpoch-1)

	if _, err := runCatalogCheck(t); err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}
	b64, _ := catalogBuildSubs(t, f.fb)["_SELFTEST_B64"].(string)
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("_SELFTEST_B64 = %q: %v", b64, err)
	}
	var spec image.SelftestSpec
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	want := "/work/baked/" + slug
	if spec.RepoDir != want {
		t.Errorf("the rebuild's smoke reads %s, want %s: the definition this job read bakes the checkout there", spec.RepoDir, want)
	}
	if spec.Commit != catalogCheckCommit || spec.Origin != "https://bitbucket.org/acme/other.git" {
		t.Errorf("the rebuild's smoke is %+v, want the committed checkout of acme/other", spec)
	}
}

// TestCatalogCheckJobRefusesADefinitionBakedForAnotherRepository: the generated
// stage clones the composing repository's own checkout and pins the build to
// that repository's URL, so a definition that bakes one repository cannot be
// rebuilt from another checkout (O3 (b)). The nightly check is where that
// arrives, because it rebuilds an entry as whichever repository the spec
// assigns it to, and such a rebuild would fail inside the stage — after the
// build was submitted and paid for. It is refused here, before a build is
// submitted, and the line says which repository the definition bakes.
func TestCatalogCheckJobRefusesADefinitionBakedForAnotherRepository(t *testing.T) {
	// The entry is assigned to acme/other and the definition bakes acme/app's
	// checkout: the rebuild's REPO_URL would be acme/other's, and the generated
	// stage would refuse it inside the build — after the build was submitted
	// and paid for. Here the check refuses it first, and the fix it names is the
	// one the assignment is made from.
	appSlug := mustSlug("bitbucket", "acme/app")
	baked, err := imagebake.Append([]byte(catalogCheckOtherDef), imagebake.Plan{Baked: []imagebake.Repo{{
		Repo: "acme/app", Slug: appSlug,
		URL: "https://bitbucket.org/acme/app.git", Branch: "main",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		cat  *config.Catalog
		want []string
	}{
		// The composing repository is one this installation builds in (the
		// catalog gives it an entry of its own), so the check names it and the
		// map command that makes the assignment agree with the definition.
		"the composing repository is in the spec": {
			cat:  catalogCheckCatalog("tools", "runtime"),
			want: []string{"acme/app", "fugaro image map set acme/app runtime"},
		},
		// It is not — a repository of the project with no entry of its own — so
		// the line names the directory the definition bakes, and the build that
		// composes a definition for the repository the rebuild would run as.
		"the composing repository is not in the spec": {
			cat:  catalogCheckCatalog("runtime"),
			want: []string{"/work/baked/" + appSlug, "fugaro image build runtime"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCatalogCheckJob(t, catalogCheckSpecFor(t, tc.cat))
			f.seed(t, "runtime", "acme/other", string(baked), imagecheck.BaseEpoch-1)

			lines, err := runCatalogCheck(t)
			if err == nil || !strings.Contains(err.Error(), "runtime") {
				t.Fatalf("err = %v, want the entry the check failed for", err)
			}
			if got := buildPosts(f.fb); got != 0 {
				t.Fatalf("builds submitted = %d, want 0: the rebuild cannot run as the repository whose checkout the definition bakes", got)
			}
			l := lineFor(t, lines, "runtime")
			if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" || !strings.Contains(l.Error, "acme/other") {
				t.Fatalf("runtime line = %+v, want the failure naming the repository the rebuild would run as", l)
			}
			for _, want := range tc.want {
				if !strings.Contains(l.Error, want) {
					t.Errorf("the line %q does not name %q", l.Error, want)
				}
			}
		})
	}
}

// TestCatalogCheckJobRebuildsADefinitionComposedFromANonCanonicalOrigin: a
// definition is composed from a checkout's origin — the operator's own remote —
// while the check's own REPO_URL is repourl.CloneURL's canonical form, and the
// two are the same repository whenever the origin differs only in git's own
// spellings of it: no ".git", a trailing slash, a capital letter. Such an entry
// is not held back by the check: it is submitted, and the URL the submission
// carries is the rebuild's own canonical one — the pair the stage's guard has
// to accept (imagebake's repoURLGuard, which is where the guard itself is run,
// because a guard is shell and this job never builds anything for real).
func TestCatalogCheckJobRebuildsADefinitionComposedFromANonCanonicalOrigin(t *testing.T) {
	for name, origin := range map[string]string{
		"no .git":          "https://bitbucket.org/acme/app",
		"a trailing slash": "https://bitbucket.org/acme/app/",
		"a capital letter": "https://Bitbucket.org/Acme/App",
	} {
		t.Run(name, func(t *testing.T) {
			f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("tools")))
			baked, err := imagebake.Append([]byte(catalogCheckAppDef), imagebake.Plan{Baked: []imagebake.Repo{{
				Repo: "acme/app", Slug: f.slugs["acme/app"], URL: origin, Branch: "main",
			}}})
			if err != nil {
				t.Fatal(err)
			}
			f.seed(t, "tools", "acme/app", string(baked), imagecheck.BaseEpoch-1)

			lines, err := runCatalogCheck(t)
			if err != nil {
				t.Fatalf("err = %v: a definition composed from %s bakes acme/app, which is the repository this entry rebuilds as", err, origin)
			}
			if got := buildPosts(f.fb); got != 1 {
				t.Fatalf("builds submitted = %d, want 1: the entry's definition bakes the repository the rebuild runs as", got)
			}
			if l := lineFor(t, lines, "tools"); l.Decision != imagecheck.Rebuild {
				t.Fatalf("tools line = %+v, want a rebuild", l)
			}
			// The build's own argument is the canonical spelling, which is the
			// one the composed definition does not carry: the guard is what
			// has to see through that, not this test's fixture.
			if subs := catalogBuildSubs(t, f.fb); subs["_REPO_URL"] != "https://bitbucket.org/acme/app.git" {
				t.Fatalf("_REPO_URL = %v, want the rebuild's own canonical URL", subs["_REPO_URL"])
			}
		})
	}
}

// TestCatalogCheckJobBuildsNothingForAnEntryThatMountsASecret: an entry whose
// copied definition asks a build for a secret of its own (secretMountDef) is
// one no build is submitted for, however moved its base is — and the record a
// build of it already left is left alone, so the next run decides it the same
// way rather than slipping a rebuild in a day later (B9, D2311).
//
// The check fails where it would otherwise rebuild, and not silently: this job
// is the only thing that rebuilds a published entry (D1900 disabled the
// repo-level image commands), so an entry it passed over in silence would be
// one nobody is told about. The line names the entry, the line the mount is on
// and the command that puts the definition right, which is the owner's own
// build from the checkout the entry's source names.
func TestCatalogCheckJobBuildsNothingForAnEntryThatMountsASecret(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	// A record whose base has moved: everything this job needs to submit a
	// rebuild, except a definition it may build.
	gen, sum := f.seed(t, "runtime", "acme/other", secretMountDef, imagecheck.BaseEpoch-1)

	lines, err := runCatalogCheck(t)
	if err == nil {
		t.Fatal("the catalog check reported no failure for an entry whose definition mounts a secret")
	}
	if got := buildPosts(f.fb); got != 0 {
		t.Fatalf("builds submitted = %d, want 0: a build of the entry would hand its own steps the secret D2311 keeps out of every entry build", got)
	}
	l := lineFor(t, lines, "runtime")
	if l.Decision != imagecheck.CheckFailed || l.Severity != "ERROR" ||
		!strings.Contains(l.Error, "line 3") || !strings.Contains(l.Error, "the clone step supplies the checkout") ||
		!strings.Contains(l.Error, "fugaro image build runtime") {
		t.Fatalf("runtime line = %+v", l)
	}
	if st := f.state(t, "runtime", "acme/other"); st == nil || st.Decision != imagecheck.CheckFailed {
		t.Fatalf("runtime check.json = %+v", st)
	}
	// The record, and the generation the copy is pinned by, are the ones the
	// build of the entry left: nothing this run could have rewritten them with.
	recKey, err := gcp.CatalogLegacyRecordKey(f.slugs["acme/other"], "runtime")
	if err != nil {
		t.Fatal(err)
	}
	data, ok := f.raw(t, recKey)
	if !ok {
		t.Fatalf("%s was deleted", recKey)
	}
	rec, err := imagecheck.ParseCatalogRecordState(data)
	if err != nil {
		t.Fatal(err)
	}
	if rec.DefinitionGeneration != gen || rec.DefinitionSHA256 != sum {
		t.Fatalf("the record now names generation %d (%s), want the build's own %d (%s)", rec.DefinitionGeneration, rec.DefinitionSHA256, gen, sum)
	}
}

// TestCatalogCheckJobRebuildsAnEntryWhoseSecretMountIsOnlyACache: the refusal
// is about a secret and nothing else. A definition whose RUN mounts a cache, a
// bind or a tmpfs — the shapes the images skill generates, the mise cache
// among them — carries no credential and is rebuilt as any other entry is.
func TestCatalogCheckJobRebuildsAnEntryWhoseSecretMountIsOnlyACache(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.seed(t, "runtime", "acme/other",
		"FROM example.invalid/app\nRUN --mount=type=cache,id=fugaro-mise,target=/home/fugaro/.cache/mise --mount=type=bind,source=/a,target=/b true\n",
		imagecheck.BaseEpoch-1)

	lines, err := runCatalogCheck(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := buildPosts(f.fb); got != 1 {
		t.Fatalf("builds submitted = %d, want 1", got)
	}
	if l := lineFor(t, lines, "runtime"); l.Decision != imagecheck.Rebuild {
		t.Fatalf("runtime line = %+v, want a rebuild", l)
	}
}

// TestCatalogCheckNotesNameTheSource: a submitted rebuild's notes in the job's
// log name the commit it was pinned to.
func TestCatalogCheckNotesNameTheSource(t *testing.T) {
	f := newCatalogCheckJob(t, catalogCheckSpecFor(t, catalogCheckCatalog("runtime")))
	f.seed(t, "runtime", "acme/other", catalogCheckOtherDef, imagecheck.BaseEpoch-1)
	_, stderr, err := executeJob(t, "image", "check", "--job", "--catalog")
	if err != nil {
		t.Fatal(err)
	}
	if want := "runtime: building acme/other at 0123456 (last build's commit)"; !strings.Contains(stderr, want) {
		t.Errorf("the job's notes lack %q:\n%s", want, stderr)
	}
}

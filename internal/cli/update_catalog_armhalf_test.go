package cli

//fugaro:labels update

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

var armTestImage = "us-east5-docker.pkg.dev/proj-1234/fugaro-shared/catalog-server"

var armTestX86 = "sha256:" + strings.Repeat("a", 64)

type armTestRegistry struct {
	latest string // latest's x86 digest, "" for the recorded one
	push   error
}

func (armTestRegistry) HasManifest(context.Context, string) (bool, error) { return true, nil }
func (armTestRegistry) Platforms(context.Context, string) (map[string]string, error) {
	return nil, nil // latest is the single x86 image
}
func (armTestRegistry) Digest(context.Context, string) (string, error) {
	return "sha256:" + strings.Repeat("b", 64), nil
}
func (r armTestRegistry) AMD64Digest(context.Context, string) (string, error) {
	return cmp.Or(r.latest, armTestX86), nil
}
func (r armTestRegistry) CanPush(context.Context, string) error { return r.push }

type armRig struct {
	s       *imagesStage
	out     *syncBuf
	calls   []string
	leases  string
	noBuild bool // docker buildx is missing
	onBuild func()
}

func newArmRig(t *testing.T, definition string) *armRig {
	t.Helper()
	withVersion(t, "0.9.0")
	r := &armRig{leases: t.TempDir()}
	records := t.TempDir()
	e, out := stageEngine(t, "", nil)
	e.lc = &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: "us-east5",
		LocalRuns: localcfg.LocalRuns{Mode: projectpolicy.LocalRunsAll},
		Repos:     map[string]localcfg.Repo{"acme/app": {Provider: "github", Workflows: []string{"default"}}},
		ImageCatalog: &config.Catalog{Entries: []config.Entry{
			{Name: "server", Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/app", Path: "Dockerfile"}},
		}}}
	r.s, r.out = &imagesStage{e: e}, out

	bucket, err := blobx.Open(t.Context(), "file://"+records)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bucket.Close() })
	sum := sha256.Sum256([]byte(definition))
	rec, _ := json.Marshal(imagecheck.CatalogRecordState{Version: 1, Entry: "server", Image: armTestImage, ImageDigest: armTestX86,
		SourceCommit: strings.Repeat("1", 40), DefinitionSHA256: hex.EncodeToString(sum[:]), BaseRef: "base:0.9.0"})
	recKey, _ := gcp.CatalogRecordKey("server")
	defKey, _ := config.CatalogDockerfileKey("server")
	for k, v := range map[string][]byte{recKey: rec, defKey: []byte(definition)} {
		if _, err := bucket.Create(t.Context(), k, v, "text/plain"); err != nil {
			t.Fatal(err)
		}
	}

	prevRecords, prevLease, prevReg := openRecordBucket, openCatalogLeaseBucket, catalogRegistry
	prevArch, prevRun, prevToken, prevAuth := armHostArch, armRunner, armGitCred, armAuth
	t.Cleanup(func() {
		openRecordBucket, openCatalogLeaseBucket, catalogRegistry = prevRecords, prevLease, prevReg
		armHostArch, armRunner, armGitCred, armAuth = prevArch, prevRun, prevToken, prevAuth
	})
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+records) }
	openCatalogLeaseBucket = func(ctx context.Context, _ *localcfg.Config) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+r.leases)
	}
	catalogRegistry = func() catalogRegistryReader { return armTestRegistry{} }
	armHostArch = "arm64"
	armGitCred = func(context.Context, *localcfg.Config, catalogCheckRepo) (string, error) { return "t", nil }
	armAuth = func(context.Context, string) ([]string, func(), error) { return nil, func() {}, nil }
	armRunner = func(_ context.Context, c image.Cmd) error {
		args := strings.Join(c.Args, " ")
		r.calls = append(r.calls, args)
		switch {
		case r.noBuild && args == "buildx version":
			return errors.New("unknown command")
		case strings.HasSuffix(args, "image selftest"):
			rep := image.Report{Passed: true}
			for _, n := range []string{"no-setuid", "no-setgid", "no-file-caps"} {
				rep.Checks = append(rep.Checks, image.Check{Name: n, OK: true})
			}
			return json.NewEncoder(c.Stdout).Encode(rep)
		case strings.HasPrefix(args, "push ") && r.onBuild != nil:
			r.onBuild()
		}
		return nil
	}
	return r
}

func (r *armRig) run(t *testing.T) string {
	t.Helper()
	return r.s.armOutcome(t.Context(), initflow.Outcome{Detail: "No changes"}).Detail
}

func (r *armRig) pushed() bool {
	return strings.Contains(strings.Join(r.calls, "\n"), "push "+armTestImage+":latest-arm64")
}

const armDefinition = "FROM scratch\nCOPY --from=fugaro-checkout / /work/repo\n"

func TestArmHalfBuiltForStaleEntry(t *testing.T) {
	r := newArmRig(t, armDefinition)
	if got := r.run(t); got != "server: ARM half built" || !r.pushed() {
		t.Fatalf("%q\n%s", got, strings.Join(r.calls, "\n"))
	}
}

func TestArmHalfHoldsLease(t *testing.T) {
	r := newArmRig(t, armDefinition)
	b, err := blobx.Open(t.Context(), "file://"+r.leases)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	key := leaseKey(t, "server")
	held := false
	r.onBuild = func() { _, held, _ = imagecheck.ReadLease(t.Context(), b, key) }
	r.run(t)
	if _, after, _ := imagecheck.ReadLease(t.Context(), b, key); !held || after {
		t.Fatalf("lease held during the build %v, after it %v", held, after)
	}
	if _, err := imagecheck.TakeLease(t.Context(), b, imagecheck.NewLease("server", "other", time.Now())); err != nil {
		t.Fatal(err)
	}
	r.calls = nil
	if got := r.run(t); !strings.Contains(got, "holds its build lease") || r.pushed() {
		t.Fatalf("%q", got)
	}
}

func TestArmHalfSkippedOffArm(t *testing.T) {
	r := newArmRig(t, armDefinition)
	armHostArch = "amd64"
	if got := r.run(t); !strings.Contains(got, "ARM Mac") || len(r.calls) != 0 {
		t.Fatalf("%q %q", got, r.calls)
	}
}

func TestArmHalfSkippedForNonOperator(t *testing.T) {
	r := newArmRig(t, armDefinition)
	openCatalogLeaseBucket = func(context.Context, *localcfg.Config) (*blobx.Bucket, error) { return nil, nil }
	if got := r.run(t); !strings.Contains(got, "operators only") || r.pushed() {
		t.Fatalf("%q", got)
	}
}

func TestArmHalfNoBuildxSkips(t *testing.T) {
	r := newArmRig(t, armDefinition)
	r.noBuild = true
	if got := r.run(t); !strings.Contains(got, "buildx") || r.pushed() {
		t.Fatalf("%q", got)
	}
}

func TestArmHalfSkipsBuildSecrets(t *testing.T) {
	r := newArmRig(t, "FROM scratch\nRUN --mount=type=secret,id=npm true\n")
	if got := r.run(t); !strings.Contains(got, "server: no ARM half") || !strings.Contains(got, "secret") || r.pushed() || len(r.calls) != 0 {
		t.Fatalf("%q", got)
	}
}

func TestArmHalfNothingDueWithLocalRunsOff(t *testing.T) {
	r := newArmRig(t, armDefinition)
	r.s.e.lc.LocalRuns.Mode = projectpolicy.LocalRunsOff
	if got := r.run(t); got != "No changes" || len(r.calls) != 0 {
		t.Fatalf("%q %q", got, r.calls)
	}
}

func TestArmHalfNotDueWhenLatestIsAnotherBuild(t *testing.T) {
	r := newArmRig(t, armDefinition)
	catalogRegistry = func() catalogRegistryReader { return armTestRegistry{latest: "sha256:" + strings.Repeat("c", 64)} }
	if got := r.run(t); got != "No changes" || len(r.calls) != 0 {
		t.Fatalf("%q %q", got, r.calls)
	}
}

func TestArmHalfNoPushPermissionBuildsNothing(t *testing.T) {
	r := newArmRig(t, armDefinition)
	catalogRegistry = func() catalogRegistryReader { return armTestRegistry{push: errors.New("you may not push")} }
	if got := r.run(t); !strings.Contains(got, "may not push") || strings.Contains(strings.Join(r.calls, "\n"), "buildx build") {
		t.Fatalf("%q %q", got, r.calls)
	}
}

func TestArmHalfRulesRefuseTheBuildIdentity(t *testing.T) {
	lc := &localcfg.Config{GCPProject: "proj-1234", Region: "us-east5"}
	p := buildPlan{Account: "user:a@example.com", Registry: armTestImage}
	if _, refused := armRules(lc, p, ""); len(refused) != 0 {
		t.Fatal(refused)
	}
	p.Account = "serviceAccount:" + gcp.BuildIdentityEmail("proj-1234")
	if _, refused := armRules(lc, p, "stopped"); len(refused) != 2 {
		t.Fatal(refused)
	}
}

// newArmManagedRig is newArmRig over a project the marks call managed: the
// real admin gate, kill switch and audit, with only docker and git faked.
func newArmManagedRig(t *testing.T) (*armRig, *buildWorld) {
	t.Helper()
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	noAgentSession(t)
	fakeTerminal(t)
	lc := fixtureConfig(t)
	host, err := infra.RegistryHost(lc)
	if err != nil {
		t.Fatal(err)
	}
	prevImage, prevSkip := armTestImage, skipGSOnFakeEndpoints
	armTestImage, skipGSOnFakeEndpoints = host+"/"+gcp.SharedRegistryRepoID()+"/catalog-server", false
	t.Cleanup(func() { armTestImage, skipGSOnFakeEndpoints = prevImage, prevSkip })
	r := newArmRig(t, armDefinition)
	lc.LocalRuns.Mode = projectpolicy.LocalRunsAll
	lc.Repos = r.s.e.lc.Repos
	lc.ImageCatalog = r.s.e.lc.ImageCatalog
	r.s.e.lc = lc
	armCaller(t, "user:owner@example.com")
	return r, w
}

func TestArmHalfAdmittedWritesOneRecord(t *testing.T) {
	r, w := newArmManagedRig(t)
	if got := r.run(t); got != "server: ARM half built" || !r.pushed() {
		t.Fatalf("%q\n%s", got, r.out.String())
	}
	oneRecord(t, w, managedmode.AuditAdmitted)
}

func TestArmHalfNonAdminBuildsNothing(t *testing.T) {
	r, w := newArmManagedRig(t)
	w.db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, "user:someone-else@example.com", accesslib.RoleAdmin, "project")))
	armCaller(t, "user:nobody@example.com")
	if got := r.run(t); !strings.Contains(got, "project admins only") || len(r.calls) != 2 {
		t.Fatalf("%q %q", got, r.calls)
	}
}

func TestArmHalfKillSwitchBuildsNothing(t *testing.T) {
	r, w := newArmManagedRig(t)
	w.db.Set(budget.PathKillRepo(mustSlug("github", "acme/app")), map[string]any{"on": true, "reason": "stop"})
	if got := r.run(t); !strings.Contains(got, "gate refused") || strings.Contains(strings.Join(r.calls, "\n"), "buildx build") {
		t.Fatalf("%q %q", got, r.calls)
	}
	if rec := oneRecord(t, w, managedmode.AuditRefused); !strings.Contains(strings.Join(rec.Rules, "; "), "kill switch is on") {
		t.Fatal(rec.Rules)
	}
}

func TestArmHalfRefusedAdmissionBuildsNothing(t *testing.T) {
	r, w := newArmManagedRig(t)
	armCaller(t, "serviceAccount:"+gcp.BuildIdentityEmail(initProject))
	if got := r.run(t); !strings.Contains(got, "gate refused") || strings.Contains(strings.Join(r.calls, "\n"), "buildx build") {
		t.Fatalf("%q %q", got, r.calls)
	}
	oneRecord(t, w, managedmode.AuditRefused)
}

func armCaller(t *testing.T, member string) {
	t.Helper()
	prev := userCallerLookup
	userCallerLookup = func(context.Context) (string, error) { return member, nil }
	t.Cleanup(func() { userCallerLookup = prev })
}

func TestArmHalfBitbucketGitConfig(t *testing.T) {
	got, err := bitbucketPersonGitConfig("https://svc.example", "aa.bb.cc")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`[url "https://svc.example/v1/bitbucket/proxy/"]`, "insteadOf = https://bitbucket.org/",
		"Authorization: Bearer aa.bb.cc", "X-Fugaro-Person-Identity: aa.bb.cc", "X-Fugaro-Person-Proxy: 1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if _, err := bitbucketPersonGitConfig("https://svc.example", "a\nb"); err == nil {
		t.Error("a token with a newline was written")
	}
}

package gcp

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/task"
)

var (
	// Cloud Run job: at most 49, lowercase letters, digits and hyphens,
	// starting with a letter and not ending with a hyphen.
	jobNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}[a-z0-9]$`)
	// Service account ID: 6 to 30, same alphabet.
	saIDRE = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	// Secret Manager ID: at most 255 of [A-Za-z0-9_-].
	secretIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)
	// An image repository path component.
	imageRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

func TestNames(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{JobName("acme-app", "web"), "fugaro-acme-app-web-2dc53d2bf3a6"},
		{ServiceAccountID("acme-app", "web"), "fugaro-acme-app-web-2dc53d2b"},
		{SecretID("acme-app", "bitbucket-token"), "fugaro-acme-app-bitbucket-token-0efe1f9a3085f9af"},
		{ImageName("us-east5-docker.pkg.dev/p/fugaro", "acme-my.app", "web"), "us-east5-docker.pkg.dev/p/fugaro/acme-my-app-web-1f52a58402ad0f07"},
		// Storage slugs may hold '.' and '_'; Cloud Run names may not.
		{JobName("acme-my.app_x", "web"), "fugaro-acme-my-app-x-web-63dbfb983390"},
		{ServiceAccountID("acmecorp-fugarosandbox", "web"), "fugaro-acmecorp-fugar-b8404e39"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// namers are every derived name, as functions of the (slug, second) pair.
var namers = map[string]func(slug, second string) string{
	"JobName":          JobName,
	"ServiceAccountID": ServiceAccountID,
	"SecretID":         SecretID,
	"ImageName":        func(s, w string) string { return ImageName("reg.example/p/fugaro", s, w) },
}

// Pairs whose readable forms coincide: the '-' join, sanitizing, case, and
// truncation all merge them.
var trickyPairs = [][2][2]string{
	{{"acme-app", "web-x"}, {"acme-app-web", "x"}},
	{{"acme-app", "web"}, {"acme", "app-web"}},
	{{"acme.app", "web"}, {"acme-app", "web"}},
	{{"acme_app", "web"}, {"acme-app", "web"}},
	{{"acme--app", "web"}, {"acme-app", "web"}},
	{{"acme-app-", "web"}, {"acme-app", "web"}},
	{{"Acme-App", "web"}, {"acme-app", "web"}},
	{{strings.Repeat("a", 80), "web"}, {strings.Repeat("a", 80), "api"}},
	{{strings.Repeat("a", 60) + "x", "web"}, {strings.Repeat("a", 60) + "y", "web"}},
	{{"acmecorp-fugarosandbox", "web"}, {"acmecorp-fugarosandbox", "api"}},
	// readableSlug strips a 16-hex tail, even a genuine one; the hash still differs.
	{{"acme-0123456789abcdef", "web"}, {"acme", "web"}},
}

func TestNamesAreInjective(t *testing.T) {
	for name, f := range namers {
		for _, p := range trickyPairs {
			a, b := f(p[0][0], p[0][1]), f(p[1][0], p[1][1])
			if a == b {
				t.Errorf("%s(%q,%q) == %s(%q,%q) == %q", name, p[0][0], p[0][1], name, p[1][0], p[1][1], a)
			}
		}
		// A dense grid of short slugs and workflows made of the characters
		// that merge in the readable form.
		seen := map[string][2]string{}
		parts := []string{"a", "b", "a-b", "a-", "-b", "a.b", "a_b", "ab", "A", "a--b"}
		for _, s := range parts {
			for _, w := range parts {
				n := f("x"+s, w)
				if prev, dup := seen[n]; dup {
					t.Errorf("%s: %q from both %q and %q", name, n, prev, [2]string{"x" + s, w})
				}
				seen[n] = [2]string{"x" + s, w}
			}
		}
		// Stable across calls.
		if f("acme-app", "web") != f("acme-app", "web") {
			t.Errorf("%s is not stable", name)
		}
	}
}

func FuzzNamesAreInjective(f *testing.F) {
	f.Add("acme-app", "web-x", "acme-app-web", "x")
	f.Add("acme.app", "web", "acme-app", "web")
	f.Fuzz(func(t *testing.T, s1, w1, s2, w2 string) {
		// NUL is the hash's separator; slugs and workflow names never hold it.
		if (s1 == s2 && w1 == w2) || strings.ContainsRune(s1+w1+s2+w2, 0) {
			return
		}
		for name, fn := range namers {
			if a, b := fn(s1, w1), fn(s2, w2); a == b {
				t.Errorf("%s(%q,%q) == %s(%q,%q) == %q", name, s1, w1, name, s2, w2, a)
			}
		}
	})
}

func TestNamesFitEachResourcesLimits(t *testing.T) {
	long := "someorganization-" + strings.Repeat("verylongrepositoryname", 12)
	inputs := [][2]string{
		{"acme-app", "web"}, {"a", "b"}, {long, "web"}, {long, long},
		{"acme-my.app_x", "web"}, {"UPPER_case.repo", "Web.Flow"}, {"acmecorp-fugarosandbox", "web"},
		{"a-" + strings.Repeat("-", 60), "b"}, // truncation lands on hyphens
	}
	for _, in := range inputs {
		s, w := in[0], in[1]
		if j := JobName(s, w); len(j) > 49 || !jobNameRE.MatchString(j) {
			t.Errorf("JobName(%q,%q) = %q (%d)", s, w, j, len(j))
		}
		if sa := ServiceAccountID(s, w); len(sa) < 6 || len(sa) > 30 || !saIDRE.MatchString(sa) {
			t.Errorf("ServiceAccountID(%q,%q) = %q (%d)", s, w, sa, len(sa))
		}
		if id := SecretID(s, w); !secretIDRE.MatchString(id) {
			t.Errorf("SecretID(%q,%q) = %q (%d)", s, w, id, len(id))
		}
		img := ImageName("reg.example/p/fugaro/", s, w)
		last, ok := strings.CutPrefix(img, "reg.example/p/fugaro/")
		if !ok || len(last) > maxImage || !imageRE.MatchString(last) {
			t.Errorf("ImageName(%q,%q) = %q", s, w, img)
		}
	}
	// Truncated names keep a readable prefix.
	if sa := ServiceAccountID("acmecorp-fugarosandbox", "web"); !strings.HasPrefix(sa, "fugaro-acmecorp-") {
		t.Errorf("ServiceAccountID lost its prefix: %q", sa)
	}
	if j := JobName(long, "web"); !strings.HasPrefix(j, "fugaro-someorganization-") {
		t.Errorf("JobName lost its prefix: %q", j)
	}
}

// Real slugs end in their own hash; names leave it out of the readable
// part, stay within limits, and still separate the repositories.
func TestNamesOfRealSlugs(t *testing.T) {
	// Pinned: these name live resources.
	bb := realSlug(t, "bitbucket", "acme/app")
	for _, c := range []struct{ got, want string }{
		{JobName(bb, "web"), "fugaro-acme-app-web-d23e1b1855b7"},
		{ServiceAccountID(bb, "web"), "fugaro-acme-app-web-d23e1b18"},
		{SecretID(bb, "bitbucket-token"), "fugaro-acme-app-bitbucket-token-56bdbf4c11445b53"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}

	a, b := realSlug(t, "github", "acme/app-web"), realSlug(t, "github", "acme-app/web")
	if j := JobName(a, "x"); !strings.HasPrefix(j, "fugaro-acme-app-web-x-") || len(j) > 49 || !jobNameRE.MatchString(j) {
		t.Errorf("JobName(%q) = %q", a, j)
	}
	for name, f := range namers {
		if f(a, "x") == f(b, "x") {
			t.Errorf("%s: acme/app-web and acme-app/web share %q", name, f(a, "x"))
		}
	}
	long := realSlug(t, "github", strings.Repeat("organization", 6)+"/"+strings.Repeat("repository", 6))
	if j := JobName(long, "web"); len(j) > 49 || !jobNameRE.MatchString(j) {
		t.Errorf("JobName(long slug) = %q (%d)", j, len(j))
	}
	if sa := ServiceAccountID(long, "web"); len(sa) > 30 || !saIDRE.MatchString(sa) {
		t.Errorf("ServiceAccountID(long slug) = %q", sa)
	}
}

func realSlug(t *testing.T, provider, repo string) string {
	t.Helper()
	s, err := task.Slug(provider, repo)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRepoLabel(t *testing.T) {
	if got, err := RepoLabel("acme-my.app"); err != nil || got != "acme-my_app" {
		t.Fatalf("RepoLabel = %q, %v", got, err)
	}
	// Never truncated: a long slug ends in its hash, which must survive.
	if got, err := RepoLabel(strings.Repeat("a", 64)); err == nil {
		t.Fatalf("64-character slug gave label %q", got)
	}
	if got, err := RepoLabel(strings.Repeat("a", 63)); err != nil || len(got) != 63 {
		t.Fatalf("63-character slug: %q, %v", got, err)
	}
}

// randomSlugs are n distinct real slugs of random repositories.
func randomSlugs(t *testing.T, n int) []string {
	t.Helper()
	r := rand.New(rand.NewPCG(1, 2))
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789-._"
	word := func() string {
		b := make([]byte, 1+r.IntN(30))
		b[0] = 'a' + byte(r.IntN(26))
		for i := 1; i < len(b); i++ {
			b[i] = alphabet[r.IntN(len(alphabet))]
		}
		return string(b)
	}
	seen := map[string]bool{}
	var out []string
	for len(out) < n {
		provider := []string{"github", "bitbucket"}[r.IntN(2)]
		s, err := task.Slug(provider, word()+"/"+word())
		if err != nil || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

var registryIDRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func TestRegistryRepoID(t *testing.T) {
	seen := map[string]string{}
	long := "someorganization-" + strings.Repeat("verylongrepositoryname", 12)
	for _, s := range append(randomSlugs(t, 2000), long, "a", "acme-my.app_x") {
		id := RegistryRepoID(s)
		if !registryIDRE.MatchString(id) || id == "fugaro" || id == "fugaro-base" || !strings.HasPrefix(id, "fugaro-") {
			t.Errorf("RegistryRepoID(%q) = %q (%d)", s, id, len(id))
		}
		if other, dup := seen[id]; dup {
			t.Errorf("RegistryRepoID(%q) = %q, as for %q", s, id, other)
		}
		seen[id] = s
	}
}

// A shared image registry is one repository per installation, and it must
// never be some repository's own: a name that collided with RegistryRepoID(slug)
// would put that repository's images in the installation's shared repository
// (design docs/forge-authorship-images/shared-images.md §2.6).
func TestSharedRegistryRepoIDNeverEqualsARepositorysOwn(t *testing.T) {
	id := SharedRegistryRepoID()
	if !registryIDRE.MatchString(id) || !strings.HasPrefix(id, "fugaro-") || id == "fugaro" || id == "fugaro-base" || id == "fugaro-ghcr" {
		t.Errorf("SharedRegistryRepoID() = %q (%d)", id, len(id))
	}
	if again := SharedRegistryRepoID(); again != id {
		t.Errorf("SharedRegistryRepoID() is not stable: %q then %q", id, again)
	}
	// "shared-images" is the one readable part that lets a slug's own registry
	// look like this name, so it is in the corpus on purpose: the two are
	// separated by the hash, over "shared\x00images" against "registry\x00"+slug.
	slugs := append(randomSlugs(t, 2000), "shared-images", "shared-images-0123456789abcdef", "shared", "images", "a")
	for _, s := range slugs {
		if own := RegistryRepoID(s); own == id {
			t.Errorf("RegistryRepoID(%q) = %q = SharedRegistryRepoID(): a repository's own registry must never be the installation's shared one", s, own)
		}
	}
}

// Check jobs must stay out of the fugaro- job listings (ls, max_parallel).
func TestCheckJobNameNotFugaroPrefix(t *testing.T) {
	long := "someorganization-" + strings.Repeat("verylongrepositoryname", 12)
	for _, s := range append(randomSlugs(t, 200), long, "a", "-", "acme-my.app_x") {
		for name, n := range map[string]string{"CheckJobName": CheckJobName(s), "SchedulerJobName": SchedulerJobName(s)} {
			if strings.HasPrefix(n, "fugaro-") || !strings.HasPrefix(n, "fugarochk-") || len(n) > 49 || !jobNameRE.MatchString(n) {
				t.Errorf("%s(%q) = %q", name, s, n)
			}
		}
		if CheckJobName(s) == SchedulerJobName(s) {
			t.Errorf("CheckJobName and SchedulerJobName of %q share a hash domain", s)
		}
	}
}

func TestSchedulerRegion(t *testing.T) {
	for in, want := range map[string]string{"us-east5": "us-east4", "us-east4": "us-east4", "europe-west1": "europe-west1", "us-central1": "us-central1"} {
		if got, err := SchedulerRegion(in); err != nil || got != want {
			t.Errorf("SchedulerRegion(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if got, err := SchedulerRegion("mars-north1"); err == nil || !strings.Contains(err.Error(), "--scheduler-region") {
		t.Errorf("SchedulerRegion(unknown) = %q, %v", got, err)
	}
	for _, r := range SchedulerRegions {
		if got, err := SchedulerRegion(r); err != nil || got != r {
			t.Errorf("listed region %q gives %q, %v", r, got, err)
		}
	}
}

func TestDisplayNamesAndConditions(t *testing.T) {
	slug := realSlug(t, "bitbucket", "acme/sandbox")
	for _, c := range []struct{ got, want string }{
		{JobSADisplayName(slug, "web"), "Fugaro job " + slug + " web"},
		{LegacyJobSADisplayName(slug, "web"), "Fugaro M4 job " + slug + " web"},
		{BuildSADisplayName(slug), "Fugaro build " + slug},
		{BucketConditionTitle("fugaro-x-12345678"), "fugaro-fugaro-x-12345678"},
		{BucketCondition("b", []string{"runs", "cache"}, "s"),
			`resource.name.startsWith("projects/_/buckets/b/objects/runs/s/") || resource.name.startsWith("projects/_/buckets/b/objects/cache/s/")`},
		{LauncherBucketConditionTitle, "fugaro-launchers-runs-tokens-issues"},
		{LauncherBucketCondition("fugaro-runs-proj-1234"),
			`resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/runs/") || resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/") || resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/issues/")`},
		// The launchers' grant as every release before this one wrote it: what a
		// reader must recognise as that grant's old form rather than as a
		// stranger's condition (internal/infra's RunsBucketFindings and
		// LauncherGrantUpgrade), and the bytes no release writes any more.
		{LegacyLauncherBucketConditionTitle, "fugaro-launchers-runs-tokens"},
		{LegacyLauncherBucketCondition("fugaro-runs-proj-1234"),
			`resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/runs/") || resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/")`},
		// And its oldest installed form, the pre-0.9.0 runs/-only one, which an
		// installation that never re-initialised still carries.
		{RunsOnlyLauncherBucketConditionTitle, "fugaro-launchers-runs"},
		{RunsOnlyLauncherBucketCondition("fugaro-runs-proj-1234"),
			`resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/runs/")`},
		{TokenBucketConditionTitle("fugaro-x-12345678"), "fugaro-tokens-fugaro-x-12345678"},
		{TokenBucketCondition("b", "s"), `resource.name.startsWith("projects/_/buckets/b/objects/tokens/s/")`},
		// The project job's pair (plan task 3.2 step 2): the widened objectUser
		// grant on runs/, cache/ and locks/, and the read-only one on the whole
		// of tokens/. Both are slugless, and neither is the per-repository
		// builder called with an empty slug, which refuses
		// (TestProjectBucketConditionHasNoSlug).
		{ProjectBucketCondition("b", []string{"runs", "cache"}),
			`resource.name.startsWith("projects/_/buckets/b/objects/runs/") || resource.name.startsWith("projects/_/buckets/b/objects/cache/")`},
		{ProjectTokenBucketCondition("fugaro-runs-proj-1234"),
			`resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/tokens/")`},
		{ProjectTokenBucketConditionTitle("fugaro-x-12345678"), "fugaro-project-tokens-fugaro-x-12345678"},
		// The catalog's grants (D1148, D3812): the copied definitions'
		// project-wide read under the job account's own title, the records'
		// project-wide write (one prefix and the record's own file name, no
		// slug, so the definitions are not covered), and the per-repository
		// records form the plan retires.
		{CatalogReadCondition("b"), `resource.name.startsWith("projects/_/buckets/b/objects/builds/catalog/")`},
		{CatalogReadConditionTitle("fugaro-catalog-check"), "fugaro-catalog-read-fugaro-catalog-check"},
		{CatalogRecordsCondition("b"), `resource.name.startsWith("projects/_/buckets/b/objects/builds/catalog/") && resource.name.endsWith("/image.json")`},
		{CatalogRepositoryRecordsCondition("b", "acme-app-0123456789abcdef"),
			`resource.name.startsWith("projects/_/buckets/b/objects/builds/acme-app-0123456789abcdef/catalog/")`},
		{CatalogRepositoryRecordsConditionTitle("acme-app-0123456789abcdef"), "fugaro-catalog-records-acme-app-0123456789abcdef"},
		// The downloads mirror's condition (R3, D4072): one prefix, the same
		// builder as the definitions' read and the records' write.
		{MirrorCondition("b"), `resource.name.startsWith("projects/_/buckets/b/objects/mirror/")`},
		{MirrorConditionTitle("fugaro-build-identity"), "fugaro-mirror-fugaro-build-identity"},
		// The title prefixes the plan reader matches on (internal/infra/tf) are
		// these, and a project job's title must not read as a per-repository
		// job's: the prefix of one is not a prefix of the other's titles.
		{BucketConditionTitlePrefix, "fugaro-"},
		{TokenBucketConditionTitlePrefix, "fugaro-tokens-"},
		{ProjectTokenBucketConditionTitlePrefix, "fugaro-project-tokens-"},
		{CatalogReadConditionTitlePrefix, "fugaro-catalog-read-"},
		{CatalogRepositoryRecordsConditionTitlePrefix, "fugaro-catalog-records-"},
		{MirrorConditionTitlePrefix, "fugaro-mirror-"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	// The plan reader takes a tokens/ expression for a repository's job grant
	// only under the title built from the member
	// (internal/infra/tf's jobAccountGrant), so the per-repository title and
	// the project job's must not be readable as each other: a title built with
	// one prefix never is a title built with the other.
	for _, id := range []string{"fugaro-x-12345678", "fugaro-p-standard-git-0ca96e64"} {
		if got, other := TokenBucketConditionTitle(id), ProjectTokenBucketConditionTitle(id); got == other ||
			strings.HasPrefix(got, ProjectTokenBucketConditionTitlePrefix) || strings.HasPrefix(other, TokenBucketConditionTitlePrefix) {
			t.Errorf("the per-repository and project tokens/ titles are not told apart: %q vs %q", got, other)
		}
	}
}

// TestCatalogRecordsConditionIsOnePrefix: the project's records grant names
// exactly one prefix, builds/catalog/, with no slug and nothing wider — not
// the whole builds/ area, which holds every repository's own build records,
// and not the bucket (D3812). It is one prefix clause rather than an OR of
// per-slug clauses, so adding or removing a repository from the catalog
// changes no grant.
//
// It is also narrowed to the record objects: builds/catalog/<entry>/ holds
// the copied definitions beside the record, and an objectUser over the whole
// prefix would let the identity write a definition that every repository's
// builds then run, which CatalogReadCondition grants objectViewer on for
// exactly that reason. So the condition carries the record's own file name as
// its second clause, and nothing it matches is a definition.
func TestCatalogRecordsConditionIsOnePrefix(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	cond := CatalogRecordsCondition(bucket)
	want := projectBucketPrefixClause(bucket, CatalogBucketPrefix) +
		` && resource.name.endsWith("/image.json")`
	if cond != want {
		t.Fatalf("CatalogRecordsCondition = %q, want %q", cond, want)
	}
	if n := strings.Count(cond, "resource.name.startsWith("); n != 1 {
		t.Fatalf("CatalogRecordsCondition has %d startsWith clauses, want exactly one: %q", n, cond)
	}
	if !strings.Contains(cond, "/objects/"+CatalogBucketPrefix+"/") {
		t.Fatalf("CatalogRecordsCondition does not name the catalog's own prefix %s/: %q", CatalogBucketPrefix, cond)
	}
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cond, slug) {
		t.Fatalf("CatalogRecordsCondition names the repository %s: %q", slug, cond)
	}
	// The definitions that share the prefix are not covered: the record's own
	// file name is the last clause, and none of the definition objects ends
	// with it.
	if !strings.HasSuffix(cond, `resource.name.endsWith("/image.json")`) {
		t.Fatalf("CatalogRecordsCondition does not end with the record's own file name, so it reaches the copied definitions: %q", cond)
	}
	for _, def := range []string{"Dockerfile", "source-commit", "context-sha256"} {
		if strings.Contains(cond, def) {
			t.Fatalf("CatalogRecordsCondition names the definition object %q: %q", def, cond)
		}
	}
}

// TestMirrorCondition: the downloads mirror's grant names exactly one prefix,
// mirror/, with no slug and nothing wider — not the catalog's own area, which
// holds the definitions and the records, and not the bucket (R3, D4072). One
// clause rather than an OR, so nothing about the condition follows the entries
// that name the copies: a copy is keyed by the digest of its own bytes.
//
// It is also the property R3 rests on: the bytes carry no objectUser and no
// delete, and the two roles bound under it are objectViewer and objectCreator
// — the create-without-delete pair the mirror is trusted to be, where a
// write that could overwrite a copy another build is reading would need the
// delete permission this condition's grants do not have.
func TestMirrorCondition(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	cond := MirrorCondition(bucket)
	want := projectBucketPrefixClause(bucket, MirrorBucketPrefix)
	if cond != want {
		t.Fatalf("MirrorCondition = %q, want %q", cond, want)
	}
	if n := strings.Count(cond, "resource.name.startsWith("); n != 1 {
		t.Fatalf("MirrorCondition has %d startsWith clauses, want exactly one: %q", n, cond)
	}
	if !strings.Contains(cond, "/objects/"+MirrorBucketPrefix+"/") {
		t.Fatalf("MirrorCondition does not name the mirror prefix %s/: %q", MirrorBucketPrefix, cond)
	}
	// The catalog's own area is a different condition, and neither is a prefix
	// of the other: a grant under the wrong one is a different reach.
	if cond == CatalogReadCondition(bucket) || cond == CatalogRecordsCondition(bucket) {
		t.Fatalf("MirrorCondition is the catalog's own condition: %q", cond)
	}
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cond, slug) {
		t.Fatalf("MirrorCondition names the repository %s: %q", slug, cond)
	}
	for _, wider := range []string{"objects/builds/", `objects/")`, "builds/catalog"} {
		if strings.Contains(cond, wider) {
			t.Fatalf("MirrorCondition reaches %q, which is not the mirror: %q", wider, cond)
		}
	}
	// The title is the one internal/infra/tf recognises, and a title built
	// with it is not a title built with the catalog read's prefix: the plan
	// reader tells the two grants apart by the prefix alone.
	id := "fugaro-build-identity"
	if got, other := MirrorConditionTitle(id), CatalogReadConditionTitle(id); got == other ||
		strings.HasPrefix(got, CatalogReadConditionTitlePrefix) || strings.HasPrefix(other, MirrorConditionTitlePrefix) {
		t.Errorf("the mirror and catalog-read titles are not told apart: %q vs %q", got, other)
	}
}

// LauncherBucketCondition embeds bucket in a CEL string literal unescaped: a
// name outside [a-z0-9._-] (a quote, in particular) could otherwise break out
// of it and widen the condition the installation module, the install guard
// and doctor all compare against byte for byte (docs/bucket-iam/spec.md
// H5-H6). A caller passing such a name is a bug, so this panics rather than
// returning a condition that looks plausible but is not what it claims to be.
func TestLauncherBucketConditionRejectsBadBucketNames(t *testing.T) {
	for _, bad := range []string{
		`fugaro-runs-proj-1234"`,
		`fugaro-runs-proj") || resource.name.startsWith("projects/_/buckets/x/objects/`,
		"Fugaro-Runs-Proj-1234",
		"fugaro runs proj",
		"fugaro-runs-proj/x",
		"",
	} {
		t.Run(bad, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("LauncherBucketCondition(%q) did not panic", bad)
				}
			}()
			LauncherBucketCondition(bad)
		})
	}
	// A bucket name of only the allowed characters never panics.
	if got := LauncherBucketCondition("fugaro-runs-proj-1234"); got == "" {
		t.Error("a valid bucket name panicked")
	}
	// The historical forms embed the bucket the same way, so they take the
	// same guard.
	for _, bad := range []string{`fugaro-runs-proj-1234"`, "fugaro runs proj", ""} {
		t.Run("legacy "+bad, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("LegacyLauncherBucketCondition(%q) did not panic", bad)
				}
			}()
			LegacyLauncherBucketCondition(bad)
		})
		t.Run("runs-only "+bad, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("RunsOnlyLauncherBucketCondition(%q) did not panic", bad)
				}
			}()
			RunsOnlyLauncherBucketCondition(bad)
		})
	}
	// No historical form is the current one (each later expression *starts*
	// with its predecessor's first clause — it is that clause plus one — so
	// the forms are told apart by the whole string and by the title, which is
	// what every reader compares): a reader that confused them would accept
	// an installation's older write as the grant it must have, the failure
	// these pairs exist to name.
	b := "fugaro-runs-proj-1234"
	forms := []struct{ title, expr string }{
		{LauncherBucketConditionTitle, LauncherBucketCondition(b)},
		{LegacyLauncherBucketConditionTitle, LegacyLauncherBucketCondition(b)},
		{RunsOnlyLauncherBucketConditionTitle, RunsOnlyLauncherBucketCondition(b)},
	}
	for i, f := range forms {
		for _, g := range forms[i+1:] {
			if f.expr == g.expr || f.title == g.title {
				t.Errorf("the launchers' %q and %q grants are not told apart: %q vs %q", f.title, g.title, f.expr, g.expr)
			}
		}
	}
}

// Pinned: these name live resources once a repository is onboarded.
func TestNewNamesOfRealSlugs(t *testing.T) {
	s := realSlug(t, "bitbucket", "acme/sandbox")
	for _, c := range []struct{ got, want string }{
		{RegistryRepoID(s), "fugaro-acme-sandbox-6a12f465054d"},
		{CheckJobName(s), "fugarochk-acme-sandbox-39759bd68a27"},
		{SchedulerJobName(s), "fugarochk-acme-sandbox-5d4307f21198"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// TestJobSADisplayNameFitsIAMLimit pins the "at most 95" bound for today's
// one real caller (internal/infra/spec.go, which always passes the plain
// fugaro.yaml workflow name, config.WorkflowNameRE, <= 20 characters) and
// today's longest possible slug (task.Slug's own 63-character bound): the
// natural concatenation, unchanged, exactly as it is today — this is the
// golden-compatibility case internal/infra's own golden tfvars tests also
// cover indirectly, byte-identical before and after JobSADisplayName
// gained its length-cap fallback.
func TestJobSADisplayNameFitsIAMLimit(t *testing.T) {
	maxSlug := strings.Repeat("a", 46) + "-0123456789abcdef" // task.Slug's own 63-char shape
	if len(maxSlug) != 63 {
		t.Fatalf("test fixture maxSlug is %d characters, want 63", len(maxSlug))
	}
	maxWorkflow := strings.Repeat("a", 20) // config.WorkflowNameRE's longest
	name := JobSADisplayName(maxSlug, maxWorkflow)
	if len(name) > 100 {
		t.Fatalf("JobSADisplayName(63-char slug, 20-char workflow) = %d characters, want <= 100 (IAM's display-name limit): %q", len(name), name)
	}
	if want := len("Fugaro job ") + len(maxSlug) + 1 + len(maxWorkflow); len(name) != want {
		t.Fatalf("JobSADisplayName length = %d, want the documented %d (11+63+1+20), meaning the fallback incorrectly triggered for a plain workflow name", len(name), want)
	}
}

// TestProjectSADisplayNameFitsIAMLimit is the same review finding for the
// project jobs (plan task 3.2): ProjectSADisplayName's natural concatenation,
// "Fugaro project job "+profile+" "+provider+" "+account, reaches 19+40+1+9+1
// +31 = 101 characters at the bounds a valid local config may name — a
// 40-character profile (config.ProjectNameRE, which projectpolicy.CheckProfiles
// holds a profile name to), the longest provider name (bitbucket, 9) and a
// Claude account at config.MaxClaudeAccountNameLen (31) — one over IAM's 100.
// A config that validates would then plan cleanly and fail the apply, so the
// fallback must trigger and the name must stay within the limit.
func TestProjectSADisplayNameFitsIAMLimit(t *testing.T) {
	maxProfile := strings.Repeat("a", 40) // config.ProjectNameRE's longest
	if !config.ProjectNameRE.MatchString(maxProfile) {
		t.Fatalf("test fixture maxProfile %q is not a valid profile name", maxProfile)
	}
	maxAccount := strings.Repeat("b", config.MaxClaudeAccountNameLen)
	const maxProvider = "bitbucket" // the longest provider Fugaro names a job for
	if natural := len("Fugaro project job ") + len(maxProfile) + 1 + len(maxProvider) + 1 + len(maxAccount); natural != 101 {
		t.Fatalf("the natural display name is %d characters, want the 101 this test is about", natural)
	}

	name := ProjectSADisplayName(maxProfile, maxProvider, maxAccount)
	if len(name) > jobSADisplayNameMaxLen {
		t.Fatalf("ProjectSADisplayName(40-char profile, %s, 31-char account) = %d characters, want <= %d (IAM's display-name limit): %q", maxProvider, len(name), jobSADisplayNameMaxLen, name)
	}
	if name2 := ProjectSADisplayName(maxProfile, maxProvider, maxAccount); name2 != name {
		t.Fatalf("ProjectSADisplayName is not deterministic: %q then %q for the same inputs", name, name2)
	}
	// A practical collision guard, not a hard invariant (service accounts
	// carry no labels; a display name is never parsed back): distinct triples
	// still get distinct display names.
	if other := ProjectSADisplayName(maxProfile, maxProvider, strings.Repeat("c", config.MaxClaudeAccountNameLen)); other == name {
		t.Errorf("two distinct accounts produced the same display name: %q", name)
	}

	// The empty account (an api-key or Vertex profile, projectjobs.go) and the
	// shorter, realistic triples are within the limit too, and a short one is
	// the natural form rather than the fallback: the hash suffix is what says
	// the readable part was cut.
	if got := ProjectSADisplayName("standard", "bitbucket", "default"); got != "Fugaro project job standard bitbucket default" {
		t.Errorf("ProjectSADisplayName(standard, bitbucket, default) = %q, want the natural form", got)
	}
	for _, tc := range []struct{ profile, provider, account string }{
		{"standard", "bitbucket", ""},
		{"standard", "bitbucket", "default"},
		{strings.Repeat("a", 25), "bitbucket", strings.Repeat("b", 20)},
		{maxProfile, "github", ""},
	} {
		if n := ProjectSADisplayName(tc.profile, tc.provider, tc.account); len(n) > jobSADisplayNameMaxLen {
			t.Errorf("ProjectSADisplayName(%q, %q, %q) = %d characters, want <= %d: %q", tc.profile, tc.provider, tc.account, len(n), jobSADisplayNameMaxLen, n)
		}
	}
}

func TestDefaultRegistryHost(t *testing.T) {
	if got := DefaultRegistryHost("us-east5", "my-proj"); got != "us-east5-docker.pkg.dev/my-proj" || !registryHostRE.MatchString(got) {
		t.Errorf("DefaultRegistryHost = %q, want us-east5-docker.pkg.dev/my-proj", got)
	}
}

// TestJobSADisplayNameMaxLengthIsPinned pins the EXACT truncated display name
// for the longest slug and the longest workflow name. internal/infra/discover.go
// compares a service account's display name exactly as its ownership mark and
// reports anything else as a ForeignError, so changing the truncation, the hash
// width or the hash input would make discovery refuse every existing service
// account. If this test must change, the change needs a migration.
func TestJobSADisplayNameMaxLengthIsPinned(t *testing.T) {
	maxSlug := strings.Repeat("a", 46) + "-0123456789abcdef"
	overflow := strings.Repeat("a", 20) + "_" + strings.Repeat("b", 31)
	const want = "Fugaro job aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-0123456789abcdef aaaaaaaaaaaaaaaa d4964ee5"
	if got := JobSADisplayName(maxSlug, overflow); got != want {
		t.Fatalf("JobSADisplayName(max slug, overflowing workflow) = %q, want the pinned %q (discover.go compares it exactly)", got, want)
	}
}

func TestProjectSecretIDDistinctFromRepoSecretID(t *testing.T) {
	a := ProjectSecretID("acme", "anthropic-api-key")
	b := SecretID("some-repo-slug-0123456789abcdef", "anthropic-api-key")
	if a == b {
		t.Fatal("a project secret ID collided with a repo secret ID")
	}
	if ProjectSecretID("acme", "anthropic-api-key") != ProjectSecretID("acme", "anthropic-api-key") {
		t.Fatal("ProjectSecretID is not pure")
	}
	if ProjectSecretID("acme", "x") == ProjectSecretID("acme2", "x") {
		t.Fatal("two different projects collided")
	}
	// A Fugaro project name that happens to equal some repository's own
	// slug must not make the two functions collide on the same byte string
	// (the domain separation this function's own comment names).
	if ProjectSecretID("acme/app", "x") == SecretID("acme/app", "x") {
		t.Fatal("ProjectSecretID collided with SecretID for a slug-shaped project name")
	}
}

// The project job's name (plan task 3.2 step 1) has three properties, and it
// has no inverse: it is written from a (profile, provider, account) the
// policy holds and matched by computing it, never parsed (R2-5).
func TestProjectJobNameIsStableAndDistinct(t *testing.T) {
	// Stable: the same triple is always the same name, and the name is one
	// Cloud Run and IAM accept.
	triples := []struct{ profile, provider, account string }{
		{"standard", "github", "default"},
		{"standard", "bitbucket", "default"},
		{"heavy", "github", ""}, // an api-key job: no account segment
		{"a-hyphenated-profile", "bitbucket", "alice"},
		{strings.Repeat("p", 40), "bitbucket", "default"}, // truncated readable part
		{"standard", "bitbucket", strings.Repeat("a", 31)},
		{"p-standard", "bitbucket", "default"}, // confusable with the prefix
		{"standard", "bitbucket", "default-default"},
	}
	seen := map[string]string{}
	for _, tr := range triples {
		name := ProjectJobName(tr.profile, tr.provider, tr.account)
		if got := ProjectJobName(tr.profile, tr.provider, tr.account); got != name {
			t.Errorf("ProjectJobName(%q, %q, %q) is not stable: %q then %q", tr.profile, tr.provider, tr.account, name, got)
		}
		if !jobNameRE.MatchString(name) {
			t.Errorf("ProjectJobName(%q, %q, %q) = %q, which is not a Cloud Run job name", tr.profile, tr.provider, tr.account, name)
		}
		if !strings.HasPrefix(name, "fugaro-p-") {
			t.Errorf("ProjectJobName(%q, %q, %q) = %q, which does not carry the project prefix", tr.profile, tr.provider, tr.account, name)
		}
		// The readable part is the triple, or as much of it as fits: it is a
		// prefix of the whole thing (never a rewording), and a short triple
		// is not truncated at all.
		want := "fugaro-p-" + tr.profile + "-" + tr.provider
		if tr.account != "" {
			want += "-" + tr.account
		}
		stem := strings.TrimSuffix(name, name[len(name)-1-jobHashHex:])
		if !strings.HasPrefix(want, stem) || stem == "fugaro-p-" {
			t.Errorf("ProjectJobName(%q, %q, %q) = %q: the readable part %q is not a prefix of %q", tr.profile, tr.provider, tr.account, name, stem, want)
		}
		if len(want) <= maxJobName-1-jobHashHex && stem != want {
			t.Errorf("ProjectJobName(%q, %q, %q) = %q: %q fits, so nothing should be truncated", tr.profile, tr.provider, tr.account, name, want)
		}
		if strings.Contains(name, "--") {
			t.Errorf("ProjectJobName(%q, %q, %q) = %q, which has an empty segment", tr.profile, tr.provider, tr.account, name)
		}
		saID := ProjectServiceAccountID(tr.profile, tr.provider, tr.account)
		if !saIDRE.MatchString(saID) {
			t.Errorf("ProjectServiceAccountID(%q, %q, %q) = %q, which is not a service account ID", tr.profile, tr.provider, tr.account, saID)
		}
		for _, k := range []string{name, saID} {
			if prev, dup := seen[k]; dup {
				t.Errorf("%q is the name of two triples: %v", k, prev)
			}
			seen[k] = tr.profile + "/" + tr.provider + "/" + tr.account
		}
	}
	// A legacy per-repository name is never a project name for the fixture
	// policy: the two namespaces cannot collide, so a run that matched
	// CLOUD_RUN_JOB against a computed project name can never match a
	// repository's job by accident.
	slug := realSlug(t, "bitbucket", "acme/sandbox")
	for _, tr := range triples {
		for _, wf := range []string{"web", "api", "standard", "default"} {
			if legacy := JobName(slug, wf); legacy == ProjectJobName(tr.profile, tr.provider, tr.account) {
				t.Errorf("ProjectJobName(%q, %q, %q) equals the legacy job name %q", tr.profile, tr.provider, tr.account, legacy)
			}
		}
	}
}

// The widened condition (plan task 3.2 step 2): one clause per prefix, no
// slug, and it is not the per-repository builder called with an empty slug.
func TestProjectBucketConditionHasNoSlug(t *testing.T) {
	bucket := "fugaro-runs-proj-1234"
	got := ProjectBucketCondition(bucket, JobBucketPrefixes)
	want := `resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/runs/") || ` +
		`resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/cache/") || ` +
		`resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/locks/")`
	if got != want {
		t.Fatalf("ProjectBucketCondition = %q, want %q", got, want)
	}
	if clauses := strings.Split(got, " || "); len(clauses) != len(JobBucketPrefixes) {
		t.Errorf("%d clauses for %d prefixes", len(clauses), len(JobBucketPrefixes))
	}
	for _, clause := range strings.Split(got, " || ") {
		// Everything after objects/ must be the prefix and nothing else: a
		// fourth segment would be a slug.
		rest, ok := strings.CutPrefix(clause, `resource.name.startsWith("projects/_/buckets/`+bucket+`/objects/`)
		if !ok {
			t.Fatalf("clause %q is not a prefix clause of %s", clause, bucket)
		}
		rest = strings.TrimSuffix(rest, `")`)
		prefix, _, ok2 := strings.Cut(rest, "/")
		if !ok2 || !slices.Contains(JobBucketPrefixes, prefix) {
			t.Errorf("clause %q names more than the prefix", clause)
		}
	}
	// A slug reaches a repository's own prefix only; the widened condition
	// reaches every repository's, which is the regression D4 documents.
	if perSlug := BucketCondition(bucket, JobBucketPrefixes, "acme-sandbox-0123456789abcdef"); got == perSlug {
		t.Error("the project condition equals a per-slug one")
	}
	if strings.Contains(ProjectBucketCondition(bucket, JobBucketPrefixes), "acme-sandbox") {
		t.Error("the project condition names a repository")
	}
	// And the per-repository builder refuses to produce the widened one: an
	// empty slug has nothing to scope the grant to, and the clause it used to
	// build was this condition's, byte for byte — a grant over every
	// repository's objects under the prefix, from a call whose whole point is
	// to be narrower than that. A panic is the refusal: it is a programming
	// error (a slug comes from task.Slug and is never empty), and returning
	// the wider condition is the one thing a caller must not be handed.
	func() {
		defer func() {
			if recover() == nil {
				t.Errorf("BucketCondition(%q, prefixes, \"\") returned %q instead of refusing: the per-repository condition must never be the widened one", bucket, BucketCondition(bucket, JobBucketPrefixes, ""))
			}
		}()
		BucketCondition(bucket, JobBucketPrefixes, "")
	}()
}

// TestLauncherConditionCoversIssuesPrefix: the shared issue store lives under
// issues/, a launcher's own write and never a job's (D1727, F11). The clause
// is read off the condition the installation module, the install guard and
// doctor compare byte for byte, so a widening that touched one side and not
// the other fails here.
func TestLauncherConditionCoversIssuesPrefix(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	if got := LauncherBucketCondition(bucket); !strings.Contains(got, `/objects/`+IssuesBucketPrefix+`/")`) {
		t.Errorf("LauncherBucketCondition does not cover %s/: %q", IssuesBucketPrefix, got)
	}
	if !strings.Contains(LauncherBucketConditionTitle, IssuesBucketPrefix) {
		t.Errorf("the launchers' title %q does not name %s/", LauncherBucketConditionTitle, IssuesBucketPrefix)
	}
	// The forms every release before this one wrote do NOT cover it, and a
	// reader that confused one with the grant would take a launcher's missing
	// issue write for the grant itself.
	for _, form := range []struct{ title, expr string }{
		{LegacyLauncherBucketConditionTitle, LegacyLauncherBucketCondition(bucket)},
		{RunsOnlyLauncherBucketConditionTitle, RunsOnlyLauncherBucketCondition(bucket)},
	} {
		if strings.Contains(form.expr, `/objects/`+IssuesBucketPrefix+`/`) {
			t.Errorf("%s covers %s/: %q", form.title, IssuesBucketPrefix, form.expr)
		}
		if strings.Contains(form.title, IssuesBucketPrefix) {
			t.Errorf("the historical title %q names %s/", form.title, IssuesBucketPrefix)
		}
	}
}

// TestJobPrefixesExcludeIssues: issues/ is a launcher's write and never a
// job's or a build account's (D1727): an account a run's agent holds that
// could write it could forge or bury another team's issue.
func TestJobPrefixesExcludeIssues(t *testing.T) {
	for _, p := range append(append([]string{}, JobBucketPrefixes...), BuildBucketPrefixes...) {
		if p == IssuesBucketPrefix {
			t.Errorf("%q is a prefix an account may write", p)
		}
	}
	const bucket = "fugaro-runs-proj-1234"
	for _, expr := range []string{
		BucketCondition(bucket, JobBucketPrefixes, "acme-web-0123456789abcdef"),
		ProjectBucketCondition(bucket, JobBucketPrefixes),
	} {
		if strings.Contains(expr, "/objects/"+IssuesBucketPrefix+"/") {
			t.Errorf("a job account's condition reaches %s/: %q", IssuesBucketPrefix, expr)
		}
	}
}

// TestTheTokenPrefixIsTheMessagesPrefix: the grants name the prefix the run
// message objects live under (runmsg.Prefix), and the job's prefixes never
// include it: the job's objectUser on tokens/ would let a peer run delete a
// queued run's messages (docs/budget-token-channel/spec.md §7.2, D16, D2941).
// The prefix is one constant on both sides, so a move of the messages without
// the grants (or the reverse) fails here.
func TestTheTokenPrefixIsTheMessagesPrefix(t *testing.T) {
	prefix := runmsg.Prefix("s", "r")
	if !strings.HasPrefix(prefix, TokenBucketPrefix+"/s/r/") {
		t.Fatalf("TokenBucketPrefix = %q, runmsg.Prefix = %q", TokenBucketPrefix, prefix)
	}
	for _, p := range append(append([]string{}, JobBucketPrefixes...), BuildBucketPrefixes...) {
		if p == TokenBucketPrefix {
			t.Fatalf("%q is a prefix an account may write", p)
		}
	}
}

// reportsDeniedPrefixes are the areas of the runs bucket the reports job's two
// grants must not reach: the token objects a queued run's budget lease is
// delivered through, the job's own cache/, the locks/ a run serialises on and
// the shared issue store a launcher writes. Every one of them is a write
// someone else owns, and a listing there is a peer repository's records.
var reportsDeniedPrefixes = []string{
	TokenBucketPrefix, "cache", "locks", IssuesBucketPrefix, CatalogBucketPrefix,
}

// reportsAccount is the account id the installation module gives the reports
// job, spelled here rather than imported: internal/infra/tf owns the guard's
// constant, and the titles this file builds are the module's own copy of the
// same string.
const reportsAccount = "fugaro-reports"

// reportsGrantedPrefixes reads the object halves out of a condition and
// returns what it grants, so a test can ask what a request would reach rather
// than only whether some substring is present.
func reportsGrantedPrefixes(t *testing.T, expr string) (objects []string, listing string) {
	t.Helper()
	for _, clause := range strings.Split(expr, " || ") {
		if rest, ok := strings.CutPrefix(clause, `resource.name.startsWith("projects/_/buckets/`); ok {
			path, ok := strings.CutSuffix(rest, `")`)
			if !ok {
				t.Fatalf("clause %q is not an object clause", clause)
			}
			_, prefix, ok := strings.Cut(path, "/objects/")
			if !ok {
				t.Fatalf("clause %q names no object path", clause)
			}
			objects = append(objects, prefix)
			continue
		}
		if rest, ok := strings.CutPrefix(clause, `api.getAttribute('`+objectListPrefixAttr+`', '').startsWith("`); ok {
			p, ok := strings.CutSuffix(rest, `")`)
			if !ok {
				t.Fatalf("clause %q is not a listing clause", clause)
			}
			listing = p
			continue
		}
		t.Fatalf("clause %q is neither clause kind", clause)
	}
	return objects, listing
}

// TestReportsReadConditionCarriesBothClauses: the reports job's read grant on
// the runs bucket is one binding with two halves and neither of them is
// optional. The object half is what lets the job read a run record — a
// condition on resource.name grants no listing at all, because a List request
// names no object (docs/bucket-iam/spec.md §2.3, live check 7's 403). The
// listing half is what lets it find one: the job lists runs/<slug>/ to collect
// a repository's records.
//
// Mutation (run, restore): drop either half and this test names the clause
// that is missing, which is the job failing on its first run — a listing
// refused, or a record read refused.
func TestReportsReadConditionCarriesBothClauses(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	got := ReportsReadCondition(bucket)
	want := `resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/runs/") || ` +
		`api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith("runs/")`
	if got != want {
		t.Fatalf("ReportsReadCondition = %q, want %q", got, want)
	}
	objects, listing := reportsGrantedPrefixes(t, got)
	if len(objects) != 1 || objects[0] != ReportsReadPrefix+"/" {
		t.Errorf("the object half grants %v, want the one %q: the job reads every repository's records, and what it reads is written by the launchers under that prefix", objects, ReportsReadPrefix+"/")
	}
	if listing != ReportsReadPrefix+"/" {
		t.Errorf("the listing half grants %q, want %q: the job lists each slug's records under the read prefix", listing, ReportsReadPrefix+"/")
	}
	if ReportsReadPrefix != JobBucketPrefixes[0] {
		t.Errorf("ReportsReadPrefix = %q, want the first of JobBucketPrefixes (%v): the records the job reports on are the ones the jobs write", ReportsReadPrefix, JobBucketPrefixes)
	}
}

// TestReportsWriteConditionCarriesBothClauses: the reports job's write grant is
// the same shape over reports/, and objectUser rather than objectViewer is
// ruling 3 — the job the prefix's one writer (E4). The object half carries the
// get, write, overwrite and delete of a stored report and of the year's
// roll-up; the listing half is what a later period reads to find them, the way
// today's reader lists a checkout's folder twice over.
func TestReportsWriteConditionCarriesBothClauses(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	got := ReportsWriteCondition(bucket)
	want := `resource.name.startsWith("projects/_/buckets/fugaro-runs-proj-1234/objects/reports/") || ` +
		`api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith("reports/")`
	if got != want {
		t.Fatalf("ReportsWriteCondition = %q, want %q", got, want)
	}
	objects, listing := reportsGrantedPrefixes(t, got)
	if len(objects) != 1 || objects[0] != ReportsBucketPrefix+"/" {
		t.Errorf("the object half grants %v, want the one %q", objects, ReportsBucketPrefix+"/")
	}
	if listing != ReportsBucketPrefix+"/" {
		t.Errorf("the listing half grants %q, want %q", listing, ReportsBucketPrefix+"/")
	}
	// The launcher's own write condition is not this one and does not grow
	// this prefix: a person reads a stored report through the bucket-wide
	// objectViewer they already hold, and a second writer on reports/ is what
	// ruling 3 forbids.
	if strings.Contains(LauncherBucketCondition(bucket), "/objects/"+ReportsBucketPrefix+"/") {
		t.Errorf("LauncherBucketCondition covers %s/: the job is the prefix's one writer", ReportsBucketPrefix)
	}
}

// TestReportsConditionJoinsItsClausesWithOr: the two halves are joined with
// " || " and never with " && ". This is the shape a reader reaches for first
// and it is the one that matches nothing: no single request carries both a
// named object and a listing prefix — a get carries no objectListPrefix and a
// list names no object — so a conjunction refuses every request the job makes
// while still reading, in review, like a grant that carries both halves.
//
// The join is also the one ProjectBucketCondition already builds, byte for
// byte, and each half here is that builder's own clause: a condition that
// differs in one byte is another binding, and internal/infra/tf compares the
// module's expressions against these builders.
//
// Mutation (run, restore): change the join to " && " and this test fails on
// the conjunction; change a clause by one byte and it fails against the
// builder the guard reads.
func TestReportsConditionJoinsItsClausesWithOr(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	for _, c := range []struct {
		name   string
		got    string
		prefix string
	}{
		{"ReportsReadCondition", ReportsReadCondition(bucket), ReportsReadPrefix},
		{"ReportsWriteCondition", ReportsWriteCondition(bucket), ReportsBucketPrefix},
	} {
		if strings.Contains(c.got, " && ") {
			t.Errorf("%s joins its clauses with \" && \": no request carries both, so the job is refused everything it does: %q", c.name, c.got)
		}
		want := strings.Join([]string{
			projectBucketPrefixClause(bucket, c.prefix),
			projectBucketListClause(c.prefix),
		}, " || ")
		if c.got != want {
			t.Errorf("%s = %q, want %q", c.name, c.got, want)
		}
		if clauses := strings.Split(c.got, " || "); len(clauses) != 2 {
			t.Errorf("%s has %d clauses, want the object half and the listing half", c.name, len(clauses))
		}
		// The object half is ProjectBucketCondition's own clause for the same
		// prefix, so the widened builder and this one cannot drift apart.
		if objectHalf := strings.Split(c.got, " || ")[0]; objectHalf != ProjectBucketCondition(bucket, []string{c.prefix}) {
			t.Errorf("%s's object half is %q, want ProjectBucketCondition's clause %q", c.name, objectHalf, ProjectBucketCondition(bucket, []string{c.prefix}))
		}
	}
}

// TestReportsConditionTitlesAreBuiltFromTheAccount: the two grants' condition
// titles, which are how internal/infra/tf tells one conditioned grant from
// another. The read title and the write title are distinct, because a plan
// that swapped the two grants' conditions is a plan the guard refuses rather
// than reads as the module's own, and neither is a title of the other kind.
func TestReportsConditionTitlesAreBuiltFromTheAccount(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{ReportsReadConditionTitlePrefix, "fugaro-reports-read-"},
		{ReportsWriteConditionTitlePrefix, "fugaro-reports-write-"},
		{ReportsReadConditionTitle(reportsAccount), "fugaro-reports-read-fugaro-reports"},
		{ReportsWriteConditionTitle(reportsAccount), "fugaro-reports-write-fugaro-reports"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	for _, id := range []string{reportsAccount, "fugaro-history", "fugaro-catalog-check"} {
		read, write := ReportsReadConditionTitle(id), ReportsWriteConditionTitle(id)
		if read == write {
			t.Errorf("the read and write titles of %s are both %q", id, read)
		}
		if strings.HasPrefix(read, ReportsWriteConditionTitlePrefix) || strings.HasPrefix(write, ReportsReadConditionTitlePrefix) {
			t.Errorf("the read and write titles of %s are readable as each other: %q vs %q", id, read, write)
		}
	}
}

// TestReportsReadConditionCoversNoOtherPrefix: what the two grants must NOT
// reach, read as requests rather than as substrings. The listing half is a
// listing of one prefix and the object half an object path, so the root
// listing, tokens/, cache/, locks/ and the issue store are all outside both —
// the token objects especially, where a listing or a read would hand one run's
// budget lease to the reports job (docs/budget-token-channel/spec.md §7.2).
//
// Mutation (run, restore): widen either condition to the bucket — drop the
// prefix from the object clause, or the trailing slash from the listing one —
// and this test names the area the grant has reached.
func TestReportsReadConditionCoversNoOtherPrefix(t *testing.T) {
	const bucket = "fugaro-runs-proj-1234"
	for _, c := range []struct {
		name string
		expr string
	}{
		{"ReportsReadCondition", ReportsReadCondition(bucket)},
		{"ReportsWriteCondition", ReportsWriteCondition(bucket)},
	} {
		objects, listing := reportsGrantedPrefixes(t, c.expr)
		// The full projects/_/buckets/<b>/objects/<p>/ path is what no
		// request attribute ever carries: a listing clause naming it lists
		// nothing at all (Check 340 of docs/gcp-live-checklist.md read both
		// forms live and refused every listing under the full one).
		if !strings.Contains(c.expr, `api.getAttribute('`+objectListPrefixAttr+`', '').startsWith("`) {
			t.Errorf("%s's listing clause is not the request's own prefix: %q", c.name, c.expr)
		}
		if !strings.HasSuffix(listing, "/") {
			t.Errorf("%s lists %q, which a prefix that merely begins with it (runs-old/) would match", c.name, listing)
		}
		for _, denied := range reportsDeniedPrefixes {
			for _, granted := range objects {
				if strings.HasPrefix(denied+"/", granted) {
					t.Errorf("%s's object half %q covers %s/", c.name, granted, denied)
				}
			}
			if strings.HasPrefix(denied+"/", listing) || strings.HasPrefix(listing, denied) {
				t.Errorf("%s's listing half %q covers %s/", c.name, listing, denied)
			}
			if strings.Contains(c.expr, "/objects/"+denied+"/") || strings.Contains(c.expr, `"`+denied+`/"`) {
				t.Errorf("%s names %s/, which is not its area: %q", c.name, denied, c.expr)
			}
		}
		// Nor the other grant's prefix: the read grant is runs/ and the write
		// one reports/, and a job granted the wrong one of the two is not the
		// pair E4 ruled — an objectUser on runs/ is the write the launchers
		// hold and the job must not.
		other := ReportsBucketPrefix + "/"
		if !strings.HasPrefix(c.name, "ReportsRead") {
			other = ReportsReadPrefix + "/"
		}
		for _, granted := range objects {
			if strings.HasPrefix(other, granted) {
				t.Errorf("%s's object half %q covers the other binding's %s", c.name, granted, other)
			}
		}
		if strings.HasPrefix(other, listing) {
			t.Errorf("%s's listing half %q covers the other binding's %s", c.name, listing, other)
		}
	}
}

// TestEveryNameInThisFileIsUsed: every exported declaration of names.go is
// named somewhere outside it. The file is the one definition of every name the
// deployer, the install guard, doctor and the readers compare against, so a
// second spelling of one of them is not dead weight but a trap: it is a
// constant or a builder that reads like the definition and is not the one
// anything compares byte for byte. This is what a merge leaves behind when two
// branches fixed the same thing — the pre-0.9.0 launcher condition was
// declared twice here, once as the legacy pair and once as a second copy of
// it, after the two lines met.
//
// The name of a declaration this test is about must not be written in this
// file: naming it here would count as a use of it (the walk reads every other
// Go file, tests included), which is the one way to defeat the check.
//
// Mutation (run, restore): re-adding any exported declaration of names.go that
// no other file refers to — the duplicate pair, or a copy of any builder under
// a second name — fails this test naming it.
func TestEveryNameInThisFileIsUsed(t *testing.T) {
	fset := gotoken.NewFileSet()
	f, err := parser.ParseFile(fset, "names.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			if x.Name.IsExported() {
				declared = append(declared, x.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range x.Specs {
				switch sp := s.(type) {
				case *ast.ValueSpec:
					for _, n := range sp.Names {
						if n.IsExported() {
							declared = append(declared, n.Name)
						}
					}
				case *ast.TypeSpec:
					if sp.Name.IsExported() {
						declared = append(declared, sp.Name.Name)
					}
				}
			}
		}
	}
	if len(declared) < 20 {
		t.Fatalf("names.go declares only %d exported names: this test is reading the wrong file", len(declared))
	}
	// Every other Go file of the repository, tests included: a name the
	// deployer, the guard, doctor, a reader or a test uses is used, and the
	// point is only that names.go declares nothing no other file has heard of
	// — which is what the pair the merge left behind was.
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(root, "internal", "backend", "gcp", "names.go")
	// Compiled once: the walk visits thousands of files, and a pattern built
	// per file per name is the whole cost of this test.
	refs := make([]struct {
		name string
		re   *regexp.Regexp
	}, 0, len(declared))
	for _, name := range declared {
		refs = append(refs, struct {
			name string
			re   *regexp.Regexp
		}{name, regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)})
	}
	used := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".terraform", "dist", "build":
				return fs.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".go":
		default:
			return nil
		}
		if path == self {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, r := range refs {
			if !used[r.name] && r.re.Match(data) {
				used[r.name] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range declared {
		if !used[name] {
			t.Errorf("names.go declares %s and no other file in the repository names it: a second spelling of a name this file is the definition of is what a merge leaves behind, and a reader compares against the wrong one", name)
		}
	}
}

// A shared image's name is the key's alone (§2.6): no repository, no
// workflow, and the same key is the same name for every repository that
// resolves it. The prefix is what keeps it readable as a shared image and
// distinguishable from the catalog entries living in the same registry.
func TestSharedImageNameIsTheKeysAlone(t *testing.T) {
	key := strings.Repeat("ab", 32)
	got, err := SharedImageName("us-east5-docker.pkg.dev/proj", key)
	if err != nil {
		t.Fatal(err)
	}
	want := "us-east5-docker.pkg.dev/proj/" + SharedRegistryRepoID() + "/" + SharedImagePrefix + "abababababab"
	if got != want {
		t.Errorf("SharedImageName() = %q, want %q", got, want)
	}
	if again, err := SharedImageName("us-east5-docker.pkg.dev/proj/", key); err != nil || again != got {
		t.Errorf("a trailing slash in the registry changed the name: %q, %v", again, err)
	}
	// A name a repository could be confused with is refused rather than
	// spelled: a key of the wrong shape would put two repositories' images
	// under one path.
	for _, bad := range []string{"", "abc", strings.ToUpper(key), strings.ReplaceAll(key, "a", "z"), key + "0"} {
		if got, err := SharedImageName("us-east5-docker.pkg.dev/proj", bad); err == nil {
			t.Errorf("SharedImageName(%q) = %q, want a refusal", bad, got)
		}
	}
}

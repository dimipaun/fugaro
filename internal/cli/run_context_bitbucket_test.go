package cli

//fugaro:labels run

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

const bbContextRepo = "workspace-a/lib"

// bbPolicy admits the Bitbucket workspace and places proxiedRepo's workflow on
// the profile job the fixture deploys.
func bbPolicy(t *testing.T) string {
	t.Helper()
	key, err := projectpolicy.WorkflowImageKey("bitbucket", proxiedRepo, "app")
	if err != nil {
		t.Fatal(err)
	}
	return `{"version":9,"allow_repos":["bitbucket/workspace-a/*"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/*"],"proxy":true},"workflow_images":{"` +
		strings.ReplaceAll(key, "/", "%2F") + `":"` + projectJobMappedEntry + `"},` +
		`"profiles":{"standard":{"provider":"bitbucket","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
}

func bbContextSpec(entries ...string) *task.Spec {
	_, spec := proxiedLaunchSpec()
	spec.ContextRepos = entries
	return spec
}

// TestContextReposRefusalBitbucketIsLifted: a Bitbucket run on a served job
// is not refused for being Bitbucket, and a launch naming none is judged by
// nothing here.
func TestContextReposRefusalBitbucketIsLifted(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	addProxiedRepo(t, f, releasePolicy, proxiedBlock, true)
	publishPolicy(t, f, bbPolicy(t))
	env := memEnv(t, f.cloudFixture)
	slug := mustSlug("bitbucket", proxiedRepo)
	if err := contextReposRefusal(context.Background(), env, slug, bbContextSpec(bbContextRepo)); err != nil {
		t.Fatalf("a Bitbucket run naming %s on a served job = %v, want no refusal", bbContextRepo, err)
	}
}

// TestContextReposRefusalBitbucketNeedsTheProxy: a run on a job the service's
// address is not handed to has no proxy to read through, and the cause fits
// one line.
func TestContextReposRefusalBitbucketNeedsTheProxy(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.noCredentialsService(t)
	addProxiedRepo(t, f, releasePolicy, "", true)
	publishPolicy(t, f, bbPolicy(t))
	env := fileEnv(t, f.cloudFixture)
	err := contextReposRefusal(context.Background(), env, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a Bitbucket run on a job with no proxy = %v, want a user refusal", err)
	}
	if !strings.Contains(err.Error(), "credentials service") || !strings.Contains(err.Error(), selfCommand()+" update") {
		t.Errorf("the refusal does not name the service and the fix: %v", err)
	}
	if n := len(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")); n >= 140 {
		t.Errorf("the refusal is %d characters, want under 140: %v", n, err)
	}
}

// TestContextReposRefusalBitbucketMustBeAdmitted: the repository is judged as
// the service judges it, by the provider-qualified name against the project's
// allow_repos.
func TestContextReposRefusalBitbucketMustBeAdmitted(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	publishPolicy(t, f, `{"version":9,"allow_repos":["bitbucket/workspace-a/repo-a"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/*"],"proxy":true}}`)
	env := fileEnv(t, f.cloudFixture)
	slug, spec := mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo)
	err := launchPolicyGates(context.Background(), env, slug, spec, "app", false, false, io.Discard)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("a context repository the policy does not admit = %v, want a user refusal", err)
	}
	const fix = "project repos add bitbucket/" + bbContextRepo
	if !strings.Contains(err.Error(), fix) {
		t.Errorf("the refusal does not name %q: %v", fix, err)
	}
	fits(t, err)
	// The fixed text is what the 140 bound covers: a long real name is the
	// variable part, which is never truncated.
	long := bbContextSpec("workspace-with-a-long-name/repository-of-long-name")
	fits(t, launchPolicyGates(context.Background(), env, slug, long, "app", false, false, io.Discard))
	publishPolicy(t, f, bbPolicy(t))
	env = fileEnv(t, f.cloudFixture)
	if err := launchPolicyGates(context.Background(), env, slug, spec, "app", false, false, io.Discard); err != nil {
		t.Fatalf("an admitted context repository was refused: %v", err)
	}
}

// TestContextReposRefusalBitbucketNoPolicyNamesBitbucket: the no-policy refusal
// tells a Bitbucket launch to add a bitbucket name.
func TestContextReposRefusalBitbucketNoPolicyNamesBitbucket(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.db.Set(projectpolicy.PathShared(), nil)
	env := fileEnv(t, f.cloudFixture)
	err := launchPolicyGates(context.Background(), env, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo), "app", false, false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "repos add bitbucket/<owner>/<name>") {
		t.Fatalf("the no-policy refusal for a Bitbucket launch = %v, want it to name bitbucket/<owner>/<name>", err)
	}
	fits(t, err)
}

// fits holds a refusal to the 140-character rule for the text we write.
func fits(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("want a refusal")
	}
	if n := len(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")); n >= 140 {
		t.Errorf("the refusal is %d characters, want under 140: %v", n, err)
	}
}

// TestContextReposRefusalBitbucketNeedsTheBlock: the service refuses every
// call when the block is absent, proxy is off or allow_repos does not admit
// the repository; the launch refuses the same cases.
func TestContextReposRefusalBitbucketNeedsTheBlock(t *testing.T) {
	const w = `"allow_repos":["bitbucket/workspace-a/*"]`
	for name, tc := range map[string]struct{ block, want string }{
		"no block":         {``, "proxy on"},
		"proxy off":        {`,"bitbucket_token":{` + w + `,"proxy":false}`, "proxy on"},
		"own repo missing": {`,"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/lib"],"proxy":true}`, "bitbucket_token.allow_repos"},
		"context missing":  {`,"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/repo-a"],"proxy":true}`, "bitbucket_token.allow_repos"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			publishPolicy(t, f, `{"version":9,`+w+tc.block+`}`)
			env := fileEnv(t, f.cloudFixture)
			err := launchPolicyGates(context.Background(), env, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo), "app", false, false, io.Discard)
			fits(t, err)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
		})
	}
}

// TestContextReposBitbucketNoAppWarning: the GitHub App line is GitHub's alone.
func TestContextReposBitbucketNoAppWarning(t *testing.T) {
	var bb, gh strings.Builder
	warnContextApp(&bb, mustSlug("bitbucket", proxiedRepo), bbContextSpec(bbContextRepo))
	if bb.Len() != 0 {
		t.Errorf("a Bitbucket launch warns about the GitHub App: %q", bb.String())
	}
	spec := &task.Spec{Repo: "acme/app", ContextRepos: []string{"acme/lib"}}
	warnContextApp(&gh, mustSlug("github", "acme/app"), spec)
	if !strings.Contains(gh.String(), "GitHub App") {
		t.Errorf("a GitHub launch lost its App warning: %q", gh.String())
	}
}

// bbRefProxy answers the person proxy's ref list; no git call is made.
func bbRefProxy(t *testing.T, status int, body string) (contextRead, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	id := func(context.Context) (string, error) { return "id-token", nil }
	return contextRead{ServiceURL: srv.URL, Identity: id}, &paths
}

func TestContextRefBitbucketUsesTheProxy(t *testing.T) {
	sha := strings.Repeat("d", 40)
	rd, paths := bbRefProxy(t, 200, `{"values":[{"type":"branch","name":"main","target":{"hash":"`+sha+`"}}]}`)
	got, err := resolveContextRef(context.Background(), "bitbucket", bbContextRepo, "main", rd)
	if err != nil || got != sha {
		t.Fatalf("resolve = %q, %v, want %s", got, err, sha)
	}
	if len(*paths) != 1 || !strings.HasPrefix((*paths)[0], "/v1/bitbucket/proxy/") {
		t.Fatalf("the proxy saw %v", *paths)
	}
}

func TestContextRefBitbucketWithNoService(t *testing.T) {
	_, err := resolveContextRef(context.Background(), "bitbucket", bbContextRepo, "main", contextRead{})
	if err == nil || !strings.Contains(err.Error(), "does not serve") {
		t.Fatalf("err = %v, want the no-service line", err)
	}
	fits(t, userErr("--context %s@main: %v", bbContextRepo, err))
}

func TestContextRefBitbucketNotAdmitted(t *testing.T) {
	rd, _ := bbRefProxy(t, 400, `{"error":"request refused: not_admitted"}`)
	_, err := resolveContextRef(context.Background(), "bitbucket", bbContextRepo, "main", rd)
	if err == nil || !strings.Contains(err.Error(), "project repos add "+bbContextRepo+" --allow-list-only") {
		t.Fatalf("err = %v, want the allow-list line", err)
	}
	fits(t, userErr("--context %s@main: %v", bbContextRepo, err))
}

// fanOutKinds records the provider each ref resolution of a launch is for.
func fanOutKinds(t *testing.T) *[]string {
	t.Helper()
	var kinds []string
	old := contextRefResolve
	contextRefResolve = func(_ context.Context, kind, _, _ string, _ contextRead) (string, error) {
		kinds = append(kinds, kind)
		return strings.Repeat("a", 40), nil
	}
	t.Cleanup(func() { contextRefResolve = old })
	return &kinds
}

// TestFanOutContextKindIsTheMembers: a fan-out reads a context ref on its
// members' one provider, and a mixed one is refused before any ref is read.
func TestFanOutContextKindIsTheMembers(t *testing.T) {
	for _, tc := range []struct {
		members []string
		want    string
		refused bool
	}{
		{[]string{"bitbucket/workspace-a/x", "bitbucket/workspace-a/y"}, "bitbucket", false},
		{[]string{"github/acme/x", "github/acme/y"}, "github", false},
		{[]string{"bitbucket/acme/bbapp", "github/acme/app"}, "", true},
		{[]string{"github/acme/app", "bitbucket/acme/bbapp"}, "", true},
	} {
		kind, err := fanOutContextKind(tc.members)
		if tc.refused {
			if err == nil {
				t.Fatalf("%v: a mixed-provider fan-out was not refused", tc.members)
			}
			fits(t, err)
			continue
		}
		if err != nil || kind != tc.want {
			t.Errorf("%v: kind %q, %v, want %q", tc.members, kind, err, tc.want)
		}
	}
}

// TestRunContextRefBitbucketLaunchResolvesOnBitbucket: a single Bitbucket
// launch passes its own provider to the resolver.
func TestRunContextRefBitbucketLaunchResolvesOnBitbucket(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	addProxiedRepo(t, f, releasePolicy, proxiedBlock, true)
	publishPolicy(t, f, bbPolicy(t))
	kinds := fanOutKinds(t)
	_, _, _ = execute(t, "run", "--repo", proxiedRepo, "--run-id", budgetRun, "--context", bbContextRepo+"@main", "Add a feature")
	if len(*kinds) != 1 || (*kinds)[0] != "bitbucket" {
		t.Fatalf("the resolver saw kinds %v, want [bitbucket]", *kinds)
	}
}

// TestFanOutMixedProvidersReadNoContextRef: the probe of a GitHub and a
// Bitbucket member naming one context ref is refused with no ref read.
func TestFanOutMixedProvidersReadNoContextRef(t *testing.T) {
	f := changeSetFixture(t)
	addProxiedRepo(t, f, releasePolicy, proxiedBlock, true)
	publishPolicy(t, f, `{"version":9,"allow_repos":["github/acme/*","bitbucket/workspace-a/*"]}`)
	setMaxParallel(t, 5)
	kinds := fanOutKinds(t)
	_, _, err := fanOutRun(t, "--repo", "acme/app", "--repo", proxiedRepo, "--context", "acme/lib@main", "# Task: T")
	if err == nil || !strings.Contains(err.Error(), "one provider") {
		t.Fatalf("err = %v, want the one-provider refusal", err)
	}
	if len(*kinds) != 0 {
		t.Fatalf("the refused fan-out read refs as %v", *kinds)
	}
}

func TestContextRefBitbucketOtherRefusalsAreOneLine(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{400, `{"error":"request refused: proxy_off"}`}, {503, "line one\r\nforged: line\n" + strings.Repeat("x", 600)}} {
		rd, _ := bbRefProxy(t, tc.status, tc.body)
		_, err := resolveContextRef(context.Background(), "bitbucket", bbContextRepo, "main", rd)
		if err == nil || strings.ContainsAny(err.Error(), "\r\n") || strings.Contains(err.Error(), "forged") || strings.Contains(err.Error(), "allow-list-only") || !strings.Contains(err.Error(), "HTTP ") {
			t.Fatalf("HTTP %d: err = %v, want one line with the status and no body", tc.status, err)
		}
		fits(t, userErr("--context %s@main: %v", bbContextRepo, err))
	}
}

// TestFanOutContextRefBitbucketUsesTheProxy: a fan-out launch reads its
// Bitbucket context ref through the credentials service's proxy.
func TestFanOutContextRefBitbucketUsesTheProxy(t *testing.T) {
	sha := strings.Repeat("d", 40)
	var paths []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"values":[{"type":"branch","name":"main","target":{"hash":"`+sha+`"}}]}`)
	}))
	t.Cleanup(srv.Close)
	// The config takes only an https service URL, and the read's client clones
	// the default transport: trust the test server's certificate through it.
	transport := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	old := serviceReadIdentity
	serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: identityTokenFixture}, nil
	}
	t.Cleanup(func() { serviceReadIdentity = old })

	f := changeSetFixture(t)
	addProxiedRepo(t, f, releasePolicy, "credentials_service: { url: "+srv.URL+" }\n", true)
	// The second member, on the same provider (enrollLaunchRepo writes GitHub ones).
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(string(data), "repos:\n", "repos:\n  workspace-a/repo-b: { provider: bitbucket, workflows: [app] }\n", 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	publishPolicy(t, f, bbPolicy(t))
	setMaxParallel(t, 5)
	_, errOut, err := fanOutRun(t, "--repo", proxiedRepo, "--repo", "workspace-a/repo-b", "--context", bbContextRepo+"@main", "# Task: T")
	if len(paths) != 1 || !strings.HasPrefix(paths[0], "/v1/bitbucket/proxy/") || !strings.Contains(paths[0], bbContextRepo) {
		t.Fatalf("the proxy saw %v (%v %s)", paths, err, errOut)
	}
	if !strings.Contains(errOut, sha) {
		t.Errorf("the pinned commit is not printed: %q (%v)", errOut, err)
	}
}

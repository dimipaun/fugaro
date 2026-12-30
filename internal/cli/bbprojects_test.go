package cli

//fugaro:labels access

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runview"
)

// fakeProjects stands in for the person route.
type fakeProjects struct {
	asked     [][]string
	keys      map[string]string // canonical to project key; "" is "none"
	repoUUIDs map[string]string
	err       error
	uuids     map[string]string // pin answers by "<ws>/<key>"
	max       int               // when set, refuse a larger request
}

func (f *fakeProjects) PersonProjects(_ context.Context, req creds.PersonProjectsRequest) (creds.PersonProjectsAnswer, error) {
	f.asked = append(f.asked, req.Repositories)
	if f.max > 0 && len(req.Repositories)+len(req.Pins) > f.max {
		return creds.PersonProjectsAnswer{}, fmt.Errorf("%d names", len(req.Repositories)+len(req.Pins))
	}
	var a creds.PersonProjectsAnswer
	for _, r := range req.Repositories {
		if key, ok := f.keys[r]; ok {
			a.Repositories = append(a.Repositories, creds.RepositoryProject{Repository: r, Key: key, UUID: f.repoUUIDs[r]})
		}
	}
	a.Pins = f.uuids
	return a, f.err
}

func useFakeProjects(t *testing.T, f *fakeProjects) {
	t.Helper()
	was := personProjects
	personProjects = func(*localcfg.Config) (creds.PersonProjectsClient, error) { return f, nil }
	t.Cleanup(func() { personProjects = was })
}

const (
	projectCanon = "bitbucket/" + proxiedRepo
	corePolicy   = `{"version":16,"allow_repos":["bitbucket/workspace-a/core/*"]}`
)

func projectLaunch(t *testing.T, f *fakeProjects) (string, error) {
	t.Helper()
	useFakeProjects(t, f)
	lb := newLaunchBudget(t, "enforce")
	publishPolicy(t, lb, corePolicy)
	var warn bytes.Buffer
	_, spec := proxiedLaunchSpec()
	err := launchPolicyGates(context.Background(), fileEnv(t, lb.cloudFixture), mustSlug("bitbucket", proxiedRepo), spec, "app", false, false, &warn)
	return warn.String(), err
}

func TestLaunchAdmitsByProject(t *testing.T) {
	warn, err := projectLaunch(t, &fakeProjects{keys: map[string]string{projectCanon: "CORE"}})
	if err != nil || warn != "" {
		t.Fatalf("a repository of project core = %v, %q; want admitted and no note", err, warn)
	}
	for name, key := range map[string]string{"another project": "archive", "none": ""} {
		_, err := projectLaunch(t, &fakeProjects{keys: map[string]string{projectCanon: key}})
		if err == nil || !strings.Contains(err.Error(), "allow_repos") {
			t.Errorf("%s: %v, want the allow_repos refusal", name, err)
		}
	}
}

func TestLaunchProjectAskFails(t *testing.T) {
	for name, f := range map[string]*fakeProjects{
		"failed call":     {err: errors.New("boom")},
		"missing from it": {},
	} {
		warn, err := projectLaunch(t, f)
		if err != nil || strings.Count(warn, "\n") != 1 || !strings.Contains(warn, "could not be looked up") {
			t.Errorf("%s: %v, %q; want one note and no refusal", name, err, warn)
		}
	}
}

// A failed lookup leaves admission to the service, never the role.
func TestLaunchProjectAskFailsKeepsTheRole(t *testing.T) {
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	accessRunAs(t, accessOperator)
	_, spec := proxiedLaunchSpec()
	for name, tc := range map[string]struct {
		repos string
		ok    bool
	}{
		"plain scope":         {"bitbucket/workspace-a/*", true},
		"project scope alone": {"bitbucket/workspace-a/core/*", false},
	} {
		lb := newLaunchBudget(t, "enforce")
		publishPolicy(t, lb, corePolicy)
		accessRunNode(t, lb, accesslib.Grant{User: accessOperator, Role: accesslib.RoleOperator,
			Scope: accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: []string{tc.repos}}})
		var warn bytes.Buffer
		err := launchPolicyGates(context.Background(), fileEnv(t, lb.cloudFixture), mustSlug("bitbucket", proxiedRepo), spec, "app", false, false, &warn)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v (%q), want admitted %v", name, err, warn.String(), tc.ok)
		}
	}
}

func TestBBProjectsOneCallPerCommand(t *testing.T) {
	const a, b, other, gone = "bitbucket/ws/a", "bitbucket/ws/b", "bitbucket/else/c", "bitbucket/ws/gone"
	f := &fakeProjects{keys: map[string]string{a: "core", b: ""}}
	useFakeProjects(t, f)
	r := newBBProjects(&localcfg.Config{})
	r.Want([]string{"bitbucket/ws/core/*"}, a, b, other, gone, "github/ws/d")
	ctx := context.Background()
	for range 2 {
		if p, err := r.RepoProject(ctx, a); err != nil || p.Key != "core" {
			t.Fatalf("a = %+v, %v", p, err)
		}
		if p, err := r.RepoProject(ctx, b); err != nil || p.Key != "" {
			t.Fatalf("b = %+v, %v; want none", p, err)
		}
		if _, err := r.RepoProject(ctx, gone); err == nil {
			t.Fatal("an unanswered repository read as none")
		}
	}
	if len(f.asked) != 1 || !slices.Equal(f.asked[0], []string{a, b, gone}) {
		t.Fatalf("asked %v, want one call for the named workspace", f.asked)
	}
}

func TestUnadmittedHonoursProject(t *testing.T) {
	const a, b = "bitbucket/ws/a", "bitbucket/ws/b"
	p := &projectpolicy.Policy{AllowRepos: []string{"bitbucket/ws/core/*"}}
	lc := &localcfg.Config{Repos: map[string]localcfg.Repo{"ws/a": {Provider: "bitbucket"}, "ws/b": {Provider: "bitbucket"}}}
	useFakeProjects(t, &fakeProjects{keys: map[string]string{a: "core", b: "archive"}})
	got, err := policyRefusedRepos(context.Background(), newBBProjects(lc), lc, nil, p)
	if err != nil || !slices.Equal(got, []string{b}) {
		t.Fatalf("refused %v, %v; want b alone", got, err)
	}
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	got, err = policyRefusedRepos(context.Background(), newBBProjects(lc), lc, nil, p)
	if err == nil || len(got) != 0 {
		t.Fatalf("refused %v, %v; want none and the reason", got, err)
	}
}

// The default entry is withheld as "not admitted" only for a repository no
// pattern admits; a failed project lookup is its own answer.
func TestUnadmittedReposHonoursProjectPatterns(t *testing.T) {
	const a, b = "bitbucket/ws/a", "bitbucket/ws/b"
	p := &projectpolicy.Policy{AllowRepos: []string{"bitbucket/ws/core/*"}}
	lc := &localcfg.Config{
		Repos:    map[string]localcfg.Repo{"ws/a": {Provider: "bitbucket"}, "ws/b": {Provider: "bitbucket"}},
		Profiles: map[string]config.JobProfile{"default": {}},
	}
	useFakeProjects(t, &fakeProjects{keys: map[string]string{a: "core", b: "archive"}})
	got, unlooked, err := unadmittedRepos(context.Background(), newBBProjects(lc), lc, p)
	if err != nil || len(unlooked) != 0 || !slices.Equal(got, []string{b}) {
		t.Fatalf("unadmitted %v, unlooked %v, %v; want b alone", got, unlooked, err)
	}
	useFakeProjects(t, &fakeProjects{err: errors.New("boom")})
	got, unlooked, err = unadmittedRepos(context.Background(), newBBProjects(lc), lc, p)
	if err == nil || len(got) != 0 || !slices.Equal(unlooked, []string{a, b}) {
		t.Fatalf("unadmitted %v, unlooked %v, %v; want both unlooked", got, unlooked, err)
	}
}

// A repository a plain entry admits costs no read of the budget.
func TestBBProjectsWantSkipsPlainlyAdmitted(t *testing.T) {
	const only = "bitbucket/ws/zz"
	p := &projectpolicy.Policy{AllowRepos: []string{"bitbucket/ws/core/*"}}
	var listed []string
	for i := range 60 {
		listed = append(listed, fmt.Sprintf("bitbucket/ws/r%02d", i))
	}
	p.AllowRepos = append(p.AllowRepos, listed...)
	f := &fakeProjects{keys: map[string]string{only: "core"}}
	useFakeProjects(t, f)
	lc := &localcfg.Config{}
	got, err := policyRefusedRepos(context.Background(), newBBProjects(lc), lc, append(listed, only), p)
	if err != nil || len(got) != 0 {
		t.Fatalf("refused %v, %v; want none", got, err)
	}
	if len(f.asked) != 1 || !slices.Equal(f.asked[0], []string{only}) {
		t.Fatalf("asked %v, want %s alone", f.asked, only)
	}
}

// A name that is not canonical is judged by name alone and never sent.
func TestBBProjectsNeverAsksNonCanonical(t *testing.T) {
	const good = "bitbucket/ws/a"
	p := &projectpolicy.Policy{AllowRepos: []string{"bitbucket/ws/core/*"}}
	f := &fakeProjects{keys: map[string]string{good: "core"}}
	useFakeProjects(t, f)
	lc := &localcfg.Config{}
	odd := []string{"bitbucket/ws/Upper", "bitbucket/ws/*", "bitbucket/ws/a.git"}
	got, err := policyRefusedRepos(context.Background(), newBBProjects(lc), lc, append([]string{good}, odd...), p)
	if err != nil || !slices.Equal(got, odd) {
		t.Fatalf("refused %v, %v; want %v", got, err, odd)
	}
	if len(f.asked) != 1 || !slices.Equal(f.asked[0], []string{good}) {
		t.Fatalf("asked %v, want %s alone", f.asked, good)
	}
}

// A lookup that failed before the service moved is asked again after it.
func TestServiceMovesDropsFailedProjectLookups(t *testing.T) {
	const a = "bitbucket/ws/a"
	f := &fakeProjects{err: errors.New("boom")}
	useFakeProjects(t, f)
	lc := &localcfg.Config{}
	e := &initEngine{r: &initRun{o: &initOptions{}}}
	ctx := context.Background()
	if _, err := e.r.bbProjects(lc).RepoProject(ctx, a); err == nil {
		t.Fatal("want a failed lookup")
	}
	f.err, f.keys = nil, map[string]string{a: "core"}
	e.serviceMoves()
	if p, err := e.r.bbProjects(lc).RepoProject(ctx, a); err != nil || p.Key != "core" {
		t.Fatalf("after the move = %+v, %v", p, err)
	}
}

// One update shares one resolver: it asks in batches the route takes, and a
// failure is asked again only once the service has been deployed.
func TestBBProjectsUpdateResolver(t *testing.T) {
	f := &fakeProjects{err: errors.New("boom")}
	useFakeProjects(t, f)
	lc := &localcfg.Config{}
	run := &initRun{}
	r := run.bbProjects(lc)
	var repos []string
	for i := range personProjectsBatch + 1 {
		repos = append(repos, fmt.Sprintf("bitbucket/ws/r%03d", i))
	}
	r.Want([]string{"bitbucket/ws/core/*"}, repos...)
	ctx := context.Background()
	if _, err := r.RepoProject(ctx, repos[0]); err == nil || len(f.asked) != 2 {
		t.Fatalf("%v after %d calls; want both batches to fail", err, len(f.asked))
	}
	f.asked, f.err, f.keys = nil, nil, map[string]string{}
	for _, repo := range repos {
		f.keys[repo] = "core"
	}
	run.projects.retry()
	if p, err := run.bbProjects(lc).RepoProject(ctx, repos[0]); err != nil || p.Key != "core" {
		t.Fatalf("after retry = %+v, %v", p, err)
	}
	if len(f.asked) != 2 || len(f.asked[0]) != personProjectsBatch || len(f.asked[1]) != 1 {
		t.Fatalf("%d calls, want %d then 1", len(f.asked), personProjectsBatch)
	}
}

// batchProjects refuses above the service's cap, and fails the ask holding fail.
type batchProjects struct {
	fakeProjects
	fail string
}

func (f *batchProjects) PersonProjects(ctx context.Context, req creds.PersonProjectsRequest) (creds.PersonProjectsAnswer, error) {
	a, _ := f.fakeProjects.PersonProjects(ctx, req)
	if len(req.Repositories) > 256 || slices.Contains(req.Repositories, f.fail) {
		return creds.PersonProjectsAnswer{}, errors.New("boom")
	}
	return a, nil
}

func TestBBProjectsAsksInBatches(t *testing.T) {
	var repos []string
	keys := map[string]string{}
	for i := range 257 {
		r := fmt.Sprintf("bitbucket/acme/r%03d", i)
		repos, keys[r] = append(repos, r), "CORE"
	}
	// The second batch is r256 alone.
	for name, fail := range map[string]string{"all answered": "", "one batch fails": repos[256]} {
		f := &batchProjects{fakeProjects: fakeProjects{keys: keys}, fail: fail}
		was := personProjects
		personProjects = func(*localcfg.Config) (creds.PersonProjectsClient, error) { return f, nil }
		t.Cleanup(func() { personProjects = was })
		b := newBBProjects(nil)
		b.Want([]string{"bitbucket/acme/core/*"}, repos...)
		p, err := b.RepoProject(context.Background(), repos[0])
		if err != nil || p.Key != "CORE" || len(f.asked) != 2 {
			t.Errorf("%s: %+v, %v after %d asks", name, p, err, len(f.asked))
		}
		if _, err := b.RepoProject(context.Background(), repos[256]); (err != nil) != (fail != "") || len(f.asked) != 2 {
			t.Errorf("%s: the last name = %v after %d asks", name, err, len(f.asked))
		}
	}
}

// The launch asks once, though the two policy lists admit differently.
func TestBBProjectsLaunchAsksOnce(t *testing.T) {
	f := &fakeProjects{keys: map[string]string{projectCanon: "core"}}
	var names []string
	for i := range 5 {
		name := fmt.Sprintf("workspace-a/lib%d", i)
		names, f.keys["bitbucket/"+name] = append(names, name), "core"
	}
	useFakeProjects(t, f)
	lb := newLaunchBudget(t, "enforce")
	publishPolicy(t, lb, `{"version":16,"allow_repos":["bitbucket/workspace-a/*"],"bitbucket_token":{"allow_repos":["bitbucket/workspace-a/core/*"],"proxy":true}}`)
	err := launchPolicyGates(context.Background(), fileEnv(t, lb.cloudFixture), mustSlug("bitbucket", proxiedRepo), bbContextSpec(names...), "app", false, false, io.Discard)
	if err != nil || len(f.asked) != 1 || len(f.asked[0]) != 6 {
		t.Fatalf("%v; asked %v, want one call for all six", err, f.asked)
	}
}

// A listing asks once, for the policy's list and the caller's grant alike.
func TestBBProjectsListingAsksOnce(t *testing.T) {
	f := &fakeProjects{keys: map[string]string{}}
	var rows []runview.Row
	for i := range 40 {
		repo := fmt.Sprintf("ws/r%02d", i)
		f.keys["bitbucket/"+repo] = "core"
		rows = append(rows, runview.Row{Run: mustSlug("bitbucket", repo) + "/" + budgetRun, Repo: repo})
	}
	useFakeProjects(t, f)
	g := accessRowGate{ctx: context.Background(), projects: newBBProjects(&localcfg.Config{}), caller: accessOperator,
		in: accesslib.Input{AllowRepos: []string{"bitbucket/ws/*"}, Grants: []accesslib.Grant{{User: accessOperator, Role: accesslib.RoleViewer,
			Scope: accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: []string{"bitbucket/ws/core/*"}}}}}}
	kept, dropped := g.listed(rows)
	if len(kept) != 40 || dropped != 0 || len(f.asked) != 1 || len(f.asked[0]) != 40 {
		t.Fatalf("kept %d, dropped %d, asked %d times; want all 40 after one call", len(kept), dropped, len(f.asked))
	}
}

// update answers more repositories than the route reads in an hour from one
// listing, and a failed listing falls back to the route (D4750).
func TestBBProjectsUpdateSeedsFromListing(t *testing.T) {
	var repos, listed []string
	keys := map[string]string{}
	for i := range 61 {
		repo := fmt.Sprintf("bitbucket/ws/r%02d", i)
		repos, keys[repo] = append(repos, repo), "core"
		listed = append(listed, `"`+repo+`"`)
	}
	for name, status := range map[string]int{"listed": http.StatusOK, "listing failed": http.StatusServiceUnavailable} {
		calls := 0
		service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"bitbucket_projects":[{"key":"core","uuid":"{u}","repositories":[%s]}]}`, strings.Join(listed, ","))
		}))
		t.Cleanup(service.Close)
		was := appPersonCheck
		appPersonCheck = func(*localcfg.Config) (*creds.ServicePersonCheck, error) {
			return &creds.ServicePersonCheck{URL: service.URL, HTTP: service.Client(), IDToken: func(context.Context) (string, error) { return "person-token", nil }}, nil
		}
		t.Cleanup(func() { appPersonCheck = was })
		f := &fakeProjects{keys: keys}
		useFakeProjects(t, f)

		r := (&initRun{}).bbProjects(&localcfg.Config{})
		r.Want([]string{"bitbucket/ws/core/*"}, repos...)
		for _, repo := range repos {
			if p, err := r.RepoProject(context.Background(), repo); err != nil || p.Key != "core" {
				t.Fatalf("%s: %s = %+v, %v", name, repo, p, err)
			}
		}
		if want := map[bool]int{true: 0, false: 1}[status == http.StatusOK]; calls != 1 || len(f.asked) != want {
			t.Errorf("%s: %d listings and %d route asks, want 1 and %d", name, calls, len(f.asked), want)
		}
	}
}

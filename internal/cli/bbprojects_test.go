package cli

//fugaro:labels access

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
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
	corePolicy   = `{"version":9,"allow_repos":["bitbucket/workspace-a/core/*"]}`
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

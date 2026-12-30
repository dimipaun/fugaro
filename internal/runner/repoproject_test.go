package runner

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// projectRoute is a fake run route (S3 stands behind it later) that also answers
// the metadata server.
type projectRoute struct {
	status int
	answer string
	asks   int
}

// bitbucketProjectRun is a run of bitbucket acme/app in a profile job whose
// policy allows patterns.
func bitbucketProjectRun(t *testing.T, profile string, patterns []string, route *projectRoute, contexts ...string) *run {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			_, _ = io.WriteString(w, "job-id-token")
			return
		}
		route.asks++
		if req.URL.Path != creds.RunProjectsPath || req.Header.Get("Authorization") != "Bearer job-id-token" ||
			req.Header.Get(gateway.HeaderRunIdentity) == "" || req.Header.Get(gateway.HeaderRunJob) == "" {
			t.Errorf("the ask is %s with headers %v", req.URL.Path, req.Header)
		}
		if route.status != 0 {
			w.WriteHeader(route.status)
		}
		_, _ = io.WriteString(w, route.answer)
	}))
	t.Cleanup(srv.Close)
	spec := &task.Spec{Version: 1, RunID: "20260926-221530-abcd", Repo: "acme/app", Ref: "main",
		Workflow: identityWorkflow, Task: "Add a feature", ContextRepos: contexts}
	p := policyOf(map[string]config.JobShape{projectpolicy.DefaultJobShapeName: {}, "big": {}})
	p.AllowRepos = patterns
	r := identityRun(t, gcp.ProfileJobName(profile, config.DefaultCatalogEntry),
		identitySlug(t, "bitbucket", "acme/app"), spec, p, true)
	r.d.Env = []string{
		providers.EnvCredentialsServiceURL + "=" + srv.URL,
		metadataHostEnv + "=" + strings.TrimPrefix(srv.URL, "http://"),
	}
	r.ident.tok = pushIdentity(t)
	return r
}

const (
	inCore    = `{"repositories":[{"repository":"bitbucket/acme/app","key":"CORE","uuid":"{u}"}]}`
	inArchive = `{"repositories":[{"repository":"bitbucket/acme/app","key":"ARCHIVE","uuid":"{a}"}]}`
	inNone    = `{"repositories":[{"repository":"bitbucket/acme/app"}]}`
)

var corePattern = []string{"bitbucket/acme/core/*"}

func TestRunnerAdmitsByProject(t *testing.T) {
	route := &projectRoute{answer: inCore}
	r := bitbucketProjectRun(t, projectpolicy.DefaultJobShapeName, corePattern, route)
	// The token block takes the same held answer: one ask for both checks.
	r.projPolicy.policy.BitbucketToken = &projectpolicy.BitbucketToken{AllowRepos: corePattern, Proxy: true}
	if err := r.admissionCheck(context.Background()); err != nil {
		t.Fatalf("a repository of the named project was refused: %v", err)
	}
	if !r.proxied || route.asks != 1 {
		t.Errorf("proxied = %v, asks = %d, want true and 1", r.proxied, route.asks)
	}
	for _, answer := range []string{inArchive, inNone} {
		r := bitbucketProjectRun(t, projectpolicy.DefaultJobShapeName, corePattern, &projectRoute{answer: answer})
		if err := r.admissionCheck(context.Background()); err == nil || !strings.Contains(err.Error(), "allow") {
			t.Errorf("answer %s: err = %v, want the allow-list refusal", answer, err)
		}
	}
}

func TestRunnerProfileAdmitsByProject(t *testing.T) {
	// The context repository's workspace is the only one a pattern names: it is
	// still asked for, and the plain pattern admits the run's own.
	route := &projectRoute{answer: inNone}
	r := bitbucketProjectRun(t, "big", []string{"bitbucket/acme/app", "bitbucket/other/core/*"}, route, "other/lib")
	if err := r.admissionCheck(context.Background()); err != nil || route.asks != 1 {
		t.Fatalf("err = %v, asks = %d, want nil and 1", err, route.asks)
	}
	r = bitbucketProjectRun(t, "big", corePattern, &projectRoute{answer: inCore})
	if err := r.admissionCheck(context.Background()); err != nil {
		t.Fatalf("a profile job's repository of the named project was refused: %v", err)
	}
}

func TestRunnerProjectAskFailsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		route *projectRoute
		edit  func(*run)
		want  string
	}{
		"refused":     {&projectRoute{status: http.StatusForbidden, answer: "{}"}, nil, "answered 403"},
		"not JSON":    {&projectRoute{answer: "no"}, nil, "not one"},
		"left out":    {&projectRoute{answer: "{}"}, nil, "did not answer which Bitbucket project bitbucket/acme/app"},
		"no service":  {&projectRoute{}, func(r *run) { r.d.Env = []string{} }, providers.EnvCredentialsServiceURL},
		"no identity": {&projectRoute{}, func(r *run) { r.ident.tok = nil }, "no identity token"},
	} {
		t.Run(name, func(t *testing.T) {
			r := bitbucketProjectRun(t, projectpolicy.DefaultJobShapeName, corePattern, tc.route)
			if tc.edit != nil {
				tc.edit(r)
			}
			err := r.admissionCheck(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "\n") {
				t.Fatalf("err = %v, want one line naming %q", err, tc.want)
			}
		})
	}
}

func TestRunnerNoAskWithoutProjectPattern(t *testing.T) {
	for _, patterns := range [][]string{{"bitbucket/acme/*"}, {"bitbucket/acme/app", "bitbucket/other/core/*"}} {
		route := &projectRoute{status: http.StatusInternalServerError}
		r := bitbucketProjectRun(t, projectpolicy.DefaultJobShapeName, patterns, route)
		if err := r.admissionCheck(context.Background()); err != nil {
			t.Fatalf("%v: %v", patterns, err)
		}
		if route.asks != 0 || r.projects != nil {
			t.Errorf("%v: asks = %d, resolver = %v, want none", patterns, route.asks, r.projects)
		}
	}
}

// A nested repository of a workspace a project pattern names is the service's to
// decide, with or without an answer held.
func TestNestedProjectRepoLeftToService(t *testing.T) {
	r, repo := nestedRun(t, map[string]string{"lib": "../lib.git"}, corePattern)
	ctx := context.Background()
	if err := r.routeLFSEndpoint(ctx); err != nil {
		t.Fatalf("the LFS endpoint: %v", err)
	}
	nestedCheckoutOut(t, repo)
	if err := r.routeNestedFetches(ctx); err != nil {
		t.Fatalf("the submodule was refused locally: %v", err)
	}
	r, repo = nestedRun(t, map[string]string{"lib": "../../other/lib.git"}, corePattern)
	nestedCheckoutOut(t, repo)
	if err := r.routeNestedFetches(ctx); err == nil {
		t.Fatal("a submodule of a workspace no project pattern names was routed")
	}
}

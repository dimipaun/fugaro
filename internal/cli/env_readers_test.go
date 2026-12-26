package cli

//fugaro:labels orchestrator,image

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// exportedGitKeys puts a value in every variable a provider once read its git
// credential from: a reader that still looks there would open a provider.
func exportedGitKeys(t *testing.T) {
	t.Helper()
	for _, k := range []string{providers.EnvBitbucketToken, providers.EnvGitHubAppKey, providers.EnvGitHubAppKeyFile} {
		t.Setenv(k, "placeholder")
	}
}

func TestEnvReadersIgnoreExportedKeys(t *testing.T) {
	exportedGitKeys(t)
	t.Setenv(providers.EnvGitHubAppID, "12345")
	lc := &localcfg.Config{Name: "aurora", Repos: map[string]localcfg.Repo{}}

	var seen [][]string
	seam := func(env []string, _ func(string)) (string, gitprov.Opener, error) {
		seen = append(seen, env)
		return "", func(context.Context, string, string) (gitprov.Provider, []string, error) {
			t.Error("a provider was opened with no credentials service")
			return nil, nil, nil
		}, nil
	}
	open := serviceRepoOpener(lc, seam, surveyRead, func(string) {})
	for _, kind := range []string{gitprov.KindGitHub, gitprov.KindBitbucket} {
		if _, _, err := open(context.Background(), kind, "acme/app"); err == nil ||
			!strings.Contains(err.Error(), "credentials service does not serve") {
			t.Errorf("%s: error = %v, want the service refusal", kind, err)
		}
	}
}

// orchestratorServiceStandIn answers as the service does for the orchestrator
// class (G6a): the GitHub read mint on the daemon's own identity, GitHub's API
// with the minted token and no checks, and the Bitbucket proxy for one pull
// request only.
func orchestratorServiceStandIn(t *testing.T, identity string) *httptest.Server {
	t.Helper()
	const minted = "minted-read-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/v1/github/read-token":
			if auth != "Bearer "+identity {
				http.Error(w, `{"error":"unverified"}`, http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"token":"` + minted + `","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","repository":"acme/app"}`))
		case r.URL.Path == "/api/repos/acme/app/pulls/3":
			if auth != "Bearer "+minted {
				http.Error(w, "{}", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"number":3,"state":"open","title":"t","head":{"ref":"b","sha":"` + strings.Repeat("a", 40) + `"},"base":{"ref":"main"}}`))
		case strings.HasPrefix(r.URL.Path, "/api/"):
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
		case r.URL.Path == "/v1/bitbucket/proxy/2.0/repositories/acme/app/pullrequests/3" && r.Method == http.MethodGet:
			if auth != "Bearer "+identity {
				http.Error(w, "{}", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"id":3,"state":"OPEN","title":"t","source":{"branch":{"name":"b"},"commit":{"hash":"` + strings.Repeat("a", 40) + `"}},"destination":{"branch":{"name":"main"}}}`))
		default:
			http.Error(w, `{"error":"request_refused","class":"call_not_allowed"}`, http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTriageReadsAsTheOrchestrator(t *testing.T) {
	exportedGitKeys(t)
	withLabelIdentity(t)
	srv := orchestratorServiceStandIn(t, labelIdentity)
	prev := serviceReadGitHubAPIURL
	serviceReadGitHubAPIURL = srv.URL + "/api"
	t.Cleanup(func() { serviceReadGitHubAPIURL = prev })
	elsewhere := forgeElsewhere(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	d.lc.CredentialsService = &localcfg.CredentialsService{URL: srv.URL}
	open := orchestratorTriageOpener(d)
	t.Cleanup(func() {
		if *elsewhere != 0 {
			t.Errorf("the environment's forge root received %d calls", *elsewhere)
		}
	})
	ctx := context.Background()

	for _, kind := range []string{gitprov.KindGitHub, gitprov.KindBitbucket} {
		p, _, err := open(ctx, kind, labelRepo)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		pr, err := p.PullRequest(ctx, 3)
		if err != nil || pr.Number != 3 || pr.State != gitprov.PROpen {
			t.Fatalf("%s: pull request = %+v, %v", kind, pr, err)
		}
		// The read set has no checks: triage reads CI as unknown, not as a failed read.
		if _, err := p.Checks(ctx, 3, pr.HeadSHA); err == nil {
			t.Errorf("%s: checks were read, want them unavailable to the orchestrator", kind)
		}
		// Outside pr_read the service refuses, and the read says so.
		if bp, ok := p.(interface {
			Contents(context.Context, string, string) ([]byte, error)
		}); ok && kind == gitprov.KindBitbucket {
			if _, err := bp.Contents(ctx, "fugaro.yaml", pr.HeadSHA); err == nil {
				t.Error("a file read outside pr_read succeeded")
			}
		}
	}
}

// forgeElsewhere sets the environment's forge root to a host that must never
// be called, and counts the calls it gets.
func forgeElsewhere(t *testing.T) *int {
	t.Helper()
	n := new(int)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { *n++ }))
	t.Cleanup(other.Close)
	t.Setenv(providers.EnvGitHubAPIURL, other.URL)
	return n
}

func TestServiceOpenersIgnoreTheEnvironmentsForgeRoot(t *testing.T) {
	clearAgentMarkers(t)
	setReviewReadIdentity(t)
	srv := orchestratorServiceStandIn(t, reviewHeadPersonToken)
	prev := serviceReadGitHubAPIURL
	serviceReadGitHubAPIURL = srv.URL + "/api"
	t.Cleanup(func() { serviceReadGitHubAPIURL = prev })
	prevURL := repoServiceURL
	repoServiceURL = func(*localcfg.Config, string) string { return srv.URL }
	t.Cleanup(func() { repoServiceURL = prevURL })
	t.Setenv(providers.EnvGitHubAppID, "12345")

	const repo = "acme/app"
	lc := &localcfg.Config{Name: "aurora", Repos: map[string]localcfg.Repo{}}
	for name, open := range map[string]func(*testing.T) (gitprov.Provider, error){
		"survey": func(t *testing.T) (gitprov.Provider, error) {
			p, _, err := serviceRepoOpener(lc, OpenProvider, surveyRead, func(string) {})(t.Context(), gitprov.KindGitHub, repo)
			return p, err
		},
		"lift": func(t *testing.T) (gitprov.Provider, error) {
			p, _, err := liftOpener(t.Context(), rereadEngine(t), lc)(t.Context(), gitprov.KindGitHub, repo)
			return p, err
		},
		"catalog guard": func(t *testing.T) (gitprov.Provider, error) {
			e := rereadEngine(t)
			e.lc = lc
			o, err := (&catalogGuard{e: e}).openRepo(t.Context(), repo, gitprov.KindGitHub)
			if err != nil {
				return nil, err
			}
			p, _, err := o(t.Context(), gitprov.KindGitHub, repo)
			return p, err
		},
		"followups": func(t *testing.T) (gitprov.Provider, error) {
			return followUpsProvider(t.Context(), &cloudEnv{lc: lc}, repo, gitprov.KindGitHub, io.Discard, true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			elsewhere := forgeElsewhere(t)
			p, err := open(t)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.PullRequest(t.Context(), 3); err != nil {
				t.Errorf("the read did not reach the service's forge root: %v", err)
			}
			if *elsewhere != 0 {
				t.Errorf("the environment's forge root received %d calls, want none", *elsewhere)
			}
		})
	}
}

package cli

//fugaro:labels catalog

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func catalogReadRefusingSecrets(t *testing.T) {
	t.Helper()
	was := readSecretValue
	readSecretValue = func(context.Context, *localcfg.Config, string) ([]byte, error) {
		t.Error("a repository read reached Secret Manager")
		return nil, errors.New("no secret may be read")
	}
	t.Cleanup(func() { readSecretValue = was })
}

func TestCatalogReadReadsNoSecret(t *testing.T) {
	catalogClearProviderEnv(t)
	catalogReadRefusingSecrets(t)
	lc, rs := catalogProviderEnvBitbucketRig(t)
	var notice bytes.Buffer
	env, hint, err := catalogProviderEnv(t.Context(), &notice, lc, rs, true, os.Getenv, true, nil)
	if err != nil || hint != "" || notice.Len() != 0 {
		t.Fatalf("err %v, hint %q, notice %q: a Bitbucket read has nothing to read", err, hint, notice.String())
	}
	if _, ok := envHas(env, providers.EnvBitbucketToken); ok {
		t.Errorf("%s was set", providers.EnvBitbucketToken)
	}
	lc, rs = catalogProviderEnvServedRig(t)
	if _, _, err := catalogProviderEnv(t.Context(), &notice, lc, rs, true, os.Getenv, true, nil); err != nil || notice.Len() != 0 {
		t.Fatalf("err %v, notice %q: a served GitHub read has nothing to read", err, notice.String())
	}
}

func TestCatalogReadGitHubUnservedReadsNoKey(t *testing.T) {
	catalogClearProviderEnv(t)
	catalogReadRefusingSecrets(t)
	t.Setenv(providers.EnvGitHubAppKey, catalogAppKeyPlaceholder)
	t.Setenv("CLAUDECODE", "1")
	lc, rs := catalogProviderEnvRig(t)
	env, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, true, os.Getenv, true, nil)
	if err == nil || env != nil {
		t.Fatalf("an unserved GitHub repository answered an environment (%v): an exported key is no way in", err)
	}
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), " doctor") || strings.Contains(err.Error(), "\n") {
		t.Errorf("exit %d: want one user-error line naming doctor: %v", ExitCode(err), err)
	}
}

func TestCatalogReadBitbucketThroughService(t *testing.T) {
	catalogClearProviderEnv(t)
	catalogReadRefusingSecrets(t)
	setReviewReadIdentity(t)
	var mu sync.Mutex
	var paths []string
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths, auth = append(paths, r.URL.Path), r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = w.Write([]byte("name: x\n"))
	}))
	t.Cleanup(srv.Close)
	lc, rs := catalogProviderEnvBitbucketRig(t)
	lc.CredentialsService = &localcfg.CredentialsService{URL: srv.URL}
	t.Setenv(providers.EnvBitbucketToken, catalogTokenPlaceholder)
	env, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, true, os.Getenv, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	open, err := openRepoProvider(openCatalogProvider, env, repoServiceURL(lc, rs.Name), catalogDockerfileRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := open(t.Context(), gitprov.KindBitbucket, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.(gitprov.ContentsReader).Contents(t.Context(), "fugaro.yaml", strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) == 0 || !strings.HasPrefix(paths[0], "/v1/bitbucket/proxy/2.0/repositories/acme/app/") {
		t.Errorf("paths %v: want the service's Bitbucket proxy", paths)
	}
	if auth != "Bearer "+reviewHeadPersonToken {
		t.Error("the call does not carry the caller's own identity token, or carries another")
	}
}

func TestCatalogReadServiceDownOneLine(t *testing.T) {
	catalogClearProviderEnv(t)
	setReviewReadIdentity(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	lc, rs := catalogProviderEnvBitbucketRig(t)
	lc.CredentialsService = &localcfg.CredentialsService{URL: url}
	env, _, _ := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, true, os.Getenv, true, nil)
	open, err := openRepoProvider(openCatalogProvider, env, repoServiceURL(lc, rs.Name), catalogDockerfileRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := open(t.Context(), gitprov.KindBitbucket, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.(gitprov.ContentsReader).Contents(t.Context(), "fugaro.yaml", strings.Repeat("a", 40))
	if err == nil || !strings.Contains(err.Error(), " doctor") || strings.Contains(err.Error(), "\n") {
		t.Errorf("want one line naming doctor: %v", err)
	}
}

func TestCatalogReadGitHubServiceDownOneLine(t *testing.T) {
	catalogClearProviderEnv(t)
	setReviewReadIdentity(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	lc, rs := catalogProviderEnvServedRig(t)
	lc.CredentialsService = &localcfg.CredentialsService{URL: url}
	env, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, true, os.Getenv, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := &catalogServiceRecordingProvider{Provider: &fake.Provider{Repo: "acme/app"}}
	seam := func([]string, func(string)) (string, gitprov.Opener, error) {
		return gitprov.KindGitHub, func(context.Context, string, string) (gitprov.Provider, []string, error) { return rec, nil, nil }, nil
	}
	open, err := openRepoProvider(seam, env, repoServiceURL(lc, rs.Name), catalogDockerfileRead, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := open(t.Context(), gitprov.KindGitHub, "acme/app"); err != nil {
		t.Fatal(err)
	}
	_, _, err = rec.src.Token(t.Context(), 0)
	if err == nil || !strings.Contains(err.Error(), "fugaro doctor") || strings.Contains(err.Error(), "\n") {
		t.Errorf("want one line naming fugaro doctor: %v", err)
	}
}

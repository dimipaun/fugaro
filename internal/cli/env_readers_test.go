package cli

//fugaro:labels orchestrator image

import (
	"context"
	"strings"
	"testing"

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

func TestTriageReadsAsTheOrchestrator(t *testing.T) {
	exportedGitKeys(t)
	withLabelIdentity(t)
	f := newLabelFixture(t)
	d, _ := f.daemon(t)

	var got string
	prev := openBitbucketRead
	openBitbucketRead = func(url, owner, name string, identity func(context.Context) (string, error)) (gitprov.Provider, error) {
		if _, err := identity(context.Background()); err != nil {
			t.Errorf("the orchestrator identity did not mint: %v", err)
		}
		got = url + " " + owner + "/" + name
		return nil, nil
	}
	t.Cleanup(func() { openBitbucketRead = prev })

	open := orchestratorTriageOpener(d)
	if _, _, err := open(context.Background(), gitprov.KindBitbucket, "acme/app"); err != nil {
		t.Fatal(err)
	}
	if id := orchestratorIdentityOf(d.lc); got != id.url+" acme/app" {
		t.Errorf("read through %q, want the orchestrator's service %q", got, id.url)
	}
}

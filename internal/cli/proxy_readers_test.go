package cli

//fugaro:labels doctor,secrets

import (
	"context"
	"os"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func proxyKeyConfig(proxy bool) *localcfg.Config {
	return &localcfg.Config{
		Repos: map[string]localcfg.Repo{"workspace-a/repo-a": {Provider: "bitbucket"}},
		ProjectSecrets: map[string]config.ProjectSecret{
			config.BitbucketSecret: {Proxy: &proxy},
		},
	}
}

func TestDoctorReadsNoProxyKey(t *testing.T) {
	for _, proxy := range []bool{true, false} {
		lc := proxyKeyConfig(proxy)
		if ok, err := bitbucketAdmits(context.Background(), nil, lc, nil, "workspace-a/repo-a"); err != nil || !ok {
			t.Errorf("proxy=%t: repository not admitted, want admitted whatever the key says", proxy)
		}
		if got, _ := proxiedBitbucketRepos(context.Background(), nil, lc, nil); len(got) != 1 {
			t.Errorf("proxy=%t: admitted repositories = %v, want one", proxy, got)
		}
	}
	lc := proxyKeyConfig(true)
	e := lc.ProjectSecrets[config.BitbucketSecret]
	e.AllowDataTo = []string{"workspace-b/*"}
	lc.ProjectSecrets[config.BitbucketSecret] = e
	if ok, _ := bitbucketAdmits(context.Background(), nil, lc, nil, "workspace-a/repo-a"); ok {
		t.Error("a written allow list must still narrow admission")
	}
}

func TestSecretsRmReadsNoProxyKey(t *testing.T) {
	secretsFixture(t)
	projectSecretFixture(t, "project_secrets:\n  bitbucket-token: { allow_data_to: [\"acme/app\"], proxy: false }\n")
	data, err := os.ReadFile(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	if got := secretsEntryFields(data, secretsBlockProject, config.BitbucketSecret); got != "allow_data_to=acme/app" {
		t.Errorf("fields = %q, want the allow list alone", got)
	}
}

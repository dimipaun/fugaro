package infra

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

// appKey is the App key's contract in one place: the logical name the
// platform holds it under and the variable a job mounts it as.
var (
	appKeyLogical = config.GitHubAppKeySecret
	appKeyEnv     = config.ReservedSecrets[config.GitHubAppKeySecret]
)

// credentialsService is the opt-in the tests here turn on: what an
// installation's outputs carry once fugaro update's credentials stage has run
// (internal/infra.CredentialsService, D146).
func credentialsService() *CredentialsService {
	return &CredentialsService{Name: "fugaro-credentials", Region: "us-east5", Account: credentialsServiceAccount}
}

// credentialsServiceAccount is the email of the account above, as the
// installation's outputs carry it (the service's own account, D2074): it is
// the member a repository root grants each mounted workflow secret to, so a
// fixture without one plans no such grant at all.
const credentialsServiceAccount = "fugaro-credentials@proj-1234.iam.gserviceaccount.com"

// serviceHoldsTheAppKey is C2.2's release, in one line: the name joins
// config.ServiceHeldSecretNames and every drop written for it turns on at once
// (readiness.go's mount drop, Addesses()'s mirror, modules/workflow/sa.tf's
// accessor and mount rules, which hold their literals to that list). It is a
// package var, so a test can put the tree in the state that release will, and
// put it back.
func serviceHoldsTheAppKey(t *testing.T) {
	t.Helper()
	prev := config.ServiceHeldSecretNames
	config.ServiceHeldSecretNames = []string{config.GitHubAppKeySecret}
	t.Cleanup(func() { config.ServiceHeldSecretNames = prev })
}

// seedRepoReady stores the fixture's secrets and image, so that nothing but
// the secrets under test can hold the job back -- the harness
// TestReadinessOptionalAnthropicKey uses, without the optional-key exception.
func seedRepoReady(t *testing.T, f *cloud, spec RepoSpec, skip ...string) {
	t.Helper()
	f.gcs.AddBucket(spec.Installation.RunsBucket, testProjectNumber, managed)
	for logical, id := range spec.Secrets {
		if slices.Contains(skip, logical) {
			continue
		}
		f.sm.Seed(id, with(managed, gcp.LabelRepo, spec.Label, gcp.LabelSecret, logical), []byte("v"))
	}
	web := spec.Workflows["web"]
	f.ar.AddRepository("proj-1234", "us-east5", spec.Registry.RepositoryID, with(managed, gcp.LabelRepo, spec.Label))
	f.ar.SetTag("proj-1234", "us-east5", spec.Registry.RepositoryID,
		strings.TrimSuffix(strings.TrimPrefix(web.Image, spec.RegistryPath+"/"), ":latest"), "latest")
}

// TestReadinessPlansAServedJobWithNoAppKeyVersion: the App key is the
// service's (G20), so a job it serves is planned when the container holds no
// version, as `fugaro secrets set github-app-key` writes the bundle only.
func TestReadinessPlansAServedJobWithNoAppKeyVersion(t *testing.T) {
	f := newCloud(t)
	spec := repoRootFixtureSpec(t, "repo_root_credentials")
	if _, ok := spec.Secrets[config.GitHubAppKeySecret]; !ok {
		t.Fatalf("the spec holds no %s container (%v): the test would be vacuous", config.GitHubAppKeySecret, spec.Secrets)
	}
	seedRepoReady(t, f, spec, config.GitHubAppKeySecret)
	_, ex, err := DiscoverRepo(context.Background(), f.c, spec)
	if err != nil {
		t.Fatal(err)
	}
	got, missing, err := Readiness(context.Background(), f.c, spec, ex, false, "update")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range missing {
		if m.Kind != MissingImage {
			t.Errorf("missing %v: a served job waits on no App key version", m)
		}
	}
	if _, mounted := got.Workflows["web"].SecretEnv["FUGARO_GITHUB_APP_PRIVATE_KEY"]; mounted {
		t.Errorf("the served job still mounts the App key: %v", got.Workflows["web"].SecretEnv)
	}
}

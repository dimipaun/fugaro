package cli

//fugaro:labels catalog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// catalogBuildAppID is the App ID the catalog fixtures' local config records
// for acme/app. It is not a secret: it is the number on the App's settings
// page.
const catalogBuildAppID = "12345"

// catalogEnvOnlyAppID is the App ID a test exports instead, different from the
// configured one, so a test can tell which of the two a build used.
const catalogEnvOnlyAppID = "67890"

// catalogAppKeyPlaceholder is a key an operator's own environment holds: an
// obvious placeholder, since the point of every test using it is that nothing
// reads or parses it.
const catalogAppKeyPlaceholder = "not-a-real-key"

// catalogTokenPlaceholder is the value the Bitbucket fixtures' bitbucket-token
// secret holds. An obvious placeholder, because every test using it asserts
// that the value reaches the provider's environment and nowhere else: a test
// that leaks it has to be readable as a leak.
const catalogTokenPlaceholder = "catalog-token-placeholder"

// catalogServiceURLPlaceholder is the address the served fixtures' local config
// publishes for its credentials service. An .invalid name, as every stand-in
// address in this tree is: nothing reaches it, and where a test needs the mint
// answered a loopback stand-in replaces it.
const catalogServiceURLPlaceholder = "https://creds.example.invalid"

// catalogProviderEnvRig is the state catalogProviderEnv is called with: the
// spec of a GitHub repository whose App ID the local config supplied and
// infra.Repo carried (the field the environment is built from). The caller says
// whether the build reads that repository at all -- a Dockerfile source does,
// and so does an entry built outside its own checkout (D3811); an entry written
// in the project's own state in its own checkout reads nothing.
func catalogProviderEnvRig(t *testing.T) (*localcfg.Config, infra.RepoSpec) {
	t.Helper()
	lc := &localcfg.Config{
		Name: "aurora", GCPProject: "proj-1234",
		Repos: map[string]localcfg.Repo{"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: catalogBuildAppID}},
	}
	rs := infra.RepoSpec{
		Name: "acme/app", Slug: mustSlug(gitprov.KindGitHub, "acme/app"), Provider: gitprov.KindGitHub,
		GitHubAppID:              catalogBuildAppID,
		BuildServiceAccountEmail: "fugaro-build-" + mustSlug(gitprov.KindGitHub, "acme/app") + "@proj-1234.iam.gserviceaccount.com",
	}
	return lc, rs
}

// catalogProviderEnvBitbucketRig is catalogProviderEnvRig for a Bitbucket
// repository: the same repository, with the provider that has no App and no key
// and whose credential is the project's bitbucket-token secret instead.
func catalogProviderEnvBitbucketRig(t *testing.T) (*localcfg.Config, infra.RepoSpec) {
	t.Helper()
	lc, rs := catalogProviderEnvRig(t)
	rs.Provider = gitprov.KindBitbucket
	rs.Slug = mustSlug(gitprov.KindBitbucket, "acme/app")
	rs.GitHubAppID = ""
	rs.BuildServiceAccountEmail = "fugaro-build-" + rs.Slug + "@proj-1234.iam.gserviceaccount.com"
	return lc, rs
}

// catalogProviderEnvServedRig is catalogProviderEnvRig for an installation whose
// credentials service serves acme/app: the address the installation publishes,
// and the record of that root's apply saying the service serves it
// (appliedBuildMountsServed). It is the state the pre-tag rehearsal runs in on a
// machine whose installation has the service on, which is the state an agent's
// session has to build in.
func catalogProviderEnvServedRig(t *testing.T) (*localcfg.Config, infra.RepoSpec) {
	t.Helper()
	lc, rs := catalogProviderEnvRig(t)
	lc.CredentialsService = &localcfg.CredentialsService{URL: catalogServiceURLPlaceholder}
	return lc, rs
}

// catalogClearProviderEnv unsets the variables providers.FromEnv reads for
// GitHub, so a test's own environment cannot answer for the fixture. The
// Setenv registers the restore and the Unsetenv removes the variable now, so
// the process environment holds neither a value nor an empty one: an empty
// entry would make envValue find the wrong copy of a variable this code
// appends its own value to.
func catalogClearProviderEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{providers.EnvGitHubAppID, providers.EnvGitHubAppKey, providers.EnvGitHubAppKeyFile, providers.EnvBitbucketToken, providers.EnvCredentialsServiceURL} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}

// catalogStubKeyRead replaces the App key's secret-ID resolution and the read
// itself, counting each, and answers the key the test gives (copied, because
// the caller clears the bytes it is handed). It is the fake secret reader
// every key case runs against: nothing in these tests reaches Secret Manager.
func catalogStubKeyRead(t *testing.T, pem []byte, err error) (resolves, reads *int) {
	t.Helper()
	resolves, reads = new(int), new(int)
	wasRead := readSecretValue
	readSecretValue = func(context.Context, *localcfg.Config, string) ([]byte, error) {
		*reads++
		return append([]byte(nil), pem...), err
	}
	t.Cleanup(func() { readSecretValue = wasRead })
	return resolves, reads
}

// TestCatalogGitHubAppIDFromTheConfigOrTheEnvironment: the App ID a catalog
// build is named with comes from the repository's own field in the local
// config, and only from FUGARO_GITHUB_APP_ID when the config holds none
// (issue #1701). With both set and different the configured one wins: a shell
// that exports another App's ID must not point this build, and the Cloud Build
// clone it submits, at an App this repository was not onboarded with.
func TestCatalogGitHubAppIDFromTheConfigOrTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, configured, exported, want string
	}{
		{"the config holds it", catalogBuildAppID, "", catalogBuildAppID},
		{"only the environment holds it", "", catalogEnvOnlyAppID, catalogEnvOnlyAppID},
		{"the config wins over a different environment ID", catalogBuildAppID, catalogEnvOnlyAppID, catalogBuildAppID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234"}
			if tc.configured != "" {
				lc.Repos = map[string]localcfg.Repo{"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: tc.configured}}
			}
			getenv := func(k string) string {
				if k == providers.EnvGitHubAppID {
					return tc.exported
				}
				return ""
			}
			got, err := repoGitHubAppID(lc, "acme/app", getenv)
			if err != nil {
				t.Fatalf("%v", err)
			}
			if got != tc.want {
				t.Errorf("the App ID is %q, want %q", got, tc.want)
			}
		})
	}

	// Neither source: the refusal names both, because they are the two ways
	// this ID ever gets here, and the command that writes the first -- and
	// neither is a flag this command takes.
	_, err := repoGitHubAppID(&localcfg.Config{Name: "aurora", GCPProject: "proj-1234"}, "acme/app", func(string) string { return "" })
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v: no App ID anywhere is a user error", ExitCode(err), err)
	}
	for _, want := range []string{"repos.acme/app.github_app_id", "update --github-app-id", providers.EnvGitHubAppID} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}
}

// TestCatalogTargetOpensTheGitHubProvider: an entry whose repository is
// GitHub's is read through a provider that opens, which is what `fugaro image
// build <entry>` does from anywhere the entry's repository is not the
// directory's checkout (D3811). The App ID that opens it is the assignment's
// own field -- what the project's config records for the repository, and the
// same field the submitted build's spec clones with -- so the number the read
// mints as and the number the clone runs as cannot differ. Left out of the
// target's repository spec, every GitHub entry's read stopped at the provider
// open, on "FUGARO_GITHUB_APP_ID is not set", however well the project knew
// the ID (the review of #5078).
func TestCatalogTargetOpensTheGitHubProvider(t *testing.T) {
	catalogClearProviderEnv(t)
	lc, _ := catalogProviderEnvRig(t)
	lc.CredentialsService = &localcfg.CredentialsService{URL: "https://creds.example"}
	tgt := catalogTarget{spec: infra.CatalogCheckRepoSpec{
		Repo: "acme/app", Slug: mustSlug(gitprov.KindGitHub, "acme/app"),
		Provider:    gitprov.KindGitHub,
		GitHubAppID: lc.Repos["acme/app"].GitHubAppID,
	}}
	catalogStubKeyRead(t, []byte(appKey(t)), nil)
	env, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, tgt.repoSpec(), true, os.Getenv, true, nil)
	if err != nil {
		t.Fatalf("building the environment a GitHub entry's read is opened with: %v", err)
	}
	if got := envValue(env, providers.EnvGitHubAppID); got != catalogBuildAppID {
		t.Fatalf("%s = %q in the environment the provider is opened with, want the App ID the project records for the entry's repository (%s)", providers.EnvGitHubAppID, got, catalogBuildAppID)
	}
	opener, err := openRepoProvider(openCatalogProvider, env, repoServiceURL(lc, tgt.spec.Repo), catalogDockerfileRead, func(string) {})
	if err != nil {
		t.Fatalf("opening the provider for the entry's repository: %v", err)
	}
	if _, _, err := opener(t.Context(), tgt.spec.Provider, tgt.spec.Repo); err != nil {
		t.Errorf("the entry's own repository does not open: %v", err)
	}
}

// TestCatalogProviderEnv: the environment a catalog build hands OpenProvider
// carries the repository's App ID and the service's address, and reads no key.
func TestCatalogProviderEnv(t *testing.T) {
	t.Run("an all-inline catalog reads nothing", func(t *testing.T) {
		catalogClearProviderEnv(t)
		lc, rs := catalogProviderEnvRig(t)
		resolves, reads := catalogStubKeyRead(t, appKey(t), nil)
		env, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, false, os.Getenv, true, nil)
		if err != nil {
			t.Fatalf("%v", err)
		}
		if _, ok := envHas(env, providers.EnvGitHubAppID); ok {
			t.Errorf("%s was set for a catalog that opens no provider", providers.EnvGitHubAppID)
		}
		if *resolves != 0 || *reads != 0 {
			t.Errorf("the key was read (%d resolutions, %d reads)", *resolves, *reads)
		}
	})

	// A Bitbucket repository has no App and no App key: the App ID is never
	// set for it, whatever its entries are.
	t.Run("a bitbucket repository sets no App ID", func(t *testing.T) {
		catalogClearProviderEnv(t)
		lc, rs := catalogProviderEnvBitbucketRig(t)
		resolves, _ := catalogStubKeyRead(t, appKey(t), nil)
		env, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, true, os.Getenv, true, nil)
		if err != nil {
			t.Fatalf("%v", err)
		}
		if _, ok := envHas(env, providers.EnvGitHubAppID); ok {
			t.Errorf("%s was set for a Bitbucket repository", providers.EnvGitHubAppID)
		}
		if *resolves != 0 {
			t.Errorf("the App key's secret was resolved %d times for a Bitbucket repository", *resolves)
		}
	})

	// An installation whose credentials service is on: providers.FromEnv opens
	// the github provider keyless and reads no key at all — not even one the
	// environment holds (C2.2, D145) — so the secret below is one this
	// command's own provider would never use, and announcing a read of it would
	// describe a read this build does not make on a build that never reads a
	// GitHub App key. The ID stays: the keyless provider is constructed with it.
	t.Run("the credentials service holds the key, so nothing is read", func(t *testing.T) {
		catalogClearProviderEnv(t)
		lc, rs := catalogProviderEnvRig(t)
		t.Setenv(providers.EnvCredentialsServiceURL, "https://creds.example.invalid/")
		resolves, reads := catalogStubKeyRead(t, nil, errors.New("Secret Manager must not be read"))
		var notice bytes.Buffer
		env, _, err := catalogProviderEnv(t.Context(), &notice, lc, rs, true, os.Getenv, true, nil)
		if err != nil {
			t.Fatalf("%v", err)
		}
		if got := envValue(env, providers.EnvGitHubAppID); got != catalogBuildAppID {
			t.Errorf("%s = %q, want the repository's own App ID even with the service on", providers.EnvGitHubAppID, got)
		}
		if _, ok := envHas(env, providers.EnvGitHubAppKey); ok {
			t.Errorf("%s was set although the keyless provider reads no key", providers.EnvGitHubAppKey)
		}
		if *resolves != 0 || *reads != 0 {
			t.Errorf("the key was read from Secret Manager (%d resolutions, %d reads) although the provider is keyless", *resolves, *reads)
		}
		if notice.Len() != 0 {
			t.Errorf("a read that does not happen was announced to a build that never reads a key: %q", notice.String())
		}
	})

	// The installation's OWN credentials service serves this repository: the
	// address is the installation's record of it and not a variable of this
	// shell (catalogServiceURL), and it goes into the environment as
	// FUGARO_CREDENTIALS_SERVICE_URL, which is what opens the provider keyless
	// (providers.FromEnv). Nothing of this machine's is read and nothing is
	// announced -- and an agent's session is not refused, which is the whole
	// point: the pre-tag rehearsal builds a catalog entry in a session that
	// holds no App key, and the service's mint is what its read is made with.
	t.Run("the installation's service serves this repository", func(t *testing.T) {
		catalogClearProviderEnv(t)
		lc, rs := catalogProviderEnvServedRig(t)
		resolves, reads := catalogStubKeyRead(t, nil, errors.New("Secret Manager must not be read"))
		t.Setenv("CLAUDECODE", "1")
		var notice bytes.Buffer
		env, _, err := catalogProviderEnv(t.Context(), &notice, lc, rs, true, os.Getenv, true, nil)
		if err != nil {
			t.Fatalf("a served repository's read is not refused in a coding agent's session: %v", err)
		}
		if got := envValue(env, providers.EnvCredentialsServiceURL); got != catalogServiceURLPlaceholder {
			t.Errorf("%s = %q, want the address the installation publishes", providers.EnvCredentialsServiceURL, got)
		}
		if got := envValue(env, providers.EnvGitHubAppID); got != catalogBuildAppID {
			t.Errorf("%s = %q, want the repository's own App ID even when the service serves it", providers.EnvGitHubAppID, got)
		}
		if _, ok := envHas(env, providers.EnvGitHubAppKey); ok {
			t.Errorf("%s was set although the keyless provider reads no key", providers.EnvGitHubAppKey)
		}
		if *resolves != 0 || *reads != 0 {
			t.Errorf("the key was read from Secret Manager (%d resolutions, %d reads) although the service holds it", *resolves, *reads)
		}
		if notice.Len() != 0 {
			t.Errorf("a read that does not happen was announced: %q", notice.String())
		}
	})

}

// catalogCopyProvider is the copy's opener for a checkout, whatever its
// provider: the REAL OpenProvider, so the environment this command built is
// what decides whether the copy can read anything at all, handing back a
// file-backed fake for the read itself, which is the network no test has. It
// answers the environment the command built, for the test to look at.
func catalogCopyProvider(t *testing.T, files map[string]string) *[]string {
	t.Helper()
	p := &fake.Provider{Repo: "acme/app", State: fake.State{Files: files}}
	was := openCatalogProvider
	env := new([]string)
	openCatalogProvider = func(e []string, warn func(string)) (string, gitprov.Opener, error) {
		*env = e
		kind, open, err := OpenProvider(e, warn)
		if err != nil {
			return "", nil, err
		}
		return kind, func(ctx context.Context, k, repo string) (gitprov.Provider, []string, error) {
			if _, _, err := open(ctx, k, repo); err != nil {
				return nil, nil, err
			}
			return p, nil, nil
		}, nil
	}
	bitbucketReadsThrough(t, openCatalogProvider)
	t.Cleanup(func() { openCatalogProvider = was })
	return env
}

// TestImageBuildCatalogGitHubWithoutAnAppID: a GitHub repository the project
// records no App ID for is ASSIGNED like any other — its entry is not dropped
// — and the read stops only where the App ID is really needed: the provider
// open the build's own credential step makes (D3813). The assignment and the
// spec require no App ID of the caller, so no sentence sends the operator to
// the config key as the fix.
func TestImageBuildCatalogGitHubWithoutAnAppID(t *testing.T) {
	_, _, _ = catalogBuildCheckoutFor(t, cliMinimalYAML, catalogBuildYAML, gitprov.KindGitHub, "")
	catalogClearProviderEnv(t)
	_, _, err := executeBuild(t, "image", "build", "base", "--base", "b:1")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v: a missing App ID is a user error", ExitCode(err), err)
	}
	// The entry was assigned and reached the credential step: it is the
	// provider, constructed with the App ID, that names the missing value, and
	// that is the whole of what is left to fix here.
	if !strings.Contains(err.Error(), providers.EnvGitHubAppID) {
		t.Errorf("the refusal does not name %s, the value the provider is built from: %v", providers.EnvGitHubAppID, err)
	}
	if strings.Contains(err.Error(), "repos.acme/app.github_app_id") {
		t.Errorf("the refusal names the config key, which is the assignment's answer no longer (D3813): %v", err)
	}
}

// catalogServiceRecordingProvider is the provider a served catalog build's
// opener hands back: a fake whose only work here is to record the token source
// openRepoProvider installs on it. The install is the real
// gitprov.ServiceTokenSetter's (github.Provider's), and a fake is what keeps
// this test off the network while still showing WHICH source was installed.
type catalogServiceRecordingProvider struct {
	*fake.Provider
	src gitprov.TokenSource
}

func (p *catalogServiceRecordingProvider) UseServiceTokens(src gitprov.TokenSource) { p.src = src }

// TestCatalogProviderServedRepositoryMintsThroughTheService is the served
// repository's read end to end: the environment carries the installation's
// address, and the opener installs the service's READ mint on the provider it
// opens, for the ONE repository and the project's own App, made as the person
// who asked (serviceReadIdentity).
//
// The install is the half an environment alone cannot be: providers.FromEnv
// opens the github provider keyless with no source of its own, so a read that
// installed nothing would fail at its first call with a sentence about an
// install rather than about a credential. The App key is neither read nor
// announced, and an agent's session is not refused.
func TestCatalogProviderServedRepositoryMintsThroughTheService(t *testing.T) {
	catalogClearProviderEnv(t)
	mint := startReadMintStandIn(t)
	setReviewReadIdentity(t)
	lc, rs := catalogProviderEnvServedRig(t)
	lc.CredentialsService = &localcfg.CredentialsService{URL: mint.url}
	resolves, reads := catalogStubKeyRead(t, nil, errors.New("Secret Manager must not be read"))
	t.Setenv("CLAUDECODE", "1")
	var notice bytes.Buffer
	provEnv, _, err := catalogProviderEnv(t.Context(), &notice, lc, rs, true, os.Getenv, true, nil)
	if err != nil {
		t.Fatalf("%v", err)
	}
	rec := &catalogServiceRecordingProvider{Provider: &fake.Provider{Repo: "acme/app"}}
	open := func([]string, func(string)) (string, gitprov.Opener, error) {
		return gitprov.KindGitHub, func(context.Context, string, string) (gitprov.Provider, []string, error) {
			return rec, nil, nil
		}, nil
	}
	opener, err := openRepoProvider(open, provEnv, repoServiceURL(lc, rs.Name), catalogDockerfileRead, nil)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if _, _, err := opener(t.Context(), gitprov.KindGitHub, "acme/app"); err != nil {
		t.Fatalf("%v", err)
	}
	src, ok := rec.src.(*github.ServiceReadTokens)
	if !ok {
		t.Fatalf("the source installed is %T, want the credentials service's read mint (github.ServiceReadTokens)", rec.src)
	}
	if src.URL != mint.url || src.Repository != "acme/app" || src.AppID != catalogBuildAppID {
		t.Errorf("the mint is for %q as App %q at %q, want acme/app as App %s at the installation's service", src.Repository, src.AppID, src.URL, catalogBuildAppID)
	}
	tok, _, err := src.Token(t.Context(), 0)
	if err != nil {
		t.Fatalf("minting through the installation's service: %v", err)
	}
	if tok != mint.token {
		t.Error("the read token is not the one the installation's service minted")
	}
	if mint.calls() != 1 {
		t.Errorf("the service was asked %d times, want exactly one mint", mint.calls())
	}
	if *resolves != 0 || *reads != 0 || notice.Len() != 0 {
		t.Errorf("the App key was read (%d resolutions, %d reads) or announced (%q) on a read the service makes", *resolves, *reads, notice.String())
	}
}

// TestCatalogProviderUnservedRepositoryInstallsNoMint: a shell that exports
// FUGARO_CREDENTIALS_SERVICE_URL names nothing this read trusts. The variable is
// a JOB's fact, and the address a person's read is made through is the
// installation's own record of it (repoServiceURL): where the config does not
// say the service serves this repository, the opener installs no mint, so the
// read fails as it always has rather than sending the person's own identity to
// an address out of the environment.
func TestCatalogProviderUnservedRepositoryInstallsNoMint(t *testing.T) {
	catalogClearProviderEnv(t)
	lc, rs := catalogProviderEnvRig(t)
	t.Setenv(providers.EnvCredentialsServiceURL, catalogServiceURLPlaceholder)
	catalogStubKeyRead(t, nil, errors.New("Secret Manager must not be read"))
	provEnv, _, err := catalogProviderEnv(t.Context(), &bytes.Buffer{}, lc, rs, true, os.Getenv, true, nil)
	if err != nil {
		t.Fatalf("%v", err)
	}
	rec := &catalogServiceRecordingProvider{Provider: &fake.Provider{Repo: "acme/app"}}
	open := func([]string, func(string)) (string, gitprov.Opener, error) {
		return gitprov.KindGitHub, func(context.Context, string, string) (gitprov.Provider, []string, error) {
			return rec, nil, nil
		}, nil
	}
	opener, err := openRepoProvider(open, provEnv, repoServiceURL(lc, rs.Name), catalogDockerfileRead, nil)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if _, _, err := opener(t.Context(), gitprov.KindGitHub, "acme/app"); err == nil || !strings.Contains(err.Error(), " doctor") {
		t.Errorf("an unserved repository's read opened or failed without naming doctor: %v", err)
	}
	if rec.src != nil {
		t.Errorf("a mint was installed (%T) for a repository this installation's own config does not say the service serves", rec.src)
	}
}

// bitbucketReadsThrough routes the Bitbucket read through the opener a test
// installed in a provider seam, as the other providers' reads already go.
func bitbucketReadsThrough(t *testing.T, seam func([]string, func(string)) (string, gitprov.Opener, error)) {
	t.Helper()
	was := openBitbucketRead
	openBitbucketRead = func(_, owner, name string, _ func(context.Context) (string, error)) (gitprov.Provider, error) {
		_, o, err := seam(nil, nil)
		if err != nil {
			return nil, err
		}
		p, _, err := o(context.Background(), gitprov.KindBitbucket, owner+"/"+name)
		return p, err
	}
	t.Cleanup(func() { openBitbucketRead = was })
}

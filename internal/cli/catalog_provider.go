package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// catalogKeyRead names the Secret Manager read in the refusal a coding agent's
// session gets, for either provider's credential. `fugaro image build` has no
// flag that allows the read -- it happens as part of building an entry whose
// Dockerfile is in a repository -- so the command itself is what the refusal
// names, rather than borrowing a flag this command does not take. It is this
// command's own name for repoProviderEnv, which every caller passes its own to:
// the seam is shared and the sentence an operator reads is the command they
// ran (refuseKeyReadInAgent's rule).
const catalogKeyRead = "fugaro image build"

// repoGitHubAppID is the GitHub App ID a command names repo's provider with --
// today `fugaro followups` reading a run's merged parent pull request, and the
// order it reads in is the one a catalog build answers for itself (appID): the
// repository's own, which the local config records (localcfg.Repo.GitHubAppID,
// read through the storedAppID the repository stage resolves the checkout's own
// repository with, so a config that names the repository another way still
// answers), else FUGARO_GITHUB_APP_ID.
//
// The configured ID wins over a different value in the environment, and the
// environment is only the fallback when the config holds none. The config is
// what onboarding wrote from the App this repository was set up with, so it is
// the project's own answer; the environment is whatever this shell happens to
// carry, and an exported ID -- another App's, another project's -- must not
// silently point this read, and the Cloud Build clone the catalog build
// submits, at a repository the installation never onboarded with that App.
//
// With neither set the refusal names both places, because they are the two
// ways this ID ever gets here: the config key, where the fix is, and the
// variable, where an automation with no local config puts it. The command it
// gives is the one that records an ID for a repository this machine already
// knows -- the same fix internal/cli/init_firebase.go and
// internal/infra/projectjobs.go give for the same missing field -- because
// --github-app-id, which infra.Repo names for the same state, is not a flag
// this command takes.
func repoGitHubAppID(lc *localcfg.Config, repo string, getenv func(string) string) (string, error) {
	if id := storedAppID(lc, repo); id != "" {
		return id, nil
	}
	if id := getenv(providers.EnvGitHubAppID); id != "" {
		return id, nil
	}
	return "", userErr("%s has no GitHub App ID: record it in the project's local config as repos.%s.github_app_id with %s update --github-app-id <id> in a checkout of it, or export %s (the App's numeric ID, not a secret)",
		pluginwire.Printable(repo), pluginwire.Printable(repo), selfCommand(), providers.EnvGitHubAppID)
}

// repoServiceURL is the installation's credentials service for repository repo,
// and "" where the service does not serve it: the address the installation
// publishes (configuredCredentialsServiceURL), for a repository whose root was
// applied with the service on (appliedBuildMountsServed, the record of that
// apply).
//
// It is read from the local config and never from the environment: the
// credentials-service URL variable providers.FromEnv reads is a JOB's fact
// (configuredCredentialsServiceURL's own rule), and a person's shell holding it
// would name a service their installation may not have.
//
// githubProviderEnv hands it to providers.FromEnv as EnvCredentialsServiceURL,
// which is what opens the github provider keyless (C2.2, D145): the read needs
// no key of this machine's, so it is not refused in a coding agent's session.
// The opener installs the service's mint for the same value (openRepoProvider),
// because a keyless provider has no source of its own. A repository the service
// does not serve answers "" and keeps the key path exactly as it was.
var repoServiceURL = func(lc *localcfg.Config, repo string) string {
	if !appliedBuildMountsServed(lc, repo) {
		return ""
	}
	return configuredCredentialsServiceURL(lc)
}

// catalogProviderEnv is the environment a catalog build hands OpenProvider for
// one repository it reads: the process environment plus the App ID and the
// credentials service's address (repoProviderEnv). No secret is read; read is
// false for a build with nothing to read, and the environment is taken as it is.
func catalogProviderEnv(ctx context.Context, w io.Writer, lc *localcfg.Config, rs infra.RepoSpec, read bool, getenv func(string) string, stdinTerminal bool, node *projectpolicy.Policy) ([]string, string, error) {
	env := os.Environ()
	if !read {
		return env, "", nil
	}
	return repoProviderEnv(ctx, w, lc, rs, env, catalogKeyRead, getenv, stdinTerminal, node)
}

// repoProviderEnv is the environment a command hands OpenProvider for one
// repository's provider. It is one function so that `fugaro image build` and
// `fugaro followups` cannot come to differ on how a repository is read. No
// secret is read: who names the caller's command and is kept for the seam's
// callers. The second answer is always empty.
func repoProviderEnv(ctx context.Context, w io.Writer, lc *localcfg.Config, rs infra.RepoSpec, env []string, who string, getenv func(string) string, stdinTerminal bool, node *projectpolicy.Policy) ([]string, string, error) {
	switch rs.Provider {
	case gitprov.KindGitHub:
		return githubProviderEnv(ctx, w, lc, rs, env, who, getenv, stdinTerminal, node)
	case gitprov.KindBitbucket:
		return bitbucketProviderEnv(ctx, w, lc, rs, env, who, getenv, stdinTerminal, node)
	}
	return env, "", nil
}

// githubProviderEnv is repoProviderEnv's GitHub half.
func githubProviderEnv(ctx context.Context, w io.Writer, lc *localcfg.Config, rs infra.RepoSpec, env []string, who string, getenv func(string) string, stdinTerminal bool, node *projectpolicy.Policy) ([]string, string, error) {
	// rs.GitHubAppID is the one answer this command resolved for the
	// repository (repoGitHubAppID's order); appended after the process
	// environment, it is the one providers.envVars keeps.
	env = append(env, providers.EnvGitHubAppID+"="+rs.GitHubAppID)
	if getenv(providers.EnvCredentialsServiceURL) != "" {
		return env, "", nil
	}
	if url := repoServiceURL(lc, rs.Name); url != "" {
		return append(env, providers.EnvCredentialsServiceURL+"="+url), "", nil
	}
	return nil, "", errNoServiceFor(rs.Name)
}

// errNoServiceFor is the one line a read of repo fails with when the
// installation's credentials service does not serve it: no key is read instead.
func errNoServiceFor(repo string) error {
	return userErr("the credentials service does not serve %s: run `%s doctor`", pluginwire.Printable(repo), selfCommand())
}

// bitbucketProviderEnv is repoProviderEnv's Bitbucket half: it reads no token,
// because the service chooses the Bitbucket token and openRepoProvider reaches
// it through bitbucket.PersonProxy.
func bitbucketProviderEnv(_ context.Context, _ io.Writer, _ *localcfg.Config, _ infra.RepoSpec, env []string, _ string, _ func(string) string, _ bool, _ *projectpolicy.Policy) ([]string, string, error) {
	return env, "", nil
}

// catalogDockerfileRead is the work the credentials service's read mint is made
// for where the read is a repository's Dockerfile and the command has no
// sentence of its own (serviceReadProvider's `what`): `fugaro image build`
// copies it, and `fugaro update`'s catalog guard and its lift read it alike.
const catalogDockerfileRead = "reading a catalog entry's Dockerfile"

// openRepoProvider opens the provider the environment repoProviderEnv built
// names, installing the installation's credentials service as the source of its
// installation tokens when serviceURL is not empty -- the address
// githubProviderEnv put in that environment for a repository the service serves
// (repoServiceURL). The caller hands it in rather than this reading it back out
// of the environment, so that the two arms cannot disagree about whether a read
// goes through the service.
//
// A keyless github provider refuses every token until a source is installed
// (providers.FromEnv, C2.2, D145): in a job the runner installs the service's
// mint, and outside one it is this call's -- the service's READ mint for the one
// repository, made as the person who asked (github.ServiceReadTokens, the route
// `fugaro followups` and `fugaro review verify` read through). Without it the
// environment would open a provider that can mint nothing, and every read of
// this command's would fail at its first call with a sentence about an install
// rather than about the credential.
//
// open is the caller's own seam (openCatalogProvider, openFollowUpsProvider),
// what names the work the mint is made for, and warn receives the adapter's
// warnings, as it does for the openers themselves.
func openRepoProvider(open func([]string, func(string)) (string, gitprov.Opener, error), provEnv []string, serviceURL, what string, warn func(string)) (gitprov.Opener, error) {
	identity, alternate := personMintTokens(func(ctx context.Context) (personMint, error) { return serviceReadIdentity(ctx, serviceURL, what) })
	return openRepoProviderAs(open, provEnv, serviceURL, personTokens{identity, alternate}, warn)
}

// openRepoProviderAs is openRepoProvider with the caller's own token pair, for
// an opener that shares one across repositories.
func openRepoProviderAs(open func([]string, func(string)) (string, gitprov.Opener, error), provEnv []string, serviceURL string, id personTokens, warn func(string)) (gitprov.Opener, error) {
	// Last, so the environment's forge root never takes the minted token elsewhere.
	provEnv = append(provEnv, providers.EnvGitHubAPIURL+"="+serviceReadGitHubAPIURL)
	_, o, err := open(provEnv, warn)
	if err != nil {
		return nil, err
	}
	// The App ID is the environment's own, which githubProviderEnv appended
	// from the repository's spec: it is the number the mint's JWT is signed as
	// and not a secret, and the one the provider was constructed with.
	appID := envLookup(provEnv, providers.EnvGitHubAppID)
	return func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
		if serviceURL == "" {
			return nil, nil, errNoServiceFor(repo)
		}
		if kind == gitprov.KindBitbucket {
			owner, name, ok := gitprov.SplitRepo(repo)
			if !ok {
				return nil, nil, fmt.Errorf("repository %q must look like owner/name", repo)
			}
			p, err := openBitbucketRead(serviceURL, owner, name, id.present)
			return p, nil, err
		}
		p, secrets, err := o(ctx, kind, repo)
		if err != nil {
			return nil, nil, err
		}
		if setter, ok := p.(gitprov.ServiceTokenSetter); ok {
			setter.UseServiceTokens((&github.ServiceReadTokens{URL: serviceURL, IDToken: id.present, AlternateIDToken: id.alternate}).Repo(repo, appID))
		}
		return p, secrets, nil
	}, nil
}

// openBitbucketRead opens a Bitbucket repository through the service's proxy,
// a seam so a test stands a fake forge in for it.
var openBitbucketRead = func(serviceURL, owner, name string, identity func(context.Context) (string, error)) (gitprov.Provider, error) {
	p, err := bitbucket.PersonProxy(serviceURL, owner, name, identity, doctorClient())
	if err != nil {
		return nil, err
	}
	return p, nil
}

// doctorClient is the client a Bitbucket read reaches the service with: a
// failure to reach it is one line naming `fugaro doctor`.
func doctorClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true
	return &http.Client{Transport: doctorTransport{t}, Timeout: 30 * time.Second}
}

type doctorTransport struct{ base http.RoundTripper }

func (d doctorTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := d.base.RoundTrip(r)
	if err != nil && r.Context().Err() == nil {
		return nil, fmt.Errorf("the credentials service cannot be reached: run `%s doctor`", selfCommand())
	}
	return resp, err
}

// envLookup is the value name holds in env (KEY=VALUE pairs), "" when it is not
// there: the last entry wins, as exec resolves one.
func envLookup(env []string, name string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
)

// vertexLaunchYAML is oauthLaunchYAML with the auth the service does not serve
// (D3326): the repository, the workflow, the git provider and the project are
// byte for byte the same, so the pair is what a test about that one word needs.
// The auth is retired (R1, D3762), so the file's word no longer decides
// anything — the launch reads no agent.auth at all.
var vertexLaunchYAML = strings.Replace(oauthLaunchYAML, "auth: oauth", "auth: vertex", 1)

// TestLaunchPutsAddressForVertexRepo is IS9's launch half (D3326 as amended by
// F17): a `vertex` repository of an installation whose credentials service is
// deployed is handed the service's address, and its runs fetch their workflow
// secrets through it — the model path is the one that does not move, because a
// vertex run reads no model credential of the service's and its model calls go
// out on the job's own Google credentials.
//
// It is handed on the installation's own block alone (infra.CredentialsServiceAddress,
// which is the block's presence for every repository now that the auth is
// retired): a launch that waited for the model switch's record would never hand
// a vertex repository anything, and the workflow-secret fetch that is the whole
// point of the address there would never happen. That is why the ready=false row
// below is handed the address too, and it is what the acceptance means by
// `whenever the installation has a service`.
//
// Every launch is handed the address since LM18: the run claims its identity
// ticket there, so there is no held-off row any more. The published mode is
// carried through the rows and decides nothing: it is not a condition of the
// switch (AB15, D3009).
func TestLaunchPutsAddressForVertexRepo(t *testing.T) {
	want := envCredentialsServiceURL + "=" + launchCredsURL
	for name, tc := range map[string]struct {
		yaml      string
		url       string
		mode      string
		published bool
		ready     bool
	}{
		"a vertex repository whose root no apply recorded": {vertexLaunchYAML, launchCredsURL, "", false, false},
		"a vertex repository whose record vouches":         {vertexLaunchYAML, launchCredsURL, config.BudgetEnforce, true, true},
	} {
		plain, secret := launchWithCredentialsServiceMode(t, tc.yaml, tc.url, tc.ready, tc.mode, tc.published)
		var noTicket []string
		for _, kv := range plain {
			if !strings.HasPrefix(kv, identitywire.TicketEnv+"=") {
				noTicket = append(noTicket, kv)
			}
		}
		plain = noTicket
		for _, kv := range secret {
			if strings.HasPrefix(kv, envCredentialsServiceURL+"=") {
				t.Errorf("%s: the launch carried %q in its secret entries: the address is the service's public address and the audience every ID token is minted for, and Batch refuses a secret entry outright (backend.LaunchSpec.SecretEnv)", name, kv)
			}
		}
		if len(plain) != 1 || plain[0] != want {
			t.Errorf("%s: the launch's plain Env = %v, want exactly [%s]: a vertex repository of an installation that HAS the service is handed the address whatever its record and the project's mode say (its runner fetches its workflow secrets from there; D3326, F17)", name, plain, want)
		}
	}
}

// TestLaunchAddressIsThePlanAddress is the one-function half of the acceptance:
// the launch answers on the installation's own block, the very fact
// infra.CredentialsServiceAddress is built from, so a job is handed an address
// exactly where its root granted its account roles/run.invoker — and is never
// left to fetch from a service its root granted it but no launch named.
//
// The table walks the states the two share — the installation's block, and (no
// longer) the auth — and reads the launch's own answer out of the helper rather
// than restating it.
func TestLaunchAddressIsThePlanAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		block bool
	}{
		"the service deployed": {true},
		"no service at all":    {false},
	} {
		lc := &localcfg.Config{}
		if tc.block {
			lc.CredentialsService = &localcfg.CredentialsService{URL: launchCredsURL}
		}
		env := credentialsServiceLaunchEnv(lc, "", "acme/app", "", false)
		want := infra.CredentialsServiceAddress(tc.block)
		got := len(env) == 1 && env[0] == envCredentialsServiceURL+"="+launchCredsURL
		if got != want {
			t.Errorf("%s: the launch handed the job %v while infra.CredentialsServiceAddress says %v (installed=%v): the root's tfvars and this launch read one fact, so a repository cannot be told about a service its account holds no roles/run.invoker on, nor left to fetch from one its root granted it (D3326)", name, env, want, tc.block)
		}
	}
}

// A shared job is told on its profile's answer and on nothing else (D3768):
// the drop its model mounts were taken on is infra.CredentialsServiceServesProfile,
// which reads the installation, the profile's declaration and the repositories
// it admits — never the repository's own auth and never the routing table. So
// a shared job whose profile serves the repository is handed the address
// whatever the table says, before one is ever published and after, or every
// such launch is refused as "handed no credentials service address".
func TestSharedJobLaunchIsHandedTheAddressOnceTheTableGoverns(t *testing.T) {
	lc := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
		Profiles: map[string]config.JobProfile{
			"standard": {Provider: "github", AllowRepos: []string{"github/acme/app"}},
		},
		Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
		ModelRouting: routing.Table{{
			Match: "*",
			Chain: []routing.Source{{Kind: routing.KindAnthropic, Admit: []string{"acme/app"}}},
		}},
	}
	want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue}
	env := credentialsServiceLaunchEnv(lc, "standard", "acme/app", "", false)
	if !slices.Equal(env, want) {
		t.Errorf("a shared job's launch is handed %v, want %v: its model mounts are dropped, so the run takes its provider keys from the service", env, want)
	}
	// The table is no part of the question: the profile's answer is the whole
	// of it, so a project that has published none is handed the same pair.
	lc.ModelRouting = nil
	if env := credentialsServiceLaunchEnv(lc, "standard", "acme/app", "", false); !slices.Equal(env, want) {
		t.Errorf("with no table a shared-job launch is handed %v, want %v: the profile's answer is the whole of the shared job's switch (D3768)", env, want)
	}
}

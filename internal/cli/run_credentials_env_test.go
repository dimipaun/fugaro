package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// launchCredsURL is the URL an opted-in installation's config carries in
// these tests: the shape Cloud Run assigns (https, a host, no path), which is
// what localcfg's own validation admits.
const launchCredsURL = "https://fugaro-credentials-abcde-uc.a.run.app"

// oauthLaunchYAML is cascadeLaunchYAML's shape for a repository the service
// cannot serve: the same workflow, git provider and project, with agent.auth
// `oauth`. The auth, and nothing else about the repository, is what the switch
// reads (the switch), so the pair is what a test about that
// one condition needs.
const oauthLaunchYAML = `version: 1
project: aurora
git: { provider: github }
agent:
  auth: oauth
workflows:
  web: { commands: { build: sh build.sh, test: sh test.sh } }
`

// apiKeyLaunchYAML is oauthLaunchYAML with the one word that makes it the other
// auth. The repository, the workflow and the git provider are the same, so the
// pair is what a test about the auth's own condition (D2071) needs.
var apiKeyLaunchYAML = strings.Replace(oauthLaunchYAML, "auth: oauth", "auth: api-key", 1)

// launchWithCredentialsService launches the fixture's run for a checkout
// carrying yaml against an installation whose local config carries the
// service's block with url (empty for an installation that never deployed it,
// where the block is absent altogether) and the per-repository record when
// ready is true, and returns what the backend was handed. It publishes no
// policy node, which is the state of a project that has never published one
// (launchWithCredentialsServiceMode).
//
// The checkout is the test's own, and that is the switch's third condition: it
// is the repository's agent.auth, read from the document the run will read —
// the ref's fugaro.yaml, else this machine's checkout — and never from the
// record, so a repository this launcher cannot read at all is a repository it
// cannot switch on.
func launchWithCredentialsService(t *testing.T, yaml, url string, ready bool) (plain, secret []string) {
	t.Helper()
	return launchWithCredentialsServiceMode(t, yaml, url, ready, config.BudgetEnforce)
}

// switchPolicy is the published node the switch's tests launch against: the
// standard profile and the workflow-to-image mapping a launch needs since
// J5d-a (a workflow the mapping does not name has no job to land on at all,
// noProfileJobRefusal), with the budget mode the switch's rows differ by — the
// fourth condition the switch used to carry (D2071) and what AB15 took out of
// it (D3009). An empty mode publishes no budget node, which is the state of a
// project that has published a policy and no mode.
func switchPolicy(t *testing.T, mode string) string {
	t.Helper()
	budget := ""
	if mode != "" {
		budget = `"budget":{"mode":"` + mode + `"},`
	}
	return mappedPolicy(t, fmt.Sprintf(`{"version":%d,"allow_repos":["*"],%s`+
		`"profiles":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`,
		projectpolicy.Version, budget), "github", "acme/app")
}

// launchWithCredentialsServiceMode is launchWithCredentialsService with the
// project's PUBLISHED policy node in the test's hand: the node, carrying mode,
// which is what the switch's fourth condition used to be (D2071) and what AB15
// took out of it (D3009) — the fixture keeps the node so a test can pin that
// the answer is the same for every mode it can write, observe and enforce as
// much as the word.
//
// The node carries the mapping and the profile job a launch lands on, because
// since J5d-a a project that published no profile at all has no job to place a
// run on: a launch that never happens can pin no switch.
func launchWithCredentialsServiceMode(t *testing.T, yaml, url string, ready bool, mode string) (plain, secret []string) {
	t.Helper()
	f := newLaunchBudget(t, "enforce")
	if url != "" {
		f.appendConfig(t, "credentials_service:\n  url: "+url+"\n")
	}
	f.appendConfig(t, "profiles: { standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, allow_repos: [github/acme/app] } }\n")
	publishPolicy(t, f, switchPolicy(t, mode))
	job := gcp.ProfileJobName("standard", projectJobMappedEntry)
	f.run.AddJob(job, "2", "4Gi")
	f.run.SetJobTimeout(job, projectJobTimeout+backend.TaskTimeoutSlack)
	projectJobCheckoutYAML(t, yaml)
	if ready {
	}
	env := memEnv(t, f.cloudFixture)
	writeBuildRecordInto(t, env, appSlug, "web", releasePolicy)
	rec := &envRecorder{Backend: env.be}
	env.be = rec
	if _, err := launchRun(context.Background(), env, appSlug, raceSpec(t, env), time.Now()); err != nil {
		t.Fatal(err)
	}
	plain = nil
	for _, kv := range withoutServicesStamp(t, rec.env) {
		if !strings.HasPrefix(kv, identitywire.TicketEnv+"=") && !strings.HasPrefix(kv, config.ProviderKeysServedEnv+"=") {
			plain = append(plain, kv)
		}
	}
	return plain, rec.secretEnv
}

// withoutServicesStamp takes the services stamp out of a launch's plain Env,
// and fails unless it is there exactly once: the launcher writes it on every
// launch, the empty value included, so that an image's own ENV under the same
// name can never answer for the entry the job was deployed with
// (backend.ServicesEnv, servicesLaunchEnv, D1904). The tests that compare a
// plain list to the entries the credentials-service switch produces are about
// those entries; the stamp is the one entry every launch carries, for every
// installation and every repository, and its value is the entry's own list or
// empty — never a secret (the empty value is the common case here, so a test
// that forgot it would otherwise read as "the launch wrote nothing").
func withoutServicesStamp(t *testing.T, plain []string) []string {
	t.Helper()
	out := make([]string, 0, len(plain))
	stamps := 0
	for _, kv := range plain {
		if strings.HasPrefix(kv, backend.ServicesEnv+"=") {
			stamps++
			continue
		}
		if strings.HasPrefix(kv, identitywire.TicketEnv+"=") {
			continue
		}
		out = append(out, kv)
	}
	if stamps != 1 {
		t.Fatalf("the launch's plain Env carries %s %d times (%v): every launch writes it once, empty when the entry declares no service", backend.ServicesEnv, stamps, plain)
	}
	return out
}

// TestTheCredentialsServiceURLReachesTheJobEnv: an installation that opted in
// hands the job its service's URL, under the one name the runner and the
// keyless GitHub path read, and that is the whole of the wiring C1.24 is
// (docs/credentials-service, D146/D147). Without it the cascade upstream
// refuses the run at bootstrap however healthy the service is.
//
// The entry is plain and not secret, deliberately: the URL is the service's
// public address and the audience every caller's ID token is minted for, the
// service's own container carries it in plain environment under the same name
// (credentials_serve.go's envCredentialsServiceURL), and Batch refuses
// SecretEnv outright — so a secret entry would make the variable depend on
// which backend a project happens to use.
//
// Mutation (verified, run and restored): drop the lspec.Env line in
// internal/cli/run.go's launch — this fails with an empty plain list.
func TestTheCredentialsServiceURLReachesTheJobEnv(t *testing.T) {
	plain, secret := launchWithCredentialsService(t, cascadeLaunchYAML, launchCredsURL, true)
	want := envCredentialsServiceURL + "=" + launchCredsURL
	if len(plain) != 1 || plain[0] != want {
		t.Fatalf("the launch's plain Env = %v, want exactly [%s]", plain, want)
	}
	for _, kv := range secret {
		if strings.HasPrefix(kv, envCredentialsServiceURL+"=") {
			t.Fatalf("the credentials service's URL is in the launch's SECRET entries (%q): it is not a secret — it is the service's public address, and Batch refuses a secret entry outright, so an installation on that backend would lose the variable or fail to launch (backend.LaunchSpec.SecretEnv)", kv)
		}
	}
}

// TestLaunchEnvCarriesTheURLForASwitchedAPIKeyRepository is the arm this task
// adds to the switch: a repository whose agent.auth is `api-key` or `oauth` is
// handed the service's address like a cascade one, and only while the project's
// published policy carries a budget mode — the service is reached through the
// gateway, and the gateway exists in `observe` and `enforce` alone (D2071).
//
// The address is NOT inert (F29, R6): with it set the GitHub provider opens
// keyless and the run mints at the service
// (internal/gitprov/providers/providers.go, gated on the very name this entry
// carries), which is the whole of what makes the switch worth turning on for
// these two auths — and the address and the mounts are two answers, one release
// apart (D2072, G17): B2.3 handed the address out while every mount was still
// there, because `api-key` hashes its own key and `oauth` runs on its own
// subscription until the flip hands the serving back, and B2.7's flip is what
// took the two Claude mounts away afterwards (the service's serve list;
// internal/infra's mount tests are the plan's half of that pair — a provider
// key stays mounted either way, R6, D1634).
//
// mode are one answer here: the fourth condition the launch's answer used to
// carry was the published node's budget mode (D2071), and AB15 took it out
// (D3009) — every run has the gateway the service is reached through, so what
// holds a repository off now is the block, the record and the auth alone. The
// held-off row that is left is the one whose root no apply switched on, which
// is the state ONE `fugaro update` leaves a fresh installation in.
func TestLaunchEnvCarriesTheURLForASwitchedAPIKeyRepository(t *testing.T) {
	want := envCredentialsServiceURL + "=" + launchCredsURL
	for name, tc := range map[string]struct {
		yaml  string
		mode  string
		ready bool
		on    bool
	}{
		"an api-key repository where the budget is observed":        {apiKeyLaunchYAML, config.BudgetObserve, true, true},
		"an api-key repository where the budget is enforced":        {apiKeyLaunchYAML, config.BudgetEnforce, true, true},
		"an oauth repository where the budget is observed":          {oauthLaunchYAML, config.BudgetObserve, true, true},
		"an oauth repository where the budget is enforced":          {oauthLaunchYAML, config.BudgetEnforce, true, true},
		"an api-key repository on a node that names no budget mode": {apiKeyLaunchYAML, "", true, true},
	} {
		plain, secret := launchWithCredentialsServiceMode(t, tc.yaml, launchCredsURL, tc.ready, tc.mode)
		for _, kv := range secret {
			if strings.HasPrefix(kv, envCredentialsServiceURL+"=") {
				t.Errorf("%s: the launch carried %q in its secret entries: the address is the service's public address and the audience the ID token is minted for, and a Batch task refuses a secret entry outright (backend.LaunchSpec.SecretEnv)", name, kv)
			}
		}
		if tc.on {
			if len(plain) != 1 || plain[0] != want {
				t.Errorf("%s: the launch's plain Env = %v, want exactly [%s]: a repository the service serves under a live budget mode is switched on, and its runs mint through the service from here", name, plain, want)
			}
			continue
		}
		if len(plain) != 0 {
			t.Errorf("%s: the launch's plain Env = %v, want none: a project whose budget is `off` (or that published no node), and a root no apply switched on, both leave the repository on its own credentials — the address is what opens the git provider keyless, and the service is reached through a gateway that does not exist there", name, plain)
		}
	}
}

// TestSwitchedAPIKeyGitHubRunMintsThroughTheService is the positive of the pair
// above for the provider this repository uses, and the state F29 is about: the
// GitHub App key of a switched `api-key` repository is held by the service, so
// the job opens the provider keyless and the mint that replaces its own App
// token is the service's (internal/gitprov/github's ServiceHeldKey path, over
// the address this entry names).
//
// The readiness the address is conditioned on is the repository's record, which
// on a real installation is written by an apply whose bundle held the git
// credential this provider needs (recordCredentialsServiceReady): a repository
// whose provider credential is not in the bundle is held off
// (update_switch_test.go's TestUpdateSwitchHoldsOffARepoWhoseGitCredentialIsNotInTheBundle),
// and with every mount kept that costs such a run the address and nothing
// else — it runs on its own App key exactly as it does today (D2072).
func TestSwitchedAPIKeyGitHubRunMintsThroughTheService(t *testing.T) {
	plain, _ := launchWithCredentialsServiceMode(t, apiKeyLaunchYAML, launchCredsURL, true, config.BudgetEnforce)
	url, ok := credentialsServiceURLOf(plain)
	if !ok || url != launchCredsURL {
		t.Fatalf("the launch of a switched api-key GitHub repository put %v in the plain Env, want %s=%s: this entry is the whole of the keyless path (internal/gitprov/providers/providers.go gates it on this name), so without it the run mints with the App key mounted on its job instead of at the service", plain, envCredentialsServiceURL, launchCredsURL)
	}
}

// TestCredentialsServiceLaunchEnv: the helper's own edges. A nil config, a
// config with no block and a block with no URL are all "off" — the loader
// refuses the last of those (localcfg's validCredentialsServiceURL), so it can
// only be reached by a Config built in Go, and reading it as "off" is the
// fail-closed direction: the job gets no address rather than an empty one.
//
// The launch reads no agent.auth (R1, D3762): the auth used to be one of the
// conditions here, and the address is now the installation's own block and
// nothing else for a repository's own job. The published budget mode was
// another condition (D2071) and is none any more (AB15, D3009).
//
// A SHARED PROJECT JOB is judged on its PROFILE's answer (B5.2, D505, D2078),
// which is the answer B5.7's drop was taken on: a job of a profile that serves
// the repository is handed the address whether or not the document was
// readable. Judging it per repository is the state this task's review found —
// a run of such a repository had neither the model mount the profile's drop had
// taken nor an address to fetch one from, and died at its first model call with
// a remedy that could not put the mount back.
func TestCredentialsServiceLaunchEnv(t *testing.T) {
	optedIn := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
		Repos:              map[string]localcfg.Repo{"acme/app": {}},
	}
	for name, lc := range map[string]*localcfg.Config{
		"no config":       nil,
		"no block":        {},
		"a block, no url": {CredentialsService: &localcfg.CredentialsService{}},
	} {
		if got := credentialsServiceLaunchEnv(lc, "", "acme/app", "", false); got != nil {
			t.Errorf("%s: credentialsServiceLaunchEnv = %v, want nil", name, got)
		}
	}
	got := credentialsServiceLaunchEnv(optedIn, "", "acme/app", "", false)
	if len(got) != 1 || got[0] != envCredentialsServiceURL+"="+launchCredsURL {
		t.Errorf("credentialsServiceLaunchEnv = %v, want [%s=%s]", got, envCredentialsServiceURL, launchCredsURL)
	}
	if got := credentialsServiceLaunchEnv(&localcfg.Config{}, "", "acme/app", "", false); got != nil {
		t.Errorf("no service to hand: credentialsServiceLaunchEnv = %v, want nil", got)
	}
	// The shared job (B5.2): told on its PROFILE's answer, which is the one the
	// drop was taken on (B5.7). The profile is the config's own
	// (localcfg.Config.Profiles), the same map the deployer reads to compose
	// the job and to decide its mounts, and the repository the launch works on
	// is one of the repositories that profile admits.
	sharedJob := func(repos map[string]localcfg.Repo) *localcfg.Config {
		return &localcfg.Config{
			CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
			Repos:              repos,
			Profiles:           map[string]config.JobProfile{"standard": {Provider: "github"}},
		}
	}
	appOn := map[string]localcfg.Repo{"acme/app": {Provider: "github"}}
	for name, tc := range map[string]struct {
		lc   *localcfg.Config
		want bool
	}{
		"a served profile":                       {lc: sharedJob(appOn), want: true},
		"a profile this config does not declare": {lc: optedIn},
		"no service to hand":                     {lc: &localcfg.Config{}},
	} {
		got := credentialsServiceLaunchEnv(tc.lc, "standard", "acme/app", "", false)
		if tc.want {
			if len(got) != 2 || got[0] != envCredentialsServiceURL+"="+launchCredsURL || got[1] != config.ProviderKeysServedEnv+"="+config.ServedValue {
				t.Errorf("%s: a launch on a shared project job put %v in the execution's plain Env, want [%s=%s %s=%s]: a profile the service serves reaches it from the account the module granted roles/run.invoker to (deploy/terraform/gcp/modules/project/sa.tf), and its model mounts are gone, so the run reads provider keys from it", name, got, envCredentialsServiceURL, launchCredsURL, config.ProviderKeysServedEnv, config.ServedValue)
			}
			continue
		}
		if got != nil {
			t.Errorf("%s: a launch on a shared project job put %v in the execution's plain Env, want none: the profile's answer is the drop's own (infra.CredentialsServiceServesProfile), and telling a job where the service is opens its git provider keyless (internal/gitprov/providers/providers.go) for a credential the service cannot hand back", name, got)
		}
	}
	// A review launch is told nothing, whatever the job: the address is part of
	// what the review-only variant is deployed with (internal/infra's
	// reviewVariant), so a per-launch entry would be a value every execution
	// object records and a slip asked for on a path that has never taken one.
	if got := credentialsServiceLaunchEnv(optedIn, "standard", "acme/app", "", true); got != nil {
		t.Errorf("a review launch put %v in the execution's plain Env, want none: the variant carries the service's address from its deployment", got)
	}
}

// The launch-level half of the shared job's switch is in
// project_job_test.go: TestLaunchHandsTheServiceURLToASwitchedProjectJob and
// TestLaunchKeepsAnUnswitchedProjectJobOffTheService. It moved there with B5.2,
// which is the task that hands the address to a shared job a repository's own
// job has been handed since C1.24 — the rule this file's helper table above
// spells for the shared arm, and TestTheCredentialsServiceURLReachesTheJobEnv
// spells for a repository's own job.

// seedRepoRootVars writes a repository root's tfvars, verbatim, where the last apply of that root left them, in THIS machine's workdir.
func seedRepoRootVars(t *testing.T, slug, doc string) {
	t.Helper()
	dir, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "gcp", "roots", "repo", infra.VarsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

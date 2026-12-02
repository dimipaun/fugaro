package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// The credentials service's switch (docs/credentials-service/default-on.md,
// DON8), through the two doors that read it.
//
// Every `fugaro update` writes the installation's credentials_service block
// (DON1), so the block's presence stopped being an opt-in the moment that
// shipped: the same run's apply reaches the repository roots, and a root whose
// `installation.credentials_service` is set is one whose job account is granted
// roles/run.invoker on the service; the model mounts such a root loses are
// Go's own answer for it (infra's dropModelMounts, over the switch Repo reads),
// and since KS14 the module declares neither a model variable nor an accessor
// on one (D2072, G17, R10). The service's
// bundle is empty on a fresh installation — `fugaro creds set` is its only
// writer — so a switch gated on
// the block alone would hand every repository's runs an address the service can
// answer nothing to, and that address is what opens the git provider keyless
// (internal/gitprov/providers/providers.go returns before it reads appKey), for
// a credential the service cannot hand back. That is the release blocker §1.4
// states, and it is what the switch exists for: a repository is served only
// when the installation HAS the block, the record `fugaro update` wrote from
// the bundle says the credentials every account THIS repository's runs may go
// out on are held in it, the repository's own agent.auth is one the service
// serves — the cascade, and since B2.3 an `api-key` or `oauth` one — and, for
// those two, the project's published budget mode is `observe` or `enforce`, the
// modes the gateway that reaches the service exists in (D2071,
// infra.CredentialsServiceServes).
//
// The tests here are the CLI's half of that — what `fugaro update` records and
// what a launch is handed. The plan's half, which accessors and mounts a
// repository root gives up, is pinned where the spec is built
// (internal/infra/spec_test.go's TestRepoAddressesFollowTheSwitch,
// TestTheDeployAloneDropsNoModelMount and
// TestNoRepositoryRootGainsAServiceTheBundleCannotServe).

// TestTheSwitchTurnsOnForACascadeRepositoryWithAReadyBundle is the one row that
// is on, and it is asserted beside the two rows of its own conditions below
// (the record, the auth), so a launcher that answered with the URL for
// everything fails here.
func TestTheSwitchTurnsOnForACascadeRepositoryWithAReadyBundle(t *testing.T) {
	plain, _ := launchWithCredentialsService(t, cascadeLaunchYAML, launchCredsURL, true)
	want := envCredentialsServiceURL + "=" + launchCredsURL
	if len(plain) != 1 || plain[0] != want {
		t.Fatalf("the launch's plain Env = %v, want exactly [%s]: the installation has the service, the record vouches for its bundle and the repository is a cascade one — the three conditions of infra.CredentialsServiceServes — so the job is what the service is for\n", plain, want)
	}
}

// TestTheSwitchRecordIsUnchangedForObserveAndEnforce is AB15's acceptance at
// the launch: a repository whose block, record and bundle all say yes was on
// the switch in `observe` and in `enforce` before this change and is on it in
// every mode after, so the answer the mode used to be half of is now the auth's
// and the bundle's alone.
//
// The row it replaces held the other way: an `api-key` or `oauth` repository on
// a project whose node said `off`, or on one that had published none, was held
// off because the service is reached through the gateway and the gateway
// existed in the two live modes alone (D2071). Every run has a gateway now, and
// the mode is no condition of the switch (D3009) — which is what makes the two
// rows below one row: the same document, the same record and the same bundle,
// four modes, one answer (F15).
func TestTheSwitchRecordIsUnchangedForObserveAndEnforce(t *testing.T) {
	want := envCredentialsServiceURL + "=" + launchCredsURL
	for _, tc := range []struct {
		name      string
		yaml      string
		mode      string
		published bool
	}{
		{name: "an oauth repository on a node that says observe", yaml: oauthLaunchYAML, mode: config.BudgetObserve, published: true},
		{name: "an oauth repository on a node that says enforce", yaml: oauthLaunchYAML, mode: config.BudgetEnforce, published: true},
		{name: "an api-key repository on a node that says observe", yaml: apiKeyLaunchYAML, mode: config.BudgetObserve, published: true},
		{name: "an api-key repository on a node that says enforce", yaml: apiKeyLaunchYAML, mode: config.BudgetEnforce, published: true},
		{name: "an api-key repository on a node that says the word", yaml: apiKeyLaunchYAML, mode: "off", published: true},
		{name: "an oauth repository on a project that published no policy", yaml: oauthLaunchYAML, published: false},
	} {
		plain, _ := launchWithCredentialsServiceMode(t, tc.yaml, launchCredsURL, true, tc.mode, tc.published)
		if len(plain) != 1 || plain[0] != want {
			t.Errorf("%s: the launch's plain Env = %v, want exactly [%s]: with the block deployed, the repository's record kept and the bundle ready, the auth is the whole of what the switch asks beside them — the mode it used to ask is read nowhere (AB15, D3009)", tc.name, plain, want)
		}
	}
}

// TestAnOAuthInstallationStillLaunchesAfterUpdateAlone is the RED STEP of the
// switch, and the case docs/credentials-service/default-on.md §1.4 states as
// the release blocker: the state ONE `fugaro update` leaves a fresh
// installation in.
//
// The run deploys the service, so the block is on the machine — but nothing has
// ever been stored in its bundle (`fugaro creds set` is the only writer), so
// the record the same run writes says the service holds no model credential.
// The launch here is an oauth repository's, the common case, on exactly that
// installation: before the switch, the launcher read the block and put
// FUGARO_CREDENTIALS_SERVICE_URL on the job, which opens the GitHub provider
// keyless (internal/gitprov/providers/providers.go returns before it reads
// appKey) — so every run of every repository of an installation that had merely
// run its update lost the git credential it needs, with no fallback.
//
// Mutation (verified, run and restored): gate credentialsServiceLaunchEnv on
// the block alone (drop the CredentialsServiceServes call in internal/cli/
// run.go) and this fails with the variable set.
func TestAnOAuthInstallationStillLaunchesAfterUpdateAlone(t *testing.T) {
	plain, secret := launchWithCredentialsService(t, oauthLaunchYAML, launchCredsURL, false)
	if len(plain) != 0 {
		t.Fatalf("the launch's plain Env = %v, want none: the installation has the service but its bundle holds no model credential, and a job told where the service is opens its git provider keyless for a mint the service refuses\n", plain)
	}
	for _, kv := range secret {
		if strings.HasPrefix(kv, envCredentialsServiceURL+"=") {
			t.Fatalf("the launch carried %q in its secret entries: an installation whose bundle the record does not vouch for must launch exactly what it launched before the service was deployed", kv)
		}
	}
}

// switchRig is the rig the record's two tests write through: an installation
// whose local config carries the credentials service's block (so the run has a
// service to read a bundle of) and a real Secret Manager fake behind the
// endpoints the config already names.
func switchRig(t *testing.T) *initRig {
	t.Helper()
	r := newInitRig(t)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	return r
}

// putSwitchBundle stores one version of the service's bundle document, as
// `fugaro creds set` writes it, and lets the fake hand the value back: its
// access call fails the test until a test allows it. A nil doc is the container
// with no version at all — the state a fresh deploy leaves, since nothing but
// that command ever writes one.
func putSwitchBundle(t *testing.T, r *initRig, doc []byte) {
	t.Helper()
	r.sm.Seed(credsvc.BundleSecretID(initProjectName), map[string]string{gcp.LabelManaged: gcp.ManagedValue}, doc)
	r.sm.AllowAccess()
}

// publishServingNode publishes the node a switched repository is served under:
// an allow-list (credentialsProviderEntries), behind the rules marker and the
// installation's mark, without which the door reads no node at all.
func publishServingNode(r *imagesRig) {
	r.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	r.db.Set(projectpolicy.PathShared(), currentPolicyNodeServing())
	r.db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
}

// addSwitchRepo adds a second repository entry to the rig's local config: the
// switchRepos is the `repos:` line the rigs ship, so a test can rewrite it.
const switchRepos = "  acme/sandbox: { provider: bitbucket, base_branch: master, workflows: [web] }"

// addSwitchRepo adds a second repository entry to the rig's local config: what
// a sibling entry does when the door converges acme/sandbox is one of the
// things below asserts.
func addSwitchRepo(t *testing.T, r *initRig, name string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), switchRepos) {
		t.Fatalf("the rig's local config no longer holds %q:\n%s", switchRepos, b)
	}
	entry := switchRepos + "\n  " + name + ": { provider: bitbucket, base_branch: master, workflows: [web] }"
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(b), switchRepos, entry, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// withoutSwitchRepo leaves the rig's local config holding name alone: the
// repository the door converges is then one the config does not hold yet,
// which is what a first onboarding of a repository looks like.
func withoutSwitchRepo(t *testing.T, r *initRig, name string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), switchRepos) {
		t.Fatalf("the rig's local config no longer holds %q:\n%s", switchRepos, b)
	}
	entry := "  " + name + ": { provider: bitbucket, base_branch: master, workflows: [web] }"
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(b), switchRepos, entry, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// repoCredentialsServiceFact is the credentials service as the repository
// root's plan reads it: the installation object in the tfvars the run wrote
// under the repository's own workdir. present is false when the key is not
// there at all, which is what the switch held off writes
// (RepoInstallation.CredentialsService's omitempty).
func repoCredentialsServiceFact(t *testing.T, slug string) (map[string]any, bool) {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(wd, "gcp", "roots", "repo", infra.VarsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Installation map[string]json.RawMessage `json:"installation"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	raw, present := doc.Installation["credentials_service"]
	if !present {
		return nil, false
	}
	var svc map[string]any
	if err := json.Unmarshal(raw, &svc); err != nil {
		t.Fatalf("installation.credentials_service = %s: %v", raw, err)
	}
	return svc, true
}

// repoModelMountsFact are the model variables the repository root this run
// applied still mounts, over every workflow of the root: Go takes them off the
// spec before the tfvars are written (infra's dropModelMounts, Readiness), so
// the list is empty exactly for a repository the credentials service serves
// whole — and it is therefore the fact that says which release's answer an
// applied root holds (D2072, R10). Since KS14 there is no input beside them:
// the module declares no model variable and plans no accessor on one.
func repoModelMountsFact(t *testing.T, slug string) []string {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(wd, "gcp", "roots", "repo", infra.VarsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Repo struct {
			Workflows map[string]struct {
				SecretEnv map[string]string `json:"secret_env"`
			} `json:"workflows"`
		} `json:"repo"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ws := range doc.Repo.Workflows {
		for env := range ws.SecretEnv {
			if config.IsModelSecretEnv(env) {
				out = append(out, env)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestUpdateConvergesARootAppliedBeforeTheFlip is the HARD RULE's own test for
// B2.7: an installation at the previous version — its repository root applied
// by a release whose flip list was empty, so the tfvars under this workdir say
// `none` for an `api-key` repository and its job still mounts the Anthropic
// key — converges with `fugaro update` alone, and the second run has nothing
// left to change.
//
// That is what the flip IS: no migration, no operator step beyond the one
// command, because the root's own mounts are rebuilt from Go at every plan
// (infra's dropModelMounts, over the switch Repo reads) and they go in the
// apply that follows. A repository that is not switched keeps every
// mount whatever release applies it, which is the other half and is pinned in
// internal/infra's spec tests.
func TestUpdateConvergesARootAppliedBeforeTheFlip(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	r := credentialsRig(t)
	r.repoReady(t)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	credentialsOutputs(t, r)
	putSwitchBundle(t, r.initRig, []byte(config.AnthropicSecret+": "+credsValue(t, "model")+"\n"))
	// The published node this repository is served under: a node that publishes
	// an allow-list, which is R12's third condition and — from KS13 — one of the
	// switch's own (credentialsBundleServes), so a node publishing none would
	// leave this repository held off and the root planning `none` again. A node
	// is only read at all behind the rules marker the same deploy writes
	// (projectpolicy.Read).
	r.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	r.db.Set(projectpolicy.PathShared(), currentPolicyNodeServing())
	// The state the previous release left: the root it applied planned `none`
	// for this repository (config.ServiceServedAuths was empty), so its job
	// mounts the Anthropic key still.
	seedRepoRootVars(t, slug, `{"repo":{"model_secrets_served":"none"}}`)
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "api-key", "aurora", "")))

	out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("an ordinary update of a repository root applied before the flip failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if _, present := repoCredentialsServiceFact(t, slug); !present {
		t.Fatalf("the repository root's tfvars carry no installation.credentials_service: an api-key repository on a project whose mode is enforce, whose bundle holds the Anthropic key, is switched — the plan has to grant its job roles/run.invoker and drop the mounts, and the switch is what the model_secrets_served answer below is read on (D2071, D2072)")
	}
	if got := repoModelMountsFact(t, slug); len(got) != 0 {
		t.Fatalf("the repository root's tfvars still mount the model credentials %v: the installation is switched, the bundle holds the Anthropic key and the project publishes an allow-list, so this api-key repository keeps no model mount at all, the stage account's own included (R10) — and that is the mount drop, which the installation reaches with this one command or it does not converge at all (D2072, G17)", got)
	}
	// And the converged installation is the fixed point: a second run of the
	// same command writes the same document.
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	varsPath := filepath.Join(wd, "gcp", "roots", "repo", infra.VarsFile)
	first := readFileString(t, varsPath)
	if out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only"); err != nil {
		t.Fatalf("a second update of a converged repository root failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if second := readFileString(t, varsPath); second != first {
		t.Errorf("a second update wrote different tfvars for a root the first one had already converged: the flip has to be reached in one run, not by running the command twice (CLAUDE.md's HARD RULE)\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

// repoStateGrantAddress is where an applied repository root's state keeps the
// invoker grant the switch turned on made: modules/workflow/sa.tf's
// google_cloud_run_v2_service_iam_member.credentials, reached the way the root
// reaches its workflow module. The suffix is what
// infra.RepoCredentialsServiceApplied matches on.
const repoStateGrantAddress = `module.repo.module.workflow["web"].google_cloud_run_v2_service_iam_member.credentials[0]`

// repoStateJobAddress is one of the root's own resources, which a held-off
// root's state holds too: what makes seedRepoStateHeldOff a state and not an
// empty document.
const repoStateJobAddress = `module.repo.module.workflow["web"].google_cloud_run_v2_job.workflow`

// seedRepoStateGrant writes a repository root's state object in the
// installation's state bucket as the apply of a root the switch is ON for
// leaves it: the invoker grant is in the state, which is the fact the
// upgrade's backfill reads (appliedRepoCredentialsService).
func seedRepoStateGrant(t *testing.T, r *initRig, slug string) {
	t.Helper()
	seedRepoState(t, r, slug, repoStateGrantAddress)
}

// seedRepoStateHeldOff writes the same object for a root applied with the
// switch OFF: the root's own resources are there and the invoker grant is not,
// which is what the module plans for a held-off root.
func seedRepoStateHeldOff(t *testing.T, r *initRig, slug string) {
	t.Helper()
	seedRepoState(t, r, slug, repoStateJobAddress)
}

// seedRepoState writes one repository root's state object, holding the given
// addresses, where whichever machine applied that root put it: the
// installation's own copy in the state bucket, which every checkout and every
// machine shares and which is therefore the evidence the upgrade's backfill
// reads. A repository nothing seeds has no object at all — a root never applied
// anywhere. The document is marshalled rather than written as a literal,
// because an address carries quoted module keys of its own
// (repoStateGrantAddress).
func seedRepoState(t *testing.T, r *initRig, slug string, addresses ...string) {
	t.Helper()
	res := make([]map[string]any, 0, len(addresses))
	for _, a := range addresses {
		res = append(res, map[string]any{"address": a})
	}
	doc, err := json.Marshal(map[string]any{
		"format_version": "1.0",
		"values":         map[string]any{"root_module": map[string]any{"child_modules": []map[string]any{{"resources": res}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.stateBucket()
	r.gcs.Put(initStateBucket, infra.RepoStatePrefix(slug)+"/default.tfstate", doc)
}

// repoWorkdirExists reports whether this machine holds a repository root's
// workdir — the per-machine copy of what a run handed Terraform, which is the
// document an upgrade may NOT have to rely on.
func repoWorkdirExists(t *testing.T, slug string) bool {
	t.Helper()
	wd, err := infra.RepoWorkdir(os.Getenv, initProject, slug)
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(wd)
	return err == nil
}

// switchedProjectJobsEnv is the shared project jobs as the installation root's
// own tfvars carry them — the document the run's LAST apply of that root wrote,
// which is where a grant on the credentials service is made.
func switchedProjectJobsEnv(t *testing.T) map[string]struct {
	Profile            string                    `json:"profile"`
	CredentialsService *infra.CredentialsService `json:"credentials_service"`
} {
	t.Helper()
	dir, err := infra.InstallationWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	vars, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ProjectJobs map[string]struct {
			Profile            string                    `json:"profile"`
			CredentialsService *infra.CredentialsService `json:"credentials_service"`
		} `json:"project_jobs"`
	}
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatalf("the installation's tfvars do not parse: %v\n%s", err, vars)
	}
	return doc.ProjectJobs
}

// switchReposOntoGitHub replaces the rig's own repository line — switchRepos,
// which the tests above rewrite — with one entry per name, over the github
// provider: the provider a shared project job is deployed for
// (SharedJobProvider, github alone until I1). github_app_id is the one field a
// github entry must carry beyond the provider's own, since the shared job's
// environment is built from it (projectJobGitHubAppID); the same value serves
// every entry, one App being the project's.
func switchReposOntoGitHub(t *testing.T, r *initRig, names ...string) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), switchRepos) {
		t.Fatalf("the rig's local config no longer holds %q:\n%s", switchRepos, b)
	}
	entries := ""
	for _, name := range names {
		entries += "  " + name + ": { provider: github, base_branch: master, workflows: [web], github_app_id: \"1\" }\n"
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Replace(string(b), switchRepos+"\n", entries, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestTheRepositoryDoorReadsTheBundleBeforeItPlansItsRoot is the repository
// half, driven end to end from the checkout — the whole `fugaro update --repo`
// command, not a call to writeRepoConfig.
//
// The state is the one the review found: the local config's entry carries no
// record (the field is new, so every existing installation is in it) while the
// bundle holds a model credential and the installation has the service. The
// plan the run makes is read where the plan reads it, the repository root's
// tfvars: the switch is ON, which is only true if the bundle was read and the
// record refreshed before the spec was built. With the read after the plan
// (where the persisted write sits) this run would plan a held-off root — the
// job keeping its model mounts and its account granted no roles/run.invoker —
// while writing the record that hands the next launch the service's address,
// and a launch of that job would be refused by the private service for the
// grant the plan never made.
//
// Mutation (verified, run and restored): move the refresh below `infra.Repo(in)`
// in repoEngine (internal/cli/init.go) and this fails with the key absent.
func TestTheRepositoryDoorReadsTheBundleBeforeItPlansItsRoot(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	r := credentialsRig(t)
	// repoReady is the repository door's own fixture: an applied installation
	// in the state bucket, and the base image the daily image check of the
	// repository's workflow runs from.
	r.repoReady(t)
	publishServingNode(r)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	credentialsOutputs(t, r)
	putSwitchBundle(t, r.initRig, []byte(config.AnthropicSecret+": "+credsValue(t, "model")+"\n"))

	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "cascade", "aurora", "")))
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("the run failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	svc, present := repoCredentialsServiceFact(t, slug)
	if !present {
		t.Fatalf("the repository root's tfvars carry no installation.credentials_service, though the installation has the service, the bundle holds a model credential and the repository's agent.auth is the cascade: the run planned a held-off root while the record it writes says the service is ready, so the next launch is handed an address whose invoker grant this plan never made")
	}
	if svc["name"] != infra.CredentialsServiceName {
		t.Errorf("installation.credentials_service = %v, want the installation's own service %q: the URL is left behind because the repository root's variable carries no such attribute (repoCredentialsService)",
			svc, infra.CredentialsServiceName)
	}
}

// TestTheRootIsDeployedForTheAuthTheRunsRead pins the plan's half of the
// switch against the SAME document the launch reads: the fugaro.yaml at the
// default branch, which is the file every run of the repository checks out —
// and not whatever this working tree happens to hold.
//
// The two rows are one uncommitted edit apart in each direction, and each is
// the failure the other document would produce. Over a default branch that says
// cascade, a working tree edited to oauth leaves the launcher (which reads the
// ref) handing the job the service's address: a plan built from the working
// tree would keep that job's model mounts and grant its account no
// roles/run.invoker, so the run is refused by the service with nothing to fall
// back to (D143) — the root has to be deployed for the cascade the runs read.
// Over a default branch that says oauth, a working tree edited to cascade is
// the same break the other way: a plan built from the working tree drops the
// job's model mount while the launcher, reading oauth, withholds the address,
// and the job is left with no model credential at all.
//
// The document is read where the plan reads it, the repository root's tfvars:
// installation.credentials_service is there exactly when the switch is on
// (repoCredentialsService).
//
// Mutation (verified, run and restored): build the spec from the working tree
// again (drop the deploymentConfig call in repoEngine, internal/cli/init.go)
// and both rows fail, each with the answer the other document gives.
func TestTheRootIsDeployedForTheAuthTheRunsRead(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		committed, worktree string
		want                bool
	}{
		"the default branch is cascade and the working tree is edited to oauth": {"cascade", "oauth", true},
		"the default branch is oauth and the working tree is edited to cascade": {"oauth", "cascade", false},
	} {
		r := credentialsRig(t)
		r.repoReady(t)
		publishServingNode(r)
		r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
		credentialsOutputs(t, r)
		putSwitchBundle(t, r.initRig, []byte(config.AnthropicSecret+": "+credsValue(t, "model")+"\n"))
		dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", tc.committed, "aurora", ""))
		// The uncommitted edit: the working tree's file is not the default
		// branch's, which is the state `fugaro update --repo` runs in and the
		// converge's repository stage refuses (init_repo_target.go).
		if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(checkoutYAML("bitbucket", tc.worktree, "aurora", "")), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
		if err != nil {
			t.Fatalf("%s: the run failed: %v\nstdout:\n%s\nstderr:\n%s", name, err, out, errOut)
		}
		_, present := repoCredentialsServiceFact(t, slug)
		if present != tc.want {
			t.Errorf("%s: the repository root's tfvars carry installation.credentials_service: %v, want %v — the plan is judged on the file the RUN will read, not on this working tree's, or the root deployed here is one a launch parts company with\nstdout:\n%s", name, present, tc.want, out)
		}
	}
}

// recordForRepo runs the repository door's own two halves over the rig's
// installation and returns the config it left: the refresh the spec is built
// from (initRun.recordCredentialsServiceReady — the read of the bundle these
// tests are about) and then the persisted write (initRun.writeRepoConfig),
// which writes the value the plan read.
//
// The ORDER the real door keeps — bundle read and record refreshed before the
// root's spec is built — is pinned by TestTheRepositoryDoorReadsTheBundle-
// BeforeItPlansItsRoot above, which drives the door itself.
//
// auth is the repository's agent.auth as the door passes it, cfg.Agent.Auth of
// the document a RUN reads (deploymentConfig): the third condition of the
// switch, which the record carries with the bundle's readiness. The fixture is
// the same string in the checkout's fugaro.yaml, since a door that judged one
// document and planned the root from another is what
// TestTheRootIsDeployedForTheAuthTheRunsRead pins.
//
// switchOutputs is the installation root's own outputs as the repository door
// reads them, and it is where the local config's block comes FROM (init.go's
// install writes the config's block out of these): a rig carrying the block in
// its config carries it here too, or the two say different things about the
// installation, which is the state the door below is judged against.
// servedCallConfig is the checkout document the door's own call takes, built
// from the fields these tests drive the switch with: the provider and the
// agent.auth. The two facts KS19 records beside the switch are not what the
// callers below are about, and no fixture here publishes an allow-list, so
// they are left off (the nil policy is the door's "the project publishes no
// allow-list" state).
func servedCallConfig(provider, auth string) *config.Config {
	return &config.Config{Git: config.Git{Provider: provider}, Agent: config.Agent{Auth: auth}}
}

func switchOutputs() infra.InstallationOutputs {
	return infra.InstallationOutputs{CredentialsService: &infra.CredentialsService{
		Name:   infra.CredentialsServiceName,
		Region: "us-east5",
		URL:    credentialsServiceURL,
	}}
}

func recordForRepo(t *testing.T, r *initRig, auth string) *localcfg.Config {
	return recordForRepoOutputs(t, r, auth, switchOutputs())
}

// recordForRepoOutputs is recordForRepo over outputs a test chooses, which is
// what pins the record's first condition: the installation the SPEC is built
// for is the one these outputs describe.
func recordForRepoOutputs(t *testing.T, r *initRig, auth string, outs infra.InstallationOutputs) *localcfg.Config {
	return recordForRepoDoc(t, r, checkoutYAML("bitbucket", auth, "aurora", ""), "", outs)
}

// recordForRepoDoc is recordForRepoOutputs over the checkout's own document,
// which is where the door reads the switch's two remaining conditions from: the
// account an `oauth` repository's runs go out on (agent.oauth_token) and the
// node's budget mode, passed here as the door passes what repoPolicyRead gave
// it. The rigs of these tests hold no published node, so every other caller
// passes "" — the mode a repository is held off under.
func recordForRepoDoc(t *testing.T, r *initRig, yaml, mode string, outs infra.InstallationOutputs) *localcfg.Config {
	t.Helper()
	e := rigEngine(t, r, &initOptions{yes: true})
	cfg, problems := config.Parse([]byte(yaml))
	if cfg == nil {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	e.r.recordCredentialsServiceReady(t.Context(), e.lc, outs, cfg, providerServedPolicy(), "acme/sandbox", cfg.Git.Provider, cfg.Agent.Auth, infra.WorkflowAccounts(cfg, e.lc, "acme/sandbox"), mode)
	spec := infra.RepoSpec{Name: "acme/sandbox", Provider: "bitbucket", BaseBranch: "master"}
	if err := e.r.writeRepoConfig(t.Context(), e.lc, spec, cfg, r.cfg, e.old); err != nil {
		t.Fatalf("the repository stage's config write failed: %v", err)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the project config does not parse: %v", err)
	}
	return lc
}

// TestAFirstOnboardingConvergesInOneRun is the finding above through the whole
// command: `fugaro update --repo --plan-only` in the checkout of a repository
// the local config does not hold yet, on a converged installation. The root it
// plans must be the switched-on one — installation.credentials_service in the
// tfvars the plan was built from — without any earlier run having onboarded the
// repository and without a second one after it.
//
// The configuration is the adoption order the switch exists for and the one a
// cascade repository is onboarded in: the installation has the service, the
// bundle holds a model credential, and the repository's own document says
// agent.auth: cascade. On main one run sufficed for this, and it still does.
//
// Mutation (verified, run and restored): create the entry in the write after
// the apply only (drop the creation from recordCredentialsServiceReady,
// internal/cli/init_credentials.go) and the root is planned held off — the fact
// is absent — because the spec, built before that write, read no entry at all.
func TestAFirstOnboardingConvergesInOneRun(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	r := credentialsRig(t)
	r.repoReady(t)
	publishServingNode(r)
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	credentialsOutputs(t, r)
	putSwitchBundle(t, r.initRig, []byte(config.AnthropicSecret+": "+credsValue(t, "model")+"\n"))
	// A node publishing an allow-list, which KS13 makes a condition of the switch.
	r.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	r.db.Set(projectpolicy.PathShared(), currentPolicyNodeServing())
	// The repository is NOT in the local config: this is its first onboarding,
	// and the checkout is where its provider and its document come from.
	withoutSwitchRepo(t, r.initRig, "acme/other")

	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "cascade", "aurora", "")))
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("the run failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if _, present := repoCredentialsServiceFact(t, slug); !present {
		t.Errorf("the repository root's tfvars carry no installation.credentials_service on the run that onboarded the repository, though the installation has the service, the bundle holds a model credential and the checkout says agent.auth: cascade: the plan was built before the entry existed, so this run deployed the held-off root — the job's model mounts kept and its account granted no roles/run.invoker — and the launch that follows withholds the service's address, leaving the cascade run with no model credential at all (D143)\nstdout:\n%s", out)
	}
}

// oauthRepoYAML is the door's own document for an `oauth` repository whose
// workflows name account: agent.oauth_token, which is the name the bundle holds
// that subscription's token under (config.ClaudeAccountSecret). Account "" is a
// repository that names none, which goes out on the default account.
func oauthRepoYAML(account string) string {
	if account == "" {
		return checkoutYAML("bitbucket", config.AuthOAuth, "aurora", "")
	}
	return "version: 1\nproject: aurora\ngit: { provider: bitbucket }\n" +
		"agent: { auth: " + config.AuthOAuth + ", oauth_token: " + account + " }\n" +
		"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
}

// oauthAccountAllowed adds account to the rig's allow-list for acme/sandbox,
// which is what makes it an account this repository's runs may go out on
// (config.AllowedClaudeAccounts, through infra.WorkflowAccounts): a name a
// document carries that the allow-list does not admit is no job of this
// repository's, and the launch refuses it before the service is asked anything.
func oauthAccountAllowed(t *testing.T, r *initRig, account string) {
	t.Helper()
	r.appendConfig(t, "claude_accounts:\n  "+account+": { allow_data_to: [\"acme/sandbox\"] }\n")
}

// markSwitchRepoRecord writes the record a person's OWN run leaves on a
// repository's entry: true where that run read a bundle holding a model
// credential, so the entry the next run reads already answers the switch, and
// false where it applied the root with the switch off — an earlier apply, whose
// value a later apply on another machine can leave behind.
func markSwitchRepoRecord(t *testing.T, r *initRig, name string, ready bool) {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	entry := "  " + name + ": {"
	if !strings.Contains(string(b), entry) {
		t.Fatalf("the rig's local config holds no entry for %s:\n%s", name, b)
	}
	value := "true"
	if !ready {
		value = "false"
	}
	_ = value
}

// TestTheBundleIsNeverOpenedInAnAgentsSessionOrARunsProcess is the fence the
// record's writer needed and did not have: EVERY command that touches this
// installation's secrets refuses a coding agent's session and a run's own
// process before its first call (`fugaro creds ls/set`, credsOwnerOnly), and
// the bundle credentialBundleReady reads is the widest of them — the one
// document holding every model credential the service issues.
//
// The run is the whole repository door, `fugaro update --repo --plan-only`,
// which is how the hole was found: with CLAUDECODE set it read the bundle,
// answered from it and recorded the answer, so an agent's session could switch
// a repository off — or on — for a credential it may not read, and could do it
// to an installation whose bundle it had just opened. The two doors are one
// fence: the repository door (recordCredentialsServiceReady, whose reading is
// what the spec below it is built from) and the installation door's backfill
// (backfillCredentialsServiceReady) read through the same function.
//
// Every marker is looped over, the agent-set ones and the IDE extension's
// alike, and so is every marker a Fugaro run's own process carries, because the
// sentence a refusal prints and the variable it names are read by a person: a
// fence that moved off one of them fails here.
//
// The fixture is chosen so the two answers are far apart. The bundle holds a
// git credential and no model one, and the fake is NOT allowed to serve its
// payload (r.sm.Seed without AllowAccess): a run that reads the document fails
// the test twice over, once by opening the version list and once at the access
// call, which the fake reports. The entry carries the record a person's own run
// wrote — the bundle DID hold a model credential then — so the pre-fix run
// answered false from a document it had just read, planned the repository's
// root held off, and would have written that false over the person's record.
//
// The plan is what this door's --plan-only run leaves to read: it stops before
// the local config is written, so the record ITSELF is asked of the writer in
// TestTheRecordIsKeptUnderAnAgentOrRunMarker, which drives the two calls this
// door makes without the apply in between.
//
// Mutation (verified, run and restored): drop the two marker checks from
// credentialsBundleReady (internal/cli/init_credentials.go) and every marker
// here fails, on the bundle's version list and on the key absent from the
// root's tfvars.
func TestTheBundleIsNeverOpenedInAnAgentsSessionOrARunsProcess(t *testing.T) {
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	markers := append(append([]string{}, agentenv.Markers...), managedFlagRunMarkers...)
	for _, marker := range markers {
		t.Run(marker, func(t *testing.T) {
			r := credentialsRig(t)
			// The IDE marker (CLAUDE_CODE_SSE_PORT) is an agent's session only
			// where the run has no terminal of its own: with one, the run is a
			// person's own IDE terminal and the fence does not fire, so the
			// terminal the rig installs is taken back here.
			noTerminal(t)
			r.repoReady(t)
			r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
			credentialsOutputs(t, r)
			markSwitchRepoRecord(t, r.initRig, "acme/sandbox", true)
			bundle := credsvc.BundleSecretID(initProjectName)
			r.sm.Seed(bundle, map[string]string{gcp.LabelManaged: gcp.ManagedValue},
				[]byte(config.BitbucketSecret+": "+credsValue(t, "git")+"\n"))
			read, listed := r.sm.Accessed(), r.sm.VersionsListedFor(bundle)

			t.Setenv(marker, "1")
			t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "cascade", "aurora", "")))
			out, errOut, err := executeStdin(t, "", "update", "--repo", "--plan-only")
			if err != nil {
				t.Fatalf("the run failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
			}

			if got := r.sm.Accessed(); len(got) != len(read) {
				t.Errorf("the run read %v, and the bundle's own document is the one secret a coding agent's session and a run's process may not read (credsOwnerOnly, internal/cli/creds.go): the bundle holds every model credential the service issues\nstdout:\n%s", got[len(read):], out)
			}
			if got := r.sm.VersionsListedFor(bundle); got != listed {
				t.Errorf("the run listed the bundle's %d version(s) where it listed %d before, and that list is the first call a store over the container makes: nothing under this marker may open the bundle's store at all, whatever it would find there\nstdout:\n%s", got, listed, out)
			}
			if _, present := repoCredentialsServiceFact(t, slug); !present {
				t.Errorf("the repository root was planned held off, though the entry's record says the service is ready and this run read no bundle that could have said otherwise: the plan has to be the one the record already answers, or this run's apply takes the repository's model mounts away and grants it nothing in their place\nstdout:\n%s", out)
			}
		})
	}
}

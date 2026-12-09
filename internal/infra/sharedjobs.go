package infra

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// The job facts a project's jobs are answered from that the job model and the
// per-account deployer both use, kept in their own file so that removing the
// per-account deployer (job-model J5d-b) leaves the job model's answers
// standing.

// ImplicitReviewProfile is the profile segment of the installation's implicit
// default review-only jobs (implicitReviewVariant): the ONE review job a project
// has per provider whether or not it declares a profile, deployed for the
// default Claude account. (profile, provider, account) is what the credentials
// service admits a review caller by, so the three segments are the row this
// deployer writes into the service's own table and the one piece 2 of C1
// derives the service's admitted set from, and they are named here rather than
// spelled twice: the account is config.DefaultClaudeAccount, the account a
// review variant's own name spells "default" for (config.ReviewVariantAccount).
//
// It is projectpolicy.DefaultProfileName, the profile a workflow that names
// none runs on: the job serves the repositories of a project that declares no
// profile at all, so it can stand under no other name — and a project whose
// profiles are all Bitbucket ones has no profile that could name it either.
const ImplicitReviewProfile = projectpolicy.DefaultProfileName

// SharedJobProvider reports whether a shared project job serves that git
// provider kind, and it is the one place the answer lives: the deployer
// (ProjectJobs, which skips a profile of a provider it does not serve) and the
// launcher (internal/cli's launchProjectJobFor, which keeps such a repository
// on its per-repository job) both ask it, so the job a launch computes is
// always a job this package deployed.
//
// A skipped profile is not a refused one: the profile is a document the policy
// carries, and skipping it here is what makes "no job is deployed for it" true
// rather than an installation `fugaro update` refuses whole.
//
// Both provider kinds a shared job serves are here since I1
// (docs/shared-jobs-default): the Bitbucket path is built and tested (a job
// that mounts no token and requires the credential proxy, D2302), and the
// tasks of its slice merged behind this list so that a release cut midway
// changed nothing for a Bitbucket project. Admitting a provider here is the
// one-line change that puts its path in service — a provider admitted here is
// served by that path, and this predicate is what tells the launcher the job
// it computed exists.
//
// Every kind of config.Providers is answered — the list is the kinds a
// repository may use — and the test beside this file pins that the two agree,
// so a provider added to that list is not silently given a shared job by a
// forgotten line here.
func SharedJobProvider(provider string) bool {
	return slices.Contains(sharedJobProviders, provider)
}

// sharedJobProviders are the provider kinds a shared project job serves
// (SharedJobProvider). It is a list rather than a comparison so that the test
// can walk it, and it holds kinds of config.Providers. Bitbucket joined it in
// I1, once the credentials service paired a shared job (S2), the runner ran
// one (S3) and the launcher chose one (S4) — a provider admitted before those
// landed would deploy jobs nothing could run on.
var sharedJobProviders = []string{"github", "bitbucket"}

// CredentialsServiceServesProfile is that same answer for a reader outside the
// deployer, and there is exactly one: the launcher, which judges a launch on a
// shared project job with the answer its drop was taken on
// (internal/cli's credentialsServiceLaunchEnv, B5.7). The drop is the
// profile's — a shared job is ONE job for every repository a profile serves,
// so one switched repository takes the model mounts off every repository's
// runs on it — and the address each of those runs is handed has to be the
// profile's for the same reason: judged per repository, a repository of a
// served profile whose own record says off (or whose document the launching
// machine cannot read at all) would be handed no address and would have no
// mount to fall back on either, and its run would die at its first model call
// (G17, D143). So this is the deployer's function, exported, and never a
// second spelling of it: the two answers are one answer, and a profile the
// switch holds off keeps every mount and every accessor on both sides (G9,
// D147).
//
// The launcher asks it of the same two facts the deployer does — the config's
// per-repository records and the profile's own definition — and of no third
// one: a launch on a shared job is judged by the profile even where this
// machine cannot read the repository's document at all, which is a state the
// per-repository path does need a document for. What it does beside this answer
// is not a second one: the installation's URL has to be there to hand anything
// at all, and a run whose auth the service does not serve is told nothing
// whatever the profile says, because it reads none of the service's credentials
// and the address would move its git traffic onto a mint it does not need.
func CredentialsServiceServesProfile(lc *localcfg.Config, pr config.JobProfile) bool {
	if lc == nil || lc.CredentialsService == nil {
		return false
	}
	for _, key := range slices.Sorted(maps.Keys(lc.Repos)) {
		entry := lc.Repos[key]
		if entry.Provider != pr.Provider {
			continue
		}
		canonical, err := projectpolicy.Canonical(entry.Provider, key)
		if err != nil {
			continue
		}
		if len(pr.AllowRepos) > 0 && !projectpolicy.AdmitRepo(pr.AllowRepos, canonical) {
			continue
		}
		return true
	}
	return false
}

// projectJobImage is the image every shared job of this project runs: the
// project's own answer for a job that names no catalog entry and needs no tag,
// which is what catalog.JobImage gives the empty request (D1900, IS1) — the
// catalog's default entry when the project marks one, and the installation's
// base image when it marks none, which is the image these jobs were deployed
// with before the catalog decided anything.
//
// A profile has no image field (R1), so the catalog's default is the only
// place a project states which image its shared jobs run, and `fugaro update`
// writes one on the pinned base image (D2305) so that a project has an entry
// its jobs run and a place to curate a baked image into. Asking the one
// resolver here rather than spelling the base image is what keeps the
// deployer, the launcher, doctor and the image commands on one answer about
// which image a project's jobs run (F21): the shared job's image and the
// per-repository job's are two answers to the same question, and a second
// spelling of the default in this file is how they would come apart.
//
// The references are this deployer's own, exactly as repoCtx's are: the
// installation's base image stands for both the base and the repository
// reference, because a shared job belongs to no repository and has no derived
// image of its own, and an entry's image is the reference the catalog build
// pushes it to (repoCtx.catalogImage's rule, written once below).
func projectJobImage(lc *localcfg.Config) (string, error) {
	host, err := RegistryHost(lc)
	if err != nil {
		return "", err
	}
	base := lc.BaseImage(config.BaseKind)
	sel, err := catalog.JobImage(catalog.ImageRequest{Catalog: lc.ImageCatalog, Backend: catalog.Backend(lc.Backend())})
	if err != nil {
		return "", userErr("the project's image for its shared jobs: %v", err)
	}
	return sel.Image(catalog.Images{
		Base:    base,
		Repo:    base,
		Catalog: func(e config.Entry) string { return catalogEntryImage(host, gcp.SharedRegistryRepoID(), e) },
	}), nil
}

// ProjectJobImage is projectJobImage for a caller outside this package: the
// one fact the retirement of a repository's whole root asks of S10 (D2305,
// M2's structural precondition). A project whose image does not resolve has no
// shared job a repository could run on, so the retirement would take away the
// only job the repository has -- which is the whole reason the precondition is
// asked of this resolver and of no copy of it.
func ProjectJobImage(lc *localcfg.Config) (string, error) { return projectJobImage(lc) }

// catalogEntryImage is where a catalog entry's image is (D1152): a prebuilt
// entry's own reference, and otherwise the installation's one shared registry,
// one image per entry, named catalog-<entry> with the moving :latest tag a job
// spec names. It is repoCtx.catalogImage's rule and the same function, so that
// the reference a repository's job runs and the reference a shared job runs
// cannot come apart.
func catalogEntryImage(registryHost, sharedRegistry string, e config.Entry) string {
	if e.Source.Kind == config.SourceImage {
		return e.Source.Image
	}
	return registryHost + "/" + sharedRegistry + "/" + catalogImagePrefix + e.Name + ":latest"
}

// projectJobEnv is the installation's half of a project job's plain
// environment: its identity, the budget backend's address and web key, and the
// mode the installation's own config names, and nothing else. ProjectJobs adds
// the two values that follow from the profile and the job — the GitHub App's
// ID (non-secret, owner ruling of 2026-10-17) and runner.SecretEnvsVar, the
// list of variables that job's secrets are mounted as.
//
// It is deliberately *not* budgetEnv, which sets per-repository values too
// (the model routes, the price overrides and the model allow-list, each cut to
// one repository): a project job is shared, so those are the published
// policy's, and a run reads them from the node (internal/runner's
// resolvePolicy) rather than from its own environment, which a launcher would
// otherwise be able to write — a route there names the host a repository's
// code and the profile's provider key go to, and a price is the cap's own
// arithmetic. The token ceiling and the cap are the node's the same way. What
// stays is what belongs to the installation (D11, plan
// task 1.4 step 1): a job deployed without the two backend variables cannot
// read the project's policy at all, and the mode it names is the
// installation's own — the fallback for a run whose policy node is absent
// (AB5, F20, P3), while the mode a run really runs under is the published
// policy's, which is stricter.
//
// vertex is the installation's own Vertex setting — the same one that becomes
// the job's Vertex grant, and the same one a per-repository workflow reads at
// spec.go's own `if ws.Vertex` — so a job granted roles/aiplatform.user also
// carries the project and region under Vertex's names. A profile's Vertex
// flag is an installation-wide fact, not a per-repository one, so it belongs
// here rather than on the execution: the Google auth libraries read
// ANTHROPIC_VERTEX_PROJECT_ID and CLOUD_ML_REGION (they do not read
// GOOGLE_CLOUD_PROJECT for this), so without them every Vertex-auth run in a
// shared job — the default installation's runs — would be refused for want of
// a project, with the grant it was given unused.
func projectJobEnv(lc *localcfg.Config, bucket string, vertex bool) map[string]string {
	env := map[string]string{
		ProjectEnv:    lc.Name,
		GCPProjectEnv: lc.GCPProject,
		RegionEnv:     lc.Region,
		BucketEnv:     "gs://" + bucket,
	}
	if vertex {
		env[VertexRegionEnv] = lc.Region
		env[VertexProjectEnv] = lc.GCPProject
	}
	if b := lc.Budget; b != nil {
		if b.RTDBURL != "" {
			env[RTDBURLEnv] = b.RTDBURL
		}
		if b.FirebaseAPIKey != "" {
			env[FirebaseAPIKeyEnv] = b.FirebaseAPIKey
		}
	}
	// A shared job names its mode too (AB5, F20): no launcher puts one on the
	// execution, so a job without the entry takes its mode from the published
	// policy alone, and an older image reads a missing entry as off — the mode
	// this release removed. The mode named here is the installation's, the same
	// one its own config gives its jobs: a repository admitted to the profile
	// cannot put its own on a job every repository of the profile shares.
	env[BudgetModeEnv] = policy.Mode(lc.BudgetMode()).Effective()
	return env
}

// projectJobAddress is the address of a job of the installation root whose
// module protects it from deletion: a project job's Cloud Run job
// (roots/installation/main.tf calls modules/project as "project", one instance
// per job name, and as "project_review" for the review-only variants of CSR7 —
// the same module over the same axis, so its job is the same resource under
// the second instance's address and is refused the same way), and a job of the
// job model (module.profile_job, one instance per (profile, catalog entry),
// J2b), whose module hard-codes the same protection.
var projectJobAddress = regexp.MustCompile(`^module\.(?:project(?:_review)?|profile_job)\["[^"]+"\]\.google_cloud_run_v2_job\.this$`)

// RefuseProjectJobDeletes refuses a plan that deletes or replaces a job of one
// of those modules, whatever --allow-delete names, and a review-only variant
// with it: the variant is the same module instance under the same axis, it is
// protected from deletion the same way, and a plan that removes the coding job
// of a triple removes its variant too (the variant is derived from the coding
// set, so the profile that disappears takes both).
//
// It is the backstop of the retirement and not the rule it used to be: the
// module protects its job from deletion and, unlike the workflow module
// (modules/workflow/job.tf's allow_job_delete), has no switch to lift it, so a
// job the configuration no longer declares is retired BEFORE the plan is made
// (internal/cli/update_retire_jobs.go: the instance's addresses out of the
// state, the job through the Cloud Run API). What reaches this function is
// therefore a plan deleting a job THIS run did not retire: an init, a
// --plan-only, a state removal that failed, or an instance whose key the
// document still declares and no removal covered. An apply let through would
// destroy the launchers' grants on the job and then fail on the deletion
// protection, leaving the job unlaunchable.
func RefuseProjectJobDeletes(p *tf.Plan) error {
	if p == nil {
		return nil
	}
	var refused []string
	for _, rc := range p.ResourceChanges {
		if projectJobAddress.MatchString(rc.Address) && slices.Contains(rc.Change.Actions, "delete") {
			refused = append(refused, fmt.Sprintf("%s (%s)", rc.Address, strings.Join(rc.Change.Actions, ", ")))
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return userErr("the plan would delete or replace %d job(s) this run did not retire. Nothing was applied; run `fugaro update`, which retires a job the configuration no longer declares — a profile, provider and account for a shared job, a profile and catalog entry for a profile job:\n  %s",
		len(refused), strings.Join(refused, "\n  "))
}

// ProjectJobAccount is one point of the shared jobs' account axis: the
// (profile, provider, account) triple a job of ProjectJobs or ProjectReviewJobs
// is deployed for, which that job states in its own entry (ProjectJob's first
// three fields).
//
// It is a value of its own because one rule is about a triple rather than about
// a job: the accounts this installation declares a KEY credential are composed
// into no job at all (ProjectKeyAccountJobs), and the run that composes the
// installation's spec names them so that the carry can keep the job an earlier
// release deployed for one (CarriedProjectJobAccounts).
type ProjectJobAccount struct {
	Profile  string
	Provider string
	Account  string
}

// ProjectKeyAccountJobs is the shared jobs' account axis with the names this
// installation declares a KEY credential left IN: the (profile, provider,
// account) triples ProjectJobs composes no job for.
//
// It is the very filter that drops them, read to NAME what it drops
// (config.ClaudeAccountTokenNames over config.ProjectJobAccounts, the two
// functions the composer applies), because a run that composes a spec has to
// carry the job an earlier release deployed for such a name from the
// installation's own tfvars (CarriedProjectJobAccounts). That job is one the
// installation holds, and a document rewritten without it is the plan of its
// destruction: RefuseProjectJobDeletes stops the whole `fugaro update` on that
// plan, with "restore the profile as it was" as the only remedy it can print —
// and here that remedy does not exist, because putting the name back into the
// profile's claude_accounts is exactly what the filter drops again. The
// installation would stop converging for good (CLAUDE.md's HARD RULE).
//
// The profiles a carry holds whole (projectJobs' carried, which is
// InstallOptions.CarriedJobProfiles) are not named here: every job of such a
// profile, a key credential's included, is the deployed one CarriedProjectJobs
// keeps, so naming its accounts again would be a second answer to one question.
// A profile no shared job serves is not named either, and for the filter's own
// reason: no job of its axis is composed, so none was deployed for a carry to
// keep.
func ProjectKeyAccountJobs(lc *localcfg.Config, carried []string) []ProjectJobAccount {
	var out []ProjectJobAccount
	for name, pr := range lc.Profiles {
		if !SharedJobProvider(pr.Provider) || slices.Contains(carried, name) {
			continue
		}
		axis := config.ProjectJobAccounts(pr)
		kept := config.ClaudeAccountTokenNames(lc.Credentials, axis)
		for _, account := range axis {
			if slices.Contains(kept, account) {
				continue
			}
			out = append(out, ProjectJobAccount{Profile: name, Provider: pr.Provider, Account: account})
		}
	}
	// Sorted, so that the note a run computes is the same list on every run:
	// the order the profiles and the axis arrive in is a map's.
	slices.SortFunc(out, func(a, b ProjectJobAccount) int {
		if c := strings.Compare(a.Profile, b.Profile); c != 0 {
			return c
		}
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		return strings.Compare(a.Account, b.Account)
	})
	return out
}

// ReviewVariantAccount is config.ReviewVariantAccount, the mapping the
// deployer here, the launcher (internal/cli's project job lookup) and the
// runner that places a review run in its variant all derive the variant's names
// over. It is kept as a name here because the deployer reads it in the
// vocabulary of the jobs it builds, and it is the same function, never a second
// spelling: a second one would name a job nobody deployed or a service account
// nobody created.
func ReviewVariantAccount(account string) string { return config.ReviewVariantAccount(account) }

// ImplicitReviewProviders are the provider kinds an installation deploys an
// implicit default review-only job for, in the order ProjectReviewJobs builds
// them: the two kinds config.Providers carries.
//
// It is exported because the runner's own placement set has to be the same
// kinds and cannot be computed from this package (internal/infra imports
// internal/runner for runner.SecretEnvsVar, so the arrow cannot be turned
// round): internal/runner's projectjob.go adds one implicit review candidate per
// jobProviderKinds entry, and a test beside it holds the two lists equal — a
// kind on one list and not the other is a job deployed that no run may be placed
// in, or a name the runner places that no installation deployed.
//
// The github job is the owner's requirement of 2026-11-13; the Bitbucket one is
// the owner's word of 2026-11-14 (D2383, D2385). D2383 answered that Bitbucket
// review needs no workspace token in particular — the proxy serves each request
// with the narrowest token covering the repository — so a review job that holds
// no token at all serves a Bitbucket project exactly as it serves a github one.
var ImplicitReviewProviders = []string{githubProvider, bitbucketProvider}

// ImplicitReviewJobName is the name of the implicit default review-only job of
// provider: the variant of the no-account job of ImplicitReviewProfile on it,
// which is the name implicitReviewVariant deploys the job under — reviewVariant
// over the twin it builds there, whose account is the axis's empty one, which
// config.ReviewVariantAccount spells "default".
//
// It is named for the readers that have the installation's own record or config
// in hand and not the job itself: CarriedProjectReviewJobs finds the job by this
// name in the tfvars a run deployed it into, and internal/cli's
// implicitReviewJobFor resolves a review onto it, and it is the same name the
// deployment derives rather than a second spelling of it.
func ImplicitReviewJobName(provider string) string {
	return credsvc.ReviewJobName(ImplicitReviewProfile, provider, config.ReviewVariantAccount(""))
}

// githubProvider is the provider kind whose jobs carry the project's GitHub
// App ID (config.Providers' spelling, and the value config.JobProfile.Provider
// holds). It is one provider a shared job serves and not the only one: a
// Bitbucket job is built by the same loop and is told apart from this one here,
// because what a job carries differs by the provider it serves — the App's ID
// for github, the credential proxy for one whose git credential the
// installation does not hold.
const githubProvider = "github"

// bitbucketProvider is the other kind config.Providers carries, and the second
// kind ImplicitReviewProviders names. Whether a shared coding job serves it is
// SharedJobProvider's answer and not this constant's: the implicit review-only
// job is deployed for a provider either way, because it mounts no credential at
// all — its git token and its model credential both come from the credentials
// service (D2383) — so a provider no shared coding job serves gets one too.
const bitbucketProvider = "bitbucket"

// recordedGitHubAppID is the one GitHub App ID the local config records, and
// the refusal of a config that records two. It is projectJobGitHubAppID's
// resolution without that function's refusal of "none": the coordinator's
// aggregation job carries the ID too (Coordinator), but a project whose
// repositories are all on bitbucket simply has no job to deploy rather than a
// config to fix, and it is the caller that decides which of the two answers it
// is looking at. Two IDs stay refused for both callers: either job holds one
// App's ID and one App key, so a project that uses two Apps cannot run one.
func recordedGitHubAppID(lc *localcfg.Config) (string, error) {
	id, holder := "", ""
	for _, name := range slices.Sorted(maps.Keys(lc.Repos)) {
		r := lc.Repos[name]
		if r.Provider != githubProvider || r.GitHubAppID == "" {
			continue
		}
		if id == "" {
			id, holder = r.GitHubAppID, name
			continue
		}
		if id != r.GitHubAppID {
			return "", userErr("the local config records two GitHub Apps: %s has %s and %s has %s. A shared project job runs every repository admitted to its profile on one job, and that job holds one App's ID and one github-app-key secret, so a project that uses several Apps cannot share jobs (design docs/project-centric/spec.md §4.5): put the repositories a profile admits on one App, or keep the others on per-repository jobs (a profile is what a repository with checkout: clone selects, so a profile left out of the repository's fugaro.yaml keeps its own job)",
				holder, id, name, r.GitHubAppID)
		}
	}
	return id, nil
}

// projectAccountMount adds the one secret_env entry that delivers an account
// job's Claude OAuth token: CLAUDE_CODE_OAUTH_TOKEN → the account's own
// logical secret (config.ClaudeAccountSecret). It is the carrier the
// per-repository path already uses (internal/infra's SecretMounts, `case
// "oauth"`), so the project level has no second delivery path to maintain
// (design project-named-oauth-tokens §4.3, D1).
//
// It is deliberately ONE function, and it is the seam the security service
// replaces (§4.6). The credentials proxy has landed (B5.1, B5.2) and this is
// where its flip arrives: served — the profile's own switch, B5.7's condition —
// stops the entry being added, and nothing else moves: not the job's name (a
// function of
// the (profile, provider, account) triple, gcp.ProjectJobName, and of no
// mount), not its profile, not the policy's accounts block, and not the grant
// — modules/project/sa.tf's google_secret_manager_secret_iam_member.job
// iterates the job's own secret_env, so the account job's secretAccessor
// member on its own account's secret goes with this entry and with nothing
// else. A second place that mounted the token would be a second thing to
// remove, and a second thing to get wrong in the meantime.
//
// account is one entry of config.ProjectJobAccounts, so the empty one is the
// profile's no-account job: it carries the default account's token exactly
// when the profile lists "default" (D5), which is the same rule that function
// states — a profile that lists no account mounts no Claude token anywhere.
//
// The account axis's non-account values (config.AnthropicKeyAccount, the
// project's own Anthropic API key, and config.ProviderKeyAccount, the project's
// provider key) are entries of config.ProjectJobAccounts like any other, and
// the arm below is where they are answered: their jobs mount no token, because
// each credential is held outside the installation — the platform's own key,
// and the credentials service's provider key — and the container lookup this
// function is otherwise made of would answer them with
// claude_accounts.<value>.allow_data_to, a key config.ValidateClaudeAccounts
// refuses.
//
// The mount is refused, rather than granted, when the installation creates no
// container for it: a job whose secret_env names a container the root does not
// create plans nothing, and the job then fails at run time, in the credential.
// The configs that reach here are already refused earlier — publish and init
// derive the accounts block through projectpolicy.DeriveAccounts, which
// requires the account's own list (claude_accounts.<name>.allow_data_to, or
// project_secrets.<claude-oauth-token>.allow_data_to for the default account)
// to name at least one repository, and a non-empty list there is exactly what
// projectSecretContainers turns into a container — so this is the backstop
// that keeps the two rules from drifting apart, and the one that fires if
// either stops holding.
func projectAccountMount(lc *localcfg.Config, profile string, pr config.JobProfile, account string, secretEnv, env map[string]string, served bool) error {
	// The axis's non-account values are the project's own Anthropic API key and
	// the project's provider key (config.AnthropicKeyAccount,
	// config.ProviderKeyAccount): each names a credential held outside the
	// installation's own mounts, so its job mounts no token and the container
	// lookup below is not its question — the value's logical name has no
	// container to find, and the lookup's answer would prescribe a
	// claude_accounts key config.ValidateClaudeAccounts refuses. The arm stands
	// ahead of the lookup for that reason, as it did when these values were
	// refused outright: the lookup's answer is a remedy nobody can carry out.
	// Each one's review-only variant mounts nothing at all (reviewVariant),
	// which is what makes the values deployable: the class's calls are the
	// credentials service's, and the credentials it serves them with never ride
	// a job (D1417, O1).
	if config.AxisNonAccountValue(account) {
		return nil
	}
	if account == "" && !slices.Contains(pr.ClaudeAccounts, config.DefaultClaudeAccount) {
		return nil
	}
	logical := config.ClaudeAccountSecret(account)
	if _, ok := projectSecretContainers(lc)[logical]; !ok {
		// The block the operator edits differs by account: the default
		// account is not definable in claude_accounts (its name is reserved
		// there), so its list — and so its container — comes from the
		// project_secrets entry that already decides whether a project-wide
		// copy of claude-oauth-token exists at all (design §4.2, D6).
		source, shown := "claude_accounts."+account+".allow_data_to", account
		if account == "" {
			source, shown = "project_secrets."+logical+".allow_data_to", config.DefaultClaudeAccount
		}
		return userErr("profiles.%s.claude_accounts: the account %q has no project-wide copy in this installation, so no shared job can mount its token: a job's secret_env names a container of the installation's project-wide secrets, and this installation creates none for %s. Give the account a non-empty list — %s, whose repositories are also what the account's policy list is derived from — and run fugaro update again",
			profile, shown, logical, source)
	}
	v := config.ReservedSecrets[config.ClaudeOAuthToken]
	if _, dup := env[v]; dup {
		return userErr("profiles.%s: the secret variable %s collides with a variable the platform sets", profile, v)
	}
	// Never over another mount of the same variable: the profile rules refuse
	// a Claude token among a profile's secrets, and a silent overwrite here
	// would swap one credential for another if that rule ever moved.
	if prev, dup := secretEnv[v]; dup {
		return userErr("profiles.%s: the secret variable %s is already mounted from %s, so the account's token cannot be mounted as it", profile, v, prev)
	}
	// The S5 flip (B5.7): a profile the credentials service serves mounts no
	// model credential, and this one is its own account's — the run's model
	// calls are the service's for this profile's repositories (B5.1, B5.2), so
	// the container this function used to name is the service's to read. The
	// arm stands after the checks above and before the assignment, so a profile
	// whose account has no project-wide copy is still refused here rather than
	// deployed onto a container the service could not read either.
	//
	// It is a no-op while the class list is empty, which is the state this
	// function is in before the flip's second commit, and for an account the
	// class does not cover (a profile's own mounts are projectJobMounts'
	// half of the same rule).
	if served && config.IsSharedJobServedModelEnv(v) {
		return nil
	}
	secretEnv[v] = logical
	return nil
}

// projectSecretEnv is the variable a project-wide secret is mounted as: the
// reserved name's own variable or a model provider's key variable. ok is
// false for a name that is neither, whatever its shape. A Claude account's
// token never reaches it: projectpolicy.validProfiles refuses such a profile
// before ProjectJobs builds anything.
func projectSecretEnv(lc *localcfg.Config, name string) (string, bool) {
	if v, ok := config.ReservedSecrets[name]; ok {
		return v, true
	}
	if _, ok := config.ProviderBySecret(lc.Providers, name); ok {
		return config.ProviderKeyEnv(name), true
	}
	return "", false
}

// ProjectModelContainers is the installation's project-wide containers holding
// a model credential a shared project job mounted: the provider keys, the
// reserved model names an operator stored project-wide, and the Claude account
// tokens, keyed by the logical name each is stored under.
//
// It is the container side of the drop the mounts move by — the same
// config.IsSharedJobServedModelEnv read from projectJobSecrets' answer
// (projectSecretEnv) and from an account's own token, the two ways a model
// credential reaches a shared job. So every name here is one a served profile
// no longer mounts (KS16, F27), and a name the drop does not reach — the
// Bitbucket token, a workflow secret — is never one of them: the class is
// model credentials alone, and the retirement built on it (KS15's rule) deletes
// nothing else (D3005).
//
// Whether a job still mounts one is a fact about the cloud, asked where the
// retirement is decided (DeployedSecretIDs): a container of a profile no
// profile of this installation serves is in this map and mounted by nothing.
func ProjectModelContainers(lc *localcfg.Config) map[string]string {
	containers := projectSecretContainers(lc)
	out := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(containers)) {
		env, ok := projectSecretEnv(lc, name)
		if !ok {
			// An account's token is the second way a model credential reaches a
			// shared job, and it is mounted by projectAccountMount rather than
			// by projectSecretEnv (which deliberately answers for the reserved
			// names and a provider's key alone).
			if _, isAccount := config.ClaudeAccountBySecret(lc.ClaudeAccounts, name); isAccount {
				env, ok = config.ModelSecretEnvs[0], true
			}
		}
		if ok && config.IsSharedJobServedModelEnv(env) {
			out[name] = containers[name]
		}
	}
	return out
}

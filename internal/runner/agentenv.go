package runner

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// modelCredentialVars are kept out of the environment of every git call the
// runner makes, so a command an agent-written .git/config makes git run
// (core.fsmonitor, a filter driver) never sees the model credential.
var modelCredentialVars = gitops.ModelCredentialVars

// strip keeps the model credentials out of repo's git calls and returns it.
func strip(repo *gitops.Repo) *gitops.Repo {
	repo.StripEnv = modelCredentialVars
	return repo
}

// registerModelCredentials registers the model credentials the runner's own
// environment holds with the redactor, before anything runs. A run whose own
// credential is a provider key holds the gateway's key, and a mixed run
// (docs/mixed-credentials/spec.md §11) holds the stage-scoped account's
// token besides: the job mounts it, or a local run is started with it, and one
// of the run's stages is served from it. Every one of them is a value a print
// of the runner's environment — a transcript, a stage's error reason — must
// not carry.
//
// A value too short to redact safely is skipped with a warning that names only
// the variable, the way addMountedSecrets skips one. A stage whose token is
// too short to redact is refused where its environment is built
// (agent.OAuthStageEnv) rather than run on it.
func (r *run) registerModelCredentials() {
	for _, k := range modelCredentialVars {
		switch v := envLookup(r.d.Env, k); {
		case v == "":
		case len(v) < minSecretLen:
			r.d.Log.Warn("a model credential is too short to redact", "env", k)
		default:
			r.addSecret(v)
		}
	}
}

// maxSettingsFile bounds a settings file the routing check reads.
const maxSettingsFile = 1 << 20

// managedPath is where the managed settings file goes.
func (r *run) managedPath() string {
	if r.d.ManagedSettingsPath != "" {
		return r.d.ManagedSettingsPath
	}
	return agent.ManagedSettingsPath
}

// parentEnv is the runner's environment as a map.
func (r *run) parentEnv() map[string]string {
	m := map[string]string{}
	for _, kv := range r.d.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// imageEnv is the set of variables this run passes to its agent because the
// operator's own catalog image declared them (docs/image-env, reconciliation
// D1370-D1374): the runner's environment minus every name a run drops, which
// ImageEnvDroppedNames spells once for this and for the report that describes
// it (D1378). It is nil — the whole feature off — for a job that carries no
// stamp, so a repository-built image, checkout: clone's base image and a job
// deployed before the stamp existed all pass nothing whatever their
// environment holds (D1371's fail-closed).
//
// declared is the names this run's own workflow declares: bootstrap's
// secretEnvs, the same set it hands agent.BuildEnv, so the two read one
// answer. A mounted secret name the run did not declare must not reach the
// agent through this arm, because at run time nothing can tell the image's
// value from the mounted one and the mounted one wins in the merged
// environment (F8, D1373); a declared one still reaches the agent through the
// declared-secret path alone.
//
// held is every name this run's workflow declares a secret for, declared or
// not (imageEnvDroppedNamesForRun). The two are the same set for every run but
// a review one, and the second is what holds the rule after the flip: a
// switched repository's job mounts none of those secrets, so its
// FUGARO_SECRET_ENVS names none of them and the run fetched their values
// instead — a value that would otherwise reach a review run's agent here
// (G12).
//
// Nothing here registers a value with the redactor (D1376, the owner's O3
// answer of 2026-11-06): a passed value is not a secret, the doc already
// forbids a credential in an image, and the agent can read the runner's
// environment through /proc.
func (r *run) imageEnv(declared, held []string) map[string]string {
	parent := r.parentEnv()
	if imageNameStamp(func(k string) (string, bool) { v, ok := parent[k]; return v, ok }) == "" {
		return nil
	}
	dropped := imageEnvDroppedNamesForRun(parent, declared, held)
	out := make(map[string]string, len(parent))
	for name, value := range parent {
		if !slices.Contains(dropped, name) {
			out[name] = value
		}
	}
	return out
}

// chainServed is the fact the agent's environment is built from: a run it is
// true of is built as the cascade's whatever the file's auth says
// (agent.BuildEnv, EnvSpec.ChainServed), so its agent is handed no credential
// of its own and the gateway's per-run token stands in for one.
//
// Every job is served (X1, release 2): the credentials service holds the model
// credentials and attaches one per call, so no job's agent is handed one of its
// own — neither the subscription token nor the key its document names — and the
// arm that built a job's environment from its own document is gone with release
// 1. A local invocation is the one run that is not a job: `fugaro exec` runs on
// the developer's own credentials, so its document's auth is the whole of its
// model path (D149, D3073).
//
// A `vertex` job whose file still names its auth is the one exception, and only
// because its own arm holds no credential to remove: such a run authenticates
// with the job's GCP identity, which is what its file asks for (R3, CS6), so it
// keeps the vertex arm — building it as the cascade's instead would point Claude
// Code at the gateway as an Anthropic client while the gateway forwards to
// Vertex, and every model call would 404. A `vertex` job the service serves is
// not that run — its file names no auth of its own and the launch handed the job
// the address (vertexThroughService) — and is built as the cascade's like every
// other job, so the service's own translation of the Vertex call is what serves
// it.
//
// An `oauth` job the service does not serve is the shape neither arm serves: it
// has no gateway to build the cascade's environment with, and its own arm would
// hand the agent the very token X1 takes away. The launcher refuses that shape
// before it starts (oauthServiceGate, internal/cli) rather than let the run
// stop at bootstrap having already spent a launch.
//
// The agent's environment reads it once, as agent.EnvSpec's ChainServed, which
// the EnvSpec literal fills in from here (model-credentials-routing CS6). It is
// neither the gateway's own ChainServed nor the auth the environment is spelled
// as: the gateway's is serviceModelPath's (gateway.go, a run whose calls reach
// no service is read no chain), and servedAuth spells cascade only for a
// switched, service-served or review-class run, not for every job.
func (r *run) chainServed() bool {
	return !r.d.Local && (r.modelAuth() != "vertex" || r.vertexThroughService())
}

// resolveMixedStages answers the run's stage accounts: the stages of the one
// mix the owner's B0 ruling admits, and the account each of them runs on
// (docs/mixed-credentials/spec.md §11). A run whose own credential is a
// provider key — an api-key run's credential — may hold exactly one stage-scoped
// Claude OAuth account, declared by that stage's own key in the project's
// published policy, and it serves the senior review and the adversarial review
// and no other stage. Every other run, and every node that names no stage
// account, answers an empty map: a run's own stages are the gateway's. So does a
// run the credentials service serves, whatever its node names (D3171).
//
// The stage list is an allow-list and it is this function's, never the node's:
// a node that named a stage outside it — the coder's own, the cheap first
// review, a fix — is not served by the account whatever that node says. Such a
// node is refused before the launch (the retired stage-account mix rule, applied by
// the launcher and by `fugaro validate`); the run itself never puts the
// account's token anywhere but the two stages the ruling names.
//
// It is read once, at bootstrap, and the answer is what every reader of a
// stage's credential stands on: the stage's own environment (stageAgentEnv),
// its pins (stagePins) and its managed settings (writeManagedSettings).
//
// A node that names another account than the one this run was launched with
// does not move the stage (D2094): a repoint moves new launches only, so the
// stage is served with the run's own account — held to the node's admission of
// it where the node states one (admitStageAccount) — and the difference is
// logged. That is the one window a repoint leaves open
// (docs/account-aliases/reconciliation.md F3), and the same window a hand edit
// of a stage key opens.
func (r *run) resolveMixedStages(ctx context.Context) (map[string]string, error) {
	if r.serviceModelPath() {
		// The mix's case is gone where the credentials service serves the run
		// (D3171): the service holds the credential and attaches one per call, so
		// no stage of this run runs on an account of its own — a stage-scoped
		// token in its environment would be a credential neither this run's
		// gateway nor the service reads, and the calls it made with it would be
		// the only ones of the run outside the ledger.
		return nil, nil
	}
	// The run's model path, never the file's raw auth: the exec hold's value is
	// read in one place (modelAuth), so no reader here can disagree with it
	// (R8, D3764). The mix exists to give an api-key run a Claude review
	// credential it otherwise has none of; under oauth the keys keep the
	// meaning the accounts design gives them, and that chain is not this one:
	// a run under it holds one account, not a stage's.
	if r.modelAuth() != "api-key" {
		return nil, nil
	}
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return nil, err
	}
	if !found || p == nil {
		return nil, nil
	}
	out := map[string]string{}
	for _, stage := range config.MixedAccountStages {
		name := p.ClaudeAccountStages[stage]
		if name == "" {
			def := r.mixedDefaultAccount(p, stage)
			if def == "" {
				continue
			}
			// The run holds one Claude account (design §11, "never a second
			// provider's key"): the other mixed stage's own key names the mix's
			// account when it names one, and a project default that names a
			// different one would be a second credential this run may not
			// hold. Refused rather than honoured, the way the launch refuses it
			// (mixedStageAccount, internal/cli/run.go), so nothing the operator
			// wrote reads as if it were in use. Asked here, where rung 4 can
			// actually apply: a default no stage of this run reaches is not
			// this run's to refuse.
			for _, other := range config.MixedAccountStages {
				if other == stage {
					continue
				}
				if named := p.ClaudeAccountStages[other]; named != "" && named != def {
					return nil, fmt.Errorf("the project's default_claude_account is %q and the %s stage's own claude_account is %q: an api-key run holds one Claude account beside the provider key the gateway holds, and %q is already this run's — name %q in both keys, or remove the project default", def, other, named, named, named)
				}
			}
			name = def
		}
		// The node may name an account this run was not launched with: a
		// repoint published between this run's launch and its bootstrap, or a
		// hand edit of the key. A repoint moves new launches only (spec §5, the
		// owner's ruling), so the stage keeps the account the run's launch
		// resolved and the difference is logged; the fallback is held to the
		// node's admission of that account below. Serving the stage with the
		// node's new name would run it as an account this run holds no token of
		// — the job this run is in is not that account's own job, which is the
		// only one that mounts its token — and would write an account into the
		// record that did not answer it.
		if own := r.launchAccount(); own != "" && name != own {
			if err := r.admitStageAccount(ctx, p, stage, own, name); err != nil {
				return nil, err
			}
			r.d.Log.Info("the stage keeps the account this run was launched with",
				"stage", stage, "account", own, "policy_account", name)
			name = own
		}
		// A stage the account serves goes straight to Anthropic on the account's
		// token, so it can only run a Claude model. A stage model a provider
		// route claims would be handed to Anthropic under a model Anthropic does
		// not serve -- an unknown model at best, another provider's own ID at
		// worst -- so it is refused here, before any model call, the way a stage
		// account the launch refuses is (design §11, "A review stage that
		// fails"). It is never quietly run on the gateway's credential instead.
		if model := r.stageModel(stage); model != "" {
			if route, _, ok := config.ProviderFor(r.modelProviders(), model); ok {
				return nil, fmt.Errorf("the %s stage is served by the Claude account %q and its model %q is served by the provider route %q: a stage the account serves goes straight to Anthropic, which neither model nor route reaches — name a Claude model for the stage, or remove the account named for it", stage, name, model, route)
			}
		}
		out[stage] = name
	}
	return out, nil
}

// launchAccount is the Claude OAuth account this run was launched with: the
// resolved account its task carries (spec.OAuthToken, mixedRunAccount in
// internal/cli), the account every gate of that launch was made for and the one
// its stage accounts, its record and its budget were resolved under. "" is a
// run that holds no named account — the unsuffixed default included
// (claudeAccountOf) — and a run no task describes.
func (r *run) launchAccount() string {
	if r.spec == nil {
		return ""
	}
	return claudeAccountOf(r.spec.OAuthToken)
}

// admitStageAccount holds the account a repointed mixed stage falls back to to
// the node's own admission (D2094): the account may keep serving the stage only
// where its own reach (Account.Reach) admits this repository — the same list
// the launch asks before it starts anything (claudeAccountAllowed, internal/cli)
// — so a repoint cannot widen a token's reach past what the node now admits.
// stage and node are the two names a refusal names, so an operator reading it
// sees which key moved.
//
// Where the node describes no list for the account there is nothing to hold the
// stage to, and the stage keeps the launch's account on the admission the launch
// itself made (claudeAccountMembership, internal/cli). That is not a leniency:
// a node that says nothing about the account is the ordinary shape of a mixed
// project, not an anomaly — the accounts block holds only accounts that reach an
// enrolled repository (projectpolicy.DeriveOwnAccountsAdmitting), while claude_account_stages is copied from the
// owner's config whole, and the mix's account need be named by no profile at all
// (its job is the repository's own variant, internal/infra's mixedStageAccounts).
// Refusing an in-flight run there would be the cost ruling D2094 chose against —
// a repoint that fails a launched, not-yet-bootstrapped run closed
// (docs/account-aliases/reconciliation.md F3 and its alternative (c)).
//
// The repository the list is read about is named the way this run's own
// identity decides it, which is the pair the rest of the run reads (runKind, as
// checkProviderAdmission and stageAccountCandidates read it): a per-account
// project job's provider is the one its own name pins, a profile job's and a
// per-repository run's the kind the slug derives. A run admitted to a project
// job is therefore judged by that kind and not by its slug.
func (r *run) admitStageAccount(ctx context.Context, p *projectpolicy.Policy, stage, own, node string) error {
	acct, ok := p.Accounts[own]
	if !ok {
		return nil
	}
	kind, _ := r.runKind()
	canonical := ""
	if kind != "" {
		var err error
		if canonical, err = projectpolicy.Canonical(kind, r.spec.Repo); err != nil {
			return err
		}
	}
	if canonical == "" {
		return fmt.Errorf("stage %s keeps account %q, but %s cannot be named for the project's allow_repos; the run stops", stage, own, r.spec.Repo)
	}
	admits, err := projectpolicy.AdmitRepoIn(ctx, r.projects, acct.Reach(), p.BitbucketProjectPins, canonical)
	if err != nil {
		return fmt.Errorf("stage %s keeps account %q: %w", stage, own, err)
	}
	if admits {
		return nil
	}
	return fmt.Errorf("stage %s keeps account %q, but the project's allow_repos does not admit %s; the run stops", stage, own, canonical)
}

// mixedDefaultAccount is rung 4's account for a stage: the project's
// default_claude_account where the owner's ruling of 2026-11-05 admits it for
// that stage, "" otherwise (docs/mixed-credentials/spec.md §11). The launch
// resolves the same rung for the same stage (mixedStageAccount,
// internal/cli/run.go) and this is the run making the judgement again on the
// node it reads — with the recipe's roles applied, which a launch that reads no
// recipe cannot see — so a rung the launch admitted does not silently go out on
// the gateway's credential here.
//
// Every one of the ruling's conditions is read off the run:
//
//   - the key names an account of its own: "" and the unsuffixed-default
//     sentinel (config.DefaultClaudeAccount) are the same answer, because an
//     api-key run's job carries no OAuth token for the default account;
//   - the stage's own model is an Anthropic one (config.IsClaudeModel): the
//     condition is the *default*'s and never rung 2's, because a default is
//     what a project has for every stage it has by writing one key, and a
//     project that sets it and reviews on another vendor has asked for no mix;
//   - the coder is served by a provider route this repository may use: the mix
//     is the coder on a provider route and the reviews on the subscription, and
//     a coder Anthropic's own endpoint serves has no provider key in the
//     gateway for the account to sit beside;
//   - the mode the run resolved is enforce: only enforce routes a call to a
//     provider at all (config.CheckProviderGateway), which is what
//     "provider-served" means at run time.
func (r *run) mixedDefaultAccount(p *projectpolicy.Policy, stage string) string {
	def := p.DefaultClaudeAccount
	if def == "" || def == config.DefaultClaudeAccount {
		return ""
	}
	if !config.IsClaudeModel(r.stageModel(stage)) {
		return ""
	}
	if _, _, served := config.ProviderFor(r.modelProviders(), r.cfg.Agent.ModelFor(config.RoleCoder)); !served {
		return ""
	}
	if r.spend.Mode != policy.ModeEnforce {
		return ""
	}
	return def
}

// stageDirect reports whether the stage runs on the run's stage-scoped Claude
// OAuth account rather than on the run's own credential, which for a stage
// means its calls do not go through the gateway at all
// (docs/mixed-credentials/spec.md §11).
//
// It is the stage-scoped question every reader that used to ask it about the
// run has to ask instead: for a mixed run both r.gw != nil and r.gatewayOn()
// are true, and neither can tell the account stage's accounting from the
// gateway's. What the answer decides, one site at a time (P11): the stage's
// pins and managed settings (stagePins, writeManagedSettings), whether it
// opens a stage in the gateway (stageOnce), whether the gateway's last stage
// report is its figure (stageTiming), whether the cross-check compares its
// figure with the gateway's (recordGatewayStageCost), where its dollars are
// kept (recordAccountStageCost) and who reports them to the backend
// (reportNotional).
func (r *run) stageDirect(stage string) bool { return r.stageAccount(stage) != "" }

// stageAccount is the Claude OAuth account the stage runs on, "" for every
// stage that runs on the run's own credential. The map it reads holds the two
// stages the ruling admits and nothing else (resolveMixedStages).
func (r *run) stageAccount(stage string) string { return r.mixedStages[stage] }

// stageAgentEnv is the environment a stage's own process runs in: the run's
// own, with the stage's pins, or — for a stage the run's stage account serves
// — the run's own with the gateway's routing dropped and the account's token
// in its place (agent.OAuthStageEnv), plus the level's effort where one
// applies. The account is recorded as the stage is given it
// (recordStageAccount, spec §11.5).
//
// A stage whose token the runner's environment does not hold is refused here,
// before its agent starts: the run was configured to serve the stage with an
// account it does not hold, and the one answer the ruling forbids is running
// that stage on the coder's credential instead.
func (r *run) stageAgentEnv(stage string, pins map[string]string) ([]string, error) {
	account := r.stageAccount(stage)
	if account == "" {
		return r.stageVars(gitops.WithVars(r.env, pins), stage, ""), nil
	}
	env, err := agent.OAuthStageEnv(r.env, envLookup(r.d.Env, config.ReservedSecrets[config.ClaudeOAuthToken]))
	if err != nil {
		return nil, err
	}
	r.recordStageAccount(stage, account)
	return r.stageVars(gitops.WithVars(env, pins), stage, ""), nil
}

// The per-stage variable names and their values are a contract a repository's
// scripts read: never renamed, never given a new meaning.
const (
	envStage           = "FUGARO_STAGE"
	envVerify          = "FUGARO_VERIFY"
	envPR              = "FUGARO_PR"
	verifyIntermediate = "intermediate"
	verifyFinal        = "final"
)

// verifyScope is FUGARO_VERIFY's value for a verify that is or is not final.
func verifyScope(final bool) string {
	if final {
		return verifyFinal
	}
	return verifyIntermediate
}

// publicStage is FUGARO_STAGE's value for a runner stage: the internal names
// are free to change, the public set is not. A stage outside it gets none.
func publicStage(stage string) string {
	switch stage {
	case "implement", "fix", "plan", "render":
		return stage
	case stageTriage, stageMergeJudge:
		return "review"
	}
	if _, ok := reviewStageOf(stage); ok {
		return "review"
	}
	return ""
}

// stageVars is env with the per-stage variables laid on last, so nothing set
// before can shadow them: FUGARO_STAGE for stage, FUGARO_VERIFY for a verify's
// scope, and FUGARO_PR once the record holds a pull request (unset before). A
// nil env stays nil, since a command reads nil as the runner's own environment.
func (r *run) stageVars(env []string, stage, scope string) []string {
	if env == nil {
		return nil
	}
	vars := map[string]string{}
	if v := publicStage(stage); v != "" {
		vars[envStage] = v
	}
	if scope != "" {
		vars[envVerify] = scope
	}
	if r.rec != nil && r.rec.PR != nil && r.rec.PR.Number > 0 {
		vars[envPR] = strconv.Itoa(r.rec.PR.Number)
	}
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == envStage || k == envVerify || k == envPR
	})
	return gitops.WithVars(out, vars)
}

// stagePins are the pins of a stage's role: its model, the background model
// and its output limit per call. Its model is the review level's own when the
// stage is a review stage a layer named one for (stageModel), and the role
// slot's otherwise. They exist for the gateway's pricing, so without the
// gateway there are none and a run sets no variable the budget-off runs never
// set. When the stage's model or the background model is served by a provider
// route, agent.ProviderRouteVars are added: a Claude stage is never touched by
// them. That is the question stageServedByProvider asks, and stageEffort
// asks it too: a stage a provider serves carries no reasoning effort either.
//
// A stage the run's stage account serves has none either, whatever the
// gateway's state: the pins are its route table's and its price table's, and
// that stage's calls go straight to Anthropic on the account, where neither
// applies. Its model reaches Claude Code as the --model flag (agent.Args), and
// a pin left in place would be a second answer to which model the stage runs —
// the coder's background pin among them, which named a provider model. The
// review level's own effort is not a routing pin and is merged in by its
// caller (applyStageEffort); a level that names one keeps it.
func (r *run) stagePins(stage string) map[string]string {
	if !r.gatewayOn() || r.stageAccount(stage) != "" {
		return nil
	}
	model, bg := r.stageModel(stage), r.backgroundModel()
	pins := agent.PinVars(model, bg, r.stageMaxOutput(stage))
	if r.stageServedByProvider(model, bg) {
		maps.Copy(pins, agent.ProviderRouteVars())
	}
	return pins
}

// stageMaxOutput is the stage's per-call output limit, 0 for none: its craft's
// (craft.MaxOutputFor), else the role slot's (config.Agent.MaxOutputFor),
// under the recipe's cap and the model's own maximum. The checkpoint stage's
// is its own small figure (checkpoint_stage.go).
//
// The environment pin and the gateway's stage limit both read it: a stage
// pinned above the limit it is enforced at would have every call refused
// (stagePins, stageSpec).
func (r *run) stageMaxOutput(stage string) int64 {
	if stage == checkpointStageName {
		return checkpointMaxOutputTokens
	}
	role := stageRole(stage)
	// A craft's value beats the role's, a repository's tightening of it too (D4924).
	var n int64
	if r.spec != nil { // the crafts' engine is the task's; a bare run has neither
		n, _ = craft.MaxOutputFor(r.stageCrafts(context.Background()), stage)
	}
	if n == 0 {
		n = r.cfg.Agent.MaxOutputFor(role)
	}
	if n == 0 {
		return 0
	}
	if c := (config.Agent{MaxOutputTokens: r.recipeCap}).MaxOutputFor(role); c > 0 {
		n = min(n, c)
	}
	if m, ok := r.spend.Prices.Lookup(r.stageModel(stage)); ok && m.MaxOutputTokens > 0 {
		n = min(n, m.MaxOutputTokens)
	}
	return n
}

// stageServedByProvider reports whether a stage whose model and background are
// model and bg is served by a provider rather than by Anthropic: its own route
// claims one of the two (stageOnProviderRoute).
//
// It is the one question the two places that care ask, and they have to ask it
// alike: stagePins gives such a stage agent.ProviderRouteVars, whose
// MAX_THINKING_TOKENS=0 turns the stage's thinking off, and stageEffort gives
// it no reasoning effort, which beside that switch would look applied and be a
// no-op (G5, D725).
func (r *run) stageServedByProvider(model, background string) bool {
	return r.stageOnProviderRoute(model, background)
}

// stageOnProviderRoute reports whether model or background is claimed by a
// configured provider (config.ProviderFor), so the gateway would route a call
// on it there instead of to Anthropic.
func (r *run) stageOnProviderRoute(model, background string) bool {
	for _, m := range []string{model, background} {
		if _, _, ok := config.ProviderFor(r.modelProviders(), m); ok {
			return true
		}
	}
	return false
}

// denyBinaryReads reports whether stage's managed settings deny a Read of an
// image file: a review stage always — its built input names a binary with its
// size and never attaches it, and the reviewer must not Read what it would
// then send — and any other stage whose own model is priced without an image
// rate, which is the model the gateway refuses an image for (D2014). Denying
// the read is what keeps such a stage from dying on a refused request: Claude
// Code puts what it read into the next Messages body as a base64 image block.
//
// The second answer is the gateway's, so it is only given where the gateway
// carries the stage: a run whose calls reach no gateway writes no managed
// settings file at all (writeManagedSettings' own first rule) and has nothing
// to refuse an image, and a stage the run's Claude OAuth account serves goes
// straight to Anthropic on that account's token (stageDirect), which serves
// the image. A price row alone would answer no for a model the run's table
// does not carry — one the gateway does serve, priced at the table's maximum
// and refused an image (forward.go's modelFor) — and a coder that is denied a
// read nothing refuses, and told of a fix that changes nothing in its
// installation, is a coder that learns to read past the rule.
func (r *run) denyBinaryReads(stage string) bool {
	if config.IsReviewStage(stage) {
		return true
	}
	if !r.gatewayOn() || r.stageDirect(stage) {
		return false
	}
	model := r.stageModel(stage)
	// A stage pinned to no model runs Claude Code's own default, which no
	// price row of this run names: the gateway prices whatever the request
	// names, and that is an Anthropic model with an image rate in every
	// configuration this program ships, so the read is not denied on a guess.
	if model == "" {
		return false
	}
	return !r.modelTakesImages(model)
}

// modelTakesImages reports whether model can send an image, which is one fact
// about it: its price row's image rate (D2000). That is the question the
// gateway's own image rule asks before it refuses a call
// (internal/gateway/forward.go) and the ceiling the reservation counts an
// image with (pricing/worst.go), so the two answers cannot disagree. A run
// with no price table of its own — the budget off, with no overrides — is
// answered by the embedded table, the one every run starts from; the built-in
// provider catalog prices no image at all (its own D8), so a route's model is
// one without a rate.
func (r *run) modelTakesImages(model string) bool {
	t := r.spend.Prices
	if t == nil {
		t = pricing.Embedded()
	}
	m, ok := t.Lookup(model)
	return ok && m.ImageTokens > 0
}

// writeManagedSettings writes the managed settings for stage: the gateway's
// variables, the pins, and the stage's deny list — the web tools for every
// stage, and the image reads for a stage that cannot send one (denyBinaryReads),
// which would otherwise be free to Read a PNG and have the gateway refuse the
// image block that puts in the next request (agent.imageReadExtensions). It
// stage with no gateway writes no deny rule. A job's stage that has a node
// effort writes that pin with no gateway or on the stage account too, since a
// checkout's settings env outranks the process env. A failure is an error, since the settings are
// what keep a repository's own settings from rerouting the agent.
//
// A review-mode run is the one exception, and it is not about the gateway at
// all: with an oauth credential and the budget off — the cloud reviewer's own
// configuration, where the gateway is off — this run's one stage is the one
// stage that reads a pull request's own head, and its posture (D894(a)) is
// what that stage must be launched under whatever the budget says. Such a run
// writes the posture alone: the deny list is left out because both of its
// halves exist for refusals the gateway itself makes. That posture is also the
// one write a local run does not tolerate a failure of: nothing in a stage's
// environment carries it, so a stage whose file could not be written would
// read the head with that head's own hooks and MCP servers enabled, and it
// stops there instead. The plain write goes the same way where a managed
// settings file is already at the path: that file outranks the environment the
// stage is handed, so a stage left reading it would call wherever it says
// rather than at the gateway this run's ledger is kept by.
//
// A stage the run's stage account serves writes none of the gateway's
// variables and none of the pins, for the reason its own environment carries
// none (stageAgentEnv, stagePins): its calls go straight to Anthropic on that
// account; a job's effort pin is the one exception. The file is still written, and that is the point of writing it —
// the managed settings outrank the agent's environment, so the previous
// stage's copy would otherwise route this one at the gateway whatever its
// environment said (P5, the sidecar's own rule).
func (r *run) writeManagedSettings(stage string, pins map[string]string) error {
	gw := r.gateway()
	account := r.stageAccount(stage)
	var effort map[string]string
	if !r.d.Local {
		var err error
		if _, effort, err = r.stageEffort(stage); err != nil {
			return fmt.Errorf("writing Claude Code's managed settings: %w", err)
		}
	}
	r.mu.Lock()
	wrote := r.wroteManaged
	r.mu.Unlock()
	// Once written, the file is rewritten for every stage, or a stage would
	// inherit the previous one's pin.
	if gw == nil && !r.review && account == "" && len(effort) == 0 && !wrote {
		return nil
	}
	vars := map[string]string{}
	if gw == nil || account != "" {
		maps.Copy(vars, effort)
	}
	if gw != nil && account == "" {
		gwVars, err := agent.GatewayVars(r.servedAuth(), *gw, r.parentEnv())
		if err != nil {
			return fmt.Errorf("writing Claude Code's managed settings: %w", err)
		}
		vars = gwVars
		if r.compression != nil {
			// After GatewayVars, not before: the managed settings outrank the
			// agent's environment, so leaving the gateway's URL here would route
			// Claude Code around the sidecar whatever BuildEnv did (P5).
			vars["ANTHROPIC_BASE_URL"] = r.compression.BaseURL
		}
		for k, v := range pins {
			vars[k] = v
		}
	}
	write, deny := agent.WriteManagedSettings, agent.DenyRules(true, r.denyBinaryReads(stage))
	if gw == nil && account == "" {
		deny = nil
	}
	// The posture a stage that reads a head the run does not trust is launched
	// under (D894(a)), read once here because the tolerated write below asks
	// the same question.
	posture := r.review || stage == stageTriage || r.replay != ""
	if posture {
		// A review-mode run's stage reads a pull request's own head, and a
		// reviewer arm's one stage reads another run's patch applied to this
		// checkout (abreplay.go, B1.2), so the settings both are launched
		// under are the review posture (D894(a)): managed hooks only, no
		// project MCP server, and setting sources from the user and managed
		// levels alone. A coding run's own stages — its in-loop review rounds
		// included — keep the file they had, and the triage judge is the one
		// stage of such a run that joins the review-mode one here: it reads a
		// round's findings and must touch nothing, so no hook of the checkout
		// it was shown text from runs while it reads (F25).
		write = agent.WriteReviewManagedSettings
		if r.reviewJob() || r.replay != "" {
			// The independent review job is the one review stage that runs
			// the head's own code (the mutation check) and reads nothing of
			// its own repository, so it is the one that loses the tools that
			// would run or write anything (D891(a)). A coding run's own
			// review rounds, and `fugaro run --pr N --recipe review-only`,
			// are the repository's own run and keep them. The replay arm
			// joins the job and not the run: its checkout is the champion's
			// patch, so the arm's one review is all it has to do there, and
			// a shell over that checkout is what the fence refuses a patch
			// into (B1.2, "the reviewer's read-only tool set").
			deny = append(deny, agent.ReviewJobDenyRules()...)
		}
		if gw == nil {
			deny = nil
		}
	}
	if r.d.Local && !posture {
		// The managed settings directory is the image's, and a local
		// invocation is not refused over one it has no image for (D149). What
		// it does not do is take a file already at the path: that file is not
		// this run's — an organisation's own policy, say — and the managed
		// level outranks the stage's environment, so a stage left reading it
		// would call wherever it says, with this run's ledger reading nothing,
		// while replacing it would take the machine's own settings away (the
		// run removes the file it wrote at its end). A file this run wrote
		// itself, in an earlier stage, is written again as before.
		if !wrote {
			if _, lerr := os.Lstat(r.managedPath()); !os.IsNotExist(lerr) {
				return fmt.Errorf("writing Claude Code's managed settings: %s is already there and this run did not write it; Claude Code reads it in place of the environment this run hands the stage, so the stage's calls would not reach the gateway", r.managedPath())
			}
		}
	}
	if err := write(r.managedPath(), vars, deny); err != nil {
		if r.d.Local && !posture {
			// The one failure tolerated is a write with nothing at the path to
			// replace: no directory at all, or one the developer may not write.
			// The file is still written wherever the developer's machine holds
			// the directory, so the fence is kept where it exists. Said once
			// per run: every stage writes the file.
			//
			// A file the write found there anyway — this run's own, from an
			// earlier stage, or one that appeared since the check above — is
			// what the stage would read instead, for the reasons above, so the
			// run stops rather than warn about a route it does not hold.
			if _, lerr := os.Lstat(r.managedPath()); !os.IsNotExist(lerr) {
				return fmt.Errorf("writing Claude Code's managed settings: %w", err)
			}
			r.mu.Lock()
			warned := r.warnedManagedWrite
			r.warnedManagedWrite = true
			r.mu.Unlock()
			if !warned {
				r.d.Log.Warn("Claude Code's managed settings could not be written for this local run; its stages still reach the gateway through their environment", "err", r.redact(err.Error()))
			}
			return nil
		}
		return fmt.Errorf("writing Claude Code's managed settings: %w", err)
	}
	r.mu.Lock()
	r.wroteManaged = true
	r.mu.Unlock()
	return nil
}

// removeManagedSettings deletes the managed settings file this run wrote:
// they hold the gateway's address and token, dead once the run is over,
// and a local run's file would otherwise redirect every later Claude Code
// on the machine.
func (r *run) removeManagedSettings() {
	r.mu.Lock()
	wrote := r.wroteManaged
	r.wroteManaged = false
	r.mu.Unlock()
	if !wrote {
		return
	}
	if err := os.Remove(r.managedPath()); err != nil && !os.IsNotExist(err) {
		r.d.Log.Warn("removing Claude Code's managed settings failed", "err", r.redact(err.Error()))
	}
}

// checkSettingsRouting refuses any settings file that would send Claude Code
// around the gateway (design §5.1): the checkout's .claude settings, the
// user's, $CLAUDE_CONFIG_DIR's, and anything else in the managed settings
// directory. The runner's own managed file is not read. It returns the
// reason, or "" when all is well.
func (r *run) checkSettingsRouting() string {
	if r.routingKnob() {
		return ""
	}
	parent := r.parentEnv()
	files, err := agent.SettingsFiles(r.d.WorkDir, parent["HOME"], parent["CLAUDE_CONFIG_DIR"], r.managedPath())
	if err != nil {
		return err.Error()
	}
	managedDir := filepath.Dir(r.managedPath())
	for _, f := range files {
		name := f
		if rel, err := filepath.Rel(r.d.WorkDir, f); err == nil && !strings.HasPrefix(rel, "..") {
			name = rel
		}
		fi, err := os.Lstat(f)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Sprintf("%s can't be checked (%v), so it might route Claude Code around Fugaro's gateway; remove it", name, err)
		}
		if filepath.Dir(f) == managedDir && fi.Mode().IsRegular() && agent.IsManagedSettingsTmp(filepath.Base(f)) {
			// What a crashed write of our own left behind: nothing reads
			// it, and the next write would not clear it.
			if os.Remove(f) == nil {
				continue
			}
		}
		if filepath.Dir(f) == managedDir {
			return fmt.Sprintf("%s is in Claude Code's managed settings directory, where only Fugaro's own file may be; remove it", name)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Sprintf("%s is not a regular file, so it might route Claude Code around Fugaro's gateway; remove it", name)
		}
		if fi.Size() > maxSettingsFile {
			return fmt.Sprintf("%s is over %d bytes, too large to check for routing around Fugaro's gateway; remove it", name, maxSettingsFile)
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return fmt.Sprintf("%s can't be read (%v), so it might route Claude Code around Fugaro's gateway; remove it", name, err)
		}
		keys, err := agent.RoutingKeys(data)
		if err != nil {
			return fmt.Sprintf("%s is not valid settings JSON (%v), so it might route Claude Code around Fugaro's gateway; fix or remove it", name, err)
		}
		if len(keys) > 0 {
			return fmt.Sprintf("%s sets %s, which would route Claude Code around Fugaro's gateway; remove it", name, strings.Join(keys, ", "))
		}
	}
	return ""
}

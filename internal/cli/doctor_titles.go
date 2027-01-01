package cli

import "github.com/dimipaun/fugaro/internal/updatecheck"

// doctorShort is one check's short form: the sentence and the fix. A fix is
// one command, "run `<command>`", or empty: the screen never prints a check's
// prose, which stays in --explain and --json. doctorOwnCommandIDs take it from the
// check's own Fix instead.
type doctorShort struct {
	problem string
	fix     string
}

// doctorShorts are the one-sentence, one-fix forms for the checks the default
// view shows. They say the same thing as the check's own text — the same state,
// the same command — in the length a person reads, and the full text is
// unchanged in --json (the check's problem and fix) and under --all.
//
// spend-drift is the entry this table must not have (spend-accuracy SA5.3):
// doctor emits it once per drifting model under the one ID, and R6 asks the
// line a reader sees to name the model and the factor it left the price
// table's band by. A form keyed by the ID alone cannot carry either — the ID
// is the same for every model — so a short sentence here would be a one-line
// stand-in that hides the two facts the line exists for, and the check keeps
// its own sentence, which the default view prints whole.
var doctorShorts = map[string]doctorShort{
	"cli-version": {"a newer Fugaro release is available.", ""},
	// The project's own stamp names a release this binary is below, so every
	// command that acts on the project is refused until it upgrades. The class's
	// line is the whole fix (the upgrade, then `fugaro update`), which is why this
	// entry carries none.
	"cli-below-required": {"this project requires a newer Fugaro release than this binary.", ""},
	// The two dead values U6b reads off every repository's default branch
	// (R15): each line's own fix is the edit that takes the value out, so the
	// entry names the file rather than carrying a fix of its own.
	"repo-plugin-pin":  {"an older Fugaro's plugin pin is still in a repository's .claude/settings.json.", ""},
	"repo-budget-mode": {"a repository's fugaro.yaml still says budget.mode: off, which is not a budget mode any more.", ""},
	// The login unit the daemon runs under was written from an older template,
	// and `fugaro update` re-renders it in place (init_stages.go's unit stage),
	// so the entry carries no fix of its own: the class's command is the whole
	// fix, and `fugaro orchestrator install` is the by-hand form the check's own
	// text keeps for --all and --json.
	"orchestrator-unit":   {"the login unit that runs the orchestrator daemon was written from an older template.", ""},
	"orchestrator-daemon": {"the orchestrator's login unit is loaded but its daemon is not running.", ""},
	// The plugin Claude Code has installed is not the version Fugaro wants:
	// the checkout's pin where it carries one, this binary's own release
	// otherwise (D942). The sentence says the version rather than the pin
	// because the pin is the rarer of the two now — nothing in the tree writes
	// one (D949) — and the line's own command, `fugaro update`, is what
	// installs the right one either way.
	"plugin-install": {"the plugin installed in Claude Code is not the version this Fugaro needs.",
		"run `fugaro update`"},
	"base-image": {"no Fugaro base image is recorded, so image builds start from whatever the repository names.", ""},
	// The published policy node is older than this binary, in two states: one the
	// policy stage of `fugaro update` migrates in place, and one no step reaches.
	// A delete-then-publish loses the node's edits and is right for neither a
	// short keyed by the ID, so the entry carries no fix and the check's own
	// sentence is the command.
	"policy-older-than-binary": {"the published policy is older than this Fugaro, and no run applies it.", ""},
	// The deployed document is older than the one this Fugaro generates, which
	// is the whole of what the ID's states have in common: one of them is below
	// PolicyRulesVersion, where a published policy really is unreadable, and the
	// other is between PolicyRulesVersion and RulesVersion, where the policy is
	// read and enforced and only this release's own additions are missing (the
	// review finding on P2.1). The short said "so a published policy cannot be
	// read" of both, which was false of the second and is the sentence the
	// check's own Problem was rewritten to stop making; the fix line names what
	// the redeploy adds for that generation (rulesMarkerOlderText), so the short
	// stays at the fact the states share.
	"policy-rules-skew": {"the deployed budget rules are older than the generation this Fugaro deploys.", ""},
	"policy-vs-jobs":    {"the jobs run an image older than this Fugaro, so they do not read a published policy.", ""},
	holdCheckID:         {"new runs are on hold.", ""},
<<<<<<< eb06d414ea
	"installation":      {"no Fugaro installation is configured.", "run `fugaro login` with the link an admin sent you (a new project: fugaro setup)"},
	doctorSignInID:      {"whether this computer is signed in to the project.", ""},
||||||| b37e84d50f
	"installation":      {"no Fugaro installation is configured.", "run `fugaro setup`"},
=======
	"installation":      {"no Fugaro installation is configured; join one with `fugaro project join`.", "run `fugaro setup`"},
>>>>>>> 5a9cae4bb141e6c5ca42289bcd869a3902f49c05
	"fugaro-yaml":       {"this checkout's fugaro.yaml is not valid.", "run `fugaro validate`"},
	"gcp-project-line":  {"this checkout's fugaro.yaml has no gcp_project: line, so a run cannot tell its project.", ""},
	// The node is newer than this binary: the release that understands it is not
	// installed yet, so the upgrade is the one command, and the update behind it
	// is the class's line once the binary is new.
	"policy-newer-than-binary":       {"the published policy is newer than this Fugaro, so no run reads it.", "run `" + updatecheck.BrewCommand + "`"},
	"policy-unknown-keys":            {"the published policy holds a key this Fugaro does not know and ignores.", "run `fugaro project policy show`"},
	"allow-list-empty":               {"the published policy admits no repository, so every run stops before it starts.", ""},
	"project-secret-stored":          {"a secret this checkout's jobs mount has no stored version a run can read.", ""},
	"account-in-bundle":              {"a Claude account's token is not in the credentials bundle.", ""},
	"review-signing-missing":         {"the account runs use has no review-signing key, so fugaro review cannot sign.", "run `fugaro update`"},
	"review-signing-orphan":          {"a removed account's review-signing keys are still in the credentials bundle.", ""},
	"claude-accounts-stored":         {"a named Claude account of this repository has no stored token.", ""},
	"project-secret-extra-accessors": {"a project-wide secret still grants a job a repository no longer holds.", "run `fugaro update`"},
	"secret-scope":                   {"which copy Fugaro resolves for each secret this checkout's jobs mount.", "run `fugaro secrets ls --json`"},
	"secret-scope-shadowed":          {"the project's copy is the one a run uses, so a repository copy stored beside it is not read.", ""},
	"project-secret-optional":        {"a workflow's optional key is not stored, and a run of it needs one.", "run `fugaro secrets set anthropic-api-key`"},
	"project-default":                {"the saved default project has no project config.", ""},
	"provider-secret-name":           {"a provider's key is stored under a name Fugaro's convention does not give it.", ""},
	// The vision warning spells the coder, the slot and every image file the
	// base branch tracks, so on a repository with more than one picture it is
	// longer than one screen line: the clip cut it where the file names are,
	// which is the one part the reader has to act on. The short form says the
	// state in one line and leaves the files to --all and --json, while the fix
	// stays the check's own: it carries the repository in a command that can be
	// pasted. Only the warning reaches the default view — the check's three ok
	// states are measurements, and --all prints their own sentence whole — so
	// this line is written for that one state.
	"vision-coder": {"the coder cannot read images, agent.models.vision is unset, and the repository tracks images.", ""},
	"billing-api":  {"the Cloud Billing API is disabled on the project, so doctor and run cannot read the billing state.", ""},
	"terraform":    {"terraform is not on the PATH.", ""},
	"docker":       {"docker is not on the PATH.", ""},

	// The security sweep's warnings. They are printed in the default view — a
	// warning-severity finding is never hidden — and their own sentence names a
	// member, a role and a container, which on the installations the sweep
	// exists for is longer than one screen line: the clip cut it where the names
	// are, which is the one part the reader needs. The short form says the state
	// in one line and leaves the names to --all and --json.
	//
	// The fix stays the check's own here: it carries the member's real name in a
	// command that can be pasted, and a short fix would have to leave a
	// placeholder where that name goes.
	//
	// The wording covers every state of its ID, because an ID is all the lookup
	// has and these checks report both a grant doctor could not derive and a
	// read that did not happen.
	"secret-readers-unexpected": {"a secret this checkout's jobs mount grants a reader Fugaro cannot place, or could not be read.", ""},
	// The secrets-brokering checks (B1.9), the same shape: an ID reports both a
	// state a reader has to act on and a read that did not answer, so each
	// sentence covers its ID's states and leaves the names (the repository, the
	// workflow, the service) to --all and --json. The fix stays the check's own:
	// it names the container or the repository the command needs. The two whose
	// only state is information (bundle-bitbucket-token with nothing proxied,
	// bitbucket-direct on a repository nobody proxied) are counted rather than
	// printed, so their entries are here for the warning state beside them.
	//
	// credentials-service-deployed has no entry here, and it is the one that
	// must not: it is a single ID with six states a reader has to tell apart —
	// the service not deployed, the installation's shared job account that it
	// does not admit, a grant that could not be read, and the two halves of
	// having nothing to serve (an empty bundle, a newest version Secret Manager
	// will not serve) — so a sentence keyed by the ID could only be their union
	// ("not deployed, does not admit a job account, or has nothing in its
	// bundle"), which left a reader to guess which state they were in, under
	// the fix of one of them. The check words its own first sentence per state
	// instead, which is what every entry here is a shorter stand-in for.
	"secret-rotation-age":    {"a stored secret is past the rotation period or the expiry the local config records for it.", ""},
	"bundle-bitbucket-token": {"the credentials service's bundle holds no Bitbucket token, or could not be read.", ""},
	"bitbucket-token-valid":  {"Bitbucket refuses the bundle's Bitbucket token, or could not be asked about it.", ""},
	// T10's three other token lines. The per-token half of
	// bitbucket-token-valid is the prefix below: doctor emits one line per typed
	// token and the ID carries the token's name.
	"bitbucket-tokens-uncovered":  {"a proxied repository no stored Bitbucket token covers is refused before its first git call.", ""},
	"bitbucket-token-broken":      {"a stored Bitbucket token was refused with 401 and the credential state holds it as broken.", ""},
	"bitbucket-token-expiry":      {"a stored Bitbucket token's recorded expiry is near or past.", ""},
	"bitbucket-direct":            {"a job of a proxied Bitbucket repository still mounts its own token, or that could not be read.", ""},
	"launch-route":                {"the credentials service refuses your launches or could not be asked.", "run `fugaro update`"},
	"launch-route-jobs":           {"which Cloud Run jobs a launcher can start could not be checked.", ""},
	"launch-route-grant":          {"the credentials service cannot start some job-shape jobs.", "run `fugaro update`"},
	"launch-route-public":         {"a Cloud Run job can be started by allUsers or allAuthenticatedUsers, which is anyone.", ""},
	"launch-route-unread":         {"some Cloud Run jobs' IAM could not be read, so who can start them is unknown.", ""},
	"firebase-people":             {"a launcher or operator lacks a Firebase role, or the roles could not be read.", ""},
	"batch-launcher-iam":          {"the launchers' Batch jobsEditor grant is not the one Fugaro writes, or could not be read.", ""},
	"allow-list-uncovered":        {"the published policy does not admit a repository this machine's config names.", ""},
	"bitbucket-project-unpinned":  {"a Bitbucket project entry has no pinned UUID, so a reused key would widen it.", ""},
	"bitbucket-project-repointed": {"a pinned Bitbucket project key now names another project.", ""},
	"bitbucket-project-unread":    {"a repository's Bitbucket project could not be looked up.", ""},
	"layer-rigor-repo-unadmitted": {"the project layer's rigor names a repository the policy does not admit, so no run takes it.", ""},
	"creds-broken":                {"a Claude account's token was refused, and no work routes to it until an operator clears the mark.", ""},
	"creds-unknown-state":         {"a credential mark has a state this Fugaro does not read, so the account is held.", ""},
	"creds-rules":                 {"the deployed budget rules lack the credentials family this Fugaro writes, or are unread.", ""},
	"token-signers":               {"who can sign the budget database's sign-in tokens could not be read.", ""},
	// The managed deployer's own grants, the sweep's one warning that is the
	// module's own binding: it carries no remove command, so its own sentence
	// is the one the default view must print, and the sentence above is the
	// path in the length one screen line allows.
	"allow-data-to":                  {"every Claude account and provider serves the repository.", ""},
	"app-installation":               {"the repository has no usable GitHub App installation on record.", ""},
	"batch-apis":                     {"the Compute and Batch APIs a Batch run needs are not both on, or were not read.", ""},
	"batch-artifact-boundary":        {"a run that produces artifacts is never launched on cloud-batch.", ""},
	"batch-block":                    {"this installation's Cloud Batch backend is not set up, or could not be checked.", ""},
	"batch-budget-seal":              {"the Batch budget seal is not the one Fugaro writes, or could not be read.", ""},
	"batch-cost":                     {"the Batch machine type and region are not in the price table, so their cost is not counted.", ""},
	"batch-image-family":             {"the image family a Batch VM boots from is not found, or could not be read.", ""},
	"batch-job-definition":           {"the Batch job definition names a network or subnetwork it cannot use.", ""},
	"batch-job-image":                {"the image a Batch run starts on is not the one this installation resolves.", ""},
	"batch-link-grant":               {"the credentials service cannot read the Batch link, or the grant was unread.", ""},
	"batch-log-exclusion":            {"the log exclusion that keeps Batch logs out of the default sink is not as Fugaro writes it.", ""},
	"batch-log-sink":                 {"the Batch log sink is not as Fugaro writes it, or could not be read.", ""},
	"batch-network":                  {"the Batch network is missing or unusable, or could not be read.", ""},
	"batch-opt-in":                   {"cloud-batch is used but this installation has not opted in.", ""},
	"batch-reaper":                   {"the Batch reaper that sweeps stuck VMs is not set up, or could not be read.", ""},
	"batch-reaper-job":               {"the Cloud Run job that runs the Batch sweep is missing or differs.", ""},
	"batch-reaper-role":              {"the Batch reaper's role is missing or wider than Fugaro writes.", ""},
	"batch-reaper-schedule":          {"the Scheduler job that starts the Batch sweep is missing or differs.", ""},
	"batch-run-account-actas":        {"a launcher cannot act as a Batch run account, or the grant could not be read.", ""},
	"batch-run-account-roles":        {"a Batch run account's roles are not the ones Fugaro writes, or were not read.", ""},
	"batch-run-accounts":             {"a repository's Batch run account is missing, or could not be read.", ""},
	"batch-subnetwork":               {"the Batch subnetwork is missing or unusable, or could not be read.", ""},
	"billing-linked":                 {"the project is not linked to a billing account, or billing could not be read.", ""},
	"bitbucket-own-token-shared-job": {"a repository's own Bitbucket token copy is enabled but its shared job never reads it.", ""},
	"budget-mode":                    {"the project-wide budget mode could not be read, so whether caps are enforced is unknown.", ""},
	"budget-stops":                   {"this release always budgets, and something here stops it.", "run `fugaro update`"},
	"build-budget":                   {"whether an over-cap image build is refused could not be read.", ""},
	"cosign":                         {"cosign is not on the PATH, so a base-image pin cannot be verified.", ""},
	"credential-version":             {"a repository's credential has no stored version in the credentials bundle.", ""},
	"credentials-service":            {"the credentials service is not deployed, or could not be read.", ""},
	"credentials-service-deployed":   {"the credentials service is not deployed, does not admit a job account, or could not be read.", ""},
	"credentials-service-deployers":  {"who can deploy the credentials service, which reads every credential in the bundle.", ""},
	"credentials-service-ready":      {"the credentials service does not yet serve this repository.", ""},
	"default-service-accounts":       {"a default service account holds a primitive role on the project.", ""},
	"dynamic-secret-name":            {"a stored secret has a name the name grammar refuses, so no reader resolves it.", ""},
	"enrolment":                      {"the repository is not enrolled in this project, so no run of it can start.", ""},
	"env-http2debug":                 {"GODEBUG sets http2debug, which prints credentials to stderr.", ""},
	"env-impersonation":              {"service-account impersonation is set, and Fugaro runs as your own credentials only.", ""},
	"env-project":                    {"an environment variable names another project than the installation's.", ""},
	"iam-policy":                     {"the project's IAM policy could not be read with your credentials.", ""},
	"image-catalog":                  {"whether the image catalog decides a workflow's image could not be checked.", ""},
	"image-env-unread":               {"a Cloud Run job's environment could not be read, so which variables a run drops is unknown.", ""},
	"image-map":                      {"the repository's image is not resolved.", ""},
	"image-map-both-members":         {"the project config holds both image maps, and only repo_images is read.", ""},
	"issues-pending":                 {"issues saved on this machine are not yet filed, or could not be read.", "run `fugaro issue list`"},
	"job-and-grant":                  {"the repository's Cloud Run job or its grant is missing, or could not be read.", ""},
	"job-token-grant":                {"which job accounts read the budget token objects could not be checked.", ""},
	"last-run":                       {"the repository's last run could not be looked up.", ""},
	"local-layer-file":               {"this machine's project layer file is not the published one, or is unreadable.", ""},
	"locations":                      {"where this machine's record says each Fugaro thing lives.", ""},
	"managed-audit":                  {"no managed agent apply is recorded for the project in the last two days.", ""},
	"mobile-access":                  {"the mobile service does not follow the phone-access switch yet, or the switch could not be read.", ""},
	"mobile-sync":                    {"phone access is on, and what the identity project stores follows mobile.sync.", ""},
	"orchestrator-breaker":           {"a breaker question is holding the orchestrator, or could not be checked.", ""},
	"orchestrator-identity":          {"the orchestrator's account lacks the grants it needs, or has extra, or was not read.", ""},
	"orchestrator-identity-not-read": {"part of the orchestrator's grants were not read, so they are unknown, not absent.", ""},
	"orchestrator-state-size":        {"the orchestrator's state node is large, or could not be read.", "run `fugaro orchestrator state --sizes`"},
	"orphan-project-accounts":        {"a project service account belongs to no repository any more.", ""},
	"pause-continue":                 {"a continue step bills extra usage outside the budget.", ""},
	"pause-overdue":                  {"a paused run was not resumed at its time.", ""},
	"pause-unread":                   {"some paused runs could not be read.", ""},
	"plugin-settings-caveat":         {"the plugin's wiring may touch the whole of .claude/settings.json.", ""},
	"policy-mode-off":                {"the published policy says budget.mode: off, which stops every run.", "run `fugaro update`"},
	"policy-published":               {"no project policy is published, or it could not be read.", "run `fugaro project policy publish`"},
	"pools-legacy-open":              {"a pool with no owner is served to everyone the roster admits.", ""},
	"project-layer":                  {"which project layer applies to this checkout, or that it could not be read.", ""},
	"project-layer-copy":             {"this machine's project config has no entry for the repository.", ""},
	"project-layer-drift":            {"the last run ran without the project layer.", ""},
	"provider-price-catalog":         {"the provider price catalog is old or unreadable.", ""},
	"provider-zdr-unverified":        {"require_zdr prices provider models at ZDR-eligible endpoints; the account setting is unread.", ""},
	"release":                        {"this binary's release and commit.", ""},
	"repo-bound-jobs":                {"a repository still has a job of its own where a shared job now runs it.", "run `fugaro update`"},
	"repo-yaml-version":              {"a repository's fugaro.yaml still uses a version inside its deprecation window.", ""},
	"reviews-due":                    {"a review period closed and this checkout holds no report for it.", ""},
	"reviews-due-old":                {"the newest review report is more than one period old.", ""},
	"routing-bundle-source":          {"whether the bundle holds the routing table's sources could not be checked.", ""},
	"routing-cache-markers":          {"the routing switch is not published, so cache markers are unpriced.", ""},
	"routing-lone-subscription":      {"the routing table's only source is one subscription.", ""},
	"routing-pause-orchestrator":     {"a pause source is set and the installation has no orchestrator to use it.", ""},
	"routing-resolution":             {"the routing resolution is unresolved.", "run `fugaro project policy show`"},
	"routing-table":                  {"the routing table's sources are listed, or could not be read.", ""},
	"run-index-incomplete":           {"the runs index lags the runs bucket.", ""},
	"runs-bucket-iam":                {"who can write the runs bucket could not be checked.", ""},
	"secrets":                        {"the secrets stored for this repository.", ""},
	"secrets-intake":                 {"the secrets intake is not set up as Fugaro writes it, or could not be read.", ""},
	"security-list":                  {"the security list in force for this checkout.", ""},
	"security-list-unused":           {"a security list row matches no path, so it never escalates a run.", ""},
	"shared-config":                  {"no local config; the shared one is used.", "run `fugaro setup`"},
	"shared-config-differs":          {"the shared config in the runs bucket differs from your local config.", "run `fugaro update`"},
	"shared-image-cap":               {"this installation's shared images are over the cap.", "run `fugaro image prune`"},
	"shared-image-unread":            {"some shared images could not be read in the registry.", ""},
	"workflow-secret-mount":          {"which secrets a job mounts for a workflow.", ""},
	"workflow-secret-mount-unread":   {"a Cloud Run job's template could not be read, so its workflow secrets are unknown.", ""},
	"workspace-firebase":             {"the workspace's Firebase is another project's than the one this config records.", ""},
	"workspace-node":                 {"the workspace's database node is missing or unreadable.", ""},
	"workspace-personal-token":       {"a workspace member's personal token is not as the workspace needs.", ""},
	"workspace-pin":                  {"the workspace pin does not match what this machine records.", ""},
	"workspace-pool":                 {"the workspace's pool is missing or unreadable.", ""},
	"workspace-route":                {"the workspace's route is missing or unreadable.", ""},
	"workspace-service":              {"the workspace's credentials service is not deployed, or could not be read.", ""},
	"xdg-temp-dir":                   {"XDG_* points into a temporary directory, which is not durable.", ""},
	"token-signers-managed":          {"the managed deployer can sign here: it makes accounts and grants itself token-creator on them.", ""},
}

// doctorShortsByPrefix are the short forms for the checks doctor emits once
// per instance (image-config-<workflow>): the instance's own name is in the
// check's text, and the full text stays in --all and --json. A %s in a short
// form is the instance's name, taken from the ID.
//
// The order is the order of the slice and not of a map, so two prefixes that
// both match an ID resolve the same way on every run: a map's iteration order
// is randomised, and a check whose sentence changed between two runs of the
// same binary would be a bug nobody could reproduce.
var doctorShortsByPrefix = []doctorPrefixShort{
	// No short fix: the check's own names the workflow, and its workflow is the
	// one thing a hand-run build needs.
	{prefix: "image-config-", short: doctorShort{problem: "its job image was built from image settings it no longer resolves to."}},
	// The catalog half of the same pair, and its own text is longer than the
	// line: it carries the entry, the definition's sha256 and the record's.
	// The fix stays the check's own either way — the entry's build, which
	// names the entry the ID does not (the ID names the workflow).
	//
	// One prefix, four states (doctor_layer.go's catalogImageChecks and
	// prebuiltSmokeChecks): an entry no build has built, one built from
	// another definition than the runs bucket holds, a prebuilt entry whose
	// reference no smoke has been recorded for, and one whose last smoke was
	// of another reference. The sentence is true of each of them, which is
	// what an ID-keyed line owes a check: an entry whose source is a prebuilt
	// image is never built, so a line that offered only a build's states
	// would name a problem the check cannot report for it at all.
	{prefix: "image-catalog-", short: doctorShort{problem: "a catalog image has no build or smoke of what its jobs start on, or one of another definition."}},
	// The per-token half of bitbucket-token-valid (T10): doctor emits one line
	// per typed Bitbucket token, the ID carries the token's own name, and the
	// sentence is the same for every one of them — refused, or a question
	// Bitbucket did not answer. No short fix: the check's own names the token's
	// document key, which is what `creds set` takes.
	{prefix: "bitbucket-token-valid--", short: doctorShort{problem: "Bitbucket refuses this typed Bitbucket token, or could not be asked about it."}},
	// The sweep's per-instance warnings, one for a member and one for a job
	// account: doctor numbers their IDs (runs-bucket-iam-1, job-token-grant-2,
	// token-signers-3) and their own sentence carries the whole triple, so each
	// gets the one line above and keeps its own fix — the one that names the
	// member.
	//
	// A short form is only ever reached from the default view, and the info
	// lines these prefixes also match — token-signers-owners and
	// token-signers-google-agents, the sweep's own measurements — are never
	// printed by that view: the full text is what --all and --security show
	// either way.
	{prefix: "catalog-needs-", short: doctorShort{problem: "a workflow needs a tag no catalog image carries."}},
	{prefix: "catalog-secret-", short: doctorShort{problem: "a catalog image's definition asks for a secret of its own."}},
	{prefix: "github-app-ladder:", short: doctorShort{problem: "a repository's GitHub App lacks a permission the escalation ladder needs."}},
	{prefix: "github-app-optional:", short: doctorShort{problem: "a repository's GitHub App lacks an optional permission."}},
	{prefix: "github-app-permissions-", short: doctorShort{problem: "a repository's GitHub App lacks a permission Fugaro needs."}},
	{prefix: "github-app:", short: doctorShort{problem: "a repository's GitHub App is not installed, or cannot be checked."}},
	{prefix: "image-env-", short: doctorShort{problem: "a Cloud Run job's environment holds a variable a run drops."}},
	{prefix: "plugin-settings-", short: doctorShort{problem: "a plugin notice about this checkout's .claude/settings.json."}},
	{prefix: "shared-image-missing-", short: doctorShort{problem: "a shared image's digest is gone from the registry, so a job on it cannot start."}},
	{prefix: "timeout-", short: doctorShort{problem: "a check timed out and was skipped."}},
	{prefix: "token-signers-", short: doctorShort{problem: "someone Fugaro does not expect can sign sign-in tokens, or the policy could not be read."}},
	{prefix: "runs-bucket-iam-", short: doctorShort{problem: "a grant on the runs bucket that Fugaro does not write, or one it could not read."}},
	{prefix: "job-token-grant-", short: doctorShort{problem: "a job account's read grant on the budget tokens is not one Fugaro writes, or could not be read."}},
}

// doctorPrefixShort is one per-instance short form: the ID prefix doctor gives
// the check, and the form itself.
type doctorPrefixShort struct {
	prefix string
	short  doctorShort
}

// doctorProjectUpdateIDs are the update-class findings the project-wide stages
// of `fugaro update` own: not the plugin, the login unit, the local config or
// the images the nightly job rebuilds.
var doctorProjectUpdateIDs = []string{"policy-rules-skew"}

// doctorOwnTitleIDs are the findings whose own first sentence stays their line:
// it names the repository, the row or the one of several states the check is in,
// which a title keyed by the ID alone cannot. Their short still stands for the
// census and for `--json`.
var doctorOwnTitleIDs = map[string]bool{
	"credentials-service-deployed": true,
	"firebase-people":              true,
	holdCheckID:                    true,
	"pause-overdue":                true,
	"pause-unread":                 true,
	"repo-bound-jobs":              true,
	"security-list-unused":         true,
	doctorSignInID:                 true,
}

// doctorOwnCommandIDs are the findings (by ID or prefix) whose one command is in
// the check's own Fix, because it carries what only the check knows: the member
// a signer row names, the run a pause holds, the path of this binary. The screen
// prints it only when that Fix names exactly one command (doctorOneCommand).
var doctorOwnCommandIDs = []string{
	"orchestrator-unit",
	"orchestrator-daemon",
	"orchestrator-breaker",
	doctorSignInID,
	holdCheckID,
	"pause-overdue",
	"reviews-due",
	"run-index-incomplete",
	"token-signers-",
	"runs-bucket-iam-",
	"job-token-grant-",
	"image-catalog-",
}

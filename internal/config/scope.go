package config

import "strings"

// Scope is the set of layers a fugaro.yaml key may be set in
// (docs/layered-config/spec.md §5). The Fugaro default is not a scope:
// applyDefaults fills what no layer set.
type Scope uint8

// The layers a key may be set in, narrowest last.
const (
	InProject  Scope = 1 << iota // the project layer's defaults:
	InTemplate                   // a template of the project layer
	InRepo                       // the repository's fugaro.yaml
	InOverride                   // a task flag (--model, --review-rounds, ...)
)

// InNoLayer is the scope of a row no layer of this table may set: a key a
// repository's file may no longer write and that no other layer holds in its
// place, because what replaced it is a different path (release B of
// docs/repo-override-rulings: `ab.rate`'s opt-out is the project layer's
// `ab.repos.<owner/name>`, a key of the layer file's own top-level block rather
// than of the `defaults:` this table governs). The row stays — a key absent
// here is one the readers treat as unknown, and the refusal must name it — and
// String says "none" for it.
const InNoLayer Scope = 0

// ScopeRow is one key and where it may be set. Key is a fugaro.yaml path;
// "*" stands for a workflow name. Why is said when a layer sets the key
// outside its scope.
type ScopeRow struct {
	Key string
	In  Scope
	Why string

	// Retired is where the key is retired (R3 of
	// docs/credentials-belong-to-models/reconciliation.md): the documents a
	// document still writing it is told about, and zero for a live key. It is
	// a subset of In rather than a flag, because a key can be retired in one
	// document and live in the other — a grade's access is retired in a
	// repository's file and is what the project layer still names (F38,
	// whyGrade) — so the mark carries the bit of each document it holds in:
	// InRepo for a repository's own fugaro.yaml, InProject for a project
	// layer's defaults:. RetiredKeys reads this table out.
	Retired Scope

	// RetiredWhy is the sentence a person reads where a document still writes
	// a retired key: RetiredKeyNotes carries it and `fugaro update`,
	// `validate` and `doctor` print it. Empty exactly when Retired is zero.
	RetiredWhy string
}

const (
	whyAnchor           = "it identifies the repository and anchors the project layer"
	whyBranch           = "a project-wide base branch in the launcher-writable project layer would let a bucket writer point image builds at an unreviewed branch; the project's default base branch is the owner's, published to the policy node instead"
	whyPeople           = "reviewers are people of one repository"
	whyFiles            = "it names a file in the repository"
	whyPolicy           = "it is policy: the owner's ceiling lives in the installation config, and a repository can only tighten it"
	whySecrets          = "a template may declare the names a shared workflow needs; the owner's workflow_secrets rule decides which repository may fetch each value"
	whyFollowup         = "it decides whose comments steer a run with the repository's credentials"
	whyRepoShape        = "it is the repository's own"
	whyMerge            = "it is read from the repository's file at its base branch, never from the pull request it judges"
	whyCredentialAccess = "it names a credential or pool the local config (never the project layer) allow-lists, so only the repository's own, PR-reviewed fugaro.yaml may choose among them — the same reason agent.oauth_token is refused here"
	whyRemoved          = "it was removed in 0.7.0 (" + MigrationDoc + ")"
	whyGradeModel       = "the grades are retired: an engine's strength replaces them, so a repository's entry is dropped and named where it is written and refused on the default branch (D3298)"
	whyGovernance       = "it is a guardrail Fugaro ships: the project layer sets it for every repository of the project" +
		" (a top-level key of the layer file, like claude_models) and a repository can only tighten it," +
		" because the per-run cap stays the ceiling and a stage budget is a fraction under it (G6)"

	// whyKept is what every row D3237 kept says beside itself: the owner ruled
	// that the key stays settable in a repository (docs/repo-override-rulings,
	// spec §3), and the scope table and docs/repo-settings.md print the
	// sentence. A lifted row carries none of it: release B took InRepo off
	// those rows (XB1) rather than marking them retired, because "retired"
	// means named and still honoured (D3063, R1). The sentence names no
	// decision number: a person reads it in the refusal a layer out of scope
	// prints.
	whyKept = "the owner kept it settable in a repository"

	// A level's effort still parses and decides nothing: the review craft's own
	// effort does (craft-effort T3a), so the row stays for the reflection test.
	whyLevelEffort = "it is ignored: set crafts.<craft>.effort instead"

	// The retired keys' sentences (R3 of
	// docs/credentials-belong-to-models/reconciliation.md, reworded by MG5 of
	// docs/model-credentials-routing/implementation-plan.md, F46): what a
	// person is told where a document still writes one. Each says what replaced
	// the key — the project's routing table and pools, never a craft's access —
	// and what `fugaro update` does with it, and names the folder once.
	whyRetiredAuth = "a repository has no auth mode any more: the project's routing table and pools say" +
		" which credential reaches which model — `fugaro update` migrates this key into them and offers its" +
		" removal, see docs/model-credentials-routing"
	whyRetiredAccount = "a Claude account is a source the project's routing table names now, and its pools say" +
		" which one serves which model — `fugaro update` migrates this key into them and offers its removal, see" +
		" docs/model-credentials-routing"
	whyRetiredCraftAccess = "a repository's file no longer chooses a credential or pool: the project's routing" +
		" table and pools say which source serves each model — `fugaro update` moves this key there and offers" +
		" its removal, see docs/model-credentials-routing"
)

// keptWhy is a row's own reason with whyKept's sentence after it, so a shared
// sentence (whyPolicy, whyGovernance, whyFiles) carries it only where
// it is composed, never onto a row D3237 did not rule on.
func keptWhy(why string) string { return why + "; " + whyKept }

// Scopes is every fugaro.yaml key and the layers it may be set in. A key
// not listed under a block is unknown. docs/repo-settings.md prints this
// table; TestScopeTableMatchesDocs keeps the two equal.
var Scopes = []ScopeRow{
	{Key: "version", In: InRepo, Why: whyRepoShape},
	{Key: "project", In: InRepo, Why: whyAnchor},
	{Key: "gcp_project", In: InRepo, Why: whyAnchor},
	{Key: "template", In: InRepo, Why: "it chooses a template; the project chooses its default with default_template"},
	{Key: "git.provider", In: InProject | InRepo},
	{Key: "git.base_branch", In: InRepo, Why: keptWhy(whyBranch)},
	{Key: "git.author", In: InRepo, Why: keptWhy(whyRepoShape)},
	{Key: "git.pr.labels", In: InProject | InRepo, Why: whyKept},
	{Key: "git.pr.reviewers", In: InRepo, Why: keptWhy(whyPeople)},
	{Key: "git.pr.early_draft", In: InProject | InRepo, Why: whyKept},
	{Key: "git.pr.checkpoints", In: InProject | InRepo, Why: whyKept},
	{Key: "git.pr.title_pattern", In: InProject | InRepo},
	{Key: "git.pr.title_fallback_prefix", In: InProject | InRepo},
	{Key: "readonly_paths", In: InRepo, Why: "the run reads it from the start commit of the repository's own file, so an agent's edit does not switch it off for the run that makes it"},
	{Key: "merge.rules", In: InRepo, Why: whyMerge},
	{Key: "merge.tests", In: InRepo, Why: whyMerge},
	{Key: "merge.method", In: InRepo, Why: whyMerge},
	{Key: "agent.auth", In: InProject | InRepo, Retired: InProject | InRepo, RetiredWhy: whyRetiredAuth},
	// The model choice (B3, D3237) lost its repository half in release B (XB1):
	// the project sets it for every repository of it, `--model` is the one
	// override left to a run, and a repository's own file that still writes one
	// is refused on the default branch and dropped, named, on any other ref
	// (config.LiftedKeys, config.ResolveDefaultBranch).
	{Key: "agent.model", In: InProject | InOverride},
	{Key: "agent.models.coder", In: InProject},
	{Key: "agent.models.reviewer", In: InProject},
	{Key: "agent.models.background", In: InProject},
	// The vision slot (V1, D2003) is a model a stage runs when its own cannot
	// read an image, set by the project for every repository of it as the three
	// roles beside it are.
	{Key: "agent.models.vision", In: InProject},
	// The diagnose slot (D1607): a local diagnosis's model, which the project
	// sets for every repository of it, exactly as the four slots above it are
	// set. It is not a run's key — no stage is the diagnose one — which is why
	// it is here beside the vision slot rather than with the roles a run reads.
	{Key: "agent.models.diagnose", In: InProject},
	// The crafts (docs/model-crafts/spec.md §3): each craft's model and
	// the credential or pool its calls go out on. A craft's model is a default
	// the project sets for every repository of it, as agent.models.* is; its
	// access is not, and carries agent.oauth_token's own why — one sentence
	// for all of them, because the reason is about the key and not about which
	// craft writes it.
	{Key: "agent.crafts.coder.model", In: InProject},
	{Key: "agent.crafts.coder.access", In: InRepo, Why: whyCredentialAccess, Retired: InRepo, RetiredWhy: whyRetiredCraftAccess},
	{Key: "agent.crafts.review.model", In: InProject},
	{Key: "agent.crafts.review.access", In: InRepo, Why: whyCredentialAccess, Retired: InRepo, RetiredWhy: whyRetiredCraftAccess},
	{Key: "agent.crafts.senior-review.model", In: InProject},
	{Key: "agent.crafts.senior-review.access", In: InRepo, Why: whyCredentialAccess, Retired: InRepo, RetiredWhy: whyRetiredCraftAccess},
	{Key: "agent.crafts.security-review.model", In: InProject},
	{Key: "agent.crafts.security-review.access", In: InRepo, Why: whyCredentialAccess, Retired: InRepo, RetiredWhy: whyRetiredCraftAccess},
	{Key: "agent.crafts.merge-judge.model", In: InProject},
	{Key: "agent.crafts.test-selector.model", In: InProject},
	{Key: "agent.crafts.merge-judge.access", In: InRepo, Why: whyCredentialAccess, Retired: InRepo, RetiredWhy: whyRetiredCraftAccess},
	{Key: "agent.crafts.test-selector.access", In: InRepo, Why: whyCredentialAccess, Retired: InRepo, RetiredWhy: whyRetiredCraftAccess},
	// A craft's skill list (docs/craft-skills, D5520): each layer names what the
	// stages that craft runs load, and the two lists join project first (R2). It
	// is both layers' for the reason git.pr.labels is — the project sets a list
	// its repositories follow, and a repository names its own. The two crafts
	// that make one narrow call have no row: the key is refused there rather
	// than scoped (R2).
	{Key: "agent.crafts.coder.skills", In: InProject | InRepo},
	{Key: "agent.crafts.review.skills", In: InProject | InRepo},
	{Key: "agent.crafts.senior-review.skills", In: InProject | InRepo},
	{Key: "agent.crafts.security-review.skills", In: InProject | InRepo},
	// The retired grades' models (docs/grade-engines D4577) stay lifted keys: a
	// repository's entry is dropped and named, its note pointing at an engine's
	// strength (whyGradeModel).
	{Key: "model_grades.strong.model", In: InNoLayer, Why: whyGradeModel},
	{Key: "model_grades.strongest.model", In: InNoLayer, Why: whyGradeModel},
	{Key: "agent.review_rounds", In: InProject | InRepo | InOverride, Why: whyKept},
	{Key: "agent.max_budget_usd", In: InProject | InRepo | InOverride, Why: whyKept},
	{Key: "agent.instructions", In: InRepo, Why: keptWhy(whyFiles)},
	{Key: "agent.review", In: InRepo, Why: keptWhy(whyFiles)},
	{Key: "agent.max_output_tokens.coder", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "agent.max_output_tokens.reviewer", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "agent.max_run_tokens", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "agent.first_line_review", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.first_line_rounds", In: InProject | InRepo, Why: whyKept},
	// The per-level review block (L1.3, D722): each level's four keys are its
	// own row because a level's settings are read one by one, and either
	// layer may set any of them — the merge is per key, so a project's l1
	// stays in effect beside a repository's l2. The level's model is B3's move
	// like the roles' (XB1): it is the project's alone now, and its effort,
	// none and focus stay the repository's to set.
	{Key: "agent.levels.l1.model", In: InProject},
	{Key: "agent.levels.l1.effort", In: InProject | InRepo, Why: whyLevelEffort},
	{Key: "agent.levels.l1.none", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.levels.l1.focus", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.levels.l2.model", In: InProject},
	{Key: "agent.levels.l2.effort", In: InProject | InRepo, Why: whyLevelEffort},
	{Key: "agent.levels.l2.none", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.levels.l2.focus", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.levels.l3.model", In: InProject},
	{Key: "agent.levels.l3.effort", In: InProject | InRepo, Why: whyLevelEffort},
	{Key: "agent.levels.l3.none", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.levels.l3.focus", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.adversarial_rounds", In: InProject | InRepo, Why: whyKept},
	// The stop rule's time half (the owner's ruling of 2026-11-08) is a share
	// of the run's budget, so it belongs where the timeouts do: a project sets
	// it for the workflows whose budget it knows, and a repository replaces it.
	{Key: "agent.review_stop_fraction", In: InProject | InRepo, Why: whyKept},
	// The keep-warm beat's switch (R10, D2985): a run's own behaviour, turned
	// off where its other behaviour is configured. A project whose deployment
	// shape says the beat is not needed sets it for every repository of it,
	// and a repository replaces it — neither is a widening, because a run
	// that sends no beat is slower at a call and never less correct.
	{Key: "agent.workspace_beat", In: InProject | InRepo, Why: whyKept},
	{Key: "agent.recipe", In: InProject | InRepo | InOverride, Why: whyKept},
	{Key: "agent.oauth_token", In: InRepo | InOverride, Retired: InRepo, RetiredWhy: whyRetiredAccount, Why: "it names a credential identity that only the repository's own, PR-reviewed fugaro.yaml may choose among names the local config (never the project layer) allow-lists"},
	// The context-compression proxy (docs/headroom-compression): the project
	// layer and a template are the launcher-writable bucket object
	// agent.oauth_token already distrusts, and a repository's file decides
	// nothing by writing it either (config.Validate admits no value but off,
	// F16), so the override --no-compression takes is the one scope left.
	{Key: "agent.compression", In: InOverride, Why: "it changes what the model sees on every call, and no value but the empty one it defaults to is admitted, so a repository's file sets nothing by writing it; a template is the same launcher-writable bucket object agent.oauth_token already distrusts for the identical reason"},
	// The triage stage's switch (D1854): the repository's own reviewed file and
	// nothing else, not even a task flag. A launcher writes the task and the
	// project layer travels inside it (task.Spec.ProjectRepos), so a layer key
	// would be a second home for the switch — one reachable from whatever
	// revision the launcher read, including the checkout under review, which
	// could put the stage back after the base branch took it away. D1854 admits
	// the owner's published policy node as the other home; that one arrives as
	// the runner's ceiling (policy.Layer.Triage) and is not this table's.
	{Key: "agent.triage", In: InRepo, Why: keptWhy("it turns a review round's own stage off, and a launcher writes the task and the project layer that travels in it; only the repository's own, PR-reviewed fugaro.yaml — read from the base branch — may set it, the reason agent.compression and agent.oauth_token are refused to a layer")},
	// The review-against-task switch (R7 of docs/review-against-task/): the
	// repository's own reviewed file and nothing else, for the triage switch's
	// reason one step sharper — the key decides whether a review judges a run's
	// own work against what was asked, so a layer a launcher writes is the one
	// home that could turn the check off from the revision under review. D2935
	// admits the owner's published policy node as the other home; that one
	// arrives as the runner's ceiling (policy.Layer.ReviewAgainstTask) and is
	// not this table's.
	{Key: "agent.review_against_task", In: InRepo, Why: keptWhy("it turns off the check every review stage makes of a run's own work, and a launcher writes the task and the project layer that travels in it; only the repository's own, PR-reviewed fugaro.yaml — read from the base branch — may set it, the reason agent.triage beside it and agent.compression are refused to a layer")},
	{Key: "agent.ci", In: InRepo, Why: "it changes how the repository's own commands behave, so only its own fugaro.yaml opts in"},
	{Key: "budget.mode", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "budget.per_run_usd", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "budget.allowed_models", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "budget.per_day_usd", In: InRepo, Why: keptWhy(whyPolicy)},
	{Key: "governance.review_ratio", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "governance.review_floor_calls", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "governance.max_subagents", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "governance.stage_budget", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "governance.stage_tokens", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "governance.stage_timeout", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "governance.tiers", In: InProject | InRepo, Why: keptWhy(whyGovernance)},
	{Key: "workflows.*.template", In: InRepo, Why: "it chooses a template"},
	{Key: "workflows.*.job_shape", In: InRepo, Why: keptWhy("it chooses a job shape of the project policy; the policy is the project's, so a repository picks among the job shapes it defines and never writes them")},
	{Key: "workflows.*.base", In: InTemplate | InRepo, Why: whyRemoved},
	{Key: "workflows.*.checkout", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.image.node", In: InTemplate | InRepo, Why: whyRemoved},
	{Key: "workflows.*.image.jdk", In: InRepo, Why: whyRemoved},
	{Key: "workflows.*.image.apt", In: InTemplate | InRepo},
	{Key: "workflows.*.image.setup", In: InTemplate | InRepo},
	{Key: "workflows.*.image.skip_build_scripts", In: InTemplate | InRepo},
	{Key: "workflows.*.image.tools", In: InTemplate | InRepo},
	{Key: "workflows.*.image.key_files", In: InRepo, Why: whyFiles},
	{Key: "workflows.*.dockerfile", In: InRepo, Why: whyFiles},
	{Key: "workflows.*.commands.build", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.test", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.lint", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.fix", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.render", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.probe", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.preflight", In: InRepo, Why: "use the project's top-level preflight"},
	{Key: "workflows.*.commands.rerun_failed", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.commands.reports", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.cache", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.secrets", In: InTemplate | InRepo, Why: whySecrets},
	{Key: "workflows.*.publications", In: InTemplate | InRepo},
	{Key: "workflows.*.env", In: InTemplate, Why: "set it for the project or a template with fugaro config env"},
	{Key: "workflows.*.resources.cpu", In: InTemplate | InRepo},
	{Key: "workflows.*.resources.memory", In: InTemplate | InRepo},
	{Key: "workflows.*.timeouts.total", In: InTemplate | InRepo | InOverride},
	{Key: "workflows.*.timeouts.stage", In: InTemplate | InRepo},
	{Key: "workflows.*.timeouts.verify", In: InTemplate | InRepo},
	{Key: "workflows.*.timeouts.render", In: InTemplate | InRepo},
	{Key: "workflows.*.timeouts.finalize_reserve", In: InTemplate | InRepo},
	{Key: "workflows.*.rebuild.check", In: InTemplate | InRepo},
	{Key: "workflows.*.rebuild.max_age", In: InTemplate | InRepo},
	{Key: "workflows.*.rebuild.lockfiles", In: InTemplate | InRepo},
	{Key: "workflows.*.rebuild.base", In: InTemplate | InRepo},
	{Key: "workflows.*.rebuild.paths", In: InTemplate | InRepo},
	{Key: "workflows.*.inputs.max_files", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.inputs.max_bytes", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.inputs.max_total_bytes", In: InTemplate | InRepo, Why: whyKept},
	{Key: "workflows.*.test_selection.loop_budget", In: InRepo, Why: whyRepoShape},
	{Key: "workflows.*.test_selection.final_budget", In: InRepo, Why: whyRepoShape},
	{Key: "workflows.*.test_selection.full_ci.workflow", In: InRepo, Why: whyRepoShape},
	{Key: "workflows.*.known_failures.workflow", In: InRepo, Why: whyRepoShape},
	{Key: "workflows.*.known_failures.max", In: InRepo, Why: whyRepoShape},
	// The tags a job of the workflow needs (D1155, spec project-image-catalog
	// §Repo configuration item 3), beside image_name: the catalog's entries are
	// the project's policy and a repository chooses among them, so only its own
	// file may state this reference.
	{Key: "workflows.*.needs", In: InRepo, Why: keptWhy("it is a repository's own reference to an entry of the project's image catalog, and the entries themselves are the project's (D1155)")},
	// A repository's ask for an A/B reviewer arm (the owner's ruling of
	// 2026-11-16, O12): the review level the arm replays over the champion's
	// own recorded patch. The ask turns a second review of this repository's
	// runs on, and the challengers such an arm is admitted against are the
	// project's top-level ab: block's (D556), so only the repository's own,
	// PR-reviewed file may state it, as workflows.*.needs beside it is.
	{Key: "workflows.*.ab.reviewer_arm", In: InRepo, Why: keptWhy("it asks for a second review of this repository's own runs, and the challengers that review is admitted against are the project's (the top-level ab: block, D556), so the repository's own, PR-reviewed file is where the ask is stated")},
	// A repository's A/B opt-out (D556, F18) was the one leaf of the ab: block
	// left to a repository, which could lower the sampling rate to 0 and say
	// nothing else (validateRepoAB). B9 (D3237) moved it to the project with
	// the rest of the block in release B (XB1), so the row admits no layer of
	// this table: what replaces it is `ab.repos.<owner/name>` in the layer
	// file's own top-level ab: block, a path this table does not govern, and a
	// repository's own ab: block is refused on the default branch.
	{Key: "ab.rate", In: InNoLayer, Why: "the repository's opt-out of sampling is the project layer's `ab.repos.<owner/name>`, in the ab: block of the layer file's own, whose rate and every other leaf are the project's (D556)"},
	{Key: "followup.trusted", In: InRepo, Why: keptWhy(whyFollowup)},
	{Key: "followup.allow_public", In: InRepo, Why: keptWhy(whyFollowup)},
	// Both rigor keys were settable in both layers (D20, D20c): the project
	// sets defaults.rigor.default as the mode every repository of the project
	// runs at, and either layer could name area rules. B11 (D3237) moved both
	// to the project in release B (XB1): a repository's level is its
	// `defaults.rigor.repos.<owner/name>` entry and its paths are the member
	// areas of the project's, so the project is the one layer left. A
	// repository cannot loosen the project's area rules by writing its own: the
	// two lists are a union, not a replacement (D20c), and from release B on a
	// repository's list is refused on the default branch.
	{Key: "rigor.default", In: InProject},
	{Key: "rigor.areas", In: InProject},
	// The project layer's per-repository level (LD4, LF4): one repository of
	// the project and the level it runs at, which only a layer that speaks
	// for more than one repository can state. It is where a repository's own
	// level is stated, its file's rigor.default being dropped and named from
	// release A on and refused from release B (XB1), so the key has no
	// repository half.
	{Key: "rigor.repos", In: InProject, Why: "it is the level one repository of the project runs at, which the project layer states for repositories it does not own; a repository's own level is its `rigor.repos.<owner/name>` entry here"},
	// The planning pass (docs/contract-first-decoupling, D1813): a project
	// turns it off for every repository of it, and a repository decides for
	// itself — the key is a preference, so the narrower layer replaces the
	// wider one rather than only tightening it.
	{Key: "planning.decoupling", In: InProject | InRepo, Why: whyKept},
	// Both layers write the security list (D1501), and the project's rows are
	// first in the union (D1506): the project layer says what every repository
	// of the project has to treat as security-sensitive, and a repository adds
	// the trees of its own. The list is a union and never a replacement, so
	// the project layer cannot be overridden from below — the same reason
	// rigor.areas is settable in both.
	{Key: "security.patterns", In: InProject | InRepo, Why: whyKept},
}

// ExecutableKeys are the template and repository keys whose values run as shell, or control
// whether shell a template already describes runs, in the job or in the
// image build (decision L7): a publish that changes one needs
// --executable-changes. image.skip_build_scripts going from true to false
// (or being dropped) turns the dependency install/build scripts back on in
// the image build; going from false to true is reported too (the owner's
// ruling: a direction being safer is not a reason to leave it ungated).
//
// workflows.*.image.tools is here too because it is exactly as powerful as
// image.setup: every mise backend with a URL or host form (cargo:, go:,
// npm:, asdf:/vfox:, ubi:/github:/aqua:) passes ValidMiseTool's charset, and
// a build installs it with the workflow's build secrets mounted, so a mise
// "tool" can name an arbitrary git ref or release to fetch and run
// (install scripts, build.rs, a plugin). That is within the threat model
// for a repository's own reviewed fugaro.yaml, the same as image.setup; a
// template published from the bucket must gate it the same way.
//
// commands.render and commands.probe are here for the same reason
// commands.build is: an artifact recipe's render and probe steps run the
// workflow's own text as shell in the job (design artifact-runs.md §3), so
// a template that sets either must be gated like any other command.
//
// workflows.*.image.skip_build_scripts going from true to false (or being
// dropped) turns the dependency install/build scripts back on in the image
// build; going from false to true is reported too (the owner's ruling: a
// direction being safer is not a reason to leave it ungated).
//
// commands.preflight is a repository's key alone; it is listed because this list
// gates a repository's own write too.
//
// workflows.*.env is a plain setting and not shell, but it decides where a
// command sends a password and what code a tool loads.
//
// commands.test covers a sharded test twice: its value is the shards' run
// joined (so a change to a shard's run moves it), and each shard's own
// rerun_failed is reported under its own label beside it (ShardRerunExecutableKey),
// because that shell text is not in the joined string (F13). A change to a
// shard's when: alone adds no executable and is not here.
var ExecutableKeys = []string{
	"workflows.*.commands.build", "workflows.*.commands.test", "workflows.*.commands.lint", "workflows.*.commands.fix",
	"workflows.*.commands.render", "workflows.*.commands.probe", "workflows.*.commands.preflight",
	"workflows.*.commands.rerun_failed", "workflows.*.image.apt", "workflows.*.image.setup", "workflows.*.image.tools",
	"workflows.*.image.skip_build_scripts",
	"workflows.*.cache.warm",
	"workflows.*.publications",
	"workflows.*.env",
}

// ShardRerunExecutableKey is the --executable-changes label of a sharded
// template's shard-level rerun_failed, F13's gap closed beside
// workflows.*.commands.test: commands.test is the shards' run joined and
// commands.rerun_failed is the workflow-level fallback, so neither moves when
// only one shard's own rerun syntax does. name is the shard's; field is
// "command" or "each", kept apart for commands.rerun_failed's reason — two
// different (command, each) pairs could otherwise join into the same text and
// publish ungated. The label carries the shard's name rather than its index,
// so a reorder is no change and a rename reads as a removal and an addition.
func ShardRerunExecutableKey(name, field string) string {
	return "commands.test[" + name + "].rerun_failed." + field
}

// NonExecutableImageKeys are the Image struct's fields ExecutableKeys
// deliberately leaves out, each with why its value never runs as shell.
// TestEveryImageFieldIsClassified walks Image by reflection and fails if a
// future field is in neither this map nor ExecutableKeys, so a field that
// slips past config publish's --executable-changes gate (PR #244) is a
// compile-time-visible test failure, not a silent gap.
var NonExecutableImageKeys = map[string]string{
	"workflows.*.image.node": "removed in 0.7.0, refused unconditionally by validateImage (" + MigrationDoc + "); never a command",
	"workflows.*.image.jdk":  "removed in 0.7.0, refused unconditionally by validateImage (" + MigrationDoc + "); never reaches a Dockerfile",
	// key_files holds repository paths, not shell: each one is written into
	// the image's checkout loop as a single-quoted word, and validateImage
	// refuses a value that is not a clean relative path, so a path can only
	// name a file in the repository being built.
	"workflows.*.image.key_files": "names repository paths checked out before the source layer, never run as shell",
}

// ScopeOf is the row of path, a fugaro.yaml path with a real workflow name
// ("workflows.web.commands.test") or "*". A path inside a listed key (an
// entry of cache:) is the listed key's. false: no such key.
func ScopeOf(path string) (ScopeRow, bool) {
	parts := strings.Split(starWorkflow(path), ".")
	for n := len(parts); n > 0; n-- {
		if r, ok := scopeRow(strings.Join(parts[:n], ".")); ok {
			return r, true
		}
	}
	return ScopeRow{}, false
}

// starWorkflow is path with its workflow name, if any, replaced by "*".
func starWorkflow(path string) string {
	parts := strings.Split(path, ".")
	if len(parts) >= 2 && parts[0] == "workflows" {
		parts[1] = "*"
	}
	return strings.Join(parts, ".")
}

// scopeRow is the row whose key is exactly key.
func scopeRow(key string) (ScopeRow, bool) {
	for _, r := range Scopes {
		if r.Key == key {
			return r, true
		}
	}
	return ScopeRow{}, false
}

// isBlock reports whether path ("agent", "workflows.*.image") is a block
// that holds listed keys rather than a key itself.
func isBlock(path string) bool {
	for _, r := range Scopes {
		if strings.HasPrefix(r.Key, path+".") {
			return true
		}
	}
	return false
}

// String names the layers of s, as the docs table and the errors do. The empty
// scope is "none" rather than the empty string: it is a row the table holds
// with no layer to name (InNoLayer), and both readers of the answer — the
// layer's refusal and docs/repo-settings.md's table — have to say so rather
// than print nothing.
func (s Scope) String() string {
	if s == InNoLayer {
		return "none"
	}
	var out []string
	for _, l := range []struct {
		bit  Scope
		name string
	}{{InProject, "project"}, {InTemplate, "template"}, {InRepo, "repo"}, {InOverride, "override"}} {
		if s&l.bit != 0 {
			out = append(out, l.name)
		}
	}
	return strings.Join(out, ", ")
}

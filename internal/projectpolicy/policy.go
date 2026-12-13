// Package projectpolicy is the project policy object of the project-centric
// model (docs/project-centric/spec.md §5): one readable node,
// config/policy/shared, its per-repository children under
// config/policy/repos/$slug, and the admin-only config/admin.
//
// Read is the package's entry point, and both sides of the model call it: the
// runner reads the node at run start and fails closed — a node that exists and
// cannot be read or decoded halts the run rather than falling back to the
// ceiling the job's environment was deployed with (internal/runner's
// projectPolicy, task 1.3) — and the launcher reads it before it decides
// whether to mint a run's budget identity and whether a job may be deployed at
// all (internal/cli's policyReadOnce, which the launch gate and init.go's
// readiness gate both call). Phase 1's
// shape is task 1.1 (the object, its paths, its version and its matcher) and
// task 1.2 (the nodes and their rules); the CLI's own `project policy publish`
// is task 1.6 and is not part of this. Beyond those two readers, internal/infra
// writes PathRulesMarker after a rules deploy, and internal/budget/rules' tests
// hold the template's paths in step with the Path* functions
// (TestTemplatePolicyPathsAgreeWithProjectpolicy,
// TestPolicyPathsEscapeASlugLikeBudgetKey — the drift guard lives in that
// package because internal/projectpolicy must not import internal/budget). It
// imports internal/rtdb (the client Read takes), internal/task, internal/policy,
// internal/pricing and internal/config (the carrier a provider entry is decoded
// and validated as, and the rules the budget block is held to), and never
// internal/budget, internal/runner or internal/cli, so a policy can be decoded
// anywhere without a cycle.
//
// Decoding is tolerant in one direction and strict in the other. Unknown JSON
// keys are ignored at the top level, so a policy a newer Fugaro wrote does not
// brick an older runner on a field it does not know; a newer Fugaro that adds
// a *budget* key bumps Version, the one field that can refuse a node (P8).
//
// The strict half exists because a mistake here is silently enforced, not
// merely dropped:
//
//   - every field carries the documented snake_case json tag, so only the
//     documented spellings decode;
//   - the budget block is decoded strictly, the way internal/config decodes
//     fugaro.yaml's budget block ("a misspelt key is an error, never 'no
//     policy'"), and its values — allowed_models entry by entry — are checked
//     as validateBudget checks them: a mode outside off/observe/enforce is
//     refused, because policy.Merge skips a mode it does not recognise and the
//     run then falls back to off — enforcement that silently never turns on,
//     the exact failure this package promises to prevent. Its member names are
//     held to the documented spelling too (checkMemberNames, validBudget):
//     encoding/json folds case, so a strict decode alone would read
//     {"mode": "enforce", "MODE": "off"} as whichever of the two the document
//     wrote last;
//   - model_prices is read with the catalogue's own parser and keeps the
//     catalogue's pointer spelling, so an omitted optional rate keeps its list
//     default instead of being priced at zero; its member names are escaped on
//     the node (an RTDB key cannot hold the "/" or "." of a model ID) and
//     unescaped when the node is read, see Prices — and the names *inside* an
//     entry are held to the documented spelling as the budget block's are, for
//     the same reason;
//   - a providers entry is the document internal/runner's ProvidersFromEnv
//     decodes out of FUGARO_MODEL_PROVIDERS (Provider embeds
//     config.ModelProvider, so the spelling cannot drift) and is checked by
//     internal/config's own ValidateModelProviders, so a base URL that is not
//     https, a kind that is not anthropic-compat, an auth style that is not
//     bearer or x-api-key, an ambiguous empty allow_data_to, a route_fee_pct
//     over the cap or a models list two providers both claim is refused here
//     rather than reaching a run; price_policy is checked against the
//     catalogue's two values beside them, and again by validPricePolicy below,
//     because the node is read by a runner that never parses a config file.
//     An unknown key *inside* an entry is refused, exactly as
//     internal/config's own decoder refuses one in fugaro.yaml, and so is a
//     member name that differs from the documented one only in case
//     (validProviders): a misspelt allow_data_to would otherwise leave the
//     widest setting there is (a nil list means every repository) and a
//     misspelt route_fee_pct would drop the owner's surcharge, silently, on a
//     node an administrator can write by hand — and encoding/json's own
//     matching, which folds case, is one way to misspell a name that the
//     strictness above does not catch by itself. The tolerance that stays is at
//     the top level, where every unknown key is listed in Policy.UnknownKeys:
//     each one is a section of its own, so tolerating it leaves the rest of the
//     policy in force. Inside `routing` the tolerance is the same only while
//     the block still names a switch: an unknown member beside a written
//     `claude` is ignored as an unknown top-level key is, and Decode lists no
//     key of the block — which is why the node is edited as a document rather
//     than as a value of this Fugaro's type (internal/cli's patchPolicyJSON) —
//     but a block that names no `claude` switch at all is refused
//     (validRoutingMembers), because the block has exactly one member that does
//     anything: a misspelt member, or a vendor this release does not route,
//     would otherwise decode to a nil switch and leave every Claude call on the
//     direct route while the node says otherwise. The switch's own values are
//     held to the rules the operator's config loader applies
//     (config.CheckRouting, validRouting), and the member names encoding/json
//     reads them by are held to their spelling (CheckRoutingMemberNames),
//     because a name those checks do not read is not a value anything refuses —
//     it is a value nothing looked at. routing is decoded and validated here
//     and applied by the run that reads it: internal/runner's applyRouting
//     rewrites the run's Claude pins from the switch the block names (Task
//     1b.2), so what the tolerance above costs is a member nothing acts on
//     rather than a switch that does nothing — and these checks are what
//     protect that reader, because nothing acts on the block before they have
//     judged it.
//
// The readable node holds nothing personal and no secret values: every run
// token can read it, and a prompt-injected agent can take the token through
// /proc (§5(2)). Repository-specific parts live under a $slug node the way
// config/caps/repos/$slug does, a provider entry names a secret (never carries
// one) and owner metadata belongs in the admin-only config/admin node.
package projectpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/repourl"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
)

// Policy is the shared, readable node, decoded as JSON.
//
// The `budget` block is the M9a policy (mode, per-run ceiling, allowed models,
// token ceiling); its keys are all-or-nothing in the sense Decode documents: a
// block that names some of them leaves the rest at zero, exactly as
// fugaro.yaml's own budget: block does, and a key that is not documented is an
// error rather than a silently-dropped zero.
type Policy struct {
	Version int    `json:"version"`
	Budget  Budget `json:"budget"`
	// BaseBranch is the project's default base branch (internal/config's
	// EffectiveBaseBranch, layer 3): what a repository of this project runs
	// against when neither its committed fugaro.yaml sets git.base_branch nor
	// its local repos.<r>.base_branch entry names one. It is here and not in
	// the published shared config for the reason every member of this node is:
	// the owner writes it (`fugaro project policy publish`) and the runner
	// fails closed on the node, while the shared file is writable by any
	// launcher — a base branch there would let one move every repository of the
	// project at once. "" means the project sets none, and the value is then
	// main.
	//
	// It is the node's own member and not a per-repository one: the
	// repository entries this node has (config/policy/repos/$slug) carry
	// admissions, and a base branch is not an admission.
	BaseBranch string              `json:"base_branch,omitempty"`
	AllowRepos []string            `json:"allow_repos"`
	Providers  map[string]Provider `json:"providers,omitempty"`
	Prices     Prices              `json:"model_prices,omitempty"` // the owner's price overrides, keyed by model ID (Prices documents the node's own spelling)
	Routing    *Routing            `json:"routing,omitempty"`      // the run applies it (internal/runner's applyRouting); nil = direct (D1b)

	// Credentials are the credentials cascade's settings (D152, D153): the
	// paid-fallback policy, the wait-or-switch threshold, the backoff a
	// credential with no reset time is held for, and the two owner-headroom
	// controls (D142). They live here and nowhere else — D153's ruling is that
	// a repository cannot move a project onto paid tiers, so there is no
	// fugaro.yaml key for any of them (internal/config refuses one) — and the
	// cascade they configure is switched on by routing.claude's `via: cascade`
	// (O3, D150), not by this block: the block says *how* the cascade behaves,
	// the switch says whether it is on.
	//
	// nil is every default (an absent block and a written empty one are the
	// same policy), and the accessors below are how a reader asks: a consumer
	// never reads a member directly, because each member's absent meaning is a
	// value and not a zero (FallbackValue, WaitThresholdDuration,
	// BackoffInitialDuration, BackoffCapDuration, StopsAfterExhaustion,
	// ConcurrencyCap).
	Credentials *Credentials `json:"credentials,omitempty"`

	// Pause is the project's pause settings (R11 of docs/model-credentials-routing,
	// D3184, D3187, D3190): how long a run waits inside its own job for an
	// exhausted credential's reset before it suspends, how short a pause may be
	// and how long one chain may stay paused in total. The credentials service
	// decides between waiting, pausing and halting by them (PR3), and nothing
	// else reads them.
	//
	// **It is ONE new top-level key and not a member of a block the node already
	// carries.** The node is re-read while runs are in flight (the runner at
	// bootstrap, the credentials service on every model call) and every block of
	// it decodes strictly, so a member written inside `credentials` makes a
	// reader of the release behind refuse the WHOLE policy — and that refusal
	// would stop the runs an update promises to leave alone
	// (docs/design/update-in-flight.md). An unknown
	// top-level key is listed in UnknownKeys and tolerated, which is what lets
	// this release publish the block while a release-behind runner keeps serving
	// from `credentials` exactly as it did (F49, R21, the rule ModelRouting
	// above records).
	//
	// nil is every default (an absent block and a written empty one are the same
	// policy), and the accessors below are how a reader asks: a consumer never
	// reads a member directly, because each member's absent meaning is a value
	// and not a zero (WaitInJobDuration, MinPauseDuration, MaxPauseDuration).
	Pause *Pause `json:"pause,omitempty"`

	// Profiles are the project's job profiles (design project-centric §4.1,
	// task 3.1), keyed by profile name. A repository's workflow selects one by
	// name (config.Workflow.JobProfile, default DefaultProfileName) and the
	// runner refuses the run when the policy does not define it (§5(3), fail
	// closed), so this block is a closed set a workflow may only name, never
	// extend. In this release the selection is checked by name only; the
	// profile's cpu, memory, timeout, secrets and allow_repos are validated
	// here and applied by the job layout and admission check of later phase 3
	// tasks (3.2, 3.3), which build the job a run is launched as from it.
	//
	// An absent block is a phase-1 node: it declares no profile, and a workflow
	// that selects one is then refused at run start rather than run on
	// something else. validProfiles holds the block to the rule that makes that
	// safe — a block that is present must define the default.
	Profiles map[string]Profile `json:"profiles,omitempty"`

	// Accounts are the project's Claude accounts, keyed by account name (D3,
	// design project-named-oauth-tokens §4.1): which repositories each
	// account's token may be used by. A profile lists the accounts it serves
	// (config.JobProfile.ClaudeAccounts) and one job is deployed per (profile,
	// provider, account), so this block is what bounds the token a run of an
	// account's job holds — the profile is shared by every repository admitted
	// to it, and the account's list is the per-repository decision.
	//
	// It is derived, never hand-written: publish computes it from the
	// project's local config (DeriveAccounts), and `fugaro update` validates the
	// profiles it deploys against the same block.
	Accounts map[string]Account `json:"accounts,omitempty"`

	// DefaultClaudeAccount is the project's default Claude account: the one
	// every stage of a run uses when nothing more specific does
	// (docs/accounts-add/spec.md §11.1, D873). It names an account of the
	// owner's local claude_accounts, or the reserved "default" for the
	// unsuffixed secret.
	//
	// It travels here rather than through the shared config for Accounts'
	// reason and one of its own: a launcher who could write the runs bucket's
	// shared file could otherwise choose the credential a run's stages go out
	// on, which is a way around the account's own allow_data_to — and the
	// shared file is writable by any launcher, while this node is written only
	// by the owner and the runner fails closed on it. `fugaro project policy
	// publish` copies it from the local config, which is its only store
	// (localcfg.Config.Shared nils it, and sharedForbidden refuses the key
	// there). A project that names none publishes no member at all, so its node
	// is byte for byte what it was before the key existed.
	DefaultClaudeAccount string `json:"default_claude_account,omitempty"`

	// ClaudeAccountStages is the account one stage of a run uses instead of the
	// default, keyed by the run's own stage name (docs/accounts-add/spec.md
	// §11.1): "review" is "the reviewer uses this account". A stage is not a
	// role — config.StageRole folds every stage but review into the coder's, so
	// a role-keyed block could not give review_first an account implement does
	// not use.
	//
	// It is the same member as DefaultClaudeAccount from the other side, copied
	// by the same publish and refused in the shared file for the same reason,
	// and it is one of the two keys that give an api-key run the one Claude
	// account the ruling admits (docs/mixed-credentials/spec.md §11): this
	// one is the stage's own declaration, DefaultClaudeAccount the project's
	// (owner ruling 2026-11-05, which takes rung 4 too where the stage's own
	// model is an Anthropic one). Which stage may take an account either way is
	// the run's own rule.
	//
	// The segment is held to config.RunStages and the name to
	// config.ValidClaudeAccountRef here. What the account may *serve* is the
	// run's business and this node carries no auth: a run may name an account
	// for the senior review and the adversarial review and no other stage, and
	// the retired stage-account mix rule is that rule, applied at the launch and
	// in `fugaro validate`, where the run is resolved. An absent
	// member and a written empty one are the same: the publisher writes nothing
	// for a project that names no stage account.
	ClaudeAccountStages map[string]string `json:"claude_account_stages,omitempty"`

	// CraftCredentials are the project's named credentials (docs/model-crafts/
	// spec.md §1) and CraftPools its named pools of them (spec §2): a type
	// whose secret this node never carries, only its name, because the secret
	// is a Secret Manager entry under that name. They generalise Accounts
	// (D1621) and are published from the owner's local config by the same
	// publish that writes it.
	//
	// They are member names of their own rather than credentials and pools:
	// `credentials` on this node is already the budget cascade block (D152), an
	// unrelated thing, and a JSON member that meant two things would be read as
	// one of them with no error at all.
	//
	// A project that defines none publishes neither member, so its node is byte
	// for byte what it was before they existed (the same rule
	// DefaultClaudeAccount follows).
	CraftCredentials []config.Credential `json:"craft_credentials,omitempty"`
	CraftPools       []config.Pool       `json:"craft_pools,omitempty"`

	// Crafts are the credential or pool each craft's calls go out on (spec §3):
	// the project's answer for the five crafts, which a repository selects
	// among and narrows but never adds to (F25, D1628). A craft's access here
	// names a member of CraftCredentials or CraftPools, or the built-in vertex;
	// what the name resolves to is the run's answer (MC2).
	//
	// It is a pointer for Orchestrator's reason: omitempty is a no-op on a
	// struct, so a value field would write "crafts":{"coder":{},...} into every
	// project's node, and this member is not known to a CLI that predates it —
	// a project that uses no craft would force every teammate to update before
	// it could launch. A project that sets none writes no member, and an absent
	// member and a written empty one are the same block: no craft is set, so
	// every craft resolves to the project's default credential (D1624).
	Crafts *config.Crafts `json:"crafts,omitempty"`

	// ModelGrades are the escalation ladder's two grades (E2, D2039): the
	// model each rung's stronger single pass runs and the credential or pool
	// its calls go out on, the pair a craft carries. They are on this node
	// because the node is the project's published word, read by the daemon
	// that walks the ladder rather than by the process that happens to launch
	// a rung: which model a rung spends on and whose credential its calls go
	// out on is a decision the owner publishes, not one a job's environment
	// carries. The project layer's defaults.model_grades is the other home
	// D2039 gives them, and a repository's own file may name one, which its
	// reader drops and names (config.LiftedKeys).
	//
	// It is a pointer so that a project that sets no grade writes no member,
	// which is what every project is in until it names one: the ladder's rungs
	// then refuse and ask rather than running a model nobody chose, and the
	// node of a project that never set a grade stays byte for byte what it was
	// before this member existed.
	ModelGrades *config.ModelGrades `json:"model_grades,omitempty"`

	// Engines is the project's engine catalog (docs/engines/spec.md, D4120):
	// each name a block of craft models a run may fill its slots from, and
	// Engine is the project's own pick of one of them for its repositories
	// (defaults.engine, D4124) — the default, the per-repository entries and
	// the area rules in the order the resolver reads them.
	//
	// They are the project layer's own blocks and they live here as well
	// because a run reaches the models from THIS node and from nothing the task
	// carries (D4130): the layer a launch reads is launcher-writable, and a run
	// that filled a craft's model out of it could be pointed at a model the
	// owner never published. They are additive and no reader of the release
	// behind enforces anything by them, so neither moves the Version: that
	// reader lists both in UnknownKeys and reads every other member of the node
	// exactly as before (P8, D4133), which is what lets `fugaro update` publish
	// engines while runs are in flight.
	//
	// Engine is a pointer because the byte-for-byte promise is about the bytes:
	// omitempty is a no-op on a struct, so a value would write "engine":{} into
	// every project's node and make the key's skew every launcher's. An absent
	// member and a written empty one are the same answer — the project names no
	// engine, so a run resolves none — and the decode below reads them as one.
	Engines config.Engines      `json:"engines,omitempty"`
	Engine  *config.LayerEngine `json:"engine,omitempty"`

	// SubscriptionSpread is the project's switch over the pools that list more
	// than one Claude OAuth subscription (docs/model-crafts/reconciliation.md
	// F22, D1622, D1636): the successor of the D875 switch `claude_account_auto`
	// held, under the name the pools it governs use, and off is what a run reads
	// until the owner turns it on. With it off a pool of two or more
	// subscriptions serves nothing and each subscription member of a mixed pool
	// is stepped over, so a subscription with an API-key fallback beside it is
	// the shape that works (D1626).
	//
	// It travels here for the account-choice members' reason: the value decides
	// which credential serves a stage, and an environment value of a shared job
	// is launcher-writable, so the owner's own node — written by the publish and
	// read by a run that fails closed — is where it lives. It is a pointer
	// because "the owner wrote false" and "the owner wrote nothing" are two
	// facts: the second is the state every installation is in and the one the
	// node stays byte for byte identical in, and only the first is an owner
	// saying no to a spread the project's pools would otherwise make.
	SubscriptionSpread *bool `json:"subscription_spread,omitempty"`

	// CloneURLs are the project's clone URLs, keyed by canonical repository
	// (Canonical: "github/owner/name", the spelling allow_repos patterns and
	// the runner's slug already use). A repository that is not listed here
	// clones from its provider's usual host, which is what every repository
	// does today; an entry exists for a repository reached another way (a
	// mirror, a proxy, an owner's own host).
	//
	// It is data, not an environment value, because on a project job the clone
	// URL cannot be one: FUGARO_REMOTE is launcher-writable and a shared job
	// sets none, so the runner computes the URL from task.json's repository,
	// the provider the job's name pins and this block (plan task 3.3 step 3,
	// design §4.1(1)). The URL is validated on the node against the same rules
	// the deployer applies (repourl.CloneURL), so an entry can never point a
	// run at another repository or another provider's host. The member names
	// are escaped for RTDB — a canonical name carries slashes — which is
	// CloneURLs' own business and not a reader's.
	CloneURLs CloneURLs `json:"clone_urls,omitempty"`

	// BitbucketToken is the project's Bitbucket credential block (D473, D474,
	// docs/secrets-brokering D493): the repositories that token may reach, and
	// whether the credentials service forwards it for them. It is derived from
	// the project's local config (DeriveBitbucketTokenFor) and is derived whether
	// or not a profile mounts the token, because a proxied run's whole
	// admission is this block — the job it runs in does not hold the
	// credential. A profile that mounts the token is held to it:
	// validProfiles and validBitbucketProfileRepos are the two halves of that
	// rule.
	BitbucketToken *BitbucketToken `json:"bitbucket_token,omitempty"`

	// BitbucketTokens are the project's TYPED Bitbucket tokens (R5): one entry
	// per record of the local config's bitbucket_tokens block, carrying the
	// token's document key, its type, its coverage and the identity the creds
	// state store recorded for it. The credentials service reads it per
	// request to decide which token serves a call, and the runner reads it once
	// at bootstrap to know which accounts are its own (F20); the legacy
	// bitbucket-token key above is not among the entries — it is the untyped
	// record of R3 and is read off this node's own block.
	//
	// It is a TOP-LEVEL key and not a member of the block above, and that is
	// deliberate rather than tidiness: every member of bitbucket_token is
	// refused when it is unknown (validBitbucketTokenBlock), while every
	// unknown top-level key is listed in UnknownKeys and tolerated by a runner
	// of the release behind (P8) and refused by its CLI. A member added inside
	// the block would therefore make every reader of the release behind refuse
	// the WHOLE node — and the node is re-read while runs are in flight (the
	// service reads it per model call and per request), so that refusal would
	// stop runs an update promises to leave alone. The key is the same skew the
	// image_catalog key set (D1156), down to the one line the release notes owe
	// it: an older CLI refuses a node carrying it until it is upgraded, and an
	// older runner keeps serving, falling back to its single GET /user
	// identity.
	//
	// It is a pointer because the promise is about the bytes: omitempty is a
	// no-op on a struct, so a value would write "bitbucket_tokens":{} for every
	// project that names no typed token and make the key's skew every project's.
	// An absent member and a written empty one are the same key — a project
	// that names no typed token — so the node of such a project is byte for
	// byte what it was before this key existed.
	BitbucketTokens *BitbucketTokens `json:"bitbucket_tokens,omitempty"`

	// BitbucketAPIRoots are the Bitbucket API roots the owner allow-lists
	// (D474, task T2.8): the runner accepts FUGARO_BITBUCKET_API_URL only when
	// it is one of these, matched exactly after trimming one trailing "/". The
	// block is data rather than an environment value for the reason CloneURLs
	// is: an environment value on a shared job is launcher-writable, and every
	// run of the project is held to one list.
	BitbucketAPIRoots []string `json:"bitbucket_api_roots,omitempty"`

	// ReviewFloor is the owner's review-level floor (D722, G1): per rigor
	// mode, the levels a run of that mode must run, whatever a lower layer
	// asks for. It belongs to this node for the reason every member does —
	// the owner writes it and the runner fails closed on it — and for a
	// sharper one: the floor exists to stop a launcher turning review off,
	// and the shared file is writable by any launcher, so a floor there could
	// be dropped by the very launcher it is meant to bind
	// (docs/bucket-iam/spec.md §10 L1, L2). `fugaro project policy publish`
	// writes it from the owner's project config, and the runner reads the
	// node at bootstrap and merges the floor as a union (internal/policy's
	// Merge): a lower layer can add a level and never remove one.
	//
	// An absent member and a written empty one are both "no floor": the
	// publisher writes nothing at all for a project that sets none, so the
	// node of such a project is byte for byte what it was before this member
	// existed.
	ReviewFloor map[rigor.Rigor][]policy.Level `json:"review_floor,omitempty"`

	// Followup is the project's own follow-up trust (R1, R2): the account IDs
	// whose PR comments a follow-up run acts on and whether a follow-up may run
	// on a public repository. It belongs to this node for the reason
	// ReviewFloor does — the owner writes it and the runner fails closed on it,
	// while the shared file is writable by any launcher — and `fugaro project
	// policy publish` writes it from the owner's project config. A repository's
	// own `fugaro.yaml` on the base branch wins whole when it writes
	// `followup.trusted`, and the node's list applies when the file is silent
	// (R5). An entry is held to config.ValidateFollowupIDs, a valid ID for
	// either provider, because one list serves repositories of both.
	//
	// An absent member is a project that states no trust of its own: a publish
	// writes nothing for it, so the node of such a project is what it was before
	// this member existed.
	Followup *config.Followup `json:"followup,omitempty"`

	// Triage is the owner's switch for the run's triage stage (D1854): the
	// step that weighs a review round's findings before the fix round takes
	// them. false turns it off for every repository of the installation, true
	// leaves it on where its mode has it at all (config.TriageMode — startup
	// and pro, D1851), and an absent member says nothing.
	//
	// It belongs to this node for the reason ReviewFloor does: it decides how
	// much review a run gets, so a launcher must not be able to move it, and
	// the shared file and the task are both launcher-written
	// (docs/bucket-iam/spec.md §10 L1, L2). The repository's own
	// agent.triage is the other home, and it is the *only* one a repository
	// has: a run merges the node's answer over the file's as the stricter of
	// the two (internal/policy's Merge), so a repository may turn the stage off
	// for itself and may not turn it back on under a node that turned it off.
	//
	// Only false has an effect that true cannot undo, which is why a project
	// that sets neither publishes no member: the node of such a project stays
	// byte for byte what it was before this member existed.
	Triage *bool `json:"triage,omitempty"`

	// ReviewAgainstTask is the owner's switch for checking a pull request
	// against the task it was written for (docs/review-against-task, D2935):
	// every review stage — the in-run first-line, senior and adversarial ones
	// and the review job `fugaro review` launches — is shown the originating
	// run's task and asked whether the change does what it asks. true forces
	// the check on for every repository of the installation, false turns it off
	// for every repository whose own fugaro.yaml does not set the key, and an
	// absent member says nothing.
	//
	// It belongs to this node for Triage's reason: it decides how much review a
	// run gets, so a launcher must not be able to move it, and the shared file
	// and the task are both launcher-written (docs/bucket-iam/spec.md §10 L1,
	// L2). The repository's own agent.review_against_task is the other home, and
	// the merge between the two takes ON as the stricter value
	// (internal/policy's Merge, the inverse of triage): the node's true is not
	// turnable off by a repository, while the node's false is only the
	// project-wide default a repository's own true overrides.
	//
	// It is a pointer because true and false are two statements the merge must
	// tell apart from silence, and because a project that sets neither publishes
	// no member: the node of such a project stays byte for byte what it was
	// before this member existed.
	ReviewAgainstTask *bool `json:"review_against_task,omitempty"`

	// PersonalWorkspaceTokens is R9's switch for the personal half of a
	// workspace's credentials (docs/workspace-credentials/, WC6, D2972): the
	// one place a member's admin says that the workspace's service may serve
	// its people the Claude token each of them stored at the workspace, ahead
	// of the shared entries the run is admitted to. true turns the personal
	// half on, false turns it off, and an absent member is OFF — the state
	// every member is in today, which is what D2972 means by "off by default".
	//
	// It belongs to this node for Triage's reason and one of its own: the
	// switch decides whether a person's own subscription is drawn on instead
	// of the workspace's shared (and paid) ones, so a launcher must not be able
	// to move it, and the shared file and the task are both launcher-written
	// (docs/bucket-iam/spec.md §10 L1, L2). The workspace's service is the only
	// enforcer and reads the key from the member's PUBLISHED policy and from
	// nothing on the member's disk (U8, settled by C1 of the same plan), which
	// is what makes the node its home rather than a plain local-config field.
	//
	// It is a pointer because true and false are two statements a reader must
	// tell apart from silence, and because a project that sets neither publishes
	// no member: the node of such a project stays byte for byte what it was
	// before this member existed. Its key is
	// creds.PersonSwitchKey ("personal_workspace_tokens") and it moves no
	// policy version (R9): the decode tolerates it — an older reader lists it in
	// UnknownKeys, reads every other member exactly as before and, in the runner
	// of the release behind, warns once and keeps enforcing what it does
	// understand (internal/runner/projectpolicy.go).
	//
	// **The decode is not the whole of the skew.** The readers that decide
	// something by the node refuse one carrying a key they do not know rather
	// than acting on part of it: the CLI's launch gate
	// (internal/cli/launch_budget.go, projectPolicyRead), the publish and the
	// migration stage each refuse such a node and name the upgrade. So the
	// moment the member's `fugaro update` publishes this member, an older CLI in
	// that project loses launches on it until it is upgraded — `brew upgrade`
	// and `fugaro update` — which is the skew the `bitbucket_tokens` key set had
	// (docs/releases/v0.25.0.md) and the reason the member's own CLI must be
	// upgraded before the publish that carries the switch.
	PersonalWorkspaceTokens *bool `json:"personal_workspace_tokens,omitempty"`

	// VerifierAccounts are the identities that may ask the credentials
	// service's verify route whether a verdict's signature is that service's
	// (C3.9g3, D1068, D1075): the coordinator's own account once it exists,
	// and the owner's for a manual check. Each entry is a bare address — the
	// `email` claim a Google ID token carries — and never one of the IAM
	// member spellings (user:, serviceAccount:) the installation's launcher
	// and operator lists are written with, which are bindings rather than
	// claims about who may verify.
	//
	// It sits in this node for every member's reason — the owner writes it and
	// the runner fails closed on it — plus the one bitbucket_api_roots has: the
	// shared config in the runs bucket is writable by any launcher, and a
	// launcher who could write this list could admit its own address to the
	// verify route, so the list travels here and `sharedForbidden` refuses it
	// there. `fugaro update`'s policy stage copies it out of the local
	// configuration, and its credentials stage reads it back from this node as
	// the service's own variable, which is why a config that states no list
	// keeps this one rather than emptying the route (localcfg's keep rule).
	//
	// An absent member and a written empty one are the same list: the
	// publisher writes nothing at all for a project that names no verifier, so
	// the node of such a project is byte for byte what it was before this
	// member existed — and no reader of it meets the key's skew (a CLI older
	// than the key refuses a node that carries it).
	VerifierAccounts []string `json:"verifier_accounts,omitempty"`

	// ImageCatalog is the project's image catalog: the named images a
	// repository's workflow runs, each a Dockerfile definition or a reference
	// to a prebuilt image (D1140). It travels the verifier list's way and for
	// the verifier list's reason — the catalog decides what code a job runs
	// and which Dockerfile is fetched to build it, so it is the owner's policy
	// written by `fugaro project policy publish` and read by the runner, never
	// a key the shared config in the runs bucket (which any launcher can
	// write) may carry — plus one of its own: a catalog in the shared file
	// would let a launcher choose the image every teammate's runs execute in.
	// `sharedForbidden` refuses it there, and localcfg's keep rule is what
	// stops a machine whose config is silent emptying a published catalog.
	//
	// It is a pointer because the D1156 promise is about the bytes: omitempty
	// is a no-op on a struct, so a value would write "image_catalog":{} for
	// every project that names no entry and make the key's skew every
	// launcher's. An absent member and a written empty one are the same
	// catalog — Decode normalizes an empty one to nil (decodeImageCatalog) and
	// the publisher writes nothing at all for a project that names no entry —
	// so the node of such a project is byte for byte what it was before this
	// member existed.
	ImageCatalog *ImageCatalog `json:"image_catalog,omitempty"`

	// RepoImages is the project's repository-to-image map, keyed by the
	// repository's canonical name ("<provider>/<owner>/<name>", Canonical —
	// "github/acme/app"). It is ImageMap's successor (D3371): the map must tell
	// a GitHub acme/app and a Bitbucket acme/app apart, which a bare owner/name
	// key cannot, so it is a *new member* rather than the old one with new keys
	// — a key that meant owner/name would otherwise start meaning
	// provider/owner/name under the same name, and an older reader would read a
	// provider as an owner and map the wrong repository, silently. A reader of
	// the release behind sees no map here and refuses loudly instead (R4).
	//
	// It travels ImageMap's road and for its reason: a map that names an image
	// decides what code a job executes, so it is the owner's policy — written by
	// `fugaro image map set` in the local config and published by `fugaro
	// update` — and never a key of the shared config in the runs bucket, which
	// any launcher can write. Refusing the key there (R7) and nil-ing it out of
	// the shared config are T0c's and T0b's; until they land, this reader takes
	// the member wherever it is written.
	//
	// ImageMap stays BESIDE it until a step after the credentials service is
	// redeployed removes it (D3376 as amended): `update` builds images before it
	// rewrites the policy, so a node that still holds the old member is read as
	// it is read today, and the old service never meets a node without a map it
	// knows. While both members are there, this one wins (EffectiveRepoImages,
	// R2).
	//
	// A map with no entry is nil, so a project that maps nothing writes no
	// member and its node is byte for byte what it was before this member
	// existed.
	RepoImages RepoImages `json:"repo_images,omitempty"`

	// WorkflowImages is the project's workflow-to-image map (IM7, F29): the
	// catalog entry each of a repository's workflows runs, keyed by
	// "<provider>/<owner>/<name>/<workflow>". `fugaro update` records a
	// workflow's entry here when it migrates the workflow's image definition
	// into the catalog, and the profile-job launcher is the only reader: a
	// launch of release N resolves its image from repo_images as it does
	// today, so recording a mapping here changes no run of a release that
	// still launches per-repository jobs.
	//
	// It is a member of its own rather than new keys under repo_images
	// (D3371's reason): repo_images answers with one entry for a whole
	// repository, and a key that meant a repository must not start meaning a
	// workflow under the same name (D3606 amended, F29). A reader of the
	// release behind lists it in UnknownKeys and reads the rest of the node.
	//
	// A map with an entry is written as it stands and a map with none is nil,
	// so a project that maps no workflow writes no member and its node is byte
	// for byte what it was before this member existed.
	WorkflowImages WorkflowImages `json:"workflow_images,omitempty"`

	// ImageMap is the project's repo-to-image map in its old form (D1906): the
	// catalog entry each repository's jobs run, keyed by the repository's
	// canonical name ("acme/app" — the spelling a --repo reads as and
	// task.CanonicalRepo lower-cases, and the one every image_map key is held
	// to). It is read until `update` has rewritten it (D3372) and removed by
	// the step after the credentials service (D3376 as amended); RepoImages
	// above is where the map lives from L11 on. It is written
	// here rather than in each repository's fugaro.yaml because a project's
	// repositories are mapped together: fifty repositories are one change
	// rather than fifty, and the map is the project's own decision about which
	// image its jobs run.
	//
	// It travels the catalog's way and for the catalog's reason: a map that
	// named an image decides what code a job executes, so it is the owner's
	// policy — written by `fugaro image map set` in the local config and
	// published by `fugaro update` — and never a key of the shared config in
	// the runs bucket, which any launcher can write. `sharedForbidden` refuses
	// it there and Shared nils it.
	//
	// A value is an entry NAME and not a definition: what the entry is, is the
	// catalog's to say, and a map carrying a second definition would be two
	// documents that can disagree. Whether the name exists is the selection's
	// question, not this reader's — the same split image_name's own reader
	// keeps.
	//
	// A map with no entry is nil, so a project that maps nothing writes no
	// member and its node is byte for byte what it was before this member
	// existed.
	ImageMap ImageMap `json:"image_map,omitempty"`

	// Binaries is the rule that says which paths a run may add a binary at and
	// how large one may be (D981–D983, AR0): the owner's own grant, which the
	// owner's local config states (AR1) and every run reads from this node. It
	// travels every member's road — the owner writes
	// it and the run fails closed on it — and it is here rather than in a
	// repository's `fugaro.yaml` for a sharper reason than most: that file
	// lives in the checkout the run's own agent writes, so a key there would
	// let the coder grant itself the payload it is refused by (D986, F1). The
	// shared config in the runs bucket is refused it too (any launcher can
	// write that one), and the managed publish gate judges the member like
	// every other key no rule reads.
	//
	// It is a pointer because the member's *presence* is a statement: a
	// written block is how an operator takes an admission away on purpose
	// (`binaries: {allow: []}`), while a file that says nothing keeps the
	// list the node already carries (D987, review_floor's rule). So an
	// absent member and a written empty block are the same answer at admission
	// time — both admit nothing — and two different answers at publish time,
	// and folding them together here would leave the publisher unable to tell
	// "clear it" from "say nothing".
	//
	// The distinction is the publisher's, and the node holds no empty block for
	// it to read: an RTDB list is an object with numeric keys, so a written
	// `{"allow": []}` is a write that leaves no member at all (internal/cli's
	// storesNoMember, the rule a publish's own node comparison converges on),
	// and a node that spelling was written to reads back exactly like one
	// nothing was written to. What tells the two apart is the file the publish
	// reads — a pointer that is nil where the file says nothing — while the
	// answer a written empty block asks for is reached by the member being
	// absent: nothing is admitted. A block that carries a value member (an
	// allow list with entries in it, a lowered cap) is a member the database
	// keeps, and is read as the grant it is.
	//
	// The block's own rules are Binaries' decode (binaries.go): the pattern
	// rule of §2.1, the cap's positivity and ceiling, and the strict member
	// reading every block of this node gets.
	Binaries *Binaries `json:"binaries,omitempty"`

	// ReportsCommit is the project's designated repository for committed
	// reports and the folder inside it (D2750, D2751, plan task R14): the one
	// repository a report run may open its pull request in.
	//
	// It is the owner's decision and nobody else's, and it is a top-level
	// member of this node because this node is the one document the owner
	// writes and every run reads: `fugaro.yaml` has no such key (the run's own
	// agent writes that file, so a key there would let a prompt-injected agent
	// designate where its own reports land, D2751), the launcher-writable
	// project layer and the runs bucket's shared config refuse it by name (a
	// launcher who could write it would redirect every report of the project),
	// and the managed publish gate refuses it for a coding agent's publish
	// because no rule of that gate reads it — the answer `binaries` gets, and
	// the right one here rather than a rule.
	//
	// It is a pointer because the member's *presence* is a statement, exactly
	// as Binaries' is: a written empty block is how an operator takes a
	// designation away on purpose (`reports_commit: {}` in the owner's own
	// config, D987), while a file that says nothing keeps the designation the
	// node already carries. The two are the same answer at launch time — no
	// report may be committed anywhere — and two different answers at publish
	// time, so folding them together here would leave the publisher unable to
	// tell "clear it" from "say nothing".
	//
	// The block's own rules are ReportsCommit' decode (reportscommit.go): the
	// required `repo`, the folder's shape, and the strict member reading every
	// block of this node gets.
	ReportsCommit *ReportsCommit `json:"reports_commit,omitempty"`

	// ImageServices is the services each catalog entry's image provides
	// (D1904): the entry's own list, keyed by the entry's name, which a run
	// reads back to start the services its tests need before they run.
	//
	// It is a key of its own BESIDE the catalog and not a member of an entry,
	// and that is F20's answer rather than a spelling choice: the image_catalog
	// block decodes strictly (catalogEntryMembers, DisallowUnknownFields), so a
	// member added inside an entry makes a reader of the release behind refuse
	// the WHOLE node — and a node is re-read while runs are in flight (the
	// credentials service reads it per model call), so that refusal stops runs
	// the update promised to leave alone. Every unknown key at this level is
	// listed in UnknownKeys and tolerated (P8), so an older reader reads
	// everything it understands and goes on; the same reason image_map and
	// bake_repos are keys of their own. The member is published from the
	// catalog's entries by the publisher, which is where the two spellings are
	// kept in step.
	//
	// A map with no entry is nil, so a project whose catalog declares no
	// service writes no member and its node is byte for byte what it was before
	// this key existed.
	ImageServices ImageServices `json:"image_services,omitempty"`

	// ImageEgress is the hosts a fenced command of a run on each catalog
	// entry's image may reach (F6, R1): the entry's own list, keyed by the
	// entry's name, which the runner reads to set up the fence's hosts file and
	// relay. It mirrors ImageServices above, down to its reason for being a key
	// of its own.
	//
	// It is a key of its own BESIDE the catalog and not a member of an entry,
	// and that is F6's answer rather than a spelling choice: the image_catalog
	// block decodes strictly (catalogEntryMembers, DisallowUnknownFields), so a
	// member added inside an entry makes a reader of the release behind refuse
	// the WHOLE node — and a node is re-read while runs are in flight (the
	// credentials service reads it per model call), so that refusal stops runs
	// the update promised to leave alone. Every unknown key at this level is
	// listed in UnknownKeys and tolerated (P8), so an older reader reads
	// everything it understands and goes on. The member is published from the
	// catalog's entries by the publisher (ImageEgressFromCatalog), which is
	// where the two spellings are kept in step.
	//
	// A map with no entry is nil, so a project whose catalog declares no host
	// writes no member and its node is byte for byte what it was before this
	// key existed.
	ImageEgress ImageEgress `json:"image_egress,omitempty"`

	// ImageScanAllow is the project's allowance list for the image leak scan
	// (issue #5146): the path patterns a catalog build's scan excuses for a
	// named scan rule, so a public sample a dependency ships does not refuse
	// the whole entry.
	//
	// It is a key of its own BESIDE the catalog and not a member of an entry,
	// for ImageServices' reason (F20): the image_catalog block decodes strictly
	// (catalogEntryMembers, DisallowUnknownFields), so a member added inside an
	// entry makes a reader of the release behind refuse the WHOLE node — and a
	// node is re-read while runs are in flight, which the HARD RULE forbids.
	// Every unknown key at this level is listed in UnknownKeys and tolerated
	// (P8), so an older reader reads everything it understands and goes on. The
	// list is published from the catalog by the publisher
	// (ScanAllowFromCatalog), which is where the two spellings are kept in step.
	//
	// A list with no allowance is nil, so a project that excuses nothing writes
	// no member and its node is byte for byte what it was before this key
	// existed.
	ImageScanAllow []config.ScanAllowance `json:"image_scan_allow,omitempty"`

	// BakeRepos is whether a repository is baked into the image its job runs
	// (D1901): the setup wizard's "Bake repos into the images for faster job
	// starts?", asked with the answer yes.
	//
	// It is a pointer because the default is yes and therefore absent and true
	// are the same statement: a project that never answered writes no member,
	// and its node is byte for byte what it was before this member existed —
	// while a project that answered no is the only one that has anything to
	// say here. BakesRepos is the rule, stated once for every reader.
	BakeRepos *bool `json:"bake_repos,omitempty"`

	// Orchestrator is the project's block of the orchestrator's guardrails
	// (D1239): how many runs the daemon may have running, how many one cycle
	// may launch and how fast, and the model each decision class runs on
	// (D1234). It travels this node for every member's reason — the owner
	// writes it and it is read as a ceiling, never a key of the shared config
	// in the runs bucket, which any launcher can write — and for its own,
	// which is review_floor's: the block exists to stop one looping cycle
	// launching runs nobody approved, so a launcher who could write it could
	// set the caps that bind it. `sharedForbidden` refuses the key there and
	// localcfg.Config.Shared nils it. `fugaro project policy publish` copies it
	// from the owner's local config, which is its only store.
	//
	// Its reader is the orchestrator daemon (plan task O8), not the runner: a
	// run's job reads this node for the policy it enforces, and this block is
	// the daemon's own ceiling. The daemon merges it over the local config's
	// block (internal/policy's Merge), so a person may only tighten what the
	// project published here and the project may only tighten the defaults
	// Fugaro ships (policy.Orchestrator.WithDefaults).
	//
	// It is a pointer so that a project that sets none writes no member at all
	// — omitempty is a no-op on a struct, and a written "orchestrator":{} for
	// every project would make the key's skew every launcher's — and an absent
	// member and a written empty one are the same block: nothing is set, so
	// every key takes its default (D1239). No member of this node refuses a
	// reader for it: the block is additive and optional, and the version stays
	// Version for the keys added before it (verifier_accounts, review_floor,
	// image_catalog), because what a *runner* must enforce does not change with
	// it — the daemon that enforces it ships in the same release.
	Orchestrator *policy.Orchestrator `json:"orchestrator,omitempty"`

	// OrchestratorEnabled is the switch that decides whether the project's
	// orchestrator daemon launches runs at all (D2701, D2739): the fallback a
	// person reaches for when the daemon is doing the wrong thing, so that
	// handing orchestration back to their own session is one write rather than
	// an uninstall.
	//
	// It is a top-level key of the node and deliberately not a member of the
	// orchestrator block above, which is F35's correction: that block decodes
	// strictly, so a member inside it would make every reader of the release
	// behind refuse the WHOLE node — and the node is re-read while runs are in
	// flight, so that refusal would stop the runs an update promises to leave
	// alone. An unknown top-level key is listed in UnknownKeys and tolerated
	// (P8), so a runner or CLI of the release behind reads the rest of the
	// policy and keeps serving; it simply enforces no switch of its own.
	//
	// It is a pointer because the default is on and therefore absent and true
	// are one statement: a project that never answered writes no member, and
	// its node is byte for byte what it was before this key existed — while a
	// project that turned the daemon off is the only one with anything to say
	// here. False is the only value that can undo the daemon's work, which is
	// why the key is registered as a ceiling (the registry's Tighten, D2701's
	// tighten-only rule): a layer that writes false decides, whatever another
	// layer writes, and no layer may turn it back on over one. OrchestratorOn
	// is that reading, stated once for every caller — and R3 of the same plan
	// is where the daemon comes to ask it.
	OrchestratorEnabled *bool `json:"orchestrator_enabled,omitempty"`

	// IssueSync is the project's issue adapter (D2733): the repositories whose
	// open issues the daemon ingests into the project's backlog, and whether an
	// item with no spec of its own opens an issue in return. Its own file
	// (issuesync.go) carries the block, its rules and the argument for its home
	// on this node.
	//
	// It is a pointer for the reason the switch above is: a project that
	// configures no adapter writes no member, so its node stays byte for byte
	// what it was.
	IssueSync *IssueSync `json:"issue_sync,omitempty"`

	// Mobile is the project's mobile block (D2784, D2785, D2796): the switches
	// and the lists the pairing route, the app's session and the phone's own
	// decisions are read from. Its own file (mobile.go) carries the block, its
	// rules and the argument for its home on this node.
	//
	// It is a pointer for the reason the two members above are: a project that
	// has not run the update that publishes it writes no member, so its node
	// stays byte for byte what it was — and a node with no block reads as
	// mobile disabled (F40, O9).
	Mobile *Mobile `json:"mobile,omitempty"`

	// MobileCrashReports is the switch that decides whether the project's phones
	// send crash reports to the project's Firebase project (D731, D738): the
	// app's one collection switch, on by default and opt-out, and Firebase
	// Analytics is not in the app at all (D731). The app reads it as
	// `crash_reports` off the pairing session's policy and never off this node:
	// `config/policy/**` is not in the paired device's read set (D2791).
	//
	// **It is a top-level key of the node and deliberately not a member of the
	// mobile block above.** That block decodes strictly (decodeMobile's closed
	// member set, DisallowUnknownFields), so a member added inside it makes
	// every reader of the release behind refuse the WHOLE policy — and the node
	// is re-read while runs are in flight (internal/runner's
	// projectpolicy.Read on every run, the credentials service on every model
	// call), so that refusal would stop the runs an update promises to leave
	// alone (docs/design/update-in-flight.md). An unknown top-level key is
	// listed in UnknownKeys and tolerated (P8), so a CLI or a runner of the
	// release behind reads every key it knows and keeps serving; it simply has
	// no switch of its own. It is F46's rule, which the block's own comment in
	// mobile.go states for the block, and the same reason orchestrator_enabled
	// is not a member of the orchestrator block.
	//
	// It is a pointer because the default is on and therefore absent and true
	// are one statement: a project that never answered writes no member, and its
	// node is byte for byte what it was before this key existed — while a
	// project that turned the reports off is the only one with anything to say
	// here. A publish writes the default explicitly for a node that carries none
	// (MobileCrashReportsForPublish), which is what carries the key to an
	// installation that published before it existed, and MobileCrashReportsOn is
	// the reader — which answers a key that is not there **off**, never this
	// default.
	MobileCrashReports *bool `json:"mobile_crash_reports,omitempty"`

	// MobileCompactionThreshold is how full the context may grow, as a whole
	// percent, before this project's phones compact it without being asked
	// (Z2 of docs/mobile-identity-pairing): the app's automatic compaction,
	// read off the session policy's `compact_threshold_percent` and never off
	// this node, because `config/policy/**` is not in the paired device's read
	// set. No key, and a written 0, both mean the project compacts nothing
	// automatically (MobileCompactionThresholdPercent).
	//
	// **It is a top-level key of the node and deliberately not a member of the
	// mobile block above**, for the reason MobileCrashReports is not one: the
	// block decodes strictly, so a member added inside it makes every reader of
	// the release behind refuse the WHOLE policy, and the node is re-read while
	// runs are in flight (docs/design/update-in-flight.md). An unknown
	// top-level key is listed in UnknownKeys and tolerated (P8), so a CLI or a
	// runner of the release behind reads every key it knows and keeps serving.
	//
	// It is a pointer because the absent key and a written one are two
	// statements the node makes differently — nothing said, and "no automatic
	// compaction" said — and only a publish that keeps a written 0 can put the
	// second on a node. The two mean the same thing to every reader
	// (MobileCompactionThresholdPercent answers 0 for both).
	MobileCompactionThreshold *int `json:"mobile_compaction_threshold,omitempty"`

	// ModelRouting is the project's routing table, published: where each model
	// is reached, which repositories each credential may serve, and the pools in
	// the shape C2 gives them (docs/model-credentials-routing, RT4, R21, F49).
	//
	// **It is ONE new top-level key and not a member of a block the node
	// already carries.** `craft_pools` and `craft_credentials` decode strictly
	// in every job image of the installation, so a pool's own new members
	// (`rule`, `principal`, `threshold`) written there make a reader of the
	// release behind refuse the WHOLE policy — and the node is re-read while
	// runs are in flight (internal/runner's projectpolicy.Read on every run, the
	// credentials service on every model call), so that refusal would stop the
	// runs an update promises to leave alone
	// (docs/design/update-in-flight.md). An unknown top-level key is listed in
	// UnknownKeys and tolerated, which is what lets this release publish the
	// table while a release-behind runner keeps serving from `craft_pools`
	// exactly as it did (contract-table.md: the rule that made
	// `bitbucket_tokens`, `orchestrator_enabled` and `mobile_crash_reports`
	// keys of their own rather than members of a block they belong to).
	//
	// It is a pointer and absent for a project that has published no table: the
	// installation's own `model_routing:` block may be empty, and a node that
	// carries no member is byte for byte what it was before this key existed.
	ModelRouting *ModelRouting `json:"model_routing,omitempty"`

	// UnknownKeys lists the top-level keys of the node this Fugaro does not
	// know, sorted. Decode fills it in and never writes it back (json:"-"):
	// the keys are tolerated so that a policy a newer Fugaro wrote does not
	// brick an older reader (P8), but "tolerated" and "silently absent" look
	// the same in a decoded policy — a misspelt per_run_usdc leaves the cap
	// unset and the run then reports no ceiling where the owner set one. The
	// runner logs them (it must keep going: they may be a newer Fugaro's, and
	// it enforces every value it does understand); the CLI refuses them,
	// because the operator is the one who can fix them.
	UnknownKeys []string `json:"-"`
}

// knownTopLevelKeys are the keys Decode reads. Every other key is tolerated
// and listed in Policy.UnknownKeys.
var knownTopLevelKeys = map[string]bool{
	"version": true, "budget": true, "allow_repos": true,
	"providers": true, "model_prices": true, "routing": true,
	"profiles": true, "clone_urls": true, "accounts": true,
	"credentials": true, "base_branch": true,
	"bitbucket_token": true, "bitbucket_tokens": true, "bitbucket_api_roots": true,
	"review_floor": true, "verifier_accounts": true,
	"followup":      true,
	"image_catalog": true,
	// The repository-to-image map's two members (D3371): repo_images is the
	// new one and image_map the old, which stays until a step after the
	// credentials service removes it. Both are top-level keys, so a reader of
	// the release behind lists the new one in UnknownKeys and reads the rest
	// of the policy (R4).
	"repo_images": true, "image_map": true, "bake_repos": true, "image_services": true,
	// The hosts a fenced command of a run may reach (F6, R1): a top-level key
	// beside the catalog, for the reason image_services is one — a reader of the
	// release behind lists it in UnknownKeys and reads the rest of the node.
	"image_egress": true,
	// The leak scan's allowance list (issue #5146): a top-level key beside the
	// catalog, for the reason image_services is one — a reader of the release
	// behind lists it in UnknownKeys and reads the rest of the node.
	"image_scan_allow": true,
	// The workflow-to-image map (IM7, F29): a key of its own, so a reader of
	// the release behind lists it in UnknownKeys and reads every other member
	// of the node.
	"workflow_images":        true,
	"default_claude_account": true, "claude_account_stages": true,
	"crafts": true, "craft_credentials": true, "craft_pools": true,
	"model_grades":        true,
	"subscription_spread": true,
	// The project's engines (docs/engines/spec.md, D4120): the catalog and the
	// project's own pick of one for its repositories. Both are top-level keys
	// and not members of a block, for the reason every key above is one — a
	// reader of the release behind lists them in UnknownKeys and keeps reading
	// the whole policy, which is what lets an update publish engines while runs
	// are in flight (D4133). Engine is a key of its own rather than a member of
	// a block the node already carries, so a catalog a later release grows is a
	// member this reader tolerates rather than a refusal of the whole node.
	"engines": true, "engine": true,
	"orchestrator": true, "binaries": true,
	"reports_commit":      true,
	"triage":              true,
	"review_against_task": true,
	// The member's personal-workspace-tokens switch (R9, D2972): a top-level
	// key and not a member of a block, for the reason the two above are — a
	// reader of the release behind lists it in UnknownKeys and reads every other
	// member, which is what R9 asks of it (an older reader decodes past it and
	// the version does not move). The readers that DECIDE by the node refuse one
	// carrying it and name the upgrade, and the member's own CLI must be
	// upgraded before the publish that carries the switch into it: the doc on
	// Policy.PersonalWorkspaceTokens states the whole of the skew.
	"personal_workspace_tokens": true,
	// The daemon's own two (R1 of docs/orchestrator-graph-estimates): the
	// switch that hands orchestration back (D2701, D2739) and the project's
	// issue adapter (D2733). Both are top-level keys and not members of a
	// block, which is what lets a reader of the release behind list them in
	// UnknownKeys and keep reading the policy (F35, F46).
	"orchestrator_enabled": true,
	"issue_sync":           true,
	// The mobile block (P6 of docs/mobile-identity-pairing): a top-level key and
	// not a member of a block, for the reason the two above are — a reader of
	// the release behind lists it and keeps reading the policy, which is what
	// lets an update publish it while runs are in flight (F35, F46).
	"mobile": true,
	// The app's crash-report switch (T3.1 of docs/review-levels-ab-jobmax, D731,
	// D738): a top-level key BESIDE the mobile block and not a member of it, for
	// the reason orchestrator_enabled is beside the orchestrator block — the
	// block decodes strictly, so a member added inside it is refused by every
	// reader of the release behind, which is what update must never do. Read by
	// MobileCrashReportsOn, which answers an absent key off.
	"mobile_crash_reports": true,
	// The phone's automatic compaction threshold (Z2 of
	// docs/mobile-identity-pairing): a top-level key BESIDE the mobile block and
	// not a member of it, for the reason the switch above is one — the block
	// decodes strictly, so a member added inside it is refused by every reader
	// of the release behind, which is what update must never do. Read by
	// MobileCompactionThresholdPercent, which answers an absent key with no automatic
	// compaction.
	"mobile_compaction_threshold": true,
	// The project's routing table (RT4 of docs/model-credentials-routing): a
	// top-level key and not a member of any block, for the reason every key
	// above is one — a reader of the release behind lists it in UnknownKeys and
	// keeps reading the whole policy, which is what lets an update publish the
	// table while runs are in flight (F49, R21). The pools' own new members live
	// inside it, so `craft_pools` stays byte for byte what that reader decodes.
	"model_routing": true,
	// The project's pause settings (PR9 of docs/model-credentials-routing, R11):
	// a top-level key and not a member of the credentials block, for the reason
	// every key above is one — a reader of the release behind lists it in
	// UnknownKeys and keeps reading the whole policy, which is what lets the
	// update publish it while runs are in flight (F49, R21). A member written
	// inside `credentials` would be refused by that reader instead, and the
	// credentials block is therefore left byte for byte what it decodes.
	"pause": true,
}

// Budget is the ceiling a run is held to. An absent field is zero and means
// "this policy does not set it", the same as a fugaro.yaml budget: block.
type Budget struct {
	Mode          string   `json:"mode"`
	PerRunUSD     float64  `json:"per_run_usd"`
	AllowedModels []string `json:"allowed_models"`
	MaxRunTokens  int64    `json:"max_run_tokens"`
}

// Provider is one model provider entry (§5). It carries the secret's NAME,
// never a value: the node is readable by every run token, and a
// prompt-injected agent can take that token through /proc.
//
// It is config.ModelProvider, embedded rather than respelled, so the policy's
// provider document is byte-for-byte the one internal/runner's
// ProvidersFromEnv decodes out of FUGARO_MODEL_PROVIDERS: kind, base_url,
// auth, secret, models, allow_data_to, route_fee_pct. A respelling here would
// be a second carrier for one document, and the two would drift — a kind of
// drift no test can see, because each side would be self-consistent.
//
// RequireZDR and PricePolicy are the two price-catalogue switches
// (docs/provider-price-catalog/spec.md D3). They live on the carrier
// (config.ModelProvider, beside RouteFeePct) and are NOT respelled here: a
// second declaration of the same key would be shadowed rather than merged,
// and — because Provider embeds a carrier that has its own UnmarshalYAML —
// a decode that went through the carrier would fill one declaration and
// leave the other at zero, which is a switch silently dropped from a
// published policy. One carrier, one declaration: a field copied out of the
// operator's config by name (internal/cli's policyProviders) cannot lose
// either switch, and neither can a decode.
type Provider struct {
	config.ModelProvider
}

// The values price_policy accepts (docs/provider-price-catalog/spec.md D3),
// spelled here as the policy spells them. They are config's own values, kept
// as constants of this package too so a reader of a policy need not import
// internal/config to name one.
const (
	// PricePolicyCheapest charges the cheapest eligible endpoint's price.
	PricePolicyCheapest = config.PricePolicyCheapest
	// PricePolicyHighest charges the dearest eligible endpoint's price, and
	// is what an unset price_policy means (D2644: the charge is what the
	// caps and the ledger are computed from, so the safe end is the one
	// that cannot under-count a call served from a dearer endpoint).
	PricePolicyHighest = config.PricePolicyHighest
)

// RequireZDROn reports whether this route is priced as if only ZDR-eligible
// endpoints may serve it: true unless require_zdr is explicitly false. It is
// the carrier's own accessor (config.ModelProvider.RequireZDROn), named here
// as a policy reader reads it.
func (p Provider) RequireZDROn() bool { return p.ModelProvider.RequireZDROn() }

// EffectivePricePolicy is the policy a route is priced under:
// PricePolicyHighest when the policy does not set one (D2644). It is the
// carrier's own accessor (config.ModelProvider.PricePolicySet), under the
// name this package's readers use.
func (p Provider) EffectivePricePolicy() string { return p.ModelProvider.PricePolicySet() }

// Price is one model's owner-set rates, spelled exactly as the price catalogue
// spells model_prices (internal/pricing/overrides.go's wireRates, and
// internal/localcfg.ModelPrice): input_per_m and output_per_m are required,
// and the optional rates are pointers so that a field left out keeps the list
// default (cache_write_5m 1.25, cache_write_1h 2, cache_read 0.1,
// web_search_per_1k 10), never 0. ImageTokens is the per-image token ceiling
// a call carrying an image block is reserved at (D2001), and a pointer for
// the same reason: left out, the model keeps the ceiling it had, and an
// explicit 0 refuses its images. It does not move the node's Version (D2015):
// nothing was removed or re-meant, and a version an older reader does not know
// refuses the whole node, where this member needs one launch refused — that
// guard is the release's visionSince check, not a version move. Decode checks
// the block with the catalogue's
// own pricing.ParseOverrides as well, so the two spellings cannot drift
// (TestDecodeModelPricesAgreeWithTheCatalog). The model ID it belongs to is
// the map key of Prices, which escapes it on the node and not in Go.
type Price struct {
	InputPerM      *float64   `json:"input_per_m"`
	OutputPerM     *float64   `json:"output_per_m"`
	CacheWrite5m   *float64   `json:"cache_write_5m,omitempty"`
	CacheWrite1h   *float64   `json:"cache_write_1h,omitempty"`
	CacheRead      *float64   `json:"cache_read,omitempty"`
	WebSearchPer1k *float64   `json:"web_search_per_1k,omitempty"`
	ImageTokens    *int64     `json:"image_tokens,omitempty"`
	LongContext    *PriceTier `json:"long_context,omitempty"`
}

// PriceTier is a long-context price that replaces the base rates for the whole
// call once its input passes a threshold.
type PriceTier struct {
	AboveInputTokens int64    `json:"above_input_tokens"`
	InputPerM        *float64 `json:"input_per_m"`
	OutputPerM       *float64 `json:"output_per_m"`
}

// Routing is phase 1b's routing layer (D1a: an object, not a scalar), and this
// release applies it: internal/runner's applyRouting rewrites the run's Claude
// pins from the switch before any consumer reads them, so the block decides
// where a routed call goes and what it costs. nil is today's behaviour, direct
// (D1b).
//
// It is config.Routing, aliased rather than respelled, for the reason Provider
// embeds config.ModelProvider: one document, one declaration. The switch is
// written in the operator's config, validated there against the providers it
// resolves through (config.CheckRouting), and only *delivered* here — so a
// second declaration of the same object would be a second spelling of it, and
// the reader would then hold it to a rule the writer never applied.
type Routing = config.Routing

// ClaudeRoute is the Claude routing switch: an explicit list of Claude IDs,
// never a pattern (D1a). config.RoutingClaude, by the alias above.
type ClaudeRoute = config.RoutingClaude

// ModelRouting is the project's routing table, published: the one top-level key
// a run of this release and the credentials service are served by
// (docs/model-credentials-routing/contract-table.md, RT4).
//
// `entries` is the Table itself — the ordered entries, each source carrying its
// own `admit` list, which is where the per-repository admissions live — and
// `pools` is C2's shape: the project's pools with the three members a pool
// gained here (rule, principal, threshold), which `craft_pools` may not carry.
// The two blocks are the same facts the config holds, and the types are the
// contract's own, so a source or a pool cannot be spelled one way in the
// installation's file and another on the wire.
//
// The members are read the two ways every wire of this tree is read: the WRITER
// reads them strictly and refuses a table RT3's checks refuse (DecodeStrict,
// the publisher's gate — this document decides where a project's calls go and
// what they cost), while every reader tolerates what it does not know (Decode).
// What the key buys is the one thing a member of `craft_pools` cannot: a reader
// of the release behind lists it in UnknownKeys and reads every block it does
// know byte for byte, so an update publishes the table while runs are in flight
// (F49, R21). The same rule holds one release further on, inside the key: a
// member a later release adds here is read by the readers that know it and
// ignored by the ones that do not, because a run in flight meets the newer node
// before its own `fugaro update` can move it — which is why the tolerance has
// to be in the shipped reader and not in the release that grows the key (R25).
type ModelRouting struct {
	// Entries is the table: the model or pattern each entry answers and the
	// chain of sources that may serve it, first usable one wins. nil is a
	// project that has published no entry, which routes nothing.
	Entries routing.Table `json:"entries"`
	// Pools are the project's pools in C2's shape, and they are what the
	// service resolves a source of kind pool against: a pool's members, its
	// rule, its threshold and the principal it belongs to.
	Pools []config.Pool `json:"pools,omitempty"`
	// MigratedRelease is the release of model-credentials-routing whose
	// migration last wrote this table, and it is the marker that tells release
	// 1's migration from release 2's: RT4 publishes the key in release 1 and
	// leaves this member unset, and release 2's X3 sets it to 2 as it empties
	// the retired members in place (R25). The presence of the key is release
	// 1's own marker (contract-pools.md; credsvc's `migrated`), so a reader
	// that waits on release 2 — the job-model switch's gate — cannot use it.
	//
	// A member inside the key and not a top-level key of its own, for the
	// reason the key itself is one: a reader that knows `model_routing`
	// tolerates a member it does not (contract-table.md), so this refuses
	// nothing for release 1 and is read by the release that asks for it.
	MigratedRelease int `json:"migrated_release,omitempty"`
}

// ModelRoutingProblems is routing.Problems asked of this node's table (RT3):
// every problem the published table has against the project's own credentials,
// pools, providers and budget, plus the warnings it carries (today exactly X2's
// lone subscription token, which release 1 reports and release 2 refuses).
//
// It is the writer's gate — DecodeStrict refuses the first problem it reports,
// which is the read a command lands through, and the publisher asks it of the
// table it has just built — so a table `fugaro routing set` or `fugaro
// validate` refuses is a table no door of this release writes into the policy,
// while a node a later release wrote is still READ by every run in flight.
//
// The project is read from the node itself, and the one list the node cannot
// supply whole is the models a run can call: a run's rungs are the run's
// (craft.ModelRungs: the task's grade, a level's model, a pinned role,
// agent.model — none of them a member of this node) and a `--model` override is
// the launcher's, so the models asked about here are the ones the node names:
// the crafts' own and the two grades' (publishedModels). A model no entry
// matches is therefore refused for those and left to the run's own door for the
// rest (R22; RT5 and RT6 are where a person asks the whole ladder).
//
// Check 50 is left unrecorded, which is the refusal R3 asks for: nothing in
// this release records the check as passed, and a Claude model through a
// provider key is what D3196 leaves on the release-1 bridge rather than in a
// table.
func (p *Policy) ModelRoutingProblems() (problems, warnings []routing.Problem) {
	if p == nil || p.ModelRouting == nil {
		return nil, nil
	}
	return routing.Problems(routing.Checks{
		Table:           p.ModelRouting.Entries,
		Models:          p.publishedModels(),
		Credentials:     p.CraftCredentials,
		Pools:           p.routingPools(),
		Providers:       providerCarrier(p.Providers),
		BudgetMode:      p.Budget.Mode,
		BudgetPerRunUSD: p.Budget.PerRunUSD,
	})
}

// routingPools is the pools a source of the table is checked against: the key's
// own list, plus every pool `craft_pools` declares and the key does not name.
//
// The node's pools are in the two blocks at once — `craft_pools` in the shape
// every release reads, `model_routing.pools` in C2's — and this release resolves
// a source of kind pool against the old one: `internal/credsvc`'s own lookup
// walks `craft_pools`, and so does the layer it hands craft.Resolve. A source
// naming a pool that is there and not in the key is therefore a source that
// reaches a credential, and a check that read the key alone would refuse the
// node such a source is published on.
func (p *Policy) routingPools() []config.Pool {
	if len(p.CraftPools) == 0 {
		return p.ModelRouting.Pools
	}
	out := make([]config.Pool, 0, len(p.ModelRouting.Pools)+len(p.CraftPools))
	out = append(out, p.ModelRouting.Pools...)
	for _, pool := range p.CraftPools {
		named := false
		for _, have := range out {
			if have.Name == pool.Name {
				named = true
				break
			}
		}
		if !named {
			out = append(out, pool)
		}
	}
	return out
}

// publishedModels are the models the node itself says a run calls: the five
// crafts, each with what it inherits (config.Crafts.Inherited, so a craft that
// sets no model of its own is the coder's), and the two grades of the
// escalation ladder (E2, D2039). A model the node names twice is named once,
// and one it does not name at all is skipped: a craft with no model anywhere is
// answered by the rungs below it, which are the run's (F17's carve-out).
func (p *Policy) publishedModels() []string {
	var out []string
	seen := make(map[string]bool)
	add := func(model string) {
		if model == "" || seen[model] {
			return
		}
		seen[model] = true
		out = append(out, model)
	}
	if p.Crafts != nil {
		for _, name := range config.CraftNames {
			add(p.Crafts.Inherited(name).Model)
		}
	}
	if p.ModelGrades != nil {
		for _, name := range config.GradeNames {
			add(p.ModelGrades.Of(name).Model)
		}
	}
	return out
}

// ImageCatalog is the project's image catalog, the definitions its jobs are
// built from (D1140, spec.md §Catalog entry). It is config.Catalog, aliased
// rather than respelled, for the reason Routing and Provider are: one
// document, one declaration — the catalog is written and validated by
// internal/config's loader, and this package only delivers it, so a second
// declaration would be a second spelling of it and the reader would then hold
// it to a rule the writer never applied. That loader's own ValidateCatalog is
// what a node's block is checked by, which is what keeps the local
// configuration and the published node from disagreeing about a catalog.
type ImageCatalog = config.Catalog

// catalogEntryMembers and catalogSourceMembers are the member names an entry
// and a source are spelled with, in the node's own json spelling: an entry is
// decoded by encoding/json, which folds a member name before matching it, so
// {"default": true, "Default": false} is one member the decoder reads twice
// and this reader would take the last of — the check below holds every name
// to the documented spelling, as the budget block's and a model_prices
// entry's are held.
// The services an entry declares are deliberately NOT one of an entry's
// members (F20, D1904): this list is what holds the block to the members a
// release reads, and a member here that release does not carry is refused by
// DisallowUnknownFields as the WHOLE policy rather than the block — so adding
// the entry key would make every reader of the release behind stop on a node
// `fugaro update` publishes while runs are in flight (the credentials service
// re-reads it per model call), which the HARD RULE forbids. The fact travels
// as the top-level ImageServices key instead, where an unknown key is listed
// in UnknownKeys and tolerated (P8), and config.Entry carries the list as a
// config-only field whose json spelling is "-" so no writer can put it in the
// block. TestEntryServicesRunInFlightKeepsReading pins both halves.
var (
	catalogEntryMembers  = []string{"name", "tags", "source", "description", "default"}
	catalogSourceMembers = []string{"kind", "repo", "path", "branch", "context", "inline", "image"}
)

// RouteCascade is routing.claude's cascade value (O3, D150): the switch that
// turns the credentials cascade on for a `cascade` workflow. It is config's own
// value, aliased, for the reason Routing is aliased — one switch, one
// declaration — and it is named here because the policy is where an operator
// reads it.
//
// It needs no provider claim while tier C for Claude is off (O3, C3.6), so a
// project turns the cascade on by writing the via alone: nothing about where a
// Claude call goes changes, only which credential carries it.
const RouteCascade = config.RouteCascade

// The values credentials.fallback accepts (D152), spelled as the node spells
// them. There is no third value: the cascade is A→B→C or A alone, and a name
// outside these two is refused rather than read as one of them.
const (
	// FallbackOAuthOnly is what an absent fallback means, and it is what today's
	// OAuth runs do: never spend the project's money, wait for the shared
	// token's reset instead (and let the run wait, whatever the threshold —
	// the threshold decides between waiting and failing over, and there is
	// nothing to fail over to).
	FallbackOAuthOnly = "oauth-only"
	// FallbackAuto is the cascade: tier A, then the project's Anthropic API key
	// (tier B), then tier C where it is on. It must be written, and D152 refuses
	// it without an enforcing per-run ceiling, because it is the value that
	// starts spending.
	FallbackAuto = "auto"
)

// The cascade's defaults (D153): a 15-minute wait-or-switch threshold, and a
// backoff of 15 minutes doubling to a 5-hour cap for a credential whose
// exhaustion came with no reset time. They are what an absent member means, so
// a project that writes nothing gets the spec's resolved behaviour rather than
// a zero — a zero threshold would fail over on every exhaustion, and a zero cap
// is a wait that never doubles.
const (
	DefaultWaitThreshold       = 15 * time.Minute
	DefaultBackoffInitial      = 15 * time.Minute
	DefaultBackoffCap          = 5 * time.Hour
	DefaultConcurrencyPerToken = 1
)

// Credentials is the cascade's settings block (D152, D153). Every member is
// optional and every accessor below answers what an absent one means, so the
// two spellings of "the operator wrote nothing" — an absent block and an empty
// one — are one policy.
//
// The two controls are D142's owner-headroom pair, and their defaults are the
// protective ones. The plan names defaults for the threshold and the backoff
// only, so the two are this task's decision, made on D142's own ground: the
// tier-A credentials are subscription tokens somebody donated, and a project
// that has not decided may not spend one of them more than once in a window and
// may not run more than one run at a time against one. Both are written to be
// turned off — false, and 0 — and neither is written to be turned on quietly.
//
// The yaml tags spell the block the same way the json ones do, because the same
// block is written in two documents from this release on (D2607, F23): the node
// the owner publishes and its own local config, whose key `credential_cascade`
// is the cascade's carrier — the local `credentials` key is already the list of
// typed credentials, so the node's `credentials` member and the local list are
// never read as one. A member named `waitthreshold` in the file and
// `wait_threshold` in the node would be two keys a person has to keep in step
// by hand, and the file's own strict decode would refuse the node's spelling
// (the arrangement Binaries has).
type Credentials struct {
	// Fallback is FallbackOAuthOnly or FallbackAuto; absent is
	// FallbackOAuthOnly (D152). A written FallbackAuto needs the budget block
	// to be enforcing with a positive per_run_usd, which Decode refuses
	// otherwise: `auto` is the one value that starts spending the project's
	// money, and it may not be reached by writing one word.
	Fallback string `json:"fallback,omitempty" yaml:"fallback,omitempty"`
	// WaitThreshold is how long a run waits for an exhausted credential's reset
	// before failing over to the next tier (the spec's wait-or-switch rule),
	// as a duration string read by config.ParseDuration. Under
	// FallbackOAuthOnly it is ignored: there is nothing to fail over to, so the
	// run waits for the earliest reset whatever the threshold says (D152).
	WaitThreshold string `json:"wait_threshold,omitempty" yaml:"wait_threshold,omitempty"`
	// Backoff is the wait a credential is held for when its exhaustion reported
	// no reset time. nil is DefaultBackoffInitial / DefaultBackoffCap.
	Backoff *Backoff `json:"backoff,omitempty" yaml:"backoff,omitempty"`
	// StopAfterExhaustionPerWindow is D142's first control: a pointer so that
	// "the operator wrote false" and "the operator wrote nothing" are different
	// states, since the absent one means true (StopsAfterExhaustion). It is a
	// *bool rather than a bool for the same reason require_zdr is:
	// encoding/json fills an absent key with the zero value, and false is the
	// zero value, so a plain bool could not tell the protective default from
	// the opt-out.
	StopAfterExhaustionPerWindow *bool `json:"stop_after_exhaustion_per_window,omitempty" yaml:"stop_after_exhaustion_per_window,omitempty"`
	// ConcurrencyPerToken is D142's second control: at most this many runs may
	// hold one shared credential at a time. A pointer, so an absent key (one
	// run at a time, DefaultConcurrencyPerToken) is not the written 0, which
	// means no cap at all.
	ConcurrencyPerToken *int `json:"concurrency_per_token,omitempty" yaml:"concurrency_per_token,omitempty"`
}

// Backoff is the wait a backed-off credential is held for: `initial` the first
// time, doubling on each failed probe up to `cap` (the spec's resolved default,
// D153). Either member may be left out, and one left out is its default.
type Backoff struct {
	Initial string `json:"initial,omitempty" yaml:"initial,omitempty"`
	Cap     string `json:"cap,omitempty" yaml:"cap,omitempty"`
}

// credentialsMembers, backoffMembers are the member names the two structs are
// spelled with, read from their own json tags (carrierMembers) so a field this
// type gains is held to its spelling without a second list — the same
// arrangement accountMembers and profileMembers have.
var (
	credentialsMembers = carrierMembers(reflect.TypeOf(Credentials{}))
	backoffMembers     = carrierMembers(reflect.TypeOf(Backoff{}))
	// orchestratorMembers is the block's own names, and the class names of
	// policy.Orchestrator.DecisionModelPerClass are inside it as map keys: a
	// class that is not one of the two, or one written twice in another case,
	// is refused by policy.ValidOrchestrator below rather than here, because a
	// map's keys are values and not member names this decoder can hold to a
	// list.
	orchestratorMembers = carrierMembers(reflect.TypeOf(policy.Orchestrator{}))
)

// FallbackValue is the paid-fallback policy in force: FallbackOAuthOnly when
// the member is absent (D152) and the written value otherwise. It is nil-safe,
// so a policy with no credentials block reads today's behaviour rather than a
// zero string no comparison matches.
func (c *Credentials) FallbackValue() string {
	if c == nil || c.Fallback == "" {
		return FallbackOAuthOnly
	}
	return c.Fallback
}

// WaitThresholdDuration is the wait-or-switch threshold in force: the written
// duration, or DefaultWaitThreshold.
func (c *Credentials) WaitThresholdDuration() time.Duration {
	if c == nil {
		return DefaultWaitThreshold
	}
	return credentialsDuration(c.WaitThreshold, DefaultWaitThreshold)
}

// BackoffInitialDuration is the first wait of a credential backed off with no
// reset time: the written duration, or DefaultBackoffInitial.
func (c *Credentials) BackoffInitialDuration() time.Duration {
	if c == nil || c.Backoff == nil {
		return DefaultBackoffInitial
	}
	return credentialsDuration(c.Backoff.Initial, DefaultBackoffInitial)
}

// BackoffCapDuration is the longest wait the doubling reaches: the written
// duration, or DefaultBackoffCap.
func (c *Credentials) BackoffCapDuration() time.Duration {
	if c == nil || c.Backoff == nil {
		return DefaultBackoffCap
	}
	return credentialsDuration(c.Backoff.Cap, DefaultBackoffCap)
}

// StopsAfterExhaustion reports D142's first control: true unless the operator
// wrote false. The pointer is what makes that sentence possible — an absent key
// is the protective default, and only a written false is an opt-out.
func (c *Credentials) StopsAfterExhaustion() bool {
	return c == nil || c.StopAfterExhaustionPerWindow == nil || *c.StopAfterExhaustionPerWindow
}

// ConcurrencyCap is D142's second control: the number of runs that may hold one
// shared credential at a time, DefaultConcurrencyPerToken when the key is
// absent, and 0 when the operator wrote 0 — 0 is the written "no cap", and it
// is deliberately not the absent key's meaning.
func (c *Credentials) ConcurrencyCap() int {
	if c == nil || c.ConcurrencyPerToken == nil {
		return DefaultConcurrencyPerToken
	}
	return *c.ConcurrencyPerToken
}

// credentialsDuration reads a written duration, or answers def when the member
// was not written. A value that is not a positive duration answers def too, and
// that case is unreachable through the node: Decode refuses it
// (validCredentialsDuration). It is spelled this way rather than as an error
// because the alternative for a hand-built policy is a zero — and a zero
// threshold fails over on every exhaustion, while a zero backoff cap is a wait
// that never doubles. A reader that cannot be given a bad value must not turn
// one into the most permissive setting there is.
func credentialsDuration(value string, def time.Duration) time.Duration {
	if value == "" {
		return def
	}
	d, err := config.ParseDuration(value)
	if err != nil || d <= 0 {
		return def
	}
	return d
}

// checkCredentialsMembers holds the block's member names to the documented
// spelling — the top level and the backoff block inside it — for the reason
// checkMemberNames gives: encoding/json folds a member name, so a strict decode
// alone reads {"fallback": ..., "Fallback": ...} as whichever the document
// wrote last. What a folded name costs here is a *setting*: a misspelt
// concurrency_per_token leaves the cap at its default while the node appears to
// state one, and a misspelt fallback leaves the cascade at oauth-only under a
// node that reads as auto.
//
// The member-name lists are derived from the structs (carrierMembers), and what
// the check adds over the strict decode is the fold: a name no member answers
// to is refused by DisallowUnknownFields first.
func checkCredentialsMembers(raw json.RawMessage) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return fmt.Errorf("projectpolicy: credentials: %w", err)
	}
	if err := checkMemberNames("credentials", names, credentialsMembers); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return fmt.Errorf("projectpolicy: credentials: %w", err)
	}
	b, ok := members["backoff"]
	if !ok || IsNull(b) {
		return nil
	}
	bnames, err := objectMemberNames(b)
	if err != nil {
		return fmt.Errorf("projectpolicy: credentials.backoff: %w", err)
	}
	if err := checkMemberNames("credentials.backoff", bnames, backoffMembers); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	return nil
}

// checkOrchestratorMembers holds the block's member names to the names the
// carrier is spelled with (orchestratorMembers, read from the tags), and the
// class names inside decision_model_per_class to being written once each.
//
// A member the carrier does not have at all is refused by the strict decode
// that follows (DisallowUnknownFields), and this is what refuses one that is a
// modelled member in another case: encoding/json folds a member name by Unicode
// simple case folding before it matches it, so a node writing Max_Running sets
// max_running, and which member this Fugaro read would depend on the order the
// keys were written in.
//
// The class names are map keys, which encoding/json matches exactly and folds
// no case of — a class this Fugaro does not know is refused by
// policy.ValidOrchestrator below — but a class written twice would be read as
// the last of the two models, so the duplicate half is checked here
// (checkNoDuplicateNames).
func checkOrchestratorMembers(raw json.RawMessage) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return fmt.Errorf("projectpolicy: orchestrator: %w", err)
	}
	if err := checkMemberNames("orchestrator", names, orchestratorMembers); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return fmt.Errorf("projectpolicy: orchestrator: %w", err)
	}
	m, ok := members["decision_model_per_class"]
	if !ok || IsNull(m) {
		return nil
	}
	classes, err := objectMemberNames(m)
	if err != nil {
		return fmt.Errorf("projectpolicy: orchestrator.decision_model_per_class: %w", err)
	}
	return checkNoDuplicateNames("orchestrator.decision_model_per_class", classes)
}

// ValidCredentials holds the block's own values to their rules: the value the
// fallback may take and the shapes of the durations and the two controls (D152,
// D153), with the block's path (`at`) named as the document that writes it
// spells it.
//
// It is exported because the block is written in two documents and one of them
// is not this package's: `credentials` is the published node's member, and
// `credential_cascade` is the owner's own local config's key (F23, D2607 —
// `credentials` there is already the list of typed credentials, and the two
// must never be read as one). internal/localcfg calls it at load, so a file the
// owner writes is held to the same rules as the node it is published into, the
// arrangement ValidBinariesAllow has with AR1's carrier. at is a parameter and
// not a constant for that reason: the refusal names the key the operator
// actually wrote.
//
// What is deliberately NOT here is D152's fallback rule, which is a property of
// this block and the budget block *together*: `auto` may only be written where
// the budget enforces a positive per-run ceiling, and only a document holding
// both blocks can answer that (validCredentials below, which the node's decode
// calls). A carrier that holds the cascade alone refuses a fallback it does not
// know and leaves the pair to the node.
func ValidCredentials(c *Credentials, at string) error {
	switch c.Fallback {
	case "", FallbackOAuthOnly, FallbackAuto:
	default:
		return fmt.Errorf("projectpolicy: %s.fallback: %q is not a value this Fugaro knows: write %q (never spend the project's money — wait for the shared token's reset) or %q (fall over to the paid tiers), or remove the key, which means %q (D152)",
			at, c.Fallback, FallbackOAuthOnly, FallbackAuto, FallbackOAuthOnly)
	}
	if _, err := validCredentialsDuration("projectpolicy: "+at+".wait_threshold", c.WaitThreshold); err != nil {
		return err
	}
	if c.Backoff != nil {
		// Both members are held to their spelling and their shape first, so the
		// comparison below reads values this function has already accepted.
		if _, err := validCredentialsDuration("projectpolicy: "+at+".backoff.initial", c.Backoff.Initial); err != nil {
			return err
		}
		if _, err := validCredentialsDuration("projectpolicy: "+at+".backoff.cap", c.Backoff.Cap); err != nil {
			return err
		}
	}
	// A cap below the wait it caps is a wait that never doubles to it, and the
	// pair the rule is about is the *effective* pair: an absent member is its
	// default (D153 — 15m, capped at 5h), which is what the cascade would use.
	// Comparing only what was written left the state the rule exists to refuse
	// reachable by writing one member — {"backoff": {"cap": "1m"}} is a 15m
	// initial with a 1m cap, and {"backoff": {"initial": "10h"}} a 10h initial
	// with a 5h cap — so a document that writes one of the two is held to the
	// other's default. The members are compared through the same accessors a
	// consumer reads, so this refusal and a reader cannot disagree about which
	// pair is meant.
	if initial, cap := c.BackoffInitialDuration(), c.BackoffCapDuration(); cap < initial {
		return fmt.Errorf("projectpolicy: %s.backoff.cap: %s is below %s.backoff.initial (%s): a cap below the first wait is a probe schedule that never doubles, so a credential with no reset time would be retried at the same rate for ever. The two are compared as they would be used, and an absent member is its default (%s and %s), so a document that writes only one of them is held to the other's default: write a cap at or above the initial wait, or remove the member you wrote",
			at, cap, at, initial, DefaultBackoffInitial, DefaultBackoffCap)
	}
	if c.ConcurrencyPerToken != nil && *c.ConcurrencyPerToken < 0 {
		return fmt.Errorf("projectpolicy: %s.concurrency_per_token: %d is not a number of runs: write the number of runs that may hold one shared credential at a time, at least 1, or 0 for no cap at all (D142)",
			at, *c.ConcurrencyPerToken)
	}
	return nil
}

// validCredentials holds the block's values to their rules on the node: the
// block's own rules (ValidCredentials) and D152's fallback rule, which is a
// property of this block and the budget block together.
//
// The fallback rule is the one that matters. `auto` is the cascade's paid
// fallback — tier A, then B, then C where C is on — and D152's ruling is that
// no project reaches it by writing one word: the budget must be enforcing, with
// a per-run ceiling above zero, or the value is refused. Observe mode is not
// enough (the ceiling would be recorded and not enforced), an absent budget
// block is not enough (the run's ceiling is then whatever its job's environment
// carries, which this node cannot see), and enforce with per_run_usd 0 is not
// enough either (a cap of zero is nothing charged against it). The refusal
// names the two things to set, because the operator can set both and a sentence
// that named only `fallback` would send them to the one key that is already
// right.
func validCredentials(c *Credentials, b Budget) error {
	if err := ValidCredentials(c, "credentials"); err != nil {
		return err
	}
	if c.Fallback == FallbackAuto && (b.Mode != policy.ModeEnforce || b.PerRunUSD <= 0) {
		return fmt.Errorf("projectpolicy: credentials.fallback: %q is the cascade's paid fallback, and this policy's budget does not bound it: write budget: {mode: %q, per_run_usd: <a ceiling above zero>} in the project policy (currently mode %q, per_run_usd %v). A run under auto may spend the project's Anthropic key (tier B) and, where tier C is on, a third party's; with the ceiling unset or unenforced that spend is one nobody can see or stop — which is why the value must be written and the ceiling must be there (D152)",
			FallbackAuto, policy.ModeEnforce, b.Mode, b.PerRunUSD)
	}
	return nil
}

// validCredentialsDuration reads one duration member of the block: "" (not
// written) is no value, and anything else must be a duration config.ParseDuration
// reads and a positive one.
//
// The spelling is config.ParseDuration's — the one profiles.<p>.timeout_class is
// read with, day counts and all — so "90m" is a threshold here because it is a
// timeout there, rather than a form this package refused and that one accepted.
// A non-positive duration is refused rather than read as "no wait": a threshold
// of zero fails over on every exhaustion (the tier switch becomes the rule),
// and a backoff of zero is a credential a run retries immediately.
func validCredentialsDuration(at, value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	d, err := config.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a duration, for example \"90s\", \"15m\" or \"5h\"", at, value)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s: %q is not a positive duration", at, value)
	}
	return d, nil
}

// The pause's defaults (R11 of docs/model-credentials-routing, D3184, D3187,
// D3190): a reset nearer than five minutes is waited out inside the job, a pause
// is never shorter than half an hour, and one chain stays paused at most six
// hours in total — which, with the minimum, is at most twelve resumes of one
// chain (O9). They are what an absent member means, so a project that writes
// nothing reads the plan's behaviour rather than a zero: a zero wait_in_job
// suspends a run the moment a source is exhausted, and a zero max_pause is a
// chain that may not pause at all.
const (
	DefaultWaitInJob = 5 * time.Minute
	DefaultMinPause  = 30 * time.Minute
	DefaultMaxPause  = 6 * time.Hour
)

// PauseModeOn and PauseModeOff are the two words `pause.mode` accepts.
// PauseModeOn is the behaviour every release has had — the service decides
// between waiting, pausing and halting — and PauseModeOff turns pausing off, so
// a run whose credential is exhausted beyond the in-job floor halts at once
// with no_credential. Any other value is refused (ValidPause).
const (
	PauseModeOn  = "on"
	PauseModeOff = "off"
)

// PauseStepHalt and PauseStepPause are the two steps `pause.on_exhausted` is
// spelled with in this release (D3853): the steps a run may finish on. A list
// ends in one of them, and the credentials service reads the list in order and
// takes the first step it reaches. A `continue:<token>` step is the sequence
// T6 adds; this release refuses it (ValidPause).
const (
	PauseStepHalt  = "halt"
	PauseStepPause = "pause"
)

// Pause is the project's pause settings block (R11): whether pausing is on at
// all, the in-job floor, the minimum and the maximum. Every member is optional
// and every accessor below answers what an absent one means, so the two
// spellings of "the operator wrote nothing" — an absent block and an empty one —
// are one policy.
//
// The yaml tags spell the block the way the json ones do, for the credentials
// block's reason (D2607, F23): the same block is written in two documents from
// this release on — the node the owner publishes and its own local config, whose
// key is `pause` — and a member named one way in the file and another in the
// node would be two keys a person has to keep in step by hand, with the file's
// own strict decode refusing the node's spelling.
//
// Only the credentials service decides by these values and it decides between
// waiting, pausing and halting (PR3, C3's contract); nothing in a run's own job
// reads them, and a repository cannot state them: D153's ruling is that a
// fugaro.yaml key moves no part of how a project handles an exhausted
// credential, and internal/config refuses one.
type Pause struct {
	// Mode is whether the project pauses at all: absent or PauseModeOn is the
	// behaviour every release has had, and PauseModeOff makes the credentials
	// service halt a run at once with no_credential where it would have paused
	// it, naming the credential's reset — no suspend, no resume, no pause
	// record (the owner's answer of 2026-12-07). The in-job wait is unchanged
	// and still applies when pausing is off. Any other value is refused
	// (ValidPause). A written min_pause or max_pause beside PauseModeOff is
	// accepted and ignored, because a halt reads neither.
	//
	// The yaml tag names no key, so the settings registry's walk of the local
	// config (TestRegistryCoversEveryConfigField) does not carry `pause.mode`:
	// `pause.on_exhausted` is the one setting of this decision (D3853), and the
	// member stays only for the migration that reads an older file's switch. It
	// is not a settings key of its own any more (T7 of
	// docs/credsrv-on-exhausted/). yaml.v3 falls back to the lowercased field
	// name, so the local file's `mode:` still decodes and a node's `"mode"`
	// still carries it for the migration.
	Mode string `json:"mode,omitempty" yaml:",omitempty"`
	// WaitInJob is the in-job floor (D3184): a credential whose reset is nearer
	// than this is waited out inside the run's own job rather than suspending it.
	// Absent is DefaultWaitInJob. A written value at or above min_pause is
	// refused (ValidPause): the boundary between waiting and pausing is one
	// decision, and a wait longer than the shortest pause it stands in front of
	// is a run held in a job where the project has already said it would rather
	// suspend.
	WaitInJob string `json:"wait_in_job,omitempty" yaml:"wait_in_job,omitempty"`
	// MinPause is the shortest a pause may be (D3190 as amended), so the resume
	// time the service computes is never nearer than it, and a chain resumes at
	// most as often as max_pause allows at this length. Absent is
	// DefaultMinPause.
	MinPause string `json:"min_pause,omitempty" yaml:"min_pause,omitempty"`
	// MaxPause is the longest one chain may stay paused in total (D3187, D3190),
	// and the point beyond which a run halts rather than pauses: a reset further
	// away than it, and a pause that would take the chain's total past it, are
	// both the halt the service answers. Absent is DefaultMaxPause.
	MaxPause string `json:"max_pause,omitempty" yaml:"max_pause,omitempty"`
	// OnExhausted is the ordered list of steps the credentials service takes
	// when a credential is exhausted past the in-job floor (D3853): it reads the
	// list in order and takes the first step it reaches. A step is PauseStepHalt
	// (halt the run) or PauseStepPause (suspend it until the credential resets),
	// the list ends in one of them, and a `continue:<token>` step is refused
	// until the release that serves it (T6). Absent or empty is the one-element
	// list [pause] — today's behaviour — which OnExhaustedSteps answers, so a
	// project that writes nothing reads as it always has.
	OnExhausted []string `json:"on_exhausted,omitempty" yaml:"on_exhausted,omitempty"`
}

// pauseMembers is the member names the block is spelled with, read from the
// struct's own json tags (carrierMembers), the arrangement credentialsMembers
// has: a field this type gains is held to its spelling without a second list.
var pauseMembers = carrierMembers(reflect.TypeOf(Pause{}))

// SetsNothing reports whether the block states no member at all, which is what
// makes an absent block and a written empty one one policy (the orchestrator's
// rule): a writer that round trips this policy writes no member for such a
// block.
func (p *Pause) SetsNothing() bool {
	return p == nil || (p.Mode == "" && p.WaitInJob == "" && p.MinPause == "" && p.MaxPause == "" && len(p.OnExhausted) == 0)
}

// PauseOff reports whether the project turns pausing off: a written
// PauseModeOff. An absent member and PauseModeOn are both false — the behaviour
// every release has had — and every reader asks this rather than the member, so
// the two spellings of "on" are one answer (the block's own rule for the
// durations, answered through an accessor).
func (p *Pause) PauseOff() bool {
	return p != nil && p.Mode == PauseModeOff
}

// HaltsOnExhaustion reports whether the block can only halt a run: pausing is
// off, or the list it states carries no pause step — every step it can take is
// PauseStepHalt. Such a block decides no pause length, so min_pause and
// max_pause are not rules it reads (ValidPause, and the block's own doc:
// contract-pause.md's "a halt reads neither").
//
// It is the one question the two spellings share, which is what makes the
// retired switch and the list that replaced it one answer: `mode: off` is the
// halt the service answers, and `on_exhausted: [halt]` is that halt written in
// the member this release reads. Every reader asks this rather than either
// spelling, so a block migrated from the switch is held to exactly the rules
// the block that carried the switch was held to.
func (p *Pause) HaltsOnExhaustion() bool {
	if p == nil {
		return false
	}
	if p.Mode == PauseModeOff {
		return true
	}
	if len(p.OnExhausted) == 0 {
		return false
	}
	for _, step := range p.OnExhausted {
		if step != PauseStepHalt {
			return false
		}
	}
	return true
}

// WaitInJobDuration is the in-job floor in force: the written duration, or
// DefaultWaitInJob. The reader is the credentials block's (credentialsDuration),
// so an absent member and a value the node could not have carried are the same
// answer.
func (p *Pause) WaitInJobDuration() time.Duration {
	if p == nil {
		return DefaultWaitInJob
	}
	return credentialsDuration(p.WaitInJob, DefaultWaitInJob)
}

// MinPauseDuration is the shortest pause in force: the written duration, or
// DefaultMinPause.
func (p *Pause) MinPauseDuration() time.Duration {
	if p == nil {
		return DefaultMinPause
	}
	return credentialsDuration(p.MinPause, DefaultMinPause)
}

// MaxPauseDuration is the longest a chain may stay paused in force: the written
// duration, or DefaultMaxPause.
func (p *Pause) MaxPauseDuration() time.Duration {
	if p == nil {
		return DefaultMaxPause
	}
	return credentialsDuration(p.MaxPause, DefaultMaxPause)
}

// OnExhaustedSteps is the ordered list of steps the credentials service takes
// when a credential is exhausted past the in-job floor (D3853): the written
// list, or the one-element [pause] an absent or empty member means. It is what
// a reader asks rather than the member, so the two spellings of "the operator
// wrote nothing" — an absent member and an empty one — are one answer, exactly
// as the duration accessors answer for their own members. The slice is the
// caller's: a caller cannot mutate the policy's own list through it.
func (p *Pause) OnExhaustedSteps() []string {
	if p == nil || len(p.OnExhausted) == 0 {
		return []string{PauseStepPause}
	}
	return slices.Clone(p.OnExhausted)
}

// validOnExhausted holds `pause.on_exhausted` to its two rules (D3853): the
// list ends in a step a run may finish on — halt or pause — and every step is
// one this release serves. The terminal rule is checked first, so a list whose
// only step is a `continue:<token>` is refused as one that ends in neither of
// the two (the step T6 makes a served, non-terminal one), and the membership
// rule then names a step out of place earlier in the list. An empty list is
// unset — OnExhaustedSteps answers [pause] for it — and is not judged.
func validOnExhausted(steps []string, at string) error {
	if len(steps) == 0 {
		return nil
	}
	if last := steps[len(steps)-1]; last != PauseStepHalt && last != PauseStepPause {
		return fmt.Errorf("projectpolicy: %s.on_exhausted: the list ends in %q; it must end in %q or %q",
			at, last, PauseStepHalt, PauseStepPause)
	}
	for i, step := range steps {
		switch step {
		case PauseStepHalt, PauseStepPause:
		default:
			return fmt.Errorf("projectpolicy: %s.on_exhausted[%d]: %q is not a step this release serves; write %q or %q",
				at, i, step, PauseStepHalt, PauseStepPause)
		}
	}
	return nil
}

// ValidPause holds the block's own values to their rules: `mode` is one of its
// two words, each duration member is a positive duration, and the three
// durations are in order — the in-job floor under the minimum pause under the
// maximum (R11, D3184, D3190). at is the key the document that writes the block
// spells it, the credentials block's parameter and for its reason: the block is
// written in two documents, the node's `pause` and the local config's, and the
// refusal names the key the operator wrote.
//
// A block that can only halt changes which of those rules apply. `mode: off` is
// a halt and so is an `on_exhausted` list whose every step is halt, and neither
// is a pause, so min_pause and max_pause decide nothing and are accepted beside
// them whatever they say, and the order the three are held in is not read: a
// written pair is ignored (the block's doc, HaltsOnExhaustion). The in-job floor
// still applies — a reset nearer than it is waited out inside the job either way
// — so its own value is still a positive duration, as min_pause's and
// max_pause's are, because a member this document carries is a value the
// operator typed and a typo is worth refusing wherever it lands.
//
// The three are compared as they would be USED — through the accessors, an
// absent member being its default — and not as they were written, exactly as the
// backoff pair is (D153): a document that writes one member is held to the
// other's default, so {"max_pause": "4m"} is a five-minute in-job floor and a
// half-hour minimum under a four-minute maximum, which is refused here rather
// than by the service that would have to choose between two of its own rules.
//
// A member equal to the one above it is accepted: min_pause == max_pause is a
// chain allowed one pause at exactly the minimum, and wait_in_job == min_pause
// is a wait that is also the shortest pause — neither is a contradiction, and
// refusing them would refuse a project that has stated its boundary once.
//
// on_exhausted is judged on its own rule and before the pausing-off branch
// (validOnExhausted): it is the list the service walks, and its rule — the list
// ends in halt or pause and every step is served — does not depend on `mode`,
// so a written list is held to it whichever way the switch is set.
func ValidPause(p *Pause, at string) error {
	if p == nil {
		return nil
	}
	switch p.Mode {
	case "", PauseModeOn, PauseModeOff:
	default:
		return fmt.Errorf("projectpolicy: %s.mode: %q is not one of %q or %q", at, p.Mode, PauseModeOn, PauseModeOff)
	}
	if err := validOnExhausted(p.OnExhausted, at); err != nil {
		return err
	}
	if _, err := validCredentialsDuration("projectpolicy: "+at+".wait_in_job", p.WaitInJob); err != nil {
		return err
	}
	if _, err := validCredentialsDuration("projectpolicy: "+at+".min_pause", p.MinPause); err != nil {
		return err
	}
	if _, err := validCredentialsDuration("projectpolicy: "+at+".max_pause", p.MaxPause); err != nil {
		return err
	}
	if p.HaltsOnExhaustion() {
		// The block can only halt — pausing is off, or every step of its list is
		// halt — so min_pause and max_pause decide nothing and the order they
		// and the in-job floor are held in is not a rule a halt reads: a written
		// pair is accepted and ignored (the block's doc). The in-job floor still
		// applies, so its own shape was checked above.
		return nil
	}
	min, max := p.MinPauseDuration(), p.MaxPauseDuration()
	if min > max {
		return fmt.Errorf("projectpolicy: %s.max_pause (%s) is below %s.min_pause (%s); an absent member is its default",
			at, max, at, min)
	}
	if wait := p.WaitInJobDuration(); wait > min {
		return fmt.Errorf("projectpolicy: %s.wait_in_job (%s) is above %s.min_pause (%s); an absent member is its default",
			at, wait, at, min)
	}
	return nil
}

// MaxPolicyBytes bounds the policy node Decode accepts. The node is policy
// text — rules, patterns, prices and names — read by every run, not a data
// store, so an oversized node is refused rather than decoded (fail closed: the
// runner must not read a node it cannot trust itself to have read whole).
const MaxPolicyBytes = 64 << 10

// Decode reads the shared node. It returns (p, found, err):
//
//   - found=false, err=nil: the node is absent or empty, which is today's
//     behaviour (the runner keeps the policy from the job env);
//   - p != nil, err=nil: a policy this code understands;
//   - found=true, err!=nil: the node exists and cannot be used, which the
//     runner must treat as a halt, never as an empty ceiling (§5(3)).
//
// Unknown JSON keys are ignored; version is not (see VersionError), and the
// budget block is strict (see the package comment).
//
// The routing table and the pause block are read the way an unknown key is:
// what this release does not model inside either is left alone rather than
// refused, and a table the checks would refuse is read. Their contents are what
// a later release grows — a source, a pool or an entry gains a member, a
// credential kind is added, a pause setting is added — and a run in flight
// meets a node a later release published before its own `fugaro update` can
// move it: a reader that refused it would halt every job image on the project
// over a member that reader was never told about (contract-table.md, F49).
// DecodeStrict is the other half of the pair, and it is the half the writer
// reads.
func Decode(raw []byte) (*Policy, bool, error) {
	return decodeWithKeys(raw, knownTopLevelKeys)
}

// DecodeStrict is the node as a WRITER must read it: the bytes a command is
// about to land are refused unless this release understands every member of
// them, and a routing table routing.Problems refuses is refused here rather
// than by the run that cannot start (checkPolicyBytes, the publisher's own
// gate).
//
// The two answers differ in four places: `model_routing` and `pause`, whose
// members are read strictly, with a routing table held to RT3's checks; the
// profile subset rule, which the writer still applies and the reader has dropped
// (validProfileAccounts, D3805); and an account's empty list, which the reader
// takes (D3807) and the writer still refuses (validAccounts) — both kept on the
// write path one more release so that a node the writer would refuse to land is
// never one the release behind must read. Everything else is Decode, and the
// rule the pair states is the one every wire this tree writes is held to — a
// reader tolerates what it does not know, a writer lands only what it does.
func DecodeStrict(raw []byte) (*Policy, bool, error) {
	return decodePolicy(raw, knownTopLevelKeys, true)
}

// decodeWithKeys is Decode under a named key set: the top-level keys the reader
// being modelled knows. It is a parameter rather than the constant so that a
// test can decode one node twice — once under this binary's keys and once under
// the set a reader that predates a key carried — because no fixture can reach
// the older reader's answer any other way: knownTopLevelKeys holds every key
// this release writes, so a key spelled here is never one this reader does not
// know.
func decodeWithKeys(raw []byte, keys map[string]bool) (*Policy, bool, error) {
	return decodePolicy(raw, keys, false)
}

// decodePolicy is the read both of the above are: keys is the top-level key set
// the reader being modelled knows, and strict is whether it is the writer
// reading — the answer differs in `model_routing` and `pause`, whose members
// only a writer refuses when this release does not model them, and a routing
// table only a writer is held to RT3's checks about, and in the profile subset
// rule (validProfileAccounts) and an account's empty list (validAccounts), both
// kept on the write path one more release (D3805, D3807).
func decodePolicy(raw []byte, keys map[string]bool, strict bool) (*Policy, bool, error) {
	if IsNull(raw) {
		return nil, false, nil
	}
	if len(raw) > MaxPolicyBytes {
		return nil, true, fmt.Errorf("projectpolicy: the policy node is %d bytes; at most %d are allowed", len(raw), MaxPolicyBytes)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the policy node is not a JSON object: %w", err)
	}
	// The names the document writes, duplicates included, before the map above
	// has folded them away: a key written twice is read as the last of the two
	// and this package looks every top-level key up by its exact spelling, so
	// {"version":1,"budget":{...},"budget":null} is a node that carries no
	// budget at all — the run would keep the ceiling its job environment was
	// deployed with while the operator's node appears to set one.
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the policy node is not a JSON object: %w", err)
	}
	if err := checkTopLevelNames(names); err != nil {
		return nil, true, err
	}

	var p Policy
	for k := range doc {
		if !keys[k] {
			p.UnknownKeys = append(p.UnknownKeys, k)
		}
	}
	sort.Strings(p.UnknownKeys)

	vraw, ok := doc["version"]
	if !ok {
		return nil, true, errors.New("projectpolicy: the policy has no version")
	}
	if err := json.Unmarshal(vraw, &p.Version); err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the policy version is not an integer: %w", err)
	}
	// A node this reader is a shape-free step behind is read rather than
	// refused (ReadsVersion): its members are this version's members, and the
	// refusal would be a window an update's own stages open — this release's
	// readers are at work while the node one step behind is still the published
	// one, and the release behind's credentials service is on the project until
	// the update replaces it (migrate.go's ReadsVersion has the whole
	// argument). Any other version is the skew it always was.
	if p.Version != Version && !ReadsVersion(p.Version) {
		return nil, true, &VersionError{Found: p.Version, Understood: Version}
	}

	if braw, ok := doc["base_branch"]; ok && !IsNull(braw) {
		if err := json.Unmarshal(braw, &p.BaseBranch); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: base_branch: %w", err)
		}
		// The same rule fugaro.yaml's git.base_branch and the installation
		// config's own base_branch are held to (config.ValidBranchName): the
		// value reaches git, Docker build arguments, Cloud Build and a run's
		// ref, and the node is a hand-writable object.
		if !config.ValidBranchName(p.BaseBranch) {
			return nil, true, fmt.Errorf("projectpolicy: base_branch %q is not a plain git branch name (the project's default base branch)", p.BaseBranch)
		}
	}

	if braw, ok := doc["budget"]; ok && !IsNull(braw) {
		dec := json.NewDecoder(bytes.NewReader(braw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p.Budget); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: budget: %w", err)
		}
		if err := validBudget(braw, p.Budget); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: budget: %w", err)
		}
	}

	// The credentials block is judged against the budget block decoded just
	// above, and after it: D152's rule for `fallback: auto` is a property of
	// the two together (the spend must be bounded), so reading them the other
	// way round would decide it against a budget this reader has not seen —
	// a policy whose auto was accepted because the block was still zero.
	if craw, ok := doc["credentials"]; ok && !IsNull(craw) {
		if err := checkCredentialsMembers(craw); err != nil {
			return nil, true, err
		}
		dec := json.NewDecoder(bytes.NewReader(craw))
		dec.DisallowUnknownFields()
		var c Credentials
		if err := dec.Decode(&c); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: credentials: %w", err)
		}
		if err := validCredentials(&c, p.Budget); err != nil {
			return nil, true, err
		}
		p.Credentials = &c
	}

	// The pause settings are read beside the credentials block they act on and
	// are judged on their own (R11): no member of the block is read against
	// another block, so the members are held to their shapes and their order
	// here (ValidPause) and to nothing else. A block that sets no member is no
	// block, the orchestrator's rule: the two spellings of "this project states
	// no pause" are one answer and a writer that round trips this policy writes
	// no member for it.
	if zraw, ok := doc["pause"]; ok && !IsNull(zraw) {
		names, err := objectMemberNames(zraw)
		if err != nil {
			return nil, true, fmt.Errorf("projectpolicy: pause: %w", err)
		}
		if err := checkMemberNames("pause", names, pauseMembers); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: %w", err)
		}
		dec := json.NewDecoder(bytes.NewReader(zraw))
		// A reader skips a member of this block it does not know and the writer
		// refuses one, the routing table's own pair (DecodeStrict): the node is
		// written by the CLI and read by the credentials service, a separately
		// deployed binary, so a member a later release adds here must not halt
		// every run of a project whose service predates it — the ground rule
		// "Independent components ignore what they do not know". A member this
		// release does know with a bad value is still refused (ValidPause).
		if strict {
			dec.DisallowUnknownFields()
		}
		var z Pause
		if err := dec.Decode(&z); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: pause: %w", err)
		}
		if err := ValidPause(&z, "pause"); err != nil {
			return nil, true, err
		}
		if !z.SetsNothing() {
			p.Pause = &z
		}
	}

	// The orchestrator block is judged on its own (D1239): no member of it is
	// read against another block, and the two documents that carry the same
	// block — this node and the local config — are held to the same rules by
	// policy.ValidOrchestrator.
	if oraw, ok := doc["orchestrator"]; ok && !IsNull(oraw) {
		if err := checkOrchestratorMembers(oraw); err != nil {
			return nil, true, err
		}
		dec := json.NewDecoder(bytes.NewReader(oraw))
		dec.DisallowUnknownFields()
		var o policy.Orchestrator
		if err := dec.Decode(&o); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: orchestrator: %w", err)
		}
		if err := policy.ValidOrchestrator(&o); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: %w", err)
		}
		// A block that sets nothing is no block (SetsNothing): nil is what the
		// decoder answers for an absent member, so the two spellings of "this
		// project sets no guardrail" are one answer and a writer that round
		// trips this policy writes no member for it.
		if !o.SetsNothing() {
			p.Orchestrator = &o
		}
	}

	if araw, ok := doc["allow_repos"]; ok && !IsNull(araw) {
		if err := json.Unmarshal(araw, &p.AllowRepos); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: allow_repos: %w", err)
		}
		for i, pattern := range p.AllowRepos {
			if err := ValidPattern(pattern); err != nil {
				return nil, true, fmt.Errorf("projectpolicy: allow_repos[%d]: %w", i, err)
			}
		}
	}

	if rraw, ok := doc["model_prices"]; ok && !IsNull(rraw) {
		// Prices' own UnmarshalJSON does the strict part: each entry is
		// decoded with DisallowUnknownFields, and each member name is
		// unescaped back into the model ID the block is keyed by.
		if err := json.Unmarshal(rraw, &p.Prices); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: model_prices: %w", err)
		}
		for _, id := range sortedKeys(p.Prices) {
			price := p.Prices[id]
			if price.InputPerM == nil || price.OutputPerM == nil {
				return nil, true, fmt.Errorf("projectpolicy: model_prices: %q: input_per_m and output_per_m are required", id)
			}
			if t := price.LongContext; t != nil && (t.InputPerM == nil || t.OutputPerM == nil) {
				return nil, true, fmt.Errorf("projectpolicy: model_prices: %q: long_context needs input_per_m and output_per_m", id)
			}
		}
		// The catalogue's own parser is the authority on this document's
		// spelling, its required fields and its ranges: the strict decode
		// above and this call must agree. It reads the block in the
		// catalogue's own spelling, which is the decoded map's — never the
		// node's escaped member names, which are not model IDs.
		catalog, err := p.Prices.CatalogJSON()
		if err != nil {
			return nil, true, fmt.Errorf("projectpolicy: model_prices: %w", err)
		}
		if _, err := pricing.ParseOverrides(string(catalog)); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: model_prices: %w", err)
		}
	}

	if praw, ok := doc["providers"]; ok && !IsNull(praw) {
		ps, err := decodeProviders(praw)
		if err != nil {
			return nil, true, fmt.Errorf("projectpolicy: providers: %w", err)
		}
		p.Providers = ps
		if err := validProviders(praw, p.Providers); err != nil {
			return nil, true, err
		}
	}
	// The accounts block is judged *before* the profiles block, and the
	// profiles block against it: the subset rule is a property of the two
	// together, and the profiles are the side that may not widen what an
	// account covers. Decoding them in the other order would let a profile
	// name an account whose entry has not been read yet.
	if craw, ok := doc["accounts"]; ok && !IsNull(craw) {
		// decodeAccountBlock's errors name their place themselves
		// ("projectpolicy: accounts.<name>..."), so they are returned as they are.
		as, err := decodeAccountBlock(craw)
		if err != nil {
			return nil, true, err
		}
		p.Accounts = as
		if err := validAccounts(p.Accounts, strict, p.Version); err != nil {
			return nil, true, err
		}
	}
	// The account-choice members are read here, beside the accounts block they
	// name entries of, and they are held to the shape rules only: the node
	// carries no auth, so which stage may take an account is the run's own rule
	// (the retired stage-account mix rule) and fires where the run is resolved.
	if draw, ok := doc["default_claude_account"]; ok && !IsNull(draw) {
		if err := json.Unmarshal(draw, &p.DefaultClaudeAccount); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: default_claude_account: %w", err)
		}
		if msg := config.ValidClaudeAccountRef(p.DefaultClaudeAccount); msg != "" {
			return nil, true, fmt.Errorf("projectpolicy: default_claude_account: %s", msg)
		}
		// The values ValidClaudeAccountRef admits and this member cannot take,
		// the account axis's two non-account ones: the project's own Anthropic
		// API key and the project's provider key name no account a run's stages
		// can choose, so a node that would default a run to one is refused
		// rather than published.
		if config.AxisNonAccountValue(p.DefaultClaudeAccount) {
			return nil, true, fmt.Errorf("projectpolicy: default_claude_account: %s", config.NonAccountChoiceMessage(p.DefaultClaudeAccount))
		}
	}
	if sraw, ok := doc["claude_account_stages"]; ok && !IsNull(sraw) {
		// The member names are stage names, so the duplicate check is
		// checkNoDuplicateNames' rather than checkMemberNames': a stage name is
		// not one of a closed list of member names this reader looks up, it is
		// the key of a map it decodes into.
		names, err := objectMemberNames(sraw)
		if err != nil {
			return nil, true, fmt.Errorf("projectpolicy: claude_account_stages: %w", err)
		}
		if err := checkNoDuplicateNames("claude_account_stages", names); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: %w", err)
		}
		if err := json.Unmarshal(sraw, &p.ClaudeAccountStages); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: claude_account_stages: %w", err)
		}
		for _, stage := range sortedStringKeys(p.ClaudeAccountStages) {
			// A written empty entry names nothing, the way an absent member
			// does: it is dropped rather than refused, and a member left with no
			// entry at all is normalized to nil, so a project that names no
			// stage account carries no member.
			if p.ClaudeAccountStages[stage] == "" {
				delete(p.ClaudeAccountStages, stage)
				continue
			}
			if ps := config.CheckStageSegment(stage, "claude_account_stages"); len(ps) > 0 {
				return nil, true, fmt.Errorf("projectpolicy: %s: %s", ps[0].Path, ps[0].Message)
			}
			if msg := config.ValidClaudeAccountRef(p.ClaudeAccountStages[stage]); msg != "" {
				return nil, true, fmt.Errorf("projectpolicy: claude_account_stages.%s: %s", stage, msg)
			}
			// The same values as the default member above, refused for the same
			// reason: a stage cannot be given an account no job mounts.
			if config.AxisNonAccountValue(p.ClaudeAccountStages[stage]) {
				return nil, true, fmt.Errorf("projectpolicy: claude_account_stages.%s: %s", stage, config.NonAccountChoiceMessage(p.ClaudeAccountStages[stage]))
			}
		}
		if len(p.ClaudeAccountStages) == 0 {
			p.ClaudeAccountStages = nil
		}
	}
	// The crafts' credentials and pools, and the crafts that choose among
	// them (docs/model-crafts/spec.md §1–3). The three are read together, in
	// this order, because the pools are judged against the credentials block
	// they name members of; the crafts last, so a node that carries a craft
	// whose access names nothing this project defines is read in full rather
	// than against a block this reader has not seen.
	//
	// They travel here for the account-choice members' reason (F12, D1628): a
	// key that names a credential is a way around that credential's own
	// allow_data_to, so the shared config a launcher can write never carries
	// one, and this node — written only by the owner, read by a runner that
	// fails closed — is where the project's answer lives.
	//
	// The member names are craft_credentials and craft_pools, not credentials
	// and pools: `credentials` is already the budget cascade block on this
	// node, a different thing entirely, and a JSON member that meant two
	// things would be read as the wrong one with no error at all.
	if craw, ok := doc["craft_credentials"]; ok && !IsNull(craw) {
		dec := json.NewDecoder(bytes.NewReader(craw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p.CraftCredentials); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: craft_credentials: %w", err)
		}
		for _, prob := range config.ValidateCredentials(p.CraftCredentials) {
			return nil, true, fmt.Errorf("projectpolicy: %s: %s", prob.Path, prob.Message)
		}
	}
	if praw, ok := doc["craft_pools"]; ok && !IsNull(praw) {
		dec := json.NewDecoder(bytes.NewReader(praw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p.CraftPools); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: craft_pools: %w", err)
		}
		// The PUBLISHED node is where a pool must name its owner
		// (ValidatePublishedPools, D1936): an installation's own config keeps
		// loading without one, so a pool written before owners existed still
		// starts a run on the release that bumped the version, and the
		// migration's legacy-open marker is what such a pool carries here
		// (D1942).
		for _, prob := range config.ValidatePublishedPools(p.CraftPools, p.CraftCredentials) {
			return nil, true, fmt.Errorf("projectpolicy: %s: %s", prob.Path, prob.Message)
		}
	}
	if fraw, ok := doc["crafts"]; ok && !IsNull(fraw) {
		dec := json.NewDecoder(bytes.NewReader(fraw))
		dec.DisallowUnknownFields()
		var cs config.Crafts
		if err := dec.Decode(&cs); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: crafts: %w", err)
		}
		for _, prob := range config.ValidateCrafts(cs) {
			return nil, true, fmt.Errorf("projectpolicy: %s: %s", prob.Path, prob.Message)
		}
		// A block that sets no craft is no block, exactly as an empty
		// orchestrator is none: nil is what the decoder answers for an absent
		// member, so the two spellings of "this project sets no craft" are one
		// answer and a writer that round trips this policy writes no member.
		if cs != (config.Crafts{}) {
			p.Crafts = &cs
		}
	}
	// The subscription switch is read last of the model-crafts members because
	// it is a statement *about* the pools above rather than a definition among
	// them: it is the one member of the group with no name to judge and nothing
	// to judge it against, so a node that carries it and no pool is read in
	// full and a run that finds no pool never asks it anything. A written false
	// is the owner's own "no" and is kept — that is what the pointer is for —
	// while an absent member (and a written null, which is the same absence)
	// leaves the switch unset, which a run reads as off.
	if sraw, ok := doc["subscription_spread"]; ok && !IsNull(sraw) {
		var on bool
		if err := json.Unmarshal(sraw, &on); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: subscription_spread: %w", err)
		}
		p.SubscriptionSpread = &on
	}
	// The escalation ladder's two model grades (E2, D2039) are read after the
	// credentials and the pools for the crafts' reason: a grade names a
	// credential or pool, and a node that carries one is read in full rather
	// than against a block this reader has not seen.
	if graw, ok := doc["model_grades"]; ok && !IsNull(graw) {
		grades, err := decodeModelGrades(graw)
		if err != nil {
			return nil, true, err
		}
		p.ModelGrades = grades
	}
	// The project's engines (docs/engines/spec.md, D4120): the catalog and the
	// project's own pick of one — a default, the per-repository entries and the
	// area rules the resolver reads in file order (D4124). They are read after
	// the credentials and the crafts for the grades' reason rather than because
	// an engine names a credential: it names models only, and which credential
	// serves one is the routing table's business (D4131), so a node that
	// carries an engine is read in full here.
	//
	// The member names are read the two ways the routing table's are (Decode
	// and DecodeStrict document the pair): a WRITER refuses a member this
	// release does not model, and every other reader tolerates one, because a
	// run in flight meets a node a later release published before its own
	// `fugaro update` can move it and must not halt on a member it was never
	// told about. A block that names no engine is no block, the crafts' rule:
	// the two spellings of "this project names no engine" are one answer, so a
	// publisher that reads one back writes no member and a node that names none
	// stays byte for byte what it was.
	if eraw, ok := doc["engines"]; ok && !IsNull(eraw) {
		dec := json.NewDecoder(bytes.NewReader(eraw))
		if strict {
			dec.DisallowUnknownFields()
		}
		var cat config.Engines
		if err := dec.Decode(&cat); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: engines: %w", err)
		}
		if len(cat) > 0 {
			p.Engines = cat
		}
	}
	if eraw, ok := doc["engine"]; ok && !IsNull(eraw) {
		dec := json.NewDecoder(bytes.NewReader(eraw))
		if strict {
			dec.DisallowUnknownFields()
		}
		var e config.LayerEngine
		if err := dec.Decode(&e); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: engine: %w", err)
		}
		if e.Default != "" || len(e.Repos) > 0 || len(e.Areas) > 0 {
			p.Engine = &e
		}
	}
	// The routing table is read last, after every block the writer's own checks
	// judge it against — the credentials and the pools a chain's source names,
	// the providers it resolves through, the budget a paid source after a pool
	// is held to, and the crafts and grades whose models it must answer — so
	// that the strict read below has the blocks in hand (routing.Problems, RT3).
	// A block that sets neither an entry nor a pool is no block, the crafts'
	// rule: two spellings of "this project routes nothing" are one answer and a
	// writer that round trips this policy writes no member.
	//
	// The read is strict for the writer and tolerant for everyone else, which is
	// the pair Decode and DecodeStrict document: a member a later release adds
	// inside the key is a member a run in flight must not halt on, and a table
	// the checks refuse is one only the writer's gate may land.
	if mraw, ok := doc["model_routing"]; ok && !IsNull(mraw) {
		dec := json.NewDecoder(bytes.NewReader(mraw))
		if strict {
			dec.DisallowUnknownFields()
		}
		var mr ModelRouting
		if err := dec.Decode(&mr); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: model_routing: %w", err)
		}
		if len(mr.Entries) > 0 || len(mr.Pools) > 0 {
			p.ModelRouting = &mr
		}
		if strict && p.ModelRouting != nil {
			// The pools the table names are published pools, so they are held to
			// the rules a published pool is held to (config.ValidatePublishedPools):
			// craft_pools carries the same set beside this key, and the members
			// that are only here — a pool's rule, its principal and its threshold
			// — are the ones no earlier release could have refused.
			for _, prob := range config.ValidatePublishedPools(mr.Pools, p.CraftCredentials) {
				return nil, true, fmt.Errorf("projectpolicy: model_routing.%s: %s", prob.Path, prob.Message)
			}
			if problems, _ := p.ModelRoutingProblems(); len(problems) > 0 {
				return nil, true, fmt.Errorf("projectpolicy: %s: %s", problems[0].Path, problems[0].Message)
			}
		}
	}
	// The Bitbucket block is judged *before* the profiles block, and the
	// profiles against it: a profile that mounts the token admits a subset of
	// this block's repositories, which is a property of the two together, and
	// the profiles are the side that may not widen it. Reading them the other
	// way round would hold a profile's list to a block this reader has not
	// seen.
	if braw, ok := doc["bitbucket_token"]; ok && !IsNull(braw) {
		bt, err := decodeBitbucketTokenBlock(braw)
		if err != nil {
			return nil, true, err
		}
		if err := validBitbucketTokenBlock(bt); err != nil {
			return nil, true, err
		}
		p.BitbucketToken = bt
	}
	// The typed tokens' own key, beside the block and never inside it (R5):
	// it is read whether or not the block is written, because the two are
	// different tokens — the block is the legacy untyped one and this key is
	// every typed one — and a project that holds only one of them reads
	// exactly what it holds. It is decoded before the profiles for the block's
	// reason: a node that carries it is read whole rather than against a part
	// of itself, and nothing here is judged against the profiles (the typed
	// records add no admission of their own; coverage never replaces
	// allow_data_to, D2354).
	if traw, ok := doc[BitbucketTokensKey]; ok && !IsNull(traw) {
		tokens, err := decodeBitbucketTokens(traw)
		if err != nil {
			return nil, true, err
		}
		p.BitbucketTokens = tokens
	}
	if fraw, ok := doc["profiles"]; ok && !IsNull(fraw) {
		// decodeProfileBlock's errors name their place themselves
		// ("projectpolicy: profiles.<name>..."), so they are returned as they are.
		ps, err := decodeProfileBlock(fraw)
		if err != nil {
			return nil, true, err
		}
		p.Profiles = ps
		if err := validProfiles(p.Profiles, p.Accounts, strict); err != nil {
			return nil, true, err
		}
	}
	// The profile-side half of the Bitbucket rule, after both blocks have been
	// decoded and judged: a profile mounting the token admits only what the
	// block admits. A profile with no block at all is refused here rather than
	// read as covered by the project's allow_repos — the token's reach is the
	// block's, and the project's enrollment is not a list that token is
	// bounded by.
	if err := validBitbucketProfileRepos(p.Profiles, p.BitbucketToken); err != nil {
		return nil, true, err
	}
	if rraw, ok := doc["bitbucket_api_roots"]; ok && !IsNull(rraw) {
		if err := json.Unmarshal(rraw, &p.BitbucketAPIRoots); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: bitbucket_api_roots: %w", err)
		}
		if err := ValidBitbucketAPIRoots(p.BitbucketAPIRoots); err != nil {
			return nil, true, err
		}
	}
	if fraw, ok := doc["review_floor"]; ok && !IsNull(fraw) {
		floor, err := decodeReviewFloor(fraw)
		if err != nil {
			return nil, true, err
		}
		p.ReviewFloor = floor
	}
	// The owner's follow-up trust is read on its own, and its trusted list is
	// held to config.ValidateFollowupIDs — the same rule the local config's
	// loader applies — so an entry the file accepted and the node refused, or
	// the reverse, cannot make a trust depend on which door it came through.
	// The block is decoded without DisallowUnknownFields, like the switches
	// beside it: a member a newer Fugaro adds inside it must not refuse the
	// whole node (an older runner then trusts fewer people, never more).
	if fraw, ok := doc["followup"]; ok && !IsNull(fraw) {
		var f config.Followup
		if err := json.Unmarshal(fraw, &f); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: followup: %w", err)
		}
		if ps := config.ValidateFollowupIDs("followup.trusted", f.Trusted); len(ps) > 0 {
			msgs := make([]string, len(ps))
			for i, problem := range ps {
				msgs[i] = problem.String()
			}
			return nil, true, fmt.Errorf("projectpolicy: %s", strings.Join(msgs, "; "))
		}
		p.Followup = &f
	}
	if traw, ok := doc["triage"]; ok && !IsNull(traw) {
		if err := json.Unmarshal(traw, &p.Triage); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: triage: %w", err)
		}
	}
	// The owner's review-against-task switch is read the same way and for the
	// same reason: a bool or nothing at all, because the value decides whether
	// every review stage of the repository's runs is shown the task.
	if araw, ok := doc["review_against_task"]; ok && !IsNull(araw) {
		if err := json.Unmarshal(araw, &p.ReviewAgainstTask); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: review_against_task: %w", err)
		}
	}
	// The member's switch for the personal half of a workspace's credentials is
	// read the same way and for the same reason: a bool or nothing at all,
	// because the value decides whether the workspace's service serves a person
	// their own token — a `"true"` the reader dropped would be a member
	// publishing a switch the enforcer reads as off, with nobody told.
	if wraw, ok := doc["personal_workspace_tokens"]; ok && !IsNull(wraw) {
		if err := json.Unmarshal(wraw, &p.PersonalWorkspaceTokens); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: personal_workspace_tokens: %w", err)
		}
	}
	// The daemon's switch and the project's issue adapter are read on their own:
	// no member of either is judged against another block, and both are held to
	// their own rules — a bool that is a bool (encoding/json refuses every other
	// JSON kind for a *bool) and a block that decodes strictly (decodeIssueSync).
	if eraw, ok := doc["orchestrator_enabled"]; ok && !IsNull(eraw) {
		if err := json.Unmarshal(eraw, &p.OrchestratorEnabled); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: orchestrator_enabled: %w", err)
		}
	}
	if iraw, ok := doc["issue_sync"]; ok && !IsNull(iraw) {
		block, err := decodeIssueSync(iraw)
		if err != nil {
			return nil, true, err
		}
		p.IssueSync = block
	}
	// The mobile block is read on its own: no member of it is judged against
	// another block, and it is held to its own rules (decodeMobile). A written
	// null is the absent key, which is the one state that reads as mobile
	// disabled — the block's presence is the surface's switch (mobile.go).
	if mraw, ok := doc["mobile"]; ok && !IsNull(mraw) {
		block, err := decodeMobile(mraw)
		if err != nil {
			return nil, true, err
		}
		p.Mobile = block
	}
	// The app's crash-report switch is read on its own, the daemon's switch's
	// shape: one bool beside the mobile block and not a member of it, so that a
	// reader of the release behind lists it in UnknownKeys and keeps reading the
	// whole policy (F46). A written null is the absent key, which reads off
	// (MobileCrashReportsOn).
	if craw, ok := doc["mobile_crash_reports"]; ok && !IsNull(craw) {
		if err := json.Unmarshal(craw, &p.MobileCrashReports); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: mobile_crash_reports: %w", err)
		}
	}
	// The phone's automatic compaction threshold, read on its own for the same
	// reason: one whole percent beside the block, so that a reader of the
	// release behind lists it in UnknownKeys and keeps reading the whole policy
	// (F46). A written null is the absent key, which is no automatic compaction
	// (MobileCompactionThresholdPercent).
	if traw, ok := doc["mobile_compaction_threshold"]; ok && !IsNull(traw) {
		if err := json.Unmarshal(traw, &p.MobileCompactionThreshold); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: mobile_compaction_threshold: %w", err)
		}
		if err := validMobileCompactionThreshold(*p.MobileCompactionThreshold); err != nil {
			return nil, true, err
		}
	}
	if vraw, ok := doc["verifier_accounts"]; ok && !IsNull(vraw) {
		if err := json.Unmarshal(vraw, &p.VerifierAccounts); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: verifier_accounts: %w", err)
		}
		if err := ValidVerifierAccounts(p.VerifierAccounts); err != nil {
			return nil, true, err
		}
	}
	if iraw, ok := doc["image_catalog"]; ok && !IsNull(iraw) {
		catalog, err := decodeImageCatalog(iraw)
		if err != nil {
			return nil, true, err
		}
		p.ImageCatalog = catalog
	}
	if rraw, ok := doc["repo_images"]; ok && !IsNull(rraw) {
		// The block's own rules — the escaped keys, no repository twice — are
		// RepoImages' decode, which this call is, and the keys and values are
		// held to ValidRepoImages. A provider this release does not serve is
		// deliberately not refused here (R10): a later release's provider must
		// not brick an older reader of the node.
		if err := json.Unmarshal(rraw, &p.RepoImages); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: repo_images: %w", err)
		}
		if err := ValidRepoImages(p.RepoImages); err != nil {
			return nil, true, err
		}
		if len(p.RepoImages) == 0 {
			p.RepoImages = nil
		}
	}
	if wraw, ok := doc["workflow_images"]; ok && !IsNull(wraw) {
		// The block's own rules — the escaped keys, no workflow twice — are
		// WorkflowImages' decode, which this call is, and the keys and values
		// are held to ValidWorkflowImages.
		if err := json.Unmarshal(wraw, &p.WorkflowImages); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: workflow_images: %w", err)
		}
		if err := ValidWorkflowImages(p.WorkflowImages); err != nil {
			return nil, true, err
		}
		if len(p.WorkflowImages) == 0 {
			p.WorkflowImages = nil
		}
	}
	if mraw, ok := doc["image_map"]; ok && !IsNull(mraw) {
		// The block's own rules — the escaped keys, no name twice, no two keys
		// one repository — are ImageMap's decode, which this call is.
		if err := json.Unmarshal(mraw, &p.ImageMap); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: image_map: %w", err)
		}
		if err := ValidImageMap(p.ImageMap); err != nil {
			return nil, true, err
		}
		if len(p.ImageMap) == 0 {
			p.ImageMap = nil
		}
	}
	if nraw, ok := doc["binaries"]; ok && !IsNull(nraw) {
		block, err := decodeBinaries(nraw)
		if err != nil {
			return nil, true, err
		}
		p.Binaries = block
	}
	if rraw, ok := doc["reports_commit"]; ok && !IsNull(rraw) {
		block, err := decodeReportsCommit(rraw)
		if err != nil {
			return nil, true, err
		}
		p.ReportsCommit = block
	}
	if sraw, ok := doc["image_services"]; ok && !IsNull(sraw) {
		if err := json.Unmarshal(sraw, &p.ImageServices); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: image_services: %w", err)
		}
		if err := ValidImageServices(p.ImageServices); err != nil {
			return nil, true, err
		}
		if len(p.ImageServices) == 0 {
			p.ImageServices = nil
		}
	}
	if eraw, ok := doc["image_egress"]; ok && !IsNull(eraw) {
		if err := json.Unmarshal(eraw, &p.ImageEgress); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: image_egress: %w", err)
		}
		if err := ValidImageEgress(p.ImageEgress); err != nil {
			return nil, true, err
		}
		if len(p.ImageEgress) == 0 {
			p.ImageEgress = nil
		}
	}
	if araw, ok := doc["image_scan_allow"]; ok && !IsNull(araw) {
		if err := json.Unmarshal(araw, &p.ImageScanAllow); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: image_scan_allow: %w", err)
		}
		if ps := config.ValidateScanAllow("image_scan_allow", p.ImageScanAllow); len(ps) > 0 {
			msgs := make([]string, len(ps))
			for i, problem := range ps {
				msgs[i] = problem.String()
			}
			return nil, true, fmt.Errorf("projectpolicy: %s", strings.Join(msgs, "; "))
		}
		if len(p.ImageScanAllow) == 0 {
			p.ImageScanAllow = nil
		}
	}
	if braw, ok := doc["bake_repos"]; ok && !IsNull(braw) {
		if err := json.Unmarshal(braw, &p.BakeRepos); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: bake_repos: %w", err)
		}
	}
	if craw, ok := doc["clone_urls"]; ok && !IsNull(craw) {
		if err := json.Unmarshal(craw, &p.CloneURLs); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: clone_urls: %w", err)
		}
		if err := ValidCloneURLs(p.CloneURLs); err != nil {
			return nil, true, err
		}
	}
	// Routing is judged *after* the providers block, and against it: D1b's
	// safeguard (a route resolves to a provider only when that provider's
	// allow_data_to is written) is a property of the two blocks together, and
	// the node is the document a run is routed by. Decoding them in the other
	// order would hold the switch to its shape alone and accept a node that
	// names a route nothing in it claims.
	if rraw, ok := doc["routing"]; ok && !IsNull(rraw) {
		if err := json.Unmarshal(rraw, &p.Routing); err != nil {
			return nil, true, fmt.Errorf("projectpolicy: routing: %w", err)
		}
		if err := validRoutingMembers(rraw, p.Routing); err != nil {
			return nil, true, err
		}
		if err := validRouting(p.Routing, p.Providers); err != nil {
			return nil, true, err
		}
	}
	return &p, true, nil
}

// decodeReviewFloor reads the owner's review-level floor (Policy.ReviewFloor)
// from the node.
//
// What the members *mean* is policy.ParseFloor's rule, the same one the
// operator's config file is held to: a mode that is not one of rigor's, a
// level outside l1/l2/l3, a level listed twice and a mode with no level in it
// are refused rather than dropped — a dropped level is a run that reviews less
// than the owner required, which is the one direction this key must never
// move, and the node is hand-writable. What is left here is the document's own
// shape, which the config loader has no equivalent of: the member must be an
// object whose keys are named once (encoding/json keeps the last value it
// reads, so a mode named twice would leave which floor a run got up to the
// order the keys were written in).
//
// A block that names no mode at all is no floor: the publisher writes nothing
// for a project that sets none, and a written empty object — which is how an
// operator takes a published floor away on purpose — reads as the same answer.
func decodeReviewFloor(raw json.RawMessage) (map[rigor.Rigor][]policy.Level, error) {
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: review_floor: %w", err)
	}
	if err := checkNoDuplicateNames("projectpolicy: review_floor", names); err != nil {
		return nil, err
	}
	var written map[string][]string
	if err := json.Unmarshal(raw, &written); err != nil {
		return nil, fmt.Errorf("projectpolicy: review_floor: %w", err)
	}
	floor, err := policy.ParseFloor(written)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	return floor, nil
}

// decodeImageCatalog reads the node's image_catalog block, strict inside the
// way the budget and the credentials blocks are, and nil for a block that
// names no entry — the written empty block and the absent member are one
// catalog, which is what the publisher's own omission (and D1156's
// byte-for-byte promise) needs to hold at both ends.
//
// Strictness is this package's rule wherever a mistake would be silently
// enforced rather than merely dropped, and the catalog is exactly that: an
// entry whose source is misread is an image a job runs that nobody defined.
// Unknown member names are refused by the decoder; a member spelled in another
// case is refused by checkMemberNames, because the decoder folds one name onto
// another and {"default": true, "Default": false} is one member this reader
// would take the last of; and the whole document is checked by
// internal/config's own ValidateCatalog, the one function the local
// configuration's loader applies to the same value, so the file the operator
// writes and the node a run reads cannot disagree about what an entry is.
func decodeImageCatalog(raw json.RawMessage) (*ImageCatalog, error) {
	blockNames, err := objectMemberNames(raw)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: image_catalog: %w", err)
	}
	if err := checkMemberNames("image_catalog", blockNames, []string{"entries"}); err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	// The entries and their sources are held to the same spelling check
	// before the decoder has folded them, which is the only order that works:
	// after it, two spellings of one member are one value.
	var written struct {
		Entries []json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(raw, &written); err != nil {
		return nil, fmt.Errorf("projectpolicy: image_catalog: %w", err)
	}
	for i, eraw := range written.Entries {
		prefix := fmt.Sprintf("image_catalog.entries[%d]", i)
		names, err := objectMemberNames(eraw)
		if err != nil {
			return nil, fmt.Errorf("projectpolicy: %s: %w", prefix, err)
		}
		if err := checkMemberNames(prefix, names, catalogEntryMembers); err != nil {
			return nil, fmt.Errorf("projectpolicy: %w", err)
		}
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(eraw, &entry); err != nil {
			continue
		}
		sraw, ok := entry["source"]
		if !ok || IsNull(sraw) {
			continue
		}
		snames, err := objectMemberNames(sraw)
		if err != nil {
			return nil, fmt.Errorf("projectpolicy: %s.source: %w", prefix, err)
		}
		if err := checkMemberNames(prefix+".source", snames, catalogSourceMembers); err != nil {
			return nil, fmt.Errorf("projectpolicy: %w", err)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var catalog ImageCatalog
	if err := dec.Decode(&catalog); err != nil {
		return nil, fmt.Errorf("projectpolicy: image_catalog: %w", err)
	}
	if ps := config.ValidateCatalog("image_catalog", catalog); len(ps) > 0 {
		msgs := make([]string, len(ps))
		for i, problem := range ps {
			msgs[i] = problem.String()
		}
		return nil, fmt.Errorf("projectpolicy: %s", strings.Join(msgs, "; "))
	}
	if len(catalog.Entries) == 0 {
		return nil, nil
	}
	return &catalog, nil
}

// ValidVerifierAccounts holds the node's verifier list to policy.ValidVerifierAccounts,
// the one rule the local config's loader shares: it lives in internal/policy
// because the loader cannot import this package without a cycle in the live
// tests of internal/backend/gcp.
func ValidVerifierAccounts(accounts []string) error {
	return policy.ValidVerifierAccounts(accounts)
}

// ValidCloneURLs checks the clone_urls block, entry by entry: each key a
// canonical repository name, and each value an https URL without credentials
// that names exactly that repository on that repository's own provider's host
// — the rules the deployer applies to a repository URL (repourl.CloneURL, the
// one function internal/infra's repoURL and the runner share).
//
// Both halves are the security property. A key that is not canonical names no
// repository the runner can look up, so the entry would silently never be
// used; a value naming another repository, or another provider's host, would
// point a run at a repository other than the one its slug, its locks, its
// cache and its budget session name — the very thing the run's own remote
// checks refuse when a launcher sets FUGARO_REMOTE, and the reason the node
// is checked here rather than trusted.
func ValidCloneURLs(urls CloneURLs) error {
	for _, key := range sortedStringKeys(urls) {
		at := fmt.Sprintf("projectpolicy: clone_urls[%s]", key)
		provider, repo, ok := strings.Cut(key, "/")
		if !ok || provider == "" || repo == "" {
			return fmt.Errorf("%s: a clone_urls key is a canonical repository name, like github/owner/name", at)
		}
		if c, err := Canonical(provider, repo); err != nil || c != key {
			return fmt.Errorf("%s: a clone_urls key is a canonical repository name, like github/owner/name", at)
		}
		if _, err := repourl.CloneURL(provider, repo, urls[key]); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
	}
	return nil
}

// CloneURL is the clone URL the project gives a canonical repository, and ""
// when the policy names none — the provider's usual host, which is what the
// runner's own helper then builds. It is a plain lookup and not a decision:
// whether a repository may run at all is Admits'.
func (p *Policy) CloneURL(canonical string) string { return p.CloneURLs[canonical] }

// BakesRepos reports whether this policy bakes a repository into the image its
// job runs (D1901). Absent is yes, so the answer is a method and not the field:
// the member is a pointer, and a reader that tested it would read a project
// that never answered as one that said no — the opposite of the default the
// wizard asks with. The zero policy, and a nil one, bake.
func (p *Policy) BakesRepos() bool { return p == nil || p.BakeRepos == nil || *p.BakeRepos }

// OrchestratorOn reports whether this policy leaves the project's orchestrator
// daemon launching runs (D2701, D2739). Absent is on, so the answer is a method
// and not the field: the member is a pointer, and a reader that tested it would
// read a project that never answered as one that turned the daemon off — the
// opposite of the default, and the direction that stops a project's runs being
// launched at all. The zero policy, and a nil one, are on.
func (p *Policy) OrchestratorOn() bool {
	return p == nil || p.OrchestratorEnabled == nil || *p.OrchestratorEnabled
}

// PersonalWorkspaceTokensOn reports whether this policy turns the personal half
// of a workspace's credentials on (R9, D2972). Absent is OFF, which is the
// default D2972 chose — so the answer is a method and not the field, because the
// member is a pointer and a reader that tested it would read a project that
// never answered as one that turned the personal half on, the direction that
// would serve a person's own subscription on a member that never asked for it.
// The zero policy, and a nil one, are off.
func (p *Policy) PersonalWorkspaceTokensOn() bool {
	return p != nil && p.PersonalWorkspaceTokens != nil && *p.PersonalWorkspaceTokens
}

// PersonSwitchReader is R9's switch as the two sides of the personal half read
// it: the workspace's service, which is the only enforcer and serves many
// members, and, on the member's own machine, the launcher and `fugaro doctor`,
// which decide with it whether a launch asks for a grant at all (WC7, WC11).
//
// **It is C1's `creds.PersonSwitchReader` built out** (docs/workspace-credentials/
// contract-person.md), and it lives here rather than in internal/creds for the
// cycle the contract's own file states: internal/creds imports this package, so
// the interface it declares and the reader that satisfies it cannot be in the
// same package. The method signature is the whole of the agreement — this type
// carries no import of internal/creds and satisfies the interface structurally —
// and the conformance is pinned where both packages can be named
// (internal/cli/person_switch_conformance_test.go), which is not this package's
// own test: creds' boundary test keeps the credential state out of every
// directory but its allow-list, and this package is a run-side one.
//
// **Read answers one member project's published policy**, and it is a function
// because the two callers reach the node differently: a member's own machine
// reads its one project's node (projectpolicy.Read over its own database) and
// the workspace's service resolves the node of the member its caller's verified
// project names (WC5's scope). A read that fails is an error and never off
// (contract-person.md): WC5 refuses a call whose member's policy could not be
// read rather than serving the shared entries as if the switch were off, and
// WC7 starts the run without the personal token and says why (D3147). A member
// project with no policy at all — found false — is the absent key's own state
// and reads as off.
type PersonSwitchReader struct {
	Read func(ctx context.Context, project string) (*Policy, bool, error)
}

// PersonSwitchOn reports whether the member project's published policy names
// PersonSwitchKey with a true value. Absent is off (R9), and a policy that
// could not be read is an error and never a false.
func (r PersonSwitchReader) PersonSwitchOn(ctx context.Context, project string) (bool, error) {
	p, found, err := r.Read(ctx, project)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	return p.PersonalWorkspaceTokensOn(), nil
}

// PersonSwitchOverDB is the PersonSwitchReader a member's own machine uses: it
// reads the one project's node through db, which is the member's own database
// (projectpolicy.Read). The project argument it is handed names that project for
// a caller's own record; the database is already the member's, so the read does
// not choose by it.
func PersonSwitchOverDB(db *rtdb.Client) PersonSwitchReader {
	return PersonSwitchReader{
		Read: func(ctx context.Context, _ string) (*Policy, bool, error) {
			return Read(ctx, db)
		},
	}
}

// ImageMap is the image_map block of a policy: the catalog entry each of the
// project's repositories runs, keyed by the repository's canonical name
// ("acme/app", what every reader here looks a job's own repository up by).
//
// It is a map in Go and an object on the node, but its *keys* are not repository
// names on the node: RTDB refuses a key containing "/" — the write is rejected
// whole, with a 400 and nothing stored — and every canonical repository name has
// one. So the block is stored under escKey(repo) (paths.go), the escape a slug
// gets in config/policy/repos/$slug, and unescKey reads it back; the decoded
// map, which is what every reader in Go sees, keeps the name a --repo reads as.
// model_prices is the same split, with model IDs that carry a slash or a dot.
//
// The escape lives in MarshalJSON and UnmarshalJSON rather than in a step a
// writer has to remember, so every encoding of a Policy is a document RTDB
// accepts and the two directions cannot drift apart. A key with no escape in it
// is read as it is, which is the tolerant half Prices keeps — and a key that is
// no repository name, escaped or not, is refused by ValidImageMap either way.
type ImageMap map[string]string

// MarshalJSON writes the block as the node holds it: one member per repository,
// under escKey(repo). It is a value receiver, so a nil ImageMap marshals to an
// empty object exactly as a nil map does — and omitempty then drops the member,
// which is what keeps a project that maps nothing byte for byte what its node
// was before the key existed.
func (m ImageMap) MarshalJSON() ([]byte, error) {
	out := make(map[string]string, len(m))
	for repo, entry := range m {
		out[escKey(repo)] = entry
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads the block off a node: one member per repository, unescaped
// back into the canonical name. A key that is not an escape this package wrote
// is an error rather than a name taken on trust, and the block's keys are held
// to two rules of their own beside that: no name twice (checkNoDuplicateNames,
// on the keys as the document spells them) and no two keys unescaping to one
// repository, because the image a repository's jobs run would otherwise depend
// on the order the block's keys are in. A value that is not a string is an error
// too: the member is a catalog entry's name, and a number there would be an
// image no selection can look up.
func (m *ImageMap) UnmarshalJSON(raw []byte) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return err
	}
	if err := checkNoDuplicateNames("image_map", names); err != nil {
		return err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	out := make(ImageMap, len(entries))
	spelled := make(map[string]string, len(entries)) // canonical name -> the key it was written under
	for _, key := range sortedStringKeys(entries) {
		repo, err := unescKey(key)
		if err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if first, dup := spelled[repo]; dup {
			return fmt.Errorf("%q and %q are both the repository %q, and a repository may be mapped once: the image its jobs run would otherwise depend on the order the block's keys are in", first, key, repo)
		}
		spelled[repo] = key
		var entry string
		if err := json.Unmarshal(entries[key], &entry); err != nil {
			return fmt.Errorf("%q: %w", repo, err)
		}
		out[repo] = entry
	}
	*m = out
	return nil
}

// ValidImageMap checks the image_map block, entry by entry: each key the
// canonical name of a repository, and each value the name of a catalog entry
// (config.ValidCatalogName, the rule an entry's own name and a workflow's
// image_name are held to).
//
// The key's rule is the one repoArg applies to a --repo that already reads as
// owner/name, and it is stated as the canonical form rather than as a shape:
// the value the CLI writes is canonical, so a key in another case is an entry
// no lookup reaches — a mapping an operator set for acme/app that never
// applies to Acme/App, silently. Refusing it is the strict direction, and the
// message says which spelling is the one read.
//
// Both halves are checked on the node and not only where the map is written:
// the node is what a run reads, and a key or a name this reader took on trust
// would be one the runner then fails to look up.
func ValidImageMap(m map[string]string) error {
	for _, key := range sortedStringKeys(m) {
		at := fmt.Sprintf("projectpolicy: image_map[%s]", key)
		if c, err := task.CanonicalRepo(key); err != nil || c != key {
			return fmt.Errorf("%s: an image_map key is a repository name, as acme/app: it is the name a job's own repository is looked up by, and one in another case is a key no lookup reaches", at)
		}
		if !config.ValidCatalogName(m[key]) {
			return fmt.Errorf("%s: %s", at, config.CatalogNameMessage)
		}
	}
	return nil
}

// ImageServices is the image_services block of a policy: the services each
// catalog entry's image provides, keyed by the entry's name (D1904). It is
// what a run reads to start the services its tests need, and the entry's own
// list is its only source — a repository's text never adds one.
//
// Its keys are catalog entry names, which are 1 to 40 of a-z, 0-9 and '-' and
// so are RTDB keys as they stand (no "/", no "$", no ".", the characters that
// would need the escape image_map's repository names do). The block is an
// object on the node and a map here, and both spellings are the entry's name.
//
// A written entry names at least one service: the operator who wrote one
// believes the entry's image provides services, and an empty list is what a
// project that declares none says by writing no member at all — the way
// RepoCredentials refuses a written block that names no account.
type ImageServices map[string][]string

// ServicesFor returns the services the entry's image provides, nil when the
// node names none for it. It is a method rather than the map read so that a
// nil policy, and a node with no image_services member, answer the same thing:
// no entry provides anything this policy says.
func (p *Policy) ServicesFor(entry string) []string {
	if p == nil {
		return nil
	}
	return p.ImageServices[entry]
}

// ImageServicesFromCatalog derives the image_services block from a project's
// catalog (D1904): one member per entry that declares services, under the
// entry's own name. The catalog is where an entry's services are written —
// the only document that can carry them, since an entry member on the node is
// what F20 refuses — so this is the one derivation the publisher's node build
// and the drift comparison both call, and the two cannot disagree about which
// entries the node names.
//
// A catalog with no entry declaring a service derives nil, which omitempty
// drops: the node of a project whose catalog declares none is byte for byte
// what it was before this key existed.
func ImageServicesFromCatalog(c *config.Catalog) ImageServices {
	if c == nil {
		return nil
	}
	var out ImageServices
	for _, e := range c.Entries {
		if len(e.Services) == 0 {
			continue
		}
		if out == nil {
			out = ImageServices{}
		}
		out[e.Name] = slices.Clone(e.Services)
	}
	return out
}

// ScanAllowFromCatalog derives the image_scan_allow block from a project's
// catalog (issue #5146): the catalog's own allowance list, copied, since the
// catalog is where an allowance is written — an entry member on the node is
// what F20 refuses. It is the one derivation the publisher's node build and the
// drift comparison both call, so the two cannot disagree about what the project
// excuses.
//
// A catalog with no allowance derives nil, which omitempty drops: the node of a
// project that excuses nothing is byte for byte what it was before this key
// existed.
func ScanAllowFromCatalog(c *config.Catalog) []config.ScanAllowance {
	if c == nil || len(c.ScanAllow) == 0 {
		return nil
	}
	return slices.Clone(c.ScanAllow)
}

// ValidImageServices checks the image_services block, entry by entry: each key
// the name of a catalog entry, and each list a non-empty set of the service
// names config.ServiceNames states, with no name twice.
//
// Each half is checked on the node and not only where the block is written,
// for the reason ValidImageMap checks both: the node is what a run reads, and a
// name this reader took on trust is a value the run would hand the services
// script — which fails on it, at run time, naming a service nobody declared.
func ValidImageServices(m map[string][]string) error {
	for _, entry := range sortedStringKeys(m) {
		at := fmt.Sprintf("projectpolicy: image_services[%s]", entry)
		if !config.ValidCatalogName(entry) {
			return fmt.Errorf("%s: %s", at, config.CatalogNameMessage)
		}
		services := m[entry]
		if len(services) == 0 {
			return fmt.Errorf("%s: a written entry names at least one service; an entry whose image provides none writes no member at all", at)
		}
		// A name outside the allowlist is refused by the rule and not by
		// echoing the value, which is catalogTagMessage's rule: a refusal that
		// repeated one would put whatever it holds, an escape sequence among
		// it, into a log.
		seen := make(map[string]bool, len(services))
		for _, s := range services {
			if !config.ValidServiceName(s) {
				return fmt.Errorf("%s: every service must be one of %s: the services fugaro-services starts", at, strings.Join(config.ServiceNames, ", "))
			}
			if seen[s] {
				return fmt.Errorf("%s: a service is named twice: the list is written as the environment value a run hands the services script, and a name written twice reads as two services there", at)
			}
			seen[s] = true
		}
	}
	return nil
}

// ImageEgress is the image_egress block of a policy: the hosts a fenced command
// of a run on a catalog entry's image may reach, keyed by the entry's name (F6,
// R1). It is what the runner reads to set up the fence's hosts file and relay,
// and the entry's own list is its only source — a repository's text never adds
// one.
//
// Its keys are catalog entry names, which are 1 to 40 of a-z, 0-9 and '-' and
// so are RTDB keys as they stand (no "/", no "$", no ".", the characters that
// would need the escape image_map's repository names do). The block is an
// object on the node and a map here, and both spellings are the entry's name.
//
// A written entry names at least one host: the operator who wrote one believes
// the entry's image needs a way out, and an empty list is what a project that
// declares none says by writing no member at all — ImageServices' rule.
type ImageEgress map[string][]string

// EgressFor returns the hosts a fenced command of a run on the entry's image
// may reach, nil when the node names none for it. It is a method rather than
// the map read so that a nil policy, and a node with no image_egress member,
// answer the same thing: no entry reaches anything this policy says.
func (p *Policy) EgressFor(entry string) []string {
	if p == nil {
		return nil
	}
	return p.ImageEgress[entry]
}

// ImageEgressFromCatalog derives the image_egress block from a project's
// catalog (F6): one member per entry that declares egress, under the entry's
// own name. The catalog is where an entry's egress is written — the only
// document that can carry it, since an entry member on the node is what F6
// refuses — so this is the one derivation the publisher's node build and the
// drift comparison both call, and the two cannot disagree about which entries
// the node names.
//
// A catalog with no entry declaring egress derives nil, which omitempty drops:
// the node of a project whose catalog declares none is byte for byte what it
// was before this key existed.
func ImageEgressFromCatalog(c *config.Catalog) ImageEgress {
	if c == nil {
		return nil
	}
	var out ImageEgress
	for _, e := range c.Entries {
		if len(e.Egress) == 0 {
			continue
		}
		if out == nil {
			out = ImageEgress{}
		}
		out[e.Name] = slices.Clone(e.Egress)
	}
	return out
}

// ValidImageEgress checks the image_egress block, entry by entry: each key the
// name of a catalog entry, and each list a non-empty set of the host[:port]
// targets R1 allows.
//
// Each half is checked on the node and not only where the block is written, for
// the reason ValidImageServices checks both: the node is what a run reads, and
// a target this reader took on trust is a value the fence would hand its hosts
// file and relay — a wildcard or an IP literal the loader refuses where the
// owner writes it, but a hand-edited node could carry. The shape is
// config.ValidEgress's, so the two spellings cannot drift.
func ValidImageEgress(m map[string][]string) error {
	for _, entry := range sortedStringKeys(m) {
		at := fmt.Sprintf("projectpolicy: image_egress[%s]", entry)
		if !config.ValidCatalogName(entry) {
			return fmt.Errorf("%s: %s", at, config.CatalogNameMessage)
		}
		egress := m[entry]
		if len(egress) == 0 {
			return fmt.Errorf("%s: a written entry names at least one host; an entry whose image reaches nothing writes no member at all", at)
		}
		if !config.ValidEgress(egress) {
			return fmt.Errorf("%s: every target must be a lower-case DNS name, optionally with a port of 1 to 65535, with no wildcard and no IP literal: the fence's hosts file and relay carry each one", at)
		}
	}
	return nil
}

// ------------------------------------------------- the per-repository node

// RepoPolicy is one repository's policy child, config/policy/repos/$slug (O4).
// It is a *different node* from the shared one: the rules let exactly one run
// token read it — the token whose slug is $slug — so what is written here is
// what that repository's own run may know, and this release writes one thing
// into it: the names of the Claude accounts the repository is admitted to.
//
// The names are a copy of a fact the shared node already holds inverted
// (accounts.<name>.allow_repos) and they are published because the reader is
// not a run: the credentials service, which holds the tier-A tokens and has to
// decide, per call, whether *this* repository may be given one (C1.11, O4).
// Publishing them is how the service learns the admissions without reading the
// operator's local config, which lives on one machine.
//
// Nothing here is a secret and nothing here is a value: an account's name is
// what config.ClaudeAccount is keyed by, and its token is a secret version the
// service reads as its own service account (D147). A run of the repository
// gains nothing from this node it could not already infer from its own job
// (O4) — and the node is still readable by that run, so a value here would be a
// value a prompt-injected agent can take through /proc.
//
// A repository with no admissions has no child at all: publishing writes one
// per repository that some account covers, so the node's presence is the
// admission, and "no node" and "an empty list" are not two states a reader has
// to tell apart. (An empty list is refused anyway — see DecodeRepo.)
//
// Credentials is a pointer for the same reason: `omitempty` is a no-op on a
// struct, so a value-typed field would marshal a repository with nothing
// admitted as {"credentials":{"accounts":null}} — a document DecodeRepo refuses
// (a written block must name at least one account), which would make the type
// this package writes back the one document this package will not read. A nil
// pointer writes no member at all, which is the state "this repository is
// admitted to nothing".
type RepoPolicy struct {
	Credentials *RepoCredentials `json:"credentials,omitempty"`
}

// RepoCredentials is the one block this release writes into a repository's
// node: the accounts it is admitted to, by name.
type RepoCredentials struct {
	// Accounts are the account names this repository's runs may use a tier-A
	// credential from, sorted. Never empty: a written block that names none is
	// refused, because the operator who wrote one believes they admitted
	// somebody.
	Accounts []string `json:"accounts"`
}

// repoMembers, repoCredentialsMembers are the member names those two structs
// are spelled with, derived from their json tags as credentialsMembers is.
var (
	repoMembers            = carrierMembers(reflect.TypeOf(RepoPolicy{}))
	repoCredentialsMembers = carrierMembers(reflect.TypeOf(RepoCredentials{}))
)

// DecodeRepo reads one repository's policy node, config/policy/repos/$slug. It
// returns (p, found, err) exactly as Decode documents: absent is (nil, false,
// nil), and a node that exists and cannot be used is (nil, true, err) — an
// error, never "no admissions", because a reader that turns an unreadable
// admission list into an empty one hands tier A to nobody (fail closed, which
// is what "the service cannot read this repository's admissions" must mean) or,
// worse, reads a list it did not understand as a list it did.
//
// It is strict where Decode is tolerant, and the difference is deliberate. The
// shared node tolerates an unknown top-level key because a newer Fugaro's
// section must not brick an older reader (P8); this node was introduced by this
// release, nothing else writes it, and its whole content is an admission — so a
// key this reader does not know is refused rather than ignored, and a future
// member there is a version bump, which is a decision for whoever adds it.
//
// The rules and the publishing are the same either way: what a repository may
// use a tier-A credential from is a security decision, and a member that does
// not fold into this shape (a misspelt `accounts`, a block written as a list)
// is refused instead of being read as the silent "no accounts".
func DecodeRepo(raw []byte) (*RepoPolicy, bool, error) {
	if IsNull(raw) {
		return nil, false, nil
	}
	if len(raw) > MaxPolicyBytes {
		return nil, true, fmt.Errorf("projectpolicy: the repository's policy node is %d bytes; at most %d are allowed", len(raw), MaxPolicyBytes)
	}
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the repository's policy node: %w", err)
	}
	if err := checkMemberNames("the repository's policy node", names, repoMembers); err != nil {
		return nil, true, fmt.Errorf("projectpolicy: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var rp RepoPolicy
	if err := dec.Decode(&rp); err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the repository's policy node: %w", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the repository's policy node: %w", err)
	}
	block, ok := members["credentials"]
	if !ok || IsNull(block) {
		// No block, or one written as null: a repository this policy admits to
		// no account. It decodes rather than being refused — the node is
		// written per repository, and a repository with no account is a legal
		// state (its runs are simply never given tier A) — and it admits
		// nothing. The decoded policy carries no block for the same reason: a
		// null and an absent member are one policy, and the shape a caller
		// re-marshals must be the shape this function reads.
		rp.Credentials = nil
		return &rp, true, nil
	}
	bnames, err := objectMemberNames(block)
	if err != nil {
		return nil, true, fmt.Errorf("projectpolicy: the repository's policy node's credentials: %w", err)
	}
	if err := checkMemberNames("the repository's policy node's credentials", bnames, repoCredentialsMembers); err != nil {
		return nil, true, fmt.Errorf("projectpolicy: %w", err)
	}
	if rp.Credentials == nil || len(rp.Credentials.Accounts) == 0 {
		return nil, true, errors.New("projectpolicy: the repository's policy node's credentials.accounts: a written credentials block must name at least one account: an absent list, a null one and an empty one would all read as \"this repository may use no account's token\", which is the state a hand-written node uses to take tier A away from a repository by accident — remove the whole credentials block to say that nobody is admitted, or name the accounts")
	}
	seen := make(map[string]bool, len(rp.Credentials.Accounts))
	for i, name := range rp.Credentials.Accounts {
		if msg := config.ValidClaudeAccountRef(name); msg != "" {
			return nil, true, fmt.Errorf("projectpolicy: the repository's policy node's credentials.accounts[%d]: %s — an entry here is the NAME of an account of the project policy's accounts block, which is what the credentials service resolves to a token", i, msg)
		}
		if seen[name] {
			return nil, true, fmt.Errorf("projectpolicy: the repository's policy node's credentials.accounts[%d]: an account is listed twice; list each account once", i)
		}
		seen[name] = true
	}
	return &rp, true, nil
}

// AdmittedAccounts is the accounts this repository's runs may use a tier-A
// credential from, sorted, and nil when the node admits none. It is a copy:
// the decoded node is not a value a caller may edit into a policy that says
// something else.
func (r *RepoPolicy) AdmittedAccounts() []string {
	if r == nil || r.Credentials == nil || len(r.Credentials.Accounts) == 0 {
		return nil
	}
	out := make([]string, len(r.Credentials.Accounts))
	copy(out, r.Credentials.Accounts)
	sort.Strings(out)
	return out
}

// sortedStringKeys is a stable order for error messages, like sortedKeys.
func sortedStringKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// decodeProfileBlock reads the profiles block off the node, refusing a key inside
// an entry this Fugaro does not know. A profile is what a job is deployed as —
// its cpu, memory, task timeout, provider and the secrets it mounts — so a
// misspelt key is not a dropped field: a misspelt timeout_class would deploy a
// job with no timeout, a misspelt allow_repos would deploy it with the
// project's wider list, and a misspelt secrets entry would mount nothing where
// the owner listed a secret. The node tolerates unknown *top-level* keys so a
// newer Fugaro's field does not brick an older runner (P8); inside this block
// the same tolerance fails open, and a newer profile field bumps Version,
// which is what refuses a node this binary cannot read.
//
// A name written twice is refused (checkNoDuplicateNames, the same rule
// validProviders applies to the providers block): profiles are looked up by
// their exact spelling — Policy.ProfileFor, and every reader of a selection
// through it — so encoding/json keeping the last of the two silently drops the
// first profile whole, and which profile a run lands on would depend on the
// order the keys were written in.
func decodeProfileBlock(raw json.RawMessage) (map[string]Profile, error) {
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: profiles: %w", err)
	}
	if err := checkNoDuplicateNames("profiles", names); err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("projectpolicy: profiles: %w", err)
	}
	out := make(map[string]Profile, len(entries))
	for _, name := range sortedProfileNames(entries) {
		dec := json.NewDecoder(bytes.NewReader(entries[name]))
		dec.DisallowUnknownFields()
		var pr Profile
		if err := dec.Decode(&pr); err != nil {
			return nil, fmt.Errorf("projectpolicy: profiles.%s: %w", name, err)
		}
		if err := checkWrittenProfileFields(name, entries[name]); err != nil {
			return nil, err
		}
		out[name] = pr
	}
	return out, nil
}

// decodeProviders reads the providers block off the node, refusing a key inside
// an entry that this Fugaro does not know. internal/config's decoder refuses one
// in fugaro.yaml (ModelProvider.UnmarshalYAML, a known-fields check yaml.v3
// cannot apply while decoding through a Node), and the node is the more
// security-relevant of the two documents: it is what a run is routed and metered
// by, and every run token can read it.
//
// The tolerance an unknown key used to get here was justified by P8 (a field a
// newer release adds must not brick an older runner), but it does not hold for
// this block: two of its fields fail OPEN when a key that names them is
// misspelt. A misspelt allow_data_to leaves the nil slice that means every
// repository — the widest data-sharing setting there is, and the value
// ValidateModelProviders' ambiguity check is skipped for, because the check that
// marks a written-but-empty list is set by the YAML unmarshaller and never by
// JSON — and a misspelt route_fee_pct drops the owner's surcharge silently. A
// newer release that adds a provider field bumps Version, which is what refuses
// a node this binary cannot read, so nothing forward-compatible is lost.
func decodeProviders(raw json.RawMessage) (map[string]Provider, error) {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	out := make(map[string]Provider, len(entries))
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		dec := json.NewDecoder(bytes.NewReader(entries[name]))
		dec.DisallowUnknownFields()
		var pv Provider
		if err := dec.Decode(&pv); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = pv
	}
	return out, nil
}

// checkWrittenProfileFields applies the profile rules that read the written
// document rather than the decoded value: a member written twice, the spelling
// of a profile's members, and an explicitly empty allow_repos.
//
// A profile that names no list falls back to the project's allow_repos
// (§4.1), and the carrier's `omitempty` means the node cannot carry an empty
// list at all — so `"allow_repos": []` and `"allow_repos": null` would both be
// read as "the project's list applies". That is the ambiguity
// providers.allow_data_to is refused for, in the wider direction: an operator
// who wrote "[]" believing it admits nobody would get every repository the
// project enrolls, with nothing in the node to show the difference. Leaving
// the key out is how a profile says the project's list applies.
//
// The member spelling is checked first, and it is what makes the second check
// hold: encoding/json matches a member to its field case-insensitively, so
// `"Allow_Repos": []` decodes into AllowRepos while the `fields["allow_repos"]`
// lookup below — which reads the name as written — never sees it, and the
// empty list becomes the nil slice that means the project's list. It is the
// same guard, and the same reason, as validProviders' member check: a name
// that differs only in case is read by the decoder and by nothing else here.
func checkWrittenProfileFields(name string, raw json.RawMessage) error {
	// A member written twice is read off the document as written, before the map
	// below folds the repeat away: encoding/json keeps the last one it reads, so
	// `"cpu": 2, "cpu": 4` is 4 and `"allow_repos": ["github/acme/*"]` followed by
	// `["github/*/*"]` admits every repository, either way with nothing left in
	// the decoded value to refuse. Every other carrier of this document refuses a
	// repeat the same way (checkNoDuplicateNames).
	names, err := objectMemberNames(raw)
	if err != nil {
		return fmt.Errorf("projectpolicy: profiles.%s: %w", name, err)
	}
	if err := checkNoDuplicateNames("profiles."+name, names); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("projectpolicy: profiles.%s: %w", name, err)
	}
	for _, member := range memberNames(fields) {
		known := spelledMember(profileMembers, member)
		if known == member {
			continue
		}
		if known == "" {
			// Unreachable through Decode: decodeProfileBlock decodes the entry
			// with DisallowUnknownFields first, so a name no member answers to
			// is refused there. Kept so this function holds on its own too.
			return fmt.Errorf("projectpolicy: profiles.%s: unknown field %q", name, member)
		}
		// The consequence is named only where it is that member's: an
		// "Allow_Repos" the check never saw is the silent fall-back to the
		// project's list, and any other member is the same silence without
		// that particular effect. A refusal that promised the fall-back for
		// "Provider" would be describing something that cannot happen.
		why := "so the decoder would read the entry this check never saw"
		if known == "allow_repos" {
			why = "so an \"" + member + "\": [] would fall back to the project's allow_repos instead of being refused"
		}
		return fmt.Errorf("projectpolicy: profiles.%s.%s: a profile's members are spelled as fugaro.yaml spells them — write %s. A name that differs only in case is read by the decoder and not by this document's own checks, %s", name, member, known, why)
	}
	v, ok := fields["allow_repos"]
	if !ok {
		return nil
	}
	var patterns []string
	empty := IsNull(v)
	if err := json.Unmarshal(v, &patterns); err == nil && len(patterns) == 0 {
		empty = true
	}
	if empty {
		return fmt.Errorf("projectpolicy: profiles.%s.allow_repos: an explicit empty list is ambiguous: remove the key to fall back to the project's allow_repos, or write the repositories this profile admits (the project's allow_repos is still required, so a profile's list can only narrow it)", name)
	}
	return nil
}

// carrierMembers are the member names an entry of that carrier is spelled
// with, read from the struct's own json tags so a field internal/config adds is
// picked up without a second list. It is the json twin of internal/config's
// providerKeys, which holds a fugaro.yaml entry to the same names; a field with
// a tag is known by its tag alone, exactly as encoding/json matches it. An
// embedded struct contributes its own members, which is how a policy's Profile
// is spelled with config.JobProfile's fields.
func carrierMembers(t reflect.Type) []string {
	var out []string
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Anonymous {
				ft := f.Type
				if ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					walk(ft)
					continue
				}
			}
			if !f.IsExported() {
				continue
			}
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			switch {
			case tag == "-":
			case tag != "":
				out = append(out, tag)
			default:
				out = append(out, f.Name)
			}
		}
	}
	walk(t)
	sort.Strings(out)
	return out
}

// providerMembers, profileMembers are the two carriers whose member spelling
// this package reads off the raw document. One guard serves both: a second
// spelling rule for the profiles block would be a second thing to keep in step
// with the first.
var (
	providerMembers = carrierMembers(reflect.TypeOf(Provider{}))
	profileMembers  = carrierMembers(reflect.TypeOf(Profile{}))
)

// memberNames is a stable order for error messages (a map's range is random).
func memberNames(fields map[string]json.RawMessage) []string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// spelledMember is the member of that carrier name is a spelling of: name
// itself when it is spelled as this Fugaro spells it, the documented spelling
// when it differs only in case, and "" when no member is known by that name at
// all.
func spelledMember(members []string, name string) string {
	for _, known := range members {
		if known == name {
			return name
		}
	}
	for _, known := range members {
		if strings.EqualFold(known, name) {
			return known
		}
	}
	return ""
}

// validProviders holds the providers block to the rules internal/config holds
// the same document to in fugaro.yaml (ValidateModelProviders), plus the one
// rule that only a reader of the written document can apply.
//
// The one rule ValidateModelProviders cannot apply here is the null spelling of
// allow_data_to: it reads "the key was written with nothing under it" off the
// YAML node, and JSON has no such marker, so a written null arrives as the nil
// slice that means every repository (ModelProvider.AllowsData). That is the
// same ambiguity the YAML rule refuses — "shared with nobody" and "not decided
// yet" would both be published as "every repository" — so it is refused here,
// from the raw document.
func validProviders(raw json.RawMessage, providers map[string]Provider) error {
	// A provider named twice is one provider to this reader (the map keeps the
	// last entry), and the entry it keeps is the whole of what that provider
	// allows: a second `openrouter` written beside a first replaces its
	// allow_data_to, its secret and its fee, so a node can widen an allow-list
	// by repeating the block.
	blockNames, err := objectMemberNames(raw)
	if err != nil {
		return fmt.Errorf("projectpolicy: providers: %w", err)
	}
	if err := checkNoDuplicateNames("providers", blockNames); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return fmt.Errorf("projectpolicy: providers: %w", err)
	}
	carrier := providerCarrier(providers)
	for _, name := range providerNames(providers) {
		p := providers[name]
		if err := validPricePolicy(name, p.PricePolicy); err != nil {
			return err
		}
		if entry := entries[name]; entry != nil {
			// The entry's own names, duplicates included, before the map below
			// folds them away: encoding/json keeps the last of a repeated
			// member, and the two members that fail open are exactly the ones a
			// repeat can widen — a second allow_data_to is the allow-list this
			// reader ends up with, and a second route_fee_pct is the fee.
			members, err := objectMemberNames(entry)
			if err != nil {
				return fmt.Errorf("projectpolicy: providers.%s: %w", name, err)
			}
			if err := checkNoDuplicateNames("providers."+name, members); err != nil {
				return fmt.Errorf("projectpolicy: %w", err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(entry, &fields); err == nil {
				for _, member := range memberNames(fields) {
					known := spelledMember(providerMembers, member)
					if known == member {
						continue
					}
					if known == "" {
						// Unreachable through Decode: decodeProviders decodes
						// the entry with DisallowUnknownFields first, so a name
						// no member answers to is refused there. Kept so this
						// function holds on its own too.
						return fmt.Errorf("projectpolicy: providers.%s: unknown field %q", name, member)
					}
					// A member name has to be the documented one, because the
					// checks here read it off the raw document: encoding/json
					// matches a member to its field case-insensitively, so
					// "Allow_Data_To": null decoded into the field the tag
					// names while the null check just below — which looks the
					// name up as written — never saw it, and the nil slice a
					// null leaves behind is "every repository". fugaro.yaml
					// refuses the same spelling (ModelProvider.UnmarshalYAML
					// compares names exactly), and the node is held to the
					// config's rules.
					return fmt.Errorf("projectpolicy: providers.%s.%s: a provider entry's members are spelled as fugaro.yaml spells them — write %s. A name that differs only in case is read by the decoder and not by this document's own checks, and the null spelling of allow_data_to would publish as every repository", name, member, known)
				}
				if data, ok := fields["allow_data_to"]; ok && IsNull(data) {
					return fmt.Errorf("projectpolicy: providers.%s.allow_data_to: an explicit empty list is ambiguous: write [\"*\"] for every repository, or remove the key entirely", name)
				}
				// route_fee_pct is the other member JSON spells a written key
				// with no value under: it is a float64, and a null decodes into
				// it as 0, which is no surcharge at all. A node that means to
				// set a fee — or that a tool serialized an absent value into —
				// would price every request on this route without the owner's
				// surcharge, and nothing would say the value was not read.
				// (No other member is silent this way: a null kind, base_url,
				// auth, secret or models is refused by ValidateModelProviders
				// just below, and a null require_zdr or price_policy is the
				// default the key being absent gives.)
				if fee, ok := fields["route_fee_pct"]; ok && IsNull(fee) {
					return fmt.Errorf("projectpolicy: providers.%s.route_fee_pct: a written null is read as 0, which is no surcharge at all — write the percentage this route adds to every charge, or remove the key entirely", name)
				}
			}
		}
	}
	// config's own validation is the authority on this document, so a value it
	// refuses in fugaro.yaml is refused on the readable node too: the node is
	// what a run is routed and metered by.
	if ps := config.ValidateModelProviders(carrier); len(ps) > 0 {
		msgs := make([]string, len(ps))
		for i, problem := range ps {
			msgs[i] = problem.String()
		}
		return fmt.Errorf("projectpolicy: %s", strings.Join(msgs, "; "))
	}
	return nil
}

// The values routing.claude.via accepts (D1a). config's own values, aliased:
// the switch is one object, written in the operator's config and read here.
const (
	// RouteDirect calls Anthropic directly: what a policy without a routing
	// block means (D1b).
	RouteDirect = config.RouteDirect
	// RouteOpenRouter routes Claude calls through an openrouter-compatible
	// provider entry.
	RouteOpenRouter = config.RouteOpenRouter
	// RouteAuto routes by the model list the route carries.
	RouteAuto = config.RouteAuto
)

// routingMembers and routingClaudeMembers are the member names the routing
// block and its switch are documented with, the names CheckRoutingMemberNames
// holds a written block to. They are named here rather than written inline in
// that function so the lists are pinnable: checkMemberNames refuses a *case
// variant* of a name the list holds and cannot see one it does not, so a field
// added to the switch without the list is a spelling the decoder reads and
// this check does not (TestPolicyMemberListsCoverTheirStructs).
var (
	routingMembers       = []string{"claude"}
	routingClaudeMembers = []string{"via", "models"}
)

// CheckRoutingMemberNames refuses a routing block whose member names encoding/json
// does not read the way the document spells them: a name written twice, two names
// that fold to one under Unicode simple case folding, or a modelled name
// (`claude`, `via`, `models`) spelled in a folding of itself. It is exported
// because the CLI's publish writes into the same
// block and must not add an exact `claude` beside a `Claude` a hand-written node
// already carries: the two fold to one field, and which one wins is the order the
// keys were written in.
//
// The node is the one document a run is routed by, and it is hand-writable (an
// administrator edits it through the RTDB console or the CLI, not through a config
// loader that would have refused this). The values are checked by validRouting and
// config.CheckRouting; this is the check that the *names* are the ones those checks
// read, because a name they do not read is not a value they refuse — it is a value
// nothing looked at. `routing.claude` is where it matters most: `{"via": "direct",
// "VIA": "openrouter"}` and `{"via": "openrouter", "via": "direct"}` both decode to
// a switch whose route is decided by document order, and the diff, the runner and
// the operator's own reading would each see a different one.
//
// `routing: {}`, and a block whose members are all names this Fugaro does not
// model (a sibling a newer release added), pass: there is no name here to read two
// ways.
func CheckRoutingMemberNames(raw json.RawMessage) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return fmt.Errorf("projectpolicy: routing: %w", err)
	}
	if err := checkMemberNames("routing", names, routingMembers); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return fmt.Errorf("projectpolicy: routing: %w", err)
	}
	claude, ok := members["claude"]
	if !ok || IsNull(claude) {
		return nil
	}
	cnames, err := objectMemberNames(claude)
	if err != nil {
		return fmt.Errorf("projectpolicy: routing.claude: %w", err)
	}
	if err := checkMemberNames("routing.claude", cnames, routingClaudeMembers); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	return nil
}

// checkMemberNames refuses, at one level of a block, a member name encoding/json
// would read as another: the exact same name twice (the decoder keeps the last it
// reads, so which value survives depends on the order the keys were written in),
// two names that fold to one (the decoder folds a member name by Unicode simple
// case folding before matching it, so they are one field), or a modelled name
// spelled in a folding of itself (which is the same sentence one name at a
// time). A name this Fugaro does not model passes: an unknown key here is a key
// this reader ignores, and the refusal for a block that then names no switch is
// validRoutingMembers'.
//
// It is the one check DisallowUnknownFields cannot make. That decoder refuses a
// name no field answers to, and passes a name that answers to a field in
// another case — which is how {"mode": "enforce", "MODE": "off"} comes to be a
// budget whose mode is decided by the order the keys were written in, and how a
// rate written INPUT_PER_M lands on input_per_m. Three written blocks are held
// to it: the budget block (validBudget), a model_prices entry
// (Prices.UnmarshalJSON) and the routing switch (CheckRoutingMemberNames,
// which adds the prefix its exported errors carry). The prefix is the block's
// path without that prefix — "budget", "model_prices" — so the caller's own
// wrap names the block once.
//
// The folding is *the decoder's own*, which is not strings.ToLower: encoding/json
// folds a member name with unicode.SimpleFold (foldName's contract is
// bytes.EqualFold, so strings.EqualFold answers it), and SimpleFold has orbits
// ToLower does not. U+017F LATIN SMALL LETTER LONG S (ſ) is ToLower's own
// spelling of itself — ToLower("ſ") is "ſ" — and is in 's”s orbit, so a block
// naming allowed_models and allowed_modelſ was read as one member by the
// decoder while this check saw two names, and the allow-list the document
// visibly states was not the one the run was bounded by (code review of the
// first shape of this check). U+212A KELVIN SIGN is the mirror case, fold-equal
// to 'k' and *not* lower-cased to anything else — both are refused now, and
// TestDecodeRefusesFoldEqualMemberNames holds the cases.
func checkMemberNames(prefix string, names, known []string) error {
	seen := map[string]bool{}
	var written []string
	for _, n := range names {
		if seen[n] {
			return fmt.Errorf("%s names %q twice: encoding/json keeps the last one it reads, so which value this Fugaro reads would depend on the order the keys were written in — write the member once", prefix, n)
		}
		seen[n] = true
		for _, prev := range written {
			if strings.EqualFold(prev, n) {
				return fmt.Errorf("%s names both %q and %q, which encoding/json reads as one member (it folds a member name by Unicode simple case folding, as strings.EqualFold does), so which value this Fugaro reads would depend on the order the keys were written in — write the member once, spelled as the node spells it", prefix, prev, n)
			}
		}
		written = append(written, n)
		for _, k := range known {
			if n != k && strings.EqualFold(n, k) {
				return fmt.Errorf("%s spells %s as %q: encoding/json folds a member name by Unicode simple case folding (as strings.EqualFold does) before it matches it, so this Fugaro reads it as %s — write the member as %s documents it, or remove it", prefix, k, n, k, k)
			}
		}
	}
	return nil
}

// checkNoDuplicateNames refuses a block that names one of its keys twice, for
// the blocks this package reads by looking a key up rather than by decoding
// into a struct: the top level of the node, the providers block, the profiles
// block and the model_prices block, whose keys are looked up (or unescaped and
// stored) by their exact spelling. encoding/json keeps the last of a repeated key when it
// builds the map, so the first one is a value the document wrote and this
// reader drops — and where the key holds a whole block, what is dropped is the
// block.
//
// It is checkMemberNames' duplicate half only, with no case rule: a map key is
// matched exactly, so two keys that differ only in case are two keys here —
// while inside a struct-typed entry they are one field, which is what that
// function is for.
func checkNoDuplicateNames(prefix string, names []string) error {
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			return fmt.Errorf("%s names %q twice: encoding/json keeps the last one it reads, so which value this Fugaro reads would depend on the order the keys were written in — write the key once", prefix, n)
		}
		seen[n] = true
	}
	return nil
}

// checkTopLevelNames holds the node's own keys to what Decode reads: no key
// twice (checkNoDuplicateNames), and no key that is a modelled top-level key
// spelled in another case.
//
// The second rule is not checkMemberNames': Decode looks a top-level key up by
// its exact spelling and never decodes the node into a struct, so "Budget"
// beside "budget" is not folded onto one field — it is a second key that
// nothing reads. The value under it is then absent as far as every reader here
// is concerned, which is the same silence a duplicated key has, reached by a
// spelling the operator would not expect to matter. Every other unknown key
// stays tolerated and listed in Policy.UnknownKeys (P8): a misspelt `per_run_usdc`
// is not a spelling of a key this Fugaro models, and a newer release's key is
// not either.
func checkTopLevelNames(names []string) error {
	if err := checkNoDuplicateNames("the policy node", names); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	for _, n := range names {
		for known := range knownTopLevelKeys {
			if n != known && strings.EqualFold(n, known) {
				return fmt.Errorf("projectpolicy: the policy node spells %s as %q: this Fugaro reads the key %s, and the value under %q is not read at all — write it as %s", known, n, known, n, known)
			}
		}
	}
	return nil
}

// objectMemberNames returns the member names of a JSON object in the order the
// document writes them, duplicates included: decoding into a map keeps only the
// last one of a repeated key, and seeing that there was more than one is the
// whole point of this walk.
func objectMemberNames(raw json.RawMessage) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("the block is not an object")
	}
	var names []string
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, ok := kt.(string)
		if !ok {
			return nil, errors.New("the block has a member without a name")
		}
		names = append(names, name)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// RetiredProfileKeys is every profile key `fugaro update` takes out of the
// published policy in place (docs/job-model/spec.md §What goes), in the order
// the spec names them.
//
// `provider` is deliberately not here. The spec retires it with the other
// five, but this release's validProfiles still requires it (providerRequired),
// and so does the credentials service of this same release, which reads the
// node live on every cascade call: taking the provider out would refuse the
// node to a runner and a service in flight — the halt the HARD RULE forbids —
// and the job name still carries the provider segment until JX9. It leaves with
// the release whose reader stops requiring it, not with this one
// (docs/job-model/reconciliation.md F8).
var RetiredProfileKeys = []string{"secrets", "allow_repos", "claude_accounts", "timeout_class"}

// RemoveRetiredProfileKeys returns the published node raw with every retired
// profile key (RetiredProfileKeys) taken out of every profile object in place,
// and the DISTINCT names it removed. Every other byte — the node's other
// members, a profile's cpu, memory and provider, the document's own spacing —
// is kept as it was, and the version is left alone: the removal is no version
// bump's business (F8), because a bump would refuse the release N runners and
// services still in flight.
//
// The names are de-duplicated because a project with two profiles removes the
// same key twice, and a caller naming the keys reads them as a set rather than
// as a count of profile objects.
//
// A node with no profiles block, a null one, or a profiles block with none of
// the keys comes back unchanged with no names, so a caller rewrites only a
// node that carries one.
func RemoveRetiredProfileKeys(raw json.RawMessage) (json.RawMessage, []string, error) {
	start, end, ok := memberValueSpan(raw, "profiles")
	if !ok {
		return raw, nil, nil
	}
	block := raw[start:end]
	if IsNull(block) {
		return raw, nil, nil
	}
	out, met, err := stripProfileKeys(block)
	if err != nil {
		return raw, nil, err
	}
	if len(met) == 0 {
		return raw, nil, nil
	}
	return spliceMember(raw, start, end, out), distinctStrings(met), nil
}

// distinctStrings is s with later duplicates dropped, first-seen order kept.
func distinctStrings(s []string) []string {
	seen := make(map[string]bool, len(s))
	out := make([]string, 0, len(s))
	for _, v := range s {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// stripProfileKeys rewrites the profiles block: every profile object loses
// RetiredProfileKeys, and every profile name, every kept member and the block's
// own bytes are kept as the document wrote them.
func stripProfileKeys(block []byte) ([]byte, []string, error) {
	dec := json.NewDecoder(bytes.NewReader(block))
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, fmt.Errorf("projectpolicy: the profiles block is not readable: %w", err)
	}
	if d, isDelim := tok.(json.Delim); !isDelim || d != '{' {
		return nil, nil, errors.New("projectpolicy: the profiles block is not an object")
	}
	out := append([]byte(nil), block[:dec.InputOffset()]...)
	prev := int(dec.InputOffset())
	var removed []string
	for dec.More() {
		if _, err := dec.Token(); err != nil { // the profile's name
			return nil, nil, fmt.Errorf("projectpolicy: the profiles block is not readable: %w", err)
		}
		keyEnd := int(dec.InputOffset())
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, fmt.Errorf("projectpolicy: the profiles block is not readable: %w", err)
		}
		valEnd := int(dec.InputOffset())
		keyStart := prev + bytes.IndexByte(block[prev:keyEnd], '"')
		if keyStart < prev {
			return nil, nil, errors.New("projectpolicy: the profiles block has a member without a name")
		}
		valStart := valEnd
		if colon := bytes.IndexByte(block[keyEnd:valEnd], ':'); colon >= 0 {
			valStart = keyEnd + colon + 1
			for valStart < valEnd && isJSONSpace(block[valStart]) {
				valStart++
			}
		}
		out = append(out, block[prev:valStart]...)
		value := block[valStart:valEnd]
		if len(value) > 0 && value[0] == '{' {
			stripped, names, err := stripObjectMembers(value, RetiredProfileKeys)
			if err != nil {
				return nil, nil, fmt.Errorf("projectpolicy: profiles: %w", err)
			}
			removed = append(removed, names...)
			out = append(out, stripped...)
		} else {
			out = append(out, value...)
		}
		prev = valEnd
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, nil, fmt.Errorf("projectpolicy: the profiles block is not readable: %w", err)
	}
	out = append(out, block[prev:]...)
	return out, removed, nil
}

// stripObjectMembers returns an object with the named members removed, every
// other member and every byte of spacing kept, and the names removed in the
// order the document writes them. The comma a removed member leaves behind goes
// with it — a member that follows a removed one does not open with a stray
// comma, and a leading removal does not leave one either — so the result is the
// same object minus those members and nothing else.
func stripObjectMembers(obj []byte, drop []string) ([]byte, []string, error) {
	dec := json.NewDecoder(bytes.NewReader(obj))
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, err
	}
	if d, isDelim := tok.(json.Delim); !isDelim || d != '{' {
		return nil, nil, errors.New("the profile is not an object")
	}
	dropped := make(map[string]bool, len(drop))
	for _, n := range drop {
		dropped[n] = true
	}
	out := append([]byte(nil), obj[:dec.InputOffset()]...)
	prev := int(dec.InputOffset())
	emitted := false
	var removed []string
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		name, isString := kt.(string)
		if !isString {
			return nil, nil, errors.New("the profile has a member without a name")
		}
		keyEnd := int(dec.InputOffset())
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, err
		}
		valEnd := int(dec.InputOffset())
		keyStart := prev + bytes.IndexByte(obj[prev:keyEnd], '"')
		if keyStart < prev {
			return nil, nil, errors.New("the profile has a member without a name")
		}
		if dropped[name] {
			removed = append(removed, name)
			prev = valEnd
			continue
		}
		lead := obj[prev:keyStart]
		if !emitted {
			lead = withoutComma(lead)
		}
		out = append(out, lead...)
		out = append(out, obj[keyStart:valEnd]...)
		emitted = true
		prev = valEnd
	}
	out = append(out, obj[prev:]...)
	return out, removed, nil
}

// withoutComma drops the first comma of a member's separator text and keeps the
// whitespace around it, so a member that follows a removed one does not open
// with a stray comma.
func withoutComma(s []byte) []byte {
	i := bytes.IndexByte(s, ',')
	if i < 0 {
		return s
	}
	return append(append([]byte(nil), s[:i]...), s[i+1:]...)
}

// isJSONSpace reports whether b is one of the four bytes JSON allows as
// whitespace between tokens.
func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// validRoutingMembers refuses a written routing block that names no claude
// switch this Fugaro can act on.
//
// An unknown key *inside* this block cannot get the tolerance an unknown
// top-level key gets. Every other top-level key is a section of its own, so
// tolerating one leaves the rest of the policy in force; `routing` has exactly
// one member that does anything, and a block whose member is misspelt
// (`routing: {claud: ...}`) or belongs to something this release does not route
// (`routing: {gemini: ...}`) decodes to a nil switch — every Claude call stays
// on the direct route, silently, on the one document a run is routed by. That
// is the failure this package exists to prevent, read at P8's boundary: what an
// older reader would drop here is not a newer release's extra tightening, it is
// the switch itself.
//
// Nothing forward-compatible is lost: a routing block is only ever *delivered*
// to a node by this Fugaro (internal/cli copies it out of the operator's config,
// whose own decode refuses these blocks), so a node carrying one this cannot
// name was hand-written or written by a release whose node also bumps Version,
// which is what refuses a node this binary cannot read. The remedy is in the
// message, because the node's writer is an administrator.
//
// `routing: {}` — a block with no members at all — is tolerated, exactly as an
// absent one is: it names nothing, and a nil switch is what it says.
//
// The member *names* are checked first, by CheckRoutingMemberNames: encoding/json
// matches a member case-insensitively and keeps the last of two that fold to one
// name, so `{"claude": {"via": "direct", "VIA": "openrouter"}}` would otherwise
// be a switch this Fugaro reads as one of two routes depending on the order the
// keys were written in — and a `CLAUDE` alone would be read as the switch while
// the name check below saw no `claude` at all.
func validRoutingMembers(raw json.RawMessage, r *Routing) error {
	if err := CheckRoutingMemberNames(raw); err != nil {
		return err
	}
	if r != nil && r.Claude != nil {
		return nil
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return fmt.Errorf("projectpolicy: routing: %w", err)
	}
	if len(members) == 0 {
		return nil
	}
	named := make([]string, 0, len(members))
	for name := range members {
		named = append(named, fmt.Sprintf("%q", name))
	}
	sort.Strings(named)
	if _, isClaude := members["claude"]; isClaude {
		// claude is named, so the member name is not the problem: the value is
		// (a null, or the switch decoded to nothing).
		return fmt.Errorf("projectpolicy: routing.claude is written with no switch (the block names %s): write routing.claude as an object with the Claude IDs it routes, or remove the routing block — an absent one is direct (D1b)", strings.Join(named, ", "))
	}
	return fmt.Errorf("projectpolicy: routing names %s, and this Fugaro routes claude alone: a block that names no claude switch leaves every Claude call on the direct route while the node says otherwise. Write routing.claude, or remove the routing block — an absent one is direct (D1b)", strings.Join(named, ", "))
}

// validRouting checks the routing block against the providers block of the same
// node, with the rules the operator's own config loader applies
// (config.CheckRouting): the via, an explicit list of Claude IDs and never a
// pattern (D1a), and — for every ID the switch names — a provider entry in
// this node that claims it and has allow_data_to written (D1b).
//
// Both halves are applied here because the node is the artifact every run
// reads: an operator's config is judged at load, but a hand-written node is
// never loaded from a config at all. A node that names a route nothing claims,
// or claims it without allow_data_to written, is refused rather than accepted
// as "the switch is there but inert" — D1b's safeguard would otherwise be
// nominal on the one document that decides where a Claude call goes, and
// "inert" is a state nothing downstream would report.
func validRouting(r *Routing, providers map[string]Provider) error {
	if r == nil || r.Claude == nil {
		return nil
	}
	for _, p := range config.CheckRouting(r, providerCarrier(providers), "routing") {
		return fmt.Errorf("projectpolicy: %s: %s", p.Path, p.Message)
	}
	return nil
}

// providerCarrier is the providers block in the carrier internal/config's rules
// are written against (config.ModelProvider, which the policy's Provider
// embeds). One map, built the same way for the providers' own validation and for
// the routing check that reads them, so the two cannot judge different entries.
func providerCarrier(providers map[string]Provider) map[string]config.ModelProvider {
	out := make(map[string]config.ModelProvider, len(providers))
	for _, name := range providerNames(providers) {
		out[name] = providers[name].ModelProvider
	}
	return out
}

// ProviderCarrier is the node's providers as the route table internal/runner
// routes and prices by, filtered to a repository by the caller. A run on a
// shared project job has no route table of its own -- its deployment carries
// none, and the node is the one object a launcher cannot write -- so the node's
// providers are what such a run goes by (internal/runner's resolvePolicy).
func (p *Policy) ProviderCarrier() map[string]config.ModelProvider {
	if p == nil {
		return nil
	}
	return providerCarrier(p.Providers)
}

// validPricePolicy checks the one provider value the carrier's own validation
// does not: an unrecognised price_policy would price a route at the wrong end
// of the catalogue's range rather than fail. internal/config refuses it too
// (ValidateModelProviders, the same two values); this is the check the *node*
// is held to, because a policy is read by a runner that never parses the
// operator's config.
func validPricePolicy(name, policy string) error {
	switch policy {
	case "", PricePolicyCheapest, PricePolicyHighest:
		return nil
	}
	return fmt.Errorf("projectpolicy: providers.%s.price_policy %q must be %s or %s", name, policy, PricePolicyCheapest, PricePolicyHighest)
}

// budgetMembers are the member names the budget block is documented with, in
// the spelling its json tags write: the names checkMemberNames holds a written
// block to, and the same four internal/config reads fugaro.yaml's budget block
// by.
var budgetMembers = []string{"allowed_models", "max_run_tokens", "mode", "per_run_usd"}

// validBudget mirrors internal/config's checks of fugaro.yaml's budget: block
// (validateBudget) for the four keys the policy carries — every value and, for
// allowed_models, every entry (CheckModelID, DuplicateModel) — because these
// values are enforced, not advisory. An unrecognised mode is the dangerous one:
// policy.Merge treats it as unset, and the run falls back to off.
//
// raw is the block as written, and it is read first for the member *names*
// (checkMemberNames, against budgetMembers): the strict decode above refuses a
// name no field answers to, but not a name that answers to one in another case,
// and {"mode": "enforce", "MODE": "off"} would otherwise decode to whichever
// the document wrote last — a budget this reader enforces and its author cannot
// read. internal/config's own decoder refuses the same spelling in fugaro.yaml,
// and the node is the document a run is metered by.
func validBudget(raw json.RawMessage, b Budget) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return err
	}
	if err := checkMemberNames("budget", names, budgetMembers); err != nil {
		return err
	}
	if b.Mode == "" {
		// The block is there and names no mode: a node published for its caps
		// alone would take the mode from the job environment, which nobody
		// reading the policy can see, so enforcement would depend on a deploy
		// (H1). Leaving the block out is how a policy says it sets no budget.
		return errors.New("mode must be observe or enforce: a policy that sets no budget key leaves the budget block out")
	}
	// The word that was a budget mode until this release is refused with the
	// one text every door refuses it with, so a node an older CLI published
	// says the same thing here as it does at the publish door and in a
	// repository's file (AB2, D3009, D3022, policy.ModeOffRefusal). The
	// migration reads it out of the node's own bytes before this reader is
	// asked anything, which is what lets `fugaro update` rewrite it (F22).
	if policy.Mode(b.Mode).Removed() {
		return errors.New(policy.ModeOffRefusal)
	}
	if !policy.ValidMode(b.Mode) {
		return fmt.Errorf("mode %q must be observe or enforce; leave the block out to set no budget at all", b.Mode)
	}
	if m, err := pricing.FromUSD(b.PerRunUSD); err != nil {
		return fmt.Errorf("per_run_usd %v: it must be a number from 0 to %d US dollars", b.PerRunUSD, pricing.MaxUSD)
	} else if b.PerRunUSD > 0 && m < 1 {
		return fmt.Errorf("per_run_usd %v: it rounds to nothing; the smallest cap is $0.000001", b.PerRunUSD)
	}
	if b.MaxRunTokens < 0 {
		return fmt.Errorf("max_run_tokens %d must not be negative", b.MaxRunTokens)
	}
	if b.AllowedModels != nil && len(b.AllowedModels) == 0 {
		// An omitted key keeps the allow-list the job's environment was
		// deployed with: the node replaces the ceiling key by key, so leaving
		// the key out is how a policy says "the deployed list stands", not
		// "no model is restricted" (H1, L-a).
		return errors.New("allowed_models must list at least one model; leave it out to keep the allow-list the job's environment carries")
	}
	for i, m := range b.AllowedModels {
		if msg := config.CheckModelID(m); msg != "" {
			return fmt.Errorf("allowed_models[%d]: %s", i, msg)
		}
	}
	if i, dup := config.DuplicateModel(b.AllowedModels); dup {
		return fmt.Errorf("allowed_models[%d]: %s is listed twice; list each model once", i, b.AllowedModels[i])
	}
	return nil
}

// IsNull reports whether a value is absent: an empty body, or the JSON null
// RTDB reads a missing node as. Exported because the write path asks the same
// question of a member it is about to replace (internal/cli's
// policyNodeBytes): a `routing` member written as null is an absent one there
// exactly as it is here, and a member the two packages read differently is a
// member one of them gets wrong.
func IsNull(raw []byte) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || string(t) == "null"
}

// providerNames is a stable order for error messages (a map's range is random).
func providerNames(m map[string]Provider) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// sortedKeys is a stable order for error messages (a map's range is random).
func sortedKeys(m map[string]Price) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

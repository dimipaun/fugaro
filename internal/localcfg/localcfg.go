// Package localcfg reads the project configs, the local CLI config of each
// Fugaro project: $XDG_CONFIG_HOME/fugaro/projects/<name>.yaml (else under
// ~/.config), holding the project's name, its GCP project, region and
// buckets, and the onboarded repositories (design §2.4 and §5.4). fugaro
// update writes them; Select picks the one a command acts on.
package localcfg

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/mirror"
	"github.com/dimipaun/fugaro/internal/mobileauth"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// ConfigVersion is the version of the local config this release writes, and
// the newest Parse reads.
//
// Version 1 is the document every installation had before the roles' own words
// arrived: its `terraform` block spelled the two member lists `launchers` (who
// may start runs — the role operator) and `operators` (who administer the
// project — the role admin). Version 2 spells the same two lists `operators`
// and `admins`, and the bump exists precisely because ONE NAME MOVED: the word
// `operators` names the first list in version 2 and named the second in version
// 1, so a reader that cannot tell the two shapes apart would read a version-1
// admin list as this version's operator list, which is a privilege change
// nobody asked for. The document's own `version` is therefore read BEFORE the
// document is decoded, a version-1 document is folded into this shape
// (foldLegacyLists), and a document of a version newer than this one is refused
// by name rather than guessed at — which is also the floor an older Fugaro
// meets: it reads a `version` it does not write and refuses the document, so an
// old binary never converges an installation whose shape it cannot see.
//
// The two keys are the machine's copy of the role words, and the grants node
// (internal/access, under config/admin) is their authority: `fugaro update`
// derives these lists from it on every converge, and its migration writes the
// node from the version-1 lists an installation already had.
//
// Version 3 retypes ONE key, and it is the same reason the bump exists at all:
// `workspace_members.*.job_service_accounts` is a list of service account
// addresses in version 2 and a list of entries carrying an address and the
// repositories it is a job of here (R6, D2992), so a version-2 list read as
// this shape would decode as a list of entries with no account at all. The
// document's own version is what tells the two apart, and a version-2 document
// is folded (foldLegacyMemberAccounts) rather than refused: a config the
// release behind wrote must keep parsing, and every command in that project —
// `fugaro update` above all — reads it through this one.
const ConfigVersion = 3

// Config is the local CLI config.
type Config struct {
	// Version is the document's own version, and the field an older Fugaro
	// refuses: ConfigVersion is the one this release writes, and Parse returns
	// every accepted document as this version, because folding an older
	// document produces this version's shape and a document that says 1 or 2
	// while carrying 3's keys is the one spelling nobody may read.
	Version int `yaml:"version"`
	// Name is the Fugaro project (config.ProjectNameRE), which the file
	// is named after.
	Name string `yaml:"name"`
	// GCPProject is the GCP project ID the installation lives in.
	GCPProject string `yaml:"gcp_project"`
	Region     string `yaml:"region"`
	RunsBucket string `yaml:"runs_bucket"`
	Bucket     string `yaml:"bucket_url,omitempty"`
	// Registry is the legacy shared image registry, which is only read:
	// to roll back, and to find the images existing jobs still run.
	Registry string `yaml:"registry,omitempty"`
	// RegistryHost is <region>-docker.pkg.dev/<gcp_project>, the prefix of
	// every image registry of the installation.
	RegistryHost string `yaml:"registry_host,omitempty"`
	// SetupPending is "billing" in the config a first run of fugaro setup
	// writes when it created the GCP project and paused because billing is
	// not linked yet: the rerun resumes that setup (the project stage runs
	// again, as on a first run). The config the installation's apply writes
	// clears it.
	SetupPending string `yaml:"setup_pending,omitempty"`
	// PolicyGeneration is the published policy node's generation as of the last
	// publish that wrote this file's policy keys, or the publish this file was
	// seeded from: the ETag the node was read at, which is the same value the
	// write is conditional on (rtdb.PutIfMatch). A file carrying none was never
	// written from a published node — every installation before the first
	// `fugaro update` of this release — and the next run ADOPTS the generation
	// it reads rather than refusing (D854: refusing once would ask a question
	// with no information in it, since the machine has no baseline to compare
	// against). An installation that writes no policy node carries none.
	PolicyGeneration string `yaml:"policy_generation,omitempty"`
	// LayerGeneration is the published project layer's generation as of the
	// last publish that wrote this file's layer, or the publish the local
	// layer file was seeded from (D854): it is what tells the two readings of
	// `unpublished` apart — a local edit (still the published generation,
	// which is the owner's change to publish) from a stale copy of another
	// machine's (the published generation has moved past it, so publishing
	// would revert someone else's publish). A file carrying none was never
	// written from a published object: the next `fugaro update` records the
	// generation it reads when the two hold the same values, and refuses,
	// naming the keys, when they differ. It is the layer stage's
	// record, beside the policy stage's PolicyGeneration: one record per
	// stage that publishes, and neither is wire.
	LayerGeneration string `yaml:"layer_generation,omitempty"`
	// ProjectConfigGeneration is the generation of the project document
	// (fugaro/project-config.yaml) this machine last published or pulled: the
	// base a publish merges against (R1). It is personal, a key this binary
	// writes and reads.
	ProjectConfigGeneration string `yaml:"project_config_generation,omitempty"`
	// RigorPending is the wizard's rigor answer (task W of
	// docs/rigor-command/implementation-plan.md; D900) while it is still to be
	// written into the project layer: the mode a person typed at the question
	// (`defaults.rigor.default` of the layer file, written by the Layer stage).
	//
	// It is carried because the two writes are stages apart — the answer is
	// given before the Installation stage writes this file, and the Layer stage
	// that writes it into the layer file comes after the Repository stage — and
	// a first run that fails or stops in between would otherwise lose a
	// person's answer for good: the config it left means the next converge is
	// not a first run, so the wizard asks nothing and `--rigor` is refused by
	// name, and the project silently runs the built-in pro until the person
	// finds `fugaro rigor set` (setupRigorRefusal, wizardResumesCreation's own
	// reason one pause later). writeConfig writes it, and the Layer stage
	// clears it once the layer file carries the mode: a value left behind would
	// write the old answer over a later `fugaro rigor set` on the next
	// converge.
	RigorPending string `yaml:"rigor_pending,omitempty"`
	// BudgetPending is the wizard's budget answer while a paused creation owes
	// it to the next run, which would otherwise ask the question again.
	BudgetPending *BudgetPending `yaml:"budget_pending,omitempty"`
	// BaseImages are the base images the image builds and the daily image
	// check start from, by base kind (config.Bases). A workflow builds from
	// the image of its base kind, so a project needs an entry for each kind
	// its repositories use.
	BaseImages map[string]string `yaml:"base_images,omitempty"`
	// ImageSource is the registry/owner prefix a base pin's images come
	// from: "<host>/<owner>" (for example ghcr.io/dimipaun), the same
	// string fugaro update's --image-source takes. It is the TRUSTED owner a
	// base_images entry under the remote repository is checked against
	// (design registry-remote-repository.md §3.6), recorded once by the run
	// that pins, published in the shared config, and read from here by
	// every reader — never derived from the reference being checked, which
	// would make the check vacuous. Empty means no pin has been recorded on
	// this installation, and a remote-shaped entry then refuses.
	ImageSource string `yaml:"image_source,omitempty"`
	// Images is the project layer's shared-image policy (design
	// docs/forge-authorship-images/shared-images.md §9): how long an image
	// nothing points at is kept before `fugaro image prune` removes it.
	//
	// It belongs to the project layer and not to a repository's fugaro.yaml:
	// one shared image serves several repositories, and its removal takes a
	// registry image another repository may still point at, so the retention
	// is project policy. It is published like base_images, so every
	// operator's machine prunes on the retention the owner wrote.
	Images *Images `yaml:"images,omitempty"`
	// BackendName is the compute backend by name (backend.Open's registry
	// key); empty means backend.CloudRun (design m11-setup-and-skills.md
	// §7). Both cloud-run and cloud-batch are known names; the Batch one is
	// what `fugaro doctor` reports on for an installation that selects it,
	// and a config here only records the choice (design compute-backend.md
	// §4.4). Read it through Backend.
	//
	// It is never published: Shared drops it and ParseShared refuses the key,
	// so the selection is the one the machine running the launch wrote. The
	// runs bucket's shared file is written by any launcher, and the checks
	// that hold a `batch:` block -- or the choice itself -- to the
	// installation's own provisioning are `fugaro doctor`'s, which a launch
	// does not consult (docs/shared-config/spec.md §4).
	BackendName string `yaml:"backend,omitempty"`
	// Batch is what the Cloud Batch backend reads: the installation facts a
	// run's VM is built and placed from (design
	// docs/compute-backend/spec.md §4.4, plan
	// 2026-10-19-compute-backend.md Task 8 step 2). The Batch opener reads it
	// (internal/cli/cloud.go's cloudOpeners), and the block is only read by
	// the backend that was selected: an installation that carries it without
	// `backend: cloud-batch` still runs on Cloud Run, so nothing here selects
	// a backend on its own.
	Batch     *Batch    `yaml:"batch,omitempty"`
	Build     Build     `yaml:"build"`
	Terraform Terraform `yaml:"terraform,omitempty"`
	// ComputePrices override the compute list prices of a region, for
	// cost estimates (design §10.1).
	ComputePrices map[string]Price `yaml:"compute_prices,omitempty"`
	// LogView is the log view Fugaro job logs are read through
	// (projects/<p>/locations/<l>/buckets/<b>/views/<v>, where <l> is the
	// run log bucket's own location — the mapping's, or `global` for an
	// installation made before it — and not always a region); empty reads
	// the project's default logs.
	LogView string `yaml:"log_view,omitempty"`
	// SchedulerRegion is where the daily image check's Cloud Scheduler
	// jobs live, which need not be the region the jobs run in.
	SchedulerRegion string `yaml:"scheduler_region,omitempty"`
	// Locations is where this installation's located things are, as one
	// machine read them from the cloud (D3087 of
	// docs/location-preference/): the Firestore location, the Realtime
	// Database's, the secrets' replication and the run log bucket's. It is
	// this machine's own and never an input — the mapping answers only for a
	// thing that does not exist, and every plan reads what the cloud holds —
	// so Shared drops it and ParseShared refuses the key besides. An absent
	// block means no converge has read the cloud on this machine yet, and an
	// absent member means its own thing is not known yet. Its document is
	// docs/location-preference/record.md (LP0).
	Locations *Locations `yaml:"locations,omitempty"`
	// Budget is the project's model spend guard (design §5.6); no block
	// means off.
	Budget *Budget `yaml:"budget,omitempty"`
	// ModelPrices replace the built-in price of a model (or add one), by
	// model ID, for the budget's accounting.
	ModelPrices map[string]ModelPrice `yaml:"model_prices,omitempty"`
	// Providers are the non-Anthropic backends models may be routed to
	// (design m10-multi-model.md §3), by name. Only the owner sets them.
	Providers map[string]config.ModelProvider `yaml:"providers,omitempty"`
	// Routing is the routing switch: which route the Claude IDs it names take
	// (design docs/project-centric/spec.md §6.2, D1a/D1b). Only the owner sets
	// it, and this file is its only definition site in this release: a
	// repository's fugaro.yaml has no routing key, and D1a's second site, the
	// project layer, does not take it yet (the layer's decode is strict, so a
	// layer that writes routing: fails closed) — the layer's part in routing
	// today is the claim key claude_models.
	// An absent block means direct, today's behaviour. It reaches a run only
	// through the published policy: `fugaro project policy publish` copies it
	// into config/policy/shared, which is where an edit takes effect — and never
	// through the published *shared config* (Shared drops it, as it drops
	// providers): the switch resolves through providers, and whoever can write
	// the runs bucket must not be able to route Claude calls by launching from
	// there.
	//
	// A block written with no Claude entry (`routing: {}`, `routing: {claude:}`)
	// is not refused here — it names nothing, and this loader reads it as it
	// reads an absent block — but it is *not* a statement that the switch is
	// off, and `policy publish` refuses to read it as one: a publish would drop
	// the active route the node carries, and only --remove-routing says that on
	// purpose (the review of PR #414).
	Routing *config.Routing `yaml:"routing,omitempty"`
	// ModelRouting is where the project's models are reached: the routing
	// table, an ordered list of entries naming a model or a pattern and the
	// credential sources that may serve it (docs/model-credentials-routing/
	// spec.md, D3182). It is the successor of the crafts' access and of
	// Routing above, and it is the table itself rather than a block holding
	// one, which is what a person writing it expects to see (contract-table.md,
	// "The one contract the config does not share").
	//
	// It is written here, by `fugaro routing set` and by `fugaro update`'s
	// migration, and by nothing else: a repository's `fugaro.yaml` and the
	// project layer have no such key, because a repository may not choose its
	// own routing — the project's table is the project's — so a file that names
	// it is refused as an unknown field (both documents decode strictly). It
	// reaches the runs through the published policy, whose own `model_routing`
	// key carries the table beside the pools (RT4), and never through the
	// published shared config: Shared drops it for the reason it drops the
	// crafts' access, one step out.
	ModelRouting routing.Table `yaml:"model_routing,omitempty"`
	// ClaudeAccounts are named Claude OAuth credentials a repository may
	// choose among by name (design docs/named-oauth-tokens/spec.md).
	// Only the owner sets them, here, never in fugaro.yaml.
	ClaudeAccounts map[string]config.ClaudeAccount `yaml:"claude_accounts,omitempty"`
	// ClaudeAccountAliases are the names the choice keys may hold instead of an
	// account's own name, each pointing at one account of claude_accounts (or
	// at "default" for the unsuffixed account), so moving every key that names
	// the alias to another account is one edit (docs/account-aliases/spec.md
	// §1, D2090, D2092, D2093). Only the owner sets them, here, never in
	// fugaro.yaml, the project layer or the shared config, for claude_accounts'
	// own reason: an alias is resolved by whoever writes the name out or holds
	// one to a rule, and a key a launcher could write would be a way around
	// that account's allow_data_to. The alias never reaches the node, the task,
	// the run record or a job by its own name — the publish resolves the members
	// it copies there (internal/cli's configAccountValues and project_cmd), the
	// launch resolves the flag, the stage keys and the project default before
	// the allow-list is asked (claudeAccountFor), and the job set resolves the
	// variant it builds (internal/infra's mixedStageAccounts and
	// mixedDefaultAccount) — so this block is local config and nothing else
	// moves with it.
	ClaudeAccountAliases map[string]string `yaml:"claude_account_aliases,omitempty"`
	// Credentials are the installation's named credentials (design
	// docs/model-crafts/spec.md §1): a name a craft's access speaks and the
	// type of the provider that serves it, whose secret value this file never
	// holds. It generalises claude_accounts, which keeps its meaning until
	// `fugaro update` migrates an installation (reconciliation MC4), and it is
	// created here or in the published node and nowhere a launcher can write:
	// a credential is a spending and data-egress grant (F12, D1628), which is
	// why a repository may select among them and never add one.
	Credentials []config.Credential `yaml:"credentials,omitempty"`
	// Pools are named, ordered lists of those credentials with a rule: the
	// `strategy` they were written with, which still means what it means, and
	// the `rule` that arrived with the routing table, which is served where it
	// is written and resolved from the strategy where it is not (spec §2, R5,
	// R21). A pool also names the `principal` it belongs to, which is optional
	// until the migration writes one (MG2), and a `threshold`, which validation
	// refuses wherever it is written: no rule set this release ships acts on one,
	// so the member arrives with the rule that reads it (PL8). An installation
	// that has not migrated carries neither, and a pool moves only where its
	// owner wrote a rule (config.Pool.RuleOrDefault). They are created where
	// credentials are, and for the same reason.
	Pools []config.Pool `yaml:"pools,omitempty"`
	// SubscriptionSpread is whether a run may spread across two or more Claude
	// OAuth subscription credentials at all (D1622, D1636): the D875 switch
	// `claude_account_auto` held, under the name the pools it governs use, and
	// off is what every installation reads until the owner turns it on — the
	// arrangement a subscription's terms may forbid is not what Fugaro does
	// unattended. It is a pointer so that "the owner wrote false" and "the
	// owner wrote nothing" are two facts: the second is what a publish keeps
	// the node's member for, and only the first turns a pool that is already
	// spread off. It is created where the pools are, and for their reason: the
	// node a run reads it from is the owner's own, and a key a launcher could
	// write would be one that spends a subscription nobody agreed to spread.
	SubscriptionSpread *bool `yaml:"subscription_spread,omitempty"`
	// Crafts are the credential or pool each craft's calls go out on (spec
	// §3): the project's own answer, published to the policy node by the same
	// publish that carries the two blocks above. It is here rather than in the
	// shared config because a key naming a credential is a way around that
	// credential's own allow_data_to, exactly as default_claude_account is.
	Crafts config.Crafts `yaml:"crafts,omitempty"`
	// CredentialCascade is the credentials cascade as the owner states it
	// (D152, D153, D2607): the paid fallback, the wait-or-switch threshold, the
	// backoff a credential is held for, and D142's two controls. It is the node
	// member `credentials` under a name of its own here, and the name is the
	// point (F23): this file's `credentials` key is already the list of typed
	// credentials, so one key could not carry both without a reader having to
	// guess which of the two it holds — and the two are different things, a
	// list of secrets this installation may spend and a statement about how a
	// run falls over when one is exhausted. The block itself is
	// projectpolicy.Credentials, the node's own type, so a member written here
	// is the member published there, exactly as the binaries block is AR1's
	// type; its yaml tags spell those members the node's way.
	//
	// Before this key the block existed only on the published node, which no
	// command of this release writes except by publishing a node that keeps it
	// — a machine's file could not state the cascade at all (F5, F6). It is
	// created where the credentials and pools are, and for their reason: the
	// fallback decides whether a run may spend the project's money at all, so a
	// launcher who could write it into the shared config would be choosing
	// everyone's spending (Shared nils it and ParseShared refuses the key).
	//
	// A pointer, like the binaries block, so "this file says nothing about the
	// cascade" is a fact of its own: silence keeps the node's block, and a
	// written block is what this machine states (N4's merge of the two).
	CredentialCascade *projectpolicy.Credentials `yaml:"credential_cascade,omitempty"`
	// Pause is how a run meets an exhausted credential that is not worth
	// waiting out inside its own job (R11 of docs/model-credentials-routing,
	// D3184, D3187, D3190): the in-job floor, the shortest a pause may be, and
	// the longest one chain may stay paused in total. It is the node member
	// `pause` under the same name here, and the credentials service is what
	// reads the published block to decide between waiting, pausing and halting
	// (PR3); no other reader acts on it.
	//
	// It is local-only, the cascade's own reason one step out: these settings
	// decide how long a run holds a job's time and how long a chain may sit
	// paused, so a launcher who could write them into the runs bucket's shared
	// file would be changing the project's behaviour rather than their own
	// run's (Shared nils it and ParseShared refuses the key). It is not the
	// cascade's `policy` layer either: the node's block is derived from this
	// file by the publish and by nothing else, so this file is the store — what
	// `fugaro settings set` writes, exactly as it writes the binaries block
	// (AR1, D987).
	//
	// A pointer, so "this file says nothing about the pause" is a fact of its
	// own, the cascade's rule: silence keeps the node's block and a written
	// block is what this machine states (publishedPause, N4's merge).
	//
	// The `mode` member version 12 carried is read as the member that replaced
	// it, in memory (foldRetiredPauseSwitch, T1 of docs/credsrv-on-exhausted/):
	// a file that says `mode: off` is held as the `on_exhausted: [halt]` the
	// switch meant, so this file's own readers and the publish see the one
	// policy the node carries, and the update takes the member out of the file
	// itself. The struct owns the member so that a file which still says it —
	// one on a machine whose owner has not updated — loads at all; the fold and
	// the member both go when a later release retires this reader.
	Pause *projectpolicy.Pause `yaml:"pause,omitempty"`
	// OrchestratorDeadlines is the node member `orchestrator_deadlines`, carried
	// by this file the way Pause is.
	OrchestratorDeadlines *projectpolicy.OrchestratorDeadlines `yaml:"orchestrator_deadlines,omitempty"`
	// Engines is the project's engines catalog as this file states it
	// (docs/engines, D4120), and Engine is its pick of one for the project's
	// repositories (D4124). They are config.Engines and config.LayerEngine, the
	// types the policy node's engines and engine members are
	// decoded into, so a catalog written here is the catalog published there.
	// The load below asks them the catalog's rules (config.ValidateEngines):
	// this file is the engines' one home (D5090), and `fugaro update` moves
	// here what an earlier release wrote to the repos file.
	//
	// They belong here for the grades' reason: an engine is a block of exact
	// model IDs, which is a model choice, and this machine's file is where the
	// owner's own model choices live — the publish that carries them onto the
	// node the run reads them from runs in that order.
	Engines config.Engines     `yaml:"engines,omitempty"`
	Engine  config.LayerEngine `yaml:"engine,omitempty"`
	// EnginesRemoved names the engines `fugaro engines rm` took out, so a publish
	// from any machine drops them and a stale file cannot bring one back (D5157).
	// A mapping and not a list, so two machines' removals merge by name (D5175).
	EnginesRemoved map[string]bool `yaml:"engines_removed,omitempty"`
	// NodeRemovals is the explicit-unset record (D2607, F22): the names this
	// machine has taken out of the published node, per block, because silence
	// in this file keeps the node's value — so a pool, a craft or a credential
	// the owner removes here would otherwise stay served. It is written by the
	// commands that remove one and cleared once the reconcile N4 runs finds the
	// node no longer holds the name; a name the record holds is a name the next
	// publish must delete.
	//
	// It is a record of names and not of values, and that is the whole of its
	// shape: an entry is the name of one member of the block it is listed
	// under, so what a removal takes away is named here and defined nowhere —
	// the members of a removed pool, the model of a removed craft and the type
	// of a removed credential are this file's to have dropped already, and a
	// record that carried them would be a copy of a definition the owner has
	// taken away. The node's own `credentials` block is the cascade and is
	// never listed here: it has no names of its own, so removing it is a
	// cascade stated without it (CredentialCascade) and not a removal (F23).
	//
	// Local-only, and this is the one block where publishing it would be
	// destructive rather than a widened grant: a launcher who could write this
	// key into the runs bucket's shared file would be deleting pools,
	// credentials and crafts of the project's node from the file it can write.
	// Shared nils it and ParseShared refuses the key.
	NodeRemovals *NodeRemovals `yaml:"node_removals,omitempty"`
	// DefaultClaudeAccount is the account every stage of a run uses when
	// nothing more specific does (spec §11.1, D873). It names an account of
	// claude_accounts, or "default" for the unsuffixed secret, and only this
	// document may hold it: a reviewed repository and a published layer are
	// writable by someone other than the owner, and a key there would be a
	// way around the account's own allow_data_to.
	DefaultClaudeAccount string `yaml:"default_claude_account,omitempty"`
	// ClaudeAccountStages is the account one stage uses instead of the
	// default, keyed by the run's own stage name — stages.review.claude_account
	// is "the reviewer uses another account". A stage is not a role: the
	// roles fold every stage but review into the coder's, so a role-keyed
	// block could not give review_first an account implement does not use.
	ClaudeAccountStages map[string]StageChoice `yaml:"stages,omitempty"`
	// ClaudeAccountAuto is whether Fugaro may choose an account for the owner
	// (spec §11.3, D874). Off is explicit-only, and off is the default: the
	// switch ships dormant until the owner rules that one project may spread
	// across several accounts (D875).
	ClaudeAccountAuto bool `yaml:"claude_account_auto,omitempty"`
	// ProjectSecrets are the reserved secret names (config.ReservedSecrets)
	// the owner has opted into project-wide storage for, by allow-listed
	// repository (design docs/project-secrets/spec.md §3). Only the owner
	// sets them, here, never in fugaro.yaml. A provider's or a named Claude
	// account's own allow_data_to governs its own secret instead; neither
	// can collide with a ReservedSecrets key in the first place, so
	// ValidateProjectSecrets checks membership in ReservedSecrets only.
	ProjectSecrets map[string]config.ProjectSecret `yaml:"project_secrets,omitempty"`
	// WorkflowSecrets are the repositories' own application secrets the owner
	// has opted into project-wide storage for, by allow-listed repository
	// (design docs/project-workflow-secrets, D1260). A key is any secret name
	// no existing reservation claims — a repository's workflows.<w>.secrets
	// name, which is why it cannot live in project_secrets, whose keys are the
	// reserved names. Only the owner sets them, here, never in fugaro.yaml,
	// and like ProjectSecrets the block is operator-local: Shared drops it and
	// the shared-config reader refuses it, because each entry's allow_data_to
	// is what makes the value mountable, and a launcher who could publish one
	// would be widening the grant.
	WorkflowSecrets map[string]config.ProjectSecret `yaml:"workflow_secrets,omitempty"`
	// BitbucketTokens are the typed Bitbucket access tokens the credentials
	// service's proxy may serve, one record per token (spec §"Token record",
	// D2350, D2351, R1): the name, type, coverage and expiry the operator
	// states, with each token's value in the service's bundle and nowhere
	// else. Only the owner sets them, here, never in fugaro.yaml: coverage is
	// what decides which requests a token may carry, so a block a reviewed
	// repository could write would be a reach the operator never gave.
	// ValidateBitbucketTokens holds type and coverage to R1's agreement, which
	// is asked at load and therefore by `fugaro validate`, before anything
	// derives a node or writes a bundle entry from the records.
	//
	// Identity and verified_at are deliberately not members (R12): they are
	// written by `fugaro creds set` into the creds state store, so a
	// hand-edited config cannot state an identity a run would trust, and
	// `expires` is the one expiry source a typed token has (R6) — the legacy
	// bitbucket-token keeps its secret_expires entry, and no secret_expires
	// entry is read for a record here.
	BitbucketTokens []config.BitbucketToken `yaml:"bitbucket_tokens,omitempty"`
	// BitbucketAPIRoots are the Bitbucket API roots the owner allow-lists
	// (D474), for an installation that sends its Bitbucket token to a root of
	// its own rather than to Bitbucket's: a cloud run refuses any
	// FUGARO_BITBUCKET_API_URL outside this list (projectpolicy's
	// bitbucket_api_roots, which `fugaro project policy publish` copies this
	// into — the run reads the node, so this file is where the owner writes
	// it). Only the owner sets it, here, never in fugaro.yaml, and the shared
	// config never carries it: whoever can write the runs bucket must not be
	// able to widen where a credential is sent.
	//
	// It is a copy and not a derivation, and it is held to the node's rule
	// alone (projectpolicy.ValidBitbucketAPIRoots): an https root that reaches
	// one host, without a query, a fragment or userinfo. There is no second
	// copy of that rule here on purpose — a root that the node would refuse is
	// refused by the publish that builds the node, before anything is written,
	// with a sentence naming the entry.
	BitbucketAPIRoots []string `yaml:"bitbucket_api_roots,omitempty"`
	// CloneURLs are the URLs the project's repositories clone from, keyed by
	// the canonical repository name (projectpolicy's clone_urls, which
	// `fugaro project policy publish` copies this into — the runner computes a
	// project job's clone URL from the node, so this file is where the owner
	// writes it). Only the owner sets it, here or in the published node, and
	// the shared config never carries it: a launcher who could write it into
	// the runs bucket's shared file would be choosing where every teammate's
	// runs clone from.
	//
	// It is a copy and not a derivation, and it is held to the node's rule
	// alone (projectpolicy.ValidCloneURLs): an https URL without credentials
	// that names exactly this repository on its own provider's host. There is
	// no second copy of that rule here on purpose — an entry the node would
	// refuse is refused by the publish that builds the node, before anything is
	// written, with a sentence naming the entry, and by `fugaro project
	// clone-url` where it is typed.
	//
	// A map and not a pointer, like ImageMap: nil is "this file states
	// nothing", which keeps the node's block (CloneURLsEffective), and a
	// written block with no entry in it is a statement of its own — the
	// project gives no repository a URL, which is how a published block is
	// taken away on purpose.
	CloneURLs map[string]string `yaml:"clone_urls,omitempty"`
	// MobileAllow is the DECLARED mobile allowlist (docs/mobile-auth, D231):
	// the people and domains this project admits from a phone, each with the
	// uid its device node is keyed by and the role it grants. It is the seed
	// `fugaro project policy publish` writes into config/admin/devices and the
	// record of what that node carries, and the node is what the deployed rules
	// read: an entry declared here and not on the node admits nobody, because a
	// publish seeds a project whose device node is not there yet and never
	// re-adds what `fugaro pair revoke` removed.
	//
	// Only the owner sets it, here or in the published node, and that is the
	// security half of the block rather than its convenience: the role it names
	// is an authority over every run's messages and spending, and every other
	// store is one a run or a teammate can write — a repository's own
	// fugaro.yaml travels with the checkout a run is handed, so a declaration
	// there would be a way for a pull request to add an admin, and the shared
	// config in the runs bucket is writable by any launcher, so Shared drops
	// the block and internal/cli's ParseShared refuses the key.
	//
	// A slice and not a pointer, like bitbucket_tokens: nil is "this file
	// declares nothing", and an empty written block declares nothing either,
	// because a declaration is a list of people rather than a switch with an
	// empty state of its own.
	MobileAllow []mobileauth.Declared `yaml:"mobile_allow,omitempty"`
	// ExcludeRepos keeps repositories out of a bulk `repos add`: allow_repos-style
	// patterns, or bitbucket/<ws>/@<KEY>/* for a project. It is read at the listing only.
	ExcludeRepos []string `yaml:"exclude_repos,omitempty"`
	// ExcludeProjectUUIDs is written by `repos add`: the UUID of the project a
	// project-form entry named, so a renamed key still excludes it.
	ExcludeProjectUUIDs map[string]string `yaml:"exclude_project_uuids,omitempty"`
	// VerifierAccounts are the identities that may ask the installation's
	// credentials service whether a verdict's signature is its own (C3.9g3,
	// D1068, D1075): the coordinator's own account once it exists, and the
	// owner's for a manual check. Each entry is a bare address — the `email`
	// claim a Google ID token carries — and never the user:/serviceAccount:
	// member spelling the launcher and operator lists are written with, which
	// is what the shape check below refuses.
	//
	// A pointer, not a slice: the empty list is a value, and omitempty would
	// turn the owner's clear into a file that says nothing about the list.
	// It travels to the policy node, the way bitbucket_api_roots does, for the
	// same reason: the runs bucket is writable by any launcher, and one who
	// could write this list could admit its own address to the verify route —
	// so Shared nils it and ParseShared refuses the key, and the node,
	// owner-written with the runner failing closed on it, is where it belongs,
	// never in fugaro.yaml.
	VerifierAccounts *[]string `yaml:"verifier_accounts,omitempty"`
	// ImageCatalog is the project's image catalog (D1140): the named images
	// the project's jobs are built from, each a Dockerfile definition or a
	// reference to a prebuilt image, and the one a repository names with
	// image: or the tags it needs. It is the owner's policy, written here and
	// never in fugaro.yaml, and `fugaro update`'s policy stage copies it into
	// the published policy node, where the runner reads it — the node is
	// written only by the owner and the runner fails closed on it, while the
	// shared config in the runs bucket is writable by any launcher, so a
	// catalog there would let a launcher choose the image every teammate's
	// runs execute in. Shared nils it and ParseShared refuses the key.
	//
	// It is a pointer because its emptiness is a statement: a written catalog
	// is published, and a written catalog with no entry is how a published one
	// is taken away on purpose (ImageCatalogEffective), while a config that
	// does not write the key at all is a machine whose file has nothing to say
	// about the catalog and must not empty the node's.
	ImageCatalog *config.Catalog `yaml:"image_catalog,omitempty"`
	// ImageMap is the project's repo-to-image map (D1906): the catalog entry
	// each of the project's repositories runs, keyed by the repository's
	// canonical name. It is written here — by `fugaro image map set`, which is
	// the map's own command, and never by hand in fugaro.yaml — and
	// `fugaro update`'s policy stage publishes it into the policy node, where
	// the runner reads it. It travels the catalog's way and for its reason: the
	// map decides which image a job executes, so a launcher who could write it
	// into the runs bucket's shared config would be choosing what code every
	// teammate's runs run. Shared nils it and ParseShared refuses the key.
	//
	// A nil map is a file that says nothing about the map, which keeps the
	// node's (ImageMapEffective); a written map with no entry is how a
	// published one is taken away on purpose.
	ImageMap map[string]string `yaml:"image_map,omitempty"`
	// RepoImages is the project's repository-to-image map in the form L11 gives
	// it (D3370, D3371): the catalog entry each of the project's repositories
	// runs, keyed by provider/owner/name rather than by a bare repository name,
	// so one name at two providers is two entries and a repository is mapped
	// once. It is the successor of ImageMap above, which stays beside it while
	// `fugaro update` migrates a project's map from the old keys to these
	// (D3372). It travels the catalog's way and for its reason: the map decides
	// which image a job executes, so a launcher who could write it into the
	// runs bucket's shared config would be choosing what code every teammate's
	// runs run. Shared nils it.
	//
	// A nil map is a file that says nothing about the map, which keeps the
	// node's (RepoImagesEffective); a written map with no entry is how a
	// published one is taken away on purpose.
	RepoImages map[string]string `yaml:"repo_images,omitempty"`
	// WorkflowImages is the project's workflow-to-image map (IM7, F29): the
	// catalog entry each of a repository's workflows runs, keyed by
	// "<provider>/<owner>/<name>/<workflow>". `fugaro update` records a
	// workflow's entry here as it migrates the workflow's image definition
	// into the catalog, and the profile-job launcher is its only reader —
	// repo_images answers for a whole repository and stays what a release N
	// launch resolves its image from. It travels the catalog's way and for its
	// reason: a map that names the image a workflow's jobs run decides what
	// code they execute, so a launcher who could write it into the runs
	// bucket's shared config would be choosing it for every teammate. Shared
	// nils it.
	//
	// It is merged into the published map and never replaces it: a publish sets
	// this file's entries and keeps the ones other machines published
	// (WorkflowImagesEffective). A line deleted from the file is removed from
	// the published map too, judged against project_config_generation; a written
	// map with no entry takes the published one away on purpose.
	WorkflowImages map[string]string `yaml:"workflow_images,omitempty"`
	// BakeRepos is whether a repository is baked into the image its job runs
	// (D1901), the setup wizard's question, answered yes when it is asked with
	// nothing else. It is the owner's policy like the map above and reaches a
	// run the same way (the policy node), so Shared nils it and ParseShared
	// refuses the key: a launcher who could turn baking off for everyone would
	// be deciding that every teammate's jobs clone.
	//
	// It is a pointer because absent is yes: an absent key and a written true
	// are one statement, and only a written false has anything to say
	// (BakeReposEffective).
	BakeRepos *bool `yaml:"bake_repos,omitempty"`
	// Triage is whether a review round's findings are judged by the triage
	// stage at all (D1854, D1851): the stage weighs the findings the table
	// would have blocked (D1848), so turning it off is the looser direction and
	// the key here is the switch's second home beside a repository's own
	// fugaro.yaml `agent.triage`. This key is the owner's answer for the whole
	// project — the one a repository may not turn back on — and `fugaro update`'s
	// policy stage publishes it into the published policy node, where the runner
	// reads it. It travels the bake switch's way and for the floor's reason: the
	// judgement decides which findings hold a pull request back, so a launcher
	// who could write the switch into the runs bucket's shared file would be
	// waving every teammate's runs past a finding the owner meant to block.
	// Shared nils it and ParseShared refuses the key.
	//
	// A repository may turn the stage off for itself (config.Agent.Triage, read
	// from the base branch) and may never turn it back on under a node that
	// turned it off: the two answers merge tighter-only (policy.Merge), so off
	// stands wherever it is written and on is the state of saying nothing.
	//
	// An absent key is a machine whose file has nothing to say about the stage
	// and must not turn it back on for the project (TriageEffective); a written
	// false is the switch.
	Triage *bool `yaml:"triage,omitempty"`
	// ReviewAgainstTask is whether every review stage checks a pull request
	// against the task it was written for (R7 of docs/review-against-task/),
	// the owner's answer for the whole project beside a repository's own
	// fugaro.yaml `agent.review_against_task`. It travels the triage switch's
	// way for the same reason: the check is what holds a pull request back to
	// the work it was asked for, so a launcher who could write the switch into
	// the runs bucket's shared file would be letting every teammate's runs be
	// reviewed against nothing. Shared nils it and ParseShared refuses the key.
	//
	// The two answers meet the other way round from triage's (D2935): the
	// repository's own true turns the check back on under a node that turned it
	// off, because on is the stricter value (policy.Merge). Here the file is
	// the owner's own statement and the only thing that moves it is his own
	// edit, so a written true or a written false both win over the node
	// (ReviewAgainstTaskEffective).
	//
	// An absent key is a machine whose file has nothing to say about the check
	// and must not turn it back on for the project (ReviewAgainstTaskEffective);
	// a written false is the switch.
	ReviewAgainstTask *bool `yaml:"review_against_task,omitempty"`
	// PersonalWorkspaceTokens is whether the personal half of a workspace's
	// credentials is on for this member (R9 of docs/workspace-credentials/, WC6,
	// D2972): true lets the workspace's service serve this project's people the
	// Claude token each of them stored at the workspace, ahead of the shared
	// entries a run is admitted to, and false turns it off. It travels the
	// triage switch's way and for the floor's reason: the switch decides whether
	// a person's own subscription is drawn on instead of the workspace's shared
	// and paid ones, so a launcher who could write it into the runs bucket's
	// shared file would be moving every teammate of the project onto a spend the
	// owner's own statement is about. Shared nils it and ParseShared refuses the
	// key.
	//
	// It is the local key the published node is written FROM and not the home
	// the switch is read at: the workspace's service is the only enforcer and
	// reads the member's PUBLISHED policy and nothing on the member's disk
	// (U8, settled by C1). The member's admin sets it with `fugaro settings set`
	// — a boolean in the machine's own config is the generic path's, exactly as
	// triage's is — and the member's `fugaro update` carries it to the node.
	//
	// An absent key is OFF, and it is a pointer rather than a bool for the
	// triage switch's reason: absent and false are one statement to every reader
	// (projectpolicy.PersonalWorkspaceTokensOn reads an absent member as off), so
	// only a written true has anything to say and the publisher omits the member
	// when the answer is nil.
	PersonalWorkspaceTokens *bool `yaml:"personal_workspace_tokens,omitempty"`
	// Orchestrator is the owner's block of the orchestrator daemon's own
	// guardrails (D1239, D1234): how many runs it may have running at once, how
	// many it launches in one batch, the rate it may spawn at, and the model
	// each class of its decisions runs on. It travels to the policy node the
	// way the catalog and the verifier list do — `fugaro project policy
	// publish` copies it there (OrchestratorEffective), which is where the
	// daemon reads it, and the node is written only by the owner while the
	// runner fails closed on it — and it lives here rather than in fugaro.yaml
	// for their reason too: the shared config in the runs bucket is writable by
	// any launcher, and one who could write the running cap or the per-minute
	// rate could turn the project's own guardrail into a spawn loop against the
	// installation's bill. Shared nils it and ParseShared refuses the key.
	//
	// The block is a ceiling and never a floor: policy.Merge only tightens, so
	// this file's own figure and the node's are compared and the stricter one
	// stands — a person may lower a cap and never raise one, and may not lift
	// the project's caps at all. The security-sensitive class of decision is
	// floored at opus in every layer, and a model outside the vocabulary is
	// refused where the block is written: policy.ValidOrchestrator is the one
	// rule, called here and by projectpolicy's decoder.
	//
	// It is a pointer for the catalog's reason: the two halves must be told
	// apart. "This file says nothing about the block" keeps the node's, and
	// "this file writes a block that sets no key" is the same statement
	// (SetsNothing) — there is no spelling that empties a node's guardrails
	// from here, because a guardrail is not the writer's to remove.
	Orchestrator *policy.Orchestrator `yaml:"orchestrator,omitempty"`
	// OrchestratorDaemon is whether this machine's orchestrator daemon drives
	// this project: the opt-in `fugaro orchestrator run --all` reads. One login
	// unit serves every project that opts in, so adding or removing a project
	// changes no unit — a project whose config does not carry this key (or
	// carries it false) is skipped, and a machine with three project configs
	// runs one daemon that serves the ones that opted in rather than a daemon
	// per project. `fugaro setup` and `fugaro update` write it for the project
	// they converge, so a project set up on this machine is served with nothing
	// else typed.
	//
	// It is local-only: which projects this machine's daemon drives is a fact
	// about this machine and not about the project, so Shared drops it and
	// ParseShared refuses the key.
	OrchestratorDaemon bool `yaml:"orchestrator_daemon,omitempty"`
	// Profiles are the project's job profiles (design
	// docs/project-centric/spec.md §4.1), by name: what a Cloud Run job is
	// deployed as, and what a repository's workflow selects with job_profile.
	// They are the owner's to write, here, never in fugaro.yaml, and
	// `fugaro project policy publish` copies them into the policy node, where
	// the runner reads the one a workflow selected (refusing the run when the
	// policy does not define it). The profile a workflow that names none runs
	// on is config.DefaultJobProfile ("standard"), and a policy that carries
	// profiles must define it (projectpolicy.validProfiles).
	//
	// The document is config.JobProfile — one declaration, shared with the
	// policy node — so a key this file sets cannot be a key the node drops.
	// Only the names are checked here; what a profile holds (its provider,
	// resources, timeout, secrets and admission list) is checked where it is
	// used and published, and by the package that owns those rules.
	Profiles map[string]config.JobProfile `yaml:"profiles,omitempty"`
	// Watch tunes fugaro watch.
	Watch *Watch `yaml:"watch,omitempty"`
	// Mailbox is what `fugaro mailbox` reads out of this project's config
	// (mobile P4.1, T2). The pairing key itself is never here: the config
	// holds the NAME of the OS keychain item the key lives at, which is not a
	// secret and may be printed (M5, D113b — "the settings hold the item's
	// name only").
	Mailbox *Mailbox `yaml:"mailbox,omitempty"`
	// Issues is the issues block: the thresholds the terminal Issues section's
	// nudge firms up at (T-IS15 of docs/troubleshoot-issue/, F14). It is one
	// machine's own setting and is never published (Shared drops it): the
	// section is printed on a terminal, after the digest's own output, and the
	// committed report carries no part of it, so a published threshold is a
	// figure no other machine acts on.
	Issues *Issues `yaml:"issues,omitempty"`
	// Escalation is the outer loop's ladder as this machine states it: the
	// thresholds, the model grades its rungs run at and the switches that
	// decide whether the daemon acts on a stalled item at all
	// (docs/outer-loop-escalation, E3). It is local-only for Issues' reason
	// and one of its own: a threshold is authority rather than preference, so
	// the block is refused by name in a repository's file and in the project
	// layer, and Shared drops it — a launcher who could write the shared file
	// would be choosing when every teammate's runs merge (D2032, G3).
	Escalation *Escalation `yaml:"escalation,omitempty"`
	// CredentialsService is the installation's credentials service
	// (docs/credentials-service, D146/D147), or nil on an installation whose
	// `fugaro update` could not deploy one — no Firebase backend for the
	// service to read, or no repository job for it to admit
	// (credentials-service/default-on.md). It is what `fugaro run` reads to
	// put the service's URL on the job's environment, which is the one fact the
	// runner's cascade upstream and the keyless GitHub path are built on
	// (internal/runner/gateway.go's credentialsServiceURLEnv,
	// internal/gitprov/providers). An installation without the block launches
	// byte for byte the job it launched before this field existed.
	//
	// It is written from the INSTALLATION's own record — the installation
	// root's outputs, which the credentials stage fills and the module's
	// output carries — and never hand-set: the URL is Cloud Run's own, carries
	// the project NUMBER, and cannot be derived offline. The init run that
	// turns the service on writes it (init_credentials.go's stage, through
	// initRun.writeConfig), and so does every installation run after it
	// (writeConfig reads outs.CredentialsService), so an installation that
	// opted in on an older Fugaro gets the block the next time `fugaro update`
	// converges it.
	//
	// It is PUBLISHED (Shared keeps it, MergeShared keeps the published one
	// when a machine's own config has none), for the reason batch: is: it is
	// the installation's fact and not one machine's, and the machine that runs
	// a launch is often not the machine that opted in. A local-only key would
	// be the ledger item of PR #903: a teammate's config, written by `fugaro
	// setup` or carried by `fugaro update`, never learns it, and their launches
	// would go out without the variable while the installation has the service
	// on.
	CredentialsService *CredentialsService `yaml:"credentials_service,omitempty"`
	// Intake is the installation's own secrets intake, the service a person's
	// token and value are sent to (docs/intake-standalone, D3770). It is nil on
	// an installation whose `fugaro update` deployed no intake, which is every
	// installation before this release.
	//
	// It is written from the INSTALLATION's own record — the installation root's
	// `intake` output — and never hand-set, like the credentials service block
	// beside it. It is published to the operator-only project document
	// (D4484), and NEVER to the legacy shared file a launcher can write: the
	// intake's address is where a person's token goes, so a launcher who could
	// write it there could name a host of its own and collect the token, which
	// is replayable at the real intake for about an hour (SECURITY.md, F7, F9).
	// Shared drops it and internal/cli's ParseShared refuses the key besides.
	Intake *IntakeService `yaml:"intake,omitempty"`
	// SecretRotationDays is how often the operator means the installation's
	// stored credentials to be rotated, in days (plan B1.9, D503c): doctor's
	// secret-rotation-age check warns once a container's newest enabled
	// version is older than this. Zero, or absent, is no period at all —
	// doctor then says nothing, because the operator has not said how often
	// these are meant to change, and no Secret Manager call is made on their
	// behalf.
	//
	// Operator-only, like update_check: it is one person's reminder about
	// credentials only they can rotate, and a launcher writing it into the
	// runs bucket would be choosing when everyone else is told their
	// installation is overdue.
	SecretRotationDays int `yaml:"secret_rotation_days,omitempty"`
	// SecretExpires is the expiry date the operator recorded per secret name
	// (plan B1.9, D503c), as YYYY-MM-DD (SecretExpiryLayout): doctor warns
	// when a named secret's date is near or past. It exists because nothing
	// Fugaro can read tells it when a stored credential expires — Bitbucket
	// shows an access token's expiry in its UI and its API does not expose it
	// (U3, F19) — so the operator's own record is the only source there is,
	// and the key is the secret's logical name (the label a container
	// carries), not a container ID.
	//
	// Operator-only, for SecretRotationDays' reason.
	SecretExpires map[string]string `yaml:"secret_expires,omitempty"`
	// UpdateCheck turns off the daily check for a newer fugaro release and
	// its one-line stderr nag (FUGARO_NO_UPDATE_CHECK=1 does the same;
	// `fugaro doctor`'s own cli-version check ignores both); nil or true
	// leaves it on. Operator-only, like claude_accounts: never published to
	// the runs bucket (Shared).
	UpdateCheck *bool  `yaml:"update_check,omitempty"`
	User        string `yaml:"user,omitempty"`
	// CommitName and CommitEmail are the name and address a run's commits are
	// authored by when the repository opted in (git.author: launcher, D604,
	// D606): the launcher's own identity, which `fugaro run` reads from here
	// and writes into the task (internal/task's Spec.Author, A2a), and which
	// A3's stamp environment then writes into the agent's git environment.
	//
	// CommitEmail is deliberately not free-form (D649): the launcher accepts
	// it only when it is the launcher's own recorded identity or a forge
	// noreply address, so one person cannot write a colleague's address into a
	// history the forge links to that colleague's account. CommitName is the
	// display half of the same claim and has no such rule beyond the shape a
	// commit's own header holds (task.AuthorProblem).
	//
	// Neither is published (Shared blanks both, like user:): they are one
	// machine's person, not the installation's fact, and a launcher who could
	// write them into the runs bucket could choose whose name every teammate's
	// commits carry.
	CommitName  string `yaml:"commit_name,omitempty"`
	CommitEmail string `yaml:"commit_email,omitempty"`
	MaxParallel int    `yaml:"max_parallel"`
	// LocalRuns is this machine's own, never published (D4524).
	LocalRuns LocalRuns `yaml:"local_runs,omitempty"`
	Endpoints Endpoints `yaml:"endpoints,omitempty"`
	// BaseBranch is the project's default base branch: the one repositories
	// of this installation run against when neither their own committed
	// fugaro.yaml nor their repos.<r>.base_branch entry names one (the
	// precedence is config.EffectiveBaseBranch). It is the same word a repo's
	// entry uses, one level up — a project that uses master everywhere sets
	// it once here, and a repository that differs overrides it in its own
	// file. The owner's, and the only one of the three sites that is
	// published: `fugaro project policy publish` copies it into the policy
	// node, which is where the runner reads it, while the value itself never
	// travels in the shared config a launcher can write (Shared drops it,
	// like each repo's).
	BaseBranch string `yaml:"base_branch,omitempty"`
	// Followup is the project's own follow-up trust: the account IDs whose PR
	// comments a follow-up acts on and whether a follow-up may run on a public
	// repository. It is the owner's block, and one list serves every repository
	// of the installation: `fugaro project policy publish` copies it into the
	// policy node, where the runner reads it, and a repository's own
	// `fugaro.yaml` on the base branch wins whole when it writes the key (R1,
	// R5). It is never in the shared config a launcher can write (Shared drops
	// it, as it drops base_branch), and only the owner's own settings write it
	// here (R3). A nil block is a file that says nothing: a publish keeps the
	// node's value, and `followup: {}` is how the owner clears it (R13).
	Followup *config.Followup `yaml:"followup,omitempty"`
	// ReviewFloor is the owner's review-level floor (D722, G1): per rigor
	// mode, the levels a run of that mode must run, whatever a lower layer
	// asks for. It travels the way BaseBranch does, and the reason is the
	// same one: `fugaro project policy publish` copies it into the policy
	// node, which only the owner writes and the runner fails closed on, and
	// the value itself never enters the shared config a launcher can write
	// (Shared drops it, and the publisher refuses the key). A floor a
	// launcher could write — in the published shared config, in the project
	// layer or in the task (docs/bucket-iam/spec.md §10 L1, L2) — would be
	// that launcher deciding how much review it gets, which is the one thing
	// the floor exists to prevent.
	//
	// A mode that is not one of rigor's, a level outside l1/l2/l3, and a
	// repeated level are refused at load (validate), never dropped: a
	// misspelt floor is a run that reviews less than the owner asked for.
	//
	// A publish keeps the node's floor when this file sets none (see
	// internal/cli's buildProjectPolicy): a floor is the one value a publish
	// must not lower by accident, so silence about it is not a request to
	// remove it. Taking a published floor away on purpose is therefore a
	// written empty object — `review_floor: {}` — and not an absent key. The
	// two spellings are told apart here (a written empty object is a non-nil
	// empty map, an absent key a nil one) and mean the same floor, none.
	ReviewFloor map[string][]string `yaml:"review_floor,omitempty"`
	// Binaries is the owner's grant of the paths a run may add a binary at,
	// and the cap it is held to (D981–D983; binary-allow-rule, plan task
	// AR1): `binaries.allow` is a list of doublestar path globs relative to
	// the repository root, and `binaries.max_bytes` the size an admitted one
	// must not exceed, 2 MiB unless the project lowers it.
	//
	// It travels the way ReviewFloor does, and the reason is the same one:
	// `fugaro project policy publish` copies it into the policy node, which
	// only the owner writes and the runner fails closed on, and the block
	// never enters the shared config a launcher can write (Shared drops it,
	// and ParseShared refuses the key besides). The rule this key states is
	// about the bytes a run's own agent may add, so a file the subject of the
	// rule can write must not carry it: a repository's committed `fugaro.yaml`
	// has no such key at all (D986) — the run's own agent writes that file —
	// and this one is the installation's own config, which no launcher can
	// reach.
	//
	// It is projectpolicy's type, the way Orchestrator is policy's, because
	// the file's key and the node's member are one block: a person reading the
	// published node reads the key they wrote, and the pattern rule cannot be
	// applied one way to a file and another to the node
	// (projectpolicy.ValidBinariesAllow is called here and by that package's
	// decode of the node).
	//
	// A publish keeps the node's block when this file states none, and a
	// written empty block takes it away (BinariesEffective, D987): silence is
	// not a request to remove an admission the owner published — a second
	// machine whose config predates the key, or an owner who declined to set
	// one, would otherwise widen the project's own rule by omission — while
	// taking it away on purpose is written, and the strictest spelling of it
	// is `binaries: {allow: []}`. The database keeps no member for an empty
	// list, so what the written-empty spelling publishes is a node with no
	// block at all: the same node a project that never set one has, and one
	// that admits nothing either way.
	Binaries *projectpolicy.Binaries `yaml:"binaries,omitempty"`
	// ReportsCommit is the project's designated repository for committed
	// reports and the folder inside it (D2750, D2751; periodic-reviews R14):
	// `reports_commit.repo` names the ONE repository a report run may open its
	// pull request in, and `reports_commit.dir` the folder inside it, the
	// mirror folder (projectpolicy.DefaultReportsCommitDir) unless the
	// owner says otherwise.
	//
	// It travels the way Binaries does, and for a sharper reason: the member
	// decides where every report of the project is committed, so no file the
	// subject of the rule can write may carry it. A repository's committed
	// `fugaro.yaml` has no such key at all (the run's own agent writes that
	// file, and a key there would let a prompt-injected agent designate the
	// repository its own reports are committed to), the launcher-writable
	// project layer refuses it by name, the runs bucket's shared config refuses
	// it (Shared drops it and ParseShared refuses the key besides), and
	// `fugaro settings set` does not carry it — this file is the one store, and
	// the publish is what puts it on the node the runs read.
	//
	// It is projectpolicy's type, the way Binaries is, because the file's key
	// and the node's member are one block: the rule cannot be applied one way
	// to a file and another to the node (projectpolicy.ValidReportsCommit is
	// called here and by that package's decode of the node).
	//
	// A publish keeps the node's designation when this file states none, and a
	// written empty block takes it away (ReportsCommitEffective, D987):
	// silence is not a request to remove a designation the owner published — a
	// second machine whose config predates the key, or an owner who declined to
	// set one, would otherwise stop the project's reports from being committed
	// at all — while taking it away on purpose is written, and the spelling of
	// it is a block that names nothing: `reports_commit: {}`, or the same block
	// with its members written empty (`repo: ""`), which is the same statement
	// in another spelling. That written-empty block is the one spelling
	// this file accepts and the node does not: the node's own read refuses a
	// block with no repo (ValidReportsCommit), and the publisher writes no
	// member for this one, so what it leaves is the node a project that never
	// designated a repository has.
	ReportsCommit *projectpolicy.ReportsCommit `yaml:"reports_commit,omitempty"`
	// ConfigMirror is where the project's config is mirrored (D4098): published
	// into the node like ReportsCommit, kept when this file says nothing and
	// removed by a written empty block.
	ConfigMirror *projectpolicy.ConfigMirror `yaml:"config_mirror,omitempty"`
	Repos        map[string]Repo             `yaml:"repos"`
	// Workspace is the membership: the name of the workspace this project
	// belongs to, and nothing else (D1291, docs/workspaces/spec.md §2). It is
	// a scalar and not a list, because a project is in at most one workspace —
	// the cap and the credential pool both need a unique owner for a project,
	// and "which of N workspaces' headroom applies" has no answer a reader can
	// act on — so the loader refuses a list where it holds a name.
	//
	// A project with no key is a member of nothing, which is the state of
	// every installation today. It is local-only: a launcher who could write
	// this key into the runs bucket's shared file would be choosing which
	// workspace reaches this project's runs, so Shared drops it and
	// ParseShared refuses the key besides.
	Workspace string `yaml:"workspace,omitempty"`
	// WorkspacePin is the member's own record of which workspace it trusts
	// and which identity acts for it there: the workspace's Firebase project
	// id, the issuer the member's exchange requires, the assertion-signing key
	// it verifies a member-bound assertion against, the workspace service
	// account its own `fugaro update` binds the read-only database grant to, and
	// — when it takes one — the address of the workspace's credentials service.
	//
	// It is the member's value and never the workspace's. The record a
	// workspace publishes names no key, no issuer and no service account
	// (spec.md §2), because a record that could supply one would aim every
	// member's exchange and every member's database grant at a party of its
	// choosing — the one direction the spec's rule 1 does not survive. It is
	// local-only for Workspace's reason and a sharper one: a launcher who
	// could write this key could aim the member's exchange.
	//
	// The four values are written together by `fugaro workspace add` and
	// validated together (validateWorkspace), and the fifth — the workspace's
	// service address — is optional beside them: a pin whose issuer is not
	// exactly WorkspaceIssuer(firebase_project) is refused at the load,
	// because the signature is verified against Google's one global set of
	// Firebase signing keys (internal/credsvc's GoogleKeysURL), so the pair
	// aud/iss is the whole of what tells one project's tokens from another's.
	WorkspacePin WorkspacePin `yaml:"workspace_pin,omitempty"`
	// WorkspaceMembers is the workspace owner's own member table, written in
	// the config of the workspace's own project: one entry per member, keyed
	// by the member's Fugaro project name. It is where `fugaro workspace
	// member add` records how the workspace reaches a member — the member's
	// job service accounts, its Firebase project id and `fp`, and its exchange
	// URL, which is the whole of what the workspace's credentials service
	// needs to resolve a caller (spec.md §5) — and it is not the member's
	// database URL, which is derived from the Firebase project the verified
	// `iss` names so that an owner cannot pair one member's accounts with
	// another's database. There is no runs bucket either: O1's answer dropped
	// the bucket grant, and nothing derives it.
	//
	// A pointer, so the key's presence is a fact of its own: `workspace_members: {}`
	// is a workspace whose owner has declared no member yet — a state
	// `fugaro workspace show` reports and W2's publish refuses — while an
	// absent key is a config that declares no workspace at all.
	WorkspaceMembers *map[string]WorkspaceMember `yaml:"workspace_members,omitempty"`
	// WorkspaceCap is the workspace's own spend ceiling: what the workspace's
	// own credentials pay for and nothing else (D1300). It is not a member's
	// cap, and no member's own cap is widened by it. A pointer for
	// WorkspaceMembers' reason: the block's presence is the claim that there
	// is a ceiling, so a block that is written states its amount.
	WorkspaceCap *WorkspaceCap `yaml:"workspace_cap,omitempty"`
	// WorkspaceShared is the workspace owner's own list of the credentials the
	// workspace offers its members, keyed by the credential's name as the
	// workspace's bundle holds it. It is where `fugaro workspace share` and
	// `fugaro workspace unshare` write, and it is the owner's declaration and
	// never a member's: a member's runs read the route record its own config
	// publishes, so a member holding this key would be naming credentials it
	// does not hold.
	//
	// It is local-only for Workspace's reason, and by the same rule the value
	// a member may be served is the intersection of this list with the member's
	// own policy (D1298): a name here is permission to serve, never an
	// instruction to a member's runs.
	WorkspaceShared *map[string]WorkspaceShared `yaml:"workspace_shared,omitempty"`
	// notes are warnings added after parsing (AddWarning), such as a
	// published shared config's dropped legacy base_images entries.
	notes []string
	// retiredEscalation: the file wrote escalation.r2_coder, merge_judge or a
	// mode's r2_coder, folded away before the decode (foldRetiredEscalation).
	retiredEscalation bool
	// retiredGrades is the retired model_grades block (docs/grade-engines,
	// D4577), folded away before the decode and written back by Marshal, so a
	// write of this file keeps it until fugaro update turns it into engines and
	// removes it. Nothing reads its value.
	retiredGrades *yaml.Node
	// filled and layerProvider are what FillRepoDefaults put into Repos, which
	// Marshal leaves out again. A config never filled is written in full.
	filled        bool
	layerProvider string
	// effortHold is why a publish of the node leaves this file's craft efforts
	// off it (SetEffortHold); effortHeld says the question was asked at all.
	effortHold string
	effortHeld bool
	// emptyPoolHold and emptyPoolHeld are the same pair for an empty pool.
	emptyPoolHold string
	emptyPoolHeld bool
	// workflowMapped is the workflow_images keys this run mapped itself, and
	// workflowGone the published ones it takes away with the value each was
	// judged at; no file carries either.
	workflowMapped map[string]bool
	workflowGone   map[string]string
	// removalHold is the engines_removed names a publish made from this value
	// leaves on the node (SetRemovalHold); no file carries it.
	removalHold map[string]bool
}

// SetRemovalHold records the listed engines a publish made from this value
// must not drop: the project file no longer removes them, or could not be asked.
func (c *Config) SetRemovalHold(names map[string]bool) { c.removalHold = names }

// RemovalHeld is whether SetRemovalHold named the engine.
func (c *Config) RemovalHeld(name string) bool { return c.removalHold[name] }

// SetEffortHold records, for the publishes made from this value, why the node
// does not yet take a craft effort ("" when it may).
func (c *Config) SetEffortHold(why string) { c.effortHold, c.effortHeld = why, true }

// EffortHold is the reason set by SetEffortHold, and whether one was set.
func (c *Config) EffortHold() (why string, decided bool) { return c.effortHold, c.effortHeld }

// SetEmptyPoolHold records, for the publishes made from this value, why the
// node does not yet take an empty pool ("" when it may).
func (c *Config) SetEmptyPoolHold(why string) { c.emptyPoolHold, c.emptyPoolHeld = why, true }

// EmptyPoolHold is the reason set by SetEmptyPoolHold, and whether one was set.
func (c *Config) EmptyPoolHold() (why string, decided bool) {
	return c.emptyPoolHold, c.emptyPoolHeld
}

// NodeRemovals is the explicit-unset record (D2607, F22), written in this
// file's `node_removals` key: the names this machine has taken out of the
// published policy node, per block. Silence in this file keeps the node's
// value — the preserve half of D2607's rule — so a removal that reached the
// node only by a name's disappearance from a block would never reach it at
// all, and a pool the owner deleted would go on being served. A name here is
// the removal the next publish makes; the record is cleared once the node no
// longer holds it (N4), and until then it is this file's own statement of what
// is gone.
//
// The three lists are the node's three named blocks: `pools` and
// `crafts` are its craft_pools and crafts members by the names a person reads
// (`fugaro accounts pool ls`, the four craft names), and `craft_credentials`
// is its craft_credentials. The node's `credentials` member is deliberately
// not one of them: on the node that member is the cascade, which has no names
// of its own, so it is never removed by name — a cascade without the fallback
// the owner dropped is a cascade written without it (F23).
type NodeRemovals struct {
	// Pools are the pool names taken out of the node.
	Pools []string `yaml:"pools,omitempty"`
	// Crafts are the craft names taken out of the node. A craft is one of
	// config.CraftNames, so this list names crafts that exist rather than names
	// no block holds.
	Crafts []string `yaml:"crafts,omitempty"`
	// CraftCredentials are the credential names taken out of the node.
	CraftCredentials []string `yaml:"craft_credentials,omitempty"`
}

// IsZero reports whether the record names nothing removed, which is the state
// of the record with nothing left to reconcile: a record that is there and
// empty and a key that is absent are one statement — no removals — so the
// writer that keeps this key up to date drops it rather than writing an empty
// block.
func (r NodeRemovals) IsZero() bool {
	return len(r.Pools) == 0 && len(r.Crafts) == 0 && len(r.CraftCredentials) == 0
}

// WorkspacePin is one member's pin: what its own config records about the
// workspace it joined, and the whole of what its exchange trusts. Every value
// is the member's own, written by `fugaro workspace add` and read by W4 (the
// exchange), W5 (the admission) and W7 (the grant), and no code path reads one
// of them from the workspace's record — which carries none of them.
//
// The four values are all required together: a pin missing one is refused at
// the load rather than read as a member that trusts less, because a member that
// verified no signature, or bound its grant to no account, would be a member
// whose admission depends on which half happens to be absent.
//
// ServiceAddress is the fifth field and the one exception to that rule: it is
// optional, because a pin without it is a member whose runs take no workspace
// credential and an existing pin therefore converges with no edit at all
// (R3).
type WorkspacePin struct {
	// FirebaseProject is the workspace's Firebase project id, which the
	// token's `aud` must be.
	FirebaseProject string `yaml:"firebase_project"`
	// Issuer is the issuer the member's exchange requires, and it must be
	// exactly WorkspaceIssuer(FirebaseProject).
	Issuer string `yaml:"issuer"`
	// AssertionKey is the key the member verifies a member-bound assertion
	// against. The workspace's record names no key, so a workspace cannot
	// move a member's trust by publishing a different one.
	AssertionKey string `yaml:"assertion_key"`
	// ServiceAccount is the workspace service account the member's own
	// `fugaro update` binds its read-only database grant to.
	ServiceAccount string `yaml:"service_account"`
	// ServiceAddress is the address of the workspace's credentials service:
	// where this member's runs call it for a credential the workspace holds
	// and the project does not (R3). It is empty for a member that takes no
	// workspace credential, which is the state of every pin written before
	// this field existed and the reading that lets such a pin converge
	// untouched.
	//
	// It is the member's own value and never the workspace's: a workspace
	// that could move the address a member calls would be aiming that
	// member's calls, and the run's gateway sends its own identity token
	// there. The member's own `fugaro update` copies it into the route record
	// its runs read at bootstrap (R4); nothing is ever read back from the
	// workspace's own publication.
	ServiceAddress string `yaml:"service_address,omitempty"`
}

// IsZero reports whether the pin is the absent one, which is the state of
// every config that names no workspace.
func (p WorkspacePin) IsZero() bool { return p == WorkspacePin{} }

// WorkspaceMember is one member of a workspace, as the workspace owner
// declares it: how the workspace's own service reaches that member. It is the
// owner's declaration and never the member's, and every value in it is one the
// owner writes by hand (`fugaro workspace project add`).
type WorkspaceMember struct {
	// Repos are the repositories this member contributes to the workspace, as
	// `owner/repo`. Empty for a member that contributes none.
	Repos []string `yaml:"repos,omitempty"`
	// JobAccounts are the member's job service accounts, each with the
	// concrete repositories it is a job of. The account is the identity the
	// workspace's service resolves a caller by; the repositories are what
	// holds the run's verified slug to that account, and they are concrete
	// `owner/repo` names and never a pattern: a pattern is a promise about
	// what the account may be a job of, and the workspace's service compares
	// slugs (R6, D2992, F42).
	//
	// One account carries one repository for a repository's own job, and
	// several for a shared project job, which serves exactly the repositories
	// its profile admits. An entry with no repository is the one
	// foldLegacyMemberAccounts writes for a version-2 file, which named the
	// member's accounts and never their jobs, and the load reads it rather
	// than refusing it: the fold produces it, and a refusal would leave every
	// command in that project — `fugaro update` among them — unable to read
	// the file the release behind wrote. What the entry means is the narrow
	// reading and never a widening: the service holds a run's verified slug to
	// this list, so an account with none is served nothing. `fugaro workspace
	// member add` refuses to write one, and a published account has to carry
	// its repositories on the node's own row (R6, D2992, F42).
	JobAccounts []WorkspaceJobAccount `yaml:"job_service_accounts,omitempty"`
	// DatabaseRegion is the region the member's Realtime Database lives in,
	// and it is empty for a database in the project's default region. The
	// database is still the member's own — it is derived from the Firebase
	// project the verified `iss` names — and this says only where in that
	// project it lives, so an owner cannot pair one member's accounts with
	// another's database by writing one (R6, the workspaces design's O4).
	DatabaseRegion string `yaml:"database_region,omitempty"`
	// FirebaseProject is the member's Firebase project id, which the caller's
	// token is issued under.
	FirebaseProject string `yaml:"firebase_project,omitempty"`
	// FP is the member's Fugaro project name, which the token's `fp` claim
	// must be: the project the member's installation is, not its GCP project.
	FP string `yaml:"fp,omitempty"`
	// ExchangeURL is the member's exchange endpoint, where the workspace's
	// signer mints a member-bound assertion for.
	ExchangeURL string `yaml:"exchange_url,omitempty"`
}

// WorkspaceJobAccount is one job service account of a member and the
// repositories it is a job of. The two are one statement and are written
// together: an account without its repositories is a caller the workspace's
// service cannot hold a run's repository to, and a repository without its
// account is a slug no identity in the table claims.
type WorkspaceJobAccount struct {
	// Account is the job service account, by email: an IAM service account
	// address.
	Account string `yaml:"account"`
	// Repos are the concrete repositories this account is a job of, as
	// `owner/repo`, sorted and each once by the writer that publishes them.
	Repos []string `yaml:"repos,omitempty"`
}

// IsZero reports whether the entry declares nothing at all, which is the state
// validateWorkspace refuses and `fugaro workspace project rm` reads as "there is
// no entry to remove". It is one rule with two readers, so the loader and the
// command cannot come to different answers about an entry that is there and
// says nothing.
func (m WorkspaceMember) IsZero() bool {
	return len(m.Repos) == 0 && len(m.JobAccounts) == 0 && m.DatabaseRegion == "" && m.FirebaseProject == "" && m.FP == "" && m.ExchangeURL == ""
}

// The three kinds a shared entry may carry: the route record's own spelling
// (R4), and the whole of the set — the pool serves a model credential and the
// two forge credentials, and nothing else the bundle holds is offered to a
// member's run.
const (
	WorkspaceSharedModel     = "model"
	WorkspaceSharedBitbucket = "bitbucket"
	WorkspaceSharedGitHub    = "github"
)

// WorkspaceShared is one credential the workspace offers its members, as the
// owner's own config declares it: the entry under `workspace_shared`, keyed by
// the credential's name, which is the name the workspace's bundle holds it
// under and the name the workspace's service speaks.
//
// It is the owner's declaration about the workspace, like the member table
// beside it, and it is never a member's: a member reads nothing the workspace
// publishes, so the only copy of this list a member holds is the one the
// workspace's own config carries here.
//
// A model credential is offered by name; a forge credential — the Bitbucket
// token and the GitHub App key — is offered for the repositories it covers,
// because those routes are per repository and the workspace owner, not the
// member, is the side that knows what the token reaches.
type WorkspaceShared struct {
	// Kind is what the credential is for, spelled as the route record spells
	// it (R4), and it is derived rather than typed: `fugaro workspace share`
	// reads the credential's name out of the bundle's own key spelling
	// (credsvc.CredentialKey) and writes the kind that answers. A kind this
	// file does not know is refused rather than read as a model one, because
	// the kind is what decides whether Covers is required.
	Kind string `yaml:"kind"`
	// AllMembers offers the credential to every member of the workspace, the
	// ones that join later included (D2977). It is exclusive with Projects and
	// one of the two is written (contract C3's rule 5): an entry offered to the
	// members it names carries Projects and no AllMembers at all, and one
	// offered to every member carries AllMembers and no Projects. The reader
	// refuses a node that carries both rather than picking one, because a
	// reader that picked would be deciding who may be served a credential.
	//
	// An entry offered to every member is bounded by the workspace's ceiling
	// alone, which is why the workspace's own cap has to be stated before
	// `fugaro workspace share --all-members` writes one (D2977).
	AllMembers bool `yaml:"all_members,omitempty"`
	// Projects are the member projects this credential may be served to, as
	// project names. It is the workspace's own allow-list, and the effective
	// set is this list intersected with the member's own policy (D1298): a
	// member the list does not name is not served the credential whatever its
	// policy says.
	Projects []string `yaml:"projects,omitempty"`
	// Covers are the repositories the credential reaches, as `owner/repo`,
	// for a forge entry. It is required for `bitbucket` and `github` and
	// refused for `model`: a model call names no repository, and a forge
	// credential with no coverage is one the workspace's service could never
	// decide a request against.
	Covers []string `yaml:"covers,omitempty"`
}

// WorkspaceCap is a workspace's own spend ceiling, as the file writes it: a
// dollar amount, converted once by whatever builds the record the workspace
// publishes (workspace.Parse's pricing.FromUSD), so nothing below that point
// does money arithmetic in a float.
type WorkspaceCap struct {
	Monthly float64 `yaml:"monthly"`
}

// WorkspaceIssuer is the issuer a workspace's Firebase project mints its
// tokens under, and the value a member's pin must carry exactly. It is derived
// from the project id and never stored as a free choice, because the signature
// is verified against Google's published Firebase signing keys, which are one
// global set for every project (internal/credsvc's GoogleKeysURL): what tells
// one project's tokens from another's is the pair aud/iss, so a pin whose two
// halves disagree is a member that admits tokens the other half forbids.
func WorkspaceIssuer(firebaseProject string) string {
	return "https://securetoken.google.com/" + firebaseProject
}

// StageChoice is one stage's own choice of Claude account, the entry under
// ClaudeAccountStages: the stage's name is the key of the block and the
// account it uses is the value inside it.
type StageChoice struct {
	ClaudeAccount string `yaml:"claude_account,omitempty"`
}

// choiceRefProblem is why name may not stand as the value of an account-choice
// key here, or "" when it may: the name's own rule first, then the two values
// that rule admits but this key cannot take, then whether this file actually
// defines the account. A name no run can use would leave the key silently
// never applying, which is what the keys are specified to refuse.
func (c *Config) choiceRefProblem(name string) string {
	if msg := config.ValidClaudeAccountRef(name); msg != "" {
		return msg
	}
	if name == config.DefaultClaudeAccount {
		return ""
	}
	// The account axis's non-account values are the others
	// config.ValidClaudeAccountRef admits and this key cannot take: they name
	// no account of any run's, so a key choosing a run's account cannot name
	// either. The refusal has to stand ahead of the lookup below, whose
	// sentence would send the operator to a claude_accounts entry that this
	// file's own ValidateClaudeAccounts refuses — a remedy nobody can carry
	// out.
	if config.AxisNonAccountValue(name) {
		return config.NonAccountChoiceMessage(name)
	}
	// An alias is the other name these keys may hold (docs/account-aliases,
	// D2091, D2092): the key keeps the alias as written, and whoever reads it
	// resolves it through ResolveAccount before asking anything else — the
	// allow-list included — so the lookup below would refuse a name this file
	// does define. The alias's own name and target rules are
	// ValidateAccountAliases', applied where the block is loaded; asking them
	// again here would be a second copy of them.
	if _, ok := c.ClaudeAccountAliases[name]; ok {
		return ""
	}
	if _, ok := c.ClaudeAccounts[name]; ok {
		return ""
	}
	return fmt.Sprintf("the account %q is not defined here: this key names an account of this file's claude_accounts block, where the account's own allow_data_to decides which repositories may use its token, or %q for the unsuffixed default account — define it as claude_accounts: {%s: {allow_data_to: [owner/name]}}, or drop the key",
		pluginwire.Printable(name), config.DefaultClaudeAccount, pluginwire.Printable(name))
}

// ResolveAccount is name resolved through this file's aliases: the account a
// reader has to work with, and the alias the name came through ("" when it was
// no alias at all). It is the one step every reader of a choice key takes —
// the launch, the publish and the job set — and it is taken BEFORE the result
// is held to the account's own allow_data_to, so the allow-list is always asked
// about the account the run will hold and never about the alias (F6). A reader
// that holds an alias back rather than resolving it, or resolves it after the
// allow-list, is the shape this method exists to keep out of the tree.
func (c *Config) ResolveAccount(name string) (account, alias string) {
	return config.ResolveAccountAlias(c.ClaudeAccountAliases, name)
}

// RunsOnDefaultClaudeAccount reports whether any run of this project holds the
// unsuffixed default Claude account: its default_claude_account key names that
// account or names nothing, or one of its stage keys does. An installation
// whose runs are all on a named account answers false, and the bare
// claude-oauth-token is then a token no run of it holds — the name the secrets
// stage must not ask for, and the one Readiness must not hold a job back for.
// Which account a run holds is this key's and the stage keys' answer and
// nothing else's: neither a repository's file nor the project layer may name
// one (DefaultClaudeAccount's comment), so the answer is total here.
func (c *Config) RunsOnDefaultClaudeAccount() bool {
	if c == nil {
		return true
	}
	if name, _ := c.ResolveAccount(c.DefaultClaudeAccount); name == "" || name == config.DefaultClaudeAccount {
		return true
	}
	for _, choice := range c.ClaudeAccountStages {
		if name, _ := c.ResolveAccount(choice.ClaudeAccount); name == "" || name == config.DefaultClaudeAccount {
			return true
		}
	}
	return false
}

// Mailbox is the mailbox block: what the mailbox consumer needs from the
// operator's own machine, one entry per pairing.
type Mailbox struct {
	// KeychainItem names the OS keychain item each pairing's MAC key lives at
	// (M5, D113b, decision 9): the key is one per pairing, so the item is one
	// per pairing, and this map is keyed by the uid that names the pairing.
	//
	// The key is the uid `fugaro pair` wrote for the phone — `m~…`, which is
	// what `pair ls` prints and `pair revoke` names — so that a revoke deletes
	// exactly one phone's item, and a pairing session's `p~…` is accepted too,
	// because a session is what a partially written config would hold. Both
	// halves are the shape a uid has (§2 (e)), and not the same one: a device's
	// is 16 random bytes in unpadded base64url behind `m~` and a session's is 32
	// behind `p~`, which is why pairUIDRE carries a length per prefix. A key
	// that is neither is refused rather than kept as a name nothing will ever
	// look up.
	//
	// The value is the item's name: configuration, and not a secret — it may
	// be printed, and the diagnostic a missing key produces names it — but its
	// shape is fixed, because it becomes an argv element of a keychain program:
	// at most 64 characters of A-Z, a-z, 0-9, '.', '_' and '-', carrying this
	// project's name, so a config file cannot name an arbitrary keychain query
	// and two projects on one machine cannot be made to read each other's key.
	// The shape is keychain.ParseItem's, not a second copy of the rule:
	// validate refuses a name that package refuses, with that package's
	// sentence.
	KeychainItem map[string]string `yaml:"keychain_item,omitempty"`
}

// pairUIDRE is the shape of the uid a mailbox entry may be keyed by, and it is
// two shapes, because the installation mints two uids and they are two lengths.
//
// **The key `fugaro pair` asks the operator to record is the device's `m~` uid**
// — the command prints `mailbox.keychain_item[<device uid>]`, `pair ls` lists
// that same uid and `pair revoke` names it, and decision 9 derives the item's
// name from the 22-character body behind `m~`. So the `m~` branch, 22 unpadded
// base64url characters standing for the 16 random bytes of token's
// deviceUIDBytes, is the one every entry a pairing looks up is keyed by.
//
// The `p~` branch is the pairing session's uid — PairingPrefix and the 43
// characters 32 random bytes spell (pairing.go's draw, §2 (e)) — and it is
// admitted **while nothing ever looks such an entry up**: the session's node is
// deleted at the end of the same `fugaro pair`, its Auth user is the sweep's,
// and the durable identity is the device's `m~`. It is admitted because a config
// written while a session is open holds one (Mailbox's own comment says so),
// and the cost is stated rather than hidden: a `p~` key is a line that reads no
// key, not one that reads the wrong key — the item's name is still
// keychain.ParseItem's and the pairing it would have named no longer exists.
//
// It is this file's copy of the shapes and not the token package's function,
// because the token package mints uids and this one only recognises them, and
// its byte counts are unexported; TestMailboxKeyedByARealPairingUIDLoads mints
// one of each through that package and loads them here, which is what keeps the
// two from drifting. A key that is neither shape is refused, which is the only
// way an operator learns of a typo.
var pairUIDRE = regexp.MustCompile(`^(?:p~[A-Za-z0-9_-]{43}|m~[A-Za-z0-9_-]{22})$`)

// MailboxKeychainItemPath is the document path of one pairing's entry in the
// mailbox block, which is the path an edit of that block has to name.
func MailboxKeychainItemPath(uid string) []string {
	return []string{"mailbox", "keychain_item", uid}
}

// RemoveMailboxKeychainItems removes the named pairings' entries from a local
// config document, and answers the document with them gone.
//
// **It splices bytes rather than rewriting the file** (yamledit): the local
// config is a document a person also edits by hand, and a retirement that
// marshalled the loaded value back would take the comments, the key order and
// every other block with it. The block itself goes when its last entry does —
// DropEmptyParents — because a `mailbox:` key holding an empty mapping is a
// block a reader has to tell apart from an absent one for no reason.
//
// A uid the document does not carry is not an error and not an edit: the same
// absence the caller asked for, exactly as the keychain Store's Delete reads
// one. The returned document is the input unchanged when nothing was removed,
// so a caller can write only what changed (yamledit.Changed).
func RemoveMailboxKeychainItems(doc []byte, uids []string) ([]byte, error) {
	out := doc
	for _, uid := range uids {
		next, err := yamledit.RemoveKeyWithOptions(out, MailboxKeychainItemPath(uid),
			yamledit.RemoveOptions{DropEmptyParents: true})
		if err != nil {
			return doc, fmt.Errorf("mailbox.keychain_item.%s: %w", uid, err)
		}
		out = next
	}
	return out, nil
}

// CredentialsService is the credentials service block: the installation's own
// Cloud Run service, as the launcher needs it (docs/credentials-service,
// D146/D147). One field of it is what a launcher reads, and the other is one
// machine's record of a deploy.
//
// The block's PRESENCE is the opt-in — `fugaro run` puts the URL on a job only
// when it is there — so an absent block and a block with an empty url are the
// same thing to every reader and the loader refuses the second rather than
// reading it as "off".
type CredentialsService struct {
	// URL is the service's own URL, which is also the audience its callers'
	// Google ID tokens are minted for (C1.14): the runner uses one value for
	// both, the endpoint and the audience, because they are the same string
	// (internal/runner/gateway.go's serviceUpstream). It is the installation
	// root's fact: credentials.tf's output reads the service resource's own
	// uri, and the init stage writes it into the tfvars on the apply after the
	// one that created the service (Cloud Run assigns the URL and nothing
	// inside the resource may read its own uri).
	//
	// Held to the same shape as the service's own audience check
	// (internal/cli's credentialsServiceAudience, whose rule this mirrors):
	// an https URL with a host, no path, no query, no fragment and no user
	// info. Nothing weaker is admitted, because a value that is not exactly
	// that is a caller whose ID token is minted for an audience no revision
	// answers to.
	URL string `yaml:"url"`

	// RepoClaimDeployedAt is when this machine's `fugaro update` first found
	// the installation served by a release whose service signs the repository
	// claim (the claim the launcher sends and the service re-checks, T2 of
	// docs/credentials-identity-repo), as an RFC3339 UTC instant. The release
	// that drops the repository table reads it as the age of the claim: it
	// refuses to deploy until this time is older than the longest an identity
	// minted without the claim can live (169 h 5 min), so a run in flight at
	// the upgrade keeps resolving through the table (R1, F5).
	//
	// It is written once and never moves: the run that finds it set leaves it
	// alone, on this release and every later one, because a value that moved
	// forward would hold the table back for as long as the installation is
	// updated. An absent value is "no such deploy is recorded here" — the state
	// of a machine that has not run an update of this release or a later one,
	// in which the gate counts every run in flight rather than guess at their
	// dates (U6) — and it is
	// never published: it is a fact of the machine that deployed, not of the
	// installation's service, whose age every other machine's own record dates
	// from its own first update.
	RepoClaimDeployedAt string `yaml:"repo_claim_deployed_at,omitempty"`
}

// IntakeService is the secrets intake block: the installation's own intake
// service, where a person's token and value are sent (docs/intake-standalone,
// D3770). One field, and one is all a reader needs.
//
// The block's presence is what says the installation has an intake: an absent
// block and a block with an empty url are not the same thing to a reader, so
// the loader refuses the second rather than reading it as "none" (R8).
type IntakeService struct {
	// URL is the intake's own URL, which is also the audience its callers'
	// Google ID tokens are minted for: the client uses one value for both, as
	// the credentials service's callers do (CredentialsService.URL).
	//
	// Held to the shape R8 gives it: the credentials service URL's own rule —
	// https, a host, no path, query, fragment or userinfo — and a host that
	// starts with fugaro-intake-, the name Cloud Run serves the intake under.
	// The prefix is what keeps the value from naming some other https host,
	// because this is the address a person's token goes to.
	URL string `yaml:"url"`
}

// withoutRepoClaimDeployRecord is the credentials service block without the one
// fact of it that is a machine's own: the time this machine first deployed a
// service that signs the repository claim (RepoClaimDeployedAt).
//
// The published copy of the block carries the service's address and nothing
// else, and this is why: the record dates one machine's `fugaro update` and not
// the installation's service — every machine's own first update writes its own,
// and the release above refuses a machine that has none rather than reading
// another machine's date as its own (U6 of docs/credentials-identity-repo) —
// and a published document carrying a field a teammate's older Fugaro does not
// know stops that teammate with a refusal of the whole shared config, which is
// the lockout Shared's own version exists to prevent (Shared's
// withoutRepoLocalKeys and withoutCacheSpellings are the same rule one block
// over, and TestAnOlderSharedConfigStillDecodes is the test of it).
//
// A fresh block rather than the receiver's, so the caller's own is not
// modified: what this is for is marshalling.
func withoutRepoClaimDeployRecord(b *CredentialsService) *CredentialsService {
	if b == nil || b.RepoClaimDeployedAt == "" {
		return b
	}
	out := *b
	out.RepoClaimDeployedAt = ""
	return &out
}

// validCredentialsServiceURL holds credentials_service.url to the shape the
// credentials service's own configuration holds its audience to
// (internal/cli's credentialsServiceAudience): https, a host, and nothing
// else. The rule is stated twice on purpose — the service refuses to serve
// with an audience that is not its own URL, and the launcher refuses to put
// anything else on a job — and the two must agree, because the value travels
// from one to the other: a URL the launcher admits and the service does not is
// a run whose every call is answered 401, and one the service admits and the
// launcher does not is a service nothing can call.
//
// It is deliberately not the whole audience check: that one also refuses a
// value that is not this revision's own URL, which only the deployment knows.
// Nothing here can check the host, and nothing pretends to: the URL carries
// Cloud Run's own project NUMBER, which no configuration in this tree holds.
func validCredentialsServiceURL(raw string) error {
	if raw == "" {
		return errors.New("the credentials service block carries no url: remove the block for an installation without the service, or write the service's own https URL")
	}
	if !serviceURLShape(raw) {
		return errors.New("it must be the https URL Cloud Run serves the service on, with no path, query or fragment (a caller's Google ID token is minted for exactly that audience, so anything else is refused by IAM)")
	}
	return nil
}

// serviceURLShape reports whether raw is the shape a Cloud Run service URL must
// have: https, a host, and nothing else — no path (Cloud Run's own trailing
// slash aside), no query, no fragment and no userinfo. It is one predicate with
// two callers, the credentials service's URL and the intake's, because the two
// are the same kind of value: the address a caller mints a Google ID token for.
func serviceURLShape(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && u.Scheme == "https" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" && u.User == nil
}

// validIntakeURL holds intake.url to the shape R8 gives it: serviceURLShape,
// and a host that starts with fugaro-intake- and ends with .run.app, the name
// and domain the intake's Cloud Run service is served under. The address is
// where a person's token and value are sent (D3770), so a value that could name
// any https host would be a way to aim them; the rule does not tie it to this
// installation's own service (D4487).
func validIntakeURL(raw string) error {
	if raw == "" {
		return errors.New("the intake block carries no url: remove the block for an installation without the intake, or write the intake's own https URL")
	}
	if !serviceURLShape(raw) {
		return errors.New("it must be the https URL Cloud Run serves the intake on, with no path, query or fragment (a caller's Google ID token is minted for exactly that audience)")
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Host, "fugaro-intake-") || !strings.HasSuffix(u.Hostname(), ".run.app") {
		return errors.New("its host must be fugaro-intake-<id>.run.app, the name Cloud Run serves the intake on")
	}
	return nil
}

// Watch is the watch block: how fugaro watch flags a fast burn.
type Watch struct {
	// BurnAlertUSDPerHour is the spend rate above which watch marks a
	// project or repository FAST; nil means the effective daily cap spread
	// over 8 hours (none when there is no cap), 0 marks any spend.
	BurnAlertUSDPerHour *float64 `yaml:"burn_alert_usd_per_hour,omitempty"`
}

// BurnAlert is watch.burn_alert_usd_per_hour in micro-dollars, nil when unset.
func (c *Config) BurnAlert() *pricing.Micros {
	if c.Watch == nil || c.Watch.BurnAlertUSDPerHour == nil {
		return nil
	}
	m, err := pricing.FromUSD(*c.Watch.BurnAlertUSDPerHour)
	if err != nil {
		return nil // validate refused it
	}
	return &m
}

// Issues is the issues block: how the terminal Issues section's nudge reads
// (T-IS15 of docs/troubleshoot-issue/, F14). The two thresholds are the whole
// of it, and each is a pointer for Watch's reason: a file that writes one of
// them leaves the other the default's, and the loader can tell the two apart.
type Issues struct {
	// NudgeAfterDays is the age, in whole days, at which a pending issue's
	// line in the section firms up (spec §6): an issue that has waited this
	// long is printed in the firmer wording. One day or more, which is what
	// validate holds it to; the default is DefaultIssuesNudgeAfterDays.
	NudgeAfterDays *int `yaml:"nudge_after_days,omitempty"`
	// NudgeRecurrence is the occurrence count at which a recurring issue's
	// line firms up, duplicates merged from other reporters counted (spec §6).
	// One occurrence or more; the default is DefaultIssuesNudgeRecurrence.
	NudgeRecurrence *int `yaml:"nudge_recurrence,omitempty"`
}

// NudgeAfterDays is issues.nudge_after_days: the age the section's wording
// firms up at, and DefaultIssuesNudgeAfterDays when the file sets none.
func (c *Config) NudgeAfterDays() int {
	if c.Issues == nil || c.Issues.NudgeAfterDays == nil {
		return DefaultIssuesNudgeAfterDays
	}
	return *c.Issues.NudgeAfterDays
}

// NudgeRecurrence is issues.nudge_recurrence: the occurrence count the
// section's wording firms up at, and DefaultIssuesNudgeRecurrence when the
// file sets none.
func (c *Config) NudgeRecurrence() int {
	if c.Issues == nil || c.Issues.NudgeRecurrence == nil {
		return DefaultIssuesNudgeRecurrence
	}
	return *c.Issues.NudgeRecurrence
}

// Budget modes. Two, since the word that was the third is not a mode any more
// (D3009).
const (
	BudgetObserve = policy.ModeObserve
	BudgetEnforce = policy.ModeEnforce
)

// BudgetPending is the amount and currency of the wizard's budget answer.
// CurrencyChosen is whether a person named the currency, so a resumed setup
// refuses another one instead of replacing it.
type BudgetPending struct {
	CurrencyChosen bool    `yaml:"currency_chosen,omitempty"`
	Amount         float64 `yaml:"amount"`
	Currency       string  `yaml:"currency"`
}

// Budget is the project's per-run model spend guard.
type Budget struct {
	Mode      string  `yaml:"mode"`        // observe | enforce; "" is observe, and the word that was a mode loads only for the update that rewrites it
	PerRunUSD float64 `yaml:"per_run_usd"` // enforce: 0 < x <= 100000; observe: >= 0
	// MaxRunTokens is the ceiling on a run's total tokens; 0 is none. A
	// repository's fugaro.yaml may only lower it.
	MaxRunTokens int64 `yaml:"max_run_tokens,omitempty"`
	// AllowedModels, when set, are the only models a run may use. Explicit
	// model IDs; an empty list is refused (it would forbid every model).
	AllowedModels []string `yaml:"allowed_models,omitempty"`
	// RTDBURL is the project's Firebase Realtime Database (the budget
	// backend of M9b), which fugaro budget reads and writes. Set by fugaro
	// update --firebase-project; empty means the project has none.
	RTDBURL string `yaml:"rtdb_url,omitempty"`
	// FirebaseProject is the project's own Firebase project (the FP) and
	// FirebaseAPIKey its restricted web API key (not a secret: it may call
	// only Identity Toolkit and Secure Token). TokenSigner is the signer
	// account the launcher mints run tokens as. All four are written by
	// fugaro update --firebase-project from the Firebase root's outputs.
	FirebaseProject string `yaml:"firebase_project,omitempty"`
	FirebaseAPIKey  string `yaml:"firebase_api_key,omitempty"`
	TokenSigner     string `yaml:"token_signer,omitempty"`
	// Grace is how long a run keeps going when the backend is unreachable
	// before it halts (D14); 0 is the default, 3m, and it may only shorten
	// it (budget.MinGrace to budget.MaxGrace, the bounds the job enforces).
	Grace time.Duration `yaml:"unreachable_grace,omitempty"`
}

// ModelPrice is one model's prices, in US dollars per million tokens. A
// field left out takes the list default (cache_write_5m 1.25, cache_write_1h
// 2, cache_read 0.1, web_search_per_1k 10), never 0; input_per_m and
// output_per_m are required.
//
// Each of the three cache prices may be written three ways: the old
// cache_read, cache_write_5m and cache_write_1h keys, which have always meant
// a multiple of input_per_m; the same number under cache_read_mult,
// cache_write_5m_mult and cache_write_1h_mult, which says so; and
// cache_read_per_m, cache_write_5m_per_m and cache_write_1h_per_m, in dollars
// per million tokens, which is how the list price an override is copied from
// is printed and needs no arithmetic (D2646). A file writes one of the three
// per dimension; the loader folds whichever it is into the multiplier field
// above, which is what everything below this package reads.
type ModelPrice struct {
	InputPerM    *float64 `yaml:"input_per_m"`
	OutputPerM   *float64 `yaml:"output_per_m"`
	CacheWrite5m *float64 `yaml:"cache_write_5m,omitempty"`
	CacheWrite1h *float64 `yaml:"cache_write_1h,omitempty"`
	CacheRead    *float64 `yaml:"cache_read,omitempty"`
	// The three per-million spellings, then the three that name the
	// multiplier. They are held so that a write back out keeps the spelling
	// the owner chose, and only MarshalYAML reads them.
	CacheWrite5mPerM *float64 `yaml:"cache_write_5m_per_m,omitempty"`
	CacheWrite1hPerM *float64 `yaml:"cache_write_1h_per_m,omitempty"`
	CacheReadPerM    *float64 `yaml:"cache_read_per_m,omitempty"`
	CacheWrite5mMult *float64 `yaml:"cache_write_5m_mult,omitempty"`
	CacheWrite1hMult *float64 `yaml:"cache_write_1h_mult,omitempty"`
	CacheReadMult    *float64 `yaml:"cache_read_mult,omitempty"`
	WebSearchPer1k   *float64 `yaml:"web_search_per_1k,omitempty"`
	// ImageTokens is the per-image token ceiling an image block is reserved
	// at, and it is the whole of what makes a model able to take an image
	// (D2000): a model with no ceiling is refused the call. Left out, the
	// model keeps the ceiling it already had — the built-in Claude rows have
	// one — and an explicit 0 takes its images away.
	ImageTokens *int64 `yaml:"image_tokens,omitempty"`
	// LongContext is the price of a call whose input passes a threshold,
	// for a model with a long-context tier; an override without it
	// replaces the model's tier with none.
	LongContext *LongContext `yaml:"long_context,omitempty"`
}

// modelPriceYAML is ModelPrice without its marshaller: yaml would call
// MarshalYAML again on a ModelPrice and never finish.
type modelPriceYAML ModelPrice

// MarshalYAML writes one spelling per cache dimension: the per-million key
// the owner wrote, else the multiplier key he wrote, else the old key the
// multiplier field came in under. Writing the field as well would put two
// spellings of one price in the document, which is what Parse refuses.
func (m ModelPrice) MarshalYAML() (any, error) {
	w := modelPriceYAML(m)
	w.CacheWrite5mPerM, w.CacheWrite5mMult, w.CacheWrite5m = oneCacheSpelling(m.CacheWrite5mPerM, m.CacheWrite5mMult, m.CacheWrite5m)
	w.CacheWrite1hPerM, w.CacheWrite1hMult, w.CacheWrite1h = oneCacheSpelling(m.CacheWrite1hPerM, m.CacheWrite1hMult, m.CacheWrite1h)
	w.CacheReadPerM, w.CacheReadMult, w.CacheRead = oneCacheSpelling(m.CacheReadPerM, m.CacheReadMult, m.CacheRead)
	return w, nil
}

// oneCacheSpelling is the one of a dimension's three keys to write: the
// per-million price when it is there, else the named multiplier, else the old
// key — and nothing else, so the document holds one spelling of one price.
func oneCacheSpelling(perM, mult, old *float64) (p, m, o *float64) {
	switch {
	case perM != nil:
		return perM, nil, nil
	case mult != nil:
		return nil, mult, nil
	default:
		return nil, nil, old
	}
}

// cacheKey is one of the names a cache price may be written under, with the
// field it decodes into.
type cacheKey struct {
	key   string
	field **float64
}

// cachePrice is one cache dimension's three spellings.
type cachePrice struct {
	old, mult, perM cacheKey
}

// cachePrices are the three dimensions, in the order a message lists them.
func (m *ModelPrice) cachePrices() []cachePrice {
	return []cachePrice{
		{
			cacheKey{"cache_read", &m.CacheRead},
			cacheKey{"cache_read_mult", &m.CacheReadMult},
			cacheKey{"cache_read_per_m", &m.CacheReadPerM},
		},
		{
			cacheKey{"cache_write_5m", &m.CacheWrite5m},
			cacheKey{"cache_write_5m_mult", &m.CacheWrite5mMult},
			cacheKey{"cache_write_5m_per_m", &m.CacheWrite5mPerM},
		},
		{
			cacheKey{"cache_write_1h", &m.CacheWrite1h},
			cacheKey{"cache_write_1h_mult", &m.CacheWrite1hMult},
			cacheKey{"cache_write_1h_per_m", &m.CacheWrite1hPerM},
		},
	}
}

// CacheKeyRename is one cache price an entry was written under an old key
// name, with the name this release documents for the same number. Both spell
// one price: the old key has always meant a multiple of input_per_m, and
// cache_read_mult says so (D2646).
type CacheKeyRename struct {
	Old, Mult string
	Value     float64
}

// legacyCacheKeys are the dimensions of one entry that were written under an
// old key name. The loader folds every spelling into the multiplier field, so
// the old name is the one that set it and neither of the other two is there:
// a file that wrote cache_read_mult or cache_read_per_m, and one that left the
// dimension out to take the list default, are both not this.
func (m *ModelPrice) legacyCacheKeys() []cachePrice {
	var out []cachePrice
	for _, p := range m.cachePrices() {
		if *p.old.field != nil && *p.mult.field == nil && *p.perM.field == nil {
			out = append(out, p)
		}
	}
	return out
}

// LegacyCacheKeys is what a migration rewrites: every cache price this entry
// holds under an old key name, in the order the three dimensions are listed
// everywhere else.
func (m ModelPrice) LegacyCacheKeys() []CacheKeyRename {
	legacy := m.legacyCacheKeys()
	out := make([]CacheKeyRename, 0, len(legacy))
	for _, p := range legacy {
		out = append(out, CacheKeyRename{Old: p.old.key, Mult: p.mult.key, Value: **p.old.field})
	}
	return out
}

// RenameLegacyCacheKeys moves every old spelling onto the name this release
// documents, in place, and answers what it moved. The multiplier field is left
// where it is: it is the field every reader below this package reads
// (Overrides, and so the policy node, the shared copy and
// FUGARO_MODEL_PRICES), and clearing it would turn a price the owner wrote
// into the list default. What a write back out keeps is the named spelling,
// because that is the one MarshalYAML prefers.
func (m *ModelPrice) RenameLegacyCacheKeys() []CacheKeyRename {
	renames := m.LegacyCacheKeys()
	for _, p := range m.legacyCacheKeys() {
		value := **p.old.field
		*p.mult.field = &value
	}
	return renames
}

// foldCacheSpellings reads every cache price an entry writes into the
// multiplier field the rest of the binary reads — pricing.Overrides, and so
// the policy node, the shared copy and FUGARO_MODEL_PRICES, know the three
// old names only — and refuses an entry that writes two spellings of one
// price. A per-million price needs the entry's input price to be read
// against, so an entry that writes one without input_per_m is refused too,
// naming the key rather than letting the division decide. ownerFile is where
// the old key's note goes: into the config's own warnings for the owner's own
// file, and nowhere for the published copy, which keeps those keys by design.
func (c *Config) foldCacheSpellings(ownerFile bool) error {
	note := func(string) {}
	if ownerFile {
		note = c.AddWarning
	}
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(c.ModelPrices)) {
		mp := c.ModelPrices[id]
		for _, p := range mp.cachePrices() {
			if err := foldCachePrice(id, p, mp.InputPerM, note); err != nil {
				errs = append(errs, err)
			}
		}
		c.ModelPrices[id] = mp
	}
	return errors.Join(errs...)
}

// foldCachePrice folds one dimension's one spelling into its multiplier field
// and, for the old key, sets the note. note is the caller's, because only the
// caller knows whether this document may draw one at all.
func foldCachePrice(id string, p cachePrice, inputPerM *float64, note func(string)) error {
	var written []string
	for _, k := range []cacheKey{p.old, p.mult, p.perM} {
		if *k.field != nil {
			written = append(written, k.key)
		}
	}
	switch {
	case len(written) == 0:
		return nil
	case len(written) > 1:
		return fmt.Errorf("model_prices.%s: %s are spellings of one price: write one of %s",
			id, strings.Join(written, " and "), p.old.key+", "+p.mult.key+", "+p.perM.key)
	case *p.perM.field != nil:
		if inputPerM == nil || *inputPerM <= 0 {
			return fmt.Errorf("model_prices.%s.%s is dollars per million tokens and it is read as a multiple of input_per_m: this entry must set a positive input_per_m, or write %s instead",
				id, p.perM.key, p.mult.key)
		}
		v := **p.perM.field / *inputPerM
		*p.old.field = &v
	case *p.mult.field != nil:
		v := **p.mult.field
		*p.old.field = &v
	default:
		note(fmt.Sprintf("model_prices.%s.%s is a multiple of input_per_m: write %s for the same number, or %s in dollars per million tokens",
			id, p.old.key, p.mult.key, p.perM.key))
	}
	return nil
}

// LongContext is a long-context price tier.
type LongContext struct {
	AboveInputTokens int64    `yaml:"above_input_tokens"`
	InputPerM        *float64 `yaml:"input_per_m"`
	OutputPerM       *float64 `yaml:"output_per_m"`
}

// LocalRuns is the local config's local_runs block.
type LocalRuns struct {
	// MaxJobs is how many runs this machine holds at once; 0, the default, is
	// none, and every launch goes to the cloud.
	MaxJobs int `yaml:"max_jobs,omitempty"`
	// Mode and Repos are what a publish writes into the policy node (D4539);
	// a file that states neither keeps the node's.
	Mode  projectpolicy.LocalRunsMode            `yaml:"mode,omitempty"`
	Repos map[string]projectpolicy.LocalRunsMode `yaml:"repos,omitempty"`
}

// UpdateCheckEnabled reports whether the daily update check and its stderr
// nag run for this config: true unless update_check: false.
func (c *Config) UpdateCheckEnabled() bool {
	if c.UpdateCheck == nil {
		return config.DefaultUpdateCheck
	}
	return *c.UpdateCheck
}

// BudgetMode is the budget's mode as this installation resolved it: observe
// when there is no budget block or its mode is empty, the mode it writes
// otherwise (AB2, R3, D3010).
//
// The word that was a mode until this release is answered as written and never
// landed on observe here: `fugaro update` reads the file's own bytes for the
// rewrite that removes it, and this answer is what the update's listing looks
// at to say so (localcfg's RemovedBudgetMode, F22). Its readers are the ones
// that need a mode to act on — the launcher, `fugaro doctor`, the job's
// environment — and none of them is a door that accepts text a person wrote.
func (c *Config) BudgetMode() string {
	if c.Budget == nil || c.Budget.Mode == "" {
		return BudgetObserve
	}
	return c.Budget.Mode
}

// Overrides are the model prices as the pricing package takes them, with
// the list defaults applied to the fields left out.
func (c *Config) Overrides() (pricing.Overrides, error) {
	var errs []error
	o := pricing.Overrides{}
	for _, id := range slices.Sorted(maps.Keys(c.ModelPrices)) {
		mp := c.ModelPrices[id]
		if pricing.IsAlias(id) {
			errs = append(errs, fmt.Errorf("model_prices: %q is an alias: key prices by a model ID (such as claude-sonnet-5-5)", id))
			continue
		}
		if mp.InputPerM == nil || mp.OutputPerM == nil {
			errs = append(errs, fmt.Errorf("model_prices.%s: input_per_m and output_per_m are required", id))
			continue
		}
		or := func(p *float64, def float64) float64 {
			if p == nil {
				return def
			}
			return *p
		}
		r := pricing.Rates{
			InputPerM: *mp.InputPerM, OutputPerM: *mp.OutputPerM,
			CacheWrite5m:   or(mp.CacheWrite5m, pricing.DefaultCacheWrite5m),
			CacheWrite1h:   or(mp.CacheWrite1h, pricing.DefaultCacheWrite1h),
			CacheRead:      or(mp.CacheRead, pricing.DefaultCacheRead),
			WebSearchPer1k: or(mp.WebSearchPer1k, pricing.DefaultWebSearchPer1k),
		}
		if t := mp.LongContext; t != nil {
			if t.InputPerM == nil || t.OutputPerM == nil {
				errs = append(errs, fmt.Errorf("model_prices.%s.long_context: input_per_m and output_per_m are required", id))
				continue
			}
			r.LongContext = &pricing.Tier{AboveInputTokens: t.AboveInputTokens, InputPerM: *t.InputPerM, OutputPerM: *t.OutputPerM}
		}
		ov := pricing.Override{Rates: r, ImageTokens: mp.ImageTokens}
		if err := ov.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("model_prices.%s: %w", id, err))
			continue
		}
		o[id] = ov
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	// Two keys naming one model, and anything else the table refuses.
	if _, err := pricing.Embedded().With(o); err != nil {
		return nil, fmt.Errorf("model_prices: %w", err)
	}
	return o, nil
}

// validateBudget checks the budget block and the model prices.
func (c *Config) validateBudget(bad func(string, ...any)) {
	if b := c.Budget; b != nil {
		// The word that was a budget mode is read before it is judged, so a
		// config that says it still loads for the update that rewrites it
		// (F22; load_removed_mode.go).
		if b.Mode != "" && !acceptedBudgetMode(b.Mode) {
			bad("budget.mode %q must be observe or enforce; leave the key out for observe", b.Mode)
		}
		if b.MaxRunTokens < 0 {
			bad("budget.max_run_tokens %d: it must not be negative (0 is none)", b.MaxRunTokens)
		}
		if b.RTDBURL != "" {
			if err := rtdb.ValidateURL(b.RTDBURL, c.Endpoints.NoAuth); err != nil {
				bad("budget.rtdb_url: %v", err)
			}
		}
		if b.FirebaseProject != "" && !projectRE.MatchString(b.FirebaseProject) {
			bad("budget.firebase_project %q is not a GCP project ID", b.FirebaseProject)
		}
		if b.FirebaseAPIKey != "" && !apiKeyRE.MatchString(b.FirebaseAPIKey) {
			bad("budget.firebase_api_key is not a Google API key (20 to 128 letters, digits, - and _)")
		}
		if b.TokenSigner != "" && !signerRE.MatchString(b.TokenSigner) {
			bad("budget.token_signer %q is not a service account email (<id>@<project>.iam.gserviceaccount.com)", b.TokenSigner)
		}
		if b.Grace != 0 && (b.Grace < budget.MinGrace || b.Grace > budget.MaxGrace) {
			bad("budget.unreachable_grace %v: it must be from %v to %v (leave it out for 3m)", b.Grace, budget.MinGrace, budget.MaxGrace)
		}
		if b.AllowedModels != nil && len(b.AllowedModels) == 0 {
			bad("budget.allowed_models: it must list at least one model (an empty list, or one of only nulls, would forbid every model); leave it out to keep the allow-list the ceiling already has")
		}
		for i, m := range b.AllowedModels {
			if msg := config.CheckModelID(m); msg != "" {
				bad("budget.allowed_models[%d]: %s", i, msg)
			}
		}
		if i, ok := config.DuplicateModel(b.AllowedModels); ok {
			bad("budget.allowed_models[%d]: %s is listed twice; list each model once", i, b.AllowedModels[i])
		}
		if m, err := pricing.FromUSD(b.PerRunUSD); err != nil {
			bad("budget.per_run_usd %v: it must be a number from 0 to %d US dollars", b.PerRunUSD, pricing.MaxUSD)
		} else if b.PerRunUSD > 0 && m < 1 {
			bad("budget.per_run_usd %v: it rounds to nothing; the smallest cap is $0.000001", b.PerRunUSD)
		} else if b.Mode == BudgetEnforce && b.PerRunUSD <= 0 {
			bad("budget.per_run_usd must be more than 0 with budget.mode enforce (it is the per-run cap)")
		}
	}
	if _, err := c.Overrides(); err != nil {
		bad("%v", err)
	}
}

// Terraform is what fugaro update needs to plan the installation again: its
// state bucket, and the inputs that exist only as flags.
//
// Its two member lists carry the ROLES' own words (docs/roles-scopes, D1581):
// `operators` are the members who start and steer runs, `admins` those who
// onboard repositories, apply Terraform and submit builds. Before this release
// the same two lists were spelled `launchers` and `operators`, which is the
// collision a reader of this file must know about: the word `operators` names
// one list here and named the OTHER one until version 1, so the document's own
// `version` is what tells the two shapes apart (Parse folds version 1 into this
// shape, and the migration in `fugaro update` rewrites the file as version 2
// once the grants node holds the roles). The Terraform variables keep their old
// names (D1589) — the installation's module still takes `launchers` and
// `operators`, filled from these two lists by internal/cli's spec builders — so
// a pure rename plans nothing.
//
// The lists are the machine's copy, not the authority: the roles live in the
// grants node, and `fugaro update` derives these two lists from it on every
// converge (internal/cli's access step). A file that disagrees with the
// installation's own lists is a refusal, not a silent preference.
type Terraform struct {
	StateBucket string `yaml:"state_bucket,omitempty"`
	AlertEmail  string `yaml:"alert_email,omitempty"`
	// Operators are the IAM members who launch and watch runs (the role word is
	// the spec's operator). The key was `launchers` in version 1: the list is
	// the same one, under the role's name.
	Operators []string `yaml:"operators,omitempty"`
	// Admins are the IAM members who onboard repositories and apply Terraform
	// (the role word is the spec's admin). The key was `operators` in version 1,
	// and that reuse is why the document carries a version at all: a version-1
	// reader must not read this list as the one above, and it does not — it
	// refuses the document instead (Version).
	Admins []string `yaml:"admins,omitempty"`
	// BudgetAdmins are further budget admins on the Firebase project, IAM
	// members (user:, group: or serviceAccount:); the GCP project's owners
	// and editors are admins too, read when fugaro update --firebase-project runs.
	BudgetAdmins []string `yaml:"budget_admins,omitempty"`
	// RegistryCleanup (dry-run, on or off), NoLogIsolation and BudgetBackend
	// are the installation's switches that exist as flags: adopt mode copies
	// them from the installation's outputs, so a plan from a machine that did
	// not apply it starts from what the installation is. Flags override them.
	RegistryCleanup string `yaml:"registry_cleanup,omitempty"`
	NoLogIsolation  bool   `yaml:"no_log_isolation,omitempty"`
	BudgetBackend   bool   `yaml:"budget_backend,omitempty"`
	// Coordinator is the owner's opt-in to the coordinator's aggregation job
	// (docs/coordinator, P5): its account, that account's grants and the
	// scheduled job, which nothing creates by default. fugaro update
	// --firebase-project --coordinator records it once that run has applied
	// the account, and adopt mode copies it from the installation's outputs,
	// so every later run keeps what the owner turned on rather than planning
	// its removal.
	Coordinator bool `yaml:"coordinator,omitempty"`
}

// Price is a region's compute price per second, in US dollars.
type Price struct {
	VCPUSecondUSD float64 `yaml:"vcpu_second_usd"`
	GiBSecondUSD  float64 `yaml:"gib_second_usd"`
}

// PriceSource is the Source of overridden prices.
const PriceSource = "local override"

// MaxPriceUSD bounds a per-second price: list prices are around 1e-5, so
// anything above 1e-3 is a unit mistake (per hour, per month).
const MaxPriceUSD = 0.001

// SecretExpiryLayout is how an operator writes a date in secret_expires. The
// date is a day rather than an instant on purpose: it is what the provider's
// own page for a token says, and a time of day would be an invention of this
// file's that the check would then warn about.
const SecretExpiryLayout = "2006-01-02"

// Batch is the Cloud Batch backend's installation configuration: the facts a
// run's VM and job are built and placed from (design
// docs/compute-backend/spec.md §4.4, plan 2026-10-19-compute-backend.md
// Task 8 step 2). It is read in one place — internal/cli/cloud.go's Batch
// opener, which builds internal/backend/batch.Options from it — and the
// backend name is what selects that opener: since the enable task (plan
// 2026-10-19-compute-backend.md Task 10) `backend: cloud-batch` is a known
// name, and the installation that selects it is what `fugaro doctor` refuses
// until the Batch provisioning, the IAM, the logs, the cost and the reaper
// all pass (design §4.4, §8.1 task 9).
//
// Most fields are what the compute root's apply already produces and
// internal/infra/compute.go's ComputeOutputs already decodes (the machine
// type, the preloaded boot image family, the network, the subnetwork, the run
// account, and the socket gid Task 6 reads off the VM it builds the image on).
// Image and TaskTimeout are the two batch.New requires that no output carries
// yet: the image a run's job runs is a per-workflow fact
// (backend/batch.Options.Image's own comment), and on Batch there is no
// deployed job to read a timeout back from, so both are recorded here as the
// installation's answers until the task that resolves them per workflow does.
//
// What is checked here is the *spelling* of each field — this file is where an
// operator writes it, so a typo must fail at parse rather than at the first
// launch. The rules that need more than one field, or a workflow to be
// involved (the subnetwork being in the backend's region, a Docker workflow on
// an installation with no gid recorded, the default Compute Engine account),
// stay where they are enforced: internal/backend/batch's checkNetwork,
// checkDocker and checkServiceAccount, which the opener runs on the same
// values. Both sides fail closed.
type Batch struct {
	// Image is the container image a run's job runs, as the workflow's
	// derived image would be named (a registry path with a tag or a digest).
	// batch.New refuses an empty one, so a batch block without it is refused
	// here too.
	Image string `yaml:"image,omitempty"`
	// MachineType is the Compute Engine machine type a run's VM is. Empty
	// means the backend's own default (e2-standard-8, the smallest type whose
	// task share carries the config's default 4 CPU/8Gi); it must be one the
	// price table carries, which the backend checks.
	MachineType string `yaml:"machine_type,omitempty"`
	// BootImage is the preloaded boot image a run's VM boots, as the family
	// resource name the preload stage publishes: the runs' bootDisk.image
	// names the family, not one of its generations.
	BootImage string `yaml:"boot_image,omitempty"`
	// Network and Subnetwork are the interface a run's VMs are placed in, as
	// full resource names. Both are required and both are sent, because a
	// run's VMs carry no external IP (design §1.7, C7).
	Network    string `yaml:"network,omitempty"`
	Subnetwork string `yaml:"subnetwork,omitempty"`
	// ServiceAccount is the email of the dedicated service account a job's
	// VMs run as (design §3.2). It must not be the default Compute Engine
	// account, which is Editor on the project; the backend refuses that one.
	ServiceAccount string `yaml:"service_account,omitempty"`
	// Secrets maps an environment variable name to a Secret Manager secret's
	// resource name — a NAME, never a value (design §1.6, C10). They are sent
	// as the job's secretVariables, so the values never enter the job
	// definition. A value that is not a secret's resource name is refused
	// here, which is what keeps a pasted value from reaching a job.
	Secrets map[string]string `yaml:"secrets,omitempty"`
	// SocketGID is the gid of the Docker daemon's socket on the boot image,
	// read off the VM Task 6 builds it on rather than assumed. Zero means
	// this installation has no socket recorded, and the backend then refuses
	// a run that asked for Docker rather than launching it with a socket it
	// cannot open.
	SocketGID int `yaml:"socket_gid,omitempty"`
	// TaskTimeout is the task timeout a run's job gets when the launch names
	// none (a launch that carries its own total, from --total-timeout, always
	// wins: it is the run's own bound).
	//
	// Left out, the default is backend.MaxRunTime, the longest any run of
	// this installation may legitimately be active: the failure directions of
	// this field are not symmetric, and a bound shorter than a workflow's
	// would truncate a run that was doing nothing wrong, while a longer one
	// costs a stuck job machine time the reaper already bounds. So the
	// default is the ceiling every run is already held to, and an operator
	// who wants the jobs bounded more tightly writes it here. The workflow's
	// own timeouts.total is where this value comes from once the enable task
	// reads it per workflow (internal/cli's batchTimeouts).
	//
	// It is also REFUSED above that ceiling (validateBatch): the reaper's
	// deadline is max(the longest configured timeout, backend.MaxRunTime), and
	// the reaper that runs from its own Cloud Run job's environment has no
	// project config to read the first of those from, so it derives the base
	// from the ceiling alone (internal/cli/reaper.go). A configured timeout
	// above the ceiling makes the two disagree, in the one direction that ends
	// a live run: the sweeper's bound would be shorter than the config's, and
	// a job that is legitimately running would read as stuck.
	TaskTimeout config.Duration `yaml:"task_timeout,omitempty"`
	// OptIn is the opt-in fact (R2, D3110 as amended, D3111): whether this
	// installation's operator has asked for the compute root. Absent, `in` and
	// `withdrawn` are its three states, and it is written by the operator's own
	// command and by `fugaro update` alone — a machine that merely selects
	// Cloud Run again does not withdraw it (R16). See batch.go.
	OptIn string `yaml:"opt_in,omitempty"`
}

// ValidBatchImage reports whether ref is a reference a batch block's image may
// be: the spelling validateBatch holds Batch.Image to. It is exported for the
// one caller that FORMS such a reference instead of reading one -- the compute
// stage's own block write (internal/cli/init_compute.go), which must not write
// a block this parser would then refuse -- and validateBatch goes through it so
// the formed value and the accepted one cannot come apart.
func ValidBatchImage(ref string) bool { return ref != "" && batchImageRE.MatchString(ref) }

// BatchTaskTimeout is the task timeout a Batch job gets when the launch names
// none: the config's batch.task_timeout, or backend.MaxRunTime when this file
// sets none (see Batch.TaskTimeout's comment for why the default is the
// ceiling rather than a small number).
func (c *Config) BatchTaskTimeout() time.Duration {
	if c.Batch != nil && c.Batch.TaskTimeout.Set && c.Batch.TaskTimeout.Duration > 0 {
		return c.Batch.TaskTimeout.Duration
	}
	return backend.MaxRunTime
}

// validateBatch checks the batch block's field spellings (see Batch). It is
// called whenever the block is written, whether or not this installation
// selects the backend: a block that is not valid is not a block a later task
// can turn on by flipping one line.
func validateBatch(bad func(string, ...any), c *Config) {
	b := c.Batch
	if b == nil {
		return
	}
	switch {
	case b.Image == "":
		bad("batch.image: the Cloud Batch backend needs the image a run's job runs; set it to the installation's registry image")
	case !ValidBatchImage(b.Image):
		bad("batch.image %q is not a container image reference (a lowercase registry path with a tag or a digest, such as <region>-docker.pkg.dev/<project>/fugaro/fugaro:1)", b.Image)
	}
	if b.MachineType != "" && !vmMachineTypeRE.MatchString(b.MachineType) {
		bad("batch.machine_type %q is not a Compute Engine machine type such as e2-standard-4", b.MachineType)
	}
	if b.BootImage != "" && !bootImageRE.MatchString(b.BootImage) {
		bad("batch.boot_image %q is not the preloaded image family a run's VM boots (projects/<project>/global/images/family/<name>)", b.BootImage)
	}
	if b.Network != "" && !batchNetworkRE.MatchString(b.Network) {
		bad("batch.network %q is not a network's full resource name (projects/<p>/global/networks/<n>): Batch refuses a job with no external IP unless the network is named explicitly", b.Network)
	}
	if b.Subnetwork != "" && !batchSubnetRE.MatchString(b.Subnetwork) {
		bad("batch.subnetwork %q is not a subnetwork's full resource name (projects/<p>/regions/<region>/subnetworks/<s>): Batch refuses a job with no external IP unless the subnetwork is named explicitly", b.Subnetwork)
	}
	if b.ServiceAccount != "" && !emailRE.MatchString(b.ServiceAccount) {
		bad("batch.service_account %q is not a service account email address", b.ServiceAccount)
	}
	if b.SocketGID < 0 {
		bad("batch.socket_gid %d is negative: it is a gid read off the boot image's Docker socket (stat -c %%g /var/run/docker.sock)", b.SocketGID)
	}
	if b.TaskTimeout.Set && b.TaskTimeout.Duration <= 0 {
		// Unlike a cap, a written 0 is not a spelling of the default: it is
		// either a mistake or a claim that a job may run for no time at all,
		// and the key can simply be left out. backend.MaxRunTime is what an
		// omitted key means.
		bad("batch.task_timeout %v: it must be more than 0, or left out for the default (%v)", b.TaskTimeout.Duration, backend.MaxRunTime)
	}
	if b.TaskTimeout.Set && b.TaskTimeout.Duration > backend.MaxRunTime {
		// The ceiling, and this refusal is the reaper's requirement rather
		// than a cap for its own sake: no run may be given more than
		// backend.MaxRunTime (--total-timeout is capped there), so a job sized
		// past it is headroom no run can use -- while the reaper that runs
		// from its own Cloud Run job's environment has no config to read this
		// number from and derives its base from the ceiling
		// (internal/cli/reaper.go). The two sources would disagree about when
		// a live run has ended, and that disagreement deletes a running job.
		bad("batch.task_timeout %v is longer than %v, the longest a run may be given (--total-timeout is capped there): a job sized past it is headroom no run can use, and the reaper of an installation whose config it cannot read derives its own bound from that ceiling, so the two would disagree about when a live run has ended", b.TaskTimeout.Duration, backend.MaxRunTime)
	}
	validateBatchOptIn(bad, b)
	// Each entry is named by its position in the sorted map, and never by its
	// key: neither side of the map is printed, because **either** side can hold
	// a secret's value. The value slot is the one a value is usually written
	// into, but the key slot is no safer -- an environment variable name and an
	// access key id can be spelled identically (`AKIAIOSFODNN7EXAMPLE` is
	// both), so a key that fails batchEnvNameRE may be the very value this
	// section must never carry, and a refusal that quoted it would put it on
	// stderr, in a log and in an issue report. It is the same reasoning and the
	// same shape as internal/backend/batch/batch.go's checkSecrets, which names
	// its entry by position for this reason (design §1.6, C10).
	keys := slices.Sorted(maps.Keys(b.Secrets))
	for i, k := range keys {
		if !batchEnvNameRE.MatchString(k) {
			bad("batch.secrets: entry %d of %d has a key that is not an environment variable name (letters, digits and _, not starting with a digit). The refused key is not repeated here: a secret's value can be spelled like one, so a value written where the name belongs stops here, and a refusal is not the place to print it", i+1, len(keys))
		}
		if !batchSecretNameRE.MatchString(b.Secrets[k]) {
			bad("batch.secrets: entry %d of %d is not a Secret Manager secret's resource name (projects/<p>/secrets/<name>), and is named by its position and not by its key for the same reason: it must be a name, never the secret itself, because the job definition is readable by anyone with batch.jobs.get", i+1, len(keys))
		}
	}
}

// Images is the project layer's shared-image policy
// (docs/forge-authorship-images/shared-images.md §9).
type Images struct {
	// RetentionDays is how many days an image nothing points at is kept
	// after the last refresh placed a repository on it. A pointer so that
	// a written value can be held to §9's rule — a positive count of days
	// and nothing else — while the key's absence is the default.
	RetentionDays *int `yaml:"retention_days,omitempty"`
}

// DefaultImageRetentionDays is §9's ruled default: what
// Config.ImageRetentionDays answers for a project layer that names none.
const DefaultImageRetentionDays = 30

// ImageRetentionDays is the retention in force for this project
// (docs/forge-authorship-images/shared-images.md §9): the project layer's
// value, or the 30-day default when it names none.
func (c *Config) ImageRetentionDays() int {
	if c == nil || c.Images == nil || c.Images.RetentionDays == nil {
		return DefaultImageRetentionDays
	}
	return *c.Images.RetentionDays
}

// Build configures Cloud Build submissions.
type Build struct {
	// ServiceAccount is deprecated: each repository's builds run as its
	// own build account. It is still accepted, with a warning.
	ServiceAccount string `yaml:"service_account,omitempty"`
	MachineType    string `yaml:"machine_type"`
	Region         string `yaml:"region,omitempty"`
}

// Endpoints override API roots, for fakes and emulators.
type Endpoints struct {
	Run           string `yaml:"run,omitempty"`
	Logging       string `yaml:"logging,omitempty"`
	SecretManager string `yaml:"secret_manager,omitempty"`
	CloudBuild    string `yaml:"cloud_build,omitempty"`
	// Batch is the Cloud Batch API root, read by the Batch backend the
	// compute-backend plan's Task 8 wires (internal/cli/cloud.go's
	// cloudOpeners). Like the others it is for fakes and emulators: an
	// installation sets none of them, and an empty value is the real
	// endpoint. Only the backend's own API is here -- the reaper's Compute
	// Engine root is not a CLI client's endpoint, it is the reaper job's
	// (internal/backend/batch/reap.go's Endpoints).
	Batch string `yaml:"batch,omitempty"`
	// Compute is the Compute Engine API root, read by `fugaro doctor`'s
	// checks for an installation that carries a batch block (the preload
	// image family, and the network and subnetwork a run's VMs are placed
	// in: design compute-backend.md §4.4). Empty is the real endpoint, as
	// for every other field here. It is not the reaper's root: the reaper
	// runs as its own job with its own env (internal/backend/batch's
	// Endpoints), and this one is a client the operator's own doctor run
	// reads with.
	Compute string `yaml:"compute,omitempty"`
	// The APIs only fugaro update calls: bucket and IAM policy reads and
	// writes, service accounts, registries, the project's number, and the
	// enable of Cloud Resource Manager.
	Storage          string `yaml:"storage,omitempty"`
	IAM              string `yaml:"iam,omitempty"`
	ArtifactRegistry string `yaml:"artifact_registry,omitempty"`
	ResourceManager  string `yaml:"resource_manager,omitempty"`
	CloudScheduler   string `yaml:"cloud_scheduler,omitempty"`
	ServiceUsage     string `yaml:"service_usage,omitempty"`
	// CloudBilling is read by fugaro update --firebase-project to check that the
	// Firebase project has billing.
	CloudBilling string `yaml:"cloud_billing,omitempty"`
	// FirebaseDatabase lists the Firebase project's databases (fugaro update
	// --firebase-project).
	FirebaseDatabase string `yaml:"firebase_database,omitempty"`
	// APIKeys reads the Firebase project's API keys (fugaro update
	// --firebase-project).
	APIKeys string `yaml:"api_keys,omitempty"`
	// FirebaseManagement is where fugaro setup --create-project adds Firebase
	// to a project it creates (Firebase Management v1beta1).
	FirebaseManagement string `yaml:"firebase_management,omitempty"`
	// IdentityToolkit is where fugaro update --firebase-project ensures Identity
	// Platform is initialized in the Firebase project (Identity Toolkit's REST
	// API).
	IdentityToolkit string `yaml:"identity_toolkit,omitempty"`
	// Firestore and FirebaseRules are where fugaro update --firebase-project
	// ensures the Firebase project's Firestore database exists and deploys its
	// deny-all security rules (the Firestore and Firebase Rules REST APIs).
	Firestore     string `yaml:"firestore,omitempty"`
	FirebaseRules string `yaml:"firebase_rules,omitempty"`
	// IAMCredentials is where the launcher signs a run's budget token (signJwt).
	IAMCredentials string `yaml:"iam_credentials,omitempty"`
	// CloudAsset is where fugaro managed apply makes the whole-project
	// inventory read (Cloud Asset's SearchAllResources, Task 4.1a/4.5).
	CloudAsset string `yaml:"cloud_asset,omitempty"`
	NoAuth     bool   `yaml:"no_auth,omitempty"` // send no credentials (fakes only)
}

// Repo is an onboarded repository.
type Repo struct {
	// Provider is the git provider kind (config.Providers: github or
	// bitbucket), part of the repository's storage slug. Load fills an empty
	// one from the layer's defaults.git.provider, and Marshal leaves out one
	// equal to it; with no layer an empty one means the checkout's fugaro.yaml
	// git.provider decides. When both are set they must agree. repos is keyed by owner/name, so one local config holds
	// one provider per owner/name.
	Provider   string   `yaml:"provider,omitempty"`
	BaseBranch string   `yaml:"base_branch,omitempty"`
	Workflows  []string `yaml:"workflows"`
	// GitHubAppID is the repository's GitHub App, for GitHub
	// repositories. It is not a secret.
	GitHubAppID string `yaml:"github_app_id,omitempty"`
	// Vertex records that the repository's runs reach Vertex AI at all —
	// a chain of the project's own routing table that may serve it naming
	// Vertex — so fugaro update enables the Vertex AI API. fugaro update sets it, from
	// infra.RepoSpec.UsesVertex; with no table this record is itself the answer.
	Vertex bool `yaml:"vertex,omitempty"`
}

// PolicyRepos is every repository the config enrolls, as
// projectpolicy.DeriveOwnAccounts reads them: keyed by the repository as this
// file spells it (owner/name), each with the provider its own repos entry
// names. The derivation publishes each account's OWN allow_data_to, so it
// resolves the provider of every repository an account may name.
func (c *Config) PolicyRepos() map[string]projectpolicy.RepoAccount {
	if len(c.Repos) == 0 {
		return nil
	}
	out := make(map[string]projectpolicy.RepoAccount, len(c.Repos))
	for repo, r := range c.Repos {
		out[repo] = projectpolicy.RepoAccount{Provider: r.Provider}
	}
	return out
}

// UsesVertex reports whether any repository the config records uses
// Vertex AI.
func (c *Config) UsesVertex() bool {
	for _, r := range c.Repos {
		if r.Vertex {
			return true
		}
	}
	return false
}

// ErrMissing means there is no local config yet.
var ErrMissing = errors.New("no local fugaro config")

var (
	projectRE = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	regionRE  = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+$`)
	// machineTypeRE is a Cloud Build machine type (E2_HIGHCPU_8, e2-medium).
	machineTypeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	bucketRE      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$`)
	repoRE        = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	logViewRE     = regexp.MustCompile(`^projects/[a-z][a-z0-9-]{4,28}[a-z0-9]/locations/[a-z0-9-]+/buckets/[a-z0-9_-]+/views/[A-Za-z0-9_-]+$`)
	// registryHostRE captures the project of <region>-docker.pkg.dev/<project>.
	registryHostRE = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+-docker\.pkg\.dev/([a-z][a-z0-9-]{4,28}[a-z0-9])$`)
	appIDRE        = regexp.MustCompile(`^[0-9]{1,20}$`)
	memberRE       = regexp.MustCompile(`^(user|group|serviceAccount|domain):[^\s]+$`)
	emailRE        = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	// budgetAdminRE is a member that may hold roles on the Firebase
	// project: no domain: and no wildcard.
	budgetAdminRE = regexp.MustCompile(`^(user|group|serviceAccount):[^\s*]+$`)
	apiKeyRE      = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)
	// The batch block's own spellings. Each is the shape
	// internal/backend/batch requires of the same value — its
	// networkNameRE, subnetworkNameRE, envNameRE and secretNameRE — spelled
	// again here because this file is where an operator writes them and a
	// typo must fail at parse. Both sides fail closed; a value that passes
	// here and not there is refused by batch.New when the opener opens the
	// backend, which is the authoritative check.
	batchImageRE      = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(:[\w.-]{1,128}|@sha256:[a-f0-9]{64})$`)
	vmMachineTypeRE   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)
	bootImageRE       = regexp.MustCompile(`^projects/[a-z][a-z0-9-]{4,28}[a-z0-9]/global/images/family/[a-z0-9-]{1,63}$`)
	batchNetworkRE    = regexp.MustCompile(`^projects/[a-z][a-z0-9-]{4,28}[a-z0-9]/global/networks/[a-z0-9-]{1,63}$`)
	batchSubnetRE     = regexp.MustCompile(`^projects/[a-z][a-z0-9-]{4,28}[a-z0-9]/regions/[a-z][a-z0-9-]{0,62}/subnetworks/[a-z0-9-]{1,63}$`)
	batchEnvNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	batchSecretNameRE = regexp.MustCompile(`^projects/([a-z][a-z0-9-]{4,28}[a-z0-9])/secrets/([A-Za-z0-9_-]{1,255})(/versions/([A-Za-z0-9_-]{1,255}))?$`)
	signerRE          = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$`)
)

// configDir is $XDG_CONFIG_HOME/fugaro, else the platform's own config
// directory (UserDir): %APPDATA%\fugaro on Windows, ~/.config/fugaro
// elsewhere.
func configDir(getenv func(string) string) (string, error) {
	d, err := UserDir(getenv, runtime.GOOS, DirConfig)
	if err != nil {
		return "", fmt.Errorf("%w, so there is no project config directory; pass --config", err)
	}
	return filepath.Join(d, "fugaro"), nil
}

// ProjectsDir is where the project configs live:
// $XDG_CONFIG_HOME/fugaro/projects, else ~/.config/fugaro/projects.
func ProjectsDir(getenv func(string) string) (string, error) {
	d, err := configDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "projects"), nil
}

// ProjectPath is the project config of project name.
func ProjectPath(getenv func(string) string, name string) (string, error) {
	if !config.ProjectNameRE.MatchString(name) {
		return "", fmt.Errorf("%q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", name)
	}
	d, err := ProjectsDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, name+".yaml"), nil
}

// ReposFile is the local repo settings file of project name: the project's
// own name under the config home's projects/ directory, beside its project
// config. The path is a convention and nothing records it, so the file the
// owner edits and the file `fugaro update` publishes are the same one.
//
// The name is `<project>.repos.yaml`, and the dot is the whole of why: a
// project name is a-z, 0-9 and '-' (config.ProjectNameRE), so a file this one
// names can never be read back as a project config, and `Projects()` never
// lists it as a project of its own.
func ReposFile(getenv func(string) string, name string) (string, error) {
	if !config.ProjectNameRE.MatchString(name) {
		return "", fmt.Errorf("%q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", name)
	}
	d, err := ProjectsDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, name+".repos.yaml"), nil
}

// legacyPath is where the local config lived before project configs; it
// isn't read any more, only mentioned when there is no project config.
func legacyPath(getenv func(string) string) string {
	d, err := configDir(getenv)
	if err != nil {
		return ""
	}
	return filepath.Join(d, "config.yaml")
}

// Projects are the names of the project configs, sorted: every
// projects/<name>.yaml file whose <name> is a project name (backups,
// directories and other files are not project configs; a symlink to a
// regular file is one).
func Projects(getenv func(string) string) ([]string, error) {
	d, err := ProjectsDir(getenv)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(d)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".yaml")
		if !ok || !config.ProjectNameRE.MatchString(name) {
			continue
		}
		// A symlink counts when it leads to a regular file, as loading
		// it would follow it.
		if e.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(d, e.Name())); err != nil || !fi.Mode().IsRegular() {
				continue
			}
		} else if !e.Type().IsRegular() {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// LoadProject loads project name's config and its path. The file must
// hold name: <name>: a projects/<name>.yaml naming another project is
// refused rather than loaded as either.
func LoadProject(getenv func(string) string, name string) (*Config, string, error) {
	path, err := ProjectPath(getenv, name)
	if err != nil {
		return nil, "", err
	}
	c, err := load(getenv, path)
	if err != nil {
		return nil, path, err
	}
	if c.Name != name {
		return nil, path, fmt.Errorf("%s holds project %s, not %s: a project config's name: must be its file's name", path, c.Name, name)
	}
	return c, path, nil
}

// Load reads and validates the config at path.
func Load(path string) (*Config, error) { return load(os.Getenv, path) }

func load(getenv func(string) string, path string) (*Config, error) {
	data, err := ReadConfigFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w at %s: run fugaro setup to write it", ErrMissing, path)
	}
	if err != nil {
		return nil, err
	}
	return ParseAt(getenv, path, data)
}

// ParseAt is Load over data instead of what path holds now.
func ParseAt(getenv func(string) string, path string, data []byte) (*Config, error) {
	c, err := ParseJoined(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.FillRepoDefaults(layerProviderFor(getenv, path, c.Name, c.GCPProject))
	return c, nil
}

// BaseImage is the base image for base kind kind, "" when the config has
// none.
func (c *Config) BaseImage(kind string) string { return c.BaseImages[kind] }

var baseImageNameRE = regexp.MustCompile(`/fugaro-([a-z0-9-]+)(:[A-Za-z0-9._-]+)?(@sha256:[0-9a-f]{64})?$`)

// BaseImageNameKind is the base kind a ref's repository name says
// (fugaro-<kind>), "" when it names none.
func BaseImageNameKind(ref string) string {
	if m := baseImageNameRE.FindStringSubmatch(ref); m != nil && slices.Contains(config.Bases, m[1]) {
		return m[1]
	}
	return ""
}

// ParseBaseImageFlag reads one fugaro update --base-image value: KIND=IMAGE, or
// a bare IMAGE whose repository name says the kind (fugaro-<kind>, as in
// ghcr.io/dimipaun/fugaro-go:1 or <registry>/fugaro-base/fugaro-web-node:dev-abc).
func ParseBaseImageFlag(v string) (kind, ref string, err error) {
	if k, r, ok := strings.Cut(v, "="); ok {
		kind, ref = k, r
		if !slices.Contains(config.Bases, kind) {
			if slices.Contains(config.LegacyBaseKinds, kind) {
				return "", "", fmt.Errorf("--base-image %q: %q is not a base kind (%s): %s was removed in 0.7.0 (%s)", v, kind, strings.Join(config.Bases, ", "), kind, config.MigrationDoc)
			}
			return "", "", fmt.Errorf("--base-image %q: %q is not a base kind (%s)", v, kind, strings.Join(config.Bases, ", "))
		}
	} else if m := baseImageNameRE.FindStringSubmatch(v); m != nil && slices.Contains(config.Bases, m[1]) {
		kind, ref = m[1], v
	} else {
		return "", "", fmt.Errorf("--base-image %q: cannot tell which base kind it is for; write KIND=IMAGE (kinds: %s) or use an image named fugaro-<kind>", v, strings.Join(config.Bases, ", "))
	}
	if ref == "" || strings.ContainsAny(ref, " \t\r\n") {
		return "", "", fmt.Errorf("--base-image %q: %q is not an image reference", v, ref)
	}
	return kind, ref, nil
}

// oldBaseImageKey is the refusal of a local config of before base images were
// per kind, with the line to edit made out of its own value.
func oldBaseImageKey(ref string) string {
	if ref == "" {
		ref = "<image>"
	}
	return fmt.Sprintf("local config: `base_image: %[1]s` is now `base_images: {base: %[1]s}`: there is one base image per base kind (%s); edit that line",
		ref, strings.Join(config.Bases, ", "))
}

// legacyBaseImageKey refuses a base_images key: one of config.LegacyBaseKinds
// (go, web-node, java-services) names the 0.7.0 removal and its fix; any
// other unknown kind just says it is unknown, since it was never a real base
// and never a thing the 0.7.0 cut removed.
func legacyBaseImageKey(kind string) string {
	if !slices.Contains(config.LegacyBaseKinds, kind) {
		return fmt.Sprintf("base_images.%s: unknown base kind %q (%s)", kind, kind, strings.Join(config.Bases, ", "))
	}
	return fmt.Sprintf("base_images.%s: the go, web-node and java-services bases were removed in 0.7.0; delete the line and run fugaro image refresh in each repository's checkout, which copies fugaro-base and records base_images.base (%s)", kind, config.MigrationDoc)
}

// oldProjectKey is the refusal of a local config of before project
// configs, whose project: was the GCP project.
const oldProjectKey = "local config: `project:` is now `gcp_project:`, and the file lives at projects/<name>.yaml with name: <name>; see docs/m9-budget-and-dashboard/spec.md §13.1"

// oldMailboxKeychainItem refuses the shape decision 9 replaced: one item name
// for the project, where the block now holds one per pairing. It is read off
// the raw document for the reason oldProjectKey is: decoded into the map the
// field is now, a scalar is yaml's own type error, which says nothing about
// what to do — and there is no shim to write, because a single name names no
// pairing and which phone's key it held is exactly what it does not say
// (pre-1.0, no compatibility).
func oldMailboxKeychainItem(mailbox *yaml.Node) string {
	if mailbox.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(mailbox.Content); i += 2 {
		k, v := mailbox.Content[i], mailbox.Content[i+1]
		if k.Value != "keychain_item" || v.Kind == yaml.MappingNode || v.Tag == "!!null" {
			continue
		}
		return fmt.Sprintf("local config: `mailbox.keychain_item: %s` is now one item per pairing — a mapping of the uid `fugaro pair` wrote (m~…) to the OS keychain item's name; run `fugaro pair` and record the item name it prints, and delete that line", v.Value)
	}
	return ""
}

// foldLegacyLists rewrites a version-1 document's `terraform` block into the
// spelling this release reads: `launchers` becomes `operators` and `operators`
// becomes `admins` (ConfigVersion).
//
// It is the ONE place the two spellings are told apart, and it does so from the
// document's own version rather than from the keys it carries: a version-1
// document's `operators` is the ADMINS (and its `launchers` the operators),
// whichever of the two keys it happens to carry, so reading it by "which keys
// are here" would take a version-1 roster of admins for this version's
// operators — the exact misread the version exists to prevent. A document at
// this version or newer is returned untouched, and one whose `terraform` block
// holds neither key has nothing to move either way.
//
// It works on the parsed YAML tree, not on text and not on the typed struct:
// the rewrite is two key names, the comments and the rest of the document are
// nobody's business here, and a document whose `terraform` block is not a
// mapping (or whose `launchers` is written twice) is left for the typed decode
// to refuse with its own message.
func foldLegacyLists(data []byte, top map[string]yaml.Node) ([]byte, error) {
	if documentVersion(top) >= 2 {
		return data, nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return data, nil // not YAML at all: the typed decode says so, in its own words
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	block := mappingValue(root.Content[0], "terraform")
	if block == nil || block.Kind != yaml.MappingNode {
		return data, nil
	}
	moved := false
	for i := 0; i+1 < len(block.Content); i += 2 {
		switch block.Content[i].Value {
		case "launchers":
			block.Content[i].Value = "operators"
			moved = true
		case "operators":
			block.Content[i].Value = "admins"
			moved = true
		}
	}
	if !moved {
		return data, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// foldLegacyMemberAccounts rewrites a version-2 document's member table into
// the spelling this release reads: each `workspace_members.<name>.job_service_accounts`
// entry, which was a service account address, becomes an entry carrying that
// address and the repositories it is a job of (ConfigVersion, R6, D2992).
//
// It writes NO repositories, and that restraint is the whole of its judgement:
// a version-2 file names the member's accounts and never which job each is, so
// the fold states the pair with the second half empty rather than filling it
// from the repositories the member contributes. Copying those would hand an
// account a reach its owner never declared — the shared project job is exactly
// the case where the two differ — and the fold's one job is to read an old
// document in the shape this release reads it, never to decide anything the old
// document did not say. An entry that is already a mapping is left as it is, so
// a document whose `version` is behind while its table is already this shape —
// a hand-written file, or one a future release writes — keeps what it wrote.
//
// Like the version-1 fold it works on the parsed YAML tree: the rewrite is the
// shape of one list, the comments and the rest of the document are nobody's
// business here, and an entry that is not a string is left for the typed decode
// to refuse with its own message.
func foldLegacyMemberAccounts(data []byte, top map[string]yaml.Node) ([]byte, error) {
	if documentVersion(top) >= 3 {
		return data, nil
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return data, nil // not YAML at all: the typed decode says so, in its own words
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	members := mappingValue(root.Content[0], "workspace_members")
	if members == nil || members.Kind != yaml.MappingNode {
		return data, nil
	}
	moved := false
	for i := 0; i+1 < len(members.Content); i += 2 {
		entry := members.Content[i+1]
		if entry.Kind != yaml.MappingNode {
			continue
		}
		accounts := mappingValue(entry, "job_service_accounts")
		if accounts == nil || accounts.Kind != yaml.SequenceNode {
			continue
		}
		for j, a := range accounts.Content {
			if a.Kind != yaml.ScalarNode || a.Tag != "!!str" {
				continue
			}
			accounts.Content[j] = &yaml.Node{
				Kind: yaml.MappingNode,
				Tag:  "!!map",
				Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Tag: "!!str", Value: "account"},
					a,
				},
			}
			moved = true
		}
	}
	if !moved {
		return data, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// documentVersion is the `version` a document states, or 0 when it states none
// and when the document itself could not be read.
func documentVersion(top map[string]yaml.Node) int {
	n, ok := top["version"]
	if !ok {
		return 0
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return 0
	}
	return v
}

// mappingValue is the value node of key in a YAML mapping node, or nil when the
// mapping does not carry it. A key written twice answers with its last value,
// which is what a YAML reader would take; the fold above only asks whether a
// key is there at all.
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// WrittenPauseSwitch answers whether a document's `pause` block writes the
// retired `mode` member, the word it says, and whether the block already writes
// the `on_exhausted` list that replaced it (T1 of docs/credsrv-on-exhausted/).
// It reads the document's own text and nothing else — no validation, no
// defaults — because its caller is `fugaro update`'s rewrite of the file, which
// must answer before the config it read has been written.
//
// A document with no pause block, one whose block writes no `mode`, or one that
// is not YAML at all answers ("", false, false): there is no member for the
// update to take out.
func WrittenPauseSwitch(data []byte) (word string, listed, ok bool) {
	var top map[string]yaml.Node
	if yaml.Unmarshal(data, &top) != nil {
		return "", false, false
	}
	block, has := top["pause"]
	if !has || block.Kind != yaml.MappingNode {
		return "", false, false
	}
	mode := mappingValue(&block, "mode")
	if mode == nil || mode.Kind != yaml.ScalarNode {
		return "", false, false
	}
	return mode.Value, mappingValue(&block, "on_exhausted") != nil, true
}

// foldRetiredPauseSwitch reads the block's retired `mode` switch as the member
// this release reads in its place: `mode: off` becomes the one-step
// `on_exhausted: [halt]` list, and a written `mode: on` — the pausing an absent
// member already means — becomes nothing at all. It is applied to the decoded
// block, the other folds' pattern, and the member is left in the struct so a
// document that still writes it loads.
//
// It exists so that the config's own readers and the publish see the one policy
// the published node carries (the block's doc): a file held with `mode: off`
// would otherwise reach the publisher as a `mode` the migrated node no longer
// carries (pauseForPublish carries the file's member onto the node), and the
// publish that followed would put the retired switch back into the node the
// migration exists to take it out of. A block that writes the list as well keeps
// its list: the list is the member this release reads.
//
// A word this release does not know is left where it is, because it is not this
// fold's to judge: ValidPause refuses it by name, in the document's own key.
func foldRetiredPauseSwitch(c *Config) {
	if c == nil || c.Pause == nil || c.Pause.Mode == "" {
		return
	}
	if c.Pause.Mode == projectpolicy.PauseModeOff && len(c.Pause.OnExhausted) == 0 {
		c.Pause.OnExhausted = []string{projectpolicy.PauseStepHalt}
	}
	c.Pause.Mode = ""
}

// The local loader's own values, which Parse leaves in place for a file that
// sets the key nowhere. They are named because the settings registry cites
// them in the DEFAULT column (spec §2.4): the row for one of these keys is the
// value a run gets, not an "unset means" sentence.
const (
	DefaultMaxParallel      = 20
	DefaultBuildMachineType = "E2_HIGHCPU_8"
	// DefaultIssuesNudgeAfterDays and DefaultIssuesNudgeRecurrence are the
	// thresholds the Issues section's nudge firms up at (T-IS15): a week, and
	// a third occurrence. The week is long enough that an issue a person
	// filed and is still waiting on has visibly aged rather than merely
	// arrived, and the third occurrence is the first count at which a
	// recurrence is a pattern rather than a coincidence.
	DefaultIssuesNudgeAfterDays  = 7
	DefaultIssuesNudgeRecurrence = 3
)

// Parse decodes the config strictly, applies defaults and validates it. A list
// or map used as a key beside a merge key panics yaml.v3's decode, even into a
// typed struct; it is a refusal here.
func Parse(data []byte) (c *Config, err error) {
	if derr := yamledit.SafeDecode(func() error { c, err = parse(data); return nil }); derr != nil {
		return nil, fmt.Errorf("local config: %w", derr)
	}
	return c, err
}

func parse(data []byte) (*Config, error) {
	var top map[string]yaml.Node
	if yaml.Unmarshal(data, &top) == nil {
		if _, ok := top["project"]; ok {
			return nil, errors.New(oldProjectKey)
		}
		if n, ok := top["base_image"]; ok {
			return nil, errors.New(oldBaseImageKey(n.Value))
		}
		if n, ok := top["mailbox"]; ok {
			if msg := oldMailboxKeychainItem(&n); msg != "" {
				return nil, errors.New(msg)
			}
		}
	}
	folded, err := foldLegacyLists(data, top)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	// A fact the `batch:` block no longer carries is dropped before the strict
	// decode, so a block an un-updated machine still holds loads (R21, BR23).
	folded, err = foldRetiredBatchFacts(folded)
	if err != nil {
		return nil, err
	}
	folded, err = foldRetiredRepoSwitch(folded)
	if err != nil {
		return nil, err
	}
	// A repository names no account of its own any more (D3806): the key is
	// dropped before the strict decode, so a file that still writes it loads and
	// the key is ignored.
	folded, err = foldRetiredRepoAccounts(folded)
	if err != nil {
		return nil, err
	}
	// The per-repository served facts are retired too (D3932): they feed no job,
	// so a file that still writes them loads and both keys are ignored.
	folded, err = foldRetiredServedFacts(folded)
	if err != nil {
		return nil, err
	}
	// The version folds read the version from `top`, the document as it was
	// written, and not from each other's output: one document's version is one
	// fact, and it is what tells every shape in it from the shape this release
	// writes.
	folded, err = foldLegacyMemberAccounts(folded, top)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	folded, retiredEscalation, err := foldRetiredEscalation(folded)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	folded, retiredGrades, err := foldRetiredGrades(folded)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(folded))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	// The document's own version, read before the fills below overwrite it:
	// it is the one thing at this depth that tells the owner's file from the
	// published copy (see the note under the version stamp).
	fileVersion := c.Version
	c.retiredEscalation, c.retiredGrades = retiredEscalation, retiredGrades
	if c.Version == 0 {
		c.Version = 1 // the first spelling: a document that says nothing is version 1's
	}
	if c.Version > ConfigVersion {
		// Refused by name rather than guessed at, and the sentence names the
		// one command that settles it, exactly as the policy node's own floor
		// does: a newer document's shape is that release's to read, and this
		// binary's guess at it is the misread ConfigVersion exists to prevent.
		return nil, fmt.Errorf("local config: version %d is newer than the %d this Fugaro writes: upgrade Fugaro (brew upgrade dimipaun/tap/fugaro), then run fugaro update", c.Version, ConfigVersion)
	}
	c.Version = ConfigVersion
	if ps := config.CraftModelBesideModels(c.Crafts, c.Engines); len(ps) > 0 {
		var errs []error
		for _, p := range ps {
			errs = append(errs, fmt.Errorf("local config: %s: %s", p.Path, p.Message))
		}
		return nil, errors.Join(errs...)
	}
	config.FillCraftModels(&c.Crafts, c.Engines)
	// The old cache keys draw their note in the owner's own file and nowhere
	// else: the published copy keeps them as the multipliers they are by
	// design (D2646 as amended), so a note on every read of it would be noise
	// about a document nobody may edit. What tells the two apart here is the
	// version: every shared document is SharedVersion, because Shared stamps
	// it and every reader of a published copy (internal/cli's ParseShared,
	// which is also how the cached one is read) takes nothing else, while a
	// local file this release has written is ConfigVersion. A local file still
	// at version 1 reads as the published copy and stays quiet: SA4.2's
	// migration renames its key and prints its own line for it.
	if err := c.foldCacheSpellings(fileVersion != SharedVersion); err != nil {
		return &c, err
	}
	if c.MaxParallel == 0 {
		c.MaxParallel = DefaultMaxParallel
	}
	if c.Build.MachineType == "" {
		c.Build.MachineType = DefaultBuildMachineType
	}
	// A written `max_bytes: 0` (and a written `max_bytes:` with nothing under
	// it) is refused while the decoded block cannot tell it from the absent
	// member: absent means the 2 MiB default, so the zero a decode leaves is
	// this block's one *wider* answer and a file that wrote it would silently
	// raise the cap to its ceiling. The node's decode reads the same member off
	// its own document for the same reason (decodeBinaries), and the two
	// spellings are told apart the same way there.
	if blk, ok := top["binaries"]; ok && c.Binaries != nil && c.Binaries.MaxBytes == 0 && mappingValue(&blk, "max_bytes") != nil {
		return nil, fmt.Errorf("local config: %v", projectpolicy.ValidBinariesMaxBytes(c.Binaries.MaxBytes))
	}
	c.pruneExcludeUUIDs()
	if err := c.validate(); err != nil {
		return &c, err
	}
	// The pause block's retired switch is read as what replaced it once the
	// block has been judged, so the two spellings are one policy for every
	// reader of the config and for the publish (foldRetiredPauseSwitch).
	foldRetiredPauseSwitch(&c)
	return &c, c.checkRegistryHostProject()
}

// checkRegistryHostProject refuses a registry_host naming another GCP
// project than the file's own gcp_project: the file must be consistent.
func (c *Config) checkRegistryHostProject() error {
	if m := registryHostRE.FindStringSubmatch(c.RegistryHost); m != nil && m[1] != c.GCPProject {
		return fmt.Errorf("local config: registry_host %q names GCP project %s, not %s", c.RegistryHost, m[1], c.GCPProject)
	}
	return nil
}

// profileNames is the config's profile names, sorted (a map's range is
// random, so the errors below would otherwise come out in a different order
// on each read).
func profileNames(profiles map[string]config.JobProfile) []string {
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ReviewFloorPolicy is the owner's floor in the policy package's vocabulary:
// the form `fugaro project policy publish` writes into the node, and nil when
// the file sets no floor — the key left out and an empty object alike, which
// is what leaves the published node without the member. The rule itself is
// policy.ParseFloor, the one the node's own decoder applies, so the file the
// operator writes and the node the runner reads cannot disagree about what a
// written floor means.
//
// A name outside either vocabulary is an error rather than a value dropped:
// the floor is a minimum, so a level lost on the way to the node would be a
// run reviewing less than the file says, which is the direction this key must
// never move.
func (c *Config) ReviewFloorPolicy() (map[rigor.Rigor][]policy.Level, error) {
	return policy.ParseFloor(c.ReviewFloor)
}

// VerifierAccountsEffective is the one keep rule both writers of the verifier
// list apply (C3.9g3, D1075): this file's list when it states one — a written
// empty list included, which is how the route is turned off on purpose — and
// the published node's otherwise.
//
// It is stated here, beside the field, because the two writers are in two
// packages: the publisher that builds the policy node (`fugaro project policy
// publish`, and the migration beside it) and C3.9g1's writer, which hands the
// list to the service's own variable and would otherwise render that variable
// null from a config that merely predates the key. Either, on its own, would
// empty a verify route another machine set up, from a machine whose file says
// nothing about the list at all.
func (c *Config) VerifierAccountsEffective(published []string) []string {
	if c.VerifierAccounts != nil {
		return *c.VerifierAccounts
	}
	return published
}

// ImageCatalogEffective is the keep rule for the image catalog, stated here
// beside the field for the verifier list's reason (D1140, D1156): this file's
// catalog when it writes one — a written catalog with no entry included, which
// is how a published one is taken away on purpose — and the published node's
// otherwise.
//
// A nil answer is the whole of the answer, and not an empty catalog: the
// publisher omits the key when the effective catalog names no entry, so a
// project with no catalog has a node byte for byte what it had before the key
// existed and no launcher of an older CLI meets the key's skew (D1156). That
// is why the two halves cannot be spelled as one field: "this file says
// nothing" must keep the node's catalog, and "this file says nothing is in
// it" must take it away.
func (c *Config) ImageCatalogEffective(published *config.Catalog) *config.Catalog {
	effective := published
	if c.ImageCatalog != nil {
		effective = c.ImageCatalog
	}
	if effective == nil || len(effective.Entries) == 0 {
		return nil
	}
	return effective
}

// ImageMapEffective is the keep rule for the repo-to-image map, stated here
// beside the field for the catalog's reason (D1906): this file's map when it
// writes one — a written map with no entry included, which is how a published
// one is taken away on purpose — and the published node's otherwise.
//
// A nil answer is the whole of the answer, as it is for the catalog: the
// publisher omits the key when the effective map names no entry, so a project
// that maps nothing has a node byte for byte what it had before the key
// existed. The two halves cannot be one field for the same reason: "this file
// says nothing" must keep the node's map, and "this file says nothing is
// mapped" must take it away.
func (c *Config) ImageMapEffective(published map[string]string) map[string]string {
	effective := published
	if c.ImageMap != nil {
		effective = c.ImageMap
	}
	if len(effective) == 0 {
		return nil
	}
	return effective
}

// WorkflowImagesEffective is the published workflow-to-image map with this
// file's entries set over it and the ones this run takes away left out; nil
// when no entry is left. A written map with no entry takes the whole one away.
func (c *Config) WorkflowImagesEffective(published map[string]string) map[string]string {
	if c.WorkflowImages != nil && len(c.WorkflowImages) == 0 {
		return nil
	}
	out := make(map[string]string, len(published)+len(c.WorkflowImages))
	maps.Copy(out, published)
	maps.DeleteFunc(out, func(key, entry string) bool { return c.workflowGone[key] == entry })
	maps.Copy(out, c.WorkflowImages)
	if len(out) == 0 {
		return nil
	}
	return out
}

// MapWorkflowImage sets one workflow_images entry this run worked out from the
// repository itself. The maps are replaced, never edited: copies share them.
func (c *Config) MapWorkflowImage(key, entry string) {
	c.TakeWorkflowImage(key, entry)
	c.workflowMapped = withKey(c.workflowMapped, key, true)
}

// TakeWorkflowImage sets one workflow_images entry to the value another machine
// published.
func (c *Config) TakeWorkflowImage(key, entry string) {
	c.WorkflowImages = withKey(c.WorkflowImages, key, entry)
}

// DropWorkflowImage takes one workflow_images entry out of this config and out
// of the map the next publish of this value writes, unless the published value
// is no longer the one the drop was judged at.
func (c *Config) DropWorkflowImage(key, published string) {
	if _, ok := c.WorkflowImages[key]; ok {
		next := maps.Clone(c.WorkflowImages)
		delete(next, key)
		if len(next) == 0 {
			next = nil // an empty map would take every machine's entries away
		}
		c.WorkflowImages = next
	}
	c.workflowGone = withKey(c.workflowGone, key, published)
}

// WorkflowImageMapped is whether this run mapped the key itself.
func (c *Config) WorkflowImageMapped(key string) bool { return c.workflowMapped[key] }

func withKey[V any](m map[string]V, key string, v V) map[string]V {
	next := maps.Clone(m)
	if next == nil {
		next = map[string]V{}
	}
	next[key] = v
	return next
}

// RepoImagesEffective is the repository-to-image map the project serves a
// repository's image from, and which member it read it from (R2, D3372).
//
// The order is R2's: any repo_images wins over any image_map, this file's
// first and then the node's; the legacy map — this file's first, then the
// node's — is read only when neither place carries repo_images. The node's half
// is projectpolicy.Policy.EffectiveRepoImages, so the rule is written once and
// the credentials service and the image selection cannot disagree with this
// reader about which member a node serves.
//
// fromRepoImages says which half the answer is: true when the keys are
// provider/owner/name (repo_images) and false when they are bare repository
// names (image_map). A caller fills exactly one of catalog.ImageRequest's
// RepoImages and LegacyMap from it. A written repo_images with no entry is this
// file taking the node's map away on purpose, exactly as ImageMapEffective's
// written-empty map does for the old member, so the answer is then empty with
// fromRepoImages true and no legacy map is read.
func (c *Config) RepoImagesEffective(published *projectpolicy.Policy) (images map[string]string, fromRepoImages bool) {
	if c.RepoImages != nil {
		return c.RepoImages, true
	}
	if node, ok := published.EffectiveRepoImages(); ok {
		return node, true
	}
	var legacy map[string]string
	if published != nil {
		legacy = published.ImageMap
	}
	return c.ImageMapEffective(legacy), false
}

// CloneURLsEffective is the keep rule for the clone URLs (SD5, D842, D844): the
// block this file states when it writes one — a written block with no entry
// included, which is how a published one is taken away on purpose — and the
// published node's otherwise.
//
// The second half is what makes the import's refusal harmless: a machine whose
// file predates the block, or an owner who declined the import, publishes the
// node's own entries rather than dropping them, so the node is left exactly as
// it was (§6.4's "a declined import leaves the file and the node exactly as
// they were"). A nil answer is the whole of the answer, as it is for the image
// map: the publisher omits the key when the effective block names no entry, so
// a project that gives no repository a URL has a node byte for byte what it had
// before the key existed. The two halves cannot be one field for the image
// map's reason: "this file says nothing" must keep the node's block, and "this
// file says nothing is in it" must take it away.
func (c *Config) CloneURLsEffective(published map[string]string) map[string]string {
	effective := published
	if c.CloneURLs != nil {
		effective = c.CloneURLs
	}
	if len(effective) == 0 {
		return nil
	}
	return effective
}

// BinariesEffective is the keep rule for the binaries block (AR1, D987): the
// block this file states when it writes one, and the published node's when it
// says nothing. The second half is what leaves a machine whose config predates
// the key — a teammate's, a CI box's, an operator's second laptop — publishing
// the node's own grant rather than a node that admits nothing and holds every
// admitted binary to the ceiling again: the block is the owner's own word about
// the bytes a run may add, and a publish must not widen the project's other
// machines by saying nothing.
//
// A written block that states no member is the other direction, and it is the
// one spelling that takes a published grant away on purpose (D987): nil, so
// the publisher writes a node with no block at all — which is what the
// database would keep of an empty list anyway, so the written-empty spelling
// is this file's and never the node's, and the node it leaves is the node a
// project that never set one has. A written block with a member in it (the
// globs, a lowered cap) is published as it stands.
func (c *Config) BinariesEffective(published *projectpolicy.Binaries) *projectpolicy.Binaries {
	if c.Binaries == nil {
		return published
	}
	if len(c.Binaries.Allow) == 0 && c.Binaries.MaxBytes == 0 {
		return nil
	}
	return c.Binaries
}

// ReportsCommitEffective is the keep rule for the designated repository
// (R14, D987): the block this file states when it writes one, and the
// published node's when it says nothing. The second half is what leaves a
// machine whose config predates the key — a teammate's, a CI box, an
// operator's second laptop — publishing the node's own designation rather than
// a node that designates nothing and stops the project's reports from being
// committed at all: the designation is the owner's own word about where the
// project's reports land, and a publish must not take it away by saying
// nothing.
//
// A written block that states no member is the other direction, and it is the
// one spelling that takes a published designation away on purpose: nil, so the
// publisher writes a node with no member at all, which is the node a project
// that never designated a repository has and the node whose runs commit no
// report anywhere. A written block naming a repository is published as it
// stands, its folder included.
func (c *Config) ReportsCommitEffective(published *projectpolicy.ReportsCommit) *projectpolicy.ReportsCommit {
	if c.ReportsCommit == nil {
		return published
	}
	if c.ReportsCommit.SetsNothing() {
		return nil
	}
	return c.ReportsCommit
}

// OrchestratorDeadlinesEffective is the node's `orchestrator_deadlines`: this
// file's members, and the published node's for each one the file leaves out.
func (c *Config) OrchestratorDeadlinesEffective(published *projectpolicy.OrchestratorDeadlines) *projectpolicy.OrchestratorDeadlines {
	var out projectpolicy.OrchestratorDeadlines
	if published != nil {
		out = *published
	}
	if d := c.OrchestratorDeadlines; d != nil {
		out.Ready = cmp.Or(d.Ready, out.Ready)
		out.Running = cmp.Or(d.Running, out.Running)
		out.Review = cmp.Or(d.Review, out.Review)
		out.Landing = cmp.Or(d.Landing, out.Landing)
	}
	if out == (projectpolicy.OrchestratorDeadlines{}) {
		return nil
	}
	return &out
}

// ConfigMirrorEffective is ReportsCommitEffective's rule for the mirror.
func (c *Config) ConfigMirrorEffective(published *projectpolicy.ConfigMirror) *projectpolicy.ConfigMirror {
	if c.ConfigMirror == nil {
		return published
	}
	if c.ConfigMirror.SetsNothing() {
		return nil
	}
	return c.ConfigMirror
}

// BakeReposEffective is the keep rule for the bake switch (D1901): this file's
// answer when it writes one, and the published node's otherwise — so a machine
// whose config predates the key does not publish a node that turns baking off
// for the project. A written true and an absent member are the same statement
// to every reader (projectpolicy.Policy.BakesRepos), so the answer is a
// pointer and the publisher writes what it is given, omitting the member when
// the answer is nil.
func (c *Config) BakeReposEffective(published *bool) *bool {
	if c.BakeRepos != nil {
		return c.BakeRepos
	}
	return published
}

// TriageEffective is the keep rule for the triage switch, stated here beside
// the field for the verifier list's and the catalog's reason (D1854): this
// file's answer when it writes one, and the published node's otherwise — so a
// machine whose config predates the key does not publish a node that turns the
// judge back on for every run of the project. The cost of the other reading is
// the floor's: a machine whose config says nothing about the stage would be
// undoing a decision the owner made.
//
// The answer is a pointer for the bake switch's reason: absent and true are one
// statement to every reader (config.Agent.TriageOn reads an absent key as on in
// the two modes that triage at all), so only a written false has anything to
// say and the publisher omits the member when the answer is nil.
func (c *Config) TriageEffective(published *bool) *bool {
	if c.Triage != nil {
		return c.Triage
	}
	return published
}

// ReviewAgainstTaskEffective is the keep rule for the review-against-task
// switch, stated here beside the field for the triage switch's reason (R7 of
// docs/review-against-task/, D2935): this file's answer when it writes one, and
// the published node's otherwise — so a machine whose config predates the key
// does not publish a node that turns the check back on for every run of the
// project. The cost of the other reading is the triage switch's: a machine
// whose config says nothing about the check would be undoing a decision the
// owner made, and the decision here is the one that holds a pull request back
// to the work it was asked for.
//
// The answer is a pointer for the triage switch's reason: absent and on are one
// statement to every reader (config.Agent.ReviewAgainstTaskOn reads an absent
// key as on), so only a written answer has anything to say and the publisher
// omits the member when the answer is nil. A written true is not the same
// statement as an absent key here the way it is for the bake switch, because
// the node may hold a false: a repository's own true is what turns the check
// back on under it (policy.Merge), and the owner's own file states that for the
// whole project (D2935).
func (c *Config) ReviewAgainstTaskEffective(published *bool) *bool {
	if c.ReviewAgainstTask != nil {
		return c.ReviewAgainstTask
	}
	return published
}

// PersonalWorkspaceTokensEffective is the keep rule for the member's switch for
// the personal half of a workspace's credentials, stated here beside the field
// for the triage switch's reason (R9 of docs/workspace-credentials/, WC6,
// D2972): this file's answer when it writes one, and the published node's
// otherwise — so a machine whose config predates the key does not publish a
// node that turns the personal half off for every run of the project. The cost
// of the other reading is the switch's own: the member's admin turned the half
// on for the whole project, and a publish from a teammate's machine whose config
// never carried the key would silently take it away from every run.
//
// The answer is a pointer for the triage switch's reason read the other way
// round: absent is OFF (projectpolicy.PersonalWorkspaceTokensOn reads an absent
// member as off), so a written false and an absent key are one statement to the
// enforcer, and the only statement the publisher must carry is a written true —
// which it writes as a member, while a config and a node that both say nothing
// publish no member at all.
func (c *Config) PersonalWorkspaceTokensEffective(published *bool) *bool {
	if c.PersonalWorkspaceTokens != nil {
		return c.PersonalWorkspaceTokens
	}
	return published
}

// SubscriptionSpreadEffective is the keep rule for the pools' subscription
// switch (F22, D1622, D1636), stated here beside the field for the triage
// switch's reason and one of its own: this file's answer when the owner wrote
// one, and the published node's otherwise, so a machine whose config says
// nothing about it does not publish a node that turns off — for every teammate,
// and for the runs in flight while `fugaro update` republishes the node — a
// spread the owner turned on somewhere else. The cost of the other reading is
// the triage switch's: the switch is what makes a pool of two or more
// subscriptions serve anything at all (D1622), so a publish that invented an
// "off" for it would take a project's pools away from its runs.
//
// A written false is the owner's own "no" and is kept as the value it is, which
// is what the pointer on both sides is for: the two are different facts here,
// since the field's own default is off and a written false is a decision, and a
// config and a node that both say nothing publish no member at all.
func (c *Config) SubscriptionSpreadEffective(published *bool) *bool {
	if c.SubscriptionSpread != nil {
		return c.SubscriptionSpread
	}
	return published
}

// RetireRelease2Members takes the members release 2 retires out of this
// installation's own config and reports whether it removed any (X3, R25).
//
// The config's members are the ones `fugaro update` owns end to end, so they
// leave the file it writes; the published node's are emptied in place instead
// (projectpolicy's migration), because a release-1 image and a paused run that
// resumes on one still read it (F63). What it clears is the spread switch, the
// cascade's fallback and wait threshold, and the account-stage keys: the
// threshold is a value no rule this release ships acts on (PL8), the fallback is
// the key the chain now carries (R4), and the per-stage account choice is what a
// pool's own rule replaces (D3171) — the publish copies it from this file, so a
// file that keeps it keeps writing a node release 2 emptied.
//
// The cascade block is dropped whole when those two were all it stated: an
// empty block and an absent key are one statement to the publisher's keep rule
// (credentialsStated), so a file that writes neither keeps the node's block,
// which is the cascade's own rule.
func (c *Config) RetireRelease2Members() bool {
	changed := false
	if c.SubscriptionSpread != nil {
		c.SubscriptionSpread = nil
		changed = true
	}
	if c.CredentialCascade != nil && (c.CredentialCascade.Fallback != "" || c.CredentialCascade.WaitThreshold != "") {
		c.CredentialCascade.Fallback = ""
		c.CredentialCascade.WaitThreshold = ""
		changed = true
		if !cascadeStated(c.CredentialCascade) {
			c.CredentialCascade = nil
		}
	}
	if len(c.ClaudeAccountStages) > 0 {
		c.ClaudeAccountStages = nil
		changed = true
	}
	return changed
}

// StripCredentialLists removes the per-credential repository lists from this
// installation's own config and returns how many it removed: an account's, a
// provider's, the OAuth token copy's and a chain source's admit. Reach is
// allow_repos now, so a list left here is read by nothing. Every other
// secret's allow_data_to is its own gate and stays.
func (c *Config) StripCredentialLists() int {
	n := 0
	for k, a := range c.ClaudeAccounts {
		if len(a.AllowDataTo) > 0 {
			a.AllowDataTo = nil
			c.ClaudeAccounts[k] = a
			n++
		}
	}
	for k, p := range c.Providers {
		if len(p.AllowDataTo) > 0 {
			p.AllowDataTo = nil
			c.Providers[k] = p
			n++
		}
	}
	if s, ok := c.ProjectSecrets[config.ClaudeOAuthToken]; ok && len(s.AllowDataTo) > 0 {
		s.AllowDataTo = nil
		c.ProjectSecrets[config.ClaudeOAuthToken] = s
		n++
	}
	for i := range c.ModelRouting {
		for j := range c.ModelRouting[i].Chain {
			if len(c.ModelRouting[i].Chain[j].Admit) > 0 {
				c.ModelRouting[i].Chain[j].Admit = nil
				n++
			}
		}
	}
	return n
}

// cascadeStated reports whether the cascade block still states any member after
// the two release 2 retires, the publisher's own question (project_cmd.go's
// credentialsStated) asked of the block as it now stands.
func cascadeStated(c *projectpolicy.Credentials) bool {
	if c == nil {
		return false
	}
	if c.Backoff != nil && (c.Backoff.Initial != "" || c.Backoff.Cap != "") {
		return true
	}
	return c.StopAfterExhaustionPerWindow != nil || c.ConcurrencyPerToken != nil
}

// OrchestratorEffective is the keep rule for the orchestrator block, stated
// here beside the field for the verifier list's and the catalog's reason
// (D1239, D1234): this file's block when it writes one that sets a key, and the
// published node's otherwise.
//
// The two spellings of a block that sets nothing — the key absent and a written
// block with no member under it — are one statement here (SetsNothing), which
// is the one place this rule parts from the catalog's: a written empty catalog
// takes the node's away, and a written empty block keeps it. A guardrail is a
// ceiling, so the node's own is never lifted by a file that says nothing about
// it, and no file can empty it: the only way a published cap moves is down.
func (c *Config) OrchestratorEffective(published *policy.Orchestrator) *policy.Orchestrator {
	if c.Orchestrator == nil || c.Orchestrator.SetsNothing() {
		return published
	}
	return c.Orchestrator
}

// craftNameProblem is why name may not stand in the explicit-unset record's
// crafts list, and "" when it may. A craft is one of the four
// config.CraftNames — the block is a closed set, so a name outside it is not a
// craft the node could hold — where a pool's and a credential's names are held
// to config.ValidCredentialRef. The refusal never repeats the name, for that
// function's reason: the record is a list of names, and the entry that fails
// this rule is the one most likely to be a value written where a name belongs.
func craftNameProblem(name string) string {
	if slices.Contains(config.CraftNames, name) {
		return ""
	}
	return fmt.Sprintf("a craft is one of %s: an entry names the craft the node should no longer hold, and a name outside that list is not a craft it could carry", strings.Join(config.CraftNames, ", "))
}

func (c *Config) validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("local config: "+f, a...)) }
	if c.Version != ConfigVersion {
		bad("version must be %d", ConfigVersion)
	}
	if !config.ProjectNameRE.MatchString(c.Name) {
		bad("name %q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", c.Name)
	}
	if !projectRE.MatchString(c.GCPProject) {
		bad("gcp_project %q is not a GCP project ID", c.GCPProject)
	}
	if !regionRE.MatchString(c.Region) {
		bad("region %q is not a region such as us-central1", c.Region)
	}
	if c.Bucket == "" && !bucketRE.MatchString(c.RunsBucket) {
		bad("runs_bucket %q is not a bucket name (or set bucket_url)", c.RunsBucket)
	}
	if c.MaxParallel < 1 {
		bad("max_parallel must be at least 1")
	}
	if c.LocalRuns.MaxJobs < 0 {
		bad("local_runs.max_jobs must not be negative")
	}
	if err := (projectpolicy.LocalRuns{Mode: c.LocalRuns.Mode, Repos: c.LocalRuns.Repos}).Valid(); err != nil {
		bad("%v", err)
	}
	if c.Issues != nil {
		// Zero is refused rather than read as unset: the block's fields are
		// pointers, so a file that writes 0 means 0, and 0 would have every
		// issue print in the firmer wording from the moment it is filed.
		if d := c.Issues.NudgeAfterDays; d != nil && *d < 1 {
			bad("issues.nudge_after_days %d must be one day or more", *d)
		}
		if n := c.Issues.NudgeRecurrence; n != nil && *n < 1 {
			bad("issues.nudge_recurrence %d must be one occurrence or more", *n)
		}
	}
	if c.RegistryHost != "" && !registryHostRE.MatchString(c.RegistryHost) {
		bad("registry_host %q is not <region>-docker.pkg.dev/<project>", c.RegistryHost)
	}
	// The operator's rotation record is refused here rather than at doctor:
	// doctor is a reading on a bad day, and a period or a date it cannot use
	// would turn into a check that silently says nothing.
	if c.SecretRotationDays < 0 {
		bad("secret_rotation_days must be zero or more days")
	}
	for _, name := range slices.Sorted(maps.Keys(c.SecretExpires)) {
		if name == "" {
			bad("secret_expires has an entry with no secret name")
			continue
		}
		if _, err := time.Parse(SecretExpiryLayout, c.SecretExpires[name]); err != nil {
			bad("secret_expires.%s is not a date (YYYY-MM-DD)", name)
		}
	}
	// Profile names: what a profile holds is otherwise refused where it is used
	// and published (projectpolicy.validProfiles, which `fugaro project policy
	// publish` runs).
	//
	// The name rule is config.ProjectNameRE, the same one projectpolicy's
	// ValidProfileName applies to a policy's own profile names (that package
	// is not imported here: it is the reader of the published node, and this
	// is the file it is published from).
	for _, name := range profileNames(c.Profiles) {
		if !config.ProjectNameRE.MatchString(name) {
			bad("profiles.%s: a profile name must be 1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit", name)
		}
	}
	if c.ImageSource != "" {
		if err := mirror.ValidSourcePrefix(c.ImageSource); err != nil {
			bad("image_source %v", err)
		}
	}
	if c.LogView != "" && !logViewRE.MatchString(c.LogView) {
		bad("log_view %q is not projects/<project>/locations/<location>/buckets/<bucket>/views/<view>", c.LogView)
	}
	if c.SchedulerRegion != "" && !regionRE.MatchString(c.SchedulerRegion) {
		bad("scheduler_region %q is not a region such as us-east4", c.SchedulerRegion)
	}
	// The build block goes into Cloud Build resource paths and requests.
	if c.Build.Region != "" && !regionRE.MatchString(c.Build.Region) {
		bad("build.region %q is not a region such as us-east5", c.Build.Region)
	}
	if !machineTypeRE.MatchString(c.Build.MachineType) {
		bad("build.machine_type %q is not a machine type such as E2_HIGHCPU_8", c.Build.MachineType)
	}
	if c.BackendName != "" && !knownBackends[c.BackendName] {
		bad("backend %q is not a known backend (%s, %s)", c.BackendName, backend.CloudRun, backend.CloudBatch)
	}
	validateBatch(bad, c)
	if t := c.Terraform; t.StateBucket != "" && !bucketRE.MatchString(t.StateBucket) {
		bad("terraform.state_bucket %q is not a bucket name", t.StateBucket)
	}
	switch c.Terraform.RegistryCleanup {
	case "", "dry-run", "on", "off":
	default:
		bad("terraform.registry_cleanup %q must be dry-run, on or off", c.Terraform.RegistryCleanup)
	}
	if e := c.Terraform.AlertEmail; e != "" && !emailRE.MatchString(e) {
		bad("terraform.alert_email %q is not an email address", e)
	}
	for _, l := range []struct {
		name    string
		members []string
	}{{"operators", c.Terraform.Operators}, {"admins", c.Terraform.Admins}} {
		for _, m := range l.members {
			if !memberRE.MatchString(m) {
				bad("terraform.%s: %q is not an IAM member (user:, group:, serviceAccount: or domain:)", l.name, m)
			}
		}
	}
	for _, m := range c.Terraform.BudgetAdmins {
		if !budgetAdminRE.MatchString(m) {
			bad("terraform.budget_admins: %q is not an IAM member (user:, group: or serviceAccount: and one address; no domain: and no wildcards)", m)
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(c.BaseImages)) {
		switch ref := c.BaseImages[kind]; {
		case !slices.Contains(config.Bases, kind):
			bad("%s", legacyBaseImageKey(kind))
		case ref == "" || strings.ContainsAny(ref, " \t\r\n"):
			bad("base_images.%s: %q is not an image reference", kind, ref)
		}
	}
	c.validateBudget(bad)
	if v := c.Images; v != nil && v.RetentionDays != nil && *v.RetentionDays < 1 {
		bad("images.retention_days %d is not a positive number of days", *v.RetentionDays)
	}
	c.validateEscalation(bad)
	c.validateMobileAllow(bad)
	c.validateExcludeRepos(bad)
	for _, p := range config.ValidateModelProviders(c.Providers) {
		bad("%s: %s", p.Path, p.Message)
	}
	// The routing switch is judged against the providers it resolves through:
	// its explicit list (D1a) and the allow_data_to safeguard (D1b) are both
	// checked here, at config load, which is the one place the operator's own
	// providers are known.
	for _, p := range config.CheckRouting(c.Routing, c.Providers, "routing") {
		bad("%s: %s", p.Path, p.Message)
	}
	for _, p := range config.ValidateClaudeAccounts(c.ClaudeAccounts) {
		bad("%s: %s", p.Path, p.Message)
	}
	// The installation's credentials and pools, and the crafts that choose
	// among them (docs/model-crafts/spec.md §1–3). A craft's access is held to
	// the name rule and not to this file's own definitions, exactly as
	// fugaro.yaml's is: the layers are merged before an access is resolved, so
	// whether a name exists is the resolver's answer (MC2) and a second answer
	// here would be a second rule.
	for _, p := range config.ValidateCredentials(c.Credentials) {
		bad("%s: %s", p.Path, p.Message)
	}
	for _, p := range config.ValidatePools(c.Pools, c.Credentials) {
		bad("%s: %s", p.Path, p.Message)
	}
	// And the pool that carries the cascade's marker is held to the rule the
	// marker is read under (D3064 as amended): it is the pool `fugaro update`
	// migrates out of a project whose cascade serves, so a file that turns no
	// cascade on may not carry one. The routing is the file's own block, which
	// is the statement that decides whether a run of this installation's
	// projects is cascaded at all, and it is validated just above.
	for _, p := range config.ValidateCascadePools(c.Pools, c.Routing) {
		bad("%s: %s", p.Path, p.Message)
	}
	for _, p := range config.ValidateCrafts(c.Crafts) {
		bad("%s: %s", p.Path, p.Message)
	}
	// And a craft's model is a model ID here exactly as it is in fugaro.yaml:
	// the same key may not mean two things in two files, and the gateway prices
	// and pins the value wherever the layer it came from was written.
	for _, name := range config.CraftNames {
		cr := c.Crafts.Of(name)
		if msg := config.ModelIDProblem(cr.Model); msg != "" && cr.Models == "" {
			bad("crafts.%s.model: %s", name, msg)
		}
	}
	for _, p := range config.ValidateCraftModels(c.Crafts, c.Engines, c.Providers) {
		bad("%s: %s", p.Path, p.Message)
	}
	// The cascade this file carries is held to projectpolicy's own rule for the
	// block, asked with this file's key as the block's path so the refusal
	// names the key the operator wrote. A misspelt fallback is the case that
	// matters: it would leave the cascade on oauth-only under a file that reads
	// as `auto` to its author, and a publish would carry the typo to the node
	// rather than stop at the file. What the rule does not ask is D152's budget
	// rule, which is a property of the cascade and the budget block TOGETHER:
	// the node's decode asks that pair where both are in hand
	// (projectpolicy's validCredentials), and a carrier holding one half must
	// not answer for the other.
	if c.CredentialCascade != nil {
		if err := projectpolicy.ValidCredentials(c.CredentialCascade, "credential_cascade"); err != nil {
			bad("%v", err)
		}
	}
	// The pause block is held to the block's own rule, asked with this file's
	// key so the refusal names what the operator wrote. The rule is about the
	// three settings TOGETHER — the in-job floor under the shortest pause under
	// the longest — and an absent member is its default, so a file that writes
	// one of the three can be refused beside the defaults of the other two: a
	// `wait_in_job: 45m` alone is a wait longer than any pause the default
	// minimum allows (projectpolicy.ValidPause).
	if c.Pause != nil {
		if err := projectpolicy.ValidPause(c.Pause, "pause"); err != nil {
			bad("%v", err)
		}
	}
	if err := projectpolicy.ValidOrchestratorDeadlines(c.OrchestratorDeadlines); err != nil {
		bad("%v", err)
	}
	// The catalog and the pick are held to the catalog's rules here
	// (config.ValidateEngines), as this file alone states them: a publish
	// carries them onto the node a run reads, so a mistake is refused at
	// the path the owner wrote.
	for _, p := range config.ValidateEngines(c.Engines, c.Engine, "engines", "engine") {
		bad("%s: %s", p.Path, p.Message)
	}
	// A craft's effort is judged here because the providers that decide whether
	// its model takes one are this file's own.
	efforts, effortWarns := config.CraftEffortProblems(c.Crafts, c.Engines, c.Providers)
	for _, p := range efforts {
		bad("%s: %s", p.Path, p.Message)
	}
	for _, p := range effortWarns {
		if w := p.Path + " " + p.Message; !slices.Contains(c.notes, w) {
			c.AddWarning(w)
		}
	}
	// The explicit-unset record names what is gone, so every entry is held to
	// the shape a name of its block has: a craft is one of config.CraftNames,
	// and a pool and a credential are held to the rule their names are written
	// with where they are referenced, config.ValidCredentialRef. That is the
	// only rule internal/config exports for a single name (the definition's own,
	// credentialNameProblem, is that package's and unexported), and the one name
	// the two disagree on — the built-in `vertex`, which the reference rule
	// admits because a craft's access may name it and the definition rule
	// refuses — is a name no block can hold, so such an entry matches no member
	// of the node and the reconcile clears it with nothing to delete (N4). That
	// rule is also the one that never echoes the entry — the record is a list of
	// names, and a value pasted where one belongs (a credential's secret, a
	// pool's members) is exactly the mistake this block can carry, so no refusal
	// here repeats it. Naming which block is wrong is the sentence's job;
	// printing the entry is how a secret reaches a terminal, a log and an issue
	// report.
	if r := c.NodeRemovals; r != nil {
		for _, l := range []struct {
			at    string
			what  string
			names []string
			valid func(string) string
		}{
			{"node_removals.pools", "pool", r.Pools, config.ValidCredentialRef},
			{"node_removals.craft_credentials", "credential", r.CraftCredentials, config.ValidCredentialRef},
			{"node_removals.crafts", "craft", r.Crafts, craftNameProblem},
		} {
			seen := map[string]bool{}
			for i, name := range l.names {
				at := fmt.Sprintf("%s[%d]", l.at, i)
				switch {
				case name == "":
					bad("%s is empty: an entry is the name of a %s the node should no longer hold, and an empty one names nothing — remove the entry", at, l.what)
				case seen[name]:
					bad("%s repeats a name above it: a removal is recorded once, and the entry is not repeated here because the record is a list of names while this one may be a value", at)
				default:
					if msg := l.valid(name); msg != "" {
						bad("%s: %s", at, msg)
					}
				}
				seen[name] = true
			}
		}
	}
	// The aliases the account-choice keys may hold (docs/account-aliases, D2090,
	// D2092, D2093): their names are held to credentialNameProblem's rule and
	// share one namespace with the accounts, the credentials and the pools, and
	// their targets are one account of claude_accounts or "default". It is
	// checked here, above the keys that name them, because both rules are about
	// the names those blocks hold and this is the one place all four are in
	// hand.
	for _, p := range config.ValidateAccountAliases(c.ClaudeAccountAliases, c.ClaudeAccounts, c.Credentials, c.Pools) {
		bad("%s: %s", p.Path, p.Message)
	}
	// The account-choice keys are checked against the REFERENCE rule and not
	// the definition's: each one names an account a run may use, and "default"
	// is a legal name for the unsuffixed secret and only here — the
	// definition's rule belongs to claude_accounts, which refuses it. Whether
	// the named account is admitted for a repository is decided at launch
	// against the account's own allow_data_to, where the repository is known.
	// A name this file does not define is refused too (choiceRefProblem): the
	// key would otherwise name an account no run can use.
	//
	// The stage SEGMENT is held to config.RunStages, the run's own stage names
	// for the stages that spend a model call: `stages.<anything>.claude_account`
	// would otherwise be accepted whatever the segment is and silently never
	// apply, which is the state the design refuses rather than the one it
	// admits (docs/accounts-add/spec.md §11.1). Which stages take an account at
	// all is the launch's business and not this file's — only some do (the
	// retired stage-account mix rule) — and this loader holds no repository to
	// judge them by. That rule fires at the launch and in `fugaro validate`,
	// where the repository is known.
	if c.DefaultClaudeAccount != "" {
		if msg := c.choiceRefProblem(c.DefaultClaudeAccount); msg != "" {
			bad("default_claude_account: %s", msg)
		}
	}
	for _, stage := range slices.Sorted(maps.Keys(c.ClaudeAccountStages)) {
		for _, p := range config.CheckStageSegment(stage, "stages") {
			bad("%s: %s", p.Path, p.Message)
		}
		if ref := c.ClaudeAccountStages[stage].ClaudeAccount; ref != "" {
			if msg := c.choiceRefProblem(ref); msg != "" {
				bad("stages.%s.claude_account: %s", pluginwire.Printable(stage), msg)
			}
		}
	}
	for _, p := range config.ValidateProjectSecrets(c.ProjectSecrets) {
		bad("%s: %s", p.Path, p.Message)
	}
	// bitbucket_tokens' form rules are config.ValidateBitbucketTokens'
	// (R1's agreement of type and coverage); the date is checked here, beside
	// secret_expires', because the layout an operator writes is this file's
	// (SecretExpiryLayout) and config cannot reach it. Both are asked at load
	// rather than at the first proxied call: a record whose halves disagree
	// would otherwise be probed as one type and selected as another.
	for _, p := range config.ValidateBitbucketTokens(c.BitbucketTokens) {
		bad("%s: %s", p.Path, p.Message)
	}
	for i := range c.BitbucketTokens {
		if c.BitbucketTokens[i].Expires == "" {
			continue
		}
		if _, err := time.Parse(SecretExpiryLayout, c.BitbucketTokens[i].Expires); err != nil {
			bad("%s.expires is not a date (YYYY-MM-DD)", config.BitbucketTokenPath(c.BitbucketTokens, i))
		}
	}
	// workflow_secrets' name-only rules are config.ValidateWorkflowSecrets';
	// the two that read the operator's providers can only be asked here, where
	// lc.Providers is in hand (D1261). They are CheckWorkflowProviderSecrets'
	// two collisions and its order, restated for this block rather than worded
	// anew: a key that is a configured provider's own secret:, then the
	// conventional <entry>-api-key ReservedProviderSecret reserves whatever the
	// entry's .secret says. Both refuse a key that would mount the owner's
	// provider credential as a repository's own workflow variable, and the
	// refusal names the entry and never a value.
	for _, p := range config.ValidateWorkflowSecrets(c.WorkflowSecrets) {
		bad("%s: %s", p.Path, p.Message)
	}
	for _, name := range slices.Sorted(maps.Keys(c.WorkflowSecrets)) {
		at := "workflow_secrets." + pluginwire.Printable(name)
		if provider, ok := config.ProviderBySecret(c.Providers, name); ok {
			bad("%s: %s is the secret of model provider %s in this local config: a provider's key is the owner's, stored and mounted by that config alone (fugaro secrets set stores it there and nowhere else), so storing a workflow secret under it would mount the owner's provider credential into a job as a repository's own variable. Name the workflow secret something else", at, pluginwire.Printable(name), pluginwire.Printable(provider))
			continue
		}
		if provider, ok := config.ReservedProviderSecret(c.Providers, name); ok {
			bad("%s: %s is reserved for model provider %s's key: the convention names a provider's key after its entry in the local config (%s), and that name belongs to that provider whatever its .secret says today, so a value stored under it would become the provider's credential the day the key is renamed to the convention. Name the workflow secret something else", at, pluginwire.Printable(name), pluginwire.Printable(provider), pluginwire.Printable(config.ProviderSecretConvention(provider)))
		}
	}
	if w := c.Watch; w != nil && w.BurnAlertUSDPerHour != nil {
		if _, err := pricing.FromUSD(*w.BurnAlertUSDPerHour); err != nil {
			bad("watch.burn_alert_usd_per_hour: %v (a finite dollar amount, 0 or more)", err)
		}
	}
	// The mailbox block's one field is a keychain item name per pairing, and
	// the rule for the name is keychain.ParseItem's: this file is the one place
	// the name is written, and the package that turns it into an argv is the
	// one that says what shape it may have. A name refused here is refused
	// before `fugaro mailbox` can read a key, which is the run-level refusal
	// §8's row 1 names. A block with no entry is refused for the same reason a
	// block with no name was: it is a mailbox that can read nothing, and the
	// operator wrote it.
	if m := c.Mailbox; m != nil {
		if len(m.KeychainItem) == 0 {
			bad("mailbox.keychain_item: the block names no pairing's item, so `fugaro mailbox` would have no key to read; run `fugaro pair` and record the item name it prints")
		}
		for _, uid := range slices.Sorted(maps.Keys(m.KeychainItem)) {
			if !pairUIDRE.MatchString(uid) {
				bad("mailbox.keychain_item.%s: the key is not a pairing's uid (%q followed by 22 unpadded base64url characters is the device uid `fugaro pair` prints, and %q followed by 43 is a pairing session's), so no pairing would ever look this item up", uid, "m~", "p~")
				continue
			}
			if _, err := keychain.ParseItem(m.KeychainItem[uid], c.Name); err != nil {
				bad("mailbox.keychain_item.%s: %v", uid, err)
			}
		}
	}
	// The credentials service block is the installation's own URL, and its
	// shape is the rule the service itself holds its audience to
	// (internal/cli's credentialsServiceAudience): the launcher hands this
	// value to the job, the runner mints the job's Google ID token for it and
	// calls it, so a value that is not exactly the URL Cloud Run serves the
	// revision on is a run whose every call is refused by IAM — or, worse,
	// admitted by something else. An empty url with the block present is
	// refused rather than read as "the service is off": the block's presence
	// IS the opt-in (see CredentialsService), and an empty one would put the
	// variable on the job empty, which the runner reads as "set" for nothing.
	if cs := c.CredentialsService; cs != nil {
		if err := validCredentialsServiceURL(cs.URL); err != nil {
			bad("credentials_service.url: %v", err)
		}
	}
	// The intake's address is the installation's own and never published (R9),
	// and it is held to the shape R8 gives it: the credentials service URL's
	// rule and a host that starts with fugaro-intake-. A value that named some
	// other host would be a config that sends a person's token somewhere else.
	if in := c.Intake; in != nil {
		if err := validIntakeURL(in.URL); err != nil {
			bad("intake.url: %v", err)
		}
	}
	for _, region := range slices.Sorted(maps.Keys(c.ComputePrices)) {
		if !regionRE.MatchString(region) {
			bad("compute_prices: %q is not a region such as us-central1", region)
			continue
		}
		p := c.ComputePrices[region]
		for _, f := range []struct {
			name string
			v    float64
		}{{"vcpu_second_usd", p.VCPUSecondUSD}, {"gib_second_usd", p.GiBSecondUSD}} {
			if !ValidPrice(f.v) {
				bad("compute_prices.%s.%s is %v: it must be set, finite, more than 0 and at most %v (US dollars per second)", region, f.name, f.v, MaxPriceUSD)
			}
		}
	}
	for _, ep := range []struct{ name, url string }{
		{"run", c.Endpoints.Run}, {"logging", c.Endpoints.Logging},
		{"secret_manager", c.Endpoints.SecretManager}, {"cloud_build", c.Endpoints.CloudBuild},
		{"storage", c.Endpoints.Storage}, {"iam", c.Endpoints.IAM},
		{"artifact_registry", c.Endpoints.ArtifactRegistry}, {"resource_manager", c.Endpoints.ResourceManager},
		{"cloud_scheduler", c.Endpoints.CloudScheduler}, {"service_usage", c.Endpoints.ServiceUsage},
		{"cloud_billing", c.Endpoints.CloudBilling}, {"firebase_database", c.Endpoints.FirebaseDatabase}, {"api_keys", c.Endpoints.APIKeys}, {"firebase_management", c.Endpoints.FirebaseManagement},
		{"iam_credentials", c.Endpoints.IAMCredentials}, {"identity_toolkit", c.Endpoints.IdentityToolkit},
		{"firestore", c.Endpoints.Firestore}, {"firebase_rules", c.Endpoints.FirebaseRules},
		{"cloud_asset", c.Endpoints.CloudAsset},
		// The Batch API root is the opener's, not init's (internal/cli's
		// cloudOpeners hands it to internal/backend/batch), but it is the
		// same kind of value: internal/backend/batch's clientOptions passes
		// it to option.WithEndpoint with the operator's ADC attached, so a
		// plain-http root elsewhere would send that token to a stranger.
		// Every sibling is refused here for that reason, and this one is no
		// different.
		{"batch", c.Endpoints.Batch},
		// The Compute Engine root `fugaro doctor` reads a Batch
		// installation's own facts through (the preload image family, the
		// network, the subnetwork). Same kind of value as `batch` above and
		// refused for the same reason: doctor attaches the operator's ADC to
		// it.
		{"compute", c.Endpoints.Compute},
	} {
		if ep.url == "" {
			continue
		}
		if err := checkEndpoint(ep.url); err != nil {
			bad("endpoints.%s: %v", ep.name, err)
		}
	}
	if c.BaseBranch != "" && !config.ValidBranchName(c.BaseBranch) {
		bad("base_branch %q is not a plain git branch name (the project's default base branch)", c.BaseBranch)
	}
	// The floor is a closed vocabulary twice over — the modes rigor names and
	// the three levels — and this file is where it is written. Its one rule is
	// ReviewFloorPolicy's, which is policy.ParseFloor, the rule
	// projectpolicy.Decode holds the node to: called here so that the load and
	// the publish cannot disagree about what a written floor means, and so that
	// neither can disagree with the node. A name it refuses is a run that would
	// review less than the owner asked for, and nothing downstream can tell a
	// misspelt mode from one the owner meant to leave alone.
	if _, err := c.ReviewFloorPolicy(); err != nil {
		bad("%v", err)
	}
	// The follow-up trust list is held to the node's own rule here, the way the
	// floor is: it is copied into the policy node, and an entry this file
	// accepted while the node refused it — or the one the node accepted and this
	// file refused — would be a trust whose meaning depended on which door it
	// came through. config.ValidateFollowupIDs is that one rule, the same
	// function projectpolicy's decoder applies to the node's member, so the list
	// the owner writes and the list a run reads cannot disagree about which
	// account IDs are valid (R2). An entry is a valid ID for either provider,
	// because the list is written before a repository, and so a provider, is in
	// hand.
	if c.Followup != nil {
		for _, p := range config.ValidateFollowupIDs("followup.trusted", c.Followup.Trusted) {
			bad("%s: %s", p.Path, p.Message)
		}
	}
	// The verifier list is held to the node's own rule here (C3.9g3), the way
	// the floor is: the list is copied into the policy node, and an entry the
	// service could never match — an IAM member spelling rather than the bare
	// address an ID token's email claim carries — would be a list the operator
	// believes names a verifier and that admits nobody. The publish holds the
	// node to the same function, so the file and the node cannot disagree.
	if c.VerifierAccounts != nil {
		if err := policy.ValidVerifierAccounts(*c.VerifierAccounts); err != nil {
			bad("%v", err)
		}
	}
	// The image catalog is held to the node's own rule here, the way the
	// verifier list and the floor are: it is copied into the policy node, and
	// a definition this file accepts and the node refuses would leave a
	// repository naming an entry that never arrives — while a definition the
	// node accepts and this file refuses would never reach it at all.
	// config.ValidateCatalog is that one rule, the same function
	// projectpolicy's decoder applies to the node's block, so the file the
	// operator writes and the node a run reads cannot disagree about what an
	// entry is.
	if c.ImageCatalog != nil {
		for _, p := range config.ValidateCatalog("image_catalog", *c.ImageCatalog) {
			bad("%v", p)
		}
	}
	// The repo-to-image map is held to the node's own rule here (D1906), the
	// way the catalog is: it is copied into the policy node, and a key or a
	// name this file accepted while the node refused it would be a mapping that
	// never reaches a run — while one the node accepted and this file refused
	// would never reach it at all. The two rules are stated once each and are
	// the same pair the node's decoder applies: the key is a repository name in
	// the canonical form a --repo is looked up by (task.CanonicalRepo, which
	// the node's own check calls), and the value is a catalog entry name
	// (config.ValidCatalogName, the rule an entry's name and a workflow's
	// image_name are held to).
	for _, repo := range slices.Sorted(maps.Keys(c.ImageMap)) {
		// The key is this file's own text, and one that failed the check above
		// is exactly a key that may carry anything: it is escaped into the
		// field path, the way workflow_secrets' names are, so a control or
		// bidi character reaches the operator as \uXXXX and not as itself.
		at := "image_map." + pluginwire.Printable(repo)
		if canon, err := task.CanonicalRepo(repo); err != nil || canon != repo {
			bad("%s: an image_map key is a repository name, as acme/app: it is the name a job's own repository is looked up by, and one in another case is a key no lookup reaches", at)
		}
		if !config.ValidCatalogName(c.ImageMap[repo]) {
			bad("%s: %s", at, config.CatalogNameMessage)
		}
	}
	// The repository-to-image map is held to the node's own rule here, the way
	// the catalog and the map above are: it is copied into the policy node, and
	// a key or a name this file accepted while the node refused it would be a
	// mapping that never reaches a run — while one the node accepted and this
	// file refused would never reach it at all. The key is the canonical name
	// of a repository at a provider (projectpolicy.ValidRepoImages, which the
	// node's own decoder calls), and the value is a catalog entry name
	// (config.ValidCatalogName, the rule an entry's name and a workflow's
	// image_name are held to).
	//
	// The provider is held to its SHAPE (task.ValidProvider) and not to
	// config.Providers, which is the node's rule as well (R10): a key at a
	// provider this release does not serve is kept and serves nothing, because
	// a later release that adds one would otherwise make every older reader
	// refuse the node — and the node is re-read while runs are in flight.
	for _, repo := range slices.Sorted(maps.Keys(c.RepoImages)) {
		at := "repo_images." + pluginwire.Printable(repo)
		provider, path, ok := strings.Cut(repo, "/")
		canon, err := task.CanonicalRepo(path)
		if !ok || !task.ValidProvider(provider) || err != nil || canon != path {
			bad("%s: a repo_images key is <provider>/<owner>/<name>, as github/acme/app: a key in another form is one no lookup reaches", at)
			continue
		}
		if !config.ValidCatalogName(c.RepoImages[repo]) {
			bad("%s: %s", at, config.CatalogNameMessage)
		}
	}
	// The workflow-to-image map is held to the node's own rule for the
	// repository map's reason: it is copied into the policy node, so a key or
	// a name this file accepted while the node refused it would be a mapping
	// that never reaches a run. The key is a canonical repository and a
	// workflow name, and the value a catalog entry name
	// (projectpolicy.ValidWorkflowImages, which the node's own decoder calls).
	for _, key := range slices.Sorted(maps.Keys(c.WorkflowImages)) {
		at := "workflow_images." + pluginwire.Printable(key)
		repo, workflow, ok := projectpolicy.CutWorkflowImageKey(key)
		provider, path, hasProvider := strings.Cut(repo, "/")
		canon, err := task.CanonicalRepo(path)
		if !ok || !hasProvider || !task.ValidProvider(provider) || err != nil || canon != path {
			bad("%s: a workflow_images key is <provider>/<owner>/<name>/<workflow>, as github/acme/app/web: a key in another form is one no lookup reaches", at)
			continue
		}
		if !config.WorkflowNameRE.MatchString(workflow) {
			bad("%s: %q is not a workflow name: it must match %s", at, workflow, config.WorkflowNameRE)
			continue
		}
		if !config.ValidCatalogName(c.WorkflowImages[key]) {
			bad("%s: %s", at, config.CatalogNameMessage)
		}
	}
	// The orchestrator block is held to the node's own rule here, the way the
	// floor, the verifier list and the catalog are: it is copied into the policy
	// node, and a block this file accepted while the node refused it would be a
	// guardrail whose meaning depended on which door it came through.
	// policy.ValidOrchestrator is that one rule, the same function
	// projectpolicy's decoder applies to the node's block: a negative count, a
	// class the vocabulary does not hold, a model it does not know, and a model
	// under the floor of the class it is written for.
	if err := policy.ValidOrchestrator(c.Orchestrator); err != nil {
		bad("%v", err)
	}
	// The binaries block is held to the node's own rules here, the way the
	// floor, the verifier list, the catalog and the orchestrator block are: it
	// is copied into the policy node, and a pattern this file accepted while the
	// node refused it — or the one the node accepted and this file refused —
	// would be an admission whose meaning depended on which door it came
	// through. projectpolicy.ValidBinariesAllow and ValidBinariesMaxBytes are
	// those two rules, the same functions the node's own decode applies. The
	// pattern rule is the one that has to be asked here rather than at
	// admission: a misspelt glob is a lock that is not there, and it reads
	// exactly like the silence of a project that admitted nothing.
	//
	// The cap is judged only when it is written, because this document cannot
	// tell a written blank from the absent member: a YAML `max_bytes:` with
	// nothing under it decodes to the zero an absent key has, and the zero is
	// read as the shipped 2 MiB — the widest cap this block may hold, so the
	// reading is the strict one, and a written 0 or null is refused where it
	// can be told apart (the node's own decode reads the member off the
	// document).
	if c.Binaries != nil {
		if err := projectpolicy.ValidBinariesAllow(c.Binaries.Allow); err != nil {
			bad("%v", err)
		}
		if c.Binaries.MaxBytes != 0 {
			if err := projectpolicy.ValidBinariesMaxBytes(c.Binaries.MaxBytes); err != nil {
				bad("%v", err)
			}
		}
	}
	// The designated repository is held to the node's own rule here, the
	// binaries block's way and for the same reason: it is copied into the
	// policy node, and a designation this file accepted while the node refused
	// it — or the one the node accepted and this file refused — would be a
	// repository whose reports are committed or not depending on which door the
	// block came through. projectpolicy.ValidReportsCommit is that one rule, the
	// same function the node's own decode applies: a block with no repo, a repo
	// this tree cannot read as a repository, and a folder that is absolute or
	// walks out of the checkout are all refused at the load rather than at the
	// next publish or, worse, at the next commit run.
	//
	// The written-empty block is the one spelling the node refuses and this file
	// accepts, and it is accepted here on purpose: it is how an owner takes a
	// published designation away (ReportsCommitEffective, D987), and a loader
	// that refused it would leave that act with no spelling at all.
	if c.ReportsCommit != nil && !c.ReportsCommit.SetsNothing() {
		if err := projectpolicy.ValidReportsCommit(*c.ReportsCommit); err != nil {
			bad("%v", err)
		}
	}
	if c.ConfigMirror != nil && !c.ConfigMirror.SetsNothing() {
		if err := projectpolicy.ValidConfigMirror(*c.ConfigMirror); err != nil {
			bad("%v", err)
		}
	}
	for repo, r := range c.Repos {
		if !repoRE.MatchString(repo) {
			bad("repos: %q must look like owner/name", repo)
		}
		if r.Provider != "" && !slices.Contains(config.Providers, r.Provider) {
			bad("repos.%s: provider %q must be one of %s", repo, r.Provider, strings.Join(config.Providers, ", "))
		}
		if r.BaseBranch != "" && !config.ValidBranchName(r.BaseBranch) {
			bad("repos.%s: base_branch %q is not a plain git branch name", repo, r.BaseBranch)
		}
		if r.GitHubAppID != "" && !appIDRE.MatchString(r.GitHubAppID) {
			bad("repos.%s: github_app_id %q is not a GitHub App ID (1 to 20 digits)", repo, r.GitHubAppID)
		}
		for _, w := range r.Workflows {
			if !config.WorkflowNameRE.MatchString(w) {
				bad("repos.%s: workflow %q is not a workflow name", repo, w)
			}
		}
	}
	validateLocations(c, bad)
	validateWorkspace(c, bad)
	return errors.Join(errs...)
}

// validateWorkspace holds the workspace keys to their own rules at the load,
// the way the verifier list and the image catalog are held to theirs: the file
// is the only place a member's trust and a workspace's member table are
// stated, and a value this loader accepts and W4's exchange, W5's admission or
// W7's grant then refuses would be a member that reads as joined and admits
// nobody. Every rule here is one the writers apply too (`fugaro workspace add`,
// `member add`, `cap set` build through yamledit and re-read what they wrote),
// so the file they write and the file this loader reads cannot disagree.
func validateWorkspace(c *Config, bad func(string, ...any)) {
	if c.Workspace != "" && !config.ProjectNameRE.MatchString(c.Workspace) {
		bad("workspace %q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", c.Workspace)
	}
	// The membership key and the pin are one statement: a config that names a
	// workspace and pins nothing is a project whose exchange has no project to
	// require as the token's aud and no key to verify an assertion against, and
	// a pin with no membership is a trust nothing acts on. Both are refused
	// rather than read as a member that trusts less than the four values say.
	p := c.WorkspacePin
	if !p.IsZero() && c.Workspace == "" {
		bad("workspace_pin is set and workspace names no workspace: the pin is one member's trust in one workspace, so the two keys are written together")
	}
	if c.Workspace != "" {
		switch {
		case p.FirebaseProject == "" || p.Issuer == "" || p.AssertionKey == "" || p.ServiceAccount == "":
			bad("workspace %q is set, so workspace_pin must carry firebase_project, issuer, assertion_key and service_account together: a member that pinned half a workspace would admit what the other half forbids", c.Workspace)
		default:
			if !projectRE.MatchString(p.FirebaseProject) {
				bad("workspace_pin.firebase_project %q is not a GCP project ID", p.FirebaseProject)
			}
			// The pair is the whole of what tells one project's tokens from
			// another's: Google publishes one set of Firebase signing keys for
			// every project (internal/credsvc's GoogleKeysURL), so an issuer
			// that is not this project's securetoken issuer is a pin whose two
			// halves disagree, and one of them is a typo.
			if want := WorkspaceIssuer(p.FirebaseProject); p.Issuer != want {
				bad("workspace_pin.issuer %q must be %q, the issuer of firebase_project %q: the signature is verified against Google's one published set of Firebase keys, so the aud/iss pair is what tells one project's tokens from another's",
					p.Issuer, want, p.FirebaseProject)
			}
			if !signerRE.MatchString(p.ServiceAccount) {
				bad("workspace_pin.service_account %q is not a service account address (<name>@<project>.iam.gserviceaccount.com)", p.ServiceAccount)
			}
		}
	}
	// The address is the fifth half of the pin and it is optional: absent means
	// this member takes no workspace credential, which is what every pin
	// written before the field existed says, so a config that gains the field
	// converges with no edit (R3). Present, it is where the member's own runs
	// call the workspace's service, and the run's gateway sends its identity
	// token there — so a query or a fragment is refused rather than carried,
	// because a signed POST to a URL with either is a call the service would
	// answer on a different resource than the one this file names.
	if p.ServiceAddress != "" {
		u, err := url.Parse(p.ServiceAddress)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			bad("workspace_pin.service_address %q must be an https URL with a host and no userinfo, query or fragment: it is where this member's runs call the workspace's own credentials service", config.RedactURL(p.ServiceAddress))
		}
	}
	if c.WorkspaceMembers != nil {
		for _, name := range slices.Sorted(maps.Keys(*c.WorkspaceMembers)) {
			m := (*c.WorkspaceMembers)[name]
			if !config.ProjectNameRE.MatchString(name) {
				bad("workspace_members: %q is not a project name", name)
			}
			// An entry with none of the five values is a member the workspace
			// cannot reach at all — not one it reaches with less — and the
			// service resolves a caller by exactly these (spec §5). The list
			// rule is uniqueness and not order: yamledit appends, so the order
			// is the order they were declared in, and the record that is
			// published is sorted where it is built (W2).
			if m.IsZero() {
				bad("workspace_members.%s declares nothing: an entry carries the member's job_service_accounts with its repos, and firebase_project, fp and exchange_url, which is what the workspace's own service resolves a caller by", name)
				continue
			}
			for _, repo := range m.Repos {
				if !repoRE.MatchString(repo) {
					bad("workspace_members.%s: repos entry %q must look like owner/name", name, repo)
				}
			}
			if why := duplicated(m.Repos); why != "" {
				bad("workspace_members.%s: repos lists %s twice", name, why)
			}
			// The account and its repositories are one statement, and what the
			// load holds of it is the account's own spelling and the shape of
			// each repository: concrete `owner/name` and never a pattern
			// (F42), because the service compares a run's verified slug to
			// this list. An account that names no repository is NOT refused
			// here — the fold writes exactly that entry for a version-2 file,
			// and a load that refused it would refuse the migration's own
			// output (see the field's note). The command that writes an entry
			// refuses it, so a hand-edited one is the only way to reach the
			// load with it, and there it means the narrow thing.
			accounts := make([]string, 0, len(m.JobAccounts))
			for _, a := range m.JobAccounts {
				accounts = append(accounts, a.Account)
				if !signerRE.MatchString(a.Account) {
					bad("workspace_members.%s: job_service_accounts entry %q is not a service account address", name, a.Account)
				}
				for _, repo := range a.Repos {
					if !repoRE.MatchString(repo) {
						bad("workspace_members.%s: job_service_accounts %q: repos entry %q must look like owner/name, which is concrete and never a pattern", name, a.Account, repo)
					}
				}
				if why := duplicated(a.Repos); why != "" {
					bad("workspace_members.%s: job_service_accounts %q lists %s twice", name, a.Account, why)
				}
			}
			if why := duplicated(accounts); why != "" {
				bad("workspace_members.%s: job_service_accounts lists %s twice: one account is the job of one set of repositories, and two rows naming it would make a caller's jobs depend on which row was read", name, why)
			}
			if m.DatabaseRegion != "" && !projectpolicy.ValidDatabaseRegion(m.DatabaseRegion) {
				bad("workspace_members.%s: database_region %q is not a region name (the region of the member's Realtime Database host, e.g. europe-west1); leave it out for a database in the project's default region", name, m.DatabaseRegion)
			}
			if m.FirebaseProject != "" && !projectRE.MatchString(m.FirebaseProject) {
				bad("workspace_members.%s: firebase_project %q is not a GCP project ID", name, m.FirebaseProject)
			}
			if m.FP != "" && !config.ProjectNameRE.MatchString(m.FP) {
				bad("workspace_members.%s: fp %q is not a project name (the token's fp claim is the member's Fugaro project, not its GCP project)", name, m.FP)
			}
			// The exchange URL is where the workspace's own service sends a
			// member-bound assertion, so it is https and nothing else. The
			// localhost escape checkEndpoint allows is not here: that one is
			// for an endpoint the operator's own credentials are sent to in a
			// test, and this URL is one a signed assertion is POSTed to.
			if m.ExchangeURL != "" {
				u, err := url.Parse(m.ExchangeURL)
				if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
					bad("workspace_members.%s: exchange_url %q must be an https URL with a host and no userinfo", name, config.RedactURL(m.ExchangeURL))
				}
			}
		}
	}
	if c.WorkspaceCap != nil {
		// FromUSD is the one conversion, and it is what bounds the amount: the
		// unit below this point is the integer micro-dollar the budget
		// database stores (pricing.Micros), and a cap of zero is refused here
		// rather than read as a cap that forbids every call the workspace's
		// credentials pay for.
		micros, err := pricing.FromUSD(c.WorkspaceCap.Monthly)
		switch {
		case err != nil:
			bad("workspace_cap.monthly: %v", err)
		case micros < 1:
			bad("workspace_cap.monthly %v is less than one micro-dollar: the smallest cap this file can state is 0.000001, and a workspace with no cap leaves the block out", c.WorkspaceCap.Monthly)
		}
	}
	// The shared list is the owner's declaration of what the workspace's
	// credentials service may offer, and every rule here is one the workspace's
	// own service would otherwise have to make at a call: a kind it does not
	// know is a route it cannot decide, a forge entry with no coverage is a
	// repository it cannot admit, and a coverage on a model entry is a
	// repository the entry was never written for. The names are the bundle's
	// own spelling, which is why they are checked against nothing here: what
	// the bundle holds is the installation's business and is reported by
	// `fugaro doctor`, not refused at the load of a file a member parses too.
	if c.WorkspaceShared != nil {
		for _, name := range slices.Sorted(maps.Keys(*c.WorkspaceShared)) {
			s := (*c.WorkspaceShared)[name]
			if name == "" {
				bad("workspace_shared holds an entry with no name: the key is the credential's name as the workspace's bundle holds it")
			}
			switch s.Kind {
			case WorkspaceSharedModel, WorkspaceSharedBitbucket, WorkspaceSharedGitHub:
			default:
				bad("workspace_shared.%s: kind %q must be %s, %s or %s (the route record's own spelling; `fugaro workspace share` derives it from the credential's name)",
					name, s.Kind, WorkspaceSharedModel, WorkspaceSharedBitbucket, WorkspaceSharedGitHub)
			}
			// A model call names no repository, so a model entry that carries
			// coverage is refused rather than read as a narrower model entry:
			// there is no repository for the workspace's service to compare,
			// and an owner who wrote one meant a forge entry.
			if len(s.Covers) > 0 && s.Kind == WorkspaceSharedModel {
				bad("workspace_shared.%s: kind %s carries no covers: a model call names no repository, so the coverage belongs to a forge entry", name, s.Kind)
			}
			if s.Kind == WorkspaceSharedBitbucket || s.Kind == WorkspaceSharedGitHub {
				if len(s.Covers) == 0 {
					bad("workspace_shared.%s: kind %s covers no repository: a forge route is decided per repository, so the entry names the repositories the workspace owner's credential reaches", name, s.Kind)
				}
				for _, repo := range s.Covers {
					if !repoRE.MatchString(repo) {
						bad("workspace_shared.%s: covers entry %q must look like owner/name", name, repo)
					}
				}
				if why := duplicated(s.Covers); why != "" {
					bad("workspace_shared.%s: covers lists %s twice", name, why)
				}
			}
			// Who the entry may be served to is one of two declarations and
			// never both (contract C3's rule 5): the members it names, or every
			// member of the workspace. A file that carried both, or neither, is
			// refused here as the node's own reader refuses it — an entry read
			// as one of the two when the owner wrote the other would be a pool
			// wider or narrower than the declaration beside it.
			switch {
			case s.AllMembers && len(s.Projects) > 0:
				bad("workspace_shared.%s carries both all_members and projects: they are exclusive — an entry offered to the members it names carries `projects` and no all_members, and one offered to every member carries `all_members: true` and no projects", name)
			case !s.AllMembers && len(s.Projects) == 0:
				bad("workspace_shared.%s names no project and does not offer the credential to every member: a written entry states the members it may be served to — a list of `projects`, or `all_members: true` — and one that says neither is refused rather than read as every member", name)
			}
			for _, p := range s.Projects {
				if !config.ProjectNameRE.MatchString(p) {
					bad("workspace_shared.%s: projects entry %q is not a project name", name, p)
				}
			}
			if why := duplicated(s.Projects); why != "" {
				bad("workspace_shared.%s: projects lists %s twice", name, why)
			}
		}
	}
	// The routing table's own decode rules, which are the members a kind cannot
	// use and nothing that decides anything about a chain: what a table is
	// missing, or what it routes to a source that cannot reach a model, is
	// routing.Problems' answer (RT3), reported by `fugaro validate` and refused
	// by `fugaro routing set` — not a load of a file every member parses.
	c.validateModelRouting(bad)
}

// duplicated is the first value a list holds twice, "" when it holds none
// twice.
func duplicated(values []string) string {
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if seen[v] {
			return v
		}
		seen[v] = true
	}
	return ""
}

// Override applies --gcp-project and --region when they are set, and
// validates the result: both go into resource paths. --gcp-project can
// only agree with the config's gcp_project: pointing a project's config at
// another GCP project would act on another project through it.
func (c *Config) Override(gcpProject, region string) error {
	if gcpProject != "" && gcpProject != c.GCPProject {
		return fmt.Errorf("--gcp-project %s is not project %s's GCP project %s; a project config can't be pointed at another GCP project (select that project's config instead)", gcpProject, c.Name, c.GCPProject)
	}
	if region != "" {
		c.Region = region
	}
	return c.validate()
}

// checkEndpoint refuses an endpoint the operator's credentials must not
// be sent to: anything but https, or plain http to this machine (the
// fakes tests run), or one carrying userinfo.
func checkEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%q is not a URL", raw)
	}
	if u.User != nil || u.Host == "" {
		return fmt.Errorf("%q must be an https URL with a host and no userinfo", raw)
	}
	switch h := u.Hostname(); {
	case u.Scheme == "https":
		return nil
	case u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost" || h == "::1"):
		return nil
	}
	return fmt.Errorf("%q must be https (plain http only to 127.0.0.1, localhost or ::1)", raw)
}

// ValidPrice reports whether v is a usable per-second price: finite, more
// than 0 and at most MaxPriceUSD.
func ValidPrice(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v <= MaxPriceUSD
}

// PriceOverride is region's compute price override, and whether there is
// one; without one, callers use the backend's list price. (The list price
// isn't looked up here: the GCP backend's live tests read this package.)
func (c *Config) PriceOverride(region string) (backend.Prices, bool) {
	p, ok := c.ComputePrices[region]
	if !ok {
		return backend.Prices{}, false
	}
	return backend.Prices{VCPUSecondUSD: p.VCPUSecondUSD, GiBSecondUSD: p.GiBSecondUSD, Source: PriceSource}, true
}

// Warnings are the config's deprecated settings, which still load, followed
// by any notes AddWarning added.
func (c *Config) Warnings() []string {
	var w []string
	if c.Build.ServiceAccount != "" {
		w = append(w, "build.service_account is deprecated and will be ignored: each repository's builds run as its own build account; fugaro update drops it")
	}
	if c.retiredEscalation {
		w = append(w, "escalation.r2_coder and merge_judge are retired: rung 2 picks an engine by strength")
	}
	if c.retiredGrades != nil {
		w = append(w, "model_grades is retired: fugaro update turns it into engines")
	}
	return append(w, c.notes...)
}

// AddWarning appends a note to Warnings(), for something found after Parse
// returned (a published shared config's dropped legacy base_images
// entries): it is not itself a config field, so Parse cannot report it.
func (c *Config) AddWarning(w string) { c.notes = append(c.notes, w) }

// BucketURL is the runs bucket as a gocloud URL.
func (c *Config) BucketURL() string {
	if c.Bucket != "" {
		return c.Bucket
	}
	return "gs://" + c.RunsBucket
}

// RunsBucketName is the runs bucket's name: runs_bucket, else the bucket
// of a gs:// bucket_url, else "".
func (c *Config) RunsBucketName() string {
	if c.RunsBucket != "" {
		return c.RunsBucket
	}
	if u, err := url.Parse(c.Bucket); err == nil && u.Scheme == "gs" && u.Host != "" {
		return u.Host
	}
	return ""
}

// RecordBucketURL is the bucket image builds record in
// (builds/<slug>/<workflow>/image.json), as gs://<name>: always the runs
// bucket, the only bucket a build account may write (under
// builds/<slug>/), never another bucket_url. fugaro image build, fugaro
// setup's first build and the daily check send it; readiness, ls and
// image status read it. "" when there is no runs bucket name.
func (c *Config) RecordBucketURL() string {
	if name := c.RunsBucketName(); name != "" {
		return "gs://" + name
	}
	return ""
}

// BuildRegion is where Cloud Build runs.
func (c *Config) BuildRegion() string {
	if c.Build.Region != "" {
		return c.Build.Region
	}
	return c.Region
}

// knownBackends are the backend names config validation accepts: the names
// internal/backend.Open resolves, and no others. `cloud-batch` became one of
// them in the enable task (plan 2026-10-19-compute-backend.md Task 10), and
// this file accepting the name is all that changed here. `fugaro doctor` is
// what judges an installation that selects it -- the provisioning, the IAM,
// the log isolation, the cost table and the reaper -- and it reports what it
// finds; nothing in this file, and no launch, holds the choice back on that
// report (design compute-backend.md §4.4, §8.1 task 9; SECURITY.md, "The VM
// backend, and the Docker daemon it gives a run").
var knownBackends = map[string]bool{backend.CloudRun: true, backend.CloudBatch: true}

// Backend is the compute backend this config selects: backend.CloudRun
// when BackendName is unset.
func (c *Config) Backend() string {
	if c.BackendName == "" {
		return backend.CloudRun
	}
	return c.BackendName
}

// Me is who runs are requested by: user, else git config user.email.
func (c *Config) Me(ctx context.Context) (string, error) {
	if c.User != "" {
		return c.User, nil
	}
	cmd := exec.CommandContext(ctx, "git", "config", "user.email")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if me := strings.TrimSpace(string(out)); err == nil && me != "" {
		return me, nil
	}
	return "", errors.New("cannot tell who you are: set user in the local config or git config user.email")
}

// Marshal encodes the config as YAML.
func (c *Config) Marshal() ([]byte, error) {
	src := c
	if c.filled {
		cp := *c
		cp.Repos = c.strippedRepos()
		src = &cp
	}
	out, err := yaml.Marshal(src)
	if err != nil {
		return nil, err
	}
	// omitempty drops a written `{}`, and a block that is gone keeps the
	// published one where `{}` takes it away.
	for _, b := range []struct {
		key   string
		empty bool
	}{
		{"clone_urls", c.CloneURLs != nil && len(c.CloneURLs) == 0},
		{"model_prices", c.ModelPrices != nil && len(c.ModelPrices) == 0},
		{"review_floor", c.ReviewFloor != nil && len(c.ReviewFloor) == 0},
	} {
		if b.empty {
			out = append(out, b.key+": {}\n"...)
		}
	}
	if c.retiredGrades == nil {
		return out, nil
	}
	// Expanded first: an alias inside the block would otherwise be written
	// without the anchor it names, which stays in the typed half. A copy, not a
	// decode into `any`, which panics on a list used as a key.
	block, err := yamledit.Expand(c.retiredGrades, yamledit.MaxExpandedNodes)
	if err != nil {
		return nil, err
	}
	tail, err := yaml.Marshal(map[string]*yaml.Node{"model_grades": block})
	if err != nil {
		return nil, err
	}
	return append(out, tail...), nil
}

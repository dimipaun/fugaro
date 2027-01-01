package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/tier"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// The layers a write lands in (D845). `default` is never a target — it is a
// level WINS can name, not a store — and neither is `shared`, which stands in
// for a key this machine's own file lacks rather than being a file of its own.
const (
	settingsLayerLocal   = "local"
	settingsLayerProject = "project"
	settingsLayerRepo    = "repo"
)

// settingsWriteLayers is the closed vocabulary --layer accepts on a write, in
// the order a refusal prints it.
var settingsWriteLayers = []string{settingsLayerLocal, settingsLayerProject, settingsLayerRepo}

// settingsFamilyCommands maps a registry Owner to the command family that
// writes its keys (D853). A key whose Owner is in here is refused by the
// generic path and pointed at that family: two paths writing one key is how
// the cross-key checks the families exist for get lost.
var settingsFamilyCommands = map[string]string{
	"models":      "fugaro models",
	"rigor":       "fugaro rigor set",
	"rigor floor": "fugaro rigor floor",
	"accounts":    "fugaro accounts",
	"secrets":     "fugaro secrets",
	"project":     "fugaro project",
	"engines":     "fugaro engines",
	"workspace":   "fugaro workspace",
	// The image map is a family of one command (D1906): the map is the project's
	// image policy keyed by repository, and `fugaro image map set` is where the
	// two are written together — the key it lands on and the entry it names are
	// checked against each other there, which a generic scalar write could not
	// do. Its refusal names that command rather than `fugaro project`, which
	// writes the project's other policy keys and not this one.
	"image map": "fugaro image map",
	// The clone URLs are a family of one command for the image map's reason and
	// a second one of its own: an entry is keyed by a canonical repository name
	// and its value is held to the node's own rule — this repository, on this
	// provider's host, with no credentials (projectpolicy.ValidCloneURLs) —
	// so the key and the value are checked against each other there and a
	// generic scalar write could land a URL a publish refuses. `fugaro project
	// clone-url` is that command, and the refusal names it rather than
	// `fugaro project`, which writes the project's other policy keys.
	"project clone-url": "fugaro project clone-url",
	// The security list and the layer's switch are a family of one command for
	// the image map's reason: a row of the list is addressed by its name and
	// written whole — a name, a glob and a category — which no generic scalar
	// write can do, and the switch beside it is the layer's own (D2613, M4 of
	// docs/config-ownership). The five rows named `config` until that command
	// was in the tree, because their one editor was the layer file
	// `fugaro config publish` carries; `fugaro rigor security add|rm` writes the
	// same two files entry by entry, so the family is the answer now, and the
	// refusal for one of the five names it rather than the publish door.
	"rigor security": "fugaro rigor security",
	// The binaries block is a family of one command for the same reason: both
	// its members are the owner's grant over the bytes a run may add, and each
	// is held to a rule no scalar write can apply — a pattern to the node's own
	// glob rule (projectpolicy.ValidBinariesAllow) and the cap to a ceiling a
	// project may only lower (ValidBinariesMaxBytes) — so the two are checked
	// against each other and against the file there. `fugaro project binaries`
	// is that command, and the refusal names it rather than `fugaro project`,
	// which writes the project's other policy keys and not this block.
	"project binaries": "fugaro project binaries",
	// The keys the routing table replaced are a family of one command as well
	// (MG4 of docs/model-credentials-routing/): a craft's access, a grade's
	// access and the cascade's two retired members are written by no command
	// any more, and `fugaro routing set` writes the entry that replaced each.
	// The token is what makes the family branch answer for them, which is what
	// keeps the generic path out of the layer's own spellings of the two
	// grades' keys — `layer.defaults.*` is on the allowlist — and the writer
	// table's line for a retired key is the one a person runs.
	"routing": "fugaro routing set",
}

// settingsGenericKeys is the allowlist of spec §4.4: the exact keys `settings
// set` writes, and the whole of them. It is an allowlist and not a list of the
// families to refuse because the registry grows: a key a later task adds is
// refused here until someone decides, deliberately, that the generic path owns
// it, where a denylist would hand every new row to `settings set` by omission.
//
// The names are spec §4.4's, and where they are not, the decision that put
// them here is named beside them. The project layer's own block is spelled with
// the `layer.` prefix (SD14), so §4.4's `default_template` is
// `layer.default_template` in the registry and its `defaults.git.*` is
// `layer.defaults.git.*`; the registry's spelling is the one listed, because a
// name the registry does not hold is refused before this list is reached.
//
// The four budget keys are one block and the generic path's whole (D1179):
// §4.4's list names two of them, the audit (docs/settings-commands/audit.md:81)
// finds the other two are user settings too, and until D1179 this list refused
// them on purpose — a key the read prints, the local config writes and no
// command owned. What `fugaro budget set` writes is the budget **database**'s
// caps under its own ETag-guarded write; it owns no registry row, so naming it
// the owner of these four would refuse two keys this path writes today.
//
// The wildcard blocks this design manages are listed by their registry pattern
// (D1161). A person writes `workflows.web.commands.test`; settingsWriteLookup
// matches it against the `workflows.*.commands.test` row below and keeps the
// key as written, which is the path the edit lands on and the name the document
// and the diff carry. Nothing enumerates a wildcard block's concrete spellings,
// which is what lets one written key create a block the file does not hold —
// D1161's stated cost, and the reason the layer a write lands in is still the
// row's own Layers. The stage account's block is the one exception and is
// described at its own entries below: its segment is a closed vocabulary rather
// than a name the file invents, so the registry carries the row and this list
// names it.
var settingsGenericKeys = map[string]bool{
	"budget.per_run_usd":       true,
	"budget.max_run_tokens":    true,
	"budget.allowed_models":    true,
	"budget.unreachable_grace": true,
	"budget.mode":              true,
	"budget.per_day_usd":       true,
	// The bake switch (D1901) is here by IS7's own interface: the setup wizard
	// asks the question and writes the answer through this path, and changing it
	// afterwards is the same write followed by a rebuild notice — the key has no
	// cross-key rule (the resolver reads the boolean and nothing beside it), so
	// a family for it would be a command that does what this one does.
	"bake_repos":             true,
	"base_branch":            true,
	"max_parallel":           true,
	"local_runs.max_jobs":    true,
	"local_runs.mode":        true,
	"local_runs.repos.*":     true,
	"readonly_paths":         true,
	"merge.rules":            true,
	"merge.tests":            true,
	"merge.method":           true,
	"update_check":           true,
	mobileEnabledKey:         true,
	"commit_name":            true,
	"commit_email":           true,
	"layer.default_template": true,
	// D873's account choice (spec §11.1). They are here by name because they
	// are not §4.4's list: §4.4 predates them, and a registry row no list
	// carries is a key nobody can write.
	"default_claude_account":  true,
	"claude_account_auto":     true,
	"stages.*.claude_account": true,
	// The pools' subscription switch (F22, D1636) is here for the account
	// choice's reason: it is not §4.4's list either, and a registry row no list
	// carries is a key nobody can write. It is the one write that turns D1622's
	// inert rule off, so the row carries TypedWhy and the agent-session fence
	// asks its sentence.
	"subscription_spread": true,
	// The pause block's settings (R11 of docs/model-credentials-routing,
	// D3184, D3187, D3190) are here for the same reason one step further out:
	// the read prints them, the local config is their only store and the
	// publish copies them into the policy node, so a row this list does not
	// name is a setting nobody can write at all. They are local-only and are
	// named apart rather than reached by a `pause.` prefix, the orchestrator
	// block's rule: a prefix is not the reason a row resolves, and the block
	// has no member this path refuses. `pause.mode` is not here: it left the
	// surface when `on_exhausted` replaced it (T7 of docs/credsrv-on-exhausted/),
	// and the member stays only for the migration that reads an older file.
	"pause.wait_in_job":  true,
	"pause.min_pause":    true,
	"pause.max_pause":    true,
	"pause.on_exhausted": true,
	// The orchestrator's deadlines, local-only like the pause rows.
	"orchestrator_deadlines.ready":   true,
	"orchestrator_deadlines.running": true,
	"orchestrator_deadlines.review":  true,
	"orchestrator_deadlines.landing": true,
	"landing_policy":                 true,
	"orchestrator_runs_per_task":     true,
	// The pattern above is the registry's shape and this is every stage of the
	// closed set beside it, one spelling per config.RunStages name: the registry
	// carries a row for each (internal/settings' stageAccountRows), and a row no
	// list here names is a key the read offers an edit for and this path
	// refuses. TestSettingsWritesEveryRunStageAccountKey is what fails when a
	// stage lands in config.RunStages and not here.
	"stages.adversarial.claude_account":  true,
	"stages.fix.claude_account":          true,
	"stages.implement.claude_account":    true,
	"stages.plan.claude_account":         true,
	"stages.review.claude_account":       true,
	"stages.review_first.claude_account": true,
	"stages.triage.claude_account":       true,
	// The ladder's per-mode override table (E3). A mode's own member is the one
	// spelling of the block that carries a varying segment, so it is named here
	// the way the stage account's pattern is: the registry carries the row and
	// settingsWriteLookup reaches a wildcard row only through this list.
	"escalation.modes.*.r2_after_hours":    true,
	"escalation.modes.*.r2_after_attempts": true,
	"escalation.modes.*.r3_after_hours":    true,
	// A repository's workflows.* (37 rows) and the project layer's templates.*
	// (36), in the registry's own order.
	"workflows.*.template":                            true,
	"workflows.*.job_shape":                           true,
	"workflows.*.base":                                true,
	"workflows.*.checkout":                            true,
	"workflows.*.image.node":                          true,
	"workflows.*.image.jdk":                           true,
	"workflows.*.image.apt":                           true,
	"workflows.*.image.setup":                         true,
	"workflows.*.image.skip_build_scripts":            true,
	"workflows.*.image.tools":                         true,
	"workflows.*.image.key_files":                     true,
	"workflows.*.dockerfile":                          true,
	"workflows.*.commands.build":                      true,
	"workflows.*.commands.test":                       true,
	"workflows.*.commands.lint":                       true,
	"workflows.*.commands.preflight":                  true,
	"workflows.*.commands.fix":                        true,
	"workflows.*.commands.render":                     true,
	"workflows.*.commands.probe":                      true,
	"workflows.*.commands.rerun_failed":               true,
	"workflows.*.commands.reports":                    true,
	"workflows.*.cache":                               true,
	"workflows.*.secrets":                             true,
	"workflows.*.resources.cpu":                       true,
	"workflows.*.resources.memory":                    true,
	"workflows.*.timeouts.total":                      true,
	"workflows.*.timeouts.stage":                      true,
	"workflows.*.timeouts.verify":                     true,
	"workflows.*.timeouts.render":                     true,
	"workflows.*.timeouts.finalize_reserve":           true,
	"workflows.*.rebuild.check":                       true,
	"workflows.*.rebuild.max_age":                     true,
	"workflows.*.rebuild.lockfiles":                   true,
	"workflows.*.rebuild.base":                        true,
	"workflows.*.rebuild.paths":                       true,
	"workflows.*.inputs.max_files":                    true,
	"workflows.*.inputs.max_bytes":                    true,
	"workflows.*.inputs.max_total_bytes":              true,
	"workflows.*.test_selection.loop_budget":          true,
	"workflows.*.test_selection.final_budget":         true,
	"workflows.*.test_selection.full_ci.workflow":     true,
	"workflows.*.known_failures.workflow":             true,
	"workflows.*.known_failures.max":                  true,
	"layer.templates.*.description":                   true,
	"layer.templates.*.base":                          true,
	"layer.templates.*.image.node":                    true,
	"layer.templates.*.image.jdk":                     true,
	"layer.templates.*.image.apt":                     true,
	"layer.templates.*.image.setup":                   true,
	"layer.templates.*.image.skip_build_scripts":      true,
	"layer.templates.*.image.tools":                   true,
	"layer.templates.*.image.key_files":               true,
	"layer.templates.*.commands.build":                true,
	"layer.templates.*.commands.test":                 true,
	"layer.templates.*.commands.lint":                 true,
	"layer.templates.*.commands.fix":                  true,
	"layer.templates.*.commands.render":               true,
	"layer.templates.*.commands.probe":                true,
	"layer.templates.*.commands.rerun_failed.command": true,
	"layer.templates.*.commands.rerun_failed.each":    true,
	"layer.templates.*.commands.reports":              true,
	"layer.templates.*.cache.*.key":                   true,
	"layer.templates.*.cache.*.paths":                 true,
	"layer.templates.*.cache.*.rollover":              true,
	"layer.templates.*.cache.*.warm":                  true,
	"layer.templates.*.cache.*.shards":                true,
	"layer.templates.*.resources.cpu":                 true,
	"layer.templates.*.resources.memory":              true,
	"layer.templates.*.timeouts.total":                true,
	"layer.templates.*.timeouts.stage":                true,
	"layer.templates.*.timeouts.verify":               true,
	"layer.templates.*.timeouts.render":               true,
	"layer.templates.*.timeouts.finalize_reserve":     true,
	"layer.templates.*.rebuild.check":                 true,
	"layer.templates.*.rebuild.max_age":               true,
	"layer.templates.*.rebuild.lockfiles":             true,
	"layer.templates.*.rebuild.base":                  true,
	"layer.templates.*.rebuild.paths":                 true,
	"layer.templates.*.inputs.max_files":              true,
	"layer.templates.*.inputs.max_bytes":              true,
	"layer.templates.*.inputs.max_total_bytes":        true,
	"layer.templates.*.checkout":                      true,
	// The layer's ab.* is the third block D1161 names. Its rows are the models
	// family's today, and the family refusal is asked before this list, so
	// listing them changes no answer: they are here because the block is this
	// design's to write once the owner column names the generic writer (D1178),
	// and a block listed in two places is the drift D1161's own cost names.
	"layer.ab.rate":              true,
	"layer.ab.repos":             true,
	"layer.ab.max_pairs_per_day": true,
	"layer.ab.challengers":       true,
	"layer.ab.judge_model":       true,
	"layer.ab.exchange_rate":     true,
	// The three blocks above, spelled as the block rather than as its leaves
	// (G4, D1175): the registry holds a row for each leaf and none for the
	// block, and a person writes the block when they add or take away one entry
	// of it (--add-entry, --remove-entry). settingsWriteLookup reaches them
	// through the entry table — the same table a repository's blocks are in —
	// and this list is what says the generic path owns them. The layer's
	// `defaults.agent` and `defaults.git` need no entry here: the
	// `layer.defaults.` prefix below covers them, which is §4.4's own spelling
	// of that block.
	"layer.ab": true,
	"layer.templates.*.commands.rerun_failed": true,
	"layer.templates.*.cache":                 true,
	// A template's workflow secrets (R10 of docs/project-wide-repo-keys) are the
	// block the owner declares a shared secret through, one word deeper than a
	// repository's own: the entry pair is the spelling that grows it, and the
	// registry spells its members by their leaves (`layer.templates.*.secrets.*.
	// name`), so the block is what this list names.
	"layer.templates.*.secrets": true,
	// The four members of a repository's entry a person writes (G10, D1173):
	// a map of scalars and one list, which is the shape §2 reaches, so they are
	// this path's rather than `fugaro project repos set`'s. The two members of
	// that entry `fugaro update` records — vertex and the served facts — are NOT
	// here and keep the `project` owner in the registry: a person writes no
	// record of what a run applied.
	"repos.*.provider":      true,
	"repos.*.base_branch":   true,
	"repos.*.workflows":     true,
	"repos.*.github_app_id": true,
	// R1's own group (docs/config-ownership): the rows whose owner column named
	// a writer that does not write them and which D2603 hands to this path —
	// a scalar, a flag or a list in a file this command writes. Naming a key
	// here is the whole of what makes it writable, so the two moves are one
	// edit: a row moved to `settings set` and left out of this list is a row
	// saying a command writes a key it refuses (F13), and
	// TestSettingsOwnerStringsAreAClosedVocabulary is what fails on it.
	//
	// The orchestrator block and the two nudge thresholds are the machine's own
	// config, `triage`, `review_against_task`, `verifier_accounts` and the two
	// schedules are local and project keys this path already writes the file
	// of, and
	// `planning.decoupling` is the fifth of the four file-carrier rows G12 left
	// with the layer file's token while its repository half was never in that
	// file. Every one of them is named rather than reached by a prefix: a
	// prefix is not the reason a wildcard row resolves, and a key no list here
	// names is a read row no write lands on.
	"orchestrator.max_running":              true,
	"orchestrator.batch_size":               true,
	"orchestrator.spawn_per_minute":         true,
	"orchestrator.spawn_per_hour":           true,
	"orchestrator.spawn_per_day":            true,
	"orchestrator.decision_model_per_class": true,
	"issues.nudge_after_days":               true,
	"issues.nudge_recurrence":               true,
	"triage":                                true,
	"review_against_task":                   true,
	// The member's switch for the personal half of a workspace's credentials
	// (WC6 of docs/workspace-credentials/, R9, D2972) is the three above by
	// their own reason: it is a boolean of the machine's own file the publish
	// copies into the member's policy node, and a registry row no list here
	// names is a switch the member's admin could not set at all — the service
	// that enforces it reads the node and nothing on the member's disk.
	"personal_workspace_tokens":       true,
	"verifier_accounts":               true,
	"layer.jobs.reports.paused":       true,
	"layer.jobs.catalog_check.paused": true,
	"planning.decoupling":             true,
	// The three spellings R1's rows gained and this list did not yet name (W3):
	// the repository's `workflows.*.needs` and `workflows.*.ab.reviewer_arm` are
	// rows the registry holds with the generic writer's own token, and a row the
	// write refuses while its column names this path is the pair F13 forbids —
	// the two are listed like every other wildcard block, so a concrete spelling
	// (`workflows.web.needs`) is a key a write lands on.
	//
	// `mobile_allow` is the block a person declares a phone with (D231, D2603),
	// and it is named as the block rather than as its three leaves: an entry is
	// the whole of what the write takes — the `uid`, the `address` and the `role`
	// together, which is `--add-entry`'s own rule — and the registry's rows for
	// the leaves carry a `*` no write lands on, so naming them here would register
	// writers whose argv edits a path the loader refuses (settingsEntryRow builds
	// the block's row from those leaves, and this list is what admits it).
	"workflows.*.needs":           true,
	"workflows.*.ab.reviewer_arm": true,
	"mobile_allow":                true,
	// A craft's output limit (D4923), one exact key each: the rest of a local
	// craft is the models and routing commands' to write.
	"crafts.coder.max_output_tokens":           true,
	"crafts.review.max_output_tokens":          true,
	"crafts.senior-review.max_output_tokens":   true,
	"crafts.security-review.max_output_tokens": true,
	"crafts.merge-judge.max_output_tokens":     true,
	"crafts.test-selector.max_output_tokens":   true,
}

// settingsGenericPrefixes are the blocks spec §4.4 hands to the generic path
// whole. A prefix covers the block's scalars and string lists: no entry here
// carries a varying segment, and settingsWriteLookup reaches a wildcard
// registry row only for a spelling settingsGenericKeys names, so a prefix is
// never the reason a map entry resolves.
//
// `credentials.` stood here until K1 and is deliberately gone (D2613). §4.4
// handed this path the name, but the registry's `credentials.*` rows are the
// published node's spelling of the credentials cascade — `credential_cascade`
// is what this machine's file calls the same block (F23) — whose owner is the
// accounts family and whose writer is `fugaro accounts cascade set`. The prefix
// was the reason a `credentials.` name reached the allowlist's branch at all,
// and a block the owner writes through a command of its own is not one this
// path may go on claiming. `clone_urls.` is §4.4's name for a block §5.6's
// family adds, and it stays until that family lands.
var settingsGenericPrefixes = []string{
	"agent.", "git.", "followup.", "governance.", "watch.",
	"layer.defaults.", "layer.governance.",
	"clone_urls.",
	// The ladder's own block (E3). It is §4.4's list's successor in shape and
	// not in origin: the keys are T-E3's, and the generic path is their one
	// door — which is what puts the owner's own hand (the typed form below) and
	// the coding agent's session in front of them at all.
	"escalation.",
}

// settingsGenericKey reports whether spec §4.4 gives the generic path the key.
func settingsGenericKey(key string) bool {
	if settingsGenericKeys[key] {
		return true
	}
	for _, p := range settingsGenericPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// settingsWriteOptions are the flags `set` and `unset` share.
type settingsWriteOptions struct {
	project string
	config  string
	layer   string
	repo    string
	yes     bool
	// ask is --ask, the symmetric half of --yes (the owner's rule of
	// 2026-11-04): in a project whose marks say it is managed, where this
	// command would ask nothing, it asks the write's own question instead — and
	// never one for a widening. Unmanaged, it says so and changes nothing;
	// with no terminal, in a managed project, it refuses rather than proceeds
	// (managed_ask.go is the whole of it). It is refused beside --yes.
	ask    bool
	add    string
	remove string
	// replace is the whole list `settings set KEY VALUE...` writes.
	replace []string
	// addEntry and removeEntry are the entry pair (D1162). Each --add-entry
	// occurrence is one `field=value` of the one entry the command writes, and
	// --remove-entry takes the one value that addresses the entry: a map
	// member's name, or an object list's key field value.
	addEntry    []string
	removeEntry []string
	dryRun      bool
	jsonOut     bool
	// repoPath is the checkout --repo named when it named a path, and "" when
	// it is empty or already reads as owner/name. The reduction repoArg makes
	// loses which clone was pointed at, and a machine may remember several of
	// one repository, so the path is kept here to be the file the write lands
	// in (settingsRepoFile).
	repoPath string
	// executableChanges is --executable-changes, the owner's own word
	// (config publish's flag): a repo-layer write that changes a key of a
	// workflow which runs as shell — commands.*, image.apt, image.setup and
	// the rest of config.ExecutableKeys — is refused without it (spec §3.7,
	// workflowExecutableGate).
	executableChanges bool
	// noApply is --no-apply (D1565): the write lands and none of the steps it
	// owes runs, so the change is saved and not live and `fugaro apply` is the
	// command that finishes it. The flag is the shared helper's
	// (addNoApplyFlag), so every management command spells it identically.
	noApply bool
}

// settingsDocKind names the document a write lands in: the local project
// config, the local project layer file, or a repository's fugaro.yaml.
type settingsDocKind int

const (
	settingsDocLocal settingsDocKind = iota
	settingsDocLayer
	settingsDocRepo
)

// settingsTarget is where one write lands: the file, the path inside it, and
// what it takes to read the edited bytes back strictly.
type settingsTarget struct {
	layer   string
	kind    settingsDocKind
	path    string
	keyPath []string
	anchor  config.ReposAnchor
	// project is the selected project's name: a repository's fugaro.yaml is
	// refused when it is anchored to another one.
	project string
}

// newSettingsGetCmd is `fugaro settings get KEY`: the read narrowed to one key.
// It is the same resolver as `settings`, so a key set nowhere prints its
// default row and exits 0 (D852), and an unknown key exits non-zero with the
// nearest registry names.
func newSettingsGetCmd() *cobra.Command {
	var o settingsOptions
	cmd := &cobra.Command{
		Use:   "get KEY",
		Short: "Show one setting, what decides it, and its default",
		Long: `Show one row of the settings read, for one key.

A key set at no layer prints its default row and exits 0: a state that is
already the answer is not a failure. An unknown key exits non-zero with the
nearest registry names.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSettings(cmd, args, o)
		},
	}
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringVar(&o.repo, "repo", "", "read this repository's fugaro.yaml (owner/name, or a path inside its checkout)")
	f.BoolVar(&o.jsonOut, "json", false, "print the versioned document")
	return cmd
}

// newSettingsSetCmd is `fugaro settings set`: the generic write path.
func newSettingsSetCmd() *cobra.Command {
	var o settingsWriteOptions
	// noApply is the shared flag helper's (D1565), registered below the literal
	// and read at RunE time: the closure needs the variable in scope, and the
	// flag can only be registered on a command that exists.
	var noApply *bool
	cmd := &cobra.Command{
		Use:   "set KEY VALUE...",
		Short: "Write one setting into one of the three documents",
		Long: `Write one setting into the local project config, the local project layer
file, or a repository's fugaro.yaml.

The layers are ` + "`local`" + ` (the local project config), ` + "`project`" + ` (the local
project layer file) and ` + "`repo`" + ` (a checkout's fugaro.yaml); ` + "`default`" + ` is never
a target. With no --layer a ceiling — a key whose layers tighten each other,
so the smaller value wins — lands in the project layer when the key may be set
there and in the local project config when it may not, and every other key
lands in the narrowest layer it may be set in. --layer repo without --repo uses
the current directory's checkout and refuses when the directory is not one.

A key the project owns is refused here whatever --layer names: the model
choice (agent.model, agent.models.*, agent.levels.<l>.model), ab.rate, the
rigor default and areas and a grade's model moved out of a repository's file,
and each is refused with the command that states it in its new home —
` + "`fugaro models use --layer project`" + ` for a model, ` + "`fugaro rigor set --repo`" + ` for the
rigor level. ` + "`fugaro settings unset`" + ` still removes one from a repository's file.

On a string-list key the values given are the whole new list; ` +
			"`fugaro settings add`" + ` and ` + "`fugaro settings rm`" + ` (also spelled --add V and --remove V here) change
one item. A map or an object list takes --add-entry and --remove-entry instead: --add-entry carries
one entry, one field=value per member the entry has, and --remove-entry carries
the one value the entry is addressed by — a map member's name, or an object
list's key field value, which is how an entry of an object list is named and
never its position. One entry per command: several entries are several
invocations. A map's entry is one member, so --add-entry edits the members of a
map the file already holds, and a map the loader wants whole cannot be built
one member at a time. A list emptied by --remove or --remove-entry is refused:
an absent key and an empty list mean different things to the loader, so use
unset to remove the key.

A write into a repository's fugaro.yaml that changes a workflow's commands or
image steps needs --executable-changes: those values run as shell in every run
of that repository, so the change is the owner's own step exactly as it is for
` + "`fugaro workflow add|rm`" + ` and ` + "`fugaro config publish`" + ` (spec §3.7). A
--layer project write that changes a template's commands, image steps or env
needs it too. A dry run writes nothing and is answered rather than refused.

A stage's Claude account is a key of its own — ` + "`stages.<stage>.claude_account`" + `, one
per stage name this binary runs (plan, implement, review_first, review,
adversarial, triage, fix) — and it is how a stage is repointed from one account to
another without editing the local config by hand. Its value is a name the local
config's claude_accounts declares, or ` + "`default`" + ` for the unsuffixed account: an
undeclared name is refused naming the declared ones, and an account whose
reach does not cover every repository this project onboards is refused
naming the repositories it misses. ` + "`unset stages.<stage>.claude_account`" + ` puts the key
back to the project's default account.

Three classes a coding agent's session may not write, and they are the whole of
what is refused it: a key that raises a budget — a ceiling key (budget.*,
governance.*, the agent caps agent.max_budget_usd and agent.max_run_tokens with
the layer's own spellings) loosened, or one of them removed so the layer below
decides again — a key that widens a secret's allow_data_to, and a write that
puts more of the project's runs into the A/B sampling (ab.rate and
ab.max_pairs_per_day raised, a challenger added). The refusal names the key and
nothing is written (D1552, D3425 as amended). Your own terminal writes any of
them and asks nothing for it.

--dry-run says what the edit would do — the key, the layer, the file, the old
and the new value, and whether it raises a limit — and writes nothing: no
confirmation, no backup, no change to any file. It is answered with no
terminal, and with --json it prints the versioned document
schemas/settings-write.schema.json describes, which is what a caller that draws
an edit reads. --dry-run takes no bare --json (the two answer different
questions).

A write runs the steps its key declares: the published policy node for a key
the machine's own config carries, the project layer file for a project-layer
key, and nothing at all for a write into a checkout's fugaro.yaml — that file
is live once the change is merged, and no step here can make it live before
then. A step that fails leaves the change saved and the step pending and exits
non-zero. --no-apply saves the change and runs none of the steps: ` + "`fugaro apply`" + `
runs them later.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.noApply = *noApply
			return runSettingsSet(cmd, args, o)
		},
	}
	noApply = addNoApplyFlag(cmd)
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringVar(&o.layer, "layer", "", "the layer to write ("+strings.Join(settingsWriteLayers, ", ")+")")
	f.StringVar(&o.repo, "repo", "", "the repository whose fugaro.yaml to edit (owner/name, or a path inside its checkout)")
	f.BoolVar(&o.ask, "ask", false, "in a project whose marks say it is managed, ask the confirmation this write would otherwise get (the y/N) instead of writing on the gate's verdict: a managed project asks nothing by default, and this is the flag that puts the question back — a widening is the owner's own step and is asked nothing with or without it (D1552). Refused where nobody can answer them (a coding agent's session, a pipe); a no-op with a sentence in a project that is not managed")
	f.StringVar(&o.add, "add", "", "add an item to a string-list key")
	f.StringVar(&o.remove, "remove", "", "remove an item from a string-list key")
	f.StringArrayVar(&o.addEntry, "add-entry", nil, "add one entry to a map or an object list (field=value, once per member the entry has)")
	f.StringArrayVar(&o.removeEntry, "remove-entry", nil, "remove one entry from a map or an object list (the member's name, or the key field's value)")
	f.BoolVar(&o.executableChanges, "executable-changes", false, "allow a --layer repo write that changes a workflow's commands or image steps, or a --layer project write that changes a template's commands, image steps or env (they run, or set what runs, in the repositories that take them)")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what the edit would do and write nothing")
	f.BoolVar(&o.jsonOut, "json", false, "print the dry run's document (with --dry-run)")
	return cmd
}

// newSettingsUnsetCmd is `fugaro settings unset`: it removes the key from one
// layer so the layer below decides again, and never writes a default in its
// place.
func newSettingsUnsetCmd() *cobra.Command {
	var o settingsWriteOptions
	// noApply is the shared flag helper's (D1565), registered below the literal
	// and read at RunE time: the closure needs the variable in scope, and the
	// flag can only be registered on a command that exists.
	var noApply *bool
	cmd := &cobra.Command{
		Use:   "unset KEY",
		Short: "Remove one setting from one of the three documents",
		Long: `Remove a key from one layer so the layer below decides again.

It never writes a default in the key's place: a written default is
indistinguishable from a deliberate pin and silently wrong the day the built-in
changes. Nothing to remove is a no-op with a sentence and exit 0, so an
idempotent script does not fail.

Removing a ceiling key is refused a coding agent's session with the key named:
taking the cap away hands the decision back to a looser layer, and that is a
budget raise however it is spelled (D1552, D3425 as amended). Your own terminal
removes it and asks nothing.

Taking away a workflow's commands or image steps changes what a run of that
repository executes as shell, so it needs --executable-changes exactly as
writing one does (spec §3.7).

--dry-run says what the removal would do — the key, the layer, the file, the
value it takes away, and whether it raises a limit — and writes nothing: no
confirmation, no backup, no change to any file. It is answered with no
terminal, and with --json it prints the versioned document
schemas/settings-write.schema.json describes. --dry-run takes no bare --json
(the two answer different questions).

A removal runs the steps its key declares, exactly as writing one does: the
published policy node for a key the machine's own config carries, the project
layer file for a project-layer key, and nothing at all for a checkout's
fugaro.yaml — that file is live once the change is merged, and no step here can
make it live before then. A step that fails leaves the change saved and the
step pending and exits non-zero. --no-apply saves the change and runs none of
the steps: ` + "`fugaro apply`" + ` runs them later.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.noApply = *noApply
			return runSettingsUnset(cmd, args, o)
		},
	}
	noApply = addNoApplyFlag(cmd)
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringVar(&o.layer, "layer", "", "the layer to write ("+strings.Join(settingsWriteLayers, ", ")+")")
	f.StringVar(&o.repo, "repo", "", "the repository whose fugaro.yaml to edit (owner/name, or a path inside its checkout)")
	f.BoolVar(&o.ask, "ask", false, "in a project whose marks say it is managed, ask the confirmation this removal would otherwise get instead of writing on the gate's verdict: a managed project asks nothing by default, and this is the flag that puts the question back. Refused where nobody can answer it (a coding agent's session, a pipe); a no-op with a sentence in a project that is not managed; refused beside --dry-run and --json")
	f.BoolVar(&o.executableChanges, "executable-changes", false, "allow a --layer repo write that takes away a workflow's commands or image steps, or a --layer project write that changes a template's commands, image steps or env (they run, or set what runs, in the repositories that take them)")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what the edit would do and write nothing")
	f.BoolVar(&o.jsonOut, "json", false, "print the dry run's document (with --dry-run)")
	return cmd
}

// settingsWriteRow finds the row a write names and refuses what the generic
// path never writes: a key marked Sensitive, whose value the diff would print;
// a key a dedicated family owns (D853); a key with a varying segment, which is
// a map entry and has no generic form; and every key spec §4.4 does not hand
// the generic path.
//
// The map-entry refusal comes before the allowlist on purpose: §4.2 step 1
// says a map-valued key has no generic form *always*, so `workflows.*.commands.
// test` is refused as a map entry and not as a key nobody listed.
func settingsWriteRow(key string) (settings.Row, error) {
	return settingsWriteRowHinted(key, false)
}

// settingsUnsetRow is settingsWriteRow for a removal: the same row and the same
// refusals but the family's, because a removal states no value to be judged —
// see settingsRefuseRow.
func settingsUnsetRow(key string) (settings.Row, error) {
	return settingsRowHinted(key, false, true)
}

// settingsWriteListRow is settingsWriteRow for an --add or a --remove: the same
// row and the same refusals, and a hint narrowed to the keys that take a list,
// because a scalar answered `--add` with itself is a name the person has to
// come back from.
func settingsWriteListRow(key string) (settings.Row, error) {
	return settingsWriteRowHinted(key, true)
}

// settingsWriteRowHinted is settingsWriteRow with list saying whether the write
// is an --add or a --remove. list reaches no refusal but the unknown-key one:
// which rows this path writes is the same question either way. What it finds is
// refused by settingsRefuseRow.
func settingsWriteRowHinted(key string, list bool) (settings.Row, error) {
	return settingsRowHinted(key, list, false)
}

// plainEnvKeyRE is every spelling of a plain env: map or one of its names, whose
// one writer is fugaro config env.
var plainEnvKeyRE = regexp.MustCompile(`^(layer\.(templates\.[^.]+\.)?|workflows\.[^.]+\.)env(\.|$)`)

// settingsRowHinted is the row a write or a removal names, refused by
// settingsRefuseRow.
func settingsRowHinted(key string, list, remove bool) (settings.Row, error) {
	if plainEnvKeyRE.MatchString(key) {
		return settings.Row{}, userErr("%s: plain settings are written with fugaro config env", key)
	}
	row, registry, ok := settingsWriteLookup(key)
	if !ok {
		return settings.Row{}, userErr("%s: no setting has that name; the nearest are %s",
			key, strings.Join(nearestSettings(key, settingsWriteHintRows(list)), ", "))
	}
	return settingsRefuseRow(key, registry, row, remove)
}

// settingsRefuseRow is the refusals over a row and the registry spelling that
// names it, in the order they are asked. It is settingsWriteRowHinted's own
// second half, lifted out because the project layer's blocks have a row the
// registry does not hold (settingsEntryRow builds it from the block's
// leaves) and a row built here must meet the same sentences in the same order as
// one found in the registry — a second copy of them would be a second answer to
// what the generic path writes.
func settingsRefuseRow(key, registry string, row settings.Row, remove bool) (settings.Row, error) {
	if row.Sensitive {
		return settings.Row{}, userErr("%s is a sensitive setting, and the generic path never writes one: its value would be printed in the diff this command shows (spec §2.3)", key)
	}
	if family, ok := settingsFamilyCommands[row.Owner]; ok {
		// A removal states no value, so it is not the second writer of a
		// family's key: taking the key out hands the decision back to the layer
		// below (spec §4.3) rather than writing anything, and for a key the
		// generic path's own list carries it is the one command there is —
		// `fugaro models use` writes `agent.models.vision` and has no form that
		// clears it (#6733). The family's sentence stays for every other key,
		// and for a write either way.
		if !remove || !settingsGenericKey(registry) {
			if w, ok := settingsRefusalWriter(key); ok {
				return settings.Row{}, userErr("%s", settingsRefusalNamesTheWriter(key, row, w))
			}
			return settings.Row{}, userErr("%s is written by %s, not by the generic path: settings set writes no route, price, rigor mode, floor, account, job shape, credential, clone URL, image map, binary admission or workspace key", key, family)
		}
	}
	if strings.Contains(key, "*") {
		return settings.Row{}, userErr("%s varies with a name this command does not take: a key with a * is a map entry, and a map has no generic form", key)
	}
	// A block is a shape and not a setting (settings.IsBlock): `governance.
	// stage_timeout` holds a stage's own bound and has no value of its own, so a
	// scalar written at its spelling would land on the block and be refused at
	// the file's own re-read — "cannot unmarshal !!str into
	// config.StageTimeout", an answer about the reader rather than about the
	// key. It is refused here, beside the map-entry case and for the same
	// reason, and the row stays in the read: a person reading `fugaro settings`
	// sees the block and the settings it holds (D2604).
	//
	// The question is asked of the registry's own table and not of the key:
	// the entry pair (--add-entry, --remove-entry) names a block deliberately,
	// and the row such a write is about is built from the block's leaves rather
	// than held by the registry (settingsEntryRow, D1175 — `layer.ab
	// --add-entry rate=0.05`). A key the registry holds no row for is no block
	// of this path's, and one whose row the registry holds is refused here
	// whatever was asked of it.
	if reg, ok := settings.Lookup(key); ok && settings.IsBlock(reg.Key) {
		return settings.Row{}, userErr("%s is a block of settings rather than a setting: it holds %s; write one of them", key, strings.Join(settings.BlockChildren(row.Key), ", "))
	}
	if !settingsGenericKey(registry) {
		// A key the allowlist does not carry is refused with the sentence above
		// unless the writer table answers for it: the budget's caps and the kill
		// switch are neither a family's nor a spec §4.4 key — they live in the
		// project's Realtime Database rather than in a settings file — and item 6
		// asks for the command that writes one, not for the list of what this
		// path does write (W3).
		if w, ok := settingsRefusalWriter(key); ok {
			return settings.Row{}, userErr("%s", settingsRefusalNamesTheWriter(key, row, w))
		}
		return settings.Row{}, userErr("%s is not a key the generic path writes: settings set writes spec §4.4's settings (the budget scalars, base_branch, max_parallel, update_check, watch.*, commit_name, commit_email, agent.*, git.*, followup.*, governance.*, default_template, clone_urls.* and the layer's defaults.*), the account choice (default_claude_account, claude_account_auto, stages.<stage>.claude_account), the pools' subscription switch (subscription_spread) and a repository's workflows.<name>.* and the project layer's templates.<name>.*, and refuses the installation's own plumbing — an endpoint, a terraform switch, a generation counter, name or runs_bucket — however it is spelled", key)
	}
	return row, nil
}

// liftedKeyAt is the lifted key a write names: C1's list is the only answer to
// "is this key lifted" (contract-lift-keys.md (c)), so a consumer looks the
// path up there rather than keeping a list of its own.
//
// What is lifted is the key and not a layer: D3237 moves it out of a
// repository's file into the project, so a write of one into a repository is
// the trap R15 refuses (F23), and LiftedKey.Why is the one sentence the
// contract holds for it — the same one S2 prints over a file that still writes
// it and release B's validate refuses.
func liftedKeyAt(key string) (config.LiftedKey, bool) {
	for _, k := range config.LiftedKeys {
		if k.Key == key {
			return k, true
		}
	}
	return config.LiftedKey{}, false
}

// settingsRefusalWriter is the writer a refusal prints the line of: the writer
// table's answer for the key where that answer is a command line that runs. A
// labelled row answers with no argv — the label is what stands in for one — so
// it is no writer here, and the family or allowlist sentence stands for it
// (docs/contracts/config-ownership.md §3, §5).
//
// The answer is the whole of the question and not the row's owner column: the
// column is a token a family or a file is named by, and the table is what a
// write really runs. `bitbucket_api_roots` names the secrets family and
// `caps.global.per_day_usd` names no family at all, and both are keys the
// refusal now hands a command line for.
func settingsRefusalWriter(key string) (settings.Writer, bool) {
	w, ok := settings.WriterOf(key)
	if !ok || w.Label != "" || len(w.Argv) == 0 {
		return settings.Writer{}, false
	}
	return w, true
}

// settingsRefusalNamesTheWriter is the sentence a refusal prints for a key the
// writer table answers for (W3, item 6 of the owner's direction): the command
// that writes it, its whole command line with the key filled in, and the layer
// spellings the key has where there is more than one — the line's own `--layer`
// word is the spelling it was written at, and a key stated in two files needs
// the second named or a person at the other layer runs a line that refuses
// (docs/contracts/config-ownership.md §6). The value word is left as the line
// carries it, which is the caller's to fill, and a word ArgvFor cannot place —
// the security rows' category — is printed as written rather than dropped:
// what the refusal prints is the shape of the write and not a line with a
// silently different meaning (§2).
//
// The head stays the write's own sentence — "is written by X, not by the
// generic path" — because it is the read's pair (D1178) and the console's
// (settings --json's `owner`, drawn as `written by <owner>, not by the generic
// path`); the writer's own command is the name in it where the table has one,
// which is a command rather than a family a reader would have to look up.
func settingsRefusalNamesTheWriter(key string, row settings.Row, w settings.Writer) string {
	sentence := fmt.Sprintf("%s is written by %s, not by the generic path: run `fugaro %s`",
		key, w.Command, strings.Join(w.ArgvFor(key), " "))
	if layers := settingsWriteLayerSpellings(row); len(layers) > 1 {
		sentence += fmt.Sprintf(" (--layer is one of %s)", strings.Join(layers, ", "))
	}
	return sentence
}

// settingsWriteLayerSpellings is the layers of a key `--layer` accepts, in the
// order the flag's own vocabulary prints them. The registry's Layers carry the
// levels a key is stated at, and only the three a write lands in are a `--layer`
// word: `shared` stands for a key this machine's file lacks, `flag` for a key
// the loader owns, and a node or cloud layer is no file of this command's — a
// sentence naming one would offer a spelling the flag refuses.
func settingsWriteLayerSpellings(row settings.Row) []string {
	out := make([]string, 0, len(settingsWriteLayers))
	for _, layer := range settingsWriteLayers {
		if slices.Contains(row.Layers, layer) {
			out = append(out, layer)
		}
	}
	return out
}

// settingsWriteLookup is the row a write names, with the registry's own
// spelling of that key beside it. The two differ for a key whose registry
// spelling carries a varying segment: `stages.*.claude_account` is the row, and
// `stages.review.claude_account` is the key a person writes. The row keeps the
// key as written, because that is the path the edit lands on, and the registry
// spelling is what the allowlist and the row's own sentences name.
//
// Only a wildcard row the allowlist carries is matched, which is how
// `stages.*.claude_account`, the D1161 blocks (`workflows.*.*`, `templates.*.*`)
// and the four `repos.*` members a person writes (D1173) are reachable at all.
// The registry's other wildcard rows — the models family's `providers.*.*` and
// `model_prices.*.*`, the rigor family's `layer.defaults.rigor.areas.*.*`, the
// accounts family's `claude_accounts.*.allow_data_to` and a run's own records
// (`repos.*.vertex`) — are other paths'
// keys: matching one would hand back a row this command does not write, and the
// refusal a person gets should be about the name, not a row never theirs.
func settingsWriteLookup(key string) (settings.Row, string, bool) {
	// A repository's name holds "/" and may hold ".", so it is the rest of the
	// key and not segments of it.
	if repo, ok := strings.CutPrefix(key, settingsLocalRunsRepos); ok && repo != "" && repo != "*" {
		row, found := settings.Lookup(settingsLocalRunsRepos + "*")
		row.Key = key
		return row, settingsLocalRunsRepos + "*", found
	}
	if row, found := settings.Lookup(key); found {
		return row, key, true
	}
	for _, r := range settings.Rows() {
		if !settingsGenericKeys[r.Key] {
			continue
		}
		if !settingsPatternMatch(r.Key, key) {
			continue
		}
		registry := r.Key
		r.Key = key
		return r, registry, true
	}
	return settings.Row{}, "", false
}

// settingsPatternMatch reports whether key is a spelling of the registry key
// pattern: the same number of dotted segments, equal where the pattern names
// one, and non-empty where it writes *. It answers the spelling and nothing
// else: which patterns may be matched at all is settingsWriteLookup's, and
// that is where the generic allowlist is asked.
func settingsPatternMatch(pattern, key string) bool {
	p, k := strings.Split(pattern, "."), strings.Split(key, ".")
	if len(p) != len(k) {
		return false
	}
	for i := range p {
		switch {
		case p[i] == "*":
			if k[i] == "" {
				return false
			}
		case p[i] != k[i]:
			return false
		}
	}
	return true
}

// settingsStageAccountPattern is the registry pattern every stage's account key
// is a spelling of: `stages.<stage>.claude_account` (internal/settings' row, and
// the concrete row per config.RunStages name beside it).
const settingsStageAccountPattern = "stages.*.claude_account"

// settingsStageAccountRule is what a value written to a stage's account key owes
// beyond the loader's own rule: the name must be one this project declares, and
// its allow_data_to must already cover every repository the project onboards.
//
// The loader refuses a name nothing defines (localcfg's choiceRefProblem) and
// this path re-reads the edited document through it, so a refusal here would be
// second help on a name the file would reject a moment later — what it adds is
// what the loader cannot say. The loader holds no repository: whether an account
// is admitted for a repository is decided at launch against the account's own
// allow_data_to, where the repository is known (config.AllowedClaudeAccounts),
// and a stage key that names an account covering less than the project's
// repositories is a key whose every run on the missed ones stops at the launch.
// Refusing it here is the one place the miss can be reported before it is a run
// that failed: the owner's own act is the command, and the sentence names the
// repositories to widen it with.
//
// It asks the same question the launch asks, through the same predicate: whether
// repo may choose the account is config.ClaudeAccount.AllowsData, which a run's
// own check reads (claudeAccountMembership). A name the account covers less with
// is a name whose write is refused rather than a name the file may hold.
//
// The two values valid here besides a declared account are "default"
// (config.DefaultClaudeAccount, the unsuffixed account, which every repository
// may choose) and nothing else: the account axis's non-account values
// (config.AnthropicKeyAccount and config.ProviderKeyAccount) are refused with
// the loader's own sentence for them (config.NonAccountChoiceMessage), because
// each names a credential the credentials service holds rather than any account
// of a run's. The sentence is the loader's and not this file's, and it must be:
// config.ValidClaudeAccountRef admits both (a profile may list either), so
// without this arm each fell through to the declared-account lookup below and
// was answered with a sentence prescribing `fugaro accounts add <value>`, which
// config.ValidateClaudeAccounts refuses — a remedy the owner cannot carry out.
func settingsStageAccountRule(key, value string, lc *localcfg.Config) error {
	if value == "" || !settingsPatternMatch(settingsStageAccountPattern, key) {
		return nil
	}
	stage := strings.SplitN(key, ".", 3)[1]
	if value == config.DefaultClaudeAccount {
		return nil
	}
	if msg := config.ValidClaudeAccountRef(value); msg != "" {
		return userErr("%s: %s", key, msg)
	}
	if config.AxisNonAccountValue(value) {
		return userErr("%s: %s", key, config.NonAccountChoiceMessage(value))
	}
	// A file that still holds claude_account_aliases admits its names until
	// `fugaro update` removes the block.
	target := lc.AliasTarget(value)
	if target == config.DefaultClaudeAccount {
		return nil
	}
	account, declared := lc.ClaudeAccounts[target]
	if !declared {
		// The declared names, in the order every other sentence here lists
		// them: a refusal that names only the offending value sends the owner
		// to the file to find out what they could have written instead.
		names := slices.Sorted(maps.Keys(lc.ClaudeAccounts))
		instead := "none"
		if len(names) > 0 {
			instead = strings.Join(names, ", ")
		}
		return userErr("stages.%s.claude_account: %q is not defined here (declared: %s); nothing was written",
			stage, value, instead)
	}
	missing := []string{}
	for _, repo := range slices.Sorted(maps.Keys(lc.Repos)) {
		if !account.AllowsData(repo) {
			missing = append(missing, repo)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return userErr("stages.%s.claude_account: account %s does not reach %s; name another account; nothing was written",
		stage, value, strings.Join(missing, ", "))
}

// settingsHintRow reports whether a write's hint may name row: the rows
// settingsWriteRow accepts, and the whole of them. The read's own hint names
// every registry row, which is right there — a read covers the whole registry —
// but a write covers the rows this command writes, and a hint drawn from
// anything wider sends a person from one refusal to the next. Spec §4.4 puts it
// as "never with a registry row this path refuses", and the allowlist is not
// the whole of that set: it carries blocks whole, so `agent.model` reaches a
// hint through the `agent.` prefix while the models family owns the row and
// `settings set` refuses it. A Sensitive row is refused here for a reason of
// its own — the diff a write shows would print its value — and a key with a
// varying segment is a map entry with no generic form.
//
// The refusals are settingsWriteRow's own, asked in its own order, so the two
// cannot disagree about what this path writes.
func settingsHintRow(row settings.Row) bool {
	if row.Sensitive {
		return false
	}
	if _, family := settingsFamilyCommands[row.Owner]; family {
		return false
	}
	if strings.Contains(row.Key, "*") {
		return false
	}
	if settingsDefaultLayer(row) == "" {
		return false
	}
	return settingsGenericKey(row.Key)
}

// settingsHintListKeys are the string-list keys of the accept set: the rows
// `--add` and `--remove` edit, and so the only rows a hint drawn for those two
// flags may name. The registry carries no key type, so the list stands beside
// the refusal that needs it, and TestSettingsAddHintListKeysAreTheKeysThatTakeAList
// probes every row the write path accepts and holds this table to the
// documents' own loaders: a list key added later fails there, where a stale
// table would leave the hint naming keys --add cannot edit.
var settingsHintListKeys = map[string]bool{
	"budget.allowed_models":        true, // config.Budget.AllowedModels
	"followup.trusted":             true, // config.Followup.Trusted
	"git.pr.labels":                true, // config.PRSettings.Labels
	"git.pr.reviewers":             true, // config.PRSettings.Reviewers
	"readonly_paths":               true, // config.Config.ReadonlyPaths
	"merge.rules":                  true, // config.Merge.Rules
	"escalation.merge_rules":       true, // localcfg.Escalation.MergeRules
	"layer.defaults.git.pr.labels": true, // config.LayerPR.Labels
	// A craft's skills (docs/craft-skills, D5520), in both files: the project
	// layer's list and the repository's are joined, so --add is how one skill
	// joins the other rather than replacing it.
	"agent.crafts.coder.skills":                          true, // config.Craft.Skills
	"agent.crafts.review.skills":                         true, // config.Craft.Skills
	"agent.crafts.senior-review.skills":                  true, // config.Craft.Skills
	"agent.crafts.security-review.skills":                true, // config.Craft.Skills
	"layer.defaults.agent.crafts.coder.skills":           true, // config.Craft.Skills
	"layer.defaults.agent.crafts.review.skills":          true, // config.Craft.Skills
	"layer.defaults.agent.crafts.senior-review.skills":   true, // config.Craft.Skills
	"layer.defaults.agent.crafts.security-review.skills": true, // config.Craft.Skills
	// The pause block's step list (C1 of docs/credsrv-on-exhausted/): the steps
	// a run takes when a credential is exhausted past the in-job floor, each
	// held to `halt` or `pause` (projectpolicy.Pause.OnExhausted), so a scalar
	// word is one the loader refuses and --add is the only spelling it has.
	"pause.on_exhausted": true, // projectpolicy.Pause.OnExhausted
	// The installation's verifier accounts (R1 of docs/config-ownership): a
	// list of bare addresses in the machine's own config, each held to
	// policy.ValidVerifierAccounts — so a scalar write is one the loader always
	// refuses, and --add is the only spelling this key has.
	"verifier_accounts": true, // localcfg.Config.VerifierAccounts
	// A repository's `workflows.*.needs`: the tag a run of that workflow waits
	// for, added and removed one tag at a time (config.Workflow.Needs), and R1's
	// row rather than a leaf of a block — which is what makes it the one entry
	// here whose registry key carries a `*`. The write that lands on it is
	// `--add`, and the line a refusal prints for a concrete spelling (`workflows.
	// web.needs`, W3) is that spelling: a scalar word would put one tag where the
	// file reads a list, which is the loader's own refusal and not this key's.
	"workflows.*.needs": true,
}

// settingsWriteHintRows are the registry rows a write's unknown-key refusal may
// name as its nearest: the accept set, narrowed to the list keys when list says
// the write is an --add or a --remove.
func settingsWriteHintRows(list bool) []settings.Row {
	rows := settings.Rows()
	out := make([]settings.Row, 0, len(rows))
	for _, row := range rows {
		if !settingsHintRow(row) {
			continue
		}
		if list && !settingsHintListKeys[row.Key] {
			continue
		}
		out = append(out, row)
	}
	return out
}

// settingsDefaultLayer is the target of a write that names no --layer, and it
// follows the key's merge rule (D2605) rather than only the layers the key has.
//
// A Tighten key is a ceiling — the smaller of two values wins — and a ceiling
// set in a repository's own fugaro.yaml is one the repository that holds the
// file can lower and no one else can, which is the opposite of what a ceiling
// is for: the project layer is where a project says what its repositories may
// not exceed, so a ceiling with no --layer lands there, and in this machine's
// own config when the project layer is not a layer the key may be set in. A
// ceiling the project layer may not hold at all — `agent.max_run_tokens` is a
// repository's own key — keeps the repo default, because the layers it does
// have decide and the rule above only reorders those. What the rule never does
// is invent a layer: it answers from the row's own layers or answers nothing,
// and settingsResolveTarget refuses the nothing.
//
// Every other merge rule keeps the narrowest layer the key may be set in, so an
// edit lands as close to the repository as the key allows — a Replace key
// (narrowest wins, and the repository is the narrowest of the three) therefore
// keeps the repo default it always had, and --layer still overrides this whole
// rule.
func settingsDefaultLayer(row settings.Row) string {
	if row.Merge == settings.Tighten {
		for _, l := range []string{settingsLayerProject, settingsLayerLocal} {
			if slices.Contains(row.Layers, l) {
				return l
			}
		}
	}
	for _, l := range []string{settingsLayerRepo, settingsLayerProject, settingsLayerLocal} {
		if slices.Contains(row.Layers, l) {
			return l
		}
	}
	return ""
}

// settingsSelection selects this machine's project, the way the read does: the
// checkout's fugaro.yaml names it (localcfg.Select's step 3) where nothing
// before that does, so a machine with several project configs needs no
// --project inside a checkout.
func settingsSelection() (localcfg.Selection, *localcfg.Config, error) {
	return settingsAimedSelection(settingsWriteOptions{})
}

// settingsAimedSelection is settingsSelection for the commands that can aim the
// selection themselves (--config, --project), and it is for writes: with neither
// flag, a project the environment, the saved default or being the only one
// selected is refused in another project's checkout. Reads use
// settingsReadSelection.
func settingsAimedSelection(o settingsWriteOptions) (localcfg.Selection, *localcfg.Config, error) {
	sel, lc, err := settingsReadSelection(o)
	if err != nil || o.config != "" || o.project != "" {
		return sel, lc, err
	}
	said := sel.From
	switch sel.From {
	case "default project":
		said = "the saved default"
	case "only project config":
		said = "the only project config"
	case "FUGARO_PROJECT", "FUGARO_CONFIG":
	default:
		return sel, lc, nil
	}
	// An unreadable fugaro.yaml names no project: carry on.
	co, cerr := resolveCheckout(context.Background(), "")
	if cerr != nil || co == nil || co.Project == "" || co.Project == lc.Name {
		return sel, lc, nil
	}
	// The name is the checkout's own text, and it is printed in a command.
	if !config.ProjectNameRE.MatchString(co.Project) {
		return sel, nil, userErr("this checkout's fugaro.yaml names project %q, which is not a project name", co.Project)
	}
	if sel.From == "only project config" {
		said += " is"
	} else {
		said += " says"
	}
	// Some writes take no --project, and a project with no config cannot be exported.
	fix := "leave the checkout, or run fugaro setup --config-only here"
	if _, _, err := localcfg.LoadProject(os.Getenv, co.Project); err == nil {
		fix = "export FUGARO_PROJECT=" + co.Project + ", or leave the checkout"
	}
	return sel, nil, userErr("this checkout belongs to project %s; %s %s: %s", co.Project, said, lc.Name, fix)
}

// settingsReadSelection is the selection without settingsAimedSelection's
// refusal, for what writes nothing. The families that call settingsSelection
// (models, accounts) take neither flag, and where several project configs leave
// the choice open, it too reads the checkout (selectSettingsProject).
func settingsReadSelection(o settingsWriteOptions) (localcfg.Selection, *localcfg.Config, error) {
	in := localcfg.SelectInput{
		Config:     o.config,
		Project:    o.project,
		EnvProject: os.Getenv("FUGARO_PROJECT"),
		EnvConfig:  os.Getenv("FUGARO_CONFIG"),
		Getenv:     os.Getenv,
		Terminal:   processTerminal(),
	}
	sel, lc, err := selectSettingsProject(context.Background(), in)
	if err != nil {
		return sel, nil, userErr("%w", err)
	}
	if lc == nil || lc.Name == "" {
		return sel, lc, userErr("no project is selected: set $FUGARO_PROJECT or $FUGARO_CONFIG, or run fugaro setup")
	}
	return sel, lc, nil
}

// selectSettingsProject is localcfg.Select, and, where several project configs
// leave the choice open, Select again with the checkout the command runs in:
// its fugaro.yaml names its project (step 3), which is what the refusal
// "several project configs and nothing selects one" tells a person to do. The
// checkout is not asked first, so a checkout of another project still resolves
// to the machine's only project config as these commands always did.
func selectSettingsProject(ctx context.Context, in localcfg.SelectInput) (localcfg.Selection, *localcfg.Config, error) {
	sel, lc, err := localcfg.Select(in)
	var se *localcfg.SelectError
	if err == nil || !errors.As(err, &se) || len(se.Projects) < 2 {
		return sel, lc, err
	}
	co, cerr := resolveCheckout(ctx, "")
	if cerr != nil || co == nil {
		return sel, lc, err
	}
	in.Checkout = co
	in.Origin = func() (string, string) { return checkoutOriginAt("") }
	return localcfg.Select(in)
}

// settingsLayerDefaultsBlocks are the layer file's `defaults:` blocks, by the
// name a key's own spelling uses for them (config.LayerDefaults' yaml tags).
// The layer file may set a repository key only inside one of them, so the
// short spelling a person types — `agent.max_budget_usd`, `rigor.floor` — is
// one segment shorter than the path it lands on.
var settingsLayerDefaultsBlocks = []string{"agent", "git", "planning", "rigor"}

// settingsLayerKeyPath is where a key lands in the project layer file, from the
// spelling the command was given (D2606). The long spelling (`layer.` prefixed)
// already names the file's own path, and so does a key the file keeps at its
// top level (governance.*, security.patterns, the templates a family writes);
// the short spelling of a repository key names the block its key lives in
// without saying so, and is mapped into `defaults` here — in the ONE resolver,
// so `agent.x --layer project` and `layer.defaults.agent.x --layer project`
// land the same bytes and a reader of the layer file finds one spelling of the
// key rather than two.
//
// The table is a literal and the sweep test (TestSettingsRowsNeverWriteWhere
// TheLayerRefusesAtReread) is what keeps it complete: a registry row whose key
// belongs in a block the table does not name is written at the file's top
// level, which ParseProjectRepos refuses at re-read, and that test fails.
func settingsLayerKeyPath(key string) []string {
	path := strings.Split(strings.TrimPrefix(key, "layer."), ".")
	if strings.HasPrefix(key, "layer.") || !slices.Contains(settingsLayerDefaultsBlocks, path[0]) {
		return path
	}
	return append([]string{"defaults"}, path...)
}

// settingsResolveTarget turns a key and a layer into the file to edit.
func settingsResolveTarget(ctx context.Context, row settings.Row, o settingsWriteOptions, lc *localcfg.Config, sel localcfg.Selection) (settingsTarget, error) {
	layer := o.layer
	if layer == "" {
		layer = settingsDefaultLayer(row)
	}
	if !slices.Contains(settingsWriteLayers, layer) {
		return settingsTarget{}, userErr("--layer %s: a write lands in one of %s (default is never a target)", layer, strings.Join(settingsWriteLayers, ", "))
	}
	if !slices.Contains(row.Layers, layer) {
		return settingsTarget{}, userErr("%s may not be set at --layer %s: it may be set in %s", row.Key, layer, strings.Join(row.Layers, ", "))
	}
	switch layer {
	case settingsLayerLocal:
		if o.repo != "" {
			return settingsTarget{}, userErr("--repo names a repository, so it goes with --layer repo")
		}
		keyPath := strings.Split(row.Key, ".")
		if repo, ok := strings.CutPrefix(row.Key, settingsLocalRunsRepos); ok {
			keyPath = []string{"local_runs", "repos", repo}
		}
		return settingsTarget{layer: layer, kind: settingsDocLocal, path: sel.Path, keyPath: keyPath, project: lc.Name}, nil
	case settingsLayerProject:
		if o.repo != "" {
			return settingsTarget{}, userErr("--repo names a repository, so it goes with --layer repo")
		}
		path, err := localcfg.ReposFile(os.Getenv, lc.Name)
		if err != nil {
			return settingsTarget{}, userErr("%v", err)
		}
		if _, err := os.Stat(path); err != nil {
			return settingsTarget{}, projectLayerWriteRefusal(ctx, lc, path)
		}
		// The minimal file `fugaro update` leaves is the landing pad a
		// project-layer write needs, not the owner's document (init_layer_stage.go's
		// writeShell). With a layer published it is the file update seeds over,
		// so an edit here would land in a file nothing reads, which the next
		// update refuses for differing from the published layer: it is refused
		// as the absent file it is. With
		// nothing published it IS the file to edit — that is what it was
		// written for — and a published side that could not be read is not a
		// published one, so an unreachable bucket refuses nothing here.
		//
		// A shell that records the generation published now is not that
		// placeholder but the owner's document cut to the anchors: update
		// publishes it rather than seeding over it, so the edit lands in the
		// file that publishes.
		if data, rerr := os.ReadFile(path); rerr == nil && layerSeedsOver(ctx, lc, data) {
			return settingsTarget{}, projectLayerWriteRefusal(ctx, lc, path)
		}
		return settingsTarget{
			layer:   layer,
			kind:    settingsDocLayer,
			path:    path,
			keyPath: settingsLayerKeyPath(row.Key),
			anchor:  config.ReposAnchor{Project: lc.Name, GCPProject: lc.GCPProject},
			project: lc.Name,
		}, nil
	default:
		path, err := settingsRepoFile(ctx, o.repoPath, o.repo, lc.Name)
		if err != nil {
			return settingsTarget{}, err
		}
		return settingsTarget{layer: layer, kind: settingsDocRepo, path: path, keyPath: strings.Split(row.Key, "."), project: lc.Name}, nil
	}
}

// projectLayerWriteRefusal is what a write into this machine's project layer
// file says when the file is not there: the one command that creates it, and
// whether there is a published layer to seed it from. `fugaro update` creates
// the file either way — from the published object when the project has one, and
// as the minimal three-anchor file when it has published none (the layer
// stage's writeShell) — so the sentence names it in both states rather than
// promising a seed a project with no layer cannot give. The read is best
// effort: a bucket that cannot be read leaves the seed sentence, which is the
// one true of the common state.
func projectLayerWriteRefusal(ctx context.Context, lc *localcfg.Config, path string) error {
	if _, published, known := layerPublished(ctx, lc); known && !published {
		return userErr("no local project layer file at %s and this project has published no layer: fugaro update seeds a minimal one; nothing was written", path)
	}
	return userErr("no local project layer file at %s: fugaro update seeds it from the published layer; nothing was written", path)
}

// layerPublished reports whether the project has a published layer and the
// generation published now, and whether that could be read at all. The two are
// told apart because the callers ask different questions of the answer: the
// refusal above keeps the seed sentence for a read that failed, which is the
// one true of the common state, while the shell check carries on (unknown is
// not published).
func layerPublished(ctx context.Context, lc *localcfg.Config) (gen int64, published, known bool) {
	_, gen, exists, err := layerPublishedRead(ctx, lc, recordReadURL(lc))
	return gen, exists, err == nil
}

// layerSeedsOver reports whether the next apply would replace data, a layer
// file of the anchors alone, with the published layer.
func layerSeedsOver(ctx context.Context, lc *localcfg.Config, data []byte) bool {
	if !isLayerShell(lc, data) {
		return false
	}
	gen, published, known := layerPublished(ctx, lc)
	return known && published && !layerShellFromPublished(lc, data, true, gen)
}

// settingsRepoFile is the fugaro.yaml a `--layer repo` write lands in: the
// checkout --repo named when it named one by path (repoPath — the reduction to
// owner/name loses which clone that was, and a machine may remember several of
// one repository), else the current directory's checkout when no --repo names
// one, else the checkout this machine remembers for that repository.
func settingsRepoFile(ctx context.Context, repoPath, repo, project string) (string, error) {
	if repoPath != "" {
		return filepath.Join(repoPath, "fugaro.yaml"), nil
	}
	if repo == "" {
		root, err := gitRead(ctx, ".", "rev-parse", "--show-toplevel")
		if err != nil {
			return "", userErr("--layer repo without --repo uses the checkout in the current directory, and this directory is not one: pass --repo owner/name, or run it from a checkout")
		}
		return filepath.Join(root, "fugaro.yaml"), nil
	}
	if !settingsRepoRE.MatchString(repo) {
		return "", userErr("--repo %s: a repository is owner/name", repo)
	}
	checkouts, err := localcfg.LoadCheckouts(os.Getenv)
	if err != nil {
		return "", userErr("reading this machine's remembered checkouts: %v", err)
	}
	for _, c := range checkouts.ProjectCheckouts(project) {
		if c.Repo != repo || len(c.Paths) == 0 {
			continue
		}
		return filepath.Join(c.Paths[len(c.Paths)-1].Path, "fugaro.yaml"), nil
	}
	return "", userErr("no checkout of %s is remembered on this machine: clone it, or run this from its checkout", repo)
}

// settingsReadDocument reads the file a write would edit, refusing an absent
// one with a message that names what to do rather than creating it: a
// fugaro.yaml or a layer file written from nothing would lack the anchors its
// own loader requires.
//
// It reads a checkout's files through config.ReadRegular, the one reader of
// them (readFugaroYAML and readReposFile use it too), so a symlink, a FIFO or
// an oversized file is refused rather than written through; the local project
// config stays on os.ReadFile, which is how every other reader of it in this
// package reads the person's own file, symlinked dotfile and all. A
// repository's fugaro.yaml is additionally held to the selected project:
// `--layer repo` writes the selected project's own repository, and a checkout
// of another project's repository is a file this command has no business
// editing.
func settingsReadDocument(t settingsTarget) ([]byte, error) {
	var data []byte
	var err error
	if t.kind == settingsDocLocal {
		data, err = localcfg.ReadConfigFile(t.path)
	} else {
		data, err = config.ReadRegular(t.path, config.ReposMaxBytes)
	}
	if err != nil {
		return nil, userErr("reading %s: %v", t.path, err)
	}
	if t.kind == settingsDocRepo {
		cfg, ps := config.Parse(data)
		if len(ps) > 0 {
			return nil, userErr("%s: %s", t.path, ps[0].String())
		}
		if cfg.Project != t.project {
			return nil, userErr("%s is anchored to project %s, and %s is the selected project: --layer repo writes the selected project's own repository, so nothing was written",
				t.path, cfg.Project, t.project)
		}
	}
	return data, nil
}

// settingsReparse holds the edited bytes against the document's own strict
// loader: a value the loader refuses is refused here, with the loader's message
// (spec §4.2 step 3).
func settingsReparse(t settingsTarget, data []byte) error {
	switch t.kind {
	case settingsDocLocal:
		if _, err := localcfg.Parse(data); err != nil {
			return userErr("%s would not read back after the edit: %v", t.path, err)
		}
	case settingsDocLayer:
		if _, ps := config.ParseProjectRepos(data, t.anchor); len(ps) > 0 {
			return userErr("%s would not read back after the edit: %s", t.path, ps[0].String())
		}
	case settingsDocRepo:
		if _, ps := config.Parse(data); len(ps) > 0 {
			return userErr("%s would not read back after the edit: %s", t.path, ps[0].String())
		}
	}
	return nil
}

// settingsNodeIn is the decoded node a document holds at path, nil when it
// holds none.
func settingsNodeIn(data []byte, path []string) any {
	var tree map[string]any
	if yaml.Unmarshal(data, &tree) != nil {
		return nil
	}
	var cur any = tree
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		if cur, ok = m[p]; !ok {
			return nil
		}
	}
	return cur
}

// settingsValueIn is the value a document currently holds at path, "" when it
// holds none: what the widening check compares a new value against.
func settingsValueIn(data []byte, path []string) string {
	cur := settingsNodeIn(data, path)
	switch v := cur.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case time.Time:
		// A value the file spells as a date (`secret_expires.bitbucket-token:
		// 2026-12-01`) is a plain scalar to this program's own writer and a
		// timestamp to the YAML reader, so a dry run without this case answers
		// "2026-12-01 00:00:00 +0000 UTC" for a value the file holds as one
		// date. The date is what the file says, and a value carrying a clock
		// time keeps it: both are the bytes the document holds, whichever the
		// write path is asking about.
		if v.Hour() == 0 && v.Minute() == 0 && v.Second() == 0 && v.Nanosecond() == 0 {
			return v.Format(localcfg.SecretExpiryLayout)
		}
		return v.Format(time.RFC3339)
	case []any:
		// A sequence is the model list, and it is rendered the one way the
		// widening check reads a list — comma-separated members, which is what
		// settingsListSubset splits on. fmt.Sprint's "[a b]" is a form no
		// parser here reads: a comparison against it would call every member
		// absent and so call every write a widening.
		items := make([]string, 0, len(v))
		for _, item := range v {
			items = append(items, fmt.Sprint(item))
		}
		return strings.Join(items, ",")
	default:
		return fmt.Sprint(v)
	}
}

// settingsListGoneOrEmpty reports whether the node at path is now a sequence
// with no items, or is gone: the two shapes the loader tells from a written
// list, and the two an edit that removes the last item can leave behind. The
// caller checks it only when the edit changed the document, so a key that was
// never there and stayed away is not mistaken for an emptied list.
func settingsListGoneOrEmpty(data []byte, path []string) bool {
	var tree map[string]any
	if yaml.Unmarshal(data, &tree) != nil {
		return false
	}
	var cur any = tree
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur, ok = m[p]
		if !ok {
			return true
		}
	}
	if cur == nil {
		// The key stands with nothing after it, which is what the signature
		// writes for a sequence it emptied.
		return true
	}
	s, ok := cur.([]any)
	return ok && len(s) == 0
}

// settingsEntryKind is the shape of a block --add-entry and --remove-entry
// write: a map, whose members no registry leaf names, or an object list, whose
// entries are mappings.
type settingsEntryKind int

const (
	settingsEntryMap settingsEntryKind = iota
	settingsEntryList
)

// settingsEntryBlock is one row of the table D1163 leaves to this task: how an
// entry of that block is addressed, and whether growing it crosses the boundary
// D846 guards.
type settingsEntryBlock struct {
	kind settingsEntryKind
	// keyField is the field an object-list entry is addressed by (D1163). It is
	// empty for a block whose entries carry no name this pair can address, and
	// that block is refused rather than addressed by position: a position is a
	// fact about the file's own order and not the person's intent.
	keyField string
	// widens says an entry added here hands a run something it did not reach
	// before. A workflow's secrets are mounted into the job's environment, so
	// adding one is the widening D1165 classifies as the typed write.
	widens bool
	// widensWhy is the sentence the fence prints for an entry added to such a
	// block: what this entry hands over, in the block's own words. It lives
	// beside the flag rather than at the refusal because a block that widens at
	// all widens for one reason, and a sentence written at the refusal would be
	// a second place that reason is stated — the shape a row's TypedWhy already
	// has.
	widensWhy string
}

// settingsEntryBlocks is that table, keyed by the registry's own spelling of
// the block. The registry carries no shape, so the table stands beside the
// writes that read it, and it is deliberately short: it is the blocks of the two
// documents this path writes — a repository's fugaro.yaml and the project
// layer file — whose entries can be addressed at all.
//
// A cache entry's key field is `key` (D1163, spec §2.2), and its value is a
// list of files rather than a scalar — so the keyed lookup this pair writes
// through, which compares the key field's own text, could never find one of
// them, and the row carries no key field. That is a deviation from D1163 and
// from spec §2.2's list, which both name the block as one the pair reaches: an
// entry of it is refused with a sentence naming what D1163 decides and why
// this pair cannot write by it. Addressing one by position is what D1163
// refuses, so nothing else is left.
var settingsEntryBlocks = map[string]settingsEntryBlock{
	"workflows.*.commands.rerun_failed": {kind: settingsEntryMap},
	"workflows.*.secrets": {
		kind: settingsEntryList, keyField: "name", widens: true,
		widensWhy: "this hands a run a credential it did not reach before: a workflow's secret is mounted into the job's environment",
	},
	"workflows.*.cache": {kind: settingsEntryList},
	// The project layer's blocks (G4, D1175, spec §3.6): `defaults.*`'s three,
	// its `ab` and the template blocks a repository's own file has too. Their
	// leaves are the rows the registry holds one at a time
	// (`layer.defaults.agent.model`, `layer.ab.rate`,
	// `layer.templates.*.commands.rerun_failed.command`), so the block a person
	// writes an entry of is a row settingsWriteLookup does not find and
	// settingsEntryRow builds from them — which is why the block's layers
	// are the leaves' own and not a second answer here.
	"layer.defaults.agent":                    {kind: settingsEntryMap},
	"layer.defaults.git":                      {kind: settingsEntryMap},
	"layer.defaults.rigor":                    {kind: settingsEntryMap},
	"layer.ab":                                {kind: settingsEntryMap},
	"layer.templates.*.commands.rerun_failed": {kind: settingsEntryMap},
	// The layer's cache is a repository's cache one word deeper, and its entry
	// has no key field for the same reason (D1163, spec §2.2): the field that
	// names a cache entry holds a list of files, so the keyed lookup this pair
	// writes through could never find one. It is in the table so the refusal a
	// person gets is that sentence rather than "takes no entry".
	"layer.templates.*.cache": {kind: settingsEntryList},
	// A template's workflow secrets (R10 of docs/project-wide-repo-keys): the
	// same block a repository's file carries, one word deeper, addressed by the
	// same `name` field (B0 gives a template's `secrets` the repository file's
	// shape and checks). An entry added here hands every run that takes the
	// template a credential it did not reach before, so the block widens exactly
	// as a repository's own `workflows.*.secrets` does.
	"layer.templates.*.secrets": {
		kind: settingsEntryList, keyField: "name", widens: true,
		widensWhy: "this hands every run that takes the template a credential it did not reach before: a template's secret is mounted into the job's environment",
	},
	// The orchestrator's decision-model map (R1 of docs/config-ownership): a
	// class's model is one member of a map, which is the shape --add-entry
	// writes (D1162) and the reason the row is the generic path's rather than a
	// family's — there is no per-class key for a scalar write to land on, so the
	// entry is the only spelling the block has. It is the second block of the
	// local config the entry pair reaches (a repository's and the layer's are
	// the others), and policy.ValidOrchestrator is what decides whether the
	// class and the model are ones the daemon reads, exactly as it does for a
	// block written by hand.
	//
	// It is marked widening (D1165): the block is a ceiling (registry.go's row
	// for it, D1239, D1234), and which way an entry moves a class is not a fact
	// this comparison can read — the class's floor is what a model is measured
	// against, and a member's own floor is no value the write holds, so an entry
	// nobody can prove tightens is typed, D846's asymmetry's own safe half.
	"orchestrator.decision_model_per_class": {
		kind: settingsEntryMap, widens: true,
		widensWhy: "this changes which model a decision class runs on: the block is a ceiling, a class the map does not carry is at its floor, and an entry nobody can prove keeps that class at or above its floor takes the owner's own hand",
	},
	// The declared mobile allowlist (docs/mobile-auth, D231, D2603): an object
	// list whose entries the `uid` field names, so --add-entry is the spelling
	// that grows it — and one that widens, because an entry admits a phone to
	// the project's runs: the device node the rules read is seeded from the
	// declaration, so growing the list widens who may drive them. The registry
	// carries the three `mobile_allow.*` leaf rows and no row for the block, so
	// the row an entry write is about is built from them (settingsEntryRow) and
	// it is the allowlist's naming the block that admits it (W3) — the widening
	// D1165 classifies is recorded here so that the guard is in place before the
	// writer is, and not after it (R1 of docs/config-ownership).
	"mobile_allow": {
		kind: settingsEntryList, keyField: "uid", widens: true,
		widensWhy: "this admits a phone to the project's runs: an entry that names a uid seeds the device node the rules read, so growing the list widens who may drive them",
	},
}

// settingsEntryBlockOrder is the table's own order, and the lookup walks it
// rather than the map: two patterns that matched one key would otherwise make
// the block whichever row the map happened to yield first, and a table read at
// random is not a table.
var settingsEntryBlockOrder = []string{
	"workflows.*.commands.rerun_failed",
	"workflows.*.secrets",
	"workflows.*.cache",
	"layer.defaults.agent",
	"layer.defaults.git",
	"layer.defaults.rigor",
	"layer.ab",
	"layer.templates.*.commands.rerun_failed",
	"layer.templates.*.cache",
	"layer.templates.*.secrets",
	"orchestrator.decision_model_per_class",
	"mobile_allow",
}

// settingsEntryBlockOf is the block a key names, matched the way
// settingsWriteLookup matches the registry's rows: the block's own pattern
// against the key as the command line spelled it, so `workflows.web.secrets`
// reaches the `workflows.*.secrets` row.
func settingsEntryBlockOf(key string) (settingsEntryBlock, bool) {
	_, block, ok := settingsEntryBlockPattern(key)
	return block, ok
}

// settingsBlockSpelledByLeaves reports whether the registry states a block's
// members one by one and holds no row for the block itself: `layer.ab` is the
// pattern and `layer.ab.rate` the row, which is what makes a write of the block
// a row built from its leaves (settingsEntryRow) rather than one the registry
// answers (D1175). A block the registry holds as a row — `workflows.*.secrets`,
// `orchestrator.decision_model_per_class` — is not one: its own row is what the
// write is refused against.
func settingsBlockSpelledByLeaves(pattern string) bool {
	found := false
	for _, r := range settings.Rows() {
		if r.Key == pattern {
			return false
		}
		if strings.HasPrefix(r.Key, pattern+".") {
			found = true
		}
	}
	return found
}

// settingsEntryBlockPattern is settingsEntryBlockOf's own walk, answering the
// pattern it matched beside the block: the pattern is the spelling the registry
// rows for the block's members are keyed under, and the project layer's blocks
// are told from a repository's by it.
func settingsEntryBlockPattern(key string) (string, settingsEntryBlock, bool) {
	for _, pattern := range settingsEntryBlockOrder {
		if settingsPatternMatch(pattern, key) {
			return pattern, settingsEntryBlocks[pattern], true
		}
	}
	return "", settingsEntryBlock{}, false
}

// settingsEntryRow is the row an entry write names.
//
// For a repository's blocks it is settingsWriteRow and nothing else: the
// registry holds the block itself (`workflows.*.secrets`,
// `workflows.*.cache`) and the refusals are the ones every write meets.
//
// The blocks the registry spells by their leaves are the exception D1175 writes
// down, and the project layer's are the ones it names. The registry states
// their members leaf by leaf — `layer.ab.rate`,
// `layer.templates.*.commands.rerun_failed.command` — and holds no row for the
// block a person names, because a block is a shape and not a key. So the row is
// built from the leaves here and handed to the same refusals as any other
// (settingsRefuseRow), which is what keeps one answer to what the generic path
// writes. `mobile_allow` is the second such block and not a layer's (W3): the
// registry's three rows for it carry a `*` (`mobile_allow.*.uid`), which is a
// shape and not a key a write lands on, so it is the block the entry pair names
// that the leaves spell. Two things about the built row are decided rather than
// derived:
//
//   - the layers are the leaves' own (D1161's rule: the row supplies the layer,
//     and the leaves are the only rows there are), so a session outside the
//     installation, where the project layer is not writable, is refused by
//     settingsResolveTarget in its own words rather than here;
//   - the owner is the generic writer's. The leaves name a family — `models`
//     for the ab block — and that column's rename to the command that owns the
//     key is D1178's task (G12): until it lands, a leaf's spelling is refused
//     by the family refusal before the allowlist is reached, while the block's
//     spelling is one only this path writes at all. The block is listed in
//     settingsGenericKeys, so nothing is written here that list does not carry.
//     The divergence this leaves is deliberate: an entry may name a member
//     whose leaf spelling the family refusal turns away
//     (`layer.defaults.agent --add-entry model=X` beside
//     `layer.defaults.agent.model X`), because D1175 hands these blocks to this
//     path whole — the plan's own red step is an `ab` entry landing, and every
//     ab member is a `models` row — and the owner column is a name G12 renames,
//     which is where the two spellings converge. What the entry does not skip
//     is the classification: the write is fenced as the leaf key it wrote
//     (settingsEntryLeafKey, D1165).
//
// A leaf marked Sensitive, or leaves that disagree about their layers, refuse
// the block: the first because the entry's value would be printed in the diff
// this command shows (spec §2.3), the second because this Fugaro would not know
// which file to write.
func settingsEntryRow(key string) (settings.Row, error) {
	pattern, _, ok := settingsEntryBlockPattern(key)
	if !ok || !settingsBlockSpelledByLeaves(pattern) {
		return settingsWriteRow(key)
	}
	// The owner column is the registry's own default, the words every generic
	// row carries (internal/settings/registry.go: the rows a family does not
	// claim are "settings set"). It is what settingsFamilyCommands reads, and
	// the block belongs to no family's command: see the second point above.
	row := settings.Row{Key: key, Merge: settings.Replace, Owner: "settings set"}
	for _, r := range settings.Rows() {
		if !strings.HasPrefix(r.Key, pattern+".") {
			continue
		}
		if row.Layers == nil {
			row.Layers, row.Sensitive = slices.Clone(r.Layers), r.Sensitive
			continue
		}
		if !slices.Equal(row.Layers, r.Layers) {
			return settings.Row{}, userErr("%s: the registry's rows for its members disagree about the layers they are set at (%s against %s), so this Fugaro has no one layer to write the block in",
				key, strings.Join(row.Layers, ", "), strings.Join(r.Layers, ", "))
		}
		row.Sensitive = row.Sensitive || r.Sensitive
	}
	if len(row.Layers) == 0 {
		return settings.Row{}, userErr("%s: no row of the settings registry names a member of it, so this Fugaro has no layer to write the block in", key)
	}
	return settingsRefuseRow(key, pattern, row, false)
}

// settingsEntryAddr is the entry an entry write is about, in the old bytes and
// in the new ones alike: the block's path, the field the entry is addressed by
// — empty for a map, whose entry is the one member the write names — and that
// field's value.
type settingsEntryAddr struct {
	path     []string
	keyField string
	keyValue string
}

// settingsEntryIn renders the entry an address names as the entry's own
// members, one `field=value` pair each, sorted by field, and "" when the
// document holds no such entry. It is where an entry write's old and new values
// are read: the entry is what the edit is about and the block around it is not,
// and a value read at the block would print a whole sequence as the change. The
// rendering is for a person and for a window — nothing here compares it, so
// members that are not scalars are printed the way fmt.Sprint prints them.
func settingsEntryIn(data []byte, addr settingsEntryAddr) string {
	var tree map[string]any
	if yaml.Unmarshal(data, &tree) != nil {
		return ""
	}
	var cur any = tree
	for _, p := range addr.path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[p]
		if !ok {
			return ""
		}
	}
	if addr.keyField == "" {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		v, ok := m[addr.keyValue]
		if !ok {
			return ""
		}
		return addr.keyValue + "=" + fmt.Sprint(v)
	}
	items, ok := cur.([]any)
	if !ok {
		return ""
	}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok || fmt.Sprint(m[addr.keyField]) != addr.keyValue {
			continue
		}
		fields := make([]string, 0, len(m))
		for field := range m {
			fields = append(fields, field)
		}
		slices.Sort(fields)
		pairs := make([]string, 0, len(fields))
		for _, field := range fields {
			pairs = append(pairs, field+"="+fmt.Sprint(m[field]))
		}
		return strings.Join(pairs, ", ")
	}
	return ""
}

// settingsEntryWrite is one entry edit: the bytes it built, the address the
// entry has in them — so the caller reads the entry's own value from each side
// of the edit — and what the dry run's document says about the entry (D1164):
// the operation that wrote it, the field it is addressed by, that field's
// value, and the members the entry carries beside it.
type settingsEntryWrite struct {
	data        []byte
	addr        settingsEntryAddr
	operation   string
	entryKey    string
	entryValue  string
	entryFields map[string]string
}

// settingsEntryAdd applies one --add-entry: the fields the flags carried, on the
// block the row names (D1162). One entry per invocation (D1167) — a map's entry
// is one member, and an object list's is one mapping, addressed by its key field
// and created when the sequence does not hold it yet — and the entry is
// classified afterwards exactly as a scalar write is, by the shared write path.
func settingsEntryAdd(old []byte, keyPath []string, block settingsEntryBlock, pairs []string) (settingsEntryWrite, error) {
	fields := make([][2]string, 0, len(pairs))
	named := map[string]int{}
	for _, pair := range pairs {
		field, value, ok := strings.Cut(pair, "=")
		if !ok || field == "" {
			return settingsEntryWrite{}, userErr("--add-entry %s: an entry is written as field=value", pair)
		}
		fields = append(fields, [2]string{field, value})
		named[field]++
	}
	if block.kind == settingsEntryMap {
		if len(fields) != 1 {
			return settingsEntryWrite{}, userErr("--add-entry carries one entry, and a map's entry is one member: name one field=value per command")
		}
		data, err := yamledit.SetScalar(old, append(slices.Clone(keyPath), fields[0][0]), fields[0][1])
		if err != nil {
			return settingsEntryWrite{}, err
		}
		return settingsEntryWrite{
			data:       data,
			addr:       settingsEntryAddr{path: keyPath, keyValue: fields[0][0]},
			operation:  "add-entry",
			entryKey:   fields[0][0],
			entryValue: fields[0][1],
		}, nil
	}
	switch {
	case named[block.keyField] == 0:
		return settingsEntryWrite{}, userErr("--add-entry carries one entry, and an entry of this block is one the %s field names: name one %s=value", block.keyField, block.keyField)
	case named[block.keyField] > 1:
		return settingsEntryWrite{}, userErr("--add-entry carries one entry: %s is the field that names it, and two of them are two entries", block.keyField)
	}
	members := make(map[string]string, len(fields))
	keyValue := ""
	for _, field := range fields {
		if field[0] == block.keyField {
			keyValue = field[1]
			continue
		}
		if named[field[0]] > 1 {
			// Two occurrences of one member are two answers to one question,
			// and a map of them would write the second and drop the first
			// without saying so.
			return settingsEntryWrite{}, userErr("--add-entry names %s twice, and one entry carries one %s: name it once", field[0], field[0])
		}
		members[field[0]] = field[1]
	}
	if len(members) == 0 {
		// The upsert writes the members it is handed and nothing else, so an
		// entry carrying none of them would leave the document as it was and
		// the write would report that the file already reads what was asked
		// for — of an entry the file may not hold at all.
		return settingsEntryWrite{}, userErr("--add-entry takes the entry's own members beside the field that names it: name one field=value besides %s", block.keyField)
	}
	data, err := yamledit.UpsertSeqItemByKey(old, keyPath, block.keyField, keyValue, members)
	if err != nil {
		return settingsEntryWrite{}, err
	}
	return settingsEntryWrite{
		data:        data,
		addr:        settingsEntryAddr{path: keyPath, keyField: block.keyField, keyValue: keyValue},
		operation:   "add-entry",
		entryKey:    block.keyField,
		entryValue:  keyValue,
		entryFields: members,
	}, nil
}

// settingsEntryRemove applies one --remove-entry: the entry the value addresses
// leaves the block, whatever else it carried. A map's entry is the member that
// value names, and an object list's is the one entry whose key field carries it
// — the first of them when the file holds the name twice, which is the editor's
// own rule and one entry per invocation (D1167).
func settingsEntryRemove(old []byte, keyPath []string, block settingsEntryBlock, value string) (settingsEntryWrite, error) {
	if block.kind == settingsEntryMap {
		data, err := yamledit.RemoveKey(old, append(slices.Clone(keyPath), value))
		if err != nil {
			return settingsEntryWrite{}, err
		}
		return settingsEntryWrite{
			data:      data,
			addr:      settingsEntryAddr{path: keyPath, keyValue: value},
			operation: "remove-entry",
			entryKey:  value,
		}, nil
	}
	data, err := yamledit.RemoveSeqItemByKey(old, keyPath, block.keyField, value)
	if err != nil {
		return settingsEntryWrite{}, err
	}
	return settingsEntryWrite{
		data:       data,
		addr:       settingsEntryAddr{path: keyPath, keyField: block.keyField, keyValue: value},
		operation:  "remove-entry",
		entryKey:   block.keyField,
		entryValue: value,
	}, nil
}

// settingsEntryLeafKey is the key an entry write into one of the project
// layer's blocks really writes, "" for every other write.
//
// The registry holds a row for each member of those blocks and none for the
// block a person names (`layer.ab.rate` is a row, `layer.ab` is not), so a map
// entry — one member of the block — is a write of that member's own key, and
// the key a run reads is the member's. D1165's "an entry write is classified
// ... exactly as a scalar write is" cannot mean a different answer for the same
// key, and the ceiling fence is one of the checks it names: the two spellings
// of one edit answer the widening question alike, which is what the dry run's
// `widening` (D1106) and the gate's typed rule (settingsOwnerOnlyRule, D1026)
// read.
//
// The other two shapes keep the block as what classifies them, for the reason
// D1165 gives them the block: a repository's entry is classified by the block
// itself, and an object list's entry is a mapping rather than one member, so
// no single key of it is the setting the write moves.
func settingsEntryLeafKey(key string, block settingsEntryBlock, entry *settingsEntryWrite) string {
	if entry == nil || block.kind != settingsEntryMap || !strings.HasPrefix(key, "layer.") {
		return ""
	}
	return key + "." + entry.entryKey
}

// settingsCeilingAgentKeys are the agent block's own caps. D846's prefix test
// reaches budget.* and governance.*, and these two are ceilings of the same
// kind under a third name: agent.max_budget_usd is one stage's spend cap and
// agent.max_run_tokens a whole run's token cap, so raising either crosses the
// boundary the widening fence guards exactly as raising budget.per_run_usd
// does.
var settingsCeilingAgentKeys = []string{"agent.max_budget_usd", "agent.max_run_tokens"}

// settingsCeilingKey is the test D846 names: budget.* and governance.* are the
// keys whose loosening crosses the boundary that fence guards, the
// agent block's caps are the same boundary under their own names, and the
// orchestrator daemon's guardrails are that boundary again (D1239, O4): they
// bound how much work a project's orchestrator sets going at once, which
// docs/config-management/spec.md §4.1 rule 6 refuses in the words of its own
// body — "a command that would raise a cap is refused, whichever command it is"
// — and a class of judgement moved down the tier order is the same authority
// spent differently.
//
// The block is the one family here whose layers do not combine by the
// tighter-wins rule. The machine's own block REPLACES the published one
// wholesale when it states any key of it (localcfg.OrchestratorEffective), so a
// file that starts stating a rate raises what every run of the project gets
// whatever the node is pinned at, and the ceiling a write is measured against is
// the block a run gets today (orchestratorEffectiveValues) rather than a clamp
// a layer above applies.
//
// The project layer's own block is the same setting under the `layer.` prefix
// (SD14), so `layer.governance.review_ratio` is typed exactly as
// `governance.review_ratio` is, and the layer's `defaults.` block is that
// setting one word deeper: `layer.defaults.agent.max_budget_usd` is the cap
// every repository the layer templates runs with. All of them are the same
// fact — the file it would edit decides the ceiling of every run the project's
// branches start — which is what D846 guards.
func settingsCeilingKey(key string) bool {
	key = strings.TrimPrefix(key, "layer.")
	if settingsLocalRunsModeKey(key) || orchestratorPolicyKey(key) {
		return true
	}
	if strings.HasPrefix(key, "budget.") || strings.HasPrefix(key, "governance.") || strings.HasPrefix(key, "orchestrator.") {
		return true
	}
	return slices.Contains(settingsCeilingAgentKeys, strings.TrimPrefix(key, "defaults."))
}

// settingsTrue is the value a followup key is turned on with: a YAML boolean
// in any of the spellings the config decoder reads as true (`true`, `True`,
// `TRUE`, `yes`, `on`, and the rest), not the one string the command line
// happens to use. It is the decoder's own answer rather than a second table,
// so a spelling the loader reads as true is one this check reads as true.
func settingsTrue(value string) bool {
	var b bool
	return yaml.Unmarshal([]byte(value), &b) == nil && b
}

const settingsLocalRunsRepos = "local_runs.repos."

// settingsLocalRunsModeKey is the keys that say what a laptop may hold (D4539).
func settingsLocalRunsModeKey(key string) bool {
	return key == "local_runs.mode" || strings.HasPrefix(key, settingsLocalRunsRepos)
}

// settingsModeRank orders budget.mode's values loosest first, so a write that
// lowers the rank is a loosening (policy.Merge's order: enforce > observe > off).
// `settings set` never writes budget.mode — the allowlist refuses it — but this
// comparison has a second caller, the publish door: policyCeilingMembers names
// budget.mode and policyLoosening hands each member to settingsLoosens, so a
// node republished at a weaker mode is a loosening there and one republished at
// a stronger mode is not.
func settingsModeRank(mode string) int {
	switch mode {
	case "enforce":
		return 2
	case "observe":
		return 1
	default:
		return 0
	}
}

// settingsDecisionModelRank orders a decision model by the tier order the
// orchestrator's block is written in (policy.DecisionModels, least capable
// first), and -1 for a name the order does not hold. The block's own writers
// refuse a name outside the order (policy.ValidOrchestrator), so one can only
// come from a node written by hand, and -1 sits below every tier rather than at
// the cheapest one — the two sides of settingsLoosens' comparison then read it
// as D846's asymmetry asks. A new value outside the order is looser than any
// name inside it, so an edit that writes one takes the typed name even though
// nobody can prove it tightens; an old value outside the order is lower than
// every tier, so a node repaired by naming a model the order holds is not a
// loosening. Two values outside the order compare equal, the one pair nothing
// is proven about either way.
//
// The write path never reaches this — the allowlist refuses the block's keys —
// but the publish door does: policyCeilingMembers names a member per class, so
// a node republished with a class moved down the order is a loosening there and
// one moved up is not (D1234, G6).
func settingsDecisionModelRank(name string) int {
	return slices.Index(policy.DecisionModels, name)
}

// settingsCeilingBase is the value a ceiling write is compared against (D846):
// the tighter of what the file holds and what a run gets today, which the
// read's own resolver answers — the shared or published node, the project
// layer's defaults and the local file, whichever decides.
//
// The file's raw value alone is not enough. A first write of a ceiling a layer
// below already set tighter raises what a run gets, and a comparison against
// the raw value would read it as a first write and skip the typed name the
// widening asks for. The effective value alone is not enough either, for the
// mirror reason: a file already tighter than the layer below is loosened by a
// write that does not move what a run gets today, and that file is what a
// later layer inherits. A run gets the tighter of the two, so the tighter of
// the two is what a loosening is measured against. budget.go's clear compares
// the effective caps the same way, for the same reason.
func settingsCeilingBase(ctx context.Context, row settings.Row, raw string) string {
	effective := settingsEffectiveCeiling(ctx, row)
	if effective == "" {
		// No layer resolves a value, so what a run gets is the key's own
		// built-in default: a number for the agent block's spend cap, and
		// nothing to compare against for every other ceiling key.
		effective = settingsCeilingBuiltIn(row.Key)
	}
	switch {
	case raw == "":
		// The file holds no ceiling of its own: the layer below is the whole
		// of what a run gets.
		return effective
	case effective == settingsCeilingUnset:
		// effective is a state and not a value (settingsGovernanceBuiltIn):
		// no layer states a figure for the key here, so the file's own value is
		// the whole of what a run gets from it, and there is nothing to compare
		// a write against but that.
		return raw
	case effective == "":
		return raw
	case settingsLoosens(row.Key, effective, raw):
		// raw is the looser of the two, so the effective value is the one a
		// run gets.
		return effective
	default:
		return raw
	}
}

// settingsPublishedCeiling is the published node's value of a ceiling key, or
// the key's default where no node states it.
func settingsPublishedCeiling(ctx context.Context, lc *localcfg.Config, key string) (string, error) {
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return settingsCeilingBuiltIn(key), nil
	}
	p, _, err := projectPolicyRead(ctx, lc)
	if err != nil {
		return "", err
	}
	if v := policyCeilingValues(p)[key]; v != "" {
		return v, nil
	}
	return settingsCeilingBuiltIn(key), nil
}

// settingsStrictest is what a write is measured against where the published
// value cannot be read: only the strictest value is then sure to loosen nothing.
func settingsStrictest(key string) string {
	if key == "orchestrator_runs_per_task" {
		return "1"
	}
	return string(projectpolicy.LandingManual)
}

// settingsCeilingBuiltIn is what a run gets for an agent cap no layer resolves a
// value for. `agent.max_budget_usd`'s default is a number and not a state: a
// repository that writes no budget of its own starts under
// config.DefaultMaxBudgetUSD, which applyDefaults applies and the registry's row
// for the key reads. A base of "" read a write over that default as a first
// write and skipped the fence a raise meets, so an agent session could
// name its own spend cap far above the one it started under, from a file it may
// edit anyway (F2).
//
// A governance key is the third answer: the figures Fugaro ships for the block
// are the ceiling every run starts under, and they arrive through the policy
// hook the way `policy.WithDefaults` reads them (an untagged build ships none,
// D522). Without them a first write into an unset governance key compared
// against nothing, `settingsLoosens` answered false for the empty old value,
// and a session could set the whole project's guardrails from a file it may
// edit (F2, D2604).
//
// Every other ceiling key answers "" there, and that is not the same blind
// spot. `agent.max_run_tokens`'s unset means the deployed ceiling, which this
// binary holds nowhere as a value, so there is no number to compare against; a
// `budget.*` key no layer sets has no cap to raise, and the two writes that
// take a cap away — 0 and `unset` — are typed on their own. The project layer
// spells the same agent cap one block deeper (SD14), which is the `defaults.`
// prefix and the same number.
func settingsCeilingBuiltIn(key string) string {
	key = strings.TrimPrefix(key, "layer.")
	if settingsLocalRunsModeKey(key) {
		return string(projectpolicy.LocalRunsOff)
	}
	if key == "landing_policy" {
		return string(projectpolicy.DefaultLandingPolicy)
	}
	if key == "orchestrator_runs_per_task" {
		return strconv.Itoa(int(projectpolicy.DefaultRunsPerTask))
	}
	if strings.TrimPrefix(key, "defaults.") == "agent.max_budget_usd" {
		return strconv.Itoa(config.DefaultMaxBudgetUSD)
	}
	if strings.HasPrefix(key, "governance.") {
		return settingsGovernanceBuiltIn(strings.TrimPrefix(key, "governance."))
	}
	return ""
}

// settingsShippedGovernance is the source of the figures Fugaro ships for the
// governance block (settingsGovernanceBuiltIn reads it by key). It is a
// variable for the reason those figures arrive through a hook at all:
// `policy.Governance{}.WithDefaults()` answers the zero block in a build that
// links no edition (D522), so an untagged test binary reads "unset" for every
// governance key and the branch comparing a write against a shipped figure is
// one no test could reach — the fence could fail open, a stage's fraction
// swapped for a larger stage's or a tier's expectation inflated, with nothing
// to fail. A test installs the figures a tagged build ships; nothing else
// swaps it, and the released binary has the one source, the hook's.
var settingsShippedGovernance = func() policy.Governance { return policy.Governance{}.WithDefaults() }

// settingsGovernanceBuiltIn is what a run gets today for one key of the
// governance block that no layer states: the figure Fugaro ships for it, or
// settingsCeilingUnset for a key Fugaro ships no figure for.
//
// The figures are `policy.Governance{}.WithDefaults()`'s, read by key through
// settingsShippedGovernance, so the registry's DEFAULT column, the ceiling a run
// starts under and this fence name one source — and an untagged build, whose
// hook ships nothing, reads its own truth rather than a 0 every write would then
// be tighter than.
//
// stage_tokens and stage_timeout are the keys with no figure of their own, and
// their unset is a bound of another kind rather than a missing number: a stage
// with no token ceiling and no timeout of its own is bounded by the run's own
// workflow (policy.WithDefaults' own words, workflows.<name>.timeouts.stage).
// Written at the project layer that bound is not one figure — each repository's
// own workflow states its own — so the state word is the honest answer, and a
// write over it takes the typed name for the reason D846 gives: nobody can
// prove it tightens.
func settingsGovernanceBuiltIn(key string) string {
	g := settingsShippedGovernance()
	switch key {
	case policy.KeyReviewRatio:
		return settingsBuiltInFigure(float64(g.ReviewRatio))
	case policy.KeyReviewFloorCalls:
		return settingsBuiltInFigure(float64(g.ReviewFloorCalls))
	case policy.KeyMaxSubagents:
		return settingsBuiltInFigure(float64(g.MaxSubagents))
	case policy.KeyStageBudgetImplement:
		return settingsBuiltInFigure(g.StageBudget.Implement)
	case policy.KeyStageBudgetReview:
		return settingsBuiltInFigure(g.StageBudget.Review)
	case policy.KeyStageBudgetFix:
		return settingsBuiltInFigure(g.StageBudget.Fix)
	}
	if leaf, ok := strings.CutPrefix(key, "tiers."); ok {
		name, member, ok := strings.Cut(leaf, ".")
		if !ok {
			return settingsCeilingUnset
		}
		exp := g.Tiers.For(tier.Tier(name))
		switch member {
		case policy.KeyExpectedUSD:
			return settingsBuiltInFigure(exp.ExpectedUSD)
		case policy.KeyExpectedMinutes:
			return settingsBuiltInFigure(float64(exp.ExpectedMinutes))
		case policy.KeyMaxSubagents:
			return settingsBuiltInFigure(float64(exp.MaxSubagents))
		}
	}
	// The keys the defaults leave at nothing: the two stage bounds above, and
	// every key of the block in a build that ships no defaults at all.
	return settingsCeilingUnset
}

// settingsBuiltInFigure is one of Fugaro's own figures as the fence compares
// it, and settingsCeilingUnset for a figure the build ships none of: a hook
// that answers 0 has not stated a ceiling, so a write over it is measured
// against the state rather than against a 0 no cap is looser than.
func settingsBuiltInFigure(f float64) string {
	if f == 0 {
		return settingsCeilingUnset
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// settingsCeilingUnset is the base of a ceiling no layer states a value for and
// Fugaro ships no figure for — `governance.stage_timeout.implement` on a
// project that has never written one. It is not a value and is never compared
// as one: settingsCeilingBase lets the file's own value decide instead, and
// settingsLoosens reads it as the unprovable form, which is a loosening.
const settingsCeilingUnset = "unset"

// settingsEffectiveCeiling is the value a run gets for row from the read's own
// resolver, "" when no layer resolves one. The read is the offline one, so a
// command that edits a file never waits on a bucket or a database for it.
//
// That read is enough for the decision it feeds. The merge only tightens
// (internal/policy), so a layer it does not read can hold a value tighter than
// the one answered here and never a looser one: what it returns is at or above
// the ceiling a run really gets. The layers that would matter are read anyway —
// the cached copy of the published project layer is readLayerCache's, and a
// repository's fugaro.yaml tightens only that repository's own runs, so another
// repository's file never decides the file being edited. The direction of the
// residual blindness is the safe one: the caller builds its base from the
// tighter of this value and the file's own, so the base is never looser than
// the file, and a write that raises the file's ceiling is typed whatever this
// read could not see.
func settingsEffectiveCeiling(ctx context.Context, row settings.Row) string {
	r, err := readSettings(ctx, settingsOptions{offline: true}, time.Now())
	if err != nil {
		return ""
	}
	if strings.HasPrefix(row.Key, "orchestrator.") {
		// The daemon's own block rather than the read's resolver: these keys
		// are the one family the layers above the file do not clamp, so what a
		// run gets is the block's own value with Fugaro's guardrails under it
		// (orchestratorEffectiveValues), and the resolver would answer the
		// registry's default for a key the file leaves out — a base of nothing,
		// which is the hole F2 closes for the agent cap and this reads shut for
		// the daemon's caps: an unstated key is held to a figure today, and a
		// first write above that figure raises it.
		return orchestratorEffectiveValues(r.local)[row.Key]
	}
	if s := r.projectRow(row); s.Wins != settings.LayerDefault {
		return s.Value
	}
	return ""
}

// settingsLoosens reports whether newValue is looser than oldValue for a
// ceiling key: a larger cap, a cap removed, a weaker mode, a wider model list,
// or a decision model moved down the tier order. A key no layer sets has
// nothing to loosen, so a first write of a cap is never the typed form — a
// first write of 0 is, because 0 is not a cap.
func settingsLoosens(key, oldValue, newValue string) bool {
	if settingsLocalRunsModeKey(key) {
		// An unstated mode or entry is compared as "off"
		// (settingsCeilingBuiltIn); no old value here is a first node.
		return oldValue != "" && projectpolicy.LocalRunsMode(newValue).Looser(projectpolicy.LocalRunsMode(oldValue))
	}
	if key == "landing_policy" {
		// An unstated value is compared as the default, a first node's included.
		return projectpolicy.LandingPolicy(newValue).Looser(projectpolicy.LandingPolicy(oldValue))
	}
	if key == "orchestrator_runs_per_task" {
		// What is no number is 0 here, which is compared as the default too.
		was, _ := strconv.Atoi(oldValue)
		now, _ := strconv.Atoi(newValue)
		return projectpolicy.RunsPerTask(now).Looser(projectpolicy.RunsPerTask(was))
	}
	if key == "budget.mode" {
		if oldValue == "" {
			return false
		}
		return settingsModeRank(newValue) < settingsModeRank(oldValue)
	}
	if key == "budget.allowed_models" {
		if oldValue == "" {
			return false
		}
		return !settingsListSubset(newValue, oldValue)
	}
	if strings.HasPrefix(key, policyDecisionModelPrefix) {
		return settingsDecisionModelRank(newValue) < settingsDecisionModelRank(oldValue)
	}
	if settingsCeilingDuration(key) {
		// A stage timeout is a duration and not a figure, so the comparison
		// below — which reads an unparseable value as the unprovable form and
		// therefore as a loosening — would read every write of "20m" as a
		// loosening too. A repository could then write neither a tighter stage
		// timeout nor a looser one, and D2604's "a repo write may only tighten"
		// would be a rule about nothing.
		return settingsDurationLoosens(oldValue, newValue)
	}
	oldN, oldErr := strconv.ParseFloat(oldValue, 64)
	newN, newErr := strconv.ParseFloat(newValue, 64)
	// 0 is the value that sets no cap at all (`config.Budget`: "0 sets none";
	// the governance block's own rule is "0 and null mean unset"), so it is the
	// loosest a ceiling can be written: it hands the cap back to whatever layer
	// is above the file, which is exactly what `unset` does, and `unset` is
	// typed. It is a loosening whatever it replaces, including a value the file
	// does not hold: no cap is looser than any cap.
	if newErr == nil && newN == 0 {
		return true
	}
	// The mirror of that, and the reason this test is not simply "the number
	// rose": over a 0, any cap is tighter, so raising 0 to 3 is not a
	// loosening. Without this, a file already holding 0 would have every later
	// write read as a loosening — including the ones that put a cap back.
	if oldErr == nil && oldN == 0 {
		return false
	}
	if oldValue == "" {
		return false
	}
	if oldErr == nil && newErr == nil {
		return newN > oldN
	}
	// A value that is not a number and not the model list is a form this
	// Fugaro does not know how to compare, so it is treated as a loosening:
	// the typed name on an edit nobody can prove tightens is the safe half of
	// D846's asymmetry.
	return true
}

// settingsCeilingDuration reports whether a ceiling key's own value is a
// duration rather than a number: the stage timeouts are the one family inside
// the fence that counts seconds (governance.stage_timeout.*, and the project
// layer's spelling of them under the `layer.` prefix the ceiling key's own
// test trims, SD14).
func settingsCeilingDuration(key string) bool {
	return strings.HasPrefix(strings.TrimPrefix(key, "layer."), "governance.stage_timeout.")
}

// settingsDurationLoosens is settingsLoosens' comparison for a ceiling whose
// value is a duration: the longer wall clock is the looser bound, and a 0 — no
// timeout of its own at all, which is what the config's own reader calls unset
// — is the loosest one. It is the numeric path's rule with ParseDuration where
// that one has ParseFloat, including its two ends: a value that is not a
// duration on either side is a form this Fugaro cannot compare and is treated
// as a loosening (D846's asymmetry, and the state word
// settingsGovernanceBuiltIn answers for a key with no figure of its own).
func settingsDurationLoosens(oldValue, newValue string) bool {
	newD, newErr := time.ParseDuration(newValue)
	if newErr == nil && newD == 0 {
		return true
	}
	oldD, oldErr := time.ParseDuration(oldValue)
	if oldErr == nil && oldD == 0 {
		return false
	}
	if oldValue == "" {
		return false
	}
	if oldErr == nil && newErr == nil {
		return newD > oldD
	}
	return true
}

// settingsEscalationLoosens is the outer loop's ladder read as a direction
// (E3, D846): the three threshold keys and the critical-path factor, whose
// *smaller* figure is the wider one, and the cost ceiling beside them, whose
// larger figure is. It is not settingsCeilingKey's list, and that is the whole
// reason it exists: on the ladder a lower figure takes an item off its normal
// recipe sooner, merges it under the gate on a shorter clock, or scales the
// clock of an item that blocks other work down — which is more of the owner's
// authority handed to the daemon and not less.
//
// `unset` is deliberately not the typed form here, though it is on a ceiling: a
// ceiling removed hands the decision to a looser layer, where a threshold
// removed hands it back to the shipped table — a figure the owner did not
// choose, and one neither looser nor tighter than the figure it replaces. The
// directions that are provably a loosening are the ones worth the owner's own
// hand; the rest are an ordinary edit to a local file.
//
// A grade is not here either: naming a stronger grade is the tightening
// direction, and naming a weaker one is a model choice the project layer owns
// rather than a ladder threshold (G11, D2039).
func settingsEscalationLoosens(key, oldValue, newValue, mode string) (string, bool) {
	if mode != "set" && mode != "add-entry" {
		return "", false
	}
	_, leaf := settingsEscalationName(key)
	switch "escalation." + leaf {
	case "escalation.r2_after_hours", "escalation.r2_after_attempts":
		if settingsLowersFigure(oldValue, newValue) {
			return "this escalates sooner: rung 2 then runs on a lower figure than the one a run gets today", true
		}
	case "escalation.r3_after_hours":
		if settingsLowersFigure(oldValue, newValue) {
			return "this lowers the ladder's ceiling: an item is then merged under the gate on a shorter clock than the one a run gets today", true
		}
	case "escalation.critical_path_factor":
		if settingsLowersFigure(oldValue, newValue) {
			return "this shortens the ladder's critical path: every time threshold of an item that blocks other work is then scaled by a smaller figure, so it escalates sooner than it does today", true
		}
	case "escalation.cost_ceiling":
		if settingsLoosens(key, oldValue, newValue) {
			return "this raises the ladder's cost ceiling: an item may then spend more before the ceiling stops it", true
		}
	}
	return "", false
}

// settingsEscalationName splits a ladder key into the mode it is about and the
// leaf it names: a mode's own member is the same key one segment deeper, so the
// two spellings are one rule rather than two, and the mode comes back empty for
// every key the block states once.
func settingsEscalationName(key string) (mode, leaf string) {
	rest, ok := strings.CutPrefix(key, "escalation.modes.")
	if !ok {
		return "", strings.TrimPrefix(key, "escalation.")
	}
	m, l, _ := strings.Cut(rest, ".")
	return m, l
}

// settingsEscalationFigureKey is the ladder's own figures: the keys a write is
// measured against what a run gets today, which settingsEscalationBase answers.
// The grades and the readiness switch beside them are not figures — a grade is
// a model choice the project layer owns (G11, D2039) and turning ready_drafts
// on is the row's own direction — so the fence for those reads the values and
// not a scale.
func settingsEscalationFigureKey(key string) bool {
	_, leaf := settingsEscalationName(key)
	switch leaf {
	case "r2_after_hours", "r2_after_attempts", "r3_after_hours", "critical_path_factor", "cost_ceiling":
		return true
	}
	return false
}

// settingsEscalationBase is the figure a run gets today for one of the ladder's
// keys: the file's own figure where it states one, and the shipped table
// (escalation.DefaultThresholds) behind it where it does not. It is
// settingsCeilingBase's rule read against the one layer a ladder key has, and
// it exists for the same hole: a first write over a default the file never
// states is a loosening like any other, and an empty base reads it as an
// ordinary write — so an agent session could lower the ladder every mode runs
// under with an edit that meets no fence.
//
// A scalar key reaches every mode, so it is measured against the *largest*
// figure it would lower: the fence is over any mode being widened, not over all
// of them, and one mode's clock shortening is the authority this guards. A
// mode's own member is measured against that mode's figure alone — its member
// where the file states one, else the block's scalar, else the shipped row.
// The cost ceiling answers "" where no file states one, and that is not the
// same blind spot: a ceiling nobody wrote is no ceiling, which is the loosest
// direction, so a write that adds one tightens.
func settingsEscalationBase(doc []byte, key, raw string) string {
	shipped := escalation.DefaultThresholds()
	mode, leaf := settingsEscalationName(key)
	if mode != "" {
		return settingsEscalationFigure(doc, shipped, mode, leaf, raw)
	}
	best, bestN := "", 0.0
	for _, m := range rigor.Rigors {
		figure := settingsEscalationFigure(doc, shipped, string(m), leaf, raw)
		n, err := strconv.ParseFloat(figure, 64)
		if err != nil {
			continue
		}
		if best == "" || n > bestN {
			best, bestN = figure, n
		}
	}
	return best
}

// settingsEscalationFigure is what a run gets for one mode and one leaf today:
// the mode's own member where the file states one, else the file's scalar,
// else the shipped row's own figure.
func settingsEscalationFigure(doc []byte, shipped escalation.Thresholds, mode, leaf, scalar string) string {
	if v := settingsValueIn(doc, []string{"escalation", "modes", mode, leaf}); v != "" {
		return v
	}
	if scalar != "" {
		return scalar
	}
	return settingsEscalationShipped(shipped, mode, leaf)
}

// settingsEscalationShipped is the shipped table's own figure for one mode and
// leaf — the figure a run gets for a mode this file does not override. A key
// the table has no column for (the cost ceiling, a mode's member of a key the
// block states once) answers "", which the callers read as no figure to
// compare against.
func settingsEscalationShipped(t escalation.Thresholds, mode, leaf string) string {
	row, ok := t.Rows[rigor.Rigor(mode)]
	if !ok {
		return ""
	}
	switch leaf {
	case "r2_after_hours":
		return strconv.FormatFloat(row.R2Hours, 'f', -1, 64)
	case "r2_after_attempts":
		return strconv.Itoa(row.RunsBeforeR2)
	case "r3_after_hours":
		return strconv.FormatFloat(row.CeilingHours, 'f', -1, 64)
	case "critical_path_factor":
		return strconv.FormatFloat(t.CriticalPathFactor, 'f', -1, 64)
	}
	return ""
}

// settingsLowersFigure reports whether newValue is a smaller number than
// oldValue. A key no file sets has nothing to lower, so a first write is never
// the typed form — settingsLoosens' rule over one figure rather than a cap.
func settingsLowersFigure(oldValue, newValue string) bool {
	if oldValue == "" {
		return false
	}
	oldN, oldErr := strconv.ParseFloat(oldValue, 64)
	newN, newErr := strconv.ParseFloat(newValue, 64)
	if oldErr != nil || newErr != nil {
		return false
	}
	return newN < oldN
}

// settingsListSubset reports whether every member of a appears in b.
func settingsListSubset(a, b string) bool {
	in := map[string]bool{}
	for _, item := range strings.Split(b, ",") {
		in[strings.TrimSpace(item)] = true
	}
	for _, item := range strings.Split(a, ",") {
		if item = strings.TrimSpace(item); item != "" && !in[item] {
			return false
		}
	}
	return true
}

// settingsRigorFloorKey is the layer's own floor: the mode every run of the
// project's branches starts from (defaults.rigor.default, D20c), read with or
// without the `layer.` prefix the way settingsCeilingKey reads a ceiling key.
//
// A floor is the ceiling's mirror, and D846's fence holds both directions: a
// floor lowered or removed takes the typed project name exactly as a cap raised
// does (spec §5's two rows, D1026). It is the *lower* mode that is the widening
// one here, which is why the comparison below is not settingsLoosens.
//
// The project layer reaches it through the entry pair and not through the leaf:
// `layer.defaults.rigor.default` is the rigor family's row and is refused with
// `fugaro rigor set`, so `layer.defaults.rigor --add-entry default=<mode>`,
// classified as the member it wrote (settingsEntryLeafKey, D1165), is the
// spelling that would otherwise lower a floor unasked — the class this test
// exists for.
func settingsRigorFloorKey(key string) bool {
	return strings.TrimPrefix(key, "layer.") == "defaults.rigor.default"
}

// settingsLowersRigorFloor reports whether newValue leaves a weaker floor than
// oldValue, by the order the run itself resolves modes with (rigor.Rigor.Rank,
// the comparison layerRigorRules makes over the same pair of values). A mode
// this binary does not know ranks 0, below every real one, which is the
// fail-closed reading: an edit nobody can prove raises the floor takes the
// typed name. A block the file holds no floor in ranks 0 and any mode is above
// it, so adding one is admitted — the direction layerRigorRules admits too.
func settingsLowersRigorFloor(oldValue, newValue string) bool {
	return rigor.Rigor(newValue).Rank() < rigor.Rigor(oldValue).Rank()
}

// settingsRigorBlockKey is the block every member of which is a floor: the
// layer's own `defaults.rigor`, whose `default` member is settingsRigorFloorKey
// and whose `areas` member is the list of rules that hold a mode over a path.
func settingsRigorBlockKey(key string) bool {
	return strings.TrimPrefix(key, "layer.") == "defaults.rigor"
}

// settingsRigorBlockRules is layerRigorRules read over the layer this write is
// about: the two versions are parsed with the target's own anchor, which is the
// parse settingsReparse has just accepted. It is what classifies an entry write
// into the rigor block whose member has no row of its own — `areas` is a list,
// so settingsWriteLookup finds nothing for `layer.defaults.rigor.areas` and the
// leaf's spelling cannot say what the write takes away — and it reads the rules
// that leave rather than the member that was named, which is the same judgement
// the publish door makes (D1026).
//
// A document that does not parse answers nil, the call site's fall-back, and
// that is reachable only for `old`: the new document has just passed
// settingsReparse, and a local edit of an unreadable one stays unreadable.
func settingsRigorBlockRules(target settingsTarget, old, next []byte) []string {
	if target.kind != settingsDocLayer {
		return nil
	}
	prev, problems := config.ParseProjectRepos(old, target.anchor)
	if len(problems) > 0 {
		return nil
	}
	nl, problems := config.ParseProjectRepos(next, target.anchor)
	if len(problems) > 0 {
		return nil
	}
	return layerRigorRules(prev, nl)
}

// settingsSamplingRefusal is the A/B sampling direction of the keep class
// (settingsKeepRule): the sentence the fence prints and the managed gate judges
// for a write that puts more of the project's runs into the sampling — an added
// challenger, a raised rate, a raised daily count.
//
// It exists because the sampling is spending without a cap: the terms that
// decide it are members of no block the registry caps, so
// settingsAgentKeepRefusal cannot see them, and `config publish` refuses the
// same three over the whole document (layerWideningRules). A session that could
// raise the rate through this door would reach exactly what that door refuses
// it, which is the reading AG3 keeps: what a run spends is the owner's to
// decide.
//
// The comparison is over the two layers this write is about, parsed with the
// target's own anchor — the parse settingsReparse has just accepted, exactly as
// settingsRigorBlockRules reads its own block. A document that does not parse
// answers "", the call site's fall-back: a layer nobody can read is refused by
// the write path before it gets here, and old alone can be the unreadable one.
func settingsSamplingRefusal(key string, target settingsTarget, old, next []byte) string {
	if target.kind != settingsDocLayer || !settingsABBlockKey(key) {
		return ""
	}
	prev, problems := config.ParseProjectRepos(old, target.anchor)
	if len(problems) > 0 {
		return ""
	}
	nl, problems := config.ParseProjectRepos(next, target.anchor)
	if len(problems) > 0 {
		return ""
	}
	rules := layerSamplingRules(prev, nl)
	if len(rules) == 0 {
		return ""
	}
	return fmt.Sprintf("refusing %s: this %s, and a run's spend is the owner's to decide", safetext.Field(key), rules[0])
}

// settingsABBlockKey is whether a written key is the A/B sampling block itself
// or one of its members: `layer.ab` and `layer.ab.*` in the registry's spelling
// (settingsEntryBlockPattern names the same block).
func settingsABBlockKey(key string) bool {
	k := strings.TrimPrefix(key, "layer.")
	return k == "ab" || strings.HasPrefix(k, "ab.")
}

// settingsAimedAtTheProject is whether this write is aimed at the installation's
// own config file — the fact the fence's agent lift is conditioned on
// (settingsEdit.AgentAimed). The selection's own path is what is compared and
// never the file the edit lands in: the layer file is the installation's own
// whoever the selected config belongs to, and the project the marks would be
// read about is the selected config's.
//
// A selection that named no config at all is not the project's own file either,
// and the root flag takes the same answer as the gate's own read
// (settingsConfigIsTheProjects): fail closed.
func settingsAimedAtTheProject(sel localcfg.Selection, lc *localcfg.Config) bool {
	if lc == nil {
		return false
	}
	return settingsConfigIsTheProjects(sel.Path, lc.Name)
}

// settingsTypedWrite reports whether this write is one D846 reserves for the
// owner's own hand, and the sentence saying what it widens: the write prints it
// and the dry run carries it as `why`, and it no longer ends by naming a
// question, because a widening asks none (settings_write.go, D1552).
// mode is the edit being made: set, unset, add, remove, add-entry or
// remove-entry. `remove` takes one member out of a list, which narrows it, so it
// is never the typed form and has no case below; `unset` always is, for a
// ceiling and for a rigor floor, because it hands the decision to a looser layer
// or to a weaker mode, and a map entry's `remove-entry` is that same removal of
// the member the file holds. `add-entry` on a map is SetScalar under another
// name, so a ceiling's own comparison is the `set` one: the key it is asked
// about is the member's (settingsEntryLeafKey), and the value the command line
// carried is the member's value. A floor is the one class whose widening runs
// the other way — the lower mode is the wider one — which is
// settingsLowersRigorFloor's own comparison and not settingsLoosens'.
func settingsTypedWrite(row settings.Row, oldValue, newValue, mode string) (bool, string) {
	key := row.Key
	ceilingWhy := "this raises a limit: the file it would edit decides the ceiling of every run this branch starts"
	followupWhy := "this turns a followup key on: a run then acts on comments from people it did not act on before"
	followupAddWhy := "this widens who is trusted: a run then acts on comments from an account it did not act on before"
	if settingsLocalRunsModeKey(key) {
		ceilingWhy = "this widens what a run on a person's own machine may hold"
	}
	if settingsCeilingKey(key) {
		switch mode {
		case "unset", "remove-entry":
			return true, "removing a ceiling hands the decision back to a looser layer"
		case "add":
			return true, ceilingWhy
		case "set", "add-entry":
			if settingsLoosens(key, oldValue, newValue) {
				return true, ceilingWhy
			}
		}
	}
	if settingsRigorFloorKey(key) {
		switch mode {
		case "unset", "remove-entry":
			return true, "removing a rigor floor hands the decision back to a weaker mode"
		case "set", "add-entry":
			if settingsLowersRigorFloor(oldValue, newValue) {
				return true, "this lowers a rigor floor: the layer decides the mode every run the project's branches start from"
			}
		}
	}
	if strings.HasPrefix(key, "followup.") {
		switch mode {
		case "set":
			if settingsTrue(newValue) {
				return true, followupWhy
			}
		case "add":
			// A name added to a followup list widens who can steer a run that
			// holds the repository's credentials, which is the same widening as
			// turning one of these keys on: `--add` is the typed direction on
			// this block and `--remove` the tightening one, which has no case
			// here for the reason a ceiling's own remove has none. It carries
			// its own sentence all the same: the person reading the prompt is
			// adding an account to a list, and a sentence about a key being
			// turned on names neither the list nor the account.
			return true, followupAddWhy
		}
	}
	// The ladder's own block (E3), whose directions are its own for the reason
	// settingsEscalationLoosens states.
	if why, typed := settingsEscalationLoosens(key, oldValue, newValue, mode); typed {
		return true, why
	}
	// A row's own sensitive direction: turning the key on is the act D846
	// reserves, and the row carries the sentence saying why.
	if row.TypedWhy != "" && ((mode == "set" && settingsTrue(newValue)) || mode == "add") {
		return true, row.TypedWhy
	}
	// An entry write is classified here and nowhere else (D1165): the block the
	// entry lands in says whether growing it hands a run something it did not
	// have, because the registry's rows name the block and not its entries. A
	// removal narrows the block and has no case, for the reason `remove` has
	// none.
	if mode == "add-entry" {
		if block, ok := settingsEntryBlockOf(key); ok && block.widens {
			return true, block.widensWhy
		}
	}
	return false, ""
}

// settingsAgentKeepRefusal is why this write is one a coding agent's session
// may not make, or "" for every write it may (D3425 as amended, AG3).
//
// Two directions here, and a third beside them: it RAISES A BUDGET, or it
// WIDENS allow_data_to. A budget is what stops a run, and allow_data_to is which
// repositories a secret may reach — a session that
// moves either spends or discloses on the owner's behalf. The third is a
// follow-up trust widening at the local or repo layer (D4031), which needs the
// document and the published node and so is settingsFollowupAgentRefusal's,
// asked at the same two call sites. Turning the escalation ladder on, any write
// of its merge rules and a continue step are the owner's too. Every other write
// in the registry is the session's: a tightening of any of them, a review round
// turned down, a mode's rigor lowered.
//
// The budget half is the ceiling's own direction (settingsCeilingKey, and the
// ladder's cost ceiling beside it, settingsEscalationCostKey), read against the
// base the typed classification read, so a first write of a cap above what a run
// gets today is a raise here for the same reason it is a widening there, and a
// write that lowers one is not. A removal is a raise: it hands the decision back
// to a looser layer, which is what settingsLoosens says of an unset and what the
// typed sentence says too.
//
// The allow_data_to half is structural rather than compared — no registry row
// names the field, because accounts add writes it, and those
// commands make no write an agent's session may make — but the name is checked
// all the same: the rule is what the sentence claims, not what today's registry
// happens to hold.
//
// The sentence is the whole of the refusal, printed by the fence where no gate
// is read and judged by the gate as settingsKeepRule where one is, so a session
// reads one thing whichever door refuses it. It names the key because it is the
// whole of what the reader gets: the fence prints the diff above it and nothing
// else, and the gate's refusal carries the sentence into the audit record,
// where the key is what an owner months later is looking for.
func settingsAgentKeepRefusal(key string, oldValue, newValue, mode string) string {
	if settingsAllowDataToKey(key) {
		return fmt.Sprintf("refusing %s: this widens allow_data_to, which decides the repositories a secret may reach", safetext.Field(key))
	}
	if settingsContinueAdded(key, oldValue, newValue, mode) {
		return fmt.Sprintf("refusing %s: a continue step spends extra usage, and that is the owner's to decide", safetext.Field(key))
	}
	if key == "escalation.enabled" && mode == "set" && settingsTrue(newValue) {
		return fmt.Sprintf("refusing %s: turning the escalation ladder on is the owner's to decide", key)
	}
	if key == "escalation.merge_rules" {
		return fmt.Sprintf("refusing %s: what may be merged is the owner's to decide", key)
	}
	if !settingsCeilingKey(key) && !settingsEscalationCostKey(key) {
		return ""
	}
	if key == "landing_policy" {
		if mode == "unset" || settingsLoosens(key, oldValue, newValue) {
			return fmt.Sprintf("refusing %s: loosening what lands on its own is the owner's to decide", key)
		}
		return ""
	}
	if key == "orchestrator_runs_per_task" {
		if mode == "unset" || settingsLoosens(key, oldValue, newValue) {
			return fmt.Sprintf("refusing %s: what one approval of a task covers is the owner's to raise", key)
		}
		return ""
	}
	if settingsLocalRunsModeKey(key) {
		if mode == "unset" || settingsLoosens(key, oldValue, newValue) {
			return fmt.Sprintf("refusing %s: this widens what a laptop may hold, and that is the owner's to decide", safetext.Field(key))
		}
		return ""
	}
	switch mode {
	case "unset", "remove-entry", "remove":
		return fmt.Sprintf("refusing %s: removing a budget hands the decision back to a looser layer", safetext.Field(key))
	case "set", "add-entry":
		if settingsLoosens(key, oldValue, newValue) {
			return fmt.Sprintf("refusing %s: this raises a budget, and a run's spend is the owner's to decide", safetext.Field(key))
		}
	case "add":
		return fmt.Sprintf("refusing %s: this raises a budget, and a run's spend is the owner's to decide", safetext.Field(key))
	}
	return ""
}

// settingsContinueAdded reports a write to pause.on_exhausted that makes a
// continue step live or renews a live one: only the steps leading the list are
// served, so removing a halt can wake a step that was dead. Removing steps, or
// a step that stays behind a halt or pause, widens nothing.
func settingsContinueAdded(key, oldValue, newValue, mode string) bool {
	if key != "pause.on_exhausted" || mode == "unset" {
		return false
	}
	split := func(v string) []string {
		var out []string
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return len(continueWidened(split(oldValue), split(newValue))) > 0
}

// settingsFollowupAgentRefusal is the keep sentence for a `followup.*` write
// that widens whose comments steer a run, at the local or repo layer, or "" for
// every other write (D4031, R14). Wider is any ID the write adds to what stood
// before, or allow_public turned on; a key the write removes is judged against
// the value it falls through to (the published node), and a fall-through that cannot be read refuses, because a guard fails
// closed. It reads the documents rather than the mode, so a plain value, an
// --add and an unset are one rule. The node is read only in an agent session
// and only when a fall-through value is needed, so the owner's own write makes
// no new read.
func settingsFollowupAgentRefusal(ctx context.Context, lc *localcfg.Config, target settingsTarget, key string, old, newData []byte, aimed, terminal bool) string {
	if !settingsFollowupKey(key) || (target.layer != settingsLayerLocal && target.layer != settingsLayerRepo) {
		return ""
	}
	if !yamledit.Changed(old, newData) || settingsGateMarker(terminal) == "" {
		return ""
	}
	isList := key == "followup.trusted"
	held := func(doc []byte) (string, bool) {
		return settingsValueIn(doc, target.keyPath), settingsNodeIn(doc, target.keyPath) != nil
	}
	before, hadBefore := held(old)
	after, hasAfter := held(newData)
	if !hadBefore || !hasAfter {
		fall, err := settingsFollowupFallThrough(ctx, lc, aimed, isList)
		if err != nil {
			return fmt.Sprintf("refusing %s: follow-up trust cannot be read, so this write cannot be judged", safetext.Field(key))
		}
		if !hadBefore {
			before = fall
		}
		if !hasAfter {
			after = fall
		}
	}
	if (isList && !settingsListSubset(after, before)) || (!isList && settingsTrue(after) && !settingsTrue(before)) {
		return fmt.Sprintf("refusing %s: this widens whose comments steer a run, and that is the owner's to decide", safetext.Field(key))
	}
	return ""
}

// settingsFollowupFallThrough is the value a key falls through to when its own
// document states none: the published node a run reads (D4031, F6), never the
// local config, whose own block an agent can write in a first step. A write not
// aimed at the project, or a config with no database URL, names no node, so it
// is unreadable and the caller refuses; an agent-written FUGARO_CONFIG must not
// read as "nobody".
func settingsFollowupFallThrough(ctx context.Context, lc *localcfg.Config, aimed, isList bool) (string, error) {
	if !aimed || lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return "", errors.New("no published node")
	}
	p, _, err := projectPolicyRead(ctx, lc)
	if err != nil {
		return "", err
	}
	if p == nil || p.Followup == nil {
		return "", nil
	}
	if !isList {
		return strconv.FormatBool(p.Followup.AllowPublic), nil
	}
	return strings.Join(p.Followup.Trusted, ","), nil
}

// settingsExecutableAgentRefusal refuses --executable-changes in a coding
// agent's session, and returns nil for every other caller.
//
// The flag is the owner's word for a write that changes what runs as shell
// (D3455), and AG3 keeps it theirs. Without it a repository write that moves an
// executable key is refused (workflowExecutableGate), so a session that could
// pass it would reach exactly the class the layer's templates rule refuses, by
// spelling the same write at --layer repo instead. It is asked before the
// document is read, and for a dry run too: the flag is not a preview's to hold,
// and a dry run needs none (workflowExecutableGate answers before it looks).
func settingsExecutableAgentRefusal(o settingsWriteOptions) error {
	if !o.executableChanges {
		return nil
	}
	m := settingsGateMarker(processTerminal())
	if m == "" {
		return nil
	}
	return userErr("refusing --executable-changes in a coding agent's session (%s is set): it is the owner's word for a change that runs as shell", m)
}

// settingsAllowDataToKey reports whether a written key is an account's
// allow_data_to or a member of it. The comparison is over the path's segments
// rather than over the key as typed, for the reason the reserved runs are: the
// project layer spells the same field one word deeper.
func settingsAllowDataToKey(key string) bool {
	return slices.Contains(strings.Split(key, "."), "allow_data_to")
}

// settingsEscalationCostKey reports the one budget ceiling the registry's
// budget keys do not spell: the ladder's own `escalation.cost_ceiling`, whose
// raise its own sentence reads as "an item may then spend more before the
// ceiling stops it" (settingsEscalationLoosens). D3425 keeps a budget raise the
// owner's wherever the budget is written, and `settingsCeilingKey` cannot see
// this one — the block is the ladder's, under no cap prefix — so the keep rule
// asks for it here. A mode's own member is the same key one segment deeper, and
// settingsEscalationName is what reads the two as one.
func settingsEscalationCostKey(key string) bool {
	_, leaf := settingsEscalationName(key)
	return leaf == "cost_ceiling"
}

// settingsWriteCommand is the command a refusal in a coding agent's session
// prints: the same edit, spelled for a person's own terminal.
func settingsWriteCommand(op, key, value string, o settingsWriteOptions, layer string) string {
	parts := []string{"fugaro", "settings", op, quoteWord(key)}
	switch op {
	case "set":
		switch {
		case len(o.addEntry) > 0:
			for _, pair := range o.addEntry {
				parts = append(parts, "--add-entry", quoteWord(pair))
			}
		case len(o.removeEntry) > 0:
			parts = append(parts, "--remove-entry", quoteWord(o.removeEntry[0]))
		case o.add != "":
			parts = append(parts, "--add", quoteWord(o.add))
		case o.remove != "":
			parts = append(parts, "--remove", quoteWord(o.remove))
		case o.replace != nil:
			for _, v := range o.replace {
				parts = append(parts, quoteWord(v))
			}
		default:
			parts = append(parts, quoteWord(value))
		}
	}
	parts = append(parts, "--layer", layer)
	if o.executableChanges {
		parts = append(parts, "--executable-changes")
	}
	if o.repo != "" {
		parts = append(parts, "--repo", quoteWord(o.repo))
	}
	// The aim travels with the command: a person who runs it at their own
	// terminal has the same environment as the session that was refused, so
	// dropping these two would let the edit land in whichever installation
	// that environment selects rather than the one it was aimed at.
	if o.project != "" {
		parts = append(parts, "--project", quoteWord(o.project))
	}
	if o.config != "" {
		parts = append(parts, "--config", quoteWord(o.config))
	}
	return strings.Join(parts, " ")
}

// runSettingsSet is `settings set`: find the row, find the layer, check the
// value, then the shared write path (spec §4.2).
func runSettingsSet(cmd *cobra.Command, args []string, o settingsWriteOptions) error {
	if err := settingsDryRunFlags(o); err != nil {
		return err
	}
	if err := settingsExecutableAgentRefusal(o); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == mobileEnabledKey {
		return runSetMobileEnabled(cmd, o, args[1:])
	}
	var err error
	if o.repoPath, err = repoArgPath(cmd.Context(), o.repo); err != nil {
		return err
	}
	if o.repo, err = repoArg(cmd.Context(), settingsAim(o.project, o.config), o.repo); err != nil {
		return err
	}
	edits := 0
	for _, named := range []bool{o.add != "", o.remove != "", len(o.addEntry) > 0, len(o.removeEntry) > 0} {
		if named {
			edits++
		}
	}
	if edits > 1 {
		return userErr("--add, --remove, --add-entry and --remove-entry are four different edits: name one")
	}
	// One entry per invocation (D1167) holds for both halves of the pair: a
	// second --remove-entry is a second entry the command would have to take
	// away, and applying only the first would report a removal that did not
	// happen. --remove takes one value by its own signature; --add-entry's
	// second occurrence is refused below, by the entry's own shape.
	if len(o.removeEntry) > 1 {
		return userErr("--remove-entry carries one entry: name the one entry the command takes away, and repeat the command for another")
	}
	list := o.add != "" || o.remove != ""
	entry := len(o.addEntry) > 0 || len(o.removeEntry) > 0
	var key, value string
	switch {
	case (list || entry) && len(args) != 1:
		return userErr("settings set takes one key with --add, --remove, --add-entry or --remove-entry: the value is the edit's own and travels in the flag")
	case !list && !entry && len(args) > 1 && settingsListKey(args[0]):
		key, o.replace, list = args[0], settingsUnique(args[1:]), true
	case !list && !entry && len(args) != 2:
		return userErr("settings set takes a key and a value")
	default:
		key = args[0]
		if !list && !entry {
			value = args[1]
		}
	}
	// A lifted key is the project's now (R15): no repository states it, whatever
	// --layer says, so the generic path refuses the write and prints the one
	// sentence C1 holds for the key, whose fix is the command that writes it in
	// its new home — `fugaro models use --layer project` for a model key,
	// `fugaro rigor set --repo` for a rigor one. It stands before the row is
	// looked up because the row is the family's, and the family's own sentence
	// sends a person to `fugaro models use … --layer repo`, which S4 refuses.
	// `settings unset` is untouched: removing the key from a repository's file
	// is the cleanup the sentence asks for, not a write of one into it.
	if k, ok := liftedKeyAt(key); ok {
		return userErr("%s", k.Why)
	}
	if lvl, craft, ok := levelEffortCraft(key); ok {
		if value == "" {
			value = "<effort>"
		}
		return userErr("agent.levels.%s.effort is retired: fugaro models use crafts.%s.effort %s", lvl, craft, value)
	}
	lookup := settingsWriteRow
	switch {
	case list:
		lookup = settingsWriteListRow
	case entry:
		// An entry write names the block, and the project layer's blocks have
		// no row of their own (D1175): settingsEntryRow builds the row from the
		// block's leaves and refuses it by the same sentences as any other.
		lookup = settingsEntryRow
	}
	row, err := lookup(key)
	if err != nil {
		return err
	}
	sel, lc, err := settingsAimedSelection(o)
	if err != nil {
		return err
	}
	if err := settingsCraftOutputFence(cmd, key, lc); err != nil {
		return err
	}
	// The stage account's own rule, before the target is resolved and before a
	// byte is read: a name this project does not declare, or one whose
	// allow_data_to covers fewer repositories than the project onboards, is
	// refused here with nothing attempted (settingsStageAccountRule).
	if err := settingsStageAccountRule(key, value, lc); err != nil {
		return err
	}
	target, err := settingsResolveTarget(cmd.Context(), row, o, lc, sel)
	if err != nil {
		return err
	}
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	// A sharded test has no generic write (R9, D3972): the value is a list of
	// mappings a scalar or a list of lines would overwrite, and the console's
	// editor round-trips that value, so the write is refused before the edit and
	// the file is named as the one to change by hand. It is asked here because
	// it is the document, not the key, that decides: a version-2 test written as
	// lines is the list this path does write.
	if leaf, ok := settingsCommandLeaf(target.keyPath); ok && (leaf == "test" || leaf == "build") && settingsShardedTest(old, target.keyPath) {
		return userErr("%s is a list of shards: settings set writes none; edit %s by hand", key, target.path)
	}
	// start is what the edit works on: the file, with the published block
	// written in where the file states none.
	start := old
	if seed := settingsSeedKey(key, target); seed != "" && !entry {
		if start, _, err = seedPublished(cmd.Context(), lc, target.path, old, seed); err != nil {
			return err
		}
		if key == "followup.trusted" && o.add != "" {
			if start, _, err = seedPublished(cmd.Context(), lc, target.path, start, key); err != nil {
				return err
			}
		}
	}
	mode := "set"
	// drops is whether a replacement takes an item away, which its one-line
	// account does not say.
	drops := false
	var newData []byte
	// removed is how a removal's own refusal names what it takes away, and
	// entryAddr is the entry an entry write is about, nil for every other write:
	// the two are what the checks below need from the edit. entryDoc is the same
	// write seen by the dry run, which is the only reader of the entry's own
	// members (D1164), and entryBlock is the block it lands in, which is what
	// says whether the entry is one member of a map and so a leaf key of its own
	// (settingsEntryLeafKey).
	var removed string
	var entryAddr *settingsEntryAddr
	var entryDoc *settingsEntryWrite
	var entryBlock settingsEntryBlock
	switch {
	case o.replace != nil:
		// Classified as the edit it amounts to: one new item is an addition.
		mode = "remove"
		have := settingsListIn(start, target.keyPath)
		// A label may hold a space; a path or a reviewer that does is a list.
		spaceless := key == "readonly_paths" || key == "git.pr.reviewers"
		for _, item := range o.replace {
			if slices.Contains(have, item) {
				continue
			}
			mode = "add"
			if item == "" {
				return userErr("an empty item names nothing")
			}
			// The console sends its text field as one argument, so a list
			// typed there would land as one item that matches nothing.
			// A merge rule is a sentence, commas and all.
			if key != "merge.rules" && key != "escalation.merge_rules" && settingsJoinedItems(item) || spaceless && strings.ContainsAny(item, "; \t\r\n") {
				return userErr("%s takes one argument per item, not one joined list; nothing was written", key)
			}
		}
		drops = slices.ContainsFunc(have, func(item string) bool { return !slices.Contains(o.replace, item) })
		newData = start
		if !slices.Equal(have, o.replace) {
			newData, err = yamledit.SetSequence(start, target.keyPath, o.replace)
		}
	case o.add != "":
		mode = "add"
		newData, err = yamledit.AddListItem(start, target.keyPath, o.add)
	case o.remove != "":
		mode = "remove"
		removed = quoteWord(o.remove)
		newData, err = yamledit.RemoveListItem(start, target.keyPath, o.remove)
		// These two publish an empty list as nobody; without it the published
		// one stands.
		if err == nil && target.layer == settingsLayerLocal && (key == "followup.trusted" || key == "verifier_accounts") &&
			yamledit.Changed(start, newData) && settingsListGoneOrEmpty(newData, target.keyPath) {
			newData, err = yamledit.SetEmptySequence(start, target.keyPath)
			removed = ""
		}
	case entry:
		block, ok := settingsEntryBlockOf(key)
		if !ok {
			return userErr("%s takes no entry: --add-entry and --remove-entry write the blocks an entry's own name addresses — a workflow's secrets, whose entries the name field names, and its commands.rerun_failed, whose members name themselves", key)
		}
		if block.kind == settingsEntryList && block.keyField == "" {
			return userErr("%s takes no entry: an entry is addressed by its key field, and this block's key field is `key` — a list of files and not a name — so no entry of it has one of the kind this pair writes (D1163 decides the key field and not the shape of it)", key)
		}
		var written settingsEntryWrite
		if len(o.addEntry) > 0 {
			mode = "add-entry"
			written, err = settingsEntryAdd(old, target.keyPath, block, o.addEntry)
		} else {
			mode = "remove-entry"
			removed = quoteWord(o.removeEntry[0])
			written, err = settingsEntryRemove(old, target.keyPath, block, o.removeEntry[0])
		}
		if err == nil {
			newData, entryAddr, entryDoc = written.data, &written.addr, &written
			entryBlock = block
		}
	default:
		newData, err = settingsCommandWrite(start, target.keyPath, value)
	}
	if err != nil {
		return userErr("%s: %v", key, err)
	}
	if !yamledit.Changed(start, newData) {
		newData = old
	}
	changed := yamledit.Changed(old, newData)
	if !changed && !o.dryRun {
		// Nothing to write and nothing to hold against the loader: a
		// document this Fugaro cannot read back is not this edit's doing,
		// and a no-op that refused on it would report the file's own state
		// as the fault of a command that was asked for no change at all.
		// The dry run is the exception: it answers with a document whatever
		// the edit turns out to be, and `changed` is one of its members.
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s already reads what was asked for\n", target.path, key)
		return nil
	}
	// The role the write needs, asked once the document has answered that there
	// is a write to make: the layer it lands in is the surface (a project-level
	// one takes admin at project scope, a repository's own file takes admin at a
	// scope covering it), and it is asked before the refusals about the
	// document's own content, because "you may not change this" is the answer a
	// caller needs before "this value is not one the loader reads".
	if err := settingsAccessWrite(cmd.Context(), lc, o, target, "fugaro settings set"); err != nil {
		return err
	}
	// A removal that leaves a sequence with no items is refused wherever it
	// happens: the loader tells an absent key from an empty one, and the two
	// mean different things. A map member's removal is not asked, because the
	// loader's own rules for the block answer it and those are the rules that
	// decide.
	listRemoval := mode == "remove" || (entryAddr != nil && entryAddr.keyField != "")
	if changed && removed != "" && listRemoval && settingsListGoneOrEmpty(newData, target.keyPath) {
		return userErr("removing %s would leave %s an empty list, and an absent key and an empty list mean different things: remove the key with `fugaro settings unset %s --layer %s` instead", removed, key, key, target.layer)
	}
	if err := settingsReparse(target, newData); err != nil {
		return err
	}
	// The workflow edit's own refusal (spec §3.7): a repository's commands and
	// image steps run as shell in every run of it, so a write into its
	// fugaro.yaml that moves one of them is the owner's own step whatever
	// command makes it — `settings set` on a concrete key exactly as
	// `workflow add|rm` and a layer publish are.
	if err := workflowExecutableGate(cmd, target, o, old, newData); err != nil {
		return err
	}
	oldValue, newValue := settingsValueIn(old, target.keyPath), settingsValueIn(newData, target.keyPath)
	if entryAddr != nil {
		// An entry write's own values are the entry's and not the block's: the
		// member or the mapping the edit is about, never the sequence around it.
		oldValue, newValue = settingsEntryIn(old, *entryAddr), settingsEntryIn(newData, *entryAddr)
	}
	// The widening check compares against the tighter of the file's own value
	// and what a run gets today; the document's `old` is the file's own value,
	// which is what a window shows the operator as the value being changed.
	//
	// A write that entered one of the project layer's blocks is classified as
	// the leaf key it wrote and not as the block it named (settingsEntryLeafKey,
	// D1165): the block is a shape and the member is the setting, so an entry
	// that raises or removes a cap meets the same fence the leaf's own spelling
	// meets. The entry's own value is the member's, which is what the fence
	// compares — the entry rendering above is for the window and the record.
	checked, checkedOld, checkedNew := row, oldValue, newValue
	if leafKey := settingsEntryLeafKey(key, entryBlock, entryDoc); leafKey != "" {
		if leafRow, _, ok := settingsWriteLookup(leafKey); ok {
			// The row keeps the key as written, as settingsWriteLookup's own
			// contract says: the fence reads the key it names.
			leafRow.Key = leafKey
			checked = leafRow
			checkedOld = settingsValueIn(old, append(slices.Clone(target.keyPath), entryDoc.entryKey))
			checkedNew = entryDoc.entryValue
		}
	}
	base := checkedOld
	if checked.Key == "pause.on_exhausted" {
		base = settingsValueIn(start, target.keyPath)
	}
	if settingsCeilingKey(checked.Key) {
		base = settingsCeilingBase(cmd.Context(), checked, checkedOld)
	}
	// The ladder's figures are the same "what a run gets today" question read
	// against the shipped table rather than the layers above the file
	// (settingsEscalationBase), so a first write into a file that states no
	// escalation block is a loosening like any other.
	if settingsEscalationFigureKey(checked.Key) {
		base = settingsEscalationBase(old, checked.Key, checkedOld)
	}
	// What the file leaves unstated is the node's to say, and a session is held
	// to that: offline, a tightening of a published value reads as a loosening
	// of the default.
	var unread bool
	if changed && orchestratorPolicyKey(checked.Key) && checkedOld == "" && settingsGateMarker(settingsWriteOwnTerminal(cmd)) != "" {
		if base, err = settingsPublishedCeiling(cmd.Context(), lc, checked.Key); err != nil {
			unread, base = true, settingsStrictest(checked.Key)
		}
	}
	typed, why := settingsTypedWrite(checked, base, checkedNew, mode)
	if !changed {
		// An edit that writes nothing asks for nothing: the real write prints
		// "already reads what was asked for" and demands no typed name, so the
		// dry run must not classify it as a widening either.
		typed, why = false, ""
	}
	// The rigor block is the one entry write the pure class above cannot always
	// reach: only `default` has a row of its own to be classified as
	// (settingsRigorFloorKey), and `areas` — the rules that are floors over a
	// path — does not, so settingsWriteLookup finds no row for
	// `layer.defaults.rigor.areas` and removing it would be judged by the block
	// and read as no widening at all. Where that class admits nothing, the block
	// is judged by the function the publish door judges it with (layerRigorRules,
	// D1026), over the two parsed layers: rules that leave are a floor this write
	// takes away, which is the owner's own step whatever member spells it.
	if !typed && entryBlock.kind == settingsEntryMap && settingsRigorBlockKey(key) {
		if rules := settingsRigorBlockRules(target, old, newData); len(rules) > 0 {
			typed, why = true, rules[0]
		}
	}
	// The two directions a coding agent's session may not make (D3425 as
	// amended), classified against the same base the typed form was: the fence
	// prints this sentence where no gate is read, and the gate judges it where
	// one is. An edit that writes nothing raises nothing, for the reason the
	// typed form is cleared above.
	keep := settingsAgentKeepRefusal(checked.Key, base, checkedNew, mode)
	if keep != "" && unread {
		keep = fmt.Sprintf("refusing %s: the published value cannot be read, so this write cannot be judged", safetext.Field(key))
	}
	if keep == "" {
		keep = settingsFollowupAgentRefusal(cmd.Context(), lc, target, row.Key, old, newData, settingsAimedAtTheProject(sel, lc), settingsWriteOwnTerminal(cmd))
	}
	if keep == "" {
		keep = settingsSamplingRefusal(checked.Key, target, old, newData)
	}
	// A ceiling no layer and no built-in default states has no figure to compare
	// the write against, so no direction can be read off it (settingsCeilingBase
	// answers "") — and it is exactly the write that may raise the cap every run
	// of the project starts under, which is why settingsChainCapFence refuses it
	// where no gate is read. Where this machine does publish the key, the class
	// is the keep's and the gate judges it like any other raise (F13).
	if keep == "" && base == "" && settingsCeilingKey(checked.Key) && settingsChainPublishes(writersTableStore(target.layer), checked.Key) {
		keep = fmt.Sprintf("refusing %s: this raises a budget nothing states, and a run's spend is the owner's to decide", safetext.Field(checked.Key))
	}
	// The reserved runs are the other class a session may not write, and the
	// one the fence no longer refuses by itself (AgentWrite admits every key
	// now): its sentence is the fall-back the fence prints where no gate is
	// read, and its presence is what makes the gate be asked for a repository
	// write, whose rule is the same sentence read into the record.
	reserved := settingsReservedRefusal(key)
	if !changed {
		keep, reserved = "", ""
	}
	refusal := keep
	if refusal == "" {
		refusal = reserved
	}
	var details []string
	edit := settingsEdit{
		Path:         target.path,
		Old:          old,
		New:          newData,
		What:         settingsSetWhat(key, settingsShownValue(mode, o, newValue)),
		Typed:        typed,
		TypedWhy:     why,
		AgentWrite:   true,
		AgentRefusal: refusal,
		AgentAimed:   settingsAimedAtTheProject(sel, lc),
		Kind:         target.kind,
		Command:      settingsWriteCommand("set", key, value, o, target.layer),
		Yes:          o.yes,
		Ask:          o.ask,
		Collect:      &details,
	}
	if drops {
		edit.Collect = nil
	}
	if o.dryRun {
		dry := &settingsDryRun{key: key, layer: target.layer, oldValue: oldValue, newValue: newValue, jsonOut: o.jsonOut}
		if entryDoc != nil {
			dry.operation, dry.entryKey, dry.entryValue, dry.entryFields =
				entryDoc.operation, entryDoc.entryKey, entryDoc.entryValue, entryDoc.entryFields
		}
		edit.DryRun = dry
	}
	// The gate is read where this command would ask, and --ask is one more
	// place: the flag has to speak about the marks — a refusal in a managed
	// project's session with no terminal, a sentence anywhere else — so the
	// read it needs is made even where the edit itself would have asked
	// nothing (--yes, or no terminal at all). The one class the read used to be
	// skipped for at the owner's own terminal was the widening the gate refused
	// outright; the gate refuses no widening now (settingsKeepRule is a
	// session's rule, and the owner standing at that terminal is not a
	// session), so there is no class left to skip and the owner's write is
	// recorded like every other.
	managed, gate, err := settingsManagedStep(cmd.Context(), lc, sel.Path, target, key, keep, reserved != "", old, newData, "settings set", settingsGateReads(cmd, o.yes, o.ask, false))
	if err != nil {
		return err
	}
	// The layer document's own two refusals (D1175, spec §4.2, §3.6), after the
	// gate and never instead of it: a managed project's gate refuses and records
	// its own answer for this document, and these are the sentences the project
	// whose marks prove nothing keeps. keep is handed over with them because a
	// write of 0 is the keep class's own direction (settingsLayerReservedGate).
	if err := settingsLayerGate(cmd, target, o, key, keep, old, newData); err != nil {
		return err
	}
	// The cap fence, after the gate and after the layer document's own refusals
	// and never instead of them (D1576): a write those controls refuse keeps
	// their sentence and, in a managed project, the gate's own record, and this
	// fence answers for the writes nothing else refuses — which is the whole of
	// what it is for. F13 is the case: today the gate refuses the class (its
	// allowlist holds neither `budget.*` nor `agent.max_*`, and refuses what it
	// does not hold), so the sentence a session reads there is the gate's; the
	// day D1545 makes that gate audit-only nothing refuses it, and without this
	// fence the write would land and the chain would publish a raise every run of
	// the project then lives under.
	//
	// It is before a byte is written and before the confirmation --ask puts back,
	// and for a dry run exactly as for a write: a dry run answers for the write,
	// so it is refused wherever the write would be (D1106, and the widening fence
	// above holds the same line). It is asked of the row the edit is classified as
	// — the leaf key of an entry write — because that is the key whose ceiling the
	// write moves.
	if changed {
		if err := settingsChainCapFence(cmd, checked.Key, base, settingsWriteCommand("set", key, value, o, target.layer), writersTableStore(target.layer)); err != nil {
			return err
		}
	}
	// --ask, once the marks are read: the sentence it prints, or the refusal
	// that stops the run before a byte is written (managed_ask.go). It is
	// after the gate's own admit and never instead of it.
	if err := askDecide(cmd.OutOrStdout(), askFlags{ask: o.ask}, managed.Managed, settingsEditConditions(cmd, edit)); err != nil {
		return err
	}
	edit.Managed = managed
	if err := applySettingsEdit(cmd, lc, edit); err != nil {
		return err
	}
	if o.dryRun {
		return nil
	}
	// The record is written after the write and for a write that happened: a
	// dry run applies nothing, and an edit that reached applySettingsEdit wrote
	// or was refused, so this call is the only one this command makes (D1014).
	if err := gate.recorded(cmd.Context()); err != nil {
		printSettingsDetails(cmd.OutOrStdout(), details)
		return err
	}
	return settingsChainDetails(cmd, lc, sel, target, checked.Key, o, strings.Join(details, ""), old, newData)
}

// settingsJoinedItems is whether item holds a comma outside a glob's braces.
func settingsJoinedItems(item string) bool {
	depth := 0
	for _, r := range item {
		switch r {
		case '{':
			depth++
		case '}':
			depth--
		case ',':
			if depth <= 0 {
				return true
			}
		}
	}
	return false
}

// settingsShownValue is what the What line shows after the arrow: the item a
// list edit adds or removes, since the whole list would be cut at one line.
func settingsShownValue(mode string, o settingsWriteOptions, newValue string) string {
	if o.replace != nil {
		return strings.Join(o.replace, ", ")
	}
	switch mode {
	case "add":
		return "add " + o.add
	case "remove":
		return "remove " + o.remove
	}
	return newValue
}

// settingsSetWhat is the sentence a write is announced with: the key and what
// it holds after the edit, cut at one line.
func settingsSetWhat(key, value string) string {
	v := oneLine(value)
	if r := []rune(v); len(r) > 80 {
		v = string(r[:80]) + "…"
	}
	return key + " → " + v
}

// runSettingsUnset is `settings unset`: remove the key from one layer so the
// layer below decides again, never writing a default in its place (spec §4.3).
// pruneEmptied removes the blocks an unset emptied: an empty test_selection
// still turns selection on, an empty known_failures or models is refused, and
// so is any empty block under the project layer's defaults.
func pruneEmptied(data []byte, path []string) ([]byte, error) {
	i := slices.IndexFunc(path, func(k string) bool { return k == "test_selection" || k == "known_failures" })
	if m := slices.Index(path, "models"); i < 0 && m > 0 && path[m-1] == "agent" {
		// The agent block goes too; a workflow's entry stays.
		i = m - 1
	}
	if path[0] == "defaults" {
		i = 0
	}
	if i < 0 {
		return data, nil
	}
	for n := len(path) - 1; n > i; n-- {
		var doc any
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return data, err
		}
		for _, k := range path[:n] {
			m, ok := doc.(map[string]any)
			if !ok {
				return data, nil
			}
			if doc, ok = m[k]; !ok {
				return data, nil
			}
		}
		if m, ok := doc.(map[string]any); doc != nil && (!ok || len(m) > 0) {
			return data, nil
		}
		var err error
		if data, err = yamledit.RemoveKey(data, path[:n]); err != nil {
			return data, err
		}
	}
	return data, nil
}

func runSettingsUnset(cmd *cobra.Command, args []string, o settingsWriteOptions) error {
	if err := settingsDryRunFlags(o); err != nil {
		return err
	}
	if err := settingsExecutableAgentRefusal(o); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == mobileEnabledKey {
		return userErr("%s has no unset: fugaro settings set %s false", mobileEnabledKey, mobileEnabledKey)
	}
	var err error
	if o.repoPath, err = repoArgPath(cmd.Context(), o.repo); err != nil {
		return err
	}
	if o.repo, err = repoArg(cmd.Context(), settingsAim(o.project, o.config), o.repo); err != nil {
		return err
	}
	if len(args) != 1 {
		return userErr("settings unset takes one key")
	}
	key := args[0]
	row, err := settingsUnsetRow(key)
	if err != nil {
		return err
	}
	sel, lc, err := settingsAimedSelection(o)
	if err != nil {
		return err
	}
	if err := settingsCraftOutputFence(cmd, key, lc); err != nil {
		return err
	}
	target, err := settingsResolveTarget(cmd.Context(), row, o, lc, sel)
	if err != nil {
		return err
	}
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	newData, err := yamledit.RemoveKey(old, target.keyPath)
	if err == nil && yamledit.Changed(old, newData) {
		newData, err = pruneEmptied(newData, target.keyPath)
	}
	if err != nil {
		return userErr("%s: %v", key, err)
	}
	if !yamledit.Changed(old, newData) && !o.dryRun {
		// The same order as the set path: a key that is not there is not a
		// write, so a document that does not read back is reported when a
		// write is actually asked for, not when nothing would change. The dry
		// run is the exception: it answers with a document whatever the edit
		// turns out to be, and `changed` is one of its members.
		fmt.Fprintf(cmd.OutOrStdout(), "nothing to unset: %s is not set in %s\n", key, target.path)
		return nil
	}
	// An unset that leaves the anchors alone would be undone by its own apply.
	if target.kind == settingsDocLayer && layerSeedsOver(cmd.Context(), lc, newData) {
		return userErr("%s is behind the published layer: run fugaro config pull, then this again", target.path)
	}
	// The same role question, in the same place, as the set path above.
	if err := settingsAccessWrite(cmd.Context(), lc, o, target, "fugaro settings unset"); err != nil {
		return err
	}
	if err := settingsReparse(target, newData); err != nil {
		return err
	}
	// The same refusal as the set path above: taking a key away moves the value
	// a run gets exactly as writing one does, and a command that is no longer
	// there is a change to what runs as shell like any other.
	if err := workflowExecutableGate(cmd, target, o, old, newData); err != nil {
		return err
	}
	oldValue := settingsValueIn(old, target.keyPath)
	typed, why := settingsTypedWrite(row, oldValue, "", "unset")
	if !yamledit.Changed(old, newData) {
		typed, why = false, ""
	}
	// The same two directions as the set path above, and the same sentence:
	// removing a cap hands the decision back to a looser layer, so a session
	// reads the keep refusal here rather than the typed one.
	keep := settingsAgentKeepRefusal(row.Key, oldValue, "", "unset")
	if keep == "" {
		keep = settingsFollowupAgentRefusal(cmd.Context(), lc, target, row.Key, old, newData, settingsAimedAtTheProject(sel, lc), settingsWriteOwnTerminal(cmd))
	}
	if keep == "" {
		keep = settingsSamplingRefusal(row.Key, target, old, newData)
	}
	reserved := settingsReservedRefusal(key)
	if !yamledit.Changed(old, newData) {
		keep, reserved = "", ""
	}
	refusal := keep
	if refusal == "" {
		refusal = reserved
	}
	edit := settingsEdit{
		Path:         target.path,
		Old:          old,
		New:          newData,
		What:         fmt.Sprintf("remove %s from %s", key, target.path),
		Typed:        typed,
		TypedWhy:     why,
		AgentWrite:   true,
		AgentRefusal: refusal,
		AgentAimed:   settingsAimedAtTheProject(sel, lc),
		Kind:         target.kind,
		Command:      settingsWriteCommand("unset", key, "", o, target.layer),
		Yes:          o.yes,
		Ask:          o.ask,
	}
	if o.dryRun {
		edit.DryRun = &settingsDryRun{key: key, layer: target.layer, oldValue: oldValue, newValue: settingsValueIn(newData, target.keyPath), jsonOut: o.jsonOut}
	}
	// The read and the flag's own sentence: the same pair, in the same order,
	// as the set path above (settingsGateReads is the condition both pass).
	managed, gate, err := settingsManagedStep(cmd.Context(), lc, sel.Path, target, key, keep, reserved != "", old, newData, "settings unset", settingsGateReads(cmd, o.yes, o.ask, false))
	if err != nil {
		return err
	}
	// The layer document's own two refusals, as on the set path above — and
	// with no sentence handed over: this path's removal reads the door's own,
	// because taking a reserved run out of the file the project publishes is the
	// layer's answer and not the fence's
	// (TestSettingsUnsetLayerRefusesAReservedKeyInASession).
	if err := settingsLayerGate(cmd, target, o, key, "", old, newData); err != nil {
		return err
	}
	if err := askDecide(cmd.OutOrStdout(), askFlags{ask: o.ask}, managed.Managed, settingsEditConditions(cmd, edit)); err != nil {
		return err
	}
	edit.Managed = managed
	if err := applySettingsEdit(cmd, lc, edit); err != nil {
		return err
	}
	if o.dryRun {
		return nil
	}
	if err := gate.recorded(cmd.Context()); err != nil {
		return err
	}
	if row.Key == settingsAllowedModelsKey && target.layer == settingsLayerLocal {
		fmt.Fprintln(cmd.OutOrStdout(), "a published list, if any, still applies: `fugaro project policy publish --remove-allowed-models` drops it")
	}
	return settingsChain(cmd, lc, sel, target, row.Key, o, old, newData)
}

// settingsChain is what a settings write owes once its change has landed
// (composite AP5, D1562, D1563, D1564, D1565): the steps the key's own row
// declares for the layer this write landed in, queued in this machine's own
// pending record and run in process, or left pending for `fugaro apply`.
//
// The steps are apply.WriteSteps' answer — the key's row plus the store the
// write landed in — and the after-write hook asks the same function for the
// same change, so what this command says it owes and what it runs cannot be two
// answers (D1561). Running them here rather than leaving the record for a later
// command is rule 1 of the composite design: a management command runs the
// follow-up steps that make its change live, and a person who wrote one setting
// runs nothing else.
//
// The record is written before the steps run and cleared of what ran
// afterwards, so a run that stops short leaves the steps owed (D1563) and a
// crash between the two leaves them owed as well. Clearing is
// ClearUnchanged's, over the copy read before the run: a step queued while the
// run was going stays owed (D1567).
//
// A checkout's `fugaro.yaml` is the one target that owes nothing and says so
// (D1564): the branch's merge is what makes it live, no step of this machine's
// can run before it, and nothing is pending.
func settingsChain(cmd *cobra.Command, lc *localcfg.Config, sel localcfg.Selection, target settingsTarget, key string, o settingsWriteOptions, before, wrote []byte) error {
	return settingsChainDetails(cmd, lc, sel, target, key, o, "", before, wrote)
}

// settingsChainDetails is settingsChain for a write that collected its detail
// lines: the hook takes them, and every path that does not reach it prints them.
func settingsChainDetails(cmd *cobra.Command, lc *localcfg.Config, sel localcfg.Selection, target settingsTarget, key string, o settingsWriteOptions, details string, before, wrote []byte) error {
	out := cmd.OutOrStdout()
	if target.layer == settingsLayerRepo {
		fmt.Fprint(out, details)
		fmt.Fprintf(out, "%s is written in %s: nothing is pending, because no step of this machine's can make it live — a checkout's file is live once the change is merged\n",
			safetext.Field(key), target.path)
		return nil
	}
	change := apply.Change{Kind: apply.Setting, Key: key}
	steps := apply.WriteSteps(change, writersTableStore(target.layer))
	if len(steps) == 0 {
		fmt.Fprint(out, details)
		// A key no step of this machine's serves — the local config's own keys,
		// the workspace member's pin — is live once the file is written, and
		// the write above is the whole of it. Nothing is recorded: a record
		// entry for a step that does not exist would be a debt nobody can pay.
		return nil
	}
	pending, err := apply.LoadPending(os.Getenv, lc.Name, lc.GCPProject)
	if err != nil {
		fmt.Fprint(out, details)
		return userErr("%v", err)
	}
	for _, step := range steps {
		pending.Add(apply.PendingStep{
			Step:       step,
			Project:    lc.Name,
			GCPProject: lc.GCPProject,
			Change:     change,
		})
	}
	if err := apply.SavePending(os.Getenv, lc.Name, pending); err != nil {
		fmt.Fprint(out, details)
		return userErr("%v", err)
	}
	if o.noApply {
		fmt.Fprint(out, details)
		// D1565: the change is saved and none of its steps ran, which is
		// D1563's sentence and the one command it names. The record above is
		// what makes that sentence true — `fugaro apply` reads it and runs
		// exactly these steps.
		applyKeptLine(out, steps)
		return nil
	}
	if err := runAfterWrite(cmd.Context(), cmd, afterWriteChange{Key: key, Store: writersTableStore(target.layer), Details: details, Before: before, After: wrote}); err != nil {
		// The steps stay queued, and the hook's own sentence says what
		// happened: the change is saved and it is not live. Its wording is the
		// contract's one helper (afterWriteNotLive, D2614), which every other
		// command's write ends on as well, so it is not respelled here.
		return err
	}
	after, err := apply.LoadPending(os.Getenv, lc.Name, lc.GCPProject)
	if err != nil {
		return userErr("%v", err)
	}
	after.ClearUnchanged(pending, steps...)
	if len(after.Steps) == 0 {
		after.LastApply = applyConfigStamp(sel.Path)
	}
	if err := apply.SavePending(os.Getenv, lc.Name, after); err != nil {
		return userErr("%v", err)
	}
	fmt.Fprintf(out, "applied %s\n", strings.Join(steps, ", "))
	return nil
}

// settingsCraftOutputFence keeps a craft's output limit the owner's own write,
// as its effort is: raising or removing it raises what a run may spend.
func settingsCraftOutputFence(cmd *cobra.Command, key string, lc *localcfg.Config) error {
	if !strings.HasPrefix(key, "crafts.") || lc == nil {
		return nil
	}
	return raiseOwnerOnly(cmd, "writing "+safetext.Field(key), ownerRaiseCommand(cmd, "", lc.Name))
}

// settingsChainCapFence is D1576's fence over the caps the chain publishes: in
// a coding agent's session, a write that may raise one is refused before it
// lands, whatever --no-apply says, so a later `fugaro apply` or `fugaro update`
// never publishes an agent-queued raise (F13).
//
// It is narrower than the widening fence and answers the case that one cannot:
// a ceiling key whose value no layer and no built-in default states has no base
// to compare a write against (settingsCeilingBase answers ""), so a first write
// of it is not classified as a widening at all — and it is exactly the write
// that may raise the cap, because nothing says what the cap is today. F2 closed
// the same hole for `agent.max_budget_usd` by giving it a built-in default to
// compare against; every other cap key has none, and `budget.per_run_usd`'s
// unset means the deployed ceiling, which this binary holds nowhere as a value.
// A write the chain would publish is a write every run of the project then
// lives under, so the class is the owner's own step in a session (D1552).
//
// Two conditions make it narrower than "every cap key": the write must land
// where the chain publishes (a checkout's `fugaro.yaml` owes nothing and is
// live once merged, D1564), and the base must be unreadable (a cap the layers
// above do state is classified by the widening fence, which refuses a raise and
// allows a tightening, and a tightening is what a session may do).
//
// It is asked after the managed gate and after the layer document's own
// refusals, and never instead of them (the caller says where and why): a key
// those already refuse — the reserved runs, and the layer's own executable
// keys — keeps the sentence and the record of the control that refused it, and
// this fence is the answer for the rest: the ceiling keys whose raise the keep
// rule cannot classify for want of a base. It holds where the gate
// admits and where there is no gate at all, which is what makes it a rule of its
// own rather than one read off the gate's verdict: an unmanaged installation's
// session has no marks to read and is refused here, and a managed project's
// session is refused here as soon as the gate stops refusing the class (D1545's
// audit-only gate, which is the state F13 is about).
//
// The refusal is raiseOwnerOnly's — the same one `budget set` answers with
// (D1542) — and the command it names is this invocation with the layer it
// writes, which is what the owner types themselves.
func settingsChainCapFence(cmd *cobra.Command, key, base, command string, store settings.Store) error {
	if base != "" || !settingsCeilingKey(key) {
		return nil
	}
	if !settingsChainPublishes(store, key) {
		return nil
	}
	return raiseOwnerOnly(cmd, fmt.Sprintf("writing %s, whose ceiling nothing here states: the write may raise it, and this machine publishes it to every run of the project", safetext.Field(key)), command)
}

// settingsChainPublishes is whether a write of this ceiling key lands where the
// chain publishes it (D1564): the whole of what makes an unstated ceiling this
// machine's to refuse rather than a checkout's own business. The fence above asks
// it too, so the write path's keep clause and the fence cannot disagree about
// which keys are that class.
func settingsChainPublishes(store settings.Store, key string) bool {
	return len(apply.WriteSteps(apply.Change{Kind: apply.Setting, Key: key}, store)) != 0
}

// settingsLayerReservedGate is config publish's reserved-run refusal
// (settingsLayerReservedRefusal, over its own layerReservedRuns) read over the
// key a project-layer edit names, in a coding agent's session.
//
// It is the layer file's own answer rather than the session fence's: this file
// decides which template every repository of the project runs under, so a session
// that reaches for its governance block, its budget or the agent's token reads
// the rule it hit — the sentence `fugaro config publish` answers with — instead
// of "run this yourself at your own terminal", which is what every other layer
// write in a session keeps. The owner's own terminal is untouched: a reserved
// key is exactly what those rows are for there, and the file is one they publish
// by hand (TestSettingsSetLayersGovernanceBlockIsAWideningThatAsksNothing).
//
// The diff comes first, as it does before the fence: a session that was refused
// reads what it tried to write. Nothing else of the edit happens — no backup, no
// write (SD9).
//
// keep is the sentence the caller's own classification handed the write, and it
// is the one direction this door hands back rather than refuses: a write of 0
// takes the cap away, which is `unset` spelled as a write (D1540), and that is
// the keep class's refusal wherever it lands — the fence prints it with the same
// diff this door would print. Every other value of a reserved run is this door's
// own sentence, which is what makes `settings set layer.governance.review_ratio
// 0` the class's and `... 0.9` the layer document's.
func settingsLayerReservedGate(cmd *cobra.Command, target settingsTarget, key, keep string, old, newData []byte) error {
	if target.kind != settingsDocLayer || settingsGateMarker(processTerminal()) == "" {
		return nil
	}
	if keep != "" && settingsValueIn(newData, target.keyPath) == "0" {
		return nil
	}
	refusal := settingsLayerReservedRefusal(key)
	if refusal == "" {
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s\n%s", target.path, settingsEditDiff(old, newData))
	return userErr("%s", refusal)
}

// settingsDryRunFlags refuses the flag combinations a dry run does not take.
// --dry-run and --ask answer different questions — one says what the edit would
// do, the other asks for the confirmations a write that is about to happen gets
// — so the pair is refused rather than resolved (D1106); --json is the dry run's
// own shape, and a caller that asked for a document must not silently get a
// table instead.
func settingsDryRunFlags(o settingsWriteOptions) error {
	if o.dryRun {
		if o.ask {
			return userErr("--dry-run and --ask answer different questions: a dry run confirms nothing and writes nothing, --ask is about the confirmations a write is given; name one")
		}
		return nil
	}
	if o.jsonOut {
		return userErr("--json is the dry run's document: pass --dry-run with it, or read the settings with `fugaro settings --json`")
	}
	return nil
}

// settingsDryRun is the classification a dry run answers with: the facts the
// write path has and the shape they are printed in. The classification itself
// is the edit's — Widening and Why are the values of the same settingsTypedWrite
// call that decides whether the typed name is demanded, so a key added to
// settingsCeilingKey or a list rule changed in settingsListSubset moves this
// document with no edit here (D1106) — and this type carries only what that
// call does not.
type settingsDryRun struct {
	key, layer         string
	oldValue, newValue string
	// operation, entryKey, entryValue and entryFields are the entry write's own
	// members (D1164): the operation that wrote the entry, the field it is
	// addressed by, that field's value and the members it carries beside it.
	// They are empty for every other write, and the document leaves an empty
	// member out — a scalar write's document is the shape version 1 always had.
	operation   string
	entryKey    string
	entryValue  string
	entryFields map[string]string
	jsonOut     bool
	// collect, when it is not nil, is where this edit's document goes instead of
	// the output: a run of several writes answers with one document that holds
	// every record, and the document is built by the caller that knows the run
	// (secrets set's records, secrets_expiry.go). The write path itself never
	// sets it, so every other dry run prints its document as it always has.
	collect *[]settingsWriteDoc
}

// document is the dry run's document for the edit it describes. changed is the
// write path's own comparison of the two byte strings — the same comparison
// that decides whether a write would happen at all — and the caller does not
// pass it, so a document cannot claim a change the write path did not see.
func (d settingsDryRun) document(e settingsEdit, changed bool) settingsWriteDoc {
	fields := make(map[string]string, len(d.entryFields))
	for field, value := range d.entryFields {
		fields[safetext.Field(field)] = safetext.Field(value)
	}
	return settingsWriteDoc{
		Version:     settingsWriteDocVersion,
		Key:         safetext.Field(d.key),
		Layer:       safetext.Field(d.layer),
		Path:        safetext.Field(e.Path),
		Changed:     changed,
		Widening:    e.Typed,
		Why:         safetext.Field(e.TypedWhy),
		Old:         safetext.Field(d.oldValue),
		New:         safetext.Field(d.newValue),
		Operation:   safetext.Field(d.operation),
		EntryKey:    safetext.Field(d.entryKey),
		EntryValue:  safetext.Field(d.entryValue),
		EntryFields: fields,
	}
}

// settingsWriteDocVersion is the dry run's document version (D848: members are
// only ever added within a version, and removing or retyping one bumps this
// number). schemas/settings-write.schema.json is the contract.
const settingsWriteDocVersion = 1

// settingsWriteDoc is what a dry run prints: what one edit would do, and the
// write path's own classification of it. It is the document a consumer draws a
// confirmation window from (D1106), so every member is one this CLI produced —
// the consumer computes nothing — and every string is printed through
// safetext.Field, because a key, a path and a value are as much the file's and
// the command line's as they are this program's.
//
// Refusal is empty in every document this CLI prints. A refusal is this
// program's own sentence with a non-zero exit and no document at all, which is
// what a consumer branches on (D1106, D1112), so nothing ever sets this member:
// it is written out because the shape is the contract, and a consumer reads it
// by name.
//
// Key is the one member this type writes for a single edit and leaves out of a
// run: a run of several records (Records) writes several keys, and a document
// that named one of them would answer a consumer asking whether it is about the
// edit it asked for with a key that is only one of what it did. Every document
// about one edit carries it and it is never empty there — schema's minLength —
// so the member means exactly what it always meant.
type settingsWriteDoc struct {
	Version  int    `json:"version"`
	Key      string `json:"key,omitempty"`
	Layer    string `json:"layer"`
	Path     string `json:"path"`
	Changed  bool   `json:"changed"`
	Widening bool   `json:"widening"`
	Why      string `json:"why"`
	Old      string `json:"old"`
	New      string `json:"new"`
	Refusal  string `json:"refusal"`
	// The entry write's own members (D1164). They are optional and only an
	// entry write produces them: version 1 may grow by members a document can
	// leave out, because the settings view the console draws its edit from pins
	// that version and reads the shape it has always read (D848).
	Operation   string            `json:"operation,omitempty"`
	EntryKey    string            `json:"entry_key,omitempty"`
	EntryValue  string            `json:"entry_value,omitempty"`
	EntryFields map[string]string `json:"entry_fields,omitempty"`
	// Records is a run's own member (S1): one document per record, in the order
	// the flags named them, and present only where a run of several writes
	// answers with one document rather than several. A document that has it
	// carries the run's own facts outside it and names no single key.
	Records []settingsWriteDoc `json:"records,omitempty"`
}

// writeSettingsWriteDoc prints the dry run's document: the versioned JSON
// document with --json, and the same facts as a table without it.
func writeSettingsWriteDoc(w io.Writer, doc settingsWriteDoc, jsonOut bool) error {
	if jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	return writeSettingsWriteTable(w, doc)
}

// writeSettingsWriteTable prints the document as the settings commands' own
// table shape, one row per member and in the document's own order: the two
// shapes carry the same facts or the table is a second contract, and a second
// contract is the one that drifts.
func writeSettingsWriteTable(w io.Writer, doc settingsWriteDoc) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "FIELD\tVALUE")
	for _, row := range [][2]string{
		{"version", strconv.Itoa(doc.Version)},
		{"key", doc.Key},
		{"layer", doc.Layer},
		{"path", doc.Path},
		{"changed", strconv.FormatBool(doc.Changed)},
		{"widening", strconv.FormatBool(doc.Widening)},
		{"why", doc.Why},
		{"old", doc.Old},
		{"new", doc.New},
		{"refusal", doc.Refusal},
		{"operation", doc.Operation},
		{"entry_key", doc.EntryKey},
		{"entry_value", doc.EntryValue},
		{"entry_fields", settingsEntryFieldsString(doc.EntryFields)},
	} {
		fmt.Fprintf(tw, "%s\t%s\n", row[0], row[1])
	}
	return tw.Flush()
}

// settingsEntryFieldsString renders the entry's members the one way a table cell
// carries them: the pairs sorted by field and comma-separated, the same spelling
// the document's own old and new carry an entry in.
func settingsEntryFieldsString(fields map[string]string) string {
	named := make([]string, 0, len(fields))
	for field := range fields {
		named = append(named, field)
	}
	slices.Sort(named)
	pairs := make([]string, 0, len(named))
	for _, field := range named {
		pairs = append(pairs, field+"="+fields[field])
	}
	return strings.Join(pairs, ", ")
}

// settingsListKey is whether key names a string list.
func settingsListKey(key string) bool {
	_, registry, ok := settingsWriteLookup(key)
	return ok && settingsHintListKeys[registry]
}

// settingsUnique is items with a repeat dropped, in the order given.
func settingsUnique(items []string) []string {
	var out []string
	for _, item := range items {
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

// settingsListIn is the string list at path, nil where there is none.
func settingsListIn(doc []byte, path []string) []string {
	items, _ := settingsNodeIn(doc, path).([]any)
	var out []string
	for _, item := range items {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

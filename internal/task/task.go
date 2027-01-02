// Package task defines the task spec handed to a Fugaro run (design §5.3).
package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/skillset"
	"github.com/dimipaun/fugaro/internal/tier"
)

var (
	runIDRE = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{4}$`)
	repoRE  = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)+$`)
)

// releaseVersionRE is the shape of the launcher's release (Spec.CLIVersion):
// a strict X.Y.Z with an optional "v", no pre-release or build suffix, each
// component bounded so a hostile value cannot overflow an int. It is the
// shape updatecheck.Valid and pluginwire's semverRE carry; this package
// cannot import updatecheck (it depends on this one), so the rule is
// repeated rather than shared, and VS5 compares the stamp with
// updatecheck.Newer, which reads the same shape.
var releaseVersionRE = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// BatchRE is the form of a task's batch label.
var BatchRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// BranchRE is the form of a Fugaro run's branch, fugaro/<run-id> or
// fugaro/<run-id>--<slug> (RunBranch): the only branch a follow-up may
// continue. The run ID is a fixed 20 characters, so no slug can name another run.
var BranchRE = regexp.MustCompile(`^fugaro/[0-9]{8}-[0-9]{6}-[0-9a-f]{4}(--[a-z0-9]+(-[a-z0-9]+)*)?$`)

// mutateTestRE is the form of the test a mutation check names (Mutate.Test):
// a Go test name, which is what `go test -run` is given. The runner quotes it
// with regexp.QuoteMeta before it does, so this is a shape rule about the
// ask rather than the only thing between a test name and that flag.
var mutateTestRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// EngineNameRE is the form of an engine's name (Spec.Engine): 1 to 32
// characters of ASCII letters, digits and '-' (D4131). It is config's own rule
// for a catalog key, which the local config, this package and
// schemas/task.schema.json all spell a name with, so the two cannot drift. A
// model ID carries '/' or '.', so the rule keeps a model out of a field that
// names a catalog entry. It is a shape rule and nothing more: a credential
// reference has the same shape — a Claude account name such as "acme-review"
// passes it — so what keeps a credential, or any value the catalog does not
// hold, out is the lookup against the published node (D4130), never this
// pattern.
var EngineNameRE = config.EngineNameRE

// ValidRunID reports whether id has a run ID's form, as Validate requires
// of run_id: check it before id names any object.
func ValidRunID(id string) bool { return runIDRE.MatchString(id) }

// BranchRunID returns the run ID a Fugaro branch names (the run that
// created it), and false for any other branch.
func BranchRunID(branch string) (string, bool) {
	if !BranchRE.MatchString(branch) {
		return "", false
	}
	return strings.TrimPrefix(branch, "fugaro/")[:runIDLen], true
}

const runIDLen = len("20060102-150405-abcd")

// Spec is the task spec stored as runs/<repo-slug>/<run-id>/task.json.
type Spec struct {
	Version int    `json:"version"`
	RunID   string `json:"run_id"`
	Repo    string `json:"repo"`
	Ref     string `json:"ref"`
	// BaseBranch is the base the launcher resolved from the layers below the
	// repository's own file (config.EffectiveBaseBranch: the local config's
	// repos.<r>.base_branch, else the project's base_branch, which a machine
	// whose own config sets none reads from the published policy node). The
	// runner uses it only when the fugaro.yaml at the ref does not set
	// git.base_branch itself — the file is layer 1 and always wins — so a
	// launch whose file names the base carries no field (omitempty) and its
	// spec is byte-identical to what a release before this one wrote.
	//
	// It is written only when the resolved value is not main, which is the
	// default the file's own resolution already falls back to: a field
	// carrying "main" would be a member every launch has, and every older
	// runner would refuse the spec outright (Parse decodes with
	// DisallowUnknownFields) over a value that changes nothing. The launcher's
	// skew gate (internal/cli's baseBranchSince) is what keeps even a
	// non-main value out of an old job's task: it omits the field and says so
	// on stderr rather than refusing the launch.
	BaseBranch string `json:"base_branch,omitempty"`
	Workflow   string `json:"workflow,omitempty"`
	Task       string `json:"task,omitempty"`
	// Title is the run's own job title, from fugaro run --title: the one
	// line every surface that names a run shows — fugaro watch's live,
	// queued and finished rows, the budget registry's entry, the title of
	// the pull request the run opens until the agent's own pr.md names
	// another, runs ls --json's row. Empty (the
	// common case, and every spec written before this release) means "the
	// task prompt's own first line", exactly the rule those surfaces
	// followed before the flag existed; TitleLine is that one rule, and no
	// surface derives the title itself any more.
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields), so the launcher
	// gates a launch that would set it (titlesSince, internal/cli/
	// recipes_skew.go) rather than let the run fail at bootstrap after the
	// task was written. A spec without a title is byte-identical to what
	// the previous release wrote, so the field costs nothing until the
	// flag is used.
	//
	// It is refused unless it is one non-empty line of at most
	// MaxTitleRunes runes with no control character in it (TitleProblem,
	// applied by the launcher and by Validate below): it becomes a
	// terminal line and a pull request's title, and neither may be forged
	// by the text of a title.
	Title string `json:"title,omitempty"`
	// PlanTask is the plan task this run works on, from fugaro run
	// --plan-task: the id of one task in one plan, as the plan's own graph
	// artifact spells it ("setup-wizard/W1.3"; a plan under docs/plans/ is
	// a two-segment plan id, so its tasks are three segments). It is the
	// join key between a run and a node of the plan's dependency graph
	// (console dependency graph plan, decision GD5): the console matches a
	// run to a node by it, and by nothing else, since a title is free text
	// and not unique.
	//
	// It is a DISPLAY-ONLY join hint (the plan's constraint C3). It is
	// shape-checked (PlanTaskProblem, applied by the launcher and by
	// Validate below), length-capped, never joined into a path and never an
	// authorization input: no policy, admission, budget or grant rule reads
	// it, and a run's claim about it changes no other node's readiness. A
	// job can claim any task it likes — the abuse this field allows is
	// state spoofing in a display, and the plan answers that by scoping the
	// join to the plan's own repository (GV1.6), not by trusting this text.
	//
	// Empty (the common case, and every spec written before this release)
	// is no claim at all, and writes no field, so a spec from a launch
	// without --plan-task is byte-identical to what the previous release
	// wrote, and a runner that has never heard of the field still reads it.
	// A task that carries one needs a runner that knows it: Parse decodes
	// with DisallowUnknownFields, so an older runner refuses the whole
	// spec — the skew every new task field has, and the reason launch.json,
	// which its readers decode without that refusal, is not enough on its
	// own for a run's own record of it.
	PlanTask string `json:"plan_task,omitempty"`
	// External is the ticket this run's work item came from outside Fugaro
	// with, as the daemon's own state carries it
	// (orchestrator.WorkItem.External): `github:<owner>/<repo>#<n>`, one
	// issue, lower-case as the installation's own App answers a repository
	// name. It is what the pull request of a run for such an item names so
	// a merge closes that issue — `Fixes <owner>/<repo>#<n>` for another
	// repository's, `Fixes #<n>` for the run's own (B5, the runner half
	// that reads this field, D2727) — and it is the whole of what a run may
	// know about the ticket: the item carries no body, and the field is a
	// reference rather than text to follow.
	//
	// No flag writes it and no person types it: the daemon's launcher is
	// its only writer, and it copies the id off an item the orchestrator's
	// own validation admitted (internal/orchestrator's externalRE is the
	// shape rule, applied where the id is written and again where the node
	// is read), so the field here is a copy and not a second rule. Empty
	// (the common case, and every spec written before this release) writes
	// no key, so the spec is byte-identical to what the previous release
	// wrote.
	//
	// A task that carries one needs a runner that reads it: Parse decodes
	// with DisallowUnknownFields, so a runner older than the release that
	// ships the field refuses the whole task at bootstrap. Unlike the plan
	// task, the daemon drops it there rather than refusing the launch
	// (internal/cli's externalSkew): what is lost is one `Fixes` line, and
	// the approved attempt is worth more than the link.
	External string `json:"external,omitempty"`
	Branch   string `json:"branch,omitempty"`
	// RunBranch is the one branch this first run owns, written by the launcher
	// (RunBranch) and minted into the run's identity by the credentials service.
	// Parse decodes with DisallowUnknownFields, so a runner older than the
	// release that ships the field refuses the task at bootstrap: the loud
	// failure is accepted (D4827).
	RunBranch string `json:"run_branch,omitempty"`
	// Draft keeps the run's pull request a draft on request (fugaro run
	// --draft). An older runner refuses the task for the unknown field (D4828).
	Draft       bool   `json:"draft,omitempty"`
	PR          int    `json:"pr,omitempty"`
	PreviousRun string `json:"previous_run,omitempty"`
	// PreviousRunNewest says the launcher read the pull request's runs and found
	// none newer than PreviousRun. PreviousRun is the last run that pushed, so a
	// newer one may have failed and pushed nothing; absent means not known. An
	// older runner refuses the task for the unknown field (D4827).
	PreviousRunNewest bool `json:"previous_run_newest,omitempty"`
	// Resumes is the run whose pause this one picks up
	// (runstore.PauseMemberResumes, docs/model-credentials-routing): the run
	// that suspended itself on this pull request, whose pause.json names the
	// stage it was in, the session it saved and the commit it pushed, and
	// where this run enters rather than at the first stage (R18, D3185).
	//
	// A resumed run is also a follow-up of the run it continues — branch and
	// previous_run are the same run's, and pr is its pull request when it had
	// one — and Validate holds the two together: the chain link is what
	// carries the chain's remaining budget into the resumed run (D1045 to
	// D1047, internal/runner/policy.go), and a task whose two members named
	// different runs would continue one chain and read another run's pause.
	// The member itself is what says a run resumes rather than works: a
	// follow-up carries none and starts its own work, exactly as it always
	// has.
	//
	// The orchestrator's launcher is its only writer, and only for a run the
	// credentials service recorded as paused: nothing else may ask to resume
	// one (R19, D3189). Empty (the common case, and every spec written before
	// this release) writes no key, so a spec without one is byte-identical to
	// what the previous release wrote. A task that carries one needs a runner
	// that reads it: Parse decodes with DisallowUnknownFields, so a runner
	// older than the release that ships the member refuses the whole task at
	// bootstrap.
	Resumes string `json:"resumes,omitempty"`
	// OwnerRuled is the repository owner's ruling this follow-up was launched
	// with (OD1, fugaro run --owner-ruled): their answer to the findings a run
	// on the pull request left for them, which no code change could settle.
	// The runner appends it to the follow-up's brief verbatim — it is the
	// owner's own words and the whole reason the run exists — and echoes it
	// onto the run's record, so a reader can see what the run was told.
	//
	// Empty (the common case, and every spec written before this release) is
	// no ruling at all, and the field is written only when the flag is given.
	// A launcher refuses a follow-up on a pull request whose last run stopped
	// waiting on owner decisions unless this carries one, so the blind loop
	// that spent the runs in the first place cannot start again: a reviewer
	// that finds the same finding twice is a run nobody asked for.
	//
	// It is bounded (MaxOwnerRuledBytes) and must be text a terminal and a
	// prompt can carry: a control character other than a newline or a tab is
	// refused by Validate, since the ruling ends up in a brief and in a run
	// record, and neither may be forged by the text of a ruling.
	OwnerRuled  string    `json:"owner_ruled,omitempty"`
	Overrides   Overrides `json:"overrides"`
	RequestedBy string    `json:"requested_by,omitempty"`
	Batch       string    `json:"batch,omitempty"`
	// Recipe is the task loop the launching CLI resolved. Nil on a first run
	// leaves the choice to the runner (agent.recipe at the ref, else default);
	// nil on a follow-up is default.
	Recipe *Recipe `json:"recipe,omitempty"`
	// ReviewPRs is set only for a mode: review recipe (design generic-tool
	// §3.6, G12): the pull requests to review, 1 to 4, in launch order.
	// Mutually exclusive with Branch/PR/PreviousRun (review mode never
	// continues a pull request of its own); the runner refuses a mismatch
	// against the resolved recipe's mode either way (defense in depth: a
	// CLI older than this one, or a hand-built task, could set either
	// alone). The one exception: a merge judge (mode: evaluate) names exactly
	// one, so that its identity may sign its verdict; it checks out no head.
	ReviewPRs []int `json:"review_prs,omitempty"`
	// ContextRepos are the repositories this run READS and never writes,
	// from fugaro run --context: one to MaxContextRepos owner/name paths,
	// each of which the project's published allow_repos has admitted (plan
	// task C5a; D613's read-only rule, reconciliation-image-setup D652).
	// The runner clones them outside the work tree and the prompt names
	// them as reference; nothing copies one into the run's own repository
	// and nothing the run commits can reach one.
	//
	// It is written only when the flag names one, so a spec from a launch
	// with no --context is byte-identical to what the previous release
	// wrote, and every spec written before this field reads the same. A
	// spec that carries one needs a runner that knows the field: Parse
	// decodes with DisallowUnknownFields, so an older runner refuses the
	// whole task rather than run it without the repositories — which is
	// why the launcher gates such a launch on the job image
	// (internal/cli's contextReposSince) instead.
	//
	// Each entry is held to ContextReposProblem's rule, which is
	// CanonicalRepo's own: a repository the policy can admit is a
	// repository a task may name, and a name spelled another way (a URL, a
	// ".git" suffix, a "." or ".." element) is refused here rather than
	// resolved by a reader that would have to guess which repository was
	// meant.
	ContextRepos []string `json:"context_repos,omitempty"`
	// ChangeSet is the change set this run is a member of (fugaro run
	// --change-set, plan task D1; reconciliation-image-setup D613 step 2,
	// D616, D642): the set's ID and the whole member list, which the one
	// launch that created every member run wrote into each member's task.
	// Membership is fixed there and read from here — the settle step acts
	// only when every member lists the same set — so a task file that names
	// a set is a member of that set and nothing else can make it one. A
	// task file is writable by launchers and by runs of the same repository
	// (SECURITY.md), so a member can stall a set but cannot widen one unseen
	// (D642, T5): this block is a coordination record, never an
	// authorization input.
	//
	// It is written only when the launch named one, so a spec from a launch
	// without --change-set is byte-identical to what the previous release
	// wrote, and every spec written before this field reads the same. A
	// spec that carries one needs a runner that knows the field: Parse
	// decodes with DisallowUnknownFields, so an older runner refuses the
	// whole task rather than run it as an ordinary one — which is why the
	// launcher gates such a launch on the job image (internal/cli's
	// changeSetSince) instead.
	ChangeSet *ChangeSet `json:"change_set,omitempty"`
	// ProjectLayer is the project layer the launching CLI read
	// (docs/layered-config/spec.md §8): its exact text, which the runner
	// resolves fugaro.yaml against. Nil: none. A runner before 0.6.0
	// refuses an unknown field, so fugaro run's own launch-time image gate
	// (checkImageSince, layered-config plan Task 11) refuses the launch
	// before this field is ever set, rather than let a stale runner reject
	// it after the fact. Nothing in this package enforces that; a launch
	// this field reaches has already passed that gate.
	ProjectLayer *ProjectLayer `json:"project_layer,omitempty"`
	// OAuthToken is the named Claude account (config.ClaudeAccountNameRE,
	// at most config.MaxClaudeAccountNameLen characters, never
	// config.DefaultClaudeAccount itself — "" means that — and never the name
	// the bundle reserves, config.ReservedClaudeAccountName) this run holds
	// (docs/named-oauth-tokens/spec.md): the Claude account the credentials
	// service served, and, for a mixed-credential run, the one Claude
	// account its review and adversarial stages are served by, beside the
	// provider key the gateway holds (docs/mixed-credentials/spec.md §11).
	// Both are the account whose job variant the run is on, which is the job
	// that mounts its token, so a reader outside this binary reads it as the
	// run's own account either way. A runner before namedTokensSince refuses
	// the field, since it is new and this package's decoder disallows unknown
	// fields; the launching CLI checks the job's build record first, as it
	// does for ProjectLayer.
	OAuthToken string `json:"oauth_token,omitempty"`
	// CompressionOff, when true, disables agent.compression for this run
	// only, overriding fugaro.yaml (fugaro run --no-compression;
	// docs/headroom-compression/spec.md §4's deliberately one-directional
	// override: there is no field and no flag to force compression *on*,
	// only off). A runner before compressionSince refuses the field, since
	// this package's decoder disallows unknown fields, which is why the
	// launcher gates every launch whose task carries it. --no-compression
	// writes it only when there is compression to turn off, so a launch
	// with nothing to override carries no field and stays byte-identical
	// to what the previous release wrote; a follow-up (--pr) and a --retry
	// inherit it from the run they continue, so they carry it whether or
	// not the repository still turns compression on, and the gate is
	// judged on the field for that reason rather than on the flag.
	CompressionOff bool `json:"compression_off,omitempty"`
	// Mode is the recipe's mode, written by the launcher from the recipe it
	// resolved ("artifact" and "evaluate" today; implement and review write
	// nothing, so every existing spec is byte-identical to what the previous
	// release wrote). The runner cannot read the recipe before it reads the
	// configuration, so the spec is what selects the shape at bootstrap —
	// exactly as ReviewPRs does for mode: review — and the resolved recipe
	// is cross-checked against it afterwards, both ways.
	//
	// An EMPTY Mode is a real case and not a default to the implement
	// path: the launcher leaves the recipe to the runner when it cannot
	// resolve one (runnerChooses, internal/cli/run.go), so the spec carries
	// no mode at all and the runner reads agent.recipe at the ref. The
	// runner's rule is "this Mode when set, the resolved recipe's mode when
	// not" — never "empty means implement". A runner before 0.8.0 refuses
	// the field outright (Parse disallows unknown fields), so the
	// launcher's own image gate refuses an artifact launch before this
	// field is ever set at such a job.
	Mode string `json:"mode,omitempty"`
	// ReviewClass is the launcher's marker that admits a run to the
	// review-only job variant without being a review (docs/troubleshoot-cloud
	// D2411): the cloud tier of `fugaro troubleshoot` writes it, because the
	// recipe that tier runs is mode: artifact (D2402) while the job it must
	// run on is the variant whose container mounts no App key and no Claude
	// token (D2403). The runner's own class marker is this spec's Mode alone
	// (runClass, internal/runner/projectjob.go), so without the field such a
	// run is a coding-class run: the variant's two doors on the credential
	// halt it at bootstrap, and its model call would not take the review
	// class's path through the credentials service.
	//
	// It never overrides the mode — a spec whose mode is review is a review
	// whatever this field says — and Validate refuses it unless the mode is
	// recipe.ModeArtifact. Setting the field alone is not enough to be a
	// diagnosis: the runner refuses a spec that carries it against a resolved
	// recipe holding no diagnose step (resolveRecipe, internal/runner/
	// runner.go), which is the half this decoder cannot see, since the recipe
	// is not resolved here. The real protection is that one launcher writes
	// the field: no repository's fugaro.yaml sets it and no flag does.
	//
	// The field is additive, and a runner before the release that reads it
	// refuses the whole spec (Parse decodes with DisallowUnknownFields), so
	// the launcher gates a launch that would set it on the job image — the
	// step kind's own gate, which the recipe that needs this marker carries
	// anyway (internal/recipe's UsesDiagnose) — rather than let it be
	// rejected after the fact.
	ReviewClass bool `json:"review_class,omitempty"`
	// Rigor is the mode the run's own launcher asked for (fugaro run
	// --mode, docs/rigor-modes implementation-plan T1.6): the narrowest rank
	// of the mode's order, so it settles the level the run's layers resolve
	// whether it asks for more or for less (LD3). What holds a lowering back
	// is a review floor, which sits outside every layer and is a review level
	// rather than a mode (LF5); the request's own rank no longer does. "" asks
	// for none: every spec written before this release, every first run that
	// passes no flag, and every follow-up whose pull request recorded no mode
	// the reader may trust. The resolution then falls to the layers alone,
	// exactly as it did before the flag existed.
	//
	// A --pr follow-up is the one launch that writes this field without a
	// flag: it keeps the mode the runs on its pull request recorded and may
	// only raise it (T5.2), so the launcher asks for that mode on the
	// follow-up's behalf. A recorded hotfix is not a mode it keeps — hotfix is
	// off the axis, an operator's own mode (D12) — so a record carrying one
	// leaves the field empty, like any other record that imposes nothing.
	//
	// A mode a launch carried from a record rather than one its caller typed —
	// the follow-up's, and the parent run's that a filing launcher writes into
	// a task of its own (internal/cli's followUpsParentMode, D1844) — is
	// raise-only against the layers too, which is what RigorCarried reports
	// and what the resolver holds it to (rigor.Request.Carried, LF5 §3a): the
	// carry says where the work was left, never that this run may run below
	// the configuration its repository has since resolved.
	//
	// It is called rigor and not mode because Spec.Mode is already taken: it
	// is the *recipe's* mode (implement, review, artifact), a different
	// question with a different vocabulary, and a spec that wrote this one
	// under `mode` would be read as a recipe by a runner that resolves one.
	// The runner reads it as rigor.Request.Mode, and the record keeps the
	// answer under the record's own `mode` field (D24).
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields), so the launcher gates
	// a launch that would set it (rigorRequestSince, internal/cli/
	// recipes_skew.go) rather than let the run fail at bootstrap after the
	// task was written — a follow-up that keeps a mode included, though it
	// passed no flag. A spec that carries neither field is byte-identical to
	// what the previous release wrote, and is never gated.
	//
	// The vocabulary is closed (D20): a value outside it is refused by
	// Validate below, by the launcher before it writes anything, and by the
	// resolver's own Known — a near miss is a launcher's bug, not a run's
	// opinion about its own rigor.
	Rigor rigor.Rigor `json:"rigor,omitempty"`
	// Paths are the paths the run declares it will touch (fugaro run --path,
	// repeatable): D22's first moment, where the area rules are matched
	// before any of the work is done. Nil for every launch that declares
	// none, which is the common case and the one D22 describes as "a run
	// that declares no path starts at its repository's value".
	//
	// They are the launcher's own claim about its work, so they decide
	// nothing on their own: the runner matches them against the areas the
	// base branch's configuration declares (rigor.Select) and a path that
	// matches nothing changes nothing. Each is bounded and non-blank below,
	// since every one of them is matched against every rule.
	Paths []string `json:"paths,omitempty"`
	// Promote is the area this run raises to a higher level: the promote
	// task of docs/rigor-modes/levels-spec.md §4 (LD6, fugaro run
	// --promote, docs/rigor-modes/levels-reconciliation.md §3b item 12). A
	// promote run reads the area's own backlog items and the area's code,
	// works at the level its rigor request names, and closes the items it
	// pays down (D31, reconciliation §3b item 12e). Nil for every launch
	// that is not a promote run, which is every launch before this release
	// and every one that passes no --promote.
	//
	// The block carries what the launcher resolved about the area — its
	// name and this repository's part of it — and nothing else. The level
	// rides Spec.Rigor, which is the request the launcher's own --mode wrote
	// and the resolver already holds; a promote run with no level is refused
	// by Validate below, because the level is the whole of what the run
	// changes about the area.
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields), so the launcher gates
	// a promote launch on the job image (internal/cli's promoteSince) rather
	// than let the run fail at bootstrap after the task was written. A spec
	// without it is byte-identical to what the previous release wrote.
	Promote *Promote `json:"promote,omitempty"`
	// Inputs are the files the launching CLI attached (fugaro run
	// --attach; design artifact-runs.md §4): what it uploaded, under
	// runs/<slug>/<run>/inputs/<name>, with the size and the hash it read
	// on the way up. Nil for every launch that attached nothing, so a spec
	// this release writes for a launch without --attach is byte-identical
	// to what the previous release wrote.
	//
	// It is only meaningful to a mode: artifact run: the runner refuses a
	// task that carries inputs under a resolved recipe of another mode
	// (design §8.2), and the launcher refuses --attach unless the launch
	// resolves to an artifact recipe. A runner before this field refuses
	// the spec outright (Parse disallows unknown fields), which is why the
	// launcher's image gate refuses an --attach launch at such a job before
	// this field is ever set (plan P9).
	Inputs []InputFile `json:"inputs,omitempty"`
	// DigestRuns is the manifest of a report run (task-governance T3.6): the
	// run IDs of the records the digest step may read, which the launching
	// CLI listed from this repository's own prefix. Nil for every launch
	// that is not a report run, so a spec this release writes for one is
	// byte-identical to what the previous release wrote.
	//
	// It is the launcher's list and nobody else's: the job reads each named
	// record by name and never lists (a list is a bucket-level call the
	// per-repository grant cannot hold, docs/bucket-iam/spec.md), so this
	// field is what decides which records a run reads — the reason T3.6 is
	// reviewed as a security change. The runner reads the IDs of its own
	// repository's prefix only, whatever this list says (G2).
	//
	// It is accepted only with a recipe whose first step is digest (Validate,
	// RecipeUsesDigest): the digest step is the only reader, so a manifest
	// under any other recipe names records for a loop that never reads them.
	// A runner before this field refuses the spec outright (Parse disallows
	// unknown fields), which is the skew every new task field has.
	DigestRuns []string `json:"digest_runs,omitempty"`
	// Reports are the stored run reports a commit run carries (periodic-reviews
	// R9, E5/D2754): what the launcher listed from the project's stored reports
	// — reports/<slug>/<YYYY>/<key>.md for a repository's report and
	// reports/<YYYY>/<key>.md for the project's aggregate — and uploaded under
	// runs/<slug>/<run>/reports/<name>, each with the size and the hash it read
	// on the way up, which the commit_reports step downloads by name, verifies
	// and writes into the folder the project designates. Nil for every launch
	// that commits no report, so a spec this release writes for one is
	// byte-identical to what the previous release wrote.
	//
	// It is a member of its own rather than part of Inputs, and that is
	// load-bearing: a report object is never a recipe input, so the --attach
	// caps (DefaultInputFiles, DefaultInputBytes, DefaultInputTotalBytes) and
	// their artifact-recipe gate stay exactly what they are, and a commit run
	// refuses --attach while an --attach launch refuses this recipe (R16).
	// Each name is a name of the mirror's own shape, which the step checks
	// before it writes anything — task.InputNameProblem admits a dot-prefixed
	// name on purpose (an input lands under the git-excluded inputs/) and this
	// step commits the path it writes, so the two rules are not one.
	//
	// It is accepted only with a recipe whose first step is commit_reports
	// (Validate, RecipeUsesCommitReports): that step is the only reader, so
	// objects under any other recipe name reports a loop that never reads them.
	// A runner before this field refuses the spec outright (Parse disallows
	// unknown fields), which is the skew every new task field has.
	Reports []InputFile `json:"reports,omitempty"`
	// Tier is the expectation tier of this run (docs/task-governance spec.md §3,
	// plan T8.1): what the run is expected to cost and take, which selects one
	// tier of fugaro.yaml's governance.tiers. "" is untiered — every spec
	// written before this release and every launch that attaches no tier — and
	// an untiered run has no expectation to be held to.
	//
	// The vocabulary is closed (internal/tier): a value outside it is refused
	// by Validate below, because a near miss is a launcher's bug rather than a
	// run's opinion about its own size. `fugaro run --tier` is the launcher
	// that writes it, and a --pr follow-up carries the tier the run it follows
	// recorded (plan T8.1b). A runner before the release that reads this field
	// refuses the whole spec (Parse disallows unknown fields), the skew every
	// new task field has, so a launch carrying a tier is gated on an image
	// that has it (governanceSince) the way rigor's own fields are
	// (rigorRequestSince).
	Tier tier.Tier `json:"tier,omitempty"`
	// ExpectedScope is roughly which files or areas the run is expected to
	// touch (spec.md §3's expectation envelope). It is paths and not prose:
	// nothing here reaches a prompt, and each entry is bounded and non-blank
	// the way Spec.Paths is, because a hand-written task.json is what can make
	// the list arbitrarily long. Nil for every launch that declares none, which
	// today is every launch: unlike Tier above, no launcher writes it yet.
	ExpectedScope []string `json:"expected_scope,omitempty"`
	// AB is the pair block of a sampled launch (docs/model-ab-testing, D550):
	// which pair this run belongs to, which arm it is, and, for a challenger,
	// the coder model and the fact that it never publishes. Nil for every
	// launch that was not sampled, which is every launch today — nothing
	// samples yet, since the launcher's planner is A3.3 — so a spec without
	// one is byte-identical to what the release before this field wrote.
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields), which is the
	// fail-closed behaviour a pair relies on: an older runner refuses a task
	// carrying `ab` rather than running a challenger as a publishing run.
	// That skew is why the launcher gates a sampled launch on a job image
	// that has the field (A3.3) instead of letting the run fail at bootstrap
	// after the task was written.
	AB *AB `json:"ab,omitempty"`
	// Author is who the launch says its commits are authored by (D604):
	// the person who launched the run, filled by the launcher (A2b) and
	// written into the agent's git environment as GIT_AUTHOR_NAME and
	// GIT_AUTHOR_EMAIL (A3).
	//
	// Nil for every launch that names nobody — which is the common case and
	// every spec written before this field: the launcher writes it only when
	// the repository sets git.author: launcher and its own local identity is
	// an address (A2b), and A3 then leaves the committer and the author as
	// the run's own identity. A spec without it is byte-identical to what
	// the release before this field wrote, so nothing is gated on it.
	//
	// It is a claim (D604) and this package enforces nothing beyond its
	// shape (AuthorProblem): a launcher may write any address here, and git
	// will write it into history.
	Author *Person `json:"author,omitempty"`
	// ReviewLevels is what the launch asks each review level to do
	// (docs/review-levels-ab-jobmax, D724): which model runs it, at which
	// effort, whether it runs at all, and what it is asked to focus on. Nil
	// for every launch that asks nothing, which is every launch until the
	// flag that writes it lands (L1.2), so a spec without the block is
	// byte-identical to what the release before this field wrote.
	//
	// The block is written by the launcher and read here, so it is held to
	// config.ReviewLevels.Validate's rules, applied by Validate below: an
	// effort outside config.Efforts — the only refusal there is, since
	// Claude Code warns and falls back to its default for the flag and
	// drops the environment variable and the settings key in silence — a
	// focus over its bound or carrying a control, bidi or other invisible
	// character, and the level's own switch — `none: true`, or its model
	// named none — beside another key. The decode above is strict about it
	// too: DisallowUnknownFields covers every object around a level, and a
	// level block checks its own keys (config.LevelSetting.UnmarshalJSON,
	// which decodes the block itself), so an unknown key inside a level
	// refuses the whole spec either way.
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields), so the launcher gates
	// a launch that would set it (reviewLevelsSince, L1.2) rather than let
	// the run fail at bootstrap after the task was written.
	ReviewLevels *config.ReviewLevels `json:"review_levels,omitempty"`
	// Mutate is the mutation check the launch asked for (fugaro review
	// --mutate <file:test>, docs/cloud-senior-review D885): the file in the
	// reviewed head the reviewer would flip and the test that must kill it,
	// run by the review job's own runner. At most one, and only for a review
	// run of one pull request — the check runs repository code from the head
	// in a subprocess of its own (D891(a)), which is a review job's business
	// and no other stage's, and one worktree holds the whole review only when
	// one pull request was resolved. Nil for every launch that asks nothing,
	// which is every launch until the flag that writes it lands (CSR2).
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields). No launch writes the
	// field yet: the command that would is CSR2's, and the launcher-side gate
	// it needs — the `…Since` constant that refuses a job image whose runner
	// predates the release, internal/cli/recipes_skew.go's shape — is CSR6's,
	// so there is no such constant to name here yet and nothing today that
	// could be gated. The gate lands with the flag, before any launch can
	// write the field.
	Mutate []Mutate `json:"mutate,omitempty"`
	// FollowUpOf is the run a triage follow-up was filed from
	// (docs/post-review-triage, decision D1843): the parent run's ID and the
	// keys of the deferred findings this task was filed for. The CLI writes
	// it out of the parent's own record — a job writes only its result
	// record and never files a follow-up (F6, F24) — and nothing in a run
	// reads it: it is how a later reader tells work a run left behind from
	// work somebody asked for.
	//
	// Nil for every task that is not one of those, which is the common case
	// and every spec written before this field, so a spec carrying none is
	// byte-identical to what the release before it wrote and is still read
	// by a runner that has never heard of the field. A task that carries one
	// needs a runner that knows it: Parse decodes with DisallowUnknownFields,
	// so an older runner refuses the whole spec — the skew every new task
	// field has, and the reason a launch that would set it is gated the way
	// rigor's own request is: `fugaro run` refuses a job image older than the
	// release whose runner reads the field (internal/cli/recipes_skew.go's
	// followUpSince, T-TR10), and `fugaro followups --launch` is what writes
	// it.
	//
	// The parent is checked (Validate below) and the keys are not: a key
	// names a finding of the parent's own record — a hash of a file and a
	// summary (D1850) — and is only ever compared with the keys that record
	// carries, never joined into a path or a command. The one prompt a key
	// reaches is the brief the CLI files it in, and that brief treats it as
	// the record's own text, neutralized and indented like the summary beside
	// it (internal/cli/followups.go's followUpKeys): a reader of that block
	// trusts no value in it, keys included.
	FollowUpOf *FollowUpOf `json:"follow_up_of,omitempty"`
	// Debt marks the same task as one filed from a triage deferral rather
	// than asked for: what `fugaro runs ls --debt` lists. False is every
	// task that is not one, and every spec written before the field, so a
	// spec carrying no mark is byte-identical to the previous release's.
	Debt bool `json:"debt,omitempty"`
	// Security is the launch's own request that this run's review be the
	// strongest one it can be (docs/security-classification, D1517): a task
	// that says `security: true`, or a launch that passes `--security`,
	// which is the same request written by the flag instead of by hand.
	//
	// It is raise-only: true turns review level 3 on for the run whatever
	// the paths hold, and false changes nothing — it is not an exemption,
	// so a run that says false is a run that said nothing, including one
	// whose diff then matches a row of the list in force (D1517: the field
	// is a bool that only turns on, so a false is the floor's answer and
	// not a way to ask for less). There is no fence and no allow-list, for
	// the same reason `--mode`'s raise needs neither: nothing here can
	// lower a level.
	//
	// False is every task that did not ask, and every spec written before
	// the field, so a spec carrying false is byte-identical to the previous
	// release's. A runner before the release that reads `security: true`
	// refuses the whole spec (Parse decodes with DisallowUnknownFields), so
	// the launcher gates a launch that would set it (securityRequestSince,
	// internal/cli/recipes_skew.go) rather than let the run fail at
	// bootstrap after the task was written.
	Security bool `json:"security,omitempty"`
	// ModelGrade is retired (docs/grade-engines, D4577): a stored task that
	// carries one still decodes, and the runner refuses to run it, naming
	// --engine. It stays in the schema so the task format keeps its version.
	ModelGrade string `json:"model_grade,omitempty"`
	// Engine is the engine this run runs (fugaro run --engine, docs/engines):
	// the NAME of one engine in the local config's catalog (`engines`),
	// never a model and never a credential (D4130). The task carries the name
	// alone: the models are the local config's, published on the policy node,
	// and the runner resolves the name against that node and never the layer
	// the task carries, so an edited local file cannot put models into a run.
	// The launcher checks the name against the same node before it writes the
	// task, so a name no catalog holds is refused at launch (T4); the runner
	// refuses one that got past it (T5).
	//
	// A value outside EngineNameRE is refused here and by the schema's own
	// pattern (schemas/task.schema.json): a model ID carries '/' or '.', so a
	// model spelled in this field is refused where the task is written and
	// again where it is read, rather than resolved into a call the owner never
	// chose. The name's shape is the whole of what this package judges — the
	// catalog is not here, so whether the name is one the project defines is
	// the launcher's check and, again, the runner's.
	//
	// "" is every spec written before this field and every launch that names
	// no engine: the runner then runs the project's own choice, exactly as it
	// did before the field existed, so such a spec is byte-identical to what
	// the previous release wrote. A runner before the release that reads a
	// name refuses the whole spec (Parse decodes with DisallowUnknownFields);
	// no launcher gate is needed for that, because the runner upgrades itself
	// to the launcher's release before it reads the task (D4134, F14).
	Engine string `json:"engine,omitempty"`
	// ReviewSpec is the spec the launched review of a pull request is checked
	// against (docs/review-against-task R2): the task the pull request was
	// written for, the follow-up's own text beside it, and the plan task
	// whose section of its plan the reviewer is also pointed at. The
	// launcher writes it — `fugaro review` and `fugaro run --recipe
	// review-only` resolve it through one shared resolver (D2934) — and the
	// review job's runner reads it and reads no other run; an in-run review
	// carries no block, since its runner holds the run's own task already.
	//
	// It is DATA and never an instruction (R3): the reviewer compares the
	// diff against it, and the runner quotes it redacted, cleaned and
	// nonce-fenced under a sentence that says so. Never the pull request
	// body, which whoever can edit the pull request can rewrite (spec §2),
	// and never a source the review job fetches itself (F3): the launcher
	// hands the bytes in.
	//
	// Nil for every launch that is not a launched review, which is every
	// spec written before this field, so a spec carrying none is
	// byte-identical to what the release before it wrote and is still read
	// by a runner that has never heard of the field. A task that carries one
	// needs a runner that knows it: Parse decodes with DisallowUnknownFields,
	// so an older runner refuses the whole spec — the skew every new task
	// field has, which is why the launcher omits the field, and warns with
	// the reason, against a job image older than reviewSpecSince (D2933).
	ReviewSpec *ReviewSpec `json:"review_spec,omitempty"`
	// FromFindings also marks a run a picked move launched, a first run among
	// them: OwnText is then the approved brief, and the rest a model's words.
	//
	// It marks a follow-up launched from a review's own findings
	// (fugaro run --pr N --review-run R, R2/F30): such a run's task text is
	// the rendered findings followed by the person's TEXT, and only the
	// person's part is a brief — the rest is a reviewer's words, and quoting
	// them as the spec would make a reviewer the author of the brief the next
	// review judges against (F25).
	//
	// False is every other launch, and every spec written before this field,
	// so a spec carrying false is byte-identical to the previous release's.
	// OwnText beside it is the field it gates: Validate refuses own_text
	// without it.
	FromFindings bool `json:"from_findings,omitempty"`
	// OwnText is the person's own words on a findings follow-up
	// (Spec.FromFindings, R2): the TEXT they typed, kept apart from the
	// findings the task text opens with, so a review of that pull request
	// quotes what the person asked for and leaves the reviewer's words out
	// (R1). Empty — and so no key at all — for every other launch, which is
	// every spec written before this field. It is bounded by
	// MaxReviewSpecBytes, and Validate refuses it without FromFindings, since
	// a launch that did not mark the findings has no person's text to keep
	// apart from them.
	OwnText string `json:"own_text,omitempty"`
	// CLIVersion is the release the launching CLI ran as, stamped into every
	// task it writes (D3441): the runner compares it with its own before it
	// does anything else and, when the stamp is newer, upgrades in place to
	// exactly that release before it runs the task (spec §6, VS5). It is the
	// artifact the stamp lives in — the task file, not the Cloud Run job's
	// environment (D3441) — and it is written by the launcher, never by a
	// person.
	//
	// It is a release version (releaseVersionRE: a strict X.Y.Z, an optional
	// "v") or empty, and never a development build: a `dev` binary has no
	// release tag to fetch, so it stamps nothing (D3449), exactly as every
	// spec written before this field carries none. Empty therefore means
	// "no stamp", and the runner upgrades nothing for it — the release the
	// image already holds is what runs.
	//
	// A runner before the release that reads this field refuses the whole
	// spec (Parse decodes with DisallowUnknownFields), which is D3445's
	// launch window (D3448): a stamped task meets an old image only until
	// the project's own update rebuilds it, and the window is accepted
	// rather than gated at launch. The field is additive and never retypes
	// an existing one ("a field never changes meaning").
	CLIVersion string `json:"cli_version,omitempty"`
	// VerifyRun and VerifyPackages are the launch's verify scope: a -run
	// regular expression and the packages it applies to, so a run whose change
	// is one package verifies that package's tests rather than the workflow's
	// whole test command (docs/test-level-selection/verify-scope.md). They are
	// written by the launcher from --verify-run/--verify-packages and set
	// together or not at all; the runner hands them to every test verify of the
	// run as FUGARO_VERIFY_RUN/FUGARO_VERIFY_PACKAGES. Both empty is the
	// workflow's whole test command, the only thing a launch could ask for
	// before they existed, and writes no key.
	//
	// A runner before the release that reads them refuses the whole spec (Parse
	// decodes with DisallowUnknownFields, F5), so the launcher refuses a scoped
	// launch on a job image that predates that release rather than writing a
	// task the runner dies on at bootstrap.
	VerifyRun      string `json:"verify_run,omitempty"`
	VerifyPackages string `json:"verify_packages,omitempty"`
	// ShardEnv is the launch's variables for a sharded workflow's test
	// (fugaro run --env, docs/test-shards/spec.md §2, reconciliation R6): a
	// name→value map carried in the task, matched against each shard's
	// when.env and handed to the shards' commands and nothing else — never the
	// agent's environment, build or lint. A follow-up keeps its chain's map
	// unless it names its own, and a --run-id repeat compares it (F18); the
	// launcher is the only writer.
	//
	// Nil for every launch that named no variable, which is the common case and
	// every spec written before this field, so such a spec is byte-identical to
	// what the previous release wrote. A task that carries one needs a runner
	// that reads it: Parse decodes with DisallowUnknownFields, so an older
	// runner refuses the whole spec (F10) — no launch gate, and such a launch
	// fails at bootstrap (D3975). The values are not secrets, and the flag's
	// help says so.
	ShardEnv map[string]string `json:"shard_env,omitempty"`
	// Skills is the project skill set the launch pinned (docs/cloud-skills-plugins,
	// R4): the runner loads exactly these bytes, so a retry or resume of the task
	// gets the same skills even after a new publish. Nil when the project
	// publishes none, so such a task is byte-identical to the previous release's;
	// a runner older than the field refuses a task carrying it (Parse is strict).
	Skills *skillset.Pin `json:"skills,omitempty"`
	// WriteReadonly exempts the run from the repository's readonly_paths
	// (fugaro run --write-readonly, R6): a refresh run may change them. A
	// conflict guard, not a security fence. False for every other launch.
	WriteReadonly bool `json:"write_readonly,omitempty"`
	// Publish names the publications the run publishes once it is ready
	// (fugaro run --publish, D4870, D4873). A runner older than this field
	// and the next refuses the task, which is the intended failure.
	Publish []string `json:"publish,omitempty"`
	// PublicationInputs are versions an upstream run published that this run
	// builds against.
	PublicationInputs []PublicationInput `json:"publication_inputs,omitempty"`
	// ReleaseBump names the inputs whose pin this run replaces with the
	// upstream's release.
	ReleaseBump []ReleaseBump `json:"release_bump,omitempty"`
	// KnownFailures is what the launch read from CI, or --fix-ci
	// (docs/known-failing-tests/contract.md). Nil when there is neither; a
	// runner older than the field refuses a task carrying it.
	KnownFailures *KnownFailures `json:"known_failures,omitempty"`
}

// The bounds of KnownFailures: as many names as config.MaxKnownFailuresMax
// lets a launch through with, each at most this long.
const (
	MaxKnownFailures     = config.MaxKnownFailuresMax
	MaxKnownFailureBytes = 512
)

// KnownFailures lists the tests failing in CI that the run leaves alone, with
// the commit and time of the CI run that named them. FixCI is a run launched to
// fix CI: it carries no list, and follow-ups inherit it.
type KnownFailures struct {
	Commit string    `json:"commit,omitempty"`
	RanAt  time.Time `json:"ran_at,omitzero"`
	Tests  []string  `json:"tests,omitempty"`
	FixCI  bool      `json:"fix_ci,omitempty"`
}

var knownFailuresCommitRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// Problem reports what is wrong with k, "" when nothing is. Test names are
// untrusted text that reaches the agent's prompt and the pull request.
func (k KnownFailures) Problem() string {
	switch {
	case k.Commit != "" && !knownFailuresCommitRE.MatchString(k.Commit):
		return "commit must be a lower-case hex commit ID"
	case len(k.Tests) > MaxKnownFailures:
		return fmt.Sprintf("tests must name at most %d tests", MaxKnownFailures)
	case k.FixCI && len(k.Tests) > 0:
		return "fix_ci goes without tests"
	}
	for i, name := range k.Tests {
		switch {
		case !utf8.ValidString(name):
			return fmt.Sprintf("tests[%d] is not valid UTF-8", i)
		case name == "":
			return fmt.Sprintf("tests[%d] is empty", i)
		case len(name) > MaxKnownFailureBytes:
			return fmt.Sprintf("tests[%d] is longer than %d bytes", i, MaxKnownFailureBytes)
		}
		for _, r := range name {
			if unicode.IsControl(r) || r == 0x2028 || r == 0x2029 {
				return fmt.Sprintf("tests[%d] holds a control character (U+%04X)", i, r)
			}
		}
	}
	return ""
}

// PublicationInput is one upstream publication a run takes: its name, the
// version published, the run that recorded it, and that run's repository
// (canonical owner/name) and pull request, where known.
type PublicationInput struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Run     string `json:"run"`
	Repo    string `json:"repo,omitempty"`
	PR      int    `json:"pr,omitempty"`
}

// ReleaseBump is one input of Spec.ReleaseBump.
type ReleaseBump struct {
	Name string `json:"name"`
}

var (
	publicationNameRE    = regexp.MustCompile(`^[a-z0-9-]+$`)
	publicationVersionRE = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,127}$`)
)

// ValidPublicationName reports whether name may name a publication. The
// alphabet has no '_', so no two names share an environment variable.
func ValidPublicationName(name string) bool { return publicationNameRE.MatchString(name) }

// ValidPublicationVersion reports whether v is a version a publication may
// record: it reaches environment variables and a prompt.
func ValidPublicationVersion(v string) bool { return publicationVersionRE.MatchString(v) }

// FollowUpOf is the parent a triage follow-up came from: the run whose
// review deferred findings this task settles, and the keys of the deferred
// findings it was filed for (Spec.FollowUpOf, D1843).
type FollowUpOf struct {
	// Run is the parent's run ID: the run whose record carries the deferred
	// findings. It is checked by Validate, since a follow-up that names no
	// run names nothing a reader could look the findings up in.
	Run string `json:"run"`
	// Keys are the parent record's own finding keys (D1850) this task
	// carries: one task per group, and the ungrouped case is one key. A task
	// the CLI files always names at least one, since a group is formed from
	// the deferrals themselves, but nothing here requires it: a key is only
	// ever compared for equality with the keys of the parent's record, and
	// the one prompt it is written into fences it as data (Spec.FollowUpOf's
	// own comment), so one key alone is read by nobody.
	Keys []string `json:"keys,omitempty"`
	// Importance is how much this follow-up matters (D2040): important, or
	// minor. The launcher orders the important ones ahead of new work and
	// notifies about them; it never approves one on their say-so (G6, F21),
	// which is the whole of what the field decides.
	//
	// It is written from the merge judge's classification when a judge ran
	// and from a deterministic rule when none did (a security or data-loss
	// class, or impact 5, is important), so a value outside the two names is
	// not a third opinion about a finding but a launcher's bug: Validate
	// below refuses it. "" is every follow-up filed before this field —
	// including every one filed by hand — and it is not minor: it is no
	// answer, and a reader that has to sort one asks its own rule rather than
	// reading a mark nobody wrote.
	Importance Importance `json:"importance,omitempty"`
}

// Importance is how much a follow-up a run left behind matters (D2040): the
// two values a task's follow-up block may carry. It is a mark about ordering
// and notification and nothing else — an important follow-up is not an
// approved one (G6, D1226, F21), and nothing in this package or in a run
// reads it as consent to work.
type Importance string

const (
	// ImportanceImportant is a finding the judge (or the deterministic rule
	// that stands in for it) held to matter: security, data loss, or impact
	// 5.
	ImportanceImportant Importance = "important"
	// ImportanceMinor is every other finding, which is the common case.
	ImportanceMinor Importance = "minor"
)

// Importances is the whole vocabulary, in the order a message names it: the
// one that sorts first, then the rest.
var Importances = []Importance{ImportanceImportant, ImportanceMinor}

// KnownImportance reports whether i is one of Importances. The zero
// Importance — a follow-up nobody classified — is not: it is the field left
// out, which Validate accepts and a reader answers with its own rule.
func KnownImportance(i Importance) bool { return slices.Contains(Importances, i) }

// ImportanceList is Importances as a message names the vocabulary, the way
// rigor.RigorList and tier.List are read by a refusal.
func ImportanceList() string {
	names := make([]string, len(Importances))
	for i, im := range Importances {
		names[i] = string(im)
	}
	return strings.Join(names, ", ")
}

// MaxOwnerRuledBytes bounds a task's owner ruling (Spec.OwnerRuled, fugaro
// run --owner-ruled): a ruling is a person's answer to a handful of findings,
// not a document. The cap is the one maxPrevAnswer sets for the previous
// follow-up's own account, for the same reason — a brief that carried more
// would bury the comments and the instructions beside it — and it is what
// keeps a hand-written task.json from carrying a megabyte of text into a job
// that reads it.
const MaxOwnerRuledBytes = 4 << 10

// ValidateOwnerRuled reports whether text is a ruling a brief and a record may
// carry: text a terminal and a prompt can hold, no longer than
// MaxOwnerRuledBytes and not blank. Empty is no ruling at all, and valid.
//
// Spec.Validate applies it to the ruling a launcher gave, and a reader of a run
// record applies it to the ruling inherited from that record (internal/runner's
// prepareFollowUp): a record is an object the job's service account writes, and
// the text a later run's brief works from is held to the same rule the
// launcher's own is. Text that fails it is no ruling at all, because a control
// character in a brief can forge the structure around it.
func ValidateOwnerRuled(text string) error {
	if text == "" {
		return nil
	}
	if len(text) > MaxOwnerRuledBytes {
		return fmt.Errorf("owner_ruled is longer than %d bytes", MaxOwnerRuledBytes)
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("owner_ruled is blank")
	}
	for _, r := range text {
		if r != '\n' && r != '\t' && (r < 0x20 || r == 0x7f) {
			return errors.New("owner_ruled carries a control character: it is text a brief and a run record carry")
		}
	}
	return nil
}

// Mutate is one mutation check a launch asked for: File is Go source in the
// reviewed head, spelled relative and slash-separated, and Test is the name of
// the test that must fail once the runner has flipped a boolean literal in it
// (internal/runner's mutation check). Both are the launcher's text and are
// shape-checked by Validate below: File is confined to the worktree, and Test
// is a Go test name, since the runner hands it to `go test -run` as a pattern
// it quotes rather than trusts.
type Mutate struct {
	File string `json:"file"`
	Test string `json:"test"`
}

// mutateProblem is what is wrong with one mutation check's ask, "" when
// nothing is: the file is Go source inside the worktree, spelled relative and
// slash-separated, and the test is a Go test name. It is a shape rule and not
// the confinement itself — the runner resolves the path against the worktree
// root with an Lstat that refuses a symlink and never follows one out
// (internal/runner's mutationFile) — but it is what refuses, at the boundary
// the runner decodes at, a task.json that could never be a mutant at all.
func mutateProblem(m Mutate) string {
	file := strings.TrimSpace(m.File)
	switch {
	case file == "":
		return "names no file to mutate"
	case len(file) > MaxMutateBytes:
		return fmt.Sprintf("file is longer than %d bytes", MaxMutateBytes)
	case strings.HasPrefix(file, "/") || !strings.HasSuffix(file, ".go"):
		return fmt.Sprintf("file %q must be Go source inside the worktree, spelled relative and slash-separated", file)
	}
	for _, seg := range strings.Split(file, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Sprintf("file %q is not a path inside the worktree", file)
		}
	}
	switch {
	case m.Test == "":
		return "names no test to run"
	case len(m.Test) > MaxMutateBytes:
		return fmt.Sprintf("test is longer than %d bytes", MaxMutateBytes)
	case !mutateTestRE.MatchString(m.Test):
		return fmt.Sprintf("test %q must be a Go test name, which is letters, digits and underscores starting with a letter or an underscore", m.Test)
	}
	return ""
}

// MaxMutateBytes bounds each half of a mutation check's ask (Mutate.File and
// Mutate.Test): a path inside the reviewed worktree, and the name of a Go
// test. The cap is the one MaxDeclaredPathBytes sets for a declared path, for
// the same reason — a file the runner will refuse to open and a test name `go
// test -run` will never match are both strings no launcher writes — and a
// bound here is what keeps a hand-written task.json from carrying a megabyte
// of either into a job that parses it.
const MaxMutateBytes = 200

// MaxDeclaredPaths bounds the paths one launch may declare (Spec.Paths,
// fugaro run --path): every one of them is matched against every area rule
// the base branch's configuration declares, and the list is what a
// hand-written task.json can make arbitrarily long. The cap is deliberately
// generous — a caller declaring more than this is describing a change nobody
// reviews as one area — and a list over it is a refusal rather than a
// truncation: the paths that were cut off are exactly the ones that would
// have raised the mode.
const MaxDeclaredPaths = 100

// MaxDeclaredPathBytes bounds one declared path, and it is the same 200 the
// area rules' own patterns are bounded by (rigor.MaxAreaPattern): a declared
// path and the glob it is matched against are the same kind of string, and a
// path longer than any pattern that could name it can only ever match
// nothing.
const MaxDeclaredPathBytes = 200

// MaxTitleRunes bounds a task's own title (Spec.Title, fugaro run
// --title): a title is one line naming a run in a terminal and in a pull
// request's title, not a brief. The cap is deliberately well under what
// every provider accepts in a title (GitHub's is 256 characters), so the
// surfaces that clip for their own column (watch's 80 runes, the pull
// request's 72) are the ones that shorten it, and never the storage. A
// title over the cap is a refusal, not a truncation: two jobs told apart by
// their titles must not be told apart by the part that was cut off.
const MaxTitleRunes = 100

// MaxDigestRuns bounds a report run's manifest (Spec.DigestRuns): the newest
// this many of the repository's runs, which is what the launcher lists and
// what the job then reads, one record at a time. The cap is the launcher's
// own listing bound (internal/cli/run_digest_manifest.go), and it is here so
// that the decoder refuses a hand-written task.json naming more: every ID is
// a record the run would read and a figure a report would carry, and a list
// past the cap is not one any launcher writes.
const MaxDigestRuns = 5000

// RecipeUsesDigest reports whether the recipe text yaml holds a recipe whose
// first step is the digest step (recipe.UsesDigest), which is the only recipe
// a task carrying digest_runs may name. "" is not one: it is a task with no
// recipe at all, and a repository recipe, which carries its name alone — the
// runner reads that file at the task's ref, so the launcher, which resolves
// it from the checkout, is where its steps are judged
// (internal/cli/run_digest_manifest.go).
func RecipeUsesDigest(yaml string) bool {
	if yaml == "" {
		return false
	}
	rcp, ps := recipe.Parse([]byte(yaml))
	return len(ps) == 0 && recipe.UsesDigest(rcp)
}

// RecipeUsesCommitReports reports whether the recipe text yaml holds a recipe
// whose first step is the commit_reports step (recipe.UsesCommitReports), which
// is the only recipe a task carrying reports may name. It is
// RecipeUsesDigest's twin, and the two cases it reads alike are the same two:
// "" is not one (a task with no recipe at all), and a repository recipe
// carries its name alone — the runner reads that file at the task's ref, so
// the launcher, which resolves it from the checkout, is where its steps are
// judged.
func RecipeUsesCommitReports(yaml string) bool {
	if yaml == "" {
		return false
	}
	rcp, ps := recipe.Parse([]byte(yaml))
	return len(ps) == 0 && recipe.UsesCommitReports(rcp)
}

// TitleProblem reports what is wrong with a run's own title t — "" when
// nothing is — for the two places one is accepted: the launcher, at fugaro
// run --title, and the runner, reading a stored task back (Spec.Validate).
// One list with two callers, the rule InputNameProblem and InputNameBlank
// already follow in this package, and for the same reason: a title the
// launcher accepts has to be one the runner accepts, or the launch writes a
// task the run then refuses at bootstrap, bytes in the bucket under a run
// that never starts.
//
// The rules are: not empty (and not nothing but whitespace), one line — no
// newline, CR, NEL or any other Unicode line break, since the title is
// shown as one line of a terminal and written as one line of a pull
// request — no C0, DEL or C1 control character, valid UTF-8, and at most
// MaxTitleRunes runes. Bidi controls and zero-width characters are NOT
// refused here: they are legal text in some languages. They are stripped
// where the title is taken in (safetext.Field, the launcher's own
// sanitisation) and where an untrusted one is shown (watch.clean), which is
// the treatment every other string these surfaces display gets.
func TitleProblem(t string) string {
	if strings.TrimSpace(t) == "" {
		return "is empty (or nothing but whitespace)"
	}
	if !utf8.ValidString(t) {
		return "is not valid UTF-8"
	}
	if n := utf8.RuneCountInString(t); n > MaxTitleRunes {
		return fmt.Sprintf("is longer than %d characters (%d)", MaxTitleRunes, n)
	}
	for _, r := range t {
		switch {
		case r == '\n' || r == '\r' || r == 0x85 || r == 0x2028 || r == 0x2029:
			return "must be one line, without a line break in it"
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			return fmt.Sprintf("holds a control character (U+%04X)", r)
		}
	}
	return ""
}

// TitleLine is the run's one-line title: the title its launcher stored
// (Spec.Title), else the task prompt's own first line — the ONE rule every
// surface that names a run follows, so a brief that starts with a shared
// preamble is told apart wherever the run is listed. Callers clip it for
// their own column (fugaro watch's 80 runes, the pull request's title) and
// sanitise it for their own medium; none of them derives the text itself.
//
// A nil spec — a run whose task.json was absent or unreadable — has no
// title, and nil is a real case here: runs ls and watch read runs whose
// task they could not parse.
func (s *Spec) TitleLine() string {
	if s == nil {
		return ""
	}
	if title := strings.TrimSpace(s.Title); title != "" {
		return title
	}
	line, _, _ := strings.Cut(strings.TrimSpace(s.Task), "\n")
	return strings.TrimSpace(strings.TrimPrefix(line, "# Task:"))
}

// InputFile is one attached file, as the launcher recorded it: the name it
// is stored under (runs/<slug>/<run>/inputs/<name>, and <checkout>/inputs/
// <name> in the run), its size, and the sha256 the launcher read while
// uploading it. Name, Bytes and SHA256 are the launcher's own claims about
// bytes it has already written; the runner verifies them against the object
// it downloads and enforces its own caps and its own name refusals on them,
// because a task spec is text a launcher wrote (design §8.2, §8.4).
type InputFile struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// inputSHA256RE is the form of an InputFile's SHA256: the same lower-case
// hex sha256 every other hash in a run's record uses.
var inputSHA256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// MaxInputNameBytes bounds an attached file's name, and it is deliberately
// well under a filesystem's NAME_MAX (255): the runner downloads into
// <checkout>/inputs/<name> through blobx.GetFile, which writes a temporary
// beside the destination whose name is "." + the base name + ".part-" plus
// random digits, so a name at the limit would fail with ENAMETOOLONG after
// the bytes were already read. A name is a name: this is a refusal, not a
// truncation.
const MaxInputNameBytes = 200

// InputNameBlank reports whether an attached file's name is no name at all:
// empty, or nothing but whitespace. It is the ONE predicate for that rule,
// shared by InputNameProblem below and by Spec.Validate's required-name check,
// because a name one of them accepts has to be a name the other accepts.
//
// They disagreed once, and the disagreement was not academic: "   " is a legal
// file name and a legal JSON string, so the launcher (which asked only for
// non-empty) uploaded it and wrote the task.json naming it, and the runner's
// decoder (which asked for TrimSpace(name) != "") refused that task at
// bootstrap — bytes in the bucket under a run that never starts, the one
// outcome design §4 step 1's ordering exists to prevent.
func InputNameBlank(name string) bool { return strings.TrimSpace(name) == "" }

// InputNameProblem reports what is wrong with an attached file's name as a
// filesystem path — "" when nothing is — for the two places one becomes a
// path: the launcher, choosing it (the base name of the path --attach named),
// and the runner, writing <checkout>/inputs/<name> from a task spec it did
// not write (design artifact-runs.md §8.2). It is one function rather than
// two copies of a list because the two refusals must be the same list.
//
// The rules are the design's own list for an input name: not empty, no
// absolute path, no ".." element (and no "." or empty element either, so a
// name that is not already its own cleaned form is refused rather than
// cleaned into something plausible), no NUL or newline, and the length limit
// above. A name beginning with a dot is deliberately NOT refused here, unlike
// an artifact name on the way back out: an input is written under inputs/,
// which is never a checkout root, so `.git/hooks/pre-commit` lands inside
// inputs/ and cannot reach the repository's own .git — and inputs/ is
// excluded from git anyway (design §4 step 5).
func InputNameProblem(name string) string {
	switch {
	case name == "":
		return "is empty"
	case InputNameBlank(name):
		// Nothing but whitespace: the name Spec.Validate refuses as missing,
		// so it is refused here too — before the file is uploaded, rather
		// than by the runner reading the task back (InputNameBlank).
		return "is only whitespace"
	case len(name) > MaxInputNameBytes:
		return fmt.Sprintf("is longer than %d bytes", MaxInputNameBytes)
	case strings.ContainsAny(name, "\x00\n\r"):
		return "holds a NUL or a newline"
	case strings.HasPrefix(name, "/"):
		return "is an absolute path"
	}
	for _, elem := range strings.Split(name, "/") {
		switch elem {
		case "":
			return "has an empty path element"
		case ".":
			return `has a "." path element`
		case "..":
			return `has a ".." path element`
		}
	}
	return ""
}

// MaxPlanTaskBytes bounds a plan task id (Spec.PlanTask, fugaro run
// --plan-task): it names one task in one plan. The cap is deliberately well
// under what the surfaces that show it have room for, and a value over it
// is a refusal, not a truncation: two tasks named by the part that was cut
// off must not read alike.
const MaxPlanTaskBytes = 128

// MaxContextRepos bounds the repositories one run may read (Spec.ContextRepos,
// fugaro run --context, plan task C5a): a run reads a handful of siblings — the
// shared library, the schema, the client it has to stay in step with — and
// every one of them is another clone, another installation-token read and
// another repository named in the run's claim. A value over the cap is a
// refusal, not a truncation: a run that silently read four of five would be
// missing exactly the repository the task was about.
//
// The claim the launcher mints carries the same list, and the same bound is
// held there (internal/budget/token's MaxContextRepos): a task that got past
// this rule must not be able to mint what the claim's own bound refuses.
const MaxContextRepos = 5

// ContextReposProblem reports what is wrong with one context repository repo —
// "" when nothing is — for the two places one is accepted: the launcher, at
// fugaro run --context, and the runner, reading a stored task back
// (Spec.Validate). One rule with two callers, as PlanTaskProblem is, and for
// the same reason: a name the launcher accepts has to be one the runner
// accepts, or the launch writes a task the run then refuses at bootstrap.
//
// The rule is CanonicalRepo's, and it is not restated here: it is the form
// every allow-list entry and every repository this program compares is reduced
// to (ASCII lower case, no trailing ".git", no "." or ".." element), so a
// context repository is admitted by the policy under the same canonical name
// the run's own repository is. What the schema can carry of it is the pattern
// (schemas/task.schema.json's context_repos items); the "." and ".." elements
// are outside what a regular expression of that shape can refuse, which is why
// this function and not the pattern is the rule.
func ContextReposProblem(repo string) string {
	if _, err := CanonicalRepo(repo); err != nil {
		return "must look like owner/name"
	}
	return ""
}

// SplitContextEntry splits a context entry into its repository and its pinned
// commit ("" for a bare entry). It does not validate: ContextEntryProblem does.
func SplitContextEntry(entry string) (repo, sha string) {
	repo, sha, _ = strings.Cut(entry, "@")
	return repo, sha
}

// ContextEntryProblem is ContextReposProblem for a stored task's entry, which
// may pin a commit: owner/name or owner/name@<40 lowercase hex>. A branch name
// never reaches a task (the launcher resolves it), and ContextReposProblem
// stays names-only so the credentials service never accepts a ref in a claim.
func ContextEntryProblem(entry string) string {
	repo, sha := SplitContextEntry(entry)
	if p := ContextReposProblem(repo); p != "" {
		return p
	}
	if strings.Contains(entry, "@") && !pinnedCommitRE.MatchString(sha) {
		return "must pin a full 40-character lowercase hex commit after @"
	}
	return ""
}

var pinnedCommitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// MaxChangeSetMembers bounds the repositories one change set may span
// (ChangeSet.Members, fugaro run --change-set, plan task D1): a launch that
// names more writes more tasks and starts more jobs, each with its own budget
// and its own pull request, in the one command a person types. The cap is the
// handful MaxContextRepos allows, for the same reason: a change that has to
// land across repositories lands across a few siblings — the contract and what
// consumes it — and a set bigger than a person can still read at launch is one
// they cannot check. A value over the cap is a refusal, not a truncation: a set
// that silently left out a member would deliver half a change.
const MaxChangeSetMembers = 5

// ChangeSet is the change set a run is a member of (Spec.ChangeSet, fugaro run
// --change-set; plan task D1, D613 step 2, D616, D642): the set's ID and every
// member of it. One launch creates one run per repository in the set, and every
// one of those tasks carries this same block, so what the settle step reads
// from a member is what the launch wrote (D642).
//
// It says nothing about what a member's run may do: each member run writes its
// own repository alone, under its own claim, on its own pull request (D613's
// linked runs), and the block is what tells the members apart from one another.
type ChangeSet struct {
	// ID is the set's own ID: the run ID of its first member (ChangeSetMembers
	// are in launch order, so Members[0].Run). A launch mints every member's
	// run ID at once anyway, so the first of them names the set with no second
	// identity to mint, keep unique or look up.
	ID string `json:"id"`
	// Members is every member of the set, in launch order, the run reading
	// this block included: 2 to MaxChangeSetMembers of them, each a repository
	// no other member names. A member's repository is canonical
	// (CanonicalRepo), the form the policy admits and every reader compares.
	Members []ChangeSetMember `json:"members"`
}

// ChangeSetMember is one repository of a change set and the run that writes it:
// the two facts the settle step reads a member's record and pull request by
// (D3), and the two a member's own status section lists its siblings by — a run
// reads only its own repository's records, so a sibling's pull request is one
// it cannot look up itself.
type ChangeSetMember struct {
	// Repo is the member's repository, canonical.
	Repo string `json:"repo"`
	// RunID is the member's run ID, in the form NewRunID writes. On a member's
	// task it is that run's own ID; on the task of a follow-up to a member's
	// pull request (D2) it is the ID of the run that created the member, since
	// the set is the launch's and a follow-up joins it rather than changing it.
	RunID string `json:"run_id"`
}

// Member returns the member whose repository is repo, and whether the set names
// one. It exists so a reader that holds a run's own repository — the runner
// rendering a status section, the settle step walking a set — asks the set the
// same question the same way, rather than each comparing names itself.
func (c *ChangeSet) Member(repo string) (ChangeSetMember, bool) {
	if c == nil {
		return ChangeSetMember{}, false
	}
	for _, m := range c.Members {
		if m.Repo == repo {
			return m, true
		}
	}
	return ChangeSetMember{}, false
}

// MaxPromoteAreaBytes bounds the area name a promote task carries
// (Spec.Promote, fugaro run --promote). The name is the launcher's own
// resolution of the area the operator named — it reaches the run's brief,
// the run record and the pull request body — so a hand-written task.json
// cannot make it arbitrarily long. The area rules themselves bound a name at
// rigor.MaxAreaName; this is the task side's own bound, and the two are
// deliberately separate: the launcher has already matched the name against a
// layer by the time it writes this field, and this refusal is for the file
// nobody's layer produced.
const MaxPromoteAreaBytes = 80

// Promote is the area a promote run raises to a higher level (Spec.Promote,
// fugaro run --promote; docs/rigor-modes/levels-spec.md §4, LD6,
// docs/rigor-modes/levels-reconciliation.md §3b item 12). The run reads the
// area's own backlog items and the area's code, works at the level Spec.Rigor
// names, and closes the items it pays down (D31).
//
// It is a *first run's* block and a follow-up's alike: promoting an area an
// earlier pull request left at a lower level is the follow-up that raises it,
// and the follow-up is the shape in which the closing D31 asks for can name
// the pull request that closes an item.
type Promote struct {
	// Area is the area's name, as the layer that declared it spells it
	// (D20c): the project layer's rule, or one of the repository's own.
	// Matching it is a string comparison and nothing more — the rules that
	// could match it live in the layer, and this is the answer a layer gave.
	Area string `json:"area"`
	// Paths are this repository's part of the area: the paths of the member
	// the area names for this repository, empty when the member is the whole
	// repository. They are the scope the run's items are read from and the
	// scope a closed item's code has to fall inside.
	Paths []string `json:"paths,omitempty"`
}

// Problem reports what is wrong with a promote block — "" when nothing is —
// for the two places one is accepted: the launcher, at fugaro run --promote,
// and the runner, reading a stored task back (Spec.Validate), one list with
// two callers as TitleProblem is.
//
// The rules are: an area that is non-blank, one line, at most
// MaxPromoteAreaBytes bytes and free of control characters, and paths that
// are each non-blank and bounded (MaxDeclaredPathBytes). It is a shape check
// and nothing more: whether an area of that name exists, and whether this
// repository is a member of it, is the launcher's question — it is the side
// that holds the layers.
func (p Promote) Problem() string {
	switch {
	case strings.TrimSpace(p.Area) == "":
		return "must name the area it promotes"
	case len(p.Area) > MaxPromoteAreaBytes:
		return fmt.Sprintf("names an area longer than %d bytes", MaxPromoteAreaBytes)
	case strings.ContainsAny(p.Area, "\x00\n\r"):
		return "names an area with a NUL or a newline in it: an area's name is one line"
	}
	for _, r := range p.Area {
		if r < 0x20 || r == 0x7f {
			return fmt.Sprintf("names an area with a control character (U+%04X) in it", r)
		}
	}
	if len(p.Paths) > MaxDeclaredPaths {
		return fmt.Sprintf("names more than %d paths", MaxDeclaredPaths)
	}
	for i, path := range p.Paths {
		switch {
		case strings.TrimSpace(path) == "":
			return fmt.Sprintf("names an empty path at paths[%d]", i)
		case len(path) > MaxDeclaredPathBytes:
			return fmt.Sprintf("names a path longer than %d bytes at paths[%d]", MaxDeclaredPathBytes, i)
		}
	}
	return ""
}

// PlanTaskElemRE is the form of one "/"-separated element of a plan task
// id: letters, digits, '.', '_' and '-', starting with a letter or a digit.
// An allow-list rather than a list of refusals, because the id is shown as
// text in the console and matched against plan ids and task ids that came
// out of file names; anything outside this set (a space, a quote, a
// control, a Unicode look-alike) is not one.
//
// Exported the way config.ClaudeAccountNameRE is: schemas/task.schema.json
// carries the same shape as a pattern, and the test that holds the two
// together (TestTaskSchemaPlanTaskMatchesTheGoRule, schemas/schemas_test.go)
// derives the schema's whole-id pattern from this one.
var PlanTaskElemRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// PlanTaskProblem reports what is wrong with a plan task id t — "" when
// nothing is — for the two places one is accepted: the launcher, at fugaro
// run --plan-task, and the runner, reading a stored task back
// (Spec.Validate). One list with two callers, the rule TitleProblem and
// InputNameProblem already follow in this package, and for the same reason:
// an id the launcher accepts has to be one the runner accepts, or the
// launch writes a task the run then refuses at bootstrap.
//
// The rules are: not empty, at most MaxPlanTaskBytes bytes, at least two
// "/"-separated elements (a plan and a task), no NUL or newline, no
// absolute path, no "." or ".." element, no control character, and nothing
// outside PlanTaskElemRE in any element. It is a shape check and nothing
// more: the id is a display-only join hint (Spec.PlanTask), so this does
// not check that the plan or the task exists — nothing may act on the
// answer — and the id is never joined into a path.
func PlanTaskProblem(t string) string {
	switch {
	case t == "":
		return "is empty"
	case len(t) > MaxPlanTaskBytes:
		return fmt.Sprintf("is longer than %d bytes", MaxPlanTaskBytes)
	case strings.ContainsAny(t, "\x00\n\r"):
		return "holds a NUL or a newline"
	case strings.HasPrefix(t, "/"):
		return "is an absolute path"
	}
	for _, r := range t {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return fmt.Sprintf("holds a control character (U+%04X)", r)
		}
	}
	elems := strings.Split(t, "/")
	if len(elems) < 2 {
		return "must name a task in a plan, as <plan>/<task>"
	}
	for _, elem := range elems {
		switch {
		case elem == "":
			return "has an empty path element"
		case elem == "." || elem == "..":
			return fmt.Sprintf("has a %q path element", elem)
		case !PlanTaskElemRE.MatchString(elem):
			return fmt.Sprintf("has %q, where letters, digits, '.', '_' and '-' are allowed", elem)
		}
	}
	return ""
}

// ShardEnvNameProblem reports what is wrong with one variable name a launch
// sets for a sharded workflow's test (Spec.ShardEnv, fugaro run --env) — ""
// when nothing is — for the two places one is accepted: the launcher, at
// fugaro run --env, and the runner, reading a stored task back
// (Spec.Validate). One list with two callers, the rule TitleProblem and
// PlanTaskProblem already follow in this package, and for the same reason: a
// name the launcher accepts has to be one the runner accepts, or the launch
// writes a task the run then refuses at bootstrap.
//
// The rules are the shard's own: the name is an upper-case environment
// variable name (config.EnvNameRE), the shape a shard's when.env lists, so a
// variable no shard could ever name is refused where it is set; and it is
// outside the reserved set (config.ShardEnvReserved, D3973 as amended),
// because a variable Fugaro sets, or one that changes how a run behaves,
// could pass an always shard with no test.
func ShardEnvNameProblem(name string) string {
	switch {
	case !config.EnvNameRE.MatchString(name):
		return "must be an upper-case environment variable name"
	case config.ShardEnvReserved(name):
		return "is reserved: Fugaro sets it, or it changes how a run behaves; rename it"
	}
	return ""
}

// Recipe is the recipe the launching CLI resolved (docs/recipes/spec.md §5).
type Recipe struct {
	Name   string `json:"name"`
	Source string `json:"source"`           // "repo" | "project" | "catalog"
	SHA256 string `json:"sha256,omitempty"` // of YAML; empty for repo
	YAML   string `json:"yaml,omitempty"`   // the exact text; empty for repo
}

// ProjectLayer is a project layer as the launching CLI read it.
type ProjectLayer struct {
	SHA256     string `json:"sha256"`               // of YAML
	Generation int64  `json:"generation,omitempty"` // the object's, for display
	YAML       string `json:"yaml"`                 // the exact text
}

// ABArm, ABPublish, ABChallengerSource and ABSlot are the pair block's four
// closed vocabularies. Each is a named string type with one exported list, as
// rigor.Rigor and tier.Tier are, because a near miss is a launcher's bug
// rather than a run's opinion about which arm it is — and a named type is
// what keeps an arbitrary string out of a field the schemas pin to an enum.
type (
	ABArm              string
	ABPublish          string
	ABChallengerSource string
	ABSlot             string
)

const (
	// ABArmChampion is the run the developer gets: it publishes exactly as
	// an unsampled run.
	ABArmChampion ABArm = "champion"
	// ABArmChallenger is the shadow arm, whose one difference from the
	// champion is the coder model (D555).
	ABArmChallenger ABArm = "challenger"
	// ABPublishNone is the only value AB.Publish takes: a challenger's arm
	// never pushes, opens, updates or comments on a pull request (D554), so
	// the safety switch is stated rather than left to an absent field.
	ABPublishNone ABPublish = "none"
	// ABChallengerOwner is the only value AB.ChallengerSource takes: the
	// owner names a challenger in the project layer and never fugaro.yaml
	// (D556). It is the seam D572 reserves for a later auto-flip writer —
	// nothing reads it to pick a challenger, and nothing writes another one.
	ABChallengerOwner ABChallengerSource = "owner"
	// ABSlotCoder is the slot a coder pair varies, and the slot an absent
	// one means (AB.EffectiveSlot): the challenger is a second full run of
	// the task on another coder model, and every reviewer stays fixed, which
	// is what keeps the two arms' review findings comparable (D555, D571).
	ABSlotCoder ABSlot = "coder"
	// ABSlotL1, ABSlotL2 and ABSlotL3 are the three review slots (D728): the
	// pair varies that level's reviewer, and it does so by replaying the
	// level over the champion's own recorded patch (AB.ChampionRun, B1.2),
	// so the two reviewers judge one diff rather than two runs' code.
	ABSlotL1 ABSlot = "l1"
	ABSlotL2 ABSlot = "l2"
	ABSlotL3 ABSlot = "l3"
)

// ABArms, ABPublishes, ABChallengerSources and ABSlots are each whole
// vocabulary, closed the way rigor.Rigors and tier.Tiers are: a value outside
// one is refused where it is written, never matched as an unknown arm later.
var (
	ABArms              = []ABArm{ABArmChampion, ABArmChallenger}
	ABPublishes         = []ABPublish{ABPublishNone}
	ABChallengerSources = []ABChallengerSource{ABChallengerOwner}
	ABSlots             = []ABSlot{ABSlotCoder, ABSlotL1, ABSlotL2, ABSlotL3}
)

// AB is the pair block a sampled launch carries (docs/model-ab-testing,
// D550-D573): which pair the run belongs to, which arm it is, and, for a
// challenger, what may never happen to it. It is the launcher's own claim,
// like Spec.Tier, and it decides nothing in this package: nothing here
// samples, and a spec carrying no block is byte-identical to what the release
// before this field wrote.
//
// Both arms are separate runs with separate IDs, branches and records, joined
// by this block (R1); the champion is the run the developer gets and
// publishes exactly as an unsampled run, while the challenger is a shadow
// whose only difference is the coder model (D554, D555). That model travels
// here and never through Overrides.Model, which a run with no per-role models
// applies to every stage (Spec.Apply) and would change the reviewer both arms
// share — Validate refuses a task carrying both for that reason.
//
// Slot says which one thing the pair varies (D728). A coder pair — the slot
// an absent one means — varies the coder and holds every reviewer fixed,
// which is D555 as it stands. A pair at a review slot varies that level's
// reviewer and holds the coder fixed, and its challenger arm is not a second
// run at all: it replays that level over the champion's own recorded patch
// (ChampionRun, B1.2), so both reviewers read one diff.
type AB struct {
	// PairID names the pair both arms belong to: one value, written by the
	// launcher onto both tasks, so a reader joins the two records by it. It
	// is opaque to this package.
	PairID string `json:"pair_id"`
	// Arm is ABArmChampion or ABArmChallenger.
	Arm ABArm `json:"arm"`
	// Publish is ABPublishNone on a challenger, and empty on a champion,
	// which publishes as it always did and so has nothing to say here.
	Publish ABPublish `json:"publish,omitempty"`
	// Challenger is the coder model the challenger arm runs, empty on a
	// champion. It is an entry of the project layer's own challenger list
	// (D556), which the runner re-checks at bootstrap rather than trusting
	// this text: a replayed or hand-edited task is checked too.
	Challenger string `json:"challenger,omitempty"`
	// ChallengerSource is ABChallengerOwner on a challenger, and empty on a
	// champion: the owner set that model in the project layer, never the
	// repository's own file (D556).
	ChallengerSource ABChallengerSource `json:"challenger_source,omitempty"`
	// Slot is the one thing the pair varies (D728), empty on a coder pair:
	// the empty spelling is not a hole but the value itself (EffectiveSlot),
	// because every block written before this field — A1.1's own tasks and
	// records — is a coder pair, and re-reading them must not turn them into
	// pairs nobody could score.
	Slot ABSlot `json:"slot,omitempty"`
	// ChampionRun is the champion's run ID on a challenger at a review slot,
	// and empty everywhere else: it names the run whose recorded patch
	// (runstore.PatchName) this arm's reviewer reads, which is what makes the
	// two arms of a review pair judge the same code (D728, B1.2). A champion
	// is the run its own block names; a coder pair's challenger runs the
	// whole task itself. Validate refuses it in both places rather than
	// ignoring it, as it does with the fields that describe a challenger.
	ChampionRun string `json:"champion_run,omitempty"`
}

// EffectiveSlot is the slot the pair varies with the empty spelling
// resolved: a block that names no slot is a coder pair (D728), which is what
// every task and record written before the field says by saying nothing. A
// reader that asked Slot directly would read those as "no slot" and would
// have to repeat the rule; this is the one place it is written.
func (ab *AB) EffectiveSlot() ABSlot {
	if ab.Slot == "" {
		return ABSlotCoder
	}
	return ab.Slot
}

// IsReviewer reports whether the slot varies a review level rather than the
// coder: such a pair's challenger is a shadow replay of that level over the
// champion's patch (D728, B1.2) and never a second coding loop, which is the
// one thing a reader has to tell apart. It is a method rather than a list
// checked at each call site, so the closed vocabulary and the reader agree.
func (s ABSlot) IsReviewer() bool {
	return s == ABSlotL1 || s == ABSlotL2 || s == ABSlotL3
}

// MaxAuthorNameLen and MaxAuthorEmailLen bound the two fields of an author
// (Spec.Author), in runes, which is what the task schema's maxLength counts
// too: the name is a display string whose 100 runes are far past any real
// name, and the address is capped at 254, RFC 5321's maximum path length —
// the length a forge's API and git's own ident parsing both assume.
const (
	MaxAuthorNameLen  = 100
	MaxAuthorEmailLen = 254
)

// Person is a name and an email address: the identity a commit is authored
// by, as task.Spec.Author carries it and as A3's stamp environment writes it
// into GIT_AUTHOR_NAME and GIT_AUTHOR_EMAIL.
//
// It is a claim, not a proof (D604): the launcher records itself here and
// nothing in this package, or in git, verifies it. An authenticated identity
// replaces it when the work that owns identities ships.
//
// Both fields are written whenever the block is present, with no omitempty:
// an address git cannot read is not a field a reader may mistake for an
// absent one, and Validate refuses either field being blank.
type Person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// AuthorProblem reports what is wrong with p — "" when nothing is — for the
// one place an author is taken in: Spec.Validate, reading a stored task back.
// The rules are the rules of a commit's own two header fields and of nothing
// else: each field is one line with no C0, DEL or C1 control character in it
// (a newline in the name would forge the rest of the header block git writes
// from these values), neither holds '<' or '>', which git prints as the
// <name> <email> form of the address, and the email is one address — exactly
// one '@' with a local part and a domain around it. Lengths are capped at the
// constants above.
func AuthorProblem(p Person) string {
	for _, f := range []struct {
		what  string
		value string
		max   int
	}{
		{"name", p.Name, MaxAuthorNameLen},
		{"email", p.Email, MaxAuthorEmailLen},
	} {
		if strings.TrimSpace(f.value) == "" {
			return f.what + " is required"
		}
		if n := utf8.RuneCountInString(f.value); n > f.max {
			return fmt.Sprintf("%s is longer than %d characters (%d)", f.what, f.max, n)
		}
		for _, r := range f.value {
			switch {
			case r == '\n' || r == '\r' || r == 0x85 || r == 0x2028 || r == 0x2029:
				return f.what + " must be one line, without a line break in it"
			case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
				return fmt.Sprintf("%s holds a control character (U+%04X)", f.what, r)
			case r == '<' || r == '>':
				return f.what + " holds an angle bracket, which git prints as an address"
			}
		}
	}
	at := strings.IndexByte(p.Email, '@')
	if at <= 0 || at != strings.LastIndexByte(p.Email, '@') || at == len(p.Email)-1 {
		return "email must hold exactly one @, with a local part before it and a domain after it"
	}
	return ""
}

// Overrides are the only config values a single task may change.
//
// The last four are a chain's limits rather than this run's settings, which
// is why none of them reuses a member above it: review_rounds is this run's
// round count and max_budget_usd is the per-stage ceiling the agent is
// launched with (Spec.Apply), while max_usd, max_tokens, max_time and
// max_review_rounds bound what a whole chain of runs may spend (D1041,
// D1042, D1056). They belong on the launch that begins a chain and are unset
// on every other task, so a launch that names none keeps today's per-run
// caps exactly. The four --max-* flags of `fugaro run` are what writes them
// (docs/run-limit-carry-over L3), and nothing else does: a launch that reuses
// a stored task — --retry, or a repeated --run-id — carries the limits that
// task already holds.
type Overrides struct {
	ReviewRounds *int     `json:"review_rounds,omitempty"`
	MaxBudgetUSD *float64 `json:"max_budget_usd,omitempty"`
	Model        string   `json:"model,omitempty"`
	TotalTimeout string   `json:"total_timeout,omitempty"`

	// The chain's dollar, token, wall-time and review-round limits, each
	// nil or empty when the launch set none. They need a runner that knows
	// them: an older one decodes with DisallowUnknownFields and refuses the
	// whole task, so a launch that carries one is gated on the job image
	// (launchLimitsSince beside governanceSince in
	// internal/cli/recipes_skew.go, docs/run-limit-carry-over L3, E1) rather
	// than started on an image that would refuse the task at bootstrap.
	MaxUSD          *float64 `json:"max_usd,omitempty"`
	MaxTokens       *int64   `json:"max_tokens,omitempty"`
	MaxTime         string   `json:"max_time,omitempty"`
	MaxReviewRounds *int     `json:"max_review_rounds,omitempty"`
}

// NewRunID returns a run ID for now, in UTC, with 4 random hex digits from r.
func NewRunID(now time.Time, r io.Reader) (string, error) {
	var b [2]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("generating run ID: %w", err)
	}
	return now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:]), nil
}

// CanonicalRepo is the canonical form of a repository path "owner/name"
// (nested groups allowed): ASCII lower-cased, without a trailing ".git".
// Anything that isn't such a path, before or after the reduction (a URL,
// "acme/.git", a "." or ".." segment), is an error.
func CanonicalRepo(repo string) (string, error) {
	c := strings.TrimSuffix(ASCIILower(repo), ".git")
	if !repoRE.MatchString(repo) || !repoRE.MatchString(c) {
		return "", errors.New("the repository must look like owner/name") // never quoted: it may be a value pasted in the wrong place
	}
	for _, seg := range strings.Split(c, "/") {
		if seg == "." || seg == ".." {
			return "", errors.New("the repository must look like owner/name") // never quoted: it may be a value pasted in the wrong place
		}
	}
	return c, nil
}

// ASCIILower lower-cases A–Z only, and nothing else.
//
// It is the fold every repository name this Fugaro compares is put through,
// because it is the one no Unicode case folding can merge look-alike names
// with: strings.ToLower turns a Kelvin sign K (U+212A) into an ASCII "k" and
// "İ" into "i̇", so two names a person reads as different become one string,
// while the form the runner compares an allow-list entry against (CanonicalRepo)
// is this fold's. It is exported so a listing that has to agree with that form
// uses it rather than reaching for strings.ToLower (internal/gitprov/github's
// AppRepositories lower-cases the names the App returns, which are the names
// this program then canonically spells).
func ASCIILower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

const (
	// slugHashHex is the width of a slug's hash suffix, and
	// maxSlugReadable bounds its readable part, so a slug is at most 63
	// characters and fits a label value.
	slugHashHex     = 16
	maxSlugReadable = 63 - 1 - slugHashHex
)

var (
	slugUnsafeRE = regexp.MustCompile(`[^a-z0-9]+`)
	providerRE   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	// slugShapeRE is the shape Slug derives: the readable part -- never empty,
	// and never ending in the "-" that separates it -- then 16 lower-case hex
	// digits. A value that is not one of these is not a slug this tree made.
	slugShapeRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?-[0-9a-f]{16}$`)
)

// ValidSlug reports whether slug is a storage slug of the shape Slug derives,
// the check a reader makes that a value it was handed may be addressed as one
// (a path segment of a bucket key, a directory of the committed report
// mirror). It is a shape check and not a proof of origin: only Slug builds one,
// and what this answers is that a string could have come from it -- a
// misspelling of the readable part is a slug of another repository and is
// indistinguishable here, which is what the hash suffix is for.
func ValidSlug(slug string) bool { return slugShapeRE.MatchString(slug) }

// ValidProvider reports whether kind is a git provider kind ("github",
// "bitbucket", or "fake" in tests). It is the check Slug applies, exported so
// that a caller outside this package (the policy's allow-list, P5) validates a
// provider the same way instead of spelling the rule again.
func ValidProvider(kind string) bool { return providerRE.MatchString(kind) }

// Slug is a repository's storage prefix, the IAM boundary between
// repositories in the bucket (runs/<slug>/, cache/<slug>/, locks/<slug>/).
// It is the canonical path made readable ("acme/app" → "acme-app"),
// truncated, then "-" and 16 hex of sha256(provider NUL canonical path).
// provider is the git provider kind ("github", "bitbucket", or "fake" in
// tests): git.provider is per repository, so one deployment can hold a
// GitHub acme/app and a Bitbucket acme/app, and they must not share a slug.
// The readable part merges distinct repositories ("acme/app-web" and
// "acme-app/web"); the hash keeps them apart, and is the same for every
// spelling of one repository (case, ".git").
//
// A 64-bit hash stops accidental collisions, not a searched-for one; the
// control against a chosen collision is the ownership check before an
// existing job, service account or secret is reused.
func Slug(provider, repo string) (string, error) {
	if !ValidProvider(provider) {
		return "", fmt.Errorf("git provider %q is not a provider kind", provider)
	}
	c, err := CanonicalRepo(repo)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(provider + "\x00" + c))
	readable := strings.Trim(slugUnsafeRE.ReplaceAllString(c, "-"), "-")
	if len(readable) > maxSlugReadable {
		readable = strings.TrimRight(readable[:maxSlugReadable], "-")
	}
	if readable == "" {
		readable = "repo"
	}
	return readable + "-" + hex.EncodeToString(sum[:])[:slugHashHex], nil
}

// Parse decodes and validates a task spec, rejecting unknown fields: the
// task's writer, the launcher, can be newer than an older runner, and the loud
// refusal at bootstrap is accepted over a runner that silently drops a field
// (D4827, D4828).
func Parse(data []byte) (*Spec, error) {
	var s Spec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("task spec: %w", err)
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// IsFollowUp reports whether the task continues an existing Fugaro PR.
func (s *Spec) IsFollowUp() bool { return s.Branch != "" }

// RigorCarried reports whether Rigor is a mode this launch carried from a
// record rather than one its own caller typed on this run: a --pr follow-up
// keeps the mode its pull request recorded (IsFollowUp, T5.2, F14), and a task
// a filing launcher wrote carries the parent run's own answer (FollowUpOf,
// D1844). Either way the mode says where the work was left, so it may raise
// the level the layers resolve and never lower it (LF5 §3a) — which is what
// rigor.Request.Carried tells the resolver, and the one reason a resolution
// reads a spec's Rigor any differently from a flag typed on this run.
func (s *Spec) RigorCarried() bool { return s.IsFollowUp() || s.FollowUpOf != nil }

// RigorRequest is the resolver's input for this spec's own request (LD3, T5.1,
// T5.2): the mode it asks for, over the paths given — the ones the launch
// declared, or the paths a moment of the run measured — and whether that mode
// was carried rather than asked for here.
func (s *Spec) RigorRequest(paths []string) rigor.Request {
	return rigor.Request{Level: s.Rigor, Paths: paths, Carried: s.RigorCarried()}
}

// Validate checks the spec's own rules; it does not look at the repository.
func (s *Spec) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if s.Version != 1 {
		bad("task spec: version must be 1")
	}
	if !runIDRE.MatchString(s.RunID) {
		bad("task spec: run_id %q must look like 20260926-221530-a1b2", s.RunID)
	}
	if !repoRE.MatchString(s.Repo) {
		bad("task spec: repo %q must look like owner/name", s.Repo)
	}
	if strings.TrimSpace(s.Ref) == "" {
		bad("task spec: ref is required")
	}
	// The launcher's stamp (Spec.CLIVersion): a release version or empty. A
	// value that is not one names no release the runner could upgrade to, so
	// it is refused where it is written rather than at bootstrap, where the
	// only repair left would be ending the run.
	if s.CLIVersion != "" && !releaseVersionRE.MatchString(s.CLIVersion) {
		bad("task spec: cli_version %q must be a release version (X.Y.Z) or empty", s.CLIVersion)
	}
	anyFollowUp := s.Branch != "" || s.PR != 0 || s.PreviousRun != ""
	allFollowUp := s.Branch != "" && s.PR > 0 && s.PreviousRun != ""
	// A pause taken before its pull request existed resumes on its branch alone.
	resumeNoPR := s.Resumes != "" && s.Branch != "" && s.PR == 0 && s.PreviousRun != ""
	if anyFollowUp && !allFollowUp && !resumeNoPR {
		bad("task spec: branch, pr and previous_run must be set together")
	}
	anyReview := s.ReviewPRs != nil
	switch {
	case anyReview && anyFollowUp:
		bad("task spec: review_prs and branch/pr/previous_run don't go together: review mode never continues a pull request")
	case anyReview && (len(s.ReviewPRs) == 0 || len(s.ReviewPRs) > 4):
		bad("task spec: review_prs must name 1 to 4 pull requests")
	case anyReview:
		seen := map[int]bool{}
		for _, n := range s.ReviewPRs {
			if n <= 0 {
				bad("task spec: review_prs must be positive pull request numbers")
			} else if seen[n] {
				bad("task spec: review_prs repeats #%d", n)
			}
			seen[n] = true
		}
	}
	// The verify scope (Spec.VerifyRun/VerifyPackages, docs/test-level-selection/
	// verify-scope.md): the two are set together or not at all, since a -run
	// filter applies to the packages it is given; a review job carries neither,
	// since it runs no verify of its own to read them; and the regex is compiled
	// here, where it is written, rather than at the run's first verify after the
	// container was paid for.
	switch {
	case s.VerifyRun != "" && s.VerifyPackages == "":
		bad("task spec: verify_run needs verify_packages to name the packages it filters")
	case s.VerifyPackages != "" && s.VerifyRun == "":
		bad("task spec: verify_packages needs verify_run to name the tests to run")
	case anyReview && (s.VerifyRun != "" || s.VerifyPackages != ""):
		bad("task spec: a review job runs no verify of its own, so verify_run and verify_packages don't apply")
	case s.VerifyRun != "":
		if _, err := regexp.Compile(s.VerifyRun); err != nil {
			bad("task spec: verify_run %q is not a valid regular expression: %v", s.VerifyRun, err)
		}
	}
	// The launch's variables for a sharded workflow's test (Spec.ShardEnv,
	// fugaro run --env, R6): each name is held to the one rule
	// ShardEnvNameProblem states, and a review job carries none, since it runs
	// no verify of its own to read them. The values are the launcher's text —
	// they reach the shards' commands and nothing else (R6) — and are not
	// judged here. The names are sorted so a task with several bad ones reads
	// the same way twice.
	for _, name := range slices.Sorted(maps.Keys(s.ShardEnv)) {
		if p := ShardEnvNameProblem(name); p != "" {
			bad("task spec: shard_env name %q %s", name, p)
		}
	}
	if len(s.ShardEnv) > 0 && anyReview {
		bad("task spec: a review job runs no verify of its own, so shard_env doesn't apply")
	}
	if s.Skills != nil {
		if err := s.Skills.Validate(); err != nil {
			bad("task spec: %v", err)
		}
	}
	// The context repositories (Spec.ContextRepos, fugaro run --context): one
	// to MaxContextRepos of them, each ContextReposProblem's rule, none twice.
	// A list that is present and empty is refused rather than read as none:
	// the launcher writes no key at all for a launch that named no repository
	// (omitempty), so a task.json that carries `"context_repos": []` was
	// written by something other than this launcher, and the run it reaches
	// would read the repositories a reader expects to find there — none.
	if s.ContextRepos != nil {
		switch {
		case len(s.ContextRepos) < 1 || len(s.ContextRepos) > MaxContextRepos:
			bad("task spec: context_repos must name 1 to %d repositories", MaxContextRepos)
		default:
			seen := map[string]bool{}
			for _, repo := range s.ContextRepos {
				if p := ContextEntryProblem(repo); p != "" {
					bad("task spec: context_repos names %q, which %s", repo, p)
					continue
				}
				bare, _ := SplitContextEntry(repo)
				c, _ := CanonicalRepo(bare)
				if seen[c] {
					bad("task spec: context_repos repeats %s", c)
				}
				seen[c] = true
			}
		}
	}
	published := map[string]bool{}
	for _, name := range s.Publish {
		if !ValidPublicationName(name) || published[name] {
			bad("task spec: publish name %q must be [a-z0-9-] and listed once", name)
		}
		published[name] = true
	}
	taken := map[string]bool{}
	for _, in := range s.PublicationInputs {
		if !ValidPublicationName(in.Name) || taken[in.Name] {
			bad("task spec: publication_inputs name %q must be [a-z0-9-] and listed once", in.Name)
		}
		taken[in.Name] = true
		if !ValidPublicationVersion(in.Version) {
			bad("task spec: publication_inputs version %q is not a version", in.Version)
		}
		if !ValidRunID(in.Run) {
			bad("task spec: publication_inputs run %q must look like 20260926-221530-a1b2", in.Run)
		}
		if c, err := CanonicalRepo(in.Repo); in.Repo != "" && (err != nil || c != in.Repo) {
			bad("task spec: publication_inputs repo must be a canonical owner/name")
		}
		if in.PR < 0 {
			bad("task spec: publication_inputs pr %d must be positive", in.PR)
		}
	}
	bumped := map[string]bool{}
	for _, b := range s.ReleaseBump {
		// taken holds the inputs' names, which are checked above.
		if !ValidPublicationName(b.Name) || !taken[b.Name] || bumped[b.Name] {
			bad("task spec: release_bump name %q must name a publication input and be listed once", b.Name)
		}
		bumped[b.Name] = true
	}
	// The change set (Spec.ChangeSet, fugaro run --change-set): an ID that is
	// its first member's run, two to MaxChangeSetMembers members, each a
	// canonical repository with a run ID, no repository twice, and this run's
	// own repository among them. A block that is present and names fewer than
	// two members is refused rather than read as "no set": the launcher writes
	// no key at all for a launch that named no --change-set (omitempty), so a
	// task.json carrying a one-member set was written by something other than
	// this launcher — and a set of one is a draft pull request no settle can
	// lift (D614). The run's own repository is required to be in the list
	// because the set is what says whose sibling this run is: a member that
	// lists a set it is not in would be one no settle waits for.
	if cs := s.ChangeSet; cs != nil {
		switch {
		case !runIDRE.MatchString(cs.ID):
			bad("task spec: change_set id %q must look like 20260926-221530-a1b2", cs.ID)
		case len(cs.Members) < 2 || len(cs.Members) > MaxChangeSetMembers:
			bad("task spec: change_set must name 2 to %d members", MaxChangeSetMembers)
		default:
			if cs.Members[0].RunID != cs.ID {
				bad("task spec: change_set id %s is not its first member's run %s", cs.ID, cs.Members[0].RunID)
			}
			seen := map[string]bool{}
			for _, m := range cs.Members {
				c, err := CanonicalRepo(m.Repo)
				if err != nil {
					bad("task spec: change_set names %q, which must look like owner/name", m.Repo)
					continue
				}
				if !runIDRE.MatchString(m.RunID) {
					bad("task spec: change_set member %s names %q, which must look like a run ID", c, m.RunID)
				}
				if seen[c] {
					bad("task spec: change_set repeats %s", c)
				}
				seen[c] = true
			}
			own, _ := CanonicalRepo(s.Repo)
			if !seen[own] {
				bad("task spec: change_set does not name this run's repository %s", s.Repo)
			}
		}
	}
	if !anyFollowUp && !anyReview && strings.TrimSpace(s.Task) == "" {
		bad("task spec: task is required")
	}
	// The mutation check's own ask (Mutate, fugaro review --mutate): one
	// mutant at most, and only for a review run of exactly one pull request.
	// The check runs the head's own code in a subprocess of the runner's, so
	// it is the review job's business and no other stage's (D885, D891(a));
	// and one worktree holds the whole review only when one pull request was
	// resolved. The runner refuses both again before it touches anything
	// (internal/runner's runMutationCheck), so a hand-built task.json cannot
	// reach the machinery by skipping this.
	if len(s.Mutate) > 0 {
		switch {
		case !anyReview:
			bad("task spec: mutate is a review run's check, and this launch reviews no pull request (review_prs)")
		case len(s.Mutate) > 1:
			bad("task spec: mutate asks for %d mutation checks, and one mutant is all a review runs", len(s.Mutate))
		case len(s.ReviewPRs) != 1:
			bad("task spec: mutate needs a review of one pull request, and this launch reviews %d", len(s.ReviewPRs))
		default:
			if p := mutateProblem(s.Mutate[0]); p != "" {
				bad("task spec: mutate %s", p)
			}
		}
	}
	// The owner's ruling (OD1) is a follow-up's, and a follow-up's alone: it
	// answers findings a run on that pull request left, so a task carrying one
	// without a pull request to continue is a task nobody could have meant.
	// The text itself is held to ValidateOwnerRuled's rule, which is also what
	// a reader of a run record applies to the ruling inherited from it.
	switch {
	case s.OwnerRuled == "":
	case !allFollowUp:
		bad("task spec: owner_ruled answers findings a run on a pull request left, so it needs branch, pr and previous_run")
	default:
		if err := ValidateOwnerRuled(s.OwnerRuled); err != nil {
			bad("task spec: %v", err)
		}
	}
	// The parent a triage follow-up was filed from (Spec.FollowUpOf, D1843).
	// It names another run, and a parent that is not one names nothing a
	// reader could find the deferred findings in; the keys beside it are
	// opaque and are not judged here.
	if s.FollowUpOf != nil && !runIDRE.MatchString(s.FollowUpOf.Run) {
		bad("task spec: follow_up_of.run %q is not a run ID", s.FollowUpOf.Run)
	}
	// The mark the launcher sorts and notifies by (D2040), and nothing else:
	// the vocabulary is closed for rigor's and tier's reason — a near miss is a
	// launcher's bug rather than a run's opinion about a finding — and the
	// field being absent is legal, since a follow-up filed by hand or by a
	// release before this field carries no mark at all.
	if s.FollowUpOf != nil && s.FollowUpOf.Importance != "" && !KnownImportance(s.FollowUpOf.Importance) {
		bad("task spec: follow_up_of.importance %q must be one of %s or empty", s.FollowUpOf.Importance, ImportanceList())
	}
	if s.Branch != "" && !BranchRE.MatchString(s.Branch) {
		bad("task spec: branch %q must be fugaro/<run-id>", s.Branch)
	}
	if s.RunBranch != "" {
		if id, ok := BranchRunID(s.RunBranch); !ok || id != s.RunID || !strings.Contains(s.RunBranch, "--") {
			bad("task spec: run_branch %q must be fugaro/<run_id>--<slug>", s.RunBranch)
		}
		if s.Branch != "" || s.ReviewPRs != nil || s.Mode == recipe.ModeArtifact || s.Mode == recipe.ModeEvaluate || s.Mode == recipe.ModeReview {
			bad("task spec: run_branch is only for a first coding run")
		}
	}
	if s.BaseBranch != "" && !config.ValidBranchName(s.BaseBranch) {
		bad("task spec: base_branch %q must be a plain git branch name", s.BaseBranch)
	}
	if s.PreviousRun != "" && !runIDRE.MatchString(s.PreviousRun) {
		bad("task spec: previous_run %q is not a run ID", s.PreviousRun)
	}
	if s.PreviousRunNewest && s.PreviousRun == "" {
		bad("task spec: previous_run_newest needs previous_run")
	}
	if s.Resumes != "" && !runIDRE.MatchString(s.Resumes) {
		bad("task spec: resumes %q is not a run ID", s.Resumes)
	}
	// A resumed run is a follow-up of the run it continues (Spec.Resumes):
	// the pull request it works on and the chain it is bounded by are that
	// run's, so the members that name them are required beside it and must
	// name the same run. A task that named one run for the chain and another
	// for the pause would continue one run's budget while reading another
	// run's work, which no launcher may write and no run may act on.
	if s.Resumes != "" && !allFollowUp && !resumeNoPR {
		bad("task spec: resumes needs branch and previous_run: a resumed run continues the paused run's chain on its branch")
	}
	if s.Resumes != "" && s.Resumes != s.PreviousRun {
		bad("task spec: resumes names %q and previous_run names %q; a resumed run picks up the pause of the run it continues", s.Resumes, s.PreviousRun)
	}
	if s.Batch != "" && !BatchRE.MatchString(s.Batch) {
		bad("task spec: batch %q must be 1-63 lower-case letters, digits, '.', '_' or '-'", s.Batch)
	}
	// The title's own shape, through the one list the launcher applies to
	// --title (TitleProblem): a title is shown as one line of a terminal
	// and written as a pull request's title, so a hand-written task.json
	// carrying a newline in it is refused here rather than shown.
	// An absent title is legal (TitleLine falls back to the task's first
	// line, as every run before this field did); one that is present has to
	// be a title.
	if s.Title != "" {
		if p := TitleProblem(s.Title); p != "" {
			bad("task spec: title %s", p)
		} else if safetext.Field(s.Title) != s.Title {
			// The launcher stores only safetext.Field's form of a title
			// (titleFlag), so one holding what that drops — a bidi
			// override, a zero-width character, untrimmed or repeated
			// spaces — was not written by it, and would otherwise reach
			// the pull request's title (prTitle) verbatim.
			bad("task spec: title %q is not in its sanitised form (bidi, zero-width or other invisible characters, or untrimmed or repeated spaces)", s.Title)
		}
	}
	// The plan task's own shape, through the one list the launcher applies
	// to --plan-task (PlanTaskProblem): the id is shown as text in the
	// console and joins a run to a node of a plan's graph, so a
	// hand-written task.json carrying a path or a control character in it
	// is refused here rather than shown. An absent id is legal — the
	// common case, a launch that named no task.
	if s.PlanTask != "" {
		if p := PlanTaskProblem(s.PlanTask); p != "" {
			bad("task spec: plan_task %s", p)
		}
	}
	// The spec a launched review is checked against (Spec.ReviewSpec, R2),
	// through the one list the launcher applies before it writes anything
	// (ReviewSpecProblem): a block the launcher accepts has to be one the
	// runner accepts, or the launch writes a task the review job then refuses
	// at bootstrap. An absent block is legal — an in-run review, and every
	// spec written before this field, carry none.
	if p := ReviewSpecProblem(s.ReviewSpec); p != "" {
		bad("task spec: review_spec %s", p)
	}
	// The person's own words on a findings follow-up (Spec.OwnText, R2): they
	// are quoted as the brief only when the launch marked its task text as
	// carrying a reviewer's findings too, so a task that carries own_text
	// without that mark is one whose text a reader cannot take apart (F30).
	// The text itself is held to the same cap as the spec's own two texts.
	if s.OwnText != "" && !s.FromFindings {
		bad("task spec: own_text needs from_findings: it is the person's own words beside a review's findings, and a launch that did not mark them has none to keep apart")
	}
	if p := ReviewSpecTextProblem("own_text", s.OwnText); p != "" {
		bad("task spec: %s", p)
	}
	// config.ClaudeAccountNameRE and config.MaxClaudeAccountNameLen are the
	// single source of truth for a named account's shape (internal/config/
	// claude_accounts.go, Task 1): this package imports them rather than
	// keeping its own copy, so the two can never silently drift apart the
	// way an earlier version of this check did. config's own reserved name
	// comes with them, and its sentence with it: a launcher that accepts an
	// account name the runner refuses writes a task the run then dies on
	// after it was paid for, so the two refuse the same names in the same
	// words (config.ReservedClaudeAccountName).
	//
	// The account axis's values that are not accounts at all
	// (config.AnthropicKeyAccount, the project's own Anthropic API key, and
	// config.ProviderKeyAccount, the project's provider key) are admitted here
	// as their own case rather than by loosening the shape rule, which is what
	// those spellings exist for: both are outside ClaudeAccountNameRE by
	// construction. A review launch names one as the run's own credential
	// (internal/cli's claudeAccountFor, D1417), so the spec a review is stored
	// as carries it, and the runner resolves the class's model path from
	// exactly that field (internal/runner's checkReviewClassModelPath). Each is
	// written where an account is REFERENCED and never defined
	// (config.ValidClaudeAccountRef, config.ValidateClaudeAccounts), which is
	// why this is the same reference the launcher already made.
	switch {
	case s.OAuthToken == "":
	case s.OAuthToken == config.DefaultClaudeAccount:
		bad(`task spec: oauth_token must not be "default": the empty value already means the repository's default account`)
	case config.ReservedClaudeAccountName(s.OAuthToken):
		bad("task spec: oauth_token: %s", config.ReservedClaudeAccountNameMessage)
	case config.AxisNonAccountValue(s.OAuthToken):
		// Valid, and deliberately before the shape rule: neither value matches
		// it, and neither is an account name to judge as one.
	case len(s.OAuthToken) > config.MaxClaudeAccountNameLen:
		bad("task spec: oauth_token %q must be at most %d characters", s.OAuthToken, config.MaxClaudeAccountNameLen)
	case !config.ClaudeAccountNameRE.MatchString(s.OAuthToken):
		bad("task spec: oauth_token %q is not a Claude account name", s.OAuthToken)
	}
	// The run's own rigor request: the mode it asks for, and the paths it
	// declares. Both are the launcher's, both are checked here as well as at
	// the launcher (the rule TitleProblem follows: a request the launcher
	// accepts has to be one the runner accepts, or the launch writes a task
	// the run then refuses at bootstrap), and an absent request is legal —
	// it is what every launch without the flags carries.
	if s.Rigor != "" && !rigor.Known(s.Rigor) {
		bad("task spec: rigor %q must be one of %s or empty", s.Rigor, rigor.RigorList())
	}
	// The expectation envelope's own two fields (T8.1): the tier's vocabulary
	// is closed the way rigor's is, and the expected scope is bounded the way
	// Spec.Paths is — the same constants, because both are lists of paths a
	// hand-written task.json can make arbitrarily long and every entry of both
	// is matched against something.
	if s.Tier != "" && !tier.Known(s.Tier) {
		bad("task spec: tier %q must be one of %s or empty", s.Tier, tier.List())
	}
	// The engine this run runs (Spec.Engine, fugaro run --engine): a NAME of
	// the published catalog, and never a model or a credential (D4130,
	// D4131). The shape rule is EngineNameRE's, which
	// schemas/task.schema.json carries as its own pattern, so a model ID is
	// refused here rather than resolved against the node. An absent engine is
	// legal — the common case, and every launch that names none — and is what
	// makes the runner run the project's own choice.
	if s.Engine != "" && !EngineNameRE.MatchString(s.Engine) {
		bad("task spec: engine %q must be a name of 1-32 letters, digits or '-', never a model (fugaro run --engine)", s.Engine)
	}
	if len(s.ExpectedScope) > MaxDeclaredPaths {
		bad("task spec: expected_scope must name at most %d paths", MaxDeclaredPaths)
	}
	for i, p := range s.ExpectedScope {
		switch {
		case strings.TrimSpace(p) == "":
			bad("task spec: expected_scope[%d] is empty", i)
		case len(p) > MaxDeclaredPathBytes:
			bad("task spec: expected_scope[%d] is longer than %d bytes", i, MaxDeclaredPathBytes)
		}
	}
	if len(s.Paths) > MaxDeclaredPaths {
		bad("task spec: paths must name at most %d paths", MaxDeclaredPaths)
	}
	for i, p := range s.Paths {
		switch {
		case strings.TrimSpace(p) == "":
			bad("task spec: paths[%d] is empty", i)
		case len(p) > MaxDeclaredPathBytes:
			bad("task spec: paths[%d] is longer than %d bytes", i, MaxDeclaredPathBytes)
		}
	}
	// The promote block (Spec.Promote, fugaro run --promote): the area it
	// names and this repository's part of it. The level it raises the area to
	// is Spec.Rigor, and a promote task that carries none is refused rather
	// than resolved: the level is the whole of what the run changes about the
	// area, so a promote task without one would be a run that does nothing
	// under a name that says it raises something.
	if p := s.Promote; p != nil {
		if msg := p.Problem(); msg != "" {
			bad("task spec: promote %s", msg)
		}
		if s.Rigor == "" {
			bad("task spec: promote names no rigor level: a promote run says which level it raises the area to (fugaro run --promote --mode LEVEL)")
		}
		if s.ReviewPRs != nil {
			bad("task spec: promote and review_prs don't go together: a promote run raises an area's level, and a review run reads pull requests")
		}
	}
	// Mode is the recipe's mode, so the only values a spec may carry are
	// the recipe modes; "" (the launcher could not resolve a recipe, or the
	// recipe is implement or review) is legal and means "the runner reads
	// it from the resolved recipe".
	switch s.Mode {
	case "", recipe.ModeImplement, recipe.ModeReview, recipe.ModeArtifact, recipe.ModeEvaluate:
	default:
		bad("task spec: mode %q must be %s, %s, %s, %s or empty", s.Mode, recipe.ModeImplement, recipe.ModeReview, recipe.ModeArtifact, recipe.ModeEvaluate)
	}
	// ReviewClass is the diagnosis launch's marker and only ever rides a
	// mode: artifact spec (the field's own comment); every other mode is
	// either already a review class of its own or a shape no launcher writes
	// it for, so a spec carrying it elsewhere is refused here rather than
	// admitted to the review-only job's container by a field alone.
	if s.ReviewClass && s.Mode != recipe.ModeArtifact {
		bad("task spec: review_class is only for mode %s, and this spec's mode is %q", recipe.ModeArtifact, s.Mode)
	}
	// The entries' own shapes only. What an input NAME may be — no absolute
	// path, no ".." element, no NUL or newline, a length limit, no duplicate
	// — is deliberately NOT checked here: the runner applies that list where
	// the name becomes a filesystem path (design §8.2), and the launcher
	// applies it where the name is chosen. Refusing those shapes here would
	// make the runner's own check unreachable — this decoder runs first —
	// and the list belongs beside the write it protects.
	for i, in := range s.Inputs {
		// The same predicate the launcher's InputNameProblem applies to a
		// name, so that a name this refuses is a name the launcher refuses
		// before it uploads anything (InputNameBlank).
		if InputNameBlank(in.Name) {
			bad("task spec: inputs[%d].name is required", i)
		}
		if in.Bytes < 0 {
			bad("task spec: inputs[%d].bytes must not be negative", i)
		}
		if !inputSHA256RE.MatchString(in.SHA256) {
			bad("task spec: inputs[%d].sha256 %q must be 64 lower-case hex digits, the sha256 of the file", i, in.SHA256)
		}
	}
	// The pair block (A1.1): its own closed vocabularies, and the shapes the
	// pair's own fairness rests on. A challenger must be a shadow that never
	// publishes (D554) and must name the coder model it runs (D555) — the one
	// difference between the arms — while a champion publishes as an unsampled
	// run and runs no challenger, so the three fields that describe one are
	// refused on it rather than ignored. That last rule is what keeps a task
	// and the record the runner echoes from it (A2.1) in step with the
	// published result schema, which refuses a champion carrying any of the
	// three. The slot (D728) is judged the same way: it is a closed value,
	// and the champion's run ID goes with a challenger at a review slot and
	// with nothing else, so a block that describes no pair any runner could
	// run is refused here rather than at bootstrap. An absent block is legal,
	// and is what every launch writes today.
	if ab := s.AB; ab != nil {
		if strings.TrimSpace(ab.PairID) == "" {
			bad("task spec: ab.pair_id is required")
		}
		if !slices.Contains(ABArms, ab.Arm) {
			bad("task spec: ab.arm %q must be %s or %s", ab.Arm, ABArmChampion, ABArmChallenger)
		}
		if ab.Slot != "" && !slices.Contains(ABSlots, ab.Slot) {
			bad("task spec: ab.slot %q must be %s, %s, %s or %s, or empty for %s", ab.Slot,
				ABSlotCoder, ABSlotL1, ABSlotL2, ABSlotL3, ABSlotCoder)
		}
		// The champion's run ID belongs to a challenger at a review slot
		// (D728): that arm replays a level over the champion's own recorded
		// patch (B1.2) and so cannot be run without naming the run it reads,
		// while a champion is the run its own block names and a coder pair's
		// challenger runs the task itself. A field that described neither is
		// refused rather than ignored, the way the three above are.
		if ab.ChampionRun != "" && (ab.Arm != ABArmChallenger || !ab.EffectiveSlot().IsReviewer()) {
			bad("task spec: ab.champion_run belongs to a challenger at a review slot (ab.slot %s, %s or %s): a coder pair's challenger runs the task itself, and a champion is the run it names",
				ABSlotL1, ABSlotL2, ABSlotL3)
		}
		switch ab.Arm {
		case ABArmChampion:
			if ab.Publish != "" {
				bad("task spec: ab.publish must be empty on a champion, which publishes as an unsampled run")
			}
			if ab.Challenger != "" {
				bad("task spec: ab.challenger describes a challenger, and this arm is the champion")
			}
			if ab.ChallengerSource != "" {
				bad("task spec: ab.challenger_source describes a challenger, and this arm is the champion")
			}
		case ABArmChallenger:
			if !slices.Contains(ABPublishes, ab.Publish) {
				bad("task spec: ab.publish must be %q on a challenger: a challenger's arm never publishes", ABPublishNone)
			}
			if strings.TrimSpace(ab.Challenger) == "" {
				bad("task spec: ab.challenger is required on a challenger: the coder model is the arms' one difference")
			}
			if ab.ChallengerSource != "" && !slices.Contains(ABChallengerSources, ab.ChallengerSource) {
				bad("task spec: ab.challenger_source %q must be %s or empty", ab.ChallengerSource, ABChallengerOwner)
			}
			// The replay's own input: the pair is only comparable if the
			// challenger reads a real run's patch, so the ID is a run ID here
			// the way run_id is — a blank or invented one would send the
			// runner looking for an object nobody wrote (B1.2).
			if ab.EffectiveSlot().IsReviewer() && !ValidRunID(ab.ChampionRun) {
				bad("task spec: ab.champion_run %q must be the champion's run ID, the way run_id looks", ab.ChampionRun)
			}
		}
		// The challenger never travels as an override (D555): with no
		// per-role models, Overrides.Model reaches every stage (Spec.Apply),
		// so a task carrying both would move the reviewer the arms share and
		// the review signals would stop being comparable. The launcher writes
		// the model into the block instead, and the runner applies it to the
		// coder role alone.
		if s.Overrides.Model != "" {
			bad("task spec: ab and overrides.model don't go together: the challenger travels in ab, never as an override")
		}
	}
	// The author's own shape (A2a), through the one list the launcher applies
	// to the address it fills in (AuthorProblem): the two fields become git
	// header values, so a hand-written task.json carrying a newline or an
	// angle bracket in one is refused here rather than committed.
	if s.Author != nil {
		if p := AuthorProblem(*s.Author); p != "" {
			bad("task spec: author %s", p)
		}
	}
	o := s.Overrides
	if o.ReviewRounds != nil && (*o.ReviewRounds < 1 || *o.ReviewRounds > 10) {
		bad("task spec: overrides.review_rounds must be between 1 and 10")
	}
	// Zero is not "unlimited" here: it would silently drop --max-budget-usd
	// for a task that asked to change the cap.
	if o.MaxBudgetUSD != nil && *o.MaxBudgetUSD <= 0 {
		bad("task spec: overrides.max_budget_usd must be greater than 0")
	}
	if o.TotalTimeout != "" {
		if d, err := time.ParseDuration(o.TotalTimeout); err != nil || d <= 0 {
			bad("task spec: overrides.total_timeout %q must be a positive duration such as 45m", o.TotalTimeout)
		}
	}
	// The chain's four limits are caps, and the value that is not a cap is
	// the value refused — zero included, for the reason max_budget_usd
	// refuses it: absence is how a task says it has no chain limit, so a
	// zero would leave the reader with one meaning for "not there" and
	// another for a number, and a chain that started with zero remaining
	// would refuse every run it continued.
	if o.MaxUSD != nil && *o.MaxUSD <= 0 {
		bad("task spec: overrides.max_usd must be greater than 0")
	}
	if o.MaxTokens != nil && *o.MaxTokens <= 0 {
		bad("task spec: overrides.max_tokens must be greater than 0")
	}
	if o.MaxTime != "" {
		if d, err := time.ParseDuration(o.MaxTime); err != nil || d <= 0 {
			bad("task spec: overrides.max_time %q must be a positive duration such as 45m", o.MaxTime)
		}
	}
	if o.MaxReviewRounds != nil && *o.MaxReviewRounds < 1 {
		bad("task spec: overrides.max_review_rounds must be greater than 0")
	}
	if rc := s.Recipe; rc != nil {
		switch {
		case !recipe.IsNameOrCopy(rc.Name):
			bad("task spec: recipe.name %q is not a recipe name or the name of the project's copy of one", rc.Name)
		case rc.Source == string(recipe.SourceRepo):
			if rc.YAML != "" || rc.SHA256 != "" {
				bad("task spec: a repo recipe is read from the checkout; recipe.yaml and recipe.sha256 must be empty")
			}
		case rc.Source == string(recipe.SourceProject) || rc.Source == string(recipe.SourceCatalog):
			if rc.YAML == "" || len(rc.YAML) > recipe.MaxBytes {
				bad("task spec: recipe.yaml must hold the recipe, at most %d bytes", recipe.MaxBytes)
			} else if rc.SHA256 != recipe.Sum([]byte(rc.YAML)) {
				bad("task spec: recipe.sha256 does not match recipe.yaml")
			}
		default:
			bad("task spec: recipe.source must be repo, project or catalog")
		}
	}
	if pl := s.ProjectLayer; pl != nil {
		switch {
		case pl.YAML == "" || len(pl.YAML) > config.ReposMaxBytes:
			bad("task spec: project_layer.yaml must hold the project layer, at most %d bytes", config.ReposMaxBytes)
		case pl.SHA256 != config.LayerSum([]byte(pl.YAML)):
			bad("task spec: project_layer.sha256 does not match project_layer.yaml")
		}
		if pl.Generation < 0 {
			bad("task spec: project_layer.generation must not be negative")
		}
	}
	// The report run's manifest (T3.6): the records the digest step may read.
	// The IDs are shape-checked, since every one of them names an object the
	// job will read, and the list is bounded; both are also the schema's own
	// rules (schemas/task.schema.json).
	//
	// A manifest is accepted only under a recipe whose first step is digest,
	// the step that reads it. A repository recipe carries only its name here
	// (Recipe.YAML is empty by the rule above), so the text to judge is not
	// in this spec: the launcher judges the file it resolved and refuses a
	// manifest it cannot vouch for, and the runner resolves that recipe at
	// the task's ref. Every other recipe carries its text, and a manifest
	// under one is refused here.
	if len(s.DigestRuns) > 0 {
		if len(s.DigestRuns) > MaxDigestRuns {
			bad("task spec: digest_runs must name at most %d runs", MaxDigestRuns)
		}
		for i, id := range s.DigestRuns {
			if !ValidRunID(id) {
				bad("task spec: digest_runs[%d] %q must look like 20260926-221530-a1b2", i, id)
			}
		}
		switch {
		case s.Recipe == nil:
			bad("task spec: digest_runs needs a recipe whose first step is digest")
		case s.Recipe.Source != string(recipe.SourceRepo) && !RecipeUsesDigest(s.Recipe.YAML):
			bad("task spec: digest_runs needs a recipe whose first step is digest, and recipe %s is not one", s.Recipe.Name)
		}
	}
	// The stored reports a commit run carries (periodic-reviews R9): each is an
	// object the job will download by name and write into a committed path, so
	// its own claims are shape-checked the way an input's are — and only here,
	// because what a report NAME may be is the step's own check, applied where
	// the name becomes a path in the repository
	// (internal/runner/reports_commit.go): refusing the mirror's shape here
	// would make that check unreachable, since this decoder runs first.
	//
	// The pairing is this decoder's, the way digest_runs' is: a launcher that
	// handed report objects to a recipe with no commit_reports step has written
	// a task nobody meant, and the objects would be read by nothing. A
	// repository recipe carries only its name here (Recipe.YAML is empty by the
	// rule the digest manifest's arm states), so the files to judge are not in
	// this spec and the launcher is where they were judged.
	if len(s.Reports) > 0 {
		for i, rf := range s.Reports {
			if InputNameBlank(rf.Name) {
				bad("task spec: reports[%d].name is required", i)
			}
			if rf.Bytes < 0 {
				bad("task spec: reports[%d].bytes must not be negative", i)
			}
			if !inputSHA256RE.MatchString(rf.SHA256) {
				bad("task spec: reports[%d].sha256 %q must be 64 lower-case hex digits, the sha256 of the report", i, rf.SHA256)
			}
		}
		switch {
		case s.Recipe == nil:
			bad("task spec: reports needs a recipe whose first step is commit_reports")
		case s.Recipe.Source != string(recipe.SourceRepo) && !RecipeUsesCommitReports(s.Recipe.YAML):
			bad("task spec: reports needs a recipe whose first step is commit_reports, and recipe %s is not one", s.Recipe.Name)
		}
	}
	// The level block's own rules, through the ONE set of them
	// (config.ReviewLevels.Validate), because the same block is a
	// configuration layer's agent.levels and both readers have to refuse the
	// same documents. The launcher applies them before it writes anything,
	// and this is the runner's own check: a hand-written task.json that
	// names an unknown effort reaches no stage, since the effort is written
	// into the agent's environment (L4.3) and Claude Code would take a value
	// it does not know without a word.
	if s.ReviewLevels != nil {
		if err := s.ReviewLevels.Validate(); err != nil {
			bad("task spec: review_levels: %v", err)
		}
	}
	if k := s.KnownFailures; k != nil {
		if p := k.Problem(); p != "" {
			bad("task spec: known_failures.%s", p)
		}
	}
	return errors.Join(errs...)
}

// Marshal encodes the spec as indented JSON.
func (s *Spec) Marshal() ([]byte, error) { return json.MarshalIndent(s, "", "  ") }

// Digest names a stored task.json by its exact bytes. Never take it over a
// re-encoding: a task written by another release does not encode back to itself.
func Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Apply writes the overrides into the repository config and selected workflow.
func (s *Spec) Apply(c *config.Config, w *config.Workflow) error {
	o := s.Overrides
	if o.ReviewRounds != nil {
		c.Agent.ReviewRounds = *o.ReviewRounds
	}
	if o.MaxBudgetUSD != nil {
		c.Agent.MaxBudgetUSD = *o.MaxBudgetUSD
	}
	if o.Model != "" {
		if c.Agent.Models.Coder == "" && c.Agent.Models.Reviewer == "" {
			// No per-role models: the override keeps the reach it always
			// had, every stage.
			c.Agent.Model = o.Model
		} else {
			c.Agent.Models.Coder = o.Model
		}
	}
	if o.TotalTimeout != "" {
		d, err := time.ParseDuration(o.TotalTimeout)
		if err != nil {
			return fmt.Errorf("overrides.total_timeout: %w", err)
		}
		if d <= w.Timeouts.FinalizeReserve.Duration {
			return fmt.Errorf("overrides.total_timeout %s must be longer than the workflow's timeouts.finalize_reserve %s", d, w.Timeouts.FinalizeReserve.Duration)
		}
		w.Timeouts.Total.Duration = d
		w.Timeouts.Stage.Duration = min(w.Timeouts.Stage.Duration, d)
	}
	return nil
}

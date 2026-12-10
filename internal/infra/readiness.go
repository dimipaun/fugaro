package infra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	secretmanager "google.golang.org/api/secretmanager/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
)

// MissingKind says what a readiness gate is waiting for.
type MissingKind string

// The kinds of gate.
const (
	// MissingSecret is a secret the job mounts that has no version.
	MissingSecret MissingKind = "secret"
	// MissingImage is the job's image, not built yet.
	MissingImage MissingKind = "image"
	// MissingNote is not a gate at all: something a person should read about
	// this deploy, reported so it is not a surprise later — what the run will
	// need in one case (the optional Anthropic key: the job deploys without it,
	// and a call that needs Anthropic is refused until a key is stored), or a
	// name the deploy leaves alone and no step can be printed for (D2313's
	// ignored repository-level secret).
	MissingNote MissingKind = "note"
	// MissingFirebase is a job that does not carry both the RTDB URL and the
	// Firebase web key — carries neither, or only one of the two — so a run
	// of it cannot read the project's policy
	// (D11, plan task 1.4 step 2). It gates the job only once a policy
	// exists: an installation that has not adopted the model is not
	// blocked, it is warned. The gate has two shapes, because a job's
	// deployment does: a job that does not exist yet is left undeployed
	// (this Missing, Deployed false), and one that already exists — which
	// nothing ever un-deploys (P7a) — is refused outright, in Readiness's
	// loop rather than here.
	MissingFirebase MissingKind = "firebase"
)

// Missing is something a workflow's job needs that doesn't exist yet.
type Missing struct {
	Workflow string
	Kind     MissingKind
	Reason   string
	// Deployed means the job exists and stays deployed anyway, so this is
	// a warning; otherwise the job isn't deployed until it is fixed.
	Deployed bool
	// Check means the job is the daily image check's, not Workflow's.
	Check bool
}

func (m Missing) String() string {
	// A note gates nothing, and says only itself: no job is mentioned, so
	// nobody reads it as one that didn't deploy.
	if m.Kind == MissingNote {
		return m.Reason
	}
	if m.Check {
		if m.Deployed {
			return "the daily image check (its job exists and stays deployed): " + m.Reason
		}
		return "the daily image check (its job, invoker grant and schedule are not deployed yet): " + m.Reason
	}
	if m.Deployed {
		return fmt.Sprintf("workflow %s (its job exists and stays deployed): %s", m.Workflow, m.Reason)
	}
	return fmt.Sprintf("workflow %s (its job is not deployed yet): %s", m.Workflow, m.Reason)
}

// errFound stops a listing at its first match.
var errFound = errors.New("found")

// OptionalSecret reports whether a job may go without this logical secret.
// Only one may: the Anthropic API key, mounted whenever the secret has a
// version, because a run whose models all route through providers needs none
// (design docs/project-centric/spec.md §6.1). Everything else a job mounts
// is required for the job to work at all.
func OptionalSecret(logical string) bool { return logical == config.AnthropicSecret }

// carriesFirebase reports whether a workflow's job carries what a run needs
// to read the project's policy: the database's address and the Firebase web
// key, both of which budgetEnv writes whenever the installation has them,
// whatever the budget mode (plan task 1.4 step 1 — the key is not optional:
// the token exchange needs it). A job that carries them is not promised a
// policy, only able to read one; whether one exists is Readiness's
// PolicyExists.
func carriesFirebase(ws WorkflowSpec) bool {
	return ws.Env[RTDBURLEnv] != "" && ws.Env[FirebaseAPIKeyEnv] != ""
}

// dropMount removes a logical secret from a job's mounts: the variable it
// would become is deleted, so no secret_key_ref points at a secret with no
// version (Cloud Run checks a job's secrets when it creates it), and the
// runner's redaction list is rebuilt from the variables that are left.
func dropMount(ws WorkflowSpec, logical string) {
	for env, l := range ws.SecretEnv {
		if l == logical {
			delete(ws.SecretEnv, env)
		}
	}
	delete(ws.SecretIDs, logical)
	if ws.Env != nil {
		ws.Env[runner.SecretEnvsVar] = redactionEnvs(ws.SecretEnv)
	}
}

// dropModelMounts removes from a job's mounts the variables that carry the
// model credentials the credentials service serves to it. It is called for a
// repository whose switch is on and for no other (spec.go's workflow()),
// which is the one gate left: KS13 made the switch mean R12's fact in full —
// the service serves every model key the repository's calls need — and KS14
// removed the tfvars arm and modules/workflow/sa.tf's clauses that used to carry
// a second copy of this answer, so a caller that no longer gates the call would
// take the credential away from a repository the service does not serve.
//
// Which mounts those are is config.IsModelSecretEnv's predicate, one variable
// at a time: every model credential the job mounts, since there is no arm left
// that serves anything less. The old mixed stage account exception went with
// the `anthropic` arm it lived in.
//
// A job whose account keeps its accessor while a mount goes, or the reverse,
// is a job Cloud Run refuses to create: it checks the mounting account's read
// access on every secret it is given, so the mount and the grant have to go
// together (C1.20; the module's local.job_secret_names is the other half of the
// same rule — which is now the whole of the rule for a model name too, since
// the module plans no model accessor at all).
//
// It is deliberately not dropMount: that one also deletes the name from
// SecretIDs, and here the CONTAINER has to stay. The job's model secret is
// declared in the repository root's own secrets.tf (rs.Secrets, filled from
// SecretIDs), it carries prevent_destroy, and it may still hold the value the
// installation used before it opted in: dropping it from the spec would plan
// its destruction (which prevent_destroy refuses, failing the whole plan) and
// make Retirements report a live container as retired. Only the mount goes;
// the container is left exactly where it is — which is also what the guard
// reads to admit the accessor this drop takes away: a name still declared and
// no longer mounted is this drop's or dropVaultMounts', and retire.go's
// OwnRemovalsAllowDelete tells the two apart by VaultSecretNames (B2.7). So
// a drop added later that keeps a container has to record its names the way
// dropVaultMounts does, or the run owes the operator a flag for a delete
// fugaro itself decided.
func dropModelMounts(ws *WorkflowSpec) {
	for env := range ws.SecretEnv {
		if !config.IsModelSecretEnv(env) {
			continue
		}
		// The name is kept before the mount goes: a provider key's logical
		// name is the owner's own and says nothing about being a model
		// credential, so the variable this drop is reading it as is the only
		// evidence a reader with a container and no job has
		// (ServedModelSecretNames, config.IsServiceHeldModelSecret).
		ws.ServedModelSecretNames = append(ws.ServedModelSecretNames, ws.SecretEnv[env])
		delete(ws.SecretEnv, env)
	}
	slices.Sort(ws.ServedModelSecretNames)
	if ws.Env != nil {
		ws.Env[runner.SecretEnvsVar] = redactionEnvs(ws.SecretEnv)
	}
}

// copiedWorkflowSecret is whether a name is one the project record marks copied
// (IS6): the value the installation holds in its fugaro_p_<name> grammar, so
// the run's fetch has something to be served. copied is Inputs.CopiedWorkflowSecrets,
// and a NIL one means the caller read no record at all — every name is then
// taken, which is the spec every release before IS6 computed and what a command
// that reads no record (fugaro image, fugaro doctor, --print-vars) must get. An
// empty, non-nil list is a read record that marks nothing.
func copiedWorkflowSecret(copied []string, name string) bool {
	if copied == nil {
		return true
	}
	return slices.Contains(copied, name)
}

// dropVaultMounts removes from a job's mounts the variables that carry the
// workflow's OWN secrets when the credentials service fetches them for it
// (B3.8, S3; D2072's shape, G17) — the repository is one the installation hands
// the service's address (the caller's own condition) and
// config.VaultFetchedSecretClasses names the class secrets of this kind belong
// to (config.VaultSecretClassWorkflow, which the list has carried since the
// flip's second commit; with the list empty this call is a no-op).
//
// The names go into ws.VaultSecretNames, which is the half the tfvars carry to
// the module: it drops the job's accessor on each of them, and drops the job's
// mount with it. Read beside dropModelMounts, this is the same two-halves rule:
// the mount this drops and the accessor the module takes away are one answer,
// read from one list.
//
// It is deliberately not dropMount: the CONTAINER has to stay. The service
// reads it, D2074's grant is on it, and B3.1's record names it as the container
// a run's fetch is served from — dropping it from the spec would plan its
// destruction (prevent_destroy refuses that, failing the whole plan), leave the
// record naming a container that is gone, and make Retirements report a live
// container as retired.
//
// Which of the workflow's secrets are on this path is asked twice, and the two
// questions are not one. copied is the project record's own list
// (Inputs.CopiedWorkflowSecrets): only a name whose value the installation
// already holds in the fugaro_p_<name> grammar is fetched, because a fetch of
// one it does not hold yet fails for the run that declares it — and a name IS5
// skipped keeps its mount, its accessors and its copy until a later update
// copies it (IS6, D3325). projectWide is the second, older question and it is
// D2313's: a repository-level name the ruling leaves storeless for this
// repository (config.RepoSecretsOff, ignoredRepoSecret) is not mounted either —
// Readiness drops that mount below — and B3.1's record holds no row for it, so
// the service has no value to answer with and a job that gave up the mount
// would be a run with nothing to read. It is the same eligibility
// ignoredRepoSecret reads off RepoSpec.ProjectSecretCandidates
// (ProjectSecretCandidate, which is what the record's own rows are built from),
// and not a narrower reading of the local config's project_secrets block — a
// name admitted through workflow_secrets, a swept reserved name, an account's
// or a provider's own key is one the record does hold a row for, and the flip
// is about every name the service can serve.
//
// The two are separate arguments rather than one predicate because they answer
// for different runs: projectWide's clause only fires while D2313's door is on
// (internal/infra's own tests open it, as internal/cli's do), and a copied name
// is not fetched there either — with the door off, this drop is the copied
// list's answer alone.
//
// An empty class list returns before the loop rather than leaving it empty: the
// flip's inert state must leave the job exactly as it found it, the redaction
// list included, whatever the job happens to mount (D147's shape for a
// repository the switch holds off).
func dropVaultMounts(ws *WorkflowSpec, w config.Workflow, copied []string, projectWide func(string) bool) {
	// A repository with no service, or one whose switch is off, never reaches
	// this call: the caller asks the switch, which is the same answer the runner
	// reads off its own environment — no address, no fetch.
	if !config.VaultFetchesClass(config.VaultSecretClassWorkflow) {
		return
	}
	for _, s := range w.Secrets {
		if !copiedWorkflowSecret(copied, s.Name) {
			continue
		}
		if config.RepoSecretsOff && config.RepoLevelSecret(s.Name) && !projectWide(s.Name) {
			continue
		}
		if _, mounted := ws.SecretEnv[s.Env]; !mounted {
			// A mount an earlier drop already took (the model credentials'
			// class is keyed by variable, so a name declared under `secrets:`
			// cannot be one of those) is not one to grant the service on: the
			// module's set is one grant per container the job mounts (D2074).
			continue
		}
		delete(ws.SecretEnv, s.Env)
		ws.VaultSecretNames = append(ws.VaultSecretNames, s.Name)
	}
	slices.Sort(ws.VaultSecretNames)
	ws.VaultSecretNames = slices.Compact(ws.VaultSecretNames)
	if ws.Env != nil {
		ws.Env[runner.SecretEnvsVar] = redactionEnvs(ws.SecretEnv)
	}
}

// Readiness decides, from what exists, what the plan may deploy. It
// returns a deep copy of spec with the gates applied (spec itself is not
// changed, and shares no map or slice with the result) and what is still
// missing:
//   - A workflow's job is deployed when it already exists (a job is never
//     removed), or when the image it runs has a latest tag where that image
//     lives — the installation's shared registry for a catalog entry, the
//     repository's own registry for an image the catalog does not hold — and
//     every secret it mounts has an enabled version.
//   - An existing job keeps its current image until the spec's image has
//     a latest tag, so no apply points a job at a missing image. A job
//     with no image and an unbuilt spec image is refused (a user error).
//   - A job account keeps the display name discovery found (ex).
//   - The daily check's job, its invoker grant and its Scheduler job are
//     deployed when the check job already exists, or when every secret it
//     mounts (the provider credential) has an enabled version: Cloud Run
//     checks a job's secrets when it creates it.
//   - The daily check's schedule stays paused until every workflow it
//     covers has a build record, so no unattended build starts for an
//     image nobody has built on purpose.
//
// door is the door the caller is running ("update", "setup"), and it names
// the one command a missing secret's fix may print that is not a `secrets
// set` line: the run's own door, for a name only the published node admits
// (SecretFix). Every other fix is the same line whatever door reads it, so
// this is the whole of what the caller's door decides.
//
// planOnly is fugaro update's --plan-only, and it exempts the refusals
// that exist to stop a *change* rather than to describe a state: this function
// returns one, for an existing job this apply would deploy without the backend
// a published policy is read through (D11). A plan is read-only, so it may be
// shown whatever the apply would refuse — the same exemption init.go's
// planRepo applies to refuseClonesNotShipped and the --retire/--plan-only
// pair, and the reason is the same: an operator who cannot see the plan cannot
// fix what the refusal is about. What plan-only does not do is hide the
// problem: the gate above still reports MissingFirebase for that job, so the
// plan prints the job as one that cannot be deployed until the backend is
// configured.
func Readiness(ctx context.Context, c *Clients, spec RepoSpec, ex Existing, planOnly bool, door string) (RepoSpec, []Missing, error) {
	out := cloneRepoSpec(spec)
	tg := target{project: spec.GCPProject, number: ex.ProjectNumber}
	// A secret a repository's own Terraform module once created can stop
	// being computed by the current config (a provider that was eligible
	// everywhere under §3a, now excluded by a newly added list). Its
	// container must stay in Terraform's for_each -- prevent_destroy would
	// otherwise fail the next plan outright (P2, extended; N4) -- so every
	// correctly-labelled one discovery found is unioned back in. Only the
	// mount is dropped, by SecretMounts's own, config-driven output.
	//
	// A model credential this run releases (CopiedModelSecrets, KS15/D3005) is
	// not in ExtraSecrets at all: discovery leaves a released name out of it
	// (discover.go's extraSecrets), which is what keeps this union from
	// bringing a deleted container back. The union is the one reader that
	// turns a live container into a produced address, so a name it never
	// receives is a name no plan re-produces.
	maps.Copy(out.Secrets, ex.ExtraSecrets)
	versions := map[string]bool{} // secret ID → has an enabled version
	var missing []Missing
	// The names D2313 ignores for this repository, collected as the workflow
	// loop meets them and reported once below: one sentence about the file, not
	// one per workflow that declares the name.
	var ignored []string
	hasVersionID := func(id string) (bool, error) {
		ok, seen := versions[id]
		if !seen {
			var err error
			if ok, err = hasEnabledVersion(ctx, c.Secrets, tg, id); err != nil {
				return false, err
			}
			versions[id] = ok
		}
		return ok, nil
	}
	hasVersion := func(logical string) (bool, error) { return hasVersionID(spec.Secrets[logical]) }
	// resolveProject is Readiness's own precedence for a project candidate,
	// through the one helper that decides it (resolveSecretID,
	// ResolveSecretID's own body): while repository-level secrets are
	// retired the project copy wins wherever this repository may use one and
	// it has an enabled version (D2313, #5122), and §5's repo-overrides-
	// project precedence is what a cleared door falls back to. resolved is
	// true exactly when the project copy is the one that resolves; fix names
	// the command that would change that.
	resolveProject := func(logical string) (resolved bool, fix string, err error) {
		// The command that would store a copy, from the one place that
		// decides where it belongs (SecretFix): the bare command when this
		// repository may use a project copy -- which D2 made the default
		// store, so it is what an operator is asked to type, and no longer
		// the --project-wide synonym (plan Task 2.1 step 3, the message
		// half of finding 13) -- and the repository-copy command otherwise.
		fix = SecretFix(spec, logical, "fugaro", door, func(s string) string { return s })
		cand, isCandidate := spec.ProjectSecretCandidates[logical]
		if !isCandidate {
			return false, fix, nil
		}
		if !ex.ProjectSecretsOK[logical] {
			return false, fix, nil
		}
		id, ok, err := resolveSecretID(hasVersionID, spec.Secrets[logical], cand)
		if err != nil {
			return false, fix, err
		}
		if !ok || id != cand {
			return false, fix, nil
		}
		if out.ProjectSecrets == nil {
			out.ProjectSecrets = map[string]string{}
		}
		out.ProjectSecrets[logical] = cand
		return true, fix, nil
	}
	for _, name := range slices.Sorted(maps.Keys(out.Workflows)) {
		ws := out.Workflows[name]
		if dn, ok := ex.DisplayNames[name]; ok {
			ws.ServiceAccount.DisplayName = dn
		}
		// A credential the credentials service holds and the job has given up
		// is not mounted once the installation has opted in (D145, D146; C2.3,
		// review finding F1). The job's account keeps no accessor on it then
		// (modules/workflow/sa.tf), so a container that still declared the
		// mount would be created with a secret reference it cannot resolve —
		// the job is one Cloud Run refuses to create, and every run of that
		// installation fails. The grant and the mount go together, always.
		//
		// Which names those are is config.ServiceHeldSecretNames, and it is
		// empty on this branch: the GitHub App's private key joins it in the
		// release that also stops the job READING the key (C2.2, the runner's
		// fetch of the run's installation tokens from the service). Until then
		// the job keeps both its accessor and its mount, and a GitHub run of an
		// installation that opted in works exactly as it did before — which is
		// what the flip's absence has to mean, since C2.1's mint and C2.2's
		// fetch are not in this tree yet.
		//
		// It is dropped HERE rather than where the pre-readiness spec builds
		// its mounts, and that is the whole point of the placement: the App
		// key's CONTAINER, its operator grants and its project-wide resolution
		// are not the job's and must survive the drop — the build account reads
		// it to clone (`fugaro image build`, the daily check, D148/F3), the
		// service mints from it (C2.1), and an operator stores its versions.
		// Dropping the mount from the spec that feeds rs.Secrets,
		// ProjectSecretCandidates and NeedsBuild would take all four away with
		// it. Readiness is where the plan's mounts are decided (dropMount above
		// does the same for the optional Anthropic key), and the workflows'
		// jobs are the only containers it touches: the check job runs as the
		// BUILD account and keeps its mount (CheckSpec.SecretEnv, which the
		// build account's own accessor matches).
		//
		// With the opt-in off nothing is dropped, list or no list: the job
		// mounts exactly what it mounted before this package knew about the
		// service.
		//
		// The MODEL credentials' mounts are deliberately not dropped here yet:
		// C1.20 is the task that drops them ("no model secret mounted when the
		// service is on"), and it needs the runner to read each from the
		// service first (C1.15).
		// spec.credentialsServiceServes and not the block's presence: a
		// `vertex` repository is handed the block for its runs' address while
		// the service serves it no credential, so its job keeps every mount it
		// has (D3326, F17) — which is what the module's own drops read too
		// (sa.tf's local.service_serves).
		if spec.credentialsServiceServes() {
			for _, logical := range config.ServiceHeldSecretNames {
				dropMount(ws, logical)
			}
			// A proxied repository's git credential is the second family the
			// service holds, and the one whose condition is the repository's
			// rather than the installation's (B1.8, D500, G15): the drop is
			// gated on the fact, so this repository's job alone gives the
			// mount up and every other Bitbucket repository keeps it (G9).
			// Both halves are read — the fact from the published node, the
			// names from config.ProxiedGitSecretNames — because either alone
			// would be a drop nobody asked for. The list names the Bitbucket
			// token since the flip (B1.13 part two), so this loop drops the
			// mount for a proxied repository and for no other, and the
			// accessor half in modules/workflow/sa.tf drops with it.
			if spec.BitbucketProxied {
				for _, logical := range config.ProxiedGitSecretNames {
					dropMount(ws, logical)
				}
			}
		}
		type gate struct {
			kind   MissingKind
			reason string
		}
		var reasons []gate
		var unresolved []string
		// The names D2313 ignores for THIS workflow's job, which the job's own
		// environment states below (runner.IgnoredSecretsVar): the runner is the
		// last reader that could still demand a value for one of them, and its
		// mounts cannot tell it which they are — a job the credentials service
		// serves mounts none of its workflow's secrets (B3.8) — so the plan
		// says it rather than leaving it to be inferred.
		var ignoredHere []string
		for _, logical := range uniqueSecrets(ws) {
			// The project's copy is resolved first: while repository-level
			// secrets are retired it wins wherever this repository may use
			// one (D2313, #5122), and the entry resolveProject writes is
			// what puts it on the job's mount (MountSecretID). The
			// repository's own copy is what a repository with no project
			// copy still reads.
			resolved, fix, err := resolveProject(logical)
			if err != nil {
				return RepoSpec{}, nil, err
			}
			if resolved {
				continue
			}
			ok, err := hasVersion(logical)
			if err != nil {
				return RepoSpec{}, nil, err
			}
			if ok {
				continue
			}
			// D2313: a repository-level secret is accepted and ignored, and
			// this is where that reaches the job. No store can be named for
			// such a name — the branch above would have found the project's
			// copy if this repository could mount one, and both
			// repository-scope forms of `fugaro secrets set` answer the
			// ruling's notice — so its absence is not a gate: the fix below
			// would print a command that stores nothing, and a job held back
			// for it is a repository that can never be brought up. The mount
			// goes with the gate, because a secret_key_ref on a container with
			// no version is a job Cloud Run refuses to create — the shape the
			// optional Anthropic key's branch below has for the same reason.
			// The CONTAINER is untouched: out.Secrets was built before this,
			// and it is what var.repo.secrets carries, so nothing plans a
			// prevent_destroy container's destruction and the value a
			// returning feature wants is still there (D2313).
			if ignoredRepoSecret(spec, logical) {
				dropMount(ws, logical)
				ignored = append(ignored, logical)
				ignoredHere = append(ignoredHere, logical)
				continue
			}
			if spec.DefaultAccountUnused && logical == config.ClaudeOAuthToken {
				// No run of this project's configuration holds the unsuffixed
				// default account (RepoSpec.DefaultAccountUnused), so this job
				// mounts a token nothing of the owner's ever uses and its
				// absence is not a gate: the mount goes the way the optional
				// key's does, so the job still deploys and the repository is
				// not stranded on a name no command of its configuration
				// reaches. What a launch naming the default account anyway
				// (`--token default`) meets is the runner's own refusal of a
				// run that holds no credential, which is a run told what is
				// wrong rather than a repository that cannot be brought up.
				dropMount(ws, logical)
				continue
			}
			if OptionalSecret(logical) {
				// Mounted whenever the secret has a version, and a fact
				// about data rather than about policy, so flipping a
				// routing setting never needs Terraform (design
				// project-centric §6.1). With no version anywhere the
				// mount is dropped and the job deploys anyway: a run whose
				// models all route through providers needs no such key,
				// and a call that needs it is refused by the gateway by
				// name, not blocked here.
				//
				// Not blocked here is the point, but silently was not: with
				// the budget not enforcing nothing routes a call to a
				// provider (config.CheckProviderGateway refuses a provider
				// model in any other mode), so every call goes to Anthropic,
				// and a keyless run fails at agent start. Say so up front,
				// without gating the job (MissingNote): the deploy is right,
				// and the owner hears about the key here rather than from a
				// failed run. The mode is the job's own, the local config's
				// ceiling: a file that enforces under it only makes the note
				// unnecessary, never wrong, since the note never blocks.
				dropMount(ws, logical)
				if ws.Env[BudgetModeEnv] != localcfg.BudgetEnforce {
					missing = append(missing, Missing{Workflow: name, Kind: MissingNote, Reason: fmt.Sprintf(
						"%s has no version: the job deploys without it, and a run that calls Anthropic is refused until a key is stored (%s, then rerun fugaro update)", logical, fix)})
				}
				continue
			}
			unresolved = append(unresolved, logical)
			reasons = append(reasons, gate{MissingSecret, fmt.Sprintf("secret %s has no version: %s", logical, fix)})
		}
		// The job's own environment states which of its workflow's secrets the
		// ruling ignored (D2313), for the runner's reader
		// (runner.IgnoredSecretsVar): the value is the names and not the
		// variables, because the name is the file's own identity for the secret
		// and the one this loop decided about. Written only when there is one: a
		// job whose plan ignored no name carries no such variable and the runner
		// reads its mounts instead, so nothing here claims the plan had spoken
		// where it had nothing to say.
		if len(ignoredHere) > 0 && ws.Env != nil {
			ws.Env[runner.IgnoredSecretsVar] = strings.Join(ignoredHere, ",")
		}
		// D11: project-centric mode requires the Firebase backend, and there
		// is no other way to detect the mode (plan task 1.4 step 2). The
		// runner cannot see a policy without the run's own Firebase identity,
		// and a job deployed without the two variables below would run on the
		// environment ceiling with the project's policy unread and unenforced
		// — silently, because it cannot tell "no policy" from "no way to read
		// one". So once a policy has been published this gates the job;
		// before that it is a note, because an installation that has not
		// adopted the model is not blocked — and the gate is exact about
		// which "once" it means: PolicyExists is read through this machine's
		// own config (internal/cli's policyReadOnce, over budget.rtdb_url), so
		// a config that names no database address cannot see a policy at all
		// and this gate never fires for it, whatever the project holds. That
		// is the gap the note below states in full; the owner accepted it, and
		// what the gate does refuse is the config that can see the policy and
		// would deploy a job unable to read it.
		//
		// The note is for the installation whose local config names a budget
		// and whose job carries no backend to hold it. What it keys on is that
		// config, not the job's FUGARO_BUDGET_MODE: AB5 writes that entry on
		// every job (unset means observe, R3), so a note keyed on the entry
		// would fire for every job of an installation that names no budget at
		// all, and warning that one about a model it never configured is noise
		// on every apply. Its fix is the refusal's own sentence, so one
		// situation has one fix however it is reached. The exception is the
		// branch between the two, which fires only for a job that HAS the
		// backend in the cloud: there the local config is what changed, and the
		// note is about damage this apply would do rather than about a model
		// the owner has not adopted.
		if !carriesFirebase(ws) {
			if ex.PolicyExists {
				reasons = append(reasons, gate{MissingFirebase, fmt.Sprintf(
					"the project has published a policy (%s), which only a job carrying %s and %s can read: set the project's Firebase backend (fugaro update --firebase-project <gcp-project-id>), then run fugaro update for %s",
					projectpolicy.PathShared(), RTDBURLEnv, FirebaseAPIKeyEnv, spec.Name)})
			} else if ex.JobsFirebase[name] {
				// The job has the backend today and this apply would take it
				// away: the local config names no database address (or no
				// web key), so budgetEnv writes a job without either. That is
				// the one case with no other signal at all — the policy
				// cannot be read from a config that has no URL, so
				// ex.PolicyExists is false whatever the project has
				// published, and the jobs would silently stop reading a
				// policy that exists. Loud, but not a gate: the harm is
				// drift, and the fix is one command (L3 of the PR #379
				// review).
				//
				// This note is asked before the generic one below, because
				// the two are true together: a config that has lost
				// budget.rtdb_url still names a budget, so the generic note
				// answers for it too, and this one is the one with damage to
				// name — the jobs that can read the policy today are the ones
				// losing it. The generic note would answer "nothing refuses
				// this deploy" for exactly that apply.
				missing = append(missing, Missing{Workflow: name, Kind: MissingNote, Reason: fmt.Sprintf(
					"workflow %s's job carries %s and %s today and this fugaro update would remove them: the local config names no budget.rtdb_url (or no budget.firebase_api_key), so the job is deployed without the backend and every run of this repository stops reading the project's policy. Restore it with 'fugaro update --firebase-project <gcp-project-id>' (which writes budget.rtdb_url and budget.firebase_api_key), then run fugaro update again",
					name, RTDBURLEnv, FirebaseAPIKeyEnv)})
			} else if spec.BudgetConfigured {
				missing = append(missing, Missing{Workflow: name, Kind: MissingNote, Reason: fmt.Sprintf(
					"the installation's local config names a budget, and this job carries neither %s nor %s, so a run of it could not read a project policy: set the project's Firebase backend (fugaro update --firebase-project <gcp-project-id>), then run fugaro update for %s. Every job of this release names its mode (%s is %s here, and a mode left unset is observe), so what brings this note is the budget the config names rather than the entry itself. Which of the two the local config is missing decides what happens next, and the gate above is exact about it: a config that names budget.rtdb_url sees a published policy, so the day the project publishes one this job stops being deployable until it can read it; a config that names no database address sees none, whatever the project has published — that same config is what the gate reads the node through — so nothing refuses this deploy and the job goes out unable to read a policy that may well exist. That gap is the owner's, accepted on purpose. A launch is held to what the launcher's own config can see and no stricter rule: it refuses a policy it can see and cannot honour, never a budget mode on its own",
					RTDBURLEnv, FirebaseAPIKeyEnv, spec.Name, BudgetModeEnv, ws.Env[BudgetModeEnv])})
			}
		}
		current, exists := ex.Jobs[name]
		// D11's gate needs a second shape for a job that already exists, and
		// the review of PR #379 is why: DeployJob is never false for an
		// existing job (P7a, below), so the Missing above would be reported
		// while this apply deployed the very job it is about. A job that
		// exists is deployed by this apply whatever the gate says, so here
		// the refusal is the apply's: deploying it without the backend takes
		// the published policy away from every run of the repository, and
		// the operator learns at the next launch instead of here.
		if !planOnly && exists && ex.PolicyExists && !carriesFirebase(ws) {
			return RepoSpec{}, nil, userErr("the project has published a policy (%s), and this fugaro update would deploy workflow %s's job without %s or %s in its environment: the job exists already, so it stays deployed and the policy it is bound by would stop being readable by every run of %s. Set the project's Firebase backend (fugaro update --firebase-project <gcp-project-id>) and run fugaro update again",
				projectpolicy.PathShared(), name, RTDBURLEnv, FirebaseAPIKeyEnv, spec.Name)
		}
		// P7a: an existing job must never carry a secret_env entry with no
		// version anywhere. Omitting it (rather than refusing the update)
		// keeps the job's other properties updating; DeployJob is never set
		// false for a job that already exists, since job.tf's count would
		// destroy it outright. The Missing above is still reported.
		if exists && len(unresolved) > 0 {
			for _, logical := range unresolved {
				dropMount(ws, logical)
			}
		}
		var built bool
		if entry := workflowCatalogEntry(ws); entry != "" {
			// A catalog image is not a tag in the repository's own registry
			// (spec.go's jobImage routes a workflow that pins an entry
			// through the installation's shared one), so hasLatest's question
			// would be about a package this repository's build never writes
			// and its answer would refuse the entry's job. Whether the entry
			// is built is asked of the entry in the installation's shared
			// registry instead, and the repository's registry is never read
			// for it (IM4, R5): the catalog's rollout gate went with the
			// release that reads the key, so no pre-release refusal sits
			// beside this probe any more. A prebuilt entry's image is the
			// reference the operator pushed and the entry states: no Fugaro
			// build writes it, so there is no record or catalog :latest tag
			// to ask about, and the job runs it as written.
			if !imageContextShipped && ws.CatalogContext {
				// The catalog's key is readable here, but this entry's own
				// source carries a member no released runner reads: the job is
				// held back rather than deployed to meet it as an unknown
				// source key, which refuses the whole published node and fails
				// every one of the project's runs (D1403).
				built = false
				reasons = append(reasons, gate{MissingImage, fmt.Sprintf("workflow %s's job runs the project image catalog's entry %s, whose source names a build context, and no released fugaro reads that key yet: this installation's job image is older than the release that does, so run fugaro update, or leave context: off the entry and let its Dockerfile clone what it needs",
					ws.Name, entry)})
			} else if ws.CatalogPrebuilt {
				built = true
			} else {
				b, err := catalogImageBuilt(ctx, c, tg, spec, entry)
				if err != nil {
					return RepoSpec{}, nil, err
				}
				built = b
				if !built {
					reasons = append(reasons, gate{MissingImage, fmt.Sprintf("the project image catalog's entry %s is not built yet, so workflow %s's job has no image to run: fugaro image build %s builds it in the installation's shared registry %s",
						entry, ws.Name, entry, spec.Installation.SharedRegistry)})
				}
			}
		} else {
			b, err := hasLatest(ctx, c, tg, spec, ws.Image)
			if err != nil {
				return RepoSpec{}, nil, err
			}
			built = b
			if !built {
				// --workflow takes a fugaro.yaml workflow name, which is
				// every key of out.Workflows since the infra plans no job per
				// account (JX7).
				reasons = append(reasons, gate{MissingImage, fmt.Sprintf("image not built yet: fugaro image build --repo %s --workflow %s", spec.Name, ws.Name)})
			}
		}
		switch {
		case exists:
			ws.DeployJob = true
			if !built {
				if current == "" {
					// Nothing live to keep, and the spec's image doesn't
					// exist: either would leave the job without an image. A
					// clone workflow's ws.Image is empty in this case (there
					// is no base_images.base to name), so the message names
					// the missing config key instead of an empty image.
					// --workflow takes a fugaro.yaml workflow name (ws.Name),
					// which is every key of out.Workflows (JX7).
					what := fmt.Sprintf("%s is not built yet", ws.Image)
					fix := fmt.Sprintf("build it (fugaro image build --repo %s --workflow %s)", spec.Name, ws.Name)
					if entry := workflowCatalogEntry(ws); entry != "" {
						what = fmt.Sprintf("the project image catalog's entry %s is not built yet", entry)
						fix = fmt.Sprintf("build it (fugaro image build %s)", entry)
						if !imageContextShipped && ws.CatalogContext {
							what = fmt.Sprintf("workflow %s's job runs the project image catalog's entry %s, whose source names a build context, and no released fugaro reads that key yet", ws.Name, entry)
							fix = "run fugaro update, or leave context: off the entry"
						}
					}
					return RepoSpec{}, nil, userErr("Cloud Run job %s exists but has no container image, and %s; %s or fix the job, then run fugaro update again",
						ws.Job, what, fix)
				}
				ws.Image = current
			}
		default:
			ws.DeployJob = len(reasons) == 0
		}
		for _, r := range reasons {
			missing = append(missing, Missing{Workflow: name, Kind: r.kind, Reason: r.reason, Deployed: exists})
		}
		out.Workflows[name] = ws
	}
	// D2313's line about this repository, asked once for the repository and
	// never per workflow: a name two workflows declare is one fact about the
	// file, and an oauth repository mounts one name in several variants of the
	// same job. It is the ruling's own sentence — the one `fugaro validate`
	// warns the file's block with, over the same names — because the whole of
	// what a person can do about it is the thing that sentence names: store the
	// value once for the project, or add the project-wide entry that would
	// admit this repository to one.
	if len(ignored) > 0 {
		slices.Sort(ignored)
		missing = append(missing, Missing{Kind: MissingNote, Reason: config.RepoSecretsIgnoredNotice(slices.Compact(ignored))})
	}
	if spec.Check != nil {
		var unresolved []string
		// The provider credential's resolved ID, carried by the check job's
		// own spec so the rebuild it submits names the secret it reads
		// (CheckJobSpec.GitSecretID, design §7): derived here from the very
		// decision this loop just made, not resolved a second time.
		gitLogical, _ := GitSecret(spec.Provider)
		gitSecretID := ""
		for _, logical := range slices.Compact(slices.Sorted(maps.Values(out.Check.SecretEnv))) {
			// B4: the check job mounts a subset of the same logical names,
			// and reads the same repo-wide local.secrets Terraform local, so
			// it resolves precedence identically -- which is why the ID it
			// names comes from MountSecretID, the one spelling of that
			// precedence, rather than from the maps here. The project's copy
			// is resolved first, as the workflow loop above does (D2313,
			// #5122).
			resolved, fix, err := resolveProject(logical)
			if err != nil {
				return RepoSpec{}, nil, err
			}
			if !resolved {
				ok, err := hasVersion(logical)
				if err != nil {
					return RepoSpec{}, nil, err
				}
				if !ok {
					unresolved = append(unresolved, logical)
					missing = append(missing, Missing{Check: true, Kind: MissingSecret, Deployed: ex.CheckJob,
						Reason: fmt.Sprintf("secret %s has no version: %s", logical, fix)})
					continue
				}
			}
			if logical == gitLogical {
				gitSecretID = out.MountSecretID(logical)
			}
		}
		if err := setCheckGitSecretID(out.Check, gitSecretID); err != nil {
			return RepoSpec{}, nil, err
		}
		// P7a for the check job: it runs as the build account and its image
		// is always the base image, so an unresolvable entry left in place
		// would point secret_key_ref at a secret with zero versions.
		if ex.CheckJob && len(unresolved) > 0 {
			for _, logical := range unresolved {
				for env, l := range out.Check.SecretEnv {
					if l == logical {
						delete(out.Check.SecretEnv, env)
					}
				}
			}
			if out.Check.Env != nil {
				out.Check.Env[runner.SecretEnvsVar] = redactionEnvs(out.Check.SecretEnv)
			}
		}
		// D3817: no spec emits the per-repository check job any more — a
		// project's images are what its jobs run, and the check rebuilt the
		// repository's own derived tag, which they no longer use — so this
		// stays false, and the three addresses the job declared left Addresses()
		// with it. A state that still holds them retires them on the next
		// update (retire.go); ex.CheckJob has no writer left to say otherwise.
		out.Check.DeployJob = ex.CheckJob
		// Paused unless there is at least one workflow and each has a
		// record, so an empty list fails safe. The spec's runs bucket is
		// bucketName(lc), the bucket builds record in (lc.RecordBucketURL).
		records := 0
		for _, name := range out.Check.Workflows {
			ok, err := hasRecord(ctx, c, tg, spec.Installation.RunsBucket, imagecheck.RecordKey(spec.Slug, name))
			if err != nil {
				return RepoSpec{}, nil, err
			}
			if ok {
				records++
			}
		}
		out.Check.Paused = records == 0 || records < len(out.Check.Workflows)
	}
	return out, missing, nil
}

// ResolveSecretID is the one place the precedence a live read uses to name a
// logical secret's copy lives, extracted so the CLI's own live call sites
// (image builds, the GitHub App pre-checks, the update's lift) can resolve a
// single logical name without a full Readiness pass. projectID == "" means no
// candidate exists for this repository (not eligible at all), in which case
// repoID is returned regardless of its own version state -- byte-for-byte
// today's unconditional repo-only behavior for a non-eligible name. hasVersion
// is the chosen ID's own version state, so a caller can report a Missing-style
// error the same way Readiness already does. project is the GCP project both
// IDs live in.
//
// Which copy wins is resolveSecretID's decision, and it is the one the job
// model mounts: while repository-level secrets are retired (D2313) the
// project's copy wins wherever this repository may use one and it has an
// enabled version, and the repository's own copy is read only where no
// project copy resolves. A read that preferred a repository's stale copy is
// #5122: its own bitbucket-token outlives the project's workspace token, and
// the update's lift reads the dead one and earns a 401.
func ResolveSecretID(ctx context.Context, sm *secretmanager.Service, project, repoID, projectID string) (id string, hasVersion bool, err error) {
	tg := target{project: project}
	has := func(id string) (bool, error) { return hasEnabledVersion(ctx, sm, tg, id) }
	return resolveSecretID(has, repoID, projectID)
}

// SecretCandidates is the order resolveSecretID tries a logical name's two
// copies in: the project's first while repository-level secrets are retired
// (config.RepoSecretsOff, D2313), the repository's own first otherwise. A
// caller that must ask a second question in the same order -- the build
// account's grant (GrantedSecretID, B1) -- asks here rather than restating
// the predicate, so a grant on both copies cannot make the check refuse the
// copy the resolution named.
func SecretCandidates(repoID, projectID string) (preferred, fallback string) {
	if config.RepoSecretsOff && projectID != "" && projectID != repoID {
		return projectID, repoID
	}
	return repoID, projectID
}

// resolveSecretID is ResolveSecretID over a version lookup the caller
// controls: Readiness passes its own memoized one, so the precedence is
// still decided in one place while a full pass still asks about each
// secret at most once.
//
// Which copy is preferred is D2313's (SecretCandidates): while
// repository-level secrets are retired the project's copy is tried first, so
// the resolution names the copy a shared job actually mounts whatever the
// repository's own container holds (#5122 -- a repository's stale
// bitbucket-token outliving the project's workspace token is what the
// update's lift read). Clearing the door puts §5's repo-overrides-project
// order back, the same way it puts back the store and the warning a
// repository's own secret earns; the fallback to the other copy is unchanged
// either way.
func resolveSecretID(hasVersion func(string) (bool, error), repoID, projectID string) (string, bool, error) {
	preferred, fallback := SecretCandidates(repoID, projectID)
	ok, err := hasVersion(preferred)
	if err != nil {
		return preferred, false, err
	}
	if ok || fallback == "" || fallback == preferred {
		return preferred, ok, nil
	}
	ok, err = hasVersion(fallback)
	if err != nil {
		return preferred, false, err
	}
	if ok {
		return fallback, true, nil
	}
	return preferred, false, nil
}

// setCheckGitSecretID rewrites the check job's own spec (CheckSpecEnv) with
// the secret ID Readiness resolved for the provider credential. It is the
// one place Readiness touches an env var's value rather than only which
// secret ID a job mounts, and it is why the job's own rebuild cannot name a
// different copy than the job's clone reads: the ID travels with the
// deployed job.
//
// An absent or unparsable spec is left exactly as it is: infra.Repo always
// writes one, and refusing a spec this fugaro cannot read is checkjob.go's
// own, separate gate. id == "" (nothing resolved anywhere) leaves the field
// empty, which the in-job rebuild reads as "fall back to the repository's
// own ID" -- the pre-feature behavior, and never a silently missing mount.
func setCheckGitSecretID(check *CheckSpec, id string) error {
	if id == "" || check.Env == nil {
		return nil
	}
	raw, ok := check.Env[CheckSpecEnv]
	if !ok {
		return nil
	}
	var cs CheckJobSpec
	if err := json.Unmarshal([]byte(raw), &cs); err != nil {
		return nil
	}
	cs.GitSecretID = id
	b, err := json.Marshal(cs)
	if err != nil {
		return err
	}
	check.Env[CheckSpecEnv] = string(b)
	return nil
}

// cloneRepoSpec is a deep copy of spec's maps, slices and check, so
// Readiness's output shares nothing a caller could edit with its input.
func cloneRepoSpec(spec RepoSpec) RepoSpec {
	out := spec
	out.Secrets = maps.Clone(spec.Secrets)
	out.CopiedModelSecrets = slices.Clone(spec.CopiedModelSecrets)
	out.BuildSecrets = slices.Clone(spec.BuildSecrets)
	out.Installation.Launchers = slices.Clone(spec.Installation.Launchers)
	out.Installation.Operators = slices.Clone(spec.Installation.Operators)
	out.Workflows = make(map[string]WorkflowSpec, len(spec.Workflows))
	for name, ws := range spec.Workflows {
		ws.Env = maps.Clone(ws.Env)
		ws.SecretEnv = maps.Clone(ws.SecretEnv)
		ws.Labels = maps.Clone(ws.Labels)
		ws.SecretIDs = maps.Clone(ws.SecretIDs)
		ws.BuildSecrets = slices.Clone(ws.BuildSecrets)
		ws.VaultSecretNames = slices.Clone(ws.VaultSecretNames)
		out.Workflows[name] = ws
	}
	if spec.Check != nil {
		check := *spec.Check
		check.Env = maps.Clone(check.Env)
		check.SecretEnv = maps.Clone(check.SecretEnv)
		check.Workflows = slices.Clone(check.Workflows)
		out.Check = &check
	}
	return out
}

// hasEnabledVersion reports whether secret id has an enabled version; a
// missing secret has none.
func hasEnabledVersion(ctx context.Context, sm *secretmanager.Service, tg target, id string) (bool, error) {
	err := sm.Projects.Secrets.Versions.List("projects/"+tg.project+"/secrets/"+id).Pages(ctx, func(p *secretmanager.ListSecretVersionsResponse) error {
		for _, v := range p.Versions {
			if v.State == "ENABLED" {
				return errFound
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, errFound):
		return true, nil
	case absent(err, serviceSecretManager, tg):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("listing the versions of secret %s: %w", id, err)
	}
	return false, nil
}

// hasLatest reports whether image (<registry path>/<package>:latest, in
// the repository's registry) has its latest tag. It is the probe for an image
// the catalog does not hold, the repository's own; a catalog entry's image is
// asked of the shared registry by catalogImageBuilt instead, and a workflow
// whose image is an entry never reaches here (IM4, R5). gcp.ImageName's
// package is one path component, so it needs no escaping in the tag's name.
//
// The registry the tag lives in is derived from the installation and the
// slug, the way the job's own image is rendered (registryPath) — never read
// off the spec, which plans no registry at all any more (D3817): the one
// image this probe is still asked about is the release-behind tag of a project
// that has published no catalog, and that registry is the release behind's.
func hasLatest(ctx context.Context, c *Clients, tg target, spec RepoSpec, image string) (bool, error) {
	repoID := gcp.RegistryRepoID(spec.Slug)
	path := spec.Installation.RegistryHost + "/" + repoID
	rest, ok := strings.CutPrefix(image, path+"/")
	pkg, tagged := strings.CutSuffix(rest, ":latest")
	m := registryHostRE.FindStringSubmatch(spec.Installation.RegistryHost)
	if !ok || !tagged || pkg == "" || strings.ContainsAny(pkg, "/:@") || m == nil {
		return false, fmt.Errorf("image %s is not <registry>/<package>:latest in the repository's registry %s", image, path)
	}
	name := "projects/" + spec.GCPProject + "/locations/" + m[1] + "/repositories/" + repoID +
		"/packages/" + pkg + "/tags/latest"
	_, err := c.AR.Projects.Locations.Repositories.Packages.Tags.Get(name).Context(ctx).Do()
	switch {
	case absent(err, serviceArtifactRegistry, tg):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading tag %s: %w", name, err)
	}
	return true, nil
}

// imageContextShipped is the gate the release that first writes — and reads —
// a catalog source carrying `context` flips (D1403, F22). It is true as of
// 0.26.0, the first release that carries the member: the copy stages the
// context and the build checks it out at the pinned commit, and this release's
// runner reads `context` in the node it decodes. Before it, the gate meant no
// released fugaro read that member, so a job whose image came from an entry
// that named a context was not one a released fugaro could run, and readiness
// held it back with the fix that gives the operator one that can.
//
// The member is not optional the way the catalog's own key is: it sits inside
// a node shape an older reader already accepts, so the reader does not skip it
// and read the rest — it refuses the whole node, which fails the project's
// runs rather than its catalog. That is what the gate kept out of a runner
// that predates this release, and why it was false while image_catalog's was
// true: internal/config accepting the member is not a release.
//
// internal/cli's imageContextShipped (recipes_skew.go) is the same fact at the
// CLI's own edge, and neither package may read the other's release constants —
// internal/cli imports internal/infra, never the other way round — so the
// release that flips both says the version in its own notes
// (docs/releases/v0.26.0.md).
var imageContextShipped = true

// imageCatalogShipped is the gate the release that publishes — and reads —
// the project policy's image_catalog key flips (D1140, D1156). It is true as
// of 0.18.0, the first release that ships the flip: 0.17.0 published the key
// but was tagged with this still false, so no job a catalog entry gives its
// image to could deploy on it.
//
// internal/cli's imageCatalogShipped (recipes_skew.go) is the same fact at
// the CLI's own edges, and this package cannot read it — internal/cli imports
// internal/infra, never the other way round — so the two move together. R5
// (IM4) removed the last branch that read this one: the key shipped long ago,
// and readiness now asks the shared registry for a catalog entry directly, so
// the flip is kept here as the release record the CLI's constant names and no
// reader in this package consults it any more.
var imageCatalogShipped = true

// workflowCatalogEntry is the catalog entry ws's job runs, "" when none: the
// spec's own record for a prebuilt entry, whose reference has no shape to
// recognise, and the image's shape (catalogImageEntry) for one Fugaro builds.
func workflowCatalogEntry(ws WorkflowSpec) string {
	if ws.CatalogPrebuilt {
		return ws.CatalogEntry
	}
	return catalogImageEntry(ws.Image)
}

// catalogImageEntry is the catalog entry a job image belongs to, "" when the
// image is not a catalog image. isCatalogImage is the recogniser, so what
// readiness accepts and what the mover's read of a job's container accepts
// are the same images.
func catalogImageEntry(image string) string {
	if !isCatalogImage(image) {
		return ""
	}
	base, _, _ := strings.Cut(image, ":")
	parts := strings.Split(base, "/")
	return strings.TrimPrefix(parts[len(parts)-1], catalogImagePrefix)
}

// catalogImageBuilt reports whether the catalog entry's image is built: its
// build record in the runs bucket, which the catalog build writes and the
// daily check reads (gcp.CatalogRecordKey), or the moving :latest tag the
// job pulls from the installation's shared registry. Either is enough — the
// tag is what a job runs, so an entry whose record was pruned still deploys,
// and the record is what a build moves first.
func catalogImageBuilt(ctx context.Context, c *Clients, tg target, spec RepoSpec, entry string) (bool, error) {
	keys, err := gcp.CatalogRecordReadKeys([]string{spec.Slug}, entry)
	if err != nil {
		return false, err
	}
	for _, key := range keys {
		ok, err := hasRecord(ctx, c, tg, spec.Installation.RunsBucket, key)
		if err != nil || ok {
			return ok, err
		}
	}
	m := registryHostRE.FindStringSubmatch(spec.Installation.RegistryHost)
	if m == nil {
		return false, fmt.Errorf("the registry host %s is not <region>-docker.pkg.dev/<project>", spec.Installation.RegistryHost)
	}
	name := "projects/" + spec.GCPProject + "/locations/" + m[1] + "/repositories/" + spec.Installation.SharedRegistry +
		"/packages/" + catalogImagePrefix + entry + "/tags/latest"
	_, err = c.AR.Projects.Locations.Repositories.Packages.Tags.Get(name).Context(ctx).Do()
	switch {
	case absent(err, serviceArtifactRegistry, tg):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading tag %s: %w", name, err)
	}
	return true, nil
}

// hasRecord reports whether the runs bucket holds object key.
func hasRecord(ctx context.Context, c *Clients, tg target, bucket, key string) (bool, error) {
	_, err := c.Storage.Objects.Get(bucket, key).Context(ctx).Do()
	switch {
	// A disabled Storage API can't get here in practice (the state bucket
	// check and Terraform's backend need Storage first); if it did, the
	// record would read as missing and the schedule would stay paused.
	case absent(err, serviceStorage, tg):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading gs://%s/%s: %w", bucket, key, err)
	}
	return true, nil
}

package infra

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// slugRE is the shape task.Slug gives: the readable part, then 16 hex
// digits. It is a path component of the workdir and the state prefix.
var slugRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?-[0-9a-f]{16}$`)

// RepoWorkdir is where fugaro update plans the repository slug of
// project: $XDG_STATE_HOME/fugaro/terraform/<project>/repos/<slug>, by
// default under ~/.local/state.
func RepoWorkdir(getenv func(string) string, project, slug string) (string, error) {
	if !slugRE.MatchString(slug) {
		return "", fmt.Errorf("%q is not a repository slug", slug)
	}
	inst, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(inst), "repos", slug), nil
}

// RepoStatePrefix is where the repository's state lives in the state
// bucket.
func RepoStatePrefix(slug string) string { return StatePrefixRepos + slug }

// RepoRootOptions are the repository root's inputs that come from flags.
type RepoRootOptions struct {
	// AllowJobDelete lowers the jobs' deletion protection, for offboarding.
	AllowJobDelete bool
}

// RepoRootSpec is the spec of the repository's OWN root: spec with the
// repository's workflow set dropped, so the root names no per-repository job,
// job service account or secret mount (J5c, J5d-a). Addresses stops producing
// their addresses, Retirements reads each address the state still holds as one
// — the guarded flow, never a plan that destroys a deletion-protected job — and
// the tfvars the plan reads agree.
//
// An empty set and not a nil one: var.repo.workflows is the workflow module's
// for_each, which a null would refuse, and the tfvars carry the key either way.
//
// The rest of the repository's spec — its build account, its registry, its
// check job, its secret containers and their grants — is not this step's and
// stays (IM3, IM4, IM5): Readiness reads the emptied spec, so those are the
// same addresses they were.
func RepoRootSpec(spec RepoSpec) RepoSpec {
	if len(spec.Workflows) == 0 {
		return spec
	}
	spec.Workflows = map[string]WorkflowSpec{}
	return spec
}

// RepoRootVars is the repository root's terraform.tfvars.json: RepoVars, with
// the repository's workflow set dropped (RepoRootSpec) and allow_job_delete,
// which is always written so that a run without --allow-job-delete puts the
// protection back.
//
// The repository module instantiates the workflow module with for_each =
// var.repo.workflows, so an empty set is a root that plans no per-repository
// job, no job service account and no secret mount. Nothing else of the module
// reads the workflow set but its two validations.
func RepoRootVars(spec RepoSpec, o RepoRootOptions) ([]byte, error) {
	data, err := RepoVars(RepoRootSpec(spec))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	doc["allow_job_delete"] = o.AllowJobDelete
	return sortedJSON(doc)
}

// InstallationStateExists reports whether the state bucket holds the
// installation's state: fugaro update has applied it there.
func InstallationStateExists(ctx context.Context, c *Clients, stateBucket string) (bool, error) {
	return StateExists(ctx, c, stateBucket, StatePrefixInstallation)
}

// InstallationBudgetAccount is the billing account the installation root's
// state records on its alert: the one thing the budget carry takes from the
// cloud rather than from a document, because a machine that never ran the apply
// has no document and the alert belongs to a billing account, not to the
// project (R7 of docs/managed-flag-ergonomics).
//
// found=false is "this installation holds no alert": no state object under the
// root's prefix, a state bucket that is not there (nothing has been applied, so
// there is no alert to keep), or a state whose resources name none. A state
// object that cannot be read, or that is not a state this build can read, is
// the error, and no caller may read it as "no alert": that answer plans the
// alert's deletion, which the guard then refuses — the loud direction, and the
// one that says the read failed rather than the alert never existed.
func InstallationBudgetAccount(ctx context.Context, c *Clients, stateBucket string) (account string, found bool, err error) {
	err = eachInstallationState(ctx, c, stateBucket, func(data []byte) (bool, error) {
		account, found, err = budgetBillingAccountOf(data)
		return found, err
	})
	return account, found, err
}

// InstallationBudgetFigures is the alert's amount and currency as the
// installation's state records them.
func InstallationBudgetFigures(ctx context.Context, c *Clients, stateBucket string) (amount int64, currency string, found bool, err error) {
	err = eachInstallationState(ctx, c, stateBucket, func(data []byte) (bool, error) {
		amount, currency, found, err = budgetFiguresOf(data)
		return found, err
	})
	return amount, currency, found, err
}

// InstallationHoldsVertex reports whether the installation's state holds Vertex:
// the API it enabled, or the credentials service's role or its binding. No
// state is false; one that cannot be read is an error and never "no Vertex".
func InstallationHoldsVertex(ctx context.Context, c *Clients, stateBucket string) (held bool, err error) {
	err = eachInstallationState(ctx, c, stateBucket, func(data []byte) (bool, error) {
		held, err = stateHoldsVertex(data)
		return held, err
	})
	return held, err
}

func stateHoldsVertex(state []byte) (bool, error) {
	var st struct {
		Version   int `json:"version"`
		Resources []struct {
			Mode      string `json:"mode"`
			Type      string `json:"type"`
			Name      string `json:"name"`
			Instances []struct {
				IndexKey any `json:"index_key"`
			} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(state, &st); err != nil {
		return false, fmt.Errorf("reading a Terraform state document: %w", err)
	}
	if st.Version != rawStateFormatVersion {
		return false, fmt.Errorf("the state document is format version %d, and this build reads only %d", st.Version, rawStateFormatVersion)
	}
	for _, r := range st.Resources {
		if r.Mode != "managed" {
			continue
		}
		for _, inst := range r.Instances {
			if r.Name == "credentials_vertex" || r.Type == "google_project_service" && inst.IndexKey == "aiplatform.googleapis.com" {
				return true, nil
			}
		}
	}
	return false, nil
}

// eachInstallationState reads the installation's state objects until read is done.
func eachInstallationState(ctx context.Context, c *Clients, stateBucket string, read func([]byte) (done bool, err error)) error {
	names, err := StateObjects(ctx, c, stateBucket, StatePrefixInstallation)
	if err != nil {
		if notFound(err) {
			return nil
		}
		return fmt.Errorf("listing gs://%s/%s: %w", stateBucket, StatePrefixInstallation, err)
	}
	for _, name := range names {
		data, err := ReadStateObject(ctx, c, stateBucket, name)
		if err != nil {
			if notFound(err) {
				continue
			}
			return err
		}
		done, err := read(data)
		if err != nil {
			return fmt.Errorf("gs://%s/%s: %w", stateBucket, name, err)
		}
		if done {
			return nil
		}
	}
	return nil
}

// StateExists reports whether the state bucket holds a state object under the
// root's state prefix (StatePrefixInstallation, StatePrefixFirebase); a lock an
// apply left behind is not one (isState). Read-only.
func StateExists(ctx context.Context, c *Clients, stateBucket, statePrefix string) (bool, error) {
	found := false
	prefix := statePrefix + "/"
	err := c.Storage.Objects.List(stateBucket).Prefix(prefix).Pages(ctx, func(o *storage.Objects) error {
		if slices.ContainsFunc(o.Items, func(it *storage.Object) bool { return isState(it.Name) }) {
			found = true
			return errFound
		}
		return nil
	})
	if err != nil && !errors.Is(err, errFound) {
		return false, fmt.Errorf("listing gs://%s/%s: %w", stateBucket, prefix, err)
	}
	return found, nil
}

// StateLock is the lock object on the root's state, "" for none: a command holds it,
// or one that died left it, and terraform refuses to plan that root meanwhile.
// Read-only.
func StateLock(ctx context.Context, c *Clients, stateBucket, statePrefix string) (string, error) {
	name := statePrefix + "/default.tflock"
	_, err := c.Storage.Objects.Get(stateBucket, name).Context(ctx).Do()
	switch {
	case notFound(err):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("reading gs://%s/%s: %w", stateBucket, name, err)
	}
	return name, nil
}

// RepoStateObjects are the repository's state objects in the state
// bucket (its *.tfstate objects under RepoStatePrefix; a lock is not
// state), sorted.
func RepoStateObjects(ctx context.Context, c *Clients, stateBucket, slug string) ([]string, error) {
	if !slugRE.MatchString(slug) {
		return nil, fmt.Errorf("%q is not a repository slug", slug)
	}
	prefix := RepoStatePrefix(slug) + "/"
	var names []string
	err := c.Storage.Objects.List(stateBucket).Prefix(prefix).Pages(ctx, func(o *storage.Objects) error {
		for _, it := range o.Items {
			if isState(it.Name) {
				names = append(names, it.Name)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing gs://%s/%s: %w", stateBucket, prefix, err)
	}
	slices.Sort(names)
	return names, nil
}

// credentialsMemberAddress is where a repository root's state keeps the
// workflow module's invoker grant, one instance per workflow:
// modules/workflow/sa.tf's
// google_cloud_run_v2_service_iam_member.credentials, planned with count 0/1
// on that root's installation.credentials_service, so an address with this
// suffix is in the state exactly when that root was applied with the service
// on. The suffix is the whole address's tail — module.repo.module.workflow
// ["<name>"].google_cloud_run_v2_service_iam_member.credentials[0] — and it is
// the same spelling the spec's own address list carries (spec.go's
// repoAddresses), so a state and a spec name one resource the same way.
const credentialsMemberAddress = "google_cloud_run_v2_service_iam_member.credentials[0]"

// StateBucketVersioned reports whether the state bucket keeps noncurrent
// versions, so a deleted state object can be restored.
func StateBucketVersioned(ctx context.Context, c *Clients, stateBucket string) (bool, error) {
	b, err := c.Storage.Buckets.Get(stateBucket).Context(ctx).Do()
	if err != nil {
		return false, fmt.Errorf("reading the state bucket gs://%s: %w", stateBucket, err)
	}
	return b.Versioning != nil && b.Versioning.Enabled, nil
}

// ForgetRepoState deletes the repository's state objects (by then empty:
// every address was removed from them), so the installation's rollback no
// longer finds the repository. The caller checks that the state bucket is
// versioned, so each stays recoverable as a noncurrent version. It returns
// what it deleted.
func ForgetRepoState(ctx context.Context, c *Clients, stateBucket, slug string) ([]string, error) {
	names, err := RepoStateObjects(ctx, c, stateBucket, slug)
	if err != nil {
		return nil, err
	}
	var deleted []string
	for _, n := range names {
		if err := c.Storage.Objects.Delete(stateBucket, n).Context(ctx).Do(); err != nil && !notFound(err) {
			return deleted, fmt.Errorf("deleting gs://%s/%s: %w", stateBucket, n, err)
		}
		deleted = append(deleted, n)
	}
	return deleted, nil
}

// SecretVersions reports, for each of the repository's secrets by logical
// name, whether the repository's job is covered: the repository's own copy
// has an enabled version, or -- when that copy has none -- a project-wide
// copy this repository may use does (spec.ProjectSecretCandidates). A secret
// that doesn't exist anywhere is covered by neither.
//
// The project-wide half is D2's (plan Task 2.1): storing at project scope is
// the default, so a name whose only copy is the project's is stored, not
// missing -- NeedsBuild would otherwise leave every workflow of a repository
// whose git credential was stored with `fugaro secrets set github-app-key`
// unbuildable, and its job would never be deployed. (bitbucket-token is never
// stored that way: it has no project-wide default, so its project copy is a
// repository's only through an explicit project_secrets entry, which is
// exactly when spec.ProjectSecretCandidates holds one.)
//
// It is the same question Readiness answers, through the same one helper
// (resolveSecretID), because both feed the same run: NeedsBuild's gate on the
// first image build and printMissing's "Still missing" steps read this map,
// while Readiness's own missing list reads the helper directly. Answering it
// repository-only here was Check 40 step 40i's bug: a project-covered name
// was listed as missing (with a fugaro secrets set --repo command whose copy
// would then win forever over the project's, the silent precedence flip
// project-wide secrets exist to avoid) and left the repository's first build
// unoffered, so a repository that was in fact ready ended as "left for you"
// and exited non-zero.
//
// A project-wide copy Readiness has already resolved for this repository
// (spec is the spec Readiness returned, ProjectSecrets its decision) counts
// too, and it is read back rather than resolved live again, for the same
// reason a build's own credential is: the grants the apply just made were
// fixed for exactly that choice, so a second resolution could only disagree
// with them (and it would re-read a container Readiness already read).
func SecretVersions(ctx context.Context, c *Clients, spec RepoSpec) (map[string]bool, error) {
	tg := target{project: spec.GCPProject}
	has := func(id string) (bool, error) { return hasEnabledVersion(ctx, c.Secrets, tg, id) }
	out := make(map[string]bool, len(spec.Secrets))
	for _, logical := range slices.Sorted(maps.Keys(spec.Secrets)) {
		if spec.ProjectSecrets[logical] != "" {
			out[logical] = true
			continue
		}
		_, ok, err := resolveSecretID(has, spec.Secrets[logical], spec.ProjectSecretCandidates[logical])
		if err != nil {
			return nil, err
		}
		out[logical] = ok
	}
	return out, nil
}

// NeedsBuild are the workflows, sorted, whose first image build can go
// ahead: there is no build record yet (a new repository, or an adopted one
// whose image is still the bootstrap's), and every secret the workflow
// mounts has a version (versions, from SecretVersions). A checkout: clone
// workflow never needs one: it runs the installation's base image directly,
// and there is no per-repository image to build or push. Neither does a
// workflow a catalog entry gives its image to (CatalogEntry): a prebuilt
// entry's image is the operator's own reference, which no Fugaro build
// writes, and a built one belongs to the catalog's own build in the
// installation's shared registry — so a repository whose every workflow runs
// an entry has no per-repository image at all, and no first build to confirm
// (the same skip spec.go's daily check makes, on the same fact).
//
// An optional secret holds no build back (OptionalSecret): the spec in hand
// is the pre-readiness one, whose job still mounts the Anthropic key, but
// Readiness drops that mount when no version exists anywhere
// (internal/infra/readiness.go), so the job deploys without it and the image
// can be built. Gating on it here would strand every keyless provider-only
// repository: no build would ever be submitted, and the job it is meant to
// deploy could never come.
//
// spec.Workflows holds one key per fugaro.yaml workflow, named after it
// (JX7), so the names this returns are always fugaro.yaml workflow names --
// what every caller (cfg.Workflows lookups, fugaro image build --workflow)
// needs.
func NeedsBuild(ctx context.Context, c *Clients, spec RepoSpec, versions map[string]bool) ([]string, error) {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(spec.Workflows)) {
		ws := spec.Workflows[key]
		// The skip is the catalog's: a catalog entry's image is not this
		// repository's own tag (spec.go's jobImage routes such a job through
		// the installation's shared registry), so the record looked for below
		// is one no build of this repository would ever write. Every
		// workflow is baked now (CF2c, D3440), so a workflow's own derived
		// image is the record this reports.
		if ws.CatalogEntry != "" {
			continue
		}
		if slices.ContainsFunc(uniqueSecrets(ws), func(l string) bool { return !versions[l] && !OptionalSecret(l) }) {
			continue
		}
		ok, err := hasRecord(ctx, c, target{project: spec.GCPProject}, spec.Installation.RunsBucket, imagecheck.RecordKey(spec.Slug, ws.Name))
		if err != nil {
			return nil, err
		}
		if !ok {
			out = append(out, ws.Name)
		}
	}
	return out, nil
}

// SecretStep is one secret of a repository that has no version, and the
// command lines that store it.
type SecretStep struct {
	Name, What string
	// Optional marks a secret the job can go without (OptionalSecret): it is
	// not a gate, and the caller decides whether this run needs it at all
	// (config.AnthropicKeyNeeded) before printing the command or listing it
	// as missing.
	Optional bool
	// Commands are run in order, each one complete line: no chaining, no
	// comment, no value. The Claude token is made by the user first.
	Commands []string
}

// GitCredFix is the command that stores a git credential, which lives in the
// credentials bundle and which `secrets set` refuses; "" for any other name.
// The App key is a PEM, so it comes in from its file.
func GitCredFix(bin, logical string, quote func(string) string) string {
	switch logical {
	case config.GitHubAppKeySecret:
		return bin + " creds set " + quote(logical) + " < PATH-TO-THE-KEY-FILE"
	case config.BitbucketSecret:
		return bin + " creds set " + quote(logical)
	}
	return ""
}

// ClaudeTokenFix is the command that stores a Claude account's token, which runs
// read from the credentials bundle and `secrets set` refuses; "" for any other
// name. The default account cannot be added by name, so its fix is a new one.
func ClaudeTokenFix(bin, logical string, quote func(string) string) string {
	if !config.ClaudeOAuthSecret(logical) {
		return ""
	}
	account := "NAME"
	if named := strings.TrimPrefix(logical, config.ClaudeOAuthTokenPrefix); named != logical && named != "" {
		account = quote(named)
	}
	return bin + " accounts add " + account + " --shared"
}

// SecretFix is the one place that says where a missing logical secret's copy
// should be stored: project-wide when the installation's local config lets
// this repository use one (spec.ProjectSecretCandidates, ProjectSecretCandidate's
// own answer), because a repository copy would then win over it forever --
// the silent precedence flip project-wide secrets exist to avoid (design
// docs/project-secrets/spec.md §5) -- and the repository's own copy
// otherwise. Readiness prints it as a Missing's fix; SecretCommands prints it
// as the command to type, and the two must not be able to disagree about the
// same name. bin names the binary and quote makes one shell word of a name,
// both as the caller prints commands.
//
// The project-wide answer is spelled as the bare command (D2, plan Task 2.1
// step 3b, the message half of finding 13): storing at project scope is what
// `secrets set <name>` does by default, so the line an operator is asked to
// type is the one that has to work -- `--project-wide` is still accepted as a
// synonym, and is what this function used to print, but it is no longer the
// spelling any message suggests. The eligibility answer stays spec's own
// (ProjectSecretCandidates), never a second one here.
//
// A name only the node admits is the one case where that command cannot be
// printed at all, and the line is the run's own door instead (door, the door
// name its caller is running: "update", "setup"). `secrets set` decides its
// scope from the local config alone, and the local config admits this name
// nowhere: it refuses --project-wide, and its bare form stores the
// repository's own copy -- the very flip the answer above exists to avoid
// (spec.ProjectSecretNodeOnly, initsecrets' Left, which spells the same line
// for the same reason). The door's own secrets stage reads the node, so it
// stores the value in the container that decision picks.
func SecretFix(spec RepoSpec, logical, bin, door string, quote func(string) string) string {
	if fix := GitCredFix(bin, logical, quote); fix != "" {
		return fix
	}
	if fix := ClaudeTokenFix(bin, logical, quote); fix != "" {
		return fix
	}
	if _, ok := spec.ProjectSecretCandidates[logical]; ok {
		if spec.ProjectSecretNodeOnly[logical] {
			return bin + " " + door
		}
		return bin + " secrets set " + quote(logical)
	}
	return bin + " secrets set " + quote(logical) + " --repo " + quote(spec.Name)
}

// ignoredRepoSecret reports whether D2313 ignores this name for this
// repository: the ruling's door is on (config.RepoSecretsOff), the name is a
// repository-level secret (config.RepoLevelSecret) and this repository may
// mount no project-wide copy of it (spec.ProjectSecretCandidates), which is the
// only copy a shared job would ever read.
//
// Such a name is a fact about a file and not a step, and every reader of the
// ruling asks here for that reason: no store can be named for it — both
// repository-scope forms of `fugaro secrets set` answer the notice and write
// nothing (config.RepoSecretsDisabledNotice) — so Readiness neither holds a job
// back for it nor prints it a fix, and SecretCommands lists no step for it.
//
// A container is not what this decides. Readiness drops the mount (dropMount,
// the shape the optional Anthropic key's branch uses for the same reason: a
// secret_key_ref without a version is a job Cloud Run refuses to create), while
// the spec's own Secrets map was built before Readiness ran — so var.repo.secrets
// still carries the container, nothing plans the destruction of a
// prevent_destroy container, and the value the feature will want on its return is
// still there (D2313).
//
// A name that IS a project-wide candidate is not one of these, whatever the
// file wrote under `secrets:`: the shared copy is mounted, and its absence is a
// step that works — the bare `secrets set` stores it, or the run's own door does
// for a name only the node admits (SecretFix). The init secrets stage asks the
// same predicate's local-config answer (projectScope), so the stage and the plan
// cannot disagree about which names these are.
func ignoredRepoSecret(spec RepoSpec, logical string) bool {
	if !config.RepoSecretsOff || !config.RepoLevelSecret(logical) {
		return false
	}
	_, candidate := spec.ProjectSecretCandidates[logical]
	return !candidate
}

// SecretCommands are the fugaro secrets set steps of the repository's
// secrets that have no version anywhere, sorted by name: the value comes
// from stdin or a hidden prompt, never argv, and the Claude token is made
// by the user, in their own terminal. bin names the binary, door the door the
// caller is running ("update", "setup") and quote makes one shell word of a
// name, all as the caller prints commands.
//
// Each step's command names the scope that name is stored at by default
// (D2): the project's for a name spec's own eligibility accepts
// project-wide, the repository's for the rest. No step is a named Claude
// account's: the infra plans no job per named account (JX7), so no container
// in spec.Secrets is one, and a name a workflow declares cannot be one either
// (config.workflowSecretKeyRefusal).
func SecretCommands(spec RepoSpec, versions map[string]bool, bin, door string, quote func(string) string) []SecretStep {
	var out []SecretStep
	for _, logical := range slices.Sorted(maps.Keys(spec.Secrets)) {
		if versions[logical] {
			continue
		}
		// D2313: a name the ruling ignores is no step. Its container is still
		// in spec.Secrets -- the ruling leaves every container where it is --
		// but a step for it would print a store that stores nothing (the
		// repository-scope command answers the notice, and the bare one is
		// ignoredRepoSecret's other half: this repository may mount no
		// project-wide copy), so the whole of what a person is told about the
		// name is Readiness's one note about it.
		if ignoredRepoSecret(spec, logical) {
			continue
		}
		// No run of this project's configuration holds the unsuffixed default
		// account (RepoSpec.DefaultAccountUnused), so this name is no step
		// either: the command would send the owner to mint a token for an
		// account their own config never picks, and the repository is asked
		// for nothing it uses. Readiness drops the same name's mount, so the
		// step and the gate agree.
		if spec.DefaultAccountUnused && logical == config.ClaudeOAuthToken {
			continue
		}
		// A model credential the credentials service serves TO this repository
		// is no step either: the service holds the value, no job of this
		// configuration mounts the name (dropModelMounts), and what the run
		// reads at call time is the installation's entry rather than anything
		// this repository stores. The arm is the one the plan itself was built
		// with and the dropped names are the ones its drop took, so the step
		// and the drop are one answer -- a provider key the `all` arm serves is
		// no step beside the two Claude names, while under `anthropic` it keeps
		// its mount and its step (R6, D1634) -- and the container is untouched,
		// so `fugaro secrets set` still stores a value an un-served day would
		// read.
		if config.IsServiceHeldModelSecret(spec.credentialsServiceServes(), logical, spec.ServedModelSecrets()) {
			continue
		}
		st := SecretStep{Name: logical, What: spec.Secrets[logical], Optional: OptionalSecret(logical)}
		// A name only the node admits has no `secrets set` line at all
		// (SecretFix): its step is the run's own door, which stores the value
		// in the container its own node-read decision picks. The switch below
		// is about the commands that store a value, and this step stores none
		// -- the door prompts -- so the value-file suffix and the Claude
		// token's own pairs are not its.
		if spec.ProjectSecretNodeOnly[logical] {
			st.Commands = []string{SecretFix(spec, logical, bin, door, quote)}
			out = append(out, st)
			continue
		}
		// The command is the one place that decides the scope (SecretFix),
		// read here as the same line Readiness prints as a Missing's fix: the
		// bare command for a name this repository may use project-wide (D2),
		// the repository-copy command otherwise.
		set := SecretFix(spec, logical, bin, door, quote)
		switch {
		case GitCredFix(bin, logical, quote) != "":
			st.Commands = []string{set}
		case config.ClaudeOAuthSecret(logical):
			st.Commands = []string{"claude setup-token", set}
		default:
			st.Commands = []string{set + " < PATH-TO-THE-VALUE-FILE"}
		}
		out = append(out, st)
	}
	return out
}

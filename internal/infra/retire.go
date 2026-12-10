package infra

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	run "google.golang.org/api/run/v2"
	secretmanager "google.golang.org/api/secretmanager/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// Retirement is one resource a repository's new configuration no longer
// produces: an address the state still manages that RepoSpec.Addresses does
// not name. It is a prediction for consent, computed in Go before Terraform
// runs -- never a substitute for the plan's own guard, which is what
// actually decides what an apply may delete.
type Retirement struct {
	Address string `json:"address"`
	Kind    string `json:"kind"`           // "secret container", "workflow job", "check job", "IAM member", …
	Cause   string `json:"cause"`          // the config change, in the user's words
	Kept    string `json:"kept,omitempty"` // what survives, or "" when nothing does

	// The fields the later steps need, which an address alone cannot give
	// (design §3.1). Retirements leaves them at their zero value; the
	// state's own attribute values fill them, through FillFromState.
	Logical   string `json:"logical,omitempty"`   // a secret container's logical name, "" otherwise
	SecretID  string `json:"secret_id,omitempty"` // its Secret Manager ID, "" otherwise
	Job       string `json:"job,omitempty"`       // a job's Cloud Run job name, "" otherwise
	Region    string `json:"region,omitempty"`    // its region, "" otherwise
	Protected bool   `json:"protected"`           // whether an ordinary apply can delete this address at all

	// Labels is a job's own label set as the state carries it, which is what
	// the API delete checks before it runs: the cloud, not this program, is
	// the record of who wrote a job. A project job's labels name the
	// (profile, provider, account) it was deployed for and nothing else -- it
	// carries no repository's name -- so leaving them out of the JSON this
	// file renders keeps a run's own record to the retirement's addresses.
	Labels map[string]string `json:"-"`

	// Protected is NOT implied by the address alone: it is true for a
	// secret container (and for the registry, which carries prevent_destroy
	// too), and for a job whose state says deletion_protection = true. A job
	// whose protection is already false is one the apply deletes, and
	// state-removing it would leave it alive in GCP with nothing managing
	// it.
	//
	// ProtectedRead is whether that value was actually read, and the two
	// differ for exactly one input: a job whose state carries no
	// deletion_protection at all (or no readable values, or no row) is
	// Protected by the conservative default above, and no reader can tell
	// that apart from a state that said true until it asks this. Design §3.1
	// needs both directions: the *removal* set treats an unread attribute as
	// protected (never leaving a job alive), and the refusal *gate* refuses
	// only on a value it read as true -- it may not tell the user "the state
	// says deletion_protection = true" about an attribute the state does not
	// carry. Not part of the run's JSON: it is an input to the gate, not
	// something the document reports.
	ProtectedRead bool `json:"-"`
}

// KeptSecret is what a retired secret container leaves behind. The container
// is never destroyed: its module declares prevent_destroy, and the value it
// holds is not Terraform's to delete (design §4.2a). What it may NOT say is
// that the container is still there. A retired container address is one no
// workflow and no check job of the configuration mounts any more -- nothing
// about that says whether the container itself still exists in Secret
// Manager, and this is the one promise that has to hold either way:
// Readiness unions a live, correctly-labelled one back into the plan
// (Existing.ExtraSecrets, N4), so a container that is there survives, and
// one that is already gone stays gone.
const KeptSecret = "fugaro never deletes a secret or a secret version: this address leaves Terraform's state, and nothing in the plan or the Cloud Run API deletes the container"

// KeptRegistry is the same promise for the repository's image registry: nothing
// in a plan deletes an image.
//
// No spec produces module.repo.google_artifact_registry_repository.images[0]
// any more (D3817), so every registry address a state still holds is a set
// difference. The row keeps its promise because the alternative direction is
// the dangerous one: a registry address this package cannot classify would be a
// retirement with no promise attached, and "the images stay" is exactly what an
// operator has to be told before anything leaves the state. The whole-root
// retirement bends it, and only it (rootRetired).
// TestRetirementsKeepsARegistryAddressUnderAnotherRoot pins it.
const KeptRegistry = "the registry and every image in it stay; Artifact Registry's own cleanup policy is the only thing that deletes one"

// Retirements is the addresses the state manages that spec no longer
// produces: a set difference, with no Terraform run at all. Both sides are
// computed by fugaro; the user types neither.
//
// A state address whose counted form the spec does produce is not a
// difference, because the module has begun to count that resource
// (IM3/R4's registry, build account and their grants) and declares the move
// itself (the moved blocks in modules/repo/registry.tf and build.tf):
// Terraform re-identifies the object under the new address, and the state read
// here -- which runs before that apply -- still holds the un-counted one. A row
// for it would retire something that is not retiring, and the registry's row is
// Kept, which is a stop for the whole set: an update telling an operator to
// take the address out of the state by hand for a move the release itself made.
// TestNoRetirementForTheAddressTheModuleCounted pins it.
//
// It takes the state's addresses rather than a *tf.State so that it stays a
// pure function, testable without a Terraform binary. Everything the
// addresses cannot say -- a container's Secret Manager ID, a job's name and
// region, whether a job's deletion protection is on -- comes from the state
// through FillFromState.
func Retirements(state []string, spec RepoSpec) []Retirement {
	produced := make(map[string]bool)
	for _, a := range spec.Addresses() {
		produced[a] = true
	}
	var out []Retirement
	for _, a := range state {
		if produced[a] || produced[a+"[0]"] {
			continue
		}
		out = append(out, retirement(a, spec))
	}
	slices.SortFunc(out, func(a, b Retirement) int { return strings.Compare(a.Address, b.Address) })
	return slices.CompactFunc(out, func(a, b Retirement) bool { return a.Address == b.Address })
}

// RootRetiredCause is why a whole repository root is retired, in the user's
// words: it is one sentence for every row of that set, because one change is
// why all of them go (M2, D2303).
const RootRetiredCause = "the repository runs on the project's shared jobs, so its own root is retired and nothing of it is deployed again"

// RootRetirements is the retirement of a WHOLE repository root (M2, D2303):
// every address the root's state still holds, classified, with the state's own
// values filled in. It is not the set difference Retirements computes -- that
// one is a repository whose root stays and whose configuration changed -- and
// the difference is what this function is:
//
//   - the repository root's module is shared with every other repository, so a
//     root that is retired is not a configuration change at all: the state is
//     the whole of what says which addresses go, and RepoSpec.Addresses (which
//     still produces every one of them, from a fugaro.yaml that still declares
//     its workflows) is not consulted.
//   - a job of a variant that is still deployed is a "workflow job" here, and
//     not the "job" the ordinary set difference calls it. That word is what
//     JobDeleteLabels keys on, and it is right for this set: the variant's job
//     is going away because the ROOT is, not because the variant left the
//     configuration, so the Cloud Run API delete is what has to finish a
//     protected one. In the ordinary set the same address must never be one
//     (M3: the job of a workflow that is still deployed is the live job of a
//     live repository).
//   - the registry is destroyed rather than kept, which is the one place
//     fugaro's promise about a registry bends, and F18 is why: the module's
//     check job, build account and registry belong to the same root as its
//     jobs, and a retired root that left its registry behind would leave a
//     registry per repository forever. So its row carries no Kept text and is
//     not Protected: the plan's own delete covers it, and the module carries
//     no lifecycle guard to stand in its way (DG3, D3430). What that costs is
//     nothing the repository loses -- its
//     per-repository images are the rebuilt derived images of a root nothing
//     applies any more -- and everything in the registry is data nobody reads,
//     which is why the confirmation that names it is the ordinary flow's typed
//     one and never the managed gate (tf.RetainedTypes keeps the type for
//     exactly this reason).
//   - the secret containers are unchanged: Kept, never destroyed (M1, D2313).
func RootRetirements(st *tf.State, spec RepoSpec) []Retirement {
	var rets []Retirement
	for _, a := range st.Addresses() {
		rets = append(rets, retirement(a, spec))
	}
	slices.SortFunc(rets, byAddress)
	rets = slices.CompactFunc(rets, func(a, b Retirement) bool { return a.Address == b.Address })
	FillFromState(st, rets)
	for i := range rets {
		rootRetired(&rets[i])
	}
	return rets
}

// rootRetired is what a whole root's rows say that the same rows of the
// ordinary set difference do not. It runs after FillFromState, which is what
// decides Protected and the state's own values: the two overrides below are
// about what this retirement does with an address, not about what the address
// is.
func rootRetired(r *Retirement) {
	r.Cause = RootRetiredCause
	if r.Kind == "job" {
		// A job of a workflow variant that is still deployed: the ordinary
		// set difference leaves it to the plan on purpose (M3), and here the
		// variant goes with the root, so the API delete is the step that
		// finishes a protected one.
		r.Kind = "workflow job"
	}
	if typ, name, _ := resourceOf(addressSegments(r.Address)); typ == "google_artifact_registry_repository" && name == "images" {
		r.Kept = ""
		r.Protected = false
	}
}

// The registry module's prevent_destroy block, byte for byte as the
// repository module carried it before ground-rules DG3: the one thing
// LiftRegistryPreventDestroy takes out, and the thing it refuses to find more
// than once.
const registryPreventDestroy = "\n  lifecycle {\n    prevent_destroy = true\n  }\n"

// LiftRegistryPreventDestroy takes that block out of the workdir's copy of the
// repository module, so that this one apply may destroy the registry.
//
// The module carries no block since ground-rules DG3 (D3430: an Artifact
// Registry repository is recreatable, so the repository's registry keeps no
// guard -- docs/ground-rules/delete-classes.md), and a copy with nothing to
// lift is a destroy plan that runs as it is: the function rewrites nothing and
// says so by answering nil.
//
// Why it has to be done this way: lifecycle.prevent_destroy is read from the
// CONFIGURATION and cannot take an expression, so an apply either sees a block
// or does not (internal/infra/tf/real_terraform_test.go pins the two
// behaviours). The two ways to drop one are to remove the block from the file
// and to remove the resource from the file, and the registry's resource is the
// only thing that keeps this repository's derived images addressable -- it is
// not a file fugaro may rewrite into a different configuration. So the block
// goes, in the workdir's copy, for the length of one apply.
//
// Why the workdir's copy is enough, and why nothing here is a permanent change
// to anything: since ground-rules UO6 the repository module is the release
// behind's own, left in the repository root's workdir
// ($XDG_STATE_HOME/fugaro/terraform/<project>/repo, whose tree no other root's
// apply reads) and opened by the retirement rather than rebuilt from the
// binary (ReuseWorkdir). The copy is therefore the very configuration the
// state being destroyed was applied with, and it can be older than DG3 -- which
// is exactly the case this function is for. This runs only in the whole-root
// retirement's own flow: a run that is destroying the registry and nothing
// else.
//
// It refuses rather than guesses: a copy that carries the block more than once
// is not the tree this function knows, and dropping "whichever lifecycle block
// is there" would be this program editing a promise it did not read.
func LiftRegistryPreventDestroy(wd *Workdir) error {
	path := filepath.Join(filepath.Dir(filepath.Dir(wd.Root)), "modules", "repo", "registry.tf")
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading the repository module's registry (%s): %w", path, err)
	}
	switch n := strings.Count(string(b), registryPreventDestroy); {
	case n == 0:
		return nil
	case n > 1:
		return fmt.Errorf("the repository module's registry (%s) carries the prevent_destroy block %d times, want at most one: this module is not the tree this release was built with, so nothing was rewritten", path, n)
	}
	out := strings.Replace(string(b), registryPreventDestroy, "\n", 1)
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		return fmt.Errorf("rewriting the repository module's registry (%s): %w", path, err)
	}
	return nil
}

// InFlightJobs is the jobs of a whole-root retirement an execution is still
// running on (M2, D2303): one row per job, and answered=false for a question
// that could not be read at all.
//
// It is the retirement's "and not before" half, and the reason it is a read of
// its own rather than a lookup at the point of the delete: deleting a job kills
// the execution on it, and the run that dies with it is a person's work going
// away with no report anywhere. So the question is asked before anything is
// removed from the state, the answer is a fact of the moment it is read (a run
// launched a second later is out of anything a read can see), and every failing
// direction holds: a listing that answered nothing, a job the state does not
// name, and an execution that has not finished are all "do not retire it yet".
//
// An execution is in flight unless it has a completion time, which is the same
// rule stateOf reads for a run's own status: pending (created, not started) is
// as much a run as running is, and deleting the job under it cancels it.
// A job that is not there at all is 404 and answers "nothing is running on it",
// never a failure: the state may outlive a job somebody deleted by hand, and a
// retirement that could never be made because of one would be worse than the
// delete it is asking about.
func InFlightJobs(ctx context.Context, c *Clients, spec RepoSpec, rets []Retirement) (jobs []Retirement, answered bool, warning string) {
	if c == nil || c.Run == nil {
		return nil, false, fmt.Sprintf("whether an execution is running on %s's jobs could not be read (%v)", spec.Name, errNoRunClient)
	}
	for _, ret := range rets {
		if ret.Kind != "workflow job" && ret.Kind != "check job" {
			continue
		}
		if ret.Job == "" || ret.Region == "" {
			// The state's own values carry no name, which is the one shape
			// retireBlockers refuses a retirement for as well: guessing a
			// name is forbidden, and a job nobody can name is a job nobody
			// can ask about.
			return nil, false, fmt.Sprintf("the Terraform state of %s names no Cloud Run job behind %s, so whether an execution is running on it cannot be read", spec.Name, ret.Address)
		}
		busy, read, why := JobInFlight(ctx, c, spec.GCPProject, ret.Region, ret.Job)
		if !read {
			return nil, false, fmt.Sprintf("whether an execution is running on %s (%s) could not be read: %s", ret.Job, ret.Address, why)
		}
		if busy {
			jobs = append(jobs, ret)
		}
	}
	return jobs, true, ""
}

// errExecutionRunning stops the walk over a job's executions: the question is
// answered by the first one that has not finished, and the rest of the listing
// is not read.
var errExecutionRunning = errors.New("an execution is running")

// BuildInFlight is the build of a repository a whole-root retirement waits for
// (D3816): one build lease the repository still holds open, running=false with
// no warning when there is none, and running=false WITH a warning for a
// question that could not be read at all.
//
// It is the retirement's "and not before" half for the repository's build
// account, and it reads the family the build itself writes before it is
// submitted (budget.PathBuildLeases, internal/cli's openBuildLease). A lease
// the database holds open whose own deadline has not passed is a build that may
// still be running -- the very predicate a reclaim reads (BuildLease.Abandoned)
// -- so destroying the account under it would take the identity out from under
// a build still using it. A settled or released lease is a build that ended,
// and an open one past its deadline is one the reclaim gives back, so neither
// holds anything.
//
// Every failing direction holds: an unreadable database answers with the
// warning, which the caller treats as a hold, because the alternative is
// destroying an account under a build nobody could see. An installation with no
// budget backend has no lease to read at all -- its builds are submitted
// unleased (openBuildLease) -- so its caller does not ask.
func BuildInFlight(ctx context.Context, db *rtdb.Client, spec RepoSpec, now time.Time) (lease budget.BuildLease, running bool, warning string) {
	if db == nil {
		return budget.BuildLease{}, false, ""
	}
	var leases map[string]budget.BuildLease
	if _, err := db.Get(ctx, budget.PathBuildLeases(spec.Slug), &leases); err != nil {
		return budget.BuildLease{}, false, fmt.Sprintf("whether a build of %s is running could not be read (%s)", spec.Name, strings.Join(strings.Fields(err.Error()), " "))
	}
	for _, id := range slices.Sorted(maps.Keys(leases)) {
		l := leases[id]
		if l.State != budget.BuildLeaseOpen || l.Abandoned(now) {
			continue
		}
		return l, true, ""
	}
	return budget.BuildLease{}, false, ""
}

// retirement classifies one address the spec does not produce: what kind of
// resource it is, and which config change left it behind.
func retirement(addr string, spec RepoSpec) Retirement {
	r := Retirement{Address: addr}
	segs := addressSegments(addr)
	if len(segs) < 2 {
		return genericRetirement(r)
	}
	typ, name, key := resourceOf(segs)
	if variant, ok := workflowVariantOf(segs); ok {
		if _, live := spec.Workflows[variant]; !live {
			// The variant itself is gone (design rows A and C), so this is
			// the variant-swap retirement the whole flow is for.
			r.Kind = workflowKind(typ)
			r.Cause = variantCause(variant, spec)
			return r
		}
		// The variant is still in the configuration and only this one
		// resource of it changed -- the module stopped declaring it. Nothing
		// here may be called "workflow job": that kind is what the Cloud Run
		// API delete keys on (JobDeleteLabels), and the job of a workflow
		// that is still deployed must never be a candidate for it (M3). It
		// is a plain job, and what finishes it is the ordinary path's: the
		// API delete refuses this kind by rule, so a protected one leaves the
		// state and nothing then deletes it -- Removals lists it, the plan
		// cannot delete what is no longer in the state, and the summary names
		// it under "Removed from Terraform's state, and never deleted" --
		// while an unprotected one the plan deletes, which RetireAllowDelete
		// allows because the address is in the set.
		if r.Kind = workflowKind(typ); r.Kind == "workflow job" {
			r.Kind = "job"
			r.Cause = "the configuration no longer produces this job, though the workflow variant " + variant + " is still deployed"
			return r
		}
		if r.Kind == "secret accessor" {
			r.Cause = secretCause(key)
			return r
		}
		return genericRetirement(r)
	}
	switch typ {
	case "google_secret_manager_secret":
		if name != "this" {
			return genericRetirement(r)
		}
		r.Kind = "secret container"
		r.Cause = secretCause(key)
		if !slices.Contains(spec.CopiedModelSecrets, key) {
			r.Kept = KeptSecret
		} else {
			r.Cause = copiedModelCause(key)
		}
	case "google_secret_manager_secret_iam_member":
		r.Kind = "IAM member"
		// The operator grant's for_each key is "<logical> <member> <role>";
		// a build grant's is the logical name alone.
		logical := key
		if name == "operator" {
			logical, _, _ = strings.Cut(key, " ")
		}
		r.Cause = secretCause(logical)
	case "google_artifact_registry_repository":
		if name != "images" {
			return genericRetirement(r)
		}
		r.Kind = "image registry"
		r.Cause = registryCause(spec)
		// The plan makes no registry any more (D3817), so this row's delete is
		// the module's -- and the images in it are the repository's own, which
		// nothing but Artifact Registry's cleanup policy may take. Only the
		// whole-root retirement bends that promise (rootRetired).
		r.Kept = KeptRegistry
	case "google_artifact_registry_repository_iam_member":
		r.Kind = "IAM member"
		if name == "operator_images" {
			r.Cause = memberCause(key, spec)
		}
	case "google_service_account":
		r.Kind = "service account"
		if name == "build" {
			r.Cause = buildAccountCause(spec)
		}
	case "google_service_account_iam_member":
		r.Kind = "IAM member"
		if name == "operator_build" {
			r.Cause = memberCause(key, spec)
		}
	case "google_project_iam_member":
		r.Kind = "IAM member"
	case "google_storage_bucket_iam_member":
		r.Kind = "bucket grant"
	case "google_cloud_run_v2_job":
		if name != "check" {
			return genericRetirement(r)
		}
		r.Kind = "check job"
		r.Cause = checkCause(spec)
	case "google_cloud_run_v2_job_iam_member":
		if name != "check_invoker" {
			return genericRetirement(r)
		}
		r.Kind = "IAM member"
		r.Cause = checkCause(spec)
	case "google_cloud_scheduler_job":
		if name != "check" {
			return genericRetirement(r)
		}
		r.Kind = "Scheduler job"
		r.Cause = checkCause(spec)
	}
	return genericRetirement(r)
}

// genericRetirement fills the words an address this package cannot classify
// still gets: it is a retirement (the state manages it and the spec does
// not), and it says so rather than being dropped.
func genericRetirement(r Retirement) Retirement {
	if r.Kind == "" {
		r.Kind = "resource"
	}
	if r.Cause == "" {
		r.Cause = "the configuration no longer produces it"
	}
	return r
}

// workflowKind is the kind of a resource inside modules/workflow.
func workflowKind(typ string) string {
	switch typ {
	case "google_cloud_run_v2_job":
		return "workflow job"
	case "google_service_account":
		return "service account"
	case "google_secret_manager_secret_iam_member":
		return "secret accessor"
	case "google_storage_bucket_iam_member":
		return "bucket grant"
	}
	return "IAM member"
}

// variantCause is why a workflow variant retired, in the user's words. Every
// key this release plans IS a workflow name (JX7); the key a release-1
// installation's state still holds may be "<workflow>_<account>" -- a
// workflow name never contains "_" (its charset is what makes the join
// unambiguous) -- so that older form says which of the two config changes it
// was: a named Claude account that is no longer a variant this repository
// deploys (design row A, which is what the switch away from a job per account
// makes of every such key), or a workflow that left fugaro.yaml altogether
// (row C).
func variantCause(key string, spec RepoSpec) string {
	names := map[string]bool{}
	for _, ws := range spec.Workflows {
		names[ws.Name] = true
	}
	if wf, acct, ok := strings.Cut(key, "_"); ok && names[wf] {
		return fmt.Sprintf("the named Claude account %s is no longer a variant this repository deploys", acct)
	}
	wf := key
	if i := strings.IndexByte(key, '_'); i >= 0 {
		wf = key[:i]
	}
	return fmt.Sprintf("workflow %s was removed from fugaro.yaml", wf)
}

// secretCause is why a secret container (or a grant on one) retired. The
// claude-oauth-token namespace is reserved for named Claude accounts
// (config.ClaudeAccountSecret), so a logical name in it is a Claude credential
// no job mounts any more — a run's model credential is the credentials
// service's (D146, D147) — and anything else is a workflow's own secret.
func secretCause(logical string) string {
	if logical == config.ClaudeAccountSecret(config.DefaultClaudeAccount) || strings.HasPrefix(logical, config.ClaudeOAuthTokenPrefix) {
		return "no job mounts the Claude credential " + logical + " any more"
	}
	return "no workflow mounts " + logical + " any more"
}

// copiedModelCause is why a container the run copied into the credentials
// service's bundle and released is one the plan no longer produces (KS15,
// D3005). It says the copy, because the copy is the whole of why deleting the
// container loses nothing: the value is in the bundle the service serves this
// repository's runs from, and the container it was read out of is a copy no
// job mounts (D3005's reversal of the ruling of 2026-11-06 for this one
// class).
func copiedModelCause(logical string) string {
	return "the credentials service serves " + logical + " to this repository from its bundle, and no job of it mounts the container any more"
}

// memberCause is why a grant keyed on a member retired: the member is no
// longer one this installation grants it to. Empty when the member is still
// there, which leaves the generic words in place rather than a wrong reason.
func memberCause(member string, spec RepoSpec) string {
	if slices.Contains(launchersWithOperators(spec.Installation.Launchers, spec.Installation.Operators), member) {
		return ""
	}
	return "the member " + member + " is no longer an operator or launcher of this installation"
}

// checkCause is why the daily check's job, invoker grant and Scheduler job
// retired. No spec plans a per-repository check job any more (D3817): the
// project's one catalog check job is what checks images now, so every check
// address a state still holds, and every live one the labels find, retired for
// this one reason -- whatever fugaro.yaml still says about checking.
//
// The per-workflow case -- one workflow stops being checked while others still
// are -- never reaches here: the check job's address is unchanged, so it is an
// update to the same job, not a retirement. Which workflow left is in the
// state's own FUGARO_CHECK_SPEC, not in the spec, and nothing here guesses it.
func checkCause(RepoSpec) string {
	return "the repository checks no image of its own, so it plans no check job"
}

// registryCause is why the registry's address retired, in the user's words
// (KeptRegistry). No spec plans a registry at all any more (D3817), and that is
// the cause for every registry address a state holds. The counted form of this
// address is not a second cause: Retirements leaves it out of the set at all.
func registryCause(RepoSpec) string {
	return "the repository runs no image of its own, so it plans no registry"
}

// buildAccountCause is why the repository's build account retired, naming it by
// the ID the release behind created it under (legacyBuildAccountID). No
// spec plans a build account any more (D3817), so the name survives only here,
// where the row that retires one needs it. Its Kind stays the design's "service
// account": the build account is not a kind of its own, and an operator reads
// which account leaves in the cause.
func buildAccountCause(spec RepoSpec) string {
	return "the repository builds no image of its own, so its build account " + legacyBuildAccountID(spec.Slug) + " leaves the state"
}

// legacyBuildAccountID is the per-repository build account's ID as the release
// behind derived it (internal/backend/gcp's BuildServiceAccountID, retired with
// the per-repository build, D3817): the account a state still holds under
// google_service_account.build, which nothing plans any more and update retires.
// The derivation is frozen here — it must keep naming what an earlier release
// created, so it never follows a change to the gcp package's own naming — and
// its only reader is buildAccountCause, naming the account an operator watches
// leave.
func legacyBuildAccountID(slug string) string {
	readable := legacySlugHashRE.ReplaceAllString(slug, "")
	readable = legacyUnsafeNameRE.ReplaceAllString(strings.ToLower("fugaro-b-"+readable), "-")
	for strings.Contains(readable, "--") {
		readable = strings.ReplaceAll(readable, "--", "-")
	}
	readable = strings.Trim(readable, "-")
	sum := sha256.Sum256([]byte("build\x00" + slug + "\x00"))
	suffix := "-" + hex.EncodeToString(sum[:])[:8]
	if len(readable) > 30-len(suffix) {
		readable = strings.TrimRight(readable[:30-len(suffix)], "-")
	}
	if readable == "" {
		return suffix[1:]
	}
	return readable + suffix
}

// legacySlugHashRE is task.Slug's 16-hex hash suffix, which a legacy name's
// readable part leaves out, and legacyUnsafeNameRE is what the release behind
// turned into "-" when it sanitized one.
var (
	legacySlugHashRE   = regexp.MustCompile(`-[0-9a-f]{16}$`)
	legacyUnsafeNameRE = regexp.MustCompile(`[^a-z0-9-]+`)
)

// FillFromState fills Logical, SecretID, Job, Region and Protected for every
// Retirement from the state's own resource attribute values, walking the
// exported resources of st.Values.RootModule and its children (the same raw
// JSON tf.State keeps, decoded here so that State.Addresses's narrower
// decode stays as it is). A field that cannot be read is left empty, never
// guessed.
//
// Protected is the one field whose empty value is not "unknown but
// harmless": a job whose values cannot be read at all counts as protected,
// the conservative direction. Removals then takes it out of the state and
// the API delete finishes it, and that delete works whatever the job's
// deletion_protection says -- so the conservative reading can never leave a
// resource alive, while the optimistic one can. ProtectedRead is what keeps
// that default from reaching the refusal gate, which may refuse only on a
// value the state actually carries (design §3.1).
func FillFromState(st *tf.State, rets []Retirement) {
	// Every field is decided by the address, never by the Kind words: the
	// same walk serves a caller that built its Retirements by hand.
	kind := make(map[int]string, len(rets))
	for i := range rets {
		segs := addressSegments(rets[i].Address)
		if len(segs) < 2 {
			continue
		}
		typ, name, key := resourceOf(segs)
		switch {
		case typ == "google_secret_manager_secret" && name == "this":
			// The for_each key is the logical name, and prevent_destroy is
			// the module's, not an attribute: both are the address's own.
			kind[i] = "container"
			rets[i].Logical = key
			rets[i].Protected = true
		case typ == "google_artifact_registry_repository" && name == "images":
			// The module's second prevent_destroy resource.
			rets[i].Protected = true
		case typ == "google_cloud_run_v2_job":
			// A job counts as protected until the state's own
			// deletion_protection says otherwise, and that default is set
			// here, before the state is read: a state that is nil, has no
			// values, or does not hold the job at all leaves it protected
			// (see above).
			kind[i] = "job"
			rets[i].Protected = true
		}
	}
	if st == nil || st.Values == nil {
		return
	}
	at := make(map[string]int, len(rets))
	for i, r := range rets {
		at[r.Address] = i
	}
	var walk func(m tf.StateModule)
	walk = func(m tf.StateModule) {
		for _, raw := range m.Resources {
			var res struct {
				Address string          `json:"address"`
				Values  json.RawMessage `json:"values"`
			}
			if err := json.Unmarshal(raw, &res); err != nil {
				continue
			}
			i, ok := at[res.Address]
			if !ok {
				continue
			}
			fillFromValues(&rets[i], kind[i], res.Values)
		}
		for _, c := range m.ChildModules {
			walk(c)
		}
	}
	walk(st.Values.RootModule)
}

// fillFromValues reads one resource's own attributes: a job's name, location
// and deletion_protection, and a container's secret_id. The names are the
// provider schema's, and a value that is not there leaves its field empty --
// a job's protection is left as the protective default it was given.
func fillFromValues(r *Retirement, kind string, values json.RawMessage) {
	if len(values) == 0 {
		return
	}
	var v struct {
		Name               *string           `json:"name"`
		Location           *string           `json:"location"`
		SecretID           *string           `json:"secret_id"`
		DeletionProtection *bool             `json:"deletion_protection"`
		Labels             map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(values, &v); err != nil {
		return
	}
	switch kind {
	case "job":
		if v.Name != nil {
			r.Job = *v.Name
		}
		r.Labels = v.Labels
		if v.Location != nil {
			r.Region = *v.Location
		}
		if v.DeletionProtection != nil {
			r.Protected = *v.DeletionProtection
			// The value was read: only now can the gate say the state
			// carries it (design §3.1's refusal rule).
			r.ProtectedRead = true
		}
	case "container":
		if v.SecretID != nil {
			r.SecretID = *v.SecretID
		}
	}
}

// addressSegments splits a resource address at its top-level dots, so a
// bracketed for_each key or count index never splits a segment.
func addressSegments(addr string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(addr); i++ {
		switch addr[i] {
		case '[':
			depth++
		case ']':
			depth--
		case '.':
			if depth == 0 {
				out = append(out, addr[start:i])
				start = i + 1
			}
		}
	}
	return append(out, addr[start:])
}

// resourceOf splits the last two segments of an address into the resource
// type, its name and its instance key ("" for a resource with neither
// for_each nor count).
func resourceOf(segs []string) (typ, name, key string) {
	name, key = splitIndex(segs[len(segs)-1])
	return segs[len(segs)-2], name, key
}

// splitIndex splits "name[key]" into "name" and the key, unquoted for a
// for_each key and as written for a count index, and "name" into "name" and
// "".
func splitIndex(s string) (string, string) {
	i := strings.IndexByte(s, '[')
	if i < 0 || !strings.HasSuffix(s, "]") {
		return s, ""
	}
	name, raw := s[:i], s[i+1:len(s)-1]
	if key, err := strconv.Unquote(raw); err == nil {
		return name, key
	}
	return name, raw
}

// workflowVariantOf is the workflow variant key of an address inside
// modules/workflow, and false for an address that is not in one.
func workflowVariantOf(segs []string) (string, bool) {
	for i := 1; i+2 < len(segs); i++ {
		if segs[i-1] != "module" {
			continue
		}
		if name, key := splitIndex(segs[i]); name == "workflow" && key != "" {
			return key, true
		}
	}
	return "", false
}

// Removals is the addresses in rets that must leave Terraform's state BEFORE
// the plan, sorted -- what a retirement passes to terraform state rm. It is
// NOT the whole retirement set, and that is the point: only the addresses an
// ordinary apply CANNOT delete qualify, and both halves of that test are
// per-address facts (design §4.2a):
//
//   - still in stateAddrs, so a rerun never passes an address that is gone
//     (terraform state rm of one fails with "No matching objects found");
//   - Protected: a secret container carries prevent_destroy, which aborts
//     the plan before it lists anything, and a Cloud Run job whose state says
//     deletion_protection = true cannot be deleted by an apply once its
//     resource has left the configuration.
//
// A retired job whose state says deletion_protection = false is NOT
// returned: it is exactly the job an apply must delete (the user who
// followed gcp-setup.md's order), and taking its address out here would
// leave it alive in GCP with nothing managing it. The same goes for
// everything else a retired variant owned -- its service account, its IAM
// members, its bucket grant -- which stays in state so the plan deletes it.
func Removals(stateAddrs []string, rets []Retirement) []string {
	inState := make(map[string]bool, len(stateAddrs))
	for _, a := range stateAddrs {
		inState[a] = true
	}
	var out []string
	for _, r := range rets {
		// An address that is empty or could be read as a flag is never
		// passed on, whatever produced it: terraform state rm would refuse
		// it, and fugaro must not be the thing that hands it over.
		if r.Address == "" || strings.HasPrefix(r.Address, "-") {
			continue
		}
		if r.Protected && inState[r.Address] {
			out = append(out, r.Address)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// repoRootModule is the repository root's own module in every address the
// repository root's state holds (deploy/terraform/gcp/roots/repo/main.tf:28),
// and therefore the whole of what a managed project's own retirement may act
// on: the derived resources of the repository the run was asked for, and
// nothing of the installation's, of another repository's or of a root this
// program does not know.
const repoRootModule = "module.repo"

// RetireStop is one address a managed project's plain `fugaro update` will not
// retire by itself, with the reason in the words the run prints.
type RetireStop struct {
	Address string
	Why     string
}

// RetireStops is the rows of rets a managed project's plain `fugaro update`
// does not retire by itself, each with its reason: an address outside the
// repository root's own module, one whose row promises something survives it,
// and — the group the owner's ruling is really about — one whose resource type
// holds data or belongs to the installation rather than to this repository
// (tf.RetirableType's decision). A row that is not in this list is derived: a
// grant, an identity, a job, a schedule.
//
// It is an allowlist read as a question about the whole set, not a filter over
// it, and the caller must treat one row here as a stop for ALL of them: the
// retirement is one state removal, one plan and one apply, so retiring the
// derived addresses and leaving the others would abort the plan on a
// prevent_destroy resource rather than do half the work.
func RetireStops(rets []Retirement) []RetireStop {
	var out []RetireStop
	for _, r := range rets {
		why, stop := retireStop(r)
		if stop {
			out = append(out, RetireStop{Address: r.Address, Why: why})
		}
	}
	return out
}

// retireStop is that decision for one row, and every direction of it is the
// refusing one: a row whose Kept text promises that something survives it (a
// container's value, the images in a registry) is not one an unconfirmed
// retirement may act on whatever its type, an address outside module.repo is
// another installation's or another root's, and a type nobody decided is
// refused by tf.RetirableType's own words.
func retireStop(r Retirement) (why string, stop bool) {
	if r.Kept != "" {
		return r.Kept, true
	}
	segs := addressSegments(r.Address)
	if len(segs) < 4 || segs[0] != "module" || segs[1] != "repo" {
		return "it is not an address of " + repoRootModule + ", the repository root's own module: a managed update retires the derived resources of the repository it runs for and no other", true
	}
	typ, _, _ := resourceOf(segs)
	// A secret container with no Kept text is the one data-bearing type this
	// file's allowlist admits, and it is the class D3005 covers and nothing
	// wider (KS15): a container the run's own read released because the value
	// it held is in the credentials service's bundle and no job mounts it.
	// Only SecretDeleteLabels' answer makes a row such a one -- a container
	// row is created with KeptSecret and loses it nowhere else -- so the
	// ruling of 2026-11-06 stops every other container exactly as it did.
	if typ == "google_secret_manager_secret" {
		return "", false
	}
	retirable, reason := tf.RetirableType(typ)
	if retirable {
		return "", false
	}
	return typ + ": " + reason, true
}

// RetireAllowDelete is the guard's allow-list for p: each delete or replace
// of an address in rets (the retirement set of design §3.1a), and nothing
// else. A replace is ["delete","create"], so it is a delete of an address in
// the set; anything else the plan does to a retired address is not a delete
// and needs no permission.
//
// An address the retirement set does not name is never allowed, however the
// plan came by it: the guard still refuses it (Review Focus 1).
//
// The address the PLAN spells a retired row with may be the counted form of
// the one the set names, and it is the same object: the set is read off the
// state, which a release before the count wrote as X, and the module's own
// moved blocks re-identify that object as X[0] (IM3/R4's registry, build
// account and their grants, modules/repo/registry.tf and build.tf). Every plan
// of that state spells it X[0] -- a whole root's destroy plan included, where
// nothing in the configuration produces the address at all -- so the counted
// form of a named address is allowed too. addressBeforeTheCount is that
// mapping and nothing wider.
//
// A kept row is never allowed either, and that is the third wall of
// "Fugaro never deletes a secret or a secret version" (design §6): a secret
// container and the registry are the two addresses whose module declaration
// carries lifecycle.prevent_destroy, so no plan may delete them and this
// allow-list may not be the thing that lets one try. Nothing reaches the
// guard with such a delete today -- Terraform aborts the plan on the block
// first -- which is exactly why the wall is one line here rather than a
// mechanism: a plan that somehow carried the delete is refused, not applied.
// The rows a retirement really deletes are the ones with no Kept text
// (grants, jobs, service accounts), and they are unaffected.
func RetireAllowDelete(p *tf.Plan, rets []Retirement) []string {
	if p == nil {
		return nil
	}
	inSet := make(map[string]bool, len(rets))
	for _, r := range rets {
		if r.Kept != "" {
			continue
		}
		inSet[r.Address] = true
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		if !slices.Contains(rc.Change.Actions, "delete") {
			continue
		}
		if inSet[rc.Address] || inSet[addressBeforeTheCount(rc.Address)] {
			out = append(out, rc.Address)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// addressBeforeTheCount is the address a state that predates the module's
// count holds a resource under. The moved blocks that declare the move say
// X[0] is the object the state calls X, so a delete at the counted form is
// the delete of the state's address -- and nothing else maps: an address
// without a "[0]" suffix comes back unchanged.
func addressBeforeTheCount(addr string) string {
	return strings.TrimSuffix(addr, "[0]")
}

// accessorAllowDelete is the guard's allow-list for p when this repository
// gives up, to the credentials service, secret accessors its jobs and its
// build hold: every delete in p of one of this root's own accessors that this
// spec no longer produces. It is one walk of the plan and a predicate, the
// re-point rule's shape (RepointedGrantAllowDelete, repoint.go), rather than one
// rule per credential family — so the next class of secret a release serves is
// a clause of the predicate rather than a fifth allow-list, and the flip that
// carries it is admitted by the rule rather than by an edit.
//
// The four flips it reads, and the spec's own record of each:
//
//   - the proxied Bitbucket token (RepoSpec.DropsBitbucketToken, B1.13 part
//     two, D500): the job's account accessor on a name the credentials service
//     holds instead, found by mountsServiceHeldSecret — the Go statement of
//     modules/workflow/sa.tf's own rule, read off the spec BEFORE Readiness so
//     the mounts the drop removes are still in it;
//   - the model credentials (the switch, B2.7, S2; D2072, KS13/KS14): the
//     accessors the model drop took, read off the record it
//     leaves (dropModelMounts keeps the name in SecretIDs with no mount;
//     modelMountDropped below is that difference less the fetched class's own
//     half) — the keys of every repository the credentials service serves,
//     the default account's token or the one this variant is for;
//   - the fetched class (config.VaultFetchesClass(workflow), B3.8, S3): the
//     accessors the vault drop recorded in WorkflowSpec.VaultSecretNames, the
//     same answer modules/workflow/sa.tf's job_secret_names clause reads;
//   - the build account's (RepoSpec.BuildMountsServed, B4.9, S4; D2076,
//     D2077): its module.repo.google_secret_manager_secret_iam_member.build
//     accessors, one per name RepoSpec.Secrets still declares.
//
// It exists because each of those deletes is fugaro's own decision and must not
// cost the user a flag or a second command (CLAUDE.md's HARD RULE; the findings
// B1.13's own review left open, issue #2166, and B2.7's, PR 3152). A managed
// project's plain `fugaro update` converges the same addresses through its own
// retirement (init's retireManaged, whose guard is RetireAllowDelete above). A
// project that is not managed takes the ordinary plan, where the retirement set
// is read and NAMED but nothing removes or deletes it for the user — it is a
// report there — so the guard would refuse the plan's own delete of an address
// the state holds and this spec no longer produces, and the run would stop with
// `fugaro update --retire` (its two typed confirmations) or
// `--allow-delete <address>` as the only ways past. Neither may be a step a
// plain `fugaro update` owes for a flip, so the addresses the flips
// themselves take away are admitted here instead.
//
// Nothing else a plan does to any address is touched: the guard judges every
// other change as before. A name this spec still produces is never admitted (a
// variant the configuration has left, or a name the service does not hold or
// fetch, stops the run as it always has — that retirement is what --retire is
// for), no create is ever admitted, and the plan stays the state's own answer
// about what exists: Terraform plans a destroy only for an instance the state
// holds, so a run whose state read failed still converges.
func accessorAllowDelete(p *tf.Plan, spec RepoSpec) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		if !slices.Contains(rc.Change.Actions, "delete") {
			continue
		}
		if spec.admitsAccessorDelete(rc.Address) {
			out = append(out, rc.Address)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// admitsAccessorDelete is whether addr is a secret accessor of this repository
// root that spec no longer produces, under one of the four flips above. The
// address is parsed once, here, for both shapes — a workflow job's accessor and
// the build's — so the two cannot drift about what they are reading.
func (spec RepoSpec) admitsAccessorDelete(addr string) bool {
	segs := addressSegments(addr)
	if len(segs) < 4 || segs[0] != "module" || segs[1] != "repo" {
		return false
	}
	typ, name, key := resourceOf(segs)
	if typ != "google_secret_manager_secret_iam_member" {
		return false
	}
	switch name {
	case "job":
		variant, ok := workflowVariantOf(segs)
		if !ok {
			return false
		}
		ws, deployed := spec.Workflows[variant]
		return deployed && spec.dropsJobAccessor(ws, key)
	case "build":
		// The build's own accessor is module.repo.<type>.build[key] and nothing
		// deeper: a four-segment address, unlike the job's own below a workflow
		// module. spec.Secrets is what says the name is still this repository's
		// (the mounts SecretMounts produced before the flips took them off the
		// spec), so the accessor of a secret the configuration has left behind
		// is not admitted and stops the run as it always has.
		if len(segs) != 4 || !spec.BuildMountsServed() {
			return false
		}
		_, declared := spec.Secrets[key]
		return declared
	}
	return false
}

// dropsJobAccessor is whether one of the three JOB flips takes this workflow's
// account accessor on key away: the proxied token's, the model drop's, or the
// fetched class's. Their gates and filters are their own predicates rather than
// being restated, and what that leaves out is left out for the same reason a
// plan's own deletes are judged as before: a name the service does not hold or
// fetch, or one this job still mounts, is admitted by none of the three, so a
// delete of it is the operator's own change (D2071, D2072, G17).
//
// The model drop's gate is the switch, which is the one arm left (KS14 removed
// the other two with the tfvars value that carried them): the
// filter below is what says whether THIS job mounted the name, and a root the
// switch holds off plans no drop at all.
func (spec RepoSpec) dropsJobAccessor(ws WorkflowSpec, key string) bool {
	if spec.DropsBitbucketToken() &&
		mountsServiceHeldSecret(ws, key, spec.BitbucketProxied) {
		return true
	}
	if spec.credentialsServiceServes() && modelMountDropped(ws, key) {
		return true
	}
	return config.VaultFetchesClass(config.VaultSecretClassWorkflow) &&
		slices.Contains(ws.VaultSecretNames, key)
}

// modelMountDropped reports whether name is one the model drop took off ws:
// this root still declares its container and this job no longer mounts it, and
// it is not one the fetched class's drop took instead. Those two are the drops
// that leave a name in SecretIDs without a mount (dropModelMounts and
// dropVaultMounts, readiness.go; dropMount takes the name with the mount), and
// VaultSecretNames is the second's own list — which is why the subtraction is
// what is left of the first, and why a drop added later that keeps a container
// has to record its names the way dropVaultMounts does.
//
// It is a function of the spec alone, the arm being the caller's own gate: a
// repository the switch holds off plans no drop at all, so its job mounts
// exactly what it always did and the plan that deletes an accessor there is
// the operator's own change, judged as before (D2071).
func modelMountDropped(ws WorkflowSpec, name string) bool {
	if _, declared := ws.SecretIDs[name]; !declared {
		return false
	}
	if slices.Contains(ws.VaultSecretNames, name) {
		return false
	}
	for _, logical := range ws.SecretEnv {
		if logical == name {
			return false
		}
	}
	return true
}

// RetiredProjectModelCopies is the installation's project-wide model
// containers this update retires (KS16), which is KS15's rule read for the
// copies the installation itself owns: the containers whose newest value the
// credentials bundle already holds — copied, so the service serves what the
// job stops mounting (D3005, R7's story) — named by the container ID the
// installation's own naming gives each.
//
// The second fact of that rule is not restated here: whether a deployed job
// still names the container is ProjectCopiesToDelete's answer, and the run
// applies exactly the set it returns, so a container a shared job of the
// release behind still mounts is kept alive and asked about again (G4). The
// first fact is the caller's, because only the door that read the bundle can
// answer it — internal/cli's readCredentialsBundle — and what it passes is the
// names whose value that reading found; a name whose value is NOT in the
// bundle is not retired, whatever its container is: deleting it would take the
// last copy of a credential with it (KS15's "only after its copy").
//
// The containers come from the installation's own derivation
// (ProjectModelContainers), so a name the release no longer produces a
// container for is the only kind that reaches a plan at all: a name it still
// derives is subtracted before the mark, the delete and the state removal
// (UnplannedCopies), the same way D3325's copies are, and the release that
// stops deriving them is the one that turns this class on.
func RetiredProjectModelCopies(containers map[string]string, copied []string) []ProjectCopy {
	held := make(map[string]bool, len(copied))
	for _, name := range copied {
		held[name] = true
	}
	var out []ProjectCopy
	for _, name := range slices.Sorted(maps.Keys(containers)) {
		if !held[name] {
			continue
		}
		out = append(out, ProjectCopy{Name: name, ID: containers[name]})
	}
	return out
}

// StateRmFunc is (*tf.TF).StateRm: the one terraform call a retirement's
// state removal makes. It is an interface here so that the removal's own
// behaviour -- one call per address, in order, and a vanished address
// tolerated -- is testable without a terraform binary.
type StateRmFunc func(ctx context.Context, addrs ...string) error

// noMatchingObjects is what terraform prints for `state rm` of an address
// the state no longer holds. The tolerance keys on the command as well as
// the text, so nothing else can be swallowed by it.
const noMatchingObjects = "No matching objects found"

// RemoveFromState removes addrs from Terraform's state, one call per
// address and in order, and reports which of them the state had already
// lost. Nothing is destroyed: state rm leaves the live resource exactly as
// it was, which is what makes a state-removed secret re-adoptable by label
// and a state-removed job deletable through the API.
//
// This is the second line of defence of the resume path, not the first:
// Removals returns only protected addresses still in the state, so an
// address an earlier run already removed is normally never passed here at
// all. But one can still vanish between the state read and the call -- a
// hand-run `terraform state rm` in another terminal, or a partial earlier
// failure -- and terraform then fails the whole call. So the call is made
// per address, and exactly terraform's own "No matching objects found"
// from `state rm` is reported as already gone instead of as a failure.
// Neither defence replaces the other.
//
// The two halves are returned as they are reached, so a real failure still
// tells the caller which addresses were removed before it.
func RemoveFromState(ctx context.Context, stateRm StateRmFunc, addrs []string) (removed, gone []string, err error) {
	for _, a := range addrs {
		if err := stateRm(ctx, a); err != nil {
			if alreadyGone(err) {
				gone = append(gone, a)
				continue
			}
			return removed, gone, fmt.Errorf("removing %s from the state: %w", a, err)
		}
		removed = append(removed, a)
	}
	return removed, gone, nil
}

// alreadyGone is whether err is terraform's own report that `state rm`
// found no object for an address. A message that merely contains the words,
// from another command or from somewhere else entirely, is not.
func alreadyGone(err error) bool {
	var xe *tf.ExitError
	if !errors.As(err, &xe) {
		return false
	}
	return xe.Command == "state rm" && strings.Contains(xe.Stderr, noMatchingObjects)
}

// --- Task 4: the orphan set, read from the labels -------------------------
//
// The state alone cannot answer the question a rerun asks. Retirements is
// state − spec, and the retirement's first step removes addresses from the
// state (design §4.2a), so after a failed run the orphaned job is in no
// state at all. The labels are the second source of truth (design §3.1a):
// discovery's own rule -- a resource under one of our names that carries our
// mark is ours -- applied to the resources that outlive the configuration.

// OrphanLabels are the labels every resource of this repository carries
// (v1.md §8.2). They are also the secrets.list filter, which takes the one
// shape both the real API and the fake do.
func OrphanLabels(spec RepoSpec) map[string]string {
	return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label}
}

// labelFilter is OrphanLabels as a list filter, in the shape
// discover.go's extraSecrets already sends.
func labelFilter(labels map[string]string) string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		out = append(out, "labels."+k+"="+labels[k])
	}
	return strings.Join(out, " AND ")
}

// Orphans are the cloud resources the labels say are ours that spec no
// longer produces, in two groups:
//
//   - retirements: a workflow job whose fugaro_workflow is no longer a
//     variant key of spec.Workflows, the check job (fugaro_role=check) when
//     spec.Check is nil, and a labelled secret container whose logical name
//     spec no longer mounts while the state still holds its address.
//   - notes: a labelled secret container whose logical name is no longer
//     mounted and whose address the state no longer holds. Informational
//     only: RetireSet never counts one as a retirement, so a kept container
//     an earlier run released can never make the summary, the refusal gate
//     or --retire fire again. Without this split every later
//     `fugaro update` would re-report the two OAuth tokens forever,
//     because a kept container is forgotten by design (design §3.1a).
//
// stateAddrs are the addresses the state holds, which is the only thing that
// tells the two groups apart: a container the *current* retirement releases
// has its address in the state while the run starts, and one an earlier
// retirement already released is remembered by nothing but its labels.
//
// It is read-only -- one jobs.list, one secrets.list with a label filter --
// and runs under --plan-only too. A label call that is refused degrades
// loudly rather than silently (design §3.1a): the warning names the call,
// the permission and the gcloud command that answers the question by hand,
// the run continues with the state-derived set, and "nothing to retire" and
// "could not look" stay different sentences. A refused read narrows what the
// run can see; it never makes it see something that is not there. The error
// is for a context that was abandoned, which is the run giving up rather
// than a permission the operator lacks.
func Orphans(ctx context.Context, c *Clients, spec RepoSpec, stateAddrs []string) (rets, notes []Retirement, warnings []string, err error) {
	jobs, warn, err := orphanJobs(ctx, c, spec)
	if err != nil {
		return nil, nil, nil, err
	}
	if warn != "" {
		warnings = append(warnings, warn)
	}
	rets = append(rets, jobs...)

	containers, notes, warn, err := orphanContainers(ctx, c, spec, stateAddrs)
	if err != nil {
		return nil, nil, nil, err
	}
	if warn != "" {
		warnings = append(warnings, warn)
	}
	rets = append(rets, containers...)
	slices.SortFunc(rets, byAddress)
	slices.SortFunc(notes, byAddress)
	return rets, notes, warnings, nil
}

// byAddress orders retirements, so a set built from two sources reads the
// same however the cloud listed them.
func byAddress(a, b Retirement) int { return strings.Compare(a.Address, b.Address) }

// orphanJobs are the labelled Cloud Run jobs of this repository that spec no
// longer produces. The two kinds carry different labels and so get one rule
// each (design §3.1a, review B2): a workflow job is judged by
// fugaro_workflow -- the variant key -- and the check job by fugaro_role,
// which it carries in place of a workflow label. A rule that asked every job
// for fugaro_workflow would get the check job wrong in both directions: it
// would call a live check job an orphan on every run while the check is
// still wanted, and it would leave a genuinely retired one alive forever.
func orphanJobs(ctx context.Context, c *Clients, spec RepoSpec) ([]Retirement, string, error) {
	parent := "projects/" + spec.GCPProject + "/locations/" + spec.Region
	var out []Retirement
	err := c.Run.Projects.Locations.Jobs.List(parent).Pages(ctx, func(p *run.GoogleCloudRunV2ListJobsResponse) error {
		for _, j := range p.Jobs {
			if !hasMarks(j.Labels, OrphanLabels(spec)) {
				continue
			}
			if r, ok := orphanJob(j, spec); ok {
				out = append(out, r)
			}
		}
		return nil
	})
	if err != nil {
		warn, fatal := labelCallFailed(ctx, "the repository's Cloud Run jobs", "run.jobs.list",
			"gcloud run jobs list --project "+spec.GCPProject+" --region "+spec.Region, err)
		return nil, warn, fatal
	}
	return out, "", nil
}

// orphanJob is one labelled job of this repository as a retirement, and
// whether it is one at all: a job of a variant the spec still builds is not,
// whatever the state says, and neither is the check job while the check is
// still wanted.
func orphanJob(j *run.GoogleCloudRunV2Job, spec RepoSpec) (Retirement, bool) {
	name := lastSegment(j.Name)
	switch variant := j.Labels[gcp.LabelWorkflow]; {
	case variant != "":
		if _, live := spec.Workflows[variant]; live {
			return Retirement{}, false
		}
		return Retirement{
			Address: workflowJobAddress(variant), Kind: "workflow job", Cause: variantCause(variant, spec),
			Job: name, Region: spec.Region,
			// Out of the configuration, so no apply can lower its
			// deletion_protection any more: the API delete is the only
			// thing that finishes it (design §4.2c).
			Protected: true,
		}, true
	case j.Labels[gcp.LabelRole] == gcp.RoleCheck && spec.Check == nil:
		return Retirement{
			Address: checkJobAddress(), Kind: "check job", Cause: checkCause(spec),
			Job: name, Region: spec.Region, Protected: true,
		}, true
	}
	return Retirement{}, false
}

// mountedSecrets are the logical secrets the spec's own jobs mount: every
// workflow's mounts and the check job's, read off the spec's own SecretEnv
// maps. It is the pre-union answer to "the configuration still produces
// it" -- Readiness's union of the live containers goes into RepoSpec.Secrets
// and never into a mount (readiness.go's N4 rule) -- and it is the question
// §3.1a asks of a labelled container, never the map: the map holds every
// correctly-labelled live container whether anything mounts it or not, so
// asking it would make this call's answer a tautology.
func mountedSecrets(spec RepoSpec) map[string]bool {
	out := make(map[string]bool)
	for _, ws := range spec.Workflows {
		for _, logical := range ws.SecretEnv {
			out[logical] = true
		}
	}
	if spec.Check != nil {
		for _, logical := range spec.Check.SecretEnv {
			out[logical] = true
		}
	}
	return out
}

// orphanContainers are the labelled secret containers of this repository
// that no workflow and no check job of the configuration mounts any more
// (design §3.1a). The call is a new one: discovery Gets each logical name of
// the spec, so it can only ever see a container the new spec still produces,
// which is exactly what an orphan is not.
//
// The test is the mounts, not RepoSpec.Secrets, and the difference is the
// whole of this call: Readiness has already unioned every correctly-labelled
// live container back into spec.Secrets (Existing.ExtraSecrets, N4 -- the
// project-secrets rule that a config edit may never shrink the module's
// for_each), so a container the labels find is always a key of that map, and
// a test against the map would skip every one of them. A container the state
// no longer holds is a note: a secret an earlier retirement already released,
// which is what makes a rerun name it instead of forgetting it.
//
// The union has a second consequence, and it is what keeps the released group
// to what the design says it is. The same union that puts the logical name
// back into spec.Secrets puts the address back into spec.Addresses(), so
// DiscoverRepo writes an import for the container and the plan re-produces
// it: the run that would call it a retirement is the run that adopts it, and
// removing it from the state would leave it unmanaged if the run stopped
// before the apply. Only a container whose address the spec does not produce
// can be released -- design §3.2's KEPT case, "a container the label list did
// not find, or did not find correctly labelled" -- so this branch is the
// conservative floor for a caller whose spec has not been through Readiness
// rather than a path the CLI's own run takes. The note branch below is
// unaffected either way: a note is informational, and it names a container
// the same run does adopt.
func orphanContainers(ctx context.Context, c *Clients, spec RepoSpec, stateAddrs []string) (rets, notes []Retirement, warn string, err error) {
	inState := make(map[string]bool, len(stateAddrs))
	for _, a := range stateAddrs {
		inState[a] = true
	}
	produced := make(map[string]bool)
	for _, a := range spec.Addresses() {
		produced[a] = true
	}
	mounted := mountedSecrets(spec)
	err = c.Secrets.Projects.Secrets.List("projects/"+spec.GCPProject).
		Filter(labelFilter(OrphanLabels(spec))).
		Pages(ctx, func(p *secretmanager.ListSecretsResponse) error {
			for _, s := range p.Secrets {
				logical := s.Labels[gcp.LabelSecret]
				if logical == "" {
					continue
				}
				if mounted[logical] {
					continue
				}
				r := Retirement{
					Address: secretContainerAddress(logical), Kind: "secret container", Cause: secretCause(logical),
					Kept: KeptSecret, Logical: logical, SecretID: lastSegment(s.Name), Protected: true,
				}
				// A container this run releases is a retirement whether the
				// state still holds it or not (KS15, D3005): the value is in
				// the credentials service's bundle, no job mounts the
				// container, and the API delete is what finishes it. The
				// state-less case is not the note branch's "an earlier
				// retirement already released it" -- it is the leftover of a
				// run whose state removal landed and whose API delete did
				// not, which is exactly what a rerun has to finish. No other
				// container ever loses its KeptSecret here.
				if slices.Contains(spec.CopiedModelSecrets, logical) {
					r.Cause = copiedModelCause(logical)
					r.Kept = ""
					rets = append(rets, r)
					continue
				}
				// Produced means adopted: the union put the logical name
				// back into spec.Secrets, so the plan re-produces this
				// address and the state row belongs to the resource the
				// plan keeps. Nothing is released and nothing leaves the
				// state, so it is a note, not a retirement.
				if inState[r.Address] && !produced[r.Address] {
					rets = append(rets, r)
					continue
				}
				notes = append(notes, r)
			}
			return nil
		})
	if err != nil {
		warn, fatal := labelCallFailed(ctx, "the repository's secrets", "secretmanager.secrets.list",
			"gcloud secrets list --project "+spec.GCPProject+" --filter='"+labelFilter(OrphanLabels(spec))+"'", err)
		return nil, nil, warn, fatal
	}
	return rets, notes, "", nil
}

// DeployedSecretIDs is every Secret Manager container a deployed Cloud Run job
// of the installation names in its environment, by container ID, with whether
// the question was answered at all and the warning a caller prints when it was
// not.
//
// It is what answers G4 for a project copy D3325 retires: the state removal
// destroys nothing, so the copy may be deleted only on a run that can see that
// no deployed template reads it any more (ProjectCopiesToDelete). One paged
// jobs.list answers the whole question — the listing carries each job's
// template with its containers and their env, the same read this package's
// timeout lookup and the owner's check920 script are built on — so no job is
// read a second time, and the Cloud Run read quota launches share pays for one
// walk however many jobs the installation has.
//
// The read covers EVERY job of the installation, not this repository's: the
// job that still mounts a project copy is any repository's, including one this
// run never touches. It fails closed, and answered is what makes that a fact a
// caller cannot get wrong: false — no client, a listing that was refused or
// failed, a run whose own context is done — is a question that was never
// answered, and "could not look" must never read as "nothing names it" for a
// call that deletes a container. Only true says the IDs are the installation's
// deployed mounts.
func DeployedSecretIDs(ctx context.Context, c *Clients, spec InstallationSpec) (ids map[string]bool, answered bool, warning string) {
	if c == nil || c.Run == nil {
		return nil, false, jobsReadFailed(ctx, errNoRunClient, spec)
	}
	parent := "projects/" + spec.Project + "/locations/" + spec.Region
	out := map[string]bool{}
	err := c.Run.Projects.Locations.Jobs.List(parent).Pages(ctx, func(p *run.GoogleCloudRunV2ListJobsResponse) error {
		for _, j := range p.Jobs {
			if j == nil || j.Template == nil || j.Template.Template == nil {
				continue
			}
			for _, ctr := range j.Template.Template.Containers {
				if ctr == nil {
					continue
				}
				for _, e := range ctr.Env {
					if e == nil || e.ValueSource == nil || e.ValueSource.SecretKeyRef == nil {
						continue
					}
					if id := lastSegment(e.ValueSource.SecretKeyRef.Secret); id != "" {
						out[id] = true
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, false, jobsReadFailed(ctx, err, spec)
	}
	return out, true, ""
}

// errNoRunClient is a read there was no client to make: no Cloud Run service is
// connected in this run, which is a state the update door never reaches — it
// builds every client or fails before a step runs — and one no caller may read
// as "nothing names it" if it ever does.
var errNoRunClient = errors.New("there is no Cloud Run client in this run")

// jobsReadFailed is the one warning DeployedSecretIDs answers a read it could
// not make with: what stays undone because of it, and the gcloud command that
// asks the same question by hand. Empty, with the run abandoned, is a run that
// is giving up rather than a permission the operator lacks — the caller prints
// no line for a run that is already over, and answered false keeps the copies
// alive either way.
func jobsReadFailed(ctx context.Context, err error, spec InstallationSpec) string {
	if ctx.Err() != nil {
		return ""
	}
	call := "gcloud run jobs list --project " + spec.Project + " --region " + spec.Region
	return fmt.Sprintf("workflow-secret copies were marked retired but not deleted: the Cloud Run jobs could not be read (%v); check with: %s",
		err, call)
}

// labelCallFailed is what a refused or failed label call is: a warning that
// names the call, the permission and the gcloud command that answers the
// question by hand, and nothing at all when the run itself was abandoned.
func labelCallFailed(ctx context.Context, what, permission, gcloud string, err error) (warning string, fatal error) {
	if ctx.Err() != nil {
		return "", fmt.Errorf("listing %s: %w", what, err)
	}
	return fmt.Sprintf("could not list %s (%s): %v; orphaned resources cannot be checked, so anything the state no longer holds will not be named. Check by hand with: %s",
		what, permission, err, gcloud), nil
}

// workflowJobAddress and checkJobAddress are the addresses the modules give
// the two kinds of job, so an orphan read from the labels deduplicates
// against the state's own row for the same resource instead of being
// reported twice.
func workflowJobAddress(variant string) string {
	return "module.repo.module.workflow[" + strconv.Quote(variant) + "].google_cloud_run_v2_job.this[0]"
}

func checkJobAddress() string { return "module.repo.google_cloud_run_v2_job.check[0]" }

// secretContainerAddress is the address modules/repo/secrets.tf gives the
// container of a logical name.
func secretContainerAddress(logical string) string {
	return "module.repo.google_secret_manager_secret.this[" + strconv.Quote(logical) + "]"
}

// lastSegment is the name a full resource name ends in.
func lastSegment(name string) string { return name[strings.LastIndex(name, "/")+1:] }

// RetireSet is the retirement set of design §3.1a: Orphans' retirements
// unioned with the state-derived rows, deduplicated by address. Orphans wins
// on the fields it read from the live resource -- Job, Region, SecretID,
// Logical -- and nothing else: Protected, Kept, Kind and Cause stay the
// state-derived row's, because the state is what says whether an ordinary
// apply can delete the address at all.
//
// Orphans' notes are never part of it, and that is the whole point of the
// split: a kept container an earlier retirement already released cannot make
// the summary print, cannot open the refusal gate and cannot make --retire
// the next command.
func RetireSet(orphans, retired []Retirement) []Retirement {
	out := make([]Retirement, 0, len(orphans)+len(retired))
	at := make(map[string]int, len(orphans)+len(retired))
	for _, r := range retired {
		if r.Address == "" {
			continue
		}
		if _, dup := at[r.Address]; dup {
			continue
		}
		at[r.Address] = len(out)
		out = append(out, r)
	}
	for _, o := range orphans {
		i, ok := at[o.Address]
		if !ok {
			at[o.Address] = len(out)
			out = append(out, o)
			continue
		}
		for _, f := range []struct{ live, into *string }{
			{&o.Job, &out[i].Job}, {&o.Region, &out[i].Region},
			{&o.SecretID, &out[i].SecretID}, {&o.Logical, &out[i].Logical},
		} {
			if *f.live != "" {
				*f.into = *f.live
			}
		}
	}
	slices.SortFunc(out, byAddress)
	return out
}

// RetireSplit sorts a retirement set by what actually happens to each
// address, which is what the summary's counts and the API delete's own loop
// both read (design §3.2). The three groups are exclusive and are decided by
// facts, never by the address's kind:
//
//   - api: the rows the Cloud Run API deletes after the apply. A job is one
//     when its own labels name it (JobDeleteLabels) AND the apply cannot
//     delete it: either it is state-removed and the delete is what finishes
//     it, or the state does not hold it at all (the rerun after a failed
//     run, where the labels are the only record left). A job the state still
//     holds with deletion_protection = false is NOT one: the plan deletes
//     it, and calling the API on it as well would be a second delete of a
//     resource the apply already took.
//   - kept: the rows nothing deletes (Kept is set: a secret container, the
//     registry).
//   - apply: everything else -- the addresses the plan's own delete list
//     covers.
func RetireSplit(stateAddrs []string, spec RepoSpec, rets []Retirement) (api, apply, kept []Retirement) {
	inState := make(map[string]bool, len(stateAddrs))
	for _, a := range stateAddrs {
		inState[a] = true
	}
	for _, r := range rets {
		switch {
		case r.Kept != "":
			kept = append(kept, r)
		case apiDeleted(r, spec, inState):
			api = append(api, r)
		default:
			apply = append(apply, r)
		}
	}
	return api, apply, kept
}

// apiDeleted is whether the Cloud Run API delete is what finishes r, or the
// Secret Manager one for the one container class that has an API delete at
// all: a row the label rule names (JobDeleteLabels, or SecretDeleteLabels for
// a container this run released) and that no apply can delete -- out of the
// state already, or state-removed because its protection is still on.
func apiDeleted(r Retirement, spec RepoSpec, inState map[string]bool) bool {
	if _, ok := JobDeleteLabels(spec, r); !ok {
		if _, ok := SecretDeleteLabels(spec, r); !ok {
			return false
		}
	}
	return !inState[r.Address] || r.Protected
}

// HasMarks reports whether have carries every pair in want: the label rule
// discovery adopts by and a delete checks before it runs. It is hasMarks
// (discover.go) exported for the retirement's API delete, which lives in
// internal/cli and must apply the same rule Orphans applies here -- the two
// kinds of job carry different labels, and a delete judged by the wrong one
// either refuses a legitimate delete or takes another variant's job.
func HasMarks(have, want map[string]string) bool { return hasMarks(have, want) }

// Marks is marks (discover.go) exported for the same reader: it renders the
// labels a container carries as the pairs a person reads, in the house form
// (fugaro=managed fugaro_project=acme), where a Go map printed by %s reads as
// map[fugaro:managed ...] and names nothing the reader can compare.
func Marks(have, want map[string]string) string { return marks(have, want) }

// JobDeleteLabels is the label set the API delete must find on the live job
// of a retired address, and whether there is one: the fugaro mark and this
// repository's label, plus fugaro_workflow=<the retired variant> for a
// workflow job, or fugaro_role=check for the check job -- which carries no
// fugaro_workflow at all (modules/repo/check.tf:22-26). A check job judged
// by a workflow label would be refused forever; a workflow job judged by
// fugaro_role alone would take a surviving variant's job (design §4.2c,
// review B2).
func JobDeleteLabels(spec RepoSpec, r Retirement) (map[string]string, bool) {
	want := OrphanLabels(spec)
	switch r.Kind {
	case "workflow job":
		variant, ok := workflowVariantOf(addressSegments(r.Address))
		if !ok {
			return nil, false
		}
		want[gcp.LabelWorkflow] = variant
	case "check job":
		want[gcp.LabelRole] = gcp.RoleCheck
	default:
		return nil, false
	}
	return want, true
}

// SecretDeleteLabels is the label set Secret Manager's delete must find on the
// live container of a retired address, and whether there is one: the fugaro
// mark, this repository's label (OrphanLabels) and fugaro_secret=<the logical
// name> (modules/repo/secrets.tf), for a container this run released — a row
// with no Kept text whose logical name is one of spec's CopiedModelSecrets
// (KS15, D3005).
//
// Anything else answers false, and the two directions of that matter. A
// container row that keeps its value (KeptSecret) is never deleted, however it
// reached the set: the promise the row carries is the old ruling's, and only a
// name the run's own bundle read released carries none. And a name the spec
// does not list is not one this run may act on: the cloud, not this program,
// is the record of who wrote a container, and the labels are what the delete
// checks before it runs, exactly as for a job.
func SecretDeleteLabels(spec RepoSpec, r Retirement) (map[string]string, bool) {
	if r.Kind != "secret container" || r.Logical == "" || r.Kept != "" {
		return nil, false
	}
	if !slices.Contains(spec.CopiedModelSecrets, r.Logical) {
		return nil, false
	}
	want := OrphanLabels(spec)
	want[gcp.LabelSecret] = r.Logical
	return want, true
}

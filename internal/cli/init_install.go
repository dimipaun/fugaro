package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/billing"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"

	// The managed-mode package of internal/managed, aliased because this file
	// already imports internal/infra/managed as managed (the creation fact's
	// object): managedmode is the package of the managed apply path, and the
	// state bucket below is its first caller in the CLI (Task 3.1's apply is
	// the next).
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// markCreated records the creation fact in the runs bucket of a project
// this run created (or resumed: creation), and sets up the state bucket a managed apply keeps its
// state in: the object at the bucket's root that no credential a run
// holds can write (internal/infra/managed, design D56/D57; Task 0.1 of
// docs/managed-projects/implementation-plan.md) and D77's dedicated
// fugaro-managed-tfstate-<project> (Task 1.5 (3) of the same plan). A later
// run reads the marker to know the project is Fugaro's own, so it is written
// by the run that knows the fact, on the operator's own credentials, and by
// nothing else: the project stage runs first and the runs bucket does not
// exist until the installation stage has applied, so this is the one place
// and the one moment either step can run from.
//
// The fact is the project this run created, and nothing else (D73: adding
// Firebase to an existing project is not creating one, so update --firebase-project
// writes nothing). It has two halves since Task 3.0 — the object above, and
// the fugaro_managed label on the GCP project itself — and they are written
// here together because they are one fact about one creation: the read
// requires both (managed.readFact), so a run that wrote one and not the other
// has marked nothing and says so rather than reporting a half-mark. This is
// the only writer of either, and it is on the operator-run creating path, so
// neither mark has a path from a coding agent's session or from a managed
// apply.
//
// The write itself refuses anything but that fact
// (managed.WriteMarker, managed.WriteManagedLabel); what is here is the rest: which bucket — the
// project's own, under the name the read of Task 0.2 looks in and no other —
// which project number, and what to say when it cannot be written.
//
// It runs at the end of the converge and never changes its outcome: the
// engine calls it from outcome, before the result is printed, so what it
// warns is in the account a --json consumer reads and not only on stderr. A run that
// created the project and then failed later still records the fact — the
// project exists, and the part of the work that succeeded must not be lost
// — and a write that fails is a warning, never a failure of the run: an
// unmarked project is the fail-closed direction (nothing is skipped for it,
// which is where a project that was not created in this run stays).
//
// The budget a managed fact records is never one the run failed to create:
// the Terraform budget is a resource of the installation root, and the fact
// is written only when r.res.Outputs names the runs bucket, which only
// writeConfig sets, after that root's apply succeeded. An apply the budget
// failed (a currency that is not the billing account's, say) leaves Outputs
// unset, so the project is left unmarked and the warning below says so
// (TestManagedFactIsNotWrittenWhenTheInstallationApplyFails). Later stages
// (images, secrets, the repository) do not carry the budget, so their
// failure does not take back a fact the installation apply made true. The
// figures themselves are checked before anything is created
// (checkCreateProject, managed.Budget.Check).
func (e *initEngine) markCreated(ctx context.Context) {
	r := e.r
	if c := r.o.created; c != nil {
		// projectExisted is the last read's answer, and the stage reads the
		// project again after creating it: it was there before this run only
		// if this run did not create it.
		c.Created, c.Existed = r.res.Created, r.projectExisted && r.res.Created == ""
	}
	// created is the project this converge marks, and it is one of three
	// things. Created is set by the project stage alone, inside its create
	// branch, and Adopted beside it, inside its adopt branch (projectStage.Apply
	// in init_project.go): a project that was there and held nothing of
	// Fugaro's, which this run uses as if it had created it (the owner's
	// ruling of 2026-11-22) and marks exactly as a creation is marked — the
	// run decided to adopt it on what it read of the project itself, so there
	// is no label of anyone's to confirm. The other is a resumed project (the
	// owner's ruling of 2026-10-23: a setup resumed by a later run is managed
	// by default): the project stage read a project carrying
	// fugaro_created=true or fugaro_created=adopted, the label the run that
	// made it Fugaro's wrote (infra.CreateProject, infra.WriteAdoptedLabel).
	// That label is forgeable by anyone who may update the project, so it only
	// says which project to ask about: the mark is written only where a person
	// at their own terminal confirms the step (confirmResumedMark; nothing is
	// typed there, the policy's confirmations being gone — T7), and never
	// under --yes, --non-interactive, --json or in a coding agent's session.
	// It is asked only once the installation's runs bucket is known, since
	// that is where the mark goes. "" means this run neither made nor
	// confirmed a resumed project, and then there is no fact to record: every
	// ordinary run of an existing installation — fugaro's own, belong, the
	// owner's — comes through here with it empty.
	if r.res.Created == "" && r.res.Adopted == "" && r.resumedCreation != "" && !r.resumeConfirmed && e.c != nil && r.res.Outputs != nil && r.res.Outputs.RunsBucket != "" {
		r.resumeConfirmed = r.confirmResumedMark()
	}
	created := r.creation()
	// made is how the project became Fugaro's, for the sentences below: the
	// same word confirmResumedMark uses for the two kinds of resume. noun is
	// the same fact as the thing a run resumes, which those sentences need
	// ("resumed the creation of", "resumed the adoption of").
	made, noun := "created", "creation"
	if r.res.Adopted != "" || r.resumedCreation == infra.AdoptedLabelValue {
		made, noun = "adopted", "adoption"
	}
	if created == "" {
		// This run made no project Fugaro's, so there is no fact to record.
		// Nothing is said: every way here is one the run's own output already
		// names (a step left for the person, a stage that stopped), and there
		// is no flag left whose promise a reader has to be told was not kept
		// (R3, D2214).
		return
	}
	if e.c == nil {
		r.warn(fmt.Sprintf("project %s is not marked as managed yet: this run stopped before its installation was set up (at the billing step, or earlier), and the mark goes in the installation's runs bucket. It is marked automatically when you rerun fugaro setup once billing is linked", created))
		return
	}
	if created != r.gcpProject {
		r.warn(fmt.Sprintf("this run created project %s but installs into %s: neither is marked as managed", created, r.gcpProject))
		return
	}
	bucket := ""
	if r.res.Outputs != nil {
		bucket = r.res.Outputs.RunsBucket
	}
	if bucket == "" {
		// The failed step and the rerun line already say what is left.
		r.detailOnly(fmt.Sprintf("project %s was %s but the runs bucket it would be marked in is not known in this run (the installation did not finish): it is not marked, so nothing is skipped for it until it is", created, made))
		return
	}
	// The bucket must be the project's own, under the default name, for the
	// same reason init's owner() refuses any other (initEngine.owner in init_review.go): a
	// custom --runs-bucket would take the marker where the read of Task 0.2
	// does not look — owner() reads fugaro-runs-<project>, and Task 0.2's
	// IsManaged locates the bucket the same way. A marker in a custom bucket
	// is the fail-closed direction and still a silently unmanaged project,
	// so this writes only into the name the read knows and says which name
	// it found instead.
	if want := "fugaro-runs-" + created; bucket != want {
		r.warn(fmt.Sprintf("project %s was %s but its runs bucket is %s, not %s: it is not marked as managed, because the marker is only read from the default bucket name", created, made, bucket, want))
		return
	}
	// The number is what makes the marker about this project and not about a
	// bucket of the same name in someone else's project (managed.WriteMarker
	// checks the bucket against it).
	// The amount EVERY creating run records, and nothing else (T2a and T2c of
	// docs/managed-flag-ergonomics, D2212, D2214): the budget is a fact of the
	// run that creates the project, not of any flag — it is what a later run
	// and the carry read the alert by (R5, R7), and a creation that recorded
	// none leaves an alert with nothing to keep it by. The figures are the run's own where it has
	// any and the defaults where it does not (budgetFigures); the
	// installation's own block carries the same ones, unless the run linked no
	// account, and then it carries none at all (installOptionsCarrying). No
	// bound on the billable image builds is passed and none is asked for: the
	// count is gone from the marker (D1543).
	amount, currency := r.o.budgetFigures()
	budget := &managed.Budget{Amount: amount, Currency: currency}
	// The one command that adds the alert where this run created none: a
	// budget is an alert on a billing account (D2216), and a creating run that
	// linked none has an amount and a currency but no account to put them on.
	// The amount is recorded above either way, so the command is the whole of
	// what is left for the owner — and it is said here as well as at the
	// wizard's own line, because the runs that reach here asked nothing (a
	// project that is already there keeps the budget its own, askBudget) or
	// nobody could answer them. A run that paused at billing and answered the
	// question at its resume prints both (settleBudget): the same amount, once
	// as what the installation's variables do not carry and once as what adds
	// the alert.
	// r.budgetAccount is the account this run's variables carry the alert on,
	// so its absence is exactly the alert's absence: the review reads the same
	// field to admit the plan's budget resource.
	if r.budgetAccount == "" {
		r.warn(fmt.Sprintf("no billing account was given, so no alert was created: add it with `fugaro update --budget %d --budget-currency %s --billing-account <id>`", amount, currency))
	}
	number, err := infra.ProjectNumber(ctx, e.c, created)
	if err == nil {
		err = managed.WriteMarker(ctx, e.c.Storage, bucket, created, r.gcpProject, number, budget)
	}
	fact := err == nil
	// The first half is on disk from here on, and a caller that acts on what
	// this run did (fugaro restore) has to tell it from the whole mark: the
	// object without the label is a project the read answers "not managed"
	// for, and it is a project an owner-run label away from being complete.
	if fact {
		if c := r.o.created; c != nil {
			c.Fact = true
		}
	}
	// The other half of the same fact, in the same step and on the same
	// values: the fugaro_managed label on the project itself (Task 3.0).
	// Both or neither — a project with the object and no label is not
	// managed to the read (managed.readFact requires both), so a run that
	// wrote one and not the other has not marked the project and must not
	// say it did. The two are one operator-run step, which is the whole
	// reason they are here rather than spread across two: the writers of
	// either are this run and the owner's own `fugaro managed flag` (Task
	// 6.1), both on the operator's own credentials before a person, and
	// neither a coding agent's session (which cannot create a project at
	// all — projectStage.Apply needs a terminal and a typed confirmation)
	// nor `fugaro managed apply`, which only reads, reaches one.
	//
	// The label is written for every managed creation, as it has been since
	// the mark had two halves: while managed projects were off
	// (managedDeployerShipped, false until 0.10.0) this step was skipped, and
	// 0.10.0 is the release that made a project this run created read as
	// managed again.
	if err == nil {
		err = managed.WriteManagedLabel(ctx, e.c.CRM, created, r.gcpProject)
	}
	marked := err == nil
	switch {
	case marked:
		if c := r.o.created; c != nil {
			c.Marked = true
		}
		how := "this run created"
		switch {
		case r.res.Adopted != "":
			how = "this run adopted"
		case r.res.Created == "":
			how = "this run resumed the " + noun + " of"
		}
		fmt.Fprintf(r.w, "recorded that %s project %s: it is Fugaro-managed (gs://%s/%s, labelled %s=%s)\n", how, created, bucket, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue)
	case fact:
		// The half-written mark: the object landed and the label did not.
		// What completes it is an owner's own command, and which one depends
		// on what the object records — the split restore's own refusal draws
		// (restore.go): the flag replaces a fact that records no amount and
		// writes both halves in one command, while the fact a creating run
		// writes already records one, no command of ours rewrites a fact that
		// does, and there the label goes on the project itself. The
		// warning this replaced gave both halves to the creating run alone
		// and offered the flag for both states, which for the second refuses.
		r.warn(fmt.Sprintf("project %s was %s but not marked as managed (%v): gs://%s/%s holds the creation fact and the project does not carry the label %s=%s, and the read requires both, so nothing is skipped for it. What completes the mark is the owner's own command at their terminal, and which one depends on what the object records: `fugaro managed flag` replaces a creation fact that records no amount, writing the amount and the label in the same command, while a fact that already records one is replaced by no command of ours — for it the label goes on the project itself (gcloud projects update %s --update-labels %s=%s), the backfill docs/managed-projects/spec.md carries", created, made, err, bucket, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue, created, managed.ProjectLabelKey, managed.ProjectLabelValue))
	default:
		// Nothing of the fact is there, so the read answers "not managed"
		// for a project no half of it describes. The flag is still the way
		// out: it writes the object where none exists as readily as it
		// replaces the version-1 one (managed.writeFlag), on the owner's own
		// credentials at their terminal, and a later run of ours cannot —
		// this function returns above for every run that creates no project.
		r.warn(fmt.Sprintf("project %s was %s but not marked as managed (%v): gs://%s/%s was not written and the project carries no %s=%s label, and the read requires both, so nothing is skipped for it. No later run of ours writes either half — a run that creates no project records nothing — and the mark is completed by the owner's own command at their terminal: `fugaro managed flag` writes the creation fact and the label in the same command", created, made, err, bucket, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue))
	}

	// D77's state bucket, the other half of what a managed project needs
	// before an apply can run under the deployer: the state of the
	// agent-authored root lives in a bucket of its own, and the deployer's
	// read and write are bound there and the operators' read beside them
	// (internal/managed/statebucket.go: OperatorStateRole, without which the
	// apply's inventory read is denied for every operator). It
	// belongs here for the same reason the marker does: it is setup on the
	// operator's own credentials, by the run that creates the project, and no
	// other command in the tree writes it. "The creation" here is every
	// project this run creates — the step is not gated on anything, for the
	// reason the paragraph below gives for the mark. The region is the
	// installation's, so the managed state sits where
	// the rest of the project's storage does. Like the marker, this never changes
	// the outcome of the run — a project that is marked but has no state
	// bucket is the fail-closed direction (a managed apply finds nowhere to
	// keep its state and says so, rather than writing it somewhere else).
	//
	// It is not gated on the mark above, and a run whose label write failed
	// reaches it: this step is what an apply under the deployer needs, this
	// function is its one writer in the tree, and no later run gets here — a
	// run that creates no project returns before it. Skipping it because the
	// marks are half-written would take with it the one step nothing later can
	// take, on the very paths the warning above sends a person to, which end
	// in a managed apply.
	what := "was created"
	if marked {
		what = "was created and marked as Fugaro-managed"
	}
	if err := managedmode.EnsureManagedStateBucket(ctx, managedmode.InfraStore{Clients: e.c}, created, e.spec.Region, e.spec.Operators); err != nil {
		r.warn(fmt.Sprintf("project %s %s, but its managed state bucket was not set up (%v): a managed apply has nowhere to keep its state until an owner-run command sets it up", created, what, err))
		return
	}
	// The operators are named in the sentence as well as bound: the read the
	// binding exists for is theirs (the whole-project inventory, Task 4.5),
	// and a run that bound them silently would leave the operator who later
	// sees the fallback with nothing to trace it to.
	fmt.Fprintf(r.w, "set up the managed state bucket gs://%s and bound the deployer (%s) and the operators (%s) to it\n",
		managedmode.ManagedStateBucketName(created), managedmode.DeployerStateRole, managedmode.OperatorStateRole)
}

// terraform prepares the workdir dir for root and a terraform that runs
// there, with the allowlisted environment.
func (r *initRun) terraform(bin, dir, root string) (*infra.Workdir, *tf.TF, error) {
	wd, err := infra.PrepareWorkdir(dir, root)
	if err != nil {
		return nil, nil, userErr("the Terraform workdir: %v", err)
	}
	return r.terraformAt(bin, wd)
}

// repoRootTerraform opens the workdir of a repository's own Terraform root —
// the root ground-rules UO6 deleted from this binary — and a terraform that
// runs there.
//
// The tree is not rebuilt: it is the copy the release behind left in the
// workdir (infra.ReuseWorkdir), which is exactly the configuration that
// repository's state was applied with. Two paths still reach it, both of them
// about a root that release applied: the retirement of that root
// (retireSharedRoot), and --forget of a repository no profile admits
// (forgetRepo). Nothing else touches a repository root any more, and a run
// with nothing to retire or forget never opens one.
//
// A workdir that holds no tree is a machine that never ran that release for
// this repository. The retirement no longer stops there: it retires the root
// from the state alone, through a root of this release's own
// (repoDestroyTerraform, #5124). --forget has no such second reader -- a
// rollback this machine cannot make stops and names the object to remove by
// hand (D3457).
func (r *initRun) repoRootTerraform(bin, dir string) (*infra.Workdir, *tf.TF, error) {
	wd, err := infra.ReuseWorkdir(dir, "repo")
	if err != nil {
		return nil, nil, userErr("the repository's own Terraform root: %w", err)
	}
	return r.terraformAt(bin, wd)
}

// repoDestroyTerraform is the second reader of a repository's own root: the
// destroy-only root this run prepares when the machine holds no copy of the tree
// the state was applied with (infra.PrepareRepoDestroyWorkdir, #5124), and a
// terraform that runs in it. It is written below the repository's workdir and
// never into gcp/roots/repo, so ReuseWorkdir's own copy — the one the release
// behind left — stays the only thing that seam opens.
func (r *initRun) repoDestroyTerraform(bin, dir string, spec infra.RepoSpec) (*infra.Workdir, *tf.TF, error) {
	wd, err := infra.PrepareRepoDestroyWorkdir(dir, spec.GCPProject, spec.Region)
	if err != nil {
		return nil, nil, userErr("the destroy-only root for the repository's own state: %v", err)
	}
	return r.terraformAt(bin, wd)
}

// terraformAt is a terraform that runs in the workdir wd, with the allowlisted
// environment.
func (r *initRun) terraformAt(bin string, wd *infra.Workdir) (*infra.Workdir, *tf.TF, error) {
	cache, err := infra.PluginCache(os.Getenv)
	if err != nil {
		return nil, nil, userErr("%v", err)
	}
	env, err := tf.Env(os.Environ(), wd.Dir, cache)
	if err != nil {
		return nil, nil, userErr("%v", err)
	}
	t, err := tf.New(bin, wd.Root, env)
	if err != nil {
		var ee *tf.ExitError
		if errors.As(err, &ee) {
			return nil, nil, remote(err)
		}
		return nil, nil, userErr("%v", err)
	}
	t.Out = r.progress()
	// Every Terraform command of a run that holds the project's update lease
	// is run under it (D3478): the guard refuses to start one the lease is
	// gone under — the command in hand finishes, and nothing new begins — and
	// the state-lock timeout is the lease's own, with a liveness line while
	// Terraform waits for a lock (UP1b). A run without the lease is every
	// other command: the guard is nil, the timeout stays the default 60s, and
	// no line is printed.
	t.Guard = r.leaseHeld
	if r.lease != nil {
		t.LockTimeout = updateLeaseStateLockTimeout
		t.LockWait = func(line string) { fmt.Fprintln(r.notes(), line) }
	}
	return wd, t, nil
}

// gcpOptions are the Google API options of lc's project and endpoints.
func gcpOptions(lc *localcfg.Config) gcp.Options {
	return gcp.Options{GCPProject: lc.GCPProject, Region: lc.Region, Endpoints: gcp.Endpoints{
		Run: lc.Endpoints.Run, Logging: lc.Endpoints.Logging, SecretManager: lc.Endpoints.SecretManager, CloudBuild: lc.Endpoints.CloudBuild,
		NoAuth: lc.Endpoints.NoAuth}}
}

// quotaOptions are gcpOptions with quota as the project the calls are
// billed to.
func quotaOptions(lc *localcfg.Config, quota string) gcp.Options {
	o := gcpOptions(lc)
	o.GCPProject = quota
	return o
}

func newInitClients(ctx context.Context, lc *localcfg.Config) (*infra.Clients, error) {
	return newInitClientsFor(ctx, lc, lc.GCPProject)
}

// newInitClientsFor is newInitClients with quota as the quota project of
// the calls.
func newInitClientsFor(ctx context.Context, lc *localcfg.Config, quota string) (*infra.Clients, error) {
	c, err := infra.NewClients(ctx, quotaOptions(lc, quota),
		infra.Endpoints{IAM: lc.Endpoints.IAM, ArtifactRegistry: lc.Endpoints.ArtifactRegistry,
			Storage: lc.Endpoints.Storage, ResourceManager: lc.Endpoints.ResourceManager, Scheduler: lc.Endpoints.CloudScheduler,
			ServiceUsage: lc.Endpoints.ServiceUsage, Billing: lc.Endpoints.CloudBilling, FirebaseDatabase: lc.Endpoints.FirebaseDatabase, APIKeys: lc.Endpoints.APIKeys})
	if err != nil {
		return nil, remote(err)
	}
	return c, nil
}

// setProject records lc's project: its GCP ID for the Google calls, its
// name for the account and the confirmations.
func (r *initRun) setProject(lc *localcfg.Config) {
	r.pullAgentView(lc)
	r.lc = lc
	r.gcpProject, r.projectName, r.region = lc.GCPProject, lc.Name, lc.Region
	r.res.Project, r.res.GCPProject = lc.Name, lc.GCPProject
}

// loadInitConfig selects the project config (localcfg.Select, as the
// converge does: a missing one is to be created) with --gcp-project, --region and
// --runs-bucket applied; without one, it starts a new one,
// projects/<name>.yaml, from --name (else the name that selected it, such
// as the checkout's project:), --gcp-project and --region. A --name that
// is not an existing project's name (even beside one config) is such a first
// run; the selected config's own name is accepted, and a selector that already
// named another project (checkout, --config) refuses a different --name. old is the file's content (nil when there is
// none).
func loadInitConfig(ctx context.Context, o *initOptions) (lc *localcfg.Config, path string, old []byte, err error) {
	co, err := checkoutProject(ctx, "")
	if err != nil {
		return nil, "", nil, err
	}
	if co != nil {
		// The hint, read here where the selection already read this checkout
		// and not by a stage (R10).
		if oi, ok := readOrigin(ctx, co.Root); ok {
			o.repoHint = oi.Repo
		}
	}
	sel, lc, err := selectNamed(o.cloud, co, true, o.name)
	if err != nil {
		return nil, "", nil, err
	}
	if err := refuseSharedWrite(sel); err != nil {
		return nil, "", nil, err
	}
	if lc != nil {
		// A config to be created is announced once it exists, below. The
		// installation's own region is read before the announcement, which
		// applies the typed one: it is what the typed one is refused against.
		own := lc.Region
		if err := announce(o.cloud, sel, lc); err != nil {
			return nil, "", nil, err
		}
		if err := refuseAnotherRegion(o, own); err != nil {
			return nil, "", nil, err
		}
	}
	name := sel.Name
	if o.name != "" && name != "" && o.name != name {
		switch sel.From {
		case "checkout":
			return nil, "", nil, userErr("this checkout belongs to project %s; --name says %s", name, o.name)
		}
		return nil, "", nil, userErr("%s selects project %s; --name says %s (renaming a project isn't supported)", sel.From, name, o.name)
	}
	created := false // this run starts the config, so its region is not written anywhere yet
	if lc != nil {
		path = sel.Path
		if old, err = localcfg.ReadConfigFile(path); err != nil {
			return nil, "", nil, userErr("reading the project config: %v", err)
		}
	} else {
		name = cmp.Or(name, o.name)
		if name == "" && o.configOnly {
			// --config-only takes the name from the installation's
			// outputs (nameFromOutputs), so the config starts without one.
			if o.cloud.gcpProject == "" || o.cloud.region == "" {
				return nil, "", nil, userErr("there is no project config yet: pass --gcp-project and --region (the project's name comes from the installation), or --name")
			}
			lc, err = newProjectConfig("pending", o.cloud.gcpProject, o.cloud.region)
			if err != nil {
				return nil, "", nil, userErr("--gcp-project/--region: %v", err)
			}
			lc.Name = ""
			if o.runsBucket != "" {
				lc.RunsBucket = o.runsBucket
			}
			return lc, "", nil, checkNewRegion(ctx, o, lc)
		}
		created = true
		switch {
		case name == "":
			return nil, "", nil, userErr("there is no project config yet: pass --name <name> (the project's name), --gcp-project and --region to create one")
		case !config.ProjectNameRE.MatchString(name):
			return nil, "", nil, userErr("--name %q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", name)
		case o.cloud.gcpProject == "" || o.cloud.region == "":
			return nil, "", nil, userErr("there is no project config for %s yet: pass --gcp-project and --region to create one", name)
		}
		if path = sel.Path; path == "" {
			if path, err = localcfg.ProjectPath(os.Getenv, name); err != nil {
				return nil, "", nil, userErr("%v", err)
			}
		}
		lc, err = newProjectConfig(name, o.cloud.gcpProject, o.cloud.region)
		if err != nil {
			return nil, "", nil, userErr("--name/--gcp-project/--region: %v", err)
		}
		if err := announce(o.cloud, sel, lc); err != nil {
			return nil, "", nil, err
		}
	}
	if o.runsBucket != "" {
		lc.RunsBucket = o.runsBucket
		if lc.Bucket != "" && lc.Bucket != "gs://"+o.runsBucket {
			return nil, "", nil, userErr("--runs-bucket %s is not the local config's bucket_url %s", o.runsBucket, lc.Bucket)
		}
	}
	if created {
		// After --runs-bucket, which says which bucket this installation's is.
		if err := checkNewRegion(ctx, o, lc); err != nil {
			return nil, "", nil, err
		}
	}
	return lc, path, old, nil
}

// newProjectConfig is the first project config of a name: built as a
// value, so nothing a flag holds can become YAML syntax, and then run
// through the same parse and validation as a file.
func newProjectConfig(name, gcpProject, region string) (*localcfg.Config, error) {
	data, err := (&localcfg.Config{
		Version: 1, Name: name, GCPProject: gcpProject, Region: region, RunsBucket: "fugaro-runs-" + gcpProject,
	}).Marshal()
	if err != nil {
		return nil, err
	}
	return localcfg.Parse(data)
}

// installOptions is the installation's spec from the local config and the
// flags. Discovery sets whether the legacy registry is adopted.
func installOptions(o *initOptions, lc *localcfg.Config) (infra.InstallationSpec, error) {
	opts := infra.InstallOptions{
		StateBucket:     o.stateBucket,
		AlertEmail:      o.alertEmail,
		RegistryCleanup: cmp.Or(o.registryCleanup, lc.Terraform.RegistryCleanup),
		NoLogIsolation:  o.noLogIsolation || lc.Terraform.NoLogIsolation,
		// The node the run read, when it read one (settlePublishedCatalog):
		// the profile jobs are composed from the effective catalog, so the job
		// set this spec declares is the one the launcher places runs on (F13).
		PublishedPolicy: o.publishedPolicy,
		// A route the node keeps may be the last one that reaches Vertex.
		EnableVertex: o.vertexUnknown || infra.ChainsNameVertex(withKeptRoutes(lc, o.publishedPolicy)) ||
			len(lc.ModelRouting) == 0 && publishedPolicyNamesVertex(o.publishedPolicy),
	}
	if o.operatorsChanged {
		opts.Launchers = append([]string{}, o.operators...)
	}
	if o.adminsChanged {
		opts.Operators = append([]string{}, o.admins...)
	}
	// The installation carries the history account (and, once it can, the
	// sweeper's job) from the first --firebase-project on, and a plain fugaro update
	// keeps them while the config records the Firebase project.
	opts.BudgetBackend = o.firebase != "" || lc.Terraform.BudgetBackend || (lc.Budget != nil && lc.Budget.FirebaseProject != "")
	// The coordinator is the owner's opt-in and nothing else's: this run's
	// --coordinator, or a local config that recorded an earlier one.
	opts.Coordinator = o.coordinator || lc.Terraform.Coordinator
	// The installation's budget block: the one place the run's figures become a
	// resource. A creating run has figures even where it was told none (T2a of
	// docs/managed-flag-ergonomics, D2212) — and it composes the block only
	// where it has an account to put the alert on, because a block with an
	// empty account is one the module's own validation refuses and one the
	// carry reads as an amount that must be completed. A run with no account
	// records the amount in the creation fact and says what adds the alert
	// (markCreated, D2216). Every other run is unchanged: the flags' own
	// figures, or none, and a --budget with no --billing-account is completed
	// from the installation's state (explicitBudgetAccount, R7).
	switch {
	case !o.createProject:
		if o.budget > 0 {
			opts.Budget = &infra.Budget{BillingAccount: o.billingAccount, Amount: o.budget, CurrencyCode: o.budgetCurrency}
		}
	case o.creationBudgetAccount() != "":
		amount, currency := o.budgetFigures()
		opts.Budget = &infra.Budget{BillingAccount: o.creationBudgetAccount(), Amount: amount, CurrencyCode: currency}
	}
	opts.ReportsPaused, opts.CatalogCheckPaused = jobsPaused(lc)
	spec, err := infra.Installation(lc, opts)
	if err != nil {
		return infra.InstallationSpec{}, initErr(err)
	}
	if o.createProject {
		// The gate is the run's creation of this installation's project, and
		// not --create-project's spelling of it: settleCreation sets the same
		// field on every first run of `setup`, whose creation no flag names,
		// and every project a creating run makes Fugaro's is managed
		// (markCreated records the fact and the label whichever flags were
		// passed, T2a) — so the run that creates without saying so is held to
		// the managed project's one rule about the state bucket exactly as one
		// that passes the flag is. The check reads the RESOLVED name:
		// --state-bucket and the project config are both inputs to it
		// (infra.Installation's firstOf), so it is here rather than on the
		// flag alone.
		if err := checkManagedStateBucket(spec); err != nil {
			return infra.InstallationSpec{}, err
		}
	}
	return spec, nil
}

// jobsPaused is the project layer's jobs: block (R13) as the installation's
// options take it: whether each of the project's two scheduled jobs is stopped.
// A file this run can read gives both values — the ones the layer states, and
// each job's own default where it states nothing (config.Jobs, D3444: the
// reports job stopped, the catalog check running) — and a file it cannot read
// gives none at all, which infra.InstallOptions reads as those same defaults.
//
// It reads the LOCAL layer file — the one the owner edits and the run's layer
// stage publishes — because the installation stage runs before that stage and
// this is the only copy readable without the runs bucket. Having no value along
// every other way — no file, a file this CLI does not read (a symlink, an
// oversized one), a file that does not parse — is the defaults, not an answer
// of its own. Those defaults are never applied for a file that cannot be read or
// is invalid: installationPlanInputs refuses it, and an update does before that.
//
// The installation's own apply does not stop at that silence: where this run's
// layer stage will not leave the local file's bytes in place — the file is not
// there and is seeded from the published object, or it is stale and is
// re-seeded from it (D854) — the published object is the project's answer, and
// publishedJobsPaused takes it, because that stage runs after this one.
func jobsPaused(lc *localcfg.Config) (*bool, *bool) {
	_, _, l, err := localLayer(lc)
	if err != nil || l == nil {
		return nil, nil
	}
	reports, catalog := l.ReportsPaused(), l.CatalogCheckPaused()
	return &reports, &catalog
}

// publishedJobsPaused completes the installation's jobs: state from the
// published project layer, for the runs whose layer stage does not leave the
// local file's own bytes in place: the stage seeds a file that is not there
// FROM that object, and re-seeds one the object has moved past (D854's stale
// state), and it runs after the installation stage. Without this, a `fugaro
// update` on either machine would apply the defaults of a file that is not the
// project's answer and run or stop a schedule the published layer answers
// otherwise, until the next update.
//
// Which of the two files this run leaves in place is the layer stage's own
// decision, so it is the stage's own reading that answers it here (layerPlanFor)
// rather than a second rule that could drift from it. Every other state — the
// file is published as it stands, or it already is the published layer —
// settles the question by itself, whatever it says: silence in the file the
// stage publishes is each job's own default, and nothing the published object
// says may overrule it. A spec that carries neither of the scheduled jobs
// leaves the spec exactly as installOptions built it. A document this CLI does
// not read is refused rather than read as silence, and so is a bucket that
// cannot be read unless this machine's own file answers instead: the defaults
// would run or stop a schedule nobody can read.
//
// Both jobs are corrected together, and the read is one: jobs.catalog_check and
// jobs.reports are two keys of one object, so a run that has to ask the bucket
// asks it once and takes both answers from the same document.
func (r *initRun) publishedJobsPaused(ctx context.Context, lc *localcfg.Config, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	if spec.CatalogCheck == nil && spec.Reports == nil {
		return spec, nil
	}
	// No rigor answer is passed: what this reads is the PUBLISHED layer's own
	// catalog check, and the wizard's answer is a mode this run is about to
	// write into the local file, which no published object carries (task W).
	p, err := layerPlanFor(withConfigPin(ctx, r.pin), lc, "")
	if err != nil {
		// The layer stage refuses this file at its own turn — the object and the
		// file differ with no recorded generation to tell them apart — and it
		// runs AFTER this one, so nothing of this run leaves the file's bytes in
		// place and the published object is the project's answer. A first
		// install on a machine with no local config reaches this stage with a
		// leftover file (the head lets the difference through, its remedy being
		// a command that cannot run without a project), and without this the
		// leftover file's schedules would be planned over the project's own.
		if p == nil || !p.pubExists {
			return spec, nil
		}
		return schedulesFromDoc(spec, p.published, lc)
	}
	if p.unread != nil && (!p.exists || isLayerShell(lc, p.local)) {
		// The driver's preamble would push the cause past the cut.
		cause := oneLineCLI(p.unread.Error())
		if _, after, ok := strings.Cut(cause, "): "); ok {
			cause = after
		}
		return spec, userErr("no local repo settings and the published ones were not read (%s): fix that, then rerun", clipped(cause, 50))
	}
	if p.skip != "" {
		return spec, nil
	}
	doc := p.published
	switch {
	case p.stale != nil || p.seed:
	case p.publish && p.pubExists && mergedLayerPending(p):
		doc = mergedLayerForJobs(ctx, lc, p)
	case p.exists:
		// The file as it stands now: this run may have renamed it, or merged the
		// published layer into it, after installOptions read it.
		doc = p.local
	default:
		return spec, nil
	}
	return schedulesFromDoc(spec, doc, lc)
}

// schedulesFromDoc applies a layer document's jobs: block to the spec, and
// refuses where the document that answers the schedules is one this CLI cannot
// read: its defaults would start or stop a schedule the project set otherwise.
// A document that is this machine's own file never refuses here — the local
// file is read and judged already (localLayer), so only the published object or
// a merge that fell back to it reaches this check.
func schedulesFromDoc(spec infra.InstallationSpec, doc []byte, lc *localcfg.Config) (infra.InstallationSpec, error) {
	// The next update removes a retired key, so it must not refuse this one.
	doc, _, _ = retiredKeysRemoved(doc, config.InProject)
	if _, ps := config.ParseProjectRepos(doc, config.ReposAnchor{Project: lc.Name, GCPProject: lc.GCPProject}); len(ps) > 0 {
		return spec, publishedLayerRefusal(doc, lc)
	}
	return jobsPausedFromDoc(spec, doc, lc), nil
}

// jobsPausedFromDoc sets the spec's two schedules from a project layer
// document, and returns the spec unchanged where that document does not read.
func jobsPausedFromDoc(spec infra.InstallationSpec, doc []byte, lc *localcfg.Config) infra.InstallationSpec {
	// Not projectLayerProblems: a secret this machine has no entry for says
	// nothing about the schedules.
	l, ps := config.ParseProjectRepos(doc, config.ReposAnchor{Project: lc.Name, GCPProject: lc.GCPProject})
	if len(ps) > 0 || l == nil {
		return spec
	}
	if spec.CatalogCheck != nil {
		spec.CatalogCheck.Paused = l.CatalogCheckPaused()
	}
	if spec.Reports != nil {
		spec.Reports.Paused = l.ReportsPaused()
	}
	return spec
}

// mergedLayerPending: the layer stage will merge this file with the object
// (D4091), because the generation the file was written from is behind.
func mergedLayerPending(p *layerPlan) bool {
	rec, err := strconv.ParseInt(p.recorded, 10, 64)
	return err == nil && p.gen != 0 && rec != p.gen && !bytes.Equal(p.local, p.published)
}

// mergedLayerForJobs is the layer the stage's three-way merge will publish, so
// a key this file did not change takes the published value. Where the base or
// the merge cannot be had, the keys conflict or the merged layer is invalid,
// the published layer answers: a stopped schedule must not run. The stage then
// refuses, or publishes this file's value under apply --ours, which the
// installation stage, running before it, cannot know.
func mergedLayerForJobs(ctx context.Context, lc *localcfg.Config, p *layerPlan) []byte {
	base, err := strconv.ParseInt(p.recorded, 10, 64)
	if err != nil {
		return p.published
	}
	b, err := openRecordBucket(ctx, p.url)
	if err != nil {
		return p.published
	}
	defer b.Close()
	rctx, cancel := context.WithTimeout(ctx, layerBucketTimeout)
	defer cancel()
	old, err := readBaseGeneration(rctx, b, config.ReposKey, base)
	if err != nil {
		return p.published
	}
	res, err := configmerge.Merge3(old, p.local, currentRepos(p.published))
	if err != nil || len(res.Conflicts) > 0 {
		return p.published
	}
	if _, ps := projectLayerProblems(res.Merged, lc); len(ps) > 0 {
		return p.published
	}
	return res.Merged
}

// checkManagedStateBucket refuses a managed creation whose installation state
// would live anywhere but gs://fugaro-tfstate-<gcp-project>.
//
// Why a managed creation may not choose its state bucket (Task 4.5, design
// D59): the managed apply reads what the installation's own Terraform accounts
// for out of that bucket BY ITS DERIVED NAME — managedAccounted lists
// fugaro-tfstate-<gcp_project> and D77's fugaro-managed-tfstate-<gcp_project>,
// and neither is taken from a flag or from the project's config, because a
// bucket a caller could name is a bucket this program would believe instead of
// the project's own. The whole-project inventory compares that read against
// what the project holds, and a state it cannot read is CauseStateUnread: every
// managed apply of the project would fall back to the typed confirmation it
// was created to be free of, and an agent's run would stop there rather than
// apply. So a managed project whose state sits in a bucket the read does not
// name is a project whose managed case never happens, and the run that would
// create one is refused here, before anything is created, rather than left to
// be discovered by an apply that always asks.
//
// The refusal covers both spellings of the same decision — --state-bucket on
// the command line and terraform.state_bucket in the project's config — because
// it reads the resolved spec, which is the value the creation would actually
// use, and it says so: the fix is where the value comes from, and not "create
// the project unmanaged instead" — there is no such creation to take, since
// every project a run creates is managed now (D2214) — nor "flag it managed
// later": the flag refuses a project whose config records another bucket for
// this same reason (managedFlag's own check), so a run sent that way would
// arrive at the same refusal one command later, with a project created in the
// meantime. It is the rule the neighbouring managed paths keep: `fugaro managed
// flag` refuses a project whose runs bucket or whose state bucket is not the
// derived name, and `fugaro restore` refuses to restore into a state bucket
// that is not this project's own.
func checkManagedStateBucket(spec infra.InstallationSpec) error {
	want := managedmode.InstallationsStateBucket(spec.Project)
	if spec.StateBucket == want {
		return nil
	}
	return userErr("a managed project's Terraform state must live in gs://%s, and this creation would put it in gs://%s: the managed apply reads the installation's state out of that bucket by its derived name — the name is a function of the GCP project and is never taken from a flag or from the project's config — so state kept anywhere else reads as state that could not be read at all, and every managed apply of %s would fall back to the typed confirmation the project was created to be free of. Fix it where the value comes from: drop --state-bucket, and terraform.state_bucket from the project config, which is what a creation that passes no flag resolves (fugaro managed flag refuses a project whose config records another bucket, for the same reason)",
		want, spec.StateBucket, spec.FugaroProject)
}

// resourceManager makes sure the project's number can be read, which
// discovery and the state bucket check need before any apply. When the
// Cloud Resource Manager API is disabled (a fresh project: Terraform would
// enable it only in the apply), it offers to enable it through Service
// Usage, after its own confirmation (typed, under --plan-only: never --yes). Without a
// terminal and without --yes it refuses with the gcloud command that does
// it. Once enabled, it rereads the number until the enable propagates.
func (r *initRun) resourceManager(ctx context.Context, c *infra.Clients) error {
	_, err := infra.ProjectNumber(ctx, c, r.gcpProject)
	var sd *infra.ServiceDisabledError
	if !errors.As(err, &sd) {
		return initErr(err)
	}
	command := "gcloud services enable " + infra.ServiceResourceManager + " --project " + quoteWord(r.gcpProject)
	ok, err := r.askOrdinary("enables the Cloud Resource Manager API ("+infra.ServiceResourceManager+"), which is disabled: "+r.o.doorProgram()+" reads the project's number through it before Terraform enables it (free, and nothing fugaro does disables it again)", "")
	if err != nil {
		return err
	}
	if !ok {
		return userErr("%s; enable the Cloud Resource Manager API yourself with %s and rerun; "+r.o.doorProgram()+" needs it to read the project's number. Nothing was enabled or applied",
			r.unconfirmedWhy(), command)
	}
	stderr := r.cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "enabling %s in %s...\n", infra.ServiceResourceManager, r.gcpProject)
	if err := infra.EnableService(ctx, c, r.gcpProject, infra.ServiceResourceManager); err != nil {
		return remote(fmt.Errorf("%w; enable it with %s and rerun", err, command))
	}
	r.res.Enabled = append(r.res.Enabled, infra.ServiceResourceManager)
	fmt.Fprintf(r.w, "enabled %s in %s\n", infra.ServiceResourceManager, r.gcpProject)
	for i := 0; ; i++ {
		_, err := infra.ProjectNumber(ctx, c, r.gcpProject)
		if !errors.As(err, &sd) {
			return initErr(err)
		}
		if i == len(infra.PropagationRetries) {
			break
		}
		wait := infra.PropagationRetries[i]
		fmt.Fprintf(stderr, "waiting for the Cloud Resource Manager API to answer while the enable propagates (%d of %d, next try in %s)\n", i+1, len(infra.PropagationRetries), wait)
		select {
		case <-ctx.Done():
			return remote(ctx.Err())
		case <-time.After(wait):
		}
	}
	return remote(fmt.Errorf("%s was enabled in %s but still answers SERVICE_DISABLED: the enable is still propagating; rerun "+r.o.doorProgram()+" in a few minutes", infra.ServiceResourceManager, r.gcpProject))
}

// guard is tf.Guard at init's call sites, plus the two things a plan needs
// beside the class rule: the removals this step makes on purpose, and the jobs
// an execution is in flight on.
//
// own are the removals the calling step makes and admits: the addresses the
// installation or repository root no longer declares and this run retires, the
// launcher grants the hardening deletes and the upgrade re-creates, the
// launcher-does-not-mint switch's own rows, and the log isolation's deletes for
// --forget. Every one of them is a change the SAME step writes again or a
// removal the command is the whole of, so they are not approvals of a class the
// guard refuses — they are taken out of the plan the class rule reads
// (tf.WithoutRemovals) and nothing else is. No flag reaches them any more:
// --allow-delete is gone (D3431), and a plan's removals are judged by what they
// delete (D3430). The lists themselves retire with the delete list (DG1b,
// DG1c).
//
// What it approves and refuses is therefore the class of every other removal,
// in every project, managed or not. Only the TEXT of a refusal turns on the
// project, and the project is read only once the plan is refused
// (managedProject): in a managed project the refusal ends with
// initManagedDeleteAdvice, which names no flag and sends the reader to the
// owner, and outside one it is Guard's own sentence and DeleteHints' lines —
// neither of which names a flag that admits the removal, because none does.
// When whether the project is managed cannot be read, the refusal is neither
// mode's advice: it says the read failed and names no way past it.
//
// The standalone --repo door at a real terminal prints the block above
// (guardRefusalBlock) in place of all of this, and holds every rule stated
// here (the owner's feedback of 2026-11-24, and the brief for it).
//
// A plan that removes a job, or the account a job runs as, while an execution
// is in flight on that job is neither admitted nor refused: it is DEFERRED
// (D3450). Nothing of that root is applied, the one line guard answers with
// says which job the run is executing on, and the next update removes it once
// that run has finished — the same answer whole-root retirement gives the same
// fact (F38). The fact is read here, from the cloud and never from a plan: a
// plan cannot know what is running.
func (r *initRun) guard(ctx context.Context, c *infra.Clients, plan *tf.Plan, own []string) error {
	judged := tf.WithoutRemovals(plan, own)
	facts, err := r.removalFacts(ctx, c, judged)
	if err != nil {
		// The reads answer whether a removal is recorded (D3454) or DEFERRED
		// (D3450), so a plan a project-job delete already refuses is refused without
		// it: the refusal is a definite answer about this plan, and a read that
		// failed is not.
		if refuse := infra.RefuseProjectJobDeletes(plan); refuse != nil {
			return userErr("%v", refuse)
		}
		return err
	}
	// The deferral comes before RefuseProjectJobDeletes: a project job an
	// execution is still running on is DEFERRED, not refused — the same answer
	// the repository root's own job gets (tf.Deferred), because what the
	// refusal is about is a plan this run did not retire, and a run this
	// program may not take off its job is what D3450 leaves for a later update.
	if deferred := tf.Deferred(judged, facts); len(deferred) > 0 {
		// One line, and the root's apply is left for the update that runs once
		// the execution has finished. The job is named rather than the address,
		// because the job is what the reader has to wait for.
		r.rootDeferred = true
		r.rootDeferredLine = r.nothingApplied() + ": " + tf.InFlightReason(facts.InFlight[0])
		return errRootDeferred
	}
	if err := infra.RefuseProjectJobDeletes(plan); err != nil {
		return userErr("%v", err)
	}
	if err := tf.Guard(judged, facts); err != nil {
		return r.guardRefusal(ctx, c, judged, facts, err)
	}
	return nil
}

// errRootDeferred is initRun.guard's answer for the plan D3450 defers: this
// root's apply is skipped and left for a later update, and the run goes on to
// the roots that are not held. It is an error rather than a value so that a
// caller which does not handle it fails the run instead of applying a root the
// guard left for later, which is the fail-closed direction.
var errRootDeferred = errors.New("this root was not applied: a run is executing on a job it removes")

// guardDeferred reports whether err is that deferral, and hands back the one
// line the step reports as the reason it changed nothing.
func (r *initRun) guardDeferred(err error) (string, bool) {
	if !errors.Is(err, errRootDeferred) {
		return "", false
	}
	return r.rootDeferredLine, true
}

// fenced reports whether plan is one an accounts command leaves to `fugaro
// update`: it removes something of the installation root, a replace included, and
// no allow-list exempts it (D5030, D5032). The root is then deferred like the
// guard's own deferral, with this line as its reason.
func (r *initRun) fenced(plan *tf.Plan) bool {
	n := infra.CountPlan(plan).Deletes
	if n == 0 || !r.o.leavesRemovals() {
		return false
	}
	r.rootDeferred, r.fenceHeld = true, true
	r.rootDeferredLine = fmt.Sprintf("%s: the plan removes %d %s; run `fugaro update`", r.nothingApplied(), n, plural(n, "resource", "resources"))
	if r.rootApplied {
		r.rootDeferredLine = fmt.Sprintf("applied, except %d %s; run `fugaro update`", n, plural(n, "removal", "removals"))
	}
	return true
}

// deferredLine is the one line such a root reports to the step, "" for every
// other root. The engines' own deferral handlers return no line of their own,
// so this is where the step reads it: the retirement paths set the same flag
// for a hold they print as a note themselves, and carry no line here.
func (r *initRun) deferredLine() string {
	if !r.rootDeferred {
		return ""
	}
	return r.rootDeferredLine
}

// removalFacts reads the two facts about a removal no plan carries: the people
// whose removal is recorded (D3454, removedPeople), and (D3450) whether an
// execution is running on a job the plan removes, or on an account a job the
// plan removes runs as. Each is read once per plan, and only when the
// plan removes a person's grant, or a job — every other plan is judged by the
// class alone and makes no cloud call.
//
// A job's own service account is read off the plan rather than asked for: a job
// that runs as an account the plan removes carries that account in its own
// view, and a plan that removes an account without the job that runs as it is
// one terraform refuses on its own. The account half is therefore the same read
// as the job half, answered for the account by the job beside it.
//
// Whether the read answers fails closed (a read that could not be made defers
// the root, exactly as a run in flight does): deleting a job kills the run
// executing on it, and that is a person's work.
func (r *initRun) removalFacts(ctx context.Context, c *infra.Clients, plan *tf.Plan) (tf.RemovalFacts, error) {
	people, err := r.removedPeople(ctx, plan)
	if err != nil {
		return tf.RemovalFacts{}, err
	}
	facts := tf.RemovalFacts{People: people}
	for _, j := range planJobRemovals(plan) {
		busy, answered, warning := infra.JobInFlight(ctx, c, r.gcpProject, r.region, j.name)
		if !answered {
			return tf.RemovalFacts{}, remote(fmt.Errorf("whether an execution is running on job %s could not be read: %s; %s", safetext.Field(j.name), warning, r.nothingApplied()))
		}
		if busy {
			facts.InFlight = append(facts.InFlight, tf.InFlightJob{Name: j.name, Account: j.account})
		}
	}
	return facts, nil
}

// planJob holds the name of a Cloud Run job a plan removes and the service
// account ID it runs as ("" when the plan does not carry one).
type planJob struct {
	name    string
	account string
}

// planJobRemovals is the jobs a plan removes, by the name their own view
// carries: a delete, or a replace in either order, of a
// google_cloud_run_v2_job. A plan that removes the service account a job runs
// as without removing the job names the account and no job, and it is the
// job's own removal that says what that account is (the module writes the job's
// account from the account's ID), so the account is read off the job beside it
// and never guessed from the two names.
func planJobRemovals(p *tf.Plan) []planJob {
	if p == nil {
		return nil
	}
	var out []planJob
	for _, rc := range p.ResourceChanges {
		if rc.Type != "google_cloud_run_v2_job" || !slices.Contains(rc.Change.Actions, "delete") {
			continue
		}
		name := stringAttr(rc.Change.Before, "name")
		if name == "" {
			continue
		}
		out = append(out, planJob{name: name, account: jobAccountOf(rc.Change.Before)})
	}
	return out
}

// jobAccountOf is the service account ID a Cloud Run job's own view says it
// runs as, read out of the nested template terraform reports it in: "" when the
// view carries none, which leaves the account half of D3450 to the job.
func jobAccountOf(view map[string]any) string {
	tmpls, ok := view["template"].([]any)
	if !ok || len(tmpls) == 0 {
		return ""
	}
	outer, ok := tmpls[0].(map[string]any)
	if !ok {
		return ""
	}
	inner, ok := outer["template"].([]any)
	if !ok || len(inner) == 0 {
		return ""
	}
	body, ok := inner[0].(map[string]any)
	if !ok {
		return ""
	}
	email := stringAttr(body, "service_account")
	id, _, found := strings.Cut(email, "@")
	if !found {
		return ""
	}
	return id
}

// stringAttr is a string attribute of a plan's own view, "" when it carries
// none.
func stringAttr(view map[string]any, key string) string {
	s, _ := view[key].(string)
	return s
}

// guardRefusal is the refusal text of a step whose plan the class rule would
// not admit: the managed mode's sentence, the failed read's, or Guard's own
// (guardRefusalBlock) for the standalone --repo door at a real terminal.
func (r *initRun) guardRefusal(ctx context.Context, c *infra.Clients, plan *tf.Plan, facts tf.RemovalFacts, err error) error {
	isManaged, readErr := r.managedProject(ctx, c)
	one, _ := r.unrecordedRefusal(ctx, plan, facts)
	switch {
	case one != nil && (readErr != nil || isManaged || r.refusalIsShort()):
		return one
	case one != nil:
		err = one
	case readErr != nil:
		if r.refusalIsShort() {
			return userErr("%s", r.guardRefusalBlock(plan, facts, managedReadFailedTerminal, false))
		}
		return userErr("%s\nwhether %s is a managed project could not be read (%s), so this refusal names no way past it: say which address is refused to the person who owns the project",
			tf.Guard(plan, facts), safetext.Field(r.projectName), safetext.Field(readErr.Error()))
	case isManaged:
		if r.refusalIsShort() {
			return userErr("%s", r.guardRefusalBlock(plan, facts, managedDeleteAdviceTerminal, false))
		}
		// The managed sentence is written for a refusal about a removal — the
		// one a decision of the owner's is about. A plan this version cannot
		// read or an object moved here from another address is refused without
		// it (Task 3.2's fifth finding): no decision reaches those changes.
		if tf.RefusesAnIrreplaceableRemoval(plan, facts) {
			return userErr("%s. %s", tf.Guard(plan, facts), initManagedDeleteAdvice)
		}
		return userErr("%s", tf.Guard(plan, facts))
	}
	if r.refusalIsShort() {
		return userErr("%s", r.guardRefusalBlock(plan, facts, tf.GuardRefusalAdvice(plan, facts), true))
	}
	// Outside a managed project the refusal keeps the hints that name the flags
	// a run left out of the plan and would keep the resources with (an operator
	// list, the alert's address, the budget's trio) — never a flag that admits
	// the removal, because none does (D3431).
	msg := err.Error()
	for _, h := range infra.DeleteHints(plan, nil) {
		msg += "\nhint: " + h
	}
	return userErr("%s", msg)
}

// initManagedDeleteAdvice is the sentence a managed project's init refusal ends
// with when the plan deletes or replaces something an approval could admit. It
// names no flag and no agent marker (Task 3.2's negative test), and it does not
// point at the owner's delete list either: that list approves deletes in the
// project's agent-authored root only (D72/D74), never in fugaro's own roots,
// so naming it here would send the owner to write an approval that changes
// nothing.
const initManagedDeleteAdvice = "This is a managed project: deleting or replacing fugaro's own resources in it is its owner's decision, made by the owner and not by this session, so say which address is refused to the person who owns the project and stop"

// isManagedFact is managed.IsManaged; a variable only so a test can make the
// read fail in a way the fake APIs do not (an error that is neither a 403/404,
// which the read answers as not managed, nor a 5xx, which the client retries).
var isManagedFact = managed.IsManaged

// managedProject is whether the project this run installs into is managed: the
// creation fact of Task 0.2. Two things turn on it — which text a guard refusal
// ends with, and whether the installation gets the managed deployer's scoped
// roles (managedScope writes the module's managed_deployer_scoped from it) —
// and it is read for both the same way, once.
//
// It fails closed: an error reading the fact is returned, never read as "not
// managed", because not managed is the mode whose refusal ends at Guard's own
// sentence and the hints, and a session that could not read the fact would then
// read a text naming the flags a managed project's owner keeps to themselves.
// a run with no clients to read with is that error too. Only a managed answer
// is kept for the rest of the run (r.managed): a run that created this
// installation's project is managed from the moment its project stage created
// it, before the marker is written at the end of the converge (markCreated) and
// without reading it, and an answer of "not managed" or an error is read again
// by the next refusal rather than remembered.
func (r *initRun) managedProject(ctx context.Context, c *infra.Clients) (bool, error) {
	if r.managed {
		return true, nil
	}
	if c := r.creation(); c != "" && c == r.gcpProject {
		return true, nil
	}
	if c == nil {
		return false, errors.New("no Google client to read the creation fact with")
	}
	ok, _, err := isManagedFact(ctx, c.Storage, c.CRM, r.projectName, r.gcpProject)
	if err != nil {
		return false, err
	}
	if ok {
		r.managed = true
	}
	return ok, nil
}

// carriedBudget is the alert the installation already holds, for a run whose own
// flags and wizard answered no budget: the amount and the currency from the
// project's creation fact — the record a rewrite by `fugaro managed flag` moves,
// so a rewrite reaches the alert on the next update — and the billing account
// from the alert's own resource in the installation root's state, which is the
// one copy of it a machine that never ran the apply can read. Neither comes
// from the local work directory, which a new machine, a cleaned one or a
// console on another host does not have (F19, R7 of
// docs/managed-flag-ergonomics).
//
// A run that answered the budget itself carries nothing: its own figures stand,
// which is D2215's rule — a default never overwrites a recorded amount — seen
// from the other side. An installation whose creation fact records no amount,
// or whose state holds no alert, carries nothing either, and that is the answer
// for every installation that has neither.
//
// The account is read FIRST, and the amount only for an installation that has
// one. The alert's own resource in the state is the one record that says
// whether this installation holds an alert at all, and an installation that
// holds none has nothing to carry — so the creation fact, which is a read of
// the runs bucket and the one both the run's own gate and this carry consult,
// is not read for it. That is most runs: every unmanaged project, and every
// managed one whose alert was never applied.
//
// A read that fails is this run's warning and not its answer: the carry is what
// keeps the alert, and a run that cannot make it plans the alert's deletion,
// which the guard refuses by name with the flags that declare one — the loud
// direction, and the one that never plans a document that forgot the alert on a
// read this program could not make.
func (r *initRun) carriedBudget(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	if spec.Budget != nil {
		spec, err := r.explicitBudgetAccount(ctx, c, spec)
		if err != nil {
			return spec, err
		}
		return spec, r.accountCurrency(ctx, c, spec.Budget)
	}
	account, found, err := infra.InstallationBudgetAccount(ctx, c, spec.StateBucket)
	if err != nil {
		r.warn(fmt.Sprintf("the billing account of %s's budget alert could not be read from the installation's state, so this run carries no alert: %s", safetext.Field(spec.FugaroProject), safetext.Field(err.Error())))
		return spec, nil
	}
	if !found {
		return spec, nil
	}
	budget, ok, _, err := managed.ReadBudget(ctx, c.Storage, c.CRM, spec.FugaroProject, spec.Project)
	if err != nil {
		r.warn(fmt.Sprintf("the budget %s's creation fact records could not be read while this installation was being planned, so this run carries no alert: %s", safetext.Field(spec.FugaroProject), safetext.Field(err.Error())))
		return spec, nil
	}
	if !ok {
		if !r.o.createProject {
			return spec, nil
		}
		// A resumed first setup: the alert its failed apply made has no
		// creation fact yet, and dropping it would plan its delete.
		amount, currency, found, err := infra.InstallationBudgetFigures(ctx, c, spec.StateBucket)
		if err != nil || !found {
			if err != nil {
				r.warn(fmt.Sprintf("the budget alert's amount could not be read from the installation's state, so this run carries no alert: %s", safetext.Field(err.Error())))
			}
			return spec, nil
		}
		budget = managed.Budget{Amount: amount, Currency: currency}
	}
	spec.CarriedBudget = &infra.Budget{BillingAccount: account, Amount: budget.Amount, CurrencyCode: budget.Currency}
	r.budgetAccount = account
	return spec, nil
}

// accountCurrency puts the budget in its billing account's currency. It asks
// again here because the wizard's read is billed to the credentials' quota
// project, where the Cloud Billing API may be off; this one is the project's own.
func (r *initRun) accountCurrency(ctx context.Context, c *infra.Clients, b *infra.Budget) error {
	currency := r.currencies[b.BillingAccount]
	if currency == "" && c.Billing != nil {
		var err error
		if currency, err = billing.CurrencyOf(ctx, c.Billing, b.BillingAccount); err != nil {
			fmt.Fprintln(r.progress(), err)
			r.warn(fmt.Sprintf("billing account %s's currency could not be read; the budget uses %s (--budget-currency changes it)", b.BillingAccount, safetext.Field(b.CurrencyCode)))
			return nil
		}
		if r.currencies == nil {
			r.currencies = map[string]string{}
		}
		r.currencies[b.BillingAccount] = currency
	}
	if err := r.settleCurrency(b.BillingAccount, currency); err != nil {
		return err
	}
	_, b.CurrencyCode = r.o.budgetFigures()
	return nil
}

// explicitBudgetAccount completes a run's own budget: a --budget with no
// --billing-account takes the account the installation's state records for its
// alert (R7), so the owner changes the amount without knowing the account by
// heart. A whole trio reads nothing. Unlike the implicit carry, a failed read
// here stops the run: the figures were asked for and the run cannot declare
// them without the account, so there is no alert to fall back to keeping.
func (r *initRun) explicitBudgetAccount(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	if spec.Budget.BillingAccount != "" {
		r.budgetAccount = spec.Budget.BillingAccount
		return spec, nil
	}
	account, found, err := infra.InstallationBudgetAccount(ctx, c, spec.StateBucket)
	if err != nil {
		return spec, initErr(fmt.Errorf("the installation's state bucket gs://%s could not be read for the billing account of the budget: %s", safetext.Field(spec.StateBucket), safetext.Field(err.Error())))
	}
	if !found {
		return spec, userErr("--budget %d %s names no --billing-account, and the installation's state records no budget alert to take one from: pass --billing-account", spec.Budget.Amount, spec.Budget.CurrencyCode)
	}
	with := *spec.Budget
	with.BillingAccount = account
	spec.Budget = &with
	r.budgetAccount = account
	return spec, nil
}

// managedScope is whether the installation uses managed projects, decided from
// the project's own creation fact: the module's managed_deployer_scoped, which
// is what creates the managed deployer's seven scoped roles and their seven
// conditioned bindings. installRoot is the path that plans the installation
// root with it, and it writes the variable into the tfvars the plan is made
// from. (--forget reads it here too, but only to refuse: it never plans the
// installation root with the answer any more — an installation that holds the
// fence is refused whole by the door, before a plan exists and before the
// workdir is prepared, managedForgetRefusal — and this read, made there and not
// inside the rollback, is what answers for the fence a project's marks no
// longer admit to; the door's other read, of the installation's own tfvars, is
// installationFenceRecorded.)
//
// A failure is the run's own and not a refusal: there is no plan to refuse
// yet, and a run that cannot tell whether the variable belongs on or off plans
// nothing rather than guessing. (The guard's read-error refusal, which is this
// same fact read at the point where a plan exists to refuse, is elsewhere.) The
// text the read failed with is a bounded field: it is a service's words about
// an object in the operator's project, and the operator is who has to act on
// it.
func (r *initRun) managedScope(ctx context.Context, c *infra.Clients) (bool, error) {
	ok, err := r.managedProject(ctx, c)
	if err != nil {
		return false, initErr(fmt.Errorf("whether %s is a managed project could not be read while this installation was being planned: %s", safetext.Field(r.projectName), safetext.Field(err.Error())))
	}
	return ok, nil
}

// prepare writes the root's tfvars, imports and backend configuration.
//
// verifiers is the effective verifier list this run's document must carry
// (effectiveVerifiers), and it is a parameter rather than something read here
// because two of the three callers have no client to read the published node
// with: the rollback passes nil with asFound, so the block is carried exactly as found, and --print-vars passes the config's own answer.
func prepare(wd *infra.Workdir, spec infra.InstallationSpec, im infra.Imports, verifiers []string, asFound bool) (map[string]string, error) {
	now, err := wd.Vars()
	if err != nil {
		return nil, userErr("reading the installation's tfvars: %v", err)
	}
	vars, err := infra.InstallationVars(spec)
	if err != nil {
		return nil, err
	}
	// The keys this spec never carries are carried forward from BOTH documents
	// that can hold them, the older first:
	//
	//   - wd.PrevVars, the snapshot PrepareWorkdir took BEFORE it rebuilt
	//     the tree. It is all an ordinary run has: the tree is fresh, so
	//     no tfvars file is there yet. Never a read of wd.Root at this
	//     point — PrepareWorkdir has already deleted the file it names,
	//     and the read would answer "nothing to carry" for exactly the
	//     installation that opted in.
	//   - wd.Vars, the tfvars the workdir holds NOW. A LATER step of the
	//     same run reaches prepare again — the compute stage's read of the
	//     installation's outputs, on the same workdir — and the keys the
	//     run's own writers put into that document are not in the
	//     snapshot: the credentials service's block, which the
	//     installation stage's own ensureCredentialsService writes before
	//     this root is planned (init_stages.go), is the one that matters.
	//     Without it, the compute stage's first line would rebuild the
	//     document without the block and plan the service away — a plan
	//     the bundle container's prevent_destroy refuses, so the run would
	//     fail after the service had been deployed.
	documents := [][]byte{wd.PrevVars, now}
	// The switch that moves the minter grant is one of them: this spec carries
	// it only in the run that turns it off (LM14's own stage), so every later
	// run of this root would drop the key here, hand the module its default —
	// on — and plan the people's rows back on an installation whose credentials
	// service has already been proved to sign as the runs' signer. The guard
	// reads the same value out of the plan (infra.PeopleMinter), so the rows a
	// dropped key plans are ones nothing refuses either.
	if spec.PeopleMinter == nil {
		for _, prev := range documents {
			if vars, err = infra.CarriedPeopleMinter(vars, prev); err != nil {
				return nil, userErr("reading the installation's tfvars: %v", err)
			}
		}
	}
	if spec.CredentialsService == nil {
		// The credentials service's block is written by the installation
		// stage's own ensureCredentialsService (init_stages.go) and this spec never
		// carries it: the tfvars are rewritten from the spec on every run, so
		// an installation that has the service would lose the key here and plan
		// its removal — a plan the bundle container's prevent_destroy refuses,
		// so every ordinary run of fugaro update after the first would fail
		// instead of applying. The key is carried forward exactly as the
		// workdir had it, present or absent — except its verifier_accounts
		// member, which is the effective list of THIS run (CSR14): the member
		// is new, so an installation that has the block from before this
		// release carries one without it, and one ordinary `fugaro update` has
		// to leave that block naming the verifier account the same apply
		// creates — or `[]`, when the owner cleared the list.
		// asFound is the rollback's: it reads no cloud and has no effective list,
		// and a nil list here would delete the member, so the module's default
		// account would replace the owner's list at the live service in a plan
		// the rollback's own guard lets through.
		for _, prev := range documents {
			if asFound {
				vars, err = infra.CarriedCredentialsServiceAsFound(vars, prev)
			} else {
				vars, err = infra.CarriedCredentialsService(vars, prev, verifiers)
			}
			if err != nil {
				return nil, userErr("reading the installation's tfvars: %v", err)
			}
		}
	}
	// The secrets intake's block is the second key this spec never carries, and
	// it is written by the same run that wrote the service's (init_stages.go's
	// ensureCredentialsService, through carriedIntake and deployCredentialsService):
	// every run of init rewrites the root's tfvars from a spec that does not
	// hold it, so an installation that has the intake would lose the key here
	// and plan the whole service — its account, its two roles, its invoker
	// grants and its revision — away, with the URL it alone records. Carried
	// forward exactly as it was, present or absent, like the service's own
	// block and for the same HARD RULE reason: one missed `fugaro update` is an
	// installation whose dynamic secrets stop being written.
	for _, prev := range documents {
		if vars, err = infra.CarriedIntake(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// And the voice hop's, the third key this spec never carries, and the one
	// key of the three the run itself never writes: the block IS the hop's
	// opt-in (var.voice_service, off unless the installation turns it on), so
	// nothing here adds it and a document that has none stays without one. What
	// the carry does is keep an installation that WROTE one, and it is lost here
	// exactly as badly as the two above: the key plans the hop's service, its
	// account, its one role binding and its invoker grants away, and with them
	// the only process that enforces the project's voice policy. Carried forward
	// present or absent, like the intake's.
	for _, prev := range documents {
		if vars, err = infra.CarriedVoiceService(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// The mobile service's switch is carried as found, an explicit false
	// included, with the three keys beside it: installRoot settles them against
	// the state before each plan (infra.SettleMobileService).
	for _, prev := range documents {
		if vars, err = infra.CarriedMobileService(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// The other key this spec never carries, and for a sharper reason than the
	// opt-in above: it is the deployer's scope, which is what creates the seven
	// scoped roles and their seven conditioned bindings, and a document that
	// loses it plans all fourteen away. installRoot is the path that plans the
	// installation root with it, deciding it from the project's creation fact
	// (through managedScope), and there this carry is a no-op because the spec
	// it was handed already carries the answer; it is the paths that only
	// re-serialize the root — --config-only, the compute stage's read of the
	// installation's outputs, a new machine's config — that would otherwise write a document
	// that reads as an installation without the fence. --forget is not one of
	// those paths: an installation whose document carries the key never reaches
	// this carry, because the run's door refuses `update --forget` for it
	// before the workdir is prepared (installationFenceRecorded,
	// managedForgetRefusal), and a rollback that does reach here has a document
	// with no key in it to carry. So what this carry keeps is the fourteen of
	// every run that rewrites the root's settings and is allowed to run.
	for _, prev := range documents {
		if vars, err = infra.CarriedManagedDeployerScoped(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// And the resident orchestrator's block, the fifth key this spec never
	// carries: the account and the bindings of the mobile orchestrator design's
	// section 4.3, which are the whole of what that account may hold (mobile plan
	// task P5.1b). The key is written once, by the writer beside this reader
	// (`fugaro update`'s credentials-service stage,
	// update_orchestrator.go's ensureOrchestratorBlock), and the spec never carries it: what turns the
	// account on is the installation's own record that the block was written,
	// not a value this run's config holds. Without the carry the next `fugaro update` of an
	// installation that opted in hands
	// Terraform a document with no orchestrator block: the plan is the account's
	// and its bindings' removal, and the removal of a google_service_account is
	// data-bearing under D1551, so the run is refused and the installation stops
	// converging — the same shape as the four above, and the same one missed
	// update.
	//
	// Except where the never-list covers the installation: the service refuses
	// to start there, so a carried block fails every apply. Dropping it retires
	// the orchestrator (installRoot forgets the pairing key and admits the rest).
	if orchestratorNeverHere(spec.FugaroProject, spec.Project) == "" {
		for _, prev := range documents {
			if vars, err = infra.CarriedOrchestrator(vars, prev); err != nil {
				return nil, userErr("reading the installation's tfvars: %v", err)
			}
		}
	}
	// And the licence renewal job's block (K4.2), the last of the keys this spec
	// does not always carry. licenceJob writes it only while the coordinator's own
	// readiness holds, and it recomputes that on every run from the history
	// image's tag, the repositories the config records and the App ID it holds
	// (init_firebase.go's coordinatorJob) — so an installation that holds the
	// job and then loses one of the three writes a document without the key, and
	// the container the block names carries prevent_destroy. The carry keeps the
	// installation's record of the job across that rewrite, so the plan is never
	// written from a document that forgot a job the installation still holds;
	// what the module then plans in that state is its own condition's to say
	// (infra.CarriedLicence).
	for _, prev := range documents {
		if vars, err = infra.CarriedLicence(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// And the alert the installation already holds, the one carry whose figures
	// are not in a document at all: the amount and the currency come from the
	// project's creation fact and the billing account from the alert's own
	// resource in the root's state, so the carry reaches the installation from
	// any machine (R5, R7 of docs/managed-flag-ergonomics). The run reads them
	// before this call (carriedBudget) and hands them over in the spec; a
	// spec of its own — a run whose flags or wizard answered the budget — is
	// never touched, and neither is a run whose document already names one.
	if spec.CarriedBudget != nil {
		if vars, err = infra.CarriedBudget(vars, spec.CarriedBudget); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	if err := wd.WriteVars(vars); err != nil {
		return nil, userErr("writing the tfvars: %v", err)
	}
	if err := infra.WriteImports(wd.Root, im); err != nil {
		return nil, userErr("writing the imports: %v", err)
	}
	backend, err := wd.WriteBackend(spec.StateBucket, infra.StatePrefixInstallation)
	if err != nil {
		return nil, userErr("%v", err)
	}
	return backend, nil
}

// rootFingerprints is the store a run reads and writes root fingerprints with.
// A test replaces it for a stored fingerprint whose age the fake bucket cannot
// express: every object it holds was written now, and a fingerprint's age is
// the object's own server time (NU1).
var rootFingerprints = func(c *infra.Clients, bucket string) infra.FingerprintStore {
	return infra.NewFingerprintStore(c.Storage, bucket)
}

// terraformVersion is the terraform on PATH's own version, probed once per run.
// It is one of the inputs a fingerprint covers (NU1): a plan made by another
// binary is not the plan a stored fingerprint stands for.
func (r *initRun) terraformVersion() (string, error) {
	if r.tfVersion != "" {
		return r.tfVersion, nil
	}
	bin := r.tfBin
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("terraform"); err != nil {
			return "", userErr("%s needs terraform (>= 1.9, < 2) on PATH: %v", r.o.doorProgram(), err)
		}
	}
	ver, err := tf.ProbeVersion(bin)
	if err != nil {
		return "", userErr("%v", err)
	}
	r.tfVersion = ver
	return ver, nil
}

// rootFingerprint is the installation root's fingerprint as this run's own
// inputs stand in wd: the tfvars prepare has just written, the embedded tree of
// the root, this release and the terraform on PATH. Two machines holding the
// same of all four compute the same hash, and any one of them moving changes it
// (NU1's ComputeFingerprint).
func (r *initRun) rootFingerprint(wd *infra.Workdir, tfvars []byte) (infra.Fingerprint, error) {
	ver, err := r.terraformVersion()
	if err != nil {
		return infra.Fingerprint{}, err
	}
	dir := "gcp/roots/" + filepath.Base(wd.Root)
	hash, err := infra.ComputeFingerprint(infra.FingerprintInputs{
		Tree: terraform.FS, Dir: dir, Tfvars: tfvars,
		Release: Version, TerraformVersion: ver,
	})
	if err != nil {
		return infra.Fingerprint{}, fmt.Errorf("computing the fingerprint of %s: %w", dir, err)
	}
	return infra.Fingerprint{Root: infra.StatePrefixInstallation, Hash: hash}, nil
}

// rootUnchanged reports whether this run may skip the installation root's plan
// altogether: the stored fingerprint hashes to the same as this run's inputs,
// is under 24 hours old by the object's own server time, and names a state
// generation that has not moved since (NU1's store answers all three).
//
// It renders no plan and runs no init; the outputs the stored fingerprint was
// written with come back with it, which is what the steps after the plan read
// (F29). A read that failed or a store this run has no client for is not a
// match: planning a root that did not need it is cheap, skipping one that did
// is not.
//
// The tfvars digest is kept either way, so the NEXT plan of this same root in
// this same run can say which input moved (rootMovedInput).
func (r *initRun) rootUnchanged(ctx context.Context, c *infra.Clients, bucket string, wd *infra.Workdir) (infra.Fingerprint, bool) {
	vars, err := wd.Vars()
	if err != nil {
		return infra.Fingerprint{}, false
	}
	fp, err := r.rootFingerprint(wd, vars)
	if err != nil {
		return infra.Fingerprint{}, false
	}
	// Read before the record moves: this is what a stage between two plans of
	// this root in one run is asked about (D3477).
	moved := r.rootMovedInput(fp.Root, vars)
	r.noteRootTFVars(fp.Root, vars)
	if stored, ok := r.storedRootFingerprint(ctx, c, bucket, fp); ok {
		return stored, true
	}
	if moved == "" {
		// The bytes are the ones this run already planned, and that plan had
		// nothing to apply: no input moved, so there is nothing for a second
		// plan of this root to find. The first plan's outputs are what the
		// steps after it read, and the root is not planned again — the replan a
		// stage that wrote the same bytes back used to force is the churn this
		// rule exists to stop (D3477). The saved pair is served only for the
		// bytes it was made from: a root planned again since has been dropped
		// (forgetRootConverged), and the digest says so even if one were not.
		if saved, ok := r.rootConverged[fp.Root]; ok && saved.vars == tfVarsDigest(vars) {
			fp.Outputs = saved.outputs
			return fp, true
		}
	}
	if moved != "" {
		// A stage between moved one of the root's inputs, so the plan this run
		// made of it is stale: it is planned once more, and the log names what
		// moved (D3477).
		fmt.Fprintf(r.w, "the installation root's %s moved since this run planned it: planning it once more\n", moved)
	}
	return infra.Fingerprint{}, false
}

// storedRootFingerprint is the store's own decision, on a fingerprint this run
// has already computed: does the record the last converged run wrote for fp's
// root hash to fp's own inputs, is it under 24 hours old by the object's own
// server time, and does it name a state generation that has not moved since
// (NU1's store answers all three)?
//
// It reads and writes no run state — no tfvars digest, no "moved" line — which
// is what lets the images edge's probe ask it (initEngine.installationRootCovered)
// without perturbing the bookkeeping the root's own plan reads (D3477, D3475).
// A read that failed, a store this run has no client for, or a mismatch is not
// a match.
func (r *initRun) storedRootFingerprint(ctx context.Context, c *infra.Clients, bucket string, fp infra.Fingerprint) (infra.Fingerprint, bool) {
	if c == nil || c.Storage == nil {
		return infra.Fingerprint{}, false
	}
	store := rootFingerprints(c, bucket)
	stored, updated, ok, err := store.Read(ctx, fp.Root)
	if err == nil && ok && stored.Hash == fp.Hash && !infra.FingerprintStale(updated, time.Now()) {
		return stored, true
	}
	return infra.Fingerprint{}, false
}

// noteRootTFVars records this run's tfvars digest for root.
func (r *initRun) noteRootTFVars(root string, vars []byte) {
	if r.rootTFVars == nil {
		r.rootTFVars = map[string]string{}
	}
	r.rootTFVars[root] = tfVarsDigest(vars)
}

// tfVarsDigest is the digest this run keys a root's tfvars by: the same bytes
// mean the same inputs, because within one run the embedded tree, the release
// and the terraform binary cannot change.
func tfVarsDigest(vars []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(vars))
}

// convergedRoot is one root's converged plan as this run left it: the outputs
// that plan read, and the digest of the tfvars it was made from. Both halves
// are needed — the outputs to serve, the digest to refuse serving them for
// bytes they were not planned from (rootUnchanged).
type convergedRoot struct {
	vars    string
	outputs []byte
}

// noteRootConverged records the outputs this run's plan of root left, with the
// digest of the tfvars it was made from, for a root that plan found nothing to
// apply for: what a later entry of the same root serves while no input moved
// between them (rootUnchanged). Outputs that cannot be encoded are not
// recorded, which costs a second plan and nothing else.
func (r *initRun) noteRootConverged(root string, vars []byte, raw map[string]json.RawMessage) {
	if raw == nil {
		return
	}
	doc, err := json.Marshal(raw)
	if err != nil {
		return
	}
	if r.rootConverged == nil {
		r.rootConverged = map[string]convergedRoot{}
	}
	r.rootConverged[root] = convergedRoot{vars: tfVarsDigest(vars), outputs: doc}
}

// forgetRootConverged drops what an earlier entry of this run left for root,
// because this root is being planned again: the outputs of a plan that had
// changes to apply are the state before that apply, so a later entry serving
// them would hand the steps after a plan what the installation held before it
// converged.
func (r *initRun) forgetRootConverged(root string) {
	delete(r.rootConverged, root)
}

// rootMovedInput names the input of root that moved since this run last computed
// its fingerprint, or "" when this run has computed none before (an ordinary
// upgrade: the stored fingerprint differs because the release did, and there is
// nothing between two steps of one run to name).
func (r *initRun) rootMovedInput(root string, vars []byte) string {
	prev, ok := r.rootTFVars[root]
	if !ok {
		return ""
	}
	if prev != tfVarsDigest(vars) {
		return infra.VarsFile
	}
	// Equal bytes, equal inputs: within one run the embedded tree, the release
	// and the terraform binary cannot change, so nothing a stage between wrote
	// moved this root's plan. Reading it as a move is the churn this rule is
	// for.
	return ""
}

// settleRootFingerprint writes the installation root's fingerprint once the
// root has really converged: after a clean apply or a plan that found nothing
// to change, and never on a plan-only run, one whose apply was refused,
// declined or stopped, or one that left a change for a later update (D3464,
// D3450, D3456).
//
// Where the run may write the cloud at all is the same rule every other writer
// of this run follows: outside a coding agent's session always, inside one only
// under the managed gate, exactly as writeAdminList does (D1016). A write that
// fails is said and no more: a fingerprint is what makes the next run fast, and
// never a reason for this one to stop converging.
func (r *initRun) settleRootFingerprint(ctx context.Context, c *infra.Clients, bucket string, wd *infra.Workdir, raw map[string]json.RawMessage) {
	if c == nil || c.Storage == nil || r.o.planOnly || r.rootDeferred || r.rootSkipped || !(r.rootApplied || r.rootPlanEmpty) {
		return
	}
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" && !r.gateUnderway() {
		return
	}
	// And not a fingerprint of a run whose lease is somebody else's (UP1b):
	// the record says "this root is converged and the next run may skip it",
	// which is a claim only the update that holds the lease may write. It is
	// checked here as well as before every command, because the apply that
	// just finished is the command the lease was lost under (D3478).
	if err := r.leaseHeld(ctx); err != nil {
		fmt.Fprintf(r.stageDetail(), "the installation's fingerprint was not written: %v\n", err)
		return
	}
	vars, err := wd.Vars()
	if err != nil {
		return
	}
	fp, err := r.rootFingerprint(wd, vars)
	if err != nil {
		fmt.Fprintf(r.stageDetail(), "the installation's fingerprint was not written: %v\n", err)
		return
	}
	doc, err := json.Marshal(raw)
	if err != nil {
		return
	}
	fp.Outputs = doc
	store := rootFingerprints(c, bucket)
	// A record that already says this is left alone: a step with nothing to
	// change writes nothing (D3464), and the object is one the next run reads.
	if stored, _, ok, err := store.Read(ctx, fp.Root); err == nil && ok && stored.Hash == fp.Hash && bytes.Equal(stored.Outputs, doc) {
		return
	}
	if err := store.Write(ctx, fp); err != nil {
		fmt.Fprintf(r.stageDetail(), "the installation's fingerprint was not written: %v\n", err)
	}
}

// install stands up or re-converges the installation: discovery, the state
// bucket, the runs bucket's viewers, then plan, guard, confirm and apply,
// and the local config.
func (r *initRun) install(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec, path string, old []byte) (written bool, err error) {
	outs, stop, err := r.installRoot(ctx, c, t, wd, lc, spec)
	if err != nil || stop || r.o.planOnly {
		return false, err
	}
	// 8. The local config.
	if err := r.writeConfig(ctx, lc, spec, outs, path, old, r.res.Applied); err != nil {
		return false, err
	}
	return true, nil
}

// refinedJobs completes the spec's jobs and budget block from the cloud, in
// the order every writer of the installation root's tfvars must use.
func (r *initRun) refinedJobs(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	var err error
	if spec, err = r.historyJob(ctx, c, lc, spec); err != nil {
		return spec, err
	}
	spec = r.skipUnbuiltProfileJobs(ctx, c, lc, spec)
	if spec, err = r.coordinatorJob(ctx, c, lc, spec); err != nil {
		return spec, err
	}
	if spec, err = r.licenceJob(lc, spec); err != nil {
		return spec, err
	}
	return r.carriedBudget(ctx, c, spec)
}

// schedulesReadable refuses a broken repo settings file where spec has a
// scheduled job: the file states no schedule, and the job's default would start
// or stop it, so the root is not planned.
func schedulesReadable(spec infra.InstallationSpec, lc *localcfg.Config) error {
	if spec.CatalogCheck == nil && spec.Reports == nil {
		return nil
	}
	_, _, _, err := localLayer(lc)
	return err
}

// installationPlanInputs is every input the installation root's tfvars and plan
// are made from: the spec refined from the cloud as this run finds it, the
// discovery that comes with it, this run's effective verifier list and the
// project copies D3325 retires. installRoot calls it to plan and apply the root;
// the probe that decides the images edge (initEngine.installationRootCovered,
// D3475) calls it with retire false to ask what tfvars this run's root would be
// planned from, without the destructive retirement the probe must not make and
// the plan a run with copies to retire makes anyway.
//
// The refine is exactly the one main has always done inside installRoot,
// in the same order: what a spec is refined from and when is the plan's own
// account of the installation, not a detail a second caller may reorder.
func (r *initRun) installationPlanInputs(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec, retire bool) (infra.InstallationSpec, infra.Imports, []string, []infra.ProjectCopy, error) {
	// The project's schedules, read before anything of this run is planned or
	// applied: see publishedJobsPaused, which is the half of the setting the
	// local layer file cannot answer where this run's layer stage will not keep
	// its bytes — a file that is not there, or one the published object has
	// moved past (D854).
	if err := schedulesReadable(spec, lc); err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	spec, err := r.publishedJobsPaused(ctx, lc, spec)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	spec, err = r.refinedJobs(ctx, c, lc, spec)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	// The project copies D3325 retires, marked before discovery reads the
	// project's containers: the mark is what takes a retired copy out of the
	// union that keeps for_each from shrinking (IS13). The probe makes no such
	// mark — it writes the cloud's containers, which a step that only asks
	// whether a root is converged must never do — and it is the run's own
	// retirement that plans the root it is skipped under.
	var retiredCopies []infra.ProjectCopy
	if retire {
		retiredCopies = r.retireProjectCopies(ctx, c, lc, spec)
		// The dead copy the doctor gap warns about (T2.4): a repository the node
		// puts on a shared Bitbucket job reads the project's token, so its own is
		// disabled here rather than left to expire. It shares this step's door,
		// fence and warning shape; it touches nothing the check would keep.
		r.retireSharedJobBitbucketCopies(ctx, lc)
	}
	im, err := infra.DiscoverInstallation(ctx, c, spec)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, initErr(err)
	}
	spec.AdoptLegacyRegistry = im.AdoptLegacyRegistry
	// The installation module's project-wide secret containers: the config's
	// own eligible names unioned with every one discovery found live, so a
	// config edit can never shrink the module's for_each (N3).
	spec.ProjectSecrets = im.ProjectSecrets
	// Where the installation's log bucket already is, when it has one: a
	// bucket's location is permanent, so the plan of an installation whose
	// bucket is `global` must name `global` even though the mapping points
	// elsewhere (R5, F11). Empty means discovery found no bucket, and the
	// spec's own value — place.For's answer — is what the plan creates one in.
	if im.LogBucketLocation != "" {
		spec.LogBucketLocation = im.LogBucketLocation
	}
	// The catalog check's git credentials name a project container only when
	// the plan holds it, which is known only now.
	if spec.OwnGitSecrets, err = infra.LiveGitSecrets(ctx, c, lc); err != nil {
		return spec, infra.Imports{}, nil, nil, initErr(err)
	}
	if spec, err = spec.WithPlannedProjectSecrets(lc); err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	// Whether this installation uses managed projects, which is what the
	// module's managed_deployer_scoped turns on: the deployer's seven scoped
	// roles and their seven conditioned bindings (managedDeployerShipped,
	// deploy/terraform/gcp/modules/installation/deployer.tf). The fact is the
	// project's own — the creation fact init's guard refusal reads, and the
	// only record of it that outlives one run — so the run that creates the
	// project and every later run that reaches this function (the setup and
	// update doors, which are the only ones that plan
	// and apply the installation root) write the variable; an installation with
	// no creation fact writes the same tfvars it wrote before the variable
	// existed. A project the owner flags with `fugaro managed flag`
	// gets the fence here, at the next such run, because that command writes
	// the fact and applies nothing. Read here, and not in installOptions,
	// because the answer is a cloud fact: a plain `fugaro update` of a managed
	// installation that dropped the variable would plan the destruction of the
	// fourteen resources the fence is. (--forget used to be the other path that
	// plans this root and read the fact the same way; it plans nothing here any
	// more, and reads the fact only to refuse, at the run's door — see
	// managedScope and managedForgetRefusal.)
	spec.ManagedDeployerScoped, err = r.managedScope(ctx, c)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	verifiers, err := r.effectiveVerifiers(ctx, lc)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	// The roles step's derive, taken again here and never earlier (F29a): the
	// two lists this apply carries are read off the grants node at the last
	// point the run can read one — immediately before the tfvars below, whose
	// plan is the terraform that takes the state lock — so a grant or a revoke
	// that landed since the step ran is what lands, rather than the list that
	// read held. It is nil when the step found no node (no budget backend, a
	// database this installation never adopted), and the lists are then the
	// local config's, as they were before this release.
	if err := r.rosterOfNow(ctx, &spec); err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	return spec, im, verifiers, retiredCopies, nil
}

// installRoot is the installation root's discovery, plan, guard, confirmation
// and apply, and its outputs. stop means the run ends here (--plan-only, or fenced).
// fugaro update --firebase-project runs it twice more, as the first and third of its
// applies.
func (r *initRun) installRoot(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec) (outs infra.InstallationOutputs, stop bool, err error) {
	// This call's own outcome, cleared before it speaks: every reader of the
	// pair (update_orchestrator.go's orchestratorApplied) asks about THIS call,
	// and a value left over from the stage before it would answer for a plan
	// that stage made.
	r.rootPlanEmpty, r.rootApplied, r.rootSkipped, r.rootDeferred, r.fenceHeld = false, false, false, false, false
	// Taken here so a call that returns before its apply (an empty plan, a
	// skip, a deferred guard) never leaves it for a later root's apply.
	first := r.beforeFirstApply
	r.beforeFirstApply = nil
	r.rootDeferredLine = ""
	r.mobileDrops = nil
	spec, im, verifiers, retiredCopies, err := r.installationPlanInputs(ctx, c, lc, spec, true)
	if err != nil {
		return outs, false, err
	}
	for _, n := range im.Notes {
		r.warn(n)
	}
	backend, err := prepare(wd, spec, im, verifiers, false)
	if err != nil {
		return outs, false, err
	}

	// 3. The state bucket.
	exists, err := infra.CheckStateBucket(ctx, c, spec.Project, spec.StateBucket)
	if err != nil {
		return outs, false, initErr(err)
	}
	if !exists {
		// `update` creates nothing, and a state bucket that is not there is no
		// installation to re-converge: a first installation is `fugaro setup`'s
		// (D5, D12). Without this the re-converge would create the bucket and
		// then the whole installation — the one thing the door exists not to do.
		if r.o.door == updateDoor.name {
			return outs, false, noInstallationRefusal(spec.StateBucket)
		}
		if err := r.confirmOrdinary(fmt.Sprintf("creates gs://%s in %s with versioning, for Terraform state (cents a month)", spec.StateBucket, spec.Region),
			"nothing was created or applied", ""); err != nil {
			return outs, false, err
		}
		if err := infra.CreateStateBucket(ctx, c, spec.Project, spec.Region, spec.StateBucket); err != nil {
			return outs, false, initErr(err)
		}
		fmt.Fprintf(r.stageDetail(), "created gs://%s; project Viewers can't read it\n", spec.StateBucket)
	} else {
		// A removal that failed after the bucket was created is retried,
		// since the state holds every name, account and condition.
		p, err := infra.BucketPolicy(ctx, c, spec.StateBucket)
		if err != nil {
			return outs, false, initErr(err)
		}
		if grants := infra.ProjectViewerGrants(p); len(grants) > 0 {
			what := fmt.Sprintf("removes project Viewers' read access to gs://%s, which holds the Terraform state (%s)", spec.StateBucket, strings.Join(grants, ", "))
			if r.o.planOnly {
				r.warn("--plan-only changes no IAM; without it, " + r.o.doorProgram() + " " + what)
			} else if r.gateLeavesTheIAMCall() {
				r.warn(r.gateNamesAnIAMCall("gs://" + spec.StateBucket))
			} else {
				if err := r.confirmOrdinary(what, r.nothingApplied(), ""); err != nil {
					return outs, false, err
				}
				if err := infra.RemoveProjectViewers(ctx, c, spec.StateBucket, p); err != nil {
					return outs, false, initErr(err)
				}
				fmt.Fprintf(r.w, "removed project Viewers' read access to gs://%s\n", spec.StateBucket)
			}
		}
	}

	// The fingerprint is of the document this run applies, and retireProjectJobs
	// takes the legacy axes out of it: out before the fingerprint, or a settled
	// installation never matches the one the last apply stored.
	if err := r.dropLegacyJobAxes(wd); err != nil {
		return outs, false, err
	}

	// Before the fingerprint, so that a switch another machine moved is a
	// document that moved.
	aside := r.mobileAccount || r.mobileReached
	if !r.mobileStep && !aside {
		if err := r.settleMobileChoice(ctx, wd, lc, false); err != nil {
			return outs, false, err
		}
	}

	// 4b. The fingerprint, after the tfvars prepare has just written and before
	// any init or plan: a root whose inputs did not move is not planned at all
	// (D3464). A stored fingerprint under 24 hours old, whose state has not
	// moved since and which hashes to this run's own inputs, means the last
	// converged run planned with exactly these bytes, so this one has nothing
	// to find; the outputs it was written with are what the steps after the
	// plan read (F29), and the run says "unchanged" rather than "No changes"
	// because it truly planned nothing. What an apply aside changes is settled
	// below this, so its inputs look unmoved.
	if stored, ok := r.rootUnchanged(ctx, c, spec.StateBucket, wd); ok && !aside && len(r.servicesRetry) == 0 {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(stored.Outputs, &raw); err != nil {
			return outs, false, remote(fmt.Errorf("reading the cached installation outputs: %w", err))
		}
		if outs, err = infra.DecodeOutputs(raw); err != nil {
			return outs, false, remote(err)
		}
		r.rootPlanEmpty, r.rootSkipped, r.servicesApplied = true, true, true
		r.res.Changes = &infra.PlanCounts{}
		if r.o.planOnly {
			return outs, false, nil
		}
		// A root that is not planned still lands the roles step's writes, as an
		// empty plan does: a list naming someone just revoked is the list the
		// last apply carried, so nothing moved here while the node did.
		r.landMobileChoice(ctx, lc)
		return outs, false, r.landFlaggedLists(ctx)
	}

	// This call is about to plan the root, and a plan is what the outputs the
	// steps after read come from: what an earlier entry of this run left for it
	// was made from other bytes or from a plan this call's apply moves past, so
	// it may not be served again. The tail below records the pair anew when
	// this plan finds nothing to apply.
	r.forgetRootConverged(infra.StatePrefixInstallation)

	// 5. Plan, show, guard, summary.
	if err := t.Init(ctx, backend); err != nil {
		return outs, false, remote(err)
	}
	// The retired copies leave the state before the plan that drops their key:
	// the module's prevent_destroy refuses that plan while the state still
	// holds the instance (U5, IS13).
	r.removeRetiredCopiesFromState(ctx, t, retiredCopies, spec.ProjectSecrets)
	// And the shared project jobs the document no longer declares: their job
	// cannot be deleted by any apply (the module protects it), so the job's
	// address leaves the state, the API delete removes the job itself, and the
	// apply below removes what the instance owned beside it (issue #3686,
	// update_retire_jobs.go).
	jobsRetired, err := r.retireProjectJobs(ctx, c, t, wd, spec)
	if err != nil {
		return outs, false, err
	}
	orchestratorRetiring := orchestratorNeverHere(spec.FugaroProject, spec.Project) != ""
	// What the installation already is: its name may not change, and an
	// unnamed one is named only on request. Before any plan.
	var prior infra.InstallationOutputs
	havePrior := false
	if raw, err := t.Output(ctx); err == nil {
		// Outputs that exist but can't be read must not pass for "no
		// installation": the name check below would be skipped.
		o, err := infra.DecodeOutputs(raw)
		switch {
		case errors.Is(err, infra.ErrNoOutputs):
			// A fresh state: no prior installation yet.
		case err != nil:
			return outs, false, remote(fmt.Errorf("reading the installation's outputs: %w", err))
		default:
			prior, havePrior = o, true
		}
	}
	// The hop's opt-in is the INSTALLATION's and not this machine's, so a
	// document that carries no block is not the same fact as an installation
	// without a hop: keepVoiceHop reads the second out of the outputs just read,
	// before the plan whose document it has to be on disk for.
	if err := r.keepVoiceHop(wd, prior, havePrior); err != nil {
		return outs, false, err
	}
	// Only the roster and the outputs name the viewers, so a run that read no
	// roster keeps the installation's.
	if r.accessDerive == nil && len(prior.Viewers) > 0 {
		spec.Viewers = prior.Viewers
		if err := writeRoster(wd, spec); err != nil {
			return outs, false, err
		}
	}
	// Both blocks only exist beside a credentials service, so an installation
	// without one has nothing to keep and the state read is skipped, unless the
	// tfvars speak of the mobile service.
	composed, err := wd.Vars()
	if err != nil {
		return outs, false, userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	mobile, err := infra.MobileServiceRecorded(composed)
	if err != nil {
		return outs, false, userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if mobile || havePrior && prior.CredentialsService != nil {
		if err := r.keepStateHeldBlocks(ctx, wd, t, lc, prior, orchestratorRetiring, &im); err != nil {
			return outs, false, err
		}
	}
	if err := checkInstallationName(r.o.name, lc.Name, prior, havePrior); err != nil {
		return outs, false, err
	}
	// 4. The runs bucket's viewers: an IAM change, so only once the name
	// is known to be the installation's.
	if im.AdoptsRunsBucket() {
		if err := r.runsBucketViewers(ctx, c, spec); err != nil {
			return outs, false, err
		}
	}
	if havePrior && prior.RegistryCleanupDryRun != nil && !*prior.RegistryCleanupDryRun && r.o.registryCleanup == "" {
		// Nothing records a cleanup that was switched on, so say when the
		// default puts it back in dry-run.
		r.warn("registry cleanup is on (or off) in the installation, and this plan puts it back to dry-run: pass --registry-cleanup=on or off to keep it")
	}
	// After keepStateHeldBlocks, whose mobile keys decide the mailbox key.
	if orchestratorRetiring && !r.o.planOnly {
		r.forgetOrchestratorRetired(ctx, t, wd)
	}
	// The cycle the retry runs again (propagationRetry): plan, the managed
	// gate (or the guard and the confirmation), apply. Every pass plans
	// afresh, so a retry after an API Google has not caught up with applies
	// what the new plan holds and never the saved plan of the failed attempt.
	// stop (the caller's own) is a cycle that ended without applying:
	// --plan-only's two ways out, and the accounts commands' fence.
	retrying := false
	cycle := func(ctx context.Context) (*tf.Plan, error) {
		if retrying {
			// The wait is long enough for a revoke made elsewhere, and the
			// tfvars hold the lists of before it.
			if err := r.rosterForRetry(ctx, wd, &spec); err != nil {
				return nil, err
			}
		}
		retrying = true
		changed, err := t.Plan(ctx, infra.PlanFile)
		if err != nil {
			return nil, remote(err)
		}
		if !changed {
			r.rootPlanEmpty = true
			r.res.Changes = &infra.PlanCounts{}
			fmt.Fprintln(r.stageDetail(), "No changes: the installation matches the plan.")
			if r.o.planOnly {
				stop = true
				return nil, nil
			}
			// A plan with nothing in it is still a run the user confirmed (or one
			// that found the installation already matching): the roles step's writes
			// — the migration's node, and the flags' fold into it — are landed here
			// for the same reason as before an apply, and they are the one change of
			// a run whose apply has nothing to do. A pure rename is exactly this run:
			// the module's variables are unchanged, so the plan is empty, and the
			// node is the record the migration exists to leave.
			r.landMobileChoice(ctx, lc)
			return nil, r.landFlaggedLists(ctx)
		}
		plan, err := t.Show(ctx, infra.PlanFile)
		if err != nil {
			return nil, remote(err)
		}
		r.planBlock(plan)
		// Before every allow-list, the gate and the guard. stop, so no config is
		// written from a root that was not applied.
		if r.fenced(plan) {
			stop = true
			return plan, nil
		}
		// The 0.7.0 bucket hardening deletes launchers' old objectAdmin
		// grants; exactly those are allowed, and named (bucket-iam.md H7).
		// A delete is never covered, so the step still asks its own name.
		hardening := infra.HardeningAllowDelete(plan, spec.Launchers, spec.Operators)
		// The upgrade replaces each launcher's grant under an earlier form of
		// the launchers' condition with the current runs/, tokens/, issues/ and briefs/
		// one (a condition is ForceNew); exactly that replace is allowed, and
		// named (bucket-iam.md H5).
		upgrade := infra.LauncherGrantUpgrade(plan, spec.RunsBucket, spec.Launchers, spec.Operators)
		// The launcher-does-not-mint switch turns off the minter rows this
		// binary's own update removes once the credentials service signs as the
		// runs' signer (LM14, R8); exactly those deletes are allowed, and named
		// (LM20), so the plan the update runs is the one it meant and no more:
		// it is the switch-off plan's own list and no other's:
		// with the switch on, the same delete at the same address is a member
		// dropped from the roster or an orchestrator turned off, and the guard
		// keeps judging it as it always did. The Firebase root is not given this
		// list here: LM14 wires that root's guard at its level (F32).
		identity := infra.IdentityAllowDelete(plan, infra.PeopleMinter(plan))
		// The catalog build identity's per-repository secret accessors leave
		// with IS8 (D3330): the module declares the resource nowhere any more,
		// so the plan of an installation whose state still holds the instances
		// deletes them, and this binary's own removal may not cost the operator
		// a flag (the hard rule above; infra.BuildIdentityAccessorAllowDelete).
		// It is named beside the minter rows because it is the same kind of
		// fact — a removal this binary makes — and reaches the managed gate the
		// same way, so a managed project's record names it rather than warning
		// about an unannounced removal.
		identity = append(identity, infra.BuildIdentityAccessorAllowDelete(plan)...)
		// The catalog's records grants stop being per repository (D3812): the
		// build identity's and the catalog check job's rows were one instance
		// per repository, the record lives at the project's key now, and a
		// resource keyed by a repository is gone from both modules — so the
		// state of an installation at the release behind plans the delete of
		// every instance it holds. Exactly those deletes are named, for the
		// reason above: this binary's own removal may not cost the operator a
		// flag (infra.BuildIdentityRecordsRowsAllowDelete,
		// infra.CatalogCheckRecordsRowsAllowDelete).
		identity = append(identity, infra.BuildIdentityRecordsRowsAllowDelete(plan)...)
		identity = append(identity, infra.CatalogCheckRecordsRowsAllowDelete(plan)...)
		// An operator made an admin trades two bucket rows for a wider one.
		identity = append(identity, infra.PromotionAllowDelete(plan, spec.Operators)...)
		// The resident orchestrator retired from an installation its never-list
		// covers: the account, its grants, the service and the tick go.
		if orchestratorRetiring {
			identity = append(identity, infra.OrchestratorRetireAllowDelete(plan)...)
		}
		identity = append(identity, infra.AllowDeletesAt(plan, r.mobileDrops)...)
		// The addresses of the project jobs this run retired on the way in:
		// their instances are out of the state, so the plan's own deletes at
		// them are the service accounts and grants the retired jobs owned, and
		// those are this run's to make — exactly as the minter rows above are
		// (infra.RetireAllowDelete reads the plan, so a plan that does anything
		// else at those addresses is still refused). The gate is handed the
		// same set apart from the two lists above, because what admitted it has
		// to read as the retirement it is.
		retireAllowed := infra.RetireAllowDelete(plan, jobsRetired)
		allowed := append(append(append(slices.Clone(hardening), upgrade...), identity...), retireAllowed...)
		counts := infra.CountPlan(plan)
		// Before the gate, which admits a plan on a managed project and leaves
		// the guard unrun (D1016): a held run's carried block is no deploy only
		// while the plan changes neither service.
		if r.carriedLiveBlock {
			if what := carriedBlockPlanChange(plan); what != "" {
				return plan, userErr("this run deploys nothing and the plan changes %s: run fugaro update at your own terminal", what)
			}
		}
		// The managed gate judges the plan BEFORE the guard and the
		// confirmation, and replaces both when it admits it (D1016,
		// update_managed.go): a session that may not confirm anything reads
		// what the gate refused rather than the guard's advice, which is what
		// a managed project's refusal is about. Everything the guard's own
		// path prints or records stays where it was, on the path that runs it.
		gated, err := r.gateStep(ctx, t, im.Keys(), r.coverOf(r.coverReasons), upgrade, identity, retireAllowed)
		if err != nil {
			return plan, err
		}
		if gated {
			r.res.Changes = &counts
		} else {
			if err := r.guard(ctx, c, plan, allowed); err != nil {
				if _, deferred := r.guardDeferred(err); deferred {
					// D3450: a job this plan removes has a run executing on it,
					// so nothing of this root is applied and the next update
					// makes the removal once that run has finished. The one
					// line is the step's own (engineStage), and the fingerprint
					// is withheld either way (settleRootFingerprint).
					return plan, nil
				}
				return plan, err
			}
			fmt.Fprint(r.screen(), infra.HardeningBanner(hardening))
			fmt.Fprint(r.screen(), infra.LauncherGrantUpgradeBanner(upgrade))
			r.res.Changes = &counts
			if r.o.planOnly {
				fmt.Fprintln(r.w, r.planOnlyLine(filepath.Join(wd.Root, infra.PlanFile)))
				stop = true
				return plan, nil
			}
			// 6. Confirm, 7. apply the plan shown.
			if err := r.confirmPlanned(counts.Brief()+r.installLabel, r.nothingApplied(), plan, r.notCovered(plan, im.Keys())); err != nil {
				return plan, err
			}
		}
		// The roles step's two writes land here and nowhere earlier — the
		// migration's node and the run's own --operator/--admin folded into it:
		// the run is past the guard and past its confirmation (or past the gate
		// that stands in for it) and is about to apply, so a change that was
		// declined or refused has written nothing, and a write that fails stops
		// the run before GCP holds a grant the node does not (update_access.go's
		// landFlagLists).
		if err := r.landFlaggedLists(ctx); err != nil {
			return plan, err
		}
		r.landMobileChoice(ctx, lc)
		// Set BEFORE the apply, so a run that fails inside it is one that
		// reached an apply: what it may have created is state, and the
		// document that names it must stay the one that is planned.
		r.rootApplied = true
		if first != nil {
			f := first
			first = nil
			if err := f(); err != nil {
				return plan, err
			}
		}
		if err := r.applyAndRecord(ctx, t); err != nil {
			return plan, err
		}
		r.res.Applied = true
		if !im.AdoptsRunsBucket() {
			// The apply may just have created the runs bucket, with GCS's
			// project Viewer access; it is ours only if discovery says so.
			after, err := infra.DiscoverInstallation(ctx, c, spec)
			if err != nil {
				return plan, initErr(err)
			}
			if after.AdoptsRunsBucket() {
				if err := r.runsBucketViewers(ctx, c, spec); err != nil {
					return plan, err
				}
			}
		}
		return plan, nil
	}
	if err := propagationRetry(ctx, r.w, "the installation step", cycle); err != nil {
		return outs, false, err
	}
	if stop {
		return outs, true, nil
	}
	r.servicesApplied = true
	raw, err := t.Output(ctx)
	if err != nil {
		return outs, false, remote(err)
	}
	if outs, err = infra.DecodeOutputs(raw); err != nil {
		return outs, false, remote(err)
	}
	r.settleRootFingerprint(ctx, c, spec.StateBucket, wd, raw)
	if r.rootPlanEmpty && !r.rootApplied {
		// A plan with nothing to apply, over the bytes this call prepared: a
		// later entry of this root that is handed the same bytes again has
		// nothing of its own to plan, and serves these outputs (D3477). A
		// tfvars this call cannot read back records nothing, which costs a
		// second plan and nothing else.
		if vars, err := wd.Vars(); err == nil {
			r.noteRootConverged(infra.StatePrefixInstallation, vars, raw)
		}
	}
	return outs, false, nil
}

// rosterOfNow puts the lists the node holds now in spec, and leaves it as it
// is when the run has no roster to read.
func (r *initRun) rosterOfNow(ctx context.Context, spec *infra.InstallationSpec) error {
	if r.accessDerive == nil {
		return nil
	}
	operators, admins, viewers, ok, err := r.accessDerive(ctx)
	if err != nil || !ok {
		return err
	}
	spec.Launchers, spec.Operators, spec.Viewers = operators, admins, viewers
	r.appliedRoster = &infra.InstallationSpec{Launchers: operators, Operators: admins}
	return nil
}

// rosterForRetry is rosterOfNow for a root whose tfvars are already written: the
// lists are put in them too.
func (r *initRun) rosterForRetry(ctx context.Context, wd *infra.Workdir, spec *infra.InstallationSpec) error {
	if err := r.rosterOfNow(ctx, spec); err != nil {
		return err
	}
	return writeRoster(wd, *spec)
}

// writeRoster puts spec's lists in the installation's written tfvars.
func writeRoster(wd *infra.Workdir, spec infra.InstallationSpec) error {
	vars, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if vars, err = infra.SetRoster(vars, spec.Launchers, spec.Operators, spec.Viewers); err != nil {
		return userErr("setting the roster in the installation's %s: %v", infra.VarsFile, err)
	}
	return wd.WriteVars(vars)
}

// keepVoiceHop re-composes the voice hop's block in the installation root's
// tfvars when this run's document records nothing for it and the installation's
// own state says it has a hop.
//
// It exists because the opt-in is recorded in two places and the run reads only
// one of them: prepare carries the block forward from the workdir's own
// document (init.go's CarriedVoiceService), which is THIS machine's copy, while
// the fact that the installation has a hop at all is the installation's — its
// Cloud Run service exists, and the module publishes it as the `voice_service`
// output. A machine that holds no document — a second machine of the
// installation, or one whose state directory was lost — therefore carried
// nothing and planned the hop away: the block is what voice.tf's count reads,
// so a document without one is a plan that removes the service, its account,
// its one role binding and its public invoker binding, and the guard refuses a
// delete of them, so the one documented command stopped converging on an
// installation nobody had asked it to change. That is CLAUDE.md's HARD RULE
// twice over — `fugaro update` is the whole upgrade, and it is the run that
// keeps an installation that opted in (SECURITY.md: "an installation runs one
// only if it asks for it, and `fugaro update` then deploys and keeps it").
//
// prior is the installation's own outputs, read by installRoot immediately
// above the plan this block has to be on disk for, so the read costs nothing
// extra: a hop in them is the module's voice_service output, which exists
// exactly while the variable does. havePrior false is a state with no
// installation yet — a fresh `fugaro setup` — where there is nothing to keep,
// and an installation that never opted in has no such output and gets no block:
// this composes nothing out of the local config, which is what makes the hop
// opt-in rather than default-on like the two services beside it.
//
// A document that records the key as null is the owner turning the hop OFF, and
// it is the one form of "no hop" a run can act on: a missing key is also what a
// machine that never held the document has, which is what the state read above
// is for, while the key written as null is a decision the owner made in the
// installation's own tfvars. So the block is composed only into a document that
// records nothing at all (infra.VoiceServiceRecorded), and the plan that follows
// a null is the hop's removal — its service, its account, its public invoker
// binding and its state read — which is SECURITY.md's "the installation's own
// switch, which takes the service and its grant away". Composing over it would
// put the one PUBLIC endpoint of this tree back on every later update.
//
// The image is the credentials service's recorded reference, which the document
// this run composed carries: the three services are one pin of one image, and
// the run's move of them onto this release's is the credentials-service stage's
// own (moveCredentialsImage), after the policy stage — the hop reads the same
// published node the credentials service does, so its revision moves with the
// service's and never before it. A document with no credentials image (a run
// that deploys no service at all: an agent's session, a development build, or
// an installation whose config cannot carry one) gets no block and is told so,
// because a revision needs an image and this run has none to compose one with.
//
// The service's name is the installation's own, read out of the output that
// says it has a hop at all, and not the constant: the module's variable takes
// any Cloud Run name, and the name is a force-new attribute of
// google_cloud_run_v2_service, so composing the default would plan a replace of
// a service that is named something else — a replace of an irreplaceable
// resource, which tf.Guard refuses and no flag admits (D3431), which
// is the one documented command failing to converge on an installation nobody
// asked it to change, this time on a machine that named its hop service. The
// account's ID is the constant, and it can be: it is not a choice the module's
// variable accepts (variables.tf), which is what keeps the account's one grant
// the one the cover classifies (internal/infra/tf's isVoiceMember).
func (r *initRun) keepVoiceHop(wd *infra.Workdir, prior infra.InstallationOutputs, havePrior bool) error {
	if !havePrior || prior.VoiceService == nil {
		return nil
	}
	doc, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	recorded, err := infra.VoiceServiceRecorded(doc)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if recorded {
		return nil
	}
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if !ok {
		r.warn("the installation's own state has a voice hop and this machine's tfvars carry no block for it, and this run has no credentials image to compose one from: the plan below removes the hop — its service, its account, its public invoker binding and its state read — unless var.voice_service is written into the installation's tfvars by hand")
		return nil
	}
	next, err := infra.SetVoiceService(doc, infra.VoiceServiceSpec{
		AccountID: infra.VoiceAccountID,
		Service:   prior.VoiceService.Name,
		Image:     image,
	})
	if err != nil {
		return userErr("setting the voice hop in the installation's %s: %v", infra.VarsFile, err)
	}
	return wd.WriteVars(next)
}

// keepStateHeldBlocks is keepVoiceHop for what only the state still knows after
// a machine loses its tfvars (a new one, or a wiped state directory): the
// resident orchestrator's block, written once and carried from the workdir, and
// the mobile service's keys (infra.SettleMobileService). Without them the plan
// deletes the account, the service, the pairing key and the mailbox key, which
// prevent_destroy then fails as a Terraform stack. The state's resources and not
// the outputs say what the installation holds: the root forwards neither
// module output.
func (r *initRun) keepStateHeldBlocks(ctx context.Context, wd *infra.Workdir, t *tf.TF, lc *localcfg.Config, prior infra.InstallationOutputs, retiring bool, im *infra.Imports) error {
	found, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	st, err := t.ShowState(ctx)
	if err != nil {
		// What the tfvars say of the mobile service is a file's word: a plan made
		// from it could create the public service, or delete one that runs.
		if mobile, varsErr := infra.MobileServiceRecorded(found); varsErr == nil && !mobile {
			return nil
		}
		return remote(fmt.Errorf("reading what the installation's state holds of the mobile service: %w", err))
	}
	holds := func(prefix string) bool {
		return slices.ContainsFunc(st.Addresses(), func(a string) bool { return strings.HasPrefix(a, "module.installation."+prefix+"[") })
	}
	orchestrator := holds("google_service_account.orchestrator") && !retiring
	doc := found
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if orchestrator {
		held, err := infra.OrchestratorRecorded(doc)
		if err != nil {
			return userErr("reading the installation's %s: %v", infra.VarsFile, err)
		}
		if !held {
			if !ok {
				return userErr("this run composed no credentials service block, so it cannot keep the resident orchestrator; the owner's own fugaro update does")
			}
			spec, err := infra.Orchestrator(lc, image)
			if err != nil {
				return userErr("cannot keep the resident orchestrator: %s", oneLineCLI(err.Error()))
			}
			if doc, err = infra.SetOrchestrator(doc, spec); err != nil {
				return userErr("setting the resident orchestrator in the installation's %s: %v", infra.VarsFile, err)
			}
		}
	}
	// After the block above, which has no attempt of its own.
	if doc, r.servicesMoved, err = infra.SettleAttempts(doc, st, r.servicesRetry); err != nil {
		return userErr("settling the services in the installation's %s: %v", infra.VarsFile, err)
	}
	if !ok && infra.MobileServiceInState(st.Addresses()) {
		return userErr("the state holds the mobile service and this run composed no credentials service block for it, so the plan would delete it")
	}
	if r.mobileStep {
		if err := r.adoptMailboxKey(ctx, st, wd, lc, im); err != nil {
			return err
		}
		if doc, _, err = keepNewerMobile(doc, infra.RunningMobileConfig(st)); err != nil {
			return userErr("settling the mobile service in the installation's %s: %v", infra.VarsFile, err)
		}
	} else {
		// The rules admit a phone only under the switch, so an on that an older
		// release left to its running service is written before they deploy.
		mc := &r.mobileChoice
		mc.running = infra.MobileServicePublic(st)
		if mc.running && mc.settled && mc.unread == nil && mc.wanted == nil && !mc.everywhere {
			on := true
			mc.wanted, mc.publish = &on, true
		}
		held := st.Addresses()
		if mc.running {
			// A binding somebody took away would be made again here, where a policy that
			// refuses it fails the whole update and not the service's own step.
			if public, err := mobileServicePublic(ctx, lc); err == nil && !public {
				held = infra.WithoutMobilePublic(held)
			}
		}
		stays, err := infra.OrchestratorRecorded(doc)
		if err != nil {
			return userErr("reading the installation's %s: %v", infra.VarsFile, err)
		}
		if doc, r.mobileDrops, err = infra.SettleMobileService(doc, infra.MobileFacts{State: held, Tainted: st.Tainted(),
			Running: infra.RunningMobileConfig(st), Prior: prior, Account: r.mobileAccount, OrchestratorStays: stays && !retiring}); err != nil {
			return userErr("settling the mobile service in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	doc, drops, err := infra.KeepMobileDatabase(doc, st.Addresses(), r.mobileReached)
	if err != nil {
		return userErr("settling the mobile service in the installation's %s: %v", infra.VarsFile, err)
	}
	r.mobileDrops = append(r.mobileDrops, drops...)
	if bytes.Equal(doc, found) {
		return nil
	}
	return wd.WriteVars(doc)
}

// runsBucketViewers offers to remove project Viewers' read access to the
// runs bucket, which discovery found ours (in the project, marked). Under
// --plan-only it only says so; declining is allowed and noted.
func (r *initRun) runsBucketViewers(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) error {
	p, err := infra.BucketPolicy(ctx, c, spec.RunsBucket)
	if err != nil {
		return initErr(err)
	}
	grants := infra.ProjectViewerGrants(p)
	switch {
	case len(grants) == 0:
		return nil
	case r.o.planOnly:
		r.warn(fmt.Sprintf("--plan-only changes no IAM; without it, "+r.o.doorProgram()+" asks to remove project Viewers' read access to gs://%s (%s)", spec.RunsBucket, strings.Join(grants, ", ")))
		return nil
	case r.gateLeavesTheIAMCall():
		// This removal is a Storage IAM call of its own and not a Terraform
		// plan, so it is the one cloud write of these stages the gate has no
		// document to judge: it is left to the owner, whose rerun makes it,
		// rather than made by a session the gate would have had to admit for a
		// write no rule of its own read.
		r.warn(r.gateNamesAnIAMCall("gs://" + spec.RunsBucket))
		return nil
	}
	ok, err := r.askOrdinary(fmt.Sprintf("removes project Viewers' read access to gs://%s, which holds transcripts and caches (%s)", spec.RunsBucket, strings.Join(grants, ", ")), "")
	if err != nil {
		return err
	}
	if !ok {
		r.warn(fmt.Sprintf("project Viewers can still read gs://%s: the removal was not confirmed; rerun "+r.o.doorProgram()+" to remove it", spec.RunsBucket))
		return nil
	}
	if err := infra.RemoveProjectViewers(ctx, c, spec.RunsBucket, p); err != nil {
		return initErr(err)
	}
	fmt.Fprintf(r.w, "removed project Viewers' read access to gs://%s\n", spec.RunsBucket)
	return nil
}

// checkInstallationName refuses a run that would rename the
// installation, or name one that has no name by accident. The name is the
// state's project_name output, the project config's name: and --name; all
// that are set must agree (design §2.5). An installation that has outputs
// but no project_name (applied before M9a) is named only by --name: the
// name is permanent, so it is never taken silently from a config. With no
// outputs yet there is no installation to disagree with.
func checkInstallationName(flagName, configName string, outs infra.InstallationOutputs, haveOutputs bool) error {
	if !haveOutputs {
		return nil
	}
	if outs.ProjectName == "" {
		if flagName == "" {
			return userErr("the installation has no project name yet; naming it is permanent, so pass --name %s to give it the project config's name (see docs/m9-budget-and-dashboard/spec.md §13.1)", configName)
		}
		return nil
	}
	if outs.ProjectName != configName || (flagName != "" && flagName != outs.ProjectName) {
		return userErr("the installation's project name is %s; renaming isn't supported (design §2.5): the project config says %s and --name says %q", outs.ProjectName, configName, flagName)
	}
	return nil
}

// nameFromOutputs completes the project config --config-only starts
// without a name: the file is projects/<project_name>.yaml, the name the
// installation reports. An existing file for that name is the base (its
// repositories are kept) when it belongs to the same GCP project, and
// refused when it doesn't.
func nameFromOutputs(lc *localcfg.Config, outs infra.InstallationOutputs) (*localcfg.Config, string, []byte, error) {
	name := outs.ProjectName
	if name == "" {
		return nil, "", nil, userErr("the installation has no project name yet; an operator runs fugaro setup --name <name> first (see docs/m9-budget-and-dashboard/spec.md §13.1)")
	}
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		return nil, "", nil, userErr("the installation's project name: %v", err)
	}
	existing, _, err := localcfg.LoadProject(os.Getenv, name)
	switch {
	case errors.Is(err, localcfg.ErrMissing):
		next := *lc
		next.Name = name
		return &next, path, nil, nil
	case err != nil:
		return nil, "", nil, userErr("%v", err)
	case existing.GCPProject != lc.GCPProject:
		return nil, "", nil, userErr("%s is project %s's config, for GCP project %s, but --gcp-project says %s; the installation's project name is %s", path, name, existing.GCPProject, lc.GCPProject, name)
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return nil, "", nil, userErr("reading the project config: %v", err)
	}
	return existing, path, old, nil
}

// effectiveVerifiers is the verifier list this run's installation tfvars must
// carry (CSR14): the owner's own when the local config states one — an
// explicit empty list included, which is their clear — the published node's
// when it does not, and nil when neither names a verifier. nil is not "no
// verifiers": it is the state the module's own default is for, the address of
// the verifier account the same apply creates (verifier.tf).
//
// The node read is TOLERANT of exactly two states, and that is deliberate:
// this runs on every ordinary `fugaro update`, including the one that upgrades
// an installation whose node predates the key, so it is the read that answers
// for the credentials service's block too (init_stages.go's
// deployCredentialsService writes the block, and this member is what that
// block ends up carrying). The two states tolerated are the two in which the
// node says nothing about a verifier and the config's own
// list is the whole answer: nothing is published (a config naming no budget
// backend, which is no error at all), and a node OLDER than this binary, which
// the same run's policy stage migrates in place (olderPolicyNode). Stopping on
// the second would be the operator step CLAUDE.md's HARD RULE forbids;
// answering with the config's own list is what lets that one run write the
// account's address and migrate the node itself.
//
// Every OTHER failure is returned, and that is the same HARD RULE read the
// other way round. A node a NEWER binary published, a node whose top-level
// keys this Fugaro does not know, a node that cannot be parsed, one the
// deployed rules refuse, an outage — none of them says the installation names
// no verifier, and a read that failed must not be answered as if it had said
// so. The answer here is not a readonly one: prepare writes the member's
// value into the installation's tfvars (deleting the owner's list) and
// writeConfig writes the same address into the local config, which the run's
// policy stage then publishes over the node — so an error swallowed here
// replaces the owner's published list, permanently, with the installation's
// own account, and does it in the run that reports success.
func (r *initRun) effectiveVerifiers(ctx context.Context, lc *localcfg.Config) ([]string, error) {
	p, _, err := r.policyMemo().read(ctx, lc)
	if err != nil {
		if !olderPolicyNode(err) {
			return nil, fmt.Errorf("the verifier accounts this installation's document must carry could not be read: %w", policyReadErr(err))
		}
		p = nil
	}
	if p == nil {
		return lc.VerifierAccountsEffective(nil), nil
	}
	return lc.VerifierAccountsEffective(p.VerifierAccounts), nil
}

// configOnly writes the local config alone, from the installation's
// outputs when its state is reachable, else from the flags. The outputs
// name the project: a config without a name takes theirs, and one with a
// name must match it.
func (r *initRun) configOnly(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec, path string, old []byte) error {
	outs, err := r.readOutputsOnly(ctx, c, t, wd, spec)
	switch {
	case errors.Is(err, errNoState), errors.Is(err, infra.ErrNoOutputs):
		if lc.Name == "" {
			return userErr("there is no project config and no installation state to take the project's name from (%v): pass --name", err)
		}
		// Nothing applied yet: only then do the flags stand in.
		host, herr := infra.RegistryHost(lc)
		if herr != nil {
			return initErr(herr)
		}
		r.warn(fmt.Sprintf("the installation has no state yet (%v); the local config is written from the flags", err))
		outs = infra.InstallationOutputs{RunsBucket: spec.RunsBucket, RegistryHost: host, LogView: lc.LogView}
	case err != nil:
		// A state bucket that isn't ours, or a state that can't be read, is
		// a failure, not something to work around.
		return initErr(err)
	case lc.Name == "":
		if lc, path, old, err = nameFromOutputs(lc, outs); err != nil {
			return err
		}
		r.setProject(lc)
		printProjectHeader(r.cmd.ErrOrStderr(), lc)
	case outs.ProjectName == "":
		return userErr("the installation has no project name yet; an operator runs fugaro setup --name %s first (see docs/m9-budget-and-dashboard/spec.md §13.1)", lc.Name)
	case outs.ProjectName != lc.Name:
		return userErr("the installation's project name is %s; renaming isn't supported (design §2.5): project config %s names it %s", outs.ProjectName, path, lc.Name)
	}
	if err := r.writeConfig(ctx, lc, spec, outs, path, old, false); err != nil {
		return err
	}
	if err == nil && r.listsWritten && lc.Budget != nil && lc.Budget.RTDBURL != "" &&
		!(slices.Equal(sortedMembers(spec.Operators), sortedMembers(outs.Operators)) &&
			slices.Equal(sortedMembers(slices.Concat(spec.Launchers, spec.Operators)), sortedMembers(slices.Concat(outs.Launchers, outs.Operators)))) {
		why := accessListsUnapplied // a new machine's config
		if r.o.configOnly {
			why = accessListsConfigOnly
		}
		r.warn(why)
	}
	return nil
}

// errNoState is a state bucket that doesn't exist yet.
var errNoState = errors.New("no state bucket")

// noInstallationRefusal is the one refusal of a run that looked for an
// installation and found none: the sentence names the state bucket it looked
// for and the door that makes one. It is one function because it is one fact in
// two places — `update`'s converge, which would otherwise create the bucket and
// then the whole installation (installRoot), and the `--repo` engine, which
// reaches the same state bucket from a checkout — and both name `fugaro setup`,
// the door a first installation is (D5, D12).
func noInstallationRefusal(stateBucket string) error {
	return userErr("there is no Terraform state bucket gs://%s, so no installation: run fugaro setup first", stateBucket)
}

func (r *initRun) readOutputs(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec) (infra.InstallationOutputs, error) {
	if err := r.requireState(ctx, c, spec); err != nil {
		return infra.InstallationOutputs{}, err
	}
	verifiers, err := r.effectiveVerifiers(ctx, lc)
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	// This prepare rewrites the installation root's tfvars from its spec, so the
	// spec is refined as installRoot's is: a document this read leaves with an
	// unrefined job (the history job's deploy_job false, a licence block with no
	// coordinator job) or without the budget key is that job's or the alert's
	// change in the next apply of this root.
	spec, err = r.refinedJobs(ctx, c, lc, spec)
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	if _, err := prepare(wd, spec, infra.Imports{}, verifiers, false); err != nil {
		return infra.InstallationOutputs{}, err
	}
	return r.stateOutputs(ctx, t, wd, spec)
}

// readOutputsOnly is for the modes that write no root: it writes the backend
// config and nothing else, so no tfvars, no registry read and no history warning
// (D4690).
func (r *initRun) readOutputsOnly(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) (infra.InstallationOutputs, error) {
	// PrepareWorkdir deleted the installation's tfvars; put back the file the
	// run started with, unchanged and before any refusal, so the fence and carried keys survive.
	if wd.PrevVars != nil {
		if err := wd.WriteVars(wd.PrevVars); err != nil {
			return infra.InstallationOutputs{}, userErr("restoring the tfvars: %v", err)
		}
	}
	if err := r.requireState(ctx, c, spec); err != nil {
		return infra.InstallationOutputs{}, err
	}
	return r.stateOutputs(ctx, t, wd, spec)
}

func (r *initRun) requireState(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) error {
	exists, err := infra.CheckStateBucket(ctx, c, spec.Project, spec.StateBucket)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w gs://%s", errNoState, spec.StateBucket)
	}
	return nil
}

// stateOutputs writes the backend config and reads the outputs: the part both readers share.
func (r *initRun) stateOutputs(ctx context.Context, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) (infra.InstallationOutputs, error) {
	backend, err := wd.WriteBackend(spec.StateBucket, infra.StatePrefixInstallation)
	if err != nil {
		return infra.InstallationOutputs{}, userErr("%v", err)
	}
	if err := t.Init(ctx, backend); err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	raw, err := t.Output(ctx)
	if err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	return infra.DecodeOutputs(raw)
}

// carryBakeAnswer writes the answer this run was given about baking into the
// local config it is about to write (IS7, D1901) — the wizard's question, or
// --bake-repos — and returns whether there was an answer to carry.
//
// Two writers call it, and they have to agree. One is writeConfig, for a run
// that reaches its installation. The other is init_project.go's pauseBecause,
// which writes the local config of the first run that pauses for billing — and
// that run never reaches writeConfig, because the Project stage is before
// Installation (init_stages.go). An answer carried only by writeConfig would be
// lost for good on that path: the rerun reads a config, so the wizard asks it
// nothing, and an absent key means yes — a person who answered no would get
// baking on, with no question ever again.
//
// It is written because only a written value can carry a no: the value is what
// the same run's policy stage publishes (init_policy_publish.go reads the file
// through lc, which writeConfig moves to next at its end).
func (r *initRun) carryBakeAnswer(next *localcfg.Config) bool {
	if !r.o.bakeReposChanged {
		return false
	}
	answer := r.o.bakeRepos
	next.BakeRepos = &answer
	return true
}

// carryRigorAnswer writes the wizard's rigor answer into the local config the
// run is about to write (task W of docs/rigor-command/implementation-plan.md;
// D900) — the question's answer, or --rigor.
//
// It is written because the answer is a person's, given once, and the two
// writes are stages apart: this file is written by the Installation stage, and
// the Layer stage that writes the mode into the project layer comes after the
// Repository stage. A run that fails or stops in between would otherwise lose
// the answer for good — the config it left means the next converge is not a
// first run, so the wizard asks nothing and --rigor is refused by name
// (setupRigorRefusal), and the project runs the built-in pro until the person
// finds `fugaro rigor set`. The Layer stage reads the key and clears it once
// the layer file carries the mode (init_layer_stage.go), so what a later run
// writes is the owner's `fugaro rigor set` and never this answer again.
func (r *initRun) carryRigorAnswer(next *localcfg.Config) {
	if r.o.rigor == "" {
		return
	}
	next.RigorPending = r.o.rigor
}

// writeConfig writes the local config from the installation's outputs and
// the flags, keeping everything else (repos, the legacy registry, the
// endpoints) and dropping build.service_account. It shows the diff first,
// and backs up the file it replaces. A diff is confirmed by the apply's
// confirmation (confirmed), else it asks on its own.
func (r *initRun) writeConfig(ctx context.Context, lc *localcfg.Config, spec infra.InstallationSpec, outs infra.InstallationOutputs, path string, old []byte, confirmed bool) error {
	if outs.ProjectName != "" && outs.ProjectName != lc.Name {
		return userErr("the installation's project name is %s, but the project config names %s; it isn't rewritten (renaming isn't supported, design §2.5)", outs.ProjectName, lc.Name)
	}
	r.res.Outputs = &outs
	r.projects.retry()
	// An earlier step of this run (the catalog guard, the default profile) may
	// have rewritten the file since it was read: build on its bytes, or the
	// write would drop that edit and the stale-write check would refuse it.
	if old != nil {
		if cur, moved, err := configMoved(path, old); err == nil && moved {
			if fresh, err := localcfg.ParseJoined(cur); err == nil && fresh.GCPProject == lc.GCPProject {
				fresh.FillLike(lc) // the later stages plan from it
				r.keepInstalledLists(fresh, lc)
				if r.agentPub != nil {
					fresh = r.agentViewOf(fresh)
				}
				if fresh.ImageSource == "" {
					fresh.ImageSource = lc.ImageSource // the run's fill (setup) is not in the file yet
				}
				*lc, old = *fresh, cur
			}
		}
	}
	next := *lc
	carried := r.carryBakeAnswer(&next)
	r.carryRigorAnswer(&next)
	if outs.RunsBucket != "" {
		next.RunsBucket = outs.RunsBucket
	}
	next.RegistryHost = outs.RegistryHost
	next.SetupPending = ""
	next.BudgetPending = nil
	next.LogView = outs.LogView
	next.Terraform.StateBucket = spec.StateBucket
	r.listsWritten = r.listsWritten || r.o.operatorsChanged || r.o.adminsChanged
	if r.o.operatorsChanged {
		next.Terraform.Operators = slices.Clone(spec.Launchers)
	}
	if r.o.adminsChanged {
		next.Terraform.Admins = slices.Clone(spec.Operators)
	}
	if r.appliedRoster != nil {
		next.Terraform.Operators, next.Terraform.Admins = slices.Clone(r.appliedRoster.Launchers), slices.Clone(r.appliedRoster.Operators)
	}
	if r.o.alertEmailChanged {
		next.Terraform.AlertEmail = r.o.alertEmail
	}
	if r.o.baseImageChanged {
		next.BaseImages = maps.Clone(next.BaseImages)
		if next.BaseImages == nil {
			next.BaseImages = map[string]string{}
		}
		for _, v := range r.o.baseImages {
			kind, ref, err := localcfg.ParseBaseImageFlag(v)
			if err != nil {
				return userErr("%v", err)
			}
			next.BaseImages[kind] = ref
			if n := localcfg.BaseImageNameKind(ref); n != kind {
				r.warn(fmt.Sprintf("--base-image %s names an image whose repository is not fugaro-%s: make sure it is the %s base image", v, kind, kind))
			}
		}
	}
	next.Build.ServiceAccount = ""
	// The credentials service, from the installation's own record: the
	// module's output carries the service's URL once the run has filled the
	// audience (init_stages.go's fillCredentialsAudience), and this is what
	// puts it in the local config — and so in the published one — for `fugaro
	// run` to hand to a job. An installation whose outputs carry no service
	// (an installation whose deploy could not happen, or one whose block the
	// owner deleted) clears the block: the URL it named is not a service that
	// exists any more, and a launch that carried it would put a dead address
	// on a job.
	//
	// It is set from the OUTPUTS and not from a flag: there is no way for a
	// person to write this value by hand, because there is no way for them to
	// know it (Cloud Run's URL carries the project number).
	next.CredentialsService = credentialsServiceBlock(outs.CredentialsService)
	r.readFromCloud("credentials_service", "intake")
	// The intake's own address, from the installation's own record too
	// (docs/intake-standalone, D3770): the module's `intake` output carries the
	// URL Cloud Run assigned the service, and this record is where `fugaro
	// secrets` reads it. It is set from the OUTPUTS and not from a flag for the
	// service's own reason above — only the deployment knows the address. It is
	// published with the project document (D4484), and each machine's converge
	// writes its own value here from the outputs (R5). An installation whose outputs carry no
	// intake clears the key: an address left for an intake that is gone is one
	// a person's token would be sent to for nothing.
	next.Intake = intakeBlock(outs.Intake)
	// The coordinator's opt-in, from the installation's own record as well:
	// an account in the outputs is an installation whose owner opted in, and
	// a config that did not say so would plan its removal on the next run.
	// It is never cleared here; turning the coordinator off is the owner's
	// edit of this key, and the next run's plan shows the removal.
	if outs.CoordinatorServiceAccount != "" {
		next.Terraform.Coordinator = true
	}
	// The verifier account (CSR14): the address of the account the
	// installation's own module creates, written here — and not read from an
	// output — so that the SAME run's policy stage publishes a node that names
	// it and the installation root hands the service a list that admits it. The
	// address is a fact of the configuration, because the module's account ID
	// is a literal (infra.VerifierAccountID): that is what lets one ordinary
	// `fugaro update` create the account, name it for the service and publish
	// it, with no output to read back and no second run nobody was told to
	// make (CLAUDE.md's HARD RULE).
	//
	// It is written ONLY when nothing anywhere names a verifier — the local
	// config is silent and the published node names none — which is the state
	// the module's default is for. A config that states a list keeps it, the
	// owner's `[]` included (the keep rule, localcfg.VerifierAccountsEffective):
	// otherwise an update from a machine whose config merely predates the key
	// would replace the list another machine set, and an owner's clear would be
	// undone by the next run.
	//
	// It is written on EVERY installation, and that is deliberate. The state
	// this write must serve is the run that deploys the credentials service,
	// and that run cannot be told apart from the others here: the installation
	// stage writes this config before its own apply has created the account, so
	// a gate on the service (its block, its outputs) would leave the run's own
	// apply creating the account while the node still named nobody — the second
	// run nobody was told to make (CLAUDE.md's HARD RULE). What the
	// unconditional write costs is a name on an installation whose block the
	// owner deleted: no service reads it and no caller can be admitted by it
	// while the service does not exist, and the block's return turns it into
	// the account it named all along.
	verifiers, err := r.effectiveVerifiers(ctx, lc)
	if err != nil {
		return err
	}
	if verifiers == nil {
		next.VerifierAccounts = &[]string{infra.VerifierAccountID + "@" + lc.GCPProject + ".iam.gserviceaccount.com"}
		r.verifierDerived = true
	}
	if r.mutate != nil {
		r.mutate(&next)
	}
	switch {
	case r.o.schedulerRegion != "":
		next.SchedulerRegion = r.o.schedulerRegion
	case next.SchedulerRegion == "":
		sr, err := gcp.SchedulerRegion(next.Region)
		if err != nil {
			return userErr("%v", err)
		}
		next.SchedulerRegion = sr
	}
	if err := r.writeLocalConfig(&next, path, old, confirmed); err != nil {
		return err
	}
	forgetSharedAddress(configuredCredentialsServiceURL(&next))
	if carried {
		// The switch answers what the next build does, not what the images
		// that exist did: the reader of the answer is owed that
		// (noteBakeRebuild, setup.go).
		r.noteBakeRebuild()
	}
	// The engine's own view of the local config follows the file it just
	// wrote, the way init_images.go's does after the pin: the stages that run
	// after this one — the policy stage, the layer stage — read this struct,
	// and a value written here that they could not
	// see would be one the same run contradicted. It is what makes the
	// verifier account above reach the published node in the run that writes
	// it (effectiveVerifiers reads this struct through the policy stage's
	// own read of it).
	*lc = next
	// The file just replaced is half of what the policy stage's plan is made of,
	// and the plan the stage holds was made in the read-only preview pass, before
	// any of this: the members this write has just moved are not in it. The
	// verifier account's address (CSR14) is the one that made the difference
	// visible — it is written here for the first time on an installation whose
	// config predates the key — and the node a stale plan publishes is one the
	// stage's own Verify refuses ("the published policy was written but still
	// does not carry what the local config states"), which is the second run
	// nobody was told to make. The rules stage drops the same read after its own
	// deploy, for the same reason (init_rules_stage.go): the stage re-plans at
	// its own check, which the loop makes right before it applies.
	if r.policyStage != nil {
		r.policyStage.forget()
	}
	// The workspace stage's plan is made of the same file, and the same write
	// gives it the database the config did not name a moment ago: its own
	// comment says the rest (update_workspace.go).
	if r.workspaceStage != nil {
		r.workspaceStage.forget()
	}
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
		*lc = next // the publish can have merged another publisher's keys into it
	}
	return nil
}

// credentialsServiceBlock is the local config's credentials_service block for
// an installation whose outputs carry s: nil when they carry none.
//
// The URL is the one field, and the block is nil rather than empty when the
// installation has no service, because the block's PRESENCE is what `fugaro
// run` reads as "this installation has one" — an empty block would put an
// empty variable on a job, which the runner reads as set (the runner's own
// check is `url == ""`, so an empty value is "no service" there, but the
// provider gate in internal/gitprov reads presence) and which the config
// loader refuses in the first place.
func credentialsServiceBlock(s *infra.CredentialsService) *localcfg.CredentialsService {
	if s == nil || s.URL == "" {
		return nil
	}
	return &localcfg.CredentialsService{URL: s.URL}
}

// intakeBlock is the local config's intake block for an installation whose
// outputs carry s: nil when they carry none, the way credentialsServiceBlock
// is for the service beside it (docs/intake-standalone, D3770).
//
// The URL is the one field, and the block is nil rather than empty when the
// installation has no intake, because the loader refuses a block with no url
// rather than reading it as "no intake" (R8): the block's presence is what
// says an installation has one, and a caller would otherwise mint a token for
// an audience that is no address. The value is not held to R8's shape here:
// the write below parses the config before it writes it, which is the one rule
// for both this block and the service's, and that refusal is what keeps one
// bad output from leaving a file every later command would refuse.
func intakeBlock(s *infra.IntakeService) *localcfg.IntakeService {
	if s == nil || s.URL == "" {
		return nil
	}
	return &localcfg.IntakeService{URL: s.URL}
}

// publishSharedConfig publishes the shared config after the local config is
// written. A failure only warns: the installation works without it. During
// `fugaro update` it only notes that one is owed: flushShared publishes once.
func (r *initRun) publishSharedConfig(ctx context.Context, lc *localcfg.Config) {
	if r.deferShared {
		r.sharedOwed, r.sharedAsked = true, true
		return
	}
	r.publishSharedNow(ctx, lc)
}

// flushShared is the one publish of an update, of the local config as the file
// holds it: never the engine's in-memory copy, which can carry views no stage
// wrote. It runs for a failed or cancelled update too.
func (r *initRun) flushShared(ctx context.Context) {
	if !r.sharedOwed {
		return
	}
	r.sharedOwed, r.deferShared = false, false
	// A run answered "no" publishes only what a step it did take asked for.
	if !r.sharedAsked && r.cmd != nil && r.cmd.Annotations[answeredNo] != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if lost := r.leaseHeld(ctx); lost != nil {
		r.sharedOutcome = "not published: another update took over"
		return
	}
	path := cmp.Or(r.res.Config, r.sharedPath)
	if path == "" {
		return
	}
	lc, err := localcfg.Load(path)
	switch {
	case errors.Is(err, localcfg.ErrMissing):
	case err != nil:
		r.warn("could not publish the shared config: " + err.Error())
		r.sharedOutcome = "not published: " + report.Short(oneLineCLI(err.Error()))
	default:
		r.res.Config = path
		r.sharedOutcome = r.publishSharedNow(ctx, lc)
	}
}

// publishSharedNow publishes lc and says how it ended: published, unchanged or
// not published with why.
func (r *initRun) publishSharedNow(ctx context.Context, lc *localcfg.Config) string {
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
		fmt.Fprintf(r.w, "note: the shared config was not published: %s; run "+r.o.doorProgram()+" --publish-config in your own terminal\n", initflow.AgentRefusal(m))
		return "not published: a coding agent's session"
	}
	unchanged, why := false, "skipped"
	ctx = context.WithValue(withConfigPin(ctx, r.pin), sharedUnchangedKey{}, &unchanged)
	before, _ := lc.Marshal()
	written, publishedOptIn, err := publishSharedWarn(ctx, lc, func(m string) {
		why = m
		r.warn(m)
		if m == pinMovedLine {
			r.owe(pinMovedTodo)
		}
	})
	if err != nil {
		r.warn("could not publish the shared config: " + err.Error() + " (teammates will need fugaro setup until it is published)")
		return "not published: " + report.Short(oneLineCLI(err.Error()))
	}
	after, _ := lc.Marshal()
	moved := movedProjectKeys(before, after)
	if r.lc != nil && lc != r.lc && lc.ProjectConfigGeneration != "" {
		r.lc.ProjectConfigGeneration = lc.ProjectConfigGeneration
		r.lc.TakeProjectKeys(lc, moved)
	}
	if len(moved) > 0 {
		r.policyStage.forget() // its plan read the values before the merge
		if r.workspaceStage != nil {
			r.workspaceStage.forget()
		}
	}
	if written {
		if !unchanged {
			fmt.Fprintf(r.stageDetail(), "published the shared config to %s/%s\n", lc.BucketURL(), infra.SharedConfigObject)
		}
		// r.res.Config is the file writeLocalConfig wrote immediately before this
		// publish, which is the file whose copy of the fact follows it (R15).
		r.refreshLocalOptIn(r.res.Config, publishedOptIn)
	}
	switch {
	case !written:
		return "not published: " + report.Short(strings.TrimPrefix(why, "not publishing the shared config: "))
	case unchanged:
		return "unchanged"
	}
	return "published"
}

// refreshLocalOptIn rewrites this machine's own copy of the batch block's opt-in
// fact from the one a publish has just left in the runs bucket (R15). The
// published object is the installation's copy of the fact and this file's is one
// machine's, so after a publish the two hold the same value: a file that says
// `in` while the installation withdrew — or the reverse — follows the published
// copy here, which is how the window O19 describes closes on this machine
// without its person doing anything. The field is written as the value the
// published block carries, "" included: an absent fact is a state of its own and
// not a withdrawal (C1, D3111), and a machine's copy of the fact is never the
// authority (R15), so a stray local value is dropped the same way a stale one is
// replaced. What is written is the file's ordinary write — the diff, the backup,
// no question: the publish this belongs to is what the person asked for — and a
// file already holding the value is not written at all.
//
// A machine with no batch block of its own is left alone: it has stated no fact,
// and writing one into its file would be the publish inventing an opt-in nobody
// wrote (BR18 owns the block a selection writes). A file that cannot be read or
// parsed is left alone too: the publish itself has succeeded, and this is the
// file's copy following it, never a reason to fail the command that asked for it.
func (r *initRun) refreshLocalOptIn(path, publishedOptIn string) {
	if path == "" {
		return
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil || cur.Batch == nil || cur.Batch.OptIn == publishedOptIn {
		return
	}
	next := *cur
	block := *cur.Batch
	block.OptIn = publishedOptIn
	next.Batch = &block
	if err := r.writeLocalConfig(&next, path, old, true); err != nil {
		r.warn("the local config's batch opt-in was not refreshed: " + err.Error())
	}
}

// updateResolved is the door's resolved-issues step (update_resolved.go,
// T-RU5), and it is the last thing an update that converged does with the
// installation: it records which two releases this update spans and prints
// what this release fixes about the project's filed issues.
//
// It sits here, beside publishSharedConfig and after the loop rather than at
// the door, because of the one thing it owes that the offer beside it does
// not: the --json document. --json prints initResult the moment the converge
// ends (printResult, from the loop's own outcome), so a step that added a
// field to it after the run had returned would add it to a document already on
// stdout. Everything else about it is built to be missed rather than felt (the
// hard rule): the run reaches here only with every stage applied and nothing
// left for the person, every failure inside it is a line not printed, and the
// pass it runs is bounded to twenty seconds.
func (r *initRun) updateResolved(ctx context.Context) {
	if !updateResolvedRuns(r.o) || len(r.res.LeftForYou) > 0 {
		return
	}
	// The bucket the run converged against, opened through the retry offer's
	// own seam: the question is the same one — which project did this run
	// converge, and where is its store — and a second seam would be a second
	// answer to it.
	b, err := updateRetryBucket(ctx, r.o.cloud, updateRetryProject(r.o, nil))
	if err != nil {
		return
	}
	defer func() { _ = b.Close() }()
	r.res.ResolvedIssues = r.printResolvedIssues(ctx, b)
}

// keepNewerGeneration stops a write built from a copy pinned before a publish
// from putting the older project_config_generation back over the file's (D4453).
// A copy with no readable generation takes the file's.
func keepNewerGeneration(next *localcfg.Config, old []byte) {
	if old == nil {
		return
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return
	}
	have, err1 := strconv.ParseInt(cur.ProjectConfigGeneration, 10, 64)
	mine, err2 := strconv.ParseInt(next.ProjectConfigGeneration, 10, 64)
	if err1 == nil && (err2 != nil || have > mine) {
		next.ProjectConfigGeneration = cur.ProjectConfigGeneration
	}
}

// keepInstalledLists gives fresh, a new read of the file, the installation's lists
// lc holds while the roster is unread: writeLocalConfig leaves them out of the file.
func (r *initRun) keepInstalledLists(fresh, lc *localcfg.Config) {
	if r.rosterUnread {
		fresh.Terraform.Operators, fresh.Terraform.Admins = lc.Terraform.Operators, lc.Terraform.Admins
	}
}

// writeLocalConfig writes next to path, showing the diff first and backing
// up the file it replaces. A diff is confirmed by an apply's confirmation
// (confirmed), else it asks on its own. An unchanged file isn't written, and a
// file that moved since the run read it is refused rather than overwritten: the
// swap is what keeps another process's edit — a hand-run `fugaro routing set`
// among others — from being discarded by a write built on the older copy.
func (r *initRun) writeLocalConfig(next *localcfg.Config, path string, old []byte, confirmed bool) error {
	if path == "" {
		// A shared selection has no file; never write to an empty path.
		return userErr("there is no local config file to write (a shared config has none): run fugaro setup to create your own local config")
	}
	// Every write of the local config converges the craft keys first, so
	// `fugaro update` is the whole migration and no other command is one: it
	// adds the credentials and crafts the older account keys name
	// (init_craft_migrate.go). It runs on the config about to be written —
	// after the rest of this run's own changes — and adds nothing to a config
	// that already holds them, so nothing is written twice. What it could not
	// convert is printed where this run reports on the file — with the write,
	// or under the line saying the file is already current — and never before
	// the confirmation: the notes describe the file as it now is, and a config
	// the migration converted whole has none.
	migrationNotes := migrateCraftKeys(next)
	// The document the run read: both halves joined, which is what next was
	// built from; old is kept as the caller read it for the swap below.
	readOld := old
	if old != nil {
		cur, err := localcfg.ReadConfigFile(path)
		if err != nil {
			return userErr("re-reading %s before writing it: %v", path, err)
		}
		old = cur
	}
	keepNewerGeneration(next, old)
	file := *next
	if r.rosterUnread && old != nil {
		// The installation's lists are this run's alone: in the file they would read
		// as this machine's edit, and the next publish would send them.
		cur, err := localcfg.ParseJoined(old)
		if err != nil {
			return userErr("re-reading %s before writing it: %v", path, err)
		}
		if !r.o.operatorsChanged {
			file.Terraform.Operators = cur.Terraform.Operators
		}
		if !r.o.adminsChanged {
			file.Terraform.Admins = cur.Terraform.Admins
		}
	}
	data, err := file.Marshal()
	if err != nil {
		return err
	}
	if r.agentPub != nil && old != nil {
		if data, err = r.agentMinimalWrite(old, data); err != nil {
			return err
		}
	}
	if _, err := localcfg.ParseJoined(data); err != nil {
		return userErr("the new local config: %v", err)
	}
	// What the next read returns, so the comparison and the diff below see the
	// document as the two files will hold it.
	if data, err = localcfg.CanonicalConfig(path, data); err != nil {
		return userErr("the new local config: %v", err)
	}
	r.res.Config = path
	if old != nil && bytes.Equal(old, data) {
		if err := r.splitOneFile(path, old); err != nil {
			return err
		}
		fmt.Fprintf(r.stageDetail(), "The local config %s is up to date.\n", path)
		// The keys the migration cannot convert are named here too: the file is
		// current and still holds them, so they are a state of the file and not
		// a change this run would make. A converged config has no note at all
		// (migrateCraftKeys), so this says nothing about one.
		for _, note := range migrationNotes {
			fmt.Fprintf(r.stageDetail(), "note: %s\n", note)
		}
		return nil
	}
	// The compare-and-swap every other writer of these bytes makes
	// (applySettingsEdit): a file that moved since the bytes this run read it
	// from is one another process edited, and the whole config below was built
	// from this run's own copy — so writing it would discard that edit with no
	// line, which is the loss the owner reported on 2026-12-06 (a
	// `fugaro routing set` entry gone under a converge's write). The edit is the
	// person's and the run repeats: the refusal leaves the file as it is and
	// names the one thing to do. A creation (old == nil) has nothing to compare
	// against and nothing to lose.
	if old != nil {
		if _, moved, err := configMoved(path, readOld); err != nil {
			return userErr("re-reading %s before writing it: %v", path, err)
		} else if moved {
			return userErr("%s changed since this run read it: nothing was written; repeat the command", path)
		}
	}
	// The retired repository account list (T9, D3806): the write below drops it
	// because localcfg.Repo no longer carries the field, and the update owes the
	// owner one line for the credential it removed. It is the update door's own
	// line — every other door writes the file as it always has — and it is said
	// only when the bytes being replaced still carried the key, so a second
	// update over the file is silent.
	if r.o != nil && r.o.doorName() == updateDoor.name {
		if note := dropRepoAccountsNote(old); note != "" {
			fmt.Fprintln(r.w, note)
		}
	}
	// Where the diff goes: it is the account of the write and, where a question
	// is really asked, the question's own content. A run that asks nothing —
	// an answered confirmation, and the gate that stands in for one — keeps it
	// in the log, because the terminal of an update owes a person one line per
	// write and not a wall of YAML (D1354, and the same reason stageDetail
	// exists for every other step): what the file gained is still there to read
	// in the log and in --json.
	diff := r.configWriteAccount()
	if !confirmed && !(r.gateStandsIn() && r.conditions().Agent != "") {
		diff = r.w
	}
	fmt.Fprintf(diff, "The local config %s changes:\n%s", path, lineDiff(string(old), string(data)))
	if !confirmed {
		// The gate stands in for this write where the session is a coding
		// agent's: the file is this machine's own record of what the run
		// converged and not a cloud write, so the session the gate opened the
		// run for writes it and reads the sentence for that reader
		// (initflow.AgentProceeded) — the refusal askOrdinary gives a marked
		// session is for the cloud writes beside this one. Every other session
		// keeps the confirmation it has always had: the person at their own
		// terminal, and the pipe or --json run nobody is at, which the gate
		// never answers for.
		//
		// The step names the write and not a pending action (the run asks
		// nothing, docs/no-prompt-policy): the sentence sits under the diff a
		// person reads, it is the note of the step the gate stands in for, and
		// in the refusing session the undone clause below names what was left.
		what := "the local config " + path + " written as shown"
		if c := r.conditions(); r.gateStandsIn() && c.Agent != "" {
			r.willDo(what)
			fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.AgentProceeded(c.Agent))
		} else if err := r.confirmOrdinary(what, "the local config was not changed", ""); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return userErr("%v", err)
	}
	if old != nil {
		backup, err := backupConfigFile(path, time.Now())
		if err != nil {
			return userErr("backing up the local config: %v", err)
		}
		r.res.Backup = backup
		fmt.Fprintf(r.configWriteAccount(), "backed up the old local config to %s\n", backup)
	} else if err := backupStrayLocalHalf(path, time.Now()); err != nil {
		return userErr("backing up %s: %v", localcfg.LocalHalfPath(path), err)
	}
	if err := localcfg.WriteConfigFile(path, data); err != nil {
		return userErr("writing the local config: %v", err)
	}
	r.noteLocalWrite(old, data)
	fmt.Fprintf(r.stageDetail(), "wrote %s\n", path)
	for _, note := range migrationNotes {
		fmt.Fprintf(r.stageDetail(), "note: %s\n", note)
	}
	if old == nil {
		r.noteSecondProject()
	}
	return nil
}

// splitOneFile moves the local keys a one-file config still holds inline into
// the local half, so an update that changes nothing else leaves none in the
// project file (D4689). The joined bytes are unchanged, so it asks nothing: no
// cloud write is made.
func (r *initRun) splitOneFile(path string, joined []byte) error {
	c := r.conditions()
	// A marked session may write the file only where the gate stands in, as
	// writeLocalConfig requires; otherwise it could not write a changed one.
	if c.Agent != "" && !r.gateStandsIn() {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return userErr("reading %s: %v", path, err)
	}
	project, _, err := localcfg.SplitLocal(raw, localcfg.IsLocalKey)
	if err != nil || bytes.Equal(raw, project) {
		return nil
	}
	if _, err := backupConfigFile(path, time.Now()); err != nil {
		return userErr("backing up the local config: %v", err)
	}
	if err := localcfg.WriteConfigFile(path, joined); err != nil {
		return userErr("writing the local config: %v", err)
	}
	if c.Agent != "" {
		fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.AgentProceeded(c.Agent))
	}
	fmt.Fprintf(r.stageDetail(), "split local keys into %s\n", localcfg.LocalHalfPath(path))
	return nil
}

// noteSecondProject says, once a new project config is written beside
// another project, set up or joined here, what that means for commands run
// outside a checkout.
func (r *initRun) noteSecondProject() {
	names, err := localcfg.KnownProjects(os.Getenv)
	if err != nil || len(names) < 2 {
		return
	}
	if def, err := localcfg.ReadDefaultProject(os.Getenv); err == nil && slices.Contains(names, def) {
		fmt.Fprintf(r.w, "note: commands outside a checkout use your default project %s; pass --project <name> for another\n", safetext.Field(def))
	} else {
		fmt.Fprintln(r.w, "note: two project configs now exist; commands outside a checkout need FUGARO_PROJECT=<name> or --project <name> (a checkout's fugaro.yaml project: selects by itself)")
	}
}

// configMoved reports whether the project config at path is no longer the
// joined document a run read as old; cur is what is on disk now.
func configMoved(path string, old []byte) (cur []byte, moved bool, err error) {
	if cur, err = localcfg.ReadConfigFile(path); err != nil {
		return nil, false, err
	}
	return cur, !bytes.Equal(old, cur), nil
}

// reloadOld brings the run's base to the joined file after a step wrote it, so
// the run's later write does not take the file as changed behind its back.
func (e *initEngine) reloadOld() {
	if e.old == nil || e.path == "" {
		return
	}
	if joined, err := localcfg.ReadConfigFile(e.path); err == nil {
		e.old = joined
	}
}

// backupStrayLocalHalf keeps a local half that has no project file beside it:
// a creation writes both halves, and would replace it unseen.
func backupStrayLocalHalf(path string, now time.Time) error {
	lp := localcfg.LocalHalfPath(path)
	local, err := os.ReadFile(lp)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = backupFile(lp, local, now)
	return err
}

// backupConfigFile backs up the project file as it is now and, when there is
// one, its local half; the name returned is the project file's.
func backupConfigFile(path string, now time.Time) (string, error) {
	own, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	backup, err := backupFile(path, own, now)
	if err != nil {
		return "", err
	}
	lp := localcfg.LocalHalfPath(path)
	if local, err := os.ReadFile(lp); err == nil {
		if _, err := backupFile(lp, local, now); err != nil {
			return "", err
		}
	}
	return backup, nil
}

// backupFile writes old next to path as path.bak-<UTC timestamp>, mode
// 0600, never over an existing file.
func backupFile(path string, old []byte, now time.Time) (string, error) {
	base := path + ".bak-" + now.UTC().Format("20060102T150405Z")
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(old); err != nil {
			f.Close()
			return "", err
		}
		if err := f.Close(); err != nil {
			return "", err
		}
		// A removal that fails costs a line, never the write the backup guards.
		for _, w := range pruneBackups(filepath.Dir(path), filepath.Base(path)) {
			fmt.Fprintln(os.Stderr, "warning: "+w)
		}
		return name, nil
	}
}

// writeFileAtomic replaces path with data (mode 0600) through a rename, so
// a failed write never leaves half a config. A symlinked path is written
// through: its target is replaced and the link stays.
//
// The mode is the POSIX half of what keeps the config to its owner, and the
// config is worth keeping: it can carry a budget's firebase_api_key (the
// Budget block in internal/localcfg), and backupFile's copy of the same bytes
// is 0600 for the same reason. It is not claimed to protect them on Windows:
// Go's os.Chmod there sets the read-only attribute and nothing else, so what
// keeps another local user out of the file is the ACL of the directory it
// sits in. **D12 (file modes) is open** in docs/windows-cli/reconciliation.md,
// the Windows CLI gets its release in **Slice 5**, and docs/windows-cli/README.md
// records that a Windows release must not ship without that decision. The long
// form of this note is at the deployer credential in internal/cli/managed_apply.go.
func writeFileAtomic(path string, data []byte) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// lineDiff shows the lines of a that b drops (-) and adds (+), in order,
// from their longest common subsequence.
func lineDiff(a, b string) string {
	x, y := splitLines(a), splitLines(b)
	// lcs[i][j] is the LCS length of x[i:] and y[j:].
	lcs := make([][]int, len(x)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			i, j = i+1, j+1
		case j < len(y) && (i == len(x) || lcs[i][j+1] >= lcs[i+1][j]):
			out.WriteString("  + " + y[j] + "\n")
			j++
		default:
			out.WriteString("  - " + x[i] + "\n")
			i++
		}
	}
	return out.String()
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// installationFenceRecorded is whether the installation's own tfvars record the
// managed deployer's fence: the document the workdir holds as this run finds
// it, read before anything prepares that workdir. It is the INSTALLATION's
// record of the fourteen and not the project's mode.
//
// That distinction is the whole point of reading it. Removing the two marks
// that make a project managed (docs/managed-projects/spec.md §10.1, "What makes a project
// managed") does not touch the fourteen the installation holds, and this
// document goes on recording them, because prepare's carry never drops the key.
// A rollback decided from the live creation fact alone would therefore let
// exactly the owner the refusal is written for walk past it — marks off,
// `--forget`, and the state removal takes the fence out of Terraform's state
// while it stays live in the project.
//
// The read is of the file on disk, and it is made where it is so that the
// refusal it decides leaves the file where it is: the preparation that follows
// deletes every file of the earlier run, and a refusal that deleted this one
// would leave the next attempt nothing to be refused from. The error it returns
// is the run's, not a refusal: a document that cannot be read is not a document
// that does not record the fence.
func installationFenceRecorded(lc *localcfg.Config) (bool, error) {
	dir, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return false, userErr("%v", err)
	}
	vars, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		return false, userErr("%v", err)
	}
	recorded, err := infra.ManagedDeployerScopedRecorded(vars)
	if err != nil {
		return false, userErr("%v", err)
	}
	return recorded, nil
}

// The two subjects managedForgetRefusal's sentence opens with, one per record.
// Each is a format string whose %s is the project, because the sentence names
// the installation in its own clause ("… and proj-1234's installation holds …").
const (
	// holdsFenceRecorded: the installation's own document carries the key.
	holdsFenceRecorded = "%s's installation holds the managed deployer's fence"
	// holdsFlaggedManaged: the project's label and marker are what answered.
	holdsFlaggedManaged = "%s is flagged managed, and the managed deployer's fence belongs to its installation"
)

// managedForgetRefusal is the sentence `fugaro update --forget` stops with for
// an installation that holds the managed deployer's fence: the rollback is not
// that installation's command, and what it names instead is the owner's work.
//
// Why it is refused rather than run, and why no flag gets past it: the
// installation's own resources include the fence — seven scoped roles and their
// seven conditioned bindings, created by the apply that converges a managed
// project — and the rollback's second phase is one `terraform state rm
// module.installation` over every address the installation holds. The fourteen
// would leave Terraform's state with the rest, live in the project and accounted
// for by nothing: the whole-project inventory the managed apply reads before it
// plans compares the live project with what the installation's states hold, so
// every later run of that project would find the fence unaccounted for, and a
// converge could not put it back — its plan creates roles that already exist.
//
// holds says which of the two records answered, in the sentence's own terms,
// because the two know different things. The installation's own document with
// the key in it knows the fence is the installation's (holdsFenceRecorded). The
// project's marks do not: `fugaro managed flag` writes the label and the marker
// without converging anything, so what they say is that the project is flagged
// managed and that its installation is the managed path's — whose apply is the
// one that converges the fence — and not that the fence is live in the state.
// The sentence holds either way: the fence leaves Terraform's state with the
// rest "wherever the installation holds it".
//
// why names the record that said so, since only one of them is always there to
// answer: the installation's own tfvars, read by the door before anything
// prepares the workdir, or the project's two marks, read by the same door
// through setupCloud (Task 3.0's half: a project whose marks have come off still
// holds the fence, and a document that has lost the key still belongs to a
// project whose marks do not come off by themselves).
//
// The next step is deliberately spelled here rather than left to a document,
// and it is deliberately NOT "take the project out of managed mode": that is the
// undo of the mode, and it leaves the fence where it is — this refusal does not
// lift when the marks come off, because what it refuses is the fence's orphaning
// and not the project's mode. What an installation that holds the fence has is
// the owner's own work in the project, which is what the guide's rollback
// section says of everything the rollback leaves.
func managedForgetRefusal(project, holds, why string) error {
	return userErr("fugaro update --forget is the rollback of an installation from before managed projects, and %s — seven scoped roles and their seven conditioned bindings — so this run stops here: the rollback's second phase removes every address of the installation from Terraform's state, and the fence would leave it with them wherever the installation holds it — live in the project with nothing accounting for it (the inventory the managed apply reads before it plans would find it unaccounted on every later run) and no way to put it back, because a converge's plan creates roles that already exist. %s. The fence is written by the apply that creates the fourteen and carried forward by every run that rewrites the installation's settings, so it is the installation's and not a mode of the project: taking the project out of managed mode does not remove it, and no command of ours does. Nothing of the installation was read, planned or forgotten: not the state bucket, not its outputs, not a plan and not a state removal. What is left for an installation that holds the fence is the owner's own work in the project (docs/managed-projects/spec.md §10.2, \"Rolling back\")",
		fmt.Sprintf(holds, project), why)
}

// forget is the rollback: a guarded apply that turns the log isolation and
// registry cleanup off, then state rm of everything, each confirmed.
func (r *initRun) forget(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) error {
	// No managed installation reaches this function: both of its records are
	// asked at the run's door, before the workdir this one holds was prepared
	// at all, and either of them answering "managed" is a refusal
	// (runInit, installationFenceRecorded, managedScope,
	// managedForgetRefusal). The reason both are asked up there and not here is
	// that the preparation this engine is set up through rebuilds the tree, so
	// anything decided from it here would be decided after the installation's
	// own tfvars — one of the two records — had already been deleted.
	//
	// What is left here is the rollback of an installation that neither record
	// claims, which is the installation from before managed projects that
	// --forget is for.
	exists, err := infra.CheckStateBucket(ctx, c, spec.Project, spec.StateBucket)
	if err != nil {
		return initErr(err)
	}
	if !exists {
		return userErr("there is no state bucket gs://%s, so no installation state to forget", spec.StateBucket)
	}
	repos, err := infra.RepoStates(ctx, c, spec.StateBucket)
	if err != nil {
		return initErr(err)
	}
	if len(repos) > 0 {
		return userErr("the state bucket still holds repository state (%s; only *.tfstate objects count, not locks): run fugaro update --forget for each repository first", strings.Join(repos, ", "))
	}
	fs := infra.ForgetSpec(spec)
	// fs.ManagedDeployerScoped stays the zero value, and nothing is carried
	// back into it: the refusals at the door are the only answer an
	// installation that holds the fence gets from this command, so a run that
	// reaches this line belongs to a project neither record claims, and its
	// document (the one prepare rewrites) carries no key for the carry in
	// prepare to keep.
	backend, err := prepare(wd, fs, infra.Imports{}, nil, true)
	if err != nil {
		return err
	}
	if err := t.Init(ctx, backend); err != nil {
		return remote(err)
	}
	// The rollback keeps everything but the log isolation declared, the
	// adopted legacy registry included (it can't be deleted, and mustn't
	// be), so it takes adopt_legacy_registry from the state's outputs.
	raw, err := t.Output(ctx)
	if err != nil {
		return remote(err)
	}
	outs, err := infra.DecodeOutputs(raw)
	switch {
	case errors.Is(err, infra.ErrNoOutputs):
		return userErr("the state in gs://%s holds no installation, so there is nothing to forget", spec.StateBucket)
	case err != nil:
		return remote(err)
	}
	fs.AdoptLegacyRegistry = outs.LegacyRegistry != ""
	if _, err := prepare(wd, fs, infra.Imports{}, nil, true); err != nil {
		return err
	}
	changed, err := t.Plan(ctx, infra.PlanFile)
	if err != nil {
		return remote(err)
	}
	// The undelete command this rollback prints names the bucket's own
	// location, and an installation made before this mapping has its bucket in
	// `global` while the spec's own value is place.For's answer for the region
	// (R5, F10). So the location is read off the bucket before the apply
	// deletes it, with discovery's own listing and nothing else: this path
	// runs no discovery, and a read that fails — the Logging API is disabled,
	// say — leaves the spec's value rather than failing a rollback over a
	// message.
	bucketLoc := spec.LogBucketLocation
	if changed {
		plan, err := t.Show(ctx, infra.PlanFile)
		if err != nil {
			return remote(err)
		}
		r.planBlock(plan)
		if err := infra.CheckForgetPlan(plan); err != nil {
			return initErr(err)
		}
		if forgetDeletesLogBucket(plan) {
			if loc, err := infra.LogBucketWhere(ctx, c, spec.Project, spec.Names.Log.Bucket); err == nil && loc != "" {
				bucketLoc = loc
			}
		}
		if err := r.guard(ctx, c, plan, infra.ForgetAllowDelete(plan)); err != nil {
			return err
		}
		counts := infra.CountPlan(plan)
		r.res.Changes = &counts
		if err := r.confirm("rollback step 1 of 2: applies "+counts.String()+": deletes the log isolation (the _Default exclusion, the sink, the view and its grants, the log bucket) and turns registry cleanup off",
			"nothing was applied or forgotten"); err != nil {
			return err
		}
		if err := t.Apply(ctx, infra.PlanFile); err != nil {
			return remote(err)
		}
		r.res.Applied = true
		for _, rc := range plan.ResourceChanges {
			if slices.Contains(rc.Change.Actions, "delete") {
				r.res.Deleted = append(r.res.Deleted, rc.Address)
			}
		}
	} else {
		fmt.Fprintln(r.stageDetail(), "No changes: log isolation and registry cleanup are already off.")
	}
	if err := r.confirm("rollback step 2 of 2: removes every address from Terraform's state (terraform state rm module.installation); it destroys nothing",
		"the state still holds the installation"); err != nil {
		return err
	}
	if err := t.StateRm(ctx, "module.installation"); err != nil {
		return remote(err)
	}
	r.res.Forgotten = true
	fmt.Fprintln(r.w, "Terraform no longer manages the installation; nothing else was destroyed. Restore the backed-up local config and redeploy each job with the M4 binary.")
	if slices.Contains(r.res.Deleted, infra.LogBucketAddress) {
		r.res.Undelete = infra.LogBucketUndelete(spec.Project, bucketLoc)
		r.warn(fmt.Sprintf("the log bucket %s is now pending deletion for 7 days, and its ID can't be reused meanwhile; a migration retried within the week runs this first: %s",
			infra.LogBucket, r.res.Undelete))
	}
	return nil
}

// forgetDeletesLogBucket reports whether the rollback's plan deletes the
// installation's log bucket: the location its undelete command must name is
// read before the apply, so only a plan that deletes one is read for.
func forgetDeletesLogBucket(p *tf.Plan) bool {
	for _, rc := range p.ResourceChanges {
		if rc.Address == infra.LogBucketAddress && slices.Contains(rc.Change.Actions, "delete") {
			return true
		}
	}
	return false
}

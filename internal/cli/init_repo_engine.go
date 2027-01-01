package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/basepin"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/preflight"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// checkEnv refuses an environment that would point Terraform or the
// Google tools elsewhere (preflight.Environment, shared with fugaro
// doctor), and finds terraform. It prints the local config's warnings once
// it passes.
func (r *initRun) checkEnv(lc *localcfg.Config) (string, error) {
	if err := refuseHostileEnv(lc); err != nil {
		return "", err
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		return "", userErr("%s needs terraform (>= 1.9, < 2) on PATH: %v", r.o.doorProgram(), err)
	}
	r.tfBin = bin
	for _, w := range lc.Warnings() {
		r.warn(w)
	}
	// The prices this config writes below the marketplace's, in the same place
	// and for the same reason as its own warnings above: this is where the one
	// command the owner runs says what it read in their file, once, before the
	// stages that act on it. Nothing is refused — a price below the cheapest
	// endpoint the catalog prices the model at is the owner's to hold — and the
	// model_prices stage beside those stages is where the file's key names are
	// brought up to date (update_model_prices.go, SA4.2).
	for _, w := range modelPriceUndercuts(lc) {
		r.warn(w)
	}
	return bin, nil
}

func refuseHostileEnv(lc *localcfg.Config) error {
	for _, c := range preflight.Environment(os.Getenv, lc.GCPProject) {
		if !c.OK {
			return userErr("%s; %s", c.Problem, c.Fix)
		}
	}
	return nil
}

// gateTerraform refuses a missing or unsupported terraform. The doors that
// always run terraform ask it before the update lease, which is a cloud write.
func (r *initRun) gateTerraform() error {
	if r.o.printVars || r.o.publishConfig {
		return nil
	}
	if r.tfBin == "" {
		bin, err := exec.LookPath("terraform")
		if err != nil {
			return userErr("%s needs terraform (>= 1.9, < 2) on PATH: %v", r.o.doorProgram(), err)
		}
		r.tfBin = bin
	}
	_, err := r.terraformVersion()
	return err
}

// cosignOnPath is a variable so the hermetic runs, which verify through a fake,
// do not need a cosign binary.
var cosignOnPath = func() bool { return basepin.CosignPath() != "" }

// gateCosign refuses, before any write, a run that will verify the credentials
// service's image with no cosign on PATH: the service this machine's config
// records is then left out of the plan and the update fails mid-way. A run that
// resolves nothing (an agent's session, a development build, a tfvars already
// on this release's image) and a machine that never had the service pass.
func (r *initRun) gateCosign(lc *localcfg.Config) error {
	ver := releaseVersion()
	if ver == "" || (lc.CredentialsService == nil && lc.Intake == nil) || agentMarker(os.Getenv, r.stdinTerminal()) != "" || cosignOnPath() {
		return nil
	}
	if doc, _, err := installationCredentialsImage(lc); err == nil && doc != nil {
		if stale, err := servicesImageStale(ver, doc); err == nil && !stale {
			return nil
		}
	}
	fix := "install cosign"
	if runtime.GOOS == "darwin" {
		fix = "brew install cosign"
	}
	return userErr("%s verifies the credentials service's image and cosign is not on PATH: %s, then run it again; nothing was changed", r.o.doorProgram(), fix)
}

// runInitRepo onboards the repository of a checkout: its resources are
// adopted or created, its first images built and its jobs deployed, each
// step confirmed; then the local config records it.
func runInitRepo(r *initRun, args []string) error {
	cmd, o := r.cmd, r.o
	r.holdEarly = true
	defer r.flushEarly()
	defer func() { clear(r.appKeyMem) }()
	r.markTheUpdateReads()
	// The answers file, as on the converge (setup_answers.go): a --repo run
	// asks none of the wizard's questions, and the flags its answers fill are
	// refused by name rather than dropped (installationFlags).
	if err := r.applySetupAnswers(); err != nil {
		return err
	}
	// The place answer is settled exactly as on the converge, so the two doors
	// refuse a --location and a --region that disagree in one sentence
	// (settleLocation). A --repo run refuses --location by name below either
	// way: it creates no installation, so it has no place to choose.
	if err := o.settleLocation(); err != nil {
		return err
	}
	if o.checkApp {
		if err := refuseAppKeyReadInAgent(os.Getenv, checkGitHubAppFlag); err != nil {
			return err
		}
	}
	if err := o.checkRepo(); err != nil {
		return err
	}
	if !o.printVars {
		if err := refuseHTTP2Debug(os.Getenv); err != nil {
			return err
		}
	}
	// The run's own account, opened before anything can print (CL5b): this door
	// converges one root, and its Terraform output is the same flood the
	// converge keeps in a log — two init banners, a line per resource
	// refreshed, and Terraform's whole plan — which the owner met at the
	// terminal on 2026-11-24. The reporter is the converge's, so the two doors
	// cannot disagree about colour, about the log or about what reaches the
	// screen (D1352); the step line for the repository and the refusal a person
	// reads are this door's own, because there is no converge loop here to
	// print one (planBlock, guard).
	r.repoDoor = true
	r.rep, r.repLog = convergeReporter(cmd, o.doorName(), r.repoRedaction)
	r.flushEarly()
	if r.repLog != nil {
		defer func() { _ = r.repLog.Close() }()
	}
	return r.repoEngine(cmd.Context(), repoDir(args), "", false)
}

// repoDir is the checkout `--repo` acts on: its PATH argument, else the working
// directory. One function so the fence and the run it fences resolve the same
// checkout (update_stamp_guard.go).
func repoDir(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return "."
}

// repoRedaction is what a --repo run's log is redacted with, read at each line
// (F6): the values the process held from the start (secretsHeld), and the
// GitHub App key this run typed — the one secret the repository door reads,
// which the pre-check signs with and which is cleared when the run ends. The
// converge's own list is initEngine's slots; this door has no engine, so its
// list is the run's own and holds the same two things.
func (r *initRun) repoRedaction() []string {
	vals := slices.Clone(secretsHeld())
	if len(r.appKeyMem) > 0 {
		vals = append(vals, heldValues(r.appKeyMem)...)
	}
	return vals
}

// billableBuildLeft is the left-for-you for a billable first image build: the
// step that is money, and the one thing repoEngine leaves when the build's
// typed confirmation cannot be had. It is one function because it is one
// prompt, in two wordings that differ only in which command starts it:
// embedded is the converge's repository stage (the checkout), false is
// fugaro update. Both are LeftPrompt, and that is the point — the person
// types the project's name at the build's own prompt, and there is nothing to
// paste that would do it for them. The confirmation matrix
// (setup_refusals_test.go) calls this too, so a change here moves it there.
func billableBuildLeft(embedded bool, door string) initflow.Left {
	if embedded {
		return promptLeft(initflow.Repository, "in the checkout, run the command below: it asks you nothing and builds the images (the first build is billable)", door)
	}
	return promptLeft(initflow.Repository, "run the command below: it asks you nothing and builds the images (the first build is billable)", door, "--repo")
}

// repoEngine is update's engine for the checkout at dir. The converge's
// repository stage runs it too (embedded): then the result is the converge's
// to print, and bin is the terraform its environment check already found.
func (r *initRun) repoEngine(ctx context.Context, dir, bin string, embedded bool) error {
	o, cmd := r.o, r.cmd
	finish := func() error {
		if embedded {
			return nil
		}
		return r.printResult()
	}

	// 1. The checkout, its fugaro.yaml, and the local config.
	if err := o.requireCheckoutProject(ctx, dir); err != nil {
		return err
	}
	// The checkout's file as this run's own removal offer leaves it: the door
	// marked at runInit is what a reader reads it by (AB8b, F22,
	// theUpdateLeavesTheRemoval), not anything this call site remembers.
	root, rf, err := loadCheckoutResolved(ctx, dir, nil, layerOptions{Lenient: true})
	if err != nil {
		return err
	}
	// The engine reads the working tree, which the repository stage has already
	// held to the default branch's file byte for byte (init_repo_target.go):
	// everything below — the gates, the spec and the record — is judged for the
	// document a run checks out.
	cfg := rf.Cfg
	repo, err := checkoutRepo(ctx, root)
	if err != nil {
		return err
	}
	repoURL, err := checkoutURL(ctx, root)
	if err != nil {
		return err
	}
	// This run plans the repository's resources, so the loader below refuses a
	// --region that is not the installation's own (LP8, D3088 as amended): the
	// commands that read a checkout's config without planning do not set this
	// and keep the flag as the per-invocation override it is.
	o.planning = true
	lc, path, old, err := loadRepoConfig(ctx, o, dir)
	if err != nil {
		return err
	}
	r.setProject(lc)
	// setProject first: in an agent session it overlays the owner's published
	// project keys, which the gate judges the checkout by. Both come before the
	// lease, which is a cloud write.
	if !embedded && !o.planOnly && !o.forget && !o.printVars {
		if err := r.gateRepo(ctx, root, lc); err != nil {
			return err
		}
	}
	if !embedded {
		if err := r.refuseOldPublishedNames(ctx, lc); err != nil {
			return err
		}
	}
	// The spec is computed before the lease, which is a cloud write: a
	// refused spec reaches no cloud.
	in := infra.Inputs{LC: lc, Repo: repo, Cfg: cfg, FileSetsBaseBranch: fileSetsBaseBranch(rf), RepoURL: repoURL, GitHubAppID: o.githubAppID}
	var spec infra.RepoSpec
	if !o.forget {
		// Every name, before any cloud call: a spec that can't be
		// computed (a GitHub repository without its App ID) stops here.
		if spec, err = infra.Repo(in); err != nil {
			return initErr(err)
		}
	}
	// The repository's workdir is one of the project's (RepoWorkdir is under
	// the same directory the installation's workdir is in), so it is the same
	// lock the converge takes — and a run that reaches here as a stage of one
	// already holds it. Only the door takes it, for the reason
	// runInit.lockWorkdirs states.
	if !embedded {
		// A plan writes nothing, so it takes the workdirs and no lease (R14).
		unlock, err := r.repoLock()(ctx, lc)
		if err != nil {
			return err
		}
		defer unlock()
		if !o.printVars && !o.planOnly {
			if err := renameThisMachinesFiles(r.w, path, lc.Name); err != nil {
				return err
			}
		}
	}
	r.res.Repo = repo
	if !o.forget {
		// The ceiling and the keys the layer would clamp are the run's own
		// account of what it is about to apply, not the step's line: with a
		// reporter they take its stream (stageDetail), and a run with no log
		// still prints them where it always did (G5). --print-vars is the
		// exception the flag makes: stderr stays the account's, stdout is the
		// tfvars alone.
		w := r.stageDetail()
		if o.printVars {
			w = cmd.ErrOrStderr()
		}
		printCeiling(w, lc, cfg)
	}
	// A repository's root plans none of the job model's retired jobs (J5c,
	// J5d-a): every launch is a profile job, so the root carries no workflow.
	// It is applied to the spec and not to the tfvars alone, because the spec
	// is what names the addresses the retirement is the difference of: a root
	// whose plan carries no workflow while its spec still produces the jobs
	// plans a delete of a deletion-protected job, which no apply makes.
	rootOpts := infra.RepoRootOptions{}
	spec = infra.RepoRootSpec(spec)
	if o.printVars {
		data, err := infra.RepoRootVars(spec, rootOpts)
		if err != nil {
			return err
		}
		// Printed without a cloud call, so without discovery or the
		// readiness gates: stdout stays the tfvars alone.
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+printVarsUngated)
		_, err = cmd.OutOrStdout().Write(data)
		return err
	}

	if bin == "" {
		if bin, err = r.checkEnv(lc); err != nil {
			return err
		}
	}
	// The run's own reading of the installation's spec, not installOptions: a
	// config that can no longer compose the job of the default profile this
	// update wrote — its last GitHub repository moved to Bitbucket, or one
	// added on a second App — is refused by that function, and the repository
	// stage is where every later update of such an installation would stop
	// (installSpec).
	inst, err := installOptions(o, lc)
	if err != nil {
		return err
	}
	c, err := newInitClients(ctx, lc)
	if err != nil {
		return err
	}
	if err := r.resourceManager(ctx, c); err != nil {
		return err
	}
	switch exists, err := infra.CheckStateBucket(ctx, c, lc.GCPProject, inst.StateBucket); {
	case err != nil:
		return initErr(err)
	case !exists:
		return noInstallationRefusal(inst.StateBucket)
	}
	slug, err := task.Slug(cfg.Git.Provider, repo)
	if err != nil {
		return userErr("%v", err)
	}
	rdir, err := infra.RepoWorkdir(os.Getenv, lc.GCPProject, slug)
	if err != nil {
		return userErr("%v", err)
	}
	// No repository-level Terraform is prepared here: this run applies no
	// repository root at all (always-shared AS2), and the only two paths that
	// still reach one open the workdir where they need it — the retirement of
	// the root a release behind applied, and --forget of a repository no
	// profile admits (repoRootTerraform).
	r.res.Workdir = rdir
	// The published node, read through the operator's own credentials. It is
	// the one source of whether this repository is proxied (G15), so it is
	// what the spec's bitbucket_proxied fact is read from, and what a local
	// project_secrets entry that disagrees with it is refused against
	// (internal/infra's resolveBitbucketProxied). Read here because
	// internal/infra holds no client that could read it and Repo is a pure
	// function of its Inputs.
	//
	// It reads through repoPolicyRead and not the memoized projectPolicyRead,
	// and that is what makes the first `fugaro update` after a version bump
	// converge in one run: this stage runs before the policy stage, so the node
	// it finds is still written in the version behind, and the carried read
	// (projectpolicy.ReadCarriedForwardShapeFree) hands it over as the
	// migration is about to write it. A strict read refuses that node, and a
	// nil policy here is read by internal/infra as "nothing is proxied" — the
	// repository root would drop bitbucket_proxied and its published image
	// catalog and map, and the second `fugaro update` the HARD RULE forbids
	// would be the one that puts them back. Below projectpolicy.ShapeFreeFloor
	// the carry is refused with the strict read's own answer, because the node
	// behind it needs the operator's republish.
	//
	// A read that FAILS is left to planRepo, which stops the run on the same
	// error — except for a node written by an older release, which planRepo
	// counts as present so the policy stage can migrate it: this side passes
	// nothing then too, until that stage has migrated the node. Passing
	// nothing is the one answer that judges no entry — never an empty node,
	// which would read a node the operator cannot reach as "nothing is
	// proxied" and refuse their entry over it.
	//
	// None of it is conditioned on --plan-only: a disagreement is a
	// contradiction in the configuration, not a change to make, and a plan
	// that cannot be applied is not a plan — so the refusal lands before the
	// plan is written, in every mode.
	//
	// It is read before the forget branch as well as before the spec (M7): a
	// deployed profile admitting this repository is the mark that decides both
	// what this run applies and what --forget has to take away, and --forget
	// reads no spec at all.
	p, found, err := repoPolicyRead(ctx, lc)
	in.Policy = repoPolicyInput(lc, p, found, err)
	policyHoldCause := repoPolicyHoldCause(lc, err)
	if o.forget {
		shared, err := infra.SharedRepoIn(ctx, r.bbProjects(lc), in.Policy, cfg.Git.Provider, repo)
		if err != nil {
			return userErr("%v; nothing was forgotten", err)
		}
		if shared {
			// M7, D2312 as amended: a repository a deployed profile admits has
			// no root of its own for this door to have applied, so removing it
			// is the config change alone.
			if err := r.forgetSharedRepo(ctx, lc, repo, path, old); err != nil {
				return err
			}
			return finish()
		}
		wd, t, err := r.repoRootTerraform(bin, rdir)
		if err != nil {
			if errors.Is(err, infra.ErrNoTree) {
				// The only tree that declares module.repo is the one the release
				// behind applied this repository's root from, and this machine
				// holds no copy of it: an installation that skipped that release
				// is D3457's by-hand removal, so this names it rather than
				// stopping on the workdir's own error. Nothing is confirmed and
				// nothing is read: the rollback did not happen.
				return userErr("no copy of the tree %s's root was applied with is on this machine, so its state cannot be cleared here; remove gs://%s/%s/ by hand",
					repo, inst.StateBucket, infra.RepoStatePrefix(slug))
			}
			return err
		}
		backend, err := wd.WriteBackend(inst.StateBucket, infra.RepoStatePrefix(slug))
		if err != nil {
			return userErr("%v", err)
		}
		if err := r.forgetRepo(ctx, c, t, backend, repo, inst.StateBucket, slug); err != nil {
			return err
		}
		return finish()
	}

	// 2. The installation, and its outputs.
	switch ok, err := infra.InstallationStateExists(ctx, c, inst.StateBucket); {
	case err != nil:
		return initErr(err)
	case !ok:
		return userErr("gs://%s holds no installation state (%s/): run fugaro setup first", inst.StateBucket, infra.StatePrefixInstallation)
	}
	outs, err := r.installationOutputs(ctx, lc, bin, inst.StateBucket)
	if err != nil {
		return err
	}
	r.res.Outputs = &outs
	in.Installation = outs
	if err := checkRepoProject(cfg.Project, outs.ProjectName); err != nil {
		return err
	}
	base := originCheckBase(ctx, lc, repo, rf)
	if w := baseProjectWarning(ctx, root, base, outs.ProjectName); w != "" {
		r.warn(w)
	}
	for _, w := range infra.BaseImageWarnings(lc.BaseImages, outs) {
		r.warn(w)
	}
	// The credentials service's switch, before the spec is built: the record
	// is condition 2 of the switch and carries the third one with it (the
	// routing table's arm for this repository), and the spec reads it out of
	// the local config. Refreshing
	// it afterwards would leave this run planning a held-off root — mounts
	// kept, no invoker grant — while writing a record that tells the next
	// launch the service is there to be used, which is the one state the
	// switch exists to make impossible. The persisted write stays where it is,
	// in writeRepoConfig after the apply, and it writes THIS value — the one
	// the spec was built with — so the record cannot claim a grant the plan
	// did not make. Only this repository's entry moves: it is the only root
	// this door applies.
	//
	// A repository this config does not hold YET — a first onboarding — gets
	// its entry made here, before infra.Repo below reads it, which is the one
	// thing this call must not leave to writeRepoConfig: that runs after the
	// apply, so an entry created there would leave this run planning a
	// held-off root and only the NEXT run's plan switched on (the review of
	// 2026-11-07's fourth round). On main one run sufficed, and one run still
	// does.
	r.recordCredentialsServiceReady(ctx, lc, outs, cfg, in.Policy, repo, cfg.Git.Provider, "", infra.WorkflowAccounts(cfg, lc, repo), policyBudgetMode(in.Policy))
	// Which workflow secrets this installation's record marks copied, read
	// before the spec so the plan it produces is the one this installation can
	// serve: a name the record does not hold keeps its mount, its accessors and
	// its project copy, and the job reads the value itself (IS5's skipped name,
	// IS6). It is the same reader, and the same record, IS13's retirement is
	// decided by; a read that could not be made names nothing, so nothing is
	// dropped — the direction both halves fail in.
	in.CopiedWorkflowSecrets = r.workflowSecretsCopiedForPlan(ctx, lc)
	in.Projects = r.bbProjects(lc)
	if spec, err = infra.Repo(in); err != nil {
		// A failed project lookup skips this repository, never the update.
		var lookup *bbLookupError
		if errors.As(err, &lookup) {
			r.warn(lookup.Error() + "; its entry is left as it was")
			return finish()
		}
		return initErr(err)
	}
	printWorkflowWarnings(r, spec)
	r.warnCatalogSecrets(ctx, lc, spec)
	// Every repository runs on the project's shared jobs now (always-shared
	// AS2): this run enrols it and applies no repository-level Terraform at
	// all, whichever profile admits it and whatever its checkout says. The
	// root is skipped whole — its workdir's plan, its first image builds and
	// the flip's drop, which is judged on the applies that would take a mount
	// away and there are none — while everything the project's records need is
	// still written (enrolSharedRepo).
	//
	// A repository no profile admits is enrolled the same way: the write
	// publishes it and the next read admits it (R1), and retireSharedRoot
	// names it and holds rather than applying its root (init_retire.go).
	//
	// M2, D2303: the root it had before it was shared is retired here, after
	// the enrolment, so that a retirement that is held back costs the update
	// nothing it came to do. retireSharedRoot reads the state itself, because
	// no repository-level Terraform of this run has and the set is the state's
	// whole contents rather than a difference between the state and the
	// configuration.
	//
	// The root-apply path that used to follow this point went with roots/repo
	// under ground-rules UO6: no repository root is planned, applied or
	// destroyed from here any more, and the retirement reaches the one a
	// release behind applied through repoRootTerraform.
	if err := r.enrolSharedRepo(ctx, lc, spec, cfg, path, old); err != nil {
		return err
	}
	if err := r.retireSharedRoot(ctx, c, bin, rdir, lc, in.Policy, policyHoldCause, spec, inst.StateBucket, slug, rootOpts, r.retireByItself()); err != nil {
		return err
	}
	if !embedded {
		// The converge's repository stage carries this line as its own
		// outcome (repositoryStage's did); the door has no stage, so the
		// engine says it here.
		fmt.Fprintln(r.w, r.enrolmentNote)
	}
	return finish()
}

// requireCheckoutProject refuses, before any cloud call, a checkout whose
// fugaro.yaml has no project:, naming what to add when a project config is
// selectable.
func (o *initOptions) requireCheckoutProject(ctx context.Context, dir string) error {
	co, err := checkoutProject(ctx, dir)
	if err != nil || co == nil || co.Project != "" {
		return err
	}
	name := "<name>"
	if _, lc, err := selectFrom(o.cloud, nil, false); err == nil && lc != nil {
		name = lc.Name
	}
	return userErr("fugaro.yaml has no `project:`; add `project: %s` (fugaro config example shows it)", name)
}

// printVarsUngated is update --print-vars's warning: the values it
// prints skip discovery and the readiness gates.
const printVarsUngated = "these values are ungated: no discovery or readiness check ran, so every workflow has deploy_job = true (and so does the check), " +
	"its job uses the new image path (which may not be built yet), and its account gets the new display name " +
	"(an adopted bootstrap account would be renamed); adopt a repository through fugaro update, not by applying these"

// printVarsUngatedInstallation is fugaro setup --print-vars's warning: the
// values it prints skip discovery.
const printVarsUngatedInstallation = "these values are ungated: no discovery ran, so adopt_legacy_registry is false even when the bootstrap's legacy registry exists and is ours " +
	"(a plan from these values would try to create it, and nothing imports what exists); set up the installation through fugaro setup, not by applying these"

// printVarsNoBudget is fugaro setup --print-vars's warning about the budget: an
// ordinary run carries the block from the installation's own two records (R5,
// docs/managed-flag-ergonomics/reconciliation.md), and this path reads no cloud
// by design, so the values it prints hold no budget block even for an
// installation that has an alert. Printed only where the run was given no
// budget flag: with --budget the block is in the document, from the flags.
const printVarsNoBudget = "the budget alert this installation holds is not in these values: --print-vars reads no cloud, so the amount and currency an ordinary run carries from the project's creation fact, " +
	"and the billing account it carries from the installation's state, are missing (apply these and the alert would be deleted; pass --budget, --budget-currency and --billing-account to print it)"

// loadRepoConfig selects the project config the first run wrote, with
// --gcp-project and --region applied. The checkout that selects it is
// dir's, the one being onboarded, not the working directory's.
func loadRepoConfig(ctx context.Context, o *initOptions, dir string) (lc *localcfg.Config, path string, old []byte, err error) {
	return loadRepoConfigAt(ctx, o, dir, checkoutProject)
}

// loadRepoConfigReadOnly is loadRepoConfig for the one caller that must write
// nothing — `fugaro update --check` (U10): the checkout is resolved, so
// looking at it does not remember it (checkoutProject's one side effect),
// which is the same split the reader that must not write takes
// (config list --json, resolveCheckout).
func loadRepoConfigReadOnly(ctx context.Context, o *initOptions, dir string) (lc *localcfg.Config, path string, old []byte, err error) {
	return loadRepoConfigAt(ctx, o, dir, resolveCheckout)
}

// loadRepoConfigAt is both of them: at is the checkout the selection is
// resolved through, and its only difference is the writing.
func loadRepoConfigAt(ctx context.Context, o *initOptions, dir string, at func(context.Context, string) (*localcfg.Checkout, error)) (lc *localcfg.Config, path string, old []byte, err error) {
	co, err := at(ctx, dir)
	if err != nil {
		return nil, "", nil, err
	}
	cloud := o.cloud
	cloud.originDir = dir // the origin that selects is the checkout's, not the working directory's
	sel, lc, err := selectFrom(cloud, co, false)
	if err != nil {
		return nil, "", nil, err
	}
	if err := refuseSharedWrite(sel); err != nil {
		return nil, "", nil, err
	}
	// The installation's own region, read before the announcement applies the
	// typed one: a run that plans converges a repository of an installation
	// that exists, so the config's region is what the typed one is refused
	// against (o.planning); a run that only reads the config keeps --region as
	// the per-invocation override it is (LP8, D3088 as amended).
	own := lc.Region
	if err := announce(o.cloud, sel, lc); err != nil {
		return nil, "", nil, err
	}
	if o.planning {
		if err := refuseAnotherRegion(o, own); err != nil {
			return nil, "", nil, err
		}
	}
	if o.name != "" && o.name != lc.Name {
		return nil, "", nil, userErr("--name %s is not the selected project %s", o.name, lc.Name)
	}
	if old, err = localcfg.ReadConfigFile(sel.Path); err != nil {
		return nil, "", nil, userErr("reading the project config: %v", err)
	}
	return lc, sel.Path, old, nil
}

// checkoutRepo returns the checkout's owner/name, from its origin.
func checkoutRepo(ctx context.Context, root string) (string, error) {
	cmd := gitCmd(ctx, root, "remote", "get-url", "origin")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", &ExitError{Code: ExitUserError, Err: fmt.Errorf("reading the checkout's origin: %w: %s", err, strings.TrimSpace(stderr.String()))}
	}
	repo, ok := repoFromOrigin(strings.TrimSpace(string(out)))
	if !ok {
		return "", &ExitError{Code: ExitUserError, Err: errors.New("cannot tell the repository (owner/name) from the checkout's origin")}
	}
	return repo, nil
}

// checkoutURL is the checkout's origin as an https URL without
// credentials, which the builds and the daily check clone.
func checkoutURL(ctx context.Context, root string) (string, error) {
	out, err := gitCmd(ctx, root, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", userErr("no origin remote in the checkout %s", root)
	}
	u := image.HTTPSOrigin(strings.TrimSpace(string(out)))
	if !strings.HasPrefix(u, "https://") {
		return "", userErr("origin %s has no https form to clone from", gcp.RedactURL(u))
	}
	return u, nil
}

// repoPolicyInput is infra.Inputs.Policy from the repository stage's own node
// read (repoPolicyRead): nil when no node was read — the read failed, or the
// config names no database address for policyReadWith to read (which answers
// not-found then, the same as a project that published nothing) — and an empty
// node when the read succeeded and the project has published no policy. Only
// the second refuses a local entry that proxies a repository the node does not
// admit: an operator whose config has lost budget.rtdb_url has read no node,
// and the node they cannot reach must not be taken for one that proxies
// nothing.
func repoPolicyInput(lc *localcfg.Config, p *projectpolicy.Policy, found bool, err error) *projectpolicy.Policy {
	switch {
	case err != nil, lc.Budget == nil || lc.Budget.RTDBURL == "":
		return nil
	case !found:
		return &projectpolicy.Policy{}
	}
	return p
}

// repoPolicyHoldCause is why repoPolicyInput answered nil, as the one line R2
// prints when the retirement holds: which read failed, or the config that
// names no database address at all. repoPolicyInput discards the read's error,
// so the retirement cannot recover it and the door names it here instead.
func repoPolicyHoldCause(lc *localcfg.Config, err error) string {
	switch {
	case err != nil:
		return fmt.Sprintf("the project's policy could not be read (%v)", err)
	case lc.Budget == nil || lc.Budget.RTDBURL == "":
		return "the local config names no budget.rtdb_url"
	}
	return ""
}

// nothingAppliedError is a state that was read and holds no applied installation.
type nothingAppliedError struct{ error }

func (e nothingAppliedError) Unwrap() error { return e.error }

// installationOutputs reads the installation root's outputs from its
// state, which is the repository root's input. It runs in a workdir of its
// own, leaving the installation's workdir as it is.
func (r *initRun) installationOutputs(ctx context.Context, lc *localcfg.Config, bin, stateBucket string) (infra.InstallationOutputs, error) {
	dir, err := infra.InstallationOutputsWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return infra.InstallationOutputs{}, userErr("%v", err)
	}
	wd, t, err := r.terraform(bin, dir, "installation")
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	backend, err := wd.WriteBackend(stateBucket, infra.StatePrefixInstallation)
	if err != nil {
		return infra.InstallationOutputs{}, userErr("%v", err)
	}
	if err := t.Init(ctx, backend); err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	// The rollback's state rm leaves the root's outputs behind, so outputs
	// alone don't say the installation is managed: its resources do.
	st, err := t.ShowState(ctx)
	if err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	if !st.Managed() {
		return infra.InstallationOutputs{}, nothingAppliedError{userErr("the installation's state in gs://%s manages nothing (the installation was forgotten, by fugaro update --forget): run fugaro setup first", stateBucket)}
	}
	raw, err := t.Output(ctx)
	if err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	outs, err := infra.DecodeOutputs(raw)
	switch {
	case errors.Is(err, infra.ErrNoOutputs):
		return infra.InstallationOutputs{}, nothingAppliedError{userErr("the installation's state in gs://%s has no outputs: run fugaro setup first", stateBucket)}
	case err != nil:
		return infra.InstallationOutputs{}, remote(err)
	}
	// Every job carries the project's name, which only the installation's
	// outputs give: setup --name names an installation first.
	if outs.ProjectName == "" {
		return infra.InstallationOutputs{}, userErr("the installation has no project name; an operator runs fugaro setup --name %s first (see docs/m9-budget-and-dashboard/spec.md §13.1)", lc.Name)
	}
	// An installation applied before the tag mover role existed doesn't
	// output it; the repository's grant of it would fail at apply.
	if outs.RoleIDs.TagMover == "" {
		return infra.InstallationOutputs{}, userErr("the installation's state in gs://%s predates the tag mover role (its outputs have no role_ids.tag_mover): run fugaro setup first", stateBucket)
	}
	return outs, nil
}

// planRepo is one discover, gate, plan, guard, confirm and apply of the
// repository root. It returns the spec Readiness resolved (ready: what the
// apply below just wrote, whose resolved secret IDs the caller's first
// builds read back instead of resolving them again, B1) and what the
// readiness gates found missing. first says whether this is the run's first
// plan, whose notes are shown.
//
// Before any of that (review finding, 0.7.0 safety fix round 2): a
// checkout: clone workflow's job must never come to exist while the gate
// is shut, because then no fugaro release could run one — so this refused
// outright, before any cloud call, rather than letting Terraform create a
// job a launch would only catch later, and only if the launch still decides
// clone from this same checkout (run.go's checkoutConfig does not, once the
// job is already deployed). cloneShipped has been true since 0.9.0 shipped
// the flip, so the call below is a no-op on every spec today; it and its
// reason stay for the flip-back the constant's comment describes.
// --plan-only skipped the refusal so the plan could still be shown;
// --print-vars never reaches planRepo at all.
func (r *initRun) planRepo(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.RepoSpec, lc *localcfg.Config, opts infra.RepoRootOptions, first bool) (infra.RepoSpec, []infra.Missing, error) {
	if !r.o.planOnly {
		if err := refuseClonesNotShipped(spec.Name, selfCommand()+" "+r.o.doorName()+" --repo", "deploy", cloneWorkflowNames(spec.Workflows)); err != nil {
			return infra.RepoSpec{}, nil, err
		}
	}
	// KS15 (R7, D3005): the repository's own model containers whose newest
	// value the credentials service's bundle already holds and which no job
	// mounts are released before anything reads the spec -- the discovery
	// below (which may not adopt one back), the plan's repo.secrets, and the
	// retirement set, which is what turns each into a state removal, an apply
	// and a delete through Secret Manager's API. The read answers nothing on
	// every run that may not release, so the ordinary update is unchanged.
	spec = spec.RetireCopiedModelSecrets(r.copiedModelSecrets(ctx, lc, spec))
	im, ex, err := infra.DiscoverRepo(ctx, c, spec)
	if err != nil {
		return infra.RepoSpec{}, nil, initErr(err)
	}
	// Whether the project has published a policy decides whether the jobs
	// must be able to read one (D11): the database is read with the
	// operator's own credentials, which only this side holds.
	if ex.PolicyExists, err = r.policyMemo().exists(ctx, lc); err != nil {
		return infra.RepoSpec{}, nil, initErr(err)
	}
	if first {
		for _, n := range im.Notes {
			r.warn(n)
		}
		// A detail is the same run's knowledge with nothing for the operator
		// to do about it -- a grant the plan neither makes nor withdraws -- so
		// it goes to the log and to --json and never onto their screen.
		for _, d := range im.Details {
			r.detailOnly(d)
		}
	}
	ready, missing, err := infra.Readiness(ctx, c, spec, ex, r.o.planOnly, r.o.doorName())
	if err != nil {
		return infra.RepoSpec{}, nil, initErr(err)
	}
	vars, err := infra.RepoRootVars(ready, opts)
	if err != nil {
		return infra.RepoSpec{}, nil, err
	}
	if err := wd.WriteVars(vars); err != nil {
		return infra.RepoSpec{}, nil, userErr("writing the tfvars: %v", err)
	}
	if err := infra.WriteImports(wd.Root, im); err != nil {
		return infra.RepoSpec{}, nil, userErr("writing the imports: %v", err)
	}
	// The retirement, read once, from the run's first plan (design §3.1a,
	// §4.2): the state, the labels, the union, the summary -- and, where the
	// run may make it, the whole guarded flow in place of the ordinary plan
	// below. It has to be here, before t.Plan: in the case that matters no
	// plan exists until the protected addresses have left the state.
	// rets outlives the block: a plan that aborts on prevent_destroy is
	// told whether the aborting address is one of them (retireAborted).
	var rets []infra.Retirement
	if first && !r.retired {
		var err error
		rets, err = r.readRetirements(ctx, c, t, ready)
		if err != nil {
			return infra.RepoSpec{}, nil, err
		}
		if len(rets) == 0 {
			// Nothing to retire is the run's own settlement, and the record
			// says so: an empty set replaces a previous update's, so the
			// console's project screen never draws the older set as the last
			// update's own. It is written when this run's plan is through and
			// not here: a run that stops after this line -- a guard refusal, a
			// confirmation that was not given, a plan that aborted on
			// prevent_destroy, a failed apply -- has read the same empty set
			// and settled nothing, and the previous update's rows, which are
			// kept nowhere else, stand (recordRetiredNothing, recordUpdate).
			r.retireNone = true
		}
		if len(rets) > 0 {
			r.retired = true
			// A managed project retires this set by itself (issue #1794): no
			// prompt, no typed confirmation, no flag, because the whole
			// upgrade is the one command the user knows. It answers false for
			// every set that is not all derived addresses of this repository,
			// for an unmanaged project and for a session the gate cannot
			// confirm.
			auto, err := r.retireManaged(ctx, c, t, wd, ready, rets, opts, im)
			if err != nil {
				return infra.RepoSpec{}, nil, err
			}
			if auto {
				r.recordUpdate(ctx, lc, rets)
				return ready, missing, nil
			}
			// A managed project's own verdict stands, the addresses it
			// refuses included: the gate is what tells this project's data
			// from the resources fugaro made, it asks for a person's terminal
			// itself, and the flag that used to overrule it is gone (UO4a).
			// The run falls to the refusal below, which is what a plain run
			// on such a project has always read.
			//
			// A project nothing flags retires it with the two typed
			// confirmations in the gate's place (UO4a, D3421): the flag that
			// used to ask for this run is gone, so what it asked for is what
			// a plain update does wherever a person is at the terminal to
			// confirm it. A run nobody can ask -- --json, a pipe, a coding
			// agent's session -- retires nothing, which the summary above
			// has already named along with what is left to retire.
			if !r.gateUnderway() && r.retireByItself() {
				if err := r.retirePlan(ctx, c, t, wd, ready, rets, opts, im); err != nil {
					return infra.RepoSpec{}, nil, err
				}
				r.recordUpdate(ctx, lc, rets)
				return ready, missing, nil
			}
			// The gate, and it is the two cases the design names and no
			// more: a job the state still holds whose own values say
			// deletion_protection = true, after its variant left the
			// configuration, cannot be finished by any apply. --plan-only
			// removes nothing and refuses nothing here: it prints the
			// summary and carries on to the read-only plan.
			if blocked := blockingJobs(r.retireState, rets); len(blocked) > 0 && !r.o.planOnly {
				return infra.RepoSpec{}, nil, retireRefusal(blocked)
			}
		}
	}
	// The cycle the retry runs again (propagationRetry): the repository root's
	// plan, gate and apply. Every pass plans afresh, so a retry after an API
	// Google has not caught up with applies what the new plan holds and never
	// the saved plan of the failed attempt. stop is a cycle that ended without
	// applying: this root's plan-only and "no changes" ways out.
	var stop bool
	cycle := func(ctx context.Context) (*tf.Plan, error) {
		changed, err := t.Plan(ctx, infra.PlanFile)
		if err != nil {
			// A plan Terraform refuses on a prevent_destroy resource is the one
			// failure a retirement gets its own words for (design §3.3): the
			// summary was printed above, and Terraform's text stays in the
			// workdir, so nothing is hidden, only re-framed.
			if preventDestroyAbort(err) {
				return nil, retireAborted(rets, preventDestroyAddress(err), wd.Root)
			}
			return nil, remote(err)
		}
		if !changed {
			r.res.Changes = &infra.PlanCounts{}
			fmt.Fprintf(r.stageDetail(), "No changes: %s matches the plan.\n", spec.Name)
			// Nothing was applied, so nothing was retired: only a set the read
			// proved empty is settled by a plan that changed nothing, because a
			// non-empty one is settled by the apply below, which is what deletes
			// it (recordUpdate).
			r.recordRetiredNothing(ctx, lc)
			stop = true
			return nil, nil
		}
		plan, err := t.Show(ctx, infra.PlanFile)
		if err != nil {
			return nil, remote(err)
		}
		r.planBlock(plan)
		fmt.Fprintln(r.w, im.Bindings.String())
		counts := infra.CountPlan(plan)
		// The managed gate first, and the guard and the confirmation only when it
		// does not admit this plan (D1016, update_managed.go). A repository root
		// is one of Fugaro's own too, so it is judged by the same cover and the
		// same guard the installation's roots are.
		gated, err := r.gateStep(ctx, t, im.Keys(), r.coverOf(r.coverReasons), nil, nil, nil)
		if err != nil {
			return plan, err
		}
		if gated {
			r.res.Changes = &counts
		} else {
			// The flag's list and the update's own removals, in one call
			// (infra.OwnRemovalsAllowDelete): the credential flips'
			// accessor deletes — the proxied token's, the model
			// credentials', the fetched class's and the S4 build flip's,
			// one rule over the spec — and the grants this update
			// re-points, whose container or service moved under them
			// (that half is infra.RepointedGrantAllowDelete). Both are fugaro's own
			// decision, and the ordinary path — the one a project that is
			// not managed takes — may not owe the user a flag or a second
			// command for either (CLAUDE.md's HARD RULE; the switch in
			// init_retire.go's retireManaged is the managed path's own).
			// A re-point is the one such removal a plain run could not be
			// told to make: the retirement's list is bounded to the
			// addresses this spec no longer produces, so --retire can
			// never name one, and a managed project's refusal names no
			// flag at all — which is what left the owner's run of
			// 2026-11-27 holding a command its own guard refused. Every
			// other change in this plan is judged exactly as it was.
			allowed := infra.OwnRemovalsAllowDelete(plan, spec)
			if err := r.guard(ctx, c, plan, allowed); err != nil {
				if _, deferred := r.guardDeferred(err); deferred {
					// D3450, at a repository root: nothing of it is applied and
					// the next update removes the job once the run executing on
					// it has finished.
					return plan, nil
				}
				return plan, err
			}
			r.res.Changes = &counts
			if r.o.planOnly {
				fmt.Fprintln(r.w, r.planOnlyLine(filepath.Join(wd.Root, infra.PlanFile)))
				stop = true
				return plan, nil
			}
			what := counts.Brief() + " to " + spec.Name
			if !first {
				what += ", deploying the images just built"
			}
			if err := r.confirmPlanned(what, "nothing was applied", plan, r.notCovered(plan, im.Keys())); err != nil {
				return plan, err
			}
		}
		if err := r.applyAndRecord(ctx, t); err != nil {
			return plan, err
		}
		r.res.Applied = true
		return plan, nil
	}
	if err := propagationRetry(ctx, r.w, "the repository step", cycle); err != nil {
		return infra.RepoSpec{}, nil, err
	}
	if stop {
		return ready, missing, nil
	}
	// The third way a retirement's address goes away, and the last moment its
	// record can be written: a set the run left to the ordinary plan is
	// settled by the apply above, which is what deletes it. rets is non-empty
	// here exactly for that case -- the two flows that retire by themselves
	// returned long before this line, and the later plan of a run that built
	// images has no read of its own -- so the record is written from the same
	// read (recordUpdate). A run that had nothing to retire is the other half
	// of the same moment: its plan is through too, and that is what its empty
	// set was waiting for (recordRetiredNothing).
	if len(rets) > 0 {
		r.recordUpdate(ctx, lc, rets)
	} else {
		r.recordRetiredNothing(ctx, lc)
	}
	return ready, missing, nil
}

// cloneWorkflowNames are the distinct workflow names among ws whose resolved
// checkout is clone, sorted. The checkout mode retires (CF2c, D3440): every
// workflow is baked now, so the answer is empty, and the gate that reads it is
// a no-op.
func cloneWorkflowNames(ws map[string]infra.WorkflowSpec) []string {
	return nil
}

// cloudBuilder is the Cloud Build client the builds need. Tests replace
// newCloudBuilder.
type cloudBuilder interface {
	Wait(ctx context.Context, id string, poll time.Duration) (gcp.BuildResult, error)
	// Status reads one build's status without waiting for it. A catalog build
	// lease names the build its holder submitted, and a machine waiting on the
	// lease asks this whether that build is still running (UP2, D3465).
	Status(ctx context.Context, id string) (string, error)
	// Cancel stops a build an update submitted and no longer wants
	// (settleEarlyBuilds).
	Cancel(ctx context.Context, id string) error
}

var newCloudBuilder = func(ctx context.Context, lc *localcfg.Config) (cloudBuilder, error) {
	b, err := gcp.NewBuilder(ctx, gcpOptions(lc), lc.BuildRegion())
	if err != nil {
		return nil, err
	}
	return b, nil
}

// printMissing prints what the repository still needs: each secret's fugaro
// secrets set command, as the bootstrap printed them, and each workflow's
// other gates.
func (r *initRun) printMissing(spec infra.RepoSpec, versions map[string]bool, missing []infra.Missing, needKey bool) {
	steps := infra.SecretCommands(spec, versions, selfCommand(), r.o.doorName(), quoteWord)
	if !needKey {
		// This run never calls Anthropic, so the key is not missing: it gates
		// nothing (infra.NeedsBuild skips it), the job deploys without it, and
		// nothing about it may be listed as missing -- not here, and not in
		// the --json result, which is the same list. The rule is the one
		// init's own secrets stage asks (needsAnthropicKey).
		steps = slices.DeleteFunc(steps, func(st infra.SecretStep) bool { return st.Optional })
	}
	var other []string
	for _, m := range missing {
		// Secrets are listed as commands below.
		if m.Kind != infra.MissingSecret {
			other = append(other, m.String())
		}
	}
	if len(steps) == 0 && len(other) == 0 {
		return
	}
	fmt.Fprintf(r.w, "Still missing for %s:\n", spec.Name)
	for _, o := range other {
		fmt.Fprintln(r.w, "  "+o)
	}
	var cmds []string
	if len(steps) > 0 {
		fmt.Fprintln(r.w, "  Store each secret with its commands, run in your own terminal window one line at a time; the value comes from stdin or a hidden prompt, never argv:")
		for _, st := range steps {
			fmt.Fprintf(r.w, "  %s: %s\n", st.Name, oneLine(st.What))
			for _, c := range st.Commands {
				fmt.Fprintln(r.w, "    "+c)
				cmds = append(cmds, c)
			}
		}
		fmt.Fprintln(r.w, "  Then rerun "+selfCommand()+" "+r.o.doorName()+" --repo when they are stored.")
	}
	r.res.Missing = append(other, cmds...)
}

// writeRepoConfig adds the repository to the local config's repos, or
// updates its entry, keeping everything else.
func (r *initRun) writeRepoConfig(ctx context.Context, lc *localcfg.Config, spec infra.RepoSpec, cfg *config.Config, path string, old []byte) error {
	next := *lc
	next.Repos = maps.Clone(lc.Repos)
	if next.Repos == nil {
		next.Repos = map[string]localcfg.Repo{}
	}
	key := repoConfigKey(lc, spec.Name)
	prev := lc.Repos[key]
	next.Repos[key] = repoEntryFrom(spec, cfg, prev)
	if prev.Vertex && !next.Repos[key].Vertex {
		// The table no longer sends this repository to Vertex: the record a
		// previous update wrote out of the vertex default a file naming no auth
		// resolved to (UsesVertex) converges in place, and this line is the whole
		// of what the operator sees of it.
		r.note(fmt.Sprintf("%s no longer reaches Vertex: its record is cleared", oneLineCLI(spec.Name)))
	}
	if spec.UsesVertex() && !lc.UsesVertex() {
		// The installation enables the API from the recorded repositories,
		// and this is the first.
		r.warn(spec.Name + " authenticates its agent through Vertex AI, which the installation has not enabled: rerun " + r.o.doorProgram() + " once the local config records it, which enables the Vertex AI API")
	}
	if err := r.writeLocalConfig(&next, path, old, r.res.Applied); err != nil {
		return err
	}
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
	return nil
}

// repoEntryFrom is the local config's repos entry for spec, built from the spec
// and the repository's own fugaro.yaml. The checkout's door (writeRepoConfig)
// and a plain update's own enrolment pass (convergeSharedEnrolments) are this
// one function, so the two doors cannot disagree about an entry.
//
// A repository names no account of its own (D3806), so this write carries no
// account list over: an account's reach is its own allow_data_to.
func repoEntryFrom(spec infra.RepoSpec, cfg *config.Config, existing localcfg.Repo) localcfg.Repo {
	return localcfg.Repo{
		Provider:    spec.Provider,
		BaseBranch:  spec.BaseBranch,
		Workflows:   slices.Sorted(maps.Keys(cfg.Workflows)),
		GitHubAppID: spec.GitHubAppID,
		Vertex:      spec.UsesVertex(),
	}
}

// repoConfigKey is the key repo holds in the local config's repos: the entry
// already there whose canonical form (task.CanonicalRepo, which folds the
// provider's spelling) is repo's, else repo itself. A repository is written
// through the key it already has, so an entry written by another provider's
// spelling is updated rather than duplicated, and the two readers of the
// credentials-service record — the spec built from the local config and this
// door's own write — name the same entry.
func repoConfigKey(lc *localcfg.Config, repo string) string {
	want, err := task.CanonicalRepo(repo)
	if err != nil {
		return repo
	}
	for _, k := range slices.Sorted(maps.Keys(lc.Repos)) {
		if c, err := task.CanonicalRepo(k); err == nil && c == want {
			return k
		}
	}
	return repo
}

// forgetRepo is the repository's rollback: every address leaves
// Terraform's state, after a confirmation, and nothing is destroyed. The
// emptied state object goes too (the state bucket must be versioned, so it
// can be restored), so the installation's rollback no longer counts the
// repository. It decides from the state's resources, not its outputs
// (state rm leaves those), so a run that stopped after state rm finishes
// on the next one.
func (r *initRun) forgetRepo(ctx context.Context, c *infra.Clients, t *tf.TF, backend map[string]string, repo, stateBucket, slug string) error {
	if err := t.Init(ctx, backend); err != nil {
		return remote(err)
	}
	st, err := t.ShowState(ctx)
	if err != nil {
		return remote(err)
	}
	managed := st.Managed()
	objects, err := infra.RepoStateObjects(ctx, c, stateBucket, slug)
	if err != nil {
		return remote(err)
	}
	where := "gs://" + stateBucket + "/" + infra.RepoStatePrefix(slug) + "/"
	if !managed && len(objects) == 0 {
		return userErr("the state under %s holds nothing of %s, so there is nothing to forget", where, repo)
	}
	if len(objects) > 0 {
		switch versioned, err := infra.StateBucketVersioned(ctx, c, stateBucket); {
		case err != nil:
			return remote(err)
		case !versioned:
			return userErr("gs://%s has no object versioning, so the state object of %s could not be restored once deleted; turn versioning on (gcloud storage buckets update gs://%s --versioning) and rerun; nothing was forgotten",
				stateBucket, repo, stateBucket)
		}
	}
	what := fmt.Sprintf("removes every address of %s from Terraform's state (terraform state rm module.repo), then deletes its state object under %s (kept as a noncurrent version); it destroys nothing", repo, where)
	if !managed {
		what = fmt.Sprintf("the state of %s manages nothing any more (an earlier --forget stopped after state rm): deletes its state object under %s (kept as a noncurrent version); it destroys nothing", repo, where)
	}
	if err := r.confirm(what, "nothing was forgotten"); err != nil {
		return err
	}
	if managed {
		if err := t.StateRm(ctx, "module.repo"); err != nil {
			return remote(err)
		}
	}
	deleted, err := infra.ForgetRepoState(ctx, c, stateBucket, slug)
	if err != nil {
		return remote(fmt.Errorf("%w; Terraform no longer manages %s, so rerun fugaro update --forget to finish", err, repo))
	}
	r.res.Forgotten = true
	r.res.Deleted = deleted
	fmt.Fprintf(r.w, "Terraform no longer manages %s; nothing was destroyed. Its jobs, accounts, secrets and grants stay as they are.\n", repo)
	return nil
}

// forgetSharedRepo is --forget for a repository a deployed profile admits (M7,
// D2312 as amended): it leaves the local config and the shared config is
// published again, which is what takes it out of the profile's allow_repos —
// and that is the whole removal, because this door applied no root of its own
// to take out of Terraform's state.
//
// Nothing is destroyed and nothing is retired here: the jobs a root of its own
// deployed before the profile admitted it are M2's to retire, behind the
// guard that release carries (this task only stops applying). The repository's
// secret containers, its registry and its state object stay exactly where the
// ruling leaves them (D2313, D2406), and no state is read: a shared
// repository's state object is not this door's to delete, and a run that
// reached forgetRepo with one would report "the state holds nothing of it, so
// there is nothing to forget" over a removal that has something to do.
//
// No confirmation is asked, and that is the same fact: nothing is deleted and
// nothing is destroyed, so this is the inverse of the write that enrols the
// repository (writeRepoConfig) rather than a rollback of an apply.
func (r *initRun) forgetSharedRepo(ctx context.Context, lc *localcfg.Config, repo, path string, old []byte) error {
	next := *lc
	next.Repos = maps.Clone(lc.Repos)
	key := repoConfigKey(lc, repo)
	if _, ok := next.Repos[key]; !ok {
		return userErr("%s is not one of %s's repositories, so there is nothing to forget", repo, lc.Name)
	}
	delete(next.Repos, key)
	if err := r.writeLocalConfig(&next, path, old, false); err != nil {
		return err
	}
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
	r.res.Forgotten = true
	r.enrolmentNote = fmt.Sprintf("%s left the local config; no repository-level Terraform ran, and nothing was destroyed: its jobs, accounts, secrets and grants stay as they are", oneLineCLI(repo))
	fmt.Fprintf(r.stageDetail(), "%s\n", r.enrolmentNote)
	return nil
}

// enrolSharedRepo is the apply-free enrolment of a repository on the project's
// shared jobs (always-shared AS2, D2312 as amended): the whole of what a
// repository's onboarding is once its root is not applied. The profile's
// allow_repos, the project sync and the policy are the writeRepoConfig below
// (its publishSharedConfig is the project sync, and the profile's list is
// derived from the config it writes).
//
// Nothing of the repository root is reached: no plan, no first image build and
// no flip drop (there is no apply that could take a mount away). The root a
// profile admitted the repository away from is retired by M2's own flow, which
// repoEngine runs after this one (retireSharedRoot).
func (r *initRun) enrolSharedRepo(ctx context.Context, lc *localcfg.Config, spec infra.RepoSpec, cfg *config.Config, path string, old []byte) error {
	// M1's warning (D2313), once for the repository and not once per name: a
	// repository declaring secrets: keeps its containers and mounts, and no run
	// of it mounts one. `fugaro validate` prints the same sentence, and the
	// converge's secrets stage says it for the names it therefore does not
	// take; this is the door's own line, where `fugaro update` has no
	// stage before it to say it.
	var lookupNote []config.Problem
	for _, p := range config.RepoSecretsWarnings(cfg, workflowSecretAdmitted(ctx, lc, spec.Provider, spec.Name, false, &lookupNote)) {
		r.warn(p.Path + ": " + p.Message)
	}
	for _, p := range lookupNote {
		r.warn(p.Message)
	}
	r.enrolmentNote = fmt.Sprintf("enrolled %s with no repository-level Terraform: it runs on the project's shared jobs, so this run planned and applied nothing of its own (D2312)", oneLineCLI(spec.Name))
	if r.o.planOnly {
		r.enrolmentNote = fmt.Sprintf("enrols %s with no repository-level Terraform: it runs on the project's shared jobs (D2312)", oneLineCLI(spec.Name))
		return nil
	}
	// Step 8 of the path that applies a root, and the whole of this one: the
	// local config entry (the App ID, the workflows, the provider) and the
	// project sync.
	return r.writeRepoConfig(ctx, lc, spec, cfg, path, old)
}

// printCeiling says what update is about to apply as the repository's
// ceiling (the project config's budget) and, when the checkout's fugaro.yaml
// has a budget block, which of its keys the ceiling would clamp.
func printCeiling(w io.Writer, lc *localcfg.Config, cfg *config.Config) {
	budget := ceilingLayer(lc)
	if !reflect.DeepEqual(budget, policy.Layer{}) {
		fmt.Fprintf(w, "Budget ceiling for %s from project %s: %s\n", cfg.Project, lc.Name, ceilingText(budget))
	}
	// The gate is the file's own policy, governance included: a file whose only
	// policy is a governance: block is one the layer's governance can clamp, and
	// setsPolicy knows only the budget keys. The line above is the budget's
	// alone, though: a project whose layer carries governance and no budget has
	// no ceiling to state, and "none (no cap, ...)" would read as one.
	if !setsPolicy(cfg) && cfg.Governance == nil {
		return
	}
	// The ceiling the merge is held against is the run's own (runCeiling),
	// governance included: the project layer's block with Fugaro's figures
	// filled in, so a governance value this file writes looser than the run's
	// ceiling is one the run clamps and is named here too. The line above
	// stays the budget's — ceilingText says nothing about governance, and a
	// project with no budget has no ceiling to announce.
	for _, ig := range policy.Merge(runCeiling(lc, cfg), runner.FileLayer(cfg)).Ignored {
		p := clampWarning(ig)
		fmt.Fprintf(w, "  fugaro.yaml %s: %s\n", p.Path, p.Message)
	}
}

func (r *initRun) readFromCloud(keys ...string) {
	if r.convergeRead == nil {
		r.convergeRead = map[string]bool{}
	}
	for _, k := range keys {
		r.convergeRead[k] = true
	}
}

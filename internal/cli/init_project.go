package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/billing"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// The project stage (stage 1, M11 task 16): a first run of fugaro setup
// creates the GCP project, adds Firebase to it and links billing. An ID that
// is already taken is refused before anything is asked or changed — except
// two. The project an earlier run of fugaro setup made Fugaro's itself
// carries infra.CreatedLabelKey from the moment it did, and a rerun resumes it
// (a run that stopped for billing, or before its installation was applied).
// And a project that holds nothing of Fugaro's at all is adopted: this run
// uses it as if it had created it, marks it managed the same way, and writes
// the label that makes it resumable (the owner's ruling of 2026-11-22;
// init_adopt.go is the read that decides and the label that records it). A
// project holding anything of Fugaro's keeps the refusal of 2026-10-23.
//
// What it never does:
//   - create or adopt a project, add Firebase or link billing under --yes,
//     --non-interactive or --json, with stdin not a terminal, or in a coding
//     agent's session (agentEnv): the loop does not even call Apply for a
//     stage --yes does not cover when it cannot prompt, and Apply refuses
//     again on its own. --yes is never read here;
//   - take the project's ID from anywhere but --gcp-project (never the gcloud
//     default, never GOOGLE_CLOUD_PROJECT or the local config alone);
//   - create more than one project in a run;
//   - link billing without --link-billing and its own typed confirmation (the
//     account's ID), or to a project that already has billing (an existing
//     link is never changed), or on a run that creates no project (a project
//     config's installation was created already, and is never billed here);
//   - print the account a project is linked to: the project's own billing is
//     read (infra.ReadProject), and the account that read names is
//     deliberately not carried out of it (infra.ProjectInfo has no field for
//     one), so no mode of this stage can print it. The wizard's billing
//     question does list the operator's open accounts, and only there and
//     only where canType() says yes (billing_prompt.go, W4.3; the reversal
//     and its bounds are written down in internal/billing's package doc).
//     This stage lists nothing itself, in any mode.
//
// Without --link-billing the stage prints the one gcloud line that links
// billing and stops needs-you. The calls are the user's own
// (infra.ProjectClients; no service account); the quota project is the one
// in the user's credentials, and the confirmation says so. See
// infra/projectcreate.go for what is unverified against the real services.

func (o *initOptions) checkCreateProject() error {
	if !o.createProject {
		switch {
		case o.linkBilling != "":
			return userErr("--link-billing is for a first run of fugaro setup, which creates the project: this run creates no project, and fugaro links billing only to the project it creates. To link billing yourself: gcloud billing projects link <project> --billing-account=<account>")
		case o.parent != "" || o.displayName != "":
			return userErr("--parent and --display-name are for a first run of fugaro setup, which creates the project: this run creates no project")
		}
		return nil
	}
	switch {
	// The figures a creating run records are held to the rule the marker's
	// write and read share (managed.Budget.Check: a whole amount from 1 to
	// 10,000,000 units of the currency, and a three-letter uppercase ISO 4217
	// code), here, before anything is created: a value the marker would refuse
	// refuses the run that would write it, rather than creating a project whose
	// creation fact cannot then be recorded. Every creating run records one
	// (T2a), so this holds whatever the run chose — an explicit figure as much
	// as a default, which is checked by construction and can never fail here.
	// A half trio is not judged here: check's own rule refuses it, in the words
	// that say which flag is missing, and a figure is what this case reads.
	case o.budget > 0 && o.budgetCurrency != "" && o.billingAccount != "" &&
		(managed.Budget{Amount: o.budget, Currency: o.budgetCurrency}).Check() != nil:
		return userErr("%v. Pass --budget as a whole amount from %d to %d, and --budget-currency as its three-letter ISO 4217 code in upper case (USD)", (managed.Budget{Amount: o.budget, Currency: o.budgetCurrency}).Check(), managed.MinBudgetAmount, managed.MaxBudgetAmount)
	case o.forget || o.configOnly || o.printVars:
		return userErr("--create-project creates a project; it excludes --forget, --config-only and --print-vars")
	case o.cloud.gcpProject == "":
		return userErr("fugaro setup creates a new GCP project and needs --gcp-project <id>: the new ID (fugaro setup never uses the gcloud default project)")
	// A run that creates has no installation to carry the account from:
	// check()'s trio rule lets an explicit --budget take the account the
	// installation's own state records (R7), and this run's installation is
	// what it is about to make. Refused here, at the door, and not at the
	// state read that rule would otherwise fall back to — that read is the
	// installation stage's, and the project, its Firebase link, its billing
	// and its APIs are all made before it, so a run that ended there would
	// have changed cloud and left nothing that says why.
	case o.billingAccount == "" && o.budget > 0 && o.budgetCurrency != "":
		return userErr("a budget needs --billing-account: this run creates the project, so there is no installation whose state records the account its alert was created with. Pass --billing-account <id> with --budget and --budget-currency")
	}
	// The pairing rule, read through the default (firebaseProject, D7): the
	// project this run creates is its own Firebase project, and Fugaro uses no
	// other (checkFirebaseProject).
	if err := checkFirebaseProject(o.firebaseProject(), o.cloud.gcpProject); err != nil {
		return err
	}
	if err := infra.ValidateNewProjectID(o.cloud.gcpProject); err != nil {
		return userErr("--gcp-project: %v", err)
	}
	if o.parent != "" {
		if err := infra.ValidateParent(o.parent); err != nil {
			return userErr("%v", err)
		}
	}
	if o.displayName != "" {
		if err := infra.ValidateDisplayName(o.displayName); err != nil {
			return userErr("%v", err)
		}
	}
	if o.linkBilling != "" {
		if err := infra.ValidateBillingAccount(o.linkBilling); err != nil {
			return userErr("%v", err)
		}
	}
	return nil
}

// projectStage is stage 1: the creation of the GCP project on a first run.
type projectStage struct {
	e  *initEngine
	id string

	pc *infra.ProjectClients
	// ic is the run's own clients, built on first use (initClients): the
	// footprint read and the adopted label write (init_adopt.go).
	ic   *infra.Clients
	info infra.ProjectInfo
	// adopt is whether this run adopts the project: it was there, held
	// nothing of Fugaro's and is not being deleted, so setup uses it as if it
	// had created it (the owner's ruling of 2026-11-22) and Apply writes the
	// label that makes it resumable. It is work of the stage even when
	// Firebase and billing are already in place, because the label is a write.
	adopt bool
	// todo is what the last check found to do.
	create, addFirebase, link bool
	guide                     bool   // billing is missing and is not linked by this run
	whyGuide                  string // why --link-billing was not applied, if it was given
	// started is set when Apply begins: one project per run, and one Apply.
	started bool
}

// projectClientsSeen is told the quota project of each client set built: a
// test's view of who pays, since the fakes send no quota header.
var projectClientsSeen func(quota string)

func newProjectStage(e *initEngine) *projectStage {
	return &projectStage{e: e, id: e.r.o.cloud.gcpProject}
}

func (s *projectStage) Name() string { return initflow.Project }

func (s *projectStage) o() *initOptions { return s.e.r.o }

// freshOnly is the one refusal of a project that already exists and that no
// run of fugaro setup made Fugaro's (infra.ProjectInfo.CreatedLabel): it
// holds something of Fugaro's, so nothing is created, adopted, linked or
// applied in it, and the run says which ID to change. A project that holds
// nothing of Fugaro's is not refused — it is adopted (init_adopt.go) — and
// the project an earlier run made Fugaro's is the resume.
func freshOnly(id string) error {
	return userErr("%s already exists and holds something of Fugaro's (an installation, its state, or a label fugaro setup writes): fugaro setup only adopts a project that holds nothing of Fugaro's, so pick another id (--gcp-project). Nothing was created or applied", id)
}

// freshOnlyInstalled is freshOnly for an ID that already holds a Fugaro
// installation, which the wizard finds before it asks for the name: the same
// refusal, and the one command that uses that installation from this machine
// instead (fugaro update writes the local config from it and applies nothing).
func freshOnlyInstalled(id, name, region string) error {
	return userErr("%s already exists and holds the Fugaro project %s: fugaro setup only adopts a project that holds nothing of Fugaro's, so pick another id (--gcp-project). To use that installation from this machine, run fugaro update --gcp-project %s --region %s, which writes this machine's local config from it and applies nothing", id, pluginwire.Printable(name), id, region)
}

// strictCreateRefusal is what fugaro restore's child says about a project that
// is already there: its project is new or the restore is refused, whatever the
// project carries, and nothing about it is read.
func (s *projectStage) strictCreateRefusal() error {
	return userErr("GCP project %s already exists, and this creation must make a new one (fugaro restore always creates its project): nothing was created or applied", s.id)
}

func (s *projectStage) clients(ctx context.Context) error {
	if s.pc != nil {
		return nil
	}
	pc, err := s.newClients(ctx, "")
	if err != nil {
		return err
	}
	s.pc = pc
	return nil
}

func (s *projectStage) newClients(ctx context.Context, quota string) (*infra.ProjectClients, error) {
	if projectClientsSeen != nil {
		projectClientsSeen(quota)
	}
	ep := s.e.lc.Endpoints
	pc, err := infra.NewProjectClients(ctx, infra.ProjectEndpoints{ResourceManager: ep.ResourceManager, Firebase: ep.FirebaseManagement, Billing: ep.CloudBilling,
		ServiceUsage: ep.ServiceUsage, QuotaProject: quota}, ep.NoAuth, nil)
	if err != nil {
		return nil, remote(err)
	}
	return pc, nil
}

// billToProject turns on the APIs the project is billed through, one line
// each, on clients with no quota override: the credentials' quota project
// pays, because the new project cannot yet (a preflight checked it can). Only
// then does the project become the quota of every call from here on.
func (s *projectStage) billToProject(ctx context.Context) error {
	first, err := s.newClients(ctx, "")
	if err != nil {
		return err
	}
	if err := infra.EnableForProject(ctx, first, s.id, func(api string) {
		fmt.Fprintf(s.e.r.w, "enabled %s in %s\n", api, s.id)
	}); err != nil {
		return s.fail(err)
	}
	pc, err := s.newClients(ctx, s.id)
	if err != nil {
		return err
	}
	s.pc = pc
	return nil
}

// quotaPreflight stops a run whose first enables the quota project cannot pay
// for, before the run writes anything; nothing names what it leaves untouched.
// A read it cannot make only warns.
func (s *projectStage) quotaPreflight(ctx context.Context, nothing string) error {
	quota := os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT")
	if quota == "" {
		_, quota = adcInfo()
	}
	if quota == "" {
		return userErr("no quota project in your credentials: run gcloud auth application-default set-quota-project <project>. %s", nothing)
	}
	if err := s.clients(ctx); err != nil {
		return err
	}
	off, err := infra.QuotaProjectAPIsOff(ctx, s.pc, quota)
	if err != nil {
		fmt.Fprintf(s.e.r.w, "warning: could not check the APIs on quota project %s: going on\n", sanitized(quota))
		return nil
	}
	if len(off) > 0 {
		return userErr("quota project %s has APIs off: run gcloud services enable %s --project %s and rerun. %s", sanitized(quota), strings.Join(off, " "), sanitized(quota), nothing)
	}
	return nil
}

// guided is the one line that links billing: nothing is guessed about the
// account, and no account is read. It is billing.Guided's own words (W4.2),
// which is also what the wizard's billing question (billing_prompt.go, W4.3)
// prints when it has no account to offer: one line printed in two places is
// one line, and a rewording of it cannot leave the two disagreeing.
func (s *projectStage) guided() string { return billing.Guided(s.id) }

// billingForAdmin is what the stage leaves when billing is not linked: one
// plain block, in #992's style, instead of the placeholder line. The person
// running setup may not be allowed to link billing (it takes Billing Account
// User on the account), so it says who to ask, gives the exact link line with
// the real project ID and the account's ID explained, and the exact rerun,
// which resumes the project this run created (it carries the creation label).
func (s *projectStage) billingForAdmin() initflow.Left { return s.billingForAdminBecause("") }

// billingForAdminBecause is billingForAdmin with why in front: what refused
// the link, where a link was tried.
func (s *projectStage) billingForAdminBecause(why string) initflow.Left {
	name := s.e.lc.Name
	if name == "" {
		name = s.o().name
	}
	if why != "" {
		why += " "
	}
	return initflow.Left{Stage: initflow.Project, Kind: initflow.LeftCommand,
		Text: why + "Billing is not linked to " + s.id + " yet, so setup paused here: the project and Firebase exist, and what needs billing (Cloud Run, Cloud Build, Artifact Registry, Secret Manager, the buckets) waits for it. " +
			"If you cannot link it yourself, forward this to whoever administers billing in your organization: they run the first line below with their billing account's id " +
			"(theirs to supply; they find it with gcloud billing accounts list; see docs/gcp-setup.md#not-an-owner). " +
			"Then run the second line at your own terminal: it resumes " + s.id + " and finishes the setup, and marks the project managed when the person at the terminal confirms it there",
		Commands: []string{
			billing.GcloudBin + " billing projects link " + quoteWord(s.id) + " --billing-account=<billing-account-id>",
			selfCommand() + " setup --name " + quoteWord(name) + " --gcp-project " + quoteWord(s.id),
		}}
}

// problem maps a refusal by the project APIs to a stage failure with its
// one-line fix, or to the user's to do (an API off on the quota project).
func (s *projectStage) problem(err error) (initflow.Status, error) {
	var pe *infra.ProjectError
	if errors.As(err, &pe) {
		if pe.Kind == infra.ProjectAPIOff && pe.Fix != "" {
			lf := initflow.Left{Stage: initflow.Project, Kind: initflow.LeftCommand, Text: pe.Fix}
			return initflow.Status{State: initflow.NeedsYou, Detail: pe.Error(), Left: &lf}, nil
		}
		return initflow.Status{}, &initflow.StageError{Err: remote(err), Fix: pe.Fix}
	}
	return initflow.Status{}, remote(err)
}

func (s *projectStage) read(ctx context.Context) error {
	if err := s.clients(ctx); err != nil {
		return err
	}
	info, err := infra.ReadProject(ctx, s.pc, s.id)
	if err != nil {
		return err
	}
	s.info = info
	// The fact the created account's Existed needs, recorded where it is
	// read: whether the project this run installs into was already there.
	// r.res.Created alone cannot tell a run that resumed a project an earlier
	// run created from one that never reached the creation at all (see
	// initRun.projectExisted).
	s.e.r.projectExisted = info.Exists
	s.create, s.addFirebase, s.link, s.guide, s.adopt = false, false, false, false, false
	s.e.r.resumedCreation = ""
	if !info.Exists {
		s.create = true
		s.link = s.o().linkBilling != ""
		return nil
	}
	if info.State != "" && info.State != "ACTIVE" {
		// A project being deleted is neither created nor adopted: Check and
		// Apply say what it is (a project in that state is refused before
		// anything else about it is read).
		return nil
	}
	switch {
	case s.e.r.res.Created == s.id || s.e.r.res.Adopted == s.id:
		// This run made it Fugaro's a moment ago, in this stage: the project
		// it reads again carries the label the run wrote. It is checked before
		// strictCreate, because restore's own child reads its project again
		// after creating it, and refusing that would refuse every restore.
	case s.o().strictCreate:
		return s.strictCreateRefusal()
	case info.CreatedByFugaro() || info.AdoptedByFugaro():
		// An earlier run of fugaro setup made it Fugaro's: the resume, with
		// the label's own value saying how (resumedCreation).
		s.e.r.resumedCreation = info.CreatedLabel
		// Read here, before the installation's write clears setup_pending.
		if s.e.lc != nil && s.e.lc.SetupPending != "" && info.CreatedLabel == infra.CreatedLabelValue {
			s.e.r.resumesOwnSetup = true
		}
	case info.CreatedLabel != "":
		// The key a run of fugaro setup writes, carrying a value this program
		// does not: Fugaro did not write this label, and the project is
		// refused like any other of Fugaro's rather than adopted — the
		// refusal's own words ("a label fugaro setup writes") and
		// init_adopt.go's list of what stops an adoption. Read off the
		// project the stage already read, so nothing about it is asked for
		// again.
		return freshOnly(s.id)
	default:
		// A project that is there and that no run of fugaro setup made
		// Fugaro's. It is adopted when it holds nothing of Fugaro's, and
		// refused when it holds anything (init_adopt.go).
		f, err := s.footprint(ctx)
		if err != nil {
			return err
		}
		if f.holds() {
			return freshOnly(s.id)
		}
		s.adopt = true
	}
	s.addFirebase = !info.Firebase
	if !(info.BillingKnown && info.BillingEnabled) {
		// Billing is linked to a project that already existed only when it
		// has no link at all and the read says so: an unreadable state, or a
		// link that is merely not enabled (suspended, closed), is never
		// replaced.
		given := s.o().linkBilling != ""
		switch {
		case given && info.BillingKnown && !info.BillingLinked:
			s.link = true
		case given && !info.BillingKnown:
			s.guide, s.whyGuide = true, "the project's billing cannot be read, so --link-billing is not applied (fugaro setup never replaces a link it cannot see)"
		case given:
			s.guide, s.whyGuide = true, "the project is linked to a billing account that is not enabled (suspended or closed), and fugaro setup never replaces an existing link: --link-billing is not applied"
		default:
			s.guide = true
		}
	}
	return nil
}

func (s *projectStage) Check(ctx context.Context) (initflow.Status, error) {
	if err := s.read(ctx); err != nil {
		return s.problem(err)
	}
	if st := s.info.State; s.info.Exists && st != "" && st != "ACTIVE" {
		return initflow.Status{}, &initflow.StageError{
			Err: userErr("project %s is %s: it is being deleted and cannot be used", s.id, st),
			Fix: "restore it with gcloud projects undelete " + s.id + " (within 30 days of the deletion), or choose another --gcp-project"}
	}
	note := ""
	if lb := s.o().linkBilling; lb != "" && s.info.Exists && s.info.BillingKnown && s.info.BillingEnabled {
		note = "; billing is already linked, and fugaro setup never changes an existing link (--link-billing is not applied)"
	}
	if s.create || s.addFirebase || s.link || s.adopt {
		return initflow.Status{State: initflow.Todo, Detail: s.describe() + note}, nil
	}
	if s.guide {
		lf := s.billingForAdmin()
		why := ""
		if s.whyGuide != "" {
			why = s.whyGuide + ". "
		}
		return initflow.Status{State: initflow.BillingPending, Detail: "project " + s.id + " has no billing yet (or it cannot be read): " + why + "billing pending", Left: &lf}, nil
	}
	return initflow.Status{State: initflow.Done, Detail: "project " + s.id + " exists, has Firebase and billing" + note}, nil
}

// describe is the one line of what Apply would do.
func (s *projectStage) describe() string {
	var parts []string
	if s.adopt {
		parts = append(parts, "adopt existing project "+s.id+" (it holds nothing of Fugaro's)")
	} else if !s.create && s.info.Exists {
		parts = append(parts, s.resumeLead()+":")
	}
	if s.create {
		p := "create project " + s.id
		if par := s.o().parent; par != "" {
			p += " under " + par
		} else {
			p += " with no parent"
		}
		parts = append(parts, p+" (its own confirmation; may be permanent)")
	}
	if s.create || s.addFirebase {
		parts = append(parts, "add Firebase (free)")
	}
	if s.link {
		parts = append(parts, "link billing account "+s.o().linkBilling+" (its own confirmation; may incur charges)")
	} else if s.create || s.guide {
		parts = append(parts, "billing is not linked by fugaro setup without --link-billing: "+s.guided())
	}
	return "will " + strings.Join(parts, ", ")
}

func (s *projectStage) Plan(ctx context.Context, _ initflow.Env) (initflow.Plan, error) {
	if err := s.read(ctx); err != nil {
		return initflow.Plan{}, err
	}
	if !(s.create || s.addFirebase || s.link || s.adopt) {
		return initflow.Plan{NothingToDo: !s.guide, Detail: "nothing to create"}, nil
	}
	return initflow.Plan{Detail: s.describe()}, nil
}

func (s *projectStage) Left() initflow.Left {
	if s.create || s.addFirebase || s.link || s.adopt {
		args := []string{s.o().doorName(), "--gcp-project", quoteWord(s.id)}
		if p := s.o().parent; p != "" {
			args = append(args, "--parent", quoteWord(p))
		}
		if s.o().linkBilling != "" {
			args = append(args, "--link-billing", quoteWord(s.o().linkBilling))
		}
		what := "create the project"
		if s.adopt {
			what = "adopt the existing project"
		}
		return promptLeft(initflow.Project, what+" (and link the billing account) from the banner it prints, which asks you nothing", args...)
	}
	return s.billingForAdmin()
}

// canType is whether this run has a person at its terminal: a terminal on
// stdin, none of --non-interactive and --json (a run no person watches),
// and no coding agent's session. --yes is not consulted: it confirms nothing
// here, and a person at a terminal who also passed it is still a person there.
//
// It is one predicate in one place, asked of the run, because two things ask
// it: this stage's confirmations, and the wizard's question of who may be
// asked anything (billing_prompt.go, W4.3), whose whole reason to exist is
// bounded by it — listing the operator's billing accounts is a reversal
// internal/billing's package doc limits to the flags of that list, and two
// copies of them would be two places to widen by accident.
func (r *initRun) canType() bool {
	o := r.o
	return !o.nonInteractive && !o.asJSON && agentMarker(os.Getenv, r.stdinTerminal()) == "" && r.stdinTerminal()
}

// canType is this stage's own reading of whether a person is at the terminal.
func (s *projectStage) canType() bool { return s.e.r.canType() }

// confirm is this stage's confirmation: the banner naming what the step does
// to the project, and then the run's own answer to it (confirmNow). Nothing is
// typed under it and no flag stands in for the person (T7,
// docs/no-prompt-policy): creating the project, adding Firebase to it and
// linking a billing account take no answer but the person's in either front
// door, so an answer a run carries never reaches them (stepConfirmation) and a
// person at their own terminal reads the banner and the step goes on.
func (s *projectStage) confirm(banner, question string) (bool, error) {
	r := s.e.r
	fmt.Fprintf(r.screen(), "⚠ %s\n", banner)
	if r.stepConfirmation(false) == stepLeave {
		return false, nil
	}
	ok, err := r.confirmNow(question)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	r.noteIDETerminal()
	return true, nil
}

// resumeNote is what every confirmation and the plan say about a project that
// was there before this run and that a run of fugaro setup made Fugaro's: the
// label's own value says which of the two it was — created, or adopted
// because it was there and held nothing of Fugaro's (any other existing
// project is refused before this is said) — and this run finishes what that
// one started.
func resumeNote(id, label string) string {
	if label == infra.AdoptedLabelValue {
		return "resuming project " + id + ", which carries the label " + infra.CreatedLabelKey + "=" + infra.AdoptedLabelValue + " (the label fugaro setup puts on the projects it adopts)"
	}
	return "resuming project " + id + ", which carries the creation label " + infra.CreatedLabelKey + "=" + infra.CreatedLabelValue + " (the label fugaro setup puts on the projects it creates)"
}

// resumeLead is resumeNote for this stage's project, or the other case: this
// run is the one making the project Fugaro's, by adopting it, and then the
// sentence says that instead of claiming to resume anything.
func (s *projectStage) resumeLead() string {
	if s.adopt {
		return "adopting project " + s.id + ", which exists and holds nothing of Fugaro's"
	}
	return resumeNote(s.id, s.info.CreatedLabel)
}

var safeIDRE = regexp.MustCompile(`[^a-zA-Z0-9._:-]`)

// sanitized is s cut and stripped to what a project ID or number holds, so
// nothing from the environment can inject text or control characters.
func sanitized(s string) string {
	s = safeIDRE.ReplaceAllString(s, "?")
	if len(s) > 40 {
		s = s[:40] + "..."
	}
	return s
}

// adcInfo is what the Application Default Credentials' file says: its type
// and quota project. It reads the one file ADC would (GOOGLE_APPLICATION_CREDENTIALS,
// else gcloud's well-known one) and never keeps or prints a path or a key.
func adcInfo() (kind, quota string) {
	path, err := adcFilePath(os.Getenv, runtime.GOOS)
	if err != nil {
		return "", ""
	}
	b, err := readBounded(path)
	if err != nil {
		return "", ""
	}
	var f struct {
		Type  string `json:"type"`
		Quota string `json:"quota_project_id"`
	}
	if json.Unmarshal(b, &f) != nil {
		return "", ""
	}
	return f.Type, f.Quota
}

// readBounded reads a regular file of at most 1 MiB: a FIFO or a device
// named by the environment is never opened for reading, so it cannot block.
//
// The regular-file rule is applied twice, to the path and then to the open
// descriptor, and the descriptor's answer is the one that governs the read: a
// path that answered "regular file" a moment ago can name something else by the
// time it is opened, so what is read has to be what the descriptor says it is
// rather than what the path said earlier. The check before the open stays
// because it is the one that keeps a FIFO from being opened at all — os.Open on
// one waits for a writer — so a path swapped for a FIFO in that gap can still
// block this read where a caller pointed the environment at one on purpose.
func readBounded(path string) ([]byte, error) {
	if fi, err := os.Stat(path); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

// credentialNote says whose credentials make the calls, and which project
// pays for them, without asserting more than it knows.
func (s *projectStage) credentialNote() string {
	kind, adcQuota := adcInfo()
	who := "as the account of your Application Default Credentials"
	switch kind {
	case "authorized_user":
		who = "as you (your own user credentials)"
	case "service_account":
		who = "as the SERVICE ACCOUNT in your credentials, not as you personally (GOOGLE_APPLICATION_CREDENTIALS names a service-account key): check that is the account you mean to own this project"
	}
	switch {
	case os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT") != "":
		return who + "; billed to quota project " + sanitized(os.Getenv("GOOGLE_CLOUD_QUOTA_PROJECT")) + " (GOOGLE_CLOUD_QUOTA_PROJECT)"
	case adcQuota != "":
		return who + "; billed to quota project " + sanitized(adcQuota)
	}
	return who + "; your credentials name no quota project, so calls may be refused: set one with gcloud auth application-default set-quota-project <a project of yours> (the new project cannot be its own quota project)"
}

// declined is the refusal of a step of this stage that nobody confirmed:
// nothing is typed at its confirmation any more (T7, docs/no-prompt-policy),
// and --yes never stands in for one of these three steps, so the sentence
// names the flag that did not and the one way out of it.
func (s *projectStage) declined(what string) error {
	return &initflow.NeedsYouError{Left: initflow.Left{Stage: initflow.Project, Kind: initflow.LeftPrompt,
		Text: "not confirmed (" + what + " was not confirmed): " + s.e.r.o.doorName() + " asks this step of a person at a real terminal and no flag stands in for one — rerun " + selfCommand() + " " + s.e.r.o.doorName() + " in your own terminal window, read the banner, and the step goes on; nothing further was done"}}
}

func (s *projectStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	if s.started {
		// The one-project-per-run invariant first: it holds whatever the
		// answer was, and it is the stage's own, not the run's.
		return initflow.Outcome{}, errors.New("fugaro setup creates at most one project per run: it has already acted in this run")
	}
	if !env.Interactive || !s.canType() {
		return initflow.Outcome{}, &initflow.NeedsYouError{Left: s.Left()}
	}
	s.started = true
	if s.create {
		if err := s.quotaPreflight(ctx, "Nothing was created"); err != nil {
			return initflow.Outcome{}, err
		}
	}
	if err := s.read(ctx); err != nil {
		return initflow.Outcome{}, s.fail(err)
	}
	if st := s.info.State; s.info.Exists && st != "" && st != "ACTIVE" {
		return initflow.Outcome{}, userErr("project %s is %s: it is being deleted and cannot be used", s.id, st)
	}
	// Adopt and resume reach billToProject too, so the same payer check runs
	// before any confirmation or write.
	if !s.create && s.info.Exists {
		if err := s.quotaPreflight(ctx, "Nothing was changed"); err != nil {
			return initflow.Outcome{}, err
		}
	}
	r, o := s.e.r, s.o()
	created := false
	var did []string
	if s.create {
		parent := "no parent (it is not in any organization or folder)"
		if o.parent != "" {
			parent = "parent " + o.parent
		}
		name := o.displayName
		if name == "" {
			name = s.id
		}
		s.billingHeadsUp()
		ok, err := s.confirm(fmt.Sprintf("this CREATES the Google Cloud project %q, whose ID is permanent and can never be reused.\n"+
			"  display name %q; %s; Firebase is added; %s",
			s.id, name, parent, s.credentialNote()), "create the project "+s.id+"?")
		if err != nil {
			return initflow.Outcome{}, err
		}
		if !ok {
			return initflow.Outcome{}, s.declined("the creation of project " + s.id)
		}
		spec := infra.CreateSpec{ID: s.id, DisplayName: name, Parent: o.parent, OnOperation: func(op string) {
			fmt.Fprintf(r.stageDetail(), "creating project %s (operation %s): if this run stops before it is readable, wait a few minutes and rerun with the same ID\n", s.id, op)
		}}
		if err := infra.CreateProject(ctx, s.pc, spec); err != nil {
			return initflow.Outcome{}, s.failCreate(err)
		}
		if err := infra.WaitReadable(ctx, s.pc, s.id); err != nil {
			return initflow.Outcome{}, s.fail(err)
		}
		r.res.Created = s.id
		created = true
		did = append(did, "created project "+s.id)
		fmt.Fprintf(r.w, "created project %s\n", s.id)
		s.addFirebase = true
	} else if s.addFirebase {
		ok, err := s.confirm(fmt.Sprintf("%s: it has no Firebase, and this ADDS Firebase to it (free; Firebase is how Fugaro keeps its budget and dashboard data), %s. Nothing else about the project changes.", s.resumeLead(), s.credentialNote()), "add Firebase to project "+s.id+"?")
		if err != nil {
			return initflow.Outcome{}, err
		}
		if !ok {
			return initflow.Outcome{}, s.declined("adding Firebase to project " + s.id)
		}
	}
	if created || s.info.Exists {
		if err := s.billToProject(ctx); err != nil {
			return initflow.Outcome{}, err
		}
	}
	if s.adopt {
		// The one write of the adoption, and the first thing this run does to
		// the project: nothing about the adoption itself is confirmed — the
		// run decided on what it read of the project, and the read is the
		// whole of the gate (the owner's ruling of 2026-11-22) — and the
		// label is what a later run resumes this one by (init_adopt.go).
		// It goes after the confirmations above and before the steps they
		// confirm, so a step nobody confirmed leaves the project as it was.
		if err := s.markAdopted(ctx); err != nil {
			return initflow.Outcome{}, err
		}
		r.res.Adopted = s.id
		did = append(did, "adopted existing project "+s.id)
		fmt.Fprintf(r.w, "adopted existing project %s (it held nothing of Fugaro's)\n", s.id)
	}
	if s.addFirebase {
		if err := infra.RetryUserProjectDenied(ctx, func() error { return infra.AddFirebase(ctx, s.pc, s.id) }); err != nil {
			return initflow.Outcome{}, s.fail(err)
		}
		if err := infra.RetryUserProjectDenied(ctx, func() error { return infra.VerifyFirebase(ctx, s.pc, s.id) }); err != nil {
			return initflow.Outcome{}, s.fail(err)
		}
		did = append(did, "added Firebase")
		fmt.Fprintf(r.w, "added Firebase to project %s\n", s.id)
	}
	if s.info.Exists && s.info.BillingKnown && s.info.BillingEnabled {
		// A project that was already there and already has billing: neither
		// the billing question nor a link happens, and this is the one line
		// that says so. It names no account — none of this stage's modes
		// prints the account a project is linked to (infra.ProjectInfo has no
		// field for one).
		fmt.Fprintf(r.w, "billing is already linked to project %s: nothing was linked, and fugaro setup never changes an existing link\n", s.id)
	}
	switch {
	case s.link:
		acct := o.linkBilling
		lead := ""
		if !created {
			lead = s.resumeLead() + ": "
		}
		ok, err := s.confirm(fmt.Sprintf("%sthis LINKS billing account %s to project %s: what Fugaro runs there may incur charges.\n"+
			"  undo with: gcloud billing projects unlink %s", lead, acct, s.id, quoteWord(s.id)), "link billing account "+acct+" to project "+s.id+"?")
		if err != nil {
			return initflow.Outcome{}, err
		}
		if !ok {
			return initflow.Outcome{}, s.declined("linking billing account " + acct)
		}
		if err := infra.RetryUserProjectDenied(ctx, func() error { return infra.LinkBilling(ctx, s.pc, s.id, acct, !created) }); err != nil {
			var pe *infra.ProjectError
			if errors.As(err, &pe) && pe.Kind == infra.ProjectLinkGuard {
				fmt.Fprintln(r.w, pe.Error())
				return initflow.Outcome{}, s.pause(did)
			}
			if errors.As(err, &pe) && pe.Refused {
				// The link was refused (a missing role, a closed account): not
				// a failure of the setup, a pause until whoever administers
				// billing links it. The service's own text is printed above
				// the block, so nothing it said is hidden.
				fmt.Fprintln(r.w, err.Error())
				return initflow.Outcome{}, s.pauseBecause(did, s.refusedLinkWhy(acct))
			}
			return initflow.Outcome{}, s.fail(err)
		}
		if err := infra.RetryUserProjectDenied(ctx, func() error { return infra.VerifyBilling(ctx, s.pc, s.id) }); err != nil {
			return initflow.Outcome{}, s.fail(err)
		}
		did = append(did, "linked billing")
		fmt.Fprintf(r.w, "linked billing account %s to project %s\n", acct, s.id)
	case s.guide || s.create:
		// What was done is on the account above; billing is whoever
		// administers it.
		return initflow.Outcome{}, s.pause(did)
	}
	return initflow.Outcome{Changed: len(did) > 0, Detail: strings.Join(did, ", ")}, nil
}

// billingHeadsUp is the one line said before the creation's confirmation
// when the billing question found no account this run could link (the list
// could not be read, or was empty) and none was given: the person may not be
// able to link billing. It never blocks the creation (the owner's ruling of
// 2026-10-23): setup creates the project and pauses at billing.
func (s *projectStage) billingHeadsUp() {
	if !s.e.r.billingUnlisted || s.o().linkBilling != "" {
		return
	}
	fmt.Fprintf(s.e.r.w, "heads-up: you may not be able to link billing; setup will create the project and pause at billing, and say what to forward to whoever administers billing in your organization (docs/gcp-setup.md#not-an-owner)\n")
}

// pause is what Apply returns when the project's own steps are done and
// billing is not linked: a BillingPausedError, which the loop records as
// billing-pending (not a failure) while the stages that need billing wait. A
// first run writes its local config here, marked as a setup paused for billing
// (localcfg.Config.SetupPending), so the rerun resumes exactly here.
func (s *projectStage) pause(did []string) error { return s.pauseBecause(did, "") }

func (s *projectStage) pauseBecause(did []string, why string) error {
	if s.e.old == nil && s.e.path != "" {
		next := *s.e.lc
		next.SetupPending = "billing"
		// The bake answer travels with the config, and the rebuild it costs is
		// said here as it is in writeConfig (carryBakeAnswer, init.go): this
		// path writes the switch and this run never reaches writeConfig at all,
		// so a run that answered the question would otherwise write it in
		// silence — and an answer written nowhere would be one no later run
		// could recover.
		carried := s.e.r.carryBakeAnswer(&next)
		s.e.r.carryPauseAnswers(&next)
		if err := s.e.r.writeLocalConfig(&next, s.e.path, nil, true); err != nil {
			return err
		}
		if carried {
			s.e.r.noteBakeRebuild()
		}
	}
	detail := "billing pending"
	if len(did) > 0 {
		detail = strings.Join(did, ", ") + "; billing pending"
	}
	return &initflow.BillingPausedError{Left: s.billingForAdminBecause(why), Detail: detail}
}

// carryPauseAnswers puts the wizard's rigor and budget answers into a pre-apply
// write: the pause and a failed apply both stop the run before writeConfig, and
// an answer written nowhere would be asked again on the rerun (#6108).
func (r *initRun) carryPauseAnswers(next *localcfg.Config) {
	r.carryRigorAnswer(next)
	if r.o.budget > 0 {
		next.BudgetPending = &localcfg.BudgetPending{Amount: float64(r.o.budget), Currency: r.o.budgetCurrency, CurrencyChosen: r.currencyChosen()}
	}
}

// writeFirstApplyPending arms the write a creating first run makes just before
// its first apply: the config with setup_pending: installation and the run's
// members, so a rerun after a failed apply resumes as a first run
// (resumesFirstApply). A run that is not a creating first run arms nothing.
func (e *initEngine) writeFirstApplyPending() {
	if !e.firstRun() || e.r.o.planOnly || e.path == "" || (e.r.res.Created == "" && e.r.res.Adopted == "" && e.r.resumedCreation == "") {
		return
	}
	e.r.beforeFirstApply = func() error {
		next := *e.lc
		next.SetupPending = "installation"
		next.Terraform.Operators = slices.Clone(e.spec.Launchers)
		next.Terraform.Admins = slices.Clone(e.spec.Operators)
		carried := e.r.carryBakeAnswer(&next)
		e.r.carryPauseAnswers(&next)
		if err := e.r.writeLocalConfig(&next, e.path, e.old, true); err != nil {
			return err
		}
		if carried {
			e.r.noteBakeRebuild()
		}
		return nil
	}
}

// refusedLinkWhy is the refused link in one sentence, for the pause's block.
func (s *projectStage) refusedLinkWhy(account string) string {
	return "Fugaro could not link billing account " + account + " to project " + s.id + ": your account is missing a role the link needs (Billing Account User on the account, and Owner or Project Billing Manager on the project), or the account is closed or at its limit of linked projects."
}

// fail keeps the services' own text (verbatim) and the fix, and exit codes.
func (s *projectStage) fail(err error) error {
	var pe *infra.ProjectError
	if errors.As(err, &pe) {
		if pe.Kind == infra.ProjectTaken || pe.Kind == infra.ProjectDeleted {
			return &initflow.StageError{Err: userErr("%v", err), Fix: pe.Fix}
		}
		return &initflow.StageError{Err: remote(err), Fix: pe.Fix}
	}
	return remote(err)
}

// The owner's ruling of 2026-10-23: the only supported path is a project this
// run creates and links, so the two calls that make one -- Cloud Resource
// Manager's create and Cloud Billing's link -- are the two a person may be
// refused. Where they are, the API's own answer is not an answer: it names a
// permission or a constraint and neither what to ask for nor whom to ask.
// refusedCreate says that for the creation, and a refused link pauses the run with refusedLinkWhy (pauseBecause); infra.ProjectError.Refused says when
// a failure is that case and nothing else does. Every other failure -- a
// quota, an ID someone else holds, an API that is off -- keeps the message it
// always had (fail), and the message here carries the service's own text under
// the helpful line, so nothing the API said is hidden.

// refusedCreate is what a refused creation says: what happened, and what to
// ask the organization for.
func (s *projectStage) refusedCreate() string {
	return "Fugaro could not create the project " + s.id + ": your Google account is not allowed to create projects in your organization. " +
		"Ask your organization's admin (IT) for the Project Creator role on the organization or a folder. If they create the project for you instead, rerun this command with the same --gcp-project: fugaro setup adopts a project that already exists and holds nothing of Fugaro's. " +
		"See docs/gcp-setup.md#not-an-owner."
}

// failCreate is fail for the creation: a recognised refusal
// is a user error (exit 1, the reader's to act on) whose message is the
// helpful line with the service's own text under it.
func (s *projectStage) failCreate(err error) error { return s.failRefused(err, s.refusedCreate()) }

func (s *projectStage) failRefused(err error, help string) error {
	var pe *infra.ProjectError
	if errors.As(err, &pe) && pe.Refused {
		return &initflow.StageError{Err: userErr("%s\n%s", help, err), Fix: pe.Fix}
	}
	return s.fail(err)
}

// Verify re-reads the project: Apply verified each step it took; this is
// the closing check that nothing is left half done.
func (s *projectStage) Verify(ctx context.Context) error {
	// This read is billed to the project itself, whose APIs were just enabled.
	if err := infra.RetryUserProjectDenied(ctx, func() error { return s.read(ctx) }); err != nil {
		return s.fail(err)
	}
	if !s.info.Exists || !s.info.Firebase {
		return fmt.Errorf("project %s is not ready after the apply (exists: %v, Firebase: %v)", s.id, s.info.Exists, s.info.Firebase)
	}
	return nil
}

// defaultAccountRolesDue is whether this setup is the one that made the
// project: it created it now, or it resumes the unfinished setup this machine's
// own config records on a project labelled created. The label alone is not
// enough: it is forgeable, and a later setup would take back a grant the owner
// added on purpose.
func (e *initEngine) defaultAccountRolesDue() bool {
	r := e.r
	if r.o.doorName() != setupDoor.name || r.o.planOnly || r.gcpProject == "" || e.c == nil {
		return false
	}
	return r.madeTheProject()
}

// madeTheProject is whether this setup created the project, now or in the
// unfinished setup it resumes.
func (r *initRun) madeTheProject() bool {
	return r.o.doorName() == setupDoor.name && !r.o.planOnly && r.gcpProject != "" &&
		(r.res.Created == r.gcpProject || (r.resumesOwnSetup && r.resumedCreation == infra.CreatedLabelValue))
}

// pausedForBilling is whether the run stopped at a stage that paused for
// billing (BillingPending): the project exists and waits for whoever
// administers billing, and everything that needs billing waits with it. That
// is one of the two states where a created project's default accounts keep
// their primitive roles, the failed run being the other.
func (r *initRun) pausedForBilling() bool {
	for _, s := range r.res.Stages {
		if s.State == initflow.BillingPending {
			return true
		}
	}
	return false
}

// removeDefaultAccountRoles runs after every stage that enables an API, so the
// default accounts exist. It never fails the setup: a failed removal is one
// warning with doctor's own line.
func (e *initEngine) removeDefaultAccountRoles(ctx context.Context) {
	if !e.defaultAccountRolesDue() {
		return
	}
	r := e.r
	removed, err := infra.RemoveDefaultAccountRoles(ctx, e.c, r.gcpProject)
	if err != nil {
		fmt.Fprintf(r.progress(), "removing the default accounts' primitive roles on %s: %v\n", r.gcpProject, err)
		r.warn("could not remove the default accounts' primitive roles; fugaro doctor names the gcloud line")
		return
	}
	if len(removed) > 0 {
		fmt.Fprintf(r.screen(), "removed the default accounts' primitive roles: %s\n", strings.Join(removed, ", "))
	}
}

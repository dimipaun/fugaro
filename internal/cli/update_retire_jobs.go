package cli

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// This file is issue #3686's second half: retiring a shared project job.
//
// A project job is one instance of modules/project per (profile, provider,
// account), its for_each key IS the job's Cloud Run name, and the module
// protects the job from deletion. So the job of a triple the configuration no
// longer declares is an instance nothing can delete: an apply let through
// removes its launchers' grants and then fails on the deletion protection,
// leaving a job nobody can launch. That is why internal/infra's
// RefuseProjectJobDeletes stops the whole update on such a plan, and why the
// retirement has to happen BEFORE the plan that would carry it:
//
//   - the addresses of an instance this run retires leave Terraform's state,
//     which destroys nothing (infra.Removals: the job's own address is the
//     protected one, and only it);
//   - the job itself is deleted through the Cloud Run API, under the labels
//     its own state row carries (infra.ProjectJobStateLabels);
//   - the apply then deletes what the instance owned beside it — its service
//     account and its grants — from a plan whose deletes are the
//     retirement's own addresses and nothing else (infra.RetireAllowDelete).
//
// The job model's own jobs are retired by the same walk (J2b): a profile job is
// one instance of modules/profilejob per (profile, catalog entry), its module
// hard-codes the same deletion_protection, and the pair a configuration stops
// declaring — a profile removed from the local config, an entry dropped from
// the project layer's mapping — is the same plan. So the two families differ in
// three things only: the key their instances' names are declared under, the
// listing that finds their jobs in the cloud, and the words a message calls one
// (jobFamilies below). A profile job owns no service account and no grant of
// its own — it runs on the one account the root creates (J2a) — so its state
// removal is the job's own row and nothing else.
//
// # An instance a run is on is left exactly as it is
//
// Deleting a job cancels the execution on it, and the run that dies with it
// is a person's work going away with no report anywhere (infra.InFlightJobs'
// own rule). So the question is asked before anything is deleted, and an
// instance the answer keeps — an execution that has not finished, an
// execution list that could not be read, a delete this operator may not make,
// a listing that could not be read at all — is not taken apart in any part:
// its job, its service account, its grants and its state rows all stay, and
// the job goes back into the document this run plans, whole, out of the
// record the machine holds of the installation (carryKeptProjectJobs). The
// plan then produces no address of it, and the next update retires it once
// the execution has finished. That is the same shape the project copies use
// (update_retire_copies.go's G4): the state and the record are not what makes
// a job findable — its own labels are — and what the retirement deletes is
// only ever what it has left whole behind it.
//
// Nothing this step does fails an update by itself. A listing that could not
// be read deletes nothing this run and the next one asks again; a delete this
// operator may not make is a warning naming the gcloud command that finishes
// it; the state removal is the one half a failure is not forgiven on, and that
// is Terraform's own refusal to follow (RefuseProjectJobDeletes names the
// address it refuses).
//
// # The switch retires both project axes whole (J5a, D3602)
//
// Once the job model's switch is on, an installation's launches run on the
// profile jobs (J4), and the per-account coding jobs and their review twins
// have no caller left: they are what this step retires, whether or not the
// configuration still names their triple. The switch is read from the mapping
// the update publishes — and only when it names every workflow of every
// declared repository (jobModelSwitchOn): a workflow it leaves behind is one
// the launcher still sends to a per-account job, so a switch one workflow short
// keeps the old jobs (D3604). With the switch whole, the two keys the old axes
// are declared under leave the document this run plans
// (infra.WithoutOldProjectJobs) so the plan neither produces nor deletes their
// instances, and everything below — the in-flight skip, the carry, the state
// removal — is the rule this file has always applied. A skipped switch keeps
// the old jobs: they are what that installation still launches on.
//
// # Why the plan is not the source, and the document is
//
// What this run stops managing is read from the STATE and from the document
// the plan itself reads (the workdir's terraform.tfvars.json, every carry
// included): a job the config stopped composing but a carry kept is one the
// plan still produces, and a retirement asking the config instead would
// delete what a release is keeping (infra.ProjectJobRetirements).

// retiresProjectJobs is whether this door retires a project job at all: the
// upgrade and the account switch, which are the two ways a config stops
// declaring a job's triple — the owner edits the profile, or the switch moves
// its account. Both converge the same installation root, and both leave the
// installation with nothing half-done, which is what the retirement is for.
func retiresProjectJobs(door string) bool {
	return door == updateDoor.name || door == accountsSwitchDoor
}

// jobModelSwitchOn is whether this installation's launches already moved to
// the profile jobs (J4): the workflow-to-entry mapping the config carries names
// a profile job for every workflow of every repository the config declares. J4
// publishes a mapping it kept and drops one it did not, so the mapping an
// update reads back is the switch's own state — an installation whose switch
// was skipped carries none, and the old jobs it still launches on stay (J5a,
// D3602).
//
// It is infra.ProjectJobModelSwitchOn, which is the same question the
// credentials refresh asks before it holds the service's two legacy tables to
// the jobs the installation's record still names (J5b): one predicate, so the
// retirement and the tables it forgets cannot disagree about which axes are
// gone.
func jobModelSwitchOn(lc *localcfg.Config) bool { return infra.ProjectJobModelSwitchOn(lc) }

// retireProjectJobs retires the project jobs the document this run applies no
// longer declares and leaves whole the ones no run may be taken off, and
// returns the addresses of the retirements for the plan's own allow-list.
// It runs after terraform is initialised and before the first plan, because
// the state removal is the mutation that plan depends on.
//
// The returned set is every address of the instances this run retires (the
// job, its service account and its grants), which is what the guard and the
// managed gate are given: the plan's deletes at those addresses are this run's
// own, and at no other address may a delete pass. An instance this run keeps
// is not among them, and its rows stay in the state.
func (r *initRun) retireProjectJobs(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) ([]infra.Retirement, error) {
	// --plan-only changes nothing anywhere, and both halves of this step do.
	if r.o.planOnly || !retiresProjectJobs(r.o.doorName()) {
		return nil, nil
	}
	// A coding agent's session the gate admitted is admitted to the plan's
	// document, and the job's delete and the state removal are no part of it:
	// the next update in the owner's own terminal retires them.
	if r.gateLeavesTheIAMCall() {
		return nil, nil
	}
	vars, err := wd.Vars()
	if err != nil {
		return nil, userErr("reading the installation's tfvars: %v", err)
	}
	// The switch is the record that outlives the update that made it: the
	// workflow-to-entry mapping J4 kept is published, and this run reads it
	// back. A mapping absent is a skipped switch, and the old jobs then stay —
	// they are what that installation still launches on — so the two project
	// axes keep the document's own rule and nothing below this line applies.
	if !jobModelSwitchOn(r.lc) {
		// A mapping that is there and short of a workflow is said, not passed
		// in silence: this installation did switch, and the reason its old jobs
		// stay is a workflow still launching on them (D3604).
		if r.lc != nil && len(r.lc.WorkflowImages) > 0 {
			fmt.Fprintln(r.w, "the job switch does not name every workflow, so launches still reach the per-account jobs and this update retires none")
		}
	} else {
		next, err := infra.WithoutOldProjectJobs(vars)
		if err != nil {
			return nil, userErr("%v", err)
		}
		if !bytes.Equal(next, vars) {
			if err := wd.WriteVars(next); err != nil {
				return nil, userErr("writing the installation's tfvars: %v", err)
			}
			vars = next
		}
	}
	declared, err := infra.DeclaredProjectJobs(vars)
	if err != nil {
		return nil, userErr("%v", err)
	}
	st, err := t.ShowState(ctx)
	if err != nil {
		return nil, remote(err)
	}
	rets, err := infra.ProjectJobRetirements(vars, st)
	if err != nil {
		return nil, userErr("%v", err)
	}
	var kept []string
	var byFamily []jobFamilyRetire
	var rows []infra.Retirement
	if len(rets) > 0 {
		// A row no update retires by itself stops the whole set: a table entry
		// this program has not decided on, or a resource the project module grew
		// that holds data, is not something an unasked update takes down, and
		// taking the rest of the instance apart around it would be half a
		// retirement. Nothing was removed and nothing was deleted when this fires.
		if stops := infra.ProjectJobRetireStops(rets); len(stops) > 0 {
			var b strings.Builder
			fmt.Fprintf(&b, "this update does not retire the %d project %s its configuration no longer declares: nothing was removed from Terraform's state and nothing was deleted.\n",
				len(stops), plural(len(stops), "job resource", "job resources"))
			for _, s := range stops {
				fmt.Fprintf(&b, "  %s — %s\n", s.Address, s.Why)
			}
			b.WriteString("The project module is not one this release retires: report it, and keep the job declared until then.")
			return nil, userErr("%s", b.String())
		}
		kept, byFamily = r.deleteRetiredJobs(ctx, c, spec, declared, rets)
		// An instance this run could not take down is a change left for a later
		// update, and this run writes no fingerprint over one: the next run would
		// skip the installation root before reaching this step (D3450).
		r.rootDeferred = r.rootDeferred || len(kept) > 0
		// An instance this run keeps stays WHOLE: its rows stay in Terraform's
		// state, no delete at its addresses is admitted to the plan, and its job
		// goes back into the document the plan is made from, out of the record this
		// machine holds (carryKeptProjectJobs). Nothing about it is this run's to
		// take apart, so the plan produces no address of it, and the next update
		// retires it once the execution has finished. Removing its job's row
		// instead — what this step used to do — left the apply below free to
		// destroy the service account and the grants the run in flight reaches the
		// runs bucket and Vertex through; and leaving the row in place without the
		// job in the document is a plan that deletes a protected job, which refuses
		// the whole update.
		rows = infra.ProjectJobRetiredRows(rets, kept)
		if len(kept) > 0 {
			if err := r.carryKeptProjectJobs(wd, kept); err != nil {
				return nil, err
			}
		}
	}
	// The service forgets the accounts of the jobs this run retires (J5b), and
	// the refresh is asked on EVERY switched update whatever that update retires:
	// prepare's own runs over the record before WithoutOldProjectJobs takes the
	// old declarations out of it, so an update that retires nothing — an
	// installation whose old jobs are all gone — would otherwise leave the rows
	// the config still derives for them, and the next apply would admit accounts
	// of jobs the installation does not hold. Asked here, over the document the
	// strip and the carry have just left, the same refresh forgets them: the jobs
	// a run in flight kept are the ones it still names, and their rows stay.
	if err := r.forgetRetiredJobAccounts(wd); err != nil {
		r.warn(fmt.Sprintf("the credentials service's job table was not refreshed: %v", err))
	}
	if len(rets) == 0 {
		return nil, nil
	}
	// The addresses of the instances this run retires leave Terraform's state
	// before the plan, which destroys nothing: the job is already gone (it was
	// deleted above, or somebody deleted it by hand), and what the instance
	// owned beside it is the apply's.
	removed, gone, err := infra.RemoveFromState(ctx, t.StateRm, infra.Removals(st.Addresses(), rows))
	if err != nil {
		r.warn(fmt.Sprintf("the jobs this update retires stay in Terraform's state: %s", safetext.FieldErr(err)))
		return rows, nil
	}
	for _, f := range jobFamilies {
		n := 0
		for _, a := range removed {
			if f.is(a) {
				n++
			}
		}
		if n > 0 {
			fmt.Fprintf(r.w, "removed %d retired %s from Terraform's state; nothing was destroyed\n", n, plural(n, f.one, f.many))
		}
	}
	for _, a := range gone {
		r.warn(a + " was already out of Terraform's state")
	}
	for _, f := range byFamily {
		if f.deleted > 0 || f.kept > 0 {
			fmt.Fprintf(r.w, "retired %s: %d deleted, %d left for a later update\n", f.many, f.deleted, f.kept)
		}
	}
	return rows, nil
}

// carryKeptProjectJobs puts the jobs of the kept instances back into the
// workdir's document, whole, out of the record this machine holds (the tfvars
// the workdir held before this run, infra.Workdir.PrevVars): the plan this run
// makes then produces no address of them, which is what "left exactly as it is"
// means for an instance this run must not take apart.
//
// A name the record does not hold is one nothing can be carried for, and it is
// said in one line rather than passed in silence: this run cannot keep that
// instance whole, so the plan below refuses it, and the update that meets the
// job with no execution on it retires it.
func (r *initRun) carryKeptProjectJobs(wd *infra.Workdir, names []string) error {
	vars, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's tfvars: %v", err)
	}
	next, carried, err := infra.CarriedProjectJobNames(vars, wd.PrevVars, names)
	if err != nil {
		return userErr("%v", err)
	}
	if len(carried) > 0 {
		if err := wd.WriteVars(next); err != nil {
			return userErr("writing the installation's tfvars: %v", err)
		}
	}
	carriedSet := make(map[string]bool, len(carried))
	for _, n := range carried {
		carriedSet[n] = true
	}
	for _, n := range names {
		if !carriedSet[n] {
			r.warn(fmt.Sprintf("job %s: this machine's record does not name it, so it cannot be left whole; retry once the run on it has finished", n))
		}
	}
	return nil
}

// forgetRetiredJobAccounts brings the credentials service's two legacy tables
// up to date with the document this run has just left: every row of them whose
// job the document no longer declares is dropped — with the job model's switch
// off too (R1) — and the rows of the jobs a run in flight kept, the ones the
// carry put back, stay (infra.ForgetUndeclaredJobRows, J5b).
//
// With the switch on it is the same refresh prepare runs, asked again at the
// one moment it can see the retirement's own answer; the refresh returns the
// document alone, so the filter is run over the bytes it was handed to name the
// rows it dropped. With the switch off the union is the rule and nothing
// removes a row there (D3472), so the filter alone is applied, over the
// document this run has composed: the job a run in flight kept is carried back
// into it before this runs and keeps its row, and a job newly declared on a
// door that does not retire keeps its row because this step never runs there
// (F7). Calling the refresh twice costs nothing: it is a function of the
// document and the config, and the second call derives nothing new for a
// switched installation.
//
// The drop is said in one line, how many rows left and the profiles they
// belonged to; nothing is printed when none drop.
func (r *initRun) forgetRetiredJobAccounts(wd *infra.Workdir) error {
	vars, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's tfvars: %v", err)
	}
	if !infra.CredentialsServicePresent(vars) {
		// No service deployed: there is no table for a retired job's account to
		// be admitted by, and nothing to refresh.
		return nil
	}
	var next []byte
	var droppedShared []infra.CredentialsSharedJob
	var droppedReview []infra.CredentialsReviewJob
	if infra.ProjectJobModelSwitchOn(r.lc) {
		next, err = infra.RefreshCredentialsServiceJobAccounts(vars, r.lc)
		if err != nil {
			return err
		}
		// The refresh returns only bytes, so the filter is asked over the same
		// document to name the rows it dropped.
		if _, droppedShared, droppedReview, err = infra.ForgetUndeclaredJobRows(vars); err != nil {
			return err
		}
	} else if next, droppedShared, droppedReview, err = infra.ForgetUndeclaredJobRows(vars); err != nil {
		return err
	}
	r.sayForgottenJobRows(droppedShared, droppedReview)
	if bytes.Equal(next, vars) {
		return nil
	}
	return wd.WriteVars(next)
}

// sayForgottenJobRows prints the one line a dropped row is reported with: how
// many rows left the credentials service's two legacy tables, and the profiles
// they named, each once. Nothing is printed when none dropped, so an update
// that forgets nothing stays as quiet as it was.
func (r *initRun) sayForgottenJobRows(shared []infra.CredentialsSharedJob, review []infra.CredentialsReviewJob) {
	n := len(shared) + len(review)
	if n == 0 {
		return
	}
	profiles := make([]string, 0, n)
	for _, row := range shared {
		profiles = append(profiles, row.Profile)
	}
	for _, row := range review {
		profiles = append(profiles, row.Profile)
	}
	slices.Sort(profiles)
	profiles = slices.Compact(profiles)
	fmt.Fprintf(r.w, "the credentials service forgot %d %s of retired jobs: %s\n",
		n, plural(n, "row", "rows"), strings.Join(profiles, ", "))
}

// jobFamily is one module of the installation root that deploys one job per
// configuration entry and protects it from deletion: the shared project jobs
// (the two axes of issue #3686) and the job model's own profile jobs (J2b). The
// retirement walks both the same way, and they differ in three things only: the
// axes their instances' names are declared under, the listing that finds their
// jobs in the cloud, and the words a message calls one.
type jobFamily struct {
	one  string
	many string
	axes []string
	is   func(addr string) bool
	list func(ctx context.Context, c *infra.Clients, gcpProject, region string) ([]infra.LiveProjectJob, bool, string)
}

var jobFamilies = []jobFamily{
	{
		one: "project job", many: "project jobs",
		axes: []string{infra.ProjectJobAxis, infra.ProjectReviewJobAxis},
		// A row of a project instance is one of the profile module's only when
		// it is that module's own address, and no other reader asks.
		is:   func(addr string) bool { return !infra.ProfileJobAddress(addr) },
		list: infra.LiveProjectJobs,
	},
	{
		one: "profile job", many: "profile jobs",
		axes: []string{infra.ProfileJobAxis},
		is:   infra.ProfileJobAddress,
		list: infra.LiveProfileJobs,
	},
}

// jobFamilyRetire is what one family's half of the deletion did, in the words
// the run reports it with. The kept names themselves are the caller's own list;
// this is only how many of them were this family's.
type jobFamilyRetire struct {
	one, many     string
	deleted, kept int
}

// deleteRetiredJobs deletes, through the Cloud Run API, every job of this
// installation, in either family, that the document no longer declares and that
// has no execution in flight, and reports the names of the instances it left
// and what each family's half did.
//
// The set is the CLOUD's, not the state's: a job is findable by the labels its
// module writes on it, so a job an earlier update could not delete — a run in
// flight then, a call that operator could not make — is one this run, or the
// next, finishes. A job a later config declares again is skipped here and kept
// by the plan, exactly as its state row is.
func (r *initRun) deleteRetiredJobs(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec, declared map[string]map[string]bool, rets []infra.Retirement) (kept []string, byFamily []jobFamilyRetire) {
	for _, f := range jobFamilies {
		counts := jobFamilyRetire{one: f.one, many: f.many}
		live, answered, warning := f.list(ctx, c, spec.Project, spec.Region)
		if !answered {
			// Fail closed: "could not look" and "nothing is there" must never be
			// the same answer for a call that deletes a job. Every instance of this
			// family stays, one update older than the run that may be on it, and
			// each of them is left whole rather than taken apart around a job this
			// run cannot read: the state rows stay, and the jobs go back into the
			// document the plan is made from.
			r.warn(warning)
			names := infra.ProjectJobInstanceNames(rets, f.axes...)
			kept = append(kept, names...)
			counts.kept = len(names)
			byFamily = append(byFamily, counts)
			continue
		}
		for _, j := range live {
			if declaredOn(declared, f.axes, j.Name) {
				continue
			}
			busy, read, why := infra.JobInFlight(ctx, c, spec.Project, j.Region, j.Name)
			if !read {
				r.warn(fmt.Sprintf("%s %s: %s, so it stays and a later update asks again", f.one, j.Name, why))
				kept = append(kept, j.Name)
				counts.kept++
				continue
			}
			if busy {
				r.warn(fmt.Sprintf("%s %s: a run in flight is on it, so it is not destroyed; a later update retires it", f.one, j.Name))
				kept = append(kept, j.Name)
				counts.kept++
				continue
			}
			// The job is deleted under the labels its own STATE ROW carries, never
			// under the ones the listing that found it matched: those are the pairs
			// the listing filtered on, so a delete judged by them is judged by
			// nothing, while a job whose labels have moved off the recorded ones is
			// not the job this run is finishing (infra.HasMarks, in
			// deleteOrphanedJob).
			want := infra.ProjectJobStateLabels(rets, j.Name)
			if want == nil {
				// A state that holds no row for it: an earlier run removed the
				// address and its own delete did not land, so the marks the listing
				// matched by — this installation's own label and the profile, and
				// the entry for a job of the job model — are the whole of what is
				// left to check.
				want = map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: j.Profile}
				if j.Entry != "" {
					want[gcp.LabelEntry] = j.Entry
				}
			}
			if err := deleteOrphanedJob(ctx, c, spec.Project, j.Region, j.Name, want); err != nil {
				r.warn(fmt.Sprintf("%s %s: it could not be deleted (%s), so it stays and a later update retries", f.one, j.Name, safetext.FieldErr(err)))
				kept = append(kept, j.Name)
				counts.kept++
				continue
			}
			counts.deleted++
		}
		byFamily = append(byFamily, counts)
	}
	return kept, byFamily
}

// declaredOn is whether any of a family's axes declares the job named name: the
// question the deletion asks of the document before it deletes anything, and
// the one place the two project axes' shared name (ImplicitReviewJobName) is
// read as one.
func declaredOn(declared map[string]map[string]bool, axes []string, name string) bool {
	for _, a := range axes {
		if declared[a][name] {
			return true
		}
	}
	return false
}

// accountsSwitchJobRefusal is `accounts switch`'s own half of the same rule,
// asked BEFORE the write: a switch takes the FROM account out of every
// profile's list that names it, so the job of each of those profiles' (from)
// triple stops being declared — and a job that cannot be retired leaves the
// config half-switched if the write lands first (the failure issue #3686
// records: nine keys written, then a refusal on two protected jobs, and the
// block put back by hand).
//
// What makes a job one this command may not switch away from is the one thing
// that stops the retirement: an execution still running on it, which deleting
// the job would cancel. Everything else the retirement does by itself. The
// read is of the CLOUD and never of the config: which jobs the installation
// runs is a fact of the installation, and the profile's own list says nothing
// about the job an earlier release deployed for it.
//
// A read that could not be made is the refusing direction too: what cannot be
// seen cannot be promised, and this is the command whose whole point is that
// nothing is half-written.
func accountsSwitchJobRefusal(ctx context.Context, lc *localcfg.Config, keys []accountsSwitchKey, from, command string) error {
	profiles := map[string]bool{}
	for _, k := range keys {
		if k.profile != "" {
			profiles[k.profile] = true
		}
	}
	if len(profiles) == 0 {
		// No profile's list moves: the job axis of this installation is not
		// this switch's business.
		return nil
	}
	c, err := newInitClients(ctx, lc)
	if err != nil {
		return err
	}
	live, answered, warning := infra.LiveProjectJobs(ctx, c, lc.GCPProject, lc.Region)
	if !answered {
		return userErr("refusing to switch %s: this installation's shared jobs could not be read (%s); nothing was written", command, warning)
	}
	for _, j := range live {
		if !profiles[j.Profile] || j.Account != from {
			continue
		}
		busy, read, why := infra.JobInFlight(ctx, c, lc.GCPProject, j.Region, j.Name)
		if read && !busy {
			continue
		}
		if !read {
			return userErr("refusing to switch %s: whether a run is on %s, the shared job of profile %s, could not be read (%s); nothing was written",
				command, j.Name, j.Profile, why)
		}
		return userErr("refusing to switch %s: a run is in flight on %s, the shared job of profile %s; nothing was written. Rerun this once it finishes",
			command, j.Name, j.Profile)
	}
	return nil
}

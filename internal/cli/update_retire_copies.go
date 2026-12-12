package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/secretname"
	"github.com/dimipaun/fugaro/internal/task"
	"gopkg.in/yaml.v3"
)

// The retireProjectCopies / removeRetiredCopiesFromState pair is D3325's second
// half (IS13): the project-wide copy of a workflow secret — the container
// `fugaro secrets set NAME --project-wide` made, which D3323 made the only copy
// a run read — leaves the installation once its value is in the fugaro_p_<name>
// grammar and the configuration no longer produces a container for it.
//
// It retires two classes through that one mechanism, and KS16 is the second:
// the installation's project-wide containers holding a model credential a
// shared project job mounted (infra.ProjectModelContainers), which leave by
// KS15's rule — once the credentials bundle holds the credential's newest value
// and no deployed job names the container any more (infra.RetiredProjectModelCopies
// reads the first fact, infra.ProjectCopiesToDelete the second). The container
// is the same for_each instance the workflow-secret copies are, so the mark,
// the address, the state removal and the API delete are the ones below, and the
// only thing the two classes do not share is what says a copy exists: the
// fugaro_p_ record IS5 wrote for one, the credentials bundle itself for the
// other. Each class prints its own line.
//
// # Why a state removal is part of it
//
// The module's `google_secret_manager_secret.project` is a for_each over
// var.project_secrets and carries prevent_destroy: a key dropped from the
// variable is not a plan that deletes a container, it is a plan terraform
// refuses before Fugaro's own guard runs (U5, N3). So the instance leaves
// Terraform's state first, which destroys nothing, and the plan is then a plan
// about the resources that are left. The copy's live container is kept while
// a deployed job still names it (G4) and deleted by the update whose own read
// finds none: an in-flight run of the release behind mounts the copy its
// template names, and nothing this step does may take that away (CLAUDE.md's
// HARD RULE about an update while runs are in flight).
//
// # The two halves, and why they are where they are
//
// The mark and the delete run BEFORE the installation's discovery, and that
// order is the whole mechanism rather than a preference: discovery unions every
// correctly-labelled project-wide container back into for_each so a config edit
// can never shrink it (N3), and the label that says "workflow secret's project
// copy" is the one it adopts by. Dropping that label — LabelRetired takes its
// place, which carries the same name — is what lets the plan drop the key at
// all; a run that removed the instance from the state without the mark would
// have discovery put it straight back, and the apply would re-adopt its row.
//
// The state removal then runs after terraform is initialised and before the
// first plan, because that is the mutation the plan depends on. Nothing between
// the two halves plans anything.
//
// # Live from IS6, and why it was a switch
//
// What a release may retire is what that release drops, and nothing else: the
// set comes from IS5's record — the names whose value is in the grammar, the
// same for every operator of the installation — gated on
// infra.ProjectCopiesDropped, the bit IS6 turned when it removed the
// workflow_secrets loop from projectSecretContainers. While the release still
// derived those containers the bit was off, the set was empty, and this step
// did nothing on any installation, whatever an operator's own config held and
// whatever the cloud looked like. This release is the one that drops them, so
// the bit is on and the step runs.
//
// The run then subtracts the names ITS OWN plan still produces
// (infra.UnplannedCopies, against the config before discovery and against the
// plan after it): a copy the configuration wants is not retired out from under
// it. That subtraction is one installation's own answer and never a reason for
// another operator's update to fail — discovery adopts a container wearing the
// retirement mark for a name its config plans (discover.go's projectSecrets),
// and the module's labels map writes the copy's own label back on the apply.
// What it never does is run ahead of the record: the names it may retire are
// the ones the project record and the grammar both know, so IS6 finds every
// mount, grant and copy it has to drop named in the record already.
//
// # Nothing here fails an update
//
// Every state this step cannot act in is a warning and the converge goes on:
// a database it cannot read, a container another writer made, a label it could
// not write, a job listing it could not make (nothing is deleted then), a state
// it could not read. The fail-closed direction is the same one on both halves —
// a copy that was not retired keeps its container, its label and its state row,
// and the next update asks again — and never a reason to leave an installation
// half converged (the HARD RULE). The one exception is a state removal that
// failed: the plan that follows is then refused by prevent_destroy, which is
// terraform's own refusal and names the same address the warning does.
//
// A coding agent's session is refused like every other cloud write
// (agentMarker): the mark and the delete are changes outside this machine, and
// what a session gets instead is the one command to run at a person's own
// terminal. It is asked AFTER the retired set is computed — which is reads
// only — so the warning appears when there is something to do and never on the
// sessions that have nothing to retire.
func (r *initRun) retireProjectCopies(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec) []infra.ProjectCopy {
	// The upgrade's own step, never a plan-only run: --plan-only changes
	// nothing outside this machine, and both halves of this step do.
	if lc == nil || r.o.doorName() != updateDoor.name || r.o.planOnly {
		return nil
	}
	copied, svc := r.workflowCopiesInGrammar(ctx, lc)
	// A name the run's own configuration still produces a container for is not
	// this run's to retire, whatever the record holds: it is the same
	// subtraction the state removal makes below, against the config's own half
	// of spec.ProjectSecrets rather than the plan discovery unions it with.
	copies := infra.UnplannedCopies(infra.RetiredProjectCopies(copied, lc.Name, infra.ProjectCopiesDropped), spec.ProjectSecrets)
	// KS16's class: the installation's project-wide model containers, which
	// leave by the same rule and through the same mechanism. The container is
	// the same for_each instance the D3325 copies are, marked retired by the
	// same labels, out of the state by the same address and deleted by the same
	// API call — which is the whole of "the project-wide model containers
	// follow KS15's rule".
	models := infra.UnplannedCopies(r.retiredModelCopies(ctx, lc), spec.ProjectSecrets)
	// The git class does its own reads and its own agent fence: it needs the
	// bundle's values, which no coding agent's session may read.
	git := r.retireGitCopies(ctx, c, lc, spec)
	if len(copies) == 0 && len(models) == 0 {
		return git
	}
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() {
		r.warn(fmt.Sprintf("workflow-secret copies were not retired: a coding agent's session makes no cloud writes. Run `%s update` in your own terminal", selfCommand()))
		return nil
	}
	// Whether a deployed job still names one, which is the only thing that
	// keeps its container (G4). A read that could not be made answers no IDs
	// and answered false, with the warning a person needs or with no line at
	// all on a run that is already over.
	mounted, answered, why := infra.DeployedSecretIDs(ctx, c, spec)
	if why != "" {
		r.warn(why)
	}
	// Which copies may be deleted is infra.ProjectCopiesToDelete's answer and
	// not a second rule standing beside it, so the rule a test pins is the rule
	// this run applies. A read that could not be made is not "nothing names
	// it": with answered false the set is empty, every copy stays alive, and
	// the next update asks again.
	deletable := map[string]bool{}
	for _, cp := range infra.ProjectCopiesToDelete(append(slices.Clone(copies), models...), mounted, answered) {
		deletable[cp.ID] = true
	}
	// One line per class: they are two kinds of secret in the operator's
	// project, and a line that counted them together would leave out which of
	// the two a number is about.
	workflow, workflowLater := r.retireCopiesOfClass(ctx, svc, lc, copies, deletable, workflowSecretCopies)
	modeled, modeledLater := r.retireCopiesOfClass(ctx, svc, lc, models, deletable, projectModelCopies)
	// A copy this run could not take down is a change left for a later update,
	// and this run writes no fingerprint over one: the next run would skip the
	// installation root before reaching this step (D3456).
	r.rootDeferred = r.rootDeferred || workflowLater > 0 || modeledLater > 0
	return append(append(workflow, modeled...), git...)
}

// copyClass is how one class of retired copies is named in the step's own
// lines: the kind of secret a copy belongs to, and the plural its summary
// counts.
type copyClass struct{ kind, copies string }

var (
	workflowSecretCopies = copyClass{kind: "workflow secret", copies: "workflow-secret copies"}
	projectModelCopies   = copyClass{kind: "project-wide model secret", copies: "project-wide model copies"}
)

// retireCopiesOfClass takes one class of retired copies down: mark (the labels
// discovery adopts a project-wide container by, which the retirement mark
// replaces), then delete where nothing deployed names the container, and report
// the copies the state removal below is owed. It returns the copies whose state
// row must go, and how many were left for a later update.
func (r *initRun) retireCopiesOfClass(ctx context.Context, svc *gcp.Secrets, lc *localcfg.Config, copies []infra.ProjectCopy, deletable map[string]bool, class copyClass) (retired []infra.ProjectCopy, later int) {
	seen, marked, deleted, kept := 0, 0, 0, 0
	for _, cp := range copies {
		info, found, err := svc.Container(ctx, cp.ID)
		if err != nil {
			r.warn(fmt.Sprintf("%s %s: its project copy could not be read (%s), so it stays", class.kind, cp.Name, safetext.FieldErr(err)))
			continue
		}
		if !found {
			// The container is gone — an earlier run deleted it and stopped
			// before the state removal — and only the state row is left: the
			// removal below is owed exactly as much.
			retired = append(retired, cp)
			continue
		}
		seen++
		alreadyRetired := info.Labels[gcp.LabelRetired] == cp.Name
		if !alreadyRetired && !infra.HasMarks(info.Labels, projectCopyMarks(lc.Name, cp.Name)) {
			r.warn(fmt.Sprintf("%s %s: not this installation's project copy (%s)", class.kind, cp.Name, infra.Marks(info.Labels, projectCopyMarks(lc.Name, cp.Name))))
			continue
		}
		if !alreadyRetired {
			labels := maps.Clone(info.Labels)
			delete(labels, gcp.LabelSecret)
			labels[gcp.LabelRetired] = cp.Name
			if err := svc.SetLabels(ctx, cp.ID, labels); err != nil {
				r.warn(fmt.Sprintf("%s %s: its project copy could not be marked retired (%s), so the plan still produces it", class.kind, cp.Name, safetext.FieldErr(err)))
				continue
			}
			marked++
		}
		// Marked, so the state removal below is safe, whatever happens to the
		// container now. A copy an EARLIER update already marked is still ours
		// to delete — it was kept alive then because a job mounted it, or
		// because the delete failed — which is what makes the delete converge
		// over the updates an in-flight run spans (G4).
		retired = append(retired, cp)
		if !deletable[cp.ID] {
			kept++
			later++
			continue
		}
		if err := svc.Delete(ctx, cp.ID); err != nil {
			r.warn(fmt.Sprintf("%s %s: its retired project copy could not be deleted (%s); a later update retries", class.kind, cp.Name, safetext.FieldErr(err)))
			later++
			continue
		}
		deleted++
	}
	if seen > 0 {
		fmt.Fprintf(r.w, "retired %s: %d marked, %d deleted (%d left alive)\n", class.copies, marked, deleted, kept)
	}
	return retired, later
}

// removeRetiredCopiesFromState takes each retired copy's instance of
// google_secret_manager_secret.project out of Terraform's state, before the
// plan that would otherwise be refused by the module's prevent_destroy (U5).
// Nothing is destroyed: the container is where it was, and the apply below is
// simply about the addresses that are left.
//
// Only the addresses the state still holds are named, one call each
// (infra.RemoveFromState), so a second door into this root — `fugaro update
// --firebase-project` runs the installation root three times — costs nothing
// after the first.
//
// planned is the plan the apply is about to make (spec.ProjectSecrets, after
// discovery): a retired name it still produces a container for — the
// configuration plans the name again, or the mark could not be written and
// discovery adopted the container back by its own label — keeps its state row,
// or the apply would create a container the state no longer knows about.
func (r *initRun) removeRetiredCopiesFromState(ctx context.Context, t *tf.TF, copies []infra.ProjectCopy, planned map[string]string) {
	copies = infra.UnplannedCopies(copies, planned)
	if len(copies) == 0 {
		return
	}
	st, err := t.ShowState(ctx)
	if err != nil {
		r.warn(fmt.Sprintf("the retired project copies stay in Terraform's state, so this plan refuses to drop them: %s", safetext.FieldErr(err)))
		return
	}
	removed, gone, err := infra.RemoveFromState(ctx, t.StateRm, infra.ProjectCopyRemovals(st.Addresses(), copies))
	if err != nil {
		r.warn(fmt.Sprintf("a retired project copy stays in Terraform's state, so this plan refuses to drop it: %s", safetext.FieldErr(err)))
		return
	}
	if len(removed) == 0 {
		return
	}
	fmt.Fprintf(r.w, "removed %d retired project %s from Terraform's state; nothing was destroyed\n", len(removed), plural(len(removed), "copy", "copies"))
	for _, a := range gone {
		r.warn(a + " was already out of Terraform's state")
	}
}

// retiredModelCopies is KS16's class of the retired set: the installation's
// project-wide model containers whose newest value the credentials bundle
// already holds, which is the copy KS15's rule waits for — a container goes
// only once the service serves what its job stops mounting (D3005, R7).
//
// The bundle is the reading the repository door's own readiness makes
// (readCredentialsBundle), so a run with no service, no document or no
// readable version retires nothing here and asks again on its next update. A
// coding agent's session is not asked at all: it makes no cloud write, and
// reading the bundle on it would take a read it can do nothing with, which is
// the one line the refusal below already prints.
func (r *initRun) retiredModelCopies(ctx context.Context, lc *localcfg.Config) []infra.ProjectCopy {
	containers := infra.ProjectModelContainers(lc)
	if len(containers) == 0 {
		return nil
	}
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() {
		return nil
	}
	names, record := r.readCredentialsBundle(ctx, lc)
	if !record {
		return nil
	}
	return infra.RetiredProjectModelCopies(containers, copiedModelNames(lc, containers, names, r.credsProviderKey))
}

// copiedModelNames is the project-wide model containers a bundle reading found
// a value for: for each, the name its credential is SERVED under, which is not
// always the container's own logical name — a name the bundle does not hold is
// the one thing that keeps its container (KS15's "only after its copy").
//
// Two of the three kinds are named the same as their container: a reserved
// model name (the Anthropic key) is served under its own name, and a Claude
// account's token under the account's, which is resolved through this machine's
// aliases first — the bundle is keyed by the account a name stands for. The
// provider key is the one that differs: the bundle holds it under
// config.ProviderKeyAccount, a name no container is stored under, so it is read
// from the reading's own flag instead — the same reason it is kept out of the
// names it returns.
func copiedModelNames(lc *localcfg.Config, containers map[string]string, names map[string]bool, providerKey bool) []string {
	out := []string{}
	for _, name := range slices.Sorted(maps.Keys(containers)) {
		if _, isProvider := config.ProviderBySecret(lc.Providers, name); isProvider {
			if providerKey {
				out = append(out, name)
			}
			continue
		}
		served := name
		if account, isAccount := config.ClaudeAccountBySecret(lc.ClaudeAccounts, name); isAccount {
			served = account
			if resolved, _ := lc.ResolveAccount(account); resolved != "" {
				served = resolved
			}
		}
		if names[served] {
			out = append(out, name)
		}
	}
	return out
}

// workflowCopiesInGrammar is the names whose value the installation already
// holds in the fugaro_p_<name> grammar — the interface IS13 consumes, and the
// half of it that IS5 wrote, read on the one run whose decision is a cloud
// write (the copies it may mark, delete and take out of the state).
func (r *initRun) workflowCopiesInGrammar(ctx context.Context, lc *localcfg.Config) ([]string, *gcp.Secrets) {
	copied, svc, read := r.copiedWorkflowSecrets(ctx, lc, "workflow-secret copies were not retired")
	if !read {
		return nil, nil
	}
	return copied, svc
}

// workflowSecretsCopiedForPlan is Inputs.CopiedWorkflowSecrets for the
// repository root a converge is about to plan (IS6): copiedWorkflowSecrets
// with the plan's own subject, as a NON-NIL list even when the read could not
// be made — a read that failed marks nothing, so the root keeps every mount,
// every accessor and every project copy, which is the direction both halves of
// the migration fail in.
func (r *initRun) workflowSecretsCopiedForPlan(ctx context.Context, lc *localcfg.Config) []string {
	copied, _, _ := r.copiedWorkflowSecrets(ctx, lc, "this repository's workflow secrets stay mounted")
	if copied == nil {
		return []string{}
	}
	return copied
}

// copiedWorkflowSecrets is the record's answer for an installation: the names
// whose value it holds in the fugaro_p_<name> grammar, so that a name NOT in the
// answer is one IS5 skipped and nothing may move for it — no mount, no accessor,
// no project copy (the plan's acceptance for IS6, and IS13's own set).
//
// Three facts have to hold, and all three are read fresh:
//
//   - the project record holds the name. IS5 writes an entry only after the
//     copy's value is in the grammar, and the record is what IS6 reads to
//     decide which mounts, grants and project copies go (D3325), so nothing
//     is retired ahead of the document that describes it.
//   - the grammar container carries the intake's workflow-secret marker. The
//     marker is written at create and never after (G2), and it is what tells a
//     workflow's own value apart from a project-shared credential of another
//     class stored under the same name — which is the only thing that may
//     retire a project copy.
//   - the container holds an ENABLED version. The record is IS5's report, and
//     this is the container itself: an operator who disabled the version would
//     otherwise lose the value with the copy that still holds it.
//
// The container names are derived (secretname.Project), never listed, so this
// reads two metadata calls per name and no value.
//
// subject is the opening clause of the warnings a read-level failure prints,
// so each caller's line says what ITS half did not do. read is false when the
// read could not be made at all, and every caller then treats the record as
// naming nothing — the direction that leaves every mount, every accessor and
// every project copy standing, which is what IS13 does with the same answer and
// what keeps the two halves from disagreeing about one installation.
func (r *initRun) copiedWorkflowSecrets(ctx context.Context, lc *localcfg.Config, subject string) ([]string, *gcp.Secrets, bool) {
	// No record, no answer: the two halves of the migration move together
	// (IS5's header), and an installation with no database has no record for a
	// name to be in.
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil, nil, true
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		r.warn(fmt.Sprintf("%s: the database the record is in could not be opened (%s)", subject, safetext.FieldErr(err)))
		return nil, nil, false
	}
	if why := budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), subject, selfCommand()+" update"); why != "" {
		r.warn(why)
		return nil, nil, false
	}
	rec, found, err := creds.ReadProjectSecrets(ctx, db)
	if err != nil {
		r.warn(fmt.Sprintf("%s: the record could not be read (%s)", subject, safetext.FieldErr(err)))
		return nil, nil, false
	}
	if !found || len(rec.Secrets) == 0 {
		// Read, and it names nothing: an empty record and a missing one are one
		// answer here, and neither is the nil Inputs.CopiedWorkflowSecrets takes
		// for a caller that read no record at all.
		return []string{}, nil, true
	}
	svc, err := gcp.NewSecrets(ctx, gcpOptions(lc))
	if err != nil {
		r.warn(fmt.Sprintf("%s: %s", subject, safetext.FieldErr(err)))
		return nil, nil, false
	}
	out := []string{}
	for _, name := range slices.Sorted(maps.Keys(rec.Secrets)) {
		ok, err := inGrammar(ctx, svc, name)
		if err != nil {
			r.warn(fmt.Sprintf("workflow secret %s was left as it is: its value in the %s grammar could not be read (%s)", name, secretname.ProjectPrefix, safetext.FieldErr(err)))
			continue
		}
		if ok {
			out = append(out, name)
		}
	}
	return out, svc, true
}

// inGrammar is whether one name's value is readable from the grammar: the
// container exists, it is marked as a workflow's own, and it holds an enabled
// version. The two marked facts are the whole of the answer, and a name that
// fails either is not one anything may be retired for.
func inGrammar(ctx context.Context, svc *gcp.Secrets, name string) (bool, error) {
	id, err := secretname.Project(name)
	if err != nil {
		return false, err
	}
	info, found, err := svc.Container(ctx, id)
	if err != nil || !found {
		return false, err
	}
	if info.Labels[intake.LabelWorkflowSecret] != intake.WorkflowSecretMarker {
		return false, nil
	}
	version, err := svc.LatestEnabled(ctx, id)
	if err != nil {
		return false, err
	}
	return version != "", nil
}

// projectCopyMarks is the label set a container must carry to BE the
// installation's project copy of a logical name: the three labels the module's
// own resource writes, which are the marks discovery checks before it adopts a
// project-wide container (discover.go's projectSecrets). Asked before the
// container is relabelled, so a container of a derived ID that is somebody
// else's is left exactly as it is.
func projectCopyMarks(fugaroProject, logical string) map[string]string {
	return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: fugaroProject, gcp.LabelSecret: logical}
}

var gitProjectCopies = copyClass{kind: "git credential", copies: "project-wide git credential copies"}

// gitCandidate is one Secret Manager container that held a git credential
// before the credentials service did (D3904): the project-wide `bitbucket-token`
// and `github-app-key`, and a repository's own copy of either.
type gitCandidate struct {
	id, logical, repoLabel string
	project                bool
}

// retireGitCopies is G21: the git credential containers the bundle now
// supersedes leave Secret Manager, and the bundle's `bitbucket-read-consumer`
// entry (D3903) leaves the bundle.
//
// A container goes only when the bundle holds the very value it holds, so the
// delete never takes the last copy of a credential: one whose value differs (the
// bundle won at G14) or that the bundle lacks is kept, with the line that says
// so. A deployed job naming a container keeps it for that run (G4), as for
// every other class. A project-wide container leaves through retireCopiesOfClass
// (mark, delete, state row); a repository's own has no Terraform state, so it is
// only deleted. A coding agent's session reads no bundle value and deletes
// nothing: it is handed the one command for the owner's terminal. The bundle
// write drops an entry the service's loader already skips, so no call is
// served differently.
func (r *initRun) retireGitCopies(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec) []infra.ProjectCopy {
	if lc.CredentialsService == nil || lc.Endpoints.NoAuth && lc.Endpoints.SecretManager == "" {
		return nil
	}
	svc, err := gcp.NewSecrets(ctx, gcpOptions(lc))
	if err != nil {
		r.warn(fmt.Sprintf("git credential copies were not retired: %s", safetext.FieldErr(err)))
		return nil
	}
	cands := gitCandidates(ctx, svc, lc, r.warn)
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" || managedFlagRunMarker(os.Getenv) != "" {
		if len(cands) > 0 {
			r.warn(fmt.Sprintf("git credential copies stay: a session reads no bundle value. Your own terminal's `%s update` retires them", selfCommand()))
		}
		return nil
	}
	store, err := openBundleStore(ctx, lc)
	if err == nil {
		err = store.check(ctx)
	}
	if err == nil {
		err = bundleOwnerProbe(ctx, store, lc, "retired")
	}
	var before bundleDoc
	if err == nil {
		before, err = providerKeyBundleBefore(ctx, store)
	}
	if err != nil {
		r.warn("git credential copies were not retired: " + oneLineCLI(remoteErr(err, nil).Error()))
		return nil
	}
	doc, root, err := bundleNodes(before.raw)
	if err != nil {
		r.warn("git credential copies were not retired: " + oneLineCLI(err.Error()))
		return nil
	}

	var project []infra.ProjectCopy
	var repoOwn []gitCandidate
	for _, cand := range cands {
		if why := r.gitCopyKeepCause(ctx, svc, root, cand, spec); why != "" {
			r.warn(fmt.Sprintf("%s was kept: %s", safetext.Field(cand.id), why))
			continue
		}
		if cand.project {
			project = append(project, infra.ProjectCopy{Name: cand.logical, ID: cand.id})
		} else {
			repoOwn = append(repoOwn, cand)
		}
	}
	var retired []infra.ProjectCopy
	if len(project)+len(repoOwn) > 0 {
		mounted, answered, why := infra.DeployedSecretIDs(ctx, c, spec)
		if why != "" {
			r.warn(why)
		}
		deletable := map[string]bool{}
		for _, cp := range infra.ProjectCopiesToDelete(project, mounted, answered) {
			deletable[cp.ID] = true
		}
		var later int
		retired, later = r.retireCopiesOfClass(ctx, svc, lc, project, deletable, gitProjectCopies)
		deleted, kept := 0, 0
		for _, cand := range repoOwn {
			switch {
			case !answered || mounted[cand.id]:
				kept++
			default:
				if err := svc.Delete(ctx, cand.id); err != nil {
					r.warn(fmt.Sprintf("%s could not be deleted (%s); a later update retries", safetext.Field(cand.id), safetext.FieldErr(err)))
					later++
				} else {
					deleted++
				}
			}
		}
		if deleted+kept > 0 {
			fmt.Fprintf(r.w, "retired repository git credential copies: %d deleted (%d left alive)\n", deleted, kept)
		}
		r.rootDeferred = r.rootDeferred || later+kept > 0
	}

	if bundleHasKey(root, credsvc.BitbucketReadConsumerSecret) {
		deleteBundleNode(root, credsvc.BitbucketReadConsumerSecret)
		raw, err := marshalBundle(doc)
		if err == nil {
			_, err = credsvc.ParseBundle(raw)
		}
		if err == nil {
			_, err = bundleAddVerified(ctx, r.cmd, report.New(report.Options{}).Step("credentials-read-consumer"), store, before, raw, nil)
		}
		if err != nil {
			r.warn("the bundle's " + credsvc.BitbucketReadConsumerSecret + " entry was not removed: " + oneLineCLI(err.Error()))
		} else {
			fmt.Fprintf(r.w, "removed %s from the credentials service's bundle; revoke it in Bitbucket\n", credsvc.BitbucketReadConsumerSecret)
		}
	}
	return retired
}

// gitCandidates is every container of the two git names that exists: the
// project-wide pair and each repository's own. A container that is not there is
// nothing to retire and says nothing.
func gitCandidates(ctx context.Context, svc *gcp.Secrets, lc *localcfg.Config, warn func(string)) []gitCandidate {
	var all []gitCandidate
	for _, logical := range []string{config.BitbucketSecret, config.GitHubAppKeySecret} {
		all = append(all, gitCandidate{id: gcp.ProjectSecretID(lc.Name, logical), logical: logical, project: true})
	}
	for _, repo := range slices.Sorted(maps.Keys(lc.Repos)) {
		provider, logical := "github", config.GitHubAppKeySecret
		if lc.Repos[repo].Provider == "bitbucket" {
			provider, logical = "bitbucket", config.BitbucketSecret
		} else if !gitCopyIsGitHub(lc.Repos[repo]) {
			continue
		}
		slug, err := task.Slug(provider, repo)
		if err != nil {
			continue
		}
		label, err := gcp.RepoLabel(slug)
		if err != nil {
			continue
		}
		all = append(all, gitCandidate{id: gcp.SecretID(slug, logical), logical: logical, repoLabel: label})
	}
	var out []gitCandidate
	for _, cand := range all {
		if _, found, err := svc.Container(ctx, cand.id); err != nil {
			warn(fmt.Sprintf("%s was kept: its container could not be read (%s)", safetext.Field(cand.id), safetext.FieldErr(err)))
		} else if found {
			out = append(out, cand)
		}
	}
	return out
}

// gitCopyKeepCause is why a candidate stays, or "" when the bundle holds its
// value and it may be retired. An empty container holds nothing to lose.
func (r *initRun) gitCopyKeepCause(ctx context.Context, svc *gcp.Secrets, root *yaml.Node, cand gitCandidate, spec infra.InstallationSpec) string {
	if _, planned := spec.ProjectSecrets[cand.logical]; cand.project && planned {
		return "project_secrets still plans it"
	}
	info, _, err := svc.Container(ctx, cand.id)
	if err != nil {
		return fmt.Sprintf("its container could not be read (%s)", safetext.FieldErr(err))
	}
	if !cand.project && (info.Labels[gcp.LabelManaged] != gcp.ManagedValue || info.Labels[gcp.LabelSecret] != cand.logical || info.Labels[gcp.LabelRepo] != cand.repoLabel) {
		return "it is not this installation's repository copy"
	}
	version, err := svc.LatestEnabled(ctx, cand.id)
	if err != nil {
		return fmt.Sprintf("its version could not be read (%s)", safetext.FieldErr(err))
	}
	if version == "" {
		// Disabled versions are an earlier step's reversible retirement of a
		// value the bundle may never have held: only a container with no
		// version at all is nothing to lose.
		held, err := svc.List(ctx, info.Labels)
		if err != nil {
			return fmt.Sprintf("its versions could not be listed (%s)", safetext.FieldErr(err))
		}
		for _, h := range held {
			if h.ID == cand.id && h.Versions == 0 {
				return ""
			}
		}
		return "its versions are disabled, so its value is not compared"
	}
	value, err := svc.Access(ctx, cand.id)
	if err != nil {
		return fmt.Sprintf("its value could not be read (%s)", safetext.FieldErr(err))
	}
	defer clear(value)
	want := strings.TrimSpace(string(value))
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		if cand.logical == config.BitbucketSecret && key != config.BitbucketSecret && !strings.HasPrefix(key, config.BitbucketTokenPrefix) || cand.logical == config.GitHubAppKeySecret && key != cand.logical {
			continue
		}
		if held, ok := bundleNodeValue(root, key); ok && strings.TrimSpace(held) == want {
			return ""
		}
	}
	return "the bundle does not hold its value"
}

func bundleHasKey(root *yaml.Node, key string) bool {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			return true
		}
	}
	return false
}

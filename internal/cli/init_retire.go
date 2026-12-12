package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// This file is the retirement: the one flow in fugaro that deletes a cloud
// resource fugaro itself created and that Terraform can no longer delete
// (docs/config-transitions/spec.md §3.2, §3.3, §4.2).
//
// It is a destructive flow and it is written to be read as one. Three rules
// hold everywhere below, and every guard the design names is kept:
//
//   - The ordinary retirement asks for the project's name typed at a real
//     terminal -- twice. askTyped is the primitive, and ask is never used here:
//     --json, a pipe, --non-interactive and a coding agent's session can never
//     answer it. The whole-root retirement of a migrated repository is the one
//     exception, and it is the update's own step rather than a repository's
//     (D3682, R8): it asks nothing in any session -- the banner prints, the
//     plan is applied under the guard bounded to the retirement's own deletes,
//     and a plan beyond them is refused with one line
//     (retireWholeRootConsent).
//   - The state removal is the narrow one Removals computes: the protected
//     addresses the state still holds, and nothing else. An unprotected
//     address stays in the state for the apply to delete -- taking it out
//     would leave it alive in GCP with nothing managing it.
//   - A job is deleted through the Cloud Run API only after its own labels
//     say it is this repository's and this variant's, and only after its
//     delete's long-running operation reached a terminal state.

// retireDeletePolls and retireDeletePoll bound the wait for a job delete's
// operation: how many times its state is polled, and how long between two
// polls. Both are variables so a test can shorten the wait rather than sleep
// through it.
var (
	retireDeletePolls = 30
	retireDeletePoll  = 2 * time.Second
)

// retireByItself is whether this run takes the retirement rather than reports
// it: it removes the protected addresses from Terraform's state, applies and
// deletes the orphaned jobs.
//
// Retirement has no flag any more (UO4a, D3420/D3431): --retire is gone, and
// `fugaro update` retires each remaining root itself (D3421). What is left of
// the flag's old meaning is the one thing it really carried -- the answer the
// two typed confirmations need -- so a run takes the retirement when it has a
// person at its terminal to ask (canType), and a reading run (--plan-only)
// never does.
//
// It gates the managed and the ordinary unmanaged retirement, whose
// confirmations are real questions. The whole root's retirement asks nothing
// and is not gated here (D3682): retireSharedRoot retires in every session the
// one command runs in.
//
// A run that cannot ask reads the set and names it instead, exactly as
// retireManaged refuses to retire for the same reason, and the next update at
// a terminal makes the retirement.
//
// It is not an override of the gate: a managed project's own verdict stands
// where retireManaged refused, and this is only what a project nothing flags
// does in the gate's place (planRepo asks for it there).
func (r *initRun) retireByItself() bool {
	return !r.o.planOnly && !r.retireSkipped && r.canType()
}

// readRetirements is the retirement set of design §3.1a, read before the
// plan: the state's addresses, the labelled jobs and containers Orphans
// finds in the cloud, their union, and the state's own values filled into
// the rows the state holds. It is read-only, so it runs under --plan-only
// too, and it prints the summary whenever the set is non-empty.
//
// A state that cannot be read is a warning on a run that only reports the
// retirement, and a failure on one that makes it. The reporting run reads the
// state for one thing only -- to explain a retirement it is predicting -- so a
// state it cannot read narrows what it can see instead of stopping it, which is
// exactly the rule design §3.1a gives the label calls: a false negative, never
// a false positive, and never silent. The summary above all may not claim
// "nothing retired" when the run could not look. A run that acts is the
// difference that matters (retireByItself): it removes addresses from the
// state, so it must not guess at the set -- a state it cannot read stops it,
// and so does a label call that did not answer (M-4, below). An abandoned run
// is not a degradation either.
func (r *initRun) readRetirements(ctx context.Context, c *infra.Clients, t *tf.TF, spec infra.RepoSpec) ([]infra.Retirement, error) {
	// Whether this read saw everything the set is computed from. It is what
	// keeps "nothing to retire" and "could not look" apart when the set comes
	// back empty (design §3.1a), which is the one thing the record written
	// from it may not confuse: see recordUpdate.
	r.retireSkipped = false
	r.retireLooked = true
	st, err := t.ShowState(ctx)
	if err != nil {
		if r.retireByItself() || ctx.Err() != nil {
			return nil, remote(err)
		}
		r.warn(fmt.Sprintf("could not read %s's Terraform state (%v); a retirement cannot be predicted, so an address the state holds and the configuration no longer produces will not be named. Read it by hand with terraform show -json in the repository root's workdir", spec.Name, err))
		st = nil
		r.retireLooked = false
	}
	r.retireState = st.Addresses()
	orphans, notes, warnings, err := infra.Orphans(ctx, c, spec, r.retireState)
	if err != nil {
		return nil, initErr(err)
	}
	// M-4: a run that acts on the set -- it removes protected addresses from
	// Terraform's state -- may not act on a set read without the labels:
	// without the answer, Retirements cannot tell a live container of this
	// repository that no job mounts any more from one that is retired, so it
	// calls it KEPT, and Kept is exactly what Removals takes out of the state
	// (design §4.2a). Releasing a live container from Terraform's management
	// is the false positive §3.1a forbids. A refusal is not the answer either:
	// one listing a permission denies would stop the whole upgrade. So this run
	// retires nothing -- it removes nothing from the state, deletes nothing and
	// confirms nothing -- says so once, and every other stage carries on; a later
	// update that can read the labels retires.
	if len(warnings) > 0 && r.retireByItself() {
		r.retireSkipped = true
		r.retireLooked = false
		r.warn(fmt.Sprintf("%s: retires nothing this run, the labels could not be read (%s); an update that can read them retires", oneLineCLI(spec.Name), strings.Join(warnings, "; ")))
		return nil, nil
	}
	if len(warnings) > 0 {
		// A label call that did not answer is the same shape of hole: the
		// state may name a retired address, but a live one the state no
		// longer holds is invisible, so an empty set is not proof of
		// nothing (M-4, and the warning above says so in its own words).
		r.retireLooked = false
	}
	for _, w := range warnings {
		r.warn(w)
	}
	r.retireNotes = notes
	if len(notes) > 0 {
		r.printRetireNotes(spec, notes)
	}
	rets := infra.RetireSet(orphans, infra.Retirements(r.retireState, spec))
	// The union's rows carry what the cloud answered; the state fills the
	// rest (Logical, SecretID, Job, Region, Protected), never guessing.
	infra.FillFromState(st, rets)
	r.retireSet = rets
	if len(rets) == 0 {
		// A run that retires says so when it finds nothing: a step that runs
		// and leaves no trace reads as one that was skipped (review round 2,
		// nit). The ordinary path below is what runs; this line is the whole
		// of what the retirement had to say.
		//
		// The set is the state's here, and the labels were answered: a label
		// call that did not answer stopped the run above (M-4), which is why
		// this line may say "the labels found no orphan" as a fact.
		if r.retireByItself() {
			fmt.Fprintf(r.w, "Nothing to retire: every address in %s's Terraform state is one the configuration still produces, and the labels found no orphan of this repository, so there is nothing to remove from the state, nothing to delete through the Cloud Run API and nothing to confirm.\n", spec.Name)
		}
		return nil, nil
	}
	r.res.Retire = rets
	if err := r.printRetirements(spec, rets); err != nil {
		return nil, err
	}
	return rets, nil
}

// printRetireNotes is the one informational line a kept container gets
// (design §3.1a's convergence rule): it is not a retirement, so it must not
// re-open the gate or re-suggest --retire on every later run, but the user
// is told the container is still there -- by logical name on the screen, and
// with the Secret Manager ID the label list gave it in the run's log, so a
// rerun after a failed delete still says which container holds the value.
//
// The line says what a note IS, never what the state holds: a note is a live,
// correctly-labelled container no job of the configuration mounts any more,
// and whether Terraform still manages it is the plan's business -- Readiness
// unions it back into the plan's for_each (N4), so the same run that prints
// this line is the one that adopts it. What is promised here is therefore the
// value, which is the one thing no step of any run touches.
//
// A model credential the credentials service serves this repository is not
// news and not the person's: no job of such a repository mounts it BY DESIGN
// (dropModelMounts), so its container standing unmounted is the expected state
// of a switched repository and not something to read off the screen (the
// owner's report of 2026-11-30). Such a note keeps its whole text and its
// Secret Manager ID, and goes where a fact the run found and can do nothing
// about goes -- the log and the result's warnings, never the terminal
// (detailOnly) -- so a reader chasing a container still finds it by name.
//
// Which names those are is config.IsServiceHeldModelSecret's answer for this
// repository, asked with the switch as the spec was planned with it and the
// names its drop took (ServedModelSecrets): a provider key the service serves
// is one of them, and no check on its own name could say so.
//
// What the screen gets, for the names that are left, is one short line: the
// fact and where the value is, and the same line with the container's Secret
// Manager ID goes to the log beside it, so the ID survives a rerun without
// lengthening what a person reads (CLAUDE.md). It is a list of names the run
// says ONCE rather than a step.
func (r *initRun) printRetireNotes(spec infra.RepoSpec, notes []infra.Retirement) {
	var screen, screenLogged, served []string
	servedNames := spec.ServedModelSecrets()
	sorted := slices.Clone(notes)
	slices.SortFunc(sorted, func(a, b infra.Retirement) int { return strings.Compare(a.Logical, b.Logical) })
	for _, n := range sorted {
		name := n.Logical
		if n.SecretID != "" {
			name += " (" + n.SecretID + ")"
		}
		switch {
		case config.IsServiceHeldModelSecret(spec.CredentialsServiceServed(), n.Logical, servedNames):
			served = append(served, name)
		default:
			screen = append(screen, n.Logical)
			screenLogged = append(screenLogged, name)
		}
	}
	if len(served) > 0 {
		r.detailOnly(fmt.Sprintf("note: %s %s no longer mounted by any job fugaro.yaml deploys; what is in Secret Manager stays there, and this is not a retirement: nothing is removed from Terraform's state and nothing is deleted",
			strings.Join(served, ", "), plural(len(served), "is", "are")))
	}
	if len(screen) > 0 {
		// The names alone on the screen, with each container's Secret Manager ID
		// in the run's log: progress is the log and nothing else, so the ID a
		// rerun needs to find the container costs the screen no length.
		fmt.Fprintf(r.stageDetail(), "note: %s %s no longer mounted by any job; the value stays in Secret Manager\n",
			strings.Join(screen, ", "), plural(len(screen), "is", "are"))
		fmt.Fprintf(r.progress(), "note: %s %s no longer mounted by any job; the value stays in Secret Manager\n",
			strings.Join(screenLogged, ", "), plural(len(screenLogged), "is", "are"))
	}
}

// retireGoingAway splits the set by what actually happens to each address
// (infra.RetireSplit): the jobs the Cloud Run API deletes after the apply,
// everything else, which the plan deletes, and the rows nothing deletes. A
// job the state still holds with deletion_protection = false is in the
// apply group, not the API's: the plan deletes it.
func (r *initRun) retireGoingAway(spec infra.RepoSpec, rets []infra.Retirement) (api, apply, kept []infra.Retirement) {
	return infra.RetireSplit(r.retireState, spec, rets)
}

// retireAPI is that split's api group alone, sorted by address: the deletes
// retireDelete makes, in a fixed order whatever the state's own order was.
func (r *initRun) retireAPI(spec infra.RepoSpec, rets []infra.Retirement) []infra.Retirement {
	api, _, _ := r.retireGoingAway(spec, rets)
	slices.SortFunc(api, func(a, b infra.Retirement) int { return strings.Compare(a.Address, b.Address) })
	return api
}

// printRetirements is the ⚠ RETIRE summary of design §3.2: what goes, why,
// what is kept, the order of operations, and the one command that runs it.
// It is printed before the plan, so it carries none of the plan's counts --
// those are the second consent step's (retirePlan).
//
// The lists are the log's and --json's, never the terminal's (the owner's
// feedback of 2026-11-28: a 53-address retirement filled the screen with
// lists nobody reads there). A run with a log prints one line on the terminal
// -- the count, what goes, what is kept, and the file the whole summary is in
// (retireLine) -- and the summary whole to the log, where --verbose also
// shows it. A run with no log (G5: a state directory that is a link,
// foreign-owned or read-only) prints it whole on the terminal, as it always
// did: a screen with nowhere else to send the addresses may not swallow them.
func (r *initRun) printRetirements(spec infra.RepoSpec, rets []infra.Retirement) error {
	if r.repLog == nil || r.repLog.Path() == "" {
		r.retireSummary(r.w, spec, rets)
		return nil
	}
	full := &strings.Builder{}
	gone, kept := r.retireSummary(full, spec, rets)
	fmt.Fprint(r.rep.Stream(), full.String())
	r.retireLine(spec, rets, gone, kept)
	return nil
}

// retireLine is the one line a retirement prints on the terminal when the run
// keeps a log: how many addresses go, how many are kept, and where the lists
// are. Everything a person acts on -- the reason, the addresses, the order of
// operations, the next command -- is in the log and in --json (res.Retire).
func (r *initRun) retireLine(spec infra.RepoSpec, rets []infra.Retirement, gone, kept int) {
	if kept > 0 {
		fmt.Fprintf(r.w, "⚠ This change retires %d %s of %s: %d go away, %d kept; the lists are in %s\n",
			len(rets), plural(len(rets), "address", "addresses"), r.gcpProject,
			gone, kept, r.repLog.Path())
		return
	}
	fmt.Fprintf(r.w, "⚠ This change retires %d %s of %s: %d go away; the lists are in %s\n",
		len(rets), plural(len(rets), "address", "addresses"), r.gcpProject, gone, r.repLog.Path())
}

// retireSummary writes the ⚠ RETIRE summary of design §3.2 — what goes, why,
// what is kept, the order of operations, and the one command that runs it — to
// w, whole: every list in full, since w is the log or a run with no log and
// neither cuts a list. It returns the two counts its first line carries, so
// the one line the terminal gets (retireLine) cannot disagree with the summary
// the log holds.
func (r *initRun) retireSummary(w io.Writer, spec infra.RepoSpec, rets []infra.Retirement) (goneCount, keptCount int) {
	api, apply, kept := r.retireGoingAway(spec, rets)
	// A row the state removal takes out and nothing then deletes -- a job
	// whose workflow variant is still deployed, so the API delete refuses it
	// by rule, with the state's deletion_protection still on -- is not one
	// "the plan will delete": after the state removal there is nothing in the
	// state for the plan to delete. Such a row belongs to the removal list
	// alone, which is where the summary must count it (review round 2, M-D).
	removed := r.retireRemovals(spec, rets)
	inRemoved := make(map[string]bool, len(removed))
	for _, a := range removed {
		inRemoved[a] = true
	}
	apply = slices.DeleteFunc(apply, func(ret infra.Retirement) bool { return inRemoved[ret.Address] })
	gone, keptCount := len(api)+len(apply), len(kept)
	fmt.Fprintf(w, "⚠ This change retires %d %s (project %s, GCP project %s, repository %s).\n",
		len(rets), plural(len(rets), "address", "addresses"), r.projectName, r.gcpProject, spec.Name)
	if len(kept) > 0 {
		fmt.Fprintf(w, "  %d go away; fugaro deletes no %s.\n",
			gone, plural(len(kept), "secret", "secret or image"))
	} else {
		fmt.Fprintf(w, "  %d go away.\n", gone)
	}
	fmt.Fprintf(w, "\nWhy: %s\n", reasons(rets))
	fmt.Fprintf(w, "\nGoing away (%d, predicted from the state and the labels) — %d the plan will delete, %d deleted through the Cloud Run API after it:\n",
		gone, len(apply), len(api))
	var goneRows []string
	for _, ret := range slices.Concat(apply, api) {
		goneRows = append(goneRows, fmt.Sprintf("  %-72s %s: %s\n", ret.Address, ret.Kind, ret.Cause))
	}
	r.retireRows(w, goneRows)
	if len(removed) > 0 {
		fmt.Fprintf(w, "\nRemoved from Terraform's state, and never deleted (%d):\n", len(removed))
		var rows []string
		for _, a := range removed {
			rows = append(rows, "  "+a+"\n")
		}
		r.retireRows(w, rows)
	}
	if len(kept) > 0 {
		fmt.Fprintln(w, "\nKEPT — Fugaro never deletes a secret or a secret version:")
		var rows []string
		for _, k := range kept {
			switch {
			case k.SecretID != "":
				rows = append(rows, fmt.Sprintf("  %-32s leaves Terraform's state, unmanaged; Secret Manager is untouched (%s)\n", k.Logical, k.SecretID))
			case k.Logical != "":
				rows = append(rows, fmt.Sprintf("  %-32s leaves Terraform's state, unmanaged; Secret Manager is untouched (its Secret Manager ID could not be read)\n", k.Logical))
			default:
				rows = append(rows, "  "+k.Address+"\n")
			}
		}
		r.retireRows(w, rows)
		fmt.Fprintln(w, "  Nothing here deletes a container, so one that still exists keeps its value. A live container carrying this repository's labels is adopted back into the plan instead of being retired at all, so these are the ones the label list did not find: check them with `fugaro secrets ls --repo`.")
	}
	// Step 1's count is every address the state removal takes out, the
	// API-deleted jobs included: they leave the state by the same step,
	// which is what makes the plan able to run at all. The list above
	// (retireRemovals) is the narrower one -- what leaves the state and is
	// then never deleted -- so the two counts differ by the API jobs, and
	// the consent step's own "remove N from Terraform's state" is this one.
	n := len(infra.Removals(r.retireState, rets))
	fmt.Fprintf(w, "\nOrder of operations:\n  1. remove %d %s from Terraform's state without destroying %s: the addresses no apply can delete (a secret container's prevent_destroy, a job whose deletion_protection the state says is on). Nothing in the cloud is deleted by this step.\n",
		n, plural(n, "address", "addresses"), plural(n, "it", "them"))
	if r.retireWholeRoot {
		fmt.Fprintln(w, "  2. plan, show the plan's own counts and its full delete list, and apply — a whole root's retirement asks nothing.")
	} else {
		fmt.Fprintln(w, "  2. plan, show the plan's own counts and its full delete list, and ask again — answered by the person at a real terminal.")
	}
	fmt.Fprintf(w, "  3. apply, then delete the %d orphaned %s through the API.\n", len(api), deletedKinds(api))
	// Retirement is `fugaro update`'s own step now, from the checkout as much
	// as from anywhere else (UO4a, D3421): the walk retires every enrolled
	// repository's root in the one run, so the command that makes this
	// retirement is the plain update and never a flag beside it.
	fmt.Fprint(w, "\nNext command:\n  fugaro update\n")
	return gone, keptCount
}

// retireRows writes one of the summary's lists, whole: every row is a line,
// and the lists are the log's, so there is nothing to cut and no reader to
// send anywhere for the rest.
func (r *initRun) retireRows(w io.Writer, rows []string) {
	for _, l := range rows {
		fmt.Fprint(w, l)
	}
}

// deletedKinds names the API-deleted rows in the summary's step 3: the Cloud
// Run jobs the retirement finishes, and the model containers a KS15 release
// deleted through Secret Manager's API (R7, D3005; the two are the same step,
// after the last apply). A list of jobs alone would be a summary that named a
// container's deletion as a job's, and a person reads that line to know what
// the step does.
func deletedKinds(api []infra.Retirement) string {
	jobs, containers := 0, 0
	for _, ret := range api {
		if ret.Kind == "secret container" {
			containers++
			continue
		}
		jobs++
	}
	var parts []string
	if jobs > 0 {
		parts = append(parts, "Cloud Run "+plural(jobs, "job", "jobs"))
	}
	if containers > 0 {
		parts = append(parts, "model "+plural(containers, "container", "containers"))
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, " and ")
}

// retireRemovals is Removals over the state this run read: the protected
// addresses the state still holds, minus the jobs the API deletes, which are
// removed from the state too (that is what makes the plan able to run) and
// are listed under "going away" rather than here.
func (r *initRun) retireRemovals(spec infra.RepoSpec, rets []infra.Retirement) []string {
	api, _, _ := r.retireGoingAway(spec, rets)
	inAPI := map[string]bool{}
	for _, ret := range api {
		inAPI[ret.Address] = true
	}
	var out []string
	for _, a := range infra.Removals(r.retireState, rets) {
		if !inAPI[a] {
			out = append(out, a)
		}
	}
	return out
}

// reasons are the distinct causes of the set, longest first, as the "Why:"
// line: the config change, in the user's words, deduplicated so fourteen
// addresses do not repeat four sentences fourteen times.
func reasons(rets []infra.Retirement) string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rets {
		if r.Cause != "" && !seen[r.Cause] {
			seen[r.Cause] = true
			out = append(out, r.Cause)
		}
	}
	if len(out) == 0 {
		return "the configuration no longer produces these addresses"
	}
	return strings.Join(out, "; ") + "."
}

// blockingJobs are the retired jobs the ordinary path cannot finish: the
// state still holds them and its own values say deletion_protection = true,
// so no apply can lower the protection (there is no resource left to carry
// the --allow-job-delete variable) and the provider refuses the delete at
// apply time (design §3.3, review B4).
//
// The gate reads the attribute, never "the set contains a job": a job whose
// state says false was already lowered by the user who followed
// docs/gcp-setup.md, and their documented --allow-job-delete flow must keep
// working. That includes the difference between a value and its absence
// (ProtectedRead): Protected is true for a job whose state carries no
// deletion_protection at all, the conservative default the *removal* set
// needs, and the refusal may not tell the user the state says something it
// never said. A job whose protection could not be read is left to the
// ordinary path -- if it really is protected, the plan aborts on it and §3.3
// explains that instead (design §3.1).
func blockingJobs(stateAddrs []string, rets []infra.Retirement) []infra.Retirement {
	inState := make(map[string]bool, len(stateAddrs))
	for _, a := range stateAddrs {
		inState[a] = true
	}
	var out []infra.Retirement
	for _, r := range rets {
		if r.Kind != "workflow job" && r.Kind != "check job" {
			continue
		}
		if r.Protected && r.ProtectedRead && inState[r.Address] {
			out = append(out, r)
		}
	}
	return out
}

// retireRefusal is the gate's refusal: the run stops before the apply it
// cannot finish, names the addresses and the one command that can.
func retireRefusal(blocked []infra.Retirement) error {
	var addrs []string
	for _, b := range blocked {
		addrs = append(addrs, b.Address+" ("+b.Job+")")
	}
	return userErr("this change retires %d Cloud Run %s that no apply can delete: the state says deletion_protection = true and the %s left fugaro.yaml, so nothing is left to lower it:\n  %s\nRerun at a terminal: `fugaro update` removes %s from Terraform's state first (destroying nothing), applies, then deletes %s through the Cloud Run API:\n  %s",
		len(blocked), plural(len(blocked), "job", "jobs"), plural(len(blocked), "job has", "jobs have"),
		strings.Join(addrs, "\n  "), plural(len(blocked), "it", "them"), plural(len(blocked), "it", "them"), "fugaro update")
}

// retirePlan is the retirement's own flow, in place of the ordinary plan:
// the consent step before anything leaves the state, the state removal, the
// plan, the consent step again with the plan's own counts and delete list in
// front of the user, and the apply (design §4.2). What each consent step is
// depends on the path: the ordinary retirement's two typed confirmations, the
// managed gate's admission in their place, and the whole root's own banner,
// which asks nothing (retireConsent). The API delete is not here: it is the
// run's last step, after the last apply, so the re-plan that deploys freshly
// built images cannot race it.
func (r *initRun) retirePlan(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.RepoSpec, rets []infra.Retirement, opts infra.RepoRootOptions, im infra.Imports) error {
	// 0. The one refusal that has to come before anything else: a protected,
	//    state-held job the API delete cannot finish. Refusing here is what
	//    keeps the two rules that matter -- nothing is removed from the state
	//    that no later step can delete, and no job is left alive in GCP with
	//    nothing managing it and nothing said.
	if err := retireBlockers(spec, r.retireState, rets, wd.Root); err != nil {
		return err
	}
	// 1. The prediction. Nothing has left the state yet, so the summary on the
	//    log is the only place the kept secrets and the job delete are named
	//    before they happen, and the banner is one line of counts. The ordinary
	//    retirement asks its first typed confirmation here; a managed project's
	//    own retirement has no confession to ask for at this point (what it
	//    consents to is a plan, and no plan exists until step 3 has run), and
	//    the whole root only prints its banner.
	if err := r.retireConsent(ctx, t, rets, spec, "nothing was removed from Terraform's state and nothing was deleted", false, nil, nil); err != nil {
		return err
	}

	// 2. The protected addresses leave the state -- and only them.
	addrs := infra.Removals(r.retireState, rets)
	removed, gone, err := infra.RemoveFromState(ctx, t.StateRm, addrs)
	if err != nil {
		// The addresses removed before the failure are already out of the
		// state -- alive in GCP with nothing managing them -- so they are
		// named before the error is returned, not swallowed with it (§6,
		// review round 2, M-D).
		r.retireRemoved = removed
		r.retireResidue(spec, rets, removed)
		return remote(err)
	}
	// What a later failure owes: a run that applied its retirement and then
	// stopped before the API delete still has these alive and unmanaged.
	r.retireRemoved = removed
	fmt.Fprintf(r.w, "removed %d %s from Terraform's state; nothing was destroyed\n", len(removed), plural(len(removed), "address", "addresses"))
	for _, a := range gone {
		r.warn(a + " was already out of Terraform's state")
	}
	// From here on the state and the cloud disagree until the run finishes,
	// so every failure below names what is left over rather than stopping
	// quietly (design §6, Review Focus 6).
	leftover := func(err error) error {
		r.retireResidue(spec, rets, removed)
		return err
	}

	// 3. The plan that could not run before, and the guard that always runs.
	//    A whole root's retirement plans the destruction of everything the
	//    state holds (M2): an ordinary plan of this root would CREATE the jobs
	//    the repository no longer wants, because the module a migrated
	//    repository's spec still feeds declares them. Nothing has to be lifted
	//    out of the module for that plan: the registry carries no
	//    lifecycle.prevent_destroy since DG3 (D3430), and
	//    infra.LiftRegistryPreventDestroy answers for a copy that still
	//    carries one -- Terraform reads the block from the CONFIGURATION, so a
	//    destroy plan of a tree that carries it aborts.
	var changed bool
	if r.retireWholeRoot {
		// The lift is the copy's own: it rewrites the module file the release
		// behind wrote. A root this run prepared itself (retireFromStateOnly)
		// carries no module and no block to lift, and asking for the file that
		// is not there would refuse the very retirement #5124 makes.
		if !r.retireFromStateOnly {
			if err := infra.LiftRegistryPreventDestroy(wd); err != nil {
				return leftover(userErr("%v", err))
			}
		}
		changed, err = t.PlanDestroy(ctx, infra.PlanFile)
	} else {
		changed, err = t.Plan(ctx, infra.PlanFile)
	}
	if err != nil {
		return leftover(remote(err))
	}
	if !changed {
		// A clean plan is not the end of a retirement that still has jobs to
		// delete through the API: the delete is a destructive step no plan
		// shows, so the consent step is reached here too. Where it is a
		// confirmation, a run that cannot ask it -- --yes, a pipe, an agent --
		// is refused, not silently obeyed; where it is the whole root's own
		// banner, the run goes ahead on the delete alone.
		fmt.Fprintf(r.w, "No changes: %s matches the plan.\n", spec.Name)
		// The plan counted nothing, and --json says so the way the ordinary
		// no-change path does (init.go's planRepo): a pointer to zero counts,
		// not a nil that omits "changes" altogether and leaves the caller
		// unable to tell "no changes" from "the plan never ran".
		r.res.Changes = &infra.PlanCounts{}
		// The consent step's own banner says what remains, and here there is
		// no apply left to do: the delete is all of it (I-C).
		r.retireClean = true
		if err := r.retireConsent(ctx, t, rets, spec, retireUndone("nothing was applied and no job was deleted", removed), true, nil, nil); err != nil {
			return leftover(err)
		}
		r.retireApplied = true
		return r.retireRecorded(ctx)
	}
	plan, err := t.Show(ctx, infra.PlanFile)
	if err != nil {
		return leftover(remote(err))
	}
	counts := infra.CountPlan(plan)
	r.res.Changes = &counts
	// 4. The real plan, in front of the user, and the consent step that follows
	//    it: the ordinary retirement's second typed confirmation, the managed
	//    gate's admission, or -- for a whole root -- the banner, which no
	//    session has to answer (D3682, R8).
	r.planBlock(plan)
	if !r.retireWholeRoot {
		// A whole root's retirement has nothing to adopt: the addresses a
		// discovery would count are the ones this plan destroys, and the
		// caller passes no imports at all (retireSharedRoot).
		fmt.Fprintln(r.w, im.Bindings.String())
	}
	if err := r.guard(ctx, c, plan, retireAllowDelete(plan, rets)); err != nil {
		if _, deferred := r.guardDeferred(err); deferred {
			// D3450: a job this plan removes has a run executing on it, so the
			// retirement's apply is left for a later update. The residue is
			// recorded (leftover) because the state removal above already ran.
			return leftover(nil)
		}
		return leftover(err)
	}
	fmt.Fprintf(r.w, "the plan above is the retirement's: %s. Deleting:\n", counts.String())
	fmt.Fprint(r.w, deleteList(plan))
	if err := r.retireConsent(ctx, t, rets, spec, retireUndone("the plan was not applied and no job was deleted", removed), true, plan, im.Keys()); err != nil {
		return leftover(err)
	}
	if err := t.Apply(ctx, infra.PlanFile); err != nil {
		return leftover(remote(err))
	}
	r.res.Applied = true
	r.retireApplied = true
	return r.retireRecorded(ctx)
}

// retireManaged is plain `fugaro update`'s own retirement of the derived
// resources the configuration stopped producing, on a managed project (issue
// #1794, the owner's ruling of 2026-11-06, and the HARD RULE of CLAUDE.md: the
// one documented command is the whole upgrade, with no second command and no
// step the user has to know about).
//
// It answers whether the retirement was made HERE, and every reason it answers
// false is a reason a person is still needed; each of them keeps today's
// behaviour exactly, which for a plain run is the refusal that names the
// addresses the run will not retire by itself:
//
//   - the run is not a managed project's (the marks were never read, or a step
//     before this one found them gone): an unmanaged project is unchanged.
//   - the run cannot carry a confirmation the gate stands in for -- a coding
//     agent's session, --ask, --json, --non-interactive, a pipe. A retirement
//     --yes can confirm is one design §4.2 forbids, and an agent's session is
//     never retired by itself whatever the plan says.
//   - any address in the set is not derived (infra.RetireStops): a bucket, a
//     secret container, a registry, a database, an address of the
//     installation's or one this program cannot classify. It is named, in the
//     type's own words, and the run stops where it has always stopped. The
//     allowlist is what decides this, never the plan: a plan that deletes
//     something nobody decided on is not evidence that it may.
//
// The flow it runs is the retirement's own, unchanged (retirePlan): the
// blockers first, the protected addresses out of the state, the plan that
// could not run before, the guard bounded to the retirement's own addresses,
// the apply, and the API delete at the run's last step. What differs is the
// two typed confirmations in the middle of it, which are the managed gate's
// admission in their place (retireConsent), on a set this function has already
// decided is derived and of this repository only.
func (r *initRun) retireManaged(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.RepoSpec, rets []infra.Retirement, opts infra.RepoRootOptions, im infra.Imports) (bool, error) {
	// --plan-only writes nothing, and a retirement writes: the ordinary
	// plan-only path runs instead, which is the one that removes nothing and
	// deletes nothing (the rule gateStep follows for the same reason).
	if !r.gateUnderway() || r.o.planOnly {
		return false, nil
	}
	if stopped := infra.RetireStops(rets); len(stopped) > 0 {
		r.warn(retireManagedStops(stopped))
		return false, nil
	}
	// The owner's own terminal and nobody else's: the automatic path removes
	// state on this run's own reading of the marks, and a coding agent's
	// session is never the session that reading is made for (initflow's
	// PersonAtTheTerminal, the condition half every gate step here is asked
	// with). It is asked BEFORE the state removal, so a session that is not
	// this one is refused with a state that is still whole -- the same
	// refusal it reads today, and no residue to clean up.
	if !initflow.PersonAtTheTerminal(r.conditions()) {
		return false, nil
	}
	r.retireAuto = true
	if err := r.retirePlan(ctx, c, t, wd, spec, rets, opts, im); err != nil {
		return true, err
	}
	return true, nil
}

// retireSharedRoot is M2 (D2303): the retirement of the WHOLE root of a
// repository that now runs on the project's shared jobs, made by the update
// that enrols it.
//
// Why the whole root and not the set difference: the repository root's module
// is shared with every repository, so no change of this repository's own config
// stops producing its addresses -- a migrated repository's fugaro.yaml still
// declares its workflows, and an ordinary plan of that root would CREATE the
// jobs the repository no longer wants. What says which addresses go is the
// state alone (infra.RootRetirements), and what removes them is a destroy plan
// (tf.PlanDestroy) behind the retirement's own permission step, and the
// module's registry carries no lifecycle.prevent_destroy to stand in that
// plan's way (DG3, D3430) -- a workdir copy that still carries one has it
// lifted for that one plan and apply (infra.LiftRegistryPreventDestroy).
//
// It runs inside `fugaro update` and asks nothing there (D3682, R8): CLAUDE.md's
// HARD RULE is that the one documented command is the whole upgrade, and the
// acceptance is explicit that the confirmation this retirement needs is never a
// second command. Since UO4a (D3421) that is the plain update and no flag
// beside it, and since AS3 the whole root is retired in every session the one
// command runs in -- a terminal, --json, --non-interactive and a coding agent's
// session alike. The banner prints, the destroy plan is applied under the guard
// bounded to the retirement's own deletes, and a plan beyond them is refused
// with one line (retireWholeRootConsent). The `act` argument decides only
// whether a failed read stops the run: the checkout door passes retireByItself
// and the whole-project walk passes true.
//
// What it deliberately does not do:
//
//   - a repository with no state object of its own has no root to retire: one
//     GCS listing answers that before terraform runs at all, which keeps a
//     repository that was never applied away from the binary and off a state
//     read of a root that does not exist (enrolment is apply-free, and stays
//     so).
//   - nothing is retired before M2's structural precondition holds: a deployed
//     profile admits the repository on the policy this run read
//     (infra.SharedRepo, the same admission the launch path asks), the project's
//     image for its shared jobs resolves, the proxy is on for a Bitbucket
//     repository, and no execution is running on a job about to be deleted. A
//     job with a run in flight is retired by a later update.
//   - nothing is retired on a policy this run could not read: an update with no
//     policy -- a failed read, or an installation whose local config names no
//     budget.rtdb_url -- retires nothing and prints the cause the caller read
//     out of it (policyWhy), never a generic line (R2).
func (r *initRun) retireSharedRoot(ctx context.Context, c *infra.Clients, bin, rdir string, lc *localcfg.Config, policy *projectpolicy.Policy, policyWhy string, spec infra.RepoSpec, stateBucket, slug string, opts infra.RepoRootOptions, act bool) error {
	if policy == nil {
		// R2: no policy means no admission to ask, so nothing is retired. The
		// cause is the read that failed, or the config that names no database
		// address (policyWhy, the caller's own reading); a generic line would
		// hide which.
		why := policyWhy
		if why == "" {
			why = "the project's policy could not be read"
		}
		r.noteRootRetireHold(spec, why, "a later update retires it once that read answers")
		return nil
	}
	if !infra.SharedRepo(policy, spec.Provider, spec.Name) {
		// R1: no deployed profile admits the repository, so no shared job
		// serves it. It is enrolled and published, and its root is held, not
		// applied (this is the path a launch no longer falls back from).
		r.noteUnservedRepo(policy, spec.Name, spec.Provider)
		return nil
	}
	names, err := infra.RepoStateObjects(ctx, c, stateBucket, slug)
	if err != nil {
		if act {
			// A run that retires may not act on a set it could not read --
			// readRetirements' own rule for a state that would not open.
			return remote(err)
		}
		r.warn(fmt.Sprintf("could not list %s's Terraform state in gs://%s (%v), so nothing is retired here; a later update retires it once that read answers", spec.Name, stateBucket, err))
		return nil
	}
	if len(names) == 0 {
		if act {
			fmt.Fprintf(r.w, "Nothing to retire: %s has no Terraform state of its own in gs://%s, so it has no repository root to retire.\n", oneLineCLI(spec.Name), stateBucket)
		}
		r.retireLooked = true
		r.retireNone = true
		r.recordRetiredNothing(ctx, lc)
		// A repository with no state object of its own has no root and no
		// per-repository job: whatever row the table still holds is the row of a
		// job nothing deploys (J5c).
		r.forgetRetiredRepoJobAccounts(lc, spec.Name)
		return nil
	}
	// The plan of a root nobody has planned yet in this run: its tfvars, its
	// backend and its state read. The ordinary path does the same three in
	// planRepo, and this is the shared path's own because no repository-level
	// Terraform runs there at all (M7).
	//
	// The workdir is opened here and not before, because this is the first
	// point at which the root is needed: the state listing above is the
	// cloud's, and a repository whose state object the listing did not find
	// has no root to plan. Since ground-rules UO6 the tree is the one the
	// release behind wrote into this workdir rather than one this binary
	// ships, so a workdir that holds none has no such tree to plan from — and
	// since #5124 that is not the end of it: the state the listing DID find
	// names every address the root manages, and a destroy plan takes that set
	// apart from a root of this release's own (infra.PrepareRepoDestroyWorkdir).
	// The machine's missing copy of the old tree is the configuration half of
	// the plan, not the retirement.
	wd, t, err := r.repoRootTerraform(bin, rdir)
	if err != nil && !errors.Is(err, infra.ErrNoTree) {
		// Any error but a missing tree is a read that failed -- a workdir this
		// user cannot stat, a plugin cache that would not resolve -- and holding
		// on it would report the wrong cause: it goes on as the error it is (R2).
		return err
	}
	// The flag is the repository's own and is assigned on both paths: the walk
	// retires every repository of the project through one initRun, and a
	// repository whose root this run prepared itself -- whose workdir holds no
	// copy of the module the registry's guard would be lifted out of
	// (retirePlan) -- must not leave that fact behind for the next repository,
	// whose own copy the lift is what makes planoable.
	r.retireFromStateOnly = errors.Is(err, infra.ErrNoTree)
	if err != nil {
		if wd, t, err = r.repoDestroyTerraform(bin, rdir, spec); err != nil {
			return err
		}
	} else {
		vars, err := infra.RepoRootVars(spec, opts)
		if err != nil {
			return initErr(err)
		}
		if err := wd.WriteVars(vars); err != nil {
			return userErr("writing the tfvars: %v", err)
		}
	}
	backend, err := wd.WriteBackend(stateBucket, infra.RepoStatePrefix(slug))
	if err != nil {
		return userErr("%v", err)
	}
	if err := t.Init(ctx, backend); err != nil {
		return remote(err)
	}
	st, err := t.ShowState(ctx)
	if err != nil {
		return remote(err)
	}
	r.retireLooked = true
	r.retireState = st.Addresses()
	rets := infra.RootRetirements(st, spec)
	if len(rets) == 0 {
		// The object is there and holds no resource: nothing of this
		// repository's own is deployed, which settles the record exactly as
		// an empty read of a real root does -- and the emptied document goes
		// too, which is what a run that stopped between its destroy and here
		// leaves.
		r.retireNone = true
		r.recordRetiredNothing(ctx, lc)
		if !r.o.planOnly {
			r.forgetRetiredRoot(ctx, c, t, spec, stateBucket, slug)
		}
		// The object is there and holds no resource: the repository's own root is
		// gone with its jobs, so the table's rows for them are the rows of jobs no
		// deployment holds (J5c).
		r.forgetRetiredRepoJobAccounts(lc, spec.Name)
		return nil
	}
	r.retired = true
	r.retireSet = rets
	r.res.Retire = rets
	// Set before the summary, which reads it for the command it names, and for
	// the confirmation's own banner (retireWhat).
	r.retireWholeRoot = true
	if err := r.printRetirements(spec, rets); err != nil {
		return err
	}
	if r.o.planOnly {
		// A reading run: the summary above is the whole of what --plan-only
		// has to say about the retirement, and the command it names is the
		// one that makes it.
		return nil
	}
	holds, err := r.rootRetireHolds(ctx, c, lc, policy, spec, rets, act)
	if err != nil {
		return err
	}
	if !holds {
		return nil
	}
	// No confirmation is asked, and no session is held: the whole root's
	// retirement runs in every run but --plan-only (D3682, R8), the banner
	// prints and the plan is judged against its own deletes
	// (retireWholeRootConsent). retireByItself, which gates the managed and the
	// ordinary unmanaged retirement, is deliberately not consulted here.
	if err := r.retirePlan(ctx, c, t, wd, spec, rets, opts, infra.Imports{}); err != nil {
		return err
	}
	r.recordUpdate(ctx, lc, rets)
	if err := r.retireDelete(ctx, c, spec); err != nil {
		return err
	}
	r.forgetRetiredRoot(ctx, c, t, spec, stateBucket, slug)
	// The jobs are down: the table's rows for them are the rows of jobs nothing
	// deploys now (J5c). It is the only one of the three sites a HELD
	// retirement never reaches — the hold returns above — which is what keeps
	// the run in flight on one of those jobs admitted (rootRetireHolds).
	r.forgetRetiredRepoJobAccounts(lc, spec.Name)
	return nil
}

// forgetRetiredRepoJobAccounts drops the credentials service's per-repository
// rows of this repository's jobs, which the run has just retired with the
// repository's own root (J5c, infra.ForgetRetiredRepoJobAccounts). It is called
// where the root is settled as gone and nowhere else: a root whose retirement
// was HELD is a repository whose jobs are still deployed, and their rows are
// what admits the run executing on them — dropping one there is the run in
// flight refused at the service's front door, which is what rootRetireHolds
// exists to prevent (F38).
//
// The document is the installation's own, read and written by path: this runs
// in the repository's stage, which holds no installation workdir, and the
// installation root is applied once more after it, by the credentials service's
// own stage — so the table the service is deployed with is this one.
//
// The switch is the drop's own gate, exactly as it is for the root's workflow
// set: without it the repository's root still plans those jobs and the config
// derives their rows on every refresh, so there is no retired row to forget.
//
// A read or a write that fails is one line and never the run's failure: the row
// it leaves behind is an account the service admits whose job is gone, which is
// the direction the refresh's own rules call fail-closed, and a later update
// drops it again — the next listing finds no root of this repository's at all.
func (r *initRun) forgetRetiredRepoJobAccounts(lc *localcfg.Config, repo string) {
	if r.o.planOnly {
		return
	}
	why := fmt.Sprintf("%s's retired jobs keep their rows in the credentials table", oneLineCLI(repo))
	dir, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		r.warn(fmt.Sprintf("%s (%v)", why, err))
		return
	}
	vars, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		r.warn(fmt.Sprintf("%s (%v)", why, err))
		return
	}
	if vars == nil {
		// No installation document in this run's workdir: there is no table to
		// forget a row in, and --print-vars and a first onboarding reach here.
		return
	}
	next, err := infra.ForgetRetiredRepoJobAccounts(vars, []string{repo})
	if err != nil {
		r.warn(fmt.Sprintf("%s (%v)", why, err))
		return
	}
	if bytes.Equal(next, vars) {
		return
	}
	if err := infra.WriteWorkdirVars(dir, "installation", next); err != nil {
		r.warn(fmt.Sprintf("%s (%v)", why, err))
	}
}

// forgetRetiredRoot deletes the retired root's state objects once they hold
// nothing, so that the repository is left the way a repository that was never
// applied is: one listing in the state bucket, and the door's note about the
// runs in flight names the retirement while that object is there
// (sharedRootRetires, update_in_flight.go). A run is not fully retired until it
// is, and the next update would otherwise name a retirement it does not make.
//
// The read is what decides, not the run's own bookkeeping: a state that manages
// anything keeps its object and its addresses, and the run leaves them alone --
// a residue a failed job delete left is managed by nobody and named by the
// retirement's own residue report, which is not this step's to second-guess.
//
// A bucket that keeps no noncurrent versions keeps the object as it is
// (ForgetRepoState's own rule, forgetRepo): the emptied document is recoverable
// data, and the price of keeping it is a line in the next update's note rather
// than a deletion nobody could undo. Every bucket fugaro creates is versioned,
// and a managed project's must be, so this is the state a hand-made bucket is
// in. Nothing here fails the update: a deletion that could not be made is one
// line, and the next update tries again.
func (r *initRun) forgetRetiredRoot(ctx context.Context, c *infra.Clients, t *tf.TF, spec infra.RepoSpec, stateBucket, slug string) {
	st, err := t.ShowState(ctx)
	if err != nil {
		r.warn(fmt.Sprintf("%s's retired root leaves its state object in gs://%s (%v)", oneLineCLI(spec.Name), stateBucket, err))
		return
	}
	if st.Managed() {
		return
	}
	switch versioned, err := infra.StateBucketVersioned(ctx, c, stateBucket); {
	case err != nil:
		r.warn(fmt.Sprintf("%s's retired root leaves its state object in gs://%s (%v)", oneLineCLI(spec.Name), stateBucket, err))
	case !versioned:
		r.warn(fmt.Sprintf("%s's root is retired; its emptied state object stays in gs://%s, which keeps no noncurrent versions", oneLineCLI(spec.Name), stateBucket))
	default:
		if _, err := infra.ForgetRepoState(ctx, c, stateBucket, slug); err != nil {
			r.warn(fmt.Sprintf("%s's retired root leaves its state object in gs://%s (%v)", oneLineCLI(spec.Name), stateBucket, err))
		}
	}
}

// rootRetireHolds is M2's structural precondition, and it prints the one line
// that says why the root is not retired here when it does not hold.
//
// Every fact is about the repository having somewhere to run once its own root
// is gone:
//
//   - the project's image for its shared jobs resolves (S10, D2305), asked of
//     the single resolver the deployer, the launcher and doctor ask
//     (infra.ProjectJobImage). A project whose image cannot be resolved would
//     leave the repository with no job at all.
//   - the proxy is on for a Bitbucket repository (S6, D2306): a shared job
//     clones a Bitbucket repository through the credentials service, so a
//     proxied repository whose switch is off has no shared job that can clone
//     it, and the per-repository job is the only one it has.
//   - no execution is running on any job about to be deleted
//     (infra.InFlightJobs): deleting a job kills the run executing on it, and
//     that is a person's work, so a job with a run in flight is retired by a
//     later update.
//   - the profile admitted the repository, which retireSharedRoot asks before
//     reaching here (infra.SharedRepo over the policy this run read): a
//     repository no deployed profile admits retires nothing at all.
//   - the profile's shared jobs serve every Claude account the repository
//     records (localcfg.Repo.ClaudeAccounts): a launch on a shared job picks the
//     job its account maps to, so a profile that leaves an account out would
//     leave the repository with no job for it (R5). The line names each account
//     left out.
//
// The reads fail closed. A listing that could not be made, and a state that
// names no job to ask about, hold the retirement and say so -- on a run that
// only offers the retirement, which is the run that must go on to do the rest
// of the update. On a run that ACTS on the set -- --retire, and UO2's
// whole-project walk, which acts on the project's own repositories rather than
// on a flag -- the read's failure is the run's failure, the rule
// readRetirements keeps for the same reason.
func (r *initRun) rootRetireHolds(ctx context.Context, c *infra.Clients, lc *localcfg.Config, policy *projectpolicy.Policy, spec infra.RepoSpec, rets []infra.Retirement, act bool) (bool, error) {
	why := ""
	// An image that resolved to nothing is one that does not resolve: the
	// resolver answers ("", nil) for an installation whose config names no base
	// image and no catalog default, and a job with an empty image is a
	// repository with no job at all -- the whole reason this precondition is
	// asked.
	if img, err := infra.ProjectJobImage(lc); err != nil || img == "" {
		why = "the project's image for its shared jobs does not resolve"
	}
	if why == "" && spec.Provider == "bitbucket" && !spec.BitbucketProxied {
		why = "the Bitbucket proxy is off"
	}
	if why == "" {
		if missing := accountsNoSharedJobServes(policy, lc, spec); len(missing) > 0 {
			why = fmt.Sprintf("its shared jobs serve no %s named %s", plural(len(missing), "account", "accounts"), strings.Join(missing, ", "))
		}
	}
	if why != "" {
		r.noteRootRetireHold(spec, why, "a later update retires it once that holds")
		return false, nil
	}
	// The build account goes with the whole root, and a build of the repository
	// still running is a reason to wait for it (D3816): the account is the
	// identity a derived `--workflow` build runs as, so a later update retires
	// it once that build has finished.
	buildWhy, buildWarning := r.buildInFlight(ctx, lc, spec)
	if buildWarning != "" {
		if act {
			return false, remote(errors.New(buildWarning))
		}
		r.noteRootRetireHold(spec, "whether a build of it is running could not be read", "a later update retires it once that read answers")
		fmt.Fprintf(r.stageDetail(), "%s\n", buildWarning)
		return false, nil
	}
	if buildWhy != "" {
		r.noteRootRetireHold(spec, buildWhy, "a later update retires it once that build has finished")
		return false, nil
	}
	jobs, answered, warning := infra.InFlightJobs(ctx, c, spec, rets)
	if !answered {
		if act {
			return false, remote(errors.New(warning))
		}
		r.noteRootRetireHold(spec, "whether a run is executing on its jobs could not be read", "a later update retires it once that read answers")
		fmt.Fprintf(r.stageDetail(), "%s\n", warning)
		return false, nil
	}
	if len(jobs) > 0 {
		r.noteRootRetireHold(spec, "a run is executing on "+jobs[0].Job, "a later update retires it once that run has finished")
		return false, nil
	}
	return true, nil
}

// accountsNoSharedJobServes is the Claude accounts localcfg.Repo.ClaudeAccounts
// lists that no shared profile serving the repository covers (R5). A launch on
// a shared job picks the job its account maps to, so a profile that leaves an
// account out would leave the repository with no job for a run on that account
// once its own root is gone.
//
// A repository that lists no account, and one whose policy cannot be read, name
// nothing: the repository's own statement is the whole input, and a policy that
// admitted it already answered the admission half.
func accountsNoSharedJobServes(policy *projectpolicy.Policy, lc *localcfg.Config, spec infra.RepoSpec) []string {
	r, ok := lc.RepoFor(spec.Name)
	if !ok || len(r.ClaudeAccounts) == 0 {
		return nil
	}
	canonical, err := projectpolicy.Canonical(spec.Provider, spec.Name)
	if err != nil || policy == nil {
		return r.ClaudeAccounts
	}
	served := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(policy.Profiles)) {
		pr := policy.Profiles[name]
		if !infra.SharedJobProvider(pr.Provider) {
			continue
		}
		if ok, err := policy.Admits(name, canonical); err != nil || !ok {
			continue
		}
		for _, a := range config.ProjectJobAccounts(pr.JobProfile) {
			served[a] = true
		}
	}
	var missing []string
	for _, a := range r.ClaudeAccounts {
		norm := a
		if norm == config.DefaultClaudeAccount {
			norm = ""
		}
		if !served[norm] {
			missing = append(missing, a)
		}
	}
	slices.Sort(missing)
	return slices.Compact(missing)
}

// buildInFlight is why the whole-root retirement waits for a build of the
// repository, and the two answers are told apart so the caller can treat a
// failed read the way every other read in rootRetireHolds is treated (a hold
// on a reporting run, the run's failure on an acting one):
//
//   - why is the line the note prints when a build of the repository may still
//     be running (infra.BuildInFlight, D3816): the account the retirement
//     destroys is the identity a derived `--workflow` build runs as.
//   - warning is a read that failed, named after the repository. It holds too
//     -- destroying the account under a build nobody could see is the direction
//     this read may not take.
//
// An installation with no budget backend has no build lease to read and no
// build that took one (internal/cli's openBuildLease), so it asks nothing and
// holds nothing: the absence of a backend is the fact that nothing is leased,
// not a read that failed.
func (r *initRun) buildInFlight(ctx context.Context, lc *localcfg.Config, spec infra.RepoSpec) (why, warning string) {
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return "", ""
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return "", fmt.Sprintf("whether a build of %s is running could not be read (%s)", spec.Name, oneLine(err.Error()))
	}
	defer db.Close()
	_, running, warning := infra.BuildInFlight(ctx, db, spec, time.Now())
	if warning != "" {
		return "", warning
	}
	if running {
		return "a build of it may still be running", ""
	}
	return "", ""
}

// noteRootRetireHold is the one line an update prints when it leaves the
// repository's whole-root retirement to a later one: what it did not do, why,
// and what does it.
func (r *initRun) noteRootRetireHold(spec infra.RepoSpec, why, next string) {
	r.warn(fmt.Sprintf("note: %s's own root is not retired here: %s; %s", oneLineCLI(spec.Name), why, next))
}

// retireConsent is the retirement's permission step, at each of the three
// places the flow asks for one: before anything leaves the state (plan=false:
// no plan exists yet, so there is no document to judge), after a plan that
// changes nothing, and after the plan that does.
//
// The ordinary flow is the two typed confirmations of design §4.2, and a
// managed project's plain update has the gate's admission in their place: the
// decision that this set may be retired by itself was taken in retireManaged,
// before the state removal, and what is left here is the document the gate
// judges and the record of it. The whole-root retirement is the third answer
// and it asks nothing at all (D3682, R8); it is decided first because
// retireSharedRoot sets retireWholeRoot for exactly its own root, so no
// managed gate and no confirmation is reached for it.
func (r *initRun) retireConsent(ctx context.Context, t *tf.TF, rets []infra.Retirement, spec infra.RepoSpec, undone string, plan bool, pl *tf.Plan, imports []tf.ImportKey) error {
	if r.retireWholeRoot {
		return r.retireWholeRootConsent(rets, spec, pl)
	}
	if !r.retireAuto {
		return r.retireConfirm(rets, spec, undone)
	}
	if !plan {
		gateNote(r.w, r.gateProceeded())
		return nil
	}
	return r.retireAdmit(ctx, t, rets, spec, undone, pl, imports)
}

// retireWholeRootConsent is the whole-root retirement's permission step, in
// place of the two typed confirmations (D3682, R8): it prints the banner and,
// once a plan exists, judges it against the retirement's own deletes. Nothing
// is asked -- a terminal, --json, --non-interactive and a coding agent's
// session retire the root all the same -- and the plan the dropped confirmation
// used to catch is refused here instead: a delete the retirement did not
// announce, however the plan came by it, stops the run with one line before
// anything is applied.
//
// The banner is not the confirmation's: `⚠ CONFIRM (...)` puts a question, and
// a step that needs no answer may not read as one (gateSentence's rule,
// docs/no-prompt-policy), so this prints `⚠ RETIRE (...)` and goes ahead.
//
// The plan is judged on the retirement's own deletes rather than by
// notCovered's cover, and the in-checkout door is why: runInitRepo builds no
// engine, so a --repo run carries no review for a cover to be asked
// (coverReasons), and a check that answers "" wherever a review is absent
// would apply exactly the plan R8 refuses. What the whole root removes is not
// a question about the installation's resource types in the first place: the
// retirement names every address it destroys, so any delete outside that set
// is a plan nobody announced, whatever it deletes.
func (r *initRun) retireWholeRootConsent(rets []infra.Retirement, spec infra.RepoSpec, pl *tf.Plan) error {
	fmt.Fprintf(r.w, "⚠ RETIRE (project %s, GCP project %s): %s\n", r.projectName, r.gcpProject, r.retireWhat(spec, rets))
	if pl == nil {
		// No plan yet (the prediction), or a plan that changes nothing: there is
		// no document to judge beyond the banner.
		return nil
	}
	if beyond := retireBeyondItself(pl, rets); len(beyond) > 0 {
		return userErr("the retirement will not apply this plan: it deletes %s, which the retirement did not announce", strings.Join(beyond, ", "))
	}
	return nil
}

// retireBeyondItself is the plan's deletes at addresses the retirement's own
// set does not name: the plan R8 refuses, in the order the plan carries them.
// A delete in the set, and a replace of a set address -- a delete and a create
// at once, which RetireAllowDelete admits -- are the retirement's own and not
// returned.
func retireBeyondItself(plan *tf.Plan, rets []infra.Retirement) []string {
	if plan == nil {
		return nil
	}
	allowed := make(map[string]bool)
	for _, a := range retireAllowDelete(plan, rets) {
		allowed[a] = true
	}
	var out []string
	for _, rc := range plan.ResourceChanges {
		if !slices.Contains(rc.Change.Actions, "delete") || allowed[rc.Address] {
			continue
		}
		out = append(out, rc.Address)
	}
	return out
}

// retireAdmit is the gate's admission in place of the retirement's second
// typed confirmation, in the shape gateStep uses for an ordinary stage: the
// document is read, the verdict is built from the rules the retirement itself
// ran, the gate is asked for it, and the confirmation comes back if the answer
// is not one that stands in for it.
//
// The document is the saved plan of this branch, which is the plan that
// followed the state removal: the counts and the delete list the confirmation
// would have shown were printed from those bytes, and the digest in the record
// is of them.
func (r *initRun) retireAdmit(ctx context.Context, t *tf.TF, rets []infra.Retirement, spec infra.RepoSpec, undone string, pl *tf.Plan, imports []tf.ImportKey) error {
	// The retirement's own deletes are what this step admits by itself; every
	// other change in the same plan is judged by the cover an ordinary step
	// is, and one it does not admit asks the typed confirmation: a plan that
	// happens to carry a retirement must not carry a loosening in with it.
	// "Every other change" includes what a change at one of those addresses
	// CREATES: a replace is a removal and a create at once, and the cover never
	// looks inside a change it refuses for its delete (tf.WithoutRemovals).
	if pl != nil {
		if why := r.notCovered(tf.WithoutRemovals(pl, retireAllowDelete(pl, rets)), imports); why != "" {
			fmt.Fprintf(r.w, "  %s\n", why)
			return r.retireConfirm(rets, spec, undone)
		}
	}
	g := r.gate
	if g == nil {
		// Unreachable: retireManaged read the gate before it removed anything
		// from the state. The refusing direction is the confirmation the
		// ordinary flow asks, not a silent admission.
		return r.retireConfirm(rets, spec, undone)
	}
	doc, err := t.ShowJSON(ctx, infra.PlanFile)
	if err != nil {
		// A plan nobody can read is a document no rule judged (D1012), which
		// is the shape gateStep reads as gateUnreadable: nothing is applied.
		return &initflow.GatedError{Reason: gateUnreadable, Err: err, Refusal: initflow.GateRefusedUnread}
	}
	conv := managedmode.ConvergeAdmitted(doc, retireAdmittedRules)
	m, err := g.g.admit(ctx, conv)
	if err != nil {
		return err
	}
	// D1024's second read has the last word: a project that stopped being
	// managed between the two reads keeps the confirmation it has always had,
	// and here that is the typed one -- the session this run is in is one that
	// can be asked (retireManaged said so before the state removal).
	if !initflow.GateStandsIn(r.conditions(), m) {
		return r.retireConfirm(rets, spec, undone)
	}
	gateNote(r.w, r.gateProceeded())
	return nil
}

// retireRecorded writes the audit record of a step the managed gate admitted
// (M6's recorded call, which gateStep's callers make after their write). It is
// the run's own last word about the retirement: nothing at all for the ordinary
// flow, which admitted nothing here, and nothing either when the second read of
// the marks took the admission back (the gate has nothing judged to record).
func (r *initRun) retireRecorded(ctx context.Context) error {
	if !r.retireAuto || r.gate == nil {
		return nil
	}
	return r.gate.g.recorded(ctx)
}

// retireAdmittedRules is what the record says admitted the retirement: the
// rules it ran, in the order it ran them. The cover of the embedded roots is
// deliberately not among them -- a retirement's own plan deletes addresses by
// design, and tf.NotCovered refuses every delete, so a plan this command
// applies can never be one that cover admits. What admits a retirement is
// narrower than a cover and it is these two.
var retireAdmittedRules = []string{
	"every address going away is one of this repository's own derived resources: the state removal took out only the addresses no apply can delete, the plan's own deletes are the retirement's addresses alone (the guard's allow-list), and no address of the set holds data (tf.RetirableTypes)",
	"nothing data-holding and nothing undecided is in the set: no bucket, no secret container, no image registry, no database, and no resource type this program has not decided on",
}

// retireManagedStops is what a managed project's plain update prints when it
// will not make the retirement by itself: the addresses that stopped it, one
// line each with the reason in the type's own words, so an owner reads what
// this is rather than a run that quietly stopped. Nothing retires them
// afterwards -- the gate's verdict is the managed project's own, and the flag
// that used to overrule it is gone (UO4a) -- so the block says that too, and
// what a person can still do by hand.
func retireManagedStops(stopped []infra.RetireStop) string {
	var b strings.Builder
	fmt.Fprint(&b, "note: a managed project's own update retires the derived resources it created and no others.\n")
	fmt.Fprintf(&b, "%d %s of this retirement %s not among them:\n",
		len(stopped), plural(len(stopped), "address", "addresses"), plural(len(stopped), "is", "are"))
	for _, s := range stopped {
		fmt.Fprintf(&b, "  %s — %s\n", s.Address, s.Why)
	}
	fmt.Fprint(&b, "nothing was removed from Terraform's state and nothing was deleted here.\n")
	fmt.Fprint(&b, "No fugaro command retires them: take one out of the state by hand, in this root's workdir, with terraform state rm.\n")
	return b.String()
}

// retireUndone is what a confirmation that was declined, or could not be
// asked at all, leaves behind -- in the words of what actually happened. The
// addresses that had already left the state by then are named, because the
// user has to know that the state is no longer the whole record of the
// project, and a message that said "nothing was removed" here would be
// false: by the second confirmation the removal has happened (I1).
func retireUndone(action string, removed []string) string {
	if len(removed) == 0 {
		return action + "; nothing had left Terraform's state and nothing was destroyed"
	}
	return fmt.Sprintf("%s; %d %s had already left Terraform's state (nothing was destroyed) and %s out of it: %s. Rerun %s to finish",
		action, len(removed), plural(len(removed), "address", "addresses"),
		plural(len(removed), "stays", "stay"), strings.Join(removed, ", "), "fugaro update")
}

// retireBlockers refuses a retirement the run cannot finish, before anything
// leaves the state. The case is a Cloud Run job the state holds with its
// deletion_protection still on: no apply can delete it (its resource has
// left the configuration) and the API delete is what finishes it, so the
// state removal is only safe when that call can actually be made. The one
// thing that stops it is a state whose own values carry no `name`: the API
// call has nothing to call with, and guessing a name is forbidden (design
// §3.1). Removing the address anyway would leave the job alive in GCP with
// nothing managing it and nothing said, so the run refuses (exit 1), names
// the address, and removes nothing (I3).
func retireBlockers(spec infra.RepoSpec, stateAddrs []string, rets []infra.Retirement, workdir string) error {
	inState := make(map[string]bool, len(stateAddrs))
	for _, a := range stateAddrs {
		inState[a] = true
	}
	var unnameable []infra.Retirement
	for _, ret := range rets {
		if ret.Kept != "" || !ret.Protected || !inState[ret.Address] || ret.Job != "" {
			continue
		}
		// Only a job the API delete finishes: JobDeleteLabels refuses every
		// other kind, including a job of a variant that is still deployed.
		if _, ok := infra.JobDeleteLabels(spec, ret); !ok {
			continue
		}
		unnameable = append(unnameable, ret)
	}
	if len(unnameable) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("nothing was removed from Terraform's state and nothing was applied: this retirement cannot be finished.")
	for _, ret := range unnameable {
		region := ret.Region
		if region == "" {
			region = spec.Region
		}
		fmt.Fprintf(&b, "\n  %s (%s): the state's own values carry no name for it, and fugaro never guesses one. Find it by its labels, then delete it by hand: %s\n    the state still holds the address, so take it out too, or the rerun's state removal refuses it and the same refusal comes back: `terraform state rm '%s'` in %s destroys nothing.",
			ret.Address, region, gcloudJobList(spec.GCPProject, region, infra.OrphanLabels(spec)), ret.Address, workdir)
	}
	b.WriteString("\nThen rerun fugaro update: with the job gone, and its address out of Terraform's state, the state removal, the plan and the apply can run.")
	return userErr("%s", b.String())
}

// retireResidue is the account a retirement owes when it stops after the
// state removal: those addresses are alive in GCP with nothing managing
// them, and the API delete is the step that has not happened. Naming them is
// the whole of design §6's rule -- the state and the cloud may not be left
// disagreeing silently -- and it is printed before the error the run returns,
// so the user reads what is left over, not only what went wrong.
func (r *initRun) retireResidue(spec infra.RepoSpec, rets []infra.Retirement, removed []string) {
	if len(removed) == 0 {
		return
	}
	fmt.Fprintf(r.w, "the run stopped after the state removal, so %s alive in GCP with nothing managing %s (nothing was destroyed):\n",
		plural(len(removed), "this address is", "these addresses are"), plural(len(removed), "it", "them"))
	for _, a := range removed {
		fmt.Fprintf(r.w, "  %s\n", a)
	}
	for _, ret := range rets {
		if ret.Job == "" || !slices.Contains(removed, ret.Address) {
			continue
		}
		region := ret.Region
		if region == "" {
			region = spec.Region
		}
		fmt.Fprintf(r.w, "  the Cloud Run job %s (%s) still has to be deleted through the API: %s\n",
			ret.Job, region, gcloudJobDelete(spec.GCPProject, region, ret.Job))
	}
	fmt.Fprintf(r.w, "Rerun %s: it plans and applies what is left, then deletes the orphaned jobs. It is safe to rerun (%s).\n",
		"fugaro update", "the addresses already out of the state are not removed twice")
}

// retireConfirm is one of the ordinary retirement's two confirmations, and the
// managed and ordinary unmanaged flows are its only callers: the whole root's
// retirement asks nothing and never reaches it (retireWholeRootConsent). It is
// askTyped and never ask: ask is covered by the run's own answer, and a
// retirement that answer could confirm is exactly what the design forbids --
// this step reaching no answer a run carries is what keeps it out. Nothing is
// typed for it any more (T7, docs/no-prompt-policy): the person at their own
// terminal is the confirmation, and --ask asks the y/N of the managed project
// that passed it. reachable=false means the run cannot ask at all (--yes,
// --non-interactive, --json, a pipe, a coding agent), and then nothing is
// removed and nothing is deleted.
//
// The refusal for that case is the retirement's own, not notConfirmed's
// (review round 4): askTyped showed no prompt at all -- the rule refuses
// before a typed confirmation runs -- so a step that was never put to anybody is not
// a step that was declined, and the ordinary refusal's ", or pass --yes once
// you have read what it does" names the one flag design §4.2 forbids for a
// retirement, which would send the reader straight back to the same refusal.
func (r *initRun) retireConfirm(rets []infra.Retirement, spec infra.RepoSpec, undone string) error {
	what := r.retireWhat(spec, rets)
	confirmed, reachable, err := r.askTyped(what)
	if err != nil {
		return err
	}
	if !reachable {
		if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
			return &initflow.AgentError{Marker: m}
		}
		return userErr("%s; %s", retireUnaskable(r.conditions()), undone)
	}
	if !confirmed {
		return r.notConfirmed(undone)
	}
	fmt.Fprintln(r.w, "  confirmed")
	return nil
}

// retireUnaskable is why a retirement's confirmation could not be
// asked: initflow's own "needs a real terminal" sentence, plus the flags of
// this run that make it unreachable. Nothing is typed at a confirmation any
// more (T7), so the sentence names the confirmation and not a name to type, and
// the flag list says what those flags do not do rather than a route to take:
// the two that once stood in for a confirmation are gone from the CLI (T11).
func retireUnaskable(c initflow.Conditions) string {
	msg := initflow.NeedsTerminal("the confirmation of a retirement")
	var flags []string
	if c.JSON {
		flags = append(flags, "--json")
	}
	if len(flags) > 0 {
		msg += " (" + strings.Join(flags, " and ") + " " + plural(len(flags), "never confirms", "never confirm") + " a retirement)"
	}
	return msg
}

// retireWhat is the banner both confirmations print -- and, for the whole
// root's retirement, the banner that prints with no question under it
// (retireWholeRootConsent): one line saying what the run is about to do. The
// secrets that stay behind and the jobs the API deletes are the summary's lists
// and the log's -- a question repeated every secret (the owner's feedback of
// 2026-11-28) is not a question.
func (r *initRun) retireWhat(spec infra.RepoSpec, rets []infra.Retirement) string {
	api := r.retireAPI(spec, rets)
	var b strings.Builder
	// No counts of the plan's own: before the state removal no plan exists
	// at all, and the plan's real counts are the second consent step's to
	// show. What is named here is what fugaro knows now: the addresses, the
	// state removal and the API deletes.
	//
	// The state removal is the one step that is already past tense by the
	// second consent step (review round 3): it runs between the two, so a
	// banner that asked again for "remove 2 from Terraform's state" would
	// re-ask for a step the run has taken and that the terminal has already
	// reported. The user is consenting to what remains -- the apply and the
	// API deletes -- and the count of what left the state is still named, as
	// a fact rather than as a task. Both consents share this banner, and
	// r.retireRemoved is what tells them apart.
	//
	// The resume whose plan changes nothing is the third tense (I-C): there is
	// no apply left either, so the delete is the whole of what remains and the
	// banner names that and nothing more.
	switch removed := len(r.retireRemoved); {
	case r.retireClean:
		left := "the plan changes nothing"
		if removed > 0 {
			left = fmt.Sprintf("the plan changes nothing and %d %s already out of Terraform's state (destroying nothing)",
				removed, plural(removed, "address is", "addresses are"))
		}
		fmt.Fprintf(&b, "retire %d %s of %s: %s, so what remains is the delete of %d Cloud Run %s through the API.",
			len(rets), plural(len(rets), "address", "addresses"), r.gcpProject, left,
			len(api), plural(len(api), "job", "jobs"))
	case removed > 0:
		fmt.Fprintf(&b, "retire %d %s of %s: %d %s already out of Terraform's state, so what remains is the apply and the delete of %d Cloud Run %s through the API.",
			len(rets), plural(len(rets), "address", "addresses"), r.gcpProject,
			removed, plural(removed, "address is", "addresses are"),
			len(api), plural(len(api), "job", "jobs"))
	default:
		fmt.Fprintf(&b, "retire %d %s of %s: remove %d from Terraform's state (destroying nothing), then apply, then delete %d Cloud Run %s through the API.",
			len(rets), plural(len(rets), "address", "addresses"), r.gcpProject,
			len(infra.Removals(r.retireState, rets)), len(api), plural(len(api), "job", "jobs"))
	}
	if r.retireWholeRoot {
		// The one destruction no plan of this root ever showed before M2, and
		// the one fugaro's "never deletes a registry" promise bends for: the
		// repository's whole root goes, its image registry and the images in
		// it included, because a registry per retired repository is a registry
		// forever (F18). It is named here, in the words of what it is, rather
		// than left to the plan's delete list.
		b.WriteString(" This is the repository's whole root: the apply destroys its image registry and every image in it, its jobs, its accounts and its grants.")
	}
	return b.String()
}

// retireAllowDelete is the guard's allow-list for a retirement: the plan's
// own deletes of the retirement's addresses, so what may be destroyed is the
// retirement's and never wider (design §3.3, §4.2d; the flag that once
// narrowed this list is gone, D3431).
//
// The re-pointed grants are added on top and are not the flag's to narrow
// (infra.RepointedGrantAllowDelete): the plan a retirement runs is the
// repository's own convergence, so it carries the same replaces the ordinary
// plan does, and a retirement that refused one would end with the summary's
// own `--retire` refused — the dead end the owner's run of 2026-11-27 read.
// They are replaces the run still declares on both sides, not
// retirements, so the set this list is bounded to is untouched.
func retireAllowDelete(plan *tf.Plan, rets []infra.Retirement) []string {
	return append(infra.RetireAllowDelete(plan, rets), infra.RepointedGrantAllowDelete(plan)...)
}

// deleteList is the plan's deletes, one address a line: what the second
// confirmation puts in front of the user, the real list rather than the
// prediction the summary printed.
func deleteList(plan *tf.Plan) string {
	var b strings.Builder
	for _, rc := range plan.ResourceChanges {
		if slices.Contains(rc.Change.Actions, "delete") {
			fmt.Fprintf(&b, "  delete %s\n", rc.Address)
		}
	}
	return b.String()
}

// preventDestroyAbort is whether a failed plan is Terraform refusing a
// prevent_destroy resource: the §3.3 signature, matched whitespace-
// normalized because Terraform wraps the message to the terminal width.
func preventDestroyAbort(err error) bool {
	return preventDestroyAddress(err) != "" || preventDestroyText(err)
}

// preventDestroyText is whether the failed plan carries Terraform's
// prevent_destroy refusal at all, address or not.
func preventDestroyText(err error) bool {
	var xe *tf.ExitError
	if !errors.As(err, &xe) {
		return false
	}
	if xe.Command != "plan" {
		// Only the plan's own failure is re-framed: the same words out of
		// another command are that command's failure, not a plan abort.
		return false
	}
	return strings.Contains(collapseSpace(xe.Stderr), preventDestroyMarker)
}

// preventDestroyMarker is the clause Terraform's refusal ends with, matched
// whitespace-normalized because Terraform wraps the message to the terminal
// width.
const preventDestroyMarker = "has lifecycle.prevent_destroy set, but the plan calls for this resource to be destroyed"

// preventDestroyAddress is the resource address Terraform names in front of
// that clause: the plan's own words, pulled out so the refusal can name the
// resource instead of asking the user to read Terraform's text.
func preventDestroyAddress(err error) string {
	var xe *tf.ExitError
	if !errors.As(err, &xe) || xe.Command != "plan" {
		return ""
	}
	msg := collapseSpace(xe.Stderr)
	i := strings.Index(msg, preventDestroyMarker)
	if i < 0 {
		return ""
	}
	words := strings.Fields(msg[:i])
	for j := len(words) - 1; j >= 0; j-- {
		if words[j] == "Resource" {
			return strings.Join(words[j+1:], " ")
		}
	}
	return ""
}

// collapseSpace folds every run of whitespace, newlines included, to one
// space: the message Terraform wraps is matched as one line.
func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// retireAborted is what a plan aborted on prevent_destroy gets instead of
// Terraform's text: the reason, the address, and -- only when it is the
// address's own answer -- the next command (design §3.3).
//
// --retire is named only when the aborting address is one of the retirements
// this run read: for any other address the state removal would not touch it,
// the same plan would abort in the same place, and pointing at --retire would
// be advice that cannot work. For any other address the two ways out are
// named instead (M-1): revert the configuration change that asked for the
// destruction, or take the address out of Terraform's state.
//
// The state removal is the only way fugaro offers for anything it does not
// retire, and it is the same route the two protected addresses get (review
// round 2, I-B; below). "Take the lifecycle.prevent_destroy block out of the
// module" used to be named here and is not advice a reader can follow: the
// one remaining declaration of the block is the secret container's, in the
// repository module a release behind applied (the block IS fugaro's promise
// that it never deletes a secret or a secret version, and the registry's own
// left every registry of the tree in ground-rules DG3, D3430) -- and an edit
// to a tree the binary rewrites is gone before the rerun, which is every root
// this release ships (PrepareWorkdir).
// Where the address cannot be read out of Terraform's text at all, the
// removal is asked for by the address Terraform itself named.
//
// The secret container and the registry are told which of the two sides they
// are on: their state removal destroys nothing and leaves the value or the
// images in GCP, and fugaro never destroys them, so they are never told to
// revert a configuration change that asked for their destruction.
func retireAborted(rets []infra.Retirement, addr, workdir string) error {
	where := ""
	if addr != "" {
		where = "\n  " + addr
	}
	if slices.ContainsFunc(rets, func(r infra.Retirement) bool { return r.Address == addr }) && addr != "" {
		return userErr("the plan was refused: %s carries lifecycle.prevent_destroy, so Terraform will not plan its destruction, and this change retires it.%s\nRerun at a terminal: `fugaro update` removes the protected addresses from Terraform's state (destroys nothing), applies, and deletes the orphaned jobs through the Cloud Run API.", addr, where)
	}
	if keeps, never := neverDestroyed(addr); never {
		return userErr("the plan was refused: %s carries lifecycle.prevent_destroy, so Terraform will not plan its destruction.%s\nfugaro read no retirement for this address, so a retirement would remove nothing here and the same plan would abort in the same place. Fugaro never destroys this resource -- the block is that promise, not a line to delete -- so only you can say which side is wrong:\n  - Terraform is holding a resource that should go: leave it in GCP and take it out of Terraform's state: `terraform state rm '%s'` in %s destroys nothing and keeps %s; then rerun `fugaro update`.\n  - the resource should stay: revert the configuration change that asked for its destruction, then rerun.", nonEmpty(addr, "a resource"), where, addr, workdir, keeps)
	}
	rm := "the address named in Terraform's error"
	if addr != "" {
		rm = "'" + addr + "'"
	}
	return userErr("the plan was refused: %s carries lifecycle.prevent_destroy, so Terraform will not plan its destruction.%s\nfugaro read no retirement for this address, so a retirement would remove nothing here and the same plan would abort in the same place. Only you can say which side is wrong:\n  - Terraform is holding a resource that should go: take it out of Terraform's state with `terraform state rm %s` in %s -- that destroys nothing; then rerun `fugaro update`.\n  - the resource should stay: revert the configuration change that asked for its destruction, then rerun.", nonEmpty(addr, "a resource"), where, rm, workdir)
}

// neverDestroyedTypes are the resource types fugaro never destroys, each
// with what its state removal leaves behind: the repository's secret
// container (one container holds every version, so deleting it deletes the
// secret and its value) and its Artifact Registry repository (every image in
// it). The container is the type whose module declaration carries the
// lifecycle.prevent_destroy that aborts the plan above
// (deploy/terraform/gcp/modules/repo/secrets.tf); the registry's carried one
// until ground-rules DG3 took it off every registry of the tree (D3430).
//
// The match is on the type with its trailing dot, so
// `google_secret_manager_secret.this` is one and
// `google_secret_manager_secret_iam_member.operator` -- the grant, which
// fugaro does delete -- is not.
var neverDestroyedTypes = map[string]string{
	"google_secret_manager_secret.":        "the secret and its value",
	"google_artifact_registry_repository.": "the registry and the images in it",
}

// neverDestroyed is whether addr is one of those, and what stays behind.
func neverDestroyed(addr string) (keeps string, ok bool) {
	for typ, keeps := range neverDestroyedTypes {
		if strings.Contains(addr, typ) {
			return keeps, true
		}
	}
	return "", false
}

// nonEmpty is s, or fallback for the empty string, in a message that has to
// read as a sentence whether or not the address was found.
func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// retireDelete is the run's last step: the jobs the state removal left
// unmanaged, deleted through the Cloud Run API under the operator's own
// credentials, and the model containers a KS15 release took out of the spec,
// deleted through Secret Manager's. Each one is deleted only after its labels
// say it is this repository's, and a job's delete operation is polled to a
// terminal state before the run reports anything as done.
func (r *initRun) retireDelete(ctx context.Context, c *infra.Clients, spec infra.RepoSpec) error {
	var firstErr error
	// Only the rows the API delete is what finishes: a job the state still
	// holds and the plan deleted is not one of them, and calling the API on
	// it would be a second delete of a resource the apply already took.
	api := r.retireAPI(spec, r.retireSet)
	for _, ret := range api {
		// A container this run released (SecretDeleteLabels, KS15/D3005) is
		// the one other resource a retirement finishes through an API. It is
		// asked first: the two rules never both answer for one row, and this
		// reads which one this is before a job's name is asked for.
		if want, ok := infra.SecretDeleteLabels(spec, ret); ok {
			if err := r.deleteReleasedContainer(ctx, c, spec, ret, want); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		want, ok := infra.JobDeleteLabels(spec, ret)
		if !ok {
			continue
		}
		region := ret.Region
		if region == "" {
			region = spec.Region
		}
		if ret.Job == "" {
			// A job address the state holds whose own `name` could not be
			// read: the state removal took the address out and Protected
			// kept it there for that reason, so no apply can delete it
			// either, and the job is alive in GCP with nothing managing it.
			// The API delete needs a name and guessing one is forbidden
			// (design §3.1), so this is a leftover the run names and the
			// user finishes by hand -- never a silent success (§4.2c).
			err := fmt.Errorf("its name could not be read from Terraform's state, so the API delete has no name to call: %s", gcloudJobList(spec.GCPProject, region, want))
			fmt.Fprintf(r.w, "apply ok, job delete impossible: the Cloud Run job behind %s (%s) is alive in GCP with nothing managing it: %v\n", ret.Address, region, err)
			r.retireFailed(err)
			if firstErr == nil {
				firstErr = userErr("the Cloud Run job behind %s (%s) was removed from Terraform's state and is alive in GCP with nothing managing it: %v",
					ret.Address, region, err)
			}
			continue
		}
		err := deleteOrphanedJob(ctx, c, spec.GCPProject, region, ret.Job, want)
		if err == nil {
			fmt.Fprintf(r.w, "deleted the orphaned Cloud Run job %s (%s, %s)\n", ret.Job, region, ret.Address)
			continue
		}
		var still *stillDeletingError
		outcome := "apply ok, job delete failed"
		if errors.As(err, &still) {
			// Neither success nor failure: the run exits non-zero with the
			// job and the operation named, and a rerun re-attempts without
			// starting a second delete on a job already going away.
			outcome = "apply ok, job delete still running"
		}
		fmt.Fprintf(r.w, "%s: %v\n", outcome, err)
		fmt.Fprint(r.w, "apply ok, and the job is out of Terraform's state and fugaro.yaml; rerun fugaro update to re-attempt the delete\n")
		r.retireFailed(err)
		if firstErr == nil {
			firstErr = userErr("%s for Cloud Run job %s (%s): %v\nRerun %s: it re-attempts the delete, which is safe (%s)",
				outcome, ret.Job, region, err, "fugaro update", "the job is out of state and the plan is clean")
		}
	}
	return firstErr
}

// deleteReleasedContainer deletes one model container this run released
// (KS15, D3005) through Secret Manager's API, after the last apply, and says
// in one line what happened. It is deleteOrphanedJob's own shape, because it
// is the same three outcomes: deleted, 404 read as already done, and a delete
// the operator's credentials were refused — with the one difference the
// resource makes, that Secret Manager's delete is synchronous and there is no
// operation to wait on.
//
// The container's ID is the state's own `secret_id` (infra.FillFromState), and
// a row without one is named and left rather than guessed: the address left
// Terraform's state in step 1, so no apply can delete it either.
//
// The value is never in any of these lines: a container is named by its Secret
// Manager ID and by the logical name of the credential it holds, and neither is
// a value.
func (r *initRun) deleteReleasedContainer(ctx context.Context, c *infra.Clients, spec infra.RepoSpec, ret infra.Retirement, want map[string]string) error {
	if ret.SecretID == "" {
		err := fmt.Errorf("its Secret Manager ID could not be read from Terraform's state, so the API delete has no name to call: %s", gcloudSecretList(spec.GCPProject, want))
		fmt.Fprintf(r.w, "apply ok, container delete impossible: the model container behind %s is alive in GCP with nothing managing it: %v\n", ret.Address, err)
		r.retireFailed(err)
		return userErr("the model container behind %s was removed from Terraform's state and is alive in GCP with nothing managing it: %v", ret.Address, err)
	}
	err := deleteOrphanedContainer(ctx, c, spec.GCPProject, ret.SecretID, want)
	if err == nil {
		fmt.Fprintf(r.w, "deleted the repository's model container %s (%s)\n", ret.SecretID, ret.Address)
		return nil
	}
	fmt.Fprintf(r.w, "apply ok, container delete failed: %v\n", err)
	fmt.Fprint(r.w, "apply ok, and the container is out of Terraform's state and fugaro.yaml; rerun fugaro update to re-attempt the delete\n")
	r.retireFailed(err)
	return userErr("apply ok, container delete failed for Secret Manager container %s (%s): %v\nRerun %s: it re-attempts the delete, which is safe (%s)",
		ret.SecretID, ret.Address, err, "fugaro update", "the container is out of state and the plan is clean")
}

// retireFailed records a delete that did not finish, so --json says the same
// thing the run printed.
func (r *initRun) retireFailed(err error) {
	r.res.Warnings = append(r.res.Warnings, "the retirement's delete did not finish: "+err.Error())
}

// stillDeletingError is a job delete whose operation had not reached a
// terminal state when the wait ran out: not success, not failure, and a
// rerun re-attempts it (design §4.2c).
type stillDeletingError struct {
	Job       string
	Operation string
	Waited    time.Duration
}

func (e *stillDeletingError) Error() string {
	return fmt.Sprintf("Cloud Run job %s is still deleting: its operation %s is not done after %s", e.Job, e.Operation, e.Waited)
}

// deleteOrphanedJob deletes one Cloud Run job fugaro's configuration no
// longer produces, after checking that it is ours (design §4.2c, Review
// Focus 7):
//
//   - the labels first, and every pair in want must match: the job is out of
//     the state and out of fugaro.yaml, but the cloud is still the record of
//     what it is. A job that is not ours is refused, never deleted, and the
//     refusal is an error: the run exits 1 rather than reporting success;
//   - a 404 is success: a job that is already gone (a resumed run, a hand
//     delete) is done;
//   - the delete returns a long-running operation, which is polled to a
//     terminal state: reporting success on its creation would be the silent
//     disagreement the design forbids. A wait that runs out is
//     *stillDeletingError, a third outcome;
//   - a PERMISSION_DENIED is a named outcome too: the installation's launcher
//     role holds no run.jobs.delete, so this call runs as the operator, whose
//     own credentials may not have it. The error carries the gcloud command
//     that finishes the work by hand.
func deleteOrphanedJob(ctx context.Context, c *infra.Clients, project, region, job string, want map[string]string) error {
	name := "projects/" + project + "/locations/" + region + "/jobs/" + job
	live, err := c.Run.Projects.Locations.Jobs.Get(name).Context(ctx).Do()
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading it (run.jobs.get): %w; delete it by hand with: %s", err, gcloudJobDelete(project, region, job))
	}
	if !infra.HasMarks(live.Labels, want) {
		return fmt.Errorf("it does not carry %s; it is not this repository's job to delete. Check it by hand, and delete it only if it is yours: %s",
			missingLabels(live.Labels, want), gcloudJobDelete(project, region, job))
	}
	op, err := c.Run.Projects.Locations.Jobs.Delete(name).Context(ctx).Do()
	if err != nil {
		if apiCode(err) == http.StatusForbidden {
			return fmt.Errorf("permission denied (run.jobs.delete is in no fugaro role: the installation's launcher holds run.jobs.get and run.jobs.list, not the delete), and this call runs as you: %w. Delete it with: %s",
				err, gcloudJobDelete(project, region, job))
		}
		return fmt.Errorf("the delete was refused: %w; retry with: %s", err, gcloudJobDelete(project, region, job))
	}
	waited := time.Duration(0)
	for !op.Done {
		if waited >= time.Duration(retireDeletePolls)*retireDeletePoll {
			return &stillDeletingError{Job: job, Operation: op.Name, Waited: waited}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retireDeletePoll):
		}
		waited += retireDeletePoll
		next, err := c.Run.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()
		if err != nil {
			return fmt.Errorf("reading its operation %s (run.operations.get): %w; check it with: %s",
				op.Name, err, gcloudJobDelete(project, region, job))
		}
		op = next
	}
	if op.Error != nil {
		return fmt.Errorf("its operation %s failed: %s (code %d); retry with: %s",
			op.Name, op.Error.Message, op.Error.Code, gcloudJobDelete(project, region, job))
	}
	return nil
}

// gcloudJobDelete is the command that finishes by hand what the API delete
// could not: printed in the summary's failure paths and in every refusal, so
// the run never ends with work left and no way to see it through.
func gcloudJobDelete(project, region, job string) string {
	return "gcloud run jobs delete " + job + " --project " + project + " --region " + region
}

// gcloudJobList is the command that finds a job whose name the state could
// not give: its own labels are what identify it, and they are the same set
// the API delete would have checked.
func gcloudJobList(project, region string, want map[string]string) string {
	var filter []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		filter = append(filter, "labels."+k+"="+want[k])
	}
	return "gcloud run jobs list --project " + project + " --region " + region +
		" --filter='" + strings.Join(filter, " AND ") + "'"
}

// missingLabels is the label that kept a job from being deleted, named: the
// user has to be able to see which one it was.
func missingLabels(have, want map[string]string) string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if have[k] != want[k] {
			out = append(out, k+"="+want[k]+" (found "+strconv.Quote(have[k])+")")
		}
	}
	return strings.Join(out, ", ")
}

// isNotFound is discovery's own 404 rule: the resource is not there, which
// for a delete is the work already done.
func isNotFound(err error) bool { return apiCode(err) == http.StatusNotFound }

// apiCode is the Google API's own HTTP status of err, or 0 when err is not
// an API error at all.
func apiCode(err error) int {
	var ae *googleapi.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return 0
}

// plural picks the word for n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// recordUpdate writes this run's retirement into the machine's own record of
// the last update (localcfg's update.json, in the state directory the
// remembered checkouts live in): the console's Project tab draws what the last
// plain `fugaro update` retired, and how many runs were in flight while it did,
// and nothing else on this machine keeps either (F20, F21, D1484, D1485).
//
// It is called where the run's retirement is settled and nowhere else, once
// per run:
//
//   - the run found nothing to retire, which is a record of its own: an empty
//     set replaces the previous update's, so the screen never draws an earlier
//     update's rows as the last one's. The read arms it (retireNone) and the
//     run's own plan finishes it -- planRepo's two successful returns -- so an
//     empty set is written by an update that got through its plan and by no
//     other. This is also the one site the read has to have *proved*: an empty
//     set the run could not look for -- a state it could not read, a label call
//     that did not answer (retireLooked) -- is not "nothing to retire" but the
//     absence of an answer, and writing it would replace the previous update's
//     rows, which are kept nowhere else, with a sentence the run has no right
//     to (design §3.1a's rule for the summary, and D1483's for the count:
//     unknown is not zero, one member over);
//   - --retire ran the guarded flow to the end, or a managed project retired
//     its own derived addresses (retireManaged) -- the two flows that remove
//     addresses from the state and delete them;
//   - the run's set was left to the ordinary plan, written after that plan
//     applied (planRepo's tail), which is the one other way an address of the
//     set goes away.
//
// A run that stops before any of them -- a refusal, a confirmation that was
// not given, a failed apply, a plan that aborted on prevent_destroy,
// --plan-only -- records nothing, the empty set included: the last update that
// settled a retirement is the one the record names, which is a truer sentence
// than a run that retired nothing overwriting it. `fugaro setup --repo`
// records nothing either: its door is not the update's, and a first onboarding
// is not the last update of anything.
//
// The record is keyed by project, and an update converges the repository its
// checkout belongs to (the converge's repository stage runs this engine for
// "."): what it holds is the retirement of the last update, which is one
// repository's per run. "The last update retired nothing" is exactly that
// sentence, and At says which run it was.
//
// It is best effort in the direction the whole upgrade depends on (CLAUDE.md's
// HARD RULE): a state directory that cannot be written warns and the update
// finishes, because the record is the console's and the installation's update
// is the user's. The warning is not optional the way recordCheckout's silence
// is -- "the next command records it again" is true of a checkout, which is
// recorded by every command that works in one, and false of this: nothing
// writes this record until the next update.
func (r *initRun) recordUpdate(ctx context.Context, lc *localcfg.Config, rets []infra.Retirement) {
	if r.o.door != updateDoor.name || r.o.planOnly {
		return
	}
	if len(rets) == 0 && !r.retireLooked {
		return
	}
	up := localcfg.UpdateProject{At: time.Now(), Retire: updateRecordRows(rets)}
	// The count is read through the budget database the project publishes to,
	// the way the policy publish's own refusal counts runs (project_cmd.go's
	// runsInFlight). A project with no budget backend has no registry to read,
	// which is not worth a line on every update; a read that fails when there
	// is one leaves the number absent and says so, because a console that
	// draws a smaller number than the runs that were really there is what
	// D1483 is about.
	if _, db, err := budgetDBFor(ctx, lc); err == nil {
		if n, err := runsInFlight(ctx, db, lc); err == nil {
			up.RunsInFlight = &n
		} else {
			r.warn(fmt.Sprintf("could not count the runs in flight while %s's retirement was settled (%v); this update's record says nothing about them", lc.Name, err))
		}
	}
	if err := localcfg.RecordUpdate(os.Getenv, r.projectName, up); err != nil {
		path, _ := localcfg.UpdateRecordPath(os.Getenv)
		r.warn(fmt.Sprintf("this update's retirement was not recorded in %s (%v): the console's project screen reads that record, so it keeps drawing whatever the previous update left there. The next update writes it again, once that directory can be written", path, err))
	}
}

// recordRetiredNothing writes the record of a run that read its retirement set
// and found it empty (retireNone): this update had nothing to retire, and the
// screen may not keep drawing the previous update's rows as the last one's. It
// is called from planRepo's two successful returns and nowhere else -- the
// no-changes one and the tail after an apply -- so nothing here is written by a
// run that stopped after the read: an update that was refused, that was not
// confirmed, that aborted on prevent_destroy or whose apply failed leaves the
// previous update's rows, which are kept nowhere else, exactly as they were.
//
// The flag is cleared with the write, so the plan of a run that built images --
// which reads no retirement of its own -- does not write the same settlement a
// second time.
func (r *initRun) recordRetiredNothing(ctx context.Context, lc *localcfg.Config) {
	if !r.retireNone {
		return
	}
	r.retireNone = false
	r.recordUpdate(ctx, lc, nil)
}

// updateRecordRows is the run's own rows as the record holds them. The record
// cannot name infra.Retirement (internal/infra imports localcfg), so the two
// types are kept in step by hand and by TestUpdateRecordRowsAreTheRunsOwn, in
// which both documents must come out byte for byte the same.
func updateRecordRows(rets []infra.Retirement) []localcfg.UpdateRetirement {
	out := make([]localcfg.UpdateRetirement, 0, len(rets))
	for _, r := range rets {
		out = append(out, localcfg.UpdateRetirement{
			Address: r.Address, Kind: r.Kind, Cause: r.Cause, Kept: r.Kept,
			Logical: r.Logical, SecretID: r.SecretID, Job: r.Job, Region: r.Region, Protected: r.Protected,
		})
	}
	return out
}

// servedRepo is one enrolled repository UO2's walk retires the root of: the
// view it was read through and the provider its slug and spec are computed
// with.
type servedRepo struct {
	view     repoView
	provider string
}

// retireEnrolledRoots is UO2's whole-project walk (D3421): the update that
// runs outside any checkout takes every enrolled repository off the
// per-repository terrace the release behind it left -- the jobs and schedulers
// deleted, the secret containers kept -- with no flag naming one of them and
// no checkout of any of them.
//
// It is one pass over the repositories the project enrols (e.repos, the reader
// every stage of this run reads), and per repository the same flow the door
// runs for its own (retireSharedRoot): the state listing that says whether
// there is a root of its own at all, the whole-root destroy behind the
// retirement's own consent step, the API delete of the jobs no apply can
// finish, and the forget of an emptied state object. What the door reads out
// of a checkout goes unread here and is composed from the default branch's own
// fugaro.yaml instead (repoView.Cfg): a repository whose spec cannot be
// composed that way is named in one line and left for the update that runs in
// its checkout.
//
// Two facts decide whether a repository is retired here, and both are about it
// having somewhere to run once its own root is gone:
//
//   - a shared-job profile admits it (infra.SharedRepo, over the published
//     policy: a default-named profile's own list is the enrolment it was
//     written with and the project's allow_repos is what it admits through,
//     DerivedProfileScope, so a repository the project's list names is admitted
//     however the profile was written). A repository no profile serves keeps
//     its root, and one line names it and the profile to add (D3458). The
//     provider the admission is read with is the entry's own, the value the
//     repository's checkout door wrote (repoProviderOf).
//   - the profile's shared jobs serve every Claude account the repository
//     records (rootRetireHolds, R5): a launch on a shared job picks the job its
//     account maps to, so an account no profile serves keeps the root and one
//     line names each account left out.
//
// Everything else the flow already holds: a job with a run in flight, an image
// that does not resolve and a Bitbucket proxy that is off each leave the
// repository with one line and are retried by a later update (rootRetireHolds,
// F38, D3450).
// One repository's own refusal never ends the walk (D3644): the root that could
// not be read or retired is held for the owner — its line names it and the
// reason — and the repositories behind it are retired in the same update. Only
// a failure of the project's own read (its policy, its installation, its
// clients) stops the walk, because there is nothing left for it to converge.
func (r *initRun) retireEnrolledRoots(ctx context.Context, e *initEngine, l *initflow.Ledger) error {
	return r.retireRootsOf(ctx, e, l, nil)
}

// retireRootsOf is the walk, for every repository (only nil) or for the ones a
// re-check first read after the credentials service moved: it reads the others
// as the first pass did, and leaves their lines and the run's note alone.
func (r *initRun) retireRootsOf(ctx context.Context, e *initEngine, l *initflow.Ledger, only []repoView) error {
	lc := e.lc
	views, _ := e.repos(ctx)
	if only == nil && slices.ContainsFunc(views, func(v repoView) bool { return !v.Read() }) {
		e.afterServiceMoves("retire-roots", func(ctx context.Context, fresh []repoView) error {
			return r.retireRootsAfterMove(ctx, e, fresh)
		})
	}
	if len(views) == 0 {
		// A project that enrols no repository is the skip the stage's own Check
		// keeps (init_repo_stage.go): this covers nothing and claims nothing.
		return nil
	}
	p, found, err := repoPolicyRead(ctx, lc)
	if err != nil {
		r.warn(fmt.Sprintf("no repository's own root is retired here: the project's policy could not be read (%v); the next update retires them once that read answers", err))
		return nil
	}
	policy := repoPolicyInput(lc, p, found, err)
	policyHoldCause := repoPolicyHoldCause(lc, err)
	var served []servedRepo
	for _, v := range canonicalViews(views) {
		if !v.Read() {
			// A repository this run could not read is one it cannot compose a
			// root of (R13): its own root keeps running it, and it is the line
			// the reader's other stages print.
			continue
		}
		if only != nil && !slices.ContainsFunc(only, func(o repoView) bool { return repoSortKey(o.Repo) == repoSortKey(v.Repo) }) {
			continue
		}
		provider := v.Provider
		if provider == "" {
			provider = repoProviderOf(lc, v.Repo)
		}
		if !infra.SharedRepo(policy, provider, v.Repo) {
			r.noteUnservedRepo(policy, v.Repo, provider)
			continue
		}
		served = append(served, servedRepo{view: v, provider: provider})
	}
	if len(served) == 0 {
		if only != nil {
			return nil
		}
		r.enrolmentNote = fmt.Sprintf("none of the project's %d enrolled %s keeps a root of its own: every one of them is on the project's shared jobs", len(views), plural(len(views), "repository", "repositories"))
		return nil
	}
	// The cloud work only once a repository is served: a project no profile
	// serves returned above with its one line and reads neither the
	// installation's state bucket nor its outputs.
	inst, err := installSpec(r.o, lc, r.withheld)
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
	outs, err := r.installationOutputs(ctx, lc, e.bin, inst.StateBucket)
	if err != nil {
		return err
	}
	// The enrolment before the retirement, and for every served repository
	// whatever the retirement's own holds decide about it: the two are the
	// checkout door's steps in its own order (repoEngine: enrolSharedRepo, then
	// retireSharedRoot), so one plain update leaves a served repository with
	// nothing a `fugaro update` in its checkout would still write.
	r.convergeSharedEnrolments(ctx, lc, policy, outs, served)
	retired, holds := 0, 0
	var rets []infra.Retirement
	for _, s := range served {
		slug, err := task.Slug(s.provider, s.view.Repo)
		if err != nil {
			r.warn(fmt.Sprintf("%s's own root is not retired here: %v", oneLineCLI(s.view.Repo), err))
			continue
		}
		rdir, err := infra.RepoWorkdir(os.Getenv, lc.GCPProject, slug)
		if err != nil {
			r.warn(fmt.Sprintf("%s's own root is not retired here: %v", oneLineCLI(s.view.Repo), err))
			continue
		}
		r.res.Workdir = rdir
		spec, err := infra.Repo(infra.Inputs{LC: lc, Repo: s.view.Repo, Cfg: s.view.Cfg, Policy: policy, Installation: outs, GitHubAppID: r.o.githubAppID})
		if err != nil {
			r.warn(fmt.Sprintf("%s's own root is not retired here: its spec could not be composed from its default branch (%v); an update in its checkout retires it", oneLineCLI(s.view.Repo), err))
			continue
		}
		// The whole-root state is per repository, and the walk is one initRun:
		// a flag left set for the repository before this one would skip its
		// lift or its own reading of the tree (retireFromStateOnly).
		r.retired, r.retireWholeRoot, r.retireFromStateOnly, r.retireSet = false, false, false, nil
		if err := r.retireSharedRoot(ctx, c, e.bin, rdir, lc, policy, policyHoldCause, spec, inst.StateBucket, slug, infra.RepoRootOptions{}, true); err != nil {
			holdRepo(l, s.view.Repo, "its own root is not retired here: "+err.Error())
			continue
		}
		if r.retired {
			retired++
			rets = append(rets, r.retireSet...)
			l.Add(newRepoLine(s.view.Repo, initflow.RepoDone, ""))
			continue
		}
		holds++
	}
	if len(rets) > 0 {
		if only != nil {
			rets = append(slices.Clone(r.res.Retire), rets...)
		}
		r.res.Retire = rets
	}
	if only != nil {
		return nil
	}
	r.enrolmentNote = fmt.Sprintf("retired the own roots of %d of the project's %d enrolled %s", retired, len(views), plural(len(views), "repository", "repositories"))
	if holds > 0 {
		r.enrolmentNote = fmt.Sprintf("%s; %d left for a later update", r.enrolmentNote, holds)
	}
	return nil
}

// retireRootsAfterMove walks the repositories first read after the service
// moved, in a ledger of its own: the stage has reported, so the new lines are
// said once here, and a hold is the owner's as it is in the stage.
func (r *initRun) retireRootsAfterMove(ctx context.Context, e *initEngine, fresh []repoView) error {
	l := &initflow.Ledger{}
	if err := r.retireRootsOf(ctx, e, l, fresh); err != nil {
		return err
	}
	e.printRepoLines(l.RepoLines())
	if held := l.Holds(); len(held) > 0 {
		return &initflow.NeedsYouError{Left: heldLeft(r.o, held)}
	}
	return nil
}

// noteUnservedRepo is UO2's one line for a repository no shared-job profile
// serves (D3458): the line names the repository and the profile setting --
// the profile, with the resources and the image it carries -- the project has
// yet to add for it. Its own root is not retired: nothing else runs its
// workflows, and no per-repository job is made for it here either.
func (r *initRun) noteUnservedRepo(policy *projectpolicy.Policy, repo, provider string) {
	if provider == "" {
		r.warn(fmt.Sprintf("note: %s runs on no shared profile: this machine's config records no provider for it, so add repos.%s.provider to the project's settings and update again", oneLineCLI(repo), repo))
		return
	}
	var profiles map[string]projectpolicy.Profile
	if policy != nil {
		profiles = policy.Profiles
	}
	name := projectpolicy.ProfileToAdd(profiles, provider)
	r.warn(fmt.Sprintf("note: %s runs on no shared profile: add profiles.%s (its resources and image) to the project's settings and update again", oneLineCLI(repo), name))
}

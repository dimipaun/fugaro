package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// The run's one confirmation (design m11 §9, "one confirmation per run").
//
// In a project Fugaro owns, the ordinary steps (the Terraform applies of the
// installation, the Firebase root, the history job and the repository, the
// state bucket, the Viewer-read removal, the Firestore marks and rules, image
// copies that only add tags, the local config) share ONE confirmation, taken
// with a review screen the first time one of them has something to change (so
// a rerun with nothing to do asks nothing). Each step still prints its own
// exact plan and banner, and says it was covered.
//
// It never covers what is money, permanent, a secret or someone else's:
// project creation, billing, a Cloud Build,
// replacing a registry tag, an unlisted repository (confirmRepo), secrets.
// Those never call anything here: TestRunConfirmationCallSites lists the only
// files that may. And a step whose plan destroys, replaces or removes an IAM
// grant is not covered either (tf.Cover): it asks its own question. The
// Firestore database's creation is not one of them: no step confirms its
// location (D3090 of docs/location-preference), so it is a step of no
// confirmation at all.
//
// Fugaro-owned means: the project was created by this run (fugaro setup
// --create-project), or the runs bucket's fugaro/project.json names this
// project and this GCP project (read-only). A project that is neither (one an
// earlier run created and this one resumed, an unmarked one, a failed read) keeps the per-step typed
// confirmations as they were. The confirmation is per run, in memory only.

type reviewState int

const (
	reviewUnasked reviewState = iota
	reviewTaken
	reviewDeclined
	reviewNotOwned
)

// runReview is the run's one confirmation. Only the converge sets it up
// (initEngine.converge); every other mode of init leaves initRun.review nil,
// and so asks per step.
type runReview struct {
	// cover says which plans the run's one confirmation may cover (the
	// allowlist of tf.Cover, with the members the review screen lists).
	cover func() tf.Cover
	// firebase says whether the Firebase project is verified as Fugaro's.
	firebase func(context.Context) (bool, string)
	owner    func(ctx context.Context) (why string, owned bool)
	screen   func(ctx context.Context, why string)
	// access prints who else gets access beside the person, and the warning a
	// member that is a whole domain or the internet earns, on the screen. The
	// review screen keeps them where it keeps the review (reviewScreen); a
	// step the review does not speak for owes them anyway (sayAccess).
	access func(ctx context.Context)
	state  reviewState
}

// ctx is the command's context, or a background one in a test with none.
func (r *initRun) ctx() context.Context {
	if r.cmd != nil && r.cmd.Context() != nil {
		return r.cmd.Context()
	}
	return context.Background()
}

// runCovers reports whether the run's one confirmation covers an ordinary
// step now, taking it the first time. It is true for a person at a real
// terminal (initflow.CanConfirmRun: never --yes, --non-interactive, --json, a
// pipe, --plan-only or a coding agent), in a project Fugaro owns; nothing is
// typed for it (T7: the policy's confirmations are gone, and --ask is the flag
// that puts the review's own question back), and a "no" is a needs-you for
// this step and every one after it.
//
// In a managed project the confirmation is the gate's read of the two marks
// (the ruling of 2026-11-01): the ordinary steps go through, exactly as they do
// in a coding agent's session the gate admitted, and nobody is asked anything —
// so the review is the run's own account of itself rather than something a
// person reads before answering, and it goes to the log with the rest of that
// account, coming back on the terminal under --verbose (reviewScreen). The
// review is printed ONCE either way, as the question the person answered was
// asked once.
//
// A session nobody is at takes it the same way the owner's terminal does, and
// that is what the gate's own verdict is: the run's confirmation is the read of
// the two marks there too, so a pipe with its input closed converges a managed
// project's ordinary steps instead of leaving each of them with a confirmation
// no person can give (check 292, the owner's, 2026-11-26). It is not a way past
// the marks: the gate's read and every step's own Removes are asked exactly as
// they are at the terminal, and a project that is not managed, a mark that did
// not answer, --ask, --json and --non-interactive keep the answer they had.
func (r *initRun) runCovers() (bool, error) {
	rv := r.review
	if rv == nil || r.o.planOnly || agentMarker(os.Getenv, r.stdinTerminal()) != "" {
		return false, nil
	}
	if !initflow.CanConfirmRun(r.conditions()) && !(r.gateStandsIn() && initflow.NobodyIsAtTheSession(r.conditions())) {
		return false, nil
	}
	switch rv.state {
	case reviewTaken:
		return true, nil
	case reviewNotOwned:
		return false, nil
	case reviewDeclined:
		return false, r.declinedRun()
	}
	ctx := r.ctx()
	if r.gateStandsIn() {
		rv.state = reviewTaken
		rv.screen(ctx, "")
		return true, nil
	}
	why, owned := rv.owner(ctx)
	if !owned {
		rv.state = reviewNotOwned
		// A setup over a project this run did not create and nothing marks yet —
		// the rerun that resumes a pause at billing — shows no review at all,
		// and the person is still owed who else gets access beside them.
		r.sayAccess()
		return false, nil
	}
	rv.screen(ctx, why)
	ok, err := r.confirmNow("apply all of the steps above to GCP project " + r.gcpProject + "?")
	if err != nil {
		return false, err
	}
	if !ok {
		rv.state = reviewDeclined
		return false, r.declinedRun()
	}
	rv.state = reviewTaken
	return true, nil
}

// sayAccess prints who else gets access before a step the review does not
// speak for: a project this run does not own, or a plan the review does not
// cover, which may be the run's first and hold the very grant to warn of.
func (r *initRun) sayAccess() {
	if rv := r.review; rv != nil && rv.access != nil && initflow.CanConfirmRun(r.conditions()) {
		rv.access(r.ctx())
	}
}

// declinedRun is the needs-you of a run whose one confirmation was not given:
// nothing is applied, here or in a later stage. The question is asked to the
// person at their own terminal (--ask puts it back), so the line says what
// that answer was and the left says how the run is resumed.
func (r *initRun) declinedRun() error {
	args := []string{r.o.doorName()}
	if r.o.firebase != "" {
		args = append(args, "--firebase-project", quoteWord(r.o.firebaseProject()))
	}
	fmt.Fprintln(r.w, "not confirmed (the review's own question was answered no); nothing was applied")
	return &initflow.NeedsYouError{Left: promptLeft(initflow.Installation, "run the command below: the review's screen is printed again and its steps go ahead, with nothing typed", args...)}
}

// notCovered is why a plan is not covered by the run's one confirmation, ""
// when it is: only a plan that is entirely creates and in-place updates of the
// installation's own resource types, granting only the roles the modules use
// to people the review listed or to Fugaro's own service accounts, is covered
// (tf.Cover). Anything else — a plan that could not be read included — is not
// covered, and since T7 the step is left rather than asked for a name: a plan
// the review did not announce is exactly the plan that may delete, replace or
// remove an IAM grant, and there is nothing left to type, so the caller
// refuses with what is left undone, or the person at the terminal proceeds
// having read the banner (--ask puts the question back). imports are the
// import blocks the root's discovery wrote: an import that is not one of them
// is not covered.
func (r *initRun) notCovered(p *tf.Plan, imports []tf.ImportKey) string {
	return coverSentence(r.coverReasons(p, imports))
}

// coverReasons is why a plan is not covered by the run's one confirmation, in
// the cover's own items — one per change, "<address> (<why>)" (tf.Cover's own
// shape) — and the empty list when it is.
//
// It is the same answer notCovered gives, unwrapped, and the two are asked
// apart on purpose: what a prompt shows is one line about the plan, while the
// gate's refusal is per address (managed.Refusal, and the record's rules are
// those refusals), so a gate handed the sentence carried "the plan is outside
// what the review announced" as if it were the address of the change that
// refused — and a reader asking a verdict which changes were refused could not
// tell a removal from anything else the cover refused.
func (r *initRun) coverReasons(p *tf.Plan, imports []tf.ImportKey) []string {
	if r.review == nil || r.review.cover == nil {
		return nil
	}
	return r.review.cover().NotCovered(p, imports)
}

// coverSentence is the cover's items as the line a prompt shows them in, ""
// when there are none.
func coverSentence(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return "the plan is outside what the review announced (" + strings.Join(items, "; ") + ")"
}

// askOrdinary is ask for an ordinary step: covered by the run's one
// confirmation when it applies, else the step's own. notCovered, when set, is
// why this step is not covered (shown), and the step then goes through the
// run's own confirmation path (ask, and confirmNow behind it), which asks
// nothing of a person who is there.
//
// The owner's own terminal on a managed project types nothing here either, and
// this is the owner's ruling of 2026-11-06: a step of the converge that loses
// no data and takes no secret value is not asked for a confirmation a person
// has to type. It is read after the covered branch, so a step the review
// announced keeps the sentence that says so (GateOrdinary), and only where
// notCovered is "": a plan the review did not announce is exactly the plan that
// may delete, replace or remove an IAM grant, and the ruling's exception is
// about steps that lose nothing — the cover that says which those are is the
// same one the gate judges the step by (stepCover below). Such a step reads the
// note below and then takes the confirmation every other step of the run takes
// (T7: the name it used to ask for is gone; --ask puts the question back).
//
// A coding agent's session on a managed project is this case too: the gate
// stands in for the confirmation exactly as it does at the owner's terminal and
// in a session nobody is at, so the step is the run's own and the sentence
// under it is the one written for that session (CLAUDE.md, D3425 — an agent's
// update reaches every stage). What the gate never stands in for keeps the
// refusal a marked session has always read: a plan the review did not announce
// (notCovered — a delete, a replace, an IAM grant), and every step of a project
// whose read did not answer. Both are refused before anything is printed: the
// note below is written for a person who is deciding, and nobody is deciding
// here.
func (r *initRun) askOrdinary(what, notCovered string) (bool, error) {
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
		if notCovered != "" || !r.gateStandsIn() {
			return false, &initflow.AgentError{Marker: m}
		}
		r.willDo(what)
		fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.AgentProceeded(m))
		return true, nil
	}
	if notCovered == "" {
		covered, err := r.runCovers()
		if err != nil {
			return false, err
		}
		if covered {
			r.willDo(what)
			if r.gateStandsIn() {
				fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.GateOrdinary())
			} else {
				// The covered step's own note for the run whose confirmation is
				// a person's answer: it is what they read as the step goes, and
				// only the gate's sentence above it is the run's account.
				fmt.Fprintln(r.stageDetail(), "  covered by the run confirmation (the review's own question, at this run's terminal)")
			}
			return true, nil
		}
		if r.gateStandsIn() && initflow.PersonAtTheTerminal(r.conditions()) {
			r.willDo(what)
			fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.OwnerProceeded())
			return true, nil
		}
	}
	if notCovered != "" {
		r.sayAccess()
	}
	if notCovered != "" && r.review != nil && r.review.state == reviewTaken {
		tail := ", and where nobody is at the terminal the run leaves it to you"
		if r.updateNobodyAt() {
			tail = ""
		}
		fmt.Fprintf(r.w, "note: this step is not covered by the run confirmation: %s; it is shown and then applied%s\n", notCovered, tail)
	}
	return r.ask(what)
}

// confirmOrdinary is confirm for an ordinary step (see askOrdinary).
func (r *initRun) confirmOrdinary(what, undone, notCovered string) error {
	ok, err := r.askOrdinary(what, notCovered)
	if err != nil {
		return err
	}
	if !ok {
		return r.notConfirmed(undone)
	}
	return nil
}

// confirmPlanned is confirmOrdinary for a step that is about to apply a plan:
// a plan that grants a role to a member only the grants node holds names that
// grant in its own banner before the confirmation (grantsNotAnnounced).
//
// It is the other half of the rule this file's announced and update_access.go's
// heldAccess hold: the member is off the review screen, so the cover refuses
// the plan and a managed project's gate only warns of it — and the operator
// at an ordinary terminal is asked, in the sentence naming the member, rather
// than stopped with a plan no cover admits and no flag to pass. --yes answers it
// as it answers any step: the owner's ruling under T7 dropped the rule that this
// grant alone refused the flag, since nothing is typed to tell the two apart.
func (r *initRun) confirmPlanned(what, undone string, p *tf.Plan, notCovered string) error {
	// Outputs it could not read leave no way to tell a grant the review
	// announced from one only the node holds, so nobody at the terminal, not
	// even --yes, is asked: the grant waits for a terminal.
	if r.accessHeldUnreadable && r.updateNobodyAt() {
		if grants := r.grantsUnshown(p); len(grants) > 0 {
			return userErr("no terminal: %s would grant %s, which the review did not announce; run fugaro update at the terminal", what, strings.Join(grants, ", "))
		}
	}
	if grants := r.grantsNotAnnounced(p); len(grants) > 0 {
		r.sayAccess()
		ok, err := r.askPlanned(what, grants)
		if err != nil {
			return err
		}
		if !ok && r.updateNobodyAt() {
			return userErr("no terminal: %s would grant %s, which the review did not announce; run fugaro update at the terminal", what, strings.Join(grants, ", "))
		}
		if !ok {
			return r.notConfirmed(undone)
		}
		return nil
	}
	return r.confirmOrdinary(what, undone, notCovered)
}

// grantsNotAnnounced is the members this plan grants a role to that the review
// screen did not announce: the `user:` members of its `*_iam_member` creates
// that the installation's own outputs do not hold at the role this run's own
// lists place them at (initRun.accessHeld) — a member the node gained, and one
// it raised, whose roles the screen does not list either. Each member's grant is
// one resource, so a member the node gained is a create.
//
// It is empty for a run that could not read those outputs, which is the answer
// announced gives to the same question, and for a plan that grants no member at
// all — a nil plan included, so a caller that has none keeps the step it had.
func (r *initRun) grantsNotAnnounced(p *tf.Plan) []string {
	if !r.accessHeldRead {
		return nil
	}
	return r.userGrants(p, r.accessHeld)
}

// grantsUnshown is the members a plan grants a role to that a run which could
// not read the installation's outputs cannot show announced: the ones its own
// flags do not place at the role the plan grants (heldUnreadable).
func (r *initRun) grantsUnshown(p *tf.Plan) []string {
	return r.userGrants(p, r.accessHeld)
}

// userGrants is the `user:` members of the plan's `*_iam_member` creates that
// held does not list.
func (r *initRun) userGrants(p *tf.Plan, held []string) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		if !strings.HasSuffix(rc.Type, "_iam_member") || !slices.Contains(rc.Change.Actions, "create") {
			continue
		}
		m, _ := rc.Change.After["member"].(string)
		if isUserMember(m) && !slices.Contains(held, m) && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return sortedMembers(out)
}

// askPlanned is the question a grant to a member the review did not announce
// asks: the banner naming the members, and then the confirmation every other
// step of the run takes (confirmNow, T7): --ask's own y/N, --yes, or a person at
// a real terminal being the answer, with nothing typed. The grant is named in
// the banner rather than asked for apart, so a person reads whom it is for
// before they confirm. A coding agent's session confirms nothing (the marker
// first, as askOrdinary asks it), and a run with no terminal and no --yes is
// asked nothing and confirms nothing.
func (r *initRun) askPlanned(what string, grants []string) (bool, error) {
	shown := make([]string, 0, len(grants))
	for _, m := range grants {
		shown = append(shown, pluginwire.Printable(m))
	}
	var ok bool
	err := r.asking(func() error {
		if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
			return &initflow.AgentError{Marker: m}
		}
		fmt.Fprintf(r.w, "⚠ CONFIRM (project %s, GCP project %s): %s, granting %s, which the review did not announce\n",
			r.projectName, r.gcpProject, what, strings.Join(shown, ", "))
		var err error
		ok, err = r.confirmNow(what + "?")
		return err
	})
	return ok, err
}

// owner says why the project is Fugaro's own, or not: created by this run, or
// its runs bucket (which must have the default name, so a custom or squatted
// bucket never counts) belongs to this project (its own project number) and
// carries the mark naming this project. Read-only; any failure is "not owned".
func (e *initEngine) owner(ctx context.Context) (string, bool) {
	r := e.r
	if r.res.Created != "" && r.res.Created == r.gcpProject {
		return "created by this run", true
	}
	if e.spec.RunsBucket != "fugaro-runs-"+r.gcpProject {
		return "", false
	}
	c := e.c
	if c == nil {
		var err error
		if c, err = newInitClients(ctx, e.lc); err != nil {
			return "", false
		}
	}
	num, err := infra.ProjectNumber(ctx, c, r.gcpProject)
	if err != nil {
		return "", false
	}
	m, err := infra.ReadProjectMarker(ctx, c, e.spec.RunsBucket, num)
	if err != nil || m == nil || m.Name != r.projectName || m.GCPProject != r.gcpProject {
		return "", false
	}
	return "its runs bucket, which is this project's, carries Fugaro's mark for project " + pluginwire.Printable(m.Name), true
}

// access is one list of IAM members the review prints, and where it came from.
type access struct {
	what    string
	members []string
	source  string
	note    string
}

// budgetAdminsGetAccess reports whether this run's applies grant the GCP
// project's owners and editors, who are users or groups, the role that writes
// the budget config over IAM (modules/firebase/iam.tf, D6): the installation
// has a budget backend, or this run is about to build one.
//
// budgetBackendOn answers the first half and is one door early for the second.
// On `fugaro setup` with no --firebase-project the config records no database
// until the Firebase stage creates or adopts one, so budgetBackendOn still
// answers false while the review is printed — and the very next applies are the
// Firebase root's, which grant those admins roles/firebasedatabase.admin. The
// review reads the preview for the answer, where the Firebase stage is one of
// the run's own steps; a run whose stage is skipped at the check (F34, F4/R2 —
// the database is already this machine's, or nothing answers the confirmation a
// creation needs) names nobody, exactly as before.
func (e *initEngine) budgetAdminsGetAccess() bool {
	return e.budgetBackendOn() || e.previewState(initflow.Firebase) == initflow.Todo
}

// accessLists are the effective launchers, operators, budget admins and
// viewers, and the alert email, each with its source (a flag, the local
// config, or the default for a new config). The launchers can mint run tokens
// and launch runs, and the operators onboard repositories: they are the only
// people the run's one confirmation lets a plan grant roles to.
func (e *initEngine) accessLists(ctx context.Context) []access {
	o := e.r.o
	src := func(changed bool) string {
		switch {
		case changed && e.defaulted != "":
			return "default: you"
		case changed:
			return "from a flag"
		case e.accessRoster != nil && e.accessInstalled == nil:
			return "from the roster, and this machine's groups"
		case e.accessRoster != nil, e.r.rosterUnread && e.accessInstalled != nil:
			return "from the installation"
		}
		return "from the local config"
	}
	out := []access{
		{what: "operators", members: e.announced(e.spec.Launchers), source: src(o.operatorsChanged), note: "start runs; also mint run tokens when --firebase-project's token signer is applied"},
		{what: "admins", members: e.announced(e.spec.Operators), source: src(o.adminsChanged), note: "onboard repositories and submit builds"},
	}
	// F29: the budget admins' review follows the budget backend's presence, not
	// the flag that used to be the only way to build one: a plain update of an
	// installation whose database this run created or adopted shows them — and
	// so does a setup that is about to build the backend this run
	// (budgetAdminsGetAccess).
	if e.budgetAdminsGetAccess() {
		bs := "from the local config"
		if o.budgetAdminsChanged {
			bs = "from a flag"
		}
		out = append(out, access{what: "budget admins", members: e.r.budgetAdmins(e.lc), source: bs, note: "plus the GCP project's owners and editors who are users or groups, read now"})
		for _, a := range e.projectAdmins(ctx) {
			out[len(out)-1].members = append(out[len(out)-1].members, a)
		}
		out = append(out, access{what: "budget viewers", members: e.announced(slices.Concat(e.spec.Launchers, e.spec.Operators)), source: "the operators and admins"})
	}
	return out
}

// screenAccess is whether this run keeps the review in the log and leaves who
// gets access beside the person on the screen (reviewScreen's own quiet).
//
// It is the setup door alone, with its reporter open, over a project the gate
// does not stand in for and no --plan-only. It is asked here rather than
// written twice because it is the one condition two callers share: the review
// screen, and the not-owned path of runCovers, which shows no review at all and
// still owes the person these lines (accessOnScreen).
func (e *initEngine) screenAccess() bool {
	r, o := e.r, e.r.o
	return !r.gateStandsIn() && !o.planOnly && o.door == setupDoor.name && r.quietScreen()
}

// accessOnScreen prints who else gets access beside the person, and the warning
// each member that is a whole domain or the internet earns, on the screen: the
// review is the log's, and these lines are not.
//
// reviewScreen prints them where it prints its review, and sayAccess where
// there is no review to print them with, so a run may ask more than once: each
// line is printed the first time only. Nothing is printed where the person reads the whole review on the screen
// anyway (screenAccess).
func (e *initEngine) accessOnScreen(ctx context.Context) {
	if !e.screenAccess() {
		return
	}
	var b strings.Builder
	e.accessLines(ctx, &b)
	e.accessWarnings(ctx, &b)
	for line := range strings.Lines(b.String()) {
		if !e.accessSaid[line] {
			if e.accessSaid == nil {
				e.accessSaid = map[string]bool{}
			}
			e.accessSaid[line] = true
			fmt.Fprint(e.r.screen(), line)
		}
	}
}

// accessLines prints who else gets access beside the person: the members of the
// effective lists that this run did not default, one line each (the budget
// viewers are the operators and admins again).
func (e *initEngine) accessLines(ctx context.Context, w io.Writer) {
	for _, a := range e.accessLists(ctx) {
		if a.what == "budget viewers" {
			continue // the operators and admins again
		}
		var others []string
		for _, m := range a.members {
			if m != e.defaulted {
				others = append(others, pluginwire.Printable(m))
			}
		}
		if len(others) > 0 {
			fmt.Fprintf(w, "access as %s: %s\n", a.what, strings.Join(others, ", "))
		}
	}
}

// accessWarnings prints the warning each member that is a whole domain or the
// internet earns: a plan granting it is outside the run's one confirmation.
func (e *initEngine) accessWarnings(ctx context.Context, w io.Writer) {
	for _, a := range e.accessLists(ctx) {
		for _, m := range a.members {
			if strings.HasPrefix(m, "domain:") || m == "allUsers" || m == "allAuthenticatedUsers" {
				fmt.Fprintf(w, "WARNING: %s lists %s, which is everyone in a domain or on the internet: a plan granting it is NOT covered by the run confirmation, and is shown and then applied; where nobody is at the terminal the run leaves it to you.\n", a.what, pluginwire.Printable(m))
			}
		}
	}
}

// announced is one of the run's two lists as the review screen announces it:
// the members the installation's own outputs hold AT THE ROLE THE LIST PLACES
// THEM AT and the ones this run named itself, without the members only the
// grants node holds (update_access.go's heldAccess).
//
// The role is half of it, and the other half is that this cover cannot say one:
// a member the node raised from operator to admin is in the outputs' operator
// list and in the run's admin list, so announcing them under the list they came
// from would name a person whose plan grants them the ADMIN's roles — a member
// is announced where the outputs and the list agree on their role, which for a
// member the node raised is nowhere: the list they came from holds them at the
// lower role, and the raised role is the one the plan grants.
//
// Such a member is a grant nobody at this terminal made, and the screen's own
// sentence is that a plan granting anyone it did not list is not covered: the
// step names the grant in its banner and applies it on the confirmation every
// step takes, and a managed project's gate only warns of it (askOrdinary,
// confirmPlanned). Listing them would take that line back: the
// screen would show the member under the local config's name, the cover would
// accept the plan that grants them, and one `--yes` passed for something else
// would be the whole of the agreement. Excluding them is what makes the gate
// refuse that plan too — the gate judges the plan by the very cover this builds
// (stepCover) — and the roles step has already said, in its own words, which
// members they are.
//
// A run that could not read the outputs filters nothing: what the node holds is
// then all this run knows of the installation (accessAddsUnknown).
func (e *initEngine) announced(members []string) []string {
	if !e.r.accessHeldRead {
		return members
	}
	return slices.DeleteFunc(slices.Clone(members), func(m string) bool {
		return isUserMember(m) && !slices.Contains(e.r.accessHeld, m)
	})
}

// projectAdmins are the GCP project's owners and editors who are users or
// groups, which the Firebase root makes budget admins; read once, read-only,
// and empty when it cannot be read (then a plan granting them is not covered).
func (e *initEngine) projectAdmins(ctx context.Context) []string {
	if e.adminsRead || !e.budgetAdminsGetAccess() {
		return e.admins
	}
	e.adminsRead = true
	c := e.c
	if c == nil {
		var err error
		if c, err = newInitClients(ctx, e.lc); err != nil {
			return nil
		}
	}
	e.admins, _, _, _ = infra.ProjectAdmins(ctx, c, e.r.gcpProject)
	return e.admins
}

// billingAccount is the billing account this run's budget block is on, with
// where it came from in the words the review screen shows: --billing-account
// where the run was given one, and the account the carry took out of the
// installation's own state where it was not (initRun.budgetAccount, R7 of
// docs/managed-flag-ergonomics/reconciliation.md). Both the cover and the
// screen read it here, so the account a plan's budget resource is admitted on
// is exactly the one the screen showed.
func (e *initEngine) billingAccount() (account, source string) {
	if b := e.r.o.billingAccount; b != "" {
		return b, "from --billing-account; the only account a budget may name"
	}
	if b := e.r.budgetAccount; b != "" {
		return b, "from the installation's state, which records the account its alert was created with"
	}
	return "", ""
}

// cover is what the run's one confirmation may cover: grants to the listed
// members and to Fugaro's own service accounts of the installation's project
// and the Firebase project.
func (e *initEngine) cover() tf.Cover {
	c := tf.Cover{Projects: []string{e.r.gcpProject}, Region: e.lc.Region, Buckets: []string{e.spec.RunsBucket},
		Ghcr: infra.GhcrRegistry, Owner: baseOwner(e.lc)}
	if host, err := infra.RegistryHost(e.lc); err == nil {
		c.Registry, _, _ = strings.Cut(host, "/")
	}
	// The account the plan's budget resource may name, read off the RUN and not
	// off the flags alone: a carried block's account names no flag, so a cover
	// built from --billing-account alone would refuse the create or update of
	// the alert the run itself carried the account for (billingAccount, R7 of
	// docs/managed-flag-ergonomics/reconciliation.md).
	if b, _ := e.billingAccount(); b != "" {
		c.Billing = []string{b}
	}
	// The module grants the operators the state bucket too. Only a first run
	// announces it here; an update still shows it as a step of its own.
	if e.firstRun() {
		c.StateBucket, c.StateMembers = e.spec.StateBucket, e.announced(e.spec.Operators)
	}
	// The licence renewal job's container: the one grant the cover reads a
	// target for (tf.Cover.LicenceRenewalSecret, licenceSecretGrant). It is read
	// off the RUN, where installRoot's licenceJob records the block the plan at
	// hand is written from, and not off e.spec.Licence: that completion happens
	// on installRoot's COPY of the spec (it takes the spec by value), so the
	// engine's own spec still carries what internal/infra's door filled in —
	// which says nothing about whether this installation deploys the licence
	// job, the question licenceJob answers and the plan under review follows.
	// Nil is the installation that deploys no licence job, and then every
	// binding to this account is one the plan's own module never wrote.
	if e.r.licence != nil {
		c.LicenceRenewalSecret = e.r.licence.RenewalSecret
	}
	if fp := e.r.o.firebase; fp != "" && fp != e.r.gcpProject {
		if ok, _ := e.firebaseVerified(e.r.ctx()); ok {
			c.Projects = append(c.Projects, fp)
		}
	}
	for _, a := range e.accessLists(e.r.ctx()) {
		c.Listed = append(c.Listed, a.members...)
	}
	return c
}

// todo is the preview's stages the run's one confirmation covers that have
// something to do, in order.
func (e *initEngine) todo() map[string]bool {
	out := map[string]bool{}
	for _, s := range e.previewed {
		if s.State == initflow.Todo && initflow.RunCovers(s.Name) {
			out[s.Name] = true
		}
	}
	return out
}

func (e *initEngine) previewState(name string) initflow.State {
	for _, s := range e.previewed {
		if s.Name == name {
			return s.State
		}
	}
	return ""
}

// previewDetail is what the preview's read of a stage found, in the stage's own
// words. The review screen prints it for the one step whose own account changes
// what the operator is agreeing to: the rules deploy can lock every phone
// account out, and the sentence saying so is the stage's detail
// (init_rules_stage.go's rulesStageState).
func (e *initEngine) previewDetail(name string) string {
	for _, s := range e.previewed {
		if s.Name == name {
			return s.Detail
		}
	}
	return ""
}

// reviewScreen prints the one review for what is left of the run: a line for
// each ordinary stage with something to do, the IAM changes it knows of, and
// what still asks separately.
//
// In a managed project the same screen is printed and its header says the
// other true thing (why is "" there): the steps are this project's, the gate
// judges their documents, and nothing is typed. The list at the end is the
// list of what the gate does NOT stand in for, which is shorter there than
// here — a step whose document the gate reads is not an ask, and neither is a
// step this project's owner asked not to be prompted for.
func (e *initEngine) reviewScreen(ctx context.Context, why string) {
	r, o := e.r, e.r.o
	w := r.w
	todo := e.todo()
	managed := r.gateStandsIn()
	quiet := e.screenAccess()
	if quiet {
		// The review is the log's; who gets access beside the person is not.
		e.accessOnScreen(ctx)
	}
	if (managed && !o.planOnly) || quiet {
		// Under the gate nobody is asked anything, so this screen is the run's
		// own account of what it does and not a thing a person has to read
		// before answering: it goes where the rest of the account does, and -v
		// brings it back. A project whose gate does not stand in keeps it on
		// screen, because there it IS what the confirmation below is about.
		w = r.stageDetail()
	}
	if managed {
		fmt.Fprintf(w, "\nReview: project %s (GCP %s) is a managed project, so its steps take no confirmation: the deterministic gate judges each document before it writes.\n",
			pluginwire.Printable(r.projectName), pluginwire.Printable(r.gcpProject))
	} else {
		fmt.Fprintf(w, "\nReview: project %s (GCP %s) is Fugaro's own (%s), so its ordinary steps share ONE confirmation.\n",
			pluginwire.Printable(r.projectName), pluginwire.Printable(r.gcpProject), why)
	}
	fmt.Fprintln(w, "Will do, each step printing its own exact plan first:")
	if todo[initflow.Installation] {
		fmt.Fprintln(w, "  installation:   Terraform apply of the installation root (planned when applied)")
	}
	if todo[initflow.Firebase] {
		_, fpWhy := e.firebaseVerified(ctx)
		fp := cmp.Or(o.firebaseProject(), r.gcpProject)
		fmt.Fprintf(w, "  firebase:       Terraform applies of the installation root (GCP project %s) and of the Firebase root in %s, then the budget database's marks and rules and Identity Platform (planned when applied)\n", pluginwire.Printable(r.gcpProject), pluginwire.Printable(fp))
		fmt.Fprintf(w, "                  the Firebase project %s: %s\n", pluginwire.Printable(fp), fpWhy)
	}
	if todo[initflow.Images] {
		fmt.Fprintln(w, "  "+e.images.reviewLine(ctx))
		fmt.Fprintln(w, "                  "+e.images.sourceLine(ctx))
	}
	if len(e.lc.BaseImages) > 0 {
		kinds := slices.Sorted(maps.Keys(e.lc.BaseImages))
		prefix := e.cover().Registry + "/" + r.gcpProject + "/"
		for _, k := range kinds {
			ref := e.lc.BaseImages[k]
			note := ""
			if !strings.HasPrefix(ref, prefix) {
				note = " (OUTSIDE this project's registry " + pluginwire.Printable(prefix) + ": a job built on it is not covered)"
			}
			fmt.Fprintf(w, "  base image %s: %s%s\n", pluginwire.Printable(k), pluginwire.Printable(ref), note)
		}
	}
	if todo[initflow.Installation2] {
		fmt.Fprintln(w, "  installation-2: Terraform apply of the installation root again where the first apply could not carry the history job or the base image this run pins (planned when applied)")
	}
	if todo[initflow.Repository] {
		repo := "the checkout's repository"
		if e.repo != nil && e.repo.tg != nil {
			repo = pluginwire.Printable(e.repo.tg.repo)
		}
		fmt.Fprintf(w, "  repository:     Terraform apply onboarding %s (planned when applied)\n", repo)
	}
	if todo[initflow.Rules] {
		fmt.Fprintln(w, "  rules:          deploys this Fugaro's security rules into the Firebase project's database and records which generation is deployed")
		if d := e.previewDetail(initflow.Rules); d != "" {
			fmt.Fprintln(w, "                  "+d)
		}
	}
	if todo[initflow.CredentialsService] {
		fmt.Fprintln(w, "  credentials-service: Terraform apply of the installation root again, moving the credentials service onto this release's image after the policy migration — the service reads the published node on every call and refuses a node its own binary does not understand (planned when applied)")
	}
	fmt.Fprintln(w, "Fixed, announced and free, so they need no plan: the Terraform state bucket (cents a month) and the Cloud Resource Manager API when missing, the local config (its diff is shown first).")
	fmt.Fprintf(w, "IAM changes announced: removes project Viewers' read access to the runs bucket gs://%s and the state bucket gs://%s when they have it.\n", e.spec.RunsBucket, e.spec.StateBucket)
	fmt.Fprintln(w, "Who gets access (the effective lists; a plan that grants anyone else is shown and then applied, and where nobody is at the terminal the run leaves it to you):")
	for _, a := range e.accessLists(ctx) {
		list := "nobody"
		if len(a.members) > 0 {
			ps := make([]string, len(a.members))
			for i, m := range a.members {
				ps[i] = pluginwire.Printable(m)
			}
			list = strings.Join(ps, ", ")
		}
		line := fmt.Sprintf("  %-15s %s (%s)", a.what+":", list, a.source)
		if a.note != "" {
			line += "; " + a.note
		}
		fmt.Fprintln(w, line)
	}
	if !quiet {
		e.accessWarnings(ctx, w)
	}
	alert, asrc := e.alertEmail()
	fmt.Fprintf(w, "  %-15s %s (%s)\n", "alert email:", pluginwire.Printable(alert), asrc)
	if b, src := e.billingAccount(); b != "" {
		fmt.Fprintf(w, "  %-15s %s (%s)\n", "billing account:", pluginwire.Printable(b), src)
	}
	// The project's rigor mode, resolved the one way (task W of
	// docs/rigor-command/implementation-plan.md; D900): what every run of this
	// project gets where nothing narrower sets one — the repository's own
	// fugaro.yaml, an area rule, the run's --mode — and the layer that set it.
	// The word beside the mode is what tells a project that answered the
	// wizard's question (`pro (project)`) from one that has not (`pro
	// (default)`): the built-in default is reported as the built-in default
	// rather than as a choice somebody made, and it is the one reading this
	// summary owes a converge, which asks nothing and rewrites nothing.
	if res, ok := e.projectRigor(); ok {
		fmt.Fprintf(w, "  %-15s %s (%s)\n", "rigor mode:", pluginwire.Printable(string(res.Level)), pluginwire.Printable(string(res.From)))
	}
	fmt.Fprintln(w, "Every Terraform plan is shown as it runs. It is covered only if it consists of creates and in-place updates of the installation's own resource kinds, its attributes are the modules' (images in this project's registry, jobs of this project called by Fugaro's accounts, logs to this project, private buckets, this project's names), and it grants only the modules' roles to the members above or to Fugaro's own service accounts. Anything else (a destroy or replace, a binding or policy, a key, another project, an unlisted member) is shown and then applied, and where nobody is at the terminal the run leaves it to you.")
	if managed {
		fmt.Fprintln(w, "What the gate does not stand in for, and still asks separately (the gate judges a document, and these are not documents):")
	} else {
		fmt.Fprintln(w, "Still asks separately, never covered by this confirmation:")
	}
	var sep []string
	if len(o.replaceImages) > 0 {
		sep = append(sep, "replacing a tag in your registry (--replace-image)")
	}
	if todo[initflow.Repository] {
		sep = append(sep, "each first Cloud Build of an image (billable)")
		if e.repo != nil && e.repo.tg != nil {
			if a, err := e.authState(e.repo.tg.origin); err == nil && a != authOK {
				sep = append(sep, "onboarding "+pluginwire.Printable(e.repo.tg.repo)+", which is not one of the project's yet (type owner/name)")
			}
		}
	}
	if e.previewState(initflow.Secrets) == initflow.Todo {
		sep = append(sep, "the secrets (hidden prompts)")
	}
	if !managed {
		if e.previewState(initflow.Plugin) == initflow.Todo {
			sep = append(sep, "the plugin wiring (its own y/N)")
		}
		if e.previewState(initflow.Checkout) == initflow.Todo {
			sep = append(sep, "the checkout's own steps, run by fugaro update as they are here: the plugin pin and the plugin wiring ask nothing of their own (the pin prints its diff, and is reviewed with git diff after), while the image refresh asks at each step of its own that changes something — the base image it pins by digest, the daily image check job's config, and the billable build of the checkout's job images, one confirmation per build — confirmed by the person at the terminal it runs at")
		}
		if e.previewState(initflow.Policy) == initflow.Todo {
			sep = append(sep, "migrating the published policy node in place (the project's name is asked for a widening in it)")
		}
		if e.previewState(initflow.Workspace) == initflow.Todo {
			sep = append(sep, "publishing the workspace record (its own y/N, and the project's name typed for the group's first record and whenever it admits more to the group than the published one does)")
		}
	} else {
		// The plugin wiring is not in this list: its y/N is one of the
		// prompts a managed project does not ask (init_plugin_stage.go).
		if e.previewState(initflow.Checkout) == initflow.Todo {
			sep = append(sep, "the checkout's image refresh, which asks nothing here either: the base image it pins by digest, the daily image check job's config and the checkout: clone workflow's job move are answered by the gate's own read of the marks (each still prints its diff), and each billable build of the checkout's job images goes through the gate's own per-build verdict, with the build's estimated cost reserved against the project's budget before Cloud Build is asked for it (D1543), instead of a confirmation of its own")
		}
		if e.previewState(initflow.Policy) == initflow.Todo {
			sep = append(sep, "migrating the published policy node in place when the migration loosens a ceiling, which takes the project's name: money or permanence, and no plan gate admits one (D1026)")
		}
		if e.previewState(initflow.Workspace) == initflow.Todo {
			sep = append(sep, "publishing the workspace record when it admits the group's first one or more than the published record does, which takes the project's name: the first record, a member, a repository, or a record that drops the ceiling the published one states, is money or permanence, and no plan gate admits one (D1026)")
		}
	}
	if len(sep) == 0 {
		sep = append(sep, "nothing else is waiting in this run")
	}
	for _, s := range sep {
		fmt.Fprintln(w, "  - "+s)
	}
}

// planOnlyReview shows what an applying run would ask once, for a project
// that is, or by --create-project would be, Fugaro's own. It applies nothing
// and never takes --yes or the confirmation.
func (e *initEngine) planOnlyReview(ctx context.Context, stages []initflow.StageResult) {
	e.previewed = stages
	why, owned := e.owner(ctx)
	if !owned && e.r.o.createProject && e.previewState(initflow.Project) == initflow.Todo {
		why, owned = "created by the run", true
	}
	if !owned || len(e.todo()) == 0 {
		return
	}
	e.reviewScreen(ctx, why)
	// The closing line is written to be true of both kinds of project, and it
	// is why --plan-only reads no mark (gateRun: a run that cannot act on the
	// answer pays for none): a managed project asks nothing at all, and this
	// is the screen that explains the run either way.
	fmt.Fprint(e.r.w, "A run without --plan-only asks once at a terminal, with nothing typed: the person reading this screen is the whole of the answer — and in a managed project it asks nothing at all, because the deterministic gate judges each document as it writes. --plan-only never takes it.\n")
}

// projectRigor is the mode every run of this project resolves to where nothing
// narrower sets one, with the layer that set it: the run's own answer to the
// wizard's question when it has one (the mode this very run writes into the
// project layer), else the project layer as this machine holds it, and else the
// built-in default. rigor's one resolver answers it (D24), so the line cannot
// disagree with what a run of the project actually gets.
//
// The layer is read from this machine's own file and not from the published
// object: this block is the summary printed before the run's first apply, and a
// cloud read for one line would make every converge — and every test of one —
// depend on the runs bucket answering. What the file says is what the owner
// edits and what this run publishes, and the Layer stage later in the same
// converge is what seeds the file from the published object where it is not
// there yet; a file that is absent or does not read is the built-in default
// rather than a guess, which is the one thing this line may never be.
func (e *initEngine) projectRigor() (rigor.Resolved, bool) {
	cfg := rigor.Config{}
	switch {
	case e.r != nil && e.r.o.rigor != "":
		cfg.Project = rigor.Rigor(e.r.o.rigor)
	case e.lc != nil && e.lc.Name != "":
		path, err := localcfg.ReposFile(os.Getenv, e.lc.Name)
		if err != nil {
			return rigor.Resolved{}, false
		}
		data, err := readReposFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return rigor.Resolved{}, false
		default:
			l, problems := projectLayerProblems(data, e.lc)
			if len(problems) > 0 {
				// A layer that does not read resolves against nothing rather
				// than against the half of it that parsed: the stage that
				// publishes it is where that is reported with its fix.
				return rigor.Resolved{}, false
			}
			cfg.Project, cfg.ProjectAreas = l.Defaults.Rigor.Default, l.Defaults.Rigor.Areas
		}
	}
	return rigor.Resolve(cfg, rigor.Request{}), true
}

// alertEmail is the alert email in effect and where it comes from.
func (e *initEngine) alertEmail() (string, string) {
	switch o := e.r.o; {
	case o.alertEmail != "":
		return o.alertEmail, "from a flag"
	case e.lc.Terraform.AlertEmail != "":
		return e.lc.Terraform.AlertEmail, "from the local config"
	}
	return "none", "not set"
}

// firebaseVerified says whether the Firebase project is Fugaro's, and how
// that was found: the installation's own project, or another one whose own
// runs bucket carries this project's mark (the same check as the installation
// project's). A Firebase project that is neither is covered by nothing: its
// root and its database writes take their own typed names.
func (e *initEngine) firebaseVerified(ctx context.Context) (bool, string) {
	r := e.r
	// The project this run's Firebase steps write into: the flag's value, or the
	// installation's own project where no flag was given (AB7, R2 — the no-flag
	// stage adopts or creates the database in that project and nowhere else).
	// The two are the same answer here, which is why the second case below is
	// the common one for both doors.
	fp := cmp.Or(r.o.firebase, r.gcpProject)
	switch {
	case fp == "":
		return false, ""
	case fp == r.gcpProject:
		return true, "the installation's own project, verified as above"
	}
	if e.fpChecked == "" {
		e.fpChecked = "no"
		if c := e.c; c != nil || e.lc != nil {
			if c == nil {
				c, _ = newInitClients(ctx, e.lc)
			}
			if c != nil {
				if num, err := infra.ProjectNumber(ctx, c, fp); err == nil {
					if m, err := infra.ReadProjectMarker(ctx, c, "fugaro-runs-"+fp, num); err == nil && m != nil && m.Name == r.projectName && m.GCPProject == fp {
						e.fpChecked = "yes"
					}
				}
			}
		}
	}
	if e.fpChecked == "yes" {
		return true, "verified as Fugaro's (its own runs bucket carries this project's mark)"
	}
	return false, "NOT verified as Fugaro's (another project than " + pluginwire.Printable(r.gcpProject) + ", with no Fugaro mark): its Terraform apply and database writes each ask their own confirmation"
}

// firebaseReason is why a step on the Firebase project is not covered, "" when
// it is (or there is no review).
func (r *initRun) firebaseReason() string {
	if r.review == nil || r.review.firebase == nil {
		return ""
	}
	ok, why := r.review.firebase(r.ctx())
	if ok {
		return ""
	}
	if why == "" {
		// firebaseVerified answers (false, "") for the one case it cannot word:
		// no --firebase-project at all, so there is no project to name. Pasted
		// into "the Firebase project is ", that answered the operator with half
		// a sentence in the run that deploys into the project's own database
		// (the rules stage, without the flag the database step is behind).
		return "no Firebase project was named (--firebase-project), so nothing verified one as this installation's"
	}
	return "the Firebase project is " + why
}

// notCoveredFirebase is notCovered for a plan of the Firebase root, which is
// also not covered when the Firebase project is not verified as Fugaro's.
//
// The two reasons read differently on purpose: the cover's is a sentence about
// the plan and the addresses it names, while an unverified Firebase project is
// the step's own fact about the project the root would write into — "the plan
// is outside what the review announced (the Firebase project is not verified as
// Fugaro's)" says a thing about the cover that is not so. The gate is handed
// coverReasonsFirebase, whose items are that answer unwrapped; what a prompt
// shows is this.
func (r *initRun) notCoveredFirebase(p *tf.Plan, imports []tf.ImportKey) string {
	if why := r.firebaseReason(); why != "" {
		return why
	}
	return r.notCovered(p, imports)
}

// coverReasonsFirebase is coverReasons for that root, and the reason is one
// item rather than a cover item per change: an unverified Firebase project
// refuses the whole plan, which is the step's own fact and not something the
// cover said about any address.
func (r *initRun) coverReasonsFirebase(p *tf.Plan, imports []tf.ImportKey) []string {
	if why := r.firebaseReason(); why != "" {
		return []string{why}
	}
	return r.coverReasons(p, imports)
}

// stepCover is the cover of one step in the shape internal/managed reads
// (managed.Cover), built from the very cover the step's confirmation asks
// (initRun.coverReasons, initRun.coverReasonsFirebase): what the gate judged
// and what a person would have been shown about the same plan are then one
// answer rather than two that happen to agree.
//
// The reasons themselves and not the sentence they are shown in: the gate's
// refusal is per address (managed.Refusal, one rule per change, and the record
// holds those), while notCovered's line is one sentence about the plan for a
// prompt — and a gate handed that sentence has one refusal whose address is the
// sentence's own opening rather than the address of the change that refused.
//
// It lives here because reading the run's review is this file's own rule, held
// by TestRunConfirmationCallSites: the review is the confirmation's, and the
// gate is a caller of the cover the confirmation asks rather than a reader of
// the review behind it.
//
// A nil notCovered refuses every plan, which is managed.Spec's own rule for a
// Cover nobody gave: a step whose review was never built is exactly the case a
// mistake here could turn into "nothing refused it", and the gate's answer for
// it is the refusal.
type stepCover struct {
	notCovered func(*tf.Plan, []tf.ImportKey) []string
	// split is the same answer in the two halves D1545 asks for — integrity,
	// the reasons that still refuse (D1549), and content, the ones the gate
	// records and warns about — taken from the cover notCovered answers whole
	// rather than from a second reading of the review. nil is a cover that has
	// no split, and the gate then reads every reason as integrity: the
	// fail-closed direction, since a reason that might have been content being
	// refused costs a confirmation and never a rule applied unrecorded.
	split func(*tf.Plan, []tf.ImportKey) ([]string, []string)
}

func (c stepCover) NotCovered(p *tf.Plan, imports []tf.ImportKey) []string {
	if c.notCovered == nil {
		return []string{"this step's cover was not available to the gate, and a plan no cover judged is not admitted"}
	}
	return c.notCovered(p, imports)
}

// NotCoveredSplit is managed.Cover's other question (D1545). The two halves
// together are NotCovered's answer, in its order and with its wording, so the
// gate's warnings, its refusals and the record they are written into cannot
// disagree about one change.
func (c stepCover) NotCoveredSplit(p *tf.Plan, imports []tf.ImportKey) (integrity, content []string) {
	if c.split == nil {
		return c.NotCovered(p, imports), nil
	}
	return c.split(p, imports)
}

// coverOf is the cover of one step of this run: the review's own where the run
// has a review, the run's own where the door has no review screen at all
// (initRun.cover), and one that refuses otherwise.
//
// A run whose review was never built has no cover for any root, and the reasons
// are empty in that case because there is no plan to ask about — an answer the
// gate must not read as "nothing to refuse". The door with no review screen is
// the one case that is not a mistake: `fugaro apply` converges the installation
// as it is and never builds a review (a chain asks nothing), so its steps are
// judged by the cover the review would have printed — the run's own, the same
// value the review screen reads — and it is a value the door has, not one it
// lost.
//
// which and the split are taken together, and both off the review's own cover:
// a constructor that took one without the other is how a step's whole answer
// and its halves would come to be about different plans.
func (r *initRun) coverOf(which func(*tf.Plan, []tf.ImportKey) []string) managedmode.Cover {
	if r.review == nil || r.review.cover == nil {
		if r.cover != nil {
			return r.cover()
		}
		return stepCover{}
	}
	return stepCover{notCovered: which, split: r.coverSplit()}
}

// coverOfFirebase is coverOf for the root whose Firebase project may not be
// Fugaro's: the step's own fact is prepended to the cover's reasons exactly as
// coverReasonsFirebase prepends it to the whole answer, and it is an integrity
// reason — a project that is not verified as Fugaro's refuses the plan
// (D1549), which is not something a warning may carry.
func (r *initRun) coverOfFirebase() stepCover {
	if r.review == nil || r.review.cover == nil {
		return stepCover{}
	}
	return stepCover{notCovered: r.coverReasonsFirebase, split: r.coverSplitFirebase()}
}

// coverSplit is the review cover's own two halves, asked of the same value
// coverReasons asks its whole answer of (r.review.cover()), so the halves are
// that answer's own division and not a second opinion about it.
func (r *initRun) coverSplit() func(*tf.Plan, []tf.ImportKey) ([]string, []string) {
	return func(p *tf.Plan, imports []tf.ImportKey) ([]string, []string) {
		return r.review.cover().NotCoveredSplit(p, imports)
	}
}

// coverSplitFirebase is coverSplit for the Firebase root, mirroring
// coverReasonsFirebase's own rule: an unverified Firebase project is one
// reason about the whole plan and the cover is not asked at all, while a
// verified one leaves the cover's own answer, halves and all.
func (r *initRun) coverSplitFirebase() func(*tf.Plan, []tf.ImportKey) ([]string, []string) {
	return func(p *tf.Plan, imports []tf.ImportKey) ([]string, []string) {
		if why := r.firebaseReason(); why != "" {
			return []string{why}, nil
		}
		return r.coverSplit()(p, imports)
	}
}

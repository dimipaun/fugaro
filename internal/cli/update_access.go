package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_access.go is the roles step of the converge (RS3, D1581): the one
// place the installation's two IAM member lists meet the grants node.
//
// Until this release the lists WERE the roles: `terraform.launchers` said who
// may start runs and `terraform.operators` who administers the project, and two
// machines converging one installation could each hold their own idea of it with
// nothing to arbitrate. The node (internal/access, under config/admin/access) is
// that arbiter now, and this step is how an installation gets there:
//
//   - the node is ABSENT and the marker beside it is NOT set (an installation at
//     the previous shape, or a fresh one): the step MIGRATES. It reads the lists
//     the installation itself carries — its Terraform outputs, never the file on
//     this machine, which may be one admin's stale copy — turns each `user:`
//     member into a grant (operators at project scope, admins at project scope)
//     and leaves the node for the installation root to write, conditionally on
//     the ETag it read (F23, and the deferral's reason is below). A copy that
//     disagrees with the installation is said out loud and not obeyed
//     (accessStale): the migration is the one step of `fugaro update` that may
//     not be refused, because the refusal's own way out is the command being
//     refused (the livelock the plan's "refuses on drift" would have been), and
//     the roster written is the installation's either way — a member the stale
//     copy named and the installation does not loses the role in this run's
//     apply, which accessDropped says.
//   - the node is ABSENT and the marker IS set (accesslib.PathMigrated): the
//     installation has migrated and its roster is nobody — the last grant was
//     revoked, which is the one write that leaves no node behind. The step
//     DERIVES from that empty roster and does not migrate: the lists the
//     installation carries still hold the revoked members' IAM bindings, so a
//     migration would write them back and the next fugaro update would undo a
//     revocation its operator made.
//   - the node is PRESENT: the step DERIVES. The two lists are read off the
//     node's project-scope grants, and the spec builders get them, so an
//     installation whose roles the commands changed converges its IAM to what
//     the node says rather than to what a file remembers. A revoked member is
//     gone from the next apply for exactly that reason, and the read the apply
//     itself carries is taken again by that apply (deriveAccessAgain), so a
//     revoke landing between this step and the plan is not undone by a list
//     that read an older node (F29a, TestRevokeIsNotUndoneByAStaleDerive).
//
// The version-1 keys retire with the migration and are never written again:
// they are the file's spelling of the two lists, the file is written at the
// current ConfigVersion after an apply, and the grants node is what the next
// run reads. A member form no grant can hold — `group:`, `domain:`,
// `serviceAccount:` — stays a LEGACY IAM-ONLY member (F25): the CLI cannot match
// a caller's groups, so the node cannot rank it, and the member keeps the IAM
// grant it had by being carried into every derived list.
//
// The one thing the derive cannot do by itself is take a change: a list named on
// the command line would be applied once and reverted by the next converge, so
// the run's own --operator/--admin lands in the node too (foldFlagLists), which
// is the same write `fugaro user`'s own door makes (user.go).
//
// Neither write is made by this step. Both are computed here — the migration's
// node and the folded one, which is what the specs this run builds need —
// and written by the installation root, once the run is past its confirmation
// and about to apply (landSeed, landFlagLists). This step runs before the
// loop's first stage and before the confirmation and the guard, so a write here
// would have landed in a run the user declines — or in a coding agent's
// session, which the loop gives no apply to reach the landing from (the managed
// gate's own admission is the one session that applies, D1016): a run that is
// declined or refused may not have changed the installation's roles on its way
// to applying nothing.

// syncAccess is the run's roles step, called once by the converge before its
// first stage so that every spec this run builds carries the lists the node
// says.
//
// It is best-effort in exactly three states, and all of them are said out loud
// rather than passed over: an installation with no budget backend has nowhere to
// keep a node (the roles stay the local config's), a database this installation
// never adopted is not a database this run writes (the gate the rules stage and
// the policy stage hold, budgetDBUnadopted), and a migration whose write the
// caller's own IAM refuses (only the implicit admins hold the database write,
// F22/D1592) leaves the node absent for a project Owner's next update rather
// than stopping the one command the user runs. The last of the three is the
// landing's own (landSeed), not this step's, because this step computes the
// migration and writes nothing. Everything else is the run's own error: a node
// that cannot be read is not a node that grants nothing.
func (e *initEngine) syncAccess(ctx context.Context) error {
	lc := e.lc
	// The flags' fold is refused on a linked member, before anything at all is
	// read: `fugaro setup --operator/--admin/--budget-admin` and `fugaro update`
	// with them name a whole installation-level list, and on a member whose
	// workspace holds it the workspace's own door is what writes those roles
	// (WU10, R12, D2813, R11). It stands above the no-backend return so that a
	// member without a database of its own — no place for the node these flags
	// fold into — is refused for the same reason and not left with a door the
	// other half of this step cannot open.
	if e.r.o.operatorsChanged || e.r.o.adminsChanged || e.r.o.budgetAdminsChanged {
		if err := installationMemberRefusal(ctx, lc, "folded into this installation's roster", installationMemberDoor("grant")); err != nil {
			return err
		}
	}
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		// No Firebase budget backend, so no Realtime Database and no node: the
		// two lists stay the file's, which is the state every installation
		// before this release is in. It is not silent — the run's result says
		// so once (accessNoBackend) — because an operator who reads the grants
		// with `fugaro user ls` and finds the config's must know why.
		//
		// A first run is neither: its Firebase stage is later in this same run
		// and is what creates or adopts the backend, so "this installation has
		// no budget backend" is said about a state the run is here to end —
		// and the run that goes on to build one would have warned about a
		// database it then created. The fact reaches the result through the
		// Firebase stage's own lines, which are about this run's backend.
		if !e.firstRun() {
			e.r.warn(accessNoBackend)
			e.warnFlagsLeaveOut(ctx)
		}
		return nil
	}
	if err := e.setupCloud(ctx); err != nil {
		return err
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return err
	}
	if why, err := budgetDBUnadoptedErr(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "this run migrates no roles there", selfCommand()+" update"); why != "" {
		// A refusal says whose database it is; any other error is an outage, and
		// the next update may read the roster this one could not.
		e.r.rosterUnread = rosterOutage(err)
		e.r.warn(why)
		if !e.r.rosterUnread {
			e.warnFlagsLeaveOut(ctx)
			return nil
		}
		// An outage changes no roles: this machine's lists may lack someone the
		// roster holds, and the installation's own are the last it applied.
		e.readInstalled(ctx)
		if roles := e.unnamedRoles(); roles != "" && e.accessInstalled != nil {
			e.r.warn(fmt.Sprintf(accessOutage, roles))
		}
		operators, admins := e.previewedLists()
		for _, m := range admins { // as deriveAccess lists a person who is one
			if isUserMember(m) && !slices.Contains(operators, m) {
				operators = append(slices.Clone(operators), m)
			}
		}
		e.warnLeftOut(operators, admins)
		e.spec.Launchers, e.spec.Operators = sortedMembers(operators), sortedMembers(admins)
		e.spec.Viewers = e.installedViewers()
		// The credentials service's roster is read from the config's two lists.
		e.lc.Terraform.Operators, e.lc.Terraform.Admins = slices.Clone(e.spec.Launchers), slices.Clone(e.spec.Operators)
		return nil
	}
	// The client outlives the step: the installation root re-reads the node
	// through it for the lists its own apply carries (F29a, deriveAccessAgain),
	// and a nil client is exactly the "this run has no node" the root checks.
	e.accessDB = db
	e.r.accessDerive = e.deriveAccessAgain
	e.r.landFlags = e.landFlagLists
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return remote(err)
	}
	e.recordedAdmins = projectMembers(node, accesslib.RoleAdmin)
	if !node.Found {
		// The absent node is two states, and the marker tells them apart
		// (accesslib.PathMigrated): an installation whose last grant was revoked
		// holds a roster of nobody, and one whose lists the node has never held
		// holds no roster at all. Only the second is migrated. The first has
		// already been decided, and its own lists cannot decide it again: a
		// revocation takes the grant out of the node and touches no IAM
		// (user.go), so the installation's outputs still hold the revoked member
		// and a migration would write them back into the node — the revocation
		// undone by the next fugaro update, and the gate of RS6c handed a roster
		// its operator had emptied. A marker that cannot be read is the run's own
		// error, as it is at the gate: the state it tells apart is the one where
		// migrating is the answer that cannot be taken back.
		migrated, err := accesslib.Migrated(ctx, db)
		if err != nil {
			return remote(err)
		}
		if !migrated {
			if e.r.o.planOnly {
				// --plan-only applies nothing, and every other writer in the run
				// reads the flag for exactly that reason (gateable, managedStage:
				// the plan the user is shown must not be the one thing that
				// changed the project). The migration is a write, so a preview of an
				// installation at the previous shape leaves the node absent and the
				// two lists the file's — the state the installation is in, which is
				// what a plan is a plan of — and the next update that runs migrates
				// them. That update starts from the installation's own lists, so
				// they are what a named one is compared with.
				e.readForFlags(ctx)
				e.warnLeftOut(e.previewedLists())
				return nil
			}
			if node, err = e.migrateAccess(ctx, node); err != nil {
				return err
			}
			if !node.Found && !e.accessMark {
				// A first run with no person to seed, or outputs that could not be
				// read (accessNoOutputs): there is nothing to derive from, and the
				// two lists stay the file's. Outputs that were read and name nobody
				// the node can rank are not this case: the roster is then nobody,
				// and is derived like any other (accessMark).
				e.warnLeftOut(e.runList(accesslib.RoleOperator), e.runList(accesslib.RoleAdmin))
				return nil
			}
		}
	}
	read := node
	e.accessRoster = &read
	if e.r.o.operatorsChanged || e.r.o.adminsChanged {
		// The fold is made in memory and NOT written here (foldedNode): the
		// node is a cloud write, and this step runs before the run's own
		// confirmation and before the guard that may refuse its plan, so a run
		// the user declines — or one the guard refuses — would have changed
		// the installation's roles already, for a change it then never applies.
		// The write is the installation root's, once the run is past both
		// (landFlagLists); what this step needs the fold for is the SPEC its
		// stages build, and for that the computation is the whole of it.
		if node, err = e.foldedNode(node); err != nil {
			return err
		}
	}
	e.readInstalled(ctx)
	e.deriveAccess(ctx, node)
	e.heldAccess()
	return nil
}

// rosterOutage reports whether err is the budget database out of reach, or
// closed to this caller, and not its answer that it is another installation's.
func rosterOutage(err error) bool {
	var refused *infra.UserError
	return err != nil && (!errors.As(err, &refused) || errors.Is(err, rtdb.ErrPermission))
}

// unnamedRoles is the lists no flag of this run names, "" when both are named.
func (e *initEngine) unnamedRoles() string {
	var roles []string
	if !e.r.o.operatorsChanged {
		roles = append(roles, "operators")
	}
	if !e.r.o.adminsChanged {
		roles = append(roles, "admins")
	}
	return strings.Join(roles, " and ")
}

// warnFlagsLeaveOut is warnLeftOut where the run derives from no roster and
// applies this machine's lists as they are. The outputs are read only for a
// named list, so an ordinary update without a roster pays for no extra read.
func (e *initEngine) warnFlagsLeaveOut(ctx context.Context) {
	e.readForFlags(ctx)
	e.warnLeftOut(e.runList(accesslib.RoleOperator), e.runList(accesslib.RoleAdmin))
}

func (e *initEngine) readForFlags(ctx context.Context) {
	if e.r.o.operatorsChanged || e.r.o.adminsChanged {
		e.readInstalled(ctx)
	}
}

// previewedLists is what the migrating update would leave each role: the flag's
// list, else what the installation holds. Its launchers hold every admin too,
// who is an operator only by a list of this machine that says so.
func (e *initEngine) previewedLists() (operators, admins []string) {
	operators, admins = e.runList(accesslib.RoleOperator), e.runList(accesslib.RoleAdmin)
	if e.accessInstalled == nil {
		return operators, admins
	}
	// A nil list is an output this installation does not have (carriedMembers).
	if !e.r.o.operatorsChanged && e.accessInstalled.Launchers != nil {
		listed := operators
		operators = slices.DeleteFunc(slices.Clone(e.accessInstalled.Launchers), func(m string) bool {
			return slices.Contains(e.accessInstalled.Operators, m) && (isUserMember(m) || !slices.Contains(listed, m))
		})
	}
	if !e.r.o.adminsChanged && e.accessInstalled.Operators != nil {
		admins = e.accessInstalled.Operators
	}
	return operators, admins
}

// readInstalled reads the installation's own outputs, unless the migration has
// or this is a first run, which has none. A run that cannot read them is not a
// run that fails: `fugaro update` is the whole upgrade. It carries this
// machine's own groups, domains and service accounts, and says so.
func (e *initEngine) readInstalled(ctx context.Context) {
	if e.accessInstalled != nil || e.firstRun() {
		return
	}
	outs, err := e.installedOutputs(ctx)
	if err == nil {
		e.accessInstalled = &outs
		return
	}
	cause, _, _ := strings.Cut(err.Error(), "\n")
	msg := fmt.Sprintf(accessUnread, report.Short(safetext.Field(cause)))
	switch {
	case e.r.o.operatorsChanged && e.r.o.adminsChanged:
	case e.r.rosterUnread:
		msg += fmt.Sprintf(accessAllLocal, e.unnamedRoles())
	default:
		msg += accessCarriesLocal
	}
	e.r.warn(msg)
}

func (e *initEngine) installedOutputs(ctx context.Context) (infra.InstallationOutputs, error) {
	if err := e.environment(); err != nil {
		return infra.InstallationOutputs{}, err
	}
	spec, err := infra.Installation(e.lc, infra.InstallOptions{StateBucket: e.r.o.stateBucket})
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	return e.r.installationOutputs(ctx, e.lc, e.bin, spec.StateBucket)
}

// refuseNewAdminsNotPeople refuses --admin with a group, a domain or a service account
// that is no admin of the installation yet (#7671), on `fugaro update` and on a `fugaro
// setup` over an installation that is there. Only the applied state says who is one:
// this machine's config may name anybody, and the grants node holds people alone.
func (e *initEngine) refuseNewAdminsNotPeople(ctx context.Context) error {
	switch door := e.r.o.doorName(); {
	case len(legacyMembers(e.r.o.admins)) == 0, door != updateDoor.name && door != setupDoor.name, door == setupDoor.name && e.firstSetup(ctx):
		return nil
	}
	return e.refuseAddedAdmins(ctx)
}

// refuseAddedAdmins is that refusal where the installation is known to be there.
func (e *initEngine) refuseAddedAdmins(ctx context.Context) error {
	named := legacyMembers(e.r.o.admins)
	if len(named) == 0 {
		return nil
	}
	outs, err := e.installedOutputs(ctx)
	if err == nil && outs.Operators == nil { // an output this installation does not have
		err = nothingAppliedError{errors.New("its outputs list none")}
	}
	if e.r.o.doorName() == setupDoor.name && errors.As(err, new(nothingAppliedError)) {
		return nil
	}
	if err != nil {
		cause, _, _ := strings.Cut(err.Error(), "\n")
		return userErr(accessAdminsUnread, report.Short(safetext.Field(cause)), spelledApart(named))
	}
	added := slices.DeleteFunc(named, func(m string) bool {
		return slices.ContainsFunc(outs.Operators, func(held string) bool { return strings.EqualFold(held, m) })
	})
	if len(added) > 0 {
		return userErr(accessAdminNotAPerson, spelledApart(added))
	}
	return nil
}

// firstSetup is whether this setup creates the installation, or resumes one whose first
// apply never finished: only after that apply is a project marked managed. With no local
// config it is newMachineConfig that finds out, before it writes one.
func (e *initEngine) firstSetup(ctx context.Context) bool {
	if e.old == nil {
		return true
	}
	if g := readUpdateGate(e, e.r); e.lc.SetupPending != "" && g.readErr == nil && !g.managed {
		return true
	}
	if e.c == nil {
		return false
	}
	// A read that fails is reported by the read of the outputs after it.
	there, err := e.r.installationExists(ctx, e.c, e.spec)
	return err == nil && !there
}

// spelledApart lists members as "group eng@example.com": an error's redaction reads
// "group:eng@example.com" as a login and drops all but the domain.
func spelledApart(members []string) string {
	out := make([]string, len(members))
	for i, m := range members {
		out[i] = strings.Replace(m, ":", " ", 1)
	}
	return safetext.FieldListLine(out)
}

// accessAdminNotAPerson is a new admin that is not one person.
const accessAdminNotAPerson = "--admin adds people only, and %s is not an admin yet: name a person, user:<email>"

// accessAdminsUnread is the same flag where nothing says who is an admin already.
const accessAdminsUnread = "the installation's admins are unreadable (%s): rerun, or leave %s out of --admin"

// heldAccess records the members the installation's own outputs (readInstalled)
// hold AT EACH OF THE TWO ROLES, so that the review screen announces this run's
// lists without the grants node's own additions (accessAdded).
//
// The node is what an installation's roles are, and the one write it accepts
// outside this run — a hand edit, `fugaro user`'s own door, a later release's
// — is a grant nobody at this terminal made. Without this read the derive would
// put that member into the review screen's lists, the screen's cover would
// accept the plan that grants them, and one `--yes` an operator passed for
// something else would be the whole of the agreement: the review's own sentence
// is that a plan granting anyone it did not list is shown, named in the step's
// own banner, and applied rather than covered (init_review.go's askOrdinary),
// and that the gate of a managed project refuses it outright.
//
// A ROLE is what the two lists are read apart for, and the write that makes it
// matter needs no more than roles/firebasedatabase.admin: a member the outputs
// hold as an operator, raised to an admin in the node, is the same grant nobody
// here made, and the roles it carries are a different roster's — objectAdmin on
// the runs and state buckets, serviceAccountUser on the job accounts, the build
// submitter. The cover (tf.Cover.Listed) is members and cannot see a role, so
// naming that member under the role the outputs DO hold them at would put those
// grants inside one --yes: a member is announced where the outputs and the run's
// own list agree on their role, and a member the node RAISED is announced
// nowhere — the list they came from holds them at the lower role, and the raised
// role is the one the plan grants.
//
// Read once per converge, before the loop's first stage, because the screen is
// printed from the same lists the cover judges: a member the outputs hold and
// the node does not is a revocation this run applies, which the screen says,
// and a member the node holds and the outputs do not — at that role, or at all
// — is the grant this is about. What it reads is kept and taken again by the
// root's own derive, off the node that apply carries (announceHeld).
//
// A first run reads no outputs: its lists are the flags it was given, which are
// the run's own. A new machine is a first run with an installation already
// there, and it tells nothing apart either — a reason of its own and not this
// one's: it writes its own config and leaves, and every stage that would change
// the cloud refuses while that is true (init_new_machine.go's newMachineGuard),
// so the lists this read would filter are never a plan's.
func (e *initEngine) heldAccess() {
	if e.firstRun() {
		return
	}
	if e.accessInstalled == nil {
		// What it costs is said and not hidden: the review's lists are then the
		// node's whole roster, additions included.
		e.heldUnreadable()
		return
	}
	e.holdLists(*e.accessInstalled)
	e.r.accessHeldRead = true
	if added := e.announceHeld(); len(added) > 0 {
		e.r.warn(fmt.Sprintf(accessAdded, safetext.FieldListLine(added)))
	}
}

// heldUnreadable is a run that could not read the outputs: it says so and holds
// only the members its own flags name, each at the role the flags place it at,
// so a plan granting any other member is one it cannot show announced
// (confirmPlanned). accessHeldRead stays false: the review's lists are the
// node's whole roster (announced).
func (e *initEngine) heldUnreadable() {
	e.r.accessHeldUnreadable = true
	e.r.warn(accessAddsUnknown)
	e.holdLists(infra.InstallationOutputs{})
	e.announceHeld()
}

// holdLists keeps the two per-role lists heldAccess reads from outs.
func (e *initEngine) holdLists(outs infra.InstallationOutputs) {
	// The members the outputs hold for each of the two roles, plus the ones this
	// run named on its own flags: the people this terminal was told about, and
	// the role each was told about them at. The roles RANK — an admin operates
	// too (the module's launchers_only, iam.tf:274), which is why the derive puts
	// an admin's grant in both lists — so the members held at the operators' role
	// are those of both of the outputs' lists, and one this run named as an admin
	// is held there as well.
	operators := slices.Concat(outs.Launchers, outs.Operators)
	admins := slices.Clone(outs.Operators)
	if e.r.o.operatorsChanged {
		operators = append(operators, e.r.o.operators...)
	}
	if e.r.o.adminsChanged {
		operators = append(operators, e.r.o.admins...)
		admins = append(admins, e.r.o.admins...)
	}
	// The two lists are kept, not just the announcement they make: the
	// installation root derives again for its own apply, off a node it reads
	// itself, and takes the announcement again with those lists (announceHeld).
	e.r.accessHeldOperators, e.r.accessHeldAdmins = operators, admins
	e.r.accessHeldViewers = slices.Concat(operators, outs.Viewers)
}

// announceHeld is the announcement the review screen and its cover are made of
// — the members the installation's own outputs hold at the role the run's own
// list places them at, plus the ones this run named on its flags — taken from
// heldAccess's two per-role reads and the run's own lists AS THEY ARE NOW.
//
// It is taken twice, and the second time is F29a's own window one member
// further: heldAccess takes it before the loop's first stage, and the
// installation root takes it again when it derives its lists off a node it reads
// for itself, immediately before the tfvars its plan is built from
// (deriveAccessAgain). A member the node raised in between is held by the
// outputs at the operators' role while that plan grants them the admin's, so an
// announcement still made of the roles-step read would put the admin's roles
// inside one --yes — the grant this whole read exists to keep out of it. What
// the apply is judged by is this, and it is asked of the plan the apply carries,
// because the cover is taken when a step is judged and not when it is planned.
//
// It returns the members the announcement dropped, which is what the accessAdded
// sentence names. Only the first take warns: that sentence is about the screen,
// whose lists are printed once, while the members the second take drops are named
// by the step that plans them, before that step's confirmation
// (grantsNotAnnounced).
func (e *initEngine) announceHeld() []string {
	added := sortedMembers(slices.Concat(
		addedTo(e.spec.Launchers, e.r.accessHeldOperators),
		addedTo(e.spec.Operators, e.r.accessHeldAdmins),
		addedTo(e.spec.Viewers, e.r.accessHeldViewers),
	))
	held := sortedMembers(slices.Concat(e.r.accessHeldViewers, e.r.accessHeldAdmins))
	e.r.accessHeld = withoutMembers(held, added)
	return added
}

// addedTo is the members of one of this run's derived lists the installation's
// own outputs do not hold for that list's OWN ROLE: the ones the grants node
// holds and this run was not told about (heldAccess) — a member it added, and
// one it raised from the other role. Only `user:` members are read — the other
// forms are carried from the installation's outputs (carriedMembers).
func addedTo(list, held []string) []string {
	var out []string
	for _, m := range list {
		if isUserMember(m) && !slices.Contains(held, m) {
			out = append(out, m)
		}
	}
	return sortedMembers(out)
}

// withoutMembers is members without the ones in drop: the announcement is the
// members held at either role (announceHeld) without the ones only the grants
// node holds. The drop is read as names rather than per role, because a member
// the node RAISED is dropped from the list they came from as well: it holds them
// at the lower role, and an announcement that kept them there would be the cover
// accepting the plan that grants the raised one.
func withoutMembers(members, drop []string) []string {
	return slices.DeleteFunc(members, func(m string) bool { return slices.Contains(drop, m) })
}

// landFlagLists writes the roles step's two computed nodes: the migration's
// (landSeed) and then this run's own --operator/--admin folded into it.
//
// It is called by the installation root on three paths and nowhere else: after
// the confirmation (or after the gate that stands in for it) and before the plan
// is applied, where the plan was empty, and where the root was not planned, so
// that naming a list is still a change written where the roles live, and so that
// an installation at the previous shape records its roster. Nothing before that
// point writes: a run the user declined, one the guard refused, one whose state
// bucket is not there, a preview (--plan-only), and a coding agent's session all
// leave the node as it is, and the change they never applied is not recorded as
// one that happened.
//
// The direction matters where the two can disagree: the node is written before
// the apply, not after. A write that failed after a successful apply would leave
// GCP holding a grant no record holds — the next converge derives from the node
// and takes it away again, which is the grant that disappears a run later this
// step exists to prevent. A node written whose apply then failed is the other
// way round: the roles the user asked for are recorded, and the next run applies
// them.
//
// A run that cannot write stops here (foldFlagLists' accessFlagsNeedAdmin): an
// operator who named a list asked for a change to a role, and a change that
// cannot be written may not look applied. It stops before anything is applied,
// so the node and GCP then hold the same roster.
//
// The root runs more than once in a run, and the flags land once: folded again,
// they would undo a grant or a revoke made elsewhere since.
func (e *initEngine) landFlagLists(ctx context.Context) error {
	err := e.landLists(ctx)
	if e.accessGrantOwed && (err != nil || !slices.ContainsFunc(e.r.o.admins, isUserMember)) {
		e.r.noteShown(accessMigratedNoGrants)
		e.r.owe("grant a role in the grants node: fugaro update --firebase-project <gcp-project-id> --budget-admin, naming every budget admin")
	}
	e.accessGrantOwed = false
	return err
}

func (e *initEngine) landLists(ctx context.Context) error {
	if e.accessDB == nil {
		return nil
	}
	// The migration's write comes first: it is the node the fold below folds
	// into, and a fold that read the node before it would land the flags on a
	// roster that misses every member the migration brought.
	if err := e.landSeed(ctx); err != nil {
		return err
	}
	if e.accessLanded || !e.r.o.operatorsChanged && !e.r.o.adminsChanged {
		return nil
	}
	node, err := accesslib.Read(ctx, e.accessDB)
	if err != nil {
		return remote(err)
	}
	if !node.Found {
		// An absent node is one of two states (accesslib.PathMigrated). Unmarked,
		// the installation's members are in no node yet — the migration's write
		// was refused (accessNeedsAdmin) — and one written from the flags alone
		// would revoke all of them on the next converge. Marked, the roster is
		// nobody, so the flags are the whole of it: left unwritten, this run
		// would grant their IAM and the next converge would take it away.
		migrated, err := accesslib.Migrated(ctx, e.accessDB)
		if err != nil {
			return remote(err)
		}
		if !migrated {
			return nil
		}
	}
	folded, err := e.foldFlagLists(ctx, e.accessDB, node)
	if err != nil {
		return err
	}
	// Someone granted or raised since the root read the node is in neither list
	// the run has compared so far, so the people are the written node's.
	e.warnLeftOut(slices.Concat(legacyMembers(e.spec.Launchers), projectMembers(folded, accesslib.RoleOperator)),
		slices.Concat(legacyMembers(e.spec.Operators), projectMembers(folded, accesslib.RoleAdmin)))
	e.accessLanded = true
	return nil
}

// landFlaggedLists is landFlagLists for the installation root, which the engine
// hands its own method to (initRun.landFlags, set by the roles step): the node's
// client is the engine's, and a run whose roles step found no node has nothing
// here to call.
func (r *initRun) landFlaggedLists(ctx context.Context) error {
	if r.landFlags == nil {
		return nil
	}
	r.listsReached = true
	return r.landFlags(ctx)
}

// warnListsUnapplied says a named list was lost, or may be. A run that stopped
// before the config was written recorded it nowhere the rerun reads, but for the
// people the grants node took; one whose every installation root was deferred
// wrote it into the config alone, and the next update derives the lists from the
// node and the installation's outputs, which never held it.
func (e *initEngine) warnListsUnapplied() {
	r, why := e.r, ""
	switch {
	case !r.o.operatorsChanged && !r.o.adminsChanged, r.o.planOnly:
	case !r.listsWritten:
		// A first run's own members are in its pending config, which it resumes.
		if !e.firstRun() {
			why = accessListsUnreached
		}
	case r.rosterUnread:
		why = accessListsUnrecorded
	case r.landFlags != nil && !r.listsReached:
		why = accessListsUnapplied
	}
	if why != "" {
		r.warn(why)
		r.owe(why)
	}
}

// accessNoBackend is the warning an installation without a budget backend gets:
// its two lists are still the config's, because there is no database to keep
// the roles in.
const accessNoBackend = "this installation has no Firebase budget backend, so it has no grants node: the operators and admins stay the local config's lists"

// accessNeedsAdmin is the migration's own warning: the node is an IAM-protected
// node (config/admin carries `.write: false`, so only a caller holding the
// database write reaches it at all), and the account running this update is not
// one of the installation's implicit admins.
//
// What it costs is smaller than it looks, and the sentence says which lists the
// run used rather than claiming the file's: the step derived them from the
// migration's own computation, which is the installation's outputs, so the
// apply carries the installation's roster either way — the node is the record
// that is missing, and the next update by an owner writes it.
const accessNeedsAdmin = "cannot write the grants node (needs roles/firebasedatabase.admin): it applies the installation's lists; a project Owner runs fugaro update"

// accessFlagsNeedAdmin is the refusal a run's own --operator/--admin gets when
// it cannot be landed: unlike the migration, this one is not a step the run may
// carry on without. An operator who named a list asked for a change to a role,
// and a change that cannot be written may not look applied.
const accessFlagsNeedAdmin = "the grants node cannot be written with your credentials (needs roles/firebasedatabase.admin): a project Owner runs this update"

// accessNoOutputs is the warning a migration gets when the installation's own
// outputs cannot be read: the migration has no roster to write the node from,
// and this run keeps the local config's lists. It never stops the run — `fugaro
// update` is the whole upgrade, and a roles step that could not read a state
// bucket may not be the thing that fails it — and the state is the one the
// installation was in before this release, so nothing is lost by waiting for a
// later update, which is what the sentence says.
const accessNoOutputs = "the installation's own outputs could not be read, so its roles were not migrated into the grants node: the next fugaro update does it"

// accessStale is what a migration says when this machine's copy of the two
// lists is not what the installation holds. It is not fatal and it is not
// silent: the node is written from the INSTALLATION's roster — the copy written
// by hand or by a door this release does not move is the one that would revoke
// a member — and the sentence names both lists, so an operator who edited the
// file sees what happened rather than finding it gone.
const accessStale = "this machine's %s is not what the installation outputs list: this run applies the installation's, %s, %s"

// migrateAccess computes the grants node for an installation whose lists the
// node has never held — the caller has read the marker and found it unset
// (syncAccess), because an absent node with the marker is a roster of nobody and
// migrating it would write back the members a revocation took out — from the
// lists the INSTALLATION carries, and returns the node as it would be. The
// write is not made here but by the installation root, past the run's
// confirmation (landSeed); what this step needs the node for is the SPEC its
// stages build, and for that the computation is the whole of it. A node that is
// not Found means there is nothing to write: the lists hold no grant to hold.
//
// The lists are read from the installation root's outputs (r.installationOutputs)
// and not from the local config, and the difference is the whole point: the
// config is one machine's copy, and a machine that has not converged since
// another operator changed the installation would migrate a roster that is not
// the installation's. The copy is still used, as the thing to disagree with
// (accessStale), and never as the thing to write: the roster applied after this
// run is the installation's either way, because the derive that follows reads
// the node this wrote, and the file follows the derive.
//
// A first run has no outputs to read (nothing has been applied) and nothing to
// migrate: the run's own lists are the flags the operator typed, which the
// installation stage applies and the config records, and the node is written by
// the next converge, when the outputs hold them.
func (e *initEngine) migrateAccess(ctx context.Context, node accesslib.Node) (accesslib.Node, error) {
	if e.firstRun() {
		return e.seedNode(node, e.runList(accesslib.RoleOperator), e.runList(accesslib.RoleAdmin))
	}
	// The state bucket the outputs live in is the one this run applies to (the
	// flag, the config's, else the default), resolved the way every other
	// reader of those outputs resolves it rather than spelled again here: a run
	// given --state-bucket must read the outputs of the installation it is
	// about to apply, not of the one the file remembers.
	//
	// installSpec and not installOptions: this spec is the door's, so a config
	// that can no longer compose the job of a default profile the installation
	// holds must not stop the run here. The state this step is reached in is the
	// one a migration that wrote nothing leaves behind — the roles node absent
	// and its marker with it (syncAccess reads exactly that, and accessGate's
	// note names the same state as reachable) — and the refusal installOptions
	// raises there is the two-GitHub-Apps message, whose remedy is the hand edit
	// of fugaro.yaml this product never asks for (CLAUDE.md's HARD RULE).
	spec, err := installOptions(e.r.o, e.lc)
	if err != nil {
		return accesslib.Node{}, initErr(err)
	}
	outs, err := e.r.installationOutputs(ctx, e.lc, e.bin, spec.StateBucket)
	if err != nil {
		e.r.warn(accessNoOutputs)
		return accesslib.Node{}, nil
	}
	e.accessInstalled = &outs
	for _, l := range []struct {
		what   string
		local  []string
		remote []string
	}{
		{"terraform.operators", e.lc.Terraform.Operators, outs.Launchers},
		{"terraform.admins", e.lc.Terraform.Admins, outs.Operators},
	} {
		if !sameUserMembers(l.local, l.remote) {
			e.r.warn(fmt.Sprintf(accessStale, l.what, safetext.FieldListLine(l.local), safetext.FieldListLine(l.remote)))
		}
	}
	seed, err := e.seedNode(node, outs.Launchers, outs.Operators)
	if err != nil {
		return accesslib.Node{}, err
	}
	if !seed.Found {
		// The installation's own lists WERE read, and they hold nobody the node
		// can rank: a grant holds a person's address, and a `group:`, a `domain:`
		// and a `serviceAccount:` are not addresses a credential is matched
		// against (F25). The node stays as empty as it was, and the marker is
		// then the whole of what the migration has to leave — without it this
		// installation is indistinguishable from one nobody has migrated, and
		// the gates of RS6c (access_gate.go) would never run on it at all.
		//
		// A first run does not come through here and never marks: it has no
		// outputs, nothing has been applied, and the converge that follows this
		// one is the run that reads the lists it applied and marks them.
		e.accessMark = true
	}
	return seed, nil
}

// seedNode turns two IAM member lists into the node a migration would write, and
// records it for the landing (e.accessSeed) rather than writing it.
//
// The node is what this run derives its lists from and what landSeed writes, and
// the ETag it carries is the one the step read the node with: the write is
// conditional on it (F23), so a node another machine wrote in the meantime is
// not overwritten from a list read before that.
//
// A node of no grants is not a node at all (WriteIfMatch): an installation whose
// lists name only legacy members holds nothing the node can rank, and there is
// then nothing to write. The caller that read the installation's OWN lists
// records the marker for it (migrateAccess): an installation that migrated to a
// roster of nobody is not one whose lists the node has never held.
func (e *initEngine) seedNode(node accesslib.Node, operators, admins []string) (accesslib.Node, error) {
	grants, err := migrationGrants(operators, admins)
	if err != nil {
		return accesslib.Node{}, userErr("%v", err)
	}
	if len(grants) == 0 {
		return accesslib.Node{}, nil
	}
	seed := accesslib.Node{Found: true, Grants: grants, ETag: node.ETag}
	e.accessSeed = &seed
	return seed, nil
}

// landSeed writes the migration's node, if this run computed one, and is the
// only place that write is made. It lands the migration's other record too — the
// marker an installation whose lists held no grant the node can rank has to leave
// (landMark) — because the two are one landing: both are cloud writes the run
// may make only past its confirmation and the guard.
//
// The roles step runs before the loop's first stage, before the run's
// confirmation and before the guard that may refuse the plan, so a write there
// would have changed the installation's roles in a run the user declines — and
// in a coding agent's session, which the loop hands no apply to reach this
// landing from (initflow's agentStage). This runs from the installation root,
// past all three and just before the apply (landFlagLists), so the roles this
// run applies and the node agree, and a run that stops earlier has written
// neither.
//
// What the session does NOT get is a refusal of its own here, and it must not:
// the managed gate is the one case in which a coding agent's session applies
// (D1016), so where the gate stands in for the run's confirmation the session
// IS the run that converges the installation, and a refusal beside the landing
// would stop the installation stage — and every stage after it — on the first
// update after this release, against the installation whose node is still
// absent.
//
// It is best-effort in the one state the step's own doc names: a caller whose
// IAM refuses the write (accessNeedsAdmin). Nothing this run applies depends on
// the write landing — the lists were derived from the seed in the step — and the
// node another machine wrote in the meantime is left standing (accessNodeMoved):
// the next converge derives from it, which is what F23's conditional write is
// for.
func (e *initEngine) landSeed(ctx context.Context) error {
	seed, mark := e.accessSeed, e.accessMark
	if seed == nil && !mark {
		return nil
	}
	e.accessSeed, e.accessMark = nil, false
	if seed == nil {
		return e.landMark(ctx)
	}
	err := accesslib.WriteIfMatch(ctx, e.accessDB, seed.Grants, seed.ETag)
	switch {
	case err == nil:
		// The roster is printed where it lands, so the migration is a thing the
		// operator can see rather than a silent rewrite of who may do what.
		e.r.noteShown(accessMigrated(seed.Grants))
		return nil
	case errors.Is(err, rtdb.ErrPrecondition):
		e.r.warn(accessNodeMoved)
		return nil
	case errors.Is(err, rtdb.ErrPermission):
		e.r.warn(accessNeedsAdmin)
		return nil
	default:
		return remote(err)
	}
}

// landMark lands the migration's other record: the installation whose own lists
// were read and hold nobody the node can rank (migrateAccess) has no node to
// write, and the marker is the whole of what says its roles have moved out of
// the member lists. It is landSeed's sibling in every other way — the same
// landing point, past the run's confirmation and the guard, and the same
// best-effort answer to a caller whose IAM refuses the write, because nothing
// this run applies depends on the write and `fugaro update` is the one command
// of the HARD RULE: a roles step that could not mark a database may not be the
// thing that fails it. Until an owner's update lands the marker, the commands
// this release gates behave as they did before it, which is the state the
// installation was already in.
func (e *initEngine) landMark(ctx context.Context) error {
	err := accesslib.MarkMigrated(ctx, e.accessDB)
	switch {
	case err == nil:
		// Said once this run's own flags have landed, or failed to
		// (landFlagLists): an admin they name is the grant this asks for.
		e.accessGrantOwed = true
		return nil
	case errors.Is(err, rtdb.ErrPermission):
		e.r.warn(accessMarkNeedsAdmin)
		return nil
	default:
		return remote(err)
	}
}

// accessMarkNeedsAdmin is the warning a refused marker write gets, and it is
// accessNeedsAdmin one write over: the marker is IAM-protected exactly as the
// node beside it is, so an account that cannot write the node cannot write this
// either. Nothing is lost by waiting — the installation's lists hold no member
// the node could rank, so this run applies the roster it read whatever the
// marker says — and an update by an owner is what records it.
const accessMarkNeedsAdmin = "member lists: not recorded (needs roles/firebasedatabase.admin): nothing in this run depends on it; a project Owner runs `fugaro update`"

// accessMigratedNoGrants is the line the migration leaves for the installation
// whose lists name nobody the node can rank: the marker is all it writes, and
// the line says what the installation reads as from now on and what that costs
// a caller who holds no grant — the commands this release gates are judged
// against a roster of nobody rather than left as they were. landMark's To do
// item names --budget-admin because terraform.budget_admins hold admin at project
// scope without a stored pair (F17.3, resolve.go's Input.Implicit): they, and a
// grant in the node, are who reaches those commands at all.
const accessMigratedNoGrants = "member lists hold no user: member, so role-checked commands now need a grant in the node"

// accessNodeMoved is what a run says when another writer got to the node first.
const accessNodeMoved = "another run wrote the grants node first: this run's migration was not written, so the next fugaro update derives the roles from that node"

// accessMigrated is the migration's own line: the roster it wrote, so an
// operator sees the roles move from a file to the installation.
func accessMigrated(grants []accesslib.Grant) string {
	lines := make([]string, 0, len(grants))
	for _, g := range grants {
		lines = append(lines, fmt.Sprintf("%s (%s)", g.User, g.Role))
	}
	slices.Sort(lines)
	return fmt.Sprintf("migrated the member lists into the grants node: %s; terraform.operators and terraform.admins now derive from it",
		strings.Join(lines, ", "))
}

// note prints one line of a step that has no stage of its own to report
// through — the roles step before the loop, a job image moved after it — in the
// shape the door's own progress lines have: the program's prefix, then the
// sentence. It is not a warning: nothing is wrong, and the update did what the
// line says.
func (r *initRun) note(msg string) {
	fmt.Fprintf(r.w, "%s%s\n", r.o.programPrefix(), msg)
}

// noteShown is note for a line the person must read, kept on the update screen.
func (r *initRun) noteShown(msg string) {
	fmt.Fprintf(r.screen(), "%s%s\n", r.o.programPrefix(), msg)
}

// owe records an action the update leaves to the person, for the summary's To do.
func (r *initRun) owe(text string) {
	r.warnMu.Lock()
	defer r.warnMu.Unlock()
	r.owed = append(r.owed, text)
}

// foldFlagLists lands this run's own --operator/--admin in the node.
//
// It is what keeps the two flags a door: the derive that follows reads the node,
// so a list changed only on the command line would be applied once and reverted
// by the next converge — a grant that disappears a run later is worse than one
// that is refused. Naming a list is therefore a change to the role, written
// where the roles live.
//
// The write is conditional on the ETag the node was read with (F23) and a
// mismatch re-reads and folds again, because two operators naming lists at once
// must not each land the other's picture; two rounds are enough for any single
// writer's contention and a third is refused rather than retried forever. Only
// the `user:` members become grants — a `group:`, `domain:` or
// `serviceAccount:` member named on a flag is a legacy IAM-only member and
// stays in the list the derive builds (F25).
func (e *initEngine) foldFlagLists(ctx context.Context, db *rtdb.Client, node accesslib.Node) (accesslib.Node, error) {
	for range 3 {
		folded, err := e.foldedNode(node)
		if err != nil {
			return accesslib.Node{}, err
		}
		if sameGrants(folded.Grants, node.Grants) {
			return node, nil
		}
		// What this write replaces, for warnLeftOut: another writer's grant may
		// have come in since the caller read the node.
		replaced := node
		e.accessRoster = &replaced
		err = accesslib.WriteIfMatch(ctx, db, folded.Grants, node.ETag)
		switch {
		case err == nil:
			e.r.noteShown(accessListsRecorded)
			e.r.endMobileAccess(ctx, e.lc, db, node.Grants, folded.Grants)
			return folded, nil
		case errors.Is(err, rtdb.ErrPrecondition):
			again, rerr := accesslib.Read(ctx, db)
			if rerr != nil {
				return accesslib.Node{}, remote(rerr)
			}
			node = again
		case errors.Is(err, rtdb.ErrPermission):
			return accesslib.Node{}, userErr("%s", accessFlagsNeedAdmin)
		default:
			return accesslib.Node{}, remote(err)
		}
	}
	return accesslib.Node{}, userErr("the grants node was written by another run every time this one tried to land its --operator/--admin list: run %s again", selfCommand()+" update")
}

// endMobileAccess ends the mobile access of everyone in held whom next leaves with no
// role. This run's budget admins are still members with no grant. A failure is the
// person's to finish and never stops the update.
func (r *initRun) endMobileAccess(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, held, next []accesslib.Grant) {
	next = slices.Concat(next, memberGrants(r.budgetAdmins(lc)))
	told := map[string]bool{}
	for _, g := range held {
		address, _ := userMobileAddress(g.User)
		if told[address] {
			continue
		}
		told[address] = true
		var out strings.Builder
		if err := userMobileRemoval(ctx, &out, lc, db, g.User, next, userMobileRevokeAgain); err != nil {
			r.warn(err.Error())
			r.oweMobileRemoval(address)
		} else if out.Len() > 0 {
			r.noteShown(strings.TrimSpace(out.String()))
		}
	}
}

func (r *initRun) oweMobileRemoval(address string) {
	r.owe("end the mobile access of " + safetext.Field(address) + strings.Replace(userMobileRevokeAgain, "; to finish, ", ": ", 1))
}

// endBudgetAdminsMobileAccess is endMobileAccess for whom this run's --budget-admin
// list drops from held: they may hold no grant, so the roster's own change does not name them.
func (r *initRun) endBudgetAdminsMobileAccess(ctx context.Context, lc *localcfg.Config, url string, held []string) {
	named := r.budgetAdmins(lc)
	dropped := slices.DeleteFunc(slices.Clone(held), func(m string) bool {
		address, ok := userMobileAddress(m)
		return !ok || slices.ContainsFunc(named, func(n string) bool { a, _ := userMobileAddress(n); return a == address })
	})
	if len(dropped) == 0 {
		return
	}
	var node accesslib.Node
	db, err := newBudgetClient(ctx, url, lc.Endpoints.NoAuth)
	if err == nil {
		node, err = accesslib.Read(ctx, db)
	}
	if err != nil {
		r.warn(fmt.Sprintf("the grants node could not be read, so no phone was disconnected: %v", safetext.FieldErr(err)))
		for _, m := range dropped {
			address, _ := userMobileAddress(m)
			r.oweMobileRemoval(address)
		}
		return
	}
	r.endMobileAccess(ctx, lc, db, memberGrants(dropped), node.Grants)
}

// memberGrants is members as the removal reads a roster: by address alone.
func memberGrants(members []string) []accesslib.Grant {
	out := make([]accesslib.Grant, 0, len(members))
	for _, m := range members {
		out = append(out, accesslib.Grant{User: m})
	}
	return out
}

// foldedNode is the node as this run's own --operator/--admin lists would leave
// it: the computation foldFlagLists writes, on its own, so a run that may not
// write — --plan-only — derives from the roles it named rather than from the
// ones the node happens to hold.
func (e *initEngine) foldedNode(node accesslib.Node) (accesslib.Node, error) {
	grants := node.Grants
	var err error
	if e.r.o.operatorsChanged {
		if grants, err = foldProjectGrants(grants, accesslib.RoleOperator, e.r.o.operators, "the --operator list"); err != nil {
			return accesslib.Node{}, userErr("%v", err)
		}
	}
	if e.r.o.adminsChanged {
		if grants, err = foldProjectGrants(grants, accesslib.RoleAdmin, e.r.o.admins, "the --admin list"); err != nil {
			return accesslib.Node{}, userErr("%v", err)
		}
	}
	return accesslib.Node{Found: true, Grants: grants, ETag: node.ETag}, nil
}

// foldProjectGrants is the node's grants with the project-scope grants of ONE
// role replaced by the members a list names, and nothing else touched: every
// other grant — the other role's, every non-project scope — keeps its place, so
// a run that names one list cannot drop a scoped pair another run made.
func foldProjectGrants(grants []accesslib.Grant, role accesslib.Role, members []string, what string) ([]accesslib.Grant, error) {
	out := make([]accesslib.Grant, 0, len(grants)+len(members))
	for _, g := range grants {
		if g.Scope.Kind == accesslib.ScopeProject && g.Role == role {
			continue
		}
		out = append(out, g)
	}
	added, err := projectGrants(members, role, what)
	if err != nil {
		return nil, err
	}
	return highestProject(append(out, added...)), nil
}

// migrationGrants is the grants a pair of IAM member lists becomes: every
// `user:` member of the first is an operator at project scope, every `user:`
// member of the second an admin at project scope.
//
// A member of any other form is left out (F25) — group:, domain: and
// serviceAccount: are IAM members a grant cannot hold, because the CLI cannot
// read a caller's groups — and deriveAccess carries each one forward into the
// list it came from, so the cloud grant it has is not touched by the migration.
func migrationGrants(operators, admins []string) ([]accesslib.Grant, error) {
	o, err := projectGrants(operators, accesslib.RoleOperator, "the installation's operator list")
	if err != nil {
		return nil, err
	}
	a, err := projectGrants(admins, accesslib.RoleAdmin, "the installation's admin list")
	if err != nil {
		return nil, err
	}
	return highestProject(append(o, a...)), nil
}

// projectGrants is one list of IAM members as project-scope grants: every
// `user:` member becomes one, the rest are left out, and a `user:` member that
// is not one address is refused naming the list it came from rather than
// dropped — a node written from part of a roster would grant less than the
// installation does, which is a revocation nobody asked for. Both callers pass
// a list they did not write themselves (Terraform's outputs, or a command line),
// so neither has been through localcfg's own member rule.
func projectGrants(members []string, role accesslib.Role, what string) ([]accesslib.Grant, error) {
	out := make([]accesslib.Grant, 0, len(members))
	for _, m := range members {
		if !isUserMember(m) {
			continue
		}
		user, err := accesslib.Member(strings.TrimPrefix(m, "user:"))
		if err != nil {
			return nil, fmt.Errorf("%s holds %q, which is not a user IAM member: %w", what, m, err)
		}
		out = append(out, accesslib.Grant{User: user, Role: role, Scope: accesslib.Scope{Kind: accesslib.ScopeProject}})
	}
	return out, nil
}

// highestProject collapses the project-scope grants to one per person, the
// highest role, and lists them after the other grants in the order every list
// of them is kept in. A person named on both lists is one grant, which is the
// role the node expresses (the roles rank, and an admin grant subsumes an
// operator one); the order is not a meaning but the plan is, and a roster that
// comes back in another order is a diff the operator reads for nothing.
func highestProject(grants []accesslib.Grant) []accesslib.Grant {
	byUser := map[string]accesslib.Role{}
	out := make([]accesslib.Grant, 0, len(grants))
	for _, g := range grants {
		if g.Scope.Kind != accesslib.ScopeProject {
			out = append(out, g)
			continue
		}
		if prev, ok := byUser[g.User]; ok && prev.Rank() >= g.Role.Rank() {
			continue
		}
		byUser[g.User] = g.Role
	}
	users := make([]string, 0, len(byUser))
	for u := range byUser {
		users = append(users, u)
	}
	slices.Sort(users)
	for _, u := range users {
		out = append(out, accesslib.Grant{User: u, Role: byUser[u], Scope: accesslib.Scope{Kind: accesslib.ScopeProject}})
	}
	return out
}

// sameGrants reports whether two grant lists are the same set, order aside: it
// is what keeps a run that names the members the node already holds from
// writing it again, which is the common case for a flag repeated across runs.
func sameGrants(a, b []accesslib.Grant) bool {
	return slices.Equal(grantKeys(a), grantKeys(b))
}

func grantKeys(grants []accesslib.Grant) []string {
	out := make([]string, 0, len(grants))
	for _, g := range grants {
		out = append(out, g.User+"\x00"+string(g.Role)+"\x00"+g.Scope.String())
	}
	slices.Sort(out)
	return out
}

// deriveAccess reads the two IAM lists off the node and hands them to the run.
//
// It writes nothing to the config: what it changes is the spec this run
// applies, and the config follows the apply (init.go's own write, which records
// the spec's lists). So the file ends the run holding what the node says —
// D1585's "the local lists become derived" — and a file that says otherwise
// (a hand edit, a machine that has not converged) is corrected rather than
// obeyed. The node this reads is the one the roles step computed — the
// migration's, with the run's own flags folded in — and not the one in the cloud
// yet: both writes are the installation root's and land later (landSeed,
// landFlagLists). The root derives again for its own apply (deriveAccessAgain),
// later, and that later one is what the tfvars hold (F29a).
//
// The legacy members are the ones carried forward: a `group:` or `domain:`
// member is in no grant and would otherwise fall out of the installation on the
// first apply after the migration, which is a revocation nobody asked for
// (F25, carriedMembers).
//
// A machine's list that names a `user:` member the node does not is the one
// case worth a sentence (accessDropped): the derive is what makes the file
// follow the installation, so a member written into the file by hand — the one
// door RS3 leaves writing those keys, `fugaro user add`, which RS5 moves onto
// the node — would otherwise lose the role in this run's plan with nothing said.
//
// An operator or a viewer the installation holds no grant for gets none where
// `fugaro login` serves them (signInServes). An installed viewer stays one at any
// role: an update refuses to remove a person's grant that nobody recorded.
func (e *initEngine) deriveAccess(ctx context.Context, node accesslib.Node) {
	e.r.readFromCloud(rosterKeys...) // the roster, not the merge, settles the published lists
	ranOperators, ranAdmins := e.runList(accesslib.RoleOperator), e.runList(accesslib.RoleAdmin)
	operators, admins := e.carriedMembers()
	installedViewers := e.installedViewers()
	spellings := installedSpellings(ranOperators, ranAdmins, installedViewers)
	var signIn, viewers []string
	for _, g := range node.Grants {
		if g.Scope.Kind != accesslib.ScopeProject || !g.Role.Valid() {
			continue
		}
		// The node holds a member canonically and the lists are Terraform's:
		// the spelling is the IAM resource's key, so a member that comes back
		// under another one is a grant destroyed and another created — a
		// replace tf.Guard refuses, which is a converge stopping for a
		// difference nobody made. A person one of these lists already names is
		// written the way that list spells them; only someone no list here
		// names takes the node's spelling, which is a create and no replace.
		user := g.User
		if spelled, ok := spellings[g.User]; ok {
			user = spelled
		}
		if i := slices.IndexFunc(installedViewers, func(m string) bool { return canonicalMember(m) == canonicalMember(g.User) }); i >= 0 {
			viewers = append(viewers, installedViewers[i])
		} else if g.Role == accesslib.RoleViewer && !(e.newToInstallation(user) && e.signInServes(ctx)) {
			viewers = append(viewers, user)
		}
		switch {
		case g.Role == accesslib.RoleAdmin:
			admins = append(admins, user)
			operators = append(operators, user)
		case g.Role == accesslib.RoleOperator && e.newToInstallation(user) && e.signInServes(ctx):
			signIn = append(signIn, user)
		case g.Role == accesslib.RoleOperator:
			operators = append(operators, user)
		}
	}
	e.spec.Launchers = sortedMembers(operators)
	e.spec.Operators = sortedMembers(admins)
	e.spec.Viewers = sortedMembers(viewers)
	e.warnLeftOut(slices.Concat(e.spec.Launchers, signIn), e.spec.Operators)
	if len(signIn) > 0 && !e.signInTold {
		e.signInTold = true
		e.r.note(fmt.Sprintf(accessSignsIn, safetext.FieldListLine(sortedMembers(signIn))))
	}
	e.lc.Terraform.Operators = slices.Clone(e.spec.Launchers)
	e.lc.Terraform.Admins = slices.Clone(e.spec.Operators)
}

// newToInstallation reports a person the installation's own outputs hold no grant
// for. Outputs that could not be read tell nobody apart, so nobody is new.
func (e *initEngine) newToInstallation(member string) bool {
	if e.accessInstalled == nil || e.accessInstalled.Launchers == nil {
		return false
	}
	return !slices.ContainsFunc(slices.Concat(e.accessInstalled.Launchers, e.accessInstalled.Operators, e.accessInstalled.Viewers), func(m string) bool {
		return strings.EqualFold(m, member)
	})
}

// installedViewers is the viewers the installation's outputs hold.
func (e *initEngine) installedViewers() []string {
	if e.accessInstalled == nil {
		return nil
	}
	return e.accessInstalled.Viewers
}

// signInServes reports whether people can sign in through the public service, so
// that a new one needs no cloud access. It is asked once a run, or a service this run
// deploys would take back a grant its earlier apply made. No answer is no yes: the
// grant is made, and the reason said.
func (e *initEngine) signInServes(ctx context.Context) bool {
	if e.signIn == nil {
		works, err := signInWorks(ctx, e.lc)
		if err != nil {
			e.r.warn(oneLineCLI(accessSignInUnread + err.Error()))
		}
		e.signIn = &works
	}
	return *e.signIn
}

// carriedMembers is the `group:`, `domain:` and `serviceAccount:` members of the
// two lists: the flag that names a list, else what the installation holds, else
// (its outputs unread) this machine's own. They enter an installation by a flag
// alone, so a machine that lists one the installation does not is out of date, and
// carrying it would undo another admin's removal. A flag named in a run that
// applied nothing has to be named again.
func (e *initEngine) carriedMembers() (operators, admins []string) {
	operators, admins = legacyMembers(e.runList(accesslib.RoleOperator)), legacyMembers(e.runList(accesslib.RoleAdmin))
	if e.accessInstalled == nil {
		return operators, admins
	}
	// A nil list is an output this installation does not have, which is not one
	// that names nobody.
	if !e.r.o.adminsChanged && e.accessInstalled.Operators != nil {
		admins = legacyMembers(e.accessInstalled.Operators)
	}
	if !e.r.o.operatorsChanged && e.accessInstalled.Launchers != nil {
		// The outputs' launchers hold every admin too. One is an operator in its
		// own right only where this machine's list says so: carried as one
		// regardless, it would keep the role a named --admin list takes away.
		listed := operators
		operators = slices.DeleteFunc(legacyMembers(e.accessInstalled.Launchers), func(m string) bool {
			return slices.Contains(e.accessInstalled.Operators, m) && !slices.Contains(listed, m)
		})
	}
	return operators, admins
}

// warnLeftOut names, once a run, everyone who held a role and does not in the
// lists the run applies. Who held one is read off this machine's lists, the
// flags, the node before the flags' fold and the installation's outputs: each
// can hold a member the others do not. Every admin operates too, as the roots
// grant it (infra's launchersWithOperators).
func (e *initEngine) warnLeftOut(operators, admins []string) {
	var roster accesslib.Node
	if e.accessRoster != nil {
		roster = *e.accessRoster
	}
	var installed infra.InstallationOutputs
	if e.accessInstalled != nil {
		installed = *e.accessInstalled
	}
	rosterAdmins := projectMembers(roster, accesslib.RoleAdmin)
	rosterOperators := append(projectMembers(roster, accesslib.RoleOperator), rosterAdmins...)
	heldAdmins := slices.Concat(e.lc.Terraform.Admins, e.runList(accesslib.RoleAdmin), rosterAdmins, installed.Operators)
	heldOperators := slices.Concat(e.lc.Terraform.Operators, e.runList(accesslib.RoleOperator), rosterOperators, installed.Launchers, heldAdmins)
	for _, l := range []struct {
		role              accesslib.Role
		held, now, roster []string
		installed         []string // as canonicalMember spells them
	}{
		{accesslib.RoleOperator, heldOperators, slices.Concat(operators, admins), rosterOperators, slices.Concat(installed.Launchers, installed.Operators)},
		{accesslib.RoleAdmin, heldAdmins, admins, rosterAdmins, slices.Clone(installed.Operators)},
	} {
		for i, m := range l.installed {
			l.installed[i] = canonicalMember(m)
		}
		var lacking, unnamed, never []string
		for _, m := range leftOut(l.held, l.now) {
			key := string(l.role) + "\x00" + canonicalMember(m)
			if e.accessTold[key] {
				continue
			}
			if e.accessTold == nil {
				e.accessTold = map[string]bool{}
			}
			e.accessTold[key] = true
			// Naming the whole list keeps someone the flags left out. Someone the
			// node had already lost, or a group the installation had, was removed
			// elsewhere and may be meant to stay so.
			gone := e.accessInstalled != nil && !slices.Contains(l.installed, canonicalMember(m))
			if isUserMember(m) {
				gone = !slices.Contains(l.roster, canonicalMember(m))
			}
			if e.r.rosterUnread && e.accessInstalled != nil && !slices.Contains(l.installed, canonicalMember(m)) {
				never = append(never, m)
			} else if e.accessRoster != nil && gone {
				lacking = append(lacking, m)
			} else {
				unnamed = append(unnamed, m)
			}
		}
		if len(lacking) > 0 {
			e.r.warn(fmt.Sprintf(accessDropped, safetext.FieldListLine(lacking), l.role))
		}
		if len(never) > 0 {
			e.r.warn(fmt.Sprintf(accessNeverHeld, safetext.FieldListLine(never), l.role))
		}
		if len(unnamed) > 0 {
			e.r.warn(fmt.Sprintf(accessLeftOut, safetext.FieldListLine(unnamed), l.role))
		}
	}
}

// projectMembers is who the node holds at one role at project scope.
func projectMembers(node accesslib.Node, role accesslib.Role) []string {
	var out []string
	for _, g := range node.Grants {
		if g.Scope.Kind == accesslib.ScopeProject && g.Role == role {
			out = append(out, g.User)
		}
	}
	return out
}

// deriveAccessAgain is the derive the installation root takes for itself,
// immediately before its own tfvars are written (F29a): the node is read again
// and the two lists are handed back, so the apply carries what the node says
// NOW rather than what the roles step read before the run's stages.
//
// The window it closes is a real one and it is the one F29 names: the IAM
// lists are derived from a read, they are applied under Terraform's state lock,
// and a grant or a revoke landing between the read and the apply would be
// re-granted (or dropped) by a list that judged an older node. The read here is
// taken as late as the run can take one — the tfvars prepared from these lists
// are what the plan that holds the lock reads — and `ok` is false when there is
// no node to read, which leaves the spec's lists: the file's, or, in a run that
// migrates, the roster the roles step computed from the installation's own
// outputs, which is what the migration will write a moment later (landSeed).
//
// It derives and never writes: landing a change is the installation root's job
// (landSeed and foldFlagLists, both called from the root's own apply path), and
// a read that wrote the node here could overwrite a grant another machine made
// while this run planned.
func (e *initEngine) deriveAccessAgain(ctx context.Context) (operators, admins, viewers []string, ok bool, err error) {
	if e.accessDB == nil {
		return nil, nil, nil, false, nil
	}
	node, err := accesslib.Read(ctx, e.accessDB)
	if err != nil {
		return nil, nil, nil, false, remote(err)
	}
	e.recordedAdmins = projectMembers(node, accesslib.RoleAdmin)
	if !node.Found {
		// Marked, the roster is nobody and is derived like any other; the lists
		// of an earlier read would grant again what was revoked since.
		migrated, err := accesslib.Migrated(ctx, e.accessDB)
		if err != nil {
			return nil, nil, nil, false, remote(err)
		}
		if !migrated && !e.accessMark || e.accessRoster == nil {
			return nil, nil, nil, false, nil
		}
	}
	read := node
	e.accessRoster = &read
	if (e.r.o.operatorsChanged || e.r.o.adminsChanged) && !e.accessLanded {
		// The node does not hold this run's own list yet: the fold is landed by
		// this root, after the confirmation and just before the apply
		// (landFlagLists), so what is read here is the roster before it. The
		// apply's lists are the run the user asked for, which is the folded node
		// (foldedNode) — the same computation the roles step makes with the write
		// left out. Without this the plan would report the member the user just
		// named as one this run drops, which is the opposite of what the run
		// does, and the apply would not carry it at all.
		if node, err = e.foldedNode(node); err != nil {
			return nil, nil, nil, false, err
		}
	}
	e.deriveAccess(ctx, node)
	if e.r.accessHeldRead || e.r.accessHeldUnreadable {
		// The announcement is taken again with the lists (announceHeld): a member
		// this read finds raised in the node is the same grant nobody here made,
		// and the plan below is the one that would carry the raised role's IAM.
		e.announceHeld()
	}
	return e.spec.Launchers, e.spec.Operators, e.spec.Viewers, true, nil
}

// accessDropped is the warning a converge prints when a machine's own list
// named a person the grants node does not: this run applies the node, so that
// person loses the role. The door named is the whole-list one, which writes the
// node (foldFlagLists), and it is named rather than left to be found because
// the other door on those keys — fugaro user add and rm — writes this machine's
// file alone, and a change written there is exactly what this sentence is about.
const accessDropped = "the roster lacks %s as %s, so they lose that role; if they should keep it, name the whole list (--operator/--admin)"

// accessSignsIn is an operator who gets no cloud access of their own.
const accessSignsIn = "no cloud access for %s: they use fugaro login, and fugaro invite sends the link"

// accessSignInUnread is a run that gave a new person cloud access for want of an
// answer.
const accessSignInUnread = "new people get cloud access: whether fugaro login works could not be read: "

// accessListsRecorded is the one line that says a named list was written, which
// the installation stage's "unchanged" does not.
const accessListsRecorded = "recorded this run's --operator/--admin lists in the grants node"

// accessListsUnreached is a run that stopped before a named list was applied and
// in the config.
const accessListsUnreached = "the run stopped before it finished applying the --operator/--admin lists: name them again when you rerun"

// accessListsUnrecorded is a named list in a run that could not read the roster.
const accessListsUnrecorded = "the --operator/--admin lists are not in the roster, so the next fugaro update may drop them: name them again"

// accessListsConfigOnly is a list named with --config-only, which writes no roster
// and applies nothing.
const accessListsConfigOnly = "--config-only applies no --operator/--admin list: name them on fugaro update too"

// accessListsUnapplied is a run that wrote a named list into the config alone.
const accessListsUnapplied = "the --operator/--admin lists were not applied to the installation, and the next fugaro update will not apply them: name them again"

// accessLeftOut is the same loss in a run that named a list: a flag replaces
// its role's list, so whoever it does not name loses the role.
const accessLeftOut = "this run's lists leave out %s as %s: they lose that role; to keep it, name the whole list"

// accessCarriesLocal is a run that could not read what the installation holds,
// so a group another admin added may be missing from the list it applies.
const accessCarriesLocal = "; groups and accounts are this machine's"

// accessAllLocal is accessCarriesLocal with the roster out of reach too.
const accessAllLocal = "; this machine's %s apply until an update reads the roster"

// accessOutage is a run that could not read the roster. The installation still
// holds someone revoked since its last apply, whom this one grants again.
const accessOutage = "the roster could not be read: the installation's %s stay, and a recent revoke is undone until a fugaro update reads it"

// accessNeverHeld is someone only this machine lists, in such a run.
const accessNeverHeld = "the installation lacks %s as %s, so they do not get that role; if they should, name the whole list (--operator/--admin)"

// accessUnread is the failed read itself, with its cause.
const accessUnread = "the installation outputs are unreadable (%s)"

// accessAdded is what the roles step says when the grants node holds a member at
// a role this installation's own outputs do not: either a member the outputs hold
// at no role, or one they hold at the other role — an operator the node raised
// to an admin, whose admin's roles are a different roster's. The run's plan
// grants that member the roles the node holds them at, and the review screen does
// not list them AT ALL, so a plan that does is not covered — the step that plans
// them names them in its banner and takes the run's ordinary confirmation
// (init_review.go's confirmPlanned).
const accessAdded = "the grants node holds %s, whom the installation's outputs do not: this run's plan grants that role, unlisted in the review"

// accessAddsUnknown is what a run that could not read the installation's own
// outputs says instead. It cannot tell a member the node added from one the
// installation held, so the review's lists are the node's whole roster — and
// that, rather than silence, is what this sentence is for: the operator is told
// the screen's lists are the node's and not the installation's.
const accessAddsUnknown = "the review lists the node's whole roster, not the members it added"

// leftOut is the members of held that now does not hold, two spellings of one
// person's address being the same person.
func leftOut(held, now []string) []string {
	kept := map[string]bool{}
	for _, m := range now {
		kept[canonicalMember(m)] = true
	}
	var gone []string
	for _, m := range held {
		if key := canonicalMember(m); !kept[key] {
			kept[key] = true
			gone = append(gone, m)
		}
	}
	return sortedMembers(gone)
}

// canonicalMember is a `user:` member as the node spells it, and any other
// member as it is.
func canonicalMember(m string) string {
	if isUserMember(m) {
		if user, err := accesslib.Member(strings.TrimPrefix(m, "user:")); err == nil {
			return user
		}
	}
	return m
}

// runList is one of the installation's two IAM lists as THIS run has it: the
// flag that names it, else the local config's — which a first run's default, and
// a new machine's copy of the installation's outputs, have already written. It
// is the list installOptions hands the installation's own apply (init.go), read
// here rather than spelled again so the two cannot choose differently.
func (e *initEngine) runList(role accesslib.Role) []string {
	if role == accesslib.RoleAdmin {
		if e.r.o.adminsChanged {
			return e.r.o.admins
		}
		return e.lc.Terraform.Admins
	}
	if e.r.o.operatorsChanged {
		return e.r.o.operators
	}
	return e.lc.Terraform.Operators
}

// isUserMember reports whether an IAM member names a person the CLI can rank:
// the `user:` form and nothing else (F25).
func isUserMember(member string) bool { return strings.HasPrefix(member, "user:") }

// installedSpellings is how the lists this run already holds spell the people
// they name, keyed by the canonical member the grants node holds them as: the
// node's reader refuses any other spelling (accesslib.Member folds the domain),
// and the IAM lists are Terraform's keys, so the derive reads this to give each
// grant back the spelling the installation has it under.
//
// A member no list here names is not in it, and takes the node's spelling: a
// grant nobody holds in the cloud yet is one resource created, not a pair
// replaced. The first list wins for a member both of them name — the two
// spellings name one person (the fold is what makes them one), and which of
// them the plan carries is a difference the operator would read for nothing.
func installedSpellings(lists ...[]string) map[string]string {
	out := map[string]string{}
	for _, list := range lists {
		for _, m := range list {
			if !isUserMember(m) {
				continue
			}
			canonical, err := accesslib.Member(strings.TrimPrefix(m, "user:"))
			if err != nil {
				continue
			}
			if _, ok := out[canonical]; !ok {
				out[canonical] = m
			}
		}
	}
	return out
}

// legacyMembers is the members of a list that are not `user:` ones: the
// group:, domain: and serviceAccount: forms, in the order they were written.
func legacyMembers(list []string) []string {
	kept := []string{}
	for _, m := range list {
		if !isUserMember(m) {
			kept = append(kept, m)
		}
	}
	return kept
}

// sortedMembers is a list of IAM members in the one order the lists are kept
// in, without repeats. The order is not a meaning (the members are a set) but
// the plan is: a list that comes back in another order is a diff the operator
// has to read for nothing.
func sortedMembers(members []string) []string {
	if len(members) == 0 {
		return nil
	}
	out := slices.Clone(members)
	slices.Sort(out)
	return slices.Compact(out)
}

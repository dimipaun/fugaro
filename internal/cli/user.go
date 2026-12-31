package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// The linked-member refusals (WU10, D2813, R11, R12). This machine's own
// installation-level doors -- `fugaro user add|rm|grant|revoke|offboard` and
// the `--operator/--admin/--budget-admin` fold of `fugaro setup|update` -- are
// the doors of a project that is nobody's member. On a LINKED member a person's
// roles are the workspace's record, written through `fugaro workspace user …`,
// and each of them refuses naming that command instead.
//
// What "linked" is read from, and what it is not. The contract C2 states it for
// this task (contract-member.md §2, MemberOps.ReadMirror): the member's own
// copy of the workspace's member list at config/admin/workspace-members, which
// every membership write and converge mirrors into the member (D2813 as
// amended). The membership half in this machine's own config (workspaceMember)
// tells a project that was never a member from one the workspace has not
// mirrored into yet.
//
// R11's other half, Authority.Holds, is NOT read here, and that deviation is
// deliberate rather than an oversight. Which of the two mechanisms a workspace
// uses is written in the WORKSPACE's own roster and in no member's config (R5,
// D2803), and a member's machine holds neither that file nor a grant that could
// read the node (F11) -- so a command running here cannot tell a workspace held
// by the folder from one held by its IAM account. The service-account half
// alone is readable from this side, but it answers FALSE for every member of a
// folder-model workspace (nothing binds the account there), so a conjunction on
// it would open all five doors on exactly the members the folder model holds --
// the failure this task exists to prevent. What is left is the mirror, and
// D2822's state is the gap it leaves: a member owner's unlink drops the
// authority and leaves the mirror where it is until the workspace project's
// owner detaches the project (workspace project rm). Such a member keeps
// refusing for that while, which the refusal says out loud, naming the detach
// as the way out, so nobody is left holding a refusal and a workspace door that
// answers the same. Deferred in the pull request: a member-side hold read (the
// folder model's `config/admin/workspace-link` record, WU2's, and the account
// binding C2's Bindings names) to close it.

// installationMemberOps builds C2's member writer for THIS machine's own
// project: when this machine IS a member, this machine's config names it, so
// the writer reaches this project's own database. It is a variable because
// WU10's refusals are tested with an injected MemberOps -- the shape WU8's test
// uses -- and no test reaches a cloud.
var installationMemberOps = func(lc *localcfg.Config) workspace.MemberOps {
	return newWorkspaceMemberOpsFor(lc)
}

// installationMemberTarget is THIS machine's own project as C2 names a member:
// the config's GCP project, and its Firebase project when that is one of its
// own (F2, R10). An empty Firebase is C2's own spelling for the two being one
// project, which the writer would otherwise read as a second project's read.
func installationMemberTarget(lc *localcfg.Config) workspace.MemberTarget {
	m := workspace.MemberTarget{Project: lc.GCPProject}
	if lc.Budget != nil {
		m.Firebase = lc.Budget.FirebaseProject
	}
	if m.Firebase == m.Project {
		m.Firebase = ""
	}
	return m
}

// installationMemberLinked reports whether THIS machine's project is a linked
// member of a workspace: its config carries the membership `workspace project
// link` wrote (workspaceMember), and its own database carries the workspace's
// member list (C2's ReadMirror, R11).
//
// A mirror that cannot be read is an error and never "not linked": the read is
// what decides whether a door is refused, so failing it open would leave open
// the door a linked member's copy of the list exists to close. (D2813's mirror
// is ADVISORY against a rewritten list -- a member's own admins hold their
// database's write, and drift is the fence -- and advisory is not "skip the
// read that tells whether a member list is there at all".)
func installationMemberLinked(ctx context.Context, lc *localcfg.Config) (bool, error) {
	if !workspaceMember(lc) {
		return false, nil
	}
	mirror, err := installationMemberOps(lc).ReadMirror(ctx, installationMemberTarget(lc))
	if err != nil {
		return false, err
	}
	return mirror.Found, nil
}

// installationMemberRefusal refuses one of this machine's own doors on a linked
// member, naming the workspace command that replaces it. past is the act the
// sentence reports as not done ("written", "offboarded", "folded into this
// installation's roster") and door is the workspace command, spelled with its
// arguments, that the person runs instead.
//
// It is a no-op for every other project, which is the whole of "on an unlinked
// member, and on any other project, nothing changes": a config that carries no
// membership half is not a member, and a member whose copy of the workspace's
// member list is absent is one that is not linked -- D2819's opt-in, whose
// installation-level commands stay as they are.
func installationMemberRefusal(ctx context.Context, lc *localcfg.Config, past, door string) error {
	if lc == nil {
		return nil
	}
	linked, err := installationMemberLinked(ctx, lc)
	if err != nil {
		return remote(fmt.Errorf("nothing was %s: %s is a workspace member, and whether the workspace holds it is read from its own copy of the workspace's member list at %s, which could not be read -- so the door is refused rather than left open on a member: %w",
			past, safetext.Field(lc.Name), workspace.PathMemberMirror, err))
	}
	if !linked {
		return nil
	}
	return userErr("nothing was %s: %s is a linked member of workspace %s -- its own config carries the membership and its database carries the workspace's member list -- so a member's people are the workspace's record, and this installation-level door is refused (D2813, R11, D2819). Run %s instead: the workspace's own door is what writes a member's record, and this member's own `%s update` is what applies it. A member that has been unlinked keeps this copy of the list, and this refusal with it, until the workspace's own owner detaches the project from the workspace with `%s workspace project rm PROJECT` (D2822) -- the detach that takes the workspace's records back out of this database, and the way out if the workspace's own door answers that it does not hold this member",
		past, safetext.Field(lc.Name), safetext.Field(workspaceNameOf(lc)), door, selfCommand(), selfCommand())
}

// installationMemberDoor is the workspace command an installation-level door's
// refusal names (D2813, R12): the same verb where the workspace has one, and the
// workspace's own roster door where it does not -- a member's offboarding is
// `workspace user rm` (D2802). add and rm name two commands because the
// workspace splits what they do in one: admitting a person to the workspace
// (`workspace user add|rm`) and writing their roles in a member
// (`workspace user grant|revoke`) are separate acts there (workspace_user.go).
func installationMemberDoor(verb string) string {
	door := func(cmd string) string { return "`" + selfCommand() + " " + cmd + "`" }
	switch verb {
	case "add":
		return door("workspace user add ADDRESS") + ", then " + door("workspace user grant ADDRESS PROJECT ROLE")
	case "rm":
		return door("workspace user revoke ADDRESS PROJECT ROLE") + ", then " + door("workspace user rm ADDRESS")
	case "offboard":
		return door("workspace user rm ADDRESS")
	default: // grant and revoke, and the fold of --operator/--admin/--budget-admin
		return door("workspace user " + verb + " ADDRESS PROJECT ROLE")
	}
}

// fugaro user is a front for the installation's two IAM lists — F42's word
// for it: the lists exist, and `fugaro setup --operator/--admin` already
// replaces a whole one, so this command is the way to change ONE member of
// one of them without holding the other members in a command line. It is the
// interim of D627: the roles themselves (E0, E4 onward) come later and are a
// live claim checked by a security service; until then an operator or an
// admin is an IAM member on the installation's own roles.
//
// What it is, stated rather than implied:
//
//   - It changes the LOCAL config's `terraform.operators` /
//     `terraform.admins` and nothing else. Those lists are what an
//     admin's `fugaro update` applies to the installation, so the change
//     takes effect then and not here. Nothing is applied, no IAM grant is
//     written and no invitation is sent: the command prints the invite for a
//     person to paste, which is the spec's rule (the CLI sends no email by
//     default).
//
//     Since the roles node exists (RS3, D1581) those two keys are DERIVED:
//     the node is what an installation's roles are, a converge reads it and
//     writes the lists it says, and a member written here alone therefore
//     loses the role in that machine's next update, which says so
//     (update_access.go's accessDropped). The door that writes the roles,
//     `fugaro setup --operator/--admin`, names a whole list at a time, and
//     the scoped per-member door is the roles release's own command.
//   - It writes `user:` members and nothing else. The operator and admin
//     roles carry the token signer's own `token_minter` role (F44), and
//     localcfg's member rule admits `domain:` for these two lists — so a
//     `domain:` member would hand a whole domain the right to mint an
//     operator's identity, which is F42's first trap. `fugaro setup
//     --operator` can still write one (it is the owner's whole-list door,
//     with the confirmation that goes with it); this command refuses, which
//     is what lets a member be added here without reading the rest of the
//     list.
//   - It refuses a stale local list before it writes. The lists live in each
//     admin's own local config (the `terraform` block is not in the shared
//     config), so one admin's list that predates a member another admin
//     added would — on the next `fugaro update` — silently revoke that
//     member, and an add written from the stale list would do it in the same
//     breath. The two lists are therefore read back from the installation's
//     own outputs first, and a config that disagrees with them is refused
//     with the command that settles it (F42's second trap).
//   - It refuses in a coding agent's session, the way `fugaro allow-delete`
//     does: an agent holds the admin's credentials and could write the
//     config file itself, so the refusal is a speed bump (SECURITY.md's
//     Owner/Editor bypass) and not a boundary.
//
// It is registered on the root (root.go), and the working skill and the
// generated CLI reference name it.

// userListSource is what every refusal and every listing of this command says about
// where the lists live, so the sentence cannot drift between them.
const userListSource = "terraform.operators and terraform.admins in this machine's own project config"

// userInstallLine is the one install line the invite carries, the same one the
// README and the console show.
const userInstallLine = "brew install dimipaun/tap/fugaro"

// newUserCmd is `fugaro user`.
func newUserCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Grant, revoke and list the installation's roles, and its two IAM lists",
		Long: `Grant a person a role at a scope, take one away, and list who holds what.

grant and revoke are the roles model's own door: one person, one role and the
scope the role is held at, written into the installation's grants node at
` + accesslib.PathNode + `. That node is the installation's record of who may do
what, and its next fugaro update derives the installation's IAM lists from it.
The command reads the node with its ETag, judges the change (a grant is a
subset of the grantor's own scope, a revoke needs admin at a scope covering
the pair, and the installation keeps at least one project admin), and writes
conditionally on that ETag, so a change another admin made in the meantime is
re-read rather than overwritten. Writing the node needs
roles/firebasedatabase.admin, which the project's owners, editors and
terraform.budget_admins hold.

ls lists the stored pairs, the repositories a pattern matches among those this
machine knows, and — with --repo — the role each person holds in one
repository.

add and rm are the older door, and they change THIS MACHINE's own copy of the
two IAM lists — ` + userListSource + `. They are what an installation
with no Firebase budget backend has: there is no grants node there, so the two
lists are the roles. Where the roles are in a node, updates read it and not
these lists: add names the grant to run, and rm refuses, naming the revoke.

Every member every subcommand writes is one person, written as user:<email>:
domain:, group:, serviceAccount:, allUsers, allAuthenticatedUsers and
wildcards are refused (reconciliation F42 — the operator and admin roles carry
the token signer's own role, so a domain: member would grant a whole domain the
right to mint an operator's identity, and a grant cannot be matched against a
caller the CLI cannot read). fugaro setup --operator/--admin remains the door
for a whole list, group members included.

add and rm read the installation's own outputs first and refuse when they
disagree with this machine's config: a list written here replaces the
installation's on the next fugaro update, so a config that has not seen the
members another admin added would drop them.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newUserLsCmd(), newUserGrantCmd(), newUserRevokeCmd(), newUserAddCmd(), newUserRmCmd(), newUserOffboardCmd(), newUserOnboardingCmd())
	return cmd
}

// newUserAddCmd is `fugaro user add MEMBER --role operator|admin`.
func newUserAddCmd() *cobra.Command {
	return newUserEditCmd("add MEMBER", "Add a person to the installation's operators or admins", true)
}

// newUserRmCmd is `fugaro user rm MEMBER --role operator|admin`.
func newUserRmCmd() *cobra.Command {
	return newUserEditCmd("rm MEMBER", "Remove a person from the installation's operators or admins", false)
}

// newUserEditCmd builds add and rm: one member, one list, one direction.
func newUserEditCmd(use, short string, add bool) *cobra.Command {
	var o cloudOptions
	var role string
	// The two share every sentence but one: the invite is add's alone, and a
	// paragraph of rm's own would be a claim about the other subcommand.
	long := `Change one member of one of the installation's two IAM lists: ` + userListSource + `.

The member is added to, or removed from, the list --role names, and the other
list is left exactly as it is. --role is required and has no default: adding
someone to the wrong list is a grant, and a default would decide that for the
person typing.

Both subcommands read the installation's own outputs before they write and
refuse when they disagree with this machine's config, because this machine's
lists are what the next fugaro update applies: a config that predates a member
another admin added would revoke that member. The refusal names the list
that differs and the command that settles it (fugaro update).

With a Firebase budget, updates read the roster instead of these lists: use
fugaro user grant and fugaro user revoke there.
`
	if add {
		long += `
Where these lists decide, it prints an invite naming the project, the install line and the fact that the
repository's fugaro.yaml names the project, to paste wherever the person will
read it: no email is sent.
`
	}
	if !add {
		long += `
It also takes the member's IAM roles from Fugaro on the installation's project at
once, which needs a project Owner. A role granted by hand stays.
`
	}
	long += `
Run it in your own terminal, with your own credentials. A coding agent's
session is refused.`
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return userEdit(cmd, o, role, args[0], add)
		},
	}
	addCloudFlags(cmd, &o)
	cmd.Flags().StringVar(&role, "role", "", "which list to change: operator or admin (required)")
	return cmd
}

// userRole is --role's value: which of the installation's two lists a member
// is added to or removed from.
type userRole string

const (
	userOperatorRole userRole = "operator"
	userAdminRole    userRole = "admin"
)

// userRoleFlag parses --role. "" is the flag not being passed, which is
// refused rather than defaulted: there is no safe default between the two.
func userRoleFlag(s string) (userRole, error) {
	switch userRole(s) {
	case userOperatorRole, userAdminRole:
		return userRole(s), nil
	case "":
		return "", userErr("--role is required: operator or admin (it names which of the installation's two lists this changes, and neither is the default)")
	default:
		return "", userErr("--role %q must be operator or admin", safetext.Field(s))
	}
}

// members is the list this role names, as the config holds it now.
func (r userRole) members(lc *localcfg.Config) []string {
	if r == userAdminRole {
		return lc.Terraform.Admins
	}
	return lc.Terraform.Operators
}

// set writes list as this role's list in next.
func (r userRole) set(next *localcfg.Config, list []string) {
	if r == userAdminRole {
		next.Terraform.Admins = list
		return
	}
	next.Terraform.Operators = list
}

// holds reports whether member is on this role's list, read off the same two
// member predicates every other caller places an identity with
// (roles.go). It decides what to print and whether anything is written; it
// grants nothing.
func (r userRole) holds(member string, lc *localcfg.Config) bool {
	if r == userAdminRole {
		return adminMember(member, lc.Terraform.Admins)
	}
	return operatorMember(member, lc.Terraform.Operators)
}

// userMember validates the MEMBER argument and is the command's ONE rule about
// what a member may be: one person, user:<email>, and nothing else.
//
// The list here is localcfg's member rule minus everything that is not one
// person — and localcfg's rule is deliberately NOT the check, because it
// admits `domain:` for these two lists while its own budget_admins refuses it
// (F42): a domain: member would give every account in a domain the operator
// and admin roles, the token signer's role among them (F44). group: and
// serviceAccount: are refused for the same reason at this door — a group's
// membership is not visible here at all, and an account is not a person. The
// refusal is by the prefix as it is written, so a mixed-case Domain: is not a
// member of this command's either, and whitespace around it is refused rather
// than trimmed: what is written is what an apply would read, and a member that
// only equals user:<email> after being trimmed would be recorded as something
// else.
func userMember(m string) (string, error) {
	refuse := func(why string) (string, error) {
		return "", userErr("a member is one person as user:<email> (%s): domain:, group:, serviceAccount:, allUsers, allAuthenticatedUsers and wildcards are refused, because the operator and admin roles carry the token signer's own role (finding F42); fugaro setup --operator/--admin is the door for a whole list", why)
	}
	switch {
	case m != strings.TrimSpace(m):
		return refuse("what was passed has whitespace around it")
	case !strings.HasPrefix(m, "user:"):
		return refuse(fmt.Sprintf("%s is not written as user:<email>", safetext.Field(m)))
	}
	addr := strings.TrimPrefix(m, "user:")
	switch {
	case addr == "" || !strings.Contains(addr, "@"):
		return refuse(fmt.Sprintf("%s names no address", safetext.Field(m)))
	case strings.ContainsAny(addr, "*?[] \t\r\n"):
		return refuse(fmt.Sprintf("%s is not one address", safetext.Field(m)))
	}
	return m, nil
}

// sameUserMemberFold reports whether two member texts name the same person,
// comparing the address with its case folded.
//
// It is the self-removal guard's own comparison and nothing else — a local-CLI
// guard, not the rule the lists are read or written by: roles.go places an
// identity on these lists exactly (operatorMember, meMember), and which members
// a list holds, what a change writes and what an apply grants are unchanged. The
// guard is the one reader that cannot afford the exact spelling, because the
// person it is about is spelled once by the machine that typed their identity
// and once by the member IAM handed back. The empty member is on no list and
// equals nothing here: meMember answers it for an identity that cannot be told,
// and reading that as "not the caller" is what the guard exists to prevent.
func sameUserMemberFold(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(a, b)
}

// userLocalConfig refuses a selection that has no file to write: a shared
// config carries no terraform block (F42), so its two "lists" are empty and
// would be a lie, and a change has nowhere to go.
func userLocalConfig(sel localcfg.Selection, lc *localcfg.Config) error {
	if sel.Path == "" {
		return userErr("fugaro user reads %s, and this machine has none: project %s was selected from the shared config (it carries no terraform block); run fugaro setup on this machine first", userListSource, safetext.Field(sel.Name))
	}
	if lc == nil {
		return userErr("no project config was read")
	}
	return nil
}

// userEdit is add and rm's body: one member, one list, one direction.
func userEdit(cmd *cobra.Command, o cloudOptions, role, member string, add bool) error {
	ctx := cmd.Context()
	// Before anything is read, and before the member is even looked at: the
	// refusal is about who is running, which allow_delete.go decides the same
	// way for the same reason — a coding agent's session holds the admin's
	// credentials and can write the config file directly.
	if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
		return userErr("nothing was written: fugaro user add and rm change the installation's operator and admin lists, which grant the roles a run is launched and a repository onboarded with, so they are run by a person at their own terminal: %s", initflow.AgentRefusal(m))
	}
	// GODEBUG=http2debug makes Go print HTTP requests with their credentials
	// to stderr, and it is read before main runs (refuseHTTP2Debug). This
	// command opens the cloud's own read of the installation's outputs.
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	r, err := userRoleFlag(role)
	if err != nil {
		return err
	}
	who, err := userMember(member)
	if err != nil {
		return err
	}
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		return err
	}
	if err := userLocalConfig(sel, lc); err != nil {
		return err
	}
	// Before the file is read and before the installation's own outputs are:
	// on a linked member this door does not exist, and nothing this command
	// would read changes that (WU10, D2813, R11).
	verb := "rm"
	if add {
		verb = "add"
	}
	if err := installationMemberRefusal(ctx, lc, "written", installationMemberDoor(verb)); err != nil {
		return err
	}
	old, err := localcfg.ReadConfigFile(sel.Path)
	if err != nil {
		return userErr("reading the project config: %v", err)
	}
	// The config as its own file writes it, not the selection's copy: the
	// selection has this invocation's --region applied to it (selectProject →
	// announce → localcfg.Config.Override), so a document marshalled from it
	// would make an ephemeral --region the installation's own region on disk,
	// and the next fugaro update would apply it to every resource of the
	// project — a change to far more than the two lists this command is for.
	// --gcp-project needs no such care: Override refuses one that is not the
	// config's own. (restore.go's planConfig writes from the file for the same
	// reason.)
	onDisk, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("the project config %s: %v", safetext.Field(sel.Path), err)
	}
	config := " --project " + shellword.Quote(onDisk.Name)
	if p, err := localcfg.ProjectPath(os.Getenv, onDisk.Name); err != nil || p != sel.Path {
		config = " --config " + shellword.Quote(sel.Path)
	}
	roster, unread := updateReadsRoster(ctx, lc)
	if unread && !add {
		return userErr("the roster is unreadable: remove %s from %s's IAM by hand, then run `%s user revoke%s %s --role %s --scope project` once it reads",
			safetext.Field(who), safetext.Field(lc.GCPProject), selfCommand(), config, shellword.Quote(who), r)
	}
	if roster && !add {
		// The grant would stay in the node, and the next update would apply it.
		return userErr("nothing was written: updates read the roster, not this config. Run `%s user revoke%s %s --role %s --scope project`",
			selfCommand(), config, shellword.Quote(who), r)
	}
	outs, err := userOutputs(ctx, cmd, lc)
	if err != nil {
		return err
	}
	if err := userFresh(onDisk, outs, config, func() bool { return roster }); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	nameGrant := func() {
		fmt.Fprintf(w, "%s is in this config, but updates read the roster: run `%s user grant%s %s --role %s --scope project`, which replaces their role there\n",
			safetext.Field(who), selfCommand(), config, shellword.Quote(who), r)
	}
	if add && roster && r == userOperatorRole && userAdminRole.holds(who, onDisk) {
		// The grant would replace their admin role with the lower one.
		fmt.Fprintf(w, "this config lists %s as an admin of %s, which covers operator; nothing was written\n", safetext.Field(who), safetext.Field(lc.Name))
		return nil
	}
	if r.holds(who, onDisk) == add {
		if roster {
			// This config may still list someone revoked since the last update.
			nameGrant()
			return nil
		}
		// Nothing to do, and nothing is written: adding a member the list
		// already holds must not reorder or duplicate it, and removing one it
		// does not hold must not touch the file at all. The next fugaro
		// update applies the list as it is.
		fmt.Fprintf(w, "%s is %s %s of %s; nothing was written\n", safetext.Field(who), userAlready(add), r.phrase(), safetext.Field(lc.Name))
		return nil
	}
	next := *onDisk
	list := slices.Clone(r.members(onDisk))
	if add {
		list = append(list, who)
	} else {
		list = slices.DeleteFunc(list, func(m string) bool { return m == who })
	}
	// Removing yourself from the admins is refused, and refused before the
	// last-admin check below: a caller who is the only admin is told they
	// cannot take themselves off the list rather than that the list would be
	// left empty, because somebody else removing them is the way out of both
	// and the count is a consequence of whose member this is. meMember turns the
	// identity into the member text the two lists hold (roles.go), and the two
	// spellings it puts side by side come from different hands: this
	// invocation's identity keeps the case its owner typed (`user:` in the
	// config, else git config user.email), while a list written from the
	// members IAM hands back is lower-cased. An address's case is not part of
	// who it is, so both sides are placed with the case folded
	// (sameUserMemberFold) — a guard that read Person-1@Example.test and
	// user:person-1@example.test as two people would let an admin remove
	// themselves from the one list that is who can be told to settle the
	// installation. An identity lc.Me cannot tell is refused below rather than
	// placed: the empty member it would answer is on no list, so reading its
	// error as "not the caller" is what let an admin remove themselves.
	if !add && r == userAdminRole {
		// An identity that cannot be read is refused rather than treated as
		// the empty member: the empty member is on no list (meMember), so the
		// guard below would let the caller's own member go — an admin
		// removing themselves is exactly what this refusal exists to stop.
		me, err := lc.Me(ctx)
		if err != nil {
			return userErr("nothing was written: fugaro user rm cannot tell whether %s is the identity this invocation is running as, because %v (set user in the local config %s, or git config user.email, and rerun this). An admin must not remove themselves from %s — the admins list is who can be told to settle the installation — so with the identity unread the removal is refused rather than compared against a member that is on no list",
				safetext.Field(who), err, safetext.Field(sel.Path), safetext.Field(onDisk.Name))
		}
		caller := meMember(me)
		if slices.ContainsFunc(lc.Terraform.Admins, func(m string) bool { return sameUserMemberFold(m, caller) }) && sameUserMemberFold(who, caller) {
			return userErr("you cannot remove yourself from the admins of %s: %s is the identity this invocation is running as, and the admins list is who can be told to settle the installation — run its update, add a member, read its budget — so another admin has to remove you, or a project Owner from outside the list: nothing was written",
				safetext.Field(onDisk.Name), safetext.Field(who))
		}
	}
	// The last admin is refused: the admins list is who can be told to
	// settle an installation — run its update, add a member, read its budget —
	// and a machine's next fugaro update would apply an empty one, dropping
	// the admin bindings of everyone who was on it. A project Owner can put
	// that right from outside, which is why this is a refusal and not a
	// break-glass (the operators list may be emptied: an installation with no
	// operator cannot start a run, which its admin can put right here).
	if !add && r == userAdminRole && len(list) == 0 {
		return userErr("removing %s would leave %s with no admin at all: it is the only member of this machine's terraform.admins, and the next fugaro update would apply an empty list and drop every admin binding, so the people it lists would have to be restored by a project Owner from outside. Add the admin who is to take over first, then remove %s: nothing was written",
			safetext.Field(who), safetext.Field(onDisk.Name), safetext.Field(who))
	}
	r.set(&next, list)
	if !add {
		// The IAM half first, and before the file is written (DG5, D3454): the
		// member loses the cloud access the lists grant them now rather than at
		// the next fugaro update. A re-run after a failure between the two halves
		// converges — the revoke is a removal, so the second run finds nothing
		// left to take and goes on to write. No roster records it: this line is
		// reached only where there is none, or the database is another's.
		revoked, kept, err := revokeMemberGrants(ctx, lc, who, false)
		if err != nil {
			return err
		}
		printRevokedIAM(w, lc, who, revoked, kept)
	}
	if err := userSave(w, sel.Path, old, &next); err != nil {
		return err
	}
	if !add {
		fmt.Fprintf(w, "%s is no longer %s of %s; the change takes effect on the operator's next fugaro update: nothing was applied here, and no email is sent\n", safetext.Field(who), r.phrase(), safetext.Field(lc.Name))
		return nil
	}
	if roster {
		nameGrant()
		return nil
	}
	fmt.Fprintf(w, "%s is now %s of %s\n", safetext.Field(who), r.phrase(), safetext.Field(lc.Name))
	userInvite(w, who, lc)
	fmt.Fprintf(w, "the change takes effect on the operator's next fugaro update: nothing was applied here, and no email is sent\n")
	return nil
}

// phrase is this role with its article, because the sentences this command
// prints name it: "a operator" is not one of them.
func (r userRole) phrase() string {
	if r == userAdminRole {
		return "an admin"
	}
	return "an operator"
}

// userAlready is the word the two do-nothing answers share.
func userAlready(add bool) string {
	if add {
		return "already"
	}
	return "not"
}

// userOutputs is the installation's own outputs: launchers, operators, the
// project name and the rest, read back from its state. It is the read
// init_new_machine.go's new-machine path makes of the same outputs, outside
// the converge: installationOutputs prepares a workdir of its own for the
// installation root, inits it and reads it, leaving the installation's own
// workdir as it is. The Terraform calls are init, show -json and output and
// nothing else — no plan and no apply — and no IAM member is written: the
// lists this command edits are the local config's.
func userOutputs(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config) (infra.InstallationOutputs, error) {
	// The state bucket's name is the spec's to resolve (infra.Installation:
	// the flag, the config's own terraform.state_bucket, else the default),
	// so the one place that answers for it is asked rather than a default
	// spelled again here.
	//
	// installSpec and not installOptions: this is the door's own composition,
	// and a config that can no longer compose the job of a default profile the
	// installation holds refuses installOptions whole — with the
	// two-GitHub-Apps message, whose remedy is a hand edit of fugaro.yaml. That
	// is not a state add and rm may be unable to read in: the lists they edit
	// are this machine's file's and no job is planned here, and the run an
	// operator would have to fix first (`fugaro update`) converges in that same
	// state, by the carry heldDefaultProfiles answers it.
	r := &initRun{cmd: cmd, o: &initOptions{door: "user"}, w: cmd.ErrOrStderr()}
	spec, err := installOptions(r.o, lc)
	if err != nil {
		return infra.InstallationOutputs{}, initErr(err)
	}
	bin, err := r.checkEnv(lc)
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	return r.installationOutputs(ctx, lc, bin, spec.StateBucket)
}

// userFresh refuses a local config whose two lists are not what the
// installation's outputs say, and names the list that differs and the command
// that settles it.
//
// The comparison is the members, not their order: a list is a set of grants,
// and a config that holds the same members in another order is not stale. A
// member repeated in one of them is a difference — nothing writes a duplicate,
// so one is a hand-edited file's and is refused rather than silently
// normalised.
//
// Why refuse at all: this machine's lists are what its operator's next
// `fugaro update` applies, so a change written from a list that predates
// another operator's member would revoke that member in the same apply, and
// nothing in the outputs would have said so (F42). So would a plain update run
// to settle it, where there is no grants node: the command named keeps them.
//
// config is the flag that selects this config, and reads whether the update
// takes people from the grants node; it is asked only of a stale config.
func userFresh(lc *localcfg.Config, outs infra.InstallationOutputs, config string, reads func() bool) error {
	// The outputs' launchers hold every admin too, and the config's operators need
	// not: one this machine lists as an admin is no difference.
	operators := slices.Clone(lc.Terraform.Operators)
	for _, m := range lc.Terraform.Admins {
		if slices.Contains(outs.Launchers, m) && !slices.Contains(operators, m) {
			operators = append(operators, m)
		}
	}
	for _, l := range []struct {
		name                  string
		config, local, remote []string
	}{
		{"operators", lc.Terraform.Operators, operators, outs.Launchers},
		{"admins", lc.Terraform.Admins, lc.Terraform.Admins, outs.Operators},
	} {
		if sameUserMembers(l.local, l.remote) {
			continue
		}
		if reads() {
			// The update takes people from the grants node, whose list may be newer
			// than the outputs named here.
			return userErr("this config's %s are %s; the installation's are %s: run `%s update%s` first, then rerun this",
				l.name, safetext.FieldListLine(l.config), safetext.FieldListLine(l.remote), selfCommand(), config)
		}
		return userErr("this config's %s are %s; the installation's are %s. Run `%s` to keep those (a plain fugaro update applies this config's), then rerun",
			l.name, safetext.FieldListLine(l.config), safetext.FieldListLine(l.remote), userKeepInstalled(config, outs))
	}
	return nil
}

// updateReadsRoster is whether fugaro update leaves this machine's people alone:
// it reads them from the grants node, or, with the node out of reach, from the
// installation. It reads neither for a database it does not take as its own.
// unread is the second case, where no command can change the node either.
func updateReadsRoster(ctx context.Context, lc *localcfg.Config) (reads, unread bool) {
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return false, false
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return true, true
	}
	why, err := budgetDBUnadoptedErr(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "", "")
	unread = rosterOutage(err)
	return why == "" || unread, unread
}

// userKeepInstalled is the update that applies the lists the installation
// already has, which brings this config up to date and changes nobody's roles.
func userKeepInstalled(config string, outs infra.InstallationOutputs) string {
	line := selfCommand() + " update" + config
	operators := operatorsAlone(outs)
	if len(operators) == 0 {
		operators = outs.Launchers // with no --operator the update takes this config's
	}
	for _, m := range operators {
		line += " --operator " + shellword.Quote(m)
	}
	for _, m := range outs.Operators {
		line += " --admin " + shellword.Quote(m)
	}
	return line
}

// sameUserMembers reports whether two member lists hold the same members. The
// order does not matter (a list is a set of grants) and a repeat does.
func sameUserMembers(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// userSave writes next over the project config at path, after the config's own
// validation accepts it, and backs the file it replaces up the way every other
// writer of this file does (writeLocalConfig): this machine's lists are the
// only copy of what the next apply will write.
func userSave(w io.Writer, path string, _ []byte, next *localcfg.Config) error {
	data, err := next.Marshal()
	if err != nil {
		return err
	}
	// The config's own rules run on the document that is about to be written,
	// so a member the file's own validation refuses fails here instead of
	// being written.
	if _, err := localcfg.Parse(data); err != nil {
		return userErr("the new project config: %v", err)
	}
	backup, err := backupConfigFile(path, time.Now())
	if err != nil {
		return userErr("backing up the project config: %v", err)
	}
	if err := localcfg.WriteConfigFile(path, data); err != nil {
		return userErr("writing the project config: %v", err)
	}
	fmt.Fprintf(w, "wrote %s (the old file is at %s)\n", safetext.Field(path), safetext.Field(backup))
	return nil
}

// userInvite prints what the operator pastes to the person who was added: the
// project's name, the install line, and the fact that the checkout needs no
// setup — the repository's fugaro.yaml names the project. No email is sent and
// nothing else is carried: no address is minted here, no token, no key and no
// secret is part of the invitation (the person's own fugaro session is what
// their machine holds, not this text).
func userInvite(w io.Writer, who string, lc *localcfg.Config) {
	fmt.Fprintf(w, "invite for %s, to paste wherever they will read it (no email is sent):\n", safetext.Field(who))
	fmt.Fprintf(w, "  project: %s\n", safetext.Field(lc.Name))
	fmt.Fprintf(w, "  install: %s\n", userInstallLine)
	fmt.Fprintf(w, "  the repository's fugaro.yaml names the project; no setup is needed\n")
}

// printUserLists prints the two lists of this machine's own config, as they are
// written there now. It is the listing of an installation with no grants node —
// no Firebase budget backend, so nothing has migrated them and nothing derives
// them (RS3's accessNoBackend) — and `fugaro user ls` on such an installation
// prints it: the roles are these two lists there, and a listing that answered
// "the node holds nothing" would be a lie about who may do what.
func printUserLists(w io.Writer, lc *localcfg.Config) error {
	for _, l := range []struct {
		name    string
		members []string
	}{
		{"operators", lc.Terraform.Operators},
		{"admins", lc.Terraform.Admins},
	} {
		fmt.Fprintf(w, "%s of %s (%d), as this machine's config lists them:\n", l.name, safetext.Field(lc.Name), len(l.members))
		for _, m := range l.members {
			fmt.Fprintf(w, "  %s\n", pluginwire.Printable(m))
		}
	}
	return nil
}

// userMembers is a list as the document carries it: never nil, and every
// member escaped the way this program prints a value it did not write (the
// lists come out of the installation's state and out of a file on this
// machine, neither of which this process wrote).
func userMembers(list []string) []string {
	out := make([]string, 0, len(list))
	for _, m := range list {
		out = append(out, pluginwire.Printable(m))
	}
	return out
}

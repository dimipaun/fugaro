package cli

// user_revoke.go is the membership commands' own half of the ground-rules
// deletion gating (DG5, D3454): the commands that take a person's membership
// away revoke the IAM grants they can reach AT ONCE, IAM first and the list or
// roster edit second, and record the person's removal in the roster so that a
// later `fugaro update` admits the removal of any grant the command could not
// reach.
//
// WHY THE COMMANDS AND NOT `update`. The lists these commands edit are what a
// machine's next `fugaro update` applies, and the grants node is what an
// update derives them from: a person removed from either is, until that update
// runs, still bound in IAM. D3454 answers that the removal is the command's
// act, made from the credentials it already holds, so a person taken off the
// installation loses their cloud access now rather than at the next converge.
// The roster's record is the second half of that answer: a grant the command
// cannot reach — a removed workspace admin's grants on the member projects the
// workspace holds (D2818), which no workspace command reaches — is removed by
// the owning member's own `update`, and only because the record says the
// removal was intended.
//
// THE RECORD IS A SIBLING NODE OF THE ROSTER. It sits at PathRemoved, beside
// access.PathNode and access.PathMigrated, under the same fence config/admin
// carries (read and write denied to every client token, reached over IAM), and
// it holds the `user:<address>` members that have been removed, each in the
// spelling access.Member gives it: offboarding, a revoke, a demoting grant and
// every workspace write that lowers a member's roster (WriteGrants) write it, and
// `fugaro user rm` does not, because it changes nothing where there
// is a roster. The READERS make one address one person, and every one of them
// folds the case (RemovalRecorded, dropMemberFromBindings).
// `fugaro update` reads it when a plan removes a person's grant (removedPeople).
// It is the one thing DG0's classifier reads as `people []string`: an IAM removal
// of a person's grant is admitted only when the record names that person, and
// refused in one line naming the command to re-run otherwise.
//
// WHAT IS TAKEN. A change of role takes the project roles Fugaro grants
// (tf.PersonProjectRoles) and leaves one granted by hand, such as roles/owner,
// which no update would put back; the command names what stays. Offboarding takes
// every binding that names the person.
//
// WHAT IS REACHED, AND WHAT IS NOT. A command revokes a person's grants on the
// project ITS OWN CONFIG names — the installation for `fugaro user …`, the
// workspace for its own admin binding (`Authority.RemoveAdmin`). A member
// project's IAM is nobody else's to write (D2801, D2818): the workspace records
// the removal and the member's own update applies it. An installation with no
// Resource Manager endpoint to reach (a hermetic fake, or a project with no
// cloud behind it) revokes nothing and says so by making no call.
//
// A RE-RUN CONVERGES. The IAM write is a removal, so a second run finds nothing
// to take away and the node write proceeds: a command that failed between the
// two (the ignition revoked, the list or roster edit not yet written) is finished
// by running the same command again.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

// PathRemoved is where a project's roster records the people it has removed: a
// sibling of access.PathNode and access.PathMigrated, in the same document as
// neither. DG0's classifier reads it as the `people` a person's grant removal is
// admitted against (DG5, D3454).
const PathRemoved = "config/admin/access_removed"

// removalRecordAttempts bounds one write of the record (F23's rule, the one
// every conditional write of the roster family takes): a node that moved under
// this writer costs a re-read and a re-judgement, and a node that keeps moving
// is a busier installation than one command should wait out.
const removalRecordAttempts = 3

// removalDoc is the record's wire shape: one object with one `removed` array of
// `user:<address>` members, folded on read rather than written folded. The name
// is new (CLAUDE.md, "a field never changes meaning"): `removed` is neither
// `grants` nor `grants_removed`, and the record is its own node rather than a
// fourth field of the grants node, whose own reader refuses a document it does
// not know whole.
type removalDoc struct {
	Removed []string `json:"removed"`
}

// revokeMemberGrants is the IAM half: it removes one member from the bindings of
// the installation's own project policy, every one or only those of the roles
// Fugaro grants, and answers how many it changed and the roles it left. It is a variable because a test's own function stands here, so no
// test needs a live Resource Manager call — and a test that wants the real
// function drives it against internal/gcpfake (TestUserRmRevokesAtOnce).
var revokeMemberGrants = revokeMemberGrantsOn

// memberRevokeAtOnce is the one sequence every roster command runs, in the
// order the acceptance pins: the reachable IAM grants first, and the roster's
// record of the removal second. db is the roster the caller already opened, or
// nil and a client is made for it here when the installation has one; an
// installation with no database has no roster to record into and records nothing.
//
// The two halves are ordered so a partial failure leaves the safe state: an IAM
// grant revoked but not yet recorded means a re-run records it, and the record
// never names a person still bound (which would admit an unexplained removal).
//
// A failed record still answers what the IAM half took, for the caller to say.
func memberRevokeAtOnce(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, member string, every bool) (revoked int, kept []string, err error) {
	revoked, kept, err = revokeMemberGrants(ctx, lc, member, every)
	if err != nil {
		return 0, nil, err
	}
	return revoked, kept, recordMemberRemoval(ctx, lc, db, member)
}

// printRevokedIAM says what a change of role did to the member's own project
// roles: that Fugaro's went, and which others stay.
func printRevokedIAM(w io.Writer, lc *localcfg.Config, member string, revoked int, kept []string) {
	if revoked > 0 {
		fmt.Fprintf(w, "%s's IAM roles from Fugaro on %s were revoked\n", safetext.Field(member), safetext.Field(lc.Name))
	}
	if len(kept) > 0 {
		fmt.Fprintf(w, "%s keeps %s on %s, which Fugaro did not grant: remove it in IAM if they should go\n",
			safetext.Field(member), safetext.FieldListLine(kept), safetext.Field(lc.GCPProject))
	}
}

// recordMemberRemoval appends member to the installation's record of removed
// people, under the ETag the read carried (F23). A member already recorded is a
// no-op, so a re-run converges.
func recordMemberRemoval(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, member string) error {
	client, err := removalRecordClient(ctx, lc, db)
	if err != nil {
		return err
	}
	if client == nil {
		return nil
	}
	for attempt := 0; attempt < removalRecordAttempts; attempt++ {
		var doc removalDoc
		etag, _, err := client.GetETag(ctx, PathRemoved, &doc)
		if err != nil {
			return remote(fmt.Errorf("reading the removal record at %s: %w", PathRemoved, err))
		}
		if slices.ContainsFunc(doc.Removed, func(m string) bool { return strings.EqualFold(m, member) }) {
			return nil
		}
		doc.Removed = append(doc.Removed, member)
		slices.Sort(doc.Removed)
		err = client.PutIfMatch(ctx, PathRemoved, etag, doc)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, rtdb.ErrPrecondition):
			continue
		default:
			return remote(fmt.Errorf("recording %s's removal at %s: %w", safetext.Field(member), PathRemoved, err))
		}
	}
	return remote(fmt.Errorf("the removal record at %s moved under this writer %d times: run the command again", PathRemoved, removalRecordAttempts))
}

// removalRecordClient is the database the record is written through: the one the
// caller already holds, else a client of the installation's own budget database,
// else nil — a project with no Firebase backend has no roster node to record
// into and records nothing (an installation whose roles ARE its IAM lists).
func removalRecordClient(ctx context.Context, lc *localcfg.Config, db *rtdb.Client) (*rtdb.Client, error) {
	if db != nil {
		return db, nil
	}
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil, nil
	}
	return newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
}

// ReadRemoved is the roster's record of removed people, read off the database
// DG0's classifier reads it from. An absent node is no removal ever recorded,
// which is not an error.
func ReadRemoved(ctx context.Context, db *rtdb.Client) ([]string, error) {
	var doc removalDoc
	if _, _, err := db.GetETag(ctx, PathRemoved, &doc); err != nil {
		return nil, remote(fmt.Errorf("reading the removal record at %s: %w", PathRemoved, err))
	}
	return doc.Removed, nil
}

// RemovalRecorded reports whether the record names member, by the same folded
// comparison every reader of a member text uses. It is DG0's classifier's own
// rule: an IAM removal of a person's grant is admitted when this answers true,
// and refused otherwise.
func RemovalRecorded(removed []string, member string) bool {
	return slices.ContainsFunc(removed, func(m string) bool { return strings.EqualFold(m, member) })
}

// recordedRemovals is lc's own removal record, nil for an installation with no
// budget database. A database that is not this installation's records nothing about
// its people, so it is an error here and never read as this one's. A name the
// stored roster holds as a project admin was added back since: nothing removes them.
func recordedRemovals(ctx context.Context, lc *localcfg.Config) ([]string, error) {
	db, err := removalRecordClient(ctx, lc, nil)
	if err != nil || db == nil {
		return nil, err
	}
	if why, err := budgetDBUnadoptedErr(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "the removal record was not read", selfCommand()+" update"); err != nil {
		return nil, remote(err)
	} else if why != "" {
		return nil, userErr("%s", why)
	}
	removed, err := ReadRemoved(ctx, db)
	if err != nil {
		return nil, err
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return nil, remote(err)
	}
	return slices.DeleteFunc(removed, func(m string) bool {
		return slices.ContainsFunc(node.Grants, func(g accesslib.Grant) bool {
			return g.Scope.Kind == accesslib.ScopeProject && g.Role == accesslib.RoleAdmin && strings.EqualFold(g.User, m)
		})
	}), nil
}

// unrecordedPeople is the people whose IAM grants p removes and people, the
// removal record, does not name, in the plan's order. A replace is no removal: the
// person keeps the grant, so it stays with the guard.
func unrecordedPeople(p *tf.Plan, people []string) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		member := stringAttr(rc.Change.Before, "member")
		if !slices.Equal(rc.Change.Actions, []string{"delete"}) || !strings.HasSuffix(rc.Type, "_iam_member") || !isUserMember(member) ||
			tf.RemovalClass(rc, people) != tf.ClassIrreplaceable || slices.Contains(out, member) {
			continue
		}
		out = append(out, member)
	}
	return out
}

// removedPeople is the removal record as p is judged with it (tf.RemovalFacts):
// read only when p removes a person's grant, so an unreadable record stops no
// other update.
func (r *initRun) removedPeople(ctx context.Context, p *tf.Plan) ([]string, error) {
	members := unrecordedPeople(p, nil)
	if len(members) == 0 {
		return nil, nil
	}
	people, err := recordedRemovals(ctx, r.lc)
	if err != nil {
		return nil, &ExitError{Code: ExitCode(err), Err: fmt.Errorf("nothing was applied: the plan removes %s's grants, and the removal record is unreadable: %s",
			safetext.Field(members[0]), oneLineCLI(err.Error()))}
	}
	return people, nil
}

// unrecordedRefusal is the refusal of a plan stopped by nothing but people's
// grants nobody recorded removing, with the command that records it; nil for a
// plan refused for anything else as well, and in a door whose lists come from its
// own flags, where the member was left off one.
func (r *initRun) unrecordedRefusal(ctx context.Context, p *tf.Plan, facts tf.RemovalFacts) (error, string) {
	members := unrecordedPeople(p, facts.People)
	if len(members) == 0 || r.o.doorName() != updateDoor.name || tf.Guard(p, tf.RemovalFacts{People: slices.Concat(facts.People, members)}) != nil {
		return nil, ""
	}
	command := r.recordingCommand(ctx, members[0])
	if command == "" {
		return nil, ""
	}
	return UnexplainedGrantRemoval(command), command
}

// recordingCommand is the membership command that records member's removal: the
// revoke of the project role the roster still gives them, or the offboarding of
// somebody it was read and does not name at all. It is "" where neither is known
// to do only that: an offboarding also deletes the person's other grants and
// their stored secrets.
func (r *initRun) recordingCommand(ctx context.Context, member string) string {
	if linked, err := installationMemberLinked(ctx, r.lc); err != nil || linked {
		return ""
	}
	caller, err := userCallerLookup(ctx)
	if err != nil || accesslib.SameAddress(caller, member) {
		return ""
	}
	db, err := removalRecordClient(ctx, r.lc, nil)
	if err != nil || db == nil {
		return ""
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil || !node.Found {
		return ""
	}
	held := slices.DeleteFunc(node.Grants, func(g accesslib.Grant) bool { return !accesslib.SameAddress(g.User, member) })
	if len(held) == 0 {
		return selfCommand() + " user offboard " + shellword.Quote(strings.TrimPrefix(member, "user:")) + r.projectWords()
	}
	roles := projectRoles(held)
	if len(roles) == 0 {
		return ""
	}
	top := roles[0]
	for _, g := range roles {
		if g.Role.AtLeast(top.Role) {
			top = g
		}
	}
	if top.Role == accesslib.RoleViewer {
		return "" // it would take the role they still have
	}
	return fmt.Sprintf("%s user revoke %s --role %s --scope project", selfCommand(), shellword.Quote(top.User), top.Role) + r.projectWords()
}

// projectWords is what keeps a printed command on this run's project: the
// selection the run was given, or the project it resolved where another command
// could resolve a different one.
func (r *initRun) projectWords() string {
	words := ""
	if r.o.cloud.config != "" {
		words = " --config " + shellword.Quote(r.o.cloud.config)
	}
	names, err := localcfg.KnownProjects(os.Getenv)
	if r.o.cloud.project != "" || words == "" && (err != nil || len(names) > 1) {
		words += " --project " + shellword.Quote(r.projectName)
	}
	return words
}

// projectRoles is the grants an update derives IAM from (deriveAccess).
func projectRoles(grants []accesslib.Grant) []accesslib.Grant {
	return slices.DeleteFunc(slices.Clone(grants), func(g accesslib.Grant) bool {
		return g.Scope.Kind != accesslib.ScopeProject || !g.Role.Valid()
	})
}

// loweredMembers is who next leaves with less of a project role than held gives
// them, whose IAM grants the next update therefore removes.
func loweredMembers(held, next []accesslib.Grant) []string {
	var out []string
	for _, g := range projectRoles(held) {
		if !slices.ContainsFunc(projectRoles(next), func(n accesslib.Grant) bool {
			return accesslib.SameAddress(n.User, g.User) && n.Role.AtLeast(g.Role)
		}) {
			out = append(out, g.User)
		}
	}
	return out
}

// UnexplainedGrantRemoval is the refusal an update gives a person's IAM grant
// removal the roster does not record: one line, naming the command to re-run,
// because the removal is a membership command's act and an update that met one
// nobody made has no way to tell it from a mistake. The command names the person,
// and the step's own line is cut at the semicolon.
func UnexplainedGrantRemoval(command string) error {
	return userErr("unrecorded removal; if meant, run %s, then update", command)
}

// revokeMemberGrantsOn is the real IAM removal: it reads the project's policy at
// version 3 (so a conditional binding is not silently dropped from the answer),
// takes member out of the bindings, and writes the policy back conditionally on
// the ETag the read carried — so a policy another admin changed in the meantime
// is refused and the command can be run again rather than overwriting their
// change.
//
// A caller who may not read or write the policy, a budget admin say, is told who can.
//
// It answers 0 and no error when there is nothing to reach: a project with no
// name, a member that is not one, an installation whose only endpoints are
// hermetic fakes, and a policy that does not bind the member at all are all
// "nothing was revoked" rather than a failure.
func revokeMemberGrantsOn(ctx context.Context, lc *localcfg.Config, member string, every bool) (int, []string, error) {
	if lc == nil || lc.GCPProject == "" || member == "" {
		return 0, nil, nil
	}
	// A no_auth installation that names no Resource Manager endpoint has no cloud
	// to write the policy on at all; nothing is attempted (config_publish_managed.go's
	// own rule for the same reason).
	if lc.Endpoints.NoAuth && lc.Endpoints.ResourceManager == "" {
		return 0, nil, nil
	}
	fail := func(doing string, err error) (int, []string, error) {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusForbidden && !strings.Contains(ge.Body, "SERVICE_DISABLED") {
			return 0, nil, userErr("nothing was written: changing %s's IAM on %s needs a project Owner; ask one to run this command",
				safetext.Field(member), safetext.Field(lc.GCPProject))
		}
		return 0, nil, remote(fmt.Errorf("%s: %w", doing, err))
	}
	svc, err := crm.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.ResourceManager)...)
	if err != nil {
		return 0, nil, remote(fmt.Errorf("reaching %s's IAM policy: %w", safetext.Field(lc.GCPProject), err))
	}
	pol, err := svc.Projects.GetIamPolicy(lc.GCPProject, &crm.GetIamPolicyRequest{
		Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3},
	}).Context(ctx).Do()
	if err != nil {
		return fail("reading the IAM policy of "+safetext.Field(lc.GCPProject), err)
	}
	roles := tf.PersonProjectRoles(lc.GCPProject)
	next, revoked, kept := dropMemberFromBindings(pol.Bindings, member, func(role string) bool {
		return every || slices.Contains(roles, role)
	})
	if revoked == 0 {
		return 0, kept, nil
	}
	// The policy READ is what is written back, with the bindings replaced and
	// nothing else touched: SetIamPolicy replaces the whole policy, so a policy
	// built from the bindings alone would drop the policy's auditConfigs — the
	// services whose data-access logs the project logs (asserted by
	// TestUserRmKeepsTheProjectsAuditConfigs).
	pol.Bindings = next
	if _, err := svc.Projects.SetIamPolicy(lc.GCPProject, &crm.SetIamPolicyRequest{
		Policy: pol,
	}).Context(ctx).Do(); err != nil {
		return fail(fmt.Sprintf("revoking %s's IAM grants on %s", safetext.Field(member), safetext.Field(lc.GCPProject)), err)
	}
	return revoked, kept, nil
}

// dropMemberFromBindings is a policy without one member: the member is taken out
// of every binding that names them whose role takes answers true for, whatever its
// condition, and a binding left with nobody is dropped whole. kept is the roles
// that still name them; one held through a group names the group and is neither. The comparison folds case, because an address's case is not part of who
// it is (sameUserMemberFold's own reason) and IAM hands a member back in the
// spelling the grant was made with.
func dropMemberFromBindings(bindings []*crm.Binding, member string, takes func(role string) bool) (out []*crm.Binding, revoked int, kept []string) {
	out = make([]*crm.Binding, 0, len(bindings))
	for _, b := range bindings {
		stay := make([]string, 0, len(b.Members))
		for _, m := range b.Members {
			if strings.EqualFold(m, member) {
				if takes(b.Role) {
					revoked++
					continue
				}
				if !slices.Contains(kept, b.Role) {
					kept = append(kept, b.Role)
				}
			}
			stay = append(stay, m)
		}
		if len(stay) == 0 {
			continue
		}
		b.Members = stay
		out = append(out, b)
	}
	return out, revoked, kept
}

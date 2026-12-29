package cli

//fugaro:labels offboard

// `fugaro user offboard EMAIL` (DS2.4, D1935): the admin's command for taking
// one member off the installation — the roster drops every grant that names
// them, and the intake sweeps the prefix they stored.
//
// The rig is the installation's own config: the database is the RTDB fake (the
// roster is a node of it), the credentials service block is deployed (the
// intake's address is read out of it), and the one seam every intake call goes
// through is the fake beside it. No test reaches a database, a service or a
// credential.

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// offboardRig is one fixture installation: its database, and the member every
// invocation runs as.
type offboardRig struct {
	db *gcpfake.RTDB
}

// offboardAdmin is the address of the admin the fixture's roster holds: the
// caller every test offboards as, unless it is the point of the test that the
// caller is not one.
const offboardAdmin = "owner@example.com"

// offboardMemberAddress is the address of the member the fixture's roster
// holds and offboarding names.
const offboardMemberAddress = "member@example.com"

// newOffboardRig writes the project config the command reads and seeds the
// roster it decides against.
func newOffboardRig(t *testing.T, caller string, grants ...map[string]any) *offboardRig {
	t.Helper()
	dir := t.TempDir()
	path := isolateProjects(t, dir)
	db := gcpfake.NewRTDB(t)
	cfg := "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n" +
		"budget: { mode: observe, per_run_usd: 5, firebase_project: proj-1234, rtdb_url: " + db.URL + " }\n" +
		"credentials_service:\n  url: " + intakeTestCredentialsURL + "\n" +
		"endpoints: { no_auth: true }\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", path)
	stubSelfCommand(t)
	db.Set(budget.PathProject, "aurora")
	db.Set(budget.PathMark, auroraMark())
	setRosterOn(t, db, grants...)
	prev := offboardCaller
	offboardCaller = func(context.Context) (string, error) { return accesslib.Member(caller) }
	t.Cleanup(func() { offboardCaller = prev })
	return &offboardRig{db: db}
}

// roster is the grants node as the fake holds it now: what the command left,
// read back through the node's own decoder.
func (r *offboardRig) roster(t *testing.T) []accesslib.Grant {
	t.Helper()
	raw, err := accesslib.Encode(rosterGrantsOf(t, r.db))
	if err != nil {
		t.Fatalf("encoding the fixture roster: %v", err)
	}
	grants, err := accesslib.Decode(raw)
	if err != nil {
		t.Fatalf("the roster the command wrote is not one this release reads: %v", err)
	}
	return grants
}

// rosterGrantsOf reads the node back out of the fake as the two fields the
// node's document carries, so a test asserts on what a reader of the database
// would find and never on the command's own view of it.
func rosterGrantsOf(t *testing.T, db *gcpfake.RTDB) []accesslib.Grant {
	t.Helper()
	v, ok := db.Value(accesslib.PathNode).(map[string]any)
	if !ok {
		t.Fatalf("%s is not a document in the database", accesslib.PathNode)
	}
	list, ok := v["grants"].([]any)
	if !ok {
		t.Fatalf("%s carries no grants list", accesslib.PathNode)
	}
	grants := make([]accesslib.Grant, 0, len(list))
	for _, entry := range list {
		row, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("a grant of %s is not an object", accesslib.PathNode)
		}
		role, _ := row["role"].(string)
		scope, _ := row["scope"].(string)
		user, _ := row["user"].(string)
		parsed, err := accesslib.ParseScope(scope)
		if err != nil {
			t.Fatalf("the stored scope %q does not parse: %v", scope, err)
		}
		grants = append(grants, accesslib.Grant{User: user, Role: accesslib.Role(role), Scope: parsed})
	}
	return grants
}

// offboardLocalConfig is the fixture's own project config, as the command reads
// it: the write's last-admin refusal names the installation, so a test that
// calls the write directly hands it the same config the command would.
func offboardLocalConfig(t *testing.T) *localcfg.Config {
	t.Helper()
	raw, err := os.ReadFile(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatalf("reading the fixture's config: %v", err)
	}
	lc, err := localcfg.Parse(raw)
	if err != nil {
		t.Fatalf("the fixture's config does not parse: %v", err)
	}
	return lc
}

// rosterNames reports whether any stored grant names the member.
func rosterNames(grants []accesslib.Grant, member string) bool {
	for _, g := range grants {
		if g.User == member {
			return true
		}
	}
	return false
}

// sharedOffboardRig is the shared-config world offboarding is run from: no
// local config, one published to the fixture's runs bucket, and the fixture's
// fake database behind the canonical address its budget block names. The
// published file carries the credentials_service block a teammate's machine
// reads the intake's address out of, because that is exactly the file a bucket
// writer can edit -- which is why the address is fenced (service_fence.go) and
// the origin is not refused.
func sharedOffboardRig(t *testing.T) *cloudFixture {
	t.Helper()
	published := auroraShared() + "credentials_service:\n    url: " + intakeTestCredentialsURL + "\n"
	f := sharedEnd2EndWith(t, published)
	t.Chdir(gitCheckout(t, filepath.Join(f.dir, "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n"))

	// The published config names the canonical database, which no test can
	// reach; carry every request to the fixture's fake, as publishableBudget
	// does (init_firebase_test.go's carryToFake).
	base, err := url.Parse(f.budget.DB.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })

	prevRevoke := revokeMemberGrants
	revokeMemberGrants = func(context.Context, *localcfg.Config, string, bool) (int, []string, error) { return 1, nil, nil }
	t.Cleanup(func() { revokeMemberGrants = prevRevoke })
	return f
}

// sharedOffboardCall runs the command body on a bare context and returns what
// it printed and answered. The bare context is deliberate: the selection's own
// fence (R4, and the address fence beside it) is a different question, and these
// tests are about who may offboard, not about what the origin was.
func sharedOffboardCall(t *testing.T, caller string) (string, error) {
	t.Helper()
	prevCaller := offboardCaller
	offboardCaller = func(context.Context) (string, error) { return accesslib.Member(caller) }
	t.Cleanup(func() { offboardCaller = prevCaller })

	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(""))
	var out strings.Builder
	cmd.SetOut(&out)
	return out.String(), userOffboard(cmd, cloudOptions{}, offboardMemberAddress)
}

// TestOffboardRunsForAnAdminFromTheSharedConfig: a project whose config came
// from the published shared config is not refused (the owner's ruling of
// 2026-12-07, reversing D3772/D3773): the shared config is how a teammate
// reaches the installation at all, and who may offboard is the roster's answer.
// A project-scope admin grant of the roster is that answer, and it admits a
// caller whose config is the published one exactly as it admits one with a
// local file: the IAM half runs, the roster is written and the intake is swept.
//
// What protects the admin's token here is not the origin of the file but the
// address in it: selectProject verifies the credentials service the selection
// names against the installation's own Cloud Run service (service_fence.go)
// before any token is minted, and that check runs on the command's own hook
// path, not on this test's bare context.
func TestOffboardRunsForAnAdminFromTheSharedConfig(t *testing.T) {
	f := sharedOffboardRig(t)
	setRosterOn(t, f.budget.DB,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	seen := fakeIntakeCalls(t, nil)

	out, err := sharedOffboardCall(t, offboardAdmin)
	if err != nil {
		t.Fatalf("a project selected from the shared config was not offboarded for an admin: %v\n%s", err, out)
	}
	if len(*seen) != 1 {
		t.Errorf("the sweep reached the intake %d times, want 1\n%s", len(*seen), out)
	}
	if grants := rosterGrantsOf(t, f.budget.DB); rosterNames(grants, "user:"+offboardMemberAddress) {
		t.Errorf("the roster still names %s after the offboarding\n%v", offboardMemberAddress, grants)
	}
	if !rosterNames(rosterGrantsOf(t, f.budget.DB), "user:"+offboardAdmin) {
		t.Errorf("the admin's own grant was taken off the roster")
	}
}

// TestOffboardRefusalFromTheSharedConfigIsTheRosters: the same shared selection
// with a caller who holds no project-scope admin grant is refused by the
// roster's own rule, and not by anything about where the config came from: the
// sentence is offboardNeedsAdmin's, and it carries no `--config <file>` advice
// (the remedy the origin-keyed refusal used to name, which no longer exists).
func TestOffboardRefusalFromTheSharedConfigIsTheRosters(t *testing.T) {
	f := sharedOffboardRig(t)
	setRosterOn(t, f.budget.DB,
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	seen := fakeIntakeCalls(t, nil)

	out, err := sharedOffboardCall(t, offboardAdmin)
	if err == nil {
		t.Fatalf("a caller with no admin grant offboarded from the shared config:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d (the roster's own refusal, not an outage): %v", ExitCode(err), ExitUserError, err)
	}
	if !strings.Contains(err.Error(), "offboarding is an admin's act") {
		t.Errorf("the refusal is not the roster's own: %v", err)
	}
	if strings.Contains(err.Error(), "--config") || strings.Contains(err.Error(), "shared config") {
		t.Errorf("the refusal is keyed to the config's origin rather than to the role: %v", err)
	}
	if len(*seen) != 0 {
		t.Errorf("the refused command reached the intake (%d calls)", len(*seen))
	}
	if !rosterNames(rosterGrantsOf(t, f.budget.DB), "user:"+offboardMemberAddress) {
		t.Errorf("the refused command wrote the roster")
	}
}

// TestOffboardRefusedInAgentSession: the command is refused inside a coding
// agent's session, inside a run's own process, and under GODEBUG=http2debug,
// before anything is read — the three refusals every cloud write of this tree
// makes, in the order offboardRefusal asks them, and the reason each is here
// rather than left to the harness is that this command is the one that writes
// the roster with the caller's own credential and deletes a person's stored
// secrets: a session that reaches it by accident must not be able to.
//
// It is the intake family's own table (secrets_intake_test.go's
// TestSetRefusedInAgentSession) for the same family of commands, and the
// closed-stdin harness cannot stand in for it: closedStdinWorld clears the
// markers, so the leaf it drives never meets this refusal.
func TestOffboardRefusedInAgentSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
		set  string
		// refusal is the sentence the command's own refusal must carry, where
		// the family has one to share: the agent's case is initflow's, so the
		// words are read from there rather than copied here.
		refusal string
	}{
		{name: "an agent's session", env: "CLAUDECODE", set: "1", refusal: initflow.AgentRefusal("CLAUDECODE")},
		{name: "a run's own process", env: "FUGARO_RUN", set: "1"},
		{name: "Go would print the request", env: "GODEBUG", set: "http2debug=2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newOffboardRig(t, offboardAdmin,
				rosterGrant(offboardAdmin, "admin", "project"),
				rosterGrant(offboardMemberAddress, "operator", "project"),
			)
			t.Setenv(tc.env, tc.set)
			seen := fakeIntakeCalls(t, nil)

			out, _, err := execute(t, "user", "offboard", offboardMemberAddress)
			if err == nil {
				t.Fatalf("the command ran with %s=%s set:\n%s", tc.env, tc.set, out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want %d (a refusal of the session, not a failure): %v", ExitCode(err), ExitUserError, err)
			}
			if !strings.Contains(err.Error(), tc.env) {
				t.Errorf("the refusal does not name the marker that refused it: %v", err)
			}
			if tc.refusal != "" && !strings.Contains(err.Error(), tc.refusal) {
				t.Errorf("the refusal is not the one the tree prints for a coding agent's session: %v", err)
			}
			if len(*seen) != 0 {
				t.Errorf("the refused command reached the intake (%d calls): the refusal is the client's own and it comes first", len(*seen))
			}
			grants := r.roster(t)
			for _, want := range []string{"user:" + offboardAdmin, "user:" + offboardMemberAddress} {
				if !rosterNames(grants, want) {
					t.Errorf("the refused command wrote the roster: %s is gone from it\n%v", want, grants)
				}
			}
		})
	}
}

// TestOffboardRefusesSelfOffboard: an admin does not take themselves off the
// roster, and the refusal lands before anything is written or swept. F17.2
// keeps `fugaro user rm`'s self-removal ruling for this door, and the reason
// transfers whole: the caller's own admin grant is what admitted them, so this
// is the one act from here that can leave the installation with no project
// admin at all. The roster below holds a second project admin, so what is
// refused is self-removal itself and not the last-admin rule — an installation
// that still has an admin does not let one go this way either — and the
// caller's own stored secrets are left alone.
func TestOffboardRefusesSelfOffboard(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant("deputy@example.com", "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	seen := fakeIntakeCalls(t, nil)

	out, _, err := execute(t, "user", "offboard", offboardAdmin)
	if err == nil {
		t.Fatalf("an admin took themselves off the roster:\n%s", out)
	}
	if !strings.Contains(err.Error(), "identity this invocation is running as") {
		t.Errorf("the refusal does not say the member named is the caller this command runs as: %v", err)
	}
	if !strings.Contains(err.Error(), "F17.2") {
		t.Errorf("the refusal does not name the rule it is the roster's own version of: %v", err)
	}
	if len(*seen) != 0 {
		t.Errorf("the refused command still called the intake (%d calls): nothing of the caller's may be swept before the member is placed", len(*seen))
	}
	grants := r.roster(t)
	for _, want := range []string{"user:" + offboardAdmin, "user:deputy@example.com", "user:" + offboardMemberAddress} {
		if !rosterNames(grants, want) {
			t.Errorf("the refused self-offboarding dropped %s's grant too, and it writes nothing:\n%v", want, grants)
		}
	}
}

// TestOffboardRefusesEmptyingTheAdminList drives the write's own half of F17.2:
// a roster whose project-scope admin grants would be gone is not landed, because
// the admin list the next `fugaro update` publishes from that node is what
// admits anybody to this command and to the intake's shared prefix (D1940), and
// an empty one also drops every admin binding on the apply.
//
// The rule lives in the write rather than in the command's own checks, and this
// test drives it there, because the command's path cannot reach it: the caller
// holds the project-scope admin grant that admitted them, so the only drop that
// empties the published list is one that takes the caller's own grant off, and
// the self-refusal above refuses that first. What the write adds is the node
// being written — a retry may be landing on a roster whose other admins were
// just removed — which is what this calls it with.
//
// A node whose admin list is ALREADY empty is not refused: this write did not
// empty it, and a refusal there would shut a door that is already shut. The
// second half of the test is that boundary.
func TestOffboardRefusesEmptyingTheAdminList(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	cl, err := newBudgetClient(t.Context(), r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	lc := offboardLocalConfig(t)

	// The roster's only project-scope admin grant is the one the write is asked
	// to take off.
	if _, err := offboardWriteRoster(t.Context(), cl, lc, accessNode(t, r.db), "user:"+offboardAdmin); err == nil {
		t.Fatalf("the write landed a roster with no project-scope admin grant left")
	} else if !strings.Contains(err.Error(), "no project-scope admin grant") {
		t.Errorf("the refusal does not say what the roster would be left without: %v", err)
	}
	if grants := r.roster(t); !rosterNames(grants, "user:"+offboardAdmin) {
		t.Errorf("the refused write took the last project admin off the roster anyway:\n%v", grants)
	}

	// The already-empty roster: no project admin is on it, so nothing this write
	// does can empty it, and the drop lands.
	setRosterOn(t, r.db,
		rosterGrant(offboardMemberAddress, "operator", "project"),
		rosterGrant("viewer@example.com", "viewer", "all-repos"),
	)
	dropped, err := offboardWriteRoster(t.Context(), cl, lc, accessNode(t, r.db), "user:"+offboardMemberAddress)
	if err != nil {
		t.Fatalf("the write refused a roster whose admin list was already empty, which this write did not empty: %v", err)
	}
	if dropped != 1 {
		t.Errorf("the write reports %d grants dropped, want the member's one", dropped)
	}
	if grants := r.roster(t); rosterNames(grants, "user:"+offboardMemberAddress) {
		t.Errorf("the member is still on the roster:\n%v", grants)
	}
}

// TestOffboardRosterWriteSurvivesAConcurrentGrant drives the write the command
// makes when another admin moved the roster between this command's read and its
// write: the node it read no longer matches, so the write is refused, the roster
// is read again and the drop is computed again — and the count the command
// reports is the count of the write that landed, not of the picture it first
// read. Landing the first picture instead would undo the grant the other admin
// added while this one ran, which is the whole reason the write is conditional
// (F23).
func TestOffboardRosterWriteSurvivesAConcurrentGrant(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	cl, err := newBudgetClient(t.Context(), r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	stale := accessNode(t, r.db)
	// Another admin writes the roster, adding a grant, while this command holds
	// the picture above.
	setRosterOn(t, r.db,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
		rosterGrant("deputy@example.com", "admin", "project"),
	)

	dropped, err := offboardWriteRoster(t.Context(), cl, offboardLocalConfig(t), stale, "user:"+offboardMemberAddress)
	if err != nil {
		t.Fatalf("the write gave up on a roster another admin had moved: %v", err)
	}
	if dropped != 1 {
		t.Errorf("the write reports %d grants dropped, want 1: the count is what the write that landed removed, and the roster it landed on held the member once", dropped)
	}
	grants := r.roster(t)
	if rosterNames(grants, "user:"+offboardMemberAddress) {
		t.Errorf("the member is still on the roster after the retry:\n%v", grants)
	}
	if !rosterNames(grants, "user:deputy@example.com") {
		t.Errorf("the retry landed the picture the command first read and undid the grant another admin added while it ran:\n%v", grants)
	}
}

// TestOffboardDeletesPrefix: offboarding names the member by their address, the
// intake sweeps the prefix that address owns — the admin-only form of the
// delete route, found by the owner annotation the intake wrote when the
// credential was stored (R10) — and the command reports the names it removed.
// It is the member's own prefix and never a repository's or the project's: the
// call carries the user scope and the owner, and no name.
func TestOffboardDeletesPrefix(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	seen := fakeIntakeCalls(t, func(c secretsIntakeCall) {
		ans, ok := c.Out.(*intake.DeleteAnswer)
		if !ok {
			t.Fatalf("the sweep asks for %T, want the intake's own DeleteAnswer", c.Out)
		}
		*ans = intake.DeleteAnswer{Deleted: []string{"fugaro_u_4242_github-token", "fugaro_u_4242_npm-token"}}
	})

	out, errOut, err := execute(t, "user", "offboard", offboardMemberAddress)
	if err != nil {
		t.Fatalf("user offboard: %v\n%s", err, out)
	}
	// The project header is the first line every cloud command writes, and it
	// is written once: the sweep reads the intake's address out of the config
	// this command already selected rather than selecting the project again,
	// which would print the header a second time.
	if n := strings.Count(errOut, "project: aurora (GCP proj-1234)"); n != 1 {
		t.Errorf("the project header is printed %d times, want the one line a cloud command writes:\n%s", n, errOut)
	}
	if len(*seen) != 1 {
		t.Fatalf("the command made %d calls, want one (the sweep)", len(*seen))
	}
	got := (*seen)[0]
	if got.URL != intakeTestIntakeURL {
		t.Errorf("the sweep asked %s, want the installation's intake (%s): the address is the installation's own and never a flag", got.URL, intakeTestIntakeURL)
	}
	if got.Call.Path != intake.DeletePath {
		t.Errorf("the sweep asked %q, want the intake's delete route (%q)", got.Call.Path, intake.DeletePath)
	}
	req, ok := got.Call.Body.(intake.DeleteRequest)
	switch {
	case !ok:
		t.Fatalf("the sweep sent %#v, want the intake's own DeleteRequest", got.Call.Body)
	case req.Scope != intake.ScopeUser:
		t.Errorf("the sweep sent scope %q, want the member's own prefix (%q): a shared or a platform container is not a person's to leave behind", req.Scope, intake.ScopeUser)
	case req.Owner != offboardMemberAddress:
		t.Errorf("the sweep names the owner %q, want the member's address (%s): the containers are found by the owner annotation and never by a name the caller guessed", req.Owner, offboardMemberAddress)
	case req.Name != "":
		t.Errorf("the sweep sent the name %q, want the whole prefix: offboarding removes every container the member owns", req.Name)
	}
	for _, id := range []string{"fugaro_u_4242_github-token", "fugaro_u_4242_npm-token"} {
		if !strings.Contains(out, id) {
			t.Errorf("the command does not name %q, the container the intake removed:\n%s", id, out)
		}
	}
	if grants := r.roster(t); rosterNames(grants, "user:"+offboardMemberAddress) {
		t.Errorf("the roster still names %s: offboarding removes their grants as well as their secrets\n%v", offboardMemberAddress, grants)
	}
}

// TestOffboardRefusedForNonAdmin: offboarding is an admin's act, and the admin
// is the roster's own: a caller holding an operator's grant is refused, nothing
// is removed from the intake and the roster is left exactly as it was. The
// refusal names what is missing and the direction it fails in: the check passes
// no implicit set to access's resolution, so a project's GCP owner or editor —
// which holds no stored grant — resolves to no role and is refused here as the
// intake refuses them (D1940). This fixture is the stored-grant case; the
// implicit one is the same line of code with nothing in Input.Implicit.
func TestOffboardRefusedForNonAdmin(t *testing.T) {
	r := newOffboardRig(t, "operator@example.com",
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant("operator@example.com", "operator", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	seen := fakeIntakeCalls(t, nil)

	out, _, err := execute(t, "user", "offboard", offboardMemberAddress)
	if err == nil {
		t.Fatalf("a caller whose roster grant is an operator's offboarded a member:\n%s", out)
	}
	if !strings.Contains(err.Error(), "not a project-scope admin") {
		t.Errorf("the refusal does not say the caller holds no admin grant of the roster: %v", err)
	}
	if len(*seen) != 0 {
		t.Errorf("the refused command still called the intake (%d calls): nothing may be removed before the caller is placed", len(*seen))
	}
	if grants := r.roster(t); !rosterNames(grants, "user:"+offboardMemberAddress) {
		t.Errorf("the refused command took %s off the roster anyway\n%v", offboardMemberAddress, grants)
	}
}

// TestOffboardDropsMemberFromRoster: EVERY grant of the address goes, whatever
// scope it carries — an address can hold a role at project scope and another
// over repositories, and leaving one behind is leaving the member placed — and
// the grants of everyone else are kept, in the node's own order. The command
// says what it did and what it did not: the invoker grants are the next
// `fugaro update`'s to remove (F20).
func TestOffboardDropsMemberFromRoster(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
		rosterGrant(offboardMemberAddress, "viewer", "all-repos"),
		rosterGrant("deputy@example.com", "admin", "project"),
	)
	fakeIntakeCalls(t, func(c secretsIntakeCall) {
		*c.Out.(*intake.DeleteAnswer) = intake.DeleteAnswer{}
	})

	out, _, err := execute(t, "user", "offboard", offboardMemberAddress)
	if err != nil {
		t.Fatalf("user offboard: %v\n%s", err, out)
	}
	if !strings.Contains(out, "2 grants removed") {
		t.Errorf("the command does not say how many grants it dropped:\n%s", out)
	}
	if !strings.Contains(out, "`fugaro update`") {
		t.Errorf("the command does not say the invoker grants come off on the next `fugaro update`, so a person reads it as the member having lost their cloud access now:\n%s", out)
	}
	grants := r.roster(t)
	if rosterNames(grants, "user:"+offboardMemberAddress) {
		t.Errorf("%s still holds a grant of the roster:\n%v", offboardMemberAddress, grants)
	}
	for _, want := range []string{"user:" + offboardAdmin, "user:deputy@example.com"} {
		if !rosterNames(grants, want) {
			t.Errorf("the offboarding dropped %s's grant too: only the member named goes\n%v", want, grants)
		}
	}
	if len(grants) != 2 {
		t.Errorf("the roster holds %d grants, want the two the member did not hold:\n%v", len(grants), grants)
	}
	// And in the node's own order: the drop keeps the grants around the removed
	// ones as it found them, so an admin who reads the node after the write sees
	// their own roster with one address gone rather than a reordered one.
	if len(grants) == 2 {
		got := []string{grants[0].User, grants[1].User}
		if want := []string{"user:" + offboardAdmin, "user:deputy@example.com"}; !slices.Equal(got, want) {
			t.Errorf("the roster reads %v, want the surviving grants in the order they were stored (%v)", got, want)
		}
	}
}

// TestOffboardDeletesPrefixAndEndsSlips: the sweep is the whole prefix, and it
// is the only thing offboarding does to the member's access. The slips are not
// ended — nothing is called that could end one, and the tree has no route that
// ends one: the slip routes are the service's own contract, grant and claim and
// nothing else (G10), so an open slip runs to the max-runtime cap the grant
// recorded (R10) and the command says so rather than leaving the admin to
// assume a run was stopped.
func TestOffboardDeletesPrefixAndEndsSlips(t *testing.T) {
	newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	whole := []string{"fugaro_u_4242_github-token", "fugaro_u_4242_npm-token", "fugaro_u_4242_signing-key"}
	seen := fakeIntakeCalls(t, func(c secretsIntakeCall) {
		*c.Out.(*intake.DeleteAnswer) = intake.DeleteAnswer{Deleted: whole}
	})

	out, _, err := execute(t, "user", "offboard", offboardMemberAddress)
	if err != nil {
		t.Fatalf("user offboard: %v\n%s", err, out)
	}
	if len(*seen) != 1 {
		t.Fatalf("the command made %d calls, want the sweep alone: offboarding reaches no slip store and no route that ends one", len(*seen))
	}
	for _, id := range whole {
		if !strings.Contains(out, id) {
			t.Errorf("the command does not name %q, one of the containers the sweep removed:\n%s", id, out)
		}
	}
	if !strings.Contains(out, "max-runtime cap") {
		t.Errorf("the command does not say the member's open slips end by their max-runtime cap:\n%s", out)
	}
	// A slip is granted and claimed, and there is no end route for this command
	// to call: the one call asserted above is what pins that from here, and
	// credsvc's TestServedRoutesAreExactly holds the service's own side of it
	// (credsvc.SlipPath and credsvc.SlipClaimPath are the whole slip surface).
}

// TestPoolLosesRemovedMembers: offboarding does not rewrite the published
// policy, and it does not have to. A pool's owner and allowed users are policy
// text, and the service resolves them at issue time for a launcher it admits
// (G8, D1936) — so a member the roster no longer places cannot ask for a slip
// at all, the pool's text naming them is inert, and the pool loses them without
// anybody publishing again. What the test pins is that chain's first link, which
// is this command's: the roster no longer places the member, so the launcher
// list the installation renders out of it (its project-scope operators and
// admins) no longer names them.
func TestPoolLosesRemovedMembers(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant(offboardMemberAddress, "operator", "project"),
	)
	fakeIntakeCalls(t, func(c secretsIntakeCall) {
		*c.Out.(*intake.DeleteAnswer) = intake.DeleteAnswer{}
	})

	out, _, err := execute(t, "user", "offboard", offboardMemberAddress)
	if err != nil {
		t.Fatalf("user offboard: %v\n%s", err, out)
	}
	member := "user:" + offboardMemberAddress
	if grants := r.roster(t); rosterNames(grants, member) {
		t.Fatalf("the roster still places %s, so the launcher list it is rendered from still names them:\n%v", offboardMemberAddress, grants)
	}
	grants := r.roster(t)
	if role := accesslib.EffectiveAtProject(accesslib.Input{Grants: grants}, member); role != accesslib.RoleNone {
		t.Errorf("%s holds %q at project scope after offboarding, want no role at all: a project-scope grant is what the installation's launcher list is rendered from, and the service resolves a pool for a launcher it admits", offboardMemberAddress, role)
	}
	// The policy is untouched: the pool still lists them, and that text is what
	// serves nobody now that the roster does not admit them. Offboarding
	// publishing a policy would be a second act on a document an admin owns,
	// and this command has no publish.
	pool := config.Pool{Name: "shared-models", Owner: offboardAdmin, AllowedUsers: []string{offboardMemberAddress}}
	if !pool.Serves(offboardMemberAddress) {
		t.Errorf("the fixture's pool no longer serves %s as TEXT, which is the one thing offboarding must not rewrite", offboardMemberAddress)
	}
}

// Every command that takes a person off the roster ends their mobile access
// with it, whatever case their address was stored in.
func TestOffboardEndsMobileAccess(t *testing.T) {
	r := newOffboardRig(t, offboardAdmin,
		rosterGrant(offboardAdmin, "admin", "project"),
		rosterGrant("Member@example.com", "operator", "project"),
		rosterGrant(offboardMemberAddress, "viewer", "all-repos"),
	)
	prev := pairKeychain
	pairKeychain = func() keychain.Store { return &keychain.Fake{} }
	t.Cleanup(func() { pairKeychain = prev })
	invites := mobilesession.InviteRoot + "/" + pairAddressKey(t, offboardMemberAddress)
	record := pairMemberRoot + "/" + pairAddressKey(t, offboardMemberAddress)
	seed := func() {
		r.db.Set(invites+"/admin", map[string]any{"v": 2})
		r.db.Set(invites+"/self", map[string]any{"v": 2})
		r.db.Set(record, map[string]any{"v": 1, "email": offboardMemberAddress})
	}
	swept := 0
	fakeIntakeCalls(t, func(c secretsIntakeCall) {
		swept++
		*c.Out.(*intake.DeleteAnswer) = intake.DeleteAnswer{}
	})

	// The invitations cannot be deleted: the roster half and the sweep still
	// land, and the error names what is left and the command that finishes it.
	seed()
	r.db.Deny(invites)
	out, _, err := execute(t, "user", "offboard", offboardMemberAddress)
	if err == nil || !strings.Contains(err.Error(), "is off the roster") || !strings.Contains(err.Error(), invites) || !strings.Contains(err.Error(), "user offboard "+offboardMemberAddress) {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if got := r.roster(t); len(got) != 1 || swept != 1 {
		t.Errorf("the roster holds %v after %d sweeps, want the admin alone and one sweep", got, swept)
	}

	r.db.Deny("")
	seed()
	if out, _, err := execute(t, "user", "offboard", offboardMemberAddress); err != nil {
		t.Fatalf("offboarding again does not finish: %v\n%s", err, out)
	}
	for _, path := range []string{invites, record} {
		if v := r.db.Value(path); v != nil {
			t.Errorf("%s survived: %v", path, v)
		}
	}

	// Nothing is left to delete, and the command does not say it deleted anything.
	if out, _, err := execute(t, "user", "offboard", offboardMemberAddress); err != nil || strings.Contains(out, "member record") {
		t.Errorf("offboarding a person with no record: %v\n%s", err, out)
	}
}

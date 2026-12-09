package cli

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// ownership_test.go is the CLI half of the owner's ruling of 2026-10-31: ONE
// shared ownership check covers every config-driven budget-database write path
// (docs/upgrade/spec.md, "Every writer into that database"). `fugaro update`'s
// rules and policy stages asked it already (budgetDBUnadopted); these tests hold
// every command that writes the database to the same question, and to the same
// answer.
//
// Each test does the same two things: the installation's own marked database is
// written to as before, and then the database is handed to another installation
// (its mark) or emptied of the mark while holding data, and the command is
// refused with the shared sentence, naming what was not done.
//
// The refusal is held to its exit code as well as to its words. A database that
// is not this installation's is the operator's to fix and exits 1; a database
// that cannot be read at all is an outage and exits 2, at the pairing door as
// the "unreachable" code a console switches on. And the config's own half of
// the question — no shared backend recorded, or two facts that do not name one
// database — is asked first of all, without any database being contacted: it is
// the answer `fugaro update`'s stages skip on, so it carries their sentence and
// not a command's.

// installMark is the mark `fugaro update --firebase-project` writes into the
// installation's own database (infra.DB.Plan): the Fugaro project's name and the
// GCP project it lives in. Every fixture here seeds it, because that is what
// makes a database this installation's at all.
func installMark(project, gcpProject string) map[string]any {
	return map[string]any{"managed_by": "fugaro", "version": 1, "project": project, "gcp_project": gcpProject}
}

// auroraMark is installMark for the fixtures' installation: the one every
// fixture's config names (name aurora, gcp_project proj-1234), and the mark
// `fugaro update --firebase-project` writes. A database carrying it is this
// installation's, which is what every writer into it asks before it writes
// (requireOwnBudgetDB, a call of budgetDBUnadopted), so a fixture that seeds it
// is the ordinary installation and one that hands the database a different mark
// is the refusal the tests here are about.
func auroraMark() map[string]any { return installMark("aurora", "proj-1234") }

// birchMark is that mark with both names changed: a database another
// installation wrote, which no command of this one may touch.
func birchMark() map[string]any { return installMark("birch", "proj-9999") }

// refusedByTheOwnershipCheck fails the test unless err is the shared refusal:
// the check's own words (the mark it found, or the data and the absent mark) and
// the word for what was not done. It is one helper so every door is held to the
// one sentence rather than to a message of its own.
func refusedByTheOwnershipCheck(t *testing.T, what string, err error, declined string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s wrote into a database that is not this installation's", what)
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("%s: exit %d, want 1 (a refusal, not an outage): %v", what, ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), declined) {
		// Fatal, like the checks above: a caller goes on to assert that nothing
		// was written, and an error that is a refusal of some other kind is not
		// one those assertions can be read against.
		t.Fatalf("%s: the refusal does not say what was not done (%q): %v", what, declined, err)
	}
}

// refusedByTheConfigHalf fails the test unless err is the config half's answer:
// a user error naming the fact the config records. It is a helper of its own,
// and not refusedByTheOwnershipCheck, because that half carries the *stage's*
// sentence rather than the caller's declined line (budgetDBUnadoptedErr): the
// words an operator reads there are the ones `fugaro update` skips a stage
// with, and a command's "nothing was set" is not among them.
func refusedByTheConfigHalf(t *testing.T, what string, err error, fact string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s wrote while its config named no database of this installation's", what)
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("%s: exit %d, want 1 (a config fact the operator fixes, not an outage): %v", what, ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), fact) {
		t.Fatalf("%s: the refusal does not name the config fact %q: %v", what, fact, err)
	}
}

// rewriteBudgetBlock replaces the config's budget block with block. The fixture
// writes its block with the fake database's URL, which is only known once the
// fake is up, so a test that needs the config to record something else says so
// here rather than through newBudgetFixture's argument.
func rewriteBudgetBlock(t *testing.T, f *budgetFixture, block string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	was := "budget: { mode: observe, per_run_usd: 5, firebase_project: proj-1234, rtdb_url: " + f.db.URL + " }\n"
	if !strings.Contains(string(data), was) {
		t.Fatalf("the config no longer carries the budget block this rewrites:\n%s", data)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), was, block, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// emptySeparateProjectDatabase is a fixture whose database is EMPTY and whose
// config names a Firebase project other than the installation's own GCP
// project: the shape the one question refuses on the absent mark, because an
// empty database passes every check that asks it anything.
func emptySeparateProjectDatabase(t *testing.T) *budgetFixture {
	t.Helper()
	f := newBudgetFixture(t, "")
	rewriteBudgetBlock(t, f, "budget: { mode: observe, per_run_usd: 5, firebase_project: shared-fp-1, rtdb_url: "+f.db.URL+" }\n")
	f.db.Set(budget.PathProject, nil)
	f.db.Set(budget.PathMark, nil)
	return f
}

// rootReadDownTransport is a database answering every request but the one that
// says what is in it: the one question's first read is a shallow root GET
// (infra.DB.Check through rtdb.RootKeys), so failing exactly that request puts
// the failure inside the question while every read the command makes before it
// still succeeds. A transport that fails every request cannot hold the outage
// branch on its own — the name read of /fugaro/project comes first and would
// fail instead, and the answer would be that gate's.
type rootReadDownTransport struct{ rt http.RoundTripper }

func (c rootReadDownTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet && r.URL.Query().Get("shallow") == "true" {
		return nil, errors.New("the database is unreachable")
	}
	return c.rt.RoundTrip(r)
}

// TestBudgetSetRefusesAnotherInstallationsDatabase: `fugaro budget set` is a
// writer by definition — its whole job is a cap — and it asks the one ownership
// check before it reads, plans or writes anything.
func TestBudgetSetRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedCaps(f, 100, 20)
	// The installation's own marked database: unchanged.
	if out, _, err := execute(t, "budget", "set", "--global", "--daily", "60"); err != nil {
		t.Fatalf("budget set on the installation's own marked database was refused: %v\n%s", err, out)
	}
	own := f.db.Value(nodeCG)

	// Another installation's mark.
	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "budget", "set", "--global", "--daily", "50")
	refusedByTheOwnershipCheck(t, "budget set", err, "nothing was set")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one (the mark it found): %v", err)
	}
	if !reflect.DeepEqual(f.db.Value(nodeCG), own) {
		t.Errorf("the refused set wrote the ceiling: %v, want %v", f.db.Value(nodeCG), own)
	}

	// Data and no mark at all: the other half of the same answer.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "budget", "set", "--global", "--daily", "50")
	refusedByTheOwnershipCheck(t, "budget set", err, "nothing was set")
	if err != nil && !strings.Contains(err.Error(), "and no Fugaro mark") {
		t.Errorf("the refusal does not name the data and the absent mark: %v", err)
	}
	if !reflect.DeepEqual(f.db.Value(nodeCG), own) {
		t.Errorf("the refused set wrote the ceiling: %v, want %v", f.db.Value(nodeCG), own)
	}
}

// TestBudgetSetRefusesAConfigWithNoBudgetBackend: the question has a config
// half, and it is answered without the database being asked anything at all —
// budget.rtdb_url with no budget.firebase_project is a config that records no
// shared backend, and `budget set` refuses it as the config fact it is rather
// than writing caps into a database whose ownership the config cannot show. It
// is the why-only answer: no database is contacted at all, and what comes back
// is a sentence and not the database's own error.
func TestBudgetSetRefusesAConfigWithNoBudgetBackend(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedCaps(f, 100, 20)
	own := f.db.Value(nodeCG)
	rewriteBudgetBlock(t, f, "budget: { mode: observe, per_run_usd: 5, rtdb_url: "+f.db.URL+" }\n")

	_, _, err := execute(t, "budget", "set", "--global", "--daily", "60")
	refusedByTheConfigHalf(t, "budget set", err, "records no shared Firebase budget backend")
	if !reflect.DeepEqual(f.db.Value(nodeCG), own) {
		t.Errorf("the refused set wrote the ceiling: %v, want %v", f.db.Value(nodeCG), own)
	}
}

// TestBudgetSetRefusesAConfigWhoseDatabaseIsAnotherProjects: the config half's
// other fact — a budget.firebase_project and a budget.rtdb_url that are not one
// Firebase project's. The database the config names is one nothing here may
// contact, so the refusal has to come from the pair alone: the transport
// carries the one read the command makes before the question (the name read of
// /fugaro/project, checkDBProject) to the fixture's own database, and the
// address the config names is never reached.
func TestBudgetSetRefusesAConfigWhoseDatabaseIsAnotherProjects(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedCaps(f, 100, 20)
	own := f.db.Value(nodeCG)
	rewriteBudgetBlock(t, f, "budget: { mode: observe, per_run_usd: 5, firebase_project: proj-1234, rtdb_url: https://proj-9999-default-rtdb.firebaseio.com }\n")
	base, err := url.Parse(f.db.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })

	_, _, err = execute(t, "budget", "set", "--global", "--daily", "60")
	refusedByTheConfigHalf(t, "budget set", err, "is not the database of the Firebase project its budget.firebase_project names")
	if !reflect.DeepEqual(f.db.Value(nodeCG), own) {
		t.Errorf("the refused set wrote the ceiling: %v, want %v", f.db.Value(nodeCG), own)
	}
}

// TestBudgetSetRefusesAnEmptyDatabaseOfASeparateProject: the empty-database
// case the shared check was written for — nothing in the database and no mark,
// with a config naming a Firebase project other than the installation's own.
// `budget set` refuses and writes nothing, and what answers at this level is
// the name gate: checkDBProject reads /fugaro/project before the ownership
// question is asked, and an empty database does not name the project either. So
// this is where a command stops, and the question's own sentence for this shape
// — the one a `fugaro update` stage skips on, where no name gate stands in
// front of it — is held by the test below.
func TestBudgetSetRefusesAnEmptyDatabaseOfASeparateProject(t *testing.T) {
	f := emptySeparateProjectDatabase(t)

	_, _, err := execute(t, "budget", "set", "--global", "--daily", "60")
	if err == nil {
		t.Fatal("budget set wrote into an empty database that no mark proves is this installation's")
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("budget set: exit %d, want 1 (a refusal, not an outage): %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "no /fugaro/project") {
		t.Errorf("the refusal does not name the empty database's missing project: %v", err)
	}
	if f.db.Value(nodeCG) != nil || f.db.Value(budget.PathMark) != nil {
		t.Errorf("the refused set wrote into the empty database: caps %v, mark %v", f.db.Value(nodeCG), f.db.Value(budget.PathMark))
	}
}

// TestRequireOwnBudgetDBRefusesAnEmptyDatabaseOfASeparateProject is that same
// database asked by the one question itself: with a separate Firebase project
// named, an empty database that carries no mark is not a licence (it passes
// every check that asks it anything), and the answer is the long one — not this
// installation's, and here is the mark that would be the proof. The command's
// own opener is used without its name gate (budgetDBFor), because no command
// reaches this branch otherwise.
func TestRequireOwnBudgetDBRefusesAnEmptyDatabaseOfASeparateProject(t *testing.T) {
	f := emptySeparateProjectDatabase(t)
	ctx := context.Background()
	_, lc, err := selectProject(ctx, cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		t.Fatal(err)
	}

	err = requireOwnBudgetDB(ctx, lc, db, "nothing was set")
	refusedByTheOwnershipCheck(t, "budget set", err, "nothing was set")
	if err != nil && !strings.Contains(err.Error(), "nothing proves the database at") {
		t.Errorf("the refusal is not the empty database's own answer: %v", err)
	}
	if f.db.Value(budget.PathMark) != nil {
		t.Errorf("the refusal wrote the mark into the database it refused: %v", f.db.Value(budget.PathMark))
	}
}

// TestBudgetSetExitsTwoWhenTheDatabaseCannotBeRead: the split the one question
// owes its callers. A database that is not this installation's is the
// operator's to fix and exits 1 (every refusal above); a database that cannot
// be read at all is an outage and exits 2, so a script does not treat the
// network as a config it should go and edit. The failure is put inside the
// question, at its first read: everything the command does before it — reaching
// the database, reading its /fugaro/project — has already succeeded.
func TestBudgetSetExitsTwoWhenTheDatabaseCannotBeRead(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedCaps(f, 100, 20)
	own := f.db.Value(nodeCG)
	budgetTransport = rootReadDownTransport{rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })

	_, _, err := execute(t, "budget", "set", "--global", "--daily", "60")
	if err == nil {
		t.Fatal("budget set wrote while the database could not be read")
	}
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("budget set: exit %d, want 2 (an outage, not a refusal): %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "nothing was set") {
		t.Errorf("the outage does not say what was not done: %v", err)
	}
	if !reflect.DeepEqual(f.db.Value(nodeCG), own) {
		t.Errorf("the failed set wrote the ceiling: %v, want %v", f.db.Value(nodeCG), own)
	}
}

// TestBudgetKillRefusesAnotherInstallationsDatabase: the kill switch is the
// other writer `fugaro budget` carries, and it holds the same gate — a switch
// thrown in another installation's database halts runs that are not this
// project's.
func TestBudgetKillRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newBudgetFixture(t, "")
	if _, _, err := execute(t, "budget", "kill", "--all", "--reason", "maintenance"); err != nil {
		t.Fatalf("budget kill on the installation's own marked database was refused: %v", err)
	}
	own := f.db.Value(budget.PathKillGlobal)

	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "budget", "kill", "--all", "--reason", "maintenance")
	refusedByTheOwnershipCheck(t, "budget kill", err, "nothing was killed")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one: %v", err)
	}
	if !reflect.DeepEqual(f.db.Value(budget.PathKillGlobal), own) {
		t.Errorf("the refused kill wrote the switch: %v, want %v", f.db.Value(budget.PathKillGlobal), own)
	}

	// Data and no mark at all: the other half of the same answer.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "budget", "resume", "--all", "--reason", "maintenance")
	refusedByTheOwnershipCheck(t, "budget resume", err, "nothing was resumed")
	if !reflect.DeepEqual(f.db.Value(budget.PathKillGlobal), own) {
		t.Errorf("the refused resume wrote the switch: %v, want %v", f.db.Value(budget.PathKillGlobal), own)
	}
}

// TestWorkspaceKillRefusesAnotherInstallationsDatabase: the workspace scope of
// `budget kill` is the third door this command opens into a budget database,
// beside --all and --repo, and it asks the one ownership question before the
// switch is written. It is a case of its own and not one of the two above,
// because the scope reaches its database a way nothing else here does: it
// resolves the project the workspace is named after (workspaceOwnerConfig)
// instead of selecting the project the command runs in, so a fixture built from
// the selected project cannot exercise it — and every case in
// budget_kill_workspace_test.go hands the path a database carrying the
// installation's own mark, which is exactly the answer this refusal is not.
//
// The database is one whose config names its own GCP project as its Firebase
// project (wsUpdateHome's installations record both as the same name), the shape
// whose budget.firebase_project is its own: with a mark in it the question is
// answered by the mark alone, which is what makes this case the ownership check's
// and not the name check's.
func TestWorkspaceKillRefusesAnotherInstallationsDatabase(t *testing.T) {
	h := newWSUpdateHome(t, wsOwnerTable)
	db := h.project(t, "workspace-alpha").db
	db.Set(budget.PathProject, "workspace-alpha")

	// The installation's own marked database: the switch is written, as in the
	// workspace scope's own tests.
	if _, _, err := execute(t, "budget", "kill", "--workspace", "workspace-alpha"); err != nil {
		t.Fatalf("budget kill --workspace on the workspace's own marked database was refused: %v", err)
	}
	if db.Value(budget.PathKillGlobal) == nil {
		t.Fatal("the kill on the installation's own marked database wrote no switch")
	}
	// Cleared again, so what the refusals below are held to is "nothing was
	// written" and not an earlier write standing there.
	db.Set(budget.PathKillGlobal, nil)

	// Another installation's mark: a workspace kill may not throw a switch in
	// another installation's database — it would halt runs that are not this
	// project's, in a database this one has no claim on.
	db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "budget", "kill", "--workspace", "workspace-alpha")
	refusedByTheOwnershipCheck(t, "budget kill --workspace", err, "nothing was killed")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one (the mark it found): %v", err)
	}
	if db.Value(budget.PathKillGlobal) != nil {
		t.Errorf("the refused kill wrote the switch into another installation's database: %v", db.Value(budget.PathKillGlobal))
	}

	// Data and no mark at all: the other half of the same answer, on the
	// direction that would lift a stop — it is the same path, so it holds the
	// same question.
	db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "budget", "resume", "--workspace", "workspace-alpha")
	refusedByTheOwnershipCheck(t, "budget resume --workspace", err, "nothing was resumed")
	if err != nil && !strings.Contains(err.Error(), "and no Fugaro mark") {
		t.Errorf("the refusal does not name the data and the absent mark: %v", err)
	}
	if db.Value(budget.PathKillGlobal) != nil {
		t.Errorf("the refused resume wrote the switch into a database that is not this installation's: %v", db.Value(budget.PathKillGlobal))
	}
}

// TestPolicyPublishRefusesAnotherInstallationsDatabase: `project policy publish`
// (and, through the same opener, `--delete`) writes the node every run of the
// project is admitted by, and it is the door the ruling names first.
func TestPolicyPublishRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newProjectFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publish into the installation's own marked database was refused: %v\n%s", err, out)
	}
	own := f.db.Value(projectpolicy.PathShared())

	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "project", "policy", "publish")
	refusedByTheOwnershipCheck(t, "project policy publish", err, "nothing was published")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one: %v", err)
	}
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Error("the refused publish rewrote the policy node")
	}

	// Data and no mark at all: the same answer, from the other half.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "project", "policy", "publish")
	refusedByTheOwnershipCheck(t, "project policy publish", err, "nothing was published")
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Error("the refused publish rewrote the policy node with the mark removed")
	}

	// The node the two refusals above left alone is the one the delete door is
	// about to be refused over — what it may not remove is this value and no
	// other — so the same assertion is made after the delete as well, and
	// neither of the two can hide a node the other one removed.
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Fatalf("the policy node did not survive the refusals above: %v, want %v", f.db.Value(projectpolicy.PathShared()), own)
	}

	// The delete door is the same opener: it writes exactly as much.
	f.db.Set(budget.PathMark, birchMark())
	_, _, err = execute(t, "project", "policy", "publish", "--delete")
	refusedByTheOwnershipCheck(t, "project policy publish --delete", err, "nothing was published")
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Errorf("the refused delete changed the policy node: %v, want %v", f.db.Value(projectpolicy.PathShared()), own)
	}
}

// TestReposAddRefusesAnotherInstallationsDatabase: `project repos add` and
// `repos rm` edit the published allow-list, which is what admits a repository to
// the project at all.
func TestReposAddRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "project", "repos", "add", "github/acme/new", "--allow-list-only"); err != nil {
		t.Fatalf("repos add on the installation's own marked database was refused: %v", err)
	}
	own := f.db.Value(projectpolicy.PathShared())

	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "project", "repos", "add", "github/acme/second", "--allow-list-only")
	refusedByTheOwnershipCheck(t, "project repos add", err, "nothing was added to the allow-list")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one: %v", err)
	}
	_, _, err = execute(t, "project", "repos", "rm", "github/acme/app")
	refusedByTheOwnershipCheck(t, "project repos rm", err, "nothing was removed from the allow-list")
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Error("the refused edit rewrote the policy node")
	}

	// Data and no mark at all: the same answer, from the other half.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "project", "repos", "add", "github/acme/third", "--allow-list-only")
	refusedByTheOwnershipCheck(t, "project repos add", err, "nothing was added to the allow-list")
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Error("the refused edit rewrote the policy node with the mark removed")
	}
}

// TestEnrollRefusesAnotherInstallationsDatabase: `project sync` enrolls a batch
// of repositories through the same writer, and it is refused before its own
// work — before the App's key is read and before GitHub is asked anything.
func TestEnrollRefusesAnotherInstallationsDatabase(t *testing.T) {
	typed(t)
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	g := newSyncRig(t, "acme/new")
	if out, _, err := executeStdin(t, "aurora\n", "project", "sync", "--github-app-id", "12345", "--github-app-key"); err != nil {
		t.Fatalf("project sync on the installation's own marked database was refused: %v\n%s", err, out)
	}
	own := f.db.Value(projectpolicy.PathShared())
	// How many times the sync of the installation's own database read the
	// App's key. Both refusals below are held to that same count rather than
	// to a fixed one: what says "the refusal comes before the read" is a count
	// that did not move, which a key read and written back to a net-zero change
	// cannot produce.
	readsBeforeRefused := len(g.reads)

	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "project", "sync", "--github-app-id", "12345", "--github-app-key")
	refusedByTheOwnershipCheck(t, "project sync", err, "nothing was added to the allow-list")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one: %v", err)
	}
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Error("the refused sync rewrote the policy node")
	}
	if len(g.reads) != readsBeforeRefused {
		t.Errorf("the App's key was read %d more times, want none (the refusal comes before the read)", len(g.reads)-readsBeforeRefused)
	}

	// Data and no mark at all: the same answer, from the other half.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "project", "sync", "--github-app-id", "12345", "--github-app-key")
	refusedByTheOwnershipCheck(t, "project sync", err, "nothing was added to the allow-list")
	if !reflect.DeepEqual(f.db.Value(projectpolicy.PathShared()), own) {
		t.Error("the refused sync rewrote the policy node with the mark removed")
	}
	if len(g.reads) != readsBeforeRefused {
		t.Errorf("the App's key was read %d more times, want none (the refusal comes before the read)", len(g.reads)-readsBeforeRefused)
	}
}

// TestAccountsMarkRefusesAnotherInstallationsDatabase: `accounts clear` writes a
// credential's mark, which is what tells every run of the project whether an
// account is in the cascade's rotation.
func TestAccountsMarkRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newBudgetFixture(t, "")
	f.appendConfig(t, claudeAccountsConfig)
	f.db.Set(credsMarkPath("acme-personal"), map[string]any{"state": "broken"})
	if _, _, err := execute(t, "accounts", "clear", "acme-personal"); err != nil {
		t.Fatalf("accounts clear on the installation's own marked database was refused: %v", err)
	}

	f.db.Set(credsMarkPath("acme-personal"), map[string]any{"state": "broken"})
	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, "accounts", "clear", "acme-personal")
	refusedByTheOwnershipCheck(t, "accounts clear", err, "nothing was cleared")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one: %v", err)
	}
	if m, _ := f.db.Value(credsMarkPath("acme-personal")).(map[string]any); m["state"] != "broken" {
		t.Errorf("the refused clear wrote the mark: %v", m)
	}

	// Data and no mark at all: the same answer, from the other half.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "accounts", "clear", "acme-personal")
	refusedByTheOwnershipCheck(t, "accounts clear", err, "nothing was cleared")
	if m, _ := f.db.Value(credsMarkPath("acme-personal")).(map[string]any); m["state"] != "broken" {
		t.Errorf("the refused clear wrote the mark: %v", m)
	}
}

// TestPairRefusesAnotherInstallationsDatabase: pairing writes the device node
// the rules admit a phone by (and reads it back for `pair ls` and `pair rm`), so
// the whole family asks the one ownership check — a device paired into another
// installation's database is a phone signed into a project it was never given.
func TestPairRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newPairFixture(t, pairMe)
	if _, _, err := pairRun(t, "ls"); err != nil {
		t.Fatalf("pair ls on the installation's own marked database was refused: %v", err)
	}

	f.db.Set(budget.PathMark, birchMark())
	// --timeout 1s: a pairing that is not refused must not sit on the wait the
	// default asks for, so a regression here fails in a second and not in two
	// minutes.
	out, _, err := pairRun(t, "--json", "--timeout", "1s")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("pair wrote into a database that is not this installation's: err = %v", err)
	}
	events := pairLines(t, out)
	if len(events) != 1 || events[0].Event != pairEventRefused || events[0].Code != pairRefusedMismatch {
		t.Fatalf("events = %v, want one refused with code %q", events, pairRefusedMismatch)
	}
	if !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one: %v", err)
	}
	if !strings.Contains(err.Error(), "nothing was paired") {
		t.Errorf("the refusal does not say what was not done: %v", err)
	}
	_, _, err = pairRun(t, "ls", "--json")
	if err == nil || !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("pair ls is not held to the same check: %v", err)
	}

	// Data and no mark at all: the same answer, from the other half.
	f.db.Set(budget.PathMark, nil)
	out, _, err = pairRun(t, "ls", "--json")
	if err == nil || !strings.Contains(err.Error(), "and no Fugaro mark") {
		t.Errorf("pair ls is not held to the unmarked database: %v\n%s", err, out)
	}
}

// TestPairExitsTwoWhenTheDatabaseCannotBeRead is the same outage at the pairing
// door, where the exit code is also a wire code a console switches on: exit 2
// with "unreachable", so a phone is not told its pairing is into somebody
// else's project when the answer was the database. It is the ownership
// question's failure and not the probe's — the probe's read of the devices node
// comes first and succeeds — so the refusal is held to its declined line as
// well as to the code.
func TestPairExitsTwoWhenTheDatabaseCannotBeRead(t *testing.T) {
	newPairFixture(t, pairMe)
	budgetTransport = rootReadDownTransport{rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })

	out, _, err := pairRun(t, "--json", "--timeout", "1s")
	if err == nil || ExitCode(err) != ExitRemoteError {
		t.Fatalf("pair with a database that cannot be read: err = %v, want exit 2", err)
	}
	if !strings.Contains(err.Error(), "nothing was paired") {
		t.Fatalf("the failure is not the ownership question's: %v", err)
	}
	events := pairLines(t, out)
	if len(events) != 1 || events[0].Event != pairEventRefused || events[0].Code != pairRefusedUnreachable {
		t.Fatalf("events = %v, want one refused with code %q", events, pairRefusedUnreachable)
	}
}

// TestOrchestratorPatchRefusesAnotherInstallationsDatabase: `fugaro
// orchestrator patch` writes the project's state node, and that node lives in
// the same Firebase Realtime Database every budget write goes into (D1220), so
// it is a writer into the budget database and asks the one ownership question
// before it reads the node, before the person is asked to confirm anything and
// before anything is written. The reads beside it — state and events — take the
// same client, held to the project's own name in the database (checkDBProject,
// as `budget show` holds it), and stop there: reading somebody else's database
// is not a write, which is why only the writer asks this question.
func TestOrchestratorPatchRefusesAnotherInstallationsDatabase(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("web-fix", "fix the flaky test"))
	fact := func(key string) orchestrator.Op {
		return orchestrator.Op{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: key, Value: "main"}}
	}

	// The installation's own marked database: the patch lands, as before.
	path := patchFile(t, patchDoc(t, s.Rev, fact("branch")))
	if out, _, err := execute(t, "orchestrator", "patch", "-f", path); err != nil {
		t.Fatalf("orchestrator patch on the installation's own marked database was refused: %v\n%s", err, out)
	}
	own := storedOrchestratorState(t, f)
	if own.Rev != s.Rev+1 || len(own.Facts) != 1 {
		t.Fatalf("the patch landed at rev %d with %d facts, and it was one write over rev %d", own.Rev, len(own.Facts), s.Rev)
	}

	// Another installation's mark: the patch is refused, and the node is the one
	// the last write left.
	f.db.Set(budget.PathMark, birchMark())
	path = patchFile(t, patchDoc(t, own.Rev, fact("branch2")))
	_, _, err := execute(t, "orchestrator", "patch", "-f", path)
	refusedByTheOwnershipCheck(t, "orchestrator patch", err, "nothing was written")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one (the mark it found): %v", err)
	}
	if after := storedOrchestratorState(t, f); after.Rev != own.Rev || len(after.Facts) != len(own.Facts) {
		t.Errorf("the refused patch wrote the node: rev %d, %d facts", after.Rev, len(after.Facts))
	}

	// Data and no mark at all: the other half of the same answer.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, "orchestrator", "patch", "-f", path)
	refusedByTheOwnershipCheck(t, "orchestrator patch", err, "nothing was written")
	if err != nil && !strings.Contains(err.Error(), "and no Fugaro mark") {
		t.Errorf("the refusal does not name the data and the absent mark: %v", err)
	}
	if after := storedOrchestratorState(t, f); after.Rev != own.Rev || len(after.Facts) != len(own.Facts) {
		t.Errorf("the refused patch wrote the node: rev %d, %d facts", after.Rev, len(after.Facts))
	}
}

// TestOrchestratorPatchExitsTwoWhenTheDatabaseCannotBeRead: the same outage as
// the writers above — the question's first read is the shallow root GET, and
// the reads a patch makes before it (the config, the name gate at
// /fugaro/project) succeed, so what comes back is the question's failure and not
// an earlier gate's.
func TestOrchestratorPatchExitsTwoWhenTheDatabaseCannotBeRead(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("web-fix", "fix the flaky test"))
	path := patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpFactSet,
		Fact: &orchestrator.FactOp{Key: "branch", Value: "main"}}))
	budgetTransport = rootReadDownTransport{rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })

	_, _, err := execute(t, "orchestrator", "patch", "-f", path)
	if err == nil || ExitCode(err) != ExitRemoteError {
		t.Fatalf("orchestrator patch with a database that cannot be read: err = %v, want exit 2", err)
	}
	if !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("the failure is not the ownership question's: %v", err)
	}
	if after := storedOrchestratorState(t, f); after.Rev != s.Rev {
		t.Errorf("the failed patch wrote the node: rev %d", after.Rev)
	}
}

// TestBacklogAddRefusesAnotherInstallationsDatabase: `fugaro backlog add` files
// a work item into the orchestrator's backlog node, and that node is a document
// of the same Firebase Realtime Database every budget write goes into (D2735,
// D1220), so the filing is a writer into the budget database and asks the one
// ownership question before it reads the node and before anything is written.
//
// The question is asked in the guard's own place rather than somewhere a path
// happens to pass through: the ownership check needs the project name, and the
// name gate beside it (checkDBProject, as the other orchestrator writers hold
// it) answers a different question about a different fact — a database whose
// mark is this installation's own and whose /fugaro/project names another
// project would pass that one and still be another installation's. What is held
// here is the question this command has to ask itself.
func TestBacklogAddRefusesAnotherInstallationsDatabase(t *testing.T) {
	isolateState(t)
	f := newOrchestratorFixture(t)

	// The installation's own marked database: the filing lands, and the node it
	// leaves is the baseline the refusals below are read against — an assertion
	// that nothing was written says nothing at all if the path never wrote.
	if out, _, err := execute(t, addArgs()...); err != nil {
		t.Fatalf("a filing into the installation's own marked database was refused: %v\n%s", err, out)
	}
	own := storedBacklogState(t, f)
	if len(own.WorkItems) != 1 {
		t.Fatalf("the filing left %d work items, so this test's baseline is empty and its assertions below are vacuous", len(own.WorkItems))
	}

	// Another installation's mark: the filing is refused, and the node is the one
	// the last filing left.
	f.db.Set(budget.PathMark, birchMark())
	_, _, err := execute(t, addArgs("--title", "a second thing")...)
	refusedByTheOwnershipCheck(t, "backlog add", err, "nothing was written")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one (the mark it found): %v", err)
	}
	if after := storedBacklogState(t, f); len(after.WorkItems) != len(own.WorkItems) {
		t.Errorf("the refused filing wrote the node: %d work items, want the %d it held", len(after.WorkItems), len(own.WorkItems))
	}

	// Data and no mark at all: the other half of the same answer.
	f.db.Set(budget.PathMark, nil)
	_, _, err = execute(t, addArgs("--title", "a third thing")...)
	refusedByTheOwnershipCheck(t, "backlog add", err, "nothing was written")
	if err != nil && !strings.Contains(err.Error(), "and no Fugaro mark") {
		t.Errorf("the refusal does not name the data and the absent mark: %v", err)
	}
	if after := storedBacklogState(t, f); len(after.WorkItems) != len(own.WorkItems) {
		t.Errorf("the refused filing wrote the node: %d work items, want the %d it held", len(after.WorkItems), len(own.WorkItems))
	}
}

// TestImageBuildRefusesAnotherInstallationsDatabase: a build's lease is a
// writer into the budget database. It reserves a node under /buildleases/<slug>
// and moves the day's counters before the submission (T4, D1543), so
// `fugaro image build` asks the one ownership question — and the name gate
// beside it — before it takes that lease, as every other writer does.
//
// The two directions the ruling is about, both held here. A build judged and
// counted against another installation's database is the bound T4 put in the
// prompt's place bounding nothing here, and its reservation and counters are
// spend that installation never made — which its own runs are then refused for.
// The check is reached in every session, not only through the managed gate: a
// pipe and a coding agent's session open no gate at all (openBuildManaged) and
// submit the build, lease and all.
func TestImageBuildRefusesAnotherInstallationsDatabase(t *testing.T) {
	fb, _, f := catalogBuildWorld(t)
	slug := mustSlug("bitbucket", "acme/app")
	// The installation's own marked database: the build is submitted, and what
	// it leaves in the database is the baseline the refusals below are read
	// against — an assertion that nothing was written says nothing at all if the
	// lease never wrote anything in the first place.
	if _, _, err := executeBuild(t, "image", "build", "tools", "--base", "b:1"); err != nil {
		t.Fatalf("a build against the installation's own marked database was refused: %v", err)
	}
	posts := buildPosts(fb)
	if posts != 1 {
		t.Fatalf("builds submitted = %d, want the first one to have gone through", posts)
	}
	if f.db.Value(budget.PathBuildLeases(slug)) == nil {
		t.Fatal("the submitted build left no lease behind, so this test's baseline is empty and its assertions below are vacuous")
	}
	leases, spend := f.db.Value(budget.PathBuildLeases(slug)), f.db.Value(budget.PathSpendGlobal(today()))

	// Another installation's mark.
	f.db.Set(budget.PathMark, birchMark())
	_, _, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
	refusedByTheOwnershipCheck(t, "image build", err, "nothing was built")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one (the mark it found): %v", err)
	}
	if buildPosts(fb) != posts {
		t.Error("a refused build still reached Cloud Build")
	}
	if !reflect.DeepEqual(f.db.Value(budget.PathBuildLeases(slug)), leases) {
		t.Error("the refused build wrote a lease into the other installation's database")
	}
	if !reflect.DeepEqual(f.db.Value(budget.PathSpendGlobal(today())), spend) {
		t.Error("the refused build moved the day's counters in the other installation's database")
	}

	// Data and no mark at all: the other half of the same answer.
	f.db.Set(budget.PathMark, nil)
	_, _, err = executeBuild(t, "image", "build", "tools", "--base", "b:1")
	refusedByTheOwnershipCheck(t, "image build", err, "nothing was built")
	if !reflect.DeepEqual(f.db.Value(budget.PathBuildLeases(slug)), leases) {
		t.Error("the refused build wrote a lease into the unmarked database")
	}
	if buildPosts(fb) != posts {
		t.Error("the build against the unmarked database still reached Cloud Build")
	}
}

// TestImageBuildRefusesADatabaseNamingAnotherProject: the name gate is the
// build path's first question and it is not the ownership question asked twice —
// the two read different facts and each one lets through a database the other
// refuses. A database whose mark is this installation's own, so
// requireOwnBudgetDB passes it, and whose /fugaro/project names another project
// is exactly that shape, and the build has to stop at the gate: the lease and
// the day's counters are writes into that database, and one that another project
// names is not a database this checkout's config may lease against.
//
// The shape is a real one rather than a contrived pair. /fugaro/project is what
// `fugaro update --firebase-project` writes, and a budget block carried into
// another checkout (a copied fugaro.yaml, a project renamed and reinstalled)
// finds a database whose mark came along with it: the mark alone cannot tell
// that apart from the installation's own, so without the gate the build is
// submitted and its reservation and counters land in the other installation's
// database — spend that installation never made, which its own runs are then
// refused for, while this one's builds run unleased and uncapped.
//
// The mark stays this installation's through the whole test: what refuses the
// build below is the name and nothing else, which is the call this test exists
// to hold (TestImageBuildRefusesAnotherInstallationsDatabase holds the other).
func TestImageBuildRefusesADatabaseNamingAnotherProject(t *testing.T) {
	fb, _, f := catalogBuildWorld(t)
	slug := mustSlug("bitbucket", "acme/app")
	// The installation's own database, name and mark both its own: the baseline
	// the refusals below are read against, so that "nothing was written" is a
	// statement about a path that does write.
	if _, _, err := executeBuild(t, "image", "build", "tools", "--base", "b:1"); err != nil {
		t.Fatalf("a build against a database naming its own project was refused: %v", err)
	}
	posts := buildPosts(fb)
	if posts != 1 {
		t.Fatalf("builds submitted = %d, want the first one to have gone through", posts)
	}
	if f.db.Value(budget.PathBuildLeases(slug)) == nil {
		t.Fatal("the submitted build left no lease behind, so this test's baseline is empty and its assertions below are vacuous")
	}
	leases, spend := f.db.Value(budget.PathBuildLeases(slug)), f.db.Value(budget.PathSpendGlobal(today()))

	f.db.Set(budget.PathProject, "birch")
	_, _, err := executeBuild(t, "image", "build", "tools", "--base", "b:1")
	if err == nil {
		t.Fatal("a build leased into a database naming another project succeeded")
	}
	if ExitCode(err) != ExitUserError {
		t.Fatalf("image build: exit %d, want 1 (a refusal, not an outage): %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), `belongs to project "birch"`) {
		t.Errorf("the refusal is not the name gate's own (the project the database names): %v", err)
	}
	if buildPosts(fb) != posts {
		t.Error("a refused build still reached Cloud Build")
	}
	if !reflect.DeepEqual(f.db.Value(budget.PathBuildLeases(slug)), leases) {
		t.Error("the refused build wrote a lease into the database naming another project")
	}
	if !reflect.DeepEqual(f.db.Value(budget.PathSpendGlobal(today())), spend) {
		t.Error("the refused build moved the day's counters in the database naming another project")
	}
}

// TestBitbucketTokenStatusRefusesAnotherInstallationsDatabase: a typed Bitbucket
// token's write records the add-time check's answer in the project's credential
// state (T11, R12) — the identity a run's own pull requests and comments are
// signed with — so `fugaro creds set bitbucket-token--<name>` is a writer into
// the budget database and asks the one ownership question before it writes
// anything: the record, the bundle entry and the status are all three of them
// this write's.
//
// It asks it before the VALUE is read, which is the part worth pinning here: a
// token typed at a terminal for a database that turns out not to be this
// installation's is a secret spent for nothing.
func TestBitbucketTokenStatusRefusesAnotherInstallationsDatabase(t *testing.T) {
	const name = "bitbucket-token--ci"
	f := newBitbucketFixture(t, "", repoTokenAnswers())
	f.seed(t, []byte(config.ClaudeOAuthToken+": "+credsValue(t, "existing")+"\n"))
	args := setArgs(name, repoTokenFlags(name)...)

	// The installation's own marked database: the write goes through, and what
	// it leaves is the baseline the refusals below are read against — an
	// assertion that nothing was written says nothing at all if this write wrote
	// nothing in the first place.
	if _, errOut, err := executeStdin(t, bitbucketTokenValue+"\n", args...); err != nil {
		t.Fatalf("creds set %s against the installation's own marked database was refused: %v (stderr %q)", name, err, errOut)
	}
	if n := f.writes(); n != 1 {
		t.Fatalf("%d version(s) written, want the first one to have gone through", n)
	}
	before := struct {
		doc    string
		cfg    string
		status any
		calls  int
	}{f.value(t), f.configBytes(t), f.status(t, name), len(f.site.paths())}
	if before.status == nil {
		t.Fatal("the write recorded no status, so the refusals below are asserted against nothing")
	}

	// Another installation's mark.
	f.db.Set(budget.PathMark, birchMark())
	_, _, err := executeStdin(t, bitbucketTokenValue+"\n", args...)
	refusedByTheOwnershipCheck(t, "creds set "+name, err, "nothing was written")
	if err != nil && !strings.Contains(err.Error(), "one Firebase project serves one installation") {
		t.Errorf("the refusal is not the shared one (the mark it found): %v", err)
	}
	refusedAWrite(t, f, name, before.doc, before.cfg, before.status, before.calls)

	// Data and no mark at all: the other half of the same answer.
	f.db.Set(budget.PathMark, nil)
	_, _, err = executeStdin(t, bitbucketTokenValue+"\n", args...)
	refusedByTheOwnershipCheck(t, "creds set "+name, err, "nothing was written")
	refusedAWrite(t, f, name, before.doc, before.cfg, before.status, before.calls)
}

// refusedAWrite holds one refused typed token's write to having written nothing
// at all: no bundle version, no record in the config, no status in the database
// and not one call to Bitbucket — the last of which is what says the refusal came
// before the value was read.
func refusedAWrite(t *testing.T, f *bitbucketFixture, name, doc, cfg string, status any, calls int) {
	t.Helper()
	if n := f.writes(); n != 1 {
		t.Errorf("%d bundle version(s) written, want the one the first write made", n)
	}
	if got := f.value(t); got != doc {
		t.Errorf("the refused write changed the bundle document:\n%s", got)
	}
	if got := f.configBytes(t); got != cfg {
		t.Errorf("the refused write changed the project config:\n%s", got)
	}
	if got := f.status(t, name); !reflect.DeepEqual(got, status) {
		t.Errorf("the refused write changed the status of %s: %v", name, got)
	}
	if got := len(f.site.paths()); got != calls {
		t.Errorf("the refused write asked Bitbucket %d more time(s): %v", got-calls, f.site.paths()[calls:])
	}
}

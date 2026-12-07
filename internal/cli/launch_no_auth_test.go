package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// launch_no_auth_test.go is plan task RA4 of docs/retire-agent-auth: the four
// launch gates — claudeAccountChoice and claudeAccountAllowed (run.go),
// claudeGatePins (claude_gate.go) and projectJobAgentAuth (project_job.go) —
// read no auth beyond the `""` arm the owner kept (R1, D3762, F21). The
// credentials-service switch (`credentialsServiceLaunchEnv`) is the sibling
// guard, and it is the one place a shared job's answer changed: it reads no
// auth at all now (D3768), and a repository's own job's arm is unchanged for
// both `vertex` and `""` (F5, F21).
//
// RA5's reads_no_auth_test.go holds the launcher's other files to the same
// rule with the same vocabulary; these tests are function-scoped rather than
// file-scoped because run.go and project_job.go carry auth-reading helpers the
// plan retires later (RA20, RA27), and a whole-file sweep there would fail on
// code this task does not own.

// ra4GateFuncs are the functions this task's gates live in, by file. The sweep
// names the function rather than the file so a reader added beside one of them
// is caught by that function's own task and not mistaken for this one's.
var ra4GateFuncs = map[string][]string{
	"run.go":         {"claudeAccountChoice", "claudeAccountAllowed", "contextReposRefusal"},
	"claude_gate.go": {"claudeGatePins"},
	"project_job.go": {"projectJobAgentAuth"},
}

// TestLaunchGatesReadNoAuth sweeps each gate's own body for an auth read, an
// auth-carrying helper call and an auth value literal, with RA5's vocabulary
// (authReaderAt). What it holds is that no such reader is written in the gates
// RA4 owns, which is where the task's proof lives; the launch's own tests
// (TestRunTokenRefusedWhenTheRefIsReadable, TestALaunchOnABranchFileWritingTheAuthReadsNone)
// drive the gates through the same code.
//
// Mutation (re-introduce a read, an `agent.auth` branch or a value literal):
// the sweep names the file, the line and the reader, and the test fails.
func TestLaunchGatesReadNoAuth(t *testing.T) {
	fset := token.NewFileSet()
	for path, funcs := range ra4GateFuncs {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, name := range funcs {
			fn := funcDecl(file, name)
			if fn == nil {
				t.Errorf("%s: %s is not in the file: the sweep would pass on a renamed gate without judging it", path, name)
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				reader := authReaderAt(fset, n)
				if reader == "" {
					return true
				}
				t.Errorf("%s:%d %s reads the retired auth: %s\n"+
					"every launch gate collapses to its vertex arm and names no auth (R1, D3762); "+
					"the vertex arm belongs in the doc comment, not in a branch on the key",
					path, fset.Position(n.Pos()).Line, name, reader)
				return true
			})
		}
	}
}

// TestContextRefusalNamesNoAuth is the other half of D3762 for the two
// refusals contextReposRefusal words: the question is the address the launch
// hands the job, so neither refusal names the retired key or one of its
// values, both name the fix (`fugaro update`), and both stay inside CLAUDE.md's
// 140 characters (the laconic census measures the same two literals).
func TestContextRefusalNamesNoAuth(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "run.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	fn := funcDecl(file, "contextReposRefusal")
	if fn == nil {
		t.Fatal("run.go carries no contextReposRefusal")
	}
	found := 0
	ast.Inspect(fn, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "userErr" {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		text, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		// The GitHub arm is the third refusal and the one this task does not
		// word; the two address refusals are the ones with the fix in them.
		if !strings.Contains(text, "--context needs the credentials service's address") {
			return true
		}
		found++
		if n := len([]rune(text)); n > maxMessageChars {
			t.Errorf("the address refusal is %d characters, over the %d a message gets: %q", n, maxMessageChars, text)
		}
		for _, banned := range []string{"agent.auth", "agent_auth", `auth: `} {
			if strings.Contains(text, banned) {
				t.Errorf("the address refusal names %q, the retired key: %q", banned, text)
			}
		}
		if !strings.Contains(text, "update") {
			t.Errorf("the address refusal names no fix: %q", text)
		}
		return true
	})
	if found != 2 {
		t.Fatalf("contextReposRefusal words %d address refusals, want the two --context's own (a shared job's and a repository's own job's)", found)
	}
}

// TestServiceAddressKeepsTheUnreadArm is F21's kept arm and F5's same answer:
// on a repository's own job the address is decided exactly as it was before
// the key was retired, so a `vertex` repository and a launch that could read
// no document (`""`) are handed the same answer — the installation's block,
// and its table, judge them and the auth is the fourth fact beside them.
func TestServiceAddressKeepsTheUnreadArm(t *testing.T) {
	lc := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
		Repos:              map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
	}
	want := []string{envCredentialsServiceURL + "=" + launchCredsURL}
	for _, auth := range []string{"", config.DefaultAgentAuth} {
		if got := credentialsServiceLaunchEnv(lc, "", "acme/app", auth, "", false); !slices.Equal(got, want) {
			t.Errorf("a repository's own job, auth %q: credentialsServiceLaunchEnv = %v, want %v: the own-job arm is unchanged (F5, F21)", auth, got, want)
		}
	}
	// The unread arm is the `""` arm and not a way past the installation's
	// block: an installation with no service hands nothing, as before.
	none := &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}
	if got := credentialsServiceLaunchEnv(none, "", "acme/app", "", "", false); got != nil {
		t.Errorf("an installation with no service handed %v, want none: the `\"\"` arm keeps F21's answer and the block is still its first condition", got)
	}
}

// TestALaunchOnABranchFileWritingTheAuthReadsNone pins D3762 on the CLI side:
// a branch file that still writes `agent.auth` is dropped and named, never
// refused and never honoured, because no launch gate reads the value — the ref
// under review may go on writing it, and the run it launches takes the service
// path whatever the file says. The default branch is the other side of the same
// decision (releaseBRefusal refuses the key there, X2), so this test writes the
// key on a branch and the launch resolves that branch.
//
// The two rows are the value the gate used to refuse (`cascade`, whose own
// refusal is gone with it) and the default (`vertex`), driven through the whole
// launch so a gate that quietly read the key again shows up as one row
// launching and the other refusing.
func TestALaunchOnABranchFileWritingTheAuthReadsNone(t *testing.T) {
	for _, auth := range []string{"cascade", "vertex"} {
		t.Run(auth, func(t *testing.T) {
			f := newCloudFixture(t)
			testutil.IsolateGit(t)
			f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
			dir := t.TempDir()
			testutil.Git(t, dir, "init", "-q")
			testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
			const head = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n" +
				"workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
			testutil.WriteFiles(t, dir, map[string]string{
				"fugaro.yaml": publishFilePins(t, f, head), "build.sh": "true\n", "test.sh": "true\n",
			})
			// The default branch writes no key, so releaseBRefusal has nothing
			// to refuse; the branch under it writes one.
			commitRef(t, dir, "main")
			branch := "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n" +
				"agent: { auth: " + auth + " }\n" +
				"workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
			testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": publishFilePins(t, f, branch)})
			commitRef(t, dir, "feature")
			t.Chdir(dir)
			if _, _, err := execute(t, "run", "--ref", "feature", "--run-id", "20261206-100000-aaaa", "A task"); err != nil {
				t.Fatalf("a launch on a branch file writing auth %q: %v", auth, err)
			}
			if n := len(f.run.Executions()); n != 1 {
				t.Fatalf("the launch started %d executions, want one: no gate reads the file's auth any more (R1, D3762)", n)
			}
		})
	}
}

// funcDecl is the top-level function named name in file, or nil.
func funcDecl(file *ast.File, name string) *ast.FuncDecl {
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name {
			return fn
		}
	}
	return nil
}

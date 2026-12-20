package cli

//fugaro:labels launch

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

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
// Mutation (re-introduce a read, an `auth` branch or a value literal):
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
// on a repository's own job the address is decided by the installation's block
// alone, so a launch that could read no document (`""`) is handed the same
// answer — the auth is not a fact of it (RA27, R1).
func TestServiceAddressKeepsTheUnreadArm(t *testing.T) {
	lc := &localcfg.Config{
		CredentialsService: &localcfg.CredentialsService{URL: launchCredsURL},
		Repos:              map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
	}
	want := []string{envCredentialsServiceURL + "=" + launchCredsURL}
	if got := credentialsServiceLaunchEnv(lc, "", "acme/app", "", false); !slices.Equal(got, want) {
		t.Errorf("a repository's own job: credentialsServiceLaunchEnv = %v, want %v: the own-job arm is unchanged (F5, F21)", got, want)
	}
	// The unread arm is the `""` arm and not a way past the installation's
	// block: an installation with no service hands nothing, as before.
	none := &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {Provider: "github"}}}
	if got := credentialsServiceLaunchEnv(none, "", "acme/app", "", false); got != nil {
		t.Errorf("an installation with no service handed %v, want none: the `\"\"` arm keeps F21's answer and the block is still its first condition", got)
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

// TestLaunchIgnoresARetiredOAuthTokenKey: agent.oauth_token is retired, so a
// launch whose file still writes it picks the account a file without it picks,
// whether the name is read at the ref or from the working tree's config.
func TestLaunchIgnoresARetiredOAuthTokenKey(t *testing.T) {
	const doc = "version: 1\nagent:\n  oauth_token: team-a\n"
	env := &cloudEnv{lc: &localcfg.Config{ClaudeAccounts: map[string]config.ClaudeAccount{"team-a": {}}}}

	co := &config.Config{}
	co.Agent.OAuthToken = "team-a"
	t.Run("working tree", func(t *testing.T) {
		name, _, err := claudeAccountChoice(context.Background(), env, "acme/app", "", "", "", co, nameWritten)
		if err != nil || name != config.DefaultClaudeAccount {
			t.Errorf("account = %q, %v; want %q: the retired key picked a name", name, err, config.DefaultClaudeAccount)
		}
	})

	t.Run("at the ref", func(t *testing.T) {
		testutil.IsolateGit(t)
		dir := t.TempDir()
		testutil.Git(t, dir, "init", "-q", "-b", "main")
		testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
		if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, dir, "add", "fugaro.yaml")
		testutil.Git(t, dir, "commit", "-q", "-m", "c")
		t.Chdir(dir)
		if _, read := agentAtRef(context.Background(), "acme/app", "main"); !read {
			t.Fatal("the committed file was not read: the arm under test is not reached")
		}
		name, _, err := claudeAccountChoice(context.Background(), env, "acme/app", "", "", "main", nil, nameWritten)
		if err != nil || name != config.DefaultClaudeAccount {
			t.Errorf("account = %q, %v; want %q: the retired key picked a name", name, err, config.DefaultClaudeAccount)
		}
	})
}

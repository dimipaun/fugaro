package cli

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"
)

// reads_no_auth_test.go is plan task RA5 of docs/retire-agent-auth: the guard
// that the launcher's budget pre-checks, the batch refusal, the follow-up's
// account resolution, the attach destination line and the update's
// what-will-stop listing read no `agent.auth` and name none (R1, D3762).
//
// Every reader of the retired key collapses to its `vertex` arm (R1), which is
// what every run on `main` takes (A2): the launcher's own `oauth` gate admits
// every repository, the batch refusal asks the switch the same question under
// no auth, the attach line's unclaimed model is always the project's Vertex one,
// and the listing's model-key line — whose condition read the auth — is gone
// with it. The shared helpers that still take an auth argument keep their
// signatures until RA27 (the plan's conventions): what this guard holds is that
// these files no longer call them.

// ra5LauncherFiles and ra5ListingFiles are the files plan task RA5 owns, split
// by the two questions below. The sweep names them one by one rather than a
// package, so a reader added in a file beside one of them is caught by that
// file's own task and not mistaken for this one's.
var ra5LauncherFiles = []string{"launch_budget.go", "launch_batch.go", "followup.go"}

var ra5ListingFiles = []string{"budget_stops.go", "run_attach.go"}

// authReaders are the spellings of an `agent.auth` read or an auth-carrying
// helper call, by the name a reader writes. Anything matched here is a read of
// the retired key or a call to a helper that exists only to take one.
var authReaders = map[string]bool{
	// The field itself, off the run's own configuration (Agent.Auth).
	"Auth": true,
	// The auth vocabulary (internal/config): the field's own constants and
	// predicates.
	"AgentAuths":       true,
	"DefaultAgentAuth": true,
	"KnownAgentAuth":   true,
	"AuthVertex":       true,
	"AuthAPIKey":       true,
	"AuthOAuth":        true,
	"AuthCascade":      true,
	// The helpers that take an auth to answer (the contract's list: their
	// signatures live until RA27, their callers here do not).
	"ServiceServedAuths":  true,
	"ServiceSwitchedAuth": true,
	"modelAuth":           true,
	"servedAuth":          true,
	"checkoutAgentAuth":   true,
	"repoServiceAuth":     true,
}

// authLiterals are the retired key's values as a message or a comparison writes
// them. Naming one is naming the auth the reader was supposed to stop reading,
// so a file that still prints or switches on one fails here.
var authLiterals = map[string]bool{
	`"oauth"`:   true,
	`"api-key"`: true,
	`"cascade"`: true,
	`"vertex"`:  true,
}

// TestLaunchBudgetReadsNoAuth is the launcher's half: `launch_budget.go`'s
// three `oauth`-gated pre-checks and its oauth-needs-the-service gate,
// `launch_batch.go`'s refusal of an unserved repository, and `followup.go`'s
// account resolution read no auth.
//
// Red step (RA5's own): against the branch this task was cut from, the sweep
// fails on `launch_budget.go`'s `c.Agent.Auth == "oauth"` read.
//
// Mutation (re-introduce any one read): the sweep names the file, the line and
// the reader, and the test fails on it.
func TestLaunchBudgetReadsNoAuth(t *testing.T) {
	sweepReadsNoAuth(t, ra5LauncherFiles...)
}

// TestBudgetStopsReadNoAuth is the listing's half, and the attach line's:
// budget_stops.go never had a test of its own, and the one line of it that read
// the auth — the model key that leaves the job (F26, R8) — is gone with the key
// (R1's vertex arm answers "" there, so the line could never fire).
//
// Mutation (re-introduce the read, or a field for its answer): the sweep names
// the file and the reader, and the test fails on it.
func TestBudgetStopsReadNoAuth(t *testing.T) {
	sweepReadsNoAuth(t, ra5ListingFiles...)
}

// sweepReadsNoAuth parses each named file and fails on the first auth read, the
// first auth-carrying helper call and the first auth value literal in it. It is
// a sweep over the syntax and not over types, exactly as internal/config's
// retired-key guard is: what it holds is that no such reader is written in these
// files, which is where the task's proof lives (the behavioural tests beside
// them launch through the same code).
func sweepReadsNoAuth(t *testing.T, files ...string) {
	t.Helper()
	fset := token.NewFileSet()
	for _, path := range files {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			reader := authReaderAt(fset, n)
			if reader == "" {
				return true
			}
			t.Errorf("%s:%d reads the retired auth: %s\n"+
				"every reader collapses to its vertex arm and names no auth (R1, D3762); "+
				"the vertex arm of a gate belongs in its doc comment, not in a branch on the key",
				path, fset.Position(n.Pos()).Line, reader)
			return true
		})
	}
}

// authReaderAt answers the auth read one node is, or "" for a node that reads
// none: a selector of the run's own Agent named Auth, an identifier or selector
// naming an auth constant or an auth-taking helper, and the key's value as a
// string literal.
func authReaderAt(fset *token.FileSet, n ast.Node) string {
	switch e := n.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING && authLiterals[e.Value] {
			return e.Value
		}
		return ""
	case *ast.SelectorExpr:
		if e.Sel.Name == "Auth" && isAgentConfig(fset, e.X) {
			return exprText(fset, e) + " (the run's agent.auth)"
		}
		if authReaders[e.Sel.Name] {
			return exprText(fset, e)
		}
		return ""
	case *ast.Ident:
		if authReaders[e.Name] && e.Name != "Auth" {
			return e.Name
		}
		return ""
	}
	return ""
}

// isAgentConfig reports whether a selector's receiver is the run's own agent
// configuration — the struct whose Auth field is the retired key — rather than
// some other type's `Auth`: `c.Agent`, `cfg.Agent`, `e.cfg.Agent`, and the local
// `ag` a launch holds the block under.
func isAgentConfig(fset *token.FileSet, x ast.Expr) bool {
	recv := exprText(fset, x)
	return recv == "ag" || recv == "agent" || strings.HasSuffix(recv, "Agent")
}

// exprText is one expression as its source text, for a failure that names the
// reader the way the file writes it.
func exprText(fset *token.FileSet, e ast.Expr) string {
	var b strings.Builder
	if err := printer.Fprint(&b, fset, e); err != nil {
		return ""
	}
	return b.String()
}

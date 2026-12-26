package cli

//fugaro:labels accounts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
)

// TestAccountsConvergeKeepsTheCatalogCheckForALayerProvider: a repository whose
// provider only the project layer says must reach every accounts converge, or
// the plan destroys the catalog check and its grants (#6658).
func TestAccountsConvergeKeepsTheCatalogCheckForALayerProvider(t *testing.T) {
	ownerAtTheTerminal(t)
	local := strings.Replace(addRigLocal, "owner/repo-a: { provider: github, ", "owner/repo-a: { ", 1) +
		`claude_accounts:
  team-a: { allow_data_to: [owner/repo-a] }
  team-b: { allow_data_to: [owner/repo-a] }
default_claude_account: team-a
image_catalog:
  entries:
    - name: tools
      default: true
      source: { kind: inline, inline: "FROM example.invalid/base\n" }
`
	r := newAddRigWith(t, local)
	layer := "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  git: { provider: github }\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.cfg), "aurora.repos.yaml"), []byte(layer), 0o600); err != nil {
		t.Fatal(err)
	}
	openEmptyPoolHold(t)
	vars := filepath.Join(r.root(), infra.VarsFile)
	for _, args := range [][]string{
		{"accounts", "add", "--shared", "team-c"},
		{"accounts", "alias", "set", "reviewer", "team-b"},
		{"accounts", "alias", "rm", "reviewer"},
		{"accounts", "switch", "team-a", "team-b"},
		{"accounts", "rm", "team-c"},
	} {
		if err := os.Remove(vars); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		out, errOut, err := executeOwnerStdin(t, addToken()+"\n", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out, errOut)
		}
		data, err := os.ReadFile(vars)
		if err != nil {
			t.Fatalf("%v converged no installation: %v\n%s\n%s", args, err, out, errOut)
		}
		var doc struct {
			CatalogCheck *catalogCheckVars `json:"catalog_check"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.CatalogCheck == nil {
			t.Errorf("%v: the tfvars carry no catalog_check, so the apply destroys it", args)
		}
	}
}

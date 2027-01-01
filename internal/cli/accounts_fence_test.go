package cli

//fugaro:labels accounts,update

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// fenceAddr is what the reported plan destroyed: recreatable, so no guard
// refuses its delete (#6658).
const fenceAddr = "module.installation.google_cloud_scheduler_job.catalog_check"

// fenceChange is a change of that schedule as its module wrote it, which is what
// the managed gate judges on the update's door.
func fenceChange(actions ...string) planChange {
	c := change(fenceAddr, actions...)
	was := map[string]any{"region": "us-east5", "http_target": []any{map[string]any{
		"uri":         "https://run.googleapis.com/v2/projects/" + initProject + "/locations/us-east5/jobs/fugaro-catalog-check:run",
		"http_method": "POST",
		"oauth_token": []any{map[string]any{"service_account_email": "fugaro-scheduler@" + initProject + ".iam.gserviceaccount.com"}},
	}}}
	c["change"].(map[string]any)["before"] = was
	return c
}

const fenceLocal = `claude_accounts:
  team-a: { allow_data_to: [owner/repo-a] }
  team-b: { allow_data_to: [owner/repo-a] }
default_claude_account: team-a
providers:
  router:
    kind: anthropic-compat
    base_url: ` + providerKeyBaseURL + `
    auth: bearer
    secret: router-api-key
    models: ["deepseek/*"]
    allow_data_to: [owner/repo-a]
`

// installationCalls is how often terraform sub ran in the installation root.
func (r *initRig) installationCalls(t *testing.T, sub string) int {
	t.Helper()
	n := 0
	for _, c := range r.loggedCalls(t) {
		if c.Args[0] == sub && filepath.Base(c.Dir) == "installation" {
			n++
		}
	}
	return n
}

// TestAccountsConvergeNeverDeletes: a plan that removes something of the
// installation root is left to `fugaro update`, whichever accounts command
// planned it, and the policy is published all the same (D5030, D5032, D5033).
func TestAccountsConvergeNeverDeletes(t *testing.T) {
	commands := []struct {
		name string
		args []string
		// also is a line that stands beside the one naming the update.
		also string
	}{
		{"add", []string{"accounts", "add", "--shared", "team-c"}, ""},
		{"add provider key", []string{"accounts", "add", "--shared", "router", "--type", "openrouter"}, ""},
		{"add anthropic key", []string{"accounts", "add", "--shared", "direct", "--type", "anthropic"}, "run `fugaro creds set credential-direct-key`"},
		{"switch", []string{"accounts", "switch", "team-a", "team-b"}, ""},
		{"rm", []string{"accounts", "rm", "team-c"}, ""},
	}
	for _, plan := range []struct {
		name    string
		changes []planChange
		held    string
	}{
		{"delete", []planChange{fenceChange("delete"), change("module.installation.google_storage_bucket.runs", "update")}, "nothing was applied: the plan removes 1 resource; run `fugaro update`"},
		{"replace", []planChange{fenceChange("delete", "create"), change(fenceAddr+"_two", "create", "delete")}, "nothing was applied: the plan removes 2 resources; run `fugaro update`"},
		{"update only", []planChange{fenceChange("update")}, ""},
	} {
		t.Run(plan.name, func(t *testing.T) {
			ownerAtTheTerminal(t)
			r := newAddRigWith(t, addRigLocal+fenceLocal)
			openEmptyPoolHold(t)
			r.setPlanAt(t, "installation", plan.changes...)
			for _, c := range commands {
				applies := r.installationCalls(t, "apply")
				out, errOut, err := executeOwnerStdin(t, addToken()+"\n", c.args...)
				if err != nil {
					t.Fatalf("%s: %v\n%s\n%s", c.name, err, out, errOut)
				}
				applied := r.installationCalls(t, "apply") - applies
				if plan.held == "" {
					if applied == 0 || strings.Contains(out, accountsUpdateLeftLine) {
						t.Errorf("%s: %d applies of a plan that removes nothing:\n%s\n%s", c.name, applied, out, errOut)
					}
					continue
				}
				if applied != 0 {
					t.Errorf("%s: applied a plan that removes something", c.name)
				}
				if !strings.Contains(errOut, plan.held) {
					t.Errorf("%s: the run does not say %q:\n%s", c.name, plan.held, errOut)
				}
				if got := lastLine(out); got != accountsUpdateLeftLine {
					t.Errorf("%s: last line %q, want %q", c.name, got, accountsUpdateLeftLine)
				}
				if strings.Contains(out, "Nothing else to run") || !strings.Contains(out, c.also) {
					t.Errorf("%s: the answer is wrong about what is left:\n%s", c.name, out)
				}
				if lc := r.addLocal(t); lc.LogView != "" {
					t.Errorf("%s: the config was written from a root nothing applied", c.name)
				}
				_, inNode := r.policy(t).Accounts["team-c"]
				if want := c.name != "rm"; inNode != want {
					t.Errorf("%s: the published node names team-c = %v, want %v", c.name, inNode, want)
				}
			}
			if got := r.policy(t).DefaultClaudeAccount; got != "team-b" {
				t.Errorf("the published default account is %q, want the switch's team-b", got)
			}
			p, _, err := loadPendingSteps(r.addLocal(t))
			if err != nil {
				t.Fatal(err)
			}
			if held := plan.held != ""; len(p.Steps) != 0 || (p.LastApply == "") != held {
				t.Errorf("after accounts rm: %d steps owed, last apply %q; held = %v", len(p.Steps), p.LastApply, held)
			}
			if d := r.run.JobDeletes(); len(d) != 0 {
				t.Errorf("deleted jobs %v", d)
			}
		})
	}
}

// fenceServicesRig is an installation with both services, whose workspace
// roster names a person the intake does not admit yet.
func fenceServicesRig(t *testing.T) *addRig {
	t.Helper()
	fakeTerraform(t)
	withVersion(t, convergeRelease)
	r := newAddRigWith(t, addRigLocal+wsOwnerTable+wsOwnerCap)
	seedAddSharedRows(t, r)
	roster, err := workspace.EncodeRoster(&workspace.Roster{
		Version: workspace.RosterVersion, Mechanism: workspace.MechanismSA,
		People: []workspace.Person{{Address: "ada@example.com", Kind: workspace.KindHuman, External: true}},
		Admins: []string{"ada@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	path, err := workspace.PathRoster(initProjectName)
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set(path, json.RawMessage(roster))
	return r
}

// TestAccountsConvergeNeverDeletesAroundTheServices is the fence at the second
// apply of the installation root, the one that fills the services' URLs (F11,
// F17).
func TestAccountsConvergeNeverDeletesAroundTheServices(t *testing.T) {
	remove, update := fenceChange("delete"), fenceChange("update")
	const movedURL = "https://fugaro-intake-moved.us-east5.run.app"
	moved := func(t *testing.T, r *addRig) {
		out := intakeServiceOutput()
		out["url"] = movedURL
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
			"credentials_service": credentialsServiceOutput(), "intake": out})}
	}
	for _, tc := range []struct {
		name           string
		prepare        func(*testing.T, *addRig)
		plans          []planChange // one plan each, in order
		planned, apply int
		line, url      string
	}{
		{"a roster change alone is left to update", nil, []planChange{update}, 1, 1, "", intakeServiceURL},
		{"a roster change and a delete", nil, []planChange{remove}, 1, 0, "nothing was applied: the plan removes 1 resource; run `fugaro update`", intakeServiceURL},
		{"a moved URL is applied", moved, []planChange{update, update}, 2, 2, "", movedURL},
		{"a second plan that deletes", moved, []planChange{update, remove}, 2, 1, "applied, except 1 removal; run `fugaro update`", intakeServiceURL},
		// The outputs know no service yet: the fenced plan was to create it.
		{"a first service and a delete", func(t *testing.T, r *addRig) {
			r.script["output"] = map[string]any{"stdout": outputsJSON(t)}
		}, []planChange{remove}, 1, 0, "nothing was applied: the plan removes 1 resource; run `fugaro update`", intakeServiceURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fenceServicesRig(t)
			if tc.prepare != nil {
				tc.prepare(t, r)
			}
			var shows []any
			for _, c := range tc.plans {
				shows = append(shows, map[string]any{"stdout": planJSON(t, c)})
			}
			r.script["show@installation"] = shows
			r.script["show -json@installation"] = map[string]any{"stdout": "{}"}
			r.save(t)

			out, errOut := r.add(t, "team-a")

			if got := r.installationCalls(t, "plan"); got != tc.planned {
				t.Errorf("%d plans, want %d", got, tc.planned)
			}
			if got := r.installationCalls(t, "apply"); got != tc.apply {
				t.Errorf("%d applies, want %d", got, tc.apply)
			}
			if held := lastLine(out) == accountsUpdateLeftLine; held != (tc.line != "") || !strings.Contains(errOut, tc.line) {
				t.Errorf("want the line %q and a last line to match:\n%s\n%s", tc.line, out, errOut)
			}
			intake, _ := r.tfvars(t)["intake"].(map[string]any)
			if intake["url"] != tc.url || intake["people"] != nil {
				t.Errorf("the tfvars' intake is %v, want the URL %s and no people", intake, tc.url)
			}
			if _, ok := r.policy(t).Accounts["team-a"]; !ok {
				t.Error("the account was not published")
			}
		})
	}
}

// TestUpdateStillDeletes: the plan the accounts commands leave is the one the
// upgrade applies.
func TestUpdateStillDeletes(t *testing.T) {
	r := updateRig(t)
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.setPlanAt(t, "installation", fenceChange("delete"))
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s\n%s", err, out, errOut)
	}
	if r.installationCalls(t, "apply") == 0 {
		t.Errorf("update did not apply the deleting plan:\n%s\n%s", out, errOut)
	}
}

// TestAccountsAddEndsOnTheLineThatStoresTheToken: with the bundle write failed
// and the converge held, `fugaro update` alone would leave the old token in the
// bundle, so `creds set` is the last line and the update is before it.
func TestAccountsAddEndsOnTheLineThatStoresTheToken(t *testing.T) {
	cmd := &cobra.Command{}
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	accountsAddReport(cmd, &localcfg.Config{}, nil, "team-c", "", "1", "none", accountsListDoc{}, "", errors.New("the bundle was not written"), true)
	if last := lastLine(out.String()); !strings.Contains(last, "fugaro creds set claude-oauth-token-team-c") {
		t.Errorf("the last line is %q, want the creds set line:\n%s", last, out.String())
	}
	if !strings.Contains(out.String(), accountsUpdateLeftLine) {
		t.Errorf("the update is not named:\n%s", out.String())
	}
}

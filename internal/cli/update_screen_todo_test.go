package cli

//fugaro:labels update

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestUpdateScreenToDoKeepsTheWholeInstruction: an undone step's To do item is
// its instruction whole, including what a parenthesis in it says to do.
func TestUpdateScreenToDoKeepsTheWholeInstruction(t *testing.T) {
	e, out, _ := screenRun(t)
	detail := "the policy was not published because the node moved (run fugaro update again after the other run ends)"
	e.endScreen(&initflow.Result{Stages: []initflow.StageResult{
		{Name: initflow.Policy, State: initflow.Skipped, Undone: true, Detail: detail},
	}})
	if !strings.Contains(out.String(), "(run fugaro update again after the other run ends)") {
		t.Errorf("the To do item is cut:\n%s", out)
	}
}

// TestUpdateScreenFilesAStepWithNoGroup: a step the groups do not know is still
// named on the screen, under Other.
func TestUpdateScreenFilesAStepWithNoGroup(t *testing.T) {
	e, out, _ := screenRun(t)
	e.endScreen(&initflow.Result{Stages: []initflow.StageResult{
		{Name: "A step nobody grouped", State: initflow.Changed, Summary: "did a new thing"},
	}})
	if !strings.Contains(out.String(), "Other  did a new thing") {
		t.Errorf("the step is missing from the group lines:\n%s", out)
	}
}

// TestUpdateScreenToDoNamesTheGrantAfterAMarkOnlyMigration: the marker-only
// migration leaves the person one numbered To do item, on the screen proper.
func TestUpdateScreenToDoNamesTheGrantAfterAMarkOnlyMigration(t *testing.T) {
	screenOnly(t)
	noAgentSession(t)
	legacy := []string{"group:eng@example.com", "domain:example.com"}
	_, db := accessRig(t, legacy, legacy, legacy, legacy)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update failed: %v\n%s\n%s", err, out, errOut)
	}
	item := regexp.MustCompile(`(?m)^\s+\d+\. grant a role in the grants node: fugaro update --firebase-project <gcp-project-id> --budget-admin, naming every budget admin$`)
	screen := screenOf(out)
	if i := strings.Index(screen, "To do"); i < 0 || !item.MatchString(screen[i:]) {
		t.Errorf("the screen's To do list lacks the grant item:\n%s", screen)
	}
	out, errOut, err = executeStdin(t, "", "update", "--admin", "user:new@example.com", "--admin", legacy[0], "--admin", legacy[1])
	if err != nil {
		t.Errorf("a list naming a person fails right after the update: %v\n%s", err, accessOut(out, errOut, err))
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:new@example.com (admin)"}) {
		t.Errorf("the node holds %v, want the person the list named", got)
	}
}

// TestAMigrationThatNamesAPersonOwesNoGrant: one run that records the marker and
// lands its own --admin has made the first grant, so nothing is left to do.
func TestAMigrationThatNamesAPersonOwesNoGrant(t *testing.T) {
	noAgentSession(t)
	legacy := []string{"group:eng@example.com"}
	_, db := accessRig(t, legacy, legacy, legacy, legacy)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--admin", "user:new@example.com", "--admin", legacy[0])
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatal(all)
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:new@example.com (admin)"}) {
		t.Errorf("the node holds %v, want the person the run named", got)
	}
	if strings.Contains(all, "need a grant in the node") || strings.Contains(all, "grant a role in the grants node") {
		t.Errorf("the run asks for the grant it just made:\n%s", all)
	}
}

// TestAGrantStillOwedIsSaid: an operator is not the admin the To do asks for, and
// a list that failed to land made no grant at all.
func TestAGrantStillOwedIsSaid(t *testing.T) {
	legacy := []string{"group:eng@example.com"}
	for name, c := range map[string]struct {
		flag string
		deny bool
	}{"only an operator is named": {flag: "--operator"}, "the list cannot be written": {flag: "--admin", deny: true}} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			_, db := accessRig(t, legacy, legacy, legacy, legacy)
			if c.deny {
				db.Deny(accesslib.PathNode)
			}
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "update", c.flag, "user:new@example.com", c.flag, legacy[0])
			all := accessOut(out, errOut, err)
			if (err != nil) != c.deny {
				t.Fatal(all)
			}
			if !strings.Contains(all, "now need a grant in the node") {
				t.Errorf("the run does not say a grant is still needed:\n%s", all)
			}
		})
	}
}

// TestAGroupOnlyInstallationTakesItsFirstGrant: after a marker-only migration
// `fugaro user grant` writes the node, and the next update keeps the groups.
func TestAGroupOnlyInstallationTakesItsFirstGrant(t *testing.T) {
	noAgentSession(t)
	legacy := []string{"group:eng@example.com"}
	r, db := accessRig(t, legacy, legacy, legacy, legacy)
	userPairAs(t, accessMember(t, "owner@example.com"))
	fakeTerminal(t)
	grant := []string{"user", "grant", "user:new@example.com", "--role", "admin", "--scope", "project"}
	if out, errOut, err := executeStdin(t, "", grant...); err == nil || !strings.Contains(ErrorText(err), "Run fugaro update first") {
		t.Fatalf("an installation nobody has migrated took a grant: %v\n%s%s", err, out, errOut)
	}
	// Asked directly: the fake refuses the parents of a denied path as well, so
	// the command would stop at an earlier read.
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	db.DenyRead(accesslib.PathMigrated)
	if err := userPairDrift(t.Context(), &localcfg.Config{Terraform: localcfg.Terraform{Operators: legacy}}, cl, accesslib.Node{}); err == nil {
		t.Error("a marker that cannot be read let the grant through")
	}
	db.DenyRead("")
	for _, args := range [][]string{{"update"}, grant, {"update"}} {
		if out, errOut, err := executeStdin(t, "", args...); err != nil {
			t.Fatalf("fugaro %v: %v\n%s", args, err, accessOut(out, errOut, err))
		}
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:new@example.com (admin)"}) {
		t.Errorf("the node holds %v", got)
	}
	if got := members(r.tfvars(t)["operators"]); !slices.Equal(got, []string{legacy[0], "user:new@example.com"}) {
		t.Errorf("the plan's admins are %v, want the group and the person", got)
	}
}

// TestUpdateScreenSumsResourcesInAGroup: two Terraform stages in one group read
// as one total, not two counts.
func TestUpdateScreenSumsResourcesInAGroup(t *testing.T) {
	e, out, _ := screenRun(t)
	e.endScreen(&initflow.Result{Stages: []initflow.StageResult{
		{Name: initflow.Installation, State: initflow.Changed, Summary: resourcesText(1, false)},
		{Name: initflow.Rules, State: initflow.Changed, Summary: "published the rules"},
		{Name: initflow.Compute, State: initflow.Changed, Summary: resourcesText(2, false)},
	}})
	if !strings.Contains(out.String(), "Infrastructure  3 cloud resources updated, published the rules\n") {
		t.Errorf("the group does not sum its resources:\n%s", out)
	}
}

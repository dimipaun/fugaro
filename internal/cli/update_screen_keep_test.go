package cli

//fugaro:labels update,init

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestScreenLineKeepsWhatAPersonMustRead: each row is a line the update path
// really prints, in its own words; a keyword family dropped from screenKeeps
// hides its rows from the screen and fails them here (G1, G8).
func TestScreenLineKeepsWhatAPersonMustRead(t *testing.T) {
	kept := []string{
		"⚠ CONFIRM (project aurora, GCP project proj-1234): this checkout's repository is not one of the project's yet.",
		"⚠ CONFIRM (project aurora): this layer loosens what a run may reach",
		"⚠ RETIRE (project aurora, GCP project proj-1234, repo api): 3 Cloud Run jobs",
		"⚠ This change retires 3 Cloud Run jobs of api: 3 go away; the lists are in /tmp/x",
		"the run stopped after the state removal, so 2 jobs are alive in GCP with nothing managing them:",
		"This is a managed project: deleting or replacing fugaro's own resources in it is its owner's decision, and this plan was not applied.",
		"Warning: the project layer still writes defaults.agent.auth",
		"This release is always a budget. Before this update changes anything, what will stop:",
		"This update moves the runs' identity to the credentials service. Before it changes anything:",
		"alice can no longer launch: a launch is admitted by the caller's own address now, so name each person it holds",
		"The policy is saved, not live: it needs an admin, or `fugaro update` at a terminal.",
		"craft_pools nightly not published: run fugaro update, or give it principal: {kind: project}",
		"the credentials service is not deployed: project aurora's config names no Firebase project",
		"3 runs in flight: update waits for none and changes nothing they hold, and these steps can still reach them:",
		"Left for you: add the repository to the project",
		"Applying infrastructure changes failed: exit status 1",
		"fugaro: could not read the project layer: permission denied",
		"cannot reach the credentials service; run fugaro doctor",
		"update stopped at the policy step: fix: run fugaro update again",
		"the preload image's inputs changed: its rebuild starts now (Cloud Build, about two minutes, billable), rather than at its weekly schedule",
		"pause.mode: /repo/fugaro.yaml said off; it now writes on_exhausted: [halt]. Review it with git diff and commit it.",
		"acme/api: removed agent.auth from fugaro.yaml: its runs go out on the project's Anthropic key",
		"removed deploy-token from the credentials service's bundle; revoke it in Bitbucket",
		"adds the resident orchestrator: fugaro-orch will run the service, holding the launcher's grants and iam.serviceAccounts.signJwt",
		"wrote the default profile standard to the local config: a workflow that names no profile runs on it; it admits acme/api",
		"this publish loosens the published policy: limits.max_run_usd 5 -> 50",
		"policy changes: pool paid, accounts, model_routing",
		"this widens the workspace, which is the owner's own step",
		"the policy was refused: its generation is older than the published one",
		// The two IAM lines setup keeps on the screen after the second security
		// review of #6674: each is a plain line whose only hold on the screen is
		// its keyword family, so a keyword dropped from screenKeeps hides the
		// binding it announces or grants the signer with no test noticing.
		"set up the managed state bucket gs://fugaro-managed-tfstate-proj-1234 and bound the deployer (roles/storage.objectAdmin) and the operators (roles/storage.objectViewer) to it",
		"The token signer lacks the issuer_minter grant for the credentials service: applying the Firebase root",
	}
	for _, l := range kept {
		if !screenLine(l) {
			t.Errorf("the screen hides a line a person must read: %q", l)
		}
	}
	logOnly := []string{
		"recorded the published project layer's generation in /tmp/x/project.yaml (backup at /tmp/x/project.yaml.bak)",
		"mapped 12 workflows onto 4 catalog entries (2 new); nothing has to be applied for runs to work, and the lines above are optional cleanup",
		"Plan: 1 to create.",
		"Checking the base image against the catalog",
		"repo api: image us-docker.pkg.dev/proj/fugaro/api:abc123 is current",
	}
	for _, l := range logOnly {
		if screenLine(l) {
			t.Errorf("the screen keeps an informational line: %q", l)
		}
	}
}

// TestUpdateScreenShowsASkipThatLeftItsWorkOwed: a stage that did not do its
// work (Skipped, Undone) is a line on the update screen and an item in the
// To do list, where a plain skip is neither.
func TestUpdateScreenShowsASkipThatLeftItsWorkOwed(t *testing.T) {
	s := unadoptedShapes[0]
	_, db, _ := unadoptedRig(t, s)
	db.Set(projectpolicy.PathShared(), staleBudgetNode())
	fakeTerminal(t)
	out, errOut, err := executeScreen(t, "", "update")
	if err != nil {
		t.Fatalf("the update stopped: %v\n%s%s", err, out, errOut)
	}
	screen := out + errOut
	name := initflow.DisplayName(initflow.Policy)
	if l := stepLineOf(reportLines(screen), initflow.Policy); !strings.HasPrefix(l, markWarned+" "+name) {
		t.Errorf("the policy stage left its work owed and has no line on the screen: %q\n%s", l, screen)
	}
	i := strings.Index(screen, "To do")
	if i < 0 {
		t.Fatalf("the screen has no To do list:\n%s", screen)
	}
	todo := screen[i:]
	if !strings.Contains(todo, name+": ") {
		t.Errorf("the To do list does not carry the owed policy step:\n%s", screen)
	}
}

// TestAKeptIndentedLineKeepsTheLinesUnderIt: the gate's audit rules sit two
// levels under a header that is itself indented, and are as unhideable as it.
func TestAKeptIndentedLineKeepsTheLinesUnderIt(t *testing.T) {
	e, _, _ := screenRun(t)
	r := e.r
	for _, l := range []string{
		"  the gate recorded the rules below and did not refuse this plan on them\n",
		"    a binding to a container this plan does not write\n",
		"    another rule that fired\n",
	} {
		if r.logOnly([]byte(l)) {
			t.Errorf("the line is log-only: %q", l)
		}
	}
	if !r.logOnly([]byte("a plain line after the block\n")) {
		t.Error("the block's end did not end it")
	}
}

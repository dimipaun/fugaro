package cli

//fugaro:labels update

import "testing"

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
		"This is a managed project: deleting or replacing fugaro's own resources in it is its owner's decision, and nothing was applied.",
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
		"the policy was refused: its generation is older than the published one",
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

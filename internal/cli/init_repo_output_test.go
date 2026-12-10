package cli

//fugaro:labels init

import (
	"strings"
	"testing"
)

// What the standalone --repo door prints, on the terminal and in the log.
//
// The owner ran `fugaro update --repo` in a sandbox checkout on 2026-11-24 and
// read two terraform init banners, every "Refreshing state" line, Terraform's
// whole plan with its resource blocks and attribute paths, and a refusal that
// ended by telling them — the owner of that project, at their own terminal —
// to hand the refusal to the project's owner. None of it said what the update
// was doing. These tests are the owner's answer, and they are one property
// each: Terraform's own output goes to the log and only the log, the step's
// one line carries the counts and where the rest is, and the refusal a person
// reads is short, bounded and addressed to them.

// terraformNoise is what terraform prints on a run of its own: the init
// banner, a refresh line, and the plan in Terraform's words rather than
// Fugaro's. The four strings are the ones the owner named, and the door's
// terminal may carry none of them.
const terraformNoise = "Initializing the backend...\n" +
	"Refreshing state... [id=projects/proj-1234/locations/us-east5/jobs/fugaro-acme-sandbox-app]\n" +
	"# module.repo.google_service_account.job will be created\n" +
	"resource \"google_service_account\" \"job\" {\n"

// terraformNoiseMarks are those strings, one by one, for the assertions below.
var terraformNoiseMarks = []string{"Initializing", "Refreshing state", "will be created", `resource "google_`}

// readOut is everything a run of the door put in front of the person who ran
// it: what it printed, and the refusal or failure it returned — which is the
// command's own text and is printed under `fugaro:` by PrintFailure, the one
// line the harness holds no writer for.
func readOut(out, errOut string, err error) string {
	if err == nil {
		return out + errOut
	}
	return out + errOut + err.Error()
}

// repoOutputRig is the door's rig at a terminal: the checkout of acme/sandbox,
// ready to plan, with no retirement and no cloud to speak of. The plan each
// test scripts at the repository root is what the run plans.
func repoOutputRig(t *testing.T) *initRig {
	t.Helper()
	r := newInitRig(t)
	// The repository door converges nothing (runInitRepo, and not the engine's
	// converge), so TN1's stop is not in its way and this test's subject is the
	// refusal of a project nothing flags: the guard's own sentence, hints and
	// all, which a managed project replaces with the owner's.
	r.unmarkedInstallation(t)
	r.repoReady(t)
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "oauth", "aurora", "")))
	fakeTerminal(t)
	return r
}

// repoDeletePlan scripts a plan at the repository root holding one delete per
// address, which the guard refuses one for one: the count a test wants to read
// back off the terminal is the number it passes here.
func repoDeletePlan(t *testing.T, r *initRig, addrs ...string) {
	t.Helper()
	var changes []planChange
	for _, a := range addrs {
		changes = append(changes, retireChange(a, "google_storage_bucket_iam_member", "delete"))
	}
	r.setPlanAt(t, "repo", changes...)
	r.script["plan"] = map[string]any{"exit": 2} // the plan changes something
	r.save(t)
}

// `--repo` is hidden and deprecated, not removed (UO4a, D3461): it still
// converges the one checkout, and the door says once, on stderr, which command
// covers the whole project instead. The red step is the help: the flag shows
// there the moment it is unhidden, and the note is what tells a reader who
// typed it that plain `fugaro update` is the one to run.
func TestUpdateRepoFlagHidden(t *testing.T) {
	for door, build := range doorCommands {
		cmd := build()
		f := cmd.Flags().Lookup("repo")
		if f == nil {
			t.Fatalf("fugaro %s declares no --repo: the door still takes it (D3461)", door)
		}
		if !f.Hidden {
			t.Errorf("fugaro %s offers --repo in its help, and plain %s covers every repository of the project", door, door)
		}
	}
	repoOutputRig(t) // the checkout at a terminal, which the flag still takes
	out, errOut, err := executeStdin(t, "", "update", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	if !strings.Contains(out+errOut, "plain `fugaro update` covers every repository") {
		t.Errorf("the door does not say that plain `fugaro update` covers every repository:\n%s%s", out, errOut)
	}
	// One line, and it is the door's own: --print-vars' variables own stdout,
	// and a note about a flag is not one of them.
	notes := 0
	for _, line := range strings.Split(out+errOut, "\n") {
		if strings.HasPrefix(line, "--repo is deprecated") {
			notes++
		}
	}
	if notes != 1 {
		t.Errorf("%d deprecation notes, want one:\n%s%s", notes, out, errOut)
	}
}

// repointChange is one grant this release re-points: the same principal bound
// to the same role, at the same address, with the container or the service
// under it moved. Terraform plans it as ["delete","create"], which is what the
// guard refuses and what no `--retire` can admit — the address is one the spec
// still produces on both sides.
func repointChange(addr, typ, moved, before, after string) planChange {
	const member = "serviceAccount:job@proj-1234.iam.gserviceaccount.com"
	const role = "roles/secretmanager.secretAccessor"
	return planChange{"address": addr, "type": typ, "change": map[string]any{
		"actions": []string{"delete", "create"},
		"before":  map[string]any{"member": member, "role": role, moved: before},
		"after":   map[string]any{"member": member, "role": role, moved: after},
	}}
}

// repointedGrants is the owner's own five, in shape: the job's App key
// accessor and the credentials service's invoker grant, on the two workflows
// their repository deploys.
func repointedGrants() []planChange {
	var out []planChange
	for _, w := range []string{"web", "web_belong"} {
		out = append(out,
			repointChange(`module.repo.module.workflow["`+w+`"].google_secret_manager_secret_iam_member.job["github-app-key"]`,
				"google_secret_manager_secret_iam_member", "secret_id",
				"fugaro-acme-sandbox-github-app-key-9f2", "fugaro-project-acme-github-app-key-3c1"),
			repointChange(`module.repo.module.workflow["`+w+`"].google_cloud_run_v2_service_iam_member.credentials[0]`,
				"google_cloud_run_v2_service_iam_member", "location",
				"us-east5", "europe-west1"),
		)
	}
	return out
}

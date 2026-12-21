package cli

//fugaro:labels init

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// An installation at the previous shape, whose profile job carries the
// orchestrator's hand-made job-runner row, converges with the one command: the
// row goes with a line, the service's own row stays, and the next run says
// nothing.
func TestInitRemovesTheOrchestratorsHandGrant(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationCredentialsPlan("create", r.credentialsRef())...)
	credentialsOutputs(t, r)
	const role = "projects/proj-1234/roles/fugaroJobRunner"
	const orch = "serviceAccount:fugaro-orch@proj-1234.iam.gserviceaccount.com"
	const svc = "serviceAccount:fugaro-credentials@proj-1234.iam.gserviceaccount.com"
	if _, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("first update: %v\n%s", err, errOut)
	}
	names := profileJobNames(t)
	if len(names) == 0 {
		t.Fatal("the installation declares no profile job")
	}
	job := names[0]
	readyProfileJob(r.run, job)
	r.run.SetJobPolicy(job, gcpfake.Binding{Role: role, Members: []string{orch, svc}})

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	const line = "removed the orchestrator's hand-made job grant on 1 jobs; launches go through the credentials service"
	if !strings.Contains(out+errOut, line) {
		t.Errorf("no line for the removed grant:\n%s%s", out, errOut)
	}
	if got := r.run.PolicySetOf(job); len(got) != 1 || len(got[0].Members) != 1 || got[0].Members[0] != svc {
		t.Errorf("the policy now is %+v, want the service's row alone", got)
	}

	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("second update: %v\n%s%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, "hand-made job grant") {
		t.Errorf("the repeat run says it again:\n%s%s", out, errOut)
	}
}

// While the credentials service is not on this release (here: a development
// build, which names no release) the orchestrator's row stays and the run warns
// once; the update that finds the service current removes it, and the next is
// silent. A run with no row says nothing either way.
func TestInitKeepsTheOrchestratorsHandGrantUntilTheServiceMoves(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationCredentialsPlan("create", r.credentialsRef())...)
	credentialsOutputs(t, r)
	const role = "projects/proj-1234/roles/fugaroJobRunner"
	const orch = "serviceAccount:fugaro-orch@proj-1234.iam.gserviceaccount.com"
	if _, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("first update: %v\n%s", err, errOut)
	}
	names := profileJobNames(t)
	if len(names) == 0 {
		t.Fatal("the installation declares no profile job")
	}
	job := names[0]
	readyProfileJob(r.run, job)
	const warn = "the orchestrator's job grant stays: the credentials service is not on this release yet"

	release := Version
	Version = "dev"
	t.Cleanup(func() { Version = release })
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || strings.Contains(out+errOut, warn) {
		t.Fatalf("no row, dev build: err %v, the run warns:\n%s%s", err, out, errOut)
	}

	r.run.SetJobPolicy(job, gcpfake.Binding{Role: role, Members: []string{orch}})
	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("held update: %v\n%s%s", err, out, errOut)
	}
	// The screen prints a stage's warning where it ran and again in the stage's
	// own result line, as it does for every stage: at most those two.
	if n := strings.Count(out+errOut, warn); n < 1 || n > 2 {
		t.Errorf("the held run says %q %d times, want it kept with one warning:\n%s%s", warn, n, out, errOut)
	}
	if got := r.run.PolicySetOf(job); got != nil {
		t.Errorf("the held run wrote the policy %+v", got)
	}

	Version = release
	out, errOut, err = executeStdin(t, "", "update")
	if err != nil || !strings.Contains(out+errOut, "removed the orchestrator's hand-made job grant on 1 jobs") {
		t.Fatalf("the current run: err %v, no removal line:\n%s%s", err, out, errOut)
	}
	out, errOut, err = executeStdin(t, "", "update")
	if err != nil || strings.Contains(out+errOut, "hand-made job grant") || strings.Contains(out+errOut, warn) {
		t.Errorf("the repeat run is not silent (err %v):\n%s%s", err, out, errOut)
	}
}

// readyProfileJob is a deployed profile job: Cloud Run reports it Ready, so the
// update leaves it alone (a not-Ready one with no state row is a failed create's
// leftover).
func readyProfileJob(f *gcpfake.Run, job string) {
	f.SetJobJSON(job, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+job+`","labels":{"`+gcp.LabelManaged+`":"`+gcp.ManagedValue+`","`+gcp.LabelProfile+`":"standard","`+gcp.LabelEntry+`":"base"},"terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"}}`)
}

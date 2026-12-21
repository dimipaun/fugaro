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
	r.run.SetJob(job, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: "standard", gcp.LabelEntry: "base"}, "image")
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

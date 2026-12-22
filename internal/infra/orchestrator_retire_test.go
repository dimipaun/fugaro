package infra

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

func TestOrchestratorRetireAllowDeleteNamesOnlyTheOrchestratorsDeletes(t *testing.T) {
	change := func(addr string, actions ...string) tf.ResourceChange {
		return tf.ResourceChange{Address: addr, Change: tf.Change{Actions: actions}}
	}
	plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		change("module.installation.google_service_account.orchestrator[0]", "delete"),
		change("module.installation.google_cloud_run_v2_service.orchestrator[0]", "delete"),
		change("module.installation.google_project_iam_custom_role.state_read[0]", "delete"),
		change("module.installation.google_cloud_scheduler_job.orchestrator_tick[0]", "create"),
		change("module.installation.google_service_account.orchestrator_extra[0]", "delete"),
		change("module.installation.google_service_account.credentials[0]", "delete"),
	}}
	want := []string{
		"module.installation.google_cloud_run_v2_service.orchestrator[0]",
		"module.installation.google_project_iam_custom_role.state_read[0]",
		"module.installation.google_service_account.orchestrator[0]",
	}
	if got := OrchestratorRetireAllowDelete(plan); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := OrchestratorRetireAllowDelete(nil); got != nil {
		t.Fatalf("a nil plan named %q", got)
	}
}

// Every resource orchestrator.tf declares is one the retirement may delete,
// apart from the pairing key, which leaves the state instead: a resource added
// to the file and not here would make the retirement's plan refused.
func TestOrchestratorRetireCoversEveryOrchestratorResource(t *testing.T) {
	src, err := os.ReadFile("../../deploy/terraform/gcp/modules/installation/orchestrator.tf")
	if err != nil {
		t.Fatal(err)
	}
	decl := regexp.MustCompile(`(?m)^resource "([a-z0-9_]+)" "([a-z0-9_]+)"`)
	found := decl.FindAllStringSubmatch(string(src), -1)
	if len(found) == 0 {
		t.Fatal("orchestrator.tf declares no resource")
	}
	for _, m := range found {
		addr := "module.installation." + m[1] + "." + m[2] + "[0]"
		if addr == OrchestratorPairingKeyAddress {
			continue
		}
		plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{{Address: addr, Change: tf.Change{Actions: []string{"delete"}}}}}
		if got := OrchestratorRetireAllowDelete(plan); len(got) != 1 {
			t.Errorf("%s is declared in orchestrator.tf and the retirement does not admit its delete", addr)
		}
	}
}

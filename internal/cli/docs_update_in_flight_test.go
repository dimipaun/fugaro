package cli

//fugaro:labels unplaced

import (
	"os"
	"strings"
	"testing"
)

// TestDocsUpdateInFlightInstallationRowCarriesTheOrchestrator (mobile plan task
// P5.1b): the resident orchestrator's account and section 4.3's bindings ride
// the installation step of `fugaro update`, so
// docs/design/update-in-flight.md's own row for that step has to say so — and
// say the half that matters for a run in flight, which is that the one existing
// resource it changes is the credentials service's revision, and that an
// installation that cannot carry the block plans none.
//
// The row is the step's, and not a row of its own, because the document's table
// is one row per `initStages` step (its own sentence, "The steps are
// `initStages` … in the order the update door runs them") and this task adds no
// step: the account is one more resource in an apply that already happens, which
// is the whole of the HARD RULE — `fugaro update` is the upgrade, with no
// second operator command.
func TestDocsUpdateInFlightInstallationRowCarriesTheOrchestrator(t *testing.T) {
	const path = "docs/design/update-in-flight.md"
	doc := readDoc(t, path)
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| installation |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no `| installation |` row: the table is the audit of every update step, and the step the resident orchestrator's account is created by is gone", path)
	}
	for _, want := range []string{"orchestrator.tf", "P5.1b", "ensureOrchestratorBlock", "plans none", "FUGARO_ORCHESTRATOR_ACCOUNTS", "CarriedOrchestrator"} {
		if !strings.Contains(row, want) {
			t.Errorf("%s's installation row does not say %q: the account rides that step, and the row is where a reader learns what the step creates, which revision it changes and that an installation that cannot carry the block plans none\n\nrow: %s", path, want, row)
		}
	}

	// The row names a file this repository ships: a doc that cites the module
	// the account is created by is worth nothing if the module moved.
	if _, err := os.Stat("../../deploy/terraform/gcp/modules/installation/orchestrator.tf"); err != nil {
		t.Errorf("%s's installation row names deploy/terraform/gcp/modules/installation/orchestrator.tf, which this tree does not hold: %v", path, err)
	}

	// The writer is a function of the CLI and not a field of the installation
	// root's spec (internal/infra's InstallationSpec, whose json tags are the
	// tfvars keys): the key is written once into the document and carried by
	// every later prepare, which is what the row says. The carry is read here
	// because the row states it.
	tfvars, err := os.ReadFile("../../internal/infra/tfvars.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(tfvars), `json:"orchestrator`) {
		t.Errorf("internal/infra/tfvars.go carries an orchestrator key in its spec: %s's installation row says the block is written once by ensureOrchestratorBlock and carried, and a spec field would recompose it on every run", path)
	}
	if !strings.Contains(string(tfvars), "func CarriedOrchestrator(") {
		t.Errorf("internal/infra/tfvars.go has no CarriedOrchestrator: %s's installation row says a block the installation holds is carried across an update, and a prepare that drops it hands Terraform the document of the account's and its five bindings' removal — which D1551 refuses for the identity", path)
	}
}

// TestDocsUpdateInFlightRepositoryRowCarriesTheMountDrop (KS13, R10, R13): the
// mounts release B takes off a served repository's job come off in the step the
// table already has — the checkout's own Terraform root — so its row has to say
// so, and has to say the half that matters for a run in flight: a working
// execution keeps the environment it started with, and the run that meets the
// rewritten job is the paused one the orchestrator resumes on it. A repository
// the service does not serve keeps every mount (R13), which is the other half
// of the claim, and the row is where a reader checks it.
//
// The switch and the drop are read as the row spells them, because the row's
// claim is about the plan: `dropModelMounts` is Go's own rule for the mounts
// and `credentials_service_serves` is the fact it is gated on, and a row that
// named the two as one would hide the repository they come apart for (a
// `vertex` one, D3326; KS14 took the module's own model clause out beside
// them).
func TestDocsUpdateInFlightRepositoryRowCarriesTheMountDrop(t *testing.T) {
	const path = "docs/design/update-in-flight.md"
	doc := readDoc(t, path)
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| repository |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no `| repository |` row: the table is the audit of every update step, and the step KS13 takes the model mounts off in is gone", path)
	}
	for _, want := range []string{
		"KS13", "R10", "R13", "dropModelMounts", "credentials_service_serves",
		"mountsDropReachesPausedRuns", "PAUSED", "keeps every mount",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("%s's repository row does not say %q: the mounts come off that step, and the row is where a reader learns which repository keeps them and which run in flight meets the drop\n\nrow: %s", path, want, row)
		}
	}

	// The line the note prints for it is the step's own gate, so the two files
	// have to name one another: a row about a drop the note never mentions is a
	// reach the note's own contract ("the note names every one this run can
	// take") does not carry.
	src, err := os.ReadFile("../../internal/cli/update_in_flight.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "model mounts: a paused run resumes without them") {
		t.Errorf("internal/cli/update_in_flight.go prints no line for the mount drop %s's repository row names: the note is one short line per step (KS13, R10)", path)
	}
}

// TestDocsUpdateInFlightRowCarriesTheReleasedContainerDelete (KS15, R7, D3005):
// the deletion this release adds is the retirement's own last step, so
// docs/design/update-in-flight.md's table has a row for it beside the rows the
// other retirement steps already have — and the row has to carry the two facts a
// reader of the note comes for: that the class deleted is exactly the containers
// no job mounts, so no run in flight is reached, and that nothing else is ever
// deleted. The order is part of the row's claim too (F35): the container and its
// grants leave Terraform's state before the API delete, because a grant left in
// state fails the next apply once its container is gone.
//
// The row and the line are held together the same way the mount drop's are: the
// note prints one short line per step it can reach a run with, and silence over
// a deletion would be the reading the note exists to prevent.
func TestDocsUpdateInFlightRowCarriesTheReleasedContainerDelete(t *testing.T) {
	const path = "docs/design/update-in-flight.md"
	doc := readDoc(t, path)
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| retire, a repository's released model container (KS15, D3005, R7) |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no row for KS15's released model container: the table is the audit of every update step, and the step a repository's old model secret is deleted by is gone", path)
	}
	for _, want := range []string{
		"KS15", "D3005", "R7", "CopiedModelSecrets", "RetireCopiedModelSecrets", "RetireSplit",
		"SecretDeleteLabels", "retireDelete", "deleteReleasedContainer", "extraSecrets",
		"no `.tf` file changes", "no job mounts", "Nothing else is ever deleted",
		"an operator's update deletes nothing", "oldModelSecretsGo",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("%s's released-container row does not say %q: the row is where a reader learns which container the update deletes, in what order, and that no run in flight and no other secret is reached\n\nrow: %s", path, want, row)
		}
	}

	src, err := os.ReadFile("../../internal/cli/update_in_flight.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "model container: an unmounted model secret of a served repository is deleted") {
		t.Errorf("internal/cli/update_in_flight.go prints no line for the release %s's row names: the note is one short line per step that can reach a run (KS15, R6)", path)
	}
}

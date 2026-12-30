package cli

//fugaro:labels unplaced

import (
	"os"
	"strings"
	"testing"
)

// TestDocsUpdateInFlightDefaultProfilesRowCarriesTheJobSwitch (J4, D3602,
// D3604): the job-model switch runs inside the default-job-shapes step —
// createDefaultJobShapes — and the note prints one line for it, so
// docs/design/update-in-flight.md's row for that step has to name the reach.
// The reach is the paused run alone: a running run keeps the execution and the
// job it started on, and the mapping is read only at a launch, which is what a
// resume is.
//
// The row and the line are held together the way the mount drop's are: a row
// about a reach the note never mentions is a reach the note's own contract
// ("the note names every one this run can take") does not carry, and a line
// without a row is a step the table, which is the audit of every update step,
// does not judge.
func TestDocsUpdateInFlightDefaultProfilesRowCarriesTheJobSwitch(t *testing.T) {
	const path = "docs/design/update-in-flight.md"
	doc := readDoc(t, path)
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| default job shapes |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no `| default job shapes |` row: the table is the audit of every update step, and the step the job-model switch runs in is gone", path)
	}
	for _, want := range []string{
		"J4", "D3604", "jobModelSwitch", "update_job_model.go",
		"workflow-to-catalog-entry", "job-shape jobs", "per-account jobs", "paused",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("%s's default-job-shapes row does not say %q: the job-model switch runs in that step, and the row is where a reader learns that a paused run resumes onto the job-shape jobs while a running one keeps the job it started on\n\nrow: %s", path, want, row)
		}
	}

	// The line the note prints for it is the step's own gate, so the two files
	// have to name one another: the note is one short line per step that can
	// reach a run.
	src, err := os.ReadFile("../../internal/cli/update_in_flight.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "job model switch: a paused run resumes on the job-shape jobs") {
		t.Errorf("internal/cli/update_in_flight.go prints no line for the job-model switch %s's default-job-shapes row names: the note is one short line per step that can reach a run (J4)", path)
	}
}

// TestDocsUpdateInFlightRowNamesTheProviderWindow: the step that takes a
// job shape's provider out of the published node has a row, and the row names the
// window the owner accepted (job-model P4, F31): which run it reaches, when it
// ends, and that a run past bootstrap is untouched. The note prints a line for it.
func TestDocsUpdateInFlightRowNamesTheProviderWindow(t *testing.T) {
	const path = "docs/design/update-in-flight.md"
	var row string
	for _, line := range strings.Split(readDoc(t, path), "\n") {
		if strings.HasPrefix(line, "| policy, the job shape's provider and the per-forge defaults") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no row for the provider's removal", path)
	}
	for _, want := range []string{"past bootstrap is untouched", "bootstraps", "0.42.x launcher", "catalog rebuild", "upgrade", "removeRetiredJobShapeKeys"} {
		if !strings.Contains(row, want) {
			t.Errorf("%s's provider row does not say %q\n\nrow: %s", path, want, row)
		}
	}
	src, err := os.ReadFile("../../internal/cli/update_in_flight.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "job_shapes: a run that starts on an image of an earlier release is refused until the rebuild") {
		t.Errorf("internal/cli/update_in_flight.go prints no line for the provider's removal")
	}
}

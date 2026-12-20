package cli

//fugaro:labels run

import (
	"strings"
	"testing"
	"time"
)

func TestRunWriteReadonlyFlag(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261219-120000-abcd", "--write-readonly", "Refresh the graph"); err != nil {
		t.Fatal(err)
	}
	if !readSpec(t, f, "20261219-120000-abcd").WriteReadonly {
		t.Fatal("--write-readonly did not set the task field")
	}
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261219-120001-abcd", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(taskJSON(t, f, "20261219-120001-abcd"), `"write_readonly"`) {
		t.Fatal("a launch without the flag wrote the field")
	}
}

func TestFollowUpDropsWriteReadonly(t *testing.T) {
	f := newCloudFixture(t)
	root := firstRunSpec(rootID)
	root.WriteReadonly = true
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if readSpec(t, f, fuID).WriteReadonly {
		t.Fatal("the follow-up inherited write_readonly")
	}
}

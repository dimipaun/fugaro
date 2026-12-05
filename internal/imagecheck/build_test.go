package imagecheck

import (
	"strings"
	"testing"
	"time"
)

// A build record is written by a binary that is not the one reading it, so an
// unknown field is ignored and a record with no version is refused: the same
// rule the image record's own reader keeps.
func TestParseBuildReadsWhatItKnows(t *testing.T) {
	rec := &Build{Version: 1, Repo: "acme/app", Workflow: "app", BuildID: "b0001", Region: "us-east5",
		Project: "proj-1234", Status: "FAILURE", FailedStep: "credential", SubmittedAt: time.Now().UTC()}
	data := []byte(`{"version":1,"repo":"acme/app","workflow":"app","build_id":"b0001","region":"us-east5","project":"proj-1234","status":"FAILURE","failed_step":"credential","something_newer":true}`)
	got, err := ParseBuild(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.BuildID != rec.BuildID || got.FailedStep != "credential" || !got.Failed() {
		t.Errorf("the record read as %+v, want the build above", got)
	}
	if _, err := ParseBuild([]byte(`{"repo":"acme/app"}`)); err == nil {
		t.Error("a record with no version was read")
	}
}

// Failed is what fugaro image status prints the build line for: a build whose
// end nobody saw is not one that failed, since it may still be running.
func TestBuildFailedOnlyWhenAnEndWasSeen(t *testing.T) {
	for _, c := range []struct {
		status string
		want   bool
	}{
		{"", false}, {"QUEUED", false}, {"WORKING", false}, {"SUCCESS", false},
		{"FAILURE", true}, {"TIMEOUT", true}, {"CANCELLED", true}, {"INTERNAL_ERROR", true},
	} {
		b := &Build{Version: 1, Status: c.status}
		if got := b.Failed(); got != c.want {
			t.Errorf("a build with status %q reports Failed = %v, want %v", c.status, got, c.want)
		}
	}
	var nilBuild *Build
	if nilBuild.Failed() {
		t.Error("no record at all reports a failure")
	}
}

// The command the record is read with is built from the record alone: the
// region is where the build was submitted, which fugaro image status cannot
// derive from its own config.
func TestBuildLogCommandNamesTheBuildAndWhereItRan(t *testing.T) {
	b := &Build{BuildID: "b0001", Region: "us-east5", Project: "proj-1234"}
	if got, want := b.LogCommand(), "gcloud builds log b0001 --region us-east5 --project proj-1234"; got != want {
		t.Errorf("LogCommand() = %q, want %q", got, want)
	}
	if got := (&Build{BuildID: "b0001"}).LogCommand(); got != "" {
		t.Errorf("a record with no region gave %q, want no command", got)
	}
	if got := (&Build{Region: "us-east5"}).LogCommand(); got != "" {
		t.Errorf("a record with no build gave %q, want no command", got)
	}
}

// The key is the build record's own object beside the image record's: the two
// are different writers (the operator's fugaro and the build's record step) and
// neither overwrites the other.
func TestBuildKeyIsBesideTheImageRecord(t *testing.T) {
	if got, want := BuildKey("bitbucket_acme_app", "app"), "builds/bitbucket_acme_app/app/build.json"; got != want {
		t.Errorf("BuildKey = %q, want %q", got, want)
	}
	if BuildKey("s", "w") == RecordKey("s", "w") || BuildKey("s", "w") == CheckKey("s", "w") {
		t.Error("the build record's key is one of the other two objects'")
	}
	if strings.HasSuffix(BuildKey("s", "w"), "image.json") {
		t.Error("the build record would overwrite the image record")
	}
}

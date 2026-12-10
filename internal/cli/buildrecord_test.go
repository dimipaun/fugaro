package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/imagecheck"
)

// buildRecordAt writes r where the submission writes it: imagecheck.BuildKey
// of the workflow's slug, in the fixture's runs bucket.
func buildRecordAt(t *testing.T, f *cloudFixture, r imagecheck.Build) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, imagecheck.BuildKey(mustSlug("bitbucket", "acme/app"), r.Workflow), string(data))
}

// TestImageStatusNamesTheLastFailedBuild: a build that fails at its credential
// step never reaches its own record step, so the runs bucket holds no
// image.json for it and fugaro had nothing to name — which is the report this
// change answers. The build record written at submission is what makes such a
// build findable: its ID, the region it ran in, the step it stopped at and the
// command that reads its log.
//
// The submission that writes it is the converge's own first build and fugaro
// image refresh (submitAndWait, init.go, whose own tests assert the record it
// leaves); the derived build this test used to drive that submission through
// is gone (D3817), so the record is written here as that submission writes it
// and what the test holds is the reader: drop the `last build:` line from
// runImageStatus and it fails.
func TestImageStatusNamesTheLastFailedBuild(t *testing.T) {
	_, f := cloudBuildCheckout(t, false)
	ended := time.Now().UTC().Truncate(time.Second)
	rec := imagecheck.Build{Version: 1, BuildID: "b0001", Repo: "acme/app", Workflow: "app",
		Region: "us-east5", Project: "proj-1234", FugaroVersion: Version, BaseRef: "b:1",
		// The step the owner's build stopped at: the credential step is where a
		// build that cannot mint its own identity token fails.
		Status: "FAILURE", FailedStep: "credential", FinishedAt: &ended}
	buildRecordAt(t, f, rec)
	for _, want := range []struct{ name, got, want string }{
		{"the build ID", rec.BuildID, "b0001"},
		{"the region it ran in", rec.Region, "us-east5"},
		{"the project it ran in", rec.Project, "proj-1234"},
		{"the repository", rec.Repo, "acme/app"},
		{"the workflow", rec.Workflow, "app"},
		{"the CLI that submitted it", rec.FugaroVersion, Version},
		{"the base image it was given", rec.BaseRef, "b:1"},
		{"the status it ended on", rec.Status, "FAILURE"},
		{"the step it stopped at", rec.FailedStep, "credential"},
	} {
		if want.got != want.want {
			t.Errorf("the build record's %s is %q, want %q", want.name, want.got, want.want)
		}
	}

	// fugaro image status reads it back, from the config of the repository
	// whose workflow it is (the fixture's own entry names web; this checkout
	// has app).
	pointRepoWorkflows(t, "acme/app", "[app]")
	out, _, err := execute(t, "image", "status", "--repo", "acme/app")
	if err != nil {
		t.Fatalf("image status: %v", err)
	}
	const want = "last build: b0001 ended FAILURE at step credential (us-east5): gcloud builds log b0001 --region us-east5 --project proj-1234"
	if !strings.Contains(out, want) {
		t.Errorf("image status does not print the failed build:\n%s\nwant a line with:\n%s", out, want)
	}

	// The same record is on the machine-readable shape, as a field of the row.
	js, _, err := execute(t, "image", "status", "--repo", "acme/app", "--json")
	if err != nil {
		t.Fatalf("image status --json: %v", err)
	}
	var doc imageStatusOut
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatalf("image status --json does not read: %v (%s)", err, js)
	}
	if len(doc.Workflows) != 1 || doc.Workflows[0].Build == nil || doc.Workflows[0].Build.FailedStep != "credential" {
		t.Errorf("image status --json carries no failed build: %s", js)
	}
}

// TestImageStatusPrintsNoBuildLineForABuildThatSucceeded: the line is there to
// make a failure findable, and a build that ended SUCCESS leaves the image
// record to say what it built.
func TestImageStatusPrintsNoBuildLineForABuildThatSucceeded(t *testing.T) {
	_, f := cloudBuildCheckout(t, false)
	buildRecordAt(t, f, imagecheck.Build{Version: 1, BuildID: "b0001", Repo: "acme/app", Workflow: "app",
		Region: "us-east5", Project: "proj-1234", Status: "SUCCESS"})
	pointRepoWorkflows(t, "acme/app", "[app]")
	out, _, err := execute(t, "image", "status", "--repo", "acme/app")
	if err != nil {
		t.Fatalf("image status: %v", err)
	}
	if strings.Contains(out, "last build:") {
		t.Errorf("image status prints a failed-build line for a build that succeeded:\n%s", out)
	}
}

// pointRepoWorkflows rewrites the local config's workflow list for repo, so a
// test whose checkout's workflow is not the fixture's own can read image
// status back.
func pointRepoWorkflows(t *testing.T, repo, list string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	line := "  " + repo + ": { provider: bitbucket, base_branch: main, workflows: [web] }"
	if !strings.Contains(string(data), line) {
		t.Fatalf("the fixture config's %s line has changed:\n%s", repo, data)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), line, strings.Replace(line, "[web]", list, 1), 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

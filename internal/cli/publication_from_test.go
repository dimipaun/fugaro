package cli

//fugaro:labels run

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	upID   = "20261017-120000-beef"
	downID = "20261018-120000-abcd"
)

func seedUpstream(t *testing.T, f *cloudFixture, pubs ...runstore.Publication) {
	t.Helper()
	seedSpec(t, f, firstRunSpec(upID), false)
	rec := prRecord(upID, "", 3, 1)
	rec.Publications = pubs
	writeRecord(t, f, upID, rec)
}

func TestPublicationFromWritesTask(t *testing.T) {
	f := newCloudFixture(t)
	seedUpstream(t, f,
		runstore.Publication{Name: "api", Version: "1.2.3", Status: runstore.PublicationPublished},
		runstore.Publication{Name: "client", Version: "2.0.0", Status: runstore.PublicationReused})
	launch := func(names ...string) error {
		args := []string{"run", "--repo", "acme/app", "--workflow", "web", "--run-id", downID}
		for _, n := range names {
			args = append(args, "--publication-from", upID+":"+n)
		}
		_, _, err := execute(t, append(args, "Add a feature")...)
		return err
	}
	if err := launch("api", "client"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, downID)
	want := []task.PublicationInput{{Name: "api", Version: "1.2.3", Run: upID, Repo: "acme/app", PR: 3}, {Name: "client", Version: "2.0.0", Run: upID, Repo: "acme/app", PR: 3}}
	if !slices.Equal(spec.PublicationInputs, want) || spec.Task != "Add a feature" {
		t.Fatalf("inputs = %v, task = %q", spec.PublicationInputs, spec.Task)
	}
	if err := launch("api", "client"); err != nil {
		t.Fatalf("the same flags must repeat the stored launch: %v", err)
	}
	if err := launch("api"); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "already holds a different task") {
		t.Fatalf("a repeat with different inputs = %v", err)
	}
}

func TestPublicationFromRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"failed", "publication api of run " + upID + " is failed", []string{"--workflow", "web", "--publication-from", upID + ":api", "x"}},
		{"missing", "has no publication nope", []string{"--workflow", "web", "--publication-from", upID + ":nope", "x"}},
		{"no run", "20261001-120000-0000", []string{"--workflow", "web", "--publication-from", "20261001-120000-0000:api", "x"}},
		{"no name", "use <run-id>:<name>", []string{"--workflow", "web", "--publication-from", upID, "x"}},
		{"review", "takes no publication", []string{"--recipe", "review-only", "--pr", "7", "--publication-from", upID + ":api"}},
		{"retry", "--publication-from", []string{"--retry", downID, "--publication-from", upID + ":api"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			seedUpstream(t, f, runstore.Publication{Name: "api", Status: runstore.PublicationFailed})
			args := tc.args
			if tc.name != "retry" {
				args = append([]string{"--repo", "acme/app"}, args...)
			}
			wantRefused(t, f, tc.want, append([]string{"run"}, args...)...)
		})
	}
}

func TestPublicationFromOnFollowUp(t *testing.T) {
	f := newCloudFixture(t)
	repoConfigWithPublications(t)
	seedUpstream(t, f, runstore.Publication{Name: "lib", Version: "9.9.9", Status: runstore.PublicationPublished})
	root := firstRunSpec(rootID)
	root.PublicationInputs = []task.PublicationInput{{Name: "lib", Version: "1.2.3", Run: upID}}
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--publication-from", upID+":lib", "also rename x"); err != nil {
		t.Fatal(err)
	}
	want := []task.PublicationInput{{Name: "lib", Version: "9.9.9", Run: upID, Repo: "acme/app", PR: 3}}
	if got := readSpec(t, f, fuID).PublicationInputs; !slices.Equal(got, want) {
		t.Fatalf("follow-up inputs = %v", got)
	}
}

func TestPublicationFromRepoPR(t *testing.T) {
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(upID), false)
	rec := prRecord(upID, "", 3, 1)
	rec.Repo = "Acme/App.git"
	rec.Publications = []runstore.Publication{{Name: "api", Version: "1.2.3", Status: runstore.PublicationPublished}}
	writeRecord(t, f, upID, rec)
	noPR := "20261017-120000-cafe"
	seedSpec(t, f, firstRunSpec(noPR), false)
	rec = prRecord(noPR, "", 3, 1)
	rec.PR, rec.Publications = nil, []runstore.Publication{{Name: "client", Version: "2.0.0", Status: runstore.PublicationPublished}}
	writeRecord(t, f, noPR, rec)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--workflow", "web", "--run-id", downID,
		"--publication-from", upID+":api", "--publication-from", noPR+":client", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	want := []task.PublicationInput{
		{Name: "api", Version: "1.2.3", Run: upID, Repo: "acme/app", PR: 3},
		{Name: "client", Version: "2.0.0", Run: noPR, Repo: "acme/app"},
	}
	if got := readSpec(t, f, downID).PublicationInputs; !slices.Equal(got, want) {
		t.Fatalf("inputs = %+v, want %+v", got, want)
	}
}

// result.json is written by the upstream run's own job, so a repo it names
// that is not the one the run is stored under is never cloned from.
func TestPublicationFromRefusesForeignRepo(t *testing.T) {
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(upID), false)
	rec := prRecord(upID, "", 3, 1)
	rec.Repo = "acme/evil"
	rec.Publications = []runstore.Publication{{Name: "api", Version: "1.2.3", Status: runstore.PublicationPublished}}
	writeRecord(t, f, upID, rec)
	wantRefused(t, f, "names acme/evil", "run", "--repo", "acme/app", "--workflow", "web", "--publication-from", upID+":api", "x")
}

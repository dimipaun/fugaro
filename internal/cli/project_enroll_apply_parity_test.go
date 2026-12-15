package cli

//fugaro:labels project,update

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
)

// profileJobNames is the profile jobs the installation's last composed spec
// declares: what the Terraform apply keeps and what it deletes the rest of.
func profileJobNames(t *testing.T) []string {
	t.Helper()
	dir, err := infra.InstallationWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	data, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ProfileJobs map[string]infra.ProfileJob `json:"profile_jobs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(doc.ProfileJobs))
}

// TestUpdateAfterReposAddPlansNoDelete: the enrolment applies the installation
// from the spec `update` would compose, so the `update` that follows declares
// the same profile jobs and deletes none (F4). A config with no default profile
// is the state the add door used to plan from a different document.
//
// Mutation (run, restore): make createDefaultProfiles return for this door
// again: the enrolment declares no profile job and update declares standard's.
func TestUpdateAfterReposAddPlansNoDelete(t *testing.T) {
	local := enrolRigLocal
	local = strings.Replace(local, local[strings.Index(local, "profiles:"):strings.Index(local, "\nrepos:")+1], "", 1)
	r := enrolRigOver(t, local)
	if _, errOut, err := r.enrol(t, enrolRepo); err != nil {
		t.Fatalf("enrol: %v\n%s", err, errOut)
	}
	added := profileJobNames(t)
	// The update stops on the repository's own secret, after the installation stage this test reads.
	if _, _, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Logf("update: %v", err)
	}
	if updated := profileJobNames(t); !slices.Equal(added, updated) {
		t.Errorf("the enrolment declared profile jobs %v and update %v: the update would delete the difference", added, updated)
	}
	if len(profileJobNames(t)) == 0 {
		t.Errorf("no profile job was declared at all")
	}
}

// TestReposAddDoorMapsWorkflowImagesLikeUpdate: the job-model mapping the
// profile-job launcher reads is written by the enrolment too, so the apply and
// the node it publishes carry what the update after it would write.
//
// Mutation (run, restore): guard migrateJobModelImages on the update door alone.
func TestReposAddDoorMapsWorkflowImagesLikeUpdate(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.r.o.door = reposAddDoorName
	e.r.res.Outputs = nil
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML,
		map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages["bitbucket/acme/app/web"]; got == "" {
		t.Errorf("the enrolment mapped no workflow: %v", e.lc.WorkflowImages)
	}
}

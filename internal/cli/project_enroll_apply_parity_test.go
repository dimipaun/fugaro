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
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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
// Mutation (run, restore): make createDefaultJobShapes return for this door
// again: the enrolment declares no profile job and update declares standard's.
func TestUpdateAfterReposAddPlansNoDelete(t *testing.T) {
	local := enrolRigLocal
	local = strings.Replace(local, local[strings.Index(local, "job_shapes:"):strings.Index(local, "\nrepos:")+1], "", 1)
	r := enrolRigOver(t, local)
	if _, errOut, err := r.enrol(t, enrolRepo); err != nil {
		t.Fatalf("enrol: %v\n%s", err, errOut)
	}
	if disk, err := os.ReadFile(r.cfg); err != nil || !strings.Contains(string(disk), "job_shapes:") || !strings.Contains(string(disk), "standard:") {
		t.Errorf("the local config on disk holds no default profile after add (%v):\n%s", err, disk)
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
// Mutation (run, restore): guard migrateJobModelImages on the update door alone, or drop the noBuild return in startJobModelBuilds; or pass plan.old to the stages.
func TestReposAddDoorMapsWorkflowImagesLikeUpdate(t *testing.T) {
	r := newInitRig(t)
	e := repoJobImagesEngine(t, r)
	e.r.o.door = reposAddDoorName
	e.r.res.Outputs = nil
	useJobModelRepos(t, jobModelView("bitbucket", "acme/app", jobModelDockerfileYAML,
		map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	built := recordJobModelBuilds(t)
	e.r.o.noBuild = true

	e.migrateJobModelImages(t.Context())

	if got := e.lc.WorkflowImages["bitbucket/acme/app/web"]; got == "" {
		t.Errorf("the enrolment mapped no workflow: %v", e.lc.WorkflowImages)
	}
	if got := built(); len(got) != 0 {
		t.Errorf("the enrolment started the builds %v: the first build is update's billable step", got)
	}
}

const enrolImageYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web:\n    image: { apt: [jq] }\n    commands: { build: sh build.sh, test: sh test.sh }\n"

// enrolWithAPublishedKey is the enrolment rig over a checkout whose workflow
// carries an image definition (so the add door maps it), with a node that holds
// the key of another repository this run does not read.
func enrolWithAPublishedKey(t *testing.T) *addRig {
	t.Helper()
	r := enrolRig(t)
	enrolCheckoutAt(t, enrolImageYAML, true)
	node := addPolicyNode()
	raw, err := json.Marshal(projectpolicy.WorkflowImages{"github/owner/repo-z/web": "team"})
	if err != nil {
		t.Fatal(err)
	}
	var block map[string]any
	if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	// Enrolled, as a teammate's is: a key of a repository off the allow-list is a removed one's, and goes (#6707).
	node["allow_repos"] = []string{"github/owner/repo-a", "github/owner/repo-z"}
	node["workflow_images"] = block
	r.db.Set(projectpolicy.PathShared(), node)
	return r
}

// TestReposAddKeepsAnotherRepositorysPublishedWorkflowImage: the add door runs
// update's job-model step, and the node it publishes keeps the key a teammate
// published for a repository this command did not read.
//
// Mutation (run, restore): seed the map empty again in migrateJobModelImages, or drop
// the AdmitRepo check in dropUnenrolledMappings.
func TestReposAddKeepsAnotherRepositorysPublishedWorkflowImage(t *testing.T) {
	r := enrolWithAPublishedKey(t)
	if out, errOut, err := r.enrol(t, enrolRepo); err != nil {
		t.Fatalf("enrol: %v\n%s\n%s", err, out, errOut)
	}
	got := r.policy(t).WorkflowImages
	if got["github/owner/repo-z/web"] != "team" {
		t.Errorf("the published workflow_images = %v: the other repository's key is gone", got)
	}
	if got["github/owner/repo-b/web"] == "" {
		t.Errorf("the published workflow_images = %v: the enrolled repository is not mapped", got)
	}
}

// TestReposAddLowerCasesTheWorkflowImageKey: a mixed-case spelling enrols under
// the one key the launch looks up.
func TestReposAddLowerCasesTheWorkflowImageKey(t *testing.T) {
	r := enrolWithAPublishedKey(t)
	if out, errOut, err := r.enrol(t, "Owner/Repo-B"); err != nil {
		t.Fatalf("enrol: %v\n%s\n%s", err, out, errOut)
	}
	got := r.policy(t).WorkflowImages
	if got["github/owner/repo-b/web"] == "" {
		t.Errorf("the published workflow_images = %v, want the lower-cased key github/owner/repo-b/web", got)
	}
	for k := range got {
		if k != strings.ToLower(k) {
			t.Errorf("the key %q is not lower-cased", k)
		}
	}
}

// TestReposAddKeepsTheKeyOfAWorkflowThatPinsTheDefault: update keeps a key whose
// workflow names its entry with image_name:, even when that entry is the default
// in the catalog and the node, so the enrolment writes it too.
//
// Mutation (run, restore): drop the Source check before workflowKeyRedundant in reposEnrolmentImage.
func TestReposAddKeepsTheKeyOfAWorkflowThatPinsTheDefault(t *testing.T) {
	r := enrolRig(t)
	enrolCheckout(t, strings.Replace(enrolCheckoutYAML, "web: {", "web: { image_name: team,", 1))
	node := addPolicyNode()
	node["image_catalog"] = map[string]any{"entries": []any{
		map[string]any{"name": "team", "default": true, "source": map[string]any{"kind": "inline", "inline": "FROM scratch\n"}},
	}}
	r.db.Set(projectpolicy.PathShared(), node)
	if _, _, err := r.enrol(t, enrolRepo, "--no-apply"); err != nil {
		t.Fatal(err)
	}
	if got := r.addLocal(t).WorkflowImages[enrolWorkflowKey]; got != "team" {
		t.Errorf("workflow_images = %v, want %s = team", r.addLocal(t).WorkflowImages, enrolWorkflowKey)
	}
}

package infra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	scheduler "google.golang.org/api/cloudscheduler/v1"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// rootDestroy is what destroying an installation's roots needs.
type rootDestroy struct {
	c                  *Clients
	gcpProject, region string
	// firebaseProject is TeardownInput.FirebaseProject: gcpProject or "" means
	// it is not a separate one.
	firebaseProject    string
	stateBucket        string
	managedStateBucket string
	workdir            string
	terraform          func(*Workdir) (*tf.TF, error)
	// only limits which roots are planned and destroyed; nil is all. Every root's state is
	// read either way, to know which service accounts are Fugaro's.
	only []string
}

type cloudJob struct{ project, region, name string }

// stateRoot is one root with a state, opened.
type stateRoot struct {
	name string
	t    *tf.TF
	// remove are the addresses that leave the state without being destroyed
	// by terraform: what is left, and the protected jobs.
	remove []string
	jobs   []cloudJob
}

type rootDestroyPlan struct {
	roots []stateRoot
	// left is what is taken out of the state and stays, in words.
	left []string
	// buckets are the ones the states hold, emptied before the destroy.
	buckets []string
	// secrets are the secret IDs the states hold.
	secrets map[string]bool
	// ours are the members that are accounts these states created.
	ours map[string]bool
	// tick is the cloud orchestrator's scheduler job; zero when there is none.
	tick cloudJob
}

// rootOrder destroys what hangs on the installation before the installation,
// whose state holds the service accounts the others grant to.
var rootOrder = []string{"managed", "repos", "workspace", "compute", "firebase", "installation"}

func rootRank(name string) int {
	kind, _, _ := strings.Cut(name, "/")
	return slices.Index(rootOrder, kind)
}

type stateResource struct {
	Address string `json:"address"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	Values  struct {
		Project            string `json:"project"`
		Location           string `json:"location"`
		Region             string `json:"region"`
		Name               string `json:"name"`
		Email              string `json:"email"`
		Member             string `json:"member"`
		Role               string `json:"role"`
		InstanceID         string `json:"instance_id"`
		DeletionProtection bool   `json:"deletion_protection"`
		DisableOnDestroy   bool   `json:"disable_on_destroy"`
		SecretID           string `json:"secret_id"`
	} `json:"values"`
}

func stateResources(m tf.StateModule) ([]stateResource, error) {
	var out []stateResource
	for _, raw := range m.Resources {
		var r stateResource
		// An entry that cannot be read may be one that has to be left.
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("reading a resource of the state: %w", err)
		}
		if r.Mode != "data" {
			out = append(out, r)
		}
	}
	for _, c := range m.ChildModules {
		rs, err := stateResources(c)
		if err != nil {
			return nil, err
		}
		out = append(out, rs...)
	}
	return out, nil
}

type stateRef struct{ name, bucket, prefix string }

// stateRefs are the roots with a state in the two state buckets. A state that
// is none of Fugaro's roots is refused: nothing here knows what it holds, and
// the bucket it is in is deleted afterwards.
func stateRefs(ctx context.Context, in rootDestroy) ([]stateRef, error) {
	var out []stateRef
	for _, b := range []struct {
		bucket  string
		managed bool
	}{{in.stateBucket, false}, {in.managedStateBucket, true}} {
		if b.bucket == "" {
			continue
		}
		exists, err := CheckStateBucket(ctx, in.c, in.gcpProject, b.bucket)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		objs, err := StateObjects(ctx, in.c, b.bucket, "")
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			prefix, file := path.Split(o)
			prefix = strings.TrimSuffix(prefix, "/")
			name := strings.TrimPrefix(prefix, "fugaro/")
			slug, isRepo := strings.CutPrefix(prefix, StatePrefixRepos)
			var ok bool
			switch {
			case file != "default.tfstate":
			case b.managed:
				ok = prefix == StatePrefixManaged
			case isRepo:
				ok = slugRE.MatchString(slug)
			default:
				ok = slices.Contains([]string{StatePrefixInstallation, StatePrefixFirebase, StatePrefixCompute, StatePrefixWorkspace}, prefix)
			}
			if !ok {
				return nil, userErr("gs://%s/%s is not a state of a Fugaro root, so nothing is destroyed; move or delete it first", b.bucket, o)
			}
			out = append(out, stateRef{name: name, bucket: b.bucket, prefix: prefix})
		}
	}
	slices.SortStableFunc(out, func(a, b stateRef) int { return rootRank(a.name) - rootRank(b.name) })
	return out, nil
}

const rootDestroyMain = `# Written by fugaro project destroy: no resource, so a destroy plan takes the
# state apart and no prevent_destroy applies.
terraform {
  required_version = ">= 1.9.0, < 2.0.0"

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = ">= 8.4.0, < 9.0.0"
    }
    google-beta = {
      source  = "hashicorp/google-beta"
      version = ">= 8.4.0, < 9.0.0"
    }
  }

  backend "gcs" {}
}

provider "google" {
  project               = var.project
  region                = var.region
  billing_project       = var.project
  user_project_override = true
}

provider "google-beta" {
  project               = var.project
  region                = var.region
  billing_project       = var.project
  user_project_override = true
}
`

// prepareRootDestroyWorkdir writes the destroy-only root of name, as
// PrepareRepoDestroyWorkdir does for a repository's, with both of Google's
// providers: the Firebase root's state names google-beta too.
func prepareRootDestroyWorkdir(workdir, name, project, region string) (*Workdir, error) {
	if !filepath.IsAbs(workdir) {
		return nil, fmt.Errorf("the workdir %s is not an absolute path", workdir)
	}
	leaf := path.Base(name)
	dir := filepath.Join(workdir, filepath.FromSlash(name))
	root := filepath.Join(dir, leaf)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	vars, err := sortedJSON(map[string]any{"project": project, "region": region})
	if err != nil {
		return nil, err
	}
	lock, err := fs.ReadFile(terraform.FS, managedLockSource)
	if err != nil {
		return nil, fmt.Errorf("reading the dependency lock: %w", err)
	}
	for file, body := range map[string][]byte{
		"main.tf":      []byte(rootDestroyMain),
		"variables.tf": []byte(repoDestroyVariables),
		VarsFile:       vars,
		LockFile:       lock,
	} {
		if err := os.WriteFile(filepath.Join(root, file), body, 0o600); err != nil {
			return nil, err
		}
	}
	return &Workdir{Dir: dir, Root: root}, nil
}

// planRootDestroy opens every root that has a state and sorts its resources
// into what is destroyed, what is deleted through the API and what is left.
// It changes nothing.
func planRootDestroy(ctx context.Context, in rootDestroy) (rootDestroyPlan, error) {
	var plan rootDestroyPlan
	refs, err := stateRefs(ctx, in)
	if err != nil {
		return plan, err
	}
	resources := make([][]stateResource, len(refs))
	ours := map[string]bool{}
	plan.ours = ours
	plan.secrets = map[string]bool{}
	for i, ref := range refs {
		project := in.gcpProject
		if ref.name == "firebase" && in.firebaseProject != "" {
			project = in.firebaseProject
		}
		wd, err := prepareRootDestroyWorkdir(in.workdir, ref.name, project, in.region)
		if err != nil {
			return plan, err
		}
		backend, err := wd.WriteBackend(ref.bucket, ref.prefix)
		if err != nil {
			return plan, err
		}
		t, err := in.terraform(wd)
		if err != nil {
			return plan, err
		}
		if err := t.Init(ctx, backend); err != nil {
			return plan, fmt.Errorf("root %s: %w", ref.name, err)
		}
		st, err := t.ShowState(ctx)
		if err != nil {
			return plan, fmt.Errorf("root %s: %w", ref.name, err)
		}
		if st.Values != nil {
			if resources[i], err = stateResources(st.Values.RootModule); err != nil {
				return plan, fmt.Errorf("root %s: %w", ref.name, err)
			}
		}
		for _, r := range resources[i] {
			if !tf.AllowedType(r.Type) {
				return plan, userErr("root %s holds %s, a type Fugaro does not declare; remove it from the state first", ref.name, r.Address)
			}
			if r.Type == "google_service_account" && r.Values.Email != "" {
				ours["serviceAccount:"+r.Values.Email] = true
			}
		}
		plan.roots = append(plan.roots, stateRoot{name: ref.name, t: t})
	}
	firestoreOf := map[string]bool{}
	for i := range plan.roots {
		root := &plan.roots[i]
		// The tick is paused wherever it is: with the whole project going, its
		// root is not destroyed but it must still launch nothing.
		for _, r := range resources[i] {
			if r.Type == "google_cloud_scheduler_job" && strings.Contains(r.Address, "google_cloud_scheduler_job.orchestrator_tick") {
				plan.tick = cloudJob{r.Values.Project, r.Values.Region, r.Values.Name}
			}
		}
		if in.only != nil && !slices.Contains(in.only, root.name) {
			continue
		}
		for _, r := range resources[i] {
			v := r.Values
			switch r.Type {
			case "google_secret_manager_secret":
				plan.secrets[v.SecretID] = true
			case "google_storage_bucket":
				plan.buckets = append(plan.buckets, v.Name)
			case "google_project_service":
				// Destroying it would turn the API off for whatever else the
				// project runs.
				if v.DisableOnDestroy {
					return plan, userErr("root %s would disable an API (%s has disable_on_destroy), so nothing is destroyed", root.name, r.Address)
				}
			case "google_firebase_database_instance":
				root.remove = append(root.remove, r.Address)
				plan.left = append(plan.left, fmt.Sprintf("the default Realtime Database %s of %s", v.InstanceID, v.Project))
				firestoreOf[v.Project] = true
			case "google_project_iam_member":
				// Only a grant to an account one of these states created is
				// shown to be Fugaro's: setup may have found any other.
				if !ours[v.Member] {
					root.remove = append(root.remove, r.Address)
					plan.left = append(plan.left, fmt.Sprintf("the grant of %s to %s on %s", v.Role, v.Member, v.Project))
				}
			case "google_cloud_run_v2_job":
				if v.DeletionProtection {
					root.remove = append(root.remove, r.Address)
					root.jobs = append(root.jobs, cloudJob{v.Project, v.Location, v.Name})
				}
			}
		}
	}
	// Firestore is in no state (only its indexes are), so it is left by
	// itself; it is named all the same.
	for fp := range firestoreOf {
		plan.left = append(plan.left, "the Firestore default database of "+fp)
	}
	slices.Sort(plan.left)
	plan.left = slices.Compact(plan.left)
	return plan, nil
}

// destroyRootsFromState destroys every root from its state and returns what it
// left. A resource already gone counts as done, so a rerun finishes the job.
func destroyRootsFromState(ctx context.Context, in rootDestroy) ([]string, error) {
	plan, err := planRootDestroy(ctx, in)
	if err != nil {
		return nil, err
	}
	return plan.left, applyRootDestroy(ctx, in, plan)
}

// applyRootDestroy destroys what planRootDestroy planned.
func applyRootDestroy(ctx context.Context, in rootDestroy, plan rootDestroyPlan) error {
	for _, root := range plan.roots {
		if in.only != nil && !slices.Contains(in.only, root.name) {
			continue
		}
		// The API delete first: a job still in the state is found again by a
		// rerun if the delete fails.
		for _, j := range root.jobs {
			if err := deleteCloudJob(ctx, in.c, j); err != nil {
				return fmt.Errorf("deleting job %s: %w", j.name, err)
			}
		}
		if _, _, err := RemoveFromState(ctx, root.t.StateRm, root.remove); err != nil {
			return fmt.Errorf("root %s: %w", root.name, err)
		}
		changed, err := root.t.PlanDestroy(ctx, PlanFile)
		if err != nil {
			return fmt.Errorf("root %s: %w", root.name, err)
		}
		if changed {
			p, err := root.t.Show(ctx, PlanFile)
			if err != nil {
				return fmt.Errorf("root %s: %w", root.name, err)
			}
			if err := guardRootDestroy(p, plan.ours); err != nil {
				return fmt.Errorf("root %s: %w", root.name, err)
			}
			if err := root.t.Apply(ctx, PlanFile); err != nil {
				return fmt.Errorf("root %s: %w", root.name, err)
			}
		}
	}
	return nil
}

// guardRootDestroy refuses a destroy plan that deletes what the teardown must
// leave: the state may have changed since it was read.
func guardRootDestroy(p *tf.Plan, ours map[string]bool) error {
	for _, rc := range p.ResourceChanges {
		if !slices.Contains(rc.Change.Actions, "delete") {
			continue
		}
		member, _ := rc.Change.Before["member"].(string)
		protected, _ := rc.Change.Before["deletion_protection"].(bool)
		disables, _ := rc.Change.Before["disable_on_destroy"].(bool)
		if !tf.AllowedType(rc.Type) || disables || rc.Type == "google_firebase_database_instance" ||
			(rc.Type == "google_project_iam_member" && !ours[member]) ||
			(rc.Type == "google_cloud_run_v2_job" && protected) {
			return userErr("the plan would delete %s, which destroy must not, so it is not applied", rc.Address)
		}
	}
	return nil
}

// deleteCloudJob deletes a Cloud Run job and waits for the delete to land: the
// job leaves the state next, so a delete that failed later would be forgotten.
func deleteCloudJob(ctx context.Context, c *Clients, j cloudJob) error {
	op, err := c.Run.Projects.Locations.Jobs.Delete("projects/" + j.project + "/locations/" + j.region + "/jobs/" + j.name).Context(ctx).Do()
	if notFound(err) {
		return nil
	}
	for i := 0; err == nil && !op.Done; i++ {
		if i >= jobDeletePolls {
			return fmt.Errorf("it is still being deleted; run this again")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(jobDeletePoll):
		}
		op, err = c.Run.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()
	}
	if err == nil && op.Error != nil {
		err = errors.New(op.Error.Message)
	}
	return err
}

var jobDeletePoll, jobDeletePolls = 2 * time.Second, 90

// pauseOrchestratorTick pauses the cloud orchestrator's scheduler job, so it
// launches nothing while the project is taken apart. No name, or a job
// already gone, is done.
func pauseOrchestratorTick(ctx context.Context, c *Clients, project, region, name string) error {
	if name == "" {
		return nil
	}
	full := "projects/" + project + "/locations/" + region + "/jobs/" + name
	// Pause refuses a job that is not enabled, so a rerun reads it first.
	j, err := c.Scheduler.Projects.Locations.Jobs.Get(full).Context(ctx).Do()
	if err == nil && j.State != "PAUSED" {
		_, err = c.Scheduler.Projects.Locations.Jobs.Pause(full, &scheduler.PauseJobRequest{}).Context(ctx).Do()
	}
	if err != nil && !notFound(err) {
		return fmt.Errorf("pausing scheduler job %s: %w", name, err)
	}
	return nil
}

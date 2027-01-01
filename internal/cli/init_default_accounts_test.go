package cli

//fugaro:labels init

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rigor"
)

const (
	defCompute = "serviceAccount:424242-compute@developer.gserviceaccount.com"
	defBuild   = "serviceAccount:424242@cloudbuild.gserviceaccount.com"
	defOwner   = "user:owner@example.com"
)

// withDefaultAccountGrants gives the project the policy a new one starts with,
// plus a viewer grant to a default account and an editor grant to a person,
// which no removal may touch.
func (r *projectRig) withDefaultAccountGrants() {
	r.crm.SetPolicy(newProj,
		gcpfake.Binding{Role: "roles/editor", Members: []string{defCompute, defBuild, defOwner}},
		gcpfake.Binding{Role: "roles/owner", Members: []string{defOwner}},
		gcpfake.Binding{Role: "roles/viewer", Members: []string{defCompute}},
	)
}

// installable lets the faked installation apply finish, as the paused run's
// resume does in TestBillingLeftForTheAdminAndTheRerunResumes.
func (r *projectRig) installable(t *testing.T, number uint64) {
	t.Helper()
	bucket := "fugaro-runs-" + newProj
	r.gcs.AddProject(newProj, number)
	r.gcs.AddBucket(bucket, number, managedBucketLabels)
	roles := map[string]string{}
	for _, role := range []string{"launcher", "job_runner", "build_submitter", "tag_mover"} {
		roles[role] = "projects/" + newProj + "/roles/fugaro" + strings.ToUpper(role[:1]) + role[1:]
	}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"runs_bucket":               bucket,
		"registry_host":             "us-east5-docker.pkg.dev/" + newProj,
		"scheduler_service_account": "fugaro-scheduler@" + newProj + ".iam.gserviceaccount.com",
		"role_ids":                  roles,
	})}
	r.save(t)
}

func (r *projectRig) holdsPrimitive(member string) bool {
	for _, b := range r.crm.Policy(newProj) {
		if (b.Role == "roles/editor" || b.Role == "roles/owner") && slices.Contains(b.Members, member) {
			return true
		}
	}
	return false
}

func (r *projectRig) pending(t *testing.T) {
	t.Helper()
	cfg, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, append(cfg, []byte("setup_pending: installation\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSetupRemovesDefaultAccountRolesOnACreatedProject(t *testing.T) {
	r := newProjectRig(t)
	r.withDefaultAccountGrants()
	r.bill.AddAccount(billingAcc, true)
	r.installable(t, gcpfake.FirstCreatedProjectNumber)
	out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	if len(r.crm.Creates()) != 1 {
		t.Fatalf("the project was not created (%v):\n%s", err, out)
	}
	for _, m := range []string{defCompute, defBuild} {
		if r.holdsPrimitive(m) {
			t.Errorf("%s still holds a primitive role:\n%s", m, out)
		}
	}
	if !r.holdsPrimitive(defOwner) {
		t.Errorf("a person's editor and owner grants were removed: %+v", r.crm.Policy(newProj))
	}
	if !strings.Contains(strings.Join(roleMembers(r, "roles/viewer"), ","), defCompute) {
		t.Errorf("the default account's viewer role was removed: %+v", r.crm.Policy(newProj))
	}
	if w := r.crm.PolicyWrites(newProj); len(w) != 1 || w[0].Version != 3 || w[0].Etag == "" {
		t.Errorf("writes = %+v, want one at version 3 carrying the etag it read", w)
	}
}

func roleMembers(r *projectRig, role string) []string {
	var out []string
	for _, b := range r.crm.Policy(newProj) {
		if b.Role == role {
			out = append(out, b.Members...)
		}
	}
	return out
}

func TestSetupRemovesDefaultAccountRolesWhenItResumesAnUnfinishedSetup(t *testing.T) {
	r := newProjectRig(t)
	r.existing(true)
	r.withDefaultAccountGrants()
	r.pending(t)
	r.installable(t, 424242)
	out, _, err := r.run(t, true, string(rigor.Critical)+"\n"+resumedBudget+"\n"+initProjectName+"\n"+initProjectName+"\n"+newProj+"\n", "--operator", "user:dev@example.com", "--admin", "user:dev@example.com")
	if r.holdsPrimitive(defCompute) || r.holdsPrimitive(defBuild) {
		t.Errorf("the resumed setup left the default accounts' roles (%v):\n%s", err, out)
	}
	if !r.holdsPrimitive(defOwner) {
		t.Errorf("a person's grants were removed: %+v", r.crm.Policy(newProj))
	}
}

func TestSetupRerunLeavesARestoredGrantAlone(t *testing.T) {
	r := newProjectRig(t)
	r.existing(true)
	r.withDefaultAccountGrants()
	r.installable(t, 424242)
	out, _, err := r.run(t, true, newProj+"\n"+initProjectName+"\n", "--create-project")
	if err != nil {
		t.Fatalf("the rerun did not complete: %v\n%s", err, out)
	}
	if !r.holdsPrimitive(defCompute) || !r.holdsPrimitive(defBuild) {
		t.Errorf("a later setup took back a grant the owner holds: %+v", r.crm.Policy(newProj))
	}
	if w := r.crm.PolicyWrites(newProj); len(w) != 0 {
		t.Errorf("a later setup wrote the project's policy: %+v", w)
	}
}

// The label is forgeable and a machine with no config reads as a first run, so
// neither alone is the signal: only this run's creation or this machine's own
// recorded setup_pending is.
func TestSetupWithoutConfigOverALabelledProjectLeavesTheGrant(t *testing.T) {
	r := &initRun{o: &initOptions{door: setupDoor.name}, gcpProject: newProj, resumedCreation: infra.CreatedLabelValue}
	e := &initEngine{r: r, c: &infra.Clients{}, lc: &localcfg.Config{}}
	if e.defaultAccountRolesDue() {
		t.Error("a labelled project with no recorded unfinished setup is due its removal")
	}
	r.resumesOwnSetup = true
	if !e.defaultAccountRolesDue() {
		t.Error("an unfinished setup this machine recorded is not due its removal")
	}
	r.resumedCreation = infra.AdoptedLabelValue
	if e.defaultAccountRolesDue() {
		t.Error("an adopted project is due its removal")
	}
}

func TestSetupLeavesAnAdoptedProjectsDefaultAccountAlone(t *testing.T) {
	r := newProjectRig(t)
	r.foreign(true)
	r.withDefaultAccountGrants()
	out, _, err := r.run(t, true, newProj+"\n", "--create-project")
	if len(r.crm.Creates()) != 0 || !r.holdsPrimitive(defCompute) || len(r.crm.PolicyWrites(newProj)) != 0 {
		t.Errorf("an adopted project's roles were touched (%v): %+v\n%s", err, r.crm.Policy(newProj), out)
	}
}

func TestUpdateNeverRemovesDefaultAccountRoles(t *testing.T) {
	for _, door := range []string{updateDoor.name, applyName} {
		r := &initRun{o: &initOptions{door: door}, gcpProject: newProj, resumedCreation: infra.CreatedLabelValue, resumesOwnSetup: true}
		r.res.Created = newProj
		if (&initEngine{r: r, c: &infra.Clients{}, lc: &localcfg.Config{}}).defaultAccountRolesDue() {
			t.Errorf("the %s door is due the removal", door)
		}
	}
}

func TestSetupWarnsInOneShortLineWhenTheRemovalFails(t *testing.T) {
	r := newProjectRig(t)
	r.withDefaultAccountGrants()
	r.crm.ConflictPolicyWrites(newProj, 99)
	r.bill.AddAccount(billingAcc, true)
	r.installable(t, gcpfake.FirstCreatedProjectNumber)
	out, _, err := r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc)
	if err != nil {
		t.Fatalf("a failed removal failed the setup: %v\n%s", err, out)
	}
	const want = "could not remove the default accounts' primitive roles; fugaro doctor names the gcloud line"
	if !strings.Contains(out, want) {
		t.Errorf("the warning is not the short line:\n%s", out)
	}
	if !r.holdsPrimitive(defCompute) {
		t.Error("the grant was removed despite the conflicts")
	}
}

// A first setup takes a group as an admin, and so does the rerun of one that stopped
// at its first apply.
func TestAFirstSetupTakesAnAdminGroup(t *testing.T) {
	const dev, group = "user:dev@example.com", "group:eng@example.com"
	members := []string{"--operator", dev, "--admin", dev, "--admin", group}
	for name, run := range map[string]func(*testing.T, *projectRig) (string, string, error){
		"a first setup": func(t *testing.T, r *projectRig) (string, string, error) {
			r.bill.AddAccount(billingAcc, true)
			r.installable(t, gcpfake.FirstCreatedProjectNumber)
			return r.run(t, true, newProj+"\n"+billingAcc+"\n", append([]string{"--create-project", "--link-billing", billingAcc}, members...)...)
		},
		"the rerun of a half-done one": func(t *testing.T, r *projectRig) (string, string, error) {
			r.existing(true)
			r.pending(t)
			r.installable(t, 424242)
			return r.run(t, true, string(rigor.Critical)+"\n"+resumedBudget+"\n"+initProjectName+"\n"+initProjectName+"\n"+newProj+"\n", members...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProjectRig(t)
			out, errOut, err := run(t, r)
			if err != nil || len(r.ran(t, "apply")) == 0 {
				t.Fatalf("setup with a group did not apply: %v\n%s", err, refusalText(out, errOut, err))
			}
			dir, err := infra.InstallationWorkdir(os.Getenv, newProj)
			if err != nil {
				t.Fatal(err)
			}
			var vars struct{ Operators []string }
			raw := readFileString(t, filepath.Join(dir, "gcp", "roots", "installation", infra.VarsFile))
			if err := json.Unmarshal([]byte(raw), &vars); err != nil || !slices.Contains(vars.Operators, group) {
				t.Errorf("the applied admins are %v (%v), want %s among them", vars.Operators, err, group)
			}
		})
	}
}

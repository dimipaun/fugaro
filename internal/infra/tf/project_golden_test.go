package tf

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	// Aliased: this package's own tests already declare a local helper named
	// config (managed_apply_test.go), so the import cannot take that name.
)

// installationFixture is the installation root's golden tfvars (the one
// scripts/gen-golden-plans.sh plans): the local config's profiles, and
// nothing of any repository — the installation root never sees one.
type installationFixture struct {
	RunsBucket     string                       `json:"runs_bucket"`
	Project        string                       `json:"project"`
	ProjectSecrets map[string]string            `json:"project_secrets"`
	ProjectJobs    map[string]projectJobFixture `json:"project_jobs"`
	// ProfileJobs are the job model's own jobs (module.profile_job, J2b), one
	// per (profile, catalog entry): the family the switch in J4 moves launches
	// onto, standing beside the per-account jobs above until J5 retires them.
	ProfileJobs map[string]profileJobFixture `json:"profile_jobs"`
	// ProjectReviewJobs are the review-only variants (module.project_review):
	// the implicit default job of an installation that declares no profile is
	// the only entry the review golden's fixture has.
	ProjectReviewJobs map[string]projectJobFixture `json:"project_review_jobs"`
	// Credentials is the service whose address a review job's calls go to; the
	// zero value in every fixture that has none.
	Credentials struct {
		URL string `json:"url"`
	} `json:"credentials_service"`
}

// profileJobFixture is one profile_jobs entry, as the fixture writes it
// (internal/infra.ProfileJob, J2b): the (profile, catalog entry) pair, its job
// name, and the image, size and environment the plain module deploys. It
// carries no account, no grant and no mount, because a profile job holds none.
type profileJobFixture struct {
	Profile      string            `json:"profile"`
	Entry        string            `json:"entry"`
	Job          string            `json:"job"`
	Image        string            `json:"image"`
	CPU          string            `json:"cpu"`
	Memory       string            `json:"memory"`
	TaskTimeoutS int               `json:"task_timeout_s"`
	Env          map[string]string `json:"env"`
}

// projectJobFixture is one project_jobs entry, as the fixture writes it.
type projectJobFixture struct {
	Profile        string `json:"profile"`
	Provider       string `json:"provider"`
	Account        string `json:"account"`
	Job            string `json:"job"`
	ServiceAccount struct {
		AccountID string `json:"account_id"`
	} `json:"service_account"`
	BucketCondition struct {
		Title      string `json:"title"`
		Expression string `json:"expression"`
	} `json:"bucket_condition"`
	TokenCondition struct {
		Title      string `json:"title"`
		Expression string `json:"expression"`
	} `json:"token_condition"`
	Env map[string]string `json:"env"`
	// SecretEnv is the profile's mounts, by variable name, plus the account's
	// token on the job that serves it: the logical secret name, which
	// project_secrets resolves to the container Terraform deploys.
	SecretEnv map[string]string `json:"secret_env"`
}

func installationGoldenFixture(t *testing.T) installationFixture {
	t.Helper()
	return readInstallationFixture(t, "installation-budget-job.tfvars.json")
}

// accountsGoldenFixture is the account axis's tfvars (the fixture
// TestFirebaseTfvarsGolden writes with projectAccountJobSpec).
func accountsGoldenFixture(t *testing.T) installationFixture {
	t.Helper()
	return readInstallationFixture(t, "installation-accounts.tfvars.json")
}

// reviewGoldenFixture is the implicit default review job's tfvars (the fixture
// internal/infra's TestInstallationReviewTfvarsGolden writes): an installation
// with the credentials service ON that declares NO profile at all, so it
// deploys the one review-only job of the project and no shared coding job.
func reviewGoldenFixture(t *testing.T) installationFixture {
	t.Helper()
	return readInstallationFixture(t, "installation-review.tfvars.json")
}

// grantsTo is every grant of the plan naming that IAM member, as "type role" —
// the whole of what a run of that account may do, on any resource: the roles
// of a job's account are the plan's, and an account the plan grants nothing to
// is one no resource of the installation accepts. A grant whose role the plan
// leaves unknown is recorded as the bare type, and the assertions below read
// that as a change of shape rather than as a role.
func grantsTo(p *Plan, member string) []string {
	var out []string
	for _, rc := range p.ResourceChanges {
		// The account resource carries a member attribute too — its own name,
		// not a grant to it.
		if !strings.HasSuffix(rc.Type, "_iam_member") || str(rc.Change.After["member"]) != member {
			continue
		}
		g := rc.Type
		if role := str(rc.Change.After["role"]); role != "" {
			g += " " + role
		}
		out = append(out, g)
	}
	return out
}

// jobAccountMembers is the plan's job service accounts as IAM members, one per
// module.project instance: the coding jobs' accounts, which are what a review's
// account must hold none of the roles of.
func jobAccountMembers(t *testing.T, p *Plan) []string {
	t.Helper()
	var out []string
	for _, rc := range p.ResourceChanges {
		if rc.Type == "google_service_account" && strings.HasPrefix(rc.Address, "module.project[") {
			out = append(out, str(rc.Change.After["member"]))
		}
	}
	return out
}

func readInstallationFixture(t *testing.T, name string) installationFixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var f installationFixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	// The installation's tfvars carries no repository, so nothing the plan
	// creates can be a function of how many there are (plan step 6; the
	// repository-independence of the job set itself is
	// TestProjectJobsDoNotFollowTheRepositories in internal/infra).
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"repos", "repo", "workflows"} {
		if _, ok := raw[k]; ok {
			t.Errorf("the installation fixture carries %q, which is a repository's", k)
		}
	}
	return f
}

// resource finds the plan's change of that address.
func resource(t *testing.T, p *Plan, addr string) ResourceChange {
	t.Helper()
	for _, rc := range p.ResourceChanges {
		if rc.Address == addr {
			return rc
		}
	}
	t.Fatalf("%s is not in the golden plan", addr)
	return ResourceChange{}
}

// TestGoldenInstallationHasOneProfileJobPerProfileEntry is the profile axis's
// half of TestGoldenInstallationHasOneProjectJobPerTriple (plan task J2c): the
// installation root's plan deploys one job per (profile, catalog entry) the
// fixture declares, on the one account every profile job runs as, and each
// job holds nothing.
//
// The two job families stand beside each other in this release (J2b): the
// per-account jobs above are untouched until J5 retires them, and the profile
// jobs are what J4's switch moves launches onto. What the plan shows of a
// profile job is therefore the whole of what it is — an image, a size, the
// installation's own environment and Cloud Run's maximum task timeout — and
// nothing a run reads. That is why this test is the pair of the per-account
// one rather than a case of it: the assertions are the same questions asked
// of a job the spec stripped, and the answers must be the stripped ones (spec
// items 2, 5 and 6).
func TestGoldenInstallationHasOneProfileJobPerProfileEntry(t *testing.T) {
	f := installationGoldenFixture(t)
	if len(f.ProfileJobs) == 0 {
		t.Fatalf("the installation golden declares no profile job: the fixture carries its profile_jobs (J2b) and internal/infra/tf/testdata/golden/installation.plan.json must be regenerated (scripts/gen-golden-plans.sh)")
	}
	p := goldenPlan(t, "installation")
	// The one account (J2a), named by the Go constant the credentials service
	// admits a claim by: the job carries the email, an IAM grant the member.
	account := ProfileJobAccountID + "@" + f.Project + ".iam.gserviceaccount.com"

	named := map[string]bool{}
	for name, j := range f.ProfileJobs {
		if name != j.Job || name != gcp.ProfileJobName(j.Profile, j.Entry) {
			t.Errorf("the fixture keys %s, whose job is %s: a profile job is fugaro-p-<profile>-<entry> hashed (gcp.ProfileJobName), so a key of its own is a name nothing deploys", name, j.Job)
		}
		mod := `module.profile_job["` + name + `"]`
		named[mod] = true

		job := resource(t, p, mod+".google_cloud_run_v2_job.this")
		if got := str(job.Change.After["name"]); got != name {
			t.Errorf("%s creates the job %q", mod, got)
		}
		if job.Change.After["deletion_protection"] != true {
			t.Errorf("%s does not protect the job from deletion: the retirement state-removes a protected job and no other (internal/infra/retire.go's Removals)", mod)
		}
		// The three labels, on the job and on its task template (only the
		// template's reach the job's log entries, which the log sink selects
		// on): they are what the retirement's API delete checks and what tells
		// two jobs of one profile apart (F13).
		task := jobTaskOf(t, job)
		for _, where := range []struct {
			what   string
			labels map[string]any
		}{
			{"the job", labelMap(job.Change.After["labels"])},
			{"its template", labelMap(jobTemplateOf(t, job)["labels"])},
		} {
			for _, l := range []struct{ key, want string }{
				{gcp.LabelManaged, gcp.ManagedValue},
				{gcp.LabelProfile, j.Profile},
				{gcp.LabelEntry, j.Entry},
			} {
				if got := str(where.labels[l.key]); got != l.want {
					t.Errorf("%s labels %s=%q on %s, want %q", mod, l.key, got, where.what, l.want)
				}
			}
		}

		// Holds nothing: no secret reference anywhere, and the plain
		// environment is exactly the installation's own (F18). A mount here
		// would be a credential the job keeps, which is the axis the spec
		// removed.
		plain, secret := jobEnvOf(t, job)
		if len(secret) != 0 {
			t.Errorf("%s mounts %v: a profile job holds nothing, because a run claims its identity before it reads anything (F18)", mod, secret)
		}
		if !maps.Equal(plain, j.Env) {
			t.Errorf("%s deploys the environment %v, want the fixture's %v", mod, plain, j.Env)
		}

		container := jobContainerOf(t, job)
		limits := objects(objects(container["resources"])[0]["limits"])
		if len(limits) != 1 {
			t.Fatalf("%s declares %d resource limits, want one", mod, len(limits))
		}
		for _, want := range [][2]string{
			{"image", j.Image},
			{"cpu", j.CPU},
			{"memory", j.Memory},
		} {
			what := str(container[want[0]])
			if want[0] != "image" {
				what = str(limits[0][want[0]])
			}
			if what != want[1] {
				t.Errorf("%s deploys %s = %q, want the fixture's %q", mod, want[0], what, want[1])
			}
		}
		// The one account and Cloud Run's maximum task timeout: the run's own
		// timeout is written on the execution at launch and is always shorter,
		// so the job's may never be the thing that ends a run early (spec item
		// 6).
		if got := str(task["service_account"]); got != account {
			t.Errorf("%s runs as %q, want the one account every profile job runs as (%s)", mod, got, account)
		}
		if got, want := str(task["timeout"]), strconv.Itoa(j.TaskTimeoutS)+"s"; got != want {
			t.Errorf("%s deploys the task timeout %q, want the fixture's %q", mod, got, want)
		}
		if got := task["max_retries"]; got != float64(0) {
			t.Errorf("%s sets max_retries = %v: a run is never retried behind the launcher's back", mod, got)
		}
	}

	// Every profile-job resource of the plan is one the fixture names, and it
	// is the job alone: an account, a grant or a mount under the module would
	// be a resource the job model says does not exist (spec item 5).
	for _, rc := range p.ResourceChanges {
		if !strings.HasPrefix(rc.Address, "module.profile_job[") {
			continue
		}
		owner := ""
		for mod := range named {
			if strings.HasPrefix(rc.Address, mod+".") {
				owner = mod
				break
			}
		}
		if owner == "" {
			t.Errorf("the plan deploys %s, which the fixture does not name: a job the fixture has no entry for is a job nothing launches", rc.Address)
			continue
		}
		if rc.Address != owner+".google_cloud_run_v2_job.this" {
			t.Errorf("the plan creates %s: a profile job holds nothing and owns no resource but itself (F18, spec item 5)", rc.Address)
		}
	}
}

// jobTemplateOf is a Cloud Run job resource's one template block, which both
// families' modules write at template[0]: the object the task template and the
// job's own log-entry labels hang off.
func jobTemplateOf(t *testing.T, job ResourceChange) map[string]any {
	t.Helper()
	tpl := objects(job.Change.After["template"])
	if len(tpl) != 1 {
		t.Fatalf("%s has %d templates, want one", job.Address, len(tpl))
	}
	return tpl[0]
}

// jobTaskOf is the one task template of that block.
func jobTaskOf(t *testing.T, job ResourceChange) map[string]any {
	t.Helper()
	tasks := objects(jobTemplateOf(t, job)["template"])
	if len(tasks) != 1 {
		t.Fatalf("%s has %d task templates, want one", job.Address, len(tasks))
	}
	return tasks[0]
}

// labelMap is a plan object's labels, which is absent when it carries none.
func labelMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// jobContainerOf is the one container of that task template.
func jobContainerOf(t *testing.T, job ResourceChange) map[string]any {
	t.Helper()
	c := objects(jobTaskOf(t, job)["containers"])
	if len(c) != 1 {
		t.Fatalf("%s has %d containers, want one", job.Address, len(c))
	}
	return c[0]
}

// jobEnvOf is a Cloud Run job resource's container environment by variable
// name, and its secret references by variable name: the two halves the golden
// plan writes (modules/project/job.tf's two dynamic env blocks).
func jobEnvOf(t *testing.T, job ResourceChange) (plain, secret map[string]string) {
	t.Helper()
	plain, secret = map[string]string{}, map[string]string{}
	tpl := objects(job.Change.After["template"])
	if len(tpl) != 1 {
		t.Fatalf("%s has %d templates, want one", job.Address, len(tpl))
	}
	for _, task := range objects(tpl[0]["template"]) {
		for _, c := range objects(task["containers"]) {
			for _, e := range objects(c["env"]) {
				name := str(e["name"])
				if name == "" {
					t.Errorf("%s sets an environment variable with no name: %v", job.Address, e)
					continue
				}
				if refs := objects(e["value_source"]); len(refs) == 1 {
					for _, r := range objects(refs[0]["secret_key_ref"]) {
						secret[name] = str(r["secret"])
						if v := str(e["value"]); v != "" {
							t.Errorf("%s sets %s both plainly (%q) and from a secret", job.Address, name, v)
						}
					}
					continue
				}
				plain[name] = str(e["value"])
			}
		}
	}
	return plain, secret
}

// jobSecretVersion is the version the job's mount of that variable resolves,
// and "" when the job mounts it as anything else.
func jobSecretVersion(job ResourceChange, name string) string {
	tpl := objects(job.Change.After["template"])
	if len(tpl) != 1 {
		return ""
	}
	for _, task := range objects(tpl[0]["template"]) {
		for _, c := range objects(task["containers"]) {
			for _, e := range objects(c["env"]) {
				if str(e["name"]) != name {
					continue
				}
				for _, ref := range objects(e["value_source"]) {
					for _, r := range objects(ref["secret_key_ref"]) {
						return str(r["version"])
					}
				}
			}
		}
	}
	return ""
}

// appIDShape is the GitHub App ID's shape (internal/infra's appIDRE and
// internal/gitprov's own check): 1 to 20 digits.
var appIDShape = regexp.MustCompile(`^[0-9]{1,20}$`)

// keyMaterial reports whether s looks like a private key rather than an ID, a
// URL or a path: the markers a PEM or a raw base64 body carries.
func keyMaterial(s string) bool {
	return strings.Contains(s, "PRIVATE KEY") || strings.Contains(s, "BEGIN RSA") ||
		strings.Contains(s, "BEGIN EC") || strings.Contains(s, "BEGIN OPENSSH") ||
		strings.Contains(s, "MIIE")
}

// slugClause is a clause of the per-repository condition
// (gcp.BucketCondition): the repository's own prefix under one of the shared
// areas.
var slugClause = regexp.MustCompile(`/objects/(runs|cache|locks|builds)/[^/"]+/"\)`)

// refusedTheGrant reports whether the grant at addr is what the review screen
// refused, and for the widened condition: a synthetic plan can be refused for
// other reasons, and an assertion that only counts entries would pass for the
// wrong one.
func refusedTheGrant(got []string, addr string) bool {
	for _, why := range got {
		if strings.HasPrefix(why, addr+" ") && strings.Contains(why, "not a Fugaro prefix condition") {
			return true
		}
	}
	return false
}

// inModule is rc (cover_test.go) with an explicit address, so a case can put a
// resource in the module the guard has to tell apart.
func inModule(mod, typ string, after, unk map[string]any, acts ...string) ResourceChange {
	return ResourceChange{Address: mod + "." + typ + ".x", Type: typ, Change: Change{Actions: acts, After: after, AfterUnknown: unk}}
}

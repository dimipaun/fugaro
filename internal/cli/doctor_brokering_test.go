package cli

//fugaro:labels doctor

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/secretname"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// brokeringBitbucketYAML is a minimal Bitbucket checkout's fugaro.yaml: the
// provider is what makes the repository a candidate for the proxy at all.
const brokeringBitbucketYAML = `version: 1
project: aurora
git: { provider: bitbucket }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`

// brokeringCascadeBitbucketYAML is that checkout with the auth the
// credentials service serves, which is the third condition of the flip's own
// switch (the routing table, read live from this file). A rig
// whose repository is not served keeps its mount by design, which is a state
// of its own.
const brokeringCascadeBitbucketYAML = `version: 1
project: aurora
git: { provider: bitbucket }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`

// brokeringConfig is the owner's side of an opted-in installation whose one
// Bitbucket repository is proxied: the credentials service block (written by
// `fugaro update`) and the project_secrets entry that names the token and flips
// the proxy on for workspace-a/repo-a.
const brokeringConfig = "project_secrets:\n  bitbucket-token:\n    allow_data_to: [workspace-a/repo-a]\n    proxy: true\n" +
	"repos:\n  workspace-a/repo-a: { provider: bitbucket, workflows: [app] }\n"

// brokeringVariantsConfig is brokeringConfig with two named Claude accounts
// workspace-a/repo-a may run a workflow under, and — when on — the repository
// recorded as applied with the credentials service ON. The record is what the
// apply that deploys a repository's root writes
// (localcfg.RecordSwitch over the repository's own switch), and a record that
// is true is an apply whose model auth was cascade; team-a and team-b are the
// variants its root deploys no job for. The names matter to the row only where
// a test makes them the question: the invoker grant is the installation's one
// shared job account, so a repository's variants are no part of it.
func brokeringVariantsConfig(on bool) string {
	repo := "repos:\n  workspace-a/repo-a: { provider: bitbucket, workflows: [app]"
	if on {
		repo += ""
	}
	return "project_secrets:\n  bitbucket-token:\n    allow_data_to: [workspace-a/repo-a]\n    proxy: true\n" +
		"claude_accounts:\n  team-a: { allow_data_to: [workspace-a/repo-a] }\n  team-b: { allow_data_to: [workspace-a/repo-a] }\n" +
		repo + " }\n"
}

// brokeringRig is a doctor rig inside a checkout of workspace-a/repo-a, whose
// installation's update deployed the credentials service (the block is in its
// config) and whose local config proxies the repository's Bitbucket token, with
// a Cloud Run services fake beside the jobs one.
type brokeringRig struct {
	*doctorRig
	svcs *gcpfake.RunServices
	// checkout is the working directory's own path, where the rig's
	// fugaro.yaml is: serveTheRepository rewrites it.
	checkout string
	// tokenUnbundled is a bundle with no served Bitbucket token: doctor then
	// rightly reports project-secret-stored, which the states about the
	// service itself set aside.
	tokenUnbundled bool
}

// serveTheRepository makes the rig's repository one the credentials service
// serves, which is what the flip fires on: the checkout's auth becomes
// the cascade, and the local config records the repository's root as applied
// with the service on. Both halves are what flipServes reads. A rig without
// them is a proxied repository whose jobs keep their mount, which is its own
// state and its own test.
func (r *brokeringRig) serveTheRepository(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.checkout, "fugaro.yaml"), []byte(brokeringCascadeBitbucketYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg = readFileString(t, r.cfgPath)
}

func newBrokeringRig(t *testing.T) *brokeringRig {
	t.Helper()
	r := newBrokeringCheckout(t, true)
	addLocalLines(t, r.doctorRig, brokeringConfig)
	// The token the proxy forwards is stored (project-wide, which is where an
	// entry with allow_data_to puts it): without a version anywhere, doctor is
	// red for a reason that has nothing to do with this rig's checks.
	putProjectSecret(t, r.sm, "aurora", config.BitbucketSecret, []byte("bundle-token-value"))
	r.putBundledToken(t)
	return r
}

// newBrokeringDirectRig is the same checkout and installation with no proxy
// at all: no project_secrets entry admits workspace-a/repo-a, so its jobs hold
// their own Bitbucket token, which is the state bitbucket-direct reports as
// information.
func newBrokeringDirectRig(t *testing.T) *brokeringRig {
	t.Helper()
	r := newBrokeringCheckout(t, true)
	addLocalLines(t, r.doctorRig, "repos:\n  workspace-a/repo-a: { provider: bitbucket, workflows: [app] }\nproject_secrets:\n  bitbucket-token: { allow_data_to: [workspace-a/other] }\n")
	putProjectSecret(t, r.sm, "aurora", config.BitbucketSecret, []byte("bundle-token-value"))
	r.putBundledToken(t)
	return r
}

// newBrokeringNoServiceRig is the same checkout on an installation that carries
// no credentials service: no credentials_service block, which under DON1 is the
// state an update that could not deploy one leaves rather than one nobody asked
// for, and the first of the service's six (the check reports it in one line and
// no longer stays silent about it).
func newBrokeringNoServiceRig(t *testing.T) *brokeringRig {
	t.Helper()
	r := newBrokeringCheckout(t, false)
	addLocalLines(t, r.doctorRig, brokeringConfig)
	putProjectSecret(t, r.sm, "aurora", config.BitbucketSecret, []byte("bundle-token-value"))
	return r
}

// newBrokeringVariantsRig is the same checkout with two named Claude accounts
// allowed for the repository, and with the switch's own record written (on) or
// left out (off): the row judges the installation's one shared job account, so
// a repository's variant names are no part of its grant.
func newBrokeringVariantsRig(t *testing.T, on bool) *brokeringRig {
	t.Helper()
	r := newBrokeringCheckout(t, true)
	addLocalLines(t, r.doctorRig, brokeringVariantsConfig(on))
	putProjectSecret(t, r.sm, "aurora", config.BitbucketSecret, []byte("bundle-token-value"))
	r.putBundledToken(t)
	// Both named accounts have their token stored project-wide, which is where
	// an account's allow_data_to puts it: a name with no token anywhere is
	// doctor's own hard failure (claude-accounts-stored, which carries no
	// severity), and that is not the state this rig is about.
	for _, name := range []string{"team-a", "team-b"} {
		putProjectSecret(t, r.sm, "aurora", config.ClaudeAccountSecret(name), []byte("account-token-value"))
	}
	return r
}

// newBrokeringCheckout is the part the three rigs share: a checkout of
// workspace-a/repo-a whose local config names the Cloud Run services fake
// beside the jobs one, so a service's policy can be read, and — when
// withService — the credentials_service block the opt-in writes, with the
// bundle container the same apply creates (the container carries the managed
// label and no version, which is where the first `creds set` starts from: a
// rig with the block and no container would be a half-applied installation
// Terraform never leaves, and the check would answer for that, not for the
// state the test is about).
func newBrokeringCheckout(t *testing.T, withService bool) *brokeringRig {
	t.Helper()
	dir := checkoutWith(t, map[string]string{"fugaro.yaml": brokeringBitbucketYAML})
	r := &brokeringRig{doctorRig: newDoctorRig(t), svcs: gcpfake.NewRunServices(t), checkout: dir}
	testutil.Git(t, dir, "remote", "set-url", "origin", "https://bitbucket.org/workspace-a/repo-a.git")
	cfg := strings.Replace(r.cfg, "run: "+r.run.URL+"/", "run: "+cloudRunEndpoint(t, r.run, r.svcs)+"/", 1)
	if err := os.WriteFile(r.cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg = cfg
	if withService {
		addLocalLines(t, r.doctorRig, "credentials_service: { url: https://fugaro-credentials-abc-uc.a.run.app }\n")
		r.putEmptyBundle(t)
	}
	return r
}

// newBrokeringUnreadableRig is the rig whose Cloud Run read does not answer at
// all: the config names no run endpoint, so the check never reaches the
// service's policy and answers with the catch-all arm of a read that did not
// answer — an arm the live check places by none of its phrases, since it says
// nothing about the service itself.
func newBrokeringUnreadableRig(t *testing.T) *brokeringRig {
	t.Helper()
	r := newBrokeringCheckout(t, true)
	addLocalLines(t, r.doctorRig, brokeringConfig)
	putProjectSecret(t, r.sm, "aurora", config.BitbucketSecret, []byte("bundle-token-value"))
	r.putBundledToken(t)
	cfg := readFileString(t, r.cfgPath)
	// The endpoint is cut out of the one line the doctor rig writes its
	// endpoints on: the run key and the ", " that follows it, leaving the rest
	// of the block (no_auth among them) as it was.
	if i := strings.Index(cfg, "run: "); i >= 0 {
		if j := strings.Index(cfg[i:], ", "); j >= 0 {
			cfg = cfg[:i] + cfg[i+j+len(", "):]
		}
	}
	if err := os.WriteFile(r.cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg = cfg
	return r
}

// doctor runs doctor over the rig's checkout and returns the parsed output
// beside doctor's error.
func (r *brokeringRig) doctor(t *testing.T, args ...string) (doctorOutput, error) {
	t.Helper()
	out, _, err := execute(t, append([]string{"doctor", "--json"}, args...)...)
	var o doctorOutput
	if jerr := json.Unmarshal([]byte(out), &o); jerr != nil {
		t.Fatalf("json: %v\n%s", jerr, out)
	}
	if err != nil && r.tokenUnbundled && onlyRed(o, "project-secret-stored") {
		err = nil
	}
	return o, err
}

// onlyRed is whether every check that fails doctor is one of ids.
func onlyRed(o doctorOutput, ids ...string) bool {
	for _, c := range doctorRefusals(o.Checks, false) {
		if !slices.Contains(ids, c.ID) {
			return false
		}
	}
	return true
}

// checksByID is every check carrying id, in the order doctor emitted them:
// several of the brokering checks emit one line per secret or repository.
func checksByID(o doctorOutput, id string) []doctorCheck {
	var out []doctorCheck
	for _, c := range o.Checks {
		if c.ID == id {
			out = append(out, c)
		}
	}
	return out
}

// brokeringProfileJobConfigFor gives workspace-a/repo-a's app workflow a profile
// job: the profile every run of the repository lands on (J1, J2b) and the
// mapping `fugaro update` writes when it moves the workflow onto a catalog
// entry (workflow_images, IM7). The entry is the caller's, so a test can pin
// that the check reads the entry from the mapping rather than always the
// catalog's default.
func brokeringProfileJobConfigFor(entry string) string {
	return "job_shapes: { standard: { provider: bitbucket, cpu: 1, memory: 512Mi, timeout_class: 6h } }\n" +
		"workflow_images: { bitbucket/workspace-a/repo-a/app: " + entry + " }\n"
}

// brokeringProfileJobConfig is that mapping with the catalog's default entry:
// the workflow runs on the default entry's job.
func brokeringProfileJobConfig() string {
	return brokeringProfileJobConfigFor(config.DefaultCatalogEntry)
}

// brokeringProfileJob is the profile job workspace-a/repo-a's app workflow runs
// on: gcp.ProfileJobName of the profile and the entry the mapping names. It is
// the job the bitbucket-direct check reads now that it derives no per-repository
// name (J5d-b5).
func brokeringProfileJob() string { return brokeringProfileJobFor(config.DefaultCatalogEntry) }

// brokeringProfileJobFor is that job for an entry the caller names.
func brokeringProfileJobFor(entry string) string { return gcp.ProfileJobName("standard", entry) }

// jobMountingBitbucketToken seeds the rig's profile job for the repository's
// app workflow with the one mount the check reads: the repository's own
// Bitbucket token, as a job applied before the flip holds it. It writes the
// profile and the mapping that give the workflow a profile job (J5d-b5), since
// a workflow the mapping does not name has no profile job at all.
func (r *brokeringRig) jobMountingBitbucketToken(t *testing.T) string {
	t.Helper()
	addLocalLines(t, r.doctorRig, brokeringProfileJobConfig())
	return r.jobMountingToken(t, brokeringProfileJob())
}

// jobMountingToken is that mount on the job named job: any job of the workflow
// mounts the token the same way, whether it carries an account in its name or
// not.
func (r *brokeringRig) jobMountingToken(t *testing.T, job string) string {
	t.Helper()
	slug := mustSlug("bitbucket", "workspace-a/repo-a")
	env := config.ReservedSecrets[config.BitbucketSecret]
	id := gcp.SecretID(slug, config.BitbucketSecret)
	r.run.SetJobJSON(job, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+job+`",
	  "template":{"template":{"containers":[{"image":"fake/app","env":[
	    {"name":"`+env+`","valueSource":{"secretKeyRef":{"secret":"`+id+`","version":"latest"}}}]}]}}}`)
	return job
}

// TestDoctorBrokeringMountedTokenOnFlippedInstallation: the red step. On a
// repository the credentials service serves, whose jobs the flip list names
// the token for (B1.13 part two), a job must have given the mount up: a job
// that still mounts it was applied before the flip, and the next deploy of
// that job would fail on a mount whose accessor is gone. Doctor warns.
func TestDoctorBrokeringMountedTokenOnFlippedInstallation(t *testing.T) {
	r := newBrokeringRig(t)
	r.serveTheRepository(t)
	job := r.jobMountingBitbucketToken(t)

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	cs := checksByID(o, "bitbucket-direct")
	if len(cs) != 1 {
		t.Fatalf("bitbucket-direct emitted %d check(s), want 1: %+v", len(cs), o.Checks)
	}
	c := cs[0]
	if c.OK || c.Severity != "warning" {
		t.Fatalf("bitbucket-direct = %+v, want a warning", c)
	}
	if !strings.Contains(c.Problem, "workspace-a/repo-a") || !strings.Contains(c.Problem, config.BitbucketSecret) {
		t.Fatalf("the warning does not name the repository and the credential: %q", c.Problem)
	}
	if !strings.Contains(c.Fix, "update in") {
		t.Fatalf("the fix does not name the command that re-applies the job: %q", c.Fix)
	}
	if !strings.Contains(c.Problem, job) {
		t.Fatalf("the warning does not name the job that still mounts it: %q", c.Problem)
	}
}

// brokeringProfileJobAccount is the account the installation root grants
// roles/run.invoker to on the credentials service: the project's one shared
// profile job account (identitywire.ProfileJobAccount). Every launch of the
// project runs on it, so the grant is one and it is the project's, not a
// repository's.
func brokeringProfileJobAccount() string {
	return "serviceAccount:" + identitywire.ProfileJobAccount("proj-1234")
}

// brokeringRepositoryJobAccount is one repository's own job account, the member
// the per-repository model granted roles/run.invoker to: a policy that names it
// and not the shared profile job account is the state the check has to report,
// and it is what a test uses to tell the shared grant from a repository's.
func brokeringRepositoryJobAccount() string {
	return "serviceAccount:" + testutil.ServiceAccountNamed(mustSlug("bitbucket", "workspace-a/repo-a"), "app") + "@proj-1234.iam.gserviceaccount.com"
}

// brokeringBundleDoc is the bundle document the credentials service holds, in
// its own `name: value` format: the Bitbucket token beside one model
// credential, so a test that looks for a leak has two values to look for.
func brokeringBundleDoc(t *testing.T, token string) string {
	t.Helper()
	return config.BitbucketSecret + ": " + token + "\n" + config.AnthropicSecret + ": " + credsValue(t, "model") + "\n"
}

// putBundle writes the bundle document into the rig's Secret Manager, as
// `fugaro creds set` does, and lets the fake hand the value back: its access
// call fails the test until a test allows it, which is what keeps every other
// read in these tests from touching a value by accident.
func (r *brokeringRig) putBundle(t *testing.T, doc string) string {
	t.Helper()
	id := credsvc.BundleSecretID("aurora")
	r.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue}, []byte(doc))
	r.sm.AllowAccess()
	r.tokenUnbundled = false
	return id
}

// putDisabledBundle is putBundle with its version disabled, which Secret
// Manager will not serve.
func (r *brokeringRig) putDisabledBundle(t *testing.T, doc string) {
	t.Helper()
	r.sm.DisableVersions(r.putBundle(t, doc))
	r.tokenUnbundled = true
}

// putBundledToken is the converged state: runs read the git credential from the
// bundle (G21), so doctor counts it stored only when the bundle holds it too.
func (r *brokeringRig) putBundledToken(t *testing.T) {
	t.Helper()
	r.putBundle(t, brokeringBundleDoc(t, "bundle-token-value"))
}

// putEmptyBundle creates the bundle container with no version in it, which is
// the state the installation's own apply leaves and the first `creds set`
// starts from: the service is deployed, and the loader has no document to
// serve a run's credential out of.
func (r *brokeringRig) putEmptyBundle(t *testing.T) string {
	t.Helper()
	id := credsvc.BundleSecretID("aurora")
	r.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue}, nil)
	r.tokenUnbundled = true
	return id
}

// publishPolicyNode points the rig's config at a Realtime Database holding the
// project's published policy node, and returns it: the verifier list the
// credentials service is deployed with is the node's whenever this checkout's
// config states none of its own (localcfg.VerifierAccountsEffective), so that
// is the document the check has to read. The marker, the deployed rules and
// the project node are doctorPolicyRig's, because projectpolicy.Read gates on
// the first two and every other policy check reads the same fake. An empty
// policyNode publishes no node at all — a backend whose policy is not there.
func (r *brokeringRig) publishPolicyNode(t *testing.T, policyNode string) *gcpfake.RTDB {
	t.Helper()
	db := gcpfake.NewRTDB(t)
	db.Set("fugaro/project", "aurora")
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	db.SetRules(gen)
	if policyNode != "" {
		db.Set(projectpolicy.PathShared(), json.RawMessage(policyNode))
	}
	addLocalLines(t, r.doctorRig, "budget: { mode: enforce, per_run_usd: 5, rtdb_url: "+db.URL+" }\n")
	return db
}

// policyNodeWithVerifiers is a published policy node an installation could
// have, with its verifier list written exactly as the test spells it. The
// member is appended by hand rather than set on the struct: projectpolicy's
// own encoder drops an empty list (omitempty), and a node holding
// `verifier_accounts: []` — the document a hand edit or an older writer leaves
// — is exactly what the check has to be able to read.
func policyNodeWithVerifiers(t *testing.T, verifiers string) string {
	t.Helper()
	base, err := json.Marshal(doctorPolicy(func(p *projectpolicy.Policy) {
		p.AllowRepos = []string{"bitbucket/workspace-a/repo-a"}
	}))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(base), "}") + `,"verifier_accounts":` + verifiers + "}"
}

// pinDoctorNow makes the age checks measure against now for one test.
func pinDoctorNow(t *testing.T, now func() time.Time) {
	t.Helper()
	old := doctorNow
	doctorNow = now
	t.Cleanup(func() { doctorNow = old })
}

// TestDoctorBrokeringCredentialsServiceDeployed: the check reads the service's
// own policy, and it is a warning in both failing directions — a service the
// installation opted into that is not there, and a service no job account may
// invoke. Neither fails doctor without --strict: an installation mid-opt-in is
// a legitimate state. The installation that never opted in is not silent here
// either, and it is the first of the states
// TestDoctorReportsTheServiceStateInOneLine owns.
func TestDoctorBrokeringCredentialsServiceDeployed(t *testing.T) {
	t.Run("deployed with the grant", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName, gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		// The bundle holds a version, so the grant is the only question this
		// rig leaves open: a bundle with nothing in it is a state of its own
		// (TestDoctorReportsTheServiceStateInOneLine).
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("credentials-service-deployed = %+v, want one ok check", cs)
		}
	})

	// The verifier half of the bundle read's rule: the local config of this rig
	// writes no verifier_accounts at all, which does NOT admit nobody — an
	// absent key leaves the module's own verifier account admitted, and a list
	// written EMPTY is the one state that does not (the module's own three
	// states, which localcfg.VerifierAccounts keeps verbatim). Reporting the
	// absent key as the empty list would call every healthy installation a
	// service that admits nobody.
	t.Run("deployed with no verifier_accounts written", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName, gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("credentials-service-deployed = %+v, want one ok check", cs)
		}
		if strings.Contains(cs[0].Problem, "admits nobody") {
			t.Errorf("a config that writes no verifier_accounts leaves the installation's own account admitted, and the line says it admits nobody: %q", cs[0].Problem)
		}
	})

	t.Run("no service", func(t *testing.T) {
		r := newBrokeringRig(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("credentials-service-deployed = %+v, want one warning", cs)
		}
		if !strings.Contains(cs[0].Problem, infra.CredentialsServiceName) || !strings.Contains(cs[0].Problem, "proj-1234") {
			t.Errorf("the warning does not name the service and the project: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Fix, "update") {
			t.Errorf("the fix does not name the command that re-applies the installation: %q", cs[0].Fix)
		}
	})

	// A custom role is a role doctor cannot judge, but only a binding that
	// names the job account is a question about that account: a custom role
	// granted to somebody else may or may not carry run.invoke, and it says
	// nothing about whether this job may invoke the service. Reporting the job
	// as unread for it is doctor answering "could not be checked" to a policy
	// that answered the question.
	t.Run("a custom role granted to somebody else", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}},
			gcpfake.Binding{Role: "projects/proj-1234/roles/deployer", Members: []string{"serviceAccount:someone-else@proj-1234.iam.gserviceaccount.com"}})
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("credentials-service-deployed = %+v, want one ok check: the invoker grant is there and the custom role is somebody else's", cs)
		}
	})

}

// TestDoctorMarksTheReadFailureOfTheDeployedHalfAsUnread: every arm of this
// check a read that did not answer produces carries the unread marker, on both
// halves — the one that could not look at the service at all and the one whose
// grant could not be judged. It is not decoration: doctorClassOf files an
// unmarked arm as a measurement of the installation when its severity is info,
// and workspaceMemberServing tells a member's service that was not read from one
// that does not serve by this field alone. The severity stays a warning, so the
// state prints and --strict is where it becomes a failure — nothing was read.
func TestDoctorMarksTheReadFailureOfTheDeployedHalfAsUnread(t *testing.T) {
	// No Cloud Run endpoint: the check cannot look at the service at all, which
	// is the closure every read this half makes goes through — the job accounts,
	// the API, the service's own policy.
	lc := &localcfg.Config{
		Name:               "fugaro",
		GCPProject:         "proj-1234",
		Region:             "us-east5",
		CredentialsService: &localcfg.CredentialsService{URL: "https://fugaro-credentials-abc-uc.a.run.app"},
		Endpoints:          localcfg.Endpoints{NoAuth: true},
		Repos: map[string]localcfg.Repo{
			"workspace-a/repo-a": {Provider: "bitbucket", Workflows: []string{"app"}},
		},
	}
	assertUnreadReadFailure(t, "the service could not be read", "the credentials service could not be read",
		doctorCredentialsServiceDeployed(t.Context(), lc))
}

// assertUnreadReadFailure is the one shape both read-failure arms of this check
// have to keep: a warning that says the fact was not read, marked unread so that
// a reader outside the sentence — doctorClassOf, workspaceMemberServing — can
// tell it from a fact about the service, and so that --strict still does not go
// green over an installation nobody could look at.
func assertUnreadReadFailure(t *testing.T, what, sentence string, checks []doctorCheck) {
	t.Helper()
	cs := checksByID(doctorOutput{Checks: checks}, "credentials-service-deployed")
	if len(cs) != 1 {
		t.Fatalf("%s emitted %d checks, want one: %+v", what, len(cs), cs)
	}
	if cs[0].OK || cs[0].Severity != "warning" {
		t.Fatalf("%s is reported as %+v, want the warning of a read that failed", what, cs[0])
	}
	if !cs[0].unread {
		t.Errorf("%s does not carry the unread marker: %+v", what, cs[0])
	}
	// The arm is the one under test and not its neighbour: both say a read did
	// not answer, and only the sentence says which read.
	if !strings.Contains(cs[0].Problem, sentence) {
		t.Errorf("%s is the wrong arm: %q", what, cs[0].Problem)
	}
	if !checksFail(cs, true) {
		t.Errorf("%s leaves --strict green: %+v", what, cs[0])
	}
}

// TestDoctorCredentialsServiceDeployedJudgesTheSharedJobAccountOnce: the
// invoker grant is ONE, and it is the project's. Every launch of the project
// runs on the profile job as the same account
// (identitywire.ProfileJobAccount), and the installation root writes that one
// account roles/run.invoker on the service
// (google_cloud_run_v2_service_iam_member.profile_job_invoker), so the check
// asks the service's own policy about that one member and nothing per
// repository. A policy that grants a repository's own job account — what the
// per-repository model wrote before the profile job, and what an installation
// that never ran the update which moved it still holds — is not the grant: the
// runs it has to admit are the shared account's, so the check reports the
// missing grant, names the shared account it judged, and its fix is the
// ordinary update, which re-applies the installation root and writes the one
// grant for every repository at once.
func TestDoctorCredentialsServiceDeployedJudgesTheSharedJobAccountOnce(t *testing.T) {
	t.Run("the shared account's grant is the whole question", func(t *testing.T) {
		r := newBrokeringVariantsRig(t, true)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("credentials-service-deployed = %+v, want one ok check: the shared job account holds the grant, and no repository's account is a question of its own", cs)
		}
	})

	t.Run("a repository's own job account is not the grant", func(t *testing.T) {
		r := newBrokeringVariantsRig(t, true)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringRepositoryJobAccount()}})
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("credentials-service-deployed = %+v, want one warning: the shared account the runs use holds no grant", cs)
		}
		if !strings.Contains(cs[0].Problem, brokeringProfileJobAccount()) {
			t.Errorf("the line does not name the shared account it judged: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Fix, "update") {
			t.Errorf("the fix does not name the ordinary update: %q", cs[0].Fix)
		}
		if strings.Contains(cs[0].Fix, "--repo") || strings.Contains(cs[0].Problem, "--repo") {
			t.Errorf("the grant is the project's and the line still reads per repository: problem %q fix %q", cs[0].Problem, cs[0].Fix)
		}
	})
}

// TestDoctorCredentialsServiceDeployedSpeaksThePhrasesCheck191Matches: the live
// check's `proxied` row reads this line, and it tells its arms apart by their
// words — the row's JSON carries nothing a reader outside the Go code can branch
// on (scripts/live-checks/check191.sh, its `switch` reading). The check stops on
// the arms where the service cannot serve a run at all: an installation with no
// service, where proxy: true brokers nothing, and a service that admits every
// job account and holds nothing to serve a model credential out of, where every
// model call of a run is refused — the states its own prerequisites name, and
// the two where a `proxied: PASS` would launch three runs against a service that
// answers none of them.
//
// The arms the check reads PAST are the ones about the invoker grant: the switch
// is the credentials service's own IAM policy crossed with the repository's own
// jobs, so a sentence about the installation's one grant decides nothing there.
// Those two arms are also the ones
// doctorCredentialsServiceDeployed returns BEFORE doctorCredentialsServiceServing
// — the read that sees the bundle — so the check reads the bundle itself in that
// state rather than reading the arm as a service that can serve a run.
//
// Every phrase is pinned on the Go side of the contract, where a reword lands: a
// sentence this file stops speaking is an arm the check does not place, and the
// check records that as unmeasured (exit 2, nothing launched) rather than as a
// switch that is on. That is the safe direction. The reverse is pinned too: an
// arm listed as one the check must NOT place carries no other arm's phrase, so a
// needle that came to match two arms fails here — doctor's arms for a read that
// failed carry "may invoke it could not be checked" in their own sentence, and a
// check that read that tail as the custom-role arm would report an installation
// nobody could read as one whose only open question was the grant.
func TestDoctorCredentialsServiceDeployedSpeaksThePhrasesCheck191Matches(t *testing.T) {
	// deployed is the service every arm after the first two starts from: there,
	// admitting this installation's one job account, with the bundle container
	// its own apply creates and no version in it.
	deployed := func(t *testing.T) *brokeringRig {
		t.Helper()
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		r.putEmptyBundle(t)
		return r
	}
	// serving is the same service with a version in its bundle, which is the one
	// state whose line is silent.
	serving := func(t *testing.T) *brokeringRig {
		t.Helper()
		r := deployed(t)
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
		return r
	}
	cases := []struct {
		arm    string
		phrase string
		// unplaced is an arm the check must NOT place: its line carries none of
		// the phrases below, so the check records it as unmeasured (exit 2,
		// nothing launched).
		unplaced bool
		build    func(t *testing.T) *brokeringRig
	}{
		{
			arm:    "the installation carries no service",
			phrase: "has no credentials service",
			build:  newBrokeringNoServiceRig,
		},
		{
			arm:    "the block is written and Cloud Run has no service",
			phrase: "Cloud Run has no service",
			build:  newBrokeringRig,
		},
		{
			arm:    "the service's bundle holds no version",
			phrase: "it admits nobody: every job account may invoke it, and",
			build:  deployed,
		},
		{
			arm:    "the newest bundle version is disabled",
			phrase: "it admits nobody: every job account may invoke it, and",
			build: func(t *testing.T) *brokeringRig {
				t.Helper()
				r := deployed(t)
				r.putDisabledBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
				return r
			},
		},
		{
			arm:    "the verify route admits nobody",
			phrase: "admits nobody on the verify route",
			build: func(t *testing.T) *brokeringRig {
				t.Helper()
				r := serving(t)
				addLocalLines(t, r.doctorRig, "verifier_accounts: []\n")
				return r
			},
		},
		{
			// The catch-all arm for a read that failed before the service was
			// ever looked at. Its sentence carries "whether its callers may
			// invoke it could not be checked", which is why the custom-role
			// needle above is that arm's own clause and not that tail: a check
			// that matched the tail would read this arm as one about the grant.
			arm:      "a read that failed before the service was looked at",
			unplaced: true,
			build:    newBrokeringUnreadableRig,
		},
		{
			arm:   "every job account may invoke it, with a version in the bundle",
			build: serving,
		},
	}
	// placed is every phrase the check DOES place an arm by, which is what an
	// arm listed as unplaced must carry none of.
	var placed []string
	for _, c := range cases {
		if c.phrase != "" {
			placed = append(placed, c.phrase)
		}
	}
	for _, c := range cases {
		t.Run(c.arm, func(t *testing.T) {
			o, err := c.build(t).doctor(t)
			if err != nil {
				t.Fatalf("doctor: %v", err)
			}
			cs := checksByID(o, "credentials-service-deployed")
			if len(cs) != 1 {
				t.Fatalf("the state emitted %d credentials-service-deployed checks, want exactly one: %+v", len(cs), cs)
			}
			if c.unplaced {
				if cs[0].Problem == "" {
					t.Fatalf("this arm is listed as one the check does not place, and its line is empty — an empty line is the serving arm, which the check reads past")
				}
				for _, p := range placed {
					if strings.Contains(cs[0].Problem, p) {
						t.Errorf("check191.sh must not place this arm, and its line carries the phrase %q it places another one by: %q", p, cs[0].Problem)
					}
				}
				return
			}
			if c.phrase == "" {
				if cs[0].Problem != "" {
					t.Fatalf("the serving arm carries a problem: check191.sh places this arm by its silence, and a line here reads as one it does not place: %q", cs[0].Problem)
				}
				return
			}
			if !strings.Contains(cs[0].Problem, c.phrase) {
				t.Errorf("check191.sh tells this arm apart by %q, and the line does not carry it: %q", c.phrase, cs[0].Problem)
			}
		})
	}
}

// TestDoctorVerifierListIsTheDeployedOne: the verify route's list is not this
// checkout's file. It is the list the service is deployed with, which
// localcfg.VerifierAccountsEffective derives from the file when the file
// states one and from the published policy node otherwise, so a machine whose
// config says nothing about the key and a node that holds an empty list is a
// service that admits nobody — the one answer this line may not give as a
// plain ok. The other direction is a healthy service: a node that names a
// verifier is not the empty list, and calling it one would be as wrong as the
// silence.
func TestDoctorVerifierListIsTheDeployedOne(t *testing.T) {
	// deployed is the service itself: up, admitting this installation's one
	// job account, with a version in its bundle, so the verifier half is the
	// only question the rig leaves open.
	deployed := func(t *testing.T) *brokeringRig {
		t.Helper()
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
		return r
	}
	verifier := infra.VerifierAccountID + "@proj-1234.iam.gserviceaccount.com"

	t.Run("an empty list in the node is the state, not a plain ok", func(t *testing.T) {
		r := deployed(t)
		r.publishPolicyNode(t, policyNodeWithVerifiers(t, "[]"))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK || cs[0].Severity != "info" {
			t.Fatalf("credentials-service-deployed = %+v, want one info measurement", cs)
		}
		if !strings.Contains(cs[0].Problem, "admits nobody on the verify route") {
			t.Errorf("a config that states no list, on a node that holds an empty one, is reported as a serving service: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Problem, "published policy") {
			t.Errorf("the line does not name the layer that holds the empty list: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Fix, verifier) {
			t.Errorf("the fix does not name the account the route should admit: %q", cs[0].Fix)
		}
	})

	t.Run("a node that names a verifier is not called empty", func(t *testing.T) {
		r := deployed(t)
		r.publishPolicyNode(t, policyNodeWithVerifiers(t, `["`+verifier+`"]`))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("credentials-service-deployed = %+v, want one ok check", cs)
		}
		if strings.Contains(cs[0].Problem, "admits nobody") {
			t.Errorf("a node that admits a verifier is reported as a service that admits nobody: %q", cs[0].Problem)
		}
	})

	t.Run("this checkout's config wins over the node's list", func(t *testing.T) {
		r := deployed(t)
		r.publishPolicyNode(t, policyNodeWithVerifiers(t, `["`+verifier+`"]`))
		addLocalLines(t, r.doctorRig, "verifier_accounts: []\n")

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("credentials-service-deployed = %+v, want one ok check", cs)
		}
		if !strings.Contains(cs[0].Problem, "admits nobody on the verify route") {
			t.Errorf("a config that writes an empty list is the list the next apply deploys, and the line does not say it admits nobody: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Problem, "this checkout's config") || strings.Contains(cs[0].Problem, "published policy") {
			t.Errorf("the line does not name this checkout's config as the layer that emptied the list, or blames the node for it: %q", cs[0].Problem)
		}
	})

	t.Run("a node that could not be read is a read that did not answer", func(t *testing.T) {
		r := deployed(t)
		db := r.publishPolicyNode(t, policyNodeWithVerifiers(t, `["`+verifier+`"]`))
		db.DenyRead(projectpolicy.PathShared())

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a read that did not answer must not fail doctor: %v", err)
		}
		cs := checksByID(o, "credentials-service-deployed")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "info" {
			t.Fatalf("credentials-service-deployed = %+v, want one info note about the read", cs)
		}
		if !strings.Contains(cs[0].Problem, "could not be read") {
			t.Errorf("the failed read is not reported as one: %q", cs[0].Problem)
		}
		if checksFail(cs, true) {
			t.Errorf("a read that did not answer fails --strict: %+v", cs[0])
		}
		if def := doctorDefaultOutput(t, cs); strings.Contains(def, "credentials-service-deployed") {
			t.Errorf("a read that did not answer is printed as an item of the default view:\n%s", def)
		}
	})
}

// brokeringServiceState is one row of the owner's table
// (docs/credentials-service/default-on.md §3, DON7): a state the credentials
// service can be in, the rig that holds it, the half of the service its line
// has to name, and what --strict must answer for it.
type brokeringServiceState struct {
	name string
	// names are the halves the line must name. A line that said one
	// undifferentiated "not configured" would name none of them, which is the
	// answer the ruling refused (§1.4).
	names []string
	// absent are the readings the line may not carry, and the one row that has
	// them is the installation that never opted in: on this release the flag is
	// the opt-in and taking it re-writes every repository root, so a line that
	// called that state "not converged" and named a run that "deploys it on
	// every installation" would be telling the operator of a working
	// installation to run a step that can break its workflows.
	absent   []string
	severity string
	// red is what --strict must answer: the four states a run cannot work
	// around are warnings, and the two that are states rather than faults are
	// measurements, which never fail doctor.
	red   bool
	build func(t *testing.T) *brokeringRig
}

// brokeringServiceStates are the six states of the service: the installation
// that carries no service at all, the one whose block is written and
// whose service is not deployed, the deployed service whose bundle holds no
// version, the deployed service whose newest bundle version is disabled, the
// deployed service whose verifier list admits nobody, and the deployed service
// with a job account missing its invoker grant.
func brokeringServiceStates() []brokeringServiceState {
	// deployed is the service every state after the first two starts from:
	// there, admitting this installation's one job account, with the bundle
	// container its own apply creates (and no version in it).
	deployed := func(t *testing.T) *brokeringRig {
		t.Helper()
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		r.putEmptyBundle(t)
		return r
	}
	return []brokeringServiceState{
		{
			// DON1's own state, and what the ruling of 2026-11-05 turns the
			// old opt-in into: an installation with no service at all is one
			// whose update could not deploy it (no Firebase backend, no
			// repository job), not one that never asked, and it is not behind
			// the release — its runs fetch their model credential the way they
			// did before the service existed. The line may not read as "run
			// this" either: the deploy is the ordinary update, and what moves a
			// repository's credential out of its jobs is the switch, so what is
			// pinned here is the deploy's own reach and what the switch costs
			// when it is on. The switch's terms are pinned as of B2.4: the pin
			// used to be the cascade alone, which was the whole of the
			// condition while the switch admitted the cascade alone, and the
			// line now has to name the two the other auths add — the budget
			// mode, and the bundle entry the auth's runs are served under.
			name:     "the installation carries no credentials service",
			names:    []string{infra.CredentialsServiceName, selfCommand() + " update", "deploys one on every installation", "needs only the installation's Firebase backend", "an empty routing table", "re-applied with the switch", "an api-key or oauth one only where its budget mode is observe or enforce", selfCommand() + " creds set github-app-key"},
			absent:   []string{"repository job", "has not converged", "opt in", "provision-credentials", "nothing for a run to fetch"},
			severity: "info",
			build:    newBrokeringNoServiceRig,
		},
		{
			name:     "the block is written and the service is not deployed",
			names:    []string{infra.CredentialsServiceName, "proj-1234"},
			severity: "warning",
			red:      true,
			build:    newBrokeringRig,
		},
		{
			// deployed is this state already: the container its apply creates
			// is there with no version in it, so the service has no document
			// to serve a run's credential out of and admits nobody — and every
			// model call of a run against it is refused, which is why the
			// state is a warning and not a measurement: doctor may not answer
			// "everything checked is ok" for an installation whose runs all
			// fail.
			name:     "the deployed service's bundle holds no version",
			names:    []string{"creds set"},
			severity: "warning",
			red:      true,
			build:    deployed,
		},
		{
			// The bundle holds a version and Secret Manager will not serve it:
			// DisableVersions is the state an operator's incident disable
			// leaves, and the one `creds ls` and `creds set` both refuse as
			// their own (credsDisabledRefusal). A check that read only whether
			// a version exists answered the bare ok here.
			name:     "the deployed service's newest bundle version is disabled",
			names:    []string{infra.CredentialsServiceName, "DISABLED", "gcloud secrets versions enable"},
			severity: "warning",
			red:      true,
			build: func(t *testing.T) *brokeringRig {
				t.Helper()
				r := deployed(t)
				r.putDisabledBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
				return r
			},
		},
		{
			name:     "the deployed service's verifier list admits nobody",
			names:    []string{infra.VerifierAccountID},
			severity: "info",
			build: func(t *testing.T) *brokeringRig {
				t.Helper()
				r := deployed(t)
				r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
				addLocalLines(t, r.doctorRig, "verifier_accounts: []\n")
				return r
			},
		},
	}
}

// TestDoctorReportsTheServiceStateInOneLine is DON7's headline: whatever the
// service's state, this one check says it in exactly one line — the check is
// never silent and never two lines — and the line's severity is the state's
// own. The four states a run cannot work around fail --strict and print; the
// two that are states rather than faults do neither, so the default view stays
// the one line the owner asked for.
func TestDoctorReportsTheServiceStateInOneLine(t *testing.T) {
	for _, state := range brokeringServiceStates() {
		t.Run(state.name, func(t *testing.T) {
			o, err := state.build(t).doctor(t)
			if err != nil {
				t.Fatalf("a state of the service must not fail doctor without --strict: %v", err)
			}
			cs := checksByID(o, "credentials-service-deployed")
			if len(cs) != 1 {
				t.Fatalf("the state emitted %d credentials-service-deployed checks, want exactly one: %+v", len(cs), cs)
			}
			c := cs[0]
			if c.Severity != state.severity {
				t.Errorf("severity = %q, want %q: %+v", c.Severity, state.severity, c)
			}
			if c.Problem == "" || c.Fix == "" {
				t.Errorf("the state's one line is not one line: %+v", c)
			}
			if checksFail(cs, false) {
				t.Errorf("the state fails doctor without --strict: %+v", c)
			}
			if got := checksFail(cs, true); got != state.red {
				t.Errorf("--strict = %v, want %v: %+v", got, state.red, c)
			}
			def := doctorDefaultOutput(t, cs)
			if state.red {
				if !strings.Contains(def, "credentials-service-deployed") {
					t.Errorf("a warning is not an item of the default view:\n%s", def)
				}
			} else if def != "fugaro doctor: ok — everything checked is ok\n" {
				t.Errorf("an installation that is behind the release printed an item:\n%s", def)
			}
			if all := doctorAllOutput(t, cs); !strings.Contains(all, c.Problem) {
				t.Errorf("--all does not carry the state's line:\n%s", all)
			}
		})
	}
}

// TestDoctorCountsABundleItCouldNotRead: the deployed service is a read doctor
// owes an answer about, and a read that failed is not an "ok" line — the check
// says the fact could not be read, the default view counts it rather than
// prints it, and nothing about it fails doctor. It is the one state of this
// check that is neither the service's nor the installation's: it is doctor's
// own, and it may not be answered with silence.
func TestDoctorCountsABundleItCouldNotRead(t *testing.T) {
	r := newBrokeringRig(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.svcs.SetServicePolicy(infra.CredentialsServiceName,
		gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
	// The Secret Manager API the bundle read goes through, pointed at a port
	// nothing answers on: the state under test is the read failing, which is
	// not the bundle being empty, and the line may not report one as the other.
	data, err := os.ReadFile(r.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(string(data), "secret_manager: "+r.sm.URL+"/", "secret_manager: http://127.0.0.1:1/", 1)
	if cfg == string(data) {
		t.Fatal("the rig's config does not name the Secret Manager fake")
	}
	if err := os.WriteFile(r.cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	o, _ := r.doctor(t)
	cs := checksByID(o, "credentials-service-deployed")
	if len(cs) != 1 {
		t.Fatalf("the state emitted %d credentials-service-deployed checks, want exactly one: %+v", len(cs), cs)
	}
	c := cs[0]
	if c.OK || c.Severity != "info" {
		t.Errorf("a read that failed is reported as %+v, want the info note of a read that failed", c)
	}
	if !strings.Contains(c.Problem, "could not be read") {
		t.Errorf("the line does not say the read did not answer: %q", c.Problem)
	}
	if c.Class != doctorClassAudit {
		t.Errorf("the state is %q, want %q: a failed read is never a measurement", c.Class, doctorClassAudit)
	}
	if checksFail(cs, true) {
		t.Errorf("a read that failed fails --strict: %+v", c)
	}
	def := doctorDefaultOutput(t, cs)
	if strings.Contains(def, "credentials-service-deployed") {
		t.Errorf("the default view prints the unread line instead of counting it:\n%s", def)
	}
	if !strings.Contains(def, "1 finding in --all") {
		t.Errorf("the state is not counted in the default view:\n%s", def)
	}
	if all := doctorAllOutput(t, cs); !strings.Contains(all, "could not be read") {
		t.Errorf("--all does not carry the line:\n%s", all)
	}
}

// TestDoctorNamesTheMissingHalfNotNotConfigured is §1.4's one sentence that
// must be true of every one of those states: the service is deployed (or not),
// and the line names WHICH half is missing — the bundle, the verifier account,
// the job accounts — rather than reporting one undifferentiated "not
// configured", which sends a reader to a key name instead of to the thing that
// is actually absent.
func TestDoctorNamesTheMissingHalfNotNotConfigured(t *testing.T) {
	for _, state := range brokeringServiceStates() {
		t.Run(state.name, func(t *testing.T) {
			o, err := state.build(t).doctor(t)
			if err != nil {
				t.Fatalf("doctor: %v", err)
			}
			cs := checksByID(o, "credentials-service-deployed")
			if len(cs) != 1 {
				t.Fatalf("%s emitted %d credentials-service-deployed checks, want exactly one: %+v", state.name, len(cs), cs)
			}
			c := cs[0]
			if strings.Contains(strings.ToLower(c.Problem), "not configured") {
				t.Errorf("the line reports one undifferentiated state: %q", c.Problem)
			}
			for _, want := range state.names {
				if !strings.Contains(c.Problem+c.Fix, want) {
					t.Errorf("the line does not name %q, which is what this state is missing: %q", want, c.Problem+" / "+c.Fix)
				}
			}
			for _, unwanted := range state.absent {
				if strings.Contains(strings.ToLower(c.Problem+" "+c.Fix), strings.ToLower(unwanted)) {
					t.Errorf("the line reads as %q, which this state is not: %q", unwanted, c.Problem+" / "+c.Fix)
				}
			}
		})
	}
}

// TestDoctorBrokeringBundleBitbucketToken: the bundle's own check, and the
// flag that gates it. Without --check-bitbucket-token the service is never
// asked, and with it a service that holds no token is a warning exactly
// because a proxied repository is waiting for one.
func TestDoctorBrokeringBundleBitbucketToken(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		r := newBrokeringRig(t)
		useTokenCheck(t, tokenAccepted(config.BitbucketSecret))

		o, err := r.doctor(t, "--check-bitbucket-token")
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "bundle-bitbucket-token")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("bundle-bitbucket-token = %+v, want one ok check", cs)
		}
		vs := checksByID(o, "bitbucket-token-valid")
		if len(vs) != 1 || !vs[0].OK {
			t.Fatalf("bitbucket-token-valid = %+v, want one ok check", vs)
		}
	})

	t.Run("holds none", func(t *testing.T) {
		r := newBrokeringRig(t)
		useTokenCheck(t)

		o, err := r.doctor(t, "--check-bitbucket-token")
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "bundle-bitbucket-token")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("bundle-bitbucket-token = %+v, want one warning", cs)
		}
		if !strings.Contains(cs[0].Problem, config.BitbucketSecret) || !strings.Contains(cs[0].Problem, "admitted") {
			t.Errorf("the warning does not name the credential and the proxy: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Fix, "creds set "+config.BitbucketSecret) {
			t.Errorf("the fix does not name the command that stores it: %q", cs[0].Fix)
		}
		if vs := checksByID(o, "bitbucket-token-valid"); len(vs) != 0 {
			t.Errorf("a verdict was reported with no token held: %+v", vs)
		}
	})

	t.Run("never asked without the flag", func(t *testing.T) {
		r := newBrokeringRig(t)
		svc := useTokenCheck(t, tokenAccepted(config.BitbucketSecret))

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if cs := checksByID(o, "bundle-bitbucket-token"); len(cs) != 0 {
			t.Errorf("the tokens were checked without --check-bitbucket-token: %+v", cs)
		}
		if vs := checksByID(o, "bitbucket-token-valid"); len(vs) != 0 {
			t.Errorf("Bitbucket was asked without --check-bitbucket-token: %+v", vs)
		}
		if svc.calls() != 0 {
			t.Errorf("the check route was asked %d time(s) without the flag", svc.calls())
		}
	})
}

// TestDoctorBrokeringBitbucketTokenValid: what the service's verdict is worth.
// A token Bitbucket refuses is a warning, with the repository it serves named
// — every run of it fails at its first git call.
func TestDoctorBrokeringBitbucketTokenValid(t *testing.T) {
	r := newBrokeringRig(t)
	useTokenCheck(t, tokenRefusedBy(config.BitbucketSecret, "Bitbucket refused the token"))

	o, err := r.doctor(t, "--check-bitbucket-token")
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	vs := checksByID(o, "bitbucket-token-valid")
	if len(vs) != 1 || vs[0].OK || vs[0].Severity != "warning" {
		t.Fatalf("bitbucket-token-valid = %+v, want one warning", vs)
	}
	if !strings.Contains(vs[0].Problem, "workspace-a/repo-a") {
		t.Errorf("the warning does not name the repository: %q", vs[0].Problem)
	}
	if !strings.Contains(vs[0].Fix, "creds set "+config.BitbucketSecret) {
		t.Errorf("the fix does not name the command that replaces it: %q", vs[0].Fix)
	}
}

// bitbucketTokensConfig is the owner's side of an installation holding TYPED
// Bitbucket tokens (T10): two Bitbucket repositories this checkout's config
// records, of which the project_secrets entry proxies the ones allow names, and
// the bitbucket_tokens records the checks read — the coverage each token
// reaches, which is what decides the repository a token is asked about.
func bitbucketTokensConfig(allow, records string) string {
	return "project_secrets:\n  bitbucket-token:\n    allow_data_to: [" + allow + "]\n    proxy: true\n" +
		"repos:\n  workspace-a/repo-a: { provider: bitbucket, workflows: [app] }\n" +
		"  workspace-a/repo-b: { provider: bitbucket, workflows: [app] }\n" + records
}

// newBitbucketTokensRig is that installation with the credentials service
// deployed and the bundle document a test writes, plus the token's own
// project-wide container: a rig with no version anywhere is red for a reason
// that has nothing to do with these checks.
func newBitbucketTokensRig(t *testing.T, allow, records, bundle string) *brokeringRig {
	t.Helper()
	r := newBrokeringCheckout(t, true)
	addLocalLines(t, r.doctorRig, bitbucketTokensConfig(allow, records))
	putProjectSecret(t, r.sm, "aurora", config.BitbucketSecret, []byte("bundle-token-value"))
	r.putBundle(t, bundle)
	return r
}

// bitbucketTypedBundleDoc is the bundle an installation with typed tokens
// holds: one entry per named token and the model credential the service's own
// checks need beside them, with no legacy bitbucket-token credential at all —
// the state R3's retirement leaves, and the one where a repository the
// operator proxied can be covered by nothing.
func bitbucketTypedBundleDoc(t *testing.T, names ...string) string {
	t.Helper()
	doc := ""
	for _, name := range names {
		doc += config.BitbucketTokenKey(name) + ": " + credsValue(t, name) + "\n"
	}
	return doc + config.AnthropicSecret + ": " + credsValue(t, "model") + "\n"
}

// bitbucketBundleWithLegacy is that document with the legacy credential beside
// the named tokens: the installation mid-move, where both kinds are served.
func bitbucketBundleWithLegacy(t *testing.T, names ...string) string {
	t.Helper()
	return config.BitbucketSecret + ": " + credsValue(t, "legacy") + "\n" + bitbucketTypedBundleDoc(t, names...)
}

// TestDoctorChecksEveryStoredBitbucketToken is T10's F4: --check-bitbucket-token
// re-checks every stored token and not only the legacy one, and it asks each
// token about the repository its own coverage reaches — the repository a run of
// it would be served by. The rig proxies two repositories and holds a typed
// token covering the second alone, so the two tokens must be asked about
// different repositories, each with its own value, and neither question may be
// skipped: a check that asked only the legacy credential would leave repo-b's
// runs unexplained, which is exactly the state this pins against.
func TestDoctorChecksEveryStoredBitbucketToken(t *testing.T) {
	r := newBitbucketTokensRig(t,
		"workspace-a/repo-a, workspace-a/repo-b",
		"bitbucket_tokens:\n  - {name: ci, type: repo, coverage: [workspace-a/repo-b]}\n",
		bitbucketBundleWithLegacy(t, "ci"))
	useTokenCheck(t, tokenAccepted(config.BitbucketSecret), tokenRefusedBy(config.BitbucketTokenKey("ci"), "Bitbucket refused the token"))

	o, err := r.doctor(t, "--check-bitbucket-token")
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	// The legacy credential serves repo-a, the typed token repo-b: each token
	// was asked about the one repository it covers, with its own value.
	legacy := checksByID(o, "bitbucket-token-valid")
	if len(legacy) != 1 || !legacy[0].OK {
		t.Fatalf("bitbucket-token-valid = %+v, want one ok check: Bitbucket accepts the legacy credential for repo-a", legacy)
	}
	typed := checksByID(o, "bitbucket-token-valid--ci")
	if len(typed) != 1 || typed[0].OK || typed[0].Severity != "warning" {
		t.Fatalf("bitbucket-token-valid--ci = %+v, want one warning", typed)
	}
	if !strings.Contains(typed[0].Problem, "workspace-a/repo-b") {
		t.Errorf("the warning does not name the repository the typed token serves: %q", typed[0].Problem)
	}
	if !strings.Contains(typed[0].Fix, "creds set "+config.BitbucketTokenKey("ci")) {
		t.Errorf("the fix does not name the command that replaces the typed token: %q", typed[0].Fix)
	}
	if !strings.Contains(typed[0].Fix, "--coverage workspace-a/repo-b") {
		t.Errorf("the fix does not carry the record's own coverage: %q", typed[0].Fix)
	}
	// The one-screen view: the typed token's line is its own ID's sentence, so
	// a reader who passed the flag sees which token is dead rather than a
	// sentence about "the token".
	def := doctorDefaultOutput(t, o.Checks)
	if !strings.Contains(def, "! bitbucket-token-valid--ci  Bitbucket refuses this typed Bitbucket token, or could not be asked about it.") {
		t.Errorf("the typed token's warning is not on the one screen in its own words:\n%s", def)
	}
}

// TestDoctorNamesBrokenBitbucketToken is the other half of T10's second
// finding: a stored token the credential state holds as broken. Bitbucket
// answered 401 for it once, the selection skips a broken token, and nothing
// ends the state but the token being replaced — so a repository only it covers
// is refused with nothing else saying why. The line names the token, because
// the operator's next move is to replace that one.
func TestDoctorNamesBrokenBitbucketToken(t *testing.T) {
	r := newBitbucketTokensRig(t,
		"workspace-a/repo-a",
		"bitbucket_tokens:\n  - {name: ci, type: repo, coverage: [workspace-a/repo-a]}\n",
		bitbucketTypedBundleDoc(t, "ci"))
	// The state store the service writes into, with the token held as broken:
	// the mark a 401 leaves (creds.Break), which carries no hold — a broken
	// token waits for the operator and not for its clock.
	db := r.publishPolicyNode(t, "")
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC).Format(time.RFC3339)
	db.Set(creds.PathTokenStatus(config.BitbucketTokenKey("ci")),
		map[string]any{"state": string(creds.StateBroken), "since": at, "verified_at": at})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	cs := checksByID(o, "bitbucket-token-broken")
	if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
		t.Fatalf("bitbucket-token-broken = %+v, want one warning", cs)
	}
	if !strings.Contains(cs[0].Problem, config.BitbucketTokenKey("ci")) {
		t.Errorf("the warning does not name the broken token: %q", cs[0].Problem)
	}
	if !strings.Contains(cs[0].Fix, "creds set "+config.BitbucketTokenPrefix) {
		t.Errorf("the fix does not name the command that replaces it: %q", cs[0].Fix)
	}
	def := doctorDefaultOutput(t, o.Checks)
	if !strings.Contains(def, "! bitbucket-token-broken  a stored Bitbucket token was refused with 401 and the credential state holds it as broken.") {
		t.Errorf("the broken token is not on the one screen:\n%s", def)
	}

	// And the state a store holding nothing broken leaves: no line at all,
	// because "no token is broken" is not a finding — and it is not silence
	// about a read doctor did not make, either: the store answered.
	t.Run("nothing broken", func(t *testing.T) {
		r := newBitbucketTokensRig(t,
			"workspace-a/repo-a",
			"bitbucket_tokens:\n  - {name: ci, type: repo, coverage: [workspace-a/repo-a]}\n",
			bitbucketTypedBundleDoc(t, "ci"))
		db := r.publishPolicyNode(t, "")
		db.Set(creds.PathTokenStatus(config.BitbucketTokenKey("ci")),
			map[string]any{"state": string(creds.StateAvailable), "verified_at": at})

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if cs := checksByID(o, "bitbucket-token-broken"); len(cs) != 0 {
			t.Errorf("an available token is reported as broken: %+v", cs)
		}
	})
}

// TestDoctorNamesUncoveredAllowedRepository is T10's third finding: a repository
// the project_secrets entry admits with proxy: true, which no stored token
// covers. The credentials service refuses such a run with token_not_covered
// before its first git call, and nothing in the installation can serve it — so
// doctor has to say which repository, and name the command that covers it. The
// red step is the line's absence: an installation whose bundle holds a typed
// token and no legacy credential produced no line about this repository at all.
func TestDoctorNamesUncoveredAllowedRepository(t *testing.T) {
	r := newBitbucketTokensRig(t,
		"workspace-a/repo-a",
		"bitbucket_tokens:\n  - {name: ci, type: repo, coverage: [workspace-a/repo-b]}\n",
		bitbucketTypedBundleDoc(t, "ci"))
	useTokenCheck(t, tokenAccepted(config.BitbucketTokenKey("ci")))

	o, err := r.doctor(t, "--check-bitbucket-token")
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	cs := checksByID(o, "bitbucket-tokens-uncovered")
	if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
		t.Fatalf("bitbucket-tokens-uncovered = %+v, want one warning", cs)
	}
	if !strings.Contains(cs[0].Problem, "workspace-a/repo-a") {
		t.Errorf("the warning does not name the repository nothing covers: %q", cs[0].Problem)
	}
	if !strings.Contains(cs[0].Problem, "token_not_covered") {
		t.Errorf("the warning does not name the refusal a run of it meets: %q", cs[0].Problem)
	}
	if !strings.Contains(cs[0].Fix, "creds set "+config.BitbucketTokenPrefix) || !strings.Contains(cs[0].Fix, "--coverage workspace-a/repo-a") {
		t.Errorf("the fix is not the command that covers the repository: %q", cs[0].Fix)
	}
	if vs := checksByID(o, "bitbucket-token-valid--ci"); len(vs) != 0 {
		t.Errorf("a token that serves no proxied repository got a verdict line: %+v", vs)
	}
	// The bundle's own line still answers what it holds, and it says the
	// legacy credential is not one of them.
	if bs := checksByID(o, "bundle-bitbucket-token"); len(bs) != 1 || !bs[0].OK {
		t.Fatalf("bundle-bitbucket-token = %+v, want one ok check: the bundle holds a typed token", bs)
	} else if !strings.Contains(bs[0].Problem, config.BitbucketTokenKey("ci")) {
		t.Errorf("the bundle's line does not name the typed token it holds: %q", bs[0].Problem)
	}
	def := doctorDefaultOutput(t, o.Checks)
	if !strings.Contains(def, "! bitbucket-tokens-uncovered  a proxied repository no stored Bitbucket token covers is refused before its first git call.") {
		t.Errorf("the uncovered repository is not on the one screen:\n%s", def)
	}
}

// TestDoctorWarnsTokenNearExpiry is T10's O3: a typed record whose expires is
// inside the lead doctor already uses for secret_expires, or past it, is a
// warning. It is offline — the date is this machine's own record — so it needs
// no flag, and the token's date is the only thing doctor has to read to say it.
func TestDoctorWarnsTokenNearExpiry(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	pinDoctorNow(t, func() time.Time { return now })

	for _, tc := range []struct {
		name, expires string
		want          []string
	}{
		{"near", "2026-03-04", []string{"expires on 2026-03-04", "in 2 days"}},
		{"past", "2026-02-25", []string{"expired on 2026-02-25", "4 days ago"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBitbucketTokensRig(t,
				"workspace-a/repo-a",
				"bitbucket_tokens:\n  - {name: ci, type: repo, coverage: [workspace-a/repo-a], expires: "+tc.expires+"}\n",
				bitbucketTypedBundleDoc(t, "ci"))

			// No --check-bitbucket-token: the record is this machine's file.
			o, err := r.doctor(t)
			if err != nil {
				t.Fatalf("a warning must not fail doctor without --strict: %v", err)
			}
			cs := checksByID(o, "bitbucket-token-expiry")
			if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
				t.Fatalf("bitbucket-token-expiry = %+v, want one warning", cs)
			}
			for _, want := range append([]string{config.BitbucketTokenKey("ci")}, tc.want...) {
				if !strings.Contains(cs[0].Problem, want) {
					t.Errorf("the warning does not carry %q: %q", want, cs[0].Problem)
				}
			}
			if !strings.Contains(cs[0].Fix, "creds set "+config.BitbucketTokenKey("ci")) {
				t.Errorf("the fix does not name the command that replaces the token: %q", cs[0].Fix)
			}
			def := doctorDefaultOutput(t, o.Checks)
			if !strings.Contains(def, "! bitbucket-token-expiry  a stored Bitbucket token's recorded expiry is near or past.") {
				t.Errorf("the expiry is not on the one screen:\n%s", def)
			}
		})
	}

	// A date far enough out is not a finding: the warning is the lead, and an
	// installation that recorded a date is one that answered the question.
	t.Run("inside the lead", func(t *testing.T) {
		r := newBitbucketTokensRig(t,
			"workspace-a/repo-a",
			"bitbucket_tokens:\n  - {name: ci, type: repo, coverage: [workspace-a/repo-a], expires: 2027-01-31}\n",
			bitbucketTypedBundleDoc(t, "ci"))
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if cs := checksByID(o, "bitbucket-token-expiry"); len(cs) != 0 {
			t.Errorf("a date %s away is reported as near: %+v", "eleven months", cs)
		}
	})
}

// TestDoctorBrokeringBitbucketDirect: the repository's own side of the flip.
// On a repository no project_secrets entry admits, a job mounting
// bitbucket-token is the state the installation is in, and the line is
// information. On a repository the owner proxied — the flip list names the
// token since B1.13 part two — that same mount is a job applied before the
// flip.
func TestDoctorBrokeringBitbucketDirect(t *testing.T) {
	t.Run("not proxied", func(t *testing.T) {
		r := newBrokeringDirectRig(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "bitbucket-direct")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "info" {
			t.Fatalf("bitbucket-direct = %+v, want one informational line", cs)
		}
		if !strings.Contains(cs[0].Problem, "not proxied") || !strings.Contains(cs[0].Problem, config.BitbucketSecret) {
			t.Errorf("the line does not say what the repository holds: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Fix, "allow_data_to") || !strings.Contains(cs[0].Fix, "update in") {
			t.Errorf("the fix does not name the opt-in and the re-apply: %q", cs[0].Fix)
		}
	})

	t.Run("proxied and served, the job's mount given up", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.serveTheRepository(t)
		addLocalLines(t, r.doctorRig, brokeringProfileJobConfig())
		// The job the flip's own re-apply deploys: the same name, no mount.
		job := brokeringProfileJob()
		r.run.SetJobJSON(job, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+job+`",
		  "template":{"template":{"containers":[{"image":"fake/app","env":[
		    {"name":"FUGARO_REPOSITORY","value":"workspace-a/repo-a"}]}]}}}`)

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "bitbucket-direct")
		if len(cs) != 1 || !cs[0].OK {
			t.Fatalf("bitbucket-direct = %+v, want one ok check", cs)
		}
	})

	t.Run("the entry the mapping names, not the catalog's default", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.serveTheRepository(t)
		// The common migrated case: `fugaro update` moved the workflow onto a
		// catalog entry that is not the default, so the job it runs on carries
		// that entry. A check that read config.DefaultCatalogEntry whatever the
		// mapping says would read the other job, which mounts nothing.
		addLocalLines(t, r.doctorRig, brokeringProfileJobConfigFor("go"))
		r.jobMountingToken(t, brokeringProfileJobFor("go"))
		other := brokeringProfileJob()
		r.run.SetJobJSON(other, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+other+`",
		  "template":{"template":{"containers":[{"image":"fake/app","env":[
		    {"name":"FUGARO_REPOSITORY","value":"workspace-a/repo-a"}]}]}}}`)

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "bitbucket-direct")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("bitbucket-direct = %+v, want a warning about the entry's job", cs)
		}
		if !strings.Contains(cs[0].Problem, brokeringProfileJobFor("go")) {
			t.Errorf("the warning does not name the job the mapping's entry gives the workflow: %q", cs[0].Problem)
		}
	})

	t.Run("a named account's variant job", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.serveTheRepository(t)
		addLocalLines(t, r.doctorRig, brokeringProfileJobConfig())
		addClaudeAccounts(t, r.doctorRig, "claude_accounts:\n  workspace-a-team:\n    allow_data_to: [workspace-a/repo-a]\n")
		putProjectSecret(t, r.sm, "aurora", config.ClaudeAccountSecret("workspace-a-team"), []byte("account-token"))
		// A named account once ran the workflow as a job of its own
		// (the app_<account> name), the one left mounting the token. JX6 made that
		// job nothing the launcher derives, and JX7 took it out of the credentials
		// table too; J5d-b5 took the per-repository name out of this check, which
		// reads the profile jobs now, so a retired job's mount is not read: the
		// retirement is `fugaro update`'s alone.
		variant := testutil.JobNamed(mustSlug("bitbucket", "workspace-a/repo-a"), "app_workspace-a-team")
		r.jobMountingToken(t, variant)

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if cs := checksByID(o, "bitbucket-direct"); len(cs) != 1 || !cs[0].OK {
			t.Fatalf("bitbucket-direct = %+v, want one ok check: a per-repository job it no longer derives is not a job it reads", cs)
		}
	})

	t.Run("not a Bitbucket repository", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.withCredentialsService(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if cs := checksByID(o, "bitbucket-direct"); len(cs) != 0 {
			t.Errorf("a GitHub repository got %+v", cs)
		}
	})
}

// TestDoctorBrokeringSecretRotationAge: the operator's own record, and nothing
// else. With neither secret_rotation_days nor secret_expires recorded there is
// no age to measure against and doctor adds no Secret Manager call at all —
// which matters, since the version listing is one call per container. Both
// halves are warnings, never failures: an old credential still works.
func TestDoctorBrokeringSecretRotationAge(t *testing.T) {
	t.Run("nothing recorded", func(t *testing.T) {
		r := newBrokeringRig(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if cs := checksByID(o, "secret-rotation-age"); len(cs) != 0 {
			t.Errorf("an installation that recorded no rotation period got %+v", cs)
		}
		// Doctor lists versions for other reasons, so the call this check does
		// not make is measured against the same run with a period recorded:
		// exactly one more list, the container's own.
		with := newBrokeringRig(t)
		addLocalLines(t, with.doctorRig, "secret_rotation_days: 30\n")
		if _, err := with.doctor(t); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if extra := with.sm.VersionsListCalls() - r.sm.VersionsListCalls(); extra != 1 {
			t.Errorf("recording a rotation period added %d version list(s), want exactly the one the age is read from", extra)
		}
	})

	t.Run("inside the period", func(t *testing.T) {
		r := newBrokeringRig(t)
		addLocalLines(t, r.doctorRig, "secret_rotation_days: 30\n")
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || !cs[0].OK || cs[0].Severity != "info" {
			t.Fatalf("secret-rotation-age = %+v, want the one measurement of a period nothing is outside", cs)
		}
		if !strings.Contains(cs[0].Problem, "inside what the local config records") || !strings.Contains(cs[0].Problem, "30-day period") {
			t.Errorf("the measurement does not say what it measured: %q", cs[0].Problem)
		}
		// And it is a measurement: the default view neither prints it nor counts
		// it, which is what keeps the ok line the whole answer on an
		// installation whose credentials are inside the period the operator set.
		if out := doctorDefaultOutput(t, cs); out != "fugaro doctor: ok — everything checked is ok\n" {
			t.Errorf("a period nothing is outside is not one clean line:\n%s", out)
		}
	})

	t.Run("overdue", func(t *testing.T) {
		r := newBrokeringRig(t)
		addLocalLines(t, r.doctorRig, "secret_rotation_days: 30\n")
		// The fake gives every version the container's own creation time, so
		// the age is measured by moving the clock rather than the version.
		pinDoctorNow(t, func() time.Time { return time.Now().Add(100 * 24 * time.Hour) })

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("secret-rotation-age = %+v, want one warning", cs)
		}
		if !strings.Contains(cs[0].Problem, config.BitbucketSecret) || !strings.Contains(cs[0].Problem, "30-day rotation period") {
			t.Errorf("the warning does not name the secret and the period: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Problem, "old") || !strings.Contains(cs[0].Fix, "creds set") {
			t.Errorf("the warning does not give the age and the way to rotate: %+v", cs[0])
		}
	})

	t.Run("near expiry", func(t *testing.T) {
		r := newBrokeringRig(t)
		addLocalLines(t, r.doctorRig, "secret_expires:\n  "+config.BitbucketSecret+": \"2026-11-05\"\n")
		pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("secret-rotation-age = %+v, want one warning", cs)
		}
		if !strings.Contains(cs[0].Problem, "expires on 2026-11-05") || !strings.Contains(cs[0].Problem, "in 5 days") {
			t.Errorf("the warning does not say when it expires: %q", cs[0].Problem)
		}
	})

	t.Run("a name nothing carries", func(t *testing.T) {
		r := newBrokeringRig(t)
		addLocalLines(t, r.doctorRig, "secret_expires:\n  bitbucket-toke: \"2026-11-05\"\n")
		pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("secret-rotation-age = %+v, want one warning for the name that matched nothing", cs)
		}
		if !strings.Contains(cs[0].Problem, "bitbucket-toke") || !strings.Contains(cs[0].Problem, "no secret container this run could list carries that name") {
			t.Errorf("the warning does not name the typo and say what was searched: %q", cs[0].Problem)
		}
	})

	t.Run("a repository's own container", func(t *testing.T) {
		// The token stored where a Bitbucket repository's belongs by default:
		// its own container, which the project-wide listing does not carry.
		r := newBrokeringCheckout(t, true)
		slug := mustSlug("bitbucket", "workspace-a/repo-a")
		addLocalLines(t, r.doctorRig, "repos:\n  workspace-a/repo-a: { provider: bitbucket, workflows: [app] }\n"+
			"secret_expires:\n  "+config.BitbucketSecret+": \"2026-11-05\"\n")
		r.sm.Seed(gcp.SecretID(slug, config.BitbucketSecret), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: repoLabel(t, slug), gcp.LabelSecret: config.BitbucketSecret}, []byte("repo-value"))
		pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		var measured, unmatched bool
		for _, c := range checksByID(o, "secret-rotation-age") {
			if strings.Contains(c.Problem, "expires on 2026-11-05") {
				measured = true
			}
			if strings.Contains(c.Problem, "no secret container this run could list carries that name") {
				unmatched = true
			}
		}
		if !measured {
			t.Errorf("a date recorded for the repository's own container is not measured: %+v", checksByID(o, "secret-rotation-age"))
		}
		if unmatched {
			t.Errorf("a date recorded for a container that is there is reported as matching nothing: %+v", checksByID(o, "secret-rotation-age"))
		}
	})

	t.Run("expired", func(t *testing.T) {
		r := newBrokeringRig(t)
		addLocalLines(t, r.doctorRig, "secret_expires:\n  "+config.BitbucketSecret+": \"2026-10-01\"\n")
		pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("secret-rotation-age = %+v, want one warning", cs)
		}
		if !strings.Contains(cs[0].Problem, "expired on 2026-10-01") || !strings.Contains(cs[0].Problem, "29 days ago") {
			t.Errorf("the warning does not say how long ago it expired: %q", cs[0].Problem)
		}
	})

	// The name lives in another repository's own container: the operator
	// recorded a date for it, this checkout's listing does not reach it, and
	// doctor looks in every container the installation has before calling the
	// name a typo. The false warning this pins is the one that told an
	// operator their correct date matched nothing.
	t.Run("a name another repository's container carries", func(t *testing.T) {
		r := newBrokeringRig(t)
		slug := mustSlug("bitbucket", "workspace-b/repo-b")
		r.sm.Seed(gcp.SecretID(slug, "deploy-key"), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: repoLabel(t, slug), gcp.LabelSecret: "deploy-key"}, []byte("repo-value"))
		addLocalLines(t, r.doctorRig, "secret_expires:\n  deploy-key: \"2026-11-05\"\n")
		pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || !cs[0].OK || cs[0].Severity != "info" {
			t.Fatalf("secret-rotation-age = %+v, want the one measurement: a container of the installation carries the name", cs)
		}
	})

	// And the same name when that listing is refused: doctor may not report a
	// name it could not look for as a name nothing carries. The read that fails
	// is the installation-wide one (its own filter), so the two listings the
	// check measures still answer.
	t.Run("the other containers could not be listed", func(t *testing.T) {
		r := newBrokeringRig(t)
		slug := mustSlug("bitbucket", "workspace-b/repo-b")
		r.sm.Seed(gcp.SecretID(slug, "deploy-key"), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: repoLabel(t, slug), gcp.LabelSecret: "deploy-key"}, []byte("repo-value"))
		addLocalLines(t, r.doctorRig, "secret_expires:\n  deploy-key: \"2026-11-05\"\n")
		r.sm.FailListWithFilter = "labels." + gcp.LabelManaged + "=" + gcp.ManagedValue

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("secret-rotation-age = %+v, want one warning", cs)
		}
		if strings.Contains(cs[0].Problem, "no secret container this run could list carries that name") {
			t.Errorf("the names the refused read would have placed are reported as names nothing carries: %q", cs[0].Problem)
		}
		if !strings.Contains(cs[0].Problem, "could not be listed") || !strings.Contains(cs[0].Problem, "deploy-key") {
			t.Errorf("the warning does not say which names could not be looked for: %q", cs[0].Problem)
		}
	})

	// A version listing that fails is not a container with nothing to date:
	// the two are separate arms since the review, and this is the one a read
	// failure takes. The read is the age's own, made last, so the container
	// listing before it still answers.
	t.Run("the versions could not be read", func(t *testing.T) {
		r := newBrokeringRig(t)
		addLocalLines(t, r.doctorRig, "secret_rotation_days: 30\n")
		if _, err := r.doctor(t); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		// The age's own read is the last version list of a run with a period
		// recorded, and the same installation makes the same calls twice: the
		// second run's Nth call is the one to fail, with the ones before it
		// answering the container listings the check also makes. The stored
		// check's bundle read comes after the age's, so the last three fail.
		first := r.sm.VersionsListCalls()
		if first == 0 {
			t.Fatal("the rig made no version list at all")
		}
		r.sm.FailVersionsAfter = 2*first - 3

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		cs := checksByID(o, "secret-rotation-age")
		if len(cs) == 0 || cs[0].OK || cs[0].Severity != "warning" {
			t.Fatalf("secret-rotation-age = %+v, want a warning", cs)
		}
		if !strings.Contains(cs[0].Problem, "could not be read") {
			t.Errorf("a failed read is not reported as one: %q", cs[0].Problem)
		}
		if strings.Contains(cs[0].Problem, "holds an enabled version whose creation time could not be read") {
			t.Errorf("a failed listing is reported as a container with nothing to date: %q", cs[0].Problem)
		}
	})
}

// TestDoctorBrokeringStatesOnTheOneScreen is item 1's classification read from
// the checks' own emitters rather than from a fixture: every state of the six
// secrets-brokering IDs is driven through the rig and then through the three
// views. What each state is worth is decided by what the check emits — a
// warning is an item of the default view, printed with the command that fixes
// it; a measurement is printed by --all and counted by nothing; an information
// line is counted in the pointer the default view ends with, and the owner's
// ruling of 2026-11-01 kept one of them in the two views at once, below.
func TestDoctorBrokeringStatesOnTheOneScreen(t *testing.T) {
	wants := func(t *testing.T, got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("the screen does not carry %q:\n%s", w, got)
			}
		}
	}
	// counted is the pointer the default view ends with, per kind: the counts
	// themselves are shared with the other checks a whole rig emits, so what
	// this pins is that the state is counted rather than dropped — the screen's
	// last line is the pointer for its kind, and a state the view neither prints
	// nor counts would leave no line at all.
	counted := func(t *testing.T, def, flag string) {
		t.Helper()
		if !strings.Contains(def, "; "+flag+"\n") {
			t.Errorf("the summary does not count %s:\n%s", flag, def)
		}
	}

	// The default view prints one sentence per state, and the sentence is the
	// check's own: the ID is one and its states are six, so a sentence keyed by
	// the ID alone could only be their union — "not deployed, does not admit a
	// job account, or has nothing in its bundle" — which a reader had to guess
	// their way through, under the very command one of those states does not
	// run. Each of the three states a reader meets most often is pinned below,
	// sentence and fix together, and each sentence says what that state is.

	t.Run("the credentials service is missing", func(t *testing.T) {
		r := newBrokeringRig(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		def := doctorDefaultOutput(t, o.Checks)
		wants(t, def, "! credentials-service-deployed  the credentials service is not deployed in this project.",
			"run `fugaro doctor --explain credentials-service-deployed`")
	})

	// The bundle states share the one sentence: what the reader has to know is
	// that the service has nothing to serve, and which of the two it is (no
	// version, or one Secret Manager will not serve) is the fix line's to say.
	t.Run("the credentials service is deployed and its bundle holds no version", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		r.putEmptyBundle(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		def := doctorDefaultOutput(t, o.Checks)
		wants(t, def, "! credentials-service-deployed  the credentials service has nothing in its bundle to serve a run.",
			"run `fugaro doctor --explain credentials-service-deployed`")
	})

	t.Run("the credentials service is deployed and its callers are granted", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.svcs.AddService(infra.CredentialsServiceName)
		r.svcs.SetServicePolicy(infra.CredentialsServiceName,
			gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
		// A version in the bundle: the rig's container is empty, and an
		// installation whose service has nothing to serve out of is a warning
		// of its own (brokeringServiceStates), not the serving state this case
		// is about.
		r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		if def := doctorDefaultOutput(t, o.Checks); strings.Contains(def, "credentials-service-deployed") {
			t.Errorf("a check that passed is an item of the default view:\n%s", def)
		}
	})

	// The flag's own answer: the bundle holds the token, and Bitbucket accepts
	// it. Both are measurements, so neither is an item and neither is counted —
	// what a reader who passed the flag wants is the bundle's own line under
	// --all, and that is where it is.
	t.Run("the bundle holds a token Bitbucket accepts", func(t *testing.T) {
		r := newBrokeringRig(t)
		useTokenCheck(t, tokenAccepted(config.BitbucketSecret))

		o, err := r.doctor(t, "--check-bitbucket-token")
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		def := doctorDefaultOutput(t, o.Checks)
		if strings.Contains(def, "bundle-bitbucket-token") || strings.Contains(def, "bitbucket-token-valid") {
			t.Errorf("a measurement is printed on the default screen:\n%s", def)
		}
		wants(t, doctorAllOutput(t, o.Checks),
			"info bundle-bitbucket-token: the credentials service's bundle", "holds a "+config.BitbucketSecret+" credential")
	})

	t.Run("the bundle holds no token and a repository is proxied", func(t *testing.T) {
		r := newBrokeringRig(t)
		useTokenCheck(t)
		o, err := r.doctor(t, "--check-bitbucket-token")
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		def := doctorDefaultOutput(t, o.Checks)
		wants(t, def,
			"! bundle-bitbucket-token  the credentials service's bundle holds no Bitbucket token, or could not be read.",
			"run `fugaro doctor --explain bundle-bitbucket-token`")
	})

	t.Run("Bitbucket refuses the token", func(t *testing.T) {
		r := newBrokeringRig(t)
		useTokenCheck(t, tokenRefusedBy(config.BitbucketSecret, "Bitbucket refused the token"))

		o, err := r.doctor(t, "--check-bitbucket-token")
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		def := doctorDefaultOutput(t, o.Checks)
		wants(t, def,
			"! bitbucket-token-valid  Bitbucket refuses the bundle's Bitbucket token, or could not be asked about it.",
			"run `fugaro doctor --explain bitbucket-token-valid`")
	})

	// The service not answering is information doctor must not lose, and the
	// service's own sentence is what it says.
	t.Run("the service does not answer", func(t *testing.T) {
		r := newBrokeringRig(t)
		useTokenCheckRefusal(t, http.StatusServiceUnavailable, "the credentials service is stopped by the operator's kill switch")

		o, err := r.doctor(t, "--check-bitbucket-token")
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "bundle-bitbucket-token")
		if len(cs) != 1 || !strings.Contains(cs[0].Problem, "kill switch") {
			t.Fatalf("bundle-bitbucket-token = %+v, want the service's own sentence", cs)
		}
	})

	// A repository nobody proxied is holding its token by design — before the
	// flip and after it — so its line is information, counted and not an item.
	t.Run("the repository holds its own token", func(t *testing.T) {
		r := newBrokeringDirectRig(t)
		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("doctor: %v", err)
		}
		cs := checksByID(o, "bitbucket-direct")
		if len(cs) != 1 || cs[0].Class != doctorClassAudit {
			t.Fatalf("bitbucket-direct = %+v, want the counted audit state", cs)
		}
		def := doctorDefaultOutput(t, o.Checks)
		if strings.Contains(def, "bitbucket-direct") {
			t.Errorf("an audit line is printed on the default screen:\n%s", def)
		}
		counted(t, def, "1 finding in --all")
	})

	t.Run("a job still mounts the token after the flip", func(t *testing.T) {
		r := newBrokeringRig(t)
		r.serveTheRepository(t)
		job := r.jobMountingBitbucketToken(t)

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		def := doctorDefaultOutput(t, o.Checks)
		wants(t, def,
			"! bitbucket-direct  a job of a proxied Bitbucket repository still mounts its own token, or that could not be read.",
			"run `fugaro doctor --explain bitbucket-direct`")
		if strings.Contains(def, "update --repo workspace-a/repo-a") {
			t.Errorf("the fix passes the repository as --repo's argument, which takes a checkout's PATH:\n%s", def)
		}
		if !strings.Contains(doctorAllOutput(t, o.Checks), job) {
			t.Errorf("--all does not name the job that still mounts the token")
		}
	})
}

// TestDoctorBrokeringCleanInstallationIsOneLine: the same rule the owner's one
// line is about, on the checks this task adds. An installation that opted in,
// whose service is deployed and granted, whose bundle holds a token Bitbucket
// accepts, whose credentials are inside the period the operator recorded and
// whose agent holds no key of its own prints one line: every one of the six is
// a check that passed or a measurement doctor made, and neither is an item or a
// count.
func TestDoctorBrokeringCleanInstallationIsOneLine(t *testing.T) {
	r := newBrokeringRig(t)
	r.serveTheRepository(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.svcs.SetServicePolicy(infra.CredentialsServiceName,
		gcpfake.Binding{Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
	r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
	useTokenCheck(t, tokenAccepted(config.BitbucketSecret))
	addLocalLines(t, r.doctorRig, "secret_rotation_days: 30\n"+brokeringProfileJobConfig())
	// The repository's profile job, deployed without the mount: the state the
	// flip leaves, and what bitbucket-direct has to read as ok.
	job := brokeringProfileJob()
	r.run.SetJobJSON(job, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+job+`",
	  "template":{"template":{"containers":[{"image":"fake/app","env":[
	    {"name":"FUGARO_REPOSITORY","value":"workspace-a/repo-a"}]}]}}}`)

	o, err := r.doctor(t, "--check-bitbucket-token")
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	var mine []doctorCheck
	for _, c := range o.Checks {
		switch c.ID {
		case "credentials-service-deployed", "secret-rotation-age", "bundle-bitbucket-token",
			"bitbucket-token-valid", "bitbucket-direct":
			mine = append(mine, c)
		}
	}
	if len(mine) < 5 {
		t.Fatalf("the rig did not emit the brokering checks: %+v", o.Checks)
	}
	if got := doctorDefaultOutput(t, mine); got != "fugaro doctor: ok — everything checked is ok\n" {
		t.Errorf("a clean installation's brokering checks are not one line:\n%s", got)
	}
}

// TestDoctorBrokeringStrictFailsTheWarnings: which of this group's states
// --strict turns red. A check's severity is the whole of the answer — checksFail
// reads nothing else — so the assertion is on the check the state's own emitter
// produced rather than on the command's error: this rig is a real installation,
// and its checkout has no plugin pin and no base image recorded, so warnings
// beside this group's fail every run of it under --strict. `err != nil` would
// hold in every case here and pin nothing about the state under test; the
// group's own checks are what this reads.
func TestDoctorBrokeringStrictFailsTheWarnings(t *testing.T) {
	// A date another repository's container carries is the state the review
	// fixed: the check must find the name and report the measurement, not warn
	// about a name the installation does carry.
	seedOtherReposContainer := func(t *testing.T, r *brokeringRig, name string) {
		t.Helper()
		slug := mustSlug("bitbucket", "workspace-b/repo-b")
		r.sm.Seed(gcp.SecretID(slug, name), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: repoLabel(t, slug), gcp.LabelSecret: name}, []byte("repo-value"))
	}
	for _, tc := range []struct {
		name string
		// id is the check the state is about. red is what --strict must answer
		// for it: a warning fails doctor, an information line and a measurement
		// never do.
		id  string
		red bool
		// direct builds the installation and checkout that hold their own token
		// instead of proxying it; every other case starts from the opted-in
		// proxied rig.
		direct bool
		flag   bool
		setup  func(t *testing.T, r *brokeringRig)
	}{
		{name: "the credentials service is missing", id: "credentials-service-deployed", red: true,
			setup: func(*testing.T, *brokeringRig) {}},
		{name: "the credentials service is deployed and its callers are granted", id: "credentials-service-deployed",
			setup: func(t *testing.T, r *brokeringRig) {
				r.svcs.AddService(infra.CredentialsServiceName)
				r.svcs.SetServicePolicy(infra.CredentialsServiceName, gcpfake.Binding{
					Role: "roles/run.invoker", Members: []string{brokeringProfileJobAccount()}})
				// The bundle holds a version: a deployed service with nothing
				// to serve out of is a warning of its own (the row in
				// brokeringServiceStates), and this case is the serving state.
				r.putBundle(t, brokeringBundleDoc(t, credsValue(t, "token")))
			}},
		{name: "the bundle holds no token and a repository is proxied", id: "bundle-bitbucket-token", red: true, flag: true,
			setup: func(t *testing.T, r *brokeringRig) {
				useTokenCheck(t)
			}},
		{name: "the bundle holds a token Bitbucket accepts", id: "bundle-bitbucket-token", flag: true,
			setup: func(t *testing.T, r *brokeringRig) {
				useTokenCheck(t, tokenAccepted(config.BitbucketSecret))
			}},
		{name: "Bitbucket refuses the token", id: "bitbucket-token-valid", red: true, flag: true,
			setup: func(t *testing.T, r *brokeringRig) {
				useTokenCheck(t, tokenRefusedBy(config.BitbucketSecret, "Bitbucket refused the token"))
			}},
		{name: "the service does not answer", id: "bundle-bitbucket-token", red: true, flag: true,
			setup: func(t *testing.T, r *brokeringRig) {
				useTokenCheckRefusal(t, http.StatusServiceUnavailable, "the credentials service is stopped")
			}},
		{name: "the repository holds its own token", id: "bitbucket-direct", direct: true,
			setup: func(*testing.T, *brokeringRig) {}},
		{name: "a job still mounts the token after the flip", id: "bitbucket-direct", red: true,
			setup: func(t *testing.T, r *brokeringRig) {
				r.serveTheRepository(t)
				r.jobMountingBitbucketToken(t)
			}},
		{name: "a container older than the period", id: "secret-rotation-age", red: true,
			setup: func(t *testing.T, r *brokeringRig) {
				addLocalLines(t, r.doctorRig, "secret_rotation_days: 30\n")
				pinDoctorNow(t, func() time.Time { return time.Now().Add(100 * 24 * time.Hour) })
			}},
		{name: "every credential inside its period", id: "secret-rotation-age",
			setup: func(t *testing.T, r *brokeringRig) {
				addLocalLines(t, r.doctorRig, "secret_rotation_days: 30\n")
			}},
		{name: "a date recorded for a name nothing carries", id: "secret-rotation-age", red: true,
			setup: func(t *testing.T, r *brokeringRig) {
				addLocalLines(t, r.doctorRig, "secret_expires:\n  bitbucket-toke: \"2026-11-05\"\n")
				pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })
			}},
		{name: "a date another repository's container carries", id: "secret-rotation-age",
			setup: func(t *testing.T, r *brokeringRig) {
				seedOtherReposContainer(t, r, "deploy-key")
				addLocalLines(t, r.doctorRig, "secret_expires:\n  deploy-key: \"2026-11-05\"\n")
				pinDoctorNow(t, func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) })
			}},
		{name: "the installation's other containers could not be listed", id: "secret-rotation-age", red: true,
			setup: func(t *testing.T, r *brokeringRig) {
				seedOtherReposContainer(t, r, "deploy-key")
				addLocalLines(t, r.doctorRig, "secret_expires:\n  deploy-key: \"2026-11-05\"\n")
				r.sm.FailListWithFilter = "labels." + gcp.LabelManaged + "=" + gcp.ManagedValue
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBrokeringRig(t)
			if tc.direct {
				r = newBrokeringDirectRig(t)
			}
			tc.setup(t, r)
			var args []string
			if tc.flag {
				args = append(args, "--check-bitbucket-token")
			}

			o, err := r.doctor(t, args...)
			if err != nil {
				t.Fatalf("a warning must not fail doctor without --strict: %v", err)
			}
			cs := checksByID(o, tc.id)
			if len(cs) == 0 {
				t.Fatalf("%s emitted no %s check: %+v", tc.name, tc.id, o.Checks)
			}
			if checksFail(cs, false) {
				t.Errorf("%s fails doctor without --strict: %+v", tc.id, cs)
			}
			if got := checksFail(cs, true); got != tc.red {
				t.Errorf("--strict on %s = %v, want %v: %+v", tc.id, got, tc.red, cs)
			}
		})
	}
}

// TestDoctorBitbucketTokenNeverPrinted is the rule the whole flag is built
// around: the service answers a verdict and never a value, and no output of
// the check carries the bundle's token. The check is run in the states that
// print most: the token accepted, refused, the route refusing, and the flag
// not passed.
func TestDoctorBitbucketTokenNeverPrinted(t *testing.T) {
	token := credsValue(t, "token")
	model := credsValue(t, "model")
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T)
		flag  bool
	}{
		{name: "accepted", flag: true, setup: func(t *testing.T) { useTokenCheck(t, tokenAccepted(config.BitbucketSecret)) }},
		{name: "refused", flag: true, setup: func(t *testing.T) {
			useTokenCheck(t, tokenRefusedBy(config.BitbucketSecret, "Bitbucket refused the token"))
		}},
		{name: "the route refuses", flag: true, setup: func(t *testing.T) {
			useTokenCheckRefusal(t, http.StatusServiceUnavailable, "the credentials service is stopped")
		}},
		{name: "without the flag", setup: func(t *testing.T) { useTokenCheck(t, tokenAccepted(config.BitbucketSecret)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBrokeringRig(t)
			r.putBundle(t, brokeringBundleDoc(t, token))
			tc.setup(t)

			args := []string{"doctor", "--json"}
			plainArgs := []string{"doctor"}
			if tc.flag {
				args = append(args, "--check-bitbucket-token")
				plainArgs = append(plainArgs, "--check-bitbucket-token")
			}
			out, errOut, _ := execute(t, args...)
			plain, plainErr, _ := execute(t, plainArgs...)
			for what, got := range map[string]string{
				"the json output":    out,
				"the json error":     errOut,
				"the printed output": plain,
				"the printed error":  plainErr,
			} {
				for _, value := range []string{token, model} {
					if strings.Contains(got, value) {
						t.Errorf("%s carries a credential's value:\n%s", what, got)
					}
				}
			}
		})
	}
}

// TestDoctorCheckBitbucketTokenRefusedInAgentSession: the flag reads a value
// with the operator's own credentials, so it is refused under a coding agent's
// marker before anything is read — the same refusal `creds ls` carries, and
// for the same reason.
func TestDoctorCheckBitbucketTokenRefusedInAgentSession(t *testing.T) {
	for _, marker := range agentMarkers {
		t.Run(marker, func(t *testing.T) {
			newBrokeringRig(t)
			svc := useTokenCheck(t, tokenAccepted(config.BitbucketSecret))
			t.Setenv(marker, "1")

			_, _, err := execute(t, "doctor", "--check-bitbucket-token", "--json")
			if err == nil || !strings.Contains(err.Error(), "refused in a coding agent's session") || ExitCode(err) != ExitUserError {
				t.Fatalf("doctor --check-bitbucket-token under %s: %v", marker, err)
			}
			if svc.calls() != 0 {
				t.Error("the service was asked before the refusal")
			}
		})
	}
}

// intakeMember is the secrets intake's own account as a project IAM policy
// spells it, in the installation project every rig uses: the account
// modules/installation/intake.tf creates and every DS2.2 grant names.
func intakeMember() string {
	return "serviceAccount:" + tf.IntakeAccountID + "@" + initProject + ".iam.gserviceaccount.com"
}

// intakeWriteRole is the dynamic class's write role as a policy names it: a
// project-level custom role's name is the role's id under the project's.
func intakeWriteRole() string {
	return "projects/" + initProject + "/roles/" + tf.IntakeSecretsRole
}

// intakeFence is the condition every write grant of the intake is bound under
// (DS2.2): the one condition the class's writes and the service's prefix
// accessor share.
func intakeFence() *gcpfake.IAMCondition {
	return &gcpfake.IAMCondition{
		Title:      gcp.DynamicSecretNamesConditionTitle,
		Expression: gcp.DynamicSecretNamesCondition(),
	}
}

// useIntakeIAM points the rig's config at an IAM fake holding the dynamic
// class's write role as modules/installation/intake.tf defines it. The check
// asks the IAM API what a custom role carries, so a rig without one would
// report the intake's own role as one nobody read rather than answer the
// question the test is about.
func useIntakeIAM(t *testing.T, r *brokeringRig) {
	t.Helper()
	iam := gcpfake.NewIAM(t)
	cfg := strings.Replace(r.cfg, "endpoints: { ", "endpoints: { iam: "+iam.URL+"/, ", 1)
	if cfg == r.cfg {
		t.Fatal("the rig's config carries no endpoints block to point at the IAM fake")
	}
	if err := os.WriteFile(r.cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg = cfg
	role := "projects/" + initProject + "/roles/" + tf.IntakeSecretsRole
	iam.AddRole(initProject, tf.IntakeSecretsRole, "Fugaro secrets intake (the conditioned writes)", false)
	iam.SetRolePermissions(role, "secretmanager.secrets.create", "secretmanager.secrets.delete", "secretmanager.versions.add")
	// Both roles the class defines, as modules/installation/intake.tf does: a
	// role the fake does not know is one the check reports as unread, and a
	// lister that cannot be read is a second line about a state the case is not
	// about.
	lister := "projects/" + initProject + "/roles/" + tf.SecretListerRole
	iam.AddRole(initProject, tf.SecretListerRole, "Fugaro secret lister (the names, never a value)", false)
	iam.SetRolePermissions(lister, "secretmanager.secrets.list")
}

// setIntakePolicy writes the rig's project policy with bindings beside the
// operator's own roles/owner, which every other check of the rig reads.
func setIntakePolicy(t *testing.T, r *brokeringRig, bindings ...gcpfake.Binding) {
	t.Helper()
	all := append([]gcpfake.Binding{
		{Role: "roles/owner", Members: []string{"user:owner@example.com"}},
	}, bindings...)
	r.crm.SetPolicy(initProject, all...)
}

// TestDoctorIntakeHasNoAccessor is DS4.2's red step and its subject. The
// intake is the one account that creates, adds a version to and deletes the
// dynamic containers, and DS2.2 gives it no way to read one: its grants are the
// two roles of the class, under the name fence. A project policy that gives the
// account a role carrying secretmanager.versions.access — a Secret Manager
// role, or a basic one, which reads through the project's own grant — or binds
// its write role without the fence, or names the account without ever giving it
// the write role, is a finding an operator has to act on; an installation where
// the account is deployed and fenced, and one where no grant names it at all,
// are measurements.
func TestDoctorIntakeHasNoAccessor(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bindings []gcpfake.Binding
		finding  string
		absent   string
	}{
		{
			name: "the account holds an accessor",
			bindings: []gcpfake.Binding{
				{Role: intakeWriteRole(), Members: []string{intakeMember()}, Condition: intakeFence()},
				{Role: "roles/secretmanager.secretAccessor", Members: []string{intakeMember()}},
			},
			finding: "secretmanager.secretAccessor",
		},
		{
			name: "the write grant is bound without the fence",
			bindings: []gcpfake.Binding{
				{Role: intakeWriteRole(), Members: []string{intakeMember()}},
			},
			finding: "name-prefix condition",
		},
		{
			// A basic role reads values through the project's own grant, and
			// the same run's reader sweep names its holders: a measurement that
			// called this account reader-free would contradict it.
			name: "the account holds a basic role",
			bindings: []gcpfake.Binding{
				{Role: intakeWriteRole(), Members: []string{intakeMember()}, Condition: intakeFence()},
				{Role: "roles/owner", Members: []string{intakeMember()}},
			},
			finding: "roles/owner",
		},
		{
			// Half an installation: the account is there, the grant that makes
			// it the class's writer is not. Nothing of the class works, and the
			// fence the measurement would otherwise report is not bound at all.
			name: "no binding gives it the write role",
			bindings: []gcpfake.Binding{
				{Role: "projects/" + initProject + "/roles/" + tf.SecretListerRole, Members: []string{intakeMember()}},
			},
			finding: intakeWriteRole(),
		},
		{
			name: "deployed under the fence",
			bindings: []gcpfake.Binding{
				{Role: intakeWriteRole(), Members: []string{intakeMember()}, Condition: intakeFence()},
			},
			absent: "holds no role that reads a secret's value",
		},
		{name: "no grant names the account", absent: "no secrets intake is deployed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newBrokeringRig(t)
			useIntakeIAM(t, r)
			setIntakePolicy(t, r, tc.bindings...)
			o, _ := r.doctor(t)
			found := checksByID(o, "secrets-intake")
			if len(found) != 1 {
				t.Fatalf("doctor emitted %d secrets-intake checks, want exactly one:\n%+v", len(found), found)
			}
			c := found[0]
			if tc.finding != "" {
				if c.OK || c.Severity != "warning" {
					t.Fatalf("secrets-intake = ok=%v severity=%q, want a warning: %+v", c.OK, c.Severity, c)
				}
				if !strings.Contains(c.Problem, tc.finding) {
					t.Errorf("the warning does not name %q: %s", tc.finding, c.Problem)
				}
				if !strings.Contains(c.Fix, "remove-iam-policy-binding") && !strings.Contains(c.Fix, selfCommand()+" update") {
					t.Errorf("the warning's fix names no action: %s", c.Fix)
				}
				return
			}
			if !c.OK || c.Severity != "info" {
				t.Fatalf("secrets-intake = ok=%v severity=%q, want a measurement: %+v", c.OK, c.Severity, c)
			}
			if !strings.Contains(c.Problem, tc.absent) {
				t.Errorf("the measurement does not say %q: %s", tc.absent, c.Problem)
			}
		})
	}
}

// TestDoctorFlagsUnparseableSecretName: a container of the installation's
// project whose name carries the fugaro_u_/fugaro_p_ prefix the intake's write
// fence admits and no grammar admits is one the intake may version and delete
// and no reader can ever resolve (R1, R12). Doctor names it, and leaves a
// container whose name the grammar admits alone.
func TestDoctorFlagsUnparseableSecretName(t *testing.T) {
	r := newBrokeringRig(t)
	good := secretname.UserPrefix + "123_account-token"
	digitless := secretname.UserPrefix + "abc_account-token"
	uppercase := secretname.ProjectPrefix + "Account_Token"
	for _, id := range []string{good, digitless, uppercase} {
		r.sm.Seed(id, map[string]string{gcp.LabelManaged: gcp.ManagedValue}, nil)
	}
	o, _ := r.doctor(t)
	found := checksByID(o, "dynamic-secret-name")
	if len(found) != 2 {
		t.Fatalf("doctor emitted %d dynamic-secret-name checks, want one per unreadable name:\n%+v", len(found), found)
	}
	var problems string
	for _, c := range found {
		if c.OK || c.Severity != "warning" {
			t.Errorf("dynamic-secret-name = ok=%v severity=%q, want a warning: %+v", c.OK, c.Severity, c)
		}
		if !strings.Contains(c.Fix, "grammar") {
			t.Errorf("the warning's fix does not say what a name has to be: %s", c.Fix)
		}
		problems += c.Problem + "\n"
	}
	for _, want := range []string{digitless, uppercase} {
		if !strings.Contains(problems, want) {
			t.Errorf("no line names the unreadable name %s:\n%s", want, problems)
		}
	}
	if strings.Contains(problems, good) {
		t.Errorf("a name the grammar admits was flagged:\n%s", problems)
	}
}

// TestDoctorNamesLegacyOpenPools: the migration that gave pools an owner left
// every pool that predated owners marked legacy_open, which is a pool served to
// whoever asks (D1942). Doctor names those pools and asks an admin to give each
// an owner, and says nothing about a pool that has one.
func TestDoctorNamesLegacyOpenPools(t *testing.T) {
	r := newBrokeringRig(t)
	node, err := json.Marshal(doctorPolicy(func(p *projectpolicy.Policy) {
		p.CraftPools = []config.Pool{
			{Name: "reviewers", Members: []string{config.CredentialVertex}, LegacyOpen: true},
			{Name: "auditors", Members: []string{config.CredentialVertex}, Owner: "owner@example.com"},
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	r.publishPolicyNode(t, string(node))

	o, _ := r.doctor(t)
	found := checksByID(o, "pools-legacy-open")
	if len(found) != 1 {
		t.Fatalf("doctor emitted %d pools-legacy-open checks, want exactly one:\n%+v", len(found), found)
	}
	c := found[0]
	if c.OK || c.Severity != "warning" {
		t.Fatalf("pools-legacy-open = ok=%v severity=%q, want a warning: %+v", c.OK, c.Severity, c)
	}
	if !strings.Contains(c.Problem, "reviewers") {
		t.Errorf("the warning does not name the legacy-open pool: %s", c.Problem)
	}
	if strings.Contains(c.Problem, "auditors") {
		t.Errorf("the warning names a pool that has an owner: %s", c.Problem)
	}
	if !strings.Contains(c.Fix, "owner") {
		t.Errorf("the fix does not ask for an owner: %s", c.Fix)
	}
}

// TestDoctorBrokeringChecksTheMarkedDefaultsJob: update drops a key naming the
// default entry, so the default's job is checked though no key names it.
func TestDoctorBrokeringChecksTheMarkedDefaultsJob(t *testing.T) {
	r := newBrokeringRig(t)
	r.serveTheRepository(t)
	addLocalLines(t, r.doctorRig, "job_shapes: { standard: { provider: bitbucket, cpu: 1, memory: 512Mi, timeout_class: 6h } }\n")
	r.jobMountingToken(t, brokeringProfileJob())

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	cs := checksByID(o, "bitbucket-direct")
	if len(cs) != 1 || cs[0].OK || !strings.Contains(cs[0].Problem, brokeringProfileJob()) {
		t.Fatalf("bitbucket-direct = %+v, want a warning naming the default entry's job", cs)
	}
}

// An outage ends the job reads at the first one it refuses, and doctor names
// what it did not check beside what it found.
func TestDoctorBrokeringStopsReadingJobsInAnOutage(t *testing.T) {
	job := brokeringProfileJobFor
	for name, c := range map[string]struct {
		fail            map[string]int
		says, saysNever []string
	}{
		"the first read": {map[string]int{job("a"): 503},
			[]string{job("a"), job("b"), job("c"), "could not be checked"}, []string{"the job was applied before"}},
		"after a finding": {map[string]int{job("b"): 503},
			[]string{job("a") + " still mounts", "; not checked: " + job("b"), job("c")}, nil},
		"one job refused": {map[string]int{job("b"): 403},
			[]string{job("a") + ", " + job("c") + " still mounts", "; not checked: " + job("b")}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := newBrokeringRig(t)
			r.serveTheRepository(t)
			addLocalLines(t, r.doctorRig, "job_shapes: { standard: { provider: bitbucket, cpu: 1, memory: 512Mi, timeout_class: 6h } }\n"+
				"workflow_images: { bitbucket/workspace-a/repo-a/api: a, bitbucket/workspace-a/repo-a/app: b, bitbucket/workspace-a/repo-a/web: c }\n")
			for _, entry := range []string{"a", "b", "c"} {
				r.jobMountingToken(t, job(entry))
			}
			r.run.FailGetOf = c.fail
			o, err := r.doctor(t)
			if err != nil {
				t.Fatalf("doctor: %v", err)
			}
			cs := checksByID(o, "bitbucket-direct")
			if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
				t.Fatalf("bitbucket-direct = %+v, want one warning", cs)
			}
			for _, want := range c.says {
				if !strings.Contains(cs[0].Problem, want) {
					t.Errorf("%q does not say %q", cs[0].Problem, want)
				}
			}
			for _, never := range c.saysNever {
				if strings.Contains(cs[0].Problem, never) {
					t.Errorf("%q says %q", cs[0].Problem, never)
				}
			}
		})
	}
}

func TestRotateFixNamesNoRefusedCommand(t *testing.T) {
	for name, want := range map[string]bool{
		config.BitbucketSecret:    false,
		"claude-oauth-token":      false,
		"claude-oauth-token-work": false,
		"deepseek-api-key":        true,
	} {
		if got := strings.Contains(rotateFix(name), "secrets set"); got != want {
			t.Errorf("%s: names secrets set = %v, want %v", name, got, want)
		}
	}
}

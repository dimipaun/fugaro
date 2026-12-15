package cli

//fugaro:labels doctor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// secretReadersRig is a doctor rig for the two Secret Manager reader checks:
// the doctor rig inside a checkout of github.com/acme/app, whose local config
// records acme/app and acme/old, plus an IAM fake for the custom roles a
// project policy may name and a Cloud Run *services* fake beside the jobs
// one.
//
// The two Cloud Run fakes share the one endpoint the local config names: the
// launcher check reads jobs through it and the credentials-service deployer
// read reads a service's policy.
type secretReadersRig struct {
	*doctorRig
	iam  *gcpfake.IAM
	svcs *gcpfake.RunServices
	// secretID is the project-wide github-app-key container the rig seeds: the
	// local config opts the name into project-wide storage for acme/app, so
	// doctor's stored-secret check needs a value there before any test can
	// tell its own finding from that one.
	secretID string
}

func newSecretReadersRig(t *testing.T) *secretReadersRig {
	t.Helper()
	r := &secretReadersRig{doctorRig: newDoctorRig(t), iam: gcpfake.NewIAM(t), svcs: gcpfake.NewRunServices(t)}
	dir := checkoutWith(t, map[string]string{"fugaro.yaml": cliMinimalYAML})
	testutil.Git(t, dir, "remote", "set-url", "origin", "https://github.com/acme/app.git")
	cfg := strings.Replace(r.cfg, "run: "+r.run.URL+"/", "run: "+cloudRunEndpoint(t, r.run, r.svcs)+"/", 1)
	cfg = strings.Replace(cfg, "endpoints: { ", "endpoints: { iam: "+r.iam.URL+"/, ", 1)
	if err := os.WriteFile(r.cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r.cfg = cfg
	addLocalLines(t, r.doctorRig, projectSecretsConfig+"  acme/old: { provider: github, workflows: [app] }\n")
	r.secretID = putProjectSecret(t, r.sm, "aurora", "github-app-key", []byte("project-value"))
	return r
}

// cloudRunEndpoint serves the jobs fake and the services fake on one URL:
// the local config names one Cloud Run endpoint, and doctor asks it about
// both resources.
func cloudRunEndpoint(t *testing.T, jobs *gcpfake.Run, svcs *gcpfake.RunServices) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/services/") {
			svcs.Config.Handler.ServeHTTP(w, r)
			return
		}
		jobs.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// doctor runs doctor over the rig's checkout, as the signer rig's own helper
// does, and returns the parsed output beside doctor's error.
func (r *secretReadersRig) doctor(t *testing.T, args ...string) (doctorOutput, error) {
	t.Helper()
	out, _, err := execute(t, append([]string{"doctor", "--json"}, args...)...)
	var o doctorOutput
	if jerr := json.Unmarshal([]byte(out), &o); jerr != nil {
		t.Fatalf("json: %v\n%s", jerr, out)
	}
	return o, err
}

// withCredentialsService gives the rig's installation the credentials service,
// the way an ordinary `fugaro update` writes it.
func (r *secretReadersRig) withCredentialsService(t *testing.T) {
	t.Helper()
	addLocalLines(t, r.doctorRig, "credentials_service: { url: https://fugaro-credentials-abc-uc.a.run.app }\n")
}

// credentialsSA is the credentials service's own account, as internal/infra
// deploys it: infra.CredentialsAccountID at the installation's project.
const credentialsSA = infra.CredentialsAccountID + "@proj-1234.iam.gserviceaccount.com"

// readerWarnings is every warning the reader sweep raised. The info line F3
// prints shares the check's ID, so a test asking "did the sweep flag anything"
// has to say which of the two it means.
func readerWarnings(o doctorOutput) []doctorCheck {
	var out []doctorCheck
	for _, c := range o.Checks {
		if c.ID == "secret-readers-unexpected" && c.Severity == "warning" {
			out = append(out, c)
		}
	}
	return out
}

// readerInfo is the one project-wide line F3 prints, which shares the sweep's
// ID with the per-container warnings.
func readerInfo(o doctorOutput) []doctorCheck {
	var out []doctorCheck
	for _, c := range o.Checks {
		if c.ID == "secret-readers-unexpected" && c.Severity == "info" {
			out = append(out, c)
		}
	}
	return out
}

// readerWarningSaying reports whether some warning of the sweep says want:
// every fail-closed branch adds a check of its own, so a test names the one it
// means rather than asking whether any warning exists.
func readerWarningSaying(o doctorOutput, want string) bool {
	for _, c := range readerWarnings(o) {
		if strings.Contains(c.Problem, want) {
			return true
		}
	}
	return false
}

// readerWarningAbout is the sweep's one warning naming want, for a test that
// has to read a finding rather than only its presence: two containers can be
// flagged in one run, and the fix is per container.
func readerWarningAbout(t *testing.T, o doctorOutput, want string) doctorCheck {
	t.Helper()
	var got []doctorCheck
	for _, c := range readerWarnings(o) {
		if strings.Contains(c.Problem, want) {
			got = append(got, c)
		}
	}
	if len(got) != 1 {
		t.Fatalf("the sweep raised %d warnings naming %q, want exactly one: %+v", len(got), want, o.Checks)
	}
	return got[0]
}

// TestDoctorSecretReadersReportsAGrantToTheSharedJobAccount: Terraform gives
// the one shared profile job account every run goes out on no secret grant
// (roots/installation/main.tf, TestSharedAccountHasNoGrants), so a grant on it
// is not one Fugaro creates — and every run of every repository goes out on it,
// so it is the widest exposure a container can carry. The sweep names it on a
// line of its own with the gcloud command that removes it, rather than counting
// it as ours and going silent. A managed account on a container of a managed
// plan stays silent, and the owner line is the only other thing left to say
// (F3).
//
// Mutation (verified, run and restored): put the shared account back into
// fugaroSecretReaderMembers' known set — this test fails, the sweep going
// silent on the grant.
func TestDoctorSecretReadersReportsAGrantToTheSharedJobAccount(t *testing.T) {
	r := newSecretReadersRig(t)
	shared := "serviceAccount:" + identitywire.ProfileJobAccountID + "@proj-1234.iam.gserviceaccount.com"
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{shared}}})
	managed := tf.ManagedPrefix + "acme-secret"
	r.sm.Seed(managed, map[string]string{gcp.LabelSecret: "acme-secret"}, []byte("managed-value"))
	r.sm.SetPolicy(managed, []gcpfake.Binding{{Role: gcp.SecretAccessorRole,
		Members: []string{"serviceAccount:" + tf.ManagedPrefix + "deployer@proj-1234.iam.gserviceaccount.com"}}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c := readerWarningAbout(t, o, shared)
	if !strings.Contains(c.Fix, "remove-iam-policy-binding") || !strings.Contains(c.Fix, shared) {
		t.Errorf("the fix for a grant to the shared account is %q, want the gcloud command that removes it by name", c.Fix)
	}
	in := readerInfo(o)
	if len(in) != 1 || !strings.Contains(in[0].Problem, "user:owner@example.com") {
		t.Fatalf("the owner line = %+v", in)
	}
}

// TestDoctorSecretReadersNamesARetiredJobAccountAndItsFix is the red b6 exists
// for: the per-repository job account of the model before the one shared
// profile job is retired, so a grant left on it is a stranger's here — and the
// line must name `fugaro update`, whose retirement removes the account and its
// grants, rather than send the operator to the container by hand (F11).
//
// Mutation (verified, run and restored): put gcp.ServiceAccountID back into
// fugaroSecretReaderMembers' known set — this test fails: the sweep goes silent
// on the grant.
func TestDoctorSecretReadersNamesARetiredJobAccountAndItsFix(t *testing.T) {
	r := newSecretReadersRig(t)
	old := testutil.ServiceAccountNamed(mustSlug("github", "acme/app"), "app")
	member := "serviceAccount:" + old + "@proj-1234.iam.gserviceaccount.com"
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{member}}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c := readerWarningAbout(t, o, member)
	if !strings.Contains(c.Fix, "update") || !strings.Contains(c.Fix, "retires the job accounts") {
		t.Errorf("the fix for a retired job account's grant is %q, want it to name `fugaro update` and the retirement", c.Fix)
	}
}

// TestDoctorSecretReadersDoesNotReadALiveNamedAccountAsRetired: only an account
// of the hashed job-account shape (fugaro-<readable>-<8 hex>, the shape
// internal/infra/tf pins as jobAccount) is a retirement's. A live account the
// installation deploys today — the voice account, the licence account, the
// workspace — carries a readable name with no hash, so a grant on one is an
// ordinary unexpected reader and its fix must not name `fugaro update`, a
// command that would not remove it.
//
// Mutation (verified, run and restored): match on the bare `fugaro-` prefix
// instead of the hashed shape — this test fails, the live account's fix naming
// the retirement.
func TestDoctorSecretReadersDoesNotReadALiveNamedAccountAsRetired(t *testing.T) {
	r := newSecretReadersRig(t)
	live := "serviceAccount:" + infra.VoiceAccountID + "@proj-1234.iam.gserviceaccount.com"
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{live}}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c := readerWarningAbout(t, o, live)
	if strings.Contains(c.Fix, "retires the job accounts") {
		t.Errorf("a live named account is read as a retired job account: %q", c.Fix)
	}
}

// TestDoctorSecretReadersFlagsAGrantToTheBatchAccount is the sweep's half of
// D3104 and D3107: a Batch job mounts nothing and reads no secret — its
// credentials come from the credentials service — so the VM account a Batch
// block names is not an account Fugaro grants a container, and a grant to it is
// a finding like any other member's. The world is a provisioned installation
// whose block really records that account, which is what
// fugaroSecretReaderMembers must not carry.
func TestDoctorSecretReadersFlagsAGrantToTheBatchAccount(t *testing.T) {
	const container = "acme-neighbour-key"
	r, f := newDoctorRig(t), newBatchFakes(t)
	batchProvisioned(t, r, f)
	r.withBatchSelected(t, f, batchBlock, batchLists)
	vm := "serviceAccount:" + batchRunAccount
	r.sm.Seed(container, nil, []byte("not-a-real-value"))
	r.sm.SetPolicy(container, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{vm}}})

	o := r.runDoctorJSON(t)
	if !readerWarningSaying(o, vm) {
		t.Errorf("the sweep does not name a grant to the Batch backend's VM account: %+v", readerWarnings(o))
	}
}

// TestDoctorSecretReadersPlacesTheOrchestratorsPairingGrant: the resident
// orchestrator reads its own pairing key's cloud copy and nothing else
// (deploy/terraform/gcp/modules/installation/orchestrator.tf,
// google_secret_manager_secret_iam_member.orchestrator_pairing_key; the audit's
// E29), so the sweep places that one member on that one container — and only
// there: a second member on the container still warns, and so does the same
// account granted on any other container, because neither is a grant Fugaro
// creates.
func TestDoctorSecretReadersPlacesTheOrchestratorsPairingGrant(t *testing.T) {
	const pairing = infra.OrchestratorPairingSecretID
	orchestrator := "serviceAccount:" + infra.OrchestratorAccountID + "@proj-1234.iam.gserviceaccount.com"
	stray := "serviceAccount:stray@project-a.iam.gserviceaccount.com"

	t.Run("its own container", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.sm.Seed(pairing, map[string]string{gcp.LabelManaged: gcp.ManagedValue}, []byte("pairing-key"))
		r.sm.SetPolicy(pairing, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{orchestrator}}})

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		if w := readerWarnings(o); len(w) != 0 {
			t.Fatalf("the sweep flagged the orchestrator's own pairing grant: %+v", w)
		}
	})

	t.Run("a second member still warns", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.sm.Seed(pairing, map[string]string{gcp.LabelManaged: gcp.ManagedValue}, []byte("pairing-key"))
		r.sm.SetPolicy(pairing, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{orchestrator, stray}}})

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		c := readerWarningAbout(t, o, stray)
		if strings.Contains(c.Problem, orchestrator) {
			t.Errorf("problem %q names the orchestrator beside the unplaced reader: only the unplaced one is the finding", c.Problem)
		}
	})

	t.Run("another container still warns", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.sm.SetPolicy(r.secretID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{orchestrator}}})

		o, err := r.doctor(t)
		if err != nil {
			t.Fatalf("a warning must not fail doctor without --strict: %v", err)
		}
		if !readerWarningSaying(o, orchestrator) {
			t.Errorf("the orchestrator's grant on a container that is not its pairing container is not named: %+v", o.Checks)
		}
	})
}

// TestDoctorSecretReadersFlagsProjectLevelAccess: a project-level grant is
// every container at once, so the sweep reads the project's own policy too. A
// predefined Secret Manager role and a custom role whose permissions list
// secretmanager.versions.access are both readers; a custom role listing only
// the metadata permission is not. The one shared profile job account is a
// reader too: Terraform gives it no project-level secret grant either, so a
// grant there is one Fugaro never creates. A person or a group holding the
// role is a reader too, and the test for that is of its own: this one keeps the
// account question.
func TestDoctorSecretReadersFlagsProjectLevelAccess(t *testing.T) {
	r := newSecretReadersRig(t)
	r.iam.AddRole("proj-1234", "secret-rotator", "Secret rotator", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/secret-rotator", versionsAccess)
	r.iam.AddRole("proj-1234", "secret-lister", "Secret lister", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/secret-lister", "secretmanager.versions.list")
	ours := "serviceAccount:" + identitywire.ProfileJobAccountID + "@proj-1234.iam.gserviceaccount.com"
	r.crm.SetPolicy("proj-1234",
		gcpfake.Binding{Role: "roles/owner", Members: []string{"user:owner@example.com"}},
		gcpfake.Binding{Role: gcp.SecretAccessorRole, Members: []string{
			"serviceAccount:stray@project-a.iam.gserviceaccount.com", ours}},
		gcpfake.Binding{Role: "roles/secretmanager.admin", Members: []string{"serviceAccount:admin@project-b.iam.gserviceaccount.com"}},
		gcpfake.Binding{Role: "projects/proj-1234/roles/secret-rotator", Members: []string{"serviceAccount:rotator@project-c.iam.gserviceaccount.com"}},
		gcpfake.Binding{Role: "projects/proj-1234/roles/secret-lister", Members: []string{"serviceAccount:lister@project-d.iam.gserviceaccount.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "secret-readers-unexpected")
	if !ok || c.OK || c.Severity != "warning" {
		t.Fatalf("secret-readers-unexpected = %+v (%+v)", c, o.Checks)
	}
	for _, want := range []string{
		"serviceAccount:stray@project-a.iam.gserviceaccount.com (" + gcp.SecretAccessorRole + ")",
		"serviceAccount:admin@project-b.iam.gserviceaccount.com (roles/secretmanager.admin)",
		"serviceAccount:rotator@project-c.iam.gserviceaccount.com (projects/proj-1234/roles/secret-rotator)",
		ours + " (" + gcp.SecretAccessorRole + ")",
	} {
		if !strings.Contains(c.Problem, want) {
			t.Errorf("problem %q lacks %q", c.Problem, want)
		}
	}
	if strings.Contains(c.Problem, "lister@project-d") {
		t.Errorf("problem %q names lister@project-d, whose role reads no secret value", c.Problem)
	}
}

// TestDoctorSecretReadersFlagsProjectLevelReadersWhoAreNotServiceAccounts: a
// project-level grant is every container at once whoever holds it, so a person
// or a group holding a role that reads values is named beside the service
// accounts — a person is not a Fugaro runtime, and the sweep says who can read
// rather than who is an account. The Owners are the one exception, because
// F3's own line names them once and a holder of roles/owner is on it whatever
// else the policy binds (the owner's ruling, 2026-10-29).
func TestDoctorSecretReadersFlagsProjectLevelReadersWhoAreNotServiceAccounts(t *testing.T) {
	r := newSecretReadersRig(t)
	r.crm.SetPolicy("proj-1234",
		gcpfake.Binding{Role: "roles/owner", Members: []string{"user:owner@example.com"}},
		gcpfake.Binding{Role: gcp.SecretAccessorRole, Members: []string{"user:person-2@example.com"}},
		gcpfake.Binding{Role: "roles/secretmanager.admin", Members: []string{"group:rotators@example.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c := readerWarningAbout(t, o, "user:person-2@example.com")
	for _, want := range []string{
		"user:person-2@example.com (" + gcp.SecretAccessorRole + ")",
		"group:rotators@example.com (roles/secretmanager.admin)",
	} {
		if !strings.Contains(c.Problem, want) {
			t.Errorf("problem %q lacks %q", c.Problem, want)
		}
	}
	if strings.Contains(c.Problem, "owner@example.com") {
		t.Errorf("problem %q names an Owner on the project-level warning, and F3 reports the Owners once as information", c.Problem)
	}
	if in := readerInfo(o); len(in) != 1 || !strings.Contains(in[0].Problem, "user:owner@example.com") {
		t.Errorf("the owner line = %+v, want the one line naming user:owner@example.com", in)
	}
}

// TestDoctorSecretReadersAdvisesReviewForAContainerFugaroDidNotCreate: the
// sweep reads every container of the project, and one Fugaro did not create
// may belong to another application — its readers may be that application's
// own, so the line asks for a review rather than advising a removal Fugaro has
// no business making. A container Fugaro created keeps the removal advice and
// the gcloud line that carries it (the owner's ruling, 2026-10-29).
func TestDoctorSecretReadersAdvisesReviewForAContainerFugaroDidNotCreate(t *testing.T) {
	r := newSecretReadersRig(t)
	const foreign = "another-app-secret"
	r.sm.Seed(foreign, nil, []byte("foreign-value"))
	r.sm.SetPolicy(foreign, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{"user:person-7@example.com"}}})
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{"user:person-8@example.com"}}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	ours := readerWarningAbout(t, o, "user:person-8@example.com")
	if ours.Severity != "warning" {
		t.Errorf("a reader on a container Fugaro created is a %s, want a warning: %+v", ours.Severity, ours)
	}
	if !strings.Contains(ours.Fix, "remove-iam-policy-binding") {
		t.Errorf("the fix for a container Fugaro created does not say how to remove the grant: %q", ours.Fix)
	}
	theirs := readerWarningAbout(t, o, "user:person-7@example.com")
	if !strings.Contains(theirs.Problem, foreign) {
		t.Errorf("problem %q does not name the container by its id: a container with no Fugaro label has no logical name", theirs.Problem)
	}
	if !strings.Contains(theirs.Fix, "review") {
		t.Errorf("the fix for a container Fugaro did not create does not ask for a review: %q", theirs.Fix)
	}
	if !strings.Contains(theirs.Fix, "so its readers are not Fugaro's to remove") {
		t.Errorf("the fix for a container Fugaro did not create does not say its readers are not Fugaro's to remove: %q", theirs.Fix)
	}
	if strings.Contains(theirs.Fix, "by hand") {
		t.Errorf("the fix for a container Fugaro did not create says `by hand`, which reads as a boundary the removal advice does not draw: %q", theirs.Fix)
	}
	if strings.Contains(theirs.Fix, "remove-iam-policy-binding") {
		t.Errorf("the fix for a container Fugaro did not create advises a removal: %q", theirs.Fix)
	}
}

// TestDoctorSecretReadersFlagsEveryRoleThatReadsAContainer: a container's
// readers are the members of every role that carries
// secretmanager.versions.access — the Secret Manager accessor Fugaro grants,
// roles/secretmanager.admin, and a custom role whose own definition lists it —
// and not the members of a role carrying the metadata permission alone.
func TestDoctorSecretReadersFlagsEveryRoleThatReadsAContainer(t *testing.T) {
	r := newSecretReadersRig(t)
	r.iam.AddRole("proj-1234", "secret-rotator", "Secret rotator", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/secret-rotator", versionsAccess)
	r.iam.AddRole("proj-1234", "secret-lister", "Secret lister", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/secret-lister", "secretmanager.versions.list")
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{
		{Role: gcp.SecretAccessorRole, Members: []string{"user:person-1@example.com"}},
		{Role: "roles/secretmanager.admin", Members: []string{"user:person-2@example.com"}},
		{Role: "projects/proj-1234/roles/secret-rotator", Members: []string{"user:person-3@example.com"}},
		{Role: "projects/proj-1234/roles/secret-lister", Members: []string{"user:person-4@example.com"}},
	})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c := readerWarningAbout(t, o, "github-app-key")
	for _, want := range []string{
		"user:person-1@example.com (" + gcp.SecretAccessorRole + ")",
		"user:person-2@example.com (roles/secretmanager.admin)",
		"user:person-3@example.com (projects/proj-1234/roles/secret-rotator)",
	} {
		if !strings.Contains(c.Problem, want) {
			t.Errorf("problem %q lacks %q", c.Problem, want)
		}
	}
	if strings.Contains(c.Problem, "person-4") {
		t.Errorf("problem %q names a role that carries only the metadata permission", c.Problem)
	}
}

// TestDoctorSecretReadersReportsAContainerRoleItCouldNotRead: a container
// grant of a custom role nobody could resolve is reported, for the project
// level's reason — "not read" and "carries nothing" are not the same answer,
// and a container nobody could ask about is not one that grants nothing.
func TestDoctorSecretReadersReportsAContainerRoleItCouldNotRead(t *testing.T) {
	r := newSecretReadersRig(t)
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{
		{Role: "projects/proj-1234/roles/missing", Members: []string{"user:person-5@example.com"}}})

	o, _ := r.doctor(t)
	if !readerWarningSaying(o, "could not read what projects/proj-1234/roles/missing carries, on secret github-app-key") {
		t.Errorf("a container's unreadable role is reported as one that carries nothing: %+v", o.Checks)
	}
}

// TestDoctorCredentialsServiceDeployersListsPrincipals: an installation that
// opted in gets one info line naming everyone who could deploy the service — a
// role that updates Cloud Run services on the project, one on the service
// itself, and actAs on the account the service runs as.
func TestDoctorCredentialsServiceDeployersListsPrincipals(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.crm.SetPolicy("proj-1234",
		gcpfake.Binding{Role: "roles/owner", Members: []string{"user:owner@example.com"}},
		gcpfake.Binding{Role: "roles/run.developer", Members: []string{"user:person-2@example.com"}})
	r.svcs.SetServicePolicy(infra.CredentialsServiceName,
		gcpfake.Binding{Role: "roles/run.admin", Members: []string{"user:person-3@example.com"}})
	r.iam.SetServiceAccountPolicy("proj-1234", credentialsSA,
		gcpfake.Binding{Role: "roles/iam.serviceAccountUser", Members: []string{"user:person-4@example.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	for _, want := range []string{
		"user:owner@example.com (roles/owner)",
		"user:person-2@example.com (roles/run.developer)",
		"user:person-3@example.com (roles/run.admin)",
		"user:person-4@example.com (roles/iam.serviceAccountUser)",
	} {
		if !strings.Contains(c.Problem, want) {
			t.Errorf("problem %q lacks %q", c.Problem, want)
		}
	}
	if !strings.Contains(c.Problem, "4 principal(s)") {
		t.Errorf("problem %q does not count the four principals", c.Problem)
	}
	if strings.Contains(c.Problem, "not read:") {
		t.Errorf("problem %q reports a policy as unread, and every fake serves one", c.Problem)
	}
}

// TestDoctorCredentialsServiceDeployersExpandsCustomRoles: only a role's own
// definition says whether it can update a service, so a custom role is
// expanded through the IAM API — the one listing run.services.update is named,
// the one listing only the get is not.
func TestDoctorCredentialsServiceDeployersExpandsCustomRoles(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.iam.AddRole("proj-1234", "run-updater", "Run updater", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/run-updater", runServicesUpdate)
	r.iam.AddRole("proj-1234", "run-viewer", "Run viewer", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/run-viewer", "run.services.get")
	r.svcs.SetServicePolicy(infra.CredentialsServiceName,
		gcpfake.Binding{Role: "projects/proj-1234/roles/run-updater", Members: []string{"serviceAccount:deployer@project-e.iam.gserviceaccount.com"}},
		gcpfake.Binding{Role: "projects/proj-1234/roles/run-viewer", Members: []string{"serviceAccount:viewer@project-f.iam.gserviceaccount.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	if !strings.Contains(c.Problem, "serviceAccount:deployer@project-e.iam.gserviceaccount.com (projects/proj-1234/roles/run-updater)") {
		t.Errorf("problem %q does not name the custom role that updates a service", c.Problem)
	}
	if strings.Contains(c.Problem, "viewer@project-f") {
		t.Errorf("problem %q names a role that cannot update a service", c.Problem)
	}
}

// TestDoctorCredentialsServiceDeployersSilentWhenNotOptedIn: the block is the
// opt-in, and an installation without it has no credentials service to report
// on — the check is not printed at all, rather than printed empty.
func TestDoctorCredentialsServiceDeployersSilentWhenNotOptedIn(t *testing.T) {
	r := newSecretReadersRig(t)
	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	if c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers"); ok {
		t.Fatalf("an installation with no credentials_service block got a deployer line: %+v", c)
	}
}

// TestDoctorSecretReadersFlagsAnUnknownAccessor is the headline case: a
// container of the installation's project grants secretAccessor to a person
// and to a service account of another project, and neither is an account
// Fugaro creates for it. Doctor must name both, on the container's own line,
// and must not fail without --strict.
func TestDoctorSecretReadersFlagsAnUnknownAccessor(t *testing.T) {
	r := newSecretReadersRig(t)
	id := putProjectSecret(t, r.sm, "aurora", "github-app-key", []byte("project-value"))
	r.sm.SetPolicy(id, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{
		"user:person-1@example.com", "serviceAccount:stray@project-a.iam.gserviceaccount.com"}}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "secret-readers-unexpected")
	if !ok || c.OK || c.Severity != "warning" {
		t.Fatalf("secret-readers-unexpected = %+v (%+v)", c, o.Checks)
	}
	for _, want := range []string{"user:person-1@example.com", "serviceAccount:stray@project-a.iam.gserviceaccount.com", "github-app-key"} {
		if !strings.Contains(c.Problem, want) {
			t.Errorf("problem %q lacks %q", c.Problem, want)
		}
	}
	if c.Fix == "" {
		t.Errorf("the finding names no fix: %+v", c)
	}
	if strings.Contains(o.Error, "project-value") {
		t.Fatalf("doctor reported a secret value: %q", o.Error)
	}
}

// TestDoctorSecretReadersDoesNotCallAnEditorAReader: roles/editor carries no
// secretmanager.versions.access, so an Editor reads a container only through a
// secretAccessor grant of its own. That grant is a finding on the container's
// line, and no project-wide line may claim Editor reads every secret — the
// claim would be false and it would hide the very grant that matters.
func TestDoctorSecretReadersDoesNotCallAnEditorAReader(t *testing.T) {
	r := newSecretReadersRig(t)
	r.crm.SetPolicy("proj-1234", gcpfake.Binding{Role: "roles/editor", Members: []string{"user:editor@example.com"}})
	r.sm.SetPolicy(r.secretID, []gcpfake.Binding{{Role: gcp.SecretAccessorRole, Members: []string{"user:editor@example.com"}}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	if !readerWarningSaying(o, "user:editor@example.com") {
		t.Errorf("the Editor's own container grant is not named: %+v", o.Checks)
	}
	if in := readerInfo(o); len(in) != 0 {
		t.Errorf("an Editor is reported as a project-wide reader: %+v", in)
	}
}

// TestDoctorSecretReadersReportsWhatItCouldNotRead: a policy or a role nobody
// could read must be reported, because "not read" and "grants nothing" are not
// the same answer — silence would read as "no reader", which is the wrong one.
func TestDoctorSecretReadersReportsWhatItCouldNotRead(t *testing.T) {
	t.Run("project policy", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.crm.DenyPolicy("proj-1234")
		o, _ := r.doctor(t)
		if !readerWarningSaying(o, "could not read the IAM policy of project proj-1234") {
			t.Errorf("a refused project policy is not reported: %+v", o.Checks)
		}
	})
	t.Run("container policy", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.sm.FailPolicyWith = http.StatusForbidden
		o, _ := r.doctor(t)
		if !readerWarningSaying(o, "could not read the IAM policy of 1 secret container(s)") {
			t.Errorf("a refused container policy is not reported: %+v", o.Checks)
		}
		if !readerWarningSaying(o, "github-app-key") {
			t.Errorf("the unread container is not named: %+v", o.Checks)
		}
	})
	t.Run("custom role", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.crm.SetPolicy("proj-1234", gcpfake.Binding{
			Role:    "projects/proj-1234/roles/missing",
			Members: []string{"serviceAccount:rotator@project-c.iam.gserviceaccount.com"}})
		o, _ := r.doctor(t)
		if !readerWarningSaying(o, "could not read what projects/proj-1234/roles/missing") {
			t.Errorf("a role nobody could read is reported as carrying nothing: %+v", o.Checks)
		}
	})
}

// TestDoctorCredentialsServiceDeployersDoesNotTreatUpdatersAsActAs: run.admin
// and run.developer update a service without carrying iam.serviceAccounts.actAs,
// so a holder of one of them on the account's policy is not a deployer through
// that grant.
func TestDoctorCredentialsServiceDeployersDoesNotTreatUpdatersAsActAs(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.crm.SetPolicy("proj-1234")
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.iam.SetServiceAccountPolicy("proj-1234", credentialsSA,
		gcpfake.Binding{Role: "roles/run.admin", Members: []string{"user:person-5@example.com"}},
		gcpfake.Binding{Role: "roles/iam.serviceAccountUser", Members: []string{"user:person-4@example.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	if strings.Contains(c.Problem, "person-5") {
		t.Errorf("problem %q names a role that carries no actAs as a deployer", c.Problem)
	}
	if !strings.Contains(c.Problem, "user:person-4@example.com (roles/iam.serviceAccountUser)") {
		t.Errorf("problem %q does not name the actAs holder", c.Problem)
	}
	if !strings.Contains(c.Problem, "1 principal(s)") {
		t.Errorf("problem %q does not count one principal", c.Problem)
	}
}

// TestDoctorCredentialsServiceDeployersCountsPrincipalsNotGrants: the line
// counts people, not grants — one person who holds three qualifying roles is
// one principal, which is what "who may deploy" asks.
func TestDoctorCredentialsServiceDeployersCountsPrincipalsNotGrants(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.crm.SetPolicy("proj-1234", gcpfake.Binding{Role: "roles/owner", Members: []string{"user:person-1@example.com"}})
	r.svcs.SetServicePolicy(infra.CredentialsServiceName,
		gcpfake.Binding{Role: "roles/run.admin", Members: []string{"user:person-1@example.com"}})
	r.iam.SetServiceAccountPolicy("proj-1234", credentialsSA,
		gcpfake.Binding{Role: "roles/iam.serviceAccountUser", Members: []string{"user:person-1@example.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	if !strings.Contains(c.Problem, "1 principal(s)") {
		t.Errorf("problem %q counts grants rather than principals", c.Problem)
	}
	for _, want := range []string{
		"user:person-1@example.com (roles/owner)",
		"user:person-1@example.com (roles/run.admin)",
		"user:person-1@example.com (roles/iam.serviceAccountUser)",
	} {
		if !strings.Contains(c.Problem, want) {
			t.Errorf("problem %q lacks %q", c.Problem, want)
		}
	}
}

// TestDoctorCredentialsServiceDeployersNamesAProjectLevelEditorOnce: roles/editor
// carries both run.services.update and iam.serviceAccounts.actAs, so both reads
// of the project's policy match a project-level Editor — and the line names it
// once, because the two reads produce the same member-and-role pair and the line
// deduplicates them. The Editor is a deployer either way, which is what
// SECURITY.md's indirect-read sentence rests on (the independent review's
// finding, 2026-10-29).
func TestDoctorCredentialsServiceDeployersNamesAProjectLevelEditorOnce(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.crm.SetPolicy("proj-1234", gcpfake.Binding{Role: "roles/editor", Members: []string{"user:editor@example.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	if got := strings.Count(c.Problem, "user:editor@example.com (roles/editor)"); got != 1 {
		t.Errorf("problem %q names the Editor's roles/editor grant %d times, want once: the two reads of the project policy produce the same member-and-role pair and the line deduplicates them", c.Problem, got)
	}
	if !strings.Contains(c.Problem, "1 principal(s)") {
		t.Errorf("problem %q does not count the Editor as one principal", c.Problem)
	}
}

// TestDoctorCredentialsServiceDeployersReportsWhatItCouldNotRead: the line is
// information, so an unread policy is not a failure — but it must still be
// named, and it must keep the line from claiming that nothing grants a deploy.
func TestDoctorCredentialsServiceDeployersReportsWhatItCouldNotRead(t *testing.T) {
	// deployers reads the line of a rig that opted in, with everything the
	// caller seeded served.
	deployers := func(t *testing.T, r *secretReadersRig) doctorCheck {
		t.Helper()
		o, _ := r.doctor(t)
		c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
		if !ok || c.OK || c.Severity != "info" {
			t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
		}
		return c
	}
	t.Run("project policy", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.withCredentialsService(t)
		r.crm.DenyPolicy("proj-1234")
		if c := deployers(t, r); !strings.Contains(c.Problem, "the IAM policy of project proj-1234") {
			t.Errorf("problem %q does not name the refused project policy", c.Problem)
		}
	})
	t.Run("service policy", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.withCredentialsService(t)
		r.crm.SetPolicy("proj-1234")
		c := deployers(t, r)
		if !strings.Contains(c.Problem, "the IAM policy of the Cloud Run service "+infra.CredentialsServiceName) {
			t.Errorf("problem %q does not name the service policy it could not read", c.Problem)
		}
		if strings.Contains(c.Problem, "nothing it read grants a deploy") {
			t.Errorf("problem %q claims nothing grants a deploy about a policy it never read", c.Problem)
		}
	})
	t.Run("account policy", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.withCredentialsService(t)
		r.crm.SetPolicy("proj-1234")
		r.svcs.AddService(infra.CredentialsServiceName)
		c := deployers(t, r)
		if !strings.Contains(c.Problem, "the IAM policy of "+credentialsSA) {
			t.Errorf("problem %q does not name the account policy it could not read", c.Problem)
		}
	})
	t.Run("custom role", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.withCredentialsService(t)
		r.crm.SetPolicy("proj-1234")
		r.svcs.AddService(infra.CredentialsServiceName)
		r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
		r.svcs.SetServicePolicy(infra.CredentialsServiceName, gcpfake.Binding{
			Role: "projects/proj-1234/roles/missing", Members: []string{"user:person-6@example.com"}})
		c := deployers(t, r)
		if !strings.Contains(c.Problem, "what projects/proj-1234/roles/missing carries, on the Cloud Run service's policy") {
			t.Errorf("problem %q does not name the role it could not resolve", c.Problem)
		}
		if strings.Contains(c.Problem, "nothing it read grants a deploy") {
			t.Errorf("problem %q claims nothing grants a deploy about a role it never read", c.Problem)
		}
	})
	t.Run("nothing grants a deploy", func(t *testing.T) {
		r := newSecretReadersRig(t)
		r.withCredentialsService(t)
		r.crm.SetPolicy("proj-1234")
		r.svcs.AddService(infra.CredentialsServiceName)
		r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
		c := deployers(t, r)
		if !strings.Contains(c.Problem, "0 principal(s) — nothing it read grants a deploy") {
			t.Errorf("problem %q does not say that every policy it read was empty", c.Problem)
		}
		if strings.Contains(c.Problem, "not read:") {
			t.Errorf("problem %q reports a policy as unread, and every fake serves one", c.Problem)
		}
	})
}

// TestDoctorCredentialsServiceDeployersCountsProjectLevelActAs: a project-level
// actAs grant is actAs on every account of the project, the service's own
// included, so its holder can deploy a revision that runs as the service's
// account — which reads every credential in the bundle. The line counts them
// (the owner's ruling, 2026-10-29).
func TestDoctorCredentialsServiceDeployersCountsProjectLevelActAs(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.crm.SetPolicy("proj-1234",
		gcpfake.Binding{Role: "roles/iam.serviceAccountUser", Members: []string{"user:person-9@example.com"}})

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	if !strings.Contains(c.Problem, "user:person-9@example.com (roles/iam.serviceAccountUser)") {
		t.Errorf("problem %q does not name the project-level actAs holder as a deployer", c.Problem)
	}
	if !strings.Contains(c.Problem, "1 principal(s)") {
		t.Errorf("problem %q does not count the one principal", c.Problem)
	}
}

// TestDoctorSecretManagerChecksReadsTheProjectPolicyOnce: the reader sweep and
// the deployer read ask the project's policy different questions, so doctor
// reads it once and both halves read the same answer. Opting into the
// credentials service adds a question, not a second read — which is also one
// more call a launcher's own doctor run can be refused for.
func TestDoctorSecretManagerChecksReadsTheProjectPolicyOnce(t *testing.T) {
	projectPolicyReads := func(t *testing.T, optIn bool) int {
		t.Helper()
		r := newSecretReadersRig(t)
		if optIn {
			r.withCredentialsService(t)
			r.svcs.AddService(infra.CredentialsServiceName)
			r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
		}
		if _, err := r.doctor(t); err != nil {
			t.Fatalf("doctor: %v", err)
		}
		n := 0
		for _, req := range r.crm.Requests() {
			if strings.HasSuffix(req.Path, ":getIamPolicy") {
				n++
			}
		}
		return n
	}
	without, with := projectPolicyReads(t, false), projectPolicyReads(t, true)
	if with != without {
		t.Errorf("doctor read the project's IAM policy %d time(s) without the credentials service and %d with it: the deployer read is a second question for one policy, not a second read of it", without, with)
	}
}

// TestDoctorSecretManagerChecksReadsACustomRoleOnce: only a role's own
// definition says what it carries, and both halves ask — the sweep whether it
// reads a secret, the deployer read whether it updates a service. One run
// resolves a role once, however many questions it is asked about it.
func TestDoctorSecretManagerChecksReadsACustomRoleOnce(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	r.svcs.AddService(infra.CredentialsServiceName)
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.iam.AddRole("proj-1234", "secret-runner", "Secret runner", false)
	r.iam.SetRolePermissions("projects/proj-1234/roles/secret-runner", versionsAccess, runServicesUpdate)
	r.crm.SetPolicy("proj-1234", gcpfake.Binding{
		Role: "projects/proj-1234/roles/secret-runner", Members: []string{"user:person-10@example.com"}})

	if _, err := r.doctor(t); err != nil {
		t.Fatalf("doctor: %v", err)
	}
	n := 0
	for _, req := range r.iam.Requests() {
		if strings.Contains(req.Path, "/roles/secret-runner") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the IAM API was asked what projects/proj-1234/roles/secret-runner carries %d times, want once: one doctor run resolves a role once", n)
	}
}

// TestDoctorCredentialsServiceDeployersUnreadIsCounted: a policy the read did
// not answer is named as unread rather than dropped, and the line is a counted
// finding — an unread state is not a measurement, and the deployer read is
// never the ok line.
func TestDoctorCredentialsServiceDeployersUnreadIsCounted(t *testing.T) {
	r := newSecretReadersRig(t)
	r.withCredentialsService(t)
	// The service itself is not in the fake, so its policy read fails: the
	// account's policy is served and the project's, and the line must say
	// which of the three it could not read.
	r.iam.AddServiceAccount("proj-1234", credentialsSA, "credentials service")
	r.crm.SetPolicy("proj-1234")

	o, err := r.doctor(t)
	if err != nil {
		t.Fatalf("an info check must not fail doctor: %v", err)
	}
	c, ok := doctorCheckByID(o.Checks, "credentials-service-deployers")
	if !ok || c.OK || c.Severity != "info" {
		t.Fatalf("credentials-service-deployers = %+v (%+v)", c, o.Checks)
	}
	if !strings.Contains(c.Problem, "not read:") {
		t.Fatalf("the rig did not reach the unread state: %s", c.Problem)
	}
	if c.Class != doctorClassAudit {
		t.Errorf("a deployer read that failed is classed %q, want %q: an unread state is a counted finding", c.Class, doctorClassAudit)
	}
}

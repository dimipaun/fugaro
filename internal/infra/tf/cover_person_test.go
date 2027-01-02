package tf

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// The shared accounts signed-in people act as hold their own role's grants:
// the operators' what a project-wide launcher holds, the viewers' what a viewer
// holds, and neither anything of an admin or of the other project's twin.
func TestPersonAccountsHoldTheirRolesGrantsAlone(t *testing.T) {
	const (
		project = "google_project_iam_member"
		bucket  = "google_storage_bucket_iam_member"
		reg     = "google_artifact_registry_repository_iam_member"
		invoker = "google_cloud_run_v2_service_iam_member"
		view    = "google_logging_log_view_iam_member"
		account = "google_service_account_iam_member"
	)
	operator := "serviceAccount:" + PersonAccount(PersonOperatorAccountID, "proj-1")
	viewer := "serviceAccount:" + PersonAccount(PersonViewerAccountID, "proj-1")
	for _, c := range []struct {
		typ, role        string
		operator, viewer bool
	}{
		{project, "projects/proj-1/roles/fugaroLauncher", true, false},
		{project, "projects/proj-1/roles/" + ViewerRole, false, true},
		{project, "projects/proj-1/roles/" + BatchLauncherRole, true, false},
		{project, "roles/firebasedatabase.viewer", true, true},
		{project, "roles/datastore.viewer", true, true},
		{project, "roles/serviceusage.serviceUsageConsumer", true, true},
		{bucket, "roles/storage.objectUser", true, false},
		{bucket, "roles/storage.objectViewer", true, true},
		{reg, "roles/artifactregistry.reader", true, false},
		{invoker, "roles/run.invoker", true, false},
		{view, "roles/logging.viewAccessor", true, true},

		{project, "projects/proj-1/roles/fugaroBuildSubmitter", false, false},
		{project, "roles/firebasedatabase.admin", false, false},
		{project, "roles/secretmanager.secretAccessor", false, false},
		{project, DeployerTokenCreatorRole, false, false},
		{bucket, "roles/storage.objectAdmin", false, false},
		{reg, "roles/artifactregistry.writer", false, false},
		{account, DeployerTokenCreatorRole, false, false},
	} {
		for _, m := range []struct {
			member string
			want   bool
		}{
			{operator, c.operator},
			{viewer, c.viewer},
			{"serviceAccount:" + PersonAccount(PersonOperatorAccountID, "other-2"), false},
		} {
			after := map[string]any{"member": m.member, "role": c.role, "bucket": "fugaro-runs-proj-1"}
			if acct := grantAccountFor(c.typ, c.role, m.member); acct != "" {
				after["service_account_id"] = acct
			}
			withCondFor(after, c.typ, c.role, true)
			got := testCover.NotCovered(&Plan{ResourceChanges: []ResourceChange{rc(c.typ, after, map[string]any{}, "create")}}, nil)
			if (len(got) == 0) != m.want {
				t.Errorf("%s %s to %s: NotCovered = %q, covered want %v", c.typ, c.role, m.member, got, m.want)
			}
		}
	}

	wide := map[string]any{"member": operator, "role": "roles/storage.objectUser", "bucket": "fugaro-runs-proj-1",
		"condition": []any{map[string]any{"title": gcp.LauncherBucketConditionTitle, "expression": "true", "description": nil}}}
	if got := testCover.NotCovered(&Plan{ResourceChanges: []ResourceChange{rc(bucket, wide, map[string]any{}, "create")}}, nil); len(got) == 0 {
		t.Error("the operators' account writes the runs bucket under a condition that is not the launchers'")
	}
}

// The public service lends tokens of the two shared accounts and of no other,
// and the operators' account acts as no account.
func TestPersonAccountImpersonation(t *testing.T) {
	const typ = "google_service_account_iam_member"
	sa := func(id string) string {
		return "projects/proj-1/serviceAccounts/" + id + "@proj-1.iam.gserviceaccount.com"
	}
	mobile := "serviceAccount:" + MobileAccountID + "@proj-1.iam.gserviceaccount.com"
	operator := "serviceAccount:" + PersonAccount(PersonOperatorAccountID, "proj-1")
	viewer := "serviceAccount:" + PersonAccount(PersonViewerAccountID, "proj-1")
	const actAs = "roles/iam.serviceAccountUser"
	job := sa("fugaro-acme-web-01234567")
	for _, c := range []struct {
		what, member, role, on string
		covered                bool
	}{
		{"mint for the operators' account", mobile, DeployerTokenCreatorRole, sa(PersonOperatorAccountID), true},
		{"mint for the viewers' account", mobile, DeployerTokenCreatorRole, sa(PersonViewerAccountID), true},
		{"mint for the deployer", mobile, DeployerTokenCreatorRole, sa(DeployerAccountID), false},
		{"mint for a job account", mobile, DeployerTokenCreatorRole, job, false},
		{"mint in another project", mobile, DeployerTokenCreatorRole, "projects/other-2/serviceAccounts/" + PersonAccount(PersonOperatorAccountID, "other-2"), false},
		{"a person mints for the operators' account", "user:me@example.com", DeployerTokenCreatorRole, sa(PersonOperatorAccountID), false},
		{"the operators act as a job account", operator, actAs, job, false},
		{"the operators act as the preload account", operator, actAs, sa("fugaro-preload"), false},
		{"the operators act as the deployer", operator, actAs, sa(DeployerAccountID), false},
		{"the viewers act as a job account", viewer, actAs, job, false},
	} {
		got := testCover.NotCovered(&Plan{ResourceChanges: []ResourceChange{grantOnAccount(typ, c.member, c.role, c.on)}}, nil)
		if (len(got) == 0) != c.covered {
			t.Errorf("%s: NotCovered = %q, covered want %v", c.what, got, c.covered)
		}
	}
	after := map[string]any{"member": mobile, "role": DeployerTokenCreatorRole, "project": "proj-1"}
	if got := testCover.NotCovered(&Plan{ResourceChanges: []ResourceChange{rc("google_project_iam_member", after, map[string]any{}, "create")}}, nil); len(got) == 0 {
		t.Error("the public service may mint for every account of the project")
	}
}

// Each of the three calls the services it needs and no other of the installation.
func TestInvokerIsOnTheServicesTheAccountCalls(t *testing.T) {
	intake := "serviceAccount:" + IntakeAccountID + "@proj-1.iam.gserviceaccount.com"
	operator := "serviceAccount:" + PersonAccount(PersonOperatorAccountID, "proj-1")
	public := "serviceAccount:" + MobileAccountID + "@proj-1.iam.gserviceaccount.com"
	for _, c := range []struct {
		member, service string
		covered         bool
	}{
		{intake, "fugaro-credentials", true},
		{intake, "fugaro-intake", false},
		{intake, "fugaro-orchestrator", false},
		{public, "fugaro-credentials", true},
		{public, "fugaro-intake", false},
		{public, "fugaro-orchestrator", false},
		{operator, "fugaro-credentials", true},
		{operator, "fugaro-intake", true},
		{operator, "fugaro-orchestrator", false},
		{operator, "", false},
	} {
		after := map[string]any{"member": c.member, "role": "roles/run.invoker", "name": c.service}
		got := testCover.NotCovered(&Plan{ResourceChanges: []ResourceChange{rc("google_cloud_run_v2_service_iam_member", after, map[string]any{}, "create")}}, nil)
		if (len(got) == 0) != c.covered {
			t.Errorf("%s on %q: NotCovered = %q, covered want %v", c.member, c.service, got, c.covered)
		}
	}
}

// A computed role in a plan that also creates a custom role could be that role.
func TestPersonOperatorIsRefusedAComputedRole(t *testing.T) {
	role := customRole("fugaroJobRunner", "proj-1", []any{"run.jobs.run", "run.jobs.runWithOverrides"})
	ch := rc("google_project_iam_member", map[string]any{"member": "serviceAccount:" + PersonAccount(PersonOperatorAccountID, "proj-1")}, map[string]any{"role": true}, "create")
	if got := testCover.NotCovered(&Plan{ResourceChanges: []ResourceChange{role, ch}}, nil); len(got) == 0 {
		t.Error("a computed role to the signed-in operators' account is covered")
	}
}

package tf

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// The compute root's new grants and the roles behind them (BR5, D3102 as
// amended, R9). The root adds no resource TYPE — its two custom roles and its
// bindings are types the tables already carry — so what "covered" pins here is
// the shapes: the credentials service's account holds one read of a registered
// Batch job, BatchLinkJobRole, under the same Fugaro job-name condition the
// launchers' Batch Job Editor carries, and one read of the instance that job
// runs on, BatchLinkInstanceRole, which is the cross-check Check 830 named. A
// plan that moved either read to another principal, dropped the condition, or
// pinned the role as a computed name where the row requires the literal is
// refused.
func TestTheComputeRootsNewTypesAreCovered(t *testing.T) {
	c := Cover{Projects: []string{cjProject}, Region: cjRegion, Listed: []string{cbPerson}, Accounts: []string{ccRun}}
	const credentials = "serviceAccount:" + CredentialsAccountID + "@" + cjProject + ".iam.gserviceaccount.com"
	const jobRole = "projects/" + cjProject + "/roles/" + BatchLinkJobRole
	const instanceRole = "projects/" + cjProject + "/roles/" + BatchLinkInstanceRole
	// The two roles are in FugaroRoles, with exactly the one permission the
	// acceptance names each. TestRolePinsAreTheModules holds this table against
	// the module's own list, so both have to be widened together; this fails on
	// the widened pair, which is the step a role that grew a second permission
	// would otherwise ride through.
	for _, tc := range []struct{ id, perm string }{
		{BatchLinkJobRole, "batch.jobs.get"},
		{BatchLinkInstanceRole, "compute.instances.get"},
	} {
		if !slices.Contains(FugaroRoles, tc.id) {
			t.Errorf("role %s is not in FugaroRoles: the root's custom roles are covered by that list", tc.id)
		}
		if got := RolePermissions[tc.id]; len(got) != 1 || got[0] != tc.perm {
			t.Errorf("RolePermissions[%s] = %v, want exactly [%s]", tc.id, got, tc.perm)
		}
	}

	link := func(role, member string, conds []any) ResourceChange {
		return grantChange("module.compute.google_project_iam_member.link", "google_project_iam_member",
			map[string]any{"project": cjProject, "role": role, "member": member, "condition": conds})
	}
	otherRegion := jobsCond(gcp.LauncherJobsConditionTitle, gcp.LauncherJobsConditionDescription, gcp.LauncherJobsCondition(cjProject, "us-west1"))
	otherTitle := jobsCond("fugaro-jobs", gcp.LauncherJobsConditionDescription, gcp.LauncherJobsCondition(cjProject, cjRegion))
	for _, tc := range []struct {
		name    string
		rc      ResourceChange
		covered bool
	}{
		{"the job read under the module's condition", link(jobRole, credentials, []any{ccRight()}), true},
		{"the instance read", link(instanceRole, credentials, []any{}), true},
		// A condition can only narrow a read, so the module writes none on the
		// instance read and one on it is not a widening the row has to refuse.
		{"the instance read under a condition", link(instanceRole, credentials, []any{ccRight()}), true},
		{"the job read with no condition", link(jobRole, credentials, []any{}), false},
		{"the job read under another region's condition", link(jobRole, credentials, []any{otherRegion}), false},
		{"the job read under a condition of another title", link(jobRole, credentials, []any{otherTitle}), false},
		{"the job read to a launcher", link(jobRole, cbPerson, []any{ccRight()}), false},
		{"the job read to a run account", link(jobRole, ccRun, []any{ccRight()}), false},
		{"the instance read to a run account", link(instanceRole, ccRun, []any{}), false},
		{"the job read to the service's account in another project", link(jobRole, "serviceAccount:"+CredentialsAccountID+"@proj-other.iam.gserviceaccount.com", []any{ccRight()}), false},
		{"a role the installation does not pin, to the service's account", link("projects/"+cjProject+"/roles/fugaroEverything", credentials, []any{ccRight()}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.covered && len(c.NotCovered(&Plan{ResourceChanges: []ResourceChange{tc.rc}}, nil)) != 0 {
				t.Fatal("refused, want covered")
			}
			if !tc.covered && len(c.NotCovered(&Plan{ResourceChanges: []ResourceChange{tc.rc}}, nil)) == 0 {
				t.Fatal("covered, want refused")
			}
		})
	}

	// The shape the module must NOT write: role = the custom role resource's own
	// name attribute, which is computed. checkGrant refuses a computed role to
	// this account outright, which is why modules/compute/iam.tf pins the id in
	// the literal projects/<project>/roles/<id> form instead.
	ch := rc("google_project_iam_member", map[string]any{"project": cjProject, "member": credentials, "condition": []any{ccRight()}},
		map[string]any{"role": true}, "create")
	if got := c.NotCovered(&Plan{ResourceChanges: []ResourceChange{customRole(BatchLinkJobRole, cjProject, []any{"batch.jobs.get"}), ch}}, nil); len(got) == 0 {
		t.Error("a computed role for the link's read is covered: the module writes the role id as a literal, and a computed role to this account is refused")
	}
}

// R16's withdrawal is the compute root applied with skip_batch_grants on: the
// plan removes the link's two bindings, everything the root was fed for the
// SHARED project job accounts — their own Batch grant and the launchers' actAs
// on them — and nothing else. Every one of those removals is ClassRecreatable,
// so the guard admits the plan; a destroy of a data-bearing object beside them
// is still refused, as is a person's own project grant and an actAs on an
// account Fugaro did not make for a job.
func TestALinkGrantRemovalIsAllowed(t *testing.T) {
	const credentials = "serviceAccount:" + CredentialsAccountID + "@" + cjProject + ".iam.gserviceaccount.com"
	// A SHARED project job account: the ID is the one the installation derives
	// for a project job (gcp.ProjectServiceAccountID), the shape the module's
	// own job account regex reads.
	const projectJob = "fugaro-p-standard-github-1a2b3c4d"
	const shared = "serviceAccount:" + projectJob + "@" + cjProject + ".iam.gserviceaccount.com"
	// actAs on an account, as the provider's state carries it: the account's own
	// resource name, which is the form the modules write and the form a fixture
	// state holds (internal/infra/tf/testdata/golden/repo-scope-move.plan.json).
	actAs := func(member, account string) map[string]any {
		return map[string]any{"role": "roles/iam.serviceAccountUser", "member": member,
			"service_account_id": "projects/" + cjProject + "/serviceAccounts/" + account + "@" + cjProject + ".iam.gserviceaccount.com"}
	}
	withdrawal := &Plan{ResourceChanges: []ResourceChange{
		removal("google_project_iam_member", map[string]any{"project": cjProject, "member": credentials,
			"role": "projects/" + cjProject + "/roles/" + BatchLinkJobRole, "condition": []any{ccRight()}}),
		removal("google_project_iam_member", map[string]any{"project": cjProject, "member": credentials,
			"role": "projects/" + cjProject + "/roles/" + BatchLinkInstanceRole}),
		removal("google_project_iam_member", map[string]any{"project": cjProject, "role": "roles/batch.agentReporter", "member": shared}),
		removal("google_service_account_iam_member", actAs(cbPerson, projectJob)),
	}}
	for _, rc := range withdrawal.ResourceChanges {
		if got := RemovalClass(rc, nil); got != ClassRecreatable {
			t.Errorf("RemovalClass(%s) = %s, want %s: R16's withdrawal removes it, so leaving it irreplaceable would make opting out unreachable",
				rc.Address, got, ClassRecreatable)
		}
	}
	if RefusesAnIrreplaceableRemoval(withdrawal, RemovalFacts{}) {
		t.Error("the withdrawal R16 applies this root with is refused")
	}

	// The rule reads the ACCOUNT and not the list, so the same row on a
	// per-repository account is admitted too: which rows the withdrawal removes
	// is the module's decision (project_job_accounts), never this file's.
	if got := RemovalClass(removal("google_service_account_iam_member", actAs(cbPerson, "fugaro-acme-web-7f3a1b20")), nil); got != ClassRecreatable {
		t.Errorf("RemovalClass of a launcher's actAs on a per-repository job account = %s, want %s: the rule is the account's shape", got, ClassRecreatable)
	}
	// Nor is the MEMBER this row's business: the module writes it as the cross
	// product of var.launchers and var.run_accounts, so a launcher list holding
	// a group or a domain writes these rows too and the withdrawal removes them
	// the same way. A record of the launcher's removal changes nothing either.
	for _, member := range []string{cbPerson, "group:launchers@example.com", "domain:example.com"} {
		if got := RemovalClass(removal("google_service_account_iam_member", actAs(member, projectJob)), []string{cbPerson}); got != ClassRecreatable {
			t.Errorf("RemovalClass of %s's actAs on a shared project job account = %s, want %s: the row is the module's own cross product, and the member is not what decides it", member, got, ClassRecreatable)
		}
	}

	// What still refuses. A data-bearing object beside the withdrawal's grants is
	// D1551's refusal, and the guard's own rule says so.
	if !RefusesRemovalType("google_apikeys_key") {
		t.Error("a data-bearing type is no longer refused by RefusesRemovalType")
	}
	if !RefusesAnIrreplaceableRemoval(&Plan{ResourceChanges: []ResourceChange{removal("google_apikeys_key", map[string]any{"project": cjProject})}}, RemovalFacts{}) {
		t.Error("a destroy of a data-bearing object is admitted beside the withdrawal's grants")
	}
	for _, tc := range []struct {
		name string
		rc   ResourceChange
	}{
		// A launcher taken off var.launchers loses this row too, and it is a
		// project grant naming a person: membership (D3454).
		{"a de-listed launcher's Batch Job Editor", removal("google_project_iam_member", map[string]any{"project": cjProject, "role": "roles/batch.jobsEditor", "member": cbPerson})},
		// The preload account is a fixed FugaroAccounts ID, not a job account, so
		// an operator's actAs on it keeps refusing.
		{"an operator's actAs on the preload account", removal("google_service_account_iam_member", actAs(cbPerson, "fugaro-preload"))},
		// The role half is actAs and nothing else: a launcher's token creator on
		// the same account is a person's grant on it and keeps refusing.
		{"a token creator on a job account", removal("google_service_account_iam_member", map[string]any{"role": "roles/iam.serviceAccountTokenCreator",
			"member": cbPerson, "service_account_id": "projects/" + cjProject + "/serviceAccounts/" + projectJob + "@" + cjProject + ".iam.gserviceaccount.com"})},
		// A service_account_id that is not the account's own resource name names
		// no account this rule can read, so it is refused rather than guessed at.
		{"an actAs whose account is written in another form", removal("google_service_account_iam_member", map[string]any{"role": "roles/iam.serviceAccountUser",
			"member": cbPerson, "service_account_id": "projects/" + cjProject + "/serviceAccounts/" + projectJob})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RemovalClass(tc.rc, nil); got != ClassIrreplaceable {
				t.Errorf("RemovalClass = %s, want %s", got, ClassIrreplaceable)
			}
		})
	}
}

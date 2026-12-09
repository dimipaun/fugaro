package tf

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// TestCatalogRepositoryChangeIsNoPlan: a repository added to a project's
// catalog (D3812) changes the ASSIGNMENT and nothing else — no resource is
// created, deleted or replaced, and the only in-place updates the plan holds
// are the two jobs' own environment (the catalog check's spec and the reports
// job's repository list), which is where a repository's arrival has to land:
// the jobs read the list, and no IAM resource is keyed by it any more.
//
// Until D3812 the same plan created the added repository's records grant — one
// per repository, for the catalog check job — which is the red step this test
// is the green half of. What the plan carries instead is the ONE records grant
// that job holds for every repository at once, under the project's own
// condition and titled with its account, read back below and covered, so a plan
// that stopped being the project's own shape fails here rather than passing as
// a plan with nothing in it. The same account under any other condition is
// refused (TestCatalogCheckRecordsGrant).
//
// The plan is the real one scripts/gen-golden-plans.sh makes from the state one
// repository earlier (and one null_resource create), which is why the marker's
// object is an update as well: its hashes are unknown in the plan that state
// was derived from, and that is an artifact of the fixture and not of this
// change.
func TestCatalogRepositoryChangeIsNoPlan(t *testing.T) {
	p := goldenPlan(t, "installation-catalog-add-repo")
	var updates []string
	for _, rc := range p.ResourceChanges {
		for _, action := range rc.Change.Actions {
			switch action {
			case "no-op":
			case "update":
				updates = append(updates, rc.Address)
			default:
				t.Errorf("adding a repository to the catalog plans %v at %s: the catalog's records are the project's own, so no resource follows the assignment (D3812)", rc.Change.Actions, rc.Address)
			}
		}
	}
	slices.Sort(updates)
	want := []string{
		"module.installation.google_cloud_run_v2_job.catalog_check[0]",
		"module.installation.google_cloud_run_v2_job.reports[0]",
		"module.installation.google_storage_bucket_object.project_marker",
	}
	if !slices.Equal(updates, want) {
		t.Errorf("the plan's in-place updates are %v, want the two jobs' own environment and the fixture's marker", updates)
	}

	// The fixture really is one repository more: the added one is in the
	// catalog check job's spec, so the plan above is the change this test
	// claims to be about and not a plan of nothing.
	var checkJob ResourceChange
	for _, rc := range p.ResourceChanges {
		if rc.Address == "module.installation.google_cloud_run_v2_job.catalog_check[0]" {
			checkJob = rc
		}
	}
	plain, _ := jobEnvOf(t, checkJob)
	const added = "acme-late-7c82866902f76b76"
	if !strings.Contains(plain["FUGARO_CATALOG_CHECK_SPEC"], added) {
		t.Errorf("the catalog check job's spec does not carry the added repository %s, so this plan is not the one-repository-more fixture: %s", added, plain["FUGARO_CATALOG_CHECK_SPEC"])
	}

	// The one records grant the catalog check job holds, at the project's own
	// condition: one resource for the whole catalog, which is what makes the
	// plan above empty of creates.
	const rows = "module.installation.google_storage_bucket_iam_member.catalog_check_records"
	var grants []ResourceChange
	for _, rc := range p.ResourceChanges {
		if strings.HasPrefix(rc.Address, rows) {
			grants = append(grants, rc)
		}
	}
	if len(grants) != 1 || grants[0].Address != rows+"[0]" {
		var got []string
		for _, rc := range grants {
			got = append(got, rc.Address)
		}
		t.Fatalf("the plan holds the records grants %v, want the one project-wide grant %s[0]", got, rows)
	}
	rc := grants[0]
	if !slices.Equal(rc.Change.Actions, []string{"no-op"}) {
		t.Errorf("the project-wide records grant is %v, want the no-op a plan of the state one repository earlier writes", rc.Change.Actions)
	}
	if got, want := str(rc.Change.After["member"]), "serviceAccount:"+CatalogCheckAccountID+"@proj-1234.iam.gserviceaccount.com"; got != want {
		t.Errorf("the records grant is for %q, want %q", got, want)
	}
	if got := str(rc.Change.After["role"]); got != "roles/storage.objectUser" {
		t.Errorf("the records grant's role is %q, want roles/storage.objectUser: the job reads a record and writes its check beside it", got)
	}
	conds := objects(rc.Change.After["condition"])
	if len(conds) != 1 {
		t.Fatalf("the records grant carries %d conditions, want the project's own one", len(conds))
	}
	const bucket = "fugaro-runs-proj-1234"
	if got, want := str(conds[0]["title"]), gcp.CatalogRepositoryRecordsConditionTitlePrefix+CatalogCheckAccountID; got != want {
		t.Errorf("the records grant's condition title is %q, want %q", got, want)
	}
	if got, want := str(conds[0]["expression"]), CatalogCheckRecordsCondition(bucket); got != want {
		t.Errorf("the records grant's condition is %q, want %q", got, want)
	}

	if got := goldenCover().NotCovered(p, nil); len(got) != 0 {
		t.Fatalf("a real plan that adds a repository to an installation that already has the catalog check job is not covered: %q", got)
	}
}

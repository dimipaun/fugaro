package tf

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The tests of D1545's audit-only split (docs/no-prompt-policy/reconciliation.md,
// plan T9): the managed gate stops refusing a plan for its CONTENT and records
// and warns instead, while the integrity refusals of D1549 and the type rule of
// D1551 stay. TestEveryAllowedTypeIsClassifiedDataBearingOrNot is D1551's table
// (cover.go), TestAnUnclassifiedTypeRefusesDelete is the delete rule the guard
// reads (guard.go), and TestNotCoveredSplitTellsIntegrityFromContent is the
// cover's own two kinds (managed_cover.go).

// TestEveryAllowedTypeIsClassifiedDataBearingOrNot holds D1551's classification:
// every entry of allowedTypes is decided — data-bearing or not — so a type
// added to the list later cannot pass unclassified, the two tables neither
// overlap nor name a type outside allowedTypes, and the data-bearing names are
// exactly D1551's list plus the one type a later task added to it on purpose
// (the consumer's signing key, mobile-identity-pairing J6; O17).
func TestEveryAllowedTypeIsClassifiedDataBearingOrNot(t *testing.T) {
	for typ := range allowedTypes {
		bearing, classified := DataBearingType(typ)
		if !classified {
			t.Errorf("%s is in allowedTypes and in neither classification table: D1551 requires every type decided, and an undecided type refuses every delete or replace", typ)
			continue
		}
		if want := dataBearingTypes[typ]; bearing != want {
			t.Errorf("DataBearingType(%s) = %v, want %v", typ, bearing, want)
		}
	}
	for typ := range dataBearingTypes {
		if !allowedTypes[typ] {
			t.Errorf("dataBearingTypes names %s, which is not in allowedTypes", typ)
		}
	}
	for typ := range nonDataBearingTypes {
		if !allowedTypes[typ] {
			t.Errorf("nonDataBearingTypes names %s, which is not in allowedTypes", typ)
		}
		if dataBearingTypes[typ] {
			t.Errorf("%s is in both classification tables", typ)
		}
	}
	// D1551's nine, written out: the failure names the type if the table drifts
	// from the ruling.
	wantBearing := []string{
		"google_apikeys_key",
		"google_artifact_registry_repository",
		"google_firebase_database_instance",
		// The consumer's signing key (mobile-identity-pairing plan task J6;
		// O17): the private half every paired phone's pinned public key
		// corresponds to, so a delete or a replace destroys the identity the
		// installation signs with and every phone stops verifying, silently.
		"google_kms_crypto_key",
		"google_logging_log_view",
		"google_logging_project_bucket_config",
		"google_secret_manager_secret",
		"google_service_account",
		"google_storage_bucket",
		"google_storage_bucket_object",
	}
	if got := slices.Sorted(maps.Keys(dataBearingTypes)); !slices.Equal(got, wantBearing) {
		t.Errorf("the data-bearing types are %v, want D1551's nine plus J6's key:\n%v", got, wantBearing)
	}
	if got, want := len(dataBearingTypes), 10; got != want {
		t.Errorf("data-bearing types = %d, want %d", got, want)
	}
	if got, want := len(nonDataBearingTypes), 25; got != want {
		t.Errorf("non-data-bearing types = %d, want %d", got, want)
	}
	if got, want := len(dataBearingTypes)+len(nonDataBearingTypes), len(allowedTypes); got != want {
		t.Errorf("the two tables hold %d types, want all %d of allowedTypes", got, want)
	}
}

// TestAnUnclassifiedTypeRefusesDelete is D1551's delete rule as the managed
// apply's guard reads it, which is D3430's class since DG1a: a delete of a type
// nobody has classified refuses — the fail-closed direction, and the one D1551
// and D3430 agree on — and so does a delete of any irreplaceable type. A
// recreatable removal needs no entry of any list and is admitted, which is what
// the same test asserts for the two types the two rulings disagree about (a
// data-bearing registry repository, a data-bearing service account).
func TestAnUnclassifiedTypeRefusesDelete(t *testing.T) {
	deletePlan := func(typ string) *Plan {
		return &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{{
			Address: "module.managed." + typ + ".this", Mode: "managed", Type: typ,
			ProviderName: "registry.terraform.io/hashicorp/google",
			Change:       Change{Actions: []string{"delete"}, Before: map[string]any{"name": "x"}},
		}}}
	}
	// A type no row names: D1551's "a type added later", which refuses until
	// somebody classifies it. The guard below fails loudly if this name is ever
	// classified, so the fixture cannot silently stop exercising the
	// unclassified case.
	const unclassified = "google_firestore_database"
	if _, classified := DataBearingType(unclassified); classified {
		t.Fatalf("%s is classified now, so it no longer exercises the unclassified case: pick a type still in neither table", unclassified)
	}
	if refused, warned := GuardManaged(deletePlan(unclassified), RemovalFacts{}, nil); len(refused) != 1 || len(warned) != 0 {
		t.Errorf("a delete of the unclassified %s gives refused %v, warned %v, want one refusal and no warning", unclassified, refused, warned)
	} else if !strings.Contains(refused[0], irreplaceableRemovalReason) {
		t.Errorf("the refusal %q does not carry the class's own sentence %q", refused, irreplaceableRemovalReason)
	}
	// An irreplaceable type: the delete refuses the same way, whatever its
	// bearing column says (D3430's list, and not D1551's).
	for _, typ := range []string{"google_storage_bucket", "google_secret_manager_secret"} {
		if refused, warned := GuardManaged(deletePlan(typ), RemovalFacts{}, nil); len(refused) != 1 || len(warned) != 0 {
			t.Errorf("a delete of %s gives refused %v, warned %v, want one refusal and no warning", typ, refused, warned)
		}
	}
	// And a recreatable removal — one of a data-bearing type as well, which is
	// the disagreement D3430 settles — passes with no list and no warning.
	for _, typ := range []string{"google_project_service", "google_artifact_registry_repository", "google_service_account"} {
		if refused, warned := GuardManaged(deletePlan(typ), RemovalFacts{}, nil); len(refused) != 0 || len(warned) != 0 {
			t.Errorf("a delete of the recreatable %s gives refused %v, warned %v, want both empty: nothing admits this but the class", typ, refused, warned)
		}
	}
}

// TestTheManagedGuardJudgesARemovalByItsClass is the guard's half of D3427:
// GuardManaged is rule 1 (removalRefusal) and nothing else — it takes no list
// of any kind, so a recreatable removal is admitted because nothing needs
// admitting and an irreplaceable one is refused because an apply cannot put the
// object back. The one address list it does read is Spec.Upgrade's, and it is
// read before the class: a replace `fugaro update` makes of a grant an earlier
// release wrote is admitted although its removed half is irreplaceable by
// member.
func TestTheManagedGuardJudgesARemovalByItsClass(t *testing.T) {
	job := managedPlan(destroyed(managedKeptFixture["google_cloud_run_v2_job"]))
	bucket := managedPlan(destroyed(managedKeptFixture["google_storage_bucket"]))
	for name, tc := range map[string]struct {
		p    *Plan
		want string // "" when the guard admits the removal
	}{
		"a recreatable job, no list":       {job, ""},
		"an irreplaceable bucket, no list": {bucket, irreplaceableRemovalReason},
	} {
		t.Run(name, func(t *testing.T) {
			refused, warned := GuardManaged(tc.p, RemovalFacts{}, nil)
			if tc.want == "" {
				if len(refused) != 0 || len(warned) != 0 {
					t.Fatalf("the guard gives refused %v, warned %v, want it admitted: the class is the whole rule", refused, warned)
				}
				return
			}
			if len(refused) != 1 || len(warned) != 0 || !strings.Contains(refused[0], tc.want) {
				t.Fatalf("the guard gives refused %v, warned %v, want one refusal naming %q", refused, warned, tc.want)
			}
		})
	}
	// The same two plans with the guard's own addresses list: an address named
	// there is admitted before rule 1 reads the class, which is
	// Spec.Upgrade's own use of it (a replace `fugaro update` makes of a grant
	// an earlier release wrote), and it is not a delete list.
	if refused, _ := GuardManaged(bucket, RemovalFacts{}, []string{bucket.ResourceChanges[0].Address}); len(refused) != 0 {
		t.Errorf("a removal at an address the caller named gives %q, want it admitted: the addresses list is read before the class", refused)
	}
}

// TestNotCoveredSplitTellsIntegrityFromContent is D1545's split at the cover:
// the type table and the grant table are content (recorded and warned), while
// the managed configuration rule, the mode rule and the provider rule are
// integrity (still refused). Each item is unchanged — NotCovered returns the
// same ones — and the two halves hold them, so a reader parses either the way
// it parses a refusal.
func TestNotCoveredSplitTellsIntegrityFromContent(t *testing.T) {
	// A provisioner is the managed configuration rule (D1549 by name).
	provisioner := managedPlan(mrc("google_storage_bucket", map[string]any{"name": ManagedPrefix + "bucket"}))
	provisioner.Configuration.RootModule.Resources = []ConfigResource{{Address: "google_storage_bucket.this",
		Mode: "managed", Type: "google_storage_bucket", Provisioners: []json.RawMessage{json.RawMessage(`{"type":"local-exec"}`)}}}
	// A data source and a foreign provider are the change's own mode and
	// provider rules.
	dataMode := managedPlan(mrc("google_storage_bucket", map[string]any{"name": ManagedPrefix + "bucket"}))
	dataMode.ResourceChanges[0].Mode = "data"
	foreign := managedPlan(mrc("google_storage_bucket", map[string]any{"name": ManagedPrefix + "bucket"}))
	foreign.ResourceChanges[0].ProviderName = "registry.terraform.io/hashicorp/aws"
	// The rest of the resource chain, one fixture each: every rule of it below
	// the type table is D1549's, so each of these is integrity whatever the
	// change's actions are, and a mutation that made one content — a warning the
	// plan then applies — has to fail a test (the table below is what fails it).
	authoritativeIAM := managedPlan(mrc("google_storage_bucket_iam_binding",
		map[string]any{"bucket": ManagedPrefix + "bucket"}))
	serviceKey := managedPlan(mrc("google_service_account_key", nil))
	billing := managedPlan(mrc("google_billing_budget", map[string]any{"billing_account": "billingAccounts/CCCC-DDDD"}))
	// managedResource's name rule: a kept type whose own name is not the
	// managed project's.
	outsidePrefix := managedPlan(mrc("google_cloud_run_v2_job", map[string]any{"name": "fugaro-coordinator"}))
	// managedProject: a well-named resource that lands in another project.
	otherProject := managedPlan(mrc("google_storage_bucket", map[string]any{"name": ManagedPrefix + "bucket", "project": "other"}))
	// The import rules, which read the plan's importing block rather than its
	// views: an ID outside this run's projects.
	imported := mrc("google_storage_bucket", map[string]any{"name": ManagedPrefix + "bucket"})
	imported.Change.Importing = &Importing{ID: "other-project/fugaro-bucket"}
	foreignImport := managedPlan(imported)
	// The type table's content arm does not end the chain (notCoveredResource):
	// an off-table type is warned about AND the rules below the table still run,
	// so a type the managed list does not carry is no way past the project and
	// import rules. google_compute_instance is on neither list, which is what
	// makes these rows the type table's own arm.
	const offTable = "google_compute_instance"
	if managedTypes[offTable] {
		t.Fatalf("%s is on the managed list, so these rows no longer exercise the type table's content arm", offTable)
	}
	offTableProject := managedPlan(mrc(offTable, map[string]any{"name": "vm-1", "project": "other"}))
	offTableImported := mrc(offTable, map[string]any{"name": "vm-1"})
	offTableImported.Change.Importing = &Importing{ID: "other-project/vm-1"}

	for _, tc := range []struct {
		name, half, want string
		plan             *Plan
	}{
		{"a provisioner", "integrity", "a provisioner", provisioner},
		{"a data source", "integrity", "a data source", dataMode},
		{"a foreign provider", "integrity", "registry.terraform.io/hashicorp/aws", foreign},
		{"an authoritative IAM resource", "integrity", "an authoritative IAM resource", authoritativeIAM},
		{"a service account key", "integrity", "a service account key", serviceKey},
		{"a billing account the review did not show", "integrity", "billing account CCCC-DDDD", billing},
		{"a name outside the managed prefix", "integrity", `"fugaro-coordinator", outside the managed prefix`, outsidePrefix},
		{"a resource in another project", "integrity", "in project other, which is not this run's", otherProject},
		{"an import outside this run's projects", "integrity", "which is not in the managed project's projects", foreignImport},
		{"an off-table type in another project", "integrity", "in project other, which is not this run's", offTableProject},
		{"an off-table type taking over another project's object", "integrity", "which is not in the managed project's projects",
			managedPlan(offTableImported)},
		{"a dropped type", "content", "allowlist leaves out", managedPlan(mrc("google_logging_project_sink", nil))},
		{"a grant the table does not make", "content", "basic role", managedPlan(mrc("google_storage_bucket_iam_member",
			map[string]any{"bucket": ManagedPrefix + "bucket", "member": "serviceAccount:" + managedAccount, "role": "roles/owner"}))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contains := func(items []string) bool {
				return slices.ContainsFunc(items, func(s string) bool { return strings.Contains(s, tc.want) })
			}
			c := managedTestCover()
			integrity, content := c.NotCoveredSplit(tc.plan, nil)
			half, other := integrity, content
			if tc.half == "content" {
				half, other = content, integrity
			}
			if !contains(half) {
				t.Errorf("%s: %s holds %q, want an item naming %q", tc.name, tc.half, half, tc.want)
			}
			if contains(other) {
				t.Errorf("%s: the %q item is in the wrong half (%v)", tc.name, tc.want, other)
			}
			// The halves partition NotCovered's own items — the same walk,
			// only told apart.
			if got, want := len(c.NotCovered(tc.plan, nil)), len(integrity)+len(content); got != want {
				t.Errorf("%s: NotCovered holds %d items, the split holds %d", tc.name, got, want)
			}
		})
	}
}

// TestAnOffTableTypeInTheInstallationCoverDoesNotEndTheWalk is the same arm at
// the installation cover (Cover.notCoveredSplit): a type the installation's
// modules do not carry is warned about, and the rules below the type table —
// the two import rules and attributes' own project rule — still judge the
// resource, which is what makes an unknown type no way past them. The halves
// partition the one walk either way.
func TestAnOffTableTypeInTheInstallationCoverDoesNotEndTheWalk(t *testing.T) {
	const offTable = "google_compute_instance"
	if allowedTypes[offTable] {
		t.Fatalf("%s is in the installation's tables, so this test no longer exercises the type table's content arm", offTable)
	}
	inAnotherProject := rc(offTable, map[string]any{"name": "vm-1", "project": "other"}, map[string]any{}, "create")
	takenOver := rc(offTable, map[string]any{"name": "vm-1"}, map[string]any{}, "create")
	takenOver.Change.Importing = &Importing{ID: "other-project/vm-1"}
	for _, tc := range []struct {
		name, want string
		change     ResourceChange
	}{
		{"an off-table type in another project", "in project other, which is not this run's", inAnotherProject},
		{"an off-table type taking over another project's object", "which is not in this run's projects", takenOver},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{tc.change}}
			integrity, content := testCover.NotCoveredSplit(p, nil)
			contains := func(items []string) bool {
				return slices.ContainsFunc(items, func(s string) bool { return strings.Contains(s, tc.want) })
			}
			// The type table's own item is CONTENT, whatever the deeper rule is:
			// an off-table type is a warning, not a refusal, on its own.
			if !slices.ContainsFunc(content, func(s string) bool {
				return strings.Contains(s, "a resource type outside the installation's modules")
			}) {
				t.Errorf("%s: content holds %q, want the type table's own item", tc.name, content)
			}
			// And the deeper rule is INTEGRITY — D1549's — written beside it.
			if !contains(integrity) {
				t.Errorf("%s: integrity holds %q, want an item naming %q", tc.name, integrity, tc.want)
			}
			if contains(content) {
				t.Errorf("%s: the %q item is in the wrong half (%v)", tc.name, tc.want, content)
			}
			if got, want := len(testCover.NotCovered(p, nil)), len(integrity)+len(content); got != want {
				t.Errorf("%s: NotCovered holds %d items, the split holds %d", tc.name, got, want)
			}
			if got, want := len(integrity)+len(content), 2; got != want {
				t.Errorf("%s: the walk answers %d times, want %d: the type table's warning and the rule below it", tc.name, got, want)
			}
		})
	}
}

// TestAReplaceIsJudgedOnWhatItCreates is the hole D1545's own arm opens if the
// removal half is the whole of what a replace is told: the delete of a
// classified, non-data-bearing type is content — recorded and warned — and the
// resource the replace CREATES has to be judged exactly as a create is, or a
// replace would be a way past every rule D1549 keeps refusing. Every case below
// is a plan whose create half the same cover refuses (TestCoverNotCovered
// carries each as a create) and that a walk stopping at the removal only warns
// about, which is what a managed project would then apply.
func TestAReplaceIsJudgedOnWhatItCreates(t *testing.T) {
	// replaced turns a change a test built as a create into the replace of the
	// same resource: the object it removes is in before, the one it creates in
	// after.
	replaced := func(rc ResourceChange) ResourceChange {
		rc.Change.Actions = []string{"delete", "create"}
		rc.Change.Before = map[string]any{"name": "fugaro-something"}
		return rc
	}
	for _, tc := range []struct {
		name, want string
		change     ResourceChange
	}{
		{"a scheduler pointed at another host", "attacker.example",
			replaced(sched("https://attacker.example/v2/projects/proj-1/locations/us-east5/jobs/j:run", "fugaro-scheduler@proj-1.iam.gserviceaccount.com"))},
		{"a custom role that grants the world", "changes a custom role's permissions",
			replaced(customRole("fugaroJobRunner", "proj-1", []any{"storage.objects.get"}))},
		{"an image from somewhere else", "evil.example",
			replaced(job("evil.example/x/y:1", nil, nil))},
		{"a sink moved to another project", "not this run's",
			replaced(rc("google_logging_project_sink", map[string]any{"project": "other",
				"destination": "logging.googleapis.com/projects/proj-1/locations/global/buckets/fugaro"}, map[string]any{}, "create"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Fail loudly if the fixture stops being the arm this is about: a
			// type D1551 protects refuses the removal itself, and the walk would
			// then never reach the checks below for a reason of its own.
			if !removalContent(tc.change) {
				t.Fatalf("%s is not a replace of a classified, non-data-bearing type, so it no longer exercises this arm", tc.change.Type)
			}
			p := &Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{tc.change}}
			integrity, content := testCover.NotCoveredSplit(p, nil)
			if len(integrity) != 1 || !strings.Contains(integrity[0], tc.want) {
				t.Errorf("the replace gives integrity %q, want one refusal naming %q: what a replace creates is judged as a create is", integrity, tc.want)
			}
			// And the removal half is still D1545's: the warning is what the
			// session reads and the record holds for the delete the same change
			// carries.
			if len(content) != 1 || !strings.Contains(content[0], "actions delete, create") {
				t.Errorf("the replace gives content %q, want the removal kept as one warning", content)
			}
			if got, want := len(testCover.NotCovered(p, nil)), len(integrity)+len(content); got != want {
				t.Errorf("NotCovered holds %d items, the split holds %d: the halves are the whole answer", got, want)
			}

			// The same resource DELETED and not replaced is judged on what it
			// REMOVES: a delete creates nothing, so terraform writes the object
			// in before and null in after, and the walk below reads that view
			// (removed) rather than an empty after. The case's own bad view is
			// moved into before, which is what makes the two halves of one
			// resource answer the same way — a removal warned about and the
			// resource it takes away refused for the same reason a create of it
			// would be.
			gone := tc.change
			gone.Change.Actions = []string{"delete"}
			gone.Change.Before = tc.change.Change.After
			gone.Change.After = nil
			gone.Change.AfterUnknown = nil
			integrity, content = testCover.NotCoveredSplit(&Plan{FormatVersion: "1.2", ResourceChanges: []ResourceChange{gone}}, nil)
			if len(integrity) != 1 || !strings.Contains(integrity[0], tc.want) {
				t.Errorf("the delete gives integrity %q, want one refusal of the removed view naming %q: a removal is not a way past the rules below it", integrity, tc.want)
			}
			if len(content) != 1 || !strings.Contains(content[0], "actions delete") {
				t.Errorf("the delete gives content %q, want one warning for the removal", content)
			}
		})
	}
}

// TestARemovalRuleOneAdmitsIsJudgedOnItsResource is the hole D1545's own arm
// opens if the walk ends at an admitted removal: the resource chain below it —
// what the change CREATES and what it REMOVES — must still judge the change, or
// a recreatable removal becomes the way past every rule notCoveredResource
// keeps. Rule 1 admits the removals below (a recreatable job, and one whose
// action_reason the delete rule does not know, which is D1545's one remaining
// removal warning), and every case has a resource rule with something to
// refuse: a resource in another project, a name outside the managed prefix.
func TestARemovalRuleOneAdmitsIsJudgedOnItsResource(t *testing.T) {
	// The fixture is a kept resource of a recreatable type, so rule 1 admits its
	// removal and the walk goes on to the resource. replaced removes it from
	// where the fixture has it and creates it in somebody else's project: the
	// resource rule the created half must reach is managedProject.
	job := managedKeptFixture["google_cloud_run_v2_job"]
	if RemovalClass(destroyed(job), nil) != ClassRecreatable {
		t.Fatalf("%s is not recreatable, so this fixture no longer exercises a removal rule 1 admits", job.Type)
	}
	replaced := func() ResourceChange {
		rc := job
		rc.Change.Actions = []string{"delete", "create"}
		rc.Change.Before = map[string]any{"name": ManagedPrefix + "job"}
		rc.Change.After = maps.Clone(job.Change.After)
		rc.Change.After["project"] = "somebody-elses-project"
		return rc
	}
	for _, tc := range []struct {
		name string
		// reason is the action_reason the plan carries, and warns is whether
		// the delete rule's own unknown-reason warning is expected beside the
		// refusal.
		reason string
		warns  bool
	}{
		{"a replace terraform reported as it always does", "replace_because_cannot_update", false},
		{"an action_reason the rule does not know", "something_the_rule_never_heard_of", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rc := replaced()
			rc.ActionReason = tc.reason
			c := managedTestCover()
			integrity, content := c.NotCoveredSplit(managedPlan(rc), nil)
			if len(integrity) != 1 || !strings.Contains(integrity[0], "not this run's") {
				t.Errorf("%s gives integrity %q, want one refusal of the resource the replace creates", tc.name, integrity)
			}
			if tc.warns {
				if len(content) != 1 || !strings.Contains(content[0], "does not know") {
					t.Errorf("%s gives content %q, want one warning naming the action_reason", tc.name, content)
				}
			} else if len(content) != 0 {
				t.Errorf("%s gives content %q, want none: the reason is one the rule knows", tc.name, content)
			}
			if got, want := len(c.NotCovered(managedPlan(rc), nil)), len(integrity)+len(content); got != want {
				t.Errorf("%s: NotCovered holds %d items, the split holds %d", tc.name, got, want)
			}
		})
	}

	// And a pure delete is judged the same way — the walk does not end at an
	// admitted removal, it reads the object being removed (removed). This
	// fixture's own object, removed, is this run's, so it is admitted whole. The
	// same object removed from somebody else's project is refused for the
	// resource rule, which is the hole a delete that ended at its admission left
	// open — a destroy of a kept type was waved through whatever it took away, a
	// resource in another project, a name outside the managed prefix.
	ours := job
	ours.Change.Actions = []string{"delete"}
	ours.Change.Before = maps.Clone(job.Change.After)
	ours.Change.After = nil
	ours.Change.AfterUnknown = nil
	integrity, content := managedTestCover().NotCoveredSplit(managedPlan(ours), nil)
	if len(integrity) != 0 || len(content) != 0 {
		t.Errorf("a delete of this run's own object gives integrity %q, content %q, want both empty", integrity, content)
	}

	elsewhere := ours
	elsewhere.Change.Before = maps.Clone(ours.Change.Before)
	elsewhere.Change.Before["project"] = "somebody-elses-project"
	integrity, content = managedTestCover().NotCoveredSplit(managedPlan(elsewhere), nil)
	if len(integrity) != 1 || !strings.Contains(integrity[0], "not this run's") {
		t.Errorf("a delete of somebody else's object gives integrity %q, want one refusal of the removed resource", integrity)
	}
	if len(content) != 0 {
		t.Errorf("that delete gives content %q, want none: nothing warns about an admitted removal but an unknown action_reason", content)
	}

	// The same rule on the other half of managedResource's rule, and the shape
	// the finding was written with: a destroy of a kept type whose name is not
	// the managed project's is refused for the name.
	outside := managedOutsideFixture[job.Type]
	outside.Change.Actions = []string{"delete"}
	outside.Change.Before = maps.Clone(outside.Change.After)
	outside.Change.After = nil
	outside.Change.AfterUnknown = nil
	integrity, content = managedTestCover().NotCoveredSplit(managedPlan(outside), nil)
	if len(integrity) != 1 || !strings.Contains(integrity[0], ManagedPrefix) {
		t.Errorf("a delete of a name outside the prefix gives integrity %q, want one refusal naming %s", integrity, ManagedPrefix)
	}
	if len(content) != 0 {
		t.Errorf("that delete gives content %q, want none", content)
	}
}

// TestRuleOneRefusesAnIrreplaceableRemovalWhateverTheTablesSay is D3427 at the
// cover's own split: a delete of an irreplaceable type is refused by rule 1 and
// the refusal lands in the integrity half — a removed object no apply puts back
// is not something D1545 records and warns about — while the same type CREATED
// is still the type table's content finding (D1545). The type table's own
// refusal for such a removal (removalRefuses, D1551) is no longer what keeps it
// refused: rule 1 reads the class before the chain is reached, so the type
// table never sees this removal.
func TestRuleOneRefusesAnIrreplaceableRemovalWhateverTheTablesSay(t *testing.T) {
	// One of D3430's irreplaceable types that the managed list also drops, so
	// its create is warned about for the type table. Fail loudly if either half
	// of that stops holding: the fixture would no longer reach the arm it is
	// about.
	const typ = "google_firebase_database_instance"
	if removalClass(typ) != ClassIrreplaceable {
		t.Fatalf("%s is not irreplaceable, so this fixture no longer exercises rule 1's refusal", typ)
	}
	if _, dropped := managedDropped[typ]; !dropped {
		t.Fatalf("%s is not dropped from the managed list, so its create would not carry the type-table reason", typ)
	}
	t.Run("a create is content", func(t *testing.T) {
		integrity, content := managedTestCover().NotCoveredSplit(managedPlan(mrc(typ, map[string]any{"name": ManagedPrefix + "db"})), nil)
		if len(integrity) != 0 || len(content) != 1 || !strings.Contains(content[0], "allowlist leaves out") {
			t.Errorf("a create gives integrity %q, content %q, want one content item naming the type table", integrity, content)
		}
	})

	t.Run("a delete is integrity", func(t *testing.T) {
		c := managedTestCover()
		p := managedPlan(removal(typ, map[string]any{"id": ManagedPrefix + "db", "name": ManagedPrefix + "db", "project": "proj-1"}))
		integrity, content := c.NotCoveredSplit(p, nil)
		if len(content) != 0 {
			t.Fatalf("a delete gives content %q, want the class refusal kept in integrity", content)
		}
		if len(integrity) != 1 || !strings.Contains(integrity[0], irreplaceableRemovalReason) {
			t.Errorf("a delete gives integrity %q, want one item carrying %q", integrity, irreplaceableRemovalReason)
		}
	})
}

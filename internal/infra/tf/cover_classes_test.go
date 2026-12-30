package tf

import "testing"

// The tests of DG0's class table (docs/ground-rules/delete-classes.md, D3430):
// what one planned removal deletes, per change. TestRemovalClassFollowsD3430
// holds the table against D3430's two lists, TestPersonGrantIsIrreplaceable and
// TestServiceAccountGrantIsRecreatable hold the member half of the rule (D3454,
// D3456), and TestUnknownTypeRefused holds the fail-closed direction. The three
// that read a change are the rule DG1a, DG2, DG3, UO2, AG2a and DG4 consume.

// TestRemovalClassFollowsD3430 holds the class table against D3430's two lists:
// what Fugaro made and can make again is ClassRecreatable and what it cannot put
// back is ClassIrreplaceable, an unclassified type is irreplaceable, and
// RefusesRemovalType is the same table's bearing column read by a caller with
// a type alone — D1551's question, which DG0 leaves answering as it did.
func TestRemovalClassFollowsD3430(t *testing.T) {
	for _, tc := range []struct {
		name   string
		typ    string
		before map[string]any
		want   Class
	}{
		// D3430's recreatable list: Cloud Run jobs and services, Scheduler jobs,
		// images and registry repositories, build artifacts, and the service
		// accounts and IAM bindings Fugaro made.
		{"a Cloud Run job", "google_cloud_run_v2_job", nil, ClassRecreatable},
		{"a Cloud Run service", "google_cloud_run_v2_service", nil, ClassRecreatable},
		{"a scheduler job", "google_cloud_scheduler_job", nil, ClassRecreatable},
		{"a registry repository", "google_artifact_registry_repository", nil, ClassRecreatable},
		// The bindings Fugaro wrote: a service account's grant of a role, which
		// the same apply writes again.
		{"a registry binding", "google_artifact_registry_repository_iam_member",
			map[string]any{"member": "serviceAccount:fugaro-credentials@proj-1.iam.gserviceaccount.com"}, ClassRecreatable},
		{"a Fugaro-made service account", "google_service_account", map[string]any{"account_id": "fugaro-run"}, ClassRecreatable},
		// D3430's irreplaceable list, by the types this tree holds: secrets,
		// buckets, the RTDB, KMS keys and the logs.
		{"a secret", "google_secret_manager_secret", nil, ClassIrreplaceable},
		{"a bucket", "google_storage_bucket", nil, ClassIrreplaceable},
		{"a bucket object", "google_storage_bucket_object", nil, ClassIrreplaceable},
		{"the RTDB", "google_firebase_database_instance", nil, ClassIrreplaceable},
		{"a KMS key", "google_kms_crypto_key", nil, ClassIrreplaceable},
		{"the log bucket", "google_logging_project_bucket_config", nil, ClassIrreplaceable},
		// D3456: the workspace service account is the one account that is not
		// recreatable, because Link is the member owner's act and no admin list
		// exists for update to re-grant from.
		{"the workspace service account", "google_service_account", map[string]any{"account_id": WorkspaceIAMAccountID}, ClassIrreplaceable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RemovalClass(removal(tc.typ, tc.before), nil); got != tc.want {
				t.Errorf("RemovalClass(%s) = %s, want %s: D3430 decides this by type, and D3456 by the account", tc.typ, got, tc.want)
			}
		})
	}

	// Every allowedTypes entry has a row, so a later module's type is a decision
	// and not a default: the fail-closed direction is for a type nobody has
	// decided about, and this is what tells the two apart.
	for typ := range allowedTypes {
		if _, ok := removalClasses[typ]; !ok {
			t.Errorf("%s is in allowedTypes and in no removalClasses row: DG0 requires every type decided, and an undecided type refuses every removal", typ)
		}
	}

	// RefusesRemovalType is D1551's column read by a caller holding a type
	// alone, and DG0 moves none of it: the two types D3430 makes recreatable —
	// a registry repository and a service account — keep refusing here until
	// DG1a takes the gate that asks this onto RemovalClass, which is what makes
	// DG0 inert. TestRefusesRemovalTypeIsD1551sRuleUnchanged holds the whole
	// predicate against D1551's own list.
	for _, tc := range []struct {
		typ  string
		want bool
	}{
		{"google_artifact_registry_repository", true},
		{"google_service_account", true},
		{"google_secret_manager_secret", true},
		{"google_storage_bucket", true},
		{"google_cloud_run_v2_job", false},
		{"google_firestore_database", true}, // unclassified: nobody decided it
	} {
		if got := RefusesRemovalType(tc.typ); got != tc.want {
			t.Errorf("RefusesRemovalType(%s) = %v, want %v: it is D1551's column, and an unclassified type is irreplaceable", tc.typ, got, tc.want)
		}
	}
}

// TestRefusesRemovalTypeIsD1551sRuleUnchanged pins the LIVE predicate: DG0 adds
// the class column beside D1551's table and moves no answer the gate gives
// today. The list below is D1551's own — the types whose objects hold data a
// delete or a replace would destroy — written out here rather than read from
// the table, so this test is what fails if the predicate is ever pointed at the
// class column (the two types whose columns disagree, an artifact registry
// repository and a service account, would stop refusing) or if a type is
// reclassified under one rule without the other.
//
// Mutation (run, restore): read the class column in RefusesRemovalType, and the
// two types named below fail; drop a name from D1551's side of the table, and
// the same type fails here.
func TestRefusesRemovalTypeIsD1551sRuleUnchanged(t *testing.T) {
	d1551DataBearing := map[string]bool{
		"google_apikeys_key":                   true,
		"google_artifact_registry_repository":  true,
		"google_firebase_database_instance":    true,
		"google_kms_crypto_key":                true,
		"google_logging_log_view":              true,
		"google_logging_project_bucket_config": true,
		"google_secret_manager_secret":         true,
		"google_service_account":               true,
		"google_storage_bucket":                true,
		"google_storage_bucket_object":         true,
	}
	for typ := range allowedTypes {
		bearing, classified := DataBearingType(typ)
		if !classified {
			t.Fatalf("%s is in allowedTypes and in no removalClasses row: every type is decided, and this test reads that decision", typ)
		}
		if want := d1551DataBearing[typ]; bearing != want {
			t.Errorf("DataBearingType(%s) says data-bearing=%v, want %v: D1551's list is what the live predicate reads", typ, bearing, want)
		}
		if got, want := RefusesRemovalType(typ), d1551DataBearing[typ]; got != want {
			t.Errorf("RefusesRemovalType(%s) = %v, want %v: DG0 is inert, so the gate's answer is D1551's and not the class column's", typ, got, want)
		}
	}
	// Every data-bearing name is a real row: a list entry for a type the table
	// does not carry would make the loop above assert nothing about it.
	for typ := range d1551DataBearing {
		if _, ok := removalClasses[typ]; !ok {
			t.Errorf("%s is data-bearing in D1551's list and has no removalClasses row", typ)
		}
	}
	// And the names the two rules disagree about, from the class side: the
	// predicate refuses them while their class column reads recreatable, which
	// is the state DG1a changes and nothing before it.
	for _, typ := range []string{"google_artifact_registry_repository", "google_service_account"} {
		if got := RemovalClass(removal(typ, nil), nil); got != ClassRecreatable {
			t.Errorf("RemovalClass(%s) = %s, want %s: D3430 makes it recreatable, which is why the two columns are compared above", typ, got, ClassRecreatable)
		}
		if !RefusesRemovalType(typ) {
			t.Errorf("RefusesRemovalType(%s) = false, want true: the class column is D3430's and the predicate still reads D1551's", typ)
		}
	}
	// A type nobody decided refuses for a caller holding the type alone.
	if !RefusesRemovalType("google_firestore_database") {
		t.Error("an unclassified type does not refuse its removal: the live predicate fails open on the one input it cannot read")
	}
}

// TestPersonGrantIsIrreplaceable is D3430's membership half and D3454's hybrid:
// a grant naming a person is irreplaceable — `update` never deletes a member's
// grant on its own — and admitted only when the roster records that person's
// removal, which is the record DG5 writes when a membership command revokes what
// it can reach.
func TestPersonGrantIsIrreplaceable(t *testing.T) {
	const person = "operator@example.com"
	grantTo := func(typ, member string) ResourceChange {
		return removal(typ, map[string]any{"member": member, "role": "roles/run.developer"})
	}
	// The member types a person's grant appears on: the project role, the
	// service-account actAs and the bucket and registry grants.
	for _, typ := range []string{
		"google_project_iam_member",
		"google_service_account_iam_member",
		"google_storage_bucket_iam_member",
		"google_artifact_registry_repository_iam_member",
		"google_kms_crypto_key_iam_member",
	} {
		if got := RemovalClass(grantTo(typ, "user:"+person), nil); got != ClassIrreplaceable {
			t.Errorf("RemovalClass(%s, a person's grant) = %s, want %s: a person's grant is membership (D3430)", typ, got, ClassIrreplaceable)
		}
		if got := RemovalClass(grantTo(typ, "user:"+person), []string{"user:" + person}); got != ClassRecreatable {
			t.Errorf("RemovalClass(%s, a removed person's grant) = %s, want %s: the update takes it away", typ, got, ClassRecreatable)
		}
	}
	// A principal that is neither a service account nor a recorded person is
	// refused too: a group, a domain and a public member are all fail-closed.
	for _, member := range []string{
		"group:ops@example.com", "domain:example.com", "allUsers", "user:", "",
	} {
		if got := RemovalClass(grantTo("google_project_iam_member", member), nil); got != ClassIrreplaceable {
			t.Errorf("RemovalClass of a grant to %q = %s, want %s: only a service account and a recorded person are admitted", member, got, ClassIrreplaceable)
		}
	}
	// The roster's record is what admits the removal, and the roster holds the
	// canonical member text, so the whole member is what is compared.
	if got := RemovalClass(grantTo("google_project_iam_member", "user:"+person), []string{"user:" + person}); got != ClassRecreatable {
		t.Errorf("RemovalClass of a recorded person's grant = %s, want %s: D3454 admits it once the roster records the removal", got, ClassRecreatable)
	}
	// The comparison folds case, as every reader of a member text does
	// (internal/cli's RemovalRecorded): a record written in one spelling and
	// read back in another is one person, and a case-sensitive comparison would
	// refuse their removal for ever and leave the grant bound.
	for _, tc := range []struct {
		member string
		roster []string
	}{
		{"user:" + person, []string{"USER:OPERATOR@EXAMPLE.COM"}},
		{"user:" + person, []string{"user:Operator@Example.com"}},
		{"user:Operator@Example.COM", []string{"user:" + person}},
	} {
		if got := RemovalClass(grantTo("google_project_iam_member", tc.member), tc.roster); got != ClassRecreatable {
			t.Errorf("RemovalClass of the grant to %q with roster %v = %s, want %s: the roster's comparison folds case, so the spelling is not what decides a person's removal", tc.member, tc.roster, got, ClassRecreatable)
		}
	}
	// And the record is that member's, not any record at all: a bare address is
	// not the member text the roster holds, and another person's member admits
	// nothing.
	for _, roster := range [][]string{{person}, {"user:someone-else@example.com"}} {
		if got := RemovalClass(grantTo("google_project_iam_member", "user:"+person), roster); got != ClassIrreplaceable {
			t.Errorf("RemovalClass of a person's grant with roster %v = %s, want %s: only that member's own record admits the removal", roster, got, ClassIrreplaceable)
		}
	}
	// A member that names nobody and a roster entry that records nobody are
	// both no record: comparing the two blanks must not admit the delete.
	if got := RemovalClass(grantTo("google_project_iam_member", "user:"), []string{""}); got != ClassIrreplaceable {
		t.Errorf("RemovalClass of a grant to \"user:\" with a blank roster entry = %s, want %s: two blanks are not a recorded person", got, ClassIrreplaceable)
	}
	if got := RemovalClass(grantTo("google_project_iam_member", "user:"), []string{"user:"}); got != ClassIrreplaceable {
		t.Errorf("RemovalClass of a grant to \"user:\" with a prefix-only roster entry = %s, want %s: an entry that names nobody records nobody", got, ClassIrreplaceable)
	}
}

// TestServiceAccountGrantIsRecreatable is one half of the member rule: a binding
// Fugaro wrote, naming one of its OWN service accounts, is one the same apply
// makes again (D3430), so the gate admits its removal with no roster entry and
// no approval. A service account Fugaro did not make is the other half: its
// grant is membership and is refused unless the roster records it.
func TestServiceAccountGrantIsRecreatable(t *testing.T) {
	// A per-job account (fugaro-<name>-<8 hex>) and a fixed installation account
	// are both Fugaro's own.
	for _, account := range []string{
		"serviceAccount:fugaro-run-1a2b3c4d@proj-1.iam.gserviceaccount.com",
		"serviceAccount:" + CoordinatorAccountID + "@proj-1.iam.gserviceaccount.com",
	} {
		for _, typ := range []string{
			"google_project_iam_member",
			"google_service_account_iam_member",
			"google_storage_bucket_iam_member",
			"google_cloud_run_v2_job_iam_member",
			"google_secret_manager_secret_iam_member",
		} {
			rc := removal(typ, map[string]any{"member": account, "role": "roles/run.developer"})
			if got := RemovalClass(rc, nil); got != ClassRecreatable {
				t.Errorf("RemovalClass(%s, a Fugaro account's grant) = %s, want %s: a Fugaro-made binding is recreatable (D3430)", typ, got, ClassRecreatable)
			}
		}
	}
	// The roster says nothing about Fugaro's own accounts, and it is not needed:
	// a record of an unrelated person changes nothing.
	rc := removal("google_project_iam_member", map[string]any{"member": "serviceAccount:fugaro-run-1a2b3c4d@proj-1.iam.gserviceaccount.com"})
	if got := RemovalClass(rc, []string{"user:operator@example.com"}); got != ClassRecreatable {
		t.Errorf("RemovalClass of a Fugaro account's grant with a roster = %s, want %s: a binding is judged by its member, not by the roster", got, ClassRecreatable)
	}
	// A service account Fugaro did not make — an operator's CI account, say — is
	// not a binding Fugaro wrote: its grant is membership, refused with no record
	// and admitted only once the roster names that member (D3123, D3454).
	const other = "serviceAccount:ci-deploy@operator-project.iam.gserviceaccount.com"
	if got := RemovalClass(removal("google_project_iam_member", map[string]any{"member": other}), nil); got != ClassIrreplaceable {
		t.Errorf("RemovalClass of a non-Fugaro service account's grant = %s, want %s: only Fugaro's own accounts are recreatable, and any other service account's grant is membership", got, ClassIrreplaceable)
	}
	// A service account merely NAMED like a Fugaro one is not one: the account
	// ID has to be one Fugaro's modules create.
	if got := RemovalClass(removal("google_project_iam_member", map[string]any{"member": "serviceAccount:fugaro-not-a-real-account@operator-project.iam.gserviceaccount.com"}), nil); got != ClassIrreplaceable {
		t.Errorf("RemovalClass of a service account named fugaro-* but not Fugaro's = %s, want %s: only the accounts the modules create are admitted", got, ClassIrreplaceable)
	}
	if got := RemovalClass(removal("google_project_iam_member", map[string]any{"member": other}), []string{other}); got != ClassRecreatable {
		t.Errorf("RemovalClass of a recorded non-Fugaro service account's grant = %s, want %s: the roster is what admits a member Fugaro did not make (D3123)", got, ClassRecreatable)
	}
	// The prefix without an address is not an account Fugaro wrote: a plan that
	// wrote "serviceAccount:" and nothing after it is refused rather than
	// admitted as a binding.
	if got := RemovalClass(removal("google_project_iam_member", map[string]any{"member": "serviceAccount:"}), nil); got != ClassIrreplaceable {
		t.Errorf("RemovalClass of a grant to \"serviceAccount:\" = %s, want %s: the prefix alone names no account", got, ClassIrreplaceable)
	}
}

// TestUnknownTypeRefused is the fail-closed direction every caller depends on:
// a type nobody has decided about is irreplaceable, whether the caller holds
// the type alone (RefusesRemovalType) or a whole change (RemovalClass). The
// fixture is a type no row names, and the test fails loudly if one is added for
// it, so it cannot silently stop exercising the case.
func TestUnknownTypeRefused(t *testing.T) {
	const unclassified = "google_firestore_database"
	if _, classified := DataBearingType(unclassified); classified {
		t.Fatalf("%s is classified now, so it no longer exercises the unclassified case: pick a type with no removalClasses row", unclassified)
	}
	if !RefusesRemovalType(unclassified) {
		t.Errorf("RefusesRemovalType(%s) = false, want true: a type nobody decided is irreplaceable", unclassified)
	}
	rc := removal(unclassified, map[string]any{"name": "db"})
	if got := RemovalClass(rc, nil); got != ClassIrreplaceable {
		t.Errorf("RemovalClass(%s) = %s, want %s: an unclassified type is irreplaceable, whatever the change carries", unclassified, got, ClassIrreplaceable)
	}
	// Even a change whose shape the member half would otherwise admit: an
	// unknown member type is refused for being unknown, not read for its member.
	unknownGrant := removal("google_firestore_database_iam_member", map[string]any{"member": "serviceAccount:x@p.iam.gserviceaccount.com"})
	if got := RemovalClass(unknownGrant, nil); got != ClassIrreplaceable {
		t.Errorf("RemovalClass(an unclassified grant type) = %s, want %s: the type is decided before the member is read", got, ClassIrreplaceable)
	}
}

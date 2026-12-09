package infra

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// buildIdentityRecordsRow is one of the per-repository records grants D3812
// takes away, as the installation root's plan spells it: the identity's own
// grant on one repository's builds/<slug>/catalog/ of the runs bucket, keyed by
// the repository's records slug.
func buildIdentityRecordsRow(key string) string {
	return `module.installation.google_storage_bucket_iam_member.build_identity_records["` + key + `"]`
}

// buildIdentityRecordsChange is one such row as a plan carries it: a
// google_storage_bucket_iam_member on the identity, holding the objectUser the
// record step needs.
func buildIdentityRecordsChange(addr string, actions ...string) tf.ResourceChange {
	return tf.ResourceChange{Address: addr, Type: "google_storage_bucket_iam_member", Change: tf.Change{
		Actions: actions,
		Before: map[string]any{
			"member": "serviceAccount:fugaro-build-identity@fp-1234.iam.gserviceaccount.com",
			"role":   "roles/storage.objectUser",
		},
	}}
}

// TestBuildIdentityRecordsRowsAllowDelete is D3812's own claim about the
// installation's path: the plan that lands the change deletes every
// per-repository records grant the state holds, and
// BuildIdentityRecordsRowsAllowDelete names exactly those, so the caller
// narrows the plan by them before the class rule reads it (CLAUDE.md's HARD
// RULE: one `fugaro update`, no flag).
//
// Every row here is a grant to Fugaro's own build-identity account, which D3430
// calls recreatable, so the guard admits the whole plan with no list at all
// (D3431); the list's own job is the record the step writes, which names the
// plan's removals apart, so a row it should not name — or one it should and
// does not — is a sentence the owner cannot check.
func TestBuildIdentityRecordsRowsAllowDelete(t *testing.T) {
	plain, own := buildIdentityRecordsRow("acme/app"), buildIdentityRecordsRow("acme/app/own")
	// A row whose name merely starts the same way: the bracket is what keeps it
	// out, so the list may not name it.
	neighbour := "module.installation.google_storage_bucket_iam_member.build_identity_records_extra[0]"
	// The ONE grant that stays, at the module's count index rather than a
	// repository's slug: a delete here is the account losing the record reach
	// altogether, and the list may not call that this program's own removal.
	kept := "module.installation.google_storage_bucket_iam_member.build_identity_records[0]"
	// The identity's other reach on the same bucket, which also stays.
	definitions := "module.installation.google_storage_bucket_iam_member.build_identity_definitions[0]"
	plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		buildIdentityRecordsChange(plain, "delete"),
		buildIdentityRecordsChange(own, "delete"),
		buildIdentityRecordsChange(neighbour, "delete"),
		buildIdentityRecordsChange(kept, "delete"),
		buildIdentityRecordsChange(definitions, "delete"),
		// A grant the plan CREATES: the count row an installation at the release
		// behind gains, which is not a removal and not this list's.
		buildIdentityRecordsChange(kept, "create"),
	}}
	want := []string{plain, own}
	if got := BuildIdentityRecordsRowsAllowDelete(plan); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// The list is the update's own removal set and nothing else: the plan
	// narrowed by it no longer removes either row it names.
	judged := tf.WithoutRemovals(plan, want)
	for _, addr := range want {
		for _, rc := range judged.ResourceChanges {
			if rc.Address == addr && slices.Contains(rc.Change.Actions, "delete") {
				t.Errorf("the plan the guard reads still removes %s, which the list names", addr)
			}
		}
	}
	// The update's own deletes alone, which is what an installation at the
	// release behind plans: admitted, so a plain `fugaro update` applies it.
	only := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		buildIdentityRecordsChange(plain, "delete"),
		buildIdentityRecordsChange(own, "delete"),
	}}
	if err := tf.Guard(only, tf.RemovalFacts{}); err != nil {
		t.Fatalf("the guard refused the update's own deletes: %v", err)
	}
	if got := BuildIdentityRecordsRowsAllowDelete(nil); got != nil {
		t.Fatalf("the list named %q for no plan", got)
	}
}

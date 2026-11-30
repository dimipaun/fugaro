package infra

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// buildIdentityAccessorRow is one of the accessors IS8 takes away, as the
// installation root's plan spells it: the identity's own grant on one
// repository's provider credential, keyed by the repository's records slug
// ("acme/app") or by that slug's own container ("acme/app/own").
func buildIdentityAccessorRow(key string) string {
	return `module.installation.google_secret_manager_secret_iam_member.build_identity_git_secret["` + key + `"]`
}

// buildIdentityAccessorChange is one such row as a plan carries it: a
// google_secret_manager_secret_iam_member on the identity, holding the
// secretAccessor on the credential the key names.
func buildIdentityAccessorChange(addr string, actions ...string) tf.ResourceChange {
	return tf.ResourceChange{Address: addr, Type: "google_secret_manager_secret_iam_member", Change: tf.Change{
		Actions: actions,
		Before: map[string]any{
			"member": "serviceAccount:fugaro-build-identity@fp-1234.iam.gserviceaccount.com",
			"role":   "roles/secretmanager.secretAccessor",
		},
	}}
}

// TestBuildIdentityAccessorAllowDeleteNamesOnlyTheRemovedRows is IS8's own
// claim about the ordinary project's path: the plan that lands the change
// deletes every accessor the installation's state holds, and
// BuildIdentityAccessorAllowDelete names exactly those, so the caller narrows
// the plan by them before the class rule reads it (CLAUDE.md's HARD RULE: one
// `fugaro update`, no flag).
//
// Every row here is a grant to Fugaro's own build-identity account, which D3430
// calls recreatable, so the guard admits the whole plan with no list at all
// (D3431) and the list's own job is the one DG1b/DG1c retire it with.
func TestBuildIdentityAccessorAllowDeleteNamesOnlyTheRemovedRows(t *testing.T) {
	plain, own := buildIdentityAccessorRow("acme/app"), buildIdentityAccessorRow("acme/app/own")
	// A row whose name merely starts the same way: the bracket in the prefix
	// is what keeps the two apart, so the list may not name it.
	neighbour := "module.installation.google_secret_manager_secret_iam_member.build_identity_git_secret_extra[0]"
	// The identity's other reach, which stays: the shared registry writer.
	registry := "module.installation.google_artifact_registry_repository_iam_member.build_identity_shared_writer"
	plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		buildIdentityAccessorChange(plain, "delete"),
		buildIdentityAccessorChange(own, "delete"),
		buildIdentityAccessorChange(neighbour, "delete"),
		buildIdentityAccessorChange(registry, "delete"),
		// An accessor the plan CREATES (a repository the catalog check gains
		// while the state holds none): not a removal, so not this list's.
		buildIdentityAccessorChange(buildIdentityAccessorRow("acme/new"), "create"),
	}}
	want := []string{plain, own}
	if got := BuildIdentityAccessorAllowDelete(plan); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// The class decides, not the list: every row is a grant to Fugaro's own
	// build-identity account, so the whole plan is admitted with no list and no
	// flag (D3430, D3431), including the two addresses the list withholds.
	if err := tf.Guard(plan, tf.RemovalFacts{}); err != nil {
		t.Fatalf("the guard refused a plan of the update's own recreatable deletes: %v", err)
	}
	// And the list is still the update's own removal set and nothing else: the
	// plan narrowed by it carries neither of the two rows it names as a
	// removal.
	judged := tf.WithoutRemovals(plan, want)
	for _, addr := range want {
		for _, rc := range judged.ResourceChanges {
			if rc.Address == addr && slices.Contains(rc.Change.Actions, "delete") {
				t.Errorf("the plan the guard reads still removes %s, which the list names", addr)
			}
		}
	}
	// The update's own deletes alone, which is what a converged installation's
	// plan carries: admitted, so a plain `fugaro update` applies it.
	only := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		buildIdentityAccessorChange(plain, "delete"),
		buildIdentityAccessorChange(own, "delete"),
	}}
	if err := tf.Guard(only, tf.RemovalFacts{}); err != nil {
		t.Fatalf("the guard refused the update's own deletes: %v", err)
	}
	if got := BuildIdentityAccessorAllowDelete(nil); got != nil {
		t.Fatalf("the list named %q for no plan", got)
	}
}

package cli

// The repository auth record `fugaro update` used to write
// (creds/repoauth/<slug>, B2.3 of docs/secrets-brokering, D2070 (a)) is gone:
// the credentials service serves a Claude call an account where the bundle
// holds one and the key otherwise, and nothing a repository recorded decides
// it. What this release owes is that the ONE command the user runs leaves no
// such node — and, above all, that it deletes none that a run in flight may
// still read, which is what makes a leftover node in an installation harmless.

import "testing"

// repoAuthPath is the node a release behind wrote for one repository's runs
// (creds/repoauth/<slug>). This release neither writes nor reads it, so the
// path is spelled here rather than by a helper internal/creds no longer has.
func repoAuthPath(slug string) string { return "creds/repoauth/" + slug }

// TestUpdateLeavesNoRepoAuthRecord: `fugaro update` of a repository writes no
// record (T4 of the plan's second release), and the one a release behind left
// in the database is still there afterwards, node for node — nothing reads it
// any more, so removing it would be an operation on a run in flight for no
// gain.
func TestUpdateLeavesNoRepoAuthRecord(t *testing.T) {
	r, slug := workflowSecretsRig(t)
	// A leftover of the shape a release behind wrote, in another repository's
	// name: the converge of this one must leave it exactly as it is.
	leftover := map[string]any{"version": 1, "auth": "cascade"}
	other := mustSlug("github", "acme/other")
	r.db.Set(repoAuthPath(other), leftover)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if v := r.db.Value(repoAuthPath(slug)); v != nil {
		t.Errorf("%s exists after `fugaro update` (%v): the service decides from the call's own verified identity what a repository's runs go out on, and nothing reads this node", repoAuthPath(slug), v)
	}
	if got := r.db.Value(repoAuthPath(other)); got == nil {
		t.Errorf("%s is gone after `fugaro update`: this release deletes no record, so a run in flight still reads the one it was launched under", repoAuthPath(other))
	}
}

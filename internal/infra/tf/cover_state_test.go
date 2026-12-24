package tf

import "testing"

// Only the operators' own grant on the named state bucket is covered.
func TestCoverStateBucketGrant(t *testing.T) {
	const state, person, launcher = "fugaro-tfstate-proj-1", "user:op@example.com", "user:launcher@example.com"
	g := func(bucket, member, role string, more ...any) ResourceChange {
		a := map[string]any{"bucket": bucket, "member": member, "role": role}
		if len(more) > 0 {
			a["condition"] = more
		}
		return rc("google_storage_bucket_iam_member", a, map[string]any{}, "create")
	}
	c := Cover{Projects: []string{"proj-1"}, Listed: []string{person, launcher}, StateMembers: []string{person}, Buckets: []string{"fugaro-runs-proj-1"}, StateBucket: state}
	covered := func(c Cover, r ResourceChange) bool {
		return len(c.NotCovered(&Plan{ResourceChanges: []ResourceChange{r}}, nil)) == 0
	}
	good := g(state, person, "roles/storage.objectAdmin")
	if !covered(c, good) {
		t.Errorf("the module's own grant is refused: %q", c.NotCovered(&Plan{ResourceChanges: []ResourceChange{good}}, nil))
	}
	unnamed := c
	unnamed.StateBucket = ""
	if covered(unnamed, good) {
		t.Error("a cover that names no state bucket covers a grant on one")
	}
	for name, r := range map[string]ResourceChange{
		"a listed launcher": g(state, launcher, "roles/storage.objectAdmin"),
		"another bucket":    g("elsewhere", person, "roles/storage.objectAdmin"),
		"an unlisted user":  g(state, "user:else@example.com", "roles/storage.objectAdmin"),
		"a job's account":   g(state, "serviceAccount:fugaro-scheduler@proj-1.iam.gserviceaccount.com", "roles/storage.objectAdmin"),
		"another role":      g(state, person, "roles/storage.objectViewer"),
		"under a condition": g(state, person, "roles/storage.objectAdmin", map[string]any{"title": "t", "expression": "true"}),
	} {
		if covered(c, r) {
			t.Errorf("%s is covered", name)
		}
	}
}

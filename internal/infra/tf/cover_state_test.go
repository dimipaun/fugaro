package tf

import (
	"strings"
	"testing"
)

// A first run covers the listed operators' own grant on the named state bucket
// in full, and no other grant there.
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

// With no admin recorded, an update's cover admits the delete of the module's own
// grant on the state bucket, as the state stores it, and no other change there.
func TestCoverStateBucketGrantDelete(t *testing.T) {
	const state, person, addr = "fugaro-tfstate-proj-1", "user:op@example.com", "module.installation.google_storage_bucket_iam_member."
	c := Cover{Projects: []string{"proj-1"}, Listed: []string{person}, Buckets: []string{"fugaro-runs-proj-1"}, StateBucket: state}
	for _, tc := range []struct {
		name, addr, bucket, member, role string
		acts                             []string
		cond                             any
		ok                               bool
	}{
		{"the grant", `state["` + person + `"]`, "b/" + state, person, "roles/storage.objectAdmin", []string{"delete"}, nil, true},
		{"the member in IAM's case", `state["` + person + `"]`, "b/" + state, "user:Op@Example.com", "roles/storage.objectAdmin", []string{"delete"}, nil, true},
		{"another state bucket", `state["` + person + `"]`, "b/fugaro-tfstate-proj-2", person, "roles/storage.objectAdmin", []string{"delete"}, nil, false},
		{"b/ twice", `state["` + person + `"]`, "b/b/" + state, person, "roles/storage.objectAdmin", []string{"delete"}, nil, false},
		{"another role", `state["` + person + `"]`, "b/" + state, person, "roles/storage.objectViewer", []string{"delete"}, nil, false},
		{"another address", `runs["` + person + `"]`, "b/" + state, person, "roles/storage.objectAdmin", []string{"delete"}, nil, false},
		{"another person's address", `state["user:else@example.com"]`, "b/" + state, person, "roles/storage.objectAdmin", []string{"delete"}, nil, false},
		{"a condition", `state["` + person + `"]`, "b/" + state, person, "roles/storage.objectAdmin", []string{"delete"}, []any{map[string]any{"title": "t", "expression": "true"}}, false},
		{"a create", `state["` + person + `"]`, state, person, "roles/storage.objectAdmin", []string{"create"}, nil, false},
		{"a replace", `state["` + person + `"]`, state, person, "roles/storage.objectAdmin", []string{"delete", "create"}, nil, false},
		{"a replace, create first", `state["` + person + `"]`, state, person, "roles/storage.objectAdmin", []string{"create", "delete"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			side := map[string]any{"bucket": tc.bucket, "member": tc.member, "role": tc.role, "condition": tc.cond}
			ch := Change{Actions: tc.acts, Before: side, After: side}
			if len(tc.acts) == 1 && tc.acts[0] == "delete" {
				ch.After = nil
			}
			out, _ := c.NotCoveredSplit(&Plan{ResourceChanges: []ResourceChange{{Address: addr + tc.addr, Type: "google_storage_bucket_iam_member", Change: ch}}}, nil)
			if (len(out) == 0) != tc.ok {
				t.Errorf("refusals %q, want none = %v", out, tc.ok)
			}
		})
	}
}

// A removal is named as one.
func TestCoverStateBucketGrantDeleteSaysSo(t *testing.T) {
	const state, person = "fugaro-tfstate-proj-1", "user:op@example.com"
	c := Cover{Projects: []string{"proj-1"}, Listed: []string{person}, Buckets: []string{"fugaro-runs-proj-1"}, StateBucket: state}
	rc := ResourceChange{Address: `module.installation.google_storage_bucket_iam_member.state["` + person + `"]`, Type: "google_storage_bucket_iam_member",
		Change: Change{Actions: []string{"delete"}, Before: map[string]any{"bucket": "b/" + state, "member": person, "role": "roles/storage.objectAdmin"}}}
	if _, named := c.NotCoveredSplit(&Plan{ResourceChanges: []ResourceChange{rc}}, nil); len(named) == 0 || !strings.Contains(named[len(named)-1], "takes the state bucket away from "+person) {
		t.Errorf("findings %q, want the removal named as one", named)
	}
}

// An update may create the module's own state grant for an admin the grants node
// holds, and it stays a finding that is named: listed or not, it is never
// covered in silence.
func TestCoverStateBucketGrantForARecordedAdmin(t *testing.T) {
	const state, admin, addr = "fugaro-tfstate-proj-1", "user:new@example.com", "module.installation.google_storage_bucket_iam_member."
	base := Cover{Projects: []string{"proj-1"}, Buckets: []string{"fugaro-runs-proj-1"}, StateBucket: state, RecordedAdmins: []string{admin}}
	for _, listed := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			edit func(c *Cover, rc *ResourceChange)
			ok   bool
		}{
			{"the grant", func(*Cover, *ResourceChange) {}, true},
			{"the config's letter case", func(_ *Cover, rc *ResourceChange) {
				rc.Address, rc.Change.After["member"] = addr+`state["user:New@example.com"]`, "user:New@example.com"
			}, true},
			{"nobody recorded", func(c *Cover, _ *ResourceChange) { c.RecordedAdmins = nil }, false},
			{"another admin recorded", func(c *Cover, _ *ResourceChange) { c.RecordedAdmins = []string{"user:else@example.com"} }, false},
			{"another bucket", func(_ *Cover, rc *ResourceChange) { rc.Change.After["bucket"] = "fugaro-tfstate-proj-2" }, false},
			{"b/ before the bucket", func(_ *Cover, rc *ResourceChange) { rc.Change.After["bucket"] = "b/" + state }, false},
			{"another role", func(_ *Cover, rc *ResourceChange) { rc.Change.After["role"] = "roles/storage.admin" }, false},
			{"a role not known", func(_ *Cover, rc *ResourceChange) {
				delete(rc.Change.After, "role")
				rc.Change.AfterUnknown = map[string]any{"role": true}
			}, false},
			{"a condition", func(_ *Cover, rc *ResourceChange) {
				rc.Change.After["condition"] = []any{map[string]any{"title": "t", "expression": "true"}}
			}, false},
			{"another address", func(_ *Cover, rc *ResourceChange) { rc.Address = addr + `runs["` + admin + `"]` }, false},
			{"another person's address", func(_ *Cover, rc *ResourceChange) { rc.Address = addr + `state["user:else@example.com"]` }, false},
			{"another module", func(_ *Cover, rc *ResourceChange) {
				rc.Address = `module.other.google_storage_bucket_iam_member.state["` + admin + `"]`
			}, false},
			{"an update", func(_ *Cover, rc *ResourceChange) { rc.Change.Actions = []string{"update"} }, false},
			{"a replace", func(_ *Cover, rc *ResourceChange) { rc.Change.Actions = []string{"delete", "create"} }, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := base
				if listed {
					c.Listed = []string{admin}
				}
				rc := ResourceChange{Address: addr + `state["` + admin + `"]`, Type: "google_storage_bucket_iam_member", Change: Change{Actions: []string{"create"},
					After: map[string]any{"bucket": state, "member": admin, "role": "roles/storage.objectAdmin"}}}
				tc.edit(&c, &rc)
				refused, named := c.NotCoveredSplit(&Plan{ResourceChanges: []ResourceChange{rc}}, nil)
				if (len(refused) == 0) != tc.ok {
					t.Errorf("listed %v: refusals %q, want none = %v", listed, refused, tc.ok)
				}
				if tc.ok && len(named) != 1 {
					t.Errorf("listed %v: findings %q, want the grant named once", listed, named)
				}
			})
		}
	}
}

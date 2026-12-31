package tf

import (
	"maps"
	"strings"
	"testing"
)

// The provider's read stores a grant's bucket and registry as a path. Both
// covers read it as the name it stands for on a plain delete, and nowhere else.
func TestCoversReadTheStoredNameOfADeletedGrant(t *testing.T) {
	const (
		bucketGrant   = "google_storage_bucket_iam_member"
		registryGrant = "google_artifact_registry_repository_iam_member"
		registry      = "projects/proj-1/locations/us-east5/repositories/"
	)
	integrity := map[string]func(ResourceChange) []string{
		"installation": func(rc ResourceChange) []string {
			out, _ := testCover.NotCoveredSplit(&Plan{ResourceChanges: []ResourceChange{rc}}, nil)
			return out
		},
		"managed": func(rc ResourceChange) []string {
			c := managedTestCover()
			c.Facts.People = []string{"serviceAccount:" + managedAccount}
			out, _ := c.NotCoveredSplit(managedPlan(rc), nil)
			return out
		},
	}
	names := map[string]map[string]string{
		"installation": {bucketGrant: "fugaro-runs-proj-1", registryGrant: "fugaro-shared"},
		"managed":      {bucketGrant: ManagedPrefix + "bucket", registryGrant: ManagedPrefix + "repo"},
	}
	attrs := map[string]string{bucketGrant: "bucket", registryGrant: "repository"}
	for cover, refusals := range integrity {
		for _, tc := range []struct {
			name, typ, before, after string // NAME is the cover's own name for the type
			acts                     []string
			ok                       bool
		}{
			{"the bucket", bucketGrant, "b/NAME", "", []string{"delete"}, true},
			{"the bucket's own name", bucketGrant, "NAME", "", []string{"delete"}, true},
			{"another bucket", bucketGrant, "b/other-bucket", "", []string{"delete"}, false},
			{"b/ twice", bucketGrant, "b/b/NAME", "", []string{"delete"}, false},
			{"b/ and no bucket", bucketGrant, "b/", "", []string{"delete"}, false},
			{"b/ on a create", bucketGrant, "", "b/NAME", []string{"create"}, false},
			{"b/ on an update", bucketGrant, "b/NAME", "b/NAME", []string{"update"}, false},
			{"b/ on a replace", bucketGrant, "b/NAME", "b/NAME", []string{"delete", "create"}, false},
			{"b/ on a replace, create first", bucketGrant, "b/NAME", "b/NAME", []string{"create", "delete"}, false},
			{"the registry", registryGrant, registry + "NAME", "", []string{"delete"}, true},
			{"the registry's own name", registryGrant, "NAME", "", []string{"delete"}, true},
			{"another project's registry", registryGrant, "projects/other-1/locations/us-east5/repositories/NAME", "", []string{"delete"}, false},
			{"another region's registry", registryGrant, "projects/proj-1/locations/europe-west1/repositories/NAME", "", []string{"delete"}, false},
			{"another registry", registryGrant, registry + "other", "", []string{"delete"}, false},
			{"the path twice", registryGrant, registry + registry + "NAME", "", []string{"delete"}, false},
			{"the path and no registry", registryGrant, registry, "", []string{"delete"}, false},
			{"the path on a create", registryGrant, "", registry + "NAME", []string{"create"}, false},
			{"the path on a replace", registryGrant, registry + "NAME", registry + "NAME", []string{"delete", "create"}, false},
			{"b/ on an object", "google_storage_bucket_object", "b/NAME", "", []string{"delete"}, false},
		} {
			t.Run(cover+", "+tc.name, func(t *testing.T) {
				attr, name := attrs[tc.typ], names[cover][tc.typ]
				if attr == "" {
					attr, name = "bucket", names[cover][bucketGrant]
				}
				side := func(v string) map[string]any {
					if v == "" {
						return nil
					}
					return map[string]any{attr: strings.ReplaceAll(v, "NAME", name), "role": "roles/viewer",
						"member": "serviceAccount:" + managedAccount}
				}
				rc := mrc(tc.typ, nil)
				rc.Change = Change{Actions: tc.acts, Before: side(tc.before), After: side(tc.after)}
				stored := maps.Clone(rc.Change.Before)
				if out := refusals(rc); (len(out) == 0) != tc.ok {
					t.Errorf("refusals %q, want none = %v", out, tc.ok)
				}
				if !maps.Equal(stored, rc.Change.Before) {
					t.Errorf("the plan's own before changed to %v", rc.Change.Before)
				}
			})
		}
	}
}

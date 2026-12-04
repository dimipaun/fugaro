package cli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// update_profile_keys_test.go holds P2's two pins (docs/job-model,
// implementation-plan.md §profile): `fugaro update` takes the retired profile
// keys out of the published policy in place, and the node it leaves is one a
// release N reader still reads — which is the whole reason the removal carries
// no version bump (reconciliation F8).

// TestUpdateRemovesRetiredProfileKeys: the update door publishes the node with
// the retired keys (P1's Profile.MarshalJSON writes them, so a release N−1
// reader validates), and this release's tail step takes them out again — in
// place, leaving the provider, cpu and memory every reader still needs. The
// red step fails here because the keys are written and nothing removes them.
func TestUpdateRemovesRetiredProfileKeys(t *testing.T) {
	r := newConvergeRig(t, currentNode()) // doctor appends policy-vs-jobs only for a node it reads, and that check is this fixture's staleness
	out := convergeOn(t, r, []string{"policy-vs-jobs"})

	profiles := publishedProfiles(t, r)
	if len(profiles) == 0 {
		t.Fatalf("the update published no profiles, so this test may not have run the step it is about:\n%s", out)
	}
	for name, members := range profiles {
		for _, key := range projectpolicy.RetiredProfileKeys {
			if _, ok := members[key]; ok {
				t.Errorf("profiles.%s still writes %s after the update: the retired keys are the update's to remove in place, with no version bump\n%s",
					name, key, out)
			}
		}
		for _, key := range []string{"provider", "cpu", "memory"} {
			if _, ok := members[key]; !ok {
				t.Errorf("profiles.%s lost %s: only the retired keys leave the node, and every reader this release ships still needs these\n%s",
					name, key, out)
			}
		}
	}
}

// TestReleaseNReaderAfterRemoval: the node the removal leaves is the node a
// release N reader still reads. The removal carries no version bump precisely
// because a bump would refuse a release N runner in flight (reconciliation
// F8), so the check is the real reader: the stripped node decodes.
//
// The provider is the key that makes this true, and it is why the step removes
// four keys and not the spec's five: a profile without a provider is refused by
// validProfiles (providerRequired), so taking it out would halt the very runs
// the removal exists to spare. The second half of the test pins that refusal,
// so a later change that swept `provider` into RetiredProfileKeys fails here
// rather than in production.
func TestReleaseNReaderAfterRemoval(t *testing.T) {
	raw := releaseNNode(t)
	stripped, removed, err := projectpolicy.RemoveRetiredProfileKeys(raw)
	if err != nil {
		t.Fatalf("RemoveRetiredProfileKeys: %v", err)
	}
	if got, want := sortedStrings(removed), sortedStrings(projectpolicy.RetiredProfileKeys); !reflect.DeepEqual(got, want) {
		t.Fatalf("removed %v, want every retired key %v: the fixture writes them all, so the removal is wrong",
			removed, projectpolicy.RetiredProfileKeys)
	}
	if _, found, err := projectpolicy.Decode(stripped); err != nil || !found {
		t.Fatalf("a release N reader refuses the node after the removal (found=%v): %v\n%s", found, err, stripped)
	}
	// The provider, cpu and memory are the document's own still.
	for _, key := range []string{"provider", "cpu", "memory"} {
		if !bytes.Contains(stripped, []byte(`"`+key+`"`)) {
			t.Errorf("the removal took %s out of the profile, and it is not a retired key:\n%s", key, stripped)
		}
	}
	// And the provider may not leave: a profile without one is refused by this
	// release's own reader, which is the version bump's whole reason not to
	// happen.
	if _, found, err := projectpolicy.Decode(releaseNNodeWithoutProvider(t)); err == nil || !found {
		t.Errorf("a profile naming no provider decoded (found=%v, err=%v): it is required (providerRequired), so `provider` must stay out of RetiredProfileKeys until the release that drops the requirement", found, err)
	}
}

// sortedStrings is a copy of s in ascending order, so a comparison of the names
// a removal reported does not depend on the order the fixture's JSON was
// written in.
func sortedStrings(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

// publishedProfiles is the profiles block of the node the fixture's
// installation carries, read raw: the keys each profile object writes, before
// any decode that would put a retired key back (Profile.MarshalJSON).
func publishedProfiles(t *testing.T, r *convergeRig) map[string]map[string]json.RawMessage {
	t.Helper()
	b, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	var profiles map[string]map[string]json.RawMessage
	if raw, ok := top["profiles"]; ok {
		if err := json.Unmarshal(raw, &profiles); err != nil {
			t.Fatal(err)
		}
	}
	return profiles
}

// releaseNNode is a policy node whose one profile writes all five retired keys,
// each as a reader of the release behind reads it: the fixture the removal is
// asked to strip whole.
func releaseNNode(t *testing.T) json.RawMessage {
	t.Helper()
	node := currentNode()
	node["profiles"] = map[string]any{
		projectpolicy.DefaultProfileName: map[string]any{
			"provider":        "github",
			"cpu":             1,
			"memory":          "512Mi",
			"timeout_class":   "6h",
			"secrets":         []string{"deploy-token"},
			"allow_repos":     []string{"github/acme/app"},
			"claude_accounts": []string{"team-a"},
		},
	}
	node["accounts"] = map[string]any{
		"team-a": map[string]any{"allow_repos": []string{"github/acme/app"}},
	}
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := projectpolicy.Decode(raw); err != nil || !found {
		t.Fatalf("the fixture is not a node this release reads (found=%v): %v\n%s", found, err, raw)
	}
	return raw
}

// releaseNNodeWithoutProvider is the same node with the provider left out, the
// one key whose removal the reader refuses.
func releaseNNodeWithoutProvider(t *testing.T) json.RawMessage {
	t.Helper()
	raw := releaseNNode(t)
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	var profiles map[string]map[string]json.RawMessage
	if err := json.Unmarshal(top["profiles"], &profiles); err != nil {
		t.Fatal(err)
	}
	delete(profiles[projectpolicy.DefaultProfileName], "provider")
	block, err := json.Marshal(profiles)
	if err != nil {
		t.Fatal(err)
	}
	top["profiles"] = block
	out, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

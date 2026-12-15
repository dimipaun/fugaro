package cli

//fugaro:labels update

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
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

// retiredProfileKeysYAML is a local config whose standard profile still carries
// claude_accounts — the state the file of an installation of the release behind
// is in, and the state the reported loop was observed in: one named account the
// profile serves, over the repositories it admits (D3), so the publish derives
// the account block from the list and the file is one this release loads.
const retiredProfileKeysYAML = "claude_accounts:\n" +
	"  team-a: { allow_data_to: [acme/app] }\n" +
	"profiles:\n" +
	"  standard: { provider: github, cpu: 1, memory: 2Gi, timeout_class: 6h, allow_repos: [github/acme/app], claude_accounts: [team-a] }\n"

// TestUpdatePreviousVersionWithRetiredProfileKeysConverges: an installation a
// release behind whose local config still lists an account on a profile
// converges in ONE `fugaro update` — the policy stage migrates the node, writes
// the profile this same run deploys, and the tail step takes the retired
// claude_accounts out in place — and because the fix is the drift's and not the
// file's (reconciliation F8), the operator's own file keeps the key.
func TestUpdatePreviousVersionWithRetiredProfileKeysConverges(t *testing.T) {
	r := newConvergeRig(t, staleNode(t))
	r.appendConfig(t, retiredProfileKeysYAML)
	// The operator's profile goes in before the copy the door reads is taken:
	// the rig clears FUGARO_CONFIG, so the config `fugaro update` reads and
	// writes is the one this rig left in the XDG projects directory.
	registerInstallation(t, r.initRig)
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Version; got != projectpolicy.Version {
		t.Fatalf("the published node is version %d after one update, want this binary's %d:\n%s", got, projectpolicy.Version, out)
	}
	members, ok := publishedProfiles(t, r)[projectpolicy.DefaultProfileName]
	if !ok {
		t.Fatalf("the migration left profiles.%s out of the node the same update published:\n%s", projectpolicy.DefaultProfileName, out)
	}
	for _, key := range projectpolicy.RetiredProfileKeys {
		if _, ok := members[key]; ok {
			t.Errorf("profiles.%s still writes %s after the update: the retired keys are the update's to remove in place, with no version bump\n%s",
				projectpolicy.DefaultProfileName, key, out)
		}
	}
	if lc := updatedConfig(t).Profiles[projectpolicy.DefaultProfileName]; len(lc.ClaudeAccounts) == 0 {
		t.Errorf("the local config lost its claude_accounts: the retired key leaves the published node, and the operator's own file is the operator's")
	}
}

// TestUpdateStopsRepublishingRetiredProfileKeys: the second update right after
// the first finds nothing to publish for the retired keys. The first update
// republishes the node whole — Profile.MarshalJSON writes claude_accounts back
// for a release N−1 reader (P1) — and the tail step takes it out again, so a
// drift that compared the file's list against the node the run leaves behind
// would fire on every later update and never converge (the second command the
// HARD RULE forbids). The fix is the drift's: a retired key the node is
// correctly missing is not a difference.
func TestUpdateStopsRepublishingRetiredProfileKeys(t *testing.T) {
	r := newConvergeRig(t, staleNode(t))
	r.appendConfig(t, retiredProfileKeysYAML)
	registerInstallation(t, r.initRig)
	first := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	// The precondition: the first update really did publish the key and take it
	// out, so the node the second update reads is one the retired key has left.
	if !strings.Contains(first, "from the published policy") {
		t.Fatalf("the first update removed no retired key, so this test may not have run the step it is about:\n%s", first)
	}

	// The checkout the first run wrote its pin removal into is committed first,
	// the way the person's own step after an update leaves it (the repository
	// stage reads the working tree), so the second run reaches the policy stage
	// this test is about.
	commit(t, r.root, "the first run's own change to the checkout")
	fetched(t, r.root)
	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the second update did not converge: %v\n%s", err, s)
	}
	if strings.Contains(s, "profiles."+projectpolicy.DefaultProfileName+".claude_accounts") {
		t.Errorf("the second update plans a policy publish for claude_accounts, a retired key the node is correctly missing, so the run never settles:\n%s", s)
	}
	if strings.Contains(s, "from the published policy") {
		t.Errorf("the second update removes a retired key the first already took out, so the run did not converge:\n%s", s)
	}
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

// profileAllowReposYAML is a local config whose standard profile still writes
// allow_repos — the state the file of an installation of the release behind is
// in, and the key D4190 retires.
const profileAllowReposYAML = "profiles:\n" +
	"  standard: { provider: github, cpu: 1, memory: 2Gi, timeout_class: 6h, allow_repos: [github/acme/app] }\n"

// TestUpdateSaysProfileAllowReposNoLongerLimits is T2's update half (D4190): a
// local config that still holds profiles.<p>.allow_repos gets one line saying
// the key no longer limits which repositories the profile serves, and the
// update never refuses over it — the key is retired for the reader, and the
// writer is unchanged so a release behind still reads it (F16).
func TestUpdateSaysProfileAllowReposNoLongerLimits(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, profileAllowReposYAML)
	registerInstallation(t, r.initRig)
	out := convergeOn(t, r, []string{"policy-vs-jobs"})

	if !strings.Contains(out, "profiles.standard.allow_repos no longer limits which repositories the profile serves") {
		t.Errorf("the update does not say the profile's allow_repos no longer limits what it serves:\n%s", out)
	}
}

// TestProfileAllowReposNoteExemptsABitbucketTokenProfile: the one profile whose
// own exact allow_repos the decoder still requires (F16) gets no line, because
// it would send its operator to remove a key the next publish refuses to lose.
func TestProfileAllowReposNoteExemptsABitbucketTokenProfile(t *testing.T) {
	const head = "version: 1\nname: aurora\ngcp_project: my-project\nregion: us-central1\nruns_bucket: my-runs\n"
	line := "profiles.standard.allow_repos no longer limits which repositories the profile serves"

	plain, err := localcfg.Parse([]byte(head + profileAllowReposYAML))
	if err != nil {
		t.Fatalf("the fixture a profile writes allow_repos in: %v", err)
	}
	if got := profileAllowReposLines(plain); !slices.Equal(got, []string{line}) {
		t.Errorf("profileAllowReposLines = %v, want the one line %q", got, line)
	}

	bitbucket := head + "profiles:\n" +
		"  standard: { provider: bitbucket, cpu: 1, memory: 2Gi, timeout_class: 6h, secrets: [bitbucket-token], allow_repos: [bitbucket/workspace-a/repo-a] }\n"
	lc, err := localcfg.Parse([]byte(bitbucket))
	if err != nil {
		t.Fatalf("the fixture a profile mounts the Bitbucket token in: %v", err)
	}
	if got := profileAllowReposLines(lc); len(got) != 0 {
		t.Errorf("profileAllowReposLines = %v, want none: a profile that mounts bitbucket-token must keep its own exact list, so the update says nothing about it", got)
	}
}

package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// update_profile_keys_test.go holds the job-model pins (docs/job-model,
// implementation-plan.md P2, P4 and P5): `fugaro update` takes the retired profile
// keys out of the published policy and the local config in place, and the node
// it leaves is one a release N reader still reads, so the removal carries no
// version bump (reconciliation F8).

// TestUpdateRemovesRetiredJobShapeKeys: a node an older release published still
// carries the retired keys, and this release's tail step takes them out in
// place, leaving the cpu and memory every reader still needs.
func TestUpdateRemovesRetiredJobShapeKeys(t *testing.T) {
	r := newConvergeRig(t, currentNode()) // doctor appends policy-vs-jobs only for a node it reads, and that check is this fixture's staleness
	out := convergeOn(t, r, []string{"policy-vs-jobs"})

	profiles := publishedProfiles(t, r)
	if len(profiles) == 0 {
		t.Fatalf("the update published no profiles, so this test may not have run the step it is about:\n%s", out)
	}
	for name, members := range profiles {
		for _, key := range config.RetiredJobShapeKeys {
			if _, ok := members[key]; ok {
				t.Errorf("profiles.%s still writes %s after the update: the retired keys are the update's to remove in place, with no version bump\n%s",
					name, key, out)
			}
		}
		for _, key := range []string{"cpu", "memory"} {
			if _, ok := members[key]; !ok {
				t.Errorf("profiles.%s lost %s: only the retired keys leave the node, and every reader this release ships still needs these\n%s",
					name, key, out)
			}
		}
	}
}

// TestReleaseNReaderAfterRemoval: the node the removal leaves is a node this
// release's reader reads, with no version bump (reconciliation F8): the check
// is the real reader, and cpu and memory are the document's own still.
func TestReleaseNReaderAfterRemoval(t *testing.T) {
	raw := releaseNNode(t)
	stripped, removed, err := projectpolicy.RemoveRetiredJobShapeKeys(raw)
	if err != nil {
		t.Fatalf("RemoveRetiredJobShapeKeys: %v", err)
	}
	if got, want := sortedStrings(removed), sortedStrings(config.RetiredJobShapeKeys); !reflect.DeepEqual(got, want) {
		t.Fatalf("removed %v, want every retired key %v: the fixture writes them all, so the removal is wrong",
			removed, config.RetiredJobShapeKeys)
	}
	if _, found, err := projectpolicy.Decode(stripped); err != nil || !found {
		t.Fatalf("the reader refuses the node after the removal (found=%v): %v\n%s", found, err, stripped)
	}
	for _, key := range []string{"cpu", "memory"} {
		if !bytes.Contains(stripped, []byte(`"`+key+`"`)) {
			t.Errorf("the removal took %s out of the profile, and it is not a retired key:\n%s", key, stripped)
		}
	}
}

// TestReleaseN1ReaderAfterProviderRemoval: the node P4's removal leaves still
// validates under the rules release N+1 (0.42.x) reads a node with, which
// stopped requiring a provider (P3), so its runner and service decode it; what
// that release's Admits then answers is the window the owner accepted
// (docs/design/update-in-flight.md). The removal names provider, and the node
// carries no version bump.
func TestReleaseN1ReaderAfterProviderRemoval(t *testing.T) {
	raw := releaseNNode(t)
	stripped, removed, err := projectpolicy.RemoveRetiredJobShapeKeys(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(removed, "provider") {
		t.Fatalf("removed %v, want provider among them", removed)
	}
	if bytes.Contains(stripped, []byte(`"provider"`)) {
		t.Fatalf("the node still writes provider:\n%s", stripped)
	}
	p, found, err := projectpolicy.Decode(stripped)
	if err != nil || !found {
		t.Fatalf("the stripped node is refused (found=%v): %v", found, err)
	}
	if p.Version != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d: the removal bumps nothing", p.Version, projectpolicy.Version)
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
// any decode drops a key the struct no longer carries.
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
	if raw, ok := top["job_shapes"]; ok {
		if err := json.Unmarshal(raw, &profiles); err != nil {
			t.Fatal(err)
		}
	}
	return profiles
}

// releaseNNode is a policy node whose one profile writes every retired key,
// each as a reader of the release behind reads it: the fixture the removal is
// asked to strip whole.
func releaseNNode(t *testing.T) json.RawMessage {
	t.Helper()
	node := currentNode()
	node["job_shapes"] = map[string]any{
		projectpolicy.DefaultJobShapeName: map[string]any{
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

// retiredJobShapeKeysYAML is a local config whose standard profile still carries
// claude_accounts — the state the file of an installation of the release behind
// is in, and the state the reported loop was observed in: one named account the
// profile serves, over the repositories it admits (D3), so the publish derives
// the account block from the list and the file is one this release loads.
const retiredJobShapeKeysYAML = "claude_accounts:\n" +
	"  team-a: { allow_data_to: [acme/app] }\n" +
	"job_shapes:\n" +
	"  standard: { provider: github, cpu: 1, memory: 2Gi, timeout_class: 6h, allow_repos: [github/acme/app], claude_accounts: [team-a] }\n"

// TestUpdatePreviousVersionWithRetiredJobShapeKeysConverges: an installation a
// release behind whose local config still lists an account on a profile
// converges in ONE `fugaro update` — the policy stage migrates the node, writes
// the profile this same run deploys, and the tail step takes the retired
// claude_accounts out in place — and because the fix is the drift's and not the
// file's (reconciliation F8), the operator's own file keeps the key.
func TestUpdatePreviousVersionWithRetiredJobShapeKeysConverges(t *testing.T) {
	r := newConvergeRig(t, staleNode(t))
	r.appendConfig(t, retiredJobShapeKeysYAML)
	// The operator's profile goes in before the copy the door reads is taken:
	// the rig clears FUGARO_CONFIG, so the config `fugaro update` reads and
	// writes is the one this rig left in the XDG projects directory.
	registerInstallation(t, r.initRig)
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Version; got != projectpolicy.Version {
		t.Fatalf("the published node is version %d after one update, want this binary's %d:\n%s", got, projectpolicy.Version, out)
	}
	members, ok := publishedProfiles(t, r)[projectpolicy.DefaultJobShapeName]
	if !ok {
		t.Fatalf("the migration left profiles.%s out of the node the same update published:\n%s", projectpolicy.DefaultJobShapeName, out)
	}
	for _, key := range config.RetiredJobShapeKeys {
		if _, ok := members[key]; ok {
			t.Errorf("profiles.%s still writes %s after the update: the retired keys are the update's to remove in place, with no version bump\n%s",
				projectpolicy.DefaultJobShapeName, key, out)
		}
	}
}

// TestUpdateStopsRepublishingRetiredJobShapeKeys: the second update right after
// the first finds nothing to publish for the retired keys: the first takes them
// out of the node and the local config, so a drift that compared the two would
// otherwise fire on every later update and never converge (the second command
// the HARD RULE forbids).
func TestUpdateStopsRepublishingRetiredJobShapeKeys(t *testing.T) {
	r := newConvergeRig(t, staleNode(t))
	r.appendConfig(t, retiredJobShapeKeysYAML)
	registerInstallation(t, r.initRig)
	first := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	// The precondition: the first update really did take the keys out of the
	// local config, so neither file nor node holds one for the second update.
	if !strings.Contains(updateLogs(t), "from the local config's job_shapes") {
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
	if strings.Contains(s, "job_shapes."+projectpolicy.DefaultJobShapeName+".claude_accounts") {
		t.Errorf("the second update plans a policy publish for claude_accounts, a retired key the node is correctly missing, so the run never settles:\n%s", s)
	}
	if strings.Contains(s, "from the published policy") {
		t.Errorf("the second update removes a retired key the first already took out, so the run did not converge:\n%s", s)
	}
}

// retiredLocalKeysYAML is a local config whose standard profile still writes
// every retired key: the file of an installation of the release behind.
const retiredLocalKeysYAML = "job_shapes:\n" +
	"  standard:\n" +
	"    provider: github\n" +
	"    cpu: 1\n" +
	"    memory: 2Gi\n" +
	"    # the job's timeout\n" +
	"    timeout_class: 6h\n" +
	"    secrets: [deploy-key]\n" +
	"    allow_repos: [github/acme/app]\n" +
	"    claude_accounts: [default]\n"

// TestUpdateRemovesRetiredLocalJobShapeKeys is job-model P5's update half: the
// keys a profile no longer has leave every profile of the local config in
// place, in one line naming them, and what the profile is stays. The red step
// is the local config keeping claude_accounts.
func TestUpdateRemovesRetiredLocalJobShapeKeys(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, retiredLocalKeysYAML)
	registerInstallation(t, r.initRig)
	out := convergeOn(t, r, []string{"policy-vs-jobs"})

	if !strings.Contains(updateLogs(t), "removed secrets, allow_repos, claude_accounts, timeout_class, provider from the local config's job_shapes") {
		t.Errorf("the update does not name the keys it removed:\n%s", out)
	}
	data := readFileString(t, installationConfigPath())
	for _, line := range []string{"    provider: github\n    cpu", "timeout_class: 6h", "secrets: [deploy-key]", "allow_repos: [github/acme/app]", "claude_accounts: [default]"} {
		if strings.Contains(data, line) {
			t.Errorf("%q is still in the local config:\n%s", line, data)
		}
	}
	if strings.Contains(data, "# the job's timeout") {
		t.Errorf("the comment above a removed key stayed behind:\n%s", data)
	}
	if pr := updatedConfig(t).JobShapes["standard"]; pr.CPU != 1 || pr.Memory != "2Gi" {
		t.Errorf("profiles.standard = %+v, want what the profile is kept", pr)
	}
}

// TestRewriteFlowProfileKeepsTheProfile: a flow-style profile loses only its
// retired keys, and one that held nothing else stays defined, empty.
func TestRewriteFlowProfileKeepsTheProfile(t *testing.T) {
	src := []byte("name: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\njob_shapes:\n  big: { provider: github, cpu: 4, secrets: [a] }\n  only: { secrets: [a], timeout_class: 6h }\n")
	out, err := rewriteFlowProfile(src, "big")
	if err == nil {
		out, err = rewriteFlowProfile(out, "only")
	}
	if err != nil {
		t.Fatalf("rewriting the flow profiles: %v\n%s", err, src)
	}
	lc, err := localcfg.Parse(out)
	if err != nil {
		t.Fatalf("the rewrite does not parse: %v\n%s", err, out)
	}
	if _, ok := lc.JobShapes["only"]; !ok {
		t.Errorf("profiles.only is gone:\n%s", out)
	}
	if got := lc.JobShapes["big"]; got.CPU != 4 {
		t.Errorf("profiles.big = %+v, want cpu kept:\n%s", got, out)
	}
	for _, key := range []string{"secrets", "timeout_class", "provider"} {
		if strings.Contains(string(out), key) {
			t.Errorf("%s is still in the file:\n%s", key, out)
		}
	}
}

// forgeDefaultsYAML is the local config of an installation a release behind
// left: the per-forge default beside standard, both naming a provider.
const forgeDefaultsYAML = "job_shapes:\n" +
	"  standard:\n" +
	"    provider: github\n" +
	"    cpu: 1\n" +
	"    memory: 2Gi\n" +
	"  standard-bitbucket:\n" +
	"    provider: bitbucket\n" +
	"    cpu: 1\n" +
	"    memory: 2Gi\n"

// forgeDefaultsNode is the node that release published for that config.
func forgeDefaultsNode() map[string]any {
	n := currentNode()
	n["job_shapes"] = map[string]any{
		"standard":           map[string]any{"provider": "github", "cpu": 1, "memory": "2Gi"},
		"standard-bitbucket": map[string]any{"provider": "bitbucket", "cpu": 1, "memory": "2Gi"},
	}
	return n
}

// forgeDefaultsRig is the converge rig over that installation, with the
// project's repositories read as their default branches serve them and the
// workflow app naming jobProfile ("" names none).
func forgeDefaultsRig(t *testing.T, jobProfile string) *convergeRig {
	t.Helper()
	r := newConvergeRig(t, forgeDefaultsNode())
	r.appendConfig(t, forgeDefaultsYAML)
	registerInstallation(t, r.initRig)
	stubEnrolledRepos(t, func(ctx context.Context, in enrolledIn) ([]repoView, []string) {
		views, patterns := checkoutView(ctx, in)
		for _, v := range views {
			if v.Cfg == nil {
				continue
			}
			w := v.Cfg.Workflows["app"]
			w.JobShape = jobProfile
			v.Cfg.Workflows["app"] = w
		}
		return views, patterns
	})
	return r
}

// TestUpdateRemovesProfileProvider is P4's red step: a node and a local config
// a release behind wrote carry provider on every profile, and the update takes
// it out of both in place.
func TestUpdateRemovesProfileProvider(t *testing.T) {
	r := forgeDefaultsRig(t, "")
	out := convergeOn(t, r, []string{"policy-vs-jobs"})
	for name, members := range publishedProfiles(t, r) {
		if _, ok := members["provider"]; ok {
			t.Errorf("profiles.%s still writes provider in the published policy:\n%s", name, out)
		}
	}
	if pairs := retiredLocalJobShapeKeys([]byte(readFileString(t, installationConfigPath()))); len(pairs) > 0 {
		t.Errorf("the local config's profiles keep %v:\n%s", pairs, readFileString(t, installationConfigPath()))
	}
	if got := convergeNode(t, r).Version; got != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d: the removal bumps nothing", got, projectpolicy.Version)
	}
}

// TestUpdateRemovesUnnamedForgeDefault: standard-bitbucket, which no workflow
// of the project names, leaves the local config and the published policy, and
// standard stays.
func TestUpdateRemovesUnnamedForgeDefault(t *testing.T) {
	r := forgeDefaultsRig(t, "")
	out := convergeOn(t, r, []string{"policy-vs-jobs"})
	if _, ok := updatedConfig(t).JobShapes["standard-bitbucket"]; ok {
		t.Errorf("the local config keeps standard-bitbucket, which no workflow names:\n%s", out)
	}
	profiles := publishedProfiles(t, r)
	if _, ok := profiles["standard-bitbucket"]; ok {
		t.Errorf("the published policy keeps standard-bitbucket, which no workflow names:\n%s", out)
	}
	if _, ok := profiles["standard"]; !ok {
		t.Errorf("the published policy lost standard:\n%s", out)
	}
	if !strings.Contains(updateLogs(t), "removed standard-bitbucket from the local config") {
		t.Errorf("the update does not say what it removed:\n%s", out)
	}
}

// TestUpdateKeepsNamedForgeDefault: a workflow that names standard-bitbucket
// keeps it in both documents, and one short line names that workflow.
func TestUpdateKeepsNamedForgeDefault(t *testing.T) {
	r := forgeDefaultsRig(t, "standard-bitbucket")
	out := convergeOn(t, r, []string{"policy-vs-jobs"})
	if _, ok := updatedConfig(t).JobShapes["standard-bitbucket"]; !ok {
		t.Errorf("the local config lost standard-bitbucket, which a workflow names:\n%s", out)
	}
	if _, ok := publishedProfiles(t, r)["standard-bitbucket"]; !ok {
		t.Errorf("the published policy lost standard-bitbucket, which a workflow names:\n%s", out)
	}
	line := "kept job_shapes.standard-bitbucket: named by acme/app (app)"
	if !strings.Contains(out, line) {
		t.Errorf("the update does not print %q:\n%s", line, out)
	}
}

// TestUpdateKeepsForgeDefaultWithARunOnItsJob: a run a release behind placed on
// standard-bitbucket's job is still served by the credentials service, which
// re-reads the node's profiles on every call, so the profile stays in both
// documents until a later update finds its job idle.
//
// Mutation (run, restored): skip forgeDefaultBusy — the profile leaves both.
func TestUpdateKeepsForgeDefaultWithARunOnItsJob(t *testing.T) {
	r := forgeDefaultsRig(t, "")
	job := gcp.ProfileJobName("standard-bitbucket", "app")
	r.run.SetJob(job, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: "standard-bitbucket", gcp.LabelEntry: "app",
	}, "")
	r.run.Start(job)
	out := convergeOn(t, r, []string{"policy-vs-jobs"})
	if _, ok := updatedConfig(t).JobShapes["standard-bitbucket"]; !ok {
		t.Errorf("the local config lost standard-bitbucket while a run is on its job:\n%s", out)
	}
	if _, ok := publishedProfiles(t, r)["standard-bitbucket"]; !ok {
		t.Errorf("the published policy lost standard-bitbucket while a run is on its job:\n%s", out)
	}
	if line := "kept job_shapes.standard-bitbucket: a run is on " + job; !strings.Contains(out, line) {
		t.Errorf("the update does not print %q:\n%s", line, out)
	}
}

// TestForgeDefaultKeptForAnUnexpandedPattern: an allow-list pattern the update
// could not expand is repositories nobody read, which may name the profile.
func TestForgeDefaultKeptForAnUnexpandedPattern(t *testing.T) {
	r := forgeDefaultsRig(t, "")
	stubEnrolledRepos(t, func(ctx context.Context, in enrolledIn) ([]repoView, []string) {
		views, _ := checkoutView(ctx, in)
		return views, []string{"bitbucket/ws/*"}
	})
	out := convergeOn(t, r, []string{"policy-vs-jobs"})
	if _, ok := updatedConfig(t).JobShapes["standard-bitbucket"]; !ok {
		t.Errorf("the local config lost standard-bitbucket, which an unread repository may name:\n%s", out)
	}
	if line := "kept job_shapes.standard-bitbucket: named by bitbucket/ws/* (unread)"; !strings.Contains(out, line) {
		t.Errorf("the update does not print %q:\n%s", line, out)
	}
}

// TestForgeDefaultUsersKeepsForAnUnreadRepository: a repository the update
// cannot read may name the profile, so it counts as a user.
func TestForgeDefaultUsersKeepsForAnUnreadRepository(t *testing.T) {
	users := forgeDefaultUsers([]repoView{{Repo: "acme/dark", Unread: "no fugaro.yaml on the default branch"}}, []string{"standard-bitbucket"})
	if got := users["standard-bitbucket"]; !slices.Equal(got, []string{"acme/dark (unread)"}) {
		t.Errorf("users = %v, want the unread repository", got)
	}
}

func localKeysEngine(t *testing.T, yaml string, o *initOptions) (*initEngine, string) {
	t.Helper()
	r := newInitRig(t)
	r.appendConfig(t, yaml)
	o.door = updateDoor.name
	e := rigEngine(t, r, o)
	return e, r.cfg
}

// TestUpdatePlanOnlyKeepsRetiredLocalJobShapeKeys: --plan-only writes nothing,
// so the keys stay in the file and the run says so.
func TestUpdatePlanOnlyKeepsRetiredLocalJobShapeKeys(t *testing.T) {
	e, path := localKeysEngine(t, retiredLocalKeysYAML, &initOptions{planOnly: true})
	before := readFileString(t, path)
	e.removeRetiredLocalJobShapeKeys()
	if got := readFileString(t, path); got != before {
		t.Errorf("--plan-only changed the local config:\n%s", got)
	}
	if w := strings.Join(e.r.res.Warnings, "\n"); !strings.Contains(w, "--plan-only writes nothing") || !strings.Contains(w, "secrets") {
		t.Errorf("warnings = %q, want the kept keys named with --plan-only writes nothing", w)
	}
}

// TestUpdateRemovesRetiredKeysFromFlowStyleProfile: a profile spelled as a flow
// mapping loses its retired keys through the step, and keeps cpu.
func TestUpdateRemovesRetiredKeysFromFlowStyleProfile(t *testing.T) {
	e, path := localKeysEngine(t, "job_shapes:\n  big: { provider: github, cpu: 4, secrets: [a] }\n", &initOptions{})
	e.removeRetiredLocalJobShapeKeys()
	data := readFileString(t, path)
	if pairs := retiredLocalJobShapeKeys([]byte(data)); len(pairs) > 0 {
		t.Errorf("the local config's profiles keep %v:\n%s", pairs, data)
	}
	lc, err := localcfg.Parse([]byte(data))
	if err != nil {
		t.Fatalf("the rewrite does not parse: %v\n%s", err, data)
	}
	if got := lc.JobShapes["big"]; got.CPU != 4 {
		t.Errorf("profiles.big = %+v, want cpu kept:\n%s", got, data)
	}
}

// TestUpdateRetiredJobShapeKeysWriteNothingElse: the step's write is a migration
// that asks no role, so the node it writes differs from the node it read only by
// the retired keys and the whole profiles forgeDefaultsGone names; every other
// member, a key this release does not know included, is carried as it was read.
//
// Mutation (run, restored): drop a second profile in withoutRetiredJobShapeKeys — this fails.
func TestUpdateRetiredJobShapeKeysWriteNothingElse(t *testing.T) {
	node := forgeDefaultsNode()
	node["a_later_release_key"] = map[string]any{"kept": true}
	profiles := node["job_shapes"].(map[string]any)
	profiles["standard"].(map[string]any)["claude_accounts"] = []any{"default"}
	profiles["standard"].(map[string]any)["a_later_profile_key"] = "kept"
	profiles["big"] = map[string]any{"cpu": 4, "memory": "8Gi", "secrets": []any{"deploy-key"}}
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}

	out, removed, err := withoutRetiredJobShapeKeys(raw, []string{"standard-bitbucket"})
	if err != nil {
		t.Fatalf("withoutRetiredJobShapeKeys: %v", err)
	}

	var want, got map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("the written node does not parse: %v\n%s", err, out)
	}
	wantProfiles := want["job_shapes"].(map[string]any)
	delete(wantProfiles, "standard-bitbucket")
	for _, pr := range wantProfiles {
		for _, key := range config.RetiredJobShapeKeys {
			delete(pr.(map[string]any), key)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the written node differs from the read node by more than the retired keys and profiles.standard-bitbucket:\ngot  %s\nwant %v", out, want)
	}
	if !slices.Contains(removed, "job_shapes.standard-bitbucket") || !slices.Contains(removed, "claude_accounts") {
		t.Errorf("removed = %v, want the profile and the retired keys named", removed)
	}
}

// version15Node is currentNode as release 0.52.0 published it: its one job
// shape is under profiles, with a retired provider on it.
func version15Node() map[string]any {
	n := currentNode()
	n["version"] = 15
	n["profiles"] = map[string]any{"standard": map[string]any{"provider": "github", "cpu": 1, "memory": "2Gi"}}
	return n
}

// TestProfileProviderGoesOnAVersion15Node: the in-flight line is asked before
// the policy stage, so the node it reads still says profiles.
func TestProfileProviderGoesOnAVersion15Node(t *testing.T) {
	r := newConvergeRig(t, version15Node())
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	_, db, err := budgetDBFor(t.Context(), e.lc)
	if err != nil {
		t.Fatal(err)
	}
	if !e.jobShapeProviderGoes(t.Context(), db) {
		t.Error("the update takes a profile's provider off a version-15 node and does not say so")
	}
}

// TestEnginesMoveReadsAVersion15Node: the stage runs before the policy stage
// migrates the node (R11).
func TestEnginesMoveReadsAVersion15Node(t *testing.T) {
	r := newConvergeRig(t, version15Node())
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	p, err := (&enginesMoveStage{e: e}).publishedNode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.JobShapes["standard"]; !ok {
		t.Errorf("the node read has job shapes %v, want standard", p.JobShapeNames())
	}
}

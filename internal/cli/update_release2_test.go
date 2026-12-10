package cli

//fugaro:labels update

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// update_release2_test.go is X3's own tests: release 2 empties the retired
// members from the installation's own config and from the published policy node
// (docs/model-credentials-routing, R25).
//
// # What "drops" means here
//
// The node's retired members are emptied in place rather than taken out of the
// format: a release-1 image, and a paused run that resumes on one, still reads
// the policy (F63), so the version is not bumped and the members stay decodable.
// The config's own members are the ones `fugaro update` owns end to end, so it
// takes them out of the file it writes.
//
// # What this task does not reach
//
// Two of the members X3's acceptance names are NOT emptied from the node, and
// the pull request records why rather than hiding it in a comment:
//
//   - `craft_credentials`, and the pools in their old shape (`craft_pools`). The
//     routing table's own pools (`model_routing.pools`) still resolve their
//     members through the first — DecodeStrict holds them to
//     config.ValidatePublishedPools against it, and the credentials service
//     reads a pool's members through config.PoolMembers against it — so
//     emptying it refuses the node the migration just wrote; and the publish
//     derives `model_routing.pools` from `craft_pools`, so emptying that one
//     drops the table's pools with it. They wait for the release that carries
//     the table's own credentials and takes the old-shape blocks out of the
//     format.
//   - The pool marker `cascade`, whose readers span internal/cli,
//     internal/craft, internal/creds, internal/routing, internal/runner and
//     internal/projectpolicy. Removing it is the task that takes `routing.claude`
//     out of the format outright.

// release2RetiredLocalYAML is an installation at release 1 whose own config
// still carries every member release 2 retires from the file: the spread switch,
// the cascade's fallback and threshold, and the per-stage account choice.
const release2RetiredLocalYAML = routingMigrateLocalYAML + `subscription_spread: true
credential_cascade: { fallback: auto, wait_threshold: 20m }
stages:
  review: { claude_account: ada }
`

// release2MigratedLocalYAML is an installation already migrated to the table —
// the config release 1 leaves — that still writes the retired members: the state
// `fugaro update` finds on its second run, where the table is the marker and the
// migration has nothing to move.
const release2MigratedLocalYAML = `version: 1
name: aurora
gcp_project: aurora-gcp
region: us-east5
runs_bucket: fugaro-runs-aurora-gcp
claude_accounts:
  ada: { allow_data_to: [acme/api] }
repos:
  acme/api: {}
model_routing:
  - match: claude-haiku-4-5
    chain:
      - { kind: pool, pool: cascade }
pools:
  - { name: cascade, members: [ada], rule: failover }
credentials:
  - { name: ada, type: claude-oauth }
subscription_spread: true
credential_cascade: { fallback: auto, wait_threshold: 20m }
stages:
  review: { claude_account: ada }
`

// release2Node is a published policy node as release 1 leaves it: the table
// key RT4 publishes with its entries, the account-stage keys the config stated,
// and the members release 2 retires. It is the node `fugaro update` meets.
// The budget is the enforced ceiling a node stating the paid cascade fallback
// must carry, so the reader serves it (D152).
func release2Node() []byte {
	return []byte(`{"version":` + itoa(projectpolicy.Version) + `,` +
		`"claude_account_stages":{"review":"ada"},` +
		`"model_routing":{"entries":[{"match":"claude-*","chain":[{"kind":"anthropic"}]}]},` +
		`"subscription_spread":true,` +
		`"craft_pools":[{"name":"cascade","members":["ada"],"legacy_open":true}],` +
		`"craft_credentials":[{"name":"ada","type":"claude-oauth"}],` +
		`"credentials":{"fallback":"auto","wait_threshold":"20m"},` +
		`"budget":{"mode":"enforce","per_run_usd":1}}`)
}

// TestUpdateDropsTheOldMembers: `fugaro update` takes release 2's retired
// members out of the installation's own config and empties them from the
// published node in place, and writes the release-2 migration marker the
// job-model switch reads.
//
// The red step is the config half: before this task the members are still
// written, and the marker is not set.
func TestUpdateDropsTheOldMembers(t *testing.T) {
	e, path, _ := routingMigrateRig(t, routingMigrateRepoYAML)
	e.lc = parseLocalConfig(t, release2RetiredLocalYAML)
	convergeTail(t, e, path, nil)

	written := parseLocalConfigBytes(t, readFile(t, path))
	if written.SubscriptionSpread != nil {
		t.Errorf("the installation's config still writes subscription_spread: %v", *written.SubscriptionSpread)
	}
	if c := written.CredentialCascade; c != nil && (c.Fallback != "" || c.WaitThreshold != "") {
		t.Errorf("the installation's config still writes the cascade's retired members: fallback=%q wait_threshold=%q", c.Fallback, c.WaitThreshold)
	}
	if len(written.ClaudeAccountStages) > 0 {
		t.Errorf("the installation's config still writes the account-stage keys: %v", written.ClaudeAccountStages)
	}

	// The node half: the migration `fugaro update` runs over the published node
	// empties the retired members in place and writes release 2's marker.
	out, changes, err := projectpolicy.Migrate(release2Node())
	if err != nil {
		t.Fatalf("the node a release-1 installation published is refused: %v", err)
	}
	if len(changes) == 0 {
		t.Fatalf("the migration changed nothing, so the node carries no release-2 marker:\n%s", out)
	}
	pol, found, err := projectpolicy.Decode(out)
	if err != nil || !found {
		t.Fatalf("the migrated node is one the reader refuses (%v, found=%v):\n%s", err, found, out)
	}
	if pol.ModelRouting == nil || pol.ModelRouting.MigratedRelease < 2 {
		t.Errorf("the node's model_routing carries no release-2 marker: %+v\n%s", pol.ModelRouting, out)
	}
	if pol.SubscriptionSpread != nil && *pol.SubscriptionSpread {
		t.Errorf("the node still spreads subscriptions: %s", out)
	}
	if len(pol.ClaudeAccountStages) > 0 {
		t.Errorf("the node still carries the account-stage keys: %s", out)
	}
	if c := pol.Credentials; c != nil && (c.Fallback != "" || c.WaitThreshold != "") {
		t.Errorf("the node still carries the credentials block's retired members: fallback=%q wait_threshold=%q", c.Fallback, c.WaitThreshold)
	}
	// The members stay decodable and are written empty, not removed: a release-1
	// image reads the node, and the later release that takes them out of the
	// format has a member to remove.
	for _, member := range []string{`"claude_account_stages":{}`, `"subscription_spread":false`} {
		if !bytes.Contains(out, []byte(member)) {
			t.Errorf("the node does not carry %s, so the member left the format rather than being emptied:\n%s", member, out)
		}
	}
	// craft_credentials and craft_pools are kept, not emptied: the routing
	// table's own pools resolve their members through them (DecodeStrict's
	// ValidatePublishedPools against the first, and the publish derives the
	// table's pools from the second), so emptying either refuses the node the
	// migration just wrote. This assertion is the deferral's pin, not a claim
	// that the acceptance is met: the release that carries the table's own
	// credentials takes them out.
	if len(pol.CraftPools) == 0 || len(pol.CraftCredentials) == 0 {
		t.Errorf("the node lost the craft blocks the routing table still resolves through: %s", out)
	}
}

// TestPublishWritesReleaseTwosNode: the node this release publishes is one
// release 2 has emptied and marked, whichever door writes it — the marker and
// the emptying are one edit, run over the bytes the publish writes, and never a
// stamp on a node whose retired members are still there. The job-model switch
// reads that marker as "release 2's migration ran" (update_job_model.go), so a
// node claiming an emptying nobody ran is what the finding is about.
func TestPublishWritesReleaseTwosNode(t *testing.T) {
	f := newProjectFixture(t, routeTableConfig)
	var node map[string]any
	if err := json.Unmarshal(release2Node(), &node); err != nil {
		t.Fatal(err)
	}
	// The allow-list the release-1 node carries: a publish that would write an
	// empty one asks for a terminal, and this test is about the retired members.
	node["allow_repos"] = []any{"github/acme/app"}
	f.db.Set(projectpolicy.PathShared(), node)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("a publish over a release-1 node was refused: %v", err)
	}
	raw := nodeJSON(t, f, projectpolicy.PathShared())
	pol, found, err := projectpolicy.Decode([]byte(raw))
	if err != nil || !found || pol == nil {
		t.Fatalf("the node this release published is one the reader refuses (%v, found=%v):\n%s", err, found, raw)
	}
	if pol.ModelRouting == nil || pol.ModelRouting.MigratedRelease < 2 {
		t.Errorf("the published node carries no release-2 marker: %s", raw)
	}
	if pol.SubscriptionSpread != nil && *pol.SubscriptionSpread {
		t.Errorf("the published node still spreads subscriptions: %s", raw)
	}
	if len(pol.ClaudeAccountStages) > 0 {
		t.Errorf("the published node still carries the account-stage keys: %s", raw)
	}
	if c := pol.Credentials; c != nil && (c.Fallback != "" || c.WaitThreshold != "") {
		t.Errorf("the published node still carries the credentials block's retired members: fallback=%q wait_threshold=%q", c.Fallback, c.WaitThreshold)
	}
}

// TestUpdateConvergesFromRelease1: an installation already at release 1's
// config — the table written, the migration with nothing left to move — still
// converges with one `fugaro update`: the retired members leave the file, and a
// second update changes nothing, byte for byte.
func TestUpdateConvergesFromRelease1(t *testing.T) {
	e, path, _ := routingMigrateRig(t, routingMigrateRepoYAML)
	e.lc = parseLocalConfig(t, release2MigratedLocalYAML)
	convergeTail(t, e, path, nil)

	once := readFile(t, path)
	written := parseLocalConfigBytes(t, once)
	if written.SubscriptionSpread != nil {
		t.Fatalf("a release-1 installation did not converge: spread=%v", written.SubscriptionSpread)
	}
	if c := written.CredentialCascade; c != nil && (c.Fallback != "" || c.WaitThreshold != "") {
		t.Fatalf("a release-1 installation kept the cascade's retired members: fallback=%q wait_threshold=%q", c.Fallback, c.WaitThreshold)
	}
	if len(written.ClaudeAccountStages) > 0 {
		t.Fatalf("a release-1 installation kept the account-stage keys: %v", written.ClaudeAccountStages)
	}
	if len(written.ModelRouting) == 0 {
		t.Fatalf("the converge dropped the table, which is release 1's own marker: %+v", written.ModelRouting)
	}

	// The second run, on the file the first one left: nothing changes.
	second, _, _ := routingMigrateRig(t, routingMigrateRepoYAML)
	second.lc = parseLocalConfigBytes(t, once)
	second.path = path
	convergeTail(t, second, path, once)
	if now := readFile(t, path); !bytes.Equal(once, now) {
		t.Errorf("the second update changed a converged installation:\n--- first\n%s\n--- second\n%s", once, now)
	}
}

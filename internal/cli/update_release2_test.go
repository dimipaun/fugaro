package cli

import (
	"bytes"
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
// The node's retired members — `craft_credentials`, `craft_pools`,
// `subscription_spread`, the `credentials` block and the account-stage keys —
// still have readers in this release (the credentials service, the runner's
// mixed-credentials account choice, and the publish that copies the choice from
// the config), and those readers are not this task's files. Emptying one would
// refuse every call a migrated installation makes, so X3 leaves them where they
// are and the PR records the deferral. What it does reach is the release-2
// marker the job-model switch waits on (`model_routing.migrated_release`) and
// the installation's own retired keys.

// release2RetiredLocalYAML is an installation at release 1 whose own config
// still carries every member release 2 retires from the file: the spread switch
// and the cascade's fallback and threshold.
const release2RetiredLocalYAML = routingMigrateLocalYAML + `subscription_spread: true
credential_cascade: { fallback: auto, wait_threshold: 20m }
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
// members out of the installation's own config and writes the release-2
// migration marker into the published node, in place — the marker the job-model
// switch reads.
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

	// The node half: the migration `fugaro update` runs over the published node
	// writes release 2's marker in place.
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

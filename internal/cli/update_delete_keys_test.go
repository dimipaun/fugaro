package cli

//fugaro:labels update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_delete_keys_test.go is KS15's own half of the release (R7, D3005): the
// container a project owner's `fugaro update` deletes once the credentials
// service's bundle holds its value and no job mounts it, and the four things
// that may never happen beside it -- an operator's update deleting anything, a
// secret that is not a copied model container being deleted at all, a grant
// still in Terraform's state while its container goes, and a deletion that
// leaves no line in the step's record.
//
// The rig is the managed retirement's (newManagedRetireRig), because the
// release runs in exactly that flow and through exactly that gate: the
// container leaves the state before the plan, the plan deletes the operator
// grants that are left, the apply lands, and the run's last step deletes the
// container through Secret Manager's API. What this file adds is the switch:
// the service turned on for this repository in the local config, the bundle the
// service serves it from, and the container itself, live and labelled.
//
// The checkout is an `api-key` one, and that is not an accident of the fixture:
// a repository's own `anthropic-api-key` container is the one model credential
// this tree's copy enters under a marker naming a container of the repository's
// own (copyRepositoryKeys, update_keys.go), so it is the one credential R7's
// class reaches. A Claude account's OAuth token is entered in the bundle under
// the account's name as a plain scalar carrying no marker (D3015), so no
// release reads it -- a limit of this chunk's class and not of its rule, and the
// whole of it is named in the pull request.
//
// Nothing here reads a fact off the code's own sentences where the world's is
// available: the deletion is read off the fake's delete log, the order off the
// repository root's own terraform calls beside it, and the record off the file
// a run writes.

// releasedKeyName is the logical name of the container this file's runs
// release: the repository's own Anthropic key.
const releasedKeyName = config.AnthropicSecret

// releasedKeyAddr is its address in the repository root, as
// deploy/terraform/gcp/modules/repo/secrets.tf declares it and
// infra.RepoSpec.Addresses produces it.
const releasedKeyAddr = `module.repo.google_secret_manager_secret.this["` + releasedKeyName + `"]`

// releasedGrantAddr is one operator grant on that container: the module's own
// for_each key is "<logical> <member> <role>".
func releasedGrantAddr(member, role string) string {
	return `module.repo.google_secret_manager_secret_iam_member.operator["` + releasedKeyName + " " + member + " " + role + `"]`
}

// releasedKeyID is the repository's own container for that name, as Secret
// Manager names it: gcp.SecretID of the repository's slug, which is the ID
// infra's copyRepositoryKeys writes its pair's repoID with. One string with
// three readers -- the copy's pair, the bundle's marker and the delete -- so a
// test that spelled it three times could agree with itself while the run acted
// on another container.
func releasedKeyID(t *testing.T) string {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	return gcp.SecretID(slug, releasedKeyName)
}

// releaseEntryKey is the bundle entry the copy writes this repository's own key
// into: the family's own key for the repository and the credential
// (credsvc.RepoCredentialKey), which is what copiedModelContainer reads the
// marker back out of.
func releaseEntryKey(t *testing.T) string {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	key, err := credsvc.RepoCredentialKey(slug, config.AnthropicKeyAccount)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// releaseBundleDoc is the bundle the credentials service serves this repository
// from, in the two entries such a bundle really holds: the project's own
// Anthropic key under the project's name (config.AnthropicSecret, tier B),
// which is the entry the switch's readiness is read off for an `api-key`
// repository, and the copy's own entry for the key this repository holds as its
// own (the family's key, which is the one copiedModelContainer reads a marker
// back out of).
//
// marker is whether the family entry carries the marker naming the container it
// was read out of and the version it read; marker false is the entry a person
// wrote by hand, the one shape no release may act on however equal its bytes.
func releaseBundleDoc(t *testing.T, value, markerVersion string, marker bool) []byte {
	t.Helper()
	src := credsvc.ProviderKeySource{}
	if marker {
		src = credsvc.ProviderKeySource{Container: releasedKeyID(t), Version: markerVersion}
	}
	return []byte(config.AnthropicSecret + ": " + credsValue(t, "project") + "\n" +
		copyEntryDoc(releaseEntryKey(t), value, anthropicAPIURL, providerAuthXAPIKey, src))
}

// deleteKeysState is the repository's state (retireStateDoc) with the released
// container's own rows added: the container, and -- for the ordering test -- the
// operator grant on it, which the plan deletes once the container is out of the
// state.
func deleteKeysState(t *testing.T, o retireOpts, grants []string) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(retireStateDoc(t, o)), &doc); err != nil {
		t.Fatal(err)
	}
	root := doc["values"].(map[string]any)["root_module"].(map[string]any)
	rows := root["resources"].([]any)
	rows = append(rows, map[string]any{
		"address": releasedKeyAddr, "mode": "managed", "type": "google_secret_manager_secret", "name": "this",
		"values": map[string]any{"secret_id": releasedKeyID(t)},
	})
	for _, addr := range grants {
		rows = append(rows, map[string]any{
			"address": addr, "mode": "managed", "type": "google_secret_manager_secret_iam_member", "name": "operator",
			"values": map[string]any{"secret_id": releasedKeyID(t), "role": "roles/secretmanager.secretVersionAdder"},
		})
	}
	root["resources"] = rows
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// deleteKeysPlan is the repository root's plan: the retirement's own rows plus
// the delete of each grant whose container the configuration no longer produces.
// A grant is unprotected, so the plan is what deletes it -- the container never
// is (its module carries prevent_destroy), which is why its address leaves the
// state instead.
func deleteKeysPlan(t *testing.T, grants []string) string {
	t.Helper()
	plan := []planChange{
		retireChange(retireSvcAddr, "google_service_account", "delete"),
		retireJobUpdate(),
		retireChange(retireRegistryAddr, "google_artifact_registry_repository", "create"),
	}
	for _, addr := range grants {
		plan = append(plan, retireChange(addr, "google_secret_manager_secret_iam_member", "delete"))
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.2", "resource_changes": plan})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// newDeleteKeysRig is the world one release runs in: an `api-key` repository of
// a managed project with the credentials service switched on for it, its own
// Anthropic container stored and labelled in the cloud, the bundle holding the
// copy's entry for it, and the state still holding the container (and, where
// asked, the operator grants on it).
//
// The container is seeded with the same value the bundle's entry carries, so
// what the release compares is the marker's version alone and the value is one
// string a test can assert the absence of everywhere.
func newDeleteKeysRig(t *testing.T, doc []byte, grants []string) *retireRig {
	t.Helper()
	o := retireOpts{protection: true, keptAsNote: true, apiKey: true}
	r := newManagedRetireRig(t, o)
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	// The service the bundle is served from, answered rather than left to the
	// jobs fake: the copy stage's guard reads the credentials service's release
	// before it writes an entry of the family, and on a release older than that
	// family it refuses the write and the stage skips -- which is what a
	// deployment behind this release does, and what keeps this rig's release
	// the only thing it tests. (A call no fake implements fails the test.)
	svc := newRunServiceSkew(t)
	svc.deployedService(credentialsImage(keyCredentialSince), credentialsImage(keyCredentialSince))
	providerKeyEndpoint(t, r.run, svc)
	// The switch, as the owner's own update leaves it: the block the config
	// carries is the service the installation has, the record on the
	// repository's entry is what this repository's runs were served from
	// (the switch reads the two together), and the published
	// node is the allow-list R12's third condition reads (F32) -- without it the
	// record's writer answers "the project publishes no allowed models" and
	// holds the mounts, however ready the bundle is.
	db := buildBudgetForRig(t, r.initRig)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), currentPolicyNodeServing())
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.appendConfig(t, "credentials_service: { url: "+credentialsServiceURL+" }\n")
	markSwitchRepoRecord(t, r.initRig, "acme/sandbox", true)
	// The grant the root's own apply made when it was applied with the service
	// on, in the installation's own state: the evidence the upgrade's backfill
	// reads, and the state this repository is really in.
	seedRepoState(t, r.initRig, slug, repoStateGrantAddress)
	putSwitchBundle(t, r.initRig, doc)
	r.sm.Seed(releasedKeyID(t), map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: r.label, gcp.LabelSecret: releasedKeyName,
	}, []byte(credsValue(t, "model")))
	r.script["show -json@repo"] = map[string]any{"stdout": deleteKeysState(t, o, grants)}
	r.script["show@repo"] = map[string]any{"stdout": deleteKeysPlan(t, grants)}
	r.save(t)
	return r
}

// runDeleteKeysUpdate runs the one command a person runs and answers the whole
// of what they read: the screen, the refusal and the run's own log (the
// release's lines are Details, which are the log's and never the terminal's).
func runDeleteKeysUpdate(t *testing.T, r *retireRig) string {
	t.Helper()
	before := logNames(t, "update")
	out, errOut, err := executeStdin(t, "", "update")
	text := out + errOut + logsAdded(t, before, "update")
	if err != nil {
		t.Fatalf("fugaro update stopped (exit %d): %v\n%s", ExitCode(err), err, text)
	}
	return text
}

// repoStepCount is repoSteps' own count read without testing.T: the delete's
// callback runs on the fake server's goroutine, where a t.Fatalf would end the
// wrong one.
func repoStepCount(r *retireRig) int {
	b, err := os.ReadFile(r.log)
	if err != nil {
		return -1
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if line == "" {
			continue
		}
		var c struct {
			Args []string `json:"args"`
			Dir  string   `json:"dir"`
		}
		if json.Unmarshal([]byte(line), &c) != nil {
			continue
		}
		if filepath.Base(c.Dir) == "repo" && len(c.Args) > 0 {
			n++
		}
	}
	return n
}

// TestUpdateDeletesTheOldSecretsWithARunInFlight is R6 and the owner's
// requirement of 2026-11-09 together, for this release's own step: while runs
// are in flight the update names the deletion in ONE short line beside the count
// -- the step that can reach a run, named rather than denied -- and the runs it
// names keep everything they hold.
//
// The line is read off the update door's own note over a run really in flight,
// and it is the whole of what this test adds: the deletion itself, and the fact
// that it reaches no run (the container is one no job mounts, and a run is
// served its key by the service), are the release tests' business above.
func TestUpdateDeletesTheOldSecretsWithARunInFlight(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	markSwitchRepoRecord(t, r.initRig, "acme/app", true)
	// The door reads the installation's own copy of the config, which the
	// converge rig registered before the mark above was written (it clears
	// FUGARO_CONFIG): without this the run reads a config that still says this
	// repository is not served, and the note would be about another state.
	registerInstallation(t, r.initRig)
	startRunInFlight(t, r)
	got := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", repoPluginPinCheckID}))
	if !strings.Contains(got, "model container:") {
		t.Fatalf("the note does not name this release's deletion over an installation whose repository the credentials service serves:\n%s", got)
	}
	line := ""
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "model container:") {
			line = l
			break
		}
	}
	if !strings.HasPrefix(line, "  ") {
		t.Errorf("the deletion's line is not one of the lines under the count: %q", line)
	}
	if n := len(strings.Fields(line)); n > 15 {
		t.Errorf("the deletion's line is %d words, and the note's lines are one short line each: %q", n, line)
	}
	if !strings.Contains(line, "deleted") {
		t.Errorf("the line does not say what happens to the container: %q", line)
	}
	for _, banned := range []string{"wait for", "finish first", "refus"} {
		if strings.Contains(got, banned) {
			t.Errorf("the note asks the run's owner to act (%q):\n%s", banned, got)
		}
	}
}

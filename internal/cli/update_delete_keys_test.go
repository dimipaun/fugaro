package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	// (infra.CredentialsServiceServes reads the two together), and the published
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

// TestOnlyACopiedUnmountedModelContainerIsDeleted is KS15's whole acceptance in
// one run: for a per-repository model container whose newest value the
// credentials service's bundle already holds and that no job mounts, a project
// owner's `fugaro update` releases it -- the name leaves the set the root is
// planned with, the container's address leaves Terraform's state, the plan
// deletes the operator grants that are left, the apply lands, and the last step
// deletes the container through Secret Manager's API. No .tf file changes and no
// prompt is asked: the whole of it is the one command.
//
// The second case is the read that may not act: the same live, labelled,
// unmounted container, with a bundle entry carrying NO marker -- one a person
// wrote by hand. Equal bytes are not a copy, and deleting on them would take a
// value the service was never served from this container.
func TestOnlyACopiedUnmountedModelContainerIsDeleted(t *testing.T) {
	value := credsValue(t, "model")
	t.Run("a copied, unmounted container is deleted", func(t *testing.T) {
		r := newDeleteKeysRig(t, releaseBundleDoc(t, value, "1", true), nil)
		text := runDeleteKeysUpdate(t, r)
		if got := r.sm.Deleted(); !slices.Equal(got, []string{releasedKeyID(t)}) {
			t.Fatalf("deleted %v, want exactly the released container %s:\n%s", got, releasedKeyID(t), text)
		}
		if !strings.Contains(text, "deleted the repository's model container "+releasedKeyID(t)) {
			t.Errorf("the run does not say which container it deleted:\n%s", text)
		}
		// The address leaves the state before the plan: the module's
		// prevent_destroy leaves no plan that could delete it, so the removal is
		// what makes the container's disappearance the plan's own business in
		// the only direction left -- the grants.
		if call := strings.Join(flatten(r.ran(t, "state rm")), " "); !strings.Contains(call, releasedKeyAddr) {
			t.Errorf("the state removal did not take the released container's address out: %s", call)
		}
		// The release is a deletion of a secret, and no line of the run carries
		// its value.
		assertNoValue(t, text, value)
	})
	t.Run("an entry the copy did not write is left alone", func(t *testing.T) {
		r := newDeleteKeysRig(t, releaseBundleDoc(t, value, "", false), nil)
		text := runDeleteKeysUpdate(t, r)
		if got := r.sm.Deleted(); len(got) != 0 {
			t.Errorf("an entry carrying no marker released %v, want nothing", got)
		}
		if strings.Contains(text, "deleted the repository's model container") {
			t.Errorf("the run reported a deletion it did not make:\n%s", text)
		}
		// The run says where the container is instead: nothing is removed from
		// Terraform's state and nothing is deleted, and the line names the
		// container it is about (unmounted, and still holding its value).
		if !strings.Contains(text, "what is in Secret Manager stays there") ||
			!strings.Contains(text, releasedKeyID(t)) {
			t.Errorf("nothing says what happened to the repository's model key:\n%s", text)
		}
		if call := strings.Join(flatten(r.ran(t, "state rm")), " "); strings.Contains(call, releasedKeyAddr) {
			t.Errorf("an entry carrying no marker took the container's address out of the state: %s", call)
		}
	})
}

// TestAnOperatorsUpdateDeletesNothing: only a project owner's update releases a
// container (F36, D3006), and an operator's -- a person whose credentials may
// write versions of the bundle but not set its IAM policy -- deletes nothing and
// is told who can. The probe is KS2's own, asked before any container is read,
// so the answer cannot differ between the writers of this document.
func TestAnOperatorsUpdateDeletesNothing(t *testing.T) {
	r := newDeleteKeysRig(t, releaseBundleDoc(t, credsValue(t, "model"), "1", true), nil)
	// Held on the bundle's container, and empty: exactly the reach the probe
	// tells a project owner from an operator by (testIamPermissions answers an
	// empty list, never a refusal).
	r.sm.SetHeldPermissions(credsvc.BundleSecretID(initProjectName))
	text := runDeleteKeysUpdate(t, r)
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("an operator's update deleted %v, want nothing: a container is released by a project owner alone (D3006)", got)
	}
	if !strings.Contains(text, "no model container was deleted") || !strings.Contains(text, "project owner of "+initProject) {
		t.Errorf("the operator's update does not say that nothing was deleted and who can delete it:\n%s", text)
	}
	if !strings.Contains(text, "run fugaro update yourself") {
		t.Errorf("the operator's update does not name the command that finishes the release:\n%s", text)
	}
	if strings.Contains(text, "deleted the repository's model container") {
		t.Errorf("the operator's update reported a deletion:\n%s", text)
	}
}

// TestANonModelSecretIsNeverDeleted: the release's class is one container wide.
// The repository's git credential sits in a live, labelled, unmounted container
// of its own, and it is not a model one: no release reads it, however unmounted
// it is, and its container outlives the update that deleted the model one.
func TestANonModelSecretIsNeverDeleted(t *testing.T) {
	value := credsValue(t, "model")
	r := newDeleteKeysRig(t, releaseBundleDoc(t, value, "1", true), nil)
	// The git token storedRepoSecrets seeded, which is the one other container
	// this repository owns in the fake.
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	gitToken := gcp.SecretID(slug, "bitbucket-token")
	text := runDeleteKeysUpdate(t, r)
	got := r.sm.Deleted()
	if !slices.Equal(got, []string{releasedKeyID(t)}) {
		t.Fatalf("deleted %v, want the released model container alone (%s):\n%s", got, releasedKeyID(t), text)
	}
	if slices.Contains(got, gitToken) {
		t.Errorf("the git credential's container was deleted: %v", got)
	}
	if r.sm.Latest(gitToken) == nil {
		t.Errorf("the git credential's container is gone from the project")
	}
	if r.sm.Destroyed() != nil {
		t.Errorf("a secret version was destroyed: %v", r.sm.Destroyed())
	}
	if strings.Contains(text, "deleted the repository's model container "+gitToken) {
		t.Errorf("the run reported deleting a secret that is not a copied model container:\n%s", text)
	}
	assertNoValue(t, text, value)
}

// TestTheGrantsLeaveStateBeforeTheContainerIsDeleted is R7's order, and the
// module's own declarations are what force it: a container carries
// prevent_destroy, so no plan can delete it and its address leaves Terraform's
// state first; a grant left in the state fails the next apply once the container
// is gone (KS15's red step), so the plan that deletes the grants runs before the
// container's deletion and never after it. The order is read off the repository
// root's own terraform calls, and the delete's position off that same log at the
// moment the delete was made.
func TestTheGrantsLeaveStateBeforeTheContainerIsDeleted(t *testing.T) {
	grant := releasedGrantAddr("owner@example.invalid", "secretVersionAdder")
	r := newDeleteKeysRig(t, releaseBundleDoc(t, credsValue(t, "model"), "1", true), []string{grant})

	var mu sync.Mutex
	stepsAtDelete := -1
	r.sm.OnDelete = func(string) {
		mu.Lock()
		defer mu.Unlock()
		if stepsAtDelete == -1 {
			stepsAtDelete = repoStepCount(r)
		}
	}
	text := runDeleteKeysUpdate(t, r)

	if got := r.sm.Deleted(); len(got) != 1 {
		t.Fatalf("deleted %v, want the released container alone:\n%s", got, text)
	}
	if !strings.Contains(text, "delete "+grant) {
		t.Errorf("the plan does not delete the operator grant left on the released container:\n%s", text)
	}
	rm, plan, apply := retirementOrder(t, r, text)
	mu.Lock()
	at := stepsAtDelete
	mu.Unlock()
	if at == -1 {
		t.Fatalf("no delete reached Secret Manager:\n%s", text)
	}
	if !(rm < plan && plan < apply) {
		t.Fatalf("the repository root's own steps are not state rm (%d) -> plan (%d) -> apply (%d)", rm, plan, apply)
	}
	if at <= apply {
		t.Errorf("the container was deleted after %d of the repository root's steps and the apply is step %d: the delete comes after the apply and never before it", at, apply)
	}
	// The grant is unprotected, so it is the plan that deletes it and never the
	// state removal: the two addresses of one release leave by two different
	// doors, which is the whole of why the order is what it is.
	if call := strings.Join(flatten(r.ran(t, "state rm")), " "); strings.Contains(call, grant) {
		t.Errorf("the state removal took the unprotected grant out instead of letting the plan delete it: %s", call)
	}
}

// TestEachDeletionIsRecorded is plan §2's rule for this step: every deletion of
// a secret leaves an audit line in the step's record, naming the container and
// never its value. A deletion that passes no Terraform plan check is exactly the
// one a person has to be able to read back, so the line is the record's own row
// -- the one the console draws.
func TestEachDeletionIsRecorded(t *testing.T) {
	value := credsValue(t, "model")
	r := newDeleteKeysRig(t, releaseBundleDoc(t, value, "1", true), nil)
	text := runDeleteKeysUpdate(t, r)
	if got := r.sm.Deleted(); len(got) != 1 {
		t.Fatalf("deleted %v, want the released container alone:\n%s", got, text)
	}
	up := updateRecordFor(t, initProjectName)
	row := recordedRow(t, up, releasedKeyAddr)
	if row.Kind != "secret container" {
		t.Errorf("the record's row for %s is a %q, want the container the run deleted: %+v", releasedKeyAddr, row.Kind, row)
	}
	if row.SecretID != releasedKeyID(t) || row.Logical != releasedKeyName {
		t.Errorf("the record's row = %+v, want the container's Secret Manager ID %s and its logical name %s", row, releasedKeyID(t), releasedKeyName)
	}
	if row.Kept != "" {
		t.Errorf("the record's row carries Kept %q for a container the run deleted: the row reads as one whose value is kept", row.Kept)
	}
	if !strings.Contains(row.Cause, "credentials service serves") {
		t.Errorf("the record's row does not say why the container could go: %q", row.Cause)
	}
	if !row.Protected {
		t.Errorf("the record's row is not protected, though prevent_destroy is what made the state removal the way it left")
	}
	assertNoValue(t, text, value)
	for _, got := range up.Retire {
		assertNoValue(t, got.Address+got.Cause+got.SecretID+got.Logical+got.Kept, value)
	}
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

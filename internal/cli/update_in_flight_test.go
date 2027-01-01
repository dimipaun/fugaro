package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/versionstamp"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// update_in_flight_test.go is the owner's requirement of 2026-11-09: `fugaro
// update` is safe while runs are in flight, always, and a test says so.
// docs/design/update-in-flight.md is the audit this file pins, step by step —
// what a run that bootstrapped under the PREVIOUS release can observe or lose
// while the update applies.
//
// The fixture is the update door's own (update_converge_test.go's convergeRig),
// an installation one release behind, plus a run of its repository running
// across the update: a real budget session — the registry entry the database
// counts as running, the ledger a lease writes, the counters a settled call
// writes, the outcome it ends with — and a real run record and review session
// in the runs bucket. Nothing here stands in for the run's own writes, because
// the claim is about them.

// The run: its repository is the fixture's, its id is one a launcher writes.
const (
	inFlightRunID  = "20261109-042800-d84f"
	inFlightSigner = "fugaro-token-signer@init-project.iam.gserviceaccount.com"
	inFlightAPIKey = "AIzaSyFakeWebApiKeyForTheUpdateTest000"
	inFlightOwner  = "owner@example.invalid"
	// pausedRunID is the run of the same repository that suspended itself across
	// the update: the paused chain the count's line names (PR6). resumedRunID is
	// the run that continues it after the update.
	pausedRunID   = "20261109-042900-1a2b"
	resumedRunID  = "20261109-050000-7c3d"
	pausedSession = "3f1a0c92-5e4b-4a7d-9c2e-1b8f0d6a4e21"
	// A full commit id (gitops.ValidCommitSHA): the checkpoint a suspend pushes
	// and a resume checks out.
	pausedCheckpoint = "0123456789abcdef0123456789abcdef01234567"
	// inFlightRecipeName is the repository recipe the run in flight bootstrapped
	// from, and the one the update publishes as the project's copy beside it
	// (spec §10, acceptance 8).
	inFlightRecipeName = "nightly"
	inFlightRecipeText = "version: 1\nname: " + inFlightRecipeName + "\nsteps:\n  - review: { max_rounds: 1 }\n"
)

// pausedRunAt is the instant the service recorded the paused run's resume for,
// in the pause the two overdue sub-tests plant: the run's own minute, so the
// window a resumer scan covers (an hour under the instant) holds resumedRunID —
// and weeks before any run of this suite, so the pause is one nothing brought
// back in time.
var pausedRunAt = time.Date(2026, 11, 9, 4, 29, 0, 0, time.UTC)

// TestUpdateLeavesARunInFlightRunning: an installation one release behind,
// updated while a run of its own repository is in flight. The update converges
// — `fugaro update` stays the whole upgrade — the runs are named once and the
// run goes on, and every write the run makes afterwards still lands: its lease,
// the ledger and the counters that lease settles, the outcome it ends with, and
// its record and review session in the runs bucket.
//
// The fixture carries a paused run beside the running one (PR6): a chain that
// suspended itself before the update, whose record, node, saved session and
// chain ledger the update rewrites nothing of, and which the run that resumes it
// picks up afterwards. The count is the running run and the paused one — a
// paused chain is in flight the way a running one is (PR12, D3195) — the update
// waits for it exactly as it waits for the run that is going, and the paused run
// is a fact of its own under the count's line.
//
// The run holds a layer and a recipe of its own — the layer its task carried and
// the repository recipe it bootstrapped from — and its repository stands under a
// cap above the project's ceiling (spec §10, acceptance 8). `update` names the
// repository's leftovers, writes nothing of them (release B migrates nothing,
// D3305/XB5) and leaves the cap node where it stands, and the run finishes on the
// two documents it started with: its record still names them, and every write it
// makes afterwards still lands.
func TestUpdateLeavesARunInFlightRunning(t *testing.T) { updateLeavesARunInFlightRunning(t, false) }

// TestUpdateMovesTheLayoutWithRunsInFlight is the same update over a bucket
// that still holds the repo settings under their old name.
func TestUpdateMovesTheLayoutWithRunsInFlight(t *testing.T) {
	updateLeavesARunInFlightRunning(t, true)
	if data, err := os.ReadFile(filepath.Join(strings.TrimPrefix(updatedConfig(t).Bucket, "file://"), filepath.FromSlash(config.ReposKey))); err != nil || !strings.Contains(string(data), "\ntemplates:") {
		t.Errorf("the published settings are not on the new names (%v):\n%s", err, data)
	}
	if _, err := os.Stat(filepath.Join(strings.TrimPrefix(updatedConfig(t).Bucket, "file://"), filepath.FromSlash(legacyReposKey))); !os.IsNotExist(err) {
		t.Errorf("the old object is still in the bucket: %v", err)
	}
	if _, err := os.Stat(filepath.Join(strings.TrimPrefix(updatedConfig(t).Bucket, "file://"), filepath.FromSlash(config.ReposKey))); err != nil {
		t.Errorf("the object is not under its new name: %v", err)
	}
}

func updateLeavesARunInFlightRunning(t *testing.T, oldLayout bool) {
	// The two-repository fixture I1's other end-to-end tests run on (R22,
	// acceptance 7): the update this test watches applies while the runs are in
	// flight for a project whose every repository is read from its default
	// branch, which is what makes each write the run goes on making one the
	// update could have moved.
	a := newAnywhereRig(t, v3Node(nil))
	r := a.convergeRig
	// The rig's project is a managed one (newInitRig's own marks, and the
	// reason TN1's stop — T3 of docs/managed-flag-ergonomics — lets this update
	// through), and the credentials the gate's own record is written with are
	// this test's to stub: no shared fixture stubs the person's identity for
	// the whole package.
	isolateGateCredentials(t)
	// IS5's step is one of the writes this run makes while the run is going, so
	// the fixture carries what it acts on: the operator's workflow_secrets
	// block and one name's project copy. The copy is a Secret Manager container
	// and a node of the database — neither of them anything a run holds — and
	// the assertions at the end are that it happened and that the run still owns
	// every write it makes afterwards.
	operatorIdentity(t)
	r.appendConfig(t, "workflow_secrets:\n  deploy-token: { allow_data_to: [acme/*] }\n")
	// The map the release behind serves, in the member that release spelled: the
	// policy stage migrates it while both runs are in flight, which is the write
	// the owner's requirement names — no step of an update refuses a policy write
	// over a run, and the node this run publishes carries the map in its new form.
	// The file is registered below, so the member is one `fugaro update` finds in
	// the local config the way an installation of the release behind has it.
	r.appendConfig(t, "image_map:\n  acme/app: app\n")
	// The release behind's per-credential list: the update strips it from the
	// file while the runs are in flight, and the run reads none of it.
	r.appendConfig(t, "claude_accounts:\n  ada: { allow_data_to: [acme/app] }\n")
	// The effort the release behind kept on a review level, already moved into
	// the config: the update publishes it to the node while the runs go on.
	r.appendConfig(t, "crafts:\n  senior-review: { effort: high }\n")
	registerInstallation(t, r.initRig)
	// registerInstallation has just copied the rig's own config over the file
	// the run reads, so the two facts the anywhere fixture needs are written
	// again: both repositories on one code host, and the credentials service
	// every read goes through (the installer's copy carries neither).
	anywhereProjectConfig(t, a.mint.url)
	r.seedProjectKey(t, "deploy-token")
	// The deployed rules are the release behind's document and not a stand-in:
	// the add-only assertion below is a diff against what a run of that release
	// was granted by.
	r.db.SetRules(previousRulesDocument(t))
	before := rulePaths(t, r.db.Rules())
	// The layer the run's task carries, where the bucket holds it: the document
	// the migration edits and republishes, and the one the run's record names.
	// It goes in before this test serves the bucket from a directory, so the
	// plant below carries it (liftConvergeBucket's own read of the map).
	//
	// The bucket is that directory and not the rig's map-backed fake for the
	// reason the migration's own tests read it from one: the fake drops every
	// write, and the Layer stage verifies the object it published by reading it
	// back — a write it cannot see would stop the update at the layer.
	if oldLayout {
		records[legacyReposKey] = toOldRepos.Replace(inFlightLayer())
		t.Cleanup(func() { delete(records, legacyReposKey) })
	} else {
		records[config.ReposKey] = toOldRepos.Replace(inFlightLayer())
	}
	dir := liftConvergeBucket(t)
	run := startRunInFlight(t, r)
	holds := holdRunInFlight(t, r, run, dir)
	held := startPausedRunInFlight(t, r, false)
	// The release bound answers for this binary's own release, so the update
	// really raises the required-CLI stamp while the runs are in flight: the one
	// node the stamp moves is one no run reads, and the raise is the step this
	// test's own claim is read over.
	stampReleaseAnswers(t, http.StatusOK)

	out := convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"})
	if lc, err := localcfg.Load(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")); err != nil || len(lc.ClaudeAccounts["ada"].AllowDataTo) != 0 {
		t.Errorf("the update left the account's list in the config (err %v)", err)
	}

	// One note, one fact per line: the runs are in flight and the update leaves
	// them running. No refusal, and never a request to wait — the owner's ruling
	// of 2026-11-09, and the reason the policy stage's refusal is not a thing
	// this door does any more. The count is the running run and the paused one (a
	// suspended run's execution has ended and released its lease, R12, so the
	// count reads the service's node and the run's own record to name it at all,
	// PR6), and the count's own sentence is untouched by that: the paused figure
	// is one of the lines under it.
	line := inFlightLine(t, out)
	if h, _ := r.db.Value(budget.PathHoldGlobal).(map[string]any); h == nil || h["on"] == true {
		t.Errorf("the hold on new runs after the update is %v, want one set and lifted", h)
	}
	if !strings.Contains(line, "2 runs in flight: update waits for none and changes nothing they hold") {
		t.Errorf("the update's note does not count the running run and the paused one in its own sentence: %q", line)
	}
	if !strings.Contains(line, "\n  paused: 1 run among them, held by a pause that still stands") {
		t.Errorf("the update's note does not say that one of the two is a run a pause still stands over: %q", line)
	}
	for _, banned := range []string{"wait for them", "refus", "finish first, then"} {
		if strings.Contains(line, banned) {
			t.Errorf("the update's note asks the operator to act (%q): %q", banned, line)
		}
	}
	// What the note claims is what holds whatever this update does: it never
	// asks a run to finish first and it rewrites nothing a run holds. It does
	// NOT claim the runs are unaffected — the budget mode's raise can bind one
	// at its next lease, and the steps that can are named (the table test
	// below).
	for _, want := range []string{"waits for none", "changes nothing they hold"} {
		if !strings.Contains(line, want) {
			t.Errorf("the update's note does not say %q: %q", want, line)
		}
	}
	if want := "repo settings: a task stored before this update may not start: launch it again"; !strings.Contains(line, want) {
		t.Errorf("the update's note does not say %q: %q", want, line)
	}
	if strings.Contains(line, "unaffected") {
		t.Errorf("the update's note claims the runs are unaffected, which the budget mode's raise can make false: %q", line)
	}

	// The run finishes on its own layer and recipe: the record it bootstrapped
	// with still names the two documents it read, and no step of the update
	// rewrote either — the layer object the run resolved against is the object
	// it carried unless another stage of the run had a reason of its own to
	// publish, and the recipe the run's record names is the repository's own
	// file, which release B names and migrates nothing of (spec §10, acceptance
	// 8; XB5). The store and the layer object are the project's; the record is
	// the run's, and no step of an update has a hand on it.
	if got, ok := liftBucketFile(t, holds.dir, recipe.ObjectKey(inFlightRecipeName)); ok && got != holds.recipe {
		t.Errorf("the project's store holds %q for %s after the update, and the run bootstrapped from %q: release B publishes no repository recipe (XB5)",
			got, inFlightRecipeName, holds.recipe)
	}
	rec, err := run.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatalf("reading the run's record after the update: %v", err)
	}
	if rec.Recipe == nil || *rec.Recipe != holds.recipeRec {
		t.Errorf("the run's record names the recipe %+v after the update, want %+v, the one it bootstrapped from: a run in flight finishes on its own copy",
			rec.Recipe, holds.recipeRec)
	}
	if rec.ProjectLayer == nil || *rec.ProjectLayer != holds.layerRec {
		t.Errorf("the run's record names the layer %+v after the update, want %+v, the one its task carried: a run in flight finishes on its own copy",
			rec.ProjectLayer, holds.layerRec)
	}
	// And the cap its repository stands under is the node it stood under before
	// the run: no step of this release writes a cap node (XB5), and the node a
	// run in flight leases against is held by the clamp at read and at the lease
	// (RC2) — the run below leases against it afterwards and every write lands.
	if got := liftJSON(t, r.db.Value(budget.PathCapsRepo(run.slug))); !sameNode(got, liftJSON(t, budget.RepoCaps{
		DailyMicros: microsPtr(200_000_000), PerRunMicros: microsPtr(50_000_000), Repo: "acme/app",
	})) {
		t.Errorf("the repository's cap node is %s after the update, want the node it stood under before the run: release B lowers no cap",
			got)
	}

	// The document the update deployed is this binary's, and it only ADDED to
	// the one the previous release left: every rule path that was there is there
	// byte for byte, which is what makes a rule this release adds — a deny
	// included — unable to take anything away from a run of the older one. The
	// other half of that composition is the generator's own suite:
	// TestRunTokenWritesSurviveThePolicyEdit (internal/budget/rules) fails when
	// any location a run token writes loses its grant.
	if !infra.SameJSON(r.db.Rules(), generatedRules(t)) {
		t.Errorf("the update did not leave this binary's document deployed, so the run below is not under the rules this test reads it against:\n%s", r.db.Rules())
	}
	after := rulePaths(t, r.db.Rules())
	for path, want := range before {
		got, ok := after[path]
		if !ok {
			t.Errorf("/%s was in the document the previous release deployed and is gone: this update may only add", path)
			continue
		}
		if got != want {
			t.Errorf("/%s changed:\n  was %s\n  now %s", path, want, got)
		}
	}

	// The policy is still readable under the marker the update wrote, which is
	// what a run that re-reads it mid-run does: a cascade call reads the node
	// again through the credentials service (docs/design/update-in-flight.md).
	db, err := newBudgetClient(context.Background(), r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := projectpolicy.Read(context.Background(), db)
	if err != nil {
		t.Fatalf("the published policy could not be read after the update: %v", err)
	}
	if !found || p.Version != projectpolicy.Version {
		t.Errorf("the policy reads as found=%v version=%d after the update, want version %d", found, p.Version, projectpolicy.Version)
	}

	// The map's migration landed in the same run, over the runs in flight: the
	// node carries repo_images and no legacy member (U1b's publish, U1c's
	// removal), so a run of the release behind that re-reads the policy mid-run
	// — a cascade call does, through the credentials service — reads a map in
	// the form this release's readers answer. The migration is a policy write,
	// and the requirement's own case is that it needs no run to finish first
	// (docs/design/update-in-flight.md): the runs' writes below are what says the
	// write was made beside them and not before them.
	node := convergeNode(t, r)
	if got := node.Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the node's deep runs coder on %q after the update, want the model the layer held: the engines did not move over the runs in flight", got)
	}
	if got := node.RepoImages["github/acme/app"]; got != "app" || len(node.RepoImages) != 1 {
		t.Errorf("the published node's repo_images reads %v after the update, want the one key of acme/app at github on the entry its legacy map named: the migration did not land over the runs in flight",
			node.RepoImages)
	}
	if node.Crafts == nil || node.Crafts.SeniorReview.Effort != "high" {
		t.Errorf("the published node's crafts = %+v after the update, want the senior-review effort the config states: the effort stage did not publish over the runs in flight", node.Crafts)
	}
	if node.ImageMap != nil {
		t.Errorf("the published node still carries image_map = %v after the update: the step after the credentials service takes the legacy member away in the same run (U1c)", node.ImageMap)
	}
	if !strings.Contains(out, "the repository-to-image map in ") {
		t.Errorf("the run does not say the map it migrated, so the migration the run is read over is one the operator never saw:\n%s", out)
	}

	// The required CLI moved to this release in the same run, over the runs in
	// flight: the stamp is one node no stage of a run reads, so the fence the
	// project's members are held to rises while a run of the release behind
	// keeps going, and that run is neither asked to finish first nor refused
	// (docs/design/update-in-flight.md's version-stamp row).
	var stampRaw json.RawMessage
	stampFound, err := db.Get(context.Background(), versionstamp.Path, &stampRaw)
	if err != nil {
		t.Fatalf("reading the required CLI back after the update: %v", err)
	}
	if !stampFound {
		t.Fatalf("the update left no required CLI at %s: the step this test is read over never ran", versionstamp.Path)
	}
	stamp, present, err := versionstamp.Decode(stampRaw)
	if err != nil {
		t.Fatalf("the required CLI at %s is not a stamp this binary can read: %v", versionstamp.Path, err)
	}
	if !present || stamp.Min != convergeRelease {
		t.Errorf("the required CLI at %s reads present=%v min=%q after the update, want this release (%s): the raise did not land", versionstamp.Path, present, stamp.Min, convergeRelease)
	}

	// The default profile this update writes is a local-config write (S5, R1):
	// it reaches no run, and the run above keeps its record, its ledger and its
	// counters (laterWrites below) while the file the next run of this machine
	// reads carries the profile the policy this same run published names.
	if _, ok := updatedConfig(t).JobShapes[projectpolicy.DefaultJobShapeName]; !ok {
		t.Errorf("the update wrote no profiles.%s while a run was in flight, want the project's default profile",
			projectpolicy.DefaultJobShapeName)
	}

	// TN1's stop over the same two runs (T3), and the reason it is placed here:
	// the installation's own half of the managed fact is taken out of the world
	// — the project's label — and the same `fugaro update` is refused at the
	// head while both runs are still in flight. A run in flight is not a reason
	// to converge a project nobody declared, and the stop is a negative: it asks
	// neither run to finish first (it is before the first stage, so the note
	// above is not even reached) and it takes nothing they hold. The writes
	// below are the two runs' own, made after this refusal as well as after the
	// update, which is what makes them the reading of both.
	r.removeManagedInstallation(t)
	refused, refusedErr, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("fugaro update converged an installation that is not managed with runs in flight:\n%s\n%s", refused, refusedErr)
	}
	refusal := refused + refusedErr + ErrorText(err)
	for _, want := range []string{initProject + " is not managed", "fugaro managed flag"} {
		if !strings.Contains(refusal, want) {
			t.Errorf("the refusal over the runs in flight does not say %q:\n%s", want, refusal)
		}
	}
	if strings.Contains(refusal, "runs in flight") {
		t.Errorf("the stop spoke about the runs in flight, and it asks none of them to finish and changes nothing they hold:\n%s", refusal)
	}

	run.laterWrites(t, r)

	// And the paused run is where the update left it: nothing it holds was
	// rewritten, and the run that resumes it picks the chain up afterwards.
	held.untouched(t, r)
	held.resumes(t, r)

	// IS5's copy ran over the same in-flight run, and what it wrote is not
	// something a run holds: the workflow secret's project copy is in the
	// `fugaro_p_` grammar afterwards, beside the ledger, the counters and the
	// records laterWrites above read back byte for byte.
	if _, found := fakeContainer(t, r.sm, grammarID(t, "deploy-token")); !found {
		t.Errorf("%s is not there after the update: a migration that waits for the runs to finish is the second command the HARD RULE forbids",
			grammarID(t, "deploy-token"))
	}
	if ps, found := projectSecretsOf(t, r.db); !found {
		t.Errorf("%s is not there after the update", creds.PathProjectSecrets())
	} else if _, ok := ps.Rule("deploy-token"); !ok {
		t.Errorf("the record holds no entry for deploy-token after the update: %v", ps.Secrets)
	}
}

// TestUpdateCountsPausedRuns is PR6's own acceptance read against the note: the
// update's in-flight line says how many of the runs in flight are paused. A run
// that suspended itself has ended its execution and released its lease (R12), so
// the registry the count otherwise reads holds no entry of it, and a pause is
// written in two places nothing else reads: the credentials service's node under
// paused/ (C3, R26, D3185) and the run's own record, which is what says the run
// really ended `paused` — the reading a resume itself makes (PR4) and the reason
// a node on its own is not a paused run.
//
// The four cases are the two sides of each of those: a standing pause is counted;
// a pause its launcher cancelled is not, because the chain is over and no guard
// reads it as in flight any more (D3197, pauseStands); a node whose run did not
// end paused is not, because no resume acts on it and the count is not a count of
// the database's leftovers; and a machine with no pause says nothing about one.
// Each is read off the note the door really printed, over a run really in flight
// beside the paused one.
// withoutJobSwitchStep drops the always-kept mapping's step, whose own wording
// names a paused run and is not a pause the update holds.
func withoutJobSwitchStep(got string) string {
	var kept []string
	for _, l := range strings.Split(got, "\n") {
		if !strings.Contains(l, "job model switch:") {
			kept = append(kept, l)
		}
	}
	return strings.Join(kept, "\n")
}

func TestUpdateCountsPausedRuns(t *testing.T) {
	line := func(t *testing.T, paused bool, cancelled bool) string {
		t.Helper()
		r := newConvergeRig(t, v7Node())
		startRunInFlight(t, r)
		if paused {
			startPausedRunInFlight(t, r, cancelled)
		}
		return inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
	}
	t.Run("a standing pause is counted", func(t *testing.T) {
		got := line(t, true, false)
		if !strings.Contains(got, "2 runs in flight: update waits for none and changes nothing they hold") {
			t.Errorf("the note does not count the paused chain beside the running run, whose execution has ended and left the registry, in its own sentence: %q", got)
		}
		if !strings.Contains(got, "\n  paused: 1 run among them, held by a pause that still stands") {
			t.Errorf("the note does not say that one of the two is a run a pause still stands over: %q", got)
		}
	})
	t.Run("a cancelled pause is not", func(t *testing.T) {
		got := line(t, true, true)
		if !strings.Contains(got, "1 run in flight") {
			t.Errorf("the note does not count the running run alone over a chain its launcher cancelled: %q", got)
		}
		if strings.Contains(withoutJobSwitchStep(got), "paused") {
			t.Errorf("the note counts a cancelled pause as a run in flight, and the launcher took that chain out of flight (D3197): %q", got)
		}
	})
	t.Run("a run that did not end paused is not", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		startRunInFlight(t, r)
		// The node is there and nothing cancelled it: what is missing is the run
		// that ended `paused`, which is the half a resume reads.
		startPausedRunWith(t, r.db, false, runstore.StatusSucceeded, time.Now().Add(time.Hour))
		got := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
		if !strings.Contains(got, "1 run in flight") || strings.Contains(withoutJobSwitchStep(got), "paused") {
			t.Errorf("the note counts a node whose run did not end paused as a paused run in flight, and nothing will resume it: %q", got)
		}
	})
	t.Run("a pause past its resume time still stands over nothing", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		startRunInFlight(t, r)
		// The pause is one the orchestrator owes a resume: its time has passed, so
		// it is due and not standing, and the paused line must not claim the update
		// finds it holding a chain (the defect of the fourteen runs the update kept
		// calling in flight). Its chain is still live, though — the orchestrator is
		// about to resume it on a job this update may have rewritten — so the count
		// and the steps still see it (mountsDropReachesPausedRuns).
		startPausedRunWith(t, r.db, false, runstore.StatusPaused, time.Now().Add(-time.Minute))
		got := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
		if !strings.Contains(got, "2 runs in flight") {
			t.Errorf("the note drops a due pause's chain from the count, and it is in flight: the orchestrator resumes it at its tick: %q", got)
		}
		if strings.Contains(got, "\n  paused: ") {
			t.Errorf("the note counts a pause whose resume time has passed as one that still stands, and the orchestrator owes it a resume: %q", got)
		}
		if !strings.Contains(got, "model mounts: a paused run resumes without them") {
			t.Errorf("the note drops a due pause before the steps that reach it, and the mounts this update takes off the job are exactly what the resumed chain meets: %q", got)
		}
	})
	t.Run("no pause, no line", func(t *testing.T) {
		got := line(t, false, false)
		if !strings.Contains(got, "1 run in flight") || strings.Contains(withoutJobSwitchStep(got), "paused") {
			t.Errorf("the note says something about a pause over a machine holding none: %q", got)
		}
	})
	// Requirement 5 of the resume work, from the door a person actually meets
	// before anything changes: a pause past its grace that nothing has resumed
	// is one line naming the command that brings the chain back, and a pause a
	// run has already picked up is no line at all — the mark is what tells a
	// chain the resident orchestrator never reached from one it did.
	t.Run("a pause past its grace with nothing resuming it names the command", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		startRunInFlight(t, r)
		startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
		got := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
		want := "1 paused run is past its resume time and nothing has resumed it, so run `fugaro resume " + task.ShortRun(pausedRunID) + "`"
		if !strings.Contains(got, want) {
			t.Errorf("the note does not name the pause nothing came back to:\n%q\nwant %q", got, want)
		}
	})
	t.Run("a pause whose resume never started is still named and counted", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
		plantResumer(t, resumedRunID, pausedRunID, false)
		got := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
		if !strings.Contains(got, "1 run in flight") || !strings.Contains(got, "`fugaro resume "+task.ShortRun(pausedRunID)+"`") {
			t.Errorf("the note does not name a pause whose resume never started:\n%q", got)
		}
	})
	t.Run("a pause that cannot be read is said", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
		prev := readPauseRecord
		readPauseRecord = func(context.Context, *blobx.Bucket, string, string) (*runstore.Record, error) {
			return nil, errors.New("the bucket did not answer")
		}
		t.Cleanup(func() { readPauseRecord = prev })
		got := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
		if want := "some paused runs could not be read and are not counted: the bucket did not answer"; !strings.Contains(got, want) {
			t.Errorf("the update is silent about a pause it could not read, want %q:\n%s", want, got)
		}
	})
	t.Run("and a pause a run resumed is not named", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		startRunInFlight(t, r)
		startPausedRunWith(t, r.db, false, runstore.StatusPaused, pausedRunAt)
		startResumer(t, resumedRunID, pausedRunID)
		got := inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
		if strings.Contains(got, "fugaro resume") {
			t.Errorf("the note tells a person to resume a pause a run has already picked up, and the service refuses that ask once the mark stands:\n%q", got)
		}
		// Its record stays paused for good, so the count must skip it: 111
		// resumed pauses once read as 85 runs in flight with none running.
		if !strings.Contains(got, "1 run in flight") || strings.Contains(withoutJobSwitchStep(got), "paused") {
			t.Errorf("the note counts a pause a run already resumed as in flight:\n%q", got)
		}
	})
}

// TestRunInFlightSurvivesPolicyBump is CLAUDE.md's HARD RULE read against this
// release's own bump: the installation is one policy version behind (v7Node,
// the node 0.24.0 leaves), a run of its repository has bootstrapped under that
// release, and `fugaro update` raises the node to version 8 while the run keeps
// running. The node's version moves — the policy stage is what carries a
// version-7 node forward, and the migration is the shape-free step the banner
// above the policy stage promises — and every write the run makes afterwards
// still lands, because the bump asks no run to finish first and rewrites
// nothing a run holds.
//
// The difference from TestUpdateLeavesARunInFlightRunning is the version, and
// it is the whole point: that fixture's node is so old the update refuses the
// node as older than the chain's first step in one place and republishes it in
// another, while this one is the ordinary state of an installation the release
// before this one left behind — the window the bump's own migration exists for,
// and the one a person meets on the day they upgrade.
func TestRunInFlightSurvivesPolicyBump(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	run := startRunInFlight(t, r)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Version; got != projectpolicy.Version {
		t.Errorf("after the update the published node is version %d, want this binary's %d: the policy stage did not carry a version-7 node forward, and a run that re-reads the policy mid-run meets a node the release that left it cannot explain", got, projectpolicy.Version)
	}

	// What the run holds is what it held before the update: its record is the
	// one it bootstrapped with, not one the update rewrote or removed.
	ctx := context.Background()
	rec, err := run.store.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("the run's record could not be read after the update: %v", err)
	}
	if rec.Status != runstore.StatusRunning || rec.Stage != "implement" {
		t.Errorf("the run's record reads status %q stage %q after the update, want the running/implement it bootstrapped with: the update rewrote a record a run holds", rec.Status, rec.Stage)
	}

	run.laterWrites(t, r)
}

// TestUpdateSaysNothingWhenNothingRuns: the line is about runs in flight, so an
// installation with none gets the update's ordinary transcript and nothing
// about runs. The converse of the test above, and the reason the line is not
// simply always printed.
func TestUpdateSaysNothingWhenNothingRuns(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))

	out := convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"})

	if strings.Contains(out, "update waits for none") {
		t.Errorf("the update said runs are in flight over an empty registry:\n%s", out)
	}
}

// TestUpdateInFlightLineNamesEveryStepThatCanReachARun: the audit found eight
// steps of the update that can still reach a run in flight — the budget mode's
// raise to enforce, which a session re-reads on every lease while the policy
// node is read once; the policy node itself, which a project routed through the
// credentials cascade re-reads on every model call; the credentials service's
// own replacement; the Bitbucket tokens that same publish carries; the git
// copy the same stage makes into the bundle; the workspace
// credentials node, which the workspace's own service re-reads as it serves, so
// a member this run takes out of the table or an entry it unshares stops being
// served; the creation fact; and a retirement, which deletes an orphaned job and
// takes the executions running on it with it — and the door's note names every
// one this run can take, one short line each.
//
// The rows are the mutation check of that reading: each one turns exactly one
// step on and asserts the line is there, and the others are not. The first row
// is the ordinary update — nothing this run does reaches a run in flight — where
// the note says so, and the alternative to every line here, silence over a step
// that then reaches a run, is the failure the requirement of 2026-11-09 is
// about. Every row is also held to the shape the owner asked for (the count's
// line, then one short line per step) and to the claim the note makes in both
// cases, and to the one it must never make: the budget mode's raise DOES reach a
// run in flight, so "the runs are unaffected" is not a sentence this note may
// print.
func TestUpdateInFlightLineNamesEveryStepThatCanReachARun(t *testing.T) {
	// A published node that turns the cascade on: O3's switch, which is what
	// sends a run's model calls through the credentials service — and so through
	// a policy read per call rather than the runner's one memoized read.
	cascade := map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []string{"*"},
		"routing":     map[string]any{"claude": map[string]any{"via": projectpolicy.RouteCascade}},
	}
	// The same node as the release before this one wrote it: the shape every
	// installation holds while the update that bumps Version converges, and the
	// one the door meets before its policy stage has run.
	behindCascade := map[string]any{
		"version":     projectpolicy.Version - 1,
		"allow_repos": []string{"*"},
		"routing":     map[string]any{"claude": map[string]any{"via": projectpolicy.RouteCascade}},
	}
	for _, tc := range []struct {
		name string
		// node is the published policy node, creds the published WORKSPACE
		// credentials node: the two documents a row turns its own step on with.
		node    map[string]any
		creds   map[string]any
		mode    string
		managed bool
		// extra is what a row adds to the fixture's local config and release
		// what it makes this binary read as.
		extra   string
		release string
		// live is the shared project jobs the installation RUNS, as the Cloud
		// Run fake answers a listing: the triples the retirement of issue #3686
		// reads out of the jobs' own labels. A row with none gets no cloud at
		// all, which is the engine every other row's door speaks to.
		live []liveProjectJob
		// switched is whether the run's job-model gate kept this run's mapping
		// (J4). The row sets the gate's own answer rather than composing the
		// four pieces: what is pinned here is the line's reach, not the gate
		// (update_job_model_test.go) — and the fixture's config maps no
		// workflow, which is why every other row leaves it false.
		switched bool
		// layer is the published repo settings, "" for a row that reads none.
		layer   string
		want    []string
		notWant []string
	}{
		{
			name:    "nothing this update does reaches them",
			mode:    budget.ModeEnforce,
			want:    []string{"1 run in flight", "no step reaches them"},
			notWant: []string{"budget mode", "policy:", "retirement"},
		},
		{
			// The raise is a managed project's alone, and so is the retirement
			// it brings with it (retireTakesExecutions): the two lines travel
			// together, which is why this row does not call the retirement
			// line absent.
			name: "the budget mode's raise", mode: budget.ModeObserve, managed: true,
			want:    []string{"budget mode", "the raise to enforce", "retirement:"},
			notWant: []string{"policy:"},
		},
		{
			name: "the policy a cascade project re-reads", node: cascade, mode: budget.ModeEnforce,
			want:    []string{"1 run in flight", "policy:", "cascade", "next model call"},
			notWant: []string{"budget mode", "retirement"},
		},
		{
			// The same project on the node this upgrade actually reads: the one
			// the release before this wrote, which the policy stage has not
			// migrated yet. The line has to be there — the service re-reads
			// the node per call, and the stage is about to rewrite it — and a
			// reader that decoded the node with the refusing Read would answer
			// "no cascade" and print "no step reaches them" over it.
			name: "the policy a cascade project re-reads, one version behind", node: behindCascade, mode: budget.ModeEnforce,
			want:    []string{"1 run in flight", "policy:", "cascade"},
			notWant: []string{"budget mode", "retirement", "no step reaches them"},
		},
		{
			name: "the retirement a managed project runs", mode: budget.ModeEnforce, managed: true,
			want:    []string{"1 run in flight", "retirement:", "orphaned job"},
			notWant: []string{"budget mode", "policy:"},
		},
		{
			// The workspace credentials node (C3, WS4), which the workspace's own
			// service re-reads as it serves a call (R13): the node this row
			// publishes carries a member the owner's table no longer declares, so
			// the write this run makes takes a run in flight out of what the
			// service serves. The fixture's config declares no workspace table at
			// all, which is the same fact from the other side.
			name: "the workspace credentials node a member is served by", mode: budget.ModeEnforce,
			creds:   wsNodeWith(t, "aurora", []string{"member-gone"}),
			want:    []string{"1 run in flight", "workspace:", "removed member", "service"},
			notWant: []string{"budget mode", "policy:", "retirement"},
		},
		{
			// The shared project jobs issue #3686 retires: the installation
			// stage deletes the job of a (profile, provider, account) this
			// machine's config declares no more, and the delete takes the
			// executions running on it with it. The fixture's config declares
			// no profile at all — the same fact from the other side — and the
			// job the cloud runs wears the labels modules/project/job.tf
			// writes, so the clause reads it out of the CLOUD rather than out
			// of the document this run is about to write.
			name: "the shared project job a profile no longer names", mode: budget.ModeEnforce,
			live:    []liveProjectJob{{profile: "standard", provider: "github", account: "team-a"}},
			want:    []string{"1 run in flight", "shared jobs:", "undeclared ones", "a run's job is kept"},
			notWant: []string{"budget mode", "policy:", "retirement"},
		},
		{
			// The same job, one release later: the mapping the switch published
			// is in this run's config, so the per-account jobs have no caller
			// left and this update deletes them whatever the config declares —
			// the row above, one release on. The line has to be there: the
			// delete takes the executions of a run in flight with it, which is
			// exactly what the note exists to name.
			name: "the shared project job the job model switch retires", mode: budget.ModeEnforce,
			extra: "claude_accounts:\n  team-a: { allow_data_to: [acme/app] }\n" +
				"job_shapes:\n  standard: { provider: github, allow_repos: [github/acme/app], claude_accounts: [team-a] }\n" +
				"workflow_images: {github/acme/app/web: base, bitbucket/acme/other/web: base}\n",
			live:    []liveProjectJob{{profile: "standard", provider: "github", account: "team-a"}},
			want:    []string{"1 run in flight", "shared jobs:", "the switch's jobs", "a run's job is kept"},
			notWant: []string{"budget mode", "policy:", "retirement"},
		},
		{
			// J4's switch: the mapping this update keeps moves every launch
			// after it onto the profile jobs, so the one run of the two whose
			// job is decided again — the paused chain, whose resume is a
			// launch — lands on a job family the one it suspended in is not.
			// A running run keeps the execution it is in, which is why the
			// line names the paused one alone.
			name: "the job switch this update turns on", mode: budget.ModeEnforce,
			switched: true,
			want:     []string{"1 run in flight", "job model switch", "paused run resumes", "job-shape jobs"},
			notWant:  []string{"budget mode", "policy:", "retirement", "shared jobs"},
		},
		{
			// Any stored task, not only a paused run's: it carries its own copy
			// of the settings (R13 of docs/rename-profile).
			name: "the repo settings' new key names", mode: budget.ModeEnforce,
			layer:   toOldRepos.Replace(testProjectLayer),
			want:    []string{"1 run in flight", "repo settings: a task stored before this update may not start: launch it again"},
			notWant: []string{"budget mode", "policy:", "retirement"},
		},
		{
			name: "repo settings on the new key names already", mode: budget.ModeEnforce,
			layer:   testProjectLayer,
			want:    []string{"1 run in flight", "no step reaches them"},
			notWant: []string{"repo settings"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectFixture(t, tc.extra)
			f.db.Set(budget.PathMode, tc.mode)
			if tc.release != "" {
				useVersion(t, tc.release)
			}
			if tc.node != nil {
				f.db.Set(projectpolicy.PathShared(), tc.node)
			}
			if tc.creds != nil {
				f.db.Set(projectpolicy.PathWorkspaceCredentials("aurora"), tc.creds)
			}
			f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
			h := newMigrationRig(t, f, &initOptions{})
			if tc.managed {
				h.managedGate()
			}
			h.s.e.jobModelSwitched = tc.switched
			if tc.layer != "" {
				old := layerPublishedRead
				layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
					return []byte(tc.layer), 1, true, nil
				}
				t.Cleanup(func() { layerPublishedRead = old })
			}
			if len(tc.live) > 0 {
				h.s.e.c = inFlightCloud(t, liveProjectJobs(t, tc.live...))
			}
			h.s.e.announceRunsInFlight(context.Background())

			out := strings.TrimSpace(h.out.String())
			// The note's shape, which is the owner's feedback of 2026-11-15:
			// one line for the count, and one short line per step under it,
			// indented — never the paragraph the line used to be.
			lines := strings.Split(out, "\n")
			if !strings.Contains(lines[0], "in flight: update waits for none") {
				t.Errorf("the door's first line is not the count's:\n%s", out)
			}
			for _, under := range lines[1:] {
				if !strings.HasPrefix(under, "  ") {
					t.Errorf("a line under the count is not an indented step line: %q\n%s", under, out)
				}
				if n := len(strings.Fields(under)); n > 15 {
					t.Errorf("a step's line is %d words, and the note is meant to be short: %q", n, under)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("the note does not say %q:\n%s", want, out)
				}
			}
			for _, bad := range tc.notWant {
				if strings.Contains(out, bad) {
					t.Errorf("the note names %q over a step this run cannot take:\n%s", bad, out)
				}
			}
			// The two facts the note states in every case, and the claim it
			// never makes: the runs are not "unaffected" — the budget mode's
			// raise reaches one at its next lease, which is the whole of this
			// reading.
			for _, want := range []string{"waits for none", "changes nothing they hold"} {
				if !strings.Contains(out, want) {
					t.Errorf("the note does not state %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "unaffected") {
				t.Errorf("the note claims the runs are unaffected, which the budget mode's raise can make false:\n%s", out)
			}
		})
	}
}

// liveProjectJob is one shared project job an installation runs, as the
// retirement reads it out of the job's own labels: the triple the name is
// derived from and the labels carry, and nothing about whether the config
// declares it.
type liveProjectJob struct{ profile, provider, account string }

// liveProjectJobs is the Cloud Run fake holding those jobs, labelled the way
// modules/project/job.tf labels them — the managed mark, the profile, and the
// provider and account beside it — and with the triple registered as the
// shared job a launcher selects (AddProjectJob).
func liveProjectJobs(t *testing.T, jobs ...liveProjectJob) *gcpfake.Run {
	t.Helper()
	run := gcpfake.NewRun(t)
	run.Project, run.Region = "proj-1234", "us-east5"
	for _, j := range jobs {
		name := testutil.ProjectJobNamed(j.profile, j.provider, j.account)
		run.AddProjectJob(name, j.profile, j.provider, j.account, "2", "8Gi")
		run.SetJob(name, map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: j.profile,
			"fugaro_provider": j.provider, "fugaro_account": jobAccountLabel(j.account),
		}, "image")
	}
	return run
}

// jobAccountLabel is what a job's account label says for an axis account: the
// label of a job that runs as none is "none" (a label cannot be empty), and
// every other account is its own name. It is the writing side of
// projectJobAxisAccount.
func jobAccountLabel(account string) string {
	if account == "" {
		return "none"
	}
	return account
}

// inFlightCloud is that fake wrapped in the clients the door's own read of the
// installation's jobs is made through (infra.LiveProjectJobs). The rig builds
// none of its own — the migration stage reaches no cloud — so a row that turns
// the shared-jobs clause on hands the engine one, and every endpoint
// infra.NewClients insists on with no_auth has to be here: one left empty
// would send a call to Google itself.
func inFlightCloud(t *testing.T, jobs *gcpfake.Run) *infra.Clients {
	t.Helper()
	c, err := infra.NewClients(t.Context(), gcp.Options{GCPProject: "proj-1234",
		Endpoints: gcp.Endpoints{Run: jobs.URL + "/", SecretManager: gcpfake.NewSecrets(t).URL + "/", Logging: gcpfake.NewLogging(t).URL + "/", NoAuth: true}},
		infra.Endpoints{IAM: gcpfake.NewIAM(t).URL + "/", ArtifactRegistry: gcpfake.NewArtifactRegistry(t).URL + "/",
			Storage: gcpfake.NewGCS(t).URL + "/storage/v1/", ResourceManager: gcpfake.NewCRM(t).URL + "/", Scheduler: gcpfake.NewScheduler(t).URL + "/"})
	if err != nil {
		t.Fatalf("the row's cloud could not be built: %v", err)
	}
	return c
}

// TestUpdateInFlightLineNamesTheCredentialsServiceWindow is the fourth step the
// line names, and the one this release's reorder created: the update raises the
// published node's version in the policy stage and replaces the service that
// reads that node per call in the stage immediately after it, so a call landing
// between the two meets the previous release's service with a node its own
// binary does not understand and is refused. The service is read by a cascade
// project's model calls and by the Bitbucket-proxied calls alike — which is what
// the clause is about, and why it is named over a project whose routing is not
// the cascade's.
//
// The second case is the pair's negative half: the same stale service over a
// node this binary already publishes is moved with nothing raised, so no call
// meets a service that cannot read the node, and the line names no such step
// (only the orchestrator's revision, which every call is served through).
// Both halves are read off the line the door really printed, over a run really
// in flight, rather than off the question the clause is gated on.
func TestUpdateInFlightLineNamesTheCredentialsServiceWindow(t *testing.T) {
	line := func(t *testing.T, node map[string]any) string {
		t.Helper()
		r := newConvergeRig(t, node)
		// The service an earlier release left, and this release's image in the
		// fake source: the move runs, which is the window's second half. The
		// installation root's plan holds the revision moving (a plan that reports
		// no change is never applied), and the outputs name the service the
		// tfvars carry, as the module's own do.
		publishCredentialsImage(t, r.imagesRig, convergeRelease)
		seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
		seedRepoClaimDeploy(t, r.imagesRig)
		r.script["show -json"] = r.script["show"]
		r.script["plan@installation"] = map[string]any{"exit": 2}
		r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt(convergeRelease))...)
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
			"credentials_service": credentialsServiceOutput(),
			"intake":              intakeServiceOutput(),
		})}
		r.save(t)
		startRunInFlight(t, r)
		return inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
	}
	t.Run("the node's version rises and the service moves", func(t *testing.T) {
		got := line(t, convergeDerived(v7Node(), "github/acme/app"))
		for _, want := range []string{"credentials service:", "is refused"} {
			if !strings.Contains(got, want) {
				t.Errorf("the note does not say %q over a run whose node is raised before the service that reads it is replaced:\n%s", want, got)
			}
		}
		if strings.Contains(got, "no step reaches them") {
			t.Errorf("the note claims no step can reach a run in flight, over the window this update opens:\n%s", got)
		}
	})
	t.Run("the service moves over a node that does not", func(t *testing.T) {
		got := line(t, convergeDerived(currentNode(), "github/acme/app"))
		if strings.Contains(got, "credentials service:") || strings.Contains(got, "is refused") {
			t.Errorf("the note names the credentials service's window over a run that raises no node, so no call can meet a service that cannot read it:\n%s", got)
		}
		// The rig's installation can carry the resident orchestrator, so this
		// update writes its block and the service takes the revision that names
		// the daemon's account: the one step that does reach the run, and the
		// line says it is served by either revision rather than refused.
		//
		// Three other lines are not this row's business and are named beside it:
		// the git copies' retirement, asked of any machine whose config names the
		// service; the retirement, which a plain update of a managed project names
		// whatever this run goes on to delete (retireTakesExecutions errs towards
		// naming a step that may do nothing), and the model container, which
		// names a secret the drop deletes rather than a reach on a run in flight.
		// The orchestrator's is the only other one there is.
		if !strings.Contains(got, "resident orchestrator:") {
			t.Errorf("the note does not name the orchestrator's revision over a run this update otherwise leaves where it is:\n%s", got)
		}
		for _, named := range strings.Split(got, "\n  ")[1:] {
			if strings.HasPrefix(named, "resident orchestrator:") || strings.HasPrefix(named, "retirement:") ||
				strings.HasPrefix(named, "model container:") || strings.HasPrefix(named, "job model switch:") ||
				strings.HasPrefix(named, "git retirement:") {
				continue
			}
			t.Errorf("the note names a step of its own over a run this update leaves where it is: %q\n%s", named, got)
		}
	})
}

// TestUpdateInFlightLineNamesTheMarkerConvergence is the fifth step the line
// names, and the one D1543 adds: this update rewrites the installation's
// creation fact out of version 3 (update_marker_version.go, T10), and the run
// in flight is the release behind, whose reader REFUSES the version it is
// rewritten to rather than reading it as the shape it resembles. So the step is
// one that changes what a run in flight makes of the marks — a command of that
// run re-reads them per command (D1015) and will answer "not managed", keeping
// the typed confirmation it would have applied without — and a person who sees
// a run stop taking the gate is owed the step that did it.
//
// The second case is the negative half: the same run over a fact this build
// already writes, where the step leaves the object exactly where it is and the
// line names no such thing. The third is the other gate: a version-3 object on a
// project nothing has labelled is not a fact the read believes, and TN1's stop
// is what meets it now — a run that converges an installation is a managed
// project's own, so that run is refused at its first act and the door never
// speaks about the runs at all.
//
// All three are read off the line the door really printed, over a run really in
// flight and over the real marker read — the bucket's project number, the
// bucket's own label and the project's label — rather than off the question the
// clause is gated on.
func TestUpdateInFlightLineNamesTheMarkerConvergence(t *testing.T) {
	line := func(t *testing.T, fact string) string {
		t.Helper()
		// The rig is the marker's own (convergeRigWithMarker), so this test reads
		// the line the door prints over the very installation
		// TestPreviousMarkerVersionConvergesOnUpdate converges.
		r := convergeRigWithMarker(t, fact)
		startRunInFlight(t, r)
		return inFlightLine(t, convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"}))
	}
	t.Run("a version-3 fact is rewritten", func(t *testing.T) {
		got := line(t, markerBuildsFact)
		for _, want := range []string{"creation fact:", "stops taking the gate"} {
			if !strings.Contains(got, want) {
				t.Errorf("the note does not say %q over a run whose installation still carries a version-3 creation fact:\n%s", want, got)
			}
		}
		if strings.Contains(got, "no step reaches them") {
			t.Errorf("the note claims no step can reach a run in flight, over the fact this update rewrites:\n%s", got)
		}
	})
	t.Run("a fact this build already writes is left alone", func(t *testing.T) {
		got := line(t, markerNowFact)
		if strings.Contains(got, "creation fact") {
			t.Errorf("the note names the marker's convergence over a fact that is already this build's:\n%s", got)
		}
	})
	t.Run("a version-3 object the read does not believe", func(t *testing.T) {
		// The object is there and the bucket is the project's own; what is
		// missing is the project's label, which is the other half of what the
		// read believes about a fact.
		r := newConvergeRig(t, v3Node(nil))
		r.unmarkedInstallation(t)
		r.gcs.AddBucket(initRunsBucket, initProjectNumber, managedBucketLabels)
		r.gcs.Put(initRunsBucket, managed.MarkerObject, []byte(markerBuildsFact))
		startRunInFlight(t, r)

		currentRelease(t)
		fakeTerminal(t)
		isolateGateCredentials(t)
		out, _, err := executeStdin(t, "aurora\n", "update")
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "is not managed") {
			t.Fatalf("exit %d, err %v; want TN1's stop over an object the managed read does not believe\n%s", ExitCode(err), err, out)
		}
		if strings.Contains(out, "update waits for none") {
			t.Errorf("the update spoke about the runs in flight over a run it refused at its first act:\n%s", out)
		}
	})
}

// startRunInFlight opens a run of the fixture's repository whose budget session
// is already started — the registry entry is written, so the database counts it
// as running — and plants its run record in the runs bucket. It is a run that
// bootstrapped under the previous release: everything it holds is written
// before the update runs.
func startRunInFlight(t *testing.T, r *convergeRig) *inFlightRun {
	t.Helper()
	ctx := context.Background()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	iam := gcpfake.NewIAMCredentials(t)
	iam.AddSigner(inFlightSigner)
	itk := gcpfake.NewIdentityToolkit(t, iam, inFlightAPIKey, initProject)
	signer, err := token.NewIAMSigner(inFlightSigner,
		oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.launcher"}), token.WithIAMEndpoint(iam.URL))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	custom, err := token.MintAt(ctx, signer, token.Claims{
		Slug: slug, Run: inFlightRunID, FX: token.ExpiryFX(now, 2*time.Hour), FP: initProjectName, RB: inFlightOwner,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	// The caps an enforcing project compares its leases against, and the
	// largest single lease. A run that bootstrapped before the update found them
	// where its own installation put them, and no step of the update writes
	// either. The limit is a CHILD of config/limits: the node holds the rules
	// generations beside it, and writing the parent would take them with it.
	r.db.Set(budget.PathLimits+"/maxReserveMicros", budget.Micros(5_000_000))
	r.db.Set(budget.PathCapsGlobal, budget.GlobalCaps{DailyMicros: microsPtr(150_000_000), PerRunMicros: microsPtr(20_000_000)})
	r.db.Set(budget.PathCapsDefaults, budget.DefaultCaps{RepoDailyMicros: microsPtr(60_000_000)})

	sess, err := budget.Open(ctx, budget.Config{
		RTDBURL: r.db.URL, APIKey: inFlightAPIKey, IdentityURL: itk.URL, SecureTokenURL: itk.URL,
		Slug: slug, Run: inFlightRunID, Now: time.Now, Grace: time.Minute, HeartbeatEvery: time.Hour,
		Register: func(string) {},
		Log:      slog.New(slog.DiscardHandler),
		OnHalt:   func(budget.Halt) {},
	}, custom)
	if err != nil {
		t.Fatalf("opening the run's budget session: %v", err)
	}
	t.Cleanup(func() { sess.Finish(context.Background(), "cancelled") })
	if h, err := sess.Admit(ctx, budget.AdmitOptions{Gateway: true}); err != nil || h != nil {
		t.Fatalf("admitting the run: halt %+v, err %v", h, err)
	}
	if err := sess.Start(ctx, budget.AgentEntry{Repo: "acme/app", Stage: "implement", Round: 1}); err != nil {
		t.Fatalf("starting the run: %v", err)
	}

	// Its record, as the runner writes the first one: running, in the stage it
	// bootstrapped into.
	store := runStoreIn(t, ctx, slug, inFlightRunID)
	if err := store.CreateRecord(ctx, &runstore.Record{
		Version: 1, RunID: inFlightRunID, Repo: "acme/app", Workflow: "app",
		Status: runstore.StatusRunning, Stage: "implement", Outcome: runstore.OutcomeNone,
	}); err != nil {
		t.Fatalf("writing the run's record: %v", err)
	}
	return &inFlightRun{sess: sess, store: store, slug: slug}
}

// inFlightHold is what the run in flight holds its own copy of — the layer its
// task carried, the repository recipe it bootstrapped from, and the cap its
// repository stands under — with the figures its record names the first two by.
type inFlightHold struct {
	dir       string
	layer     string
	recipe    string
	layerRec  runstore.ProjectLayerRecord
	recipeRec runstore.RecipeRecord
}

// inFlightLayer is the project layer the run's task carried: the document the
// migration edits and republishes. The fixture layer's agent line goes, because
// the migration writes defaults.agent, and yamledit cannot write a key inside a
// flow map. In its place is an engine as 0.44.0 to 0.48.0 wrote one into the
// layer, which the update moves into the local config (engines-one-home T3).
func inFlightLayer() string {
	return strings.Replace(testProjectLayer, layerAgentLine, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n", 1)
}

// holdRunInFlight is the world around the run in flight that acceptance 8 is
// read over: the bucket holds the layer the run's task carried (dir, the
// document every other step of this run works from), the repository keeps a
// recipe of its own — the leftovers release B names and migrates nothing of
// (XB5) — and stands under a cap above the project's ceiling, which the clamp
// at read and at the lease holds and this update leaves where it stands. The
// run's record is the run's own, so the test writes the two fields the runner
// would have written at bootstrap.
//
// M1 is answered by a fixture here for the reason the seam exists: a test has no
// account to read a repository with, and the case this fixture is for is what
// the update does beside a run in flight and not how a repository is read.
func holdRunInFlight(t *testing.T, r *convergeRig, run *inFlightRun, dir string) inFlightHold {
	t.Helper()
	old := liftRepositories
	liftRepositories = func(context.Context, *initEngine, *localcfg.Config, []string) ([]lift.Repo, []string, error) {
		return []lift.Repo{{
			Repo: "acme/app", Provider: "github",
			Config:  []byte("agent:\n  review_rounds: 2\n"),
			Recipes: []lift.RecipeFile{{Path: inFlightRecipeName + ".yaml", Data: []byte(inFlightRecipeText)}},
		}}, nil, nil
	}
	t.Cleanup(func() { liftRepositories = old })

	// The cap the repository stands under, above the project's ceiling: what
	// holds it is the clamp at read and at the lease (RC2), and this update
	// writes nothing to the node — release B migrates no cap (XB5).
	r.db.Set(budget.PathCapsRepo(run.slug), budget.RepoCaps{
		DailyMicros: microsPtr(200_000_000), PerRunMicros: microsPtr(50_000_000), Repo: "acme/app",
	})
	layer := inFlightLayer()
	hold := inFlightHold{
		dir:    dir,
		layer:  layer,
		recipe: inFlightRecipeText,
		layerRec: runstore.ProjectLayerRecord{
			SHA256: config.LayerSum([]byte(layer)), Applied: true,
		},
		recipeRec: runstore.RecipeRecord{
			Name: inFlightRecipeName, Source: string(recipe.SourceRepo), SHA256: recipe.Sum([]byte(inFlightRecipeText)),
		},
	}
	ctx := context.Background()
	rec, err := run.store.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("reading the run's record: %v", err)
	}
	rec.Recipe, rec.ProjectLayer = &hold.recipeRec, &hold.layerRec
	if err := run.store.WriteRecord(ctx, rec); err != nil {
		t.Fatalf("writing the run's recipe and layer into its record: %v", err)
	}
	return hold
}

// inFlightRun is the run across the update: its budget session and its run
// store, the two things its own later writes go through.
type inFlightRun struct {
	sess  *budget.Session
	store *runstore.Store
	slug  string
}

// laterWrites is everything the run does after the update has applied: the
// lease a stage asks for, the report a settled call makes, the outcome it ends
// with, and the record and the review session the finalize stage writes. Each
// one goes through the client the run really uses, so a step of the update that
// had taken a path or an object away fails here rather than in production.
func (r *inFlightRun) laterWrites(t *testing.T, rig *convergeRig) {
	t.Helper()
	ctx := context.Background()
	if _, err := r.sess.Lease().Grant(ctx, gatewayGrant); err != nil {
		t.Fatalf("the run in flight could not lease after the update: %v", err)
	}
	// What the gateway hands the session as the stage's real use. The session
	// settles the report against it, so a fixture that skipped this would write
	// no spent at all and the assertion below would hold over a ledger nothing
	// had written — the reading has to be the run's own accounting.
	r.sess.SetUsage(func() budget.Micros { return gatewayReport })
	if err := r.sess.Lease().Report(ctx, gateway.StageReport{Calls: 2, Used: gatewayReport}); err != nil {
		t.Fatalf("the run in flight could not report a settled stage after the update: %v", err)
	}
	r.sess.Finish(ctx, "succeeded")

	ledger := budget.PathRun(r.slug, inFlightRunID)
	if got := numAt(t, rig.db, ledger+"/spent"); got != float64(gatewayReport) {
		t.Errorf("the run's ledger reads spent=%v after its lease and its report, want %d (path %s)", got, gatewayReport, ledger+"/spent")
	}
	if got := numAt(t, rig.db, ledger+"/reserved"); got <= 0 {
		t.Errorf("the run's ledger reads reserved=%v, want the lease it is holding (path %s)", got, ledger+"/reserved")
	}
	if got := numAt(t, rig.db, budget.PathSpendRun(budget.Day(time.Now()), r.slug, inFlightRunID)+"/spent"); got != float64(gatewayReport) {
		t.Errorf("the day's counter for the run reads spent=%v, want %d", got, gatewayReport)
	}
	if got := rig.db.Value(budget.PathOutcome(budget.Day(time.Now()), r.slug, inFlightRunID)); got == nil {
		t.Errorf("the run's outcome was not written after it ended")
	}
	if got := rig.db.Value(budget.PathAgent(r.slug, inFlightRunID)); got != nil {
		t.Errorf("the run's registry entry is still there after it ended: %v", got)
	}

	if _, err := r.store.ReadRecord(ctx); err != nil {
		t.Fatalf("the run's record could not be read back after the update: %v", err)
	}
	if err := r.store.WriteRecord(ctx, &runstore.Record{
		Version: 1, RunID: inFlightRunID, Repo: "acme/app", Workflow: "app",
		Status: runstore.StatusSucceeded, Stage: "finalize", Outcome: runstore.OutcomeReady,
	}); err != nil {
		t.Fatalf("the run could not write its record after the update: %v", err)
	}
	if err := r.store.PutReviewSession(ctx, runstore.SessionMeta{
		Version: 1, ID: "3f1a0c92-5e4b-4a7d-9c2e-1b8f0d6a4e21", HeadSHA: "0123456789abcdef", Pushed: true,
		WorkDir: "/workspace", Bytes: 12,
	}, []byte("a review session")); err != nil {
		t.Fatalf("the run could not write its review session after the update: %v", err)
	}
	rec, err := r.store.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusSucceeded {
		t.Errorf("the record reads status %q after the run's last write", rec.Status)
	}
}

// pausedRunOnHold is a run that suspended itself before the update and comes
// back after it: the two halves of its pause (C3), the session and the ledger it
// holds, and the values as they stood when the update started, so a step that
// rewrote any of them fails the read below.
type pausedRunOnHold struct {
	store   *runstore.Store
	slug    string
	pause   runstore.PauseRecord
	node    runstore.PauseNode
	session []byte
	spent   budget.Micros
}

// startPausedRunInFlight plants a run that ended paused, as the runner's suspend
// leaves it (the record the run ends with, the session it saved and the record
// it wrote for its resumer), the credentials service's node under paused/ that
// says the pause stands and when it is due (cancelled puts the launcher's mark
// on it instead, D3197), and the run's own ledger in the budget database.
// Everything is written before the update runs: the claim is about what the
// update does to it. The chain the node names is the run id itself, the root a
// chain is rooted at (D1045).
//
// The resume time is an hour ahead, so the pause is one the count reads as
// standing: a node whose time has passed is due, not standing (pausedRuns).
func startPausedRunInFlight(t *testing.T, r *convergeRig, cancelled bool) *pausedRunOnHold {
	t.Helper()
	return startPausedRunWith(t, r.db, cancelled, runstore.StatusPaused, time.Now().Add(time.Hour))
}

// publishRecord places a run's record where every later reader of the fake runs
// bucket finds it: the rig's opener serves the bucket from `records`, so a record
// the fixture wrote through its own store — a bucket of its own, closed with the
// store — is put beside them under the key the store reads it by. It is what a
// real runs bucket holds, and the door's count reads the run's own record (its
// status) as the fact that a pause still holds it.
func publishRecord(t *testing.T, store *runstore.Store) {
	t.Helper()
	data, err := store.ReadFile(context.Background(), "result.json")
	if err != nil {
		t.Fatalf("reading back the run's record to publish it: %v", err)
	}
	if records == nil {
		records = map[string]string{}
	}
	records[store.Prefix()+"result.json"] = string(data)
}

// startResumer plants the run that took a pause up: a run of the fixture's
// repository whose own task names the paused run under `resumes`, published
// where the door's own bucket opener serves it, with the launch record that says
// it started (resumerStarted).
func startResumer(t *testing.T, id, paused string) {
	t.Helper()
	plantResumer(t, id, paused, true)
}

// plantResumer is startResumer, or with started false the resume that stored its
// task and never started.
func plantResumer(t *testing.T, id, paused string, started bool) {
	t.Helper()
	ctx := context.Background()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	store := runStoreIn(t, ctx, slug, id)
	spec := firstRunSpec(id)
	spec.Branch, spec.PR = "fugaro/"+paused, 7
	spec.PreviousRun, spec.Resumes = paused, paused
	if err := store.CreateTask(ctx, spec); err != nil {
		t.Fatalf("writing the resumer's task: %v", err)
	}
	names := []string{"task.json"}
	if started {
		if err := store.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, LaunchedAt: time.Now()}); err != nil {
			t.Fatalf("writing the resumer's launch record: %v", err)
		}
		names = append(names, "launch.json")
	}
	if records == nil {
		records = map[string]string{}
	}
	for _, name := range names {
		data, err := store.ReadFile(ctx, name)
		if err != nil {
			t.Fatalf("reading back the resumer's %s to publish it: %v", name, err)
		}
		records[store.Prefix()+name] = string(data)
	}
}

// startPausedRunWith is startPausedRunInFlight over the status the run's own
// record carries and the instant the service recorded its resume for. `paused`
// is the run a pause still holds (D3195's reading, and the one a resume makes);
// any other status is the node the service wrote for a run that ended that way,
// which is a pause nothing resumes. A resumeAt in the past is a pause the
// orchestrator owes a resume for, which the door reads as due and not standing.
func startPausedRunWith(t *testing.T, db *gcpfake.RTDB, cancelled bool, status runstore.Status, resumeAt time.Time) *pausedRunOnHold {
	t.Helper()
	ctx := context.Background()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	store := runStoreIn(t, ctx, slug, pausedRunID)
	pause := runstore.PauseRecord{
		Version: runstore.PauseVersion, Stage: "implement",
		Session: pausedSession, Checkpoint: pausedCheckpoint,
	}
	if err := store.WritePause(ctx, pause); err != nil {
		t.Fatalf("writing the paused run's pause.json: %v", err)
	}
	session := []byte("the conversation the suspended run saved\n")
	if err := store.PutSession(ctx, runstore.SessionMeta{
		Version: 1, ID: pausedSession, HeadSHA: pausedCheckpoint, Pushed: true,
		WorkDir: "/workspace", Bytes: int64(len(session)),
	}, session); err != nil {
		t.Fatalf("saving the paused run's session: %v", err)
	}
	if err := store.WriteRecord(ctx, &runstore.Record{
		Version: 1, RunID: pausedRunID, Repo: "acme/app", Workflow: "app",
		Status: status, Stage: "implement", Outcome: runstore.OutcomeNone,
	}); err != nil {
		t.Fatalf("writing the paused run's record: %v", err)
	}
	publishRecord(t, store)
	node := runstore.PauseNode{
		Launcher: inFlightOwner, ResumeAt: resumeAt.UnixMilli(),
		Chain: pausedRunID, PausedSeconds: 600, Cancelled: cancelled,
	}
	raw, err := node.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	db.Set(runstore.PauseNodePath(slug, pausedRunID), json.RawMessage(raw))
	// The run's ledger, which its chain sums: written before the update and read
	// back after it, so a step that took the chain's accounting away fails here.
	spent := budget.Micros(250_000)
	db.Set(budget.PathRun(slug, pausedRunID), map[string]any{"spent": spent, "reserved": budget.Micros(0)})
	return &pausedRunOnHold{store: store, slug: slug, pause: pause, node: node, session: session, spent: spent}
}

// untouched asserts the update rewrote nothing the paused run holds: its record,
// its node, its saved session and its chain's ledger, each read back the way the
// side that owns it reads it (F36).
func (p *pausedRunOnHold) untouched(t *testing.T, r *convergeRig) {
	t.Helper()
	ctx := context.Background()
	rec, err := p.store.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("the paused run's record could not be read after the update: %v", err)
	}
	if rec.Status != runstore.StatusPaused || rec.Stage != "implement" {
		t.Errorf("the paused run's record reads status %q stage %q after the update, want the paused/implement it ended in: the update rewrote a record a paused run holds", rec.Status, rec.Stage)
	}
	db, err := newBudgetClient(ctx, r.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	var nodes map[string]map[string]json.RawMessage
	if _, err := db.Get(ctx, runstore.PauseNodeRoot, &nodes); err != nil {
		t.Fatalf("the paused node could not be read after the update: %v", err)
	}
	node, err := runstore.ParsePauseNode(nodes[p.slug][pausedRunID])
	if err != nil {
		t.Fatalf("the paused node is not one this release can read after the update: %v", err)
	}
	if *node != p.node {
		t.Errorf("the paused node reads %+v after the update, want the one the credentials service wrote %+v: the update rewrote a node a paused run holds", *node, p.node)
	}
	meta, data, err := p.store.ReadSession(ctx)
	if err != nil {
		t.Fatalf("the paused run's saved session could not be read after the update: %v", err)
	}
	if meta.ID != pausedSession || !bytes.Equal(data, p.session) {
		t.Errorf("the saved session reads %+v/%q after the update, want the one the suspended run left: the update rewrote what a resume restores", meta, data)
	}
	if got := numAt(t, r.db, budget.PathRun(p.slug, pausedRunID)+"/spent"); got != float64(p.spent) {
		t.Errorf("the paused run's ledger reads spent=%v after the update, want %d: the update rewrote a chain's ledger", got, p.spent)
	}
}

// resumes is the run the paused one comes back as, after the update: it reads
// pause.json for the stage, the session and the checkpoint the suspended run
// left (PR5's own read), and continues the chain — the resumed run's own record
// landing under the node and the rules the update left behind. The resumer is
// PR4's and is not wired here; what this proves is the half the update owns,
// that the pause still reads as one a resume can pick up.
func (p *pausedRunOnHold) resumes(t *testing.T, r *convergeRig) {
	t.Helper()
	ctx := context.Background()
	rec, err := p.store.ReadPause(ctx)
	if err != nil {
		t.Fatalf("the resumed run could not read pause.json after the update: %v", err)
	}
	if *rec != p.pause {
		t.Errorf("pause.json reads %+v after the update, want the record the suspended run left %+v", *rec, p.pause)
	}
	if rec.Stage != "implement" || rec.Checkpoint != pausedCheckpoint {
		t.Errorf("pause.json names stage %q checkpoint %q after the update, want the implement/%s a resume checks out", rec.Stage, rec.Checkpoint, pausedCheckpoint)
	}
	resumed := p.store.Sibling(resumedRunID)
	if err := resumed.WriteRecord(ctx, &runstore.Record{
		Version: 1, RunID: resumedRunID, Repo: "acme/app", Workflow: "app",
		Status: runstore.StatusRunning, Stage: rec.Stage, Outcome: runstore.OutcomeNone,
	}); err != nil {
		t.Fatalf("the resumed run could not write its record after the update: %v", err)
	}
	back, err := resumed.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("the resumed run's record could not be read back: %v", err)
	}
	if back.Status != runstore.StatusRunning || back.Stage != "implement" {
		t.Errorf("the resumed run's record reads status %q stage %q, want the running run that entered the stage the pause named", back.Status, back.Stage)
	}
}

// The two amounts the run's lease and its settled calls are for: a run's own
// figures, in micros of a dollar.
var (
	gatewayGrant  = budget.Micros(1_000_000)
	gatewayReport = budget.Micros(400_000)
)

// rulePaths flattens a rules document into path -> the rule at it, encoded, so
// two documents can be compared path by path: the reading
// TestRulesPreexistingPathsUnchanged makes of the generator's output, made here
// of what the update deployed.
func rulePaths(t *testing.T, doc []byte) map[string]string {
	t.Helper()
	var root struct {
		Rules map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(doc, &root); err != nil {
		t.Fatalf("the rules are not JSON: %v", err)
	}
	out := map[string]string{}
	var walk func(prefix string, node map[string]any)
	walk = func(prefix string, node map[string]any) {
		attrs := map[string]any{}
		for k, v := range node {
			if strings.HasPrefix(k, ".") {
				attrs[k] = v
				continue
			}
			child, ok := v.(map[string]any)
			if !ok {
				continue
			}
			next := k
			if prefix != "" {
				next = prefix + "/" + k
			}
			walk(next, child)
		}
		if len(attrs) == 0 {
			return
		}
		enc, err := json.Marshal(attrs)
		if err != nil {
			t.Fatal(err)
		}
		out[prefix] = string(enc)
	}
	walk("", root.Rules)
	return out
}

// inFlightLine is the update's own note about the runs in flight: the count's
// line, and the one short line per step under it. The log is read beside the
// screen because the note is written to both, line for line (loggedOut,
// update_in_flight.go), so the whole of what the door says about the runs is the
// two together; a run whose log could not be opened (G5) has the same note on
// the screen alone, which is what the screen half of this helper is.
func inFlightLine(t *testing.T, out string) string {
	t.Helper()
	note := func(s string) string {
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			if !strings.Contains(line, "update waits for none") {
				continue
			}
			block := []string{line}
			for _, under := range lines[i+1:] {
				if !strings.HasPrefix(under, "  ") {
					break
				}
				block = append(block, under)
			}
			return strings.Join(block, "\n")
		}
		return ""
	}
	screen := note(out)
	if screen == "" {
		t.Fatalf("the update printed nothing about the runs in flight:\n%s", out)
	}
	return screen + "\n" + note(newestLog(t, "update"))
}

// microsPtr is what the caps a fixture seeds are: pointers, an absent side being
// an absent node.
func microsPtr(m budget.Micros) *budget.Micros { return &m }

// numAt is the number at a path of the fixture's database — a leaf the run in
// flight wrote itself — and a failure when there is nothing there, which is the
// way a write of its own that the update had taken a path from would show.
func numAt(t *testing.T, db *gcpfake.RTDB, path string) float64 {
	t.Helper()
	switch v := db.Value(path).(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	case int:
		return float64(v)
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			t.Fatalf("%s holds %q, which is not a number", path, v)
		}
		return f
	case nil:
		t.Fatalf("nothing at %s: the run's own write did not land", path)
	default:
		t.Fatalf("%s holds %T, and this test reads a number", path, v)
	}
	return 0
}

// runStoreIn opens the runs bucket the CLI opens — the fixture's own opener, so
// this is the bucket the update under test reads and writes — and returns a
// store for one run of it. The URL is the project's own, which the rig's
// map-backed fake ignores and a bucket a test serves from a directory
// (liftConvergeBucket) needs: the run's own writes land where the door reads.
func runStoreIn(t *testing.T, ctx context.Context, slug, runID string) *runstore.Store {
	t.Helper()
	b, err := openRecordBucket(ctx, updatedConfig(t).Bucket)
	if err != nil {
		t.Fatal(err)
	}
	return runstore.Open(b.Bucket, slug, runID)
}

// TestUpdateNamesTheStepsThatReachAPersonalRun: R11's two new steps, which the
// workspace credentials half added to the update's reach on a run in flight —
// the member's switch for the personal half published OFF, which the workspace's
// service refuses from its next read of the member's policy, and a person the
// roster no longer holds, whose runs halt within a minute (R3, D3146).
//
// Each half is built by the state that makes its step real and by nothing else:
// the first is the member's machine, where the published node says the switch is
// on and the machine's own file says false — the one edit a publish turns off
// (localcfg.PersonalWorkspaceTokensEffective's keep rule), and the state a
// teammate's silent config can NOT reach. The second is the workspace owner's,
// where the root's own tfvars still carry a person the roster has dropped: the
// document this run's apply rewrites from the roster, one invoke grant per
// person, which is what leaves that person's run refused at the service.
//
// Both lines are held to the shape the owner asked for, and — the claim this
// reading exists to make — to the count's line above them: the update names the
// step and still waits for none of the runs.
func TestUpdateNamesTheStepsThatReachAPersonalRun(t *testing.T) {
	t.Run("the member's switch published off", func(t *testing.T) {
		// The switch is on in the node the service reads, and the member's own
		// file now says false: the publish this run makes turns it off.
		f := newProjectFixture(t, wsPin+"personal_workspace_tokens: true\n")
		if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
			t.Fatal(err)
		}
		p := publishedPolicy(t, f)
		if p.PersonalWorkspaceTokens == nil || !*p.PersonalWorkspaceTokens {
			t.Fatalf("PersonalWorkspaceTokens = %v, and this half needs a node that says on", p.PersonalWorkspaceTokens)
		}
		rewriteProjectConfig(t, f, wsPin+"personal_workspace_tokens: false\n")
		f.db.Set(budget.PathMode, budget.ModeEnforce)
		f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
		h := newMigrationRig(t, f, &initOptions{})
		h.s.e.announceRunsInFlight(context.Background())

		out := strings.TrimSpace(h.out.String())
		if !strings.Contains(out, "personal tokens:") {
			t.Errorf("the note does not name the member's switch published off over a run in flight this update turns it off under (R11):\n%s", out)
		}
		for _, want := range []string{"1 run in flight", "update waits for none", "changes nothing they hold", "switch", "next call"} {
			if !strings.Contains(out, want) {
				t.Errorf("the note does not say %q:\n%s", want, out)
			}
		}
	})

	t.Run("the switch on a node this build's strict reader refuses", func(t *testing.T) {
		// The node every installation holds while the upgrade that bumps the
		// version runs is one this build's strict reader refuses and the
		// migration chain carries. Asking Read for the switch would answer "off"
		// for a member whose switch this very run's policy stage publishes off —
		// the line would name no step over a publish that does reach every run of
		// that project — so the gate reads through ReadCarriedForward, as every
		// other question about the node in this file does.
		f := newProjectFixture(t, wsPin+"personal_workspace_tokens: false\n")
		v := refusedOlderVersion(t)
		f.db.Set(projectpolicy.PathShared(), json.RawMessage(fmt.Sprintf(
			`{"version":%d,"budget":{"mode":"enforce"},"personal_workspace_tokens":true}`, v)))
		f.db.Set(budget.PathMode, budget.ModeEnforce)
		f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
		h := newMigrationRig(t, f, &initOptions{})
		h.s.e.announceRunsInFlight(context.Background())

		if out := h.out.String(); !strings.Contains(out, "personal tokens:") {
			t.Errorf("the note does not name the member's switch published off over a node written in the version behind (R11):\n%s", out)
		}
	})

	t.Run("a person the roster dropped", func(t *testing.T) {
		// The roster still holds one person; the workspace root's tfvars carry
		// two. The apply this run makes renders var.people from the roster, so
		// the person only the document names loses their invoke grant — which is
		// the run of theirs in flight being refused at the service's next call.
		f := newProjectFixture(t, wsOwnerTable+wsOwnerCap)
		wsSeedRecordedPeople(t, []string{"gone@example.com", "stays@example.com"})
		roster, err := workspace.EncodeRoster(&workspace.Roster{
			Version:   workspace.RosterVersion,
			Mechanism: workspace.MechanismSA,
			People:    []workspace.Person{{Address: "stays@example.com", Kind: workspace.KindHuman, External: true}},
			Admins:    []string{"stays@example.com"},
		})
		if err != nil {
			t.Fatalf("encoding the roster: %v", err)
		}
		path, err := workspace.PathRoster(initProjectName)
		if err != nil {
			t.Fatalf("workspace.PathRoster: %v", err)
		}
		f.db.Set(path, json.RawMessage(roster))
		f.db.Set(budget.PathMode, budget.ModeEnforce)
		f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
		h := newMigrationRig(t, f, &initOptions{})
		h.s.e.announceRunsInFlight(context.Background())

		out := strings.TrimSpace(h.out.String())
		if !strings.Contains(out, "roster:") {
			t.Errorf("the note does not name the person this update's workspace apply takes off the service over a run in flight (R11, R3):\n%s", out)
		}
		for _, want := range []string{"1 run in flight", "update waits for none", "changes nothing they hold", "dropped", "next call"} {
			if !strings.Contains(out, want) {
				t.Errorf("the note does not say %q:\n%s", want, out)
			}
		}
		// The gate is the drop and not the roster's own presence: a document
		// whose people are all still on the roster is the ordinary update, and
		// a line over it would be a step no run makes.
		wsSeedRecordedPeople(t, []string{"stays@example.com"})
		g := newMigrationRig(t, f, &initOptions{})
		g.s.e.announceRunsInFlight(context.Background())
		if got := strings.TrimSpace(g.out.String()); strings.Contains(got, "roster:") {
			t.Errorf("the note names a person the roster still holds:\n%s", got)
		}
	})

	t.Run("a person the intake's class never held", func(t *testing.T) {
		// The root's variable and the intake's class are not the same list: the
		// class drops a service account's address, so a roster human at one is in
		// var.people and in no class. Comparing the recorded document against the
		// CLASS would name that person dropped on every later update while the
		// roster still holds them, which is the line this half refuses.
		const robot = "runner@proj-1234.iam.gserviceaccount.com"
		f := newProjectFixture(t, wsOwnerTable+wsOwnerCap)
		wsSeedRecordedPeople(t, []string{robot, "stays@example.com"})
		roster, err := workspace.EncodeRoster(&workspace.Roster{
			Version:   workspace.RosterVersion,
			Mechanism: workspace.MechanismSA,
			People: []workspace.Person{
				{Address: robot, Kind: workspace.KindHuman, External: true},
				{Address: "stays@example.com", Kind: workspace.KindHuman, External: true},
			},
			Admins: []string{"stays@example.com"},
		})
		if err != nil {
			t.Fatalf("encoding the roster: %v", err)
		}
		path, err := workspace.PathRoster(initProjectName)
		if err != nil {
			t.Fatalf("workspace.PathRoster: %v", err)
		}
		f.db.Set(path, json.RawMessage(roster))
		f.db.Set(budget.PathMode, budget.ModeEnforce)
		f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
		h := newMigrationRig(t, f, &initOptions{})
		h.s.e.announceRunsInFlight(context.Background())

		if got := strings.TrimSpace(h.out.String()); strings.Contains(got, "roster:") {
			t.Errorf("the note names a person the roster holds because the intake's class leaves their address out:\n%s", got)
		}
	})
}

// TestGuardSkipsRootWithJobInFlight: D3450 on the guard's own path, which is
// the one the class rule and the plan share. A plan that removes a job an
// execution is still running on is neither admitted nor refused (deleting the
// job kills that run, and a run is a person's work): the root's apply is
// skipped with one line naming the job, the removal is left for a later update,
// and a root the plan does not hold applies as it always did.
//
// The fixture is the standalone --repo door at a terminal.
func TestGuardSkipsRootWithJobInFlight(t *testing.T) {
	const job = "fugaro-acme-sandbox-app"
	r := repoOutputRig(t)
	// The repository root's plan removes the job a run is executing on: a
	// delete of a google_cloud_run_v2_job whose own view names it, which is
	// what planJobRemovals reads the fact from (the account the job runs as
	// goes with it and is not this test's subject).
	r.setPlanAt(t, "repo", planChange{"address": `module.repo.module.workflow["app"].google_cloud_run_v2_job.this[0]`,
		"type": "google_cloud_run_v2_job",
		"change": map[string]any{"actions": []string{"delete"},
			"before": map[string]any{"name": job}, "after": map[string]any{}}})
	r.script["plan"] = map[string]any{"exit": 2}
	r.save(t)
	// The execution: created and never finished, which is what a run in flight
	// looks like to infra.JobInFlight's read.
	r.run.Project, r.run.Region = "proj-1234", "us-east5"
	r.run.SetJob(job, nil, "")
	r.run.Start(job)

	_, _, err := executeStdin(t, "", "update", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if applies := r.applies(t); slices.Contains(applies, "repo") {
		t.Errorf("applies = %v, want no apply of the repository root: a plan that removes a job with a run on it is left for a later update", applies)
	}
	if !r.run.HasJob(job) || len(r.run.JobDeletes()) != 0 {
		t.Errorf("the job with the run on it is gone: has %v, deleted %v", r.run.HasJob(job), r.run.JobDeletes())
	}
}

// TestUpdateLeavesARunInFlightRunningThroughTheGitCopy: the git copy names
// itself in the note and replaces no entry the bundle holds. A repository's own
// token also creates a record the same stage publishes, so the note then carries
// the bitbucket-tokens line too.
func TestUpdateLeavesARunInFlightRunningThroughTheGitCopy(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ownToken   bool
		wantTokens bool
	}{
		{"a copied project token", false, false},
		{"a repository's own token creates a record", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := credsValue(t, "held")
			seed := string(copyBundleSeed(t)) + config.GitHubAppKeySecret + ": " + held + "\n"
			h := newGitCopyRig(t, []byte(seed), "")
			h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.BitbucketSecret), nil, []byte(credsValue(t, "project")))
			h.sm.Seed(gcp.ProjectSecretID(initProjectName, config.GitHubAppKeySecret), nil, []byte(credsValue(t, "other")))
			if tc.ownToken {
				h.sm.Seed(h.repoContainer(t), nil, []byte(credsValue(t, "own")))
			}
			h.sm.AllowAccess()
			db, err := newBudgetClient(context.Background(), h.f.db.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			note := func() (copyLine, tokensLine bool) {
				for _, s := range h.eng.inFlightSteps(context.Background(), db, 0) {
					copyLine = copyLine || strings.HasPrefix(s.line, "git copy:")
					tokensLine = tokensLine || strings.HasPrefix(s.line, "bitbucket tokens:")
				}
				return
			}
			if c, tk := note(); !c || tk != tc.wantTokens {
				t.Fatalf("the note names the copy %v and the tokens %v, want true and %v", c, tk, tc.wantTokens)
			}
			h.copyNow(t)
			latest := string(h.sm.Latest(h.bundle))
			for _, want := range strings.Split(strings.TrimSpace(seed), "\n") {
				if !strings.Contains(latest, want) {
					t.Errorf("the new bundle version lost or changed the entry %q", strings.Split(want, ":")[0])
				}
			}
			if strings.Contains(latest, config.GitHubAppKeySecret+": "+credsValue(t, "other")) {
				t.Error("the copy overwrote a held entry")
			}
			if c, _ := note(); c {
				t.Error("the note names the git copy after it was made")
			}
		})
	}
}

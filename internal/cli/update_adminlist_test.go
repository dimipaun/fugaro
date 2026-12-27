package cli

//fugaro:labels update

// The derived admin list under `fugaro update` (D1940): the roster's
// project-scoped admins, written to the object the intake reads, and rewritten
// from the roster every time the door runs — which is what "it lags a role
// change until update runs" means: until then the object holds the list the
// last update derived, and the run after the change replaces it.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	roleaccess "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestUpdateRewritesListAfterRoleChange: the run that follows a role change
// writes the list the roster holds then — the whole of it, not a merge with
// what was there — and it says that this is the moment a role change reaches
// the intake.
//
// The fixture is the lag itself: the object holds the list the previous update
// derived, from a roster that has since changed. A person on it has been
// demoted to viewer, another has been made a project admin, and a third has
// been dropped from the roster altogether. The run replaces the object, so what
// the intake reads afterwards is the roster's answer at the moment of the run
// and nothing the earlier list held.
func TestUpdateRewritesListAfterRoleChange(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	// The roster as it stands now: two project admins, a viewer and an admin
	// whose scope is every repository rather than the project — only the first
	// two are the intake's business (D1935, D1940).
	setRoster(t, r,
		rosterGrant("owner@example.com", "admin", "project"),
		rosterGrant("deputy@example.com", "admin", "project"),
		rosterGrant("demoted@example.com", "viewer", "project"),
		rosterGrant("root@example.com", "admin", "all-repos"),
	)
	// What the previous update derived, before these changes: the person it has
	// since demoted, and one it no longer holds at all.
	setAdminList(t, rigBucket(t, r), []roleaccess.Admin{{Email: "gone@example.com"}, {Email: "demoted@example.com"}})

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	assertAdminList(t, rigBucket(t, r), []string{"deputy@example.com", "owner@example.com"}, "after the update that follows the role change")

	// And it says so: the list is a derivation of the roster, so a person who
	// grants a role has to be told that the intake still holds the old answer
	// until the next update — the alternative is an admin who cannot write a
	// shared secret and no line saying why.
	if !strings.Contains(out, roleaccess.PathAdminList) {
		t.Errorf("the run does not name %s, the object it wrote: the line is how a person knows the intake was given the list\n%s", roleaccess.PathAdminList, out)
	}
	if !strings.Contains(out, "the next `fugaro update`") {
		t.Errorf("the run does not say the list lags a role change until the next `fugaro update`:\n%s", out)
	}
}

// TestUpdateRevokesWhenTheRosterIsGone: the same lag read the other way. The
// object is rewritten from the roster on every update, so a roster that is
// gone — no node at all, which is a roster with no grants (roleaccess.Read's
// own answer) and never "the list we had" — is a revocation the intake sees at
// the next `fugaro update`, and the step must not read it as "nothing to do"
// and leave the object an earlier update derived in place. What that would
// cost is the fail-closed direction of this step: the intake goes on admitting
// whoever the stale list names, however often the door runs.
//
// The fixture is that staleness: the rig holds no roster node, and the bucket
// holds a list derived from a roster that had one.
func TestUpdateRevokesWhenTheRosterIsGone(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	setAdminList(t, rigBucket(t, r), []roleaccess.Admin{{Email: "gone@example.com"}})

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	// The object is rewritten, not deleted: an absent list and a list that
	// holds nobody are different documents, and the intake reads the second.
	assertAdminList(t, rigBucket(t, r), nil, "after the update that follows the roster's removal")
	if !strings.Contains(out, "admin list: 0 project admin(s)") {
		t.Errorf("the run does not say the list now holds no project admin:\n%s", out)
	}
}

// TestAdminListNotWrittenToAnotherInstallationsBucket: the list is an
// installation-scoped object, and the step keeps the exact-name rule every
// sibling writer of one keeps — the runs bucket has to be this installation's
// own, fugaro-runs-<gcp_project>.
//
// What it holds back is a config that names a foreign installation's bucket: a
// hand edit, or a teammate's config file with the wrong project in it. The
// admins on the list are the ones the intake admits to the shared prefix, so
// publishing them into another project's bucket is publishing them to that
// project's intake — and the write would look like a success here, where the
// bucket it names is reachable, while this project's own intake is left with
// whatever list an earlier update derived.
//
// A config can name that bucket in two places, and they can disagree, so the
// test moves each of them: the runs bucket it declares, and the URL a write
// opens (which a converge keeps as it found it). Either one naming another
// installation's bucket is enough to leave the object alone, and leaving it
// alone is a warning — the HARD RULE is that nothing about this step stops an
// upgrade.
func TestAdminListNotWrittenToAnotherInstallationsBucket(t *testing.T) {
	for name, mutate := range map[string]func(*localcfg.Config){
		"the declared runs bucket": func(lc *localcfg.Config) { lc.RunsBucket = "fugaro-runs-other-project" },
		"the bucket_url it opens":  func(lc *localcfg.Config) { lc.Bucket = "gs://fugaro-runs-other-project" },
	} {
		t.Run(name, func(t *testing.T) {
			out, opened := adminListStep(t, mutate)
			if opened {
				t.Errorf("the step opened the runs bucket %s, which is not this installation's own: the admins on the list are the ones the intake admits to this project's shared prefix, and another installation's intake reads its own bucket", "fugaro-runs-other-project")
			}
			if !strings.Contains(out, "fugaro-runs-other-project") {
				t.Errorf("the run does not say which bucket it refused, so a person whose config names the wrong one has nothing to go on:\n%s", out)
			}
		})
	}
}

// adminListStep runs the step over a config of the test's own, with the roster
// seeded in a fake database and the bucket opener recorded rather than used. It
// returns what the run printed and whether the write reached a bucket at all,
// which is the difference between "the step refused the bucket" and "the step
// would have written".
func adminListStep(t *testing.T, mutate func(*localcfg.Config)) (string, bool) {
	t.Helper()
	e, buf, opened, _ := adminListStepEngine(t, mutate)
	e.writeAdminList(context.Background())
	return buf.String(), *opened
}

// adminListStepEngine is adminListStep's fixture without the call: the engine,
// where the step writes what it prints, whether a bucket was opened, and the
// fake database the roster and the installation's marks are seeded in (the
// fixture's own, as convergeRig.db is the rig's). A test that has to say
// something about the RUN the step is reached by rather than about the step
// alone — the session it is in (agentSession), the project's gate (r.gate, a
// managed project's), the steps the loop left for the person
// (r.res.LeftForYou), the marks of the database the roster is read out of —
// takes the engine, sets that, and calls writeAdminList itself.
func adminListStepEngine(t *testing.T, mutate func(*localcfg.Config)) (e *initEngine, out *strings.Builder, opened *bool, rtdb *gcpfake.RTDB) {
	t.Helper()
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathProject, initProjectName)
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "version": 1, "project": initProjectName, "gcp_project": initProject})
	setRosterOn(t, db, rosterGrant("owner@example.com", "admin", "project"))
	lc := &localcfg.Config{
		Version: 1, Name: initProjectName, GCPProject: initProject, Region: "us-east5",
		RunsBucket: "fugaro-runs-" + initProject,
		Bucket:     "file://" + t.TempDir(),
		Budget:     &localcfg.Budget{Mode: "enforce", PerRunUSD: 5, RTDBURL: db.URL, FirebaseProject: initProject},
		Endpoints:  localcfg.Endpoints{NoAuth: true},
	}
	mutate(lc)
	written := false
	prev := sharedBucketOpener
	sharedBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		written = true
		return blobx.Open(ctx, url)
	}
	t.Cleanup(func() { sharedBucketOpener = prev })

	buf := &strings.Builder{}
	return &initEngine{r: &initRun{o: &initOptions{door: updateDoor.name}, w: buf}, lc: lc, c: &infra.Clients{}}, buf, &written, db
}

// TestAdminListUnchangedNotWritten: the run whose roster derives the list the
// object already holds leaves the object exactly as it is (D3464, F5). A
// repeat update is the run every upgrade ends with, and the object it reads is
// the one the run before it derived from the same roster: rewriting it is a
// write with nothing behind it, and one the intake cannot tell from a write
// that carried a change.
//
// The fixture is the step run twice over one bucket, which is what makes the
// claim about the object rather than about the code: the first run publishes
// the list (there is nothing there yet), and what the second run must leave is
// the very file the first one wrote — not the same bytes in a new one, which is
// what a rewrite looks like on a file:// bucket (a new file renamed into
// place), and what the object went through on every update before this step
// asked what it held.
func TestAdminListUnchangedNotWritten(t *testing.T) {
	dir := t.TempDir()
	mutate := func(lc *localcfg.Config) { lc.Bucket = "file://" + dir }
	first, _, _, _ := adminListStepEngine(t, mutate)
	first.writeAdminList(context.Background())

	path := filepath.Join(dir, filepath.FromSlash(roleaccess.PathAdminList))
	published, err := os.Stat(path)
	if err != nil {
		t.Fatalf("the first run did not publish %s: %v", roleaccess.PathAdminList, err)
	}

	e, buf, _, _ := adminListStepEngine(t, mutate)
	e.writeAdminList(context.Background())

	left, err := os.Stat(path)
	if err != nil {
		t.Fatalf("the second run removed %s: %v", roleaccess.PathAdminList, err)
	}
	if !noopSameFile(published, left) {
		t.Errorf("the second run rewrote %s, a roster that has not moved: the list is the object the intake reads, and a write with nothing behind it is one no reader can tell from a change\n%s",
			roleaccess.PathAdminList, buf)
	}
	if strings.Contains(buf.String(), "the admin list was not written") {
		t.Errorf("the second run reported a failure over an object it had nothing to write:\n%s", buf)
	}
}

// TestAdminListChangedWritten: a roster that has moved is a list the object
// does not hold, and that run replaces it — the whole of it, not a merge. The
// fixture is the lag the step exists for: the object holds the list an earlier
// update derived from a roster that has since changed.
//
// It is the other half of the test above and the reason the step may not read
// "what is there" as "what is right": skipping a write when nothing changed is
// only safe while a list that DID change still lands, and a step that skipped
// on any object at all would leave the intake admitting whoever the stale list
// names (TestUpdateRevokesWhenTheRosterIsGone is the same fact at the door).
func TestAdminListChangedWritten(t *testing.T) {
	dir := t.TempDir()
	url := "file://" + dir
	mutate := func(lc *localcfg.Config) { lc.Bucket = url }
	setAdminList(t, url, []roleaccess.Admin{{Email: "gone@example.com"}})
	before, err := os.Stat(filepath.Join(dir, filepath.FromSlash(roleaccess.PathAdminList)))
	if err != nil {
		t.Fatal(err)
	}

	e, buf, _, _ := adminListStepEngine(t, mutate)
	e.writeAdminList(context.Background())

	after, err := os.Stat(filepath.Join(dir, filepath.FromSlash(roleaccess.PathAdminList)))
	if err != nil {
		t.Fatalf("the run left no %s: %v", roleaccess.PathAdminList, err)
	}
	if noopSameFile(before, after) {
		t.Errorf("the run left the list an earlier update derived from another roster in place, so the intake goes on admitting the person it names")
	}
	assertAdminList(t, url, []string{"owner@example.com"}, "after the run whose roster moved")
	if !strings.Contains(buf.String(), "admin list: 1 project admin(s)") {
		t.Errorf("the run does not say what it published:\n%s", buf)
	}
}

// TestAdminListReadFailureWrites: a read the step could not take is not an
// answer that the object is right, so the run writes. The one state this is
// about is a fail-closed one: the step skips on an object that already holds
// the list it derived, and an object it cannot read is not that object —
// reading it as "leave it alone" is how a run that was meant to publish a
// revocation would leave the intake admitting the people it revoked.
//
// The fixture is an object past the size the intake would ever parse
// (roleaccess.MaxAdminListBytes, blobx.ErrTooLarge): hand-written, or written
// by something that is not this step. Every other failure a read can hit — a
// bucket that refuses it — takes the same branch, and that branch is "write".
func TestAdminListReadFailureWrites(t *testing.T) {
	dir := t.TempDir()
	// The object a read cannot take, in the shape the step's own reader
	// refuses: past the size the intake would parse.
	path := filepath.Join(dir, filepath.FromSlash(roleaccess.PathAdminList))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), roleaccess.MaxAdminListBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}

	e, buf, _, _ := adminListStepEngine(t, func(lc *localcfg.Config) { lc.Bucket = "file://" + dir })
	e.writeAdminList(context.Background())

	assertAdminList(t, "file://"+dir, []string{"owner@example.com"}, "after the run that could not read the object")
	if strings.Contains(buf.String(), "the admin list was not written") {
		t.Errorf("the run did not publish the list it derived:\n%s", buf)
	}
}

// TestSetupWritesNoAdminList: the step is `fugaro update`'s. `fugaro setup`
// converges the same installation through the same hook (init_stages.go's
// outcome), so the door guard is what keeps it out of the list — and what this
// test holds: the roster below is seeded and the runs bucket is one a write
// would reach, so a step that ran under the setup door would leave the object.
func TestSetupWritesNoAdminList(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	setRoster(t, r, rosterGrant("owner@example.com", "admin", "project"))
	// The owner's own terminal, which is what confirms the steps the run asks
	// about now the flag that stood in for it is gone (T11).
	fakeTerminal(t)

	bucketURL := rigBucket(t, r)
	out, _, err := executeStdin(t, "", "setup")
	if err != nil {
		t.Fatalf("fugaro setup failed over an installation that exists (%v)\n%s", err, out)
	}
	b := adminListBucket(t, bucketURL)
	if _, _, err := b.ReadMaxStrict(context.Background(), roleaccess.PathAdminList, roleaccess.MaxAdminListBytes); !errors.Is(err, blobx.ErrNotExist) {
		t.Errorf("%s exists after fugaro setup (%v): the roster's admins are the upgrade's to publish, and a setup over an existing installation derives no list",
			roleaccess.PathAdminList, err)
	}
	if strings.Contains(out, roleaccess.PathAdminList) {
		t.Errorf("fugaro setup names %s, the object only fugaro update writes:\n%s", roleaccess.PathAdminList, out)
	}
}

// TestUpdateInACodingAgentsSessionPublishesTheAdminList: D1940's step at the
// door, in the session the gate stands in for. The roster is seeded and the
// runs bucket is a real one a write lands in, and the list this run derives
// from the roster is published there.
//
// The session is the gate's own case (D1016, update.go's writeAdminList): the
// marks say the project is managed, so the gate's read stands in for the
// confirmations this run would otherwise have asked for, the session IS the run
// that converges the installation, and the list is part of what it converges.
// It is the door-level twin of TestAdminListAgentSessionAndTheGate's second
// case, and it is the world #7127 is about: a step that refuses the session
// before it asks whether the gate stands in (the shape the images stage had)
// leaves the object to the owner on a project whose runs the gate converges,
// and the stages behind that step do not run either.
//
// The other half of the step's own read — a session the gate does not stand in
// for writes nothing — is not separable here, and that is why it is pinned at
// the step: a session whose run arrives at this step is one no stage of it
// asked a question in, and a session the gate refused stops at its first asking
// stage and never arrives. What the door can hold is that the session that does
// arrive publishes.
func TestUpdateInACodingAgentsSessionPublishesTheAdminList(t *testing.T) {
	currentRelease(t)
	// The node this binary writes: nothing has to be migrated, so the run is
	// about the roster and the release's own moves (the rules generation, the
	// base image, the plugin), and the list is derived from the roster as it
	// stands.
	r := newConvergeRig(t, currentNode())
	setRoster(t, r, rosterGrant("owner@example.com", "admin", "project"))
	// The marker last, as the rigs that drive a session do
	// (agentUpdateCheckout): the fixture's own helpers clear every marker
	// (convergeEnv), so a session set before the rig is built is not the
	// session the door runs in.
	agentSession(t)

	out, errOut, err := executeStdin(t, "", "update")
	got := out + errOut
	if err != nil {
		t.Fatalf("the run was refused in a coding agent's session on a managed project (exit %d): the gate stands in for its confirmations, so the session is the run that converges the installation:\n%s",
			ExitCode(err), got)
	}
	assertAdminList(t, rigBucket(t, r), []string{"owner@example.com"}, "after the update in the session the gate stands in for")
	if !strings.Contains(got, roleaccess.PathAdminList) {
		t.Errorf("the run does not name %s, the object it published: the line is how a person knows the intake was given the list\n%s", roleaccess.PathAdminList, got)
	}
}

// TestAdminListAgentSessionAndTheGate: the step's own read of the session, at
// the two states the door's test cannot separate — the marker decides, and the
// gates are two.
//
//   - A coding agent's session writes nothing: the step is one of the writes
//     `--yes`'s help names as the session's own exception list has no room for,
//     and the loop's left_for_you is where a session says what it did not do,
//     never a bucket object nobody asked for.
//   - A managed project's gate is the exception (D1016): the marks say managed,
//     so the gate's own read stands in for the confirmations this run would
//     have asked for (the ruling of 2026-11-01) and the session IS the run that
//     converges the installation. Leaving the object to the owner there would
//     be a step the gate's admission does not reach, and the list is part of
//     what the run converges.
//
// The two runs differ in one field and nothing else, which is the whole claim:
// the marker is the first case's, and `r.gate` is the second's.
func TestAdminListAgentSessionAndTheGate(t *testing.T) {
	t.Run("a coding agent's session writes nothing", func(t *testing.T) {
		e, buf, opened, _ := adminListStepEngine(t, func(*localcfg.Config) {})
		agentSession(t)
		e.writeAdminList(context.Background())
		if *opened {
			t.Errorf("the step opened the runs bucket in a coding agent's session: the list is the intake's authorization object, and this session applies nothing for it to be the account of")
		}
		if strings.Contains(buf.String(), roleaccess.PathAdminList) {
			t.Errorf("the session names %s, the object it did not write:\n%s", roleaccess.PathAdminList, buf)
		}
	})
	t.Run("a managed project's gate stands in for the confirmation", func(t *testing.T) {
		e, buf, opened, _ := adminListStepEngine(t, func(*localcfg.Config) {})
		agentSession(t)
		e.r.gate = &initGate{managed: true}
		e.writeAdminList(context.Background())
		if !*opened {
			t.Errorf("the step wrote nothing in a managed project's session: the gate's own read stands in for this run's confirmations, so the run is the one that converges the installation and the list is part of what it converges")
		}
		if !strings.Contains(buf.String(), "admin list: 1 project admin(s)") {
			t.Errorf("the run does not say what it published:\n%s", buf)
		}
	})
}

// TestAdminListUnconfirmedRunWritesNothing: a run that did not confirm all of
// its steps publishes nothing either, whatever session it is in. The steps a
// run cannot confirm without a person — a secret's value, a policy publish that
// would loosen the published node — are listed under left_for_you, the run
// exits 1 over them, and it is the run the person then makes that is the
// account of the roster the installation ends up with.
//
// The fact is the one `outcome` records from the loop before this step runs
// (r.res.LeftForYou = res.Left), so the fixture sets it there: what the step
// must not do is publish authorization data out of a run that stopped short of
// the state the object is derived from.
func TestAdminListUnconfirmedRunWritesNothing(t *testing.T) {
	e, buf, opened, _ := adminListStepEngine(t, func(*localcfg.Config) {})
	e.r.res.LeftForYou = []initflow.Left{{
		Stage: initflow.Secrets, Kind: initflow.LeftCommand, Text: selfCommand() + " secrets set acme/app API_KEY",
	}}
	e.writeAdminList(context.Background())
	if *opened {
		t.Errorf("the step opened the runs bucket in a run that left a step for the person: the list is published by the run that finished, and this one says in its own result that it did not")
	}
	if strings.Contains(buf.String(), roleaccess.PathAdminList) {
		t.Errorf("the run names %s, the object it did not write:\n%s", roleaccess.PathAdminList, buf)
	}
}

// TestAdminListNotDerivedFromAnotherInstallationsDatabase: the roster is read
// out of THIS installation's budget database, and the step asks that question
// before it reads anything (budgetDBUnadopted, the one ownership predicate
// every reader and writer of that database asks). A local config — a hand edit,
// or a teammate's config copied with the wrong project in it — whose rtdb_url
// names another installation's database would otherwise derive THAT
// installation's admins and publish them as this project's shared-prefix
// writers: the list is the object that admits a caller to the shared
// `fugaro_p_` prefix, so it would hand another project's admins this one's
// secrets, and the run would look like any other success here.
//
// The fixture is the database another installation marked (infra's DB.Check:
// one Firebase project serves one installation, design D3) with that
// installation's roster in it, so the only thing between the read and the write
// is the guard. Nothing reaches the bucket, and the run says which database it
// refused rather than leaving a person to guess why the list never moved.
func TestAdminListNotDerivedFromAnotherInstallationsDatabase(t *testing.T) {
	e, buf, opened, db := adminListStepEngine(t, func(*localcfg.Config) {})
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "version": 1, "project": "other-installation", "gcp_project": "other-project"})
	e.writeAdminList(context.Background())

	if *opened {
		t.Errorf("the step opened the runs bucket over a database that is not this installation's: the admins it derives there are that installation's, and the object it would write admits them to this project's shared prefix")
	}
	out := buf.String()
	if !strings.Contains(out, "other-project") {
		t.Errorf("the run does not name the GCP project whose mark it read, so a person whose config points at another installation's database has nothing to go on:\n%s", out)
	}
	if !strings.Contains(out, "the admin list was not written") {
		t.Errorf("the run does not say the list was left as it is:\n%s", out)
	}
	if strings.Contains(out, roleaccess.PathAdminList) {
		t.Errorf("the run names %s, the object it did not write:\n%s", roleaccess.PathAdminList, out)
	}
}

// setRoster writes the grants node the update reads, as `fugaro project access
// set` leaves it: the fixture's roster, not this test's own copy of one.
func setRoster(t *testing.T, r *convergeRig, grants ...map[string]any) {
	t.Helper()
	setRosterOn(t, r.db, grants...)
}

// setRosterOn is setRoster over any fake database, so the step's own test seeds
// the roster the same way the converge's does.
func setRosterOn(t *testing.T, db *gcpfake.RTDB, grants ...map[string]any) {
	t.Helper()
	db.Set(roleaccess.PathNode, map[string]any{"grants": grants})
}

// rosterGrant is one stored grant, in the node's own spelling (store.go's
// nodeGrant).
func rosterGrant(address, role, scope string) map[string]any {
	return map[string]any{"user": "user:" + address, "role": role, "scope": scope}
}

// adminListBucket opens a runs bucket. The list is a bucket object, so a test
// reads and writes it through the same opener the update does — the rig's own
// bucket (projectConfigOf(t, r).BucketURL()), or one a step's own test points
// the step at.
func adminListBucket(t *testing.T, url string) *blobx.Bucket {
	t.Helper()
	b, err := blobx.Open(context.Background(), url)
	if err != nil {
		t.Fatalf("opening the runs bucket %s: %v", url, err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// rigBucket is the URL of the runs bucket the rig's config names.
func rigBucket(t *testing.T, r *convergeRig) string {
	t.Helper()
	return projectConfigOf(t, r).BucketURL()
}

// setAdminList writes the object as a previous update would have left it.
func setAdminList(t *testing.T, url string, list []roleaccess.Admin) {
	t.Helper()
	raw, err := roleaccess.EncodeAdminList(list)
	if err != nil {
		t.Fatalf("encoding the fixture list: %v", err)
	}
	b := adminListBucket(t, url)
	if err := b.Put(context.Background(), roleaccess.PathAdminList, raw, "application/json"); err != nil {
		t.Fatalf("writing the fixture %s: %v", roleaccess.PathAdminList, err)
	}
}

// assertAdminList reads the object back and compares the addresses it holds
// with want, sorted, which is the whole of what the intake decides on.
func assertAdminList(t *testing.T, url string, want []string, when string) {
	t.Helper()
	b := adminListBucket(t, url)
	raw, _, err := b.ReadMaxStrict(context.Background(), roleaccess.PathAdminList, roleaccess.MaxAdminListBytes)
	if err != nil {
		t.Fatalf("%s there is no %s in the runs bucket (%v): the intake is left with no list, so it admits nobody to the shared prefix",
			when, roleaccess.PathAdminList, err)
	}
	list, err := roleaccess.ParseAdminList(raw)
	if err != nil {
		t.Fatalf("%s %s does not parse (%v):\n%s", when, roleaccess.PathAdminList, err, raw)
	}
	got := make([]string, 0, len(list))
	for _, a := range list {
		got = append(got, a.Email)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s %s holds %v, want %v:\n%s", when, roleaccess.PathAdminList, got, want, raw)
	}
}

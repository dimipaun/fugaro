package cli

//fugaro:labels image

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	managed "github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// image_build_catalog_resubmit.go's tests: the stage's own submission of a
// catalog rebuild (catalogRebuild's default, B2/D3811) is judged by the managed
// gate exactly as the manual command's is, so the gate's verdict — and its
// refusal — is what a coding agent's session reads for the rebuild the nightly
// check would otherwise have made. The stage prints a returned AgentError as the
// nightly check's fact (catalogOutcome, D3819), which is the acceptance the
// update tests drive through a stub; these are the wiring that stub stands in
// for, and breaking it (admitCatalogResubmit returning before admitEntry) leaves
// no record and no line, which both tests below fail on.
//
// Why the world is the manual command's own (catalogBuildCheckout,
// managedBuildWorld): admitCatalogResubmit makes the same admission
// runImageBuildCatalog does, over the same one-entry document, so a test that
// judged it anywhere else would be asserting about a gate the command never
// reads.

// catalogResubmitEntry is the one entry admitCatalogResubmit is judged for: the
// inline entry directRulesCatalog holds, so the rule that admits it is the one
// about the catalog and not another's.
func catalogResubmitEntry() config.Entry {
	return config.Entry{Name: "alpha", Source: config.Source{Kind: config.SourceInline}}
}

// catalogResubmitCheckout is the project assignment the rebuild restates: the
// fixture's own repository, whose slug the plan is keyed by.
func catalogResubmitCheckout(t *testing.T) catalogCheckRepo {
	t.Helper()
	return catalogCheckRepo{Repo: "acme/app", Slug: mustSlug("bitbucket", "acme/app")}
}

// TestCatalogResubmitIsAdmittedAndRecorded: a coding agent's session rebuilds a
// stale entry through admitCatalogResubmit and the gate admits it — the session
// reads that the verdict is what admits the rebuild (AgentProceeded), and the
// submission's own record is written (oneRecord). A gate call skipped before
// admitEntry leaves neither, so this is the wiring the update stub cannot
// pin.
func TestCatalogResubmitIsAdmittedAndRecorded(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	agentSession(t)
	lc := fixtureConfig(t)

	cmd := gateCmd()
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)

	m, err := admitCatalogResubmit(t.Context(), cmd, &cloudEnv{lc: lc}, directRulesCatalog("alpha"),
		catalogResubmitEntry(), catalogResubmitCheckout(t),
		initflow.Conditions{Agent: agentMarkers[0]})
	if err != nil {
		t.Fatalf("a coding agent's session was refused the rebuild the gate admits: %v", err)
	}
	if !strings.Contains(out.String(), initflow.AgentProceeded(agentMarkers[0])) {
		t.Errorf("the session did not read that the gate's verdict is what admits the rebuild:\n%s", out.String())
	}
	if err := m.recorded(t.Context()); err != nil {
		t.Fatal(err)
	}
	rec := oneRecord(t, w, managedmode.AuditAdmitted)
	if rec.AgentMarker != agentMarkers[0] {
		t.Errorf("the record names the session %q, want %q: a managed project's audit names the session the rebuild was admitted for", rec.AgentMarker, agentMarkers[0])
	}
}

// TestCatalogResubmitIsRefusedWhenTheVerdictDoesNotCome: the window the second
// read exists for — the owner took the project's managed label away between the
// door's read and the rebuild's admission (D1024) — is the acceptance's refusal,
// reached through the real wiring rather than a stub. The session has no verdict
// to proceed on, so it is refused with the marker's own answer, which the stage
// prints as the nightly check's fact, and nothing is recorded.
// stagedBeforeTheGate is the head hook of a rebuild the gate refuses: a copy is
// written only for one it admitted.
func stagedBeforeTheGate(t *testing.T) func(context.Context, config.Entry) catalogHead {
	return func(context.Context, config.Entry) catalogHead {
		t.Error("the copy was staged before the gate admitted the rebuild")
		return catalogHead{}
	}
}

func TestCatalogResubmitIsRefusedWhenTheVerdictDoesNotCome(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	noAgentSession(t)
	lc := fixtureConfig(t)

	// The world the door read, so the revocation below is the only one between
	// the two reads.
	labelled(w.crmFake, initProject)
	stamped, release := w.db.HoldNext(budget.PathKillGlobal)

	cmd := gateCmd()
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)

	done := make(chan error, 1)
	go func() {
		_, _, err := admitAndStage(t.Context(), cmd, &cloudEnv{lc: lc}, directRulesCatalog("alpha"),
			catalogResubmitEntry(), catalogResubmitCheckout(t),
			initflow.Conditions{Agent: agentMarkers[0]}, stagedBeforeTheGate(t))
		done <- err
	}()
	select {
	case <-stamped:
	case <-time.After(10 * time.Second):
		t.Fatal("the admission never read the project's kill switch, so the gate was never reached")
	}
	w.crmFake.SetLabels(initProject, map[string]string{managed.ProjectLabelKey: "no"})
	release()
	err := <-done

	var refused *initflow.AgentError
	if !errors.As(err, &refused) {
		t.Fatalf("a coding agent's session with no verdict to proceed on was not refused with the marker's own answer: %v", err)
	}
	if refused.Marker != agentMarkers[0] {
		t.Errorf("the refusal names the marker %q, want %q", refused.Marker, agentMarkers[0])
	}
	if s := out.String(); strings.Contains(s, initflow.AgentProceeded(agentMarkers[0])) {
		t.Errorf("a rebuild no verdict covered read a sentence that claims one:\n%s", s)
	}
	if got := w.audits(t); len(got) != 0 {
		t.Errorf("a session the gate does not stand in for left %d records (%+v)", len(got), got)
	}
}

// TestCatalogResubmitIsRefusedForANonAdmin: the catalog is the project's (F19),
// so the manual command's gate is the update rebuild's too — a caller who holds
// admin on one repository and no project-scope grant rebuilds nothing, even from
// a session the managed gate would admit. The refusal is catalogNotAdminError,
// which the stage prints as the entry's one-line not-rebuilt refusal
// (catalogOutcome) rather than failing the update, and nothing is recorded.
//
// Why the same world the admitted case uses: the only difference between the
// two is the roster, so a gate wired anywhere but in front of admitEntry would
// let this one through.
func TestCatalogResubmitIsRefusedForANonAdmin(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	agentSession(t)
	lc := fixtureConfig(t)

	const nonAdmin = "nonadmin@example.com"
	accessAs(t, w.db, nonAdmin,
		userStored(t, accessMember(t, nonAdmin), accesslib.RoleAdmin, accessRepoCanon))

	cmd := gateCmd()
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)

	_, _, err := admitAndStage(t.Context(), cmd, &cloudEnv{lc: lc}, directRulesCatalog("alpha"),
		catalogResubmitEntry(), catalogResubmitCheckout(t),
		initflow.Conditions{Agent: agentMarkers[0]}, stagedBeforeTheGate(t))

	var notAdmin *catalogNotAdminError
	if !errors.As(err, &notAdmin) {
		t.Fatalf("a caller with no project-scope grant rebuilt an entry the project owns: %v", err)
	}
	if s := out.String(); strings.Contains(s, initflow.AgentProceeded(agentMarkers[0])) {
		t.Errorf("a rebuild the project-admin gate refuses read a sentence that claims it was admitted:\n%s", s)
	}
	if got := w.audits(t); len(got) != 0 {
		t.Errorf("a caller the project-admin gate refuses left %d records (%+v)", len(got), got)
	}
}

// TestCatalogResubmitIsNotANonAdminWhenTheGateCouldNotRun: the project-admin
// gate's other answers are not a caller the roster refuses. A roster this
// machine cannot read is a check that did not run, so it is the stage's own
// failure and keeps its own sentence; reading it as a non-admin caller would
// print the admin's line for a cause that is not one, and send the reader to
// ask for a grant that cannot change the answer.
func TestCatalogResubmitIsNotANonAdminWhenTheGateCouldNotRun(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	agentSession(t)
	lc := fixtureConfig(t)
	// A grants node that is there and cannot be read: the refusal is the
	// database's, not the caller's (accessJudge).
	w.db.Set(accesslib.PathNode, "not a grants node")
	userPairAs(t, accessMember(t, "anyone@example.com"))

	cmd := gateCmd()
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)

	_, err := admitCatalogResubmit(t.Context(), cmd, &cloudEnv{lc: lc}, directRulesCatalog("alpha"),
		catalogResubmitEntry(), catalogResubmitCheckout(t),
		initflow.Conditions{Agent: agentMarkers[0]})
	if err == nil {
		t.Fatal("a roster that could not be read admitted the rebuild")
	}
	var notAdmin *catalogNotAdminError
	if errors.As(err, &notAdmin) {
		t.Errorf("a gate that could not run was reported as a caller the roster refuses (%v): the stage prints the admin's line for a cause that is not one", err)
	}
}

// TestCatalogResubmitSurvivesAnUnreadablePublishedNode: a published node this
// machine cannot read is not a reason to fail the update's images stage. The
// stage read the entry from this machine's own configuration and hands it in,
// and effectiveCatalog leaves that catalog standing when the node cannot be
// read, so the rebuild goes on from it and says the node was not read. Failing
// here would stop the stage, and every stage after it, over a read this rebuild
// does not depend on.
func TestCatalogResubmitSurvivesAnUnreadablePublishedNode(t *testing.T) {
	_, _, f := catalogBuildCheckout(t, bitbucketYAML, catalogBuildThreeYAML)
	w := managedBuildWorld(t, f, managedBuildMarker(1))
	agentSession(t)
	lc := fixtureConfig(t)
	// A deployed rules marker and a node that is there and is not one this
	// reader reads: without the marker the node is never read at all
	// (projectpolicy.readNode), so both are what make the read fail.
	w.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
	w.db.Set(projectpolicy.PathShared(), "not a policy node")

	cmd := gateCmd()
	cmd.SetContext(t.Context())
	out := &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(out)

	err := runCatalogResubmit(cmd, "alpha", imageBuildOptions{lc: lc})
	if err != nil && strings.Contains(err.Error(), "a rebuild reads its entry from the catalog") {
		t.Fatalf("an unreadable published policy failed the update's own rebuild: %v", err)
	}
	if !strings.Contains(out.String(), "could not read the project's published policy") {
		t.Errorf("the rebuild did not say the published policy could not be read:\n%s", out.String())
	}
}

// TestCatalogResubmitPrintsItsSource: the command's stdout names the commit a
// submitted rebuild was pinned to, so an update's captured output carries it
// when the update fails.
func TestCatalogResubmitPrintsItsSource(t *testing.T) {
	fb, gcs, _ := catalogBuildCheckout(t, bitbucketYAML, catalogBuildYAML)
	agentSession(t)
	was := checkEndpoints
	checkEndpoints = gcp.Endpoints{CloudBuild: fb.URL + "/", NoAuth: true}
	t.Cleanup(func() { checkEndpoints = was })
	putResubmitRecord(t, gcs, config.Entry{Name: "base"})

	cmd := gateCmd()
	cmd.SetContext(t.Context())
	out, errw := &strings.Builder{}, &strings.Builder{}
	cmd.SetOut(out)
	cmd.SetErr(errw)
	if err := runCatalogResubmit(cmd, "base", imageBuildOptions{lc: fixtureConfig(t)}); err != nil {
		t.Fatalf("%v\n%s", err, errw)
	}
	if want := "base: building acme/app at 0123456 (last build's commit)\n"; out.String() != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

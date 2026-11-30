package cli

// update_noop_e2e_test.go is NU3's acceptance for D3464: the second `fugaro
// update` of an installation the first one converged touches nothing. Where
// NU5 measures what the tail steps of the door leave on disk, this one measures
// the run's own traffic: the whole of what a repeat run may cost is reading the
// world, and every call that is not a read is a step that had nothing to do and
// did it anyway.
//
// The three kinds of traffic the plan names are one check each, because each is
// a different place a step can write and a different reason it should not: a
// plan or an apply is Terraform's own minutes (D3464, D3477), a mutating Cloud
// Run admin call is a new revision of a job or a service, and a bucket or a
// database write is the installation's own records being replaced under
// whatever reads them. The one write a repeat run does make is its own update
// lease (UP1b), which is what a second machine waits on.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runindex"
)

// updateLeasePrefix is where a run's own update lease lives (UP1b,
// `fugaro/leases/update` in the state bucket): the one write the plan exempts,
// because it is how the run holds the installation while it looks at it.
const updateLeasePrefix = "fugaro/leases/"

// TestUpdateTwiceSecondTouchesNothing: `fugaro update` run twice over the same
// installation leaves the second run nothing to do — no plan, no apply, no
// Cloud Run admin call that changes anything, and no bucket or database write
// outside its own update lease.
//
// The measured run is the second of two after the convergence, and the run
// before it is what makes that a fair question: the first update applies (the
// fixture is a release behind), and the one after it is where a step that
// stamped a fingerprint after a later stage had moved one of that root's inputs
// gets to settle (D3477). What it leaves is the state this test reads: an
// installation with nothing left for the door to do.
//
// The failure it pins is invisible from the outside — a repeat run that plans
// every root and rewrites what it read looks exactly like one that does not,
// and only its duration and its bill say otherwise. That is the whole point of
// D3464, and why a step that writes on a repeat run is a defect to fix in that
// step rather than a line to add to this test.
func TestUpdateTwiceSecondTouchesNothing(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	// The two facts the converge fixture deliberately leaves untrue — a fresh
	// Firebase project has no database, and no run history has been indexed —
	// are settled before the convergence, so the door's own steps are the only
	// things left by the time the run this test measures starts. Left unsettled,
	// the database's creation and the history job's walk would answer for them.
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	if _, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the settling run stopped (exit %d):\n%s", ExitCode(err), errOut)
	}

	tfBefore := len(noopTerraformCalls(t, r.initRig))
	runBefore := len(r.run.Requests())
	gcsBefore, rtdbBefore := len(r.gcs.Requests()), len(r.db.Requests())
	built := len(r.builder.specs)

	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the repeat run stopped (exit %d), so the installation still needs a second command:\n%s\n%s", ExitCode(err), out, errOut)
	}

	noopPlansNothing(t, r, tfBefore, out)
	noopMovesNoRunResource(t, r, runBefore, out)
	noopWritesNoBucket(t, r.gcs, gcsBefore, out)
	noopWritesNoDatabase(t, r.db, rtdbBefore, out)
	if now := len(r.builder.specs); now != built {
		t.Errorf("the repeat run submitted %d job image build(s) to Cloud Build: a build is the write this run has least reason to make\n%s", now-built, out)
	}
}

// noopTerraformCalls is every terraform call the run made, in every root: tfRan
// answers for one root and one subcommand, and the question here is the whole of
// what the run asked of Terraform, including a root a step invented.
func noopTerraformCalls(t *testing.T, r *initRig) []tfCall {
	t.Helper()
	b, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []tfCall
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var c tfCall
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// noopPlansNothing fails on every terraform call the repeat run made: a root
// whose inputs did not move is skipped before `init` (NU2), and the installation
// root is planned at most once per run even when it is not (D3477). Every call
// here is a plan, an apply or the init that precedes one — the reads a
// fingerprint itself is made of are storage calls, not terraform ones.
func noopPlansNothing(t *testing.T, r *convergeRig, before int, out string) {
	t.Helper()
	for _, c := range noopTerraformCalls(t, r.initRig)[before:] {
		t.Errorf("the repeat run ran `terraform %s` in %s: a root whose inputs did not move is not planned at all (D3464)\n%s",
			strings.Join(c.Args, " "), filepath.Base(c.Dir), out)
	}
}

// noopMovesNoRunResource fails on every Cloud Run admin call the repeat run made
// that is not a read: a GET is how a step reads the job or the service it is
// about, and anything else is a revision nobody asked for.
func noopMovesNoRunResource(t *testing.T, r *convergeRig, before int, out string) {
	t.Helper()
	for _, rq := range r.run.Requests()[before:] {
		if rq.Method == "GET" {
			continue
		}
		t.Errorf("the repeat run made a mutating Cloud Run admin call %s %s: want reads only (D3464)\n%s", rq.Method, rq.Path, out)
	}
}

// noopWritesNoBucket fails on every object the repeat run wrote to a bucket,
// outside the one its own update lease lives at (UP1b). Every other object is a
// record something else may be reading — the intake reads the admin list, the
// next run reads a fingerprint — so replacing one for no reason is the write
// this acceptance is about.
func noopWritesNoBucket(t *testing.T, srv *gcpfake.GCS, before int, out string) {
	t.Helper()
	for _, rq := range srv.Requests()[before:] {
		if !noopWrite(rq) || strings.Contains(rq.Path, updateLeasePrefix) {
			continue
		}
		t.Errorf("the repeat run wrote %s %s (body %.120s): a repeat run writes no bucket object but its own update lease (D3464)\n%s",
			rq.Method, rq.Path, rq.Body, out)
	}
}

// noopWritesNoDatabase is the same for the budget database, which is the RTDB a
// step writes the project mark, the policy node and the rules into.
func noopWritesNoDatabase(t *testing.T, srv *gcpfake.RTDB, before int, out string) {
	t.Helper()
	for _, rq := range srv.Requests()[before:] {
		if !noopWrite(rq) {
			continue
		}
		t.Errorf("the repeat run wrote %s %s (body %.120s): a repeat run writes no database node (D3464)\n%s",
			rq.Method, rq.Path, rq.Body, out)
	}
}

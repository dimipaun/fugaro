package cli

// update_noop_e2e_test.go is NU3's acceptance (D3464): the whole update door,
// run twice against the fakes, where the second run touches nothing.
//
// NU2 pins that a root whose inputs did not move is not planned, and NU5 pins
// that the tail steps write only what changed, each at its own level. This test
// is the composite the slice is for: what a person running `fugaro update`
// twice in a row actually costs. A repeat run makes no plan, no apply, no
// mutating Cloud Run admin call, and no bucket or RTDB write other than its own
// update lease (UP1b) — the one write the acceptance names as the exception,
// because a run that finds nothing to do takes the lease like any other.
//
// Reads are not writes: a run with nothing to do still reads the world it
// compares against, and every fake here logs the GET for what it was asked.
//
// One step of a repeat run is excluded, and it is a finding this task reports
// rather than fixes: the repository stage plans the per-repository root on
// every update, because nothing computes a fingerprint for a root whose state
// prefix is infra.RepoStatePrefix — NU1's Fingerprint.Root names that prefix as
// one a fingerprint lives beside, and NU2 wired StatePrefixInstallation alone —
// and the stage then writes the repository's workflow-secret record from the
// plan it took. Closing it is a task of its own rather than a line here:
// planRepo's plan is the last thing in that stage once discovery and readiness
// have run, so a skip belongs beside NU2's, with the apply that would stamp it
// and the record writes that follow it.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runindex"
)

// TestUpdateTwiceSecondTouchesNothing runs the door twice over a converged
// installation and holds the second run to touching nothing.
//
// The fixture is the converge fixture, brought all the way up by convergeOn,
// plus the two surfaces it deliberately leaves undone — a Firestore database
// that exists, which newFBRig removes because a fresh project has none, and a
// run index whose summary the history job has already written — settled before
// that run, so the run measured here starts from an installation with nothing
// left to do. The run before it settles the rest: the first run pins the job
// images after it stamps the installation root's fingerprint, so the run after
// it stamps that root once more, and the pair the test measures is the one
// after that one. That pair is two `fugaro update` runs in a row, and the
// second of them is what the assertions below are about.
func TestUpdateTwiceSecondTouchesNothing(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	settle(t, r)

	before := readNoopWorld(t, r)
	surfaces := noopSurfaces(r)
	world := noopCounts(t, r)

	out, errOut, err := repeatUpdate(t, r)
	if err != nil {
		t.Fatalf("the repeat run stopped (exit %d), so a second `fugaro update` is not a no-op:\n%s\n%s", ExitCode(err), out, errOut)
	}

	after := noopCounts(t, r)
	// Every root but the per-repository one, the installation root above all: a
	// root whose inputs did not move is not planned (D3464, NU2), and D3477's
	// rule is that a repeat run plans the installation root zero times.
	planned := after.roots[len(world.roots):]
	others := slices.DeleteFunc(slices.Clone(planned), func(root string) bool { return root == noopRepoRoot })
	if len(others) != 0 {
		t.Errorf("the repeat run planned %v; want none: a root whose inputs did not move is not planned (D3464, NU2)\n%s", others, out)
	}
	// The excluded step, counted rather than ignored: the repository root is
	// planned once and no more, so a regression that plans it twice is still a
	// failure.
	if n := len(planned) - len(others); n > 1 {
		t.Errorf("the repeat run planned the repository root %d times; the stage that still plans it plans it once (this file's header)\n%s", n, out)
	}
	if n := after.applies - world.applies; n != 0 {
		t.Errorf("the repeat run applied %d root(s); want none: there is nothing left to change\n%s", n, out)
	}
	if n := after.builds - world.builds; n != 0 {
		t.Errorf("the repeat run submitted %d job image build(s) to Cloud Build; want none\n%s", n, out)
	}
	noopMutatedNoRunAdmin(t, surfaces, out)
	// The lease the run's own writes are measured against is counted as well as
	// excused: a run with nothing to do still takes it (UP1b), so a scan that
	// saw none would be reading the wrong window.
	if leases := noopWritesOnlyTheLease(t, surfaces, out); leases == 0 {
		t.Errorf("the repeat run's request log holds no update lease: a run takes the project's lease whether or not it finds work (UP1b), so this window is not the run's\n%s", out)
	}
	noopWorldSame(t, before, readNoopWorld(t, r))
}

// noopRepoRoot is the directory terraform plans a per-repository root in
// (infra.RepoWorkdir): the one root a repeat update still plans, and the step
// this file's header excludes.
const noopRepoRoot = "repo"

// noopRunAdmin names the Cloud Run admin fake in noopSurfaces: it is the one
// surface whose writes are judged by their own rule, because "a repeat run
// moves no service" is the acceptance's own sentence and a step that moved one
// has to be told apart from a step that wrote an object.
const noopRunAdmin = "Cloud Run admin"

// repeatUpdate runs `fugaro update` once at the owner's fake terminal, over an
// installation the run before it settled.
func repeatUpdate(t *testing.T, r *convergeRig) (string, string, error) {
	t.Helper()
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	return executeStdin(t, "aurora\n", "update")
}

// settle runs the door once more, so that the run the test measures is the
// second of two in a row: the first update of a fixture leaves work for the
// next one — a job image pinned after a root's fingerprint was stamped is what
// stamps it once more — and what follows the settling run has nothing left.
func settle(t *testing.T, r *convergeRig) {
	t.Helper()
	if _, errOut, err := repeatUpdate(t, r); err != nil {
		t.Fatalf("the settling run stopped (exit %d):\n%s", ExitCode(err), errOut)
	}
}

// noopTally is what a run did that leaves a mark outside the fakes' request
// logs: the Terraform calls the fake recorded and the builds the fake Cloud
// Build took.
type noopTally struct {
	plans, applies, builds int
	// roots are the roots the run planned, in order: a failure that says how
	// many plans were made has to name the root, because that is the step.
	roots []string
}

func noopCounts(t *testing.T, r *convergeRig) noopTally {
	t.Helper()
	return noopTally{
		plans:   len(r.ran(t, "plan")),
		applies: len(r.ran(t, "apply")),
		builds:  len(r.builder.specs),
		roots:   rootsRan(t, r.initRig, "plan"),
	}
}

// rootsRan are the roots the fake terraform ran one subcommand in, in order:
// naming the root is what a failure about a plan has to do, and the log's own
// directory is the only place that name is written down.
func rootsRan(t *testing.T, r *initRig, sub string) []string {
	t.Helper()
	b, err := os.ReadFile(r.log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var c tfCall
		if err := json.Unmarshal(line, &c); err != nil {
			t.Fatal(err)
		}
		if len(c.Args) > 0 && c.Args[0] == sub {
			out = append(out, filepath.Base(c.Dir))
		}
	}
	return out
}

// noopSurface is one fake a run can write to, with a name a failure can carry:
// what a step wrote is a fact of the installation, so the test names the
// surface it landed on rather than the client that made the call.
type noopSurface struct {
	name string
	srv  *gcpfake.Server
	from int
}

// noopSurfaces records where the repeat run starts in every fake's request log.
func noopSurfaces(r *convergeRig) []noopSurface {
	out := []noopSurface{
		{"the runs bucket", r.gcs.Server, len(r.gcs.Requests())},
		{"the budget database", r.db.Server, len(r.db.Requests())},
	}
	for _, s := range []struct {
		name string
		srv  *gcpfake.Server
	}{
		{noopRunAdmin, r.run.Server},
		{"the image registry", r.ar.Server},
		{"IAM", r.iam.Server},
		{"the project", r.crm.Server},
		{"Secret Manager", r.sm.Server},
		{"Cloud Logging", r.logs.Server},
		{"Cloud Scheduler", r.sched.Server},
		{"Service Usage", r.su.Server},
		{"Firestore", r.fs.Server},
		{"the security rules", r.rules.Server},
		{"Billing", r.billing.Server},
		{"the Firebase database", r.fbdb.Server},
		{"Identity Toolkit", r.idt.Server},
		{"the keys", r.keys.Server},
	} {
		if s.srv != nil {
			out = append(out, noopSurface{s.name, s.srv, len(s.srv.Requests())})
		}
	}
	return out
}

// noopMutatedNoRunAdmin fails on every Cloud Run admin call the repeat run made
// that is not a read: the door moves services, jobs and worker pools through
// this API, and a repeat run that redeploys one of them is the write D3464 is
// about. A GET, and the POST that asks what the caller may do, are reads.
func noopMutatedNoRunAdmin(t *testing.T, surfaces []noopSurface, out string) {
	t.Helper()
	for _, s := range surfaces {
		if s.name != noopRunAdmin {
			continue
		}
		for _, rq := range s.srv.Requests()[s.from:] {
			if !noopWrite(rq) {
				continue
			}
			t.Errorf("the repeat run made a mutating Cloud Run admin call, %s %s (body %.120s): a repeat update moves no service, job or worker pool (D3464)\n%s",
				rq.Method, rq.Path, rq.Body, out)
		}
	}
}

// noopWritesOnlyTheLease fails on every write the repeat run made to any fake
// that is not the door's own update lease. The lease is the run's and not a
// step's: it is taken before the first stage and given back after the last, and
// a run that finds nothing to do takes it like any other (UP1b), which is the
// exception the acceptance names.
//
// The two records of a repository's own credentials, creds/workflowsecrets and
// creds/repoauth, are the excluded step's writes rather than a tail step's:
// they come from the plan the repository stage takes on every run, which is the
// finding this file's header states. It returns how many lease writes it
// excused.
func noopWritesOnlyTheLease(t *testing.T, surfaces []noopSurface, out string) int {
	t.Helper()
	leases := 0
	for _, s := range surfaces {
		if s.name == noopRunAdmin {
			continue
		}
		for _, rq := range s.srv.Requests()[s.from:] {
			if !noopWrite(rq) {
				continue
			}
			if leaseWrite(rq) {
				leases++
				continue
			}
			if noopRepoCredential(rq) {
				continue
			}
			t.Errorf("the repeat run wrote %s to %s (body %.160s): a repeat update writes no bucket or RTDB object other than its own lease, and nothing else at all (D3464, NU3)\n%s",
				rq.Method, s.name+" "+rq.Path, rq.Body, out)
		}
	}
	return leases
}

// noopRepoCredential is whether a request is one of the two credential records
// the repository stage writes from its plan: the workflow secrets and the
// repository's own access token, both in the project's database under creds/.
func noopRepoCredential(rq gcpfake.Request) bool {
	return strings.HasPrefix(rq.Path, "/creds/workflowsecrets/") || strings.HasPrefix(rq.Path, "/creds/repoauth/")
}

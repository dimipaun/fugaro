package cli

//fugaro:labels init

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
)

const enableCommand = "gcloud services enable cloudresourcemanager.googleapis.com --project proj-1234"

// noEnableWait makes the retries after an enable immediate.
func noEnableWait(t *testing.T, n int) {
	t.Helper()
	old := resourceManagerRetries
	resourceManagerRetries = make([]time.Duration, n)
	t.Cleanup(func() { resourceManagerRetries = old })
}

// With Cloud Resource Manager disabled, the project's name typed at a terminal
// enables it through Service Usage (a change even under --plan-only), waits
// for the enable to propagate, and carries on. Nothing confirms it under
// --plan-only (TestPlanOnlyChangesNothing).
func TestInitEnablesResourceManager(t *testing.T) {
	noEnableWait(t, 5)
	r := newInitRig(t)
	r.stateBucket()
	r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
	r.su.Propagation = 2
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, initProjectName+"\n", "setup", "--plan-only")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if got := r.su.Enables(); !slices.Equal(got, []string{infra.ServiceResourceManager}) {
		t.Fatalf("enables = %q", got)
	}
	if !strings.Contains(out, "⚠ CONFIRM (project aurora, GCP project proj-1234): enables the Cloud Resource Manager API (cloudresourcemanager.googleapis.com)") ||
		!strings.Contains(out, "enabled cloudresourcemanager.googleapis.com in proj-1234") {
		t.Errorf("no confirmation or change line:\n%s", out)
	}
	if n := strings.Count(errOut, "waiting for the Cloud Resource Manager API"); n != 2 {
		t.Errorf("%d progress lines on stderr, want 2:\n%s", n, errOut)
	}
	if len(r.ran(t, "plan")) != 1 || len(r.ran(t, "apply")) != 0 {
		t.Fatalf("calls = %q", r.calls(t))
	}

	// --json at a terminal confirms no step at all, so the enable is refused
	// and the API stays disabled: a plan cannot be given a word it never had
	// (T7, D1540), and the refusal names the flag rather than a terminal.
	r = newInitRig(t)
	r.stateBucket()
	r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
	_, _, err = executeStdin(t, initProjectName+"\n", "setup", "--plan-only", "--json")
	if ExitCode(err) != ExitUserError || err == nil || !strings.Contains(err.Error(), "--json") || len(r.su.Enables()) != 0 {
		t.Fatalf("--json: exit %d, err %v, enables %q", ExitCode(err), err, r.su.Enables())
	}
}

// An enabled Resource Manager asks nothing and enables nothing.
func TestInitResourceManagerEnabledAsksNothing(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	out, _, err := executeStdin(t, "", "setup", "--plan-only")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.su.Requests()) != 0 || strings.Contains(out, "Cloud Resource Manager") {
		t.Fatalf("service usage calls %v, output:\n%s", r.su.Requests(), out)
	}
}

// Without a terminal nothing is enabled: exit 1 naming the terminal the
// confirmation needs and the command to run by hand. At a terminal the person
// there is the confirmation, and nothing is read for it (T7).
func TestInitResourceManagerDisabledNeedsConfirmation(t *testing.T) {
	noEnableWait(t, 1)
	r := newInitRig(t)
	r.stateBucket()
	r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
	noTerminal(t)
	_, _, err := executeStdin(t, "", "setup", "--plan-only")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), enableCommand) || !strings.Contains(err.Error(), "needs a real terminal") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(r.su.Enables()) != 0 || len(r.calls(t)) > 1 { // terraform version only
		t.Fatalf("enables %q, terraform calls %q", r.su.Enables(), r.calls(t))
	}

	fakeTerminal(t)
	_, _, err = executeStdin(t, "no\n", "setup", "--plan-only")
	if err != nil || len(r.su.Enables()) != 1 {
		t.Fatalf("a person at the terminal: exit %d, err %v, enables %q", ExitCode(err), err, r.su.Enables())
	}
}

// A refused enable (no permission to enable services) is a remote error.
func TestInitResourceManagerEnableRefused(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
	r.su.Refuse(http.StatusForbidden, "PERMISSION_DENIED", "AUTH_PERMISSION_DENIED", "Permission denied to enable service [cloudresourcemanager.googleapis.com]")
	fakeTerminal(t)
	_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--plan-only")
	if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "Permission denied to enable service") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
	if len(r.ran(t, "plan")) != 0 {
		t.Fatalf("calls = %q", r.calls(t))
	}
}

// An enable that never propagates within the retries is a remote error
// that says to rerun.
func TestInitResourceManagerNeverPropagates(t *testing.T) {
	noEnableWait(t, 3)
	r := newInitRig(t)
	r.stateBucket()
	r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
	r.su.Propagation = 100
	fakeTerminal(t)
	_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--plan-only")
	if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "rerun fugaro setup") {
		t.Fatalf("exit %d, err %v", ExitCode(err), err)
	}
}

// A disabled API other than Resource Manager holds nothing, so init plans
// the create of what it holds: Cloud Logging's log bucket here.
func TestInitDisabledLoggingPlansCreate(t *testing.T) {
	r := newInitRig(t)
	r.stateBucket()
	r.logs.AddBucket(initProject, "global", infra.LogBucket, "ACTIVE", infra.LogBucketDescription)
	r.su.Disable("logging.googleapis.com", r.logs.Server)
	if _, errOut, err := executeStdin(t, "", "setup", "--plan-only"); err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if len(r.su.Enables()) != 0 {
		t.Errorf("enables = %q; only Terraform enables Cloud Logging", r.su.Enables())
	}
	b, err := os.ReadFile(filepath.Join(r.root(), infra.ImportsFile))
	if err != nil || strings.Contains(string(b), "google_logging") {
		t.Fatalf("imports (%v):\n%s", err, b)
	}
}

// A disabled Storage API is an environment error at the state bucket,
// the Terraform backend: exit 2, never a create offer or "no state".
// `setup` on an installation this machine already has is the one case the
// managed read stands in front of, and it is the read that gets there first:
// the converge's first act is TN1's stop (T3), and with Storage answering 403
// the read cannot prove the project and answers "is not managed" — which
// internal/infra/managed answers a 403 as, on purpose, because a project the
// caller cannot read is one whose confirmations are asked rather than skipped.
// So that run is refused at the head, naming the command that flags a project,
// and it never reaches the state bucket. The other three check the state bucket
// before anything that reads the marks, and report the environment error.
//
// What all four still prove is the property the test is for: nothing is offered
// to create, no request goes out that is not a read, and Terraform is never run
// over a backend that is not there.
func TestInitStorageDisabledIsRemote(t *testing.T) {
	for _, tc := range []struct {
		args []string
		// stoppedByTheManagedRead is whether the run's own first act is the
		// gate's read rather than the state bucket check.
		stoppedByTheManagedRead bool
		// unmarked is a row whose own door refuses a managed project before it
		// reaches the state bucket check at all (--forget): its world is the
		// installation of a project nothing marks, which is the only one that
		// has a rollback.
		unmarked bool
	}{
		{args: []string{"setup"}, stoppedByTheManagedRead: true},
		{args: []string{"setup", "--plan-only"}},
		{args: []string{"update", "--forget"}, unmarked: true},
		{args: []string{"setup", "--config-only"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			r := newInitRig(t)
			if tc.unmarked {
				r.unmarkedInstallation(t)
			}
			r.stateBucket()
			r.su.Disable("storage.googleapis.com", r.gcs.Server)
			out, _, err := executeStdin(t, "", tc.args...)
			if tc.stoppedByTheManagedRead {
				if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "is not managed") {
					t.Fatalf("exit %d, err %v; want the stop naming the project's own half of the fact", ExitCode(err), err)
				}
				if !strings.Contains(err.Error(), managedFlagCommand()) {
					t.Errorf("the refusal names no command that flags a project:\n%s", err)
				}
			} else if ExitCode(err) != ExitRemoteError || !strings.Contains(err.Error(), "state bucket") {
				t.Fatalf("exit %d, err %v", ExitCode(err), err)
			}
			if strings.Contains(out, "creates gs://") {
				t.Errorf("offered to create the state bucket:\n%s", out)
			}
			for _, q := range r.gcs.Requests() {
				if q.Method != http.MethodGet {
					t.Errorf("sent %s %s", q.Method, q.Path)
				}
			}
			if len(r.ran(t, "plan")) != 0 {
				t.Errorf("calls = %q", r.calls(t))
			}
		})
	}
}

// --plan-only never creates anything: not the state bucket, not an enabled
// API. What the plan needs first is the project's name typed at a terminal, or
// the run stops with the route — and no route names a flag any more, which is
// why the refusal is checked for one (T11, docs/no-prompt-policy).
func TestPlanOnlyChangesNothing(t *testing.T) {
	noEnableWait(t, 1)
	t.Run("Resource Manager disabled", func(t *testing.T) {
		r := newInitRig(t)
		r.stateBucket()
		r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
		_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--plan-only")
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), enableCommand) || strings.Contains(err.Error(), "--yes") {
			t.Fatalf("exit %d, err %v", ExitCode(err), err)
		}
		if len(r.su.Enables()) != 0 {
			t.Fatalf("enables = %q", r.su.Enables())
		}
	})
	t.Run("no state bucket", func(t *testing.T) {
		r := newInitRig(t) // no r.stateBucket()
		_, _, err := executeStdin(t, initProjectName+"\n", "setup", "--plan-only")
		if ExitCode(err) != ExitUserError || strings.Contains(err.Error(), "--yes") {
			t.Fatalf("exit %d, err %v", ExitCode(err), err)
		}
		for _, q := range r.gcs.Requests() {
			if q.Method != http.MethodGet {
				t.Fatalf("a write reached storage: %s %s", q.Method, q.Path)
			}
		}
	})
}

// --plan-only confirms nothing, in any mode: the converge, --firebase-project,
// --repo, with or without --json. With the Cloud Resource Manager API disabled
// no enable call is made.
func TestPlanOnlyNeverConfirmsInAnyMode(t *testing.T) {
	noEnableWait(t, 1)
	for name, args := range map[string][]string{
		"converge":           {"setup", "--plan-only"},
		"--json":             {"setup", "--plan-only", "--json"},
		"--firebase-project": {"setup", "--plan-only", "--firebase-project", initProject},
		"--repo":             {"setup", "--repo", "--plan-only"},
		"--repo --json":      {"setup", "--repo", "--plan-only", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newInitRig(t)
			r.stateBucket()
			r.su.Disable(infra.ServiceResourceManager, r.crm.Server)
			_, _, _ = executeStdin(t, "", args...)
			if got := r.su.Enables(); len(got) != 0 {
				t.Fatalf("enables = %q", got)
			}
			if len(r.ran(t, "apply")) != 0 {
				t.Fatalf("applied: %q", r.calls(t))
			}
		})
	}
	// The internal half a covered run carries, at the one place it is read: no
	// flag sets it any more (T11), and --plan-only outranks it whatever it says.
	var out strings.Builder
	r := &initRun{o: &initOptions{yes: true, planOnly: true}, w: &out, cmd: NewRootCmd()}
	if ok, err := r.ask("changes something"); err != nil || ok {
		t.Fatalf("ask under --plan-only with a covered run: %v, %v", ok, err)
	}
	if got := r.stepConfirmation(true); got != stepLeave {
		t.Errorf("--plan-only with a covered run leaves the step as %v, want it left", got)
	}
}

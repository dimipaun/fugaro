package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// update_lock_test.go is the installation half of the workdir lock: two
// `fugaro update` runs on one installation. internal/infra's own
// workdirlock_test.go holds the lock itself (the refusal's sentence, the
// kernel's release when the holder is killed); what is here is the pair of
// converges the real failure was made of — the log of 2026-11-09 has
// 20261109114021 and 20261109114035 fourteen seconds apart, and 114021 died
// in terraform plan with "Failed to write plan file: open fugaro.tfplan: no
// such file or directory" because 114035's PrepareWorkdir had removed
// <workdir>/gcp under it.
//
// The two runs are a goroutine and a second process of this binary: the lock
// is the kernel's between processes, so the exclusion between two of them is
// what the test has to be made of. TestMain dispatches the second one
// (main_test.go), and the first one is held inside terraform by the rig's own
// wrapper.

// planMarker is what faketerraform puts in every plan file it writes with -out=
// (its own PlanMarker, which is the fake's main package's and so is not
// importable from here).
const planMarker = "fake-terraform-plan\n"

// convergeChildEnv marks the re-executed test binary as the other fugaro update
// process; convergeChildHome carries the XDG homes it must work in past
// TestMain's own, and convergeChildJSON makes it read its answer as one object.
// asJSON is off for the first update of a pair, which applies at this terminal
// and confirms its steps, and on for the second, which reaches no stage to
// confirm.
const (
	convergeChildEnv  = "FUGARO_TEST_CONVERGE_CHILD"
	convergeChildHome = "FUGARO_TEST_CONVERGE_CHILD_XDG_"
	convergeChildJSON = "FUGARO_TEST_CONVERGE_CHILD_JSON"
	convergeChildWait = "FUGARO_TEST_CONVERGE_CHILD_WAIT"
)

// lockedBuffer is a bytes.Buffer a run keeps writing while the test reads it:
// the update that waits prints a liveness line for as long as it waits, and the
// test watches for that line while the run is still going. Reading a plain
// bytes.Buffer another goroutine writes is a race.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// updateInto runs one `fugaro update` with its output going to the test's own
// buffers and returns the command's error. It takes no *testing.T, because it
// runs in a goroutine while another update is still in flight, and t.Fatal is
// not allowed there.
func updateInto(out, errOut io.Writer, asJSON bool) error {
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	args := []string{"update"}
	if asJSON {
		args = append(args, "--json")
	}
	cmd.SetArgs(NormalizeArgs(args))
	return cmd.Execute()
}

// updateInProcess is updateInto over two buffers: the command the test's own
// process runs.
func updateInProcess(asJSON bool) (string, string, error) {
	var out, errOut lockedBuffer
	err := updateInto(&out, &errOut, asJSON)
	return out.String(), errOut.String(), err
}

// runConvergeChild is the other process, whose exit code is the command's. It
// is main_test.go's TestMain that reaches it, for the reason stated there.
func runConvergeChild() int {
	// TestMain gave the child TestMain's own three directories; the rig's are
	// the ones the other update is working in, and the two have to be the same
	// installation for the test to mean anything.
	for _, k := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		if v := os.Getenv(convergeChildHome + k); v != "" {
			os.Setenv(k, v)
		}
	}
	if os.Getenv(convergeChildWait) != "" {
		updateLeaseWait = testLeaseWait
	}
	out, errOut, err := updateInProcess(os.Getenv(convergeChildJSON) != "")
	fmt.Fprint(os.Stdout, out)
	fmt.Fprint(os.Stderr, errOut)
	if err != nil {
		// The line cmd/fugaro/main.go prints for a failure its account did not:
		// without it the second process would say nothing at all, and the test
		// would be checking a refusal nobody ever sees.
		PrintFailure(os.Stderr, err)
	}
	return ExitCode(err)
}

// runningUpdate is one `fugaro update` a test started and can watch while it
// runs, in this process or in its own.
type runningUpdate struct {
	out, errOut *lockedBuffer
	done        chan error
	cmd         *exec.Cmd // nil for the run in this process
}

// startUpdate starts `fugaro update` in a goroutine, in this process.
func startUpdate(asJSON bool) *runningUpdate {
	u := &runningUpdate{out: &lockedBuffer{}, errOut: &lockedBuffer{}, done: make(chan error, 1)}
	go func() { u.done <- updateInto(u.out, u.errOut, asJSON) }()
	return u
}

// startChild starts the other fugaro update process, in the rig's installation
// and with its output captured, and returns it still running. A second process
// is what the kernel's workdir lock is between, and it is also what the failure
// of 2026-11-09 was made of: two invocations of the binary, not two runs of one.
func startChild(t *testing.T, asJSON bool) *runningUpdate {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Dir = wd
	cmd.Env = append(os.Environ(), convergeChildEnv+"=1")
	if asJSON {
		cmd.Env = append(cmd.Env, convergeChildJSON+"=1")
	}
	cmd.Env = append(cmd.Env, convergeChildWait+"=1")
	for _, k := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		cmd.Env = append(cmd.Env, convergeChildHome+k+"="+os.Getenv(k))
	}
	u := &runningUpdate{out: &lockedBuffer{}, errOut: &lockedBuffer{}, done: make(chan error, 1), cmd: cmd}
	cmd.Stdout, cmd.Stderr = u.out, u.errOut
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the other update: %v", err)
	}
	go func() {
		err := cmd.Wait()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			u.done <- err
			return
		}
		u.done <- nil
	}()
	return u
}

// wait waits for the run to end and returns what it printed, its exit code and
// the command's error. The child's own error is its exit status, which is the
// code; the run in this process has no exit status, so its code is the one the
// command's error carries.
func (u *runningUpdate) wait(t *testing.T) (string, string, int, error) {
	t.Helper()
	err := <-u.done
	code := ExitCode(err)
	if u.cmd != nil {
		code = u.cmd.ProcessState.ExitCode()
	}
	return u.out.String(), u.errOut.String(), code, err
}

// waitFor polls both of the run's streams until they hold want, and returns
// them. A waiting update says so on stderr once per interval, and the test has
// to see that line before it lets the other run go: a sleep and a hope instead
// would be a test that fails when the machine is busy.
func (u *runningUpdate) waitFor(t *testing.T, want string) (string, string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		out, errOut := u.out.String(), u.errOut.String()
		if strings.Contains(out, want) || strings.Contains(errOut, want) {
			return out, errOut
		}
		time.Sleep(2 * time.Millisecond)
	}
	out, errOut := u.out.String(), u.errOut.String()
	t.Fatalf("waited 60s for %q:\n%s%s", want, out, errOut)
	return "", ""
}

// blockTheFirstPlan rewrites the rig's terraform wrapper so that the first
// `plan` call stops until release is called, and returns the file that appears
// while it is stopped. The first plan and not every one: the update that must
// be refused reaches a plan too when nothing holds it back, and a wait it
// shared would stop the test instead of failing it.
//
// The wait is in the wrapper because the wrapper is this rig's own file, while
// FAKE_TERRAFORM_SCRIPT's steps are shared data a pause key would put in every
// other test's way. It is a real process waiting on a real file, which is the
// only way to hold one converge inside terraform while another one starts.
func blockTheFirstPlan(t *testing.T, r *initRig) (started string, release func()) {
	t.Helper()
	started = filepath.Join(r.dir, "plan-started")
	goFile := filepath.Join(r.dir, "plan-go")
	body := "#!/bin/sh\n" +
		"if [ \"$1\" = plan ] && [ ! -e '" + started + "' ]; then\n" +
		"  : > '" + started + "'\n" +
		"  while [ ! -e '" + goFile + "' ]; do sleep 0.01; done\n" +
		"fi\n" +
		"FAKE_TERRAFORM_LOG='" + r.log + "' FAKE_TERRAFORM_SCRIPT=\"$(cat '" + r.scriptPath + "')\" exec '" + fakeTerraform(t) + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(r.dir, "bin", "terraform"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return started, func() { _ = os.WriteFile(goFile, nil, 0o600) }
}

// waitForPath polls until the file appears. The converge that makes it runs in
// another goroutine, so a sleep and a hope is the only other way to wait for
// it — and this is a file the wrapper itself writes, so it is a signal and not
// a timing assumption.
func waitForPath(t *testing.T, path, what string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("waited 60s for %s (%s)", what, path)
}

// changedObjects is how many storage requests write or delete: a refused run
// may read — it loads the project config to know which project's workdir it is
// asking about — and it may not change anything.
func changedObjects(reqs []gcpfake.Request) int {
	n := 0
	for _, r := range reqs {
		if r.Method != "GET" {
			n++
		}
	}
	return n
}

// testLeaseWait is the wait the tests run with: the numbers a person reads are
// D3465's (a minute, five minutes, half an hour), and a test that waited for
// them would run for half an hour. The shape is the point — a lease renewed
// well inside the TTL never expires, one nobody renews does — so the intervals
// are shortened together and the TTL still leaves room for the holder's own
// renewal to be late.
var testLeaseWait = infra.UpdateLeaseWait{
	Poll:  10 * time.Millisecond,
	Renew: 50 * time.Millisecond,
	Line:  10 * time.Millisecond,
	TTL:   time.Second,
	Cap:   45 * time.Second,
}

// setLeaseWait is the wait this process's own runs use, restored when the test
// ends. Both processes of a pair have to run with it: the child is handed the
// same numbers through convergeChildWait, because a child waiting for a minute
// to say it is waiting, and expiring a lease five minutes after the holder
// renewed it, are both the test failing rather than the run.
func setLeaseWait(t *testing.T, w infra.UpdateLeaseWait) {
	t.Helper()
	old := updateLeaseWait
	updateLeaseWait = w
	t.Cleanup(func() { updateLeaseWait = old })
}

// leaseStore is the rig's own state bucket as the update lease is held in it.
func leaseStore(t *testing.T, r *initRig) *infra.UpdateLeaseStore {
	t.Helper()
	return infra.NewUpdateLeaseStore(retireClients(t, r).Storage, initStateBucket)
}

// leaseOf is the lease the bucket holds: the holder the object's body names,
// its generation, and whether there is one at all. It reads the object the way
// a run does, and the body as the wire shape it is.
func leaseOf(t *testing.T, r *initRig) (infra.UpdateLeaseHolder, int64, bool) {
	t.Helper()
	c := retireClients(t, r)
	obj := c.Storage.Objects.Get(initStateBucket, infra.UpdateLeaseObject).Context(t.Context())
	meta, err := obj.Do()
	var ae *googleapi.Error
	switch {
	case errors.As(err, &ae) && ae.Code == http.StatusNotFound:
		return infra.UpdateLeaseHolder{}, 0, false
	case err != nil:
		t.Fatalf("reading the update lease: %v", err)
	}
	resp, err := c.Storage.Objects.Get(initStateBucket, infra.UpdateLeaseObject).Download()
	if err != nil {
		t.Fatalf("reading the update lease's body: %v", err)
	}
	defer resp.Body.Close()
	var doc struct {
		Holder infra.UpdateLeaseHolder `json:"holder"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decoding the update lease: %v", err)
	}
	return doc.Holder, meta.Generation, true
}

// otherMachine takes the project's lease as another machine would: a live
// lease, renewed by the store itself, which the caller releases when it wants
// the update it is holding off to go on.
func otherMachine(t *testing.T, r *initRig, holder infra.UpdateLeaseHolder) *infra.UpdateLease {
	t.Helper()
	lease, err := infra.AcquireUpdateLease(t.Context(), leaseStore(t, r), initProject, holder, updateLeaseWait, nil)
	if err != nil {
		t.Fatalf("taking the lease as another machine: %v", err)
	}
	if lease == nil {
		t.Fatal("no lease: this rig has a state bucket, so one is taken")
	}
	t.Cleanup(func() { _ = lease.Release(context.Background()) })
	return lease
}

// TestSecondUpdateWaitsThenSkips is the acceptance end to end: the first update
// is inside terraform plan in the workdir it prepared, the second one starts on
// the same installation, and instead of the refusal that used to stop it — the
// lock was taken exclusively and a second run was told to come back — it WAITS
// for the first one, says so once per interval (D3436), and then, when the
// first has finished and every root's inputs are still the ones it applied,
// finds nothing to do: no plan, no apply, and no bucket write but its own lease
// (NU2, NU3).
//
// The second update is what waits, so it is the one that is watched: its
// liveness lines have to be seen before the first one is let go, and the run
// that waits is this process's own because the wait the test shortens is this
// process's (setLeaseWait) — a child would wait by D3465's minutes, and the
// test would be the one that timed out.
func TestSecondUpdateWaitsThenSkips(t *testing.T) {
	r := updateRig(t)
	// An installation that has applied: the state object a fingerprint names
	// the generation of, without which no run can record that a root converged
	// and the second update would plan what the first already had.
	r.installationState(t)
	// The owner's own terminal, which is what confirms the first converge's
	// steps now that the flag which stood in for it is gone (T11).
	fakeTerminal(t)
	setLeaseWait(t, testLeaseWait)
	started, release := blockTheFirstPlan(t, r)

	first := startUpdate(false)
	waitForPath(t, started, "the first update to be inside terraform plan")

	// The lease is the first update's, and the pid it names is this process's:
	// the holder really is the run that is in terraform right now.
	holder, _, there := leaseOf(t, r)
	if !there {
		t.Fatal("the first update holds no lease: the door takes one before it prepares anything")
	}
	if holder.PID != os.Getpid() {
		t.Errorf("the lease names pid %d, want this process (%d)", holder.PID, os.Getpid())
	}

	second := startUpdate(false)
	// What a waiting update says: the holder, the machine it is on, and how
	// long this run has waited. It says it on stderr, which is where a run's own
	// lines go (stdout is the --json object).
	_, waitedOut := second.waitFor(t, "still waiting for another fugaro update")
	want := fmt.Sprintf("another fugaro update on %s (pid %d)", hostName(), os.Getpid())
	if !strings.Contains(waitedOut, want) {
		t.Errorf("the waiting run does not name the holder as %q:\n%s", want, waitedOut)
	}
	release()
	firstOut, firstErr, code, err := first.wait(t)
	if err != nil {
		t.Fatalf("the first update failed: %v\n%s%s", err, firstOut, firstErr)
	}
	if code != 0 {
		t.Fatalf("the first update exited %d:\n%s%s", code, firstOut, firstErr)
	}
	// The plan file the fake writes for -out=, which is how a run whose plan
	// succeeded tells the two apart from one whose workdir moved: the same file
	// the failure of 2026-11-09 could not be written into.
	plan, err := os.ReadFile(filepath.Join(r.root(), infra.PlanFile))
	if err != nil || string(plan) != planMarker {
		t.Errorf("the first run's plan file is %q, %v, want %q", plan, err, planMarker)
	}
	r.tfvars(t)

	// Every Terraform call the first update made is made: what the second one
	// runs from here is its own. Its workdir is untouched too — the plan file
	// is the one the first run's plan wrote.
	mine := len(r.calls(t))
	wrote := len(r.gcs.Requests())
	out, errOut, code, waitErr := second.wait(t)
	if waitErr != nil {
		t.Fatalf("waiting for the second update: %v", waitErr)
	}
	if code != 0 {
		t.Fatalf("the second update exited %d:\n%s%s", code, out, errOut)
	}
	// It ran no Terraform command of its own but `version`: the skip reads the
	// record the first run left and plans nothing, and the version is what the
	// record's own hash covers, so it is read before the record is (NU2).
	for _, call := range r.calls(t)[mine:] {
		if call[0] != "version" {
			t.Errorf("the second update ran terraform %q; want none of the root's own commands", call)
		}
	}
	// The only thing it wrote is its own lease (UP1b's constraint, NU3): a
	// repeat update makes no mutating Cloud Run call and writes no bucket or
	// RTDB object other than that one.
	// The object's own name is in the multipart body, not the URL: every write
	// of the media endpoint looks alike from the path alone.
	for _, rq := range r.gcs.Requests()[wrote:] {
		if rq.Method == "GET" || strings.Contains(rq.Path, infra.UpdateLeaseObject) || bytes.Contains(rq.Body, []byte(infra.UpdateLeaseObject)) {
			continue
		}
		t.Errorf("the second update wrote %s %s", rq.Method, rq.Path)
	}
	// And it says so in the installation's own line: "unchanged", which is a
	// stage that read the record, not a plan that found nothing to change.
	if !strings.Contains(out, "unchanged") {
		t.Errorf("the second update does not report an unchanged root:\n%s%s", out, errOut)
	}
	// And the lease came back with it: the installation is nobody's again.
	if _, _, there := leaseOf(t, r); there {
		t.Error("the second update left the update lease behind")
	}
}

// TestTheWorkdirLockIsOnlyTheConverges: the lock is the converge's own. `run`,
// `doctor` and `runs ls` read an installation and start work in it, and none of
// them rebuilds a workdir, so none of them takes the lock — and a converge in
// flight on this machine is no reason for any of them to stop. The `run` arm is
// the one that matters most: a run in flight is a cloud execution, which is a
// different thing from this lock, and the refusal's sentence sends the reader
// away from confusing the two.
func TestTheWorkdirLockIsOnlyTheConverges(t *testing.T) {
	newCloudFixture(t)
	baseBranchCheckout(t, "acme/app", baseBranchYAML("git: { provider: github, base_branch: develop }\n"), "")
	// doctor answers what it finds on the machine, so its own answer before the
	// lock is taken is what the answer after it is compared with.
	dir := t.TempDir()
	_, _, withoutLock := execute(t, "doctor", "--json", "--dir", dir)

	lock, err := infra.LockWorkdirs(os.Getenv, initProject, "fugaro update")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	if out, errOut, err := execute(t, "run", "--run-id", "20261109-100000-abcd", "A task"); err != nil {
		t.Fatalf("fugaro run was refused by a converge's lock: %v\n%s%s", err, out, errOut)
	}
	if out, _, err := execute(t, "runs", "ls", "--since", "0", "--json"); err != nil {
		t.Fatalf("fugaro runs ls was refused by a converge's lock: %v\n%s", err, out)
	}
	out, errOut, err := execute(t, "doctor", "--json", "--dir", dir)
	if got := ExitCode(err); got != ExitCode(withoutLock) {
		t.Errorf("fugaro doctor exited %d with a converge's lock held, %d without it", got, ExitCode(withoutLock))
	}
	if text := out + errOut; strings.Contains(text, "another fugaro update is running") {
		t.Errorf("fugaro doctor read the lock file:\n%s", text)
	}
}

// TestTheAccountsConvergeTakesTheWorkdirLock: `fugaro accounts add` and
// `accounts rm` converge in-process through the same Installation and
// Repository stages `fugaro update` runs, so they rebuild the same two workdirs
// — the installation's, and the running checkout's, both through
// PrepareWorkdir — and they are refused by the same lock. A door that prepared
// them outside it would leave the failure the lock exists for reachable
// through it, which is the whole of what this pins: the refusal, the exit
// code, and that the refused run reached terraform nowhere. The run holding the
// lock here is an update, so the sentence names that one — what the refused
// command is called is the door's own business, and a second accounts add would
// read its own name there.
func TestTheAccountsConvergeTakesTheWorkdirLock(t *testing.T) {
	r := newAddRig(t)
	// The owner's own terminal: a managed project's `accounts add` is the
	// owner's step, and a caller the gate does not admit is refused before the
	// converge — and so before the lock — is ever reached.
	ownerAtTheTerminal(t)
	lock, err := infra.LockWorkdirs(os.Getenv, initProject, "fugaro update")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	before := len(r.calls(t))
	out, errOut, err := executeStdin(t, addToken()+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a")
	if err == nil {
		t.Fatalf("the accounts converge ran while a converge held the workdirs:\n%s%s", out, errOut)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("the accounts converge exited %d, want %d: %v", got, ExitUserError, err)
	}
	refusal := fmt.Sprintf("another fugaro update is running on this machine for project %s (pid %d), wait for it to finish, then rerun", initProject, os.Getpid())
	if got := err.Error(); got != refusal {
		t.Errorf("the refusal is\n  %s\nwant\n  %s", got, refusal)
	}
	if got := len(r.calls(t)); got != before {
		t.Errorf("the refused accounts converge ran terraform: %q", r.calls(t)[before:])
	}
}

// TestTheRepoDoorTakesTheWorkdirLock: `fugaro update --repo` and `setup --repo`
// are the other door that prepares a workdir of its own — the checkout's, under
// <project>/repos/<slug>, which is the directory the project's other workdirs
// live in — so they take the same lock, and a converge in flight on this machine
// refuses them. Without the lock the repository door rebuilds that workdir under
// a run that is planning in it, which is the failure the lock exists for.
func TestTheRepoDoorTakesTheWorkdirLock(t *testing.T) {
	isolateProjects(t, t.TempDir())
	path := writeProject(t, "aurora", "proj-1234")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, "base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	root := gitCheckout(t, filepath.Join(t.TempDir(), "app"), checkoutYAML("github", "api-key", "aurora", ""))
	testutil.Git(t, root, "remote", "add", "origin", "https://github.com/acme/webapp.git")
	t.Chdir(t.TempDir())

	lock, err := infra.LockWorkdirs(os.Getenv, initProject, "fugaro update")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()

	out, errOut, err := execute(t, "setup", "--repo", "--print-vars", "--project", "aurora", "--github-app-id", "42", root)
	if err == nil {
		t.Fatalf("the repository door ran while a converge held the workdirs:\n%s%s", out, errOut)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("the repository door exited %d, want %d: %v", got, ExitUserError, err)
	}
	refusal := fmt.Sprintf("another fugaro update is running on this machine for project %s (pid %d), wait for it to finish, then rerun", initProject, os.Getpid())
	if got := err.Error(); got != refusal {
		t.Errorf("the refusal is\n  %s\nwant\n  %s", got, refusal)
	}
}

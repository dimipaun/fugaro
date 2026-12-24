package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	jobfence "github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// egressTestRun is a run with one published policy read already in hand, so a
// test can ask what the entry's egress list is without a database.
func egressTestRun(t *testing.T, entry string, allow []string, env []string, job jobTriple) *run {
	t.Helper()
	p := &projectpolicy.Policy{}
	if len(allow) > 0 {
		p.ImageEgress = projectpolicy.ImageEgress{entry: allow}
	}
	return &run{
		d: Deps{
			StateDir: socketDir(t),
			Log:      slog.New(slog.DiscardHandler),
			Env:      env,
		},
		job:        job,
		projPolicy: policyRead{done: true, found: true, policy: p},
	}
}

func argvHasPair(argv []string, flag, val string) bool {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag && argv[i+1] == val {
			return true
		}
	}
	return false
}

// TestEgressEntryFromTheProfileJob: on a profile job the entry is the job's
// own, and an image ENV FUGARO_IMAGE_NAME naming another entry changes
// nothing (R7). The list the job's entry declares is the one the run reaches.
func TestEgressEntryFromTheProfileJob(t *testing.T) {
	r := egressTestRun(t, "api", []string{"nexus.test"},
		[]string{ImageNameEnv + "=other"}, jobTriple{Profile: "standard", Entry: "api"})
	// The node also names the entry the environment points at, so a run that
	// read the environment would answer with that one instead.
	r.projPolicy.policy.ImageEgress["other"] = []string{"evil.test"}

	got := r.egressAllow(context.Background())
	if !slices.Equal(got, []string{"nexus.test"}) {
		t.Fatalf("egressAllow = %v, want the job's own entry's list", got)
	}
}

// TestEgressEntryFromTheWorkflowStamp: a per-repository workflow job has no
// job triple entry, so the entry is the FUGARO_IMAGE_NAME the deploy wrote.
func TestEgressEntryFromTheWorkflowStamp(t *testing.T) {
	r := egressTestRun(t, "api", []string{"nexus.test"},
		[]string{ImageNameEnv + "=api"}, jobTriple{})

	if _, project := r.projectJob(); project {
		t.Fatal("the fixture is not a per-repository job")
	}
	got := r.egressAllow(context.Background())
	if !slices.Equal(got, []string{"nexus.test"}) {
		t.Fatalf("egressAllow = %v, want the stamped entry's list", got)
	}
}

// TestEgressEntryFromTheLegacyStamp: a job image the nightly rebuild has not
// reached yet runs the old runner and carries only the legacy
// FUGARO_IMAGE_ENTRY, which this read takes first (D4067), so its egress
// list is not lost in the release that renamed the name.
func TestEgressEntryFromTheLegacyStamp(t *testing.T) {
	r := egressTestRun(t, "api", []string{"nexus.test"},
		[]string{LegacyImageEntryEnv + "=api"}, jobTriple{})

	got := r.egressAllow(context.Background())
	if !slices.Equal(got, []string{"nexus.test"}) {
		t.Fatalf("egressAllow = %v, want the legacy stamp's list", got)
	}
}

// TestEgressEntryTheImageCannotForgeTheStamp: the deploy's legacy stamp is the
// entry even when the image's own ENV sets the new name, so a repository
// Dockerfile cannot name the entry whose egress list its fenced commands reach
// (D4067; SECURITY.md's residual stays "a job not applied since D1371").
func TestEgressEntryTheImageCannotForgeTheStamp(t *testing.T) {
	r := egressTestRun(t, "api", []string{"nexus.test"},
		[]string{LegacyImageEntryEnv + "=api", ImageNameEnv + "=evil"}, jobTriple{})
	r.projPolicy.policy.ImageEgress["evil"] = []string{"evil.test"}

	got := r.egressAllow(context.Background())
	if !slices.Equal(got, []string{"nexus.test"}) {
		t.Fatalf("egressAllow = %v, want the deploy's legacy stamp's list, not the image's own ENV", got)
	}
}

// TestEgressNoneOnAPerAccountJob: a per-account job carries a profile and no
// entry, so even an image ENV stamp with a profile gives no egress (R7).
func TestEgressNoneOnAPerAccountJob(t *testing.T) {
	r := egressTestRun(t, "api", []string{"nexus.test"},
		[]string{ImageNameEnv + "=api"},
		jobTriple{Profile: "standard"})

	if got := r.egressAllow(context.Background()); got != nil {
		t.Fatalf("egressAllow = %v, want none on a per-account job", got)
	}
}

// TestChildFenceCarriesEgress: the fence every repository-controlled process
// runs under is told the list and the socket, so a fenced command resolves the
// allowed hosts to the fence's relay (E5, E6).
func TestChildFenceCarriesEgress(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := egressTestRun(t, "api", []string{"nexus.test", "repo.test:8443"},
		[]string{ServicesEnv + "=postgres"}, jobTriple{Profile: "standard", Entry: "api"})
	if err := r.startEgressListener(context.Background()); err != nil {
		t.Fatalf("startEgressListener: %v", err)
	}
	t.Cleanup(r.closeEgress)

	argv := r.childFence()
	for _, want := range []string{"nexus.test", "repo.test:8443"} {
		if !argvHasPair(argv, "--egress", want) {
			t.Errorf("childFence() = %v, want --egress %s", argv, want)
		}
	}
	if !argvHasPair(argv, "--egress-socket", r.egressSock) {
		t.Errorf("childFence() = %v, want --egress-socket %s", argv, r.egressSock)
	}
}

// TestMiseFenceCarriesNoEgress: mise install keeps the run's own network, so
// it is handed neither the list nor the socket — the pair is refused with
// KeepNetwork by the entry, and the runner does not build it.
func TestMiseFenceCarriesNoEgress(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := egressTestRun(t, "api", []string{"nexus.test"},
		nil, jobTriple{Profile: "standard", Entry: "api"})
	if err := r.startEgressListener(context.Background()); err != nil {
		t.Fatalf("startEgressListener: %v", err)
	}
	t.Cleanup(r.closeEgress)

	argv := r.miseFence()
	if slices.Contains(argv, "--egress") || slices.Contains(argv, "--egress-socket") {
		t.Fatalf("miseFence() = %v, want no egress: mise keeps the run's network", argv)
	}
}

// TestEgressListenerOnlyWithAList: an isolated run with a non-empty list
// listens on egress.sock under the state directory; a run whose entry declares
// none starts nothing.
func TestEgressListenerOnlyWithAList(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()

	t.Run("with a list", func(t *testing.T) {
		r := egressTestRun(t, "api", []string{"nexus.test"},
			nil, jobTriple{Profile: "standard", Entry: "api"})
		if err := r.startEgressListener(context.Background()); err != nil {
			t.Fatalf("startEgressListener: %v", err)
		}
		t.Cleanup(r.closeEgress)
		if r.egress == nil {
			t.Fatal("no listener was started for a run with a non-empty list")
		}
		want := filepath.Join(r.d.StateDir, egressSocketName)
		if r.egressSock != want {
			t.Errorf("egress socket = %q, want %q", r.egressSock, want)
		}
		if _, err := os.Stat(want); err != nil {
			t.Errorf("the egress socket is not on disk: %v", err)
		}
	})

	t.Run("without a list", func(t *testing.T) {
		r := egressTestRun(t, "api", nil, nil, jobTriple{Profile: "standard", Entry: "api"})
		if err := r.startEgressListener(context.Background()); err != nil {
			t.Fatalf("startEgressListener: %v", err)
		}
		if r.egress != nil {
			t.Error("a listener was started for a run with no list")
		}
		if r.egressSock != "" {
			t.Errorf("egress socket = %q, want none", r.egressSock)
		}
	})
}

// TestLocalRunIgnoresEgress: a local run has no fence, so it starts no
// listener even when the entry declares a list (A4).
func TestLocalRunIgnoresEgress(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := egressTestRun(t, "api", []string{"nexus.test"},
		nil, jobTriple{Profile: "standard", Entry: "api"})
	r.d.Local = true

	if err := r.startEgressListener(context.Background()); err != nil {
		t.Fatalf("startEgressListener: %v", err)
	}
	if r.egress != nil {
		t.Error("a local run started an egress listener")
	}
	if got := r.childFence(); got != nil {
		t.Errorf("a local run's childFence = %v, want none", got)
	}
}

// --- end to end, Linux only -------------------------------------------------

const (
	egressEntryArgvEnv  = "FUGARO_TEST_EGRESS_ENTRY_ARGV"
	egressClientNameEnv = "FUGARO_TEST_EGRESS_CLIENT_TARGET"
	egressClientSockEnv = "FUGARO_TEST_EGRESS_CLIENT_SOCKET"
)

// TestEgressFenceEntry is the fence entry as a child process: it runs the argv
// the runner's childFence built, so the options a fenced command is handed are
// the runner's own.
func TestEgressFenceEntry(t *testing.T) {
	raw := os.Getenv(egressEntryArgvEnv)
	if raw == "" {
		t.Skip("started only as a child of the egress wiring tests")
	}
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil {
		t.Fatal(err)
	}
	os.Exit(jobfence.Entry(argv))
}

// TestEgressFenceClient is the fenced command: it reaches an allowed name
// through the fence's relay, or writes a target straight to the runner's
// socket, which the runner must refuse.
func TestEgressFenceClient(t *testing.T) {
	target := os.Getenv(egressClientNameEnv)
	if target == "" {
		t.Skip("started only as a child of the egress wiring tests")
	}
	if sock := os.Getenv(egressClientSockEnv); sock != "" {
		c, err := net.DialTimeout("unix", sock, 5*time.Second)
		if err != nil {
			t.Fatalf("dial egress socket: %v", err)
		}
		defer c.Close()
		if _, err := c.Write([]byte(target + "\n")); err != nil {
			t.Fatalf("write target: %v", err)
		}
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var b [1]byte
		if n, err := c.Read(b[:]); err == nil {
			t.Fatalf("an unlisted target was served %d bytes", n)
		}
		return
	}
	if strings.HasPrefix(target, "http://") {
		proxiedClient(t, target)
		return
	}
	c, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", target, err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 4)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatalf("read answer: %v", err)
	}
	if string(got) != "pong" {
		t.Fatalf("answer = %q, want pong", got)
	}
}

// proxiedClient is the fenced provisioning command: no route of its own, a
// public address through the proxy, never a private one.
func proxiedClient(t *testing.T, target string) {
	if c, err := net.DialTimeout("tcp", "192.0.2.5:80", time.Second); err == nil {
		c.Close()
		t.Fatal("the fence has a route of its own")
	}
	for url, want := range map[string]int{target: http.StatusOK, "http://192.168.1.10/": http.StatusBadGateway} {
		res, err := http.Get(url)
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", url, res.StatusCode, want)
		}
	}
}

// runFencedChild starts a fence from the runner's own argv (childFence) and
// runs the client inside it, answering the exit status and stderr.
func runFencedChild(t *testing.T, fenceArgv []string, target, sock string) (int, string) {
	t.Helper()
	var ns, entryArgs []string
	for i, a := range fenceArgv {
		if a == jobfence.EntryArg {
			ns = fenceArgv[:i-1] // the namespaces, without the entry binary
			entryArgs = fenceArgv[i+1:]
			break
		}
	}
	if ns == nil {
		t.Fatalf("childFence() = %v, with no entry to split at", fenceArgv)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	full := append(slices.Clone(entryArgs), exe, "-test.run=^TestEgressFenceClient$")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append(slices.Clone(ns), exe, "-test.run=^TestEgressFenceEntry$")
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = append(os.Environ(),
		egressEntryArgvEnv+"="+mustJSONArgv(t, full),
		egressClientNameEnv+"="+target,
		egressClientSockEnv+"="+sock,
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running the fenced command: %v", err)
		}
	}
	return cmd.ProcessState.ExitCode(), stderr.String()
}

func mustJSONArgv(t *testing.T, argv []string) string {
	t.Helper()
	data, err := json.Marshal(argv)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func skipWithoutRunnerFence(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := jobfence.Probe(ctx); err != nil {
		t.Skipf("this kernel cannot give the fence: %v", err)
	}
}

// TestFencedCommandReachesAllowedHost: a fenced command connects to an allowed
// name and reaches a test server, through the fence's relay and the runner's
// listener.
func TestFencedCommandReachesAllowedHost(t *testing.T) {
	skipWithoutRunnerFence(t)
	IsolationOff = false
	defer func() { IsolationOff = true }()

	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		for {
			c, err := srv.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 4)
				_, _ = io.ReadFull(c, buf)
				_, _ = c.Write([]byte("pong"))
			}()
		}
	}()

	r := egressTestRun(t, "api", []string{"registry.test"},
		nil, jobTriple{Profile: "standard", Entry: "api"})
	// The listener is built and its seams set before it serves, the way E4's
	// own tests do: the accept goroutine reads them, so a write after serve
	// would race it. The run's own fields name the socket and list, so
	// childFence builds the argv a real run would.
	r.egressList = []string{"registry.test"}
	r.egressSock = filepath.Join(r.d.StateDir, egressSocketName)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e, err := newEgress(ctx, r.egressSock, r.egressList)
	if err != nil {
		t.Fatalf("newEgress: %v", err)
	}
	// The allowed name resolves to a routable address, and the checked address
	// is dialled to the test server.
	e.resolve = fixedResolver("192.0.2.5")
	e.dial = func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("tcp", srv.Addr().String())
	}
	e.setLog(slog.New(slog.DiscardHandler))
	e.serve()
	r.egress = e
	t.Cleanup(r.closeEgress)

	code, stderr := runFencedChild(t, r.childFence(), "registry.test:443", "")
	if code != 0 {
		t.Fatalf("the fenced command exited %d, want 0: %s", code, stderr)
	}
}

// TestFencedUnlistedTargetRefused: a fenced process writing a target straight
// to the socket gets only the list, so a name that is not on it is refused and
// the runner logs the refusal (F9).
func TestFencedUnlistedTargetRefused(t *testing.T) {
	skipWithoutRunnerFence(t)
	IsolationOff = false
	defer func() { IsolationOff = true }()

	cap := &captureLog{}
	r := egressTestRun(t, "api", []string{"registry.test"},
		nil, jobTriple{Profile: "standard", Entry: "api"})
	r.d.Log = slog.New(cap)
	if err := r.startEgressListener(context.Background()); err != nil {
		t.Fatalf("startEgressListener: %v", err)
	}
	t.Cleanup(r.closeEgress)

	code, stderr := runFencedChild(t, r.childFence(), "evil.test:443", r.egressSock)
	if code != 0 {
		t.Fatalf("the fenced command exited %d, want 0: %s", code, stderr)
	}
	var found bool
	for _, m := range cap.messages() {
		if strings.Contains(m, "evil.test") && strings.Contains(m, "not in the egress list") {
			found = true
		}
	}
	if !found {
		t.Errorf("the runner did not log the refusal: %v", cap.messages())
	}
}

// TestEgressDockerLocalWiring: the run's environment turns the local refusals
// on, and a host that cannot be resolved stops the run rather than open it.
func TestEgressDockerLocalWiring(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	old := egressHostResolve
	defer func() { egressHostResolve = old }()
	env := []string{backend.LocalExecutionEnv + "=x"}

	egressHostResolve = fixedResolver("192.168.65.254")
	r := egressTestRun(t, "api", []string{"nexus.test"}, env, jobTriple{Profile: "standard", Entry: "api"})
	if err := r.startEgressListener(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.closeEgress)
	if !r.egress.localRefused(net.ParseIP("192.168.1.10")) {
		t.Error("a docker-local run does not refuse the LAN")
	}

	egressHostResolve = func(context.Context, string) ([]net.IP, error) { return nil, errors.New("no such host") }
	r = egressTestRun(t, "api", []string{"nexus.test"}, env, jobTriple{Profile: "standard", Entry: "api"})
	if err := r.startEgressListener(context.Background()); err == nil || r.egress != nil {
		t.Errorf("startEgressListener = %v with no host address, want a refusal", err)
	}
}

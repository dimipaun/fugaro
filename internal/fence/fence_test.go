package fence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/toolpath"
)

// TestArgvIsTheMechanism pins the argv every spawn site builds from. It is the
// whole of RS5's enforcement and the one thing a reader of a run's process
// list can check: the namespaces, this binary as the entry, and the entry's
// own arguments before the child's.
func TestArgvIsTheMechanism(t *testing.T) {
	argv := Argv(Options{Services: "postgres redis"})
	flags := []string{"unshare", "-Urnpf", "--mount-proc"}
	if len(argv) < len(flags)+3 || !slices.Equal(argv[:len(flags)], flags) {
		t.Fatalf("Argv = %v, want it to start %v", argv, flags)
	}
	if argv[len(flags)+1] != EntryArg {
		t.Errorf("Argv = %v, want %s at position %d", argv, EntryArg, len(flags)+1)
	}
	want := append(slices.Clone(flags), argv[len(flags)], EntryArg, "--services", "postgres redis", "--")
	if !slices.Equal(argv, want) {
		t.Errorf("Argv = %v, want %v", argv, want)
	}
	if got := Argv(Options{}); slices.Contains(got, "--services") {
		t.Errorf("Argv with no services = %v, want the option left out rather than empty", got)
	}
	// The keep-network fence is the same argv with the network namespace left
	// out: -Urpf rather than -Urnpf, and the entry told so. It is what
	// provisioning's mise runs under, because a fence's own network namespace
	// reaches no resolver at all (see the namespace test below).
	keepFlags := []string{"unshare", "-Urpf", "--mount-proc"}
	keep := Argv(Options{KeepNetwork: true})
	if len(keep) < len(keepFlags)+2 || !slices.Equal(keep[:len(keepFlags)], keepFlags) {
		t.Fatalf("Argv(KeepNetwork) = %v, want it to start %v: the caller's network is the one thing this fence keeps", keep, keepFlags)
	}
	if keep[len(keepFlags)+1] != EntryArg {
		t.Errorf("Argv(KeepNetwork) = %v, want %s after the namespaces", keep, EntryArg)
	}
	if !slices.Equal(keep[len(keepFlags)+2:], []string{optionKeepNetwork, "--"}) {
		t.Errorf("Argv(KeepNetwork) = %v, want %s before the child", keep, optionKeepNetwork)
	}
	// Both given: the entry refuses the pair by name (parseEntry), so a call
	// site that combines them fails loudly rather than leaving its services
	// half-started in a namespace the runner's are already listening in.
	if got := Argv(Options{KeepNetwork: true, Services: "postgres"}); !slices.Contains(got, "--services") {
		t.Errorf("Argv with both options = %v, want the pair passed through to the entry's refusal", got)
	}
	for _, args := range [][]string{{}, {"run"}, {"--services"}, {EntryArg}} {
		if IsEntry(args) != (len(args) > 0 && args[0] == EntryArg) {
			t.Errorf("IsEntry(%v) said %v", args, !IsEntry(args))
		}
	}
}

// TestParseEntry splits the entry's own arguments from the child's command:
// the child's own flags are its own, so the entry stops reading at -- and
// hands over everything after it.
func TestParseEntry(t *testing.T) {
	for _, tc := range []struct {
		argv         []string
		services     string
		keepNetwork  bool
		egress       []string
		egressSocket string
		child        []string
		err          string
	}{
		{argv: []string{"--", "claude", "-p", "hi"}, child: []string{"claude", "-p", "hi"}},
		{argv: []string{"--services", "postgres", "--", "sh", "-c", "x"}, services: "postgres", child: []string{"sh", "-c", "x"}},
		{argv: []string{"--services", "a b", "--", "mise", "install"}, services: "a b", child: []string{"mise", "install"}},
		{argv: []string{optionKeepNetwork, "--", "mise", "install"}, keepNetwork: true, child: []string{"mise", "install"}},
		{argv: []string{"--egress", "nexus.example.com", "--egress", "repo.example.com:8443", "--egress-socket", "/run/egress.sock", "--", "sh"}, egress: []string{"nexus.example.com", "repo.example.com:8443"}, egressSocket: "/run/egress.sock", child: []string{"sh"}},
		// The pair is refused rather than resolved: a second set of the
		// image's services started in the caller's own network namespace
		// collides with the runner's, which is listening there already.
		{argv: []string{"--services", "postgres", optionKeepNetwork, "--", "sh"}, err: "cannot be given together"},
		// Egress with the network kept is the same: the caller's network
		// already reaches the hosts, and a relay in it would listen on the
		// caller's own loopback.
		{argv: []string{"--egress", "nexus.example.com", "--egress-socket", "/s", optionKeepNetwork, "--", "sh"}, err: "cannot be given together"},
		{argv: []string{"--egress", "nexus.example.com", "--", "sh"}, err: "needs --egress-socket"},
		{argv: nil, err: "no command"},
		{argv: []string{"--"}, err: "no command"},
		{argv: []string{"--services"}, err: "needs a value"},
		{argv: []string{"--egress"}, err: "needs a value"},
		{argv: []string{"--wat", "--", "sh"}, err: "unknown argument"},
	} {
		o, err := parseEntry(tc.argv)
		switch {
		case tc.err == "":
			if err != nil {
				t.Errorf("parseEntry(%v) err = %v", tc.argv, err)
				continue
			}
			if o.services != tc.services || o.keepNetwork != tc.keepNetwork || !slices.Equal(o.egress, tc.egress) || o.egressSocket != tc.egressSocket || !slices.Equal(o.child, tc.child) {
				t.Errorf("parseEntry(%v) = %+v; want services %q, keepNetwork %v, egress %v, socket %q, child %v", tc.argv, o, tc.services, tc.keepNetwork, tc.egress, tc.egressSocket, tc.child)
			}
		case err == nil || !strings.Contains(err.Error(), tc.err):
			t.Errorf("parseEntry(%v) err = %v, want it to name %q", tc.argv, err, tc.err)
		}
	}
}

// entryArgvEnv carries the entry's own argv to the child TestEntryHelper is
// (a process, because Entry sets the fence's variables on the process it runs
// in and starts the image's services there).
const entryArgvEnv = "FUGARO_TEST_FENCE_ENTRY_ARGV"

// servicesLogEnv is the file the fake fugaro-services the entry tests put on
// PATH appends what it saw to: the list it was handed and the state directory
// it would keep its data in.
const servicesLogEnv = "FUGARO_TEST_SERVICES_LOG"

// TestEntryHelper is the fence entry as a child process (see entryArgvEnv).
func TestEntryHelper(t *testing.T) {
	raw := os.Getenv(entryArgvEnv)
	if raw == "" {
		t.Skip("started only as a child of the fence entry's tests")
	}
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil {
		t.Fatal(err)
	}
	os.Exit(Entry(argv))
}

// TestEntryRunsItsChildAndStartsTheEntrysServices: the entry is what a fence's
// first process is, so what it does between the namespaces and the child is
// this package's own business — it brings the namespace's loopback up, starts
// the services the entry declares in a state directory of that fence's own,
// runs the child, and exits with the child's status (a fence the runner starts
// through procgroup is a process whose exit code the caller reads).
func TestEntryRunsItsChildAndStartsTheEntrysServices(t *testing.T) {
	skipWithoutFence(t)
	log := filepath.Join(t.TempDir(), "services.log")
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "fugaro-services"), `
echo "$1 $FUGARO_SERVICES [$FUGARO_SERVICES_DIR]" >> "$`+servicesLogEnv+`"
exit 0
`)
	argv := []string{"--services", "postgres redis", "--", "sh", "-c", "exit 7"}
	if code := runEntry(t, argv, bin+":"+os.Getenv("PATH"), log); code != 7 {
		t.Errorf("the entry exited %d, want the child's own 7", code)
	}
	seen := readLog(t, log)
	if !strings.Contains(seen, "start postgres redis [") {
		t.Errorf("the services script was handed %q, want the entry's own list", seen)
	}
	dir := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(seen), "start postgres redis ["), "]")
	if dir == "" || !strings.HasPrefix(filepath.Base(dir), "fugaro-fence-") {
		t.Errorf("the services' state directory is %q, want a directory of this fence's own: the runner's services live in the runner's namespace", dir)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the fence's state directory %q survived the child, want it removed with the fence", dir)
	}
	// No services declared: nothing is started. An entry whose image declares
	// none must not fall back on the script's own default of all three.
	empty := filepath.Join(t.TempDir(), "empty.log")
	if code := runEntry(t, []string{"--", "sh", "-c", "exit 0"}, bin+":"+os.Getenv("PATH"), empty); code != 0 {
		t.Errorf("the entry exited %d, want 0", code)
	}
	if _, err := os.Stat(empty); err == nil {
		t.Errorf("the services script ran for an entry that declares no services: %s", readLog(t, empty))
	}
}

// loopbackProbeEnv marks the child of TestTheFencesLoopbackIsItsOwn: a process
// that binds a listener on 127.0.0.1 and connects to it, which succeeds only
// with the loopback up.
const loopbackProbeEnv = "FUGARO_TEST_FENCE_LOOPBACK_PROBE"

// TestLoopbackProbe is that child.
func TestLoopbackProbe(t *testing.T) {
	if os.Getenv(loopbackProbeEnv) == "" {
		t.Skip("started only as a child of the fence's loopback tests")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("binding the fence's own loopback: %v", err)
	}
	defer ln.Close()
	c, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatalf("the fence's own loopback is down, so nothing a fenced process binds can be reached: %v", err)
	}
	c.Close()
}

// TestTheFencesLoopbackIsItsOwn: the entry brings up the loopback of the
// namespace it was given, and it is that namespace's own — a fresh network
// namespace has one and it is down, so a fenced process that starts a service
// on 127.0.0.1 would have nothing listening unless the entry raised it. The
// control is the same probe under the namespaces alone: it fails, which is
// what says the probe measures the loopback rather than something else.
func TestTheFencesLoopbackIsItsOwn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := Probe(ctx); err != nil {
		t.Skipf("this kernel refuses the fence, and the run is refused with it: %v", err)
	}
	// The probe itself, under the namespaces alone: it fails, because the
	// namespace's loopback is down until something raises it.
	if code := runEntry(t, nil, os.Getenv("PATH"), filepath.Join(t.TempDir(), "none")); code == 0 {
		t.Errorf("a process under the namespaces alone reached 127.0.0.1: the namespace's loopback is down until the entry raises it")
	} else {
		t.Logf("under the namespaces alone the probe exited %d, as it must", code)
	}
	// And through the entry, which is what a fence really is: the same probe
	// reaches its own listener.
	child := []string{"--", os.Args[0], "-test.run=^TestLoopbackProbe$"}
	if code := runEntry(t, child, os.Getenv("PATH"), filepath.Join(t.TempDir(), "none")); code != 0 {
		t.Errorf("under the fence's own entry the loopback probe exited %d, want 0: the entry has to bring the namespace's loopback up", code)
	} else {
		t.Logf("through the entry the probe exited %d, as it must", code)
	}
}

// TestProbeNamesTheCause: the runner refuses a run whose kernel will not give
// it a fence, and the refusal has to name the cause (RS0's own caveat: a
// kernel's userns setting is what decides it). The kernel here is the fake
// unshare on PATH, which is the only thing Probe runs.
func TestProbeNamesTheCause(t *testing.T) {
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "unshare"), `echo "unshare: unshare failed: Operation not permitted" >&2
exit 1
`)
	t.Setenv("PATH", bin)
	err := Probe(context.Background())
	if err == nil {
		t.Fatal("Probe accepted a kernel that refuses the fence")
	}
	for _, want := range []string{"unprivileged user namespace", "Operation not permitted"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Probe err = %v, want it to carry %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "\n") || len(err.Error()) > 250 {
		t.Errorf("Probe err = %v, want one line naming the cause", err)
	}

	// No unshare at all is a different cause and says so: the base image is
	// what carries util-linux.
	t.Setenv("PATH", t.TempDir())
	err = Probe(context.Background())
	if err == nil || !strings.Contains(err.Error(), "util-linux") {
		t.Errorf("Probe err = %v, want the missing-unshare cause", err)
	}
}

// runEntry starts the fence entry as its own process, under the namespaces
// every fence runs under, and answers the status it exited with. childArgv is
// what the entry runs; nil is the loopback probe under the namespaces alone,
// which is the control that says what raising the loopback is worth.
func runEntry(t *testing.T, childArgv []string, path, log string) int {
	t.Helper()
	code, _ := runEntryNS(t, Namespaces(), childArgv, path, log, nil)
	return code
}

// runEntryNS is runEntry under a namespace set of the caller's choosing: the
// keep-network fence's set differs from the usual one by the network namespace
// alone, and the test that measures that has to start the same entry under it.
// It also answers what the entry said on stderr, which is otherwise discarded
// in the null device a bare exec.Cmd sends it to.
func runEntryNS(t *testing.T, ns, childArgv []string, path, log string, extra []string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	env := append(os.Environ(), servicesLogEnv+"="+log, "PATH="+path)
	env = append(env, extra...)
	run := `^TestEntryHelper$`
	if childArgv == nil {
		run, env = `^TestLoopbackProbe$`, append(env, loopbackProbeEnv+"=1")
	} else {
		env = append(env, entryArgvEnv+"="+mustJSON(t, childArgv))
	}
	args := append(slices.Clone(ns), os.Args[0], "-test.run="+run)
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Env = env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running the entry: %v", err)
		}
	}
	return cmd.ProcessState.ExitCode(), stderr.String()
}

// fenceNamespaces is the namespace set a fence's argv carries: the argv up to
// the binary the entry runs in, which is what a test starts the entry under
// itself.
func fenceNamespaces(t *testing.T, o Options) []string {
	t.Helper()
	argv := Argv(o)
	for i, a := range argv {
		if a == EntryArg && i > 0 {
			return argv[:i-1]
		}
	}
	t.Fatalf("Argv(%+v) = %v, with no entry to split at", o, argv)
	return nil
}

// entryArgvFor is the entry's own arguments for a fence built from Options o,
// with child appended: the production Argv up to its separator, which is what
// the entry parses, so the options the entry reads are the ones a spawn site
// would hand it.
func entryArgvFor(t *testing.T, o Options, child []string) []string {
	t.Helper()
	argv := Argv(o)
	for i, a := range argv {
		if a == EntryArg && i > 0 {
			// Drop the trailing separator too: the child carries its own.
			return append(slices.Clone(argv[i+1:len(argv)-1]), child...)
		}
	}
	t.Fatalf("Argv(%+v) = %v, with no entry to split at", o, argv)
	return nil
}

// nsLogEnv names the file the child of the namespace test writes its own
// identities to.
const nsLogEnv = "FUGARO_TEST_FENCE_NS_LOG"

// TestNamespaceProbe is that child: it reads the two namespace identities a
// fence is measured by off /proc and writes them down. Identities, not
// reachability: what the fence takes away is a network namespace, and asking
// the kernel which one this process is in answers that with no network at all.
func TestNamespaceProbe(t *testing.T) {
	path := os.Getenv(nsLogEnv)
	if path == "" {
		t.Skip("started only as a child of the fence's namespace tests")
	}
	var b strings.Builder
	for _, name := range []string{"net", "pid"} {
		id, err := os.Readlink("/proc/self/ns/" + name)
		if err != nil {
			t.Fatalf("reading /proc/self/ns/%s: %v", name, err)
		}
		fmt.Fprintf(&b, "%s=%s\n", name, id)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestTheFenceKeepsTheCallersNetworkWhenAsked is the measurement behind
// provisioning's mise fence. A fence's own network namespace has no route out
// at all — `/proc/net/route` is empty in it — and a GCP container's resolver
// is not a DNS server of its own but the metadata server at 169.254.169.254
// (/etc/resolv.conf), reached over the route the namespace lost; so anything
// that has to resolve a name inside such a fence fails at the lookup, which is
// how the sandbox's clone runs ended on `mise install` with "dns error ...
// Temporary failure in name resolution" on 2026-12-06. KeepNetwork is that
// namespace left alone: the child is in the caller's network — the same
// namespace identity, and so the same resolver, routes and loopback — while
// its /proc is still one of its own, so the runner's processes and the
// environment the ticket lives in stay out of its reach.
func TestTheFenceKeepsTheCallersNetworkWhenAsked(t *testing.T) {
	skipWithoutFence(t)
	for _, tc := range []struct {
		name    string
		opts    Options
		sameNet bool
	}{
		{"the fence", Options{}, false},
		{"a fence that keeps the network", Options{KeepNetwork: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "ns")
			child := entryArgvFor(t, tc.opts, []string{"--", os.Args[0], "-test.run=^TestNamespaceProbe$"})
			ns := fenceNamespaces(t, tc.opts)
			extra := []string{nsLogEnv + "=" + log}
			// The services log is never written here (no services declared).
			code, stderr := runEntryNS(t, ns, child, os.Getenv("PATH"), filepath.Join(t.TempDir(), "none"), extra)
			if code != 0 {
				t.Fatalf("the entry exited %d, want the probe's own 0: %s", code, stderr)
			}
			got := map[string]string{}
			for _, line := range strings.Split(strings.TrimSpace(readLog(t, log)), "\n") {
				if k, v, ok := strings.Cut(line, "="); ok {
					got[k] = v
				}
			}
			if got["net"] == "" || got["pid"] == "" {
				t.Fatalf("the probe wrote no namespace identities: %q", readLog(t, log))
			}
			if same := got["net"] == nsIdentity(t, "net"); same != tc.sameNet {
				t.Errorf("the child's network namespace identity is %s (same as the caller's: %v), want same = %v", got["net"], same, tc.sameNet)
			}
			if got["pid"] == nsIdentity(t, "pid") {
				t.Errorf("the child shares the caller's PID namespace (%s): every fence has one of its own", got["pid"])
			}
		})
	}
}

// nsIdentity is this process's own namespace identity, read the way the probe
// child reads its own.
func nsIdentity(t *testing.T, name string) string {
	t.Helper()
	id, err := os.Readlink("/proc/self/ns/" + name)
	if err != nil {
		t.Skipf("no /proc/self/ns/%s on this machine: %v", name, err)
	}
	return id
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// skipWithoutFence skips a test that runs a process under the namespaces on a
// machine that cannot give them (macOS, a CI runner without user namespaces).
func skipWithoutFence(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := Probe(ctx); err != nil {
		t.Skipf("this kernel cannot give the fence: %v", err)
	}
}

// uidProbeEnv names the file the child of the run-user tests writes its uid to.
const uidProbeEnv = "FUGARO_TEST_FENCE_UID_LOG"

// TestUIDProbe is that child.
func TestUIDProbe(t *testing.T) {
	path := os.Getenv(uidProbeEnv)
	if path == "" {
		t.Skip("started only as a child of the fence's run-user tests")
	}
	if err := os.WriteFile(path, []byte(fmt.Sprint(os.Getuid())), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("the run user is root here, so uid 0 is the right answer")
	}
}

func uidChild(t *testing.T, o Options) string {
	t.Helper()
	log := filepath.Join(t.TempDir(), "uid")
	child := entryArgvFor(t, o, []string{"--", os.Args[0], "-test.run=^TestUIDProbe$"})
	code, stderr := runEntryNS(t, fenceNamespaces(t, o), child, os.Getenv("PATH"), filepath.Join(t.TempDir(), "none"), []string{uidProbeEnv + "=" + log})
	if code != 0 {
		t.Fatalf("the entry exited %d, want 0: %s", code, stderr)
	}
	return strings.TrimSpace(readLog(t, log))
}

// TestTheFencedChildRunsAsTheRunUser: the runner's uid, not the namespace's 0.
func TestTheFencedChildRunsAsTheRunUser(t *testing.T) {
	skipWithoutFence(t)
	skipAsRoot(t)
	if got, want := uidChild(t, Options{}), fmt.Sprint(os.Getuid()); got != want {
		t.Errorf("the fenced child ran as uid %s, want the run user's %s", got, want)
	}
}

// TestAKeepNetworkChildRunsAsTheRunUser is the same for the fence that keeps
// the caller's network.
func TestAKeepNetworkChildRunsAsTheRunUser(t *testing.T) {
	skipWithoutFence(t)
	skipAsRoot(t)
	if got, want := uidChild(t, Options{KeepNetwork: true}), fmt.Sprint(os.Getuid()); got != want {
		t.Errorf("the keep-network child ran as uid %s, want the run user's %s", got, want)
	}
}

// TestTheFencesServicesRunAsTheRunUser: the services script runs as the run
// user, and the child still reaches its own loopback.
func TestTheFencesServicesRunAsTheRunUser(t *testing.T) {
	skipWithoutFence(t)
	skipAsRoot(t)
	log := filepath.Join(t.TempDir(), "services.log")
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "fugaro-services"), `id -u >> "$`+servicesLogEnv+`"`)
	argv := []string{"--services", "postgres", "--", os.Args[0], "-test.run=^TestLoopbackProbe$"}
	code, stderr := runEntryNS(t, Namespaces(), argv, bin+":"+os.Getenv("PATH"), log, []string{loopbackProbeEnv + "=1"})
	if code != 0 {
		t.Fatalf("the entry exited %d, want 0: %s", code, stderr)
	}
	if got, want := strings.TrimSpace(readLog(t, log)), fmt.Sprint(os.Getuid()); got != want {
		t.Errorf("the services ran as uid %s, want the run user's %s", got, want)
	}
}

// On a marked image a tool that only the run's user's directory holds is
// refused, and the fence's argv then starts nothing.
func TestFenceRefusesAToolOutsideRootOwnedPaths(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root owns the temp directory too")
	}
	mark := filepath.Join(t.TempDir(), "root-tools")
	dir := t.TempDir()
	for _, f := range []string{mark, filepath.Join(dir, "unshare")} {
		if err := os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := toolpath.Mark
	t.Cleanup(func() { toolpath.Mark = old; toolpath.Enforce() })
	toolpath.Mark = mark
	toolpath.Enforce()
	t.Setenv("PATH", dir)
	err := Probe(t.Context())
	if err == nil || !strings.Contains(err.Error(), filepath.Join("unshare")) || !strings.Contains(err.Error(), "can write") {
		t.Errorf("Probe = %v, want a refusal naming unshare", err)
	}
	if got := Argv(Options{})[0]; got != "" {
		t.Errorf("Argv starts %q, want nothing", got)
	}
}

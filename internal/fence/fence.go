// Package fence runs the processes that execute repository-controlled code in
// namespaces of their own: such a process can then neither reach the instance
// metadata server, which hands out the job's token, nor read the runner's own
// process environment, where the run's identity ticket lives (RS0's A3 and
// B.pidns, docs/job-model/spike-rs0.md; docs/job-model/reconciliation.md F3,
// F15, F19).
//
// One argv prefix is the whole mechanism, so every spawn site applies it the
// same way and one test pins its shape: `unshare -Urnpf --mount-proc` and this
// binary's own fence entry under it. The entry gives the child the things a
// fresh network namespace takes away — a loopback that is up, the hosts the
// image's egress list allows mapped to a relay on that loopback, and the
// backing services the entry's image declares, started in a state directory of
// that fence's own — and then runs the child as the namespace's init.
//
// One narrowing exists and it is named: Options.KeepNetwork leaves the network
// namespace alone for a child that cannot do its job without one, which is
// provisioning's mise (its own namespace has no route at all, so `mise install`
// cannot resolve — see the option).
package fence

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/dimipaun/fugaro/internal/toolpath"
)

// EntryArg runs this binary as a fence's first process.
const EntryArg = "__fence"

// unshareArgs is RS0's mechanism: a user namespace that makes the child root
// enough to build the rest (-r implies -U), a network namespace with no route
// out (-n, which is what cuts the metadata server), a PID namespace (-p) and
// its own mount namespace with a fresh /proc (-f --mount-proc, which is what
// hides the runner's processes, and with them the environment the ticket is
// in). /proc must be mounted from the new namespace: the inherited one would
// still show the runner's processes.
var unshareArgs = []string{"-Urnpf", "--mount-proc"}

// keepNetworkArgs is unshareArgs with -n left out: the caller's own network
// namespace, so the caller's routes, resolver and loopback, and its own PID
// and mount namespaces all the same. The metadata server that a network
// namespace of its own would cut is reachable from here — that IS the trade:
// RS0 measured every unprivileged way to give a child a network of its own
// that still reaches out and found none (docs/job-model/spike-rs0.md, A1 and
// A2 need root), so egress and the metadata server come together.
var keepNetworkArgs = []string{"-Urpf", "--mount-proc"}

// Options is what a fence does for a child besides the namespaces.
type Options struct {
	// Services is the services list the entry's image declares
	// (config.CatalogEntry.Services, which the launcher hands the run as
	// FUGARO_SERVICES): the fence starts them before the child runs, in a
	// state directory of its own, because a fresh network namespace has its
	// own loopback and the runner's services are on the other side of it.
	// "" starts none.
	Services string
	// KeepNetwork runs the child in the caller's network namespace instead of
	// one of its own. For the one process of a run that has to reach the
	// network to do its job and reaches it no other way: provisioning's
	// `mise install` (internal/runner, miseFence), which downloads the tools
	// the job's image does not carry. Everything else the fence takes away is
	// taken away still — the child has its own PID and mount namespaces, so
	// the runner's processes and the environment the ticket lives in are not
	// readable — and the one thing given back is the route to the metadata
	// server, which is also the resolver (docs/checkout.md's residual).
	//
	// Refused together with Services, by the entry: the caller's network
	// already carries the services the runner started there, and a second set
	// started in it would fight them for the same ports.
	KeepNetwork bool
	// Egress is the egress allow-list the entry's image declares
	// (config.CatalogEntry.Egress, published as the top-level image_egress key
	// and read by the runner): a list of `host` or `host:port`. With a
	// non-empty list the entry maps each distinct host to 127.1.0.N in the
	// fence's own /etc/hosts and listens on 127.1.0.N:<port> for each declared
	// port, relaying every connection to the runner's socket (Options.EgressSocket)
	// after its `host:port` line. The runner on the far side of the socket
	// enforces the list; the fence only relays (F9, R3).
	//
	// nil changes nothing: a fence with no list maps no host and starts no
	// relay, and a local run has no fence at all.
	Egress []string
	// EgressSocket is the unix socket the runner's egress listener is on, under
	// the run's state directory and outside the fence. Required with a
	// non-empty Egress: it is where the relay sends each connection.
	EgressSocket string
	// ProxySocket is the unix socket of the runner's forward proxy, for a
	// child with a network namespace of its own that must download from hosts
	// no list names (a local run's mise and cache warm). The entry relays a
	// loopback port to it and points the proxy variables there. Refused
	// together with KeepNetwork.
	ProxySocket string
	// ProxyToken is the line each relayed connection opens with, so that the
	// proxy serves this fence and no other process that finds its socket.
	// Required with ProxySocket.
	ProxyToken string
}

// Argv returns the argv prefix that runs a child inside a fence; the caller
// appends the child's own name and arguments, which the entry takes as the
// program to run.
func Argv(o Options) []string {
	flags := unshareArgs
	if o.KeepNetwork {
		flags = keepNetworkArgs
	}
	out := make([]string, 0, len(flags)+4+2*len(o.Egress)+2)
	// Probe has refused an untrusted unshare by name before any run gets
	// here; "" starts nothing.
	unshare, _ := toolpath.Look("unshare")
	out = append(out, unshare)
	out = append(out, flags...)
	out = append(out, self(), EntryArg)
	if o.KeepNetwork {
		out = append(out, optionKeepNetwork)
	}
	if o.Services != "" {
		out = append(out, optionServices, o.Services)
	}
	for _, target := range o.Egress {
		out = append(out, optionEgress, target)
	}
	if o.EgressSocket != "" {
		out = append(out, optionEgressSocket, o.EgressSocket)
	}
	if o.ProxySocket != "" {
		out = append(out, optionProxySocket, o.ProxySocket, optionProxyToken, o.ProxyToken)
	}
	return append(out, "--")
}

// IsEntry reports whether argv (a process's arguments, without the program)
// asks for the fence entry, which is what main dispatches before anything else.
func IsEntry(argv []string) bool {
	return len(argv) > 0 && argv[0] == EntryArg
}

// Namespaces is the namespaces alone, for a caller that runs its own child
// under them and needs no entry (the review job's mutation check, which runs
// one test and wants no loopback in it). A fresh slice: a caller appends.
func Namespaces() []string {
	return append([]string{"unshare"}, unshareArgs...)
}

const (
	optionServices = "--services"
	// optionEgress carries one allowed host, `host` or `host:port`, repeated
	// once per target (Options.Egress).
	optionEgress = "--egress"
	// optionEgressSocket names the runner's egress socket (Options.EgressSocket).
	optionEgressSocket = "--egress-socket"
	// optionProxySocket names the runner's proxy socket (Options.ProxySocket).
	optionProxySocket = "--proxy-socket"
	optionProxyToken  = "--proxy-token"
	// optionKeepNetwork tells the entry that the network namespace it was
	// given is the caller's, so there is nothing to bring up and no services
	// of its own to start in it (Options.KeepNetwork).
	optionKeepNetwork = "--keep-network"
	// servicesScript is the program the base image ships for the backing
	// services, the one the runner's own bootstrap start runs (provision.go).
	servicesScript = "fugaro-services"
	// servicesDirEnv is where that script keeps its state and data. A fence
	// points it at a directory of its own: the runner's services live in the
	// runner's namespace and these in this one, and two fences of one run
	// share nothing, so a state file an earlier fence left is never read as
	// this fence's (the script's own alive check is a pid, and a pid means a
	// different process in another PID namespace).
	servicesDirEnv = "FUGARO_SERVICES_DIR"
	// servicesEnv is the script's own list of services (its default is all of
	// them), set to what the entry declares so a command of the repository
	// that starts them itself agrees with the fence.
	servicesEnv = "FUGARO_SERVICES"
)

// Entry is the fence's first process. It never returns: on a successful run it
// exits with the child's status, and it reports its own failures on stderr.
func Entry(argv []string) int {
	o, err := parseEntry(argv)
	if err != nil {
		return fail(err)
	}
	dir, err := os.MkdirTemp("", "fugaro-fence-")
	if err != nil {
		return fail(fmt.Errorf("fence: %w", err))
	}
	defer os.RemoveAll(dir)
	// The child sees where this fence's services are: a command of the
	// repository that starts them itself then finds them already up rather
	// than starting a second set nothing points at.
	os.Setenv(servicesDirEnv, dir)
	// The child and the services run as the run's own uid, in a user namespace
	// nested in this one, so the passwd must name $HOME on that uid's line. A
	// passwd that cannot be bound must not fail the fence: one line, and the
	// child runs with the passwd it has (F17).
	ids, err := realIDs()
	if err != nil {
		return fail(err)
	}
	if err := bindPasswdHome(dir, ids.uid); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if !o.keepNetwork {
		// Only a network namespace of this fence's own needs its loopback
		// raised: under KeepNetwork this is the caller's, and it is up
		// already — raising it needs CAP_NET_ADMIN in the namespace that owns
		// it, which this user namespace has no business holding.
		if err := loopbackUp(); err != nil {
			return fail(err)
		}
	}
	// The allowed hosts and their relays: only a fence with a network namespace
	// of its own needs them, and the pair is refused with KeepNetwork (R3).
	if len(o.egress) > 0 {
		if err := startEgress(dir, o.egress, o.egressSocket); err != nil {
			return fail(err)
		}
	}
	if o.services != "" {
		os.Setenv(servicesEnv, o.services)
		if err := startServices(ids); err != nil {
			return fail(err)
		}
	}
	// After the services, which are local and need no proxy.
	if o.proxySocket != "" {
		if err := startProxy(o.proxySocket, o.proxyToken); err != nil {
			return fail(err)
		}
	}
	return runChild(o.child, ids)
}

// entryOptions is what the entry's own arguments carry: the fence's Options,
// parsed back out of argv, and the child's command after --.
type entryOptions struct {
	services     string
	keepNetwork  bool
	egress       []string
	egressSocket string
	proxySocket  string
	proxyToken   string
	child        []string
}

// parseEntry splits the entry's own arguments from the child's command.
func parseEntry(argv []string) (entryOptions, error) {
	var o entryOptions
	for len(argv) > 0 && argv[0] != "--" {
		switch argv[0] {
		case optionServices:
			if len(argv) < 2 {
				return o, fmt.Errorf("fence: %s needs a value", optionServices)
			}
			o.services, argv = argv[1], argv[2:]
		case optionEgress:
			if len(argv) < 2 {
				return o, fmt.Errorf("fence: %s needs a value", optionEgress)
			}
			o.egress, argv = append(o.egress, argv[1]), argv[2:]
		case optionEgressSocket:
			if len(argv) < 2 {
				return o, fmt.Errorf("fence: %s needs a value", optionEgressSocket)
			}
			o.egressSocket, argv = argv[1], argv[2:]
		case optionProxySocket:
			if len(argv) < 2 {
				return o, fmt.Errorf("fence: %s needs a value", optionProxySocket)
			}
			o.proxySocket, argv = argv[1], argv[2:]
		case optionProxyToken:
			if len(argv) < 2 {
				return o, fmt.Errorf("fence: %s needs a value", optionProxyToken)
			}
			o.proxyToken, argv = argv[1], argv[2:]
		case optionKeepNetwork:
			o.keepNetwork, argv = true, argv[1:]
		default:
			return o, fmt.Errorf("fence: unknown argument %q", argv[0])
		}
	}
	if len(argv) > 0 {
		argv = argv[1:] // the -- separator
	}
	if len(argv) == 0 {
		return o, errors.New("fence: no command to run")
	}
	if o.services != "" && o.keepNetwork {
		return o, fmt.Errorf("fence: %s and %s cannot be given together: this network already carries the runner's services", optionServices, optionKeepNetwork)
	}
	// A fence that keeps the caller's network already reaches the hosts the
	// runner serves there; a relay in it would listen on the caller's own
	// loopback, where the runner's services are.
	if len(o.egress) > 0 && o.keepNetwork {
		return o, fmt.Errorf("fence: %s and %s cannot be given together: this network already reaches the hosts", optionEgress, optionKeepNetwork)
	}
	if len(o.egress) > 0 && o.egressSocket == "" {
		return o, fmt.Errorf("fence: %s needs %s", optionEgress, optionEgressSocket)
	}
	if o.proxySocket != "" && o.keepNetwork {
		return o, fmt.Errorf("fence: %s and %s cannot be given together: this network needs no proxy", optionProxySocket, optionKeepNetwork)
	}
	if o.proxySocket != "" && o.proxyToken == "" {
		return o, fmt.Errorf("fence: %s needs %s", optionProxySocket, optionProxyToken)
	}
	o.child = argv
	return o, nil
}

// startServices runs the image's own services script inside this fence. The
// command of the fence that needs the services then finds them on its own
// loopback; one that does not is handed them all the same, which is what the
// runner's bootstrap start did before the fence took its place.
func startServices(ids runIDs) error {
	cmd := exec.Command("sh", "-c", servicesScript+" start")
	cmd.SysProcAttr = nestedUser(ids)
	cmd.Env = os.Environ()
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("fence: %s start failed inside the run's namespaces: the image's services do not come up in a namespace of their own (%v)", servicesScript, err)
	}
	return nil
}

// runChild runs the child as the namespace's init: it stays between the child
// and the signals the runner sends the process group, so a stop reaches the
// child the way it does outside a fence, and it exits with the child's status.
// As the namespace's init it also reaps every child the kernel reparents to it
// — see waitChild — so a process group the runner kills leaves no zombies
// behind for the namespace's whole life.
func runChild(argv []string, ids runIDs) int {
	path := argv[0]
	if p, err := exec.LookPath(path); err == nil {
		path = p
	}
	cmd := exec.Command(path, argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = os.Environ()
	cmd.SysProcAttr = nestedUser(ids)
	if err := cmd.Start(); err != nil {
		return fail(fmt.Errorf("fence: %w", err))
	}
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		for s := range sigs {
			_ = cmd.Process.Signal(s)
		}
	}()
	code, err := waitChild(cmd)
	if err != nil {
		return fail(fmt.Errorf("fence: %w", err))
	}
	return code
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, err.Error())
	return 1
}

// Probe asks the kernel for the fence before a run spends anything on it: a
// kernel that refuses unprivileged user namespaces leaves every repository
// command able to take the job's token, so the run is refused by name rather
// than run unisolated.
func Probe(ctx context.Context) error {
	unshare, err := toolpath.Look("unshare")
	if err != nil {
		return err
	}
	argv := append([]string{unshare}, unshareArgs...)
	argv = append(argv, "true")
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("unshare is missing, so this run cannot be isolated: the base image must carry util-linux")
	}
	why := strings.TrimSpace(string(out))
	if i := strings.IndexByte(why, '\n'); i >= 0 {
		why = why[:i]
	}
	if why == "" {
		why = err.Error()
	}
	return fmt.Errorf("unprivileged user namespaces were refused (%s): repository code could reach the job's token, so the run stops", why)
}

// self is the binary a fence re-runs as its own entry: the one that is running.
func self() string {
	if p, err := os.Executable(); err == nil && p != "" {
		return p
	}
	return "fugaro"
}

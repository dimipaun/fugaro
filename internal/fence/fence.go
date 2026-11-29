// Package fence runs the processes that execute repository-controlled code in
// namespaces of their own: such a process can then neither reach the instance
// metadata server, which hands out the job's token, nor read the runner's own
// process environment, where the run's identity ticket lives (RS0's A3 and
// B.pidns, docs/job-model/spike-rs0.md; docs/job-model/reconciliation.md F3,
// F15, F19).
//
// One argv prefix is the whole mechanism, so every spawn site applies it the
// same way and one test pins its shape: `unshare -Urnpf --mount-proc` and this
// binary's own fence entry under it. The entry gives the child the two things a
// fresh network namespace takes away — a loopback that is up, and the backing
// services the entry's image declares, started in a state directory of that
// fence's own — and then runs the child as the namespace's init.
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

	"golang.org/x/sys/unix"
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

// Options is what a fence does for a child besides the namespaces.
type Options struct {
	// Services is the services list the entry's image declares
	// (config.CatalogEntry.Services, which the launcher hands the run as
	// FUGARO_SERVICES): the fence starts them before the child runs, in a
	// state directory of its own, because a fresh network namespace has its
	// own loopback and the runner's services are on the other side of it.
	// "" starts none.
	Services string
}

// Argv returns the argv prefix that runs a child inside a fence; the caller
// appends the child's own name and arguments, which the entry takes as the
// program to run.
func Argv(o Options) []string {
	out := make([]string, 0, len(unshareArgs)+4)
	out = append(out, "unshare")
	out = append(out, unshareArgs...)
	out = append(out, self(), EntryArg)
	if o.Services != "" {
		out = append(out, optionServices, o.Services)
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
	services, child, err := parseEntry(argv)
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
	if err := loopbackUp(); err != nil {
		return fail(err)
	}
	if services != "" {
		os.Setenv(servicesEnv, services)
		if err := startServices(); err != nil {
			return fail(err)
		}
	}
	return runChild(child)
}

// parseEntry splits the entry's own arguments from the child's command.
func parseEntry(argv []string) (services string, child []string, err error) {
	for len(argv) > 0 && argv[0] != "--" {
		switch argv[0] {
		case optionServices:
			if len(argv) < 2 {
				return "", nil, fmt.Errorf("fence: %s needs a value", optionServices)
			}
			services, argv = argv[1], argv[2:]
		default:
			return "", nil, fmt.Errorf("fence: unknown argument %q", argv[0])
		}
	}
	if len(argv) > 0 {
		argv = argv[1:] // the -- separator
	}
	if len(argv) == 0 {
		return "", nil, errors.New("fence: no command to run")
	}
	return services, argv, nil
}

// loopbackUp brings this namespace's loopback up. A fresh network namespace has
// one and it is down, so nothing a child binds to 127.0.0.1 — the entry's
// services above all — answers until it is up.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("fence: loopback: %w", err)
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return fmt.Errorf("fence: loopback: %w", err)
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return fmt.Errorf("fence: loopback: %w", err)
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	if err := unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("fence: bringing loopback up: %w", err)
	}
	return nil
}

// startServices runs the image's own services script inside this fence. The
// command of the fence that needs the services then finds them on its own
// loopback; one that does not is handed them all the same, which is what the
// runner's bootstrap start did before the fence took its place.
func startServices() error {
	cmd := exec.Command("sh", "-c", servicesScript+" start")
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
func runChild(argv []string) int {
	path := argv[0]
	if p, err := exec.LookPath(path); err == nil {
		path = p
	}
	cmd := exec.Command(path, argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = os.Environ()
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
	err := cmd.Wait()
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		if st, ok := ee.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			return 128 + int(st.Signal())
		}
		return ee.ExitCode()
	case err != nil:
		return fail(fmt.Errorf("fence: %w", err))
	}
	return 0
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
	argv := append([]string{"unshare"}, unshareArgs...)
	argv = append(argv, "true")
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("unshare is not installed in this image, so repository code cannot be fenced off from the job's token (the base image must carry util-linux)")
	}
	why := strings.TrimSpace(string(out))
	if i := strings.IndexByte(why, '\n'); i >= 0 {
		why = why[:i]
	}
	if why == "" {
		why = err.Error()
	}
	return fmt.Errorf("this kernel refused an unprivileged user namespace, so repository code cannot be fenced off from the job's token: %s", why)
}

// self is the binary a fence re-runs as its own entry: the one that is running.
func self() string {
	if p, err := os.Executable(); err == nil && p != "" {
		return p
	}
	return "fugaro"
}

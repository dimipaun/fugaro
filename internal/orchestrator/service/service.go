// Package service is the login unit that keeps the orchestrator daemon
// running: what it says, where it lives, and how the platform's own service
// manager is told to read it (O9, D1232).
//
// A unit is one file under the person's own home, and it runs one program:
// `fugaro orchestrator run`, with the stable binary path named twice — once as
// the program to run and once as the `--binary` argument (see
// dev.fugaro.orchestrator's template). One file per orchestrator name is what
// keeps a named orchestrator running beside the project's own (D3206, D3207):
// the project's own keeps the name this release has always written, and a named
// one carries its name in the file name, in the label and in the daemon's
// `--name`. It is a login unit and not a system
// service: nothing here touches a system path, needs root, or asks for sudo,
// and the manager it reloads is the person's own, at their own login level.
//
// The unit restarts the daemon after a crash or a reboot (launchd's KeepAlive,
// systemd's Restart=always), and never treats a clean exit as done: the daemon
// exits 0 on purpose when the binary the unit names has moved on, so that the
// unit starts the new one (orchestrator_version.go, O8). A unit that stopped
// there would leave the daemon it was handed from dead.
//
// Nothing from the project, its state or its policy goes into the unit. That is
// what makes the re-render `fugaro update` does a comparison of exactly two
// things — the template and the binary path — and why nothing has to be
// stamped, migrated or versioned here: the daemon reads everything else itself,
// and the state it migrates is its own start-up's business.
package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// runManager runs one service manager command and returns its combined output.
// It is the whole of how this package reaches launchctl and systemctl: no
// shell, no sudo, no other tool, and one setting of its own: the C locale,
// since Absent reads the messages.
//
// It is a variable so the launchd Reload's wait and retry are testable without
// a launchd: a test replaces it and answers bootout, print and bootstrap from
// its own script, the way the CLI replaces orchestratorService. No test ever
// runs launchctl or systemctl.
var runManager = func(ctx context.Context, name string, args ...string) error {
	_, err := managerOutput(ctx, name, args...)
	return err
}

// managerOutput is the default runManager plus the command's output, for the
// one read that needs it: Status reads the unit back out of the manager's own
// report.
func managerOutput(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), nil
	}
	if msg := strings.TrimSpace(string(out)); msg != "" {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
	}
	return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
}

// Label is the project's own orchestrator's unit name on both platforms: the
// launchd label, and the basename of the systemd user unit
// (fugaro-orchestrator.service). It is a reverse-DNS name like every launchd
// label, under the same domain the rest of this project's identifiers use. A
// named orchestrator's unit takes it and the name — dev.fugaro.orchestrator.night
// — so no machine's unit for one name can displace its unit for another.
const Label = "dev.fugaro.orchestrator"

// systemdName is the systemd user unit's file name. systemd's own name and not
// the launchd label: a unit name is not a label there, and the two are read by
// two different managers on two different machines.
const systemdName = "fugaro-orchestrator.service"

// Unit is one platform's login unit: what it is called, where its file belongs
// and its whole text.
type Unit struct {
	// Platform is the service manager's own name, "launchd" or "systemd". It
	// is what the plan lines and the messages print, so a person reading them
	// knows which manager the line is about.
	Platform string
	// Name is the unit's name to that manager: launchd's label, systemd's unit
	// name.
	Name string
	// Path is the file the unit lives in, under the person's home.
	Path string
	// Text is the file's whole content, rendered from this release's fixed
	// template.
	Text string
	// LogPath is the file the manager sends the daemon's output to, when it
	// sends it to a file at all: launchd writes it as StandardOutPath and
	// StandardErrorPath and the installer creates its directory, and systemd
	// collects output itself (the journal), so it is empty there and the unit's
	// text names no path.
	LogPath string
}

// Status is the manager's own account of one unit right now: the read
// `fugaro doctor` makes to tell a daemon that is driving the project from one
// the manager keeps restarting. Every fact here comes from the manager and
// none from Fugaro's own records, which is the point — a unit that runs a
// daemon exiting at once is invisible in any file on disk, because the file is
// exactly what this release renders.
//
// A manager that cannot be asked at all — the tool is not installed, the unit
// is not loaded — answers the zero Status and no error: a machine that never
// installed a unit is a clean machine, not a fault, and the caller reports
// only what it was told.
type Status struct {
	// Loaded is whether the manager knows the unit at all.
	Loaded bool
	// Running is whether the unit's program is going right now. It means
	// nothing unless Loaded is set.
	Running bool
	// LastExit is the status the last run of the unit's program ended with,
	// and ExitKnown is whether the manager reported one: a unit that has never
	// run has none, so 0 and "no exit yet" are two different answers.
	LastExit  int
	ExitKnown bool
	// Stopped is whether the manager knows the unit and is not keeping it
	// running: nothing starts it again but a load.
	Stopped bool
}

// NeedsLoad is whether the unit runs only after the manager loads it.
func (s Status) NeedsLoad() bool { return !s.Loaded || s.Stopped }

// Manager is one platform's login service manager. The two implementations
// here run launchctl and systemctl; every test fakes the interface rather than
// the machine, because nothing in a test may reach a real service manager.
type Manager interface {
	// Platform is the manager's own name.
	Platform() string
	// Render is this platform's unit for one orchestrator: the binary at
	// binaryPath, the name half of the id it drives ("" for the project's own,
	// D3207), and the path its file belongs at under this person's home (found
	// through getenv, so the Windows-port rule for a home directory is one
	// function, localcfg's).
	Render(getenv func(string) string, binaryPath, name string) (Unit, error)
	// Reload makes the manager read the unit's file: it loads a unit that is
	// not loaded and restarts the one that is. It is what `fugaro orchestrator
	// install` and the converge's re-render both call, so a re-rendered file is
	// never left on disk unread.
	Reload(ctx context.Context, u Unit) error
	// Remove unloads the unit: the manager stops reading the file. The file
	// itself is the caller's to delete — it is the person's own file under
	// their home, and this manager never wrote it. A unit that was never
	// loaded is not an error: there is nothing to remove, which is exactly
	// what removing it means.
	Remove(ctx context.Context, u Unit) error
	// Status asks the manager about the unit as it is running now (Status).
	// It is a read and changes nothing: `fugaro doctor` is its one caller, and
	// a unit it cannot find is Loaded false with no error rather than a fault.
	Status(ctx context.Context, u Unit) (Status, error)
	// Absent says in a few words why this login has no manager to load a unit,
	// "" where it has one or that is not known: only a known absence may be
	// skipped, and every other fault is Reload's to report.
	Absent(ctx context.Context) string
}

// UnsupportedError is For's refusal on a platform that carries no login unit
// for this CLI. D1232 is macOS and Linux only: Windows has neither manager, and
// Fugaro on Windows is the CLI inside WSL (docs/windows-cli), where the unit is
// the Linux one. It carries the platform so the refusal names it.
type UnsupportedError struct {
	// GOOS is the platform the unit was asked for.
	GOOS string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("the orchestrator's login unit is not supported on %s: fugaro installs one on macOS (launchd) and Linux (systemd) only, and runs the daemon in the foreground everywhere else (fugaro orchestrator run)", e.GOOS)
}

// For is the login service manager of goos. goos is a parameter rather than a
// read of runtime.GOOS so both platforms are testable from one checkout, the
// way localcfg.UserDir is.
func For(goos string) (Manager, error) {
	switch goos {
	case "darwin":
		return launchd{}, nil
	case "linux":
		return systemd{}, nil
	}
	return nil, &UnsupportedError{GOOS: goos}
}

// Render is the one renderer: the unit this release installs for the binary at
// binaryPath, on the platform named by goos. `fugaro orchestrator install`, the
// converge's setup step and the converge's update step all come through it, so
// there is no second template anywhere to drift from this one — the update
// step's comparison is between this text and the file on disk and nothing else.
func Render(getenv func(string) string, goos, binaryPath string) (Unit, error) {
	return RenderNamed(getenv, goos, binaryPath, "")
}

// RenderNamed is Render for one named orchestrator of the project:
// `<project>~<name>` (D3206, D3207). The unit is a unit of its own — its file
// name and its label carry the name, and the daemon it runs is given `--name
// <name>` — which is what lets a machine keep the project's own orchestrator
// and any number of named ones running side by side, each holding its own
// lease.
//
// Empty name is the project's own orchestrator, and it renders exactly what
// Render does: `fugaro update`'s converge step goes on comparing the text on
// disk against that one.
//
// name is the name half of an id and nothing else: the project half is the
// daemon's to read, because a login unit carries nothing from a project and
// `fugaro orchestrator install` reads no project at all. A caller checks it
// against the rule that admits one (orchestrator.ValidOrchestratorName) before
// it gets here, since it becomes a file name as well as an argument.
func RenderNamed(getenv func(string) string, goos, binaryPath, name string) (Unit, error) {
	m, err := For(goos)
	if err != nil {
		return Unit{}, err
	}
	return m.Render(getenv, binaryPath, name)
}

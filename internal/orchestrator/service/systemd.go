package service

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The Linux user unit (O9, D1232).
//
// Every command here is run with --user: a system unit would need root, would
// start at boot rather than at login, and would run as whoever systemd decided
// — and none of that is what a daemon holding one person's credential is. The
// unit file lives in the person's own config directory, the same one
// localcfg.UserDir places for everything else this CLI keeps, so the
// XDG_CONFIG_HOME escape hatch decides where it goes exactly as it does for the
// project configs.

// systemdUnitTemplate is the unit's whole content. It is a fixed template with
// the program and its arguments substituted, and nothing else: the binary path
// is named twice, as the program to run and as the `--binary` argument the
// daemon compares the version at (O8's orchestrator_version.go), and a named
// orchestrator's unit carries `--name <name>` between the two, which is the
// whole of what makes it a unit of its own.
//
// Restart=always, and deliberately not on-failure: the daemon exits 0 on
// purpose when the binary at that path has moved on, and a unit that took a
// clean exit as finished would never start the new one. After=network-online is
// not asked for — the daemon takes its lease and reaches the database through
// an API that retries — but WantedBy=default.target is: the unit starts when
// the person logs in, which is what makes it the daemon's keeper.
const systemdUnitTemplate = `[Unit]
Description=Fugaro orchestrator daemon

[Service]
Type=simple
ExecStart={{exec}}
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`

// systemd is Linux's user service manager.
type systemd struct{}

func (systemd) Platform() string { return "systemd" }

func (systemd) Render(getenv func(string) string, binaryPath, name string) (Unit, error) {
	if binaryPath == "" {
		return Unit{}, errors.New("the unit names a binary and none was given")
	}
	base, err := localcfg.UserDir(getenv, "linux", localcfg.DirConfig)
	if err != nil {
		return Unit{}, fmt.Errorf("finding the directory %s belongs in: %w", systemdUnitName(name), err)
	}
	arg := quoteSystemdArg(binaryPath)
	// `run --all` and not `run`: one unit serves every project of this machine
	// that opts in (its project config's `orchestrator_daemon`), so adding or
	// removing a project changes no unit — the daemon discovers the configs
	// itself each cycle and runs one loop per opted-in project. A named
	// orchestrator's unit carries `--all --name <name>`: the same daemon, one
	// of the project's other orchestrators on each project that opted in.
	exec := arg + " orchestrator run --all" + systemdNameArg(name) + " --binary " + arg
	return Unit{
		Platform: "systemd",
		Name:     systemdUnitName(name),
		Path:     filepath.Join(base, "systemd", "user", systemdUnitName(name)),
		Text:     strings.ReplaceAll(systemdUnitTemplate, "{{exec}}", exec),
	}, nil
}

// systemdUnitName is one orchestrator's user unit file name: the project's own
// orchestrator keeps fugaro-orchestrator.service, and a named one takes
// fugaro-orchestrator-<name>.service (D3207). One file per name is what lets a
// machine run the project's own orchestrator and any number of named ones side
// by side, and a name that is one is a systemd unit name already — a-z, 0-9 and
// `-`, starting with a letter or a digit, which is the rule the flag that fills
// this in applies (orchestrator.ValidOrchestratorName).
func systemdUnitName(name string) string {
	if name == "" {
		return systemdName
	}
	return strings.TrimSuffix(systemdName, ".service") + "-" + name + ".service"
}

// systemdNameArg is the `--name` pair a named orchestrator's unit runs the
// daemon with, empty for the project's own — whose unit is exactly the one this
// release has always written, so an installation converging on the update that
// brought named orchestrators in finds its file unchanged (O8's
// orchestrator_version.go compares the two texts).
//
// The name is not quoted: it reaches systemd through a parser that splits on
// whitespace, and the rule above admits none.
func systemdNameArg(name string) string {
	if name == "" {
		return ""
	}
	return " --name " + name
}

// quoteSystemdArg is one argument of ExecStart as systemd's own parser reads
// it. Every path is quoted rather than only the ones that need it, so the
// template has one shape: a quoted argument is an argument whatever it holds,
// and a path with a space in it — a home directory with one is ordinary — would
// otherwise be read as two.
//
// The escapes are systemd's own for a double-quoted argument. The backslash and
// the quote are the two the parser defines for the quoting itself; \n, \r and \t
// are the C-style escapes it reads back as the characters they name, and a raw
// newline in a path would end the directive and leave whatever followed it
// parsed as a directive of its own; % is doubled because it is a specifier
// there; and $ is doubled for the same reason read the other way round —
// systemd expands a variable in an ExecStart line whatever its quoting, so a
// path holding a dollar would run something other than the path that was
// written unless the dollar is doubled into the literal it stands for.
func quoteSystemdArg(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '%':
			b.WriteString("%%")
		case '$':
			b.WriteString("$$")
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Reload makes systemd read the unit file and start it: daemon-reload re-reads
// the file, enable is what makes it start at login (WantedBy=default.target),
// and restart starts a daemon that is not running as well as one that is. The
// three are one call from the caller's side, which is the point — a re-render
// that wrote the file and stopped there would leave the running daemon on the
// unit it was started with.
func (systemd) Reload(ctx context.Context, u Unit) error {
	for _, args := range [][]string{
		{"daemon-reload"},
		{"enable", u.Name},
		{"restart", u.Name},
	} {
		if err := runManager(ctx, "systemctl", append([]string{"--user"}, args...)...); err != nil {
			return fmt.Errorf("reloading the user unit %s: %w", u.Name, err)
		}
	}
	return nil
}

// Absent asks the user manager for one property of its own, which answers
// wherever there is a manager.
func (systemd) Absent(ctx context.Context) string {
	err := runManager(ctx, "systemctl", "--user", "show", "--property=Version")
	if err == nil {
		return ""
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "systemctl is not installed"
	}
	msg := err.Error()
	if strings.Contains(msg, "not been booted with systemd") {
		return "systemd is not running here"
	}
	if !strings.Contains(msg, "Failed to connect to") {
		return ""
	}
	if strings.Contains(msg, "Connection refused") {
		return "the systemd user manager is not answering"
	}
	// A bus that is there and refuses this user is a fault, not an absence.
	for _, gone := range []string{"No medium found", "No such file or directory", "not defined", "Host is down"} {
		if strings.Contains(msg, gone) {
			return "this login has no systemd user session"
		}
	}
	return ""
}

// Status asks systemd for the unit's active state and the exit status of its
// last main process. A show that fails means systemd does not know the unit —
// the ordinary case of a machine that never installed one — so it is Loaded
// false and no error, exactly as launchd's failed print is.
//
// ActiveState active with SubState running is the daemon going; anything else
// with the unit loaded is the manager between runs, which for a unit set to
// Restart=always is a program that is stopping as soon as it starts. ExecMainStatus
// is systemd's own account of the last exit, and a value it does not report
// leaves ExitKnown false rather than reading as a clean exit.
func (systemd) Status(ctx context.Context, u Unit) (Status, error) {
	out, err := managerOutput(ctx, "systemctl", "--user", "show", u.Name,
		"--property=ActiveState,SubState,ExecMainStatus")
	if err != nil {
		return Status{}, nil
	}
	return parseSystemdStatus(out), nil
}

// parseSystemdStatus reads one `systemctl show` out of its own key=value lines.
// It is a function of the text and not of the machine, so the parsing is
// testable without a systemd.
func parseSystemdStatus(out string) Status {
	st := Status{Loaded: true}
	active, sub := "", ""
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "ActiveState":
			active = value
		case "SubState":
			sub = value
		case "ExecMainStatus":
			if n, err := strconv.Atoi(value); err == nil {
				st.LastExit, st.ExitKnown = n, true
			}
		}
	}
	st.Running = active == "active" && sub == "running"
	// Between two restarts a unit is "activating". A unit systemd has never read
	// is "inactive" too.
	st.Stopped = active == "inactive" || active == "failed"
	return st
}

// Remove stops the daemon and takes the unit out of the login target. Both
// failures are ignored, and for Reload's reason read backwards: a unit that was
// never enabled has nothing to disable, and what uninstall does about it either
// way is delete the person's own file.
func (systemd) Remove(ctx context.Context, u Unit) error {
	_ = runManager(ctx, "systemctl", "--user", "disable", "--now", u.Name)
	_ = runManager(ctx, "systemctl", "--user", "daemon-reload")
	return nil
}

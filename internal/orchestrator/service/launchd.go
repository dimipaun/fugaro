package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The macOS login agent (O9, D1232).
//
// The unit is a launch agent and not a launch daemon: it belongs to one person
// and it lives in that person's own ~/Library/LaunchAgents, so launching it
// needs no root and writing it needs no permission the person does not already
// have. launchctl is asked at the person's own login level (gui/<uid>), which
// is the domain a launch agent is bootstrapped into.

// launchdPlistTemplate is the unit's whole content. It is a fixed template with
// the binary path substituted twice, the label, the `--name` pair a named
// orchestrator's plist carries, and the log path, and nothing else: the program
// to run, and the `--binary` argument the daemon compares the version at (O8's
// orchestrator_version.go) — the same path both times, because the path the
// unit re-runs is the one that survives a package manager's upgrade, and a
// process's own os.Executable is the versioned path that upgrade deletes.
//
// `run --all` and not `run`: one unit serves every project of this machine that
// opts in (its project config's `orchestrator_daemon`), so adding or removing a
// project changes no unit — the daemon discovers the configs itself each cycle
// and runs one loop per opted-in project. A named orchestrator's plist carries
// `--all --name <name>`: the same daemon, one of the project's other
// orchestrators on each project that opted in.
//
// KeepAlive is a plain true, and deliberately not a SuccessfulExit condition:
// the daemon exits 0 on purpose when the binary at that path has moved on, and
// a unit that took a clean exit as "done" would never start the new one. The
// cost of the choice is a daemon that is restarted when it exits for a reason
// of its own, which is what a login unit that must keep driving the id is for.
//
// ProcessType is Background so that the daemon is throttled with the machine's
// other background work rather than counted as interactive.
//
// StandardOutPath and StandardErrorPath put the daemon's output in a file under
// the person's own ~/Library/Logs: a unit with no log path is a daemon whose
// lines launchd discards, which is how a restart loop (KeepAlive over a daemon
// that exits at once) came to restart fifty thousand times with nothing
// recorded anywhere.
const launchdPlistTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>{{label}}</string>
	<key>ProgramArguments</key>
	<array>
		<string>{{binary}}</string>
		<string>orchestrator</string>
		<string>run</string>
		<string>--all</string>
{{name arguments}}		<string>--binary</string>
		<string>{{binary}}</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>{{log}}</string>
	<key>StandardErrorPath</key>
	<string>{{log}}</string>
</dict>
</plist>
`

// launchd is macOS's login agent manager.
type launchd struct{}

func (launchd) Platform() string { return "launchd" }

func (launchd) Render(getenv func(string) string, binaryPath, name string) (Unit, error) {
	if binaryPath == "" {
		return Unit{}, errors.New("the unit names a binary and none was given")
	}
	home := getenv("HOME")
	if !filepath.IsAbs(home) {
		return Unit{}, errors.New("$HOME is not set to an absolute path, so ~/Library/LaunchAgents cannot be found")
	}
	label := launchdLabel(name)
	log := launchdLogPath(home, name)
	text := strings.ReplaceAll(launchdPlistTemplate, "{{label}}", label)
	text = strings.ReplaceAll(text, "{{name arguments}}", launchdNameArguments(name))
	text = strings.ReplaceAll(text, "{{log}}", xmlText(log))
	return Unit{
		Platform: "launchd",
		Name:     label,
		Path:     filepath.Join(home, "Library", "LaunchAgents", label+".plist"),
		Text:     strings.ReplaceAll(text, "{{binary}}", xmlText(binaryPath)),
		LogPath:  log,
	}, nil
}

// launchdLogPath is where one orchestrator's daemon output goes:
// ~/Library/Logs/fugaro/orchestrator.log for the project's own orchestrator,
// and orchestrator-<name>.log for a named one — one file per orchestrator, so
// two units' lines are never interleaved in one file. The path is absolute
// (launchd does not expand `~`), which is why it is built here from the home
// Render already checked, and the installer creates the directory under it.
func launchdLogPath(home, name string) string {
	base := "orchestrator"
	if name != "" {
		base += "-" + name
	}
	return filepath.Join(home, "Library", "Logs", "fugaro", base+".log")
}

// launchdLabel is one orchestrator's launchd label: the project's own
// orchestrator keeps dev.fugaro.orchestrator, and a named one takes
// dev.fugaro.orchestrator.<name> (D3207). One label per name is what lets a
// machine run the project's own orchestrator and any number of named ones side
// by side, and a name that is one is a label segment already — a-z, 0-9 and `-`,
// starting with a letter or a digit, which is the rule the flag that fills this
// in applies (orchestrator.ValidOrchestratorName).
func launchdLabel(name string) string {
	if name == "" {
		return Label
	}
	return Label + "." + name
}

// launchdNameArguments is the `--name` pair a named orchestrator's plist runs
// the daemon with, empty for the project's own — whose plist is exactly the one
// this release has always written, so an installation converging on the update
// that brought named orchestrators in finds its file unchanged (O8's
// orchestrator_version.go compares the two texts).
//
// The name reaches the plist as XML text like the path does, though the rule
// admits nothing XML escapes: one substitution, one rule.
func launchdNameArguments(name string) string {
	if name == "" {
		return ""
	}
	return "\t\t<string>--name</string>\n\t\t<string>" + xmlText(name) + "</string>\n"
}

// xmlText is s as XML character data: the five predefined entities escaped, so
// a path holding an ampersand or an angle bracket is a path and not markup.
// Nothing else is rewritten, and a control character that XML cannot carry at
// all is left as it is rather than silently dropped: the file would then be
// refused by launchd's own parser, which is truer than a unit naming a path
// nobody has.
func xmlText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// Status asks launchctl to print the label's service. A print that fails means
// the label is not loaded — the same ordinary case Reload's bootout ignores —
// so it is Loaded false and no error, and `fugaro doctor` has nothing to say
// about a machine that never installed a unit.
//
// The two facts are read out of launchctl's own report: `state` says whether
// the program is going, and `last exit code` is the status the previous run
// ended with. A report this release cannot parse leaves the facts at their
// zero values, which is the safe direction — a check that cannot read a line
// reports nothing rather than a fault it cannot name.
func (launchd) Status(ctx context.Context, u Unit) (Status, error) {
	out, err := managerOutput(ctx, "launchctl", "print", launchdTarget(u))
	if err != nil {
		return Status{}, nil
	}
	return parseLaunchdStatus(out), nil
}

// parseLaunchdStatus reads the two facts out of one `launchctl print`: the
// service's own state line, and the status the run before the last ended with.
// It is a function of the text and not of the machine, so the parsing is
// testable without a launchd.
func parseLaunchdStatus(out string) Status {
	st := Status{Loaded: true}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "state = "):
			st.Running = strings.TrimPrefix(line, "state = ") == "running"
		case strings.HasPrefix(line, "last exit code = "):
			if n, err := strconv.Atoi(strings.TrimPrefix(line, "last exit code = ")); err == nil {
				st.LastExit, st.ExitKnown = n, true
			}
		}
	}
	return st
}

// launchdDomain is the person's own login domain, the one a launch agent is
// bootstrapped into: gui/<uid>. Not system/, which is root's and is where this
// package never goes.
func launchdDomain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

func launchdTarget(u Unit) string { return launchdDomain() + "/" + u.Name }

// Reload bootstraps the unit, booting out whatever the label was serving first.
// The bootout's failure is ignored on purpose: a label that is not loaded is
// the first install's ordinary case, and launchctl's error for it is not this
// command's to report. The bootstrap is the load, and its failure is.
func (launchd) Reload(ctx context.Context, u Unit) error {
	_ = runManager(ctx, "launchctl", "bootout", launchdTarget(u))
	if err := runManager(ctx, "launchctl", "bootstrap", launchdDomain(), u.Path); err != nil {
		return fmt.Errorf("loading the login unit at %s: %w", u.Path, err)
	}
	return nil
}

// Remove boots the label out: the running daemon stops and the manager stops
// reading the file. Its failure is ignored for Reload's reason and one more: a
// label that was never loaded leaves the file the person's to delete, and
// deleting it is what uninstall does either way.
func (launchd) Remove(ctx context.Context, u Unit) error {
	_ = runManager(ctx, "launchctl", "bootout", launchdTarget(u))
	return nil
}

package cli

//fugaro:labels doctor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator/service"
)

// The login unit on doctor's report (O9): the drift the update itself repairs is
// a check of the update class, so the person is told to update rather than
// handed a second command, and doctor measures — it never writes the file it
// reads.
func TestDoctorReportsAnOutOfDateUnitTemplate(t *testing.T) {
	unitHome(t)
	u := currentUnit(t)

	// A machine with no unit: nothing to report. A project that did not choose
	// the daemon is not a machine with something wrong on it.
	if c := doctorOrchestratorUnit(t.Context()); c.ID != "orchestrator-unit" || !c.OK || c.Problem != "" || c.Fix != "" {
		t.Errorf("a machine with no login unit: %+v, want an ok check and no line", c)
	}

	// A unit this release rendered: current, so nothing to report either.
	path := unitFileAt(t, u.Text, time.Now())
	if c := doctorOrchestratorUnit(t.Context()); !c.OK {
		t.Errorf("a unit this release rendered: %+v, want ok", c)
	}

	// The previous release's template: the drift, in the update class, with the
	// file named and nothing written.
	unitFileAt(t, previousTemplate, time.Now())
	c := doctorOrchestratorUnit(t.Context())
	if c.OK || c.Severity != "warning" {
		t.Fatalf("an older template: %+v, want a warning", c)
	}
	if !strings.Contains(c.Problem, path) {
		t.Errorf("the check does not name the file: %q", c.Problem)
	}
	if got := doctorClassOf(c); got != doctorClassUpdate {
		t.Errorf("the check is classed %q, want %q: `fugaro update` re-renders the unit in place", got, doctorClassUpdate)
	}
	if line := doctorItemLine(t, c); !strings.HasSuffix(line, "run `fugaro update`") {
		t.Errorf("the line the default view prints is %q, want the class's one command", line)
	}
	if !strings.Contains(doctorShortProblem(c), "older template") {
		t.Errorf("the short problem is %q, want the one sentence about the template", doctorShortProblem(c))
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != previousTemplate {
		t.Errorf("doctor wrote the file it reads (err %v):\n%s", err, data)
	}

	// A platform with no login unit at all: nothing to report, and nothing
	// installed either (the same answer `fugaro orchestrator install` gives).
	old := orchestratorGOOS
	orchestratorGOOS = "windows"
	t.Cleanup(func() { orchestratorGOOS = old })
	if c := doctorOrchestratorUnit(t.Context()); !c.OK {
		t.Errorf("a platform with no login unit: %+v, want ok", c)
	}
	orchestratorGOOS = old

	// A file that cannot be read is an unknown and never an ok: it is marked
	// unread, it is counted as a finding, and its own fix is what prints — a
	// command the update would fail at too is not the class's line.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	c = doctorOrchestratorUnit(t.Context())
	if c.OK || !c.unread || c.Severity != "warning" {
		t.Fatalf("an unreadable unit: %+v, want a warning marked unread", c)
	}
	if !doctorIsFinding(c) {
		t.Error("an unreadable unit is not counted as a finding: an unknown beside \"everything checked is ok\" is the silent pass")
	}
	if line := doctorItemLine(t, c); !strings.Contains(line, "orchestrator install") {
		t.Errorf("the unread state's line is %q, want its own fix rather than the class's command", line)
	}
}

// TestTheDoctorRigReadsNoUnitOfTheDeveloper: the check's path comes from $HOME
// on macOS, and the rigs isolate the XDG directories, which is where Linux keeps
// the unit — so a rig without HOME too reads this machine. That is the
// difference between a suite that passes and one that fails on a developer who
// has the daemon installed (doctor's clean installation is one line, and a unit
// from an older build turns it into a warning), so the rig itself is pinned
// here, on both platforms, rather than the two tests that would notice.
func TestTheDoctorRigReadsNoUnitOfTheDeveloper(t *testing.T) {
	real, err := os.UserHomeDir()
	if err != nil {
		real = ""
	}
	newDoctorRig(t)
	old := orchestratorGOOS
	t.Cleanup(func() { orchestratorGOOS = old })
	for _, platform := range []string{"darwin", "linux"} {
		orchestratorGOOS = platform
		u, err := orchestratorUnit()
		if err != nil {
			t.Fatalf("the rig cannot render its own unit on %s: %v", platform, err)
		}
		if real != "" && strings.HasPrefix(u.Path, real+string(filepath.Separator)) {
			t.Errorf("the doctor rig's %s unit is at %s, under the developer's own home: the check would read this machine", platform, u.Path)
		}
		if was, ok, err := unitTextOnDisk(u); err != nil || ok {
			t.Errorf("the doctor rig has a login unit at %s on %s (err %v): %d bytes of this machine's own file", u.Path, platform, err, len(was))
		}
	}
}

// TestDoctorFlagsADAemonThatIsNotRunning is the 2026-12-06 incident read back:
// the unit's file was exactly what the release rendered, and the daemon under
// it exited 1 the moment it started — launchd restarted it 55,282 times and no
// check said a word, because nothing on disk was wrong and the restart loop
// existed only in the manager. The manager is what this asks.
func TestDoctorFlagsADAemonThatIsNotRunning(t *testing.T) {
	unitHome(t)
	u := currentUnit(t)
	path := unitFileAt(t, u.Text, time.Now())
	f := fakeUnitService(t)

	// Loaded, not running, last exit 1: the daemon is stopping as soon as it
	// starts, which is the one state the file cannot show.
	f.status = func() (service.Status, error) {
		return service.Status{Loaded: true, LastExit: 1, ExitKnown: true}, nil
	}
	c := doctorOrchestratorUnit(t.Context())
	if c.OK || c.Severity != "warning" {
		t.Fatalf("a unit whose daemon exited 1: %+v, want a warning", c)
	}
	if !strings.Contains(c.Problem, path) || !strings.Contains(c.Problem, "status 1") {
		t.Errorf("the problem names neither the file nor the exit status: %q", c.Problem)
	}
	if !doctorIsFinding(c) {
		t.Error("a daemon that is not running is not counted as a finding: an unknown beside \"everything checked is ok\" is the silent pass")
	}
	// The fix names where the daemon's own words went — the log the unit writes
	// on launchd, the journal where systemd collects it — and the line is the
	// one command, never `fugaro update`, which would re-render the file to the very bytes it already has
	// (ownFix).
	where := "journalctl --user -u " + u.Name
	if u.LogPath != "" {
		where = u.LogPath
	}
	line := doctorItemLine(t, c)
	if !strings.Contains(c.Fix, where) || !strings.Contains(line, "fix: run `"+selfCommand()+" orchestrator install`") {
		t.Errorf("the line the default view prints is %q, want the one command, and the check's fix where the daemon says what happened (%s)", line, where)
	}
	if strings.HasSuffix(line, "run `"+selfCommand()+" update`") {
		t.Errorf("the line sends the reader to `%s update` for a file that is already this release's: %q", selfCommand(), line)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != u.Text {
		t.Errorf("doctor wrote the file it reads (err %v):\n%s", err, data)
	}

	// Running, and a stale non-zero exit from some run before it: a unit that
	// is being restarted while it works is not a finding either.
	f.status = func() (service.Status, error) {
		return service.Status{Loaded: true, Running: true, LastExit: 1, ExitKnown: true}, nil
	}
	if c := doctorOrchestratorUnit(t.Context()); !c.OK {
		t.Errorf("a daemon that is running: %+v, want ok", c)
	}

	// A unit the manager does not know: a machine that never installed one is a
	// clean machine, and the file on disk is not evidence to the contrary.
	f.status = func() (service.Status, error) { return service.Status{}, nil }
	if c := doctorOrchestratorUnit(t.Context()); !c.OK {
		t.Errorf("a unit the manager never loaded: %+v, want ok", c)
	}

	// A manager that cannot be asked at all is an unknown, never a silent pass.
	f.status = func() (service.Status, error) { return service.Status{}, errUnitStatus }
	c = doctorOrchestratorUnit(t.Context())
	if c.OK || !c.unread || c.Severity != "warning" {
		t.Fatalf("a service manager that refused to answer: %+v, want a warning marked unread", c)
	}
	if line := doctorItemLine(t, c); !strings.Contains(line, "orchestrator install") {
		t.Errorf("the unread state's line is %q, want its own fix rather than the class's command", line)
	}
}

// errUnitStatus is a service manager that will not say: the check must report an
// unknown rather than the clean answer it would give a machine with no unit.
var errUnitStatus = errors.New("launchctl is not there")

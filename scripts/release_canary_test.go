// The release canary: scripts/release-canary.sh, the post-tag proof that the
// released CLI still runs — its update brings the sandbox installation to the
// tag and one run launched there ends ready (D3641, D3643).
//
// Every test here is hermetic. A fake `gh` answers `release download` (serving
// a real archive built around a fake `fugaro`) and `pr close`; the archive's
// own `fugaro` answers update, doctor, run, `runs show` and cancel. No network,
// no cloud, no model, no checkout: the canary runs from a temporary directory,
// and the sandbox project config the refusal reads is a file this test writes.
package scripts_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	canaryTag     = "v0.12.0"
	canaryVersion = "0.12.0"
)

// fakeCanaryGH answers the three calls scripts/release-canary.sh makes of gh
// (`repo clone` leaves a marker the fake `run` looks for):
// `release download`, which copies the archive and checksums.txt the test
// prepared (FAKE_GH_ARCHIVE, FAKE_GH_CHECKSUMS) into the -D/--dir the canary
// named, and `pr close`, which only has to be recorded. FAKE_GH_DOWNLOAD_FAIL
// makes the download fail. Every call is logged, one line each.
const fakeCanaryGH = `#!/bin/sh
set -eu
dir=$FAKE_GH_DIR
printf '%s\n' "$*" >>"$dir/log"
[ "${FAKE_STALL:-}" != "gh ${2:-}" ] || exec sleep 60
case "$1 ${2:-}" in
"release download")
  [ -z "${FAKE_GH_DOWNLOAD_FAIL:-}" ] || exit 1
  dest=""
  prev=""
  for a in "$@"; do
    [ "$prev" = "-D" ] && dest=$a
    [ "$prev" = "--dir" ] && dest=$a
    prev=$a
  done
  [ -n "$dest" ] || { echo "fake gh: release download named no -D/--dir" >&2; exit 2; }
  cp "$FAKE_GH_ARCHIVE" "$dest/"
  cp "$FAKE_GH_CHECKSUMS" "$dest/"
  exit 0
  ;;
"pr close")
  exit 0
  ;;
"repo clone")
  mkdir -p "$4" && : >"$4/.cloned-$(basename "$3")"
  exit 0
  ;;
esac
echo "fake gh: unhandled invocation: $*" >&2
exit 64
`

// fakeCanaryFugaro is the binary inside the archive the fake gh serves: the CLI
// the canary runs. Each subcommand answers what the canary reads, all from the
// environment, and logs its whole invocation. `update` records whether its
// stdin was a terminal, carried data, or was closed. `run` copies the brief it
// was handed into the state directory, so a test can read it after the canary
// has removed its scratch tree.
const fakeCanaryFugaro = `#!/bin/sh
set -eu
dir=$FAKE_FUGARO_DIR
printf '%s\n' "$*" >>"$dir/log"
cmd=${1:-}
if [ "${FAKE_STALL:-}" = "$cmd" ]; then
  echo $$ >"$dir/stalled-pid"
  exec sleep 60
fi
case $cmd in
doctor)
  printf '{"version":1,"project":{"name":"sandbox","gcp_project":"%s"},"release":{"tag":"%s"}}\n' \
    "${FAKE_FUGARO_DOCTOR_GCP:-fugaro-sandbox}" "${FAKE_FUGARO_DOCTOR_TAG:-}"
  exit 0
  ;;
update)
  if [ -t 0 ]; then printf 'tty\n' >"$dir/update-stdin"
  elif read -r _ ; then printf 'data\n' >"$dir/update-stdin"
  else printf 'eof\n' >"$dir/update-stdin"; fi
  echo "fake update output"
  exit "${FAKE_FUGARO_UPDATE_STATUS:-0}"
  ;;
run)
  [ -f .cloned-fugaro-rehearsal ] || { echo "fake fugaro: run outside a clone of the rehearsal repository" >&2; exit 65; }
  tf=""
  prev=""
  for a in "$@"; do
    [ "$prev" = "--task-file" ] && tf=$a
    prev=$a
  done
  [ -z "$tf" ] || cp "$tf" "$dir/brief"
  printf '{"run_id":"%s","repo":"dimipaun/fugaro-rehearsal"}\n' "${FAKE_FUGARO_RUN_ID:-run-abc123}"
  exit 0
  ;;
runs)
  st=${FAKE_FUGARO_SHOW_STATUS:-running}
  oc=${FAKE_FUGARO_SHOW_OUTCOME:-}
  pr=${FAKE_FUGARO_SHOW_PR:-0}
  ocf=""
  prf=""
  [ -z "$oc" ] || ocf=",\"outcome\":\"$oc\""
  [ "$pr" = 0 ] || prf=",\"pr\":$pr"
  printf '{"status":"%s"%s%s}\n' "$st" "$ocf" "$prf"
  exit 0
  ;;
cancel)
  printf 'cancel %s\n' "$*" >>"$dir/cancel"
  exit 0
  ;;
esac
echo "fake fugaro: unhandled invocation: $*" >&2
exit 64
`

type canaryFixture struct {
	script      string
	bin         string
	ghState     string
	fugaroState string
	configHome  string
	stateHome   string
	archive     string
	checksums   string
}

// newCanaryFixture lays out everything a canary run needs: the script under
// test, a PATH-first directory holding the fake gh, the two state directories
// the fakes log to, a config home with the sandbox project config, a state home
// the record goes in, and a real archive (built around the fake fugaro) with
// its checksums.txt for the fake gh to serve.
func newCanaryFixture(t *testing.T) *canaryFixture {
	t.Helper()
	bin := t.TempDir()
	writeCanaryFile(t, filepath.Join(bin, "gh"), fakeCanaryGH, 0o755)

	configHome := t.TempDir()
	writeCanaryConfig(t, configHome, "sandbox", "fugaro-sandbox")

	inner := t.TempDir()
	writeCanaryFile(t, filepath.Join(inner, "fugaro"), fakeCanaryFugaro, 0o755)
	archive := filepath.Join(t.TempDir(), canaryArchiveName(t))
	runCanaryCmd(t, "", "tar", "-czf", archive, "-C", inner, "fugaro")
	checksums := filepath.Join(t.TempDir(), "checksums.txt")
	writeCanaryChecksums(t, checksums, canaryArchiveName(t), canarySHA256(t, archive))

	return &canaryFixture{
		script:      filepath.Join(testutil.ModuleRoot(), "scripts", "release-canary.sh"),
		bin:         bin,
		ghState:     t.TempDir(),
		fugaroState: t.TempDir(),
		configHome:  configHome,
		stateHome:   t.TempDir(),
		archive:     archive,
		checksums:   checksums,
	}
}

// writeCanaryConfig writes one project config under configHome, in the shape
// localcfg writes (projects/<name>.yaml with gcp_project).
func writeCanaryConfig(t *testing.T, configHome, name, gcpProject string) {
	t.Helper()
	path := filepath.Join(configHome, "fugaro", "projects", name+".yaml")
	body := fmt.Sprintf("name: %s\nregion: us-central1\ngcp_project: %s\n", name, gcpProject)
	writeCanaryFile(t, path, body, 0o644)
}

// canaryArchiveName is the archive goreleaser publishes for this test's host:
// fugaro_<version>_<os>_<arch>.tar.gz (runtime.GOOS/GOARCH are the names the
// canary's uname mapping resolves to, amd64 and arm64 included).
func canaryArchiveName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("fugaro_%s_%s_%s.tar.gz", canaryVersion, runtime.GOOS, runtime.GOARCH)
}

// canarySha returns the archive's sha256 and checksums writes the line for it.
func writeCanaryChecksums(t *testing.T, path, name, sum string) {
	t.Helper()
	writeCanaryFile(t, path, sum+"  "+name+"\n", 0o644)
}

func canarySHA256(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func writeCanaryFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// runCanary runs the script under test from a directory of its own (never this
// checkout), with the fixture's fakes first on PATH and the config/state homes
// pointed at the fixture. extra is appended last, so it overrides the defaults.
func runCanary(t *testing.T, f *canaryFixture, extra []string, args ...string) runResult {
	t.Helper()
	cmd := exec.Command("bash", append([]string{f.script}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(),
		"PATH="+f.bin+":"+os.Getenv("PATH"),
		"FAKE_GH_DIR="+f.ghState,
		"FAKE_GH_ARCHIVE="+f.archive,
		"FAKE_GH_CHECKSUMS="+f.checksums,
		"FAKE_FUGARO_DIR="+f.fugaroState,
		"FAKE_FUGARO_DOCTOR_TAG="+canaryTag,
		"XDG_CONFIG_HOME="+f.configHome,
		"XDG_STATE_HOME="+f.stateHome,
	)
	cmd.Env = append(cmd.Env, extra...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return runResult{out: out.String(), err: err}
}

func canaryLog(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// fugaroCalls is every invocation the canary made of the CLI it downloaded.
func canaryFugaroCalls(t *testing.T, f *canaryFixture) []string {
	t.Helper()
	return canaryLog(t, filepath.Join(f.fugaroState, "log"))
}

// ghCalls is every invocation the canary made of gh.
func canaryGHCalls(t *testing.T, f *canaryFixture) []string {
	t.Helper()
	return canaryLog(t, filepath.Join(f.ghState, "log"))
}

func canaryRequire(t *testing.T, r runResult) {
	t.Helper()
	if r.err != nil {
		t.Fatalf("the canary failed: %v\n%s", r.err, r.out)
	}
}

func canaryRefuse(t *testing.T, r runResult) {
	t.Helper()
	if r.err == nil {
		t.Fatalf("the canary was green when it should have been red:\n%s", r.out)
	}
}

// TestCanaryRefusesAnyProjectButTheSandbox: the canary acts on the sandbox and
// nothing else. A project config whose gcp_project is not fugaro-sandbox — the
// owner's own installation is one — is refused before anything is downloaded,
// and so is a project this machine has no config for.
func TestCanaryRefusesAnyProjectButTheSandbox(t *testing.T) {
	t.Run("another GCP project", func(t *testing.T) {
		f := newCanaryFixture(t)
		writeCanaryConfig(t, f.configHome, "sandbox", "fugaro-dev")
		r := runCanary(t, f, nil, canaryTag)
		canaryRefuse(t, r)
		if !strings.Contains(r.out, "fugaro-sandbox") {
			t.Errorf("the refusal does not name the sandbox:\n%s", r.out)
		}
		if calls := canaryGHCalls(t, f); len(calls) != 0 {
			t.Errorf("the canary called gh for a project that is not the sandbox: %v", calls)
		}
		if calls := canaryFugaroCalls(t, f); len(calls) != 0 {
			t.Errorf("the canary ran the CLI for a project that is not the sandbox: %v", calls)
		}
	})
	t.Run("no project config", func(t *testing.T) {
		f := newCanaryFixture(t)
		if err := os.Remove(filepath.Join(f.configHome, "fugaro", "projects", "sandbox.yaml")); err != nil {
			t.Fatal(err)
		}
		r := runCanary(t, f, nil, canaryTag)
		canaryRefuse(t, r)
		if calls := canaryGHCalls(t, f); len(calls) != 0 {
			t.Errorf("the canary called gh with no project config: %v", calls)
		}
	})
}

// TestCanaryNamesTheProjectOnEveryCall: every call the canary makes of the
// downloaded CLI names --project, so no call can act on whatever project a
// checkout or $FUGARO_PROJECT might otherwise select.
func TestCanaryNamesTheProjectOnEveryCall(t *testing.T) {
	f := newCanaryFixture(t)
	writeCanaryConfig(t, f.configHome, "canary-sandbox", "fugaro-sandbox")
	r := runCanary(t, f, []string{
		"FUGARO_CANARY_PROJECT=canary-sandbox",
		"FAKE_FUGARO_SHOW_STATUS=succeeded",
		"FAKE_FUGARO_SHOW_OUTCOME=ready",
	}, canaryTag)
	canaryRequire(t, r)
	calls := canaryFugaroCalls(t, f)
	if len(calls) == 0 {
		t.Fatalf("the canary made no call of the CLI:\n%s", r.out)
	}
	for _, call := range calls {
		if !strings.Contains(call, "--project canary-sandbox") {
			t.Errorf("a call does not name --project canary-sandbox: %q", call)
		}
	}
}

// TestCanaryUpdatesWithNoTerminalAndNoJSON: the update runs with stdin closed
// and no --json, so the downloaded CLI touches neither the machine's own login
// unit nor the managed gate's stand-in for a session (F33, F35).
func TestCanaryUpdatesWithNoTerminalAndNoJSON(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{
		"FAKE_FUGARO_SHOW_STATUS=succeeded",
		"FAKE_FUGARO_SHOW_OUTCOME=ready",
	}, canaryTag)
	canaryRequire(t, r)
	update := canaryCallStarting(t, canaryFugaroCalls(t, f), "update")
	if strings.Contains(update, "--json") {
		t.Errorf("the update was given --json: %q", update)
	}
	stdin, err := os.ReadFile(filepath.Join(f.fugaroState, "update-stdin"))
	if err != nil {
		t.Fatalf("the fake recorded no stdin state for update: %v", err)
	}
	if got := strings.TrimSpace(string(stdin)); got != "eof" {
		t.Errorf("the update's stdin was %q, want it closed (eof)", got)
	}
}

// TestCanaryIsRedWhenTheUpdateFailsOrTheStampIsOld: the canary is red unless
// the update exits 0 and doctor confirms the binary it ran is the tag's own
// build (doctor --json's release.tag), and it launches no run when either
// fails. The tag is the downloaded binary's build tag, not the project's
// required-CLI stamp: reading the stamp is deferred (CN1's Deferred line), so
// what doctor holds the canary to here is the archive's identity.
func TestCanaryIsRedWhenTheUpdateFailsOrTheStampIsOld(t *testing.T) {
	t.Run("the update fails", func(t *testing.T) {
		f := newCanaryFixture(t)
		r := runCanary(t, f, []string{"FAKE_FUGARO_UPDATE_STATUS=1"}, canaryTag)
		canaryRefuse(t, r)
		if calls := canaryFugaroCalls(t, f); canaryCallStarting(t, calls, "run") != "" {
			t.Errorf("a run was launched although the update failed: %v", calls)
		}
	})
	t.Run("the binary is not the tag's release", func(t *testing.T) {
		f := newCanaryFixture(t)
		r := runCanary(t, f, []string{"FAKE_FUGARO_DOCTOR_TAG=v0.11.4"}, canaryTag)
		canaryRefuse(t, r)
		if !strings.Contains(r.out, "v0.11.4") {
			t.Errorf("the refusal does not name the release doctor read:\n%s", r.out)
		}
		if calls := canaryFugaroCalls(t, f); canaryCallStarting(t, calls, "run") != "" {
			t.Errorf("a run was launched although the binary is not the tag's release: %v", calls)
		}
	})
}

// TestCanaryRefusesAnArchiveNotInTheChecksums: the download is checked against
// the release's own checksums.txt, and an archive whose sha256 is not listed is
// refused before it is extracted or run.
func TestCanaryRefusesAnArchiveNotInTheChecksums(t *testing.T) {
	f := newCanaryFixture(t)
	writeCanaryChecksums(t, f.checksums, "fugaro_"+canaryVersion+"_plan9_riscv64.tar.gz", strings.Repeat("0", 64))
	r := runCanary(t, f, nil, canaryTag)
	canaryRefuse(t, r)
	if calls := canaryFugaroCalls(t, f); len(calls) != 0 {
		t.Errorf("the CLI of an unlisted archive was run: %v", calls)
	}
}

// TestCanaryIsGreenOnlyOnAReadyRun: only the outcome ready is 0. A run that
// ended some other way is red, and its one line names the run and its status.
// A red run's pull request is closed too.
func TestCanaryIsGreenOnlyOnAReadyRun(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		f := newCanaryFixture(t)
		r := runCanary(t, f, []string{
			"FAKE_FUGARO_SHOW_STATUS=succeeded",
			"FAKE_FUGARO_SHOW_OUTCOME=ready",
			"FAKE_FUGARO_SHOW_PR=42",
		}, canaryTag)
		canaryRequire(t, r)
		brief, err := os.ReadFile(filepath.Join(f.fugaroState, "brief"))
		if err != nil {
			t.Fatalf("the run was handed no brief: %v", err)
		}
		if first := strings.SplitN(string(brief), "\n", 2)[0]; first != "# Task: release canary "+canaryTag {
			t.Errorf("the brief's first line is %q, want %q", first, "# Task: release canary "+canaryTag)
		}
		rec, err := os.ReadFile(filepath.Join(f.stateHome, "fugaro", "release-canary", canaryTag))
		if err != nil {
			t.Fatalf("no per-tag record was written: %v", err)
		}
		if got := strings.TrimSpace(string(rec)); got != "green" {
			t.Errorf("the record is %q, want green", got)
		}
	})
	t.Run("draft", func(t *testing.T) {
		f := newCanaryFixture(t)
		r := runCanary(t, f, []string{
			"FAKE_FUGARO_SHOW_STATUS=succeeded",
			"FAKE_FUGARO_SHOW_OUTCOME=draft",
			"FAKE_FUGARO_SHOW_PR=42",
		}, canaryTag)
		canaryRefuse(t, r)
		if !strings.Contains(r.out, "run-abc123") || !strings.Contains(r.out, "draft") {
			t.Errorf("the red line does not name the run and its status:\n%s", r.out)
		}
		if !canarySawCall(t, canaryGHCalls(t, f), "pr close") {
			t.Errorf("the pull request of a red run was not closed: %v", canaryGHCalls(t, f))
		}
	})
}

// TestCanaryEndsOnABootstrapDeath: a run whose execution died at bootstrap
// reads a terminal status with no outcome through `runs show`, and the wait
// ends there — red, and without touching the run again.
func TestCanaryEndsOnABootstrapDeath(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{"FAKE_FUGARO_SHOW_STATUS=infra_error"}, canaryTag)
	canaryRefuse(t, r)
	if !strings.Contains(r.out, "run-abc123") || !strings.Contains(r.out, "infra_error") {
		t.Errorf("the red line does not name the run and its status:\n%s", r.out)
	}
	if _, err := os.Stat(filepath.Join(f.fugaroState, "cancel")); !os.IsNotExist(err) {
		t.Errorf("a run that ended was cancelled anyway")
	}
}

// TestCanaryTimesOut: a run still going when the bound passes is red within the
// bound, never a hang.
func TestCanaryTimesOut(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{
		"CANARY_TIMEOUT_SECONDS=1",
		"CANARY_POLL_SECONDS=1",
		"FAKE_FUGARO_SHOW_STATUS=running",
	}, canaryTag)
	canaryRefuse(t, r)
	if !strings.Contains(r.out, "did not end within") {
		t.Errorf("the red line does not say the run outlived its bound:\n%s", r.out)
	}
}

// TestCanaryCancelsATimedOutRun: when the bound passes the canary cancels the
// run it is waiting on, rather than leaving it running on the sandbox.
func TestCanaryCancelsATimedOutRun(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{
		"CANARY_TIMEOUT_SECONDS=1",
		"CANARY_POLL_SECONDS=1",
		"FAKE_FUGARO_SHOW_STATUS=running",
	}, canaryTag)
	canaryRefuse(t, r)
	cancel, err := os.ReadFile(filepath.Join(f.fugaroState, "cancel"))
	if err != nil {
		t.Fatalf("the timed-out run was not cancelled: %v", err)
	}
	if !strings.Contains(string(cancel), "run-abc123") {
		t.Errorf("cancel did not name the run: %q", string(cancel))
	}
	if strings.Contains(string(cancel), "--repo") {
		t.Errorf("fugaro cancel takes no --repo: %q", string(cancel))
	}
}

// TestCanaryPassesNoTotalTimeout: the run takes its bound from the rehearsal
// repository's own timeouts.total, so the launch carries no --total-timeout
// (CLAUDE.md).
func TestCanaryPassesNoTotalTimeout(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{
		"FAKE_FUGARO_SHOW_STATUS=succeeded",
		"FAKE_FUGARO_SHOW_OUTCOME=ready",
	}, canaryTag)
	canaryRequire(t, r)
	launch := canaryCallStarting(t, canaryFugaroCalls(t, f), "run")
	if launch == "" {
		t.Fatalf("the canary launched no run:\n%s", r.out)
	}
	if strings.Contains(launch, "--total-timeout") {
		t.Errorf("the launch carries --total-timeout: %q", launch)
	}
}

// TestCanaryClosesItsPullRequest: the run's pull request is closed either way,
// so the rehearsal repository is left clean whether the canary is red or green.
func TestCanaryClosesItsPullRequest(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{
		"FAKE_FUGARO_SHOW_STATUS=succeeded",
		"FAKE_FUGARO_SHOW_OUTCOME=ready",
		"FAKE_FUGARO_SHOW_PR=42",
	}, canaryTag)
	canaryRequire(t, r)
	closeLine := canaryCallStarting(t, canaryGHCalls(t, f), "pr close")
	want := "pr close 42 -R dimipaun/fugaro-rehearsal --delete-branch"
	if closeLine != want {
		t.Errorf("the pull request was closed with %q, want %q", closeLine, want)
	}
}

// TestCanaryReusesAGreenRecord: a tag already canaried green is not downloaded
// or run again — a rerun of verify-release.sh costs nothing.
func TestCanaryReusesAGreenRecord(t *testing.T) {
	f := newCanaryFixture(t)
	writeCanaryFile(t, filepath.Join(f.stateHome, "fugaro", "release-canary", canaryTag), "green\n", 0o644)
	r := runCanary(t, f, nil, canaryTag)
	canaryRequire(t, r)
	if calls := canaryGHCalls(t, f); len(calls) != 0 {
		t.Errorf("a green record still downloaded the release: %v", calls)
	}
	if calls := canaryFugaroCalls(t, f); len(calls) != 0 {
		t.Errorf("a green record still ran the CLI: %v", calls)
	}
}

// TestCanaryKeepsTheLogItNames: the red line's log outlives the canary.
func TestCanaryKeepsTheLogItNames(t *testing.T) {
	f := newCanaryFixture(t)
	r := runCanary(t, f, []string{"FAKE_FUGARO_UPDATE_STATUS=1"}, canaryTag)
	canaryRefuse(t, r)
	log := filepath.Join(f.stateHome, "fugaro", "release-canary", canaryTag+".logs", "update.out")
	if !strings.Contains(r.out, log) {
		t.Fatalf("the red line does not name %s:\n%s", log, r.out)
	}
	if b, err := os.ReadFile(log); err != nil || !strings.Contains(string(b), "fake update output") {
		t.Errorf("the named log did not survive: %q, %v", b, err)
	}
}

// TestCanaryBoundsEveryCall: a call that stalls ends the canary's wait for it.
// The update alone is left running: killing it can cut Terraform mid-apply.
func TestCanaryBoundsEveryCall(t *testing.T) {
	for _, stall := range []string{"gh download", "update", "doctor", "gh clone", "run", "cancel", "gh close"} {
		t.Run(stall, func(t *testing.T) {
			t.Parallel()
			f := newCanaryFixture(t)
			env := []string{
				"FAKE_STALL=" + stall,
				"CANARY_UPDATE_TIMEOUT_SECONDS=2",
				"CANARY_CALL_TIMEOUT_SECONDS=2",
				"CANARY_TIMEOUT_SECONDS=1",
				"CANARY_POLL_SECONDS=1",
				"FAKE_FUGARO_SHOW_PR=42",
			}
			if stall == "gh close" {
				env = append(env, "FAKE_FUGARO_SHOW_OUTCOME=ready")
			}
			start := time.Now()
			r := runCanary(t, f, env, canaryTag)
			pid := 0
			if b, err := os.ReadFile(filepath.Join(f.fugaroState, "stalled-pid")); err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			}
			if pid > 0 {
				defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
			}
			if took := time.Since(start); took > 30*time.Second {
				t.Fatalf("the canary waited %s for a stalled call:\n%s", took, r.out)
			}
			// A pull request that would not close is a warning on a green run.
			if stall == "gh close" {
				canaryRequire(t, r)
				return
			}
			canaryRefuse(t, r)
			if stall == "update" {
				if !strings.Contains(r.out, "NOT killed") {
					t.Errorf("the red line does not say the update was left running:\n%s", r.out)
				}
				if pid == 0 || syscall.Kill(pid, 0) != nil {
					t.Errorf("the update was killed")
				}
			} else if pid > 0 && syscall.Kill(pid, 0) == nil {
				t.Errorf("the stalled %s was not killed", stall)
			}
		})
	}
}

// canaryCallStarting returns the first logged call that begins with cmd, or "".
func canaryCallStarting(t *testing.T, calls []string, cmd string) string {
	t.Helper()
	for _, call := range calls {
		if call == cmd || strings.HasPrefix(call, cmd+" ") {
			return call
		}
	}
	return ""
}

func canarySawCall(t *testing.T, calls []string, cmd string) bool {
	t.Helper()
	return canaryCallStarting(t, calls, cmd) != ""
}

// runCanaryCmd runs a setup command, failing the test if it does.
func runCanaryCmd(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

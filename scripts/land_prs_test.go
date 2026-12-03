package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestLandPRsScript runs scripts/land-prs_test.sh, which drives
// scripts/land-prs.sh against a fake `gh` on PATH: no case reaches GitHub, no
// pull request is merged and no branch is deleted, and the fake counts the
// calls it is given so a case can say what the script did and did not do. The
// test needs python3 beside bash, because the script reads gh's JSON with it.
func TestLandPRsScript(t *testing.T) {
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	cmd := exec.Command("bash", filepath.Join(testutil.ModuleRoot(), "scripts", "land-prs_test.sh"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("land-prs_test.sh: %v\n%s", err, out)
	}
}

// TestLandPRsRunsTheBatchCheck: a merged batch ends with scripts/batch-check.sh,
// not the census alone, so the packages the batch's range reaches are tested in
// the merged tree. The fake gh merges one pull request, the fakes from
// batch_check_test.go stand in for git and go, and no case reaches GitHub or
// builds anything.
func TestLandPRsRunsTheBatchCheck(t *testing.T) {
	requireTools(t, "bash", "mktemp", "python3")

	f := newScriptFakes(t)
	writeFile(t, filepath.Join(f.state, "packages"), "./internal/cli\n")
	writeExec(t, filepath.Join(f.bin, "gh"), `#!/usr/bin/env bash
set -Eeuo pipefail
dir=${FAKE_GH_DIR:?}
printf '%s\n' "$*" >>"$dir/ghcalls"
case "${1:-} ${2:-}" in
"pr view")
  printf '{"state":"OPEN","isDraft":false,"mergeable":"MERGEABLE","title":"the one","headRefOid":"oid-11","baseRefName":"main"}\n'
  ;;
"pr merge")
  printf 'Squashed and merged pull request #%s\n' "${3:-}"
  ;;
*)
  printf 'fake gh: unsupported: %s\n' "$*" >&2
  exit 1
  ;;
esac
`)

	script := filepath.Join(testutil.ModuleRoot(), "scripts", "land-prs.sh")
	cmd := exec.Command("bash", script, "11")
	cmd.Env = envWithoutAgentMarkers(os.Environ())
	cmd.Env = append(cmd.Env,
		"PATH="+f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_GIT_DIR="+f.state,
		"FAKE_GO_DIR="+f.state,
		"FAKE_GH_DIR="+f.state,
		"LAND_PRS_POLL_SLEEP_SECONDS=0",
	)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("land-prs.sh: %v\n%s", err, out)
		}
		code = exit.ExitCode()
	}
	if code != 0 {
		t.Fatalf("land-prs.sh exited %d:\n%s", code, out)
	}
	if !strings.Contains(string(out), "merged 1 of 1") {
		t.Errorf("the pull request was not merged:\n%s", out)
	}
	gocalls := f.calls(t, "gocalls")
	for _, want := range []string{
		"run ./scripts/ci-affected --base base-sha",
		"test -timeout 40m ./internal/cli",
	} {
		if !strings.Contains(gocalls, want) {
			t.Errorf("land-prs.sh did not run the batch check's %q:\n%s", want, gocalls)
		}
	}
	if !strings.Contains(string(out), "batch-check: ok") {
		t.Errorf("the batch check's result is not printed:\n%s", out)
	}
}

// envWithoutAgentMarkers drops the markers that make land-prs.sh refuse a
// coding agent's session, so a case measures the script and not the session the
// suite was started in.
func envWithoutAgentMarkers(env []string) []string {
	markers := map[string]bool{
		"CLAUDECODE": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_REMOTE": true,
		"CURSOR_AGENT": true, "AI_AGENT": true, "CLAUDE_CODE_SSE_PORT": true,
	}
	out := env[:0:0]
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if !markers[name] {
			out = append(out, e)
		}
	}
	return out
}

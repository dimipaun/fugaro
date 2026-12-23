package cli

//fugaro:labels exec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
)

// claudeDownloads is a fake downloads host: it serves the release's Claude Code
// at whatever path the upgrader asks for, and records what it was asked for.
type claudeDownloads struct {
	*httptest.Server
	body []byte

	mu       sync.Mutex
	requests []string
	status   int
}

func newClaudeDownloads(t *testing.T, body []byte) *claudeDownloads {
	t.Helper()
	h := &claudeDownloads{body: body}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.mu.Lock()
		h.requests = append(h.requests, req.URL.Path)
		status := h.status
		h.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		w.Write(h.body)
	}))
	t.Cleanup(h.Server.Close)
	t.Cleanup(selfupgrade.PointClaudeAtForTest(h.Server.URL + "/"))
	return h
}

// refuse makes every later request fail, as a host that cannot serve the
// build does.
func (h *claudeDownloads) refuse(code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = code
}

func (h *claudeDownloads) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.requests)
}

func (h *claudeDownloads) paths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.requests...)
}

// claudeBuild is the payload a release's Claude Code is, and its digest: the
// release's own pin is what the upgrader checks it against, so a test stands
// its own digest in for the pin (selfupgrade.PointClaudePinAtForTest).
func claudeBuild(t *testing.T) ([]byte, string) {
	t.Helper()
	body := []byte("#!/bin/sh\necho '" + selfupgrade.ClaudeVersion + " (Claude Code)'\n")
	sum := sha256.Sum256(body)
	got := hex.EncodeToString(sum[:])
	t.Cleanup(selfupgrade.PointClaudePinAtForTest(got))
	return body, got
}

// imageClaude is the claude an image carries: a stub on the PATH reporting
// version, which is the one the run finds there. It is what every image built
// before the release's pin holds, and what a run on one has to leave behind.
func imageClaude(t *testing.T, version string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, selfupgrade.ClaudeName),
		[]byte("#!/bin/sh\necho '"+version+" (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// captureDeps installs the execRun hook and restores it when the test ends: it
// is what the run handed the runner, so a test reads the installs an exec made
// rather than watching a run.
func captureDeps(t *testing.T) *runner.Deps {
	t.Helper()
	old := execRun
	got := new(runner.Deps)
	execRun = func(ctx context.Context, d runner.Deps) (*runstore.Record, error) {
		*got = d
		return old(ctx, d)
	}
	t.Cleanup(func() { execRun = old })
	return got
}

// TestExecUpgradesClaude: a run on an image whose claude is older than the
// release's pin fetches the pin before any stage runs, and the directory it
// installed goes first on the agent's PATH (D3466). Without that, the stage
// would run the image's own claude, the stub standing there for it.
func TestExecUpgradesClaude(t *testing.T) {
	body, sum := claudeBuild(t)
	host := newClaudeDownloads(t, body)
	imageClaude(t, "2.0.0")
	spec := stampedSpec()
	spec.CLIVersion = ""
	bucket, _ := cloudTask(t, Version, func(ctx context.Context, store *runstore.Store) error {
		return store.WriteTask(ctx, spec)
	})
	deps := captureDeps(t)

	out, errOut, err := execute(t, cloudExecArgs(t, bucket)...)
	if deps.ClaudeDir == "" {
		t.Fatalf("the run kept the image's claude found on the PATH: err = %v", err)
	}
	got, rerr := os.ReadFile(filepath.Join(deps.ClaudeDir, selfupgrade.ClaudeName))
	if rerr != nil || !bytes.Equal(got, body) {
		t.Fatalf("the install holds %q, %v; want the fetched release", got, rerr)
	}
	if deps.ClaudeSum != sum {
		t.Fatalf("the install's checksum is %q, want %q", deps.ClaudeSum, sum)
	}
	first := strings.SplitN(deps.PathPrepend, string(os.PathListSeparator), 2)[0]
	if first != deps.ClaudeDir {
		t.Fatalf("the agent's PATH starts with %q, not the release's claude %s", first, deps.ClaudeDir)
	}
	// Named outright: a stage with no fence would resolve a bare "claude" on
	// the runner's own PATH, which holds the image's old one.
	if a, ok := deps.Agent.(agent.Claude); !ok || a.Bin != filepath.Join(deps.ClaudeDir, selfupgrade.ClaudeName) {
		t.Fatalf("the agent starts %#v, not the release's claude", deps.Agent)
	}
	want := "/" + selfupgrade.ClaudeVersion + "/linux-"
	if got := host.paths(); len(got) != 1 || !strings.HasPrefix(got[0], want) {
		t.Fatalf("fetched %v, want one build under %s", got, want)
	}
	// The upgrade is what a run on an older image logs, with its seconds
	// (check 961).
	if !strings.Contains(errOut, "claude: upgraded to the release's pin") || !strings.Contains(errOut, selfupgrade.ClaudeVersion) {
		t.Fatalf("the upgrade is not in the run's log:\n%s\nstdout:\n%s", errOut, out)
	}
}

// TestExecFailsOnUnfetchableClaude: a build that cannot be fetched ends the run
// in one line naming the version, recorded on the run so it is visible rather
// than lost, exactly as a failed fugaro upgrade does (D3443).
func TestExecFailsOnUnfetchableClaude(t *testing.T) {
	body, _ := claudeBuild(t)
	host := newClaudeDownloads(t, body)
	host.refuse(http.StatusInternalServerError)
	imageClaude(t, "2.0.0")
	spec := stampedSpec()
	spec.CLIVersion = ""
	bucket, store := cloudTask(t, Version, func(ctx context.Context, store *runstore.Store) error {
		return store.WriteTask(ctx, spec)
	})

	_, _, err := execute(t, cloudExecArgs(t, bucket)...)
	if ExitCode(err) != ExitRemoteError || err == nil {
		t.Fatalf("err = %v (exit %d)", err, ExitCode(err))
	}
	msg := err.Error()
	if strings.Contains(msg, "\n") || len(msg) > 140 || !strings.Contains(msg, selfupgrade.ClaudeVersion) {
		t.Fatalf("the failure is not one line naming the version: %q", msg)
	}
	rec, rerr := store.ReadRecord(context.Background())
	if rerr != nil {
		t.Fatal(rerr)
	}
	if rec.Status != runstore.StatusInfraError || rec.Reason != msg {
		t.Fatalf("record = %+v: the run was not recorded with the claude upgrade's own line", rec)
	}
}

// TestLocalExecKeepsClaude: `--task-file` is a person's own machine and their
// own claude. Nothing is fetched there, however old it is, and no directory the
// run did not choose goes first on the PATH.
func TestLocalExecKeepsClaude(t *testing.T) {
	body, _ := claudeBuild(t)
	host := newClaudeDownloads(t, body)
	imageClaude(t, "2.0.0")
	deps := captureDeps(t)

	_, _, _ = localExec(t, nil)
	if deps.Store == nil {
		t.Fatal("the local run never reached the runner")
	}
	if got := host.count(); got != 0 {
		t.Fatalf("%d requests from a local invocation, want none", got)
	}
	if deps.ClaudeDir != "" {
		t.Fatalf("a local run put %s first on the PATH", deps.ClaudeDir)
	}
}

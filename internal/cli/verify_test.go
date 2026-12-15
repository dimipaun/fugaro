package cli

//fugaro:labels verify

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

func TestVerifyNeedsStateDir(t *testing.T) {
	t.Setenv("FUGARO_STATE_DIR", "")
	_, _, err := execute(t, "verify", "build")
	if err == nil || !strings.Contains(err.Error(), "FUGARO_STATE_DIR") {
		t.Fatalf("err = %v", err)
	}
}

func TestVerifyExitCodes(t *testing.T) {
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, map[string]string{"README.md": "x\n"})
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repo)
	state := t.TempDir()
	if err := verify.WriteSettings(state, verify.Settings{RepoDir: repo, Build: "true", Test: "false"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_STATE_DIR", state)
	if _, _, err := execute(t, "verify", "build"); err != nil {
		t.Fatalf("passing build: %v", err)
	}
	_, stderr, err := execute(t, "verify", "test")
	if ExitCode(err) != ExitUserError || !strings.Contains(stderr, "FAILED") {
		t.Fatalf("failing test: exit %d stderr %q", ExitCode(err), stderr)
	}
}

// TestVerifyLintIsAValidArg: "lint" is accepted (it was refused before the
// check gate, Task 11), and runs Settings.Lint.
func TestVerifyLintIsAValidArg(t *testing.T) {
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, map[string]string{"README.md": "x\n"})
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repo)
	state := t.TempDir()
	if err := verify.WriteSettings(state, verify.Settings{RepoDir: repo, Build: "true", Test: "true", Lint: "false"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_STATE_DIR", state)
	_, stderr, err := execute(t, "verify", "lint")
	if ExitCode(err) != ExitUserError || !strings.Contains(stderr, "FAILED") {
		t.Fatalf("failing lint: exit %d stderr %q", ExitCode(err), stderr)
	}
	if _, _, err := execute(t, "verify", "bogus"); err == nil {
		t.Fatal("want an error for an invalid verify argument")
	}
}

// TestVerifyWithoutTheSocketRunsInProcess: with no socket named, the verify
// runs in this process and writes its own record, as it always did.
func TestVerifyWithoutTheSocketRunsInProcess(t *testing.T) {
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, map[string]string{"README.md": "x\n"})
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repo)
	state := t.TempDir()
	if err := verify.WriteSettings(state, verify.Settings{RepoDir: repo, Build: "true", Test: "true"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_STATE_DIR", state)
	t.Setenv(verify.SocketEnv, "")
	if _, _, err := execute(t, "verify", "build"); err != nil {
		t.Fatal(err)
	}
	if recs, err := verify.Records(state); err != nil || len(recs) != 1 {
		t.Fatalf("records %v, err %v", recs, err)
	}
}

// TestVerifyWithTheSocketAsksTheRunner: the CLI sends only the kind and the
// flags, prints what comes back and exits on its verdict, and writes no record.
func TestVerifyWithTheSocketAsksTheRunner(t *testing.T) {
	dir, err := os.MkdirTemp("", "vc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "v.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan verify.Request, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var q verify.Request
		_ = json.NewDecoder(c).Decode(&q)
		got <- q
		_ = json.NewEncoder(c).Encode(verify.Response{Output: "out\n", Summary: "test FAILED", Passed: false})
	}()
	state := t.TempDir()
	t.Setenv("FUGARO_STATE_DIR", state)
	t.Setenv(verify.SocketEnv, sock)
	stdout, stderr, err := execute(t, "verify", "test", "--rerun-failed", "--shard", "a, b")
	if ExitCode(err) != ExitUserError || stdout != "out\n" || !strings.Contains(stderr, "test FAILED") {
		t.Fatalf("exit %d stdout %q stderr %q", ExitCode(err), stdout, stderr)
	}
	if q := <-got; q.Kind != verify.KindTest || !q.Rerun || q.Final || !slices.Equal(q.Shard, []string{"a", "b"}) {
		t.Fatalf("request = %+v", q)
	}
	if recs, _ := verify.Records(state); len(recs) != 0 {
		t.Fatalf("the CLI wrote %d records of its own", len(recs))
	}
}

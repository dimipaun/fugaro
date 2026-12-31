package cli

//fugaro:labels project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const leftAurora = "left aurora on this machine; your role and stored token stay in the project\n"

// machineState is every file of the config home and of the cache.
func machineState(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, env := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		if dir := os.Getenv(env); dir == "" {
			t.Fatalf("%s is not set", env)
		} else if _, err := os.Stat(dir); err == nil {
			b.WriteString(env + "\n" + snapshotTree(t, dir))
		} else {
			b.WriteString(env + "\n")
		}
	}
	return b.String()
}

func leaveAurora(t *testing.T) string {
	t.Helper()
	out, errOut, err := execute(t, "project", "leave", "aurora")
	if err != nil {
		t.Fatalf("leave: %v\n%s", err, errOut)
	}
	return out
}

func trustRecorded(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "state", "token-projects", "proj-1234"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestLeaveUndoesAJoin(t *testing.T) {
	joinRig(t)
	before := machineState(t)
	joinAurora(t)
	if _, errOut, err := execute(t, "watch", "--once"); err != nil {
		t.Fatalf("watch: %v\n%s", err, errOut)
	}
	// Only a real bucket fills the run cache, so the fixture's does not.
	runs := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "fugaro", "runs", "aurora")
	if err := os.MkdirAll(runs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runs, "run.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := leaveAurora(t); out != leftAurora {
		t.Errorf("out = %q", out)
	}
	if after := machineState(t); after != before {
		t.Errorf("the files changed from:\n%s\nto:\n%s", before, after)
	}
}

func TestLeaveKeepsAnotherDefault(t *testing.T) {
	joinRig(t)
	writeProject(t, "beta", "beta-proj")
	joinAurora(t)
	leaveAurora(t)
	wantDefault(t, "beta")
	if trustRecorded(t) {
		t.Error("the trust record stayed")
	}
}

func TestLeaveKeepsATrustAnotherProjectNeeds(t *testing.T) {
	joinRig(t)
	writeProject(t, "beta", "proj-1234")
	joinAurora(t)
	leaveAurora(t)
	if !trustRecorded(t) {
		t.Error("beta's trust record was removed")
	}
}

func TestLeaveRefusesALocalProject(t *testing.T) {
	for name, setUp := range map[string]func(t *testing.T, path string){
		"set up":            func(t *testing.T, _ string) { writeProject(t, "aurora", "proj-1234") },
		"joined and set up": func(t *testing.T, _ string) { joinAurora(t); writeProject(t, "aurora", "proj-1234") },
		"unreadable": func(t *testing.T, path string) {
			joinAurora(t)
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"a link to nothing": func(t *testing.T, path string) {
			joinAurora(t)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".gone", path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			joinRig(t)
			path, err := localcfg.ProjectPath(os.Getenv, "aurora")
			if err != nil {
				t.Fatal(err)
			}
			setUp(t, path)
			// The walk cannot read a link or a directory in a file's place.
			state := func() string {
				if fi, err := os.Lstat(path); err != nil {
					t.Fatal(err)
				} else if !fi.Mode().IsRegular() {
					return snapshotTree(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "state"))
				}
				return machineState(t)
			}
			before := state()
			out, _, err := execute(t, "project", "leave", "aurora")
			if err == nil || ExitCode(err) != ExitUserError || out != "" || !strings.Contains(err.Error(), path) {
				t.Fatalf("out %q, err = %v, want a refusal naming %s", out, err, path)
			}
			if after := state(); after != before {
				t.Errorf("the files changed from:\n%s\nto:\n%s", before, after)
			}
		})
	}
}

func TestLeaveWhatIsNotJoined(t *testing.T) {
	joinRig(t)
	if out := leaveAurora(t); out != "aurora is not joined here\n" {
		t.Errorf("out = %q", out)
	}
	if _, _, err := execute(t, "project", "leave", "../aurora"); err == nil || ExitCode(err) != ExitUserError {
		t.Errorf("a path for a name: %v", err)
	}
}

func TestLeaveRefusedInAnAgentSession(t *testing.T) {
	joinRig(t)
	joinAurora(t)
	before := machineState(t)
	t.Setenv("CLAUDECODE", "1")
	out, _, err := execute(t, "project", "leave", "aurora")
	if err == nil || ExitCode(err) != ExitUserError || out != "" || !strings.Contains(err.Error(), "agent's session") {
		t.Fatalf("out %q, err = %v, want a refusal", out, err)
	}
	if after := machineState(t); after != before {
		t.Errorf("the files changed from:\n%s\nto:\n%s", before, after)
	}
}

// A join writes nothing in the projects directory, so a leave deletes nothing
// there: what is left of a config removed by hand is the owner's.
func TestLeaveKeepsSettingsFilesAndBackups(t *testing.T) {
	joinRig(t)
	joinAurora(t)
	path, err := localcfg.ProjectPath(os.Getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"aurora.repos.yaml", "aurora.layer.yaml", "aurora.local.yaml", "aurora.pending.json", "aurora.yaml.bak-20260101T000000Z"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("kept "+f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshotTree(t, dir)
	if out := leaveAurora(t); out != leftAurora {
		t.Errorf("out = %q", out)
	}
	if after := snapshotTree(t, dir); after != before {
		t.Errorf("the files changed from:\n%s\nto:\n%s", before, after)
	}
}

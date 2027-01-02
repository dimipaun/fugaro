package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// withQueuedCopy adds a queued item to a node, approved as its running one is:
// of the two, only the queued one needs another approval after a move.
func withQueuedCopy(t *testing.T, doc string) string {
	t.Helper()
	s, err := orchestrator.DecodeState([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	w := s.WorkItems[0]
	w.ID, w.Phase, w.RunID, w.Attempts = "wi-2", orchestrator.PhaseQueued, "", 0
	s.WorkItems = append(s.WorkItems, w)
	// As the release behind wrote it.
	s.SchemaVersion = orchestrator.HeldSchemaVersion
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// An installation of the release before #7364 has one queue. The update moves
// it to the person who ran it, with a run of it in flight, and leaves a named
// orchestrator and the shared backlog alone.
func TestUpdateMovesTheProjectsQueue(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	state := func(id, doc string) {
		t.Helper()
		path, err := orchestrator.PathState(id)
		if err != nil {
			t.Fatal(err)
		}
		r.db.Set(path, json.RawMessage(strings.Replace(doc, `"agent_id":"aurora"`, `"agent_id":"`+id+`"`, 1)))
	}
	old := withQueuedCopy(t, residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun}))
	state(orchestratorTestProject, old)
	// Another approval: the same one in both would be a cut-off move's copy.
	state(namedOrchestratorID, residentNode(t, orchestratorTestNow.Add(-time.Hour), [2]string{"wi-1", residentLaunchRun}))

	out := convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"})

	const mine = orchestratorTestProject + "~test-example-com"
	if !strings.Contains(out, "moved 2 item(s) from the project's old queue to yours ("+mine+")") ||
		!strings.Contains(out, "1 of them were approved by somebody else") {
		t.Errorf("the update does not say what moved:\n%s", out)
	}
	tree := objectOf(t, orchestratorSubtree(t, r.db))
	node := func(id string) map[string]any { n, _ := tree[id].(map[string]any); return n }
	if node(orchestratorTestProject)["state"] != nil {
		t.Error("the old queue still stands")
	}
	if node(namedOrchestratorID)["state"] == nil {
		t.Error("the named orchestrator's queue moved")
	}
	raw, _ := json.Marshal(node(mine)["state"])
	s, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("the moved queue does not read: %v\n%s", err, raw)
	}
	if w, ok := s.Item("wi-1"); !ok || w.RunID != residentLaunchRun || w.Approved == nil || w.Approved.By != "owner" || len(s.Intents) != 1 {
		t.Errorf("the item, its run or its approval did not move whole: %+v", s)
	}
	// The same update allows the state's newest version and leaves the queue's own.
	if got := fmt.Sprint(r.db.Value(orchestrator.RaisedPath)); got != fmt.Sprint(orchestrator.SchemaVersion) || s.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Errorf("the version allowed is %s and the queue's is %d", got, s.SchemaVersion)
	}
}

// Another person's update died after it copied the queue: this one finishes that
// move, and says where the work is.
func TestUpdateFinishesAnotherPersonsMove(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	const theirs = orchestratorTestProject + "~them-example-com"
	old := withQueuedCopy(t, residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun}))
	for _, id := range []string{orchestratorTestProject, theirs} {
		path, err := orchestrator.PathState(id)
		if err != nil {
			t.Fatal(err)
		}
		r.db.Set(path, json.RawMessage(strings.Replace(old, `"agent_id":"aurora"`, `"agent_id":"`+id+`"`, 1)))
	}

	out := convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"})

	if !strings.Contains(out, "moved 2 item(s) from the project's old queue to "+theirs+", where an earlier update was moving them") {
		t.Errorf("the update does not say where the queue went:\n%s", out)
	}
	if !strings.Contains(out, "1 of them wait: somebody else approved them, so that queue's owner must approve them again") {
		t.Errorf("the update does not say that the item waits:\n%s", out)
	}
	tree := objectOf(t, orchestratorSubtree(t, r.db))
	for id, want := range map[string]bool{orchestratorTestProject: false, theirs: true, orchestratorTestProject + "~test-example-com": false} {
		node, _ := tree[id].(map[string]any)
		if got := node["state"] != nil; got != want {
			t.Errorf("%s has a queue: %v, want %v", id, got, want)
		}
	}
}

// With no user and no global git email, the update writes the Google login as the
// user and moves the queue to it in the same run. It never replaces an identity,
// and one it cannot settle is a warning.
func TestUpdateSettlesWhoseQueueItMoves(t *testing.T) {
	login := func(email string, err error) func(context.Context, *localcfg.Config) (string, error) {
		return func(context.Context, *localcfg.Config) (string, error) { return email, err }
	}
	for name, tc := range map[string]struct {
		user, global string
		login        func(context.Context, *localcfg.Config) (string, error)
		included     bool // the global email is in a file the global config includes
		readOnly     bool
		args         []string
		wantUser     string // the file's user afterwards
		moved        string // whose queue the item is in, "" while it stays
		says         string
	}{
		"nobody": {login: login("me@example.com", nil), wantUser: "me@example.com", moved: "me@example.com",
			says: "user: me@example.com is now in "},
		"a user":            {user: "set@example.com", login: login("me@example.com", nil), wantUser: "set@example.com", moved: "set@example.com"},
		"a global email":    {global: "git@example.com", login: login("me@example.com", nil), moved: "git@example.com"},
		"an included email": {global: "git@example.com", included: true, login: login("me@example.com", nil), moved: "git@example.com"},
		"a service account": {login: login("", errServiceAccount), says: "the credentials are a service account's"},
		"a failed read":     {login: login("", errors.New("asking who you are: 503")), says: "asking who you are: 503"},
		"a failed write":    {login: login("me@example.com", nil), readOnly: true, says: "no user was written to "},
		"plan only": {login: login("me@example.com", nil), args: []string{"--plan-only"},
			says: "user: me@example.com would be written to "},
	} {
		t.Run(name, func(t *testing.T) {
			r := newConvergeRig(t, v3Node(nil))
			path, err := orchestrator.PathState(orchestratorTestProject)
			if err != nil {
				t.Fatal(err)
			}
			r.db.Set(path, json.RawMessage(residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun})))
			currentRelease(t)
			fakeTerminal(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
			if tc.global != "" {
				file := ".gitconfig"
				if tc.included {
					file = "me"
					if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[include]\n\tpath = me\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(home, file), []byte("[user]\n\temail = "+tc.global+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
			raw, err := os.ReadFile(cfg)
			if err != nil {
				t.Fatal(err)
			}
			line := ""
			if tc.user != "" {
				line = "user: " + tc.user + "\n"
			}
			if err := os.WriteFile(cfg, []byte(strings.Replace(string(raw), "user: test@example.com\n", line, 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			// The rig's gate asks who is signed in too, with no deadline, and
			// restores this seam (isolateGateCredentials).
			asked := 0
			authenticatedUser = func(ctx context.Context, lc *localcfg.Config) (string, error) {
				if _, ok := ctx.Deadline(); !ok {
					return managedGateUser, nil
				}
				asked++
				if tc.readOnly {
					dir := filepath.Dir(cfg)
					t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
					if err := os.Chmod(dir, 0o500); err != nil {
						t.Error(err)
					}
				}
				return tc.login(ctx, lc)
			}

			out, errOut, err := executeStdin(t, "aurora\n", append([]string{"update"}, tc.args...)...)
			out += errOut
			if err != nil {
				t.Fatalf("the update stopped: %v\n%s", err, out)
			}
			if known := tc.user != "" || tc.global != ""; known == (asked > 0) {
				t.Errorf("the update asked who is signed in %d times", asked)
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("the update does not say %q:\n%s", tc.says, out)
			}
			if tc.moved == "" && len(tc.args) == 0 && !strings.Contains(out, "cannot tell whose queue to use") {
				t.Errorf("the update does not warn that the queue stays:\n%s", out)
			}
			held, err := localcfg.Load(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if held.User != tc.wantUser {
				t.Errorf("the file's user is %q, want %q", held.User, tc.wantUser)
			}
			tree := objectOf(t, orchestratorSubtree(t, r.db))
			state := func(id string) any { n, _ := tree[id].(map[string]any); return n["state"] }
			if left := state(orchestratorTestProject) != nil; left != (tc.moved == "") {
				t.Errorf("the old queue still stands: %v, want %v", left, tc.moved == "")
			}
			if tc.moved != "" {
				id, err := orchestrator.PersonalOrchestratorID(orchestratorTestProject, tc.moved)
				if err != nil {
					t.Fatal(err)
				}
				if state(id) == nil {
					t.Errorf("the queue did not move to %s:\n%s", id, out)
				}
			}
		})
	}
}

// A session in a checkout and the login unit in none name one queue, whatever
// the global config includes for that checkout alone.
func TestQueuePersonIsTheSameInEveryCheckout(t *testing.T) {
	testutil.IsolateGit(t)
	home, repo := t.TempDir(), t.TempDir()
	testutil.Git(t, repo, "init", "-q")
	testutil.WriteFiles(t, home, map[string]string{
		"config": "[user]\n\temail = me@example.com\n[includeIf \"gitdir:**\"]\n\tpath = work\n",
		"work":   "[user]\n\temail = work@example.com\n",
	})
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "config"))
	t.Chdir(repo)
	for _, dir := range []string{"", filepath.Join(repo, ".git")} {
		if dir != "" {
			t.Setenv("GIT_DIR", dir)
		}
		if me, err := queuePerson(t.Context(), &localcfg.Config{}); err != nil || me != "me@example.com" {
			t.Errorf("GIT_DIR %q: the queue is %q, %v; want me@example.com", dir, me, err)
		}
	}
}

// The file keeps its comments and other keys, and an edit made while Google
// answered is not replaced.
func TestSettlingTheUserKeepsTheFile(t *testing.T) {
	r := newInitRig(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	old := authenticatedUser
	t.Cleanup(func() { authenticatedUser = old })
	without := "# kept by hand\n" + strings.Replace(initConfig, "user: test@example.com\n", "", 1)
	for held, want := range map[string]string{"": "me@example.com", "user: late@example.com\n": "late@example.com"} {
		if err := os.WriteFile(r.cfg, []byte(without), 0o600); err != nil {
			t.Fatal(err)
		}
		e := rigEngine(t, r, &initOptions{door: updateDoor.name})
		e.lc.Budget = &localcfg.Budget{RTDBURL: "http://127.0.0.1:1"}
		authenticatedUser = func(context.Context, *localcfg.Config) (string, error) {
			return "me@example.com", os.WriteFile(r.cfg, []byte(without+held), 0o600)
		}
		e.settleQueuePerson(t.Context())
		joined := string(readJoined(t, r.cfg))
		if e.lc.User != want || !strings.HasPrefix(joined, without) || !strings.HasSuffix(joined, "user: "+want+"\n") {
			t.Errorf("the run's user is %q, want %q, and the file:\n%s", e.lc.User, want, joined)
		}
		if err := os.RemoveAll(localcfg.LocalHalfPath(r.cfg)); err != nil {
			t.Fatal(err)
		}
	}
}

package cli

//fugaro:labels update,access

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const nonAdmin = "user:me@example.com"

// nonAdminRig is a released fugaro at a teammate's machine: the stored role is
// operator and the fake grants nothing on the state bucket.
func nonAdminRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := userPairRig(t, userPairLists{}, userStored(t, nonAdmin, accesslib.RoleOperator, "project"))
	// The fixture underneath grants it; a teammate holds nothing there.
	r.gcs.SetHeldPermissions(initStateBucket)
	userPairAs(t, nonAdmin)
	releaseUpdate(t)
	unitHome(t)
	fakeUnitService(t)
	t.Chdir(t.TempDir())
	return r, db
}

// publishedOnly leaves the machine with no local config, in a checkout of a
// project whose config is published.
func publishedOnly(t *testing.T, r *initRig) {
	t.Helper()
	published, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	os.Unsetenv("FUGARO_CONFIG")
	old := sharedFetch
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		c := *published
		return &c, "", nil
	}
	t.Cleanup(func() { sharedFetch = old })
	t.Chdir(repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", initProjectName, "")+"gcp_project: "+initProject+"\n"))
}

func nothingWritten(t *testing.T, r *initRig, db *gcpfake.RTDB, before any, seeded int) {
	t.Helper()
	if calls := r.calls(t); len(calls) != 0 {
		t.Errorf("terraform ran: %q", calls)
	}
	for _, rq := range r.gcs.Requests()[seeded:] {
		if rq.Method != "GET" {
			t.Errorf("Cloud Storage was written: %s %s", rq.Method, rq.Path)
		}
	}
	if after := db.Value("/"); !reflect.DeepEqual(before, after) {
		t.Errorf("the database changed:\n%v\n%v", before, after)
	}
}

func saysMachineOnly(out string) bool {
	return strings.Contains(out, "this machine only") && strings.Contains(out, nonAdmin) &&
		strings.Contains(out, "operator") && strings.Contains(out, "not updated")
}

func TestUpdateNonAdmin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *initRig)
		args  []string
	}{
		{"local config", func(*testing.T, *initRig) {}, nil},
		{"shared config only", publishedOnly, nil},
		{"unmanaged", func(t *testing.T, r *initRig) { r.unmarkedInstallation(t) }, nil},
		{"agent session", func(t *testing.T, _ *initRig) { agentSession(t) }, nil},
		{"allowed flags", func(*testing.T, *initRig) {}, []string{"--verbose"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, db := nonAdminRig(t)
			tc.setup(t, r)
			before, seeded := db.Value("/"), len(r.gcs.Requests())
			out, errOut, err := executeStdin(t, "", append([]string{"update"}, tc.args...)...)
			if err != nil {
				t.Fatalf("update: %v\n%s%s", err, out, errOut)
			}
			if !saysMachineOnly(out) {
				t.Errorf("no line naming the account and role:\n%s%s", out, errOut)
			}
			if !strings.Contains(out+errOut, "plugin: ") {
				t.Errorf("no plugin step:\n%s", out)
			}
			nothingWritten(t, r, db, before, seeded)
			if _, err := os.Stat(currentUnit(t).Path); err == nil {
				t.Error("a unit was installed on a machine that had none")
			}
		})
	}
}

// A signed-in operator whose gcloud login has no access here: the role cannot be
// read, which without the session starts the full update.
func TestUpdateNonAdminOnSession(t *testing.T) {
	r, db := nonAdminRig(t)
	db.DenyRead(accesslib.PathNode)
	old := updateOnSession
	updateOnSession = func(*cobra.Command, *localcfg.Config) *callerRoleAnswer {
		return &callerRoleAnswer{Member: nonAdmin, Role: "operator"}
	}
	t.Cleanup(func() { updateOnSession = old })
	before, seeded := db.Value("/"), len(r.gcs.Requests())
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || !saysMachineOnly(out) {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	nothingWritten(t, r, db, before, seeded)
}

func TestUpdateNonAdminJSON(t *testing.T) {
	nonAdminRig(t)
	out, errOut, err := executeStdin(t, "", "update", "--json")
	if err != nil {
		t.Fatalf("update --json: %v\n%s", err, errOut)
	}
	var res initResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if res.Project != initProjectName || len(res.Notices) != 1 || !saysMachineOnly(res.Notices[0].Detail) {
		t.Errorf("result = %+v", res)
	}
}

func TestUpdateNonAdminUnit(t *testing.T) {
	t.Run("stale is re-rendered", func(t *testing.T) {
		r, _ := nonAdminRig(t)
		typed(t)
		config, _ := os.ReadFile(r.cfg)
		path := unitFileAt(t, previousTemplate+"ExecStart=/usr/local/bin/fugaro orchestrator run --all\n", time.Now())
		out, errOut, err := executeStdin(t, "", "update")
		if err != nil {
			t.Fatalf("update: %v\n%s%s", err, out, errOut)
		}
		if data, _ := os.ReadFile(path); string(data) != currentUnit(t).Text {
			t.Errorf("the unit was not re-rendered:\n%s", out)
		}
		if after, _ := os.ReadFile(r.cfg); string(after) != string(config) {
			t.Errorf("the local config was written:\n%s", after)
		}
	})
	t.Run("one-project unit opts the project in", func(t *testing.T) {
		r, _ := nonAdminRig(t)
		typed(t)
		path := unitFileAt(t, previousTemplate, time.Now())
		out, errOut, err := executeStdin(t, "", "update")
		if err != nil {
			t.Fatalf("update: %v\n%s%s", err, out, errOut)
		}
		if data, _ := os.ReadFile(path); string(data) != currentUnit(t).Text {
			t.Errorf("the unit was not re-rendered:\n%s", out)
		}
		if lc, err := localcfg.Load(r.cfg); err != nil || !lc.OrchestratorDaemon {
			t.Errorf("orchestrator_daemon was not written (%v):\n%s", err, out)
		}
		if strings.Contains(out+errOut, "plan this update showed") {
			t.Errorf("the line names a plan this path never shows:\n%s", out)
		}
	})
	t.Run("a failed reload keeps the opt-in", func(t *testing.T) {
		r, _ := nonAdminRig(t)
		typed(t)
		fakeUnitService(t).reloadErr = errors.New("no bus")
		unitFileAt(t, previousTemplate, time.Now())
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "no bus") {
			t.Fatalf("err = %v, want the reload's\n%s%s", err, out, errOut)
		}
		if lc, err := localcfg.Load(r.cfg); err != nil || !lc.OrchestratorDaemon {
			t.Errorf("orchestrator_daemon was lost (%v):\n%s", err, out)
		}
	})
	t.Run("the key goes to the project the old unit served", func(t *testing.T) {
		r, _ := nonAdminRig(t)
		typed(t)
		data, err := os.ReadFile(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		selected, err := localcfg.ProjectPath(os.Getenv, initProjectName)
		if err != nil {
			t.Fatal(err)
		}
		served, err := localcfg.ProjectPath(os.Getenv, "borealis")
		if err != nil {
			t.Fatal(err)
		}
		other := strings.ReplaceAll(string(data), "name: "+initProjectName, "name: borealis")
		for path, body := range map[string]string{selected: string(data), served: other} {
			checkoutFile(t, path, body)
		}
		if err := localcfg.WriteDefaultProject(os.Getenv, "borealis"); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FUGARO_CONFIG", "")
		os.Unsetenv("FUGARO_CONFIG")
		unitFileAt(t, previousTemplate, time.Now())
		out, errOut, err := executeStdin(t, "", "update", "--project", initProjectName)
		if err != nil {
			t.Fatalf("update: %v\n%s%s", err, out, errOut)
		}
		for path, want := range map[string]bool{served: true, selected: false} {
			if lc, err := localcfg.Load(path); err != nil || lc.OrchestratorDaemon != want {
				t.Errorf("%s: orchestrator_daemon is not %v (%v):\n%s", path, want, err, out)
			}
		}
		if !strings.Contains(out+errOut, "opting in project borealis") {
			t.Errorf("the line does not name the project:\n%s%s", out, errOut)
		}
	})
	t.Run("stale in an agent session is left", func(t *testing.T) {
		nonAdminRig(t)
		agentSession(t)
		path := unitFileAt(t, previousTemplate, time.Now())
		out, errOut, err := executeStdin(t, "", "update")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want exit 1\n%s%s", err, out, errOut)
		}
		if data, _ := os.ReadFile(path); string(data) != previousTemplate {
			t.Error("an agent session wrote the unit")
		}
		if !strings.Contains(out+errOut, "re-renders the login unit at "+path) {
			t.Errorf("the step's own line is missing:\n%s%s", out, errOut)
		}
	})
}

func TestUpdateNonAdminPlugin(t *testing.T) {
	nonAdminRig(t)
	old := claudeLookPath
	claudeLookPath = func(string) (string, error) { return "/nonexistent/claude", nil }
	t.Cleanup(func() { claudeLookPath = old })
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "plugin:") {
		t.Fatalf("a failed plugin step: err = %v, want exit 1\n%s%s", err, out, errOut)
	}
}

func TestUpdateNonAdminBelowStamp(t *testing.T) {
	r, db := nonAdminRig(t)
	seedStamp(t, db, "9.0.0")
	publishedOnly(t, r)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "9.0.0") {
		t.Fatalf("an old CLI was not refused: %v\n%s%s", err, out, errOut)
	}
	if saysMachineOnly(out) {
		t.Errorf("it went on:\n%s", out)
	}
}

// Everyone else, and every other flag, is today's update.
func TestUpdateNonAdminUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *initRig, *gcpfake.RTDB)
		args  []string
	}{
		{"can write the state bucket", func(_ *testing.T, r *initRig, _ *gcpfake.RTDB) {
			r.gcs.SetHeldPermissions(initStateBucket, "storage.objects.create")
		}, nil},
		{"unknown role", func(_ *testing.T, _ *initRig, db *gcpfake.RTDB) { db.DenyRead(accesslib.PathNode) }, nil},
		{"--plan-only", nil, []string{"--plan-only"}},
		{"--repo", nil, []string{"--repo"}},
		{"--gcp-project", nil, []string{"--gcp-project", initProject}},
		{"--region", nil, []string{"--region", "us-east5"}},
		{"a path argument", nil, []string{"somewhere"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, db := nonAdminRig(t)
			if tc.setup != nil {
				tc.setup(t, r, db)
			}
			out, errOut, _ := executeStdin(t, "", append([]string{"update"}, tc.args...)...)
			if strings.Contains(out+errOut, "this machine only") {
				t.Errorf("took the non-admin path:\n%s%s", out, errOut)
			}
		})
	}
}

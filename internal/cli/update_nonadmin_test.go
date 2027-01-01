package cli

//fugaro:labels update,access

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/versionstamp"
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

// joinedOnly leaves the machine with no local config and the project joined,
// outside any checkout.
func joinedOnly(t *testing.T, r *initRig) {
	t.Helper()
	publishedOnly(t, r)
	t.Chdir(t.TempDir())
	if err := localcfg.SaveJoined(os.Getenv, initProjectName, initProject); err != nil {
		t.Fatal(err)
	}
	if err := localcfg.TrustTokenProject(os.Getenv, initProject); err != nil {
		t.Fatal(err)
	}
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
		return &callerRoleAnswer{Member: nonAdmin, Role: "operator", Why: "your gcloud login has ended"}
	}
	t.Cleanup(func() { updateOnSession = old })
	before, seeded := db.Value("/"), len(r.gcs.Requests())
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || !saysMachineOnly(out) || !strings.Contains(out, "your gcloud login has ended") {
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

func TestUpdateOnAJoinedMachineInstallsTheUnit(t *testing.T) {
	r, db := nonAdminRig(t)
	joinedOnly(t, r)
	typed(t)
	f := fakeUnitService(t)
	claude := testutil.NewClaudePluginFake(t, "[]", "[]")
	claude.On(t, "plugins", userInstall(Version), argsInstall...)
	useFakeClaude(t, claude)
	before, seeded := db.Value("/"), len(r.gcs.Requests())
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if !saysMachineOnly(out) {
		t.Errorf("no line naming the account and role:\n%s", out)
	}
	if data := convergeRead(t, currentUnit(t).Path); data != currentUnit(t).Text || len(f.reloads) != 1 {
		t.Errorf("%d loads of the unit:\n%s", len(f.reloads), data)
	}
	changes := len(claude.Changes(t))
	if changes == 0 {
		t.Error("the plugin was not installed")
	}
	claude.Write(t, "plugins.json", userInstall(Version))
	claude.Write(t, "marketplaces.json", ourMarketAt("v"+Version))
	home := snapshotTree(t, os.Getenv("HOME"))
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("second update: %v\n%s%s", err, out, errOut)
	}
	if after := snapshotTree(t, os.Getenv("HOME")); after != home || len(f.reloads) != 1 || len(claude.Changes(t)) != changes {
		t.Errorf("the second run wrote: %d loads, %q\n%s\nto\n%s", len(f.reloads), claude.Changes(t)[changes:], home, after)
	}
	nothingWritten(t, r, db, before, seeded)
	if names, err := localcfg.Projects(os.Getenv); err != nil || len(names) != 0 {
		t.Errorf("a local config was written: %v, %v", names, err)
	}
}

// noUnitAfterUpdate runs an update that must install no unit.
func noUnitAfterUpdate(t *testing.T) string {
	t.Helper()
	f := fakeUnitService(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(currentUnit(t).Path); err == nil || len(f.reloads) != 0 {
		t.Errorf("a unit was installed:\n%s%s", out, errOut)
	}
	return out + errOut
}

func TestUpdateInACheckoutAloneInstallsNoUnit(t *testing.T) {
	r, _ := nonAdminRig(t)
	publishedOnly(t, r)
	typed(t)
	noUnitAfterUpdate(t)
}

func TestUpdateForAJoinedViewerInstallsNoUnit(t *testing.T) {
	r, db := nonAdminRig(t)
	db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, nonAdmin, accesslib.RoleViewer, "project")))
	joinedOnly(t, r)
	typed(t)
	noUnitAfterUpdate(t)
}

func TestUpdateOnAJoinedMachineInAnAgentSession(t *testing.T) {
	r, _ := nonAdminRig(t)
	joinedOnly(t, r)
	typed(t)
	agentSession(t)
	if said := noUnitAfterUpdate(t); !strings.Contains(said, "unit: ") || !strings.Contains(said, "at your own terminal") {
		t.Errorf("the step's own line is missing:\n%s", said)
	}
}

func joinedAdminRig(t *testing.T) *initRig {
	t.Helper()
	r, db := nonAdminRig(t)
	db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, nonAdmin, accesslib.RoleAdmin, "project")))
	r.gcs.SetHeldPermissions(initStateBucket, "storage.objects.create")
	r.installationState(t)
	joinedOnly(t, r)
	stubGoogleToken(t, nil)
	old := ownedInstallationName
	t.Cleanup(func() { ownedInstallationName = old })
	ownedInstallationName = func(context.Context, *localcfg.Config) (string, error) { return initProjectName, nil }
	return r
}

func TestUpdateForAJoinedAdminAsksForNothing(t *testing.T) {
	for name, setup := range map[string]func(*testing.T){
		"alone": func(*testing.T) {},
		"the default beside a bad join": func(t *testing.T) {
			spoilJoin(t, "gamma")
			if err := localcfg.WriteDefaultProject(os.Getenv, initProjectName); err != nil {
				t.Fatal(err)
			}
		},
		// What was joined is updated, never the one project set up here.
		"the default beside a project set up here": func(t *testing.T) {
			writeProject(t, "beta", "beta-proj")
			if err := localcfg.WriteDefaultProject(os.Getenv, initProjectName); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := joinedAdminRig(t)
			setup(t)
			typed(t)
			lc, path, out, err := gathered(t, initOptions{door: updateDoor.name})
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			want, _ := localcfg.ProjectPath(os.Getenv, initProjectName)
			if lc.Name != initProjectName || lc.GCPProject != initProject || path != want {
				t.Fatalf("%s in %s, at %s", lc.Name, lc.GCPProject, path)
			}

			// The config a first run starts names no fakes, so the rig's own
			// engine writes it.
			e := newMachineEngine(t, r, &initOptions{door: updateDoor.name, yes: true})
			e.path = path
			res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
			if err != nil || res.Failed != nil {
				t.Fatalf("%v, %+v", err, res.Failed)
			}
			// The file wins over the join, so it keeps the daemon serving it.
			if lc, err := localcfg.Load(path); err != nil || !lc.OrchestratorDaemon {
				t.Errorf("the written config does not opt in: %v", err)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("terraform applied: %q", r.calls(t))
			}
		})
	}
}

// gathered is the config a run with o would converge, with no answer to give.
func gathered(t *testing.T, o initOptions) (lc *localcfg.Config, path, out string, err error) {
	t.Helper()
	var b strings.Builder
	run := &initRun{o: &o, w: &b, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
	if err = run.gatherInputs(t.Context()); err == nil {
		lc, path, _, err = loadInitConfig(t.Context(), run.o)
	}
	return lc, path, b.String(), err
}

func TestUpdateForAJoinedAdminKeepsTheProof(t *testing.T) {
	joinedAdminRig(t)
	ownedInstallationName = func(context.Context, *localcfg.Config) (string, error) { return "", errors.New("not yours") }
	_, _, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "not yours") {
		t.Errorf("err = %v, want the refused proof", err)
	}
	if names, _ := localcfg.Projects(os.Getenv); len(names) != 0 {
		t.Errorf("a local config was written: %v", names)
	}
}

// With aurora joined and the saved default, and beta the one project set up here.
func TestUpdateFollowsTheSelectedProject(t *testing.T) {
	const refusal = "the default project aurora is joined here, not set up: pass --project beta"
	rig := func(t *testing.T, joined bool) string {
		t.Helper()
		joinedAdminRig(t)
		typed(t)
		beta := writeProject(t, "beta", "beta-proj")
		if !joined {
			if err := localcfg.ForgetJoin(os.Getenv, initProjectName); err != nil {
				t.Fatal(err)
			}
		} else if err := localcfg.WriteDefaultProject(os.Getenv, initProjectName); err != nil {
			t.Fatal(err)
		}
		return beta
	}
	update := func(o initOptions) initOptions { o.door = updateDoor.name; return o }
	for name, tc := range map[string]struct {
		o          initOptions
		notJoined  bool
		agent      bool
		noDefault  bool
		want, fail string
	}{
		"the default":                 {o: update(initOptions{}), want: initProjectName},
		"a budget":                    {o: update(initOptions{budget: 50}), fail: refusal},
		"a rollback":                  {o: update(initOptions{forget: true}), fail: refusal},
		"--project":                   {o: update(initOptions{cloud: cloudOptions{project: "beta"}}), want: "beta"},
		"--project with a budget":     {o: update(initOptions{budget: 50, cloud: cloudOptions{project: "beta"}}), want: "beta"},
		"--name":                      {o: update(initOptions{name: "beta"}), want: "beta"},
		"the other's --gcp-project":   {o: update(initOptions{budget: 50, cloud: cloudOptions{gcpProject: "beta-proj"}}), want: "beta"},
		"an agent's session":          {o: update(initOptions{}), agent: true, fail: "several project configs (aurora, beta)"},
		"an agent's budget":           {o: update(initOptions{budget: 50}), agent: true, fail: "several project configs (aurora, beta)"},
		"an agent's --project":        {o: update(initOptions{cloud: cloudOptions{project: "beta"}}), agent: true, want: "beta"},
		"nothing selects":             {o: update(initOptions{}), noDefault: true, fail: "several project configs (aurora, beta)"},
		"setup":                       {o: initOptions{door: setupDoor.name}, want: "beta"},
		"no joined project":           {o: update(initOptions{}), notJoined: true, want: "beta"},
		"an agent, no joined project": {o: update(initOptions{}), notJoined: true, agent: true, want: "beta"},
	} {
		t.Run(name, func(t *testing.T) {
			beta := rig(t, !tc.notJoined)
			if tc.agent {
				agentSession(t)
			}
			if tc.noDefault {
				path, err := localcfg.DefaultProjectPath(os.Getenv)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			was := convergeRead(t, beta)
			lc, _, out, err := gathered(t, tc.o)
			switch {
			case tc.fail != "":
				if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), tc.fail) {
					t.Errorf("err = %v, want %q", err, tc.fail)
				}
			case err != nil:
				t.Errorf("%v\n%s", err, out)
			case lc.Name != tc.want:
				t.Errorf("it acts on %s, want %s", lc.Name, tc.want)
			}
			if now := convergeRead(t, beta); now != was {
				t.Errorf("beta's config was written:\n%s", now)
			}
		})
	}
	t.Run("the command", func(t *testing.T) {
		beta := rig(t, true)
		was := convergeRead(t, beta)
		out, errOut, err := executeStdin(t, "", "update", "--budget", "50")
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), refusal) {
			t.Errorf("err = %v, want the refusal\n%s%s", err, out, errOut)
		}
		if now := convergeRead(t, beta); now != was {
			t.Errorf("beta's config was written:\n%s", now)
		}
	})
}

// The fence reads the project the update acts on, whichever is set up here.
func TestUpdateStampIsTheSelectedProjects(t *testing.T) {
	update := func(o initOptions) initOptions { o.door = updateDoor.name; return o }
	beta := cloudOptions{project: "beta"}
	for name, tc := range map[string]struct {
		o     initOptions
		newer string
		fail  bool
	}{
		"a newer beta":                  {update(initOptions{}), "beta", false},
		"a newer aurora":                {update(initOptions{}), initProjectName, true},
		"a newer aurora, a plan":        {update(initOptions{planOnly: true}), initProjectName, true},
		"a newer beta, --project":       {update(initOptions{cloud: beta}), "beta", true},
		"a newer aurora, --project":     {update(initOptions{cloud: beta}), initProjectName, false},
		"a newer beta, --name":          {update(initOptions{name: "beta"}), "beta", true},
		"a newer beta, --gcp-project":   {update(initOptions{cloud: cloudOptions{gcpProject: "beta-proj"}}), "beta", true},
		"a newer aurora, --gcp-project": {update(initOptions{cloud: cloudOptions{gcpProject: "another-proj"}}), initProjectName, false},
		"a newer beta, setup":           {initOptions{door: setupDoor.name}, "beta", true},
		"a newer aurora, setup":         {initOptions{door: setupDoor.name}, initProjectName, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := nonAdminRig(t)
			joinedOnly(t, r)
			stubGoogleToken(t, nil)
			typed(t)
			betaDB := gcpfake.NewRTDB(t)
			f, err := os.OpenFile(writeProject(t, "beta", "beta-proj"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(f, "budget:\n  rtdb_url: %s\nendpoints:\n  no_auth: true\n", betaDB.URL)
			f.Close()
			if err := localcfg.WriteDefaultProject(os.Getenv, initProjectName); err != nil {
				t.Fatal(err)
			}
			seedStamp(t, map[string]*gcpfake.RTDB{"beta": betaDB, initProjectName: db}[tc.newer], "9.0.0")
			cmd := &cobra.Command{}
			cmd.SetContext(t.Context())
			var warned strings.Builder
			cmd.SetErr(&warned)
			err = refuseUpdateBelowTheStamp(cmd, &tc.o, stampDoor{creating: true, name: tc.o.name})
			var below *versionstamp.BelowError
			if errors.As(err, &below) != tc.fail || !tc.fail && err != nil || warned.Len() != 0 {
				t.Errorf("err = %v, want a refusal: %v; warned %q", err, tc.fail, warned.String())
			}
		})
	}
}

// A joined project that cannot be read is never fenced by another's stamp.
func TestUpdateStampOfAnUnreadJoinedProject(t *testing.T) {
	r, _ := nonAdminRig(t)
	joinedOnly(t, r)
	typed(t)
	writeProject(t, "beta", "beta-proj")
	if err := localcfg.WriteDefaultProject(os.Getenv, initProjectName); err != nil {
		t.Fatal(err)
	}
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		return nil, "", errors.New("unreachable")
	}
	o := &initOptions{door: updateDoor.name}
	if lc := stampDoorProject(t.Context(), o, stampDoor{creating: true}); lc != nil {
		t.Errorf("the stamp read is %s's", lc.Name)
	}
}

// A database that does not answer is said once.
func TestUpdateForAJoinedProjectReadsTheStampOnce(t *testing.T) {
	r, _ := nonAdminRig(t)
	joinedOnly(t, r)
	src := noStampSource(t)
	if out, errOut, err := execute(t, "update"); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if src.calls != 1 {
		t.Errorf("the stamp was read %d times", src.calls)
	}
}

// A join that cannot be read stops the update of its own project alone.
func TestUpdateBesideABadJoin(t *testing.T) {
	update := func(o initOptions) initOptions { o.door = updateDoor.name; return o }
	for name, tc := range map[string]struct {
		o             initOptions
		def, want, in string
	}{
		"a project set up here":      {update(initOptions{cloud: cloudOptions{project: "beta"}}), "", "beta", ""},
		"the default, set up here":   {update(initOptions{}), "beta", "beta", ""},
		"a joined project":           {update(initOptions{cloud: cloudOptions{project: initProjectName}}), "", initProjectName, ""},
		"the default, joined":        {update(initOptions{}), initProjectName, initProjectName, ""},
		"the bad one":                {update(initOptions{cloud: cloudOptions{project: "gamma"}}), "", "", "gamma does not hold a GCP project ID"},
		"the bad one is the default": {update(initOptions{}), "gamma", "", "gamma does not hold a GCP project ID"},
	} {
		t.Run(name, func(t *testing.T) {
			joinedAdminRig(t)
			typed(t)
			writeProject(t, "beta", "beta-proj")
			if err := localcfg.SaveJoined(os.Getenv, "gamma", "gamma-proj"); err != nil {
				t.Fatal(err)
			}
			if tc.def != "" {
				if err := localcfg.WriteDefaultProject(os.Getenv, tc.def); err != nil {
					t.Fatal(err)
				}
			}
			spoilJoin(t, "gamma")
			lc, _, out, err := gathered(t, tc.o)
			if tc.in != "" {
				if err == nil || !strings.Contains(err.Error(), tc.in) {
					t.Fatalf("err = %v, want %q\n%s", err, tc.in, out)
				}
				return
			}
			if err != nil || lc.Name != tc.want {
				t.Fatalf("%v, %v, want %s\n%s", lc, err, tc.want, out)
			}
		})
	}
	t.Run("this machine only", func(t *testing.T) {
		r, _ := nonAdminRig(t)
		joinedOnly(t, r)
		spoilJoin(t, "gamma")
		out, errOut, err := execute(t, "update", "--project", initProjectName)
		if err != nil || !saysMachineOnly(out) {
			t.Errorf("%v\n%s%s", err, out, errOut)
		}
	})
}

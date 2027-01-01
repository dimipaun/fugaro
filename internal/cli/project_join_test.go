package cli

//fugaro:labels project

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator/service"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// joinRig is a machine that knows no project, outside any checkout, with
// aurora installed in proj-1234.
func joinRig(t *testing.T) *cloudFixture {
	t.Helper()
	f := sharedEnd2End(t)
	stubGoogleToken(t, nil)
	base, err := url.Parse(f.budget.DB.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	t.Chdir(t.TempDir())
	// Join sets the machine up: never the developer's.
	noClaudeOnPath(t)
	fakeUnitService(t)
	return f
}

// joinMachine is a joinRig at a terminal of a machine a release is installed
// on, whose person holds role in aurora.
type joinMachine struct {
	*cloudFixture
	claude *testutil.ClaudePluginFake
	unit   *unitFake
	db     *gcpfake.RTDB
	gcs    *gcpfake.GCS
}

func joinRigAs(t *testing.T, role accesslib.Role) *joinMachine {
	t.Helper()
	f := joinRig(t)
	m := &joinMachine{cloudFixture: f, unit: fakeUnitService(t), db: f.budget.DB, gcs: gcpfake.NewGCS(t)}
	m.claude = testutil.NewClaudePluginFake(t, "[]", "[]")
	releaseUpdate(t)
	m.claude.On(t, "plugins", userInstall(Version), argsInstall...)
	useFakeClaude(t, m.claude)
	typed(t)
	userPairAs(t, nonAdmin)
	m.db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, nonAdmin, role, "project")))
	fetch := sharedFetch
	t.Cleanup(func() { sharedFetch = fetch })
	sharedFetch = func(ctx context.Context, getenv func(string) string, now time.Time, name, gcp string) (*localcfg.Config, string, error) {
		c, note, err := fetch(ctx, getenv, now, name, gcp)
		if err == nil {
			c.Endpoints.Storage = m.gcs.URL + "/storage/v1/"
		}
		return c, note, err
	}
	// Terraform would be found first, and leave its mark.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte("#!/bin/sh\ntouch '"+bin+"/ran'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	runs, node := snapshotTree(t, strings.TrimPrefix(m.bucket, "file://")), m.db.Value("/")
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(bin, "ran")); err == nil {
			t.Error("terraform ran")
		}
		if after := snapshotTree(t, strings.TrimPrefix(m.bucket, "file://")); after != runs {
			t.Errorf("the runs bucket was written:\n%s", after)
		}
		if after := m.db.Value("/"); !reflect.DeepEqual(after, node) {
			t.Errorf("the database was written:\n%v", after)
		}
		for _, rq := range m.gcs.Requests() {
			if rq.Method != http.MethodGet {
				t.Errorf("Cloud Storage was written: %s %s", rq.Method, rq.Path)
			}
		}
		if names, err := localcfg.Projects(os.Getenv); err != nil || slices.Contains(names, "aurora") {
			t.Errorf("a local config was written: %v, %v", names, err)
		}
	})
	return m
}

// wantUnit checks the login unit's file, "" for none, and how often it was loaded.
func (m *joinMachine) wantUnit(t *testing.T, text string, reloads int) {
	t.Helper()
	data, err := os.ReadFile(currentUnit(t).Path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if string(data) != text || len(m.unit.reloads) != reloads {
		t.Errorf("%d loads, want %d, of the unit:\n%s", len(m.unit.reloads), reloads, data)
	}
}

func joinAurora(t *testing.T) string {
	t.Helper()
	out, errOut, err := execute(t, "project", "join", "proj-1234")
	if err != nil {
		t.Fatalf("join: %v\n%s", err, errOut)
	}
	return out
}

func wantDefault(t *testing.T, want string) {
	t.Helper()
	if def, err := localcfg.ReadDefaultProject(os.Getenv); err != nil || def != want {
		t.Errorf("default = %q, %v, want %q", def, err, want)
	}
}

// wantNothingJoined checks that the refused join left no file behind.
func wantNothingJoined(t *testing.T) {
	t.Helper()
	if s := snapshotTree(t, os.Getenv("XDG_CONFIG_HOME")); s != "" {
		t.Errorf("a refused join wrote:\n%s", s)
	}
}

func joinRefusal(t *testing.T, want ...string) {
	t.Helper()
	out, _, err := execute(t, "project", "join", "proj-1234")
	if err == nil || ExitCode(err) != ExitUserError || out != "" {
		t.Fatalf("out %q, err = %v, want a refusal", out, err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal lacks %q: %v", w, err)
		}
	}
	if strings.Contains(err.Error(), "checkout") || len(err.Error()) > maxMessageChars {
		t.Errorf("the refusal is long or names a checkout: %v", err)
	}
}

func TestJoinThenWatchFromAnyDirectory(t *testing.T) {
	joinRig(t)
	if out, want := joinAurora(t), "joined aurora (GCP proj-1234)\ndefault project: aurora\n"; out != want {
		t.Errorf("out = %q, want %q", out, want)
	}
	for _, args := range [][]string{{"watch", "--once"}, {"runs", "ls"}} {
		_, errOut, err := execute(t, args...)
		if err != nil || !strings.Contains(errOut, "project: aurora (GCP proj-1234)") {
			t.Errorf("%v: %v\n%s", args, err, errOut)
		}
	}
	if names, err := localcfg.Projects(os.Getenv); err != nil || len(names) != 0 {
		t.Errorf("a local config was written: %v, %v", names, err)
	}
	if joined, _, err := localcfg.ReadJoined(os.Getenv); err != nil || !maps.Equal(joined, map[string]string{"aurora": "proj-1234"}) {
		t.Errorf("joined = %v, %v", joined, err)
	}
	wantDefault(t, "aurora")
}

func TestJoinASecondProjectKeepsTheFirst(t *testing.T) {
	joinRig(t)
	writeProject(t, "beta", "beta-proj")
	const agents = "agent sessions outside a checkout now need --project\n"
	if out := joinAurora(t); !strings.HasSuffix(out, "default project: beta\n"+agents) {
		t.Errorf("out = %q", out)
	}
	if out := joinAurora(t); strings.Contains(out, agents) {
		t.Errorf("a repeat join says it again: %q", out)
	}
	wantDefault(t, "beta")
	// A first project is trusted with no record, so the second one shows it.
	if ok, err := localcfg.TokenProjectTrusted(os.Getenv, "proj-1234"); err != nil || !ok {
		t.Errorf("the joined project is not trusted: %v, %v", ok, err)
	}
	sel, _, err := selectProject(t.Context(), cloudOptions{})
	if err != nil || sel.Name != "beta" {
		t.Errorf("selected %+v, %v, want beta", sel, err)
	}
}

// With two projects and no default nothing says which one the person means.
func TestJoinAThirdProjectGuessesNoDefault(t *testing.T) {
	joinRig(t)
	writeProject(t, "beta", "beta-proj")
	writeProject(t, "gamma", "gamma-proj")
	if out := joinAurora(t); out != "joined aurora (GCP proj-1234)\nagent sessions outside a checkout now need --project\n" {
		t.Errorf("out = %q", out)
	}
	wantDefault(t, "")
}

func TestJoinTwiceChangesNothing(t *testing.T) {
	joinRig(t)
	joinAurora(t)
	state := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "state")
	before := snapshotTree(t, state)
	if out := joinAurora(t); out != "joined aurora (GCP proj-1234)\n" {
		t.Errorf("out = %q", out)
	}
	if after := snapshotTree(t, state); after != before {
		t.Errorf("the state changed from:\n%s\nto:\n%s", before, after)
	}
}

func TestJoinAgainFinishesAHalfDoneJoin(t *testing.T) {
	joinRig(t)
	if err := localcfg.SaveJoined(os.Getenv, "aurora", "proj-1234"); err != nil {
		t.Fatal(err)
	}
	joinAurora(t)
	wantDefault(t, "aurora")
}

// Another project's unreadable join stops neither a join nor a leave.
func TestJoinAndLeaveBesideAnUnreadableJoin(t *testing.T) {
	joinRig(t)
	bad := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "state", "joined-projects", "zeta")
	if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("Not An ID"), 0o600); err != nil {
		t.Fatal(err)
	}
	joinAurora(t)
	wantDefault(t, "aurora")
	leaveAurora(t)
	if _, _, err := execute(t, "project", "leave", "zeta"); err == nil || !strings.Contains(err.Error(), bad) {
		t.Errorf("leaving the unreadable one: %v, want %s named", err, bad)
	}
}

// A refused join leaves the default alone, and a project with its own config is
// still the default beside a join of it that cannot be read.
func TestJoinDefaultBesideABadJoin(t *testing.T) {
	joinRig(t)
	writeProject(t, "beta", "beta-proj")
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "state", "joined-projects")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("Not An ID"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("aurora")
	if _, _, err := execute(t, "project", "join", "proj-1234"); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "aurora")) {
		t.Errorf("joining over an unreadable join: %v, want its file named", err)
	}
	wantDefault(t, "")
	if err := os.Remove(filepath.Join(dir, "aurora")); err != nil {
		t.Fatal(err)
	}
	write("beta")
	joinAurora(t)
	wantDefault(t, "beta")
}

func TestJoinRefusedInAnAgentSession(t *testing.T) {
	joinRig(t)
	t.Setenv("CLAUDECODE", "1")
	joinRefusal(t, "agent's session", "CLAUDECODE")
	wantNothingJoined(t)
}

func TestJoinNeedsAGoogleLogin(t *testing.T) {
	joinRig(t)
	t.Setenv(personADCPathEnv, "")
	stubGoogleToken(t, errNoGoogleLogin)
	joinRefusal(t, "gcloud auth application-default login", "ask an admin for a sign-in link")
	wantNothingJoined(t)
}

func TestJoinWithNoAccess(t *testing.T) {
	joinRig(t)
	forbidden := statusGCS(t, http.StatusForbidden)
	sharedBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return forbidden(ctx) }
	joinRefusal(t, "proj-1234", "ask an admin for a sign-in link, or to run `fugaro update`")
	wantNothingJoined(t)
}

// joinForbiddenDocument is a runs bucket with the marker and the legacy copy,
// whose project document answers 403.
func joinForbiddenDocument(t *testing.T) {
	t.Helper()
	const bucket = "fugaro-runs-proj-1234"
	g := gcpfake.NewGCS(t)
	g.AddBucket(bucket, 1, nil)
	g.Put(bucket, infra.ProjectMarkerObject, []byte(`{"version":1,"name":"aurora","gcp_project":"proj-1234"}`))
	g.Put(bucket, infra.SharedConfigObject, []byte(auroraShared()))
	g.AnswerMissingAs403(bucket, infra.ProjectConfigObject)
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return g.Bucket(t, bucket), nil }
}

// The marker alone is no access, and a fresh cache is no proof of it.
func TestJoinReadsTheBucketNotTheCache(t *testing.T) {
	joinRig(t)
	if _, _, err := execute(t, "runs", "ls", "--project", "aurora", "--gcp-project", "proj-1234"); err != nil {
		t.Fatal(err)
	}
	if !cacheExistsFor(t, "aurora") {
		t.Fatal("no cache to be fooled by")
	}
	joinForbiddenDocument(t)
	joinRefusal(t, "ask an admin")
	if joined, _, err := localcfg.ReadJoined(os.Getenv); err != nil || len(joined) != 0 {
		t.Errorf("joined = %v, %v", joined, err)
	}
}

func TestJoinNoInstallation(t *testing.T) {
	f := joinRig(t)
	marker := filepath.Join(strings.TrimPrefix(f.bucket, "file://"), filepath.FromSlash(infra.ProjectMarkerObject))
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	joinRefusal(t, "no Fugaro installation in GCP project proj-1234")
	wantNothingJoined(t)
}

func TestJoinedReadRefusedIsNotTheLegacyCopy(t *testing.T) {
	joinRig(t)
	joinAurora(t)
	if err := localcfg.DropSharedCache(os.Getenv, "aurora"); err != nil {
		t.Fatal(err)
	}
	joinForbiddenDocument(t)
	if _, _, err := execute(t, "runs", "ls"); err == nil || !strings.Contains(err.Error(), "no access to gs://fugaro-runs-proj-1234") {
		t.Errorf("err = %v, want the access refusal", err)
	}
}

func TestJoinSetsTheMachineUp(t *testing.T) {
	for _, role := range []accesslib.Role{accesslib.RoleOperator, accesslib.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			m := joinRigAs(t, role)
			if out := joinAurora(t); !strings.HasPrefix(out, "joined aurora (GCP proj-1234)\n") {
				t.Errorf("out = %q", out)
			}
			m.wantUnit(t, currentUnit(t).Text, 1)
			changes := m.claude.Changes(t)
			if len(changes) == 0 {
				t.Error("the plugin was not installed")
			}
			// Joining again finds nothing to do.
			m.claude.Write(t, "plugins.json", userInstall(Version))
			m.claude.Write(t, "marketplaces.json", ourMarketAt("v"+Version))
			joinAurora(t)
			m.wantUnit(t, currentUnit(t).Text, 1)
			if after := m.claude.Changes(t); len(after) != len(changes) {
				t.Errorf("the plugin was changed again: %q", after[len(changes):])
			}
		})
	}
}

func TestJoinAsAViewerInstallsNoUnit(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleViewer)
	joinAurora(t)
	m.wantUnit(t, "", 0)
	if len(m.claude.Changes(t)) == 0 {
		t.Error("the plugin was not installed")
	}
}

func TestJoinWithAnUnreadRoleLeavesTheUnitToUpdate(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleOperator)
	m.db.DenyRead(accesslib.PathNode)
	_, errOut, err := execute(t, "project", "join", "proj-1234")
	if err != nil {
		t.Fatal(err)
	}
	m.wantUnit(t, "", 0)
	if len(m.claude.Changes(t)) == 0 {
		t.Error("the plugin was not installed")
	}
	if !strings.Contains(errOut, "`fugaro update`") {
		t.Errorf("nothing says how to get the unit:\n%s", errOut)
	}
}

func TestJoinStandsWhenTheSetupFails(t *testing.T) {
	setupFails := func(t *testing.T) error {
		t.Helper()
		out, _, err := execute(t, "project", "join", "proj-1234")
		if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "`fugaro update`") || strings.Contains(err.Error(), "\n") {
			t.Fatalf("err = %v, want one line, exit 1, naming fugaro update", err)
		}
		if !strings.HasPrefix(out, "joined aurora") {
			t.Errorf("out = %q", out)
		}
		if joined, _, err := localcfg.ReadJoined(os.Getenv); err != nil || joined["aurora"] != "proj-1234" {
			t.Errorf("joined = %v, %v", joined, err)
		}
		return err
	}
	updates := func(t *testing.T) {
		t.Helper()
		if out, errOut, err := execute(t, "update"); err != nil {
			t.Fatalf("update: %v\n%s%s", err, out, errOut)
		}
	}
	t.Run("the plugin", func(t *testing.T) {
		m := joinRigAs(t, accesslib.RoleOperator)
		claudeLookPath = func(string) (string, error) { return "/nonexistent/claude", nil }
		setupFails(t)
		m.wantUnit(t, currentUnit(t).Text, 1)
		useFakeClaude(t, m.claude)
		updates(t)
		if len(m.claude.Changes(t)) == 0 {
			t.Error("the update did not install the plugin")
		}
	})
	t.Run("loading the unit", func(t *testing.T) {
		m := joinRigAs(t, accesslib.RoleOperator)
		m.unit.reloadErr = errors.New("no bus")
		m.unit.status = func() (service.Status, error) { return service.Status{Loaded: m.unit.reloadErr == nil}, nil }
		if err := setupFails(t); !strings.Contains(err.Error(), "no bus") {
			t.Errorf("err = %v, want the cause", err)
		}
		if len(m.claude.Changes(t)) == 0 {
			t.Error("the plugin was not installed")
		}
		m.unit.status = func() (service.Status, error) { return service.Status{Loaded: len(m.unit.reloads) > 1}, nil }
		m.unit.reloadErr = nil
		updates(t)
		m.wantUnit(t, currentUnit(t).Text, 2)
		updates(t)
		m.wantUnit(t, currentUnit(t).Text, 2)
	})
	// A bare update would be the default project's.
	t.Run("beside another project", func(t *testing.T) {
		joinRigAs(t, accesslib.RoleOperator)
		writeProject(t, "beta", "beta-proj")
		claudeLookPath = func(string) (string, error) { return "/nonexistent/claude", nil }
		_, _, err := execute(t, "project", "join", "proj-1234")
		if err == nil || !strings.Contains(err.Error(), "`fugaro update --project aurora`") {
			t.Errorf("err = %v, want the update of the joined project", err)
		}
	})
}

func TestJoinASecondProjectLeavesTheSetupAlone(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleOperator)
	beta := writeProject(t, "beta", "beta-proj")
	was := convergeRead(t, beta)
	path := unitFileAt(t, currentUnit(t).Text, time.Unix(1_700_000_000, 0))
	joinAurora(t)
	m.wantUnit(t, currentUnit(t).Text, 0)
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(time.Unix(1_700_000_000, 0)) {
		t.Errorf("the unit was written again: %v", err)
	}
	if now := convergeRead(t, beta); now != was {
		t.Errorf("the other project's config was written:\n%s", now)
	}
}

func TestJoinWhereNoUnitIsSupported(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleOperator)
	old := orchestratorGOOS
	orchestratorGOOS = "windows"
	t.Cleanup(func() { orchestratorGOOS = old })
	joinAurora(t)
	if out, errOut, err := execute(t, "update"); err != nil {
		t.Errorf("update: %v\n%s%s", err, out, errOut)
	}
	m.wantUnit(t, "", 0)
}

// A server, a container or WSL: the join and every later update succeed.
func TestJoinWhereThereIsNoUserSession(t *testing.T) {
	const why = "this login has no systemd user session"
	for name, onDisk := range map[string]bool{"no unit": false, "a unit never loaded": true} {
		t.Run(name, func(t *testing.T) {
			m := joinRigAs(t, accesslib.RoleOperator)
			m.unit.absent, m.unit.reloadErr = why, errors.New("no bus")
			m.unit.status = func() (service.Status, error) { return service.Status{}, nil }
			want := ""
			if onDisk {
				want = currentUnit(t).Text
				unitFileAt(t, want, time.Now())
			}
			for _, args := range [][]string{{"project", "join", "proj-1234"}, {"update"}, {"update"}} {
				out, errOut, err := execute(t, args...)
				if err != nil {
					t.Fatalf("%q: %v", args, err)
				}
				var said string
				for _, line := range strings.Split(out+errOut, "\n") {
					if strings.HasPrefix(line, "unit: ") {
						said += line
					}
				}
				if !strings.Contains(said, why) || !strings.Contains(said, " orchestrator run`") || strings.Count(said, "unit: ") != 1 {
					t.Errorf("%q says %q", args, said)
				}
				m.wantUnit(t, want, 0)
			}
			if _, _, err := execute(t, "orchestrator", "install"); err == nil || !strings.Contains(err.Error(), "no bus") {
				t.Errorf("the explicit install: %v, want the failure", err)
			}
		})
	}
}

// An installed unit that needs a new text gets it, and loads at a later login.
func TestUpdateRerenderWithNoUserSessionWarns(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleOperator)
	joinAurora(t)
	loads := len(m.unit.reloads)
	unitFileAt(t, strings.Replace(currentUnit(t).Text, "orchestrator", "orchestrator ", 1), time.Now())
	m.unit.absent, m.unit.reloadErr = "this login has no desktop session", errors.New("no bus")
	out, errOut, err := execute(t, "update")
	if all := out + errOut; err != nil || !strings.Contains(all, "written but not loaded: this login has no desktop session; log in there, or run `") || strings.Contains(all, "reloaded") {
		t.Errorf("err = %v:\n%s", err, all)
	}
	m.wantUnit(t, currentUnit(t).Text, loads)
}

// A masked unit is its person's choice: the update says so and goes on.
func TestUpdateLeavesAMaskedUnitAlone(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleOperator)
	joinAurora(t)
	loads, path := len(m.unit.reloads), currentUnit(t).Path
	if err := errors.Join(os.RemoveAll(path), os.MkdirAll(filepath.Dir(path), 0o700), os.Symlink(os.DevNull, path)); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute(t, "update")
	if err != nil || !strings.Contains(out+errOut, "the login unit is masked") {
		t.Errorf("err = %v:\n%s%s", err, out, errOut)
	}
	if c := doctorOrchestratorUnit(t.Context()); c.OK || !strings.Contains(c.Fix, "systemctl --user unmask") {
		t.Errorf("doctor: %+v", c)
	}
	if to, err := os.Readlink(path); err != nil || to != os.DevNull || len(m.unit.reloads) != loads {
		t.Errorf("the mask is %q (%v), %d loads, want %d", to, err, len(m.unit.reloads), loads)
	}
}

func TestUpdateStartsAStoppedUnitOnAJoinedMachine(t *testing.T) {
	m := joinRigAs(t, accesslib.RoleOperator)
	joinAurora(t)
	loads := len(m.unit.reloads)
	m.unit.status = func() (service.Status, error) {
		return service.Status{Loaded: true, Stopped: len(m.unit.reloads) == loads}, nil
	}
	for range 2 {
		if out, errOut, err := execute(t, "update"); err != nil {
			t.Fatalf("%v\n%s%s", err, out, errOut)
		}
		m.wantUnit(t, currentUnit(t).Text, loads+1)
	}
}

func TestDoctorOnAJoinedMachine(t *testing.T) {
	joinRig(t)
	joinAurora(t)
	o := doctorJSON(t)
	if c, ok := doctorCheckByID(o.Checks, "installation"); ok && !c.OK {
		t.Errorf("installation = %+v", c)
	}
	if c, ok := doctorCheckByID(o.Checks, "project-default"); !ok || !c.OK {
		t.Errorf("project-default = %+v", c)
	}
	if o.Project == nil || o.Project.Name != "aurora" {
		t.Errorf("project = %+v", o.Project)
	}
}

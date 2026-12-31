package cli

//fugaro:labels project

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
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
	return f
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
	if joined, err := localcfg.Joined(os.Getenv); err != nil || !maps.Equal(joined, map[string]string{"aurora": "proj-1234"}) {
		t.Errorf("joined = %v, %v", joined, err)
	}
	wantDefault(t, "aurora")
}

func TestJoinASecondProjectKeepsTheFirst(t *testing.T) {
	joinRig(t)
	writeProject(t, "beta", "beta-proj")
	if out := joinAurora(t); !strings.HasSuffix(out, "default project: beta\n") {
		t.Errorf("out = %q", out)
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
	if out := joinAurora(t); out != "joined aurora (GCP proj-1234)\n" {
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
	joinRefusal(t, "gcloud auth application-default login")
	wantNothingJoined(t)
}

func TestJoinWithNoAccess(t *testing.T) {
	joinRig(t)
	forbidden := statusGCS(t, http.StatusForbidden)
	sharedBucketOpener = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return forbidden(ctx) }
	joinRefusal(t, "proj-1234", "ask an admin to run `fugaro update`")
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
	if joined, err := localcfg.Joined(os.Getenv); err != nil || len(joined) != 0 {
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

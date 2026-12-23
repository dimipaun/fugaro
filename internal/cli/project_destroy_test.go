package cli

//fugaro:labels project

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

type destroyRig struct {
	f                        *budgetFixture
	path                     string
	planned, quiesced, apply int
	plan                     func(*infra.TeardownPlan) error
	onQuiesce, onApply       func() error
}

// newDestroyRig is a project at a person's terminal with a teardown that plans
// something and deletes nothing but what it counts.
func newDestroyRig(t *testing.T) *destroyRig {
	t.Helper()
	r := &destroyRig{f: newBudgetFixture(t, "")}
	r.path = os.Getenv("FUGARO_CONFIG")
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_SSE_PORT", "")
	typed(t)
	oldP, oldQ, oldA, oldC := planTeardown, quiesce, applyTeardown, teardownClients
	t.Cleanup(func() { planTeardown, quiesce, applyTeardown, teardownClients = oldP, oldQ, oldA, oldC })
	gcs := gcpfake.NewGCS(t)
	teardownClients = func(context.Context, *localcfg.Config, string, bool) (*infra.Clients, *firestore.Client, error) {
		// No state bucket, so no update lease to take.
		svc, err := storage.NewService(context.Background(), option.WithEndpoint(gcs.URL+"/storage/v1/"), option.WithoutAuthentication())
		return &infra.Clients{Storage: svc}, nil, err
	}
	planTeardown = func(_ context.Context, in infra.TeardownInput) (infra.TeardownPlan, error) {
		r.planned++
		p := infra.TeardownPlan{Input: in, Left: []string{"the default database"}, OwnerSteps: []string{"delete fp-1 yourself"}}
		if r.plan != nil {
			return p, r.plan(&p)
		}
		return p, nil
	}
	quiesce = func(context.Context, infra.TeardownPlan) error {
		r.quiesced++
		if r.onQuiesce != nil {
			return r.onQuiesce()
		}
		return nil
	}
	applyTeardown = func(context.Context, infra.TeardownPlan, io.Writer) error {
		r.apply++
		if r.onApply != nil {
			return r.onApply()
		}
		return nil
	}
	return r
}

func (r *destroyRig) run(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(stdin))
	if len(args) == 0 {
		args = []string{"--project", "aurora"}
	}
	cmd.SetArgs(append([]string{"project", "destroy"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func (r *destroyRig) seedRun() {
	r.f.db.Set(budget.PathAgent(appSlug, "20261222-090000-aaaa"), map[string]any{
		"repo": "acme/app", "title": "a run", "stage": "implement",
		"startedAt": time.Now().UnixMilli(), "updatedAt": time.Now().UnixMilli(),
	})
}

// dropBudget leaves the config with no budget.rtdb_url.
func (r *destroyRig) dropBudget(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	before, rest, _ := strings.Cut(string(data), "budget: ")
	_, after, _ := strings.Cut(rest, "\n")
	if err := os.WriteFile(r.path, []byte(before+after), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (r *destroyRig) untouched(t *testing.T) {
	t.Helper()
	if r.quiesced != 0 || r.apply != 0 {
		t.Errorf("quiesced %d, applied %d: want neither", r.quiesced, r.apply)
	}
	if _, err := os.Stat(r.path); err != nil {
		t.Errorf("the config is gone: %v", err)
	}
}

func TestProjectDestroyRefusesAndDeletesNothing(t *testing.T) {
	for _, c := range []struct {
		name, want string
		args       []string
		setup      func(*testing.T, *destroyRig)
	}{
		{name: "agent session", want: "owner's own step", setup: func(t *testing.T, _ *destroyRig) { t.Setenv("CLAUDECODE", "1") }},
		{name: "json", want: "unknown flag: --json", args: []string{"--project", "aurora", "--json"}},
		{name: "no project", want: "name the project", args: []string{"--project", ""}},
		{name: "shared config only", want: "own config file", args: []string{"--project", "teammates"}},
		{name: "workspace member", want: "fugaro workspace project rm aurora", setup: func(t *testing.T, r *destroyRig) { r.f.appendConfig(t, wsPin) }},
		{name: "workspace owner", want: "workspace with members", setup: func(t *testing.T, r *destroyRig) {
			r.f.appendConfig(t, "workspace_members: { other: { firebase_project: other-fp } }\nworkspace_cap:\n  monthly: 25\n")
		}},
		{name: "runs in flight", want: "1 run(s) in flight", setup: func(_ *testing.T, r *destroyRig) { r.seedRun() }},
		{name: "another project's database", want: "belongs to project", setup: func(_ *testing.T, r *destroyRig) { r.f.db.Set("fugaro/project", "borealis") }},
		{name: "another GCP project's mark", want: "is marked for project", setup: func(_ *testing.T, r *destroyRig) {
			r.f.db.Set(budget.PathMark, installMark("aurora", "proj-9999"))
		}},
		{name: "a mark Fugaro did not write", want: "is not Fugaro's", setup: func(_ *testing.T, r *destroyRig) {
			m := installMark("aurora", "proj-1234")
			m["managed_by"] = "other"
			r.f.db.Set(budget.PathMark, m)
		}},
		{name: "no database configured", want: "budget.rtdb_url is not set", setup: func(t *testing.T, r *destroyRig) { r.dropBudget(t) }},
		{name: "a mark it does not believe", want: "not believed", setup: func(_ *testing.T, r *destroyRig) {
			r.plan = func(*infra.TeardownPlan) error { return errors.New("the mark is not believed") }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newDestroyRig(t)
			if c.setup != nil {
				c.setup(t, r)
			}
			_, err := r.run(t, "proj-1234\n", c.args...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			r.untouched(t)
		})
	}
}

func TestProjectDestroyNoTerminalRefusesAtOnce(t *testing.T) {
	r := newDestroyRig(t)
	stdinIsTerminal = func(io.Reader) bool { return false } // typed's cleanup restores it
	_, err := r.run(t, "")
	if err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("err = %v", err)
	}
	if r.planned != 0 {
		t.Error("the cloud was read before the terminal was checked")
	}
	r.untouched(t)
}

func TestProjectDestroyMistypedFirebaseRefuses(t *testing.T) {
	for _, stdin := range []string{"", "\n", "proj-123\n", "aurora\n"} {
		r := newDestroyRig(t)
		if _, err := r.run(t, stdin); err == nil || !strings.Contains(err.Error(), "Firebase project's ID") {
			t.Fatalf("%q: err = %v", stdin, err)
		}
		r.untouched(t)
	}
}

func TestProjectDestroyRemovesTheMachinesFiles(t *testing.T) {
	r := newDestroyRig(t)
	dir := filepath.Dir(r.path)
	cache := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "fugaro")
	wd, err := infra.InstallationWorkdir(os.Getenv, "proj-1234")
	if err != nil {
		t.Fatal(err)
	}
	write := func(p string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gone := []string{r.path, filepath.Join(wd, "main.tf")}
	write(gone[1])
	for _, p := range []string{
		filepath.Join(dir, "aurora.repos.yaml"), filepath.Join(dir, "aurora.layer.yaml"),
		filepath.Join(dir, "aurora.pending.json"), filepath.Join(dir, "aurora.yaml.bak-20261222T000000Z"),
		filepath.Join(dir, "aurora.repos.yaml.bak-20261222T000000Z-2"),
		filepath.Join(cache, "shared-config", "aurora.json"), filepath.Join(cache, "project-repos", "aurora.json"),
		filepath.Join(cache, "project-check", "aurora.json"), filepath.Join(cache, "recipes", "aurora", "r.json"),
	} {
		gone = append(gone, write(p))
	}
	stay := []string{
		write(filepath.Join(dir, "aurora-2.yaml")), write(filepath.Join(dir, "aurora.yaml.bak")),
	}
	at := time.Now()
	for _, p := range []string{"aurora", "aurora-2"} {
		if err := localcfg.RecordCheckout(os.Getenv, p, localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/app"}, "/srv/src/"+p, at); err != nil {
			t.Fatal(err)
		}
		if err := localcfg.RecordUpdate(os.Getenv, p, localcfg.UpdateProject{At: at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := localcfg.WriteDefaultProject(os.Getenv, "aurora"); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, "proj-1234\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, p := range gone {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range stay {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s went: %v", p, err)
		}
	}
	checkouts, err := localcfg.LoadCheckouts(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	record, err := localcfg.LoadUpdateRecord(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	def, err := localcfg.ReadDefaultProject(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := checkouts.Projects["aurora"]; ok || checkouts.Projects["aurora-2"] == nil {
		t.Errorf("checkouts = %v", checkouts.Projects)
	}
	if _, ok := record.Projects["aurora"]; ok || len(record.Projects) != 1 || def != "" {
		t.Errorf("update record = %v, default = %q", record.Projects, def)
	}
	for _, want := range []string{"left in place: the default database", "for you to do: delete fp-1 yourself"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestProjectDestroyNamesTheGitCredentials(t *testing.T) {
	r := newDestroyRig(t)
	data, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := strings.Replace(string(data), "provider: github,", "provider: github, github_app_id: \"4242\",", 1) +
		"bitbucket_tokens:\n  - { name: bb-main, type: workspace, coverage: [\"acme/*\"] }\n"
	if err := os.WriteFile(r.path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, "proj-1234\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"access token bb-main", "GitHub App 4242"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

func TestProjectDestroyRechecksRunsBeforeTheCloud(t *testing.T) {
	r := newDestroyRig(t)
	r.f.appendConfig(t, "orchestrator_daemon: true\n")
	r.onQuiesce = func() error { r.seedRun(); return nil }
	_, err := r.run(t, "proj-1234\n")
	if err == nil || !strings.Contains(err.Error(), "started meanwhile") {
		t.Fatalf("err = %v", err)
	}
	if r.quiesced != 1 || r.apply != 0 {
		t.Fatalf("quiesced %d, applied %d", r.quiesced, r.apply)
	}
	lc, _, err := localcfg.LoadProject(os.Getenv, "aurora")
	if err != nil || lc.OrchestratorDaemon {
		t.Errorf("the daemon was not turned off first: %v", err)
	}
}

func TestProjectDestroyPendingNeedsNoDatabase(t *testing.T) {
	r := newDestroyRig(t)
	r.dropBudget(t)
	r.plan = func(p *infra.TeardownPlan) error { p.Pending, p.Created = true, true; return nil }
	if out, err := r.run(t, "proj-1234\n"); err != nil || r.apply != 1 {
		t.Fatalf("applied %d: %v\n%s", r.apply, err, out)
	}
}

// A failed delete keeps the config; a project already pending deletion is
// neither paused nor asked about runs.
func TestProjectDestroyKeepsTheConfigAndSkipsAPendingProjectsReads(t *testing.T) {
	r := newDestroyRig(t)
	r.onApply = func() error { return errors.New("quota") }
	if _, err := r.run(t, "proj-1234\n"); err == nil || !strings.Contains(err.Error(), "config is kept") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(r.path); err != nil {
		t.Fatal(err)
	}
	r.onApply, r.quiesced = nil, 0
	r.plan = func(p *infra.TeardownPlan) error { p.Pending, p.Created = true, true; return nil }
	r.seedRun()
	if out, err := r.run(t, "proj-1234\n"); err != nil || r.quiesced != 0 {
		t.Fatalf("quiesced %d: %v\n%s", r.quiesced, err, out)
	}
}

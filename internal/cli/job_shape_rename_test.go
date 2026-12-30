package cli

//fugaro:labels sharedcfg,config,project

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	oldJobShapesBlock   = "profiles:\n  standard: { cpu: 2, memory: 4Gi }\n"
	oldJobShapesRefusal = "profiles is now job_shapes: run fugaro update"
)

// TestOldBucketProjectConfigIsRefused: a published project config that still
// says profiles is refused by name by the read, a pull, a diff and a publish,
// and stays as it was: never cut, never read as a project with no job shapes.
func TestOldBucketProjectConfigIsRefused(t *testing.T) {
	noAgentSession(t)
	a, _ := newCfgMachines(t)
	a.use()
	old := string(mustObject(a.r)) + oldJobShapesBlock
	a.r.put(old)
	marker := `{"version":1,"name":"belong","gcp_project":"fugaro-belong"}`
	if err := a.r.bucket().Put(context.Background(), infra.ProjectMarkerObject, []byte(marker), "application/json"); err != nil {
		t.Fatal(err)
	}
	if _, err := parseProjectDoc([]byte(old), SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket}); err == nil || !strings.HasSuffix(err.Error(), oldJobShapesRefusal) {
		t.Errorf("the read = %v", err)
	}
	if _, err := a.r.fetch(); err == nil || !strings.Contains(err.Error(), oldJobShapesRefusal) {
		t.Errorf("the bucket's read = %v", err)
	}
	lc := a.r.lc()
	lc.Endpoints.Storage = a.r.g.URL + "/storage/v1/"
	if _, _, _, _, err := readAgentView(context.Background(), lc); err == nil || err.Error() != oldJobShapesRefusal {
		t.Errorf("an agent session's read = %v", err)
	}
	before, versions := a.fileText(), a.r.versions()
	// `config pull` reads them: TestPullSettlesAClashOnTheOldNames.
	for _, cmd := range []string{"diff"} {
		out, err := a.run("config", cmd)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), oldJobShapesRefusal) || strings.Contains(err.Error(), "rollback") {
			t.Errorf("config %s = %v\n%s", cmd, err, out)
		}
	}
	a.r.edit("max_parallel: 20", "max_parallel: 25")
	if _, err := a.r.publish(projectPublishOptions{}); err == nil || err.Error() != "nothing was published: the published project config: "+oldJobShapesRefusal {
		t.Errorf("publish = %v", err)
	}
	if got := string(mustObject(a.r)); got != old || a.r.versions() != versions {
		t.Errorf("a refused command wrote the object:\n%s", got)
	}
	a.r.edit("max_parallel: 25", "max_parallel: 20")
	if a.fileText() != before {
		t.Errorf("a refused command wrote the working copy:\n%s", a.fileText())
	}
}

// TestRollbackBeforeTheRenameIsRefused: a generation of either document that
// holds an old key name is never published again.
func TestRollbackBeforeTheRenameIsRefused(t *testing.T) {
	want := func(gen string) string {
		return "nothing was published: generation " + gen + " is from before the rename: choose a later one"
	}
	t.Run("project", func(t *testing.T) {
		a, _, _ := rollbackRig(t)
		now := string(mustObject(a.r))
		a.r.put(now + oldJobShapesBlock)
		_, gen := a.r.object()
		a.r.put(now)
		before := a.r.versions()
		out, err := a.run("config", "rollback", itoa64(gen), "--document", "project")
		if err == nil || err.Error() != want(itoa64(gen)) || a.r.versions() != before {
			t.Errorf("rollback = %v\n%s", err, out)
		}
	})
	t.Run("repo settings", func(t *testing.T) {
		a, _, doc := layerRollbackRig(t)
		b := a.r.bucket()
		put := func(text string) int64 {
			t.Helper()
			_, gen, err := b.ReadMaxStrict(context.Background(), config.ReposKey, config.ReposMaxBytes)
			if err != nil {
				t.Fatal(err)
			}
			if gen, err = b.ReplaceIfType(context.Background(), config.ReposKey, []byte(text), "application/yaml", gen, nil); err != nil {
				t.Fatal(err)
			}
			return gen
		}
		gen := put(strings.NewReplacer("default_template:", "default_profile:", "templates:", "profiles:").Replace(doc))
		last := put(doc)
		out, err := a.run("config", "rollback", itoa64(gen), "--document", "layer")
		if err == nil || err.Error() != want(itoa64(gen)) {
			t.Errorf("rollback = %v\n%s", err, out)
		}
		if _, now, err := b.ReadMaxStrict(context.Background(), config.ReposKey, config.ReposMaxBytes); err != nil || now != last {
			t.Errorf("the refused rollback wrote generation %d (%v)", now, err)
		}
	})
}

// TestAnOldFileSaysRunUpdate: a local config that still says profiles is named
// by every command that selects it but `config pull`, never reported as no
// project selected, and stays as it was.
func TestAnOldFileSaysRunUpdate(t *testing.T) {
	noAgentSession(t)
	a, _ := newCfgMachines(t)
	a.use()
	data, err := os.ReadFile(a.cfg)
	if err != nil {
		t.Fatal(err)
	}
	old := string(data) + oldJobShapesBlock
	if err := os.WriteFile(a.cfg, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	for _, args := range [][]string{
		{"apply"}, {"config", "status"}, {"config", "diff"}, {"config", "history"}, {"config", "repos"},
		{"config", "publish"}, {"config", "rollback", "1"}, {"runs", "ls", "--repo", "github/acme/app"},
	} {
		out, err := a.run(args...)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), oldJobShapesRefusal) || strings.Contains(err.Error(), "selected") {
			t.Errorf("%v = %v\n%s", args, err, out)
		}
	}
	if got, err := os.ReadFile(a.cfg); err != nil || string(got) != old {
		t.Errorf("a refused command wrote the file:\n%s", got)
	}
}

// TestSecurityPathsRefusesAnOldProjectConfig: a config read as absent would
// name another base branch, so the list would be another ref's.
func TestSecurityPathsRefusesAnOldProjectConfig(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, oldJobShapesBlock)
	if _, err := securityBaseBranch(context.Background(), "acme/app"); err == nil || !strings.Contains(err.Error(), oldJobShapesRefusal) {
		t.Errorf("base branch = %v", err)
	}
}

// TestRetiredProjectProfileNamesJobShape: every shape of the old command line
// is refused naming the new command, and the old name is on no help page.
func TestRetiredProjectProfileNamesJobShape(t *testing.T) {
	for _, args := range [][]string{nil, {"ls", "--json"}, {"add", "big", "--cpu", "4", "--memory", "8Gi"}, {"rm", "big"}, {"--help"}} {
		_, _, err := execute(t, append([]string{"project", "profile"}, args...)...)
		if ExitCode(err) != ExitUserError || err.Error() != "fugaro project profile is now fugaro project job-shape" {
			t.Errorf("project profile %v: err = %v", args, err)
		}
	}
	out, _, err := execute(t, "project", "--help")
	if err != nil || strings.Contains(out, "\n  profile ") || !strings.Contains(out, "\n  job-shape ") {
		t.Errorf("project --help (%v):\n%s", err, out)
	}
}

// TestJobProfileFlagNamesJobShape: the old flag is refused naming the new one,
// and writes nothing.
func TestJobProfileFlagNamesJobShape(t *testing.T) {
	settingsWriteHomeWith(t, projectReposListConfig)
	before := readFileString(t, os.Getenv("FUGARO_CONFIG"))
	for _, args := range [][]string{{"--job-profile", "big", "--cpu", "4"}, {"--job-profile=big"}} {
		_, _, err := execute(t, append([]string{"project", "repos", "set"}, args...)...)
		if ExitCode(err) != ExitUserError || err.Error() != "--job-profile is now --job-shape: pass --job-shape <name>" {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	if got := readFileString(t, os.Getenv("FUGARO_CONFIG")); got != before {
		t.Errorf("the refused flag wrote the config:\n%s", got)
	}
}

// TestPublishNeverCarriesTheOldKeyFromTheBase: the published base's profiles is
// no unknown key to put back into what this machine publishes.
func TestPublishNeverCarriesTheOldKeyFromTheBase(t *testing.T) {
	got := string(withBaseUnknownKeys([]byte("name: belong\n"), []byte("name: belong\nnewer: 1\n"+oldJobShapesBlock)))
	if strings.Contains(got, "profiles") || !strings.Contains(got, "newer: 1") {
		t.Errorf("withBaseUnknownKeys = %q", got)
	}
	if !localcfg.RenamedKey("profiles") || retiredProjectKey("profiles") {
		t.Error("profiles is cut as a retired key, not refused as a renamed one")
	}
}

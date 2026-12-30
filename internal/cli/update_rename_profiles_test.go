package cli

//fugaro:labels sharedcfg,config,update

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/task"
)

var toOldRepos = strings.NewReplacer("default_template:", "default_profile:", "templates:", "profiles:")

var toNewRepos = strings.NewReplacer("default_profile:", "default_template:", "profiles:", "templates:")

// oldConfigFile makes the config at path one a release before the rename wrote.
func oldConfigFile(t *testing.T, path string) string {
	t.Helper()
	text := readWhole(t, path)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += oldJobShapesBlock
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return text
}

// oldFiles makes both of this machine's files ones on the old names.
func (p *pinRig) oldFiles(t *testing.T) (cfg, repos string) {
	t.Helper()
	repos = toOldRepos.Replace(testProjectLayer)
	if err := os.WriteFile(localLayerPath(t), []byte(repos), 0o600); err != nil {
		t.Fatal(err)
	}
	return oldConfigFile(t, p.cfg), repos
}

// oldBucket publishes both documents on the old names and records them here.
func (p *pinRig) oldBucket(t *testing.T) {
	t.Helper()
	gen := p.moveProject(t, []byte(string(p.projectBytes)+oldJobShapesBlock))
	lg := p.moveRepos(t, toOldRepos.Replace(testProjectLayer))
	setConfigJoined(t, p.cfg, func(s string) string {
		return strings.NewReplacer(
			"project_config_generation: "+strconv.FormatInt(p.projectGen, 10), "project_config_generation: "+strconv.FormatInt(gen, 10),
			`layer_generation: "`+strconv.FormatInt(p.layerGen, 10)+`"`, `layer_generation: "`+strconv.FormatInt(lg, 10)+`"`).Replace(s)
	})
	p.projectGen, p.layerGen = gen, lg
}

func (p *pinRig) moveRepos(t *testing.T, text string) int64 {
	t.Helper()
	ctx := context.Background()
	_, gen, err := p.bucket.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if gen, err = p.bucket.ReplaceIfType(ctx, config.ReposKey, []byte(text), "application/yaml", gen, nil); err != nil {
		t.Fatal(err)
	}
	return gen
}

func (p *pinRig) object(t *testing.T, key string) string {
	t.Helper()
	data, _, err := p.bucket.ReadMaxStrict(context.Background(), key, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func backups(t *testing.T, path string) []string {
	t.Helper()
	got, err := filepath.Glob(path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func holds(t *testing.T, files []string, text string) bool {
	t.Helper()
	for _, f := range files {
		if readWhole(t, f) == text {
			return true
		}
	}
	return false
}

// newNames fails when a file of this machine still has an old name, or lost
// what it said under one.
func (p *pinRig) newNames(t *testing.T) {
	t.Helper()
	cfg, repos := readWhole(t, p.cfg), readWhole(t, localLayerPath(t))
	if _, changed, err := renamedProjectConfig([]byte(cfg)); changed || err != nil || !strings.Contains(cfg, "job_shapes:") {
		t.Errorf("the project config was not renamed (%v):\n%s", err, cfg)
	}
	if _, changed, err := renamedReposSettings([]byte(repos)); changed || err != nil || !strings.Contains(repos, "\ntemplates:") || !strings.Contains(repos, "default_template: svc") {
		t.Errorf("the repo settings were not renamed (%v):\n%s", err, repos)
	}
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := lc.JobShapes["standard"]; !ok || s.Memory != "4Gi" {
		t.Errorf("the job shape was lost: %v", lc.JobShapes)
	}
}

func TestUpdateRenamesThisMachinesFiles(t *testing.T) {
	p := newPinRig(t)
	cfg, repos := p.oldFiles(t)
	all := p.update(t) + updateLogs(t)
	p.newNames(t)
	if !holds(t, backups(t, p.cfg), cfg) || !holds(t, backups(t, localLayerPath(t)), repos) {
		t.Error("a file was renamed with no backup of what it said")
	}
	renamed, pinned := strings.Index(all, "renamed profiles to job_shapes in "+p.cfg), strings.Index(all, "config pinned: ")
	if renamed < 0 || pinned < renamed || !strings.Contains(all, "renamed profiles to templates in "+localLayerPath(t)) {
		t.Errorf("each file is not named in one line before the pin:\n%s", all)
	}
}

func TestUpdateRenamesOnce(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	p.oldFiles(t)
	p.update(t)
	p.newNames(t)
	cfg, repos := readWhole(t, p.cfg), readWhole(t, localLayerPath(t))
	n := len(backups(t, p.cfg)) + len(backups(t, localLayerPath(t)))
	if out := p.update(t); strings.Contains(out, "renamed profiles") {
		t.Errorf("the second update renamed again:\n%s", out)
	}
	if readWhole(t, p.cfg) != cfg || readWhole(t, localLayerPath(t)) != repos {
		t.Error("the second update wrote a file")
	}
	if got := len(backups(t, p.cfg)) + len(backups(t, localLayerPath(t))); got != n {
		t.Errorf("%d backups after the second update, want %d", got, n)
	}
}

func TestUpdateCheckReadsOldNamesAndWritesNothing(t *testing.T) {
	for _, args := range [][]string{{"update", "--check"}, {"update", "--plan-only"}} {
		t.Run(args[1], func(t *testing.T) {
			p := newPinRig(t)
			p.oldBucket(t)
			cfg, repos := p.oldFiles(t)
			out, errOut, err := executeStdin(t, "", args...)
			if strings.Contains(out+errOut, "is now job_shapes") || (err != nil && (args[1] == "--plan-only" || strings.Contains(err.Error(), "profiles"))) {
				t.Errorf("%v = %v\n%s%s", args, err, out, errOut)
			}
			if got := readWhole(t, p.cfg); got != cfg {
				t.Errorf("a run that writes nothing wrote the config:\n%s", lineDiff(cfg, got))
			}
			if got := readWhole(t, localLayerPath(t)); got != repos {
				t.Errorf("a run that writes nothing wrote the repo settings:\n%s", lineDiff(repos, got))
			}
			if got := backups(t, p.cfg); len(got) != 0 {
				t.Errorf("a run that writes nothing left %v", got)
			}
		})
	}
}

func TestStampGuardReadsAnOldConfig(t *testing.T) {
	r, db := stampGuardRig(t)
	stampNode(db, "9.0.0")
	cfg := oldConfigFile(t, r.cfg)
	refuseBelowTheStamp(t, "9.0.0", "update")
	if readWhole(t, r.cfg) != cfg {
		t.Error("an update the fence refused wrote the config")
	}
}

func TestMachineOnlyUpdateRenames(t *testing.T) {
	r, db := nonAdminRig(t)
	oldConfigFile(t, r.cfg)
	before, seeded := db.Value("/"), len(r.gcs.Requests())
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || !saysMachineOnly(out) {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got := readWhole(t, r.cfg); !strings.Contains(got, "\njob_shapes:") || strings.Contains(got, "profiles:") {
		t.Errorf("the config was not renamed:\n%s", got)
	}
	nothingWritten(t, r, db, before, seeded)
}

// stopsOnOldNames runs an agent's update that must refuse and change nothing.
func (p *pinRig) stopsOnOldNames(t *testing.T, want string, args ...string) {
	t.Helper()
	if len(args) == 0 {
		args = []string{"update"}
	}
	t.Setenv("CLAUDECODE", "1")
	cfg, repos := readWhole(t, p.cfg), readWhole(t, localLayerPath(t))
	calls, seeded := len(p.calls(t)), len(p.gcs.Requests())
	out, errOut, err := executeStdin(t, "", args...)
	if err == nil || !strings.Contains(err.Error(), want) || len([]rune(err.Error())) > 140 {
		t.Fatalf("%v = %v, want %q in at most 140 characters\n%s%s", args, err, want, out, errOut)
	}
	if readWhole(t, p.cfg) != cfg || readWhole(t, localLayerPath(t)) != repos || len(p.calls(t)) != calls {
		t.Error("the refused update changed something")
	}
	for _, rq := range p.gcs.Requests()[seeded:] {
		if rq.Method != "GET" {
			t.Errorf("the refused update wrote to Cloud Storage: %s %s", rq.Method, rq.Path)
		}
	}
}

func TestAgentUpdateStopsOnOldPublishedNames(t *testing.T) {
	const terminal = "in your own terminal"
	t.Run("project config", func(t *testing.T) {
		p := newPinRig(t)
		p.oldFiles(t)
		p.moveProject(t, []byte(string(p.projectBytes)+oldJobShapesBlock))
		p.stopsOnOldNames(t, "the published project config still says profiles; run fugaro update "+terminal)
	})
	t.Run("repo settings", func(t *testing.T) {
		p := newPinRig(t)
		p.moveRepos(t, toOldRepos.Replace(testProjectLayer))
		p.stopsOnOldNames(t, "the published repo settings use old key names; run fugaro update "+terminal)
	})
	t.Run("repo settings under their old object name", func(t *testing.T) {
		p := newPinRig(t)
		ctx := context.Background()
		if err := p.bucket.Delete(ctx, config.ReposKey); err != nil {
			t.Fatal(err)
		}
		if _, err := p.bucket.Create(ctx, legacyReposKey, []byte(toOldRepos.Replace(testProjectLayer)), "application/yaml"); err != nil {
			t.Fatal(err)
		}
		p.stopsOnOldNames(t, "the published repo settings use old key names")
	})
	// Nothing but runInit's own check stops these.
	for _, args := range [][]string{{"setup"}, {"setup", "--config-only"}, {"setup", "--publish-config"},
		{"update", "--config-only"}, {"update", "--publish-config"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			p := newPinRig(t)
			p.oldFiles(t)
			p.moveProject(t, []byte(string(p.projectBytes)+oldJobShapesBlock))
			p.stopsOnOldNames(t, "the published project config still says profiles; run fugaro update "+terminal, args...)
		})
	}
	t.Run("both keys", func(t *testing.T) {
		p := newPinRig(t)
		p.moveProject(t, []byte(string(p.projectBytes)+oldJobShapesBlock+"job_shapes: {}\n"))
		p.stopsOnOldNames(t, terminal)
	})
	t.Run("unreadable repo settings", func(t *testing.T) {
		p := newPinRig(t)
		p.moveRepos(t, "profiles: [\n")
		p.stopsOnOldNames(t, "could not be read (it is invalid); run it "+terminal)
	})
	t.Run("a repository", func(t *testing.T) {
		p := newPinRig(t)
		p.oldFiles(t)
		p.moveProject(t, []byte(string(p.projectBytes)+oldJobShapesBlock))
		t.Setenv("CLAUDECODE", "1")
		oldOpener := layerBucketOpener
		layerBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
			return p.gcs.Bucket(t, "fugaro-runs-"+initProject), nil
		}
		t.Cleanup(func() { layerBucketOpener = oldOpener })
		dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", "oauth", initProjectName, "")+"gcp_project: "+initProject+"\n")
		cfg := readWhole(t, p.cfg)
		if _, _, err := executeStdin(t, "", "update", "--repo", dir); err == nil || !strings.Contains(err.Error(), "still says profiles") {
			t.Errorf("update --repo = %v", err)
		}
		if readWhole(t, p.cfg) != cfg {
			t.Error("the refused update changed the config")
		}
	})
}

func TestAgentUpdateRenamesLocalFilesOnceThePublishedOnesAre(t *testing.T) {
	p := newPinRig(t)
	p.moveProject(t, []byte(string(p.projectBytes)+"job_shapes:\n  standard: { cpu: 2, memory: 4Gi }\n"))
	p.oldFiles(t)
	t.Setenv("CLAUDECODE", "1")
	p.update(t)
	p.newNames(t)
}

func TestAgentCheckIgnoresTheFilesBucketURL(t *testing.T) {
	p := newPinRig(t)
	p.moveProject(t, []byte(string(p.projectBytes)+oldJobShapesBlock))
	p.gcs.Bucket(t, "another-bucket")
	p.appendConfig(t, "bucket_url: gs://another-bucket\n")
	p.stopsOnOldNames(t, "still says profiles")
}

func TestAgentUpdateStopsBeforeTheMachineOnlyPath(t *testing.T) {
	r, db := nonAdminRig(t)
	cfg := oldConfigFile(t, r.cfg)
	agentSession(t)
	old := agentReposRead
	agentReposRead = func(context.Context, *localcfg.Config) ([]byte, error) {
		return []byte(toOldRepos.Replace(testProjectLayer)), nil
	}
	t.Cleanup(func() { agentReposRead = old })
	before, seeded := db.Value("/"), len(r.gcs.Requests())
	out, _, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "someone who can converge must run fugaro update") || len([]rune(err.Error())) > 140 || saysMachineOnly(out) {
		t.Fatalf("update = %v\n%s", err, out)
	}
	if readWhole(t, r.cfg) != cfg {
		t.Error("the refused update changed the config")
	}
	nothingWritten(t, r, db, before, seeded)
}

func TestRestoreRenames(t *testing.T) {
	r, _ := newRestoreRig(t)
	restoreManagedOld(r)
	oldConfigFile(t, r.cfg)
	repos, err := localcfg.ReposFile(os.Getenv, initProjectName)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(repos), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(repos, []byte(strings.Replace(toOldRepos.Replace(testProjectLayer), initProject, newProj, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	recordRestoreApply(t, r)
	_, root := restoreCheckout(t)
	defer config.ReadOldNames()()
	if out, err := restoreStepsWith(t, r, initProjectName+"\n"+"y\n", root); err != nil {
		t.Fatalf("the restore: %v\n%s", err, out)
	}
	for _, f := range []string{r.cfg, repos} {
		if got := readWhole(t, f); strings.Contains(got, "profiles:") || strings.Contains(got, "default_profile:") {
			t.Errorf("%s still has an old name:\n%s", f, got)
		}
	}
	if !strings.Contains(readWhole(t, r.cfg), "\njob_shapes:") {
		t.Error("the restore lost the job shapes")
	}
}

// TestRestoreCommandReadsOldNames: the command itself turns the old names on.
func TestRestoreCommandReadsOldNames(t *testing.T) {
	r, _ := newRestoreRig(t)
	oldConfigFile(t, r.cfg)
	if _, _, err := executeStdin(t, "", "restore", newProj, t.TempDir()); err == nil || strings.Contains(err.Error(), "profiles") {
		t.Errorf("restore = %v", err)
	}
}

// TestRestoreIsFencedOnTheOldNames: the root's own fence cannot read a config
// on the old names, so the restore asks it again.
func TestRestoreIsFencedOnTheOldNames(t *testing.T) {
	for _, names := range []string{"old", "new"} {
		t.Run(names, func(t *testing.T) {
			r, db := stampGuardRig(t)
			stampNode(db, "9.0.0")
			if names == "old" {
				oldConfigFile(t, r.cfg)
			}
			cfg, before, seeded := readWhole(t, r.cfg), db.Value("/"), len(r.gcs.Requests())
			refuseBelowTheStamp(t, "9.0.0", "restore", newProj, t.TempDir())
			if readWhole(t, r.cfg) != cfg || len(backups(t, r.cfg)) != 0 {
				t.Error("a restore the fence refused wrote the config")
			}
			nothingWritten(t, r, db, before, seeded)
		})
	}
}

// TestPublishRenamesAnOldPublishedConfig: a published config that differs from
// this machine's only by the old name is written again. Compared by the names
// this command reads, it would count as published already.
func TestPublishRenamesAnOldPublishedConfig(t *testing.T) {
	noAgentSession(t)
	a, _ := newCfgMachines(t)
	a.use()
	a.r.put(string(mustObject(a.r)) + oldJobShapesBlock)
	setConfigJoined(t, a.cfg, func(s string) string {
		return strings.Replace(s, a.r.lc().ProjectConfigGeneration, `""`, 1)
	})
	defer config.ReadOldNames()()
	res, err := a.r.publish(projectPublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(mustObject(a.r)); !res.Written || strings.Contains(got, "\nprofiles:") || !strings.Contains(got, "\njob_shapes:") {
		t.Errorf("written %v, the bucket holds:\n%s", res.Written, got)
	}
}

func TestPinAcceptsOldPublishedDocuments(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	p.oldFiles(t)
	all := p.update(t) + updateLogs(t)
	want := "config pinned: layer generation " + strconv.FormatInt(p.layerGen, 10) + ", project generation " + strconv.FormatInt(p.projectGen, 10)
	if !strings.Contains(all, want) {
		t.Errorf("the old documents were not pinned (%q):\n%s", want, all)
	}
	if strings.Contains(all, "not pinned") {
		t.Errorf("an old document was refused:\n%s", all)
	}
}

// TestPullWithAnOldMergeBaseHasNoConflict: this machine and the published
// document both dropped the old name since the base, and a teammate changed
// one shape.
func TestPullWithAnOldMergeBaseHasNoConflict(t *testing.T) {
	t.Run("pull", func(t *testing.T) {
		noAgentSession(t)
		a, b := newCfgMachines(t)
		b.use()
		doc := string(mustObject(b.r))
		b.r.put(doc + oldJobShapesBlock)
		_, gen := b.r.object()
		setConfigJoined(t, b.cfg, func(s string) string {
			lc := b.r.lc()
			return strings.Replace(s, lc.ProjectConfigGeneration, itoa64(gen), 1) + "job_shapes:\n  standard: { cpu: 2, memory: 4Gi }\n"
		})
		a.r.put(doc + "job_shapes:\n  standard: { cpu: 2, memory: 8Gi }\n")
		if out, err := b.run("config", "pull"); err != nil {
			t.Fatalf("pull: %v\n%s", err, out)
		}
		if got := b.r.lc().JobShapes["standard"].Memory; got != "8Gi" {
			t.Errorf("the teammate's shape is %q here, want 8Gi", got)
		}
	})
	t.Run("update", func(t *testing.T) {
		p := newPinRig(t)
		p.oldBucket(t)
		p.oldFiles(t)
		p.moveProject(t, []byte(string(p.projectBytes)+"job_shapes:\n  standard: { cpu: 2, memory: 8Gi }\n"))
		p.moveRepos(t, strings.Replace(testProjectLayer, "sh test.sh", "sh test2.sh", 1))
		p.update(t)
		lc, err := localcfg.Load(p.cfg)
		if err != nil || lc.JobShapes["standard"].Memory != "8Gi" {
			t.Errorf("the teammate's shape did not arrive (%v): %v", err, lc)
		}
		if got := readWhole(t, localLayerPath(t)); !strings.Contains(got, "sh test2.sh") || strings.Contains(got, "profiles:") {
			t.Errorf("the teammate's command did not arrive:\n%s", got)
		}
	})
}

func TestUpdateUnrecordedRepoSettingsOldBucket(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	setConfigJoined(t, p.cfg, func(s string) string {
		return strings.Replace(s, `layer_generation: "`+strconv.FormatInt(p.layerGen, 10)+"\"\n", "", 1)
	})
	p.oldFiles(t)
	p.update(t)
	p.newNames(t)
}

// TestUpdateFromACheckoutWithAnOldBucket: the published config on the old
// names answers for a machine with no local config, and the first publish of
// the file it starts merges with it. The two halves run apart because a config
// made from a checkout has no fake endpoints.
func TestUpdateFromACheckoutWithAnOldBucket(t *testing.T) {
	t.Run("the installation comes from the bucket", func(t *testing.T) {
		p := newPinRig(t)
		p.oldBucket(t)
		t.Cleanup(checkoutNamedProjects.Clear)
		old := sharedFetch
		sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
			lc, err := parseProjectDoc([]byte(p.object(t, infra.ProjectConfigObject)),
				SharedAnchor{Name: initProjectName, GCPProject: initProject, Bucket: "fugaro-runs-" + initProject})
			return lc, "", err
		}
		oldOwned := ownedInstallationName
		ownedInstallationName = func(context.Context, *localcfg.Config) (string, error) { return initProjectName, nil }
		t.Cleanup(func() { sharedFetch, ownedInstallationName = old, oldOwned })
		t.Chdir(repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", initProjectName, "")+"gcp_project: "+initProject+"\n"))
		os.Unsetenv("FUGARO_CONFIG")
		if _, _, err := executeStdin(t, "", "update"); err != nil && strings.Contains(err.Error(), "job_shapes") {
			t.Errorf("update = %v", err)
		}
		done := config.ReadOldNames()
		defer done()
		r := &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, in: bufio.NewReader(strings.NewReader("")), cmd: NewRootCmd()}
		if taken, err := r.takeCheckoutInstallation(t.Context()); !taken || err != nil {
			t.Errorf("the published config did not answer: %v, %v", taken, err)
		}
	})
	t.Run("its first publish merges", func(t *testing.T) {
		noAgentSession(t)
		a, _ := newCfgMachines(t)
		a.use()
		a.r.put(string(mustObject(a.r)) + oldJobShapesBlock)
		setConfigJoined(t, a.cfg, func(s string) string {
			return strings.Replace(s, a.r.lc().ProjectConfigGeneration, `""`, 1)
		})
		defer config.ReadOldNames()()
		if _, err := a.r.publish(projectPublishOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := readWhole(t, a.cfg); strings.Contains(got, "profiles:") || a.r.lc().JobShapes["standard"].Memory != "4Gi" {
			t.Errorf("the published job shape did not arrive under its new name:\n%s", got)
		}
	})
}

func TestUpdateRenamesUnderTheOldRepoSettingsName(t *testing.T) {
	p := newPinRig(t)
	p.oldFiles(t)
	if err := os.Rename(localLayerPath(t), legacyPath(t)); err != nil {
		t.Fatal(err)
	}
	p.update(t)
	p.newNames(t)
	if _, err := os.Stat(legacyPath(t)); !os.IsNotExist(err) {
		t.Errorf("the old file is still there: %v", err)
	}
}

func TestOtherCommandsStillRefuseOldNames(t *testing.T) {
	p := newPinRig(t)
	p.oldFiles(t)
	for _, args := range [][]string{{"apply"}, {"config", "status"}, {"runs", "ls"}, {"budget", "resume", "--all"}} {
		if _, _, err := executeStdin(t, "", args...); err == nil || !strings.Contains(err.Error(), oldJobShapesRefusal) {
			t.Errorf("%v = %v", args, err)
		}
	}
	_, _, _ = executeStdin(t, "", "update", "--check")
	if config.ReadsOldNames() {
		t.Error("the old names stay readable after the command that reads them")
	}
}

// TestUpdateRenamesOrLeavesTheFileAsItWas: what cannot be renamed is refused
// naming the file and the edit, and neither file changes.
func TestUpdateRenamesOrLeavesTheFileAsItWas(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		cfg, repos func(string) string
	}{
		{"both keys in the config", "profiles and job_shapes are both set: keep one", func(s string) string { return s + "job_shapes: {}\n" }, nil},
		{"both keys in the repo settings", "profiles and templates are both set: keep one", nil, func(s string) string { return s + "templates: {}\n" }},
		{"an anchored key", "rename profiles to job_shapes by hand", func(s string) string { return strings.Replace(s, "\nprofiles:", "\n&k profiles:", 1) }, nil},
		{"a tagged key", "rename profiles to job_shapes by hand", func(s string) string { return strings.Replace(s, "\nprofiles:", "\n!!str profiles:", 1) }, nil},
		{"the second of the two keys", "rename profiles to templates by hand", nil, func(s string) string { return strings.Replace(s, "\nprofiles:", "\n&k profiles:", 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPinRig(t)
			cfg, repos := p.oldFiles(t)
			at := p.cfg
			if tc.cfg != nil {
				cfg = tc.cfg(cfg)
			} else {
				repos, at = tc.repos(repos), localLayerPath(t)
			}
			for f, text := range map[string]string{p.cfg: cfg, localLayerPath(t): repos} {
				if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := executeStdin(t, "", "update")
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), at) {
				t.Errorf("update = %v, want %q naming %s", err, tc.want, at)
			}
			if readWhole(t, p.cfg) != cfg || readWhole(t, localLayerPath(t)) != repos {
				t.Error("a refused rename wrote a file")
			}
		})
	}
}

// TestRenamedReposSettingsIsBothKeysOrNeither: a second key that cannot be
// renamed gives the original bytes back.
func TestRenamedReposSettingsIsBothKeysOrNeither(t *testing.T) {
	src := []byte("default_profile: svc\n&k profiles: {}\n")
	out, changed, err := renamedReposSettings(src)
	if err == nil || changed || !bytes.Equal(out, src) {
		t.Errorf("= %q, %v, %v", out, changed, err)
	}
	for _, s := range []string{"", "---\n", "null\n", "~\n"} {
		if out, changed, err := renamedReposSettings([]byte(s)); err != nil || changed || string(out) != s {
			t.Errorf("%q = %q, %v, %v", s, out, changed, err)
		}
	}
}

// TestSecurityPathsReadsACachedLayerOnTheOldNames: a copy kept from before the
// rename still answers with the project's rows.
func TestSecurityPathsReadsACachedLayerOnTheOldNames(t *testing.T) {
	securityCheckout(t, "acme/app", securityAnchoredYAML)
	entry := localcfg.SharedCacheEntry{GCPProject: "proj-1234", Bucket: "fugaro-runs-proj-1234", CheckedAt: time.Now(),
		YAML: securityProjectLayerYAML + "templates: {}\n"}
	if err := localcfg.SaveReposCache(os.Getenv, "aurora", entry); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "fugaro", "project-repos", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("cache files = %v, %v", files, err)
	}
	was := strings.Replace(readWhole(t, files[0]), "templates:", "profiles:", 1)
	if err := os.WriteFile(files[0], []byte(was), 0o600); err != nil || !strings.Contains(was, "profiles:") {
		t.Fatal(err, was)
	}
	rows := securityRows(securityDoc(t, "security", "paths"))
	if got := rows[len(rows)-1]; got.name != "settlements" {
		t.Errorf("the last row = %+v, want the project's own", got)
	}
	if err := renameThisMachinesFiles(&bytes.Buffer{}, "", "aurora"); err != nil {
		t.Fatal(err)
	}
	if got := readWhole(t, files[0]); strings.Contains(got, "profiles:") {
		t.Errorf("the update left the old name in the cached copy:\n%s", got)
	}
}

func TestBudgetKillReadsOldNames(t *testing.T) {
	f := newBudgetFixture(t, "")
	// The node of the release behind: a kill is what stops it too.
	f.db.Set(projectpolicy.PathShared(), map[string]any{"version": projectpolicy.Version - 1, "budget": map[string]any{"mode": "enforce", "per_run_usd": 5}})
	cfg := oldConfigFile(t, os.Getenv("FUGARO_CONFIG"))
	if _, _, err := execute(t, "budget", "kill", "--all"); err != nil {
		t.Fatal(err)
	}
	if k, _ := f.db.Value(budget.PathKillGlobal).(map[string]any); k["on"] != true {
		t.Errorf("switch = %v", k)
	}
	if readWhole(t, os.Getenv("FUGARO_CONFIG")) != cfg {
		t.Error("the kill wrote the config")
	}
}

// TestOldPublishedNamesSayRunUpdate: no refusal of an old published document
// sends its reader to a rollback, which would refuse, or to an upgrade.
func TestOldPublishedNamesSayRunUpdate(t *testing.T) {
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234"}
	err := publishedLayerRefusal([]byte(toOldRepos.Replace(testProjectLayer)), lc)
	if err == nil || !strings.Contains(err.Error(), "run fugaro update") || strings.Contains(err.Error(), "rollback") || strings.Contains(err.Error(), "upgrade") {
		t.Errorf("old names = %v", err)
	}
	err = publishedLayerRefusal([]byte(testProjectLayer+"profiles: {}\n"), lc)
	if err == nil || !strings.Contains(err.Error(), "profiles and templates are both set") || !strings.Contains(err.Error(), "rollback") || len([]rune(err.Error())) > 140 {
		t.Errorf("both names = %v", err)
	}
	t.Run("a rollback with no later generation", func(t *testing.T) {
		a, _, _ := rollbackRig(t)
		a.r.put(string(mustObject(a.r)) + oldJobShapesBlock)
		_, gen := a.r.object()
		if _, err := a.run("config", "rollback", itoa64(gen), "--document", "project"); err == nil || !strings.HasSuffix(err.Error(), "is from before the rename: run fugaro update") {
			t.Errorf("rollback = %v", err)
		}
	})
}

// TestUpdateLeavesAnUnreadRepositoryAsItWas: a repository whose fugaro.yaml has
// the old names is not read, not even to plan. The update succeeds, names it,
// and leaves its published mapping, its job and its image as they were.
func TestUpdateLeavesAnUnreadRepositoryAsItWas(t *testing.T) {
	const key, entry = "github/" + anywhereSandbox + "/web", "team"
	node := currentNode()
	node["allow_repos"] = []string{"github/" + anywhereApp, "github/" + anywhereSandbox}
	node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{"github/" + anywhereSandbox: entry})
	node["workflow_images"] = policyMapBlockOn(t, projectpolicy.WorkflowImages{key: entry})
	r := newAnywhereRig(t, node)
	r.forge.mu.Lock()
	r.forge.files[anywhereSandbox] = map[string]string{repofiles.YAML: strings.Replace(anywhereSandboxYAML, "web: {", "web: { job_profile: standard, profile: svc,", 1)}
	r.forge.mu.Unlock()
	oldConfigFile(t, anywhereConfigPath())
	slug, err := task.Slug("github", anywhereSandbox)
	if err != nil {
		t.Fatal(err)
	}
	job, img := enrolledJobName(slug), "us-east5-docker.pkg.dev/proj-1234/fugaro/"+slug+"-web:1"
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	r.run.SetJob(job, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: "web"}, img)

	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out+errOut, anywhereSandbox) || !strings.Contains(out+errOut, "rename it in fugaro.yaml") {
		t.Errorf("the update does not name the repository and the edit:\n%s%s", out, errOut)
	}
	p := publishedNodeOf(t, r)
	if p.WorkflowImages[key] != entry || p.RepoImages["github/"+anywhereSandbox] != entry {
		t.Errorf("the published mapping moved: %v, %v", p.WorkflowImages, p.RepoImages)
	}
	for _, rq := range r.run.Requests() {
		if rq.Method != http.MethodGet && strings.Contains(rq.Path, job) {
			t.Errorf("the repository's job was written: %s %s", rq.Method, rq.Path)
		}
	}
	if got := readWhole(t, anywhereConfigPath()); strings.Contains(got, "\nprofiles:") || !strings.Contains(got, "\njob_shapes:") {
		t.Errorf("the project config was not renamed:\n%s", got)
	}
}

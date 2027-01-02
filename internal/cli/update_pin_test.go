package cli

//fugaro:labels sharedcfg

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// pinRig is an update's world with the project's two documents published on
// the fake runs bucket the converge's own storage points at.
type pinRig struct {
	*initRig
	bucket       *blobx.Bucket
	layerGen     int64
	projectGen   int64
	projectBytes []byte
}

func newPinRig(t *testing.T) *pinRig { return newPinRigWith(t, true) }

// newPinRigWith publishes the project document only when withProject is set:
// without it the installation is the one of the release behind.
func newPinRigWith(t *testing.T, withProject bool) *pinRig {
	t.Helper()
	r := updateRig(t)
	fakeTerminal(t)
	name := "fugaro-runs-" + initProject
	b := r.gcs.Bucket(t, name)
	old, oldRec := sharedBucketOpener, openRecordBucket
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, name), nil }
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, name), nil }
	t.Cleanup(func() { sharedBucketOpener, openRecordBucket = old, oldRec })
	p := &pinRig{initRig: r, bucket: b}
	lg, err := b.Create(context.Background(), config.ReposKey, []byte(testProjectLayer), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	p.layerGen = lg
	p.projectBytes = p.ourProjectDocument(t)
	recordLayer(t, testProjectLayer, strconv.FormatInt(lg, 10))
	if !withProject {
		return p
	}
	if p.projectGen, err = b.Create(context.Background(), infra.ProjectConfigObject, p.projectBytes, "application/yaml"); err != nil {
		t.Fatal(err)
	}
	p.appendConfig(t, "project_config_generation: "+strconv.FormatInt(p.projectGen, 10)+"\n")
	return p
}

// ourProjectDocument is the project keys of this rig's config, as a publish
// writes them.
func (p *pinRig) ourProjectDocument(t *testing.T) []byte {
	t.Helper()
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if lc.RegistryHost == "" {
		if lc.RegistryHost, err = infra.RegistryHost(lc); err != nil {
			t.Fatal(err)
		}
	}
	lc.Build.ServiceAccount = ""
	return projectDocOf(t, lc)
}

// moveProject is another operator's publish of the project document.
func (p *pinRig) moveProject(t *testing.T, data []byte) int64 {
	t.Helper()
	_, gen, err := p.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if gen, err = p.bucket.ReplaceIfType(context.Background(), infra.ProjectConfigObject, data, "application/yaml", gen, nil); err != nil {
		t.Fatal(err)
	}
	return gen
}

func (p *pinRig) update(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	return out + errOut
}

func TestUpdatePinsBothGenerations(t *testing.T) {
	p := newPinRig(t)
	all := p.update(t)
	want := "config pinned: layer generation " + strconv.FormatInt(p.layerGen, 10) + ", project generation " + strconv.FormatInt(p.projectGen, 10)
	if log := updateLogs(t); !strings.Contains(log, want) {
		t.Errorf("the log does not name the pinned generations (%q):\n%s%s", want, all, log)
	}
}

func TestUpdateWithNoLeaseStillPins(t *testing.T) {
	p := newPinRig(t)
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &initRun{o: &initOptions{}, w: &out, lc: lc}
	if err := r.pinConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.lease != nil || !strings.Contains(out.String(), "config pinned: layer generation") || r.pin.projectGen != p.projectGen {
		t.Errorf("a run with no lease did not pin and name the generations: %q %+v", out.String(), r.pin)
	}
}

func TestUpdateConflictRefusesBeforeAnyStage(t *testing.T) {
	p := newPinRig(t)
	p.moveProject(t, []byte(strings.Replace(string(p.projectBytes), "max_parallel: 20", "max_parallel: 30", 1)))
	p.appendConfig(t, "max_parallel: 10\n")
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the update went on over a conflict:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), "fugaro config pull") || !strings.Contains(err.Error(), "max_parallel") {
		t.Errorf("the refusal does not name the key and config pull: %v", err)
	}
	if work := p.work(t); len(work) > 0 {
		t.Errorf("terraform ran before the conflict was refused: %v", work)
	}
}

func TestUpdateConvergesTheReleaseBehind(t *testing.T) {
	p := newPinRigWith(t, false)
	all := p.update(t)
	if strings.Contains(all, "project generation") {
		t.Errorf("a project document nobody published was pinned:\n%s", all)
	}
	data, gen, err := p.bucket.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatalf("the update did not create the project document: %v\n%s", err, all)
	}
	if !strings.Contains(string(data), "gcp_project: proj-1234") {
		t.Errorf("the created document is not the project's keys:\n%s", data)
	}
	if got := string(readJoined(t, p.cfg)); !strings.Contains(got, "project_config_generation: "+strconv.FormatInt(gen, 10)) {
		t.Errorf("the file does not record the generation the update created (%d):\n%s", gen, got)
	}
	if again := p.update(t); !strings.Contains(again, "project generation "+strconv.FormatInt(gen, 10)) {
		t.Errorf("the next update does not pin what the first one created:\n%s", again)
	}
}

func TestNewerDocumentVersionKeepsTheLastPull(t *testing.T) {
	p := newPinRig(t)
	p.moveProject(t, []byte(strings.Replace(string(p.projectBytes), "version: 3", "version: 99", 1)))
	all := p.update(t)
	if !strings.Contains(all, "brew upgrade") || !strings.Contains(all, "last pulled") {
		t.Errorf("the newer version is not named with the fix:\n%s", all)
	}
	if !strings.Contains(all, "project generation "+strconv.FormatInt(p.projectGen, 10)) {
		t.Errorf("the update did not apply the last pulled generation (%d):\n%s", p.projectGen, all)
	}
}

func TestMidRunPublishOnAMovedBucketWritesNothing(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 10\n")
	theirs := []byte(strings.Replace(string(p.projectBytes), "max_parallel: 20", "max_parallel: 30", 1))
	old := projectPublishRace
	t.Cleanup(func() { projectPublishRace = old })
	moved := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if !moved {
			moved = true
			p.moveProject(t, theirs)
		}
	}
	all := p.update(t)
	if !moved {
		t.Fatalf("the converge did not publish the changed key:\n%s", all)
	}
	if _, todo, _ := strings.Cut(all, "To do"); !strings.Contains(todo, pinMovedTodo) {
		t.Errorf("the owed publish is not in the To do list:\n%s", all)
	}
	if !strings.Contains(all, pinMovedLine) {
		t.Errorf("the moved bucket is not named:\n%s", all)
	}
	data, _, err := p.bucket.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil || string(data) != string(theirs) {
		t.Errorf("the update wrote over a document published since its plan: %v\n%s", err, data)
	}
}

// agentRun is an initRun holding the view setProject reads in an agent session.
func agentRun(t *testing.T, p *pinRig) (*initRun, *localcfg.Config) {
	t.Helper()
	t.Setenv("CLAUDECODE", "1")
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(""))
	r := &initRun{cmd: cmd, o: &initOptions{}, w: io.Discard}
	r.setProject(lc)
	return r, lc
}

func (p *pinRig) publishedTheirMaxParallel(t *testing.T, n string) int64 {
	t.Helper()
	return p.moveProject(t, []byte(strings.Replace(string(p.projectBytes), "max_parallel: 20", "max_parallel: "+n, 1)))
}

func TestAgentConvergeAppliesTheLastPulledDocument(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	gen := p.publishedTheirMaxParallel(t, "33")
	r, lc := agentRun(t, p)
	if r.agentViewErr != nil || lc.MaxParallel != 33 || r.agentGen != gen {
		t.Errorf("the view is not the published document: max_parallel %d, gen %d (want %d), %v", lc.MaxParallel, r.agentGen, gen, r.agentViewErr)
	}
	if lc.User != "test@example.com" {
		t.Errorf("a personal key did not survive the overlay: %q", lc.User)
	}
}

func TestAgentConvergeKeepsUnpublishedKeysInTheFile(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	t.Setenv("CLAUDECODE", "1")
	all := p.update(t)
	if got := readFileString(t, p.cfg); !strings.Contains(got, "max_parallel: 7") {
		t.Errorf("an agent session's converge rewrote an unpublished key:\n%s", got)
	}
	if !strings.Contains(all, "max_parallel) wait for the owner") {
		t.Errorf("the unpublished key is not named for the owner:\n%s", all)
	}
}

func TestAgentRepoEnrolmentKeepsUnpublishedKeys(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	r, lc := agentRun(t, p)
	old, err := localcfg.ReadConfigFile(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	next := *lc
	next.Repos = map[string]localcfg.Repo{"acme/sandbox": lc.Repos["acme/sandbox"], "acme/extra": {Provider: "bitbucket", BaseBranch: "main", Workflows: []string{"web"}}}
	if err := r.writeLocalConfig(&next, p.cfg, old, true); err != nil {
		t.Fatal(err)
	}
	got := readFileString(t, p.cfg)
	if !strings.Contains(got, "max_parallel: 7") || !strings.Contains(got, "acme/extra") {
		t.Errorf("the write lost an unpublished key or the stage's own:\n%s", got)
	}
}

func TestAgentConvergeWithNoRecordReadsTheBucket(t *testing.T) {
	p := newPinRig(t)
	p.publishedTheirMaxParallel(t, "33")
	f := filepath.Join(filepath.Dir(p.cfg), "norecord.yaml")
	body := regexp.MustCompile(`(?m)^project_config_generation:.*\n`).ReplaceAll(readJoined(t, p.cfg), nil)
	if err := os.WriteFile(f, body, 0o600); err != nil {
		t.Fatal(err)
	}
	p.cfg = f
	t.Setenv("FUGARO_CONFIG", f)
	if _, lc := agentRun(t, p); lc.MaxParallel != 33 {
		t.Errorf("a file with no record did not read the bucket's document: %d", lc.MaxParallel)
	}
}

func TestAgentRecordNamingAnOlderGenerationIsIgnored(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	got := strings.Replace(readFileString(t, p.cfg), strconv.FormatInt(p.projectGen, 10), "1", 1)
	if err := os.WriteFile(p.cfg, []byte(got), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, lc := agentRun(t, p); lc.MaxParallel != 33 {
		t.Errorf("an older generation in the file put the file live: %d", lc.MaxParallel)
	}
}

func TestAgentNonDefaultBucketDoesNotReadTheFile(t *testing.T) {
	p := newPinRig(t)
	p.publishedTheirMaxParallel(t, "33")
	p.appendConfig(t, "bucket_url: gs://another-bucket\n")
	if _, lc := agentRun(t, p); lc.MaxParallel != 33 {
		t.Errorf("the agent's own bucket_url moved the view: %d", lc.MaxParallel)
	}
}

func TestAgentUnreadableDefaultBucketRefuses(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	setConfigJoined(t, p.cfg, func(s string) string {
		return strings.Replace(s, p.gcs.URL+"/storage/v1/", dead.URL+"/storage/v1/", 1)
	})
	r, lc := agentRun(t, p)
	if r.agentViewErr == nil || lc.MaxParallel == 33 {
		t.Fatalf("an unreadable default bucket did not hold a refusal: %v", r.agentViewErr)
	}
	if _, err := r.lockTheDoor(context.Background(), lc); err == nil || !strings.Contains(err.Error(), "your own terminal") {
		t.Errorf("the door did not refuse naming the owner's terminal: %v", err)
	}
	if _, err := r.runStages(context.Background(), nil, initflow.Options{}); err == nil {
		t.Error("the stage loop ran on an unreadable view")
	}
}

func TestAgentCustomBucketInstallationReadsTheFile(t *testing.T) {
	p := newPinRigWith(t, false)
	p.appendConfig(t, "max_parallel: 7\n")
	if r, lc := agentRun(t, p); r.agentViewErr != nil || lc.MaxParallel != 7 || r.agentPub != nil {
		t.Errorf("with no document in the default bucket the file is the view: %d %v", lc.MaxParallel, r.agentViewErr)
	}
}

func TestAgentUpdateWithNoDocumentYet(t *testing.T) {
	p := newPinRigWith(t, false)
	t.Setenv("CLAUDECODE", "1")
	if all := p.update(t); !strings.Contains(all, "no project config is published yet") {
		t.Errorf("the agent was not told the owner's update creates the document:\n%s", all)
	}
}

func TestAgentUpdateAppliesThePublishedDocument(t *testing.T) {
	p := newPinRig(t)
	gen := p.publishedTheirMaxParallel(t, "33")
	t.Setenv("CLAUDECODE", "1")
	if all := p.update(t); !strings.Contains(all, "project generation "+strconv.FormatInt(gen, 10)) {
		t.Errorf("the agent's update did not pin the published generation %d:\n%s", gen, all)
	}
}

func TestAgentStagesAfterARecordReadThePull(t *testing.T) {
	p := newPinRig(t)
	p.appendConfig(t, "max_parallel: 7\n")
	p.publishedTheirMaxParallel(t, "33")
	r, lc := agentRun(t, p)
	old, _ := os.ReadFile(p.cfg)
	if err := os.WriteFile(p.cfg, append(old, []byte("# edited by an earlier step\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	old, _ = localcfg.ReadConfigFile(p.cfg)
	next := *lc
	if err := r.writeLocalConfig(&next, p.cfg, old, true); err != nil {
		t.Fatal(err)
	}
	if lc.MaxParallel != 33 {
		t.Errorf("the engine's view lost the pulled key: %d", lc.MaxParallel)
	}
}

// noAgentView is a world with no published project document to read.
func noAgentView(t *testing.T) {
	t.Helper()
	old := agentViewRead
	agentViewRead = func(context.Context, *localcfg.Config) (*localcfg.Config, int64, []byte, bool, error) {
		return nil, 0, nil, false, nil
	}
	t.Cleanup(func() { agentViewRead = old })
}

// An agent's unpublished base_images entry is never put back into the engine's
// view by the images stage's reload of the file (R28).
func TestAgentImagesRecordKeepsThePulledBaseImages(t *testing.T) {
	p := newPinRigWith(t, false)
	p.appendConfig(t, "base_images:\n  "+config.BaseKind+": example.com/agent/base-go:1\n")
	r, lc := agentRun(t, p)
	pub := *lc
	pub.BaseImages = map[string]string{config.BaseKind: "example.com/pub/base-go:1"}
	r.agentPub = &pub
	lc.BaseImages = pub.BaseImages
	s := &imagesStage{e: &initEngine{r: r, lc: lc, path: p.cfg}}
	_, _, err := s.record(context.Background(), []planned{{item: imageItem{label: config.BaseKind, kind: config.BaseKind, version: "1"}, pin: "example.com/new/base-go:1", digest: "sha256:aa"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.e.lc.BaseImages[config.BaseKind]; got != "example.com/pub/base-go:1" {
		t.Errorf("the engine took the agent's unpublished base image: %q", got)
	}
}

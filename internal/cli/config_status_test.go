package cli

//fugaro:labels sharedcfg,layer,config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// cfgMachine is one operator's config file and config home, beside the rig's
// shared fake bucket.
type cfgMachine struct {
	r    *pubRig
	cfg  string
	xdg  string
	name string
}

// use makes this machine the one the next command runs as.
func (m *cfgMachine) use() {
	m.r.t.Setenv("FUGARO_CONFIG", m.cfg)
	m.r.t.Setenv("XDG_CONFIG_HOME", m.xdg)
	m.r.t.Setenv("XDG_STATE_HOME", filepath.Join(m.xdg, "state"))
	m.r.t.Setenv("XDG_CACHE_HOME", filepath.Join(m.xdg, "cache"))
	m.r.path = m.cfg
}

func (m *cfgMachine) layerFile() string {
	m.use()
	p, err := localcfg.ReposFile(os.Getenv, "belong")
	if err != nil {
		m.r.t.Fatal(err)
	}
	return p
}

func (m *cfgMachine) writeLayer(text string) {
	p := m.layerFile()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		m.r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		m.r.t.Fatal(err)
	}
}

func (m *cfgMachine) layerText() string {
	data, err := os.ReadFile(m.layerFile())
	if err != nil {
		m.r.t.Fatal(err)
	}
	return string(data)
}

func (m *cfgMachine) run(args ...string) (string, error) {
	m.use()
	out, errOut, err := executeStdin(m.r.t, "", args...)
	return out + errOut, err
}

func (m *cfgMachine) fileText() string { m.use(); return m.r.file() }

// publishReposFile publishes this machine's layer file the way the door does.
func (m *cfgMachine) publishReposFile() error {
	m.use()
	lc := m.r.lc()
	data, err := os.ReadFile(m.layerFile())
	if err != nil {
		return err
	}
	l, ps := config.ParseProjectRepos(data, config.ReposAnchor{})
	if len(ps) > 0 {
		m.r.t.Fatalf("layer fixture invalid: %v", ps)
	}
	var w bytes.Buffer
	_, err = publishRepos(context.Background(), &w, m.r.bucket(), l, true, nil,
		layerRecord{path: policyConfigPath(lc), lc: lc, file: m.layerFile()}, nil)
	return err
}

func belongLayer() string {
	return strings.NewReplacer("aurora", "belong", "proj-1234", "fugaro-belong").Replace(testProjectLayer)
}

// newCfgMachines is two operators of one project, both at the same published
// state of both documents.
func newCfgMachines(t *testing.T) (a, b *cfgMachine) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	a = &cfgMachine{r: r, cfg: r.path, xdg: t.TempDir(), name: "a"}
	bcfg := filepath.Join(t.TempDir(), "belong.yaml")
	if err := os.WriteFile(bcfg, []byte(projProjectKeys+"user: you@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b = &cfgMachine{r: r, cfg: bcfg, xdg: t.TempDir(), name: "b"}
	a.writeLayer(belongLayer())
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	a.use()
	r.mustPublish()
	// B reads both documents once, as a first pull does.
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("the first pull: %v\n%s", err, out)
	}
	return a, b
}

func (m *cfgMachine) statusDoc() configStatusDoc {
	m.r.t.Helper()
	out, err := m.run("config", "status", "--json")
	if err != nil {
		m.r.t.Fatalf("status: %v\n%s", err, out)
	}
	var doc configStatusDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		m.r.t.Fatalf("status document: %v\n%s", err, out)
	}
	return doc
}

func (d configStatusDoc) of(name string) configDocStatus {
	for _, x := range d.Documents {
		if x.Document == name {
			return x
		}
	}
	return configDocStatus{}
}

func TestStatusShowsUnpublishedAndMoved(t *testing.T) {
	a, b := newCfgMachines(t)
	for _, name := range []string{docLayer, docProject} {
		if st := b.statusDoc().of(name); st.Unpublished || st.Moved || !st.Published {
			t.Fatalf("%s after a pull = %+v, want up to date", name, st)
		}
	}
	b.edit("max_parallel: 20", "max_parallel: 25")
	b.writeLayer(belongOf(layerWithRounds("2")))
	if doc := b.statusDoc(); !doc.of(docProject).Unpublished || doc.of(docProject).Moved {
		t.Errorf("a local edit = %+v, want unpublished and not moved", doc.of(docProject))
	}
	a.edit("scheduler_region: us-east5", "scheduler_region: europe-west1")
	a.mustPublish()
	doc := b.statusDoc()
	if st := doc.of(docProject); !st.Moved || !st.Unpublished {
		t.Errorf("another publish = %+v, want moved and unpublished", st)
	}
	if doc.of(docLayer).Moved {
		t.Errorf("the layer moved though nobody published it: %+v", doc.of(docLayer))
	}
	out, err := b.run("config", "status")
	if err != nil || !strings.Contains(out, "project: the bucket moved") || !strings.Contains(out, "unpublished changes") {
		t.Errorf("the text answer = %q, %v", out, err)
	}
}

func TestStatusWritesNothingForConfig(t *testing.T) {
	_, b := newCfgMachines(t)
	b.edit("max_parallel: 20", "max_parallel: 25")
	before, layerBefore := b.fileText(), b.layerText()
	versions := b.r.versions()
	for _, args := range [][]string{{"config", "status"}, {"config", "status", "--json"}, {"config", "diff"}} {
		if out, err := b.run(args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	if b.fileText() != before || b.layerText() != layerBefore {
		t.Error("a read wrote a working copy")
	}
	if b.r.versions() != versions {
		t.Error("a read wrote the bucket")
	}
}

func TestDiffIsKeyLevel(t *testing.T) {
	_, b := newCfgMachines(t)
	b.edit("max_parallel: 20", "max_parallel: 25")
	out, err := b.run("config", "diff", "--document", "project")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "project: changed max_parallel: 20 -> 25" {
		t.Errorf("diff = %q, want the one changed key", out)
	}
	if out, _ := b.run("config", "diff", "--document", "layer"); out != "" {
		t.Errorf("an unchanged layer printed %q", out)
	}
	if _, err := b.run("config", "diff", "--document", "other"); err == nil {
		t.Error("an unknown document was accepted")
	}
}

func TestPullMergesIntoTheWorkingCopy(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("scheduler_region: us-east5", "scheduler_region: europe-west1")
	a.mustPublish()
	b.edit("max_parallel: 20", "max_parallel: 25")
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	f := b.fileText()
	if !strings.Contains(f, "scheduler_region: europe-west1") || !strings.Contains(f, "max_parallel: 25") {
		t.Errorf("the working copy lacks one side of the merge:\n%s", f)
	}
	if got, want := b.r.lc().ProjectConfigGeneration, strconv.FormatInt(func() int64 { _, g := b.r.object(); return g }(), 10); got != want {
		t.Errorf("the recorded generation = %s, want %s", got, want)
	}
	if st := b.statusDoc().of(docProject); st.Moved || !st.Unpublished {
		t.Errorf("after the pull = %+v, want not moved, and the local edit still unpublished", st)
	}
}

func TestPullConflictLeavesTheWorkingCopy(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	b.edit("max_parallel: 20", "max_parallel: 25")
	before := b.fileText()
	out, err := b.run("config", "pull")
	if err == nil || !strings.Contains(err.Error(), "--ours or --theirs") || !strings.Contains(out, "max_parallel: base 20, yours 25, published 40") {
		t.Fatalf("a conflict = %v\n%s", err, out)
	}
	if b.fileText() != before {
		t.Error("a conflict wrote the working copy")
	}
	if _, err := b.run("config", "pull", "--theirs"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.fileText(), "max_parallel: 40") {
		t.Errorf("--theirs kept the local value:\n%s", b.fileText())
	}
}

func TestPullRefusalSaysNothingWasPulled(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	b.edit("max_parallel: 20", "max_parallel: 25")
	_, err := b.run("config", "pull")
	if err == nil || !strings.HasPrefix(err.Error(), "nothing was pulled: ") || strings.Contains(err.Error(), "published:") {
		t.Fatalf("a pull refusal = %v", err)
	}
}

func TestPullLeavesPersonalKeys(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	// A published document that carries a personal key does not move this one's.
	data, _ := a.r.object()
	a.use()
	a.r.put(string(data) + "user: other@example.com\ncommit_name: Other\n")
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	f := b.fileText()
	if !strings.Contains(f, "user: you@example.com") || strings.Contains(f, "other@example.com") || strings.Contains(f, "commit_name") {
		t.Errorf("a pull touched a personal key:\n%s", f)
	}
	if !strings.Contains(f, "max_parallel: 40") {
		t.Errorf("the project key did not land:\n%s", f)
	}
}

func TestPullRefusesAnInvalidDocumentWithoutEchoingIt(t *testing.T) {
	_, b := newCfgMachines(t)
	b.use()
	b.r.put("version: 3\nname: belong\ngcp_project: elsewhere\nmax_parallel: [shh-not-a-value]\n")
	before := b.fileText()
	out, err := b.run("config", "pull")
	if err == nil || strings.Contains(err.Error()+out, "shh-not-a-value") {
		t.Fatalf("an invalid document = %v\n%s", err, out)
	}
	if b.fileText() != before {
		t.Error("an invalid document was pulled")
	}
}

func TestTwoMachinesDifferentKeysBothLand(t *testing.T) {
	for _, order := range []string{"ab", "ba"} {
		t.Run(order, func(t *testing.T) {
			a, b := newCfgMachines(t)
			a.edit("max_parallel: 20", "max_parallel: 25")
			a.writeLayer(belongOf(layerWithRounds("2")))
			b.edit("scheduler_region: us-east5", "scheduler_region: europe-west1")
			b.writeLayer(belongOf(layerWithRigor("critical")))
			m := map[byte]*cfgMachine{'a': a, 'b': b}
			for i := range order {
				mc := m[order[i]]
				mc.use()
				if _, err := mc.r.publish(projectPublishOptions{}); err != nil {
					t.Fatalf("machine %c: %v", order[i], err)
				}
				if err := mc.publishReposFile(); err != nil {
					t.Fatalf("machine %c layer: %v", order[i], err)
				}
			}
			a.use()
			got, _ := a.r.object()
			doc := docKeys(t, got)
			if doc["max_parallel"] != 25 || doc["scheduler_region"] != "europe-west1" {
				t.Errorf("the document = %v, want both machines' keys", doc)
			}
			layer, _, _ := a.r.bucket().Read(context.Background(), config.ReposKey)
			if !strings.Contains(string(layer), "review_rounds: 2") || !strings.Contains(string(layer), "default: critical") {
				t.Errorf("the layer lacks one machine's key:\n%s", layer)
			}
		})
	}
}

func TestTwoMachinesSameKeySecondRefused(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 25")
	b.edit("max_parallel: 20", "max_parallel: 30")
	a.use()
	a.mustPublish()
	_, gen := a.r.object()
	before := b.fileText()
	b.use()
	if _, err := b.r.publish(projectPublishOptions{}); err == nil || !strings.Contains(err.Error(), "max_parallel") {
		t.Fatalf("the second publisher = %v, want a refusal naming the key", err)
	}
	if _, g := b.r.object(); g != gen {
		t.Errorf("the refused publish moved the object to %d", g)
	}
	if b.fileText() != before {
		t.Error("the refused publish wrote the working copy")
	}
}

func TestThreeSetsOneGeneration(t *testing.T) {
	a, _ := newCfgMachines(t)
	a.use()
	layerVersions := func() int {
		v, err := a.r.bucket().ListVersions(context.Background(), config.ReposKey)
		if err != nil {
			t.Fatal(err)
		}
		return len(v)
	}
	pv, lv := a.r.versions(), layerVersions()
	// Three edits that each owe a publish, then the one publish of each document.
	a.edit("max_parallel: 20", "max_parallel: 21")
	a.edit("max_parallel: 21", "max_parallel: 22")
	a.edit("max_parallel: 22", "max_parallel: 23")
	a.writeLayer(belongOf(layerWithRounds("3")))
	a.mustPublish()
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	if a.r.versions() != pv+1 || layerVersions() != lv+1 {
		t.Errorf("one publish of each wrote %d project and %d layer generations, want one each", a.r.versions()-pv, layerVersions()-lv)
	}
}

func (m *cfgMachine) edit(old, new string) { m.use(); m.r.edit(old, new) }
func (m *cfgMachine) mustPublish()         { m.use(); m.r.mustPublish() }

func belongOf(s string) string {
	return strings.NewReplacer("aurora", "belong", "proj-1234", "fugaro-belong").Replace(s)
}

func TestDiffAndStatusRefuseAnInvalidPublishedDocumentWithoutEchoingIt(t *testing.T) {
	_, b := newCfgMachines(t)
	// A fresh machine has no recorded base, so the published bytes are the base.
	b.edit("project_config_generation:", "# was project_config_generation:")
	b.r.put("version: 3\nname: belong\ngcp_project: elsewhere\nscheduler_region: shh-not-a-value\n")
	for _, args := range [][]string{{"config", "diff", "--document", "project"}, {"config", "status"}} {
		out, err := b.run(args...)
		if err == nil || strings.Contains(err.Error()+out, "shh-not-a-value") || strings.Contains(err.Error()+out, "elsewhere") {
			t.Errorf("%v = %v\n%s, want a refusal that quotes nothing of the document", args, err, out)
		}
	}
}

func TestPullWritesNeitherDocumentIfOneConflicts(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	a.writeLayer(belongOf(layerWithRounds("4")))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	b.edit("max_parallel: 20", "max_parallel: 25")
	cfg, layer := b.fileText(), b.layerText()
	if out, err := b.run("config", "pull"); err == nil {
		t.Fatalf("a project conflict was pulled:\n%s", out)
	}
	if b.fileText() != cfg || b.layerText() != layer {
		t.Error("a conflict in one document wrote the other")
	}
}

// layerNeeding is settings whose template needs a workflow_secrets entry, and
// nexusEntry is that entry.
func layerNeeding(t *testing.T) string {
	return belongOf(layerWithTemplates(t, "    secrets: [{ name: nexus-username, env: NEXUS_USERNAME }]\n"))
}

const nexusEntry = "workflow_secrets:\n  nexus-username: { allow_data_to: [acme/app] }\n"

// TestPullTakesTheEntryTheSettingsNeed: the entry arrives with the project
// config of the same pull (#6791).
func TestPullTakesTheEntryTheSettingsNeed(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20\n", "max_parallel: 20\n"+nexusEntry)
	a.mustPublish()
	a.writeLayer(layerNeeding(t))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	cfg, layer := b.fileText(), b.layerText()

	// A failed write of the settings leaves the old config beside the old file.
	dir := filepath.Dir(b.layerFile())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if out, err := b.run("config", "pull"); err == nil {
		t.Fatalf("the settings were not writable, so this proves nothing:\n%s", out)
	}
	if b.fileText() != cfg || b.layerText() != layer {
		t.Error("a failed write of the settings left a new project config beside them")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	if !strings.Contains(b.fileText(), "nexus-username") || !strings.Contains(b.layerText(), "NEXUS_USERNAME") {
		t.Errorf("the pull lacks a document:\n%s\n%s", b.fileText(), b.layerText())
	}
}

// TestPullNamesTheEntryNobodyPublished: valid settings that need an entry are
// no reason to undo them (#6791).
func TestPullNamesTheEntryNobodyPublished(t *testing.T) {
	a, b := newCfgMachines(t)
	a.writeLayer(layerNeeding(t))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	cfg, layer := b.fileText(), b.layerText()
	out, err := b.run("config", "pull")
	if err == nil || !strings.Contains(err.Error(), "add workflow_secrets.nexus-username") || strings.Contains(err.Error(), "rollback") || len(err.Error()) > 140 {
		t.Fatalf("the refusal does not name the entry alone: %v\n%s", err, out)
	}
	if b.fileText() != cfg || b.layerText() != layer {
		t.Error("a refused pull wrote a document")
	}
	// The entry this machine has is enough, though the project config lacks it.
	b.edit("max_parallel: 20\n", "max_parallel: 20\n"+nexusEntry)
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull with the entry added: %v\n%s", err, out)
	}
}

// TestPullRefusesSettingsOnlyTheOldConfigSatisfies: an entry the pull takes
// away does not count, or the next command refuses what was written (#6963).
func TestPullRefusesSettingsOnlyTheOldConfigSatisfies(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20\n", "max_parallel: 20\n"+nexusEntry)
	a.mustPublish()
	a.writeLayer(layerNeeding(t))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	a.edit("workflow_secrets:\n    nexus-username: {allow_data_to: [acme/app]}\n", "")
	a.mustPublish()
	cfg, layer := b.fileText(), b.layerText()
	out, err := b.run("config", "pull")
	if err == nil || !strings.Contains(err.Error(), "workflow_secrets.nexus-username") {
		t.Fatalf("pull = %v, want a refusal naming the entry\n%s", err, out)
	}
	if b.fileText() != cfg || b.layerText() != layer {
		t.Error("a refused pull wrote a document")
	}
}

func TestPullWithAnUnreadableBaseWritesNothing(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	b.edit("max_parallel: 20", "max_parallel: 25")
	before := b.fileText()
	cfgReadGeneration = func(context.Context, *blobx.Bucket, string, int64) ([]byte, error) {
		return nil, errors.New("connection reset")
	}
	t.Cleanup(func() {
		cfgReadGeneration = func(ctx context.Context, bk *blobx.Bucket, key string, gen int64) ([]byte, error) {
			return bk.ReadGeneration(ctx, key, gen)
		}
	})
	for _, args := range [][]string{{"config", "pull", "--theirs"}, {"config", "pull"}, {"config", "status"}, {"config", "diff"}} {
		if out, err := b.run(args...); err == nil {
			t.Errorf("%v with an unreadable base succeeded:\n%s", args, out)
		}
	}
	if b.fileText() != before {
		t.Error("a failed base read still wrote the working copy")
	}
}

func TestPullWithAGoneBaseAdoptsTheirs(t *testing.T) {
	a, b := newCfgMachines(t)
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	b.edit("max_parallel: 20", "max_parallel: 25")
	cfgReadGeneration = func(context.Context, *blobx.Bucket, string, int64) ([]byte, error) {
		return nil, blobx.ErrNotExist
	}
	t.Cleanup(func() {
		cfgReadGeneration = func(ctx context.Context, bk *blobx.Bucket, key string, gen int64) ([]byte, error) {
			return bk.ReadGeneration(ctx, key, gen)
		}
	})
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	if !strings.Contains(b.fileText(), "max_parallel: 40") {
		t.Errorf("the published value was not adopted:\n%s", b.fileText())
	}
}

// With no recorded base a clashing key goes to the side the flag names, and a key
// only the bucket holds is still taken.
func TestPullWithNoBaseHonoursTheNamedSide(t *testing.T) {
	const kept, keptRegion = "  max_parallel: changed 40 -> 25\n", "kept the published scheduler_region"
	for name, tc := range map[string]struct {
		args   []string
		mine   bool
		region string
		says   string
	}{
		"no side":     {nil, false, "europe-west1", keptRegion},
		"--theirs":    {[]string{"--theirs"}, false, "europe-west1", keptRegion},
		"--ours":      {[]string{"--ours"}, true, "us-central1", kept},
		"--ours=KEY":  {[]string{"--ours=max_parallel"}, true, "europe-west1", kept},
		"another KEY": {[]string{"--ours=defaults.rigor"}, false, "europe-west1", keptRegion},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := newCfgMachines(t)
			a.edit("scheduler_region: us-east5", "scheduler_region: europe-west1\nsecret_rotation_days: 60")
			a.edit("max_parallel: 20", "max_parallel: 40")
			a.mustPublish()
			b.edit("max_parallel: 20", "max_parallel: 25")
			b.edit("scheduler_region: us-east5", "scheduler_region: us-central1")
			old := cfgReadGeneration
			t.Cleanup(func() { cfgReadGeneration = old })
			cfgReadGeneration = func(context.Context, *blobx.Bucket, string, int64) ([]byte, error) { return nil, blobx.ErrNotExist }
			out, err := b.run(append([]string{"config", "pull"}, tc.args...)...)
			if err != nil {
				t.Fatalf("pull: %v\n%s", err, out)
			}
			f := b.fileText()
			if strings.Contains(f, "max_parallel: 25") != tc.mine || !strings.Contains(f, "scheduler_region: "+tc.region) || !strings.Contains(f, "secret_rotation_days: 60") {
				t.Errorf("the pulled file:\n%s", f)
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("the pull does not say what it kept:\n%s", out)
			}
		})
	}
}

// What a pull keeps of this machine's is what the next publish sends, so it is
// shown with its values: a person the bucket dropped, and a key only this file holds.
func TestPullShowsWhatTheNextPublishSends(t *testing.T) {
	a, b := newCfgMachines(t)
	both := "max_parallel: 20\nterraform:\n  budget_admins: [user:kept@example.com, user:gone@example.com]\n"
	a.edit("max_parallel: 20\n", both)
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil || strings.Contains(out, "kept from this machine") {
		t.Fatalf("a pull that keeps nothing: %v\n%s", err, out)
	}
	a.edit(", 'user:gone@example.com'", "")
	a.mustPublish()
	b.edit("user:gone@example.com", "user:gone@example.com', 'user:new@example.com")
	b.edit("max_parallel: 20\n", "max_parallel: 20\nsecret_rotation_days: 60\n")
	out, err := b.run("config", "pull", "--ours", "--ours=terraform.budget_admins")
	if err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	for _, want := range []string{
		"kept from this machine; the next publish sends:\n",
		"  terraform.budget_admins: adds user:gone@example.com\n",
		"  terraform.budget_admins: adds user:new@example.com\n",
		"  secret_rotation_days: added 60\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the pull does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "kept@example.com") {
		t.Errorf("the pull lists a person both sides hold:\n%s", out)
	}
}

// What a pull drops of the published list is shown too, and a publish lists nothing.
func TestPullListsRemovedItemsAndAPublishListsNothing(t *testing.T) {
	a, b := newCfgMachines(t)
	a.setBlock("terraform", accessYAML("terraform.budget_admins", "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.setBlock("terraform", accessYAML("terraform.budget_admins", "kept"))
	out, err := b.run("config", "pull")
	if err != nil || !strings.Contains(out, "  terraform.budget_admins: removes user:gone@example.com\n") {
		t.Errorf("the pull does not show the removed item: %v\n%s", err, out)
	}
	b.use()
	var published strings.Builder
	if res, err := b.r.publish(projectPublishOptions{Out: &published}); err != nil || !res.Written {
		t.Fatalf("publish = %+v, %v", res, err)
	}
	if strings.Contains(published.String(), "kept from this machine") {
		t.Errorf("a publish prints the pull's list:\n%s", published.String())
	}
}

// A bare workflow_images is never sent, so it is no change the publish makes.
func TestPullListsNoEmptyImages(t *testing.T) {
	_, b := newCfgMachines(t)
	b.edit("max_parallel: 20\n", "max_parallel: 25\nworkflow_images:\n")
	out, err := b.run("config", "pull")
	if err != nil || !strings.Contains(out, "max_parallel: changed 20 -> 25") || strings.Contains(out, "workflow_images") {
		t.Errorf("pull: %v\n%s", err, out)
	}
}

// The list says what the next publish sends, so a pull refused over the second
// document prints none.
func TestPullListsNothingBeforeARefusal(t *testing.T) {
	a, b := newCfgMachines(t)
	a.writeLayer(strings.Replace(belongLayer(), "max_parallel: 3", "max_parallel: 4", 1))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	b.writeLayer("not: [a layer\n")
	b.edit("max_parallel: 20\n", "max_parallel: 25\n")
	out, err := b.run("config", "pull")
	if err == nil || strings.Contains(out, "kept from this machine") {
		t.Errorf("pull = %v, want a refusal with no list:\n%s", err, out)
	}
}

// accountIDs stand for the people in followup.trusted, which takes no address.
var accountIDs = map[string]string{"kept": `"8881"`, "gone": `"8882"`, "new": `"8883"`}

// accessYAML is one access list holding people, in its block's text.
func accessYAML(key string, people ...string) string {
	items := slices.Clone(people)
	for i, p := range people {
		switch top, _, _ := strings.Cut(key, "."); top {
		case "terraform":
			items[i] = "user:" + p + "@example.com"
		case "mobile_allow":
			items[i] = "{address: " + p + "@example.com, role: admin}"
		case "verifier_accounts":
			items[i] = p + "@example.com"
		case "followup":
			items[i] = accountIDs[p]
		}
	}
	list := ": [" + strings.Join(items, ", ") + "]\n"
	if top, sub, nested := strings.Cut(key, "."); nested {
		return top + ":\n  " + sub + list
	}
	return key + list
}

// setBlock replaces the top-level block of this machine's file, or adds it.
func (m *cfgMachine) setBlock(top, text string) {
	m.use()
	if _, rest, ok := strings.Cut(m.fileText(), "\n"+top+":"); ok {
		lines := strings.SplitAfter(rest, "\n")
		n := 1
		for n < len(lines) && strings.HasPrefix(lines[n], " ") {
			n++
		}
		m.edit("\n"+top+":"+strings.Join(lines[:n], ""), "\n"+text)
		return
	}
	m.edit("max_parallel:", text+"max_parallel:")
}

// A bare --ours never brings back a person the published list dropped; naming the
// key does, and with no base a list the published config lacks is not emptied.
func TestPullOursTakesThePublishedAccessList(t *testing.T) {
	// Written out, so a list dropped from accessKeys fails here.
	for _, key := range []string{"terraform.operators", "terraform.admins", "terraform.budget_admins", "mobile_allow", "verifier_accounts", "followup.trusted"} {
		top, _, _ := strings.Cut(key, ".")
		took, gone := "took the published "+key, "gone@example.com"
		if top == "followup" {
			gone = "8882"
		}
		both, short := accessYAML(key, "kept", "gone"), accessYAML(key, "kept")
		more := accessYAML(key, "kept", "gone", "new")
		type pullCase struct {
			args                  []string
			base, mine, published string
			noBase, gone          bool
			says                  string
		}
		cases := map[string]pullCase{
			"a shorter list":   {[]string{"--ours"}, both, more, short, false, false, took + "; to keep yours, copy only that list back from the backup\n"},
			"named":            {[]string{"--ours", "--ours=" + key}, both, more, short, false, true, "kept from this machine"},
			"no base":          {[]string{"--ours"}, both, more, short, true, false, took + ";"},
			"deleted":          {[]string{"--ours"}, both, more, "", false, false, took + " (none);"},
			"absent, no base":  {[]string{"--ours"}, both, more, "", true, true, "kept from this machine"},
			"deleted, no flag": {nil, both, more, "", false, true, ""},
			"a list, no flag":  {nil, both, more, short, false, true, ""},
		}
		// Another key of the block changed here, and the whole block left the bucket.
		if other := map[string][2]string{
			"terraform": {"  alert_email: a@example.com\n", "  alert_email: b@example.com\n"},
			"followup":  {"  allow_public: false\n", "  allow_public: true\n"},
		}[top]; other[0] != "" {
			cases["the block deleted, the list unchanged here"] = pullCase{[]string{"--ours"}, both + other[0], both + other[1], "", false, false, took + " (none);"}
			cases["only another key left"] = pullCase{[]string{"--ours"}, both, more, top + ":\n" + other[0], false, false, took + " (none);"}
		}
		for name, tc := range cases {
			t.Run(key+"/"+name, func(t *testing.T) {
				a, b := newCfgMachines(t)
				a.setBlock(top, tc.base)
				a.mustPublish()
				if out, err := b.run("config", "pull"); err != nil {
					t.Fatalf("pull: %v\n%s", err, out)
				}
				b.setBlock(top, tc.mine)
				b.edit("max_parallel: 20", "max_parallel: 25")
				a.setBlock(top, tc.published)
				a.edit("max_parallel: 20", "max_parallel: 40")
				a.mustPublish()
				if tc.noBase {
					old := cfgReadGeneration
					t.Cleanup(func() { cfgReadGeneration = old })
					cfgReadGeneration = func(context.Context, *blobx.Bucket, string, int64) ([]byte, error) { return nil, blobx.ErrNotExist }
				}
				out, err := b.run(append([]string{"config", "pull"}, tc.args...)...)
				if (err != nil) != (tc.args == nil) {
					t.Fatalf("pull: %v\n%s", err, out)
				}
				f := b.fileText()
				if strings.Contains(f, gone) != tc.gone || !strings.Contains(f, "max_parallel: 25") {
					t.Errorf("the pulled file:\n%s\n%s", f, out)
				}
				if !strings.Contains(out, tc.says) || strings.Contains(out, took) != strings.HasPrefix(tc.says, took) {
					t.Errorf("the pull does not say %q:\n%s", tc.says, out)
				}
			})
		}
	}
}

// The way back the pull prints sends the one list and reverts nothing else.
func TestPullOursWayBackSendsOnlyThatList(t *testing.T) {
	a, b := newCfgMachines(t)
	const key = "terraform.budget_admins"
	a.setBlock("terraform", accessYAML(key, "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.setBlock("terraform", accessYAML(key, "kept", "gone", "new"))
	a.setBlock("terraform", accessYAML(key, "kept"))
	a.edit("max_parallel: 20", "max_parallel: 40")
	a.mustPublish()
	before, _ := a.r.object()
	out, err := b.run("config", "pull", "--ours")
	if err != nil || !strings.Contains(out, "copy only that list back from the backup") {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.setBlock("terraform", accessYAML(key, "kept", "gone", "new"))
	b.mustPublish()
	after, _ := b.r.object()
	changes, err := configmerge.Diff([]byte(before), []byte(after))
	if err != nil || len(changes) != 1 || changes[0].Key() != key {
		t.Errorf("the publish changed %+v, %v, want %s alone", changes, err, key)
	}
}

func TestConflictKeysAreCapped(t *testing.T) {
	if got := conflictKeys([]string{"a", "b", "c", "d", "e", "f", "g"}); got != "a, b, c, d, e and 2 more" {
		t.Errorf("conflictKeys = %q", got)
	}
}

// An invalid working copy is named, never a panic and never "no executable change".
func TestStatusRefusesAnInvalidWorkingCopy(t *testing.T) {
	check := func(name string, m *cfgMachine, text, want string) {
		t.Helper()
		m.writeLayer(text)
		for _, args := range [][]string{{"config", "status"}, {"config", "status", "--json"}} {
			out, err := m.run(args...)
			if err == nil || ExitCode(err) != ExitUserError || err.Error() != want || out != "" {
				t.Errorf("%s %v: %v\n%s\nwant %q", name, args, err, out, want)
			}
		}
	}
	bogus := belongLayer() + "bogus_" + strings.Repeat("k", 200) + ": 1\n"
	long := "upgrade fugaro or fix belong.repos.yaml: bogus_" + strings.Repeat("k", 49) + "..."
	_, b := newCfgMachines(t)
	check("published", b, bogus, long)
	check("retired key", b, strings.Replace(belongLayer(), "agent: { ", "agent: { auth: api-key, ", 1),
		"fix belong.repos.yaml: delete retired defaults.agent.auth")
	check("a newer release's nested key", b, strings.Replace(belongLayer(), "agent: { ", "agent: { brand_new: 1, ", 1),
		"upgrade fugaro or fix belong.repos.yaml: defaults.agent.brand_new: is not a fugaro.yaml key the ...")
	// The next rig replaces the fake bucket, so it comes after the cases above.
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	check("never published", &cfgMachine{r: r, cfg: r.path, xdg: t.TempDir()}, bogus, long)
}

// TestABrokenFilesRemedyIsNotCut: the entry to add is named whole, whatever
// the name's length (#6811).
func TestABrokenFilesRemedyIsNotCut(t *testing.T) {
	_, b := newCfgMachines(t)
	secret := strings.Repeat("s", 63) // the longest name
	b.writeLayer(strings.Replace(layerNeeding(t), "nexus-username", secret, 1))
	_, _, _, err := localLayer(b.r.lc())
	if err == nil || !strings.HasPrefix(err.Error(), "add workflow_secrets."+secret+" ") || len(err.Error()) > 99 {
		t.Errorf("the refusal = %v", err)
	}
}

// A token pasted into the settings by mistake is never printed, even in part,
// by config diff: added, removed or changed, as a value or a key (#6738).
func TestDiffHidesCredentials(t *testing.T) {
	_, b := newCfgMachines(t)
	tok := "ghp_" + strings.Repeat("Ab3", 12)
	// The token starts before the 140-character cut and ends after it.
	long := strings.Repeat("x ", 55) + tok
	pem := "-----BEGIN " + "PRIVATE KEY-----"
	url := "https://github.com/some-organisation/a-rather-long-repository-name.git"
	sha := "8ddfbcc65a0123456789abcdef0123456789abcd"
	base := b.layerText()
	diff := func() string {
		t.Helper()
		out, err := b.run("config", "diff", "--document", "layer")
		if err != nil {
			t.Fatalf("diff: %v\n%s", err, out)
		}
		if strings.Contains(out, "ghp_") || strings.Contains(out, "BODY") {
			t.Errorf("diff printed a credential:\n%s", out)
		}
		return out
	}
	// A token in a comment inside a list or a mapping prints too.
	for _, v := range []string{"\n  # old: " + tok + "\n  y: 1\n", "\n  - a # " + tok + "\n", " [a, b] # " + tok + "\n"} {
		b.writeLayer(base + "x:" + v)
		if out := diff(); !strings.Contains(out, "added x: <credential>\n") {
			t.Errorf("%q: diff = %q", v, out)
		}
	}
	// A YAML error quoting a token keeps its reason.
	b.writeLayer(base + "x: *" + tok + "\n")
	if out, err := b.run("config", "diff", "--document", "layer"); err == nil || strings.Contains(out+err.Error(), "ghp_") ||
		!strings.Contains(err.Error(), "unknown anchor '<credential>'") {
		t.Errorf("a YAML error = %q, %v", out, err)
	}
	b.writeLayer(base + "added: " + tok + "\nlong: " + long + "\nin_list: [a, " + tok + "]\n" +
		tok + ": v\nnested: {" + tok + ": v}\nkey_file: |\n  " + pem + "\n  BODY\n" +
		"model: claude-opus-5-6\nimage: ghcr.io/owner/image:1.2\ncommit: " + sha + "\nurl: " + url + "\n")
	out := diff()
	for _, want := range []string{
		"added added: <credential>\n", "added long: <credential>\n", "added in_list: <credential>\n",
		"added <credential>: v\n", "added key_file: <credential>\n",
		"added model: claude-opus-5-6\n", "added image: ghcr.io/owner/image:1.2\n",
		"added commit: " + sha + "\n", "added url: " + url + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("diff lacks %q:\n%s", want, out)
		}
	}

	// Removed and changed: the base is the generation that holds the token,
	// which only a by-hand write can publish.
	held := []byte(base + "gone: " + tok + "\nswapped: " + tok + "\n")
	read := cfgReadGeneration
	cfgReadGeneration = func(context.Context, *blobx.Bucket, string, int64) ([]byte, error) { return held, nil }
	defer func() { cfgReadGeneration = read }()
	b.writeLayer(base + "swapped: plain\n")
	out = diff()
	for _, want := range []string{"removed gone: was <credential>\n", "changed swapped: <credential> -> plain\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("diff lacks %q:\n%s", want, out)
		}
	}
}

// The conflict lines and the key lists of pull, publish and history hide the
// same text (#6738).
func TestConflictTextHidesCredentials(t *testing.T) {
	tok := "ghp_" + strings.Repeat("Ab3", 12)
	doc := func(v string) []byte { return []byte("? " + tok + "\n: " + v + "\n") }
	r, err := configmerge.Merge3(doc("a"), doc(tok), doc("b"))
	if err != nil || len(r.Conflicts) != 1 {
		t.Fatalf("merge: %v %v", r.Conflicts, err)
	}
	if got := r.Conflicts[0].Key(); got != tok {
		t.Errorf("Key() = %q, want the raw key that --ours=KEY names", got)
	}
	commented := func(v string) []byte { return []byte("x: [" + v + "] # " + tok + "\n") }
	cr, err := configmerge.Merge3(commented("a"), commented("b"), commented("c"))
	if err != nil || len(cr.Conflicts) != 1 {
		t.Fatalf("merge: %v %v", cr.Conflicts, err)
	}
	var w bytes.Buffer
	fmt.Fprintln(&w, projectConflictLine(cr.Conflicts[0], false))
	refusal := layerConflictsRefusal(&w, r.Conflicts, false, false)
	_, merr := mergeProject(doc("a"), doc(tok), doc("b"), configmerge.Resolution{}, &w, false, nil, false)
	_, _ = mergeProject(doc("a"), doc(tok), doc("b"), configmerge.Resolution{All: configmerge.SideTheirs}, &w, false, nil, true)
	var ce *projectConflictError
	if !errors.As(merr, &ce) {
		t.Fatalf("merge: %v", merr)
	}
	_, derr := configmerge.Diff(doc("a"), []byte(tok+": 1\n"+tok+": 2\n"))
	for _, s := range []string{w.String(), refusal.Error(), conflictKeys(ce.keys), summariseChange(doc("a"), doc("b")), derr.Error()} {
		if strings.Contains(s, "ghp_") {
			t.Errorf("printed a credential: %s", s)
		}
	}
}

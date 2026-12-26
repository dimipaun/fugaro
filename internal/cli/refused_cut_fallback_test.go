package cli

//fugaro:labels init,project,update

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// keepAbove puts entry between blank lines under a keep-chomped scalar: the
// splice refuses that cut, since the second blank line would join the scalar (#6905).
func keepAbove(key, entry string) string {
	return key + ": |+\n  x\n\n" + entry + "\n\n"
}

// wantCutOnly fails unless after is before with only the value at path gone.
func wantCutOnly(t *testing.T, before, after []byte, path ...string) {
	t.Helper()
	var want, got map[string]any
	if err := yaml.Unmarshal(before, &want); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(after, &got); err != nil {
		t.Fatalf("the result does not parse: %v\n%s", err, after)
	}
	m := want
	for _, k := range path[:len(path)-1] {
		m = m[k].(map[string]any)
	}
	if _, ok := m[path[len(path)-1]]; !ok {
		t.Fatalf("the fixture holds no %s", strings.Join(path, "."))
	}
	delete(m, path[len(path)-1])
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cutting %s changed another key:\n got %#v\nwant %#v", strings.Join(path, "."), got, want)
	}
}

func TestClearRigorPendingCutsWhatTheSpliceRefuses(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "aurora.yaml")
	before := []byte(strings.ReplaceAll(generationConfig, "project_config_generation: \"%s\"\n", "") +
		keepAbove("commit_name", "rigor_pending: critical") + "max_parallel: 2\n")
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	held, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := &layerStage{e: &initEngine{r: r}}
	if err := s.clearRigorPending(&layerPlan{lc: held, configPath: path}); err != nil {
		t.Fatal(err)
	}
	wantCutOnly(t, before, readJoined(t, path), "rigor_pending")
}

func TestClearReconciledRemovalsCutsWhatTheSpliceRefuses(t *testing.T) {
	src := []byte(keepAbove("commit_name", "node_removals:\n  pools: [old]") + "max_parallel: 2\n")
	lc := &localcfg.Config{NodeRemovals: &localcfg.NodeRemovals{Pools: []string{"old"}}}
	out, cleared, err := clearReconciledRemovals(src, lc, &projectpolicy.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cleared) != 1 || lc.NodeRemovals != nil {
		t.Errorf("cleared = %v, record = %v", cleared, lc.NodeRemovals)
	}
	wantCutOnly(t, src, out, "node_removals")
}

// Every string field of batch is checked by a pattern, so no keep-chomped scalar
// loads there: an anchor is the cut the splice refuses in this block.
func TestProjectOursCutsBatchSecretsTheSpliceRefuses(t *testing.T) {
	r := newPubRig(t, projProjectKeys)
	before := []byte(projProjectKeys + "batch:\n  image: us-east5-docker.pkg.dev/fugaro-belong/fugaro/fugaro:1\n  secrets: &mounts\n    TOKEN: projects/fugaro-belong/secrets/token\n  machine_type: e2-standard-8\n")
	if err := os.WriteFile(r.path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := projectOurs(r.lc(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantCutOnly(t, before, out, "batch", "secrets")
}

func TestWithMemoryChangesCutsWhatTheSpliceRefuses(t *testing.T) {
	data := []byte(projProjectKeys + keepAbove("x_note", "base_branch: develop") + "x_last: 2\n")
	path := pubHome(t, string(data), "")
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.BaseBranch == "" {
		t.Fatal("the fixture's key did not load")
	}
	lc.BaseBranch = ""
	out, err := withMemoryChanges(data, path, lc)
	if err != nil {
		t.Fatal(err)
	}
	wantCutOnly(t, data, out, "base_branch")
}

func TestSetTopLevelKeyReplacesWhatTheSpliceRefuses(t *testing.T) {
	src := []byte(keepAbove("x_note", "base_branch: develop") + "x_last: 2\n")
	node := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "v"}}}
	out, err := setTopLevelKey(src, "base_branch", node, "")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		B []string `yaml:"base_branch"`
	}
	if err := yaml.Unmarshal(out, &got); err != nil || !reflect.DeepEqual(got.B, []string{"v"}) {
		t.Errorf("b = %v (%v)\n%s", got.B, err, out)
	}
	rest, err := cutKey(out, []string{"base_branch"})
	if err != nil {
		t.Fatal(err)
	}
	wantCutOnly(t, src, rest, "base_branch")
}

func TestAgentMinimalWriteCutsWhatTheSpliceRefuses(t *testing.T) {
	old := []byte(projProjectKeys + keepAbove("x_note", "base_branch: develop") + "x_last: 2\n")
	path := pubHome(t, string(old), pubLayer)
	file, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	file.BaseBranch = ""
	next, err := file.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := parseProjectDoc(old, pubAnchor)
	if err != nil {
		t.Fatal(err)
	}
	r := &initRun{agentPub: pub}
	out, err := r.agentMinimalWrite(old, next)
	if err != nil {
		t.Fatal(err)
	}
	wantCutOnly(t, old, out, "base_branch")
}

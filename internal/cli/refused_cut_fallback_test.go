package cli

//fugaro:labels init,project,update

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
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
	before := []byte(projProjectKeys + "batch:\n  secrets: &mounts\n    TOKEN: projects/fugaro-belong/secrets/token\n  machine_type: e2-standard-8\n")
	if err := os.WriteFile(r.path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := projectOurs(r.lc(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	wantCutOnly(t, before, out, "batch", "secrets")
}

func TestProjectOursCutsEveryRetiredBatchFact(t *testing.T) {
	r := newPubRig(t, projProjectKeys)
	block := "batch:\n  machine_type: e2-standard-8\n"
	for _, fact := range localcfg.RetiredBatchFacts {
		block += "  " + fact + ": x\n"
	}
	if err := os.WriteFile(r.path, []byte(projProjectKeys+block), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := projectOurs(r.lc(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range localcfg.RetiredBatchFacts {
		if strings.Contains(string(out), "  "+fact+":") {
			t.Errorf("the publish carries the retired key %s:\n%s", fact, out)
		}
	}
	if !strings.Contains(string(out), "machine_type: e2-standard-8") {
		t.Errorf("the publish lost the rest of the block:\n%s", out)
	}
}

// A release behind may still change a retired batch key: that is no conflict,
// and the merge carries none of them (#7856).
func TestARetiredBatchFactNeverConflicts(t *testing.T) {
	doc := func(v string) []byte {
		b := "batch:\n  machine_type: e2-standard-8\n"
		for _, fact := range localcfg.RetiredBatchFacts {
			if v != "" {
				b += "  " + fact + ": " + v + "\n"
			}
		}
		return []byte(b)
	}
	got, err := mergeProject(doc("x"), doc(""), doc("y"), configmerge.Resolution{}, io.Discard, false, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(doc("")) {
		t.Errorf("merged:\n%s\nwant the block with no retired key", got)
	}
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

// flowRoots are one project config written as a flow mapping, on one line and
// as pretty-printed JSON: text appended after the closing brace is not read.
var flowRoots = map[string]string{
	"one line": `{version: 3, name: belong, gcp_project: fugaro-belong, region: us-east5, runs_bucket: fugaro-runs-fugaro-belong, registry_host: us-east5-docker.pkg.dev/fugaro-belong, scheduler_region: us-east5, max_parallel: 20, base_branch: develop, clone_urls: {github/acme/app: "https://github.com/acme/app.git"}}` + "\n",
	"pretty JSON": `{
  "version": 3,
  "name": "belong",
  "gcp_project": "fugaro-belong",
  "region": "us-east5",
  "runs_bucket": "fugaro-runs-fugaro-belong",
  "registry_host": "us-east5-docker.pkg.dev/fugaro-belong",
  "scheduler_region": "us-east5",
  "max_parallel": 20,
  "base_branch": "develop",
  "clone_urls": {
    "github/acme/app": "https://github.com/acme/app.git"
  }
}
`,
}

// eachFlowRootEdit runs f for every flow root and both edits: a map-valued key
// changed, alone and with another key removed.
func eachFlowRootEdit(t *testing.T, f func(t *testing.T, file string, edit func(*localcfg.Config), check func(out []byte))) {
	for name, file := range flowRoots {
		for _, cut := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", a key set", true: ", a key set and one cut"}[cut], func(t *testing.T) {
				edit := func(lc *localcfg.Config) {
					lc.CloneURLs = map[string]string{"github/acme/app": "https://github.com/acme/moved.git"}
					if cut {
						lc.BaseBranch = ""
					}
				}
				f(t, file, edit, func(out []byte) {
					t.Helper()
					if err := yaml.Unmarshal(out, new(yaml.Node)); err != nil {
						t.Fatalf("the result does not parse: %v\n%s", err, out)
					}
					if _, err := localcfg.ParseJoined(out); err != nil {
						t.Fatalf("the result does not load: %v\n%s", err, out)
					}
					var want, got map[string]any
					if err := yaml.Unmarshal([]byte(file), &want); err != nil {
						t.Fatal(err)
					}
					if err := yaml.Unmarshal(out, &got); err != nil {
						t.Fatal(err)
					}
					want["clone_urls"] = map[string]any{"github/acme/app": "https://github.com/acme/moved.git"}
					if cut {
						delete(want, "base_branch")
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("got %#v\nwant %#v\n%s", got, want, out)
					}
				})
			})
		}
	}
}

func TestPublishKeepsAKeySetOnAFlowRoot(t *testing.T) {
	eachFlowRootEdit(t, func(t *testing.T, file string, edit func(*localcfg.Config), check func([]byte)) {
		r := newPubRig(t, projProjectKeys)
		if err := os.WriteFile(r.path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		lc := r.lc()
		edit(lc)
		if _, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{}); err != nil {
			t.Fatal(err)
		}
		check(mustObject(r))
	})
}

func TestAgentMinimalWriteKeepsAKeySetOnAFlowRoot(t *testing.T) {
	eachFlowRootEdit(t, func(t *testing.T, file string, edit func(*localcfg.Config), check func([]byte)) {
		path := pubHome(t, file, pubLayer)
		lc, err := localcfg.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		edit(lc)
		next, err := lc.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := parseProjectDoc([]byte(file), pubAnchor)
		if err != nil {
			t.Fatal(err)
		}
		out, err := (&initRun{agentPub: pub}).agentMinimalWrite([]byte(file), next)
		if err != nil {
			t.Fatal(err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(out))
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			t.Fatal(err)
		}
		if err := dec.Decode(&n); !errors.Is(err, io.EOF) {
			t.Fatalf("the result holds more than one document (%v):\n%s", err, out)
		}
		check(out)
	})
}

func TestCutKeyNeverDropsASecondDocument(t *testing.T) {
	const src = "a: &x 1\nb: 2\n---\nc: 3\n"
	if out, err := cutKey([]byte(src), []string{"a"}); err == nil || string(out) != src {
		t.Errorf("cutKey = %q, %v; want the refusal and the bytes as they came", out, err)
	}
}

func TestClearReconciledRemovalsRewritesWhatTheSpliceRefuses(t *testing.T) {
	src := []byte(keepAbove("commit_name", "node_removals: {pools: [old, kept]}") + "max_parallel: 2\n")
	lc := &localcfg.Config{NodeRemovals: &localcfg.NodeRemovals{Pools: []string{"old", "kept"}}}
	out, _, err := clearReconciledRemovals(src, lc, &projectpolicy.Policy{CraftPools: []config.Pool{{Name: "kept"}}})
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := yaml.Unmarshal(src, &want); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want["node_removals"] = map[string]any{"pools": []any{"kept"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v\n%s", got, want, out)
	}
}

// A tab-indented root is one the splice refuses outright: the key still goes in.
func TestPublishSetsAKeyOnATabIndentedFlowRoot(t *testing.T) {
	file := strings.ReplaceAll(strings.Replace(flowRoots["pretty JSON"], ",\n  \"clone_urls\": {\n    \"github/acme/app\": \"https://github.com/acme/app.git\"\n  }", "", 1), "  ", "\t")
	if strings.Contains(file, "clone_urls") || !strings.Contains(file, "\n\t\"name\"") {
		t.Fatalf("the fixture is not a tab-indented root without clone_urls:\n%s", file)
	}
	r := newPubRig(t, projProjectKeys)
	if err := os.WriteFile(r.path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	lc := r.lc()
	lc.CloneURLs = map[string]string{"github/acme/app": "https://github.com/acme/moved.git"}
	if _, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{}); err != nil {
		t.Fatal(err)
	}
	out := mustObject(r)
	dec := yaml.NewDecoder(bytes.NewReader(out))
	var got, want, more map[string]any
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		t.Fatalf("the result holds more than one document (%v):\n%s", err, out)
	}
	if err := yaml.Unmarshal([]byte(file), &want); err != nil {
		t.Fatal(err)
	}
	want["clone_urls"] = map[string]any{"github/acme/app": "https://github.com/acme/moved.git"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v\nwant %#v\n%s", got, want, out)
	}
}

func TestSetTopLevelKeyNeverDropsASecondDocument(t *testing.T) {
	node := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
	if out, err := setTopLevelKey([]byte("{name: belong}\n---\nregion: us-east5\n"), "clone_urls", node, ""); err == nil || out != nil {
		t.Errorf("setTopLevelKey = %q, %v; want a refusal and nothing to write", out, err)
	}
}

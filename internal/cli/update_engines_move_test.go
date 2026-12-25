package cli

//fugaro:labels project,update

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// enginesMoveRouting routes the two families the fixtures' engines name:
// claude-*, which no provider serves, and deepseek/*, which openrouter does.
// vendor/model-x has no entry.
const enginesMoveRouting = enginesConvergeProvidersYAML + `
model_routing:
  - match: "claude-*"
    chain:
      - {kind: anthropic}
  - match: deepseek/*
    chain:
      - {kind: provider, provider: openrouter}
`

// enginesMoveRig is a converge rig whose runs bucket keeps generations, so the
// layer and the project file are published and merged as on a real bucket.
type enginesMoveRig struct {
	*initRig
	// conv is the converge rig, whose update publishes a policy node; nil for
	// the plain rig, whose update publishes the project file instead.
	conv   *convergeRig
	cfg    string
	bucket *blobx.Bucket
}

// newEnginesMoveRig is the installation with local appended to its config.
func newEnginesMoveRig(t *testing.T, local string) *enginesMoveRig {
	t.Helper()
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, enginesMoveRouting+local)
	registerInstallation(t, r.initRig)
	currentRelease(t)
	return enginesMoveBucket(t, &enginesMoveRig{initRig: r.initRig, conv: r, cfg: installationConfigPath()})
}

// newEnginesMovePlainRig is an installation with no budget backend: its config
// is one a project file can be published from, which the converge rig's is not
// (its database is a loopback fake).
func newEnginesMovePlainRig(t *testing.T) *enginesMoveRig {
	t.Helper()
	r := updateRig(t)
	return enginesMoveBucket(t, &enginesMoveRig{initRig: r, cfg: r.cfg})
}

func enginesMoveBucket(t *testing.T, r *enginesMoveRig) *enginesMoveRig {
	t.Helper()
	open := func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, initRunsBucket), nil }
	oldShared, oldRec := sharedBucketOpener, openRecordBucket
	sharedBucketOpener, openRecordBucket = open, open
	t.Cleanup(func() { sharedBucketOpener, openRecordBucket = oldShared, oldRec })
	fakeTerminal(t)
	r.bucket = r.gcs.Bucket(t, initRunsBucket)
	return r
}

func (r *enginesMoveRig) appendLocal(t *testing.T, yaml string) {
	t.Helper()
	if err := localcfg.WriteConfigFile(r.cfg, append(readJoined(t, r.cfg), []byte(yaml)...)); err != nil {
		t.Fatal(err)
	}
}

// publishLayer publishes the repos file with engines (indented under
// defaults) and returns its text and generation.
func (r *enginesMoveRig) publishLayer(t *testing.T, engines string) (string, int64) {
	t.Helper()
	text := layerAfterUpdate(t, layerWithDefaults(engines))
	gen, err := r.bucket.Create(context.Background(), config.ReposKey, []byte(text), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	return text, gen
}

// reposFile is publishLayer with this machine's own copy of it, recorded.
func (r *enginesMoveRig) reposFile(t *testing.T, engines string) {
	t.Helper()
	gen := r.unrecordedReposFile(t, engines)
	r.appendLocal(t, "layer_generation: \""+strconv.FormatInt(gen, 10)+"\"\n")
}

// unrecordedReposFile is reposFile on a machine whose config records no layer
// generation; it returns the published one.
func (r *enginesMoveRig) unrecordedReposFile(t *testing.T, engines string) int64 {
	t.Helper()
	text, gen := r.publishLayer(t, engines)
	path := localLayerPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return gen
}

// publishProject publishes this machine's project keys as the bucket's project
// file, with extra appended, and returns the generation. The converge rig's
// loopback database is not a URL a published document may carry.
func (r *enginesMoveRig) publishProject(t *testing.T, extra string) int64 {
	t.Helper()
	lc := r.local(t)
	if lc.Budget != nil && lc.Budget.RTDBURL != "" {
		lc.Budget.RTDBURL = "https://" + initProject + "-default-rtdb.firebaseio.com"
		lc.Budget.TokenSigner = "fugaro-token-signer@" + initProject + ".iam.gserviceaccount.com"
	}
	if lc.RegistryHost == "" {
		var err error
		if lc.RegistryHost, err = infra.RegistryHost(lc); err != nil {
			t.Fatal(err)
		}
	}
	lc.Build.ServiceAccount = ""
	data := append(projectDocOf(t, lc), []byte(extra)...)
	ctx := context.Background()
	if _, gen, err := r.bucket.ReadMaxStrict(ctx, infra.ProjectConfigObject, projectConfigMaxBytes); err == nil {
		if gen, err = r.bucket.ReplaceIfType(ctx, infra.ProjectConfigObject, data, "application/yaml", gen, nil); err != nil {
			t.Fatal(err)
		}
		return gen
	}
	gen, err := r.bucket.Create(ctx, infra.ProjectConfigObject, data, "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

// update runs `fugaro update` and returns everything it printed; every line
// about the engines is at most 140 characters.
func (r *enginesMoveRig) update(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	all := out + errOut
	if err != nil {
		t.Fatalf("fugaro update stopped at %s: %v\n%s", stoppedStage(out), err, all)
	}
	for _, line := range strings.Split(all, "\n") {
		// The step list puts its mark and the stage's name before a detail.
		if _, detail, ok := strings.Cut(line, initflow.EnginesMove); ok {
			line = detail
		}
		if strings.Contains(line, "repos file") && len([]rune(strings.TrimSpace(line))) > 140+len("warning: ") {
			t.Errorf("a line about the engines is over 140 characters: %q", line)
		}
	}
	return all
}

// secondUpdateWritesNothing runs the update again over a converged
// installation: no engine moves, and the engines on the node and in the local
// config, the repos file and the published layer are what the first update
// left. Only the engines are compared on the node and in the config: the rig's
// second update writes a default profile of its own into both.
func (r *enginesMoveRig) secondUpdateWritesNothing(t *testing.T) {
	t.Helper()
	state := func() map[string]string {
		pub, _, err := r.bucket.Read(context.Background(), config.ReposKey)
		if err != nil {
			t.Fatal(err)
		}
		p, lc := convergeNode(t, r.conv), r.local(t)
		return map[string]string{
			"the node's engines":         jsonText(p.Engines) + jsonText(p.Engine),
			"the local config's engines": jsonText(lc.Engines) + jsonText(lc.Engine),
			"the repos file":             string(readFile(t, localLayerPath(t))),
			"the published layer":        string(pub),
		}
	}
	before := state()
	again := r.update(t)
	for _, said := range []string{"moved from the repos file", "in the repos file", "were not moved"} {
		if strings.Contains(again, said) {
			t.Errorf("a second update says %q:\n%s", said, again)
		}
	}
	for what, now := range state() {
		if now != before[what] {
			t.Errorf("a second update wrote %s:\n%s\nwas:\n%s", what, now, before[what])
		}
	}
}

func (r *enginesMoveRig) local(t *testing.T) *localcfg.Config {
	t.Helper()
	return parseLocalConfigBytes(t, readJoined(t, r.cfg))
}

// repos is the engines this machine's repos file and the published layer hold.
func (r *enginesMoveRig) repos(t *testing.T) (file, published reposEngines) {
	t.Helper()
	data, err := os.ReadFile(localLayerPath(t))
	if err != nil {
		t.Fatalf("the local repos file: %v", err)
	}
	pub, _, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatalf("the published layer: %v", err)
	}
	return readReposEngines(data), readReposEngines(pub)
}

func wantLines(t *testing.T, all string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(all, want) {
			t.Errorf("the update does not say %q:\n%s", want, all)
		}
	}
}

const enginesMoveBlock = `  engines:
    deep:
      description: thorough
      crafts:
        coder: {model: claude-opus-5}
    wide:
      extends: deep
      crafts:
        review: {model: claude-sonnet-5-5}
  engine:
    default: deep
    repos:
      acme/app: wide
`

// The #6790 state: the efforts are in the local config and already in the
// bucket's project file, the models and the pick only in the repos file. One
// update puts the models and the pick on the node; a second writes nothing.
func TestUpdateMovesReposFileEngines(t *testing.T) {
	effort := "engines:\n  deep:\n    crafts:\n      coder: {effort: high}\n"
	r := newEnginesMoveRig(t, effort)
	r.reposFile(t, enginesMoveBlock)
	gen := r.publishProject(t, "")
	r.appendLocal(t, "project_config_generation: "+strconv.FormatInt(gen, 10)+"\n")

	all := r.update(t)
	p := convergeNode(t, r.conv)
	if got := p.Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Fatalf("the node's deep runs coder on %q, want claude-opus-5: %+v\n%s", got, p.Engines, all)
	}
	if p.Engines["wide"].Extends != "deep" || p.Engines["wide"].Crafts["review"].Model != "claude-sonnet-5-5" {
		t.Errorf("the node's wide = %+v", p.Engines["wide"])
	}
	if p.Engine == nil || p.Engine.Default != "deep" || p.Engine.Repos["acme/app"] != "wide" {
		t.Errorf("the node's pick = %+v", p.Engine)
	}
	lc := r.local(t)
	if got := lc.Engines["deep"].Crafts["coder"]; got.Model != "claude-opus-5" || got.Effort != "high" || lc.Engines["deep"].Description != "thorough" {
		t.Errorf("the local deep = %+v, want the moved model beside its own effort", lc.Engines["deep"])
	}
	if lc.Engine.Default != "deep" || lc.Engine.Repos["acme/app"] != "wide" {
		t.Errorf("the local pick = %+v", lc.Engine)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
	wantLines(t, all, "engine deep moved from the repos file", "engine wide moved from the repos file",
		"engine.default (deep) moved", "update publishes engine.default, engine.repos.acme/app: a repository's next run starts on its engine")

	r.secondUpdateWritesNothing(t)
}

// The config records no layer generation here: the move records the one the
// file equals, or the layer stage would refuse the file it cut.
func TestUpdateEngineMoveLocalWins(t *testing.T) {
	r := newEnginesMoveRig(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-sonnet-5-5}\n")
	r.unrecordedReposFile(t, enginesMoveBlock)

	all := r.update(t)
	lc := r.local(t)
	if got := lc.Engines["deep"]; got.Crafts["coder"].Model != "claude-sonnet-5-5" || got.Description != "thorough" {
		t.Errorf("the local deep = %+v, want its own model and the moved description", got)
	}
	if got := convergeNode(t, r.conv).Engines["deep"].Crafts["coder"].Model; got != "claude-sonnet-5-5" {
		t.Errorf("the node's deep runs coder on %q, want the local file's", got)
	}
	wantLines(t, all, "engines.deep.crafts.coder.model: kept claude-sonnet-5-5 from this machine's config; the repos file's claude-opus-5 is dropped")
}

// F19: another machine moved first and published the engine with another model.
// This machine's older repos file loses to it, and the project file's merge
// meets equal values instead of a conflict.
func TestUpdateEngineMoveYieldsToThePublishedProjectFile(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.reposFile(t, enginesMoveBlock)
	gen := r.publishProject(t, "")
	r.appendLocal(t, "project_config_generation: "+strconv.FormatInt(gen, 10)+"\n")
	theirs := r.publishProject(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-sonnet-5-5}\n")

	all := r.update(t)
	lc := r.local(t)
	if got := lc.Engines["deep"]; got.Crafts["coder"].Model != "claude-sonnet-5-5" || got.Description != "thorough" {
		t.Errorf("the local deep = %+v, want the published project file's model and the moved description:\n%s", got, all)
	}
	wantLines(t, all, "kept claude-sonnet-5-5 from the published project config; the repos file's claude-opus-5 is dropped")
	data, gen, err := r.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	pub := parseLocalConfigBytes(t, data)
	if gen == theirs || pub.Engines["deep"].Crafts["coder"].Model != "claude-sonnet-5-5" || pub.Engines["wide"].Extends != "deep" || pub.Engine.Default != "deep" {
		t.Errorf("the project file was not published with the merged engines (generation %d, was %d): %+v %+v\n%s", gen, theirs, pub.Engines, pub.Engine, all)
	}
	if strings.Contains(all, "changed here and in the bucket") || strings.Contains(all, "nothing was published") {
		t.Errorf("the project file's merge met a conflict:\n%s", all)
	}
}

// Two engines that are each valid in their own file and tie on a strength
// together: the loader refuses the merge, so nothing moves and update goes on.
func TestUpdateEngineMoveBadFileMovesNothing(t *testing.T) {
	r := newEnginesMoveRig(t, "engines:\n  mine:\n    strength: 10\n    crafts:\n      coder: {model: claude-sonnet-5-5}\n")
	r.reposFile(t, "  engines:\n    deep:\n      strength: 10\n      crafts:\n        coder: {model: claude-opus-5}\n")

	all := r.update(t)
	if _, moved := r.local(t).Engines["deep"]; moved {
		t.Errorf("the local config took an engine its loader refuses")
	}
	if file, _ := r.repos(t); len(file.engines) != 1 {
		t.Errorf("the repos file lost its engine: %+v", file.engines)
	}
	wantLines(t, all, "the repos file's engines were not moved: ", "strength")
}

// D5100: a coding agent's session moves nothing and says so in one line.
func TestUpdateEngineMoveSkipsAnAgentSession(t *testing.T) {
	dir := t.TempDir()
	isolateProjects(t, dir)
	t.Setenv("CLAUDECODE", "1")
	text := "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nbucket_url: file://" + t.TempDir() + "\n"
	path, err := localcfg.ProjectPath(os.Getenv, "aurora")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	layer := "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n" + enginesMoveBlock
	reposPath, _ := localcfg.ReposFile(os.Getenv, "aurora")
	if err := os.WriteFile(reposPath, []byte(layer), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	e := &initEngine{r: &initRun{o: &initOptions{}, w: out}, lc: lc, path: path}

	got, err := newEnginesMoveStage(e).Apply(context.Background(), initflow.Env{})
	if err != nil || got.Changed {
		t.Fatalf("the stage in an agent's session = %+v, %v; want nothing changed", got, err)
	}
	if printed := strings.TrimSpace(out.String()); printed != enginesMoveAgent || len(printed) > 140 {
		t.Errorf("the stage printed %q, want the one line %q", printed, enginesMoveAgent)
	}
	if string(readFile(t, path)) != text || string(readFile(t, reposPath)) != layer {
		t.Errorf("an agent's session changed a file")
	}
}

// D5101: the loader refuses an effort on a craft whose model a provider serves,
// so the local effort goes when the moved model is one.
func TestUpdateEngineMoveDropsAProviderEffort(t *testing.T) {
	r := newEnginesMoveRig(t, "engines:\n  fast:\n    crafts:\n      coder: {effort: high}\n")
	r.reposFile(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: deepseek/model-a}\n")

	all := r.update(t)
	if got := r.local(t).Engines["fast"].Crafts["coder"]; got.Model != "deepseek/model-a" || got.Effort != "" {
		t.Errorf("the local fast coder = %+v, want the moved model and no effort", got)
	}
	if got := convergeNode(t, r.conv).Engines["fast"].Crafts["coder"].Model; got != "deepseek/model-a" {
		t.Errorf("the node's fast runs coder on %q", got)
	}
	wantLines(t, all, "engines.fast.crafts.coder.effort (high) is dropped: provider openrouter serves deepseek/model-a")
}

// D5102: two engines on one unrouted model both stay, with the engine that
// extends one and the pick that names one; the rest moves and update succeeds.
func TestUpdateEngineMoveLeavesAnUnroutedEngine(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, `  engines:
    lost-a:
      crafts:
        coder: {model: vendor/model-x}
    lost-b:
      crafts:
        coder: {model: vendor/model-x}
    lost-c:
      extends: lost-a
    ok:
      crafts:
        coder: {model: claude-opus-5}
  engine:
    default: lost-a
    repos:
      acme/app: ok
`)

	all := r.update(t)
	lc := r.local(t)
	if len(lc.Engines) != 1 || lc.Engines["ok"].Crafts["coder"].Model != "claude-opus-5" || lc.Engine.Default != "" || lc.Engine.Repos["acme/app"] != "ok" {
		t.Errorf("the local config took %+v and %+v, want ok and its repository entry alone", lc.Engines, lc.Engine)
	}
	if p := convergeNode(t, r.conv); len(p.Engines) != 1 || p.Engines["ok"].Crafts["coder"].Model != "claude-opus-5" {
		t.Errorf("the node's engines = %+v, want ok alone", p.Engines)
	}
	file, pub := r.repos(t)
	for name, doc := range map[string]reposEngines{"repos file": file, "published layer": pub} {
		if len(doc.engines) != 3 || doc.engines["lost-b"].Crafts["coder"].Model != "vendor/model-x" || doc.pick.Default != "lost-a" || len(doc.pick.Repos) != 0 {
			t.Errorf("the %s holds %+v and %+v, want the three unrouted engines and the default", name, doc.engines, doc.pick)
		}
	}
	wantLines(t, all,
		"engine lost-a stays in the repos file: no routing entry matches vendor/model-x; add one with fugaro routing",
		"engine lost-b stays in the repos file: no routing entry matches vendor/model-x",
		"engine lost-c stays in the repos file: it extends lost-a",
		"engine.default stays in the repos file: it names lost-a")
}

// A teammate published other engines since this machine read the layer. Cutting
// this file's would conflict in the layer stage's merge, so nothing moves, the
// layer stage takes theirs as it always did, and update goes on.
func TestUpdateEngineMoveLeavesAChangedPublishedLayer(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	theirs := layerAfterUpdate(t, layerWithDefaults(strings.Replace(enginesMoveBlock, "thorough", "slow", 1)))
	ctx := context.Background()
	_, gen, err := r.bucket.Read(ctx, config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.bucket.ReplaceIfType(ctx, config.ReposKey, []byte(theirs), "application/yaml", gen, nil); err != nil {
		t.Fatal(err)
	}

	all := r.update(t)
	if len(r.local(t).Engines) != 0 {
		t.Errorf("the local config took engines the published layer has since changed: %+v", r.local(t).Engines)
	}
	if file, pub := r.repos(t); file.engines["deep"].Description != "slow" || pub.engines["deep"].Description != "slow" {
		t.Errorf("the repos file (%+v) and the published layer (%+v) should both hold the teammate's engines", file.engines, pub.engines)
	}
	wantLines(t, all, enginesMoveStale)
}

// D5103: the node moved past this machine's recorded generation, and the only
// drift is the engines this update moved. The policy stage publishes them.
func TestUpdateEngineMovePublishesPastAStaleGeneration(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	// Twice: the rig's second update still writes a default profile.
	r.update(t)
	r.update(t)
	path := installationConfigPath()
	recorded := r.local(t).PolicyGeneration
	if recorded == "" {
		t.Fatal("the first update recorded no policy generation")
	}
	cfg := strings.Replace(string(readJoined(t, path)), recorded, "an-older-generation", 1)
	if err := localcfg.WriteConfigFile(path, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	r.reposFile(t, enginesMoveBlock)

	all := r.update(t)
	if got := convergeNode(t, r.conv).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the node's deep runs coder on %q past a stale generation, want claude-opus-5:\n%s", got, all)
	}
}

// F22: this machine has no repos file and the published layer holds the keys.
// One update seeds the file without them and publishes it; a second writes nothing.
func TestUpdateEngineMoveWithNoLocalReposFile(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.publishLayer(t, enginesMoveBlock)

	all := r.update(t)
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Fatalf("the local deep runs coder on %q, want claude-opus-5:\n%s", got, all)
	}
	if got := convergeNode(t, r.conv).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the node's deep runs coder on %q", got)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the seeded repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}

	r.secondUpdateWritesNothing(t)
}

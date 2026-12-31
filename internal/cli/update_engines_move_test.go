package cli

//fugaro:labels project,update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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
	return r.publishProjectWith(t, func(*localcfg.Config) {}, extra)
}

// publishProjectWith is publishProject after edit, a teammate's change.
func (r *enginesMoveRig) publishProjectWith(t *testing.T, edit func(*localcfg.Config), extra string) int64 {
	t.Helper()
	lc := r.local(t)
	edit(lc)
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
		if strings.Contains(line, "repos file") && len([]rune(strings.TrimSpace(line))) > 140 {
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
	baks, _ := filepath.Glob(localLayerPath(t) + ".bak-*")
	if len(baks) != 1 || !strings.Contains(string(readFile(t, baks[0])), "claude-opus-5") || !strings.Contains(all, "the repos file as it was is in "+filepath.Base(baks[0])) {
		t.Errorf("want one backup of the repos file as it was, named in a line; got %v:\n%s", baks, all)
	}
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
		"engine.default (deep) moved", "engine.default, engine.repos.acme/app: once on the policy node, a repository's next run starts on its engine")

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
	wantLines(t, all, "engines.deep.crafts.coder.model: kept claude-sonnet-5-5 from this machine's config, not the repos file's claude-opus-5")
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
	wantLines(t, all, "kept claude-sonnet-5-5 from the published project config, not the repos file's claude-opus-5")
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

	// #6834: the leftovers are named again by every update, and none writes them.
	before := r.engineState(t)
	again := r.update(t)
	wantLines(t, again,
		"engine lost-a stays in the repos file: no routing entry matches vendor/model-x; add one with fugaro routing",
		"engine.default stays in the repos file: it names lost-a")
	if strings.Contains(again, "moved from the repos file") {
		t.Errorf("a second update moved an engine:\n%s", again)
	}
	for what, now := range r.engineState(t) {
		if now != before[what] {
			t.Errorf("a second update wrote %s:\n%s\nwas:\n%s", what, now, before[what])
		}
	}
}

// replaceLayer publishes text over the layer the bucket holds.
func (r *enginesMoveRig) replaceLayer(t *testing.T, text string) {
	t.Helper()
	ctx := context.Background()
	_, gen, err := r.bucket.Read(ctx, config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.bucket.ReplaceIfType(ctx, config.ReposKey, []byte(text), "application/yaml", gen, nil); err != nil {
		t.Fatal(err)
	}
}

// A teammate published other engines since this machine read the layer, and
// this machine's file is still the layer it read: theirs move, in this run.
func TestUpdateEngineMoveTakesAChangedPublishedLayer(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults(strings.Replace(enginesMoveBlock, "thorough", "slow", 1))))

	all := r.update(t)
	if got := r.local(t).Engines["deep"].Description; got != "slow" {
		t.Errorf("the local deep is described %q, want the teammate's slow:\n%s", got, all)
	}
	if got := convergeNode(t, r.conv).Engines["deep"].Description; got != "slow" {
		t.Errorf("the node's deep is described %q, want slow", got)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
	r.secondUpdateWritesNothing(t)
}

// Both sides changed the engines since the layer this machine read: cutting
// here would conflict in the layer stage's merge, so that merge runs first and
// the next update moves what it leaves.
func TestUpdateEngineMoveLeavesAnEditedFileBehindAChangedLayer(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults(strings.Replace(enginesMoveBlock, "thorough", "slow", 1))))
	path := localLayerPath(t)
	mine := strings.Replace(string(readFile(t, path)), "      acme/app: wide\n", "      acme/app: wide\n      acme/api: deep\n", 1)
	if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}

	all := r.update(t)
	if len(r.local(t).Engines) != 0 {
		t.Errorf("the local config took engines the published layer has since changed: %+v", r.local(t).Engines)
	}
	wantLines(t, all, enginesMoveStale)

	all = r.update(t)
	lc := r.local(t)
	if lc.Engines["deep"].Description != "slow" || lc.Engine.Repos["acme/api"] != "deep" {
		t.Errorf("the second update left %+v and %+v, want the merged engines moved:\n%s", lc.Engines, lc.Engine, all)
	}
}

// M1: the file is edited between the stage's read and its write, in the run
// that would take the published layer whole. The published generation is not
// recorded for a file that was not written from it, so the layer stage merges
// and the teammate's change stays published.
func TestUpdateEngineMoveRecordsNoGenerationForAnUnwrittenFile(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults(strings.Replace(enginesMoveBlock, "thorough", "slow", 1))))
	path := localLayerPath(t)
	mine := strings.Replace(string(readFile(t, path)), "      acme/app: wide\n", "      acme/app: wide\n      acme/api: deep\n", 1)
	open, edited := openRecordBucket, false
	openRecordBucket = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		// The stage reads the layer's base generation after the file.
		if !edited && strings.Contains(string(debug.Stack()), "(*enginesMoveStage).Apply") {
			edited = true
			if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
				t.Error(err)
			}
		}
		return open(ctx, url)
	}
	t.Cleanup(func() { openRecordBucket = open })

	all := r.update(t)
	if !edited {
		t.Fatal("the stage's apply never read the base generation")
	}
	file, pub := r.repos(t)
	if pub.engines["deep"].Description != "slow" {
		t.Errorf("the published deep is described %q, want the teammate's slow:\n%s", pub.engines["deep"].Description, all)
	}
	if file.pick.Repos["acme/api"] != "deep" || pub.pick.Repos["acme/api"] != "deep" {
		t.Errorf("this machine's edit is gone from the file (%+v) or the layer (%+v)", file.pick, pub.pick)
	}
}

// M2 (a): the file and the published layer are the same bytes, and the
// recorded generation is an older one: the record is what is behind.
func TestUpdateEngineMoveWithAStaleRecordOfTheSameLayer(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	theirs := layerAfterUpdate(t, layerWithDefaults(strings.Replace(enginesMoveBlock, "thorough", "slow", 1)))
	r.replaceLayer(t, theirs)
	if err := os.WriteFile(localLayerPath(t), []byte(theirs), 0o600); err != nil {
		t.Fatal(err)
	}

	all := r.update(t)
	if got := convergeNode(t, r.conv).Engines["deep"].Description; got != "slow" {
		t.Errorf("the node's deep is described %q, want slow:\n%s", got, all)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
	r.secondUpdateWritesNothing(t)
}

// M2 (b): only this machine changed its engines; the published layer moved
// for another key. The engines move in this run.
func TestUpdateEngineMoveWhenTheLayerMovedForAnotherKey(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults(enginesMoveBlock+"  rigor:\n    default: pro\n")))
	path := localLayerPath(t)
	mine := strings.Replace(string(readFile(t, path)), "thorough", "mine", 1)
	if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}

	all := r.update(t)
	if got := r.local(t).Engines["deep"].Description; got != "mine" {
		t.Errorf("the local deep is described %q, want mine:\n%s", got, all)
	}
	if strings.Contains(all, "were not moved") {
		t.Errorf("the update says the engines were not moved:\n%s", all)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
}

// enginesMoveBareInstallation is the stage over an installation of two files
// and no cloud: the local config and layer as the repos file.
func enginesMoveBareInstallation(t *testing.T, layer string) (s *enginesMoveStage, run *initRun, text, path, reposPath string) {
	t.Helper()
	isolateProjects(t, t.TempDir())
	text = "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nbucket_url: file://" + t.TempDir() + "\n" +
		"budget: { mode: enforce, per_run_usd: 5, rtdb_url: https://proj-1234-default-rtdb.firebaseio.com, firebase_project: proj-1234 }\n"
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
	reposPath, _ = localcfg.ReposFile(os.Getenv, "aurora")
	if err := os.WriteFile(reposPath, []byte(layer), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, run = enginesMoveBareStage()
	s.e.lc, s.e.path = lc, path
	return s, run, text, path, reposPath
}

const enginesMoveBareLayer = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n" + enginesMoveBlock

// A repos file the layer refuses is not this stage's to edit: a second YAML
// document would be dropped by the write. Nothing moves, and neither the check
// nor the plan says this run moves the engines.
func TestUpdateEngineMoveLeavesAFileTheLayerRefuses(t *testing.T) {
	layer := enginesMoveBareLayer + "---\nsecond: document\n"
	s, run, text, path, reposPath := enginesMoveBareInstallation(t, layer)
	ctx := context.Background()

	st, _ := s.Check(ctx)
	pl, _ := s.Plan(ctx, initflow.Env{})
	for _, said := range []string{st.Detail, pl.Detail} {
		if !strings.Contains(said, "more than one YAML document") {
			t.Errorf("before the apply the stage says %q, want the file's problem", said)
		}
	}
	got, err := s.Apply(ctx, initflow.Env{})
	if err != nil || got.Changed {
		t.Fatalf("the stage = %+v, %v; want nothing changed and no error", got, err)
	}
	if string(readFile(t, path)) != text || string(readFile(t, reposPath)) != layer {
		t.Errorf("a file changed though the layer refuses the repos file:\n%s", readFile(t, reposPath))
	}
	if len(run.res.Warnings) != 1 || !strings.Contains(run.res.Warnings[0], "more than one YAML document") || len([]rune(run.res.Warnings[0])) > enginesLineMax {
		t.Errorf("the warnings = %q, want the one line naming the second document", run.res.Warnings)
	}
}

// The cut refuses bytes that hold a second document, which it would drop.
func TestUpdateEngineMoveCutRefusesTwoDocuments(t *testing.T) {
	text := "defaults:\n" + enginesMoveBlock + "---\nsecond: document\n"
	if out, _, err := config.CutLayerKeys([]byte(text), reposEnginesKey); err == nil {
		t.Errorf("the cut wrote a two-document file as:\n%s", out)
	}
}

// The project file's merge brought a teammate's engines into this machine's
// file: the policy plan is built from them, not from the config as loaded, so
// a machine behind the node does not patch its old engine back over theirs.
func TestPolicyStageTakesTheMergedEngines(t *testing.T) {
	model := func(m string) config.Engines {
		return config.Engines{"deep": {Crafts: map[string]config.Craft{"coder": {Model: m}}}}
	}
	lc := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n"))
	lc.Engines, lc.Engine = model("claude-opus-5"), config.LayerEngine{Default: "deep"}
	theirs := *lc
	theirs.Engines, theirs.Engine = model("claude-sonnet-5-5"), config.LayerEngine{Default: "deep"}
	if theirs.RegistryHost == "" {
		var err error
		if theirs.RegistryHost, err = infra.RegistryHost(&theirs); err != nil {
			t.Fatal(err)
		}
	}
	s := &policyMigrateStage{e: &initEngine{lc: lc}, planned: true, m: &policyMigration{}}

	s.takeMergedEngines(projectDocOf(t, &theirs))
	if got := lc.Engines["deep"].Crafts["coder"].Model; got != "claude-sonnet-5-5" || s.planned {
		t.Fatalf("the run's config runs deep's coder on %q (plan kept: %v), want the merged file's model and a new plan", got, s.planned)
	}
	node := &projectpolicy.Policy{Engines: model("claude-sonnet-5-5"), Engine: &config.LayerEngine{Default: "deep"}}
	if cat, pick := publishedEngines(lc, node); jsonText(cat) != jsonText(node.Engines) || jsonText(pick) != jsonText(node.Engine) {
		t.Errorf("the engines to publish differ from the teammate's node: %s %s", jsonText(cat), jsonText(pick))
	}
	s.planned = true
	s.takeMergedEngines(projectDocOf(t, &theirs))
	if !s.planned {
		t.Error("a merge that changed no engine dropped the plan")
	}
}

// A teammate only reordered the engines, and this machine holds another
// unpublished edit: the layer's merge reads the reordered block as changed, so
// the cut would conflict there. The guard agrees with the merge.
func TestUpdateEngineMoveWhenTheLayerReorderedTheEngines(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	deep, wide := "    deep:\n      description: thorough\n      crafts:\n        coder: {model: claude-opus-5}\n", "    wide:\n      extends: deep\n      crafts:\n        review: {model: claude-sonnet-5-5}\n"
	reordered := strings.Replace(enginesMoveBlock, deep+wide, wide+deep, 1)
	if reordered == enginesMoveBlock {
		t.Fatal("the fixture's engines were not reordered")
	}
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults(reordered)))
	path := localLayerPath(t)
	mine := strings.Replace(string(readFile(t, path)), "  engine:\n", "  rigor:\n    default: pro\n  engine:\n", 1)
	if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}

	wantLines(t, r.update(t), enginesMoveStale)
	all := r.update(t)
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the second update left the local deep on %q, want claude-opus-5:\n%s", got, all)
	}
}

// The generation this file records does not read: the line says that, not
// that the published settings changed.
func TestUpdateEngineMoveSaysWhenTheBaseDoesNotRead(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.unrecordedReposFile(t, enginesMoveBlock)
	r.appendLocal(t, "layer_generation: \"12345\"\n")
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults(strings.Replace(enginesMoveBlock, "thorough", "slow", 1))))

	out, errOut, _ := executeStdin(t, "aurora\n", "update")
	wantLines(t, out+errOut, enginesMoveNoBase)
	if strings.Contains(out+errOut, "changed them too") {
		t.Errorf("the update blames the published settings:\n%s", out+errOut)
	}
}

// C1: the policy node does not read, so no model can be asked against its
// table: nothing moves, and the line says why.
func TestUpdateEngineMoveMovesNothingWhenTheNodeDoesNotRead(t *testing.T) {
	s, run, text, path, reposPath := enginesMoveBareInstallation(t, enginesMoveBareLayer)
	layer := enginesMoveBareLayer
	s.e.policy = &policyMigrateStage{e: s.e, planned: true, err: errors.New("the database timed out")}

	got, err := s.Apply(context.Background(), initflow.Env{})
	if err != nil || got.Changed {
		t.Fatalf("the stage = %+v, %v; want nothing changed and no error", got, err)
	}
	if string(readFile(t, path)) != text || string(readFile(t, reposPath)) != layer {
		t.Errorf("a file changed though the node did not read")
	}
	want := "the engines stay in the repos file: reading the policy node: the database timed out"
	if len(run.res.Warnings) != 1 || run.res.Warnings[0] != want {
		t.Errorf("the warnings = %q, want %q", run.res.Warnings, want)
	}
}

// Another machine updated first: the published layer holds no engine key any
// more and has moved on. This machine's engines still move.
func TestUpdateEngineMoveAfterAnotherMachineCut(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, enginesMoveBlock)
	r.replaceLayer(t, layerAfterUpdate(t, layerWithDefaults("")))

	all := r.update(t)
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the local deep runs coder on %q, want claude-opus-5:\n%s", got, all)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) holds an engine key", file.found, pub.found)
	}
	if strings.Contains(all, "were not moved") {
		t.Errorf("the update says the engines were not moved:\n%s", all)
	}
}

// The node holds a routing table and this run's policy stage has nothing to
// publish: the engine is still asked against the node's table (D5102).
func TestUpdateEngineMoveAsksTheNodesTableWhenNothingPublishes(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	if convergeNode(t, r.conv).ModelRouting == nil {
		t.Fatal("the converged node holds no routing table")
	}
	r.reposFile(t, "  engines:\n    lost:\n      crafts:\n        coder: {model: vendor/model-x, max_output_tokens: 9000}\n")

	all := r.update(t)
	if len(r.local(t).Engines) != 0 {
		t.Errorf("the local config took the unrouted engine: %+v", r.local(t).Engines)
	}
	wantLines(t, all, "engine lost stays in the repos file: no routing entry matches vendor/model-x; add one with fugaro routing")
}

// The published project file holds an effort this machine never read, and the
// repos file gives that craft a provider's model. The project file's first
// merge here would put the effort back beside the model, so the engine waits
// one update.
func TestUpdateEngineMoveWaitsForTheProjectFilesBase(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.appendLocal(t, enginesConvergeProvidersYAML)
	r.reposFile(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: deepseek/model-a}\n")
	r.publishProject(t, "engines:\n  fast:\n    crafts:\n      coder: {effort: high}\n")

	all := r.update(t)
	if file, _ := r.repos(t); file.engines["fast"].Crafts["coder"].Model != "deepseek/model-a" {
		t.Errorf("the repos file's fast = %+v, want it left there:\n%s", file.engines["fast"], all)
	}
	wantLines(t, all, "the engines wait in the repos file: the merged config is invalid\n", "Warning: engines.fast.crafts.coder.effort: refused")
	if strings.Contains(all, "next fugaro update") {
		t.Errorf("a refusal that is no conflict promises the next update:\n%s", all)
	}

	all = r.update(t)
	if got := r.local(t).Engines["fast"].Crafts["coder"]; got.Model != "deepseek/model-a" || got.Effort != "" {
		t.Errorf("the local fast coder = %+v after the second update, want the model and no effort:\n%s", got, all)
	}
	if file, _ := r.repos(t); file.found {
		t.Errorf("the repos file still holds an engine key after the second update")
	}
}

func enginesMoveBareStage() (*enginesMoveStage, *initRun) {
	run := &initRun{o: &initOptions{}, w: &syncBuf{}}
	return newEnginesMoveStage(&initEngine{r: run}), run
}

// The repos file changed between the stage's read and its cut: the cut is
// left to the next update and the edit is kept.
func TestUpdateEngineMoveLeavesAFileEditedUnderIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aurora.repos.yaml")
	read := "defaults:\n  git: {provider: github}\n" + enginesMoveBlock
	edited := read + "  agent: {max_turns: 5}\n"
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := enginesMoveBareStage()
	next, _, err := config.CutLayerKeys([]byte(read), reposEnginesKey, reposEngineKey)
	if err != nil {
		t.Fatal(err)
	}

	line := s.writeReposFile(&enginesMovePlan{path: path, src: []byte(read), was: []byte(read)}, next)
	if string(readFile(t, path)) != edited {
		t.Errorf("the edited repos file was rewritten:\n%s", readFile(t, path))
	}
	if !strings.Contains(line, "changed during the update") || len(line) > enginesLineMax {
		t.Errorf("the line = %q, want the one that the file changed", line)
	}
}

// A text cut can leave a comment or the tail of a wrapped scalar behind, where
// it joins the key above. What is written reads as the file did, less the keys.
func TestUpdateEngineMoveCutLeavesTheRestOfTheFile(t *testing.T) {
	for name, text := range map[string]string{
		"a trailing comment under a block scalar": `defaults:
  agent:
    levels:
      l3:
        focus: |-
          races and money
  engines:
    large:
      crafts:
        coder:
          model: vendor/model-a
          # swap after the trial
`,
		"a wrapped quoted scalar in a flow mapping": `defaults:
  rigor:
    default: pro
  engines: {fast: {extends: base, description: "cheap
                    pair"}}
`,
		"a tail that is a merge key the stated key overrides": `defaults:
  engines: {fast: {description: "cheap
  <<: {rigor: {default: pro}}
  # "}}
  rigor: {default: startup}
`,
		"a wrapped scalar whose tail is a merge the decoder panics on": `defaults:
  engines: {fast: {description: "cheap
      1: x
      <<: {[a]: b}
      c: d"}}
`,
	} {
		t.Run(name, func(t *testing.T) {
			var want map[string]any
			if err := yaml.Unmarshal([]byte(text), &want); err != nil {
				t.Fatal(err)
			}
			delete(want["defaults"].(map[string]any), "engines")
			next, rendered, err := config.CutLayerKeys([]byte(text), reposEnginesKey)
			if err != nil {
				t.Fatalf("the cut refused the file: %v", err)
			}
			if !rendered || strings.Contains(string(next), "<<") {
				t.Errorf("the cut kept its splice, which the layer refuses or misreads:\n%s", next)
			}
			var got map[string]any
			if err := yaml.Unmarshal(next, &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("the cut file reads %v (%v), want %v:\n%s", got, err, want, next)
			}
		})
	}
}

// The #6790 state, and a teammate who moved first and then replaced or removed
// the engine: this machine's effort is still its recorded base, so writing the
// model beside it would conflict with their change in the project file's
// merge, on this update and every later one. The engine waits; the merge takes
// theirs; the next update moves what is still to move.
func TestUpdateEngineMoveWaitsOnATeammatesProjectFileChange(t *testing.T) {
	for name, theirs := range map[string]config.Engines{
		"the craft removed":  {"deep": {Crafts: map[string]config.Craft{"review": {Model: "claude-sonnet-5-5"}}}},
		"the engine removed": nil,
	} {
		t.Run(name, func(t *testing.T) {
			r := newEnginesMovePlainRig(t)
			r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      coder: {effort: high}\n")
			r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n")
			gen := r.publishProject(t, "")
			r.appendLocal(t, "project_config_generation: "+strconv.FormatInt(gen, 10)+"\n")
			r.publishProjectWith(t, func(lc *localcfg.Config) { lc.Engines = theirs }, "")

			all := r.update(t)
			wantLines(t, all, "the engines wait in the repos file: the published project config changed the same keys")
			data, _, err := r.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
			if err != nil {
				t.Fatal(err)
			}
			if got := parseLocalConfigBytes(t, data).Engines["deep"].Crafts["coder"]; got != (config.Craft{}) {
				t.Errorf("the published deep coder = %+v, want the teammate's removal kept:\n%s", got, all)
			}
			// This rig has no policy stage, where the conflict is fatal: its
			// project file's publish reports it in a line.
			for _, out := range []string{all, r.update(t)} {
				if strings.Contains(out, "another publisher changed") || strings.Contains(out, "changed here and in the bucket") {
					t.Errorf("the project file's merge met a conflict:\n%s", out)
				}
			}
		})
	}
}

// waitsThenMoves is two updates over a state where the project file's merge
// would refuse the moved config: the first writes nothing of the stage's and
// says the engines wait, and the publish it runs takes the teammate's side;
// the second moves them. Neither meets a conflict or an invalid merge.
func (r *enginesMoveRig) waitsThenMoves(t *testing.T, cause string) string {
	t.Helper()
	file := string(readFile(t, localLayerPath(t)))
	all := r.update(t)
	wantLines(t, all, "the engines wait in the repos file: "+cause)
	if now := string(readFile(t, localLayerPath(t))); now != file {
		t.Errorf("the first update wrote the repos file:\n%s", now)
	}
	second := r.update(t)
	for _, out := range []string{all, second} {
		for _, bad := range []string{"another publisher changed", "changed here and in the bucket", "nothing was published"} {
			if strings.Contains(out, bad) {
				t.Errorf("an update says %q:\n%s", bad, out)
			}
		}
	}
	if f, _ := r.repos(t); f.found {
		t.Errorf("the second update left engine keys in the repos file:\n%s", second)
	}
	return second
}

// base records the project file as this machine holds it.
func (r *enginesMoveRig) base(t *testing.T) {
	t.Helper()
	r.appendLocal(t, "project_config_generation: "+strconv.FormatInt(r.publishProject(t, ""), 10)+"\n")
}

// M1: the provider that serves the moved model is known only to the published
// project file, beside an effort for that craft: the merge would hold the
// provider, the model and the effort, a document the publish refuses.
func TestUpdateEngineMoveWaitsOnAProviderOnlyThePublishedFileKnows(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.base(t)
	r.reposFile(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: deepseek/model-a}\n")
	r.publishProject(t, enginesConvergeProvidersYAML+"engines:\n  fast:\n    crafts:\n      coder: {effort: high}\n")

	r.waitsThenMoves(t, "the merged config is invalid")
	if got := r.local(t).Engines["fast"].Crafts["coder"]; got.Model != "deepseek/model-a" || got.Effort != "" {
		t.Errorf("the local fast coder = %+v, want the model and no effort", got)
	}
}

// M2: the published pick holds the same areas as the repos file, written in
// another key order: copied into this machine's file they would conflict with
// themselves.
func TestUpdateEngineMoveWaitsOnAreasThePublishedFileHolds(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.base(t)
	r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n  engine:\n    areas:\n      - {match: \"acme/*\", engine: deep, name: web}\n")
	r.publishProject(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\nengine:\n  areas:\n    - match: \"acme/*\"\n      engine: deep\n      name: web\n")

	r.waitsThenMoves(t, "the published project config changed the same keys")
	if got := r.local(t).Engine.Areas; len(got) != 1 || got[0].Engine != "deep" {
		t.Errorf("the local areas = %+v, want the one area", got)
	}
}

// M3: a teammate removed the engine's crafts, so the map this machine's base
// holds is gone from the published file, and the move would write into it.
func TestUpdateEngineMoveWaitsOnARemovedParent(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      review: {effort: high}\n")
	r.base(t)
	r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n")
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		lc.Engines = config.Engines{"deep": {Description: "the deep one"}}
	}, "")

	r.waitsThenMoves(t, "the published project config changed the same keys")
	if got := r.local(t).Engines["deep"]; got.Crafts["coder"].Model != "claude-opus-5" || got.Description != "the deep one" || len(got.Crafts) != 1 {
		t.Errorf("the local deep = %+v, want the teammate's engine and the moved model", got)
	}
}

// M4: the layer's defaults held only engines, a teammate removed the last one
// and published a layer with no defaults, and this machine's file is still
// its base: the file is written from the published layer, not cut, so the
// layer stage has nothing to merge.
func TestUpdateEngineMoveWhenThePublishedLayerLostItsDefaults(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	none := r.lostDefaults(t, enginesMoveBlock, "", "")

	all := r.update(t)
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the local deep runs coder on %q, want claude-opus-5:\n%s", got, all)
	}
	pub, _, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	if string(pub) != none || string(readFile(t, localLayerPath(t))) != none {
		t.Errorf("the published layer or the repos file is not the teammate's layer:\n%s\n---\n%s", pub, readFile(t, localLayerPath(t)))
	}
	r.update(t)
}

// lostDefaults is a layer whose defaults held only block, recorded here, and
// a teammate's published layer without defaults, which it returns. This
// machine's file is the recorded layer with was replaced by now.
func (r *enginesMoveRig) lostDefaults(t *testing.T, block, was, now string) string {
	t.Helper()
	return r.lostDefaultsAs(t, block, was, now, "")
}

// lostDefaultsAs is lostDefaults where the teammate's layer states its
// defaults as theirs: "" for no key, "defaults:\n" for one with no value.
func (r *enginesMoveRig) lostDefaultsAs(t *testing.T, block, was, now, theirs string) string {
	t.Helper()
	whole := "defaults:\n  git: { provider: github }\n" + testProjectLayerAgent
	only := layerAfterUpdate(t, strings.Replace(testProjectLayer, whole, "defaults:\n"+block, 1))
	none := layerAfterUpdate(t, strings.Replace(testProjectLayer, whole, theirs, 1))
	if only == none || strings.Contains(none, "defaults") != (theirs != "") || !strings.Contains(only, was) {
		t.Fatal("the fixture's defaults were not replaced")
	}
	gen, err := r.bucket.Create(context.Background(), config.ReposKey, []byte(only), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(localLayerPath(t)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localLayerPath(t), []byte(strings.Replace(only, was, now, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	r.appendLocal(t, "layer_generation: \""+strconv.FormatInt(gen, 10)+"\"\n")
	r.replaceLayer(t, none)
	return none
}

// The same teammate's layer, and this machine's file holds an unpublished
// edit elsewhere: the cut takes defaults out with the engines, as the
// published layer has it, so the layer's merge publishes the edit.
func TestUpdateEngineMoveCutsDefaultsThePublishedLayerDropped(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.lostDefaults(t, enginesMoveBlock, "  svc:\n", "  svc:\n    description: the service\n")

	for range 2 {
		all := r.update(t)
		for _, bad := range []string{"another publisher changed", "changed here and in the bucket"} {
			if strings.Contains(all, bad) {
				t.Errorf("an update says %q:\n%s", bad, all)
			}
		}
	}
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the local deep runs coder on %q, want claude-opus-5", got)
	}
	pub, _, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"published layer": string(pub), "repos file": string(readFile(t, localLayerPath(t)))} {
		if !strings.Contains(text, "description: the service") || strings.Contains(text, "defaults") {
			t.Errorf("the %s does not hold the edit without defaults:\n%s", name, text)
		}
	}
}

// The same cut, and a teammate published a key of its own since the record: the
// record stays the one the file was written from — the cut's keys are not the
// whole difference between the two layers — so the publish merges against it.
// Recording the published generation instead writes the file over the layer
// whole, silently reverting the teammate (#7146).
func TestUpdateEngineMoveKeepsATeammateTemplateBesideTheCut(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	pub := r.lostDefaults(t, enginesMoveBlock, "  svc:\n", "  svc:\n    description: the service\n")
	r.replaceLayer(t, strings.Replace(pub, "templates:\n", "templates:\n  web:\n    description: teammate web\n", 1))

	all := r.update(t)
	for _, bad := range []string{"another publisher changed", "changed here and in the bucket"} {
		if strings.Contains(all, bad) {
			t.Errorf("the update says %q:\n%s", bad, all)
		}
	}
	now, _, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"description: teammate web", "description: the service"} {
		if !strings.Contains(string(now), want) {
			t.Errorf("the published layer does not hold %q:\n%s\n%s", want, now, all)
		}
	}
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the local deep runs coder on %q, want claude-opus-5", got)
	}
}

// The teammate's layer replaces a file equal to its base, so an engine that
// is not moved is said to be in the backup, not in the repos file.
func TestUpdateEngineMoveNamesTheBackupForAnEngineThatIsNotMoved(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	r.lostDefaults(t, strings.Replace(enginesMoveBlock, "    deep:", "    lost:\n      crafts:\n        coder: {model: vendor/model-x}\n    deep:", 1), "", "")

	all := r.update(t)
	wantLines(t, all, "engine lost is only in the backup: no routing entry matches vendor/model-x; add one, then fugaro engines set", "the repos file as it was is in ")
	if strings.Contains(all, "stays in the repos file") {
		t.Errorf("the update says an engine stays in a file it replaced:\n%s", all)
	}
}

// The bucket's project file reads, and this machine refuses it: the publish
// would refuse too, so nothing moves and the update does not fail.
func TestUpdateEngineMoveWaitsOnAProjectFileThisMachineRefuses(t *testing.T) {
	enginesMoveWaitsOnTheProjectFile(t, "engines: [1]\n", "the published project config is invalid; fugaro config rollback restores a valid one")
}

// A newer release's project file is not one to roll back: the fix is the
// upgrade, in the words the update's own read of it uses.
func TestUpdateEngineMoveWaitsOnANewerProjectFile(t *testing.T) {
	enginesMoveWaitsOnTheProjectFile(t, "version: 99\n", "the published project config is a newer version (99): brew upgrade dimipaun/tap/fugaro")
}

func enginesMoveWaitsOnTheProjectFile(t *testing.T, doc, cause string) {
	t.Helper()
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	r.reposFile(t, enginesMoveBlock)
	if _, err := r.bucket.Create(context.Background(), infra.ProjectConfigObject, []byte(doc), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	file := string(readFile(t, localLayerPath(t)))

	all := r.update(t)
	wantLines(t, all, "the engines wait in the repos file: "+cause+"\n")
	if strings.Contains(all, "next fugaro update") {
		t.Errorf("the wait promises the next update:\n%s", all)
	}
	if now := string(readFile(t, localLayerPath(t))); now != file {
		t.Errorf("the update wrote the repos file:\n%s", now)
	}
	if len(r.local(t).Engines) != 0 {
		t.Errorf("the local config took the engines: %+v", r.local(t).Engines)
	}
}

// A repos-file effort is not validated, as it is not moved: one that is no
// effort is named without a command to run.
func TestEnginesLineSuggestsNoCommandFromUnvalidatedText(t *testing.T) {
	local := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nbucket_url: file:///tmp/none\n"))
	routed := func(string) bool { return false }
	for _, repos := range []config.Engines{
		{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Effort: "high; touch x"}}}},
		{"deep": {Crafts: map[string]config.Craft{"coder; touch x": {Effort: "high"}}}},
		{"deep; touch x": {Crafts: map[string]config.Craft{config.CraftCoder: {Effort: "high"}}}},
	} {
		lines := strings.Join(mergeReposEngines(local, nil, reposEngines{hasEngines: true, engines: repos}, routed).named, "\n")
		if strings.Contains(lines, "run fugaro") || !strings.Contains(lines, ".effort in the repos file is not moved") {
			t.Errorf("the lines suggest a command, or do not name the effort:\n%s", lines)
		}
	}
	unrouted := func(string) bool { return true }
	for want, repos := range map[string]config.Engines{
		"engines.deep.crafts.coder; touch x.max_output_tokens in the repos file is not moved":                  {"deep": {Crafts: map[string]config.Craft{"coder; touch x": {MaxOutputTokens: 9}}}},
		"an engine stays in the repos file: no routing entry matches vendor/m; add one with fugaro routing":    {"deep; touch x": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "vendor/m"}}}},
		"engine deep stays in the repos file: no routing entry matches its model; add one with fugaro routing": {"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "vendor/m; touch x"}}}},
	} {
		named := mergeReposEngines(local, nil, reposEngines{hasEngines: true, engines: repos}, unrouted).named
		if !slices.Contains(named, want) {
			t.Errorf("no line is %q:\n%s", want, strings.Join(named, "\n"))
		}
	}
}

// A hand-written `defaults:` with no value is a layer with no defaults.
func TestReposEnginesReadsANullDefaultsAsNone(t *testing.T) {
	if got := readReposEngines([]byte(rigorAnchors + "defaults:\n")); !got.noDefaults {
		t.Errorf("a null defaults is not read as no defaults: %+v", got)
	}
}

// A published layer with no engines, a file with an edit of its own, and one
// engine that is not moved: the cut takes both blocks whole, as the published
// side has them, so the layer's merge publishes the edit.
func TestUpdateEngineMoveCutsBothBlocksWhenThePublishedLayerHoldsNone(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	block := strings.Replace(enginesMoveBlock, "    deep:", "    lost:\n      crafts:\n        coder: {model: vendor/model-x}\n    deep:", 1)
	r.lostDefaults(t, block, "  svc:\n", "  svc:\n    description: the service\n")

	for range 2 {
		all := r.update(t)
		for _, bad := range []string{"another publisher changed", "changed here and in the bucket", "stays in the repos file"} {
			if strings.Contains(all, bad) {
				t.Errorf("an update says %q:\n%s", bad, all)
			}
		}
	}
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the local deep runs coder on %q, want claude-opus-5", got)
	}
	pub, _, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"published layer": string(pub), "repos file": string(readFile(t, localLayerPath(t)))} {
		if !strings.Contains(text, "description: the service") || strings.Contains(text, "defaults") {
			t.Errorf("the %s does not hold the edit without defaults:\n%s", name, text)
		}
	}
}

// A repos file whose defaults held only the engines is left with an empty
// defaults, which the layer's writers still write into.
func TestUpdateEngineMoveLeavesAWritableDefaults(t *testing.T) {
	cut, _, err := config.CutLayerKeys([]byte(rigorAnchors+"defaults:\n"+enginesMoveBlock), reposEnginesKey, reposEngineKey)
	if err != nil {
		t.Fatal(err)
	}
	settingsWriteHomeWith(t, "")
	path := settingsManagedLayerFile(t, string(cut))
	noAgentSession(t)
	noTerminal(t)

	out, _, err := execute(t, "rigor", "set", "critical")
	if err != nil {
		t.Fatalf("rigor set after the cut: %v\n%s\nthe cut file:\n%s", err, out, cut)
	}
	got := readFileString(t, path)
	if !strings.Contains(got, "default: critical") {
		t.Errorf("the layer file does not carry the mode:\n%s", got)
	}
	rigorReadsBack(t, got)
}

// A line's fix is never what the cap cuts, at the longest legal names, and the
// cap leaves room for the prefix a line is printed with.
func TestEnginesLineKeepsTheFix(t *testing.T) {
	name := strings.Repeat("n", 32)
	craft := config.CraftSecurityReview
	repos := reposEngines{hasEngines: true, engines: config.Engines{
		name:       {Crafts: map[string]config.Craft{craft: {Model: "claude-opus-5", Effort: "medium", MaxOutputTokens: 9000}}},
		name + "w": {Crafts: map[string]config.Craft{craft: {Model: "deepseek/model-a"}}},
		"lost":     {Crafts: map[string]config.Craft{craft: {Model: strings.Repeat("vendor/", 30) + "model"}}},
	}}
	local := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nbucket_url: file:///tmp/none\n"+enginesConvergeProvidersYAML))
	pub := &localcfg.Config{Engines: config.Engines{name + "w": {Crafts: map[string]config.Craft{craft: {Effort: "high"}}}}}
	mv := mergeReposEngines(local, pub, repos, func(model string) bool { return strings.HasPrefix(model, "vendor/") })
	lines := append(mv.named, enginesPicksLine([]string{"engine.default", "engine.repos." + strings.Repeat("o", 40) + "/" + strings.Repeat("r", 60), "engine.repos.acme/app", "engine.areas"}))
	for _, fix := range []string{
		": run fugaro engines set " + name + " --effort " + craft + "=medium",
		": set crafts." + craft + ".max_output_tokens in the local config",
		"; add one with fugaro routing",
		": once on the policy node, a repository's next run starts on its engine",
	} {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, fix) }) {
			t.Errorf("no line ends in the fix %q:\n%s", fix, strings.Join(lines, "\n"))
		}
	}
	for _, l := range lines {
		if n := len([]rune(l)); n+len("fugaro update: ") > 140 {
			t.Errorf("a line is %d characters, over 140 with its prefix: %q", n, l)
		}
	}
}

// staleMachine converges the rig, lets a teammate's machine rewrite the node
// (edit) and leaves this machine's recorded policy generation behind it.
func (r *enginesMoveRig) staleMachine(t *testing.T, edit func(node map[string]any)) {
	t.Helper()
	// Twice: the rig's second update still writes a default profile.
	r.update(t)
	r.update(t)
	recorded := r.local(t).PolicyGeneration
	if recorded == "" {
		t.Fatal("the first update recorded no policy generation")
	}
	cfg := strings.Replace(string(readJoined(t, r.cfg)), recorded, "an-older-generation", 1)
	if err := localcfg.WriteConfigFile(r.cfg, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	edit(node)
	r.conv.db.Set(projectpolicy.PathShared(), node)
}

func (r *enginesMoveRig) wantNodeEngines(t *testing.T, all string) *projectpolicy.Policy {
	t.Helper()
	p := convergeNode(t, r.conv)
	if got := p.Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the node's deep runs coder on %q past a stale generation, want claude-opus-5:\n%s", got, all)
	}
	if p.Engine == nil || p.Engine.Default != "deep" {
		t.Errorf("the node's pick is %+v past a stale generation, want default deep", p.Engine)
	}
	return p
}

// D5103 as amended by D5158: the node moved past this machine's recorded
// generation and this rig's project file never merges. Only engines and engine
// are patched onto the node; the teammate's deep stands, and the moved one
// gives way to it in this machine's file.
func TestUpdateEngineMovePublishesPastAStaleGeneration(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.staleMachine(t, func(node map[string]any) {
		theirs := map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "claude-sonnet-5-5"}}}
		node["engines"] = map[string]any{"theirs": theirs, "deep": theirs}
	})
	r.reposFile(t, enginesMoveBlock)

	all := r.update(t)
	wantLines(t, all, enginesTookDeep, "added to the node: wide")
	if strings.Contains(all, "replaced on the node") {
		t.Errorf("the update says it replaced an engine on the node:\n%s", all)
	}
	p := convergeNode(t, r.conv)
	for where, engines := range map[string]config.Engines{"the node": p.Engines, "this machine's file": r.local(t).Engines} {
		if got := coderOf(engines, "deep"); got != "claude-sonnet-5-5" {
			t.Errorf("%s runs deep's coder on %q, want the teammate's claude-sonnet-5-5:\n%s", where, got, all)
		}
		if engines["wide"].Extends != "deep" {
			t.Errorf("%s holds wide as %s, want the moved one", where, jsonText(engines["wide"]))
		}
	}
	if p.Engine == nil || p.Engine.Default != "deep" {
		t.Errorf("the node's pick is %+v past a stale generation, want default deep", p.Engine)
	}
	if got := coderOf(p.Engines, "theirs"); got != "claude-sonnet-5-5" {
		t.Errorf("the teammate's engine runs coder on %q after the update, want claude-sonnet-5-5", got)
	}
}

// The stale machine's file also differs from the node on a budget cap: the cap
// is re-seeded from the node (D854) and the engines still land.
func TestUpdateEngineMoveStaleGenerationWithOtherDrift(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.staleMachine(t, func(node map[string]any) {
		node["budget"].(map[string]any)["per_run_usd"] = 7
	})
	r.reposFile(t, enginesMoveBlock)

	p := r.wantNodeEngines(t, r.update(t))
	if p.Budget.PerRunUSD != 7 {
		t.Errorf("the node's budget is %+v, want the teammate's per_run_usd 7", p.Budget)
	}
	if got := r.local(t).Budget.PerRunUSD; got != 7 {
		t.Errorf("the local config's per_run_usd is %v, want 7 re-seeded from the node", got)
	}
	r.update(t)
}

// A profile only the node holds is no drift the file is judged by, so a whole
// publish from the stale file would drop it.
func TestUpdateEngineMoveStaleGenerationKeepsANewerProfile(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.staleMachine(t, func(node map[string]any) {
		profiles, _ := node["job_shapes"].(map[string]any)
		if profiles == nil {
			t.Fatalf("the converged node holds no profiles: %v", node)
		}
		profiles["theirs"] = profiles["standard"]
	})
	r.reposFile(t, enginesMoveBlock)

	p := r.wantNodeEngines(t, r.update(t))
	if _, ok := p.JobShapes["theirs"]; !ok {
		t.Errorf("the teammate's profile is gone from the node: %v", slices.Sorted(maps.Keys(p.JobShapes)))
	}
}

// An update that moved the engines and stopped before the node's write leaves
// them in the local config alone: the next update lands them, with no memory
// of the move.
func TestUpdateEngineMoveStaleGenerationConvergesOnARerun(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.staleMachine(t, func(node map[string]any) {
		node["budget"].(map[string]any)["per_run_usd"] = 7
	})
	r.reposFile(t, enginesMoveBlock)
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return false }
	out, errOut, _ := executeStdin(t, "", "update")
	stdinIsTerminal = old
	wantLines(t, out+errOut, "the policy node is left as it is: a widening needs a terminal; run fugaro update at a terminal")
	if file, _ := r.repos(t); file.found {
		t.Fatal("the update with no terminal moved nothing")
	}

	r.wantNodeEngines(t, r.update(t))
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

// D5156: an engine `fugaro engines rm` took out stays out, whichever file says
// so. A stale repos file that still holds it loses it, with one line.
func TestEnginesMoveSkipsARemovedEngine(t *testing.T) {
	const (
		engines = "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n    wide:\n      crafts:\n        review: {model: claude-sonnet-5-5}\n"
		pick    = "  engine:\n    default: deep\n    repos:\n      acme/app: wide\n"
		removed = "engines_removed:\n  deep: true\n"
		line    = "removed engine deep is not moved: fugaro engines set deep"
	)
	for _, c := range []struct{ name, block, here, theirs string }{
		{"named here", engines, removed, ""},
		{"named only in the bucket's file", engines, "", removed},
		{"a pick naming it", engines + pick, removed, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newEnginesMovePlainRig(t)
			r.reposFile(t, c.block)
			r.appendLocal(t, c.here)
			gen := r.publishProject(t, "")
			r.appendLocal(t, "project_config_generation: "+strconv.FormatInt(gen, 10)+"\n")
			if c.theirs != "" {
				r.publishProject(t, c.theirs)
			}

			all := r.update(t)
			lc := r.local(t)
			if _, ok := lc.Engines["deep"]; ok {
				t.Fatalf("the removed engine is in the local config after the move: %+v\n%s", lc.Engines, all)
			}
			if got := lc.Engines["wide"].Crafts["review"].Model; got != "claude-sonnet-5-5" {
				t.Errorf("the local wide runs review on %q, want the moved model:\n%s", got, all)
			}
			if file, pub := r.repos(t); file.found || pub.found {
				t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
			}
			wantLines(t, all, line)
			if c.block != engines {
				if lc.Engine.Default != "" || lc.Engine.Repos["acme/app"] != "wide" {
					t.Errorf("the local pick = %+v, want no default and the moved repository", lc.Engine)
				}
				wantLines(t, all, "engine.default is not moved: it names deep, which was removed")
			}

			if !r.local(t).EnginesRemoved["deep"] {
				t.Errorf("the update took the removal back: %+v", r.local(t).EnginesRemoved)
			}
			r.quietAgain(t)
		})
	}
}

// quietAgain runs the update once more over a plain rig: it says nothing of
// the move and leaves the engines, the pick, the removed list and the repos
// file as they are.
func (r *enginesMoveRig) quietAgain(t *testing.T) {
	t.Helper()
	state := func() string {
		now := r.local(t)
		return jsonText(now.Engines) + jsonText(now.Engine) + jsonText(now.EnginesRemoved) + string(readFile(t, localLayerPath(t)))
	}
	before := state()
	again := r.update(t)
	for _, said := range []string{"removed engine", "is not moved", "which was removed", "moved from the repos file", "in the repos file"} {
		if strings.Contains(again, said) {
			t.Errorf("a second update says %q:\n%s", said, again)
		}
	}
	if now := state(); now != before {
		t.Errorf("a second update wrote:\n%s\nwas:\n%s", now, before)
	}
}

// The move drops what names a removed engine and nothing else, and goes quiet.
func TestEnginesMoveKeepsWhatNobodyRemoved(t *testing.T) {
	const (
		removed = "engines_removed:\n  deep: true\n"
		deep    = "  engines:\n    deep:\n      description: thorough\n      crafts:\n        coder: {model: claude-opus-5}\n"
		wide    = "    wide:\n      crafts:\n        review: {model: claude-sonnet-5-5}\n"
		line    = "removed engine deep is not moved: fugaro engines set deep"
		flat    = "engine wide holds the crafts of deep, which was removed"
	)

	t.Run("one area rule names it", func(t *testing.T) {
		r := newEnginesMovePlainRig(t)
		r.reposFile(t, deep+wide+"  engine:\n    areas:\n      - {name: web, match: \"web/**\", engine: wide}\n      - {name: api, match: \"api/**\", engine: deep}\n")
		r.appendLocal(t, removed)
		r.base(t)
		all := r.update(t)
		if got := r.local(t).Engine.Areas; len(got) != 1 || got[0].Name != "web" || got[0].Engine != "wide" {
			t.Errorf("the local areas = %+v, want the web rule alone:\n%s", got, all)
		}
		wantLines(t, all, line, "engine.areas rule api is not moved: it names deep, which was removed")
		r.quietAgain(t)
	})

	// Owner, 2026-12-26: the engine runs the models it ran.
	t.Run("an engine that extends it moves flattened", func(t *testing.T) {
		r := newEnginesMovePlainRig(t)
		r.reposFile(t, deep+"    wide:\n      extends: deep\n      crafts:\n        review: {model: claude-sonnet-5-5}\n  engine:\n    repos:\n      acme/app: wide\n")
		r.appendLocal(t, removed)
		r.base(t)
		all := r.update(t)
		lc := r.local(t)
		want := config.Engines{"wide": {Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}, "review": {Model: "claude-sonnet-5-5"}}}}
		if !reflect.DeepEqual(lc.Engines, want) || lc.Engine.Repos["acme/app"] != "wide" {
			t.Errorf("the local engines = %+v and pick = %+v, want wide alone with both models:\n%s", lc.Engines, lc.Engine, all)
		}
		if file, pub := r.repos(t); file.found || pub.found {
			t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
		}
		wantLines(t, all, line, flat)
		r.quietAgain(t)
	})

	// The removed parent stays in the repos file while its child waits there:
	// cut, the child could never take its crafts.
	t.Run("a child that waits keeps its parent", func(t *testing.T) {
		r := newEnginesMoveRig(t, removed)
		r.reposFile(t, deep+"    wide:\n      extends: deep\n      crafts:\n        review: {model: vendor/model-x}\n")
		all := r.update(t)
		if file, _ := r.repos(t); len(file.engines) != 2 || len(r.local(t).Engines) != 0 || strings.Contains(all, line) || strings.Contains(all, flat) {
			t.Fatalf("the repos file holds %+v and the local config %+v, want both engines waiting and no line for deep:\n%s", file.engines, r.local(t).Engines, all)
		}
		wantLines(t, all, "engine wide stays in the repos file: no routing entry matches vendor/model-x")

		if err := localcfg.WriteConfigFile(r.cfg, []byte(strings.ReplaceAll(string(readJoined(t, r.cfg)), "deepseek/*", "vendor/*"))); err != nil {
			t.Fatal(err)
		}
		all = r.update(t)
		want := config.Engines{"wide": {Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}, "review": {Model: "vendor/model-x"}}}}
		if got := r.local(t).Engines; !reflect.DeepEqual(got, want) {
			t.Errorf("the local engines = %+v, want wide alone with both models:\n%s", got, all)
		}
		if file, pub := r.repos(t); file.found || pub.found {
			t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
		}
		wantLines(t, all, line, flat)
		r.secondUpdateWritesNothing(t)
	})

	t.Run("a repos file with a pick alone", func(t *testing.T) {
		r := newEnginesMovePlainRig(t)
		r.reposFile(t, "  engine:\n    default: deep\n")
		r.appendLocal(t, removed)
		r.base(t)
		all := r.update(t)
		if got := r.local(t).Engine; got.Default != "" {
			t.Errorf("the local pick = %+v, want none:\n%s", got, all)
		}
		if file, pub := r.repos(t); file.found || pub.found {
			t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
		}
		wantLines(t, all, "engine.default is not moved: it names deep, which was removed")
		r.quietAgain(t)
	})

	// D5164: this machine took the name back with engines set and has not
	// published; the bucket's list still holds it.
	t.Run("an engine this file states is not removed", func(t *testing.T) {
		r := newEnginesMovePlainRig(t)
		r.reposFile(t, deep+wide+"  engine:\n    default: deep\n    repos:\n      acme/app: wide\n")
		r.base(t)
		r.publishProject(t, removed)
		r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-sonnet-5-5}\n")
		all := r.update(t)
		lc := r.local(t)
		if got := lc.Engines["deep"]; got.Description != "thorough" || got.Crafts["coder"].Model != "claude-sonnet-5-5" {
			t.Errorf("the local deep = %+v, want its own model and the moved description:\n%s", got, all)
		}
		if lc.Engines["wide"].Crafts["review"].Model == "" || lc.Engine.Default != "deep" || lc.Engine.Repos["acme/app"] != "wide" {
			t.Errorf("the local engines = %+v and pick = %+v, want wide and both picks moved", lc.Engines, lc.Engine)
		}
		if strings.Contains(all, "removed engine") || strings.Contains(all, "which was removed") {
			t.Errorf("the update calls a stated engine removed:\n%s", all)
		}
		r.quietAgain(t)
	})

	// The child held nothing but its parent's name, and the parent a craft
	// with an effort alone, which is never moved.
	t.Run("a flattened engine left empty still moves", func(t *testing.T) {
		r := newEnginesMoveRig(t, removed)
		r.reposFile(t, "  engines:\n    deep:\n      description: thorough\n      crafts:\n        coder: {effort: high}\n    solo:\n      crafts:\n        review: {model: claude-sonnet-5-5}\n    wide:\n      extends: deep\n  engine:\n    repos:\n      acme/app: wide\n")
		all := r.update(t)
		lc := r.local(t)
		if _, ok := lc.Engines["wide"]; !ok || lc.Engines["solo"].Crafts["review"].Model == "" || lc.Engine.Repos["acme/app"] != "wide" {
			t.Errorf("the local engines = %+v and pick = %+v, want solo, wide and its pick:\n%s", lc.Engines, lc.Engine, all)
		}
		p := convergeNode(t, r.conv)
		if _, ok := p.Engines["wide"]; !ok || p.Engine == nil || p.Engine.Repos["acme/app"] != "wide" {
			t.Errorf("the node's engines = %+v and pick = %+v, want wide and its pick", p.Engines, p.Engine)
		}
		if file, pub := r.repos(t); file.found || pub.found {
			t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
		}
		r.secondUpdateWritesNothing(t)
		r.secondUpdateWritesNothing(t)
	})

	// D5164 again: a teammate's machine stated the engine without clearing the
	// list, so the bucket's file holds both. This file states neither.
	t.Run("an engine the bucket's file states is not removed", func(t *testing.T) {
		r := newEnginesMovePlainRig(t)
		r.reposFile(t, deep+"    wide:\n      extends: deep\n      crafts:\n        review: {model: claude-sonnet-5-5}\n  engine:\n    default: deep\n    repos:\n      acme/app: wide\n")
		r.base(t)
		r.publishProject(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n"+removed)
		all := r.update(t)
		lc := r.local(t)
		if lc.Engines["deep"].Description != "thorough" || lc.Engines["wide"].Extends != "deep" || lc.Engine.Default != "deep" || lc.Engine.Repos["acme/app"] != "wide" {
			t.Errorf("the local engines = %+v and pick = %+v, want deep, wide extending it and both picks:\n%s", lc.Engines, lc.Engine, all)
		}
		if strings.Contains(all, "removed engine") || strings.Contains(all, "which was removed") {
			t.Errorf("the update calls a stated engine removed:\n%s", all)
		}
		r.quietAgain(t)
	})

	// A teammate removed the engine this file still states. The first update
	// waits, as the project file's merge takes the removal; the second moves
	// the rest without it.
	t.Run("a stale machine", func(t *testing.T) {
		r := newEnginesMovePlainRig(t)
		r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n")
		r.reposFile(t, deep+wide+"  engine:\n    default: deep\n")
		r.base(t)
		r.publishProjectWith(t, func(lc *localcfg.Config) { lc.Engines, lc.EnginesRemoved = nil, map[string]bool{"deep": true} }, "")
		all := r.update(t)
		if file, _ := r.repos(t); len(file.engines) != 2 || file.pick.Default != "deep" {
			t.Errorf("the first update cut the repos file to %+v and %+v:\n%s", file.engines, file.pick, all)
		}
		wantLines(t, all, "the engines wait in the repos file: the published project config changed the same keys")

		all = r.update(t)
		lc := r.local(t)
		if _, ok := lc.Engines["deep"]; ok || len(lc.Engines) != 1 || lc.Engines["wide"].Crafts["review"].Model == "" || lc.Engine.Default != "" {
			t.Errorf("the local engines = %+v and pick = %+v, want wide alone and no default:\n%s", lc.Engines, lc.Engine, all)
		}
		if file, pub := r.repos(t); file.found || pub.found {
			t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
		}
		wantLines(t, all, line, "engine.default is not moved: it names deep, which was removed")
		r.quietAgain(t)
	})
}

// What the move reads of engines_removed and of a stated empty areas list.
func TestEnginesMoveReadsTheRemovedValue(t *testing.T) {
	local := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nbucket_url: file:///tmp/none\n"))
	routed := func(string) bool { return false }
	engine := func(extends string) config.Engine {
		return config.Engine{Extends: extends, Crafts: map[string]config.Craft{config.CraftCoder: {Model: "claude-opus-5"}}}
	}
	withRemoved := func(names map[string]bool) *localcfg.Config {
		c := *local
		c.EnginesRemoved = names
		return &c
	}

	t.Run("false removes nothing", func(t *testing.T) {
		repos := reposEngines{hasEngines: true, engines: config.Engines{"deep": engine("")}}
		off := withRemoved(map[string]bool{"deep": false})
		for what, mv := range map[string]*enginesMerge{"here": mergeReposEngines(off, nil, repos, routed), "in the bucket's file": mergeReposEngines(local, off, repos, routed)} {
			if _, ok := mv.engines["deep"]; !ok || len(mv.named) > 0 {
				t.Errorf("deep: false %s kept the engine out: %+v %q", what, mv.engines, mv.named)
			}
		}
	})

	// The longest legal name, twice in one line, with the word it is printed behind.
	t.Run("the line fits", func(t *testing.T) {
		name := strings.Repeat("n", 32)
		repos := reposEngines{hasEngines: true, hasPick: true, engines: config.Engines{name: engine("")},
			pick: config.LayerEngine{Default: name, Areas: []config.EngineArea{{Engine: name}}}}
		mv := mergeReposEngines(withRemoved(map[string]bool{name: true}), nil, repos, routed)
		if want := "removed engine " + name + " is not moved: fugaro engines set " + name; !slices.Contains(mv.named, want) {
			t.Errorf("no line is %q:\n%s", want, strings.Join(mv.named, "\n"))
		}
		if len(mv.named) != 3 || len(mv.moved) > 0 || mv.pick.Default != "" || mv.pick.Areas != nil {
			t.Errorf("want the engine and its two picks named and nothing moved: %q %q %+v", mv.named, mv.moved, mv.pick)
		}
		for _, l := range mv.named {
			if n := len([]rune(enginesLine(l))); n+len("fugaro update: ") > 140 || enginesLine(l) != l {
				t.Errorf("a line is %d characters, over 140 with its prefix, or is cut: %q", n, l)
			}
		}
	})

	t.Run("a name that is no engine name makes no command", func(t *testing.T) {
		name := "deep\x1b[2J; touch x"
		repos := reposEngines{hasEngines: true, engines: config.Engines{name: engine("")}}
		mv := mergeReposEngines(withRemoved(map[string]bool{name: true}), nil, repos, routed)
		if want := []string{"a removed engine is not moved: fugaro engines set NAME"}; !slices.Equal(mv.named, want) || len(mv.engines) > 0 {
			t.Errorf("named = %q, want %q; engines = %+v", mv.named, want, mv.engines)
		}
	})

	// What extends carries is the parent's model and effort, craft by craft and
	// field by field, under the child's own (engine.Lineup).
	t.Run("an engine that extends it moves flattened", func(t *testing.T) {
		deep, wide := strings.Repeat("d", 32), strings.Repeat("w", 32)
		repos := reposEngines{hasEngines: true, hasPick: true, pick: config.LayerEngine{Repos: config.EngineRepos{"acme/app": wide}},
			engines: config.Engines{
				deep: {Description: "thorough", Crafts: map[string]config.Craft{config.CraftCoder: {Model: "claude-opus-5", Models: "claude-opus-5,claude-sonnet-5-5", MaxOutputTokens: 9}, config.CraftSecurityReview: {Model: "claude-opus-5", Effort: "high"}}},
				wide: {Extends: deep, Crafts: map[string]config.Craft{config.CraftSecurityReview: {Model: "claude-sonnet-5-5"}}},
			}}
		mv := mergeReposEngines(local, withRemoved(map[string]bool{deep: true}), repos, routed)
		want := config.Engines{wide: {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "claude-opus-5"}, config.CraftSecurityReview: {Model: "claude-sonnet-5-5"}}}}
		if !reflect.DeepEqual(mv.engines, want) || mv.pick.Repos["acme/app"] != wide {
			t.Errorf("moved %+v and the pick %+v, want the child alone, flattened", mv.engines, mv.pick)
		}
		// A repos-file effort is never moved, the inherited one included: it is
		// named with its command, as the child's own would be.
		if effort := " --effort " + config.CraftSecurityReview + "=high"; !slices.ContainsFunc(mv.named, func(l string) bool { return strings.HasSuffix(l, "fugaro engines set "+wide+effort) }) {
			t.Errorf("no line names the inherited effort:\n%s", strings.Join(mv.named, "\n"))
		}
		// Nor is a repos-file models list, which extends carries with its model.
		if want := "engines." + wide + ".crafts." + config.CraftCoder + ".models in the repos file is not moved: set it in the local config"; !slices.Contains(mv.named, want) {
			t.Errorf("no line is %q:\n%s", want, strings.Join(mv.named, "\n"))
		}
		flat := "engine " + wide + " holds the crafts of " + deep + ", which was removed"
		if !slices.Contains(mv.named, flat) || len([]rune(flat))+len("fugaro update: ") > 140 || enginesLine(flat) != flat {
			t.Errorf("no line is %q, or it is over 140 characters with its prefix:\n%s", flat, strings.Join(mv.named, "\n"))
		}
		if want := [][]string{{"defaults", "engines"}, {"defaults", "engine"}}; !reflect.DeepEqual(mv.cut, want) {
			t.Errorf("cut = %v, want both blocks whole", mv.cut)
		}

		waits := mergeReposEngines(local, withRemoved(map[string]bool{deep: true}), repos, func(m string) bool { return m == "claude-sonnet-5-5" })
		if len(waits.engines) > 0 || len(waits.cut) > 0 {
			t.Errorf("a waiting child: moved %+v, cut %v, want nothing moved and nothing cut", waits.engines, waits.cut)
		}
		if slices.ContainsFunc(waits.named, func(l string) bool { return strings.Contains(l, "removed") }) {
			t.Errorf("a waiting child's parent is named before it is cut:\n%s", strings.Join(waits.named, "\n"))
		}

		// With nothing of its own and nothing to take, the child is still an
		// engine after the move.
		bare := reposEngines{hasEngines: true, engines: config.Engines{deep: {Crafts: map[string]config.Craft{config.CraftCoder: {Effort: "high"}}}, wide: {Extends: deep}}}
		mv = mergeReposEngines(local, withRemoved(map[string]bool{deep: true}), bare, routed)
		if got, ok := mv.engines[wide]; !ok || reflect.DeepEqual(got, config.Engine{}) {
			t.Errorf("a child left empty moved as %+v (held: %v), want an engine the node keeps", got, ok)
		}

		// The parent already left the repos file: the child still loads.
		delete(repos.engines, deep)
		mv = mergeReposEngines(local, withRemoved(map[string]bool{deep: true}), repos, routed)
		if got := mv.engines[wide]; got.Extends != "" || !slices.Contains(mv.named, "engine "+wide+" no longer extends "+deep+", which was removed") {
			t.Errorf("without its parent the child moved as %+v:\n%s", got, strings.Join(mv.named, "\n"))
		}
	})

	t.Run("only the area rules that name it are dropped", func(t *testing.T) {
		rules := []config.EngineArea{{Name: "web", Match: "web/**", Engine: "wide"}, {Name: "api", Match: "api/**", Engine: "deep"}, {Name: "ops", Match: "ops/**", Engine: "wide"}}
		repos := reposEngines{hasEngines: true, hasPick: true, engines: config.Engines{"deep": engine(""), "wide": engine("")}, pick: config.LayerEngine{Areas: rules}}
		mv := mergeReposEngines(withRemoved(map[string]bool{"deep": true}), nil, repos, routed)
		if want := []config.EngineArea{rules[0], rules[2]}; !reflect.DeepEqual(mv.pick.Areas, want) || !slices.Contains(mv.named, "engine.areas rule api is not moved: it names deep, which was removed") {
			t.Errorf("areas = %+v, want %+v in order and the api rule named:\n%s", mv.pick.Areas, want, strings.Join(mv.named, "\n"))
		}
		repos.pick.Areas = rules[1:2]
		mv = mergeReposEngines(withRemoved(map[string]bool{"deep": true}), nil, repos, routed)
		if mv.pick.Areas != nil || slices.Contains(mv.picks, "engine.areas") || !reflect.DeepEqual(mv.cut, [][]string{{"defaults", "engines"}, {"defaults", "engine"}}) {
			t.Errorf("with no rule left: areas = %+v, picks = %v, cut = %v, want the list cut and nothing moved", mv.pick.Areas, mv.picks, mv.cut)
		}
	})

	t.Run("a pick alone", func(t *testing.T) {
		repos := reposEngines{hasPick: true, pick: config.LayerEngine{Default: "deep"}}
		mv := mergeReposEngines(local, withRemoved(map[string]bool{"deep": true}), repos, routed)
		if mv.pick.Default != "" || !reflect.DeepEqual(mv.cut, [][]string{{"defaults", "engine"}}) || !slices.Equal(mv.named, []string{"engine.default is not moved: it names deep, which was removed"}) {
			t.Errorf("pick = %+v, cut = %v, named = %q", mv.pick, mv.cut, mv.named)
		}
	})

	// D5164.
	t.Run("an engine this file states is not removed", func(t *testing.T) {
		stated := *local
		stated.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "claude-sonnet-5-5"}}}}
		repos := reposEngines{hasEngines: true, hasPick: true, engines: config.Engines{"deep": {Description: "thorough"}, "wide": engine("deep")}, pick: config.LayerEngine{Default: "deep"}}
		mv := mergeReposEngines(&stated, withRemoved(map[string]bool{"deep": true}), repos, routed)
		if mv.engines["deep"].Description != "thorough" || mv.engines["wide"].Extends != "deep" || mv.pick.Default != "deep" || len(mv.named) > 0 {
			t.Errorf("engines = %+v, pick = %+v, named = %q, want all of it moved as with no list", mv.engines, mv.pick, mv.named)
		}
		// The bucket's file states it beside its own list entry.
		theirs := withRemoved(map[string]bool{"deep": true})
		theirs.Engines = stated.Engines
		mv = mergeReposEngines(local, theirs, repos, routed)
		if mv.engines["deep"].Description != "thorough" || mv.engines["wide"].Extends != "deep" || mv.pick.Default != "deep" || len(mv.named) > 0 {
			t.Errorf("stated in the bucket's file: engines = %+v, pick = %+v, named = %q, want all of it moved", mv.engines, mv.pick, mv.named)
		}
		// A removal here that is not yet published still holds against it.
		here := withRemoved(map[string]bool{"deep": true})
		if mv = mergeReposEngines(here, theirs, repos, routed); mv.pick.Default != "" {
			t.Errorf("removed here, stated in the bucket's file: the pick moved as %+v", mv.pick)
		}
	})

	// #6907 item 2: a stated empty list is an answer, not silence.
	t.Run("a stated empty areas list wins", func(t *testing.T) {
		repos := reposEngines{hasPick: true, pick: config.LayerEngine{Areas: []config.EngineArea{{Engine: "deep"}}}}
		stated := *local
		stated.Engine.Areas = []config.EngineArea{}
		for what, mv := range map[string]*enginesMerge{"here": mergeReposEngines(&stated, nil, repos, routed), "in the bucket's file": mergeReposEngines(local, &stated, repos, routed)} {
			if mv.pick.Areas == nil || len(mv.pick.Areas) > 0 || !slices.ContainsFunc(mv.named, func(l string) bool { return strings.HasPrefix(l, "engine.areas: kept the list from") }) {
				t.Errorf("areas: [] %s lost to the repos file's rules: %+v %q", what, mv.pick.Areas, mv.named)
			}
		}
	})
}

// noLayerConflict fails when an update's output says the layer's merge, or the
// project file's, met a conflict.
func noLayerConflict(t *testing.T, all string) {
	t.Helper()
	for _, bad := range []string{"another publisher changed", "changed here and in the bucket", "nothing was published"} {
		if strings.Contains(all, bad) {
			t.Errorf("an update says %q:\n%s", bad, all)
		}
	}
}

// layerTexts is the published layer and this machine's repos file.
func (r *enginesMoveRig) layerTexts(t *testing.T) map[string]string {
	t.Helper()
	pub, _, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"published layer": string(pub), "repos file": string(readFile(t, localLayerPath(t)))}
}

// #6834: a teammate's layer states `defaults:` with no value, and this file
// holds an edit of its own. The cut leaves this file's defaults as theirs is
// written, a null, so the layer's merge meets equal sides and publishes the edit.
func TestEnginesMoveLeavesANullDefaultsNull(t *testing.T) {
	for _, theirs := range []string{"defaults:\n", "defaults: null\n", "defaults: ~\n"} {
		t.Run(strings.TrimSpace(theirs), func(t *testing.T) {
			r := newEnginesMoveRig(t, "")
			r.lostDefaultsAs(t, enginesMoveBlock, "  svc:\n", "  svc:\n    description: the service\n", theirs)

			all := r.update(t)
			noLayerConflict(t, all)
			if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
				t.Errorf("the local deep runs coder on %q, want claude-opus-5:\n%s", got, all)
			}
			for name, text := range r.layerTexts(t) {
				if got := readReposEngines([]byte(text)); !strings.Contains(text, "description: the service") || got.found || got.defaults == nil || got.defaults.Tag != "!!null" {
					t.Errorf("the %s does not hold the edit beside a null defaults:\n%s", name, text)
				}
			}
			r.secondUpdateWritesNothing(t)
		})
	}
}

// #6834: the published layer holds no engines and no route serves any of this
// file's. They are cut with a backup a line names, beside a fix that works from
// there: left in the file, the layer's merge drops them with no line.
func TestEnginesMoveBacksUpEnginesNoRouteServes(t *testing.T) {
	const block = "  engines:\n    lost:\n      crafts:\n        coder: {model: vendor/model-x}\n  engine:\n    default: lost\n"
	const rigor = "  rigor:\n    default: pro\n"
	for name, edit := range map[string][2]string{
		"edited elsewhere": {"  svc:\n", "  svc:\n    description: the service\n"},
		"not edited":       {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newEnginesMoveRig(t, "")
			r.update(t)
			r.update(t)
			r.lostDefaults(t, rigor+block, edit[0], edit[1])
			const model = "vendor/model-x"

			all := r.update(t)
			noLayerConflict(t, all)
			wantLines(t, all, "engine lost is only in the backup: no routing entry matches "+model+"; add one, then fugaro engines set", "the repos file as it was is in ")
			if strings.Contains(all, "stays in the repos file") || strings.Contains(all, "moved 0 engine") {
				t.Errorf("the update says an engine stays in a file it cut, or that it moved none:\n%s", all)
			}
			if len(r.local(t).Engines) != 0 {
				t.Errorf("the local config took an engine no route serves: %+v", r.local(t).Engines)
			}
			for where, text := range r.layerTexts(t) {
				if readReposEngines([]byte(text)).found {
					t.Errorf("the %s still holds an engine key:\n%s", where, text)
				}
			}
			backups, _ := filepath.Glob(localLayerPath(t) + ".bak-*")
			if !slices.ContainsFunc(backups, func(b string) bool {
				return readReposEngines(readFile(t, b)).engines["lost"].Crafts["coder"].Model == model
			}) {
				t.Errorf("no backup of the repos file holds the engine: %v", backups)
			}

			file := string(readFile(t, localLayerPath(t)))
			again := r.update(t)
			for _, said := range []string{"in the backup", "in the repos file", "the repos file as it was"} {
				if strings.Contains(again, said) {
					t.Errorf("a second update says %q:\n%s", said, again)
				}
			}
			if now := string(readFile(t, localLayerPath(t))); now != file {
				t.Errorf("a second update wrote the repos file:\n%s", now)
			}
		})
	}
}

// #6834: a teammate removed all of defaults, and this file's edit is
// elsewhere. Uncut, this file's defaults are the base's and the removal wins;
// the cut must not turn that into a conflict.
func TestEnginesMoveLetsARemovalOfDefaultsWin(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.lostDefaults(t, "  rigor:\n    default: pro\n"+enginesMoveBlock, "  svc:\n", "  svc:\n    description: the service\n")

	all := r.update(t)
	noLayerConflict(t, all)
	lc := r.local(t)
	if lc.Engines["deep"].Crafts["coder"].Model != "claude-opus-5" || lc.Engine.Repos["acme/app"] != "wide" {
		t.Errorf("the local config holds %+v and %+v, want the moved engines and pick:\n%s", lc.Engines, lc.Engine, all)
	}
	for name, text := range r.layerTexts(t) {
		if !strings.Contains(text, "description: the service") || strings.Contains(text, "defaults") {
			t.Errorf("the %s does not hold the edit without defaults:\n%s", name, text)
		}
	}
	r.secondUpdateWritesNothing(t)
}

// #6834: the published layer holds no engines and replaces this file, and the
// run stops before the config is saved. The engines are then in the backup
// alone, so the line that names it is printed with the write, not after the save.
func TestEnginesMoveNamesTheBackupBeforeTheConfigSave(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0")
	}
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	r.lostDefaults(t, enginesMoveBlock, "", "")
	// The save fails where a kill would land: after the stage read the config
	// and before it wrote the repos file.
	open, stopped := sharedBucketOpener, false
	sharedBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if !stopped && strings.Contains(string(debug.Stack()), "(*enginesMoveStage).Apply") {
			stopped = true
			if err := os.Chmod(r.cfg, 0); err != nil {
				t.Error(err)
			}
		}
		return open(ctx, url)
	}
	t.Cleanup(func() { sharedBucketOpener = open })

	out, errOut, _ := executeStdin(t, "aurora\n", "update")
	if err := os.Chmod(r.cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	all := out + errOut
	if !stopped || len(r.local(t).Engines) != 0 {
		t.Fatalf("the config save did not fail (stopped: %v, engines: %+v):\n%s", stopped, r.local(t).Engines, all)
	}
	_, named, ok := strings.Cut(all, "the repos file as it was is in ")
	if !ok {
		t.Fatalf("no line names the backup the engines are in:\n%s", all)
	}
	name, _, _ := strings.Cut(named, "\n")
	backup := filepath.Join(filepath.Dir(localLayerPath(t)), strings.TrimSpace(name))
	if got := readReposEngines(readFile(t, backup)).engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the named backup's deep runs coder on %q, want claude-opus-5", got)
	}
}

// #6834: the dry run of the project file's merge could not reach the bucket.
// That is no refusal of the publish: the engines move, as they do when the
// read before it fails (D5098), and the line says why the merge was not tried.
func TestEnginesMoveMovesWhenTheMergeProbeCannotRun(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.base(t)
	r.reposFile(t, enginesMoveBlock)
	open := sharedBucketOpener
	sharedBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if strings.Contains(string(debug.Stack()), "(*enginesMoveStage).mergeRefusal") {
			return nil, errors.New("the bucket did not open")
		}
		return open(ctx, url)
	}
	t.Cleanup(func() { sharedBucketOpener = open })

	all := r.update(t)
	wantLines(t, all, "the project config's merge was not tried, so the engines moved without it: the bucket did not open")
	if strings.Contains(all, "the engines wait") {
		t.Errorf("the engines wait on a probe that could not run:\n%s", all)
	}
	if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-opus-5" {
		t.Errorf("the local deep runs coder on %q, want claude-opus-5:\n%s", got, all)
	}
	if file, _ := r.repos(t); file.found {
		t.Errorf("the repos file still holds an engine key:\n%s", all)
	}
	r.quietAgain(t)
}

// #6834: the engine and its pick were added on this machine and never
// published, and a teammate's edit is elsewhere. The layer's merge keeps a local
// addition, so nothing is cut: once a route serves the model, both move.
func TestEnginesMoveKeepsUnroutedEnginesAddedHere(t *testing.T) {
	const block = "  engines:\n    lost:\n      crafts:\n        coder: {model: vendor/model-x}\n  engine:\n    default: lost\n"
	r := newEnginesMoveRig(t, "")
	base := layerAfterUpdate(t, layerWithDefaults(""))
	gen, err := r.bucket.Create(context.Background(), config.ReposKey, []byte(base), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(localLayerPath(t)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localLayerPath(t), []byte(layerAfterUpdate(t, layerWithDefaults(block))), 0o600); err != nil {
		t.Fatal(err)
	}
	r.appendLocal(t, "layer_generation: \""+strconv.FormatInt(gen, 10)+"\"\n")
	theirs := strings.Replace(base, "  svc:\n", "  svc:\n    description: the service\n", 1)
	if theirs == base {
		t.Fatal("the fixture layer has no svc to edit")
	}
	r.replaceLayer(t, theirs)

	all := r.update(t)
	noLayerConflict(t, all)
	wantLines(t, all, "engine lost is not moved: no routing entry matches vendor/model-x; add one with fugaro routing")
	if strings.Contains(all, "in the backup") {
		t.Errorf("the update left an engine nobody removed in a backup alone:\n%s", all)
	}
	if file, _ := r.repos(t); file.engines["lost"].Crafts["coder"].Model != "vendor/model-x" || file.pick.Default != "lost" {
		t.Fatalf("the repos file lost the engine or its pick:\n%s\n%s", readFile(t, localLayerPath(t)), all)
	}

	// The config is written block-style or flow-style, by who wrote it last.
	text := string(readJoined(t, r.cfg))
	i := strings.Index(text, "model_routing:\n")
	if i < 0 {
		t.Fatalf("the config holds no routing table:\n%s", text)
	}
	i += len("model_routing:\n")
	ind := text[i : i+strings.Index(text[i:], "-")]
	route := ind + "- match: vendor/*\n" + ind + "  chain:\n" + ind + "    - kind: provider\n" + ind + "      provider: openrouter\n"
	if err := localcfg.WriteConfigFile(r.cfg, []byte(text[:i]+route+text[i:])); err != nil {
		t.Fatal(err)
	}

	all = r.update(t)
	noLayerConflict(t, all)
	if lc := r.local(t); lc.Engines["lost"].Crafts["coder"].Model != "vendor/model-x" || lc.Engine.Default != "lost" {
		t.Errorf("the local config holds %+v and %+v, want lost and its pick:\n%s", lc.Engines, lc.Engine, all)
	}
	if file, _ := r.repos(t); file.found {
		t.Errorf("the repos file still holds an engine key:\n%s", all)
	}
	r.secondUpdateWritesNothing(t)
}

// #6834: the merge's dry run fails once over a real conflict (M3's). Moved
// without it, the publish refuses this update and the pin every later one, so
// the engines wait unless the published file is the one this machine recorded.
func TestEnginesMoveWaitsWhenTheMergeProbeCannotRunOverAChangedFile(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      review: {effort: high}\n")
	r.base(t)
	r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n")
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		lc.Engines = config.Engines{"deep": {Description: "the deep one"}}
	}, "")
	open, fails := sharedBucketOpener, 0
	sharedBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if fails < 2 && strings.Contains(string(debug.Stack()), "(*enginesMoveStage).mergeRefusal") {
			fails++
			return nil, errors.New("the bucket did not open")
		}
		return open(ctx, url)
	}
	t.Cleanup(func() { sharedBucketOpener = open })

	r.waitsThenMoves(t, "the bucket did not open")
	if fails == 0 {
		t.Fatal("the merge's dry run never opened the bucket")
	}
	if got := r.local(t).Engines["deep"]; got.Crafts["coder"].Model != "claude-opus-5" || got.Description != "the deep one" || len(got.Crafts) != 1 {
		t.Errorf("the local deep = %+v, want the teammate's engine and the moved model", got)
	}
	r.quietAgain(t)
}

// #6834: the published project file is a newer version, so the update pins the
// generation this machine last pulled, and that file changed the engine the
// move writes. The pin then says nothing of the bucket: with the merge's dry
// run failing, the engines wait, and move once this machine reads the file.
func TestEnginesMoveWaitsWhenTheMergeProbeCannotRunOverANewerFile(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      review: {effort: high}\n")
	r.base(t)
	r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n")
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		lc.Engines = config.Engines{"deep": {Description: "the deep one"}}
	}, "")
	ctx := context.Background()
	version := func(from, to string) {
		t.Helper()
		data, gen, err := r.bucket.ReadMaxStrict(ctx, infra.ProjectConfigObject, projectConfigMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		next := strings.Replace(string(data), "version: "+from+"\n", "version: "+to+"\n", 1)
		if next == string(data) {
			t.Fatalf("the project file states no version %s:\n%s", from, data)
		}
		if _, err := r.bucket.ReplaceIfType(ctx, infra.ProjectConfigObject, []byte(next), "application/yaml", gen, nil); err != nil {
			t.Fatal(err)
		}
	}
	current := strconv.Itoa(projectDocVersionOf(t, r))
	version(current, "99")
	open, fails := sharedBucketOpener, 0
	sharedBucketOpener = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if fails < 2 && strings.Contains(string(debug.Stack()), "(*enginesMoveStage).mergeRefusal") {
			fails++
			return nil, errors.New("the bucket did not open" + strings.Repeat(" again", 30))
		}
		return open(ctx, url)
	}
	t.Cleanup(func() { sharedBucketOpener = open })

	file := string(readFile(t, localLayerPath(t)))
	all := r.update(t)
	wantLines(t, all, "is a newer version (99)", "the engines wait in the repos file: the bucket did not open")
	// A cause over the cap that has no fix says no empty line for one.
	if regexp.MustCompile(`(?m)^Warning:\s*$`).MatchString(all) {
		t.Errorf("the update prints an empty warning:\n%s", all)
	}
	if now := string(readFile(t, localLayerPath(t))); fails == 0 || now != file || r.local(t).Engines["deep"].Crafts["coder"].Model != "" {
		t.Fatalf("the engines moved over a file this machine cannot read (probe failures: %d):\n%s", fails, all)
	}

	// The upgrade, as far as a test can run one: the file reads again.
	version("99", current)
	all = r.update(t) + r.update(t)
	noLayerConflict(t, all)
	if got := r.local(t).Engines["deep"]; got.Crafts["coder"].Model != "claude-opus-5" || got.Description != "the deep one" {
		t.Errorf("the local deep = %+v, want the teammate's engine and the moved model:\n%s", got, all)
	}
	r.quietAgain(t)
}

// projectDocVersionOf is the version the published project file states.
func projectDocVersionOf(t *testing.T, r *enginesMoveRig) int {
	t.Helper()
	data, _, err := r.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version int `yaml:"version"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil || doc.Version == 0 {
		t.Fatalf("the project file states no version (%v):\n%s", err, data)
	}
	return doc.Version
}

// #6834, not built (owner, 2026-12-26): a pick the published project file
// states wins over the repos file's and names an engine only that file holds.
// The move copies no engine in. It waits one update, whose publish merges the
// engine into this machine's config, and the next one moves.
func TestEnginesMoveWaitsOneUpdateForAPublishedPicksEngine(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.base(t)
	r.reposFile(t, enginesMoveBlock)
	r.publishProject(t, "engines:\n  fast:\n    crafts:\n      coder: {model: claude-sonnet-5-5}\nengine:\n  default: fast\n")

	all := r.update(t)
	wantLines(t, all, "the repos file's engines were not moved: local config: engine.default: names no engine")
	if file, _ := r.repos(t); !file.found || r.local(t).Engines["deep"].Crafts["coder"].Model != "" {
		t.Fatalf("the first update moved an engine:\n%s", all)
	}

	all = r.update(t)
	noLayerConflict(t, all)
	lc := r.local(t)
	if lc.Engines["fast"].Crafts["coder"].Model != "claude-sonnet-5-5" || lc.Engines["deep"].Crafts["coder"].Model != "claude-opus-5" || lc.Engine.Default != "fast" {
		t.Errorf("the local config holds %+v and %+v, want fast picked beside the moved deep:\n%s", lc.Engines, lc.Engine, all)
	}
	if file, _ := r.repos(t); file.found {
		t.Errorf("the repos file still holds an engine key after the second update:\n%s", all)
	}
	r.quietAgain(t)
}

// #6834: a teammate published an engine, its pick and the route that serves
// its model, and this machine's repos file still holds engines. An engine
// copied in ahead of the route stopped the update at the policy stage; left to
// the project file's merge, every update completes.
func TestEnginesMoveCompletesOverAnEngineThisMachineDoesNotRouteYet(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.reposFile(t, "  rigor:\n    default: pro\n")
	r.update(t)
	r.update(t)
	ctx := context.Background()
	data, gen, err := r.bucket.ReadMaxStrict(ctx, infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["engines"].(map[string]any)["fast"] = map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "qwen/model-q"}}}
	doc["engine"] = map[string]any{"default": "fast"}
	doc["model_routing"] = append(doc["model_routing"].([]any), map[string]any{"match": "qwen/*", "chain": []any{map[string]any{"kind": "provider", "provider": "openrouter"}}})
	openrouter := doc["providers"].(map[string]any)["openrouter"].(map[string]any)
	openrouter["models"] = append(openrouter["models"].([]any), "qwen/*")
	next, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.bucket.ReplaceIfType(ctx, infra.ProjectConfigObject, next, "application/yaml", gen, nil); err != nil {
		t.Fatal(err)
	}
	path := localLayerPath(t)
	text := string(readFile(t, path))
	with := strings.Replace(text, "defaults:\n", "defaults:\n"+enginesMoveBlock, 1)
	if with == text {
		t.Fatalf("the repos file states no defaults:\n%s", text)
	}
	if err := os.WriteFile(path, []byte(with), 0o600); err != nil {
		t.Fatal(err)
	}

	all := r.update(t) + r.update(t)
	lc := r.local(t)
	if lc.Engines["fast"].Crafts["coder"].Model != "qwen/model-q" || lc.Engines["deep"].Crafts["coder"].Model != "claude-opus-5" || lc.Engine.Default != "fast" {
		t.Errorf("the local config holds %+v and %+v, want the teammate's fast picked beside the moved deep:\n%s", lc.Engines, lc.Engine, all)
	}
	if file, _ := r.repos(t); file.found {
		t.Errorf("the repos file still holds an engine key after two updates:\n%s", all)
	}
	r.update(t)
}

// #6834: the lines the move prints, one row per line that said the wrong
// thing. A row's lines are what one update, or one merge, printed.
func TestEnginesMoveLines(t *testing.T) {
	merged := func(engines config.Engines, unrouted bool) func(*testing.T) string {
		return func(t *testing.T) string {
			local := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nbucket_url: file:///tmp/none\n"))
			mv := mergeReposEngines(local, nil, reposEngines{hasEngines: true, engines: engines}, func(string) bool { return unrouted })
			return strings.Join(mv.named, "\n")
		}
	}
	coder := func(c config.Craft) config.Engine {
		return config.Engine{Crafts: map[string]config.Craft{config.CraftCoder: c}}
	}
	// The published layer lost its defaults, so the engine no route serves and
	// the pick that names it are left in the file's backup.
	backedUp := func(t *testing.T) string {
		r := newEnginesMoveRig(t, "")
		r.update(t)
		r.update(t)
		r.lostDefaults(t, "  engines:\n    deep-thinker:\n      crafts:\n        coder: {model: vendor/"+strings.Repeat("m", 60)+"}\n  engine:\n    default: deep-thinker\n", "", "")
		return r.update(t)
	}
	for _, row := range []struct {
		name  string
		lines func(*testing.T) string
		want  []string
		not   []string
	}{
		{
			name: "access names a validated engine and craft",
			lines: merged(config.Engines{
				"deep":          coder(config.Craft{Access: "pool"}),
				"deep; touch x": coder(config.Craft{Access: "pool"}),
				"wide":          {Crafts: map[string]config.Craft{"coder; touch y": {Access: "pool"}}},
			}, false),
			want: []string{
				"engines.deep.crafts.coder.access in the repos file is not moved: route its model with fugaro routing set",
				"a craft's access in the repos file is not moved: route its model with fugaro routing set",
			},
			not: []string{"touch x.access", "touch y.access"},
		},
		{
			name: "a model with shell characters is not printed",
			lines: merged(config.Engines{
				"deep": coder(config.Craft{Model: "vendor/m;touch$x"}),
				"tick": coder(config.Craft{Model: "vendor/m`id`"}),
				"real": coder(config.Craft{Model: "vendor/model-4.5:free[1m]"}),
			}, true),
			want: []string{
				"engine deep stays in the repos file: no routing entry matches its model; add one with fugaro routing",
				"engine tick stays in the repos file: no routing entry matches its model; add one with fugaro routing",
				"engine real stays in the repos file: no routing entry matches vendor/model-4.5:free[1m]; add one with fugaro routing",
			},
			not: []string{"touch", "`"},
		},
		{
			name:  "the longer fix keeps its end",
			lines: backedUp,
			want:  []string{"engine deep-thinker is only in the backup: no routing entry matches vendor/...; add one, then fugaro engines set deep-thinker\n"},
		},
		{
			name:  "a pick's engine is not said to stay",
			lines: backedUp,
			want:  []string{"engine.default is only in the backup: it names deep-thinker, which is not moved\n"},
			not:   []string{"which stays"},
		},
		{
			name: "kept is said only of a value the merge left",
			lines: func(t *testing.T) string {
				r := newEnginesMovePlainRig(t)
				r.appendLocal(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-sonnet-5-5}\n      review: {model: claude-sonnet-5-5}\n")
				r.base(t)
				r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n        review: {model: claude-opus-5}\n")
				r.publishProjectWith(t, func(lc *localcfg.Config) {
					lc.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{
						"coder": {Model: "claude-haiku-5"}, "review": {Model: "claude-sonnet-5-5"}}}}
				}, "")
				all := r.update(t)
				if got := r.local(t).Engines["deep"].Crafts["coder"].Model; got != "claude-haiku-5" {
					t.Errorf("the local deep runs coder on %q, want the teammate's claude-haiku-5:\n%s", got, all)
				}
				return all
			},
			want: []string{"engines.deep.crafts.review.model: kept claude-sonnet-5-5 from this machine's config, not the repos file's claude-opus-5"},
			not:  []string{"engines.deep.crafts.coder.model: kept"},
		},
		{
			name: "the wait names config pull",
			lines: func(t *testing.T) string {
				r := newEnginesMovePlainRig(t)
				r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n")
				r.publishProject(t, "")
				// A value of this machine's own, so the lost base cannot be passed over.
				r.appendLocal(t, "project_config_generation: 424242\nbase_branch: mine\n")
				// The project file's own stage refuses the same base afterwards.
				out, errOut, _ := executeStdin(t, "aurora\n", "update")
				return out + errOut
			},
			want: []string{"the engines wait in the repos file: the bucket no longer holds generation 424242, the base of this change\n", "Warning: run fugaro config pull\n"},
			not:  []string{"next fugaro update"},
		},
		{
			name: "a long fix leaves the cause whole",
			lines: func(t *testing.T) string {
				r := newEnginesMovePlainRig(t)
				r.run.AddServiceURI(infra.CredentialsServiceName, fenceOwnAddress)
				r.reposFile(t, "  engines:\n    deep:\n      crafts:\n        coder: {model: claude-opus-5}\n")
				r.publishProject(t, "credentials_service:\n  url: "+fenceForgedAddress+"\n")
				out, errOut, _ := executeStdin(t, "aurora\n", "update")
				return out + errOut
			},
			want: []string{
				"the engines wait in the repos file: the shared config names fugaro-credentials-999999999999.us-east5.run.app, not this",
				"Warning: find the last good one in fugaro config history, then run fugaro config rollback <generation>\n",
			},
		},
		{
			name: "an invalid merge's problem is whole",
			lines: func(t *testing.T) string {
				r := newEnginesMovePlainRig(t)
				r.appendLocal(t, enginesConvergeProvidersYAML)
				r.reposFile(t, "  engines:\n    fast:\n      crafts:\n        coder: {model: deepseek/model-a}\n")
				r.publishProject(t, "engines:\n  fast:\n    crafts:\n      coder: {effort: high}\n")
				return r.update(t)
			},
			want: []string{
				"Warning: the engines wait in the repos file: the merged config is invalid\n",
				"Warning: engines.fast.crafts.coder.effort: refused: provider openrouter serves deepseek/model-a with no thinking",
			},
		},
		{
			name: "a block of the wrong type says its type error",
			lines: func(*testing.T) string {
				return enginesLine(enginesNotMoved + oneLineCLI(readReposEngines([]byte("defaults:\n  engines: [deep]\n")).bad))
			},
			want: []string{"the repos file's engines were not moved: defaults.engines: line 2: cannot unmarshal"},
			not:  []string{"unmarshal errors"},
		},
	} {
		t.Run(row.name, func(t *testing.T) {
			var said []string
			for _, line := range strings.Split(row.lines(t), "\n") {
				if strings.Contains(line, "engine") || strings.Contains(line, "repos file") || strings.Contains(line, "fugaro config ") {
					said = append(said, line)
				}
			}
			all := strings.Join(said, "\n") + "\n"
			wantLines(t, all, row.want...)
			for _, not := range row.not {
				if strings.Contains(all, not) {
					t.Errorf("the lines say %q:\n%s", not, all)
				}
			}
			for _, line := range said {
				// The step list puts its mark and the stage's name before a detail.
				if _, detail, ok := strings.Cut(line, initflow.EnginesMove); ok {
					line = strings.TrimSpace(detail)
				}
				if slices.ContainsFunc(row.want, func(w string) bool { return strings.Contains(line, strings.TrimSpace(w)) }) && len([]rune(line)) > 140 {
					t.Errorf("a line is over 140 characters: %q", line)
				}
			}
		})
	}
}

// objectGenerations is every generation of every object the runs bucket holds.
func (r *enginesMoveRig) objectGenerations(t *testing.T) []string {
	t.Helper()
	var out []string
	it := r.gcs.Client(t).Bucket(initRunsBucket).Objects(context.Background(), &storage.Query{Versions: true})
	for {
		o, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, o.Name+"#"+strconv.FormatInt(o.Generation, 10))
	}
	slices.Sort(out)
	return out
}

// #6834: the merge the move runs dry is the publish's own, here over a state
// where that publish writes: a teammate's engine to take and the moved ones to
// publish. It returns the merged document and writes no object, generation or
// file.
func TestEnginesMoveDryRunWritesNothing(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	r.base(t)
	r.reposFile(t, enginesMoveBlock)
	r.publishProject(t, "engines:\n  theirs:\n    crafts:\n      coder: {model: claude-sonnet-5-5}\n")
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	// The rig's config still holds the retired build account, on which the
	// publish skips before its merge: cleared as publishProjectWith clears it.
	lc.Build.ServiceAccount = ""
	next := *lc
	next.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}}
	next.Engine = config.LayerEngine{Default: "deep"}
	files := func() map[string]string {
		out := map[string]string{}
		for _, p := range filesUnder(t, r.dir) {
			if data, err := os.ReadFile(filepath.Join(r.dir, p)); err == nil {
				out[p] = string(data)
			} else {
				out[p] = ""
			}
		}
		return out
	}
	objects, before := r.objectGenerations(t), files()

	s := newEnginesMoveStage(&initEngine{r: &initRun{o: &initOptions{}, w: io.Discard}, lc: lc, path: r.cfg})
	why, fix, untried, merged := s.mergeRefusal(context.Background(), &next)
	if why != "" || fix != "" || untried != "" || merged == nil {
		t.Fatalf("the dry run = %q, %q, %q, %v; want a merged document and no refusal", why, fix, untried, merged)
	}
	if coderOf(merged.Engines, "theirs") != "claude-sonnet-5-5" || coderOf(merged.Engines, "deep") != "claude-opus-5" || merged.Engine.Default != "deep" {
		t.Errorf("the merged document holds %+v and %+v, want the teammate's engine beside the moved one", merged.Engines, merged.Engine)
	}
	if now := r.objectGenerations(t); !slices.Equal(now, objects) {
		t.Errorf("the dry run wrote the bucket:\n%v\nwas:\n%v", now, objects)
	}
	if now := files(); !maps.Equal(now, before) {
		t.Errorf("the dry run wrote a file: %v, was %v", slices.Sorted(maps.Keys(now)), slices.Sorted(maps.Keys(before)))
	}
	if len(lc.Engines) != 0 || lc.Engine.Default != "" {
		t.Errorf("the dry run wrote the config it was given: %+v %+v", lc.Engines, lc.Engine)
	}
}

// #6834: `areas` moves with the rest of the pick, in the file's order, and
// reaches the node in the same update.
func TestUpdateEngineMoveMovesAreas(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.reposFile(t, strings.Replace(enginesMoveBlock, "    repos:\n      acme/app: wide\n",
		"    areas:\n      - {name: web, match: \"web/**\", engine: wide}\n      - {name: api, match: \"api/**\", engine: deep}\n", 1))
	want := []config.EngineArea{{Name: "web", Match: "web/**", Engine: "wide"}, {Name: "api", Match: "api/**", Engine: "deep"}}

	all := r.update(t)
	if got := r.local(t).Engine; !reflect.DeepEqual(got.Areas, want) || got.Default != "deep" {
		t.Errorf("the local pick = %+v, want the two rules in the file's order:\n%s", got, all)
	}
	if p := convergeNode(t, r.conv); p.Engine == nil || !reflect.DeepEqual(p.Engine.Areas, want) {
		t.Errorf("the node's pick = %+v, want the two rules in the file's order:\n%s", p.Engine, all)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
	wantLines(t, all, "engine.areas moved from the repos file into the local config", "engine.default, engine.areas: once on the policy node")
	r.secondUpdateWritesNothing(t)
}

// #6834: the published layer holds no engines, so both blocks are cut whole,
// and the default names an engine no route serves. The pick goes with its
// engine into the backup, and the line says so; the rest moves.
func TestEnginesMoveLeavesAPickInTheBackupWhenBothBlocksAreCut(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	block := "  engines:\n    lost:\n      crafts:\n        coder: {model: vendor/model-x}\n" + strings.TrimPrefix(enginesMoveBlock, "  engines:\n")
	r.lostDefaults(t, strings.Replace(block, "default: deep", "default: lost", 1), "  svc:\n", "  svc:\n    description: the service\n")

	all := r.update(t)
	noLayerConflict(t, all)
	wantLines(t, all,
		"engine.default is only in the backup: it names lost, which is not moved",
		"engine lost is only in the backup: no routing entry matches vendor/model-x; add one, then fugaro engines set",
		"engine.repos.acme/app (wide) moved from the repos file into the local config")
	if strings.Contains(all, "stays in the repos file") {
		t.Errorf("the update says a key stays in a file it cut:\n%s", all)
	}
	p := convergeNode(t, r.conv)
	var node config.LayerEngine
	if p.Engine != nil {
		node = *p.Engine
	}
	picks := map[string]config.LayerEngine{"this machine's file": r.local(t).Engine, "the node": node}
	for where, pick := range picks {
		if pick.Default != "" || pick.Repos["acme/app"] != "wide" {
			t.Errorf("%s holds the pick %+v, want no default and acme/app on wide:\n%s", where, pick, all)
		}
	}
	for where, engines := range map[string]config.Engines{"this machine's file": r.local(t).Engines, "the node": p.Engines} {
		if _, ok := engines["lost"]; ok || coderOf(engines, "deep") != "claude-opus-5" {
			t.Errorf("%s holds %s, want deep and wide without lost", where, jsonText(engines))
		}
	}
	for where, text := range r.layerTexts(t) {
		if readReposEngines([]byte(text)).found || !strings.Contains(text, "description: the service") {
			t.Errorf("the %s holds an engine key, or lost this machine's edit:\n%s", where, text)
		}
	}
	backups, _ := filepath.Glob(localLayerPath(t) + ".bak-*")
	if !slices.ContainsFunc(backups, func(b string) bool {
		was := readReposEngines(readFile(t, b))
		return was.pick.Default == "lost" && coderOf(was.engines, "lost") == "vendor/model-x"
	}) {
		t.Errorf("no backup of the repos file holds the default and its engine: %v", backups)
	}
	r.secondUpdateWritesNothing(t)
}

// engineState is everywhere an update can leave an engine: the node (on a
// converge rig), this machine's config, its repos file and that file's
// backups, and the published layer at its generation.
func (r *enginesMoveRig) engineState(t *testing.T) map[string]string {
	t.Helper()
	pub, gen, err := r.bucket.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	lc := r.local(t)
	backups, _ := filepath.Glob(localLayerPath(t) + ".bak-*")
	state := map[string]string{
		"the local config's engines": jsonText(lc.Engines) + jsonText(lc.Engine) + lc.LayerGeneration,
		"the repos file":             readFileString(t, localLayerPath(t)),
		"the repos file's backups":   strings.Join(backups, "\n"),
		"the published layer":        jsonText(gen) + "\n" + string(pub),
	}
	if r.conv != nil {
		p := convergeNode(t, r.conv)
		state["the node's engines"] = jsonText(p.Engines) + jsonText(p.Engine)
	}
	return state
}

// D5100 through a whole update: a coding agent's session is told once that
// the owner's update moves the engines, and no engine is written anywhere.
// The owner's next update moves them.
func TestUpdateEngineMoveThroughAnAgentSessionsUpdate(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	r.reposFile(t, enginesMoveBlock)
	before := r.engineState(t)

	agentSession(t)
	out, errOut, err := executeScreen(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update in an agent's session stopped at %s: %v\n%s", stoppedStage(out), err, out+errOut)
	}
	// An agent's session gets the account as JSON on stdout, where the line is
	// the step's detail, and the lines a person reads on stderr.
	if said, step := strings.Count(errOut, enginesMoveAgent), strings.Count(out, `"detail": "`+enginesMoveAgent+`"`); said != 1 || step != 1 {
		t.Errorf("the screen says %q %d times and the account's step %d times, want once each:\n%s", enginesMoveAgent, said, step, out+errOut)
	}
	for what, now := range r.engineState(t) {
		if now != before[what] {
			t.Errorf("an agent's session wrote %s:\n%s\nwas:\n%s", what, now, before[what])
		}
	}

	noAgentSession(t)
	all := r.update(t)
	wantLines(t, all, "moved 4 engine entries")
	if got := coderOf(convergeNode(t, r.conv).Engines, "deep"); got != "claude-opus-5" {
		t.Errorf("the node's deep runs coder on %q after the owner's update, want claude-opus-5:\n%s", got, all)
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
}

// #6834: a stale machine and a teammate's change to one engine, on the rig
// whose project file really merges. The teammate moved first and then changed
// deep's model: the node and the bucket's project file hold theirs, this
// machine's policy generation is behind, and its repos file still holds the
// engine as it was. Their model stands everywhere, beside what only the repos
// file states.
func TestUpdateEngineMoveStaleMachineAndATeammatesEngine(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.staleMachine(t, func(map[string]any) {})
	r.teammate(t, map[string]any{
		"b":    json.RawMessage(jsonText(r.local(t).Engines["b"])),
		"deep": map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "claude-sonnet-5-5"}}},
	})
	r.reposFile(t, enginesMoveBlock)

	all := r.update(t)
	noLayerConflict(t, all)
	wantLines(t, all, "engines.deep.crafts.coder.model: kept claude-sonnet-5-5 from the published project config, not the repos file's claude-opus-5", "moved 4 engine entries")
	data, _, err := r.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	p, lc, doc := convergeNode(t, r.conv), r.local(t), parseLocalConfigBytes(t, data)
	for where, engines := range map[string]config.Engines{"the node": p.Engines, "this machine's file": lc.Engines, "the bucket's project file": doc.Engines} {
		if got := engines["deep"]; got.Crafts["coder"].Model != "claude-sonnet-5-5" || got.Description != "thorough" {
			t.Errorf("%s holds deep as %s, want the teammate's claude-sonnet-5-5 and the moved description:\n%s", where, jsonText(got), all)
		}
		if engines["wide"].Extends != "deep" || engines["b"].Crafts["coder"].Effort != "low" {
			t.Errorf("%s holds wide as %s and b as %s, want the moved wide and b as it was", where, jsonText(engines["wide"]), jsonText(engines["b"]))
		}
	}
	picks := map[string]config.LayerEngine{"this machine's file": lc.Engine, "the bucket's project file": doc.Engine}
	if p.Engine != nil {
		picks["the node"] = *p.Engine
	}
	for _, where := range []string{"the node", "this machine's file", "the bucket's project file"} {
		if pick := picks[where]; pick.Default != "deep" || pick.Repos["acme/app"] != "wide" {
			t.Errorf("%s holds the pick %+v, want the moved default and repository", where, pick)
		}
	}
	if file, pub := r.repos(t); file.found || pub.found {
		t.Errorf("the repos file (%v) or the published layer (%v) still holds an engine key", file.found, pub.found)
	}
	r.secondUpdateWritesNothing(t)
}

// #7026: the shell-file case after the `defaults` cut. A teammate's layer
// states no defaults, and this machine took everything else out of its file:
// cut of its defaults, the file is the shell a created layer starts from,
// which every reader used to take for no file of the owner's and seed from the
// published layer — undoing this machine's unpublished removal of the templates
// and default_template. The cut file descends from a published layer (the config
// records its generation), so it is the owner's document: the removal stands.
// It is an executable one, which `fugaro update` never publishes, so the update
// refuses and names the door that does — and that door merges both removals.
func TestUpdateEngineMoveCutsTheFileToTheShell(t *testing.T) {
	const rest = "templates:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\ndefault_template: svc\n"
	r := newEnginesMoveRig(t, "")
	r.update(t)
	r.update(t)
	r.lostDefaults(t, enginesMoveBlock, rest, "")
	mine := readFileString(t, localLayerPath(t))
	if mine != string(layerRigorShell(r.local(t)))+"defaults:\n"+enginesMoveBlock {
		t.Fatalf("the fixture's file is not the shell and its engines:\n%s", mine)
	}

	// The cut file descends from a published layer (the config records its
	// generation), so the layer stage reads it as this machine's document and
	// does NOT seed the published layer over it. The removal is executable
	// (`svc` runs commands), and `fugaro update` publishes no executable
	// change: it refuses and names the door that takes it.
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	all := out + errOut
	for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
		if coderOf(engines, "deep") != "claude-opus-5" || engines["wide"].Extends != "deep" {
			t.Errorf("%s holds %s, want the moved deep and wide:\n%s", where, jsonText(engines), all)
		}
	}
	// The removal stands: the repos file is the shell the cut left, not the
	// published layer seeded over it.
	if got := readFileString(t, localLayerPath(t)); got != string(layerRigorShell(r.local(t))) {
		t.Errorf("the cut file is not the shell, so the removal was undone:\n%s", got)
	}
	_, named, _ := strings.Cut(all, "the file as it was is in ")
	name, _, _ := strings.Cut(named, "\n")
	if name == "" || readFileString(t, filepath.Join(filepath.Dir(localLayerPath(t)), strings.TrimSpace(name))) != mine {
		t.Errorf("no line names a backup that holds the file as it was (%q):\n%s", name, all)
	}
	if err == nil || !strings.Contains(all+ErrorText(err), "config publish --executable-changes") {
		t.Fatalf("the update did not refuse the executable removal, or named no fix: %v\n%s", err, all)
	}
	// The cut is the published layer's own shape, so the record it takes with the
	// move is the published generation: the layer stage reads the shell the cut
	// left as this machine's own by it, and not as the file to seed over.
	if _, pubGen, rerr := r.bucket.Read(context.Background(), config.ReposKey); rerr != nil {
		t.Fatal(rerr)
	} else if got := r.local(t).LayerGeneration; got != strconv.FormatInt(pubGen, 10) {
		t.Errorf("the cut file records generation %q, want the published %d:\n%s", got, pubGen, all)
	}

	// The door the refusal names merges both removals: this machine's of the
	// templates and default_template, the teammate's of the defaults. The repos
	// file and the published layer are the anchor keys alone.
	oldCloud := openCloudBucket
	t.Cleanup(func() { openCloudBucket = oldCloud })
	openCloudBucket = openRecordBucket
	pubOut, pubErr, err := executeStdin(t, "aurora\n", "config", "publish", "--executable-changes")
	if err != nil {
		t.Fatalf("the named fix failed: %v\n%s%s", err, pubOut, pubErr)
	}
	want := string(layerRigorShell(r.local(t)))
	for _, where := range []string{"repos file", "published layer"} {
		if text := r.layerTexts(t)[where]; text != want {
			t.Errorf("the %s is not the two removals merged:\n%s\nwant:\n%s\n%s%s", where, text, want, pubOut, pubErr)
		}
	}
	r.secondUpdateWritesNothing(t)
}

// enginesMoveOwnerLayer is a published layer whose only non-anchor keys are git,
// the agent roles and the two engine blocks: cutting this machine's file to the
// shell removes the engines and nothing executable, so `fugaro update`
// publishes the cut without the executable gate.
const enginesMoveOwnerLayer = `version: 1
project: aurora
gcp_project: proj-1234
defaults:
  git: { provider: github }
` + testProjectLayerAgent + enginesMoveBlock

// #7146: a file cut to the anchors by hand while the published layer holds
// engines. The engine move seeds the published layer over such a file, undoing
// the cut; a shell that records the published generation is the owner's own
// document, so nothing is seeded and the cut publishes.
func TestUpdateEngineMoveKeepsAFileCutToTheShell(t *testing.T) {
	r := newEnginesMoveRig(t, "")
	doc := layerAfterUpdate(t, enginesMoveOwnerLayer)
	gen, err := r.bucket.Create(context.Background(), config.ReposKey, []byte(doc), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	path := localLayerPath(t)
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	r.appendLocal(t, "layer_generation: \""+strconv.FormatInt(gen, 10)+"\"\n")
	shell := layerRigorShell(r.local(t))
	if err := os.WriteFile(path, shell, 0o600); err != nil {
		t.Fatal(err)
	}

	all := r.update(t)
	if got := readFileString(t, path); got != string(shell) {
		t.Errorf("the shell was seeded over, undoing the cut:\n%s\nwant:\n%s\n%s", got, shell, all)
	}
	if got, _, err := r.bucket.Read(context.Background(), config.ReposKey); err != nil || string(got) != string(shell) {
		t.Errorf("the published layer is %q, err %v, want the shell the cut left:\n%s", got, err, all)
	}
}

// The recorded project config generation is gone and this machine otherwise
// holds what is published: one update moves the engines and publishes them
// (#7224). A teammate's change still waits, and nothing of it is written over.
func TestUpdateEngineMoveOverAGoneProjectBase(t *testing.T) {
	for name, theirs := range map[string]string{
		"same settings":     "",
		"a teammate's edit": "engines:\n  other:\n    crafts:\n      coder: {model: claude-opus-5}\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := lostProjectBaseRig(t, theirs)
			read := func() string {
				data, _, err := r.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			was, file := read(), string(readFile(t, localLayerPath(t)))

			all := r.update(t)
			if theirs != "" {
				wantLines(t, all, "the engines wait in the repos file: the bucket no longer holds generation 999999999")
				if read() != was || string(readFile(t, localLayerPath(t))) != file || len(r.local(t).Engines) != 0 {
					t.Errorf("a refused move wrote something:\n%s", all)
				}
				return
			}
			if f, _ := r.repos(t); f.found {
				t.Errorf("one update left engine keys in the repos file:\n%s", all)
			}
			if got := parseLocalConfigBytes(t, []byte(read())).Engines; len(got) == 0 {
				t.Errorf("the moved engines were not published:\n%s", all)
			}
		})
	}
}

// The recorded layer generation is gone and the repos file differs from the
// published layer only in spelling: its engines move in one update (#7224).
func TestUpdateEngineMoveOverAGoneLayerBaseWithTheSameSettings(t *testing.T) {
	r := newEnginesMovePlainRig(t)
	text, _ := r.publishLayer(t, enginesMoveBlock)
	layerRigFile(t, localLayerPath(t), "# mine\n"+text)
	r.appendLocal(t, "layer_generation: \"999999999\"\n")

	all := r.update(t)
	if f, pub := r.repos(t); f.found || pub.found || len(r.local(t).Engines) == 0 {
		t.Errorf("one update did not move the engines:\n%s", all)
	}
}

// lostProjectBaseRig is a settled installation with engines in the repos file
// and a recorded project config generation the bucket does not hold; theirs,
// when set, is what a teammate published meanwhile.
func lostProjectBaseRig(t *testing.T, theirs string) *enginesMoveRig {
	t.Helper()
	r := newEnginesMovePlainRig(t)
	r.update(t) // the keys an update adds are in the file and published
	r.update(t)
	if theirs != "" {
		r.publishProject(t, theirs)
	}
	data := regexp.MustCompile(`(?m)^project_config_generation: .*$`).ReplaceAll(readJoined(t, r.cfg), []byte(`project_config_generation: "999999999"`))
	if !strings.Contains(string(data), "999999999") {
		t.Fatalf("no recorded generation to lose:\n%s", data)
	}
	if err := localcfg.WriteConfigFile(r.cfg, data); err != nil {
		t.Fatal(err)
	}
	r.reposFile(t, enginesMoveBlock)
	return r
}

// The config the run's later stages hold takes the recorded generation with the
// engines, or their publish meets the lost base again.
func TestUpdateEngineMoveRecordsTheGenerationInTheRunsConfig(t *testing.T) {
	r := lostProjectBaseRig(t, "")
	_, gen, err := r.bucket.ReadMaxStrict(context.Background(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := enginesMoveBareStage()
	s.e.lc, s.e.path = lc, r.cfg

	if _, err := s.Apply(context.Background(), initflow.Env{}); err != nil {
		t.Fatal(err)
	}
	if want := strconv.FormatInt(gen, 10); s.e.lc.ProjectConfigGeneration != want {
		t.Errorf("the run's config records generation %q, want %s", s.e.lc.ProjectConfigGeneration, want)
	}
}

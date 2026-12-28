package cli

//fugaro:labels layer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	layerMergeRounds = "model: claude-sonnet-5-5,"
	layerMergeBucket = "fugaro-runs-proj-1234"
)

// layerMergeRig is a project layer published on a versioned fake bucket, and
// a local layer file written from that generation: the state a merge starts
// from. A file:// bucket has no generations, so it cannot stand in.
type layerMergeRig struct {
	b       *blobx.Bucket
	lc      *localcfg.Config
	file    string
	baseGen int64
}

func newLayerMergeRig(t *testing.T) *layerMergeRig {
	t.Helper()
	b := gcpfake.NewGCS(t).Bucket(t, layerMergeBucket)
	gen, err := b.Create(context.Background(), config.ReposKey, []byte(testProjectLayer), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "aurora.repos.yaml")
	if err := os.WriteFile(file, []byte(testProjectLayer), 0o600); err != nil {
		t.Fatal(err)
	}
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", LayerGeneration: strconv.FormatInt(gen, 10)}
	return &layerMergeRig{b: b, lc: lc, file: file, baseGen: gen}
}

// moveBucket is another operator's publish.
func (r *layerMergeRig) moveBucket(t *testing.T, text string) int64 {
	t.Helper()
	_, gen, err := r.b.ReadMaxStrict(context.Background(), config.ReposKey, config.ReposMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	gen, err = r.b.ReplaceIfType(context.Background(), config.ReposKey, []byte(text), "application/yaml", gen, nil)
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func (r *layerMergeRig) bucketText(t *testing.T) string {
	t.Helper()
	data, _, err := r.b.Read(context.Background(), config.ReposKey)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (r *layerMergeRig) publish(t *testing.T, ours string, res configmerge.Resolution, executable bool) (string, *config.ProjectRepos, int64, error) {
	t.Helper()
	if err := os.WriteFile(r.file, []byte(ours), 0o600); err != nil {
		t.Fatal(err)
	}
	l, ps := config.ParseProjectRepos([]byte(ours), config.ReposAnchor{})
	if len(ps) > 0 {
		t.Fatalf("fixture layer is invalid: %v", ps)
	}
	var w bytes.Buffer
	gen, err := publishRepos(context.Background(), &w, r.b, l, executable, nil, layerRecord{lc: r.lc, file: r.file, resolve: res}, nil)
	return w.String(), l, gen, err
}

func layerWithRounds(n string) string {
	return strings.Replace(testProjectLayer, layerMergeRounds, "review_rounds: "+n+", "+layerMergeRounds, 1)
}

func layerWithRigor(mode string) string {
	return strings.Replace(testProjectLayer, testProjectLayerAgent, testProjectLayerAgent+"  rigor: { default: "+mode+" }\n", 1)
}

func TestLayerPublishMergesAMovedBucket(t *testing.T) {
	r := newLayerMergeRig(t)
	theirs := r.moveBucket(t, layerWithRigor("critical"))

	_, l, gen, err := r.publish(t, layerWithRounds("2"), configmerge.Resolution{}, false)
	if err != nil {
		t.Fatalf("the moved bucket was refused instead of merged: %v", err)
	}
	if gen <= theirs {
		t.Errorf("the merge landed at generation %d, not past the one it merged against (%d)", gen, theirs)
	}
	got := r.bucketText(t)
	if !strings.Contains(got, "review_rounds: 2") || !strings.Contains(got, "default: critical") {
		t.Errorf("the published layer lost one side of the merge:\n%s", got)
	}
	if string(l.Raw) != got {
		t.Errorf("the layer handed back is not what was written:\n%s", l.Raw)
	}
	if file, _ := os.ReadFile(r.file); string(file) != got {
		t.Errorf("the local layer file is not the merged layer:\n%s", file)
	}
}

func TestLayerConflictWritesNothing(t *testing.T) {
	r := newLayerMergeRig(t)
	theirsText := layerWithRigor("critical")
	r.moveBucket(t, theirsText)
	ours := layerWithRigor("startup")

	out, _, _, err := r.publish(t, ours, configmerge.Resolution{}, false)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "another publisher changed") {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"defaults.rigor.default", "critical", "startup", "--ours", "--theirs"} {
		if !strings.Contains(out+err.Error(), want) {
			t.Errorf("the conflict does not say %q:\n%s%v", want, out, err)
		}
	}
	if got := r.bucketText(t); got != theirsText {
		t.Errorf("a conflict wrote to the bucket:\n%s", got)
	}
	if file, _ := os.ReadFile(r.file); string(file) != ours {
		t.Errorf("a conflict wrote the local layer file:\n%s", file)
	}
}

func TestLayerOursResolves(t *testing.T) {
	for name, tc := range map[string]struct {
		res  configmerge.Resolution
		want string
	}{
		"all ours":     {configmerge.Resolution{All: configmerge.SideOurs}, "default: startup"},
		"all theirs":   {configmerge.Resolution{All: configmerge.SideTheirs}, "default: critical"},
		"one key":      {configmerge.Resolution{Keys: map[string]configmerge.Side{"defaults.rigor.default": configmerge.SideOurs}}, "default: startup"},
		"key over all": {configmerge.Resolution{All: configmerge.SideTheirs, Keys: map[string]configmerge.Side{"defaults.rigor.default": configmerge.SideOurs}}, "default: startup"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLayerMergeRig(t)
			r.moveBucket(t, layerWithRigor("critical"))
			if _, _, _, err := r.publish(t, layerWithRigor("startup"), tc.res, false); err != nil {
				t.Fatal(err)
			}
			if got := r.bucketText(t); !strings.Contains(got, tc.want) {
				t.Errorf("want %q in the published layer:\n%s", tc.want, got)
			}
		})
	}
}

func TestLayerRetriesThenRefuses(t *testing.T) {
	r := newLayerMergeRig(t)
	r.moveBucket(t, layerWithRigor("critical"))
	races := 0
	race := layerPublishRace
	t.Cleanup(func() { layerPublishRace = race })
	layerPublishRace = func(context.Context, *blobx.Bucket) {
		races++
		r.moveBucket(t, layerWithRigor("critical")+"# publish "+strconv.Itoa(races)+"\n")
	}

	_, _, _, err := r.publish(t, layerWithRounds("2"), configmerge.Resolution{}, false)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "another publisher changed") {
		t.Fatalf("err = %v", err)
	}
	if races != 3 {
		t.Errorf("the publish tried %d times, want 3", races)
	}
	if got := r.bucketText(t); strings.Contains(got, "review_rounds") {
		t.Errorf("a refused publish wrote:\n%s", got)
	}
}

func TestLayerRetrySucceedsWhenTheRaceStops(t *testing.T) {
	r := newLayerMergeRig(t)
	r.moveBucket(t, layerWithRigor("critical"))
	races := 0
	race := layerPublishRace
	t.Cleanup(func() { layerPublishRace = race })
	layerPublishRace = func(context.Context, *blobx.Bucket) {
		if races++; races == 1 {
			r.moveBucket(t, layerWithRigor("pro"))
		}
	}
	if _, _, _, err := r.publish(t, layerWithRounds("2"), configmerge.Resolution{}, false); err != nil {
		t.Fatal(err)
	}
	if got := r.bucketText(t); !strings.Contains(got, "review_rounds: 2") || !strings.Contains(got, "default: pro") {
		t.Errorf("the retry lost a side:\n%s", got)
	}
}

func TestLayerBaseGoneRefuses(t *testing.T) {
	r := newLayerMergeRig(t)
	theirsText := layerWithRigor("critical")
	r.moveBucket(t, theirsText)
	r.lc.LayerGeneration = "999999999"

	_, _, _, err := r.publish(t, layerWithRounds("2"), configmerge.Resolution{}, false)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro config pull") {
		t.Fatalf("err = %v", err)
	}
	if got := r.bucketText(t); got != theirsText {
		t.Errorf("a refused publish wrote:\n%s", got)
	}
}

func TestMergedExecutableChangeStillGated(t *testing.T) {
	exec := func(cmd string) string {
		return strings.Replace(testProjectLayer, "test: sh test.sh", "test: "+cmd, 1)
	}
	t.Run("another operator's change does not refuse this publish", func(t *testing.T) {
		r := newLayerMergeRig(t)
		r.moveBucket(t, exec("sh other.sh"))
		if _, _, _, err := r.publish(t, layerWithRounds("2"), configmerge.Resolution{}, false); err != nil {
			t.Fatalf("an executable change this publish did not make refused it: %v", err)
		}
		if got := r.bucketText(t); !strings.Contains(got, "other.sh") || !strings.Contains(got, "review_rounds: 2") {
			t.Errorf("the merge lost a side:\n%s", got)
		}
	})
	t.Run("this publish's own change is still refused", func(t *testing.T) {
		r := newLayerMergeRig(t)
		moved := r.moveBucket(t, layerWithRigor("critical"))
		out, _, _, err := r.publish(t, exec("sh mine.sh"), configmerge.Resolution{}, false)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--executable-changes") {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if got := r.bucketText(t); strings.Contains(got, "mine.sh") {
			t.Errorf("a gated change was written:\n%s", got)
		}
		_, gen, _ := r.b.ReadMaxStrict(context.Background(), config.ReposKey, config.ReposMaxBytes)
		if gen != moved {
			t.Errorf("the bucket moved from %d to %d on a refusal", moved, gen)
		}
	})
}

func TestLayerPublishWithoutGenerationsWritesAsBefore(t *testing.T) {
	b, err := blobx.Open(context.Background(), "mem://")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.Create(context.Background(), config.ReposKey, []byte(testProjectLayer), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	l, _ := config.ParseProjectRepos([]byte(layerWithRounds("2")), config.ReposAnchor{})
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", LayerGeneration: "5"}
	var w bytes.Buffer
	if _, err := publishRepos(context.Background(), &w, b, l, false, nil, layerRecord{lc: lc}, nil); err != nil {
		t.Fatalf("a backend with no generations must publish as it did: %v", err)
	}
	if data, _, _ := b.Read(context.Background(), config.ReposKey); !strings.Contains(string(data), "review_rounds: 2") {
		t.Errorf("not written:\n%s", data)
	}
}

func TestMergeFlagsBuildAResolution(t *testing.T) {
	parse := func(args ...string) (configmerge.Resolution, error) {
		var f mergeFlags
		cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
		addMergeFlags(cmd, &f)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			return configmerge.Resolution{}, err
		}
		return f.resolution()
	}
	if res, err := parse("--ours"); err != nil || res.All != configmerge.SideOurs {
		t.Errorf("bare --ours = %+v, %v", res, err)
	}
	res, err := parse("--theirs", "--ours=a.b", "--ours=c")
	if err != nil || res.All != configmerge.SideTheirs || res.Keys["a.b"] != configmerge.SideOurs || res.Keys["c"] != configmerge.SideOurs {
		t.Errorf("mixed = %+v, %v", res, err)
	}
	if _, err := parse("--ours", "--theirs"); err == nil {
		t.Error("both bare sides were accepted")
	}
	if _, err := parse("--ours=a", "--theirs=a"); err == nil {
		t.Error("one key on both sides was accepted")
	}
	var empty mergeFlags
	if res, err := empty.resolution(); err != nil || res.All != "" || len(res.Keys) != 0 {
		t.Errorf("no flag = %+v, %v", res, err)
	}
}

// layerOnGCS puts the layer stage's bucket on a versioned fake that holds
// testProjectLayer, and answers it with the generation that layer landed at.
func layerOnGCS(t *testing.T) (*layerMergeRig, int64) {
	t.Helper()
	gcs := gcpfake.NewGCS(t)
	b := gcs.Bucket(t, layerMergeBucket)
	gen, err := b.Create(context.Background(), config.ReposKey, []byte(testProjectLayer), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	old := openRecordBucket
	t.Cleanup(func() { openRecordBucket = old })
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return gcs.Bucket(t, layerMergeBucket), nil }
	return &layerMergeRig{b: b, baseGen: gen}, gen
}

// A publish that landed since this machine's layer file was written is merged
// into it, not refused and not re-seeded over it (D854 no longer applies where
// the backend keeps generations).
func TestUpdateLayerStageMergesWhenThePublishedGenerationIsNewer(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	rig, base := layerOnGCS(t)
	rig.moveBucket(t, layerWithRigor("critical"))
	recordLayer(t, layerWithRounds("2"), strconv.FormatInt(base, 10))

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	got := rig.bucketText(t)
	if !strings.Contains(got, "review_rounds: 2") || !strings.Contains(got, "default: critical") {
		t.Errorf("the published layer lost a side of the merge:\n%s", got)
	}
	if data, _ := os.ReadFile(path); string(data) != got {
		t.Errorf("the local layer file is not the merged layer:\n%s", data)
	}
}

// A base the bucket no longer holds cannot be merged against, and the refusal
// names the command that fetches the bucket's layer.
func TestUpdateLayerStageRefusesWhenTheRecordedGenerationIsGone(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	rig, _ := layerOnGCS(t)
	theirs := layerWithRigor("critical")
	rig.moveBucket(t, theirs)
	recordLayer(t, layerWithRounds("2"), "999999999")

	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(out+errOut+err.Error(), "fugaro config pull") {
		t.Fatalf("err = %v\n%s%s", err, out, errOut)
	}
	if got := rig.bucketText(t); got != theirs {
		t.Errorf("a refused publish wrote:\n%s", got)
	}
	if data, _ := os.ReadFile(path); string(data) != layerWithRounds("2") {
		t.Errorf("the local layer file changed on a refusal:\n%s", data)
	}
}

// A gone base with nothing but spelling between the file and the object loses
// nothing either way, so update goes on (#7224).
func TestUpdateLayerStageConvergesOverAGoneBaseWithTheSameSettings(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	rig, gen := layerOnGCS(t)
	theirs := rig.bucketText(t)
	mine := "# mine\n" + theirs
	recordLayer(t, mine, "999999999")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	if got := rig.bucketText(t); got != theirs {
		t.Errorf("the published layer was rewritten:\n%s", got)
	}
	if data, _ := os.ReadFile(path); string(data) != theirs {
		t.Errorf("the local layer file is not the published one:\n%s", data)
	}
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil || lc.LayerGeneration != strconv.FormatInt(gen, 10) {
		t.Errorf("recorded generation = %q (%v), want %d", lc.LayerGeneration, err, gen)
	}
}

// Without generations there is no base to merge against, so D854's re-seed
// stays.
func TestUpdateLayerStageReseedsWhenTheBackendKeepsNoGenerations(t *testing.T) {
	newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)
	recordLayer(t, localEdit, "3")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	if data, _ := os.ReadFile(path); string(data) != layerAfterUpdate(t, testProjectLayer) {
		t.Errorf("the local layer file was not re-seeded:\n%s", data)
	}
}

func layerWithClaim(provider string) string {
	return strings.Replace(testProjectLayer, testProjectLayerAgent, testProjectLayerAgent+"claude_models:\n  "+provider+": [anthropic/claude-x]\n", 1)
}

// Each side's claim is valid alone; together they overlap, which the plain
// publish refuses and the merge must too.
func TestLayerMergedClaimsAreJudgedLikeAPlainPublish(t *testing.T) {
	r := newLayerMergeRig(t)
	theirsText := layerWithClaim("pa")
	r.moveBucket(t, theirsText)
	r.lc.Providers = map[string]config.ModelProvider{
		"pa": {Kind: "anthropic-compat", Models: []string{"anthropic/*"}},
		"pb": {Kind: "anthropic-compat", Models: []string{"anthropic/*"}},
	}
	_, _, _, err := r.publish(t, layerWithClaim("pb"), configmerge.Resolution{}, false)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "merged layer is invalid") {
		t.Fatalf("err = %v", err)
	}
	if got := r.bucketText(t); got != theirsText {
		t.Errorf("a refused merge wrote:\n%s", got)
	}
}

// A published layer that does not validate may hold a hand-edited credential,
// so a conflict never prints its values.
func TestLayerConflictHidesAnInvalidPublishedLayer(t *testing.T) {
	r := newLayerMergeRig(t)
	const marker = "PLACEHOLDER-VALUE-7"
	r.moveBucket(t, strings.Replace(layerWithRigor("critical"), "default: critical", "default: "+marker, 1))
	out, _, _, err := r.publish(t, layerWithRigor("startup"), configmerge.Resolution{}, false)
	if err == nil {
		t.Fatal("a conflict was published")
	}
	if strings.Contains(out+err.Error(), marker) {
		t.Errorf("an invalid published layer's value was printed:\n%s", out)
	}
	if !strings.Contains(out, "(hidden: the published layer is invalid)") {
		t.Errorf("the hidden value is not said:\n%s", out)
	}
}

func TestLayerConflictLinesFitTheLimit(t *testing.T) {
	long := strings.Repeat("x", 300)
	var w bytes.Buffer
	_ = layerConflictsRefusal(&w, []configmerge.Conflict{{Path: []string{"defaults", "rigor", "default"}, Base: long, Ours: long, Theirs: long}}, false, true)
	for _, line := range strings.Split(strings.TrimSpace(w.String()), "\n") {
		if len(line) > 140 {
			t.Errorf("%d characters: %s", len(line), line)
		}
	}
}

func TestMergeFlagNamesItselfInItsError(t *testing.T) {
	cmd := &cobra.Command{Use: "x", RunE: func(*cobra.Command, []string) error { return nil }}
	var f mergeFlags
	addMergeFlags(cmd, &f)
	cmd.SetArgs([]string{"--theirs="})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--theirs=KEY") {
		t.Errorf("err = %v", err)
	}
}

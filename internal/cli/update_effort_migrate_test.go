package cli

//fugaro:labels update

import (
	"fmt"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const levelEffortAgent = "  agent:\n    model: claude-sonnet-5-5\n    models: { reviewer: claude-opus-5, background: claude-haiku-4-5 }\n" +
	"    levels:\n      l1:\n        focus: look hard\n        effort: low\n      l2:\n        effort: high\n"

// levelEffortLayer is aurora's layer as the release behind published it: two
// levels carrying an effort, one of them nothing else.
func levelEffortLayer() string {
	return strings.Replace(testProjectLayer, testProjectLayerAgent, levelEffortAgent, 1)
}

func craftsOfConfig(t *testing.T) config.Crafts {
	t.Helper()
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	return lc.Crafts
}

func TestUpdateMovesLevelEffortToCrafts(t *testing.T) {
	r := newLayerRig(t, levelEffortLayer())
	fakeTerminal(t)
	recordLayer(t, levelEffortLayer(), "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	crafts := craftsOfConfig(t)
	if got := crafts.Review.Effort; got != "low" {
		t.Errorf("review effort = %q, want low", got)
	}
	if got := crafts.SeniorReview.Effort; got != "high" {
		t.Errorf("senior-review effort = %q, want high", got)
	}
	local, _ := os.ReadFile(localLayerPath(t))
	published, _ := layerObject(t, r)
	for name, doc := range map[string]string{"local layer file": string(local), "published layer": published} {
		if strings.Contains(doc, "effort") || !strings.Contains(doc, "look hard") {
			t.Errorf("the %s should lose its efforts and keep the rest:\n%s", name, doc)
		}
	}
	all := out + errOut
	for _, want := range []string{"l1 effort low moved to crafts.review.effort", "level l2 had only an effort"} {
		if !strings.Contains(all, want) {
			t.Errorf("the update does not say %q:\n%s", want, all)
		}
	}
}

func TestUpdateLevelEffortCraftAlreadySet(t *testing.T) {
	r := newLayerRig(t, levelEffortLayer())
	r.appendConfig(t, "crafts:\n  senior-review: { effort: medium }\n")
	fakeTerminal(t)
	recordLayer(t, levelEffortLayer(), "0")

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got := craftsOfConfig(t).SeniorReview.Effort; got != "medium" {
		t.Errorf("senior-review effort = %q, want the craft's own medium", got)
	}
	if all := out + errOut; !strings.Contains(all, "crafts.senior-review.effort stays medium; the layer's l2 effort high is dropped") {
		t.Errorf("the update does not say the level's effort was dropped:\n%s", all)
	}
}

// The release behind published a layer with efforts and this machine has no
// file yet: one update seeds, moves and publishes, and the next changes nothing.
func TestUpdateConvergesFromLevelEffort(t *testing.T) {
	r := newLayerRig(t, levelEffortLayer())
	fakeTerminal(t)

	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got := craftsOfConfig(t).Review.Effort; got != "low" {
		t.Errorf("review effort = %q, want low", got)
	}
	first, _ := layerObject(t, r)
	if strings.Contains(first, "effort") {
		t.Errorf("the published layer still carries an effort:\n%s", first)
	}
	crafts := craftsOfConfig(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("second update: %v\n%s%s", err, out, errOut)
	}
	if again, _ := layerObject(t, r); again != first {
		t.Errorf("a second update changed the published layer")
	}
	if craftsOfConfig(t) != crafts {
		t.Errorf("a second update changed the crafts")
	}
	if all := out + errOut; strings.Contains(all, "moved to crafts") {
		t.Errorf("a second update moved efforts again:\n%s", all)
	}
}

// effortRig is the effort stage over a node the rest of the update has already
// published: the policy node as the previous release left it, with a config that
// states a craft effort the node does not carry.
type effortRig struct {
	*mapRetireRig
	e *initEngine
}

func newEffortRig(t *testing.T) *effortRig {
	t.Helper()
	rg := newMapRetireRig(t)
	e := rg.engine(t, &initOptions{door: updateDoor.name, yes: true})
	e.images = newImagesStage(e)
	e.lc.Crafts.Coder.Effort = "high"
	rg.node(t, map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []any{"github/acme/app"},
	})
	return &effortRig{rg, e}
}

func (rg *effortRig) run(t *testing.T) *initflow.Result {
	t.Helper()
	atTerminal(t, rg.e, "")
	res, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(rg.e)}, rg.e.options())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (rg *effortRig) coderEffort(t *testing.T) string {
	t.Helper()
	raw, _ := rg.nodeRaw(t, rg.e)
	node, ok, err := projectpolicy.Decode(raw)
	if err != nil || !ok {
		t.Fatalf("node does not decode: %v", err)
	}
	if node.Crafts == nil {
		return ""
	}
	return node.Crafts.Coder.Effort
}

func TestEffortPublishedAfterCredentialsStage(t *testing.T) {
	rg := newEffortRig(t)
	rg.run(t)
	if got := rg.coderEffort(t); got != "high" {
		t.Errorf("the node's coder effort = %q, want high", got)
	}
	raw, _ := rg.nodeRaw(t, rg.e)
	if !strings.Contains(string(raw), `"allow_repos"`) {
		t.Errorf("the effort publish rewrote members it does not own:\n%s", raw)
	}
	writes := rg.nodeWrites()
	rg.run(t)
	if rg.nodeWrites() != writes {
		t.Errorf("a second run wrote the node again")
	}
}

func TestUpdateHoldsEffortWhileAnImageIsOld(t *testing.T) {
	rg := newEffortRig(t)
	seedInstallationTfvars(t, rg.e, credentialsImageAt("0.1.0"))
	rg.run(t)
	if got := rg.coderEffort(t); got != "" {
		t.Errorf("the node carries effort %q while the credentials service predates the release", got)
	}
	if rg.e.lc.Crafts.Coder.Effort != "high" {
		t.Errorf("the hold dropped the local config's effort")
	}
	// A second update holds the same way, and the one after the service is
	// current publishes it.
	rg.run(t)
	if got := rg.coderEffort(t); got != "" {
		t.Errorf("the second run published effort %q under the hold", got)
	}
	seedInstallationTfvars(t, rg.e, credentialsImageAt(releaseVersion()))
	rg.run(t)
	if got := rg.coderEffort(t); got != "high" {
		t.Errorf("the node's coder effort = %q after the hold lifted, want high", got)
	}
}

func TestPolicyPublishHoldsEffortWhileAnImageIsOld(t *testing.T) {
	rg := newEffortRig(t)
	seedInstallationTfvars(t, rg.e, credentialsImageAt("0.1.0"))
	decideEffortHold(t.Context(), rg.e.lc)
	if got := publishedCrafts(rg.e.lc, &projectpolicy.Policy{}); got != nil && got.Coder.Effort != "" {
		t.Errorf("a policy publish would carry effort %q under the hold", got.Coder.Effort)
	}
	lc := *rg.e.lc
	lc.SetEffortHold("")
	if got := publishedCrafts(&lc, &projectpolicy.Policy{}); got == nil || got.Coder.Effort != "high" {
		t.Errorf("no hold: publishedCrafts = %+v, want the effort", got)
	}
}

// An image whose release is unknown (a custom base) is not older: no hold.
func TestUpdateCustomBaseDoesNotHold(t *testing.T) {
	rg := newEffortRig(t)
	seedInstallationTfvars(t, rg.e, "example.invalid/creds@sha256:"+strings.Repeat("a", 64))
	if why := effortHold(t.Context(), rg.e.images); why != "" {
		t.Errorf("hold = %q for an image with no release", why)
	}
}

// The policy stage runs before the images and the service move, so it never
// carries an effort; the effort stage does.
func TestUpdatePolicyStageCarriesNoEffort(t *testing.T) {
	rg := newEffortRig(t)
	s := newPolicyMigrateStage(rg.e)
	if _, _, err := s.plan(t.Context()); err != nil {
		t.Fatal(err)
	}
	if why, decided := rg.e.lc.EffortHold(); !decided || why == "" {
		t.Errorf("the policy stage did not hold the effort back: %q, %v", why, decided)
	}
}

func TestUpdateLevelTurnedOnByEffortFollowsMode(t *testing.T) {
	lc := &localcfg.Config{}
	m := migrateLevelEffort([]byte(levelEffortLayer()), lc)
	if m == nil {
		t.Fatal("no migration")
	}
	var got []string
	for _, l := range m.lines {
		if strings.Contains(l, "only an effort") {
			got = append(got, l)
		}
		if len(l) > 140 {
			t.Errorf("line over 140 characters: %q", l)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "level l2") {
		t.Errorf("lines = %q, want one about l2 following the rigor mode", got)
	}
}

// A cron or pipe update has nobody at the session: the effort publish loosens
// nothing, so it publishes with one info line and asks nothing.
func TestEffortPublishedWithNobodyAtTheSession(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.r.o.yes = false
	out := &syncBuf{}
	rg.e.r.cmd.SetOut(out)
	res, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(rg.e)}, rg.e.options())
	if err != nil {
		t.Fatal(err)
	}
	if got := rg.coderEffort(t); got != "high" {
		t.Fatalf("coder effort = %q, want high (stages %+v)", got, res.Stages)
	}
	if n := strings.Count(out.String(), "note: "); n != 1 {
		t.Errorf("%d info lines, want one:\n%s", n, out.String())
	}
}

// A development build never moves the credentials service, so it holds.
func TestEffortHeldOnADevelopmentBuild(t *testing.T) {
	rg := newEffortRig(t)
	was := Version
	Version = "dev"
	t.Cleanup(func() { Version = was })
	if why := effortHold(t.Context(), rg.e.images); why != credentialsDevBuildHeld {
		t.Errorf("hold = %q, want the development-build one", why)
	}
}

// Unknown is not older: an unreadable service release carries on, with a line.
func TestEffortWarnsWhenTheServiceReleaseIsUnreadable(t *testing.T) {
	rg := newEffortRig(t)
	seedInstallationTfvars(t, rg.e, "example.invalid/creds@sha256:"+strings.Repeat("a", 64))
	if why := effortHold(t.Context(), rg.e.images); why != "" {
		t.Fatalf("hold = %q, want none", why)
	}
	if w := rg.e.r.res.Warnings; len(w) != 1 || !strings.Contains(w[0], "credentials service release") || len(w[0]) > 140 {
		t.Errorf("warnings = %q", w)
	}
}

// A catalog image still built by the release behind (the rebuild did not
// land) holds the effort back: the node carries none and the run says so.
func TestUpdateHoldsEffortWhileACatalogImageIsStale(t *testing.T) {
	r, _, _ := catalogStaleRigYAML(t, catalogStaleYAML+"crafts:\n  coder: { effort: high }\n", releaseBehindBuild(), thisReleaseBuild())
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if node := convergeNode(t, r); node.Crafts != nil && node.Crafts.Coder.Effort != "" {
		t.Errorf("the node carries effort %q while a catalog image predates the release", node.Crafts.Coder.Effort)
	}
	if !strings.Contains(out+errOut, "craft efforts, limits, model lists, the test selector and effort-only engines stay") {
		t.Errorf("the update does not say the effort is held:\n%s%s", out, errOut)
	}
}

// A publish from a config no stage decided the hold for is held: the T7 fence.
func TestEffortHeldUndecidedIsHeld(t *testing.T) {
	var lc localcfg.Config
	if !effortHeld(&lc) {
		t.Error("an undecided hold must count as held")
	}
	lc.SetEffortHold("")
	if effortHeld(&lc) {
		t.Error("a decided, empty hold must not hold")
	}
	lc.SetEffortHold("images move after")
	if !effortHeld(&lc) {
		t.Error("a decided hold with a reason must hold")
	}
}

func TestEffortPublishRaiseWithNoTerminalIsCut(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.lc.Crafts.Coder.Effort = "max"
	res, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(rg.e)}, rg.e.options())
	if err != nil {
		t.Fatal(err)
	}
	if got := rg.coderEffort(t); got != "" || rg.nodeWrites() != 0 {
		t.Fatalf("coder effort = %q after %d writes, want the raise cut", got, rg.nodeWrites())
	}
	if said := fmt.Sprintf("%+v", res.Stages); !strings.Contains(said, "update at one") {
		t.Errorf("the cut does not name fugaro update: %s", said)
	}
	// At a terminal the same raise publishes.
	rg.run(t)
	if got := rg.coderEffort(t); got != "max" {
		t.Errorf("coder effort = %q at a terminal, want max", got)
	}
}

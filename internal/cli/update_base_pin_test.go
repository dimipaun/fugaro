package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
)

// failImagesStage makes every mirror built once the base pin is resolved fail:
// pinBaseFirst's own is built before, the images stage's after.
func failImagesStage(r *convergeRig) {
	build, resolve := newMirror, resolvePinnedBase
	resolved := false
	resolvePinnedBase = func(ctx context.Context, source, kind, version string) (string, error) {
		resolved = resolved || kind == "base"
		return resolve(ctx, source, kind, version)
	}
	newMirror = func(ctx context.Context, lc *localcfg.Config, allow []string) (*mirror.Mirror, error) {
		if resolved {
			return nil, errors.New("the registry went away")
		}
		return build(ctx, lc, allow)
	}
}

func convergeUpdateErr(t *testing.T, r *convergeRig) (string, error) {
	t.Helper()
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	return out + errOut, err
}

// TestImagesFailureAfterFirstApplyRecordsTheDeployedPin: the first apply
// deploys the jobs on the new base pin, so the local config names it before
// the images stage runs, and a later run keeps the jobs where they are.
func TestImagesFailureAfterFirstApplyRecordsTheDeployedPin(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.save(t)
	failImagesStage(r)

	out, err := convergeUpdateErr(t, r)
	if err == nil {
		t.Fatalf("the update went through with the images stage failing:\n%s", out)
	}
	lc, lerr := localcfg.Load(installationConfigPath())
	if lerr != nil {
		t.Fatal(lerr)
	}
	if got, want := lc.BaseImages["base"], r.pinnedBase("base", convergeRelease); got != want {
		t.Errorf("the config records base %q after the first apply deployed %q\n%s", got, want, out)
	}
	if lc.ImageSource == "" {
		t.Errorf("the pin was recorded with no image_source\n%s", out)
	}
}

// TestFailedFirstApplyKeepsTheOldPinRecorded: a first apply that fails deployed
// nothing, so the config keeps the release behind's pin.
func TestFailedFirstApplyKeepsTheOldPinRecorded(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.script["apply"] = map[string]any{"exit": 1, "stderr": "Error: the apply did not land\n"}
	r.save(t)

	out, err := convergeUpdateErr(t, r)
	if err == nil {
		t.Fatalf("the update went through with the first apply failing:\n%s", out)
	}
	lc, lerr := localcfg.Load(installationConfigPath())
	if lerr != nil {
		t.Fatal(lerr)
	}
	if got, want := lc.BaseImages["base"], pinnedRef("base", convergePrev); got != want {
		t.Errorf("the config records base %q, want the release behind's %q\n%s", got, want, out)
	}
}

// TestImagesNoAfterFirstApplySaysThePinStands: a refusal at the images stage
// after the first apply names what stands, not "nothing was pinned".
func TestImagesNoAfterFirstApplySaysThePinStands(t *testing.T) {
	for _, tc := range []struct {
		pinned bool
		want   string
	}{{true, "the base pin stands"}, {false, "nothing was pinned"}} {
		s := &imagesStage{e: &initEngine{basePinRecorded: tc.pinned}}
		if got := s.undone(); !strings.Contains(got, tc.want) {
			t.Errorf("basePinRecorded %v: %q, want it to say %q", tc.pinned, got, tc.want)
		}
	}
}

func pinnedCopy(gen, pin string) *localcfg.Config {
	return &localcfg.Config{ProjectConfigGeneration: gen, BaseImages: map[string]string{"base": pin}}
}

// TestFirstApplyPinKeepsTheNewerGeneration: a publish inside install wrote a
// newer generation to the engine's config, which the pinned copy predates.
func TestFirstApplyPinKeepsTheNewerGeneration(t *testing.T) {
	e := &initEngine{lc: pinnedCopy("10", "old")}
	e.adoptFirstApplyPin(pinnedCopy("9", "new"), "new")
	if e.lc.ProjectConfigGeneration != "10" {
		t.Errorf("generation %q, want 10: the older one was put back", e.lc.ProjectConfigGeneration)
	}
	if e.lc.BaseImages["base"] != "new" || !e.basePinRecorded {
		t.Errorf("the engine's config lacks the written pin: %v, recorded %v", e.lc.BaseImages, e.basePinRecorded)
	}
}

// TestFirstApplyPinNotRecordedWhenTheWriteReplacedIt: a config that moved under
// the write keeps its old pin, so the stage may not say the pin stands.
func TestFirstApplyPinNotRecordedWhenTheWriteReplacedIt(t *testing.T) {
	e := &initEngine{lc: pinnedCopy("", "old")}
	e.adoptFirstApplyPin(pinnedCopy("", "old"), "new")
	if e.basePinRecorded {
		t.Error("basePinRecorded is set though the written config holds the old pin")
	}
}

// TestUpdateSummaryNamesTheBaseTheFirstApplyMoved: the first apply records the
// pin, so the images stage has nothing to replace and still names the move.
func TestUpdateSummaryNamesTheBaseTheFirstApplyMoved(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.script["show -json"] = r.script["show"]
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRefAt(convergeRelease))...)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
	r.save(t)

	out, err := convergeUpdateErr(t, r)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_, summary, ok := strings.Cut(out, " SUMMARY ")
	if !ok || !strings.Contains(summary, "base 1.2.2 → 1.2.3") {
		t.Errorf("the summary does not name the base move:\n%s", out)
	}
}

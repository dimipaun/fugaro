package cli

//fugaro:labels update

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
)

// TestVersionChangePlansInstallationOnce: a release upgrade that re-pins the
// base image, so the catalog check job moves, and moves the credentials
// service's image plans the installation root once before the policy node and
// once for the credentials image after it (D4443, amending D3477): the base
// pin and the services' URLs are in the first plan.
func TestVersionChangePlansInstallationOnce(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if plans := len(tfRan(t, r.initRig, "installation", "plan")); plans != 2 {
		t.Errorf("a version change planned the installation root %d times; want 2: once, and once for the credentials image\n%s", plans, out)
	}
	if n := strings.Count(out, "moved since this run planned it"); n != 1 {
		t.Errorf("%d stages moved an input of the installation root after its first plan; want 1, the credentials image\n%s", n, out)
	}
}

// pinEngine is the converge rig's engine with its images stage, the way the
// installation stage meets it before its first plan.
func pinEngine(t *testing.T, r *convergeRig, o *initOptions) *initEngine {
	t.Helper()
	e := rigEngine(t, r.initRig, o)
	e.images = newImagesStage(e)
	return e
}

// TestBasePinFailureKeepsTheFirstApplyOnTheOldPin: a base pin whose signature
// or read-back fails never reaches the first apply. The installation root's
// tfvars keep the release behind's pin, and the images stage reports the
// failure as it always did.
func TestBasePinFailureKeepsTheFirstApplyOnTheOldPin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		breakIt func(r *convergeRig)
	}{
		{"the signature does not verify", func(r *convergeRig) { r.resolveErr = errors.New("no matching signatures") }},
		{"the remote repository does not serve it", func(r *convergeRig) { delete(r.src.tags, "dimipaun/fugaro-base:1.2.3-pinned") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newConvergeRig(t, v7Node())
			publishCredentialsImage(t, r.imagesRig, convergeRelease)
			r.script["plan@installation"] = map[string]any{"exit": 2}
			r.save(t)
			tc.breakIt(r)
			currentRelease(t)
			fakeTerminal(t)
			isolateGateCredentials(t)

			out, errOut, err := executeStdin(t, "aurora\n", "update")
			if err == nil {
				t.Fatalf("the update went through with a base pin that did not verify:\n%s", out)
			}
			vars, rerr := os.ReadFile(filepath.Join(r.initRig.root(), infra.VarsFile))
			if rerr != nil {
				t.Fatal(rerr)
			}
			old := pinnedRef("base", convergePrev)
			if !strings.Contains(string(vars), old) {
				t.Errorf("the installation root's tfvars lost the release behind's base pin %s after a pin that did not verify:\n%s", old, vars)
			}
			if r.basePin != "" && strings.Contains(string(vars), r.basePin) {
				t.Errorf("an unverified base pin reached the installation root's tfvars:\n%s", vars)
			}
			if !strings.Contains(out+errOut, "images") {
				t.Errorf("the run did not report the images stage's failure:\n%s\n%s", out, errOut)
			}
		})
	}
}

// TestPinBaseFirstKeepsItsGuards: the pin before the first plan is made only
// where the images stage itself would make it unasked, and the stage's own
// read still checks --expect-digest against the pin it reuses.
func TestPinBaseFirstKeepsItsGuards(t *testing.T) {
	mismatch := []string{"base=sha256:" + strings.Repeat("0", 64)}
	t.Run("an expected digest", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		e := pinEngine(t, r, &initOptions{yes: true, expectDigests: mismatch})
		if _, ok := e.pinBaseFirst(t.Context()); ok {
			t.Error("the pin was made before the first plan with --expect-digest given: the images stage checks it")
		}
	})
	t.Run("plan only", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		e := pinEngine(t, r, &initOptions{yes: true, planOnly: true})
		if _, ok := e.pinBaseFirst(t.Context()); ok {
			t.Error("a --plan-only run pinned the base image before its plan")
		}
	})
	t.Run("an agent session", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		t.Setenv(agentMarkers[0], "1")
		e := pinEngine(t, r, &initOptions{yes: true})
		if _, ok := e.pinBaseFirst(t.Context()); ok {
			t.Error("an agent session pinned the base image before the first plan")
		}
	})
	t.Run("the cached read still checks the expected digest", func(t *testing.T) {
		r := newConvergeRig(t, v7Node())
		e := pinEngine(t, r, &initOptions{yes: true})
		if _, ok := e.pinBaseFirst(t.Context()); !ok {
			t.Fatal("the rig's base pin was not made before the first plan")
		}
		e.r.o.expectDigests = mismatch
		m, items, err := e.images.prepare(t.Context())
		if err != nil || m == nil {
			t.Fatalf("the images stage has nothing to read: %v", err)
		}
		if _, err := e.images.read(t.Context(), m, items); err == nil || !strings.Contains(err.Error(), "--expect-digest") {
			t.Errorf("the images stage reused the pin with a mismatching --expect-digest: %v", err)
		}
	})
}

// TestFillAudienceFirstKeepsItsGuards: the services' URLs are written before
// the first plan only where a later fill would also write them, and a skip
// leaves the tfvars as they were.
func TestFillAudienceFirstKeepsItsGuards(t *testing.T) {
	setup := func(t *testing.T, o *initOptions) (*initEngine, string) {
		t.Helper()
		r := newConvergeRig(t, v7Node())
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
			"intake": intakeServiceOutput(),
		})}
		r.save(t)
		e := pinEngine(t, r, o)
		e.wd = &infra.Workdir{Dir: r.initRig.workdir(), Root: r.initRig.root()}
		if err := os.MkdirAll(e.wd.Root, 0o755); err != nil {
			t.Fatal(err)
		}
		_, tfr, err := e.r.terraformAt("terraform", e.wd)
		if err != nil {
			t.Fatal(err)
		}
		e.t = tfr
		vars, err := infra.SetIntake([]byte("{}"), infra.Intake("img"))
		if err != nil {
			t.Fatal(err)
		}
		if err := e.wd.WriteVars(vars); err != nil {
			t.Fatal(err)
		}
		return e, string(vars)
	}
	skipped := func(t *testing.T, e *initEngine, before string) {
		t.Helper()
		e.fillAudienceFirst(t.Context())
		after, err := e.wd.Vars()
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != before || e.audienceFirst {
			t.Errorf("the services' URLs were written before the first plan\n%s", after)
		}
	}
	t.Run("an agent session", func(t *testing.T) {
		e, before := setup(t, &initOptions{yes: true})
		t.Setenv(agentMarkers[0], "1")
		skipped(t, e, before)
	})
	t.Run("plan only", func(t *testing.T) {
		e, before := setup(t, &initOptions{yes: true, planOnly: true})
		skipped(t, e, before)
	})
	t.Run("a declined Firebase step", func(t *testing.T) {
		e, before := setup(t, &initOptions{yes: true})
		e.r.declined = "declined"
		skipped(t, e, before)
	})
	t.Run("positive control", func(t *testing.T) {
		e, _ := setup(t, &initOptions{yes: true})
		e.fillAudienceFirst(t.Context())
		vars, err := e.wd.Vars()
		if err != nil {
			t.Fatal(err)
		}
		if url, _ := infra.IntakeURLOf(vars); url != intakeServiceURL || !e.audienceFirst {
			t.Errorf("the intake's URL was not written before the first plan: %q, audienceFirst %v", url, e.audienceFirst)
		}
	})
}

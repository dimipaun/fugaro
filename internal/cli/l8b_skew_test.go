package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/task"
)

// l8b_skew_test.go is XB4's half of lift L8: release B's launch gate
// (l8bLaunchSkew, judged by checkL8Image and checkCloneL8Image), one case per
// trigger XB1's refusal names, and the boundary every *Since gate is judged at.

// l8bRigorBlock is XB1's second trigger, and no lifted key: a rigor: block that
// sets nothing of its own. Release A keeps it opting the repository in (R2),
// which is what a job image older than release B still does.
const l8bRigorBlock = "rigor: {}\n"

// l8bRigorLaunch is the repository of that trigger: its default branch writes
// an empty rigor: block, its file writes no lifted key, and the models the
// launch needs are its own agent block's.
func l8bRigorLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	t.Helper()
	f := newCloudFixture(t)
	l8Checkout(t, f, map[string]string{"fugaro.yaml": l8Head + "agent: { auth: api-key }\n" + l8bRigorBlock + l8Workflow})
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", l8Base(rel))
	_, _, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	return f, err
}

// l8bPlainLaunch is a repository neither of release B's triggers names: its
// default branch writes no lifted key and no rigor: block at all, so the launch
// is the control — an image of any age this gate judges is admitted by it, and
// the release-A triggers are absent too (no .fugaro/recipes/, no ab.repos, no
// copy name), so what the launch does is what this gate alone decides.
func l8bPlainLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	t.Helper()
	f := newCloudFixture(t)
	l8Checkout(t, f, map[string]string{"fugaro.yaml": l8Head + "agent: { auth: api-key }\n" + l8Workflow})
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", l8Base(rel))
	_, _, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	return f, err
}

// l8bCloneLaunch is the lifted-key trigger on the gate's other branch: a
// checkout: clone workflow's job is built per launch and so has no build record
// to judge, which is what checkCloneL8Image is for — its judge is the
// installation's own base image (base_images.base) and its fix is the base
// image's (`fugaro update --base base`).
func l8bCloneLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	t.Helper()
	f := newCloudFixture(t)
	l8Checkout(t, f, map[string]string{
		"fugaro.yaml": l8Head + "agent: { auth: api-key, models: { background: claude-haiku-4-5 } }\n" + l8Workflow,
	})
	env := fileEnv(t, f)
	lc := *env.lc
	lc.BaseImages = map[string]string{config.BaseKind: l8Base(rel)}
	env.lc = &lc
	spec := &task.Spec{Version: 1, RunID: "20261124-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: "svc", Task: "x"}
	return f, checkCloneL8Image(context.Background(), env, spec, &bytes.Buffer{})
}

// TestReleaseBGate is release B's launch gate (XB4, D3298, XB1, XB3): a launch
// whose default branch writes a lifted key, or an empty rigor: block, is refused
// where the refusal would apply and the job image predates release B — the
// release whose runner refuses what release A drops and names — with `fugaro
// update` as the fix, and the boundary is the constant's own: the release below
// it (0.31.0) and release A's own image (0.30.0, which is the red row: the
// release-A gate admits it, so nothing else refuses it) are refused, while
// liftRefusalSince and the release above it are launched. A repository that
// writes neither is judged nothing by this gate whatever its image, and the
// dead grade models are not a trigger (DK2, R11).
func TestReleaseBGate(t *testing.T) {
	for _, c := range []struct {
		name string
		// launch is the trigger's own repository, launched on base image rel.
		launch l8Launch
		// want is what this trigger's refusal has to name beyond the fix and
		// the release the family's sentence carries, and nil for the control,
		// which is never refused.
		want []string
		// refusal is the launch's own refusal of the trigger (XB2, XB3, D3237)
		// that an image this gate admits meets instead: the key or the block is
		// the project's, whatever the job image knows.
		refusal string
	}{
		{
			name:   "lifted-key",
			launch: l8LiftedKeyLaunch,
			want: []string{
				"fugaro.yaml's agent.models.background on the default branch of acme/other",
				"whose runner knows " + liftRefusalKnows,
			},
			refusal: "agent.models.background is the project's choice (D3237)",
		},
		{
			name:   "empty-rigor-block",
			launch: l8bRigorLaunch,
			want: []string{
				"fugaro.yaml's empty rigor: block on the default branch of acme/other",
				"whose runner knows " + emptyRigorKnows,
			},
			refusal: "rigor.default is the project's (D3237)",
		},
		{
			name:   "nothing-this-gate-judges",
			launch: l8bPlainLaunch,
			want:   nil,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, tc := range []struct {
				name    string
				rel     string
				refused bool
			}{
				{"release-A-image", l8Since, c.want != nil},
				{"the-release-below", shiftRelease(t, liftRefusalSince, -1), c.want != nil},
				{"release-B-image", liftRefusalSince, false},
				{"the-release-above", shiftRelease(t, liftRefusalSince, 1), false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f, err := c.launch(t, tc.rel)
					if !tc.refused {
						if c.refusal != "" {
							if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), c.refusal) {
								t.Fatalf("release %s: err = %v, want the launch's own refusal %q", tc.rel, err, c.refusal)
							}
							return
						}
						if err != nil {
							t.Fatalf("release %s: err = %v, want launched", tc.rel, err)
						}
						return
					}
					if ExitCode(err) != ExitUserError {
						t.Fatalf("release %s: err = %v, want the launch refused", tc.rel, err)
					}
					for _, want := range append(c.want,
						"(fugaro "+liftRefusalSince+" or later)",
						imageGateRemedy,
						causeMarkerJobImage,
					) {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("%v lacks %q", err, want)
						}
					}
					if n := len(f.run.Executions()); n != 0 {
						t.Errorf("%d executions, want none", n)
					}
				})
			}
		})
	}
}

// TestReleaseBGateRefusesACloneLaunch is the same gate on the other branch of
// freshLaunchGates: a checkout: clone workflow's job carries no build record, so
// checkCloneL8Image judges the installation's base image and refuses it with the
// fix that moves it — `fugaro update --base base`, not the checkout's own
// `fugaro update`. Both releases are one judge per branch, so this pins the
// branch and not the triggers again.
func TestReleaseBGateRefusesACloneLaunch(t *testing.T) {
	for _, tc := range []struct {
		rel     string
		refused bool
	}{
		{l8Since, true},
		{liftRefusalSince, false},
	} {
		t.Run(tc.rel, func(t *testing.T) {
			_, err := l8bCloneLaunch(t, tc.rel)
			if !tc.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", tc.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.models.background on the default branch of acme/other",
				"(fugaro " + liftRefusalSince + " or later)",
				"the checkout: clone job image of acme/other workflow svc",
				"fugaro update --base base",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
		})
	}
}

// TestLiftRefusalSinceHasAReleaseBullet: liftRefusalSince names 0.32.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does, and the one this constant's own comment claims.
func TestLiftRefusalSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `liftRefusalSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no liftRefusalSince bullet: the checklist is where a release verifies the constant")
	}
	for _, want := range []string{
		"currently `\"" + liftRefusalSince + "\"`",
		"checkL8Image", "checkCloneL8Image", "default branch", "empty `rigor:` block",
		"not tagged yet",
	} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's liftRefusalSince bullet does not say %q", want)
		}
	}
	// Release B follows the whole of release A (D3298, R18): its gate is judged
	// only on a launch the release-A gate admitted, so a number that moved below
	// l8Since would refuse nothing release A does not, and one that moved down
	// to it would admit the images this gate exists for.
	if !imagePredates(l8Since, liftRefusalSince) {
		t.Errorf("liftRefusalSince = %q is not above l8Since = %q: release B is the release after release A", liftRefusalSince, l8Since)
	}
}

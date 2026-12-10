package cli

//fugaro:labels security

import (
	"strings"
	"testing"
)

// TestRunSecurityFlagRaisesTheLevel: --security writes the task's own request
// (task.Spec.Security), which is what the runner forces review level 3 from
// (SC10, D1517). The field is the whole of the flag's effect on the launch: the
// run's own resolution is what turns it into the level, and the second half
// here is that a launch which passes nothing carries nothing — a task
// byte-identical to what the previous release wrote, which is what keeps the
// flag from gating (and changing) every other launch.

// TestRunWithoutSecurityWritesNoField: a launch that asks for nothing carries
// no field at all, so its task is byte-identical to what the release before
// this one wrote and no job image is judged for a request nobody made.
func TestRunWithoutSecurityWritesNoField(t *testing.T) {
	f := newCloudFixture(t)
	configSkewCheckout(t, f, configSkewHead+configSkewWorkflow)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releaseIdentity)
	const id = "20261112-120000-abcd"
	if _, _, err := execute(t, "run", "--run-id", id, "A task"); err != nil {
		t.Fatal(err)
	}
	data, err := otherSpec(t, f, id).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "security") {
		t.Fatalf("a launch with no --security wrote the key anyway: %s", data)
	}
}

// TestRunRefusesTheSecurityRequestOnAnOlderBaseImage is
// securityRequestSince's launch gate for a workflow whose job image is a
// derived one: the request is a new task field, and a runner older than the
// release that reads it refuses the whole spec at bootstrap (task.Parse decodes
// with DisallowUnknownFields) — bytes in the bucket under a run that never
// starts. The judge is the workflow's build record, as it is for every other
// per-workflow image gate (checkImageSince), and the boundary is the constant's
// own: one release below is refused, the constant and one above pass.

// TestRunDoesNotGateASecurityRequestItWasNotGiven: the check is the field's and
// not the release the CLI happens to be — a launch on an old image that passes
// no --security carries no field for a runner to refuse, so it must launch. The
// image here is one release below the constant, so a gate that fired on
// anything but the field would refuse this launch.

// TestSecurityRequestSinceHasAReleaseBullet: securityRequestSince names 0.23.0,
// which is not tagged, so docs/release.md's Before-you-tag list is what holds
// the constant to the release actually cut — the job every other *Since
// constant's bullet does (TestEscalationSinceHasAReleaseBullet). A release that
// landed the field elsewhere would otherwise keep refusing images that can run
// the request, or accept images that cannot.

// TestRunRefusesTheLayersSecurityRequestOnAnOlderBaseImage is
// securityRequestSince's gate for the request's other home, the project layer's
// security.always_level_3 (D1503): a 0.22.0 job image decodes the key —
// securitySince's own gates admit it — and forces nothing, so a launch the
// switch governs would run every change of the project a level short in
// silence. The gate is judged on the configuration the run will read
// (launchLevelsConfig), which is where the layer is resolved, and the subject
// is the switch's rather than the task field's: a refusal that blamed the task
// would send an operator looking for a flag nobody passed. The boundary is the
// constant's own, as it is for every other image gate here.

// TestRunToleratesAReviewRecipeUnderTheSecurityRequest: a mode: review recipe
// is the one run the request cannot be honoured by — it allows exactly one
// review step and nothing else (recipe.Parse), so level 3 has no step to run in
// — and both the launcher and the run drop the force for it rather than refuse
// the launch (launchReviewLevelsAsk, the runner's securityForcedLevels).
//
// The tolerance is the point and not a courtesy: `fugaro review` resolves
// review-only (reviewOnlyRecipe), so a project whose layer sets
// always_level_3 would otherwise refuse every review of every repository of it
// — the project owner's own included, with no flag that lifts it — and a
// launcher that refused while the run dropped the same force would make the
// runner's warning dead code for the only case it names. The launch goes
// through, the warning names the request and the reason, and the levels resolve
// as they would have without it.
//
// Both homes of the request are here: the task's field, which this launch
// carries because it passed --security, and the project layer's switch.

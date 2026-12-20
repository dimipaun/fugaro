package cli

//fugaro:labels update

import (
	"strings"
	"testing"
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

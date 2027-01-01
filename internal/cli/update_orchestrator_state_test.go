package cli

//fugaro:labels update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// The state's version is raised once no deployed service refuses it, and by
// nothing else.
func TestUpdateRaisesTheOrchestratorState(t *testing.T) {
	for name, tc := range map[string]struct {
		image    string // the recorded credentials service's, "" for none
		build    string
		stored   any
		planOnly bool
		want     int
		warns    string
	}{
		"deployed":            {image: credentialsImageAt("0.2.0"), want: orchestrator.SchemaVersion},
		"no service":          {want: orchestrator.SchemaVersion},
		"from an older one":   {image: credentialsImageAt("0.2.0"), stored: 9, want: orchestrator.SchemaVersion},
		"a newer release's":   {image: credentialsImageAt("0.2.0"), stored: 99, want: 99},
		"a service behind":    {image: credentialsImageAt("0.1.0"), warns: "the credentials service is not at this release yet"},
		"a development build": {image: credentialsImageAt("0.2.0"), build: "dev", warns: credentialsDevBuildHeld},
		"plan only":           {image: credentialsImageAt("0.2.0"), planOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := stampRig(t)
			if tc.stored != nil {
				db.Set(orchestrator.RaisedPath, tc.stored)
			}
			e := stampEngine(t, r, &initOptions{yes: true, planOnly: tc.planOnly})
			if tc.image != "" {
				seedInstallationTfvars(t, e, tc.image)
				stampWorkdir(t, e)
			}
			if tc.build != "" {
				was := Version
				Version = tc.build
				t.Cleanup(func() { Version = was })
			}
			e.raiseOrchestratorState(t.Context())
			var got int
			if _, err := rigBudgetClient(t, e).Get(t.Context(), orchestrator.RaisedPath, &got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("the version allowed is %d, want %d", got, tc.want)
			}
			warned := strings.Join(e.r.res.Warnings, "\n")
			if (warned == "") != (tc.warns == "") || !strings.Contains(warned, tc.warns) {
				t.Errorf("warnings = %q, want %q", warned, tc.warns)
			}
		})
	}
}

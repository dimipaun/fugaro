package cli

//fugaro:labels update

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// The state's version is raised once no deployed service refuses it, and by
// nothing else.
func TestUpdateRaisesTheOrchestratorState(t *testing.T) {
	now := credentialsImageAt("0.2.0")
	behind := func(block string, v any) func(map[string]any) {
		return func(doc map[string]any) { doc[block] = v }
	}
	for name, tc := range map[string]struct {
		image    string // the recorded credentials service's, "" for none
		edit     func(map[string]any)
		build    string
		stored   any
		planOnly bool
		recorded bool // the local config names a credentials service
		unproven bool // no root of this run was applied
		want     int
		warns    string
	}{
		"deployed":               {image: now, want: orchestrator.SchemaVersion},
		"no service":             {want: orchestrator.SchemaVersion},
		"from an older one":      {image: now, stored: 9, want: orchestrator.SchemaVersion},
		"a newer release's":      {image: now, stored: 99, want: 99},
		"a service behind":       {image: credentialsImageAt("0.1.0"), warns: "the credentials service is not at this release yet"},
		"an intake behind":       {image: now, edit: behind("intake", map[string]any{"account_id": "a", "service": "s", "image": credentialsImageAt("0.1.0")}), warns: "the secrets intake is not at"},
		"a voice service behind": {image: now, edit: behind("voice_service", map[string]any{"account_id": "a", "service": "s", "image": credentialsImageAt("0.1.0")}), warns: "the voice service is not at"},
		"an orchestrator behind": {image: now, edit: behind("orchestrator", map[string]any{"account_id": "a", "service": "s", "image": credentialsImageAt("0.1.0")}), warns: "the resident orchestrator is not at"},
		"a front door":           {image: now, edit: behind("mcp_server", map[string]any{"image": infra.HistoryImage("r")}), warns: "the coordinator's front door runs an image that names no release"},
		"no record of a service": {recorded: true, warns: "no record of the credentials service's image"},
		"nothing applied":        {image: now, unproven: true, warns: "did not apply the installation's services"},
		"a development build":    {image: now, build: "dev", warns: credentialsDevBuildHeld},
		"plan only":              {image: now, planOnly: true},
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
			if tc.edit != nil {
				doc := map[string]any{"credentials_service": map[string]any{"image": tc.image}}
				tc.edit(doc)
				b, err := json.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.wd.WriteVars(b); err != nil {
					t.Fatal(err)
				}
			}
			if tc.recorded {
				e.lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
			}
			e.r.servicesApplied = !tc.unproven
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

// The move writes this release's image to the tfvars before its apply, so a
// recorded image alone must raise nothing: the service of the release behind
// would refuse every state. The update that deploys it raises.
func TestUpdateHoldsTheStateWhenTheServiceWasNotDeployed(t *testing.T) {
	admitted := map[string]any{"stdout": planJSON(t, change("module.installation.google_service_account.scheduler", "create"))}
	refused := map[string]any{"stdout": planJSON(t, iamBindingCreate())}
	applied := map[string]any{"exit": 0}
	unavailable := map[string]any{"exit": 1, "stderr": "Error: googleapi: Error 503: the service is unavailable\n"}
	type run struct {
		show, apply any
		held        string // why the version is not raised, "" when it is
	}
	for name, runs := range map[string][]run{
		"its plan was refused": {
			{[]any{admitted, admitted, admitted, refused}, applied, `"Updating the credentials service" did not finish`},
			{admitted, applied, ""},
		},
		"its apply failed, and then the installation's plan was refused": {
			{admitted, []any{applied, unavailable}, "-"}, // a failed run reaches no tail step
			{refused, applied, `"Applying infrastructure changes" did not finish`},
			{admitted, applied, ""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newConvergeRig(t, staleNode(t))
			publishCredentialsImage(t, r.imagesRig, convergeRelease)
			seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
			r.script["show -json"] = r.script["show"]
			r.script["plan@installation"] = map[string]any{"exit": 2}
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
				"credentials_service": credentialsServiceOutput(), "intake": intakeServiceOutput(),
			})}
			currentRelease(t)
			fakeTerminal(t)
			for i, run := range runs {
				r.script["show@installation"], r.script["apply@installation"] = run.show, run.apply
				r.save(t)
				out, errOut, err := executeStdin(t, "", "update")
				s := out + errOut
				if err != nil {
					s += ErrorText(err)
				}
				if got := credentialsServiceEntry(t, r.imagesRig)["image"]; got != r.credentialsRef() {
					t.Fatalf("run %d: the recorded image is %v, want this release's:\n%s", i+1, got, s)
				}
				want := "<nil>"
				if run.held == "" {
					want = fmt.Sprint(orchestrator.SchemaVersion)
				}
				if got := fmt.Sprint(r.db.Value(orchestrator.RaisedPath)); got != want {
					t.Fatalf("run %d: the version allowed is %s, want %s:\n%s", i+1, got, want, s)
				}
				if run.held != "-" && !strings.Contains(s, run.held) {
					t.Errorf("run %d: the hold does not say %s:\n%s", i+1, run.held, s)
				}
			}
		})
	}
}

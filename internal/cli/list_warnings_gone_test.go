package cli

//fugaro:labels doctor

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const openProviderYAML = "providers:\n  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n" +
	"    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n"

// TestDoctorHasNoListChecks: no account or provider list is left to warn of
// (D4200, D4202), so a config that used to draw all three reads clean.
func TestDoctorHasNoListChecks(t *testing.T) {
	r := newDoctorRig(t)
	addLocalLines(t, r, openProviderYAML+
		"repos:\n  acme/aurora: { provider: github }\n  acme/other: { provider: github }\n"+
		"claude_accounts:\n  belong:\n    allow_data_to: [acme/nowhere]\n"+
		"credentials:\n  - name: team\n    type: claude-oauth\n"+
		"pools:\n  - name: cascade\n    strategy: failover\n    members: [team]\n")
	out, _, err := execute(t, "doctor", "--json", "--dir", t.TempDir())
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var o doctorOutput
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	for _, c := range o.Checks {
		switch c.ID {
		case "provider-open-to-every-repository", "account-reach", "pool-member-unadmitted":
			t.Errorf("doctor still carries %s: %+v", c.ID, c)
		}
	}
	for _, id := range []string{"provider-open-to-every-repository", "account-reach", "pool-member-unadmitted"} {
		if strings.Contains(out, id) {
			t.Errorf("doctor's output still names %s", id)
		}
	}
}

// TestUpdatePrintsNoOpenProviderNote: update names no provider as open to
// every repository: every provider is.
func TestUpdatePrintsNoOpenProviderNote(t *testing.T) {
	r := newInitRig(t)
	r.appendConfig(t, openProviderYAML)
	r.save(t)
	_, errOut, err := executeStdin(t, "", "setup", "--print-vars", "--no-log-isolation")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(errOut, "note: provider openrouter") {
		t.Errorf("update names an open provider:\n%s", errOut)
	}
}

// TestReposStatusAllowDataToIsInfo: the row keeps its id and always says that
// every account and provider serves the repository (D4211).
func TestReposStatusAllowDataToIsInfo(t *testing.T) {
	lc := &localcfg.Config{
		ClaudeAccounts: map[string]config.ClaudeAccount{"belong": {AllowDataTo: []string{"acme/nowhere"}}},
		Providers:      map[string]config.ModelProvider{},
	}
	row := reposViewRepo{Canonical: "github/acme/app"}
	row.Local.Key = "acme/app"
	c := reposStatusRowAllowDataToOf(lc, row)
	if c.ID != "allow-data-to" || !c.OK || c.Severity != "info" || c.Fix != "" {
		t.Fatalf("row = %+v", c)
	}
	if want := "every Claude account and provider serves acme/app"; c.Problem != want {
		t.Errorf("problem = %q, want %q", c.Problem, want)
	}
}

// TestModelsLsRouteIsOpen: a route always reads open to every repository,
// whatever list the file still carries (D4211).
func TestModelsLsRouteIsOpen(t *testing.T) {
	p := config.ModelProvider{Kind: "anthropic-compat", BaseURL: "https://openrouter.ai/api", Models: []string{"deepseek/*"}, AllowDataTo: []string{"acme/app"}}
	lc := &localcfg.Config{Providers: map[string]config.ModelProvider{"openrouter": p}}
	var got *modelsRoute
	for _, row := range modelsRouteRows(lc) {
		if row.Name == "openrouter" {
			got = &row
		}
	}
	if got == nil || !got.OpenToAll || len(got.AllowDataTo) != 1 || got.AllowDataTo[0] != "*" {
		t.Fatalf("route = %+v", got)
	}
}

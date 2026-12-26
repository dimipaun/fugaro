package cli

//fugaro:labels craft,run,project

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestCraftModelListEndToEnd follows a list from the command that writes it
// to the record of the run that chose from it: `engines set`, the publish, a
// launch, and the shipped run reading the node that publish wrote.
func TestCraftModelListEndToEnd(t *testing.T) {
	const first, cheapest, senior = "deepseek/deepseek-v4.1-flash", "mistralai/mistral-5-flash", "deepseek/deepseek-v4-pro"
	noAgentSession(t)
	prices := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		price, ok := map[string]string{first: "0.000002", cheapest: "0.000001"}[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/endpoints")]
		if !ok {
			t.Errorf("unexpected request for %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"data":{"endpoints":[{"tag":"one","pricing":{"prompt":%q,"completion":%q}}]}}`, price, price)
	}))
	t.Cleanup(prices.Close)

	f := newCloudFixture(t)
	f.budget.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.rewriteConfig(t, "budget: { ", "budget: { mode: enforce, per_run_usd: 5, firebase_project: proj-1234, ")
	f.appendConfig(t, "providers:\n  openrouter: { kind: anthropic-compat, base_url: "+prices.URL+", auth: bearer, secret: openrouter-key, models: ["+first+", "+cheapest+", "+senior+"], require_zdr: false }\n"+
		"model_routing:\n  - {match: deepseek/*, chain: [{kind: provider, provider: openrouter}]}\n  - {match: mistralai/*, chain: [{kind: provider, provider: openrouter}]}\n")
	if out, _, err := execute(t, "engines", "set", "thrifty", "--craft", "coder="+first+","+cheapest, "--craft", "senior-review="+senior); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	node, err := json.Marshal(f.budget.DB.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	const id = "20261226-120000-abcd"
	if out, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "--engine", "thrifty", "Add a feature"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	launched := readSpec(t, f, id)

	e := sharedJobE2EUp(t, gitprov.KindGitHub, sharedJobE2EGithubRepo, string(node))
	e.host(t)
	e.db.Set(budget.PathMode, budget.ModeEnforce)
	e.env = append(e.runEnv(t), config.ProviderKeyEnvPrefix+"OPENROUTER_KEY=fixture-key-value-0001")
	spec, err := e.store.ReadTask(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	spec.Engine = launched.Engine
	if err := e.store.WriteTask(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatalf("the run errored: %v\n%s", err, e.logs.String())
	}
	rec, err := e.store.ReadRecord(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := rec.ModelChoices[config.CraftCoder]
	if !ok || got.Model != cheapest || got.Reason != runstore.ChoiceCheapest || len(got.Candidates) != 2 {
		t.Fatalf("model_choices = %+v, want the coder on %s\n%s", rec.ModelChoices, cheapest, e.logs.String())
	}
	for _, c := range got.Candidates {
		if c.USD == nil {
			t.Errorf("candidate %s has no estimate", c.Model)
		}
	}
	if e.agentCall[0].Model != cheapest {
		t.Errorf("implement ran %q, want %s", e.agentCall[0].Model, cheapest)
	}
}

package runner_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// policyRun is newBK with the project's policy published on its database: the
// rules marker, which the owner's rules deploy writes, and
// config/policy/shared. mode and capUSD are the job environment's own budget,
// which a published policy replaces (internal/runner's resolvePolicy).
func policyRun(t *testing.T, cfg, mode, capUSD, policy string, script ...anthropicfake.Reply) *bk {
	t.Helper()
	b := newBK(t, cfg, mode, capUSD, script...)
	b.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	if policy != "" {
		b.db.Set(projectpolicy.PathShared(), admittingTheFixture(t, policy))
	}
	return b
}

// admittingTheFixture is the node policyRun publishes, with the fixture's own
// repository admitted unless the caller's node says otherwise.
//
// A node this run reads is a node that decides whether the run may touch this
// repository at all (projectpolicy.AdmitRepo, asked by internal/runner's
// admission check), and a published node that is silent about allow_repos is
// the deny-all case: it admits no repository. A policyRun is a job run of a
// project that publishes a node — from LM18 on every such run is a switched
// one, its identity coming from the credentials service, so it is a job and
// not a local invocation — so a node that is silent about the list is a run
// that stops before its lease, which is what the tests about the list pass
// their own entries for (admission_test.go's fixtures, and the deny-all case
// is a node that names an empty list).
func admittingTheFixture(t *testing.T, policy string) json.RawMessage {
	t.Helper()
	return admittingTheFixtureOn(t, policy, "github")
}

// admittingTheFixtureOn is admittingTheFixture with the default profile
// serving provider — the provider a run of these fixtures is for, which the
// profile job's admission gates on (projectpolicy.Admits). A node that is
// silent about profiles is one that places no profile job at all under J5d-a,
// so the profile is added the same way the list is: a caller's own profiles
// block is the caller's, and one that carries none gets the fixture's.
func admittingTheFixtureOn(t *testing.T, policy, provider string) json.RawMessage {
	t.Helper()
	var node map[string]any
	if err := json.Unmarshal([]byte(policy), &node); err != nil {
		t.Fatalf("the fixture's policy node is not an object: %v", err)
	}
	if _, ok := node["allow_repos"]; !ok {
		node["allow_repos"] = []string{"github/acme/*"}
	}
	if _, ok := node["profiles"]; !ok {
		var base map[string]any
		if err := json.Unmarshal([]byte(projectPolicyServingProvider(provider, `["*"]`)), &base); err != nil {
			t.Fatalf("the fixture's profile block is not an object: %v", err)
		}
		node["profiles"] = base["profiles"]
	}
	out, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sourceOf is where the run's result.json says one effective value came from.
func sourceOf(t *testing.T, rec *runstore.Record, key string) string {
	t.Helper()
	if rec.Policy == nil {
		t.Fatalf("the run recorded no policy: %+v", rec)
	}
	return rec.Policy.Sources[key]
}

// A published policy is the run's ceiling, not the copy the job was deployed
// with: it decides the mode and the cap (D11).
func TestRunnerReadsPolicyWhenTheNodeExists(t *testing.T) {
	// The job's environment says off with no cap; the policy says enforce with
	// $0.09. Each call on sonnet costs $0.04, and the third is refused before
	// it is made: what is left of the cap does not cover it.
	b := policyRun(t, gwConfig(t, ""), "off", "",
		`{"version":9,"budget":{"mode":"enforce","per_run_usd":0.09}}`, capScript(3)...)
	var st []int
	rec, err := b.run(t, calling(&st, implement("feature"), call{sonnet, 4000}, call{sonnet, 4000}, call{sonnet, 4000}), review("ship", 0))
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(st) != 3 || st[0] != 200 || st[1] != 200 || st[2] != 403 {
		t.Fatalf("statuses = %v: the policy's $0.09 cap must refuse the third call", st)
	}
	if rec.Halt == nil || rec.Halt.Reason != runstore.HaltRunCap || !strings.Contains(rec.Halt.Detail, "0.09") {
		t.Fatalf("halt = %+v, want the policy's cap", rec.Halt)
	}
	if s := sourceOf(t, rec, "mode"); s != "policy" {
		t.Errorf("mode source = %q, want policy", s)
	}
	if s := sourceOf(t, rec, "per_run_usd"); s != "policy" {
		t.Errorf("per_run_usd source = %q, want policy", s)
	}
	// The mode is the policy's too: the session exists although the job's
	// environment says off.
	if rec.Budget == nil || rec.Budget.Mode != "enforce" || rec.Budget.Backend != "rtdb" {
		t.Fatalf("budget record = %+v, want an enforce session", rec.Budget)
	}
}

// With the rules deployed and no node, the run is exactly today's: the job
// environment's ceiling, and the record says so (P3).
func TestRunnerUsesEnvCeilingWhenTheNodeIsAbsent(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", "", capScript(3)...)
	var st []int
	rec, err := b.run(t, calling(&st, implement("feature"), call{sonnet, 4000}, call{sonnet, 4000}, call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if s := sourceOf(t, rec, "per_run_usd"); s != "ceiling" {
		t.Errorf("per_run_usd source = %q, want ceiling", s)
	}
	if s := sourceOf(t, rec, "mode"); s != "ceiling" {
		t.Errorf("mode source = %q, want ceiling", s)
	}
	if rec.Budget == nil || rec.Budget.Mode != "enforce" {
		t.Fatalf("budget record = %+v", rec.Budget)
	}
}

// The finding-1 regression test: before the policy rules are deployed no policy
// can have been published here, so a denied read of the node is not an error
// and the installation runs as it always has (a node is published only with the
// marker, and the deploy that publishes it grants the read).
func TestRunnerWithoutTheMarkerTreatsADeniedReadAsLegacy(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"enforce","per_run_usd":0.05}}`, capScript(3)...)
	// The pre-policy rules deny the node as they deny everything under
	// config/policy: the read is the same read, and only the marker tells the
	// two situations apart.
	b.db.Set(projectpolicy.PathRulesMarker(), nil)
	b.db.DenyRead(projectpolicy.PathShared())
	var st []int
	rec, err := b.run(t, calling(&st, implement("feature"), call{sonnet, 4000}, call{sonnet, 4000}, call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a denied read without the marker must take the legacy path: rec = %+v, err = %v", rec, err)
	}
	if s := sourceOf(t, rec, "per_run_usd"); s != "ceiling" {
		t.Errorf("per_run_usd source = %q, want ceiling", s)
	}
	if len(st) != 3 || st[2] != 200 {
		t.Fatalf("statuses = %v: the environment's $50 cap must apply", st)
	}
}

// Carried review item (a): the same denial with the marker deployed is genuine,
// and the run does not start. The marker is written by the deploy that grants
// the read, so a denial means the rules were changed out from under a published
// policy (an older CLI's fugaro update --firebase-project redeploys rules that
// predate the marker). Falling back to the environment ceiling here would run
// outside the policy the owner published.
func TestRunnerHaltsOnADeniedReadWhenTheMarkerExists(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"enforce","per_run_usd":0.05}}`, capScript(3)...)
	b.db.DenyRead(projectpolicy.PathShared())
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a denied read of a published policy must stop the run: rec = %+v", rec)
	}
	for _, want := range []string{projectpolicy.PathShared(), projectpolicy.PathRulesMarker(), "fugaro update", "rules stage"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if len(b.agent.calls) != 0 || rec.Outcome != runstore.OutcomeNone || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("a stage ran or an outcome was written: calls = %d, rec = %+v", len(b.agent.calls), rec)
	}
}

// The path with nothing to read (B1, AB1a): a launch that left this run no
// ticket opens no session and holds the environment ceiling. The mode used to
// be what said so, and from AB1a on every run is accounted for (D3009, R3), so
// what says it now is the launcher's own evidence about this launch: a launcher
// of this release asks the installation's credentials service for a ticket on
// every launch it makes (LM6, LM18), so a job carrying none is one it did not
// launch, and such a run has nothing to read. The three subtests below pin the
// shapes it takes.
//
// "Nothing to read" is read from two facts, and both are needed: the launch
// carries no ticket, and the job's own environment names no live mode (a
// launcher asks for what it can see, and internal/infra writes a mode into the
// job only for an installation whose runs are accounted for). The other
// absences stay refusals: a job that names a database and carries no web API
// key stops on the missing key (the third subtest), a job whose own mode is
// live stops on the absent ticket (TestRunnerRefusesALiveModeJobWithNoTicket),
// and a job the launcher
// provisioned an identity for but with no database to be accounted in stops before
// the clone (identity_claim_test.go's own two tests).
func TestALaunchThatLeftNoTicketOpensNoSession(t *testing.T) {
	t.Run("the job carries no backend", func(t *testing.T) {
		g := newGW(t, gwConfig(t, ""), "off", "")
		h := withBucket(g.harness)
		rec, err := g.run(t, implement("feature"), review("ship", 0))
		if err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		if rec.Budget != nil {
			t.Fatalf("a run with no database anywhere joined the shared budget: %+v", rec.Budget)
		}
		for key := range allObjects(t, h.Bucket) {
			if strings.HasSuffix(key, "/budget-token") {
				t.Fatalf("a run with nothing to read left a budget token object: %s", key)
			}
		}
	})
	t.Run("no ticket, no live mode", func(t *testing.T) {
		// A database, its key, a job whose mode is not one its installation
		// accounts for, and no ticket: a launch that left nothing, whether it
		// was started by hand or by a launcher that was given no identity to
		// pass on. Nothing to read, so the run holds the environment ceiling,
		// as it did before AB1a. The job names no credentials service, which
		// is the shape this arm is left for: a job that names one is a
		// switched repository's, and its model calls are the service's, so it
		// has no upstream to run on without the identity the session carried
		// (gateway.go's serviceUpstream). The file names `vertex`, which is the
		// one arm a cloud run keeps without a service address (RA10, R1): every
		// other auth's arm is a local `fugaro exec` run's alone.
		b := newBK(t, strings.Replace(gwConfig(t, ""), "  auth: api-key\n", "  auth: vertex\n", 1), "off", "")
		b.deps.VertexTokens = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "ya29.placeholder"})
		b.deps.Env = append(b.deps.Env, "ANTHROPIC_VERTEX_PROJECT_ID=aurora-fp", "CLOUD_ML_REGION=europe-west1")
		b.noTicket()
		b.unswitched()
		rec, err := b.run(t, implement("feature"), review("ship", 0))
		if err != nil || rec.Status != runstore.StatusSucceeded || rec.Budget != nil {
			t.Fatalf("rec = %+v, err = %v: a launch that left no ticket has nothing to read", rec, err)
		}
		if n := len(b.db.Credentials()); n != 0 {
			t.Fatalf("a run with nothing to read made %d database requests", n)
		}
		if b.itk.Exchanges() != 0 || b.claimCount() != 0 {
			t.Fatal("a run with nothing to read claimed an identity or exchanged a token")
		}
	})
	t.Run("the job carries no web API key", func(t *testing.T) {
		// The launcher writes the database's address and its web key
		// independently (internal/infra's job environment) and the key is
		// optional in the operator's config (internal/localcfg), so a job can
		// name a database and carry no way to exchange a token with it. The
		// key is a credential: from AB1a on its absence is never the reading
		// "there is nothing here to account for" (D3009, R3) — the run stops,
		// naming the variable the deploy is missing.
		b := newBK(t, gwConfig(t, ""), "off", "")
		b.noTicket()
		b.deps.Backend.APIKey = ""
		rec, err := b.run(t, implement("feature"), review("ship", 0))
		if err == nil || rec.Status != runstore.StatusInfraError || rec.Budget != nil {
			t.Fatalf("rec = %+v, err = %v: a job that names a database and carries no key must stop", rec, err)
		}
		if !strings.Contains(err.Error(), runner.FirebaseAPIKeyEnv+" is not set") || !strings.Contains(err.Error(), runner.RTDBURLEnv) {
			t.Errorf("the refusal does not name the variable the deploy is missing: %v", err)
		}
		if n := len(b.db.Credentials()); n != 0 {
			t.Fatalf("a run with no key made %d database requests", n)
		}
		if b.itk.Exchanges() != 0 {
			t.Fatal("a run with no key exchanged a token")
		}
		if b.claimCount() != 0 {
			t.Fatal("a run with no key claimed an identity")
		}
		if len(b.agent.calls) != 0 {
			t.Fatal("a stage ran")
		}
	})
	t.Run("the launcher's ticket outranks a missing credential", func(t *testing.T) {
		// The same job, launched with a ticket: a launcher asks for one only
		// when the project has a shared budget or a published policy, so the
		// ticket says a policy exists and this run cannot read it. The missing
		// credential is then the refusal (M2).
		b := newBK(t, gwConfig(t, ""), "off", "")
		b.deps.Backend.APIKey = ""
		rec, err := b.run(t, implement("feature"))
		if err == nil || !strings.Contains(err.Error(), runner.FirebaseAPIKeyEnv+" is not set") {
			t.Fatalf("err = %v, want the missing-key refusal", err)
		}
		if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
			t.Fatalf("the run proceeded without its Firebase API key: calls = %d, rec = %+v", len(b.agent.calls), rec)
		}
	})
}

// M2's own case, and the one sentence it now has: a job whose environment names
// a live mode and whose launch left no ticket. A launcher of this release asks
// the installation's credentials service for a ticket on every launch and has
// nothing to fall back on (LM18), so a job carrying none is not one it started —
// a direct execution of the job, or one whose override was dropped. Reading the
// absence as "no policy here" would run a job of a policy-enforcing project
// with no session, no cap and no kill switch.
//
// Mutation (run, restored): return nil from the ErrNoToken arm of budgetClient
// whatever the mode — this test fails, the run goes on with 0 halted.
func TestRunnerRefusesALiveModeJobWithNoTicket(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"enforce","per_run_usd":0.09}}`, capScript(3)...)
	b.noTicket()
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a run whose launch left no ticket must stop: rec = %+v", rec)
	}
	for _, want := range []string{identitywire.TicketEnv, "fugaro update", "launch the run again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The run may not be sent after a token object, a seal key or a grant that
	// no longer exist: the sentence names the launch and its cure.
	for _, unwanted := range []string{"tokens/", "read grant", "seal", "already taken", "--retry"} {
		if strings.Contains(err.Error(), unwanted) {
			t.Errorf("the refusal names %q, which is a mechanism this release does not have: %v", unwanted, err)
		}
	}
	assertBalancedParens(t, err.Error())
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("the run went on without an identity: calls = %d, rec = %+v", len(b.agent.calls), rec)
	}
}

// assertBalancedParens fails unless every "(" in s closes, and none closes
// what it did not open: an unbalanced parenthesis does not make a sentence
// unreadable, it makes it say something else — the rest of the sentence ends up
// inside an aside, and every word of the intended text is still there for a
// substring assertion to find.
func assertBalancedParens(t *testing.T, s string) {
	t.Helper()
	depth := 0
	for i, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				t.Errorf("a \")\" at %d closes nothing: %s", i, s)
				return
			}
		}
	}
	if depth != 0 {
		t.Errorf("%d \"(\" left open: %s", depth, s)
	}
}

// B1's regression test: the job's environment says the budget is on but carries
// no FUGARO_FIREBASE_API_KEY. That is the shipped refusal — never the mode-off
// path, and never "no policy here": the run must not proceed on the environment
// ceiling with the project's policy unenforced.
func TestRunnerWithTheModeOnAndNoCredentialHalts(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", "", capScript(3)...)
	b.deps.Backend.APIKey = ""
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), runner.FirebaseAPIKeyEnv+" is not set") {
		t.Fatalf("err = %v, want the missing-key refusal", err)
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("the run proceeded without its Firebase API key: calls = %d, rec = %+v", len(b.agent.calls), rec)
	}
}

// R2-3's regression test: with the URL, the key and a ticket all present, the
// exchange fails. The run halts the way the session's own bootstrap halts —
// it does not fall back to the environment ceiling, which on an installation
// that has published a policy would be a run outside it.
func TestRunnerHaltsWhenTheExchangeFails(t *testing.T) {
	t.Run("an outage outlasts the grace", func(t *testing.T) {
		b := policyRun(t, gwConfig(t, ""), "enforce", "50", "", capScript(3)...)
		b.itk.Refuse(500, "INTERNAL", "", "boom")
		rec, err := b.run(t, implement("feature"))
		if err != nil {
			t.Fatalf("a bootstrap halt returned %v, want nil so exec exits 0", err)
		}
		if rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
			t.Fatalf("rec = %+v, halt = %+v: the run fell back to the env ceiling after a failed exchange", rec, rec.Halt)
		}
		if len(b.agent.calls) != 0 {
			t.Fatalf("%d stages ran after a failed exchange", len(b.agent.calls))
		}
	})
	t.Run("an identity past its hour", func(t *testing.T) {
		b := policyRun(t, gwConfig(t, ""), "enforce", "50", "", capScript(3)...)
		// The record's token, minted two hours ago: a run that queued that
		// long, whose claim is answered with an identity already expired.
		b.mint(time.Now().Add(-2 * time.Hour))
		rec, err := b.run(t, implement("feature"))
		if err != nil {
			t.Fatalf("a bootstrap halt returned %v, want nil so exec exits 0", err)
		}
		if rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetTokenExpired {
			t.Fatalf("rec = %+v, halt = %+v", rec, rec.Halt)
		}
		if len(b.agent.calls) != 0 {
			t.Fatalf("%d stages ran after an expired exchange", len(b.agent.calls))
		}
	})
}

// The marker's own read can fail, and its answer is what decides whether a
// policy may exist at all: an unreachable node is an outage, retried like the
// session's own first calls until the grace runs out, and then a halt — never a
// silent legacy path.
func TestRunnerHaltsWhenTheMarkerReadFails(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9}`, capScript(3)...)
	b.db.RefusePath("policyRules", 503, "UNAVAILABLE", "", "down")
	rec, err := b.run(t, implement("feature"))
	if err != nil {
		t.Fatalf("a bootstrap halt returned %v, want nil so exec exits 0", err)
	}
	if rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltBudgetUnavailable {
		t.Fatalf("rec = %+v, halt = %+v: an unreadable marker must halt, not read as absent", rec, rec.Halt)
	}
	if len(b.agent.calls) != 0 {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// A node that exists but is not a policy is a node the run may not use: it is
// never read as "no policy here" (the ceiling would then be the environment's,
// which is wider than what the owner published, and would be entered by
// tampering with the node).
func TestPolicyReadErrorHaltsTheRun(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", "", capScript(3)...)
	b.db.Set(projectpolicy.PathShared(), "not a policy")
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), projectpolicy.PathShared()) {
		t.Fatalf("an unreadable policy must stop the run naming the node: err = %v, rec = %+v", err, rec)
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// A policy whose budget block is refused by the decoder is the same class: the
// decode is strict about documented keys precisely because a dropped key is
// enforcement that never happens. The unknown top-level keys are the ones the
// decoder tolerates, and the run logs them (projectpolicy.Decode's
// UnknownKeys; the CLI refuses them, task 1.6).
func TestPolicyParseErrorHaltsTheRun(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50",
		`{"version":9,"budget":{"mode":"enforce","per_run_usdc":5}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), projectpolicy.PathShared()) {
		t.Fatalf("a misspelt budget key must stop the run: err = %v, rec = %+v", err, rec)
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// A policy carrying a profile that mounts a Claude OAuth token is the same
// class: projectpolicy refuses the node (validProfiles — the rule publish, init
// and both readers share), because the job that profile names is one
// `fugaro update` refuses to deploy. Without that refusal the run computes the
// profile's job name with the default account where the deployer deploys the
// empty one, matches no candidate of its own and halts with cannotPlaceJob,
// which blames a stale module version instead of the profile — on every run of
// that profile.
func TestPolicyWithAClaudeOAuthTokenProfileHaltsTheRun(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50",
		`{"version":9,"profiles":{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":["claude-oauth-token"]}}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), projectpolicy.PathShared()) || !strings.Contains(err.Error(), "person-owned") {
		t.Fatalf("a profile mounting the reserved claude-oauth-token must stop the run naming the node: err = %v, rec = %+v", err, rec)
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// Carried review item (b): a top-level key this Fugaro does not know is logged
// and the run goes on — a newer CLI's key must not break an older image, and
// the last word on a misspelling is the CLI's (task 1.6).
func TestPolicyUnknownKeyIsLoggedAndRuns(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50",
		`{"version":9,"budget":{"mode":"enforce","per_run_usd":5},"allow_repo":["acme/*"]}`, capScript(1)...)
	rec, err := b.run(t, calling(new([]int), implement("feature"), call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("an unknown top-level key stopped the run: rec = %+v, err = %v", rec, err)
	}
	if logs := b.logs.String(); !strings.Contains(logs, "allow_repo") {
		t.Errorf("the unknown key was not logged:\n%s", logs)
	}
}

// P8: a policy written by a newer Fugaro is not this image's to apply, and the
// image cannot be upgraded mid-run. It stops with both versions in the message.
func TestPolicyVersionMismatchHaltsTheRun(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":99,"budget":{"mode":"enforce"}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a policy of a newer version must stop the run: rec = %+v", rec)
	}
	for _, want := range []string{"version 99", fmt.Sprintf("understands version %d", projectpolicy.Version), "fugaro update", projectpolicy.PathShared()} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// The other direction of P8: a node OLDER than this image — a hand-written
// node, or one a release before this shape wrote — is refused the same way,
// but the remedy is not the image's: refreshing the image cannot make a
// version-0 node current, so what has to change is the node. The runner
// printed the image-upgrade sentence for both directions (the review finding
// on this change), and a run is where the wording is pinned, because the
// runner cannot publish mid-run and the refusal has to say who can.
func TestPolicyOlderVersionHaltsTheRunWithThePublishRemedy(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":0,"budget":{"mode":"enforce"}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a policy of an older version must stop the run: rec = %+v", rec)
	}
	for _, want := range []string{"version 0", fmt.Sprintf("understands version %d", projectpolicy.Version), "fugaro project policy publish --delete", projectpolicy.PathShared()} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	for _, bad := range []string{"refresh the runner image", "upgrade Fugaro"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal tells the operator to %q, but the node is the older side: %v", bad, err)
		}
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// The same older direction, one version up: a node the migration chain carries
// forward is one `fugaro update` rewrites in place, so the delete advice would
// cost the node the members a publish rebuilds from the operator's own config
// rather than from the node. Version 4 is the node every installation holds
// between the binary upgrade and `fugaro update`, which is what makes it the
// older state an operator meets most — and doctor names the same move for it
// (policy-older-than-binary), from the same question (projectpolicy.Migratable).
func TestPolicyCarriedVersionHaltsTheRunWithTheUpdateRemedy(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":4,"budget":{"mode":"enforce"}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a policy of an older version must stop the run: rec = %+v", rec)
	}
	for _, want := range []string{"version 4", fmt.Sprintf("understands version %d", projectpolicy.Version), "fugaro update", "rewrites the node in place", "keeping the members it carries", projectpolicy.PathShared()} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	for _, bad := range []string{"refresh the runner image", "upgrade Fugaro", "publish --delete"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("the refusal tells the operator to %q, and a node the chain carries is migrated in place: %v", bad, err)
		}
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// R4's own direction, and the one the fixtures above used to prove by accident:
// a node that still says the word the budget mode's vocabulary dropped is not
// one a run may read as "no mode" or as the observe it used to mean. The
// release behind published one — it kept its version, because that step left no
// bump behind (D3025, AB8a) — and a run that meets it, because `fugaro update`
// has not run yet or an older CLI published it, is refused at bootstrap with
// C1's one text, which names the fix (AB2, D3009, D3022). The node is the
// operator's own to fix, so the refusal names it and offers nothing the run
// cannot do: only the update rewrites it in place (F22), and the run is not the
// update.
func TestPolicyWithTheRemovedModeHaltsTheRunWithTheOneText(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"off"}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil {
		t.Fatalf("a policy node that says the word must stop the run: rec = %+v", rec)
	}
	for _, want := range []string{projectpolicy.PathShared(), policy.ModeOffRefusal} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// Carried review item (d): a marker that is not an integer generation is a
// user's node, named as itself — never read as "no marker", which would make a
// project-centric installation a legacy one.
func TestPolicyNonIntegerMarkerHaltsTheRun(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"enforce"}}`, capScript(3)...)
	b.db.Set(projectpolicy.PathRulesMarker(), "one")
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), projectpolicy.PathRulesMarker()) || !strings.Contains(err.Error(), "one") {
		t.Fatalf("a hand-edited marker must stop the run naming the node: err = %v, rec = %+v", err, rec)
	}
	if len(b.agent.calls) != 0 || rec.Status == runstore.StatusSucceeded {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// One take, one identity: the policy read and the session share a single
// TakeObject — the custom token is read out of the bucket once and held in
// memory — so a run with a policy published finishes with the policy in effect
// and two exchanges made (one for the client the policy is read with, one in
// budget.Open). The take removes nothing: the job's grant on tokens/ is
// read-only (D16), so the object is still in the bucket when the run ends, and
// that is what the assertion below says. Consume-once does not rest on the
// object being gone — it rests on the seal's key, which the launcher delivers
// to the one execution it starts — so a leftover object stays readable for the
// lifecycle window and gives a second reader nothing. (That the take itself
// is one read of the object is a shape of the source, not of the run's state,
// and TestTheBudgetTokenIsTakenAtOneCallSite is what holds it.)
func TestTokenIsTakenOnce(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"enforce","per_run_usd":5}}`, capScript(1)...)
	rec, err := b.run(t, calling(new([]int), implement("feature"), call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v: the run with a published policy did not finish", rec, err)
	}
	if s := sourceOf(t, rec, "mode"); s != "policy" {
		t.Fatalf("mode source = %q: the policy was not read", s)
	}
	if n := b.claimCount(); n != 1 {
		t.Fatalf("the credentials service answered %d claims, want the one this run's identity is taken with", n)
	}
	if n := b.itk.Exchanges(); n != 2 {
		t.Fatalf("%d exchanges, want 2 (the policy read's and the session's)", n)
	}
}

// The policy replaces the ceiling, and a looser file below it still only
// tightens: the default branch's $1000 does not lift the policy's $0.05, and
// the record says the policy set the value and that the other was ignored.
func TestPolicyCannotLoosenTheBranchLayer(t *testing.T) {
	b := policyRun(t, gwConfig(t, "")+"budget:\n  per_run_usd: 1000\n", "enforce", "50",
		`{"version":9,"budget":{"mode":"enforce","per_run_usd":0.05}}`, capScript(3)...)
	b.deps.Project = "aurora"
	var st []int
	rec, err := b.run(t, calling(&st, implement("feature"), call{sonnet, 4000}, call{sonnet, 4000}, call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Halt == nil || rec.Halt.Reason != runstore.HaltRunCap || !strings.Contains(rec.Halt.Detail, "0.05") {
		t.Fatalf("rec = %+v, err = %v: the branch's $1000 must not lift the policy's cap", rec, err)
	}
	if s := sourceOf(t, rec, "per_run_usd"); s != "policy" {
		t.Errorf("per_run_usd source = %q, want policy", s)
	}
	if len(rec.Policy.Ignored) == 0 {
		t.Error("the ignored branch value is not recorded")
	}
}

// The policy carries the owner's price overrides, and they replace the job
// environment's copy of them whole: the run is metered by the node.
func TestPolicyPricesReplaceTheEnvOverrides(t *testing.T) {
	// The environment prices sonnet's output at $100/M; the policy at $10/M.
	// One 4,000-token reply is $0.40 or $0.04.
	b := policyRun(t, gwConfig(t, ""), "enforce", "50",
		`{"version":9,"budget":{"mode":"enforce","per_run_usd":5},"model_prices":{"`+sonnet+`":{"input_per_m":20,"output_per_m":10}}}`,
		capScript(1)...)
	b.deps.Spend = ceilingOf(t, runner.ModelPricesEnv, `{"`+sonnet+`":{"input_per_m":20,"output_per_m":100}}`)
	rec, err := b.run(t, calling(new([]int), implement("feature"), call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if !near(rec.CostUSD, 0.04) {
		t.Fatalf("cost = $%v, want $0.04: the environment's $100/M still applies", rec.CostUSD)
	}
}

// TestPolicyPricesKeepTheJobsRoutes: the end-to-end half of the same rule. A
// job whose FUGARO_MODEL_PROVIDERS claims the deepseek family, a workflow
// pinned to one of its models, and a policy node that prices only some *other*
// model (sonnet): the run must bootstrap and finish. A policy table built from
// the node's overrides alone drops every row the job's routes contributed, so
// this run is refused before it starts — "has no price: add it under
// model_prices in the project config", which points the owner at the wrong
// place, because the same job with no policy published boots fine.
func TestPolicyPricesKeepTheJobsRoutes(t *testing.T) {
	use := pricing.Usage{Input: 1000, Output: 500}
	b := policyRun(t, providerPinned(t), "enforce", "50",
		`{"version":9,"budget":{"mode":"enforce","per_run_usd":5},"model_prices":{"`+sonnet+`":{"input_per_m":1,"output_per_m":2}}}`)
	wireProviders(t, b.gw, []anthropicfake.Reply{anthropicfake.Compat{}.MessageOK(deepseek, use)}, "acme/app")
	var status int
	var body string
	rec, err := b.run(t, callDeepseek(&status, &body, implement("feature")), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v: a policy that prices another model must not drop the job's routes", rec, err)
	}
	if status != 200 {
		t.Errorf("the provider call answered %d: %s", status, body)
	}
}

// H1 (the security review of this PR): a policy that sets only part of the
// ceiling does not turn the rest of it off. A policy published for
// allow_repos alone used to replace the environment's ceiling whole — mode,
// cap, prices, token cap and allow-list — so an installation enforcing a $50
// cap with its kill switches on ran with no session, no cap and no switch at
// all. The node replaces the keys it sets, one by one, and every key it is
// silent about stays exactly as the job environment had it.
func TestPolicySetsOnlyItsOwnKeys(t *testing.T) {
	// The global kill switch is the environment ceiling's own limit, read by
	// the session the environment's mode opens: a policy that dropped the mode
	// to off would drop the switch with it.
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"allow_repos":["github/acme/*"]}`, capScript(3)...)
	b.db.Set(budget.PathKillGlobal, killSwitch(true))
	rec, err := b.run(t) // no stage may run
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltKillSwitch || rec.Halt.Scope != "global" {
		t.Fatalf("rec = %+v: the environment's kill switch must still stop the run", rec)
	}

	// The same node over the environment's own cap: the cap is the run's, so
	// the third call is refused at it. One 4,000-token reply on sonnet costs
	// about $0.04.
	b = policyRun(t, gwConfig(t, critRigor), "enforce", "0.09", `{"version":9,"allow_repos":["github/acme/*"]}`, capScript(3)...)
	var st []int
	rec, err = b.run(t, calling(&st, implement("feature"), call{sonnet, 4000}, call{sonnet, 4000}, call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Halt == nil || rec.Halt.Reason != runstore.HaltRunCap || !strings.Contains(rec.Halt.Detail, "0.09") {
		t.Fatalf("rec = %+v, err = %v: the environment's $0.09 cap must apply", rec, err)
	}
	if rec.Budget == nil || rec.Budget.Mode != "enforce" || rec.Budget.Backend != "rtdb" {
		t.Fatalf("budget record = %+v, want the environment's enforce session", rec.Budget)
	}
	// The keys the policy is silent about are the environment's, and the
	// record says so rather than naming the node.
	for _, key := range []string{"mode", "per_run_usd"} {
		if s := sourceOf(t, rec, key); s != "ceiling" {
			t.Errorf("%s source = %q, want ceiling", key, s)
		}
	}

	// The allow-list is a ceiling key like the rest (L-a of the security
	// review of PR #379: dropping the job's list whenever the node was silent
	// about it passed every test). A node that does not mention allowed_models
	// leaves the job's list in force: the coder is still off it.
	b = policyRun(t, gwConfig(t, ""), "off", "", `{"version":9,"allow_repos":["github/acme/*"]}`, capScript(3)...)
	b.deps.Spend = ceilingOf(t, runner.AllowedModelsEnv, haiku)
	rec, err = b.run(t) // no agent step may run
	if err == nil || rec.Status != runstore.StatusInfraError ||
		!strings.Contains(rec.Reason, "agent.models.coder") || !strings.Contains(rec.Reason, "allowed_models from ceiling") {
		t.Fatalf("rec = %+v, err = %v: the job's allow-list must survive a node that does not set it", rec, err)
	}

	// A node that names the list replaces the job's, in both directions: it
	// may widen it as well as narrow it, which a merge that only tightens
	// could not do (the node *is* the ceiling). Here the job allows haiku
	// alone and the node allows haiku and sonnet, so the run the job's own
	// list would have refused goes through.
	b = policyRun(t, gwConfig(t, ""), "off", "",
		`{"version":9,"budget":{"mode":"observe","allowed_models":["`+sonnet+`","`+haiku+`"]}}`, capScript(3)...)
	b.deps.Spend = ceilingOf(t, runner.AllowedModelsEnv, haiku)
	rec, err = b.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v: the node's allow-list replaces the job's", rec, err)
	}
	if s := sourceOf(t, rec, "allowed_models"); s != "policy" {
		t.Errorf("allowed_models source = %q, want policy", s)
	}
}

// The keys the policy does set are the policy's: a node that names the mode
// replaces the environment's, in the one direction Merge cannot express (the
// ceiling may be raised or lowered by the node itself, since the node is the
// ceiling). The cap the node is silent about stays the environment's.
func TestPolicyModeReplacesTheEnvMode(t *testing.T) {
	// The environment enforces with a $50 cap; the policy observes. Every
	// call is accounted and none is refused: the $50 ceiling is the job's.
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"mode":"observe"}}`, capScript(3)...)
	var st []int
	rec, err := b.run(t, calling(&st, implement("feature"), call{sonnet, 4000}, call{sonnet, 4000}, call{sonnet, 4000}), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if rec.Budget == nil || rec.Budget.Mode != "observe" {
		t.Fatalf("budget record = %+v, want the policy's observe", rec.Budget)
	}
	if s := sourceOf(t, rec, "mode"); s != "policy" {
		t.Errorf("mode source = %q, want policy", s)
	}
	if s := sourceOf(t, rec, "per_run_usd"); s != "ceiling" {
		t.Errorf("per_run_usd source = %q, want ceiling: the policy does not set it", s)
	}
	if len(st) != 3 || st[2] != 200 {
		t.Fatalf("statuses = %v: observe refuses nothing", st)
	}
}

// The node's own keys replace the environment's one at a time, and the keys it
// does not name stay the environment's: here the budget block names the mode
// and the cap, while the environment's token ceiling is what stops the run.
func TestPolicyBudgetSetsTheKeysItNames(t *testing.T) {
	// The environment caps a run at 1,000 tokens; the node caps it at $5 and
	// names the mode. The token ceiling is the environment's, so the run halts
	// on it rather than on the policy's cap.
	b := policyRun(t, gwConfig(t, ""), "off", "", `{"version":9,"budget":{"mode":"enforce","per_run_usd":5}}`, capScript(3)...)
	b.deps.Spend = ceilingOf(t, runner.MaxRunTokensEnv, "1000")
	rec, err := b.run(t, big(implement("feature"), 1200))
	tokenHalt(t, rec, err, "run used 1200 tokens of 1000")
	if s := sourceOf(t, rec, "max_run_tokens"); s != "ceiling" {
		t.Errorf("max_run_tokens source = %q, want ceiling: the policy does not set it", s)
	}
	for _, key := range []string{"mode", "per_run_usd"} {
		if s := sourceOf(t, rec, key); s != "policy" {
			t.Errorf("%s source = %q, want policy", key, s)
		}
	}
}

// A budget block that is there and names no mode is refused by the decoder: a
// node published for its caps would otherwise take the mode from the job
// environment the operator cannot see from the policy, which is the silent
// "enforcement never turned on" the strict budget decode exists to prevent
// (H1, and the review's second half).
//
// The refusal is guarded twice — validBudget's own check of an empty mode, and
// policy.ValidMode, which rejects "" as it rejects any other unknown mode — so
// the wording is asserted too (mutation check 1 of the security review of PR
// #379): it is the half that tells the operator how to publish the node, and
// the half the second guard cannot produce on its own.
func TestPolicyBudgetWithoutAModeHaltsTheRun(t *testing.T) {
	b := policyRun(t, gwConfig(t, ""), "enforce", "50", `{"version":9,"budget":{"per_run_usd":0.05}}`, capScript(3)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), projectpolicy.PathShared()) {
		t.Fatalf("a budget block with no mode must stop the run: err = %v, rec = %+v", err, rec)
	}
	for _, want := range []string{"mode", "observe or enforce", "leaves the budget block out"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if len(b.agent.calls) != 0 {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

// M1 (the security review of this PR): a policy node whose provider entry
// pastes an API key where the secret's NAME belongs is refused by the decoder,
// and the refusal must not repeat the key back — it lands in the halt message
// and in result.json, which are the two places a run's policy error is read
// from.
func TestPolicyProviderKeyIsRefusedWithoutEchoingIt(t *testing.T) {
	const key = "sk-or-v1-leakme0123456789abcdef"
	b := policyRun(t, gwConfig(t, ""), "enforce", "50",
		`{"version":9,"allow_repos":["github/acme/*"],"providers":{"openrouter":{"kind":"anthropic-compat",`+
			`"base_url":"https://openrouter.ai/api/v1","auth":"bearer","secret":"`+key+`","models":["deepseek/*"]}}}`, capScript(1)...)
	rec, err := b.run(t, implement("feature"))
	if err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatalf("a provider key pasted where its name belongs must stop the run, naming the field: rec = %+v, err = %v", rec, err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatalf("the refusal echoed the key: %v", err)
	}
	// result.json carries one of the two: a bootstrap refusal is the record's
	// Reason, a halt found during the run is Halt.Detail.
	if rec != nil && (strings.Contains(rec.Reason, key) || (rec.Halt != nil && strings.Contains(rec.Halt.Detail, key))) {
		t.Fatalf("the run's own record echoed the key: reason %q, halt %+v", rec.Reason, rec.Halt)
	}
	if len(b.agent.calls) != 0 {
		t.Fatalf("%d stages ran", len(b.agent.calls))
	}
}

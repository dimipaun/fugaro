package runner_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// challengerModel is the coder a challenger arm runs (D555): the provider
// family's own fixture model, routed for this repository, so an arm's one
// difference is a model the run's checks see and nothing that could reach the
// network.
const challengerModel = deepseek

// unroutedChallenger is a vendor/model ID no route claims: the shape a
// replayed or hand-edited task names when it wants a model the owner never
// opened for this repository (D556).
const unroutedChallenger = "invented-vendor/model-1"

// armFamily is the route the owner opened for the challenger's family.
const armFamily = "deepseek/*"

// armLayer is the project layer of a sampled run: the owner's ab: block,
// naming the challengers a task may carry. project: and gcp_project: are the
// fixture fugaro.yaml's own (armCfg), so the layer applies.
const armLayer = `version: 1
project: aurora
gcp_project: proj-1234
ab:
  rate: 0.05
  challengers: [` + challengerModel + `, ` + unroutedChallenger + `]
`

// armCfg is the fixture's configuration with priced models (gwConfig) and the
// project identity the layer above carries.
func armCfg(t *testing.T) string {
	t.Helper()
	cfg := gwConfig(t, "")
	out := strings.Replace(cfg, "project: aurora\n", "project: aurora\ngcp_project: proj-1234\n", 1)
	if out == cfg {
		t.Fatal("fixture has no project line")
	}
	return out
}

// armMigratedCfg is armCfg with agent.auth dropped from the file: the shape a
// repository's file has once it is migrated off its own credential (RA10, R1).
// A cloud run reads no agent.auth at all, so a file that still writes the key
// is the run whose Vertex calls would be the job's own identity and is refused
// in the budget check, while a file that writes none reaches the rest of
// bootstrap — which is the run the shadow tests below need to be about.
func armMigratedCfg(t *testing.T) string {
	t.Helper()
	cfg := armCfg(t)
	out := strings.Replace(cfg, "  auth: api-key\n", "", 1)
	if out == cfg {
		t.Fatal("the fixture does not name api-key auth")
	}
	return out
}

// armPRCfg is armCfg with reviewers, labels and review rounds, which the
// pull-request side of a run reads (prCfg).
func armPRCfg(t *testing.T, rounds int, prExtra string) string {
	t.Helper()
	cfg := armCfg(t)
	out := strings.Replace(cfg, "  base_branch: main\n", "  base_branch: main\n  pr: { labels: [fugaro], reviewers: [octocat]"+prExtra+" }\n", 1)
	out = strings.Replace(out, "review_rounds: 2", fmt.Sprintf("review_rounds: %d", rounds), 1)
	return out
}

// armTask is a challenger arm's task: the block A1.1 defines, carrying the
// challenger the owner named. An empty challenger is a task with no ab block
// at all, which is an unsampled run.
func armTask(challenger string) *task.Spec {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Add a feature"}
	if challenger != "" {
		spec.AB = &task.AB{PairID: "pair-" + runID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
			Challenger: challenger, ChallengerSource: task.ABChallengerOwner}
	}
	return spec
}

// withLayer is spec carrying a project layer.
func withLayer(spec *task.Spec, layer string) *task.Spec {
	spec.ProjectLayer = &task.ProjectLayer{SHA256: config.LayerSum([]byte(layer)), Generation: 3, YAML: layer}
	return spec
}

// armProvider wraps the audited fake and counts the git credentials the
// runner minted from it: the write path (GitAuth, a run's own installation
// token) and the read-only one (GitAuthReadOnly). A shadow arm must never
// take the first, and its clone must take the second — both are counted
// rather than inferred from the token a run happened to work with.
type armProvider struct {
	*auditProvider
	mu      sync.Mutex
	writes  int
	reads   int
	roToken string
}

func (a *armProvider) counts() (writes, reads int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.writes, a.reads
}

func (a *armProvider) GitAuth(ctx context.Context, minValid time.Duration) (gitprov.GitAuth, error) {
	a.mu.Lock()
	a.writes++
	a.mu.Unlock()
	return a.auditProvider.GitAuth(ctx, minValid)
}

func (a *armProvider) GitAuthReadOnly(_ context.Context, _ time.Duration) (gitprov.GitAuth, error) {
	a.mu.Lock()
	a.reads++
	a.mu.Unlock()
	return gitprov.GitAuth{Username: "x-access-token", Token: a.roToken, Expires: time.Now().Add(time.Hour)}, nil
}

// noStageDecision is the stage hook's off-switch for the two stops T7.3 added:
// the tests here install a bound and a halt of their own, and a set is refused
// unless all four functions are present, so the pair they do not exercise is
// the one that answers no stop.
func noStageDecision(runner.StageView) runner.StageDecision { return runner.StageDecision{} }

// armGW is a run of the arm cfg: the fixture's configuration and the owner's
// route, the task's ab block, the project layer naming the challenger, the
// budget gateway enforcing, and audited provider calls. capUSD "" leaves the
// run with no per-run cap.
func armGW(t *testing.T, cfg, capUSD, challenger, layer string) (*gw, *armProvider) {
	t.Helper()
	return armGWSpec(t, cfg, capUSD, armTask(challenger), layer)
}

// champTask is a champion arm's task: the pair block with the champion's own
// arm, which publishes exactly as an unsampled run does (D554).
func champTask() *task.Spec {
	spec := armTask("")
	spec.AB = &task.AB{PairID: "pair-" + runID, Arm: task.ABArmChampion}
	return spec
}

// armGWSpec is armGW for a task of the test's own: a champion's (champTask),
// or a challenger the fixture's layer does not list.
func armGWSpec(t *testing.T, cfg, capUSD string, spec *task.Spec, layer string) (*gw, *armProvider) {
	t.Helper()
	return armGWFiles(t, cfg, capUSD, spec, layer, nil)
}

// armGWFiles is armGWSpec with the repository's own files, for a run whose
// configuration is a repo recipe (the check gate's).
func armGWFiles(t *testing.T, cfg, capUSD string, spec *task.Spec, layer string, files map[string]string) (*gw, *armProvider) {
	t.Helper()
	h := newHarnessFiles(t, cfg, withLayer(spec, layer), files)
	up, srv := anthropicfake.New(t)
	h.deps.Env = append(filterEnv(h.deps.Env, "ANTHROPIC_API_KEY"), "ANTHROPIC_API_KEY="+plantedKey)
	env := map[string]string{runner.BudgetModeEnv: "enforce", runner.MaxRunUSDEnv: capUSD}
	spend, err := runner.SpendFromEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Spend, h.deps.GatewayUpstream = spend, srv.URL
	logs := &lockedBuf{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	g := &gw{harness: h, fake: up, logs: logs}
	wireRoutes(t, g, []string{armFamily}, "", nil, "acme/app")
	p := &armProvider{auditProvider: &auditProvider{Provider: h.provider, t: t, store: h.store}, roToken: "ro-token"}
	h.deps.OpenProvider = gitprov.Static(p)
	h.deps.RetryDelay = time.Millisecond
	return g, p
}

// plainLayer is the same layer with no ab: block: an installation that never
// turned the feature on, which every fixture run but these has.
const plainLayer = `version: 1
project: aurora
gcp_project: proj-1234
`

// publishes are the provider calls that reach a person: every one of them is
// a call a shadow arm must never make.
func publishes(h *harness) []string {
	out := []string{}
	for _, c := range ops(h) {
		switch {
		case strings.HasPrefix(c, "EnsurePR#"), strings.HasPrefix(c, "UpdatePR#"),
			strings.HasPrefix(c, "Comment#"), strings.HasPrefix(c, "ApplyReady#"):
			out = append(out, c)
		}
	}
	return out
}

// TestShadowNeverPushes is the side-effect boundary of a challenger arm
// (D554, D568): across a ready run, a cap stop, a governance halt with
// checkpoints on and a config that opens an early draft, the remote accepts
// no push at all, mid-stage or at finalize, and the run branch never reaches
// it.
func TestShadowNeverPushes(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
		pushes := countPushes(t, g.harness)
		rec, err := g.run(t, implement("feature"), review("ship", 0))
		if err != nil {
			t.Fatal(err)
		}
		if n := pushes(); n != 0 {
			t.Fatalf("the remote accepted %d push(es) from a challenger arm", n)
		}
		if rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("outcome = %q, want none: a challenger publishes nothing", rec.Outcome)
		}
		if remoteHasBranch(t, g.harness) {
			t.Fatal("the run branch reached the remote")
		}
		if rec.PushedHead != "" {
			t.Fatalf("the record says a tip was pushed: %q", rec.PushedHead)
		}
	})

	t.Run("cap halt", func(t *testing.T) {
		b := newHandleBox(t)
		g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
		pushes := countPushes(t, g.harness)
		rec, err := g.run(t, haltAfter(b, implement("feature")), review("ship", 0))
		if err != nil {
			t.Fatal(err)
		}
		if rec.Status != runstore.StatusHalted || rec.Halt == nil {
			t.Fatalf("record = %+v, want a halt", rec)
		}
		if n := pushes(); n != 0 {
			t.Fatalf("the remote accepted %d push(es) from a halted challenger arm", n)
		}
		if remoteHasBranch(t, g.harness) {
			t.Fatal("the run branch reached the remote")
		}
	})

	t.Run("governance halt with checkpoints on", func(t *testing.T) {
		g, _ := armGW(t, armPRCfg(t, 2, ", early_draft: false"), "50", challengerModel, armLayer)
		runner.ResetStageHook(t)
		if err := runner.SetStageHook(runner.StageFuncs{
			Timeout: func(runner.StageView) time.Duration { return 300 * time.Millisecond },
			TimedOut: func(runner.StageView) runner.StageDecision {
				return runner.StageDecision{Halt: true, Reason: runstore.HaltStageBudget, Detail: "time"}
			},
			Stopped: noStageDecision,
			Before:  noStageDecision,
		}); err != nil {
			t.Fatal(err)
		}
		pushes := countPushes(t, g.harness)
		long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			commitWIP(t, req, "wip")
			<-ctx.Done()
			return agent.Result{}, ctx.Err()
		}
		rec, err := g.run(t, long)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltStageBudget {
			t.Fatalf("record = %+v, want a governance halt", rec)
		}
		if n := pushes(); n != 0 {
			t.Fatalf("the remote accepted %d push(es) from a challenger arm that halted mid-stage", n)
		}
		if remoteHasBranch(t, g.harness) {
			t.Fatal("the run branch reached the remote")
		}
	})

	t.Run("early draft", func(t *testing.T) {
		g, _ := armGW(t, armPRCfg(t, 2, ", early_draft: true"), "50", challengerModel, armLayer)
		pushes := countPushes(t, g.harness)
		rec, err := g.run(t, implement("feature"), review("ship", 0))
		if err != nil {
			t.Fatal(err)
		}
		if rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("outcome = %q, want none", rec.Outcome)
		}
		if n := pushes(); n != 0 {
			t.Fatalf("the remote accepted %d push(es) from a challenger arm with early_draft on", n)
		}
		if remoteHasBranch(t, g.harness) {
			t.Fatal("the run branch reached the remote")
		}
	})
}

// TestShadowOpensNoPR: no call that opens, updates, comments on or sets a
// status on a pull request, the refused-push note included (D554).
func TestShadowOpensNoPR(t *testing.T) {
	g, _ := armGW(t, armPRCfg(t, 2, ", early_draft: true"), "50", challengerModel, armLayer)
	if _, err := g.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got := publishes(g.harness); len(got) != 0 {
		t.Fatalf("a challenger arm called the provider: %v", got)
	}
	if n := len(g.provider.State.PRs); n != 0 {
		t.Fatalf("%d pull request(s) exist after a challenger run", n)
	}
}

// TestShadowAgentHasNoGitToken: the agent's environment carries no git
// credential at all — no FUGARO_GIT_TOKEN, no GH_TOKEN, no credential
// helper — as a review run's does not (A2.1).
func TestShadowAgentHasNoGitToken(t *testing.T) {
	g, p := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	p.roToken = "ro-token"
	if _, err := g.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	req := g.agent.calls[0]
	for _, key := range []string{"FUGARO_GIT_TOKEN", "GH_TOKEN", "GIT_ASKPASS"} {
		if v := envValue(req.Env, key); v != "" {
			t.Fatalf("the challenger's agent environment carries %s=%q", key, v)
		}
	}
	// GIT_CONFIG_KEY_0 is not asserted by name: the stamp's core.hooksPath entry
	// is one, and what must not reach the challenger's agent is a credential —
	// an entry that configures a helper for the remote, or a value holding the
	// token, whatever it is numbered.
	if findings := credentialConfigFindings(req.Env, "ro-token"); len(findings) > 0 {
		t.Fatalf("the challenger's agent environment carries the run's git credential: %v", findings)
	}
}

// TestShadowAgentEnvDropsEveryForgeToken: not one variable the champion's
// agent carries a forge credential in reaches the challenger's agent — the
// arm pushes nothing, so a credential in that environment is one an agent
// could push with (A2.1, D554). The set is read off the code that builds it
// rather than written out here: gitops.CredentialVars's variables, which
// authVars copies into the agent's environment (the token itself, the
// username, and the credential-helper config that makes git hand the token
// over), and the provider's own GitAuth.Env, which is GitHub's GH_TOKEN. A
// credential a later change adds to either is covered without an edit here,
// and the champion's run proves the enumeration is the real one: every key it
// names is in the champion's environment.
func TestShadowAgentEnvDropsEveryForgeToken(t *testing.T) {
	const (
		user    = "x-access-token"
		token   = "forge-token"
		roToken = "ro-token"
	)
	// A provider that mints the way GitHub's does: the same value in the
	// credential helper's environment and in GH_TOKEN (github.Provider.GitAuth).
	champ, _ := armGWSpec(t, armCfg(t), "50", champTask(), armLayer)
	champRemote := champ.useHTTPRemote(t, testutil.Token(user, token, roToken))
	champ.provider.Auth = func(time.Duration) gitprov.GitAuth {
		return gitprov.GitAuth{Username: user, Token: token, Expires: time.Now().Add(time.Hour),
			Env: map[string]string{"GH_TOKEN": token}}
	}

	// forgeKeys is every variable name a forge credential travels in, and the
	// value the champion's agent carries for it.
	cred, err := gitops.CredentialVars(gitops.CredentialURL(champRemote.URL), user, token)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := champ.provider.GitAuth(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	forgeKeys := map[string]string{}
	maps.Copy(forgeKeys, cred)
	maps.Copy(forgeKeys, auth.Env)
	carrying := 0
	for _, v := range forgeKeys {
		if v == token {
			carrying++
		}
	}
	if carrying < 2 || len(forgeKeys) < len(cred) {
		t.Fatalf("the enumeration found no forge credentials to test the drop with: %v", forgeKeys)
	}

	if _, err := champ.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	champEnv := envKeys(champ.agent.calls[0].Env)
	for k := range forgeKeys {
		if !champEnv[k] {
			t.Fatalf("the enumeration names %s, which the champion's agent environment does not carry: %v", k, champ.agent.calls[0].Env)
		}
	}

	shadow, p := armGWSpec(t, armCfg(t), "50", armTask(challengerModel), armLayer)
	p.roToken = roToken
	shadow.useHTTPRemote(t, testutil.Token(user, roToken))
	if _, err := shadow.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	// The comparison is by value and not by variable name: the stamp's own
	// core.hooksPath entry is a GIT_CONFIG_KEY_0 the challenger's agent carries
	// like everyone else's, so a name-based drop check would either fail on it
	// or have to be narrowed until it stopped covering the helper. What must
	// not be there is any value the champion's forge credential is made of,
	// under whatever name.
	shadowEnv := shadow.agent.calls[0].Env
	carried := map[string]bool{}
	for _, kv := range shadowEnv {
		if _, v, ok := strings.Cut(kv, "="); ok && v != "" {
			carried[v] = true
		}
	}
	for _, pair := range configPairs(shadowEnv) {
		carried[pair[0]] = true
		carried[pair[1]] = true
	}
	for k, v := range forgeKeys {
		if v == "" || k == "GIT_CONFIG_COUNT" {
			continue
		}
		if carried[v] {
			t.Fatalf("the challenger's agent environment carries the champion's %s (%q)", k, v)
		}
	}
	for _, kv := range shadowEnv {
		if strings.Contains(kv, token) || strings.Contains(kv, roToken) {
			t.Fatalf("the challenger's agent environment carries a forge token: %s", kv)
		}
	}
}

// envKeys is the variable names an environment carries, whatever their values:
// a credential variable set to the empty string is still a variable that
// changes what git does (GIT_CONFIG_VALUE_0 is).
func envKeys(env []string) map[string]bool {
	out := make(map[string]bool, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			out[k] = true
		}
	}
	return out
}

// TestShadowMintsNoWriteToken: the run never asks the provider for a
// write-capable installation token, and its clone is made with the read-only
// one — the remote accepts only that token, so a clone that used a write
// token would not happen at all (A2.1).
func TestShadowMintsNoWriteToken(t *testing.T) {
	g, p := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	g.useHTTPRemote(t, testutil.Token("x-access-token", "ro-token"))
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	writes, reads := p.counts()
	if writes != 0 {
		t.Fatalf("the runner minted %d write-capable token(s) for a challenger arm", writes)
	}
	if reads == 0 {
		t.Fatal("the runner never asked for a read-only token")
	}
	if rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("outcome = %q, want none", rec.Outcome)
	}
}

// TestShadowChallengerCoderOnly: the challenger is the coder's model alone
// (D555). The run's stages are the proof: the coder runs on the challenger
// and the reviewer keeps the model the champion's run has, which a config
// with no per-role models must not have moved.
func TestShadowChallengerCoderOnly(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	var coder, reviewer string
	watch := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if req.Model == challengerModel {
			coder = req.Model
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, watch, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	reviewer = g.agent.calls[1].Model
	if coder != challengerModel {
		t.Fatalf("the implement stage ran on %q, want the challenger %q", coder, challengerModel)
	}
	if reviewer == challengerModel {
		t.Fatalf("the review stage ran on the challenger too: %q", reviewer)
	}
	if want := sonnet; reviewer != want {
		t.Fatalf("the review stage ran on %q, want the champion's reviewer %q", reviewer, want)
	}
	// And the arm runs the champion's stages: one implement, one review. The
	// first-line review is derived from the coder's own family
	// (Agent.FirstLineOn turns it on for a coder a route serves), so an arm
	// whose challenger is a routed model would gain a stage the champion
	// never had — two runs whose stage sets differ are not two runs that
	// differ in the coder model (D555).
	if n := len(g.agent.calls); n != 2 {
		t.Fatalf("the challenger arm ran %d stages, want the champion's 2", n)
	}
}

// refusedArm asserts the record of a run whose arm the runner may not carry:
// failed/none, because the boundary held and nothing about the runner broke,
// with the class the resolved configuration's own refusals carry, because what
// is refused is the arm the task and the layers name, before any stage could
// run (refuseArm, shadow.go).
func refusedArm(t *testing.T, rec *runstore.Record) {
	t.Helper()
	if rec == nil || rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("record = %+v, want a refusal", rec)
	}
	if rec.FailureClass != failure.ConfigInvalid {
		t.Errorf("failure_class = %q, want %q: the class is what a report prints and its remedy is the arm's own — change the task or the layer — and a refused arm left unclassified names no remedy at all", rec.FailureClass, failure.ConfigInvalid)
	}
}

// TestShadowChallengerPolicyRechecked: a replayed or hand-edited task names
// a challenger the run's own policy does not admit — the owner lists it, but
// no route of this run serves it — and the run refuses it at bootstrap,
// before any call and before the clone (D556). The class it is recorded as is
// the arm's own refusal, failed/none with the policy's reason, and never
// infra_error, which would say the runner broke where the boundary held.
func TestShadowChallengerPolicyRechecked(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", unroutedChallenger, armLayer)
	pushes := countPushes(t, g.harness)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err == nil {
		t.Fatal("a challenger the run's policy does not admit was run")
	}
	refusedArm(t, rec)
	if !strings.Contains(rec.Reason, unroutedChallenger) {
		t.Fatalf("the reason does not name the challenger: %q", rec.Reason)
	}
	if len(g.agent.calls) != 0 || pushes() != 0 || len(g.provider.State.PRs) != 0 {
		t.Fatalf("a refused arm ran a stage or published: calls %d, pushes %d, PRs %d",
			len(g.agent.calls), pushes(), len(g.provider.State.PRs))
	}
}

// TestShadowChallengerNotInOwnerListHalts: membership is the owner's list in
// the project layer the task carries, re-checked here and never trusted from
// the task: an arm naming a model the owner did not open for this repository
// is refused, whatever the run's own policy would say about the model (D556).
func TestShadowChallengerNotInOwnerListHalts(t *testing.T) {
	otherOnly := strings.Replace(armLayer, "challengers: ["+challengerModel+", "+unroutedChallenger+"]",
		"challengers: ["+unroutedChallenger+"]", 1)
	if otherOnly == armLayer {
		t.Fatal("the layer does not carry a challenger list")
	}
	g, _ := armGW(t, armCfg(t), "50", challengerModel, otherOnly)
	pushes := countPushes(t, g.harness)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err == nil {
		t.Fatal("a challenger the owner did not list for this repository was run")
	}
	refusedArm(t, rec)
	if !strings.Contains(rec.Reason, "ab.challengers") {
		t.Fatalf("the reason does not name the owner's list: %q", rec.Reason)
	}
	// The run's own policy would have admitted this model: what refused it is
	// the owner's list alone.
	if len(g.agent.calls) != 0 || pushes() != 0 {
		t.Fatalf("a refused arm ran a stage or pushed: calls %d, pushes %d", len(g.agent.calls), pushes())
	}
}

// TestShadowChallengerCarryingAGradeRefuses: a task that names a model grade
// and is a challenger arm says two different things about the one model the arm
// exists to name, and the run refuses the arm rather than let the grade land on
// it. Letting it land would record a challenger whose calls ran on the graded
// model, and the champion's own coder was read off the configuration before the
// grade resolved (championCoder), so the pair would compare two models neither
// arm was launched to compare (D555, D559). Nothing at bootstrap can choose
// between the two, so the arm is refused by name and the record says why.
func TestShadowChallengerCarryingAGradeRefuses(t *testing.T) {
	spec := armTask(challengerModel)
	spec.ModelGrade = escalation.Strong
	g, _ := armGWSpec(t, armCfg(t), "50", spec, armLayer)
	pushes := countPushes(t, g.harness)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err == nil {
		t.Fatal("a task naming a model grade was run as a challenger arm")
	}
	refusedArm(t, rec)
	// The reason is the conflict's own, not a grade the project happens not to
	// set: an arm refused for another cause would leave the reader looking for a
	// grade to publish while the task actually asks for two coder models.
	for _, want := range []string{"is a challenger arm", "model grade", string(escalation.Strong), "ab: block"} {
		if !strings.Contains(rec.Reason, want) {
			t.Fatalf("the reason does not name %q: %q", want, rec.Reason)
		}
	}
	if len(g.agent.calls) != 0 || pushes() != 0 || len(g.provider.State.PRs) != 0 {
		t.Fatalf("a refused arm ran a stage or published: calls %d, pushes %d, PRs %d",
			len(g.agent.calls), pushes(), len(g.provider.State.PRs))
	}
}

// TestShadowBudgetBackendFailureIsInfraError: an infrastructure failure at
// bootstrap is infrastructure for a challenger arm too, and ends the run the
// way it ends a run carrying no arm at all. The arm's own model is the one
// thing about it the gate may refuse (D556), so a budget backend this run
// cannot use — a Vertex budget under enforce, and a managed settings directory
// the image cannot hold — is recorded infra_error/none, never as the arm's
// refusal: a refusal says the boundary held, and reporting a broken
// installation as one would hide it behind a decision.
func TestShadowBudgetBackendFailureIsInfraError(t *testing.T) {
	t.Run("vertex budget", func(t *testing.T) {
		cfg := strings.Replace(armCfg(t), "auth: api-key", "auth: vertex", 1)
		if cfg == armCfg(t) {
			t.Fatal("the fixture does not name api-key auth")
		}
		g, _ := armGW(t, cfg, "50", challengerModel, armLayer)
		g.deps.Env = append(g.deps.Env, "CLOUD_ML_REGION=us-east5", "ANTHROPIC_VERTEX_PROJECT_ID=proj-1234")
		pushes := countPushes(t, g.harness)
		rec, err := g.run(t)
		if err == nil || rec == nil || rec.Status != runstore.StatusInfraError || rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("record = %+v, err = %v; want an infra_error with outcome none", rec, err)
		}
		if !strings.Contains(rec.Reason, "Vertex budgets are not supported yet") {
			t.Fatalf("the reason does not name the Vertex budget: %q", rec.Reason)
		}
		if len(g.agent.calls) != 0 || pushes() != 0 {
			t.Fatalf("a run that stopped at bootstrap ran a stage or pushed: calls %d, pushes %d", len(g.agent.calls), pushes())
		}
	})

	t.Run("unwritable managed settings", func(t *testing.T) {
		g, _ := armGW(t, armMigratedCfg(t), "50", challengerModel, armLayer)
		// The directory is the image's, so the run that takes the precondition
		// is a cloud one: a local invocation has no image, holds no such
		// directory to require, and takes neither the check nor the write
		// (AB1b, D149; the #3481 finding, and
		// TestALocalRunNeedsNoManagedSettingsDirectory). attachBackend is that
		// shape — Deps.Local false, the project its job names, the run in the
		// profile job the published policy places (J5d-a): a cloud run in a
		// job the policy does not compute is refused before this check.
		b := attachBackend(t, g, "enforce")
		// The node the backend published carries the route the arm's model
		// needs: on a profile job the node's providers are the run's whole
		// route table (resolvePolicy, J5d-a), and the backend's own node is
		// written before this fixture wires its provider.
		publishNode(t, b, fixtureJobPolicy)
		b.deps.ManagedSettingsPath = filepath.Join(t.TempDir(), "absent", "managed-settings.json")
		b.deps.Env = append(b.deps.Env, "CLOUD_RUN_EXECUTION=exec-1")
		pushes := countPushes(t, b.harness)
		rec, err := b.run(t)
		if err == nil || rec == nil || rec.Status != runstore.StatusInfraError || rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("record = %+v, err = %v; want an infra_error with outcome none", rec, err)
		}
		if !strings.Contains(rec.Reason, "can't hold Claude Code's managed settings") {
			t.Fatalf("the reason does not name the managed settings: %q", rec.Reason)
		}
		if len(b.agent.calls) != 0 || pushes() != 0 {
			t.Fatalf("a run that stopped at bootstrap ran a stage or pushed: calls %d, pushes %d", len(b.agent.calls), pushes())
		}
	})
}

// TestShadowModelRefusalIsCoderPinsAlone: only the coder pin is the arm's
// (D555), so a model this repository may not run that is *not* the
// challenger's — here the reviewer pin, which both arms carry — is not the
// arm's own refusal (D556) and ends the run infra_error/none, exactly as it
// ends a run carrying no arm. The challenger itself is fine (the owner lists
// it and a route serves it), so nothing about the arm is what the policy
// refuses; recording it as the arm's decision would hide a run the champion
// could not have run either.
func TestShadowModelRefusalIsCoderPinsAlone(t *testing.T) {
	cfg := strings.Replace(armCfg(t), "reviewer: "+sonnet, "reviewer: "+unroutedChallenger, 1)
	if cfg == armCfg(t) {
		t.Fatal("the fixture does not pin a reviewer")
	}
	t.Run("challenger", func(t *testing.T) {
		g, _ := armGW(t, cfg, "50", challengerModel, armLayer)
		pushes := countPushes(t, g.harness)
		rec, err := g.run(t)
		if err == nil || rec == nil || rec.Status != runstore.StatusInfraError || rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("record = %+v, err = %v; want an infra_error with outcome none", rec, err)
		}
		if !strings.Contains(rec.Reason, unroutedChallenger) {
			t.Fatalf("the reason does not name the refused pin: %q", rec.Reason)
		}
		// The refused pin is the one both arms share, so this is not the
		// arm's own refusal (the status stays infra_error) — but the cause is
		// a resolved configuration the run may not run, which is the class
		// the arm's own coder-pin refusal carries too (refuseArm, and the
		// checkBudget branch in runner.go).
		if rec.FailureClass != failure.ConfigInvalid {
			t.Errorf("failure_class = %q, want %q: the refused pin is the resolved configuration's, whichever arm carries it", rec.FailureClass, failure.ConfigInvalid)
		}
		if len(g.agent.calls) != 0 || pushes() != 0 {
			t.Fatalf("a run that stopped at bootstrap ran a stage or pushed: calls %d, pushes %d", len(g.agent.calls), pushes())
		}
	})
	t.Run("no arm", func(t *testing.T) {
		g, _ := armGWSpec(t, cfg, "50", armTask(""), armLayer)
		rec, err := g.run(t)
		if err == nil || rec == nil || rec.Status != runstore.StatusInfraError || rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("record = %+v, err = %v; want the same infra_error a run with no arm gets", rec, err)
		}
		if !strings.Contains(rec.Reason, unroutedChallenger) {
			t.Fatalf("the reason does not name the refused pin: %q", rec.Reason)
		}
		if rec.FailureClass != failure.ConfigInvalid {
			t.Errorf("failure_class = %q, want %q: the same refused pin, and a run with no arm must not be the one that names it differently", rec.FailureClass, failure.ConfigInvalid)
		}
	})
}

// TestShadowHaltStaysHalt: a halt is not a refusal, whatever arm the run
// carries: a cap the run has reached stops a challenger exactly as it stops
// any other run (D556's "a failing challenger halts the shadow" is about the
// model, and a halt is the governance's own outcome). The run here is an
// enforcing one under api-key auth with no per-run cap, which halts at
// bootstrap before anything is locked, pushed or opened.
func TestShadowHaltStaysHalt(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "", challengerModel, armLayer)
	pushes := countPushes(t, g.harness)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec == nil || rec.Status != runstore.StatusHalted || rec.Outcome != runstore.OutcomeNone ||
		rec.Halt == nil || rec.Halt.Reason != runstore.HaltNoCap {
		t.Fatalf("record = %+v, want a halt over the missing cap", rec)
	}
	if len(g.agent.calls) != 0 || pushes() != 0 {
		t.Fatalf("a halted arm ran a stage or pushed: calls %d, pushes %d", len(g.agent.calls), pushes())
	}
}

// TestShadowBitbucketHalts: a challenger's one credential must be read-only,
// and only GitHub mints such a token, so a Bitbucket repository is never a
// challenger in v1 (A2.1): the run stops at bootstrap, before the clone,
// rather than mint the write-capable token a challenger must never hold.
func TestShadowBitbucketHalts(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	// The provider a Bitbucket repository gets: a provider, with no
	// read-only mint of its own.
	g.deps.ProviderKind = gitprov.KindBitbucket
	g.deps.OpenProvider = gitprov.Static(&auditProvider{Provider: g.provider, t: t, store: g.store})
	pushes := countPushes(t, g.harness)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err == nil {
		t.Fatal("a challenger arm ran against a provider that mints no read-only token")
	}
	refusedArm(t, rec)
	if !strings.Contains(rec.Reason, "read-only") {
		t.Fatalf("the reason does not say what was missing: %q", rec.Reason)
	}
	if len(g.agent.calls) != 0 {
		t.Fatalf("the agent ran %d stage(s) after the refusal", len(g.agent.calls))
	}
	if n := pushes(); n != 0 {
		t.Fatalf("the remote accepted %d push(es)", n)
	}
	if remoteHasBranch(t, g.harness) {
		t.Fatal("the run branch reached the remote")
	}
}

// TestUntaggedRunnerABKeysCapabilityLine: a build with no A/B feature that
// reads ab: keys in the project layer says so once, in the run log, and says
// nothing about a licence (D522, D523). A layer without the block gets
// nothing: a line that fired for every run would be a lie about a run nobody
// configured.
func TestUntaggedRunnerABKeysCapabilityLine(t *testing.T) {
	const line = "ab: is set but this build does not include it, so it is ignored"
	g, _ := armGWSpec(t, armCfg(t), "50", armTask(""), armLayer)
	if _, err := g.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	logs := g.logs.String()
	if n := strings.Count(logs, line); n != 1 {
		t.Fatalf("the capability line appears %d time(s) in the run log, want once:\n%s", n, logs)
	}
	if s := strings.ToLower(logs); strings.Contains(s, "licen") {
		t.Fatalf("the run log carries licence wording:\n%s", logs)
	}

	plain, _ := armGWSpec(t, armCfg(t), "50", armTask(""), plainLayer)
	if _, err := plain.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if s := plain.logs.String(); strings.Contains(s, line) {
		t.Fatalf("a layer with no ab: block got the capability line:\n%s", s)
	}
}

// armRefusedCfg is armCfg with level 3 named the challenger's own family and an
// effort, and armRefusedTask the task that turns the level off. The task's
// switch answers first, so the run starts with level 3 off and the block below
// is never checked; the escalation's forced resolution clears that switch
// (raise-only, D1517) and the block comes back into force — a model the route
// armGW wires serves, at an effort a provider stage cannot send, which the
// forced resolution refuses rather than bootstrap (D725).
func armRefusedCfg(t *testing.T) string {
	t.Helper()
	cfg := armCfg(t)
	out := strings.Replace(cfg, "  review_rounds: 2\n",
		"  review_rounds: 2\n  levels: { l3: { model: "+challengerModel+", effort: high } }\n", 1)
	if out == cfg {
		t.Fatal("the fixture has no review_rounds line to put the level-3 block beside")
	}
	return out
}

// armRefusedTask is a challenger arm's task whose own review_levels turns
// level 3 off.
func armRefusedTask() *task.Spec {
	spec := armTask(challengerModel)
	spec.ReviewLevels = &config.ReviewLevels{L3: &config.LevelSetting{Off: true}}
	return spec
}

// TestShadowRefusalMatchesTheChampion: the arm's record is the champion's own,
// and a refused escalation is not one of the two ways they differ (D554, D555).
// Both arms run the same loop, take the escalation's readings at the same two
// moments and apply the same readiness rule, so an arm reading succeeded beside
// a champion reading failed would be a pair two scorers read as two different
// runs of the same work (D559). The arm's own records make it not ready in both
// cases below, so what these pin is what it is not ready *for*: the refusal's
// own sentence, which is the champion's.
func TestShadowRefusalMatchesTheChampion(t *testing.T) {
	// The seam's refusal, on an arm that would otherwise end ready
	// (TestRunRefusedEscalationKeepsAnOtherwiseReadyRunOutOfReady is the
	// champion's own case).
	t.Run("a refused escalation at a seam", func(t *testing.T) {
		g, _ := armGWSpec(t, armRefusedCfg(t), "50", armRefusedTask(), armLayer)
		rec, err := g.run(t, implementOnAListedPath, review("ship", 0))
		if err != nil {
			t.Fatal(err)
		}
		if got := rec.Security; got == nil || !got.Refused || got.At != runstore.SecurityAtImplement {
			t.Fatalf("the escalation was not refused at the seam, so this case never reaches the rule it pins: %+v", got)
		}
		if rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("record = %s/%s (reason %q), want the arm failed with nothing published", rec.Status, rec.Outcome, rec.Reason)
		}
		if rec.Reason != runner.ReasonSecurityRefused {
			t.Fatalf("reason = %q, want the sentence the champion's record carries for the same refusal", rec.Reason)
		}
		if len(publishes(g.harness)) != 0 {
			t.Fatalf("the refused arm published something: %v", publishes(g.harness))
		}
	})

	// The refusal only finalize's own reading can leave, on work the agent
	// never committed (TestRunRecordsTheRefusalOnlyFinalizeCanSee is the
	// champion's own case): the arm's member has to carry the same moment.
	t.Run("a refusal finalize's reading leaves", func(t *testing.T) {
		g, _ := armGWSpec(t, armCfg(t), "50", armTask(challengerModel), armLayer)
		rec, err := g.run(t, implementLeaving(listedLeftoverPath, listedLeftover), review("ship", 0))
		if err != nil {
			t.Fatal(err)
		}
		if got := rec.Security; got == nil || !got.Refused || got.At != runstore.SecurityAtFinalize {
			t.Fatalf("the record's escalation = %+v, want the credentials row refused at the finalize reading", got)
		}
		if rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeNone {
			t.Fatalf("record = %s/%s (reason %q), want the arm failed with nothing published", rec.Status, rec.Outcome, rec.Reason)
		}
		if rec.Reason != runner.ReasonSecurityRefused {
			t.Fatalf("reason = %q, want the sentence the champion's record carries for the same refusal", rec.Reason)
		}
		if len(publishes(g.harness)) != 0 {
			t.Fatalf("the refused arm published something: %v", publishes(g.harness))
		}
	})
}

// TestShadowNoVerdictMatchesTheChampion: the pair's endings follow the
// champion's, and the no-verdict one is where two arms can disagree about a
// fact neither of them can change — the arm's review round answered nothing
// exactly as the champion's did. The champion ends `unreviewed` there
// (TestUnreviewedRunIsNotFailed is its own case), so an arm that ended
// `failed` would be a pair two scorers read as two different runs of the same
// work (D559). What the arm differs in is what it writes beside the ending: it
// publishes nothing, so its outcome is none where the champion's is a draft
// (D568).
func TestShadowNoVerdictMatchesTheChampion(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	pushes := countPushes(t, g.harness)
	rec, err := g.run(t, implement("feature"), proseReview, proseReview)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusUnreviewed || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("record = %s/%s (reason %q), want the arm %s with nothing published",
			rec.Status, rec.Outcome, rec.Reason, runstore.StatusUnreviewed)
	}
	if want := "review round 1 returned no parseable verdict after a retry"; rec.Reason != want {
		t.Fatalf("reason = %q, want %q: the arm's sentence names the round the way the champion's does", rec.Reason, want)
	}
	if n := pushes(); n != 0 || len(publishes(g.harness)) != 0 {
		t.Fatalf("the unreviewed arm published something: %d push(es), %v", n, publishes(g.harness))
	}
}

// TestShadowStageFailureMatchesTheChampion: the arm's own first failure ends the
// arm's run the way it ends its champion's, and the sentence it leaves is the
// record's — the decision it replaced does not get to name the ending. The case
// is the one where the two disagree: the implement stage ran and its tests
// passed, so the verified record is on the commit the arm ends at, and the review
// stage then fell over — no review round was ever recorded, so Decide's own
// answer is "no review verdict", the label. The champion's case is
// TestStageTimingFailedStage and its record says failed: the answer that would
// have made it unreviewed is the one finalize's override replaces whole, because
// the run stopped for a stage that failed and no round was read either way. An
// arm that inherited the label instead would be a pair whose two records
// disagree about a run both of them failed (D559), and a reader of this one would
// see a label pointing at a review the arm never had.
func TestShadowStageFailureMatchesTheChampion(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	fell := func(*testing.T, context.Context, agent.Request) (agent.Result, error) {
		return agent.Result{}, errors.New("the reviewer fell over")
	}
	rec, err := g.run(t, implement("feature"), fell)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("record = %s/%s (reason %q), want %s/none: the stage the arm failed is the ending its record names",
			rec.Status, rec.Outcome, rec.Reason, runstore.StatusFailed)
	}
	if want := "stage review failed: the reviewer fell over"; rec.Reason != want {
		t.Fatalf("reason = %q, want %q: the arm's own failure outranks the answer it replaced, and says so", rec.Reason, want)
	}
	if len(publishes(g.harness)) != 0 {
		t.Fatalf("the failed arm published something: %v", publishes(g.harness))
	}
}

// TestShadowUploadsPatch: a challenger arm's patch object is the run's own
// tree diff, from the commit it started at to its final head, with no commit
// metadata in it — the pair's material, and the only thing a challenger
// leaves anywhere (D559, A2.1).
func TestShadowUploadsPatch(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	patch := readPatch(t, g)
	if rec.PatchTruncated {
		t.Fatal("the patch of a one-file run is truncated")
	}
	for _, want := range []string{"diff --git a/feature.txt b/feature.txt", "+feature"} {
		if !strings.Contains(patch, want) {
			t.Fatalf("the patch does not carry %q:\n%s", want, patch)
		}
	}
	for _, unwanted := range []string{"commit ", "Author:", "Date:", "fugaro: "} {
		if strings.Contains(patch, unwanted) {
			t.Fatalf("the patch carries commit metadata (%q):\n%s", unwanted, patch)
		}
	}
	if rec.PatchObject != runstore.PatchKey(g.store.Prefix()) {
		t.Fatalf("patch_object = %q, want the run's own key", rec.PatchObject)
	}
	if rec.AB == nil || rec.AB.Arm != task.ABArmChallenger {
		t.Fatalf("record ab = %+v, want the challenger's arm", rec.AB)
	}
}

// TestShadowPatchCapped: a patch longer than the cap is stored cut, at the
// cap, and the record says so — the cap is a fact (PatchTruncated) rather
// than a silent cut, and the run it belongs to is not failed over it (A2.1).
func TestShadowPatchCapped(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	big := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "awk 'BEGIN { for (i = 0; i < 300000; i++) print \"aaaaaaaaaaaaaaaa\" }' > big.txt && git add -A && git commit -qm big")
		verifyTest(t, ctx, req)
		return agent.Result{CostUSD: 1}, nil
	}
	rec, err := g.run(t, big, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	patch := readPatch(t, g)
	if !rec.PatchTruncated {
		t.Fatal("a patch over the cap is not marked truncated")
	}
	if len(patch) > runner.MaxPatchBytes {
		t.Fatalf("the stored patch is %d bytes, over the cap of %d", len(patch), runner.MaxPatchBytes)
	}
	if len(patch) < runner.MaxPatchBytes/2 {
		t.Fatalf("the stored patch is %d bytes: the cap cut far more than the cap", len(patch))
	}
	if !strings.HasSuffix(patch, "\n") {
		t.Fatal("the stored patch does not end at a line boundary")
	}
}

// readPatch reads the run's patch object back out of the store. It reads
// through the bucket rather than runstore.ReadFile, whose cap for anything
// but a transcript is blobx.MaxReadBytes (1 MiB): a patch may be twice that
// (MaxPatchBytes), so the runner's own reader would refuse a large one.
func readPatch(t *testing.T, g *gw) string {
	t.Helper()
	r, err := g.bucket.NewReader(context.Background(), g.store.Prefix()+runstore.PatchName, nil)
	if err != nil {
		t.Fatalf("reading the patch object: %v", err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading the patch object: %v", err)
	}
	return string(data)
}

// TestChampionUploadsPatch: a champion publishes exactly as an unsampled run
// and adds its patch object — the arms' one shared addition (A2.1).
func TestChampionUploadsPatch(t *testing.T) {
	g, _ := armGWSpec(t, armCfg(t), "50", champTask(), armLayer)
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	patch := readPatch(t, g)
	if !strings.Contains(patch, "+feature") {
		t.Fatalf("the champion's patch is not the branch it published:\n%s", patch)
	}
	if rec.PatchObject != runstore.PatchKey(g.store.Prefix()) {
		t.Fatalf("patch_object = %q, want the run's own key", rec.PatchObject)
	}
	if rec.AB == nil || rec.AB.Arm != task.ABArmChampion {
		t.Fatalf("record ab = %+v, want the champion's arm", rec.AB)
	}
	if rec.PushedHead == "" || len(g.provider.State.PRs) != 1 {
		t.Fatalf("the champion did not publish: head %q, %d PR(s)", rec.PushedHead, len(g.provider.State.PRs))
	}
}

// TestChampionPublishesAsUnsampled: the champion's run is an unsampled run
// in everything but its record's ab block and its patch object: the same
// provider calls, in the same order, with the same outcome (D554).
func TestChampionPublishesAsUnsampled(t *testing.T) {
	champ, _ := armGWSpec(t, armCfg(t), "50", champTask(), armLayer)
	champRec, err := champ.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := armGWSpec(t, armCfg(t), "50", armTask(""), plainLayer)
	plainRec, err := plain.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ops(champ.harness), ops(plain.harness); !slices.Equal(got, want) {
		t.Fatalf("the champion's provider calls differ from an unsampled run's:\n%v\n%v", got, want)
	}
	if champRec.Status != plainRec.Status || champRec.Outcome != plainRec.Outcome || champRec.Reason != plainRec.Reason {
		t.Fatalf("the champion ended %s/%s (%s), an unsampled run %s/%s (%s)",
			champRec.Status, champRec.Outcome, champRec.Reason, plainRec.Status, plainRec.Outcome, plainRec.Reason)
	}
	if champRec.AB == nil || plainRec.AB != nil {
		t.Fatalf("ab: champion %+v, unsampled %+v", champRec.AB, plainRec.AB)
	}
	if champRec.PatchObject == "" || plainRec.PatchObject != "" {
		t.Fatalf("patch_object: champion %q, unsampled %q", champRec.PatchObject, plainRec.PatchObject)
	}
}

// armGateCfg is the check-gate fixture's configuration with the project
// identity the owner's layer carries (armCfg's own insertion, on gateCfg's
// file): the layer applies, and the recipe under test is the gate's.
func armGateCfg(t *testing.T) string {
	t.Helper()
	cfg := armCfg(t)
	out := strings.Replace(cfg, "  review_rounds: 2\n", "  recipe: test-and-fix\n  review_rounds: 2\n", 1)
	if out == cfg {
		t.Fatal("fixture has no agent.review_rounds line")
	}
	return out
}

// TestShadowGateVerdictStands: a check gate that ends the run ends both arms
// of a pair the same way. finalize stands down for an arm wherever it stands
// down for the champion, so an arm of a clean gate keeps the gate's verdict
// instead of re-deriving the record from a checkout no stage ran in — "the
// agent made no commits" — which would leave the two records of a pair
// disagreeing about one run (D559) and hide a gate's own infra_error.
func TestShadowGateVerdictStands(t *testing.T) {
	cfg, files := armGateCfg(t), gateFiles("test-and-fix", testAndFixRecipe)

	champ, _ := armGWFiles(t, cfg, "50", champTask(), armLayer, files)
	champRec, err := champ.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if champRec.Status != runstore.StatusSucceeded || champRec.Outcome != runstore.OutcomeNone || champRec.Gate != "clean" {
		t.Fatalf("the champion's gate did not end the run cleanly: %+v", champRec)
	}

	shadow, _ := armGWFiles(t, cfg, "50", armTask(challengerModel), armLayer, files)
	rec, err := shadow.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != champRec.Status || rec.Outcome != champRec.Outcome ||
		rec.Reason != champRec.Reason || rec.Gate != champRec.Gate {
		t.Fatalf("the arm ended %s/%s %q gate %q, the champion %s/%s %q gate %q",
			rec.Status, rec.Outcome, rec.Reason, rec.Gate,
			champRec.Status, champRec.Outcome, champRec.Reason, champRec.Gate)
	}
	if strings.Contains(rec.Reason, "no commits") {
		t.Fatalf("the arm's record was re-derived from the checkout: %q", rec.Reason)
	}
	if got := publishes(shadow.harness); len(got) != 0 {
		t.Fatalf("a challenger arm called the provider: %v", got)
	}
}

// TestPatchRedacted: the patch object is redacted, both arms' alike. An agent
// may commit a value the run redacts (SECURITY.md says a run cannot be
// stopped from it), a challenger's diff reaches no remote where anything else
// would scan it, and a pair's judge run fetches exactly this object (A5.1);
// the same pass for both arms keeps the two diffs comparable.
func TestPatchRedacted(t *testing.T) {
	leak := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, `echo "key = $ANTHROPIC_API_KEY" > leak.txt && git add -A && git commit -qm leak`)
		verifyTest(t, ctx, req)
		return agent.Result{CostUSD: 1}, nil
	}
	for _, tc := range []struct {
		name string
		spec *task.Spec
	}{
		{"challenger", armTask(challengerModel)},
		{"champion", champTask()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _ := armGWSpec(t, armCfg(t), "50", tc.spec, armLayer)
			rec, err := g.run(t, leak, review("ship", 0))
			if err != nil {
				t.Fatal(err)
			}
			patch := readPatch(t, g)
			if strings.Contains(patch, plantedKey) {
				t.Fatalf("the stored patch carries the value the run redacts:\n%s", patch)
			}
			if !strings.Contains(patch, "leak.txt") {
				t.Fatalf("the stored patch is not the run's own diff:\n%s", patch)
			}
			if rec.PatchObject == "" {
				t.Fatal("the run recorded no patch object")
			}
		})
	}
}

// armFollowCfg is the arm fixture's configuration with the follow-up block
// its second run reads.
func armFollowCfg(t *testing.T) string {
	t.Helper()
	return armCfg(t) + "followup:\n  trusted: [\"" + aliceID + "\", \"" + bobID + "\"]\n"
}

// armFollowupHarness is a harness whose first run (runID) opened PR 1
// through the gateway, with the arm's provider: the state a follow-up of that
// pull request starts from.
func armFollowupHarness(t *testing.T, cfg string) (*gw, *fuHarness) {
	t.Helper()
	h := newHarnessFiles(t, cfg, withLayer(armTask(""), armLayer), nil)
	h.provider.SelfID = fugaroSelf
	statePath := filepath.Join(t.TempDir(), "fake.json")
	h.provider.Path = statePath
	up, srv := anthropicfake.New(t)
	h.deps.Env = append(filterEnv(h.deps.Env, "ANTHROPIC_API_KEY"), "ANTHROPIC_API_KEY="+plantedKey)
	env := map[string]string{runner.BudgetModeEnv: "enforce", runner.MaxRunUSDEnv: "50"}
	spend, err := runner.SpendFromEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Spend, h.deps.GatewayUpstream = spend, srv.URL
	logs := &lockedBuf{}
	h.deps.Log = slog.New(slog.NewTextHandler(logs, nil))
	g := &gw{harness: h, fake: up, logs: logs}
	wireRoutes(t, g, []string{armFamily}, "", nil, "acme/app")
	p := &armProvider{auditProvider: &auditProvider{Provider: h.provider, t: t, store: h.store}, roToken: "ro-token"}
	h.deps.OpenProvider = gitprov.Static(p)
	h.deps.RetryDelay = time.Millisecond

	first, err := g.run(t, commitOnly("feature"), review("ship", 0))
	if err != nil || first.PR == nil || first.PR.Number != 1 || first.PushedHead == "" {
		t.Fatalf("first run: rec = %+v, err = %v", first, err)
	}
	return g, &fuHarness{harness: h, statePath: statePath, first: first}
}

// armFollowup stores a challenger arm's task as a follow-up of PR 1, as the
// follow-up harness's own followUp does, with this task's ab block.
func (h *fuHarness) armFollowup(t *testing.T, id, text string, ab *task.AB) {
	t.Helper()
	// The project layer is the harness's own — the arm's ab: block with the
	// models this installation prices a run by (armLayer, testutil.MergePins,
	// S1): it is the same layer for every run of the project, and a follow-up
	// carries it as the first run did.
	spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: h.first.Workflow,
		Task: text, Branch: "fugaro/" + runID, PR: 1, PreviousRun: runID, AB: ab,
		ProjectLayer: h.layer}
	store := runstore.Open(h.bucket, repoSlug, id)
	if err := store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	h.store, h.deps.Store = store, store
	for _, dir := range []string{h.deps.WorkDir, h.deps.StateDir} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	h.deps.Env = append(filterEnv(h.deps.Env, "HOME"), "HOME="+t.TempDir())
	h.agent = &scriptedAgent{t: t}
	h.deps.Agent = h.agent
}

// TestShadowFollowupHaltWritesNoStatus: a governance halt of a challenger arm
// that is a follow-up writes nothing on the pull request its task names. The
// halt path reaches the status write without a pull request of the arm's own
// — a follow-up's bootstrap records one — so the guard belongs at the write
// itself, as it is for a push, a draft and the early draft.
func TestShadowFollowupHaltWritesNoStatus(t *testing.T) {
	g, fu := armFollowupHarness(t, armFollowCfg(t))
	fu.armFollowup(t, followID, "Please rename the helper to fooBar.",
		&task.AB{PairID: "pair-" + followID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
			Challenger: challengerModel, ChallengerSource: task.ABChallengerOwner})

	runner.ResetStageHook(t)
	if err := runner.SetStageHook(runner.StageFuncs{
		Timeout: func(runner.StageView) time.Duration { return 300 * time.Millisecond },
		TimedOut: func(runner.StageView) runner.StageDecision {
			return runner.StageDecision{Halt: true, Reason: runstore.HaltStageBudget, Detail: "time"}
		},
		Stopped: noStageDecision,
		Before:  noStageDecision,
	}); err != nil {
		t.Fatal(err)
	}
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "wip")
		<-ctx.Done()
		return agent.Result{}, ctx.Err()
	}

	pubs := func() []string { return publishes(g.harness) }
	before := len(pubs())
	rec, err := g.run(t, long)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusHalted || rec.Halt == nil {
		t.Fatalf("record = %+v, want a halt", rec)
	}
	if rec.Checkpoint == nil {
		t.Fatal("the halt did not go through the governance path, so nothing wrote a status section")
	}
	if rec.AB == nil || rec.AB.Arm != task.ABArmChallenger {
		t.Fatalf("the follow-up did not run as the arm it was given: %+v", rec.AB)
	}
	if rec.PR == nil || rec.PR.Number != 1 {
		t.Fatalf("the follow-up recorded no pull request: %+v", rec.PR)
	}
	if got := pubs(); len(got) != before {
		t.Fatalf("a halted challenger follow-up called the provider: %v", got[before:])
	}
}

// TestShadowReviewRunPostsNothing: a review run's whole output is the comment
// it writes on the pull requests it reviews, so a task that is both a review
// run and a challenger arm could keep its promise only by doing nothing. It
// is refused at bootstrap, before the provider is opened, and the pull request
// it names is never written to (D554).
//
// Mutation (drop the review-run refusal in readArm): the challenger posts its
// verdict on PR 7 and this test fails.
func TestShadowReviewRunPostsNothing(t *testing.T) {
	spec := reviewTaskSpec("reviewonly", reviewOnlyYAML, 7)
	spec.AB = armTask(challengerModel).AB
	g, _ := armGWSpec(t, armCfg(t), "50", spec, armLayer)
	pushReviewBranch(t, g.harness, "feature", func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"other.txt": "x\n"})
	})
	addPR(g.harness, 7, "feature", "")
	rec, _ := g.run(t, review("changes", 1))
	if got := publishes(g.harness); len(got) != 0 {
		t.Fatalf("a challenger review run wrote to the forge: %v", got)
	}
	if c := g.harness.provider.State.PRs[0].Comments; len(c) != 0 {
		t.Fatalf("a challenger review run commented on PR 7: %q", c)
	}
	refusedArm(t, rec)
}

// TestShadowNeverCheckpoints: checkpoints push mid-stage through a path of
// their own (pushCheckpoint), not through pushBranch, so the arm's one gate
// on it is checkpointsOn: a challenger with checkpoints configured starts no
// checkpointer and pushes nothing, however long its stage holds a commit.
//
// Mutation (drop !r.shadow from checkpointsOn): a checkpointer runs during
// the challenger's stage, the settled tip is pushed, and this test fails.
func TestShadowNeverCheckpoints(t *testing.T) {
	tick := runner.DriveCheckpoints(t)
	cfg := strings.Replace(armPRCfg(t, 2, ", early_draft: false"), "total: 5m", "total: 1h", 1)
	g, _ := armGW(t, cfg, "50", challengerModel, armLayer)
	c := newClock()
	g.harness.deps.Now = c.Now
	pushes := countPushes(t, g.harness)
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		commitWIP(t, req, "wip")
		if n := runner.CheckpointersRunning(); n != 0 {
			t.Errorf("%d checkpoint goroutine(s) during a challenger's stage, want none", n)
			tick()
			c.advance(runner.CheckpointMinGap)
			tick()
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, long, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if n := pushes(); n != 0 {
		t.Fatalf("the remote accepted %d push(es) from a challenger with checkpoints on", n)
	}
	if remoteHasBranch(t, g.harness) {
		t.Fatal("the run branch reached the remote")
	}
}

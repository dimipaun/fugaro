package runner_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// accountA and accountB are the two named Claude accounts a walk test's
// published policy admits for the fixture repository, in the order `fugaro
// accounts ls` prints them: the unsuffixed default first, then the sorted
// names.
const (
	accountA = "team-a"
	accountB = "team-b"
)

// autoNode is the published policy a walk test runs against: A2's accounts
// block (account name → the repositories that account's token may be used by,
// projectpolicy.DeriveOwnAccounts) for the fixture repository, and the switch
// that lets Fugaro choose an account for the owner. An absent switch, or one
// that is not a JSON true, is what every installation publishes today and what
// D875 ships. The node carries no profiles: the local run this harness drives
// reaches no project job, so §11.3's stage scope has nothing to narrow here,
// and the review-class half of it is pinned in its own test.
func autoNode(t *testing.T, auto string, names ...string) string {
	t.Helper()
	block := map[string]any{}
	for _, name := range names {
		block[name] = map[string]any{"allow_repos": []string{"github/acme/app"}}
	}
	doc := map[string]any{"version": projectpolicy.Version, "accounts": block, "allow_repos": []string{"github/acme/app"}, "job_shapes": policyJobShapes()}
	if auto != "" {
		doc["claude_account_auto"] = json.RawMessage(auto)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// policyJobShapes is the profile block every walk test's node carries: the
// fixture run is in a profile job (J5d-a), and a policy that defines no profile
// computes no profile job for it to be placed in.
func policyJobShapes() map[string]any {
	return map[string]any{
		projectpolicy.DefaultJobShapeName: json.RawMessage(`{"provider":"github",` + profileShape + `}`),
	}
}

// autoRun is a local OAuth run against a published policy node: the world the
// walk is observable in end to end, because a local run is in no Cloud Run job
// and no container holds an account's token for it, so the account a stage is
// served by is the run's own choice. A cloud run is the other half and its own
// test: there the account is mounted into the job before the run starts, and a
// choice that is not that account is the refusal A7 writes.
//
// It is the only OAuth run left (RA11, D3762): a cloud run's file has its
// auth dropped on every ref, so its model path is the routing table's and
// it names no account of its own at all — the walk is an OAuth run's, and the
// exec hold is what keeps one. The backend fixture above builds a job run for
// the identity claim and hands it the credentials service's address; a local
// run has neither — it holds its own account's token and reads the owner's
// policy node off the budget database, which is the local run the harness's own
// fixture is.
func autoRun(t *testing.T, node string) *bk {
	t.Helper()
	b := oauthBK(t, "off")
	b.gw.deps.Local = true
	b.gw.deps.Execution = ""
	// cloneHost moved the bare repository; a local run clones Deps.Remote.
	b.gw.deps.Remote = b.remote
	b.noTicket()
	b.gw.deps.Env = filterEnv(filterEnv(b.gw.deps.Env, runner.CredentialsServiceURLEnv), runner.MetadataHostEnv)
	b.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	b.db.Set(projectpolicy.PathShared(), json.RawMessage(node))
	return b
}

// autoNodeAdmitting is autoNode with each account's own allow_repos written
// out: the floor every rung of the chain stands on, asked again by the walk
// because the walk chooses after the launch.
func autoNodeAdmitting(t *testing.T, auto string, repos map[string][]string) string {
	t.Helper()
	block := map[string]any{}
	for name, list := range repos {
		block[name] = map[string]any{"allow_repos": list}
	}
	doc := map[string]any{"version": projectpolicy.Version, "accounts": block, "allow_repos": []string{"github/acme/app"}, "job_shapes": policyJobShapes()}
	if auto != "" {
		doc["claude_account_auto"] = json.RawMessage(auto)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// autoRunExplicit is autoRun with the run's own account named: §11.2's rung 3,
// above the walk's rung 5. The account reaches the run as the task's --token
// (spec.OAuthToken), which is where every explicit account reaches it now that
// the committed agent.oauth_token is dropped from the file on every ref
// (RA11, D3762) — the run's own credential is one account's, mounted for a job
// and held in the process environment for a local run.
func autoRunExplicit(t *testing.T, node, account string) *bk {
	t.Helper()
	b := autoRun(t, node)
	spec, err := b.store.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.OAuthToken = account
	b.setSpec(t, spec)
	return b
}

// exhaustedOnce is the interrupted stage a walk test drives, with the reset
// the answer names inside the fixture workflow's own timeout (total 5m,
// reserve 30s).
func exhaustedOnce(t *testing.T, handle func() *runner.RunHandle) step {
	t.Helper()
	return withSession(exhaustedStage(t, handle, time.Now().Add(3*time.Minute)), "", "interrupted\n")
}

// doneThenExhausted is exhaustedStage's other ending: the stage's work was
// finished when the credential service's answer arrived, so the answer ends
// nothing — the runner does not resume a stage that already has a result — and
// the account that served it served all of it.
func doneThenExhausted(t *testing.T, handle func() *runner.RunHandle, reset time.Time, work step) step {
	t.Helper()
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := work(t, ctx, req)
		if err != nil {
			return res, err
		}
		handle().NoteExhausted(reset)
		<-ctx.Done()
		return res, nil
	}
}

// TestAutoOffMeansExplicitOnly is D875 (§11.4): the switch is off by default
// and off means the run is served by the account the §11.2 chain named and
// nothing else. The walk changes nothing at all about such a run, and an owner
// who is happy with one account never meets it.
func TestAutoOffMeansExplicitOnly(t *testing.T) {
	cases := []struct {
		name string
		node func(*testing.T) string
	}{
		{"the policy carries no switch", func(t *testing.T) string { return autoNode(t, "", accountA, accountB) }},
		{"the policy switches it off", func(t *testing.T) string { return autoNode(t, "false", accountA, accountB) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := autoRun(t, c.node(t))
			handle := watchRun(t)
			runner.SetCredsWait(t, func(context.Context, time.Duration) error { return nil })
			rec, err := h.run(t, exhaustedOnce(t, handle), implement("feature"), review("ship", 0))
			if err != nil || rec.Status != runstore.StatusSucceeded {
				t.Fatalf("rec = %+v, err = %v", rec, err)
			}
			if n := len(h.agent.calls); n != 3 {
				t.Errorf("%d agent calls; want the interrupted stage waited for and resumed, and the review", n)
			}
			if logs := h.logs.String(); strings.Contains(logs, "account failover") {
				t.Errorf("a run whose owner switched the walk off failed over anyway:\n%s", logs)
			}
			if len(rec.StageAccounts) != 0 {
				t.Errorf("stage_accounts = %+v; want nothing recorded when no account was chosen", rec.StageAccounts)
			}
		})
	}

	t.Run("an explicit account is chosen above the walk", func(t *testing.T) {
		h := autoRunExplicit(t, autoNode(t, "true", accountA, accountB), accountA)
		handle := watchRun(t)
		runner.SetCredsWait(t, func(context.Context, time.Duration) error { return nil })
		rec, err := h.run(t, exhaustedOnce(t, handle), implement("feature"), review("ship", 0))
		if err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		if logs := h.logs.String(); strings.Contains(logs, "account failover") {
			t.Errorf("a run that named its own account was moved off it:\n%s", logs)
		}
		if len(rec.StageAccounts) != 0 {
			t.Errorf("stage_accounts = %+v; want nothing recorded for a run that named its own account", rec.StageAccounts)
		}
	})
}

// oauthWall is the CLI's own sentence about a spent allowance, the shape B5's
// classifier reads (runner.go, oauthLimitPhrases). It carries a reset instant
// and no token, and it is the output a stage says, never a credential.
const oauthWall = "Claude AI usage limit reached|1760000000"

// cannedStage is one stage's own output as the agent reads it: a stream-json
// line, parsed by agent.ParseStream — the one reader of the stream there is
// (internal/agent/stream.go) — so what advances the walk in these tests is the
// event Claude Code's stream carries, and not a Result built by hand that could
// pass with the event's own shape misspelled.
func cannedStage(t *testing.T, text string, isError bool) agent.Result {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		// The shape a refused call arrives in: the error flag set on a result
		// event whose subtype says "success".
		"type": "result", "subtype": "success", "is_error": isError,
		"result": text, "session_id": agent.NewSessionID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	res, found, err := agent.ParseStream(strings.NewReader(string(line)+"\n"), nil)
	if err != nil || !found {
		t.Fatalf("the canned stage output did not parse: %v (found=%v)", err, found)
	}
	return res
}

// sayingStage is base's work reported by a stage that said text in its result
// event: the harness's stand-in for what a stage's own output carries when a
// call was refused. The stage's cost and structured output stay base's.
func sayingStage(base step, text string, isError bool) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := base(t, ctx, req)
		if err != nil {
			return res, err
		}
		out := cannedStage(t, text, isError)
		out.CostUSD, out.Structured = res.CostUSD, res.Structured
		return out, nil
	}
}

// TestAutoNeverWalksOnATextThatIsNotTheAllowance is the closed half of A7b's
// gate, end to end: the walk stays where it is for every stage output that is
// not the account's own allowance. A stage that failed carries on failing the
// way it does today, with B5's reason, and a stage that said the allowance's
// own words but reported no error — a repository or a task that is about usage
// limits — carries the run on to its review, because a stage that succeeded is
// nothing for the walk to move.
func TestAutoNeverWalksOnATextThatIsNotTheAllowance(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		isError bool
		onward  bool // the stage did not fail, so the run reaches its review
	}{
		{"the allowance's words in a stage that succeeded", oauthWall, false, true},
		{"a repository's own rate limit", "the test command hit a rate limit and backed off", true, false},
		{"a resource limit", "the build failed: disk usage limit reached", true, false},
		{"an ordinary API refusal", `API Error: 500 {"type":"error","error":{"type":"api_error"}}`, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := autoRun(t, autoNode(t, "true", accountA, accountB))
			steps := []step{sayingStage(implement("feature"), c.text, c.isError)}
			if c.onward {
				steps = append(steps, review("ship", 0))
			}
			rec, err := h.run(t, steps...)
			if err != nil {
				t.Fatal(err)
			}
			logs := h.logs.String()
			for _, moved := range []string{"account failover", "subscription usage limit ended this attempt"} {
				if strings.Contains(logs, moved) {
					t.Errorf("the walk moved on a stage output that is not the account's own allowance (%q):\n%s", moved, logs)
				}
			}
			if c.onward {
				if rec.Status != runstore.StatusSucceeded {
					t.Errorf("rec = %+v; want the run carried on: the stage that said the words succeeded", rec)
				}
				return
			}
			if rec.Status != runstore.StatusFailed || rec.Reason == "" {
				t.Errorf("rec = %+v; want the ordinary failed stage it has always been, with its reason recorded", rec)
			}
		})
	}
}

// TestAutoLeavesADormantOrExplicitRunOnTheAccountThatAnswered is D875 (§11.4)
// and §11.2's chain, asked of A7b's signal: the account's own allowance moves
// no run whose owner has not switched the walk on, and none that named its own
// account. Each stops on the account whose allowance was spent, with B5's
// reason naming it, and writes neither a failover line nor a stage_accounts
// entry — the attempt is the only one the stage ever makes.
func TestAutoLeavesADormantOrExplicitRunOnTheAccountThatAnswered(t *testing.T) {
	cases := []struct {
		name string
		run  func(*testing.T) *bk
	}{
		{"the policy carries no switch", func(t *testing.T) *bk { return autoRun(t, autoNode(t, "", accountA, accountB)) }},
		{"the policy switches it off", func(t *testing.T) *bk { return autoRun(t, autoNode(t, "false", accountA, accountB)) }},
		{"the run named its own account", func(t *testing.T) *bk {
			return autoRunExplicit(t, autoNode(t, "true", accountA, accountB), accountA)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := c.run(t)
			rec, err := h.run(t, sayingStage(implement("feature"), oauthWall, true))
			if err != nil {
				t.Fatal(err)
			}
			logs := h.logs.String()
			for _, moved := range []string{"account failover", "subscription usage limit ended this attempt"} {
				if strings.Contains(logs, moved) {
					t.Errorf("a run the walk does not apply to moved anyway (%q):\n%s", moved, logs)
				}
			}
			if rec.Status != runstore.StatusFailed || !strings.Contains(rec.Reason, "subscription usage limit was reached") {
				t.Errorf("rec = %+v; want B5's named reason: no walk applies, so the stage is the failed one it has always been", rec)
			}
			if len(rec.StageAccounts) != 0 {
				t.Errorf("stage_accounts = %+v; want nothing recorded: no account was chosen for this run", rec.StageAccounts)
			}
			if n := len(h.agent.calls); n != 1 {
				t.Errorf("%d agent calls; want the one attempt, with no retry on a walk that does not apply", n)
			}
		})
	}
}

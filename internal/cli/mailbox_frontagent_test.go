package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/mailbox"
)

// The parity test for P5.4.5's port of `shared/front-agent`.
//
// It is here, in the CLI, rather than beside the port, because the plan's
// verification command for this task is `go test ./internal/cli -run Mailbox`,
// and a test that no one's command runs is a test that does not hold a port to
// anything. The vectors are that module's own contract: it declares this task as
// its Go reader, and every case here is a call the module itself answered before
// it wrote the file (`vectors.generate.mjs` asserts each against the live
// module).
//
// Nothing is re-derived on this side: the case's answer is compared field by
// field with the answer the port produces, and the constants travel with the
// cases so the Go side reads no second set.

type frontAgentVectors struct {
	Format    string                       `json:"format"`
	Reader    string                       `json:"reader"`
	Roles     []string                     `json:"roles"`
	Constants frontAgentVectorConstants    `json:"constants"`
	Cases     []map[string]json.RawMessage `json:"cases"`
}

type frontAgentVectorConstants struct {
	TTLMs             int64    `json:"ttl_ms"`
	MinTTLMs          int64    `json:"min_ttl_ms"`
	MaxTTLMs          int64    `json:"max_ttl_ms"`
	MaxTurns          int      `json:"max_turns"`
	MaxBrief          int      `json:"max_brief"`
	IDMax             int      `json:"id_max"`
	TextMax           int      `json:"text_max"`
	RepoMax           int      `json:"repo_max"`
	ModeMax           int      `json:"mode_max"`
	SpokenTitleMax    int      `json:"spoken_title_max"`
	TimeMax           int64    `json:"time_max"`
	CostlyModes       []string `json:"costly_modes"`
	BiometricOnCostly bool     `json:"biometric_on_costly"`
}

func readFrontAgentVectors(t *testing.T) frontAgentVectors {
	t.Helper()
	path := filepath.Join("..", "..", "shared", "front-agent", "vectors.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	// Not strictly decoded: the file belongs to the module, and a key it grows
	// that this reader does not need is not this reader's to refuse.
	var vectors frontAgentVectors
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return vectors
}

// TestMailboxFrontAgentVectorsParityWithShared replays every accept-and-refuse
// case of `shared/front-agent/vectors.json` through the Go port and compares the
// answer with the module's own, key by key. A refusal is compared on its code
// and its field, an accept on every value it reports.
func TestMailboxFrontAgentVectorsParityWithShared(t *testing.T) {
	vectors := readFrontAgentVectors(t)
	if len(vectors.Cases) == 0 {
		t.Fatal("the vectors carry no cases, so this test would pass vacuously")
	}

	// The constants travel with the cases, and the two ends must not disagree
	// about one: a bound read from a second place is a bound that drifts.
	constants := vectors.Constants
	for _, bound := range []struct {
		name string
		got  int64
		want int64
	}{
		{"ttl_ms", mailbox.FrontAgentDefaultTTLMs, constants.TTLMs},
		{"min_ttl_ms", mailbox.FrontAgentMinTTLMs, constants.MinTTLMs},
		{"max_ttl_ms", mailbox.FrontAgentMaxTTLMs, constants.MaxTTLMs},
		{"max_turns", int64(mailbox.FrontAgentDefaultMaxTurns), int64(constants.MaxTurns)},
		{"max_brief", int64(mailbox.FrontAgentDefaultMaxBrief), int64(constants.MaxBrief)},
		{"id_max", int64(mailbox.FrontAgentIDMax), int64(constants.IDMax)},
		{"text_max", int64(mailbox.FrontAgentTextMax), int64(constants.TextMax)},
		{"repo_max", int64(mailbox.FrontAgentRepoMax), int64(constants.RepoMax)},
		{"mode_max", int64(mailbox.FrontAgentModeMax), int64(constants.ModeMax)},
		{"spoken_title_max", int64(mailbox.FrontAgentSpokenTitleMax), int64(constants.SpokenTitleMax)},
		{"time_max", mailbox.FrontAgentTimeMax, constants.TimeMax},
	} {
		if bound.got != bound.want {
			t.Errorf("%s: the port says %d, the vectors say %d", bound.name, bound.got, bound.want)
		}
	}
	if !reflect.DeepEqual(mailbox.FrontAgentDefaultCostlyModes, constants.CostlyModes) {
		t.Errorf("costly_modes: the port says %v, the vectors say %v", mailbox.FrontAgentDefaultCostlyModes, constants.CostlyModes)
	}
	if mailbox.FrontAgentDefaultBiometricOnCostly != constants.BiometricOnCostly {
		t.Errorf("biometric_on_costly: the port says %v, the vectors say %v", mailbox.FrontAgentDefaultBiometricOnCostly, constants.BiometricOnCostly)
	}
	if !reflect.DeepEqual(vectors.Roles, []string{mailbox.FrontAgentRolePerson, mailbox.FrontAgentRoleAgent}) {
		t.Errorf("roles: the vectors say %v, the port says [%s %s]", vectors.Roles, mailbox.FrontAgentRolePerson, mailbox.FrontAgentRoleAgent)
	}
	if vectors.Reader == "" {
		t.Error("the vectors declare no reader: this test exists because that reader is this port")
	}

	for _, one := range vectors.Cases {
		t.Run(caseName(one["name"]), func(t *testing.T) {
			call := map[string]json.RawMessage{}
			for _, field := range []string{"transcript", "reply", "now", "options"} {
				if raw, held := one[field]; held {
					call[field] = raw
				}
			}
			document, err := json.Marshal(call)
			if err != nil {
				t.Fatalf("build the call: %v", err)
			}
			answer := mailbox.FrontAgentTurn(document)
			got := map[string]any{}
			encoded, err := json.Marshal(answer)
			if err != nil {
				t.Fatalf("marshal the answer: %v", err)
			}
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatalf("decode the answer: %v", err)
			}

			var expect map[string]any
			if err := json.Unmarshal(one["expect"], &expect); err != nil {
				t.Fatalf("decode the case's expect: %v", err)
			}
			if len(expect) == 0 {
				t.Fatal("the case carries no expect")
			}
			// Only the keys the vectors state are compared: the module's answer
			// carries the transcript too, and a transcript is not an answer.
			for key, want := range expect {
				have, held := got[key]
				if !held {
					t.Errorf("%s: the port answers no %s (want %v)", key, key, want)
					continue
				}
				if !reflect.DeepEqual(have, want) {
					t.Errorf("%s: the port answers %v, the module answers %v", key, have, want)
				}
			}
			// An accept carries a field the case does not state (the transcript
			// is the only one), so what is checked the other way is that a
			// refusal carries nothing else at all.
			if ok, _ := expect["ok"].(bool); !ok {
				for key := range got {
					if _, stated := expect[key]; !stated {
						t.Errorf("the refusal carries %s as well, and a refusal is {ok, code, field}", key)
					}
				}
			}
		})
	}
}

func caseName(raw json.RawMessage) string {
	var name string
	_ = json.Unmarshal(raw, &name)
	if name == "" {
		return "an unnamed case"
	}
	return name
}

// The host's own tests: the front agent behind the consumer this file's command
// runs (P5.4.5). The port above is that conversation's decision; what is below
// is where its credential comes from, what a turn without one says, and where a
// turn stops.

// frontAgentTurnText is what the person says in the tests below: a turn the
// conversation reads as shaping, so the model is asked and nothing is
// authorised.
const frontAgentTurnText = "plan the docs refactor"

// frontAgentModel replaces the session's model call with a recorder. No test
// here has an installation, and one that let the call through would be a test
// about `claude -p` rather than about this host.
func frontAgentModel(t *testing.T, answer func(agent.Request) (agent.Result, error)) *[]agent.Request {
	t.Helper()
	calls := &[]agent.Request{}
	prev := mailboxFrontAgentRun
	mailboxFrontAgentRun = func(_ context.Context, req agent.Request) (agent.Result, error) {
		*calls = append(*calls, req)
		return answer(req)
	}
	t.Cleanup(func() { mailboxFrontAgentRun = prev })
	return calls
}

// frontAgentTurns is the whole conversation's model: a reply that shapes a brief
// on the first turn and the same words after that.
func frontAgentTurns(t *testing.T, brief string) *[]agent.Request {
	t.Helper()
	return frontAgentModel(t, func(agent.Request) (agent.Result, error) {
		text, err := json.Marshal(map[string]any{"text": "here is what I have", "brief": brief})
		if err != nil {
			t.Fatalf("build the session's answer: %v", err)
		}
		return agent.Result{Text: string(text)}, nil
	})
}

// frontAgentCredentialOf replaces the credential seam and answers how many times
// it was asked: a credential resolved once and kept would be one this process
// holds between turns.
func frontAgentCredentialOf(t *testing.T, value string, err error) *int {
	t.Helper()
	asked := 0
	prev := mailboxFrontAgentCredential
	mailboxFrontAgentCredential = func(context.Context, *mailboxConsumer, mailboxPairing) (string, error) {
		asked++
		return value, err
	}
	t.Cleanup(func() { mailboxFrontAgentCredential = prev })
	return &asked
}

// frontAgentRepoIs pins the repository the conversation is about, which the
// command reads out of the checkout it runs in and no test has.
func frontAgentRepoIs(t *testing.T, repo string) {
	t.Helper()
	prev := mailboxFrontAgentRepo
	mailboxFrontAgentRepo = func(context.Context) *mailbox.FrontAgentTarget {
		if repo == "" {
			return nil
		}
		return &mailbox.FrontAgentTarget{Repo: repo}
	}
	t.Cleanup(func() { mailboxFrontAgentRepo = prev })
}

// frontAgentSpoke is one agent-addressed message: free text that names the front
// agent, which is D161's `agent` field and nothing else.
func (f *mailboxFixture) frontAgentSpoke(t *testing.T, id, text string, at int64) {
	t.Helper()
	f.writeRecord(t, id, map[string]any{"text": text, "agent": mailboxFrontAgentID}, at, mailboxKeyMaterial)
}

// frontAgentReply is the sentence this machine wrote into the outbox for a
// message, read back out of the store rather than out of the pass document —
// which is what the phone would read.
func frontAgentReply(t *testing.T, f *mailboxFixture, id string) string {
	t.Helper()
	outbox, ok := f.db.Value("mailbox/" + mailboxUID + "/outbox").(map[string]any)
	if !ok {
		t.Fatalf("no outbox was written for %s", id)
	}
	reply, ok := outbox[mailbox.ReplyID(id)].(map[string]any)
	if !ok {
		t.Fatalf("the outbox holds no reply to %s: %v", id, outbox)
	}
	text, _ := reply["text"].(string)
	return text
}

// TestMailboxFrontAgentHoldsNoModelCredential is the task's first clause: the
// front agent's process holds no model credential of its own. The credential is
// the credentials service's (§4.4's candidate (A)) and this process has none: the
// seam it would resolve one through answers an error, so a turn with no
// installation spends nothing, and what the model does receive is handed to the
// child's environment for the length of one call and kept nowhere.
func TestMailboxFrontAgentHoldsNoModelCredential(t *testing.T) {
	// The seam this installation ships: there is no credential in this process
	// to give, because the credentials service serves no caller that is not a
	// run yet.
	if _, err := mailboxFrontAgentCredential(context.Background(), nil, mailboxPairing{}); err == nil {
		t.Fatal("the shipped credential seam answered a credential: this process must hold none of its own")
	}

	f := newMailboxFixture(t, "")
	f.frontAgentSpoke(t, "msg-1", frontAgentTurnText, mailboxNowMs())
	frontAgentRepoIs(t, "dimipaun/fugaro")
	const sentinel = "not-a-real-credential"
	asked := frontAgentCredentialOf(t, sentinel, nil)
	calls := frontAgentTurns(t, "# Task: docs refactor\nMove the guide.")

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-credential")
	if _, err := c.pass(ctx, c.pairings[0]); err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("the session ran %d times, want 1", len(*calls))
	}
	// The one place it travels is the child's environment, for this call: the
	// prompt, the session and the schema carry it nowhere, and neither does
	// anything this process keeps.
	request := (*calls)[0]
	for _, field := range []string{request.Prompt, request.SessionID, request.AppendSystemPrompt, request.JSONSchema} {
		if strings.Contains(field, sentinel) {
			t.Fatalf("the credential travelled outside the child's environment: %q", field)
		}
	}
	if !slices.Contains(request.Env, mailboxFrontAgentModelCredentialVar+"="+sentinel) {
		t.Fatalf("the child was not handed the credential in %s: %v", mailboxFrontAgentModelCredentialVar, request.Env)
	}
	if *asked != 1 {
		t.Fatalf("the credential was resolved %d times for one turn, want once", *asked)
	}
	if strings.Contains(frontAgentReply(t, f, "msg-1"), sentinel) {
		t.Fatal("the reply carries the credential")
	}
	for key, session := range c.frontAgents {
		if strings.Contains(fmt.Sprintf("%#v", session), sentinel) {
			t.Fatalf("the host kept the credential in the session for %s", key)
		}
	}
}

// TestMailboxFrontAgentTurnWithoutAModel is the task's second clause: a turn
// with no model reachable fails with one line that names the fix, and it hangs
// on nothing. The model call is never attempted — there is no credential to run
// it under — so the turn costs nothing and is owed again rather than waited on.
func TestMailboxFrontAgentTurnWithoutAModel(t *testing.T) {
	f := newMailboxFixture(t, "")
	f.frontAgentSpoke(t, "msg-1", frontAgentTurnText, mailboxNowMs())
	frontAgentRepoIs(t, "dimipaun/fugaro")
	calls := frontAgentModel(t, func(agent.Request) (agent.Result, error) {
		t.Fatal("the model was asked without a credential")
		return agent.Result{}, nil
	})

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-nomodel")
	pass, err := c.pass(ctx, c.pairings[0])
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("the session ran %d times with no credential, want 0", len(*calls))
	}
	if len(pass.refused) != 1 || pass.refused[0].Code != string(mailboxCodeFrontAgentNoModel) {
		t.Fatalf("refused = %v, want one %q", pass.refused, mailboxCodeFrontAgentNoModel)
	}
	said := frontAgentReply(t, f, "msg-1")
	if said != mailboxFrontAgentNoModelReply {
		t.Fatalf("the turn was answered %q, want %q", said, mailboxFrontAgentNoModelReply)
	}
	// One line, short enough to read, and it names what is missing rather than
	// asking anything: the no-prompt policy has a turn fail with a sentence.
	if strings.ContainsAny(said, "\r\n") {
		t.Fatalf("the turn's sentence is not one line: %q", said)
	}
	if len([]rune(said)) > 140 {
		t.Fatalf("the turn's sentence is %d characters, want at most 140: %q", len([]rune(said)), said)
	}
	if !strings.Contains(said, "credentials service") {
		t.Fatalf("the turn's sentence does not name the fix: %q", said)
	}
	if strings.HasSuffix(strings.TrimSpace(said), "?") {
		t.Fatal("the turn's sentence asks a question, and nothing here waits for an answer")
	}
}

// TestMailboxFrontAgentGoStartsNoRun is the task's third clause: a go authorises
// one launch and starts nothing. It is where this file stops — the handoff,
// P6.7's re-validation and the action id as an idempotency key are P5.4.6's —
// so the pass records the authorisation and the orchestrator's channel and the
// cancel path are both untouched.
func TestMailboxFrontAgentGoStartsNoRun(t *testing.T) {
	f := newMailboxFixture(t, "")
	offers := f.offers(t)
	cancels := f.cancels(t)
	now := mailboxNowMs()
	f.frontAgentSpoke(t, "msg-1", frontAgentTurnText, now)
	f.frontAgentSpoke(t, "msg-2", "Fugaro, confirm", now+1)
	frontAgentRepoIs(t, "dimipaun/fugaro")
	frontAgentCredentialOf(t, "not-a-real-credential", nil)
	calls := frontAgentTurns(t, "# Task: docs refactor\nMove the guide.")

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-go")
	pass, err := c.pass(ctx, c.pairings[0])
	if err != nil {
		t.Fatalf("pass: %v", err)
	}

	// The first turn shaped: the read-back is the sentence the go is asked
	// against, and it is spoken the moment the conversation stands at ready.
	shaped := frontAgentReply(t, f, "msg-1")
	const readBack = `Start in dimipaun/fugaro (pro mode): "docs refactor". Say "Fugaro, confirm" to confirm.`
	if !strings.Contains(shaped, readBack) {
		t.Fatalf("the shaped turn was answered %q, want the read-back %q in it (refused: %v)", shaped, readBack, pass.refused)
	}

	// The go was read by the conversation and never by the model: the phase
	// rule and the phrase are the turn's own, so a go spends no session turn.
	if len(*calls) != 1 {
		t.Fatalf("the session ran %d times, want 1: a go never reaches the model", len(*calls))
	}
	if len(pass.acted) != 1 {
		t.Fatalf("acted = %v, want the one launch the go authorised", pass.acted)
	}
	authorised := pass.acted[0]
	if authorised.Kind != mailboxKindAction || authorised.Outcome != mailboxOutcomeAuthorised || authorised.ID == "" {
		t.Fatalf("acted[0] = %+v, want one action record authorised", authorised)
	}
	if said := frontAgentReply(t, f, "msg-2"); said != mailboxFrontAgentNoLaunchReply {
		t.Fatalf("the go was answered %q, want %q", said, mailboxFrontAgentNoLaunchReply)
	}
	if len(*offers) != 0 {
		t.Fatalf("the go handed %d messages to the orchestrator, want none", len(*offers))
	}
	if len(*cancels) != 0 {
		t.Fatalf("the go cancelled %v, want nothing", *cancels)
	}
	if pass.verdict.duplicates != 0 || pass.verdict.delivered != 0 {
		t.Fatalf("verdict = %+v, want nothing delivered and nothing duplicated", pass.verdict)
	}
	// The conversation is over at the go — every turn after it is
	// `conversation-closed` — so the host keeps neither the session nor the
	// transcript, and the brief the go authorised is the part that outlives it.
	if len(c.frontAgents) != 0 {
		t.Fatalf("the host kept %d conversation(s) after the go: %v", len(c.frontAgents), c.frontAgents)
	}
}

// TestMailboxFrontAgentReadsItsOwnTurnBeforeTheFence: M6's fence refuses
// destructive free text (D128), and the conversation's own channel is read
// before it, because what the fence keeps out is words meant for the
// orchestrator. An app command addressed to the front agent is still refused —
// by the conversation, with the module's own code, and without reaching the
// cancel path — and a destructive sentence that names no agent is refused by
// the fence exactly as it was.
func TestMailboxFrontAgentReadsItsOwnTurnBeforeTheFence(t *testing.T) {
	f := newMailboxFixture(t, "")
	cancels := f.cancels(t)
	now := mailboxNowMs()
	f.frontAgentSpoke(t, "msg-1", "Fugaro, list projects", now)
	f.writeFreeText(t, "msg-2", "confirm", now+1)
	frontAgentRepoIs(t, "dimipaun/fugaro")
	frontAgentCredentialOf(t, "not-a-real-credential", nil)
	calls := frontAgentTurns(t, "# Task: docs refactor\nMove the guide.")

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-fence")
	pass, err := c.pass(ctx, c.pairings[0])
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(pass.refused) != 2 {
		t.Fatalf("refused = %v, want two", pass.refused)
	}
	if got := pass.refused[0].Code; got != "not-agent-text" {
		t.Fatalf("the app command was refused %q, want the conversation's own not-agent-text", got)
	}
	if got := pass.refused[1].Code; got != string(mailboxCodeActionRefused) {
		t.Fatalf("a destructive sentence naming no agent was refused %q, want %q", got, mailboxCodeActionRefused)
	}
	if len(*cancels) != 0 {
		t.Fatalf("an app command addressed to the conversation reached the cancel path: %v", *cancels)
	}
	if len(*calls) != 0 {
		t.Fatalf("the session ran %d times for refused turns, want 0", len(*calls))
	}
}

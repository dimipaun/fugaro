package cli

//fugaro:labels mailbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/task"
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

// launches replaces this CLI's own launch path with a recorder, and answers run
// id: the path itself opens the operator's cloud — a backend, a runs bucket and
// a job — which no test here has.
func (f *mailboxFixture) launches(t *testing.T, run string) *[]mailboxBrief {
	t.Helper()
	launched := &[]mailboxBrief{}
	prev := mailboxLaunchBrief
	mailboxLaunchBrief = func(_ context.Context, _ *mailboxConsumer, b mailboxBrief) (string, error) {
		*launched = append(*launched, b)
		return run, nil
	}
	t.Cleanup(func() { mailboxLaunchBrief = prev })
	return launched
}

// frontAgentGoAnswer is the answer a go produces, as the conversation's own
// reader builds it: the brief the session shaped, the repository the read-back
// named and the typed launch carrying the host's two ids. The action id is the
// launch's idempotency key, so a test that wants one go to arrive twice hands
// this same value over twice.
func frontAgentGoAnswer(brief, repo, mode, actionID string, at int64) mailbox.FrontAgentAnswer {
	return mailbox.FrontAgentAnswer{
		OK:      true,
		Outcome: mailbox.FrontAgentOutcomeGo,
		Phase:   mailbox.FrontAgentPhaseSpent,
		Target:  &mailbox.FrontAgentTarget{Repo: repo},
		Brief:   &brief,
		Mode:    &mode,
		Action: &mailbox.FrontAgentAction{
			ID: actionID, Verb: mailbox.FrontAgentVerbLaunch, Mode: mode,
			Target:       mailbox.FrontAgentTarget{Repo: repo},
			Confirmation: mailbox.FrontAgentConfirmation{ID: "cnf-9f2c1d7a4b6e8035", At: at},
		},
	}
}

// TestMailboxFrontAgentGoStartsARun is P5.4.6's first clause: the go hands the
// brief to the launch path, and the brief — not a copy of the conversation — is
// what the run is made of.
//
// Mutation (hand the transcript instead of the brief): the recorded brief holds
// the person's utterance and the shaped reply rather than the brief alone.
func TestMailboxFrontAgentGoStartsARun(t *testing.T) {
	f := newMailboxFixture(t, "")
	offers := f.offers(t)
	cancels := f.cancels(t)
	launched := f.launches(t, "20261201-120000-1a2b")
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

	// The brief reached the launch path verbatim, and with it the repository
	// and the mode the read-back named: the run's task record is the brief, and
	// the conversation it was shaped in is not carried with it.
	if len(*launched) != 1 {
		t.Fatalf("the go handed %d briefs to the launch path, want 1", len(*launched))
	}
	handed := (*launched)[0]
	if handed.Brief != "# Task: docs refactor\nMove the guide." {
		t.Fatalf("the handoff carried %q, want the brief itself", handed.Brief)
	}
	if handed.Title != "docs refactor" {
		t.Fatalf("title = %q, want the brief's first line without its marker", handed.Title)
	}
	if handed.Repo != "dimipaun/fugaro" || handed.Mode != string(rigor.Default) {
		t.Fatalf("the handoff carried repo %q mode %q, want the read-back's own", handed.Repo, handed.Mode)
	}
	if !task.ValidRunID(handed.RunID) {
		t.Fatalf("run id %q is not one every other surface can list", handed.RunID)
	}
	if strings.Contains(fmt.Sprintf("%#v", handed), "here is what I have") {
		t.Fatalf("the handoff carries the conversation's own words: %+v", handed)
	}

	// The pass records the run it started, by id, and the action it acted on.
	if len(pass.acted) != 1 {
		t.Fatalf("acted = %v, want the one launch the go authorised", pass.acted)
	}
	acted := pass.acted[0]
	if acted.Kind != mailboxKindAction || acted.Outcome != mailboxOutcomePerformed || acted.ID != "msg-2" {
		t.Fatalf("acted[0] = %+v, want one action performed for msg-2", acted)
	}
	if pass.verdict.actions != 1 {
		t.Fatalf("verdict = %+v, want one action performed", pass.verdict)
	}
	if said := frontAgentReply(t, f, "msg-2"); said != mailboxFrontAgentStartedReply("20261201-120000-1a2b") {
		t.Fatalf("the go was answered %q, want the run it started", said)
	}
	if !slices.ContainsFunc(pass.notes, func(n string) bool { return strings.Contains(n, "20261201-120000-1a2b") }) {
		t.Fatalf("notes = %v, want the run id named for an operator", pass.notes)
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

	// **No word of the brief reaches anything this command prints.** The pass
	// document is a file an operator reads: it carries the ids, the codes and
	// the counters, and it never carries a person's own words.
	c.asJSON = true
	printed := &strings.Builder{}
	c.out = printed
	if err := c.report(pass); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"docs refactor", "Move the guide", frontAgentTurnText, "here is what I have"} {
		if strings.Contains(printed.String(), text) {
			t.Fatalf("the pass document carries %q:\n%s", text, printed.String())
		}
	}
}

// TestMailboxFrontAgentGoTwiceStartsOneRun is the design's §10 row and D128's
// amendment: one confirmation authorises one action, so the same go arriving
// again authorises nothing. What makes the second arrival the same go is the
// action id — the launch's idempotency key, which the first handoff spends
// (P6.7's memory, the file a merge's confirmation is spent in) — and both halves
// of the guard are here: the second is refused without reaching the launch path,
// and the run id the two handoffs would name is one value.
//
// Mutation (drop the Spent check): the second go reaches the launch path and two
// runs start; mutation (mint the run id with runIDGenerator): the two handoffs
// name two runs, so nothing downstream can notice they are one go.
func TestMailboxFrontAgentGoTwiceStartsOneRun(t *testing.T) {
	f := newMailboxFixture(t, "")
	launched := f.launches(t, "20261201-120000-1a2b")
	frontAgentRepoIs(t, "dimipaun/fugaro")
	now := mailboxNowMs()
	answer := frontAgentGoAnswer("# Task: docs refactor\nMove the guide.", "dimipaun/fugaro", string(rigor.Default), "act-1e5b9c4470da8327", now)

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-twice")
	pairing := c.pairings[0]
	message := &mailbox.Message{ID: "msg-2", Text: "Fugaro, confirm", Agent: mailboxFrontAgentID}
	entry := mailbox.LedgerEntry{ID: "msg-2"}

	first := &mailboxPass{}
	if err := c.frontAgentGo(ctx, pairing, message, entry, first, answer); err != nil {
		t.Fatalf("first go: %v", err)
	}
	// The message the second go arrives in is a new one — the ledger has already
	// consumed the delivery the first one came in — and the action it carries is
	// the same one, which is what a phone's retry of a go looks like.
	again := &mailboxPass{}
	message.ID, entry.ID = "msg-3", "msg-3"
	if err := c.frontAgentGo(ctx, pairing, message, entry, again, answer); err != nil {
		t.Fatalf("second go: %v", err)
	}

	if len(*launched) != 1 {
		t.Fatalf("two goes started %d launches, want one: %+v", len(*launched), *launched)
	}
	if len(first.acted) != 1 || len(again.acted) != 0 {
		t.Fatalf("acted = %v then %v, want the first go performed and the second nothing", first.acted, again.acted)
	}
	if len(again.refused) != 1 || again.refused[0].Code != string(mailbox.CodeConfirmReplayedAction) {
		t.Fatalf("the second go was refused %v, want %q", again.refused, mailbox.CodeConfirmReplayedAction)
	}
	if said := frontAgentReply(t, f, "msg-3"); said != mailboxFrontAgentReplayedReply {
		t.Fatalf("the second go was answered %q, want %q", said, mailboxFrontAgentReplayedReply)
	}
	// The spend is this machine's durable memory, so the fence stands across a
	// restart: the same action id read out of a second consumer is refused too.
	second := f.consumer(t, "boot-front-agent-twice-after-a-restart")
	third := &mailboxPass{}
	message.ID, entry.ID = "msg-4", "msg-4"
	if err := second.frontAgentGo(ctx, second.pairings[0], message, entry, third, answer); err != nil {
		t.Fatalf("third go: %v", err)
	}
	if len(*launched) != 1 || len(third.refused) != 1 {
		t.Fatalf("a go replayed after a restart started %d launches and refused %v, want one launch and one refusal", len(*launched), third.refused)
	}
}

// TestMailboxFrontAgentBriefRefusals is the design's "a go whose brief is empty
// or over its bound starts nothing", and the handoff's own re-check of the rest
// of the brief's contract: the module screens all of it (frontAgentBrief), and
// the handoff screens it again on the one path where a mistake spends the
// operator's money. A refusal is the module's own code for the same fault, one
// short line is what the person reads, and the launch path is never reached.
//
// Mutation (hand the brief over without extracting the title): the first line
// arrives with its `# Task: ` marker still on it and the run is listed by
// "# Task: docs refactor"; mutation (drop the mode check): `--mode nonsense`
// reaches the launch path and is refused there, after the task was built.
func TestMailboxFrontAgentBriefRefusals(t *testing.T) {
	long := "# Task: docs refactor\n" + strings.Repeat("x", mailbox.FrontAgentDefaultMaxBrief)
	untitled := "# Task: " + strings.Repeat("y", task.MaxTitleRunes+1) + "\nMove the guide."
	for _, tc := range []struct {
		name, brief, mode, wantReply string
		wantCode                     mailbox.Code
	}{
		{"no brief at all", "", string(rigor.Default), mailboxFrontAgentNoBriefReply, mailbox.Code(mailbox.FrontAgentNoBrief)},
		{"a brief of spaces", "   \n  ", string(rigor.Default), mailboxFrontAgentNoBriefReply, mailbox.Code(mailbox.FrontAgentNoBrief)},
		{"over its bound", long, string(rigor.Default), mailboxFrontAgentBadBriefReply, mailbox.Code(mailbox.FrontAgentTooLong)},
		{"no marker", "Move the guide.", string(rigor.Default), mailboxFrontAgentBadBriefReply, mailbox.Code(mailbox.FrontAgentBadBrief)},
		{"a marker with no title", "# Task:  \nMove the guide.", string(rigor.Default), mailboxFrontAgentBadBriefReply, mailbox.Code(mailbox.FrontAgentBadBrief)},
		{"a title no run can carry", untitled, string(rigor.Default), mailboxFrontAgentBadBriefReply, mailbox.Code(mailbox.FrontAgentBadBrief)},
		{"a mode it does not know", "# Task: docs refactor\nMove it.", "nonsense", mailboxFrontAgentBadModeReply, mailbox.Code(mailbox.FrontAgentInvalidMode)},
		{"no mode at all", "# Task: docs refactor\nMove it.", "", mailboxFrontAgentBadModeReply, mailbox.Code(mailbox.FrontAgentInvalidMode)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMailboxFixture(t, "")
			launched := f.launches(t, "20261201-120000-1a2b")
			frontAgentRepoIs(t, "dimipaun/fugaro")
			now := mailboxNowMs()
			answer := frontAgentGoAnswer(tc.brief, "dimipaun/fugaro", tc.mode, "act-1e5b9c4470da8327", now)

			ctx := context.Background()
			c := f.consumer(t, "boot-front-agent-refusal")
			message := &mailbox.Message{ID: "msg-2", Text: "Fugaro, confirm", Agent: mailboxFrontAgentID}
			pass := &mailboxPass{}
			if err := c.frontAgentGo(ctx, c.pairings[0], message, mailbox.LedgerEntry{ID: "msg-2"}, pass, answer); err != nil {
				t.Fatalf("the go must be refused, not failed: %v", err)
			}
			if len(*launched) != 0 {
				t.Fatalf("a refused go started %d launches: %+v", len(*launched), *launched)
			}
			if len(pass.acted) != 0 || pass.verdict.actions != 0 {
				t.Fatalf("pass = %+v, want nothing acted on", pass)
			}
			if len(pass.refused) != 1 || pass.refused[0].Code != string(tc.wantCode) {
				t.Fatalf("refused = %v, want one %q", pass.refused, tc.wantCode)
			}
			said := frontAgentReply(t, f, "msg-2")
			if said != tc.wantReply {
				t.Fatalf("the go was answered %q, want %q", said, tc.wantReply)
			}
			if strings.ContainsAny(said, "\r\n") || len([]rune(said)) > 140 {
				t.Fatalf("the sentence is not one short line: %q", said)
			}
			if strings.HasSuffix(strings.TrimSpace(said), "?") {
				t.Fatalf("the sentence asks a question, and nothing here waits: %q", said)
			}
		})
	}
}

// TestMailboxFrontAgentLaunchRefusalKeepsTheBriefOutOfIt: the launch can refuse
// a brief a person is entitled to say — a repository this installation cannot
// start, a cap that is exhausted, a claim someone else holds — and the error it
// answers with is a line an operator reads. It can quote what it was handed, so
// the note the pass keeps has the brief and the title taken back out of it.
//
// Mutation (append err.Error() to the note as it is): the note carries the
// person's own words into the pass document, which is what P5.4.6 forbids.
func TestMailboxFrontAgentLaunchRefusalKeepsTheBriefOutOfIt(t *testing.T) {
	f := newMailboxFixture(t, "")
	const brief = "# Task: docs refactor\nMove the guide."
	prev := mailboxLaunchBrief
	mailboxLaunchBrief = func(_ context.Context, _ *mailboxConsumer, b mailboxBrief) (string, error) {
		return "", userErr("run %s already holds a different task: %q", b.RunID, b.Brief)
	}
	t.Cleanup(func() { mailboxLaunchBrief = prev })
	frontAgentRepoIs(t, "dimipaun/fugaro")
	now := mailboxNowMs()
	answer := frontAgentGoAnswer(brief, "dimipaun/fugaro", string(rigor.Default), "act-1e5b9c4470da8327", now)

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-launch-refused")
	message := &mailbox.Message{ID: "msg-2", Text: "Fugaro, confirm", Agent: mailboxFrontAgentID}
	pass := &mailboxPass{}
	if err := c.frontAgentGo(ctx, c.pairings[0], message, mailbox.LedgerEntry{ID: "msg-2"}, pass, answer); err != nil {
		t.Fatalf("a refused launch is not a failed pass: %v", err)
	}
	if len(pass.refused) != 1 || pass.refused[0].Code != string(mailboxCodeActionFailed) {
		t.Fatalf("refused = %v, want one %q", pass.refused, mailboxCodeActionFailed)
	}
	if said := frontAgentReply(t, f, "msg-2"); said != mailboxFrontAgentLaunchRefusedReply {
		t.Fatalf("the go was answered %q, want %q", said, mailboxFrontAgentLaunchRefusedReply)
	}
	// The note names the cause — a launch that refused is not a launch nobody
	// asked about — and it holds no word the person typed.
	note := strings.Join(pass.notes, "\n")
	if !strings.Contains(note, "already holds a different task") {
		t.Fatalf("the note hides the launch's own reason: %v", pass.notes)
	}
	for _, text := range []string{"docs refactor", "Move the guide"} {
		if strings.Contains(note, text) {
			t.Fatalf("the note carries %q: %v", text, pass.notes)
		}
	}
}

// TestMailboxFrontAgentRunIDIsDerivedFromTheAction: the run id is a function of
// the action the go carries and of nothing else — the same action is the same
// run, and two actions are two runs — and it is the shape every other surface
// reads a run by.
func TestMailboxFrontAgentRunIDIsDerivedFromTheAction(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	one := frontAgentGoAnswer("# Task: a\nx", "acme/app", string(rigor.Default), "act-1e5b9c4470da8327", at)
	two := frontAgentGoAnswer("# Task: a\nx", "acme/app", string(rigor.Default), "act-1e5b9c4470da8328", at)
	first := mailboxFrontAgentRunID(one.Action)
	if !task.ValidRunID(first) || !strings.HasPrefix(first, "20261201-120000-") {
		t.Fatalf("run id = %q, want the go's own date and a run id", first)
	}
	if again := mailboxFrontAgentRunID(one.Action); again != first {
		t.Fatalf("the same action named %q and %q", first, again)
	}
	if other := mailboxFrontAgentRunID(two.Action); other == first {
		t.Fatalf("two actions named one run %q", other)
	}
}

// TestMailboxFrontAgentLaunchAsksRunsFence is the gate the handoff runs under
// and not beside: `fugaro mailbox` is exempt from D1541's fence because what it
// writes is a run's own records, and starting a run is not that — it spends the
// project's budget and writes into its runs bucket, which is `run`'s clause. So
// the handoff asks the fence with that clause, before it opens anything, and an
// unmanaged project is refused here as it is there.
//
// Mutation (drop the requireManaged call): the go starts a run on a project that
// is not managed, and this test fails with the launch's own error rather than the
// fence's sentence.
func TestMailboxFrontAgentLaunchAsksRunsFence(t *testing.T) {
	noAgentSession(t)
	noRunSession(t)
	fugaroAtItsOwnName(t)

	// The clause is `run`'s own, read out of the table that spells it rather than
	// written again here: a second spelling is a sentence that drifts from the one
	// `fugaro run` prints, and a command the fence does not apply to would have the
	// question answered without a read at all.
	fence := mailboxLaunchFence()
	if got := fence.Annotations[managedRequiresAnnotation]; got != managedFencedCommands["run"] {
		t.Fatalf("the handoff is fenced as %q, want run's own clause", got)
	}
	if !managedFenced(fence) {
		t.Fatal("the command the handoff asks the fence with is not one the fence applies to")
	}

	r := newManagedFenceRig(t)
	answer := frontAgentGoAnswer("# Task: docs refactor\nMove the guide.", "acme/app", string(rigor.Default), "act-1e5b9c4470da8327", mailboxNowMs())
	handed, _, refusal := mailboxFrontAgentBrief(answer)
	if refusal != "" {
		t.Fatalf("the brief was refused: %s", refusal)
	}

	// The consumer the handoff runs in is the mailbox one: its lc is the project,
	// and nothing else of it is reached — the fence is asked before the cloud is
	// opened, which is why a world with no backend and no bucket can answer this.
	run, err := launchBriefFromMailbox(context.Background(), &mailboxConsumer{lc: r.lc}, handed)
	if err == nil {
		t.Fatalf("a go started run %q on a project that is not managed", run)
	}
	checkFenceRefusal(t, err, "run")
	for _, req := range r.requests() {
		if req.Method != http.MethodGet {
			t.Errorf("the refused go wrote through a seam the fence never reached: %s %s", req.Method, req.Path)
		}
	}
}

// TestMailboxFrontAgentHandoffStoresTheBrief is P5.4.6's whole point, over the
// real launch path: the brief becomes the run's stored task record and its first
// line the title the run is listed by — not a copy of the conversation, and not
// a briefing assembled here.
//
// Mutation (leave o.title empty): the run is listed by "# Task: docs refactor",
// marker and all.
func TestMailboxFrontAgentHandoffStoresTheBrief(t *testing.T) {
	f := newCloudFixture(t)
	const brief = "# Task: docs refactor\nMove the guide."
	answer := frontAgentGoAnswer(brief, "acme/app", string(rigor.Default), "act-1e5b9c4470da8327", mailboxNowMs())
	handed, code, refusal := mailboxFrontAgentBrief(answer)
	if refusal != "" {
		t.Fatalf("the brief was refused %q (%s)", refusal, code)
	}

	ctx := context.Background()
	run, err := launchBrief(ctx, fileEnv(t, f), handed)
	if err != nil {
		t.Fatalf("the handoff: %v", err)
	}
	if run != handed.RunID {
		t.Fatalf("the handoff started %q, want the run id it was given", run)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the one launch a go authorises", n)
	}
	spec := readSpec(t, f, run)
	if spec.Task != brief {
		t.Fatalf("the stored task is %q, want the brief itself", spec.Task)
	}
	if spec.Title != "docs refactor" || spec.TitleLine() != "docs refactor" {
		t.Fatalf("title = %q / %q, want the brief's first line without its marker", spec.Title, spec.TitleLine())
	}
	if spec.Repo != "acme/app" || spec.Rigor != rigor.Default {
		t.Fatalf("repo = %q rigor = %q, want the read-back's own", spec.Repo, spec.Rigor)
	}
	// Nothing of the conversation is in the run: the task is the brief, and the
	// utterance the brief was shaped from belongs to the phone.
	raw := taskJSON(t, f, run)
	if strings.Contains(raw, frontAgentTurnText) || strings.Contains(raw, "here is what I have") {
		t.Fatalf("the stored task carries the conversation:\n%s", raw)
	}
	if !strings.Contains(raw, "Move the guide.") {
		t.Fatalf("the stored task does not carry the brief:\n%s", raw)
	}
}

// TestMailboxFrontAgentHandoffTwiceStartsOneRun is the second fence, over the
// real launch path: the run id is derived from the go's action id, so the same
// action handed over twice names the same run — the task is already stored and
// the launch record is create-if-absent, so the second handoff reports the run
// the first one started and starts nothing.
//
// Mutation (mint the run id instead of deriving it): the second handoff is a
// second launch, and the fixture holds two executions for one go.
func TestMailboxFrontAgentHandoffTwiceStartsOneRun(t *testing.T) {
	f := newCloudFixture(t)
	answer := frontAgentGoAnswer("# Task: docs refactor\nMove the guide.", "acme/app", string(rigor.Default), "act-1e5b9c4470da8327", mailboxNowMs())
	handed, _, refusal := mailboxFrontAgentBrief(answer)
	if refusal != "" {
		t.Fatalf("the brief was refused: %s", refusal)
	}

	ctx := context.Background()
	env := fileEnv(t, f)
	first, err := launchBrief(ctx, env, handed)
	if err != nil {
		t.Fatalf("the first handoff: %v", err)
	}
	again, err := launchBrief(ctx, env, handed)
	if err != nil {
		t.Fatalf("the second handoff of one go must report the run, not fail: %v", err)
	}
	if again != first {
		t.Fatalf("the two handoffs named %q and %q, want one run", first, again)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the one run two handoffs of one go start", n)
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

// frontAgentPolicyPublished publishes the project's policy node on the fixture's
// own database, the two writes every reader of the node assumes: the rules
// marker `fugaro update --firebase-project` deploys, and the node
// `fugaro project policy publish` writes. It is what makes the switches in the
// node the ones a conversation reads rather than the built-in defaults.
func frontAgentPolicyPublished(t *testing.T, f *mailboxFixture, node string) {
	t.Helper()
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.db.Set(projectpolicy.PathShared(), json.RawMessage(node))
}

// TestMailboxFrontAgentCostlyBiometricGoStartsNothing is D2786's switch, read
// where the project published it, in the handoff the design names: a project
// that asks for a biometric on a costly start gets no costly start from a typed
// go. The session is opened under the published node (frontAgentSessionFor's
// read of the costly modes and the biometric switch), the module marks the go
// under them, and the handoff refuses it before the spend — the go is the
// confirmation, but a confirmation this path cannot complete is nothing
// started rather than a start nobody guarded.
//
// Mutation (drop costlyModes and biometricOnCostly from the session's options):
// the module answers with the built-in defaults, the go is marked plain, and the
// fixture holds one launch for a project that asked for a biometric. Mutation
// (drop the answer.Biometric refusal): the same launch.
func TestMailboxFrontAgentCostlyBiometricGoStartsNothing(t *testing.T) {
	f := newMailboxFixture(t, "")
	frontAgentPolicyPublished(t, f, `{"version":`+itoa(projectpolicy.Version)+
		`,"mobile":{"enabled":true,"costly_modes":["pro","critical"],"biometric_on_costly":true}}`)
	launched := f.launches(t, "20261201-120000-1a2b")
	now := mailboxNowMs()
	f.frontAgentSpoke(t, "msg-1", frontAgentTurnText, now)
	f.frontAgentSpoke(t, "msg-2", "Fugaro, confirm", now+1)
	frontAgentRepoIs(t, "dimipaun/fugaro")
	frontAgentCredentialOf(t, "not-a-real-credential", nil)
	calls := frontAgentTurns(t, "# Task: docs refactor\nMove the guide.")

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-costly")
	pass, err := c.pass(ctx, c.pairings[0])
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(*launched) != 0 {
		t.Fatalf("a go this project asks a biometric for started %d launches: %+v", len(*launched), *launched)
	}
	if len(pass.acted) != 0 || pass.verdict.actions != 0 {
		t.Fatalf("pass = %+v, want nothing acted on", pass)
	}
	if pass.verdict.actionRefused != 1 || len(pass.refused) != 1 || pass.refused[0].Code != string(mailboxCodeFrontAgentBiometric) {
		t.Fatalf("refused = %v (actionRefused %d), want one %q", pass.refused, pass.verdict.actionRefused, mailboxCodeFrontAgentBiometric)
	}
	if said := frontAgentReply(t, f, "msg-2"); said != mailboxFrontAgentBiometricReply {
		t.Fatalf("the go was answered %q, want %q", said, mailboxFrontAgentBiometricReply)
	}
	// The model was asked once, for the turn the brief was shaped from: the go
	// is read by the conversation and never by the session, and a refused start
	// spends no turn.
	if len(*calls) != 1 {
		t.Fatalf("the session ran %d times, want the one shaping turn", len(*calls))
	}
}

// A go said during a hold on new runs is not used up: said again once the hold is
// lifted, it starts the run the conversation shaped.
func TestMailboxFrontAgentGoOutlivesAHold(t *testing.T) {
	f := newMailboxFixture(t, "")
	launched := f.launches(t, "20261201-120000-1a2b")
	frontAgentRepoIs(t, "acme/app")
	frontAgentCredentialOf(t, "not-a-real-credential", nil)
	calls := frontAgentTurns(t, "# Task: docs refactor\nMove the guide.")
	setHold(f.db, budget.PathHoldGlobal, time.Time{})
	now := mailboxNowMs()
	f.frontAgentSpoke(t, "msg-1", frontAgentTurnText, now)
	f.frontAgentSpoke(t, "msg-2", "Fugaro, confirm", now+1)

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-held")
	pass, err := c.pass(ctx, c.pairings[0])
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(*launched) != 0 || pass.verdict.actionRefused != 1 {
		t.Fatalf("under a hold: launched %+v, refused %v", *launched, pass.refused)
	}
	if said := frontAgentReply(t, f, "msg-2"); said != mailboxFrontAgentHeldReply || len(said) > 140 {
		t.Errorf("the go was answered %q", said)
	}
	f.db.Set(budget.PathHoldGlobal, nil)
	f.frontAgentSpoke(t, "msg-3", "Fugaro, confirm", now+2)
	if _, err := c.pass(ctx, c.pairings[0]); err != nil {
		t.Fatalf("pass: %v", err)
	}
	if len(*launched) != 1 || (*launched)[0].Title != "docs refactor" || len(*calls) != 1 {
		t.Errorf("after the hold: launched %+v in %d model turns, want the one run", *launched, len(*calls))
	}
}

// TestMailboxFrontAgentBiometricGoIsRefusedBeforeTheSpend: the refusal is the
// fail-closed side of D2786, and it is placed before the action id is spent, so
// a go the person may confirm again is not consumed by the refusal. The action
// id is the launch's idempotency key, so a spend here would leave a go that can
// authorise nothing and cannot be said again under the same id.
//
// Mutation (move the refusal after the spend): the fixture's memory holds the
// action, and `Spent` answers true for a go that started nothing.
func TestMailboxFrontAgentBiometricGoIsRefusedBeforeTheSpend(t *testing.T) {
	f := newMailboxFixture(t, "")
	launched := f.launches(t, "20261201-120000-1a2b")
	frontAgentRepoIs(t, "dimipaun/fugaro")
	const actionID = "act-1e5b9c4470da8327"
	answer := frontAgentGoAnswer("# Task: docs refactor\nMove the guide.", "dimipaun/fugaro", string(rigor.Pro), actionID, mailboxNowMs())
	answer.Biometric = true

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-biometric")
	message := &mailbox.Message{ID: "msg-2", Text: "Fugaro, confirm", Agent: mailboxFrontAgentID}
	pass := &mailboxPass{}
	if err := c.frontAgentGo(ctx, c.pairings[0], message, mailbox.LedgerEntry{ID: "msg-2"}, pass, answer); err != nil {
		t.Fatalf("a refused go is not a failed pass: %v", err)
	}
	if len(*launched) != 0 || pass.verdict.actions != 0 {
		t.Fatalf("the refused go started %d launches: %+v", len(*launched), *launched)
	}
	if len(pass.refused) != 1 || pass.refused[0].Code != string(mailboxCodeFrontAgentBiometric) {
		t.Fatalf("refused = %v, want one %q", pass.refused, mailboxCodeFrontAgentBiometric)
	}
	if c.memory.Spent(mailbox.ConfirmLedgerAction, actionID) {
		t.Fatal("the refused go was spent: a go that started nothing must stay one the person can say again")
	}
	said := frontAgentReply(t, f, "msg-2")
	if said != mailboxFrontAgentBiometricReply {
		t.Fatalf("the go was answered %q, want %q", said, mailboxFrontAgentBiometricReply)
	}
	if strings.ContainsAny(said, "\r\n") || len([]rune(said)) > 140 {
		t.Fatalf("the sentence is not one short line: %q", said)
	}
	if strings.HasSuffix(strings.TrimSpace(said), "?") {
		t.Fatalf("the sentence asks a question, and nothing here waits: %q", said)
	}
}

// TestMailboxFrontAgentUnreadablePolicySaysNothing: the switches bound a start,
// so a node this Fugaro cannot read is the turn failing with its cause and not a
// start judged under the built-in defaults — "no policy published" and "the
// policy could not be read" are two different states, and only the first one is
// a project that asked for nothing. Nothing is said, nothing is started, and the
// turn is owed again.
func TestMailboxFrontAgentUnreadablePolicySaysNothing(t *testing.T) {
	f := newMailboxFixture(t, "")
	frontAgentPolicyPublished(t, f, `{"version":`+itoa(projectpolicy.Version+1)+`,"mobile":{"enabled":true}}`)
	launched := f.launches(t, "20261201-120000-1a2b")
	now := mailboxNowMs()
	f.frontAgentSpoke(t, "msg-1", frontAgentTurnText, now)
	frontAgentRepoIs(t, "dimipaun/fugaro")
	frontAgentCredentialOf(t, "not-a-real-credential", nil)
	calls := frontAgentTurns(t, "# Task: docs refactor\nMove the guide.")

	ctx := context.Background()
	c := f.consumer(t, "boot-front-agent-bad-policy")
	if _, err := c.pass(ctx, c.pairings[0]); err == nil {
		t.Fatal("a turn under a policy node this Fugaro cannot read was judged")
	} else if !strings.Contains(err.Error(), "could not be read") {
		t.Fatalf("the failure does not name its cause: %v", err)
	}
	if len(*launched) != 0 || len(*calls) != 0 {
		t.Fatalf("an unreadable policy started %d launches and ran the session %d times, want none", len(*launched), len(*calls))
	}
	if out := f.db.Value("mailbox/" + mailboxUID + "/outbox"); out != nil {
		t.Fatalf("a turn under an unreadable policy said something: %v", out)
	}
}

// A consumer runs for days, so its launch reads the published config again,
// past the cache.
func TestMailboxFrontAgentHandoffReadsTheConfigAgain(t *testing.T) {
	f := newCloudFixture(t)
	handed, _, _ := mailboxFrontAgentBrief(frontAgentGoAnswer("# Task: docs refactor\nMove the guide.", "acme/app", string(rigor.Default), "act-1e5b9c4470da8327", mailboxNowMs()))
	env := fileEnv(t, f)
	env.lc.MarkPublished()
	prev := sharedFetch
	t.Cleanup(func() { sharedFetch = prev })
	past := false
	sharedFetch = func(ctx context.Context, _ func(string) string, _ time.Time, _, _ string) (*localcfg.Config, string, error) {
		past = skipsFreshCache(ctx)
		return nil, "", errors.New("the bucket refused the read")
	}
	if _, err := launchBriefFromMailbox(t.Context(), &mailboxConsumer{lc: env.lc, env: env}, handed); err == nil || !strings.Contains(err.Error(), "the bucket refused the read") || !past {
		t.Errorf("the handoff answered %v, past the cache %v; want the read's refusal", err, past)
	}
}

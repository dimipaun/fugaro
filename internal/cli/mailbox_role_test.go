package cli

//fugaro:labels mailbox,access,cancel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// A phone's cancel or merge needs its own person's role in the repository, and
// every end of one is answered with its own sentence.

// answered is the text of the one answer the phone has to the message id.
func (f *mailboxFixture) answered(t *testing.T, id string) string {
	t.Helper()
	node, _ := f.db.Value("mailbox/" + mailboxUID + "/outbox/" + mailbox.ReplyID(id)).(map[string]any)
	if node == nil {
		return ""
	}
	if node["reply_to"] != id || node["kind"] != "answer" || node["mac"] == nil {
		t.Errorf("the outbox holds %v, want a signed answer to %s", node, id)
	}
	text, _ := node["text"].(string)
	return text
}

func (f *mailboxFixture) wantAnswer(t *testing.T, id string, want mailbox.ActionAnswer) {
	t.Helper()
	if got := f.answered(t, id); got != want.Text() {
		t.Errorf("the phone was told %q, want %s (%q)", got, want, want.Text())
	}
}

func (f *mailboxFixture) writeCancel(t *testing.T, id string) {
	t.Helper()
	at := mailboxNowMs()
	f.writeConfirm(t, id, mailboxCancelAction("act-"+id, "conf-"+id, at), at)
}

func (f *mailboxFixture) writeMerge(t *testing.T, id string) {
	t.Helper()
	at := mailboxNowMs()
	f.writeConfirm(t, id, mailboxMergeAction("act-"+id, "conf-"+id, at, "acme/app", 41, mailboxHeadSHA), at)
}

func mailboxPassOver(t *testing.T, c *mailboxConsumer) mailboxPass {
	t.Helper()
	pass, err := c.pass(context.Background(), c.pairings[0])
	if err != nil {
		t.Fatal(err)
	}
	return pass
}

func TestMailboxAnswersAreTheSharedOnes(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "shared", "mailbox-answers", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Answers map[string]string `json:"answers"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range []mailbox.ActionAnswer{
		mailbox.AnswerCancelled, mailbox.AnswerMerged, mailbox.AnswerAlreadyFinished, mailbox.AnswerNeverStarted,
		mailbox.AnswerCancelUnconfirmed, mailbox.AnswerMergeUnconfirmed, mailbox.AnswerRoleRefused, mailbox.AnswerRoleUnchecked,
		mailbox.AnswerLoginRefused, mailbox.AnswerExpired, mailbox.AnswerInvalid, mailbox.AnswerAlreadyUsed,
		mailbox.AnswerHeadMoved, mailbox.AnswerFailed,
	} {
		got[string(a)] = a.Text()
	}
	if !reflect.DeepEqual(got, vectors.Answers) {
		t.Errorf("the consumer's answers are %v, want shared/mailbox-answers/vectors.json's %v", got, vectors.Answers)
	}
}

func TestMailboxPhoneRole(t *testing.T) {
	devicePath := rules.PathDevices + "/" + mailboxUID
	cases := map[string]struct {
		setup func(t *testing.T, f *mailboxFixture)
		want  mailbox.ActionAnswer // "" is allowed
	}{
		"operator of the repository": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
		}, ""},
		"admin of the project": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleAdmin, "project")
		}, ""},
		"the roster spells the address in another case": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, "user:Operator@example.com", accesslib.RoleOperator, accessRepoA)
			f.db.Set(devicePath+"/email", "operator@example.com")
		}, ""},
		"viewer": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessViewer, accesslib.RoleViewer, accessRepoA)
		}, mailbox.AnswerRoleRefused},
		"operator of another repository": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoB)
		}, mailbox.AnswerRoleRefused},
		"taken off the roster": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			f.db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, accessViewer, accesslib.RoleAdmin, "project")))
		}, mailbox.AnswerRoleRefused},
		"no roster": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			f.db.Set(accesslib.PathNode, nil)
		}, mailbox.AnswerRoleRefused},
		"no email on the node": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			f.db.Set(devicePath+"/email", nil)
		}, mailbox.AnswerRoleUnchecked},
		"no device node": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			f.db.Set(devicePath, nil)
		}, mailbox.AnswerRoleUnchecked},
		"unreadable roster": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			f.db.DenyRead(accesslib.PathNode)
		}, mailbox.AnswerRoleUnchecked},
		"unreadable policy": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, "project")
			f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
			f.db.DenyRead(projectpolicy.PathShared())
		}, mailbox.AnswerRoleUnchecked},
		"a roster this build cannot hold": {func(t *testing.T, f *mailboxFixture) {
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			f.db.Set(accesslib.PathNode, map[string]any{"grants": "not-a-list"})
		}, mailbox.AnswerRoleUnchecked},
	}
	for name, tc := range cases {
		t.Run("cancel/"+name, func(t *testing.T) {
			f := newMailboxFixture(t, "")
			cancelled := f.cancels(t)
			tc.setup(t, f)
			f.writeCancel(t, "msg-1")
			out, _, err := execute(t, "mailbox", "--once", "--json")
			if tc.want == "" {
				if err != nil || len(*cancelled) != 1 {
					t.Fatalf("err = %v, cancelled %v, want the one cancel", err, *cancelled)
				}
				f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
				return
			}
			mailboxNothingRan(t, err)
			if len(*cancelled) != 0 {
				t.Errorf("the refused phone cancelled %v", *cancelled)
			}
			if code := mailboxRefusedCode(t, mailboxJSON(t, out), 0); code != string(tc.want) {
				t.Errorf("refused[0].code = %q, want %s", code, tc.want)
			}
			f.wantAnswer(t, "msg-1", tc.want)
			// Only a role that was read and fell short uses the confirmation up.
			if spent := f.promptMemory(t).Spent(mailbox.ConfirmLedgerConfirmation, "conf-msg-1"); spent != (tc.want == mailbox.AnswerRoleRefused) {
				t.Errorf("the confirmation is spent: %v", spent)
			}
		})
		t.Run("merge/"+name, func(t *testing.T) {
			f := newMailboxFixture(t, "")
			calls := mailboxFakeGH(t, mailboxHeadSHA)
			tc.setup(t, f)
			f.writeMerge(t, "msg-1")
			_, _, err := execute(t, "mailbox", "--once", "--json")
			if tc.want == "" {
				if err != nil || !strings.Contains(readCalls(t, calls), "pr merge 41") {
					t.Fatalf("err = %v, gh ran %q, want the merge", err, readCalls(t, calls))
				}
				f.wantAnswer(t, "msg-1", mailbox.AnswerMerged)
				return
			}
			mailboxNothingRan(t, err)
			if argv, _ := os.ReadFile(calls); len(argv) != 0 {
				t.Errorf("the refused phone ran gh: %q", argv)
			}
			f.wantAnswer(t, "msg-1", tc.want)
		})
	}
}

// A run nothing names a repository for is judged at project scope.
func TestMailboxPhoneRoleOfAnUnnamedRepository(t *testing.T) {
	for scope, want := range map[string]mailbox.ActionAnswer{accessRepoA: mailbox.AnswerRoleRefused, "project": mailbox.AnswerCancelled} {
		f := newMailboxFixture(t, "")
		f.cancels(t)
		mailboxRunRepo = func(_ context.Context, _ *mailboxConsumer, runID string) (string, string, error) {
			return runID, "", nil
		}
		f.phoneOf(t, accessOperator, accesslib.RoleOperator, scope)
		f.writeCancel(t, "msg-1")
		_, _, _ = execute(t, "mailbox", "--once")
		f.wantAnswer(t, "msg-1", want)
	}
}

// A copy of a role-refused record, sent again once the person has the role,
// runs nothing.
func TestMailboxRoleRefusalIsNotReplayedPastAGrant(t *testing.T) {
	f := newMailboxFixture(t, "")
	cancelled := f.cancels(t)
	f.phoneOf(t, accessOperator, accesslib.RoleViewer, accessRepoA)
	at := mailboxNowMs()
	record := mailboxCancelAction("act-1", "conf-1", at)
	f.writeConfirm(t, "msg-1", record, at)
	c := f.consumer(t, "boot-a")
	mailboxPassOver(t, c)
	f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
	f.writeConfirm(t, "msg-2", record, at+1)
	mailboxPassOver(t, c)
	if len(*cancelled) != 0 {
		t.Errorf("the copy cancelled %v", *cancelled)
	}
	f.wantAnswer(t, "msg-1", mailbox.AnswerRoleRefused)
	f.wantAnswer(t, "msg-2", mailbox.AnswerAlreadyUsed)
}

func TestMailboxActionAnswers(t *testing.T) {
	t.Run("expired and invalid confirmations", func(t *testing.T) {
		f := newMailboxFixture(t, "")
		cancelled := f.cancels(t)
		at := mailboxNowMs()
		f.writeConfirm(t, "msg-1", mailboxCancelAction("act-1", "conf-1", at-7*60*60*1000), at)
		f.writeConfirm(t, "msg-2", mailboxCancelAction("act-2", "conf-2", at+10*60*1000), at+1)
		// The message itself is past the window, so the ledger never takes it.
		f.writeConfirm(t, "msg-3", mailboxCancelAction("act-3", "conf-3", at-7*60*60*1000), at-7*60*60*1000)
		// Past the ledger's own memory: whether it ever ran is not known here.
		f.writeConfirm(t, "msg-4", mailboxCancelAction("act-4", "conf-4", at-80*60*60*1000), at-80*60*60*1000)
		c := f.consumer(t, "boot-a")
		mailboxPassOver(t, c)
		f.wantAnswer(t, "msg-1", mailbox.AnswerExpired)
		f.wantAnswer(t, "msg-2", mailbox.AnswerInvalid)
		f.wantAnswer(t, "msg-3", mailbox.AnswerExpired)
		if got := f.answered(t, "msg-4"); got != "" {
			t.Errorf("a message older than the ledger's memory was answered %q", got)
		}
		if len(*cancelled) != 0 {
			t.Errorf("cancelled %v", *cancelled)
		}
		if again := mailboxPassOver(t, c); len(again.replied) != 0 {
			t.Errorf("a second pass answered again: %v", again.replied)
		}
	})
	t.Run("an action that ran is never called expired", func(t *testing.T) {
		f := newMailboxFixture(t, "")
		f.cancels(t)
		now := time.Now().UTC().Truncate(time.Second)
		f.db.SetClock(func() time.Time { return now })
		f.writeCancel(t, "msg-1")
		mailboxPassOver(t, f.consumer(t, "boot-a"))
		f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
		f.db.Set("mailbox/"+mailboxUID+"/outbox/"+mailbox.ReplyID("msg-1"), nil)
		now = now.Add(7 * time.Hour)
		mailboxPassOver(t, f.consumer(t, "boot-b"))
		if got := f.answered(t, "msg-1"); got != "" {
			t.Errorf("the cancel that ran was answered %q hours later", got)
		}
	})
	t.Run("a head that moved, and a merge that failed", func(t *testing.T) {
		for head, want := range map[string]mailbox.ActionAnswer{
			"fedcba9876543210fedcba9876543210fedcba98": mailbox.AnswerHeadMoved, "\" not json": mailbox.AnswerFailed,
		} {
			f := newMailboxFixture(t, "")
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			mailboxFakeGH(t, head)
			f.writeMerge(t, "msg-1")
			_, _, err := execute(t, "mailbox", "--once")
			mailboxNothingRan(t, err)
			f.wantAnswer(t, "msg-1", want)
		}
	})
	t.Run("a run nobody can find", func(t *testing.T) {
		f := newMailboxFixture(t, "")
		cancelled := f.cancels(t)
		mailboxRunRepo = func(context.Context, *mailboxConsumer, string) (string, string, error) {
			return "", "", errors.New("no such run")
		}
		f.writeCancel(t, "msg-1")
		_, _, err := execute(t, "mailbox", "--once")
		mailboxNothingRan(t, err)
		f.wantAnswer(t, "msg-1", mailbox.AnswerFailed)
		if len(*cancelled) != 0 {
			t.Errorf("cancelled %v", *cancelled)
		}
	})
}

func TestMailboxCancelAnswerOfEachStatus(t *testing.T) {
	for _, tc := range []struct {
		result cancelResult
		want   mailbox.ActionAnswer
	}{
		{cancelResult{Status: cancelFinalized, Marker: true}, mailbox.AnswerCancelled},
		{cancelResult{Status: cancelCancelled, Marker: true}, mailbox.AnswerCancelled},
		{cancelResult{Status: cancelPauseCancelled}, mailbox.AnswerCancelled},
		{cancelResult{Status: cancelUnfinalized, Marker: true}, mailbox.AnswerCancelled},
		{cancelResult{Status: cancelUnfinalized}, mailbox.AnswerAlreadyFinished},
		{cancelResult{Status: cancelAlreadyFinished}, mailbox.AnswerAlreadyFinished},
		{cancelResult{Status: cancelNotLaunched, Marker: true}, mailbox.AnswerNeverStarted},
		{cancelResult{Status: cancelLaunching, Marker: true}, mailbox.AnswerCancelUnconfirmed},
		{cancelResult{Status: cancelRequested, Marker: true}, mailbox.AnswerCancelUnconfirmed},
		{cancelResult{Status: "a status of a later release"}, mailbox.AnswerCancelUnconfirmed},
	} {
		if got := mailboxCancelAnswer(tc.result); got != tc.want {
			t.Errorf("%+v is answered %s, want %s", tc.result, got, tc.want)
		}
	}
}

// The real path over a real run record: the repository the phone is judged at
// is the run's own, the login is still judged, and the result is cancel's.
func TestMailboxCancelRunsTheRealPath(t *testing.T) {
	const id = "20260927-100000-abcd"
	open := func(t *testing.T, launched bool) (*launchBudgetFixture, *mailboxConsumer, string) {
		t.Helper()
		noAgentSession(t)
		f := newLaunchBudget(t, "off")
		exec := seedRun(t, f.cloudFixture, id, "", "", launched)
		bucket, err := blobx.Open(context.Background(), f.bucket)
		if err != nil {
			t.Fatal(err)
		}
		env := envOn(t, f.cloudFixture, bucket)
		t.Cleanup(env.Close)
		return f, &mailboxConsumer{lc: env.lc, env: env}, exec
	}
	t.Run("the repository is the run's own", func(t *testing.T) {
		_, c, _ := open(t, true)
		ref, repo, err := mailboxRunRepo(context.Background(), c, id)
		if err != nil || ref != appSlug+"/"+id || repo != accessRepoA {
			t.Fatalf("mailboxRunRepo = %q, %q, %v", ref, repo, err)
		}
	})
	t.Run("a finished run", func(t *testing.T) {
		f, c, exec := open(t, true)
		f.run.SetState(exec, backend.StateSucceeded)
		if got, err := cancelFromMailbox(context.Background(), c, appSlug+"/"+id); err != nil || got != mailbox.AnswerAlreadyFinished {
			t.Fatalf("cancelFromMailbox = %s, %v", got, err)
		}
	})
	t.Run("a run that never started", func(t *testing.T) {
		f, c, _ := open(t, false)
		if got, err := cancelFromMailbox(context.Background(), c, appSlug+"/"+id); err != nil || got != mailbox.AnswerNeverStarted {
			t.Fatalf("cancelFromMailbox = %s, %v", got, err)
		}
		if !cancelled(t, f.cloudFixture, id) {
			t.Error("the run was not marked cancelled")
		}
	})
	t.Run("a login that may not", func(t *testing.T) {
		f, c, _ := open(t, true)
		accessRunNode(t, f, userStored(t, accessViewer, accesslib.RoleViewer, accessRepoA))
		accessRunAs(t, accessViewer)
		if got, err := cancelFromMailbox(context.Background(), c, appSlug+"/"+id); err == nil || got != mailbox.AnswerLoginRefused {
			t.Fatalf("cancelFromMailbox = %s, %v", got, err)
		}
		if cancelled(t, f.cloudFixture, id) {
			t.Error("the refused login marked the run cancelled")
		}
	})
}

// failingSigner is an outbox signer that fails until it is mended.
type failingSigner struct {
	mailbox.ReplySigner
	broken bool
}

func (s *failingSigner) Tag(ctx context.Context, value mailbox.Record) (string, error) {
	if s.broken {
		return "", errors.New("no signature today")
	}
	return s.ReplySigner.Tag(ctx, value)
}

func TestMailboxOwedAnswerIsRetriedAndTheActionIsNot(t *testing.T) {
	outbox := "mailbox/" + mailboxUID + "/outbox/" + mailbox.ReplyID("msg-1")
	for name, breaks := range map[string]func(f *mailboxFixture, s *failingSigner) (mend func()){
		"the signer fails": func(_ *mailboxFixture, s *failingSigner) func() {
			s.broken = true
			return func() { s.broken = false }
		},
		"the database refuses": func(f *mailboxFixture, _ *failingSigner) func() {
			f.db.DenyRead(outbox)
			return func() { f.db.DenyRead("") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMailboxFixture(t, "")
			cancelled := f.cancels(t)
			f.writeCancel(t, "msg-1")
			c := f.consumer(t, "boot-a")
			signer := &failingSigner{ReplySigner: c.pairings[0].signer}
			c.pairings[0].signer = signer
			// It breaks once the action runs: before that, nothing would run.
			var mend func()
			run := mailboxCancelRun
			mailboxCancelRun = func(ctx context.Context, c *mailboxConsumer, ref string) (mailbox.ActionAnswer, error) {
				mend = breaks(f, signer)
				return run(ctx, c, ref)
			}
			pass := mailboxPassOver(t, c)
			if len(*cancelled) != 1 || len(pass.acted) != 1 || len(pass.notes) == 0 {
				t.Fatalf("cancelled %v, acted %v, notes %v: want the cancel reported and its answer noted as owed", *cancelled, pass.acted, pass.notes)
			}
			if got := f.answered(t, "msg-1"); got != "" {
				t.Fatalf("answered %q", got)
			}
			mend()
			mailboxPassOver(t, c)
			mailboxPassOver(t, c)
			f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
			if len(*cancelled) != 1 {
				t.Errorf("the retried answer ran the cancel again: %v", *cancelled)
			}
			if owed := f.promptMemory(t).Owed(mailboxUID); len(owed) != 0 {
				t.Errorf("still owed after it was sent: %v", owed)
			}
		})
	}
}

// A process that dies while the action runs: the next one answers what is
// known and runs nothing.
func TestMailboxCrashDuringAnActionIsAnsweredUnconfirmed(t *testing.T) {
	f := newMailboxFixture(t, "")
	f.cancels(t)
	runs := 0
	mailboxCancelRun = func(context.Context, *mailboxConsumer, string) (mailbox.ActionAnswer, error) {
		runs++
		panic("the process died")
	}
	now := time.Now().UTC().Truncate(time.Second)
	f.db.SetClock(func() time.Time { return now })
	f.writeCancel(t, "msg-1")
	func() {
		defer func() { _ = recover() }()
		mailboxPassOver(t, f.consumer(t, "boot-a"))
	}()
	if got := f.answered(t, "msg-1"); runs != 1 || got != "" {
		t.Fatalf("runs %d, answered %q", runs, got)
	}
	now = now.Add(mailbox.ClaimTTL*time.Millisecond + time.Second)
	mailboxPassOver(t, f.consumer(t, "boot-b"))
	f.wantAnswer(t, "msg-1", mailbox.AnswerCancelUnconfirmed)
	if runs != 1 {
		t.Errorf("the restart ran the cancel again")
	}
}

func TestMailboxHeartbeatIsRenewedWhileACancelWaits(t *testing.T) {
	prev := mailboxLeaseEvery
	mailboxLeaseEvery = 5 * time.Millisecond
	t.Cleanup(func() { mailboxLeaseEvery = prev })
	f := newMailboxFixture(t, "")
	f.cancels(t)
	start := time.Now().UTC().Truncate(time.Second)
	f.db.SetClock(func() time.Time { return start })
	mailboxCancelRun = func(context.Context, *mailboxConsumer, string) (mailbox.ActionAnswer, error) {
		f.db.SetClock(func() time.Time { return start.Add(5 * time.Minute) })
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if heartbeatAt(t, f.heartbeat()) >= start.Add(5*time.Minute).UnixMilli() {
				return mailbox.AnswerCancelled, nil
			}
		}
		t.Error("the heartbeat was not renewed while the cancel waited")
		return mailbox.AnswerCancelled, nil
	}
	f.writeCancel(t, "msg-1")
	mailboxPassOver(t, f.consumer(t, "boot-a"))
	f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
}

const mailboxSecondUID = "m~BBBBBBBBBBBBBBBBBBBBBB"

// newMailboxPair is the fixture with a second phone, which the same operator
// carries.
func newMailboxPair(t *testing.T) *mailboxFixture {
	t.Helper()
	const second = "fugaro-mailbox-aurora-b1"
	f := newMailboxFixture(t, "mailbox:\n  keychain_item:\n    \""+mailboxUID+"\": \""+mailboxItem+"\"\n    \""+mailboxSecondUID+"\": \""+second+"\"\n")
	f.keys.Keys[second] = mailboxOtherKey
	return f
}

// writeSecondCancel is the second phone's cancel.
func (f *mailboxFixture) writeSecondCancel(t *testing.T, id string) {
	t.Helper()
	at := mailboxNowMs()
	extra := mailboxActionExtra(mailboxCancelAction("act-"+id, "conf-"+id, at))
	extra["sender"] = mailboxSecondUID
	f.db.Set("mailbox/"+mailboxSecondUID+"/inbox/"+id, f.signed(t, id, extra, at, mailboxOtherKey))
	f.db.Set(rules.PathDevices+"/"+mailboxSecondUID, map[string]any{"name": "phone", "email": "operator@example.com", "role": "admin", "at": "2026-12-01T00:00:00Z"})
}

func (f *mailboxFixture) secondAnswer(id string) string {
	node, _ := f.db.Value("mailbox/" + mailboxSecondUID + "/outbox/" + mailbox.ReplyID(id)).(map[string]any)
	text, _ := node["text"].(string)
	return text
}

// An id with no room for its answer's key stops nothing: not the pass, not the
// other phone, not the next start.
func TestMailboxLongIDsStopNobody(t *testing.T) {
	for _, kind := range []string{"cancel", "expired cancel", "stop"} {
		for _, n := range []int{98, 99, 100} {
			t.Run(kind+"/"+strconv.Itoa(n), func(t *testing.T) {
				f := newMailboxPair(t)
				cancelled := f.cancels(t)
				now := time.Now().UTC().Truncate(time.Second)
				f.db.SetClock(func() time.Time { return now })
				long := strings.Repeat("a", n)
				at := now.UnixMilli()
				want := mailbox.AnswerCancelled.Text()
				switch kind {
				case "cancel":
					f.writeConfirm(t, long, mailboxCancelAction("act-long", "conf-long", at), at)
				case "expired cancel":
					at -= 7 * 60 * 60 * 1000
					f.writeConfirm(t, long, mailboxCancelAction("act-long", "conf-long", at), at)
					want = mailbox.AnswerExpired.Text()
				case "stop":
					f.writeRecord(t, long, map[string]any{"kind": "stop"}, at, mailboxKeyMaterial)
					want = mailboxStopReply
				}
				f.writeSecondCancel(t, "second-1")
				c := f.consumer(t, "boot-a")
				for range 2 {
					if _, err := c.cycle(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				if got := f.secondAnswer("second-1"); got != mailbox.AnswerCancelled.Text() {
					t.Errorf("the second phone was told %q", got)
				}
				if n > 98 {
					want = ""
				}
				if got := f.answered(t, long); got != want {
					t.Errorf("the long id was answered %q, want %q", got, want)
				}
				if wantRuns := map[bool]int{true: 2, false: 1}[kind == "cancel" && n == 98]; len(*cancelled) != wantRuns {
					t.Errorf("cancelled %v, want %d", *cancelled, wantRuns)
				}
				now = now.Add(mailbox.ClaimTTL*time.Millisecond + time.Second)
				f.writeSecondCancel(t, "second-2")
				if _, err := f.consumer(t, "boot-b").cycle(context.Background()); err != nil {
					t.Fatalf("after a restart: %v", err)
				}
				if got := f.secondAnswer("second-2"); got != mailbox.AnswerCancelled.Text() {
					t.Errorf("after a restart the second phone was told %q", got)
				}
			})
		}
	}
}

// A memory an earlier build filled with an answer that can never be sent, and
// one too old to matter, recovers by itself.
func TestMailboxPoisonedOwedAnswersRecover(t *testing.T) {
	f := newMailboxFixture(t, "")
	f.cancels(t)
	memory := f.promptMemory(t)
	for _, owed := range []mailbox.ConfirmOwed{
		{ID: strings.Repeat("a", 100), Mailbox: mailboxUID, At: mailboxNowMs(), Answer: mailbox.AnswerFailed},
		{ID: "old", Mailbox: mailboxSecondUID, At: mailboxNowMs() - mailboxPromptRetentionMs() + 60_000, Answer: mailbox.AnswerFailed},
	} {
		if err := memory.Owe(owed); err != nil {
			t.Fatal(err)
		}
	}
	f.writeCancel(t, "msg-1")
	mailboxPassOver(t, f.consumer(t, "boot-a"))
	f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
	memory = f.promptMemory(t)
	if owed := memory.Owed(mailboxUID); len(owed) != 0 {
		t.Errorf("still owed: %v", owed)
	}
	if err := memory.PruneOwed(mailboxNowMs() + 120_000); err != nil {
		t.Fatal(err)
	}
	if owed := f.promptMemory(t).Owed(mailboxSecondUID); len(owed) != 0 {
		t.Errorf("the old answer is still owed: %v", owed)
	}
}

// An answer that cannot be sent holds back neither the answer after it nor the
// inbox.
func TestMailboxOneOwedAnswerDoesNotStopTheNext(t *testing.T) {
	f := newMailboxFixture(t, "")
	f.cancels(t)
	memory := f.promptMemory(t)
	for _, id := range []string{"owed-1", "owed-2"} {
		if err := memory.Owe(mailbox.ConfirmOwed{ID: id, Mailbox: mailboxUID, At: mailboxNowMs(), Answer: mailbox.AnswerFailed}); err != nil {
			t.Fatal(err)
		}
	}
	f.db.DenyRead("mailbox/" + mailboxUID + "/outbox/" + mailbox.ReplyID("owed-1"))
	f.writeCancel(t, "msg-1")
	mailboxPassOver(t, f.consumer(t, "boot-a"))
	f.wantAnswer(t, "owed-2", mailbox.AnswerFailed)
	f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
	if owed := f.promptMemory(t).Owed(mailboxUID); len(owed) != 1 || owed[0].ID != "owed-1" {
		t.Errorf("owed %v, want the one that could not be sent", owed)
	}
}

func TestMailboxOwedAnswerNeverReachesAnotherMailbox(t *testing.T) {
	f := newMailboxPair(t)
	if err := f.promptMemory(t).Owe(mailbox.ConfirmOwed{ID: "msg-1", Mailbox: mailboxSecondUID, At: mailboxNowMs(), Answer: mailbox.AnswerFailed}); err != nil {
		t.Fatal(err)
	}
	c := f.consumer(t, "boot-a")
	for _, pairing := range c.pairings {
		if pairing.uid == mailboxUID {
			if _, err := c.pass(context.Background(), pairing); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := f.answered(t, "msg-1"); got != "" {
		t.Errorf("the first phone was sent the second's answer: %q", got)
	}
	if owed := f.promptMemory(t).Owed(mailboxSecondUID); len(owed) != 1 {
		t.Errorf("the second phone is owed %v, want its one answer", owed)
	}
}

// One phone's failing pass, and one message left for later, stop nothing else.
func TestMailboxOneFailureServesTheRest(t *testing.T) {
	t.Run("a pairing whose inbox cannot be read", func(t *testing.T) {
		f := newMailboxPair(t)
		f.cancels(t)
		f.db.DenyRead("mailbox/" + mailboxUID + "/inbox")
		f.writeSecondCancel(t, "second-1")
		verdict, err := f.consumer(t, "boot-a").cycle(context.Background())
		if err == nil || !verdict.served {
			t.Errorf("err = %v, served %v: want the failure reported and the loop kept going", err, verdict.served)
		}
		if got := f.secondAnswer("second-1"); got != mailbox.AnswerCancelled.Text() {
			t.Errorf("the second phone was told %q", got)
		}
	})
	t.Run("a registration the database refuses", func(t *testing.T) {
		f := newMailboxFixture(t, "")
		f.cancels(t)
		f.db.Deny(pairPushPath(mailboxUID))
		f.writeRecord(t, "reg-1", mailboxRegistration(mailboxRegistrationToken, "ios", nil), mailboxNowMs()-1000, mailboxKeyMaterial)
		f.writeCancel(t, "msg-1")
		verdict, err := f.consumer(t, "boot-a").cycle(context.Background())
		if err == nil || !verdict.served {
			t.Errorf("err = %v, served %v: want the registration reported and the loop kept going", err, verdict.served)
		}
		f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
	})
}

// A second computer has neither the first one's ledger nor its spent ids: the
// answer in the outbox is what tells it.
func TestMailboxAnotherComputerDoesNotRunAnAnsweredAction(t *testing.T) {
	f := newMailboxFixture(t, "")
	cancelled := f.cancels(t)
	now := time.Now().UTC().Truncate(time.Second)
	f.db.SetClock(func() time.Time { return now })
	f.phoneOf(t, accessOperator, accesslib.RoleViewer, accessRepoA)
	f.writeCancel(t, "msg-1")
	mailboxPassOver(t, f.consumer(t, "computer-a"))
	f.wantAnswer(t, "msg-1", mailbox.AnswerRoleRefused)

	f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	now = now.Add(mailbox.ClaimTTL*time.Millisecond + time.Second)
	b := f.consumer(t, "computer-b")
	outbox := "mailbox/" + mailboxUID + "/outbox/" + mailbox.ReplyID("msg-1")
	f.db.DenyRead(outbox)
	if _, err := b.pass(context.Background(), b.pairings[0]); !errors.As(err, new(mailboxLeft)) {
		t.Fatalf("err = %v, want the message left for the next pass", err)
	}
	if len(*cancelled) != 0 || b.ledger.Holds(mailboxUID, "msg-1") {
		t.Fatalf("cancelled %v: an outbox that cannot be read must run and record nothing", *cancelled)
	}
	f.db.DenyRead("")
	if pass := mailboxPassOver(t, b); pass.verdict.duplicates != 1 {
		t.Errorf("duplicates = %d, want the answered message counted as one", pass.verdict.duplicates)
	}
	if len(*cancelled) != 0 {
		t.Errorf("the second computer ran %v", *cancelled)
	}
	f.wantAnswer(t, "msg-1", mailbox.AnswerRoleRefused)
}

// The ids are spent before the action, on disk: a process that dies in it must
// not find them unspent.
func TestMailboxIDsAreSpentBeforeTheActionRuns(t *testing.T) {
	f := newMailboxFixture(t, "")
	f.cancels(t)
	ran := false
	mailboxCancelRun = func(context.Context, *mailboxConsumer, string) (mailbox.ActionAnswer, error) {
		ran = true
		memory := f.promptMemory(t)
		if !memory.Spent(mailbox.ConfirmLedgerConfirmation, "conf-msg-1") || !memory.Spent(mailbox.ConfirmLedgerAction, "act-msg-1") {
			t.Error("the action runs with its ids unspent")
		}
		return mailbox.AnswerCancelled, nil
	}
	f.writeCancel(t, "msg-1")
	mailboxPassOver(t, f.consumer(t, "boot-a"))
	if !ran {
		t.Fatal("nothing ran")
	}
}

func TestMailboxUnwritableMemoryLeavesTheMessage(t *testing.T) {
	f := newMailboxFixture(t, "")
	cancelled := f.cancels(t)
	c := f.consumer(t, "boot-a")
	blocked := filepath.Join(c.memory.Path(), "in-the-way")
	if err := os.MkdirAll(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	f.writeCancel(t, "msg-1")
	if _, err := c.pass(context.Background(), c.pairings[0]); !errors.As(err, new(mailboxLeft)) {
		t.Fatalf("err = %v, want the message left for the next pass", err)
	}
	if len(*cancelled) != 0 {
		t.Fatalf("cancelled %v", *cancelled)
	}
	if err := os.RemoveAll(c.memory.Path()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // the ledger refuses a clock that steps back, and the fake's is only as fine as a request
	mailboxPassOver(t, c)
	f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
}

// `gh`'s exit code does not say whether the pull request merged; GitHub does.
func TestMailboxMergeAnswerIsWhatGitHubSays(t *testing.T) {
	for name, tc := range map[string]struct {
		exit, state string
		want        mailbox.ActionAnswer
	}{
		"merged":                       {"0", "MERGED", mailbox.AnswerMerged},
		"only queued":                  {"0", "OPEN", mailbox.AnswerMergeUnconfirmed},
		"accepted, state unreadable":   {"0", "", mailbox.AnswerMergeUnconfirmed},
		"merged, then gh failed":       {"1", "MERGED", mailbox.AnswerMerged},
		"refused":                      {"1", "OPEN", mailbox.AnswerFailed},
		"gh failed, state unreadable":  {"1", "", mailbox.AnswerMergeUnconfirmed},
		"gh failed on a closed one":    {"1", "CLOSED", mailbox.AnswerFailed},
		"accepted, closed not merged?": {"0", "CLOSED", mailbox.AnswerMergeUnconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMailboxFixture(t, "")
			f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
			state := "echo '{\"state\":\"" + tc.state + "\"}'"
			if tc.state == "" {
				state = "exit 1"
			}
			testutil.FakeCommand(t, "gh", "case \"$*\" in\n"+
				"*\"pr merge\"*) exit "+tc.exit+" ;;\n"+
				"*headRefOid*) echo '{\"headRefOid\":\""+mailboxHeadSHA+"\"}' ;;\n"+
				"*state*) "+state+" ;;\nesac\n")
			f.writeMerge(t, "msg-1")
			mailboxPassOver(t, f.consumer(t, "boot-a"))
			f.wantAnswer(t, "msg-1", tc.want)
		})
	}
}

// An implicit admin is one by the config as it is now, not as it was when the
// command started.
func TestMailboxImplicitAdminIsReadAtDecisionTime(t *testing.T) {
	f := newMailboxFixture(t, "")
	cancelled := f.cancels(t)
	f.phoneOf(t, accessOperator, accesslib.RoleOperator, accessRepoA)
	f.db.Set(accesslib.PathNode, nil)
	path := os.Getenv("FUGARO_CONFIG")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f.appendConfig(t, "terraform:\n  budget_admins: ['"+accessOperator+"']\n")
	c := f.consumer(t, "boot-a")
	f.writeCancel(t, "msg-1")
	mailboxPassOver(t, c)
	f.wantAnswer(t, "msg-1", mailbox.AnswerCancelled)
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeCancel(t, "msg-2")
	mailboxPassOver(t, c)
	f.wantAnswer(t, "msg-2", mailbox.AnswerRoleRefused)
	if len(*cancelled) != 1 {
		t.Errorf("cancelled %v, want the one while the person was an admin", *cancelled)
	}
}

// hookedBackend is a backend whose execution keeps running through a cancel.
type hookedBackend struct {
	backend.Backend
	onRead func()
}

func (b hookedBackend) Execution(ctx context.Context, name string) (backend.Execution, error) {
	if b.onRead != nil {
		b.onRead()
	}
	return b.Backend.Execution(ctx, name)
}

func (b hookedBackend) Cancel(context.Context, string) error { return nil }

func TestMailboxCancelIsNotCalledStoppedEarly(t *testing.T) {
	const id = "20260927-100000-abcd"
	open := func(t *testing.T) (*cloudFixture, *cloudEnv, string) {
		t.Helper()
		noAgentSession(t)
		f := newLaunchBudget(t, "off").cloudFixture
		exec := seedRun(t, f, id, "", "", true)
		f.run.SetState(exec, backend.StateRunning)
		bucket, err := blobx.Open(context.Background(), f.bucket)
		if err != nil {
			t.Fatal(err)
		}
		env := envOn(t, f, bucket)
		t.Cleanup(env.Close)
		return f, env, exec
	}
	t.Run("an execution that keeps running", func(t *testing.T) {
		prev := nowStopWait
		nowStopWait = 20 * time.Millisecond
		t.Cleanup(func() { nowStopWait = prev })
		_, env, _ := open(t)
		env.be = hookedBackend{Backend: env.be}
		var out bytes.Buffer
		o := &cancelOptions{poll: time.Millisecond, floorSet: true, asJSON: true, confirmStop: true}
		if err := cancelRun(context.Background(), env, o, appSlug+"/"+id, &out, io.Discard, nil); err != nil {
			t.Fatal(err)
		}
		var result cancelResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if got := mailboxCancelAnswer(result); got != mailbox.AnswerCancelUnconfirmed {
			t.Errorf("%+v is answered %s", result, got)
		}
	})
	t.Run("a run that pauses itself while the cancel waits", func(t *testing.T) {
		f, env, exec := open(t)
		env.be = hookedBackend{Backend: env.be, onRead: func() { pausedRunRecord(t, f, id, exec) }}
		got, err := cancelFromMailbox(context.Background(), &mailboxConsumer{lc: env.lc, env: env}, appSlug+"/"+id)
		if err != nil || got != mailbox.AnswerCancelUnconfirmed {
			t.Errorf("cancelFromMailbox = %s, %v", got, err)
		}
	})
}

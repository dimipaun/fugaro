package cli

//fugaro:labels mailbox,access,cancel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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
			mend := breaks(f, signer)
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

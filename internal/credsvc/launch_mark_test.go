package credsvc

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

func marksOf(t *testing.T, store IssuanceStore) LaunchMarks {
	t.Helper()
	m, ok := store.(LaunchMarks)
	if !ok {
		t.Fatalf("the issuance store is not a LaunchMarks")
	}
	return m
}

func startingMark(nonce string) launchMark {
	return launchMark{Caller: testLauncherAccount, State: launchStarting, At: testNow(), Nonce: nonce}
}

func markPath(t *testing.T) string {
	t.Helper()
	p, err := launchMarkPath(ticketTestSlug, ticketTestRun())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLaunchMarkIsCreateOnly(t *testing.T) {
	_, _, store := ticketStore(t)
	marks := marksOf(t, store)
	ctx, run := context.Background(), ticketTestRun()

	if err := marks.CreateLaunchMark(ctx, ticketTestSlug, run, startingMark("one")); err != nil {
		t.Fatalf("the first create: %v", err)
	}
	if err := marks.CreateLaunchMark(ctx, ticketTestSlug, run, startingMark("two")); !errors.Is(err, ErrLaunchMarkMoved) {
		t.Fatalf("a second create answers %v, want %v", err, ErrLaunchMarkMoved)
	}
	m, etag, found, err := marks.GetLaunchMark(ctx, ticketTestSlug, run)
	if err != nil || !found || m.Nonce != "one" {
		t.Fatalf("the mark reads %+v found %v err %v, want the first one's", m, found, err)
	}
	if err := marks.UpdateLaunchMark(ctx, ticketTestSlug, run, "a-stale-etag", startingMark("two")); !errors.Is(err, ErrLaunchMarkMoved) {
		t.Errorf("an update on a stale ETag answers %v, want %v", err, ErrLaunchMarkMoved)
	}
	if err := marks.DeleteLaunchMark(ctx, ticketTestSlug, run, "a-stale-etag"); !errors.Is(err, ErrLaunchMarkMoved) {
		t.Errorf("a delete on a stale ETag answers %v, want %v", err, ErrLaunchMarkMoved)
	}
	if err := marks.UpdateLaunchMark(ctx, ticketTestSlug, run, etag, launchMark{Caller: m.Caller, State: launchStarted, At: m.At, Nonce: "one"}); err != nil {
		t.Fatalf("the update on the ETag it read: %v", err)
	}
	_, etag, _, _ = marks.GetLaunchMark(ctx, ticketTestSlug, run)
	if err := marks.DeleteLaunchMark(ctx, ticketTestSlug, run, etag); err != nil {
		t.Fatalf("the delete on the ETag it read: %v", err)
	}
	if _, _, found, _ := marks.GetLaunchMark(ctx, ticketTestSlug, run); found {
		t.Errorf("the mark is still there after its delete")
	}
}

func TestLaunchMarkUnrecognisedStateIsLaunched(t *testing.T) {
	_, db, store := ticketStore(t)
	db.Set(markPath(t), map[string]any{"caller": testLauncherAccount, "state": "a-state-from-later", "nonce": "n", "extra": 1})
	m, _, found, err := marksOf(t, store).GetLaunchMark(context.Background(), ticketTestSlug, ticketTestRun())
	if err != nil || !found {
		t.Fatalf("reading it: found %v err %v", found, err)
	}
	if m.State != launchStarted {
		t.Errorf("an unrecognised state reads as %q, want %q", m.State, launchStarted)
	}
}

// The table of D4609, one row each.
func TestLaunchMarkAmbiguousIsRelaunchable(t *testing.T) {
	now := testNow().Add(10 * time.Minute)
	other := "another-" + testLauncherAccount
	for _, c := range []struct {
		name   string
		mark   *launchMark
		caller string
		want   launchExit
	}{
		{"no mark", nil, testLauncherAccount, exitCreate},
		{"starting within the lease", &launchMark{Caller: testLauncherAccount, State: launchStarting, At: now.Add(-time.Minute)}, testLauncherAccount, exitLaunched},
		{"starting past the lease, same caller", &launchMark{Caller: testLauncherAccount, State: launchStarting, At: now.Add(-launchMarkLease - time.Second)}, testLauncherAccount, exitTakeover},
		{"starting past the lease, another caller", &launchMark{Caller: testLauncherAccount, State: launchStarting, At: now.Add(-launchMarkLease - time.Second)}, other, exitLaunched},
		{"ambiguous, same caller", &launchMark{Caller: testLauncherAccount, State: launchAmbiguous, At: now}, testLauncherAccount, exitTakeover},
		{"ambiguous, another caller", &launchMark{Caller: testLauncherAccount, State: launchAmbiguous, At: now}, other, exitLaunched},
		{"started", &launchMark{Caller: testLauncherAccount, State: launchStarted, At: now.Add(-time.Hour)}, testLauncherAccount, exitLaunched},
		{"unrecognised", &launchMark{Caller: testLauncherAccount, State: "from-later", At: now.Add(-time.Hour)}, testLauncherAccount, exitLaunched},
	} {
		m := c.mark
		if m != nil && m.State == "from-later" {
			m.State = launchStarted // what the reader makes of it
		}
		if got := launchMarkExit(m, c.caller, now); got != c.want {
			t.Errorf("%s: exit %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLaunchMarkReadFailureFailsClosed(t *testing.T) {
	_, db, store := ticketStore(t)
	if err := store.Put(context.Background(), ticketTestSlug, ticketTestRun(), ticketRecord(testLauncherAccount)); err != nil {
		t.Fatal(err)
	}
	db.DenyRead(markPath(t))
	assertMarkStoreErrors(t, store)
}

func TestLaunchMarkUndecodableFailsClosed(t *testing.T) {
	_, db, store := ticketStore(t)
	if err := store.Put(context.Background(), ticketTestSlug, ticketTestRun(), ticketRecord(testLauncherAccount)); err != nil {
		t.Fatal(err)
	}
	db.Set(markPath(t), "not an object")
	assertMarkStoreErrors(t, store)
}

func assertMarkStoreErrors(t *testing.T, store IssuanceStore) {
	t.Helper()
	ctx, run := context.Background(), ticketTestRun()
	var serr *identitywire.StoreError
	if err := store.Put(ctx, ticketTestSlug, run, ticketRecord(testLauncherAccount)); !errors.As(err, &serr) {
		t.Errorf("Put answers %v, want a *identitywire.StoreError", err)
	}
	if err := marksOf(t, store).PutLaunch(ctx, ticketTestSlug, run, ticketRecord(testLauncherAccount), startingMark("n")); !errors.As(err, &serr) {
		t.Errorf("PutLaunch answers %v, want a *identitywire.StoreError", err)
	}
	if rec, found, _ := store.Get(ctx, ticketTestSlug, run); !found || rec.Caller != testLauncherAccount {
		t.Errorf("the record changed under a refused write")
	}
}

func TestTicketRefusesALaunchedRun(t *testing.T) {
	for _, withRecord := range []bool{true, false} {
		f := newTickets(t)
		if withRecord {
			rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
			f.issued(t, rec, body)
		}
		if err := marksOf(t, f.store).CreateLaunchMark(context.Background(), f.slug, f.run, startingMark("n")); err != nil {
			t.Fatal(err)
		}
		before := f.db.Value(identitywire.PathRecord(f.slug, f.run))

		rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
		e := f.refused(t, rec, body, testLauncherAccount, StatusRequestRefused, identitywire.RefusalRecordTaken, ErrorRequestRefused)
		if !strings.HasSuffix(e.Message, "this run was launched through the credentials service; a new attempt takes a new run id") {
			t.Errorf("record %v: the refusal reads %q", withRecord, e.Message)
		}
		if after := f.db.Value(identitywire.PathRecord(f.slug, f.run)); !reflect.DeepEqual(before, after) {
			t.Errorf("record %v: the refused ask changed the record", withRecord)
		}
	}
}

// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package keyservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const paidSubscription = "sub-acme.example"

// charge delivers a transaction Paddle made itself on a subscription it already
// bills: a renewal, or the charge for a seat added part-way through a term.
func (f *fixture) charge(id string, at time.Time, seats, days int) int {
	f.t.Helper()
	body := renewalBody(f.t, Event{
		ID: id, Type: EventPurchase, OccurredAt: at, Transaction: "txn-" + id, Subscription: paidSubscription,
		Organisation: "acme.example", WorkspaceID: workspaceID, Email: buyerAddress("acme.example"), Seats: seats, TermDays: days,
	})
	return f.deliverRaw(body, signEvent(f.secret, f.now, body)).Code
}

func (f *fixture) paidThrough(want time.Time) {
	f.t.Helper()
	sub, held, err := f.store.Subscription(context.Background(), paidSubscription)
	if err != nil || !held {
		f.t.Fatalf("reading the subscription back (held=%v, err=%v)", held, err)
	}
	if !sub.Expires.Equal(want) {
		f.t.Errorf("the subscription ends at %s, want %s", sub.Expires, want)
	}
	if got := f.onlyEntitlement(f.t).EndsAt; !got.Equal(want) {
		f.t.Errorf("the licence ends at %s, want %s", got, want)
	}
}

// TestALateRenewalStillExtendsTheLicence: the money bought its period whatever
// arrived before it, and the later event's own state stands.
func TestALateRenewalStillExtendsTheLicence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		later Event
		check func(Subscription) bool
	}{
		{"a seat change", Event{Type: EventSeatChange, Seats: 6, TermDays: 30}, func(s Subscription) bool { return s.Seats == 6 }},
		{"a cancellation", Event{Type: EventCancellation}, func(s Subscription) bool { return s.Cancelled && s.Seats == 5 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.purchase("evt-1", "acme.example", 5, 30)
			f.advance(29 * day)
			paid := f.now
			f.advance(time.Minute)
			tc.later.ID, tc.later.Organisation = "evt-2", "acme.example"
			if rec := f.event(tc.later); rec.Code != http.StatusOK {
				t.Fatalf("%s was answered %d, want 200", tc.name, rec.Code)
			}
			if code := f.charge("evt-3", paid, 5, 30); code != http.StatusOK {
				t.Fatalf("the late renewal was answered %d, want 200", code)
			}
			f.paidThrough(paid.Add(30 * day))
			sub, _, _ := f.store.Subscription(context.Background(), paidSubscription)
			if !tc.check(sub) || !sub.At.Equal(paid.Add(time.Minute)) {
				t.Errorf("the late renewal undid %s: %+v", tc.name, sub)
			}
		})
	}
}

// TestAPartPeriodChargeDoesNotExtendTheTerm: a seat added on day 17 is billed to
// the term's own end.
func TestAPartPeriodChargeDoesNotExtendTheTerm(t *testing.T) {
	for _, term := range []int{30, 365} {
		f := newFixture(t)
		f.purchase("evt-1", "acme.example", 5, term)
		end := f.now.Add(time.Duration(term) * day)
		f.advance(17 * day)
		if code := f.charge("evt-2", f.now, 6, term-17); code != http.StatusOK {
			t.Fatalf("the charge was answered %d, want 200", code)
		}
		f.paidThrough(end)
		// Nor does one whose period ends sooner take any of it off.
		if code := f.charge("evt-3", f.now, 6, 3); code != http.StatusOK {
			t.Fatalf("the short charge was answered %d, want 200", code)
		}
		f.paidThrough(end)
	}
}

// meanwhile runs do in the background and waits a moment for it, so that it
// lands inside the caller's work unless something holds it back.
func meanwhile(do func()) (wait func()) {
	done := make(chan struct{})
	go func() { defer close(done); do() }()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
	}
	return func() { <-done }
}

type hookedMailer struct {
	Mailer
	hook func()
}

func (m *hookedMailer) Send(ctx context.Context, msg Message) error {
	if hook := m.hook; hook != nil {
		m.hook = nil
		hook()
	}
	return m.Mailer.Send(ctx, msg)
}

type hookedPaddle struct {
	Paddle
	hook func()
}

func (p *hookedPaddle) Cancel(ctx context.Context, id string) error {
	p.hook()
	return p.Paddle.Cancel(ctx, id)
}

// TestARenewalDuringASeatChangeIsKept: the seat change mints and mails between
// its read of the subscription and its write.
func TestARenewalDuringASeatChangeIsKept(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	f.advance(29 * day)
	wait := func() { t.Error("the seat change mailed nothing, so nothing arrived during it") }
	f.svc.mail = &hookedMailer{Mailer: f.svc.mail, hook: func() {
		wait = meanwhile(func() {
			if code := f.charge("evt-3", f.now, 6, 30); code != http.StatusOK {
				t.Errorf("the renewal was answered %d, want 200", code)
			}
		})
	}}
	if rec := f.event(Event{ID: "evt-2", Type: EventSeatChange, Organisation: "acme.example", Seats: 6, TermDays: 30}); rec.Code != http.StatusOK {
		t.Fatalf("the seat change was answered %d, want 200", rec.Code)
	}
	wait()
	f.paidThrough(f.now.Add(30 * day))
}

// TestARenewalDuringADeletionIsKept: the deletion asks the merchant between its
// read of the subscription and its write.
func TestARenewalDuringADeletionIsKept(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	f.advance(29 * day)
	f.svc.paddle = &hookedPaddle{Paddle: f.svc.paddle, hook: func() {
		if code := f.charge("evt-2", f.now, 5, 30); code != http.StatusOK {
			t.Errorf("the renewal was answered %d, want 200", code)
		}
	}}
	if err := f.svc.cancelSubscriptionsOf(context.Background(), "acme.example"); err != nil {
		t.Fatal(err)
	}
	f.paidThrough(f.now.Add(30 * day))
	if sub, _, _ := f.store.Subscription(context.Background(), paidSubscription); !sub.Cancelled {
		t.Error("the deletion left the subscription running")
	}
}

// TestAChargeBeforeItsSeatChangeStillReissuesTheKey: Paddle promises no order
// between the two, and the key is reissued by the seat change alone.
func TestAChargeBeforeItsSeatChangeStillReissuesTheKey(t *testing.T) {
	for name, sinceCharge := range map[string]time.Duration{"dated after the charge": time.Second, "dated before it": -time.Second} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.boughtEvent(t, purchaseEvent("evt-1", "acme.example", 5, 30))
			f.bind("acme.example", paidSubscription)
			keys := len(f.records())
			f.advance(17 * day)
			charged := f.now
			if code := f.charge("evt-2", charged, 6, 13); code != http.StatusOK {
				t.Fatalf("the charge was answered %d, want 200", code)
			}
			f.advance(time.Minute)
			if rec := f.event(Event{ID: "evt-3", Type: EventSeatChange, Organisation: "acme.example", Seats: 6, OccurredAt: charged.Add(sinceCharge)}); rec.Code != http.StatusOK {
				t.Fatalf("the seat change was answered %d, want 200", rec.Code)
			}
			if got := len(f.records()); got != keys+1 {
				t.Errorf("the record holds %d key(s), want %d: six seats were paid for", got, keys+1)
			}
			if sub, _, _ := f.store.Subscription(context.Background(), paidSubscription); sub.Seats != 6 {
				t.Errorf("the subscription holds %d seat(s), want 6", sub.Seats)
			}
		})
	}
}

// TestACancellationDatedBeforeAChargeStillCancels: a payment says nothing about
// whether the subscription runs on.
func TestACancellationDatedBeforeAChargeStillCancels(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	f.advance(17 * day)
	if code := f.charge("evt-2", f.now, 6, 13); code != http.StatusOK {
		t.Fatalf("the charge was answered %d, want 200", code)
	}
	if rec := f.event(Event{ID: "evt-3", Type: EventCancellation, Organisation: "acme.example", OccurredAt: f.now.Add(-time.Second)}); rec.Code != http.StatusOK {
		t.Fatalf("the cancellation was answered %d, want 200", rec.Code)
	}
	if sub, _, _ := f.store.Subscription(context.Background(), paidSubscription); !sub.Cancelled {
		t.Error("the cancellation was dropped, want the subscription cancelled")
	}
}

// TestAPartPeriodChargeKeepsTheTermBought: a month left of a year is not a
// monthly plan, and a renewal for another term is.
func TestAPartPeriodChargeKeepsTheTermBought(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 365)
	term := func(want int) {
		t.Helper()
		if sub, _, _ := f.store.Subscription(context.Background(), paidSubscription); sub.TermDays != want {
			t.Errorf("the subscription stands for %d day(s), want %d", sub.TermDays, want)
		}
	}
	f.advance(335 * day)
	if code := f.charge("evt-2", f.now, 6, 30); code != http.StatusOK {
		t.Fatalf("the charge was answered %d, want 200", code)
	}
	term(365)
	f.advance(30 * day)
	if code := f.charge("evt-3", f.now, 6, 30); code != http.StatusOK {
		t.Fatalf("the renewal was answered %d, want 200", code)
	}
	term(30)
}

// TestASeatChangeBetweenTwoTermsIsKept: the renewal may still be on its way, and
// the next key is minted for the seats the record holds.
func TestASeatChangeBetweenTwoTermsIsKept(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	keys := len(f.records())
	f.advance(30 * day)
	renewed := f.now
	f.advance(time.Second)
	if rec := f.event(Event{ID: "evt-2", Type: EventSeatChange, Organisation: "acme.example", Seats: 6}); rec.Code != http.StatusOK {
		t.Fatalf("the seat change was answered %d, want 200", rec.Code)
	}
	if code := f.charge("evt-3", renewed, 6, 30); code != http.StatusOK {
		t.Fatalf("the renewal was answered %d, want 200", code)
	}
	f.paidThrough(renewed.Add(30 * day))
	if sub, _, _ := f.store.Subscription(context.Background(), paidSubscription); sub.Seats != 6 {
		t.Errorf("the subscription holds %d seat(s), want 6", sub.Seats)
	}
	if got := len(f.records()); got != keys {
		t.Errorf("the record holds %d key(s), want %d: nothing is minted for an ended term", got, keys)
	}
}

// TestASeatBoughtInThePortalReachesTheInstallation: the portal sells for its own
// workspace id and the key is bound to the customer's project, so a reissue
// takes the binding from the key it replaces and not from the event.
func TestASeatBoughtInThePortalReachesTheInstallation(t *testing.T) {
	const portalWorkspace = "ws-portal-1"
	seats := func(f *fixture, id string, want int) {
		t.Helper()
		if rec := f.event(Event{ID: id, Type: EventSeatChange, Organisation: "acme.example", WorkspaceID: portalWorkspace, Seats: want}); rec.Code != http.StatusOK {
			t.Fatalf("the seat change was answered %d, want 200", rec.Code)
		}
		if got := f.onlyEntitlement(t).Seats; got != want {
			t.Errorf("the licence carries %d seat(s), want %d", got, want)
		}
	}
	f := newFixture(t)
	bought := purchaseEvent("evt-1", "acme.example", 1, 30)
	bought.WorkspaceID = portalWorkspace
	f.boughtEvent(t, bought)

	// Before the binding there is no key to replace, and none is mailed.
	f.advance(time.Minute)
	seats(f, "evt-2", 4)
	if got := len(f.records()); got != 0 {
		t.Fatalf("a seat change before the binding recorded %d key(s), want none", got)
	}
	if key := f.bind("acme.example", paidSubscription); key.Seats != 4 {
		t.Errorf("the first key carries %d seat(s), want the 4 bought", key.Seats)
	}

	// A key handed out at sign-in is the newest and names the portal's workspace.
	f.advance(time.Minute)
	f.svc.mintsV1 = f.recording
	if _, err := f.svc.signInMint(context.Background(), paidSubscription, "account-1"); err != nil {
		t.Fatalf("signing in: %v", err)
	}
	f.advance(time.Minute)
	seats(f, "evt-3", 6)
	records := f.records()
	key := records[len(records)-1]
	state, held, err := f.store.KeyState(context.Background(), key.KeyID)
	if err != nil || !held {
		t.Fatalf("reading the new key's state (held=%v, err=%v)", held, err)
	}
	if len(records) != 3 || key.Seats != 6 || state.WorkspaceID != workspaceID {
		t.Errorf("%d key(s), the newest for %d seat(s) bound to %q, want 3, 6 and %q", len(records), key.Seats, state.WorkspaceID, workspaceID)
	}
}

func TestASeatChangeOnARevokedLicenceMintsNoKey(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 365)
	for _, e := range []Event{
		{ID: "evt-refund", Type: EventRefund, Subscription: "sub-acme.example"},
		{ID: "evt-seats", Type: EventSeatChange, Subscription: "sub-acme.example", Organisation: "acme.example", WorkspaceID: workspaceID, Seats: 4},
	} {
		f.advance(time.Minute)
		if rec := f.event(e); rec.Code != http.StatusOK {
			t.Fatalf("%s was answered %d, want 200: %s", e.ID, rec.Code, rec.Body.String())
		}
	}
	if got := len(f.records()); got != 1 {
		t.Errorf("the licence holds %d key(s), want only the one the refund withdrew", got)
	}
}

// TestSeatEventsOutOfOrderKeepTheNewest: five seats, six, and five again.
func TestSeatEventsOutOfOrderKeepTheNewest(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	f.advance(time.Hour)
	for _, e := range []Event{
		{ID: "evt-3", Seats: 5, OccurredAt: f.now},
		{ID: "evt-2", Seats: 6, OccurredAt: f.now.Add(-time.Minute)},
	} {
		e.Type, e.Organisation = EventSeatChange, "acme.example"
		if rec := f.event(e); rec.Code != http.StatusOK {
			t.Fatalf("%s was answered %d, want 200", e.ID, rec.Code)
		}
	}
	if sub, _, _ := f.store.Subscription(context.Background(), paidSubscription); sub.Seats != 5 {
		t.Errorf("the subscription holds %d seat(s), want the newest event's 5", sub.Seats)
	}
}

// TestACancellationAlwaysCancels: Paddle may send an update dated after the
// cancellation first, and a cancelled subscription never runs again.
func TestACancellationAlwaysCancels(t *testing.T) {
	for name, wait := range map[string]time.Duration{"inside the term": day, "after it": 30 * day} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.purchase("evt-1", "acme.example", 5, 30)
			f.advance(wait)
			f.event(Event{ID: "evt-3", Type: EventSeatChange, Organisation: "acme.example", Seats: 6})
			f.event(Event{ID: "evt-2", Type: EventCancellation, Organisation: "acme.example", OccurredAt: f.now.Add(-time.Second)})
			sub, _, _ := f.store.Subscription(context.Background(), paidSubscription)
			if !sub.Cancelled || !sub.At.Equal(f.now) {
				t.Errorf("cancelled=%v at %s, want true at the newest event's %s", sub.Cancelled, sub.At, f.now)
			}
		})
	}
}

// TestAFailedSeatChangeLeavesNoSeatsBehind: six seats whose key could not be
// mailed, and five again before the retry.
func TestAFailedSeatChangeLeavesNoSeatsBehind(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	f.advance(time.Hour)
	mail := f.svc.mail
	f.svc.mail = failingMailer{}
	if rec := f.event(Event{ID: "evt-2", Type: EventSeatChange, Organisation: "acme.example", Seats: 6}); rec.Code == http.StatusOK {
		t.Fatal("a seat change whose mail failed was answered 200, want the merchant to retry")
	}
	f.svc.mail = mail
	f.advance(time.Minute)
	f.event(Event{ID: "evt-3", Type: EventSeatChange, Organisation: "acme.example", Seats: 5})
	if got := f.onlyEntitlement(t).Seats; got != 5 {
		t.Errorf("the licence carries %d seat(s), want 5", got)
	}
}

type failingMailer struct{}

func (failingMailer) Send(context.Context, Message) error { return errors.New("no mail today") }

// TestAnEventDoesNotUndoARevocation: operations revoke outside the events' lock.
func TestAnEventDoesNotUndoARevocation(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	f.advance(29 * day)
	f.svc.docs = &racingDocs{Docs: f.svc.docs, spy: f.docs, before: func(*docsSpy) {
		licence := f.onlyEntitlement(t)
		licence.Status = entitlementRevoked
		f.seed(entitlementsCollection, licence.ID, licence)
	}}
	if code := f.charge("evt-2", f.now, 5, 30); code != http.StatusOK {
		t.Fatalf("the renewal was answered %d, want 200", code)
	}
	licence := f.onlyEntitlement(t)
	if licence.Status != entitlementRevoked || !licence.EndsAt.Equal(f.now.Add(30*day)) {
		t.Errorf("the licence is %q until %s, want it revoked and its term moved", licence.Status, licence.EndsAt)
	}
}

// money is one body with the amount, the billing period and any credit a case
// states, which the canonical event has no field for.
func (f *fixture) money(t *testing.T, e Event, amount string, starts, ends time.Time, credit ...string) *httptest.ResponseRecorder {
	t.Helper()
	e.OccurredAt = f.now
	var body map[string]any
	if err := json.Unmarshal(paddleBody(t, e), &body); err != nil {
		t.Fatal(err)
	}
	data := body["data"].(map[string]any)
	delete(data, "details")
	totals := map[string]any{"grand_total": amount}
	if len(credit) > 0 {
		totals["credit"] = credit[0]
	}
	data["totals"] = totals
	if e.Type == EventPurchase {
		data["billing_period"] = map[string]any{"starts_at": starts.Format(time.RFC3339), "ends_at": ends.Format(time.RFC3339)}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return f.deliverRaw(encoded, signEvent(f.secret, f.now, encoded))
}

// TestOnlyAFullRefundRevokesTheLicence: the owner's ruling of 2026-12-26. Full
// means everything charged for the period that is running.
func TestOnlyAFullRefundRevokesTheLicence(t *testing.T) {
	const sub = "sub-acme.example"
	refund := func(id, transaction string) Event {
		return Event{ID: id, Type: EventRefund, Subscription: sub, Transaction: transaction}
	}
	type step struct {
		event   Event
		amount  string
		revoked bool
	}
	cases := map[string][]step{
		"the seat bought later, then the rest": {
			{refund("r1", "txn-seat"), "2000", false},
			{refund("r2", "txn-"+sub), "12000", true},
		},
		"parts that add up": {
			{refund("r1", "txn-"+sub), "5000", false},
			{refund("r2", "txn-"+sub), "7000", false},
			{refund("r3", "txn-seat"), "2000", true},
		},
		"a credit is not money returned": {
			{Event{ID: "a1", Type: "credit", Subscription: sub, Transaction: "txn-" + sub}, "3000", false},
			{refund("r1", "txn-"+sub), "9000", false},
			{refund("r2", "txn-seat"), "2000", false},
		},
		"credits alone": {
			{Event{ID: "a1", Type: "credit", Subscription: sub, Transaction: "txn-" + sub}, "12000", false},
			{Event{ID: "a2", Type: "credit", Subscription: sub, Transaction: "txn-seat"}, "2000", false},
		},
		"a chargeback of one seat": {
			{Event{ID: "c1", Type: EventChargeback, Subscription: sub, Transaction: "txn-seat"}, "2000", true},
		},
	}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.purchase("evt-1", "acme.example", 5, 30)
			ends := f.now.Add(30 * 24 * time.Hour)
			f.advance(24 * time.Hour)
			seat := Event{ID: "evt-seat", Type: EventPurchase, Subscription: sub, Transaction: "txn-seat", Organisation: "acme.example", WorkspaceID: workspaceID, Seats: 1}
			if rec := f.money(t, seat, "2000", f.now, ends); rec.Code != http.StatusOK {
				t.Fatalf("the seat's charge was answered %d: %s", rec.Code, rec.Body)
			}
			for _, step := range steps {
				f.advance(time.Hour)
				if rec := f.money(t, step.event, step.amount, time.Time{}, time.Time{}); rec.Code != http.StatusOK {
					t.Fatalf("%s was answered %d: %s", step.event.ID, rec.Code, rec.Body)
				}
				licence := f.onlyEntitlement(t)
				if revoked := licence.Status == entitlementRevoked; revoked != step.revoked || (len(f.revocations()) > 0) != step.revoked {
					t.Errorf("after %s the licence is %s with %d key(s) withdrawn, want revoked=%v", step.event.ID, licence.Status, len(f.revocations()), step.revoked)
				}
			}
		})
	}
}

// Paddle's own proration credit for a seat change is not money returned: the
// charge for the new seats is stated after it, so counting it would count it twice.
func TestAProrationCreditAfterAPartialRefundKeepsTheLicence(t *testing.T) {
	const sub = "sub-acme.example"
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	ends := f.now.Add(30 * 24 * time.Hour)
	charge := Event{ID: "evt-seats", Type: EventPurchase, Subscription: sub, Transaction: "txn-seats", Organisation: "acme.example", WorkspaceID: workspaceID, Seats: 2}
	for _, step := range []struct {
		event  Event
		amount string
	}{
		{Event{ID: "r1", Type: EventRefund, Subscription: sub, Transaction: "txn-" + sub}, "3000"},
		{Event{ID: "a1", Type: "credit", Subscription: sub, Transaction: "txn-" + sub}, "9000"},
		{charge, "5000"},
		{Event{ID: "r2", Type: EventRefund, Subscription: sub, Transaction: "txn-seats"}, "5000"},
	} {
		f.advance(time.Hour)
		if rec := f.money(t, step.event, step.amount, f.now, ends); rec.Code != http.StatusOK {
			t.Fatalf("%s was answered %d: %s", step.event.ID, rec.Code, rec.Body)
		}
		if got := f.onlyEntitlement(t).Status; got != entitlementActive {
			t.Errorf("after %s the licence is %s, want %s", step.event.ID, got, entitlementActive)
		}
	}
}

// A period paid from the customer's credit balance is paid for, though the charge
// itself states little or nothing due.
func TestARefundKeepsAPeriodPaidByCredit(t *testing.T) {
	const sub = "sub-acme.example"
	for name, paid := range map[string]struct{ due, credit string }{"the whole charge": {"0", "12000"}, "part of it": {"1000", "11000"}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.purchase("evt-1", "acme.example", 5, 30)
			f.advance(31 * 24 * time.Hour)
			ends := f.now.Add(30 * 24 * time.Hour)
			charge := func(id string) Event {
				return Event{ID: "evt-" + id, Type: EventPurchase, Subscription: sub, Transaction: "txn-" + id, Organisation: "acme.example", WorkspaceID: workspaceID, Seats: 5}
			}
			refund := func(id string) Event {
				return Event{ID: "r-" + id, Type: EventRefund, Subscription: sub, Transaction: "txn-" + id}
			}
			for _, rec := range []*httptest.ResponseRecorder{
				f.money(t, charge("renewal"), paid.due, f.now, ends, paid.credit),
				f.money(t, charge("seat"), "2000", f.now, ends),
				f.money(t, refund("seat"), "2000", time.Time{}, time.Time{}),
				f.money(t, refund("renewal"), paid.due, time.Time{}, time.Time{}),
			} {
				if rec.Code != http.StatusOK {
					t.Fatalf("a delivery was answered %d: %s", rec.Code, rec.Body)
				}
			}
			if got := f.onlyEntitlement(t).Status; got != entitlementActive {
				t.Errorf("the licence is %s, want %s", got, entitlementActive)
			}
		})
	}
}

// A billing date moved by hand leaves two period ends, and money kept under
// either one keeps the licence.
func TestARefundAfterAMovedBillingDateNeedsBothPeriodEnds(t *testing.T) {
	const sub = "sub-acme.example"
	first, moved := "txn-"+sub, "txn-moved"
	for name, order := range map[string][]string{"the replaced one first": {first, moved}, "the new one first": {moved, first}} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.purchase("evt-1", "acme.example", 5, 30)
			f.advance(24 * time.Hour)
			charge := Event{ID: "evt-moved", Type: EventPurchase, Subscription: sub, Transaction: moved, Organisation: "acme.example", WorkspaceID: workspaceID, Seats: 5}
			if rec := f.money(t, charge, "6000", f.now, f.now.Add(45*24*time.Hour)); rec.Code != http.StatusOK {
				t.Fatalf("the moved date's charge was answered %d: %s", rec.Code, rec.Body)
			}
			amounts := map[string]string{first: "12000", moved: "6000"}
			for i, transaction := range order {
				f.advance(time.Hour)
				refund := Event{ID: fmt.Sprintf("r%d", i), Type: EventRefund, Subscription: sub, Transaction: transaction}
				if rec := f.money(t, refund, amounts[transaction], time.Time{}, time.Time{}); rec.Code != http.StatusOK {
					t.Fatalf("the refund was answered %d: %s", rec.Code, rec.Body)
				}
				if revoked := f.onlyEntitlement(t).Status == entitlementRevoked; revoked != (i == 1) {
					t.Errorf("after the refund of %s revoked=%v, want %v", transaction, revoked, i == 1)
				}
			}
		})
	}
}

// A refund Paddle undid is money the customer still paid.
func TestAReversedRefundIsNotMoneyReturned(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	for _, status := range []string{paddleStatusApproved, paddleStatusReversed} {
		f.advance(time.Hour)
		body := strings.NewReplacer("12000", "3000", "adj-evt-"+status, "adj-1").Replace(string(unapprovedAdjustmentBody(t, Event{
			ID: "evt-" + status, Type: EventRefund, OccurredAt: f.now, Subscription: paidSubscription,
		}, status)))
		if rec := f.deliverRaw([]byte(body), signEvent(f.secret, f.now, []byte(body))); rec.Code != http.StatusOK {
			t.Fatalf("the %s refund was answered %d: %s", status, rec.Code, rec.Body)
		}
	}
	f.advance(time.Hour)
	if rec := f.money(t, Event{ID: "evt-refund", Type: EventRefund, Subscription: paidSubscription}, "9000", time.Time{}, time.Time{}); rec.Code != http.StatusOK {
		t.Fatalf("the refund was answered %d: %s", rec.Code, rec.Body)
	}
	if got := f.onlyEntitlement(t).Status; got != entitlementActive {
		t.Errorf("9000 of 12000 returned left the licence %s, want %s", got, entitlementActive)
	}
}

// One refund reported twice is one refund.
func TestARefundReportedTwiceCountsOnce(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	for _, id := range []string{"evt-created", "evt-updated"} {
		f.advance(time.Hour)
		body := strings.Replace(string(paddleBody(t, Event{ID: id, Type: EventRefund, OccurredAt: f.now, Subscription: "sub-acme.example"})), "12000", "6000", 1)
		body = strings.Replace(body, "adj-"+id, "adj-1", 1)
		if rec := f.deliverRaw([]byte(body), signEvent(f.secret, f.now, []byte(body))); rec.Code != http.StatusOK {
			t.Fatalf("%s was answered %d: %s", id, rec.Code, rec.Body)
		}
	}
	if got := f.onlyEntitlement(t).Status; got != entitlementActive {
		t.Errorf("half the money refunded once left the licence %s, want %s", got, entitlementActive)
	}
}

func TestARefundOfAnEarlierPeriodKeepsTheLicence(t *testing.T) {
	f := newFixture(t)
	f.purchase("evt-1", "acme.example", 5, 30)
	ends := f.now.Add(30 * 24 * time.Hour)
	f.advance(30 * 24 * time.Hour)
	renewal := Event{ID: "evt-2", Type: EventPurchase, Subscription: "sub-acme.example", Transaction: "txn-renewal", Organisation: "acme.example", WorkspaceID: workspaceID, Seats: 5}
	if rec := f.money(t, renewal, "12000", ends, ends.Add(30*24*time.Hour)); rec.Code != http.StatusOK {
		t.Fatalf("the renewal was answered %d: %s", rec.Code, rec.Body)
	}
	f.advance(time.Hour)
	f.event(Event{ID: "evt-3", Type: EventRefund, Subscription: "sub-acme.example", Transaction: "txn-sub-acme.example"})
	if got := f.onlyEntitlement(t).Status; got != entitlementActive {
		t.Errorf("a refund of the period that ended left the licence %s, want %s", got, entitlementActive)
	}
	// A charge the store has not seen yet is the merchant's to send again.
	if rec := f.event(Event{ID: "evt-4", Type: EventRefund, Subscription: "sub-acme.example", Transaction: "txn-unseen"}); rec.Code != http.StatusInternalServerError {
		t.Errorf("a refund of an unseen charge was answered %d, want 500", rec.Code)
	}
}

// TestACancelledSubscriptionLinksNoProject: a pro-rata refund leaves the licence
// active, so the cancellation is what stops a new key at the binding.
func TestACancelledSubscriptionLinksNoProject(t *testing.T) {
	for name, linked := range map[string]bool{"first link": false, "another project": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.boughtEvent(t, purchaseEvent("evt-1", "acme.example", 5, 365))
			if linked {
				f.bind("acme.example", paidSubscription)
			}
			keys := len(f.records())
			f.advance(24 * time.Hour)
			if rec := f.event(Event{ID: "evt-2", Type: EventCancellation, Organisation: "acme.example"}); rec.Code != http.StatusOK {
				t.Fatalf("the cancellation was answered %d: %s", rec.Code, rec.Body)
			}
			if err := f.bindingAttempt("acme.example", paidSubscription); !errors.Is(err, errSubscriptionCancelled) {
				t.Errorf("the link was answered %v, want %v", err, errSubscriptionCancelled)
			}
			listed := readAnswer[WireEntitlementList](f, f.apiAsCaller(http.MethodGet, apiEntitlementsPath, "")).Entitlements
			if len(listed) != 1 || !listed[0].SubscriptionCancelled {
				t.Errorf("the list answers %+v, want the licence marked cancelled", listed)
			}
			if got := len(f.records()); got != keys || len(f.revocations()) != 0 {
				t.Errorf("the refused link left %d key(s) and %d withdrawn, want %d and none: the installed key stays", got, len(f.revocations()), keys)
			}
		})
	}
}

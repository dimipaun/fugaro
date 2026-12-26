// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package keyservice

import (
	"context"
	"net/http"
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

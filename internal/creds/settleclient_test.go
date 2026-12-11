package creds

// The settle mint client (G10b): what it sends, what it refuses before
// sending and what it checks of the answer. The service is serviceFake.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func settleMembers() []SettleMember {
	return []SettleMember{{Repository: "acme/app", Number: 3, HeadSHA: strings.Repeat("a", 40)}}
}

func settleClient(f *serviceFake) *ServiceSettleMint {
	return &ServiceSettleMint{URL: f.srv.URL, IDToken: func(context.Context) (string, error) { return testIDToken, nil }}
}

func TestSettleMintClientAsksAndChecksTheAnswer(t *testing.T) {
	f := newServiceFake(t)
	c := settleClient(f)
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f.answer = `{"token":"t","expires_at":"` + exp + `","repositories":["acme/app"]}`
	tok, err := c.MintSettle(context.Background(), "20260101-0000-aaaa", settleMembers())
	if err != nil || tok.Token != "t" {
		t.Fatalf("MintSettle = %+v, %v", tok, err)
	}
	calls := f.seen()
	if len(calls) != 1 || calls[0].path != SettleMintPath || calls[0].auth != "Bearer "+testIDToken || calls[0].run != "" || calls[0].job != "" {
		t.Errorf("the call = %+v", calls)
	}
	f.answer = `{"token":"t","expires_at":"` + exp + `","repositories":["acme/other"]}`
	if _, err := c.MintSettle(context.Background(), "x", settleMembers()); !errors.Is(err, ErrSettleMint) {
		t.Errorf("an answer for another repository: %v", err)
	}
	f.status, f.answer = 503, `{"error":"state_unavailable"}`
	if _, err := c.MintSettle(context.Background(), "x", settleMembers()); !errors.Is(err, ErrSettleMint) || strings.Contains(err.Error(), testIDToken) {
		t.Errorf("a refusal: %v", err)
	}
}

func TestSettleMintClientRefusesBeforeSending(t *testing.T) {
	f := newServiceFake(t)
	c := settleClient(f)
	bad := settleMembers()
	bad[0].HeadSHA = "main"
	if _, err := c.MintSettle(context.Background(), "x", bad); !errors.Is(err, ErrSettleMint) {
		t.Errorf("a bad head: %v", err)
	}
	plain := &ServiceSettleMint{URL: "http://example.invalid", IDToken: c.IDToken}
	if _, err := plain.MintSettle(context.Background(), "x", settleMembers()); !errors.Is(err, ErrSettleMint) {
		t.Errorf("a plain-http URL: %v", err)
	}
	if len(f.seen()) != 0 {
		t.Errorf("the service saw %d calls, want none", len(f.seen()))
	}
}

package token_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/token"
)

// The sign-in names its one uid and claim, is renewed on use before it ends, and
// keeps the token that still works while a renewal fails.
func TestServiceSessionRenewsOnUse(t *testing.T) {
	e := newEnv(t)
	s := token.NewServiceSession(token.Config{APIKey: apiKey, IdentityURL: e.itk.URL, SecureTokenURL: e.itk.URL, Now: e.now}, func(ctx context.Context) (string, error) {
		return token.MintService(ctx, e.signer, "s~mobile", "ms", "aurora-fp", e.now())
	})
	if err := s.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := s.Token()
	claims, err := e.itk.IDTokenClaims(first)
	if err != nil || claims["ms"] != "aurora-fp" || claims["user_id"] != "s~mobile" {
		t.Fatalf("the token holds %v, %v", claims, err)
	}
	if !slices.Contains(s.Secrets(), first) {
		t.Error("the token is not among what a log must not hold")
	}
	e.setNow(e.now().Add(50 * time.Minute))
	if s.Token() != first {
		t.Error("renewed with ten minutes left")
	}
	e.setNow(e.now().Add(6 * time.Minute))
	e.iam.Refuse(503, "UNAVAILABLE", "", "")
	if s.Token() != first {
		t.Error("a failed renewal dropped the token that still works")
	}
	e.iam.Refuse(0, "", "", "")
	if s.Token() != first {
		t.Error("tried again at once")
	}
	e.setNow(e.now().Add(11 * time.Second))
	if second := s.Token(); second == first || second == "" {
		t.Error("not renewed before the token ends")
	}
}

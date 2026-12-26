package github

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestPersonActionsTokensClient(t *testing.T) {
	f := newReadService(t)
	src := func() *PersonActionsTokens {
		r := f.tokens(testReadRepo)
		return &PersonActionsTokens{URL: r.URL, Repository: r.Repository, IDToken: r.IDToken, HTTP: r.HTTP}
	}
	tok, _, err := src().Token(context.Background(), time.Minute)
	if err != nil || tok != f.token || f.lastPath != ServicePersonActionsTokenPath {
		t.Fatalf("Token = %v at %s", err, f.lastPath)
	}
	// A service that predates the route.
	f.status, f.body = http.StatusNotFound, `{"error":"not_found","message":"no such route"}`
	if _, _, err := src().Token(context.Background(), time.Minute); !errors.Is(err, ErrNoPersonActions) || !errors.Is(err, ErrServiceRead) {
		t.Fatalf("an older service: %v", err)
	}
}
